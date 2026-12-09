/**
 * 422 - folders that open while a dragged item is held over them (GitHub
 * Discussion #104, task #230; composables/useSpringLoad).
 *
 * Before 0.67 a drag could only be dropped on a folder that was already on
 * screen: to put a file three folders down a person moved it one folder at a
 * time. Now a folder (a row, a card, a crumb) a drag rests on opens after a
 * moment, and the drop lands in the folder that opened. Measured here on the
 * server's listing, after a REAL drag where the engine can make one:
 *
 *   - a row of filex dragged with the mouse (Playwright's own drag, Chromium
 *     and Firefox): held over `Outer`, then over `Inner`, dropped - it is in
 *     `Outer/Inner`. The row it started from leaves the screen when `Outer`
 *     opens, which is the part Firefox had to be measured for;
 *   - the same in the grid, back up through a crumb and down into another
 *     folder;
 *   - files from the operating system: Chromium drags a real file from disk
 *     (DevTools Input.dispatchDragEvent), every engine a DataTransfer of the
 *     shape the browser hands over; held over a folder, dropped - uploaded
 *     into it;
 *   - with the setting off nothing opens, and a folder never opens under its
 *     own drag.
 */
import { test, expect, type APIRequestContext, type Page } from '@playwright/test';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { loginAs } from '../helpers/auth';
import { readWebPrefs, restoreWebPrefs, setAccountViewMode, WEB_PREFS_URL } from '../helpers/prefs';
import { dropStorageByName, newAuthedRequest, seedLocalStorage } from '../helpers/seed';

const STORE = `e2e-spring422-${Date.now()}`;
const MOUNT = `/tmp/filex-${STORE}`;

type Row = { basename: string; type: string };

let api: APIRequestContext;
let savedPrefs: Record<string, unknown> = {};
let savedView: 'list' | 'grid' | 'gallery' = 'list';

const wire = (rel: string) => `${STORE}://${rel}`;
const row = (page: Page, rel: string) => page.locator(`[data-testid="pane-main"] [data-fe-path="${wire(rel)}"]`).first();

async function list(dir: string): Promise<string[]> {
  const res = await api.get(`/api/files/manager?action=index&path=${encodeURIComponent(wire(dir))}`);
  if (!res.ok()) return [];
  return (((await res.json()).files ?? []) as Row[]).map((r) => r.basename).sort();
}

async function mkdir(at: string, name: string) {
  const res = await api.post('/api/files/manager?action=newfolder', { data: { path: wire(at), name } });
  expect(res.ok(), `newfolder ${at}/${name}: ${res.status()} ${await res.text()}`).toBeTruthy();
}

async function put(at: string, name: string, text = name) {
  const res = await api.post('/api/files/manager?action=upload', {
    multipart: { path: wire(at), 'file[]': { name, mimeType: 'text/plain', buffer: Buffer.from(text) } },
  });
  expect(res.ok(), `upload ${at}/${name}: ${res.status()}`).toBeTruthy();
}

async function setPrefs(patch: Record<string, string>) {
  const doc = await readWebPrefs(api);
  const res = await api.put(WEB_PREFS_URL, { data: { prefs: { ...doc, ...patch } } });
  expect(res.ok(), `prefs PUT ${res.status()}`).toBe(true);
}
const setSpring = (value: string) => setPrefs({ springLoad: value });

test.beforeAll(async ({ playwright, baseURL, request }) => {
  await seedLocalStorage(request, STORE, MOUNT);
  api = await newAuthedRequest(playwright, baseURL ?? '');
  savedPrefs = await readWebPrefs(api);
  const vp = await api.get('/api/files/manager/view-prefs');
  const v = vp.ok() ? (((await vp.json()) as { prefs?: { p?: { v?: string } } }).prefs?.p?.v ?? 'list') : 'list';
  savedView = v === 'grid' || v === 'gallery' ? v : 'list';
});

test.afterAll(async () => {
  await restoreWebPrefs(api, savedPrefs);
  await setAccountViewMode(api, savedView);
  await dropStorageByName(api, STORE).catch(() => undefined);
  await api?.dispose();
});

test.beforeEach(async () => {
  await setSpring('');
  await setAccountViewMode(api, 'list');
});

/** The storage's root in the explorer, its listing answered. */
async function openRoot(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem('filex.tourDone', '1');
    localStorage.setItem('filex.installPrompt.dismissed', '1');
  });
  await loginAs(page);
  await page.goto(`/admin/explore?storage=${encodeURIComponent(STORE)}`);
  const listed = page.waitForResponse(
    (r) => {
      const u = new URL(r.url());
      return u.searchParams.get('action') === 'index' && (u.searchParams.get('path') ?? '') === wire('');
    },
    { timeout: 30_000 },
  );
  await page.getByTestId(`sidenav-storage-${STORE}`).click();
  await listed;
  await expect(page.locator('[data-testid="pane-main"]')).toBeVisible();
  await page.waitForTimeout(300);
}

async function centre(page: Page, rel: string) {
  const loc = row(page, rel);
  await expect(loc).toBeVisible();
  const box = await loc.boundingBox();
  if (!box) throw new Error(`no box for ${rel}`);
  return { x: Math.round(box.x + Math.min(box.width / 2, 120)), y: Math.round(box.y + box.height / 2) };
}

/** Where the test's pointer is. */
let pointer = { x: 0, y: 0 };

async function moveTo(page: Page, at: { x: number; y: number }, steps: number) {
  await page.mouse.move(at.x, at.y, { steps });
  pointer = at;
}

/** Press on a row and move far enough for the browser to start its drag. */
async function pickUp(page: Page, rel: string) {
  const at = await centre(page, rel);
  await moveTo(page, at, 1);
  await page.mouse.down();
  await moveTo(page, { x: at.x + 8, y: at.y + 6 }, 4);
  await moveTo(page, { x: at.x + 16, y: at.y + 12 }, 4);
}

/**
 * A hand holding a drag is never quite still, and while it drags the browser
 * keeps telling the page what is under the pointer. A test's pointer only
 * reports when it moves: Playwright drives Chromium's drag through DevTools,
 * which sends nothing while the pointer rests. And Chromium (Blink's
 * UpdateDragAndDrop) answers a move whose element differs from the last one
 * with dragenter and dragleave alone; dragover comes only from a move that
 * stays on the same element. A move that ends on a crumb, or crosses the
 * last child boundary inside a card, leaves that element with no dragover,
 * so it never starts counting. `settle` is that resting hand: one more
 * report from the very same point, which can only be a dragover.
 */
async function settle(page: Page) {
  await moveTo(page, pointer, 1);
}

/** Carry the held drag to `at` and rest there. */
async function dragTo(page: Page, at: { x: number; y: number }) {
  await moveTo(page, at, 6);
  await settle(page);
}

/**
 * After a folder opens beneath the pointer, the element the drag was last
 * over is no longer on the page, and Chromium drops onto it; a hand moves a
 * little before it lets go, which tells the browser what is there now.
 */
async function nudge(page: Page) {
  await moveTo(page, { x: pointer.x + 3, y: pointer.y + 2 }, 2);
  await settle(page);
}

/** Move the held drag onto a row and keep it there until `then` shows. */
async function holdOver(page: Page, rel: string, then: () => Promise<void>) {
  await dragTo(page, await centre(page, rel));
  await then();
}

/**
 * Open a folder by double-clicking it and wait for its listing. ⚠ Not right
 * after another double-click on the same spot: Gecko counts the two as one
 * run of clicks (a third and a fourth), and a third click is no dblclick.
 */
async function enter(page: Page, rel: string) {
  const listed = page.waitForResponse(
    (r) => {
      const u = new URL(r.url());
      return u.searchParams.get('action') === 'index' && (u.searchParams.get('path') ?? '') === wire(rel);
    },
    { timeout: 15_000 },
  );
  await row(page, rel).dblclick();
  await listed;
  await page.waitForTimeout(700);
}

async function crumb(page: Page, label: string) {
  const c = page.locator('[data-testid="pane-main"] .fe-breadcrumb__crumb', { hasText: label }).first();
  await expect(c).toBeVisible();
  const box = await c.boundingBox();
  if (!box) throw new Error(`no box for crumb ${label}`);
  return { x: Math.round(box.x + box.width / 2), y: Math.round(box.y + box.height / 2) };
}

test.describe.configure({ mode: 'serial' });

test('a row dragged with the mouse opens the folders it rests on and lands in the last one (list)', async ({ page }) => {
  test.setTimeout(120_000);
  await mkdir('', 'Outer');
  await mkdir('Outer', 'Inner');
  await put('Outer/Inner', 'deep.txt');
  await put('', 'move-me.txt');
  await openRoot(page);

  await pickUp(page, 'move-me.txt');
  await holdOver(page, 'Outer', async () => {
    await expect(row(page, 'Outer/Inner'), 'Outer opened under the drag').toBeVisible({ timeout: 5_000 });
  });
  await holdOver(page, 'Outer/Inner', async () => {
    await expect(row(page, 'Outer/Inner/deep.txt'), 'Inner opened under the drag').toBeVisible({ timeout: 5_000 });
  });
  await nudge(page);
  await page.mouse.up();

  await expect
    .poll(async () => (await list('Outer/Inner')).join(','), { timeout: 20_000 })
    .toBe('deep.txt,move-me.txt');
  expect(await list('')).not.toContain('move-me.txt');
  await expect(page.getByTestId('pane-spring-said')).toHaveText(/Inner/);
});

test('in the grid, a crumb opens the folder above and a card the folder below', async ({ page }) => {
  test.setTimeout(120_000);
  await setAccountViewMode(api, 'grid');
  await mkdir('', 'Other');
  await put('Outer/Inner', 'climb.txt');
  await openRoot(page);
  await page.locator('[data-testid="pane-main"] .fe-grid__card').first().waitFor();
  await enter(page, 'Outer');
  await expect(row(page, 'Outer/Inner')).toBeVisible();
  await enter(page, 'Outer/Inner');
  await expect(row(page, 'Outer/Inner/climb.txt')).toBeVisible();

  await pickUp(page, 'Outer/Inner/climb.txt');
  await dragTo(page, await crumb(page, 'Outer'));
  await expect(row(page, 'Outer/Inner'), 'the crumb opened Outer').toBeVisible({ timeout: 5_000 });
  await expect(row(page, 'Outer/Inner/climb.txt')).toHaveCount(0);
  await dragTo(page, await crumb(page, STORE));
  await expect(row(page, 'Other'), 'the crumb opened the root').toBeVisible({ timeout: 5_000 });
  await holdOver(page, 'Other', async () => {
    await expect(row(page, 'Other'), 'Other opened under the drag').toHaveCount(0, { timeout: 5_000 });
  });
  await nudge(page);
  await page.mouse.up();

  await expect.poll(async () => (await list('Other')).join(','), { timeout: 20_000 }).toBe('climb.txt');
  expect(await list('Outer/Inner')).not.toContain('climb.txt');
});

test('files from the operating system held over a folder are uploaded into it', async ({ page }) => {
  test.setTimeout(120_000);
  await mkdir('', 'Inbox');
  await openRoot(page);
  await expect(row(page, 'Inbox')).toBeVisible();
  // The shape a browser hands a page for a file from disk: `Files`, one item
  // of kind `file`. Held over the folder, then let go on the pane.
  await page.evaluate((sel) => {
    const file = new File(['from the desktop'], 'from-desktop.txt', { type: 'text/plain' });
    const item = { kind: 'file', type: 'text/plain', getAsFile: () => file, webkitGetAsEntry: () => null };
    const dt = { types: ['Files'], items: Object.assign([item], { length: 1 }), files: Object.assign([file], { length: 1 }), dropEffect: 'copy', effectAllowed: 'all', getData: () => '' };
    const target = document.querySelector(sel);
    if (!target) throw new Error('no Inbox row');
    for (const type of ['dragenter', 'dragover']) {
      const ev = new Event(type, { bubbles: true, cancelable: true });
      Object.defineProperty(ev, 'dataTransfer', { value: dt });
      target.dispatchEvent(ev);
    }
    (window as unknown as { __springDt: unknown }).__springDt = dt;
  }, `[data-testid="pane-main"] [data-fe-path="${wire('Inbox')}"]`);
  await expect(page.locator('[data-testid="pane-main"] .fe-breadcrumb__crumb', { hasText: 'Inbox' }), 'Inbox opened under the drag').toBeVisible({ timeout: 5_000 });
  await page.evaluate(() => {
    const dt = (window as unknown as { __springDt: unknown }).__springDt;
    const target = document.querySelector('.fe');
    if (!target) throw new Error('no explorer');
    for (const type of ['dragover', 'drop']) {
      const ev = new Event(type, { bubbles: true, cancelable: true });
      Object.defineProperty(ev, 'dataTransfer', { value: dt });
      target.dispatchEvent(ev);
    }
  });
  await expect.poll(async () => (await list('Inbox')).join(','), { timeout: 20_000 }).toBe('from-desktop.txt');
  expect(await list('')).not.toContain('from-desktop.txt');
});

test('a real file from disk (Chromium): held over a folder, dropped, uploaded into it', async ({ page, browserName }) => {
  test.skip(browserName !== 'chromium', 'only Chromium takes a file from disk through the DevTools protocol');
  test.setTimeout(120_000);
  await mkdir('', 'Drop');
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-e2e-422-'));
  const file = path.join(dir, 'real-422.txt');
  fs.writeFileSync(file, 'real bytes');
  await openRoot(page);
  const at = await centre(page, 'Drop');
  const cdp = await page.context().newCDPSession(page);
  const data = { items: [], files: [file], dragOperationsMask: 1 };
  await cdp.send('Input.dispatchDragEvent', { type: 'dragEnter', ...at, data });
  await cdp.send('Input.dispatchDragEvent', { type: 'dragOver', ...at, data });
  await expect(page.locator('[data-testid="pane-main"] .fe-breadcrumb__crumb', { hasText: 'Drop' }), 'Drop opened under the drag').toBeVisible({ timeout: 5_000 });
  await cdp.send('Input.dispatchDragEvent', { type: 'dragOver', ...at, data });
  await cdp.send('Input.dispatchDragEvent', { type: 'drop', ...at, data });
  await expect.poll(async () => (await list('Drop')).join(','), { timeout: 20_000 }).toBe('real-422.txt');
  fs.rmSync(dir, { recursive: true, force: true });
});

test('with the setting off nothing opens; a folder never opens under its own drag', async ({ page }) => {
  test.setTimeout(120_000);
  await mkdir('', 'Stay');
  await mkdir('', 'Carried');
  await put('', 'still.txt');
  await setSpring('off');
  await openRoot(page);

  await pickUp(page, 'still.txt');
  await holdOver(page, 'Stay', async () => {
    await page.waitForTimeout(2_000);
  });
  await expect(row(page, 'Stay'), 'off: the folder stayed closed').toBeVisible();
  await page.mouse.up();
  await expect.poll(async () => (await list('Stay')).join(','), { timeout: 20_000 }).toBe('still.txt');

  await setSpring('');
  await page.reload();
  await page.getByTestId(`sidenav-storage-${STORE}`).click();
  await expect(row(page, 'Carried')).toBeVisible();
  const at = await centre(page, 'Carried');
  await moveTo(page, at, 1);
  await page.mouse.down();
  await moveTo(page, { x: at.x + 4, y: at.y + 2 }, 3);
  await moveTo(page, { x: at.x + 6, y: at.y + 3 }, 3);
  await settle(page);
  await page.waitForTimeout(2_000);
  await expect(row(page, 'Carried'), 'the folder being dragged stayed closed').toBeVisible();
  await expect(row(page, 'Stay')).toBeVisible();
  // Let go on itself: a folder dropped into itself is a silent no-op.
  await page.mouse.up();
  expect(await list('')).toEqual(expect.arrayContaining(['Carried', 'Stay']));
});

for (const theme of ['light', 'dark'] as const) {
  test(`the folder counting down is drawn as about to open (${theme} theme, picture)`, async ({ page, browserName }) => {
    test.setTimeout(120_000);
    const folder = `Look-${theme}`;
    const item = `look-${theme}.txt`;
    await mkdir('', folder);
    await put('', item);
    // The slow setting, so the picture is taken halfway through the fill.
    await setPrefs({ springLoad: 'long', theme });
    await openRoot(page);
    await pickUp(page, item);
    await holdOver(page, folder, async () => {
      await expect(row(page, folder)).toHaveClass(/is-springing/, { timeout: 2_000 });
    });
    await page.waitForTimeout(700);
    await page.locator('[data-testid="pane-main"]').screenshot({ path: `test-results/422-spring-${browserName}-${theme}.png` });
    // It opens when the countdown ends, and the drop lands in it.
    await expect(row(page, folder)).toHaveCount(0, { timeout: 5_000 });
    await nudge(page);
    await page.mouse.up();
    await expect.poll(async () => (await list(folder)).join(','), { timeout: 20_000 }).toBe(item);
  });
}
