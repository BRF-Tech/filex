// External services → Internal address (GitHub #143).
//
// Behind a reverse proxy that ends TLS the browser opens draw.io and the
// document server at https://… while the filex container reaches them at
// http://…: one URL cannot be both. Each card has the URL (the browser's) and,
// right under it, the internal address (filex's own). Save and Test now send
// it, the browser probe keeps the URL, and the server leg names the address it
// measured - the server's answer (`server_url`), never one the page works out.
//
// Through the REAL view, store and api module; only the HTTP layer and the
// browser probe are faked.
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';
import { createMemoryHistory, createRouter } from 'vue-router';

import External from '@/views/External.vue';
import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

type Call = { url: string; body?: unknown };
const calls = { posts: [] as Call[], patches: [] as Call[], probes: [] as Array<{ id: string; url: string }> };

const rows = () => [
  {
    Name: 'drawio',
    Enabled: true,
    URL: 'https://draw.example.com',
    SecretEnc: '',
    OptionsJSON: '{"internal_url":"http://drawio:8080"}',
    LastCheck: null,
    LastState: 'ok',
    env_managed: false,
    advisories: [],
    callback_url: '',
    internal_url: 'http://drawio:8080',
    server_url: 'http://drawio:8080',
  },
  {
    Name: 'onlyoffice',
    Enabled: true,
    URL: 'https://office.example.com',
    SecretEnc: '***',
    OptionsJSON: '{}',
    LastCheck: null,
    LastState: 'ok',
    env_managed: false,
    advisories: [],
    callback_url: '',
    internal_url: '',
    server_url: 'https://office.example.com',
  },
];

vi.mock('@/api/client', () => ({
  extractError: (_e: unknown, f?: string) => f ?? 'error',
  api: {
    get: vi.fn(async (url: string) => {
      if (url === '/admin/external') {
        return { data: { entries: rows(), public_url: 'https://files.example.com' } };
      }
      throw new Error(`unexpected GET ${url}`);
    }),
    post: vi.fn(async (url: string, body?: unknown) => {
      calls.posts.push({ url, body });
      const b = (body ?? {}) as Record<string, string>;
      return {
        data: {
          ok: true,
          name: 'drawio',
          reachable: true,
          server_reachable: true,
          state: 'ok',
          url: b.url,
          server_url: b.internal_url || b.url,
          internal_url: b.internal_url ?? '',
          advisories: [],
          service_to_filex: { checked: false, ok: false },
          unsaved: true,
        },
      };
    }),
    patch: vi.fn(async (url: string, body?: unknown) => {
      calls.patches.push({ url, body });
      return { data: { ok: true } };
    }),
  },
}));

vi.mock('@brftech/filex-core', async (importOriginal) => {
  const real = await importOriginal<Record<string, unknown>>();
  return {
    ...real,
    probeExternalFromBrowser: vi.fn(async (id: string, url: string) => {
      calls.probes.push({ id, url });
      return { state: 'ok', url };
    }),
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
  const w = mount(External, { global: { plugins: [pinia, router, i18n] } });
  await flushPromises();
  return w;
}

function cardOf(w: Awaited<ReturnType<typeof mountExternal>>, id: string) {
  const card = w.findAll('.card').find((c) => c.find(`[data-testid="external-url-${id}"]`).exists());
  if (!card) throw new Error(`no ${id} card`);
  return card;
}

function button(card: ReturnType<typeof cardOf>, label: string) {
  const b = card.findAll('button').find((x) => x.text().includes(label));
  if (!b) throw new Error(`no "${label}" button`);
  return b;
}

beforeEach(() => {
  calls.posts.length = 0;
  calls.patches.length = 0;
  calls.probes.length = 0;
});

describe('the internal address on Office and previews', () => {
  it('is on both cards, under the URL, with the saved value and the URL as its placeholder', async () => {
    const w = await mountExternal('en');
    for (const id of ['drawio', 'onlyoffice']) {
      const field = w.get(`[data-testid="external-internal-url-${id}"]`);
      expect(field.text()).toContain(en.external.fields.internalUrl);
      expect(field.text()).toContain(en.external.fields.internalUrlHint);
    }
    const dio = w.get('[data-testid="external-internal-url-drawio"] input').element as HTMLInputElement;
    expect(dio.value).toBe('http://drawio:8080');
    const oo = w.get('[data-testid="external-internal-url-onlyoffice"] input').element as HTMLInputElement;
    expect(oo.value).toBe('');
    expect(oo.getAttribute('placeholder')).toBe('https://office.example.com');

    // The URL box comes first on the card, the internal one after it.
    const html = cardOf(w, 'onlyoffice').html();
    expect(html.indexOf('external-url-onlyoffice')).toBeLessThan(html.indexOf('external-internal-url-onlyoffice'));
  });

  it("names the address the server's leg measured - the server's answer", async () => {
    const w = await mountExternal('en');
    expect(w.get('[data-testid="leg-server-url-drawio"]').text()).toBe('http://drawio:8080');
    expect(w.get('[data-testid="leg-server-url-onlyoffice"]').text()).toBe('https://office.example.com');
  });

  it('Save sends it, and the browser is still probed at the URL', async () => {
    const w = await mountExternal('en');
    await w.get('[data-testid="external-internal-url-onlyoffice"] input').setValue('http://onlyoffice/');
    await button(cardOf(w, 'onlyoffice'), en.common.save).trigger('click');
    await flushPromises();
    const sent = calls.patches.find((c) => c.url === '/admin/external/onlyoffice');
    expect(sent).toBeDefined();
    expect((sent?.body as Record<string, unknown>).internal_url).toBe('http://onlyoffice/');
    expect((sent?.body as Record<string, unknown>).url).toBe('https://office.example.com');
    expect(calls.probes.map((p) => p.url)).not.toContain('http://onlyoffice/');
  });

  it("Test now sends the form's internal address and shows where the server went", async () => {
    const w = await mountExternal('en');
    await w.get('[data-testid="external-internal-url-drawio"] input').setValue('http://drawio-new:8080');
    calls.probes.length = 0;
    await button(cardOf(w, 'drawio'), en.common.testNow).trigger('click');
    await flushPromises();
    const sent = calls.posts.find((c) => c.url === '/admin/external/drawio/test');
    expect((sent?.body as Record<string, unknown>).internal_url).toBe('http://drawio-new:8080');
    expect(calls.patches, 'a Test saves nothing').toEqual([]);
    expect(calls.probes.map((p) => p.url), 'the browser opens the URL, never the internal address').toEqual([
      'https://draw.example.com',
    ]);
    expect(w.get('[data-testid="leg-server-url-drawio"]').text()).toBe('http://drawio-new:8080');
  });

  it("does not compare the two legs when they measured two addresses", async () => {
    const core = await import('@brftech/filex-core');
    vi.mocked(core.probeExternalFromBrowser).mockImplementationOnce(async (id: string, url: string) => {
      calls.probes.push({ id, url });
      return { service: id, state: 'unreachable', url, ms: 1, mechanism: 'iframe' };
    });
    const w = await mountExternal('en');
    await flushPromises();
    // draw.io: the server went to http://drawio:8080, the browser to the URL.
    expect(w.find('[data-testid="disagree-drawio"]').exists()).toBe(false);
  });

  it('refuses what is not an address, under the box, and sends nothing', async () => {
    const w = await mountExternal('en');
    await w.get('[data-testid="external-internal-url-drawio"] input').setValue('drawio:8080');
    await flushPromises();
    expect(w.get('[data-testid="external-internal-url-drawio"]').text()).toContain(en.forms.url);
    await button(cardOf(w, 'drawio'), en.common.save).trigger('click');
    await button(cardOf(w, 'drawio'), en.common.testNow).trigger('click');
    await flushPromises();
    expect(calls.patches).toEqual([]);
    expect(calls.posts).toEqual([]);
  });

  it('speaks Turkish on a Turkish panel', async () => {
    const w = await mountExternal('tr');
    const field = w.get('[data-testid="external-internal-url-drawio"]');
    expect(field.text()).toContain('İç adres (filex → servis)');
    expect(field.text()).toContain(tr.external.fields.internalUrlHint);
  });
});
