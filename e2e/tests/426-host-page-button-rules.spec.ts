/**
 * The explorer keeps its own layout inside a host page that styles bare
 * elements (0.69).
 *
 * The desktop app mounts `<filex-explorer>` in `desktop/ui/app.html`, and that
 * page's stylesheet had element rules for its own settings surface: `button`
 * (inline-flex, centred, 32px tall, `white-space: nowrap`), `h2` (small,
 * uppercase, muted), `input[type="text"]` and `code`. The explorer renders in
 * the light DOM and teleports its dialogs to <body>, so every one of those
 * rules reached the explorer too. Whatever a core class rule did not set
 * itself came from the desktop page: the New document type tiles were squeezed
 * to 32px with the type name forced onto one line and cut off, and dialog
 * titles turned into small grey capitals. The web app has no such rules, so the
 * same dialog was fine there.
 *
 * Two fixes, two cases here:
 *
 *   1. the desktop page's own stylesheet, read from the file and injected into
 *      the page as it is, with the explorer under it: its element rules are
 *      limited to the desktop's own surfaces and do not reach the explorer;
 *   2. a host page with a bare `button` / `h2` rule of its own (an embedder's
 *      site): the core buttons whose layout depends on height, wrapping or
 *      alignment say so themselves, so a host rule cannot take it over.
 *
 * Measured in both: the New document type tiles are tall enough for icon,
 * extension and type name, the type name stays inside its tile, the name and
 * location fields are on screen, the dialog title is not restyled, and the
 * rows of the folder picker (New document's Change, and Move to…) start at
 * the row's start and keep their height. Screenshots at the desktop window's
 * default 1280x800 and its small 900x650, light and dark.
 */
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { test, expect, type Page, type TestInfo } from '@playwright/test';
import { loginAs } from '../helpers/auth';
import { dropStorageByName, seedLocalStorage, storageRoot } from '../helpers/seed';
import { setAccountViewMode, VIEW_MODE_LS_KEY } from '../helpers/prefs';

const HERE = path.dirname(fileURLToPath(import.meta.url));
const DESKTOP_PAGE = path.join(HERE, '../../desktop/ui/app.html');

const STORE = `e2e-hostcss-${Date.now()}`;
const MOUNT = `/tmp/filex-${STORE}`;

/** Every <style> block of the desktop page, verbatim. */
function desktopStylesheet(): string {
  const html = fs.readFileSync(DESKTOP_PAGE, 'utf8');
  const blocks = [...html.matchAll(/<style>([\s\S]*?)<\/style>/g)].map((m) => m[1]);
  expect(blocks.length, 'the desktop page has a stylesheet').toBeGreaterThan(0);
  const css = blocks.join('\n');
  expect(css, 'the desktop page styles its own buttons').toMatch(/button\s*\{/);
  return css;
}

/** What an embedding site might well have in its own stylesheet. */
const HOST_ELEMENT_RULES = `
  button {
    display: inline-flex; align-items: center; justify-content: center;
    height: 32px; padding: 0 12px; white-space: nowrap;
    border: 1px solid #888; border-radius: 6px; font-size: 12px; font-weight: 500;
  }
  h2 { margin: 26px 0 8px; font-size: 11px; font-weight: 700; letter-spacing: .04em; text-transform: uppercase; color: #888; }
`;

async function ensureNav(page: Page) {
  const storage = page.getByTestId(`sidenav-storage-${STORE}`);
  if (await storage.isVisible().catch(() => false)) return;
  await page.getByTestId('toolbar-nav').click();
  await expect(storage).toBeVisible();
}

async function openStorage(page: Page, css: string, signIn = true) {
  if (signIn) {
    await page.addInitScript((key) => {
      localStorage.setItem('filex.tourDone', '1');
      localStorage.setItem(key, 'list');
    }, VIEW_MODE_LS_KEY);
    await loginAs(page);
    // The rows this spec opens are the list's. The view mode lives on the
    // shared admin account, and a spec before this one may have left it on
    // the grid (425 does).
    await setAccountViewMode(page.request, 'list');
  }
  await page.goto(`/admin/explore?storage=${encodeURIComponent(STORE)}`);
  await expect(page.getByTestId('toolbar-nav')).toBeVisible();
  await page.addStyleTag({ content: css });
  await ensureNav(page);
  await page.getByTestId(`sidenav-storage-${STORE}`).click();
  await expect(row(page, 'notes.txt')).toBeVisible({ timeout: 15_000 });
}

function row(page: Page, name: string) {
  return page
    .locator('.fe-list__row[data-fe-path]')
    .filter({ has: page.locator('.fe-list__name', { hasText: new RegExp(`^${name.replace(/\./g, '\\.')}$`) }) })
    .first();
}

async function openNewDocument(page: Page) {
  await ensureNav(page);
  await page.getByTestId('sidenav-new').click();
  await page.locator('.fe-ctx__item', { hasText: 'New document' }).click();
  await expect(page.getByTestId('newdoc-modal')).toBeVisible();
}

async function shot(page: Page, testInfo: TestInfo, name: string) {
  const file = testInfo.outputPath(`${name}.png`);
  // Dialogs fade in and menus fade out: photograph them once they have
  // settled, not a half-transparent card. (`animations: 'disabled'` showed
  // the context menu with no picker at all.) Spinners loop forever and are
  // not waited for.
  await page
    .waitForFunction(
      () =>
        document
          .getAnimations()
          .every((a) => a.playState !== 'running' || a.effect?.getTiming().iterations === Infinity),
      undefined,
      { timeout: 3_000 },
    )
    .catch(() => undefined);
  await page.screenshot({ path: file });
  await testInfo.attach(name, { path: file, contentType: 'image/png' });
}

/** The New document dialog, measured. */
async function checkNewDocument(page: Page) {
  const m = await page.evaluate(() => {
    const modal = document.querySelector('[data-testid="newdoc-modal"]') as HTMLElement;
    const card = modal.closest('.fe-modal__card') as HTMLElement | null;
    const title = card?.querySelector('.fe-modal__title') as HTMLElement | null;
    const inside = (a: DOMRect, b: DOMRect) =>
      a.top >= b.top - 0.5 && a.bottom <= b.bottom + 0.5 && a.left >= b.left - 0.5 && a.right <= b.right + 0.5;
    const tiles = [...modal.querySelectorAll<HTMLElement>('.fe-newdoc__type')].map((t) => {
      const r = t.getBoundingClientRect();
      const kind = t.querySelector('.fe-newdoc__kind') as HTMLElement;
      const ext = t.querySelector('.fe-newdoc__ext') as HTMLElement;
      const icon = t.querySelector('.fe-newdoc__tile') as HTMLElement;
      return {
        id: t.dataset.testid ?? '',
        height: Math.round(r.height),
        overflows: t.scrollHeight > t.clientHeight + 1,
        kindInside: inside(kind.getBoundingClientRect(), r),
        extInside: inside(ext.getBoundingClientRect(), r),
        iconInside: inside(icon.getBoundingClientRect(), r),
      };
    });
    const box = (sel: string) => {
      const el = modal.querySelector(sel) as HTMLElement | null;
      if (!el) return null;
      const r = el.getBoundingClientRect();
      return { w: Math.round(r.width), h: Math.round(r.height), top: Math.round(r.top), bottom: Math.round(r.bottom) };
    };
    const ts = title ? getComputedStyle(title) : null;
    return {
      tiles,
      name: box('[data-testid="newdoc-name"]'),
      dest: box('[data-testid="newdoc-dest"]'),
      change: box('[data-testid="newdoc-change"]'),
      title: ts ? { transform: ts.textTransform, spacing: ts.letterSpacing, margin: ts.marginTop } : null,
      viewport: { w: innerWidth, h: innerHeight },
    };
  });
  expect.soft(m.tiles.length, 'the dialog offers types').toBeGreaterThan(0);
  for (const t of m.tiles) {
    expect.soft(t.height, `${t.id}: tall enough for icon, extension and type name`).toBeGreaterThanOrEqual(60);
    expect.soft(t.overflows, `${t.id}: nothing spills out of the tile`).toBe(false);
    expect.soft(t.iconInside, `${t.id}: the icon is inside the tile`).toBe(true);
    expect.soft(t.extInside, `${t.id}: the extension is inside the tile`).toBe(true);
    expect.soft(t.kindInside, `${t.id}: the type name is inside the tile, not cut off`).toBe(true);
  }
  expect.soft(m.name, 'the Name field is there').not.toBeNull();
  expect.soft(m.name!.h, 'the Name field has a height').toBeGreaterThanOrEqual(24);
  expect.soft(m.name!.w, 'the Name field has a width').toBeGreaterThanOrEqual(120);
  expect.soft(m.dest, 'the Location is there').not.toBeNull();
  expect.soft(m.dest!.w, 'the Location shows a path').toBeGreaterThan(10);
  expect.soft(m.change!.w, 'Change is on screen').toBeGreaterThan(10);
  expect.soft(m.title, 'the dialog has a title').not.toBeNull();
  expect.soft(m.title!.transform, 'the dialog title is not restyled by the page').toBe('none');
  expect.soft(m.title!.spacing, 'the dialog title keeps its letter spacing').toBe('normal');
}

/** The folder picker is up and has listed the folder. */
async function pickerShown(page: Page) {
  const picker = page.getByTestId('destpicker');
  await expect(picker).toBeVisible();
  await expect(picker.locator('.fe-destpick__row').first()).toBeVisible();
}

/** The folder picker's rows, measured: they start at the row's start. */
async function checkPickerRows(page: Page) {
  const picker = page.getByTestId('destpicker');
  await expect(picker).toBeVisible();
  await expect(picker.locator('.fe-destpick__row').first()).toBeVisible();
  const rows = await picker.evaluate((root) =>
    [...root.querySelectorAll<HTMLElement>('.fe-destpick__row')].map((r) => {
      const b = r.getBoundingClientRect();
      const icon = (r.querySelector('.fe-destpick__rowicon') as HTMLElement).getBoundingClientRect();
      const name = (r.querySelector('.fe-destpick__rowname') as HTMLElement).getBoundingClientRect();
      return {
        id: r.dataset.testid ?? '',
        height: Math.round(b.height),
        iconFromStart: Math.round(icon.left - b.left),
        nameWidth: Math.round(name.width),
        nameInside: name.top >= b.top - 0.5 && name.bottom <= b.bottom + 0.5,
      };
    }),
  );
  expect.soft(rows.length, 'the picker lists the folder').toBeGreaterThan(0);
  for (const r of rows) {
    expect.soft(r.height, `${r.id}: a row's height`).toBeGreaterThanOrEqual(24);
    expect.soft(r.height, `${r.id}: a row's height`).toBeLessThanOrEqual(48);
    expect.soft(r.iconFromStart, `${r.id}: the row starts at its start`).toBeLessThanOrEqual(16);
    expect.soft(r.nameWidth, `${r.id}: the name is on screen`).toBeGreaterThan(10);
    expect.soft(r.nameInside, `${r.id}: the name is inside the row`).toBe(true);
  }
}

test.describe('Explorer buttons under a host page’s element rules', () => {
  test.beforeAll(async ({ request }) => {
    await dropStorageByName(request, STORE);
    const root = storageRoot(MOUNT);
    fs.mkdirSync(path.join(root, 'Projects'), { recursive: true });
    fs.mkdirSync(path.join(root, 'Invoices 2026'), { recursive: true });
    fs.writeFileSync(path.join(root, 'notes.txt'), 'notes');
    await seedLocalStorage(request, STORE, MOUNT);
  });

  test.afterAll(async ({ request }) => {
    await dropStorageByName(request, STORE);
  });

  for (const vp of [
    { width: 1280, height: 800 },
    { width: 900, height: 650 },
  ]) {
    for (const scheme of ['light', 'dark'] as const) {
      test(`the desktop page's stylesheet does not reach the explorer, ${vp.width}x${vp.height} ${scheme}`, async ({
        page,
      }, testInfo) => {
        await page.setViewportSize(vp);
        await page.emulateMedia({ colorScheme: scheme });
        await openStorage(page, desktopStylesheet());

        await openNewDocument(page);
        await page.getByTestId('newdoc-type-txt').click();
        await shot(page, testInfo, `desktop-newdoc-${vp.width}-${scheme}`);
        await checkNewDocument(page);

        await page.getByTestId('newdoc-change').click();
        await pickerShown(page);
        await shot(page, testInfo, `desktop-newdoc-picker-${vp.width}-${scheme}`);
        await checkPickerRows(page);
      });
    }
  }

  test('Move to… under the desktop page’s stylesheet', async ({ page }, testInfo) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await openStorage(page, desktopStylesheet());
    await row(page, 'notes.txt').click({ button: 'right' });
    const menu = page.getByRole('menu').first();
    await expect(menu).toBeVisible();
    await menu.getByRole('menuitem', { name: /^Move to…$/ }).click();
    await pickerShown(page);
    await shot(page, testInfo, 'desktop-moveto-1280-light');
    await checkPickerRows(page);
  });

  test('a host page’s own button and h2 rules do not take over core buttons', async ({ page }, testInfo) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await openStorage(page, HOST_ELEMENT_RULES);

    await row(page, 'notes.txt').click({ button: 'right' });
    const menu = page.getByRole('menu').first();
    await expect(menu).toBeVisible();
    await menu.getByRole('menuitem', { name: /^Copy to…$/ }).click();
    await pickerShown(page);
    await shot(page, testInfo, 'host-copyto-1280-light');
    await checkPickerRows(page);

    await openStorage(page, HOST_ELEMENT_RULES, false);
    await openNewDocument(page);
    await page.getByTestId('newdoc-type-txt').click();
    await shot(page, testInfo, 'host-newdoc-1280-light');
    await checkNewDocument(page);

    await page.getByTestId('newdoc-change').click();
    await checkPickerRows(page);
  });
});
