/**
 * 538 — a file request drop larger than one part goes up IN PARTS (GitHub #196).
 *
 * The file request page sent every drop as one request carrying every byte of
 * it. Behind a proxy that caps a request body (Cloudflare's 100 MB on its free
 * plans) a larger drop was answered 413 before filex saw any of it, while the
 * signed-in upload, which sends parts, went through the same proxy.
 *
 * Asserted in the browser, on the wire and on the server:
 *  - the page sends a drop larger than the link's part size as begin, parts no
 *    larger than one, and finish: never as one whole request;
 *  - a part whose connection drops is sent again and the drop still lands;
 *  - the owner finds ONE submission folder, named after the person, holding
 *    every file byte for byte.
 */
import { test, expect, type APIRequestContext, type Page } from '@playwright/test';
import { createHash } from 'node:crypto';
import { dropStorageByName, newAuthedRequest, seedLocalStorage } from '../helpers/seed';

const STORAGE = `e2e-drop-parts-${Date.now()}`;
const FOLDER = 'Inbox';

function bytes(n: number, seed: number): Buffer {
  const b = Buffer.alloc(n);
  for (let i = 0; i < n; i++) b[i] = (i * 31 + seed) & 0xff;
  return b;
}

const sha = (b: Buffer) => createHash('sha256').update(b).digest('hex');

/** Every request the page makes to the link's upload routes. */
function watch(page: Page, token: string) {
  const seen: Array<{ method: string; path: string; range?: string }> = [];
  page.on('request', (r) => {
    const u = new URL(r.url());
    if (!u.pathname.startsWith(`/api/public/d/${token}/upload`)) return;
    seen.push({ method: r.method(), path: u.pathname.slice(`/api/public/d/${token}`.length), range: r.headers()['content-range'] });
  });
  return seen;
}

test.describe('a file request drop in parts', () => {
  test.setTimeout(180_000);
  let api: APIRequestContext;

  test.beforeAll(async ({ playwright, baseURL, request }) => {
    api = await newAuthedRequest(playwright, baseURL ?? '');
    await dropStorageByName(request, STORAGE);
    await seedLocalStorage(request, STORAGE, `/tmp/filex-${STORAGE}`);
  });

  test.afterAll(async ({ request }) => {
    await dropStorageByName(request, STORAGE);
    await api.dispose();
  });

  async function dropLink(folder: string): Promise<string> {
    const mk = await api.post('/api/files/manager?action=newfolder', { data: { path: `${STORAGE}://`, name: folder } });
    expect(mk.ok(), `newfolder ${mk.status()} ${await mk.text()}`).toBeTruthy();
    const made = await api.post('/api/files/share', {
      data: { path: `${STORAGE}://${folder}`, kind: 'drop', drop_settings: { ask_name: true, max_file_size_mb: 200 } },
    });
    expect(made.ok(), `drop link ${made.status()}`).toBeTruthy();
    return (await made.json()).share.token;
  }

  /** The one submission folder under `folder`, and each file's bytes. */
  async function landed(folder: string, want: Record<string, Buffer>) {
    const listing = await api.get(`/api/files/manager?action=index&path=${encodeURIComponent(`${STORAGE}://${folder}`)}`);
    const subs = ((await listing.json()) as { files: Array<{ basename: string; type: string; path: string }> }).files.filter(
      (f) => f.type === 'dir',
    );
    expect(subs).toHaveLength(1);
    expect(subs[0]!.basename).toMatch(/_Ayşe Yılmaz$/);
    for (const [name, data] of Object.entries(want)) {
      const path = `${subs[0]!.path}/${name}`;
      // A file larger than a part is committed by the transfer worker: it is
      // listed at once and readable when the commit is done.
      await expect
        .poll(
          async () => {
            const r = await api.get(`/api/files/manager?action=download&path=${encodeURIComponent(path)}`);
            return r.ok() ? sha(Buffer.from(await r.body())) : `status ${r.status()}`;
          },
          { timeout: 60_000, message: `${name} byte for byte` },
        )
        .toBe(sha(data));
    }
  }

  test('a drop larger than one part goes up as begin, parts and finish, and lands whole', async ({ page }) => {
    const folder = `${FOLDER}-a`;
    const token = await dropLink(folder);
    const info = await api.get(`/api/public/d/${token}`);
    const chunk = ((await info.json()) as { limits?: { chunk_size?: number } }).limits?.chunk_size ?? 0;
    expect(chunk, 'the link names its part size').toBeGreaterThan(0);

    const big = bytes(2 * chunk + 12345, 7);
    const small = bytes(2048, 3);
    const seen = watch(page, token);
    await page.goto(`/d/${token}`);
    await page.getByTestId('public-request-name-input').fill('Ayşe Yılmaz');
    await page.getByTestId('public-request-input').setInputFiles([
      { name: 'video.mp4', mimeType: 'video/mp4', buffer: big },
      { name: 'notes.txt', mimeType: 'text/plain', buffer: small },
    ]);
    const list = page.getByTestId('public-request-uploads');
    await expect(list.locator('[data-state="done"]')).toHaveCount(2, { timeout: 120_000 });

    expect(seen.filter((r) => r.method === 'POST' && r.path === '/upload'), 'never sent whole').toHaveLength(0);
    expect(seen.filter((r) => r.path === '/upload/begin')).toHaveLength(1);
    expect(seen.filter((r) => r.path.endsWith('/finish'))).toHaveLength(1);
    const puts = seen.filter((r) => r.method === 'PUT');
    expect(puts.length).toBe(4);
    for (const p of puts) {
      const m = /^bytes (\d+)-(\d+)\/\d+$/.exec(p.range ?? '');
      expect(m, `Content-Range ${p.range}`).toBeTruthy();
      expect(Number(m![2]) - Number(m![1]) + 1).toBeLessThanOrEqual(chunk);
    }
    await landed(folder, { 'video.mp4': big, 'notes.txt': small });
  });

  test('a part whose connection drops is sent again, and the drop still lands', async ({ page }) => {
    const folder = `${FOLDER}-b`;
    const token = await dropLink(folder);
    const info = await api.get(`/api/public/d/${token}`);
    const chunk = ((await info.json()) as { limits?: { chunk_size?: number } }).limits?.chunk_size ?? 0;
    const big = bytes(3 * chunk + 99, 11);
    let dropped = '';
    await page.route(`**/api/public/d/${token}/upload/*`, async (route) => {
      const range = route.request().headers()['content-range'] ?? '';
      if (route.request().method() === 'PUT' && !dropped && range.startsWith(`bytes ${chunk}-`)) {
        dropped = range;
        await route.abort('connectionreset');
        return;
      }
      await route.continue();
    });
    const seen = watch(page, token);
    await page.goto(`/d/${token}`);
    await page.getByTestId('public-request-name-input').fill('Ayşe Yılmaz');
    await page.getByTestId('public-request-input').setInputFiles([{ name: 'big.bin', mimeType: 'application/octet-stream', buffer: big }]);
    await expect(page.getByTestId('public-request-uploads').locator('[data-state="done"]')).toHaveCount(1, { timeout: 120_000 });

    expect(dropped, 'the second part was dropped once').not.toBe('');
    expect(seen.filter((r) => r.method === 'PUT' && r.range === dropped), 'and sent again').toHaveLength(2);
    expect(seen.some((r) => r.method === 'GET'), 'after asking where the file stands').toBe(true);
    await landed(folder, { 'big.bin': big });
  });
});
