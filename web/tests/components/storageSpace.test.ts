// Admin → Storage space (GitHub #212): what fills a quota, the open uploads,
// and ending one of them.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';
import { DataTable, type ContextAction } from '@brftech/filex-core';

import StorageSpace from '@/views/StorageSpace.vue';
import Modal from '@/components/ui/Modal.vue';
import Select from '@/components/ui/Select.vue';
import { api } from '@/api/client';
import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

const tenancy = vi.hoisted(() => ({ operator: false }));

vi.mock('@/api/client', () => ({
  extractError: (e: { said?: string }, f: string) => e?.said ?? f,
  api: { get: vi.fn(), delete: vi.fn() },
}));
vi.mock('@/composables/useOperatorTenants', async () => {
  const { computed } = await import('vue');
  return {
    useOperatorTenants: () => ({
      operator: computed(() => tenancy.operator),
      load: async () => {},
      options: computed(() => [{ value: 3, label: 'Acme' }]),
    }),
  };
});

const TENANT = {
  scope: 'tenant', tenant: { id: 3, name: 'Acme' }, quota_bytes: 10_000_000,
  counted_bytes: 2_500_000, used_bytes: 1_500_000, pending_bytes: 1_000_000,
  live_bytes: 1_200_000, trash_bytes: 300_000, unmatched_bytes: 0,
  version_bytes: 7_000_000, version_count: 4, gone_version_bytes: 0, gone_version_count: 0, shared_storage_bytes: 0, measured_at: '2026-12-29T10:00:00Z',
};

const upload = (id: string, over = {}) => ({
  id, storage_id: 1, storage_name: 'team', path: `/videos/${id}.mp4`, owner_id: 2, owner_name: 'Alice',
  total_bytes: 1_000_000, received_bytes: 250_000, reserved_bytes: 1_000_000, state: 'staging', cancellable: true,
  started_at: '2026-12-29T09:00:00Z', last_activity_at: '2026-12-29T09:30:00Z', cleanup_at: '2099-12-30T09:30:00Z', ...over,
});

let parts: Record<string, unknown> = TENANT;
let uploads: Array<ReturnType<typeof upload>> = [];
let total = 0;
const mounted: VueWrapper[] = [];

async function open(locale: 'en' | 'tr' = 'en') {
  const pinia = createPinia();
  setActivePinia(pinia);
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  const w = mount(StorageSpace, { global: { plugins: [pinia, i18n] } });
  mounted.push(w);
  await flushPromises();
  return w;
}

const line = (w: VueWrapper, id: string) => w.get(`[data-testid="space-${id}"]`);
const lastList = () => vi.mocked(api.get).mock.calls.filter(([u]) => u === '/admin/quota/uploads').at(-1)![1]!.params;

beforeEach(() => {
  tenancy.operator = false;
  parts = TENANT;
  uploads = [upload('a'), upload('b', { state: 'committing', cancellable: false, reserved_bytes: 0, cleanup_at: null })];
  total = uploads.length;
  vi.mocked(api.get).mockReset().mockImplementation(async (url: string) => {
    if (url === '/admin/quota/breakdown') return { data: parts };
    if (url === '/admin/quota/uploads') return { data: { uploads, total, idle_ttl_seconds: 86400, sweep_interval_seconds: 3600 } };
    throw new Error(`unexpected GET ${url}`);
  });
  vi.mocked(api.delete).mockReset().mockResolvedValue({ data: { ok: true } });
});
afterEach(() => {
  while (mounted.length) mounted.pop()!.unmount();
});

describe('what fills the quota', () => {
  it('adds up to the total, and the version history stands apart and is said not to count', async () => {
    const w = await open();
    expect(line(w, 'live').get('dd').text()).toBe('1.2 MB');
    expect(line(w, 'trash').get('dd').text()).toBe('300 KB');
    expect(line(w, 'pending').get('dd').text()).toBe('1 MB');
    expect(line(w, 'total').get('dd').text()).toBe('2.5 MB of 10 MB (25%)');
    expect(w.get('[data-testid="space-counted"]').find('[data-testid="space-versions"]').exists()).toBe(false);
    const beside = w.get('[data-testid="space-beside"]');
    expect(beside.text()).toContain('Does not count toward the quota');
    expect(line(w, 'versions').get('dd').text()).toBe('7 MB');
    expect(line(w, 'versions').text()).toContain('4 earlier versions');
    for (const absent of ['unmatched', 'shared', 'unowned']) expect(w.find(`[data-testid="space-${absent}"]`).exists(), absent).toBe(false);
  });

  it('says how much of the version history is of files deleted on the storage', async () => {
    let w = await open();
    expect(line(w, 'versions').text()).not.toContain('protection period');
    parts = { ...TENANT, gone_version_bytes: 2_000_000, gone_version_count: 1 };
    w = await open();
    expect(line(w, 'versions').get('dd').text()).toBe('7 MB');
    expect(line(w, 'versions').text()).toContain('2 MB of it belongs to files deleted on the storage itself');
  });

  it('says a counter that drifted, with its sign, and what corrects it', async () => {
    parts = { ...TENANT, unmatched_bytes: -5000 };
    const w = await open();
    expect(line(w, 'unmatched').get('dd').text()).toBe('-5 KB');
    expect(line(w, 'unmatched').text()).toContain(en.users.quota.recompute);
  });

  it('a failure is the server’s sentence, not a page of zeros', async () => {
    vi.mocked(api.get).mockImplementation(async (url: string) => {
      if (url === '/admin/quota/breakdown') throw { said: 'No room to count.' };
      return { data: { uploads: [], total: 0 } };
    });
    const w = await open();
    expect(w.get('[data-testid="space-error"]').text()).toBe('No room to count.');
    expect(w.find('[data-testid="space-total"]').exists()).toBe(false);
  });
});

describe('whose', () => {
  it('a tenant’s administrator is asked nothing and names no tenant', async () => {
    const w = await open();
    expect(w.find('[data-testid="space-tenant"]').exists()).toBe(false);
    expect(lastList().tenant).toBeUndefined();
  });

  it('the operator picks a tenant for both halves of the page, and goes back to the server', async () => {
    tenancy.operator = true;
    const w = await open();
    const pick = w.findComponent(Select);
    expect(pick.props('options')[0]).toEqual({ value: '', label: 'Whole server' });
    pick.vm.$emit('update:modelValue', 3);
    await flushPromises();
    expect(lastList().tenant).toBe(3);
    expect(api.get).toHaveBeenCalledWith('/admin/quota/breakdown', { params: { tenant: 3 } });
    pick.vm.$emit('update:modelValue', '');
    await flushPromises();
    expect(lastList().tenant).toBeUndefined();
  });
});

describe('the open uploads', () => {
  it('are paged and sorted by the server', async () => {
    total = 120;
    const w = await open();
    const table = w.findComponent(DataTable);
    expect(lastList()).toMatchObject({ limit: 50, offset: 0, sort: 'last_activity', dir: 'asc' });
    table.vm.$emit('page', 3);
    await flushPromises();
    expect(lastList().offset).toBe(100);
    table.vm.$emit('sort', { key: 'received_bytes', dir: 'desc' });
    await flushPromises();
    expect(lastList()).toMatchObject({ offset: 0, sort: 'received_bytes', dir: 'desc' });
  });

  it('name the owner, the place, what arrived and when it is cleaned up', async () => {
    uploads = [upload('a'), upload('old', { cleanup_at: '2020-01-01T00:00:00Z' })];
    const w = await open();
    const text = w.findComponent(DataTable).text();
    for (const said of ['a.mp4', 'team://videos/a.mp4', 'Alice', '250 KB of 1 MB', 'Arriving', 'At the next check', 'idle for 1 day']) {
      expect(text).toContain(said);
    }
  });

  const actions = (w: VueWrapper, i: number) =>
    (w.findComponent(DataTable).props('rowActions') as (r: unknown) => ContextAction[])(uploads[i]);

  it('one being stored cannot be cancelled, and says why', async () => {
    const w = await open();
    expect(actions(w, 0)[0]).toMatchObject({ key: 'cancel', disabled: false });
    expect(actions(w, 1)[0]).toMatchObject({ disabled: true, title: en.storageSpace.cancel.not_stored });
  });

  it('a cancel is confirmed, with the warning that it cannot be resumed', async () => {
    const w = await open();
    w.findComponent(DataTable).vm.$emit('row-action', 'cancel', uploads[0]);
    await flushPromises();
    expect(api.delete).not.toHaveBeenCalled();
    expect(w.findComponent(Modal).props('modelValue')).toBe(true);
    expect(w.get('[data-testid="space-cancel-warning"]').text()).toContain('cannot be resumed');
    vi.mocked(api.get).mockClear();
    await w.get('[data-testid="space-cancel-confirm"]').trigger('click');
    await flushPromises();
    expect(api.delete).toHaveBeenCalledWith('/admin/quota/uploads/a');
    expect(vi.mocked(api.get).mock.calls.map(([u]) => u).sort()).toEqual(['/admin/quota/breakdown', '/admin/quota/uploads']);
    expect(w.findComponent(Modal).props('modelValue')).toBe(false);
  });

  it('says it in Turkish too', async () => {
    const w = await open('tr');
    expect(w.text()).toContain('Kotaya sayılmayanlar');
    w.findComponent(DataTable).vm.$emit('row-action', 'cancel', uploads[0]);
    await flushPromises();
    expect(w.get('[data-testid="space-cancel-warning"]').text()).toContain('kaldığı yerden devam edemez');
  });
});
