/**
 * 665 - the protection period (GitHub #213, docs/TRASH-VERSIONING.md): what was
 * deleted cannot be deleted for good before it is over, unless the platform's
 * operator says why, and the why is in the audit log.
 *
 * ⚠ The run turns the period off before the specs (e2e/run.mjs), because most
 * of them purge what they have just deleted. This one turns it on, and off
 * again when it is done.
 *
 * FILEX_SHOTS_DIR=<folder> also writes a picture of each step.
 */
import { test, expect, type Page } from '@playwright/test';
import { loginAs } from '../helpers/auth';
import { dropStorageByName, newAuthedRequest, seedLocalStorage } from '../helpers/seed';

const STORAGE = `e2e-protect-${Date.now()}`;
const SHOTS = process.env.FILEX_SHOTS_DIR;

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png` });
}

const row = (page: Page, name: string) =>
  page.locator('.fe-list__body [role="row"]').filter({ hasText: STORAGE }).filter({ hasText: `/${name}` });

test.describe('The protection period', () => {
  test.beforeAll(async ({ request }) => {
    await dropStorageByName(request, STORAGE);
    await seedLocalStorage(request, STORAGE, `/tmp/filex-${STORAGE}`);
  });

  test.afterAll(async ({ request, playwright, baseURL }) => {
    const api = await newAuthedRequest(playwright, baseURL ?? '');
    const off = await api.patch('/api/admin/protection', { data: { recovery_days: 0 } });
    await api.dispose();
    expect(off.ok(), `the period is off again for the specs after this one: ${off.status()}`).toBe(true);
    await dropStorageByName(request, STORAGE);
  });

  test('is set in the panel, holds the trash, and is passed with a reason', async ({ page }) => {
    test.setTimeout(120_000);
    await loginAs(page);
    const api = page.request;

    await page.goto('/admin/protection');
    const card = page.getByTestId('protection-recovery');
    await expect(card).toContainText(/disk/i);
    await card.getByRole('combobox').or(card.locator('button[aria-haspopup]')).first().click();
    await shot(page, '1-choices');
    await page.getByRole('option', { name: /^30/ }).click();
    await card.locator('button[type="submit"]').click();
    await expect
      .poll(async () => (await (await api.get('/api/admin/protection')).json()).recovery_days)
      .toBe(30);

    for (const name of ['bir.txt', 'iki.txt']) {
      const up = await api.post('/api/files/manager?action=upload', {
        multipart: { path: `${STORAGE}://`, 'file[]': { name, mimeType: 'text/plain', buffer: Buffer.from(name) } },
      });
      expect(up.ok(), `upload ${up.status()}`).toBeTruthy();
    }
    const del = await api.post('/api/files/manager?action=delete', {
      data: { path: `${STORAGE}://`, items: ['bir.txt', 'iki.txt'].map((n) => ({ path: `${STORAGE}://${n}` })) },
    });
    expect(del.ok(), `delete ${del.status()}`).toBeTruthy();

    // One entry: refused, then deleted with the reason.
    await page.goto('/admin/trash');
    page.once('dialog', (d) => void d.accept());
    await row(page, 'bir.txt').locator('[data-testid^="trash-actions-"]').click();
    await page.locator('.fe-ctx').last().getByRole('menuitem', { name: /^(Purge|Kalıcı sil)$/ }).click();
    // The page has a second one, for files without an entry.
    const ask = page.locator('dialog[open]');
    await expect(ask.getByTestId('protected-delete-message')).toBeVisible();
    const go = ask.getByTestId('protected-delete-confirm');
    await expect(go, 'not without a reason').toBeDisabled();
    await ask.locator('textarea').fill('The disk is full');
    await shot(page, '2-reason');
    await go.click();
    await expect(ask).toHaveCount(0);
    await expect(row(page, 'bir.txt')).toHaveCount(0);
    const audit = await (await api.get('/api/admin/audit?limit=50')).text();
    expect(audit).toContain('The disk is full');

    // The whole trash: the other one is held, and offered.
    await page.getByTestId('trash-empty-open').click();
    await expect(page.getByTestId('trash-empty-protected')).toBeVisible();
    await expect(page.getByTestId('trash-empty-confirm')).toBeDisabled();
    await shot(page, '3-empty');
    await page.getByTestId('trash-empty-protected').getByRole('switch').click();
    await expect(page.getByTestId('trash-empty-protected').locator('textarea')).toBeVisible();
    await expect(page.getByTestId('trash-empty-confirm'), 'not without a reason').toBeDisabled();
    await shot(page, '4-empty-with-reason');

    // A storage's own switch: off, and it says what it costs.
    const listed = await (await api.get('/api/admin/storages')).json();
    const rows = (listed.items ?? listed.storages ?? listed) as Array<{ id: number; name: string }>;
    await page.goto(`/admin/storages/${rows.find((s) => s.name === STORAGE)!.id}`);
    const keep = page.getByTestId('storage-protocol-versions');
    await expect(keep).toContainText(/disk/i);
    await expect(keep.getByRole('switch')).toHaveAttribute('aria-checked', 'false');
    await keep.scrollIntoViewIfNeeded();
    await shot(page, '5-storage');
  });
});
