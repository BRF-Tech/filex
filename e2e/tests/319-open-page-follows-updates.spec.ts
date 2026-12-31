/**
 * 319-open-page-follows-updates - a page that is open follows what an
 * administrator changes, and says when filex itself was updated under it:
 *
 *   1. an app installed, updated, switched off, switched on and removed shows
 *      in the right-click menu of an explorer that is open, without a reload
 *      (`apps.changed`, docs/REALTIME.md);
 *   2. ⚠ a file OPEN in that app stays open through an update and through the
 *      app being switched off: the very same frame, with what was typed in it;
 *   3. a server that carries another build of the web app than the page was
 *      loaded as brings "filex was updated"; nothing reloads by itself,
 *      and Reload loads the page once.
 *
 * The app is an interface-only app built here (228's shape). The other build is
 * played by changing the header the server names it with: a second real build
 * would be a second release.
 */
import { test, expect, type APIRequestContext, type Page } from '@playwright/test';
import { mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { openSignedIn } from '../helpers/auth';
import { dropStorageByName, newAuthedRequest, seedLocalStorage, storageRoot } from '../helpers/seed';
import { installInterfaceApp, openAppInterface, removeAppByName } from '../helpers/appInterface';
import { zip } from '../helpers/zip';

const APP_JS = `
(async () => {
  await new Promise((resolve, reject) => {
    addEventListener('message', (ev) => {
      if (ev.source === parent && ev.data && ev.data.type === 'filex:port' && ev.ports[0]) resolve(ev.ports[0]);
    });
    parent.postMessage({ type: 'filex:hello', v: 1 }, '*');
    setTimeout(() => reject(new Error('filex did not answer')), 10000);
  });
  document.body.dataset.ready = '1';
})().catch((e) => { document.body.dataset.error = String(e.message || e); });
`;
/** Each version's bundle differs, so each has an address of its own. */
const bundle = (version: string) =>
  zip({
    'index.html': `<!doctype html><html><head><meta charset="utf-8"><script src="app.js" defer></script></head><body><h1>v${version}</h1><textarea></textarea></body></html>`,
    'app.js': APP_JS,
  });

test.describe.serial('An open page follows updates', () => {
  let api: APIRequestContext;
  let app = '';
  let ext = '';
  let store = '';

  const manifest = (version: string, actions: string[]) => ({
    manifest_version: 1,
    name: app,
    version,
    label: { en: app },
    permissions: ['files:read'],
    ui: { bundle: {} },
    views: [{ id: 'view', placement: 'viewer', ui: 'index.html', label: { en: app }, applies: { ext: [ext] } }],
    actions: actions.map((a) => ({ id: a.toLowerCase(), label: { en: `${a} it` }, view: 'view', applies: { kind: 'file', ext: [ext] } })),
  });
  const appId = async () => {
    const list = (await (await api.get('/api/admin/app-plugins')).json()) as { plugins: { id: number; name: string }[] };
    return list.plugins.find((p) => p.name === app)!.id;
  };
  const upgrade = async (version: string, actions: string[]) => {
    const res = await api.post(`/api/admin/app-plugins/${await appId()}/upgrade`, {
      multipart: {
        manifest: { name: 'filex-app.json', mimeType: 'application/json', buffer: Buffer.from(JSON.stringify(manifest(version, actions))) },
        ui: { name: 'ui.zip', mimeType: 'application/zip', buffer: bundle(version) },
      },
    });
    expect(res.ok(), `upgrade: ${res.status()} ${await res.text()}`).toBe(true);
  };
  const enable = async (enabled: boolean) => {
    const res = await api.patch(`/api/admin/app-plugins/${await appId()}`, { data: { enabled } });
    expect(res.ok(), await res.text()).toBe(true);
  };

  test.beforeAll(async ({ playwright, baseURL }, info) => {
    const tag = info.project.name.replace(/[^a-z]/g, '').slice(0, 8) || 'x';
    app = `liv-${tag}`;
    ext = `liv${tag.slice(0, 3)}`;
    store = `e2e-liv-${tag}-${Date.now()}`;
    api = await newAuthedRequest(playwright, baseURL ?? '');
    await removeAppByName(api, app);
    const mount = `/tmp/filex-${store}`;
    mkdirSync(storageRoot(mount), { recursive: true });
    writeFileSync(join(storageRoot(mount), `doc.${ext}`), 'a document');
    await seedLocalStorage(api, store, mount);
  });

  test.afterAll(async () => {
    await removeAppByName(api, app);
    await dropStorageByName(api, store);
    await api.dispose();
  });

  /** The app's rows in the file's right-click menu, opened anew. */
  async function offered(page: Page): Promise<string[]> {
    await page.locator(`[data-fe-path="${store}://doc.${ext}"]`).first().click({ button: 'right' });
    const menu = page.locator('.fe-ctx').last();
    await expect(menu).toBeVisible();
    const text = await menu.innerText();
    await page.keyboard.press('Escape');
    await expect(page.locator('.fe-ctx')).toHaveCount(0);
    return ['Stamp', 'Fold'].filter((a) => text.includes(`${a} it`));
  }

  test('the menu follows an app being installed, updated, switched and removed', async ({ page }) => {
    await openSignedIn(page, `/admin/explore?storage=${encodeURIComponent(store)}`);
    await page.locator(`[data-fe-path="${store}://doc.${ext}"]`).first().waitFor();
    await page.evaluate(() => ((window as unknown as { __loadedOnce: boolean }).__loadedOnce = true));
    const follows = (what: string, rows: string[]) => expect.poll(() => offered(page), { message: what, timeout: 15_000 }).toEqual(rows);

    await follows('before', []);
    await installInterfaceApp(api, manifest('1.0.0', ['Stamp']), bundle('1.0.0'));
    await follows('installed', ['Stamp']);
    await upgrade('1.1.0', ['Stamp', 'Fold']);
    await follows('updated', ['Stamp', 'Fold']);
    await enable(false);
    await follows('switched off', []);
    await enable(true);
    await follows('switched on', ['Stamp', 'Fold']);
    await removeAppByName(api, app);
    await follows('removed', []);
    expect(await page.evaluate(() => (window as unknown as { __loadedOnce?: boolean }).__loadedOnce), 'the page was not reloaded').toBe(true);
  });

  test('a file open in the app stays as it is, whatever happens to the app', async ({ page }) => {
    await installInterfaceApp(api, manifest('1.0.0', ['Stamp']), bundle('1.0.0'));
    const frame = await openAppInterface(page, store, `doc.${ext}`);
    await frame.locator('textarea').fill('not saved yet');

    const asked = () => page.waitForResponse((r) => r.url().includes('/api/files/plugins/actions'), { timeout: 15_000 });
    let list = asked();
    await upgrade('2.0.0', ['Stamp']);
    await list;
    await expect(page.getByTestId('appframe-reload'), 'the new version is offered').toBeVisible();
    list = asked();
    await enable(false);
    await list;
    await page.waitForTimeout(500);
    expect(frame.isDetached(), 'the very same frame').toBe(false);
    await expect(frame.locator('h1')).toHaveText('v1.0.0');
    await expect(frame.locator('textarea')).toHaveValue('not saved yet');
  });

  test('"filex was updated" comes once the server carries another build, and Reload is one load', async ({ page }) => {
    let build = '';
    await page.route('**/api/**', async (route) => {
      if (!build) return route.fallback();
      const res = await route.fetch().catch(() => null);
      if (!res) return route.abort();
      return route.fulfill({ response: res, headers: { ...res.headers(), 'x-filex-web-build': build } });
    });
    await openSignedIn(page, `/admin/explore?storage=${encodeURIComponent(store)}`);
    await page.locator(`[data-fe-path="${store}://doc.${ext}"]`).first().waitFor();
    const mine = await page.locator('meta[name="filex-build"]').getAttribute('content');
    expect(mine).toMatch(/^[0-9a-f]{16}$/);
    const notice = page.getByTestId('pwa-update-banner');
    await expect(notice).toHaveCount(0);

    build = 'ffffffffffffffff';
    // Coming back to the tab asks the bell, and any answer names the build.
    await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
    await expect(notice).toContainText('was updated', { timeout: 20_000 });

    let loads = 0;
    page.on('domcontentloaded', () => loads++);
    await page.waitForTimeout(1_500);
    expect(loads, 'it does not reload by itself').toBe(0);
    build = '';
    await page.getByTestId('pwa-update-reload').click();
    await page.locator(`[data-fe-path="${store}://doc.${ext}"]`).first().waitFor();
    expect(loads).toBe(1);
    await expect(notice).toHaveCount(0);
  });
});
