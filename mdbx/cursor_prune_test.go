package mdbx

import (
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

var errPruneBenchAbort = errors.New("abort the benchmark txn")

func be64(num uint64) []byte { return binary.BigEndian.AppendUint64(nil, num) }

// pruneVal returns a value that starts with num, bit-inverted when invert is set.
func pruneVal(num uint64, invert bool, payload string) []byte {
	if invert {
		num = ^num
	}
	return append(be64(num), payload...)
}

// pruneTable is a new table in a write txn, with one cursor on it.
type pruneTable struct {
	t   *testing.T
	txn *Txn
	db  DBI
	cur *Cursor
}

func withPruneTable(t *testing.T, tableFlags uint, test func(tbl *pruneTable)) {
	t.Helper()
	env, _ := setup(t)
	err := env.Update(func(txn *Txn) error {
		db, err := txn.OpenDBISimple("prune", Create|tableFlags)
		if err != nil {
			return err
		}
		cur, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer cur.Close()
		test(&pruneTable{t, txn, db, cur})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (tbl *pruneTable) put(key, val []byte) {
	tbl.t.Helper()
	if err := tbl.txn.Put(tbl.db, key, val, 0); err != nil {
		tbl.t.Fatal(err)
	}
}

// seek moves the cursor and returns the key it rests on.
func (tbl *pruneTable) seek(key, val []byte, op uint) []byte {
	tbl.t.Helper()
	k, _, err := tbl.cur.Get(key, val, op)
	if err != nil {
		tbl.t.Fatal(err)
	}
	return k
}

func (tbl *pruneTable) pruneDups(numOffset uint, invert bool, lo, hi, maxKeys uint64) PruneDupsResult {
	tbl.t.Helper()
	r, err := tbl.cur.PruneDups(numOffset, invert, lo, hi, maxKeys)
	if err != nil {
		tbl.t.Fatal(err)
	}
	return r
}

func (tbl *pruneTable) pruneKeysBelow(hi, maxKeys uint64) (deleted uint64, done bool) {
	tbl.t.Helper()
	deleted, done, err := tbl.cur.PruneKeysBelow(hi, maxKeys)
	if err != nil {
		tbl.t.Fatal(err)
	}
	return deleted, done
}

func (tbl *pruneTable) forEachRow(fn func(k, v []byte)) {
	tbl.t.Helper()
	cur, err := tbl.txn.OpenCursor(tbl.db)
	if err != nil {
		tbl.t.Fatal(err)
	}
	defer cur.Close()
	for k, v, err := cur.Get(nil, nil, First); !IsNotFound(err); k, v, err = cur.Get(nil, nil, Next) {
		if err != nil {
			tbl.t.Fatal(err)
		}
		fn(k, v)
	}
}

// wantNums checks the numbers of the values that each key still has.
func (tbl *pruneTable) wantNums(numOffset int, invert bool, want map[string][]uint64) {
	tbl.t.Helper()
	got := map[string][]uint64{}
	tbl.forEachRow(func(k, v []byte) {
		num := binary.BigEndian.Uint64(v[numOffset:])
		if invert {
			num = ^num
		}
		got[string(k)] = append(got[string(k)], num)
	})
	if !reflect.DeepEqual(got, want) {
		tbl.t.Errorf("left in table: %v, want %v", got, want)
	}
}

// wantValueCounts checks the number of values that each key still has. The keys are big-endian numbers.
func (tbl *pruneTable) wantValueCounts(want map[uint64]int) {
	tbl.t.Helper()
	got := map[uint64]int{}
	tbl.forEachRow(func(k, _ []byte) { got[binary.BigEndian.Uint64(k)]++ })
	if !reflect.DeepEqual(got, want) {
		tbl.t.Errorf("values per key left in table: %v, want %v", got, want)
	}
}

func wantPruneDups(t *testing.T, got, want PruneDupsResult) {
	t.Helper()
	if want.DeletedVals == 0 {
		got.MinNum, got.MaxNum = 0, 0 // not defined when no value was deleted
	}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestCursor_PruneDups(t *testing.T) {
	for _, invert := range []bool{false, true} {
		t.Run(fmt.Sprintf("invert=%v", invert), func(t *testing.T) {
			withPruneTable(t, DupSort, func(tbl *pruneTable) {
				for key, nums := range map[string][]uint64{"a": {5, 3}, "b": {9, 5, 2}, "c": {9}, "d": {4}} {
					for _, num := range nums {
						tbl.put([]byte(key), pruneVal(num, invert, "payload"))
					}
				}
				tbl.seek(nil, nil, First)

				// Keys "a" and "b": all of "a" is in [0,6), "b" keeps its value 9.
				wantPruneDups(t, tbl.pruneDups(0, invert, 0, 6, 2),
					PruneDupsResult{ScannedKeys: 2, DeletedVals: 4, DeletedDups: 2, MinNum: 2, MaxNum: 5})
				if k := tbl.seek(nil, nil, GetCurrent); string(k) != "c" {
					t.Errorf("cursor must rest on the next key to scan, got %q", k)
				}

				// Keys "c" (kept) and "d" (deleted), then the end of the table.
				wantPruneDups(t, tbl.pruneDups(0, invert, 0, 6, 2),
					PruneDupsResult{ScannedKeys: 2, DeletedVals: 1, MinNum: 4, MaxNum: 4, Done: true})
				tbl.wantNums(0, invert, map[string][]uint64{"b": {9}, "c": {9}})
			})
		})
	}
}

func TestCursor_PruneDups_NumberOffsetAndLowerBound(t *testing.T) {
	withPruneTable(t, DupSort, func(tbl *pruneTable) {
		for _, num := range []uint64{1, 4, 7} {
			tbl.put([]byte("k"), append([]byte("8bytes__"), be64(num)...))
		}
		tbl.seek(nil, nil, First)

		wantPruneDups(t, tbl.pruneDups(8, false, 2, 5, 100),
			PruneDupsResult{ScannedKeys: 1, DeletedVals: 1, MinNum: 4, MaxNum: 4, Done: true})
		tbl.wantNums(8, false, map[string][]uint64{"k": {1, 7}})
	})
}

func TestCursor_PruneDups_StartsOnAnyValueOfTheKey(t *testing.T) {
	withPruneTable(t, DupSort, func(tbl *pruneTable) {
		for _, num := range []uint64{1, 4, 7} {
			tbl.put([]byte("k"), be64(num))
		}
		tbl.seek([]byte("k"), be64(4), GetBoth)

		wantPruneDups(t, tbl.pruneDups(0, false, 2, 8, 1),
			PruneDupsResult{ScannedKeys: 1, DeletedVals: 2, MinNum: 4, MaxNum: 7, Done: true})
		tbl.wantNums(0, false, map[string][]uint64{"k": {1}})
	})
}

// A key with many large values keeps them in a nested tree, not in its leaf page.
func TestCursor_PruneDups_ManyValuesPerKey(t *testing.T) {
	const valsPerKey = 50
	payload := string(make([]byte, 400))
	for _, invert := range []bool{false, true} {
		for _, r := range []struct{ lo, hi uint64 }{{0, 10}, {20, 30}, {40, valsPerKey}} {
			t.Run(fmt.Sprintf("invert=%v/%d-%d", invert, r.lo, r.hi), func(t *testing.T) {
				withPruneTable(t, DupSort, func(tbl *pruneTable) {
					for key := uint64(1); key <= 2; key++ {
						for num := range uint64(valsPerKey) {
							tbl.put(be64(key), pruneVal(num, invert, payload))
						}
					}
					tbl.seek(nil, nil, First)

					wantPruneDups(t, tbl.pruneDups(0, invert, r.lo, r.hi, 100),
						PruneDupsResult{ScannedKeys: 2, DeletedVals: 20, MinNum: r.lo, MaxNum: r.hi - 1, Done: true})
					tbl.wantValueCounts(map[uint64]int{1: 40, 2: 40})
				})
			})
		}
	}
}

func TestCursor_PruneDups_NothingToScan(t *testing.T) {
	withPruneTable(t, DupSort, func(tbl *pruneTable) {
		// An empty table: the cursor has no position.
		wantPruneDups(t, tbl.pruneDups(0, false, 0, 10, 100), PruneDupsResult{Done: true})

		// A scan that already reached the end of the table.
		tbl.put([]byte("k"), be64(20))
		tbl.seek(nil, nil, First)
		for range 2 {
			if r := tbl.pruneDups(0, false, 0, 10, 100); !r.Done || r.DeletedVals != 0 {
				t.Errorf("after the end: %+v", r)
			}
		}
	})
}

func TestCursor_PruneDups_ShortValue(t *testing.T) {
	withPruneTable(t, DupSort, func(tbl *pruneTable) {
		tbl.put([]byte("k"), []byte("short"))
		tbl.seek(nil, nil, First)

		if _, err := tbl.cur.PruneDups(0, false, 0, 10, 100); err == nil {
			t.Error("a value shorter than the number must be an error")
		}
	})
}

func TestCursor_PruneKeysBelow(t *testing.T) {
	withPruneTable(t, DupSort, func(tbl *pruneTable) {
		for num := uint64(1); num <= 6; num++ {
			tbl.put(be64(num), []byte("v1"))
			tbl.put(be64(num), []byte("v2"))
		}
		tbl.seek(nil, nil, First)

		// The batch limit stops the scan with the cursor on the next key to delete.
		if deleted, done := tbl.pruneKeysBelow(5, 3); deleted != 3 || done {
			t.Errorf("first batch: deleted=%d done=%v", deleted, done)
		}
		if k := binary.BigEndian.Uint64(tbl.seek(nil, nil, GetCurrent)); k != 4 {
			t.Errorf("cursor must rest on key 4, got %d", k)
		}

		// Key 4 goes, key 5 is the bound and stays with both values.
		if deleted, done := tbl.pruneKeysBelow(5, 3); deleted != 1 || !done {
			t.Errorf("second batch: deleted=%d done=%v", deleted, done)
		}
		tbl.wantValueCounts(map[uint64]int{5: 2, 6: 2})

		// The end of the table also ends the scan.
		tbl.seek(nil, nil, First)
		if deleted, done := tbl.pruneKeysBelow(100, 10); deleted != 2 || !done {
			t.Errorf("to the end: deleted=%d done=%v", deleted, done)
		}
	})
}

func TestCursor_PruneKeysBelow_ShortKey(t *testing.T) {
	withPruneTable(t, DupSort, func(tbl *pruneTable) {
		tbl.put([]byte("short"), []byte("v"))
		tbl.seek(nil, nil, First)

		if _, _, err := tbl.cur.PruneKeysBelow(^uint64(0), 100); err == nil {
			t.Error("a key shorter than the number must be an error")
		}
	})
}

// A call that scans no key makes no progress, so a caller loop would never end.
func TestCursor_Prune_ZeroMaxKeys(t *testing.T) {
	withPruneTable(t, DupSort, func(tbl *pruneTable) {
		tbl.put(be64(1), be64(1))
		tbl.seek(nil, nil, First)

		if _, err := tbl.cur.PruneDups(0, false, 0, 10, 0); err == nil {
			t.Error("PruneDups: maxKeys 0 must be an error")
		}
		if _, _, err := tbl.cur.PruneKeysBelow(10, 0); err == nil {
			t.Error("PruneKeysBelow: maxKeys 0 must be an error")
		}
		tbl.wantValueCounts(map[uint64]int{1: 1})
	})
}

// A table without DupSort is a table with one value per key.
func TestCursor_Prune_TableWithoutDupSort(t *testing.T) {
	withPruneTable(t, 0, func(tbl *pruneTable) {
		for num := uint64(1); num <= 6; num++ {
			tbl.put(be64(num), be64(num))
		}

		tbl.seek(nil, nil, First)
		wantPruneDups(t, tbl.pruneDups(0, false, 2, 4, 100),
			PruneDupsResult{ScannedKeys: 6, DeletedVals: 2, MinNum: 2, MaxNum: 3, Done: true})
		tbl.wantValueCounts(map[uint64]int{1: 1, 4: 1, 5: 1, 6: 1})

		tbl.seek(nil, nil, First)
		if deleted, done := tbl.pruneKeysBelow(6, 100); deleted != 3 || !done {
			t.Errorf("deleted=%d done=%v", deleted, done)
		}
		tbl.wantValueCounts(map[uint64]int{6: 1})
	})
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
				if err := txn.Put(db, k, pruneVal(num, false, payload), 0); err != nil {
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
