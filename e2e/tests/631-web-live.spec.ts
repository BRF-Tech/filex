/**
 * 630 - what the web does live in and around an encrypted folder
 * (docs/E2E-ENCRYPTION.md → Live notes), in real browsers against a real
 * server:
 *
 *   1. a file on screen is loaded again when it was changed, without a word
 *      from the person looking at it, in both kinds of folder;
 *   2. a text another program holds is shown; "Ask to edit together" reaches
 *      the person who has it open, and editing starts here once it is free;
 *   3. the folder gets a new key: the other page locks, says why, and the new
 *      password opens it.
 */
import { test, expect, type APIRequestContext, type Browser, type Page } from '@playwright/test';
import { ADMIN_EMAIL, ADMIN_PASSWORD, apiLogin, openSignedIn } from '../helpers/auth';
import { dropStorageByName, newAuthedRequest, seedLocalStorage } from '../helpers/seed';
import { readWebPrefs, restoreWebPrefs, setAccountViewMode, WEB_PREFS_URL } from '../helpers/prefs';
import { enterFolder, settled } from '../helpers/stable';
import { createEncryptedFolder, encryptFile, type CreatedFolder } from '../../packages/core/src/lib/e2ecrypto';

const PW = 'correct horse battery staple';
const PW2 = 'another horse battery staple';
const ADMIN = { email: ADMIN_EMAIL, password: ADMIN_PASSWORD };
const BORA = { email: 'web-live@example.test', password: 'web-live-pw-2027', name: 'Bora' };

test.describe.configure({ mode: 'serial' });

let api: APIRequestContext;
let bora: APIRequestContext;
let store = '';
let prefsBefore: Record<string, unknown> = {};
let made: CreatedFolder;

async function put(dir: string, name: string, body: string) {
  const plain = new TextEncoder().encode(body);
  const buffer = dir === 'Kasa' ? Buffer.from(await encryptFile(made.fmk, plain.buffer as ArrayBuffer)) : Buffer.from(plain);
  await raw(dir, name, buffer);
}
async function raw(dir: string, name: string, buffer: Buffer) {
  const r = await api.post('/api/files/manager?action=upload', {
    multipart: { path: `${store}://${dir}`, 'file[]': { name, mimeType: 'application/octet-stream', buffer } },
  });
  expect(r.ok(), `upload ${name}: ${r.status()}`).toBe(true);
}
function row(page: Page, name: string) {
  return page.locator('.fe-list__row[data-fe-path]').filter({ has: page.locator('.fe-list__name', { hasText: name }) }).first();
}
async function unlock(page: Page, password: string) {
  const lock = page.locator('.fe-e2e-lock');
  await expect(lock).toBeVisible({ timeout: 20_000 });
  await lock.locator('input[type="password"]').fill(password);
  await lock.getByRole('button', { name: 'Unlock', exact: true }).click();
  await expect(page.locator('.fe-e2e-strip')).toBeVisible({ timeout: 20_000 });
}
async function enter(page: Page, folder: string, who = ADMIN) {
  const signedIn = await page.request.post('/api/auth/login', { data: { email: who.email, password: who.password } });
  expect(signedIn.ok(), `sign-in as ${who.email}`).toBe(true);
  await setAccountViewMode(page.request, 'list');
  await openSignedIn(page, `/drive/explore?storage=${encodeURIComponent(store)}`, who);
  await enterFolder(row(page, folder));
  if (folder === 'Kasa') await unlock(page, PW);
}
const show = async (page: Page, name: string) => (await settled(row(page, name))).dblclick();
const other = async (browser: Browser): Promise<Page> => (await browser.newContext()).newPage();

test.beforeAll(async ({ playwright, baseURL }, info) => {
  const tag = info.project.name.replace(/[^a-z]/g, '').slice(0, 8) || 'x';
  store = `e2e-630live-${tag}-${Date.now()}`;
  api = await newAuthedRequest(playwright, baseURL ?? '');
  await seedLocalStorage(api, store, `/tmp/filex-${store}`, { rbac_enabled: true });
  prefsBefore = await readWebPrefs(api);
  expect((await api.put(WEB_PREFS_URL, { data: { prefs: { ...prefsBefore, locale: 'en' } } })).ok()).toBe(true);
  // filex's own table for a .csv: where a Document Server is connected the
  // file would open in ONLYOFFICE (199), which shows the version it opened.
  expect((await api.put('/api/me/open-with/csv', { data: { handler: 'builtin' } })).ok()).toBe(true);
  made = await createEncryptedFolder(PW);
  for (const name of ['Plain', 'Kasa']) {
    expect((await api.post('/api/files/manager?action=newfolder', { data: { path: `${store}://`, name } })).ok()).toBe(true);
  }
  await raw('Kasa', '.filex-e2e.json', Buffer.from(JSON.stringify(made.marker)));
  for (const dir of ['Plain', 'Kasa']) {
    await put(dir, 'list.csv', 'fruit\nelma');
    await put(dir, 'held.txt', 'held text');
  }
  await api.post('/api/admin/users', { data: { email: BORA.email, password: BORA.password, display_name: BORA.name, role: 'user' } });
  const listed = await (await api.get('/api/admin/users')).json();
  const users = (Array.isArray(listed) ? listed : (listed.users ?? listed.items ?? [])) as { id: number; email: string }[];
  const user = users.find((u) => u.email === BORA.email)!;
  const grant = await api.post('/api/files/permissions', { data: { path: `${store}://`, user_id: user.id, level: 'editor', is_dir: true } });
  expect(grant.ok(), `grant: ${grant.status()}`).toBe(true);
  bora = await playwright.request.newContext({ baseURL });
  await apiLogin(bora, BORA.email, BORA.password);
});
test.afterAll(async () => {
  await api.delete('/api/me/open-with/csv');
  await restoreWebPrefs(api, prefsBefore);
  await dropStorageByName(api, store);
  await bora.dispose();
  await api.dispose();
});

for (const folder of ['Plain', 'Kasa']) {
  test(`a file on screen follows its new version: ${folder}`, async ({ page }) => {
    test.setTimeout(120_000);
    await enter(page, folder);
    await show(page, 'list.csv');
    const viewer = page.locator('.fe-viewer');
    await expect(viewer).toContainText('elma', { timeout: 30_000 });
    // The version on screen is known a moment after it is opened.
    await page.waitForTimeout(3000);
    await put(folder, 'list.csv', 'fruit\nelma\narmut');
    await expect(viewer).toContainText('armut', { timeout: 45_000 });
    await expect(page.getByTestId('outside-note')).toBeVisible();
  });
}

test('a text another program holds: shown, asked for, and edited once it is free', async ({ page, browser }) => {
  test.setTimeout(180_000);
  const b = await other(browser);
  const doc = `${store}://Kasa/held.txt`;
  const taken = await bora.post('/api/files/locks', { data: { path: doc, client: 'mount', label: 'BORA-LAPTOP' } });
  expect(taken.ok(), `take: ${taken.status()}`).toBe(true);
  const { token } = (await taken.json()) as { token: string };
  try {
    await enter(b, 'Kasa', BORA);
    await enter(page, 'Kasa');
    await show(page, 'held.txt');
    await expect(page.getByTestId('together-refused')).toContainText('Bora', { timeout: 30_000 });
    await expect(page.locator('.fe-viewer')).toContainText('held text');
    await expect(page.getByTestId('together')).toHaveCount(0);

    await page.getByTestId('held-ask').click();
    await expect(page.getByTestId('held-asked')).toContainText('Shown to Bora', { timeout: 15_000 });
    await expect(b.locator('.fe-toast')).toContainText('wants to edit held.txt', { timeout: 15_000 });

    await bora.post('/api/files/locks/release', { data: { tokens: [token] } });
    await expect(page.getByTestId('together')).toHaveAttribute('data-phase', 'live', { timeout: 60_000 });
  } finally {
    await bora.post('/api/files/locks/release', { data: { tokens: [token] } });
    await b.context().close();
  }
});

test('a new folder key locks the folder on the other page, which asks for the new password', async ({ page, browser }) => {
  test.setTimeout(180_000);
  const b = await other(browser);
  try {
    await enter(page, 'Kasa');
    await enter(b, 'Kasa', BORA);
    await page.getByTestId('e2e-settings-open').click();
    await page.getByTestId('e2e-password-open').click();
    await page.getByTestId('e2e-password-current').fill(PW);
    await page.getByTestId('e2e-password-new').fill(PW2);
    await page.getByTestId('e2e-password-new2').fill(PW2);
    await page.getByTestId('e2e-password-rotate').check();
    await page.getByTestId('e2e-password-ack').check();
    await page.getByTestId('e2e-password-submit').click();

    await expect(b.locator('.fe-e2e-lock')).toContainText('password was changed', { timeout: 60_000 });
    await unlock(b, PW2);
    await show(b, 'list.csv');
    await expect(b.locator('.fe-viewer')).toContainText('elma', { timeout: 30_000 });
  } finally {
    await b.context().close();
  }
});
