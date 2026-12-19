// Drives "Keep on this computer" end to end against a REAL filex server.
//
// ⚠ No OS-level input. Playwright talks to the renderer; the operator keeps
// their mouse and keyboard. The two native dialogs this flow opens (the root
// folder picker, the unkeep question) are OS chrome no automation can reach,
// so the same env flag that suppresses the browser answers them — the run
// still drives the REAL handlers.
//
// What this proves that no unit test can: the shared explorer's folder menu
// reaches the desktop shell, the shell registers a pair under ONE account
// root, the watcher picks that pair up WITHOUT a restart (the pair list is
// re-read between rounds), files actually land on disk, a kept parent absorbs
// a kept child, a server path that climbs out of the root is refused, and
// unkeeping can leave the local copy alone. And "Sync this folder…" (#481)
// pairs a folder with one picked OUTSIDE the account root, through the same
// IPC as App settings' "Sync a folder…". And "Sync this file…" (#510, GitHub
// #188) pairs ONE file into a folder picked on this computer, under its own
// name, and nothing else of its server folder comes with it.
//
// And an account's own folder kept by itself (#483): named after its owner on
// the disk (the engine's choice, `filex sync keep-name`), and kept again after
// "Keep online only" left the local copy, the folder that copy is in is taken
// over - not a second one beside it, and nothing downloaded a second time.
// The fixture is made on the server the run is given: sign-up with Settings →
// New accounts' own folder switched on for the run and put back after.
//
// Run: node scripts/keep-e2e.mjs
// Env: FILEX_SERVER, FILEX_EMAIL, FILEX_PASSWORD, FILEX_STORAGE. The account is
// the platform's administrator (the own-folder phase switches sign-up on for
// the run), on a single-tenant server with password sign-in.

import { randomBytes } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { DESKTOP, STORAGE, api, check, finish, launchApp, rowEvent, signIn, skipTour, sleep } from './lib/harness.mjs';

const DIR = 'keep-e2e';
const REMOTE = `${STORAGE}://${DIR}`;
const SUB = `${REMOTE}/sub`;
// A second folder, never kept as a whole — it carries the single FILE keep and
// proves an untouched folder stays online-only.
const OTHER = 'keep-e2e-other';
const OTHER_REMOTE = `${STORAGE}://${OTHER}`;
// #481 - synced through "Sync this folder…" into a folder the person picks.
const PICK = 'keep-e2e-pick';
const PICK_REMOTE = `${STORAGE}://${PICK}`;
// #510 - one file of this folder synced through "Sync this file…"; its
// neighbour stays on the server.
const FILEONE = 'keep-e2e-file';
const FILEONE_REMOTE = `${STORAGE}://${FILEONE}`;
// #483 - the parent the run's own folders are made in, and their owner. The
// owner's name is a plain one every OS holds as it is, so the leaf the engine
// must choose IS that name: nothing of the naming rule is written here.
const HOMES = 'keep-e2e-homes';
const HOMES_REMOTE = `${STORAGE}://${HOMES}`;
const RUN = randomBytes(4).toString('hex');
const OWNER = { name: `Keep Owner ${RUN}`, email: `keep-owner-${RUN}@example.test`, password: `Kp-${randomBytes(12).toString('hex')}-9z` };

// Where the app will mirror. Handed over as the answer to the root picker, so
// the first keep does not stop at a dialog.
const root = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-keeproot-'));
// The root is MOVED to this one later; the picker hook hands out one answer
// per prompt, in order.
// ⚠ Set FILEX_TEST_ROOT2_BASE to a path on ANOTHER DRIVE to exercise the
// cross-device move: rename() cannot cross devices (EXDEV), and moving the
// root to a second disk is the usual reason to move it at all.
const root2 = fs.mkdtempSync(path.join(process.env.FILEX_TEST_ROOT2_BASE || os.tmpdir(), 'filex-keeproot2-'));
// A third answer for the picker: a folder INSIDE the new root, which the move
// must refuse rather than half-apply.
const nestedRoot = path.join(root2, 'nested');
// The fourth answer: where "Sync this folder…" is told to sync, anywhere on
// the computer (outside the account root on purpose).
const pickedDir = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-picked-'));
// The fifth: the folder "Sync this file…" keeps its file in.
const fileDir = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-filepick-'));
const UNKEEP_CHOICE = process.env.FILEX_TEST_DIALOG_CHOICE ?? '1';

const cli = path.join(DESKTOP, 'build', 'bin', process.platform === 'win32' ? 'filex.exe' : 'filex');
if (!fs.existsSync(cli)) {
  console.log(`FAIL  the CLI must be built first — run \`pnpm run fetch-cli\` (looked in ${cli})`);
  process.exit(1);
}

const { app } = await launchApp({
  env: {
    FILEX_TEST_PICK_DIR: [root, root2, nestedRoot, pickedDir, fileDir].join(path.delimiter),
    // The unkeep question: 0 = move the local copy to the Trash, 1 = leave it.
    // Both branches matter, so the run takes the answer from the environment
    // and asserts whichever one it was given.
    FILEX_TEST_DIALOG_CHOICE: UNKEEP_CHOICE,
  },
});

/** Labels of the context menu currently open, innermost text nodes only. */
async function menuLabels(win) {
  return win.evaluate(() => {
    const menu = document.querySelector('[role="menu"]');
    if (!menu) return [];
    return [...menu.querySelectorAll('*')]
      .filter((e) => e.children.length === 0 && (e.textContent ?? '').trim())
      .map((e) => e.textContent.trim());
  });
}

async function openMenuOn(win, name) {
  // A right click selects the row and opens its menu; a left click first would
  // OPEN it (issue #26).
  return rowEvent(win, name, ['contextmenu']);
}

async function clickMenuItem(win, label) {
  const clicked = await win.evaluate((l) => {
    const menu = document.querySelector('[role="menu"]');
    const it = [...(menu?.querySelectorAll('*') ?? [])].find(
      (e) => e.children.length === 0 && e.textContent?.trim() === l);
    if (!it) return false;
    it.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    return true;
  }, label);
  await win.waitForTimeout(900);
  return clicked;
}

const pairsOf = (st) => (st.syncFolders ?? []).map((p) => `${p.remotePath} -> ${p.localPath}`);

const jsonOf = async (res, what) => {
  if (!res.ok) throw new Error(`${what}: ${res.status} ${(await res.text().catch(() => '')).slice(0, 160)}`);
  return res.json();
};
const listOf = (body, key) => (Array.isArray(body) ? body : (body?.[key] ?? body?.items ?? []));

/** Settings → New accounts as the run found it, to put back. */
let newAccountsBefore = null;

/** A new account with a folder of its own, made the way the server makes
 *  them (a sign-up with the setting on); the folder's wire path. */
async function makeOwnFolder() {
  const storages = listOf(await jsonOf(await api('/api/admin/storages', {}, token), 'storages'), 'storages');
  const storage = storages.find((s) => s.name === STORAGE);
  if (!storage) throw new Error(`no storage named ${STORAGE}`);
  newAccountsBefore = await jsonOf(await api('/api/admin/new-accounts', {}, token), 'new accounts');
  await jsonOf(await api('/api/admin/new-accounts', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      registration: { enabled: true, approval: false, verify_email: false },
      folder: { storage_id: storage.id, parent: HOMES },
    }),
  }, token), 'switching on sign-up with an own folder');
  await jsonOf(await api('/api/auth/register', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ email: OWNER.email, password: OWNER.password, display_name: OWNER.name, locale: 'en' }),
  }), 'sign-up');
  // The administrator sees the folder by its owner's name (capabilities
  // home_folders): the same answer the engine names it from.
  const caps = await jsonOf(await api('/api/capabilities', {}, token), 'capabilities');
  const home = Object.entries(caps.home_folders ?? {}).find(([, label]) => label === OWNER.name)?.[0];
  if (!home?.startsWith(`${HOMES_REMOTE}/`)) throw new Error(`the new account's folder is not named by the server (${JSON.stringify(caps.home_folders ?? {})})`);
  return home;
}

async function upload(dir, name, body) {
  const form = new FormData();
  form.append('path', `${dir}/`);
  form.append('file[]', new Blob([body], { type: 'text/plain' }), name);
  const up = await api('/api/files/manager?action=upload', { method: 'POST', body: form }, token);
  if (!up.ok) throw new Error(`uploading ${name} failed (${up.status})`);
}

async function waitFor(file, ms) {
  for (let waited = 0; waited < ms && !fs.existsSync(file); waited += 2000) await sleep(2000);
  return fs.existsSync(file);
}

/**
 * #483: an account's own folder kept by itself is named after its owner here,
 * and Keep → "Keep online only" leaving the copy → Keep again takes over the
 * folder the first Keep left (0.69's integration build opened `<name> (<uid8>)`
 * beside it and downloaded everything a second time).
 */
async function keepOwnFolder(win, accountId) {
  let home;
  try {
    home = await makeOwnFolder();
  } catch (e) {
    check(`an account's own folder can be made on this server for the run (${e?.message ?? e})`, false);
    return;
  }
  const uid = home.slice(home.lastIndexOf('/') + 1);
  const parent = path.join(root, STORAGE, ...home.slice(`${STORAGE}://`.length).split('/').slice(0, -1));
  const local = path.join(parent, OWNER.name);
  const keep = () => win.evaluate(([id, remote]) => window.filexApp.syncKeep(id, remote), [accountId, home]);
  const state = () => win.evaluate(() => window.filexApp.getState());
  const pairsOfHome = (st) => st.syncFolders.filter((p) => p.remotePath === home);

  await upload(home, 'mine.txt', 'kept once\n');
  await keep();
  let st = await state();
  check("an own folder kept by itself is named after its owner here, and keeps its uid on the wire",
    pairsOfHome(st).length === 1 && pairsOfHome(st)[0].localPath === local, pairsOf(st).join(' | '));
  check('nothing is made under its uid', !fs.existsSync(path.join(parent, uid)));
  const mine = path.join(local, 'mine.txt');
  check('its files land in the folder of that name', await waitFor(mine, 120_000));

  await keep();
  st = await state();
  check('keeping it again while kept changes nothing', pairsOfHome(st).length === 1 && pairsOfHome(st)[0].localPath === local,
    pairsOf(st).join(' | '));

  // "Keep online only", leaving the local copy: what the menu's second
  // answer does (removeSync is the same call, whatever this run's
  // FILEX_TEST_DIALOG_CHOICE says for the unkeep phase further down).
  const before = fs.statSync(mine, { bigint: true });
  await win.evaluate((id) => window.filexApp.removeSync(id), pairsOfHome(st)[0].id);
  st = await state();
  check('leaving the local copy ends the pair and keeps the folder', pairsOfHome(st).length === 0 && fs.existsSync(mine),
    pairsOf(st).join(' | '));

  await keep();
  st = await state();
  const marked = path.join(parent, `${OWNER.name} (${uid.slice(0, 8)})`);
  check('kept again, it takes over the folder the first Keep left - not a second one beside it',
    pairsOfHome(st).length === 1 && pairsOfHome(st)[0].localPath === local && !fs.existsSync(marked),
    `${pairsOf(st).join(' | ')} | marked=${fs.existsSync(marked)}`);
  // A file added now proves the new pair has had a pass; the one already
  // there was compared on it, not downloaded again.
  await upload(home, 'later.txt', 'after the second keep\n');
  check('the new pair syncs into that folder', await waitFor(path.join(local, 'later.txt'), 120_000));
  const after = fs.statSync(mine, { bigint: true });
  check('what the first Keep brought is not downloaded a second time',
    after.ino === before.ino && after.mtimeNs === before.mtimeNs,
    `ino ${before.ino} -> ${after.ino}, mtime ${before.mtimeNs} -> ${after.mtimeNs}`);

  // Out of the way of the phases below: they count the pairs and sweep the
  // account root when it moves.
  st = await state();
  for (const p of pairsOfHome(st)) await win.evaluate((id) => window.filexApp.removeSync(id), p.id);
  fs.rmSync(parent, { recursive: true, force: true });
}

/** Puts back what makeOwnFolder changed on the server. */
async function dropOwnFolder() {
  if (newAccountsBefore) {
    await api('/api/admin/new-accounts', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ registration: newAccountsBefore.registration, folder: newAccountsBefore.folder ?? null }),
    }, token).catch(() => {});
  }
  const users = listOf(await api('/api/admin/users', {}, token).then((r) => (r.ok ? r.json() : [])).catch(() => []), 'users');
  const owner = users.find((u) => u.email === OWNER.email);
  if (owner) await api(`/api/admin/users/${owner.id}`, { method: 'DELETE' }, token).catch(() => {});
  await api('/api/files/manager?action=delete', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ items: [{ path: HOMES_REMOTE, type: 'dir' }] }),
  }, token).catch(() => {});
}

let token = null;
try {
  const { win, adminToken } = await signIn(app, { label: 'filex desktop — keep e2e' });
  token = adminToken;
  check('signed in', true);

  // ── fixtures: a folder with a file, and a subfolder with another ──
  await api('/api/files/manager?action=delete', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ items: [{ path: REMOTE, type: 'dir' }] }),
  }, token).catch(() => {});
  await api('/api/files/manager?action=delete', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ items: [{ path: OTHER_REMOTE, type: 'dir' }] }),
  }, token).catch(() => {});
  await api('/api/files/manager?action=delete', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ items: [{ path: PICK_REMOTE, type: 'dir' }] }),
  }, token).catch(() => {});
  await api('/api/files/manager?action=delete', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ items: [{ path: FILEONE_REMOTE, type: 'dir' }] }),
  }, token).catch(() => {});
  for (const [parent, name] of [[`${STORAGE}://`, DIR], [REMOTE, 'sub'], [`${STORAGE}://`, OTHER], [`${STORAGE}://`, PICK], [`${STORAGE}://`, FILEONE]]) {
    const mk = await api('/api/files/manager?action=newfolder', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: parent, name }),
    }, token);
    if (!mk.ok) throw new Error(`seeding ${parent}${name} failed (${mk.status})`);
  }
  for (const [dir, name, body] of [
    [REMOTE, 'notes.md', '# kept\n'],
    [SUB, 'deep.txt', 'inside\n'],
    [OTHER_REMOTE, 'solo.txt', 'just me\n'],
    [OTHER_REMOTE, 'ignored.txt', 'not kept\n'],
    [PICK_REMOTE, 'picked.txt', 'synced where I chose\n'],
    [FILEONE_REMOTE, 'app.conf', 'setting = 1\n'],
    [FILEONE_REMOTE, 'other.conf', 'stays on the server\n'],
  ]) {
    const form = new FormData();
    form.append('path', `${dir}/`);
    form.append('file[]', new Blob([body], { type: 'text/plain' }), name);
    const up = await api('/api/files/manager?action=upload', { method: 'POST', body: form }, token);
    if (!up.ok) throw new Error(`seeding ${name} failed (${up.status})`);
  }

  await skipTour(win);
  const accountId = await win.evaluate(async () => (await window.filexApp.getState()).accounts[0].id);

  // ── an account's own folder, kept by itself (#483) ──────────────
  // Before every other keep: it is the one that asks for the account root.
  await keepOwnFolder(win, accountId);

  // ── a kept child, made before the parent, to be absorbed later ────
  await win.evaluate(([acc, remote]) => window.filexApp.syncKeep(acc, remote), [accountId, SUB]);
  await win.waitForTimeout(500);
  let st = await win.evaluate(() => window.filexApp.getState());
  const subLocal = path.join(root, STORAGE, DIR, 'sub');
  check('keeping a subfolder pairs it under the account root',
    st.syncFolders.some((p) => p.remotePath === SUB && p.localPath === subLocal), pairsOf(st).join(' | '));
  check('the root picker answered once and was remembered',
    st.accounts[0].syncRoot === root || st.syncFolders.length > 0);

  // ── the menu, on the real listing ────────────────────────────────
  await win.evaluate(() => window.location.reload());
  await win.waitForLoadState('domcontentloaded');
  await win.waitForTimeout(2500);
  await skipTour(win);
  await openMenuOn(win, DIR);
  let labels = await menuLabels(win);
  check('a folder menu offers keeping it on this computer',
    labels.includes('Keep on this computer'), labels.join(' | '));

  check('the menu entry starts the keep', await clickMenuItem(win, 'Keep on this computer'));
  await win.waitForTimeout(1200);
  st = await win.evaluate(() => window.filexApp.getState());
  const parentLocal = path.join(root, STORAGE, DIR);
  const covering = st.syncFolders.filter((p) => p.remotePath === REMOTE || p.remotePath === SUB);
  check('keeping the parent leaves exactly one pair — the child was absorbed',
    covering.length === 1 && covering[0].remotePath === REMOTE && covering[0].localPath === parentLocal,
    pairsOf(st).join(' | '));

  // ── the watcher was already running: no restart, next round picks it up ──
  const wantFiles = [path.join(parentLocal, 'notes.md'), path.join(parentLocal, 'sub', 'deep.txt')];
  let waited = 0;
  while (waited < 120_000 && !wantFiles.every((f) => fs.existsSync(f))) {
    await sleep(2000);
    waited += 2000;
  }
  check('the kept folder really fills up on disk (watcher picked the new pair up live)',
    wantFiles.every((f) => fs.existsSync(f)), `${Math.round(waited / 1000)}s: ` +
    wantFiles.map((f) => `${path.basename(f)}=${fs.existsSync(f)}`).join(' '));

  // ── menu states: kept parent, inherited child ────────────────────
  await openMenuOn(win, DIR);
  labels = await menuLabels(win);
  check('a kept folder is not offered again, and offers the way back',
    !labels.includes('Keep on this computer') && labels.includes('Keep online only')
      && labels.includes('Open local folder'), labels.join(' | '));

  await rowEvent(win, DIR, ['dblclick']);
  await win.waitForTimeout(1600);
  await openMenuOn(win, 'sub');
  labels = await menuLabels(win);
  check('a folder inside a kept parent says so instead of pretending it is separate',
    labels.includes('Kept on this computer with its parent'), labels.join(' | '));

  // ── a server path that climbs out of the mirror root is refused ──
  const escape = await win.evaluate(([acc, remote]) =>
    window.filexApp.syncKeep(acc, remote).then(() => 'accepted', (e) => String(e?.message ?? e)),
  [accountId, `${STORAGE}://../../filex-escape`]);
  st = await win.evaluate(() => window.filexApp.getState());
  const outside = path.resolve(root, '..', 'filex-escape');
  check('a remote that climbs out of the root is refused, and nothing is created outside it',
    escape !== 'accepted' && !st.syncFolders.some((p) => p.remotePath.includes('..')) && !fs.existsSync(outside),
    escape);


  // ── availability badges ──────────────────────────────────────────
  // Back to the storage listing first: the checks below are about rows that
  // live there, and the previous phase walked INTO the kept folder.
  await win.evaluate(() => window.location.reload());
  await win.waitForLoadState('domcontentloaded');
  await win.waitForTimeout(2500);
  await skipTour(win);
  const badgeOf = (name) => win.evaluate((n) => {
    const el = [...document.querySelectorAll('.fe-list__name, .fe-grid__label')]
      .find((e) => e.getAttribute('title') === n);
    const b = el?.querySelector('.fe-keepbadge');
    return b ? ([...b.classList].find((c) => c.startsWith('fe-keepbadge--')) ?? null) : null;
  }, name);

  check('a kept folder wears the kept badge', (await badgeOf(DIR)) === 'fe-keepbadge--kept',
    String(await badgeOf(DIR)));
  check('an untouched folder is marked online-only',
    (await badgeOf(OTHER)) === 'fe-keepbadge--cloud', String(await badgeOf(OTHER)));

  // ── a single FILE can be kept ────────────────────────────────────
  await rowEvent(win, OTHER, ['dblclick']);
  await win.waitForTimeout(1600);
  await openMenuOn(win, 'solo.txt');
  let fileLabels = await menuLabels(win);
  check('a file offers to be kept too', fileLabels.includes('Keep on this computer'), fileLabels.join(' | '));
  check('keeping the file starts it', await clickMenuItem(win, 'Keep on this computer'));
  await win.waitForTimeout(1200);
  st = await win.evaluate(() => window.filexApp.getState());
  const soloLocal = path.join(root, STORAGE, OTHER, 'solo.txt');
  const solo = st.syncFolders.find((p) => p.remotePath === `${STORAGE}://${OTHER}/solo.txt`);
  check('the file is paired as a FILE, at its mirror path',
    !!solo && solo.localPath === soloLocal, pairsOf(st).join(' | '));

  waited = 0;
  while (waited < 90_000 && !fs.existsSync(soloLocal)) {
    await sleep(2000);
    waited += 2000;
  }
  check('the kept file lands on disk — and nothing else from its folder',
    fs.existsSync(soloLocal) && !fs.existsSync(path.join(root, STORAGE, OTHER, 'ignored.txt')),
    `${Math.round(waited / 1000)}s`);

  // ── the mirror root can be moved, and pairs survive it ───────────
  const before = (await win.evaluate(() => window.filexApp.getState())).syncFolders.length;
  await win.evaluate((acc) => window.filexApp.setSyncRoot(acc), accountId);
  await win.waitForTimeout(2500);
  st = await win.evaluate(() => window.filexApp.getState());
  check('the account now mirrors under the new root', st.accounts[0].syncRoot === root2,
    String(st.accounts[0].syncRoot));
  check('every pair survived the move — none silently unpaired',
    st.syncFolders.length === before, `${st.syncFolders.length} vs ${before}: ${pairsOf(st).join(' | ')}`);
  check('the pairs point INTO the new root',
    st.syncFolders.every((p) => p.localPath.startsWith(root2)), pairsOf(st).join(' | '));
  check('the files moved with them',
    fs.existsSync(path.join(root2, STORAGE, DIR, 'notes.md'))
      && fs.existsSync(path.join(root2, STORAGE, OTHER, 'solo.txt')),
    `${fs.existsSync(path.join(root2, STORAGE, DIR, 'notes.md'))} ${fs.existsSync(path.join(root2, STORAGE, OTHER, 'solo.txt'))}`);
  // A root inside the current one cannot be moved into itself — refused, and
  // nothing is touched on the way to finding that out.
  fs.mkdirSync(nestedRoot, { recursive: true });
  const beforeNested = pairsOf(await win.evaluate(() => window.filexApp.getState())).join(' | ');
  await win.evaluate((acc) => window.filexApp.setSyncRoot(acc), accountId);
  await win.waitForTimeout(1500);
  st = await win.evaluate(() => window.filexApp.getState());
  check('a root inside the current one is refused, and the pairs are left alone',
    st.accounts[0].syncRoot === root2 && pairsOf(st).join(' | ') === beforeNested,
    `${st.accounts[0].syncRoot} | ${pairsOf(st).join(' | ')}`);

  check('the emptied storage folder under the old root is swept, the root itself left alone',
    !fs.existsSync(path.join(root, STORAGE)) && fs.existsSync(root),
    `${fs.existsSync(path.join(root, STORAGE))} ${fs.existsSync(root)}`);

  // ── "Sync this folder…": a folder synced where the person picks (#481) ──
  await win.evaluate(() => window.location.reload());
  await win.waitForLoadState('domcontentloaded');
  await win.waitForTimeout(2500);
  await skipTour(win);
  await openMenuOn(win, DIR);
  labels = await menuLabels(win);
  check('a folder synced already is not offered "Sync this folder…"',
    !labels.includes('Sync this folder…'), labels.join(' | '));
  await openMenuOn(win, OTHER);
  labels = await menuLabels(win);
  check('nor a folder with something synced inside it',
    !labels.includes('Sync this folder…'), labels.join(' | '));
  await openMenuOn(win, PICK);
  labels = await menuLabels(win);
  check('a folder nothing synced covers offers "Sync this folder…" beside Keep',
    labels.includes('Sync this folder…') && labels.includes('Keep on this computer'), labels.join(' | '));
  check('the entry opens the add-a-synced-folder flow', await clickMenuItem(win, 'Sync this folder…'));
  await win.waitForTimeout(1200);
  st = await win.evaluate(() => window.filexApp.getState());
  check('the folder is paired with the one picked on this computer, not under the account root',
    st.syncFolders.some((p) => p.remotePath === PICK_REMOTE && p.localPath === pickedDir), pairsOf(st).join(' | '));
  const pickedFile = path.join(pickedDir, 'picked.txt');
  waited = 0;
  while (waited < 90_000 && !fs.existsSync(pickedFile)) {
    await sleep(2000);
    waited += 2000;
  }
  check('its files land in the picked folder', fs.existsSync(pickedFile), `${Math.round(waited / 1000)}s`);
  await openMenuOn(win, PICK);
  labels = await menuLabels(win);
  check('synced, it offers the way back like a kept folder',
    !labels.includes('Sync this folder…') && labels.includes('Keep online only'), labels.join(' | '));

  // ── "Sync this file…": one file synced where the person picks (#510) ──
  await rowEvent(win, FILEONE, ['dblclick']);
  await win.waitForTimeout(1600);
  await openMenuOn(win, 'app.conf');
  labels = await menuLabels(win);
  check('a file nothing synced covers offers "Sync this file…" beside Keep',
    labels.includes('Sync this file…') && labels.includes('Keep on this computer'), labels.join(' | '));
  check('the entry opens the sync flow for that file', await clickMenuItem(win, 'Sync this file…'));
  await win.waitForTimeout(1200);
  st = await win.evaluate(() => window.filexApp.getState());
  const fileLocal = path.join(fileDir, 'app.conf');
  check('the file is paired under its own name in the folder picked on this computer',
    st.syncFolders.some((p) => p.remotePath === `${FILEONE_REMOTE}/app.conf` && p.localPath === fileLocal),
    pairsOf(st).join(' | '));
  waited = 0;
  while (waited < 90_000 && !fs.existsSync(fileLocal)) {
    await sleep(2000);
    waited += 2000;
  }
  check('the file lands in the picked folder - and its neighbour does not',
    fs.existsSync(fileLocal) && fs.readFileSync(fileLocal, 'utf8') === 'setting = 1\n'
      && !fs.existsSync(path.join(fileDir, 'other.conf')),
    `${Math.round(waited / 1000)}s ${fs.readdirSync(fileDir).join(',')}`);
  await openMenuOn(win, 'app.conf');
  labels = await menuLabels(win);
  check('synced, the file offers the way back and not the sync again',
    !labels.includes('Sync this file…') && labels.includes('Keep online only'), labels.join(' | '));
  await openMenuOn(win, 'other.conf');
  labels = await menuLabels(win);
  check('its neighbour is still offered "Sync this file…"', labels.includes('Sync this file…'), labels.join(' | '));

  // ── unkeep, choosing to leave the local copy ─────────────────────
  // Back to the parent listing. A reload rather than history.back(): the
  // shell mounts the explorer fresh, which is also one more proof that the
  // kept state survives a restart of the window.
  await win.evaluate(() => window.location.reload());
  await win.waitForLoadState('domcontentloaded');
  await win.waitForTimeout(2500);
  await skipTour(win);
  await openMenuOn(win, DIR);
  labels = await menuLabels(win);
  check('the kept state survives a window reload', labels.includes('Keep online only'), labels.join(' | '));
  check('the way back is a menu entry too', await clickMenuItem(win, 'Keep online only'));
  await win.waitForTimeout(1500);
  st = await win.evaluate(() => window.filexApp.getState());
  check('unkeeping removes the pair', !st.syncFolders.some((p) => p.remotePath === REMOTE), pairsOf(st).join(' | '));
  const stillThere = fs.existsSync(path.join(root2, STORAGE, DIR, 'notes.md'));
  check(
    UNKEEP_CHOICE === '0'
      ? '"move the local copy to the Trash" really takes it off the disk'
      : '"leave the local copy" really leaves it',
    UNKEEP_CHOICE === '0' ? !stillThere : stillThere,
    `choice=${UNKEEP_CHOICE} present=${stillThere}`,
  );
  if (UNKEEP_CHOICE === '0') {
    check('the empty mirror skeleton goes with it, but a sibling keep is untouched',
      !fs.existsSync(path.join(root2, STORAGE, DIR))
        && fs.existsSync(path.join(root2, STORAGE, OTHER, 'solo.txt')),
      `${fs.existsSync(path.join(root2, STORAGE, DIR))} ${fs.existsSync(path.join(root2, STORAGE, OTHER, 'solo.txt'))}`);
  }
} catch (e) {
  check(`the run reached the end (${e?.message ?? e})`, false);
} finally {
  if (token) await dropOwnFolder().catch(() => {});
  if (token) {
    await api('/api/files/manager?action=delete', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ items: [{ path: REMOTE, type: 'dir' }, { path: OTHER_REMOTE, type: 'dir' }, { path: PICK_REMOTE, type: 'dir' }, { path: FILEONE_REMOTE, type: 'dir' }] }),
    }, token).catch(() => {});
  }
  await app.close().catch(() => {});
  fs.rmSync(root, { recursive: true, force: true });
  fs.rmSync(root2, { recursive: true, force: true });
  fs.rmSync(pickedDir, { recursive: true, force: true });
  fs.rmSync(fileDir, { recursive: true, force: true });
}

finish();
