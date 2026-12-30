// Restoring a version: the dialog offers a choice only where there is one.
//
// ⚠ GitHub #202: both dialogs had a checkbox for keeping the current content
// first, and with the server's overwrite guard on (the default) it was kept
// whatever the box said. The list of versions now says which holds
// (`restore_saves_current`): then the dialog says that the current version is
// saved, and the checkbox stays where the guard is off or the server is older
// and says nothing.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';

import InspectorPanel from '@brftech/filex-core/src/components/InspectorPanel.vue';
import { useFileApi } from '@brftech/filex-core/src/composables/useFileApi';
import FileVersions from '@/views/FileVersions.vue';
import en from '@/locales/en.json';
import tr from '@/locales/tr.json';
import { teardownDom } from '../helpers/teardown';

const VERSION = { id: 3, node_id: 6, version_n: 2, size: 10, created_at: '2026-12-20T10:00:00Z' };
const SAID = {
  en: 'The current version is saved automatically before restoring.',
  tr: 'Şimdiki sürüm, geri yüklemeden önce kendiliğinden saklanır.',
};

let answer: Record<string, unknown> = {};

vi.mock('@/api/client', () => ({
  extractError: (_e: unknown, f: string) => f,
  api: {
    get: vi.fn(async () => ({ data: answer })),
    post: vi.fn(async () => ({ data: { ok: true } })),
    delete: vi.fn(),
  },
}));
vi.mock('vue-router', async (orig) => ({
  ...(await orig<typeof import('vue-router')>()),
  useRoute: () => ({ params: { nodeId: '6' } }),
  useRouter: () => ({ push: vi.fn() }),
}));

afterEach(async () => {
  await teardownDom();
  vi.unstubAllGlobals();
});

const button = (w: VueWrapper, re: RegExp) => w.findAll('button').find((b) => re.test(b.text().trim()));

/** The details panel over the real file API, its confirm step open. */
async function panel(locale: 'en' | 'tr') {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(JSON.stringify(answer), { status: 200, headers: { 'Content-Type': 'application/json' } })),
  );
  const real = useFileApi({ apiBase: '/api/files' } as never);
  const no = async () => {
    throw new Error('not here');
  };
  const api = {
    listVersions: real.listVersions,
    listShares: async () => ({ shares: [] }),
    listPermissions: no,
    listComments: no,
  };
  const node = { id: 6, path: 'demo://a.txt', basename: 'a.txt', type: 'file' as const, extension: 'txt', size: 20, last_modified: 1_757_000_000_000 };
  const w = mount(InspectorPanel, {
    props: { api: api as never, nodes: [node], dirLabel: 'demo', dirCount: 1, locale },
    attachTo: document.body,
  });
  const [tab, restore] = locale === 'tr' ? [/^Etkinlik$/, /^Geri yükle$/] : [/^Activity$/, /^Restore$/];
  await vi.waitFor(() => expect(button(w, tab)).toBeTruthy());
  await button(w, tab)!.trigger('click');
  await vi.waitFor(() => expect(button(w, restore)).toBeTruthy());
  await button(w, restore)!.trigger('click');
  return w.find('.fe-inspector__confirm').element as HTMLElement;
}

/** The admin's File history page, its restore dialog open. */
async function page(locale: 'en' | 'tr') {
  const pinia = createPinia();
  setActivePinia(pinia);
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  const w = mount(FileVersions, { global: { plugins: [pinia, i18n] }, attachTo: document.body });
  await flushPromises();
  w.findComponent({ name: 'DataTable' }).vm.$emit('row-action', 'restore', VERSION);
  await flushPromises();
  return document.body;
}

describe.each([
  ['the details panel', panel],
  ['the File versions page', page],
])('restoring a version from %s', (_name, open) => {
  it.each(['en', 'tr'] as const)('says the current version is saved, and asks nothing (%s)', async (locale) => {
    answer = { versions: [VERSION], node_id: 6, restore_saves_current: true };
    const box = await open(locale);
    expect(box.textContent).toContain(SAID[locale]);
    expect(box.querySelector('input[type="checkbox"]')).toBeNull();
  });

  it.each([
    ['the guard is off', { restore_saves_current: false }],
    ['the server does not say', {}],
  ])('keeps the checkbox when %s', async (_why, said) => {
    answer = { versions: [VERSION], node_id: 6, ...said };
    const box = await open('en');
    expect(box.textContent).not.toContain(SAID.en);
    const check = box.querySelector<HTMLInputElement>('input[type="checkbox"]');
    expect(check).not.toBeNull();
    expect(check!.checked).toBe(true);
  });
});
