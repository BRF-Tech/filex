/**
 * 428 - a tenant's people (GitHub #189; docs/TENANT-ADMIN.md "A tenant's
 * people" and "What a tenant's administrator manages"), in a real browser
 * against a real multi-tenant filex with two tenants, Acme and Beta, each with
 * a storage of its own:
 *
 *   1. the platform operator gives Acme its first administrator from the
 *      tenant's page: "Add administrator" opens Users' own Add user form, with
 *      the Administrator role and Acme chosen, and the account is Acme's;
 *   2. Add user asks the operator which tenant, offers only that tenant's
 *      groups, and the Users list narrows to a tenant from the address;
 *   3. an account moves to Beta after a dialog that says it leaves Acme's
 *      group; the server then has it in Beta, out of that group;
 *   4. Acme's administrator signs in through the realm and runs Acme alone:
 *      Users without any tenant column, filter or field, a person added into
 *      Acme, a group of Acme's made and joined, and the group given Acme's
 *      storage on its Access section - while nothing of Beta's is offered.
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
import { expectChosen, listedOptions, pickOption } from '../helpers/choiceSelect';

const BIN = process.env.E2E_FILEX_BIN ?? '';
const ADA = 'ada@acme.example';
const ADA_PW = 'Acme-admin-428!';
const BOB = 'bob@acme.example';
const CEM = 'cem@acme.example';

test.describe.configure({ mode: 'serial' });

let filex: ExtraInstance;
let roots: string;
let op: APIRequestContext;
let platform = 0;
let acme = 0;
let beta = 0;
let acmeStorage = 0;
let acmeTeam = 0;
let betaTeam = 0;

async function ok<T>(what: string, res: Awaited<ReturnType<APIRequestContext['get']>>): Promise<T> {
  expect(res.ok(), `${what}: ${res.status()} ${await res.text()}`).toBe(true);
  return (await res.json()) as T;
}

type Person = { id: number; email: string; role: string; provider_id?: number | null };
async function person(email: string): Promise<Person | undefined> {
  const list = await ok<Person[] | { items: Person[] }>('users', await op.get('/api/admin/users'));
  return (Array.isArray(list) ? list : list.items).find((u) => u.email === email);
}

test.beforeAll(async ({ playwright }) => {
  test.skip(!BIN || !fs.existsSync(BIN), 'no binary to boot a multi-tenant instance with (E2E_FILEX_BIN)');
  roots = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-tenant-admins-'));
  filex = await bootExtraInstance(BIN, { label: 'tenant-admins', env: { FILEX_MULTI_TENANT: '1' } });
  op = await playwright.request.newContext({ baseURL: filex.base });
  await ok('operator sign-in', await op.post('/api/auth/login', { data: { email: ADMIN_EMAIL, password: ADMIN_PASSWORD } }));

  const tenants = await ok<{ providers: Array<{ id: number; is_supertenant: boolean }> }>('tenants', await op.get('/api/admin/providers/'));
  platform = tenants.providers.find((p) => p.is_supertenant)?.id ?? 0;
  expect(platform).toBeGreaterThan(0);
  for (const [slug, name] of [
    ['acme', 'Acme'],
    ['beta', 'Beta'],
  ]) {
    const made = await ok<{ id: number }>(slug, await op.post('/api/admin/providers/', { data: { slug, name, realm: slug, auth_type: 'local', enabled: true } }));
    const root = path.join(roots, slug);
    fs.mkdirSync(root, { recursive: true });
    const storage = await ok<{ id: number }>(
      `${slug} storage`,
      await op.post('/api/admin/storages', {
        data: {
          name: `${slug}-files`,
          driver: 'local',
          mount_path: root,
          config: { path: root },
          sync_mode: 'fsnotify',
          sync_interval_s: 0,
          enabled: true,
          read_only: false,
          rbac_enabled: true,
        },
      }),
    );
    await ok(`${slug} link`, await op.post(`/api/admin/providers/${made.id}/storages`, { data: { storage_id: storage.id } }));
    const group = await op.post('/api/admin/groups', { data: { name: `${name} team`, provider_id: made.id } });
    expect(group.status(), `${name} team: ${await group.text()}`).toBe(201);
    const groupId = Number(((await group.json()) as { group: { id: number } }).group.id);
    if (slug === 'acme') [acme, acmeStorage, acmeTeam] = [made.id, storage.id, groupId];
    else [beta, betaTeam] = [made.id, groupId];
  }
});

test.afterAll(async () => {
  await op?.dispose();
  await filex?.stop();
  if (roots) fs.rmSync(roots, { recursive: true, force: true });
});

/** The rows of THE table of a page (the account menu also names the reader). */
const usersTable = (page: Page) => page.locator('[data-table-id="admin.users"]');
const groupsTable = (page: Page) => page.locator('[data-table-id="admin.groups"]');

/** The operator, signed in to the spec's own filex. */
async function operatorPage(browser: Browser): Promise<Page> {
  const context = await browser.newContext({ baseURL: filex.base });
  const page = await context.newPage();
  await page.addInitScript(() => localStorage.setItem('filex.tourDone', '1'));
  await loginAs(page);
  return page;
}

test('the operator gives a tenant its first administrator from the tenant’s page', async ({ browser }) => {
  const page = await operatorPage(browser);
  await page.goto(`/admin/tenants/${acme}`);
  await expect(page.getByTestId('tenant-no-admin')).toBeVisible({ timeout: 20_000 });

  await page.getByTestId('tenant-add-admin').click();
  await page.waitForURL(new RegExp(`/admin/users\\?tenant=${acme}$`));
  const form = page.getByTestId('user-create-form');
  await expect(form).toBeVisible();
  await expectChosen(page.getByTestId('user-create-tenant'), String(acme));
  await expectChosen(page.getByTestId('user-create-role'), 'admin');

  await form.locator('input[name="new-user-email"]').fill(ADA);
  await page.getByTestId('user-create-access-password').click();
  await form.locator('input[name="new-user-password"]').fill(ADA_PW);
  await page.getByTestId('user-create').click();
  await expect(form).toBeHidden({ timeout: 15_000 });

  const ada = await person(ADA);
  expect(ada, 'the account exists').toBeTruthy();
  expect(ada).toMatchObject({ role: 'admin', provider_id: acme });
  // The list is Acme's, and says so.
  await expect(page.getByTestId(`user-tenant-${ada!.id}`)).toHaveText('Acme');

  await page.goto(`/admin/tenants/${acme}`);
  // Named as every screen names a person: the display name Add user filled
  // in from the address ("Ada").
  await expect(page.getByTestId('tenant-admins')).toContainText(/ada/i);
  await expect(page.getByTestId('tenant-no-admin')).toHaveCount(0);
  await page.context().close();
});

test('Add user asks which tenant and offers only that tenant’s groups; Users narrows to a tenant', async ({ browser }) => {
  const page = await operatorPage(browser);
  await page.goto('/admin/users');
  await page.getByTestId('users-add').click();
  const form = page.getByTestId('user-create-form');
  await expect(form).toBeVisible({ timeout: 20_000 });
  // The platform's own tenant to start with, every tenant offered.
  await expectChosen(page.getByTestId('user-create-tenant'), String(platform));
  expect((await listedOptions(page.getByTestId('user-create-tenant'))).map((o) => o.value)).toEqual([
    String(platform),
    String(acme),
    String(beta),
  ]);
  await expect(page.getByTestId(`user-create-group-${acmeTeam}`)).toHaveCount(0);

  await pickOption(page.getByTestId('user-create-tenant'), String(acme));
  await expect(page.getByTestId(`user-create-group-${acmeTeam}`)).toBeVisible();
  await expect(page.getByTestId(`user-create-group-${betaTeam}`)).toHaveCount(0);
  await page.getByTestId(`user-create-group-${acmeTeam}`).click();
  await form.locator('input[name="new-user-email"]').fill(BOB);
  await page.getByTestId('user-create-access-none').click();
  await page.getByTestId('user-create').click();
  await expect(form).toBeHidden({ timeout: 15_000 });

  const bob = await person(BOB);
  expect(bob).toMatchObject({ role: 'viewer', provider_id: acme });
  const team = await ok<{ members: Array<{ user_id: number }> }>('Acme team', await op.get(`/api/admin/groups/${acmeTeam}`));
  expect(team.members.map((m) => m.user_id), 'Bob is in Acme team').toContain(bob!.id);

  // The filter, kept in the address.
  await pickOption(page.getByTestId('users-tenant-filter'), String(beta));
  await expect(page).toHaveURL(new RegExp(`[?&]tenant=${beta}`));
  await expect(usersTable(page).getByText(BOB)).toHaveCount(0);
  await page.goto(`/admin/users?tenant=${acme}`);
  await expect(usersTable(page).getByText(BOB)).toBeVisible({ timeout: 20_000 });
  await expect(usersTable(page).getByText(ADMIN_EMAIL)).toHaveCount(0);
  await page.context().close();
});

test('an account moves to another tenant after a dialog that says what the move does', async ({ browser }) => {
  const bob = await person(BOB);
  expect(bob?.provider_id).toBe(acme);
  const page = await operatorPage(browser);
  await page.goto(`/admin/users/${bob!.id}`);
  await expect(page.getByTestId('user-tenant-current')).toContainText('Acme', { timeout: 20_000 });

  await pickOption(page.getByTestId('user-tenant-choice'), String(beta));
  await page.getByTestId('user-tenant-move').click();
  await expect(page.getByTestId('user-tenant-move-reach')).toContainText('Beta');
  await expect(page.getByTestId('user-tenant-move-groups')).toContainText('Acme team');
  await expect(page.getByTestId('user-tenant-move-sessions')).toBeVisible();
  expect((await person(BOB))?.provider_id, 'nothing moves before the confirmation').toBe(acme);

  await page.getByTestId('user-tenant-move-confirm').click();
  await expect(page.getByTestId('user-tenant-current')).toContainText('Beta', { timeout: 15_000 });
  expect((await person(BOB))?.provider_id).toBe(beta);
  const groups = await ok<{ groups: Array<{ id: number }> }>('Bob’s groups', await op.get(`/api/admin/users/${bob!.id}/groups`));
  expect(groups.groups.map((g) => g.id), 'out of Acme team').not.toContain(acmeTeam);
  await page.context().close();
});

test('the tenant’s administrator signs in through the realm and runs their own tenant', async ({ browser }) => {
  const context = await browser.newContext({ baseURL: filex.base });
  const page = await context.newPage();
  await dismissInstallBanner(page);
  await page.addInitScript(() => localStorage.setItem('filex.tourDone', '1'));
  await page.goto('/admin/login');
  await page.getByTestId('login-realm').fill('acme');
  await page.getByLabel(/e-?mail|kullanıcı adı/i).fill(ADA);
  await page.getByLabel(/password|parola/i).fill(ADA_PW);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await page.waitForURL(/\/admin\/(home|dashboard)([?#]|$)/);

  // Users: Acme's people only, and nothing about tenants.
  await page.goto('/admin/users');
  await expect(usersTable(page).getByText(ADA)).toBeVisible({ timeout: 20_000 });
  await expect(usersTable(page).getByText(BOB), 'moved to Beta').toHaveCount(0);
  await expect(usersTable(page).getByText(ADMIN_EMAIL)).toHaveCount(0);
  await expect(page.getByTestId('users-tenant-filter')).toHaveCount(0);
  await expect(page.locator('[data-testid^="user-tenant-"]')).toHaveCount(0);

  // A person added into Acme, with no question about the tenant.
  await page.getByTestId('users-add').click();
  const form = page.getByTestId('user-create-form');
  await expect(form).toBeVisible();
  await expect(page.getByTestId('user-create-tenant')).toHaveCount(0);
  await expect(page.getByTestId(`user-create-group-${betaTeam}`)).toHaveCount(0);
  await form.locator('input[name="new-user-email"]').fill(CEM);
  await page.getByTestId('user-create-access-none').click();
  await page.getByTestId('user-create').click();
  await expect(form).toBeHidden({ timeout: 15_000 });
  const cem = await person(CEM);
  expect(cem?.provider_id, 'the account is Acme’s').toBe(acme);

  // A group of Acme's, made and joined on the panel.
  await page.goto('/admin/groups');
  await expect(groupsTable(page).getByText('Acme team')).toBeVisible({ timeout: 20_000 });
  await expect(groupsTable(page).getByText('Beta team')).toHaveCount(0);
  await page.getByTestId('group-new').click();
  await page.getByTestId('group-new-name').locator('input').fill('Acme editors');
  await page.getByTestId('group-new-create').click();
  await page.waitForURL(/\/admin\/groups\/\d+/);
  const editors = Number(new URL(page.url()).pathname.split('/').pop());
  const made = await ok<{ group: { provider_id?: number | null } }>('Acme editors', await op.get(`/api/admin/groups/${editors}`));
  expect(made.group.provider_id, 'a group the tenant’s administrator makes is the tenant’s').toBe(acme);

  await page.goto(`/admin/users/${cem!.id}`);
  const pick = page.getByTestId('user-group-pick');
  await expect(pick).toBeVisible({ timeout: 20_000 });
  expect((await listedOptions(pick)).map((o) => o.label)).not.toContain('Beta team');
  await pickOption(pick, String(editors));
  await page.getByTestId('user-group-add').click();
  await expect(page.getByTestId('user-groups-card')).toContainText('Acme editors');

  // Folder access: the group given Acme's storage; Beta's people and groups
  // are not offered.
  await page.goto(`/admin/storages/${acmeStorage}`);
  const section = page.getByTestId('storage-access');
  await expect(section).toBeVisible({ timeout: 20_000 });
  await section.getByTestId('storage-access-add-search').locator('input').fill('Beta');
  await expect(section.getByTestId('storage-access-add-none')).toBeVisible();
  await section.getByTestId('storage-access-add-search').locator('input').fill('Acme editors');
  await section.getByTestId(`storage-access-add-option-g${editors}`).click();
  await expect
    .poll(async () => {
      const got = await ok<{ direct?: Array<{ group_id?: number }> }>(
        'access',
        await op.get('/api/files/permissions', { params: { path: 'acme-files://' } }),
      );
      return (got.direct ?? []).map((g) => g.group_id);
    })
    .toContain(editors);
  await context.close();
});
