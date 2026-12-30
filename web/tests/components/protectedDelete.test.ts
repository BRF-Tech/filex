// The protection period in the admin panel (GitHub #213): what it still holds
// is not deleted for good, and only somebody the SERVER says may go past it is
// asked for a reason, which goes with the second request.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';

import ProtectedDeleteDialog from '@/components/ProtectedDeleteDialog.vue';
import StorageProtocolVersions from '@/components/StorageProtocolVersions.vue';
import Select from '@/components/ui/Select.vue';
import TrashStrays from '@/components/TrashStrays.vue';
import FileVersions from '@/views/FileVersions.vue';
import Protection from '@/views/Protection.vue';
import Trash from '@/views/Trash.vue';
import { protocolVersionsOf, withProtocolVersions } from '@/lib/storageProtocolVersions';
import en from '@/locales/en.json';
import tr from '@/locales/tr.json';
import { useToastStore } from '@/stores/toast';

type Body = Record<string, any>;
const HELD = 'The protection period keeps this until 2027-01-28.';
const refusal = (can: boolean) =>
  Object.assign(new Error('409'), {
    response: { status: 409, data: { error: 'protected', code: 'PROTECTED', message: HELD, can_override: can } },
  });

let mayOverride = true;
const deletes: Array<{ url: string; params?: Body }> = [];
const posts: Array<{ url: string; body: Body }> = [];
const previews: Body[] = [];
const patches: Body[] = [];
let protection: Body = {};
const ENTRY = {
  id: 7, storage_id: 2, storage_name: 'main', path: '/a.txt', name: 'a.txt', size: 10,
  deleted_at: '2026-12-28T10:00:00Z', ttl_days: 29,
};
const STRAY = { key: '.filex-trash/1-a__x.txt', path: 'x.txt', name: 'x.txt', size: 3, deleted_at: '2026-12-28T10:00:00Z' };

vi.mock('@/api/client', () => ({
  extractError: (e: Body, f: string) => e?.response?.data?.message ?? f,
  api: {
    get: vi.fn(async (url: string, cfg?: Body) => {
      if (url === '/admin/storages') return { data: [{ id: 2, name: 'main' }] };
      if (url === '/files/manager/trash') return { data: { entries: [ENTRY], total: 1, limit: 50, offset: 0 } };
      if (url === '/admin/trash/held') return { data: { folders: [], total: 0 } };
      if (url === '/admin/trash/empty') return { data: { running: false } };
      if (url === '/admin/trash/strays') return { data: { entries: [STRAY] } };
      if (url === '/admin/protection') return { data: protection };
      if (url === '/admin/trash/empty/preview') {
        previews.push({ ...cfg?.params });
        const all = cfg?.params?.include_protected === 1;
        return { data: { count: all ? 3 : 0, bytes: 0, protected: all ? 0 : 3, can_override: mayOverride, summary: all ? 'ALL' : 'NOTHING' } };
      }
      return { data: { items: [], versions: [], restore_saves_current: true } };
    }),
    post: vi.fn(async (url: string, body: Body) => {
      posts.push({ url, body });
      if (url === '/admin/trash/strays/delete' && !body.override_reason) {
        return { data: { done: 0, failed: 1, failures: [{ key: body.keys[0], error: 'protected', message: HELD }], can_override: mayOverride } };
      }
      return { data: { ok: true, running: false, done: 1, failed: 0, failures: [], summary: 'DONE' } };
    }),
    patch: vi.fn(async (_url: string, body: Body) => {
      patches.push(body);
      protection = { ...protection, ...body };
      return { data: protection };
    }),
    delete: vi.fn(async (url: string, cfg?: Body) => {
      deletes.push({ url, params: cfg?.params });
      if (!cfg?.params?.override_reason) throw refusal(mayOverride);
      return { data: { ok: true } };
    }),
  },
}));
vi.mock('vue-router', async (orig) => ({
  ...(await orig<typeof import('vue-router')>()),
  useRoute: () => ({ params: { nodeId: '6' }, query: {}, hash: '' }),
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
}));

if (typeof HTMLDialogElement !== 'undefined' && !HTMLDialogElement.prototype.showModal) {
  HTMLDialogElement.prototype.showModal = function () { this.setAttribute('open', ''); };
  HTMLDialogElement.prototype.close = function () { this.removeAttribute('open'); };
}

const mounted: VueWrapper[] = [];
async function open(component: unknown, props: Body = {}, locale: 'en' | 'tr' = 'en') {
  const pinia = createPinia();
  setActivePinia(pinia);
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  const w = mount(component as never, { props, global: { plugins: [pinia, i18n], stubs: { RouterLink: true, DestinationPickerModal: true } }, attachTo: document.body });
  mounted.push(w);
  await flushPromises();
  return w;
}
const toasts = () => useToastStore().toasts.map((m) => m.message);

/** The page has one for its entries and one for files without an entry. */
const dialogs = (w: VueWrapper) => w.findAllComponents(ProtectedDeleteDialog).filter((d) => d.props('modelValue'));

/** Type the reason into the open dialog and press its button. */
async function answerDialog(w: VueWrapper, reason: string) {
  const [d] = dialogs(w);
  expect(d, 'nobody was asked for a reason').toBeTruthy();
  expect(d.get('[data-testid="protected-delete-message"]').text()).toBe(HELD);
  const go = d.get('[data-testid="protected-delete-confirm"]');
  expect(go.attributes('disabled'), 'it goes without a reason').toBeDefined();
  await d.get('textarea').setValue('   ');
  expect(go.attributes('disabled'), 'blanks are no reason').toBeDefined();
  await d.get('textarea').setValue(reason);
  await go.trigger('click');
  await flushPromises();
}

afterEach(() => {
  mounted.splice(0).forEach((w) => w.unmount());
  mayOverride = true;
  deletes.length = posts.length = previews.length = patches.length = 0;
  protection = {};
  vi.unstubAllGlobals();
});

describe('one trash entry', () => {
  const purge = async (w: VueWrapper) => {
    vi.stubGlobal('confirm', () => true);
    w.findComponent({ name: 'DataTable' }).vm.$emit('row-action', 'purge', ENTRY);
    await flushPromises();
  };
  it('asks the operator for a reason and sends it', async () => {
    const w = await open(Trash);
    await purge(w);
    await answerDialog(w, ' disk is full ');
    expect(deletes.map((d) => d.params?.override_reason)).toEqual([undefined, 'disk is full']);
    expect(dialogs(w)).toHaveLength(0);
  });
  it('says the server’s sentence to anybody else', async () => {
    mayOverride = false;
    const w = await open(Trash);
    await purge(w);
    expect(dialogs(w)).toHaveLength(0);
    expect(toasts()).toContain(HELD);
    expect(deletes).toHaveLength(1);
  });
});

describe('the whole trash', () => {
  it('offers what the period holds, counts it, and needs a reason', async () => {
    const w = await open(Trash);
    await w.get('[data-testid="trash-empty-open"]').trigger('click');
    await flushPromises();
    const go = () => w.get('[data-testid="trash-empty-confirm"]');
    expect(go().attributes('disabled'), 'there is nothing it may delete').toBeDefined();
    await w.get('[data-testid="trash-empty-protected"] button[role="switch"]').trigger('click');
    await flushPromises();
    expect(previews.at(-1)?.include_protected).toBe(1);
    expect(w.text()).toContain('ALL');
    expect(go().attributes('disabled'), 'it goes without a reason').toBeDefined();
    await w.get('[data-testid="trash-empty-protected"] textarea').setValue('disk is full');
    expect(go().attributes('disabled')).toBeUndefined();
    await go().trigger('click');
    await flushPromises();
    expect(posts[0]).toMatchObject({ url: '/admin/trash/empty', body: { override_reason: 'disk is full' } });
  });
  it('does not offer it to somebody who may not', async () => {
    mayOverride = false;
    const w = await open(Trash);
    await w.get('[data-testid="trash-empty-open"]').trigger('click');
    await flushPromises();
    expect(w.find('[data-testid="trash-empty-protected"]').exists()).toBe(false);
  });
});

it('files without an entry: asks, then sends the same files with the reason', async () => {
  const w = await open(TrashStrays, { storages: [{ id: 2, name: 'main' }] });
  for (const id of ['look', 'all', 'delete', 'delete-confirm']) {
    await w.get(`[data-testid="trash-strays-${id}"]`).trigger('click');
    await flushPromises();
  }
  await answerDialog(w, 'left over');
  expect(posts.map((p) => p.body)).toEqual([
    { storage_id: 2, keys: [STRAY.key] },
    { storage_id: 2, keys: [STRAY.key], override_reason: 'left over' },
  ]);
  expect(w.find('[data-stray]').exists()).toBe(false);
});

it('a version: asks, then deletes with the reason', async () => {
  const w = await open(FileVersions);
  w.findComponent({ name: 'DataTable' }).vm.$emit('row-action', 'purge', { id: 3, node_id: 6, version_n: 2, size: 1, created_at: '2026-12-28T10:00:00Z' });
  await flushPromises();
  const go = w.findAll('dialog[open] button').filter((b) => b.text() === en.versions.purge);
  expect(go).toHaveLength(1);
  await go[0]!.trigger('click');
  await flushPromises();
  await answerDialog(w, 'a leaked key');
  expect(deletes).toEqual([
    { url: '/admin/versions/3', params: undefined },
    { url: '/admin/versions/3', params: { override_reason: 'a leaked key' } },
  ]);
});

describe('the settings', () => {
  const settings = {
    trash_retention_days: 30, versions_keep_n: 0, share_max_ttl_days: 7, recovery_days: 30, recovery_days_choices: [30, 14, 0],
  };
  it('offers 30 days, 14 days and off, says it takes disk space, and saves', async () => {
    protection = { ...settings };
    const w = await open(Protection);
    const card = w.get('[data-testid="protection-recovery"]');
    expect(card.text()).toContain(en.protection.recovery.disk);
    const select = w.getComponent(Select);
    expect((select.props('options') as Array<{ value: number; label: string }>).map((o) => [o.value, o.label])).toEqual([
      [30, '30 days'], [14, '14 days'], [0, 'Off'],
    ]);
    select.vm.$emit('update:modelValue', 14);
    await card.trigger('submit');
    await flushPromises();
    expect(patches).toEqual([{ recovery_days: 14 }]);
  });
  it('is not there on a server from before it', async () => {
    protection = { ...settings, recovery_days: undefined, recovery_days_choices: undefined };
    const w = await open(Protection);
    expect(w.find('[data-testid="protection-recovery"]').exists()).toBe(false);
  });
  it('every setting that keeps versions says they take disk space, in both languages', () => {
    for (const [m, words] of [[en, /disk space/], [tr, /disk alanı/]] as const) {
      const onOverwrite = JSON.stringify(m).match(/"versions_on_overwrite":\{[^}]*\}/)![0];
      for (const text of [m.protection.recovery.disk, m.protection.versions.desc, m.storages.protocolVersions.disk, onOverwrite]) {
        expect(text).toMatch(words);
      }
    }
  });
});

describe('versions over SFTP, FTPS and NFS, a storage’s switch', () => {
  it('is off unless the config says true, and leaves no key behind when off', () => {
    expect([undefined, null, {}, { protocol_versions: 'true' }, { protocol_versions: true }].map(protocolVersionsOf)).toEqual([
      false, false, false, false, true,
    ]);
    expect(withProtocolVersions({ root: '/a' }, true)).toEqual({ root: '/a', protocol_versions: true });
    expect(withProtocolVersions({ root: '/a', protocol_versions: true }, false)).toEqual({ root: '/a' });
  });
  it('says what it costs beside it', async () => {
    const w = await open(StorageProtocolVersions, { modelValue: false }, 'tr');
    expect(w.text()).toContain('ek disk alanı kullanır');
    await w.get('button[role="switch"]').trigger('click');
    expect(w.emitted('update:modelValue')).toEqual([[true]]);
  });
});
