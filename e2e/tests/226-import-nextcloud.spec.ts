/**
 * 226 - "Import from Nextcloud" as an ordinary person walks it, in a real
 * browser (docs/IMPORT-NEXTCLOUD.md):
 *
 *   1. from the "New" menu: an address on the internal network is refused until
 *      the administrator allows it; then the sign-in at the other server, the
 *      folder, the place here, and the import, which is on screen while it runs
 *      and says at its end what was skipped and what could not be copied;
 *   2. from the account settings, at a phone's width: run again brings what
 *      changed and what failed, and nothing else;
 *   3. switched off by the administrator, the entry is gone.
 *
 * The other server is helpers/fakeNextcloud; a real Nextcloud is e2e/realenv's
 * `import` stage. What arrives is read from the storage's own disk. With
 * E2E_SHOTS=<dir>, each step is written there in light and dark.
 */
import fs from 'node:fs';
import path from 'node:path';
import { test, expect, type APIRequestContext, type Locator, type Page } from '@playwright/test';
import { openSignedIn } from '../helpers/auth';
import { startFakeNextcloud, type FakeNextcloud } from '../helpers/fakeNextcloud';
import { pickRowAction } from '../helpers/rowMenu';
import { dropStorageByName, newAuthedRequest, seedLocalStorage, storageRoot } from '../helpers/seed';

const STAMP = Date.now();
const STORE = `e2e-import-${STAMP}`;
const MOUNT = `/tmp/filex-${STORE}`;
const MOVER = { email: `mover-${STAMP}@local.test`, password: 'Mover-Import-2468' };
const DAY = new Date('2024-03-05T06:07:08Z');
const INTO = 'From Nextcloud';

test.describe.configure({ mode: 'serial' });
test.use({ viewport: { width: 1280, height: 860 }, locale: 'en-US' });

let cloud: FakeNextcloud;
let admin: APIRequestContext;
let moverId = 0;

async function set(values: Record<string, unknown>) {
  const r = await admin.patch('/api/admin/instance-settings', { data: values });
  expect(r.status(), await r.text()).toBe(200);
}

test.beforeAll(async ({ playwright, baseURL, request }) => {
  cloud = await startFakeNextcloud();
  cloud.put('readme.txt', 'read me', DAY);
  cloud.put('Photos/summer.txt', 'summer', DAY);
  cloud.put('Photos/çiçek & böcek.txt', 'çiçek', DAY);
  cloud.put('Documents/plan.txt', 'their plan', DAY);
  cloud.put('Documents/offer.txt', 'the offer', DAY);
  cloud.mkdir('Empty');
  cloud.refuse('Documents/offer.txt', true);

  admin = await newAuthedRequest(playwright, baseURL ?? '');
  await seedLocalStorage(request, STORE, MOUNT);
  const mine = path.join(storageRoot(MOUNT), INTO, 'Documents');
  fs.mkdirSync(mine, { recursive: true });
  fs.writeFileSync(path.join(mine, 'plan.txt'), 'my own plan');
  const made = await admin.post('/api/admin/users', { data: { ...MOVER, role: 'user' } });
  expect(made.ok(), `the user: ${made.status()} ${await made.text()}`).toBeTruthy();
  const row = (await made.json()) as { id?: number; user?: { id?: number } };
  moverId = Number(row.id ?? row.user?.id ?? 0);
  await set({ 'import.allow_private': false, 'import.enabled': true });
});

test.afterAll(async ({ request }) => {
  // The shared server goes back to what it started with.
  if (admin) {
    await set({ 'import.allow_private': false, 'import.enabled': true });
    if (moverId) await admin.delete(`/api/admin/users/${moverId}`).catch(() => undefined);
    await admin.dispose();
  }
  await dropStorageByName(request, STORE);
  await cloud?.stop();
});

/** Every file here below the import's folder, with its bytes; `name/` for a folder. */
function here(): Record<string, string> {
  const top = path.join(storageRoot(MOUNT), INTO);
  const out: Record<string, string> = {};
  const walk = (rel: string) => {
    for (const e of fs.readdirSync(path.join(top, rel), { withFileTypes: true })) {
      const p = rel ? `${rel}/${e.name}` : e.name;
      if (e.isDirectory()) {
        out[`${p}/`] = '';
        walk(p);
      } else out[p] = fs.readFileSync(path.join(top, p), 'utf8');
    }
  };
  walk('');
  return out;
}

/** A picture in light and dark for a person to look at (nothing asserts on it). */
async function shot(page: Page, name: string) {
  if (!process.env.E2E_SHOTS) return;
  for (const colorScheme of ['dark', 'light'] as const) {
    await page.emulateMedia({ colorScheme });
    await page.screenshot({ path: path.join(process.env.E2E_SHOTS, `226-${name}-${colorScheme}.png`) });
  }
}

/** Nothing of the panel reaches past its own width. */
async function fits(panel: Locator) {
  const over = await panel.evaluate((el) => el.scrollWidth - el.clientWidth);
  expect(over, 'the panel is wider than its place').toBeLessThanOrEqual(1);
}

async function openFromNewMenu(page: Page): Promise<Locator> {
  await openSignedIn(page, `/drive/explore#${STORE}://`, MOVER);
  await page.getByTestId('sidenav-new').click();
  await page.getByTestId('new-import').click();
  const panel = page.getByTestId('import-panel');
  await expect(panel).toBeVisible();
  return panel;
}

test('from the New menu: sign in there, choose, and everything that can come arrives', async ({ page }) => {
  test.setTimeout(120_000);
  const panel = await openFromNewMenu(page);
  await page.getByTestId('import-new').click();
  await page.getByTestId('import-address').fill(cloud.origin);

  // Plain http, inside the network: the administrator's call.
  await page.getByTestId('import-connect').click();
  await expect(page.getByTestId('import-error')).toBeVisible();
  await expect(panel).toHaveAttribute('data-step', 'address');
  await shot(page, '1-refused');
  await set({ 'import.allow_private': true });
  await page.getByTestId('import-connect').click();

  // The person signs in at the other server, in a page of its own.
  const link = page.getByTestId('import-open-login');
  await expect(link).toHaveAttribute('href', `${cloud.origin}/index.php/login/v2/flow/abc`);
  await shot(page, '2-allow');
  const [there] = await Promise.all([page.waitForEvent('popup'), link.click()]);
  await there.getByRole('button', { name: 'Grant access' }).click();
  await expect(there.getByText('Account connected')).toBeVisible();
  await there.close();

  const folders = page.getByTestId('import-folders');
  await expect(folders.getByRole('button')).toHaveText(['Documents', 'Empty', 'Photos'], { timeout: 20_000 });
  await shot(page, '3-folder');
  await page.getByTestId('import-choose-folder').click();

  await page.getByTestId('import-into').fill(INTO);
  await expect(page.getByTestId('import-target')).toContainText(`${STORE}/${INTO}`);
  await page.getByTestId('import-keep').check();
  await fits(panel);
  await shot(page, '4-target');

  const release = cloud.hold('readme.txt');
  await page.getByTestId('import-start').click();
  await expect(panel).toHaveAttribute('data-step', 'home');
  await expect(panel.getByText(/^\d of 5 files$/)).toBeVisible({ timeout: 20_000 });
  await shot(page, '5-running');
  release();
  await expect(panel).toContainText('1 could not be copied', { timeout: 30_000 });
  await expect(panel).toContainText('3 files here');
  await expect(panel).toContainText('1 skipped');
  await shot(page, '6-result');

  expect(here()).toEqual({
    'readme.txt': 'read me',
    'Photos/': '',
    'Photos/summer.txt': 'summer',
    'Photos/çiçek & böcek.txt': 'çiçek',
    'Documents/': '',
    'Documents/plan.txt': 'my own plan',
    'Empty/': '',
  });
  const summer = fs.statSync(path.join(storageRoot(MOUNT), INTO, 'Photos/summer.txt'));
  expect(Math.floor(summer.mtimeMs / 1000), 'the day it was last changed there').toBe(DAY.getTime() / 1000);

  await pickRowAction(panel.getByRole('row').filter({ hasText: '1 could not be copied' }), 'Files not copied');
  const missing = panel.getByRole('row').filter({ hasText: 'Documents/offer.txt' });
  await expect(missing).toContainText('Nextcloud could not give it');
  await shot(page, '7-not-copied');
  expect(cloud.writes, 'the other server is only read').toEqual([]);
});

test('from the account settings, on a phone: run again brings only what is new', async ({ page }) => {
  test.setTimeout(90_000);
  cloud.reads();
  cloud.refuse('Documents/offer.txt', false);
  cloud.put('Photos/summer.txt', 'summer, retouched', new Date('2024-04-01T00:00:00Z'));

  await page.setViewportSize({ width: 390, height: 844 });
  await openSignedIn(page, '/drive/explore?settings=1', MOVER);
  await page.getByTestId('user-settings-tab-import').click();
  const panel = page.getByTestId('user-settings-import').getByTestId('import-panel');
  const job = panel.getByRole('row').filter({ hasText: '1 could not be copied' });
  await expect(job).toBeVisible();
  await fits(panel);
  await shot(page, '8-phone');

  await pickRowAction(job, 'Run again');
  await expect(panel).toContainText('4 files here', { timeout: 30_000 });
  await expect(panel).not.toContainText('could not be copied');
  expect(cloud.reads(), 'a file that is here is not downloaded again').toEqual(['Documents/offer.txt', 'Photos/summer.txt']);
  const now = here();
  expect(now['Documents/offer.txt']).toBe('the offer');
  expect(now['Photos/summer.txt']).toBe('summer, retouched');
  expect(now['Documents/plan.txt']).toBe('my own plan');
  expect(cloud.writes).toEqual([]);
});

test('switched off by the administrator, it is not offered', async ({ page }) => {
  await set({ 'import.enabled': false });
  await openSignedIn(page, `/drive/explore#${STORE}://`, MOVER);
  await page.getByTestId('sidenav-new').click();
  await expect(page.getByRole('menuitem').first()).toBeVisible();
  await expect(page.getByTestId('new-import')).toHaveCount(0);
});
