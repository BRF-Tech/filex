// The admin top bar's storage chip (QuotaWidget) — the same line as the
// explorer panel's, by the same rule (`lib/storageLine`, tested in
// tests/lib/storageLine.test.ts).
//
// It printed the person's upload counter for everybody: "● 523.5 MB" in the
// top bar of a dashboard whose own card, a hand's width below, said the drive
// holds 245.3 GB (production, 2026-09-25). Without a quota that counter
// answers nothing anybody asked; with one, it is exactly what matters.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';

const me = vi.fn();
const storages = vi.fn();
vi.mock('@/api/quota', () => ({
  quotaApi: {
    me: (...a: unknown[]) => me(...a),
    storages: (...a: unknown[]) => storages(...a),
  },
}));

import QuotaWidget from '@/components/QuotaWidget.vue';
import { useQuotaStore } from '@/stores/quota';
import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

const live: VueWrapper[] = [];

/** ⚠ Unmounted after every test: the widget polls on a 60 s interval. */
async function chip(locale = 'tr') {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  const w = mount(QuotaWidget, { global: { plugins: [i18n] } });
  live.push(w);
  await flushPromises();
  return w;
}

const figure = (w: VueWrapper) => w.find('[data-testid="quota-widget-figure"]').text();
const tooltip = (w: VueWrapper) => w.find('button').attributes('title');

const UPLOADER = { used_bytes: 523_457_650, quota_bytes: 0, percent_used: 0, unlimited: true };
const DRIVE = { name: 'Globex-Cloud-Storage', used_bytes: 245_276_276_422, file_count: 153_943 };

describe('QuotaWidget', () => {
  beforeEach(() => {
    setActivePinia(createPinia());
    me.mockReset();
    storages.mockReset();
  });
  afterEach(() => {
    while (live.length) live.pop()!.unmount();
  });

  it('without a quota, shows how full the drives are — not the upload counter', async () => {
    me.mockResolvedValue(UPLOADER);
    storages.mockResolvedValue([DRIVE]);
    const w = await chip();
    expect(figure(w)).toBe('245,3 GB');
    expect(tooltip(w)).toBe('245,3 GB kullanıldı · sınırsız');
    const w2 = await chip('en');
    expect(figure(w2)).toBe('245.3 GB');
    expect(tooltip(w2)).toBe('245.3 GB used · unlimited');
  });

  it('says a lower bound as one', async () => {
    me.mockResolvedValue(UPLOADER);
    storages.mockResolvedValue([{ ...DRIVE, coverage: { complete: false, reason: 'lazy_filling' } }]);
    const w = await chip();
    expect(figure(w)).toBe('≥ 245,3 GB');
    expect(tooltip(w)).toBe('en az 245,3 GB kullanıldı · sınırsız');
  });

  it('with a quota, shows the person against it and asks nothing about the drives', async () => {
    me.mockResolvedValue({ used_bytes: 2_500_000_000, quota_bytes: 10_000_000_000, percent_used: 25, unlimited: false });
    const w = await chip();
    expect(figure(w)).toBe('2,5 GB / 10 GB');
    expect(storages).not.toHaveBeenCalled();
  });

  it('takes "no ceiling" from the rule, not from the flag beside it', async () => {
    // quota_bytes 0 IS no ceiling, whatever `unlimited` says: the chip must not
    // draw the drives' size as "245.3 GB / 0 B" with a bar.
    me.mockResolvedValue({ ...UPLOADER, unlimited: false });
    storages.mockResolvedValue([DRIVE]);
    const w = await chip();
    expect(figure(w)).toBe('245,3 GB');
    expect(tooltip(w)).toBe('245,3 GB kullanıldı · sınırsız');
  });

  it('keeps the last figure when a later poll cannot read the drives', async () => {
    me.mockResolvedValue(UPLOADER);
    storages.mockResolvedValueOnce([DRIVE]).mockRejectedValueOnce(new Error('502'));
    const w = await chip();
    expect(figure(w)).toBe('245,3 GB');
    await useQuotaStore().fetch();
    await flushPromises();
    expect(storages).toHaveBeenCalledTimes(2);
    expect(figure(w)).toBe('245,3 GB');
  });

  it('without a quota and without the drives’ figure, stays out of the bar', async () => {
    me.mockResolvedValue(UPLOADER);
    storages.mockRejectedValue(new Error('404'));
    const w = await chip();
    expect(w.find('button').exists()).toBe(false);
  });
});

// The panel's tenant line is drawn only when the server names a tenant: an
// installation with one tenant (or none) has no "tenant quota" to show, and
// the line must not appear with empty figures.
describe('QuotaWidget: the tenant line', () => {
  beforeEach(() => {
    setActivePinia(createPinia());
    me.mockReset();
    storages.mockReset();
  });
  afterEach(() => {
    while (live.length) live.pop()!.unmount();
  });

  async function opened(snapshot: Record<string, unknown>) {
    me.mockResolvedValue(snapshot);
    const i18n = createI18n({ legacy: false, locale: 'en', fallbackLocale: 'en', messages: { en, tr } });
    const w = mount(QuotaWidget, { global: { plugins: [i18n] }, attachTo: document.body });
    live.push(w);
    await flushPromises();
    await w.find('button').trigger('click');
    await flushPromises();
    return w;
  }
  const QUOTA = { used_bytes: 2_500_000_000, quota_bytes: 10_000_000_000, percent_used: 25, unlimited: false };

  it('says nothing about a tenant on a single-tenant installation', async () => {
    const w = await opened(QUOTA);
    // The panel is open: its title is there.
    expect(w.text()).toContain('Storage quota');
    expect(w.text()).not.toContain('Tenant storage quota');
  });

  it('says the tenant’s figures when the server names one', async () => {
    const w = await opened({ ...QUOTA, tenant: { used_bytes: 4_000_000_000, pending_bytes: 1_000_000_000, quota_bytes: 50_000_000_000 } });
    expect(w.text()).toContain('Tenant storage quota');
    expect(w.text()).toMatch(/5 GB\s*\/\s*50 GB/);
  });
});
