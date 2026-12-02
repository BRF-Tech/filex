// Task #381 on the panel.
//
//  - The new-storage form's access-control switch starts from the server's
//    default for a new storage (`default_rbac_enabled`: on), never a value of
//    its own, and the create sends what the switch shows.
//  - "Open to every new account": a storage with per-item access control off,
//    on an install where a sign-in provider opens an account for anybody at a
//    first sign-in, is warned about - on the storage list, the storage page
//    and the Identity providers page - with one click to the storage's Access
//    section. The SERVER decides what is open (`open_first_sign_in`,
//    `open_storages`); the panel draws it.
//
// Through the REAL views, api modules and stores; only the HTTP layer is fake.
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';
import { createMemoryHistory, createRouter } from 'vue-router';

import StorageNew from '@/views/StorageNew.vue';
import StorageEdit from '@/views/StorageEdit.vue';
import Storages from '@/views/Storages.vue';
import AuthProviders from '@/views/AuthProviders.vue';
import OpenFirstSignInNotice from '@/components/OpenFirstSignInNotice.vue';
import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

const calls: Array<{ method: string; url: string; body?: Record<string, unknown> }> = [];

const fx = vi.hoisted(() => ({
  defaultRbac: true as boolean | undefined,
  editRow: {} as Record<string, unknown>,
  listRows: [] as Array<Record<string, unknown>>,
  providersBody: {} as Record<string, unknown>,
  // How long the driver list takes to answer (ms): 0 answers at once.
  driversDelayMs: 0,
}));

vi.mock('@/api/client', () => ({
  extractError: (_e: unknown, f: string) => f,
  api: {
    get: vi.fn(async (url: string) => {
      calls.push({ method: 'get', url });
      if (url === '/admin/storage-drivers') {
        if (fx.driversDelayMs) await new Promise((r) => setTimeout(r, fx.driversDelayMs));
        const local: Record<string, unknown> = {
          driver: 'local',
          label: 'Local',
          i18n_key: 'storages.driver.local',
          capabilities: {},
          fields: [{ key: 'path', type: 'string', label: 'Filesystem path', i18n_key: 'storages.fields.path', required: true, root: true }],
          lazy_fields: [],
          default_sync_mode: 'lazy',
        };
        if (fx.defaultRbac !== undefined) local.default_rbac_enabled = fx.defaultRbac;
        return { data: [local] };
      }
      if (url === '/admin/storages/7') return { data: fx.editRow };
      if (url === '/admin/storages') return { data: fx.listRows };
      if (url === '/admin/auth-providers') return { data: fx.providersBody };
      return { data: [] };
    }),
    post: vi.fn(async (url: string, body: Record<string, unknown>) => {
      calls.push({ method: 'post', url, body });
      return { data: { id: 9, ...body } };
    }),
    patch: vi.fn(async (url: string, body: Record<string, unknown>) => {
      calls.push({ method: 'patch', url, body });
      return { data: { ...fx.editRow, ...body } };
    }),
    put: vi.fn(),
    delete: vi.fn(),
  },
}));

// The Identity providers page's defaults card reaches the network on its own
// (instanceSettingsCard.test.ts covers it).
vi.mock('@/components/settings/InstanceSettingsCard.vue', () => ({ default: { template: '<div />' } }));

const OIDC = { name: 'oidc', driver: 'oidc' };
/** The Identity providers page's own rows: one provider, the password one. */
const LOCAL_ROW = { name: 'local', driver: 'local', enabled: true, origin: 'environment', from: 'FILEX_AUTH_DRIVERS', state: 'running' };
const CORP = { name: 'corp-sso', driver: 'oidc', label: 'Corp SSO' };

async function mountPage(component: unknown, path: string, locale = 'en') {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/storages', name: 'storages', component: { template: '<div />' } },
      { path: '/storages/new', name: 'storages.new', component: { template: '<div />' } },
      { path: '/storages/:id', name: 'storages.edit', component: { template: '<div />' } },
      { path: '/auth-providers', name: 'auth-providers', component: { template: '<div />' } },
      { path: '/auth-providers/:name', name: 'auth-providers.edit', component: { template: '<div />' } },
    ],
  });
  await router.push(path);
  await router.isReady();
  vi.spyOn(router, 'push').mockResolvedValue(undefined);
  vi.spyOn(router, 'replace').mockResolvedValue(undefined);
  const w = mount(component as never, { global: { plugins: [i18n, router] } });
  await flushPromises();
  return w;
}

const rbacSwitch = (w: ReturnType<typeof mount>) => w.find('[data-testid="storage-new-rbac"] [role="switch"]');
const notice = (w: ReturnType<typeof mount>) => w.find('[data-testid="open-first-sign-in"]');

beforeEach(() => {
  setActivePinia(createPinia());
  calls.length = 0;
  fx.defaultRbac = true;
  fx.driversDelayMs = 0;
  fx.listRows = [];
  fx.providersBody = { providers: [LOCAL_ROW] };
  fx.editRow = {
    id: 7, name: 'arsiv', driver: 'local', enabled: true, read_only: false, rbac_enabled: false,
    sync_interval_s: 900, sync_mode: 'lazy', config: { path: '/srv/arsiv' },
  };
});

describe('a new storage starts with per-item access control on (#381)', () => {
  // Break: start rbacEnabled at a literal false and never read
  // drivers.defaultRbacEnabled - the form makes open storages again.
  it('the switch starts from the server\'s default and the create sends it', async () => {
    const w = await mountPage(StorageNew, '/storages/new');
    expect(rbacSwitch(w).attributes('aria-checked')).toBe('true');
    expect(w.find('[data-testid="storage-new-rbac-off"]').exists(), 'no warning while it is on').toBe(false);

    await w.find('input[required]').setValue('nas');
    await w.find('form').trigger('submit');
    await flushPromises();
    const post = calls.find((c) => c.method === 'post' && c.url === '/admin/storages');
    expect(post?.body?.rbac_enabled).toBe(true);
  });

  // Break: drop rbac_enabled from the create body - an explicit off is
  // lost and the server makes the storage with access control on.
  it('turned off, it says what that means and sends false', async () => {
    const w = await mountPage(StorageNew, '/storages/new', 'tr');
    await rbacSwitch(w).trigger('click');
    expect(rbacSwitch(w).attributes('aria-checked')).toBe('false');
    expect(w.find('[data-testid="storage-new-rbac-off"]').text()).toBe(tr.storages.fields.rbacOffWarning);

    await w.find('input[required]').setValue('ortak');
    await w.find('form').trigger('submit');
    await flushPromises();
    const post = calls.find((c) => c.method === 'post' && c.url === '/admin/storages');
    expect(post?.body?.rbac_enabled).toBe(false);
  });

  // 0.63.0's gate (318-rbac-default, Firefox): the page's StorageDriverFields
  // child starts the driver list in its own onMounted, which runs before the
  // page's. The store answered the page's `await fetch()` at once while that
  // load was under way, the page read its defaults from an empty list, and
  // the panel made the storage open, polling, against the server's defaults.
  // Break: return early from the store's fetch while a load is under way
  // instead of handing back the load in flight - the switch starts off.
  it('waits for the driver list a child started: the switch starts on, and a local storage starts live', async () => {
    fx.driversDelayMs = 30;
    const w = await mountPage(StorageNew, '/storages/new');
    await new Promise((r) => setTimeout(r, 60));
    await flushPromises();
    expect(calls.filter((c) => c.url === '/admin/storage-drivers'), 'one load, shared').toHaveLength(1);
    expect(rbacSwitch(w).attributes('aria-checked')).toBe('true');

    await w.find('input[required]').setValue('nas');
    await w.find('form').trigger('submit');
    await flushPromises();
    const post = calls.find((c) => c.method === 'post' && c.url === '/admin/storages');
    expect(post?.body?.rbac_enabled).toBe(true);
    expect(post?.body?.sync_mode, "the driver's default_sync_mode, not polling").toBe('lazy');
  });

  it('a server that does not say (before 0.63) made new storages open: the switch says so', async () => {
    fx.defaultRbac = undefined;
    const w = await mountPage(StorageNew, '/storages/new');
    expect(rbacSwitch(w).attributes('aria-checked')).toBe('false');
  });
});

describe('the notice itself', () => {
  it('draws nothing when nothing is open', async () => {
    const i18n = createI18n({ legacy: false, locale: 'en', fallbackLocale: 'en', messages: { en, tr } });
    const w = mount(OpenFirstSignInNotice, {
      props: { storages: [{ id: 5, name: 'Closed', providers: [] }] },
      global: { plugins: [i18n] },
    });
    expect(notice(w).exists()).toBe(false);
  });

  // Break: drop the hash from the storage link - the click lands at the top
  // of the storage page, away from where access control is turned on.
  it('names the providers once and links each storage to its Access section', async () => {
    const i18n = createI18n({ legacy: false, locale: 'en', fallbackLocale: 'en', messages: { en, tr } });
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/storages/:id', name: 'storages.edit', component: { template: '<div />' } },
        { path: '/auth-providers/:name', name: 'auth-providers.edit', component: { template: '<div />' } },
      ],
    });
    const w = mount(OpenFirstSignInNotice, {
      props: {
        storages: [
          { id: 3, name: 'Team', providers: [OIDC, CORP] },
          { id: 4, name: 'Archive', providers: [OIDC] },
          { id: 5, name: 'Closed', providers: [] },
        ],
      },
      global: { plugins: [i18n, router] },
    });
    await flushPromises();
    const box = notice(w);
    expect(box.exists()).toBe(true);
    expect(box.attributes('role')).toBe('alert');
    expect(box.text()).toContain(en.storages.openFirstSignIn.title);
    expect(box.text()).toContain('2 storages are open to every account that signs in for the first time through OIDC, Corp SSO');
    expect(w.find('[data-testid="open-first-sign-in-link-3"]').attributes('href')).toBe('/storages/3#storage-access');
    expect(w.find('[data-testid="open-first-sign-in-link-3"]').text()).toBe('Access of Team');
    expect(w.find('[data-testid="open-first-sign-in-link-4"]').attributes('href')).toBe('/storages/4#storage-access');
    expect(w.find('[data-testid="open-first-sign-in-link-5"]').exists(), 'a storage no provider opens is not listed').toBe(false);
    expect(w.find('[data-testid="open-first-sign-in-provider-corp-sso"]').attributes('href')).toBe('/auth-providers/corp-sso');
    expect(w.findAll('[data-testid^="open-first-sign-in-provider-"]')).toHaveLength(2);
  });
});

describe('where the notice is drawn (#381)', () => {
  // Break: leave OpenFirstSignInNotice out of Storages.vue.
  it('the storage list, for the rows the server marks', async () => {
    fx.listRows = [
      { id: 7, name: 'arsiv', driver: 'local', enabled: true, read_only: false, rbac_enabled: false, open_first_sign_in: [OIDC], config: {} },
      { id: 8, name: 'kapali', driver: 'local', enabled: true, read_only: false, rbac_enabled: true, config: {} },
    ];
    const w = await mountPage(Storages, '/storages', 'tr');
    expect(notice(w).exists()).toBe(true);
    expect(notice(w).text()).toContain(tr.storages.openFirstSignIn.title);
    expect(w.find('[data-testid="open-first-sign-in-link-7"]').exists()).toBe(true);
    expect(w.find('[data-testid="open-first-sign-in-link-8"]').exists()).toBe(false);
  });

  it('the storage list draws nothing when no row is marked', async () => {
    fx.listRows = [{ id: 7, name: 'arsiv', driver: 'local', enabled: true, read_only: false, rbac_enabled: false, config: {} }];
    const w = await mountPage(Storages, '/storages');
    expect(notice(w).exists()).toBe(false);
  });

  // Break: leave OpenFirstSignInNotice out of StorageEdit.vue.
  it('the storage page, about this storage, linking to its own Access section', async () => {
    fx.editRow = { ...fx.editRow, open_first_sign_in: [CORP] };
    const w = await mountPage(StorageEdit, '/storages/7');
    expect(notice(w).exists()).toBe(true);
    expect(notice(w).text()).toContain('This storage is open to every account that signs in for the first time through Corp SSO');
    const link = w.find('[data-testid="open-first-sign-in-link-7"]');
    expect(link.text()).toBe(en.storages.openFirstSignIn.actionHere);
    expect(link.attributes('href')).toBe('/storages/7#storage-access');
    expect(w.find('#storage-access').exists(), 'the section the link lands on is on the page').toBe(true);
  });

  // The warning reads the SAVED switch: once access control is on, a stale
  // `open_first_sign_in` draws nothing.
  it('the storage page draws nothing once access control is on', async () => {
    fx.editRow = { ...fx.editRow, rbac_enabled: true, open_first_sign_in: [CORP] };
    const w = await mountPage(StorageEdit, '/storages/7');
    expect(notice(w).exists()).toBe(false);
  });

  // Break: leave OpenFirstSignInNotice out of AuthProviders.vue, or drop
  // `open_storages` from AuthProvidersApi.overview.
  it('the Identity providers page, from open_storages', async () => {
    fx.providersBody = { providers: [LOCAL_ROW], open_storages: [{ id: 7, name: 'arsiv', providers: [OIDC] }] };
    const w = await mountPage(AuthProviders, '/auth-providers', 'tr');
    expect(notice(w).exists()).toBe(true);
    expect(w.find('[data-testid="open-first-sign-in-link-7"]').attributes('href')).toBe('/storages/7#storage-access');
    expect(w.find('[data-testid="open-first-sign-in-link-7"]').text()).toBe('arsiv erişimi');
  });

  it('the Identity providers page draws nothing when nothing is open', async () => {
    fx.providersBody = { providers: [LOCAL_ROW], open_storages: [] };
    const w = await mountPage(AuthProviders, '/auth-providers');
    expect(notice(w).exists()).toBe(false);
  });
});
