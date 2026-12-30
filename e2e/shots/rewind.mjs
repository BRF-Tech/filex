// Admin → Maintenance & records → Rewind (docs/ADMIN-PANEL.md → Rewind):
//
//   node e2e/shots/rewind.mjs     (from the repo root; `pnpm shots` runs it)
//
// Writes e2e/.artifacts/shots/capture/rewind/ (or SHOTS_OUT):
//
//   rewind-choose-1440.png    step 1: the storage, the moment, the chart of
//                             changes, whose changes and what happens to newer
//                             files
//   rewind-preview-1440.png   step 2: what would come back, what would leave
//                             and what needs a look, before anything is touched
//
// The files, the damage and the preview are real: two people work in a
// storage, one account then overwrites, deletes and adds files, and the
// preview is the server's own. The chart alone is played (PLAYED): the record
// of an instance started a minute ago holds one hour.
//
// Environment: FILEX_BIN, SHOTS_OUT, SHOTS_KEEP (see apps.mjs).

import { mkdirSync } from 'node:fs';
import { chromium } from '@playwright/test';
import { SCENE_NOW } from './clock.mjs';
import { growUntilShown } from './frame.mjs';
import { bootInstance, client, layoutProblems, log, mustSay, newContext, setLanguage, shot, signIn, sleep } from './scene.mjs';

const SET = 'rewind';
const ADMIN = { email: 'demo@demo.com', password: 'demo-shots' };
const DENIZ = { email: 'deniz@example.com', password: 'deniz-shots-2026', display_name: 'Deniz Kaya' };
const LAPTOP = { email: 'sam@example.com', password: 'sam-shots-2026', display_name: 'Sam Porter' };
const GOOD = ['q3-forecast.csv', 'budget-2027.csv', 'offer-harbour-hall.md', 'floor-plan-notes.txt', 'supplier-list.csv', 'meeting-notes.md'];
const DELETED = ['contract-draft.md', 'price-list.csv'];

const HOUR = 3_600_000;
/** Three working days and, an hour before the scene, one account's damage. */
const WORK = [[70, 6, 0, 3, 1], [68, 11, 1, 4, 0], [66, 8, 0, 2, 2], [64, 5, 1, 1, 0], [49, 7, 0, 2, 0], [47, 14, 2, 5, 1], [45, 9, 0, 3, 0], [43, 12, 1, 2, 1], [41, 4, 0, 1, 0], [25, 5, 0, 4, 0], [23, 13, 1, 3, 2], [21, 10, 0, 2, 0], [19, 8, 2, 1, 1], [17, 3, 0, 1, 0], [2, 6, 0, 2, 0], [1, 58, 34, 47, 0]];
const PLAYED = {
  record_since: new Date(SCENE_NOW - 21 * 24 * HOUR).toISOString(),
  gaps: [],
  hours: WORK.map(([ago, modified, deleted, created, renamed]) => ({ at: new Date(SCENE_NOW - ago * HOUR).toISOString(), modified, deleted, created, renamed })),
};
const LOCKED = 'aGFsZiBvZiB0aGlzIGlzIG5vdCB5b3Vycw\n'.repeat(24);

async function upload(api, dest, name, text) {
  const form = new FormData();
  form.append('path', dest);
  form.append('file[]', new Blob([text]), name);
  const res = await api.call('/api/files/manager?action=upload', { method: 'POST', body: form });
  if (!res.ok) throw new Error(`upload of ${name}: ${res.status} ${(await res.text()).slice(0, 300)}`);
}

async function main() {
  const inst = await bootInstance({ name: SET, admin: ADMIN, env: { FILEX_UPDATE_CHECK: '0' } });
  const browser = await chromium.launch();
  try {
    const admin = client(inst.url);
    await admin.login(ADMIN.email, ADMIN.password);
    await admin.patch('/api/auth/profile', { locale: 'en', display_name: 'Dana Reyes' });
    const root = inst.storageRoot('team');
    if (!inst.container) mkdirSync(root, { recursive: true });
    await admin.post('/api/admin/storages', {
      name: 'Team', driver: 'local', mount_path: root, config: { path: root }, sync_mode: 'ondemand', sync_interval_s: 0, enabled: true, read_only: false, rbac_enabled: false,
    });
    for (const p of [DENIZ, LAPTOP]) await admin.post('/api/admin/users', { ...p, role: 'admin', locale: 'en' });
    const deniz = client(inst.url);
    await deniz.login(DENIZ.email, DENIZ.password);
    const sam = client(inst.url);
    await sam.login(LAPTOP.email, LAPTOP.password);

    // ── the work as it was ──────────────────────────────────────────────────
    await admin.post('/api/files/manager?action=newfolder', { path: 'Team://', name: 'Projects' });
    for (const [i, name] of [...GOOD, ...DELETED].entries()) {
      await upload(i % 2 ? admin : deniz, 'Team://Projects', name, `${name}\n${'one line of real work\n'.repeat(20 + i * 7)}`);
    }
    await sleep(2500);
    const at = new Date().toISOString();
    await sleep(2500);

    // ── the damage: one account, in a minute ────────────────────────────────
    for (const name of GOOD) await upload(sam, 'Team://Projects', name, LOCKED);
    await sam.post('/api/files/manager?action=delete', { path: 'Team://Projects', items: DELETED.map((n) => ({ path: `Team://Projects/${n}` })) });
    for (const name of ['read-me-first.txt', 'q3-forecast.csv.locked', 'budget-2027.csv.locked']) await upload(sam, 'Team://Projects', name, LOCKED);
    // Somebody went on working in one of them: that file needs a look.
    await upload(deniz, 'Team://Projects', 'meeting-notes.md', 'typed again by hand\n');
    await admin.post('/api/notifications/read-all', {});

    const storage = (await admin.json('/api/admin/storages')).items?.find((s) => s.name === 'Team') ?? (await admin.json('/api/admin/storages')).find?.((s) => s.name === 'Team');
    const samId = (await sam.json('/api/auth/me')).id ?? (await sam.json('/api/auth/me')).user?.id;
    if (!storage || !samId) throw new Error('the storage or the account has no id');
    const { id } = await admin.post('/api/admin/rewinds', { storage_id: storage.id, path: 'Projects', at, account_ids: [samId], new_files: 'trash' });
    let made = null;
    for (let i = 0; i < 60 && made?.state !== 'ready'; i++) {
      await sleep(500);
      made = await admin.json(`/api/admin/rewinds/${id}`);
      if (made.state === 'failed') throw new Error(`the preview failed: ${made.error}`);
    }
    if (made?.state !== 'ready') throw new Error(`the preview is still ${made?.state}`);
    if (made.counts.from_trash !== DELETED.length || made.counts.created !== 3 || made.counts.restore < 5) throw new Error(`the preview is not the damage: ${JSON.stringify(made.counts)}`);

    const ctx = await newContext(browser, { width: 1440, height: 900 });
    const page = await ctx.newPage();
    await signIn(page, inst.url, ADMIN);
    await setLanguage(admin, page, 'en');

    // ── 1. choose ───────────────────────────────────────────────────────────
    await page.route('**/api/admin/rewinds/timeline*', (route) => route.fulfill({ json: PLAYED }));
    await page.goto(`${inst.url}/admin/rewind`);
    await page.getByTestId('rewind-storage').click();
    await page.getByRole('option', { name: 'Team' }).click();
    await page.getByTestId('rewind-timeline').waitFor({ timeout: 20_000 });
    const day = new Date(SCENE_NOW).toISOString();
    await page.getByTestId('rewind-date').locator('input').fill(day.slice(0, 10));
    await page.getByTestId('rewind-time').locator('input').fill('09:30');
    await page.mouse.move(4, 4);
    await sleep(900);
    await growUntilShown(page, ['document']);
    const problems = await layoutProblems(page);
    if (problems.length) throw new Error(`layout problems:\n  ${problems.join('\n  ')}`);
    await mustSay(page.locator('main'), 'the page', ['Rewind', 'Choose']);
    await shot(page, SET, 'rewind-choose-1440.png');

    // ── 2. the preview ──────────────────────────────────────────────────────
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(`${inst.url}/admin/rewind?id=${id}`);
    await page.getByTestId('rewind-tile-restore').waitFor({ timeout: 20_000 });
    await page.getByTestId('rewind-tile-restore').click();
    await page.mouse.move(4, 4);
    await sleep(900);
    await growUntilShown(page, ['document']);
    await mustSay(page.locator('main'), 'the preview', ['budget-2027.csv', 'Sam Porter']);
    await shot(page, SET, 'rewind-preview-1440.png');
    await ctx.close();
    log('the choice and the preview');
  } finally {
    await browser.close();
    await inst.stop();
  }
}

main().catch((err) => {
  console.error('✗', err.stack ?? err.message);
  process.exit(1);
});
