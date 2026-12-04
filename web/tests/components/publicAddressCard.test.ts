// Admin → Settings → General → Public address (task #408,
// components/settings/PublicAddressCard, GET/PUT /api/admin/public-address).
//
// Until 0.64 the address was FILEX_PUBLIC_URL or nothing, and a store install
// left at its default (the CasaOS package ships http://localhost:5212) had no
// way to set it after the fact: every share link came out as localhost. The card sets it, offers the address the
// administrator opened the page at with one click - never saving it by
// itself - and shows a deployment's address read-only with its source.
//
// ⚠ Red before #408: the card does not exist.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';

import en from '@/locales/en.json';
import tr from '@/locales/tr.json';
import type { PublicAddress } from '@/api/publicAddress';

const UNSET: PublicAddress = {
  url: 'http://localhost:5212',
  set: false,
  source: '',
  pinned: false,
  stored: '',
  guess: 'http://localhost:5212',
  base_path: '',
  suggestion: 'https://nas.example.com:8443',
  env_var: 'FILEX_PUBLIC_URL',
  config_key: 'public_url',
};

const get = vi.fn<[], Promise<PublicAddress>>();
const save = vi.fn<[string], Promise<PublicAddress>>();
const capsFetch = vi.fn(async () => {});

vi.mock('@/api/publicAddress', () => ({
  PublicAddressApi: {
    get: () => get(),
    save: (url: string) => save(url),
  },
}));
vi.mock('@/stores/capabilities', () => ({
  useCapabilitiesStore: () => ({ fetch: capsFetch }),
}));

import PublicAddressCard from '@/components/settings/PublicAddressCard.vue';

const live: VueWrapper[] = [];

function mountCard(locale = 'en') {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  const w = mount(PublicAddressCard, { global: { plugins: [i18n] }, attachTo: document.body });
  live.push(w);
  return w;
}

const input = (w: VueWrapper) => w.find('[data-testid="public-address-input"] input');

describe('the public address card', () => {
  beforeEach(() => {
    setActivePinia(createPinia());
    vi.clearAllMocks();
    get.mockResolvedValue(UNSET);
    save.mockImplementation(async (url) => ({
      ...UNSET,
      url: url || UNSET.guess,
      set: !!url,
      source: url ? 'panel' : '',
      stored: url,
      suggestion: url ? (url === UNSET.suggestion ? '' : UNSET.suggestion) : UNSET.suggestion,
    }));
  });
  afterEach(() => {
    while (live.length) live.pop()!.unmount();
  });

  it('offers the address the page was opened at, and saves it only on the click', async () => {
    const w = mountCard('tr');
    await flushPromises();
    expect(w.find('[data-testid="public-address-state"]').text()).toBe('Ayarlı değil');
    expect(w.find('[data-testid="public-address-unset"]').text()).toContain('http://localhost:5212');
    expect(w.find('[data-testid="public-address-suggestion"]').text()).toContain('https://nas.example.com:8443');
    expect(save).not.toHaveBeenCalled();

    await w.find('[data-testid="public-address-use-suggestion"]').trigger('click');
    await flushPromises();
    expect(save).toHaveBeenCalledWith('https://nas.example.com:8443');
    expect(capsFetch).toHaveBeenCalled();
    expect(w.find('[data-testid="public-address-state"]').text()).toBe('Ayarlı');
    expect((input(w).element as HTMLInputElement).value).toBe('https://nas.example.com:8443');
    expect(w.find('[data-testid="public-address-suggestion"]').exists()).toBe(false);
  });

  it("puts the server's refusal under the field, in the reader's language", async () => {
    save.mockRejectedValueOnce({
      response: { status: 400, data: { field: 'url', code: 'query', message: '? işaretinden sonrasını çıkarın: adres yalnızca filex\'in açıldığı yerdir.' } },
    });
    const w = mountCard('tr');
    await flushPromises();
    await input(w).setValue('https://files.example.com/?x=1');
    await w.find('form').trigger('submit');
    await flushPromises();
    expect(save).toHaveBeenCalledWith('https://files.example.com/?x=1');
    expect(w.text()).toContain('? işaretinden sonrasını çıkarın');
    expect(capsFetch).not.toHaveBeenCalled();
  });

  it('clears a saved address', async () => {
    get.mockResolvedValue({ ...UNSET, url: 'https://files.example.com', set: true, source: 'panel', stored: 'https://files.example.com' });
    const w = mountCard();
    await flushPromises();
    await w.find('[data-testid="public-address-clear"]').trigger('click');
    await flushPromises();
    expect(save).toHaveBeenCalledWith('');
    expect(w.find('[data-testid="public-address-state"]').text()).toBe('Not set');
  });

  it("shows a deployment's address read-only and names what pins it", async () => {
    get.mockResolvedValue({
      ...UNSET,
      url: 'https://files.example.com',
      set: true,
      source: 'env',
      pinned: true,
      suggestion: '',
    });
    const w = mountCard('tr');
    await flushPromises();
    const box = input(w).element as HTMLInputElement;
    expect(box.value).toBe('https://files.example.com');
    expect(box.readOnly).toBe(true);
    expect(w.find('[data-testid="public-address-pinned"]').text()).toBe(
      'FILEX_PUBLIC_URL ortam değişkeni ile ayarlı ve orada değiştirilir. Bu sayfadan değiştirilemez.',
    );
    expect(w.find('[data-testid="public-address-save"]').exists()).toBe(false);
    expect(w.find('[data-testid="public-address-suggestion"]').exists()).toBe(false);
  });
});
