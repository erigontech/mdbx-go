package mdbx

/*
#include "mdbxgo.h"
*/
import "C"
import "unsafe"

// PutBatch collects key/value pairs for Cursor.PutBatch. Add copies the
// pairs, so the caller may reuse its buffers. Not safe for concurrent use.
type PutBatch struct {
	data []byte
	lens []C.size_t
}

func (b *PutBatch) Add(key, val []byte) {
	b.data = append(append(b.data, key...), val...)
	b.lens = append(b.lens, C.size_t(len(key)), C.size_t(len(val)))
}

func (b *PutBatch) Len() int { return len(b.lens) / 2 }

func (b *PutBatch) Reset() {
	b.data = b.data[:0]
	b.lens = b.lens[:0]
}

// PutBatch puts every pair of b in order with one cgo call, as Put would with
// the same flags. On error n pairs were put and pair n failed.
func (c *Cursor) PutBatch(b *PutBatch, flags uint) (n int, err error) {
	if c._c == nil || c.txn == nil {
		return 0, operrno("mdbx_cursor_put", C.MDBX_EINVAL)
	}
	if b.Len() == 0 {
		return 0, nil
	}
	var d *C.char
	if len(b.data) > 0 {
		d = (*C.char)(unsafe.Pointer(&b.data[0]))
	}
	r := C.mdbxgo_cursor_put_batch(c._c, d, &b.lens[0], C.size_t(b.Len()), C.MDBX_put_flags_t(flags))
	return int(r.val), operrno("mdbx_cursor_put", r.err)
}
