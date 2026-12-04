// #403 — a delete into the trash takes the item's grants with it, to its
// trash key (`.filex-trash/<time>-<random>__<name>`). The server lists such a
// grant at the path the item came from, with `in_trash` and the trash entry;
// Folder access (views/AdminGrants.vue) and a group's folders
// (views/GroupEdit.vue) mark it "In the trash" and link the entry
// (components/GrantPlace.vue), and the admin's Trash page opens that entry
// alone (views/Trash.vue, `?entry=`). Such a grant can only be revoked.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';
import { createMemoryHistory, createRouter } from 'vue-router';

import en from '@/locales/en.json';
import tr from '@/locales/tr.json';
import { closeRowMenus, openRowMenu, pickMenuItem } from '../helpers/rowMenu';

const { grantsApi, trashCalls } = vi.hoisted(() => ({
  grantsApi: {
    list: vi.fn(async () => [
      {
        id: 1, storage_id: 1, storage_name: 'alpha', path: 'alpha://Team', path_prefix: 'Team', is_dir: true,
        kind: 'user', user_id: 5, user_email: 'alice@example.com', user_name: 'Alice', level: 'editor', created_at: '',
      },
      {
        id: 2, storage_id: 1, storage_name: 'alpha', path: 'alpha://Team/Acme', path_prefix: 'Team/Acme', is_dir: true,
        kind: 'user', user_id: 6, user_email: 'bob@example.com', user_name: 'Bob', level: 'owner', created_at: '',
        in_trash: true, trash_entry_id: 77,
      },
      {
        id: 3, storage_id: 1, storage_name: 'alpha', path: 'alpha://Old/a.txt', path_prefix: 'Old/a.txt', is_dir: false,
        kind: 'group', group_id: 4, group_name: 'Finance', level: 'viewer', created_at: '', in_trash: true,
      },
    ]),
    remove: vi.fn(async () => {}),
  },
  trashCalls: [] as Array<Record<string, unknown>>,
}));
vi.mock('@/api/grants', () => ({ AdminGrantsApi: grantsApi }));
vi.mock('@/api/client', async (orig) => ({
  ...(await orig<typeof import('@/api/client')>()),
  extractError: (_e: unknown, f: string) => f,
  api: {
    get: vi.fn(async (url: string, cfg?: { params?: Record<string, unknown> }) => {
      if (url === '/admin/storages') return { data: [{ id: 1, name: 'alpha' }] };
      if (url === '/files/manager/trash') {
        trashCalls.push({ ...(cfg?.params ?? {}) });
        const one = cfg?.params?.id === 77;
        const entries = one
          ? [{ id: 77, storage_id: 1, storage_name: 'alpha', path: '/Team/Acme', name: 'Acme', size: 1, deleted_at: '2026-12-04T10:00:00Z', ttl_days: 29 }]
          : [];
        return { data: { entries, total: entries.length, limit: 50, offset: 0 } };
      }
      if (url === '/admin/trash/held') return { data: { folders: [], total: 0 } };
      if (url === '/admin/trash/empty') return { data: { running: false } };
      throw new Error(`unexpected GET ${url}`);
    }),
    post: vi.fn(),
    delete: vi.fn(),
  },
}));

import AdminGrants from '@/views/AdminGrants.vue';
import Trash from '@/views/Trash.vue';
import GrantPlace from '@/components/GrantPlace.vue';

const mounted: VueWrapper[] = [];

function plugins(locale: 'en' | 'tr') {
  const pinia = createPinia();
  setActivePinia(pinia);
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  const stub = { template: '<div />' };
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: stub },
      { path: '/grants', name: 'grants', component: stub },
      { path: '/trash', name: 'trash', component: stub },
    ],
  });
  return { pinia, i18n, router };
}

afterEach(() => {
  closeRowMenus();
  while (mounted.length) mounted.pop()!.unmount();
  trashCalls.length = 0;
  vi.restoreAllMocks();
});

describe('Folder access — a grant on something in the trash', () => {
  async function page(locale: 'en' | 'tr') {
    const { pinia, i18n, router } = plugins(locale);
    await router.push('/grants');
    const w = mount(AdminGrants, { global: { plugins: [pinia, i18n, router] }, attachTo: document.body });
    mounted.push(w);
    await flushPromises();
    return w;
  }

  it('is listed where the item came from, marked, with a link to the trash entry (TR)', async () => {
    const w = await page('tr');
    expect(w.text()).not.toContain('.filex-trash');
    const marks = w.findAll('[data-testid="grant-in-trash"]');
    expect(marks.map((b) => b.text())).toEqual(['Çöp kutusunda', 'Çöp kutusunda']);
    const links = w.findAll('[data-testid="grant-trash-link"]');
    expect(links, 'only the one with an entry to open').toHaveLength(1);
    expect(links[0].text()).toBe('Çöp kutusunda aç');
    expect(links[0].attributes('href')).toBe('/trash?entry=77&storage_id=1');
    const cells = w.findAll('.tbl-mono').map((c) => c.text());
    expect(cells).toEqual(expect.arrayContaining(['Team/…', 'Team/Acme/…', 'Old/a.txt']));
  });

  it('is found by "in the trash", and its one verb asks to revoke it as in the trash (EN)', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false);
    const w = await page('en');
    await w.get('input[type="search"]').setValue('in the trash');
    await flushPromises();
    expect(w.findAll('[data-testid="grant-in-trash"]')).toHaveLength(2);
    expect(w.text()).not.toContain('Alice');

    await openRowMenu(w, 'grant-actions-u2');
    await pickMenuItem('grant-actions-u2-revoke');
    const asked = String(confirm.mock.calls[0][0]);
    expect(asked).toContain('alpha://Team/Acme');
    expect(asked).toContain('in the trash');
    expect(grantsApi.remove).not.toHaveBeenCalled();
  });
});

describe('a group\'s folders', () => {
  it('names the storage and marks the grant the same way', () => {
    const { pinia, i18n, router } = plugins('en');
    const w = mount(GrantPlace, {
      props: { grant: { storage_id: 1, storage_name: 'alpha', path_prefix: 'Team/Acme', in_trash: true, trash_entry_id: 77 }, storage: true },
      global: { plugins: [pinia, i18n, router] },
    });
    mounted.push(w);
    expect(w.get('.tbl-mono').text()).toBe('alpha://Team/Acme');
    expect(w.get('[data-testid="grant-in-trash"]').text()).toBe('In the trash');
    expect(w.get('[data-testid="grant-in-trash"]').attributes('title')).toBe(en.grants.inTrashHint);
  });
});

describe('Trash — the entry a grant links to', () => {
  it('opens that entry alone, and "Show all" goes back to the whole trash', async () => {
    const { pinia, i18n, router } = plugins('tr');
    await router.push('/trash?entry=77&storage_id=1');
    const w = mount(Trash, { global: { plugins: [pinia, i18n, router] } });
    mounted.push(w);
    await flushPromises();
    expect(trashCalls[0]).toMatchObject({ id: 77, storage_id: 1 });
    expect(w.get('[data-testid="trash-one-entry"]').text()).toContain(tr.trash.one_entry);
    expect(w.text()).toContain('Acme');

    await w.get('[data-testid="trash-show-all"]').trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.query).toEqual({ storage_id: '1' });
    expect(trashCalls.at(-1)).toMatchObject({ storage_id: 1 });
    expect(trashCalls.at(-1)?.id).toBeUndefined();
    expect(w.find('[data-testid="trash-one-entry"]').exists()).toBe(false);
  });
});
