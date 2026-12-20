/**
 * 429 - the File activity page (GitHub #191; docs/ADMIN-PANEL.md "File
 * activity"), in a real browser against a real multi-tenant filex with two
 * tenants, Acme and Beta, each with a storage of its own:
 *
 *   1. what Acme's administrator does through an API key (an upload, a
 *      folder, a download), what Beta's does, and a write the platform
 *      operator makes over WebDAV are rows of the log, each with its protocol;
 *   2. Acme's administrator reads Acme's rows and nothing else: no tenant
 *      filter, the action and path filters narrow the table, and the CSV
 *      export holds Acme's rows only;
 *   3. the platform operator reads every row - the WebDAV write with its
 *      protocol - and narrows the page to one tenant;
 *   4. the page in English and Turkish, light and dark, as pictures of the
 *      run (test output, not the repository).
 *
 * ⚠ One filex for the spec (helpers/extraInstance): the shared instance is
 * single-tenant on purpose (204-tenancy-off). Needs E2E_FILEX_BIN; a machine
 * without one skips.
 */
import { test, expect, type APIRequestContext, type Browser, type Page } from '@playwright/test';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { ADMIN_EMAIL, ADMIN_PASSWORD, dismissInstallBanner, loginAs } from '../helpers/auth';
import { bootExtraInstance, type ExtraInstance } from '../helpers/extraInstance';
import { pickOption } from '../helpers/choiceSelect';

const BIN = process.env.E2E_FILEX_BIN ?? '';
const ADA = 'ada@acme.example';
const BEA = 'bea@beta.example';
const PW = 'Tenant-admin-429!';
const DENETCI = 'denetci@example.test';

test.describe.configure({ mode: 'serial' });

let filex: ExtraInstance;
let roots: string;
let op: APIRequestContext;
let acme = 0;
let beta = 0;

async function ok<T>(what: string, res: Awaited<ReturnType<APIRequestContext['get']>>): Promise<T> {
  expect(res.ok(), `${what}: ${res.status()} ${await res.text()}`).toBe(true);
  return (await res.json()) as T;
}

async function storage(name: string): Promise<number> {
  const root = path.join(roots, name);
  fs.mkdirSync(root, { recursive: true });
  const made = await ok<{ id: number }>(
    name,
    await op.post('/api/admin/storages', {
      data: {
        name,
        driver: 'local',
        mount_path: root,
        config: { path: root },
        sync_mode: 'fsnotify',
        sync_interval_s: 0,
        enabled: true,
        read_only: false,
        rbac_enabled: false,
      },
    }),
  );
  return made.id;
}

/** An API key of the tenant administrator's own, as a request context. */
async function keyOf(playwright: { request: { newContext(o: object): Promise<APIRequestContext> } }, email: string, realm: string) {
  const session = await playwright.request.newContext({ baseURL: filex.base });
  await ok(`${email} sign-in`, await session.post('/api/auth/login', { data: { email, password: PW, realm } }));
  const { token } = await ok<{ token: string }>(
    `${email} key`,
    await session.post('/api/tokens', { data: { label: 'laptop', scopes: 'read,write' } }),
  );
  await session.dispose();
  expect(token, 'the key is answered once').toBeTruthy();
  return playwright.request.newContext({ baseURL: filex.base, extraHTTPHeaders: { Authorization: `Bearer ${token}` } });
}

type ActivityPage = { total: number; items: Array<{ action: string; path: string; protocol: string; tenant_id?: number }> };

test.beforeAll(async ({ playwright }) => {
  test.skip(!BIN || !fs.existsSync(BIN), 'no binary to boot a multi-tenant instance with (E2E_FILEX_BIN)');
  roots = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-file-activity-'));
  filex = await bootExtraInstance(BIN, { label: 'file-activity', env: { FILEX_MULTI_TENANT: '1', FILEX_DAV: '1' } });
  op = await playwright.request.newContext({ baseURL: filex.base });
  await ok('operator sign-in', await op.post('/api/auth/login', { data: { email: ADMIN_EMAIL, password: ADMIN_PASSWORD } }));

  for (const [slug, name, email] of [
    ['acme', 'Acme', ADA],
    ['beta', 'Beta', BEA],
  ]) {
    const made = await ok<{ id: number }>(slug, await op.post('/api/admin/providers/', { data: { slug, name, realm: slug, auth_type: 'local', enabled: true } }));
    const st = await storage(`${slug}-files`);
    await ok(`${slug} link`, await op.post(`/api/admin/providers/${made.id}/storages`, { data: { storage_id: st } }));
    await ok(`${slug} admin`, await op.post('/api/admin/users', { data: { email, password: PW, role: 'admin', provider_id: made.id } }));
    if (slug === 'acme') acme = made.id;
    else beta = made.id;
  }
  await storage('ops-files');
  await ok('Turkish operator', await op.post('/api/admin/users', { data: { email: DENETCI, password: PW, role: 'admin', locale: 'tr', display_name: 'Denetçi' } }));

  // 1. Acme: an upload, a folder and a download through an API key.
  const ada = await keyOf(playwright, ADA, 'acme');
  await ok('upload', await ada.post('/api/ai/upload', { data: { path: 'acme-files://reports/q1.txt', content: 'quarter one' } }));
  await ok('mkdir', await ada.post('/api/ai/mkdir', { data: { path: 'acme-files://reports/archive' } }));
  const got = await ada.get('/api/ai/download?path=' + encodeURIComponent('acme-files://reports/q1.txt'));
  expect(got.status()).toBe(200);
  expect(await got.text()).toBe('quarter one');
  await ada.dispose();
  // Beta: an upload of its own.
  const bea = await keyOf(playwright, BEA, 'beta');
  await ok('beta upload', await bea.post('/api/ai/upload', { data: { path: 'beta-files://plans/p.txt', content: 'plan' } }));
  await bea.dispose();
  // The operator, over WebDAV, with an API key as the password.
  const davKey = await ok<{ token: string }>('operator key', await op.post('/api/tokens', { data: { label: 'webdav', scopes: 'read,write' } }));
  const dav = await op.fetch(`${filex.base}/dav/ops-files/w.txt`, {
    method: 'PUT',
    data: 'over webdav',
    headers: { Authorization: 'Basic ' + Buffer.from(`${ADMIN_EMAIL}:${davKey.token}`).toString('base64') },
  });
  expect([201, 204], `WebDAV PUT: ${dav.status()} ${await dav.text()}`).toContain(dav.status());

  // The rows are written off the request path: wait for all five.
  await expect
    .poll(async () => (await ok<ActivityPage>('log', await op.get('/api/admin/file-activity?page_size=50'))).total, { timeout: 20_000 })
    .toBeGreaterThanOrEqual(5);
});

test.afterAll(async () => {
  await op?.dispose();
  await filex?.stop();
  if (roots) fs.rmSync(roots, { recursive: true, force: true });
});

const table = (page: Page) => page.locator('[data-table-id="admin.file-activity"]');
const rows = (page: Page) => table(page).locator('[role="row"]').filter({ hasText: /\/\w/ });

async function signedIn(browser: Browser, email?: string, realm?: string, colorScheme: 'light' | 'dark' = 'light'): Promise<Page> {
  const context = await browser.newContext({ baseURL: filex.base, acceptDownloads: true, colorScheme, viewport: { width: 1440, height: 900 } });
  const page = await context.newPage();
  await page.addInitScript(() => localStorage.setItem('filex.tourDone', '1'));
  if (!email) {
    await loginAs(page);
    return page;
  }
  if (!realm) {
    await loginAs(page, email, PW);
    return page;
  }
  await dismissInstallBanner(page);
  await page.goto('/admin/login');
  await page.getByTestId('login-realm').fill(realm!);
  await page.getByLabel(/e-?mail|kullanıcı adı/i).fill(email);
  await page.getByLabel(/password|parola/i).fill(PW);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await page.waitForURL(/\/admin\/(home|dashboard)([?#]|$)/);
  return page;
}

test('the log has each operation once, with its protocol and its tenant', async () => {
  const all = await ok<ActivityPage>('log', await op.get('/api/admin/file-activity?page_size=50'));
  const said = all.items.map((r) => `${r.action} ${r.path} ${r.protocol}`);
  expect(said).toEqual(
    expect.arrayContaining([
      'create /reports/q1.txt api',
      'mkdir /reports/archive api',
      'download /reports/q1.txt api',
      'create /plans/p.txt api',
      'create /w.txt webdav',
    ]),
  );
  expect(said.filter((s) => s.startsWith('download /reports/q1.txt')), 'one download').toHaveLength(1);
  for (const r of all.items.filter((x) => x.path.startsWith('/reports'))) expect(r.tenant_id).toBe(acme);
  for (const r of all.items.filter((x) => x.path.startsWith('/plans'))) expect(r.tenant_id).toBe(beta);
});

test('a tenant’s administrator reads their tenant’s rows, filters them and exports them', async ({ browser }) => {
  const page = await signedIn(browser, ADA, 'acme');
  await page.goto('/admin/file-activity');
  await expect(rows(page).filter({ hasText: '/reports/q1.txt' }).first()).toBeVisible({ timeout: 20_000 });
  await expect(rows(page)).toHaveCount(3);
  await expect(table(page).getByText('/plans/p.txt')).toHaveCount(0);
  await expect(table(page).getByText('/w.txt')).toHaveCount(0);
  await expect(page.getByTestId('file-activity-tenant'), 'no tenant filter for a tenant').toHaveCount(0);

  await pickOption(page.getByTestId('file-activity-action'), 'download');
  await expect(rows(page)).toHaveCount(1);
  await expect(rows(page).first()).toContainText('downloaded');
  await pickOption(page.getByTestId('file-activity-action'), '');
  await expect(rows(page)).toHaveCount(3);
  await page.getByTestId('file-activity-path').locator('input').fill('archive');
  await expect(rows(page)).toHaveCount(1);
  await expect(rows(page).first()).toContainText('folder created');
  await page.getByTestId('file-activity-path').locator('input').fill('');
  await expect(rows(page)).toHaveCount(3);

  const [dl] = await Promise.all([page.waitForEvent('download'), page.getByTestId('file-activity-csv').click()]);
  expect(dl.suggestedFilename()).toMatch(/^file-activity-.*\.csv$/);
  const csv = fs.readFileSync((await dl.path())!, 'utf8');
  const lines = csv.trim().split(/\r?\n/);
  expect(lines[0]).toMatch(/^id,time,tenant_id,user,/);
  expect(lines).toHaveLength(4);
  expect(csv).toContain('/reports/q1.txt');
  expect(csv).not.toContain('/plans/');
  expect(csv).not.toContain('/w.txt');
  await page.context().close();
});

test('the platform operator reads every row and narrows to a tenant', async ({ browser }) => {
  const page = await signedIn(browser);
  await page.goto('/admin/file-activity');
  const davRow = rows(page).filter({ hasText: '/w.txt' });
  await expect(davRow).toHaveCount(1, { timeout: 20_000 });
  await expect(davRow).toContainText('WebDAV');
  await expect(rows(page).filter({ hasText: '/plans/p.txt' })).toHaveCount(1);
  await expect(rows(page).filter({ hasText: '/reports/q1.txt' })).toHaveCount(2);

  await pickOption(page.getByTestId('file-activity-tenant'), String(beta));
  await expect(rows(page)).toHaveCount(1);
  await expect(rows(page).first()).toContainText('/plans/p.txt');
  await pickOption(page.getByTestId('file-activity-protocol'), 'webdav');
  await expect(rows(page)).toHaveCount(0);
  await page.context().close();
});

test('pictures: the page in English and Turkish, light and dark', async ({ browser }) => {
  // Four sign-ins and eight pictures, the first behind the writer's batch: 30 s
  // was the whole budget, and a busy WebKit ran out of it at the last click.
  test.setTimeout(90_000);
  for (const [who, lang] of [
    [undefined, 'en'],
    [DENETCI, 'tr'],
  ] as const) {
    for (const scheme of ['light', 'dark'] as const) {
      const page = await signedIn(browser, who, undefined, scheme);
      await page.goto('/admin/file-activity');
      await expect(rows(page).filter({ hasText: '/w.txt' })).toHaveCount(1, { timeout: 20_000 });
      await expect(page.getByRole('heading', { level: 1, name: lang === 'tr' ? 'Dosya etkinliği' : 'File activity' })).toBeVisible();
      await page.screenshot({ path: test.info().outputPath(`file-activity-${lang}-${scheme}.png`), fullPage: true });
      await rows(page).filter({ hasText: '/w.txt' }).click();
      await expect(page.getByTestId('file-activity-detail')).toBeVisible();
      // The dialog fades in: the picture is of where it lands.
      await page.screenshot({ path: test.info().outputPath(`file-activity-${lang}-${scheme}-detail.png`), animations: 'disabled' });
      await page.context().close();
    }
  }
});
