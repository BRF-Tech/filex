/**
 * Which row a listing row is, and keys a keyed list can draw.
 *
 * GitHub #198 (task #542). The views, the selection and every "is this row
 * picked" question knew a row by its path. A path names one row in a folder,
 * a search, Recent or Starred, but not in the Trash: the same file saved and
 * deleted twenty times (an Office temporary file) is twenty entries on one
 * path. Two things broke on such a Trash:
 *
 *   - the table kept one element per key, so after a sort the body drew stale
 *     rows the header no longer described, and a resized or moved column
 *     reached the header only;
 *   - a click on one of the twenty selected all twenty, and Restore or Delete
 *     permanently acted on all of them.
 *
 * So a row says which row it is through `rowKeyOf` - its path, or the key its
 * listing gave it where a path can repeat (`FileNode.row_key`; the Trash sets
 * `trash:<entry id>`) - and a keyed list (DataTable, the card views) draws
 * with `distinctKeys`, which keeps every key apart even when the caller's own
 * key repeats.
 */

/** The row's identity in its listing: `row_key` when the listing set one,
 *  else the path. The selection holds these, and the views ask for them. */
export function rowKeyOf(n: { path: string; row_key?: string }): string {
  return n.row_key ?? n.path;
}

/* A number per row object, so a row whose key repeats keeps the same key
 * through a re-sort: Vue then moves its element instead of patching another
 * row's element with it. */
const serials = new WeakMap<object, number>();
let lastSerial = 0;

function serialOf(item: unknown): number | null {
  if (item === null || typeof item !== 'object') return null;
  let s = serials.get(item);
  if (s === undefined) {
    s = ++lastSerial;
    serials.set(item, s);
  }
  return s;
}

/**
 * One key per item, every key different from every other, in the items'
 * order. An item whose own key (`keyOf`) is unique keeps it as it is; items
 * that share a key are told apart by the item itself (the same object keeps
 * the same key whatever its place), or by their place when the items are not
 * objects.
 */
export function distinctKeys<T>(items: readonly T[], keyOf: (item: T, index: number) => string | number): string[] {
  const own = items.map((item, i) => String(keyOf(item, i)));
  const count = new Map<string, number>();
  for (const k of own) count.set(k, (count.get(k) ?? 0) + 1);
  const taken = new Set<string>();
  for (const k of own) if (count.get(k) === 1) taken.add(k);
  return own.map((k, i) => {
    if (count.get(k) === 1) return k;
    const s = serialOf(items[i]);
    let key = `${k}~${s ?? `@${i}`}`;
    // The same object twice in one list, or a unique key that happens to read
    // like this one: lengthen until it is free.
    while (taken.has(key)) key += '~';
    taken.add(key);
    return key;
  });
}
