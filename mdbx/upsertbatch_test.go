package mdbx

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math/rand"
	"testing"
)

const upsertPrefixLen = 8

type upsertPairs = [][2][]byte

func upsertTestVal(prefix uint64, payload string) []byte {
	return append(binary.BigEndian.AppendUint64(nil, prefix), payload...)
}

// upsertWithGetAndPut is the loop that UpsertDupBatch replaces.
func upsertWithGetAndPut(cur *Cursor, key, val []byte) error {
	_, found, err := cur.Get(key, val[:upsertPrefixLen], GetBothRange)
	if err == nil && bytes.HasPrefix(found, val[:upsertPrefixLen]) {
		return cur.Put(key, val, Current)
	}
	if err == nil || IsNotFound(err) {
		return cur.Put(key, val, 0)
	}
	return err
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

func requireTable(tb testing.TB, txn *Txn, db DBI, want upsertPairs) {
	tb.Helper()
	got := dumpTable(tb, txn, db)
	if len(got) != len(want) {
		tb.Fatalf("the table holds %d pairs, want %d", len(got), len(want))
	}
	for i := range want {
		if !bytes.Equal(got[i][0], want[i][0]) || !bytes.Equal(got[i][1], want[i][1]) {
			tb.Fatalf("pair %d: got %q=%q, want %q=%q", i, got[i][0], got[i][1], want[i][0], want[i][1])
		}
	}
}

// TestCursor_UpsertDupBatch writes each case with the batch and with the loop
// that it replaces: both must leave the wanted table.
func TestCursor_UpsertDupBatch(t *testing.T) {
	k, m, val := []byte("k"), []byte("m"), upsertTestVal
	tests := []struct {
		name                 string
		stored, upsert, want upsertPairs
	}{
		{
			name:   "a pair replaces the value with its prefix, or is added",
			stored: upsertPairs{{k, val(2, "old2")}, {k, val(5, "old5")}},
			upsert: upsertPairs{
				{k, val(2, "new2, longer")}, // replaces the value with prefix 2
				{k, val(3, "new3")},         // no value with prefix 3: the next one is 5
				{k, val(9, "new9")},         // above every value of the key
				{m, val(2, "new key")},
			},
			want: upsertPairs{
				{k, val(2, "new2, longer")}, {k, val(3, "new3")}, {k, val(5, "old5")}, {k, val(9, "new9")},
				{m, val(2, "new key")},
			},
		},
		{
			name:   "empty key",
			stored: upsertPairs{{nil, val(1, "old")}},
			upsert: upsertPairs{{nil, val(1, "new")}, {nil, val(2, "added")}},
			want:   upsertPairs{{nil, val(1, "new")}, {nil, val(2, "added")}},
		},
		{
			name:   "value equal to the stored one",
			stored: upsertPairs{{k, val(1, "same")}, {k, val(2, "other")}},
			upsert: upsertPairs{{k, val(1, "same")}},
			want:   upsertPairs{{k, val(1, "same")}, {k, val(2, "other")}},
		},
		{
			name:   "value that is only the prefix",
			stored: upsertPairs{{k, val(1, "old")}},
			upsert: upsertPairs{{k, val(1, "")}},
			want:   upsertPairs{{k, val(1, "")}},
		},
		{
			name:   "stored value shorter than the prefix stays",
			stored: upsertPairs{{k, {0, 0, 0}}},
			upsert: upsertPairs{{k, val(0, "new")}},
			want:   upsertPairs{{k, {0, 0, 0}}, {k, val(0, "new")}},
		},
		{
			name:   "same key and prefix twice in a batch: the last pair stays",
			upsert: upsertPairs{{k, val(1, "first")}, {k, val(1, "second")}},
			want:   upsertPairs{{k, val(1, "second")}},
		},
		{
			name:   "several stored values share the prefix: the first of them is replaced",
			stored: upsertPairs{{k, val(1, "a")}, {k, val(1, "b")}, {k, val(1, "c")}},
			upsert: upsertPairs{{k, val(1, "z")}},
			want:   upsertPairs{{k, val(1, "b")}, {k, val(1, "c")}, {k, val(1, "z")}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, _ := setup(t)
			err := env.Update(func(txn *Txn) error {
				loopDB, loopCur := openDupSortCursor(t, txn, "loop")
				batchDB, batchCur := openDupSortCursor(t, txn, "batch")
				for _, p := range tt.stored {
					for _, db := range []DBI{loopDB, batchDB} {
						if err := txn.Put(db, p[0], p[1], 0); err != nil {
							return err
						}
					}
				}
				var b PutBatch
				for _, p := range tt.upsert {
					if err := upsertWithGetAndPut(loopCur, p[0], p[1]); err != nil {
						return err
					}
					b.Add(p[0], p[1])
				}
				if n, err := batchCur.UpsertDupBatch(&b, upsertPrefixLen); err != nil || n != b.Len() {
					t.Fatalf("UpsertDupBatch: n=%d err=%v", n, err)
				}
				requireTable(t, txn, loopDB, tt.want)
				requireTable(t, txn, batchDB, tt.want)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCursor_UpsertDupBatch_SameAsGetAndPut(t *testing.T) {
	env, _ := setup(t)
	err := env.Update(func(txn *Txn) error {
		loopDB, loopCur := openDupSortCursor(t, txn, "loop")
		batchDB, batchCur := openDupSortCursor(t, txn, "batch")

		// Few keys and prefixes for many pairs: most pairs replace a value by one
		// of another size, and a key grows to many values of up to 300 bytes.
		const pairs = 5000
		rnd := rand.New(rand.NewSource(1))
		var b PutBatch
		for i := range pairs {
			key := []byte{byte(rnd.Intn(20))}
			val := upsertTestVal(uint64(rnd.Intn(100)), string(bytes.Repeat([]byte{byte(i)}, rnd.Intn(300))))
			if err := upsertWithGetAndPut(loopCur, key, val); err != nil {
				return err
			}
			b.Add(key, val)
			if b.Len() == 64 || i == pairs-1 {
				if n, err := batchCur.UpsertDupBatch(&b, upsertPrefixLen); err != nil || n != b.Len() {
					t.Fatalf("UpsertDupBatch: n=%d err=%v", n, err)
				}
				b.Reset()
			}
		}

		want := dumpTable(t, txn, loopDB)
		if len(want) < 1000 {
			t.Fatalf("the loop left %d pairs, want most of the 2000 key and prefix combinations", len(want))
		}
		requireTable(t, txn, batchDB, want)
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
		requireTable(t, txn, db, upsertPairs{{[]byte("a"), upsertTestVal(1, "ok")}})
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

		var emptyPair PutBatch
		emptyPair.Add(nil, nil)
		if n, err := cur.UpsertDupBatch(&emptyPair, upsertPrefixLen); n != 0 || err == nil {
			t.Errorf("pair of an empty key and an empty value: n=%d err=%v, want an error", n, err)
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

		cur.Close()
		if n, err := cur.UpsertDupBatch(&b, upsertPrefixLen); n != 0 || err == nil {
			t.Errorf("closed cursor: n=%d err=%v, want an error", n, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCursor_UpsertDupBatch_ReadOnlyTxn(t *testing.T) {
	env, _ := setup(t)
	stored := upsertPairs{{[]byte("k"), upsertTestVal(1, "old")}}
	var db DBI
	err := env.Update(func(txn *Txn) (err error) {
		db, err = txn.OpenDBISimple("t", Create|DupSort)
		if err != nil {
			return err
		}
		return txn.Put(db, stored[0][0], stored[0][1], 0)
	})
	if err != nil {
		t.Fatal(err)
	}

	err = env.View(func(txn *Txn) error {
		cur, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer cur.Close()
		var b PutBatch
		b.Add([]byte("k"), upsertTestVal(1, "new"))
		if n, err := cur.UpsertDupBatch(&b, upsertPrefixLen); n != 0 || err == nil {
			t.Errorf("n=%d err=%v, want an error", n, err)
		}
		requireTable(t, txn, db, stored)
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
