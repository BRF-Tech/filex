// What a person changes while the server is away (`desktopSync.offlineDo`), and
// the list of what waits. The host is played here; the real app and engine are
// measured by desktop/scripts/offline-e2e.mjs.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import FileExplorer from '@brftech/filex-core/src/FileExplorer.vue';
import { en } from '@brftech/filex-core/src/locales/en';
import { tr } from '@brftech/filex-core/src/locales/tr';
import { resetConnectionNotice } from '@brftech/filex-core/src/lib/connection';
import { OFFLINE_PROBLEMS, OFFLINE_REFUSALS, type OfflineItem, type OfflineOp, type OfflinePending } from '@brftech/filex-core/src/lib/offlineListing';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';

let away: boolean;
let asked: string[];
let rows: OfflineItem[];
let canWrite: boolean;
let done: Array<OfflineOp & { file?: string }>;
let refuse: string;
let pending: OfflinePending;
let poke: (() => void) | null;

const item = (name: string, type: 'file' | 'dir' = 'file'): OfflineItem => ({ path: `docs://Kept/${name}`, basename: name, type, size: 1, modified: 1, here: true });
const json = (body: unknown, code = 200) => new Response(JSON.stringify(body), { status: code, headers: { 'Content-Type': 'application/json' } });

beforeEach(() => {
  away = true;
  asked = [];
  rows = [item('a.txt'), item('b.txt'), item('Dir', 'dir')];
  canWrite = true;
  done = [];
  refuse = '';
  pending = { items: [], total: 0, paused: false };
  poke = null;
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input instanceof Request ? input.url : input);
    asked.push(url);
    if (away) throw new TypeError('Failed to fetch');
    if (!url.includes('action=index')) return json({}, 404);
    return json({ adapter: 'docs', storages: ['docs'], dirname: 'docs://Kept', read_only: false, perm: 'editor', files: [] });
  }));
});
afterEach(() => {
  resetConnectionNotice();
  vi.unstubAllGlobals();
});

interface State {
  load(p?: string): Promise<void>;
  files: FileNode[];
  loading: boolean;
  offlineShown: boolean;
  dirPerm: string;
  selection: { select(n: FileNode): void; clear(): void; selected: { value: Set<string> } };
  contextActions: Array<{ key: string; hidden?: boolean }>;
  toolbarActions: Array<{ key: string; hidden?: boolean }>;
  dispatchItemAction(key: string, targets: FileNode[]): Promise<void>;
  submitRename(n: string): Promise<void>;
  submitNewFolder(n: string): Promise<void>;
  confirmDelete(): Promise<void>;
  onDestinationPicked(d: string): Promise<void>;
  offlineAdd(f: File[], target: string): Promise<void>;
  transferItems(s: string[], t: string, o?: string, i?: string): Promise<string>;
  keepBadgeFor(n: FileNode): string | null;
  offlineActions(sel: FileNode[]): Array<{ key: string; hidden?: boolean }>;
  renameError: string | null;
  showRename: boolean;
  showNewFolder: boolean;
  showDelete: boolean;
  oneRow: FileNode | null;
  offlineApi: { index(p: string): Promise<{ perm?: string; read_only?: boolean }> };
}
const state = (w: VueWrapper) => (w.vm.$ as unknown as { setupState: State }).setupState;
const row = (w: VueWrapper, name: string) => state(w).files.find((f) => f.basename === name)!;
const shown = (l: Array<{ key: string; hidden?: boolean }>) => l.filter((a) => !a.hidden).map((a) => a.key);

async function explorer(over: Record<string, unknown> = {}, confirmUpload?: () => Promise<boolean>): Promise<VueWrapper> {
  const gone = away;
  away = false;
  const w = mount(FileExplorer, {
    attachTo: document.body,
    props: {
      config: {
        endpoint: '/manager',
        adapter: 'docs',
        locale: 'en',
        ...(confirmUpload ? { confirmUpload } : {}),
        desktopSync: {
          kept: async () => [{ remote: 'docs://Kept', local: '/home/x/Kept' }],
          status: async () => ({ running: false, active: null }),
          keep: async () => {},
          unkeep: async () => {},
          reveal: async () => {},
          onChange: (cb: () => void) => { poke = cb; },
          offline: async (remote: string) => (remote.startsWith('docs://Kept') ? { kind: 'here', whole: true, can_write: canWrite, items: remote === 'docs://Kept' ? rows : [] } : { kind: 'not_here' }),
          openOffline: async () => 'opened',
          offlineDo: async (op: OfflineOp, file?: File) => {
            done.push({ ...op, ...(file ? { file: file.name } : {}) });
            if (refuse) return { ok: false, code: refuse };
            if (op.op === 'mkdir') rows = [...rows, item(op.path.split('/').pop()!, 'dir')];
            if (op.op === 'remove') rows = rows.filter((r) => r.path !== op.path);
            return { ok: true };
          },
          offlinePending: async () => pending,
          ...over,
        },
      },
    } as never,
  });
  await vi.waitFor(() => expect(state(w).loading).toBe(false));
  away = gone;
  await state(w).load('docs/Kept');
  await flushPromises();
  return w;
}

describe('changes without a server', () => {
  it('offers what this computer can do, and nothing that needs the server', async () => {
    const w = await explorer();
    expect(state(w).offlineShown).toBe(true);
    expect(state(w).dirPerm).toBe('viewer');
    expect(shown(state(w).offlineActions([row(w, 'a.txt')]))).toEqual(['open', 'keep-reveal', 'rename', 'move-to', 'delete']);
    expect(shown(state(w).offlineActions([row(w, 'a.txt'), row(w, 'b.txt')]))).toEqual(['move-to', 'delete']);
    expect(shown(state(w).offlineActions([]))).toEqual(['new-folder']);
    w.unmount();
  });

  it('with the server there, what is not sent has no tick', async () => {
    away = false;
    pending = { items: [{ pair: 'p', path: 'docs://Kept/a.txt', kind: 'changed', dir: false }], total: 1, paused: false } as OfflinePending;
    const w = await explorer();
    const node = (name: string) => ({ path: `docs://Kept/${name}`, basename: name, type: 'file' }) as FileNode;
    await vi.waitFor(() => expect(state(w).keepBadgeFor(node('a.txt'))).toBe('waiting'), 4000);
    expect(state(w).keepBadgeFor(node('b.txt'))).toBe('kept');
    pending = { items: [], total: 0, paused: false };
    await state(w).load('docs/Kept');
    await vi.waitFor(() => expect(state(w).keepBadgeFor(node('a.txt'))).toBe('kept'), 4000);
    w.unmount();
  });

  it('it goes on asking, for nothing tells of a change while sync is paused', async () => {
    away = false;
    pending = { items: [], total: 0, paused: true };
    const w = await explorer();
    const node = { path: 'docs://Kept/a.txt', basename: 'a.txt', type: 'file' } as FileNode;
    await new Promise((r) => setTimeout(r, 2500));
    expect(state(w).keepBadgeFor(node)).toBe('kept');
    pending = { items: [{ pair: 'p', path: 'docs://Kept/a.txt', kind: 'changed', dir: false }], total: 1, paused: true } as OfflinePending;
    await vi.waitFor(() => expect(state(w).keepBadgeFor(node)).toBe('waiting'), 35_000);
    w.unmount();
  }, 45_000);

  it('and asks nothing by itself while nothing can wait', async () => {
    away = false;
    pending = { items: [], total: 0, paused: false };
    const get = vi.fn(async () => pending);
    const w = await explorer({ offlinePending: get });
    await new Promise((r) => setTimeout(r, 4000));
    const before = get.mock.calls.length;
    expect(before).toBeGreaterThan(0);
    await new Promise((r) => setTimeout(r, 17_000));
    expect(get.mock.calls.length).toBe(before);
    w.unmount();
  }, 30_000);

  it('offers no change where the server gave no right to write, nor with a host that cannot', async () => {
    canWrite = false;
    const w = await explorer();
    expect(shown(state(w).offlineActions([row(w, 'a.txt')]))).toEqual(['open', 'keep-reveal']);
    expect(shown(state(w).offlineActions([]))).toEqual([]);
    await state(w).offlineAdd([new File(['x'], 'x.txt')], 'docs://Kept');
    expect(done).toEqual([]);
    w.unmount();
    canWrite = true;
    const old = await explorer({ offlineDo: undefined, offlinePending: undefined });
    expect(shown(state(old).offlineActions([row(old, 'a.txt')]))).toEqual(['open', 'keep-reveal']);
    expect(old.find('[data-testid="offline-banner"]').text()).toContain('changes you save in these files');
    expect(old.find('[data-testid="offline-waiting-open"]').exists()).toBe(false);
    old.unmount();
  });

  it('makes, renames, moves, deletes and adds through the host, and asks the server for none of it', async () => {
    const w = await explorer();
    const before = asked.length;
    state(w).showNewFolder = true;
    await state(w).submitNewFolder(' New ');
    expect(state(w).showNewFolder).toBe(false);
    expect(state(w).files.map((f) => f.basename)).toContain('New');
    await state(w).dispatchItemAction('rename', [row(w, 'a.txt')]);
    await state(w).submitRename('c.txt');
    expect(state(w).showRename).toBe(false);
    await state(w).dispatchItemAction('move-to', [row(w, 'a.txt'), row(w, 'b.txt')]);
    await state(w).onDestinationPicked('docs://Kept/Dir');
    state(w).oneRow = row(w, 'b.txt');
    state(w).showDelete = true;
    await flushPromises();
    expect(document.body.textContent).toContain('go to its trash');
    await state(w).confirmDelete();
    expect(state(w).showDelete).toBe(false);
    expect(state(w).files.map((f) => f.basename)).not.toContain('b.txt');
    await state(w).offlineAdd([new File(['x'], 'x.txt')], 'docs://Kept');
    expect(done).toEqual([
      { op: 'mkdir', path: 'docs://Kept/New' },
      { op: 'move', path: 'docs://Kept/a.txt', to: 'docs://Kept/c.txt' },
      { op: 'move', path: 'docs://Kept/a.txt', to: 'docs://Kept/Dir/a.txt' },
      { op: 'move', path: 'docs://Kept/b.txt', to: 'docs://Kept/Dir/b.txt' },
      { op: 'remove', path: 'docs://Kept/b.txt' },
      { op: 'add', path: 'docs://Kept/x.txt', file: 'x.txt' },
    ]);
    expect(asked.slice(before).filter((u) => /manager|files\/(move|copy|delete)/.test(u))).toEqual([]);
    w.unmount();
  });

  it('says why in the dialog, and keeps it open', async () => {
    const w = await explorer();
    refuse = 'name_taken';
    await state(w).dispatchItemAction('rename', [row(w, 'a.txt')]);
    await state(w).submitRename('b.txt');
    await flushPromises();
    expect(state(w).showRename).toBe(true);
    expect(document.querySelector('[data-testid="rename-error"]')?.textContent).toBe(en['offline.no.name_taken']);
    w.unmount();
  });

  it('a copy waits for the server, and a file the host did not allow is not added', async () => {
    const w = await explorer({}, async () => false);
    expect(await state(w).transferItems(['docs://Kept/a.txt'], 'docs://Kept/Dir', undefined, 'copy')).toBe('refused');
    await state(w).offlineAdd([new File(['x'], 'secret.txt')], 'docs://Kept');
    expect(done).toEqual([]);
    w.unmount();
  });

  it('the folder chooser goes by this computer\'s listing', async () => {
    const w = await explorer();
    expect(await state(w).offlineApi.index('docs://Kept')).toMatchObject({ perm: 'editor', read_only: false });
    canWrite = false;
    expect(await state(w).offlineApi.index('docs://Kept')).toMatchObject({ perm: 'viewer', read_only: true });
    await expect(state(w).offlineApi.index('docs://Other')).rejects.toThrow();
    w.unmount();
  });
});

describe('what waits', () => {
  const waiting: OfflinePending = {
    paused: false,
    total: 3,
    items: [
      { pair: 'p1', path: 'docs://Kept/k.txt', kind: '', name: 'k (server copy).txt', dir: false, problem: 'both_kept', seq: 7 },
      { pair: 'p1', path: 'docs://Kept/a.txt', kind: 'move', from: 'docs://Kept/old.txt', dir: false, since: Date.UTC(2026, 0, 2) },
      { pair: 'p1', path: 'docs://Kept/Dir/n.txt', kind: 'new', dir: false },
    ],
  };

  it('is counted in the strip, marked on the rows and listed with the reason', async () => {
    pending = waiting;
    const w = await explorer();
    const open = () => w.find('[data-testid="offline-waiting-open"]');
    await vi.waitFor(() => expect(open().exists()).toBe(true), { timeout: 5000 });
    expect(open().text()).toBe('2 waiting');
    expect(w.find('[data-testid="offline-banner"]').text()).toContain(en['offline.banner_work']);
    expect(['a.txt', 'b.txt', 'Dir'].map((n) => state(w).keepBadgeFor(row(w, n)))).toEqual(['waiting', 'kept', 'waiting']);
    await open().trigger('click');
    await flushPromises();
    const list = document.querySelector('[data-testid="offline-waiting"]')!;
    expect(list.querySelectorAll('[data-waiting]').length).toBe(3);
    expect(list.textContent).toContain('Was old.txt');
    expect(list.textContent).toContain('the server\'s version as k (server copy).txt');
    w.unmount();
  });

  it('with nothing left to send the strip says that there is something to read', async () => {
    pending = { ...waiting, items: waiting.items.slice(0, 1), total: 1 };
    const w = await explorer();
    const open = () => w.find('[data-testid="offline-waiting-open"]');
    await vi.waitFor(() => expect(open().exists()).toBe(true), { timeout: 5000 });
    expect(open().text()).toBe('1 item needs your attention.');
    w.unmount();
  });

  it('a pass that cannot reach the server is not a failed row for each change', async () => {
    let n = 0;
    const status = vi.fn(async () => ({ running: true, active: null, lastError: `cannot be reached ${++n}` }));
    const w = await explorer({ status });
    const seen = status.mock.calls.length;
    poke!();
    await vi.waitFor(() => expect(status.mock.calls.length).toBeGreaterThan(seen), { timeout: 5000 });
    await flushPromises();
    expect(document.querySelector('.fe-opc__badge')).toBeNull();
    w.unmount();
  });

  it('says so when sync is paused', async () => {
    pending = { ...waiting, paused: true };
    const w = await explorer();
    await vi.waitFor(() => expect(w.find('[data-testid="offline-banner"]').text()).toContain(en['offline.banner_paused']), { timeout: 5000 });
    w.unmount();
  });

  it('back online only what has to be read is said, until it is dismissed', async () => {
    away = false;
    pending = { ...waiting, items: waiting.items.slice(1), total: 2 };
    const w = await explorer();
    const strip = () => w.find('[data-testid="offline-attention"]');
    await flushPromises();
    expect(strip().exists()).toBe(false);
    pending = waiting;
    poke!();
    await vi.waitFor(() => expect(strip().exists()).toBe(true), { timeout: 5000 });
    expect(strip().text()).toContain('1 item needs your attention');
    await (state(w) as unknown as { dismissWaiting(i: unknown): Promise<void> }).dismissWaiting(waiting.items[0]);
    expect(done).toEqual([{ op: 'dismiss', pair: 'p1', seq: 7 }]);
    w.unmount();
  });

  it('every answer of the engine has a sentence in both languages', () => {
    for (const cat of [en, tr] as Array<Record<string, string>>) {
      for (const c of OFFLINE_REFUSALS) expect(cat[`offline.no.${c}`], c).toBeTruthy();
      for (const c of OFFLINE_PROBLEMS) expect(cat[`offline.problem.${c}`], c).toBeTruthy();
    }
  });
});
