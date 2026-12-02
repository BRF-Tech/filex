/**
 * 317 - the browser sign-in an app pairs with, both ways the code goes back
 * (task #370), in a real browser against the shared instance:
 *
 *   1. redirect: the sign-in page asks "Connect E2E Mail to filex?", Allow
 *      sends the code to the app's address, the app's exchange gets a
 *      person's key that works and is listed among the API keys;
 *   2. redirect, Cancel: back to the app with error=access_denied, no key;
 *   3. deep link (the desktop app): no question, the code is shown, and the
 *      key is made only when the app exchanges it.
 *
 *   4. secure by default (0.63, the owner's decision on #370): with no trusted
 *      return address no app connects - the page says what to do and asks
 *      nothing - and an address the list does not hold is refused by name.
 *
 * The app's address is a page server on 127.0.0.1 (http is accepted for this
 * machine only). An app connects only back to a trusted return address, so
 * the spec lists the app's origin on the shared instance (Admin → Identity
 * providers, the same setting) and empties the list again when it is done -
 * what the suite's server started with.
 */
import { test, expect, request, type APIRequestContext, type Page } from '@playwright/test';
import { createHash, randomBytes } from 'node:crypto';
import { ADMIN_EMAIL, ADMIN_PASSWORD, dismissInstallBanner } from '../helpers/auth';
import { startPageHost, type PageHost } from '../helpers/fakeIdp';
import { newAuthedRequest } from '../helpers/seed';

let app: PageHost;
let admin: APIRequestContext;

/** The trusted return addresses, as Admin → Identity providers saves them. */
async function trust(origins: string[]) {
  const r = await admin.patch('/api/admin/instance-settings', { data: { 'auth.return_origins': origins } });
  expect(r.status(), await r.text()).toBe(200);
}

test.describe.configure({ mode: 'serial' });

test.beforeAll(async ({ playwright, baseURL }) => {
  app = await startPageHost(() => ({
    '/cb': '<!doctype html><html><head><meta charset="utf-8"><title>app</title></head><body><p id="app">app callback</p></body></html>',
  }));
  admin = await newAuthedRequest(playwright, baseURL ?? '');
  await trust([app.origin]);
});
test.afterAll(async () => {
  if (admin) {
    await trust([]);
    await admin.dispose();
  }
  await app?.stop();
});

function pkce() {
  const verifier = randomBytes(40).toString('base64url');
  const challenge = createHash('sha256').update(verifier).digest('base64url');
  return { verifier, challenge, state: randomBytes(16).toString('hex') };
}

/** Signs in on the sign-in page the app opened (the form, not the API). */
async function signInOnThePage(page: Page, url: string) {
  await dismissInstallBanner(page);
  await page.goto(url);
  await page.getByLabel(/e-?mail|kullanıcı adı/i).fill(ADMIN_EMAIL);
  await page.getByLabel(/password|parola/i).fill(ADMIN_PASSWORD);
  await page
    .getByRole('button', { name: 'Sign in', exact: true })
    .or(page.getByRole('button', { name: 'Oturum aç', exact: true }))
    .first()
    .click();
}

test('redirect: Allow sends a code the app exchanges for a working key', async ({ page, baseURL }) => {
  const { verifier, challenge, state } = pkce();
  const redirect = `${app.origin}/cb`;
  const q = new URLSearchParams({
    connect_state: state, connect_challenge: challenge, redirect_uri: redirect, name: 'E2E Mail', scope: 'read,write',
  });
  await signInOnThePage(page, `/admin/login?${q}`);

  const consent = page.getByTestId('connect-consent');
  await expect(page.getByTestId('connect-title')).toContainText('E2E Mail', { timeout: 15_000 });
  await expect(page.getByTestId('connect-body')).toContainText('127.0.0.1');
  await expect(page.getByTestId('connect-body')).toContainText(ADMIN_EMAIL);
  await expect(consent).toBeVisible();

  await page.getByTestId('connect-allow').click();
  await page.waitForURL((u) => u.href.startsWith(redirect), { timeout: 15_000 });
  const back = new URL(page.url());
  expect(back.searchParams.get('state')).toBe(state);
  const code = back.searchParams.get('code') ?? '';
  expect(code).toMatch(/^[0-9a-f]{64}$/);

  // The app's server, with no session: the exchange alone.
  const appServer = await request.newContext();
  const ex = await appServer.post(`${baseURL}/api/auth/connect/exchange`, { data: { state, code, verifier, redirect_uri: redirect } });
  expect(ex.status(), await ex.text()).toBe(200);
  const { token, email } = (await ex.json()) as { token: string; email: string };
  expect(email).toBe(ADMIN_EMAIL);
  const me = await appServer.get(`${baseURL}/api/auth/me`, { headers: { Authorization: `Bearer ${token}` } });
  expect(me.status()).toBe(200);

  // Listed among the person's keys, by the app's name and host.
  const keys = await page.request.get(`${baseURL}/api/tokens`);
  expect(keys.status()).toBe(200);
  expect(JSON.stringify(await keys.json())).toContain('E2E Mail (127.0.0.1)');

  // One use.
  const again = await appServer.post(`${baseURL}/api/auth/connect/exchange`, { data: { state, code, verifier, redirect_uri: redirect } });
  expect(again.status()).toBe(400);
  await appServer.dispose();
});

test('redirect: Cancel goes back with access_denied and makes no key', async ({ page, baseURL }) => {
  const { challenge, state } = pkce();
  const redirect = `${app.origin}/cb`;
  const q = new URLSearchParams({ connect_state: state, connect_challenge: challenge, redirect_uri: redirect, name: 'E2E Cancel' });
  await signInOnThePage(page, `/admin/login?${q}`);
  await expect(page.getByTestId('connect-title')).toContainText('E2E Cancel', { timeout: 15_000 });
  await page.getByTestId('connect-cancel').click();
  await page.waitForURL((u) => u.href.startsWith(redirect), { timeout: 15_000 });
  const back = new URL(page.url());
  expect(back.searchParams.get('error')).toBe('access_denied');
  expect(back.searchParams.get('state')).toBe(state);
  expect(back.searchParams.get('code')).toBeNull();
  const keys = await page.request.get(`${baseURL}/api/tokens`);
  expect(JSON.stringify(await keys.json())).not.toContain('E2E Cancel');
});

test('deep link: the desktop is not asked, and its key is made at the exchange', async ({ page, baseURL }) => {
  const { verifier, challenge, state } = pkce();
  // The code from the browser half's own answer: the deep link it then
  // follows (filex://) goes nowhere in a test browser, and each engine treats
  // a scheme with no handler its own way.
  const parked = page.waitForResponse((r) => r.url().endsWith('/api/auth/desktop/complete') && r.request().method() === 'POST');
  const q = new URLSearchParams({ desktop_state: state, desktop_challenge: challenge });
  await signInOnThePage(page, `/admin/login?${q}`);
  const answer = await parked;
  expect(answer.status()).toBe(200);
  const code = ((await answer.json()) as { code: string }).code;
  expect(code).toMatch(/^[0-9a-f]{64}$/);
  await expect(page.getByTestId('connect-consent'), 'the desktop is not asked').toHaveCount(0);

  const listed = async () => JSON.stringify(await (await page.request.get(`${baseURL}/api/tokens`)).json());
  const before = (await listed()).split('filex desktop').length;
  const desktop = await request.newContext();
  const ex = await desktop.post(`${baseURL}/api/auth/desktop/exchange`, { data: { state, code, verifier } });
  expect(ex.status(), await ex.text()).toBe(200);
  await desktop.dispose();
  expect((await listed()).split('filex desktop').length).toBe(before + 1);
});

test('secure by default: with no trusted return address no app connects, and the page says what to do', async ({ page }) => {
  const { challenge, state } = pkce();
  const redirect = `${app.origin}/cb`;
  await trust([]);
  try {
    const q = new URLSearchParams({ connect_state: state, connect_challenge: challenge, redirect_uri: redirect, name: 'E2E Closed' });
    await signInOnThePage(page, `/admin/login?${q}`);
    const said = page.getByTestId('connect-error');
    await expect(said).toBeVisible({ timeout: 15_000 });
    await expect(said).toContainText('127.0.0.1');
    await expect(said).toContainText(/Trusted return addresses|Güvenilen dönüş adresleri/);
    await expect(page.getByTestId('connect-allow'), 'nothing is asked').toHaveCount(0);
    await expect(page.getByTestId('connect-title')).toHaveCount(0);
  } finally {
    await trust([app.origin]);
  }
});

test('an address the list does not hold is refused by name, and nothing is asked', async ({ page }) => {
  const { challenge, state } = pkce();
  const elsewhere = new URL(app.origin);
  elsewhere.port = String(Number(elsewhere.port) === 65535 ? 65534 : Number(elsewhere.port) + 1);
  const q = new URLSearchParams({ connect_state: state, connect_challenge: challenge, redirect_uri: `${elsewhere.origin}/cb`, name: 'E2E Elsewhere' });
  await signInOnThePage(page, `/admin/login?${q}`);
  const said = page.getByTestId('connect-error');
  await expect(said).toBeVisible({ timeout: 15_000 });
  await expect(said).toContainText(/trusted return addresses|güvenilen dönüş adreslerine/);
  await expect(page.getByTestId('connect-allow')).toHaveCount(0);
});
