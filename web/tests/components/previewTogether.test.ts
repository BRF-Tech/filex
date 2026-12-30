// #630 - which editor the viewer opens a text in (PreviewModal): the one
// several people share, wherever the server has it; the one for one person
// where that one hands the file back; and never a plain read of an encrypted
// file's bytes into an editor that saves them in the clear.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { defineComponent, h } from 'vue';

vi.mock('@brftech/filex-core/src/composables/useMonacoLoader', async (orig) => ({
  ...(await orig<typeof import('@brftech/filex-core/src/composables/useMonacoLoader')>()),
  ensureMonaco: async () => null,
  getMonaco: () => null,
}));
import PreviewModal from '@brftech/filex-core/src/modals/PreviewModal.vue';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';
import { takeServerRules } from '@brftech/filex-core/src/lib/serverRules';
import { teardownDom } from '../helpers/teardown';

const Together = defineComponent({
  name: 'TextTogether',
  props: ['path', 'readOnly', 'e2e', 'language'],
  emits: ['fallback', 'saved', 'text', 'unsaved'],
  setup(_p, { expose, slots }) {
    expose({ confirmClose: async () => together.close, asks: () => together.asks, leaveNow: () => undefined, bytes: () => new TextEncoder().encode('on screen') });
    return () => h('div', { 'data-testid': 'stub-together' }, slots.default?.());
  },
});
const together = { close: true, asks: false };
let active = false;
let reads: string[] = [];
let w: VueWrapper | null = null;

beforeEach(() => {
  active = false;
  reads = [];
  together.close = true;
  together.asks = false;
  takeServerRules({ edit_kinds: { office: [], text: ['txt', 'csv', 'md'], text_names: [], text_mime_prefixes: ['text/'], text_mimes: [] } });
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    reads.push(String(url));
    return new Response('the text', { status: 200, headers: { 'Content-Type': 'text/plain' } });
  }));
});
afterEach(() => {
  w?.unmount();
  w = null;
  vi.unstubAllGlobals();
  teardownDom();
});

const api = (more = {}) => ({ textTogether: { status: async () => ({ active, app: 'filex-text' }) }, ...more });
async function open(file: Partial<FileNode>, props: Record<string, unknown> = {}) {
  w = mount(PreviewModal, {
    attachTo: document.body,
    global: { stubs: { TextTogether: Together } },
    props: {
      open: true, locale: 'en', openMode: 'edit', saveTextEndpoint: '/api/files/save-text', api: api() as never,
      file: { path: 'main://a.txt', basename: 'a.txt', extension: 'txt', type: 'file', size: 8, ...file } as FileNode,
      previewUrl: (p: string) => `/preview?path=${p}`, downloadUrl: (p: string) => `/download?path=${p}`, ...props,
    },
  });
  await flushPromises();
  await flushPromises();
  return w;
}
const shared = () => w!.findComponent(Together);

describe('the viewer and the shared editor', () => {
  it('a text opened for editing goes to it, and is not read here', async () => {
    await open({});
    expect(shared().exists()).toBe(true);
    expect(shared().props('readOnly')).toBe(false);
    expect(reads).toEqual([]);
  });

  it('a Markdown file keeps its preview beside it, drawn from what is typed', async () => {
    await open({ path: 'main://a.md', basename: 'a.md', extension: 'md' });
    expect(shared().props('language')).toBe('markdown');
    shared().vm.$emit('text', '# Plan');
    await vi.waitFor(() => expect(w!.find('[data-testid="together-preview"]').exists() || document.querySelector('.fe-preview__md')).toBeTruthy());
  });

  it('handed back: the editor for one person opens it, with who has the file', async () => {
    await open({});
    shared().vm.$emit('fallback', 'coedit_locked', 'Bora has it open.');
    await flushPromises();
    expect(shared().exists()).toBe(false);
    expect(reads.some((r) => r.includes('main://a.txt'))).toBe(true);
    expect(document.querySelector('[data-testid="together-refused"]')?.textContent).toContain('Bora has it open.');
  });

  it.each([
    ['a host without the address', {}, { api: { textTogether: null } }],
    ['no api at all', {}, { api: null }],
    ['a draft', { path: 'main://.filex-drafts/7/abcdef12/a.txt' }, {}],
    ['a file over the limit', { size: 6 << 20 }, {}],
    ['a file nobody saves here', {}, { saveTextEndpoint: null }],
    ['an encrypted file without its key here', { encrypted: 'folder' }, {}],
  ])('%s: as before', async (_n, file, props) => {
    await open(file as Partial<FileNode>, props);
    expect(shared().exists()).toBe(false);
  });

  it('a file of an encrypted folder open here: edited, through the door', async () => {
    const door = { folderKeys: () => null };
    await open({ encrypted: 'folder' }, { saveTextEndpoint: null, textE2e: { door, unlock: async () => null } });
    expect(shared().props('e2e')).toEqual(door);
  });

  it('there, Edit is offered on a text and on nothing else, and Download gives the text on screen', async () => {
    const e2e = { encrypted: 'folder' as const, e2e_root: 'main://Kasa' };
    const props = { newTabEnabled: true, saveTextEndpoint: null, textE2e: { door: { folderKeys: () => null }, unlock: async () => null } };
    const edit = () => document.querySelector('[data-testid="viewer-edit"]');
    await open(e2e, { ...props, openMode: 'view' });
    expect(edit()).not.toBeNull();
    w!.unmount();
    await open({ ...e2e, path: 'main://a.csv', basename: 'a.csv', extension: 'csv' }, { ...props, openMode: 'view' });
    expect(edit()).toBeNull();
    w!.unmount();
    await open(e2e, { newTabEnabled: true, openMode: 'view' });
    expect(edit(), 'the folder is not open here').toBeNull();
    w!.unmount();

    await open(e2e, props);
    const made = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:filex/now');
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => undefined);
    const a = document.querySelector('.fe-viewer__acts a[href^="/download"]')!;
    const e = new MouseEvent('click', { bubbles: true, cancelable: true });
    a.dispatchEvent(e);
    expect(e.defaultPrevented).toBe(true);
    expect(await (made.mock.calls[0][0] as Blob).text()).toBe('on screen');
    made.mockRestore();
    click.mockRestore();
  });

  it('something unsaved is marked by the document’s name', async () => {
    await open({});
    shared().vm.$emit('unsaved', true);
    await flushPromises();
    const name = () => document.querySelector('.fe-viewer__name')!;
    expect(name().classList.contains('fe-viewer__name--unsaved')).toBe(true);
    expect(name().getAttribute('aria-label')).toBe('a.txt, not saved yet');
    expect(w!.emitted('text-unsaved')).toEqual([[true]]);
    shared().vm.$emit('unsaved', false);
    await flushPromises();
    expect(name().classList.contains('fe-viewer__name--unsaved')).toBe(false);
  });

  it('a look joins only while somebody is in it, and only reads', async () => {
    await open({}, { openMode: 'view' });
    expect(shared().exists()).toBe(false);
    w!.unmount();
    active = true;
    await open({}, { openMode: 'view' });
    expect(shared().props('readOnly')).toBe(true);
  });

  it('closing waits for its answer, and a tab with something unsaved asks', async () => {
    await open({});
    together.close = false;
    (document.querySelector('[data-testid="viewer-close"]') as HTMLElement).click();
    await flushPromises();
    expect(w!.emitted('close')).toBeUndefined();
    together.close = true;
    (document.querySelector('[data-testid="viewer-close"]') as HTMLElement).click();
    await flushPromises();
    expect(w!.emitted('close')).toHaveLength(1);
    const ask = () => {
      const e = new Event('beforeunload', { cancelable: true });
      window.dispatchEvent(e);
      return e.defaultPrevented;
    };
    expect(ask()).toBe(false);
    together.asks = true;
    expect(ask()).toBe(true);
  });
});
