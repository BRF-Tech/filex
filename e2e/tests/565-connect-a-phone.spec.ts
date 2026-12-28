/**
 * 565 - User settings → Devices → "Connect a phone": the browser shows a QR
 * code, a phone reads it and shows a number, the person picks that number out of
 * three, and the phone has a key of its own that this list ends. The phone here is an HTTP
 * client that does what the app does with the code's address.
 */
import { createHash, randomBytes } from 'node:crypto';
import { test, expect, type APIRequestContext, type APIResponse, type Page } from '@playwright/test';
import { apiLogin, loginAs, openSignedIn } from '../helpers/auth';
import { confirmRowAction } from '../helpers/rowMenu';

const secret = () => randomBytes(32).toString('base64url');

/** What the app does with a code: src/qr-connect.ts of filex-mobile. */
async function phone(playwright: { request: { newContext(o: object): Promise<APIRequestContext> } }, baseURL: string, ticket: string, name: string) {
  const http = await playwright.request.newContext({ baseURL });
  const verifier = secret();
  const challenge = createHash('sha256').update(verifier).digest('base64url');
  const claimed = await http.post('/api/auth/device/claim', { data: { ticket, challenge, name } });
  const body = await claimed.json();
  return {
    status: claimed.status(),
    body,
    exchange: () => http.post('/api/auth/device/exchange', { data: { claim: body.claim, verifier } }),
    confirm: () => http.post('/api/auth/device/confirm', { data: { claim: body.claim, verifier } }),
    me: (token: string) => http.get('/api/auth/me', { headers: { Authorization: `Bearer ${token}` } }),
    done: () => http.dispose(),
  };
}

/** What the phone is handed. It asks again while the answer is 202, as the app
 *  does: the page's "allow" may still be on its way to the server. */
async function allowed(app: { exchange: () => Promise<APIResponse> }): Promise<APIResponse> {
  let answer = await app.exchange();
  for (const end = Date.now() + 10_000; answer.status() === 202 && Date.now() < end; answer = await app.exchange()) {
    await new Promise((r) => setTimeout(r, 200));
  }
  expect(answer.status()).toBe(200);
  return answer;
}

async function openDevices(page: Page) {
  await page.goto('/drive/?settings=1');
  await page.getByTestId('user-settings-tab-devices').click();
  await expect(page.getByTestId('devices-panel')).toBeVisible();
}

/** The code's ticket, out of the answer the page drew the picture from. */
async function showCode(page: Page): Promise<string> {
  const answer = page.waitForResponse((r) => r.url().includes('/api/auth/device/start'));
  await page.getByTestId('devices-connect').click();
  const { link } = await (await answer).json();
  await expect(page.getByTestId('devices-qr').locator('svg')).toBeVisible();
  return new URL(link).searchParams.get('ticket') ?? '';
}

/** Pictures: E2E_SHOTS_DIR, when set. */
const SHOTS = process.env.E2E_SHOTS_DIR || '';

for (const scheme of ['light', 'dark'] as const) {
  test(`a phone is connected and disconnected (${scheme})`, async ({ page, playwright, baseURL }, info) => {
    const shot = async (name: string) => {
      const path = SHOTS ? `${SHOTS}/565-${name}-${scheme}.png` : undefined;
      await info.attach(`${name}-${scheme}`, { body: await page.screenshot({ path }), contentType: 'image/png' });
    };
    const name = `filex Android - Pixel ${scheme} ${Date.now()}`;
    await page.emulateMedia({ colorScheme: scheme });
    await loginAs(page);
    await openDevices(page);

    const ticket = await showCode(page);
    // A camera reads dark on light, in the dark theme too.
    await expect(page.getByTestId('devices-qr')).toHaveCSS('background-color', 'rgb(255, 255, 255)');
    await shot('code');

    const first = await phone(playwright, baseURL ?? '', ticket, name);
    expect(first.status).toBe(200);
    const numbers = page.getByTestId('devices-choices').getByRole('button');
    await expect(numbers).toHaveCount(3);
    await expect(page.getByTestId('devices-asks')).toContainText(name);
    await shot('asks');

    // The code is spent, and nothing is handed over before the person allows it.
    const second = await phone(playwright, baseURL ?? '', ticket, 'another phone');
    expect(second.status).toBe(409);
    expect(second.body.error).toBe('device_code_used');
    expect((await first.exchange()).status()).toBe(202);

    // By the keyboard alone.
    const own = page.getByTestId(`devices-choice-${first.body.check}`);
    await numbers.first().focus();
    for (let i = 0; i < 2 && !(await own.evaluate((el) => el === document.activeElement)); i++) await page.keyboard.press('Tab');
    await expect(own).toBeFocused();
    await shot('focus');
    await page.keyboard.press('Enter');
    const given = await allowed(first);
    // Handed over, not confirmed: no key yet, and nothing says "connected".
    expect((await first.me((await given.json()).token)).status()).toBe(401);
    await expect(page.getByTestId('devices-pairing')).toHaveAttribute('data-state', 'allowed');
    expect((await first.confirm()).status()).toBe(200);
    await expect(page.getByTestId('devices-ended')).toContainText(name);
    await expect(page.getByTestId('devices-panel').getByRole('row').filter({ hasText: name })).toBeVisible();
    await shot('connected');
    await second.done();
    await first.done();
  });
}

test('the phone gets a key that works until it is disconnected here', async ({ page, playwright, baseURL }) => {
  const name = `filex iOS - iPhone ${Date.now()}`;
  await loginAs(page);
  await openDevices(page);
  const app = await phone(playwright, baseURL ?? '', await showCode(page), name);
  await page.getByTestId(`devices-choice-${app.body.check}`).click();
  await expect(page.getByTestId('devices-choices')).toHaveCount(0);
  const { token } = await (await allowed(app)).json();
  expect((await app.confirm()).status()).toBe(200);
  expect((await app.me(token)).status()).toBe(200);

  const row = page.getByTestId('devices-panel').getByRole('row').filter({ hasText: name });
  await expect(row).toBeVisible();
  await confirmRowAction(row, /^(Disconnect|Bağlantıyı kes)$/, /\?/);
  await expect(row).toHaveCount(0);
  expect((await app.me(token)).status()).toBe(401);
  await app.done();
});

test("the person's Cancel turns the phone away", async ({ page, playwright, baseURL }) => {
  await loginAs(page);
  await openDevices(page);
  const app = await phone(playwright, baseURL ?? '', await showCode(page), 'filex Android - turned away');
  await expect(page.getByTestId('devices-choices')).toBeVisible();
  await page.getByTestId('devices-cancel').click();
  await expect.poll(async () => (await app.exchange()).status()).toBe(403);
  await app.done();
});

test('a wrong number lets nobody in', async ({ page, playwright, baseURL }, info) => {
  await loginAs(page);
  await openDevices(page);
  const app = await phone(playwright, baseURL ?? '', await showCode(page), 'filex Android - somebody else');
  const numbers = page.getByTestId('devices-choices').getByRole('button');
  await expect(numbers).toHaveCount(3);
  const shown = (await numbers.allTextContents()).map((n) => n.trim());
  expect(shown).toContain(app.body.check);
  await page.getByTestId(`devices-choice-${shown.find((n) => n !== app.body.check)}`).click();
  await expect(page.getByTestId('devices-wrong')).toBeVisible();
  const path = SHOTS ? `${SHOTS}/565-wrong.png` : undefined;
  await info.attach('wrong', { body: await page.screenshot({ path }), contentType: 'image/png' });
  expect((await app.exchange()).status()).toBe(403);
  await app.done();
});

test('a changed password signs the phone out, unless the person unticks it', async ({ page, playwright, baseURL }, info) => {
  const admin = await playwright.request.newContext({ baseURL });
  await apiLogin(admin);
  const who = { email: `pw-devices-${Date.now()}@example.com`, first: 'First-Passw0rd-1', second: 'Second-Passw0rd-2', third: 'Third-Passw0rd-3' };
  const made = await admin.post('/api/admin/users', { data: { email: who.email, password: who.first, role: 'user' } });
  expect(made.ok()).toBe(true);
  const { id } = await made.json();
  try {
    // Not the form: it waits for the administrator's start page (/admin).
    await openSignedIn(page, '/drive/home', { email: who.email, password: who.first });
    await openDevices(page);
    const app = await phone(playwright, baseURL ?? '', await showCode(page), 'filex Android - Pixel');
    await page.getByTestId(`devices-choice-${app.body.check}`).click();
    await expect(page.getByTestId('devices-choices')).toHaveCount(0);
    const { token } = await (await allowed(app)).json();
    expect((await app.confirm()).status()).toBe(200);

    const change = async (from: string, to: string, signOut: boolean) => {
      await page.getByTestId('user-settings-tab-security').click();
      const pane = page.getByTestId('user-settings-security');
      const box = pane.getByTestId('user-settings-signout-devices');
      await expect(box).toBeChecked();
      if (!signOut) await box.uncheck();
      const fields = pane.locator('input[type="password"]');
      await fields.nth(0).fill(from);
      await fields.nth(1).fill(to);
      await fields.nth(2).fill(to);
      if (signOut) {
        const path = SHOTS ? `${SHOTS}/565-password.png` : undefined;
        await info.attach('password', { body: await page.screenshot({ path }), contentType: 'image/png' });
      }
      const answered = page.waitForResponse((r) => r.url().endsWith('/api/auth/password'));
      await pane.locator('form button[type="submit"]').click();
      expect((await answered).status()).toBe(200);
    };
    await change(who.first, who.second, false);
    expect((await app.me(token)).status()).toBe(200);
    await change(who.second, who.third, true);
    expect((await app.me(token)).status()).toBe(401);

    // This browser is still in, and the list says the phone is not.
    await page.getByTestId('user-settings-tab-devices').click();
    await expect(page.getByTestId('devices-panel')).toBeVisible();
    await expect(page.getByTestId('devices-panel').getByRole('row').filter({ hasText: 'Pixel' })).toHaveCount(0);
    await app.done();
  } finally {
    await admin.delete(`/api/admin/users/${id}`);
    await admin.dispose();
  }
});
