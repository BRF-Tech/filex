/**
 * 699-notification-places - an administrators' notification leads to the page
 * it is about, on the record: a request to install an app opens its review, an
 * app's update opens that app. From the bell, from "View all" and from the
 * history on the Notifications page. A member is never shown one.
 *
 * The notices come from what really makes them: an API key's request, and a
 * check for updates against a source this spec serves (as 171 and 177).
 */
import { test, expect, type APIRequestContext, type Page } from '@playwright/test';
import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { loginAs } from '../helpers/auth';
import { newAuthedRequest } from '../helpers/seed';

const MEMBER = 'notif-places@example.com';
const MEMBER_PASSWORD = 'notif-places-pw-2026';

interface Row {
  id: number;
  event: string;
  title: string;
  opens?: boolean;
  target?: { kind: string; id?: string; record?: string };
  meta?: Record<string, unknown>;
}

let version = '1.0.0';
let server: Server;
let origin = '';
let app = '';
let asked = '';

const manifest = (name: string) =>
  JSON.stringify({
    manifest_version: 1,
    name,
    version,
    label: { en: name, tr: name },
    languages: ['en', 'tr'],
    permissions: [],
    ui_locales: { eo: { 'common.cancel': 'Nuligi' } },
  });

async function remove(api: APIRequestContext, name: string) {
  const list = await api.get('/api/admin/app-plugins');
  for (const p of list.ok() ? ((await list.json()).plugins ?? []) : []) {
    if (p.name === name) await api.delete(`/api/admin/app-plugins/${p.id}?confirm=${encodeURIComponent(p.name)}`);
  }
}

async function notice(api: APIRequestContext, event: string, plugin: string): Promise<Row> {
  const { items } = await (await api.get('/api/notifications?limit=50&targets=admin')).json();
  const row = (items as Row[]).find((n) => n.event === event && n.meta?.plugin === plugin);
  expect(row, `${event} for ${plugin}`).toBeTruthy();
  return row!;
}

async function openBell(page: Page) {
  await page.getByTestId('notification-bell').click();
  await expect(page.getByTestId('notification-panel')).toBeVisible();
}

test.describe.serial('a notification leads to the page it is about', () => {
  let api: APIRequestContext;
  let request: { id: number };
  let update: Row;
  let requested: Row;

  test.beforeAll(async ({ playwright, baseURL }, info) => {
    const run = `${info.project.name.replace(/[^a-z]/g, '').slice(0, 8)}-${Date.now().toString(36)}`;
    app = `lang-e2e-place-${run}`;
    asked = `lang-e2e-asked-${run}`;
    server = createServer((req, res) => {
      const name = (req.url ?? '').split('/')[1];
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(manifest(name));
    });
    await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
    origin = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
    api = await newAuthedRequest(playwright, baseURL ?? '');

    // An app with a newer version at its source.
    const made = await api.post('/api/admin/app-plugins', {
      data: { url: '', manifest_url: `${origin}/${app}/filex-app.json`, permissions: [] },
    });
    expect(made.status(), await made.text()).toBe(201);
    version = '1.0.1';
    expect((await api.post('/api/admin/app-plugins/updates/check', { timeout: 120_000 })).status()).toBe(200);
    update = await notice(api, 'app_update_available', app);

    // An API key's request.
    const minted = await api.post('/api/admin/ai-tokens', { data: { label: 'e2e-places', scopes: 'admin,read' } });
    expect(minted.status(), await minted.text()).toBe(201);
    const key = await playwright.request.newContext({
      baseURL,
      extraHTTPHeaders: { Authorization: `Bearer ${(await minted.json()).token}` },
    });
    const left = await key.post('/api/admin/plugin-requests', {
      data: { kind: 'app', manifest_url: `${origin}/${asked}/filex-app.json`, reason: 'The team reads Esperanto' },
    });
    expect(left.status(), await left.text()).toBe(201);
    request = (await left.json()).request;
    await key.dispose();
    requested = await notice(api, 'plugin_requested', asked);

    await api.post('/api/admin/users', { data: { email: MEMBER, password: MEMBER_PASSWORD, role: 'user' } });
  });

  test.afterAll(async () => {
    if (request) await api.post(`/api/admin/plugin-requests/${request.id}/reject`, { data: { reason: 'e2e' } });
    await remove(api, app);
    await api.dispose();
    await new Promise<void>((ok) => server.close(() => ok()));
  });

  test.beforeEach(async ({ page }) => {
    await page.addInitScript(() => localStorage.setItem('filex.tourDone', '1'));
  });

  test('the bell: a request opens its review, again when it is clicked again', async ({ page }) => {
    await loginAs(page);
    await page.goto('/admin/users');
    for (let i = 0; i < 2; i++) {
      await openBell(page);
      await page.getByTestId('notification-row').filter({ hasText: requested.title }).first().click();
      const review = page.getByTestId('plugin-request-review');
      await expect(review).toContainText(asked);
      await expect(page).toHaveURL(/\/admin\/plugins(\?tab=\w+)?$/);
      if (i === 0) await page.screenshot({ path: test.info().outputPath('request-review.png') });
      await page.keyboard.press('Escape');
      await expect(review).toHaveCount(0);
    }
  });

  test('the full list: an app update opens that app', async ({ page }) => {
    await loginAs(page);
    await page.goto('/drive/explore');
    await openBell(page);
    await page.getByTestId('notification-view-all').click();
    const list = page.getByTestId('notifications-screen');
    await list.getByTestId('notification-row').filter({ hasText: update.title }).first().click();
    await expect(page).toHaveURL(new RegExp(`/plugins/apps/${app}$`));
    await expect(page.getByRole('main').last()).toContainText(app);
    await page.screenshot({ path: test.info().outputPath('app-page.png') });
  });

  test('the history on the Notifications page leads there too', async ({ page }) => {
    await loginAs(page);
    await page.goto('/admin/notifications');
    await page.getByTestId(`notif-lead-${update.id}`).click();
    await expect(page).toHaveURL(new RegExp(`/admin/plugins/apps/${app}$`));
  });

  test('a member is shown neither, and an older client gets a plain row', async ({ playwright, baseURL }) => {
    const { items } = await (await api.get('/api/notifications?limit=50')).json();
    const old = (items as Row[]).find((n) => n.id === update.id)!;
    expect(old.opens).toBe(false);
    expect(old.target).toBeUndefined();

    const member = await playwright.request.newContext({ baseURL });
    const signedIn = await member.post('/api/auth/login', { data: { email: MEMBER, password: MEMBER_PASSWORD } });
    expect(signedIn.ok(), await signedIn.text()).toBe(true);
    const theirs = (await (await member.get('/api/notifications?limit=100&targets=admin')).json()).items as Row[];
    expect(theirs.filter((n) => n.target?.kind === 'admin' || n.event.startsWith('app_') || n.event === 'plugin_requested')).toEqual([]);
    await member.dispose();
  });
});
