// Files in the trash without an entry (task #586), on the admin's Trash page.
//
// A delete that was cut short leaves files under a storage's trash folder that
// no entry stands for: no list shows them and nothing removes them. The page
// asks the server for them when told to, one storage at a time, and offers the
// two ways out. What matters here: nothing is looked for or removed by itself,
// a delete is asked twice, and what the server left stays on the list with the
// server's own reason.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';
import { DestinationPickerModal } from '@brftech/filex-core';

import TrashStrays from '@/components/TrashStrays.vue';
import en from '@/locales/en.json';
import tr from '@/locales/tr.json';
import { useToastStore } from '@/stores/toast';

type Body = Record<string, any>;
const asked: Body[] = [];
const sent: Array<{ url: string; body: Body }> = [];
let looks: Body[] = [];
let answer: (body: Body) => Body = (b) => ({ done: b.keys.length, failed: 0, failures: [] });

vi.mock('@/api/client', () => ({
  extractError: (_e: unknown, f: string) => f,
  api: {
    get: vi.fn(async (url: string, cfg: Body) => {
      if (url !== '/admin/trash/strays') throw new Error(`unexpected GET ${url}`);
      asked.push(cfg.params);
      return { data: looks.shift() };
    }),
    post: vi.fn(async (url: string, body: Body) => {
      sent.push({ url, body });
      return { data: answer(body) };
    }),
  },
}));

const stray = (path: string) => ({
  key: `.filex-trash/1700000000-0a1b2c__${path}`,
  path,
  name: path.split('/').pop()!,
  size: 1000,
  deleted_at: '2026-09-26T06:44:21Z',
});

const mounted: VueWrapper[] = [];
function open(storages = [{ id: 2, name: 'main' }], locale: 'en' | 'tr' = 'en') {
  const pinia = createPinia();
  setActivePinia(pinia);
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  const w = mount(TrashStrays, {
    props: { storages },
    global: { plugins: [pinia, i18n], stubs: { DestinationPickerModal: true } },
    attachTo: document.body,
  });
  mounted.push(w);
  return w;
}
const toasts = () => useToastStore().toasts.map((m) => m.message);
const press = async (w: VueWrapper, id: string) => {
  await w.get(`[data-testid="${id}"]`).trigger('click');
  await flushPromises();
};

afterEach(() => {
  mounted.splice(0).forEach((w) => w.unmount());
  asked.length = 0;
  sent.length = 0;
  looks = [];
  answer = (b) => ({ done: b.keys.length, failed: 0, failures: [] });
});

describe('files in the trash without an entry', () => {
  it('looks only when told to, at the storage chosen', async () => {
    looks = [{ entries: [], recent: 2, links: 1 }];
    const w = open([{ id: 2, name: 'main' }, { id: 3, name: 'other' }]);
    await flushPromises();
    expect(asked).toEqual([]);
    expect(w.get('[data-testid="trash-strays-look"]').attributes('disabled')).toBeDefined();

    const one = open();
    await press(one, 'trash-strays-look');
    expect(asked).toEqual([{ storage_id: 2 }]);
    expect(one.get('[data-testid="trash-strays-none"]').text()).toBe('No files without an entry on this storage.');
    expect(one.get('[data-testid="trash-strays-recent"]').text()).toContain('2 deletes');
    expect(one.get('[data-testid="trash-strays-links"]').text()).toContain('1 item is left out');
  });

  it('goes on where the server stopped, and keeps what it has', async () => {
    looks = [{ entries: [stray('a.txt')], next: 'K1' }, { entries: [stray('b.txt')] }];
    const w = open();
    await press(w, 'trash-strays-look');
    await press(w, 'trash-strays-next');
    expect(asked[1]).toEqual({ storage_id: 2, after: 'K1' });
    expect(w.findAll('[data-stray]').map((r) => r.attributes('data-stray'))).toEqual(['a.txt', 'b.txt']);
    expect(w.find('[data-testid="trash-strays-next"]').exists()).toBe(false);
  });

  it('asks before it deletes, and keeps what the server left with its reason', async () => {
    looks = [{ entries: [stray('Acme/a.txt'), stray('b.txt')] }];
    answer = (b) => ({ done: 1, failed: 1, failures: [{ key: b.keys[1], error: 'internal_error', message: 'The storage said no.' }] });
    const w = open();
    await press(w, 'trash-strays-look');
    await press(w, 'trash-strays-all');
    await press(w, 'trash-strays-delete');
    expect(sent, 'the first press deleted').toEqual([]);
    expect(w.text()).toContain('2 files (2 KB) will be deleted');
    await press(w, 'trash-strays-delete-confirm');
    expect(sent).toEqual([
      { url: '/admin/trash/strays/delete', body: { storage_id: 2, keys: [stray('Acme/a.txt').key, stray('b.txt').key] } },
    ]);
    expect(w.findAll('[data-stray]').map((r) => r.attributes('data-stray'))).toEqual(['b.txt']);
    expect(toasts()).toEqual(['1 file deleted for good.', '1 file was left as it was: The storage said no.']);
  });

  it('puts the chosen files into the folder picked on the same storage', async () => {
    looks = [{ entries: [stray('Acme/a.txt')] }];
    const w = open();
    await press(w, 'trash-strays-look');
    await press(w, 'trash-strays-all');
    await press(w, 'trash-strays-restore');
    const picker = w.getComponent(DestinationPickerModal);
    expect(picker.props('open')).toBe(true);
    expect(picker.props('storages')).toEqual(['main']);
    picker.vm.$emit('pick', 'main://Found');
    await flushPromises();
    expect(sent[0]).toEqual({
      url: '/admin/trash/strays/restore',
      body: { storage_id: 2, keys: [stray('Acme/a.txt').key], dest: 'main://Found' },
    });
    expect(toasts()).toEqual(['1 file put into main://Found.']);
    expect(w.find('[data-testid="trash-strays-none"]').exists()).toBe(true);
  });

  it('sends an encrypted folder’s key file with the first part', async () => {
    const files = Array.from({ length: 60 }, (_, i) => stray(`Acme/f${String(i).padStart(2, '0')}`));
    const key = stray('Acme/.filex-e2e.json');
    looks = [{ entries: [...files, key] }];
    const w = open();
    await press(w, 'trash-strays-look');
    await press(w, 'trash-strays-all');
    await press(w, 'trash-strays-restore');
    w.getComponent(DestinationPickerModal).vm.$emit('pick', 'main://Found');
    await flushPromises();
    expect(sent.map((s) => s.body.keys.length)).toEqual([50, 11]);
    expect(sent[0]!.body.keys[0]).toBe(key.key);
  });

  it('speaks Turkish', async () => {
    const w = open(undefined, 'tr');
    expect(w.text()).toContain('Kaydı olmayanlar');
    expect(w.text()).not.toMatch(/trash\.strays/);
  });
});
