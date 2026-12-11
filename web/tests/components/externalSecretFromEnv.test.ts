// External services → ONLYOFFICE → JWT secret given by the environment.
//
// FILEX_ONLYOFFICE_JWT is read from the environment while filex runs and is
// never stored (backend external/secret.go): the server lists the row with
// `secret_env_managed` and `secret_env_var`. The card shows the secret as
// set and where it comes from, and does not take another one - the box is
// disabled and nothing is sent for it. A secret of the page's keeps the
// ordinary box.
//
// Through the REAL view, store and api module; only the HTTP layer (and the
// browser probe, which loads a script) is faked.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';
import { createMemoryHistory, createRouter } from 'vue-router';

import External from '@/views/External.vue';
import en from '@/locales/en.json';
import tr from '@/locales/tr.json';
import { teardownDom } from '../helpers/teardown';

const calls = { patches: [] as Array<{ url: string; body?: Record<string, unknown> }> };

function onlyOfficeRow(over: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    Name: 'onlyoffice',
    Enabled: true,
    URL: 'https://office.example.com',
    SecretEnc: '***',
    OptionsJSON: '{}',
    LastCheck: null,
    LastState: 'ok',
    env_managed: true,
    advisories: [],
    callback_url: '',
    ...over,
  };
}

let rows: Array<Record<string, unknown>> = [];

vi.mock('@/api/client', () => ({
  extractError: (_e: unknown, f?: string) => f ?? 'error',
  api: {
    get: vi.fn(async (url: string) => {
      if (url === '/admin/external') {
        return { data: { entries: rows, public_url: 'https://files.example.com' } };
      }
      throw new Error(`unexpected GET ${url}`);
    }),
    post: vi.fn(async () => ({
      data: { ok: true, name: 'onlyoffice', reachable: true, server_reachable: true, state: 'ok', advisories: [] },
    })),
    patch: vi.fn(async (url: string, body?: Record<string, unknown>) => {
      calls.patches.push({ url, body });
      return { data: { ok: true } };
    }),
  },
}));

vi.mock('@brftech/filex-core', async (importOriginal) => {
  const real = await importOriginal<Record<string, unknown>>();
  return {
    ...real,
    probeExternalFromBrowser: vi.fn(async (_id: string, url: string) => ({ state: 'ok', url })),
  };
});

async function mountExternal(locale: 'en' | 'tr') {
  const pinia = createPinia();
  setActivePinia(pinia);
  const router = createRouter({
    history: createMemoryHistory('/admin/'),
    routes: [
      { path: '/', component: { template: '<div />' } },
      { path: '/external', name: 'external', component: { template: '<div />' } },
    ],
  });
  await router.push('/');
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  const w = mount(External, { global: { plugins: [pinia, router, i18n] }, attachTo: document.body });
  await flushPromises();
  return w;
}

const secretField = () => document.querySelector<HTMLElement>('[data-testid="external-jwt-secret-onlyoffice"]');

async function saveCard() {
  const card = secretField()!.closest('.card') as HTMLElement;
  const save = Array.from(card.querySelectorAll('button')).find((b) => b.textContent?.includes(en.common.save));
  expect(save, 'the card’s Save button').toBeDefined();
  save!.click();
  await flushPromises();
  return calls.patches.find((c) => c.url === '/admin/external/onlyoffice');
}

beforeEach(() => {
  calls.patches.length = 0;
});

afterEach(teardownDom);

describe('ONLYOFFICE → JWT secret from the environment', () => {
  it('shows where it comes from, takes no other one, and sends none', async () => {
    rows = [onlyOfficeRow({ secret_env_managed: true, secret_env_var: 'FILEX_ONLYOFFICE_JWT' })];
    await mountExternal('en');
    const field = secretField();
    expect(field, 'the ONLYOFFICE card has the secret box').not.toBeNull();
    const input = field!.querySelector('input')!;
    expect(input.disabled, 'not changed here').toBe(true);
    const text = field!.textContent ?? '';
    expect(text).toContain('FILEX_ONLYOFFICE_JWT');
    expect(text).toContain('does not store it');

    const sent = await saveCard();
    expect(sent, 'the card was saved').toBeDefined();
    expect(sent!.body).not.toHaveProperty('secret');
  });

  it('in Turkish', async () => {
    rows = [onlyOfficeRow({ secret_env_managed: true, secret_env_var: 'FILEX_ONLYOFFICE_JWT' })];
    await mountExternal('tr');
    const text = secretField()!.textContent ?? '';
    expect(text).toContain('FILEX_ONLYOFFICE_JWT değişkeninden geliyor');
    expect(text).toContain('saklamaz');
  });

  it('a secret of the page’s keeps the ordinary box', async () => {
    rows = [onlyOfficeRow({ env_managed: false })];
    await mountExternal('en');
    const field = secretField()!;
    expect(field.querySelector('input')!.disabled).toBe(false);
    expect(field.textContent).toContain(en.external.fields.jwtSecretHint);
    expect(field.textContent).not.toContain('FILEX_ONLYOFFICE_JWT');
  });
});
