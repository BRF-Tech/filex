/**
 * 318 - a new storage is born with per-item access control on (task #381), in
 * a real browser against a real binary and a fake identity provider
 * (helpers/fakeIdp) that opens an account for anybody at a first sign-in
 * (OIDC from the environment: auto_create's default is on, no allowed groups):
 *
 *   1. the panel's form starts with the switch on; a storage made with it
 *      left on is not opened by a brand-new SSO account, one made with it
 *      turned off is - the form says so before it is made;
 *   2. the storage left open is warned about ("Open to every new account") on
 *      the storage list, the storage page and the Identity providers page;
 *      the warning's link lands on the storage's Access section, and the
 *      warning goes once the storage's access control is on.
 *
 * ⚠ One filex for the spec (helpers/extraInstance): it needs SSO, which the
 * shared instance does not carry, and the shared seed (helpers/seed.ts) makes
 * its storages with access control off on purpose. Needs E2E_FILEX_BIN; a
 * machine without one skips.
 */
import { test, expect, type Browser, type Page } from '@playwright/test';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { dismissInstallBanner, loginAs } from '../helpers/auth';
import { bootExtraInstance, type ExtraInstance } from '../helpers/extraInstance';
import { expectChosen } from '../helpers/choiceSelect';
import { startFakeIdp, type FakeIdp } from '../helpers/fakeIdp';

// This file waits for a quiet network. The panel's service worker fetches its
// whole precache (some 500 files) behind the first page, and on a loaded
// machine that alone outlasts the wait (202 in Chromium, 2026-12-29).
test.use({ serviceWorkers: 'block' });

const BIN = process.env.E2E_FILEX_BIN ?? '';

test.describe.configure({ mode: 'serial' });

let idp: FakeIdp;
let filex: ExtraInstance;
let roots: string;

test.beforeAll(async () => {
  test.skip(!BIN || !fs.existsSync(BIN), 'no binary to boot an SSO instance with (E2E_FILEX_BIN)');
  roots = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-rbac-default-'));
  idp = await startFakeIdp();
  filex = await bootExtraInstance(BIN, {
    label: 'rbac-default',
    env: {
      FILEX_AUTH_DRIVERS: 'local,oidc',
      FILEX_OIDC_ISSUER: idp.issuer,
      FILEX_OIDC_CLIENT_ID: idp.clientId,
      FILEX_OIDC_CLIENT_SECRET: idp.clientSecret,
      FILEX_OIDC_TRUST_EMAIL: 'true',
    },
  });
});

test.afterAll(async () => {
  await filex?.stop();
  await idp?.stop();
  if (roots) fs.rmSync(roots, { recursive: true, force: true });
});

/** The administrator, signed in to the spec's own filex. */
async function adminPage(browser: Browser): Promise<Page> {
  const context = await browser.newContext({ baseURL: filex.base });
  const page = await context.newPage();
  await loginAs(page);
  return page;
}

/** Makes a local storage through the panel's form, with the access-control
 *  switch as `rbac` asks; answers its id. */
async function createInTheForm(page: Page, name: string, rbac: boolean): Promise<number> {
  const root = path.join(roots, name);
  fs.mkdirSync(root, { recursive: true });
  await page.goto('/admin/storages/new');
  const toggle = page.getByTestId('storage-new-rbac').getByRole('switch');
  await expect(toggle, 'a new storage starts with access control on').toHaveAttribute('aria-checked', 'true');
  await expect(page.getByTestId('storage-new-rbac-off')).toHaveCount(0);
  // The same defaults, read from the same driver list: a local storage
  // starts with live watching (#351). 0.63.0's gate: the form read them
  // before the list had arrived, and both came out wrong.
  await expectChosen(page.getByTestId('storage-sync-mode'), 'lazy');
  if (!rbac) {
    await toggle.click();
    await expect(toggle).toHaveAttribute('aria-checked', 'false');
    await expect(page.getByTestId('storage-new-rbac-off')).toContainText('including an account a sign-in provider opens at its first sign-in');
  }
  // Not `exact`: a required box's label carries an asterisk.
  await page.getByLabel('Display name').fill(name);
  await page.getByLabel('Filesystem path').fill(root);
  await page.getByRole('button', { name: 'Create', exact: true }).click();
  await page.waitForURL(/\/admin\/storages\/\d+/, { timeout: 20_000 });
  const id = Number(new URL(page.url()).pathname.split('/').pop());
  expect(id).toBeGreaterThan(0);
  const row = await (await page.request.get(`/api/admin/storages/${id}`)).json();
  expect(row.rbac_enabled, `${name}: saved as the switch showed`).toBe(rbac);
  expect(row.sync_mode, `${name}: saved with the driver's default sync mode`).toBe('lazy');
  return id;
}

let newID = 0;
let openID = 0;

test('a brand-new SSO account opens only the storage made with access control off', async ({ browser }) => {
  const admin = await adminPage(browser);
  newID = await createInTheForm(admin, 'yeni', true);
  openID = await createInTheForm(admin, 'acik', false);

  // The newcomer: an account the provider opens at this very sign-in.
  idp.signIn('newcomer@idp.example', 'newcomer-1');
  const context = await browser.newContext();
  const page = await context.newPage();
  await dismissInstallBanner(page);
  await page.goto(`${filex.base}/admin/login`);
  await page.locator('button.lg-btn--sso').first().click();
  await page.waitForURL((u) => u.href.startsWith(filex.base) && !u.pathname.includes('/login'), { timeout: 20_000 });
  const me = await context.request.get(`${filex.base}/api/auth/me`);
  expect((await me.json()).user.email).toBe('newcomer@idp.example');

  const usage = await context.request.get(`${filex.base}/api/files/quota/storages`);
  expect(usage.ok(), await usage.text()).toBe(true);
  const names = ((await usage.json()).storages as Array<{ name: string }>).map((s) => s.name);
  expect(names, 'the storage made with access control on is not the newcomer\'s').not.toContain('yeni');
  expect(names, 'the one made with it off is, as the warning says').toContain('acik');
  await context.close();
  await admin.context().close();
});

test('the storage left open is warned about, and the warning goes with access control on', async ({ browser }) => {
  test.skip(!openID, 'the storages of the first test were not made');
  const admin = await adminPage(browser);

  // The storage list: one warning, about `acik` alone.
  await admin.goto('/admin/storages');
  const notice = admin.getByTestId('open-first-sign-in');
  await expect(notice).toBeVisible();
  await expect(notice).toContainText('Open to every new account');
  await expect(admin.getByTestId(`open-first-sign-in-link-${openID}`)).toBeVisible();
  await expect(admin.getByTestId(`open-first-sign-in-link-${newID}`)).toHaveCount(0);

  // The Identity providers page says it too.
  await admin.goto('/admin/auth-providers');
  await expect(admin.getByTestId('open-first-sign-in')).toBeVisible();
  await expect(admin.getByTestId(`open-first-sign-in-link-${openID}`)).toBeVisible();

  // One click: the storage's Access section, in view.
  await admin.getByTestId(`open-first-sign-in-link-${openID}`).click();
  await admin.waitForURL(new RegExp(`/admin/storages/${openID}#storage-access$`));
  await expect(admin.locator('#storage-access')).toBeInViewport({ timeout: 10_000 });
  // One warning, the storage page's own: the link was clicked right after a
  // page load, and the Identity providers page's notice can stay in the page
  // a moment longer than the route change (Chromium, 0.63.0's targeted run:
  // a strict mode violation, two notices, the next look had one).
  const here = admin.getByTestId('open-first-sign-in');
  await expect(here, 'the Identity providers page has gone').toHaveCount(1);
  await expect(here, 'the storage page warns about this storage').toBeVisible();
  await expect(here).toContainText('This storage is open to every account');

  // Access control on: the warning goes from every page.
  const on = await admin.request.patch(`/api/admin/storages/${openID}`, { data: { rbac_enabled: true } });
  expect(on.ok(), await on.text()).toBe(true);
  await admin.goto('/admin/storages');
  await expect(admin.getByText('acik', { exact: true }).first(), 'the list has drawn its rows').toBeVisible();
  await expect(admin.getByTestId('open-first-sign-in')).toHaveCount(0);
  await admin.goto(`/admin/storages/${openID}`);
  await expect(admin.locator('#storage-access')).toBeVisible();
  await expect(admin.getByTestId('open-first-sign-in')).toHaveCount(0);
  await admin.goto('/admin/auth-providers');
  await admin.waitForLoadState('networkidle');
  await expect(admin.getByTestId('open-first-sign-in')).toHaveCount(0);
  await admin.context().close();
});
