// Screenshots + measurements for the filex SHELL (GitHub #14, the reporter's
// mockups).
//
// gorunum:v3-shell — ⚠ this used to be "the Drive shell (`uiProfile: 'drive'`)"
// and the distinction it was built around is gone. `uiProfile` no longer picks
// a LOOK: the header with its one wide search field, the filter row, "+ New",
// the Folders/Files split, the info panel's tabs and the storage line are what
// filex IS, for everybody, administrators included. What is left of the option
// is REDUCTION — `'simple'` is the cut-down embed shell and `'drive'` is now a
// deprecated alias of it (packages/core FileExplorer.vue, `simpleUi`). So every
// check below asks "does the shell do this", never "does this profile differ
// from that one"; the file keeps its name only because renaming it would
// orphan the screenshots the README links to (see the note at the end).
//
// This change is a LAYOUT: a passing unit test proves almost nothing about it.
// The questions are whether the shell actually renders what it claims, whether
// a filter chip filters anything real, whether the folders/files split reads as
// two groups, whether the details panel's two tabs both have something in them,
// whether the whole shell survives 390px without a horizontal scrollbar, and
// whether every new control can be reached from the keyboard. All of those are
// measured here, in a real browser, against a real instance — and the same run
// writes the pictures a reviewer looks at.
//
//   node e2e/shots/driveshell.mjs        (from the repo root)
//
// Environment:
//   FILEX_BIN     binary to run (default: bin/filex.exe on Windows, bin/filex)
//   SHOTS_URL     use an ALREADY-RUNNING instance instead of spawning one
//   SHOTS_OUT     output directory (default: e2e/.artifacts/shots/capture/driveshell,
//                 the capture folder named in ./release.mjs)
//   SHOTS_KEEP=1  leave the instance running afterwards
//
// ⚠ Every shot is in English three ways over — browser locale, the stored
//   `filex.locale` preference and the server default. Getting a half-Turkish
//   dialog into the repo took one of those being unset (docs/CONTRIBUTING.md,
//   release step 2). The repo is public and its readers are not Turkish.
//
// ⚠ Do NOT reach for the Playwright MCP browser here: sibling agents share that
//   profile and it locks. This drives the `@playwright/test` chromium under
//   e2e/node_modules directly.

import { spawn } from 'node:child_process';
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { chromium } from '@playwright/test';
import { SCENE_CONTEXT, pinTimes, sceneServerEnv, stageClock } from './clock.mjs';
import { seedFixtures, writeOfficeFile } from './fixtures.mjs';
import { shotsDir } from './release.mjs';

const HERE = dirname(fileURLToPath(import.meta.url));
const REPO = resolve(HERE, '../..');

// ⚠ Not 5299, and not a port anything else in this repo reaches for. A run on
// 5299 came back with a `cypress-local` storage in its own database: another
// harness on this machine had the port, so the seed and every check went to
// somebody else's instance. `assertOurInstance` below is the belt for the same
// braces — a fixed port is a guess, an empty storage list is a measurement.
const PORT = Number(process.env.SHOTS_PORT ?? 5471);
// ⚠ 127.0.0.1, not localhost: on Windows `localhost` resolves to ::1 first and
// a server bound to 127.0.0.1 answers that with ECONNREFUSED — which looks
// exactly like a server that failed to start (e2e/README.md).
const URL = process.env.SHOTS_URL ?? `http://127.0.0.1:${PORT}`;
const OUT = process.env.SHOTS_OUT ?? shotsDir('driveshell');
const DATA = join(tmpdir(), 'filex-driveshell-data');

const ADMIN = { email: 'admin@local', password: 'admin' };
const USER = { email: 'ayse@local', password: 'UserPass1!' };

const log = (...a) => console.log('•', ...a);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const results = [];
function check(name, ok, detail) {
  results.push({ name, ok, detail });
  console.log(`${ok ? '  PASS' : '  FAIL'}  ${name}${detail ? ` — ${detail}` : ''}`);
}

// ── the instance ──────────────────────────────────────────────────────────
function defaultBin() {
  for (const p of [join(REPO, 'bin/filex.exe'), join(REPO, 'bin/filex')]) {
    if (existsSync(p)) return p;
  }
  return null;
}

async function waitForHealth(deadlineMs = 40_000) {
  const until = Date.now() + deadlineMs;
  while (Date.now() < until) {
    try {
      const r = await fetch(`${URL}/healthz`);
      if (r.ok) return;
    } catch {
      /* not up yet */
    }
    await sleep(300);
  }
  throw new Error(`no healthy instance at ${URL}`);
}

let binPath = null;

async function boot() {
  if (process.env.SHOTS_URL) {
    log(`using the instance already running at ${URL}`);
    binPath = process.env.FILEX_BIN ?? defaultBin();
    await waitForHealth();
    return null;
  }
  const bin = process.env.FILEX_BIN ?? defaultBin();
  if (!bin) throw new Error('no filex binary — run `pnpm run build:all` or set FILEX_BIN');
  binPath = bin;
  rmSync(DATA, { recursive: true, force: true });
  mkdirSync(DATA, { recursive: true });
  log(`booting ${bin} on :${PORT}`);
  // ⚠ `filex serve` takes NO flags — listen address and data dir come from the
  // environment. Passing --listen exits with "unknown flag" before anything
  // starts.
  const proc = spawn(bin, ['serve'], {
    env: {
      ...process.env,
      FILEX_LISTEN: `127.0.0.1:${PORT}`,
      FILEX_DATA_DIR: DATA,
      FILEX_ADMIN_EMAIL: ADMIN.email,
      FILEX_ADMIN_PASSWORD: ADMIN.password,
      FILEX_DEFAULT_LOCALE: 'en',
      FILEX_PUBLIC_URL: 'https://files.example.com',
      FILEX_SECRET_KEY: 'driveshell-shots-key-not-a-real-secret',
      // The apps on the scene's clock (clock.mjs, part 5).
      ...sceneServerEnv(),
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  proc.stdout.on('data', (d) => process.env.SHOTS_VERBOSE && process.stdout.write(d));
  proc.stderr.on('data', (d) => process.env.SHOTS_VERBOSE && process.stderr.write(d));
  await waitForHealth();
  return proc;
}

// ── API helpers ───────────────────────────────────────────────────────────
async function api(token, path, init = {}) {
  return fetch(`${URL}${path}`, {
    ...init,
    headers: {
      'Content-Type': 'application/json',
      ...(token ? { Authorization: `Bearer ${token}` } : {}),
      ...(init.headers ?? {}),
    },
  });
}

async function login(email, password) {
  const res = await api(null, '/api/auth/login', {
    method: 'POST',
    body: JSON.stringify({ email, password }),
  });
  if (!res.ok) throw new Error(`login ${email}: ${res.status} ${await res.text()}`);
  return (await res.json()).token;
}

async function makeStorage(token, name, root, rbac) {
  mkdirSync(root, { recursive: true });
  const res = await api(token, '/api/admin/storages', {
    method: 'POST',
    body: JSON.stringify({
      name,
      driver: 'local',
      mount_path: root,
      // ⚠ The root of a local storage is `config.path`. Sending `root` instead
      // silently resolves every storage to the same ./fileman directory under
      // the server's working dir, and two storages read each other's files
      // (e2e/README.md).
      config: { path: root },
      sync_mode: 'ondemand',
      sync_interval_s: 0,
      enabled: true,
      read_only: false,
      rbac_enabled: !!rbac,
    }),
  });
  if (!res.ok) throw new Error(`storage ${name}: ${res.status} ${await res.text()}`);
  const row = await res.json();
  if (row.config?.path !== root) {
    throw new Error(`storage ${name}: asked for ${root}, server stored ${row.config?.path}`);
  }
  return row;
}

async function indexPath(token, qualified) {
  const res = await api(token, `/api/files/manager?action=index&path=${encodeURIComponent(qualified)}`);
  if (!res.ok) return [];
  const body = await res.json();
  return Array.isArray(body.files) ? body.files : [];
}

/**
 * homePictures — the Home cards the server promises a picture for: every file
 * on the person's Recent and Starred whose row carries a `thumb_url` (the
 * server hands one out exactly when there is an image behind it, lib/nodeRow).
 * Answered as the paths the cards wear (`data-fe-path`, "<storage>://<rel>").
 */
async function homePictures(token) {
  const promised = new Set();
  for (const list of ['/api/files/manager/recent', '/api/files/manager/star/list']) {
    const res = await api(token, `${list}?limit=100&offset=0`);
    if (!res.ok) throw new Error(`${list}: ${res.status} ${await res.text()}`);
    const body = await res.json();
    for (const row of Array.isArray(body.nodes) ? body.nodes : []) {
      if (row.type === 'dir' || typeof row.thumb_url !== 'string' || !row.thumb_url) continue;
      promised.add(`${row.storage}://${String(row.path ?? '').replace(/^\/+/, '')}`);
    }
  }
  return [...promised];
}

function backfillThumbs() {
  if (!binPath) {
    log('⚠ no local binary — thumbnails will be generic icons');
    return Promise.resolve();
  }
  return new Promise((done) => {
    const p = spawn(binPath, ['thumb', 'backfill'], {
      env: { ...process.env, FILEX_DATA_DIR: DATA },
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    p.stdout.on('data', (d) => process.env.SHOTS_VERBOSE && process.stdout.write(d));
    p.on('close', () => done());
    p.on('error', () => done());
  });
}

/**
 * backfillUntilThumbs — render thumbnails, then LOOK, and go round again.
 *
 * ⚠⚠ `POST /api/admin/storages/:id/sync` answers **202**: it writes the nodes
 * in the background. `thumb backfill` renders for the nodes that are already
 * written and reports a cheerful `{processed: N, ok: N, failed: 0}` for them —
 * so a backfill that starts too early SUCCEEDS loudly and still leaves the
 * files the sync had not reached yet with no thumbnail at all.
 *
 * Measured 2026-09-13: the backfill said `{processed: 22, ok: 22}` and the
 * hero shot came out with zero <img> tiles — `cover.png` drawn as a generic
 * blue icon in the picture the README uses for the shell. Waiting a fixed
 * number of seconds instead would be the same bet with a nicer face on it, so
 * this asks the listing whether the pictures are actually there.
 */
async function backfillUntilThumbs(token, path, want, rounds = 10) {
  for (let i = 0; i < rounds; i++) {
    await backfillThumbs();
    const files = await indexPath(token, path);
    const ready = files.filter((f) => f.type === 'file' && f.thumb_url).length;
    if (ready >= want) {
      log(`thumbnails ready (${ready} under ${path})`);
      return;
    }
    await sleep(1000);
  }
  log(`⚠ thumbnails never finished under ${path} — the grid shots will show icons`);
}

// ── the world the shots are taken in ──────────────────────────────────────
// A believable drive: nested folders, images so thumbnails render, documents of
// several types (the Type chip has to have something to separate), a couple of
// tags and a share. A filter row over four files proves nothing.
/** Refuse to measure somebody else's server. */
async function assertOurInstance(token) {
  const res = await api(token, '/api/admin/storages');
  if (!res.ok) throw new Error(`storage list: ${res.status} ${await res.text()}`);
  const rows = await res.json();
  if (Array.isArray(rows) && rows.length > 0) {
    throw new Error(
      `the instance at ${URL} already has ${rows.length} storage(s) ` +
        `[${rows.map((r) => r.name).join(', ')}] — this is not the fresh instance ` +
        `this script booted. Another harness has the port; set SHOTS_PORT.`,
    );
  }
}

async function seed() {
  const adminToken = await login(ADMIN.email, ADMIN.password);
  await assertOurInstance(adminToken);
  await api(adminToken, '/api/auth/profile', {
    method: 'PATCH',
    body: JSON.stringify({ locale: 'en', display_name: 'Operator' }),
  });

  const demoRoot = mkdtempSync(join(tmpdir(), 'filex-driveshell-demo-'));
  seedFixtures(demoRoot);
  mkdirSync(join(demoRoot, 'Documents', 'Contracts'), { recursive: true });
  mkdirSync(join(demoRoot, 'Design'), { recursive: true });
  mkdirSync(join(demoRoot, 'Code'), { recursive: true });
  writeOfficeFile(join(demoRoot, 'Documents', 'Q3 budget.xlsx'));
  writeOfficeFile(join(demoRoot, 'Documents', 'Proposal.docx'));
  writeFileSync(join(demoRoot, 'Documents', 'Contracts', 'msa-2026.md'), '# MSA 2026\n\nDraft.\n');
  writeFileSync(join(demoRoot, 'Design', 'brand.md'), '# Brand\n');
  writeFileSync(join(demoRoot, 'Code', 'app.ts'), 'export const greet = () => "hello";\n');
  writeFileSync(join(demoRoot, 'Code', 'server.go'), 'package main\n');
  writeFileSync(join(demoRoot, 'notes.txt'), 'a plain note\n');
  writeFileSync(join(demoRoot, 'data.csv'), 'a,b\n1,2\n');
  // One file comfortably over 1 MB, so the Size chip has both sides of a
  // boundary to separate — every fixture is otherwise a few hundred bytes and
  // "Under 1 MB" would select all of them, which measures nothing.
  writeFileSync(join(demoRoot, 'archive.zip'), Buffer.alloc(2 * 1024 * 1024, 7));
  // ⚠ The root is what the hero screenshot shows, so it has to read as
  // somebody's drive rather than as a fixture: enough folders and files for the
  // Folders/Files split, the filter row and the grid to all mean something.
  mkdirSync(join(demoRoot, 'Invoices'), { recursive: true });
  mkdirSync(join(demoRoot, 'Projects'), { recursive: true });
  writeFileSync(join(demoRoot, 'Invoices', '2026-08.md'), ['# August', ''].join('\n'));
  writeFileSync(join(demoRoot, 'Projects', 'roadmap.md'), ['# Roadmap', ''].join('\n'));
  writeFileSync(join(demoRoot, 'handbook.pdf'), ['%PDF-1.4 placeholder', ''].join('\n'));
  writeOfficeFile(join(demoRoot, 'Roadmap.docx'));

  // ⚠ One image among the documents, on purpose. Filtering Photos by "Images"
  // keeps every row, so the check would pass on a filter that does nothing at
  // all; a mixed folder is the only place the answer can be wrong.
  {
    const shots = readdirSync(join(demoRoot, 'Photos')).filter((f) => /\.(png|jpe?g)$/i.test(f));
    if (shots.length) {
      copyFileSync(join(demoRoot, 'Photos', shots[0]), join(demoRoot, 'Documents', 'scan.png'));
      // …and one at the root, so the hero's Files row carries a real picture
      // rather than a wall of generated placeholders.
      copyFileSync(join(demoRoot, 'Photos', shots[0]), join(demoRoot, 'cover.png'));
    }
  }
  pinTimes(demoRoot);
  const demo = await makeStorage(adminToken, 'My files', demoRoot, false);

  const teamRoot = mkdtempSync(join(tmpdir(), 'filex-driveshell-team-'));
  mkdirSync(join(teamRoot, 'Q3 campaign'), { recursive: true });
  mkdirSync(join(teamRoot, 'Brand assets'), { recursive: true });
  mkdirSync(join(teamRoot, 'Payroll'), { recursive: true });
  writeFileSync(join(teamRoot, 'Q3 campaign', 'brief.md'), '# Q3 campaign brief\n');
  writeFileSync(join(teamRoot, 'Brand assets', 'logo-usage.md'), '# Logo usage\n');
  writeFileSync(join(teamRoot, 'Payroll', 'secret.md'), '# Not for Ayse\n');
  pinTimes(teamRoot);
  const team = await makeStorage(adminToken, 'Marketing', teamRoot, true);

  for (const [st, paths] of [
    [
      demo,
      [
        'My files://',
        'My files://Photos',
        'My files://Documents',
        'My files://Documents/Contracts',
        'My files://Design',
        'My files://Code',
        'My files://Invoices',
        'My files://Projects',
      ],
    ],
    [team, ['Marketing://', 'Marketing://Q3 campaign', 'Marketing://Brand assets', 'Marketing://Payroll']],
  ]) {
    for (const p of paths) await indexPath(adminToken, p);
    await api(adminToken, `/api/admin/storages/${st.id}/sync`, { method: 'POST' });
  }

  const mk = await api(adminToken, '/api/admin/users', {
    method: 'POST',
    body: JSON.stringify({
      email: USER.email,
      password: USER.password,
      role: 'user',
      display_name: 'Ayse Yilmaz',
      locale: 'en',
    }),
  });
  if (!mk.ok) throw new Error(`create user: ${mk.status} ${await mk.text()}`);
  const user = await mk.json();

  // A second person, so "People with access" has more than one row to draw.
  const mk2 = await api(adminToken, '/api/admin/users', {
    method: 'POST',
    body: JSON.stringify({
      email: 'deniz@local',
      password: 'UserPass2!',
      role: 'user',
      display_name: 'Deniz Kaya',
      locale: 'en',
    }),
  });
  const user2 = mk2.ok ? await mk2.json() : null;

  for (const [path, uid, level] of [
    ['Marketing://Q3 campaign', user.id, 'owner'],
    ['Marketing://Brand assets', user.id, 'viewer'],
    ...(user2 ? [['Marketing://Q3 campaign', user2.id, 'editor']] : []),
  ]) {
    const res = await api(adminToken, '/api/files/permissions', {
      method: 'POST',
      body: JSON.stringify({ path, user_id: uid, level }),
    });
    if (!res.ok) log(`⚠ grant ${path}: ${res.status} ${await res.text()}`);
  }

  // ⚠⚠ NO quota for Ayse. With one, the storage line under the panel prints
  // HER uploads against it (lib/storageLine.ts) - and everything on this
  // drive was written to disk by the scene, so it is nobody's: the 0.56
  // pictures said "48 B of 5.37 GB used" a hand's width under a Home card
  // saying "My files 2.28 MB used". Both numbers were right and the picture
  // read as a broken quota. Without a quota the line prints the size of the
  // drives the panel lists, the figure Home's cards print, and the two agree.

  // Thumbnails are rendered on UPLOAD; fixtures written straight to disk have
  // none, and every grid shot comes out as a wall of generic icons.
  // ⚠ Not a bare `backfillThumbs()`: the syncs above are still running. See the
  // block comment on backfillUntilThumbs.
  await backfillUntilThumbs(adminToken, 'My files://', 2);
  // ⚠ And Documents: its scan.png is the picture on that folder's cover. The
  // wait above only asks the root, so a sync that reached Documents after the
  // last backfill left scan.png without one and the cover drew type tiles -
  // 0.59.0's first set, eight pictures, with nothing in the product changed.
  await backfillUntilThumbs(adminToken, 'My files://Documents', 1);

  const userToken = await login(USER.email, USER.password);

  // ⚠ And some usage that is actually THEIRS. `used_bytes` is
  // `SUM(nodes.size) WHERE owner_id = me`, and `nodes.owner_id` is written by
  // the upload path only — it is nil for everything a storage sync discovered.
  // Fixtures written straight to disk therefore leave the storage line reading
  // "0 B", which measures the seed rather than the feature.
  for (const [name, body] of [
    ['Meeting notes.md', ['# Notes', '', 'Uploaded by Ayse.', ''].join('\n')],
    ['expenses.csv', ['item,amount', 'train,42', ''].join('\n')],
  ]) {
    const form = new FormData();
    form.append('path', 'My files://Documents');
    form.append('file[]', new Blob([body], { type: 'text/plain' }), name);
    const up = await fetch(`${URL}/api/files/manager?action=upload`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${userToken}` },
      body: form,
    });
    if (!up.ok) log(`⚠ upload ${name}: ${up.status} ${await up.text()}`);
  }

  const photos = await indexPath(userToken, 'My files://Photos');
  const docs = await indexPath(userToken, 'My files://Documents');
  const pool = [...photos, ...docs].filter((f) => f.type === 'file');
  for (const f of pool.slice(0, 3)) {
    await api(userToken, '/api/files/manager/star', {
      method: 'POST',
      body: JSON.stringify({ node_id: f.id, starred: true }),
    });
  }
  for (const f of pool.slice(1, 6)) {
    await api(userToken, '/api/files/manager/recent', {
      method: 'POST',
      body: JSON.stringify({ node_id: f.id }),
    });
    await sleep(60);
  }
  // A couple of tags, and a share link on a file in the shared drive, so the
  // details panel has a link row with something in it.
  for (const [f, tag] of [
    [pool[0], 'design'],
    [pool[1], 'project alpha'],
  ]) {
    if (!f) continue;
    await api(userToken, '/api/files/manager/tags', {
      method: 'POST',
      body: JSON.stringify({ node_id: f.id, tags: [tag] }),
    });
  }

  log(`seeded — ${pool.length} files in the pool, 2 storages, 2 people`);
  return { adminToken, userToken };
}

// ── browser ───────────────────────────────────────────────────────────────
async function newContext(browser, width, height, scheme = 'light') {
  const ctx = await browser.newContext({
    ...SCENE_CONTEXT,
    viewport: { width, height },
    deviceScaleFactor: 2,
    locale: 'en-US',
    colorScheme: scheme,
  });
  await ctx.addInitScript((s) => {
    localStorage.setItem('filex.locale', 'en');
    localStorage.setItem('filex.theme', s);
    // ⚠ The exact key FileExplorer checks (TOUR_LS_KEY). Guessing it wrong
    // leaves the onboarding tour open and its backdrop swallows every click.
    localStorage.setItem('filex.tourDone', '1');
    localStorage.setItem('filex.installPrompt.dismissed', '1');
  }, scheme);
  // The scene's clock (clock.mjs): the same dates in every run.
  await stageClock(ctx);
  return ctx;
}

// ⚠ By id, and waiting for the destination page. Matching the fields by label
// picks up the wrong control and the submit never fires; and because the login
// page's own URL already contains the base prefix, waiting on the prefix alone
// resolves instantly and every later step runs signed OUT.
async function signIn(page, base, who) {
  await page.goto(`${URL}${base}login`);
  await page.fill('#email', who.email);
  await page.fill('#password', who.password);
  await page.click('button[type="submit"]');
  await page.waitForURL(/\/(admin|drive)\/(dashboard|explore|home)/, { timeout: 25_000 });
}

async function waitForExplorer(page) {
  await page.waitForSelector('.fe [data-testid="sidenav"]', { timeout: 25_000 });
  await page.waitForSelector('.fe-list__row, .fe-grid__card, .fe-state', { timeout: 25_000 });
  await sleep(700);
}

async function shot(target, name) {
  mkdirSync(OUT, { recursive: true });
  // ⚠ Park the pointer somewhere neutral first. Playwright leaves the mouse
  // wherever it last clicked, so a row sits there with its :hover background
  // and reads as a second selected item.
  const page = target.mouse ? target : target.page?.();
  if (page?.mouse) {
    await page.mouse.move(4, 4);
    await sleep(150);
  }
  await target.screenshot({ path: join(OUT, name) });
  log(`wrote ${name}`);
}

const primaryWidth = (page) =>
  page.evaluate(() => document.querySelector('.fe__primary')?.getBoundingClientRect().width ?? 0);

async function openRow(page, name) {
  await page.evaluate((n) => {
    const row = [...document.querySelectorAll('.fe-list__row, .fe-grid__card')].find((r) =>
      (r.textContent ?? '').includes(n),
    );
    row?.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }));
  }, name);
  await sleep(1300);
}

const rowCount = (page) => page.locator('.fe-list__row, .fe-grid__card').count();

/**
 * Collapse / expand the navigation panel.
 *
 * ⚠ `toolbar-nav`, the button at the far left of the TOP BAR — not
 * `sidenav-toggle`. gorunum:v3-shell moved the collapse control out of the
 * panel's own header and into the top bar's corner, with ONE definition at
 * every width; the panel's copy survives only as the 390px drawer's dismiss.
 * So at 1440px the old selector matched nothing and this script sat in
 * Playwright's 30s timeout instead of failing with a word about it.
 *
 * Same helper, same message as e2e/shots/sidenav.mjs — one shape for one
 * problem, so the next time this control moves there is one place to follow
 * it to and two scripts that fail the same readable way.
 */
async function toggleNav(page) {
  const n = await page.locator('[data-testid="toolbar-nav"]').count();
  if (n !== 1) {
    // Not a timeout: say WHICH assumption broke. A shot script that hangs
    // tells the next reader nothing.
    throw new Error(`expected exactly one [data-testid="toolbar-nav"], found ${n}`);
  }
  await page.locator('[data-testid="toolbar-nav"]').click();
  await sleep(500);
}

/** Click a teleported context-menu entry by its visible label. */
async function clickMenuItem(page, label) {
  const ok = await page.evaluate((l) => {
    const item = [...document.querySelectorAll('.fe-ctx__item')].find((b) =>
      (b.textContent ?? '').trim().includes(l),
    );
    if (!item) return false;
    item.click();
    return true;
  }, label);
  await sleep(500);
  return ok;
}

/**
 * A plain HTML page mounting `<filex-explorer>` with NO navigation panel — the
 * shape an embedder gets from `sideNav: false` (and the default under
 * `rootPath`). This is the deployment the virtual Trash row was invented for,
 * so it is the only place its two directions can be measured in a browser:
 * the row IS there in a folder listing, and is NOT there in a search of that
 * same folder.
 *
 * ⚠ `config` is assigned BEFORE the module import. The import is what upgrades
 * the element, and the explorer loads its first folder on mount — a config set
 * afterwards arrives too late for that request, which then goes out
 * unauthenticated against the default adapter.
 */
const EMBED_HOST = (token, storages) => `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Acme Portal - Files</title>
<style>
  body { margin: 0; font: 15px system-ui, sans-serif; background: #f4f5f7; color: #1a1e27; }
  header { padding: 18px 28px; background: #fff; border-bottom: 1px solid #e2e6ed; }
  main { padding: 24px 28px; }
  .box { height: 620px; background: #fff; border-radius: 10px; overflow: hidden;
         box-shadow: 0 1px 3px rgba(15,23,42,.12); }
</style></head>
<body>
  <header><b>Acme Portal</b></header>
  <main><div class="box"><filex-explorer id="fx" api-base="${URL}"></filex-explorer></div></main>
  <script type="module">
    const el = document.getElementById('fx');
    el.config = {
      apiBase: ${JSON.stringify(URL)},
      auth: { kind: 'bearer', token: ${JSON.stringify(token)} },
      locale: 'en',
      theme: 'light',
      multiStorageRoot: true,
      sideNav: false,
      trashVisible: true,
      storages: ${JSON.stringify(storages)},
    };
    await import('/embed.js');
  </script>
</body></html>`;

async function run(tokens) {
  const browser = await chromium.launch();
  try {
    // ══ 1440px, the end user, light ═════════════════════════════════════
    const ctx = await newContext(browser, 1440, 900);
    const page = await ctx.newPage();
    await signIn(page, '/drive/', USER);

    // ── the HERO: the shell as somebody LANDS on it ──────────────────────
    // ⚠ The README captions this picture "The shell - what everybody lands
    // on", and until 0.54 it was not that: it was taken after this run had
    // opened My files and switched to the grid - the same moment as
    // driveshell-grid-1440.png, and the two files were byte for byte the
    // same (0.53.0). Signing in opens Home (the web router's `home`: the
    // explorer on the `.home` sentinel, core HomeView) - the person's
    // storages, what they opened last, what they starred. That is the
    // picture, and what it claims is measured before the shutter.
    check(
      'signing in lands on Home',
      /\/drive\/home(?:[/?#]|$)/.test(page.url()),
      page.url(),
    );
    await page.waitForSelector('[data-testid="home-view"]', { timeout: 25_000 });
    // ⚠⚠ Wait for the pictures the server promised, by name - not for "every
    // <img> on the page has loaded". A card is drawn before its picture: the
    // tile asks for it once the card is near the viewport (ThumbTile,
    // lib/nearViewport) and draws the <img> only when the object URL is in.
    // Asked of the pictures already there, the wait was true the moment the
    // cards were (`[].every(...)` is true), so it held only when the pictures
    // happened to land within one round trip: the 0.56 nightly (2026-10-11,
    // the first night the shots job's /tmp was a tmpfs) counted 0 pictures on
    // Home and a run of the same tree that morning 1, while the screenshot
    // taken 150 ms later showed all eight both times, byte for byte the
    // night before's.
    const promised = await homePictures(tokens.userToken);
    await page.waitForFunction(
      (want) => {
        const view = document.querySelector('[data-testid="home-view"]');
        if (!view || view.querySelector('.fe-home__loading')) return false;
        const cards = [
          ...view.querySelectorAll('[data-testid="home-recent"] .fe-grid__card, [data-testid="home-starred"] .fe-grid__card'),
        ];
        if (cards.length < 4) return false;
        return cards.every((card) => {
          if (!want.includes(card.getAttribute('data-fe-path') ?? '')) return true;
          const img = card.querySelector('.fe-grid__thumb img');
          return !!img && img.complete && img.naturalWidth > 0;
        });
      },
      promised,
      { timeout: 25_000 },
    );
    const homeState = await page.evaluate((want) => {
      const field = document.querySelector('[data-testid="drive-search"] input');
      const cards = [
        ...document.querySelectorAll('[data-testid="home-recent"] .fe-grid__card, [data-testid="home-starred"] .fe-grid__card'),
      ];
      return {
        query: field ? field.value : null,
        storages: document.querySelectorAll('[data-testid="home-storage-card"]').length,
        recent: document.querySelectorAll('[data-testid="home-recent"] .fe-grid__card').length,
        starred: document.querySelectorAll('[data-testid="home-starred"] .fe-grid__card').length,
        thumbs: document.querySelectorAll('[data-testid="home-view"] .fe-grid__thumb img').length,
        promisedCards: cards.filter((c) => want.includes(c.getAttribute('data-fe-path') ?? '')).length,
        homeRow: document.querySelector('[data-testid="sidenav"] [aria-current="page"]')?.textContent?.trim() ?? '',
      };
    }, promised);
    check(
      'the hero is Home as somebody lands on it: their storages, what they opened last, what they starred',
      homeState.query === '' && homeState.storages >= 2 && homeState.recent >= 3 && homeState.starred >= 2,
      `search ${JSON.stringify(homeState.query)}, ${homeState.storages} storages, ` +
        `${homeState.recent} recent, ${homeState.starred} starred, panel on "${homeState.homeRow}"`,
    );
    check(
      'the hero carries real thumbnails, not only type tiles',
      homeState.thumbs >= 1,
      `${homeState.thumbs} pictures on Home (${homeState.promisedCards} cards the server gave one)`,
    );
    await shot(page, 'driveshell-hero-1440.png');

    await page.goto(`${URL}/drive/explore`);
    await waitForExplorer(page);

    // ── the shell actually renders what it claims ─────────────────────────
    check(
      'the shell puts ONE search field in the header, with the palette hint',
      (await page.locator('[data-testid="drive-search"]').count()) === 1 &&
        (await page.locator('[data-testid="drive-search-palette"]').count()) === 1,
    );
    check(
      'there is exactly one search box on screen, not two',
      (await page.locator('.fe-toolbar input[type="search"]').count()) === 1,
      `${await page.locator('.fe-toolbar input[type=\"search\"]').count()} search inputs in the toolbar`,
    );
    check(
      'the panel shows one "+ New" instead of the Upload / New folder pair',
      (await page.locator('[data-testid="sidenav-new"]').count()) === 1 &&
        (await page.locator('[data-testid="sidenav-upload"]').count()) === 0 &&
        (await page.locator('[data-testid="sidenav-new-folder"]').count()) === 0,
    );
    check(
      // gorunum:v5-panestack — the details toggle moved AGAIN, from the
      // breadcrumb row to the tab strip, when the strip became the window's
      // row above BOTH panes. The view switcher stayed where it was: it is
      // PER PANE, and there are two of it the moment a split is open.
      'the view switcher is on the pane row and the details toggle is in the tab strip',
      (await page.locator('.fe-subhead__actions [data-testid="view-grid"]').count()) >= 1 &&
        (await page.locator('.fe-tabs [data-testid="tabs-inspector"]').count()) === 1 &&
        (await page.locator('[data-testid="subhead-inspector"]').count()) === 0 &&
        (await page.locator('.fe-toolbar .fe-toolbar__view').count()) === 0,
    );
    check(
      'the storage line is under the navigation, with a real figure behind it',
      (await page.locator('[data-testid="sidenav-quota"]').count()) === 1 &&
        /\d/.test(await page.locator('.fe-sidenav__quota-text').innerText().catch(() => '')),
      (await page.locator('.fe-sidenav__quota-text').innerText().catch(() => '—')).trim(),
    );

    await page.locator('[data-testid="sidenav-storage-My files"]').click();
    await sleep(1300);
    check(
      'the filter row is under the breadcrumb',
      (await page.locator('[data-testid="filterbar"]').count()) === 1 &&
        (await page.locator('[data-testid="filter-type"]').count()) === 1 &&
        (await page.locator('[data-testid="filter-modified"]').count()) === 1 &&
        (await page.locator('[data-testid="filter-size"]').count()) === 1 &&
        (await page.locator('[data-testid="filter-people"]').count()) === 1,
    );
    // ⚠ FOUR chips now. This check used to assert three and say a People chip
    // was left out because no listing row carried an owner — true until
    // migration 00038 put ownership on the row and the listing projection
    // started carrying it. The count is still asserted, because the reason to
    // fear a People chip has not gone away: if ownership ever leaves the wire,
    // this goes red rather than leaving a control that opens, offers names and
    // changes nothing.
    check(
      'the People chip is there, and the row has exactly four chips',
      (await page.locator('[data-testid="filterbar"] .fe-filterbar__chip').count()) === 4,
      `${await page.locator('[data-testid="filterbar"] .fe-filterbar__chip').count()} chips`,
    );

    // ── grid, and the folders/files split ────────────────────────────────
    await page.locator('.fe-subhead__actions [data-testid="view-grid"]').click();
    await sleep(900);
    const headings = await page.locator('.fe-grid__heading').allInnerTexts();
    check(
      'grid view labels Folders and Files as two sections',
      headings.length === 2 && /folder/i.test(headings[0]) && /file/i.test(headings[1]),
      `headings [${headings.join(', ')}]`,
    );
    const orderOk = await page.evaluate(() => {
      const kids = [...document.querySelectorAll('.fe-grid > *')];
      const firstFileHeading = kids.findIndex((k) => k.classList.contains('fe-grid__heading') && /file/i.test(k.textContent ?? ''));
      const dirsAfter = kids
        .slice(firstFileHeading + 1)
        .filter((k) => k.classList.contains('fe-grid__card') && k.classList.contains('is-dir')).length;
      return { firstFileHeading, dirsAfter };
    });
    check(
      'every folder is above the Files heading, none below it',
      orderOk.dirsAfter === 0,
      `${orderOk.dirsAfter} folder cards under "Files"`,
    );
    check(
      'the grid shows real thumbnails, not a wall of generic icons',
      (await page.locator('.fe-grid__thumb img').count()) >= 3,
      `${await page.locator('.fe-grid__thumb img').count()} tiles with an image`,
    );

    // ── the GRID, and its preconditions asserted BEFORE the shutter ──────
    // ⚠ This picture used to be the README's hero as well (see the hero
    // above, now Home), and its first version was taken later in this run —
    // after the palette test had typed "brief" into the search field — so the
    // canonical shot of the shell was a mid-search view of two rows. A
    // screenshot that is wrong is not missing information, it is false
    // information (docs/CONTRIBUTING.md, release step 2), so the state it
    // claims to show is measured here rather than assumed: empty field, no
    // filter set, both sections, enough rows to read as somebody's drive
    // instead of a fixture.
    const heroState = await page.evaluate(() => {
      const field = document.querySelector('[data-testid="drive-search"] input');
      const headings = [...document.querySelectorAll('.fe-grid__heading')].map((h) =>
        (h.textContent ?? '').trim(),
      );
      return {
        query: field ? field.value : null,
        chipsSet: document.querySelectorAll('.fe-filterbar__chip.is-set').length,
        headings,
        folders: document.querySelectorAll('.fe-grid__card.is-dir').length,
        files: document.querySelectorAll('.fe-grid__card:not(.is-dir)').length,
        thumbs: document.querySelectorAll('.fe-grid__thumb img').length,
        trashCards: [...document.querySelectorAll('.fe-grid__card')].filter((c) =>
          /trash/i.test(c.textContent ?? ''),
        ).length,
        panelTrash: document.querySelectorAll('[data-testid="sidenav-view-trash"]').length,
      };
    });
    check(
      'the grid shot is the folder as somebody opens it: empty search, no filter',
      heroState.query === '' && heroState.chipsSet === 0,
      `search field ${JSON.stringify(heroState.query)}, ${heroState.chipsSet} filter chips set`,
    );
    check(
      'the grid shot shows a populated drive, not a fixture',
      heroState.folders >= 5 &&
        heroState.files >= 5 &&
        heroState.headings.length === 2 &&
        heroState.thumbs >= 2,
      `${heroState.folders} folders + ${heroState.files} files under [${heroState.headings.join(', ')}], ` +
        `${heroState.thumbs} real thumbnails`,
    );
    // ⚠ The reason this round exists. The panel is offering Trash three inches
    // to the left, so a Trash card among the real folders is the same door
    // twice — and a screenshot is exactly where it slipped through unnoticed
    // the last two times. Asserted before the shutter so it cannot come back
    // invisibly.
    check(
      'no Trash card in the Folders section — the panel already offers that door',
      heroState.trashCards === 0 && heroState.panelTrash === 1,
      `${heroState.trashCards} Trash cards in the listing, ` +
        `${heroState.panelTrash} Trash entry in the panel`,
    );
    await shot(page, 'driveshell-grid-1440.png');

    // ── the "+ New" menu ─────────────────────────────────────────────────
    await page.locator('[data-testid="sidenav-new"]').click();
    await sleep(400);
    const newItems = await page.locator('.fe-ctx__item .fe-ctx__label').allInnerTexts();
    // ⚠ FIVE entries since 0.75 (Import from Nextcloud), four since 2026-09-13:
    // "New document" joined the menu with the `newdoc_types` capability (docx/xlsx/pptx/odt/md/txt/csv —
    // /api/files/capabilities lists them, and the Office ones say which
    // integration they need). Counting three here failed on the build that
    // shipped the feature, which is the check working — the fix is to name the
    // entry, not to stop counting, so a row that vanishes is still caught.
    check(
      'the New menu offers upload, new folder, a new document, a file request and an import',
      newItems.length === 5 &&
        /upload/i.test(newItems[0]) &&
        /folder/i.test(newItems[1]) &&
        /document/i.test(newItems[2]) &&
        /request/i.test(newItems[3]) &&
        /nextcloud/i.test(newItems[4]),
      `[${newItems.join(' · ')}]`,
    );
    await shot(page, 'driveshell-new-menu-1440.png');
    // It has to DO something, not just open: New folder opens the real modal.
    await clickMenuItem(page, 'New folder');
    check(
      'the New menu opens the folder modal, not a dead entry',
      (await page.locator('.fe-modal__card').count()) >= 1,
    );
    await page.keyboard.press('Escape');
    await sleep(400);

    // ── the filter row filters something REAL ────────────────────────────
    // ⚠ Inside Documents — a MIXED folder — not the storage root and not Photos.
    // The root holds one image among six other files, so "Type → Images" there
    // leaves a single row and a check that only asserts "fewer rows" passes on
    // a filter that removed nearly everything; Photos holds nothing but images,
    // so the same filter removes
    // nothing and the check passes on a filter that does not work either. Only a
    // folder with both can tell those two apart.
    await openRow(page, 'Documents');
    const before = await rowCount(page);
    await page.locator('[data-testid="filter-type"]').click();
    await sleep(300);
    await page.locator('[data-testid="filter-opt-image"]').click();
    await sleep(600);
    const afterImages = await rowCount(page);
    const chipLabel = (await page.locator('[data-testid="filter-type"]').innerText()).trim();
    const nonImages = await page.evaluate(() =>
      [...document.querySelectorAll('.fe-grid__card')].filter((c) => {
        const label = c.querySelector('.fe-grid__label')?.textContent ?? '';
        return !/\.(png|jpe?g|gif|webp|svg|bmp|avif|tiff?)$/i.test(label.trim());
      }).length,
    );
    check(
      'Type → Images keeps the images and drops the rest',
      afterImages > 0 && afterImages < before && nonImages === 0,
      `${before} rows → ${afterImages}, ${nonImages} non-image rows left, chip reads "${chipLabel}"`,
    );
    check(
      'the chip says which filter is on, and the count says how much it hid',
      /image/i.test(chipLabel) &&
        (await page.locator('[data-testid="filter-count"]').count()) === 1,
      (await page.locator('[data-testid="filter-count"]').innerText().catch(() => '')).trim(),
    );
    await shot(page, 'driveshell-filter-1440.png');

    // A size filter over a folder that has one big file and many small ones.
    await page.locator('[data-testid="filter-clear"]').click();
    await sleep(500);
    await page.locator('[data-testid="filter-size"]').click();
    await sleep(300);
    await page.locator('[data-testid="filter-opt-gt100"]').click();
    await sleep(600);
    check(
      'a filter that matches nothing says so, and offers the way back',
      (await page.locator('[data-testid="empty-filtered"]').count()) === 1,
    );
    await shot(page, 'driveshell-filter-empty-1440.png');
    await page.locator('[data-testid="empty-filtered"] .fe-btn').click();
    await sleep(600);
    check(
      'clearing the filters brings every row back',
      (await rowCount(page)) === before,
      `${await rowCount(page)} rows, was ${before}`,
    );

    // ── list view ────────────────────────────────────────────────────────
    await page.locator('.fe-subhead__actions [data-testid="view-list"]').click();
    await sleep(800);
    check('list view still renders rows in the shell', (await rowCount(page)) > 0);
    await shot(page, 'driveshell-list-1440.png');

    // ── the details panel, both tabs ─────────────────────────────────────
    // ⚠ A named FILE, not `.fe-list__row:first`. Row one is the virtual `.trash`
    // entry the explorer injects at a storage root — selecting it puts the
    // panel on a folder that cannot be shared, and "Create link" then fails for
    // a reason that has nothing to do with the button.
    await page.evaluate(() => {
      const row = [...document.querySelectorAll('.fe-list__row')].find((r) =>
        (r.textContent ?? '').includes('Q3 budget.xlsx'),
      );
      (row?.querySelector('.fe-list__check') ?? null)?.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    });
    await sleep(500);
    if ((await page.locator('.fe-inspector').count()) === 0) {
      await page.locator('[data-testid="tabs-inspector"]').click();
      await sleep(700);
    }
    check(
      'the details panel opens on Details, with an Activity tab beside it',
      (await page.locator('[data-testid="inspector-tab-details"].is-active').count()) === 1 &&
        (await page.locator('[data-testid="inspector-tab-activity"]').count()) === 1,
    );
    check(
      'Details carries the share-link row with its Create link button',
      (await page.locator('[data-testid="inspector-create-link"]').count()) === 1 ||
        (await page.locator('.fe-inspector__shares').count()) === 1,
    );
    await shot(page, 'driveshell-info-details-1440.png');
    await page.locator('[data-testid="inspector-tab-activity"]').click();
    await sleep(600);
    check(
      'Activity is a real tab: version history and comments, or an honest empty state',
      (await page.locator('.fe-inspector__versions').count()) +
        (await page.locator('.fe-inspector__comment-form').count()) +
        (await page.locator('[data-testid="inspector-activity-empty"]').count()) >
        0,
    );
    await shot(page, 'driveshell-info-activity-1440.png');

    // Create link has to MINT one, not just sit there.
    await page.locator('[data-testid="inspector-tab-details"]').click();
    await sleep(400);
    if ((await page.locator('[data-testid="inspector-create-link"]').count()) === 1) {
      await page.locator('[data-testid="inspector-create-link"]').click();
      await page.waitForSelector('.fe-inspector__share-url', { timeout: 15_000 }).catch(() => {});
      const url = await page.locator('.fe-inspector__share-url').first().innerText().catch(() => '');
      check(
        'Create link mints a real share link and the panel then shows it',
        /^https?:\/\//.test(url.trim()),
        url.trim().slice(0, 60),
      );
      await shot(page, 'driveshell-info-link-1440.png');
    }

    // ── people with access, where there ARE people ───────────────────────
    await page.locator('[data-testid="sidenav-storage-Marketing"]').click();
    await sleep(1300);
    // ⚠ "Q3 campaign" by name: `GET /api/files/permissions` is OWNER-gated, and
    // this account is only a viewer on "Brand assets" — which sorts first. On
    // that row the section correctly hides, so picking row one would measure
    // the 403 path and call it a missing feature.
    await page.evaluate(() => {
      const row = [...document.querySelectorAll('.fe-list__row')].find((r) =>
        (r.textContent ?? '').includes('Q3 campaign'),
      );
      (row?.querySelector('.fe-list__check') ?? null)?.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    });
    await sleep(1000);
    const peopleRows = await page.locator('[data-testid="inspector-people"] .fe-inspector__person').count();
    check(
      '"People with access" lists the real grants on an RBAC drive',
      peopleRows > 0,
      `${peopleRows} people`,
    );
    if (peopleRows > 0) await shot(page, 'driveshell-info-people-1440.png');

    // ── ⌘K from inside the field opens the palette, carrying the query ───
    await page.locator('[data-testid="drive-search"] input').click();
    await page.keyboard.type('brief');
    await sleep(500);
    await page.keyboard.press('Control+k');
    await sleep(700);
    const paletteQuery = await page
      .locator('.fe-cmdp__input')
      .first()
      .inputValue()
      .catch(() => '');
    check(
      'Ctrl+K inside the field opens the palette carrying what was typed',
      paletteQuery === 'brief',
      `palette query "${paletteQuery}"`,
    );
    await shot(page, 'driveshell-palette-1440.png');
    await page.keyboard.press('Escape');
    await sleep(400);
    // …and the chip does the same with a mouse.
    await page.locator('[data-testid="drive-search-palette"]').click();
    await sleep(600);
    check(
      'the ⌘K chip is a button a mouse can press, not a printed hint',
      (await page.locator('.fe-cmdp').count()) >= 1,
    );
    await page.keyboard.press('Escape');
    await sleep(400);

    // ── searching, and the sentinel that used to answer with it ──────────
    // ⚠ Close the details panel first. It was opened for the Details/Activity
    // shots above and stays open across navigation, so the README's search
    // picture (and the rail one after it) came out with a fifth of the frame
    // saying "Select an item to see its details" — a panel the caption is not
    // about. Measured 2026-09-14 on the v0.41.0 set.
    if ((await page.locator('.fe-inspector').count()) > 0) {
      await page.locator('[data-testid="tabs-inspector"]').click();
      await sleep(600);
    }
    await page.locator('[data-testid="sidenav-storage-My files"]').click();
    await sleep(1200);
    await page.locator('.fe-subhead__actions [data-testid="view-grid"]').click();
    await sleep(800);

    // ⚠ In THIS deployment the panel is on, so the virtual Trash row is not
    // drawn in either case — that is the new rule, and the no-panel embed at
    // the end of this run is where the row's two directions are measured
    // instead. What is still worth pinning here is that the search answers
    // with hits and nothing else.
    // ⚠ Clear the field FIRST. The palette check above typed into it and the
    // query outlives a navigation, so measuring the "folder listing" here
    // without clearing measures another search — which is exactly how the old
    // canonical screenshot became a mid-search view of two rows.
    await page.locator('[data-testid="drive-search"] input').fill('');
    await sleep(1400);
    const trashInListing = await page
      .locator('.fe-grid__card')
      .evaluateAll((cards) => cards.filter((c) => /trash/i.test(c.textContent ?? '')).length);
    await page.locator('[data-testid="drive-search"] input').fill('notes');
    await sleep(1600);
    const searchState = await page.evaluate(() => {
      const cards = [...document.querySelectorAll('.fe-grid__card')];
      return {
        rows: cards.length,
        trash: cards.filter((c) => /trash/i.test(c.textContent ?? '')).length,
        names: cards.map((c) => (c.querySelector('.fe-grid__label')?.textContent ?? '').trim()),
      };
    });
    check(
      'with the panel on, neither the listing nor a search shows a Trash card',
      searchState.rows > 0 && searchState.trash === 0 && trashInListing === 0,
      `folder listing had ${trashInListing} Trash rows; search "notes" → ${searchState.rows} rows ` +
        `[${searchState.names.join(', ')}], ${searchState.trash} of them Trash`,
    );
    // ⚠ Kept as the SEARCH picture, and asserted to still be one: the README
    // captions it that way, and a caption is a claim about the pixels.
    const shownQuery = await page.locator('[data-testid="drive-search"] input').inputValue();
    check(
      'the search screenshot is actually mid-search',
      shownQuery.length > 0,
      `field reads ${JSON.stringify(shownQuery)}`,
    );
    // ⚠ Renamed from `driveshell-1440.png`: it is the SEARCH picture, and a
    // file whose name describes the wrong thing is how a screenshot gets
    // misfiled and then goes stale without anybody noticing.
    await shot(page, 'driveshell-search-1440.png');
    await page.locator('[data-testid="drive-search"] input').fill('');
    await sleep(1200);
    const expanded = await primaryWidth(page);
    await toggleNav(page);
    await sleep(100);
    const rail = await primaryWidth(page);
    check(
      'collapsing to the rail keeps a round "+ New" and gives the listing its width back',
      (await page.locator('[data-testid="sidenav"].fe-sidenav--rail [data-testid="sidenav-new"]').count()) === 1 &&
        rail > expanded + 100,
      `listing ${Math.round(expanded)}px → ${Math.round(rail)}px`,
    );
    // ⚠ A rail is still offering Trash: the entry is rendered, one click, and
    // labelled for a screen reader — only its text is gone. So the listing must
    // not grow the row back when somebody collapses the panel.
    check(
      'collapsed to the rail, the panel still offers Trash and the listing still does not',
      (await page.locator('[data-testid="sidenav-view-trash"]').count()) === 1 &&
        (await page
          .locator('.fe-grid__card')
          .evaluateAll((c) => c.filter((x) => /trash/i.test(x.textContent ?? '')).length)) === 0,
    );
    await shot(page, 'driveshell-rail-1440.png');
    await toggleNav(page);

    // ── keyboard reachability of every NEW control ───────────────────────
    const wanted = [
      'sidenav-new',
      'drive-search-palette',
      'filter-type',
      'filter-modified',
      'filter-size',
      'view-list',
      'view-grid',
      'tabs-inspector',
    ];
    // gorunum:v2-topbar — seed the walk from the EXPLORER ROOT, not from a
    // named control.
    //
    // This used to focus a specific button, and then had to be repaired every
    // time the header's first control moved — the note that stood here even
    // had the rule backwards, claiming `toolbar-nav` was narrow-only and the
    // panel's `sidenav-toggle` was the wide one, which is the reverse of
    // gorunum:v3-shell. A comment that is wrong about the thing it is
    // explaining is how the next reader gets sent the wrong way.
    // `.fe` carries `tabindex="-1"`, so focusing it and pressing Tab lands on
    // the first focusable control INSIDE the explorer, whatever that is today.
    // That is what this check actually wants, and it cannot rot when the
    // header's first control changes again.
    await page.evaluate(() => document.querySelector('.fe')?.focus());
    const reached = new Set();
    for (let i = 0; i < 80; i++) {
      const seen = await page.evaluate(() => {
        const el = document.activeElement;
        if (!el) return '';
        if (el.tagName === 'INPUT' && el.closest('[data-testid="drive-search"]')) return 'drive-search-input';
        return el.getAttribute('data-testid') ?? '';
      });
      if (seen) reached.add(seen);
      await page.keyboard.press('Tab');
      await sleep(25);
    }
    const missed = wanted.filter((w) => !reached.has(w));
    check(
      'Tab reaches every control the shell adds',
      missed.length === 0 && reached.has('drive-search-input'),
      `missed [${missed.join(', ')}]${reached.has('drive-search-input') ? '' : ' + the search field itself'}`,
    );
    await ctx.close();

    // ══ 1440px, dark ════════════════════════════════════════════════════
    const dctx = await newContext(browser, 1440, 900, 'dark');
    const dpage = await dctx.newPage();
    await signIn(dpage, '/drive/', USER);
    // ⚠⚠ Said AFTER signing in, and read from the ACCOUNT from then on — see
    // the note in the 390px loop below. Seeded before the session exists it
    // counts for nothing, and the light context that ran first had left
    // "light" on this person's account: `driveshell-dark-1440.png` came back
    // LIGHT (v0.43.0 take), and the check under it did not notice because
    // "the search box has SOME background" is true in both modes.
    await dpage.evaluate(() => localStorage.setItem('filex.thememode', 'dark'));
    await dpage.goto(`${URL}/drive/explore`);
    await waitForExplorer(dpage);
    await dpage.locator('[data-testid="sidenav-storage-My files"]').click();
    await sleep(1300);
    await dpage.locator('.fe-subhead__actions [data-testid="view-grid"]').click();
    await sleep(900);
    const darkPaint = await dpage.evaluate(() => {
      const bg = getComputedStyle(document.querySelector('.fe')).backgroundColor;
      const n = (bg.match(/\d+/g) ?? []).map(Number);
      return { bg, dark: n.length >= 3 && (n[0] + n[1] + n[2]) / 3 < 128 };
    });
    check(
      'the shell paints itself in dark mode too',
      (await dpage.locator('[data-testid="drive-search"]').count()) === 1 && darkPaint.dark,
      `.fe background ${darkPaint.bg}`,
    );
    await shot(dpage, 'driveshell-dark-1440.png');
    // Selected through its checkbox — the one click that selects (issue #26).
    await dpage.locator('.fe-list__row .fe-list__check, .fe-grid__card .fe-list__check').first().dispatchEvent('click');
    await sleep(500);
    if ((await dpage.locator('.fe-inspector').count()) === 0) {
      await dpage.locator('[data-testid="tabs-inspector"]').click();
      await sleep(700);
    }
    await shot(dpage, 'driveshell-dark-info-1440.png');
    await dctx.close();

    // ══ 390px — a phone ═════════════════════════════════════════════════
    for (const scheme of ['light', 'dark']) {
      const mob = await newContext(browser, 390, 844, scheme);
      const mpage = await mob.newPage();
      await signIn(mpage, '/drive/', USER);
      // ⚠⚠ Light or dark is a PERSON's answer now, kept on the ACCOUNT
      // (`filex.thememode`, registerPersonalMirror in core/lib/themes.ts) and
      // read only once there IS a session — so the value this context seeded
      // before signing in counts for nothing, and the account's answer beats
      // `prefers-color-scheme`. The light pass therefore left "light" on the
      // account and the dark pass photographed a LIGHT phone into
      // `driveshell-390-dark.png`: two byte-identical pictures, one of them
      // lying about its own name (found taking the v0.43.0 set; the pictures
      // differed in v0.42.2, when the mode still lived under `filex.theme`).
      // Say it after signing in, and then reload so the boot reads it.
      await mpage.evaluate((s) => localStorage.setItem('filex.thememode', s), scheme);
      await mpage.goto(`${URL}/drive/explore`);
      await mpage.waitForSelector('.fe', { timeout: 25_000 });
      await sleep(1200);
      await openRow(mpage, 'My files');

      // …and MEASURE it, the way the 1440 dark context does: a picture named
      // `-dark` that is light is worse than no picture.
      const paint = await mpage.evaluate(() => {
        const bg = getComputedStyle(document.querySelector('.fe')).backgroundColor;
        const n = (bg.match(/\d+/g) ?? []).map(Number);
        return { bg, dark: n.length >= 3 && (n[0] + n[1] + n[2]) / 3 < 128 };
      });
      check(
        `at 390px the phone is painted in ${scheme}`,
        paint.dark === (scheme === 'dark'),
        `.fe background ${paint.bg}`,
      );

      // ⚠ The EXPLORER's own box, measured on `.fe` and `.fe__body` — not the
      // document. There is a known 8px overflow at 390px coming from the admin
      // shell's header, which another agent is fixing; asserting on
      // documentElement here would either hide behind their fix or fail for
      // their reason.
      const box = await mpage.evaluate(() => {
        const pick = (sel) => {
          const el = document.querySelector(sel);
          return el ? { sw: el.scrollWidth, cw: el.clientWidth } : null;
        };
        return {
          fe: pick('.fe'),
          body: pick('.fe__body'),
          toolbar: pick('.fe-toolbar'),
          filterbar: pick('.fe-filterbar'),
          doc: {
            sw: document.documentElement.scrollWidth,
            cw: document.documentElement.clientWidth,
          },
        };
      });
      const noOverflow =
        box.fe && box.fe.sw <= box.fe.cw && box.body && box.body.sw <= box.body.cw &&
        box.toolbar && box.toolbar.sw <= box.toolbar.cw;
      check(
        `at 390px (${scheme}) the explorer's own box does not scroll horizontally`,
        !!noOverflow,
        `fe ${box.fe?.sw}/${box.fe?.cw}, body ${box.body?.sw}/${box.body?.cw}, ` +
          `toolbar ${box.toolbar?.sw}/${box.toolbar?.cw}, filter row ${box.filterbar?.sw}/${box.filterbar?.cw} ` +
          `(the filter row scrolls ON ITSELF by design), document ${box.doc.sw}/${box.doc.cw}`,
      );
      check(
        `at 390px (${scheme}) the panel is a drawer, closed until asked for`,
        (await mpage.locator('[data-testid="sidenav"]').count()) === 0,
      );
      // ⚠ The drawer is CLOSED here, so the panel is not on screen at all — and
      // the row still must not come back. The toolbar's panel toggle is visible
      // at every width, so the destination is one tap away; keying the rule to
      // "is the panel currently painted" would add and remove a row from the
      // listing every time somebody opened or closed the drawer.
      check(
        `at 390px (${scheme}) a closed drawer still counts as offering Trash`,
        (await mpage
          .locator('.fe-list__row, .fe-grid__card')
          .evaluateAll((c) => c.filter((x) => /trash/i.test(x.textContent ?? '')).length)) === 0 &&
          (await mpage.locator('[data-testid="toolbar-nav"]').isVisible()),
      );
      const chipVisible = await mpage
        .locator('[data-testid="drive-search-palette"]')
        .isVisible()
        .catch(() => false);
      check(
        `at 390px (${scheme}) the search field keeps the row and drops only the shortcut chip`,
        (await mpage.locator('[data-testid="drive-search"]').count()) === 1 && !chipVisible,
        `field ${(await mpage.locator('[data-testid="drive-search"]').count())}, chip visible ${chipVisible}`,
      );
      await shot(mpage, `driveshell-390${scheme === 'dark' ? '-dark' : ''}.png`);
      if (scheme === 'light') {
        await mpage.locator('[data-testid="toolbar-nav"]').click();
        await sleep(700);
        check(
          'the drawer at 390px carries the "+ New" button and the storage line',
          (await mpage.locator('[data-testid="sidenav"].fe-sidenav--drawer [data-testid="sidenav-new"]').count()) === 1 &&
            (await mpage.locator('[data-testid="sidenav-quota"]').count()) === 1,
        );
        await shot(mpage, 'driveshell-drawer-390.png');
      }
      await mob.close();
    }

    // ══ the administrator — THE SAME SHELL ══════════════════════════════
    // gorunum:v3-shell — ⚠ this block used to assert the opposite of what it
    // asserts now, and deliberately: an administrator was given the "standard"
    // explorer (no header search field, no filter row, `sidenav-upload` instead
    // of "+ New") while everybody else got the drive one. That was one product
    // wearing two faces, decided by `auth.isAdmin ? 'standard' : 'drive'` in the
    // web app, and it is exactly what this pass undid. The checks are inverted
    // here rather than deleted, because "the admin does not quietly drift back
    // onto a second shell" is worth a measurement of its own.
    const adm = await newContext(browser, 1440, 900);
    const apage = await adm.newPage();
    await signIn(apage, '/admin/', ADMIN);
    await apage.goto(`${URL}/admin/explore`);
    await waitForExplorer(apage);
    check(
      'an administrator gets the SAME header and the SAME "+ New" as everybody else',
      (await apage.locator('[data-testid="drive-search"]').count()) === 1 &&
        (await apage.locator('[data-testid="drive-search-palette"]').count()) === 1 &&
        (await apage.locator('[data-testid="sidenav-new"]').count()) === 1 &&
        (await apage.locator('[data-testid="sidenav-upload"]').count()) === 0 &&
        (await apage.locator('[data-testid="sidenav-new-folder"]').count()) === 0,
      `search ${await apage.locator('[data-testid="drive-search"]').count()}, ` +
        `+New ${await apage.locator('[data-testid="sidenav-new"]').count()}, ` +
        `upload ${await apage.locator('[data-testid="sidenav-upload"]').count()}`,
    );
    check(
      'an administrator gets the view switcher on the breadcrumb row too, not back in the header',
      (await apage.locator('.fe-subhead__actions .fe-toolbar__view button').count()) === 3 &&
        (await apage.locator('.fe-toolbar .fe-toolbar__view').count()) === 0,
      `${await apage.locator('.fe-subhead__actions .fe-toolbar__view button').count()} in the ` +
        `breadcrumb row, ${await apage.locator('.fe-toolbar .fe-toolbar__view').count()} in the header`,
    );
    // ⚠ The filter row is drawn where there is a LISTING to filter, and
    // `/admin/explore` lands on the multi-storage virtual root, which is not
    // one. Asserting it before this click would fail for a reason that has
    // nothing to do with the administrator.
    await apage.locator('[data-testid="sidenav-storage-My files"]').click();
    await sleep(1300);
    check(
      'and the filter row, with its four chips, is there for an administrator as well',
      (await apage.locator('[data-testid="filterbar"]').count()) === 1 &&
        (await apage.locator('[data-testid="filterbar"] .fe-filterbar__chip').count()) === 4,
      `${await apage.locator('[data-testid="filterbar"] .fe-filterbar__chip').count()} chips`,
    );
    // ⚠ Renamed from `standard-profile-1440.png`: there is no "standard
    // profile" any more, and a file whose name asserts a removed concept is how
    // a screenshot outlives the thing it documented. Nothing links to the old
    // name (checked across docs + README). Published pictures are never
    // pruned either: an old one stays at its URL on filex.sh, and the new name
    // is a new picture (e2e/shots/README.md).
    await shot(apage, 'admin-shell-1440.png');
    await adm.close();

    // ══ no panel — the case the Trash row exists for ═════════════════════
    // Both directions of the rule, in a browser, with a real control:
    // without a panel there IS no other door to the bin, so the row stays;
    // and a SEARCH still must not answer with it.
    const emb = await newContext(browser, 1440, 900);
    const epage = await emb.newPage();
    const HOST = `${URL}/acme-portal.html`;
    await epage.route(HOST, (route) =>
      route.fulfill({
        contentType: 'text/html',
        body: EMBED_HOST(tokens.userToken, [{ name: 'My files' }, { name: 'Marketing' }]),
      }),
    );
    await epage.goto(HOST);
    await epage.waitForSelector('filex-explorer .fe', { timeout: 30_000 });
    await sleep(1800);
    await openRow(epage, 'My files');
    const embedListing = await epage.evaluate(() => {
      const rows = [...document.querySelectorAll('.fe-list__row, .fe-grid__card')];
      return {
        panel: document.querySelectorAll('[data-testid="sidenav"]').length,
        rows: rows.length,
        trash: rows.filter((r) => /trash/i.test(r.textContent ?? '')).length,
      };
    });
    check(
      'with NO panel, the listing still offers the Trash row — the door it was invented for',
      embedListing.panel === 0 && embedListing.rows > 0 && embedListing.trash === 1,
      `${embedListing.panel} panels, ${embedListing.rows} rows, ${embedListing.trash} of them Trash`,
    );
    await shot(epage, 'embed-no-panel-1440.png');

    await epage.evaluate(() => {
      const input = document.querySelector('.fe-toolbar input[type="search"]');
      if (!input) return;
      const setter = Object.getOwnPropertyDescriptor(
        window.HTMLInputElement.prototype,
        'value',
      ).set;
      setter.call(input, 'notes');
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
    await sleep(1800);
    const embedSearch = await epage.evaluate(() => {
      const rows = [...document.querySelectorAll('.fe-list__row, .fe-grid__card')];
      return {
        rows: rows.length,
        trash: rows.filter((r) => /trash/i.test(r.textContent ?? '')).length,
      };
    });
    check(
      'with NO panel, a search still does not answer with the Trash row',
      embedSearch.rows > 0 && embedSearch.trash === 0,
      `listing ${embedListing.rows} rows / ${embedListing.trash} Trash → ` +
        `search ${embedSearch.rows} rows / ${embedSearch.trash} Trash`,
    );
    await emb.close();
  } finally {
    await browser.close();
  }
}

// ── main ──────────────────────────────────────────────────────────────────
let proc = null;
try {
  proc = await boot();
  const tokens = await seed();
  await run(tokens);
} finally {
  if (proc && !process.env.SHOTS_KEEP) proc.kill();
  if (process.env.SHOTS_KEEP) log(`instance left running at ${URL}`);
}

const failed = results.filter((r) => !r.ok);
console.log(`\n${results.length - failed.length}/${results.length} checks passed`);
if (failed.length) {
  for (const f of failed) console.log(`  FAILED: ${f.name}${f.detail ? ` — ${f.detail}` : ''}`);
  process.exitCode = 1;
}

// ── the note the header points at ─────────────────────────────────────────
//
// PROPOSAL, not done here: this script is no longer about a "drive shell",
// because there is no other shell for it to be contrasted with. Renaming it to
// `shell.mjs` (and the `driveshell/` set → `shell/`,
// with the `driveshell-*.png` prefix following) would make the name say what
// the file measures. It is left alone on purpose: two PNGs in that directory
// are linked from README.md ("The drive shell" / "Searching in the drive
// shell", also wording that no longer matches), the release process reads
// those captions, and moving screenshots is a job for whoever owns README in
// the same pass — a rename here alone would break the two links the repo's
// front page depends on.
//
// Whoever does it: the only other references are e2e/README.md (if it lists
// the shot scripts) and package.json scripts, if any.
