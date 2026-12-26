/**
 * A row swiped sideways on a phone uncovers Share, Move and Delete (task
 * #225), with real touches (CDP), in the web component an embed mounts.
 */
import { test, expect, type CDPSession, type Locator, type Page } from '@playwright/test';
import { loginAs, apiLogin } from '../helpers/auth';
import { dropStorageByName, seedLocalStorage } from '../helpers/seed';
import { setAccountViewMode } from '../helpers/prefs';
import { settled } from '../helpers/stable';

test.skip(({ browserName }) => browserName !== 'chromium', 'touches are sent through CDP');
test.use({ viewport: { width: 390, height: 700 }, hasTouch: true, isMobile: true });

const STORE = `e2e-swipe-${Date.now()}`;
const FILES = Array.from({ length: 20 }, (_, i) => `file-${String(i + 1).padStart(2, '0')}.txt`);

test.beforeAll(async ({ request }) => {
  await seedLocalStorage(request, STORE, `/tmp/filex-${STORE}`);
  await apiLogin(request);
  for (const name of FILES) {
    const up = await request.post('/api/files/manager?action=upload', {
      multipart: { path: `${STORE}://`, 'file[]': { name, mimeType: 'text/plain', buffer: Buffer.from(name) } },
    });
    expect(up.ok(), name).toBeTruthy();
  }
});
test.afterAll(async ({ request }) => {
  await dropStorageByName(request, STORE);
});

async function mount(page: Page, config: Record<string, unknown> = {}) {
  if (page.url() === 'about:blank') await loginAs(page);
  await setAccountViewMode(page.request, 'list');
  await page.route('**/e2e-host-225', (route) =>
    route.fulfill({
      contentType: 'text/html',
      body: `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<style>html,body,#slot{margin:0;height:100%}</style></head>
<body><div id="slot"></div><script type="module" src="/embed.js"></script></body></html>`,
    }),
  );
  await page.goto('/e2e-host-225');
  await page.evaluate((config) => {
    localStorage.setItem('filex.tourDone', '1');
    // What this browser asked for outranks an embed's `config.locale`.
    window.dispatchEvent(new CustomEvent('filex:embed-locale', { detail: String(config.locale) }));
    const el = document.createElement('filex-explorer') as HTMLElement & { config?: unknown };
    el.style.cssText = 'display:block;height:100%';
    el.config = { apiBase: location.origin, auth: { kind: 'none' }, pathPersist: 'none', fill: true, ...config };
    document.querySelector('#slot')!.append(el);
  }, { theme: 'light', locale: 'en', defaultAdapter: STORE, initialPath: `${STORE}://`, ...config });
  await expect(row(page, FILES[0])).toBeVisible({ timeout: 15_000 });
  await expect(page.locator('.fe-list.is-stacked')).toBeVisible();
}

const row = (page: Page, name: string) => page.locator(`[data-fe-path="${STORE}://${name}"]`);
const strip = (page: Page) => page.locator('.fe-list__swipe');

/** One input session for a page: closed after every finger, the browser could
 *  still be busy with the end of that gesture when the next one began. */
const sessions = new WeakMap<Page, Promise<CDPSession>>();
function touchSession(page: Page): Promise<CDPSession> {
  let s = sessions.get(page);
  if (!s) sessions.set(page, (s = page.context().newCDPSession(page)));
  return s;
}

/** One finger along `path`, in steps, through the browser's own input. */
async function finger(page: Page, path: Array<[number, number]>, holdMs = 0) {
  const cdp = await touchSession(page);
  const at = ([x, y]: [number, number]) => [{ x, y }];
  await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: at(path[0]) });
  if (holdMs) await page.waitForTimeout(holdMs);
  for (let i = 1; i < path.length; i++) {
    const [a, b] = [path[i - 1], path[i]];
    for (let s = 1; s <= 8; s++) {
      await cdp.send('Input.dispatchTouchEvent', {
        type: 'touchMove',
        touchPoints: at([a[0] + ((b[0] - a[0]) * s) / 8, a[1] + ((b[1] - a[1]) * s) / 8]),
      });
      await page.waitForTimeout(16);
    }
  }
  await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
}

async function middle(l: Locator): Promise<number> {
  const b = (await l.boundingBox())!;
  return b.y + b.height / 2;
}
async function swipe(page: Page, name: string, from = 330, to = 60) {
  const y = await middle(row(page, name));
  await finger(page, [[from, y], [to, y + 3]]);
}

test('a swipe uncovers the actions and runs none; Delete asks first', async ({ page }) => {
  await mount(page);
  const writes: string[] = [];
  page.on('request', (r) => {
    if (r.method() !== 'GET' && /action=delete|\/ops/.test(r.url())) writes.push(r.url());
  });
  await swipe(page, FILES[1]);
  await expect(strip(page).locator('button')).toHaveText(['Share', 'Move', 'Delete']);
  // All of it on screen, beside its row, and the page no wider for it.
  await expect.poll(async () => {
    const b = (await strip(page).boundingBox())!;
    return Math.round(b.x + b.width);
  }).toBeLessThanOrEqual(390);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await expect(page.getByRole('dialog')).toHaveCount(0);
  expect(writes).toEqual([]);
  // It waits for the tap: the listing is read again meanwhile, and that does
  // not close it.
  await page.waitForTimeout(1500);
  await expect(strip(page)).toBeVisible();

  await strip(page).locator('[data-swipe="delete"]').tap();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  expect(writes, 'nothing is deleted before the answer').toEqual([]);
  await dialog.locator('.fe-btn--danger').click();
  await expect(row(page, FILES[1])).toHaveCount(0, { timeout: 15_000 });
  await expect(row(page, FILES[0])).toBeVisible();
});

test('a tap elsewhere puts the row back and opens nothing; Move asks where', async ({ page }) => {
  await mount(page);
  await swipe(page, FILES[3]);
  await expect(strip(page)).toBeVisible();
  await row(page, FILES[5]).tap({ position: { x: 150, y: 15 } });
  await expect(strip(page)).toHaveCount(0);
  await page.waitForTimeout(400);
  await expect(page.locator('.fe-preview')).toHaveCount(0);

  await swipe(page, FILES[3]);
  await strip(page).locator('[data-swipe="move-to"]').tap();
  await expect(page.getByRole('dialog')).toBeVisible();
});

/** How far the listing is scrolled. */
const scrolled = (page: Page) => page.evaluate(() => {
  const all = [...document.querySelectorAll('.fe, .fe *')];
  return Math.max(...all.map((e) => e.scrollTop));
});

test('an up-and-down drag scrolls, and one from the edge is left to the system', async ({ page }) => {
  await mount(page);
  // The listing is at rest and longer than its box: there is a way to scroll.
  await settled(row(page, FILES[5]));
  await expect(row(page, FILES[19])).not.toBeInViewport({ ratio: 1 });
  // From the edge first, on a listing at rest: a finger that lands on one still
  // scrolling only stops it. The same row then opens for a finger further in.
  await swipe(page, FILES[2], 370, 60);
  await page.waitForTimeout(400);
  await expect(strip(page)).toHaveCount(0);
  await swipe(page, FILES[2]);
  await expect(strip(page)).toHaveCount(1);
  await finger(page, [[200, await middle(row(page, FILES[4]))]]);
  await expect(strip(page)).toHaveCount(0);
  // What became of each finger, for the message when none of them scrolled.
  await page.evaluate(() => {
    const seen: string[] = [];
    Object.assign(window, { touchesSeen: seen });
    for (const type of ['touchstart', 'touchend', 'touchcancel', 'contextmenu', 'dragstart', 'scroll']) {
      window.addEventListener(type, (e) => {
        const at = e.target instanceof Element ? e.target.className : 'document';
        if (type !== 'scroll' || seen.at(-1) !== `scroll ${at}`) seen.push(`${type} ${at}`);
      }, { capture: true, passive: true });
    }
  });
  const seen = () => page.evaluate(() => (window as unknown as { touchesSeen: string[] }).touchesSeen.slice(-12).join(' | '));
  // A listing read again just as the finger lands may take the first drag.
  await expect(async () => {
    const y = await middle(row(page, FILES[5]));
    await finger(page, [[200, y], [190, y - 200]]);
    expect(await strip(page).count()).toBe(0);
    await page.waitForTimeout(200);
    expect(await scrolled(page), await seen()).toBeGreaterThan(50);
  }).toPass({ timeout: 10_000 });
});

test('beside the operations badge the listing is still under the finger', async ({ page }) => {
  await mount(page);
  // A job that has just ended keeps the badge up for minutes after a load.
  await swipe(page, FILES[2]);
  await strip(page).locator('[data-swipe="delete"]').tap();
  await page.getByRole('dialog').locator('.fe-btn--danger').click();
  await expect(row(page, FILES[2])).toHaveCount(0, { timeout: 15_000 });
  await mount(page);
  const badge = page.locator('.fe-opc__badge');
  await settled(badge);
  await settled(row(page, FILES[5]));
  const y = await middle(badge);
  const under = (x: number) => page.evaluate(([x, y]) => {
    const el = document.elementFromPoint(x, y);
    return el?.closest('[data-fe-path]') ? 'a row' : String(el?.className);
  }, [x, y]);
  for (const x of [30, 200, 290]) expect(await under(x), `at ${x}`).toBe('a row');

  await finger(page, [[200, y], [190, y - 200]]);
  await expect.poll(() => scrolled(page)).toBeGreaterThan(50);

  // The badge itself still answers. A tap on a listing that is still gliding
  // only stops it, so it comes to rest first.
  await settled(row(page, FILES[8]));
  await badge.tap();
  await expect(page.locator('.fe-opc__panel')).toBeVisible();
});

test('the finger that opened the menu uncovers no strip', async ({ page }) => {
  await mount(page);
  const y = await middle(row(page, FILES[3]));
  await finger(page, [[300, y], [80, y]], 700);
  await expect(page.getByRole('menuitem', { name: 'Delete', exact: true })).toBeVisible();
  await expect(strip(page)).toHaveCount(0);
});

test('with rows ticked, the strip acts on its own row and the ticks stay', async ({ page }) => {
  await mount(page);
  for (const i of [10, 11]) await row(page, FILES[i]).locator('.fe-list__col--check').tap();
  await expect(row(page, FILES[10])).toHaveAttribute('aria-selected', 'true');
  await swipe(page, FILES[7]);
  await strip(page).locator('[data-swipe="delete"]').tap();
  await page.getByRole('dialog').locator('.fe-btn--danger').click();
  await expect(row(page, FILES[7])).toHaveCount(0, { timeout: 15_000 });
  for (const i of [10, 11]) await expect(row(page, FILES[i])).toHaveAttribute('aria-selected', 'true');
});

test('the same actions are in the row’s menu', async ({ page }) => {
  await mount(page);
  await row(page, FILES[6]).locator('.fe-list__menu').tap();
  for (const verb of ['Share', 'Move to…', 'Delete']) {
    await expect(page.getByRole('menuitem', { name: verb, exact: true })).toBeVisible();
  }
});

test('the list says once that rows can be swiped', async ({ page }) => {
  await mount(page);
  await expect(page.getByTestId('swipe-hint')).toBeVisible();
  await swipe(page, FILES[3]);
  await expect(page.getByTestId('swipe-hint')).toHaveCount(0);
  await mount(page);
  await expect(page.getByTestId('swipe-hint')).toHaveCount(0);
});

for (const [theme, locale] of [['light', 'en'], ['dark', 'tr']] as const) {
  test(`how it looks, ${theme} ${locale}`, async ({ page }, testInfo) => {
    await mount(page, { theme, locale });
    await page.screenshot({ path: testInfo.outputPath(`hint-${theme}.png`) });
    await swipe(page, FILES[3]);
    await page.waitForTimeout(300);
    await page.screenshot({ path: testInfo.outputPath(`swipe-${theme}.png`) });
  });
}

test('nothing slides for somebody who asked for less motion', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await mount(page);
  await swipe(page, FILES[3]);
  await expect(strip(page)).toBeVisible();
  const duration = await row(page, FILES[3]).evaluate((el) => getComputedStyle(el).transitionProperty);
  expect(['none', 'all']).toContain(duration);
  expect(await row(page, FILES[3]).evaluate((el) => parseFloat(getComputedStyle(el).transitionDuration))).toBeLessThan(0.01);
});
