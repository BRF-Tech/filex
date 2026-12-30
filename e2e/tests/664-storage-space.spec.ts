/**
 * 664 - Admin → Storage space (GitHub #212, docs/QUOTAS.md "What fills a
 * quota, and the open uploads"), in a real browser against a real multi-tenant
 * filex with two tenants and an unfinished upload in each:
 *
 *   1. the platform operator sees both uploads, then one tenant's half alone;
 *   2. a tenant's administrator sees their own tenant, with figures that add
 *      up, and nothing of the other one;
 *   3. they cancel their upload: a warning first, then its space is free on
 *      the page at once, and the upload's next part is refused.
 *
 * ⚠ One filex for the spec (helpers/extraInstance): the shared instance is
 * single-tenant on purpose (204-tenancy-off). Needs E2E_FILEX_BIN; a machine
 * without one skips.
 */
import { test, expect, type APIRequestContext, type Browser, type Page } from '@playwright/test';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { ADMIN_EMAIL, ADMIN_PASSWORD, dismissInstallBanner } from '../helpers/auth';
import { bootExtraInstance, type ExtraInstance } from '../helpers/extraInstance';
import { pickOption } from '../helpers/choiceSelect';

const BIN = process.env.E2E_FILEX_BIN ?? '';
const PW = 'Storage-space-664!';
const CHUNK = 1_000_000;
const SIZE = 4 * CHUNK;

test.describe.configure({ mode: 'serial' });

let filex: ExtraInstance;
let roots: string;
let op: APIRequestContext;
const people: Record<string, APIRequestContext> = {};
const tenants: Record<string, number> = {};
const uploads: Record<string, string> = {};

async function ok<T>(what: string, res: Awaited<ReturnType<APIRequestContext['get']>>): Promise<T> {
  expect(res.ok(), `${what}: ${res.status()} ${await res.text()}`).toBe(true);
  return (await res.json()) as T;
}

const putPart = (slug: string, n: number) =>
  people[slug].put(`/api/files/upload/${uploads[slug]}`, {
    headers: { 'Content-Range': `bytes ${n * CHUNK}-${(n + 1) * CHUNK - 1}/${SIZE}`, 'Content-Type': 'application/octet-stream' },
    data: Buffer.alloc(CHUNK, n + 1),
  });

test.beforeAll(async ({ playwright }) => {
  test.skip(!BIN || !fs.existsSync(BIN), 'no binary to boot a multi-tenant instance with (E2E_FILEX_BIN)');
  roots = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-storage-space-'));
  filex = await bootExtraInstance(BIN, { label: 'storage-space', env: { FILEX_MULTI_TENANT: '1' } });
  op = await playwright.request.newContext({ baseURL: filex.base });
  await ok('operator sign-in', await op.post('/api/auth/login', { data: { email: ADMIN_EMAIL, password: ADMIN_PASSWORD } }));
  for (const [slug, name] of [['acme', 'Acme'], ['globex', 'Globex']]) {
    const made = await ok<{ id: number }>(
      slug,
      await op.post('/api/admin/providers/', { data: { slug, name, realm: slug, auth_type: 'local', enabled: true, quota_bytes: 10 * SIZE } }),
    );
    tenants[slug] = made.id;
    const root = path.join(roots, slug);
    fs.mkdirSync(root, { recursive: true });
    const storage = await ok<{ id: number }>(
      `${slug} storage`,
      await op.post('/api/admin/storages', {
        data: { name: `${slug}-files`, driver: 'local', mount_path: root, config: { path: root }, sync_mode: 'fsnotify', sync_interval_s: 0, enabled: true, read_only: false },
      }),
    );
    await ok(`${slug} link`, await op.post(`/api/admin/providers/${made.id}/storages`, { data: { storage_id: storage.id } }));
    const email = `admin@${slug}.example`;
    await ok(email, await op.post('/api/admin/users', { data: { email, password: PW, role: 'admin', provider_id: made.id } }));
    people[slug] = await playwright.request.newContext({ baseURL: filex.base });
    await ok(`${slug} sign-in`, await people[slug].post('/api/auth/login', { data: { email, password: PW, realm: slug } }));
    const begun = await ok<{ id: string }>(
      `${slug} upload`,
      await people[slug].post('/api/files/upload/begin', { data: { path: `${slug}-files://`, name: `${slug}-video.mp4`, size: SIZE, chunk_size: CHUNK } }),
    );
    uploads[slug] = begun.id;
    await ok(`${slug} part`, await putPart(slug, 0));
  }
});

test.afterAll(async () => {
  for (const p of Object.values(people)) await p.dispose();
  await op?.dispose();
  await filex?.stop();
  if (roots) fs.rmSync(roots, { recursive: true, force: true });
});

const table = (page: Page) => page.locator('[data-table-id="admin.storage-space.uploads"]');

async function storageSpaceOf(browser: Browser, who: APIRequestContext): Promise<Page> {
  const context = await browser.newContext({ baseURL: filex.base, storageState: await who.storageState(), viewport: { width: 1280, height: 900 } });
  const page = await context.newPage();
  await dismissInstallBanner(page);
  await page.addInitScript(() => localStorage.setItem('filex.tourDone', '1'));
  await page.goto('/admin/storage-space');
  await expect(page.getByTestId('space-total')).toBeVisible({ timeout: 20_000 });
  return page;
}

test('the platform operator sees every tenant’s uploads, or one tenant’s', async ({ browser }, info) => {
  const page = await storageSpaceOf(browser, op);
  await expect(table(page)).toContainText('acme-video.mp4');
  await expect(table(page)).toContainText('globex-video.mp4');
  await expect(page.getByTestId('space-pending')).toContainText('8 MB');
  await page.screenshot({ path: info.outputPath('operator.png'), fullPage: true });

  await pickOption(page.getByTestId('space-tenant'), String(tenants.globex));
  await expect(table(page)).not.toContainText('acme-video.mp4');
  await expect(table(page)).toContainText('globex-video.mp4');
  await expect(page.getByTestId('space-pending')).toContainText('4 MB');
  await page.context().close();
});

test('a tenant’s administrator sees their own, and cancels an upload', async ({ browser }, info) => {
  const page = await storageSpaceOf(browser, people.acme);
  await expect(page.getByTestId('space-tenant')).toHaveCount(0);
  await expect(table(page)).toContainText('acme-video.mp4');
  await expect(page.locator('body')).not.toContainText('globex');
  await expect(page.getByTestId('space-total')).toContainText('4 MB');
  await page.screenshot({ path: info.outputPath('tenant.png'), fullPage: true });

  await page.getByTestId(`space-actions-${uploads.acme}`).click();
  await page.getByRole('menuitem', { name: /cancel upload/i }).click();
  await expect(page.getByTestId('space-cancel-warning')).toContainText('cannot be resumed');
  await page.screenshot({ path: info.outputPath('cancel.png') });
  await page.getByTestId('space-cancel-confirm').click();
  await expect(page.getByTestId('space-cancel-warning')).toBeHidden();
  await expect(table(page)).not.toContainText('acme-video.mp4');
  await expect(page.getByTestId('space-pending')).not.toContainText('4 MB');

  const next = await putPart('acme', 1);
  expect(next.status(), 'a cancelled upload took another part').toBe(404);
  await ok('the other tenant’s goes on', await putPart('globex', 1));
  const audit = await ok<unknown>('audit', await op.get('/api/admin/audit?limit=50'));
  expect(JSON.stringify(audit)).toContain('upload.cancel');
  await page.context().close();
});
