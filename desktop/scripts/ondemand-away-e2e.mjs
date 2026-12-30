// Files On-Demand without the server (Windows 11): the window lists the folder
// that File Explorer shows, what is changed meanwhile is marked as waiting and
// not as synced, and it goes to the server when that is back. The same with
// sync paused and the server there.
//
//   FILEX_SERVER (http://) / FILEX_EMAIL / FILEX_PASSWORD / FILEX_STORAGE, as
//   for the other scripts here. FILEX_SHOTS_DIR saves screenshots.

import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

import { DIRECT, hangUp, line } from './lib/relay.mjs';
// Not a static import: see lib/relay.mjs.
const { DESKTOP, STORAGE, check, finish, launchApp, rowEvent, signIn, skipTour, sleep } = await import('./lib/harness.mjs');

const RUN = `ondemand-${Date.now()}`;
const REMOTE = `${STORAGE}://${RUN}`;
const SHOTS = process.env.FILEX_SHOTS_DIR || '';
// Not the temporary folder: Windows refuses a cloud folder in some of them.
const ROOT = fs.mkdtempSync(path.join(process.env.FILEX_ONDEMAND_ROOT || os.homedir(), 'filex-od-'));

async function until(what, ms = 90_000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(500)) if (await what()) return true;
  return false;
}

const { app, home } = await launchApp({ env: { FILEX_TEST_NO_OPEN: '1' } });
await app.evaluate(({ dialog }, root) => {
  dialog.showOpenDialog = async () => ({ canceled: false, filePaths: [root] });
  dialog.showMessageBox = async () => ({ response: 0, checkboxChecked: false });
}, ROOT);
const { win, adminToken } = await signIn(app);
await skipTour(win).catch(() => {});
const direct = (p, init = {}) => fetch(DIRECT + p, { ...init, headers: { Authorization: `Bearer ${adminToken}`, ...(init.headers ?? {}) } });

const mk = await direct('/api/files/manager?action=newfolder', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ path: `${STORAGE}://`, name: RUN }) });
if (!mk.ok) throw new Error(`seeding ${RUN} failed (${mk.status})`);
for (const name of ['opened.txt', 'other.txt', 'far.txt']) {
  const form = new FormData();
  form.append('path', `${REMOTE}/`);
  form.append('file[]', new Blob([`first ${name}`], { type: 'text/plain' }), name);
  const up = await direct('/api/files/manager?action=upload', { method: 'POST', body: form });
  if (!up.ok) throw new Error(`seeding ${name} failed (${up.status})`);
}
const onServer = async (name) => {
  const r = await direct(`/api/files/manager?action=download&path=${encodeURIComponent(`${REMOTE}/${name}`)}`);
  return r.ok ? r.text() : null;
};

await win.evaluate(() => window.filexApp.onDemandOn());
const pairsFile = path.join(home, '.filex', 'sync', 'pairs.json');
check('Files On-Demand is on', await until(() => fs.existsSync(pairsFile) && /on_demand/.test(fs.readFileSync(pairsFile, 'utf8'))));
const listed = JSON.parse(fs.readFileSync(pairsFile, 'utf8'));
const pair = (Array.isArray(listed) ? listed : listed.pairs).find((p) => p.on_demand);
const DIR = path.join(pair.local, STORAGE, RUN);
// Another program: this one would wait in its own call for the engine.
const program = (code, file, text = '') => {
  const r = spawnSync('powershell', ['-NoProfile', '-Command', code], { encoding: 'utf8', timeout: 90_000, env: { ...process.env, A: file, B: text } });
  if (r.status !== 0) throw new Error(`${code}: ${r.stderr}`);
  return r.stdout.trim();
};
const read = (name) => program('Get-Content -Raw -LiteralPath $env:A', path.join(DIR, name));
const write = (name, text) => program('Set-Content -NoNewline -LiteralPath $env:A -Value $env:B', path.join(DIR, name), text);

const has = (name) => win.evaluate((n) => [...document.querySelectorAll('.fe-list__name, .fe-grid__label')].some((e) => e.getAttribute('title') === n), name);
// The row's own badge: from the name outwards, to the first that has one.
const mark = (name) => win.evaluate((n) => {
  for (const e of document.querySelectorAll('.fe-list__name, .fe-grid__label')) {
    if (e.getAttribute('title') !== n) continue;
    for (let row = e; row; row = row.parentElement) {
      const all = row.querySelectorAll('.fe-keepbadge');
      if (all.length) return all.length === 1 ? all[0].className.split('--')[1] : `${all.length} badges`;
    }
  }
  return null;
}, name);
// What the host answers, for a check that fails
const CLI = path.join(DESKTOP, 'build', 'bin', 'filex.exe');
const engine = () => { const r = spawnSync(CLI, ['sync', 'pending', '--json'], { encoding: 'utf8', timeout: 60_000, env: { ...process.env, USERPROFILE: home, HOME: home, FILEX_SYNC_DIR: path.join(home, '.filex', 'sync') } }); return `${r.stdout} ${r.stderr}`.slice(0, 600); };
const waits = async (all) => `engine ${engine()} window ${JSON.stringify(await win.evaluate(async (a) => window.filexApp.offlinePending((await window.filexApp.getState()).accounts[0].id, a), all).catch((e) => String(e))).slice(0, 600)}`;
const openRow = async (name) => { await sleep(600); return rowEvent(win, name, ['dblclick']); };
const shot = async (name) => { if (SHOTS) { fs.mkdirSync(SHOTS, { recursive: true }); await win.screenshot({ path: path.join(SHOTS, `${name}.png`) }); } };
const goIn = async () => {
  await until(async () => {
    if (await has('opened.txt')) return true;
    if (await has(RUN)) await openRow(RUN);
    else if (await has(STORAGE)) await openRow(STORAGE);
    await sleep(1500);
    return has('opened.txt');
  }, 60_000);
  return has('opened.txt');
};

check('the folder is in File Explorer', await until(() => { try { return fs.readdirSync(DIR).includes('opened.txt'); } catch { return false; } }));
check('a file downloads when it is opened', read('opened.txt') === 'first opened.txt' && read('other.txt') === 'first other.txt');

// ── sync paused, the server there ──
check('the window lists the folder', await goIn());
check('what is on the server has its mark', await until(async () => !['waiting', null].includes(await mark('opened.txt')), 60_000), String(await mark('opened.txt')));
await win.evaluate(() => window.filexApp.setSettings({ syncPaused: true }));
await sleep(3000);
write('other.txt', 'changed while paused');
check('paused: the changed file is marked as waiting', await until(async () => (await mark('other.txt')) === 'waiting', 60_000), `${await mark('other.txt')} ${await waits(false)}`);
check('paused: the one beside it is not', (await mark('opened.txt')) !== 'waiting', String(await mark('opened.txt')));
await shot('ondemand-paused');
await win.evaluate(() => window.filexApp.setSettings({ syncPaused: false }));
check('resumed: it is on the server', await until(async () => (await onServer('other.txt')) === 'changed while paused'));
check('resumed: the mark goes', await until(async () => (await mark('other.txt')) !== 'waiting', 60_000), String(await mark('other.txt')));

// ── the server goes away, and the window is opened anew ──
line(false);
await win.reload({ waitUntil: 'domcontentloaded' });
check('the window opens on the explorer', await until(() => win.evaluate(() => !!document.querySelector('filex-explorer')), 40_000));
await skipTour(win).catch(() => {});
check('without the server the On-Demand folder is listed', await goIn());
check('and says that the server is away', await until(() => win.locator('[data-testid="offline-banner"]').isVisible(), 20_000));
write('opened.txt', 'changed without the server');
check('without the server: the changed file is marked as waiting', await until(async () => (await mark('opened.txt')) === 'waiting', 60_000), `${await mark('opened.txt')} ${await waits(true)}`);
await shot('ondemand-away');
check('the server does not have it yet', (await onServer('opened.txt')) === 'first opened.txt');

line(true);
check('back online, it is on the server', await until(async () => (await onServer('opened.txt')) === 'changed without the server', 150_000), String(await onServer('opened.txt')));
await until(async () => (await has('opened.txt')) || goIn(), 60_000);
check('and the mark goes', await until(async () => (await mark('opened.txt')) !== 'waiting', 60_000), String(await mark('opened.txt')));

await win.evaluate((id) => window.filexApp.removeSync(id), pair.id).catch(() => {});
await sleep(3000);
await app.close().catch(() => {});
hangUp();
finish();
