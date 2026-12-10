package mdbx

import (
	"encoding/binary"
	"testing"
)

const pruneBenchDups = 64

func u64(i uint64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, i)
	return b
}

// fillPruneDBI creates a DupSort table with keys*dups pairs; both keys and values are 8-byte big-endian.
func fillPruneDBI(txn *Txn, keys, dups uint64) (DBI, error) {
	db, err := txn.OpenDBISimple("prune", Create|DupSort)
	if err != nil {
		return 0, err
	}
	c, err := txn.OpenCursor(db)
	if err != nil {
		return 0, err
	}
	defer c.Close()
	for k := range keys {
		for v := range dups {
			if err := c.Put(u64(k), u64(v), AppendDup|Append); err != nil {
				return 0, err
			}
		}
	}
	return db, nil
}

func benchPruneRead(b *testing.B, keys uint64, fn func(c *Cursor)) {
	b.Helper()
	env, _ := setup(b)
	var db DBI
	if err := env.Update(func(txn *Txn) (err error) {
		db, err = fillPruneDBI(txn, keys, pruneBenchDups)
		return err
	}); err != nil {
		b.Fatal(err)
	}
	if err := env.View(func(txn *Txn) error {
		c, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer c.Close()
		if _, _, err := c.Get(nil, nil, First); err != nil {
			return err
		}
		b.ReportAllocs()
		b.ResetTimer()
		fn(c)
		return nil
	}); err != nil {
		b.Fatal(err)
	}
}

func benchPruneWrite(b *testing.B, keys, dups uint64, fn func(c *Cursor)) {
	b.Helper()
	env, _ := setup(b)
	if err := env.Update(func(txn *Txn) error {
		db, err := fillPruneDBI(txn, keys, dups)
		if err != nil {
			return err
		}
		c, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer c.Close()
		if _, _, err := c.Get(nil, nil, First); err != nil {
			return err
		}
		b.ReportAllocs()
		b.ResetTimer()
		fn(c)
		b.StopTimer()
		return nil
	}); err != nil {
		b.Fatal(err)
	}
}

func BenchmarkCursorPrune(b *testing.B) {
	const keys = 1024
	keyBufs := make([][]byte, keys)
	for i := range keyBufs {
		keyBufs[i] = u64(uint64(i))
	}
	mid := u64(pruneBenchDups / 2)

	b.Run("SetRange", func(b *testing.B) {
		benchPruneRead(b, keys, func(c *Cursor) {
			for i := range b.N {
				if _, _, err := c.Get(keyBufs[i%keys], nil, SetRange); err != nil {
					b.Fatal(err)
				}
			}
		})
	})
	b.Run("GetBothRange", func(b *testing.B) {
		benchPruneRead(b, keys, func(c *Cursor) {
			for i := range b.N {
				if _, _, err := c.Get(keyBufs[i%keys], mid, GetBothRange); err != nil {
					b.Fatal(err)
				}
			}
		})
	})
	b.Run("GetBoth", func(b *testing.B) {
		benchPruneRead(b, keys, func(c *Cursor) {
			for i := range b.N {
				if _, _, err := c.Get(keyBufs[i%keys], mid, GetBoth); err != nil {
					b.Fatal(err)
				}
			}
		})
	})
	b.Run("NextNoDup", func(b *testing.B) {
		benchPruneRead(b, keys, func(c *Cursor) {
			for range b.N {
				if _, _, err := c.Get(nil, nil, NextNoDup); err != nil {
					if !IsNotFound(err) {
						b.Fatal(err)
					}
					if _, _, err := c.Get(nil, nil, First); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	})
	b.Run("NextDup", func(b *testing.B) {
		benchPruneRead(b, keys, func(c *Cursor) {
			for range b.N {
				if _, _, err := c.Get(nil, nil, NextDup); err != nil {
					if !IsNotFound(err) {
						b.Fatal(err)
					}
					if _, _, err := c.Get(nil, nil, FirstDup); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	})
	b.Run("FirstDup", func(b *testing.B) {
		benchPruneRead(b, keys, func(c *Cursor) {
			for range b.N {
				if _, _, err := c.Get(nil, nil, FirstDup); err != nil {
					b.Fatal(err)
				}
			}
		})
	})
	b.Run("LastDup", func(b *testing.B) {
		benchPruneRead(b, keys, func(c *Cursor) {
			for range b.N {
				if _, _, err := c.Get(nil, nil, LastDup); err != nil {
					b.Fatal(err)
				}
			}
		})
	})
	b.Run("Count", func(b *testing.B) {
		benchPruneRead(b, keys, func(c *Cursor) {
			for range b.N {
				if _, err := c.Count(); err != nil {
					b.Fatal(err)
				}
			}
		})
	})
	b.Run("DelCurrent", func(b *testing.B) {
		benchPruneWrite(b, 1, uint64(b.N), func(c *Cursor) {
			for range b.N {
				if err := c.Del(Current); err != nil {
					b.Fatal(err)
				}
			}
		})
	})
	b.Run("DelAllDups", func(b *testing.B) {
		benchPruneWrite(b, uint64(b.N), 4, func(c *Cursor) {
			for range b.N {
				if err := c.Del(AllDups); err != nil {
					b.Fatal(err)
				}
			}
		})
	})
	b.Run("DeleteExact", func(b *testing.B) {
		vals := make([][]byte, b.N)
		for i := range vals {
			vals[i] = u64(uint64(i))
		}
		benchPruneWrite(b, 1, uint64(b.N), func(c *Cursor) {
			for i := range b.N {
				if _, _, err := c.Get(keyBufs[0], vals[i], GetBoth); err != nil {
					b.Fatal(err)
				}
				if err := c.Del(Current); err != nil {
					b.Fatal(err)
				}
			}
		})
	})
}

func BenchmarkCursorPut(b *testing.B) {
	env, _ := setup(b)
	keys := make([][]byte, b.N)
	for i := range keys {
		keys[i] = u64(uint64(i))
	}
	if err := env.Update(func(txn *Txn) error {
		db, err := txn.OpenDBISimple("put", Create)
		if err != nil {
			return err
		}
		c, err := txn.OpenCursor(db)
		if err != nil {
			return err
		}
		defer c.Close()
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			if err := c.Put(keys[i], keys[i], Append); err != nil {
				return err
			}
		}
		b.StopTimer()
		return nil
	}); err != nil {
		b.Fatal(err)
	}
}
