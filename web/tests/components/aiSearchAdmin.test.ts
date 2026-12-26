// Admin → Settings → AI search (docs/AI-SEARCH.md): the page says which text
// goes to which address BEFORE anything is turned on, never shows the key, and
// says when a stored key will not survive a change of address.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';

import AiSearch from '@/views/AiSearch.vue';
import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

type Body = Record<string, unknown>;
const calls: { method: string; url: string; body?: Body }[] = [];
let state: Body;
/** The server warns about this address until it is confirmed. */
let plain = '';

function settings(over: Body = {}): Body {
  return {
    search_enabled: false,
    tags_enabled: false,
    provider: '',
    base_url: '',
    allow_private: false,
    embed_model: '',
    tag_model: '',
    max_file_chars: 8000,
    tag_chars: 4000,
    max_files: 20000,
    index_per_minute: 60,
    requests_per_minute: 20,
    timeout_seconds: 30,
    has_key: false,
    needs_key: false,
    secret_key_configured: true,
    address: '',
    search_state: 'off',
    tags_state: 'off',
    can_index: true,
    content_on: true,
    index: { indexed: 0, refused: 0, waiting: 0, full: false, running: false, paused_seconds: 0 },
    providers: [
      { kind: 'ollama', default_base_url: 'http://localhost:11434' },
      { kind: 'openai', default_base_url: 'https://api.openai.com/v1' },
    ],
    bounds: { max_files: [100, 50000] },
    ...over,
  };
}

const ready = (over: Body = {}) =>
  settings({
    search_enabled: true,
    provider: 'openai',
    base_url: 'https://models.example/v1',
    embed_model: 'embed-1',
    has_key: true,
    search_state: 'on',
    ...over,
  });

vi.mock('@/api/client', () => {
  const answer = (method: string) =>
    vi.fn(async (url: string, body?: Body) => {
      calls.push({ method, url, body: method === 'get' ? undefined : body });
      if (plain && body?.base_url === plain && !body.confirm_plain_http) {
        throw { response: { status: 409, data: { error: 'aisearch_plain_http', message: 'not encrypted' } } };
      }
      if (url === '/admin/ai-search/test') return { data: { ok: true, models: ['embed-1', 'chat-1'], message: 'The provider answered.' } };
      if (method === 'patch') state = { ...state, ...body, api_key: undefined };
      return { data: JSON.parse(JSON.stringify(state)) };
    });
  return {
    extractError: (e: unknown, f: string) => (e as { response?: { data?: { message?: string } } }).response?.data?.message ?? f,
    api: { get: answer('get'), post: answer('post'), patch: answer('patch') },
  };
});

const mounted: VueWrapper[] = [];
async function page(locale: 'en' | 'tr' = 'en') {
  const pinia = createPinia();
  setActivePinia(pinia);
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  const w = mount(AiSearch, { global: { plugins: [pinia, i18n], stubs: { RouterLink: true } } });
  mounted.push(w);
  await flushPromises();
  return w;
}

beforeEach(() => {
  calls.length = 0;
  plain = '';
  state = settings();
});
afterEach(() => {
  while (mounted.length) mounted.pop()!.unmount();
});

const address = (w: VueWrapper) => w.get('[data-testid="ai-search-address"]').text();

describe('AI search settings', () => {
  it('names the address as it is typed, before anything is saved or turned on', async () => {
    const w = await page();
    expect(w.get('[data-testid="ai-search-state"]').text()).toBe(en.assistantAdmin.state.off);
    expect(address(w)).toBe(en.aiSearchAdmin.sent.nowhere);
    await w.get('[data-testid="ai-search-provider-openai"]').trigger('click');
    expect(address(w)).toBe('https://api.openai.com/v1');
    await w.get('input[name="ai-search-base-url"]').setValue('http://10.0.0.5:8080/v1/');
    expect(address(w)).toBe('http://10.0.0.5:8080/v1');
    const sent = w.get('[data-testid="ai-search-sent"]').text();
    expect(sent).toContain('8000');
    expect(sent).toContain(en.aiSearchAdmin.sent.never);
    expect(calls.filter((c) => c.method !== 'get')).toEqual([]);
  });

  it('does not show a stored key, and sends one only when it was typed', async () => {
    state = ready();
    const w = await page();
    const key = w.get('input[name="ai-search-key"]');
    expect((key.element as HTMLInputElement).value).toBe('');
    expect(key.attributes('type')).toBe('password');
    await w.get('[data-testid="ai-search-save"]').trigger('click');
    await flushPromises();
    expect(calls.at(-1)?.body).not.toHaveProperty('api_key');

    await key.setValue(' sk-new ');
    await w.get('[data-testid="ai-search-save"]').trigger('click');
    await flushPromises();
    expect(calls.at(-1)?.body).toMatchObject({ api_key: 'sk-new', provider: 'openai', embed_model: 'embed-1', max_files: 20000 });
    expect((key.element as HTMLInputElement).value).toBe('');
  });

  it('says that the key goes when the address does', async () => {
    state = ready();
    const w = await page();
    expect(w.find('[data-testid="ai-search-key-lost"]').exists()).toBe(false);
    await w.get('input[name="ai-search-base-url"]').setValue('https://other.example/v1');
    expect(w.find('[data-testid="ai-search-key-lost"]').exists()).toBe(true);
    await w.get('input[name="ai-search-key"]').setValue('sk-other');
    expect(w.find('[data-testid="ai-search-key-lost"]').exists()).toBe(false);
  });

  it('saves an unencrypted address only once the warning is answered, for that address alone', async () => {
    state = ready();
    plain = 'http://models.example/v1';
    const w = await page();
    await w.get('input[name="ai-search-base-url"]').setValue(plain);
    await w.get('[data-testid="ai-search-save"]').trigger('click');
    await flushPromises();
    expect(w.get('[data-testid="ai-search-plain"]').text()).toContain('not encrypted');
    expect(w.find('[data-testid="ai-search-error"]').exists()).toBe(false);
    expect(state.base_url).toBe('https://models.example/v1');

    // The answer was about that address: another one is asked about again.
    await w.get('input[name="ai-search-confirm-plain"]').setValue(true);
    await w.get('input[name="ai-search-base-url"]').setValue('http://other.example/v1');
    expect(w.find('[data-testid="ai-search-plain"]').exists()).toBe(false);
    await w.get('input[name="ai-search-base-url"]').setValue(plain);
    await w.get('[data-testid="ai-search-save"]').trigger('click');
    await flushPromises();
    await w.get('input[name="ai-search-confirm-plain"]').setValue(true);
    await w.get('[data-testid="ai-search-save"]').trigger('click');
    await flushPromises();
    expect(calls.at(-1)?.body).toMatchObject({ base_url: plain, confirm_plain_http: true });
    expect(w.find('[data-testid="ai-search-plain"]').exists()).toBe(false);
  });

  it('tests the values on the page, and offers the models it found', async () => {
    state = ready();
    const w = await page();
    await w.get('input[name="ai-search-base-url"]').setValue('https://other.example/v1');
    await w.get('[data-testid="ai-search-test"]').trigger('click');
    await flushPromises();
    expect(calls.at(-1)).toMatchObject({ url: '/admin/ai-search/test', body: { base_url: 'https://other.example/v1' } });
    expect(w.get('[data-testid="ai-search-test-result"]').text()).toContain('The provider answered.');
    await w.get('[data-testid="ai-search-models-tag_model"]').findAll('button')[1].trigger('click');
    expect((w.get('input[name="ai-search-tag_model"]').element as HTMLInputElement).value).toBe('chat-1');
  });

  it('says why indexing waits, and has no index to show while it is off', async () => {
    const off = await page();
    expect(off.find('[data-testid="ai-search-index"]').exists()).toBe(false);
    state = ready({
      index: { indexed: 12, refused: 1, waiting: 3, full: true, running: true, paused_seconds: 61, last_error: 'out of credit' },
    });
    const w = await page('tr');
    expect(w.get('[data-testid="ai-search-indexed"]').text()).toContain('12');
    expect(w.get('[data-testid="ai-search-paused"]').text()).toContain('out of credit');
    expect(w.find('[data-testid="ai-search-full"]').exists()).toBe(true);
    await w.get('[data-testid="ai-search-rebuild"]').trigger('click');
    await flushPromises();
    expect(calls.at(-1)).toMatchObject({ method: 'post', url: '/admin/ai-search/rebuild' });
  });

  it('says it when text is not extracted from files at all', async () => {
    state = settings({ content_on: false });
    const w = await page();
    expect(w.find('[data-testid="ai-search-no-content"]').exists()).toBe(true);
  });
});
