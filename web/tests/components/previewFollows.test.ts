// #630 - a file on screen follows its new versions (PreviewModal), what was
// typed is never replaced by one, and a file another program holds is shown
// until it is free.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { defineComponent, h } from 'vue';

vi.mock('@brftech/filex-core/src/composables/useMonacoLoader', async (orig) => ({
  ...(await orig<typeof import('@brftech/filex-core/src/composables/useMonacoLoader')>()),
  ensureMonaco: async () => null,
  getMonaco: () => null,
}));
import PreviewModal from '@brftech/filex-core/src/modals/PreviewModal.vue';
import { takeServerRules } from '@brftech/filex-core/src/lib/serverRules';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';
import { teardownDom } from '../helpers/teardown';

const Together = defineComponent({
  name: 'TextTogether',
  emits: ['fallback'],
  setup(_p, { expose }) {
    expose({ confirmClose: async () => true, asks: () => false, leaveNow: () => undefined, bytes: () => null });
    return () => h('div', { 'data-testid': 'stub-together' });
  },
});

let row: { size: number; last_modified: number } | null;
let lock: { name: string; since: string; mine: boolean; message?: string } | null;
let body = 'first';
let reads = 0;
let w: VueWrapper;
beforeEach(() => {
  vi.useFakeTimers();
  row = { size: 5, last_modified: 1000 };
  lock = null;
  body = 'first';
  reads = 0;
  takeServerRules({ edit_kinds: { office: [], text: ['txt', 'md'], text_names: [], text_mime_prefixes: ['text/'], text_mimes: [] } });
  vi.stubGlobal('fetch', vi.fn(async () => {
    reads++;
    return new Response(body, { status: 200, headers: { 'Content-Type': 'text/plain', ...(row ? { 'X-Filex-Version': `${row.size}:${row.last_modified}` } : {}) } });
  }));
});
afterEach(async () => {
  w.unmount();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  await teardownDom();
});

const api = (more = {}) => ({ fileRow: vi.fn(async () => ({ files: row ? [row] : [] })), fileLock: vi.fn(async () => lock), ...more });
async function open(name: string, props: Record<string, unknown> = {}) {
  w = mount(PreviewModal, {
    attachTo: document.body,
    global: { stubs: { TextTogether: Together } },
    props: {
      open: true, locale: 'en', openMode: 'view', api: api() as never,
      file: { path: `main://${name}`, basename: name, extension: name.split('.').pop(), type: 'file', size: 5 } as FileNode,
      previewUrl: (p: string) => `/preview?path=${p}`, downloadUrl: (p: string) => `/download?path=${p}`, ...props,
    },
  });
  await later(1600);
}
async function later(ms: number) {
  await vi.advanceTimersByTimeAsync(ms);
  await flushPromises();
}
const at = (id: string) => document.querySelector<HTMLElement>(`[data-testid="${id}"]`);
const img = () => document.querySelector<HTMLImageElement>('.fe-viewer img[src*="/preview"], .fe-viewer img[src^="blob:"]');

describe('a file on screen', () => {
  it('is loaded again when it changed, and only then', async () => {
    await open('photo.png');
    expect(img()!.getAttribute('src')).toBe('/preview?path=main://photo.png');
    await later(30_000);
    expect(img()!.getAttribute('src')).not.toContain('_rev');
    row = { size: 9, last_modified: 2000 };
    await later(30_000);
    expect(img()!.getAttribute('src')).toContain('_rev=1');
    expect(at('outside-note')!.textContent).toContain('The file changed');
  });

  it('at once, with who saved it, when the host heard it', async () => {
    await open('photo.png');
    row = { size: 9, last_modified: 2000 };
    (w.vm as unknown as { lookAgain(by?: string): void }).lookAgain('Ayşe');
    await later(0);
    expect(at('outside-note')!.textContent).toContain('Ayşe saved this file');
  });

  it('a text is read again', async () => {
    await open('a.txt');
    body = 'second';
    row = { size: 6, last_modified: 2000 };
    await later(30_000);
    expect(reads).toBe(2);
    expect(document.querySelector('.fe-viewer')!.textContent).toContain('second');
  });

  it('what is typed stays, and its autosave stops', async () => {
    await open('a.md', { openMode: 'edit', saveTextEndpoint: '/save' });
    const box = document.querySelector<HTMLTextAreaElement>('.fe-viewer textarea')!;
    row = { size: 6, last_modified: 2000 };
    box.value = 'mine';
    box.dispatchEvent(new Event('input'));
    (w.vm as unknown as { lookAgain(): void }).lookAgain();
    await later(5000);
    expect(box.value).toBe('mine');
    expect(vi.mocked(fetch).mock.calls.filter((c) => String(c[0]) === '/save')).toEqual([]);
    expect(document.querySelector('.fe-viewer')!.textContent).toContain('Changed elsewhere since you opened it');
  });

  it('one that is gone stays on screen, and it says so', async () => {
    await open('photo.png');
    row = null;
    await later(30_000);
    expect(img()!.getAttribute('src')).not.toContain('_rev');
    expect(at('outside-note')!.textContent).toContain('moved or deleted');
  });

  it('a decrypted copy is made again by the host; where it cannot, the old one stays', async () => {
    let copy = 'blob:filex/1';
    const refreshCopy = vi.fn(async () => {
      copy = 'blob:filex/2';
      return true;
    });
    await open('photo.png', { previewUrl: () => copy, refreshCopy });
    row = { size: 9, last_modified: 2000 };
    await later(30_000);
    expect(img()!.getAttribute('src')).toBe('blob:filex/2');
    refreshCopy.mockResolvedValueOnce(false);
    row = { size: 10, last_modified: 3000 };
    await later(30_000);
    expect(refreshCopy).toHaveBeenCalledTimes(2);
    expect(img()!.getAttribute('src')).toBe('blob:filex/2');
  });

  it.each([
    ['a draft', { file: { path: 'main://.filex-drafts/7/abcdef12/a.txt', basename: 'a.txt', extension: 'txt', type: 'file' } }],
    ['a vault’s file', { file: { path: 'main://V/a.png', basename: 'a.png', extension: 'png', type: 'file', vault_root: 'main://V' } }],
    ['an opened .fxe', { file: { path: 'main://a.fxe', basename: 'a.png', extension: 'png', type: 'file', fxe_name: 'a.png' } }],
  ])('%s is not asked about', async (_n, props) => {
    const calls = api();
    await open('a.png', { ...props, api: calls });
    await later(60_000);
    expect(calls.fileRow).not.toHaveBeenCalled();
  });
});

describe('a file another program holds', () => {
  const held = { openMode: 'edit', saveTextEndpoint: '/save' };
  const together = { textTogether: { status: async () => ({ active: false }) } };
  async function refused(props: Record<string, unknown> = {}) {
    lock = { name: 'Bora', since: '', mine: false, message: 'Bora has it open.' };
    await open('a.txt', { ...held, api: api(together), ...props });
    w.findComponent(Together).vm.$emit('fallback', 'coedit_locked', 'Bora has it open.');
    await later(0);
  }

  it('is shown, with who has it, and nobody can type', async () => {
    await refused();
    expect(at('together-refused')!.textContent).toContain('Bora has it open.');
    expect(document.querySelector('.fe-viewer textarea')).toBeNull();
    expect(document.querySelector('.fe-viewer')!.textContent).toContain('first');
    expect(at('held-ask'), 'nobody to ask in an ordinary folder').toBeNull();
  });

  it('once it is free, editing starts with a button', async () => {
    await refused();
    lock = null;
    await later(32_000);
    expect(at('stub-together')).toBeNull();
    at('held-edit')!.click();
    await later(0);
    expect(at('stub-together')).not.toBeNull();
    expect(at('together-refused')).toBeNull();
  });

  it('for who asked, by itself', async () => {
    let shown: (name: string) => void = () => undefined;
    const invite = vi.fn(async (cb: (name: string) => void) => {
      shown = cb;
      return true;
    });
    await refused({ invite });
    at('held-ask')!.click();
    await later(0);
    expect(invite).toHaveBeenCalledTimes(1);
    expect(at('held-asked')!.textContent).toBe('Asking…');
    expect(at('held-ask')).toBeNull();
    shown('Bora');
    await later(11_000);
    expect(at('held-asked')!.textContent).toContain('Shown to Bora');
    lock = null;
    await later(32_000);
    expect(at('stub-together')).not.toBeNull();
  });

  it.each([
    ['nobody answered in time', true, 10_000],
    ['it could not be sent', false, 0],
  ])('%s: it says so, can be asked again, and still opens once it is free', async (_n, sent, wait) => {
    let shown: (name: string) => void = () => undefined;
    await refused({ invite: async (cb: (name: string) => void) => {
      shown = cb;
      return sent;
    } });
    at('held-ask')!.click();
    await later(wait);
    expect(at('held-asked')!.textContent).toContain('Could not be reached');
    expect(at('held-ask')).not.toBeNull();
    // Back at their computer after all.
    shown('Bora');
    await later(0);
    expect(at('held-asked')!.textContent).toContain('Shown to Bora');
    lock = null;
    await later(32_000);
    expect(at('stub-together')).not.toBeNull();
  });

  it('one’s own other program is not asked', async () => {
    await refused({ invite: async () => true });
    lock = { name: 'Ayşe', since: '', mine: true };
    await later(32_000);
    expect(at('held-ask')).toBeNull();
  });
});
