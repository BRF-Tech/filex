// Who has a file open for editing: the row's mark and the details panel
// (docs/API.md, "File locks"). One mark for an app's hold and for a person.
import { flushPromises, mount } from '@vue/test-utils';
import { describe, expect, it, vi } from 'vitest';

import { editingWords, rowMark } from '@brftech/filex-core';
import InspectorPanel from '@brftech/filex-core/src/components/InspectorPanel.vue';

const host = {
  t: (key: string, vars: Record<string, string | number> = {}) => [key, ...Object.values(vars)].join('|'),
  formatDate: () => '3 Oct 2026 14:05',
};
const ada = { name: 'Ada', since: '2026-10-03T14:05:00Z', mine: false };

describe('the mark on a row', () => {
  it('says who is editing and since when', () => {
    expect(rowMark({ editing: ada }, host)).toEqual({
      kind: 'editing',
      glyph: '\u270E',
      badge: 'filelock.badge',
      title: 'filelock.by|Ada filelock.since|3 Oct 2026 14:05',
    });
    expect(editingWords({ ...ada, mine: true }, host)).toMatch(/^filelock\.mine /);
    expect(editingWords({ ...ada, name: '', since: '' }, host)).toBe('filelock.somebody');
  });

  it("puts an app's hold first, and marks nothing without either", () => {
    expect(rowMark({ locked: true, lock: { plugin: 'sign' }, editing: ada }, host)?.kind).toBe('app');
    expect(rowMark({}, host)).toBeNull();
  });
});

describe('the details panel', () => {
  const refused = () => Promise.reject(new Error('not here'));
  const node = { id: 6, path: 'demo://NDA.docx', basename: 'NDA.docx', type: 'file' as const, extension: 'docx', size: 20, last_modified: 1_757_000_000_000 };
  async function panel(editing: typeof ada | undefined, mayBreak: boolean) {
    const api = {
      listShares: refused,
      listVersions: refused,
      listPermissions: refused,
      listComments: refused,
      fileLock: vi.fn(async () => ({ ...ada, may_break: mayBreak })),
      breakFileLock: vi.fn(async () => {}),
    };
    const w = mount(InspectorPanel, { props: { api: api as never, nodes: [{ ...node, editing }], locale: 'en' } as never });
    await flushPromises();
    return { w, api };
  }

  it('asks nothing about a file nobody is editing', async () => {
    const { w, api } = await panel(undefined, true);
    expect(w.find('[data-testid="inspector-editing"]').exists()).toBe(false);
    expect(api.fileLock).not.toHaveBeenCalled();
  });

  it('offers to remove the lock only to who may', async () => {
    const { w } = await panel(ada, false);
    expect(w.get('[data-testid="inspector-editing"]').text()).toContain('Ada is editing this file');
    expect(w.find('[data-testid="inspector-unlock"]').exists()).toBe(false);
  });

  it('removes it after a second press', async () => {
    const { w, api } = await panel(ada, true);
    await w.get('[data-testid="inspector-unlock"]').trigger('click');
    expect(api.breakFileLock).not.toHaveBeenCalled();
    await w.get('[data-testid="inspector-unlock"]').trigger('click');
    await flushPromises();
    expect(api.breakFileLock).toHaveBeenCalledWith('demo://NDA.docx');
    expect(w.emitted('changed')).toHaveLength(1);
  });
});
