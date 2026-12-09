/**
 * 423 - a file dragged from a share link's page to the desktop arrives as the
 * file (GitHub Discussion #112, task #240).
 *
 * Chromium reads `DownloadURL` off a drag and, at the drop, fetches that
 * address and saves the answer under the file's name. A drop on the desktop
 * cannot be driven from a test, so the two halves are measured apart, in every
 * engine:
 *   - the page: a drag starting on a document's Download button or on a
 *     folder's Download all (ZIP) button carries the address that downloads
 *     it - through the door a click uses, the archive as `?zip=wait`, with
 *     `drag=1`, and never the PIN. (The page draws no rows for a folder's
 *     files today: the server answers a folder link with its name and the
 *     files are walked on the plain page. A row drags its own `/f/<path>`
 *     address the moment a listing arrives - web/tests publicShareDragOut -
 *     and that address is measured here against the server.)
 *   - the address: fetched with the page's cookies, as the download stack
 *     fetches it, it is the file; without the link's unlock cookie it is an
 *     error, not the PIN form; every fetch takes one off the link's download
 *     limit, and once the limit is spent the answer is an error and not the
 *     file (the negative case the maintainer asked for: each drop is a
 *     download).
 */
import { test, expect, type APIRequestContext, type Locator, type Page } from '@playwright/test';
import { dropStorageByName, newAuthedRequest, seedLocalStorage } from '../helpers/seed';

const STORAGE = `e2e-423-${Date.now()}`;
const FOLDER = 'Paket';
const PIN = '4729';

let api: APIRequestContext;
const token = { pinFile: '', pinFolder: '', capFile: '', capFolder: '' };

test.beforeAll(async ({ playwright, baseURL, request }) => {
  api = await newAuthedRequest(playwright, baseURL ?? '');
  await dropStorageByName(request, STORAGE);
  await seedLocalStorage(request, STORAGE, `/tmp/filex-${STORAGE}`);
  const mk = await api.post('/api/files/manager?action=newfolder', { data: { path: `${STORAGE}://`, name: FOLDER } });
  expect(mk.ok(), `newfolder ${mk.status()} ${await mk.text()}`).toBeTruthy();
  for (const [dir, name] of [[FOLDER, 'a.txt'], [FOLDER, 'b.txt'], ['', 'tek.txt']]) {
    const up = await api.post('/api/files/manager?action=upload', {
      multipart: { path: `${STORAGE}://${dir}`, 'file[]': { name, mimeType: 'text/plain', buffer: Buffer.from(`${name} body\n`) } },
    });
    expect(up.ok(), `upload ${name} ${up.status()}`).toBeTruthy();
  }
  const make = async (data: Record<string, unknown>) => {
    const res = await api.post('/api/files/share', { data });
    expect(res.ok(), `share ${JSON.stringify(data)} ${res.status()} ${await res.text()}`).toBeTruthy();
    return ((await res.json()) as { share: { token: string } }).share.token;
  };
  token.pinFile = await make({ path: `${STORAGE}://tek.txt`, pin: PIN });
  token.pinFolder = await make({ path: `${STORAGE}://${FOLDER}`, pin: PIN });
  token.capFile = await make({ path: `${STORAGE}://tek.txt`, max_downloads: 1 });
  token.capFolder = await make({ path: `${STORAGE}://${FOLDER}`, max_downloads: 2 });
});

test.afterAll(async ({ request }) => {
  await dropStorageByName(request, STORAGE);
  await api?.dispose();
});

/** What a drag starting on `el` carries as its DownloadURL ('' for none). */
async function dragged(el: Locator): Promise<string> {
  return el.evaluate((node) => {
    const dt = new DataTransfer();
    node.dispatchEvent(new DragEvent('dragstart', { bubbles: true, cancelable: true, dataTransfer: dt }));
    return dt.getData('DownloadURL');
  });
}

/** `<mime>:<name>:<absolute url>`, checked and taken apart. */
function parse(v: string, page: Page) {
  expect(v, 'the drag carries a DownloadURL').not.toBe('');
  const a = v.indexOf(':');
  const b = v.indexOf(':', a + 1);
  const url = new URL(v.slice(b + 1));
  expect(url.origin, 'absolute, on the page origin').toBe(new URL(page.url()).origin);
  expect(url.searchParams.get('drag')).toBe('1');
  expect(url.search + url.pathname, 'the PIN never rides in a dragged address').not.toContain(PIN);
  expect(url.searchParams.has('pin')).toBe(false);
  return { mime: v.slice(0, a), name: v.slice(a + 1, b), url };
}

/** The address a row of the folder's listing drags (shareDragUrl with a path). */
function rowAddress(zip: URL, name: string): URL {
  const u = new URL(zip.toString());
  u.pathname = `${u.pathname}/f/${encodeURIComponent(name)}`;
  u.search = '?download=1&drag=1';
  return u;
}

/** Open a PIN link's page and answer its PIN. */
async function unlock(page: Page, tok: string, body: string) {
  await page.goto(`/s/${tok}?lang=en`);
  await expect(page.getByTestId('public-page-pin')).toBeVisible();
  // Nothing to drag before the PIN: the body is not drawn.
  await expect(page.getByTestId(body)).toHaveCount(0);
  await page.getByTestId('public-page-pin-input').fill(PIN);
  await page.getByTestId('public-page-pin-submit').click();
  await expect(page.getByTestId(body)).toBeVisible();
}

test('a PIN link: once it is open its file and its archive drag their download, which needs the cookie and never the PIN', async ({ page, playwright, baseURL }) => {
  test.setTimeout(90_000);
  await unlock(page, token.pinFile, 'public-share-download');
  const file = parse(await dragged(page.getByTestId('public-share-download')), page);
  expect(file.name).toBe('tek.txt');
  expect(file.mime).toBe('text/plain');
  expect(file.url.pathname.endsWith(`/s/${token.pinFile}`)).toBe(true);
  expect(file.url.searchParams.get('download')).toBe('1');

  await unlock(page, token.pinFolder, 'public-share-zip');
  const zip = parse(await dragged(page.getByTestId('public-share-zip')), page);
  expect(zip.name).toBe(`${FOLDER}.zip`);
  expect(zip.mime).toBe('application/zip');
  expect(zip.url.pathname.endsWith(`/s/${token.pinFolder}`)).toBe(true);
  expect(zip.url.searchParams.get('zip'), 'the archive itself, not the "preparing" page').toBe('wait');
  const inside = rowAddress(zip.url, 'a.txt');

  // The download stack fetches with the page's cookies: the unlock is one.
  const got = await page.request.get(file.url.toString());
  expect(got.status()).toBe(200);
  expect(await got.text()).toBe('tek.txt body\n');
  const archive = await page.request.get(zip.url.toString());
  expect(archive.status()).toBe(200);
  expect(archive.headers()['content-type']).toContain('application/zip');
  expect((await archive.body()).subarray(0, 2).toString()).toBe('PK');
  const one = await page.request.get(inside.toString());
  expect(one.status()).toBe(200);
  expect(await one.text()).toBe('a.txt body\n');

  // Without the unlock cookie: an error the browser shows as a failed
  // download - not the PIN form saved under the file's name.
  const stranger = await playwright.request.newContext({ baseURL });
  try {
    for (const u of [file.url, zip.url, inside]) {
      const res = await stranger.get(u.toString());
      expect(res.status(), `${u} without the cookie`).toBe(401);
      expect((await res.text()).toLowerCase()).not.toContain('<form');
    }
  } finally {
    await stranger.dispose();
  }
});

test('every drop is a download: a spent link answers an error, not the file', async ({ page }) => {
  test.setTimeout(90_000);
  // One document, one download.
  await page.goto(`/s/${token.capFile}?lang=en`);
  const button = page.getByTestId('public-share-download');
  await expect(button).toBeVisible();
  const one = parse(await dragged(button), page);
  expect(one.name).toBe('tek.txt');
  expect(one.url.searchParams.get('download')).toBe('1');
  const first = await page.request.get(one.url.toString());
  expect(first.status()).toBe(200);
  expect(await first.text()).toBe('tek.txt body\n');
  const again = await page.request.get(one.url.toString());
  expect(again.status(), 'the second drop of a one-download link fails').toBeGreaterThanOrEqual(400);
  expect(await again.text()).not.toContain('tek.txt body');

  // A folder with two downloads: the archive, a file of it, then nothing.
  await page.goto(`/s/${token.capFolder}?lang=en`);
  const zipButton = page.getByTestId('public-share-zip');
  await expect(zipButton).toBeVisible();
  const fz = parse(await dragged(zipButton), page);
  const fa = rowAddress(fz.url, 'a.txt');
  const fb = rowAddress(fz.url, 'b.txt');
  const archive = await page.request.get(fz.url.toString());
  expect(archive.status()).toBe(200);
  expect((await archive.body()).subarray(0, 2).toString()).toBe('PK');
  expect((await page.request.get(fa.toString())).status()).toBe(200);
  const spentFile = await page.request.get(fb.toString());
  expect(spentFile.status(), 'a file of a spent link').toBeGreaterThanOrEqual(400);
  expect(await spentFile.text()).not.toContain('b.txt body');
  const spentZip = await page.request.get(fz.url.toString());
  expect(spentZip.status(), 'the archive of a spent link').toBeGreaterThanOrEqual(400);
  expect((await spentZip.body()).subarray(0, 2).toString()).not.toBe('PK');
});
