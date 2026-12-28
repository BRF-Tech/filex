/**
 * 579 - who is editing a file, in a real browser.
 *
 * Somebody else's program takes a lock on a document. The explorer marks the
 * row in all three views and the details panel says who and since when, in
 * light and in dark. The mark comes and goes without a reload. Removing the
 * lock asks first, and the holder's next renewal is told the lock is gone.
 * The switch and the limit are on Admin → Settings → General.
 */
import { test, expect, type APIRequestContext, type Page } from '@playwright/test';
import { apiLogin, openSignedIn } from '../helpers/auth';
import { setAccountViewMode } from '../helpers/prefs';
import { dropStorageByName, newAuthedRequest, seedLocalStorage } from '../helpers/seed';

const SHOTS = process.env.E2E_SHOTS ?? '';
const stamp = Date.now();
const STORAGE = `e2e-editing-${stamp}`;
const DOC = `${STORAGE}://Budget.docx`;
const FREE = `${STORAGE}://Notes.txt`;
const OTHER = { email: `ece-${stamp}@example.com`, password: 'e2e-editing-pass', display_name: 'Ece Demir' };

let admin: APIRequestContext;
let other: APIRequestContext;

test.beforeAll(async ({ playwright, baseURL }) => {
  admin = await newAuthedRequest(playwright, baseURL ?? '');
  await seedLocalStorage(admin, STORAGE, `/tmp/filex-${STORAGE}`);
  for (const path of [DOC, FREE]) {
    const res = await admin.post('/api/files/manager?action=upload', {
      multipart: {
        path: `${STORAGE}://`,
        'file[]': { name: path.split('://')[1], mimeType: 'application/octet-stream', buffer: Buffer.from('x\n') },
      },
    });
    expect(res.ok(), `${path}: ${res.status()} ${await res.text()}`).toBeTruthy();
  }
  const made = await admin.post('/api/admin/users', { data: { ...OTHER, role: 'user' } });
  expect(made.ok(), `user: ${made.status()} ${await made.text()}`).toBeTruthy();
  other = await playwright.request.newContext({ baseURL });
  await apiLogin(other, OTHER.email, OTHER.password);
});

test.afterAll(async () => {
  await dropStorageByName(admin, STORAGE);
  await other?.dispose();
  await admin?.dispose();
});

async function take(): Promise<string> {
  const res = await other.post('/api/files/locks', { data: { path: DOC, client: 'mount', label: 'ECE-LAPTOP' } });
  expect(res.ok(), `take: ${res.status()} ${await res.text()}`).toBeTruthy();
  return (await res.json()).token as string;
}

const at = (page: Page, path: string) => page.locator(`[data-fe-path="${path}"]`).first();
const mark = (page: Page, path: string) => at(page, path).locator('.fe-applock');

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/579-${name}.png` });
}

test('the mark comes and goes without a reload, and the details panel can remove the lock', async ({ page }) => {
  test.setTimeout(120_000);
  await page.setViewportSize({ width: 1360, height: 820 });
  await setAccountViewMode(admin, 'list');
  // The lock is taken once the page hears its folder: who is in it is the
  // first thing the server tells a page that listens.
  const hears = new Promise<void>((resolve) => {
    page.on('websocket', (ws) => ws.on('framereceived', (f) => {
      if (String(f.payload).includes('"presence"')) resolve();
    }));
  });
  await openSignedIn(page, `/drive/explore?storage=${encodeURIComponent(STORAGE)}`);
  await at(page, DOC).waitFor({ timeout: 25_000 });
  await expect(mark(page, DOC)).toHaveCount(0);
  await Promise.race([hears, page.waitForTimeout(15_000)]);

  const token = await take();
  await expect(mark(page, DOC)).toBeVisible({ timeout: 15_000 });
  await expect(mark(page, DOC)).toHaveAttribute('aria-label', /Ece Demir/);
  await expect(mark(page, DOC)).not.toHaveAttribute('aria-label', /ECE-LAPTOP/);
  await expect(mark(page, FREE)).toHaveCount(0);

  await at(page, DOC).locator('.fe-list__check').first().click();
  const toggle = page.getByTestId('tabs-inspector');
  if ((await toggle.getAttribute('aria-pressed')) !== 'true') await toggle.click();
  const note = page.getByTestId('inspector-editing');
  await expect(note).toContainText('Ece Demir');
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await shot(page, `list-${scheme}`);
  }

  // Asked first: the lock stands until the second press.
  await page.getByTestId('inspector-unlock').click();
  await expect(note.locator('.fe-inspector__lock-ask')).toBeVisible();
  await shot(page, 'remove-dark');
  expect((await (await admin.get(`/api/files/locks?path=${encodeURIComponent(DOC)}`)).json()).lock).not.toBeNull();
  await page.getByTestId('inspector-unlock').click();
  await expect(note).toHaveCount(0, { timeout: 15_000 });
  await expect(mark(page, DOC)).toHaveCount(0, { timeout: 15_000 });
  const renewed = await (await other.post('/api/files/locks/renew', { data: { tokens: [token] } })).json();
  expect(renewed.locks[0].lost).toBe('broken');

  // Taken again and let go of by its holder: the same, with nobody pressing.
  const again = await take();
  await expect(mark(page, DOC)).toBeVisible({ timeout: 15_000 });
  await other.post('/api/files/locks/release', { data: { tokens: [again] } });
  await expect(mark(page, DOC)).toHaveCount(0, { timeout: 15_000 });
});

test('the grid and the gallery carry the same mark, inside their card', async ({ page }) => {
  test.setTimeout(120_000);
  await page.setViewportSize({ width: 1360, height: 820 });
  const token = await take();
  try {
    for (const view of ['grid', 'gallery'] as const) {
      await setAccountViewMode(admin, view);
      if (view === 'grid') await openSignedIn(page, `/drive/explore?storage=${encodeURIComponent(STORAGE)}`);
      else await page.reload();
      await expect(mark(page, DOC)).toBeVisible({ timeout: 25_000 });
      await expect(mark(page, DOC)).toHaveAttribute('aria-label', /Ece Demir/);
      const card = (await at(page, DOC).boundingBox())!;
      const box = (await mark(page, DOC).boundingBox())!;
      expect(box.x).toBeGreaterThanOrEqual(card.x);
      expect(box.x + box.width).toBeLessThanOrEqual(card.x + card.width + 1);
      for (const scheme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme: scheme });
        await shot(page, `${view}-${scheme}`);
      }
    }
  } finally {
    await setAccountViewMode(admin, 'list');
    await other.post('/api/files/locks/release', { data: { tokens: [token] } });
  }
});

test('the switch and the limit are among the server defaults', async ({ page }) => {
  await openSignedIn(page, '/admin/settings');
  const on = page.getByTestId('instance-setting-file_locks.enabled');
  const limit = page.getByTestId('instance-setting-file_locks.per_user');
  await expect(on).toBeVisible({ timeout: 20_000 });
  await expect(limit.locator('input')).toHaveValue('500');
  await limit.scrollIntoViewIfNeeded();
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await shot(page, `settings-${scheme}`);
  }
});
