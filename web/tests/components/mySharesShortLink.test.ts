// "Get short link" in My shares (filex 0.60), and a code of one's own for it
// (0.64.0, filex-shortlink#1). The state and the field are the share
// dialog's (core useShortLinks + ShortLinkCode): ONE behaviour wherever
// "Get short link" is offered.
//
//   - a person the app did not say may choose the code gets the address at
//     once, as before: one click, no field;
//   - a person it did say so for gets the field first, and what is typed is
//     the code "Get short link" sends; a refusal is the app's sentence, in
//     the dialog, with what was typed still there;
//   - a link that already has a short address shows it, and makes nothing.
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';

import en from '@/locales/en.json';
import tr from '@/locales/tr.json';
import { useCapabilitiesStore } from '@/stores/capabilities';
import { closeRowMenus, openRowMenu, pickMenuItem } from '../helpers/rowMenu';

const live = {
  share: {
    id: 1,
    node_id: 12,
    token: 'bce88390ab12cd34ef56ab78cd90ef12',
    has_pin: false,
    pin_recoverable: false,
    download_count: 0,
    created_by: 2,
    created_at: '2026-09-19T09:10:11Z',
    expires_at: '2036-01-01T00:00:00Z',
    state: 'active',
  },
  node_path: '/rapor.pdf',
  storage_name: 'depo',
  url: 'https://files.example.com/s/bce88390ab12cd34ef56ab78cd90ef12',
};

/** What GET /files/short-links answers; tests rewrite it. */
let state: { url?: string; own_code?: boolean } = {};
/** What POST /files/short-links refuses with, when set. */
let refuse = '';
const posted: Record<string, unknown>[] = [];

vi.mock('@/api/client', () => ({
  extractError: (e: unknown, fallback: string) => (e instanceof Error && e.message ? e.message : fallback),
  api: {
    get: vi.fn(async (url: string) => {
      if (url === '/shares') return { data: { items: [live], total: 1, page: 1, page_size: 25 } };
      if (url === '/files/short-links') return { data: state };
      return { data: {} };
    }),
    post: vi.fn(async (url: string, body: Record<string, unknown>) => {
      if (url !== '/files/short-links') return { data: {} };
      posted.push(body);
      if (refuse) throw new Error(refuse);
      return { data: { url: body.code ? `https://l.example.com/${String(body.code)}` : 'https://l.example.com/aB3x9kQ2z' } };
    }),
    patch: vi.fn(),
    put: vi.fn(),
    delete: vi.fn(),
  },
}));

vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn() }) }));

import MyShares from '@/views/MyShares.vue';

function mountPage(locale = 'en') {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  return mount(MyShares, { global: { plugins: [i18n] }, attachTo: document.body });
}

/** The newest element with this test id (a dialog teleports to <body>). */
const lastOf = (id: string): HTMLElement | null => {
  const all = document.querySelectorAll<HTMLElement>(`[data-testid="${id}"]`);
  return all.length ? all[all.length - 1] : null;
};

async function askShort(locale = 'en') {
  const w = mountPage(locale);
  await flushPromises();
  await openRowMenu(w, 'my-share-actions-1');
  await pickMenuItem('my-share-actions-1-short-link');
  await flushPromises();
  return w;
}

describe('My shares — Get short link and a code of one’s own', () => {
  beforeEach(() => {
    setActivePinia(createPinia());
    useCapabilitiesStore().data = { ...useCapabilitiesStore().data, short_links: { available: true } };
    closeRowMenus();
    document.querySelectorAll('[data-testid^="my-share-short"]').forEach((el) => el.remove());
    state = {};
    refuse = '';
    posted.length = 0;
  });

  it('nobody said the code may be chosen: made at once, no field', async () => {
    const w = await askShort();
    expect(posted).toEqual([{ share: live.share.token }]);
    expect(lastOf('my-share-short-url')?.textContent).toBe('https://l.example.com/aB3x9kQ2z');
    expect(lastOf('my-share-short-code')).toBeNull();
    w.unmount();
  });

  it('the app said so: the field first, and what is typed is the code sent', async () => {
    state = { url: '', own_code: true };
    const w = await askShort();
    expect(posted, 'nothing made before the person decides').toEqual([]);
    const field = lastOf('my-share-short-code');
    expect(field?.textContent).toContain('Your own code (optional)');
    const input = lastOf('my-share-short-code-input') as HTMLInputElement;
    input.value = ' offer ';
    input.dispatchEvent(new Event('input'));
    lastOf('my-share-short-get')?.click();
    await flushPromises();
    expect(posted).toEqual([{ share: live.share.token, code: 'offer' }]);
    expect(lastOf('my-share-short-url')?.textContent).toBe('https://l.example.com/offer');
    w.unmount();
  });

  it("a refusal is the app's sentence, in the dialog, and the typed code stays", async () => {
    state = { url: '', own_code: true };
    refuse = 'That code is taken.';
    const w = await askShort();
    const input = lastOf('my-share-short-code-input') as HTMLInputElement;
    input.value = 'offer';
    input.dispatchEvent(new Event('input'));
    lastOf('my-share-short-get')?.click();
    await flushPromises();
    expect(lastOf('my-share-short-error')?.textContent).toContain('That code is taken.');
    expect((lastOf('my-share-short-code-input') as HTMLInputElement).value).toBe('offer');
    w.unmount();
  });

  it('a link that already has a short address shows it and makes nothing', async () => {
    state = { url: 'https://l.example.com/kept', own_code: true };
    const w = await askShort();
    expect(posted).toEqual([]);
    expect(lastOf('my-share-short-url')?.textContent).toBe('https://l.example.com/kept');
    expect(lastOf('my-share-short-code')).toBeNull();
    w.unmount();
  });

  it('Turkish: the field in the reader’s language', async () => {
    state = { url: '', own_code: true };
    const w = await askShort('tr');
    expect(lastOf('my-share-short-code')?.textContent).toContain('Kendi kodunuz (isteğe bağlı)');
    w.unmount();
  });
});
