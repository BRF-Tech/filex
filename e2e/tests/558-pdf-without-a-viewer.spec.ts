/**
 * 558 - a PDF in the preview of a browser that has no PDF viewer (task #558):
 * an Android app's WebView. The `<object>` drew nothing there and offered the
 * file in a new tab. filex's own viewer draws it now, on a phone upright and
 * on its side, from this server alone.
 */
import { test, expect } from '@playwright/test';
import { loginAs } from '../helpers/auth';
import { dropStorageByName, seedLocalStorage } from '../helpers/seed';
import { underBase } from '../helpers/base';
import { minimalPDF } from '../helpers/appPlugin';

const STORAGE = `e2e-pdf-own-${Date.now()}`;

test.beforeAll(async ({ request }) => {
  await seedLocalStorage(request, STORAGE, `/tmp/filex-${STORAGE}`);
  const up = await request.post(underBase('/api/files/manager?action=upload'), {
    multipart: { path: `${STORAGE}://`, 'file[]': { name: 'page.pdf', mimeType: 'application/pdf', buffer: minimalPDF('own viewer') } },
  });
  expect(up.ok(), `upload: ${up.status()} ${await up.text()}`).toBeTruthy();
});
test.afterAll(async ({ request }) => {
  await dropStorageByName(request, STORAGE);
});

for (const [name, viewport] of [
  ['upright', { width: 390, height: 844 }],
  ['on its side', { width: 740, height: 340 }],
] as const) {
  test(`filex draws the page itself: ${name}`, async ({ page }) => {
    const elsewhere: string[] = [];
    page.on('request', (r) => {
      const u = new URL(r.url());
      if (/^https?:$/.test(u.protocol) && u.origin !== new URL(page.url()).origin && page.url() !== 'about:blank') elsewhere.push(r.url());
    });
    await page.setViewportSize(viewport);
    await page.addInitScript(() => {
      localStorage.setItem('filex.tourDone', '1');
      Object.defineProperty(Navigator.prototype, 'pdfViewerEnabled', { get: () => false, configurable: true });
    });
    await loginAs(page);
    await page.goto(underBase('/healthz'));
    await page.goto(underBase(`/admin/files/edit?path=${encodeURIComponent(`${STORAGE}://page.pdf`)}&type=pdf&mode=view&app=builtin`));

    const sheet = page.locator('.filex-viewer-pdf__page canvas');
    await expect(sheet).toHaveCount(1, { timeout: 20_000 });
    await expect(page.locator('.fe-preview object')).toHaveCount(0);
    // The words of the document, not an empty white page.
    await expect
      .poll(() =>
        sheet.evaluate((c: HTMLCanvasElement) => {
          const { data } = c.getContext('2d')!.getImageData(0, 0, c.width, c.height);
          let dark = 0;
          for (let i = 0; i < data.length; i += 4) if (data[i + 3]! > 200 && data[i]! + data[i + 1]! + data[i + 2]! < 200) dark++;
          return dark;
        }),
      )
      .toBeGreaterThan(50);
    const box = await sheet.boundingBox();
    expect(box!.x, 'nothing is cut off at the side').toBeGreaterThanOrEqual(0);
    expect(box!.x + box!.width).toBeLessThanOrEqual(viewport.width);
    expect(elsewhere).toEqual([]);
  });
}
