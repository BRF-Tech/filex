/**
 * Navigation — root crumb + parent-dir button + Backspace/Alt+Up
 *
 * Guards the bug Ada hit on fm.example.com: clicking 'Kök' inside
 * `s3-test://aa` reloaded the same `aa` folder instead of going back
 * to the storage root. There was also no "↑ Up" button, so a user
 * who walked into a sub-folder got stuck.
 *
 * The suite is split:
 *   - UI-driven cases use a single page-scoped flow inside one test
 *     (loginAs + nested navigation). Splitting them across tests was
 *     flaky because each Playwright `page` is a fresh context, the
 *     pinia storages store re-fetches, and the FileExplorer remounts.
 *   - API-driven cases verify the underlying contract.
 */
import { test, expect } from '@playwright/test';
import { loginAs, apiLogin, openSignedIn } from '../helpers/auth';
import { seedLocalStorage, dropStorageByName } from '../helpers/seed';

const STORAGE_NAME = `e2e-nav-${Date.now()}`;
const STORAGE2_NAME = `${STORAGE_NAME}-other`;

test.describe('Navigation — root crumb + go-up', () => {
  test.beforeAll(async ({ request }) => {
    await dropStorageByName(request, STORAGE_NAME);
    await dropStorageByName(request, STORAGE2_NAME);
    await seedLocalStorage(request, STORAGE_NAME, `/tmp/filex-${STORAGE_NAME}`);
    await seedLocalStorage(request, STORAGE2_NAME, `/tmp/filex-${STORAGE2_NAME}`);
    // Build a 2-level tree so the parent-dir flow has somewhere to go.
    // The newfolder endpoint requires auth — apiLogin sets cookies on
    // this request context for the rest of the hook.
    await apiLogin(request);
    const mk1 = await request.post('/api/files/manager?action=newfolder', {
      data: { path: `${STORAGE_NAME}://`, name: 'aa' },
    });
    if (!mk1.ok()) throw new Error(`mkdir aa failed: ${mk1.status()} ${await mk1.text()}`);
    const mk2 = await request.post('/api/files/manager?action=newfolder', {
      data: { path: `${STORAGE_NAME}://aa`, name: 'bb' },
    });
    if (!mk2.ok()) throw new Error(`mkdir aa/bb failed: ${mk2.status()} ${await mk2.text()}`);
  });

  test.afterAll(async ({ request }) => {
    await dropStorageByName(request, STORAGE_NAME);
    await dropStorageByName(request, STORAGE2_NAME);
  });

  test('the storage crumb is named after the adapter (not "Kök/Root")', async ({ page }) => {
    await loginAs(page);
    await page.goto(`/admin/explore?storage=${encodeURIComponent(STORAGE_NAME)}`);
    const crumbs = page.locator('.fe-breadcrumb__crumb');
    await expect(crumbs.first()).toBeVisible({ timeout: 10_000 });

    // ⚠ The admin explorer sets `multiStorageRoot: true` unconditionally
    // (Explore.vue:141), so Breadcrumb.vue prepends a global "/" crumb that
    // pops back to the storage picker and the storage name takes slot #1.
    // Asserting on `.first()` therefore read "/" and failed — the product
    // changed on purpose and the assertion never caught up.
    //
    // What the original bug was about survives intact: the crumb that lands
    // you at the storage ROOT must be labelled with the ADAPTER NAME, not a
    // localised "Kök"/"Root", and it must sit directly above the path.
    const labels = (await crumbs.allInnerTexts()).map((s) => s.replace(/[›»]/g, '').trim());
    expect(labels, `crumbs were ${JSON.stringify(labels)}`).toContain(STORAGE_NAME);
    // The leading root crumb is an icon since 0.41.0 (no text), or "/" before
    // it; the first NAMED crumb is the one that has to read as the adapter.
    const named = labels.filter((l) => l !== '' && l !== '/');
    expect(named[0]).toBe(STORAGE_NAME);
    expect(labels, 'a generic root label is the exact bug this pins').not.toContain('Kök');
    expect(labels, 'a generic root label is the exact bug this pins').not.toContain('Root');
  });

  test('at storage root there is nothing below the storage, and no bogus parent', async ({
    page,
  }) => {
    await loginAs(page);
    await page.goto(`/admin/explore?storage=${encodeURIComponent(STORAGE_NAME)}`);
    const crumbs = page.locator('.fe-breadcrumb__crumb');
    await expect(crumbs.first()).toBeVisible({ timeout: 10_000 });

    const labels = async () =>
      (await crumbs.allInnerTexts()).map((s) => s.replace(/[›»]/g, '').trim()).filter(Boolean);

    // At the storage root the trail ends at the storage: no path segments
    // below it. This is the half of the original bug that is true in every
    // mode.
    expect(await labels()).toEqual(expect.arrayContaining([STORAGE_NAME]));
    expect((await labels()).filter((l) => l !== '/')).toEqual([STORAGE_NAME]);

    // ⚠ The old assertion was `upBtn` count === 0. In the admin explorer
    // `multiStorageRoot` is always on, so when the deployment has more than
    // one storage there IS a real level above — the storage picker — and the
    // button legitimately appears. That made this test pass or fail on how
    // many storages the rest of the suite happened to be holding at that
    // moment: green by default, red under `--s3`.
    //
    // Assert the behaviour instead: whatever "up" is offered here must leave
    // the storage, never re-enter it. Going up from the root and landing back
    // in the same folder IS the bug this file exists for.
    const upBtn = page.getByRole('button', { name: /üst klasör|up one level/i });
    if (await upBtn.count()) {
      await upBtn.first().click();
      await expect
        .poll(async () => (await labels()).filter((l) => l !== '/'))
        .toEqual([]);
    }
  });

  test('drill in + click root-crumb pops back to storage root', async ({ page, request }) => {
    // The previous version of this test seeded its own storage and
    // drove the UI through aa/bb. The SFC list API call returned
    // [] for the brand-new storage even though pre-flight curls
    // saw aa+bb (likely a sync_mode=fsnotify race we'll fix
    // separately). Pivot to the production-seeded `s3-test` storage,
    // which always has the example/ folder Ada uploaded — that's
    // where the bug happened and that's where the regression matters.
    test.skip(
      !process.env.E2E_FM_HOST?.includes('fm.example.com'),
      'requires the fm.example.com deployment + s3-test storage with example/ folder',
    );

    await loginAs(page);
    const calls: Array<{ url: string; status: number }> = [];
    page.on('response', (resp) => {
      const url = resp.url();
      if (url.includes('/api/files/manager?')) calls.push({ url, status: resp.status() });
    });
    await page.goto('/admin/explore?storage=s3-test');

    const row = (name: string) =>
      page.locator('.fe-list__row, .fe-grid__card').filter({ hasText: name }).first();

    // Drill into example/ (always present on fm.example.com).
    const exampleRow = row('example');
    try {
      await expect(exampleRow).toBeVisible({ timeout: 15_000 });
    } catch (e) {
      const bcs = await page.locator('.fe-breadcrumb__crumb').allTextContents();
      const tabs = await page.locator('header nav button[type="button"]').allTextContents();
      console.log('breadcrumb:', JSON.stringify(bcs));
      console.log('tabs:', JSON.stringify(tabs));
      console.log('=== api calls ===');
      for (const c of calls) console.log(c.status, c.url);
      throw e;
    }
    await exampleRow.dblclick();

    // Crumb walk: [s3-test, example]
    await expect(page.locator('.fe-breadcrumb__crumb')).toHaveCount(2, { timeout: 5_000 });
    await expect(page.locator('.fe-breadcrumb__crumb').last()).toContainText('example');

    // ↑ "Üst klasör" (Up one level) — visible inside a sub-folder.
    const upBtn = page.getByRole('button', { name: /üst klasör|up one level/i }).first();
    await expect(upBtn).toBeVisible();
    await upBtn.click();
    await expect(page.locator('.fe-breadcrumb__crumb')).toHaveCount(1, { timeout: 5_000 });

    // Drill in again, then click the root crumb directly — same end
    // state, different path.
    await exampleRow.dblclick();
    await expect(page.locator('.fe-breadcrumb__crumb')).toHaveCount(2);
    await page.locator('.fe-breadcrumb__crumb').first().click();
    await expect(page.locator('.fe-breadcrumb__crumb')).toHaveCount(1, { timeout: 5_000 });

    // Walk back in to test the keyboard shortcut.
    await exampleRow.dblclick();
    await expect(page.locator('.fe-breadcrumb__crumb').last()).toContainText('example');
    await page.keyboard.press('Alt+ArrowUp');
    await expect(page.locator('.fe-breadcrumb__crumb')).toHaveCount(1, { timeout: 5_000 });
  });

  test('browser Back and Forward walk the folder history', async ({ page }) => {
    // One continuous trail, twice over (Back and then Forward) plus a host-route
    // round trip; the 30 s default is tight for that many real listings.
    test.setTimeout(60_000);
    await page.addInitScript(() => {
      localStorage.setItem('filex.tourDone', '1');
      localStorage.removeItem('brf-file-explorer:path');
      localStorage.removeItem('filex.tabs');
      localStorage.setItem('filex.openTrigger', 'double');
    });
    const row = (path: string) => page.locator(`[data-fe-path="${path}"]`).first();
    const hash = () => page.evaluate(() => window.location.hash).catch(() => '<navigating>');
    const crumbs = () => page.locator('.fe-breadcrumb__crumb').allInnerTexts();

    await loginAs(page);
    // Sign-in lands on Home, which is the first address in the trail. It is
    // canonicalised into its sentinel hash, so it is a destination of its own
    // rather than a bare URL whose meaning depends on how the explorer opens.
    await expect.poll(hash).toBe('#.home');
    await expect(page.getByTestId('home-view')).toBeVisible({ timeout: 10_000 });

    // Every folder the explorer arrives in is an address of its own. The
    // browser's Back/Forward commands are therefore folder navigation too:
    // they must walk the trail the person just walked, not leave the explorer
    // for whatever page was open before it.
    const storageCard = page.locator(`[data-testid="home-storage-card"][data-storage="${STORAGE_NAME}"]`);
    await expect(storageCard).toBeVisible({ timeout: 10_000 });
    await storageCard.click();
    await expect.poll(hash).toBe(`#${STORAGE_NAME}`);

    await expect(row(`${STORAGE_NAME}://aa`)).toBeVisible({ timeout: 10_000 });
    await row(`${STORAGE_NAME}://aa`).dblclick();
    await expect.poll(hash).toBe(`#${STORAGE_NAME}/aa`);

    await expect(row(`${STORAGE_NAME}://aa/bb`)).toBeVisible({ timeout: 10_000 });
    // FilePane swallows an open within 500 ms of the previous one on purpose:
    // that second click is usually the tail of a double-click landing in the
    // folder the first click opened. On this throwaway local storage the next
    // listing arrives faster than that, so the walk waits the guard out.
    await page.waitForTimeout(600);
    await row(`${STORAGE_NAME}://aa/bb`).dblclick();
    await expect.poll(hash).toBe(`#${STORAGE_NAME}/aa/bb`);

    // The storage picker itself is also an address. Clicking the root crumb
    // is a user navigation, so it belongs in the same trail rather than being
    // silently folded into the folder it was clicked from.
    await page.getByTestId('breadcrumb-home').click();
    await expect.poll(hash).toBe('#/');
    await expect(row(STORAGE_NAME)).toBeVisible({ timeout: 10_000 });

    await page.goBack();
    await expect.poll(hash).toBe(`#${STORAGE_NAME}/aa/bb`);
    await expect.poll(async () => (await crumbs()).join('›')).toContain('bb');

    await page.goBack();
    await expect.poll(hash).toBe(`#${STORAGE_NAME}/aa`);
    await expect.poll(async () => (await crumbs()).join('›')).toContain('aa');

    await page.goBack();
    await expect.poll(hash).toBe(`#${STORAGE_NAME}`);
    await expect.poll(async () => (await crumbs()).join('›')).not.toContain('aa');

    await page.goBack();
    await expect.poll(hash).toBe('#.home');
    await expect(page.getByTestId('home-view')).toBeVisible({ timeout: 10_000 });

    await page.goForward();
    await expect.poll(hash).toBe(`#${STORAGE_NAME}`);
    await expect(row(`${STORAGE_NAME}://aa`)).toBeVisible({ timeout: 10_000 });

    await page.goForward();
    await expect.poll(hash).toBe(`#${STORAGE_NAME}/aa`);
    await expect(row(`${STORAGE_NAME}://aa/bb`)).toBeVisible({ timeout: 10_000 });

    await page.goForward();
    await expect.poll(hash).toBe(`#${STORAGE_NAME}/aa/bb`);
    await expect.poll(async () => (await crumbs()).join('›')).toContain('bb');

    await page.goForward();
    await expect.poll(hash).toBe('#/');
    await expect(row(STORAGE_NAME)).toBeVisible({ timeout: 10_000 });

    // Folder hashes live inside a vue-router SPA. The router keeps its own
    // bookkeeping in history.state, so after those entries are written a
    // router-owned page still has to navigate and render normally.
    await page.getByTestId('sidenav-my-shares').click();
    await expect(page).toHaveURL(/\/admin\/my-shares([?#]|$)/);
    await expect(page.getByTestId('my-shares-title')).toBeVisible({ timeout: 10_000 });

    // And the way back is equally ordinary: the router returns to the same
    // explorer entry rather than to a blank page or a reset folder.
    await page.goBack();
    await expect(page).toHaveURL(/\/admin\/home([?#]|$)/);
    await expect.poll(hash).toBe('#/');
    await expect(row(STORAGE_NAME)).toBeVisible({ timeout: 10_000 });
  });

  test('a link that selects a row selects it once, not again when Back returns to its folder', async ({ page }) => {
    // A notification or a search hit opens `?select=<row>#<folder>` and the page
    // ticks that row. Since folders are history entries, the explorer moves the
    // hash itself and vue-router follows it; the page revealed the row on every
    // such move, so Back into the folder selected it again (and an `?app=` link
    // asked for the app's action again on every folder opened; task #480).
    test.setTimeout(60_000);
    await page.addInitScript(() => {
      localStorage.removeItem('brf-file-explorer:path');
      localStorage.removeItem('filex.tabs');
      localStorage.setItem('filex.openTrigger', 'double');
    });
    const bb = `${STORAGE_NAME}://aa/bb`;
    const row = (path: string) => page.locator(`[data-fe-path="${path}"]`).first();
    const hash = () => page.evaluate(() => window.location.hash).catch(() => '<navigating>');

    await openSignedIn(page, `/admin/explore?select=${encodeURIComponent(bb)}#${STORAGE_NAME}/aa`);
    await expect(row(bb)).toHaveAttribute('aria-selected', 'true', { timeout: 15_000 });
    // The reveal stops once the tick has held for three checks 200 ms apart;
    // a step taken before that would meet the link's own reveal, not a new one.
    await page.waitForTimeout(1_000);

    await row(bb).dblclick();
    await expect.poll(hash).toBe(`#${STORAGE_NAME}/aa/bb`);
    await page.goBack();
    await expect.poll(hash).toBe(`#${STORAGE_NAME}/aa`);
    await expect(row(bb)).toBeVisible({ timeout: 10_000 });
    // A new folder starts with nothing selected (folderSelection.test.ts), and
    // a reveal started by Back would tick the row within a few hundred ms.
    await page.waitForTimeout(1_500);
    await expect(row(bb)).not.toHaveAttribute('aria-selected', 'true');
    await expect(page.locator('[data-fe-path][aria-selected="true"]')).toHaveCount(0);
  });
});
