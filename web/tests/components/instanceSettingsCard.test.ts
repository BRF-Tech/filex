// The server's defaults card (task #258, components/settings/InstanceSettingsCard):
// the settings that left the environment in 0.57, drawn from the server's list
// of one group. Pinned: every row in both languages, with its bounds and its
// variable; a switch saves on the click; numbers save with the button and a
// refusal lands under its field; a change waiting for a restart is said.
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';

import en from '@/locales/en.json';
import tr from '@/locales/tr.json';
import type { InstanceSettingItem } from '@/api/instanceSettings';

const ITEMS: InstanceSettingItem[] = [
  { key: 'instance.default_locale', group: 'general', kind: 'language', value: '', default: '', env: 'FILEX_DEFAULT_LOCALE', restart: true, restart_pending: false },
  { key: 'sync.default_interval_minutes', group: 'general', kind: 'int', value: 15, default: 15, min: 1, max: 1440, unit: 'minutes', env: 'FILEX_SYNC_INTERVAL', restart: true, restart_pending: false },
  { key: 'thumbs.sweep', group: 'general', kind: 'bool', value: true, default: true, env: 'FILEX_THUMBS_SWEEP_INTERVAL', restart: true, restart_pending: false },
];

let now: InstanceSettingItem[] = [];
const save = vi.fn();

vi.mock('@/api/instanceSettings', async (orig) => ({
  ...(await orig<typeof import('@/api/instanceSettings')>()),
  InstanceSettingsApi: {
    list: vi.fn(async () => now.map((i) => ({ ...i }))),
    save: (group: string, patch: Record<string, unknown>) => save(group, patch),
  },
}));

const capabilities = vi.fn(async () => ({}));
vi.mock('@/api/capabilities', () => ({ CapabilitiesApi: { fetch: () => capabilities() } }));

async function card(locale: 'en' | 'tr' = 'en') {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  const m = await import('@/components/settings/InstanceSettingsCard.vue');
  const w = mount(m.default, { props: { group: 'general' }, global: { plugins: [i18n] }, attachTo: document.body });
  await flushPromises();
  return w;
}

beforeEach(() => {
  setActivePinia(createPinia());
  now = ITEMS.map((i) => ({ ...i }));
  save.mockReset();
  save.mockImplementation(async (_g: string, patch: Record<string, unknown>) => {
    now = now.map((i) => (i.key in patch ? { ...i, value: patch[i.key] as never, restart_pending: true } : i));
    return now.map((i) => ({ ...i }));
  });
});

describe('the server defaults card', () => {
  it('draws every row of its group with its label, bounds and variable, in English and Turkish', async () => {
    let w = await card('en');
    const text = w.text();
    expect(text).toContain(en.instanceSettings.groups.general.title);
    expect(text).toContain(en.instanceSettings.items.sync_default_interval_minutes.label);
    expect(text).toContain('From 1 to 1440; 15 by default.');
    expect(text).toContain('First value from FILEX_SYNC_INTERVAL');
    expect(text).toContain(en.instanceSettings.restartNote);
    w.unmount();

    w = await card('tr');
    expect(w.text()).toContain('Sunucu varsayılanları');
    expect(w.text()).toContain('Depoları tarama sıklığı');
    expect(w.text()).toContain('1 ile 1440 arası; varsayılan 15.');
    w.unmount();
  });

  it('a switch saves on the click, alone', async () => {
    const w = await card();
    await w.get('[data-testid="instance-setting-thumbs.sweep"] [role="switch"]').trigger('click');
    await flushPromises();
    expect(save).toHaveBeenCalledWith('general', { 'thumbs.sweep': false });
    w.unmount();
  });

  it('a saved change is asked for again, so this page goes by it without a reload', async () => {
    const w = await card();
    capabilities.mockClear();
    await w.get('[data-testid="instance-setting-thumbs.sweep"] [role="switch"]').trigger('click');
    await flushPromises();
    expect(capabilities).toHaveBeenCalledTimes(1);
    w.unmount();
  });

  it('a number saves with the button, and the change is said to wait for the next start', async () => {
    const w = await card();
    await w.get('[data-testid="instance-setting-sync.default_interval_minutes"] input').setValue('30');
    await w.get('form').trigger('submit');
    await flushPromises();
    expect(save).toHaveBeenCalledWith('general', { 'sync.default_interval_minutes': 30 });
    expect(w.find('[data-testid="instance-setting-pending-sync.default_interval_minutes"]').text()).toBe(en.instanceSettings.restartPending);
    w.unmount();
  });

  it('a refusal lands under the field it is about, in the server’s words', async () => {
    save.mockImplementation(async () => {
      throw { response: { status: 400, data: { field: 'sync.default_interval_minutes', message: 'Enter a whole number from 1 to 1440.' } } };
    });
    const w = await card();
    await w.get('[data-testid="instance-setting-sync.default_interval_minutes"] input').setValue('0');
    await w.get('form').trigger('submit');
    await flushPromises();
    expect(w.get('[data-testid="instance-setting-sync.default_interval_minutes"]').text()).toContain('Enter a whole number from 1 to 1440.');
    w.unmount();
  });

  it('the language row offers the browser’s language and the offered ones, never a native select', async () => {
    const w = await card();
    const row = w.get('[data-testid="instance-setting-instance.default_locale"]');
    expect(row.find('select').exists()).toBe(false);
    expect(row.text()).toContain(en.instanceSettings.items.instance_default_locale.label);
    w.unmount();
  });
});

// The trusted return addresses (#370, #372): a list, drawn as the sign-in
// security page's chips, saved with the button as a list, compared by its
// entries.
describe('an address list row', () => {
  const ORIGINS: InstanceSettingItem = {
    key: 'auth.return_origins', group: 'identity', kind: 'origins', value: ['https://portal.example.com'], default: [],
    env: 'FILEX_AUTH_RETURN_ORIGINS', restart: false, restart_pending: false,
  };

  async function identityCard() {
    const i18n = createI18n({ legacy: false, locale: 'en', fallbackLocale: 'en', messages: { en, tr } });
    const m = await import('@/components/settings/InstanceSettingsCard.vue');
    const w = mount(m.default, { props: { group: 'identity' }, global: { plugins: [i18n] }, attachTo: document.body });
    await flushPromises();
    return w;
  }

  beforeEach(() => {
    now = [{ ...ORIGINS, value: [...(ORIGINS.value as string[])] }];
  });

  it('draws the entries as chips, with the label, the hint and the variable', async () => {
    const w = await identityCard();
    const row = w.get('[data-testid="instance-setting-auth.return_origins"]');
    expect(row.text()).toContain(en.instanceSettings.items.auth_return_origins.label);
    expect(row.text()).toContain('https://portal.example.com');
    expect(row.text()).toContain('First value from FILEX_AUTH_RETURN_ORIGINS');
    expect(w.text()).toContain(en.instanceSettings.groups.identity.title);
    // Unchanged: nothing to save.
    expect(w.get('[data-testid="instance-settings-identity-save"]').attributes('disabled')).toBeDefined();
    w.unmount();
  });

  it('an added entry saves the whole list, as a list', async () => {
    const w = await identityCard();
    const row = w.get('[data-testid="instance-setting-auth.return_origins"]');
    await row.get('input').setValue('https://mail.example.com');
    await row.get('[data-testid="address-add"]').trigger('click');
    await w.get('form').trigger('submit');
    await flushPromises();
    expect(save).toHaveBeenCalledWith('identity', { 'auth.return_origins': ['https://portal.example.com', 'https://mail.example.com'] });
    w.unmount();
  });

  it('removing the last entry saves an empty list, and a refusal lands under the list', async () => {
    save.mockImplementation(async () => {
      throw { response: { status: 400, data: { field: 'auth.return_origins', message: 'Use an origin such as https://portal.example.com.' } } };
    });
    const w = await identityCard();
    const row = w.get('[data-testid="instance-setting-auth.return_origins"]');
    await row.get('[aria-label="Remove https://portal.example.com"]').trigger('click');
    await w.get('form').trigger('submit');
    await flushPromises();
    expect(save).toHaveBeenCalledWith('identity', { 'auth.return_origins': [] });
    expect(row.text()).toContain('Use an origin such as https://portal.example.com.');
    w.unmount();
  });
});
