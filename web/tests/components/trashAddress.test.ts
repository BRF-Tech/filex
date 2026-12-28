// The Trash stays on screen when a refresh arrives while it is still loading.
// The refresh reads the explorer's address, which said the folder being left
// until the trash had answered: the folder came back under a panel that said
// Trash (e2e 161 and 163, Firefox on a loaded host).
import { beforeEach, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import FileExplorer from '@brftech/filex-core/src/FileExplorer.vue';

let answerTrash: () => void;
let trashAsked: number;

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

beforeEach(() => {
  trashAsked = 0;
  const trash = new Promise<void>((r) => (answerTrash = r));
  // Not taken back after the test: tests/setup.ts unmounts the page later.
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input instanceof Request ? input.url : input), 'http://x');
    if (url.pathname === '/trash') {
      trashAsked += 1;
      await trash;
      return json({ entries: [], total: 0, summary: '' });
    }
    if (url.searchParams.get('action') === 'index') {
      const at = url.searchParams.get('path') || 'docs://';
      return json({ adapter: 'docs', storages: ['docs'], dirname: at, read_only: false, perm: 'editor', files: [] });
    }
    return json({}, 404);
  }));
});

type State = {
  load(path?: string): Promise<void>;
  loadNavView(kind: string): Promise<void>;
  loading: boolean;
  trashMode: boolean;
  navView: string;
  currentPath: string;
};
const state = (w: VueWrapper) => (w.vm.$ as unknown as { setupState: State }).setupState;

async function explorer() {
  const w = mount(FileExplorer, {
    attachTo: document.body,
    props: { config: { endpoint: '/manager', trashList: '/trash', adapter: 'docs', locale: 'en' } } as never,
  });
  await vi.waitFor(() => expect(state(w).loading).toBe(false));
  return state(w);
}

it('a refresh while the trash is loading keeps the trash', async () => {
  const s = await explorer();
  const opened = s.loadNavView('trash');
  await vi.waitFor(() => expect(trashAsked).toBeGreaterThan(0));
  const refreshed = s.load();
  await flushPromises();
  answerTrash();
  await Promise.all([opened, refreshed]);
  expect(s.trashMode).toBe(true);
  expect(s.navView).toBe('trash');
  expect(s.currentPath).toBe('.trash');
});

it('a folder opened while the trash is loading is not marked as Trash', async () => {
  const s = await explorer();
  const opened = s.loadNavView('trash');
  await vi.waitFor(() => expect(trashAsked).toBeGreaterThan(0));
  const folder = s.load('docs/Inbox');
  await flushPromises();
  answerTrash();
  await Promise.all([opened, folder]);
  expect(s.trashMode).toBe(false);
  expect(s.navView).toBe('');
});
