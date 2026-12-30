// End-to-end measurement of "Mount as a drive" on Linux: the real app, the
// real `filex mount` and the kernel's FUSE.
//
//   - Settings attaches the drive; an encrypted folder is listed on it, does
//     not open, and says why in Settings;
//   - the password window: a wrong password, the right one, the file's bytes;
//     neither the password nor the token in a process list or in the log;
//   - a document on the drive opened with filex is the server's own file: no
//     working copy;
//   - Lock, and a document open for writing that keeps the drive;
//   - quitting takes the drive off, starting brings it back with the folder
//     locked, and Detach ends it;
//   - its process killed in the middle of an upload: the drive comes back by
//     itself, Settings lists the file, nothing goes up before the person says
//     so, and then all of it does;
//   - a drive of `filex mount` in a terminal, its encrypted folder open: the
//     document opens as the server's own file, and when the drive is one the
//     app cannot ask, it does not open. The document's sentence is in no file
//     of the server's storage meanwhile.
//
// Needs /dev/fuse and fusermount3, and a filex instance that is empty:
//   FILEX_SERVER=http://127.0.0.1:8899 FILEX_EMAIL=... FILEX_PASSWORD=... \
//     node --experimental-strip-types desktop/scripts/drive-e2e.mjs

import { spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import os from 'node:os';
import path from 'node:path';

import { DESKTOP, REPO, EMAIL, PASSWORD, SERVER, _electron, arrived, check, finish, setAccountLanguage, signIn, sleep } from './lib/harness.mjs';
import { installProbeApp } from './lib/probe-app.mjs';

const ELECTRON_BIN = createRequire(import.meta.url)('electron');
const FIXTURES = path.join(REPO, 'backend/internal/e2edecrypt/testdata/folders');
const CASE = 'v2-0.47.0';
const { password: FOLDER_PASSWORD, tree } = JSON.parse(fs.readFileSync(path.join(FIXTURES, 'secrets.json'), 'utf8')).cases[CASE];

const until = async (fn, ms = 30_000) => {
  for (const end = Date.now() + ms; ;) {
    const got = await Promise.resolve().then(fn).catch(() => null);
    if (got || Date.now() > end) return got;
    await sleep(200);
  }
};
const sha = (file) => createHash('sha256').update(fs.readFileSync(file)).digest('hex');
const failsToRead = (file) => { try { fs.readFileSync(file); return ''; } catch (e) { return e.code; } };
const isMounted = (dir) => fs.readFileSync('/proc/self/mounts', 'utf8').includes(` ${dir} `);

let token = null;
const api = (p, init = {}) => fetch(`${SERVER}${p}`, { ...init, headers: { ...(token ? { Authorization: `Bearer ${token}` } : {}), ...(init.headers ?? {}) } });

const login = await api('/api/auth/login', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ email: EMAIL, password: PASSWORD, remember: true }) });
if (!login.ok) throw new Error(`login: ${login.status}`);
token = (await login.json()).token;

const store = fs.mkdtempSync(path.join(os.tmpdir(), 'fx-drive-store-'));
fs.cpSync(path.join(FIXTURES, CASE), path.join(store, 'Gizli'), { recursive: true });
fs.writeFileSync(path.join(store, 'Rapor.docx'), 'PLAIN');
const made = await api('/api/admin/storages', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json' },
  body: JSON.stringify({ name: 'team', driver: 'local', mount_path: store, config: { path: store }, sync_mode: 'fsnotify', enabled: true, read_only: false }),
});
if (!made.ok) throw new Error(`storage: ${made.status} ${await made.text()}`);
await installProbeApp(api);

const home = fs.mkdtempSync(path.join(os.tmpdir(), 'fx-drive-home-'));
const profile = fs.mkdtempSync(path.join(os.tmpdir(), 'fx-drive-profile-'));
const env = { ...process.env, HOME: home, FILEX_NO_BROWSER: '1', FILEX_NO_UPDATE: '1', FILEX_TEST_DRIVE_CHOICE: '0' };
const argv = [DESKTOP, `--user-data-dir=${profile}`, '--lang=en-US'];
const launch = () => _electron.launch({ args: argv, cwd: DESKTOP, env });
const shots = process.env.FILEX_E2E_SHOTS;
const shot = (page, name) => (shots ? page.screenshot({ path: path.join(shots, `${name}.png`) }) : null);

/** Every process's command line and the app's log, for what must be in neither. */
const readable = () => {
  const lines = fs.readdirSync('/proc').filter((d) => /^\d+$/.test(d)).map((d) => { try { return fs.readFileSync(`/proc/${d}/cmdline`, 'utf8'); } catch { return ''; } });
  return { mount: lines.find((l) => /\0mount\0--control/.test(l)) ?? '', text: `${lines.join('\n')}\n${fs.readFileSync(path.join(profile, 'logs', 'filex-desktop.log'), 'utf8')}` };
};

/** `filex mount` as in a terminal, with the encrypted folder open. */
const terminal = async (where, HOME) => {
  fs.mkdirSync(where, { recursive: true });
  const p = spawn(path.join(REPO, 'bin', 'filex'), ['mount', '--unlock', 'team://Gizli', '--password-stdin', where], {
    env: { ...process.env, HOME, FILEX_URL: SERVER, FILEX_TOKEN: token }, stdio: ['pipe', 'pipe', 'pipe'],
  });
  let said = '';
  for (const out of [p.stdout, p.stderr]) out.on('data', (b) => { said += b; });
  p.stdin.end(`${FOLDER_PASSWORD}\n`);
  const up = await until(() => isMounted(where) && !failsToRead(path.join(where, 'team', 'Gizli', 'report.txt')));
  return { up: Boolean(up), said: () => said, end: () => { if (p.exitCode === null) p.kill('SIGINT'); return until(() => p.exitCode !== null || p.signalCode); } };
};
const SENTENCE = 'the password of the safe is 4711';
/** The files of the server the sentence can be read in. */
// ⚠ Every storage: a working copy goes to the first one the account can write
// to, which need not be the drive's.
const listed = await (await api('/api/admin/storages')).json();
const roots = (Array.isArray(listed) ? listed : listed.storages).map((s) => s.config?.path).filter(Boolean);
check('every storage is searched', roots.includes(store), roots.join());
const readableOnServer = () => roots.flatMap((root) => fs.readdirSync(root, { recursive: true, withFileTypes: true }))
  .filter((e) => e.isFile()).map((e) => path.join(e.parentPath, e.name)).filter((f) => fs.readFileSync(f).includes(SENTENCE));
const openWith = (file) => new Promise((r) => spawn(ELECTRON_BIN, [...argv, file], { cwd: DESKTOP, env, stdio: 'ignore' }).on('exit', r));

const terminals = [];
const cardText = (w) => w.locator('[data-drive]').innerText();
let app = await launch();
try {
  let { win } = await signIn(app, { label: 'drive-e2e' });
  const openSettings = (w) => w.evaluate(() => { if (!document.querySelector('#settings').classList.contains('open')) [...document.querySelectorAll('#rail .rail-btn')].at(-1)?.click(); });
  const drive = async (w) => (await w.evaluate(() => window.filexApp.driveState())).drives[0];

  await openSettings(win);
  await win.locator('#drive-mount').click();
  const d = await until(async () => { const one = await drive(win); return one && one.phase !== 'attaching' ? one : null; });
  check('the button attaches the drive', d?.phase === 'attached' && isMounted(d.path), JSON.stringify(d));
  const secret = path.join(d.path, 'team', 'Gizli', 'report.txt');
  check('the encrypted folder is listed', fs.readdirSync(path.dirname(secret)).sort().join() === 'empty.txt,photos,report.txt', fs.readdirSync(path.dirname(secret)).join());
  check('and its file does not open', ['EACCES', 'EPERM'].includes(failsToRead(secret)), failsToRead(secret));
  const card = win.locator('[data-drive]');
  check('Settings shows the folder, locked', Boolean(await until(() => card.locator('[data-drive-folder][data-state="locked"]').count())), await card.innerText());
  check('and what the drive said, with its button', Boolean(await until(() => card.locator('[data-drive-do="unlock"]').count())));
  await shot(win, 'drive-card');

  const [ask] = await Promise.all([app.waitForEvent('window'), card.locator('[data-drive-unlock]').first().click()]);
  await arrived(ask, /unlock\.html/);
  await until(async () => (await ask.locator('#why').innerText()).includes('team://Gizli'));
  check('the window names the folder', (await ask.locator('#why').innerText()).includes('team://Gizli'), await ask.locator('#why').innerText());
  const seen = await ask.evaluate(() => ({ scroll: document.documentElement.scrollHeight, height: innerHeight, focus: document.activeElement?.id }));
  check('it fits, and the field has the focus', seen.scroll <= seen.height && seen.focus === 'secret', JSON.stringify(seen));
  await shot(ask, 'unlock');
  await ask.locator('#secret').fill('WRONG-not-this-one');
  await ask.locator('#open').click();
  await until(async () => (await ask.locator('#err').innerText()) !== '');
  check('a wrong password is said, and the field is empty again', /not the password/.test(await ask.locator('#err').innerText()) && (await ask.locator('#secret').inputValue()) === '', await ask.locator('#err').innerText());
  await shot(ask, 'unlock-wrong');
  const closed = ask.waitForEvent('close');
  await ask.locator('#secret').fill(FOLDER_PASSWORD);
  await ask.locator('#open').click();
  await closed;
  check('the right one closes the window, and the file opens', sha(secret) === tree['report.txt']);
  check('Settings says it is open', Boolean(await until(() => card.locator('[data-drive-folder][data-state="unlocked"]').count())));

  const { mount, text } = readable();
  const env0 = fs.readFileSync(`/proc/${fs.readdirSync('/proc').find((p) => { try { return /\0mount\0--control/.test(fs.readFileSync(`/proc/${p}/cmdline`, 'utf8')); } catch { return false; } })}/environ`, 'utf8');
  const bearer = /FILEX_TOKEN=([^\0]+)/.exec(env0)?.[1] ?? '';
  check('neither password nor token is in a process list or the log', mount !== '' && bearer !== '' && ![FOLDER_PASSWORD, 'WRONG-not-this-one', bearer].some((s) => text.includes(s)));

  // ── a document on the drive ──
  const opened = app.waitForEvent('window', { timeout: 60_000 });
  const second = spawn(ELECTRON_BIN, [...argv, path.join(d.path, 'team', 'Rapor.docx')], { cwd: DESKTOP, env, stdio: 'ignore' });
  await new Promise((r) => second.on('exit', r));
  const editor = await arrived(await opened, /\/files\/edit/);
  const url = decodeURIComponent(editor.url());
  check('a document on the drive opens as the server’s own file', url.includes('team://Rapor.docx') && !url.includes('.filex-open'), url);
  await editor.close();

  // ── locking, and a document that is open ──
  const fd = fs.openSync(path.join(d.path, 'team', 'Gizli', 'new.txt'), 'w');
  fs.writeSync(fd, 'half');
  // The drive waits two seconds for a file that is about to be closed, and only
  // then refuses: closed sooner, it would be locked, or detached.
  await card.locator('[data-drive-lock]').click();
  await sleep(4000);
  check('a folder with a document open for writing is not locked', (await drive(win)).folders[0]?.state === 'unlocked');
  await win.locator('#drive-unmount').click();
  await sleep(4000);
  check('and the drive stays when the person keeps it', isMounted(d.path) && (await drive(win))?.phase === 'attached');
  fs.closeSync(fd);
  await until(() => card.locator('[data-drive-lock]:not([disabled])').count());
  await card.locator('[data-drive-lock]').click();
  check('closed, it is locked', Boolean(await until(async () => (await drive(win)).folders[0]?.state === 'locked')) && failsToRead(secret) !== '');
  check('what was written in it is on the server, encrypted', !fs.readFileSync(path.join(store, 'Gizli', 'new.txt')).includes('half'));

  // ── quit and start again ──
  await app.close();
  check('quitting takes the drive off', Boolean(await until(() => !isMounted(d.path))));
  app = await launch();
  win = await arrived(await app.firstWindow(), /^app:\/\/filex/);
  const back = await until(async () => { const one = await drive(win); return one?.phase === 'attached' ? one : null; });
  check('it comes back with the app, and the folder is locked', back?.path === d.path && failsToRead(secret) !== '', JSON.stringify(back));
  await openSettings(win);

  // ── its process is killed in the middle of an upload ──
  const big = path.join(store, 'Big.bin');
  const bytes = Buffer.alloc(600 << 20, 'filex');
  const wrote = fs.promises.writeFile(path.join(d.path, 'team', 'Big.bin'), bytes).catch(() => {});
  const going = await until(async () => (await drive(win))?.uploads.find((u) => u.path.endsWith('Big.bin') && u.state === 'uploading'), 60_000);
  const pid = fs.readdirSync('/proc').find((p) => { try { return /\0mount\0--control/.test(fs.readFileSync(`/proc/${p}/cmdline`, 'utf8')); } catch { return false; } });
  process.kill(Number(pid), 'SIGKILL');
  check('killed in the middle of an upload', Boolean(going) && !fs.existsSync(big), JSON.stringify(going));
  await wrote;
  const again = await until(async () => { const one = await drive(win); return one?.phase === 'attached' && one.left.length ? one : null; }, 60_000);
  check('the drive comes back by itself, and says what did not arrive', again?.left[0]?.name.endsWith('Big.bin') && !fs.existsSync(big), JSON.stringify(again?.left));
  const lost = win.locator('[data-drive] [data-drive-item]');
  check('Settings lists the file with what can be done', Boolean(await until(() => lost.locator('[data-act="upload"]').count())) && await lost.locator('[data-act]').count() === 4, await cardText(win));
  check('it is said once, and no command is named', !/did not reach|filex mount|`/.test(await cardText(win)), await cardText(win));
  // Turkish, as narrow as the window gets, light and dark.
  const size = (w, h) => app.evaluate(({ BrowserWindow }, to) => BrowserWindow.getAllWindows()[0].setSize(...to), [w, h]);
  const lay = async (name) => {
    await win.locator('[data-drive]').evaluate((e) => e.scrollIntoView({ block: 'start' }));
    await sleep(500);
    await shot(win, name);
  };
  await lay('drive-left');
  await setAccountLanguage(win, 'tr');
  check('in Turkish too', Boolean(await until(async () => /Bu bilgisayarda, sunucuda değil/.test(await cardText(win)))) && !/ulaşmadı|filex mount|`/.test(await cardText(win)), await cardText(win));
  await size(720, 800);
  await lay('drive-left-tr-narrow');
  check('narrow, everything fits', await win.locator('[data-drive]').evaluate((e) => e.scrollWidth <= e.clientWidth && [...e.querySelectorAll('button')].every((b) => b.getBoundingClientRect().right <= e.getBoundingClientRect().right && b.scrollWidth <= b.clientWidth)));
  // The window takes its colours from the class the explorer puts on itself.
  const dark = (on) => win.evaluate((to) => document.querySelector('.fe').classList.toggle('fe--theme-dark', to), on);
  const isDark = () => win.evaluate(() => document.documentElement.classList.contains('dark'));
  await dark(true);
  check('and dark is dark', Boolean(await until(isDark)));
  await lay('drive-left-tr-dark');
  await dark(false);
  await size(1280, 820);
  await setAccountLanguage(win, 'en');
  await until(async () => /On this computer, not on the server/.test(await cardText(win)));
  await lost.locator('[data-act="upload"]').click();
  check('Upload brings all of it', Boolean(await until(() => fs.existsSync(big) && fs.statSync(big).size === bytes.length && fs.readFileSync(big).equals(bytes), 120_000)));
  check('and the list is empty', Boolean(await until(async () => (await drive(win))?.left.length === 0)) && await until(async () => (await lost.count()) === 0));
  fs.writeFileSync(path.join(d.path, 'team', 'Small.txt'), 'small');
  await until(() => win.locator('#drive-over').count());
  await win.locator('#drive-over').click();
  check('Latest uploads names what arrived', Boolean(await until(async () => /Small\.txt[^]*Big\.bin/.test(await cardText(win)))), await cardText(win));
  check('and nothing says any more that a file did not', !/did not reach/.test(await cardText(win)));
  await lay('drive-latest');
  // The record is written a moment after the answer.
  const act = await until(async () => (await (await api('/api/admin/file-activity?client=mount&path=Small.txt')).json()).items?.[0]);
  check('File activity says it was the drive', act?.client === 'mount', JSON.stringify(act));

  await win.locator('#drive-unmount').click();
  check('Detach ends it', Boolean(await until(() => !isMounted(d.path))) && Boolean(await until(async () => !(await drive(win)))));
  await app.close();
  app = await launch();
  win = await arrived(await app.firstWindow(), /^app:\/\/filex/);
  await sleep(4000);
  check('and it is not kept', !(await drive(win)));

  // ── drives this app did not attach ──
  const asked = path.join(home, 'terminal');
  const one = await terminal(asked, home);
  terminals.push(one);
  check('a terminal attaches a drive with the folder open', one.up, one.said());
  const before = fs.readdirSync(path.join(store, 'Gizli')).length;
  fs.writeFileSync(path.join(asked, 'team', 'Gizli', 'Plan.docx'), SENTENCE);
  const stored = await until(() => fs.readdirSync(path.join(store, 'Gizli')).length > before);
  check('what was written there is encrypted on the server', Boolean(stored) && readableOnServer().length === 0, readableOnServer().join());
  const shown = app.waitForEvent('window', { timeout: 60_000 });
  await openWith(path.join(asked, 'team', 'Gizli', 'Plan.docx'));
  const page = await arrived(await shown, /\/files\/edit/);
  const address = decodeURIComponent(page.url());
  check('its document opens as the server’s own file', address.includes('team://Gizli/') && !address.includes('.filex-open'), address);
  check('and no readable copy is on the server', readableOnServer().length === 0, readableOnServer().join());
  await page.close();

  // "Send to filex" from the open folder: Cancel, then the person's word.
  const send = async (choice, name) => {
    fs.writeFileSync(path.join(asked, 'team', 'Gizli', name), SENTENCE);
    await app.evaluate((_electron2, c) => { process.env.FILEX_TEST_SEND_CHOICE = c; }, choice);
    await new Promise((r) => spawn(ELECTRON_BIN, [...argv, '--send', path.join(asked, 'team', 'Gizli', name)], { cwd: DESKTOP, env, stdio: 'ignore' }).on('exit', r));
    const row = win.locator('[data-testid="destpicker-row-team"]');
    const go = win.locator('[data-testid="destpicker-confirm"]');
    await until(() => win.locator('[data-testid="destpicker"]').isVisible());
    if (await row.count()) await row.click();
    await until(() => go.isEnabled());
    await go.click();
  };
  await win.evaluate(() => { if (document.querySelector('#settings').classList.contains('open')) document.querySelector('#settings').classList.remove('open'); });
  await send('0', 'No.docx');
  await sleep(4000);
  check('sent from the folder and answered Cancel: nothing readable arrives', readableOnServer().length === 0, readableOnServer().join());
  await send('1', 'Yes.docx');
  const arrivedThere = path.join(store, 'Yes.docx');
  check('answered Send anyway: it arrives', Boolean(await until(() => fs.existsSync(arrivedThere) && fs.readFileSync(arrivedThere, 'utf8') === SENTENCE)));
  fs.rmSync(arrivedThere, { force: true });

  // The Upload button and a drop ask the same: a file, and a folder of the drive.
  const inside = path.join(asked, 'team', 'Gizli', 'Folder');
  fs.mkdirSync(inside);
  fs.writeFileSync(path.join(inside, 'Deep.docx'), SENTENCE);
  const answer = (c) => app.evaluate((_electron2, v) => { process.env.FILEX_TEST_SEND_CHOICE = v; }, c);
  const pickFile = () => win.locator('.fe__file-input').setInputFiles(path.join(asked, 'team', 'Gizli', 'Plan.docx'));
  const cdp = await win.context().newCDPSession(win);
  const dropOn = async (file) => {
    const box = await win.locator('filex-explorer').boundingBox();
    const at = { x: Math.round(box.x + box.width * 0.6), y: Math.round(box.y + box.height * 0.6), data: { items: [], files: [file], dragOperationsMask: 1 } };
    for (const type of ['dragEnter', 'dragOver', 'drop']) await cdp.send('Input.dispatchDragEvent', { type, ...at });
  };
  for (const [what, go] of [['Upload', pickFile], ['a dropped file', () => dropOn(path.join(asked, 'team', 'Gizli', 'Plan.docx'))], ['a dropped folder', () => dropOn(inside)]]) {
    await answer('0');
    await go();
    await sleep(4000);
    check(`${what}, answered Cancel: nothing readable arrives`, readableOnServer().length === 0, readableOnServer().join());
    await answer('1');
    await go();
    check(`${what}, answered Send anyway: it arrives`, Boolean(await until(() => readableOnServer().length > 0)));
    await sleep(1000);
    for (const f of readableOnServer()) fs.rmSync(f, { force: true });
    fs.rmSync(path.join(store, 'Folder'), { recursive: true, force: true });
  }

  // `filex client upload` says it in a line, and uploads.
  const uploadBy = (args) => new Promise((r) => {
    const p = spawn(path.join(REPO, 'bin', 'filex'), ['client', 'upload', ...args], { env: { ...process.env, HOME: home, FILEX_URL: SERVER, FILEX_TOKEN: token }, stdio: ['ignore', 'ignore', 'pipe'] });
    let text = '';
    p.stderr.on('data', (b) => { text += b; });
    p.on('exit', (code) => r({ code, text }));
  });
  const warned = await uploadBy([path.join(asked, 'team', 'Gizli', 'Plan.docx'), 'team://Cli.docx']);
  check('`filex client upload` warns of it, and exits 0', warned.code === 0 && /^warning: [^\n]*filex drive[^\n]*\n$/.test(warned.text), JSON.stringify(warned));
  fs.rmSync(path.join(store, 'Cli.docx'), { force: true });
  const ordinary = await uploadBy([path.join(asked, 'team', 'Rapor.docx'), 'team://Cli2.docx']);
  check('and says nothing of an ordinary file of the drive', ordinary.code === 0 && !ordinary.text.includes('warning:'), JSON.stringify(ordinary));

  // A synced folder on the drive, and one a drive is attached over later.
  const cli = (args) => new Promise((r) => {
    const p = spawn(path.join(REPO, 'bin', 'filex'), args, { env: { ...process.env, HOME: home, FILEX_URL: SERVER, FILEX_TOKEN: token }, stdio: ['ignore', 'pipe', 'pipe'] });
    let text = '';
    for (const o of [p.stdout, p.stderr]) o.on('data', (b) => { text += b; });
    p.on('exit', (code) => r({ code, text }));
  });
  const added = await cli(['sync', 'add', path.join(asked, 'team', 'Gizli'), 'team://Mirror']);
  check('a folder of the drive is not taken as a synced one', added.code !== 0 && /filex drive/.test(added.text), added.text);
  const local = path.join(home, 'work');
  fs.mkdirSync(local);
  fs.writeFileSync(path.join(local, 'kept.txt'), 'kept');
  await cli(['sync', 'add', local, 'team://Work']);
  const first = await cli(['sync', 'run']);
  check('an ordinary folder is synced', fs.existsSync(path.join(store, 'Work', 'kept.txt')), first.text);
  const over = await terminal(path.join(local, 'drive'), home);
  terminals.push(over);
  const held = await cli(['sync', 'run', '--json']);
  check('with a drive attached in it, it is held and says so', over.up && held.text.includes('"pass.drive_inside"'), held.text);
  check('nothing went up, and nothing was deleted', readableOnServer().length === 0 && fs.existsSync(path.join(store, 'Work', 'kept.txt')) && fs.existsSync(path.join(local, 'kept.txt')));
  await over.end();
  const after = await cli(['sync', 'run', '--json']);
  check('and it goes on when the drive is gone', !after.text.includes('pass.drive_inside') && !after.text.includes('"error"'), after.text);

  // With a home of its own the app's `filex mount status` does not list it,
  // as it does not list an older version's.
  const other = fs.mkdtempSync(path.join(os.tmpdir(), 'fx-drive-other-'));
  const unasked = path.join(other, 'drive');
  const two = await terminal(unasked, other);
  terminals.push(two);
  const plan = path.join(unasked, 'team', 'Gizli', 'Plan.docx');
  check('a drive the app cannot ask shows the document', two.up && fs.readFileSync(plan, 'utf8') === SENTENCE, two.said());
  const windows = app.windows().length;
  await openWith(plan);
  const log = () => fs.readFileSync(path.join(profile, 'logs', 'filex-desktop.log'), 'utf8');
  check('it is not opened, and the person is told', Boolean(await until(() => log().includes('Plan.docx was not opened'))) && app.windows().length === windows);
  check('and no copy of it is on the server', readableOnServer().length === 0, readableOnServer().join());

  // The instrument: the same document in an ordinary folder goes up readable.
  const plain = path.join(home, 'Plan.docx');
  fs.writeFileSync(plain, SENTENCE);
  await openWith(plain);
  check('an ordinary document has its working copy', Boolean(await until(() => readableOnServer().length > 0)));
} catch (err) {
  check('the run', false, String(err?.stack ?? err));
} finally {
  await app.close().catch(() => {});
  for (const t of terminals) await t.end();
}
finish();
