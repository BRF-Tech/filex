/**
 * 672 - rules (GitHub #101, docs/RULES.md): what a person wants done with files
 * by itself.
 *
 *   1. A person without any role asks for a rule from a folder's own menu,
 *      sees which files it fits before anything can be saved, and saves it.
 *   2. It puts files in the trash, so it waits: the API does not run it
 *      either. An administrator finds it among the waiting ones, approves it,
 *      sees which files it would take, and only then does it work.
 *   3. The files are in the trash, the history names them, and a file that
 *      did not fit is where it was.
 *
 * FILEX_SHOTS_DIR=<folder> also writes a picture of each step.
 */
import { test, expect, type Page } from '@playwright/test';
import { openSignedIn, apiLogin } from '../helpers/auth';
import { pickOption } from '../helpers/choiceSelect';
import { dropStorageByName, newAuthedRequest, seedLocalStorage } from '../helpers/seed';
import { settled } from '../helpers/stable';

const STORAGE = `e2e-rules-${Date.now()}`;
const ALICE = { email: `alice-${Date.now()}@example.com`, password: 'alice-rules-pw-2026' };
const SHOTS = process.env.FILEX_SHOTS_DIR;

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png` });
}

test.describe('Rules', () => {
  test.beforeAll(async ({ request, playwright, baseURL }) => {
    await seedLocalStorage(request, STORAGE, `/tmp/filex-${STORAGE}`);
    const made = await request.post('/api/admin/users', { data: { ...ALICE, display_name: 'Alice', role: 'user' } });
    expect(made.ok(), `alice: ${made.status()} ${await made.text()}`).toBeTruthy();
    const api = await newAuthedRequest(playwright, baseURL ?? '');
    const dir = await api.post('/api/files/manager?action=newfolder', { data: { path: `${STORAGE}://`, name: 'Inbox' } });
    expect(dir.ok(), `folder ${dir.status()}`).toBeTruthy();
    for (const name of ['old-1.log', 'old-2.log', 'keep.txt']) {
      const up = await api.post('/api/files/manager?action=upload', {
        multipart: { path: `${STORAGE}://Inbox`, 'file[]': { name, mimeType: 'text/plain', buffer: Buffer.from(name) } },
      });
      expect(up.ok(), `upload ${up.status()}`).toBeTruthy();
    }
    await api.dispose();
  });

  test.afterAll(async ({ request }) => {
    await dropStorageByName(request, STORAGE);
  });

  test('a rule that deletes is previewed, waits for an administrator, and then works', async ({ page, browser }) => {
    test.setTimeout(150_000);
    await openSignedIn(page, `/drive/explore?storage=${encodeURIComponent(STORAGE)}`, ALICE);
    await page.getByTestId(`sidenav-storage-${STORAGE}`).click();
    const folder = page.locator(`.fe__body [data-fe-path="${STORAGE}://Inbox"]`).first();
    await expect(folder).toBeVisible();
    await folder.click({ button: 'right' });
    const entry = await settled(page.getByRole('menuitem', { name: /^(rules|kurallar)/i }), { samples: 5, interval: 150 });
    await entry.click();
    await entry.dispose();

    const panel = page.getByTestId('rules-panel');
    await expect(panel.getByTestId('rules-folder')).toHaveText(`${STORAGE}/Inbox`);
    await panel.getByTestId('rules-name').fill('Old logs');
    await panel.getByTestId('rules-trigger-schedule').click();
    await panel.getByTestId('rules-extensions').fill('log');
    await pickOption(panel.getByTestId('rules-action-type-0'), 'trash');
    await expect(panel.getByTestId('rules-trash-note')).toBeVisible();
    await shot(page, '1-form');
    await expect(panel.getByTestId('rules-save'), 'nothing to save before the preview').toHaveCount(0);
    await panel.getByTestId('rules-preview').click();
    await expect(panel.getByTestId('rules-total')).toContainText('2');
    await expect(page.getByTestId('rules-total'), 'the count is on screen').toBeInViewport();
    await expect(panel).toContainText('old-1.log');
    await expect(panel).not.toContainText('keep.txt');
    await shot(page, '2-preview');
    await panel.getByTestId('rules-save').click();
    const status = panel.locator('[data-testid^="rules-status-"]');
    await expect(status).toHaveClass(/is-awaiting_approval/);
    await shot(page, '3-waiting');

    const api = page.request;
    type Row = { id: number; status: string; files: number };
    const mine = async (): Promise<Row> => (await (await api.get('/api/files/rules')).json()).rules[0];
    const { id } = await mine();
    const refused = await api.post(`/api/files/rules/${id}/run`);
    expect(refused.status(), 'not by the API either').toBe(409);
    const names = async () => {
      const r = await api.get(`/api/files/manager?action=index&path=${encodeURIComponent(`${STORAGE}://Inbox`)}`);
      return ((await r.json()).files as Array<{ basename: string }>).map((f) => f.basename).sort();
    };
    expect(await names()).toEqual(['keep.txt', 'old-1.log', 'old-2.log']);

    const theirs = await browser.newContext({ viewport: { width: 1280, height: 800 } });
    const admin = await theirs.newPage();
    await openSignedIn(admin, '/admin/rules');
    await admin.getByTestId('rules-filter-waiting').click();
    await admin.getByTestId(`rules-open-${id}`).click();
    await expect(admin.getByTestId('rules-facts')).toContainText('Alice');
    await expect(admin.getByTestId('rules-reject'), 'a refusal needs a reason').toBeDisabled();
    await expect(admin.getByTestId('rules-total'), 'what it would take').toContainText('2');
    await expect(admin.getByTestId('rules-decide')).toContainText('old-1.log');
    await expect(admin.getByTestId('rules-decide')).not.toContainText('keep.txt');
    await shot(admin, '4-admin');
    await admin.getByTestId('rules-approve').click();
    await expect(admin.getByTestId('rules-detail-status')).toHaveClass(/is-on/);
    await theirs.close();

    const run = await api.post(`/api/files/rules/${id}/run`);
    expect(run.ok(), `run ${run.status()} ${await run.text()}`).toBeTruthy();
    await expect.poll(names, { timeout: 60_000 }).toEqual(['keep.txt']);
    await expect.poll(async () => (await mine()).files, { timeout: 60_000 }).toBe(2);

    // What the rule did is not said to its owner file by file.
    const bell = (await (await api.get('/api/notifications?limit=50')).json()) as { items: { event: string }[] };
    expect(bell.items.map((n) => n.event)).toContain('rule.approval_decided');
    expect(bell.items.filter((n) => n.event === 'file.trashed')).toEqual([]);

    await page.goto('/drive/explore?settings=rules');
    await page.getByTestId(`rules-open-${id}`).click();
    await expect(page.getByTestId('rules-panel')).toContainText('old-1.log');
    await shot(page, '5-history');

    await apiLogin(api);
    const trash = await (await api.get('/api/files/manager/trash?limit=500')).text();
    expect(trash, 'in the trash, not gone').toContain('old-1.log');
  });
});
