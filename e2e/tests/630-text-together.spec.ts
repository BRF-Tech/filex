/**
 * 630 - a text edited by two people at once in filex's own editor
 * (components/TextTogether, docs/E2E-OFFICE.md → Texts), in real browsers
 * against a real server:
 *
 *   1. both write in one line: the same text on both screens, and Save puts
 *      it in the file, line ends as they were;
 *   2. two minutes without a connection: what both wrote meanwhile is in the
 *      text once it is back; a tab closed with something unsaved asks;
 *   3. an encrypted folder: the same, and nothing either page sent carries
 *      the text; the folder gets a new key while the file is open: the editor
 *      asks for the new password in place and nothing typed is lost;
 *   4. the same two, as two ACCOUNTS, in both kinds of folder;
 *   5. a tab that is closed with something unsaved: the editor says so while
 *      it is there, and the next opening has it, whether it had reached the
 *      server or not;
 *   6. a text of an encrypted folder in a tab of its own (/files/edit).
 */
import { test, expect, type APIRequestContext, type Browser, type Page, type Request, type WebSocketRoute } from '@playwright/test';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { ADMIN_EMAIL, ADMIN_PASSWORD, openSignedIn } from '../helpers/auth';
import { dropStorageByName, newAuthedRequest, seedLocalStorage, storageRoot } from '../helpers/seed';
import { readWebPrefs, restoreWebPrefs, setAccountViewMode, WEB_PREFS_URL } from '../helpers/prefs';
import { settled } from '../helpers/stable';

const PW = 'correct horse battery staple';
const PW2 = 'another horse battery staple';
const MARKER = '.filex-e2e.json';
const ADMIN = { email: ADMIN_EMAIL, password: ADMIN_PASSWORD };
const BORA = { email: 'text-together@example.test', password: 'text-together-pw-2027', name: 'Bora' };

test.describe.configure({ mode: 'serial' });

let api: APIRequestContext;
let store = '';
let mount = '';
let prefsBefore: Record<string, unknown> = {};

async function put(dir: string, name: string, body: Buffer) {
  const r = await api.post('/api/files/manager?action=upload', {
    multipart: { path: `${store}://${dir}`, 'file[]': { name, mimeType: 'application/octet-stream', buffer: body } },
  });
  expect(r.ok(), `upload ${name}: ${r.status()}`).toBe(true);
}
const onDisk = (p: string) => readFileSync(join(storageRoot(mount), p));

async function open(page: Page, folder: string, file: string, password = '', who = ADMIN) {
  const signedIn = await page.request.post('/api/auth/login', { data: { email: who.email, password: who.password } });
  expect(signedIn.ok(), `sign-in as ${who.email}`).toBe(true);
  await setAccountViewMode(page.request, 'list');
  await openSignedIn(page, `/drive/explore?storage=${encodeURIComponent(store)}`, who);
  await enter(page, folder, password);
  await (await settled(row(page, file))).dblclick();
  await ready(page);
}
async function ready(page: Page) {
  await expect(page.locator('.fe-together .view-lines')).toBeVisible({ timeout: 30_000 });
  await expect(page.getByTestId('together')).toHaveAttribute('data-phase', 'live');
}
function row(page: Page, name: string) {
  return page.locator('.fe-list__row[data-fe-path]').filter({ has: page.locator('.fe-list__name', { hasText: name }) }).first();
}
async function enter(page: Page, folder: string, password: string) {
  await (await settled(row(page, folder))).dblclick();
  if (!password) return;
  await unlock(page, password);
  await expect(page.locator('.fe-e2e-strip')).toBeVisible({ timeout: 20_000 });
}
async function unlock(page: Page, password: string) {
  const lock = page.locator('.fe-e2e-lock');
  await expect(lock).toBeVisible({ timeout: 20_000 });
  await lock.locator('input[type="password"]').fill(password);
  await lock.getByRole('button', { name: 'Unlock', exact: true }).click();
}
/** Everything a page sends: addresses and bodies. Playwright does not show a
 *  body that is a Blob or bytes: the page itself says it. */
async function listen(p: Page): Promise<() => Promise<string[]>> {
  const sent: Request[] = [];
  p.on('request', (r) => sent.push(r));
  await p.addInitScript(() => {
    const w = window as unknown as { __bodies: string[] };
    w.__bodies = [];
    const real = window.fetch;
    window.fetch = (input, init) => {
      const body = init?.body;
      if (body instanceof Blob || body instanceof ArrayBuffer || ArrayBuffer.isView(body)) {
        void new Response(body as BodyInit).text().then((t) => w.__bodies.push(t));
      }
      return real(input, init);
    };
  });
  return async () => {
    const bodies = await p.evaluate(() => (window as unknown as { __bodies: string[] }).__bodies);
    expect(bodies.length, 'what the page sent was seen').toBeGreaterThan(0);
    return [...bodies, ...sent.map((r) => `${decodeURIComponent(r.url())} ${r.postDataBuffer()?.toString('utf8') ?? ''}`)];
  };
}
/** A file of the encrypted folder as it lies on the storage, opened. */
async function opened(p: string, password: string): Promise<string> {
  const lib = await import('../../packages/core/src/lib/e2ecrypto');
  const key = await lib.unlockWithPassword(JSON.parse(onDisk(`Kasa/${MARKER}`).toString()), password);
  const raw = onDisk(p);
  const plain = await lib.decryptFile(key!, raw.buffer.slice(raw.byteOffset, raw.byteOffset + raw.length) as ArrayBuffer);
  return Buffer.from(plain).toString();
}
const content = (folder: string, file: string) =>
  folder === 'Kasa' ? opened(`Kasa/${file}`, PW) : Promise.resolve(onDisk(`${folder}/${file}`).toString());

/** The editor's lines, as they stand on screen. */
function text(page: Page): Promise<string> {
  return page.locator('.fe-together .view-line').evaluateAll((els) =>
    (els as HTMLElement[])
      .sort((a, b) => parseFloat(a.style.top) - parseFloat(b.style.top))
      .map((e) => (e.textContent ?? '').replace(/\u00a0/g, ' '))
      .join('\n'),
  );
}
async function typeAt(page: Page, where: 'start' | 'end', words: string) {
  await page.locator('.fe-together .view-lines').click();
  // The editor goes by the browser's name, and WebKit says Mac on every system:
  // Ctrl+Home is no key of the editor there, and moves the cursor of the box
  // it reads the keys from instead, so the next letter brings that box along.
  const mac = await page.evaluate(() => navigator.userAgent.includes('Macintosh'));
  if (mac) await page.keyboard.press(where === 'start' ? 'Meta+ArrowUp' : 'Meta+ArrowDown');
  else await page.keyboard.press(where === 'start' ? 'Control+Home' : 'Control+End');
  await page.keyboard.type(words, { delay: 25 });
}
async function other(browser: Browser): Promise<Page> {
  return (await browser.newContext()).newPage();
}
/** A connection that can be cut: requests of the session fail and its socket closes. */
async function cuttable(page: Page) {
  let cut = false;
  const socks = new Set<WebSocketRoute>();
  await page.route(/\/api\/files\/coedit\//, (r) => (cut ? r.abort('internetdisconnected') : r.continue()));
  await page.routeWebSocket(/\/api\/coedit\/ws/, (ws) => {
    if (cut) {
      void ws.close();
      return;
    }
    socks.add(ws);
    ws.connectToServer();
  });
  return {
    async off() {
      cut = true;
      for (const s of socks) await s.close();
      socks.clear();
    },
    on() {
      cut = false;
    },
  };
}

test.beforeAll(async ({ playwright, baseURL }, info) => {
  const tag = info.project.name.replace(/[^a-z]/g, '').slice(0, 8) || 'x';
  store = `e2e-630-${tag}-${Date.now()}`;
  mount = `/tmp/filex-${store}`;
  api = await newAuthedRequest(playwright, baseURL ?? '');
  await seedLocalStorage(api, store, mount, { rbac_enabled: true });
  // English on the account, for the buttons named below; restored at the end.
  prefsBefore = await readWebPrefs(api);
  expect((await api.put(WEB_PREFS_URL, { data: { prefs: { ...prefsBefore, locale: 'en' } } })).ok()).toBe(true);
  for (const name of ['Plain', 'Kasa']) {
    expect((await api.post('/api/files/manager?action=newfolder', { data: { path: `${store}://`, name } })).ok()).toBe(true);
  }
  await put('Plain', 'line.txt', Buffer.from('one two\r\nlast'));
  await put('Plain', 'cut.txt', Buffer.from('middle'));
  // A folder from before v0.31: a new password is a new folder key there.
  const legacy = await import('../../web/tests/fixtures/e2ecrypto-legacy-v0.30.1');
  const made = await legacy.createMarker(PW);
  for (const [name, body] of [['both.txt', 'one two'], ['closed.txt', 'middle'], ['page.txt', 'gizli sayfa']]) {
    await put('Plain', name, Buffer.from(body));
    await put('Kasa', name, Buffer.from(await legacy.encryptFile(made.kek, new TextEncoder().encode(body).buffer as ArrayBuffer)));
  }
  await api.post('/api/admin/users', { data: { email: BORA.email, password: BORA.password, display_name: BORA.name, role: 'user' } });
  const listed = (await (await api.get('/api/admin/users')).json()) as { id: number; email: string }[] | { users?: { id: number; email: string }[]; items?: { id: number; email: string }[] };
  const user = (Array.isArray(listed) ? listed : (listed.users ?? listed.items ?? [])).find((u) => u.email === BORA.email)!;
  const grant = await api.post('/api/files/permissions', { data: { path: `${store}://`, user_id: user.id, level: 'editor', is_dir: true } });
  expect(grant.ok(), `grant: ${grant.status()} ${await grant.text()}`).toBe(true);
  await put('Kasa', MARKER, Buffer.from(JSON.stringify(made.marker)));
  await put('Kasa', 'plan.txt', Buffer.from(await legacy.encryptFile(made.kek, new TextEncoder().encode('gizli plan').buffer as ArrayBuffer)));
});
test.afterAll(async () => {
  await restoreWebPrefs(api, prefsBefore);
  await dropStorageByName(api, store);
  await api.dispose();
});

test('two people write in one line: the same text, saved once with its line ends', async ({ page, browser }) => {
  test.setTimeout(120_000);
  const b = await other(browser);
  try {
    await open(page, 'Plain', 'line.txt');
    await open(b, 'Plain', 'line.txt');
    await Promise.all([typeAt(page, 'start', 'AAAA '), typeAt(b, 'start', 'BBBB ')]);
    await expect.poll(async () => (await text(page)) === (await text(b)) && (await text(page)).length).toBe('AAAA BBBB one two\nlast'.length);
    await expect(b.locator('.fe-code-editor__caret').first()).toBeAttached();
    const both = await text(page);
    await page.getByTestId('together-save').click();
    await expect.poll(() => onDisk('Plain/line.txt').toString()).toBe(both.replace('\n', '\r\n'));
    await expect(b.getByTestId('together-status')).toHaveText('Saved');
  } finally {
    await b.context().close();
  }
});

test('two minutes without a connection lose nothing, and a tab with something unsaved asks', async ({ page, browser }) => {
  test.setTimeout(300_000);
  const b = await other(browser);
  try {
    const line = await cuttable(page);
    await open(page, 'Plain', 'cut.txt');
    await open(b, 'Plain', 'cut.txt');
    await line.off();
    await typeAt(page, 'start', 'offline ');
    await typeAt(b, 'end', ' online');
    await expect(page.getByTestId('together-note')).toContainText('No connection', { timeout: 30_000 });
    await page.waitForTimeout(125_000);
    await typeAt(page, 'start', 'still ');

    // The browser's own question.
    const asked = page.waitForEvent('dialog');
    await page.close({ runBeforeUnload: true });
    const q = await asked;
    expect(q.type()).toBe('beforeunload');
    await q.dismiss();

    line.on();
    await expect.poll(() => text(page), { timeout: 60_000 }).toBe('still offline middle online');
    await expect.poll(() => text(b)).toBe('still offline middle online');
    await page.getByTestId('together-save').click();
    await expect.poll(() => onDisk('Plain/cut.txt').toString()).toBe('still offline middle online');
  } finally {
    await b.context().close();
  }
});

for (const [folder, password] of [['Plain', ''], ['Kasa', PW]] as const) {
  test(`two accounts write in one text: ${folder}`, async ({ page, browser }) => {
    test.setTimeout(180_000);
    const b = await other(browser);
    try {
      await open(page, folder, 'both.txt', password);
      await open(b, folder, 'both.txt', password, BORA);
      await expect(page.getByTestId('together-people')).toHaveAttribute('aria-label', /Bora/);
      await expect(b.getByTestId('together-people')).toHaveAttribute('aria-label', /Bora \(you\)/);
      await expect(b.locator('.fe-together__person')).toHaveCount(2);
      await Promise.all([typeAt(page, 'start', 'AAAA '), typeAt(b, 'end', ' BBBB')]);
      await expect.poll(() => text(page)).toBe('AAAA one two BBBB');
      await expect.poll(() => text(b)).toBe('AAAA one two BBBB');
      // The other account saves; both see it saved.
      await b.getByTestId('together-save').click();
      await expect(page.getByTestId('together-status')).toHaveText('Saved');
      expect(await content(folder, 'both.txt')).toBe('AAAA one two BBBB');
    } finally {
      await b.context().close();
    }
  });

  test(`a tab closed with something unsaved loses none of it: ${folder}`, async ({ page }) => {
    test.setTimeout(240_000);
    const tab = async () => {
      const p = await page.context().newPage();
      const line = await cuttable(p);
      await open(p, folder, 'closed.txt', password);
      return { p, line };
    };
    /** Closed as a person closes it, who is asked and goes. */
    const close = async (p: Page) => {
      const asked = p.waitForEvent('dialog');
      const gone = p.waitForEvent('close');
      await p.close({ runBeforeUnload: true });
      await (await asked).accept();
      await gone;
    };

    // It had reached the server; nobody saved it.
    const first = await tab();
    await typeAt(first.p, 'end', ' online');
    const status = first.p.getByTestId('together-status');
    await expect(status).toHaveText('Not saved yet');
    await expect(status).toHaveClass(/fe-together__unsaved/);
    await expect(first.p.locator('.fe-viewer__name--unsaved')).toBeVisible();
    await close(first.p);
    expect(await content(folder, 'closed.txt')).toBe('middle');

    // It had not: the connection is gone.
    const second = await tab();
    await expect.poll(() => text(second.p)).toBe('middle online');
    await expect(second.p.getByTestId('together-status')).toHaveText('Not saved yet');
    await second.line.off();
    await typeAt(second.p, 'start', 'offline ');
    await close(second.p);

    const third = await tab();
    await expect.poll(() => text(third.p), { timeout: 30_000 }).toBe('offline middle online');
    await expect(third.p.getByTestId('together-restored')).toBeVisible();
    await third.p.getByTestId('together-save').click();
    await expect(third.p.getByTestId('together-status')).toHaveText('Saved');
    await expect(third.p.locator('.fe-viewer__name--unsaved')).toHaveCount(0);
    expect(await content(folder, 'closed.txt')).toBe('offline middle online');
    await third.p.close();
  });
}

test('a text of an encrypted folder in a tab of its own is edited there, by two accounts', async ({ page, browser }) => {
  test.setTimeout(180_000);
  const b = await other(browser);
  const said = [await listen(page), await listen(b)];
  try {
    for (const [p, who] of [[page, ADMIN], [b, BORA]] as const) {
      await openSignedIn(p, `/drive/files/edit?path=${encodeURIComponent(`${store}://Kasa/page.txt`)}`, who);
      await unlock(p, PW);
      await ready(p);
    }
    await expect(page).toHaveTitle('page.txt');
    await typeAt(page, 'end', ' zebra');
    await expect(page).toHaveTitle('\u25CF page.txt');
    await expect.poll(() => text(b)).toBe('gizli sayfa zebra');
    await typeAt(b, 'start', 'otter ');
    await expect.poll(() => text(page)).toBe('otter gizli sayfa zebra');
    await b.getByTestId('together-save').click();
    await expect(page).toHaveTitle('page.txt');
    expect(onDisk('Kasa/page.txt').toString('latin1')).not.toContain('zebra');
    expect(await opened('Kasa/page.txt', PW)).toBe('otter gizli sayfa zebra');
    for (const all of said) for (const x of await all()) expect(x).not.toMatch(/gizli sayfa|zebra|otter/);

    await b.close();
    await page.reload();
    await unlock(page, PW);
    await ready(page);
    await expect.poll(() => text(page)).toBe('otter gizli sayfa zebra');
  } finally {
    await b.context().close();
  }
});

test('an encrypted folder: nothing readable leaves the page, and a new folder key does not stop the editing', async ({ page, browser }) => {
  test.setTimeout(240_000);
  const b = await other(browser);
  const c = await other(browser);
  const said = [await listen(page), await listen(b)];
  try {
    await open(page, 'Kasa', 'plan.txt', PW);
    await open(b, 'Kasa', 'plan.txt', PW);
    await typeAt(page, 'end', ' zebra');
    await expect.poll(() => text(b)).toBe('gizli plan zebra');

    // Somebody else changes the password: this folder gets a new key.
    await openSignedIn(c, `/drive/explore?storage=${encodeURIComponent(store)}`);
    await enter(c, 'Kasa', PW);
    await c.getByTestId('e2e-settings-open').click();
    await c.getByTestId('e2e-password-open').click();
    await c.getByTestId('e2e-password-current').fill(PW);
    await c.getByTestId('e2e-password-new').fill(PW2);
    await c.getByTestId('e2e-password-new2').fill(PW2);
    await c.getByTestId('e2e-password-ack').check();
    await c.getByTestId('e2e-password-submit').click();

    // Asked in place; what is typed before the answer is kept.
    const ask = (p: Page) => p.getByTestId('together-need-key');
    await expect(ask(page)).toBeVisible({ timeout: 60_000 });
    await expect(ask(b)).toBeVisible({ timeout: 60_000 });
    await typeAt(page, 'start', 'lynx ');
    for (const p of [page, b]) {
      await ask(p).locator('input').fill(PW2);
      await ask(p).getByRole('button', { name: 'Continue' }).click();
      await expect(p.getByTestId('together')).toHaveAttribute('data-phase', 'live', { timeout: 60_000 });
    }
    await expect.poll(() => text(b), { timeout: 30_000 }).toBe('lynx gizli plan zebra');
    await typeAt(b, 'end', ' otter');
    await expect.poll(() => text(page)).toBe('lynx gizli plan zebra otter');
    await page.getByTestId('together-save').click();
    await expect(page.getByTestId('together-status')).toHaveText('Saved');

    // The file: sealed, and the new password opens it.
    expect(onDisk('Kasa/plan.txt').toString('latin1')).not.toContain('zebra');
    expect(await opened('Kasa/plan.txt', PW2)).toBe('lynx gizli plan zebra otter');
    for (const all of said) for (const x of await all()) expect(x).not.toMatch(/gizli plan|zebra|lynx|otter/);
  } finally {
    await b.context().close();
    await c.context().close();
  }
});
