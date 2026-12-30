/**
 * 666 - the two-factor state in Admin → Users (GitHub #210), in a real browser
 * against a real multi-tenant filex:
 *
 *   1. the operator sees who has it on, who has it off and whose role requires
 *      it although it is not set up, and narrows the list to one of them;
 *   2. a tenant's administrator sees the same for their own people alone;
 *   3. the page stays usable on a phone, in Turkish and in the dark.
 *
 * ⚠ One filex for the spec (helpers/extraInstance): the shared instance is
 * single-tenant on purpose (204-tenancy-off). Needs E2E_FILEX_BIN; a machine
 * without one skips.
 */
import { test, expect, type APIRequestContext, type Browser, type Page } from '@playwright/test';
import fs from 'node:fs';
import { ADMIN_EMAIL, ADMIN_PASSWORD, dismissInstallBanner } from '../helpers/auth';
import { bootExtraInstance, type ExtraInstance } from '../helpers/extraInstance';
import { pickOption } from '../helpers/choiceSelect';
import { restoreWebPrefs } from '../helpers/prefs';
import { codeFor } from '../helpers/totp';

const BIN = process.env.E2E_FILEX_BIN ?? '';
const PW = 'Two-factor-666!';

test.describe.configure({ mode: 'serial' });

let filex: ExtraInstance;
let op: APIRequestContext;
let acme: APIRequestContext;
const ids: Record<string, number> = {};

async function ok<T>(what: string, res: Awaited<ReturnType<APIRequestContext['get']>>): Promise<T> {
  expect(res.ok(), `${what}: ${res.status()} ${await res.text()}`).toBe(true);
  return (await res.json()) as T;
}

test.beforeAll(async ({ playwright }) => {
  test.skip(!BIN || !fs.existsSync(BIN), 'no binary to boot a multi-tenant instance with (E2E_FILEX_BIN)');
  test.setTimeout(120_000);
  filex = await bootExtraInstance(BIN, { label: 'users-two-factor', env: { FILEX_MULTI_TENANT: '1' } });
  op = await playwright.request.newContext({ baseURL: filex.base });
  await ok('operator sign-in', await op.post('/api/auth/login', { data: { email: ADMIN_EMAIL, password: ADMIN_PASSWORD } }));

  for (const slug of ['acme', 'globex']) {
    const tenant = await ok<{ id: number }>(slug, await op.post('/api/admin/providers/', { data: { slug, name: slug, realm: slug, auth_type: 'local', enabled: true } }));
    const role = await ok<{ id: number }>(
      `${slug} role`,
      await op.post('/api/admin/roles', {
        data: { name: `${slug} staff`, enabled: true, provider_id: tenant.id, permissions: ['files.download'], settings: { require_2fa: true } },
      }),
    );
    for (const who of ['admin', 'on', 'off', 'must']) {
      const email = `${who}@${slug}.example`;
      const made = await ok<{ id: number }>(email, await op.post('/api/admin/users', { data: { email, password: PW, role: who === 'admin' ? 'admin' : 'user', provider_id: tenant.id } }));
      ids[email] = made.id;
      if (who === 'must') await ok(`${email} role`, await op.put(`/api/admin/users/${made.id}/roles`, { data: { role_id: role.id } }));
      if (who !== 'on') continue;
      const person = await playwright.request.newContext({ baseURL: filex.base });
      await ok(`${email} sign-in`, await person.post('/api/auth/login', { data: { email, password: PW, realm: slug } }));
      const { secret } = await ok<{ secret: string }>('enroll', await person.post('/api/auth/totp/enroll'));
      await ok('verify', await person.post('/api/auth/totp/verify', { data: { code: codeFor(secret) } }));
      await person.dispose();
    }
  }
  acme = await playwright.request.newContext({ baseURL: filex.base });
  await ok('acme sign-in', await acme.post('/api/auth/login', { data: { email: 'admin@acme.example', password: PW, realm: 'acme' } }));
});

test.afterAll(async () => {
  await acme?.dispose();
  await op?.dispose();
  await filex?.stop();
});

const table = (page: Page) => page.locator('[data-table-id="admin.users"]');
const state = (page: Page, email: string) => page.getByTestId(`user-two-factor-${ids[email]}`);

async function usersOf(
  browser: Browser,
  who: APIRequestContext,
  { width = 1280, lang = 'en', theme = 'light' }: { width?: number; lang?: 'en' | 'tr'; theme?: 'light' | 'dark' } = {},
): Promise<Page> {
  const context = await browser.newContext({ baseURL: filex.base, storageState: await who.storageState(), viewport: { width, height: 844 }, colorScheme: theme });
  const page = await context.newPage();
  await dismissInstallBanner(page);
  await page.addInitScript(() => localStorage.setItem('filex.tourDone', '1'));
  // On the account: the browser's own keys are a cache of it (helpers/prefs).
  await restoreWebPrefs(who, { theme, locale: lang });
  await page.goto('/admin/users');
  await expect(table(page)).toContainText('must@acme.example', { timeout: 20_000 });
  await expect(page.locator('html')).toHaveClass(theme === 'dark' ? /(^| )dark( |$)/ : /^((?!\bdark\b).)*$/);
  return page;
}

test('the operator sees each account’s state and narrows the list to one', async ({ browser }) => {
  test.setTimeout(90_000);
  const page = await usersOf(browser, op);
  for (const slug of ['acme', 'globex']) {
    await expect(state(page, `on@${slug}.example`)).toHaveText('On');
    await expect(state(page, `off@${slug}.example`)).toHaveText('Off');
    await expect(state(page, `must@${slug}.example`)).toHaveText('Required, not set up');
  }

  await pickOption(page.getByTestId('users-two-factor-filter'), 'required');
  await expect(table(page)).toContainText('must@acme.example');
  await expect(table(page)).toContainText('must@globex.example');
  await expect(table(page)).not.toContainText('off@acme.example');
  await expect(table(page)).not.toContainText('on@acme.example');

  await pickOption(page.getByTestId('users-two-factor-filter'), 'on');
  await expect(table(page)).toContainText('on@acme.example');
  await expect(table(page)).not.toContainText('must@acme.example');
  await page.context().close();
});

test('a tenant’s administrator sees it for their own people alone', async ({ browser }) => {
  test.setTimeout(90_000);
  const page = await usersOf(browser, acme);
  await expect(state(page, 'on@acme.example')).toHaveText('On');
  await expect(state(page, 'must@acme.example')).toHaveText('Required, not set up');
  await expect(page.locator('body')).not.toContainText('globex');
  await pickOption(page.getByTestId('users-two-factor-filter'), 'off');
  await expect(table(page)).toContainText('off@acme.example');
  await expect(table(page)).not.toContainText('must@acme.example');
  await expect(page.locator('body')).not.toContainText('globex');
  await page.context().close();
});

for (const width of [1280, 390]) {
  for (const lang of ['en', 'tr'] as const) {
    for (const theme of ['light', 'dark'] as const) {
      test(`looks right at ${width} px, ${lang}, ${theme}`, async ({ browser }, info) => {
        test.setTimeout(90_000);
        const page = await usersOf(browser, op, { width, lang, theme });
        await expect(page.getByTestId('users-two-factor-filter')).toBeVisible();
        const wide = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
        expect(wide, 'the page scrolls sideways').toBeLessThanOrEqual(0);
        await page.screenshot({ path: info.outputPath(`users-${width}-${lang}-${theme}.png`) });
        await pickOption(page.getByTestId('users-two-factor-filter'), 'required');
        await expect(table(page)).not.toContainText('off@acme.example');
        await expect(state(page, 'must@acme.example')).toHaveText(lang === 'tr' ? 'Zorunlu, kurulmamış' : 'Required, not set up');
        await state(page, 'must@acme.example').scrollIntoViewIfNeeded();
        await page.screenshot({ path: info.outputPath(`users-${width}-${lang}-${theme}-required.png`) });
        await page.context().close();
      });
    }
  }
}
