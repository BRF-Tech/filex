// `uploadFiles(files, path)` and `sendFiles(send)` on the mounted explorer:
// files a host hands over go to the folder that was asked for, by that
// folder's own rules, whatever the screen shows meanwhile. The server is
// played here; the real app is measured by desktop/scripts/send-e2e.mjs.
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import FileExplorer from '@brftech/filex-core/src/FileExplorer.vue';
import DestinationPickerModal from '@brftech/filex-core/src/modals/DestinationPickerModal.vue';
import DraftConflictModal from '@brftech/filex-core/src/modals/DraftConflictModal.vue';
import type { HostSend, HostSendOutcome } from '@brftech/filex-core/src/types/ExplorerConfig';

/** Where each upload went, and what was in it. */
let sent: Array<{ to: string; name: string }>;
/** Folders made, in order. */
let made: string[];
/** Per folder: what its listing says. */
let folders: Record<string, { perm?: string; read_only?: boolean; e2e_root?: string; dirs?: string[]; status?: number }>;
/** Answers held back until the test lets them go. */
let holdAllowed: Promise<void> | null;
let holdIndex: Record<string, Promise<void>>;
let allowed: (path: string) => boolean;

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

function gate() {
  let open = () => {};
  const shut = new Promise<void>((r) => (open = r));
  return { shut, open };
}

class FakeXhr {
  upload = {};
  status = 200;
  responseText = '{}';
  withCredentials = false;
  onload: (() => void) | null = null;
  onerror: (() => void) | null = null;
  open() {}
  setRequestHeader() {}
  send(fd: FormData) {
    for (const f of fd.getAll('file[]') as File[]) sent.push({ to: String(fd.get('path')), name: f.name });
    setTimeout(() => this.onload?.(), 0);
  }
}

beforeEach(() => {
  sent = [];
  made = [];
  holdAllowed = null;
  holdIndex = {};
  allowed = () => true;
  folders = { 'docs://': {}, 'docs://Inbox': {}, 'docs://Other': {} };
  vi.stubGlobal('XMLHttpRequest', FakeXhr);
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input instanceof Request ? input.url : input), 'http://x');
      const action = url.searchParams.get('action');
      if (action === 'index') {
        const at = url.searchParams.get('path') || 'docs://';
        await holdIndex[at];
        const f = folders[at];
        if (!f || f.status) return json({ message: 'no' }, f?.status ?? 404);
        return json({ adapter: 'docs', storages: ['docs'], dirname: at, read_only: !!f.read_only, perm: f.perm ?? 'editor', files: (f.dirs ?? []).map((n) => ({ type: 'dir', basename: n, path: `${at}/${n}` })), ...(f.e2e_root ? { e2e_root: f.e2e_root } : {}) });
      }
      if (action === 'allowed') {
        await holdAllowed;
        const body = JSON.parse(String(init?.body)) as { permissions: string[]; items: Array<{ path: string }> };
        return json({ allowed: body.items.map((i) => (allowed(i.path) ? body.permissions : [])) });
      }
      if (action === 'newfolder') {
        const body = JSON.parse(String(init?.body)) as { path: string; name: string };
        made.push(`${body.path}|${body.name}`);
        return json({});
      }
      return json({}, 404);
    }),
  );
});
// The stubs stay after a test: tests/setup.ts unmounts the page after this
// file's hooks, and until then it may still ask for something.

interface Exposed {
  uploadFiles(files: File[], path?: string): Promise<boolean>;
  sendFiles(send: HostSend): Promise<HostSendOutcome>;
}

async function explorer(perFolder = false, config: Record<string, unknown> = {}): Promise<VueWrapper & { vm: Exposed }> {
  const w = mount(FileExplorer, {
    attachTo: document.body,
    props: {
      config: {
        endpoint: '/manager',
        adapter: 'docs',
        locale: 'en',
        ...config,
        ...(perFolder ? { permissions: ['files.create'], permissionsByFolder: ['files.create'] } : {}),
      },
    } as never,
  });
  await vi.waitFor(() => expect(screen(w).loading).toBe(false));
  return w as unknown as VueWrapper & { vm: Exposed };
}
/** The explorer's own state: what a click in it would change. */
const screen = (w: VueWrapper) =>
  (w.vm.$ as unknown as { setupState: { load(p: string): Promise<void>; uploadDrop(s: unknown[], to: string, dropped?: File[]): Promise<void>; currentPath: string; loading: boolean; toast: { message: string } | null; hostBodyState: string; opsCenter: { active: { value: Array<{ name: string; errorDetail: string | null }> } } } }).setupState;
const settle = async (ms = 30) => {
  await new Promise((r) => setTimeout(r, ms));
  await flushPromises();
};
const file = (name: string, body = 'x') => new File([body], name);
const send = (over: Partial<HostSend> = {}): HostSend => ({
  names: ['a.txt'],
  load: async () => ({ dirs: [], files: [{ file: file('a.txt'), dir: '' }], unreadable: [] }),
  ...over,
});
const picker = (w: VueWrapper) => w.findAllComponents(DestinationPickerModal).find((c) => c.props('mode') === 'send')!;
const pick = (w: VueWrapper, dest: string) => picker(w).vm.$emit('pick', dest);
const unsent = (w: VueWrapper) => screen(w).opsCenter.active.value.map((o) => [o.name, o.errorDetail]);

describe('uploadFiles(files, path)', () => {
  it('waits for the answer about the folder, where the role is held per folder', async () => {
    const w = await explorer(true);
    const late = gate();
    holdAllowed = late.shut;
    const done = w.vm.uploadFiles([file('a.txt')], 'docs://Inbox');
    await settle();
    expect(sent).toEqual([]);
    late.open();
    expect(await done).toBe(true);
    expect(sent).toEqual([{ to: 'docs://Inbox', name: 'a.txt' }]);
  });

  it('goes to the folder it was given, not the one that is open by then', async () => {
    const w = await explorer();
    const slow = gate();
    holdIndex['docs://Inbox'] = slow.shut;
    const done = w.vm.uploadFiles([file('a.txt'), file('b.txt')], 'docs://Inbox');
    await settle();
    await screen(w).load('docs/Other');
    expect(screen(w).currentPath).toBe('docs/Other');
    slow.open();
    await done;
    expect(sent).toEqual([{ to: 'docs://Inbox', name: 'a.txt' }, { to: 'docs://Inbox', name: 'b.txt' }]);
  });

  it('sends nothing where it may not: read-only, a refused permission, a folder that is gone, a locked encrypted one', async () => {
    const w = await explorer(true);
    folders['docs://Viewer'] = { perm: 'viewer' };
    folders['docs://ReadOnly'] = { read_only: true };
    folders['docs://Secret'] = { e2e_root: 'docs://Secret' };
    allowed = (p) => p !== 'docs://Other';
    for (const no of ['Viewer', 'ReadOnly', 'Other', 'Gone', 'Secret']) {
      expect(await w.vm.uploadFiles([file('a.txt')], `docs://${no}`), no).toBe(false);
    }
    expect(sent).toEqual([]);
  });
});

describe('sendFiles(send)', () => {
  it('keeps the question, and what was picked, when the chosen folder cannot take it', async () => {
    const w = await explorer(true);
    allowed = (p) => p === 'docs://Inbox';
    const load = vi.fn(send().load);
    const done = w.vm.sendFiles(send({ load }));
    await settle();
    pick(w, 'docs://Other');
    await settle();
    expect(load, 'nothing is read for a folder that cannot take it').not.toHaveBeenCalled();
    expect(picker(w).props('open')).toBe(true);
    expect(picker(w).props('refused')).toEqual({ path: 'docs://Other', text: 'Read-only here' });
    pick(w, 'docs://Inbox');
    expect(await done).toBe('sent');
    expect(sent).toEqual([{ to: 'docs://Inbox', name: 'a.txt' }]);
  });

  it('tells the host whether the folder encrypts, and sends nothing when the host was told no', async () => {
    const w = await explorer(true);
    const load = vi.fn(async (_to: { encrypted: boolean }) => null);
    const done = w.vm.sendFiles(send({ load }));
    await settle();
    pick(w, 'docs://Inbox');
    expect(await done).toBe('cancelled');
    expect(load).toHaveBeenCalledWith({ encrypted: false });
    expect(sent).toEqual([]);
    expect(unsent(w), 'the person chose this: nothing failed').toEqual([]);
    await settle();
    expect(picker(w).props('open')).toBe(false);
  });

  it('puts every file under the chosen folder while the person browses elsewhere', async () => {
    const w = await explorer();
    const reading = gate();
    const done = w.vm.sendFiles(
      send({
        load: async () => {
          await reading.shut;
          return { dirs: ['P'], files: [{ file: file('a.txt'), dir: '' }, { file: file('b.txt'), dir: 'P' }], unreadable: [] };
        },
      }),
    );
    await settle();
    pick(w, 'docs://Inbox');
    await settle();
    await screen(w).load('docs/Other');
    expect(screen(w).currentPath).toBe('docs/Other');
    reading.open();
    await done;
    expect(made).toEqual(['docs://Inbox|P']);
    expect(sent).toEqual([{ to: 'docs://Inbox', name: 'a.txt' }, { to: 'docs://Inbox/P', name: 'b.txt' }]);
  });

  it('says everything that was not sent in one row that stays', async () => {
    const w = await explorer();
    const tree = { dirs: [], files: [{ file: file('a.txt'), dir: '' }], unreadable: ['P/key', 'P/socket', 'gone.txt'] };
    const done = w.vm.sendFiles(send({ load: async () => tree }));
    await settle();
    pick(w, 'docs://Inbox');
    await done;
    expect(unsent(w)).toContainEqual(['3 items were not uploaded', 'P/key\nP/socket\ngone.txt']);
  });

  it('sends nothing into a locked encrypted folder below the chosen one, and names it', async () => {
    const w = await explorer();
    folders['docs://Inbox'] = { dirs: ['P'] };
    folders['docs://Inbox/P'] = { e2e_root: 'docs://Inbox/P' };
    const tree = { dirs: ['P', 'Q'], files: [{ file: file('a.txt'), dir: '' }, { file: file('b.txt'), dir: 'P' }, { file: file('c.txt'), dir: 'Q' }], unreadable: [] };
    const done = w.vm.sendFiles(send({ load: async () => tree }));
    await settle();
    pick(w, 'docs://Inbox');
    await done;
    expect(sent).toEqual([{ to: 'docs://Inbox', name: 'a.txt' }, { to: 'docs://Inbox/Q', name: 'c.txt' }]);
    expect(made).toEqual(['docs://Inbox|Q']);
    expect(unsent(w).map(([, detail]) => detail).join()).toContain('“P” is an encrypted folder and it is locked');
  });

  it('says at once why the only thing left out was left out', async () => {
    folders['docs://Inbox'] = { dirs: ['P', 'R'] };
    folders['docs://Inbox/P'] = { e2e_root: 'docs://Inbox/P' };
    folders['docs://Inbox/R'] = { status: 500 };
    for (const [dir, says] of [['P', '“P” is an encrypted folder and it is locked'], ['R', 'Could not upload “R”']] as const) {
      const w = await explorer();
      const tree = { dirs: [dir], files: [{ file: file('b.txt'), dir }], unreadable: [] };
      const done = w.vm.sendFiles(send({ load: async () => tree }));
      await settle();
      pick(w, 'docs://Inbox');
      await done;
      expect(screen(w).toast?.message, dir).toContain(says);
      expect(unsent(w).map(([name]) => name)).toContain('1 item was not uploaded');
      w.unmount();
    }
    expect(sent).toEqual([]);
  });

  it('asks again what is to be sent when it had to wait for another send', async () => {
    const w = await explorer();
    const reading = gate();
    const first = w.vm.sendFiles(send({ load: async () => { await reading.shut; return send().load({ encrypted: false }); } }));
    await settle();
    pick(w, 'docs://Inbox');
    await settle();
    const load = vi.fn(send().load);
    const taken = w.vm.sendFiles(send({ load, current: async () => null }));
    const other = w.vm.sendFiles(send({ names: ['a.txt'], load: async () => ({ dirs: [], files: [{ file: file('late.txt'), dir: '' }], unreadable: [] }), current: async () => ['late.txt'] }));
    await settle();
    reading.open();
    expect(await first).toBe('sent');
    expect(await taken, 'its files went with the first').toBe('replaced');
    await vi.waitFor(() => expect(picker(w).props('open')).toBe(true));
    expect(picker(w).text() + document.body.textContent).toContain('late.txt');
    pick(w, 'docs://Inbox');
    expect(await other).toBe('sent');
    expect(sent.map((s) => s.name)).toEqual(['a.txt', 'late.txt']);
    expect(load).not.toHaveBeenCalled();
  });

  it('names the whole selection when it could not be read at all', async () => {
    const w = await explorer();
    const done = w.vm.sendFiles(send({ names: ['a.txt', 'P'], load: () => Promise.reject(new Error('no')) }));
    await settle();
    pick(w, 'docs://Inbox');
    expect(await done).toBe('refused');
    expect(unsent(w)).toContainEqual(['2 items were not uploaded', 'a.txt\nP']);
    expect(sent).toEqual([]);
  });

  it('asks about a second file of the same name instead of putting it on top of the first', async () => {
    const w = await explorer();
    const files = ['1', '2', '3'].map((b) => ({ file: file('a.txt', b), dir: '' }));
    const done = w.vm.sendFiles(send({ load: async () => ({ dirs: [], files, unreadable: [] }) }));
    await settle();
    pick(w, 'docs://Inbox');
    const twin = () => w.findAllComponents(DraftConflictModal).find((c) => c.props('kind') === 'twin' && c.props('open'));
    await vi.waitFor(() => expect(twin()?.props('suggested')).toBe('a (2).txt'));
    twin()!.vm.$emit('confirm');
    await settle();
    await vi.waitFor(() => expect(twin()?.props('suggested')).toBe('a (3).txt'));
    twin()!.vm.$emit('cancel');
    await done;
    expect(sent.map((s) => s.name)).toEqual(['a.txt', 'a (2).txt']);
    expect(unsent(w)).toContainEqual(['1 item was not uploaded', 'a.txt']);
  });

  it('reads nothing after a cancel, and is cancelled when the host takes the question back', async () => {
    const w = await explorer();
    const load = vi.fn(send().load);
    const closed = w.vm.sendFiles(send({ load }));
    await settle();
    picker(w).vm.$emit('close');
    expect(await closed).toBe('cancelled');
    const window = new AbortController();
    const withdrawn = w.vm.sendFiles(send({ load, signal: window.signal }));
    await settle();
    const first = w.vm.sendFiles(send({ load }));
    expect(await withdrawn, 'the same selection, with more of it').toBe('replaced');
    window.abort();
    await settle();
    expect(picker(w).props('open'), 'the newer question is not the withdrawn one').toBe(true);
    picker(w).vm.$emit('close');
    expect(await first).toBe('cancelled');
    const second = new AbortController();
    const gone = w.vm.sendFiles(send({ load, signal: second.signal }));
    await settle();
    second.abort();
    expect(await gone).toBe('cancelled');
    await settle();
    expect(picker(w).props('open')).toBe(false);
    expect(load).not.toHaveBeenCalled();
  });
});

describe('the storage itself, no longer there', () => {
  it('is said to be not found, not drawn as an empty folder', async () => {
    const w = await explorer();
    await screen(w).load('docs/Inbox');
    expect(screen(w).hostBodyState).toBe('');
    folders['docs://'] = { status: 404 };
    await screen(w).load('');
    expect(screen(w).hostBodyState).toBe('notfound');
  });
});

describe('a host with an upload of its own (config.startUpload)', () => {
  const tree = () => ({ dirs: ['P'], files: [{ file: file('a.txt'), dir: '' }, { file: file('b.txt'), dir: 'P' }], unreadable: [] });

  it('is not asked about what it hands over itself, even when it would take it', async () => {
    const startUpload = vi.fn(() => true);
    const w = await explorer(false, { startUpload });
    const done = w.vm.sendFiles(send({ load: async () => tree() }));
    await settle();
    pick(w, 'docs://Inbox');
    expect(await done).toBe('sent');
    expect(await w.vm.uploadFiles([file('c.txt')], 'docs://Inbox')).toBe(true);
    expect(startUpload).not.toHaveBeenCalled();
    expect(made).toEqual(['docs://Inbox|P']);
    expect(sent.map((s) => `${s.to}/${s.name}`)).toEqual(['docs://Inbox/a.txt', 'docs://Inbox/P/b.txt', 'docs://Inbox/c.txt']);
  });

  it('is asked once about a drop, and what it declines is uploaded here', async () => {
    for (const takes of [true, false]) {
      sent = [];
      const startUpload = vi.fn(() => takes);
      const w = await explorer(false, { startUpload });
      await screen(w).load('docs/Inbox');
      await screen(w).uploadDrop([file('a.txt'), file('b.txt')].map((f) => ({ kind: 'file', file: f })), 'docs://Inbox');
      expect(startUpload).toHaveBeenCalledTimes(1);
      expect(sent.map((s) => s.name)).toEqual(takes ? [] : ['a.txt', 'b.txt']);
      w.unmount();
    }
  });
});

// A drop and the Upload button ask the host first where files would be stored
// for everybody to read (the desktop app: what an encrypted folder holds).
describe('config.confirmUpload', () => {
  const drop = (w: VueWrapper, to: string, name = 'Plan.txt') =>
    screen(w).uploadDrop([{ kind: 'file', file: file(name) }], to, [file(name)]);

  it('a drop goes up on a yes, and nothing of it on a no or a failure', async () => {
    for (const [answer, goes] of [[true, true], [false, false], [new Error('gone'), false]] as const) {
      sent = [];
      const asked: string[][] = [];
      const w = await explorer(false, {
        confirmUpload: async (files: File[]) => {
          asked.push(files.map((f) => f.name));
          expect(sent).toEqual([]);
          if (answer instanceof Error) throw answer;
          return answer;
        },
      });
      await drop(w, 'docs://Inbox');
      await settle();
      expect(asked).toEqual([['Plan.txt']]);
      expect(sent).toEqual(goes ? [{ to: 'docs://Inbox', name: 'Plan.txt' }] : []);
      w.unmount();
    }
  });

  it('a picked file is asked about too', async () => {
    const confirmUpload = vi.fn(async () => false);
    const w = await explorer(false, { confirmUpload });
    const input = w.find('input[type="file"]');
    Object.defineProperty(input.element, 'files', { value: [file('a.txt')], configurable: true });
    await input.trigger('change');
    await settle();
    expect(confirmUpload).toHaveBeenCalledTimes(1);
    expect(sent).toEqual([]);
  });

  it('nobody is asked for an encrypted folder, nor for what the host sends', async () => {
    folders['docs://Safe'] = { e2e_root: 'docs://Safe' };
    const confirmUpload = vi.fn(async () => false);
    const w = await explorer(false, { confirmUpload });
    await drop(w, 'docs://Safe');
    expect(await w.vm.uploadFiles([file('b.txt')], 'docs://Inbox')).toBe(true);
    await settle();
    expect(confirmUpload).not.toHaveBeenCalled();
    expect(sent.map((s) => s.to)).toEqual(['docs://Inbox']);
  });
});
