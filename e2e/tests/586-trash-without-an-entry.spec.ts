/**
 * 586 - files in the trash without an entry.
 *
 * A delete that was cut short leaves files under a storage's trash folder that
 * nothing in filex shows and nothing removes. The admin's Trash page finds them
 * when asked, puts one into a folder and deletes another for good; a file with
 * an entry is not among them, and somebody who is no administrator gets none
 * of it.
 */
import fs from 'node:fs';
import path from 'node:path';

import { test, expect, type Page } from '@playwright/test';
import { apiLogin, loginAs } from '../helpers/auth';
import { dropStorageByName, seedLocalStorage, storageRoot } from '../helpers/seed';

const STAMP = Date.now();
const STORAGE = `e2e-stray-${STAMP}`;
const MOUNT = `/tmp/filex-${STORAGE}`;
const KEY = `.filex-trash/${Math.floor(STAMP / 1000) - 3 * 3600}-0a1b2c__Acme`;
const USER = { email: `stray-${STAMP}@example.com`, password: 'Stray-pass-1234' };
let storageId = 0;

test.beforeAll(async ({ request }) => {
  await dropStorageByName(request, STORAGE);
  const root = storageRoot(MOUNT);
  for (const [rel, body] of [
    [`${KEY}/back.txt`, 'back'],
    [`${KEY}/gone.txt`, 'gone'],
    ['Found/keep.txt', 'keep'],
  ] as const) {
    fs.mkdirSync(path.dirname(path.join(root, rel)), { recursive: true });
    fs.writeFileSync(path.join(root, rel), body);
  }
  storageId = (await seedLocalStorage(request, STORAGE, MOUNT)).id;
  const made = await request.post('/api/admin/users', { data: { ...USER, role: 'user' } });
  expect(made.ok(), await made.text()).toBeTruthy();
});

test.afterAll(async ({ request }) => {
  await dropStorageByName(request, STORAGE);
});

async function act(page: Page, name: string, verb: RegExp) {
  await page.locator(`[data-testid="trash-stray-actions-Acme/${name}"]`).click();
  await page.locator('.fe-ctx').last().getByRole('menuitem', { name: verb }).click();
}

test('an administrator puts one into a folder and deletes another', async ({ page }) => {
  await loginAs(page);
  // One with an entry: deleted in filex, so not among them.
  const up = await page.request.post('/api/files/manager?action=upload', {
    multipart: { path: `${STORAGE}://`, 'file[]': { name: 'entry.txt', mimeType: 'text/plain', buffer: Buffer.from('x') } },
  });
  expect(up.ok(), `upload ${up.status()}`).toBeTruthy();
  const del = await page.request.post('/api/files/manager?action=delete', {
    data: { path: `${STORAGE}://`, items: [{ path: `${STORAGE}://entry.txt` }] },
  });
  expect(del.ok(), `delete ${del.status()}`).toBeTruthy();

  await page.goto('/admin/trash');
  const card = page.getByTestId('trash-strays');
  const storage = card.getByRole('combobox');
  if (await storage.count()) {
    await storage.click();
    await page.getByRole('option', { name: STORAGE, exact: true }).click();
  }
  await card.getByTestId('trash-strays-look').click();
  await expect(card.locator('[data-stray]')).toHaveCount(2);
  await expect(card.locator('[data-stray="Acme/back.txt"]')).toBeVisible();

  await act(page, 'back.txt', /^(Put into a folder…|Bir klasöre koy…)$/);
  await page.getByTestId('destpicker-row-Found').click();
  await page.getByTestId('destpicker-confirm').click();
  await expect(card.locator('[data-stray="Acme/back.txt"]')).toHaveCount(0);
  const root = storageRoot(MOUNT);
  await expect.poll(() => fs.existsSync(path.join(root, 'Found/Acme/back.txt'))).toBe(true);

  await act(page, 'gone.txt', /^(Delete for good|Kalıcı sil)$/);
  expect(fs.existsSync(path.join(root, KEY, 'gone.txt')), 'deleted before it was confirmed').toBe(true);
  await page.getByTestId('trash-strays-delete-confirm').click();
  await expect(card.getByTestId('trash-strays-none')).toBeVisible();
  expect(fs.existsSync(path.join(root, KEY))).toBe(false);
});

test('somebody who is no administrator is refused', async ({ playwright, baseURL }) => {
  const member = await playwright.request.newContext({ baseURL });
  await apiLogin(member, USER.email, USER.password);
  const list = await member.get(`/api/admin/trash/strays?storage_id=${storageId}`);
  expect(list.status()).toBe(403);
  for (const what of ['restore', 'delete']) {
    const res = await member.post(`/api/admin/trash/strays/${what}`, {
      data: { storage_id: storageId, keys: [`${KEY}/gone.txt`], dest: `${STORAGE}://` },
    });
    expect(res.status(), what).toBe(403);
  }
  await member.dispose();
});
