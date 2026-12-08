package mdbx

/*
#include <stdlib.h>
#include "mdbxgo.h"
*/
import "C"
import "unsafe"

// GetBatchBuffer is a reusable buffer of MDBX_val (key, value) pairs for
// Cursor.GetBatch. It lives in C memory so cgo does not scan it for Go
// pointers on every call. Reusable across cursors and transactions; not safe
// for concurrent use. Close releases the C allocation. Must not be copied
// after first use: both copies would free the same allocation.
type GetBatchBuffer struct {
	noCopy noCopy

	ptr  *C.MDBX_val
	size int
	n    int // pairs filled by the most recent GetBatch
}

// maxBatchPairs bounds GetBatchBuffer sizes to 1Mi pairs (a 32MiB buffer on
// 64-bit). It keeps the calloc byte count (2 * numPairs * sizeof(MDBX_val))
// at or below 32MiB even with 32-bit size_t/int, so neither multiplication
// can overflow on any platform.
const maxBatchPairs = 1024 * 1024

// NewGetBatchBuffer allocates a buffer holding numPairs key/value pairs
// (64-512 is a reasonable range). It panics if numPairs is outside
// [1, maxBatchPairs] or the allocation fails.
func NewGetBatchBuffer(numPairs int) *GetBatchBuffer {
	if numPairs < 1 || numPairs > maxBatchPairs {
		panic("mdbx: NewGetBatchBuffer: number of pairs out of range")
	}
	p := C.calloc(C.size_t(2*numPairs), C.size_t(unsafe.Sizeof(C.MDBX_val{})))
	if p == nil {
		panic("mdbx: NewGetBatchBuffer: OOM")
	}
	return &GetBatchBuffer{ptr: (*C.MDBX_val)(p), size: numPairs}
}

// Close releases the C allocation. No-op if already closed. Later Key/Val
// calls panic; slices already returned are unaffected, see Key.
func (b *GetBatchBuffer) Close() {
	if b.ptr != nil {
		C.free(unsafe.Pointer(b.ptr))
		b.ptr = nil
		b.size = 0
		b.n = 0 // there is no last fill to report anymore
	}
}

// Cap returns the buffer capacity in key/value pairs.
func (b *GetBatchBuffer) Cap() int { return b.size }

func (b *GetBatchBuffer) at(pair, slot int) *C.MDBX_val {
	if b.ptr == nil {
		panic("mdbx: GetBatchBuffer: use after Close")
	}
	// Bound by the last fill count, not the capacity: entries past b.n hold
	// stale pointers from earlier fills. Entries within it are not checked
	// against the txn: once that ends they dangle, see Key.
	if pair < 0 || pair >= b.n {
		panic("mdbx: GetBatchBuffer: index out of range of the last GetBatch fill")
	}
	return (*C.MDBX_val)(unsafe.Add(unsafe.Pointer(b.ptr), uintptr(2*pair+slot)*unsafe.Sizeof(C.MDBX_val{})))
}

// Key returns the i-th key of the most recent GetBatch (i < its pair count).
// Zero-copy view into libmdbx's page, not into this buffer: read-only and
// valid until the txn ends or, in a write txn, the next update operation
// (any Put/Del can shift the page, so the batch's other views then point at
// neighbouring records — copy them first to delete or rewrite a scanned
// range). Refilling or closing the buffer does not affect slices already
// returned.
//
// For FirstDup, LastDup, NextDup and PrevDup, mdbx_cursor_get promises the
// value only, so treat the key as unspecified — the caller already knows it
// from the Get that positioned the cursor.
func (b *GetBatchBuffer) Key(i int) []byte { return castToBytes(b.at(i, 0)) }

// Val returns the i-th value of the most recent GetBatch. See Key.
func (b *GetBatchBuffer) Val(i int) []byte { return castToBytes(b.at(i, 1)) }

// batchFirstOpOK and batchNextOpOK report whether an op can be driven without
// an input key/value: the start_op/turn_op sets libmdbx accepts for
// mdbx_cursor_scan (mdbx.h), minus the *_MULTIPLE ops. Allow-lists, so an
// unknown or out-of-range op value is rejected too. A positioning op is a
// start op only: GetCurrent as opNext would restream the same record until
// the buffer filled, First would rewind on every step.
//
// *_MULTIPLE stay out because a page per cgo call needs no batching and
// NEXT_MULTIPLE does not check its preconditions: it segfaults on a fresh
// cursor over a single-value key and returns empty pages without DupFixed.
func batchFirstOpOK(op uint) bool {
	switch op {
	case First, FirstDup, Last, LastDup, GetCurrent:
		return true
	default:
		// Continuing a scan hands the previous call's opNext back as opFirst.
		return batchNextOpOK(op)
	}
}

func batchNextOpOK(op uint) bool {
	switch op {
	case Next, NextDup, NextNoDup, Prev, PrevDup, PrevNoDup:
		return true
	default:
		return false
	}
}

// GetBatch fetches up to buf.Cap() key/value pairs in one cgo call: the first
// record with opFirst, the rest with opNext. It amortizes cgo overhead over
// large scans.
//
// There is no way to pass a search key or value, so opFirst and opNext are
// restricted to the ops mdbx_cursor_get answers without one:
//
//	opFirst: First, FirstDup, Last, LastDup, GetCurrent — or any opNext value,
//	         which is how a scan continues past the first batch
//	opNext:  Next, NextDup, NextNoDup, Prev, PrevDup, PrevNoDup
//
// Anything else (Set, SetKey, SetRange, GetBoth, GetBothRange, SetLowerBound,
// SetUpperBound and the Key*/ExactKeyValue*/Pair* seeks) is rejected with
// EINVAL (ERROR_INVALID_PARAMETER on Windows) rather than searched for with an
// empty key, which reads as a plausible wrong answer: Set matches nothing and
// looks like a clean EOF, SetRange silently rewinds to the first key. For a
// ranged scan, position the cursor with Get and batch with (GetCurrent, Next).
//
// The *_MULTIPLE ops are rejected too: one page per call needs no batching,
// use Cursor.Get for them.
//
// n is the number of pairs stored (read via buf.Key/Val). The first n pairs
// are valid even when err != nil (the error came from the step after them).
// eof is true when iteration was exhausted before the buffer filled;
// otherwise continue with c.GetBatch(buf, opNext, opNext). GetCurrent,
// FirstDup and LastDup on a cursor that points nowhere return the
// MDBX_ENODATA error, as Cursor.Get does.
//
// GetBatch leaves the cursor on the last stored pair, not on the one being
// handled, so cursor ops in the handler (Del, PutCurrent, GetCurrent, any
// reposition) act on the wrong record and break the continuation.
//
//	buf := mdbx.NewGetBatchBuffer(256)
//	defer buf.Close()
//	for opFirst := uint(mdbx.First); ; opFirst = mdbx.Next {
//		n, eof, err := cur.GetBatch(buf, opFirst, mdbx.Next)
//		for i := 0; i < n; i++ {
//			handle(buf.Key(i), buf.Val(i))
//		}
//		if err != nil {
//			return err
//		}
//		if eof {
//			break
//		}
//	}
func (c *Cursor) GetBatch(buf *GetBatchBuffer, opFirst, opNext uint) (n int, eof bool, err error) {
	if buf != nil {
		// An errored call must not leave the buffer reporting entries from a
		// previous fill (possibly views of an already-ended transaction).
		buf.n = 0
	}
	if c == nil || c._c == nil || buf == nil || buf.ptr == nil {
		return 0, false, operrno("mdbx_cursor_get", C.MDBX_EINVAL)
	}
	if !batchFirstOpOK(opFirst) || !batchNextOpOK(opNext) {
		return 0, false, operrno("mdbx_cursor_get", C.MDBX_EINVAL)
	}
	return c.getBatch(buf, opFirst, opNext)
}

// getBatch is GetBatch without the argument and op checks.
func (c *Cursor) getBatch(buf *GetBatchBuffer, opFirst, opNext uint) (n int, eof bool, err error) {
	r := C.mdbxgo_cursor_get_batch(
		c._c, buf.ptr, C.size_t(buf.size),
		C.MDBX_cursor_op(opFirst), C.MDBX_cursor_op(opNext),
	)
	n = int(r.val)
	buf.n = n
	switch {
	case r.err == success:
		return n, false, nil
	// ENODATA from a positioning op means the cursor points nowhere, not EOF.
	case r.err == C.MDBX_NOTFOUND, r.err == C.MDBX_ENODATA && batchNextOpOK(opFirst):
		return n, true, nil
	default:
		// A mid-batch error may still have produced the first n valid pairs.
		return n, false, operrno("mdbx_cursor_get", r.err)
	}
}
