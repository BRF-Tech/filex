// "Mount as a drive" from the app itself, on whatever system this runs:
// Windows (SMB, WebDAV or WinFsp), macOS and Linux. drive-e2e.mjs looks deeper
// and needs Linux; this one is what changes from system to system.
//
//   - attached from Settings, on the letter that was chosen (Windows);
//   - the tray's line and tooltip while files are on their way;
//   - an encrypted folder opened with its password;
//   - the app started again: the drive is back, on its letter, and on another
//     one when something else has taken it;
//   - the network gone and back, also when the app starts without it;
//   - the drive's process killed during uploads: what did not arrive is listed,
//     and Upload, Upload as a copy, Save here and Delete each do what they say;
//   - the sign-in taken back on the server, and signing in again;
//   - quitting during an upload.
//
// The app reaches the server through a relay of this script, which can be slow
// or away. An empty filex instance whose storage folder this computer can read:
//   FILEX_SERVER=http://127.0.0.1:8899 FILEX_EMAIL=... FILEX_PASSWORD=... \
//   FILEX_STORAGE=docs FILEX_STORE_DIR=<its folder> \
//     node desktop/scripts/drive-os-e2e.mjs

import { execFile, execFileSync } from 'node:child_process';
import { createHash, randomBytes } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

import { DIRECT, hangUp, line, slow } from './lib/relay.mjs';
// Not a static import: see lib/relay.mjs.
const { DESKTOP, EMAIL, PASSWORD, REPO, STORAGE, _electron, arrived, check, completeSignIn, emptyHome, finish, signIn, sleep } = await import('./lib/harness.mjs');

const STORE = process.env.FILEX_STORE_DIR ?? '';
if (!fs.existsSync(STORE)) throw new Error('FILEX_STORE_DIR is not there');

const WIN = process.platform === 'win32';
const CLI = path.join(DESKTOP, 'build', 'bin', WIN ? 'filex.exe' : 'filex');
const FIXTURES = path.join(REPO, 'backend/internal/e2edecrypt/testdata/folders');
const CASE = 'v2-0.47.0';
const { password: FOLDER_PASSWORD, tree } = JSON.parse(fs.readFileSync(path.join(FIXTURES, 'secrets.json'), 'utf8')).cases[CASE];
const NAME = 'Şubat raporu ğİı.txt';

const until = async (fn, ms = 30_000) => {
  for (const end = Date.now() + ms; ;) {
    const got = await Promise.resolve().then(fn).catch(() => null);
    if (got || Date.now() > end) return got;
    await sleep(250);
  }
};
const read = (f) => { try { return fs.readFileSync(f, 'utf8'); } catch { return null; } };
// A name as a program typed it, whichever Unicode form the disk keeps.
const inStore = (name) => { const n = fs.readdirSync(STORE).find((x) => x.normalize('NFC') === name.normalize('NFC')); return n ? path.join(STORE, n) : path.join(STORE, name); };
const sum = (f) => { try { return createHash('sha256').update(fs.readFileSync(f)).digest('hex'); } catch { return ''; } };
// A file written by a program of its own: one that waits for the drive keeps a
// thread of its process, and this process has four, for Playwright as well.
const write = (to, body) => {
  const from = path.join(saved, `.${path.basename(to)}`);
  fs.writeFileSync(from, body);
  return new Promise((resolve) => execFile(process.execPath, ['-e', 'const fs = require("node:fs"); try { fs.writeFileSync(process.argv[2], fs.readFileSync(process.argv[1])) } catch (e) { process.stdout.write(e.code) }', from, to], (e, out) => { fs.rmSync(from); resolve(out || (e ? 'failed' : '')); }));
};
const sumOf = (b) => createHash('sha256').update(b).digest('hex');

fs.cpSync(path.join(FIXTURES, CASE), path.join(STORE, 'Gizli'), { recursive: true });
fs.writeFileSync(path.join(STORE, 'here.txt'), 'from the server');

const home = emptyHome('fx-dos-home-');
const profile = fs.mkdtempSync(path.join(os.tmpdir(), 'fx-dos-profile-'));
const saved = fs.mkdtempSync(path.join(os.tmpdir(), 'fx-dos-saved-'));
// FILEX_SYNC_DIR: on a Mac the app asks the system for the home folder, which
// takes no notice of HOME, and the engine goes by HOME.
const env = { ...process.env, HOME: home, USERPROFILE: home, FILEX_SYNC_DIR: path.join(home, '.filex', 'sync'), FILEX_NO_BROWSER: '1', FILEX_NO_UPDATE: '1', FILEX_TEST_DRIVE_CHOICE: '1', FILEX_TEST_PICK_DIR: saved };
const packaged = process.env.FILEX_APP_BINARY;
const launch = async () => {
  const common = [`--user-data-dir=${profile}`, '--lang=en-US'];
  const app = await _electron.launch({ ...(packaged ? { executablePath: packaged, args: common } : { args: [DESKTOP, ...common], cwd: DESKTOP }), env });
  // What the tray and the notifications say. The menu is the system's, and no
  // test can read it back from there.
  await app.evaluate(({ Tray, Notification }) => {
    const said = (globalThis.__said = { lines: [], tips: [], notes: [] });
    const { setContextMenu, setToolTip } = Tray.prototype;
    Tray.prototype.setContextMenu = function (m) { said.lines.push((m?.items ?? []).map((i) => i.label)); return setContextMenu.call(this, m); };
    Tray.prototype.setToolTip = function (t) { said.tips.push(t); return setToolTip.call(this, t); };
    const { show } = Notification.prototype;
    Notification.prototype.show = function () { said.notes.push(`${this.title} | ${this.body}`); return show.call(this); };
  });
  return app;
};
const said = (a) => a.evaluate(() => globalThis.__said);
const forgetSaid = (a) => a.evaluate(() => { for (const k of ['lines', 'tips', 'notes']) globalThis.__said[k].length = 0; });

let app = await launch();
try {
  let { win, adminToken } = await signIn(app, { label: 'drive-os-e2e' });
  // The files above were put into the folder past the server. A storage that is
  // read at intervals shows them after its next scan, so one is asked for.
  const admin = (at, init = {}) => fetch(`${DIRECT}/api/admin/storages${at}`, { ...init, headers: { Authorization: `Bearer ${adminToken}` } });
  const store = (await (await admin('')).json()).find((s) => s.name === STORAGE);
  const scan = await admin(`/${store?.id}/sync`, { method: 'POST' });
  if (!scan.ok) throw new Error(`scan of ${STORAGE}: ${scan.status}`);
  const acc = await win.evaluate(async () => (await window.filexApp.getState()).accounts[0].id);
  const state = () => win.evaluate(() => window.filexApp.driveState());
  const drive = async () => (await state()).drives[0];
  const attached = (ms = 90_000) => until(async () => { const d = await drive(); return d?.phase === 'attached' ? d : null; }, ms);
  const card = () => win.locator('[data-drive]').innerText().catch(() => '');
  const openSettings = () => win.evaluate(() => { if (!document.querySelector('#settings').classList.contains('open')) [...document.querySelectorAll('#rail .rail-btn')].at(-1)?.click(); });
  const again = async () => {
    app = await launch();
    win = await arrived(await app.firstWindow(), /^app:\/\/filex/);
  };
  const at = (d, name) => path.join(d.path, ...(fs.existsSync(path.join(d.path, STORAGE)) ? [STORAGE] : []), name);
  const reads = (d) => until(() => read(at(d, 'here.txt')) === 'from the server', 60_000);
  const gone = (d) => until(() => !fs.existsSync(at(d, 'here.txt')), 60_000);

  // ── attached from Settings ──
  await openSettings();
  await until(() => win.locator('#drive-mount').count());
  let letter = '';
  if (WIN) {
    const free = (await state()).letters;
    letter = free.includes('M:') ? 'M:' : free[0];
    await win.locator('#drive-letter').click();
    check('Settings offers the free letters', await win.locator('[data-drive-letter]').count() === free.length + 1 && !free.includes('C:'), free.join(' '));
    await win.locator(`[data-drive-letter="${letter}"]`).click();
  }
  await win.locator('#drive-mount').click();
  let d = await attached();
  check('the button attaches the drive', Boolean(d), JSON.stringify(d ?? await drive()));
  if (!d) throw new Error('no drive');
  console.log(`(${d.via} at ${d.path})`);
  if (WIN) check('on the letter that was chosen', d.path.toUpperCase().startsWith(letter), d.path);
  if (WIN) check('and it is offered no more', !(await state()).letters.includes(letter));
  check('a file of the server reads', Boolean(await reads(d)));
  fs.writeFileSync(at(d, NAME), 'written on the drive');
  check('a file written on it is on the server, under its name', Boolean(await until(() => read(inStore(NAME)) === 'written on the drive')), fs.readdirSync(STORE).join());

  // ── the tray while a file is on its way ──
  await forgetSaid(app);
  slow(2 << 20);
  const big = randomBytes(20 << 20);
  const writing = write(at(d, 'big.bin'), big);
  const menu = () => until(async () => (await said(app)).lines.some((l) => l.includes('uploading from the drive: 1')), 20_000);
  check('the tray has a line for it', Boolean(await menu()), JSON.stringify((await said(app)).lines.at(-1)));
  check('and its tooltip', (await said(app)).tips.some((t) => t.includes('uploading from the drive: 1')), JSON.stringify((await said(app)).tips));
  check('Settings says how far it is', Boolean(await until(async () => /Uploading: \d+%/.test(await card()), 10_000)), await card());
  check('the program is not told of an error', (await writing) === '', await writing);
  check('and it arrives whole', Boolean(await until(() => sum(inStore('big.bin')) === sumOf(big), 60_000)));
  slow(0);
  check('then the line goes', Boolean(await until(async () => { const l = (await said(app)).lines.at(-1); return l && !l.some((x) => x.includes('drive')); })), JSON.stringify((await said(app)).lines.at(-1)));

  // ── an encrypted folder ──
  const secret = path.join(path.dirname(at(d, 'here.txt')), 'Gizli', 'report.txt');
  check('an encrypted folder does not open', read(secret) === null);
  await until(() => win.locator('[data-drive-unlock]').count());
  const [ask] = await Promise.all([app.waitForEvent('window'), win.locator('[data-drive-unlock]').first().click()]);
  await arrived(ask, /unlock\.html/);
  const closed = ask.waitForEvent('close').catch(() => {});
  await ask.locator('#secret').fill(FOLDER_PASSWORD);
  await ask.locator('#open').click();
  await closed;
  check('and does with its password', Boolean(await until(() => sum(secret) === tree['report.txt'], 90_000)));

  // ── the app started again ──
  const was = d.path;
  await app.close();
  check('quitting takes the drive off', Boolean(await gone(d)));
  await again();
  d = await attached();
  check('it comes back with the app, in its place', d?.path === was, JSON.stringify(d ?? await drive()));
  check('and reads', Boolean(await reads(d)));
  check('its encrypted folder is locked again', read(path.join(path.dirname(at(d, 'here.txt')), 'Gizli', 'report.txt')) === null);
  if (WIN) {
    await app.close();
    await gone(d);
    const other = path.join(home, 'other');
    fs.mkdirSync(other);
    fs.writeFileSync(path.join(other, 'theirs.txt'), 'theirs');
    execFileSync('subst', [letter, other]);
    try {
      await again();
      d = await attached();
      check('its letter was taken: it comes back on another', Boolean(d) && !d.path.toUpperCase().startsWith(letter), JSON.stringify(d ?? await drive()));
      check('and what took it is as it was', read(`${letter}\\theirs.txt`) === 'theirs');
      check('that drive reads', Boolean(d && await reads(d)));
      await win.evaluate((a) => window.filexApp.driveUnmount(a), acc);
      await until(async () => !(await drive()));
      const no = (await win.evaluate(([a, l]) => window.filexApp.driveMount(a, undefined, l), [acc, letter])).drives[0];
      check('a taken letter that is asked for is refused, with a reason', no?.phase === 'failed' && Boolean(no.detail), JSON.stringify(no));
      check('and what is there is still there', read(`${letter}\\theirs.txt`) === 'theirs');
    } finally {
      execFileSync('subst', [letter, '/d']);
    }
    await win.evaluate(([a, l]) => window.filexApp.driveMount(a, undefined, l), [acc, letter]);
    d = await attached();
    check('free again, it is given', Boolean(d?.path.toUpperCase().startsWith(letter)), JSON.stringify(d ?? await drive()));
  }

  // ── the network goes, and comes back ──
  line(false);
  await sleep(2000);
  const before = Date.now();
  const lost = await write(at(d, 'away.txt'), 'while away');
  console.log(`(a save without the server: ${lost || 'no error'} after ${Date.now() - before} ms)`);
  await sleep(Math.max(0, 20_000 - (Date.now() - before)));
  line(true);
  check('the network gone and back: the drive reads', Boolean(await reads(d)));
  check('it is the same drive', (await drive())?.phase === 'attached' && (await drive())?.path === d.path);
  const kept = async () => (await drive())?.left.some((l) => l.name.endsWith('away.txt'));
  check('what was saved meanwhile was refused, arrived, or is listed', Boolean(lost) || Boolean(await until(async () => read(inStore('away.txt')) === 'while away' || await kept(), 60_000)), `${lost} ${JSON.stringify((await drive())?.left)}`);
  fs.writeFileSync(at(d, 'after.txt'), 'after');
  check('and it saves', Boolean(await until(() => read(inStore('after.txt')) === 'after')));
  await openSettings();
  for (const l of (await drive()).left) await win.evaluate(([i, x]) => window.filexApp.driveRecover(i, x, 'discard'), [d.id, l.id]);

  await app.close();
  await gone(d);
  line(false);
  await again();
  const down = await until(async () => { const one = await drive(); return one?.phase === 'failed' ? one : null; }, 60_000);
  check('started without the network, it says so and tries again', down?.problem === 'unreachable' && down.retrying === true, JSON.stringify(down));
  line(true);
  d = await attached(120_000);
  check('and comes up when it is back', Boolean(d) && Boolean(await reads(d)), JSON.stringify(await drive()));

  // ── killed during uploads ──
  await openSettings();
  await forgetSaid(app);
  slow(40_000);
  const names = ['up.bin', 'beside.bin', 'keep.bin', 'drop.bin'];
  fs.writeFileSync(path.join(STORE, 'beside.bin'), 'the version of the server');
  await until(() => read(at(d, 'beside.bin')) === 'the version of the server');
  const bodies = Object.fromEntries(names.map((n) => [n, randomBytes(12 << 20)]));
  const writes = names.map((n) => write(at(d, n), bodies[n]));
  const since = Date.now();
  let going = [];
  const all = await until(async () => {
    going = (await drive())?.uploads.map((u) => `${path.posix.basename(u.path)} ${u.state} ${u.sent}/${u.size}`) ?? [];
    return names.every((n) => going.some((x) => x.startsWith(n) && !x.includes(' open '))) ;
  }, 170_000); // a Mac keeps the fourth waiting for up to a minute
  check('four files are on their way', Boolean(all), `${Date.now() - since} ms: ${going.join(', ')}`);
  const status = () => { try { return JSON.parse(execFileSync(CLI, ['mount', 'status', '--json'], { env, stdio: ['ignore', 'pipe', 'ignore'] })); } catch (e) { return JSON.parse(String(e.stdout)); } };
  const pid = status()[0]?.pid;
  // Before its program was told that it is saved, a file may be half a one.
  await Promise.race([Promise.all(writes), sleep(60_000)]);
  process.kill(pid, 'SIGKILL');
  await Promise.all(writes);
  slow(0);
  d = await until(async () => { const one = await drive(); return one?.phase === 'attached' && one.left.length >= 4 ? one : null; }, 120_000) ?? await drive();
  check('killed, the drive comes back by itself and lists all four', d?.phase === 'attached' && names.every((n) => d.left.some((l) => l.name.endsWith(n))), JSON.stringify(d?.left));
  check('none of them is on the server', names.every((n) => sum(inStore(n)) !== sumOf(bodies[n])));
  check('the tray says how many are not', Boolean(await until(async () => (await said(app)).lines.at(-1)?.some((l) => l.startsWith('not on the server yet: 4')), 10_000)), JSON.stringify((await said(app)).lines.at(-1)));
  // Somebody saves one of them meanwhile.
  fs.writeFileSync(path.join(STORE, 'beside.bin'), 'saved by somebody else since');
  await sleep(3000);
  const row = (n) => win.locator('[data-drive-item]', { hasText: n });
  const does = async (n, act) => { await until(() => row(n).locator(`[data-act="${act}"]:not([disabled])`).count(), 60_000); await row(n).locator(`[data-act="${act}"]`).click({ timeout: 10_000 }); };
  await does('up.bin', 'upload');
  check('Upload: it is on the server, whole', Boolean(await until(() => sum(inStore('up.bin')) === sumOf(bodies['up.bin']), 60_000)));
  await until(async () => (await row('up.bin').count()) === 0);
  await win.evaluate(([i, x]) => window.filexApp.driveRecover(i, x, 'upload'), [d.id, d.left.find((l) => l.name.endsWith('beside.bin')).id]);
  check('Upload replaces no newer version', read(path.join(STORE, 'beside.bin')) === 'saved by somebody else since');
  await does('beside.bin', 'copy');
  check('Upload as a copy: both are there', Boolean(await until(() => fs.readdirSync(STORE).some((n) => n !== 'beside.bin' && n.startsWith('beside') && sum(path.join(STORE, n)) === sumOf(bodies['beside.bin'])), 60_000)) && read(path.join(STORE, 'beside.bin')) === 'saved by somebody else since', fs.readdirSync(STORE).join());
  await does('keep.bin', 'save');
  check('Save here: it is in the folder that was chosen', Boolean(await until(() => sum(path.join(saved, 'keep.bin')) === sumOf(bodies['keep.bin']), 60_000)), fs.readdirSync(saved).join());
  await does('drop.bin', 'discard');
  check('Delete: it is gone, and the list is empty', Boolean(await until(async () => (await drive())?.left.length === 0, 60_000)) && !['keep.bin', 'drop.bin'].some((n) => sum(inStore(n)) === sumOf(bodies[n])), JSON.stringify((await drive())?.left));
  check('and the tray has no line of it', Boolean(await until(async () => !(await said(app)).lines.at(-1)?.some((l) => l.startsWith('not on the server')))));

  // ── the sign-in is taken back ──
  await forgetSaid(app);
  const bearer = await win.evaluate((a) => window.filexApp.token(a), acc);
  const listed = await (await fetch(`${DIRECT}/api/tokens`, { headers: { Authorization: `Bearer ${adminToken}` } })).json();
  const tokens = Array.isArray(listed) ? listed : listed.tokens;
  for (const t of tokens) await fetch(`${DIRECT}/api/tokens/${t.id}`, { method: 'DELETE', headers: { Authorization: `Bearer ${adminToken}` } });
  check('the server refuses the app from now on', (await fetch(`${DIRECT}/api/auth/me`, { headers: { Authorization: `Bearer ${bearer}` } })).status === 401);
  const out = await until(async () => (await win.evaluate(async () => (await window.filexApp.getState()).accounts[0])).signedOut, 90_000);
  check('the app notices, and a notification says so', Boolean(out) && ((await said(app)).notes.length > 0 || !(await app.evaluate(({ Notification }) => Notification.isSupported()))), JSON.stringify((await said(app)).notes));
  const [connect] = await Promise.all([app.waitForEvent('window'), win.evaluate((a) => window.filexApp.reconnect(a).then(() => {}), acc)]);
  await connect.waitForLoadState('domcontentloaded');
  const url = connect.locator('#authurl');
  if (await url.waitFor({ timeout: 10_000 }).then(() => true, () => false)) {
    const u = new URL(await url.inputValue());
    const login = await fetch(`${DIRECT}/api/auth/login`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ email: EMAIL, password: PASSWORD, remember: true }) });
    const cookie = login.headers.getSetCookie().map((c) => c.split(';')[0]).join('; ');
    const done = await fetch(`${DIRECT}/api/auth/desktop/complete`, { method: 'POST', headers: { 'Content-Type': 'application/json', Cookie: cookie }, body: JSON.stringify({ state: u.searchParams.get('desktop_state'), challenge: u.searchParams.get('desktop_challenge'), label: 'again' }) });
    await connect.locator('#code').fill((await done.json()).code);
    await connect.locator('#usecode').click().catch(() => {});
  } else await completeSignIn(connect, { label: 'again' });
  await until(async () => !(await win.evaluate(async () => (await window.filexApp.getState()).accounts[0])).signedOut, 30_000);
  d = await until(async () => { const one = await drive(); return one?.phase === 'attached' && read(at(one, 'here.txt')) === 'from the server' ? one : null; }, 120_000);
  check('signed in again, the drive is back', Boolean(d), JSON.stringify(d ?? await drive()));
  fs.writeFileSync(at(d, 'signed-in.txt'), 'again');
  check('and saves', Boolean(await until(() => read(inStore('signed-in.txt')) === 'again')));

  // ── quitting during an upload ──
  slow(1 << 20);
  const six = randomBytes(6 << 20);
  const last = write(at(d, 'six.bin'), six);
  const goes = await until(async () => (await drive())?.uploads.some((u) => u.path.endsWith('six.bin') && u.state === 'uploading'), 20_000);
  check('six.bin is on its way', Boolean(goes), goes ? '' : JSON.stringify(await drive()));
  await app.close();
  check('quit during an upload: it arrives first', Boolean(await until(() => sum(inStore('six.bin')) === sumOf(six), 60_000)));
  await last;
  check('and the drive goes', Boolean(await gone(d)));
  slow(0);
  await again();
  d = await attached();
  check('the next start has it again, with nothing left over', Boolean(d) && (await drive()).left.length === 0, JSON.stringify(d ?? await drive()));
  await openSettings();
  await win.locator('#drive-unmount').click();
  check('Detach ends it', Boolean(await gone(d)) && Boolean(await until(async () => !(await drive()))));
  await app.close();
  await again();
  await sleep(4000);
  check('and it does not come back', !(await drive()));
} catch (err) {
  check('the run', false, String(err?.stack ?? err));
  await app.evaluate(() => globalThis.__said).then((s) => console.log(JSON.stringify(s).slice(-3000)), () => {});
} finally {
  await app.close().catch(() => {});
  hangUp();
}
console.log(`(log ${path.join(profile, 'logs', 'filex-desktop.log')})`);
if (process.env.FILEX_E2E_KEEP_LOG) fs.copyFileSync(path.join(profile, 'logs', 'filex-desktop.log'), process.env.FILEX_E2E_KEEP_LOG);
finish();
