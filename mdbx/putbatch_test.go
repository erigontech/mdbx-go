package mdbx

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"runtime"
	"testing"
)

func putBatchPairs(n int) (keys, vals [][]byte) {
	for i := range n {
		k := make([]byte, 40)
		copy(k, "0123456789abcdef0123456789abcdef")
		binary.BigEndian.PutUint64(k[32:], uint64(i))
		keys = append(keys, k)
		vals = append(vals, fmt.Appendf(nil, "v%d", i%1000))
	}
	return keys, vals
}

func dumpTable(tb testing.TB, txn *Txn, db DBI) (out [][2][]byte) {
	tb.Helper()
	cur, err := txn.OpenCursor(db)
	if err != nil {
		tb.Fatal(err)
	}
	defer cur.Close()
	for k, v, err := cur.Get(nil, nil, First); err == nil; k, v, err = cur.Get(nil, nil, Next) {
		out = append(out, [2][]byte{bytes.Clone(k), bytes.Clone(v)})
	}
	return out
}

func TestCursor_PutBatch_SameAsPut(t *testing.T) {
	env, _ := setup(t)
	keys, vals := putBatchPairs(1000)
	// Unsorted and overwriting pairs: the batch must keep put order.
	keys = append(keys, keys[10], keys[3])
	vals = append(vals, []byte("over10"), []byte{})

	err := env.Update(func(txn *Txn) error {
		single, err := txn.OpenDBISimple("single", Create)
		if err != nil {
			return err
		}
		batched, err := txn.OpenDBISimple("batched", Create)
		if err != nil {
			return err
		}
		c1, err := txn.OpenCursor(single)
		if err != nil {
			return err
		}
		defer c1.Close()
		c2, err := txn.OpenCursor(batched)
		if err != nil {
			return err
		}
		defer c2.Close()

		var b PutBatch
		for i := range keys {
			if err := c1.Put(keys[i], vals[i], 0); err != nil {
				return err
			}
			b.Add(keys[i], vals[i])
			if b.Len() == 64 || i == len(keys)-1 {
				if n, err := c2.PutBatch(&b, 0); err != nil || n != b.Len() {
					t.Fatalf("PutBatch: n=%d err=%v", n, err)
				}
				b.Reset()
			}
		}
		got, want := dumpTable(t, txn, batched), dumpTable(t, txn, single)
		if len(want) != 1000 || len(got) != len(want) {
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

func TestCursor_PutBatch_StopsAtError(t *testing.T) {
	env, _ := setup(t)
	err := env.Update(func(txn *Txn) error {
		db, err := txn.OpenDBISimple("t", Create)
		if err != nil {
			return err
		}
		cur, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer cur.Close()
		var b PutBatch
		b.Add([]byte("a"), []byte("1"))
		b.Add([]byte("a"), []byte("2"))
		b.Add([]byte("b"), []byte("3"))
		n, err := cur.PutBatch(&b, NoOverwrite)
		if n != 1 || !IsKeyExists(err) {
			t.Fatalf("n=%d err=%v, want 1 and KeyExist", n, err)
		}
		if _, err := txn.Get(db, []byte("b")); !IsNotFound(err) {
			t.Fatalf("pair after the failed one was put: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// BenchmarkCursorPut compares one cgo call per put against PutBatch, writing
// sorted history-like pairs (40-byte key, short value) into an empty table.
func BenchmarkCursorPut(b *testing.B) {
	env, _ := setup(b)
	const numItems = 100_000
	keys, vals := putBatchPairs(numItems)

	run := func(b *testing.B, batch int) {
		b.Helper()
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		var pb PutBatch
		for range b.N {
			txn, err := env.BeginTxn(nil, 0)
			if err != nil {
				b.Fatal(err)
			}
			db, err := txn.OpenDBISimple("bench", Create)
			if err != nil {
				b.Fatal(err)
			}
			cur, err := txn.OpenCursor(db)
			if err != nil {
				b.Fatal(err)
			}
			for i := range keys {
				if batch == 0 {
					if err := cur.Put(keys[i], vals[i], 0); err != nil {
						b.Fatal(err)
					}
					continue
				}
				pb.Add(keys[i], vals[i])
				if pb.Len() == batch || i == len(keys)-1 {
					if _, err := cur.PutBatch(&pb, 0); err != nil {
						b.Fatal(err)
					}
					pb.Reset()
				}
			}
			cur.Close()
			txn.Abort()
		}
		b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/numItems, "ns/put")
	}
	b.Run("Put", func(b *testing.B) { run(b, 0) })
	for _, batch := range []int{64, 256} {
		b.Run(fmt.Sprintf("PutBatch_%d", batch), func(b *testing.B) { run(b, batch) })
	}
}

// BenchmarkCursorPutScattered puts a sorted batch of keys spread over a
// pre-filled table, the shape of a per-block flush into a large table.
func BenchmarkCursorPutScattered(b *testing.B) {
	env, _ := setup(b)
	const prefill, numItems = 2_000_000, 4096
	key := func(i uint64) []byte {
		k := make([]byte, 40)
		copy(k, "0123456789abcdef0123456789abcdef")
		binary.BigEndian.PutUint64(k[32:], i)
		return k
	}
	err := env.Update(func(txn *Txn) error {
		db, err := txn.OpenDBISimple("bench", Create)
		if err != nil {
			return err
		}
		for i := range uint64(prefill) {
			if err := txn.Put(db, key(i*16), []byte("v123"), Append); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	step := uint64(prefill / numItems)
	keys := make([][]byte, numItems)
	for i := range keys {
		keys[i] = key((uint64(i)*step+uint64(i*7919)%step)*16 + 1)
	}

	run := func(b *testing.B, batch int) {
		b.Helper()
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		var pb PutBatch
		for range b.N {
			txn, err := env.BeginTxn(nil, 0)
			if err != nil {
				b.Fatal(err)
			}
			db, err := txn.OpenDBISimple("bench", 0)
			if err != nil {
				b.Fatal(err)
			}
			cur, err := txn.OpenCursor(db)
			if err != nil {
				b.Fatal(err)
			}
			for i := range keys {
				if batch == 0 {
					if err := cur.Put(keys[i], []byte("v42"), 0); err != nil {
						b.Fatal(err)
					}
					continue
				}
				pb.Add(keys[i], []byte("v42"))
				if pb.Len() == batch || i == len(keys)-1 {
					if _, err := cur.PutBatch(&pb, 0); err != nil {
						b.Fatal(err)
					}
					pb.Reset()
				}
			}
			cur.Close()
			txn.Abort()
		}
		b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/numItems, "ns/put")
	}
	b.Run("Put", func(b *testing.B) { run(b, 0) })
	for _, batch := range []int{64, 256} {
		b.Run(fmt.Sprintf("PutBatch_%d", batch), func(b *testing.B) { run(b, batch) })
	}
}

func BenchmarkCursorPutScatteredDirty(b *testing.B) {
	env, _ := setup(b)
	const prefill, numItems = 2_000_000, 4096
	key := func(i uint64) []byte {
		k := make([]byte, 40)
		copy(k, "0123456789abcdef0123456789abcdef")
		binary.BigEndian.PutUint64(k[32:], i)
		return k
	}
	err := env.Update(func(txn *Txn) error {
		db, err := txn.OpenDBISimple("bench", Create)
		if err != nil {
			return err
		}
		for i := range uint64(prefill) {
			if err := txn.Put(db, key(i*16), []byte("v123"), Append); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	step := uint64(prefill / numItems)
	keys := make([][]byte, numItems)
	for i := range keys {
		keys[i] = key((uint64(i)*step+uint64(i*7919)%step)*16 + 1)
	}

	run := func(b *testing.B, batch int) {
		b.Helper()
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		var pb PutBatch
		txn, err := env.BeginTxn(nil, 0)
		if err != nil {
			b.Fatal(err)
		}
		defer txn.Abort()
		db, err := txn.OpenDBISimple("bench", 0)
		if err != nil {
			b.Fatal(err)
		}
		cur, err := txn.OpenCursor(db)
		if err != nil {
			b.Fatal(err)
		}
		defer cur.Close()
		for i := range keys {
			_ = cur.Put(keys[i], []byte("v42"), 0) // dirty the leaves first
		}
		b.ResetTimer()
		for it := range b.N {
			for i := range keys {
				keys[i][39] = byte(2 + it%14)
				if batch == 0 {
					if err := cur.Put(keys[i], []byte("v42"), 0); err != nil {
						b.Fatal(err)
					}
					continue
				}
				pb.Add(keys[i], []byte("v42"))
				if pb.Len() == batch || i == len(keys)-1 {
					if _, err := cur.PutBatch(&pb, 0); err != nil {
						b.Fatal(err)
					}
					pb.Reset()
				}
			}
		}
		b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/numItems, "ns/put")
	}
	b.Run("Put", func(b *testing.B) { run(b, 0) })
	for _, batch := range []int{64, 256} {
		b.Run(fmt.Sprintf("PutBatch_%d", batch), func(b *testing.B) { run(b, batch) })
	}
}
