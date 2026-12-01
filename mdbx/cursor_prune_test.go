package mdbx

import (
	"encoding/binary"
	"errors"
	"testing"
)

var errPruneBenchAbort = errors.New("abort the benchmark txn")

func pruneTestVal(num uint64, invert bool, payload string) []byte {
	v := make([]byte, 8, 8+len(payload))
	if invert {
		num = ^num
	}
	binary.BigEndian.PutUint64(v, num)
	return append(v, payload...)
}

func pruneTestDump(t *testing.T, txn *Txn, db DBI, invert bool) map[string][]uint64 {
	t.Helper()
	cur, err := txn.OpenCursor(db)
	if err != nil {
		t.Fatal(err)
	}
	defer cur.Close()
	res := map[string][]uint64{}
	for k, v, err := cur.Get(nil, nil, First); ; k, v, err = cur.Get(nil, nil, Next) {
		if IsNotFound(err) {
			return res
		}
		if err != nil {
			t.Fatal(err)
		}
		num := binary.BigEndian.Uint64(v)
		if invert {
			num = ^num
		}
		res[string(k)] = append(res[string(k)], num)
	}
}

func TestCursor_PruneDups(t *testing.T) {
	for _, invert := range []bool{true, false} {
		env, _ := setup(t)
		err := env.Update(func(txn *Txn) error {
			db, err := txn.OpenDBISimple("prune", Create|DupSort)
			if err != nil {
				return err
			}
			for k, nums := range map[string][]uint64{"a": {5, 3}, "b": {9, 5, 2}, "c": {9}, "d": {4}} {
				for _, num := range nums {
					if err := txn.Put(db, []byte(k), pruneTestVal(num, invert, "payload"), 0); err != nil {
						return err
					}
				}
			}

			cur, err := txn.OpenCursor(db)
			if err != nil {
				return err
			}
			defer cur.Close()
			if _, _, err := cur.Get(nil, nil, First); err != nil {
				return err
			}

			// Keys "a" and "b": all of "a" is in [0,6), "b" keeps its value 9.
			r, err := cur.PruneDups(0, invert, 0, 6, 2)
			if err != nil {
				return err
			}
			if r.Done || r.ScannedKeys != 2 || r.DeletedVals != 4 || r.DeletedDups != 2 || r.MinNum != 2 || r.MaxNum != 5 {
				t.Errorf("invert=%v first batch: %+v", invert, r)
			}
			k, _, err := cur.Get(nil, nil, GetCurrent)
			if err != nil {
				return err
			}
			if string(k) != "c" {
				t.Errorf("invert=%v: cursor must rest on the next key to check, got %q", invert, k)
			}

			// Keys "c" (kept) and "d" (deleted), then the end of the table.
			r, err = cur.PruneDups(0, invert, 0, 6, 2)
			if err != nil {
				return err
			}
			if !r.Done || r.ScannedKeys != 2 || r.DeletedVals != 1 || r.DeletedDups != 0 || r.MinNum != 4 || r.MaxNum != 4 {
				t.Errorf("invert=%v second batch: %+v", invert, r)
			}

			got := pruneTestDump(t, txn, db, invert)
			if len(got) != 2 || len(got["b"]) != 1 || got["b"][0] != 9 || len(got["c"]) != 1 || got["c"][0] != 9 {
				t.Errorf("invert=%v: left in table: %v", invert, got)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestCursor_PruneDups_NumberOffsetAndLowerBound(t *testing.T) {
	env, _ := setup(t)
	err := env.Update(func(txn *Txn) error {
		db, err := txn.OpenDBISimple("prune", Create|DupSort)
		if err != nil {
			return err
		}
		for _, num := range []uint64{1, 4, 7} {
			v := append([]byte("8bytes__"), pruneTestVal(num, false, "")...)
			if err := txn.Put(db, []byte("k"), v, 0); err != nil {
				return err
			}
		}
		cur, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer cur.Close()
		if _, _, err := cur.Get(nil, nil, First); err != nil {
			return err
		}
		r, err := cur.PruneDups(8, false, 2, 5, 100)
		if err != nil {
			return err
		}
		if !r.Done || r.ScannedKeys != 1 || r.DeletedVals != 1 || r.MinNum != 4 || r.MaxNum != 4 {
			t.Errorf("result: %+v", r)
		}
		if _, _, err := cur.Get([]byte("k"), nil, Set); err != nil {
			return err
		}
		cnt, err := cur.Count()
		if err != nil {
			return err
		}
		if cnt != 2 {
			t.Errorf("values left: %d, want 2", cnt)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCursor_PruneDups_StartsOnAnyValueOfTheKey(t *testing.T) {
	env, _ := setup(t)
	err := env.Update(func(txn *Txn) error {
		db, err := txn.OpenDBISimple("prune", Create|DupSort)
		if err != nil {
			return err
		}
		for _, num := range []uint64{1, 4, 7} {
			if err := txn.Put(db, []byte("k"), pruneTestVal(num, false, ""), 0); err != nil {
				return err
			}
		}
		cur, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer cur.Close()
		if _, _, err := cur.Get([]byte("k"), pruneTestVal(4, false, ""), GetBoth); err != nil {
			return err
		}
		r, err := cur.PruneDups(0, false, 2, 8, 1)
		if err != nil {
			return err
		}
		if r.DeletedVals != 2 || r.MinNum != 4 || r.MaxNum != 7 {
			t.Errorf("result: %+v", r)
		}
		if got := pruneTestDump(t, txn, db, false)["k"]; len(got) != 1 || got[0] != 1 {
			t.Errorf("left in key: %v, want [1]", got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCursor_PruneDups_NothingToScan(t *testing.T) {
	env, _ := setup(t)
	err := env.Update(func(txn *Txn) error {
		db, err := txn.OpenDBISimple("prune", Create|DupSort)
		if err != nil {
			return err
		}
		cur, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer cur.Close()

		// An empty table: the cursor has no position.
		r, err := cur.PruneDups(0, false, 0, 10, 100)
		if err != nil {
			return err
		}
		if !r.Done || r.ScannedKeys != 0 || r.DeletedVals != 0 {
			t.Errorf("empty table: %+v", r)
		}

		// A scan that already reached the end of the table.
		if err := txn.Put(db, []byte("k"), pruneTestVal(20, false, ""), 0); err != nil {
			return err
		}
		if _, _, err := cur.Get(nil, nil, First); err != nil {
			return err
		}
		for range 2 {
			r, err = cur.PruneDups(0, false, 0, 10, 100)
			if err != nil {
				return err
			}
			if !r.Done || r.DeletedVals != 0 {
				t.Errorf("after the end: %+v", r)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCursor_PruneDups_ShortValue(t *testing.T) {
	env, _ := setup(t)
	err := env.Update(func(txn *Txn) error {
		db, err := txn.OpenDBISimple("prune", Create|DupSort)
		if err != nil {
			return err
		}
		if err := txn.Put(db, []byte("k"), []byte("short"), 0); err != nil {
			return err
		}
		cur, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer cur.Close()
		if _, _, err := cur.Get(nil, nil, First); err != nil {
			return err
		}
		if _, err := cur.PruneDups(0, false, 0, 10, 100); err == nil {
			t.Error("a value shorter than the number must be an error")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCursor_PruneKeysBelow(t *testing.T) {
	env, _ := setup(t)
	err := env.Update(func(txn *Txn) error {
		db, err := txn.OpenDBISimple("keys", Create|DupSort)
		if err != nil {
			return err
		}
		for num := uint64(1); num <= 6; num++ {
			k := pruneTestVal(num, false, "")
			for _, v := range []string{"v1", "v2"} {
				if err := txn.Put(db, k, []byte(v), 0); err != nil {
					return err
				}
			}
		}
		cur, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer cur.Close()
		if _, _, err := cur.Get(nil, nil, First); err != nil {
			return err
		}

		// The batch limit stops the scan with the cursor on the next key to delete.
		deleted, done, err := cur.PruneKeysBelow(5, 3)
		if err != nil {
			return err
		}
		if deleted != 3 || done {
			t.Errorf("first batch: deleted=%d done=%v", deleted, done)
		}
		k, _, err := cur.Get(nil, nil, GetCurrent)
		if err != nil {
			return err
		}
		if binary.BigEndian.Uint64(k) != 4 {
			t.Errorf("cursor must rest on key 4, got %d", binary.BigEndian.Uint64(k))
		}

		// Key 4 goes, key 5 is the bound and stays with both values.
		deleted, done, err = cur.PruneKeysBelow(5, 3)
		if err != nil {
			return err
		}
		if deleted != 1 || !done {
			t.Errorf("second batch: deleted=%d done=%v", deleted, done)
		}
		got := pruneTestDumpKeys(t, txn, db)
		if len(got) != 2 || got[5] != 2 || got[6] != 2 {
			t.Errorf("left in table: %v", got)
		}

		// The end of the table also ends the scan.
		if _, _, err := cur.Get(nil, nil, First); err != nil {
			return err
		}
		deleted, done, err = cur.PruneKeysBelow(100, 10)
		if err != nil {
			return err
		}
		if deleted != 2 || !done {
			t.Errorf("to the end: deleted=%d done=%v", deleted, done)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func pruneTestDumpKeys(t *testing.T, txn *Txn, db DBI) map[uint64]int {
	t.Helper()
	cur, err := txn.OpenCursor(db)
	if err != nil {
		t.Fatal(err)
	}
	defer cur.Close()
	res := map[uint64]int{}
	for k, _, err := cur.Get(nil, nil, First); ; k, _, err = cur.Get(nil, nil, Next) {
		if IsNotFound(err) {
			return res
		}
		if err != nil {
			t.Fatal(err)
		}
		res[binary.BigEndian.Uint64(k)]++
	}
}

// pruneBenchGoLoop is the loop that PruneDups replaces, built from Get and Del.
func pruneBenchGoLoop(cur *Cursor, hi uint64) (deleted uint64, err error) {
	for _, v, err := cur.Get(nil, nil, First); ; _, v, err = cur.Get(nil, nil, NextNoDup) {
		if IsNotFound(err) {
			return deleted, nil
		}
		if err != nil {
			return 0, err
		}
		first := binary.BigEndian.Uint64(v)
		_, v, err = cur.Get(nil, nil, LastDup)
		if err != nil {
			return 0, err
		}
		last := binary.BigEndian.Uint64(v)
		switch {
		case last < hi:
			n, err := cur.Count()
			if err != nil {
				return 0, err
			}
			if err := cur.Del(AllDups); err != nil {
				return 0, err
			}
			deleted += n
		case first < hi:
			for _, v, err = cur.Get(nil, nil, FirstDup); err == nil; _, v, err = cur.Get(nil, nil, NextDup) {
				if binary.BigEndian.Uint64(v) >= hi {
					break
				}
				if err := cur.Del(Current); err != nil {
					return 0, err
				}
				deleted++
			}
			if err != nil && !IsNotFound(err) {
				return 0, err
			}
		}
	}
}

// BenchmarkCursor_PruneDups prunes a table where one key in three goes whole,
// one loses its older value and one stays. Each run aborts its txn, so every
// run sees the same table.
func BenchmarkCursor_PruneDups(b *testing.B) {
	const keys, hi = 300_000, 5
	env, _ := setup(b)
	var db DBI
	payload := string(make([]byte, 200))
	err := env.Update(func(txn *Txn) (err error) {
		db, err = txn.OpenDBISimple("prune", Create|DupSort)
		if err != nil {
			return err
		}
		k := make([]byte, 8)
		for i := range uint64(keys) {
			binary.BigEndian.PutUint64(k, i)
			nums := [][]uint64{{1, 3}, {2, 8}, {7, 9}}[i%3]
			for _, num := range nums {
				if err := txn.Put(db, k, pruneTestVal(num, false, payload), 0); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	const wantDeleted = keys / 3 * 3

	run := func(b *testing.B, prune func(cur *Cursor) (uint64, error)) {
		b.Helper()
		for range b.N {
			err := env.Update(func(txn *Txn) error {
				cur, err := txn.OpenCursor(db)
				if err != nil {
					return err
				}
				defer cur.Close()
				deleted, err := prune(cur)
				if err != nil {
					return err
				}
				if deleted != wantDeleted {
					b.Fatalf("deleted %d values, want %d", deleted, wantDeleted)
				}
				return errPruneBenchAbort
			})
			if !errors.Is(err, errPruneBenchAbort) {
				b.Fatal(err)
			}
		}
	}

	b.Run("go_loop", func(b *testing.B) {
		run(b, func(cur *Cursor) (uint64, error) { return pruneBenchGoLoop(cur, hi) })
	})
	b.Run("native", func(b *testing.B) {
		run(b, func(cur *Cursor) (deleted uint64, err error) {
			if _, _, err := cur.Get(nil, nil, First); err != nil {
				return 0, err
			}
			for {
				r, err := cur.PruneDups(0, false, 0, hi, 4096)
				if err != nil {
					return 0, err
				}
				deleted += r.DeletedVals
				if r.Done {
					return deleted, nil
				}
			}
		})
	})
}
