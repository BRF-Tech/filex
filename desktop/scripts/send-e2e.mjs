// "Send to filex" on the real Electron (src/send.ts): files and folders the
// system's menu hands over, uploaded to the folder chosen in the window.
//
//   1. one start of the app per selected file, as Explorer does it, is ONE
//      window with ONE question; closing it sends nothing;
//   2. files and a whole folder (an empty one and Turkish names included)
//      arrive under the chosen folder, byte for byte, through the explorer's
//      own upload;
//   3. a `filex://` link sends nothing, alone or beside the switch;
//   3b. a thousand long names on one line are all in the question, and closing
//      the window on it is a Cancel;
//   3c. a link in a picked folder does not bring the file it names from
//      outside, and one row says so;
//   4. an app that was closed starts with the question;
//   5. with two accounts the question has both, and choosing the other one
//      sends there.
//
// ⚠ Uses app.exit and a second launch on the same profile for (4): the
// keychain answers for both, so it needs a real one (desktop.sh's session).
//
//   FILEX_SERVER / FILEX_EMAIL / FILEX_PASSWORD - an ADMIN on a server you own.
//   FILEX_SHOTS_DIR - where to put screenshots (light and dark).

import { spawn } from 'node:child_process';
import crypto from 'node:crypto';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import os from 'node:os';
import path from 'node:path';

import { DESKTOP, SERVER, _electron, api, arrived, check, completeSignIn, finish, launchApp, signIn, skipTour, sleep } from './lib/harness.mjs';

const ELECTRON_BIN = createRequire(path.join(DESKTOP, 'package.json'))('electron');
const RUN = Date.now();
const STORAGE = `send-${RUN}`;
const ROOT = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-send-store-'));
const SRC = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-send-src-'));
const SHOTS = process.env.FILEX_SHOTS_DIR || '';
const OTHER = { email: `send-${RUN}@example.test`, password: `send-other-pw-${RUN}`, name: 'Second Person' };
const FILES = 30;

const sha = (f) => crypto.createHash('sha256').update(fs.readFileSync(f)).digest('hex');
const inSrc = (...p) => path.join(SRC, ...p);
const inStore = (...p) => path.join(ROOT, ...p);
const same = (rel, stored) => fs.existsSync(inStore(stored)) && sha(inSrc(rel)) === sha(inStore(stored));

async function until(fn, ms = 30_000) {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    if (await fn()) return true;
    await sleep(250);
  }
  return false;
}

/** The menu entry: another start of the app on the same profile. */
function start(profile, home, args, cwd = DESKTOP) {
  const child = spawn(ELECTRON_BIN, [DESKTOP, `--user-data-dir=${profile}`, '--lang=en-US', ...args], {
    cwd,
    env: { ...process.env, HOME: home, USERPROFILE: home, FILEX_NO_BROWSER: '1', FILEX_NO_UPDATE: '1' },
    stdio: 'ignore',
  });
  return new Promise((resolve) => child.on('exit', resolve));
}

const picker = (win) => win.locator('[data-testid="destpicker"]');
const title = async (win) => (await win.locator('.fe-modal, .fe-dialog, [role="dialog"]').filter({ has: picker(win) }).first().innerText()).split('\n')[0];
const shot = async (win, name) => {
  if (!SHOTS) return;
  fs.mkdirSync(SHOTS, { recursive: true });
  await sleep(500); // the question fades in
  await win.screenshot({ path: path.join(SHOTS, `${name}.png`) });
};

/** From the list of storages: the question opens in the folder on screen, which
 *  after a send is the one it went to. */
async function choose(win, folder) {
  const row = win.locator(`[data-testid="destpicker-row-${folder}"]`);
  const up = win.locator('[data-testid="destpicker-up"]');
  for (let i = 0; i < 10 && (await up.isEnabled()); i++) await up.click();
  await win.locator(`[data-testid="destpicker-row-${STORAGE}"]`).click();
  await row.click();
  const go = win.locator('[data-testid="destpicker-confirm"]');
  await until(async () => await go.isEnabled());
  await go.click();
}

async function seed(token) {
  const json = { 'Content-Type': 'application/json' };
  const st = await api('/api/admin/storages', {
    method: 'POST', headers: json,
    body: JSON.stringify({ name: STORAGE, driver: 'local', mount_path: ROOT, config: { path: ROOT }, sync_mode: 'poll', enabled: true, rbac_enabled: false }),
  }, token);
  if (!st.ok) throw new Error(`storage: ${st.status} ${await st.text()}`);
  for (const name of ['Inbox', 'Second']) {
    const r = await api('/api/files/manager?action=newfolder', { method: 'POST', headers: json, body: JSON.stringify({ path: `${STORAGE}://`, name }) }, token);
    if (!r.ok) throw new Error(`newfolder: ${r.status}`);
  }
  const u = await api('/api/admin/users', {
    method: 'POST', headers: json,
    body: JSON.stringify({ email: OTHER.email, password: OTHER.password, display_name: OTHER.name, role: 'admin' }),
  }, token);
  if (!u.ok) throw new Error(`user: ${u.status}`);
  const got = await st.json();
  return (got.storage ?? got).id;
}

for (let i = 0; i < FILES; i++) fs.writeFileSync(inSrc(`file-${i}.txt`), `file ${i} ${RUN}\n`);
fs.mkdirSync(inSrc('Proje Şubat', 'alt', 'derin'), { recursive: true });
fs.mkdirSync(inSrc('Proje Şubat', 'empty'));
fs.writeFileSync(inSrc('Proje Şubat', 'özet.txt'), 'özet\n');
fs.mkdirSync(inSrc('Links'));
fs.writeFileSync(inSrc('private-key'), 'not picked by anyone\n');
fs.symlinkSync(inSrc('private-key'), inSrc('Links', 'notes.txt'));
fs.writeFileSync(inSrc('Links', 'plain.txt'), 'plain\n');
fs.mkdirSync(inSrc('many'));
const THOUSAND = Array.from({ length: 1000 }, (_, i) => inSrc('many', `${'n'.repeat(100)}-${i}.txt`));
for (const p of THOUSAND) fs.writeFileSync(p, p);
fs.writeFileSync(inSrc('Proje Şubat', 'alt', 'derin', 'big.bin'), crypto.randomBytes(12 * 1024 * 1024));

let { app, profile, home } = await launchApp();
let storageId;
let token;
try {
  let win;
  ({ win, adminToken: token } = await signIn(app));
  storageId = await seed(token);
  await win.reload();
  await win.locator('filex-explorer, .fe-root').first().waitFor({ timeout: 30_000 });
  await sleep(2500);
  await skipTour(win);
  const windows = () => app.windows().length;
  const before = windows();

  // 1. Explorer's way: one start per file, all at once.
  await Promise.all(Array.from({ length: 8 }, (_, i) => start(profile, home, ['--send', inSrc(`file-${i}.txt`)])));
  check('eight starts bring up the folder question', await until(() => picker(win).isVisible()));
  check('it is about all eight', await until(async () => /Send 8 items/.test(await title(win))), await title(win));
  check('and no second window', windows() === before, `${before} -> ${windows()}`);
  await shot(win, 'send-light');
  await win.keyboard.press('Escape');
  check('Escape closes it', await until(async () => !(await picker(win).isVisible())));
  await sleep(1500);
  check('nothing was sent', fs.readdirSync(inStore('Inbox')).length === 0);

  // 3. A link never sends.
  await start(profile, home, ['--send', inSrc('file-1.txt'), 'filex://send']);
  await start(profile, home, [`filex://send?path=${encodeURIComponent(inSrc('file-1.txt'))}`]);
  await sleep(2000);
  check('a filex:// link asks nothing and sends nothing', !(await picker(win).isVisible()));

  // 3b. More than 100 KB of command line, and the window closed on the question.
  await start(profile, home, ['--send', ...THOUSAND]);
  await until(() => picker(win).isVisible());
  check('a thousand long names arrive as one selection', /Send 1,?000 items/.test(await title(win)), await title(win));
  await app.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0].close());
  // Asked of the app and not of the page: a hidden window draws no frames, so
  // the dialog's fade-out ends when the window is shown again.
  check('closing the window takes the question back', await until(async () => (await win.evaluate(() => window.filexApp.sendPending())) === null));

  // 3c. A link that leads out of the folder it is in.
  await start(profile, home, ['--send', inSrc('Links')]);
  const next = await until(async () => (await picker(win).isVisible()) && /Send Links/.test(await title(win)));
  check('and what was in it is not in the next one', next, await title(win));
  check('one question is on screen', (await picker(win).count()) === 1);
  await choose(win, 'Second');
  check('the plain file of a folder arrives', await until(() => same('Links/plain.txt', 'Second/Links/plain.txt')));
  check('one row says what did not', await until(async () => (await win.getByText('1 item was not uploaded').count()) > 0));
  await sleep(1500);
  check('and the linked file is nowhere', fs.readdirSync(inStore('Second', 'Links')).join() === 'plain.txt', fs.readdirSync(inStore('Second', 'Links')).join());
  await shot(win, 'send-unsent-light');

  // 2. "Send to": the whole selection on one line, a relative name among it.
  const many = Array.from({ length: FILES }, (_, i) => inSrc(`file-${i}.txt`));
  await start(profile, home, ['--send', ...many, 'Proje Şubat'], SRC);
  await until(() => picker(win).isVisible());
  await choose(win, 'Inbox');
  const big = 'Proje Şubat/alt/derin/big.bin';
  check('the last file of the folder arrives', await until(() => same(big, `Inbox/${big}`), 90_000));
  check('every file arrives whole', await until(() => many.every((f) => same(path.basename(f), `Inbox/${path.basename(f)}`))));
  check('Turkish names stay', await until(() => same('Proje Şubat/özet.txt', 'Inbox/Proje Şubat/özet.txt')), fs.readdirSync(inStore('Inbox', 'Proje Şubat')).join(' '));
  check('an empty folder is made too', await until(() => fs.existsSync(inStore('Inbox', 'Proje Şubat', 'empty'))));
  check('the window shows the folder they went to', await until(async () => (await win.locator('.fe-list__name[title="file-0.txt"], .fe-grid__label[title="file-0.txt"]').count()) > 0));
  await shot(win, 'sent');

  // 5. Two accounts.
  const nextWindow = app.waitForEvent('window');
  await win.evaluate(() => window.filexApp.addAccount());
  await completeSignIn(await nextWindow, { email: OTHER.email, password: OTHER.password });
  await until(async () => (await win.evaluate(async () => (await window.filexApp.getState()).accounts.length)) === 2);
  await sleep(4000);
  await skipTour(win);
  await win.evaluate(() => { document.documentElement.dataset.e2e = '1'; });
  await win.emulateMedia({ colorScheme: 'dark' });
  await start(profile, home, ['--send', inSrc('file-2.txt')]);
  await until(() => picker(win).isVisible());
  const chips = win.locator('.fe-destpick__account');
  check('two accounts are offered', (await chips.count()) === 2);
  check('the title names a single file', /Send file-2\.txt/.test(await title(win)), await title(win));
  await shot(win, 'send-accounts-dark');
  const was = await win.evaluate(async () => (await window.filexApp.getState()).activeId);
  await win.locator('.fe-destpick__account[aria-pressed="false"]').click();
  check('the other account is mounted', await until(async () => (await win.evaluate(async () => (await window.filexApp.getState()).activeId)) !== was));
  await sleep(3000);
  await skipTour(win);
  check('and the question is there again', await until(() => picker(win).isVisible()));
  await choose(win, 'Second');
  check('it arrives by the other account', await until(() => same('file-2.txt', 'Second/file-2.txt')));

  // 4. Closed: the menu starts it.
  await app.evaluate(({ app: a }) => a.exit(0)).catch(() => {});
  await sleep(2000);
  app = await _electron.launch({
    args: [DESKTOP, `--user-data-dir=${profile}`, '--lang=en-US', '--send', inSrc('file-3.txt')],
    cwd: DESKTOP,
    env: { ...process.env, FILEX_NO_BROWSER: '1', FILEX_NO_UPDATE: '1', HOME: home, USERPROFILE: home },
  });
  win = await arrived(await app.firstWindow(), /^app:\/\/filex/);
  check('a closed app starts with the question', await until(() => picker(win).isVisible(), 45_000));
  await choose(win, 'Second');
  check('and sends', await until(() => same('file-3.txt', 'Second/file-3.txt')));
} catch (err) {
  check('the run got to its end', false, String(err?.stack ?? err));
  for (const w of app.windows()) await shot(w, `failed-${app.windows().indexOf(w)}`).catch(() => {});
} finally {
  await app.close().catch(() => {});
  if (storageId) await api(`/api/admin/storages/${storageId}`, { method: 'DELETE' }, token).catch(() => {});
  for (const d of [ROOT, SRC, profile, home]) fs.rmSync(d, { recursive: true, force: true });
}
finish();
