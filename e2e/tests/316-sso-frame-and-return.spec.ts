/**
 * 316 - single sign-on from inside another app's frame, and the SSO start
 * that ends at another app's address (tasks #371, #372), in a real browser
 * against a real binary, a fake identity provider (helpers/fakeIdp) and a
 * host page on another port of 127.0.0.1 (same site, as a webmail and its
 * filex on one domain are):
 *
 *   1. frameless: the SSO button signs in in the same window, as always;
 *   2. framed: the button opens a window of its own, the window signs in and
 *      closes, and the frame carries on signed in;
 *   3. framed with the window blocked: "Sign in in a new tab" does the same;
 *   4. the chain a portal runs before its webmail: `return_to` + `silent=1`
 *      with nobody signed in at the provider comes back marked failed; with
 *      somebody signed in it comes back clean, the frame then opens signed in
 *      with no click, and a second pass skips the provider.
 *
 * ⚠ One filex for the spec (helpers/extraInstance): it needs SSO, a frame
 * ancestor and a trusted return address the shared instance does not carry.
 * Needs E2E_FILEX_BIN; a machine without one skips.
 */
import { test, expect, type Page, type Frame } from '@playwright/test';
import fs from 'node:fs';
import { dismissInstallBanner } from '../helpers/auth';
import { bootExtraInstance, type ExtraInstance } from '../helpers/extraInstance';
import { startFakeIdp, startPageHost, type FakeIdp, type PageHost } from '../helpers/fakeIdp';

const BIN = process.env.E2E_FILEX_BIN ?? '';

test.describe.configure({ mode: 'serial' });

let idp: FakeIdp;
let host: PageHost;
let filex: ExtraInstance;

test.beforeAll(async () => {
  test.skip(!BIN || !fs.existsSync(BIN), 'no binary to boot an SSO instance with (E2E_FILEX_BIN)');
  idp = await startFakeIdp();
  host = await startPageHost(() => ({
    '/frame': `<!doctype html><html><head><meta charset="utf-8"><title>host</title></head><body style="margin:0">
<iframe id="fx" src="${filex?.base ?? ''}/drive/explore" style="border:0;width:100vw;height:96vh"></iframe></body></html>`,
    '/landing': '<!doctype html><html><head><meta charset="utf-8"><title>landing</title></head><body><p id="where">landed</p></body></html>',
  }));
  filex = await bootExtraInstance(BIN, {
    label: 'sso-frame',
    env: {
      FILEX_AUTH_DRIVERS: 'local,oidc',
      FILEX_OIDC_ISSUER: idp.issuer,
      FILEX_OIDC_CLIENT_ID: idp.clientId,
      FILEX_OIDC_CLIENT_SECRET: idp.clientSecret,
      FILEX_OIDC_TRUST_EMAIL: 'true',
      FILEX_FRAME_ANCESTORS: host.origin,
      FILEX_AUTH_RETURN_ORIGINS: host.origin,
    },
  });
});

test.afterAll(async () => {
  await filex?.stop();
  await host?.stop();
  await idp?.stop();
});

/** The sign-in page's first SSO button (one per provider). */
function ssoButton(where: Page | Frame) {
  return where.locator('button.lg-btn--sso').first();
}

/** What the frame's own document gets from /api/auth/me: the frame's
 *  cookies, not the test's. 200 = the frame is signed in. (A new SSO account
 *  has no storage yet, so the explorer it opens has nothing to show.) */
async function frameSignedIn(frame: Frame): Promise<number> {
  try {
    return await frame.evaluate(async () => (await fetch('/api/auth/me', { credentials: 'include' })).status);
  } catch {
    return 0;
  }
}

/** The filex frame of the host page, once it has a document. */
async function filexFrame(page: Page): Promise<Frame> {
  await expect.poll(() => page.frames().find((f) => f.url().startsWith(filex.base))?.url() ?? '', { timeout: 15_000 }).not.toBe('');
  return page.frames().find((f) => f.url().startsWith(filex.base))!;
}

test('frameless: the SSO button signs in in the same window', async ({ page, context }) => {
  idp.signIn('frameless@idp.example', 'frameless-1');
  await dismissInstallBanner(page);
  let popups = 0;
  context.on('page', () => popups++);
  await page.goto(`${filex.base}/admin/login`);
  await ssoButton(page).click();
  await page.waitForURL((u) => u.href.startsWith(filex.base) && !u.pathname.includes('/login'), { timeout: 20_000 });
  const me = await page.request.get(`${filex.base}/api/auth/me`);
  expect(me.status()).toBe(200);
  expect((await me.json()).user.email).toBe('frameless@idp.example');
  expect(popups, 'no window of its own outside a frame').toBe(0);
});

test('framed: the SSO button signs in in a window of its own, and the frame carries on', async ({ page, context }) => {
  idp.signIn('framed@idp.example', 'framed-1');
  await dismissInstallBanner(page);
  await page.goto(`${host.origin}/frame`);
  const frame = await filexFrame(page);
  const button = ssoButton(frame);
  await expect(button).toBeVisible({ timeout: 15_000 });

  const popupOpened = context.waitForEvent('page');
  await button.click();
  const popup = await popupOpened;
  // The window signs in, lands on the close page and closes itself.
  await popup.waitForEvent('close', { timeout: 20_000 });
  const last = idp.authorizes[idp.authorizes.length - 1];
  expect(last.get('prompt'), 'an interactive sign-in').toBeNull();

  // The frame goes on as after a password sign-in: off the sign-in page,
  // into the explorer it was asked for.
  await expect.poll(() => frame.url(), { timeout: 20_000 }).not.toContain('/login');
  await expect.poll(() => frameSignedIn(frame), { timeout: 20_000 }).toBe(200);
  const me = await context.request.get(`${filex.base}/api/auth/me`);
  expect((await me.json()).user.email).toBe('framed@idp.example');
});

test('framed with the window blocked: "Sign in in a new tab" does the same', async ({ browser }) => {
  const context = await browser.newContext();
  const page = await context.newPage();
  idp.signIn('blocked@idp.example', 'blocked-1');
  await dismissInstallBanner(page);
  // A browser that blocks the window: window.open answers null in every frame.
  await page.addInitScript(() => {
    window.open = () => null;
  });
  await page.goto(`${host.origin}/frame`);
  const frame = await filexFrame(page);
  await ssoButton(frame).click();
  const link = frame.getByTestId('login-sso-popup-link');
  await expect(link).toBeVisible();
  const tabOpened = context.waitForEvent('page');
  await link.click();
  const tab = await tabOpened;
  // The new tab ends on the "Signed in" page (it may or may not close itself:
  // a tab a link opened is not always the page's to close).
  await expect.poll(() => (tab.isClosed() ? 'closed' : tab.url()), { timeout: 20_000 }).toMatch(/closed|\/api\/auth\/oidc\/done/);
  await expect.poll(() => frame.url(), { timeout: 20_000 }).not.toContain('/login');
  await expect.poll(() => frameSignedIn(frame), { timeout: 20_000 }).toBe(200);
  await context.close();
});

test('the chain: return_to with silent=1 comes back failed, then signed in, then without the provider', async ({ browser }) => {
  const context = await browser.newContext();
  const page = await context.newPage();
  await dismissInstallBanner(page);
  idp.signIn('chain@idp.example', 'chain-1');
  const start = (silent: boolean) =>
    `${filex.base}/api/auth/oidc/start?` +
    new URLSearchParams({ return_to: `${host.origin}/landing?c=a%2Fb`, ...(silent ? { silent: '1' } : {}) }).toString();

  // Nobody signed in at the provider: straight back, marked failed.
  idp.signedOut(true);
  await page.goto(start(true));
  await page.waitForURL((u) => u.href.startsWith(`${host.origin}/landing`), { timeout: 20_000 });
  expect(page.url()).toBe(`${host.origin}/landing?c=a%2Fb&filex_sso=failed`);
  expect(idp.authorizes[idp.authorizes.length - 1].get('prompt')).toBe('none');
  const none = await context.request.get(`${filex.base}/api/auth/me`);
  expect(none.status(), 'no session came of it').toBe(401);

  // Signed in at the provider: back clean, with filex's session open.
  idp.signedOut(false);
  await page.goto(start(true));
  await page.waitForURL((u) => u.href.startsWith(`${host.origin}/landing`), { timeout: 20_000 });
  expect(page.url()).toBe(`${host.origin}/landing?c=a%2Fb`);
  await expect(page.locator('#where')).toHaveText('landed');

  // The host's frame now opens signed in, without a click.
  await page.goto(`${host.origin}/frame`);
  const frame = await filexFrame(page);
  await expect.poll(() => frameSignedIn(frame), { timeout: 20_000 }).toBe(200);
  expect(frame.url()).toContain('/drive/explore');
  await expect(ssoButton(frame)).toHaveCount(0);

  // A second pass: the provider is not asked.
  const before = idp.authorizes.length;
  await page.goto(start(true));
  await page.waitForURL((u) => u.href.startsWith(`${host.origin}/landing`), { timeout: 20_000 });
  expect(idp.authorizes.length).toBe(before);
  await context.close();
});

test('an address that is not trusted is never where a sign-in ends', async ({ browser }) => {
  const context = await browser.newContext();
  const page = await context.newPage();
  await dismissInstallBanner(page);
  idp.signIn('untrusted@idp.example', 'untrusted-1');
  await page.goto(`${filex.base}/api/auth/oidc/start?` + new URLSearchParams({ return_to: 'http://127.0.0.2:9/landing' }).toString());
  await page.waitForURL((u) => u.href.startsWith(filex.base) && !u.pathname.startsWith('/api/'), { timeout: 20_000 });
  expect(page.url()).not.toContain('127.0.0.2');
  await context.close();
});
