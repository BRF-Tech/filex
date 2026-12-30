// Rules and scheduled jobs (docs/RULES.md):
//
//   node e2e/shots/rules.mjs     (from the repo root; `pnpm shots` runs it)
//
// Writes e2e/.artifacts/shots/capture/rules/ (or SHOTS_OUT):
//
//   rules-list-1440.png      User settings → Rules: a person's own rules, one
//                            of them waiting for an administrator
//   rules-preview-1440.png   a new rule's preview: which files it fits now,
//                            before it can be saved
//   rules-admin-1440.png     Admin → Rules: everybody's, and what each did
//
// The rules, the files and the preview are the server's own.
//
// Environment: FILEX_BIN, SHOTS_OUT, SHOTS_KEEP (see apps.mjs).

import { mkdirSync } from 'node:fs';
import { chromium } from '@playwright/test';
import { bootInstance, client, log, mustSay, newContext, setLanguage, shot, shootWhole, signIn, sleep } from './scene.mjs';

const SET = 'rules';
const ADMIN = { email: 'demo@demo.com', password: 'demo-shots' };
const DENIZ = { email: 'deniz@example.com', password: 'deniz-shots-2026', display_name: 'Deniz Kaya' };
const INVOICES = ['invoice-1042.pdf', 'invoice-1043.pdf', 'invoice-1044.pdf', 'invoice-harbour-hall.pdf'];
const at = (type, folder, more = {}) => ({ type, folder, subfolders: false, time_zone: 'UTC', ...more });
const RULES = [
  { name: 'Invoices to Accounting', trigger: at('arrive', 'Team://Inbox'), conditions: { name: 'invoice*', extensions: ['pdf'] }, actions: [{ type: 'tag', tags: [{ name: 'invoice', kind: 'team' }] }, { type: 'move', folder: 'Team://Accounting' }] },
  { name: 'Tell me about customer files', trigger: at('arrive', 'Team://From customers'), conditions: {}, actions: [{ type: 'notify' }] },
  { name: 'Copy the reports every Friday', trigger: at('schedule', 'Team://Reports', { every: 'week', weekday: 5, at: '18:00' }), conditions: { extensions: ['csv'] }, actions: [{ type: 'copy', folder: 'Team://Archive' }] },
  { name: 'Clear old exports', trigger: at('schedule', 'Team://Exports', { every: 'day', at: '03:00' }), conditions: { older_than_days: 90 }, actions: [{ type: 'trash' }] },
];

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
    await admin.post('/api/admin/users', { ...DENIZ, role: 'user', locale: 'en' });
    const deniz = client(inst.url);
    await deniz.login(DENIZ.email, DENIZ.password);
    for (const name of ['Inbox', 'Accounting', 'From customers', 'Reports', 'Archive', 'Exports']) {
      await deniz.post('/api/files/manager?action=newfolder', { path: 'Team://', name });
    }
    for (const r of RULES) await deniz.post('/api/files/rules', r);
    for (const [i, name] of INVOICES.entries()) await upload(deniz, 'Team://Inbox', name, `%PDF-1.4\n${'invoice line\n'.repeat(900 + i * 420)}`);
    await upload(deniz, 'Team://Inbox', 'meeting-notes.md', 'not an invoice\n');

    // The first rule takes a file once it has stayed the same for half a
    // minute: the pictures show a rule that did something.
    let rows = [];
    for (let i = 0; i < 150; i++) {
      rows = (await deniz.json('/api/files/rules')).rules;
      if (rows.find((r) => r.name === RULES[0].name)?.files === INVOICES.length) break;
      await sleep(1000);
    }
    const done = rows.find((r) => r.name === RULES[0].name);
    if (done?.files !== INVOICES.length) throw new Error(`the rule took ${done?.files} of ${INVOICES.length} files`);
    for (const who of [admin, deniz]) await who.post('/api/notifications/read-all', {});
    // What the preview of the new rule finds.
    for (const [i, name] of INVOICES.entries()) await upload(deniz, 'Team://Reports', name.replace('invoice', 'receipt'), `%PDF-1.4\n${'receipt line\n'.repeat(700 + i * 510)}`);
    await upload(deniz, 'Team://Reports', 'q3-forecast.csv', 'region,revenue\nnorth,412000\n');

    // ── a person's own rules ────────────────────────────────────────────────
    const ctx = await newContext(browser, { width: 1440, height: 900 });
    const page = await ctx.newPage();
    await signIn(page, inst.url, DENIZ);
    await setLanguage(deniz, page, 'en');
    await page.goto(`${inst.url}/drive/explore?settings=rules`);
    const panel = page.getByTestId('rules-panel');
    await panel.getByTestId(`rules-open-${done.id}`).waitFor({ timeout: 20_000 });
    await page.mouse.move(4, 4);
    await sleep(700);
    await mustSay(panel, 'the list', RULES.map((r) => r.name));
    await page.evaluate(() => document.activeElement?.blur());
    await shot(page, SET, 'rules-list-1440.png');

    // ── a new rule and its preview ──────────────────────────────────────────
    await page.goto(`${inst.url}/drive/explore?storage=Team`);
    await page.getByTestId('sidenav-storage-Team').click();
    const folder = page.locator('.fe__body [data-fe-path="Team://Reports"]').first();
    await folder.waitFor({ timeout: 20_000 });
    await sleep(700);
    await folder.click({ button: 'right' });
    await sleep(500);
    await page.getByRole('menuitem', { name: /^Rules/ }).click();
    await panel.getByTestId('rules-name').fill('Receipts');
    await panel.getByTestId('rules-extensions').fill('pdf');
    await panel.getByTestId('rules-action-type-0').click();
    await page.getByTestId('rules-action-type-0-option-tag').click();
    await panel.getByTestId('rules-tags-0').fill('receipt');
    await panel.getByTestId('rules-preview').click();
    await panel.getByTestId('rules-total').waitFor({ timeout: 20_000 });
    await mustSay(panel, 'the preview', ['receipt-1042.pdf']);
    await page.mouse.move(4, 4);
    await page.evaluate(() => document.activeElement?.blur());
    await sleep(500);
    await shootWhole(page, page.locator('[role="dialog"]').filter({ has: panel }), SET, 'rules-preview-1440.png', { restore: { width: 1440, height: 900 } });
    await ctx.close();

    // ── everybody's, for an administrator ───────────────────────────────────
    const actx = await newContext(browser, { width: 1440, height: 760 });
    const apage = await actx.newPage();
    await signIn(apage, inst.url, ADMIN);
    await setLanguage(admin, apage, 'en');
    await apage.goto(`${inst.url}/admin/rules`);
    await apage.getByTestId(`rules-open-${done.id}`).waitFor({ timeout: 20_000 });
    await apage.mouse.move(4, 4);
    await sleep(700);
    await mustSay(apage.locator('main'), 'the page', ['Deniz Kaya', 'Clear old exports']);
    await shot(apage, SET, 'rules-admin-1440.png');
    await actx.close();
    log('the list, the preview, the administrator’s page');
  } finally {
    await browser.close();
    await inst.stop();
  }
}

main().catch((err) => {
  console.error('✗', err.stack ?? err.message);
  process.exit(1);
});
