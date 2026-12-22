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

typedef struct {
    MDBX_val *pairs;
    size_t n, max;
} mdbxgo_batch;

static int mdbxgo_batch_add(void *context, MDBX_val *key, MDBX_val *val, void *arg) {
    mdbxgo_batch *b = context;
    (void)arg;
    b->pairs[2 * b->n] = *key;
    b->pairs[2 * b->n + 1] = *val;
    return ++b->n == b->max ? MDBX_RESULT_TRUE : MDBX_RESULT_FALSE;
}

mdbxgo_size_result mdbxgo_cursor_get_batch(MDBX_cursor *cur, MDBX_val *pairs, size_t max_pairs,
                                           MDBX_cursor_op op_first, MDBX_cursor_op op_next) {
    mdbxgo_size_result r = {0};
    mdbxgo_batch b = {pairs, 0, max_pairs};
    MDBX_cursor_op start = op_first;
    switch (op_first) {
    case MDBX_FIRST:
    case MDBX_FIRST_DUP:
    case MDBX_LAST:
    case MDBX_LAST_DUP:
    case MDBX_GET_CURRENT:
        /* Not via mdbx_cursor_get + GET_CURRENT: after a delete, GET_CURRENT
         * can return another record than the one FIRST_DUP/LAST_DUP landed on. */
        break;
    default: {
        /* mdbx_cursor_scan can't start with a step op: step, then scan from the current record */
        MDBX_val key = {0}, val = {0};
        r.err = mdbx_cursor_get(cur, &key, &val, op_first);
        if (r.err != MDBX_SUCCESS)
            return r;
        start = MDBX_GET_CURRENT;
    }
    }
    r.err = mdbx_cursor_scan(cur, mdbxgo_batch_add, &b, start, op_next, NULL);
    r.val = b.n;
    if (r.err == MDBX_RESULT_TRUE)
        r.err = MDBX_SUCCESS;
    else if (r.err == MDBX_RESULT_FALSE)
        r.err = MDBX_NOTFOUND;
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
