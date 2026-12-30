/**
 * 587-e2e-editor-page - a document of an end-to-end encrypted folder opened
 * by its ADDRESS (/files/edit, task #630; docs/E2E-ENCRYPTION.md → In a tab
 * of its own). Until then the page fetched the ciphertext and showed that.
 *
 *   1. level 1: the page asks for the folder's password, refuses a wrong
 *      one, opens the document in the app with the right one; a second person
 *      who does the same is in the SAME editing session and sees the change
 *      the first one makes; what the app saves is readable on a reload;
 *   2. level 2: "Open in new tab" from the explorer: the address holds the
 *      stored name only, no kind and no app; the tab's title says no name;
 *   3. a plain document opens as before, asked nothing;
 *   4. in none of 1 and 2 did a request or an address carry the password, the
 *      plaintext or the hidden name.
 *
 * The app is 235's (an interface-only app speaking the bridge itself).
 * ⚠ Language pinned to English on the ACCOUNT (lesson #616) and restored.
 */
import { test, expect, type APIRequestContext, type Browser, type Frame, type Page, type Request } from '@playwright/test';
import { loginAs } from '../helpers/auth';
import { dropStorageByName, newAuthedRequest, seedLocalStorage } from '../helpers/seed';
import { setAccountViewMode } from '../helpers/prefs';
import { settled } from '../helpers/stable';
import { installInterfaceApp, removeAppByName } from '../helpers/appInterface';
import { zip } from '../helpers/zip';

const PW = 'correct horse battery staple';
const PREFS = '/api/me/prefs?surface=web';
const SETTING = '/api/admin/settings/apps.e2e_plaintext';
const SECRET = 'icerik: birlikte gizli plan 2027';
const HIDDEN = 'unannounced-merger';

const APP_JS = `
let port = null;
let seq = 0;
let fseq = 0;
const pending = new Map();
const call = (method, params, transfer) => new Promise((ok) => {
  const id = ++seq;
  pending.set(id, ok);
  port.postMessage({ id, method, params }, transfer || []);
});
window.__log = { entries: [], cursors: [], dropped: [] };
window.__hello = null;
window.__base = null;
window.__fired = {};
window.__call = (m, p) => call(m, p);
window.__fire = (m, p) => {
  const k = ++fseq;
  window.__fired[k] = null;
  call(m, p).then((a) => { window.__fired[k] = a; });
  return k;
};
(async () => {
  port = await new Promise((resolve, reject) => {
    addEventListener('message', (ev) => {
      if (ev.source === parent && ev.data && ev.data.type === 'filex:port' && ev.ports[0]) resolve(ev.ports[0]);
    });
    parent.postMessage({ type: 'filex:hello', v: 1 }, '*');
    setTimeout(() => reject(new Error('filex did not answer')), 10000);
  });
  port.onmessage = (ev) => {
    const m = ev.data;
    if (m && typeof m.id === 'number' && pending.has(m.id)) {
      pending.get(m.id)(m);
      pending.delete(m.id);
      return;
    }
    if (m && m.event === 'coedit.entry') window.__log.entries.push(m.data);
    if (m && m.event === 'coedit.cursor') window.__log.cursors.push(m.data);
    if (m && m.event === 'coedit.dropped') window.__log.dropped.push(m.data);
  };
  await call('session.get');
  const joined = await call('coedit.join', { index: 0 });
  if (joined.error) throw new Error('join: ' + joined.error.code + ' ' + (joined.error.message || ''));
  window.__hello = joined.result;
  if (joined.result.created) {
    const read = await call('file.read', { index: 0, as: 'bytes' });
    const put = await call('coedit.blob.put', { name: 'base', data: read.result.bytes }, [read.result.bytes]);
    if (put.error) throw new Error('base: ' + put.error.code);
  }
  const base = await call('coedit.blob.get', { name: 'base' });
  window.__base = base.error ? 'error:' + base.error.code : new TextDecoder().decode(base.result.bytes);
  await call('coedit.subscribe', { from: 0 });
  document.body.dataset.ready = '1';
})().catch((e) => { document.body.dataset.error = String((e && (e.message || e.code)) || e); });
`;

const UI = zip({
  'index.html': '<!doctype html><html><head><meta charset="utf-8"><script src="app.js" defer></script></head><body><h1>together</h1></body></html>',
  'app.js': APP_JS,
});

interface Answer {
  result?: Record<string, unknown> | null;
  error?: { code: string; message?: string };
}
type Probe = Window & {
  __log: { entries: Array<{ kind: string; body?: unknown }> };
  __hello: { session: string; created: boolean } | null;
  __base: string | null;
  __call: (m: string, p?: unknown) => Promise<Answer>;
};
const hello = (f: Frame) => f.evaluate(() => (window as unknown as Probe).__hello);
const base = (f: Frame) => f.evaluate(() => (window as unknown as Probe).__base);
const ask = (f: Frame, m: string, p?: unknown) => f.evaluate(([m2, p2]) => (window as unknown as Probe).__call(m2 as string, p2), [m, p] as const);
const changes = (f: Frame) =>
  f.evaluate(() => (window as unknown as Probe).__log.entries.filter((e) => e.kind === 'changes').map((e) => e.body));

/** Everything a page sent: addresses and bodies. */
function sent(page: Page): string[] {
  const all: string[] = [];
  page.on('request', (r: Request) => {
    all.push(decodeURIComponent(r.url()));
    const b = r.postDataBuffer();
    if (b) all.push(b.toString('utf8'));
  });
  return all;
}

/* ── the explorer's steps (235's) ───────────────────────────────────────── */

async function openStorage(page: Page, store: string) {
  await page.addInitScript(() => {
    localStorage.setItem('filex.tourDone', '1');
    localStorage.setItem('filex.installPrompt.dismissed', '1');
  });
  await loginAs(page);
  await setAccountViewMode(page.request, 'list');
  await page.goto(`/drive/explore?storage=${encodeURIComponent(store)}`);
  await expect(page.getByTestId('sidenav-new').first()).toBeVisible({ timeout: 30_000 });
}

function row(page: Page, name: string) {
  return page
    .locator('.fe-list__row[data-fe-path]')
    .filter({ has: page.locator('.fe-list__name', { hasText: new RegExp(`^${name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}$`) }) })
    .first();
}

async function openFolder(page: Page, name: string) {
  const target = await settled(row(page, name));
  const wire = ((await target.getAttribute('data-fe-path')) ?? '').replace(/\/+$/, '');
  const listed = page
    .waitForResponse(
      (r) => {
        const u = new URL(r.url());
        return u.searchParams.get('action') === 'index' && (u.searchParams.get('path') ?? '').replace(/\/+$/, '') === wire;
      },
      { timeout: 20_000 },
    )
    .catch(() => undefined);
  await target.dblclick();
  await target.dispose();
  if (wire) await listed;
  await page.waitForTimeout(700);
}

async function createEncryptedFolder(page: Page, name: string, names: boolean) {
  await page.getByTestId('sidenav-new').first().click();
  await page
    .locator('.fe-ctx__item', { has: page.locator('.fe-ctx__label', { hasText: /^New folder$/ }) })
    .first()
    .click();
  await page.getByText('Create encrypted folder…', { exact: true }).click();
  const dialog = page.locator('.fe-modal__card').filter({ has: page.getByTestId('e2e-create-names') });
  await expect(dialog).toBeVisible();
  await dialog.locator('input[type="text"]').first().fill(name);
  const pws = dialog.locator('input[type="password"]');
  await pws.nth(0).fill(PW);
  await pws.nth(1).fill(PW);
  await dialog.getByTestId(names ? 'e2e-level-names' : 'e2e-level-content').check();
  await dialog.getByTestId('e2e-create-ack').check();
  await dialog.getByRole('button', { name: 'Create encrypted folder', exact: true }).click();
  const keyEl = page.locator('.fe-e2e-rk__key');
  await expect(keyEl).toBeVisible({ timeout: 20_000 });
  await page.locator('.fe-e2e-rk .fe-e2e-ack input[type="checkbox"]').check();
  await page.getByRole('button', { name: 'Done', exact: true }).click();
  await expect(keyEl).toBeHidden();
}

async function uploadFile(page: Page, name: string, body: string) {
  const answered = page.waitForResponse(
    (r) => r.request().method() === 'POST' && new URL(r.url()).searchParams.get('action') === 'upload',
  );
  await page.locator('input[type="file"]').first().setInputFiles({ name, mimeType: 'application/octet-stream', buffer: Buffer.from(body, 'utf8') });
  await answered;
  await expect(row(page, name)).toBeVisible({ timeout: 15_000 });
}

/* ── the page ───────────────────────────────────────────────────────────── */

const lockOf = (page: Page) => page.getByTestId('e2e-lock');

async function typePassword(page: Page, password: string) {
  const lock = lockOf(page);
  await expect(lock).toBeVisible({ timeout: 20_000 });
  await lock.locator('input[type="password"]').fill(password);
  await lock.getByRole('button', { name: 'Unlock', exact: true }).click();
}

async function appFrame(page: Page): Promise<Frame> {
  const el = page.locator('iframe[data-testid="app-frame"]');
  await expect(page.locator('.fe-appframe[data-connected="true"]')).toBeVisible({ timeout: 30_000 });
  const frame = (await (await el.elementHandle())!.contentFrame())!;
  await frame.waitForFunction(() => document.body.dataset.ready === '1' || !!document.body.dataset.error, null, { timeout: 45_000 });
  expect(await frame.evaluate(() => document.body.dataset.error ?? null), 'the interface started').toBeNull();
  return frame;
}

async function second(browser: Browser): Promise<Page> {
  const page = await (await browser.newContext()).newPage();
  await loginAs(page);
  return page;
}

test.describe.serial('A document of an encrypted folder, opened by its address', () => {
  let api: APIRequestContext;
  let store = '';
  let app = '';
  let ext = '';
  let prefsBefore: Record<string, unknown> = {};

  test.beforeAll(async ({ playwright, baseURL }, info) => {
    const tag = info.project.name.replace(/[^a-z]/g, '').slice(0, 8) || 'x';
    store = `e2e-sealed-${tag}-${Date.now()}`;
    app = `docpage-${tag}`;
    ext = `dp${tag.slice(0, 3)}`;
    api = await newAuthedRequest(playwright, baseURL ?? '');
    const got = await api.get(PREFS);
    const doc = got.ok() ? (await got.json()).prefs : {};
    prefsBefore = doc && typeof doc === 'object' && !Array.isArray(doc) ? doc : {};
    expect((await api.put(PREFS, { data: { prefs: { ...prefsBefore, locale: 'en' } } })).ok()).toBe(true);
    expect((await api.put(SETTING, { data: { value: 'true' } })).ok()).toBe(true);
    await removeAppByName(api, app);
    await seedLocalStorage(api, store, `/tmp/filex-${store}`);
    await installInterfaceApp(
      api,
      {
        manifest_version: 1,
        name: app,
        version: '1.0.0',
        filex: '>=0.56.0',
        label: { en: app },
        permissions: ['files:read', 'files:write'],
        co_edit: { open: true },
        encrypted_folders: { open: true },
        ui: { bundle: {} },
        views: [{ id: 'view', placement: 'viewer', ui: 'index.html', label: { en: app }, applies: { ext: [ext] } }],
      },
      UI,
    );
  });

  test.afterAll(async () => {
    await api?.put(PREFS, { data: { prefs: prefsBefore } }).catch(() => undefined);
    await removeAppByName(api, app).catch(() => undefined);
    await dropStorageByName(api, store).catch(() => undefined);
    await api?.dispose();
  });

  test('asks for the password, refuses a wrong one, and two people are in one session', async ({ page, browser }) => {
    let through = 0;
    test.setTimeout(150_000);
    const name = `plan.${ext}`;
    await openStorage(page, store);
    await createEncryptedFolder(page, 'Sealed', false);
    await openFolder(page, 'Sealed');
    if (await lockOf(page).isVisible()) await typePassword(page, PW);
    await expect(page.locator('.fe-e2e-strip')).toBeVisible({ timeout: 20_000 });
    await uploadFile(page, name, SECRET);

    const traffic = sent(page);
    const url = `/drive/files/edit?path=${encodeURIComponent(`${store}://Sealed/${name}`)}&mode=edit`;
    await page.goto(url);
    await expect(lockOf(page)).toContainText('Sealed');
    await typePassword(page, 'not the password');
    await expect(lockOf(page).getByRole('alert')).toContainText('Wrong password');
    await expect(page.locator('iframe[data-testid="app-frame"]')).toHaveCount(0);
    await typePassword(page, PW);
    const a = await appFrame(page);
    expect(await base(a), 'the app has the plaintext').toBe(SECRET);
    await expect(page).toHaveTitle(name);

    const pageB = await second(browser);
    try {
      const trafficB = sent(pageB);
      await pageB.goto(url);
      await typePassword(pageB, PW);
      const b = await appFrame(pageB);
      expect((await hello(b))?.session, 'the same session').toBe((await hello(a))?.session);
      expect((await hello(b))?.created).toBe(false);
      expect((await ask(a, 'coedit.lease', { op: 'acquire', changesSeen: 0 })).result).toEqual({ granted: true });
      const put = await ask(a, 'coedit.append', { kind: 'changes', body: { changes: ['typed by the first'] } });
      expect(put.error).toBeUndefined();
      through = Number(put.result?.seq);
      await expect.poll(() => changes(b)).toEqual([{ changes: ['typed by the first'] }]);

      for (const t of [traffic, trafficB]) {
        for (const leak of [SECRET, PW, 'typed by the first']) {
          expect(t.some((s) => s.includes(leak)), `a request carried "${leak}"`).toBe(false);
        }
      }
    } finally {
      await pageB.context().close();
    }

    // Saved by the app: ciphertext on the storage, the new text for whoever
    // has the password.
    const edited = `${SECRET} - edited`;
    const saved = await ask(a, 'file.save', { data: edited, through });
    expect(saved.error, JSON.stringify(saved)).toBeUndefined();
    const raw = await api.get(`/api/files/manager?action=download&path=${encodeURIComponent(`${store}://Sealed/${name}`)}`);
    expect((await raw.body()).subarray(0, 8).toString()).toBe('filexe2e');
    expect(traffic.some((s) => s.includes(edited)), 'the save sent no plaintext').toBe(false);

    // Reloaded: the key is gone with the page.
    await page.reload();
    await expect(lockOf(page)).toBeVisible({ timeout: 20_000 });
    await expect(page.locator('iframe[data-testid="app-frame"]')).toHaveCount(0);
  });

  test('level 2: "Open in new tab" puts no name, kind or app in the address or the title', async ({ page, context }) => {
    test.setTimeout(120_000);
    const name = `${HIDDEN}.${ext}`;
    await openStorage(page, store);
    await createEncryptedFolder(page, 'Hidden', true);
    await openFolder(page, 'Hidden');
    if (await lockOf(page).isVisible()) await typePassword(page, PW);
    await expect(page.locator('.fe-e2e-strip')).toBeVisible({ timeout: 20_000 });
    await uploadFile(page, name, SECRET);

    await (await settled(row(page, name))).dblclick();
    await appFrame(page);
    const popup = context.waitForEvent('page');
    await page.getByRole('button', { name: 'Open in new tab' }).first().click();
    const tab = await popup;
    const traffic = sent(tab);
    await expect(lockOf(tab)).toBeVisible({ timeout: 20_000 });
    const address = decodeURIComponent(tab.url());
    expect(address).toContain(`${store}://Hidden/`);
    for (const leak of [HIDDEN, ext, app, PW]) expect(address, `the address says "${leak}"`).not.toContain(leak);
    expect(new URL(tab.url()).searchParams.has('type')).toBe(false);
    expect(new URL(tab.url()).searchParams.has('app')).toBe(false);

    await typePassword(tab, PW);
    const f = await appFrame(tab);
    expect(await base(f)).toBe(SECRET);
    await expect(tab).toHaveTitle(/Encrypted item/);
    for (const leak of [HIDDEN, SECRET, PW]) expect(traffic.some((s) => s.includes(leak)), `a request carried "${leak}"`).toBe(false);
  });

  test('a plain document asks for nothing', async ({ page }) => {
    await openStorage(page, store);
    await uploadFile(page, `open.${ext}`, 'an ordinary document');
    await page.goto(`/drive/files/edit?path=${encodeURIComponent(`${store}://open.${ext}`)}&mode=edit`);
    const f = await appFrame(page);
    expect(await base(f)).toBe('an ordinary document');
    await expect(lockOf(page)).toHaveCount(0);
  });
});
