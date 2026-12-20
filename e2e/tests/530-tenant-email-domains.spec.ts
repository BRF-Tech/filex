/**
 * 530 - a tenant's groups and the email domains it accepts (GitHub #193;
 * docs/TENANT-ADMIN.md "A tenant's people" and "Allowed email domains"), in a
 * real browser against a real multi-tenant filex with two tenants:
 *
 *   1. the platform operator types the domains on Acme's page, in the
 *      spellings people use, and reads them back as the server keeps them; an
 *      entry that is no domain is refused under the box;
 *   2. the operator's Groups page says whose each group is, the whole
 *      installation's included, narrows from the address, and New group asks
 *      whose it is;
 *   3. Add user warns the operator about an address outside Acme's domains and
 *      makes the account all the same;
 *   4. Acme's administrator, in Turkish and on a phone's width, is refused the
 *      same address under the box, in their own language, adds a person at an
 *      accepted one, reads the list on My tenant without a way to change it,
 *      and sees nothing about tenants on Groups.
 *
 * ⚠ One filex for the spec (helpers/extraInstance): the shared instance is
 * single-tenant on purpose (204-tenancy-off). Needs E2E_FILEX_BIN; a machine
 * without one skips.
 */
import { test, expect, type APIRequestContext, type Browser, type Page } from '@playwright/test';
import fs from 'node:fs';
import { ADMIN_EMAIL, ADMIN_PASSWORD, dismissInstallBanner, loginAs } from '../helpers/auth';
import { bootExtraInstance, type ExtraInstance } from '../helpers/extraInstance';
import { expectChosen, listedOptions, pickOption } from '../helpers/choiceSelect';

const BIN = process.env.E2E_FILEX_BIN ?? '';
const ADA = 'ada@acme.example';
const ADA_PW = 'Acme-admin-530!';

test.describe.configure({ mode: 'serial' });

let filex: ExtraInstance;
let op: APIRequestContext;
let acme = 0;
let acmeTeam = 0;
let betaTeam = 0;
let everyone = 0;

async function ok<T>(what: string, res: Awaited<ReturnType<APIRequestContext['get']>>): Promise<T> {
  expect(res.ok(), `${what}: ${res.status()} ${await res.text()}`).toBe(true);
  return (await res.json()) as T;
}

type Person = { id: number; email: string; provider_id?: number | null };
async function person(email: string): Promise<Person | undefined> {
  const list = await ok<Person[] | { items: Person[] }>('users', await op.get('/api/admin/users'));
  return (Array.isArray(list) ? list : list.items).find((u) => u.email === email);
}
const domains = async () =>
  (await ok<{ allowed_email_domains: string[] }>('Acme', await op.get(`/api/admin/providers/${acme}`))).allowed_email_domains;

test.beforeAll(async ({ playwright }) => {
  test.skip(!BIN || !fs.existsSync(BIN), 'no binary to boot a multi-tenant instance with (E2E_FILEX_BIN)');
  filex = await bootExtraInstance(BIN, { label: 'tenant-email-domains', env: { FILEX_MULTI_TENANT: '1' } });
  op = await playwright.request.newContext({ baseURL: filex.base });
  await ok('operator sign-in', await op.post('/api/auth/login', { data: { email: ADMIN_EMAIL, password: ADMIN_PASSWORD } }));
  const group = async (data: Record<string, unknown>) => {
    const res = await op.post('/api/admin/groups', { data });
    expect(res.status(), `${String(data.name)}: ${await res.text()}`).toBe(201);
    return Number(((await res.json()) as { group: { id: number } }).group.id);
  };
  for (const [slug, name] of [
    ['acme', 'Acme'],
    ['beta', 'Beta'],
  ]) {
    const made = await ok<{ id: number }>(slug, await op.post('/api/admin/providers/', { data: { slug, name, realm: slug, auth_type: 'local', enabled: true } }));
    const team = await group({ name: `${name} team`, provider_id: made.id });
    if (slug === 'acme') [acme, acmeTeam] = [made.id, team];
    else betaTeam = team;
  }
  everyone = await group({ name: 'Everyone' });
  await ok(
    'Ada',
    await op.post('/api/admin/users', { data: { email: ADA, password: ADA_PW, role: 'admin', locale: 'tr', display_name: 'Ada', provider_id: acme } }),
  );
});

test.afterAll(async () => {
  await op?.dispose();
  await filex?.stop();
});

async function operatorPage(browser: Browser): Promise<Page> {
  const context = await browser.newContext({ baseURL: filex.base });
  const page = await context.newPage();
  await page.addInitScript(() => localStorage.setItem('filex.tourDone', '1'));
  await loginAs(page);
  return page;
}

test('the operator lists the domains a tenant accepts, in any spelling, and a bad entry is said', async ({ browser }) => {
  const page = await operatorPage(browser);
  await page.goto(`/admin/tenants/${acme}`);
  const field = page.getByTestId('tenant-email-domains');
  await expect(field).toBeVisible({ timeout: 20_000 });
  await expect(field.getByTestId('chip')).toHaveCount(0);

  // One typed, then a list as it is pasted from somewhere.
  await field.locator('input').fill('@Acme.Example');
  await field.locator('input').press('Enter');
  await field.locator('input').fill('acme.co.uk., XN--BCHER-KVA.example');
  await field.locator('input').press('Enter');
  await expect(field.getByTestId('chip')).toHaveCount(3);
  await page.getByTestId('tenant-save').click();
  // Saved, and read back in the one spelling the server keeps.
  await expect(field.getByTestId('chip')).toHaveText(['acme.example', 'acme.co.uk', 'bücher.example']);
  expect(await domains()).toEqual(['acme.example', 'acme.co.uk', 'bücher.example']);

  await field.locator('input').fill('acme');
  await page.getByTestId('tenant-save').click();
  await expect(field.getByTestId('field-error')).toContainText('“acme” is not an email domain');
  // Save is far below the box: the page goes back to what is wrong.
  await expect(field.getByTestId('field-error')).toBeInViewport();
  expect(await domains(), 'nothing of a refused save is kept').toEqual(['acme.example', 'acme.co.uk', 'bücher.example']);
  await field.getByTestId('chip').last().getByRole('button').click();
  await expect(field.getByTestId('field-error')).toHaveCount(0);

  // The platform's own tenant has no such field: no list binds the operators.
  const all = await ok<{ providers: Array<{ id: number; is_supertenant: boolean }> }>('tenants', await op.get('/api/admin/providers/'));
  await page.goto(`/admin/tenants/${all.providers.find((p) => p.is_supertenant)!.id}`);
  await expect(page.getByTestId('tenant-form')).toBeVisible({ timeout: 20_000 });
  await expect(page.getByTestId('tenant-email-domains')).toHaveCount(0);
  await page.context().close();
});

test('the operator’s Groups says whose each group is, narrows to a tenant, and New group asks', async ({ browser }) => {
  const page = await operatorPage(browser);
  await page.goto(`/admin/tenants/${acme}`);
  await page.getByTestId('tenant-groups-link').click();
  await page.waitForURL(new RegExp(`/admin/groups\\?tenant=${acme}$`));
  await expect(page.getByTestId(`group-tenant-${acmeTeam}`)).toHaveText('Acme', { timeout: 20_000 });
  await expect(page.getByTestId(`group-${betaTeam}`)).toHaveCount(0);
  await expect(page.getByTestId(`group-${everyone}`)).toHaveCount(0);

  const filter = page.getByTestId('groups-tenant-filter');
  await expectChosen(filter, String(acme));
  expect((await listedOptions(filter)).map((o) => o.label).slice(0, 2)).toEqual(['All tenants', 'Whole installation']);
  await pickOption(filter, 'install');
  await expect(page).toHaveURL(/[?&]tenant=install/);
  await expect(page.getByTestId(`group-tenant-${everyone}`)).toHaveText('Whole installation');
  await expect(page.getByTestId(`group-${acmeTeam}`)).toHaveCount(0);

  await pickOption(filter, String(acme));
  await expect(page.getByTestId(`group-${acmeTeam}`)).toBeVisible();
  await page.getByTestId('group-new').click();
  await expectChosen(page.getByTestId('group-new-tenant'), String(acme));
  await page.getByTestId('group-new-name').locator('input').fill('Acme editors');
  await page.getByTestId('group-new-create').click();
  await page.waitForURL(/\/admin\/groups\/\d+/);
  const id = Number(new URL(page.url()).pathname.split('/').pop());
  const made = await ok<{ group: { provider_id?: number | null } }>('Acme editors', await op.get(`/api/admin/groups/${id}`));
  expect(made.group.provider_id).toBe(acme);
  await page.context().close();
});

test('Add user warns the operator about an address outside the list, and makes the account', async ({ browser }) => {
  const page = await operatorPage(browser);
  await page.goto(`/admin/users?tenant=${acme}`);
  await page.getByTestId('users-add').click();
  const form = page.getByTestId('user-create-form');
  await expect(form).toBeVisible({ timeout: 20_000 });
  await form.locator('input[name="new-user-email"]').fill('bob@globex.example');
  const warning = page.getByTestId('user-create-email-warning');
  await expect(warning).toContainText('globex.example is not one of the email domains Acme accepts');
  await page.getByTestId('user-create-access-none').click();
  await page.getByTestId('user-create').click();
  await expect(form).toBeHidden({ timeout: 15_000 });
  expect((await person('bob@globex.example'))?.provider_id).toBe(acme);
  await page.context().close();
});

test('the tenant’s administrator, in Turkish on a narrow screen, is held to the list and only reads it', async ({ browser }) => {
  const context = await browser.newContext({ baseURL: filex.base, viewport: { width: 390, height: 844 }, locale: 'tr-TR' });
  const page = await context.newPage();
  await dismissInstallBanner(page);
  await page.addInitScript(() => localStorage.setItem('filex.tourDone', '1'));
  await page.goto('/admin/login');
  await page.getByTestId('login-realm').fill('acme');
  await page.getByLabel(/e-?mail|e-?posta|kullanıcı adı/i).fill(ADA);
  await page.getByLabel(/password|parola/i).fill(ADA_PW);
  await page.getByRole('button', { name: /^(Sign in|Oturum aç)$/ }).click();
  await page.waitForURL(/\/admin\/(home|dashboard)([?#]|$)/);
  const fits = async (what: string) =>
    expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth), `${what} scrolls sideways`).toBeLessThanOrEqual(1);

  await page.goto('/admin/users');
  await page.getByTestId('users-add').click();
  const form = page.getByTestId('user-create-form');
  await expect(form).toBeVisible({ timeout: 20_000 });
  await form.locator('input[name="new-user-email"]').fill('eve@globex.example');
  const refusal = 'globex.example, bu kiracının kabul ettiği e-posta alan adları arasında değil. Kabul edilenler: acme.example, acme.co.uk, bücher.example.';
  await expect(form).toContainText(refusal);
  await fits('Add user');
  await page.getByTestId('user-create-access-none').click();
  await page.getByTestId('user-create').click();
  await expect(form, 'the form stays, with the reason').toContainText(refusal);
  expect(await person('eve@globex.example')).toBeUndefined();

  await form.locator('input[name="new-user-email"]').fill('eve@acme.co.uk');
  await expect(form).not.toContainText(refusal);
  await page.getByTestId('user-create').click();
  await expect(form).toBeHidden({ timeout: 15_000 });
  expect((await person('eve@acme.co.uk'))?.provider_id).toBe(acme);

  // The form is not the rule: the server refuses the same over the API.
  const direct = await page.request.post('/api/admin/users', { data: { email: 'mallory@globex.example', role: 'user' } });
  expect(direct.status()).toBe(400);
  expect(((await direct.json()) as { error: string }).error).toBe('email_domain_not_allowed');

  await page.goto('/admin/my-tenant');
  const list = page.getByTestId('tenant-self-email-domains');
  await expect(list).toContainText('İzinli e-posta alan adları', { timeout: 20_000 });
  await expect(list.locator('li')).toHaveText(['acme.example', 'acme.co.uk', 'bücher.example']);
  await expect(list.locator('input, button')).toHaveCount(0);
  await fits('My tenant');

  await page.goto('/admin/groups');
  await expect(page.getByTestId(`group-${acmeTeam}`)).toBeVisible({ timeout: 20_000 });
  await expect(page.getByTestId(`group-${betaTeam}`)).toHaveCount(0);
  await expect(page.getByTestId(`group-${everyone}`)).toHaveCount(0);
  await expect(page.getByTestId('groups-tenant-filter')).toHaveCount(0);
  await expect(page.locator('[data-testid^="group-tenant-"]')).toHaveCount(0);
  await fits('Groups');
  await context.close();
});
