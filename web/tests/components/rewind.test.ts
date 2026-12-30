// The Rewind page (GitHub #213): what it asks the server for, what it lets a
// person start, and what it must never hide. The server here is a small one
// that keeps a preview's state, so the page is tested against answers that
// follow from what it sent.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import type { Component } from 'vue';
import { createI18n } from 'vue-i18n';
import { createMemoryHistory, createRouter } from 'vue-router';

import Rewind from '@/views/Rewind.vue';
import RewindReview from '@/components/rewind/RewindReview.vue';
import RewindForm from '@/components/rewind/RewindForm.vue';
import RewindTimeline from '@/components/rewind/RewindTimeline.vue';
import en from '@/locales/en.json';
import tr from '@/locales/tr.json';

type Body = Record<string, any>;
const calls: Array<{ verb: string; url: string; body?: Body; params?: Body }> = [];
let rewind: Body;
let items: Body[];
let timeline: Body;
let accounts: Body[];
let refuse: Record<string, string>;

const item = (id: number, status: string, over: Body = {}): Body => ({
  id, node_id: id, path: `Reports/${status}-${id}.docx`, kind: 'file', status, reason: 'x', reason_text: `Why ${status}.`,
  version_at: null, size_now: 2000, size_then: 1000, changed_by: [{ id: 9, name: 'Mallory' }], last_changed_at: '2026-12-24T12:00:00Z',
  moved_from: null, selected: ['restore', 'from_trash', 'created'].includes(status), new_files: status === 'created' ? 'trash' : null,
  result: null, result_text: null, ...over,
});
const count = (pred: (i: Body) => boolean) => items.filter(pred).length;
function view(): Body {
  const kinds = ['restore', 'from_trash', 'created', 'uncertain', 'impossible', 'skipped', 'conflict'];
  return {
    ...rewind,
    counts: Object.fromEntries(kinds.map((s) => [s, count((i) => i.status === s)])),
    selected_count: count((i) => i.selected),
    selected_counts: Object.fromEntries(kinds.map((s) => [s, count((i) => i.status === s && i.selected)])),
    selected_new_files: Object.fromEntries(['trash', 'folder', 'keep'].map((f) => [f, count((i) => i.selected && i.new_files === f)])),
  };
}

function refusal(url: string) {
  const hit = Object.keys(refuse).find((k) => url.endsWith(k));
  if (hit) throw new Error(refuse[hit]);
}
vi.mock('@/api/client', () => ({
  extractError: (e: Error, f: string) => e?.message || f,
  api: {
    get: vi.fn(async (url: string, cfg?: Body) => {
      calls.push({ verb: 'GET', url, params: cfg?.params });
      refusal(url);
      if (url === '/admin/storages') return { data: [{ id: 2, name: 'main', driver: 'local', enabled: true, config: {} }, { id: 3, name: 'other', driver: 'local', enabled: true, config: {} }] };
      if (url === '/admin/rewinds') return { data: { items: rewind.id ? [view()] : [] } };
      if (url.endsWith('/timeline')) return { data: timeline };
      if (url.endsWith('/accounts')) return { data: { items: accounts } };
      if (url.endsWith('/items')) {
        const p = cfg?.params ?? {};
        return { data: { items: items.filter((i) => (!p.status || i.status === p.status) && (p.selected === undefined || i.selected === p.selected)).map((i) => ({ ...i })) } };
      }
      return { data: view() };
    }),
    post: vi.fn(async (url: string, body: Body) => {
      calls.push({ verb: 'POST', url, body });
      refusal(url);
      if (url === '/admin/rewinds') {
        rewind = { ...rewind, id: 7, ...body };
        return { data: { id: 7 } };
      }
      const verb = url.split('/').pop()!;
      rewind.state = { start: 'running', stop: 'stopped', resume: 'running' }[verb];
      rewind.started_at ??= new Date().toISOString();
      return { data: view() };
    }),
    patch: vi.fn(async (url: string, body: Body) => {
      calls.push({ verb: 'PATCH', url, body });
      for (const i of items) {
        if (body.ids ? body.ids.includes(i.id) : !body.filter.status || i.status === body.filter.status) {
          if (body.selected !== undefined) i.selected = body.selected;
          if (body.new_files) i.new_files = body.new_files;
        }
      }
      return { data: { changed: 1 } };
    }),
    delete: vi.fn(async (url: string) => {
      calls.push({ verb: 'DELETE', url });
      return { data: null };
    }),
  },
}));

const mounted: VueWrapper[] = [];
async function open(at = '/rewind', locale: 'en' | 'tr' = 'en', root: Component = Rewind, props: Body = {}) {
  const pinia = createPinia();
  setActivePinia(pinia);
  const Blank = { template: '<i />' };
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/rewind', name: 'rewind', component: Rewind },
      { path: '/users', name: 'users', component: Blank },
      { path: '/users/:id', name: 'users.edit', component: Blank },
    ],
  });
  await router.push(at);
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, tr } });
  const w = mount(root, { props, global: { plugins: [pinia, i18n, router], stubs: { DestinationPickerModal: true } }, attachTo: document.body });
  mounted.push(w);
  await flushPromises();
  return { w, router };
}
const id = (w: VueWrapper, x: string) => w.find(`[data-testid="${x}"]`);
/** The box inside a ui/Input, which puts its test id on its wrapper. */
const box = (w: VueWrapper, x: string) => w.get(`[data-testid="${x}"] input`);
const press = async (w: VueWrapper, x: string) => {
  await id(w, x).trigger('click');
  await flushPromises();
};
const off = (w: VueWrapper, x: string) => id(w, x).attributes('disabled') !== undefined;
const sent = (verb: string) => calls.filter((c) => c.verb === verb);

beforeEach(() => {
  calls.length = 0;
  refuse = {};
  accounts = [{ id: 9, name: 'Mallory', email: 'mallory@acme.example', changes: 1200, last_at: '2026-12-24T12:00:00Z' }];
  timeline = { record_since: '2026-12-01T00:00:00Z', gaps: [], hours: [] };
  items = [item(1, 'restore'), item(2, 'from_trash'), item(3, 'created'), item(4, 'conflict'), item(5, 'uncertain'), item(6, 'impossible'), item(7, 'skipped')];
  rewind = {
    id: 0, storage_id: 2, storage_name: 'main', path: 'Reports', at: '2026-12-24T11:00:00Z', account_ids: [], new_files: 'trash', new_files_folder: null,
    state: 'ready', created_by: { id: 1, name: 'Ada' }, created_at: new Date().toISOString(), started_at: null, finished_at: null, error: null,
    record_since: '2026-12-01T00:00:00Z', bytes_needed: 1000, bytes_free: 5000, progress: { done: 0, failed: 0, skipped: 0, total: 3 }, op_id: null,
  };
});
afterEach(() => {
  mounted.splice(0).forEach((w) => w.unmount());
  vi.useRealTimers();
});

describe('step 1, choosing', () => {
  async function fill(w: VueWrapper) {
    const form = w.findComponent(RewindForm);
    (form.vm as unknown as Body).$.setupState.pickStorage(2);
    await flushPromises();
    await box(w, 'rewind-date').setValue('2026-12-24');
    await box(w, 'rewind-time').setValue('11:00');
    await flushPromises();
  }

  it('says why Preview is off until there is a storage and a moment', async () => {
    const { w } = await open();
    expect(off(w, 'rewind-preview')).toBe(true);
    expect(w.text()).toContain('Choose a storage.');
    await fill(w);
    expect(off(w, 'rewind-preview')).toBe(false);
    expect(id(w, 'rewind-utc').text()).toContain('In UTC:');
  });

  it('asks for everybody’s changes and the trash unless told otherwise', async () => {
    const { w, router } = await open();
    await fill(w);
    await w.get('form').trigger('submit');
    await flushPromises();
    const post = sent('POST')[0]!;
    expect(post.url).toBe('/admin/rewinds');
    expect(post.body).toMatchObject({ storage_id: 2, path: '', account_ids: [], new_files: 'trash' });
    expect(new Date(post.body!.at).toISOString()).toBe(post.body!.at);
    expect(router.currentRoute.value.query.id).toBe('7');
    expect(id(w, 'rewind-review').exists()).toBe(true);
  });

  it('refuses a moment in the future', async () => {
    const { w } = await open();
    await fill(w);
    // happy-dom empties a date past `max`; a browser hands it over.
    box(w, 'rewind-date').element.removeAttribute('max');
    await box(w, 'rewind-date').setValue('2099-01-01');
    expect(id(w, 'rewind-utc').text()).toContain('in the future');
    expect(off(w, 'rewind-preview')).toBe(true);
  });

  it('warns about a moment before the record begins', async () => {
    const { w } = await open();
    await fill(w);
    expect(id(w, 'rewind-before-record').exists()).toBe(false);
    await box(w, 'rewind-date').setValue('2026-11-01');
    expect(id(w, 'rewind-before-record').text()).toContain('Not certain');
  });

  it('wants at least one account when only some are to be undone', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    const { w } = await open();
    await fill(w);
    await id(w, 'radio-some').trigger('change');
    vi.advanceTimersByTime(400);
    await flushPromises();
    expect(w.text()).toContain('Mallory');
    expect(w.text()).toContain('1,200');
    expect(off(w, 'rewind-preview')).toBe(true);
    await w.get('[data-testid="rewind-form"] .fe-list__row .fe-list__col--check').trigger('click');
    expect(off(w, 'rewind-preview')).toBe(false);
    await w.get('form').trigger('submit');
    await flushPromises();
    expect(sent('POST')[0]!.body!.account_ids).toEqual([9]);
  });

  it('wants the folder new files go to', async () => {
    const { w } = await open();
    await fill(w);
    await id(w, 'radio-folder').trigger('change');
    expect(off(w, 'rewind-preview')).toBe(true);
    expect(w.text()).toContain('Choose the folder for the new files.');
  });

  it('shows the server’s own words when it refuses', async () => {
    refuse['/admin/rewinds'] = 'This storage is read-only.';
    const { w } = await open();
    await fill(w);
    await w.get('form').trigger('submit');
    await flushPromises();
    expect(id(w, 'rewind-refused').text()).toBe('This storage is read-only.');
  });
});

describe('the chart', () => {
  async function chart() {
    vi.useFakeTimers({ now: new Date('2026-12-24T15:30:00Z'), toFake: ['Date'] });
    timeline = {
      record_since: '2026-12-22T03:00:00Z',
      gaps: [{ from: '2026-12-23T02:00:00Z', to: '2026-12-23T04:00:00Z' }],
      hours: [
        { at: '2026-12-24T12:00:00Z', modified: 1200, deleted: 30, created: 0, renamed: 0 },
        { at: '2026-12-24T13:00:00Z', modified: 1, deleted: 0, created: 4, renamed: 0 },
      ],
    };
    const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } });
    const w = mount(RewindTimeline, { props: { storageId: 2, path: '', zone: 'UTC', at: null }, global: { plugins: [i18n] }, attachTo: document.body });
    mounted.push(w);
    await flushPromises();
    return w;
  }

  it('names each hour’s changes, and a press chooses the start of the hour', async () => {
    const w = await chart();
    const bar = w.get('[data-at="2026-12-24T12:00:00.000Z"]');
    expect(bar.attributes('aria-label')).toMatch(/1,200 changed, 30 deleted$/);
    await bar.trigger('click');
    expect((w.emitted('pick')![0]![0] as Date).toISOString()).toBe('2026-12-24T12:00:00.000Z');
  });

  it('says when the record began and where it has a gap', async () => {
    const w = await chart();
    expect(id(w, 'rewind-since').text()).toContain('The record starts on Dec 22, 2026');
    expect(id(w, 'rewind-gap').text()).toContain('What changed then is not known');
    expect(w.findAll('[data-testid="rewind-unknown"]')).toHaveLength(2);
  });

  it('is one Tab stop, walked with the arrow keys', async () => {
    const w = await chart();
    const stops = () => w.findAll('.rwt__bar').filter((b) => b.attributes('tabindex') === '0');
    expect(stops()).toHaveLength(1);
    const last = stops()[0]!;
    await last.trigger('keydown', { key: 'ArrowLeft' });
    expect(stops()).toHaveLength(1);
    expect(stops()[0]!.attributes('data-at')).toBe('2026-12-24T14:00:00.000Z');
    expect(document.activeElement?.getAttribute('data-at')).toBe('2026-12-24T14:00:00.000Z');
  });
});

describe('step 2, the preview', () => {
  beforeEach(() => (rewind.id = 7));

  it('marks a conflict, leaves it unticked, and gives what cannot come back no tick at all', async () => {
    const { w } = await open('/rewind?id=7');
    const row = (s: string) => w.get(`[data-status="${s}"]`);
    expect(row('conflict').text()).toContain('Conflict');
    expect(row('conflict').attributes('aria-selected')).toBe('false');
    expect(row('restore').attributes('aria-selected')).toBe('true');
    for (const s of ['impossible', 'skipped']) {
      expect(row(s).attributes('aria-selected')).toBeUndefined();
      await row(s).get('.fe-list__col--check').trigger('click');
    }
    expect(sent('PATCH')).toEqual([]);
  });

  it('says every time in the list on the clock that was chosen, and asks for the reasons on it', async () => {
    items = [item(1, 'restore', { version_at: '2026-12-23T20:30:00Z', last_changed_at: '2026-12-24T20:00:00Z' })];
    const { w } = await open('/rewind', 'en', RewindReview, { id: 7, zone: 'Asia/Kolkata' });
    expect(calls.find((c) => c.url === '/admin/rewinds/7/items')!.params!.tz).toBe('Asia/Kolkata');
    expect(w.text()).toMatch(/Dec 25, 2026, 1:30\sAM/);
    expect(w.text()).toMatch(/Dec 24, 2026, 2:00\sAM/);
  });

  it('ticks a conflict only by hand: "Select suggested" leaves it alone', async () => {
    const { w } = await open('/rewind?id=7');
    await press(w, 'rewind-tick-none');
    expect(id(w, 'rewind-start-bar').text()).toContain('0 files selected');
    expect(off(w, 'rewind-start')).toBe(true);
    await press(w, 'rewind-tick-all');
    expect(items.filter((i) => i.selected).map((i) => i.status)).toEqual(['restore', 'from_trash', 'created']);
    await w.get('[data-status="conflict"] .fe-list__col--check').trigger('click');
    await flushPromises();
    expect(sent('PATCH').at(-1)!.body).toEqual({ ids: [4], selected: true });
    expect(id(w, 'rewind-start-bar').text()).toContain('4 files selected');
  });

  it('takes ticks as fast as they come, and loses none', async () => {
    const { w } = await open('/rewind?id=7');
    for (const s of ['restore', 'from_trash', 'uncertain']) w.get(`[data-status="${s}"] .fe-list__col--check`).trigger('click');
    await flushPromises();
    expect(sent('PATCH').map((c) => c.body)).toEqual([
      { ids: [1], selected: false },
      { ids: [2], selected: false },
      { ids: [5], selected: true },
    ]);
    expect(id(w, 'rewind-start-bar').text()).toContain('2 files selected');
  });

  it('a number is a filter', async () => {
    const { w } = await open('/rewind?id=7');
    await press(w, 'rewind-tile-impossible');
    expect(id(w, 'rewind-tile-impossible').attributes('aria-pressed')).toBe('true');
    expect(w.findAll('[data-item]').map((r) => r.attributes('data-status'))).toEqual(['impossible']);
    expect(off(w, 'rewind-tick-all')).toBe(true);
  });

  it('keeps the files that cannot be brought back beside the button', async () => {
    const { w } = await open('/rewind?id=7');
    expect(id(w, 'rewind-impossible').text()).toBe('1 file cannot be brought back');
    expect(id(w, 'rewind-start').attributes('aria-describedby')).toContain('rewind-impossible');
  });

  it('does not start without room, and says how much is missing', async () => {
    rewind.bytes_needed = 9000;
    const { w } = await open('/rewind?id=7');
    expect(off(w, 'rewind-start')).toBe(true);
    expect(id(w, 'rewind-blocked').text()).toContain('4 KB more is needed');
  });

  it('starts when the storage does not say its room, and says that', async () => {
    rewind.bytes_free = null;
    const { w } = await open('/rewind?id=7');
    expect(off(w, 'rewind-start')).toBe(false);
    expect(id(w, 'rewind-space').text()).toContain('does not say how much is free');
  });

  it('does not start a preview older than a day', async () => {
    rewind.created_at = new Date(Date.now() - 25 * 3_600_000).toISOString();
    const { w } = await open('/rewind?id=7');
    expect(off(w, 'rewind-start')).toBe(true);
    expect(id(w, 'rewind-blocked').text()).toContain('more than a day old');
  });

  it('sums up in numbers before it starts, and reminds of the account first', async () => {
    rewind.account_ids = [9];
    items[3]!.selected = true;
    const { w } = await open('/rewind?id=7');
    await press(w, 'rewind-start');
    expect(sent('POST'), 'the first press started it').toEqual([]);
    const said = id(w, 'rewind-confirm').text();
    expect(said).toContain('1 file gets its earlier content back');
    expect(said).toContain('1 file comes back from the trash');
    expect(said).toContain("somebody else's work in it is undone too");
    expect(said).toContain('1 new file goes to the trash');
    expect(said).toContain('1 file cannot be brought back');
    expect(id(w, 'rewind-reminder').text()).toContain('delete its API keys');
    expect(id(w, 'rewind-reminder').get('a').attributes('href')).toBe('/users/9');
    expect(id(w, 'rewind-reminder').get('a').text()).toBe('Mallory');
    await press(w, 'rewind-confirm-start');
    expect(sent('POST')[0]!.url).toBe('/admin/rewinds/7/start');
    expect(id(w, 'rewind-run').exists()).toBe(true);
  });

  it('shows why the server would not start it', async () => {
    refuse['/start'] = 'Another rewind is running on this storage.';
    const { w } = await open('/rewind?id=7');
    await press(w, 'rewind-start');
    await press(w, 'rewind-confirm-start');
    expect(id(w, 'rewind-action-error').text()).toBe('Another rewind is running on this storage.');
  });

  it('"Change choices" brings the answers back, and the old preview goes once there is a new one', async () => {
    const { w } = await open('/rewind?id=7');
    await press(w, 'rewind-change');
    expect(id(w, 'rewind-path').text()).toBe('Reports');
    expect((box(w, 'rewind-date').element as HTMLInputElement).value).toBe('2026-12-24');
    expect(sent('DELETE')).toEqual([]);
    await w.get('form').trigger('submit');
    await flushPromises();
    expect(sent('DELETE').map((c) => c.url)).toEqual(['/admin/rewinds/7']);
  });
});

describe('step 3, the run', () => {
  beforeEach(() => {
    Object.assign(rewind, { id: 7, state: 'running', started_at: new Date().toISOString(), progress: { done: 1, failed: 1, skipped: 0, total: 4 } });
    items[0] = item(1, 'restore', { result: 'failed', result_text: 'The storage said no.' });
  });

  it('says how far it is, stops and goes on', async () => {
    const { w } = await open('/rewind?id=7');
    expect(w.get('[role="progressbar"]').attributes('aria-valuenow')).toBe('50');
    expect(id(w, 'rewind-progress').text()).toContain('1 of 4 files done.');
    expect(id(w, 'rewind-progress').text()).toContain('1 file failed.');
    expect(id(w, 'rewind-start').exists()).toBe(false);
    await press(w, 'rewind-stop');
    expect(id(w, 'rewind-state').text()).toBe('Stopped');
    await press(w, 'rewind-resume');
    expect(sent('POST').map((c) => c.url)).toEqual(['/admin/rewinds/7/stop', '/admin/rewinds/7/resume']);
  });

  it('can go on after a failure, and says what the failure was', async () => {
    Object.assign(rewind, { state: 'failed', error: 'The storage went away.' });
    const { w } = await open('/rewind?id=7');
    expect(id(w, 'rewind-error').text()).toBe('The storage went away.');
    await press(w, 'rewind-resume');
    expect(sent('POST').map((c) => c.url)).toEqual(['/admin/rewinds/7/resume']);
  });

  it('shows a file’s result in the server’s words, and offers no tick', async () => {
    const { w } = await open('/rewind?id=7');
    expect(w.get('[data-item="1"]').text()).toContain('The storage said no.');
    expect(w.find('[data-item] .fe-list__col--check').exists()).toBe(false);
  });

  it('keeps asking while it runs and stops asking when it is finished', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    const { w } = await open('/rewind?id=7');
    Object.assign(rewind, { state: 'done', progress: { done: 3, failed: 1, skipped: 0, total: 4 } });
    vi.advanceTimersByTime(1500);
    await flushPromises();
    expect(id(w, 'rewind-state').text()).toBe('Finished');
    expect(w.text()).toContain('Preview again to see what is left');
    const n = calls.filter((c) => c.url === '/admin/rewinds/7').length;
    vi.advanceTimersByTime(20_000);
    await flushPromises();
    expect(calls.filter((c) => c.url === '/admin/rewinds/7')).toHaveLength(n);
  });
});

it('speaks Turkish', async () => {
  rewind.id = 7;
  const { w } = await open('/rewind?id=7', 'tr');
  expect(w.get('h1').text()).toBe('Geçmişe dön');
  expect(id(w, 'rewind-impossible').text()).toBe('1 dosya geri getirilemez');
});
