/**
 * 421 - a public link opens for a browser that cannot run its page
 * (GitHub Discussion #154, task #421).
 *
 * Measured on v0.65.0: `/s/<token>` and `/d/<token>` answer every browser the
 * web app's document, and two visitors got an EMPTY page from it (200, an
 * empty `<div id="app">`):
 *   · a browser with JavaScript turned off - a file share, a folder share and
 *     a file request alike;
 *   · a browser whose page could not load its scripts: filex behind an
 *     authenticating proxy (Cloudflare Access, Authelia, oauth2-proxy) that
 *     lets `/s/*` through and answers `/admin/assets/*` with its sign-in page.
 * The pages without scripts (`?nojs=1`, served from `/s/` and `/d/` alone) were
 * there all along; nothing sent anybody to them. The document now does it
 * itself (handlers.PublicShellFallback) - and leaves alone a page whose app is
 * up.
 */
import { test, expect, type APIRequestContext, type Browser, type BrowserContext, type Page } from '@playwright/test';
import { filenameFromDisposition } from '../helpers/download';
import { dropStorageByName, newAuthedRequest, seedLocalStorage } from '../helpers/seed';

const STORAGE = `e2e-421-${Date.now()}`;
const FOLDER = 'Teklifler';
const FILE = 'fiyat-listesi.txt';
const INSIDE = 'ic-not.txt';

const NOJS = /[?&]nojs=1(&|$)/;

/** What the proxy answers for the app's scripts: its own sign-in page. */
const SIGN_IN = '<!doctype html><html><head><title>Sign in</title></head><body><h1>Sign in to continue</h1></body></html>';

test.describe('a public link whose page cannot run', () => {
  let api: APIRequestContext;
  const token = { file: '', folder: '', drop: '' };

  test.beforeAll(async ({ playwright, baseURL, request }) => {
    api = await newAuthedRequest(playwright, baseURL ?? '');
    await dropStorageByName(request, STORAGE);
    await seedLocalStorage(request, STORAGE, `/tmp/filex-${STORAGE}`);
    const mk = await api.post('/api/files/manager?action=newfolder', { data: { path: `${STORAGE}://`, name: FOLDER } });
    expect(mk.ok(), `newfolder ${mk.status()} ${await mk.text()}`).toBeTruthy();
    for (const [dir, name] of [['', FILE], [FOLDER, INSIDE]]) {
      const up = await api.post('/api/files/manager?action=upload', {
        multipart: { path: `${STORAGE}://${dir}`, 'file[]': { name, mimeType: 'text/plain', buffer: Buffer.from(`${name}\n`) } },
      });
      expect(up.ok(), `upload ${name} ${up.status()}`).toBeTruthy();
    }
    const make = async (data: Record<string, unknown>) => {
      const res = await api.post('/api/files/share', { data });
      expect(res.ok(), `share ${JSON.stringify(data)} ${res.status()} ${await res.text()}`).toBeTruthy();
      return ((await res.json()) as { share: { token: string } }).share.token;
    };
    token.file = await make({ path: `${STORAGE}://${FILE}` });
    token.folder = await make({ path: `${STORAGE}://${FOLDER}` });
    token.drop = await make({ path: `${STORAGE}://${FOLDER}`, kind: 'drop' });
  });

  test.afterAll(async ({ request }) => {
    await dropStorageByName(request, STORAGE);
    await api.dispose();
  });

  /** The folder's page without scripts: its list, from /s/ alone. */
  async function landsOnTheFolderPage(page: Page) {
    await page.waitForURL(NOJS);
    expect(new URL(page.url()).pathname).toBe(`/s/${token.folder}`);
    await expect(page.locator('.card--folder')).toBeVisible();
    await expect(page.locator('.card--folder')).toContainText(INSIDE);
  }

  /** The file request's page without the web app: its upload card. */
  async function landsOnTheUploadPage(page: Page) {
    await page.waitForURL(NOJS);
    expect(new URL(page.url()).pathname).toBe(`/d/${token.drop}`);
    await expect(page.locator('#card #drop')).toBeVisible();
  }

  /** A file share's page without scripts IS the file, handed over as an
   *  attachment; a browser that downloads it stays on the link's page, which
   *  then says where the file went.
   *  ⚠ Playwright's WebKit SHOWS a text/plain attachment it navigates to and
   *  fires no `download` (helpers/download.ts): there the page is at the
   *  address instead. Either way the address is the one asked for, and the
   *  server's answer to it is read here, the same in every engine. */
  async function handsOverTheFile(page: Page) {
    const downloaded = page.waitForEvent('download').then((d) => d.url());
    // This file's address: the page may still be at another link's ?nojs=1.
    // Where the navigation becomes a download, this wait fails at once
    // (net::ERR_ABORTED): the first of the two that SUCCEEDS is the answer.
    const atTheFile = (u: URL) => u.pathname === `/s/${token.file}` && NOJS.test(u.search);
    const shown = page.waitForURL(atTheFile, { waitUntil: 'commit' }).then(() => page.url());
    await page.goto(`/s/${token.file}`, { waitUntil: 'commit' });
    const url = await Promise.any([downloaded, shown]);
    expect(url).toMatch(NOJS);
    expect(new URL(url).pathname).toBe(`/s/${token.file}`);
    const res = await page.request.get(url);
    expect(res.status()).toBe(200);
    expect(res.headers()['content-disposition'] ?? '').toMatch(/^\s*attachment/i);
    expect(filenameFromDisposition(res.headers()['content-disposition'] ?? '')).toBe(FILE);
    if (!NOJS.test(page.url())) {
      const link = page.locator('#filex-nojs-link');
      await expect(link).toBeVisible();
      await expect(link).toHaveAttribute('href', `/s/${token.file}?nojs=1`);
    }
  }

  async function context(browser: Browser, baseURL: string | undefined, opts: Parameters<Browser['newContext']>[0] = {}): Promise<BrowserContext> {
    return browser.newContext({ baseURL, acceptDownloads: true, ...opts });
  }

  test('JavaScript turned off: a folder, a file request and a file open without the web app', async ({ browser, baseURL }) => {
    const ctx = await context(browser, baseURL, { javaScriptEnabled: false });
    try {
      const page = await ctx.newPage();
      await page.goto(`/s/${token.folder}?lang=en`, { waitUntil: 'commit' });
      await landsOnTheFolderPage(page);
      expect(new URL(page.url()).searchParams.get('lang'), 'the query the link came with stays').toBe('en');

      await page.goto(`/d/${token.drop}`, { waitUntil: 'commit' });
      await landsOnTheUploadPage(page);

      await handsOverTheFile(page);
    } finally {
      await ctx.close();
    }
  });

  test('the scripts answered with a proxy sign-in page: the page moves on by itself', async ({ browser, baseURL }) => {
    const ctx = await context(browser, baseURL);
    // An authenticating proxy that lets /s/* and /d/* through and nothing
    // else: every script and stylesheet of the page is its sign-in page.
    await ctx.route('**/admin/assets/**', (r) => r.fulfill({ status: 200, contentType: 'text/html', body: SIGN_IN }));
    try {
      const page = await ctx.newPage();
      await page.goto(`/s/${token.folder}`, { waitUntil: 'commit' });
      await landsOnTheFolderPage(page);

      await page.goto(`/d/${token.drop}`, { waitUntil: 'commit' });
      await landsOnTheUploadPage(page);

      await handsOverTheFile(page);
    } finally {
      await ctx.close();
    }
  });

  test('the scripts never arrive at all: the same', async ({ browser, baseURL }) => {
    const ctx = await context(browser, baseURL);
    await ctx.route('**/admin/assets/**', (r) => r.abort());
    try {
      const page = await ctx.newPage();
      await page.goto(`/s/${token.folder}`, { waitUntil: 'commit' });
      await landsOnTheFolderPage(page);
    } finally {
      await ctx.close();
    }
  });

  test('the app throws before it is up: the page moves on once the wait is over', async ({ page, request }) => {
    // The document's own module entry, answered with one that throws: no load
    // error, the script ran - only the wait after DOMContentLoaded catches it.
    const doc = await (await request.get(`/s/${token.folder}`, { headers: { Accept: 'text/html' } })).text();
    const entry = /type="module"[^>]*\bsrc="([^"]+)"/.exec(doc)?.[1];
    expect(entry, 'the document names its module entry').toBeTruthy();
    await page.route((url) => url.pathname === entry, (r) => r.fulfill({ status: 200, contentType: 'text/javascript', body: 'throw new Error("e2e 421: the entry failed");' }));
    await page.clock.install();
    await page.goto(`/s/${token.folder}`);
    expect(page.url(), 'nothing moves it before the wait is over').not.toMatch(NOJS);
    await page.clock.runFor(11_000);
    await landsOnTheFolderPage(page);
  });

  test('a page whose app is up is never moved', async ({ page }) => {
    await page.clock.install();
    await page.goto(`/s/${token.folder}`);
    await expect(page.getByTestId('public-page')).toBeVisible();
    // Well past the fallback's wait: nothing in the document is still armed.
    await page.clock.runFor(30_000);
    await expect(page.getByTestId('public-page')).toBeVisible();
    expect(page.url()).not.toMatch(NOJS);
    await expect(page.locator('#filex-nojs-link')).toHaveCount(0);
  });
});
