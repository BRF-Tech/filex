/**
 * 564 - restoring a version from both restore dialogs, in a real browser.
 *
 * With the overwrite guard on (the default) a restore keeps the content it
 * replaces by itself, so neither dialog offers the checkbox that did nothing
 * (GitHub #202); both say that it is kept. And the oldest version of a full
 * history comes back: keeping the replaced content used to push out exactly
 * that version, and the restore failed with the version gone.
 *
 * Where a write may go through without a version (FILEX_VERSIONS_FAIL_OPEN=1)
 * nothing is promised, and the checkbox is there and does what it says. That
 * needs an instance of its own (E2E_FILEX_BIN).
 */
import { test, expect, type APIRequestContext, type Page } from '@playwright/test';
import fs from 'node:fs';
import { loginAs } from '../helpers/auth';
import { bootExtraInstance } from '../helpers/extraInstance';
import { setAccountViewMode } from '../helpers/prefs';
import { pickRowAction } from '../helpers/rowMenu';
import { dropStorageByName, seedLocalStorage } from '../helpers/seed';

const BIN = process.env.E2E_FILEX_BIN ?? '';
const STORAGE = `e2e-restore-${Date.now()}`;
/** How many versions of a file are kept out of the box. */
const LIMIT = 20;
const SAVED = 'The current version is saved automatically before restoring.';

type Version = { id: number; version_n: number };

async function save(api: APIRequestContext, path: string, content: string) {
  const res = await api.post('/api/files/save-text', { data: { path, content } });
  expect(res.ok(), `save ${path}: ${res.status()} ${await res.text()}`).toBeTruthy();
}

async function read(api: APIRequestContext, path: string): Promise<string> {
  const res = await api.get(`/api/files/manager?action=download&path=${encodeURIComponent(path)}`);
  expect(res.ok(), `read ${path}: ${res.status()}`).toBeTruthy();
  return res.text();
}

async function nodeOf(api: APIRequestContext, storage: string, name: string): Promise<number> {
  const res = await api.get(`/api/files/manager?action=index&path=${encodeURIComponent(`${storage}://`)}`);
  const files = ((await res.json()).files ?? []) as Array<{ id: number; basename: string }>;
  const id = files.find((f) => f.basename === name)?.id ?? 0;
  expect(id, `${name} in the listing`).toBeGreaterThan(0);
  return id;
}

async function history(api: APIRequestContext, node: number): Promise<Version[]> {
  const res = await api.get(`/api/files/versions?node_id=${node}`);
  expect(res.ok(), `versions: ${res.status()}`).toBeTruthy();
  return (await res.json()).versions as Version[];
}

/** A file whose history is at the limit: the oldest version is "text 0". */
async function fullHistory(api: APIRequestContext, storage: string, name: string): Promise<number> {
  for (let i = 0; i <= LIMIT; i++) await save(api, `${storage}://${name}`, `text ${i}`);
  const node = await nodeOf(api, storage, name);
  await expect.poll(async () => (await history(api, node)).length, { timeout: 15_000 }).toBe(LIMIT);
  return node;
}

/** The page is signed in already. */
async function openVersionsPanel(page: Page, storage: string, name: string) {
  await page.addInitScript(() => localStorage.setItem('filex.tourDone', '1'));
  await setAccountViewMode(page.request, 'list');
  await page.goto(`/drive/explore?storage=${encodeURIComponent(storage)}`);
  const row = page.locator(`[data-fe-path="${storage}://${name}"]`).first();
  await row.waitFor({ timeout: 25_000 });
  await row.locator('.fe-list__check').first().click();
  // The toggle's state is the account's, so it may be open already.
  const toggle = page.getByTestId('tabs-inspector');
  if ((await toggle.getAttribute('aria-pressed')) !== 'true') await toggle.click();
  await page.getByTestId('inspector-tab-activity').click();
  const versions = page.locator('.fe-inspector__version');
  await expect(versions.first()).toBeVisible({ timeout: 15_000 });
  return versions;
}

test.describe('Restoring a version', () => {
  test.beforeAll(async ({ request }) => {
    await seedLocalStorage(request, STORAGE, `/tmp/filex-${STORAGE}`);
  });
  test.afterAll(async ({ request }) => {
    await dropStorageByName(request, STORAGE);
  });

  test('the details panel says the content is kept, and the oldest version comes back', async ({ page }) => {
    test.setTimeout(90_000);
    await loginAs(page);
    const node = await fullHistory(page.request, STORAGE, 'panel.txt');
    const versions = await openVersionsPanel(page, STORAGE, 'panel.txt');
    await expect(versions).toHaveCount(LIMIT);

    const oldest = versions.last();
    await oldest.getByRole('button', { name: 'Restore', exact: true }).click();
    await expect(oldest.locator('.fe-inspector__confirm-note')).toHaveText(SAVED);
    await expect(oldest.getByRole('checkbox')).toHaveCount(0);
    const answer = page.waitForResponse((r) => r.url().includes('/api/files/versions/restore'));
    await oldest.getByRole('button', { name: 'Confirm', exact: true }).click();
    expect((await answer).status()).toBe(200);

    expect(await read(page.request, `${STORAGE}://panel.txt`)).toBe('text 0');
    // What it replaced is the newest version, and the limit holds.
    const after = await history(page.request, node);
    expect(after).toHaveLength(LIMIT);
    await expect(versions).toHaveCount(LIMIT);
    // The count was the limit before the restore too: only the new number
    // says that the panel shows the history as it is now.
    await expect(versions.first().locator('.fe-inspector__version-n')).toHaveText(`Version ${after[0].version_n}`);
    await versions.first().getByRole('button', { name: 'Restore', exact: true }).click();
    await versions.first().getByRole('button', { name: 'Confirm', exact: true }).click();
    await expect.poll(() => read(page.request, `${STORAGE}://panel.txt`)).toBe(`text ${LIMIT}`);
  });

  test('the version history page says it too, and the oldest version comes back', async ({ page }) => {
    test.setTimeout(90_000);
    await page.addInitScript(() => localStorage.setItem('filex.tourDone', '1'));
    await loginAs(page);
    const node = await fullHistory(page.request, STORAGE, 'page.txt');
    const oldest = (await history(page.request, node)).at(-1)!;
    await page.goto(`/admin/files/${node}/versions`);

    const row = page.locator('.fe-list__row').filter({ has: page.getByText(`v${oldest.version_n}`, { exact: true }) });
    await expect(row).toHaveCount(1, { timeout: 15_000 });
    await pickRowAction(row, 'Restore');
    const dialog = page.getByRole('dialog');
    await expect(dialog.getByTestId('restore-saves-current')).toHaveText(SAVED);
    await expect(dialog.getByRole('checkbox')).toHaveCount(0);
    const answer = page.waitForResponse((r) => r.url().includes('/api/files/versions/restore'));
    await dialog.getByRole('button', { name: 'Restore', exact: true }).click();
    expect((await answer).status()).toBe(200);
    await expect(dialog).toBeHidden();

    expect(await read(page.request, `${STORAGE}://page.txt`)).toBe('text 0');
    expect(await history(page.request, node)).toHaveLength(LIMIT);
  });

  test('where a write may go through without a version, the panel asks', async ({ browser }) => {
    test.skip(!BIN || !fs.existsSync(BIN), 'no binary to boot an instance of its own with (E2E_FILEX_BIN)');
    test.setTimeout(120_000);
    const filex = await bootExtraInstance(BIN, { label: 'fail-open', env: { FILEX_VERSIONS_FAIL_OPEN: '1' } });
    const context = await browser.newContext({ baseURL: filex.base });
    try {
      const page = await context.newPage();
      await loginAs(page);
      await seedLocalStorage(page.request, 'open', `/tmp/filex-${STORAGE}-open`);
      await save(page.request, 'open://a.txt', 'first');
      await save(page.request, 'open://a.txt', 'second');
      const node = await nodeOf(page.request, 'open', 'a.txt');
      const versions = await openVersionsPanel(page, 'open', 'a.txt');
      await expect(versions).toHaveCount(1);

      await versions.first().getByRole('button', { name: 'Restore', exact: true }).click();
      await expect(versions.first().locator('.fe-inspector__confirm-note')).toHaveCount(0);
      const box = versions.first().getByRole('checkbox');
      await box.setChecked(true);
      const sent = page.waitForRequest((r) => r.url().includes('/api/files/versions/restore'));
      await versions.first().getByRole('button', { name: 'Confirm', exact: true }).click();
      expect((await sent).postDataJSON()).toMatchObject({ snapshot_current: true });
      await expect.poll(() => read(page.request, 'open://a.txt')).toBe('first');
      expect(await history(page.request, node), 'one version of what was replaced, not two').toHaveLength(2);
    } finally {
      await context.close();
      await filex.stop();
    }
  });
});
