package mdbx

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

const upsertPrefixLen = 8

func upsertTestVal(prefix uint64, payload string) []byte {
	return append(binary.BigEndian.AppendUint64(nil, prefix), payload...)
}

// upsertWithGetAndPut is the loop that UpsertDupBatch replaces.
func upsertWithGetAndPut(cur *Cursor, key, val []byte) error {
	_, found, err := cur.Get(key, val[:upsertPrefixLen], GetBothRange)
	if err != nil && !IsNotFound(err) {
		return err
	}
	if err == nil && len(found) >= upsertPrefixLen && bytes.Equal(found[:upsertPrefixLen], val[:upsertPrefixLen]) {
		return cur.Put(key, val, Current)
	}
	return cur.Put(key, val, 0)
}

func openDupSortCursor(tb testing.TB, txn *Txn, name string) (DBI, *Cursor) {
	tb.Helper()
	db, err := txn.OpenDBISimple(name, Create|DupSort)
	if err != nil {
		tb.Fatal(err)
	}
	cur, err := txn.OpenCursor(db)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(cur.Close)
	return db, cur
}

func TestCursor_UpsertDupBatch(t *testing.T) {
	env, _ := setup(t)
	err := env.Update(func(txn *Txn) error {
		db, cur := openDupSortCursor(t, txn, "t")
		for _, v := range [][]byte{upsertTestVal(2, "old2"), upsertTestVal(5, "old5")} {
			if err := txn.Put(db, []byte("k"), v, 0); err != nil {
				return err
			}
		}

		var b PutBatch
		b.Add([]byte("k"), upsertTestVal(2, "new2, longer")) // replaces the value with prefix 2
		b.Add([]byte("k"), upsertTestVal(3, "new3"))         // no value with prefix 3: the next one is 5
		b.Add([]byte("k"), upsertTestVal(9, "new9"))         // above every value of the key
		b.Add([]byte("m"), upsertTestVal(2, "new key"))
		n, err := cur.UpsertDupBatch(&b, upsertPrefixLen)
		if err != nil || n != 4 {
			t.Fatalf("n=%d err=%v", n, err)
		}

		want := [][2][]byte{
			{[]byte("k"), upsertTestVal(2, "new2, longer")},
			{[]byte("k"), upsertTestVal(3, "new3")},
			{[]byte("k"), upsertTestVal(5, "old5")},
			{[]byte("k"), upsertTestVal(9, "new9")},
			{[]byte("m"), upsertTestVal(2, "new key")},
		}
		got := dumpTable(t, txn, db)
		if len(got) != len(want) {
			t.Fatalf("got %d pairs, want %d: %q", len(got), len(want), got)
		}
		for i := range want {
			if !bytes.Equal(got[i][0], want[i][0]) || !bytes.Equal(got[i][1], want[i][1]) {
				t.Errorf("pair %d: got %q=%q, want %q=%q", i, got[i][0], got[i][1], want[i][0], want[i][1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCursor_UpsertDupBatch_SameAsGetAndPut(t *testing.T) {
	env, _ := setup(t)
	keys, _ := putBatchPairs(300)
	type pair struct{ key, val []byte }
	pairs := make([]pair, 0, 3*len(keys))
	// Three rounds over the same keys: new prefixes, repeated prefixes with
	// payloads of another size, and keys that hold many values.
	for round := range uint64(3) {
		for i, k := range keys {
			prefix := uint64(i%4) + round%2
			payload := bytes.Repeat([]byte{byte('a' + round)}, 1+(i*7+int(round)*13)%300)
			pairs = append(pairs, pair{k, upsertTestVal(prefix, string(payload))})
		}
	}

	err := env.Update(func(txn *Txn) error {
		single, c1 := openDupSortCursor(t, txn, "single")
		batched, c2 := openDupSortCursor(t, txn, "batched")

		var b PutBatch
		for i, p := range pairs {
			if err := upsertWithGetAndPut(c1, p.key, p.val); err != nil {
				return err
			}
			b.Add(p.key, p.val)
			if b.Len() == 64 || i == len(pairs)-1 {
				if n, err := c2.UpsertDupBatch(&b, upsertPrefixLen); err != nil || n != b.Len() {
					t.Fatalf("UpsertDupBatch: n=%d err=%v", n, err)
				}
				b.Reset()
			}
		}

		got, want := dumpTable(t, txn, batched), dumpTable(t, txn, single)
		if len(want) == 0 || len(got) != len(want) {
			t.Fatalf("len got=%d want=%d", len(got), len(want))
		}
		for i := range want {
			if !bytes.Equal(got[i][0], want[i][0]) || !bytes.Equal(got[i][1], want[i][1]) {
				t.Fatalf("pair %d: got %x=%x want %x=%x", i, got[i][0], got[i][1], want[i][0], want[i][1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCursor_UpsertDupBatch_StopsAtError(t *testing.T) {
	env, _ := setup(t)
	err := env.Update(func(txn *Txn) error {
		db, cur := openDupSortCursor(t, txn, "t")
		var b PutBatch
		b.Add([]byte("a"), upsertTestVal(1, "ok"))
		b.Add([]byte("b"), []byte("short"))
		b.Add([]byte("c"), upsertTestVal(1, "after the failed pair"))
		n, err := cur.UpsertDupBatch(&b, upsertPrefixLen)
		if n != 1 || err == nil {
			t.Fatalf("n=%d err=%v, want 1 and an error for the value shorter than the prefix", n, err)
		}
		if got := dumpTable(t, txn, db); len(got) != 1 || string(got[0][0]) != "a" {
			t.Fatalf("in table: %q, want only the pair before the failed one", got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCursor_UpsertDupBatch_BadInput(t *testing.T) {
	env, _ := setup(t)
	err := env.Update(func(txn *Txn) error {
		_, cur := openDupSortCursor(t, txn, "dup")

		var empty PutBatch
		if n, err := cur.UpsertDupBatch(&empty, upsertPrefixLen); n != 0 || err != nil {
			t.Errorf("empty batch: n=%d err=%v", n, err)
		}

		var b PutBatch
		b.Add([]byte("a"), upsertTestVal(1, "v"))
		if n, err := cur.UpsertDupBatch(&b, 0); n != 0 || err == nil {
			t.Errorf("prefix length 0: n=%d err=%v, want an error", n, err)
		}

		plain, err := txn.OpenDBISimple("plain", Create)
		if err != nil {
			return err
		}
		plainCur, err := txn.OpenCursor(plain)
		if err != nil {
			return err
		}
		defer plainCur.Close()
		if n, err := plainCur.UpsertDupBatch(&b, upsertPrefixLen); n != 0 || err == nil {
			t.Errorf("table without DupSort: n=%d err=%v, want an error", n, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

var errUpsertBenchAbort = errors.New("abort the benchmark txn")

// BenchmarkCursor_UpsertDup writes a sorted batch into a filled DupSort table:
// half of the pairs replace a value, half add one. Each run aborts its txn, so
// every run sees the same table.
func BenchmarkCursor_UpsertDup(b *testing.B) {
	const keysInTable, pairsPerRun = 200_000, 100_000
	env, _ := setup(b)
	var db DBI
	payload := string(make([]byte, 200))
	key := func(i int) []byte {
		k := make([]byte, 20)
		binary.BigEndian.PutUint64(k[12:], uint64(i))
		return k
	}
	err := env.Update(func(txn *Txn) (err error) {
		db, err = txn.OpenDBISimple("t", Create|DupSort)
		if err != nil {
			return err
		}
		for i := range keysInTable {
			if err := txn.Put(db, key(i), upsertTestVal(1, payload), 0); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	keys, vals := make([][]byte, pairsPerRun), make([][]byte, pairsPerRun)
	for i := range pairsPerRun {
		keys[i] = key(i * 2)
		vals[i] = upsertTestVal(uint64(1+i%2), payload)
	}

	run := func(b *testing.B, write func(cur *Cursor) error) {
		b.Helper()
		for range b.N {
			err := env.Update(func(txn *Txn) error {
				cur, err := txn.OpenCursor(db)
				if err != nil {
					return err
				}
				defer cur.Close()
				if err := write(cur); err != nil {
					return err
				}
				return errUpsertBenchAbort
			})
			if !errors.Is(err, errUpsertBenchAbort) {
				b.Fatal(err)
			}
		}
		b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*pairsPerRun), "ns/pair")
	}

	b.Run("get_and_put", func(b *testing.B) {
		run(b, func(cur *Cursor) error {
			for i := range keys {
				if err := upsertWithGetAndPut(cur, keys[i], vals[i]); err != nil {
					return err
				}
			}
			return nil
		})
	})
	b.Run("batch", func(b *testing.B) {
		var batch PutBatch
		run(b, func(cur *Cursor) error {
			for i := range keys {
				batch.Add(keys[i], vals[i])
				if batch.Len() == 1024 || i == len(keys)-1 {
					if _, err := cur.UpsertDupBatch(&batch, upsertPrefixLen); err != nil {
						return err
					}
					batch.Reset()
				}
			}
			return nil
		})
	})
}
