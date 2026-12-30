/**
 * Rewind (GitHub #213; docs/ADMIN-PANEL.md "Rewind"), in a real browser.
 *
 * Two halves:
 *   1. the page against a rewind server this file fakes (page.route on
 *      /api/admin/rewinds*), everything else being the real filex: choosing,
 *      the preview, a conflict, a storage without room, start, stop, resume,
 *      the keyboard, and pictures in two languages, two themes, two widths;
 *   2. the page against the real server: a file overwritten, one deleted and
 *      one made after a moment, and the storage is put back to it. It skips
 *      itself on a filex that has no /api/admin/rewinds;
 *   3. the same as a tenant's administrator, on a multi-tenant filex of the
 *      spec's own: folders picked in the chooser, one account's changes only.
 */
import { test, expect, type APIRequestContext, type Browser, type Page } from '@playwright/test';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { ADMIN_EMAIL, ADMIN_PASSWORD, dismissInstallBanner, openSignedIn } from '../helpers/auth';
import { pickOption } from '../helpers/choiceSelect';
import { bootExtraInstance } from '../helpers/extraInstance';
import { dropStorageByName, seedLocalStorage } from '../helpers/seed';

const STORAGE = 'rewind-e2e';
const TR = { email: 'rewind-tr@example.test', password: 'Rewind-tr-671!' };

// A service worker's own requests never reach page.route.
test.use({ serviceWorkers: 'block' });

let storageId = 0;
let trId = 0;

test.beforeAll(async ({ request }) => {
  await dropStorageByName(request, STORAGE);
  storageId = (await seedLocalStorage(request, STORAGE, '/tmp/filex-e2e-rewind')).id;
  const made = await request.post('/api/admin/users', {
    data: { ...TR, role: 'admin', locale: 'tr', display_name: 'Denetçi' },
  });
  expect(made.ok(), await made.text()).toBe(true);
  trId = (await made.json()).id;
});
test.afterAll(async ({ request }) => {
  await dropStorageByName(request, STORAGE);
  if (trId) await request.delete(`/api/admin/users/${trId}`);
});

/* ── the fake rewind server ────────────────────────────────────────────── */

type Row = Record<string, any>;
const HOUR = 3_600_000;
const KINDS = ['restore', 'from_trash', 'created', 'uncertain', 'impossible', 'skipped', 'conflict'];
const PEOPLE = [
  { id: 901, name: 'Mallory Stone', email: 'mallory@acme.example' },
  { id: 902, name: 'Ada Lovelace', email: 'ada@acme.example' },
];

class FakeRewinds {
  sent: Array<{ verb: string; path: string; body: Row | null }> = [];
  rewind: Row | null = null;
  items: Row[] = [];
  free = 80e9;
  /** How many times the preview is still being prepared when asked. */
  preparing = 1;
  /** A run stays where it is: Stop is pressed on one that cannot end first. */
  held = false;
  tr: boolean;
  /** The hour the damage was done in. */
  damage = Math.floor((Date.now() - 20 * HOUR) / HOUR) * HOUR;

  constructor(tr = false) {
    this.tr = tr;
  }

  private make(body: Row) {
    const why: Record<string, [string, string]> = {
      restore: ['The version from before the change is kept.', 'Değişiklikten önceki sürüm duruyor.'],
      from_trash: ['Deleted after this moment.', 'Bu andan sonra silinmiş.'],
      created: ['Made after this moment.', 'Bu andan sonra oluşmuş.'],
      uncertain: ['Changed outside filex, so its content then is not certain.', 'filex dışında değişmiş, o andaki içeriği kesin değil.'],
      impossible: ['No version from before this moment is kept.', 'Bu andan önceki hiçbir sürüm saklanmamış.'],
      skipped: ['Only moved. Moves are not undone.', 'Yalnız taşınmış. Taşımalar geri alınmaz.'],
      conflict: ['Also changed by Ada Lovelace; last change 2026-12-28 15:42. Their work would be undone as well.', 'Başkası da değiştirmiş: Ada Lovelace. Son değişiklik 2026-12-28 15:42. Onların yaptığı da geri alınır.'],
    };
    const many: Record<string, number> = { restore: 118, from_trash: 14, created: 9, uncertain: 3, impossible: 4, skipped: 6, conflict: body.account_ids?.length ? 5 : 0 };
    const names = ['Quarterly report', 'Contract with the harbour authority, signed copy', 'Invoice', 'Budget', 'Team photo'];
    let id = 0;
    this.items = KINDS.flatMap((status) =>
      Array.from({ length: many[status]! }, (_, i) => ({
        id: ++id,
        node_id: id,
        path: `Finance/2026/${names[i % names.length]} ${i + 1}.${status === 'created' ? 'docx.locked' : 'docx'}`,
        kind: 'file',
        status,
        reason: status,
        reason_text: why[status]![this.tr ? 1 : 0],
        version_at: ['restore', 'conflict'].includes(status) ? new Date(this.damage - 30 * HOUR).toISOString() : null,
        size_now: 48_000 + i * 731,
        size_then: status === 'created' || status === 'impossible' ? null : 47_000 + i * 700,
        changed_by: status === 'conflict' ? PEOPLE.map(({ id: pid, name }) => ({ id: pid, name })) : [{ id: 901, name: 'Mallory Stone' }],
        last_changed_at: new Date(this.damage + 12 * 60_000).toISOString(),
        moved_from: status === 'skipped' ? `Old/Budget ${i + 1}.docx` : null,
        selected: ['restore', 'from_trash', 'created'].includes(status),
        new_files: status === 'created' ? body.new_files : null,
        result: null,
        result_text: null,
      })),
    );
    this.rewind = {
      id: 41,
      storage_name: STORAGE,
      new_files_folder: null,
      ...body,
      state: this.preparing ? 'preparing' : 'ready',
      created_by: { id: 1, name: 'Admin' },
      created_at: new Date().toISOString(),
      started_at: null,
      finished_at: null,
      error: null,
      record_since: new Date(this.damage - 46 * HOUR).toISOString(),
      progress: { done: 0, failed: 0, skipped: 0, total: 0 },
      op_id: null,
    };
  }

  view(): Row {
    const n = (f: (i: Row) => boolean) => this.items.filter(f).length;
    const picked = this.items.filter((i) => i.selected);
    return {
      ...this.rewind,
      counts: Object.fromEntries(KINDS.map((s) => [s, n((i) => i.status === s)])),
      selected_count: picked.length,
      selected_counts: Object.fromEntries(KINDS.map((s) => [s, picked.filter((i) => i.status === s).length])),
      selected_new_files: Object.fromEntries(['trash', 'folder', 'keep'].map((f) => [f, picked.filter((i) => i.new_files === f).length])),
      bytes_needed: picked.reduce((a, i) => a + (i.size_then ?? 0), 0),
      bytes_free: this.free,
    };
  }

  /** The run moves on a third at every look. */
  private step() {
    const r = this.rewind!;
    if (r.state === 'preparing' && this.preparing-- <= 0) r.state = 'ready';
    if (r.state !== 'running' || this.held) return;
    const left = this.items.filter((i) => i.result === 'pending');
    const again = this.items.find((i) => i.status === 'from_trash');
    left.slice(0, 50).forEach((i) => {
      i.result = i === again ? 'skipped' : 'done';
      if (i.result === 'skipped') i.result_text = this.tr ? 'Bu sırada yeniden oluşturulmuş.' : 'It was made again meanwhile.';
    });
    const n = (v: string) => this.items.filter((i) => i.result === v).length;
    r.progress = { done: n('done'), failed: n('failed'), skipped: n('skipped'), total: r.progress.total };
    if (left.length <= 50) Object.assign(r, { state: 'done', finished_at: new Date().toISOString() });
  }

  private timeline(from: number, to: number): Row {
    const hours = [];
    for (let at = Math.ceil(from / HOUR) * HOUR; at < to; at += HOUR) {
      if (at < this.damage - 46 * HOUR || (at >= this.damage - 9 * HOUR && at < this.damage - 6 * HOUR)) continue;
      const work = (at / HOUR) % 24 > 6 && (at / HOUR) % 24 < 17;
      const row = { at: new Date(at).toISOString(), modified: work ? 14 + ((at / HOUR) % 7) : 0, deleted: work ? 2 : 0, created: work ? 5 : 0, renamed: work ? 1 : 0 };
      if (at === this.damage) Object.assign(row, { modified: 118, deleted: 14, created: 9 });
      hours.push(row);
    }
    return {
      record_since: new Date(this.damage - 46 * HOUR).toISOString(),
      gaps: [{ from: new Date(this.damage - 9 * HOUR).toISOString(), to: new Date(this.damage - 6 * HOUR).toISOString() }],
      hours,
    };
  }

  private answer(verb: string, path: string, q: URLSearchParams, body: Row | null): Row | null {
    if (path === '/timeline') return this.timeline(Date.parse(q.get('from')!), Date.parse(q.get('to')!));
    if (path === '/accounts') return { items: PEOPLE.map((p, i) => ({ ...p, changes: [141, 12][i], last_at: new Date(this.damage + 12 * 60_000).toISOString() })) };
    if (path === '') {
      if (verb === 'GET') return { items: this.rewind ? [this.view()] : [] };
      this.make(body!);
      return { id: 41 };
    }
    if (path === '/41/items' && verb === 'PATCH') {
      const f = body!.filter;
      const hit = this.items.filter((i) => (body!.ids ? body!.ids.includes(i.id) : (!f.status || i.status === f.status) && (!f.q || i.path.includes(f.q))));
      for (const i of hit) Object.assign(i, body!.selected === undefined ? {} : { selected: body!.selected }, body!.new_files ? { new_files: body!.new_files } : {});
      return { changed: hit.length };
    }
    if (path === '/41/items') {
      const all = this.items.filter(
        (i) =>
          (!q.get('status') || i.status === q.get('status')) &&
          (!q.get('q') || i.path.toLowerCase().includes(q.get('q')!.toLowerCase())) &&
          (!q.get('selected') || String(i.selected) === q.get('selected')) &&
          (!q.get('result') || i.result === q.get('result')),
      );
      const at = Number(q.get('cursor') ?? 0);
      const limit = Number(q.get('limit') ?? 50);
      return { items: all.slice(at, at + limit), next_cursor: at + limit < all.length ? String(at + limit) : null };
    }
    if (verb === 'DELETE') {
      this.rewind = null;
      return {};
    }
    const act = path.split('/')[2];
    if (act === 'start') {
      this.items.forEach((i) => (i.result = i.selected ? 'pending' : null));
      Object.assign(this.rewind!, { state: 'running', started_at: new Date().toISOString(), progress: { done: 0, failed: 0, skipped: 0, total: this.items.filter((i) => i.selected).length } });
      return this.view();
    }
    if (act === 'stop') this.rewind!.state = 'stopped';
    else if (act === 'resume') this.rewind!.state = 'running';
    else this.step();
    return this.view();
  }

  async on(page: Page) {
    await page.route(/\/api\/admin\/rewinds(\/|\?|$)/, async (route) => {
      const req = route.request();
      const url = new URL(req.url());
      const path = url.pathname.replace(/^.*\/api\/admin\/rewinds/, '');
      const body = req.postData() ? (req.postDataJSON() as Row) : null;
      if (req.method() !== 'GET') this.sent.push({ verb: req.method(), path, body });
      if (path.endsWith('/report.csv')) {
        await route.fulfill({ body: 'path,status\n', headers: { 'content-type': 'text/csv', 'content-disposition': 'attachment; filename="rewind-41.csv"' } });
        return;
      }
      await route.fulfill({ status: req.method() === 'POST' && path === '' ? 202 : 200, json: this.answer(req.method(), path, url.searchParams, body) });
    });
    return this;
  }
}

const table = (page: Page) => page.getByTestId('rewind-review').locator('[data-item]');
const review = (page: Page) => page.getByTestId('rewind-start-bar');

/** The start of the damaged hour, as the chart's bar carries it. */
const bar = (page: Page, fake: FakeRewinds) => page.locator(`[data-at="${new Date(fake.damage).toISOString()}"]`);

async function choose(page: Page, fake: FakeRewinds) {
  await pickOption(page.getByTestId('rewind-storage'), String(storageId));
  await bar(page, fake).click();
  await expect(page.getByTestId('rewind-preview')).toBeEnabled();
}

test('from a bar of the chart to a finished rewind', async ({ page }) => {
  const fake = await new FakeRewinds().on(page);
  await openSignedIn(page, '/admin/rewind');
  await expect(page.getByTestId('rewind-preview')).toBeDisabled();
  await choose(page, fake);
  await expect(page.getByTestId('rewind-utc')).toContainText('In UTC:');
  await expect(page.getByTestId('rewind-since')).toContainText('The record starts on');
  await expect(page.getByTestId('rewind-gap')).toContainText('Not recorded');
  await page.getByTestId('rewind-preview').click();

  await expect(page.getByTestId('rewind-preparing')).toBeVisible();
  await expect(review(page)).toContainText('141 files selected', { timeout: 15_000 });
  expect(fake.sent[0]!.body).toMatchObject({ storage_id: storageId, path: '', at: new Date(fake.damage).toISOString(), account_ids: [], new_files: 'trash' });
  await expect(page.getByTestId('rewind-impossible')).toHaveText('4 files cannot be brought back');
  await expect(page).toHaveURL(/id=41/);

  // Fifty a page, and the rest behind the pager.
  await expect(table(page)).toHaveCount(50);
  await page.getByTestId('rewind-tile-created').click();
  await expect(table(page)).toHaveCount(9);

  // One new file goes its own way.
  await page.getByTestId('rewind-item-actions-133').click();
  await page.getByRole('menuitem', { name: 'Leave where it is' }).click();
  await expect(page.getByTestId('rewind-fate-133')).toHaveText('Stays where it is');

  const [csv] = await Promise.all([page.waitForEvent('download'), page.getByTestId('rewind-csv').click()]);
  expect(csv.suggestedFilename()).toBe('rewind-41.csv');

  await page.getByTestId('rewind-start').click();
  const asked = page.getByTestId('rewind-confirm');
  await expect(asked).toContainText('118 files get their earlier content back');
  await expect(asked).toContainText('14 files come back from the trash');
  await expect(asked).toContainText('8 new files go to the trash');
  await expect(asked).toContainText('1 new file stays where it is');
  await expect(asked).toContainText('4 files cannot be brought back');
  await expect(page.getByTestId('rewind-reminder')).toContainText('delete its API keys');
  expect(fake.sent.some((s) => s.path.endsWith('/start'))).toBe(false);
  fake.held = true;
  await page.getByTestId('rewind-confirm-start').click();

  await expect(page.getByRole('progressbar', { name: 'Progress of the rewind' })).toBeVisible();
  await page.getByTestId('rewind-stop').click();
  await expect(page.getByTestId('rewind-state')).toHaveText('Stopped');
  fake.held = false;
  await page.getByTestId('rewind-resume').click();
  await expect(page.getByTestId('rewind-state')).toHaveText('Finished', { timeout: 20_000 });
  await expect(page.getByTestId('rewind-progress')).toContainText('1 file skipped.');
  await pickOption(page.getByTestId('rewind-result'), 'skipped');
  await expect(table(page)).toHaveCount(1);
  await expect(table(page)).toContainText('It was made again meanwhile.');
});

test('only some accounts: a conflict is marked, not selected, and selected by hand only', async ({ page }) => {
  const fake = await new FakeRewinds().on(page);
  await openSignedIn(page, '/admin/rewind');
  await choose(page, fake);
  await page.getByLabel('Only these accounts').check();
  await expect(page.getByTestId('rewind-preview')).toBeDisabled();
  await page.getByTestId('rewind-form').locator('.fe-list__row', { hasText: 'Mallory Stone' }).locator('.fe-list__col--check').click();
  await page.getByTestId('rewind-preview').click();
  await expect(review(page)).toContainText('141 files selected', { timeout: 15_000 });
  expect(fake.sent[0]!.body!.account_ids).toEqual([901]);

  await page.getByTestId('rewind-tile-conflict').click();
  await expect(table(page)).toHaveCount(5);
  await expect(table(page).first()).toHaveAttribute('aria-selected', 'false');
  await expect(table(page).first()).toContainText('Conflict');
  await table(page).first().locator('.fe-list__col--check').click();
  await expect(review(page)).toContainText('142 files selected');
  await page.getByTestId('rewind-tile-impossible').click();
  await expect(table(page)).toHaveCount(4);
  await expect(table(page).locator('.fe-list__check')).toHaveCount(0);

  await page.getByTestId('rewind-start').click();
  await expect(page.getByTestId('rewind-confirm')).toContainText("somebody else's work in it is undone too");
  await expect(page.getByTestId('rewind-reminder').getByRole('link', { name: 'Mallory Stone' })).toHaveAttribute('href', /\/users\/901$/);
});

test('without room it does not start, and says how much is missing', async ({ page }) => {
  const fake = await new FakeRewinds().on(page);
  fake.free = 1_000_000;
  await openSignedIn(page, '/admin/rewind');
  await choose(page, fake);
  await page.getByTestId('rewind-preview').click();
  await expect(page.getByTestId('rewind-blocked')).toContainText('There is not enough free space', { timeout: 15_000 });
  await expect(page.getByTestId('rewind-start')).toBeDisabled();
  await page.getByTestId('rewind-tick-none').click();
  await expect(page.getByTestId('rewind-blocked')).toContainText('Select at least one file.');
});

test('by the keyboard alone: the chart, the choices, the preview', async ({ page }) => {
  const fake = await new FakeRewinds().on(page);
  await openSignedIn(page, '/admin/rewind');
  await pickOption(page.getByTestId('rewind-storage'), String(storageId));
  const stop = page.locator('.rwt__bar[tabindex="0"]');
  await expect(stop).toHaveCount(1);
  await stop.focus();
  await page.keyboard.press('ArrowLeft');
  await page.keyboard.press('ArrowLeft');
  await expect(page.getByTestId('rewind-readout')).not.toHaveText('Press a bar to go back to just before those changes.');
  await page.keyboard.press('Enter');
  await expect(page.getByTestId('rewind-preview')).toBeEnabled();
  await page.getByLabel("Everyone's changes").focus();
  await page.keyboard.press('ArrowDown');
  await expect(page.getByLabel('Only these accounts')).toBeChecked();
  await page.keyboard.press('ArrowUp');
  await page.getByTestId('rewind-preview').focus();
  await page.keyboard.press('Enter');
  await expect(review(page)).toBeVisible({ timeout: 15_000 });
  await page.getByTestId('rewind-start').focus();
  await page.keyboard.press('Enter');
  await expect(page.getByTestId('rewind-confirm')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByTestId('rewind-confirm')).toBeHidden();
  expect(fake.sent.some((s) => s.path.endsWith('/start'))).toBe(false);
});

async function settled(page: Page) {
  await page.mouse.move(0, 0);
  // A sticky bar is drawn where the page was scrolled to.
  await page.evaluate(() => window.scrollTo(0, 0));
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth), 'the page is wider than the screen').toBeLessThanOrEqual(0);
}

async function pictures(browser: Browser, baseURL: string, lang: 'en' | 'tr', scheme: 'light' | 'dark', width: number) {
  const ctx = await browser.newContext({ baseURL, colorScheme: scheme, viewport: { width, height: 900 }, serviceWorkers: 'block', timezoneId: 'Europe/Istanbul', locale: lang === 'tr' ? 'tr-TR' : 'en-US' });
  const page = await ctx.newPage();
  await dismissInstallBanner(page);
  const fake = await new FakeRewinds(lang === 'tr').on(page);
  await openSignedIn(page, '/admin/rewind', lang === 'tr' ? TR : { email: ADMIN_EMAIL, password: ADMIN_PASSWORD });
  await expect(page.getByRole('heading', { level: 1, name: lang === 'tr' ? 'Geçmişe dön' : 'Rewind' })).toBeVisible();
  const shot = async (name: string) => {
    await settled(page);
    await page.screenshot({ path: test.info().outputPath(`rewind-${name}-${lang}-${scheme}-${width}.png`), fullPage: true, animations: 'disabled' });
  };
  await choose(page, fake);
  await page.getByTestId('radio-some').check();
  await page.getByTestId('rewind-form').locator('.fe-list__row', { hasText: 'Mallory' }).locator('.fe-list__col--check').click();
  await shot('1-choose');
  await page.getByTestId('rewind-preview').click();
  await expect(review(page)).toBeVisible({ timeout: 15_000 });
  await page.getByTestId('rewind-tile-conflict').click();
  await expect(table(page)).toHaveCount(5);
  await shot('2-preview');
  await page.getByTestId('rewind-tile-created').click();
  await expect(table(page)).toHaveCount(9);
  await page.getByTestId('rewind-start').click();
  await expect(page.getByTestId('rewind-confirm')).toBeVisible();
  const card = (await page.locator('dialog[open] [role="dialog"]').boundingBox())!;
  // WebKit's scrollbar takes room from the page; the middle is that of what is left.
  const room = await page.evaluate(() => document.documentElement.clientWidth);
  expect(Math.abs(card.x - (room - card.x - card.width)), 'the dialog is in the middle').toBeLessThanOrEqual(1);
  await page.screenshot({ path: test.info().outputPath(`rewind-3-confirm-${lang}-${scheme}-${width}.png`), animations: 'disabled' });
  await page.getByTestId('rewind-confirm-start').click();
  await expect(page.getByTestId('rewind-run')).toContainText(lang === 'tr' ? 'Bitti' : 'Finished', { timeout: 20_000 });
  await page.getByTestId('rewind-tile-from_trash').click();
  await expect(table(page)).toHaveCount(14);
  await shot('4-done');
  await ctx.close();
}

for (const lang of ['en', 'tr'] as const) {
  for (const scheme of ['light', 'dark'] as const) {
    test(`pictures: ${lang}, ${scheme}, wide and narrow; nothing runs off the side`, async ({ browser, baseURL }) => {
      test.setTimeout(120_000);
      for (const width of [1280, 390]) await pictures(browser, baseURL!, lang, scheme, width);
    });
  }
}

/* ── against the real server ───────────────────────────────────────────── */

async function put(api: APIRequestContext, name: string, content: string) {
  const r = await api.post('/api/ai/upload', { data: { path: `${STORAGE}://${name}`, content } });
  expect(r.ok(), `${name}: ${r.status()} ${await r.text()}`).toBe(true);
}
async function read(api: APIRequestContext, name: string): Promise<string | null> {
  const r = await api.get('/api/ai/download?path=' + encodeURIComponent(`${STORAGE}://${name}`));
  return r.ok() ? r.text() : null;
}

test('the real server puts a storage back to the moment chosen', async ({ page, playwright, baseURL }) => {
  // The page chooses a minute, so the moment has to lie on one: up to a
  // minute passes between the first contents and the damage.
  test.setTimeout(240_000);
  await openSignedIn(page, '/admin/rewind');
  const probe = await page.request.get('/api/admin/rewinds?limit=1');
  test.skip(probe.status() === 404, 'this filex has no rewind endpoints');
  expect(probe.ok(), `${probe.status()} ${await probe.text()}`).toBe(true);

  // The suite runs with the protection period off (run.mjs), and without it
  // nothing is recorded to go back by.
  const period = async (days: number) => {
    const r = await page.request.patch('/api/admin/protection', { data: { recovery_days: days } });
    expect(r.ok(), `protection: ${r.status()} ${await r.text()}`).toBe(true);
  };
  await period(30);

  const { token } = await (await page.request.post('/api/tokens', { data: { label: 'rewind-e2e', scopes: 'read,write,delete' } })).json();
  const api = await playwright.request.newContext({ baseURL, extraHTTPHeaders: { Authorization: `Bearer ${token}` } });
  await put(api, 'plan.txt', 'the good plan');
  await put(api, 'gone.txt', 'do not lose me');
  const minute = (Math.floor(Date.now() / 60_000) + 1) * 60_000;
  await expect.poll(() => Date.now(), { timeout: 70_000, intervals: [1000] }).toBeGreaterThan(minute + 1500);
  await put(api, 'plan.txt', 'XXXXXXXX');
  await put(api, 'ransom.txt', 'pay us');
  const del = await api.post('/api/ai/delete', { data: { path: `${STORAGE}://gone.txt` } });
  expect(del.ok(), `delete: ${del.status()} ${await del.text()}`).toBe(true);
  expect(await read(api, 'gone.txt')).toBeNull();

  await page.reload();
  await pickOption(page.getByTestId('rewind-storage'), String(storageId));
  const boxes = await page.evaluate((ms) => {
    const d = new Date(ms);
    const two = (v: number) => String(v).padStart(2, '0');
    return [`${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())}`, `${two(d.getHours())}:${two(d.getMinutes())}`];
  }, minute);
  await page.getByTestId('rewind-date').locator('input').fill(boxes[0]!);
  await page.getByTestId('rewind-time').locator('input').fill(boxes[1]!);
  await page.getByTestId('rewind-preview').click();
  await expect(review(page)).toContainText('3 files selected', { timeout: 60_000 });
  await expect(page.getByTestId('rewind-tile-restore')).toContainText('1');
  await expect(page.getByTestId('rewind-tile-from_trash')).toContainText('1');
  await expect(page.getByTestId('rewind-tile-created')).toContainText('1');
  await page.getByTestId('rewind-start').click();
  await page.getByTestId('rewind-confirm-start').click();
  await expect(page.getByTestId('rewind-state')).toHaveText('Finished', { timeout: 60_000 });
  await expect(page.getByTestId('rewind-progress')).toContainText('3 of 3 files done.');

  expect(await read(api, 'plan.txt')).toBe('the good plan');
  expect(await read(api, 'gone.txt')).toBe('do not lose me');
  expect(await read(api, 'ransom.txt')).toBeNull();
  await api.dispose();
  await period(0);
});

/* ── a tenant's administrator ──────────────────────────────────────────── */

test('a tenant’s administrator puts one folder back, one account’s changes only', async ({ browser, playwright }) => {
  const bin = process.env.E2E_FILEX_BIN ?? '';
  test.skip(!bin || !fs.existsSync(bin), 'no binary to boot a multi-tenant instance with (E2E_FILEX_BIN)');
  test.setTimeout(300_000);
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-rewind-'));
  const filex = await bootExtraInstance(bin, { label: 'rewind', env: { FILEX_MULTI_TENANT: '1' } });
  const op = await playwright.request.newContext({ baseURL: filex.base });
  const post = async (url: string, data: Row) => {
    const r = await op.post(url, { data });
    expect(r.ok(), `${url}: ${r.status()} ${await r.text()}`).toBe(true);
    return r.json();
  };
  try {
    await post('/api/auth/login', { email: ADMIN_EMAIL, password: ADMIN_PASSWORD });
    const ids: Record<string, number> = {};
    for (const slug of ['acme', 'beta']) {
      fs.mkdirSync(path.join(root, slug));
      const tenant = (await post('/api/admin/providers/', { slug, name: slug, realm: slug, auth_type: 'local', enabled: true })).id;
      const st = (
        await post('/api/admin/storages', {
          name: `${slug}-files`, driver: 'local', mount_path: path.join(root, slug), config: { path: path.join(root, slug) },
          sync_mode: 'ondemand', sync_interval_s: 0, enabled: true, read_only: false,
        })
      ).id;
      await post(`/api/admin/providers/${tenant}/storages`, { storage_id: st });
      ids[slug] = tenant;
    }
    const password = 'Rewind-tenant-671!';
    const people: Record<string, APIRequestContext> = {};
    for (const name of ['ada', 'mallory']) {
      const email = `${name}@acme.example`;
      await post('/api/admin/users', { email, password, role: 'admin', locale: 'en', display_name: name === 'ada' ? 'Ada' : 'Mallory', provider_id: ids.acme });
      const own = await playwright.request.newContext({ baseURL: filex.base });
      const signed = await own.post('/api/auth/login', { data: { email, password, realm: 'acme' } });
      expect(signed.ok(), `${name}: ${signed.status()} ${await signed.text()}`).toBe(true);
      const { token } = await (await own.post('/api/tokens', { data: { label: 'rewind', scopes: 'read,write,delete' } })).json();
      await own.dispose();
      people[name] = await playwright.request.newContext({ baseURL: filex.base, extraHTTPHeaders: { Authorization: `Bearer ${token}` } });
    }
    const save = async (who: string, name: string, content: string) => {
      const r = await people[who]!.post('/api/ai/upload', { data: { path: `acme-files://${name}`, content, overwrite: true } });
      expect(r.ok(), `${name}: ${r.status()} ${await r.text()}`).toBe(true);
    };
    const held = (name: string) => (fs.existsSync(path.join(root, 'acme', name)) ? fs.readFileSync(path.join(root, 'acme', name), 'utf8') : null);

    for (const f of ['plan.txt', 'both.txt', 'ada.txt']) await save('ada', `Finance/2026/${f}`, 'good');
    await save('ada', 'Other/plan.txt', 'good');
    await save('ada', 'New files/readme.txt', 'here');
    const minute = (Math.floor(Date.now() / 60_000) + 1) * 60_000;
    await expect.poll(() => Date.now(), { timeout: 70_000, intervals: [1000] }).toBeGreaterThan(minute + 1500);
    await save('ada', 'Finance/2026/ada.txt', 'better work');
    await save('ada', 'Finance/2026/both.txt', 'better work');
    for (const f of ['Finance/2026/plan.txt', 'Finance/2026/both.txt', 'Finance/2026/ransom.txt', 'Other/plan.txt']) await save('mallory', f, 'XXXXXXXXX');

    // Her machine is in one zone and she chooses the moment in another.
    const ctx = await browser.newContext({ baseURL: filex.base, serviceWorkers: 'block', timezoneId: 'America/New_York', viewport: { width: 1280, height: 900 } });
    const page = await ctx.newPage();
    const signed = await page.request.post('/api/auth/login', { data: { email: 'ada@acme.example', password, realm: 'acme' } });
    expect(signed.ok(), await signed.text()).toBe(true);
    await dismissInstallBanner(page);
    await page.addInitScript(() => localStorage.setItem('filex.tourDone', '1'));
    const failed: string[] = [];
    page.on('response', (r) => r.status() >= 400 && r.url().includes('/rewinds') && failed.push(`${r.status()} ${r.url()}`));
    await page.goto('/admin/rewind');

    // Her tenant's storage only, and it is chosen already.
    await expect(page.getByTestId('rewind-storage')).toContainText('acme-files', { timeout: 20_000 });
    const pick = async (...folders: string[]) => {
      for (const f of folders) await page.getByTestId(`destpicker-row-${f}`).click();
      await page.screenshot({ path: test.info().outputPath(`rewind-chooser-${folders.join('-')}.png`), animations: 'disabled' });
      await page.getByTestId('destpicker-confirm').click();
      await expect(page.getByTestId('destpicker')).toBeHidden();
    };
    await page.getByTestId('rewind-choose-folder').click();
    await pick('Finance', '2026');
    await expect(page.getByTestId('rewind-path')).toHaveText('Finance/2026');

    await page.getByTestId('rewind-zone-filter').fill('Dubai');
    await page.getByTestId('rewind-zone-opt-Asia/Dubai').click();
    const wall = new Date(minute + 240 * 60_000).toISOString();
    await page.getByTestId('rewind-date').locator('input').fill(wall.slice(0, 10));
    await page.getByTestId('rewind-time').locator('input').fill(wall.slice(11, 16));
    await page.getByTestId('radio-some').check();
    await page.getByTestId('rewind-form').locator('.fe-list__row', { hasText: 'Mallory' }).locator('.fe-list__col--check').click();
    await page.getByTestId('radio-folder').check();
    await page.getByTestId('rewind-choose-new-folder').click();
    await pick('New files');
    await expect(page.getByTestId('rewind-new-folder')).toHaveText('New files');
    await page.getByTestId('rewind-preview').click();

    await expect(review(page)).toContainText('2 files selected', { timeout: 60_000 });
    await page.getByTestId('rewind-tile-conflict').click();
    await expect(table(page)).toHaveCount(1);
    // The day and hour in the sentence are those of the zone she chose.
    const day = new Date(Date.now() + 240 * 60_000).toISOString().slice(0, 13).replace('T', ' ');
    await expect(table(page)).toContainText('Also changed by Ada; last change ');
    const said = /last change (\S+ \d\d):(\d\d)/.exec((await table(page).textContent())!)!;
    expect(Math.abs(Date.parse(`${said[1]!.replace(' ', 'T')}:${said[2]}:00Z`) - Date.parse(`${day.replace(' ', 'T')}:00:00Z`))).toBeLessThan(2 * HOUR);
    await page.screenshot({ path: test.info().outputPath('rewind-tenant-preview.png'), fullPage: true, animations: 'disabled' });

    await page.getByTestId('rewind-start').click();
    await page.getByTestId('rewind-confirm-start').click();
    await expect(page.getByTestId('rewind-state')).toHaveText('Finished', { timeout: 60_000 });
    await expect(page.getByTestId('rewind-progress')).toContainText('2 of 2 files done.');
    await page.screenshot({ path: test.info().outputPath('rewind-tenant-done.png'), fullPage: true, animations: 'disabled' });
    expect(failed).toEqual([]);

    expect(held('Finance/2026/plan.txt')).toBe('good');
    expect(held('Finance/2026/ada.txt')).toBe('better work');
    expect(held('Finance/2026/both.txt'), 'not selected').toBe('XXXXXXXXX');
    expect(held('Finance/2026/ransom.txt')).toBeNull();
    expect(held('New files/ransom.txt')).toBe('XXXXXXXXX');
    expect(held('Other/plan.txt'), 'outside the folder').toBe('XXXXXXXXX');
    await ctx.close();
    for (const p of Object.values(people)) await p.dispose();
  } finally {
    await op.dispose();
    await filex.stop();
    fs.rmSync(root, { recursive: true, force: true });
  }
});
