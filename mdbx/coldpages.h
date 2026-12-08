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

/* Like page_get_unchecked, but never reads a mapped page that is not resident: then it sets *cold. Without seen the
 * page is taken as resident. */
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
  if (seen) {
    const size_t slot = pgno % MDBXGO_SEEN;
    if (seen->pgno[slot] != pgno) {
      seen->pgno[slot] = pgno;
      seen->cold[slot] = !mdbxgo_resident(mp, txn->env->ps);
    }
    if (seen->cold[slot]) {
      *cold = true;
      return mp;
    }
  }
  return likely(mp->pgno == pgno) ? mp : nullptr;
}

typedef struct {
  pgno_t cold; /* 0 when the whole path is resident */
  int err;
} mdbxgo_path;

/* Walks mc's tree from page `from` (the root when 0) like tree_search: toward key, or along the first or last child
 * (Z_FIRST, Z_LAST). Stops at the first non-resident page; when there is none, mc points at the leaf. A trusted `from`
 * was just read by the caller, so its residency is not checked. */
static mdbxgo_path mdbxgo_cold_path(MDBX_cursor *mc, const MDBX_val *key, int edge, pgno_t from, bool trusted,
                                    mdbxgo_seen *seen) {
  mdbxgo_path r = {0, MDBX_SUCCESS};
  pgno_t pgno = from ? from : mc->tree->root;
  mc->top_and_stash = -1;
  for (;;) {
    bool cold;
    page_t *mp = mdbxgo_page_nofault(mc->txn, pgno, trusted && mc->top < 0 ? nullptr : seen, &cold);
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

/* Paths of one pair, in the order a Put reads them. */
enum { MDBXGO_MAIN, MDBXGO_NESTED_FIRST, MDBXGO_NESTED_VALUE };

/* For each pair in active[0..n), resumes its walk at start[item] in path phase[item] and stops at the first cold page.
 * Writes the pairs still cold to active[0..m) and their cold pages to pgnos[0..m), and returns m. */
mdbxgo_size_result mdbxgo_cold_pages(MDBX_cursor *mc, const char *buf, const uint64_t *offs, const uint32_t *lens,
                                     int with_vals, uint32_t *start, uint32_t *nested, uint8_t *phase, uint32_t *active,
                                     size_t n, uint32_t *pgnos) {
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
  for (size_t j = 0; j < n; j++) {
    const uint32_t i = active[j];
    MDBX_val key = {(void *)(buf + offs[i]), lens[2 * i]};
    MDBX_val val = {(void *)(buf + offs[i] + key.iov_len), lens[2 * i + 1]};
    mdbxgo_path r = {0, MDBX_SUCCESS};
    MDBX_cursor *inner = mc->subcur ? &mc->subcur->cursor : nullptr;
    switch (phase[i]) {
    case MDBXGO_MAIN: {
      r = mdbxgo_cold_path(mc, &key, 0, start[i], start[i] != 0, &seen);
      if (r.err != MDBX_SUCCESS || r.cold || !inner)
        break;
      /* A put into a DUPSORT key with a nested tree also reads the tree's first leaf, then seeks the value. */
      const sfr_t found = tree_search_foliage(mc, &key);
      if (!found.exact || (node_flags(found.node) & (N_DUP | N_TREE)) != (N_DUP | N_TREE))
        break;
      r.err = cursor_dupsort_setup(mc, found.node, mc->pg[mc->top]);
      if (r.err != MDBX_SUCCESS)
        break;
      nested[i] = inner->tree->root;
      phase[i] = MDBXGO_NESTED_FIRST;
      start[i] = 0;
    }
      /* fall through */
    case MDBXGO_NESTED_FIRST:
      r = mdbxgo_cold_path(inner, nullptr, Z_FIRST, start[i] ? start[i] : nested[i], start[i] != 0, &seen);
      if (r.err != MDBX_SUCCESS || r.cold)
        break;
      phase[i] = MDBXGO_NESTED_VALUE;
      start[i] = 0;
      /* fall through */
    case MDBXGO_NESTED_VALUE:
      r = mdbxgo_cold_path(inner, with_vals ? &val : nullptr, with_vals ? 0 : Z_LAST, start[i] ? start[i] : nested[i],
                           start[i] != 0, &seen);
      break;
    }
    if (unlikely(r.err != MDBX_SUCCESS)) {
      res.err = r.err;
      break;
    }
    if (r.cold) {
      start[i] = r.cold;
      active[res.val] = i;
      pgnos[res.val] = r.cold;
      res.val += 1;
    }
  }
  be_poor(mc);
  return res;
}
