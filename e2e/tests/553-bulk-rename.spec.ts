/**
 * Many items given new names at once (task #553): the rule, the preview, one
 * job, and its undo, in the web component an embed mounts - the same explorer
 * every surface draws.
 */
import fs from 'node:fs';
import path from 'node:path';
import { test, expect, type Page } from '@playwright/test';
import { loginAs } from '../helpers/auth';
import { dropStorageByName, seedLocalStorage, storageRoot } from '../helpers/seed';
import { setAccountViewMode } from '../helpers/prefs';

const STORE = `e2e-bulkname-${Date.now()}`;
const MOUNT = `/tmp/filex-${STORE}`;
const dir = (name: string) => path.join(storageRoot(MOUNT), name);
const names = (name: string) => fs.readdirSync(dir(name)).filter((n) => !n.startsWith('.')).sort();

test.beforeAll(async ({ request }) => {
  fs.mkdirSync(dir('Photos'), { recursive: true });
  for (let i = 1; i <= 100; i++) {
    const n = `IMG_${String(i).padStart(3, '0')}.jpg`;
    fs.writeFileSync(path.join(dir('Photos'), n), n);
  }
  fs.mkdirSync(dir('Reports'));
  for (const n of ['draft A.txt', 'draft B.txt', 'draft C.txt', 'B.txt']) fs.writeFileSync(path.join(dir('Reports'), n), n);
  await seedLocalStorage(request, STORE, MOUNT);
});
test.afterAll(async ({ request }) => {
  await dropStorageByName(request, STORE);
});

async function mount(page: Page, folder: string, config: Record<string, unknown> = {}) {
  await setAccountViewMode(page.request, 'list');
  await page.route('**/e2e-host-553', (route) =>
    route.fulfill({
      contentType: 'text/html',
      body: `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<style>html,body,#slot{margin:0;height:100%}</style></head>
<body><div id="slot"></div><script type="module" src="/embed.js"></script></body></html>`,
    }),
  );
  await page.goto('/e2e-host-553');
  await page.evaluate((config) => {
    localStorage.setItem('filex.tourDone', '1');
    // What this browser asked for outranks an embed's `config.locale`.
    window.dispatchEvent(new CustomEvent('filex:embed-locale', { detail: String(config.locale) }));
    const el = document.createElement('filex-explorer') as HTMLElement & { config?: unknown };
    el.style.cssText = 'display:block;height:100%';
    el.config = { apiBase: location.origin, auth: { kind: 'none' }, pathPersist: 'none', fill: true, ...config };
    document.querySelector('#slot')!.append(el);
  }, { theme: 'light', locale: 'en', defaultAdapter: STORE, initialPath: `${STORE}://${folder}`, ...config });
  await expect(page.locator('[data-fe-path]').first()).toBeVisible({ timeout: 15_000 });
}

async function openDialog(page: Page) {
  // Everything in the folder, by the keyboard: Ctrl+A, then F2.
  await page.locator('.fe').first().focus();
  await page.locator('[data-fe-path] .fe-list__col--check').first().click();
  await page.keyboard.press('ControlOrMeta+a');
  await page.keyboard.press('F2');
  const dialog = page.getByRole('dialog');
  await expect(dialog.getByTestId('bulk-rename')).toBeVisible();
  return dialog;
}

test('a hundred files are one job, and go back as one', async ({ page }) => {
  test.setTimeout(120_000); // two jobs of a hundred, each waited for up to 30 s
  await loginAs(page);
  await mount(page, 'Photos');
  const before = names('Photos');
  const dialog = await openDialog(page);
  await dialog.getByTestId('bulk-rename-name').fill('Tatil');
  await expect(dialog.getByTestId('bulk-rename-summary')).toHaveText('100 items will be renamed.');
  await expect(dialog).toContainText('Tatil 001.jpg');
  expect(names('Photos'), 'the preview renames nothing').toEqual(before);

  const jobs: string[] = [];
  page.on('request', (r) => {
    if (r.method() === 'POST' && /action=rename/.test(r.url()) && !/preview/.test(r.url())) jobs.push(r.url());
  });
  await dialog.getByTestId('bulk-rename-submit').click();
  await expect(dialog).toBeHidden();
  await expect(page.locator('.fe-toast__msg')).toHaveText('100 items renamed', { timeout: 30_000 });
  expect(names('Photos')).toEqual(before.map((n) => n.replace('IMG_', 'Tatil ')));
  expect(fs.readFileSync(path.join(dir('Photos'), 'Tatil 042.jpg'), 'utf8')).toBe('IMG_042.jpg');
  expect(jobs).toHaveLength(1);

  await page.locator('.fe-toast__action').click();
  await expect.poll(() => names('Photos'), { timeout: 30_000 }).toEqual(before);
});

test('a name that is taken is shown before anything happens, and stops it', async ({ page }) => {
  await loginAs(page);
  await mount(page, 'Reports');
  const before = names('Reports');
  const dialog = await openDialog(page);
  await dialog.getByTestId('bulk-rename-mode-replace').click();
  await dialog.getByTestId('bulk-rename-find').fill('draft ');
  // B.txt is there and keeps its name: "draft B.txt" cannot have it.
  const row = dialog.locator('[data-problem="taken"]');
  await expect(row).toHaveCount(1);
  await expect(row).toContainText('draft B.txt');
  await expect(dialog.getByTestId('bulk-rename-submit')).toBeDisabled();
  await dialog.getByTestId('bulk-rename-replace').fill('final ');
  await expect(dialog.getByTestId('bulk-rename-summary')).toHaveText('3 items will be renamed.');
  await expect(dialog.getByTestId('bulk-rename-submit')).toBeEnabled();
  await page.keyboard.press('Escape');
  expect(names('Reports')).toEqual(before);
});

for (const [theme, locale, width] of [
  ['light', 'en', 1280],
  ['dark', 'tr', 1280],
  ['dark', 'en', 390],
  ['light', 'tr', 390],
] as const) {
  test(`the dialog, ${theme} ${locale} ${width}`, async ({ page }, testInfo) => {
    await page.setViewportSize({ width, height: 844 });
    await loginAs(page);
    await mount(page, 'Reports', { theme, locale });
    const dialog = await openDialog(page);
    await expect(dialog.getByTestId('bulk-rename-submit')).toBeEnabled();
    await page.waitForTimeout(400); // the dialog fades in
    await page.screenshot({ path: testInfo.outputPath(`number-${theme}-${locale}-${width}.png`) });
    await dialog.getByTestId('bulk-rename-mode-date').click();
    await expect(dialog.getByTestId('bulk-rename-submit')).toBeEnabled();
    await page.screenshot({ path: testInfo.outputPath(`date-${theme}-${locale}-${width}.png`) });
    await dialog.getByTestId('bulk-rename-mode-replace').click();
    await dialog.getByTestId('bulk-rename-find').fill('draft ');
    await expect(dialog.locator('[data-problem="taken"]')).toHaveCount(1);
    await page.screenshot({ path: testInfo.outputPath(`replace-${theme}-${locale}-${width}.png`) });
    const over = await dialog.evaluate((el) => el.scrollWidth - el.clientWidth);
    expect(over, 'the dialog does not scroll sideways').toBeLessThanOrEqual(0);
  });
}
