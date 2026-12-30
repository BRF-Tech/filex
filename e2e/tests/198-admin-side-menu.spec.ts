/**
 * 198 - the admin panel's side menu (GitHub #215, 0.76.1; a bar of four wide
 * panels before it, GitHub #82).
 *
 * "Open files" and the search, the dashboard, then eight groups down the side
 * of the page, one open at a time; below 1024px the same menu in a drawer.
 *
 * What web/tests cannot measure, because happy-dom lays nothing out: that the
 * menu is beside the page and never over it, that it scrolls by itself and
 * keeps its place while pages change, that focus really moves, and that the
 * drawer opens over a phone page and closes when a page is chosen.
 */
import { test, expect, type Page } from '@playwright/test';
import { loginAs } from '../helpers/auth';

/** Every page an administrator of a single-tenant install is offered, by group and address. */
const EVERY_PAGE: Record<string, string[]> = {
  files: ['/admin/shares', '/admin/trash', '/admin/files', '/admin/rewind', '/admin/tagged', '/admin/duplicates', '/admin/rules'],
  storage: ['/admin/storages', '/admin/storage-space', '/admin/sync', '/admin/replica', '/admin/search', '/admin/usage'],
  people: ['/admin/users', '/admin/groups', '/admin/roles', '/admin/grants'],
  security: ['/admin/auth-providers', '/admin/login-security', '/admin/bot-protection', '/admin/encryption', '/admin/protection'],
  connections: [
    '/admin/plugins', '/admin/external', '/admin/ai-assistant', '/admin/ai-search', '/admin/api-mcp', '/admin/webhooks', '/admin/connections',
  ],
  look: ['/admin/branding', '/admin/appearance', '/admin/templates', '/admin/notifications'],
  system: ['/admin/settings', '/admin/archives', '/admin/tenancy', '/admin/updates', '/admin/about'],
  activity: ['/admin/audit', '/admin/file-activity', '/admin/queue', '/admin/doctor', '/admin/tools'],
};

async function openAt(page: Page, address: string) {
  await loginAs(page);
  await page.goto(address);
  await expect(page.getByTestId('account-menu')).toBeVisible({ timeout: 20_000 });
  await expect(page.getByTestId('side-menu')).toHaveCount(1);
}

test.describe('Admin side menu - a wide screen', () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  test('a page is two clicks away, one group is open at a time, and the menu is beside the page', async ({ page }) => {
    await openAt(page, '/admin/dashboard');
    await expect(page.getByTestId('side-menu')).toHaveAttribute('aria-label', /admin menu|yönetim menüsü/i);
    await expect(page.getByTestId('nav-dashboard')).toHaveAttribute('aria-current', 'page');
    const files = page.getByTestId('nav-explore');
    await expect(files).toHaveAttribute('href', '/admin/explore');
    expect(await files.evaluate((el) => getComputedStyle(el).backgroundColor), 'it looks like a button').not.toBe('rgba(0, 0, 0, 0)');
    await expect(page.getByTestId('side-menu').locator('[aria-expanded="true"]')).toHaveCount(0);

    const people = page.getByTestId('nav-top-people');
    await expect(page.getByTestId('nav-users')).toBeHidden();
    await people.click();
    await expect(people).toHaveAttribute('aria-expanded', 'true');
    await page.getByTestId('nav-top-storage').click();
    await expect(people).toHaveAttribute('aria-expanded', 'false');
    await expect(page.getByTestId('nav-users')).toBeHidden();
    await people.click();

    await page.getByTestId('nav-users').click();
    await expect(page).toHaveURL(/\/admin\/users$/);
    await expect(page.getByTestId('nav-users')).toHaveAttribute('aria-current', 'page');
    await expect(people).toHaveAttribute('aria-expanded', 'true');
    // The trail names the group, as words.
    await expect(page.getByTestId('crumb-section')).toHaveText(/^(people|kişiler)$/i);

    const side = (await page.getByTestId('admin-side').boundingBox())!;
    const main = (await page.locator('main').boundingBox())!;
    expect(side.x + side.width, 'the menu is not over the page').toBeLessThanOrEqual(main.x + 0.5);
    expect(side.y + side.height, 'the menu ends with the window').toBeLessThanOrEqual(800.5);
  });

  test('every page is in its group, at its old address', async ({ page }) => {
    await openAt(page, '/admin/dashboard');
    const nav = page.getByTestId('side-menu');
    const order = await nav.locator('[data-testid^="nav-top-"]').evaluateAll((els) => els.map((e) => e.getAttribute('data-testid')));
    expect(order).toEqual(Object.keys(EVERY_PAGE).map((g) => `nav-top-${g}`));
    for (const [group, pages] of Object.entries(EVERY_PAGE)) {
      await page.getByTestId(`nav-top-${group}`).click();
      const panel = page.getByTestId(`nav-panel-${group}`);
      await expect(panel).toBeVisible();
      const hrefs = await panel.locator('a').evaluateAll((as) => as.map((a) => new URL((a as HTMLAnchorElement).href).pathname));
      // An installed app's screen is a row too - whether one is installed
      // depends on what ran before; the fixed pages do not.
      expect(hrefs.filter((h) => !h.startsWith('/admin/apps/')), group).toEqual(pages);
    }
  });

  test('a page opened by its address has its group open and itself marked', async ({ page }) => {
    await openAt(page, '/admin/login-security');
    await expect(page.getByTestId('nav-top-security')).toHaveAttribute('aria-expanded', 'true');
    await expect(page.getByTestId('nav-login-security')).toHaveAttribute('aria-current', 'page');
    await expect(page.getByTestId('nav-login-security')).toBeInViewport();
    // Pressing the open group closes it, and the group still says the page is in it.
    await page.getByTestId('nav-top-security').click();
    await expect(page.getByTestId('nav-login-security')).toBeHidden();
    await expect(page.getByTestId('nav-top-security')).toHaveClass(/is-within/);
  });

  test('the menu scrolls by itself and keeps its place when a page is chosen', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 480 });
    await openAt(page, '/admin/audit');
    const place = () => page.getByTestId('side-menu').evaluate((n) => (n.parentElement as HTMLElement).scrollTop);
    await expect(page.getByTestId('nav-audit')).toBeInViewport();
    await page.getByTestId('nav-tools').scrollIntoViewIfNeeded();
    const before = await place();
    expect(before, 'the menu is longer than this window').toBeGreaterThan(0);
    expect(await page.evaluate(() => window.scrollY)).toBe(0);
    await page.getByTestId('nav-tools').click();
    await expect(page).toHaveURL(/\/admin\/tools$/);
    await expect(page.locator('main h1')).toBeVisible();
    expect(Math.abs((await place()) - before)).toBeLessThanOrEqual(1);
    // The same menu, not a second one drawn over the first.
    await expect(page.getByTestId('nav-tools')).toBeFocused();
  });

  test('the keyboard: → opens a group, ↓ walks, ← goes back to the group and closes it', async ({ page }) => {
    await openAt(page, '/admin/dashboard');
    const files = page.getByTestId('nav-top-files');
    await files.focus();
    await page.keyboard.press('ArrowRight');
    await expect(files).toHaveAttribute('aria-expanded', 'true');
    await page.keyboard.press('ArrowDown');
    await expect(page.getByTestId('nav-shares')).toBeFocused();
    await page.keyboard.press('ArrowDown');
    await expect(page.getByTestId('nav-trash')).toBeFocused();
    await page.keyboard.press('ArrowLeft');
    await expect(files).toBeFocused();
    await page.keyboard.press('ArrowLeft');
    await expect(files).toHaveAttribute('aria-expanded', 'false');
    await page.keyboard.press('ArrowDown');
    await expect(page.getByTestId('nav-top-storage')).toBeFocused();
    await page.keyboard.press('End');
    await expect(page.getByTestId('nav-top-activity')).toBeFocused();
    await page.keyboard.press('Home');
    await expect(page.getByTestId('nav-dashboard')).toBeFocused();
  });

  test('a page is found by the name it had before', async ({ page }) => {
    await openAt(page, '/admin/dashboard');
    await page.getByTestId('panel-search-open').click();
    await page.getByTestId('panel-search-input').fill('identity providers');
    const row = page.locator('[data-testid="panel-search"] [data-id="page:auth-providers"]');
    await expect(row).toBeVisible();
    await row.click();
    await expect(page).toHaveURL(/\/admin\/auth-providers$/);
  });
});

test.describe('Admin side menu - the narrowest wide screen', () => {
  test.use({ viewport: { width: 1024, height: 768 } });

  test('at 1024px the menu, the page and the top bar fit, and nothing scrolls sideways', async ({ page }) => {
    await openAt(page, '/admin/users');
    // ⚠ "1024px" is the media query's width (AdminLayout's `(min-width:
    // 1024px)`), not the window's. WebKit on Linux draws a classic scrollbar
    // (10px in the e2e image) and leaves it out of the width the query sees:
    // a 1024px window there is 1014px to the query and gets the phone's
    // drawer, measured 3/3. So the window is widened by the scrollbar the
    // engine draws: the test stays at the narrowest width that gets the menu.
    const scrollbar = await page.evaluate(() => window.innerWidth - document.documentElement.clientWidth);
    if (scrollbar > 0 && !(await page.evaluate(() => window.matchMedia('(min-width: 1024px)').matches))) {
      await page.setViewportSize({ width: 1024 + scrollbar, height: 768 });
    }
    await expect(page.getByTestId('nav-drawer-toggle')).toHaveCount(0);
    await expect(page.getByTestId('admin-side')).toBeVisible();
    const over = await page.evaluate(() => ({
      page: document.documentElement.scrollWidth - document.documentElement.clientWidth,
      bar: ((h) => h.scrollWidth - h.clientWidth)(document.querySelector('header')!),
    }));
    expect(over.page, 'the page scrolls sideways').toBeLessThanOrEqual(0);
    expect(over.bar, 'the top bar overflows').toBeLessThanOrEqual(0);
  });
});

test.describe('Admin side menu - a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test('the menu button opens the same menu in a drawer; choosing a page closes it', async ({ page }) => {
    await openAt(page, '/admin/groups');
    const toggle = page.getByTestId('nav-drawer-toggle');
    await expect(toggle).toHaveAttribute('aria-label', /^(menu|menü)$/i);
    await expect(toggle).toHaveAttribute('aria-expanded', 'false');

    await toggle.click();
    await expect(toggle).toHaveAttribute('aria-expanded', 'true');
    const drawer = page.getByTestId('nav-drawer');
    await expect(drawer).toBeVisible();
    // The group of the page being looked at is open: its neighbour is one tap away.
    await expect(drawer.getByTestId('nav-groups')).toHaveAttribute('aria-current', 'page');
    const row = (await drawer.getByTestId('nav-users').boundingBox())!;
    expect(row.height, 'a row a finger can press').toBeGreaterThanOrEqual(44);
    // One search on a phone: the top bar's.
    await expect(page.getByTestId('panel-search-open')).toHaveCount(1);

    await drawer.getByTestId('nav-users').click();
    await expect(page).toHaveURL(/\/admin\/users$/);
    await expect(toggle).toHaveAttribute('aria-expanded', 'false');
    // Closed is out of the way: off screen, and out of the tab order.
    await expect(drawer).toHaveAttribute('inert', /.*/);
  });
});
