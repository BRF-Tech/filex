// Deleted folders the trash cannot empty (issue #383), on the admin's Trash
// page.
//
// ⚠⚠ Measured on a live install (2026-12-02): an older version's scan deleted
// nine folder rows alone and left 194 files under them, live; the next scan
// made new rows for the folders and never moved the files in, so the file
// manager showed nine empty folders. The daily purge refused each one and
// said so as a WARNING with an error, which the error tracker filed every day
// for a month, while no screen showed an administrator anything. The server
// now lists them (`GET /admin/trash/held`) and does both ways out; this page
// shows the list and asks.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { createI18n } from 'vue-i18n';

import Trash from '@/views/Trash.vue';
import HeldFoldersNotice from '@/components/HeldFoldersNotice.vue';
import en from '@/locales/en.json';
import tr from '@/locales/tr.json';
import { useToastStore } from '@/stores/toast';
import { usePendingOpsStore } from '@/stores/pendingOps';

type Body = Record<string, unknown>;

const calls: Array<{ method: string; url: string }> = [];
let held: Body[] = [];
/** What the next write answers, or the refusal it throws. */
let reattachAnswer: Body = { ok: true, folder_id: 6916, moved: 15, skipped: 0, revived: false };
let refusal: unknown = null;
/** The server has no such endpoint (an older version). */
let noEndpoint = false;

vi.mock('@/api/client', async (importOriginal) => ({
  extractError: (await importOriginal<typeof import('@/api/client')>()).extractError,
  api: {
    get: vi.fn(async (url: string) => {
      calls.push({ method: 'GET', url });
      if (url === '/admin/trash/held') {
        if (noEndpoint) throw { response: { status: 404, data: { error: 'not found' } } };
        return { data: { folders: held, total: held.length } };
      }
      if (url === '/admin/storages') return { data: [{ id: 2, name: 's3-test' }] };
      if (url === '/files/manager/trash') return { data: { entries: [], total: 0, limit: 50, offset: 0 } };
      if (url === '/admin/trash/empty') return { data: { running: false } };
      if (url === '/files/ops') return { data: { ops: [] } };
      throw new Error(`unexpected GET ${url}`);
    }),
    post: vi.fn(async (url: string) => {
      calls.push({ method: 'POST', url });
      if (refusal) throw refusal;
      if (/^\/admin\/trash\/held\/\d+\/reattach$/.test(url)) {
        held = [];
        return { data: reattachAnswer };
      }
      if (/^\/admin\/trash\/held\/\d+\/discard$/.test(url)) {
        held = [];
        return { data: { op: { id: 77, kind: 'delete', status: 'pending', total: 1, done: 0, storage_id: 2 }, moved: 15 } };
      }
      throw new Error(`unexpected POST ${url}`);
    }),
    delete: vi.fn(async (url: string) => {
      throw new Error(`unexpected DELETE ${url}`);
    }),
  },
}));

/** The live install's shape: a folder deleted where it stood, a new row at its path. */
function folder(id: number, path: string, liveRows: number, replacedBy?: number): Body {
  return {
    id,
    storage_id: 2,
    storage_name: 's3-test',
    path,
    deleted_at: '2026-09-26T06:44:21Z',
    live_rows: liveRows,
    in_trash: false,
    ...(replacedBy ? { replaced_by: replacedBy } : {}),
  };
}

const mounted: VueWrapper[] = [];

async function mountWith(component: any, locale: 'en' | 'tr' = 'en') {
  const pinia = createPinia();
  setActivePinia(pinia);
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  const w = mount(component, { global: { plugins: [pinia, i18n] }, attachTo: document.body });
  mounted.push(w);
  await flushPromises();
  return w;
}

function toasts() {
  return useToastStore().toasts.map((t) => t.message);
}

afterEach(() => {
  usePendingOpsStore().stop();
  mounted.splice(0).forEach((w) => w.unmount());
  calls.length = 0;
  held = [];
  reattachAnswer = { ok: true, folder_id: 6916, moved: 15, skipped: 0, revived: false };
  refusal = null;
  noEndpoint = false;
  vi.unstubAllGlobals();
});

describe('the Trash page lists the folders the purge keeps', () => {
  it('shows each held folder with its path, how many items are under it, and both ways out', async () => {
    held = [folder(2386, '/dtc/ansible/playbooks', 15, 6916), folder(2483, '/fish/cv', 1, 6920)];
    const w = await mountWith(Trash);

    const notice = w.find('[data-testid="trash-held"]');
    expect(notice.exists()).toBe(true);
    expect(notice.attributes('role')).toBe('alert');
    expect(notice.text()).toContain('Deleted folders the trash cannot empty');
    const row = w.find('[data-testid="trash-held-2386"]');
    expect(row.text()).toContain('s3-test: /dtc/ansible/playbooks');
    expect(row.text()).toContain('15 items under it');
    expect(row.text()).toContain('a folder is at this path again');
    // A count of one reads as one ("1 item", never "1 items").
    expect(w.find('[data-testid="trash-held-2483"]').text()).toContain('1 item under it');
    expect(w.find('[data-testid="trash-held-reattach-2386"]').text()).toBe('Put back');
    expect(w.find('[data-testid="trash-held-discard-2386"]').text()).toBe('Move to trash');
  });

  it('shows nothing when nothing is held, and nothing on a server without the endpoint', async () => {
    let w = await mountWith(Trash);
    expect(w.find('[data-testid="trash-held"]').exists()).toBe(false);
    mounted.splice(0).forEach((m) => m.unmount());

    noEndpoint = true;
    w = await mountWith(Trash);
    expect(w.find('[data-testid="trash-held"]').exists()).toBe(false);
    expect(toasts(), 'an older server is not an error').toEqual([]);
  });

  it('is said in Turkish on a Turkish panel', async () => {
    held = [folder(2386, '/dtc/ansible/playbooks', 15, 6916)];
    const w = await mountWith(HeldFoldersNotice, 'tr');
    expect(w.text()).toContain('Çöp kutusunun boşaltamadığı silinmiş klasörler');
    expect(w.text()).toContain('altında 15 öğe');
    expect(w.find('[data-testid="trash-held-reattach-2386"]').text()).toBe('Geri bağla');
    expect(w.find('[data-testid="trash-held-discard-2386"]').text()).toBe('Çöpe at');
  });
});

describe('the two ways out', () => {
  it('Put back asks first, then reattaches, says how many came back, and the notice goes', async () => {
    held = [folder(2386, '/dtc/ansible/playbooks', 15, 6916)];
    const asked: string[] = [];
    vi.stubGlobal('confirm', (msg: string) => {
      asked.push(msg);
      return true;
    });
    const w = await mountWith(HeldFoldersNotice);

    await w.find('[data-testid="trash-held-reattach-2386"]').trigger('click');
    await flushPromises();

    expect(asked).toEqual([
      'Put the 15 items under /dtc/ansible/playbooks back where they are in the storage? Nothing is deleted.',
    ]);
    expect(calls).toContainEqual({ method: 'POST', url: '/admin/trash/held/2386/reattach' });
    expect(toasts()).toEqual(['15 items put back under /dtc/ansible/playbooks.']);
    expect(w.emitted('changed'), 'the trash list beside it reloads').toHaveLength(1);
    expect(w.find('[data-testid="trash-held"]').exists()).toBe(false);
  });

  it('Put back that brought the folder itself back says so; items that stayed are said too', async () => {
    held = [folder(4101, '/dtc/toplanti/x', 30)];
    reattachAnswer = { ok: true, folder_id: 4101, moved: 0, skipped: 2, revived: true };
    vi.stubGlobal('confirm', () => true);
    const w = await mountWith(HeldFoldersNotice);

    await w.find('[data-testid="trash-held-reattach-4101"]').trigger('click');
    await flushPromises();

    expect(toasts()).toEqual([
      '/dtc/toplanti/x is back, with the items under it.',
      '2 items stayed where they were: something with the same name is there, or their folder is not in the catalog yet.',
    ]);
  });

  it('a cancelled question sends nothing', async () => {
    held = [folder(2386, '/dtc/ansible/playbooks', 15, 6916)];
    vi.stubGlobal('confirm', () => false);
    const w = await mountWith(HeldFoldersNotice);

    await w.find('[data-testid="trash-held-reattach-2386"]').trigger('click');
    await w.find('[data-testid="trash-held-discard-2386"]').trigger('click');
    await flushPromises();

    expect(calls.filter((c) => c.method === 'POST')).toEqual([]);
  });

  it('Move to trash asks first, queues the delete, and the tray follows the job', async () => {
    held = [folder(2386, '/dtc/ansible/playbooks', 15, 6916)];
    const asked: string[] = [];
    vi.stubGlobal('confirm', (msg: string) => {
      asked.push(msg);
      return true;
    });
    const w = await mountWith(HeldFoldersNotice);
    const track = vi.spyOn(usePendingOpsStore(), 'track');

    await w.find('[data-testid="trash-held-discard-2386"]').trigger('click');
    await flushPromises();

    expect(asked).toEqual([
      'Move /dtc/ansible/playbooks and the 15 items under it to the trash? They can be restored from the trash until retention ends.',
    ]);
    expect(calls).toContainEqual({ method: 'POST', url: '/admin/trash/held/2386/discard' });
    expect(track).toHaveBeenCalledWith(77);
    expect(toasts()).toEqual(['/dtc/ansible/playbooks is being moved to the trash.']);
  });

  it('Move to trash says first that what the folder found again holds goes too', async () => {
    // The live install's /fish/test: 5 files under the deleted row, and the
    // new row at its path holds two folders made since.
    held = [{ ...folder(2508, '/fish/test', 5, 6923), replaced_rows: 2 }];
    const asked: string[] = [];
    vi.stubGlobal('confirm', (msg: string) => {
      asked.push(msg);
      return false;
    });
    const w = await mountWith(HeldFoldersNotice);

    await w.find('[data-testid="trash-held-discard-2508"]').trigger('click');
    await flushPromises();

    expect(asked).toEqual([
      'Move /fish/test to the trash with everything in it now: the 5 items under the deleted folder, and what the folder at this path holds (2 more)? They can be restored from the trash until retention ends.',
    ]);
    expect(calls.filter((c) => c.method === 'POST')).toEqual([]);
  });

  it('a refusal is the server\'s sentence, never its code, and the folder stays listed', async () => {
    held = [folder(2386, '/dtc/ansible/playbooks', 15, 6916)];
    const said = 'The storage no longer has a folder at /dtc/ansible/playbooks, or the folder above it is not in the catalog yet. The next scan of the storage tidies this up; nothing was changed.';
    // As axios throws it: extractError reads the sentence only from an axios
    // error (isAxiosError), never from any object with a `response`.
    refusal = { isAxiosError: true, response: { status: 409, data: { error: 'held_folder_not_there', code: 'NOT_THERE', message: said } } };
    vi.stubGlobal('confirm', () => true);
    const w = await mountWith(HeldFoldersNotice);

    await w.find('[data-testid="trash-held-reattach-2386"]').trigger('click');
    await flushPromises();

    expect(toasts()).toEqual([said]);
    expect(w.find('[data-testid="trash-held-2386"]').exists()).toBe(true);
    expect(w.emitted('changed')).toBeUndefined();
  });
});
