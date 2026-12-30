// Work without the server that outlives the app: a new folder, a file added, a
// rename, a move and a deletion while the server is away, in Turkish names;
// the app is killed, started again without the server, and only then is the
// server back. Then the same with the sync paused, which has to wait for
// "Resume". offline-e2e.mjs is about the window; this is about what is kept,
// on each system: file names and the trash are the system's.
//
//   FILEX_SERVER (http://) / FILEX_EMAIL / FILEX_PASSWORD / FILEX_STORAGE, as
//   for the other scripts here.

import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

import { DIRECT, hangUp, line } from './lib/relay.mjs';
// Not a static import: see lib/relay.mjs.
const { DESKTOP, STORAGE, _electron, arrived, check, emptyHome, finish, signIn, sleep } = await import('./lib/harness.mjs');

const RUN = `kill-${Date.now()}`;
const REMOTE = `${STORAGE}://${RUN}`;
const WIN = process.platform === 'win32';
const MAC = process.platform === 'darwin';
const nfc = (s) => s.normalize('NFC');

const until = async (fn, ms = 60_000) => {
  for (const end = Date.now() + ms; ;) {
    const got = await Promise.resolve().then(fn).catch(() => null);
    if (got || Date.now() > end) return got;
    await sleep(500);
  }
};

const home = emptyHome('fx-ok-home-');
const profile = fs.mkdtempSync(path.join(os.tmpdir(), 'fx-ok-profile-'));
const root = fs.mkdtempSync(path.join(os.tmpdir(), 'fx-ok-kept-'));
// FILEX_SYNC_DIR: on a Mac the app asks the system for the home folder, which
// takes no notice of HOME, and the engine goes by HOME.
const env = { ...process.env, HOME: home, USERPROFILE: home, FILEX_SYNC_DIR: path.join(home, '.filex', 'sync'), FILEX_NO_BROWSER: '1', FILEX_NO_UPDATE: '1', FILEX_TEST_PICK_DIR: root, FILEX_TEST_NO_OPEN: '1' };
const packaged = process.env.FILEX_APP_BINARY;
const launch = () => {
  const common = [`--user-data-dir=${profile}`, '--lang=en-US'];
  return _electron.launch({ ...(packaged ? { executablePath: packaged, args: common } : { args: [DESKTOP, ...common], cwd: DESKTOP }), env });
};

// What lies in the trash under this name, wherever the system keeps it. null:
// this system does not say (macOS lets no program read it without a grant).
const inTrash = (name) => {
  if (WIN) {
    const said = execFileSync('powershell.exe', ['-NoProfile', '-Command',
      '[Console]::OutputEncoding=[Text.Encoding]::UTF8; (New-Object -ComObject Shell.Application).Namespace(10).Items() | ForEach-Object { $_.ExtendedProperty("System.ItemNameDisplay") + "|" + $_.Name }'], { encoding: 'utf8' });
    return nfc(said).includes(nfc(path.parse(name).name));
  }
  const dirs = MAC ? [path.join(os.userInfo().homedir, '.Trash'), path.join(home, '.Trash')] : [path.join(home, '.local/share/Trash/files'), path.join(process.env.XDG_DATA_HOME || '/nonexistent', 'Trash/files')];
  let read = false;
  for (const d of dirs) {
    try {
      const names = fs.readdirSync(d);
      read = true;
      if (names.some((n) => nfc(n).startsWith(nfc(path.parse(name).name)))) return true;
    } catch { /* not there, or not ours to read */ }
  }
  return read ? false : null;
};

let app = await launch();
try {
  let { win, adminToken } = await signIn(app, { label: 'offline-kill' });
  const direct = (p, init = {}) => fetch(DIRECT + p, { ...init, headers: { Authorization: `Bearer ${adminToken}`, ...(init.headers ?? {}) } });
  const json = (body) => ({ method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  const there = async (dir) => {
    const r = await (await direct(`/api/files/manager?action=index&path=${encodeURIComponent(`${REMOTE}/iş${dir}`)}`)).json();
    return Object.fromEntries((r.files ?? []).map((f) => [nfc(f.basename), f.id]));
  };
  const text = async (rel) => (await direct(`/api/files/manager?action=download&path=${encodeURIComponent(`${REMOTE}/iş/${rel}`)}`)).text();

  for (const [parent, name] of [[`${STORAGE}://`, RUN], [REMOTE, 'iş'], [`${REMOTE}/iş`, 'Arşiv']]) {
    const mk = await direct('/api/files/manager?action=newfolder', json({ path: parent, name }));
    if (!mk.ok) throw new Error(`seeding ${name} failed (${mk.status})`);
  }
  const seeds = ['İlk ğüş.txt', 'taşı İı.txt', 'silinecek ğş.txt', 'dur İ.txt', 'dur sil ş.txt'];
  for (const n of seeds) {
    const r = await direct('/api/files/save-text', json({ path: `${REMOTE}/iş/${n}`, content: `first ${n}` }));
    if (!r.ok) throw new Error(`seeding ${n} failed (${r.status})`);
  }

  const acc = await win.evaluate(async () => (await window.filexApp.getState()).accounts[0].id);
  await win.evaluate(([a, r]) => window.filexApp.syncKeep(a, r), [acc, `${REMOTE}/iş`]);
  const find = () => fs.readdirSync(root, { recursive: true }).map(String).find((f) => nfc(path.basename(f)) === nfc(seeds[0]));
  check('the folder is kept here', Boolean(await until(find, 90_000)));
  const local = path.dirname(path.join(root, find()));
  const here = (dir = '') => fs.readdirSync(path.join(local, dir)).map(nfc);
  check('with every file, under its name', Boolean(await until(() => seeds.every((n) => here().includes(nfc(n))))), here().join(', '));
  await sleep(5000);
  const ids = await there('');

  const does = (op, file) => win.evaluate(([a, o, f]) => window.filexApp.offlineDo(a, o, f), [acc, op, file]);
  const at = (rel) => `${REMOTE}/iş/${rel}`;
  const waits = async () => (await win.evaluate((a) => window.filexApp.offlinePending(a, true), acc)).items;
  const again = async () => {
    app = await launch();
    win = await arrived(await app.firstWindow(), /^app:\/\/filex/);
  };
  const kill = async () => {
    const p = app.process();
    const over = new Promise((r) => p.once('exit', r));
    // Not `p`: on Windows Playwright starts the app through cmd.exe.
    process.kill(await app.evaluate(() => process.pid), 'SIGKILL');
    await over;
    await sleep(2000);
  };

  // ── five changes without the server ──
  line(false);
  await win.reload({ waitUntil: 'domcontentloaded' });
  check('the window knows that the server is away', Boolean(await until(() => win.locator('[data-testid="offline-banner"]').isVisible(), 60_000)));
  const outside = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'fx-ok-add-')), 'Ek şağ İı.txt');
  fs.writeFileSync(outside, 'added without the server');
  // `offlineDo` takes a File, whose path only the preload reads: an input of
  // the page is how a script gets one.
  const add = async (op, file) => {
    await win.evaluate(() => { const i = document.createElement('input'); i.type = 'file'; i.id = 'fx-ok-file'; document.body.append(i); });
    await win.locator('#fx-ok-file').setInputFiles(file);
    return win.evaluate(([a, o]) => { const i = document.querySelector('#fx-ok-file'); const f = i.files[0]; const p = window.filexApp.offlineDo(a, o, f); i.remove(); return p; }, [acc, op]);
  };
  const said = {
    mkdir: await does({ op: 'mkdir', path: at('Yeni klasör ğşİ') }),
    add: await add({ op: 'add', path: at('Ek şağ İı.txt') }, outside),
    rename: await does({ op: 'move', path: at(seeds[0]), to: at('Sonra ğüşİ.txt') }),
    move: await does({ op: 'move', path: at(seeds[1]), to: at(`Arşiv/${seeds[1]}`) }),
    remove: await does({ op: 'remove', path: at(seeds[2]) }),
  };
  for (const [what, r] of Object.entries(said)) check(`without the server: ${what}`, r?.ok === true, JSON.stringify(r));
  const five = () => {
    const h = here();
    return h.includes(nfc('Yeni klasör ğşİ')) && h.includes(nfc('Ek şağ İı.txt')) && h.includes(nfc('Sonra ğüşİ.txt')) && here('Arşiv').includes(nfc(seeds[1])) && ![seeds[0], seeds[1], seeds[2]].some((n) => h.includes(nfc(n)));
  };
  check('all five are on the disk', five(), here().join(', '));
  const binned = inTrash(seeds[2]);
  if (binned === null) console.log('(this system does not let the trash be read)');
  else check('the deleted file is in the trash of this computer', binned);
  check('five wait', (await waits()).length === 5, JSON.stringify(await waits()));

  // ── killed, and started again while the server is still away ──
  await kill();
  await again();
  check('after a kill, and still without the server, five wait', Boolean(await until(async () => (await waits()).length === 5, 60_000)), JSON.stringify(await waits()));
  check('and the disk is as it was', five(), here().join(', '));
  const now = await there('');
  check('the server has none of it', seeds.every((n) => now[nfc(n)] === ids[nfc(n)]), JSON.stringify(now));
  line(true);
  check('the server back: the renamed file is the same file', Boolean(await until(async () => (await there(''))[nfc('Sonra ğüşİ.txt')] === ids[nfc(seeds[0])], 150_000)), JSON.stringify(await there('')));
  check('and the moved one', Boolean(await until(async () => (await there('/Arşiv'))[nfc(seeds[1])] === ids[nfc(seeds[1])])), JSON.stringify(await there('/Arşiv')));
  check('the folder and the added file are there, the deleted one is not', Boolean(await until(async () => {
    const t = await there('');
    return t[nfc('Yeni klasör ğşİ')] && t[nfc('Ek şağ İı.txt')] && !t[nfc(seeds[2])] && !t[nfc(seeds[0])];
  })), JSON.stringify(await there('')));
  check('with what was in it', (await text('Ek şağ İı.txt')) === 'added without the server');
  check('nothing waits any more', Boolean(await until(async () => (await waits()).length === 0)), JSON.stringify(await waits()));
  check('and nothing was made twice', here().length === new Set(here()).size && !here().some((n) => / \(2\)|server copy/.test(n)), here().join(', '));

  // ── paused ──
  await win.evaluate(() => window.filexApp.setSettings({ syncPaused: true }));
  await sleep(2000);
  const paused = [
    await does({ op: 'move', path: at(seeds[3]), to: at('durdu ğ.txt') }),
    await does({ op: 'remove', path: at(seeds[4]) }),
    await does({ op: 'mkdir', path: at('Duraklatılmış İş') }),
  ];
  check('paused, the changes are taken', paused.every((r) => r?.ok), JSON.stringify(paused));
  await sleep(20_000);
  const held = await there('');
  check('and are not sent', held[nfc(seeds[3])] === ids[nfc(seeds[3])] && Boolean(held[nfc(seeds[4])]) && !held[nfc('Duraklatılmış İş')], JSON.stringify(held));
  check('the list has all three, and says that it is paused', (await waits()).length === 3 && (await win.evaluate((a) => window.filexApp.offlinePending(a, true), acc)).paused === true, JSON.stringify(await waits()));
  await kill();
  await again();
  await sleep(10_000);
  check('killed and started again, it is still paused and still waits', (await waits()).length === 3 && !(await there(''))[nfc('Duraklatılmış İş')], JSON.stringify(await waits()));
  await win.evaluate(() => window.filexApp.setSettings({ syncPaused: false }));
  check('resumed, all three are sent', Boolean(await until(async () => {
    const t = await there('');
    return t[nfc('durdu ğ.txt')] === ids[nfc(seeds[3])] && !t[nfc(seeds[4])] && t[nfc('Duraklatılmış İş')];
  }, 120_000)), JSON.stringify(await there('')));
} catch (err) {
  check('the run', false, String(err?.stack ?? err));
} finally {
  await app.close().catch(() => {});
  hangUp();
}
if (process.env.FILEX_E2E_KEEP_LOG) fs.copyFileSync(path.join(profile, 'logs', 'filex-desktop.log'), process.env.FILEX_E2E_KEEP_LOG);
finish();
