/* lmdbgo.c
 * Helper utilities for github.com/bmatsuo/lmdb-go/lmdb
 * */
#include <string.h>
#include <stdio.h>
#include "_cgo_export.h"
#include "mdbxgo.h"

#define MDBXGO_SET_VAL(val, size, data) \
    *(val) = (MDBX_val){ .iov_len = (size), .iov_base = (data) }

#define MDBXGO_SET_VAL_RESULT(r, key, val) \
    do { \
        (r).kbase = (key).iov_base; (r).klen = (key).iov_len; \
        (r).vbase = (val).iov_base; (r).vlen = (val).iov_len; \
    } while (0)

uint64_t mdbxgo_tid_to_u64(mdbx_tid_t tid) {
    return (uint64_t)(uintptr_t)tid;
}

uint64_t mdbxgo_tid_txn_parked(void) {
    return mdbxgo_tid_to_u64((mdbx_tid_t)(uintptr_t)UINT64_MAX);
}

uint64_t mdbxgo_tid_txn_ousted(void) {
    return mdbxgo_tid_to_u64((mdbx_tid_t)(uintptr_t)(UINT64_MAX - 1));
}

int mdbxgo_reader_list_proxy(void *ctx, int num, int slot, mdbx_pid_t pid, mdbx_tid_t thread, uint64_t txnid,
                             uint64_t lag, size_t bytes_used, size_t bytes_retained) {
    return mdbxgoMDBReaderListBridge((size_t)ctx, num, slot, pid, mdbxgo_tid_to_u64(thread), txnid, lag, bytes_used,
                                     bytes_retained);
}

int mdbxgo_reader_list(MDBX_env *env, size_t ctx) {
    // List readers using a static proxy function that does dynamic dispatch on
    // ctx in Go without passing Go pointers through C.
    return mdbx_reader_list(env, &mdbxgo_reader_list_proxy, (void *)ctx);
}

int mdbxgo_del(uintptr_t txn, MDBX_dbi dbi, char *kdata, size_t kn, char *vdata, size_t vn) {
    MDBX_val key, val;
    MDBXGO_SET_VAL(&key, kn, kdata);
    if (vdata) {
        MDBXGO_SET_VAL(&val, vn, vdata);
        return mdbx_del((MDBX_txn *)txn, dbi, &key, &val);
    }
    return mdbx_del((MDBX_txn *)txn, dbi, &key, NULL);
}

mdbxgo_val_result mdbxgo_get(uintptr_t txn, MDBX_dbi dbi, char *kdata, size_t kn) {
    mdbxgo_val_result r = {0};
    MDBX_val key, val = {0};
    MDBXGO_SET_VAL(&key, kn, kdata);
    r.err = mdbx_get((MDBX_txn *)txn, dbi, &key, &val);
    r.vbase = val.iov_base;
    r.vlen = val.iov_len;
    return r;
}

int mdbxgo_put2(uintptr_t txn, MDBX_dbi dbi, char *kdata, size_t kn, char *vdata, size_t vn, MDBX_put_flags_t flags) {
    MDBX_val key, val;
    MDBXGO_SET_VAL(&key, kn, kdata);
    MDBXGO_SET_VAL(&val, vn, vdata);
    return mdbx_put((MDBX_txn *)txn, dbi, &key, &val, flags);
}

int mdbxgo_put1(MDBX_txn *txn, MDBX_dbi dbi, char *kdata, size_t kn, MDBX_val *val, MDBX_put_flags_t flags) {
    MDBX_val key;
    MDBXGO_SET_VAL(&key, kn, kdata);
    return mdbx_put(txn, dbi, &key, val, flags);
}

int mdbxgo_cursor_put2(uintptr_t cur, char *kdata, size_t kn, char *vdata, size_t vn, MDBX_put_flags_t flags) {
    MDBX_val key, val;
    MDBXGO_SET_VAL(&key, kn, kdata);
    MDBXGO_SET_VAL(&val, vn, vdata);
    return mdbx_cursor_put((MDBX_cursor *)cur, &key, &val, flags);
}

int mdbxgo_cursor_put1(MDBX_cursor *cur, char *kdata, size_t kn, MDBX_val *val, MDBX_put_flags_t flags) {
    MDBX_val key;
    MDBXGO_SET_VAL(&key, kn, kdata);
    return mdbx_cursor_put(cur, &key, val, flags);
}

int mdbxgo_cursor_putmulti(MDBX_cursor *cur, char *kdata, size_t kn, char *vdata, size_t vn, size_t vstride, MDBX_put_flags_t flags) {
    MDBX_val key, val[2];
    MDBXGO_SET_VAL(&key, kn, kdata);
    MDBXGO_SET_VAL(&(val[0]), vstride, vdata);
    MDBXGO_SET_VAL(&(val[1]), vn, 0);
    return mdbx_cursor_put(cur, &key, &val[0], flags);
}

mdbxgo_val_result mdbxgo_cursor_get_empty(uintptr_t cur, MDBX_cursor_op op) {
    mdbxgo_val_result r = {0};
    MDBX_val key = {0}, val = {0};
    r.err = mdbx_cursor_get((MDBX_cursor *)cur, &key, &val, op);
    MDBXGO_SET_VAL_RESULT(r, key, val);
    return r;
}

mdbxgo_val_result mdbxgo_cursor_get_val(uintptr_t cur, char *kdata, size_t kn, char *vdata, size_t vn, MDBX_cursor_op op) {
    mdbxgo_val_result r = {0};
    MDBX_val key = {0}, val = {0};
    /* libmdbx tells "no value" by a NULL iov_base, so empty Go slices must arrive as NULL. */
    MDBXGO_SET_VAL(&key, kn, kn ? kdata : NULL);
    MDBXGO_SET_VAL(&val, vn, vn ? vdata : NULL);
    r.err = mdbx_cursor_get((MDBX_cursor *)cur, &key, &val, op);
    MDBXGO_SET_VAL_RESULT(r, key, val);
    return r;
}

int mdbxgo_cursor_del(uintptr_t cur, MDBX_put_flags_t flags) {
    return mdbx_cursor_del((MDBX_cursor *)cur, flags);
}

/* Compare two items lexically */
// static int __hot cmp_lexical(const MDBX_val *a, const MDBX_val *b) {
//   if (a->iov_len == b->iov_len)
//     return memcmp(a->iov_base, b->iov_base, a->iov_len);
//
//   const int diff_len = (a->iov_len < b->iov_len) ? -1 : 1;
//   const size_t shortest = (a->iov_len < b->iov_len) ? a->iov_len : b->iov_len;
//   int diff_data = memcmp(a->iov_base, b->iov_base, shortest);
//   return likely(diff_data) ? diff_data : diff_len;
// }

/* mdbxgo_cursor_put_reserve performs an MDBX_RESERVE put and returns the
 * reserved buffer by value, so the Go side needs no MDBX_val out-parameter
 * (and thus no per-Txn scratch field). */
mdbxgo_val_result mdbxgo_cursor_put_reserve(MDBX_cursor *cur, char *kdata, size_t kn, size_t vn, MDBX_put_flags_t flags) {
    mdbxgo_val_result r = {0};
    MDBX_val key, val;
    MDBXGO_SET_VAL(&key, kn, kdata);
    MDBXGO_SET_VAL(&val, vn, 0);
    r.err = mdbx_cursor_put(cur, &key, &val, flags | MDBX_RESERVE);
    r.vbase = val.iov_base;
    r.vlen = val.iov_len;
    return r;
}

mdbxgo_size_result mdbxgo_cursor_count(uintptr_t cur) {
    mdbxgo_size_result r = {0};
    r.err = mdbx_cursor_count((MDBX_cursor *)cur, &r.val);
    return r;
}

/* Compares v with the bound b in the default value order of a DupSort table:
 * memcmp over the shorter length, then the shorter one first. So a bound works
 * as a prefix: every value that starts with b compares at or above b. */
static inline int mdbxgo_cmp_bound(const MDBX_val *v, const char *b, size_t bn) {
    size_t n = v->iov_len < bn ? v->iov_len : bn;
    int c = n ? memcmp(v->iov_base, b, n) : 0;
    if (c != 0)
        return c;
    return (v->iov_len > bn) - (v->iov_len < bn);
}

static inline bool mdbxgo_at_or_above_from(const mdbxgo_prune_bounds *b, const MDBX_val *v) {
    return mdbxgo_cmp_bound(v, b->from, b->from_n) >= 0;
}

static inline bool mdbxgo_below_to(const mdbxgo_prune_bounds *b, const MDBX_val *v) {
    return !b->has_to || mdbxgo_cmp_bound(v, b->to, b->to_n) < 0;
}

/* Deletes the current key with all its values. */
static int mdbxgo_prune_whole_key(MDBX_cursor *cur, mdbxgo_prune_result *r) {
    size_t vals = 0;
    int rc = mdbx_cursor_count(cur, &vals);
    if (rc == MDBX_SUCCESS)
        rc = mdbx_cursor_del(cur, MDBX_ALLDUPS);
    if (rc != MDBX_SUCCESS)
        return rc;
    if (vals > 1)
        r->deleted_dups += vals;
    r->deleted_vals += vals;
    return MDBX_SUCCESS;
}

/* Deletes the values of the current key in [from, to). The values are sorted,
 * so the first one at or above to ends the walk. */
static int mdbxgo_prune_values_in_range(MDBX_cursor *cur, const mdbxgo_prune_bounds *b, mdbxgo_prune_result *r) {
    MDBX_val key = {0}, val = {0};
    int rc = mdbx_cursor_get(cur, &key, &val, MDBX_FIRST_DUP);
    for (; rc == MDBX_SUCCESS; rc = mdbx_cursor_get(cur, &key, &val, MDBX_NEXT_DUP)) {
        if (!mdbxgo_below_to(b, &val))
            return MDBX_SUCCESS;
        if (!mdbxgo_at_or_above_from(b, &val))
            continue;
        rc = mdbx_cursor_del(cur, MDBX_CURRENT);
        if (rc != MDBX_SUCCESS)
            return rc;
        r->deleted_vals++;
    }
    return rc == MDBX_NOTFOUND ? MDBX_SUCCESS : rc;
}

/* Prunes the key the cursor rests on. first_val is the first value of that key. */
static int mdbxgo_prune_key(MDBX_cursor *cur, const MDBX_val *first_val, const mdbxgo_prune_bounds *b, mdbxgo_prune_result *r) {
    /* The values are sorted, so the first and the last value bound the key. */
    MDBX_val key = {0}, last_val = {0};
    int rc = mdbx_cursor_get(cur, &key, &last_val, MDBX_LAST_DUP);
    if (rc != MDBX_SUCCESS)
        return rc;

    if (!mdbxgo_at_or_above_from(b, &last_val) || !mdbxgo_below_to(b, first_val))
        return MDBX_SUCCESS;
    if (mdbxgo_at_or_above_from(b, first_val) && mdbxgo_below_to(b, &last_val))
        return mdbxgo_prune_whole_key(cur, r);
    return mdbxgo_prune_values_in_range(cur, b, r);
}

mdbxgo_prune_result mdbxgo_cursor_prune_dups(MDBX_cursor *cur, mdbxgo_prune_bounds b, uint64_t max_keys) {
    mdbxgo_prune_result r = {0};
    if (max_keys == 0) {
        r.err = MDBX_EINVAL;
        return r;
    }
    /* The bounds compare bytewise, so the table must sort its values the same way. */
    unsigned flags = 0, state = 0;
    r.err = mdbx_dbi_flags_ex(mdbx_cursor_txn(cur), mdbx_cursor_dbi(cur), &flags, &state);
    if (r.err != MDBX_SUCCESS)
        return r;
    if (flags & (MDBX_REVERSEDUP | MDBX_INTEGERDUP)) {
        r.err = MDBX_INCOMPATIBLE;
        return r;
    }
    MDBX_val key = {0}, val = {0};

    /* MDBX_FIRST_DUP: the caller may have left the cursor on any value of the key. */
    int rc = mdbx_cursor_get(cur, &key, &val, MDBX_FIRST_DUP);
    for (; rc == MDBX_SUCCESS && r.scanned_keys < max_keys; rc = mdbx_cursor_get(cur, &key, &val, MDBX_NEXT_NODUP)) {
        r.scanned_keys++;
        r.err = mdbxgo_prune_key(cur, &val, &b, &r);
        if (r.err != MDBX_SUCCESS)
            return r;
    }
    r.done = rc == MDBX_NOTFOUND || rc == MDBX_ENODATA;
    if (!r.done)
        r.err = rc; /* MDBX_SUCCESS when max_keys ended the scan */
    return r;
}

mdbxgo_u64_result mdbxgo_cursor_bunch_delete(MDBX_cursor *cur, MDBX_bunch_action_t mode) {
    mdbxgo_u64_result r = {0};
    r.err = mdbx_cursor_bunch_delete(cur, mode, &r.val);
    return r;
}

mdbxgo_u64_result mdbxgo_cursor_delete_range(MDBX_cursor *begin, MDBX_cursor *end, bool end_including) {
    mdbxgo_u64_result r = {0};
    r.err = mdbx_cursor_delete_range(begin, end, end_including, &r.val);
    return r;
}

mdbxgo_ptrdiff_result mdbxgo_estimate_distance(const MDBX_cursor *first, const MDBX_cursor *last) {
    mdbxgo_ptrdiff_result r = {0};
    r.err = mdbx_estimate_distance(first, last, &r.val);
    return r;
}

mdbxgo_ptrdiff_result mdbxgo_cursor_distance(const MDBX_cursor *first, const MDBX_cursor *last, unsigned deepness) {
    mdbxgo_ptrdiff_result r = {0};
    intptr_t d = 0;
    r.err = mdbx_cursor_distance(first, last, &d, deepness);
    r.val = d;
    return r;
}

mdbxgo_ptrdiff_result mdbxgo_estimate_move(MDBX_cursor *cur, char *kdata, size_t kn, char *vdata, size_t vn, MDBX_cursor_op move_op) {
    mdbxgo_ptrdiff_result r = {0};
    MDBX_val key, data;
    MDBX_val *k = NULL, *d = NULL;
    if (kdata) { MDBXGO_SET_VAL(&key, kn, kdata); k = &key; }
    if (vdata) { MDBXGO_SET_VAL(&data, vn, vdata); d = &data; }
    r.err = mdbx_estimate_move(cur, k, d, move_op, &r.val);
    return r;
}

mdbxgo_ptrdiff_result mdbxgo_estimate_range(MDBX_txn *txn, MDBX_dbi dbi,
                                            char *begin_kdata, size_t begin_kn, char *begin_vdata, size_t begin_vn,
                                            char *end_kdata, size_t end_kn, char *end_vdata, size_t end_vn) {
    mdbxgo_ptrdiff_result r = {0};
    MDBX_val begin_key, begin_data, end_key, end_data;
    MDBX_val *bk = NULL, *bd = NULL, *ek = NULL, *ed = NULL;
    if (begin_kdata) { MDBXGO_SET_VAL(&begin_key, begin_kn, begin_kdata); bk = &begin_key; }
    if (begin_vdata) { MDBXGO_SET_VAL(&begin_data, begin_vn, begin_vdata); bd = &begin_data; }
    if (end_kdata)   { MDBXGO_SET_VAL(&end_key, end_kn, end_kdata);       ek = &end_key; }
    if (end_vdata)   { MDBXGO_SET_VAL(&end_data, end_vn, end_vdata);       ed = &end_data; }
    r.err = mdbx_estimate_range(txn, dbi, bk, bd, ek, ed, &r.val);
    return r;
}

mdbxgo_u64_result mdbxgo_dbi_sequence(MDBX_txn *txn, MDBX_dbi dbi, uint64_t increment) {
    mdbxgo_u64_result r = {0};
    r.err = mdbx_dbi_sequence(txn, dbi, &r.val, increment);
    return r;
}

mdbxgo_u64_result mdbxgo_env_get_option(MDBX_env *env, MDBX_option_t option) {
    mdbxgo_u64_result r = {0};
    r.err = mdbx_env_get_option(env, option, &r.val);
    return r;
}

mdbxgo_uint_result mdbxgo_env_get_syncperiod(MDBX_env *env) {
    mdbxgo_uint_result r = {0};
    r.err = mdbx_env_get_syncperiod(env, &r.val);
    return r;
}

mdbxgo_size_result mdbxgo_env_get_syncbytes(MDBX_env *env) {
    mdbxgo_size_result r = {0};
    r.err = mdbx_env_get_syncbytes(env, &r.val);
    return r;
}

mdbxgo_int_result mdbxgo_reader_check(MDBX_env *env) {
    mdbxgo_int_result r = {0};
    r.err = mdbx_reader_check(env, &r.val);
    return r;
}

mdbxgo_uint_result mdbxgo_env_get_flags(MDBX_env *env) {
    mdbxgo_uint_result r = {0};
    r.err = mdbx_env_get_flags(env, &r.val);
    return r;
}

mdbxgo_uint_result mdbxgo_dbi_flags(MDBX_txn *txn, MDBX_dbi dbi) {
    mdbxgo_uint_result r = {0};
    r.err = mdbx_dbi_flags(txn, dbi, &r.val);
    return r;
}

mdbxgo_sysraminfo_result mdbxgo_get_sysraminfo(void) {
    mdbxgo_sysraminfo_result r = {0};
    r.err = mdbx_get_sysraminfo(&r.pageSize, &r.totalPages, &r.availPages);
    return r;
}

mdbxgo_uint_result mdbxgo_dbi_open(MDBX_txn *txn, const char *name, MDBX_db_flags_t flags) {
    mdbxgo_uint_result r = {0};
    MDBX_dbi dbi = 0;
    r.err = mdbx_dbi_open(txn, name, flags, &dbi);
    if (r.err == MDBX_SUCCESS) {
        r.val = dbi;
    }
    return r;
}

mdbxgo_uint_result mdbxgo_dbi_open_ex(MDBX_txn *txn, const char *name, MDBX_db_flags_t flags, MDBX_cmp_func *cmp, MDBX_cmp_func *dcmp) {
    mdbxgo_uint_result r = {0};
    MDBX_dbi dbi = 0;
    r.err = mdbx_dbi_open_ex(txn, name, flags, &dbi, cmp ? *cmp : NULL, dcmp ? *dcmp : NULL);
    if (r.err == MDBX_SUCCESS) {
        r.val = dbi;
    }
    return r;
}

mdbxgo_commit_result mdbxgo_txn_commit_ex(uintptr_t txn) {
    mdbxgo_commit_result r = {0};
    r.err = mdbx_txn_commit_ex((MDBX_txn *)txn, &r.lat);
    return r;
}

mdbxgo_txn_result mdbxgo_txn_begin(uintptr_t env, uintptr_t parent, MDBX_txn_flags_t flags) {
    mdbxgo_txn_result r = {0};
    r.err = mdbx_txn_begin((MDBX_env *)env, (MDBX_txn *)parent, flags, &r.txn);
    return r;
}

int mdbxgo_txn_abort(uintptr_t txn) { return mdbx_txn_abort((MDBX_txn *)txn); }
int mdbxgo_txn_reset(uintptr_t txn) { return mdbx_txn_reset((MDBX_txn *)txn); }
int mdbxgo_txn_renew(uintptr_t txn) { return mdbx_txn_renew((MDBX_txn *)txn); }

mdbxgo_cursor_result mdbxgo_cursor_open(uintptr_t txn, MDBX_dbi dbi) {
    mdbxgo_cursor_result r = {0};
    r.err = mdbx_cursor_open((MDBX_txn *)txn, dbi, &r.cur);
    return r;
}

void mdbxgo_cursor_close(uintptr_t cur) { mdbx_cursor_close((MDBX_cursor *)cur); }

mdbxgo_commit_result mdbxgo_txn_checkpoint(MDBX_txn *txn, MDBX_txn_flags_t weakening) {
    mdbxgo_commit_result r = {0};
    r.err = mdbx_txn_checkpoint(txn, weakening, &r.lat);
    return r;
}

mdbxgo_commit_result mdbxgo_txn_commit_embark_read(MDBX_txn **ptxn) {
    mdbxgo_commit_result r = {0};
    r.err = mdbx_txn_commit_embark_read(ptxn, &r.lat);
    return r;
}

int mdbxgo_env_copy2fd(MDBX_env *env, uintptr_t fd, MDBX_copy_flags_t flags) {
    /* Straight from the unsigned uintptr_t: going via intptr_t would be
     * implementation-defined for a Windows HANDLE with the high bit set. */
    return mdbx_env_copy2fd(env, (mdbx_filehandle_t)fd, flags);
}

mdbxgo_defrag_result mdbxgo_env_defrag(MDBX_env *env,
                                       size_t defrag_atleast,
                                       size_t time_atleast_dot16,
                                       size_t defrag_enough,
                                       size_t time_limit_dot16,
                                       intptr_t acceptable_backlash,
                                       intptr_t preferred_batch) {
    mdbxgo_defrag_result r = {0};
    MDBX_defrag_result_t res = {0};
    r.err = mdbx_env_defrag(env, defrag_atleast, time_atleast_dot16, defrag_enough,
                            time_limit_dot16, acceptable_backlash, preferred_batch,
                            NULL, NULL, &res);
    /* libmdbx subtracts two pgno_t and zero-extends the wrapped result, so a
     * backwards shrink arrives near 1<<32. MAX_PAGENO is 0x7FFFffff, so the
     * true difference fits in int32 and the low half recovers its sign. */
    r.pages_shrunk     = (int32_t)(uint32_t)res.pages_shrinked;
    r.pages_moved      = (uint64_t)res.pages_moved;
    r.pages_scheduled  = (uint64_t)res.pages_scheduled;
    r.pages_retained   = (uint64_t)res.pages_retained;
    r.pages_left       = (uint64_t)res.pages_left;
    r.pages_whole      = (uint64_t)res.pages_whole;
    r.obstructed_pgno  = (uint64_t)res.obstructed_pgno;
    r.obstructed_span  = (uint64_t)res.obstructed_span;
    r.obstructed_txnid = res.obstructed_txnid;
    r.obstructor_tid   = mdbxgo_tid_to_u64(res.obstructor_tid);
    r.obstructor_pid   = (int64_t)res.obstructor_pid;
    r.rough_estimation_cycle_progress_permille = res.rough_estimation_cycle_progress_permille;
    r.cycles           = res.cycles;
    r.stopping_reasons = res.stopping_reasons;
    r.spent_time_dot16 = (uint64_t)res.spent_time_dot16;
    return r;
}

mdbxgo_gc_info_result mdbxgo_gc_info(MDBX_txn *txn) {
    mdbxgo_gc_info_result r = {0};
    MDBX_gc_info_t info = {0};
    r.err = mdbx_gc_info(txn, &info, sizeof(info), NULL, NULL);
    if (r.err == MDBX_NOTFOUND) {
        r.err = MDBX_SUCCESS;
        return r;
    }
    if (r.err == MDBX_SUCCESS) {
        r.pages_allocated = info.pages_allocated;
        r.pages_backed = info.pages_backed;
        r.pages_total = info.pages_total;
        r.pages_gc = info.pages_gc;
        r.pages_reclaimable = info.gc_reclaimable.pages;
        r.pages_retained = (info.pages_gc > info.gc_reclaimable.pages) ? info.pages_gc - info.gc_reclaimable.pages : 0;
        r.max_reader_lag = info.max_reader_lag;
        r.max_retained_pages = info.max_retained_pages;
    }
    return r;
}

#ifndef _WIN32
mdbxgo_int_result mdbxgo_env_get_fd(MDBX_env *env) {
    mdbxgo_int_result r = {0};
    r.err = mdbx_env_get_fd(env, &r.val);
    return r;
}
#endif
int mdbxgo_cmp(MDBX_txn *txn, MDBX_dbi dbi, char *adata, size_t an, char *bdata, size_t bn) {
    MDBX_val a;
    MDBXGO_SET_VAL(&a, an, adata);
    MDBX_val b;
    MDBXGO_SET_VAL(&b, bn, bdata);
    return mdbx_cmp(txn, dbi, &a, &b);
}

int mdbxgo_dcmp(MDBX_txn *txn, MDBX_dbi dbi, char *adata, size_t an, char *bdata, size_t bn) {
    MDBX_val a;
    MDBXGO_SET_VAL(&a, an, adata);
    MDBX_val b;
    MDBXGO_SET_VAL(&b, bn, bdata);
    return mdbx_dcmp(txn, dbi, &a, &b);
}

mdbxgo_debug_logger mdbxgo_logger_dontchange(void) {
    mdbxgo_debug_logger logger = {MDBX_LOGGER_DONTCHANGE};
    return logger;
}

int mdbxgo_setup_debug(MDBX_log_level_t level, MDBX_debug_flags_t flags, mdbxgo_debug_logger logger) {
    return mdbx_setup_debug(level, flags, logger.fn);
}
