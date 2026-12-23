/**
 * 136 - an app in one tenant (docs/MULTI-TENANCY.md → Apps in a tenant), in a
 * real browser against a real multi-tenant filex with two tenants:
 *
 *   1. Acme's administrator, in a Turkish panel, gives a setting a value of
 *      Acme's own; the server then has it for Acme, and Beta still reads the
 *      platform's; the platform's password is said to be there, never shown;
 *   2. they answer the app's setup questions for Acme;
 *   3. they switch the app off: it leaves Acme's explorer menu data and stays
 *      in Beta's;
 *   4. the platform operator, on the app's own page in the dark theme, locks a
 *      setting and stops the app in Beta, and Beta's administrator finds both
 *      said and neither offered.
 *
 * ⚠ One filex for the spec (helpers/extraInstance): the shared instance is
 * single-tenant on purpose (204-tenancy-off). Needs E2E_FILEX_BIN.
 */
import { test, expect, type APIRequestContext, type Browser, type Page } from '@playwright/test';
import fs from 'node:fs';
import { ADMIN_EMAIL, ADMIN_PASSWORD, loginAs } from '../helpers/auth';
import { guardFixture } from '../helpers/appPlugin';
import { echoFixture } from '../helpers/echoFixture';
import { bootExtraInstance, type ExtraInstance } from '../helpers/extraInstance';

const BIN = process.env.E2E_FILEX_BIN ?? '';
const ECHO = echoFixture();
const PW = 'Tenant-admin-315!';

test.describe.configure({ mode: 'serial' });

let filex: ExtraInstance;
let op: APIRequestContext;
let appId = 0;
const tenants: Record<string, number> = {};
const admins: Record<string, APIRequestContext> = {};

async function ok<T>(what: string, res: Awaited<ReturnType<APIRequestContext['get']>>): Promise<T> {
  expect(res.ok(), `${what}: ${res.status()} ${await res.text()}`).toBe(true);
  return (await res.text().then((t) => (t ? JSON.parse(t) : {}))) as T;
}

/** echo, with settings a tenant may have and a setup it is asked. */
function manifest(): Record<string, unknown> {
  const m = JSON.parse(fs.readFileSync(ECHO.manifestPath, 'utf8')) as Record<string, unknown>;
  m.permissions = [...(m.permissions as string[]), 'data'];
  m.settings = [
    { key: 'url', type: 'string', label: { en: 'Address', tr: 'Adres' }, tenant_scoped: true },
    { key: 'password', type: 'password', secret: true, label: { en: 'Password', tr: 'Parola' }, tenant_scoped: true },
  ];
  m.setup = { view: 'setup', tenant_scoped: true };
  m.views = [...((m.views as unknown[]) ?? []), { id: 'setup', placement: 'setup', label: { en: 'Set up', tr: 'Kur' } }];
  return m;
}

test.beforeAll(async ({ playwright }) => {
  test.skip(!BIN || !fs.existsSync(BIN), 'no binary to boot a multi-tenant instance with (E2E_FILEX_BIN)');
  guardFixture(ECHO, test.skip);
  filex = await bootExtraInstance(BIN, { label: 'tenant-apps', env: { FILEX_MULTI_TENANT: '1', FILEX_SECRET_KEY: 'e2e-tenant-apps-key-not-a-real-secret' } });
  op = await playwright.request.newContext({ baseURL: filex.base });
  await ok('operator sign-in', await op.post('/api/auth/login', { data: { email: ADMIN_EMAIL, password: ADMIN_PASSWORD } }));
  for (const [slug, name] of [
    ['acme', 'Acme'],
    ['beta', 'Beta'],
  ]) {
    const made = await ok<{ id: number }>(slug, await op.post('/api/admin/providers/', { data: { slug, name, realm: slug, auth_type: 'local', enabled: true } }));
    tenants[slug] = made.id;
    const email = `admin@${slug}.example`;
    await ok(email, await op.post('/api/admin/users', { data: { email, password: PW, role: 'admin', locale: 'tr', provider_id: made.id } }));
    admins[slug] = await playwright.request.newContext({ baseURL: filex.base });
    await ok(`${email} signs in`, await admins[slug].post('/api/auth/login', { data: { email, password: PW, realm: slug } }));
  }

  const m = manifest();
  const installed = await op.post('/api/admin/app-plugins', {
    multipart: {
      grant: JSON.stringify({ permissions: m.permissions }),
      wasm: { name: 'plugin.wasm', mimeType: 'application/wasm', buffer: fs.readFileSync(ECHO.wasm) },
      manifest: { name: 'filex-app.json', mimeType: 'application/json', buffer: Buffer.from(JSON.stringify(m)) },
    },
    timeout: 120_000,
  });
  await ok('install', installed);
  const list = await ok<{ plugins: Array<{ id: number; name: string }> }>('apps', await op.get('/api/admin/app-plugins'));
  appId = list.plugins.find((p) => p.name === 'echo')!.id;
  const at = `/api/admin/app-plugins/${appId}`;
  await ok('setup', await op.post(`${at}/setup/view`, { data: { event: 'action', action_id: 'finish' } }));
  await ok('setup done', await op.post(`${at}/setup/complete`));
  await ok('settings', await op.put(`${at}/settings`, { data: { values: { url: 'https://op.example', password: 'operator-secret' } } }));
});

test.afterAll(async () => {
  for (const a of Object.values(admins)) await a.dispose();
  await op?.dispose();
  await filex?.stop();
});

/** A tenant's administrator on My tenant, signed in through the realm. */
async function tenantPage(browser: Browser, slug: string, theme: 'light' | 'dark'): Promise<Page> {
  const context = await browser.newContext({ baseURL: filex.base, colorScheme: theme });
  const page = await context.newPage();
  await page.addInitScript((mode) => {
    localStorage.setItem('filex.tourDone', '1');
    localStorage.setItem('filex.theme', mode);
  }, theme);
  await ok('sign-in', await page.request.post('/api/auth/login', { data: { email: `admin@${slug}.example`, password: PW, realm: slug } }));
  await page.goto('/admin/my-tenant');
  await expect(page.getByTestId('tenant-app-echo')).toBeVisible({ timeout: 20_000 });
  return page;
}

type Detail = { enabled: boolean; fields: Array<{ field: { key: string }; own: boolean; value: string; inherited: string }> };
const detail = async (slug: string) => ok<Detail>(slug, await admins[slug].get('/api/admin/tenant/apps/echo'));
const offered = async (slug: string) => {
  const r = await ok<{ actions?: Array<{ plugin: string }> }>('actions', await admins[slug].get('/api/files/plugins/actions'));
  return (r.actions ?? []).some((a) => a.plugin === 'echo');
};

test('a tenant’s administrator gives a setting a value of the tenant’s own', async ({ browser }, info) => {
  const page = await tenantPage(browser, 'acme', 'light');
  await page.getByTestId('tenant-app-settings-echo').click();
  const url = page.getByTestId('tenant-app-field-url');
  await expect(url).toContainText('Platformun değeri: https://op.example');
  await expect(page.getByTestId('tenant-app-field-password')).toContainText('Platformda tanımlı');
  await url.getByRole('switch').click();
  await url.locator('input').fill('https://acme.example');
  await page.getByTestId('tenant-app-field-password').getByRole('switch').click();
  await page.getByTestId('tenant-app-field-password').locator('input').fill('acme-secret');
  await page.getByTestId('tenant-apps').screenshot({ path: info.outputPath('tenant-apps-light.png') });
  await page.getByTestId('tenant-app-save-echo').click();
  await expect(page.getByText('Ayarlar kaydedildi.')).toBeVisible();
  expect(await page.content()).not.toContain('operator-secret');

  const acme = await detail('acme');
  expect(acme.fields.map((f) => [f.field.key, f.own, f.value])).toEqual([
    ['url', true, 'https://acme.example'],
    ['password', true, '***'],
  ]);
  const beta = await detail('beta');
  expect(beta.fields.map((f) => [f.own, f.value, f.inherited])).toEqual([
    [false, '', 'https://op.example'],
    [false, '', ''],
  ]);
  await page.context().close();
});

test('they answer the app’s setup for the tenant, and switch the app off there', async ({ browser }) => {
  const page = await tenantPage(browser, 'acme', 'light');
  await page.getByTestId('tenant-app-setup-echo').click();
  await page.getByTestId('app-setup-surface').getByRole('button', { name: 'Finish' }).click();
  await expect(page.getByTestId('app-setup-app-done')).toBeVisible({ timeout: 15_000 });
  await page.getByTestId('tenant-app-setup-close').click();
  await expect(page.getByTestId('tenant-app-setup-state-echo')).toContainText('tarihinde kuruldu');

  expect(await offered('acme')).toBe(true);
  await page.getByTestId('tenant-app-enabled-echo').getByRole('switch').click();
  await expect(page.getByTestId('tenant-app-echo')).toContainText('Kapalı');
  await expect.poll(() => offered('acme')).toBe(false);
  expect(await offered('beta')).toBe(true);
  await page.context().close();
});

test('the operator locks a setting and stops the app in one tenant', async ({ browser }, info) => {
  const context = await browser.newContext({ baseURL: filex.base, colorScheme: 'dark' });
  const page = await context.newPage();
  await page.addInitScript(() => {
    localStorage.setItem('filex.tourDone', '1');
    localStorage.setItem('filex.theme', 'dark');
  });
  await loginAs(page);
  await page.goto('/admin/plugins/apps/echo');
  const section = page.getByTestId('app-tenants');
  await expect(section).toContainText('Acme', { timeout: 20_000 });
  await expect(section).toContainText('Switched off by the tenant');
  // The state is read whole, not cut at the column's edge.
  expect(await section.getByText('Switched off by the tenant').evaluate((e) => e.scrollWidth <= e.clientWidth)).toBe(true);
  // The password locked beside an open address: said to reach no tenant that
  // types an address. Locking the address too takes the words away.
  const password = page.getByTestId('app-setting-open-password');
  await expect(password).not.toContainText('Not given to a tenant');
  await password.getByRole('switch').click();
  await expect(password).toContainText('Not given to a tenant that types an address of its own');
  await section.screenshot({ path: info.outputPath('app-tenants-withheld-dark.png') });
  await page.getByTestId('app-setting-open-url').getByRole('switch').click();
  await expect(page.getByTestId('app-setting-open-url').getByRole('switch')).toHaveAttribute('aria-checked', 'false');
  await expect(password).not.toContainText('Not given to a tenant');
  const allowed = page.getByTestId(`app-tenant-allowed-${tenants.beta}`).getByRole('switch');
  await expect(allowed).toBeEnabled();
  await allowed.click();
  await expect(section).toContainText('Not allowed');
  await section.screenshot({ path: info.outputPath('app-tenants-dark.png') });
  await context.close();

  const beta = await tenantPage(browser, 'beta', 'dark');
  await expect(beta.getByTestId('tenant-app-echo')).toContainText('Platform kapattı');
  await expect(beta.getByTestId('tenant-app-enabled-echo').getByRole('switch')).toBeDisabled();
  await beta.getByTestId('tenant-app-settings-echo').click();
  await expect(beta.getByTestId('tenant-app-field-url')).toContainText('Platform bütün kiracılar için belirledi');
  await expect(beta.getByTestId('tenant-app-field-url').getByRole('switch')).toHaveCount(0);
  await beta.getByTestId('tenant-apps').screenshot({ path: info.outputPath('tenant-apps-dark.png') });
  expect(await offered('beta')).toBe(false);
  await beta.context().close();
});
