// The editor tab (/files/edit, views/Editor.vue) opened by its address on a
// file of an end-to-end encrypted folder. Before, it fetched the ciphertext
// and showed that (or handed ONLYOFFICE its address): the page knew no
// password. Now it asks the server what the file is, asks the person for the
// folder's password, and hands the file to the app in the clear.
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { createI18n } from 'vue-i18n';
import { createMemoryHistory, createRouter } from 'vue-router';
import { createPinia } from 'pinia';

import en from '@/locales/en.json';
import Editor from '@/views/Editor.vue';
import { createEncryptedFolder, encryptFile, type CreatedFolder } from '../../../packages/core/src/lib/e2ecrypto';
import { encryptName } from '../../../packages/core/src/lib/e2enames';
import { teardownDom } from '../helpers/teardown';
import { answerAccountPrefs } from '../helpers/accountPrefs';

answerAccountPrefs();

const PW = 'correct horse battery';
const OFFICE = {
  plugin: 'office',
  id: 'editor',
  placement: 'viewer',
  label: { en: 'Office' },
  applies: { ext: ['docx'] },
  ui: { url: '/_appui/office/0123456789abcdef/index.html', grants: ['files:read', 'files:write', 'files:e2e-plaintext', 'ui'], engine: false, version: '1.0.0' },
};

let made: CreatedFolder;
let hidden: CreatedFolder;
let hiddenName = '';
let cipher: ArrayBuffer;
beforeAll(async () => {
  made = await createEncryptedFolder(PW);
  hidden = await createEncryptedFolder(PW, { encryptNames: true });
  hiddenName = (await encryptName(hidden.names!, 'rapor.docx', hidden.names!.rootId)).stored;
  cipher = await encryptFile(made.fmk, new TextEncoder().encode('gizli').buffer as ArrayBuffer);
}, 60_000);

afterEach(async () => {
  await teardownDom();
  vi.restoreAllMocks();
});

const settle = async () => {
  for (let i = 0; i < 8; i++) {
    await new Promise((r) => setTimeout(r, 0));
    await flushPromises();
  }
};

let asked: string[] = [];
let router: ReturnType<typeof createRouter>;

async function openEditor(name: string, what: { folder?: CreatedFolder; vault?: boolean; query?: string; noApp?: boolean; perm?: string; coedit?: (path: string) => void }) {
  asked = [];
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input: RequestInfo | URL) => {
    const u = new URL(String(input instanceof Request ? input.url : input), 'http://filex.test');
    asked.push(u.pathname + u.search);
    const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { 'content-type': 'application/json' } });
    if (u.pathname.includes('/coedit/')) {
      what.coedit?.(u.pathname);
      // Still joining: the session itself is textSession.test.ts's.
      if (u.pathname.endsWith('/join')) return new Promise<Response>(() => undefined);
      return json(u.pathname.endsWith('/status') ? { active: false } : {});
    }
    if (u.pathname.endsWith('/plugins/actions')) return json({ actions: [], views: what.noApp ? [] : [OFFICE] });
    if (u.pathname.endsWith('/capabilities')) {
      return json({ apps_e2e_plaintext: true, edit_kinds: { office: ['docx'], text: ['txt', 'csv'], text_names: [], text_mime_prefixes: ['text/'], text_mimes: [] }, onlyoffice_url: 'https://office.test', external: { onlyoffice: { configured: true, reachable: true, state: 'ok' } } });
    }
    const path = u.searchParams.get('path') ?? '';
    if (u.searchParams.get('action') === 'file') {
      return json({
        adapter: 'docs',
        files: what.vault ? [] : [{ path, basename: name, type: 'file', extension: name.split('.').pop(), size: 9, last_modified: 1, ...(what.folder ? { encrypted: 'folder' } : {}), ...(what.perm ? { perm: what.perm } : {}) }],
        ...(what.folder ? { e2e_root: 'docs://Kasa' } : {}),
        ...(what.vault ? { e2e_root: 'docs://Kasa', e2e_vault_root: 'docs://Kasa' } : {}),
      });
    }
    if (path.endsWith('.filex-e2e.json')) return json(what.folder!.marker);
    return new Response(cipher.slice(0), { status: 200 });
  });
  router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/files/edit', name: 'files.edit', component: Editor },
      { path: '/explore', name: 'explore', component: { template: '<i />' } },
    ],
  });
  await router.push(`/files/edit?path=${encodeURIComponent(`docs://Kasa/${name}`)}&mode=edit${what.query ?? ''}`);
  await router.isReady();
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } });
  mount({ template: '<router-view />' }, { global: { plugins: [router, i18n, createPinia()] }, attachTo: document.body });
  await settle();
}

const lock = () => document.querySelector<HTMLElement>('[data-testid="e2e-lock"]');
const frame = () => document.querySelector('iframe[data-testid="app-frame"]');
async function type(password: string) {
  const input = lock()!.querySelector<HTMLInputElement>('input[type="password"]')!;
  input.value = password;
  input.dispatchEvent(new Event('input'));
  await flushPromises();
  lock()!.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
}

describe('the editor tab on a file of an encrypted folder', () => {
  it('asks for the folder’s password first, and reads nothing of the file until then', async () => {
    await openEditor('rapor.docx', { folder: made });
    expect(lock(), 'the lock screen').not.toBeNull();
    expect(lock()!.textContent).toContain('Kasa');
    expect(frame()).toBeNull();
    expect(asked.filter((u) => /action=(preview|download)|onlyoffice\/config/.test(u)), 'no ciphertext was fetched').toEqual([]);
  });

  it('says a wrong password, and opens the document in the app with the right one', async () => {
    await openEditor('rapor.docx', { folder: made });
    await type('not the password');
    await vi.waitFor(() => expect(lock()!.querySelector('[role="alert"]')?.textContent).toContain('Wrong password'), { timeout: 20_000 });
    expect(frame()).toBeNull();
    await type(PW);
    await vi.waitFor(() => expect(frame()?.getAttribute('src')).toContain('/_appui/office/'), { timeout: 20_000 });
    expect(lock()).toBeNull();
    expect(document.title).toBe('rapor.docx');
    expect(asked.some((u) => u.includes('onlyoffice/config')), 'ONLYOFFICE is never asked').toBe(false);
  });

  it('level 2: opened by its real name, which is in no address and no title', async () => {
    await openEditor(hiddenName, { folder: hidden });
    await type(PW);
    await vi.waitFor(() => expect(frame()?.getAttribute('src')).toContain('/_appui/office/'), { timeout: 20_000 });
    expect(asked.join(' ')).not.toContain('rapor');
    expect(router.currentRoute.value.fullPath).not.toContain('docx');
    expect(document.title).toBe('🔒 Encrypted item');
  });

  it('a text opens in filex’s own editor, which reads and seals it with this page’s key', async () => {
    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:filex/copy');
    const joins: string[] = [];
    await openEditor('not.txt', { folder: made, coedit: (p) => joins.push(p) });
    await type(PW);
    await vi.waitFor(() => expect(joins.some((p) => p.endsWith('/coedit/join'))).toBe(true), { timeout: 20_000 });
    expect(document.querySelector('[data-testid="together"]')).not.toBeNull();
    expect(asked.some((u) => u.includes('save-text')), 'never saved in the clear').toBe(false);
  });

  it('one that may not be changed is only shown', async () => {
    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:filex/copy');
    const joins: string[] = [];
    await openEditor('not.txt', { folder: made, perm: 'viewer', coedit: (p) => joins.push(p) });
    await type(PW);
    await vi.waitFor(() => expect(document.querySelector('.fe-viewer')).not.toBeNull(), { timeout: 20_000 });
    await settle();
    expect(joins.filter((p) => p.endsWith('/coedit/join'))).toEqual([]);
    expect(document.querySelector('[data-testid="together"]')).toBeNull();
  });

  it('filex’s own viewer gets the decrypted copy of anything else, only to look at', async () => {
    const copy = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:filex/copy');
    await openEditor('not.csv', { folder: made });
    await type(PW);
    await vi.waitFor(() => expect(document.querySelector('.fe-viewer')).not.toBeNull(), { timeout: 20_000 });
    expect(frame()).toBeNull();
    const blob = copy.mock.calls.map((c) => c[0] as Blob).at(-1)!;
    expect(await blob.text()).toBe('gizli');
    expect(asked.some((u) => u.includes('onlyoffice/config'))).toBe(false);
  });

  it('no app may open it: says why, not that ONLYOFFICE is to be set up', async () => {
    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:filex/copy');
    await openEditor('rapor.docx', { folder: made, noApp: true });
    await type(PW);
    await vi.waitFor(() => expect(document.body.textContent).toContain('a document server cannot read it'), { timeout: 20_000 });
    expect(document.body.textContent).not.toContain('ONLYOFFICE');
    expect(asked.some((u) => u.includes('onlyoffice/config'))).toBe(false);
  });

  it('a vault’s file: open it from its folder', async () => {
    await openEditor('rapor.docx', { vault: true });
    expect(lock()).toBeNull();
    expect(frame()).toBeNull();
    expect(document.querySelector('[data-testid="e2e-elsewhere"]')?.textContent).toContain('Open this document from its folder');
    document.querySelector<HTMLButtonElement>('[data-testid="e2e-open-folder"]')!.click();
    await vi.waitFor(() => expect(router.currentRoute.value.fullPath).toBe('/explore#docs/Kasa'));
  });

  it('a plain document opens as before', async () => {
    await openEditor('rapor.docx', { query: '&app=office/editor' });
    expect(lock()).toBeNull();
    expect(frame()?.getAttribute('src')).toContain('/_appui/office/');
    expect(document.querySelector('[data-testid="e2e-elsewhere"]')).toBeNull();
  });
});
