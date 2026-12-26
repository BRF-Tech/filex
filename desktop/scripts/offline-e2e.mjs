// The window without a server: what this computer keeps is listed and opened,
// the rest says that it needs the server, and a change made meanwhile goes up
// when the server is back.
//
// The app reaches the server through a relay of this script, so the server is
// away for the window AND for the sync engine, which a browser proxy setting
// would not do. No file is handed to a program (FILEX_TEST_NO_OPEN).
//
//   FILEX_SERVER (http://) / FILEX_EMAIL / FILEX_PASSWORD / FILEX_STORAGE, as
//   for the other scripts here. FILEX_SHOTS_DIR saves screenshots, light and
//   dark. scripts/chain/job/desktop.sh runs it on Linux for every release.

import fs from 'node:fs';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';

const upstream = new URL(process.env.FILEX_SERVER ?? '');
if (upstream.protocol !== 'http:') throw new Error('FILEX_SERVER must be an http:// address: the relay carries plain bytes');
const open = new Set();
let away = false;
const relay = net.createServer((c) => {
  if (away) return void c.destroy();
  const s = net.connect(Number(upstream.port || 80), upstream.hostname);
  for (const [a, b] of [[c, s], [s, c]]) {
    open.add(a);
    a.on('error', () => b.destroy());
    a.on('close', () => { open.delete(a); b.destroy(); });
    a.pipe(b);
  }
});
await new Promise((r) => relay.listen(0, '127.0.0.1', r));
const DIRECT = upstream.origin;
process.env.FILEX_SERVER = `http://127.0.0.1:${relay.address().port}`;
const line = (up) => {
  away = !up;
  if (away) for (const s of open) s.destroy();
};

// After the address is set: the harness reads it when it is loaded.
const { STORAGE, check, failures, finish, launchApp, rowEvent, signIn, skipTour, sleep } = await import('./lib/harness.mjs');

const RUN = `offline-${Date.now()}`;
const REMOTE = `${STORAGE}://${RUN}`;
const SHOTS = process.env.FILEX_SHOTS_DIR || '';

async function until(what, ms = 90_000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(500)) if (await what()) return true;
  return false;
}

async function main() {
  const keptRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-offlinekept-'));
  const { app, home } = await launchApp({ env: { FILEX_TEST_PICK_DIR: keptRoot, FILEX_TEST_NO_OPEN: '1' } });
  const { win, adminToken } = await signIn(app);
  await skipTour(win).catch(() => {});
  const direct = (p, init = {}) => fetch(DIRECT + p, { ...init, headers: { Authorization: `Bearer ${adminToken}`, ...(init.headers ?? {}) } });

  for (const [parent, name] of [[`${STORAGE}://`, RUN], [REMOTE, 'kept'], [REMOTE, 'online'], [`${REMOTE}/kept`, 'sub']]) {
    const mk = await direct('/api/files/manager?action=newfolder', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ path: parent, name }) });
    if (!mk.ok) throw new Error(`seeding ${name} failed (${mk.status})`);
  }
  for (const [dir, name, body] of [['kept', 'rapor.txt', 'first'], ['kept', 'run.sh', 'echo no'], ['kept/sub', 'deep.txt', 'deep'], ['online', 'far.txt', 'far']]) {
    const form = new FormData();
    form.append('path', `${REMOTE}/${dir}/`);
    form.append('file[]', new Blob([body], { type: 'text/plain' }), name);
    const up = await direct('/api/files/manager?action=upload', { method: 'POST', body: form });
    if (!up.ok) throw new Error(`seeding ${name} failed (${up.status})`);
  }

  const acc = await win.evaluate(async () => (await window.filexApp.getState()).accounts[0].id);
  check('with nothing kept there is nothing to open on', (await win.evaluate((a) => window.filexApp.offlineStorages(a), acc)) === null);
  await win.evaluate(([a, r]) => window.filexApp.syncKeep(a, r), [acc, `${REMOTE}/kept`]);
  const baselines = path.join(home, '.filex', 'sync', 'baseline');
  check('the folder is kept and its first sync has ended', await until(() => fs.existsSync(baselines) && fs.readdirSync(baselines).length > 0));
  const localDir = path.dirname(path.join(keptRoot, String(fs.readdirSync(keptRoot, { recursive: true }).find((f) => path.basename(String(f)) === 'rapor.txt'))));

  const has = (name) => win.evaluate((n) => [...document.querySelectorAll('.fe-list__name, .fe-grid__label')].some((e) => e.getAttribute('title') === n), name);
  const banner = win.locator('[data-testid="offline-banner"]');
  // A double click, the desktop window's way to open: one click selects.
  // Not within half a second of the one before: the explorer takes that for
  // the rest of the same click (FilePane OPEN_GUARD_MS).
  const openRow = async (name) => {
    await sleep(600);
    return rowEvent(win, name, ['dblclick']);
  };

  // ── the server goes away, and the window is opened anew ──
  line(false);
  // ⚠ Not location.reload() and waitForLoadState: the old document is loaded
  // already, so that wait ends before the new one has begun.
  await win.reload({ waitUntil: 'domcontentloaded' });
  check('the window opens on the explorer, not on "Can\'t reach"', await until(() => win.evaluate(() => !!document.querySelector('filex-explorer')), 40_000));
  await skipTour(win).catch(() => {});
  check('the way to the kept folder is there', await until(async () => {
    if (await has(RUN)) return true;
    if (await has(STORAGE)) await openRow(STORAGE);
    return false;
  }, 20_000));
  check('and the window says that the server is away', await until(() => banner.isVisible(), 20_000));
  await openRow(RUN);
  check('above it only the kept folder is listed', (await until(() => has('kept'), 20_000)) && !(await has('online')));
  await openRow('kept');
  check('the kept folder is listed whole', await until(async () => (await has('rapor.txt')) && (await has('sub')), 20_000));
  if (SHOTS) {
    fs.mkdirSync(SHOTS, { recursive: true });
    for (const scheme of ['light', 'dark']) {
      await app.evaluate(({ nativeTheme }, s) => { nativeTheme.themeSource = s; }, scheme);
      await win.emulateMedia({ colorScheme: scheme });
      await sleep(700);
      await win.screenshot({ path: path.join(SHOTS, `offline-${scheme}.png`) });
    }
  }

  const ask = (p) => win.evaluate(([a, r]) => window.filexApp.offlineOpen(a, r), [acc, `${REMOTE}/${p}`]);
  const logFile = await win.evaluate(() => window.filexApp.logPath());
  await openRow('rapor.txt');
  check('a double click opens the file on this computer', await until(() => fs.readFileSync(logFile, 'utf8').includes('[offline] opened with the system'), 10_000));
  check('a script is shown, never run', (await ask('kept/run.sh')) === 'shown');
  check('a file that is not kept is not here', (await ask('online/far.txt')) === 'not_here');
  check('nor is anything outside the kept folder', (await ask('kept/../../x.txt')) === 'not_here');

  // ── a change made meanwhile, and the server is back ──
  fs.writeFileSync(path.join(localDir, 'rapor.txt'), 'changed while offline');
  await sleep(3000);
  const onServer = async () => (await direct(`/api/files/manager?action=download&path=${encodeURIComponent(`${REMOTE}/kept/rapor.txt`)}`)).text();
  check('the server does not have it yet', (await onServer()) === 'first');
  const sameExplorer = () => win.evaluate(() => document.querySelector('filex-explorer')?.dataset.first === '1');
  // Back while something is open in the explorer, and gone again before it is
  // closed: the window still comes back by itself the time after.
  await win.evaluate(() => { document.querySelector('filex-explorer').dataset.first = '1'; });
  await win.keyboard.press('Control+k');
  const palette = win.locator('.fe-cmdp__list');
  check('something is open in the explorer', await until(() => palette.isVisible(), 10_000));
  line(true);
  check('the server is back', await until(async () => !(await banner.isVisible()), 40_000));
  await sleep(3000);
  check('what is open is not taken away', (await sameExplorer()) && (await palette.isVisible()));
  line(false);
  await sleep(12_000);
  await win.keyboard.press('Escape');
  line(true);
  check('back online, the change goes up', await until(async () => (await onServer()) === 'changed while offline', 120_000));
  check('the window comes back by itself', await until(async () => !(await sameExplorer()) && !(await banner.isVisible()) && (await has('rapor.txt')), 60_000));

  await direct('/api/files/manager?action=delete', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ items: [{ path: REMOTE, type: 'dir' }] }) }).catch(() => {});
  await app.close();
  relay.close();
  finish();
}

main().catch((e) => {
  console.error(e);
  process.exit(failures() || 1);
});
