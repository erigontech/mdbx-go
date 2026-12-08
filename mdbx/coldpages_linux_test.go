package mdbx

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"golang.org/x/sys/unix"
)

// After the pages ColdPages returns are read, round after round, the reads a Put does take no major fault.
func TestCursorColdPagesEvicted(t *testing.T) {
	dir := t.TempDir()
	env, err := NewEnv(Default)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.SetOption(OptMaxDB, 8); err != nil {
		t.Fatal(err)
	}
	if err := env.Open(dir, 0, 0o664); err != nil {
		t.Fatal(err)
	}
	if err := env.Update(func(txn *Txn) error {
		fillColdPages(t, txn)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.Close(); err != nil {
		t.Fatal(err)
	}

	f, err := os.Open(filepath.Join(dir, "mdbx.dat"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_DONTNEED); err != nil {
		t.Fatal(err)
	}
	if err := unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_RANDOM); err != nil {
		t.Fatal(err)
	}

	env, err = NewEnv(Default)
	if err != nil {
		t.Fatal(err)
	}
	defer env.Close()
	if err := env.SetOption(OptMaxDB, 8); err != nil {
		t.Fatal(err)
	}
	if err := env.Open(dir, NoReadahead|Readonly, 0o664); err != nil {
		t.Fatal(err)
	}
	stat, err := env.Stat()
	if err != nil {
		t.Fatal(err)
	}
	plain, dupKeys, dupVals := coldPagesPairs()

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	txn, err := env.BeginTxn(nil, Readonly)
	if err != nil {
		t.Fatal(err)
	}
	defer txn.Abort()
	plainDBI, err := txn.OpenDBISimple("plain", 0)
	if err != nil {
		t.Fatal(err)
	}
	dupDBI, err := txn.OpenDBISimple("dup", DupSort)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		dbi        DBI
		keys, vals [][]byte
	}{{plainDBI, plain, nil}, {dupDBI, dupKeys, dupVals}} {
		c, err := txn.OpenCursor(tc.dbi)
		if err != nil {
			t.Fatal(err)
		}
		keys, vals := tc.keys, tc.vals
		read := 0
		for round := 0; len(keys) > 0; round++ {
			if round > 8 {
				t.Fatalf("still %d cold pairs after %d rounds", len(keys), round)
			}
			pgnos, items, err := c.ColdPages(keys, vals, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			slices.Sort(pgnos)
			pgnos = slices.Compact(pgnos)
			buf := make([]byte, stat.PSize)
			for _, p := range pgnos {
				if _, err := f.ReadAt(buf, int64(p)*int64(stat.PSize)); err != nil {
					t.Fatal(err)
				}
			}
			read += len(pgnos)
			var nextKeys, nextVals [][]byte
			for _, i := range slices.Compact(items) {
				nextKeys = append(nextKeys, keys[i])
				if vals != nil {
					nextVals = append(nextVals, vals[i])
				}
			}
			keys, vals = nextKeys, nextVals
		}
		if read == 0 {
			t.Fatal("no page was cold after eviction")
		}

		before := majorFaults(t)
		for i, k := range tc.keys {
			if _, _, err := c.Get(k, nil, Set); err != nil {
				t.Fatal(err)
			}
			if tc.vals != nil {
				if _, _, err := c.Get(k, tc.vals[i], GetBothRange); err != nil {
					t.Fatal(err)
				}
			}
		}
		if faults := majorFaults(t) - before; faults != 0 {
			t.Fatalf("%d major faults after reading %d cold pages", faults, read)
		}
		c.Close()
	}
}

func majorFaults(t *testing.T) int64 {
	t.Helper()
	var ru unix.Rusage
	if err := unix.Getrusage(unix.RUSAGE_THREAD, &ru); err != nil {
		t.Fatal(err)
	}
	return ru.Majflt
}
