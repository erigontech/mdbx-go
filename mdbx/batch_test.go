package mdbx

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func fillBatchDB(tb testing.TB, env *Env, name string, numItems int) DBI {
	tb.Helper()
	var db DBI
	err := env.Update(func(txn *Txn) (err error) {
		db, err = txn.OpenDBISimple(name, Create)
		if err != nil {
			return err
		}
		for i := range numItems {
			k := fmt.Appendf(nil, "key-%08d", i)
			v := fmt.Appendf(nil, "val-%08d", i)
			if err := txn.Put(db, k, v, Append); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		tb.Fatal(err)
	}
	return db
}

func TestCursor_GetBatch(t *testing.T) {
	env, _ := setup(t)
	const numItems = 1000
	db := fillBatchDB(t, env, "testbatch", numItems)

	buf := NewGetBatchBuffer(64)
	defer buf.Close()

	err := env.View(func(txn *Txn) error {
		cur, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer cur.Close()

		seen := 0
		for opFirst := uint(First); ; opFirst = Next {
			n, eof, err := cur.GetBatch(buf, opFirst, Next)
			if err != nil {
				return err
			}
			for i := range n {
				wantK := fmt.Sprintf("key-%08d", seen)
				wantV := fmt.Sprintf("val-%08d", seen)
				if !bytes.Equal(buf.Key(i), []byte(wantK)) {
					t.Fatalf("pair %d: key = %q, want %q", seen, buf.Key(i), wantK)
				}
				if !bytes.Equal(buf.Val(i), []byte(wantV)) {
					t.Fatalf("pair %d: val = %q, want %q", seen, buf.Val(i), wantV)
				}
				seen++
			}
			if eof {
				break
			}
		}
		if seen != numItems {
			t.Errorf("scanned %d items, want %d", seen, numItems)
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

func TestCursor_GetBatch_EmptyDB(t *testing.T) {
	env, _ := setup(t)
	db := fillBatchDB(t, env, "testbatchempty", 0)

	buf := NewGetBatchBuffer(8)
	defer buf.Close()

	err := env.View(func(txn *Txn) error {
		cur, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer cur.Close()

		n, eof, err := cur.GetBatch(buf, First, Next)
		if err != nil {
			return err
		}
		if n != 0 || !eof {
			t.Errorf("GetBatch on empty table: n=%d eof=%v, want 0/true", n, eof)
		}

		// The cursor points nowhere: an error, as from Cursor.Get.
		n, eof, err = cur.GetBatch(buf, GetCurrent, Next)
		if !IsNoData(err) || n != 0 || eof {
			t.Errorf("GetBatch(GetCurrent) on empty table: n=%d eof=%v err=%v, want 0/false/ENODATA", n, eof, err)
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

func TestCursor_GetBatch_NoAllocs(t *testing.T) {
	env, _ := setup(t)
	db := fillBatchDB(t, env, "testbatchnoalloc", 100)

	buf := NewGetBatchBuffer(32)
	defer buf.Close()

	err := env.View(func(txn *Txn) error {
		cur, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer cur.Close()

		assertNoAllocs(t, "Cursor.GetBatch", func() { _, _, _ = cur.GetBatch(buf, First, Next) })
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

// BenchmarkCursorScan compares a full forward scan performed with one cgo
// call per record (Get/Next) against batched retrieval (GetBatch).
func BenchmarkCursorScan(b *testing.B) {
	env, _ := setup(b)
	const numItems = 100_000
	const checksumPerScan = numItems * int('0'+'9')
	db := fillBatchDB(b, env, "benchscan", numItems)

	txn, err := env.BeginTxn(nil, Readonly)
	if err != nil {
		b.Fatal(err)
	}
	defer txn.Abort()
	cur, err := txn.OpenCursor(db)
	if err != nil {
		b.Fatal(err)
	}
	defer cur.Close()

	b.Run("Get_Next", func(b *testing.B) {
		b.ResetTimer()
		var count, checksum int
		for range b.N {
			for op := uint(First); ; op = Next {
				k, v, err := cur.Get(nil, nil, op)
				if err != nil {
					if IsNotFound(err) {
						break
					}
					b.Fatal(err)
				}
				checksum += int(k[len(k)-1]) + int(v[len(v)-1])
				count++
			}
		}
		b.StopTimer()
		if count != b.N*numItems || checksum != b.N*checksumPerScan {
			b.Fatalf("scanned %d records with checksum %d, want %d and %d", count, checksum, b.N*numItems, b.N*checksumPerScan)
		}
		b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(count), "ns/record")
	})

	for _, batch := range []int{64, 256, 1024} {
		b.Run(fmt.Sprintf("GetBatch_%d", batch), func(b *testing.B) {
			buf := NewGetBatchBuffer(batch)
			defer buf.Close()
			b.ResetTimer()
			var count, checksum int
			for range b.N {
				for opFirst := uint(First); ; opFirst = Next {
					n, eof, err := cur.GetBatch(buf, opFirst, Next)
					if err != nil {
						b.Fatal(err)
					}
					for i := range n {
						k, v := buf.Key(i), buf.Val(i)
						checksum += int(k[len(k)-1]) + int(v[len(v)-1])
					}
					count += n
					if eof {
						break
					}
				}
			}
			b.StopTimer()
			if count != b.N*numItems || checksum != b.N*checksumPerScan {
				b.Fatalf("scanned %d records with checksum %d, want %d and %d", count, checksum, b.N*numItems, b.N*checksumPerScan)
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(count), "ns/record")
		})
	}
}

// Exact-fill boundary: the batch that fills completely on the table's last
// record reports eof=false; the follow-up call must return (0, true, nil).
func TestCursor_GetBatch_ExactFill(t *testing.T) {
	env, _ := setup(t)
	db := fillBatchDB(t, env, "testbatchexact", 128)

	buf := NewGetBatchBuffer(64)
	defer buf.Close()

	err := env.View(func(txn *Txn) error {
		cur, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer cur.Close()

		for i, want := range []struct {
			n   int
			eof bool
		}{{64, false}, {64, false}, {0, true}} {
			op := uint(Next)
			if i == 0 {
				op = First
			}
			n, eof, err := cur.GetBatch(buf, op, Next)
			if err != nil {
				return err
			}
			if n != want.n || eof != want.eof {
				t.Errorf("batch %d: n=%d eof=%v, want n=%d eof=%v", i, n, eof, want.n, want.eof)
			}
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

// A failing step mid-batch must leave the pairs fetched before it valid.
func TestCursor_GetBatch_PartialOnError(t *testing.T) {
	env, _ := setup(t)
	db := fillBatchDB(t, env, "testbatchpartial", 10)

	buf := NewGetBatchBuffer(8)
	defer buf.Close()

	err := env.View(func(txn *Txn) error {
		cur, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer cur.Close()

		// First succeeds; NextMultiple on a non-DupFixed table fails with
		// MDBX_INCOMPATIBLE on the second step. No op GetBatch accepts fails
		// mid-batch, so this goes through getBatch.
		n, eof, err := cur.getBatch(buf, First, NextMultiple)
		if err == nil {
			t.Fatal("getBatch(First, NextMultiple): expected error, got nil")
		}
		if eof {
			t.Error("eof must be false on error")
		}
		if n != 1 {
			t.Fatalf("n = %d, want 1 pair fetched before the failing step", n)
		}
		if got := string(buf.Key(0)); got != "key-00000000" {
			t.Errorf("Key(0) = %q, want key-00000000", got)
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

// The *_MULTIPLE ops must be rejected: NextMultiple segfaults on a fresh cursor
// over a single-value key, and page ops paired with record ops lose values.
func TestCursor_GetBatch_RejectsMultipleOps(t *testing.T) {
	env, _ := setup(t)
	var db DBI
	err := env.Update(func(txn *Txn) (err error) {
		if db, err = txn.OpenDBISimple("testbatchmultiple", Create|DupSort|DupFixed); err != nil {
			return err
		}
		if err := txn.Put(db, []byte("a-single"), []byte("s-000000"), 0); err != nil {
			return err
		}
		for j := range 20 {
			if err := txn.Put(db, []byte("b-many"), fmt.Appendf(nil, "m-%06d", j), 0); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	buf := NewGetBatchBuffer(8)
	defer buf.Close()

	for _, tc := range []struct {
		name        string
		first, next uint
	}{
		{"First/NextMultiple", First, NextMultiple},
		{"Last/PrevMultiple", Last, PrevMultiple},
		{"GetMultiple/Next", GetMultiple, Next},
		{"GetMultiple/NextMultiple", GetMultiple, NextMultiple},
		{"GetMultiple/PrevMultiple", GetMultiple, PrevMultiple},
		{"PrevMultiple/PrevMultiple", PrevMultiple, PrevMultiple},
		{"NextMultiple/NextMultiple", NextMultiple, NextMultiple},
	} {
		err := env.View(func(txn *Txn) error {
			cur, err := txn.OpenCursor(db)
			if err != nil {
				return err
			}
			defer cur.Close()
			n, eof, err := cur.GetBatch(buf, tc.first, tc.next)
			assertRejected(t, tc.name, n, eof, err)
			return nil
		})
		if err != nil {
			t.Error(err)
		}
	}
}

// Ops that need an input key/value must be rejected instead of run against an
// empty one: Set would match nothing and report a clean EOF, SetRange would
// silently rewind the scan to the first key.
func TestCursor_GetBatch_RejectsInputOps(t *testing.T) {
	env, _ := setup(t)
	db := fillBatchDB(t, env, "testbatchops", 10)

	buf := NewGetBatchBuffer(8)
	defer buf.Close()

	err := env.View(func(txn *Txn) error {
		cur, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer cur.Close()

		for _, tc := range []struct {
			name        string
			first, next uint
		}{
			{"Set as opFirst", Set, Next},
			{"SetKey as opFirst", SetKey, Next},
			{"SetRange as opFirst", SetRange, Next},
			{"GetBoth as opFirst", GetBoth, Next},
			{"GetBothRange as opFirst", GetBothRange, Next},
			{"SetLowerBound as opFirst", SetLowerBound, Next},
			{"SetUpperBound as opFirst", SetUpperBound, Next},
			{"KeyGreaterThan as opFirst", KeyGreaterThan, Next},
			{"PairLesserThan as opFirst", PairLesserThan, Next},
			{"Set as opNext", First, Set},
			{"SetRange as opNext", First, SetRange},
			{"GetCurrent as opNext", First, GetCurrent},
			{"GetMultiple as opNext", First, GetMultiple},
			{"out-of-range op", ^uint(0), Next},
		} {
			n, eof, err := cur.GetBatch(buf, tc.first, tc.next)
			assertRejected(t, tc.name, n, eof, err)
		}

		// A rejected call must not leave the previous fill readable.
		if _, _, err := cur.GetBatch(buf, First, Next); err != nil {
			return err
		}
		if _, _, err := cur.GetBatch(buf, Set, Next); err == nil {
			t.Fatal("GetBatch(Set, Next): expected EINVAL, got nil")
		}
		assertPanics(t, "Key(0) after a rejected GetBatch", func() { _ = buf.Key(0) })
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

// TestCursor_GetBatch_Ranged exercises the ranged-scan recipe the GetBatch doc
// tells callers to use: position with Get, then batch with (GetCurrent, Next).
// Without this, dropping GetCurrent from batchFirstOpOK would break the
// documented recipe with every existing test still passing.
func TestCursor_GetBatch_Ranged(t *testing.T) {
	env, _ := setup(t)
	const numItems = 1000
	const startAt = 400
	db := fillBatchDB(t, env, "testranged", numItems)

	buf := NewGetBatchBuffer(64)
	defer buf.Close()

	err := env.View(func(txn *Txn) error {
		cur, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer cur.Close()

		from := fmt.Appendf(nil, "key-%08d", startAt)
		k, _, err := cur.Get(from, nil, SetRange)
		if err != nil {
			return err
		}
		if !bytes.Equal(k, from) {
			t.Errorf("SetRange positioned at %q, want %q", k, from)
		}

		seen := 0
		for opFirst := uint(GetCurrent); ; opFirst = Next {
			n, eof, err := cur.GetBatch(buf, opFirst, Next)
			if err != nil {
				return err
			}
			for i := range n {
				want := fmt.Appendf(nil, "key-%08d", startAt+seen)
				if got := buf.Key(i); !bytes.Equal(got, want) {
					t.Fatalf("key %d = %q, want %q", seen, got, want)
				}
				seen++
			}
			if eof {
				break
			}
		}
		if want := numItems - startAt; seen != want {
			t.Errorf("scanned %d records, want %d", seen, want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCursor_GetBatch_DupSortScanOps(t *testing.T) {
	env, _ := setup(t)
	var db DBI
	err := env.Update(func(txn *Txn) (err error) {
		if db, err = txn.OpenDBISimple("testscanopsdup", Create|DupSort); err != nil {
			return err
		}
		for _, pair := range [][2]string{
			{"a", "0"}, {"b", "1"}, {"b", "2"}, {"b", "3"}, {"b", "4"},
			{"c", "5"}, {"d", "6"}, {"d", "7"}, {"e", "8"},
		} {
			if err := txn.Put(db, []byte(pair[0]), []byte(pair[1]), 0); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	buf := NewGetBatchBuffer(3)
	defer buf.Close()

	for _, tc := range []struct {
		name        string
		first, next uint
		setKey      string
		want        []string
	}{
		{"NextNoDup", First, NextNoDup, "", []string{"a=0", "b=1", "c=5", "d=6", "e=8"}},
		{"PrevNoDup", Last, PrevNoDup, "", []string{"e=8", "d=7", "c=5", "b=4", "a=0"}},
		{"NextDup", FirstDup, NextDup, "b", []string{"1", "2", "3", "4"}},
		{"PrevDup", LastDup, PrevDup, "b", []string{"4", "3", "2", "1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := env.View(func(txn *Txn) error {
				cur, err := txn.OpenCursor(db)
				if err != nil {
					return err
				}
				defer cur.Close()
				if tc.setKey != "" {
					if _, _, err := cur.Get([]byte(tc.setKey), nil, Set); err != nil {
						return err
					}
				}

				var got []string
				for op := tc.first; ; op = tc.next {
					n, eof, err := cur.GetBatch(buf, op, tc.next)
					if err != nil {
						return err
					}
					for i := range n {
						val := string(buf.Val(i))
						if tc.setKey == "" {
							val = string(buf.Key(i)) + "=" + val
						}
						got = append(got, val)
					}
					if eof {
						break
					}
				}
				if !slices.Equal(got, tc.want) {
					t.Fatalf("scan = %q, want %q", got, tc.want)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Reverse scans use the same machinery via (Last, Prev).
func TestCursor_GetBatch_Reverse(t *testing.T) {
	env, _ := setup(t)
	const numItems = 100
	db := fillBatchDB(t, env, "testbatchreverse", numItems)

	buf := NewGetBatchBuffer(16)
	defer buf.Close()

	err := env.View(func(txn *Txn) error {
		cur, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer cur.Close()

		seen := 0
		for opFirst := uint(Last); ; opFirst = Prev {
			n, eof, err := cur.GetBatch(buf, opFirst, Prev)
			if err != nil {
				return err
			}
			for i := range n {
				want := fmt.Sprintf("key-%08d", numItems-1-seen)
				if got := string(buf.Key(i)); got != want {
					t.Fatalf("pair %d: key = %q, want %q", seen, got, want)
				}
				seen++
			}
			if eof {
				break
			}
		}
		if seen != numItems {
			t.Errorf("scanned %d items, want %d", seen, numItems)
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

// DupSort: (FirstDup, NextDup) batches the values of the positioned key.
func TestCursor_GetBatch_DupSort(t *testing.T) {
	env, _ := setup(t)
	const numDups = 20
	var db DBI
	err := env.Update(func(txn *Txn) (err error) {
		db, err = txn.OpenDBISimple("testbatchdup", Create|DupSort)
		if err != nil {
			return err
		}
		for i := range 3 {
			for j := range numDups {
				k := fmt.Sprintf("key-%d", i)
				v := fmt.Sprintf("val-%d-%02d", i, j)
				if err := txn.Put(db, []byte(k), []byte(v), 0); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	buf := NewGetBatchBuffer(8)
	defer buf.Close()

	err = env.View(func(txn *Txn) error {
		cur, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer cur.Close()

		// Position on the second key, then batch only its values. Key(i) is
		// unspecified for dup-only ops, so only the values are checked.
		if _, _, err := cur.Get([]byte("key-1"), nil, Set); err != nil {
			return err
		}
		seen := 0
		for opFirst := uint(FirstDup); ; opFirst = NextDup {
			n, eof, err := cur.GetBatch(buf, opFirst, NextDup)
			if err != nil {
				return err
			}
			for i := range n {
				want := fmt.Sprintf("val-1-%02d", seen)
				if got := string(buf.Val(i)); got != want {
					t.Fatalf("dup %d: val = %q, want %q", seen, got, want)
				}
				seen++
			}
			if eof {
				break
			}
		}
		if seen != numDups {
			t.Errorf("scanned %d dups, want %d", seen, numDups)
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

func TestGetBatchBuffer_Closed(t *testing.T) {
	env, _ := setup(t)
	db := fillBatchDB(t, env, "testbatchclosed", 10)

	buf := NewGetBatchBuffer(8)

	err := env.View(func(txn *Txn) error {
		cur, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer cur.Close()

		n, _, err := cur.GetBatch(buf, First, Next)
		if err != nil {
			return err
		}
		if n == 0 {
			t.Fatal("GetBatch filled nothing")
		}

		buf.Close()
		buf.Close() // idempotent

		if got := buf.Cap(); got != 0 {
			t.Errorf("Cap() after Close = %d, want 0", got)
		}
		// Close must drop the last-fill count as well: Key/Val would otherwise
		// hand out views of freed memory.
		assertPanics(t, "Key(0) after Close", func() { _ = buf.Key(0) })
		assertPanics(t, "Val(0) after Close", func() { _ = buf.Val(0) })

		n, eof, err := cur.GetBatch(buf, First, Next)
		assertRejected(t, "GetBatch on a closed buffer", n, eof, err)

		n, eof, err = cur.GetBatch(nil, First, Next)
		assertRejected(t, "GetBatch(nil)", n, eof, err)

		live := NewGetBatchBuffer(1)
		defer live.Close()
		cur.Close()
		n, eof, err = cur.GetBatch(live, First, Next)
		assertRejected(t, "GetBatch on a closed cursor", n, eof, err)
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

// Reading past the last fill must panic rather than expose stale entries.
func TestGetBatchBuffer_IndexOutOfFill(t *testing.T) {
	env, _ := setup(t)
	db := fillBatchDB(t, env, "testbatchindex", 3)

	buf := NewGetBatchBuffer(8)
	defer buf.Close()

	err := env.View(func(txn *Txn) error {
		cur, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer cur.Close()

		n, _, err := cur.GetBatch(buf, First, Next)
		if err != nil {
			return err
		}
		if n != 3 {
			t.Fatalf("n = %d, want 3", n)
		}
		assertPanics(t, "Key(n)", func() { _ = buf.Key(n) })
		assertPanics(t, "Val(n)", func() { _ = buf.Val(n) })
		assertPanics(t, "Key(-1)", func() { _ = buf.Key(-1) })
		assertPanics(t, "Key(MinInt)", func() { _ = buf.Key(math.MinInt) })
		assertPanics(t, "Val(MinInt)", func() { _ = buf.Val(math.MinInt) })
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

// assertRejected pins that GetBatch refused the call (n=0, no eof). It does
// not check the cursor position. The exact errno is platform-dependent (EINVAL on POSIX,
// ERROR_INVALID_PARAMETER on Windows), so the code itself is not asserted.
func assertRejected(t *testing.T, name string, n int, eof bool, err error) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: expected an error, got nil", name)
	}
	if n != 0 || eof {
		t.Errorf("%s: n=%d eof=%v, want 0/false", name, n, eof)
	}
}

func assertPanics(t *testing.T, name string, fn func()) {
	t.Helper()
	defer func() {
		if e := recover(); e == nil {
			t.Errorf("%s: expected panic, got none", name)
		}
	}()
	fn()
}

// GetCurrent, FirstDup and LastDup on a cursor that points nowhere must fail
// like Cursor.Get does: a clean EOF would hide a non-empty table.
func TestCursor_GetBatch_UnpositionedIsError(t *testing.T) {
	env, _ := setup(t)
	db := fillBatchDB(t, env, "testbatchunpositioned", 10)

	buf := NewGetBatchBuffer(8)
	defer buf.Close()

	err := env.View(func(txn *Txn) error {
		for _, op := range []uint{GetCurrent, FirstDup, LastDup} {
			cur, err := txn.OpenCursor(db)
			if err != nil {
				return err
			}
			n, eof, err := cur.GetBatch(buf, op, Next)
			cur.Close()
			if err == nil || eof || n != 0 {
				t.Errorf("GetBatch(%d, Next) on an unpositioned cursor: n=%d eof=%v err=%v, want an error", op, n, eof, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

// GetBatch must return exactly what a Cursor.Get loop with the same ops
// returns, for every allowed op pair, from random cursor positions.
func TestCursor_GetBatch_MatchesGet(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	env, _ := setup(t)
	rnd := rand.New(rand.NewSource(1))
	var dbs [3]DBI
	if err := env.Update(func(txn *Txn) error {
		for di, flags := range []uint{0, DupSort, DupSort | DupFixed} {
			db, err := txn.OpenDBISimple(fmt.Sprintf("testbatchmatch%d", di), Create|flags)
			if err != nil {
				return err
			}
			dbs[di] = db
			for i := range 3000 {
				k := fmt.Appendf(nil, "%04d", rnd.Intn(800))
				var v []byte
				switch di {
				case 0:
					v = bytes.Repeat([]byte{byte(i)}, []int{0, 5, 100, 9000}[rnd.Intn(4)])
				case 1:
					v = bytes.Repeat([]byte{byte(i)}, rnd.Intn(200))
				case 2:
					v = fmt.Appendf(nil, "%08d", rnd.Intn(1e6))
				}
				if err := txn.Put(db, k, v, 0); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	firsts := []uint{First, FirstDup, Last, LastDup, GetCurrent, Next, NextDup, NextNoDup, Prev, PrevDup, PrevNoDup}
	nexts := []uint{Next, NextDup, NextNoDup, Prev, PrevDup, PrevNoDup}
	for _, flags := range []uint{Readonly, 0} {
		txn, err := env.BeginTxn(nil, flags)
		if err != nil {
			t.Fatal(err)
		}
		for range 3000 {
			db := dbs[rnd.Intn(len(dbs))]
			batchCur, _ := txn.OpenCursor(db)
			getCur, _ := txn.OpenCursor(db)
			if rnd.Intn(5) > 0 {
				k := fmt.Appendf(nil, "%04d", rnd.Intn(820))
				// A key past the last one leaves both cursors unpositioned.
				_, _, batchErr := batchCur.Get(k, nil, SetRange)
				_, _, getErr := getCur.Get(k, nil, SetRange)
				if !errors.Is(batchErr, getErr) {
					t.Fatalf("SetRange %q: %v and %v", k, batchErr, getErr)
				}
			}
			opFirst, opNext := firsts[rnd.Intn(len(firsts))], nexts[rnd.Intn(len(nexts))]
			buf := NewGetBatchBuffer(1 + rnd.Intn(40))
			getOp := opFirst
		batches:
			for batchOp := opFirst; ; batchOp = opNext {
				n, eof, err := batchCur.GetBatch(buf, batchOp, opNext)
				for i := range buf.Cap() {
					op := getOp
					k, v, gerr := getCur.Get(nil, nil, op)
					if gerr != nil {
						wantEOF := IsNotFound(gerr) || IsNoData(gerr) && (i > 0 || batchNextOpOK(batchOp))
						if i != n || eof != wantEOF || (!eof && err == nil) {
							t.Fatalf("db %d (%d, %d): GetBatch n=%d eof=%v err=%v; Get loop stopped at %d with %v", db, opFirst, opNext, n, eof, err, i, gerr)
						}
						break batches
					}
					getOp = opNext
					if i >= n {
						t.Fatalf("db %d (%d, %d): GetBatch n=%d eof=%v err=%v; Get loop has a record at %d", db, opFirst, opNext, n, eof, err, i)
					}
					// Cursor.Get returns no key for FirstDup and LastDup.
					if (op != FirstDup && op != LastDup) && !bytes.Equal(k, buf.Key(i)) || !bytes.Equal(v, buf.Val(i)) {
						t.Fatalf("db %d (%d, %d) pair %d: GetBatch %q=%x, Get %q=%x", db, opFirst, opNext, i, buf.Key(i), buf.Val(i), k, v)
					}
				}
				if n != buf.Cap() || eof || err != nil {
					t.Fatalf("db %d (%d, %d): GetBatch n=%d eof=%v err=%v, want a full buffer", db, opFirst, opNext, n, eof, err)
				}
			}
			buf.Close()
			batchCur.Close()
			getCur.Close()
		}
		txn.Abort()
	}
}

// After a scan to the end, the cursor must behave as after a Cursor.Get loop:
// the next Prev, Next, GetCurrent and Del see the same records.
func TestCursor_GetBatch_EndStateMatchesGet(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	env, _ := setup(t)
	for _, flags := range []uint{0, DupSort} {
		for _, numItems := range []int{1, 5, 300} {
			var db DBI
			if err := env.Update(func(txn *Txn) (err error) {
				db, err = txn.OpenDBISimple(fmt.Sprintf("testbatchend%d_%d", flags, numItems), Create|flags)
				if err != nil {
					return err
				}
				for i := range numItems {
					k := i
					if flags != 0 {
						k = i / 3
					}
					if err := txn.Put(db, fmt.Appendf(nil, "k%06d", k), fmt.Appendf(nil, "v%06d", i), 0); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			for _, ops := range [][2]uint{{First, Next}, {Last, Prev}, {First, NextNoDup}, {Last, PrevNoDup}, {FirstDup, NextDup}, {LastDup, PrevDup}} {
				for _, after := range []string{"P", "N", "C", "DC", "DN", "DP", "DDC"} {
					var got [2]string
					for mode := range got {
						got[mode] = runAfterScan(t, env, db, mode == 1, ops, after)
					}
					if got[0] != got[1] {
						t.Errorf("%d items, flags %d, ops %v, then %s:\n  Get loop: %s\n  GetBatch: %s", numItems, flags, ops, after, got[0], got[1])
					}
				}
			}
		}
	}
}

// runAfterScan scans db to the end with a Cursor.Get loop or with GetBatch,
// then runs the after ops (P=Prev, N=Next, C=GetCurrent, D=Del) and the
// number of records left, all in a write txn that is aborted at the end.
func runAfterScan(t *testing.T, env *Env, db DBI, batch bool, ops [2]uint, after string) string {
	t.Helper()
	txn, err := env.BeginTxn(nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer txn.Abort()
	cur, err := txn.OpenCursor(db)
	if err != nil {
		t.Fatal(err)
	}
	defer cur.Close()
	if ops[0] == FirstDup || ops[0] == LastDup {
		if _, _, err := cur.Get(nil, nil, First); err != nil {
			t.Fatal(err)
		}
	}
	if batch {
		buf := NewGetBatchBuffer(7)
		defer buf.Close()
		for op := ops[0]; ; op = ops[1] {
			if _, eof, err := cur.GetBatch(buf, op, ops[1]); eof || err != nil {
				break
			}
		}
	} else {
		for op := ops[0]; ; op = ops[1] {
			if _, _, err := cur.Get(nil, nil, op); err != nil {
				break
			}
		}
	}
	var sb strings.Builder
	for _, a := range after {
		if a == 'D' {
			fmt.Fprintf(&sb, "del:%v ", cur.Del(0))
			continue
		}
		k, v, err := cur.Get(nil, nil, map[rune]uint{'P': Prev, 'N': Next, 'C': GetCurrent}[a])
		fmt.Fprintf(&sb, "%c:%s=%s,%v ", a, k, v, err)
	}
	left := 0
	for op := uint(First); ; op = Next {
		if _, _, err := cur.Get(nil, nil, op); err != nil {
			break
		}
		left++
	}
	fmt.Fprintf(&sb, "left:%d", left)
	return sb.String()
}

// After a Del, the positioning ops must return what Cursor.Get returns from the
// same cursor state: the record they land on comes first in the batch.
func TestCursor_GetBatch_AfterDelMatchesGet(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	env, _ := setup(t)
	var db DBI
	if err := env.Update(func(txn *Txn) (err error) {
		db, err = txn.OpenDBISimple("testbatchafterdel", Create|DupSort)
		if err != nil {
			return err
		}
		if err := txn.Put(db, []byte("a"), []byte("v"), 0); err != nil {
			return err
		}
		for _, v := range []string{"v0", "v1", "v2"} {
			if err := txn.Put(db, []byte("b"), []byte(v), 0); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, ops := range [][2]uint{{LastDup, PrevDup}, {FirstDup, NextDup}, {GetCurrent, Next}, {GetCurrent, Prev}, {Next, Next}, {Prev, Prev}, {NextDup, NextDup}, {PrevDup, PrevDup}, {NextNoDup, NextNoDup}, {PrevNoDup, PrevNoDup}} {
		for _, size := range []int{1, 8} {
			var got [2]string
			for mode := range got {
				txn, err := env.BeginTxn(nil, 0)
				if err != nil {
					t.Fatal(err)
				}
				cur, err := txn.OpenCursor(db)
				if err != nil {
					t.Fatal(err)
				}
				if _, _, err := cur.Get([]byte("a"), nil, SetKey); err != nil {
					t.Fatal(err)
				}
				if err := cur.Del(0); err != nil {
					t.Fatal(err)
				}
				var sb strings.Builder
				if mode == 0 {
					for i, op := 0, ops[0]; i < size; i, op = i+1, ops[1] {
						k, v, err := cur.Get(nil, nil, op)
						if err != nil {
							fmt.Fprintf(&sb, "%v", err)
							break
						}
						if op == FirstDup || op == LastDup {
							k = []byte("b")
						}
						fmt.Fprintf(&sb, "%s=%s ", k, v)
					}
				} else {
					buf := NewGetBatchBuffer(size)
					n, eof, err := cur.GetBatch(buf, ops[0], ops[1])
					for i := range n {
						fmt.Fprintf(&sb, "%s=%s ", buf.Key(i), buf.Val(i))
					}
					if n < size {
						if eof {
							sb.WriteString(ErrNotFound.Error())
						} else {
							fmt.Fprintf(&sb, "%v", err)
						}
					}
					buf.Close()
				}
				got[mode] = sb.String()
				cur.Close()
				txn.Abort()
			}
			if got[0] != got[1] {
				t.Errorf("ops %v, batch %d after Del:\n  Get loop: %s\n  GetBatch: %s", ops, size, got[0], got[1])
			}
		}
	}
}
