/* Included by mdbx.go after libmdbx/mdbx.c: the probe walks trees with libmdbx internals. */

#if defined(_WIN32) || defined(_WIN64)
static bool mdbxgo_resident(const void *addr, size_t len) {
  (void)addr;
  (void)len;
  return true;
}
#else
#include <sys/mman.h>
static bool mdbxgo_resident(const void *addr, size_t len) {
  const uintptr_t os = globals.sys_pagesize;
  uintptr_t begin = (uintptr_t)addr & ~(os - 1);
  const uintptr_t end = (uintptr_t)addr + len;
  unsigned char vec[16];
  while (begin < end) {
    size_t n = (end - begin + os - 1) / os;
    if (n > sizeof(vec))
      n = sizeof(vec);
    /* On an error the page is taken as resident: the caller's read then faults as it would without the probe. */
    if (mincore((void *)begin, n * os, (void *)vec) != 0)
      return true;
    for (size_t i = 0; i < n; i++)
      if ((vec[i] & 1) == 0)
        return false;
    begin += n * os;
  }
  return true;
}
#endif

/* Residency of recently checked pages: the branch pages that most paths share then cost one mincore per call. */
#define MDBXGO_SEEN 1024
typedef struct {
  pgno_t pgno[MDBXGO_SEEN]; /* 0 is a meta page, so it marks an empty slot */
  bool cold[MDBXGO_SEEN];
} mdbxgo_seen;

/* Like page_get_unchecked, but never reads a mapped page that is not resident: then it sets *cold. */
static page_t *mdbxgo_page_nofault(MDBX_txn *txn, pgno_t pgno, mdbxgo_seen *seen, bool *cold) {
  *cold = false;
  if (unlikely(pgno < NUM_METAS || pgno >= txn->geo.first_unallocated))
    return nullptr;
  if ((txn->flags & (txn_ro_flat | MDBX_WRITEMAP)) == 0) {
    const MDBX_txn *spiller = txn;
    do {
      if (unlikely(spiller->flags & MDBX_TXN_SPILLS) && spill_search(spiller, pgno))
        break;
      if (spiller->flags & MDBX_TXN_DIRTY) {
        const size_t i = txn_dpl_search(spiller, pgno);
        if (spiller->wr.dirtylist->items[i].pgno == pgno)
          return spiller->wr.dirtylist->items[i].ptr;
      }
      spiller = spiller->parent;
    } while (unlikely(spiller));
  }
  page_t *mp = pgno2page(txn->env, pgno);
  const size_t slot = pgno % MDBXGO_SEEN;
  if (seen->pgno[slot] != pgno) {
    seen->pgno[slot] = pgno;
    seen->cold[slot] = !mdbxgo_resident(mp, txn->env->ps);
  }
  if (seen->cold[slot]) {
    *cold = true;
    return mp;
  }
  return likely(mp->pgno == pgno) ? mp : nullptr;
}

typedef struct {
  pgno_t cold; /* 0 when the whole path is resident */
  int err;
} mdbxgo_path;

/* Walks mc's tree from the root like tree_search: toward key, or along the first or last child (Z_FIRST, Z_LAST).
 * Stops at the first non-resident page; when there is none, mc points at the leaf. */
static mdbxgo_path mdbxgo_cold_path(MDBX_cursor *mc, const MDBX_val *key, int edge, mdbxgo_seen *seen) {
  mdbxgo_path r = {0, MDBX_SUCCESS};
  pgno_t pgno = mc->tree->root;
  mc->top_and_stash = -1;
  for (;;) {
    bool cold;
    page_t *mp = mdbxgo_page_nofault(mc->txn, pgno, seen, &cold);
    if (unlikely(!mp)) {
      r.err = MDBX_CORRUPTED;
      return r;
    }
    if (cold) {
      r.cold = pgno;
      return r;
    }
    r.err = cursor_push(mc, mp, 0);
    if (unlikely(r.err != MDBX_SUCCESS) || !is_branch(mp))
      return r;
    if (unlikely(page_numkeys(mp) < 2)) {
      r.err = MDBX_CORRUPTED;
      return r;
    }
    const size_t ki = (edge & Z_FIRST) ? 0 : (edge & Z_LAST) ? page_numkeys(mp) - 1 : tree_search_branch(mc, key);
    mc->ki[mc->top] = (indx_t)ki;
    pgno = node_pgno(page_node(mp, ki));
  }
}

static bool mdbxgo_emit(mdbxgo_path r, uint32_t item, uint32_t *pgnos, uint32_t *items, size_t cap, size_t *n) {
  if (!r.cold)
    return false;
  if (*n < cap) {
    pgnos[*n] = r.cold;
    items[*n] = item;
    *n += 1;
  }
  return true;
}

mdbxgo_size_result mdbxgo_cold_pages(MDBX_cursor *mc, const char *buf, const uint32_t *lens, size_t n, int with_vals,
                                     uint32_t *pgnos, uint32_t *items, size_t cap) {
  mdbxgo_size_result res = {MDBX_SUCCESS, 0};
  if (unlikely(mc->txn->flags & MDBX_TXN_BLOCKED)) {
    res.err = MDBX_BAD_TXN;
    return res;
  }
  if (unlikely(*cursor_dbi_state(mc) & DBI_STALE)) {
    res.err = tbl_refresh_absent2baddbi(mc->txn, cursor_dbi(mc));
    if (unlikely(res.err != MDBX_SUCCESS))
      return res;
  }
  if (mc->tree->root == P_INVALID)
    return res;
  mdbxgo_seen seen;
  memset(&seen, 0, sizeof(seen));
  size_t off = 0;
  for (size_t i = 0; i < n && res.val < cap; i++) {
    MDBX_val key = {(void *)(buf + off), lens[2 * i]};
    off += key.iov_len;
    MDBX_val val = {(void *)(buf + off), lens[2 * i + 1]};
    off += val.iov_len;

    mdbxgo_path r = mdbxgo_cold_path(mc, &key, 0, &seen);
    if (unlikely(r.err != MDBX_SUCCESS))
      goto bailout;
    if (mdbxgo_emit(r, (uint32_t)i, pgnos, items, cap, &res.val) || !mc->subcur)
      continue;

    /* A put into a DUPSORT key with a nested tree also reads the tree's first leaf, then seeks the value. */
    const sfr_t found = tree_search_foliage(mc, &key);
    if (!found.exact || (node_flags(found.node) & (N_DUP | N_TREE)) != (N_DUP | N_TREE))
      continue;
    r.err = cursor_dupsort_setup(mc, found.node, mc->pg[mc->top]);
    if (unlikely(r.err != MDBX_SUCCESS))
      goto bailout;
    MDBX_cursor *inner = &mc->subcur->cursor;
    r = mdbxgo_cold_path(inner, nullptr, Z_FIRST, &seen);
    if (unlikely(r.err != MDBX_SUCCESS))
      goto bailout;
    if (mdbxgo_emit(r, (uint32_t)i, pgnos, items, cap, &res.val))
      continue;
    r = with_vals ? mdbxgo_cold_path(inner, &val, 0, &seen) : mdbxgo_cold_path(inner, nullptr, Z_LAST, &seen);
    if (unlikely(r.err != MDBX_SUCCESS))
      goto bailout;
    mdbxgo_emit(r, (uint32_t)i, pgnos, items, cap, &res.val);
    continue;
  bailout:
    res.err = r.err;
    break;
  }
  be_poor(mc);
  return res;
}
