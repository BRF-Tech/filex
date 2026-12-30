/**
 * 580 - a folder dropped from the computer is encrypted by where it LANDS.
 *
 * A dropped folder merges with the folder of that name that is there already,
 * so one tree can land in folders of different kinds. What is read here is the
 * storage's own disk.
 */
import fs from 'node:fs';
import path from 'node:path';
import { test, expect, type Page } from '@playwright/test';
import { loginAs } from '../helpers/auth';
import { setAccountViewMode } from '../helpers/prefs';
import { dropStorageByName, newAuthedRequest, seedLocalStorage, storageRoot } from '../helpers/seed';
import { settled } from '../helpers/stable';
import { bootVaultInstance } from '../helpers/vaultInstance';

const STORE = `e2e-dest-${Date.now()}`;
const MOUNT = `/tmp/filex-${STORE}`;
const PW = 'correct horse battery staple';
const MAGIC = 'filexe2e';
const WORDS = 'plain words nobody but the person may read';

test.use({ viewport: { width: 1280, height: 860 }, locale: 'en-US' });

/** Every file below `rel` on the disk with its bytes, folders as `name/`. */
function disk(rel: string, mount = MOUNT): Record<string, string> {
  const out: Record<string, string> = {};
  const walk = (dir: string, prefix: string) => {
    for (const e of fs.readdirSync(dir, { withFileTypes: true })) {
      if (e.name === '.filex-e2e.json' || e.name === '.keepdir') continue;
      if (e.isDirectory()) {
        out[`${prefix}${e.name}/`] = '';
        walk(path.join(dir, e.name), `${prefix}${e.name}/`);
      } else out[`${prefix}${e.name}`] = fs.readFileSync(path.join(dir, e.name)).toString('latin1');
    }
  };
  const top = path.join(storageRoot(mount), rel);
  if (fs.existsSync(top)) walk(top, '');
  return out;
}

/** `name` arrives in `rel`, and what arrived is ciphertext. */
async function sealed(rel: string, name: string) {
  await expect.poll(() => disk(rel)[name] ?? '', { timeout: 20_000 }).not.toBe('');
  const bytes = disk(rel)[name];
  expect(bytes.startsWith(MAGIC), `${name} is ciphertext`).toBe(true);
  expect(bytes).not.toContain(WORDS);
}

type Tree = { [name: string]: string | Tree };

/** Drop `name`: a folder holding `tree`, as the browser hands one over (246),
 *  or a file of that text. */
async function drop(page: Page, name: string, tree: string | Tree) {
  await page.evaluate(
    ({ name, tree }) => {
      type Entry = Record<string, unknown>;
      type T = { [n: string]: string | T };
      const later = (fn: () => void) => setTimeout(fn, 0);
      const entry = (n: string, what: string | T): Entry => {
        if (typeof what === 'string') {
          return { isFile: true, isDirectory: false, name: n, file: (ok: (f: File) => void) => later(() => ok(new File([what], n, { type: 'text/plain' }))) };
        }
        const kids = Object.entries(what).map(([k, v]) => entry(k, v));
        return {
          isFile: false,
          isDirectory: true,
          name: n,
          createReader: () => {
            let given = false;
            return { readEntries: (ok: (e: Entry[]) => void) => later(() => { ok(given ? [] : kids); given = true; }) };
          },
        };
      };
      const top = entry(name, tree);
      const asFile = new File(typeof tree === 'string' ? [tree] : [], name);
      const item = { kind: 'file', type: '', getAsFile: () => asFile, webkitGetAsEntry: () => top };
      const dt = { types: ['Files'], items: [item], files: [asFile], dropEffect: 'copy', effectAllowed: 'all' };
      const ev = new Event('drop', { bubbles: true, cancelable: true });
      Object.defineProperty(ev, 'dataTransfer', { value: dt });
      document.querySelector('.fe')!.dispatchEvent(ev);
    },
    { name, tree },
  );
}

const row = (page: Page, name: string) =>
  page
    .locator('.fe-list__row[data-fe-path]')
    .filter({ has: page.locator('.fe-list__name', { hasText: new RegExp(`^${name}$`) }) })
    .first();

async function openStorage(page: Page, store = STORE) {
  await page.addInitScript(() => localStorage.setItem('filex.tourDone', '1'));
  await loginAs(page);
  expect((await page.request.put('/api/me/prefs?surface=web', { data: { prefs: { locale: 'en' } } })).ok()).toBe(true);
  await setAccountViewMode(page.request, 'list');
  await page.goto(`/drive/explore?storage=${encodeURIComponent(store)}`);
  await expect(page.getByTestId('sidenav-new').first()).toBeVisible({ timeout: 30_000 });
}

async function openFolder(page: Page, name: string) {
  const target = await settled(row(page, name));
  await target.dblclick();
  await target.dispose();
  await expect(row(page, name)).toBeHidden({ timeout: 15_000 });
  await page.waitForTimeout(700);
}

async function createEncrypted(page: Page, name: string, level: 'content' | 'names' | 'vault') {
  await page.getByTestId('sidenav-new').first().click();
  await page.locator('.fe-ctx__item', { has: page.locator('.fe-ctx__label', { hasText: /^New folder$/ }) }).first().click();
  await page.getByText('Create encrypted folder…', { exact: true }).click();
  const dialog = page.locator('.fe-modal__card').filter({ has: page.getByTestId('e2e-create-names') });
  await dialog.locator('input[type="text"]').first().fill(name);
  for (const i of [0, 1]) await dialog.locator('input[type="password"]').nth(i).fill(PW);
  await dialog.getByTestId(`e2e-level-${level}`).check();
  await dialog.getByTestId('e2e-create-ack').check();
  await dialog.getByRole('button', { name: 'Create encrypted folder', exact: true }).click();
  await page.locator('.fe-e2e-rk .fe-e2e-ack input[type="checkbox"]').check({ timeout: 30_000 });
  await page.getByRole('button', { name: 'Done', exact: true }).click();
  await expect(row(page, name)).toBeVisible({ timeout: 15_000 });
}

async function unlock(page: Page) {
  const lock = page.locator('.fe-e2e-lock');
  await lock.locator('input[type="password"]').fill(PW);
  await lock.getByRole('button', { name: 'Unlock', exact: true }).click();
  await expect(page.locator('.fe-e2e-strip')).toBeVisible({ timeout: 20_000 });
}

/**
 * Search the folder on screen by name. A search answer carries neither the
 * folder it is in nor, from this server, the level held there, which turns a
 * drop away before anybody asks where it lands. `level` names it, as another
 * server's answer may.
 */
async function search(page: Page, words: string, level: boolean) {
  const asked = (url: URL) => url.searchParams.get('action') === 'search';
  if (level) {
    await page.route(asked, async (route) => {
      // A search asked again as the test ends is gone before its body is read.
      const res = await route.fetch().catch(() => null);
      const body = await res?.json().catch(() => null);
      if (res && body) await route.fulfill({ response: res, json: { ...body, perm: 'owner' } });
      else await route.abort().catch(() => undefined);
    });
  }
  const answered = page.waitForResponse((r) => asked(new URL(r.url())), { timeout: 15_000 });
  const field = page.locator('[data-testid="drive-search"] input').first();
  await field.fill(words);
  await field.press('Enter');
  await answered;
  await page.waitForTimeout(1000);
}

/** The same through the contents: the explorer puts that answer together. */
async function searchContents(page: Page, words: string) {
  await page.getByTestId('drive-search-advanced').first().click();
  await page.getByTestId('advsearch-query').fill(words);
  await page.getByTestId('advsearch-scope-content').click();
  await page.getByTestId('advsearch-submit').click();
  await page.waitForTimeout(1500);
}

const ALBUM: Tree = { 'a.txt': WORDS, sub: { 'b.txt': WORDS }, empty: {} };

test.describe('where a dropped folder lands', () => {
  test.beforeAll(async ({ request, browser }) => {
    test.setTimeout(120_000);
    for (const name of ['Team', 'Later']) fs.mkdirSync(path.join(storageRoot(MOUNT), name), { recursive: true });
    await seedLocalStorage(request, STORE, MOUNT);
    const ctx = await browser.newContext({ viewport: { width: 1280, height: 860 } });
    const page = await ctx.newPage();
    await openStorage(page);
    await createEncrypted(page, 'Secret', 'names');
    await openFolder(page, 'Team');
    await createEncrypted(page, 'Deep', 'content');
    await ctx.close();
  });
  test.afterAll(async ({ request }) => {
    await dropStorageByName(request, STORE);
  });

  test('locked: nothing is sent, and the person is told', async ({ page }) => {
    await openStorage(page);
    await expect(row(page, 'Secret')).toBeVisible();
    await drop(page, 'Secret', ALBUM);
    await expect.soft(page.getByText('“Secret” is an encrypted folder and it is locked.', { exact: false })).toBeVisible({ timeout: 8_000 });
    if (process.env.E2E_SHOTS) {
      for (const colorScheme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme });
        await page.screenshot({ path: path.join(process.env.E2E_SHOTS, `580-locked-${colorScheme}.png`) });
      }
    }
    await page.waitForTimeout(1000);
    expect(disk('Secret')).toEqual({});
  });

  test('locked, with a search on screen: nothing is sent', async ({ page }) => {
    await openStorage(page);
    await openFolder(page, 'Team');
    await openFolder(page, 'Deep');
    await expect(page.locator('.fe-e2e-lock')).toBeVisible();
    await search(page, 'zzz', true);
    await drop(page, 'searched.txt', WORDS);
    await expect.soft(page.getByText('Unlock the folder first')).toBeVisible({ timeout: 8_000 });
    await page.waitForTimeout(1000);
    expect(disk('Team/Deep')).toEqual({});
  });

  for (const scope of ['name', 'contents'] as const) {
    test(`a search by ${scope} as this server answers it: nothing readable is sent`, async ({ page }) => {
      await openStorage(page);
      await openFolder(page, 'Team');
      await openFolder(page, 'Deep');
      await unlock(page);
      if (scope === 'name') await search(page, 'zzz', false);
      else await searchContents(page, 'zzz');
      await drop(page, `as-answered-${scope}.txt`, WORDS);
      await sealed('Team/Deep', `as-answered-${scope}.txt`);
    });
  }

  test('picked with a search on screen: encrypted like any other', async ({ page }) => {
    await openStorage(page);
    await openFolder(page, 'Team');
    await openFolder(page, 'Deep');
    await unlock(page);
    await search(page, 'zzz', true);
    await page.locator('input[type="file"]').first().setInputFiles({ name: 'picked.txt', mimeType: 'text/plain', buffer: Buffer.from(WORDS) });
    await sealed('Team/Deep', 'picked.txt');
  });

  test('handed over by the page the explorer is in', async ({ page }) => {
    await loginAs(page);
    await page.route('**/e2e-host-580', (route) =>
      route.fulfill({ contentType: 'text/html', body: '<!doctype html><meta charset="utf-8"><body style="margin:0"><script type="module" src="/embed.js"></script></body>' }),
    );
    await page.goto('/e2e-host-580');
    await page.evaluate((at) => {
      localStorage.setItem('filex.tourDone', '1');
      const el = document.createElement('filex-explorer') as HTMLElement & { config?: unknown };
      el.style.cssText = 'display:block;height:800px';
      el.config = { apiBase: location.origin, auth: { kind: 'none' }, pathPersist: 'none', locale: 'en', initialPath: at };
      document.body.append(el);
    }, `${STORE}://Team/Deep`);
    const hand = (name: string) =>
      page.evaluate(
        ({ name, text }) => {
          type Host = HTMLElement & { uploadFiles: (f: File[], path?: string) => Promise<boolean> };
          return (document.querySelector('filex-explorer') as Host).uploadFiles([new File([text], name, { type: 'text/plain' })]);
        },
        { name, text: WORDS },
      );
    await expect(page.locator('.fe-e2e-lock')).toBeVisible({ timeout: 20_000 });
    const before = disk('Team/Deep');
    expect(await hand('handed-locked.txt')).toBe(false);
    await page.waitForTimeout(1000);
    expect(disk('Team/Deep')).toEqual(before);
    await unlock(page);
    expect(await hand('handed.txt')).toBe(true);
    await sealed('Team/Deep', 'handed.txt');
  });

  test('deeper down, never opened here: the rest of the tree arrives, nothing goes into the encrypted folder', async ({ page }) => {
    await openStorage(page);
    await expect(row(page, 'Team')).toBeVisible();
    const before = disk('Team/Deep');
    await drop(page, 'Team', { 'plain.txt': 'for the team', Deep: ALBUM });
    await expect.poll(() => disk('Team')['plain.txt'], { timeout: 15_000 }).toBe('for the team');
    await page.waitForTimeout(1500);
    expect(disk('Team/Deep')).toEqual(before);
  });

  test('unlocked: encrypted with the key of the folder it lands in, names too', async ({ page }) => {
    await openStorage(page);
    await openFolder(page, 'Secret');
    await unlock(page);
    await page.goBack();
    await expect(row(page, 'Team')).toBeVisible({ timeout: 15_000 });
    await drop(page, 'Secret', ALBUM);
    const files = () => Object.entries(disk('Secret')).filter(([name]) => !name.endsWith('/'));
    await expect.poll(() => files().length, { timeout: 20_000 }).toBe(2);
    for (const [name, bytes] of files()) {
      expect(bytes.startsWith(MAGIC), `${name} is ciphertext`).toBe(true);
      expect(bytes).not.toContain(WORDS);
    }
    expect(Object.keys(disk('Secret')).join('\n')).not.toMatch(/a\.txt|b\.txt|sub|empty/);
    await expect(row(page, 'Team')).toBeVisible();
    await page.waitForTimeout(700);
    await openFolder(page, 'Secret');
    for (const name of ['a.txt', 'sub', 'empty']) await expect(row(page, name.replace('.', '\\.'))).toBeVisible({ timeout: 15_000 });
  });

  test('unlocked, with a search on screen: encrypted like any other', async ({ page }) => {
    await openStorage(page);
    await openFolder(page, 'Team');
    await openFolder(page, 'Deep');
    await unlock(page);
    await search(page, 'zzz', true);
    await drop(page, 'searched-open.txt', WORDS);
    await sealed('Team/Deep', 'searched-open.txt');
  });

  for (const scope of ['name', 'contents'] as const) {
    test(`an ordinary folder searched by ${scope} takes what is dropped on it`, async ({ page }) => {
      await openStorage(page);
      await openFolder(page, 'Team');
      if (scope === 'name') await search(page, 'zzz', false);
      else await searchContents(page, 'zzz');
      await drop(page, `while-searching-${scope}.txt`, 'for the team');
      await expect.poll(() => disk('Team')[`while-searching-${scope}.txt`], { timeout: 15_000 }).toBe('for the team');
    });
  }

  test('a folder opened from search results takes what is dropped on it', async ({ page }) => {
    await openStorage(page);
    await search(page, 'Team', false);
    await (await settled(row(page, 'Team'))).dblclick();
    await expect(page.locator('.fe-crumbs, .fe-breadcrumb').first()).toContainText('Team', { timeout: 15_000 });
    await page.waitForTimeout(1000);
    await drop(page, 'from-results.txt', 'for the team');
    await expect.poll(() => disk('Team')['from-results.txt'], { timeout: 15_000 }).toBe('for the team');
  });

  test('a failed upload tried again asks where it goes again', async ({ page }) => {
    await openStorage(page);
    await openFolder(page, 'Later');
    const uploads = (url: URL) => url.searchParams.get('action') === 'upload';
    await page.route(uploads, (route) => route.abort());
    await drop(page, 'again.txt', WORDS);
    await page.locator('.fe-opc__badge').click({ timeout: 15_000 });
    const retry = page.locator('.fe-opc__panel').getByRole('button', { name: 'Retry', exact: true });
    await expect(retry).toBeVisible({ timeout: 15_000 });
    await page.unroute(uploads);
    const key = fs.readFileSync(path.join(storageRoot(MOUNT), 'Secret', '.filex-e2e.json'));
    const put = await page.request.post('/api/files/manager?action=upload', {
      multipart: { path: `${STORE}://Later`, 'file[]': { name: '.filex-e2e.json', mimeType: 'application/json', buffer: key } },
    });
    expect(put.ok(), await put.text()).toBe(true);
    await retry.click();
    await expect.soft(page.getByText('Unlock the folder first')).toBeVisible({ timeout: 8_000 });
    await page.waitForTimeout(1000);
    expect(disk('Later')).toEqual({});
  });

  test('a hundred files ask about their folder once', async ({ page }) => {
    test.setTimeout(120_000); // the wait for the files alone may take 60 s
    await openStorage(page);
    await expect(row(page, 'Team')).toBeVisible();
    let listed = 0;
    page.on('request', (r) => {
      if (new URL(r.url()).searchParams.get('action') === 'index') listed++;
    });
    const many: Tree = {};
    for (let i = 0; i < 100; i++) many[`f${i}.txt`] = 'x';
    await drop(page, 'Hundred', many);
    await expect.poll(() => Object.keys(disk('Hundred')).length, { timeout: 60_000 }).toBe(100);
    await page.waitForTimeout(1500);
    // One for the folder dropped on; the rest is the screen following the
    // changes, about a dozen, as it did before. Never one per file.
    expect(listed).toBeLessThan(50);
  });

  test('a folder nobody can answer for takes nothing, and the person is told', async ({ page }) => {
    await openStorage(page);
    await expect(row(page, 'Team')).toBeVisible();
    const asked = (url: URL) => url.searchParams.get('action') === 'index' && (url.searchParams.get('path') ?? '').endsWith('://Team');
    await page.route(asked, (route) => route.fulfill({ status: 403, contentType: 'application/json', body: '{"error":"forbidden"}' }));
    await drop(page, 'Team', { 'unknown.txt': WORDS });
    await expect.soft(page.getByText(/Team.*(failed|could not)|(failed|could not).*Team/i).first()).toBeVisible({ timeout: 8_000 });
    await page.waitForTimeout(1000);
    expect(disk('Team')['unknown.txt']).toBeUndefined();
  });

  test('nor does one the server says it could not tell', async ({ page }) => {
    await openStorage(page);
    await expect(row(page, 'Team')).toBeVisible();
    const asked = (url: URL) => url.searchParams.get('action') === 'index' && (url.searchParams.get('path') ?? '').endsWith('://Team');
    await page.route(asked, async (route) => {
      const res = await route.fetch();
      await route.fulfill({ response: res, json: { ...(await res.json()), e2e_unknown: true } });
    });
    await drop(page, 'Team', { 'untold.txt': WORDS });
    await expect.soft(page.getByText(/Team.*(failed|could not)|(failed|could not).*Team/i).first()).toBeVisible({ timeout: 8_000 });
    await page.waitForTimeout(1000);
    expect(disk('Team')['untold.txt']).toBeUndefined();
  });

  // The catalogue of such a storage knows the folders somebody opened: the one
  // the link leads to, and not the encrypted one above it.
  test('a link into an encrypted folder nobody opened yet, on a storage catalogued as it is opened', async ({ page, request }) => {
    const store = `${STORE}-lazy`;
    const mount = `/tmp/filex-${store}`;
    const root = storageRoot(mount);
    fs.mkdirSync(path.join(root, 'Kept', 'sub'), { recursive: true });
    fs.copyFileSync(path.join(storageRoot(MOUNT), 'Team', 'Deep', '.filex-e2e.json'), path.join(root, 'Kept', '.filex-e2e.json'));
    await seedLocalStorage(request, store, mount, { sync_mode: 'lazy', config: { path: root, lazy_fill: 'on_open' } });
    try {
      await openStorage(page);
      const listed = (url: URL) => url.searchParams.get('action') === 'index' && (url.searchParams.get('path') ?? '').endsWith('Kept/sub');
      let answered = page.waitForResponse((r) => listed(new URL(r.url())), { timeout: 20_000 });
      await page.goto('about:blank');
      await page.goto(`/drive/explore#${encodeURIComponent(store)}/Kept/sub`);
      for (let i = 0; i < 2; i++) {
        await answered;
        await page.waitForTimeout(2500);
        answered = page.waitForResponse((r) => listed(new URL(r.url())), { timeout: 20_000 });
        await page.reload();
      }
      await answered;
      await page.waitForTimeout(1500);
      await drop(page, 'linked.txt', WORDS);
      await page.waitForTimeout(4000);
      expect(disk('Kept/sub', mount)).toEqual({});
      await expect(page.locator('.fe-e2e-lock')).toBeVisible();
    } finally {
      await dropStorageByName(request, store);
    }
  });

  test('a folder of that name that is not encrypted takes the tree as before', async ({ page }) => {
    await openStorage(page);
    await expect(row(page, 'Team')).toBeVisible();
    await drop(page, 'Team', { more: { 'c.txt': 'c' } });
    await expect.poll(() => disk('Team')['more/c.txt'], { timeout: 15_000 }).toBe('c');
  });
});

test('a vault this browser never opened takes nothing', async ({ browser, playwright }) => {
  test.setTimeout(180_000);
  const bin = process.env.E2E_FILEX_BIN ?? '';
  test.skip(!bin || !fs.existsSync(bin), 'no binary to boot a vault installation with (E2E_FILEX_BIN)');
  const store = `${STORE}-vault`;
  const mount = `/tmp/filex-${store}`;
  const inst = await bootVaultInstance(bin);
  const api = await newAuthedRequest(playwright, inst.base);
  try {
    await seedLocalStorage(api, store, mount);
    const maker = await browser.newContext({ baseURL: inst.base, viewport: { width: 1280, height: 860 } });
    const first = await maker.newPage();
    await openStorage(first, store);
    await createEncrypted(first, 'Safe', 'vault');
    await maker.close();
    const before = disk('Safe', mount);

    const ctx = await browser.newContext({ baseURL: inst.base, viewport: { width: 1280, height: 860 } });
    const page = await ctx.newPage();
    await openStorage(page, store);
    await expect(row(page, 'Safe')).toBeVisible();
    await drop(page, 'Safe', ALBUM);
    await expect.soft(page.getByText('“Safe” is an encrypted folder and it is locked.', { exact: false })).toBeVisible({ timeout: 8_000 });
    await page.waitForTimeout(1000);
    expect(disk('Safe', mount)).toEqual(before);
    await ctx.close();
  } finally {
    await api.dispose();
    await inst.stop();
  }
});
