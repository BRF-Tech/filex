/**
 * 425 — a folder of a thousand files opens, scrolls and selects (GitHub #180,
 * PR #184).
 *
 * The report: a folder of ~12,000 files froze the tab. The listing answers the
 * whole folder at once, and the list, the grid and the gallery mounted a row or
 * a card for every file. Past 300 units they now draw only the units near the
 * viewport (useVirtualWindow), with two spacers holding the scroll height.
 *
 * What is held here, against a real server and a real layout:
 *
 *   1. each view draws far fewer elements than the folder has files;
 *   2. wherever the folder is scrolled to (a quarter, half, three quarters,
 *      the end) the viewport is not empty. The grid and the gallery first
 *      shipped with offsets that left out the grid's row-gap: every row slid
 *      one gap, and a few dozen rows down the viewport went blank;
 *   3. the last file is reachable at the bottom (the bottom spacer is right);
 *   4. a Shift-click range and Select all reach rows that are not drawn — the
 *      selection is the listing's, not the DOM's.
 */
import { test, expect, type APIRequestContext, type Page } from '@playwright/test';
import fs from 'node:fs';
import path from 'node:path';
import { apiLogin, loginAs } from '../helpers/auth';
import { dropStorageByName, seedLocalStorage, storageRoot } from '../helpers/seed';
import { setAccountViewMode, VIEW_MODE_LS_KEY, type ViewMode } from '../helpers/prefs';

const STORAGE = `e2e-bigdir-${Date.now()}`;
const MOUNT = `/tmp/filex-${STORAGE}`;
/** Well past the 300-unit threshold, and enough grid rows for the old drift
 *  (one row-gap per row) to empty the viewport several times over. */
const FILES = 1200;
const nameOf = (i: number) => `f-${String(i).padStart(4, '0')}.txt`;

/** Starts a full scan and waits until a run newer than the ones before it is over (as 180 does). */
async function syncNow(request: APIRequestContext, id: number) {
  const runs = async () => {
    const res = await request.get(`/api/admin/storages/${id}/sync-runs?limit=50`);
    expect(res.ok()).toBeTruthy();
    return ((await res.json()) as { entries?: Array<{ id: number; status: string }> }).entries ?? [];
  };
  const before = new Set((await runs()).map((r) => r.id));
  const started = await request.post(`/api/admin/storages/${id}/sync`);
  expect(started.status(), await started.text()).toBeLessThan(300);
  await expect
    .poll(async () => (await runs()).find((r) => !before.has(r.id) && r.status !== 'running')?.status ?? 'pending', {
      timeout: 60_000,
    })
    .toBe('ok');
}

/** The element a view's units are drawn in, by view. */
const UNIT: Record<ViewMode, string> = {
  list: '.fe-list__row[data-fe-path]',
  grid: '.fe-grid__card[data-fe-path]',
  gallery: '.fe-gal__card[data-fe-path]',
};

async function open(page: Page, view: ViewMode) {
  await page.setViewportSize({ width: 1400, height: 900 });
  await page.addInitScript(
    ({ key, view }) => {
      localStorage.setItem('filex.tourDone', '1');
      localStorage.setItem(key, view);
    },
    { key: VIEW_MODE_LS_KEY, view },
  );
  await loginAs(page);
  await setAccountViewMode(page.request, view);
  await page.goto(`/admin/explore?storage=${encodeURIComponent(STORAGE)}`);
  await expect(page.locator(UNIT[view]).first()).toBeVisible({ timeout: 30_000 });
}

/**
 * Scrolls the units' scroller to `frac` of its range and answers how many
 * units are drawn and how many of them meet the scroller's visible box, once
 * the window has had a few frames to follow.
 */
async function scrollTo(page: Page, unit: string, frac: number) {
  return page.evaluate(
    async ({ unit, frac }) => {
      const first = document.querySelector(unit) as HTMLElement | null;
      if (!first) return { drawn: 0, onScreen: 0, scroller: '' };
      let sc: HTMLElement | null = first.parentElement;
      while (sc) {
        const oy = getComputedStyle(sc).overflowY;
        if ((oy === 'auto' || oy === 'scroll') && sc.scrollHeight > sc.clientHeight) break;
        sc = sc.parentElement;
      }
      if (!sc) return { drawn: document.querySelectorAll(unit).length, onScreen: -1, scroller: 'none' };
      sc.scrollTop = Math.round((sc.scrollHeight - sc.clientHeight) * frac);
      const raf = () => new Promise<void>((r) => requestAnimationFrame(() => r()));
      for (let i = 0; i < 6; i++) await raf();
      const box = sc.getBoundingClientRect();
      const units = Array.from(document.querySelectorAll<HTMLElement>(unit));
      const onScreen = units.filter((u) => {
        const r = u.getBoundingClientRect();
        return r.bottom > box.top && r.top < box.bottom;
      }).length;
      return { drawn: units.length, onScreen, scroller: sc.className };
    },
    { unit, frac },
  );
}

test.describe('A folder of a thousand files', () => {
  test.describe.configure({ timeout: 180_000 });
  let storageId = 0;

  test.beforeAll(async ({ request }) => {
    test.setTimeout(180_000);
    await dropStorageByName(request, STORAGE);
    const root = storageRoot(MOUNT);
    fs.mkdirSync(root, { recursive: true });
    for (let i = 0; i < FILES; i++) fs.writeFileSync(path.join(root, nameOf(i)), `${nameOf(i)}\n`);
    const st = await seedLocalStorage(request, STORAGE, MOUNT, { sync_mode: 'ondemand' });
    storageId = st.id;
    await syncNow(request, storageId);
  });

  test.afterAll(async ({ request }) => {
    await dropStorageByName(request, STORAGE);
  });

  test.beforeEach(async ({ request }) => {
    await apiLogin(request);
  });

  for (const view of ['list', 'grid', 'gallery'] as const) {
    test(`the ${view} view draws a window, and the viewport is never empty`, async ({ page }) => {
      await open(page, view);
      const unit = UNIT[view];
      const drawn = await page.locator(unit).count();
      expect(drawn, 'drawn units at the top of the folder').toBeLessThan(FILES / 2);

      for (const frac of [0.25, 0.5, 0.75, 1]) {
        const at = await scrollTo(page, unit, frac);
        expect(at.scroller, 'the units have a scroller of their own').not.toBe('none');
        expect(at.drawn, `drawn at ${frac}`).toBeLessThan(FILES / 2);
        expect(at.onScreen, `units on screen at ${frac} of the folder`).toBeGreaterThan(0);
      }

      // The end of the folder is drawn, inside the viewport.
      await expect(page.locator(unit, { hasText: nameOf(FILES - 1) })).toBeInViewport();
    });
  }

  test('Shift-click and Select all reach rows that are not drawn', async ({ page }) => {
    // A click SELECTS here (the product default, openTrigger 'double'): the
    // suite pins single-click open (playwright config), and under that a
    // click on a card, with Shift or without, opens the file instead.
    await page.addInitScript(() => localStorage.setItem('filex.openTrigger', 'double'));
    await open(page, 'grid');
    const unit = UNIT.grid;
    await page.locator(unit, { hasText: nameOf(0) }).click();
    await scrollTo(page, unit, 1);
    await page.locator(unit, { hasText: nameOf(FILES - 1) }).click({ modifiers: ['Shift'] });
    await expect(page.getByTestId('selection-count')).toContainText(/1\D?200/);

    await page.keyboard.press('Escape');
    await page.locator(unit, { hasText: nameOf(FILES - 1) }).click();
    await page.keyboard.press('ControlOrMeta+a');
    await expect(page.getByTestId('selection-count')).toContainText(/1\D?200/);
  });
});
