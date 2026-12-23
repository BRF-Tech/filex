/**
 * pdf.js's worker comes from the filex server, never from a CDN: a browser
 * that reaches the server and nothing else draws a PDF.
 *
 * Red before: `lib/pdfjsLoader.ts` pointed the worker at cdn.jsdelivr.net
 * unless the host named one, and neither the web app nor the desktop app did.
 * With the internet cut the placing step of a signing app had no document
 * under its boxes; with it, the CDN learned who opened one.
 *
 * The signing app's placing step is where filex's own pages draw with pdf.js
 * (the viewer hands a PDF to the browser). Without its build the first test
 * skips, unless FILEX_REQUIRE_WASM_FIXTURE=1.
 */
import { test, expect } from '@playwright/test';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { loginAs, apiLogin } from '../helpers/auth';
import { seedLocalStorage, dropStorageByName } from '../helpers/seed';
import { guardFixture, installThroughWizard, minimalPDF, resolveApp } from '../helpers/appPlugin';
import { removeApp } from '../helpers/surface';
import { next, walk } from '../helpers/wizard';

const APP = resolveApp('sign');
const STORAGE = `e2e-pdfworker-${Date.now()}`;
const DOC = 'offline.pdf';

test.describe('drawn by pdf.js with nothing but the server in reach', () => {
  guardFixture(APP, test.skip);

  test.beforeAll(async ({ request }) => {
    await seedLocalStorage(request, STORAGE, `/tmp/filex-${STORAGE}`);
    const up = await request.post('/api/files/manager?action=upload', {
      multipart: { path: `${STORAGE}://`, 'file[]': { name: DOC, mimeType: 'application/pdf', buffer: minimalPDF('offline') } },
    });
    expect(up.ok(), `upload: ${up.status()}`).toBe(true);
    await removeApp(request, 'sign');
  });
  test.afterAll(async ({ request }) => {
    await apiLogin(request);
    await removeApp(request, 'sign');
    await dropStorageByName(request, STORAGE);
  });

  test('the placing step has the document under its boxes', async ({ page, context, baseURL }) => {
    test.setTimeout(90_000);
    const outside: string[] = [];
    const workers: string[] = [];
    await context.route(
      (u) => /^https?:$/.test(u.protocol) && u.origin !== new URL(baseURL!).origin,
      (route) => {
        outside.push(route.request().url());
        return route.abort('internetdisconnected');
      },
    );
    page.on('worker', (w) => workers.push(w.url()));
    await loginAs(page);
    await installThroughWizard(page, APP);
    await page.goto(`/admin/apps/sign/request?path=${encodeURIComponent(`${STORAGE}://${DOC}`)}`);
    await page.locator('textarea').first().fill('Outside Person <outside502@example.test>');
    const add = page.getByTestId('surface-pdf-add-signature');
    await walk(page, () => add.isVisible().catch(() => false), 3);
    await add.click();
    await next(page);

    const canvas = page.locator('canvas').first();
    await expect(canvas).toBeVisible({ timeout: 20_000 });
    // The sheet has ink on it: the text of the PDF, on white.
    await expect
      .poll(
        () =>
          canvas.evaluate((c: HTMLCanvasElement) => {
            const d = c.getContext('2d')!.getImageData(0, 0, c.width, c.height).data;
            let dark = 0;
            for (let i = 0; i < d.length; i += 4) if (d[i + 3] > 200 && d[i] < 100) dark++;
            return dark;
          }),
        { timeout: 20_000 },
      )
      .toBeGreaterThan(20);
    expect(workers.filter((u) => /pdfWorker-/.test(u)), `workers: ${workers.join(' ')}`).toHaveLength(1);
    expect(new URL(workers.find((u) => /pdfWorker-/.test(u))!).origin).toBe(new URL(baseURL!).origin);
    expect(outside.filter((u) => /pdf/i.test(u))).toEqual([]);
  });
});

test('an embed finds the worker next to /embed.js, and it starts', async ({ page }) => {
  const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
  const pkg = path.join(root, 'packages/core/node_modules/pdfjs-dist/package.json');
  const { version } = JSON.parse(readFileSync(pkg, 'utf8')) as { version: string };
  const name = `pdfWorker-${version.replace(/\./g, '_')}.js`;
  await page.goto('/healthz');
  for (const url of [`/${name}`, `/embed/${name}`]) {
    const res = await page.request.get(url);
    expect(res.status(), url).toBe(200);
    expect(res.headers()['content-type']).toMatch(/javascript/);
    const said = await page.evaluate(
      (u) =>
        new Promise<string>((resolve) => {
          const w = new Worker(u, { type: 'module' });
          w.onerror = (e) => resolve(`error ${e.message}`);
          // pdf.js's own handshake.
          w.onmessage = (e) => resolve(JSON.stringify(e.data));
          setTimeout(() => resolve('silent'), 8000);
        }),
      url,
    );
    expect(said, url).toContain('ready');
  }
});
