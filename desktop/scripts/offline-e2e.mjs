// The window without a server: what this computer keeps is listed and opened,
// the rest says that it needs the server, and a change made meanwhile goes up
// when the server is back. Then the work without it: a new folder, a file
// added, a rename, a move and a deletion in the window, the list of what
// waits, what comes of a file changed on both sides, and a folder whose access
// was withdrawn.
//
// The app reaches the server through lib/relay.mjs, so the server is away for
// the window AND for the sync engine. No file is handed to a program (FILEX_TEST_NO_OPEN).
//
//   FILEX_SERVER (http://) / FILEX_EMAIL / FILEX_PASSWORD / FILEX_STORAGE, as
//   for the other scripts here. FILEX_SHOTS_DIR saves screenshots, light and
//   dark. scripts/chain/job/desktop.sh runs it on Linux for every release.

import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

import { DIRECT, hangUp, line } from './lib/relay.mjs';
// Not a static import: see lib/relay.mjs.
const { STORAGE, check, failures, finish, launchApp, rowEvent, setAccountLanguage, signIn, skipTour, sleep } = await import('./lib/harness.mjs');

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

  // The window's own frame follows the system while it runs, both ways, as the
  // explorer in it does.
  const darkFrame = () => win.evaluate(() => document.documentElement.classList.contains('dark'));
  for (const scheme of ['light', 'dark', 'light']) {
    await win.emulateMedia({ colorScheme: scheme });
    check(`the system turns ${scheme}, and the window's frame with it`, await until(async () => (await darkFrame()) === (scheme === 'dark'), 3000));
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

  await work();

  async function work() {
    const there = async (dir) => {
      const r = await (await direct(`/api/files/manager?action=index&path=${encodeURIComponent(`${REMOTE}/kept${dir}`)}`)).json();
      return Object.fromEntries((r.files ?? []).map((f) => [f.basename, f.id]));
    };
    const save = (rel, content) => direct('/api/files/save-text', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ path: `${REMOTE}/kept/${rel}`, content }) });
    const shot = async (name) => {
      if (!SHOTS) return;
      for (const scheme of ['light', 'dark']) {
        await app.evaluate(({ nativeTheme }, s) => { nativeTheme.themeSource = s; }, scheme);
        await win.emulateMedia({ colorScheme: scheme });
        await sleep(700);
        await win.screenshot({ path: path.join(SHOTS, `${name}-${scheme}.png`) });
      }
    };
    const dialog = win.locator('.fe-modal:visible, [role="dialog"]:visible').last();
    const submit = async (text) => {
      if (text !== undefined) {
        await dialog.locator('input.fe-input').first().fill(text);
        await sleep(200);
      }
      await dialog.locator('.fe-btn--primary, .fe-btn--danger').last().click();
      await sleep(400);
    };
    const act = async (name, verb) => {
      await rowEvent(win, name, ['contextmenu']);
      await win.locator('[role="menuitem"]:visible', { hasText: verb }).first().click();
      await sleep(400);
    };

    for (const n of ['both.txt', 'gone.txt', 'move.txt', 'name.txt']) await save(n, `first ${n}`);
    await save('name.txt', 'second name.txt');
    check('more files are kept here', await until(() => ['both.txt', 'gone.txt', 'move.txt', 'name.txt'].every((n) => fs.existsSync(path.join(localDir, n)))));
    await sleep(3000);
    const ids = await there('');
    if (!(await until(() => has('name.txt'), 30_000))) await win.reload({ waitUntil: 'domcontentloaded' });

    line(false);
    await win.reload({ waitUntil: 'domcontentloaded' });
    await until(() => banner.isVisible(), 40_000);
    await skipTour(win).catch(() => {});
    for (const [into, seen] of [[STORAGE, RUN], [RUN, 'kept'], ['kept', 'name.txt']]) {
      await until(async () => {
        if (await has(seen)) return true;
        if (await has(into)) await openRow(into);
        return has(seen);
      }, 20_000);
    }
    await act('name.txt', 'Rename');
    await submit('renamed.txt');
    check('renamed on the disk at once', await until(() => fs.existsSync(path.join(localDir, 'renamed.txt')) && !fs.existsSync(path.join(localDir, 'name.txt')), 10_000));
    check('and in the window', await until(() => has('renamed.txt'), 10_000));
    await act('renamed.txt', 'Rename');
    await submit('both.txt');
    check('a taken name is refused in the dialog', await until(() => win.locator('[data-testid="rename-error"]').isVisible(), 10_000));
    await shot('offline-name-taken');
    await win.keyboard.press('Escape');

    await act('move.txt', 'Move to');
    await win.locator('[data-testid="destpicker-row-sub"]').dblclick().catch(() => {});
    await until(() => win.locator('.fe-destpick__crumb.is-current', { hasText: 'sub' }).isVisible(), 5000);
    await shot('offline-move-to');
    await submit();
    check('moved into a folder', await until(() => fs.existsSync(path.join(localDir, 'sub', 'move.txt')), 10_000));

    await act('gone.txt', 'Delete');
    await sleep(300);
    await shot('offline-delete');
    await submit();
    check('deleted here', await until(() => !fs.existsSync(path.join(localDir, 'gone.txt')), 10_000));

    await win.locator('.fe-list, .fe-grid').first().click({ position: { x: 5, y: 5 } }).catch(() => {});
    await win.keyboard.press('Shift+N');
    await sleep(500);
    await submit('Yeni klasör');
    check('a new folder', await until(() => fs.existsSync(path.join(localDir, 'Yeni klasör')), 10_000));

    const mine = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'filex-add-')), 'both.txt');
    fs.writeFileSync(mine, 'added');
    await win.locator('input[type="file"]').first().setInputFiles(mine);
    check('a file added beside one of that name', await until(() => fs.existsSync(path.join(localDir, 'both (2).txt')), 10_000));
    check('and the other one is as it was', fs.readFileSync(path.join(localDir, 'both.txt'), 'utf8') === 'first both.txt');
    fs.writeFileSync(path.join(localDir, 'both.txt'), 'mine');

    const count = win.locator('[data-testid="offline-waiting-open"]');
    // renamed, moved, deleted, new folder, added, changed
    check('the strip counts what waits', await until(async () => (await count.textContent().catch(() => ''))?.trim() === '6 waiting', 20_000), await count.textContent().catch(() => 'no count'));
    await shot('offline-waiting-strip');
    check('and no pass that could not reach the server is a failed row', (await win.locator('.fe-opc__badge').count()) === 0);
    await count.click();
    const lines = win.locator('[data-testid="offline-waiting"] [data-waiting]');
    check('the list has them', await until(async () => (await lines.count()) === 6, 10_000), `${await lines.count()}`);
    await shot('offline-waiting-list');
    await win.keyboard.press('Escape');
    check('the server has none of it', (await there(''))['name.txt'] === ids['name.txt'] && (await there(''))['gone.txt'] === ids['gone.txt']);

    // Somebody else, meanwhile.
    await save('both.txt', 'theirs');
    line(true);
    check('back online the renamed file is the same file there', await until(async () => (await there(''))['renamed.txt'] === ids['name.txt'], 120_000));
    check('and the moved one', await until(async () => (await there('/sub'))['move.txt'] === ids['move.txt'], 60_000));
    check('the deleted one is deleted, the new ones are there', await until(async () => {
      const t = await there('');
      return !t['gone.txt'] && !!t['Yeni klasör'] && !!t['both (2).txt'];
    }, 60_000));
    const v = await (await direct(`/api/files/versions/?node_id=${ids['name.txt']}`)).json();
    check('its versions went with it', (v.versions ?? []).length > 0, JSON.stringify(v).slice(0, 200));
    const text = async (n) => (await direct(`/api/files/manager?action=download&path=${encodeURIComponent(`${REMOTE}/kept/${n}`)}`)).text();
    check('changed on both sides: both are there', await until(async () => {
      const t = Object.keys(await there(''));
      const copy = t.find((n) => n.includes('server copy'));
      return !!copy && (await text('both.txt')) === 'mine' && (await text(copy)) === 'theirs';
    }, 60_000));
    const attention = win.locator('[data-testid="offline-attention"]');
    check('and the window says that it needs attention', await until(() => attention.isVisible(), 60_000));
    await shot('offline-attention');
    await win.locator('[data-testid="offline-attention-open"]').click();
    await sleep(500);
    await shot('offline-attention-list');
    check('with the reason', (await win.locator('[data-problem="both_kept"]').textContent()).includes('Both are kept'));
    await win.keyboard.press('Escape');
    const asked = await win.evaluate((a) => window.filexApp.offlinePending(a, false), acc);
    for (const i of asked.items) await win.evaluate(([a, o]) => window.filexApp.offlineDo(a, o), [acc, { op: 'dismiss', pair: i.pair, seq: i.seq }]);
    check('read, it is gone', await until(async () => !(await attention.isVisible()), 20_000));

    // ── the same in Turkish, with every sentence of the list ──
    await setAccountLanguage(win, 'tr');
    await until(async () => (await win.locator('html').getAttribute('lang')) === 'tr', 10_000);
    line(false);
    await win.reload({ waitUntil: 'domcontentloaded' });
    await until(() => banner.isVisible(), 40_000);
    await skipTour(win).catch(() => {});
    for (const [into, seen] of [[STORAGE, RUN], [RUN, 'kept'], ['kept', 'renamed.txt']]) {
      await until(async () => {
        if (await has(seen)) return true;
        if (await has(into)) await openRow(into);
        return has(seen);
      }, 20_000);
    }
    check('the strip speaks Turkish', (await banner.textContent()).includes('Sunucuya ulaşılamıyor'), await banner.textContent());
    await act('renamed.txt', 'Yeniden adlandır');
    await submit('both.txt');
    await until(() => win.locator('[data-testid="rename-error"]').isVisible(), 10_000);
    await shot('tr-name-taken');
    await submit('son.txt');
    check('renamed again', await until(() => fs.existsSync(path.join(localDir, 'son.txt')), 10_000));
    await act('both (2).txt', 'Sil');
    await sleep(300);
    await shot('tr-delete');
    await submit();
    await until(() => !fs.existsSync(path.join(localDir, 'both (2).txt')), 10_000);
    fs.writeFileSync(path.join(localDir, 'rapor.txt'), 'yine');
    const intents = path.join(home, '.filex', 'sync', 'intents');
    const file = path.join(intents, fs.readdirSync(intents).find((f) => f.endsWith('.json')));
    const kept = JSON.parse(fs.readFileSync(file, 'utf8'));
    const codes = ['name_taken_there', 'gone_there', 'refused_there', 'folder_made_again', 'both_kept', 'came_back', 'kept_edit', 'delete_refused', 'name_taken_undone'];
    kept.problems = codes.map((code, i) => ({ seq: 1000 + i, path: `sub/öğe ${i + 1}.txt`, name: 'öğe (2).txt', code, at: new Date().toISOString() }));
    kept.next = 2000;
    fs.writeFileSync(file, JSON.stringify(kept));
    check('the strip counts what waits, not what is over', await until(async () => (await count.textContent().catch(() => ''))?.trim() === '3 bekliyor', 20_000), await count.textContent().catch(() => 'no count'));
    await shot('tr-waiting-strip');
    await count.click();
    check('three wait and nine are explained', await until(async () => (await lines.count()) === 12, 20_000), `${await lines.count()}`);
    await shot('tr-waiting-list');
    const told = await win.locator('[data-testid="offline-waiting"]').innerText();
    check('each in a sentence', !/offline\.|_there|_back/.test(told), told);
    await lines.last().scrollIntoViewIfNeeded();
    await shot('tr-waiting-list-end');
    await win.keyboard.press('Escape');
    await win.evaluate(async (a) => {
      for (const i of (await window.filexApp.offlinePending(a, false)).items) if (i.seq) await window.filexApp.offlineDo(a, { op: 'dismiss', pair: i.pair, seq: i.seq });
    }, acc);
    line(true);
    check('back online it is all sent', await until(async () => {
      const t = await there('');
      return t['son.txt'] === ids['name.txt'] && !t['both (2).txt'] && (await text('rapor.txt')) === 'yine';
    }, 120_000));
    await setAccountLanguage(win, 'en');

    // ── access that was withdrawn ──
    const access = path.join(home, '.filex', 'sync', 'access');
    line(false);
    for (const f of fs.readdirSync(access)) fs.writeFileSync(path.join(access, f), '{"refused":true}');
    const list = await win.evaluate(([a, r]) => window.filexApp.offlineList(a, r), [acc, `${REMOTE}/kept`]);
    const said = await win.evaluate(([a, r]) => window.filexApp.offlineDo(a, { op: 'mkdir', path: `${r}/kept/x` }), [acc, REMOTE]);
    check('a folder the server refused is not shown from the disk', list.kind === 'not_here', JSON.stringify(list));
    check('nor changed', said.ok === false && !fs.existsSync(path.join(localDir, 'x')), JSON.stringify(said));
    check('and its files are still there', fs.existsSync(path.join(localDir, 'son.txt')));
    line(true);
  }

  await direct('/api/files/manager?action=delete', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ items: [{ path: REMOTE, type: 'dir' }] }) }).catch(() => {});
  await app.close();
  hangUp();
  finish();
}

main().catch((e) => {
  console.error(e);
  process.exit(failures() || 1);
});
