// THE table when two rows share a key (GitHub #198, task #542).
//
// The Trash keys its rows by the path each item was deleted from, and one path
// can be in the Trash many times: an Office temporary file saved and deleted
// twenty times is twenty entries with one path. The reporter's Trash held 87
// entries and 57 paths. The first sort drew the right order; from the second
// on the body no longer followed the header, and a resized or moved column
// moved in the header only. Vue's keyed update assumes one element per key:
// with twenty rows on one key it kept stale rows in the body that nothing
// updated any more.
//
// What this file holds the table to, with the reporter's numbers:
//   1. every sort draws every row once, in the sorted order, however often
//      it is asked;
//   2. after those sorts, a resized and a moved column reach every row;
//   3. the grid and the gallery's windowing (useCardWindow) keys its cards
//      apart too: the same rows in the card views.
// What the Trash does with a click on one of those rows (one row selected,
// not twenty) is held in tests/composables/useSelectionRowKey.test.ts.
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { mount, type VueWrapper } from '@vue/test-utils';
import { defineComponent, h, ref } from 'vue';

import DataTable from '@brftech/filex-core/src/components/DataTable.vue';
import { useCardWindow } from '@brftech/filex-core/src/composables/useCardWindow';
import { __resetViewPrefs } from '@brftech/filex-core/src/lib/viewPrefs';

type Row = { id: number; path: string; name: string; size: number };

/** 87 Trash entries on 57 paths: one path 20 times, eleven paths twice, the
 *  other 45 once. Every entry has a size of its own, so a sort by size has
 *  one right answer. */
function trashLikeTheReport(): Row[] {
  const out: Row[] = [];
  let id = 0;
  const add = (path: string) => {
    id++;
    out.push({ id, path, name: path.split('/').pop()!, size: ((id * 37) % 101) * 1000 + id });
  };
  for (let i = 0; i < 20; i++) add('acme://Documents/~$report.docx');
  for (let p = 0; p < 11; p++) {
    add(`acme://Documents/~WRL${p}.tmp`);
    add(`acme://Documents/~WRL${p}.tmp`);
  }
  for (let p = 0; p < 45; p++) add(`acme://Archive/old-${String(p).padStart(2, '0')}.txt`);
  return out;
}

const rows = trashLikeTheReport();
// The report's own numbers, so a change to the helper cannot quietly test less.
if (rows.length !== 87 || new Set(rows.map((r) => r.path)).size !== 57) throw new Error('not the report: 87 entries on 57 paths');
const columns = [
  { id: 'name', label: 'Name', sortable: true, width: 220, min: 120, max: 400 },
  { id: 'size', label: 'Size', sortable: true, width: 100, min: 60, max: 240, sortValue: (r: Row) => r.size },
  { id: 'where', label: 'Deleted from', sortable: true, width: 160, min: 80, max: 400, sortValue: (r: Row) => r.path },
];

const mounted: VueWrapper[] = [];
function table() {
  const w = mount(DataTable, {
    props: {
      rows,
      columns,
      // ⚠ The explorer's own key: the path (ListView). Twenty rows share one.
      rowKey: (r: Row) => r.path,
      tableId: 'test.same-key',
      locale: 'en',
      rowAttrs: (r: Row) => ({ 'data-testid': `row-${r.id}` }),
    },
    attachTo: document.body,
  });
  mounted.push(w);
  return w;
}

/** The rows the body draws, in paint order. */
const drawn = (w: VueWrapper) =>
  w.findAll('.fe-list__body [role="row"]').map((r) => Number(r.attributes('data-testid')?.slice(4)));
const header = (w: VueWrapper, id: string) => w.get(`.fe-list__head [data-col="${id}"]`);

function expectOrder(w: VueWrapper, want: Row[], step: string) {
  const got = drawn(w);
  // Every row once: no stale row left behind, none drawn twice.
  expect(got.length, `${step}: rows drawn`).toBe(rows.length);
  expect(new Set(got).size, `${step}: distinct rows`).toBe(rows.length);
  expect(got, `${step}: order`).toEqual(want.map((r) => r.id));
}

const bySize = (dir: 1 | -1) => [...rows].sort((a, b) => dir * (a.size - b.size));
const byName = (dir: 1 | -1) =>
  rows
    .map((r, i) => ({ r, i }))
    .sort((x, y) => dir * x.r.name.localeCompare(y.r.name, 'en', { numeric: true, sensitivity: 'base' }) || x.i - y.i)
    .map((x) => x.r);

beforeEach(() => {
  __resetViewPrefs();
  localStorage.clear();
});
afterEach(() => {
  while (mounted.length) mounted.pop()!.unmount();
  __resetViewPrefs();
});

describe('DataTable — rows that share a key (GitHub #198)', () => {
  it('draws every row once, in order, through sort after sort', async () => {
    const w = table();
    expectOrder(w, rows, 'as given');
    await header(w, 'size').get('button').trigger('click');
    expectOrder(w, bySize(1), 'size ascending');
    await header(w, 'size').get('button').trigger('click');
    expectOrder(w, bySize(-1), 'size descending');
    await header(w, 'name').get('button').trigger('click');
    expectOrder(w, byName(1), 'name ascending');
    await header(w, 'name').get('button').trigger('click');
    expectOrder(w, byName(-1), 'name descending');
    await header(w, 'size').get('button').trigger('click');
    expectOrder(w, bySize(1), 'size ascending again');
  });

  it('a column resized and moved after those sorts reaches every row', async () => {
    const w = table();
    for (const id of ['size', 'size', 'name', 'name', 'size']) await header(w, id).get('button').trigger('click');

    // Resize Size by two keyboard steps.
    const handle = header(w, 'size').get('[role="separator"]');
    await handle.trigger('keydown', { key: 'ArrowRight' });
    await handle.trigger('keydown', { key: 'ArrowRight' });
    const headWidth = (header(w, 'size').element as HTMLElement).style.flex;
    expect(headWidth).toContain('132px');

    // Move "Deleted from" one place earlier (Ctrl+Arrow on its header).
    await header(w, 'where').trigger('keydown', { key: 'ArrowLeft', ctrlKey: true });
    const headOrder = w.findAll('.fe-list__head [data-col]').map((c) => c.attributes('data-col'));
    expect(headOrder.indexOf('where')).toBeLessThan(headOrder.indexOf('size'));

    const body = w.findAll('.fe-list__body [role="row"]');
    expect(body.length).toBe(rows.length);
    for (const r of body) {
      const cells = r.findAll('[data-col]');
      expect(cells.map((c) => c.attributes('data-col')), `row ${r.attributes('data-testid')}`).toEqual(
        headOrder.filter((id) => id !== 'name'),
      );
      const size = r.get('[data-col="size"]').element as HTMLElement;
      expect(size.style.flex, `row ${r.attributes('data-testid')}`).toBe(headWidth);
    }
  });
});

describe('useCardWindow — the grid and the gallery key their cards apart', () => {
  it('gives every card a key of its own when paths repeat, and keeps it through a re-sort', async () => {
    const order = ref<Row[]>([...rows]);
    let keys: () => string[] = () => [];
    const Probe = defineComponent({
      setup() {
        const cw = useCardWindow<Row>({
          nodes: () => order.value,
          headingBefore: () => null,
          unitEstimate: () => 100,
          fallbackTrack: 186,
        });
        keys = () => cw.shownUnits.value.map((u) => u.key);
        return () => h('div', { ref: cw.gridEl });
      },
    });
    const w = mount(Probe, { attachTo: document.body });
    mounted.push(w);
    const first = keys();
    expect(first.length).toBe(rows.length);
    expect(new Set(first).size, 'distinct card keys').toBe(rows.length);

    // The same card keeps its key when the order changes: a key follows the
    // entry, not the place it is drawn in.
    const keyOf = new Map(rows.map((r, i) => [r.id, first[i]]));
    order.value = bySize(-1);
    await w.vm.$nextTick();
    expect(keys()).toEqual(order.value.map((r) => keyOf.get(r.id)));
  });
});
