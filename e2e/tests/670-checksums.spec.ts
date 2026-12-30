/**
 * 670 - every file has a SHA-256, end to end (docs/UPLOADS.md, "Checksums"):
 * the details panel shows the checksum of what was uploaded, says so when the
 * file has none or changed since, and an upload damaged on its way is refused
 * in words while the file it would have replaced stays as it was.
 */
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';

import { test, expect, type Page } from '@playwright/test';
import { loginAs } from '../helpers/auth';
import { setAccountViewMode } from '../helpers/prefs';
import { dropStorageByName, seedLocalStorage, storageRoot } from '../helpers/seed';

const STORAGE = `e2e-sums-${Date.now()}`;
const MOUNT = `/tmp/filex-${STORAGE}`;

async function select(page: Page, name: string) {
  const row = page.locator(`[data-fe-path="${STORAGE}://${name}"]`).first();
  await row.waitFor({ timeout: 25_000 });
  await row.locator('.fe-list__check').first().click();
  const toggle = page.getByTestId('tabs-inspector');
  if ((await toggle.getAttribute('aria-pressed')) !== 'true') await toggle.click();
}

async function open(page: Page) {
  await page.goto(`/drive/explore?storage=${encodeURIComponent(STORAGE)}`);
}

test.describe('Checksums', () => {
  test.beforeAll(async ({ request }) => {
    await dropStorageByName(request, STORAGE);
    await seedLocalStorage(request, STORAGE, MOUNT);
  });
  test.afterAll(async ({ request }) => {
    await dropStorageByName(request, STORAGE);
  });

  test('the details panel shows it, and a damaged upload is refused', async ({ page }) => {
    test.setTimeout(120_000);
    await page.addInitScript(() => localStorage.setItem('filex.tourDone', '1'));
    await loginAs(page);
    await setAccountViewMode(page.request, 'list');
    await open(page);

    const picker = page.locator('input[type="file"]').first();
    const send = (text: string) =>
      picker.setInputFiles({ name: 'report.txt', mimeType: 'text/plain', buffer: Buffer.from(text) });
    await send('as it was sent');
    await select(page, 'report.txt');
    const sum = createHash('sha256').update('as it was sent').digest('hex');
    await expect(page.locator('.fe-inspector')).toContainText(sum.slice(0, 12), { timeout: 15_000 });

    // Changed behind filex: the old checksum is not shown for the new bytes.
    const disk = path.join(storageRoot(MOUNT), 'report.txt');
    fs.writeFileSync(disk, 'changed on the disk itself');
    await expect(async () => {
      await open(page);
      await select(page, 'report.txt');
      await expect(page.getByTestId('inspector-sha256-state')).toBeVisible({ timeout: 3_000 });
    }).toPass({ timeout: 45_000 });
    await expect(page.locator('.fe-inspector')).not.toContainText(sum.slice(0, 12));

    // One byte flips after the page has declared the checksum: the server
    // refuses it, and says why. In the page, as the request leaves: WebKit
    // shows a route no body that carries a file.
    await page.evaluate(() => {
      const send = XMLHttpRequest.prototype.send;
      XMLHttpRequest.prototype.send = function (body) {
        if (body instanceof FormData) {
          for (const [field, value] of [...body.entries()]) {
            if (value instanceof File && value.name === 'other.txt') body.set(field, new File(['Not damaged'], value.name, { type: value.type }));
          }
        }
        return send.call(this, body);
      };
    });
    const answer = page.waitForResponse((r) => /action=upload/.test(r.url()));
    await picker.setInputFiles({ name: 'other.txt', mimeType: 'text/plain', buffer: Buffer.from('not damaged') });
    const refused = await answer;
    expect(refused.status()).toBe(422);
    expect((await refused.json()).code).toBe('CHECKSUM_MISMATCH');
    // The operations centre folds itself to a badge; the reason is inside it.
    await page.getByTestId('opc-count').first().click();
    await expect(page.getByText(/did not arrive as it was sent/).first()).toBeVisible({ timeout: 10_000 });
    expect(fs.existsSync(path.join(storageRoot(MOUNT), 'other.txt'))).toBe(false);
  });
});
