// An app in one tenant (components/TenantApps.vue and
// components/plugins/AppPluginTenants.vue, docs/MULTI-TENANCY.md → Apps in a
// tenant). What is pinned:
//   · a setting has a value of its own or the platform's, and saving sends
//     `null` for the second and never a locked one;
//   · a secret of the platform's is said to be there, never shown or copied
//     into the tenant's box;
//   · an app the operator blocked cannot be switched on by the tenant;
//   · no apps, or a single-tenant installation: nothing is drawn;
//   · the tenants are THE table, and a switch locks one setting and keeps the
//     other locks.
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';

import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

const api = vi.hoisted(() => ({
  list: vi.fn(),
  get: vi.fn(),
  putSettings: vi.fn(),
  setEnabled: vi.fn(),
  setupView: vi.fn(),
  tenants: vi.fn(),
  allow: vi.fn(),
  lock: vi.fn(),
}));
vi.mock('@/api/tenantApps', async (orig) => ({ ...(await orig<object>()), TenantAppsApi: api }));

if (typeof HTMLDialogElement !== 'undefined' && !HTMLDialogElement.prototype.showModal) {
  HTMLDialogElement.prototype.showModal = function () {
    this.setAttribute('open', '');
  };
  HTMLDialogElement.prototype.close = function () {
    this.removeAttribute('open');
  };
}

import TenantApps from '@/components/TenantApps.vue';
import AppPluginTenants from '@/components/plugins/AppPluginTenants.vue';
import { DataTable } from '@brftech/filex-core';

const app = (extra: Record<string, unknown> = {}) => ({
  name: 'stamper',
  version: '1.0.0',
  label: { en: 'Stamper', tr: 'Damga' },
  enabled: true,
  blocked: false,
  settings: 4,
  ...extra,
});
const field = (key: string, type: string, extra: Record<string, unknown> = {}, f: Record<string, unknown> = {}) => ({
  field: { key, type, label: { en: key, tr: `${key} (tr)` }, tenant_scoped: true, ...f },
  value: '',
  own: false,
  inherited: '',
  inherited_set: false,
  locked: false,
  ...extra,
});
const detail = () =>
  app({
    fields: [
      field('url', 'string', { inherited: 'https://op.example', inherited_set: true }),
      field('password', 'password', { inherited_set: true }, { secret: true }),
      field('strict', 'bool', { own: true, value: 'true', inherited: 'false', inherited_set: true }),
      field('level', 'string', { locked: true, inherited: 'high', inherited_set: true }),
    ],
  });

function mountIt(c: object, props: Record<string, unknown>, locale: 'en' | 'tr' = 'en') {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  return mount(c, { props, global: { plugins: [i18n] }, attachTo: document.body });
}

beforeEach(() => {
  setActivePinia(createPinia());
  for (const f of Object.values(api)) f.mockReset();
  api.list.mockResolvedValue([app()]);
  api.get.mockResolvedValue(detail());
  api.putSettings.mockResolvedValue(detail());
});

describe('The apps of a tenant', () => {
  it('gives a setting its own value, takes one back and never sends a locked one', async () => {
    const w = mountIt(TenantApps, {}, 'tr');
    await flushPromises();
    expect(w.text()).toContain('Damga');
    await w.get('[data-testid="tenant-app-settings-stamper"]').trigger('click');
    await flushPromises();
    const url = w.get('[data-testid="tenant-app-field-url"]');
    expect(url.text()).toContain('Platformun değeri: https://op.example');
    const pw = w.get('[data-testid="tenant-app-field-password"]');
    expect(pw.text()).toContain(tr.tenantSelf.apps.platformSecret);
    expect(w.get('[data-testid="tenant-app-field-level"]').find('button, input').exists(), 'a locked one is read').toBe(false);

    await pw.get('button[role="switch"]').trigger('click');
    expect((pw.get('input').element as HTMLInputElement).value, 'never the platform’s, never its mask').toBe('');
    await pw.get('input').setValue('ours');
    await url.get('button[role="switch"]').trigger('click');
    expect((url.get('input').element as HTMLInputElement).value).toBe('https://op.example');
    await url.get('input').setValue('https://acme.example');
    await w.get('[data-testid="tenant-app-own-strict"] button[role="switch"]').trigger('click');
    await w.get('[data-testid="tenant-app-form-stamper"]').trigger('submit');
    await flushPromises();
    expect(api.putSettings).toHaveBeenCalledWith(undefined, 'stamper', { url: 'https://acme.example', password: 'ours', strict: null });
    w.unmount();
  });

  it('says a refused value under its field', async () => {
    api.putSettings.mockRejectedValue({ response: { data: { error: 'setting_invalid', field: 'url', message: 'Not an address' } } });
    const w = mountIt(TenantApps, {});
    await flushPromises();
    await w.get('[data-testid="tenant-app-settings-stamper"]').trigger('click');
    await flushPromises();
    await w.get('[data-testid="tenant-app-own-url"] button[role="switch"]').trigger('click');
    await w.get('[data-testid="tenant-app-form-stamper"]').trigger('submit');
    await flushPromises();
    expect(w.get('[data-testid="tenant-app-field-url"]').text()).toContain('Not an address');
    w.unmount();
  });

  it('switches an app off for the tenant it was asked about, and not one the platform blocked', async () => {
    api.setEnabled.mockResolvedValue({ ...detail(), enabled: false });
    const w = mountIt(TenantApps, { tenantId: 2, operator: true });
    await flushPromises();
    expect(api.list).toHaveBeenCalledWith(2);
    await w.get('[data-testid="tenant-app-enabled-stamper"] button[role="switch"]').trigger('click');
    await flushPromises();
    expect(api.setEnabled).toHaveBeenCalledWith(2, 'stamper', false);
    expect(w.get('[data-testid="tenant-app-stamper"]').text()).toContain(en.tenantSelf.apps.off);
    w.unmount();

    api.list.mockResolvedValue([app({ blocked: true })]);
    const b = mountIt(TenantApps, {});
    await flushPromises();
    const sw = b.get('[data-testid="tenant-app-enabled-stamper"] button[role="switch"]');
    expect(sw.attributes('aria-checked')).toBe('false');
    expect(sw.attributes('disabled')).toBeDefined();
    expect(b.text()).toContain(en.tenantSelf.apps.blocked);
    b.unmount();
  });

  it('asks the app’s own questions for the tenant', async () => {
    api.list.mockResolvedValue([app({ setup: { view: 'config' } })]);
    api.setupView.mockResolvedValue({ surface: { nodes: [{ type: 'text', props: { text: { en: 'One question' } } }] }, app_done: false });
    const w = mountIt(TenantApps, { tenantId: 2, operator: true });
    await flushPromises();
    expect(w.get('[data-testid="tenant-app-setup-state-stamper"]').text()).toBe(en.tenantSelf.apps.setupNeeded);
    await w.get('[data-testid="tenant-app-setup-stamper"]').trigger('click');
    await flushPromises();
    expect(api.setupView).toHaveBeenCalledWith(2, 'stamper', undefined);
    expect(document.querySelector('[data-testid="app-setup-surface"]')?.textContent).toContain('One question');
    w.unmount();
  });

  it('draws nothing where there are no apps', async () => {
    api.list.mockResolvedValue([]);
    const w = mountIt(TenantApps, {});
    await flushPromises();
    expect(w.find('[data-testid="tenant-apps"]').exists()).toBe(false);
    w.unmount();
  });
});

describe('An app’s Tenants section', () => {
  const answer = {
    multi_tenant: true,
    setup: false,
    settings: [
      { key: 'url', field: { key: 'url', type: 'string', label: { en: 'Address' } }, locked: false },
      { key: 'password', field: { key: 'password', type: 'password', label: { en: 'Password' } }, locked: true },
    ],
    tenants: [
      { id: 2, name: 'Acme', allowed: true, enabled: true, own: ['url'] },
      { id: 3, name: 'Beta', allowed: true, enabled: false, own: [] },
    ],
  };

  it('is THE table of the tenants, with a switch for each and one per setting', async () => {
    api.tenants.mockResolvedValue(answer);
    api.allow.mockResolvedValue(answer);
    api.lock.mockResolvedValue(answer);
    const w = mountIt(AppPluginTenants, { pluginId: 7 });
    await flushPromises();
    expect(w.findAllComponents(DataTable).map((x) => x.props('tableId'))).toEqual(['admin.apps.detail.tenants']);
    expect(w.text()).toContain(en.appPlugins.detail.tenants.off);
    expect(w.text(), 'a setting by its name').toContain('Address');
    await w.get('[data-testid="app-tenant-allowed-2"] button[role="switch"]').trigger('click');
    await flushPromises();
    expect(api.allow).toHaveBeenCalledWith(7, 2, false);
    await w.get('[data-testid="app-setting-open-url"] button[role="switch"]').trigger('click');
    await flushPromises();
    expect(api.lock).toHaveBeenCalledWith(7, ['password', 'url']);
    w.unmount();
  });

  it('says which locked password a tenant with its own address is not given', async () => {
    const [url, password] = answer.settings;
    api.tenants.mockResolvedValue({ ...answer, settings: [url, { ...password, withheld: true }] });
    api.lock.mockResolvedValue({ ...answer, settings: [{ ...url, locked: true }, password] });
    const w = mountIt(AppPluginTenants, { pluginId: 7 }, 'tr');
    await flushPromises();
    const said = tr.appPlugins.detail.tenants.withheld;
    expect(w.get('[data-testid="app-setting-open-password"]').text()).toContain(said);
    expect(w.get('[data-testid="app-setting-open-url"]').text()).not.toContain(said);
    await w.get('[data-testid="app-setting-open-url"] button[role="switch"]').trigger('click');
    await flushPromises();
    expect(w.text(), 'both locked: nothing is withheld').not.toContain(said);
    w.unmount();
  });

  it('is not there on a single-tenant installation', async () => {
    api.tenants.mockResolvedValue({ multi_tenant: false, settings: [], setup: false, tenants: [] });
    const w = mountIt(AppPluginTenants, { pluginId: 7 });
    await flushPromises();
    expect(w.find('[data-testid="app-tenants"]').exists()).toBe(false);
    w.unmount();
  });
});
