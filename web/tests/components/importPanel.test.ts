// "Import from Nextcloud" - core's ImportPanel, drawn by the explorer's import
// dialog and by the Import tab of the user settings.
//
// What is pinned here:
//   1. The sign-in is at the person's own server: a link to open there, one
//      question at a time until it is allowed, no password field on the way.
//   2. What is sent to start is what is on screen: folder, destination with
//      the new folder's name, the conflict rule, whether to stay connected.
//   3. A run's figures are the server's, the files that failed can be listed
//      with their reasons, and a source that is gone offers to sign in again.
//   4. Removing and disconnecting take a second click.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';

import ImportPanel from '@brftech/filex-core/src/components/ImportPanel.vue';
import DataTable from '@brftech/filex-core/src/components/DataTable.vue';
import { importsClient, joinDestination, type ImportJob, type ImportsState } from '@brftech/filex-core/src/lib/imports';
import { en } from '@brftech/filex-core/src/locales/en';
import { tr } from '@brftech/filex-core/src/locales/tr';
import { answerAccountPrefs } from '../helpers/accountPrefs';

answerAccountPrefs();

const source = {
  id: 4, provider: 'nextcloud', url: 'https://cloud.example.com', login: 'ayse', account: 'ayse', keep: false, connected: true,
};
function job(extra: Partial<ImportJob> = {}): ImportJob {
  return {
    id: 9, source_id: 4, source_path: 'Belgeler', dest: 'main://Belgeler', conflict: 'skip', op_id: 31, status: 'partial', running: false,
    counts: { found: 5, found_bytes: 500, folders: 1, copied: 3, unchanged: 0, skipped: 0, failed: 2, here_bytes: 300 },
    created_at: '2026-12-24T10:00:00Z', finished_at: '2026-12-24T10:05:00Z', ...extra,
  };
}

type Answers = Record<string, unknown | ((body: unknown) => unknown)>;
function setup(answers: Answers, locale: 'en' | 'tr' = 'en') {
  const call = vi.fn(async (method: string, path: string, body?: unknown) => {
    const key = `${method} ${path}`;
    if (!(key in answers)) throw new Error(`unexpected ${key}`);
    const a = answers[key];
    return typeof a === 'function' ? (a as (b: unknown) => unknown)(body) : a;
  });
  const w = mount(ImportPanel, {
    props: { client: importsClient(call as never), locale, errorText: (e: unknown, f: string) => (e as Error).message || f },
    attachTo: document.body,
  });
  return { w, call };
}
const state = (extra: Partial<ImportsState> = {}): ImportsState => ({ enabled: true, can_store: true, sources: [], imports: [], ...extra });
const id = (name: string) => `[data-testid="${name}"]`;

beforeEach(() => void vi.useFakeTimers());
afterEach(() => void vi.useRealTimers());

describe('ImportPanel', () => {
  it.each([
    ['en', en],
    ['tr', tr],
  ] as const)('sends people from other services to the guides (%s)', async (locale, words) => {
    const { w } = setup({ 'GET /imports': state() }, locale);
    await flushPromises();
    const link = w.get(id('import-guides'));
    expect(link.text()).toBe(words['imports.elsewhereLink']);
    expect(link.attributes()).toMatchObject({ href: 'https://docs.filex.sh/MIGRATE', target: '_blank', rel: 'noopener noreferrer' });
    expect(w.text()).toContain(words['imports.elsewhere']);
    w.unmount();
  });

  it('signs in at the other server, asks once at a time, and starts with what is on screen', async () => {
    let asked = 0;
    const started = { import: job({ running: true, status: 'pending' }), op: { id: 31, op_type: 'import', status: 'pending' } };
    const { w, call } = setup({
      'GET /imports': state(),
      'POST /imports/connect': { sign_in: 'k1', url: 'https://cloud.example.com', login_url: 'https://cloud.example.com/login/v2/flow/abc' },
      'POST /imports/connect/k1': () => (++asked < 2 ? { pending: true } : { pending: false, source }),
      'GET /imports/sources/4/folders?in=': { in: '', folders: [{ name: 'Belgeler', path: 'Belgeler' }], files: 2, bytes: 20 },
      'GET /imports/sources/4/folders?in=Belgeler': { in: 'Belgeler', folders: [], files: 1, bytes: 10 },
      'GET /manager?action=index&path=': { storages: ['main', 'team'], files: [] },
      'POST /imports': started,
    });
    await flushPromises();
    await w.get(id('import-new')).trigger('click');
    await w.get(id('import-address')).setValue('cloud.example.com');
    await w.get('form').trigger('submit');
    await flushPromises();

    const link = w.get(id('import-open-login'));
    expect(link.attributes('href')).toBe('https://cloud.example.com/login/v2/flow/abc');
    expect(link.attributes('rel')).toContain('noopener');
    expect(w.find('input[type="password"]').exists()).toBe(false);

    await vi.advanceTimersByTimeAsync(2999);
    expect(asked, 'not before the pause is over').toBe(0);
    await vi.advanceTimersByTimeAsync(1);
    expect(asked).toBe(1);
    await vi.advanceTimersByTimeAsync(3000);
    await flushPromises();
    expect(asked).toBe(2);

    await w.get(`${id('import-folders')} button`).trigger('click');
    await flushPromises();
    await w.get(id('import-choose-folder')).trigger('click');
    await flushPromises();
    expect((w.get(id('import-into')).element as HTMLInputElement).value).toBe('Belgeler');
    expect(w.get(id('import-target')).text()).toContain('main/Belgeler');
    expect(w.find('select').exists()).toBe(false);
    await w.get(id('import-conflict-keep_both')).trigger('click');
    await w.get('form').trigger('submit');
    await flushPromises();

    expect(call).toHaveBeenCalledWith('POST', '/imports', {
      source_id: 4, source_folder: 'Belgeler', dest: 'main://Belgeler', conflict: 'keep_both', keep: false,
    });
    expect(w.emitted('started')?.[0]).toEqual([started.op]);
    expect(w.attributes('data-step')).toBe('home');
  });

  it('goes on asking when a question gets no answer, and goes back once the sign-in has run out', async () => {
    const answers: Array<() => unknown> = [
      () => { throw new Error('No connection.'); },
      () => { throw Object.assign(new Error('The server is restarting.'), { status: 502 }); },
      () => { throw Object.assign(new Error('cloud.example.com did not answer.'), { status: 422, code: 'import_source_unreachable' }); },
      () => ({ pending: true }),
    ];
    let asked = 0;
    const { w } = setup({
      'GET /imports': state(),
      'POST /imports/connect': { sign_in: 'k1', url: 'https://cloud.example.com', login_url: 'https://cloud.example.com/x' },
      'POST /imports/connect/k1': () => (answers[asked++] ?? answers[0])(),
    });
    await flushPromises();
    await w.get(id('import-new')).trigger('click');
    await w.get(id('import-address')).setValue('cloud.example.com');
    await w.get('form').trigger('submit');
    await flushPromises();
    for (const said of ['No connection.', 'The server is restarting.', 'cloud.example.com did not answer.']) {
      await vi.advanceTimersByTimeAsync(3000);
      await flushPromises();
      expect(w.attributes('data-step')).toBe('allow');
      expect(w.get(id('import-error')).text()).toBe(said);
    }
    await vi.advanceTimersByTimeAsync(3000);
    await flushPromises();
    expect(asked).toBe(4);
    expect(w.find(id('import-error')).exists()).toBe(false);

    await vi.advanceTimersByTimeAsync(21 * 60_000);
    await flushPromises();
    expect(w.attributes('data-step')).toBe('address');
    const last = asked;
    await vi.advanceTimersByTimeAsync(60_000);
    expect(asked).toBe(last);
  });

  it('says why a sign-in failed and goes back to the address', async () => {
    const { w } = setup({
      'GET /imports': state(),
      'POST /imports/connect': { sign_in: 'k1', url: 'https://cloud.example.com', login_url: 'https://cloud.example.com/x' },
      'POST /imports/connect/k1': () => {
        throw Object.assign(new Error('The sign-in was not finished in time.'), { status: 410, code: 'import_sign_in_expired' });
      },
    });
    await flushPromises();
    await w.get(id('import-new')).trigger('click');
    await w.get(id('import-address')).setValue('cloud.example.com');
    await w.get('form').trigger('submit');
    await flushPromises();
    await vi.advanceTimersByTimeAsync(3000);
    await flushPromises();
    expect(w.attributes('data-step')).toBe('address');
    expect(w.get(id('import-error')).text()).toBe('The sign-in was not finished in time.');
  });

  it('says the result in the figures of the server, lists what failed, and removes on the second click', async () => {
    const { w, call } = setup({
      'GET /imports': state({ sources: [source], imports: [job()] }),
      'GET /imports/9/problems?state=failed&after=0': {
        problems: [{ path: 'a.txt', is_folder: false, reason: 'quota', message: 'There is no room left' }], next: 0,
      },
      'DELETE /imports/9': undefined,
    });
    await flushPromises();
    expect(w.text()).toContain('3 files here');
    expect(w.text()).toContain('2 could not be copied');

    const table = w.findAllComponents(DataTable)[0];
    const act = async (key: string) => {
      table.vm.$emit('row-action', key, job(), { key });
      await flushPromises();
    };
    const removed = () => call.mock.calls.some(([m, p]) => m === 'DELETE' && p === '/imports/9');
    await act('remove');
    expect(removed()).toBe(false);
    await act('remove');
    expect(removed()).toBe(true);
    await act('failed');
    expect(w.text()).toContain('There is no room left');
  });

  it('offers to sign in again when the sign-in is gone, and nothing when imports are off', async () => {
    const gone = setup({ 'GET /imports': state({ sources: [{ ...source, connected: false }], imports: [job()] }) });
    await flushPromises();
    const actions = gone.w.findAllComponents(DataTable)[0].props('rowActions') as (j: ImportJob) => { key: string }[];
    expect(actions(job()).map((a) => a.key)).toContain('signin');
    expect(actions(job()).map((a) => a.key)).not.toContain('again');

    const off = setup({ 'GET /imports': state({ enabled: false }) });
    await flushPromises();
    expect(off.w.get(id('import-new')).attributes('disabled')).toBeDefined();
    expect(off.w.get(id('import-blocked')).text()).toBe(en['imports.disabled']);
  });

  it('has every word in both languages', () => {
    const keys = Object.keys(en).filter((k) => k.startsWith('imports.'));
    expect(keys.length).toBeGreaterThan(60);
    for (const k of keys) expect((tr as Record<string, string>)[k], k).toBeTruthy();
  });

  it('puts the new folder into the destination', () => {
    expect(joinDestination('main://', 'A')).toBe('main://A');
    expect(joinDestination('main://x', ' A ')).toBe('main://x/A');
    expect(joinDestination('main://x', '')).toBe('main://x');
  });
});
