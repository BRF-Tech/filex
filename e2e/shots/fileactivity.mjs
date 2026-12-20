// Admin → Maintenance & records → File activity (0.72, GitHub #191;
// docs/ADMIN-PANEL.md → File activity):
//
//   node e2e/shots/fileactivity.mjs     (from the repo root; `pnpm shots` runs it)
//
// Writes e2e/.artifacts/shots/capture/fileactivity/ (or SHOTS_OUT):
//
//   file-activity-1440.png          the log, newest first: a folder made, files
//                                   created, renamed, moved to the trash and
//                                   downloaded, by two people, from the
//                                   explorer, an API key and WebDAV - who, the
//                                   credential, the storage and path, the size,
//                                   the protocol, the address and the result
//   file-activity-detail-1440.png   one row opened: the WebDAV write, every
//                                   field of it
//   file-activity-dark-tr-1440.png  the same page in Turkish, in the dark theme
//
// It also MEASURES, in a real browser and in both languages (jsdom has no
// layout): at 1440 px the page has no horizontal scroll and none of its own
// controls sits on another, and the log holds each operation once, with its
// protocol. A failed measurement throws; the pictures are only written by a
// run that passed it.
//
// ⚠ The rows are written off the request path, in batches (internal/activity):
// the scene waits for all of them through the API before a browser opens the
// page, so a picture never catches the log half written.
//
// Environment: FILEX_BIN, SHOTS_OUT, SHOTS_KEEP (see apps.mjs).

import { mkdirSync } from 'node:fs';
import { chromium } from '@playwright/test';
import { bootInstance, client, layoutProblems, log, mustSay, newContext, setLanguage, shot, shootWhole, signIn, sleep } from './scene.mjs';

const SET = 'fileactivity';
const ADMIN = { email: 'demo@demo.com', password: 'demo-shots' };
const DENIZ = { email: 'deniz@example.com', password: 'deniz-shots-2026', display_name: 'Deniz Kaya' };
/** Every operation the scene makes, as the log says it: `action path protocol`. */
const EXPECTED = [
  'mkdir /Reports web',
  'create /Reports/q3-forecast.csv web',
  'create /Reports/draft.txt web',
  'rename /Reports/draft.txt web',
  'create /Reports/budget-2027.csv web',
  'download /Reports/q3-forecast.csv api',
  'create /Reports/standup.txt webdav',
  'trash /Reports/budget-2027.csv web',
];

async function upload(api, dest, name, text) {
  const form = new FormData();
  form.append('path', dest);
  form.append('file[]', new Blob([text]), name);
  const res = await api.call('/api/files/manager?action=upload', { method: 'POST', body: form });
  if (!res.ok) throw new Error(`upload of ${name}: ${res.status} ${(await res.text()).slice(0, 300)}`);
}

async function openPage(page, url) {
  await page.goto(`${url}/admin/file-activity`);
  await page.locator('[data-table-id="admin.file-activity"] [role="row"]').filter({ hasText: '/Reports/standup.txt' }).first().waitFor({ timeout: 20_000 });
  await page.mouse.move(4, 4);
  await sleep(500);
}

async function main() {
  const inst = await bootInstance({ name: SET, admin: ADMIN, env: { FILEX_UPDATE_CHECK: '0', FILEX_DAV: '1' } });
  const browser = await chromium.launch();
  try {
    const admin = client(inst.url);
    await admin.login(ADMIN.email, ADMIN.password);
    await admin.patch('/api/auth/profile', { locale: 'en', display_name: 'Dana Reyes' });

    const root = inst.storageRoot('team');
    if (!inst.container) mkdirSync(root, { recursive: true });
    await admin.post('/api/admin/storages', {
      name: 'Team',
      driver: 'local',
      mount_path: root,
      config: { path: root },
      sync_mode: 'ondemand',
      sync_interval_s: 0,
      enabled: true,
      read_only: false,
      rbac_enabled: false,
    });
    await admin.post('/api/admin/users', { ...DENIZ, role: 'admin', locale: 'en' });
    const deniz = client(inst.url);
    await deniz.login(DENIZ.email, DENIZ.password);

    // ── the operations, one after another: the log's order is theirs ────────
    await admin.post('/api/files/manager?action=newfolder', { path: 'Team://', name: 'Reports' });
    await upload(admin, 'Team://Reports', 'q3-forecast.csv', 'region,quarter,revenue\nnorth,Q3,412000\nsouth,Q3,388500\n');
    await upload(admin, 'Team://Reports', 'draft.txt', 'Agenda: the Q3 numbers, the 2027 budget, hiring.\n');
    await admin.post('/api/files/manager?action=rename', { path: 'Team://Reports', item: 'Team://Reports/draft.txt', name: 'meeting-notes.txt' });
    await upload(deniz, 'Team://Reports', 'budget-2027.csv', 'team,budget\ndesign,120000\nsales,240000\n');

    const backup = await admin.post('/api/tokens', { label: 'nightly-backup', scopes: 'read,write' });
    const got = await fetch(`${inst.url}/api/ai/download?path=${encodeURIComponent('Team://Reports/q3-forecast.csv')}`, {
      headers: { Authorization: `Bearer ${backup.token}` },
    });
    if (got.status !== 200) throw new Error(`the API key's download: ${got.status}`);
    await got.arrayBuffer();

    const laptop = await deniz.post('/api/tokens', { label: 'laptop', scopes: 'read,write' });
    const dav = await fetch(`${inst.url}/dav/Team/Reports/standup.txt`, {
      method: 'PUT',
      body: 'Standup, Tuesday: the forecast is in Reports.\n',
      headers: { Authorization: 'Basic ' + Buffer.from(`${DENIZ.email}:${laptop.token}`).toString('base64') },
    });
    if (![201, 204].includes(dav.status)) throw new Error(`the WebDAV write: ${dav.status} ${(await dav.text()).slice(0, 300)}`);

    await deniz.post('/api/files/manager?action=delete', { path: 'Team://Reports', items: [{ path: 'Team://Reports/budget-2027.csv' }] });
    await admin.post('/api/notifications/read-all', {});

    // The rows are written off the request path: wait for every one.
    let said = [];
    for (let i = 0; i < 40; i++) {
      const body = await admin.json('/api/admin/file-activity?page_size=50');
      said = (body.items ?? []).map((r) => `${r.action} ${r.path} ${r.protocol}`);
      if (EXPECTED.every((e) => said.includes(e))) break;
      await sleep(500);
    }
    const missing = EXPECTED.filter((e) => !said.includes(e));
    if (missing.length) throw new Error(`the log does not hold every operation:\n  missing ${missing.join('\n  missing ')}\n  it holds ${said.join(' | ')}`);
    const twice = EXPECTED.filter((e) => said.filter((s) => s === e).length > 1);
    if (twice.length) throw new Error(`an operation is in the log twice: ${twice.join(', ')}`);
    log(`the log holds the ${EXPECTED.length} operations, each once`);

    // ── measure: both languages ─────────────────────────────────────────────
    const ctx = await newContext(browser, { width: 1440, height: 900 });
    const page = await ctx.newPage();
    await signIn(page, inst.url, ADMIN);
    const problems = [];
    for (const locale of ['en', 'tr']) {
      await setLanguage(admin, page, locale);
      await openPage(page, inst.url);
      for (const x of await layoutProblems(page)) problems.push(`${locale} 1440px: ${x}`);
    }
    if (problems.length) throw new Error(`layout problems:\n  ${problems.join('\n  ')}`);
    log('the page fits at 1440 px, in English and Turkish');

    // ── 1. the log ──────────────────────────────────────────────────────────
    await setLanguage(admin, page, 'en');
    await page.setViewportSize({ width: 1440, height: 760 });
    await openPage(page, inst.url);
    await mustSay(page.locator('main'), 'the page', ['File activity', 'Export CSV', 'WebDAV', 'API key', 'token:nightly-backup', 'folder created', 'renamed', 'moved to trash', 'downloaded']);
    await shot(page, SET, 'file-activity-1440.png');

    // ── 2. one row opened ───────────────────────────────────────────────────
    await page.locator('[data-table-id="admin.file-activity"] [role="row"]').filter({ hasText: '/Reports/standup.txt' }).first().click();
    const detail = page.getByTestId('file-activity-detail');
    await detail.waitFor({ state: 'visible', timeout: 10_000 });
    await mustSay(detail, 'the row', ['Deniz Kaya', 'token:laptop', 'WebDAV', '/Reports/standup.txt', 'Team']);
    await sleep(400);
    // The dialog focuses its close button; a picture of it would carry the focus ring.
    await page.evaluate(() => document.activeElement?.blur());
    await shootWhole(page, page.locator('dialog[open] [role="dialog"]'), SET, 'file-activity-detail-1440.png', { restore: { width: 1440, height: 760 } });
    await page.keyboard.press('Escape');
    await ctx.close();

    // ── 3. Turkish, dark ────────────────────────────────────────────────────
    const dark = await newContext(browser, { scheme: 'dark', width: 1440, height: 760 });
    const dpage = await dark.newPage();
    await signIn(dpage, inst.url, ADMIN);
    await setLanguage(admin, dpage, 'tr');
    await openPage(dpage, inst.url);
    await mustSay(dpage.locator('main'), 'the Turkish page', ['Dosya etkinliği', 'WebDAV']);
    await shot(dpage, SET, 'file-activity-dark-tr-1440.png');
    await setLanguage(admin, dpage, 'en');
    await dark.close();
    log('the log, a row opened, the page in Turkish and dark');
  } finally {
    await browser.close();
    await inst.stop();
  }
}

main().catch((err) => {
  console.error('✗', err.stack ?? err.message);
  process.exit(1);
});
