/**
 * A host that uploads files itself (task #555): the web component in a page
 * of its own with `config.startUpload`, as a phone app mounts it.
 *
 * Red before: the explorer never asked, so Upload always opened the browser's
 * picker and sent the files from the page, which stops with the app.
 */
import fs from 'node:fs';
import path from 'node:path';
import { test, expect, type Page } from '@playwright/test';
import { loginAs } from '../helpers/auth';
import { setAccountViewMode } from '../helpers/prefs';
import { dropStorageByName, newAuthedRequest, seedLocalStorage, storageRoot } from '../helpers/seed';
import { bootVaultInstance } from '../helpers/vaultInstance';

const STORE = `e2e-hostup-${Date.now()}`;
const MOUNT = `/tmp/filex-${STORE}`;

test.beforeAll(async ({ request }) => {
  const root = storageRoot(MOUNT);
  fs.mkdirSync(path.join(root, 'Reports'), { recursive: true });
  fs.writeFileSync(path.join(root, 'note.txt'), 'note\n');
  // An encrypted folder, as the server knows one: by its key file.
  fs.mkdirSync(path.join(root, 'Secret'));
  fs.writeFileSync(path.join(root, 'Secret', '.filex-e2e.json'), '{}');
  // And one two down, in a folder nobody opens here.
  fs.mkdirSync(path.join(root, 'Team', 'sub'), { recursive: true });
  fs.writeFileSync(path.join(root, 'Team', 'sub', '.filex-e2e.json'), '{}');
  await seedLocalStorage(request, STORE, MOUNT);
});
test.afterAll(async ({ request }) => {
  await dropStorageByName(request, STORE);
});

/** What the page's hook was told, and the report it was given. */
interface HostWindow {
  asked: Array<{ path: string; files: Array<{ name: string; folder: string }> | null; folders: string[] }>;
  report: { file(s: Record<string, unknown>): void; done(): void } | null;
  stopped: number;
}

/** `takes`: which of the two questions the host says yes to. */
async function mount(page: Page, takes: 'pick' | 'files' | 'none' | 'throws' | 'no-hook', theme = 'light', locale = 'en', at: { store?: string; shows?: string; nav?: boolean } = {}) {
  const { store = STORE, shows = 'Reports', nav = true } = at;
  await page.route('**/e2e-host-555', (route) =>
    route.fulfill({
      contentType: 'text/html',
      body: `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<style>html,body,#slot{margin:0;height:100%}</style></head>
<body><div id="slot"></div><script type="module" src="/embed.js"></script></body></html>`,
    }),
  );
  await page.goto('/e2e-host-555');
  await page.evaluate(
    ({ takes, config }) => {
      localStorage.setItem('filex.tourDone', '1');
      // What this browser asked for outranks an embed's `config.locale`.
      window.dispatchEvent(new CustomEvent('filex:embed-locale', { detail: String(config.locale) }));
      const w = window as unknown as HostWindow;
      Object.assign(w, { asked: [], report: null, stopped: 0 });
      const startUpload = (
        u: { path: string; files: Array<{ file: File; folder: string }> | null; folders: string[] },
        report: HostWindow['report'],
      ) => {
        w.asked.push({ path: u.path, files: u.files && u.files.map((f) => ({ name: f.file.name, folder: f.folder })), folders: u.folders });
        if (takes === 'throws') throw new Error('the plugin is missing');
        const mine = takes === (u.files ? 'files' : 'pick');
        if (mine) w.report = report;
        return mine;
      };
      const el = document.createElement('filex-explorer') as HTMLElement & { config?: unknown };
      el.style.cssText = 'display:block;height:100%';
      el.config = {
        apiBase: location.origin,
        auth: { kind: 'none' },
        pathPersist: 'none',
        fill: true,
        ...config,
        ...(takes === 'no-hook' ? {} : { startUpload }),
      };
      document.querySelector('#slot')!.append(el);
    },
    { takes, config: { theme, locale, sideNav: nav, ...(store ? { defaultAdapter: store, initialPath: `${store}://` } : {}) } },
  );
  await expect(page.locator('#slot').getByText(shows, { exact: true }).first()).toBeVisible({ timeout: 15_000 });
}

const asked = (page: Page) => page.evaluate(() => (window as unknown as HostWindow).asked);
/** New, then its Upload: the click a file picker may open from. */
async function pressUpload(page: Page) {
  await page.getByTestId('sidenav-new').click();
  await page.getByRole('menuitem', { name: 'Upload files', exact: true }).click();
}

async function drop(page: Page, name: string) {
  await page.evaluate((name) => {
    const dt = new DataTransfer();
    dt.items.add(new File(['dropped'], name, { type: 'text/plain' }));
    document.querySelector('#slot .fe')!.dispatchEvent(new DragEvent('drop', { dataTransfer: dt, bubbles: true, cancelable: true }));
  }, name);
}

/** A folder dropped from the desktop, as the browser hands it over (246). */
async function dropFolder(page: Page, name: string) {
  await page.evaluate((name) => {
    type Entry = Record<string, unknown>;
    const later = (fn: () => void) => setTimeout(fn, 0);
    const file = (n: string): Entry => ({
      isFile: true, isDirectory: false, name: n,
      file: (ok: (f: File) => void) => later(() => ok(new File([n], n, { type: 'text/plain' }))),
    });
    const dir = (n: string, kids: Entry[]): Entry => ({
      isFile: false, isDirectory: true, name: n,
      createReader: () => {
        let given = false;
        return { readEntries: (ok: (e: Entry[]) => void) => later(() => { ok(given ? [] : kids); given = true; }) };
      },
    });
    const tree = dir(name, [file('a.txt'), dir('sub', [file('b.txt')]), dir('empty', [])]);
    const asFile = new File([], name);
    const item = { kind: 'file', type: '', getAsFile: () => asFile, webkitGetAsEntry: () => tree };
    const dt = { types: ['Files'], items: [item], files: [asFile], dropEffect: 'copy', effectAllowed: 'all' };
    const ev = new Event('drop', { bubbles: true, cancelable: true });
    Object.defineProperty(ev, 'dataTransfer', { value: dt });
    document.querySelector('#slot .fe')!.dispatchEvent(ev);
  }, name);
}

const open = (page: Page, folder: string) => page.locator('#slot').getByText(folder, { exact: true }).first().dblclick();

test('Upload goes to a host with a picker of its own, and its progress is drawn', async ({ page }) => {
  await loginAs(page);
  await mount(page, 'pick');
  let chooser = false;
  page.on('filechooser', () => (chooser = true));
  await pressUpload(page);
  expect(await asked(page)).toEqual([{ path: `${STORE}://`, files: null, folders: [] }]);

  await page.evaluate(() => {
    const w = window as unknown as HostWindow;
    w.report!.file({ id: 1, name: 'from-host.mp4', size: 200, sent: 80, cancel: () => w.stopped++ });
  });
  const badge = page.locator('.fe-opc');
  await expect(badge).toContainText('40%');
  await badge.locator('button').first().click();
  // The panel is the account's: what other tests queued is listed in it too.
  await expect(page.locator('.fe-opc__item', { hasText: 'from-host.mp4' })).toHaveCount(1);
  expect(chooser, 'the browser’s picker stays shut').toBe(false);

  // The host finished: the file is there, and the listing says so.
  const sent = await page.request.post('/api/files/manager?action=upload', {
    multipart: { path: `${STORE}://`, 'file[]': { name: 'from-host.mp4', mimeType: 'video/mp4', buffer: Buffer.alloc(200) } },
  });
  expect(sent.ok()).toBeTruthy();
  await page.evaluate(() => {
    const r = (window as unknown as HostWindow).report!;
    r.file({ id: 1, name: 'from-host.mp4', size: 200, sent: 200, status: 'done' });
    r.done();
  });
  await expect(page.locator('.fe-list, .fe__body').first()).toContainText('from-host.mp4', { timeout: 15_000 });
});

test('a drop goes to the host with its files, and nothing is sent from the page', async ({ page }) => {
  await loginAs(page);
  await mount(page, 'files');
  const sent: string[] = [];
  page.on('request', (r) => {
    if (r.method() !== 'GET' && /upload/.test(r.url())) sent.push(r.url());
  });
  await drop(page, 'dropped-to-host.txt');
  await expect.poll(() => asked(page)).toEqual([
    { path: `${STORE}://`, files: [{ name: 'dropped-to-host.txt', folder: '' }], folders: [] },
  ]);
  await page.waitForTimeout(500);
  expect(sent).toEqual([]);
  expect(fs.existsSync(path.join(storageRoot(MOUNT), 'dropped-to-host.txt'))).toBe(false);
});

test('a dropped folder goes to the host with every folder in it, the empty one included', async ({ page }) => {
  await loginAs(page);
  await mount(page, 'files');
  await dropFolder(page, 'Album');
  await expect.poll(() => asked(page)).toEqual([
    {
      path: `${STORE}://`,
      files: [{ name: 'a.txt', folder: 'Album' }, { name: 'b.txt', folder: 'Album/sub' }],
      folders: ['Album', 'Album/sub', 'Album/empty'],
    },
  ]);
  await page.waitForTimeout(500);
  expect(fs.existsSync(path.join(storageRoot(MOUNT), 'Album'))).toBe(false);
});

test('nothing that lands in an encrypted folder is offered to the host', async ({ page }) => {
  await loginAs(page);
  await mount(page, 'files');
  // A plain folder is on screen, and the dropped tree meets the encrypted one.
  await dropFolder(page, 'Secret');
  await page.waitForTimeout(1500);
  expect(await asked(page)).toEqual([]);
  await dropFolder(page, 'Team');
  await page.waitForTimeout(1500);
  expect(await asked(page)).toEqual([]);
  // In the encrypted folder itself.
  await open(page, 'Secret');
  await expect(page.locator('#slot').getByText('Reports', { exact: true })).toHaveCount(0);
  await drop(page, 'plain.txt');
  await page.waitForTimeout(500);
  expect(await asked(page)).toEqual([]);
});

test('a dead link after a locked folder: Upload there is not the host’s', async ({ page }) => {
  await loginAs(page);
  await mount(page, 'pick');
  await open(page, 'Secret');
  await expect(page.locator('#slot .fe-e2e-lock')).toBeVisible({ timeout: 15_000 });
  // The way back up answers that the folder is not there.
  await page.route((url) => url.searchParams.get('action') === 'index' && !/Secret/.test(url.searchParams.get('path') ?? ''), (route) =>
    route.fulfill({ status: 404, json: { error: 'not found' } }),
  );
  const up = page.locator('#slot .fe-breadcrumb').getByText(STORE, { exact: true });
  await ((await up.count()) > 0 ? up.first() : page.getByTestId('breadcrumb-home')).click();
  await expect(page.locator('#slot .fe-state__path')).toBeVisible({ timeout: 15_000 });
  // The browser's own picker, and what is picked asks the server first.
  const [chooser] = await Promise.all([page.waitForEvent('filechooser'), pressUpload(page)]);
  await chooser.setFiles({ name: 'plain.txt', mimeType: 'text/plain', buffer: Buffer.from('plain') });
  await page.waitForTimeout(1500);
  expect(await asked(page)).toEqual([]);
  expect(fs.existsSync(path.join(storageRoot(MOUNT), 'Secret', 'plain.txt'))).toBe(false);
});

test('search results do not say what kind of folder it is: the host is not asked before the server is', async ({ page }) => {
  await loginAs(page);
  await mount(page, 'files');
  // A search answer that names the level held there, as another server's may.
  await page.route((url) => url.searchParams.get('action') === 'search', async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...(await res.json()), perm: 'owner' } });
  });
  const search = async () => {
    const answered = page.waitForResponse((r) => new URL(r.url()).searchParams.get('action') === 'search', { timeout: 15_000 });
    const field = page.locator('#slot [data-testid="drive-search"] input').first();
    await field.fill('zzz');
    await field.press('Enter');
    await answered;
    await page.waitForTimeout(1000);
  };
  await open(page, 'Reports');
  await page.waitForTimeout(1000);
  await search();
  await drop(page, 'plain.txt');
  await expect.poll(() => asked(page), { timeout: 10_000 }).toHaveLength(1);

  await mount(page, 'files');
  await open(page, 'Secret');
  await expect(page.locator('#slot .fe-e2e-lock')).toBeVisible({ timeout: 15_000 });
  await search();
  await drop(page, 'plain.txt');
  await page.waitForTimeout(2000);
  expect(await asked(page)).toEqual([]);
});

test('a tree that lands in a vault is not offered to the host', async ({ browser, playwright }) => {
  test.setTimeout(180_000);
  const bin = process.env.E2E_FILEX_BIN ?? '';
  test.skip(!bin || !fs.existsSync(bin), 'no binary to boot a vault installation with (E2E_FILEX_BIN)');
  const store = `${STORE}-vault`;
  const inst = await bootVaultInstance(bin);
  const api = await newAuthedRequest(playwright, inst.base);
  const ctx = await browser.newContext({ baseURL: inst.base, viewport: { width: 1280, height: 860 } });
  try {
    await seedLocalStorage(api, store, `/tmp/filex-${store}`);
    expect((await api.put('/api/me/prefs?surface=web', { data: { prefs: { locale: 'en' } } })).ok()).toBe(true);
    const maker = await ctx.newPage();
    await maker.addInitScript(() => localStorage.setItem('filex.tourDone', '1'));
    await loginAs(maker);
    await setAccountViewMode(maker.request, 'list');
    await maker.goto(`/drive/explore?storage=${encodeURIComponent(store)}`);
    await maker.getByTestId('sidenav-new').first().click();
    await maker.locator('.fe-ctx__item', { has: maker.locator('.fe-ctx__label', { hasText: /^New folder$/ }) }).first().click();
    await maker.getByText('Create encrypted folder…', { exact: true }).click();
    const dialog = maker.locator('.fe-modal__card').filter({ has: maker.getByTestId('e2e-create-names') });
    await dialog.locator('input[type="text"]').first().fill('Deep');
    for (const i of [0, 1]) await dialog.locator('input[type="password"]').nth(i).fill('correct horse battery staple');
    await dialog.getByTestId('e2e-level-vault').check();
    await dialog.getByTestId('e2e-create-ack').check();
    await dialog.getByRole('button', { name: 'Create encrypted folder', exact: true }).click();
    await maker.locator('.fe-e2e-rk .fe-e2e-ack input[type="checkbox"]').check({ timeout: 30_000 });
    await maker.getByRole('button', { name: 'Done', exact: true }).click();
    await expect.poll(() => fs.existsSync(path.join(storageRoot(`/tmp/filex-${store}`), 'Deep', '.filex-e2e.json'))).toBe(true);
    await maker.close();

    // A page that never opened the vault: the listing is what says it is one.
    // Signed in already: the two pages share their cookies.
    const page = await ctx.newPage();
    await mount(page, 'files', 'light', 'en', { store, shows: 'Deep' });
    await dropFolder(page, 'Deep');
    await page.waitForTimeout(1500);
    expect(await asked(page)).toEqual([]);
    // The hook is alive: a tree that meets nothing encrypted is offered.
    await dropFolder(page, 'Plain');
    await expect.poll(async () => (await asked(page)).length).toBe(1);
  } finally {
    await ctx.close().catch(() => undefined);
    await api.dispose();
    await inst.stop();
  }
});

test('nothing is offered to the host in the trash or on the list of drives', async ({ page, request }) => {
  const second = `${STORE}-b`;
  await seedLocalStorage(request, second, `/tmp/filex-${second}`);
  try {
    await loginAs(page);
    await mount(page, 'files', 'light', 'en', { store: '', shows: second });
    await drop(page, 'nowhere.txt');
    await page.waitForTimeout(500);
    expect(await asked(page)).toEqual([]);
    await mount(page, 'files', 'light', 'en', { nav: false });
    // The trash is a row of the listing where no navigation offers it.
    await page.locator('#slot').locator('[data-fe-path$=".trash"]').first().dblclick();
    await expect(page.locator('#slot').getByText('Reports', { exact: true })).toHaveCount(0);
    await drop(page, 'binned.txt');
    await page.waitForTimeout(500);
    expect(await asked(page)).toEqual([]);
  } finally {
    await dropStorageByName(request, second);
  }
});

test('a hook that throws leaves the upload to the explorer', async ({ page }) => {
  await loginAs(page);
  await mount(page, 'throws');
  const [chooser] = await Promise.all([page.waitForEvent('filechooser'), pressUpload(page)]);
  await chooser.setFiles({ name: 'after-throw.txt', mimeType: 'text/plain', buffer: Buffer.from('picked') });
  await expect(page.locator('#slot').getByText('after-throw.txt').first()).toBeVisible({ timeout: 15_000 });
  expect(await asked(page)).toHaveLength(2);
});

test('browsing on while the host uploads: the row goes on, and the folder on screen stays', async ({ page }) => {
  await loginAs(page);
  await mount(page, 'pick');
  await pressUpload(page);
  const report = (sent: number, status: string) =>
    page.evaluate(({ sent, status }) => (window as unknown as HostWindow).report!.file({ id: 1, name: 'long.mp4', size: 200, sent, status }), { sent, status });
  await report(80, 'uploading');
  await open(page, 'Reports');
  await expect(page.locator('#slot').getByText('note.txt', { exact: true })).toHaveCount(0);
  await report(120, 'uploading');
  await expect(page.locator('.fe-opc')).toContainText('60%');
  await report(200, 'done');
  await page.evaluate(() => (window as unknown as HostWindow).report!.done());
  await page.waitForTimeout(1000);
  await expect(page.locator('#slot').getByText('note.txt', { exact: true })).toHaveCount(0);
});

for (const takes of ['none', 'no-hook'] as const) {
  test(`the explorer uploads as before: ${takes}`, async ({ page }) => {
    await loginAs(page);
    await mount(page, takes);
    const name = `picked-${takes}.txt`;
    const [chooser] = await Promise.all([page.waitForEvent('filechooser'), pressUpload(page)]);
    await chooser.setFiles({ name, mimeType: 'text/plain', buffer: Buffer.from('picked') });
    await expect(page.locator('#slot').getByText(name).first()).toBeVisible({ timeout: 15_000 });
    await drop(page, `dropped-${takes}.txt`);
    await expect(page.locator('#slot').getByText(`dropped-${takes}.txt`).first()).toBeVisible({ timeout: 15_000 });
    // Asked at both moments of the pick, and for the drop.
    if (takes === 'none') expect((await asked(page)).map((a) => a.files?.[0].name ?? null)).toEqual([null, name, 'dropped-none.txt']);
  });
}

for (const theme of ['light', 'dark']) {
  test(`the host’s rows on a phone, ${theme}`, async ({ page }, testInfo) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await loginAs(page);
    await mount(page, 'pick', theme, 'tr');
    await page.locator('.fe-fab, [aria-label="Yükle"]').last().click();
    await page.evaluate(() => {
      const w = window as unknown as HostWindow;
      w.report!.file({ id: 1, name: 'Tatil videosu.mp4', size: 90_000_000, sent: 36_000_000, cancel: () => w.stopped++ });
      w.report!.file({ id: 2, name: 'Rapor.pdf', size: 1000, status: 'waiting' });
      w.report!.file({ id: 3, name: 'Arşiv.zip', size: 1000, status: 'error', error: 'Depolama kotası dolu.' });
    });
    await page.locator('.fe-opc button').first().click();
    for (const name of ['Tatil videosu.mp4', 'Rapor.pdf', 'Arşiv.zip']) {
      await expect(page.locator('.fe-opc__item', { hasText: name })).toHaveCount(1);
    }
    await expect(page.locator('.fe-opc__panel')).toContainText('Depolama kotası dolu.');
    const file = testInfo.outputPath(`host-upload-${theme}.png`);
    await page.waitForTimeout(400); // the panel fades in
    await page.screenshot({ path: file });
    await testInfo.attach('host-upload', { path: file, contentType: 'image/png' });
    await page.locator('.fe-opc__item', { hasText: 'Tatil videosu.mp4' }).locator('.fe-opc__act, .fe-opc__x').first().click();
    expect(await page.evaluate(() => (window as unknown as HostWindow).stopped)).toBe(1);
  });
}
