// Dragging files OUT of the desktop app — the measurement.
//
// What is and is not measurable here, stated plainly:
//
//   • The PREPARATION is fully measurable, and every failure this feature can
//     have lives there: which bytes reach this computer, whether the copies are
//     whole, whether a folder brings its subtree, whether the second drag of
//     the same thing is free.
//   • `webContents.startDrag` opens the OS drag loop. It cannot be driven from
//     a script, and calling it in an unattended run would leave a modal drag
//     hanging off the machine's mouse — so FILEX_TEST_NO_OS_DRAG holds back
//     that one call (main.ts beginOsDrag). Letting go over the desktop is a
//     human step (desktop/README.md).
//
// ⚠ No OS-level input anywhere (harness rule): Playwright talks to the renderer
// and the main process, never to the operator's mouse or keyboard.
//
//   FILEX_SERVER / FILEX_EMAIL / FILEX_PASSWORD / FILEX_STORAGE drive it, same
//   as the other scripts in this folder. FILEX_SHOTS_DIR saves screenshots.
//   The sign-in must be the platform administrator's (it makes a second
//   account). scripts/chain/job/desktop.sh runs it on Linux for every release,
//   with a server of its own; it needs `unzip`.

import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

import { SERVER, STORAGE, api, check, completeSignIn, failures, finish, launchApp, signIn, skipTour, sleep } from './lib/harness.mjs';
import { CREATABLE_NAMES, utf8Bytes } from '../../e2e/helpers/hostile-names.mjs';

const RUN = `dragout-${Date.now()}`;
const SHOTS = process.env.FILEX_SHOTS_DIR || '';

/**
 * Uploads one file under EXACTLY `name`.
 *
 * ⚠ Not through FormData: a browser's (and undici's) multipart encoder writes
 * `"` as `%22` and a line break as `%0A` in the filename, and the server keeps
 * what it is sent - `say "hi".txt` would be seeded as `say %22hi%22.txt`. The
 * name travels as RFC 5987 `filename*` instead, which carries every character.
 */
async function uploadNamed(token, dir, name, body) {
  const boundary = `----filex-${Date.now()}-${Math.random().toString(16).slice(2)}`;
  const star = encodeURIComponent(name).replace(/[!'()*]/g, (c) => `%${c.charCodeAt(0).toString(16).toUpperCase()}`);
  const payload = Buffer.concat([
    Buffer.from(`--${boundary}\r\nContent-Disposition: form-data; name="path"\r\n\r\n${dir}/\r\n`),
    Buffer.from(`--${boundary}\r\nContent-Disposition: form-data; name="file[]"; filename*=UTF-8''${star}\r\n`),
    Buffer.from('Content-Type: text/plain\r\n\r\n'),
    Buffer.from(body),
    Buffer.from(`\r\n--${boundary}--\r\n`),
  ]);
  return api('/api/files/manager?action=upload', {
    method: 'POST',
    headers: { 'Content-Type': `multipart/form-data; boundary=${boundary}` },
    body: payload,
  }, token);
}

/** A name Windows can hold (no forbidden or control character, no trailing
 *  dot or space, no device name) with no bidi control in it. Written apart
 *  from desktop/src/local-name.ts on purpose: this checks it. */
function windowsHolds(name) {
  for (const ch of name) {
    const cp = ch.codePointAt(0);
    if (cp < 0x20 || cp === 0x7f || '\\/:*?"<>|'.includes(ch)) return false;
    if (cp === 0x061c || cp === 0x200e || cp === 0x200f || (cp >= 0x202a && cp <= 0x202e) || (cp >= 0x2066 && cp <= 0x2069)) return false;
  }
  const stem = (name.includes('.') ? name.slice(0, name.indexOf('.')) : name).replace(/ +$/, '').toUpperCase();
  return !/[. ]$/.test(name) && !/^(CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])$/.test(stem);
}
const REMOTE = `${STORAGE}://${RUN}`;
const SUB = `${REMOTE}/klasor`;
const BODY = `dragged out at ${new Date().toISOString()}`;

async function main() {
  // Where "Keep on this computer" puts its folder: the answer to its picker.
  const keptRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-dragkept-'));
  const { app, profile, home } = await launchApp({ env: { FILEX_TEST_NO_OS_DRAG: '1', FILEX_TEST_PICK_DIR: keptRoot } });
  const { win, adminToken: token } = await signIn(app);
  await skipTour(win).catch(() => {});

  // ── fixtures ─────────────────────────────────────────────────────
  for (const [parent, name] of [[`${STORAGE}://`, RUN], [REMOTE, 'klasor']]) {
    const mk = await api('/api/files/manager?action=newfolder', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: parent, name }),
    }, token);
    if (!mk.ok) throw new Error(`seeding ${parent}${name} failed (${mk.status})`);
  }
  for (const [parent, name] of [[SUB, 'alt']]) {
    const mk = await api('/api/files/manager?action=newfolder', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: parent, name }),
    }, token);
    if (!mk.ok) throw new Error(`seeding ${parent}/${name} failed (${mk.status})`);
  }
  for (const [dir, name, body] of [
    [REMOTE, 'tek.txt', BODY],
    [SUB, 'ic.txt', `${BODY} (klasorde)`],
    // ⚠ Not decoration. Its name travels back in `Content-Disposition`, and a
    // raw non-ASCII byte there made Electron's fetch throw from inside an
    // event handler: the transfer hung, the folder stayed empty, and the app
    // showed a raw JavaScript error box.
    [SUB, 'Türkçe adlı dosya.txt', 'türkçe içerik'],
    [`${SUB}/alt`, 'derindeki.txt', 'alt klasordeki dosya'],
  ]) {
    const form = new FormData();
    form.append('path', `${dir}/`);
    form.append('file[]', new Blob([body], { type: 'text/plain' }), name);
    const up = await api('/api/files/manager?action=upload', { method: 'POST', body: form }, token);
    if (!up.ok) throw new Error(`seeding ${name} failed (${up.status})`);
  }

  const file = [{ path: `${REMOTE}/tek.txt`, basename: 'tek.txt', type: 'file' }];
  const folder = [{ path: SUB, basename: 'klasor', type: 'dir' }];
  const both = [...file, ...folder];

  const accountId = await win.evaluate(async () => (await window.filexApp.getState()).accounts[0].id);
  const prepare = (items) =>
    win.evaluate(([acc, it]) => window.filexApp.dragPrepare(acc, it), [accountId, items]);

  // ── 1. one file ──────────────────────────────────────────────────
  let t0 = Date.now();
  let res = await prepare(file);
  const firstMs = Date.now() - t0;
  check('a single file prepares', res?.ready === true, JSON.stringify(res));
  const p1 = res?.paths?.[0] ?? '';
  check('the path it hands the OS exists on disk', !!p1 && fs.existsSync(p1), p1);
  check(
    'the local copy is byte-identical to what the server holds',
    !!p1 && fs.existsSync(p1) && fs.readFileSync(p1, 'utf8') === BODY,
    p1 && fs.existsSync(p1) ? fs.readFileSync(p1, 'utf8').slice(0, 50) : 'missing',
  );

  // ── 2. the second drag of the same file costs nothing ────────────
  t0 = Date.now();
  res = await prepare(file);
  const secondMs = Date.now() - t0;
  check('the same file prepares again', res?.ready === true, JSON.stringify(res));
  check(
    'the second time is instant — served from the cache, not downloaded again',
    secondMs <= Math.max(150, firstMs),
    `first ${firstMs} ms, second ${secondMs} ms`,
  );

  // ── 2b. a file saved again on the server is not the copy from before ──
  {
    const form = new FormData();
    form.append('path', `${REMOTE}/`);
    form.append('file[]', new Blob(['v1'], { type: 'text/plain' }), 'surum.txt');
    await api('/api/files/manager?action=upload', { method: 'POST', body: form }, token);
    const item = { path: `${REMOTE}/surum.txt`, basename: 'surum.txt', type: 'file', size: 2 };
    await prepare([{ ...item, modified: 1 }]);
    const again = new FormData();
    again.append('path', `${REMOTE}/`);
    again.append('file[]', new Blob(['v2'], { type: 'text/plain' }), 'surum.txt');
    await api('/api/files/manager?action=upload&overwrite=1', { method: 'POST', body: again }, token);
    const server = await (await api(`/api/files/manager?action=download&path=${encodeURIComponent(item.path)}`, {}, token)).text();
    const r2 = await prepare([{ ...item, modified: 2 }]);
    const got = r2?.paths?.[0] ? fs.readFileSync(r2.paths[0], 'utf8') : 'missing';
    check('a file changed on the server is fetched again', got === server, `${got}, the server has ${server}`);
  }

  // ── 3. a folder leaves as one ZIP ────────────────────────────────
  const unzipped = (zip) => {
    const names = execFileSync('unzip', ['-Z1', zip], { encoding: 'utf8' }).trim().split('\n');
    execFileSync('unzip', ['-tq', zip]);
    return names;
  };
  res = await prepare(folder);
  check('a folder prepares', res?.ready === true, JSON.stringify(res));
  const pf = res?.paths?.[0] ?? '';
  check('it is one ZIP named after the folder', path.basename(pf) === 'klasor.zip' && fs.statSync(pf).isFile(), pf);
  const inside = pf ? unzipped(pf) : [];
  check(
    'whole, with a non-ASCII name and the nested subfolder in it',
    ['ic.txt', 'Türkçe adlı dosya.txt', 'alt/derindeki.txt'].every((n) => inside.some((e) => e.endsWith(n))),
    inside.join(', '),
  );

  // ── 4. a mixed selection = one entry each ───────────────────────
  res = await prepare(both);
  const ps = res?.paths ?? [];
  check(
    'two separate files: the file itself, and the folder as its ZIP',
    ps.length === 2 && path.basename(ps[0]) === 'tek.txt' && path.basename(ps[1]) === 'klasor.zip' && ps.every((p) => fs.existsSync(p)),
    ps.join(' | '),
  );

  // ── 4b. the hostile names (task #238) ───────────────────────────
  // The ONE list every surface of filex is tested with
  // (backend/internal/testutil/hostilenames/names.json), dragged out as ONE
  // selection: each must arrive with its OWN bytes, under its own name where
  // the drag-out rule (desktop/src/local-name.ts) leaves it alone and under a
  // safe one otherwise, and never one a Windows computer cannot hold.
  const HOSTILE = `${REMOTE}/hostile`;
  {
    const mk = await api('/api/files/manager?action=newfolder', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: REMOTE, name: 'hostile' }),
    }, token);
    if (!mk.ok) throw new Error(`seeding ${HOSTILE} failed (${mk.status})`);
  }
  const seeded = [];
  for (const n of CREATABLE_NAMES) {
    // Over 255 bytes a local-disk storage refuses the name (and says so).
    if (utf8Bytes(n.name) > 255) continue;
    const up = await uploadNamed(token, HOSTILE, n.name, `body of ${n.id}`);
    check(`the server takes the hostile name ${n.id}`, up.ok, String(up.status));
    if (up.ok) seeded.push(n);
  }
  res = await prepare(seeded.map((n) => ({ path: `${HOSTILE}/${n.name}`, basename: n.name, type: 'file' })));
  check('a selection of hostile names prepares', res?.ready === true, JSON.stringify(res?.error));
  for (const [i, n] of seeded.entries()) {
    const p = res?.paths?.[i];
    const got = p ? path.basename(p) : '';
    const asIs = !n.windowsInvalid && !n.tags.includes('bidi-control') && utf8Bytes(n.name) <= 245;
    check(
      `${n.id}: its own bytes arrived${asIs ? ', under its own name' : ''}`,
      !!p && fs.readFileSync(p, 'utf8') === `body of ${n.id}` && (!asIs || got === n.name),
      JSON.stringify(got),
    );
    check(`${n.id}: it landed under a name Windows holds, with no bidi control`, windowsHolds(got), JSON.stringify(got));
  }

  // ── 5. an empty selection starts nothing ────────────────────────
  // The old contract refused everything unprepared; since the placeholder
  // route (2026-08-29) an unprepared selection is exactly what placeholders
  // are FOR, so the only thing left to refuse is a drag of nothing.
  const started = await win.evaluate(([acc]) => window.filexApp.dragStart(acc, []), [accountId]);
  check('a drag of nothing starts nothing', started === false, String(started));

  // ── 6. placeholders: a drag starts instantly, whatever the size ──
  // The route the maintainer asked for (2026-08-29): hand the OS an empty stand-in,
  // find out where it landed, download the real bytes there. No size ceiling
  // and no waiting. Everything here is real except the OS drag loop itself,
  // which FILEX_TEST_NO_OS_DRAG holds back (see beginOsDrag in main.ts).
  const bigRel = `${REMOTE}/buyuk.bin`;
  const bigBody = 'x'.repeat(300_000);
  const bigForm = new FormData();
  bigForm.append('path', `${REMOTE}/`);
  bigForm.append('file[]', new Blob([bigBody], { type: 'application/octet-stream' }), 'buyuk.bin');
  await api('/api/files/manager?action=upload', { method: 'POST', body: bigForm }, token);

  const bigItems = [
    // Said to be large: no moment's wait for it (drag-policy.ts dragWaitMs).
    { path: bigRel, basename: 'buyuk.bin', type: 'file', size: 60_000_000 },
    { path: SUB, basename: 'klasor', type: 'dir' },
  ];
  // ⚠⚠ The drag is started and NOT awaited, and the drop happens while it is
  // still in flight — because that is the real sequence. `startDrag` hands
  // control to the OS drag loop and, on Windows, does not return until the user
  // lets go: everything the app does "after starting the drag" really happens
  // after the DROP, with its own JavaScript frozen in between (the test hook
  // blocks for the same reason). A suite that awaited the call first would arm
  // the watcher before the copy and could not see the bug this guards:
  // measured 2026-08-29, the folder came out EMPTY every time on the real thing
  // while this file was green.
  t0 = Date.now();
  const modePromise = win.evaluate(
    ([acc, it]) => window.filexApp.dragStart(acc, it),
    [accountId, bigItems],
  );

  const pendingRoot = path.join(profile, 'drag-cache', 'pending', accountId);
  let session = null;
  for (let i = 0; i < 60 && !session; i++) {
    await sleep(100);
    if (fs.existsSync(pendingRoot)) {
      const dirs = fs.readdirSync(pendingRoot).map((d) => path.join(pendingRoot, d));
      session = dirs.length ? dirs[dirs.length - 1] : null;
    }
  }
  const startMs = Date.now() - t0;
  check('stand-ins appear while the drag is still in flight', !!session, `${startMs} ms`);
  check('and they appear immediately, with nothing downloaded first', startMs < 2000, `${startMs} ms`);
  check('stand-ins exist on disk', !!session && fs.existsSync(session), String(session));
  const stand = session ? fs.readdirSync(session).sort() : [];
  check('one stand-in per dragged item, and they are EMPTY', stand.length === 2, stand.join(', '));
  if (session) {
    const f = path.join(session, 'buyuk.bin');
    check(
      'the file stand-in is zero bytes — that is why the drag is instant',
      fs.existsSync(f) && fs.statSync(f).size === 0,
      fs.existsSync(f) ? `${fs.statSync(f).size} B` : 'missing',
    );
  }

  // Simulate the drop exactly as Explorer performs it: copy the stand-ins into
  // the target folder. The watcher must notice, remove them, and put the real
  // content there.
  const dropDir = fs.mkdtempSync(path.join(home, 'Desktop-'));
  for (const name of stand) {
    const src = path.join(session, name);
    const dst = path.join(dropDir, name);
    fs.copyFileSync(src, dst);
  }
  // Only now does the "gesture" end.
  const mode = await modePromise;
  check('an unprepared selection still starts a drag — via placeholders', mode === 'placeholder', String(mode));

  const landed = path.join(dropDir, 'buyuk.bin');
  const zip = path.join(dropDir, 'klasor.zip');
  const deadline = Date.now() + 30_000;
  while (Date.now() < deadline) {
    if ([landed, zip].every((f) => fs.existsSync(f) && fs.statSync(f).size > 0)) break;
    await sleep(200);
  }
  check(
    'the real bytes replaced the stand-in in the folder it was dropped on',
    fs.existsSync(landed) && fs.readFileSync(landed, 'utf8') === bigBody,
    fs.existsSync(landed) ? `${fs.statSync(landed).size} B` : 'nothing landed',
  );
  check(
    'the dropped folder arrived as its ZIP, whole',
    fs.existsSync(zip) && fs.statSync(zip).size > 0 && unzipped(zip).some((e) => e.endsWith('alt/derindeki.txt')),
    fs.readdirSync(dropDir).join(', '),
  );
  check(
    'no half-written file is left wearing the real name',
    fs.readdirSync(dropDir).every((f) => !f.endsWith('.filexpart')),
    fs.readdirSync(dropDir).join(', '),
  );

  // ── 6a. a same-named file elsewhere is NOT the drop ─────────────
  // The watcher matches by name across whole drives, so a file called
  // `buyuk.bin` appearing anywhere while it waits would be a candidate. What
  // we handed the shell is known exactly: an EMPTY stand-in. A decoy with the
  // same name but content of its own must be ignored — writing the user's file
  // into THAT folder is worse than not filling the drop in at all.
  const pDecoy = win.evaluate(([acc, it]) => window.filexApp.dragStart(acc, it), [accountId, bigItems]);
  const decoyDir = fs.mkdtempSync(path.join(home, 'decoy-'));
  const decoy = path.join(decoyDir, 'buyuk.bin');
  fs.writeFileSync(decoy, 'baskasinin dosyasi');
  await pDecoy;
  await sleep(2500);
  check(
    'a same-named file that is NOT our empty stand-in is left alone',
    fs.readFileSync(decoy, 'utf8') === 'baskasinin dosyasi' &&
      fs.readdirSync(decoyDir).length === 1,
    fs.readdirSync(decoyDir).join(', '),
  );
  await win.evaluate(() => window.filexApp.dragCancel());

  // ── 6b. an internal drop calls the watcher off ────────────────────
  const p6b = win.evaluate(([acc, it]) => window.filexApp.dragStart(acc, it), [accountId, bigItems]);
  await p6b;
  await win.evaluate(() => window.filexApp.dragCancel());
  await sleep(300);
  const leftovers = fs.existsSync(pendingRoot) ? fs.readdirSync(pendingRoot) : [];
  check(
    'cancelling (a drop inside the app) clears the stand-ins',
    leftovers.length === 0,
    leftovers.join(', '),
  );

  // ── 6c. a small file nobody ticked goes out whole on the FIRST drag ──
  const first = `${REMOTE}/ilk.txt`;
  const firstForm = new FormData();
  firstForm.append('path', `${REMOTE}/`);
  firstForm.append('file[]', new Blob(['ilk surukleme'], { type: 'text/plain' }), 'ilk.txt');
  await api('/api/files/manager?action=upload', { method: 'POST', body: firstForm }, token);
  const small = [{ path: first, basename: 'ilk.txt', type: 'file', size: 13, modified: 7 }];
  const startOf = (items) => win.evaluate(([acc, it]) => window.filexApp.dragStart(acc, it), [accountId, items]);
  // Every line the window shows meanwhile, and whether it was a held one.
  await win.evaluate(() => {
    window.__lines = [];
    new MutationObserver(() => {
      for (const e of document.querySelectorAll('.fe-toast, [class*="toast"]')) {
        const text = e.textContent?.trim();
        if (text && !window.__lines.includes(text)) window.__lines.push(text);
      }
    }).observe(document.body, { childList: true, subtree: true, characterData: true });
  });
  check('the first drag of a small file hands over the file itself', (await startOf(small)) === 'files');
  // The line that said "getting it ready" ends with the drag, and so does the
  // row in the operations center.
  await sleep(1500);
  {
    const lines = await win.evaluate(() => window.__lines);
    check('the window said that it was getting the file ready', lines.some((l) => /Getting (it|them) ready/i.test(l)), JSON.stringify(lines));
    const now = await win.evaluate(() => [...document.querySelectorAll('.fe-toast, [class*="toast"]')].map((e) => e.textContent.trim()).filter(Boolean));
    check('and no longer says so once the drag has it', !now.some((l) => /Getting (it|them) ready/i.test(l)), JSON.stringify(now));
    const running = await win.evaluate(() => [...document.querySelectorAll('.fe-opc__item.is-running')].length);
    const head = await win.evaluate(() => document.querySelector('.fe-opc')?.textContent ?? '');
    check('nor does a row in the operations center run on', running === 0 && !/Drag out/i.test(head), head.slice(0, 200));
  }
  const handed = await prepare(small);
  check('with its bytes in it', !!handed?.paths?.[0] && fs.readFileSync(handed.paths[0], 'utf8') === 'ilk surukleme');

  // ── 6d. let go before it was ready: nothing is handed to the OS ──
  const slow = [{ path: `${REMOTE}/tek.txt`, basename: 'tek.txt', type: 'file', size: BODY.length, modified: 99 }];
  const [letGo] = await win.evaluate(([acc, it]) => Promise.all([
    window.filexApp.dragStart(acc, it),
    window.filexApp.dragRelease(),
  ]), [accountId, slow]);
  check('a drag let go while it waited never starts', letGo === 'released', String(letGo));

  // ── 7. a small file is ready BEFORE the first drag ───────────────
  // Selecting a small file prepares it in the background, so the very first
  // drag of a document is already an OS drag. Measured on a file no earlier
  // step touched, and by TIME: a prepare that has to download cannot answer
  // in a handful of milliseconds.
  const freshRel = `${REMOTE}/onceden.txt`;
  const freshForm = new FormData();
  freshForm.append('path', `${REMOTE}/`);
  freshForm.append('file[]', new Blob(['prefetch'], { type: 'text/plain' }), 'onceden.txt');
  await api('/api/files/manager?action=upload', { method: 'POST', body: freshForm }, token);

  const navigated = await win.evaluate(async ([storage, run]) => {
    const dbl = (el) => el.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }));
    const wait = (ms) => new Promise((r) => setTimeout(r, ms));
    const rowFor = (p) => document.querySelector(`[data-fe-path="${p}"]`);
    // A server with one storage opens inside it: the row of the storage is
    // there only when there are several.
    const folder = `${storage}://${run}`;
    for (let i = 0; i < 50 && !rowFor(folder); i++) {
      const drive = rowFor(storage);
      if (drive) dbl(drive);
      await wait(drive ? 600 : 200);
    }
    const row = rowFor(folder);
    if (!row) return { reached: false, want: folder, seen: [...document.querySelectorAll('[data-fe-path]')].slice(0, 8).map((r) => r.dataset.fePath) };
    dbl(row);
    await wait(600);
    return { reached: true };
  }, [STORAGE, RUN]);

  if (!navigated?.reached) {
    check('the explorer reaches the fixture folder', false, JSON.stringify(navigated));
  } else {
    const clicked = await win.evaluate(async (p) => {
      const wait = (ms) => new Promise((r) => setTimeout(r, ms));
      for (let i = 0; i < 25 && !document.querySelector(`[data-fe-path="${p}"]`); i++) await wait(200);
      const row = document.querySelector(`[data-fe-path="${p}"]`);
      if (!row) return false;
      // Ticked, not clicked: the checkbox is the click that selects (issue #26),
      // and a click on the row would open the file instead.
      row.querySelector('.fe-list__check')?.dispatchEvent(new MouseEvent('click', { bubbles: true }));
      await wait(2500); // 400 ms debounce + the download
      return true;
    }, freshRel);
    check('the fresh file row is clickable', clicked === true);

    // ⚠ Measured on DISK, not by the clock: against a local server a real
    // download answers in the same handful of milliseconds a cache hit does,
    // so a timing assertion here passes with the prefetch switched off
    // (measured: 17 ms either way). The cache entry either exists before
    // anything asked for it, or it does not.
    // Looked for by name: the folder it lies in has a random one, and no
    // earlier step touched this file.
    const cacheOf = path.join(profile, 'drag-cache', accountId);
    const cached = (fs.existsSync(cacheOf) ? fs.readdirSync(cacheOf) : [])
      .map((entry) => path.join(cacheOf, entry, 'onceden.txt'))
      .filter((file) => fs.existsSync(file));
    check(
      'selecting a small file prepared it in the background — the FIRST drag is a real OS drag',
      cached.length === 1 && fs.readFileSync(cached[0], 'utf8') === 'prefetch',
      cached.join(', ') || `nothing under ${cacheOf}`,
    );
  }

  // ── 7b. a copy a program saved into is not the server's file ─────
  {
    const item = [{ path: `${REMOTE}/tek.txt`, basename: 'tek.txt', type: 'file' }];
    const [copy] = (await prepare(item)).paths;
    fs.writeFileSync(copy, 'edited in a program');
    const again = await prepare(item);
    check('a copy that was changed here is fetched again', fs.readFileSync(again.paths[0], 'utf8') === BODY, again.paths[0]);
  }

  // ── 7c. an empty folder leaves too, and is in the ZIP of its parent ──
  {
    for (const [parent, name] of [[SUB, 'bos'], [REMOTE, 'yalniz-bos']]) {
      await api('/api/files/manager?action=newfolder', {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ path: parent, name }),
      }, token);
    }
    const whole = await prepare(folder);
    check('an empty folder is in the ZIP', whole.ready && unzipped(whole.paths[0]).some((n) => n.endsWith('/bos/')), JSON.stringify(whole));
    const alone = await prepare([{ path: `${REMOTE}/yalniz-bos`, basename: 'yalniz-bos', type: 'dir' }]);
    check('and a folder with nothing in it is a ZIP of its own', alone.ready && unzipped(alone.paths[0]).join() === 'yalniz-bos/', JSON.stringify(alone));
  }

  // ── 7d. what the server refuses is not dragged, not as an empty file either ──
  {
    const lost = [{ path: `${REMOTE}/surum.txt`, basename: 'surum.txt', type: 'file', size: 2 }];
    check('a file to be deleted is here first', (await prepare(lost)).ready === true);
    await api('/api/files/manager?action=delete', {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ items: [{ path: lost[0].path, type: 'file' }] }),
    }, token);
    const mode2 = await startOf(lost);
    check('one that is gone from the server starts no drag', mode2 === 'failed', String(mode2));
    const left = fs.existsSync(pendingRoot) ? fs.readdirSync(pendingRoot) : [];
    check('with no empty file laid out for it', left.length === 0, left.join(', '));
    await sleep(600);
    const lines = await win.evaluate(() => window.__lines);
    check('and the window says why, in words', lines.some((l) => /no longer on the server/i.test(l)), JSON.stringify(lines.slice(-4)));
  }

  // ── 7e. a permission taken away, and an account signed out ───────
  {
    const pw = `Dg-${Date.now()}-9z`;
    const email = `${RUN}@example.test`;
    const post = (to, body) => api(to, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }, token);
    await post('/api/admin/users', { email, password: pw, display_name: 'Drag Guest', role: 'user' });
    const users = await (await api('/api/admin/users', {}, token)).json();
    const guest = (Array.isArray(users) ? users : (users.users ?? users.items ?? [])).find((u) => u.email === email);
    const given = await post('/api/files/permissions', { path: SUB, user_id: guest?.id, level: 'viewer', is_dir: true });
    check('a guest may read the folder', given.ok, String(given.status));
    const opened = app.waitForEvent('window', { timeout: 30_000 });
    await win.evaluate(() => window.filexApp.addAccount());
    await completeSignIn(await opened, { email, password: pw, label: 'filex desktop - drag guest' });
    let guestId = null;
    for (let i = 0; i < 50 && !guestId; i++) {
      await sleep(300);
      guestId = await win.evaluate((first) => window.filexApp.getState().then((s) => s.accounts.find((a) => a.id !== first)?.id ?? null), accountId).catch(() => null);
    }
    const ofGuest = (items) => win.evaluate(([acc, it]) => window.filexApp.dragPrepare(acc, it), [guestId, items]);
    const theirs = [{ path: `${SUB}/ic.txt`, basename: 'ic.txt', type: 'file' }];
    const mayStill = await ofGuest(theirs);
    check('the guest can drag a file of it out', mayStill.ready === true, JSON.stringify(mayStill));
    const list = await (await api(`/api/files/permissions?path=${encodeURIComponent(SUB)}`, {}, token)).json();
    // On the item itself; what it inherits is listed apart.
    const grant = (list.direct ?? []).find((g) => g.user_id === guest?.id);
    if (!grant) throw new Error(`the guest's permission is not listed: ${JSON.stringify(list).slice(0, 300)}`);
    const off = await api(`/api/files/permissions/${grant.id}`, { method: 'DELETE' }, token);
    check('the permission is taken away', off.ok, `${off.status} ${off.ok ? '' : await off.text()}`);
    const refused = await ofGuest(theirs);
    check('the copy fetched while they had it is not handed out any more', refused.ready === false && ['no_access', 'gone'].includes(refused.error), JSON.stringify(refused));
    check('and is deleted', !fs.existsSync(mayStill.paths[0]), mayStill.paths[0]);
    const cacheOfGuest = path.join(profile, 'drag-cache', guestId ?? 'none');
    await win.evaluate((id) => window.filexApp.signOut(id), guestId).catch(() => {});
    await sleep(500);
    check('a sign-out takes the copies of that account with it', !fs.existsSync(cacheOfGuest) && fs.existsSync(path.join(profile, 'drag-cache', accountId)), cacheOfGuest);
  }

  // ── 7f. without a server: what is kept on this computer, and nothing else ──
  {
    const owner = app.windows().find((w) => w.url().startsWith('app://filex')) ?? win;
    const ask = (items) => owner.evaluate(([acc, it]) => window.filexApp.dragPrepare(acc, it), [accountId, items]);
    await owner.evaluate(([acc, remote]) => window.filexApp.syncKeep(acc, remote), [accountId, SUB]);
    const has = (dir, name) => fs.readdirSync(dir, { recursive: true }).some((f) => path.basename(String(f)) === name);
    const baselines = path.join(home, '.filex', 'sync', 'baseline');
    for (let i = 0; i < 120 && !(has(keptRoot, 'derindeki.txt') && fs.existsSync(baselines) && fs.readdirSync(baselines).length > 0); i++) await sleep(500);
    check('the folder is kept on this computer', has(keptRoot, 'derindeki.txt'), fs.readdirSync(keptRoot, { recursive: true }).join(', '));
    const online = await ask(both);
    check('with a server both are ready', online.ready === true && !online.offline, JSON.stringify(online));
    // A proxy that is not there, for loopback too: no request arrives.
    const line = (rules) => app.evaluate(async ({ session }, r) => {
      await session.defaultSession.setProxy(r);
      await session.defaultSession.closeAllConnections();
    }, rules);
    await line({ proxyRules: 'http://127.0.0.1:1', proxyBypassRules: '<-loopback>' });
    const kept = await ask(folder);
    check('without one the kept folder still goes out, and says that it may be old', kept.ready === true && kept.offline === true, JSON.stringify(kept));
    const names = kept.ready ? unzipped(kept.paths[0]) : [];
    check('whole: nested, non-ASCII and empty', ['alt/derindeki.txt', 'Türkçe adlı dosya.txt', '/bos/'].every((n) => names.some((e) => e.endsWith(n))), names.join(', '));
    const cachedOnly = await ask(file);
    check('a file of which only an old copy is here does not', cachedOnly.ready === false && cachedOnly.error === 'unreachable', JSON.stringify(cachedOnly));
    await line({ mode: 'direct' });
    check('and with the server back it does', (await ask(file)).ready === true);

    // What the window draws for it, light and dark.
    if (SHOTS) {
      fs.mkdirSync(SHOTS, { recursive: true });
      const tell = (p) => app.evaluate(({ BrowserWindow }, pr) => {
        for (const w of BrowserWindow.getAllWindows()) w.webContents.send('drag:progress', pr);
      }, p);
      for (const scheme of ['light', 'dark']) {
        await app.evaluate(({ nativeTheme }, s) => { nativeTheme.themeSource = s; }, scheme);
        await owner.emulateMedia({ colorScheme: scheme });
        await tell({ done: 0, total: 1, name: 'buyuk.bin', bytes: 42, size: 100 });
        await sleep(700);
        await owner.screenshot({ path: path.join(SHOTS, `drag-preparing-${scheme}.png`) });
        await tell({ done: 1, total: 1, name: 'klasor.zip', finished: true, ready: true, incomplete: true, locked: true });
        await sleep(700);
        await owner.screenshot({ path: path.join(SHOTS, `drag-incomplete-${scheme}.png`) });
        await sleep(9000);
      }
    }
  }

  // ── 8. the trail is readable after the fact ─────────────────────
  // A packaged app has no console, so `console.log` goes nowhere — which is
  // how a failed drag-out came to have no evidence but "the folder is empty".
  const logFile = await win.evaluate(() => window.filexApp.logPath());
  check('the app reports where its log lives', !!logFile && fs.existsSync(logFile), String(logFile));
  const logText = logFile && fs.existsSync(logFile) ? fs.readFileSync(logFile, 'utf8') : '';
  check(
    'and every step of this drag is in it',
    logText.includes('[drag] stand-ins') &&
      logText.includes('[drag] watch result') &&
      logText.includes('[xfer] file ok'),
    logText.split(/\r?\n/).filter((l) => l.includes('[drag]') || l.includes('[xfer]')).length + ' satır',
  );

  // ── cleanup ──────────────────────────────────────────────────────
  await api('/api/files/manager?action=delete', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ items: [{ path: REMOTE, type: 'dir' }] }),
  }, token).catch(() => {});

  await sleep(200);
  await app.close();
  console.log(`\n(server: ${SERVER}, storage: ${STORAGE})`);
  finish();
}

main().catch((e) => {
  console.error(e);
  process.exit(failures() || 1);
});
