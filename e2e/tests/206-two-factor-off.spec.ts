import { createHmac } from 'node:crypto';
import { test, expect, type Page } from '@playwright/test';
import { ADMIN_PASSWORD, loginAs, openSignedIn } from '../helpers/auth';
import { dropStorageByName, newAuthedRequest, seedLocalStorage } from '../helpers/seed';

/**
 * Two-factor authentication turned off, on the screens a person has: their own
 * settings (GitHub #206: the dialog never asked for the password the server
 * wants, so it always failed), and an administrator for somebody who lost
 * their authenticator (#207).
 */
const PASSWORD = 'TwoFactor!2026';

function codeFor(secret: string): string {
  const bits = [...secret].map((c) => 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5, '0')).join('');
  const key = Buffer.from((bits.match(/.{8}/g) ?? []).map((b) => parseInt(b, 2)));
  const at = Buffer.alloc(8);
  at.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30_000)));
  const mac = createHmac('sha1', key).update(at).digest();
  const o = mac[19] & 15;
  return String((mac.readUInt32BE(o) & 0x7fffffff) % 1_000_000).padStart(6, '0');
}

async function openSecurity(page: Page) {
  await page.goto('/drive/home?settings=1');
  await expect(page.getByTestId('user-settings-dialog')).toBeVisible({ timeout: 15_000 });
  await page.getByTestId('user-settings-tab-security').click();
  await expect(page.getByTestId('user-settings-security')).toBeVisible({ timeout: 15_000 });
}

async function turnOn(page: Page): Promise<string> {
  await openSecurity(page);
  await page.getByTestId('user-settings-totp-enable').click();
  const pane = page.getByTestId('user-settings-security');
  const secret = ((await pane.locator('code.fx-us__code').textContent()) ?? '').trim();
  await pane.locator('input[autocomplete="one-time-code"]').fill(codeFor(secret));
  await pane.getByRole('button', { name: 'Confirm' }).click();
  await expect(page.getByTestId('user-settings-totp-disable')).toBeVisible();
  return secret;
}

test.describe('Two-factor authentication turned off', () => {
  let id = 0;
  let email = '';
  const store = 'two-factor-files';

  test.beforeEach(async ({ playwright, baseURL }, info) => {
    const admin = await newAuthedRequest(playwright, baseURL ?? '');
    // An account with no storage gets the empty screen, not its files.
    await dropStorageByName(admin, store);
    await seedLocalStorage(admin, store, '/tmp/filex-e2e-two-factor');
    email = `two-factor-${info.project.name}-${Date.now()}@example.invalid`;
    const made = await admin.post('/api/admin/users', { data: { email, password: PASSWORD, display_name: 'Two Factor', role: 'user' } });
    expect(made.ok(), await made.text()).toBeTruthy();
    const body = await made.json();
    id = body.id ?? body.user?.id;
    await admin.dispose();
  });

  test.afterEach(async ({ playwright, baseURL }) => {
    const admin = await newAuthedRequest(playwright, baseURL ?? '');
    await admin.delete(`/api/admin/users/${id}`);
    await dropStorageByName(admin, store);
    await admin.dispose();
  });

  test('its own person: the password and a code', async ({ page }) => {
    await openSignedIn(page, '/drive/home', { email, password: PASSWORD });
    const secret = await turnOn(page);

    await page.getByTestId('user-settings-totp-disable').click();
    await page.getByTestId('user-settings-totp-password').fill('not the password');
    await page.getByTestId('user-settings-totp-code').fill(codeFor(secret));
    await page.getByTestId('user-settings-totp-disable-confirm').click();
    await expect(page.getByText('The password is not right.')).toBeVisible();

    await page.getByTestId('user-settings-totp-password').fill(PASSWORD);
    await page.getByTestId('user-settings-totp-code').fill(codeFor(secret));
    await page.getByTestId('user-settings-totp-disable-confirm').click();
    await expect(page.getByTestId('user-settings-totp-enable')).toBeVisible();

    await openSecurity(page);
    await expect(page.getByTestId('user-settings-totp-enable')).toBeVisible();
  });

  test('an administrator, for somebody who lost their authenticator', async ({ page, browser }) => {
    const theirs = await browser.newContext();
    try {
      const person = await theirs.newPage();
      await openSignedIn(person, '/drive/home', { email, password: PASSWORD });
      await turnOn(person);

      await loginAs(page);
      await page.goto(`/admin/users/${id}`);
      await page.getByTestId('user-reset-2fa').click();
      await expect(page.getByTestId('user-reset-2fa-question')).toContainText(email);
      await page.getByRole('dialog').locator('input[type="password"]').fill(ADMIN_PASSWORD);
      await page.getByTestId('user-reset-2fa-confirm').click();
      await expect(page.getByTestId('user-reset-2fa')).toHaveCount(0);

      expect((await person.request.get('/api/auth/me')).status(), 'signed out').toBe(401);
      const again = await person.request.post('/api/auth/login', { data: { email, password: PASSWORD } });
      expect(again.ok(), 'the password alone signs in').toBeTruthy();
    } finally {
      await theirs.close();
    }
  });
});
