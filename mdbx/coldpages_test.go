package mdbx

import (
	"encoding/binary"
	"runtime"
	"testing"
)

// coldPagesPairs are the pairs fillColdPages writes: plain keys, and dupsort keys where every tenth key has a nested
// tree of 2000 values.
func coldPagesPairs() (plain, dupKeys, dupVals [][]byte) {
	for i := range 5000 {
		plain = append(plain, binary.BigEndian.AppendUint64(nil, uint64(i)*7919))
	}
	for i := range 200 {
		n := 3
		if i%10 == 0 {
			n = 2000
		}
		for j := range n {
			dupKeys = append(dupKeys, binary.BigEndian.AppendUint32(nil, uint32(i)))
			dupVals = append(dupVals, binary.BigEndian.AppendUint64(nil, uint64(j)))
		}
	}
	return plain, dupKeys, dupVals
}

func fillColdPages(t *testing.T, txn *Txn) (plainDBI, dupDBI DBI) {
	t.Helper()
	plainDBI, err := txn.OpenDBISimple("plain", Create)
	if err != nil {
		t.Fatal(err)
	}
	dupDBI, err = txn.OpenDBISimple("dup", Create|DupSort)
	if err != nil {
		t.Fatal(err)
	}
	plain, dupKeys, dupVals := coldPagesPairs()
	for _, k := range plain {
		if err := txn.Put(plainDBI, k, make([]byte, 100), 0); err != nil {
			t.Fatal(err)
		}
	}
	for i, k := range dupKeys {
		if err := txn.Put(dupDBI, k, dupVals[i], 0); err != nil {
			t.Fatal(err)
		}
	}
	return plainDBI, dupDBI
}

func coldPages(t *testing.T, txn *Txn, dbi DBI, keys, vals [][]byte) []uint32 {
	t.Helper()
	c, err := txn.OpenCursor(dbi)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	pgnos, items, err := c.ColdPages(keys, vals, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(pgnos) != len(items) {
		t.Fatalf("%d pages, %d items", len(pgnos), len(items))
	}
	return pgnos
}

// A freshly written database is in the page cache, and a write txn reads its dirty pages from memory.
func TestCursorColdPagesResident(t *testing.T) {
	for _, flags := range []uint{0, WriteMap} {
		env, _ := setupFlags(t, flags, Default)
		plain, dupKeys, dupVals := coldPagesPairs()
		runtime.LockOSThread()
		txn, err := env.BeginTxn(nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		plainDBI, dupDBI := fillColdPages(t, txn)
		for _, vals := range [][][]byte{nil, dupVals} {
			if p := coldPages(t, txn, dupDBI, dupKeys, vals); len(p) != 0 {
				t.Fatalf("flags %x: dirty dupsort pages reported cold: %v", flags, p)
			}
		}
		if p := coldPages(t, txn, plainDBI, plain, nil); len(p) != 0 {
			t.Fatalf("flags %x: dirty pages reported cold: %v", flags, p)
		}
		if _, err := txn.Commit(); err != nil {
			t.Fatal(err)
		}
		runtime.UnlockOSThread()
		if err := env.View(func(txn *Txn) error {
			if p := coldPages(t, txn, dupDBI, dupKeys, dupVals); len(p) != 0 {
				t.Fatalf("flags %x: dupsort pages reported cold: %v", flags, p)
			}
			if p := coldPages(t, txn, plainDBI, plain, nil); len(p) != 0 {
				t.Fatalf("flags %x: pages reported cold: %v", flags, p)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCursorColdPagesEmptyTree(t *testing.T) {
	env, _ := setup(t)
	if err := env.Update(func(txn *Txn) error {
		dbi, err := txn.OpenDBISimple("empty", Create|DupSort)
		if err != nil {
			return err
		}
		if p := coldPages(t, txn, dbi, [][]byte{{1}, {}}, nil); len(p) != 0 {
			t.Fatalf("empty tree: %v", p)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
