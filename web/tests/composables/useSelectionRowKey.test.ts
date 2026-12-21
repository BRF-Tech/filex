// One Trash entry is one row, even when its path is on twenty (GitHub #198,
// task #542).
//
// The explorer knew a row by its path: the selection held paths, and the
// views asked "is this path picked?". In the Trash one path is on as many
// rows as it was deleted - an Office temporary file saved twenty times is
// twenty entries - so a click on one of them picked all twenty, the bar said
// one, and Restore or Delete permanently acted on all of them. A Trash row
// is now known by its entry (`row_key`, lib/rowKey), and the selection, the
// views and the "a purge is on its way" dimming ask for that.
//
// The table's half of the same report (rows that share a key drawn once, in
// order, through every sort) is held in tests/components/tableSameKey.test.ts;
// the whole journey in a browser in e2e/tests/542-trash-same-path.spec.ts.
import { describe, expect, it } from 'vitest';
import { mount } from '@vue/test-utils';

import ListView from '@brftech/filex-core/src/components/ListView.vue';
import { useSelection } from '@brftech/filex-core/src/composables/useSelection';
import { rowKeyOf } from '@brftech/filex-core/src/lib/rowKey';
import { trashRowsOf } from '@brftech/filex-core/src/lib/trashRows';
import type { FileNode, TrashEntry } from '@brftech/filex-core/src/types/FileNode';

const TMP = '/Documents/~$report.docx';

/** Twenty entries on one path, and two on paths of their own. */
function entries(): TrashEntry[] {
  const out: TrashEntry[] = [];
  for (let i = 0; i < 20; i++) {
    out.push({
      id: 101 + i,
      storage_id: 1,
      storage_name: 'acme',
      path: TMP,
      name: '~$report.docx',
      size: 162 + i,
      deleted_at: new Date(Date.UTC(2026, 11, 21, 9, i)).toISOString(),
      ttl_days: 30,
    });
  }
  out.push({ id: 201, storage_id: 1, storage_name: 'acme', path: '/Documents/budget.xlsx', name: 'budget.xlsx', size: 9000, deleted_at: '2026-12-20T08:00:00.000Z', ttl_days: 29 });
  out.push({ id: 202, storage_id: 1, storage_name: 'acme', path: '/Archive/old.txt', name: 'old.txt', size: 12, deleted_at: '2026-12-19T08:00:00.000Z', ttl_days: 28 });
  return out;
}

const ids = (nodes: FileNode[]) => nodes.map((n) => n.id);

describe('the Trash’s rows are known by their entry', () => {
  const rows = trashRowsOf(entries(), new Set());

  it('keep the path they were deleted from, and a key of their own', () => {
    expect(rows.filter((r) => r.path === `acme://${TMP.slice(1)}`)).toHaveLength(20);
    expect(new Set(rows.map(rowKeyOf)).size).toBe(rows.length);
    expect(rowKeyOf(rows[0])).toBe('trash:101');
  });

  it('a click picks one entry, not every entry on its path', () => {
    const sel = useSelection(() => rows);
    sel.click(rowKeyOf(rows[3]));
    expect(ids(sel.nodes.value)).toEqual([104]);
    expect(sel.size.value).toBe(1);
  });

  it('Ctrl adds one more, Shift takes the run between two of them, Select all takes every entry', () => {
    const sel = useSelection(() => rows);
    sel.click(rowKeyOf(rows[3]));
    sel.click(rowKeyOf(rows[7]), { ctrl: true });
    expect(ids(sel.nodes.value)).toEqual([104, 108]);
    sel.click(rowKeyOf(rows[2]));
    sel.click(rowKeyOf(rows[5]), { shift: true });
    expect(ids(sel.nodes.value)).toEqual([103, 104, 105, 106]);
    sel.selectAll();
    expect(sel.nodes.value).toHaveLength(rows.length);
  });

  it('the list marks the picked row alone, and dims only the entry being purged', () => {
    const w = mount(ListView, {
      props: {
        files: rows,
        selected: new Set([rowKeyOf(rows[3])]),
        clipped: new Set([rowKeyOf(rows[9])]),
        locale: 'en' as const,
        trash: true,
        apiBase: '',
      },
    });
    const picked = w.findAll('.fe-list__row[aria-selected="true"]');
    expect(picked).toHaveLength(1);
    expect(w.findAll('.fe-list__row.is-clipped')).toHaveLength(1);
  });

  it('a purge on its way is said on that entry alone', () => {
    const marked = trashRowsOf(entries(), new Set([105]));
    expect(marked.filter((r) => (r.extra_metadata as { purging?: boolean }).purging).map((r) => r.id)).toEqual([105]);
  });
});

describe('everywhere else a row is its path', () => {
  it('a folder’s row has no key of its own', () => {
    const n = { path: 'acme://Documents/report.docx', basename: 'report.docx', type: 'file' } as FileNode;
    expect(rowKeyOf(n)).toBe(n.path);
    const sel = useSelection(() => [n]);
    sel.click(n.path);
    expect(sel.nodes.value).toEqual([n]);
  });
});
