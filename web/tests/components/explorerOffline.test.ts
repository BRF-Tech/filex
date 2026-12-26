// The explorer while the server is away and its host keeps folders on this
// computer (`desktopSync.offline`). The server is played here; the real app is
// measured by desktop/scripts/offline-e2e.mjs.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import FileExplorer from '@brftech/filex-core/src/FileExplorer.vue';
import { resetConnectionNotice } from '@brftech/filex-core/src/lib/connection';
import type { OfflineListing } from '@brftech/filex-core/src/lib/offlineListing';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';

let away: boolean;
let status: number;
const here: Record<string, OfflineListing> = {
  'docs://Kept': {
    kind: 'here',
    whole: true,
    items: [
      { path: 'docs://Kept/a.txt', basename: 'a.txt', type: 'file', size: 1, modified: 1, here: true },
      { path: 'docs://Kept/name-only.txt', basename: 'name-only.txt', type: 'file', size: 9, modified: 1, here: false },
    ],
  },
  'docs://Locked': { kind: 'encrypted' },
};
let opened: string[];
let online: string[];

const json = (body: unknown, code = 200) => new Response(JSON.stringify(body), { status: code, headers: { 'Content-Type': 'application/json' } });

beforeEach(() => {
  away = false;
  status = 200;
  opened = [];
  online = [];
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    if (away) throw new TypeError('Failed to fetch');
    const url = new URL(String(input instanceof Request ? input.url : input), 'http://x');
    const action = url.searchParams.get('action');
    if (action === 'search') return json({ adapter: 'docs', storages: ['docs'], dirname: 'docs://', read_only: false, perm: 'editor', files: [{ type: 'file', basename: 'found.txt', path: 'docs://found.txt' }] });
    if (action !== 'index') return json({}, 404);
    if (status !== 200) return json({}, status);
    const at = url.searchParams.get('path') || 'docs://';
    const row = (n: string) => ({ type: 'file', basename: n, path: at.endsWith('://') ? at + n : `${at}/${n}` });
    return json({ adapter: 'docs', storages: ['docs'], dirname: at, read_only: false, perm: 'editor', files: at === 'docs://Kept' ? [row('a.txt'), row('gone.txt')] : [row('seen.txt')] });
  }));
});
afterEach(() => {
  resetConnectionNotice();
  vi.unstubAllGlobals();
});

interface State {
  load(p?: string): Promise<void>;
  openNode(n: FileNode): void;
  files: FileNode[];
  loading: boolean;
  offlineShown: boolean;
  dirPerm: string;
  showPreview: boolean;
  searchQuery: string;
}
const state = (w: VueWrapper) => (w.vm.$ as unknown as { setupState: State }).setupState;
const names = (w: VueWrapper) => state(w).files.map((f) => `${f.basename}${f.online_only ? ' (online)' : ''}`).sort();
const banner = (w: VueWrapper) => w.find('[data-testid="offline-banner"]');

async function explorer(withHost = true): Promise<VueWrapper> {
  const w = mount(FileExplorer, {
    attachTo: document.body,
    props: {
      config: {
        endpoint: '/manager',
        adapter: 'docs',
        locale: 'en',
        ...(withHost
          ? {
              desktopSync: {
                kept: async () => [{ remote: 'docs://Kept', local: '/home/x/Kept' }],
                status: async () => ({ running: false, active: null }),
                keep: async () => {},
                unkeep: async () => {},
                reveal: async () => {},
                online: (at: string) => online.push(at),
                offline: async (remote: string) => here[remote] ?? { kind: 'not_here' },
                openOffline: async (remote: string) => {
                  opened.push(remote);
                  return 'opened';
                },
              },
            }
          : {}),
      },
    } as never,
  });
  await vi.waitFor(() => expect(state(w).loading).toBe(false));
  return w;
}

describe('the explorer without a server', () => {
  it('lists a kept folder from this computer, read only, and says so', async () => {
    const w = await explorer();
    away = true;
    await state(w).load('docs/Kept');
    await flushPromises();
    expect(names(w)).toEqual(['a.txt', 'name-only.txt (online)']);
    expect(state(w).dirPerm).toBe('viewer');
    expect(banner(w).exists()).toBe(true);
    w.unmount();
  });

  it('opens a file with this computer\'s program, and one that is not here not at all', async () => {
    const w = await explorer();
    away = true;
    await state(w).load('docs/Kept');
    for (const f of [...state(w).files]) state(w).openNode(f);
    await flushPromises();
    expect(opened).toEqual(['docs://Kept/a.txt']);
    expect(state(w).showPreview).toBe(false);
    w.unmount();
  });

  it('keeps on screen what this tab had listed in a folder that is not kept, as online only', async () => {
    const w = await explorer();
    await state(w).load('docs/Other');
    away = true;
    await state(w).load('docs/Other');
    expect(names(w)).toEqual(['seen.txt (online)']);
    w.unmount();
  });

  it('Try again brings the server\'s listing back', async () => {
    const w = await explorer();
    away = true;
    await state(w).load('docs/Kept');
    await flushPromises();
    away = false;
    await w.find('[data-testid="offline-retry"]').trigger('click');
    await vi.waitFor(() => expect(names(w)).toEqual(['a.txt', 'gone.txt']));
    await flushPromises();
    expect(banner(w).exists()).toBe(false);
    w.unmount();
  });

  it('a refusal after an offline list ends it, and what was seen there is not shown again', async () => {
    const w = await explorer();
    await state(w).load('docs/Other');
    away = true;
    await state(w).load('docs/Kept');
    expect(state(w).offlineShown).toBe(true);
    away = false;
    status = 403;
    await state(w).load('docs/Other');
    expect(state(w).offlineShown).toBe(false);
    away = true;
    await state(w).load('docs/Other');
    expect(names(w).some((n) => n.startsWith('seen.txt'))).toBe(false);
    w.unmount();
  });

  it('a search the server answered is not this computer\'s list', async () => {
    const w = await explorer();
    away = true;
    await state(w).load('docs/Kept');
    expect(state(w).offlineShown).toBe(true);
    away = false;
    state(w).searchQuery = 'found';
    await state(w).load();
    expect(names(w)).toEqual(['found.txt']);
    expect(state(w).offlineShown).toBe(false);
    w.unmount();
  });

  it('tells the host that the server is back, once nothing is open or running', async () => {
    const w = await explorer();
    away = true;
    await state(w).load('docs/Kept');
    away = false;
    state(w).showPreview = true;
    expect(await (w.vm as unknown as { askServer(): Promise<boolean> }).askServer()).toBe(true);
    await new Promise((r) => setTimeout(r, 50));
    expect(online).toEqual([]);
    state(w).showPreview = false;
    await vi.waitFor(() => expect(online).toEqual(['docs://Kept']), { timeout: 4000 });
    w.unmount();
  });

  it('a server that goes again while the host waits is told of when it is back', async () => {
    const w = await explorer();
    const ask = () => (w.vm as unknown as { askServer(): Promise<boolean> }).askServer();
    away = true;
    await state(w).load('docs/Kept');
    away = false;
    state(w).showPreview = true;
    expect(await ask()).toBe(true);
    away = true;
    await state(w).load('docs/Kept');
    state(w).showPreview = false;
    await new Promise((r) => setTimeout(r, 1500));
    expect(online).toEqual([]);
    away = false;
    expect(await ask()).toBe(true);
    await vi.waitFor(() => expect(online).toEqual(['docs://Kept']), { timeout: 4000 });
    w.unmount();
  });

  it('does not read the folder again for every question while the host waits', async () => {
    const w = await explorer();
    const ask = () => (w.vm as unknown as { askServer(): Promise<boolean> }).askServer();
    away = true;
    await state(w).load('docs/Kept');
    away = false;
    state(w).showPreview = true;
    await ask();
    const before = vi.mocked(fetch).mock.calls.length;
    expect(await ask()).toBe(true);
    expect(vi.mocked(fetch).mock.calls.length).toBe(before);
    w.unmount();
  });

  it('Home does not keep the host waiting', async () => {
    const w = await explorer();
    away = true;
    await state(w).load('docs/Kept');
    away = false;
    await state(w).load('.home');
    expect(await (w.vm as unknown as { askServer(): Promise<boolean> }).askServer()).toBe(true);
    await vi.waitFor(() => expect(online).toEqual(['.home']), { timeout: 4000 });
    w.unmount();
  });

  it('Home does not say the server is back while it is away', async () => {
    const w = await explorer();
    await state(w).load('.home');
    away = true;
    expect(await (w.vm as unknown as { askServer(): Promise<boolean> }).askServer()).toBe(false);
    expect(online).toEqual([]);
    w.unmount();
  });

  it('shows nothing of this computer when the server ANSWERS no', async () => {
    const w = await explorer();
    status = 403;
    await state(w).load('docs/Kept');
    await flushPromises();
    expect(state(w).files).toEqual([]);
    expect(state(w).offlineShown).toBe(false);
    w.unmount();
  });

  it('does not list an encrypted folder', async () => {
    const w = await explorer();
    away = true;
    await state(w).load('docs/Locked');
    await flushPromises();
    expect(names(w).some((n) => n.startsWith('a.txt'))).toBe(false);
    expect(document.body.textContent).toContain('This is encrypted');
    w.unmount();
  });

  it('is what it was without a host that keeps folders', async () => {
    const w = await explorer(false);
    away = true;
    await state(w).load('docs/Kept');
    await flushPromises();
    expect(state(w).offlineShown).toBe(false);
    expect(banner(w).exists()).toBe(false);
    w.unmount();
  });
});
