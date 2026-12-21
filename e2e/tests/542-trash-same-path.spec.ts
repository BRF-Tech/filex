/**
 * 542 — one path in the Trash many times (GitHub #198, task #542).
 *
 * The report: a Trash of 87 entries on 57 paths, one Office temporary file
 * among them 20 times. The first sort worked, the ones after it did not, and
 * a resized or moved column moved in the header while the rows stayed where
 * they were. The explorer keyed a row by its path, and the table kept one
 * element per key: with one path on several rows a sort left stale rows in
 * the body. The same key picked rows, so a tick on one of those entries
 * picked all of them, and "Delete permanently" deleted all of them.
 *
 * Here one file is saved and deleted six times, each time with another size,
 * beside two files of their own, and the explorer's Trash is sorted, resized,
 * rearranged and picked from like the report did. Every assertion is on what
 * the page draws (and, for the purge, on what it sends).
 */
import { test, expect, type APIRequestContext, type Page } from '@playwright/test';
import { loginAs } from '../helpers/auth';
import { dropStorageByName, newAuthedRequest, seedLocalStorage } from '../helpers/seed';
import { readWebPrefs, restoreWebPrefs, setAccountViewMode } from '../helpers/prefs';

const STAMP = Date.now();
const STORAGE = `e2e-trashdup-${STAMP}`;
/** An Office owner file, as Word leaves one beside the document it edits. */
const TMP = `~$rapor-${STAMP}.docx`;
/** One size per save, all under 1 KB so each cell reads "<n> B". */
const TMP_SIZES = [11, 222, 33, 844, 55, 666];
const OTHERS: Array<[string, number]> = [
  [`a-${STAMP}.txt`, 7],
  [`z-${STAMP}.txt`, 500],
];
const VIEW_PREFS = '/api/files/manager/view-prefs';

type Entry = { id: number; name: string; size: number };

async function trashOf(request: APIRequestContext, name: string): Promise<Entry[]> {
  const res = await request.get('/api/files/manager/trash?limit=500');
  expect(res.ok(), `trash listing ${res.status()}`).toBeTruthy();
  return ((await res.json()).entries as Entry[]).filter((e) => e.name === name);
}

async function saveAndDelete(request: APIRequestContext, name: string, size: number) {
  const up = await request.post('/api/files/manager?action=upload', {
    multipart: { path: `${STORAGE}://`, 'file[]': { name, mimeType: 'application/octet-stream', buffer: Buffer.alloc(size, 120) } },
  });
  expect(up.ok(), `upload ${name} (${size} B): ${up.status()}`).toBeTruthy();
  const del = await request.post('/api/files/manager?action=delete', {
    data: { path: `${STORAGE}://`, items: [{ path: `${STORAGE}://${name}` }] },
  });
  expect(del.ok(), `delete ${name}: ${del.status()}`).toBeTruthy();
}

/** This spec's rows as the body draws them, in paint order: name, the size
 *  cell's number, and each cell's column and box. */
async function mine(page: Page) {
  return page.evaluate((stamp) => {
    const rows = [...document.querySelectorAll('.fe-list__body .fe-list__row')].filter((r) =>
      (r.textContent ?? '').includes(stamp),
    );
    return rows.map((r) => ({
      name: (r.querySelector('.fe-list__col--name')?.textContent ?? '').trim(),
      size: Number(((r.querySelector('[data-col="size"]')?.textContent ?? '').match(/\d+/) ?? ['-1'])[0]),
      selected: r.getAttribute('aria-selected') === 'true',
      cols: [...r.querySelectorAll('[data-col]')].map((c) => {
        const b = c.getBoundingClientRect();
        return { id: c.getAttribute('data-col') ?? '', left: Math.round(b.left), width: Math.round(b.width) };
      }),
    }));
  }, String(STAMP));
}

/** The header's columns, in order, with their boxes (the lead's too). */
async function head(page: Page) {
  return page.evaluate(() =>
    [...document.querySelectorAll('.fe-list__head [data-col]')].map((c) => {
      const b = c.getBoundingClientRect();
      return {
        id: c.getAttribute('data-col') ?? '',
        sort: c.getAttribute('aria-sort') ?? 'none',
        left: Math.round(b.left),
        width: Math.round(b.width),
      };
    }),
  );
}

const ALL = TMP_SIZES.length + OTHERS.length;
const ALL_SIZES = [...TMP_SIZES, ...OTHERS.map(([, size]) => size)];

/** Every entry drawn once, and each row's cells where the header's are. */
async function expectRowsFollowHeader(page: Page, step: string) {
  const rows = await mine(page);
  expect(rows.length, `${step}: this spec's rows drawn`).toBe(ALL);
  const h = (await head(page)).filter((c) => rows[0]?.cols.some((x) => x.id === c.id));
  for (const r of rows) {
    expect(r.cols.map((c) => c.id), `${step}: ${r.name} ${r.size} B, the columns' order`).toEqual(h.map((c) => c.id));
    for (const c of r.cols) {
      const hc = h.find((x) => x.id === c.id)!;
      expect(Math.abs(c.left - hc.left), `${step}: ${r.name} ${r.size} B, ${c.id} starts under its header`).toBeLessThanOrEqual(1);
      expect(Math.abs(c.width - hc.width), `${step}: ${r.name} ${r.size} B, ${c.id} is as wide as its header`).toBeLessThanOrEqual(1);
    }
  }
  return rows;
}

async function openTrash(page: Page) {
  await page.addInitScript(() => localStorage.setItem('filex.tourDone', '1'));
  // A click on a row selects (the product default), whatever an earlier spec left.
  await page.addInitScript(() => localStorage.setItem('filex.openTrigger', 'double'));
  await loginAs(page);
  await setAccountViewMode(page.request, 'list');
  await page.goto(`/drive/explore?storage=${encodeURIComponent(STORAGE)}`);
  await page.getByTestId('sidenav').getByText(/^(Trash|Çöp kutusu)$/i).click();
  await expect(page.locator('.fe-list__row').filter({ hasText: String(STAMP) })).toHaveCount(ALL, { timeout: 15_000 });
}

test.describe('One path in the Trash many times', () => {
  // ⚠ The sort, the widths and the order are the account's (view-prefs), and
  // the language may be written by the page: both documents go back as found.
  let api: APIRequestContext;
  let viewBefore: Record<string, unknown> = {};
  let webBefore: Record<string, unknown> = {};

  test.beforeAll(async ({ request, playwright, baseURL }) => {
    await dropStorageByName(request, STORAGE);
    await seedLocalStorage(request, STORAGE, `/tmp/filex-${STORAGE}`);
    api = await newAuthedRequest(playwright, baseURL ?? '');
    const got = await api.get(VIEW_PREFS);
    const doc = got.ok() ? (await got.json()).prefs : {};
    viewBefore = doc && typeof doc === 'object' && !Array.isArray(doc) ? doc : {};
    webBefore = await readWebPrefs(api);
    for (const [i, size] of TMP_SIZES.entries()) {
      await saveAndDelete(api, TMP, size);
      // The next save must find the name free, or it writes a new version of
      // the file instead of a second entry.
      await expect.poll(async () => (await trashOf(api, TMP)).length, { timeout: 15_000 }).toBe(i + 1);
    }
    for (const [name, size] of OTHERS) await saveAndDelete(api, name, size);
  });

  test.afterAll(async ({ request }) => {
    await api?.put(VIEW_PREFS, { data: { prefs: viewBefore } }).catch(() => undefined);
    if (api) await restoreWebPrefs(api, webBefore).catch(() => undefined);
    await api?.dispose();
    await dropStorageByName(request, STORAGE);
  });

  test('sort after sort draws every entry once and in order; a resized and a moved column reach every row', async ({ page }) => {
    test.setTimeout(90_000);
    await openTrash(page);
    const sizeHead = page.locator('.fe-list__head [data-col="size"]');

    // ⚠ Each step waits for the sort it asked for before it reads the rows: a
    // read right after the click can still find the order before it (in size
    // order the z file sits among the six), and say so for the wrong reason.
    const sizeSorted = async () => {
      const dir = (await head(page)).find((c) => c.id === 'size')?.sort ?? 'none';
      const sizes = (await mine(page)).map((r) => r.size);
      const want = [...ALL_SIZES].sort((a, b) => (dir === 'descending' ? b - a : a - b));
      return dir !== 'none' && sizes.join(',') === want.join(',') ? dir : `${dir}: ${sizes.join(',')}`;
    };
    const nameSorted = async () => {
      const dir = (await head(page)).find((c) => c.id === 'name')?.sort ?? 'none';
      const at = (await mine(page)).map((r) => (r.name === TMP ? 'tmp' : r.name));
      const first = at.indexOf('tmp');
      const together =
        at.filter((n) => n === 'tmp').length === TMP_SIZES.length &&
        at.slice(first, first + TMP_SIZES.length).every((n) => n === 'tmp');
      return dir !== 'none' && together ? 'together' : `${dir}: ${at.join(' | ')}`;
    };

    for (const round of [1, 2, 3, 4]) {
      await sizeHead.locator('button.fe-list__sort').click();
      await expect
        .poll(sizeSorted, { message: `size sort ${round}: every entry once, by size` })
        .toMatch(/^(ascending|descending)$/);
      await expectRowsFollowHeader(page, `size sort ${round}`);
      // Between two size sorts, another column's: the report's "sort by
      // another column". The six entries of one name then sit together.
      await page.locator('.fe-list__head [data-col="name"] button.fe-list__sort').click();
      await expect.poll(nameSorted, { message: `name sort after round ${round}: the six entries of one name together` }).toBe('together');
      await expectRowsFollowHeader(page, `name sort after round ${round}`);
    }

    // Widen Type by dragging its edge: a column in the middle, so every column
    // after it moves too. (Size is the last one before the menu, and a drag
    // from its edge runs out of the window: Firefox then narrowed it.)
    const handle = page.locator('.fe-list__head [data-col="type"] .fe-list__resize');
    const box = (await handle.boundingBox())!;
    const before = (await head(page)).find((c) => c.id === 'type')!.width;
    await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
    await page.mouse.down();
    await page.mouse.move(box.x + box.width / 2 + 60, box.y + box.height / 2, { steps: 8 });
    await page.mouse.up();
    await expect.poll(async () => (await head(page)).find((c) => c.id === 'type')!.width).toBeGreaterThan(before + 30);
    await expectRowsFollowHeader(page, 'after the resize');

    // Move Type one place along (Ctrl+Arrow on its header's button).
    const order0 = (await head(page)).map((c) => c.id);
    await page.locator('.fe-list__head [data-col="type"] button.fe-list__sort').focus();
    await page.keyboard.press('Control+ArrowRight');
    await expect.poll(async () => (await head(page)).map((c) => c.id)).not.toEqual(order0);
    await expectRowsFollowHeader(page, 'after the move');
  });

  test('a tick on one entry picks that entry, and "Delete permanently" deletes it alone', async ({ page }) => {
    test.setTimeout(90_000);
    await openTrash(page);
    const before = await trashOf(page.request, TMP);
    expect(before).toHaveLength(TMP_SIZES.length);
    const target = before.find((e) => e.size === 33)!;

    const row = page
      .locator('.fe-list__row')
      .filter({ hasText: TMP })
      .filter({ has: page.locator('[data-col="size"]', { hasText: /^\s*33\s/ }) });
    await expect(row).toHaveCount(1);
    await row.locator('.fe-list__check').first().click();
    await expect(row).toHaveAttribute('aria-selected', 'true');
    await expect
      .poll(async () => (await mine(page)).filter((r) => r.selected).map((r) => `${r.name} ${r.size}`))
      .toEqual([`${TMP} 33`]);

    await row.click({ button: 'right' });
    await page.getByRole('menu').first().getByRole('menuitem', { name: /^(Delete permanently|Kalıcı olarak sil)$/ }).click();
    const dialog = page.locator('.fe-modal__card').last();
    await expect(dialog).toBeVisible();
    const purged = page.waitForRequest(
      (r) => r.method() === 'POST' && r.url().includes('/api/admin/trash/purge'),
    );
    await dialog.getByRole('button', { name: /^(Delete permanently|Kalıcı olarak sil)$/ }).click();
    const sent = (await purged).postDataJSON() as { node_ids?: number[] };
    expect(sent.node_ids, 'the purge names the one entry picked').toEqual([target.id]);

    await expect.poll(async () => (await trashOf(page.request, TMP)).map((e) => e.id).sort(), { timeout: 15_000 }).toEqual(
      before.filter((e) => e.id !== target.id).map((e) => e.id).sort(),
    );
    await expect(page.locator('.fe-list__row').filter({ hasText: TMP })).toHaveCount(TMP_SIZES.length - 1, { timeout: 15_000 });
  });
});
