// Retakes every screenshot the README shows — in English, against the build in
// this working tree.
//
// It exists because the alternative is what happened: the share dialog picture
// was two releases out of date (no download limit) and the markdown viewer
// picture had Turkish buttons in it. A screenshot is a promise about what the
// product looks like now, so retaking them is a release step
// (docs/CONTRIBUTING.md → Release process), and a release step has to be one
// command.
//
//   node e2e/shots/capture.mjs        (from the repo root)
//
// Environment:
//   FILEX_BIN        path to a filex binary (default: ../bin/filex[.exe])
//   SHOTS_URL        use an ALREADY-RUNNING instance instead of spawning one
//   SHOTS_STORAGE    where to write the demo fixtures (this machine's view)
//   SHOTS_MOUNT      the same directory as the SERVER sees it (differs when the
//                    server runs in a VM/WSL/container; defaults to SHOTS_STORAGE)
//   SHOTS_OUT        output directory (default: e2e/.artifacts/shots/capture/,
//                    the capture folder named in ./release.mjs)
//   SHOTS_KEEP=1     leave the instance running for poking around
//   SHOTS_PLUGIN_BIN a prebuilt example plugin (else: go build, then WSL)
//   SHOTS_ALLOW_SKIP=1  do not fail when a shot could not be taken
//
// `demo-landing.png` needs a SECOND instance: demo mode replaces the login page,
// so it cannot be shot from the instance everything else is shot from. When
// this script boots its own instance it boots that one too, after the main
// pass (see demoPass). Against SHOTS_URL it cannot, and SHOTS_DEMO=1 is the
// way to point it at a demo-mode instance you started yourself.
//
// Every shot is taken with the UI language pinned to English three ways over:
// the browser locale, the stored preference and the server default. Getting a
// half-Turkish dialog into the repo took one of those being unset.

import { spawn } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { chromium } from '@playwright/test';
import { goBuild } from '../../scripts/lib/go-build.mjs';
import { SCENE_CONTEXT, sceneServerEnv, stageClock } from './clock.mjs';
import { seedFixtures, syncAndWait } from './fixtures.mjs';
import { growUntilShown } from './frame.mjs';
import { configureMail, startMailSink } from './mailsink.mjs';
import { shotsDir } from './release.mjs';

const HERE = dirname(fileURLToPath(import.meta.url));
const REPO = resolve(HERE, '../..');

const PORT = Number(process.env.SHOTS_PORT ?? 5298);
const URL = process.env.SHOTS_URL ?? `http://127.0.0.1:${PORT}`;
const OUT = process.env.SHOTS_OUT ?? shotsDir();
const STORAGE = process.env.SHOTS_STORAGE ?? join(tmpdir(), 'filex-shots-storage');
const MOUNT = process.env.SHOTS_MOUNT ?? STORAGE;
const DATA = process.env.SHOTS_DATA ?? join(tmpdir(), 'filex-shots-data');
// The host the share links in the screenshots are shown with. The instance is
// reached at URL (a loopback address); a README picture of a link reading
// `http://127.0.0.1:5298/s/…` teaches the reader nothing, so the PUBLIC url —
// which is what the link actually renders from — gets a presentable value.
const PUBLIC_URL = process.env.SHOTS_PUBLIC_URL ?? 'https://files.example.com';
const EMAIL = 'demo@demo.com';
const PASSWORD = 'demo-shots';

const log = (...a) => console.log('•', ...a);

// Shots this run was asked for and could not take. ⚠ A skipped shot is a
// FAILURE, not a warning: the repo keeps whatever picture is already committed,
// so the release ships an old screenshot that reads as a current promise. This
// is exactly how admin-plugins.png stayed six releases out of date.
// SHOTS_ALLOW_SKIP=1 opts out, deliberately, for a partial local run.
const skipped = [];
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const firstLine = (err) => String(err.message).split(String.fromCharCode(10))[0];

// ── the instance ──────────────────────────────────────────────────────────
function defaultBin() {
  for (const p of [join(REPO, 'bin/filex'), join(REPO, 'bin/filex.exe')]) {
    if (existsSync(p)) return p;
  }
  return null;
}

async function waitForHealth(deadlineMs = 30_000, base = URL) {
  const until = Date.now() + deadlineMs;
  while (Date.now() < until) {
    try {
      const r = await fetch(`${base}/healthz`);
      if (r.ok) return;
    } catch {
      /* not up yet */
    }
    await sleep(300);
  }
  throw new Error(`no healthy instance at ${base}`);
}

function freePort() {
  return new Promise((resolvePort, reject) => {
    const srv = createServer();
    srv.on('error', reject);
    srv.listen(0, '127.0.0.1', () => {
      const { port } = srv.address();
      srv.close(() => resolvePort(port));
    });
  });
}

// binPath is the binary this run can drive from the command line (for the
// thumbnail backfill). Null when pointed at an instance we did not start.
let binPath = null;

async function boot() {
  if (process.env.SHOTS_URL) {
    log(`using the instance already running at ${URL}`);
    binPath = process.env.FILEX_BIN ?? null;
    await waitForHealth();
    return null;
  }
  const bin = process.env.FILEX_BIN ?? defaultBin();
  if (!bin) {
    throw new Error('no filex binary — run `pnpm run build:all` or set FILEX_BIN');
  }
  rmSync(DATA, { recursive: true, force: true });
  mkdirSync(DATA, { recursive: true });
  binPath = bin;
  log(`booting ${bin} on :${PORT}`);
  // ⚠ `filex serve` takes NO flags — listen address and data dir come from the
  // environment (FILEX_LISTEN / FILEX_DATA_DIR). Passing --listen exits with
  // "unknown flag" before anything starts.
  const proc = spawn(bin, ['serve'], {
    env: {
      ...process.env,
      FILEX_LISTEN: `127.0.0.1:${PORT}`,
      FILEX_DATA_DIR: DATA,
      FILEX_ADMIN_EMAIL: EMAIL,
      FILEX_ADMIN_PASSWORD: PASSWORD,
      FILEX_DEFAULT_LOCALE: 'en',
      FILEX_PUBLIC_URL: PUBLIC_URL,
      // ⚠ The protocol listeners are on for the shots instance, and on a
      // throwaway port each. The connection guide renders a red "this endpoint
      // is switched off" banner otherwise — true for a default install, and a
      // picture of the release's headline feature captioned "switched off" is
      // not what the README should show.
      FILEX_SFTP: '1',
      FILEX_SFTP_ADDR: '127.0.0.1:0',
      FILEX_FTPS: '1',
      FILEX_FTPS_ADDR: '127.0.0.1:0',
      FILEX_NFS: '1',
      FILEX_NFS_ADDR: '127.0.0.1:0',
      FILEX_SECRET_KEY: 'screenshots-only-key-not-a-real-secret',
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

// ── seeding ───────────────────────────────────────────────────────────────
async function api(token, path, init = {}) {
  const res = await fetch(`${URL}${path}`, {
    ...init,
    headers: {
      'Content-Type': 'application/json',
      ...(token ? { Authorization: `Bearer ${token}` } : {}),
      ...(init.headers ?? {}),
    },
  });
  return res;
}

async function seed() {
  // SHOTS_SKIP_SEED keeps an already-prepared instance as it is — the second
  // pass after an out-of-band `filex thumb backfill` (a server running in a VM
  // cannot be driven from here) would otherwise wipe the fixtures it just
  // rendered thumbnails for.
  if (process.env.SHOTS_SKIP_SEED) {
    log('reusing the instance as-is (SHOTS_SKIP_SEED=1)');
    const res = await api(null, '/api/auth/login', {
      method: 'POST',
      body: JSON.stringify({ email: EMAIL, password: PASSWORD }),
    });
    if (!res.ok) throw new Error(`login failed: ${res.status}`);
    return (await res.json()).token;
  }
  log(`seeding fixtures into ${STORAGE}`);
  seedFixtures(STORAGE);

  const login = await api(null, '/api/auth/login', {
    method: 'POST',
    body: JSON.stringify({ email: EMAIL, password: PASSWORD }),
  });
  if (!login.ok) throw new Error(`login failed: ${login.status} ${await login.text()}`);
  const { token } = await login.json();

  // English on the account too, so anything rendered server-side agrees with
  // the browser.
  await api(token, '/api/auth/profile', {
    method: 'PATCH',
    body: JSON.stringify({ locale: 'en', display_name: 'Demo' }),
  });

  const existing = await (await api(token, '/api/admin/storages')).json();
  for (const s of Array.isArray(existing) ? existing : []) {
    if (s.name === 'demo') await api(token, `/api/admin/storages/${s.id}`, { method: 'DELETE' });
  }
  const made = await api(token, '/api/admin/storages', {
    method: 'POST',
    body: JSON.stringify({
      name: 'demo',
      driver: 'local',
      mount_path: MOUNT,
      config: { root: MOUNT },
      sync_mode: 'ondemand',
      sync_interval_s: 0,
      enabled: true,
      read_only: false,
      // #381: new storages are born with per-item access control on since 0.63; these pictures were taken of one with it off.
      rbac_enabled: false,
    }),
  });
  if (!made.ok) throw new Error(`storage create failed: ${made.status} ${await made.text()}`);

  const storage = await made.json();

  // Index the folders so the grid has nodes…
  for (const p of ['demo://', 'demo://Photos', 'demo://Documents']) {
    await api(token, `/api/files/manager?q=index&path=${encodeURIComponent(p)}`);
  }
  // …and run a sync, which is what enqueues the thumbnail jobs. Listing alone
  // does not: the grid renders generic icons and the hero shot looks like a
  // product with no previews.
  await syncAndWait(api, token, storage.id);
  return token;
}

/**
 * backfillThumbs renders thumbnails for files that were placed on disk rather
 * than uploaded.
 *
 * ⚠ The pipeline runs on UPLOAD (handlers/manager.go). Fixtures written
 * straight into the storage root are indexed by a sync but never dispatched,
 * so without this the hero shot is a grid of generic file icons — which is
 * exactly what it looked like the first time this script ran.
 */
function backfillThumbs(bin) {
  if (!bin) {
    log('⚠ no local binary — run `filex thumb backfill` yourself for thumbnails');
    return;
  }
  return new Promise((resolve) => {
    const p = spawn(bin, ['thumb', 'backfill'], {
      env: { ...process.env, FILEX_DATA_DIR: DATA },
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    p.stdout.on('data', (d) => process.env.SHOTS_VERBOSE && process.stdout.write(d));
    p.on('close', () => resolve());
  });
}

/** Revokes any link already on a file, so the dialog's "Existing links" list
 *  shows the one this run just made rather than a pile from earlier runs. */
async function clearShares(token, path) {
  const res = await api(token, `/api/files/share?path=${encodeURIComponent(path)}`);
  const body = await res.json().catch(() => ({}));
  for (const s of body.shares ?? []) {
    await api(token, `/api/files/share/${s.uuid}`, { method: 'DELETE' });
  }
}

/** Waits until the photo tiles have real thumbnails — a grid of generic icons
 *  is not the screenshot anybody wants. */
async function waitForThumbs(token, tries = 60) {
  for (let i = 0; i < tries; i++) {
    const res = await api(token, `/api/files/manager?q=index&path=${encodeURIComponent('demo://Photos')}`);
    const body = await res.json().catch(() => ({}));
    const files = (body.files ?? []).filter((f) => f.type === 'file');
    const ready = files.filter((f) => f.thumb_url);
    if (files.length && ready.length >= Math.min(6, files.length)) {
      log(`thumbnails ready (${ready.length}/${files.length})`);
      return;
    }
    await sleep(500);
  }
  log('⚠ thumbnails never finished — the grid shot will show icons');
}

// ── the shots ─────────────────────────────────────────────────────────────
async function newContext(browser, scheme, height = 940) {
  const ctx = await browser.newContext({
    ...SCENE_CONTEXT,
    viewport: { width: 1600, height },
    deviceScaleFactor: 2,
    locale: 'en-US',
    colorScheme: scheme,
    /* ⚠⚠ NO SERVICE WORKER. The admin UI is a PWA: once its worker is
       registered it answers from its own cache, and a picture then shows the
       bundle of an EARLIER build — the pack agent's first look at Connections
       had the Storages tab that this release removed, which reads exactly
       like a regression (v0.43.0). A screenshot must be of the build in this
       tree, so the worker is blocked outright rather than reloaded around. */
    serviceWorkers: 'block',
  });
  // The stored preference wins over browser detection — pin it before any app
  // code runs.
  await ctx.addInitScript(() => {
    localStorage.setItem('filex.locale', 'en');
    // ⚠ The exact key the explorer checks (packages/core lib/tour.ts → TOUR_LS_KEY).
    // Guessing it wrong leaves the onboarding tour open, and the tour's
    // backdrop swallows every click the capture needs to make.
    localStorage.setItem('filex.tourDone', '1');
    // …and the desktop-app promo banner, which otherwise parks itself across
    // the bottom of every explorer shot.
    localStorage.setItem('filex.installPrompt.dismissed', '1');
  });
  // The scene's clock (clock.mjs): the same dates in every run.
  await stageClock(ctx);
  return ctx;
}

// ⚠ By id, and waiting for a LANDING route specifically. Matching the fields by
// label picked up the wrong control and the submit never fired — and because
// the login page's own URL already contains "/admin/", a `waitForURL(/\/admin\//)`
// resolved instantly and every later step ran signed OUT.
//
// ⚠ `home` is in the list since 2026-09-12: signing in used to land on the
// dashboard, and the product now opens every role on /admin/home (the explorer
// with the `.home` sentinel — see web/src/router/index.ts). Without it this
// waited 20s on a page that had already arrived.
async function signIn(page) {
  await page.goto(`${URL}/admin/login`);
  await page.fill('#email', EMAIL);
  await page.fill('#password', PASSWORD);
  await page.click('button[type="submit"]');
  await page.waitForURL(/\/admin\/(home|dashboard|explore)/, { timeout: 20_000 });
}

async function dismissTour(page) {
  for (let i = 0; i < 6; i++) {
    const skip = page.locator('.fe-tour button', { hasText: /skip|close|got it/i });
    if ((await skip.count()) === 0) return;
    await skip.first().click().catch(() => {});
    await sleep(200);
  }
}

// Opens the Share dialog for the current selection ("Share / Permissions" before v0.43.0).
//
// ⚠ Selecting a file no longer puts a TEXT button on screen: the row under the
// breadcrumb is the selection bar (gorunum:v2), whose entries are icon-only —
// the label lives in `aria-label`/`title`. The previous version of this step
// searched every visible button for the text "Share / Permissions", found
// nothing, and timed out on `.fx-perm-modal`.
//
// ⚠ By data-testid on purpose. The bar renders a second, INVISIBLE copy of
// every icon button to measure widths for folding (Toolbar.vue), and that copy
// carries `data-key` — but not `data-testid`, so this cannot pick the ghost.
// When the viewport is narrow enough that `access` folded away, it is in the
// bar's own "⋯" instead, by label.
async function openAccess(page) {
  const direct = page.locator('[data-testid="selbar-access"]');
  if (await direct.count()) {
    await direct.first().click();
    return;
  }
  await page.locator('[data-testid="selbar-more"]').click();
  await page.locator('.fe-ctx__item', { has: page.locator('.fe-ctx__label', { hasText: /^Share$/i }) }).first().click();
}

// The explorer lives at /admin/explore; ?storage= opens it inside one storage
// rather than on the storage list. Sub-folders are reached the way a user
// reaches them — by opening the row.
//
// ⚠ Rows and tiles are found by `data-fe-path`, the one attribute every view
// puts on an entry. This used to wait for `.fe-list__row, .fe-grid__item`, and
// `.fe-grid__item` stopped existing when the grid was rebuilt (its tiles are
// `.fe-grid__card` now). Nobody noticed while the storage opened in the list;
// since v0.43.0 a person's view mode is kept on their ACCOUNT, so the grid the
// light hero pass chose is what the dark pass opens in, and the old selector
// waited 25 s for a list that was never drawn.
async function openExplorer(page, folder = '') {
  await page.goto(`${URL}/admin/explore?storage=demo`);
  await page.waitForSelector('[data-fe-path^="demo://"]', { timeout: 25_000 });
  await dismissTour(page);
  await sleep(800);
  if (folder) {
    await page.locator(`[data-fe-path="demo://${folder}"]`).first().dblclick();
    await page.waitForSelector(`[data-fe-path^="demo://${folder}/"]`, { timeout: 15_000 });
    await sleep(1500);
  }
}

async function setGridView(page) {
  // The toolbar renders every action twice — once in an aria-hidden measuring
  // strip that still has a box. Click only the real one.
  await page.evaluate(() => {
    const real = [...document.querySelectorAll('button')].filter(
      (b) => !b.closest('.fe-toolbar__measure') && !b.closest('[aria-hidden="true"]'),
    );
    const grid = real.find((b) => /grid/i.test(b.getAttribute('title') ?? b.getAttribute('aria-label') ?? ''));
    grid?.click();
  });
  await sleep(900);
}

async function shot(target, name) {
  mkdirSync(OUT, { recursive: true });
  const path = join(OUT, name);
  await target.screenshot({ path });
  log(`wrote ${name}`);
}

/**
 * installExamplePlugin builds backend/examples/plugin-memfs and installs it
 * through the very API the admin page uses, so the plugins screenshot shows a
 * REAL running plugin rather than an empty table.
 *
 * The binary is built for the machine this script runs on, because that is
 * the machine running the instance being shot. With no Go toolchain it says
 * so and returns false: the shot is then skipped rather than showing an empty
 * table that claims to be the feature.
 */
async function installExamplePlugin(token) {
  // SHOTS_PLUGIN_BIN: an already-built plugin, for the same reason
  // FILEX_BIN exists. On this Windows workstation the Go toolchain lives
  // in WSL, so `go build` here is ENOENT while a binary cross-built there
  // is perfectly good.
  let out = process.env.SHOTS_PLUGIN_BIN ?? null;
  if (out && !existsSync(out)) {
    // Told exactly where the binary is and it is not there: that is a typo to
    // fix, not a shot to quietly drop.
    throw new Error(`SHOTS_PLUGIN_BIN does not exist: ${out}`);
  }
  if (!out) {
    // ⚠ Built for the machine this script runs on, which is the machine
    // running the instance. On a Windows workstation whose Go lives in WSL,
    // scripts/lib/go-build.mjs cross-builds it there.
    out = join(tmpdir(), process.platform === 'win32' ? 'filex-shot-memfs.exe' : 'filex-shot-memfs');
    try {
      goBuild({ cwd: join(REPO, 'backend'), pkg: './examples/plugin-memfs', out, ldflags: '', log });
    } catch (err) {
      log(`plugin build failed: ${firstLine(err)}`);
      return false;
    }
  }
  const form = new FormData();
  form.append('name', 'memfs');
  form.append('file', new Blob([readFileSync(out)]), 'memfs');
  const res = await fetch(`${URL}/api/admin/plugins`, {
    method: 'POST',
    headers: { Authorization: `Bearer ${token}` },
    body: form,
  });
  if (!res.ok) {
    log(`plugin install failed (${res.status}) - skipping that shot`);
    return false;
  }
  // Starting is asynchronous: the row says "starting" until the handshake
  // and the describe are done, and a picture of that shows nothing.
  for (let i = 0; i < 40; i++) {
    const list = await api(token, '/api/admin/plugins');
    const body = await list.json().catch(() => ({}));
    const row = (body.plugins ?? [])[0];
    if (row?.state === 'running') return true;
    if (row?.state === 'refused') {
      log(`plugin refused: ${row.state_error ?? ''}`);
      return false;
    }
    await sleep(250);
  }
  log('plugin never reached running - skipping that shot');
  return false;
}

/**
 * The demo landing replaces the login page on an instance booted with
 * FILEX_DEMO_MODE=true, so it is shot from wherever `base` points.
 */
async function shootDemoLanding(browser, base) {
  const dctx = await newContext(browser, 'light', 1000);
  const dpage = await dctx.newPage();
  await dpage.goto(`${base}/admin/login`);
  await dpage.waitForSelector('text=/Open the demo|demo/i', { timeout: 15_000 });
  await sleep(1500);
  // ⚠ The landing PRINTS the demo password (FILEX_DEMO_PASS, default
  // "demo"). Booting the demo instance with this script's own PASSWORD —
  // the obvious move, since the seed pass signs in with it — puts
  // "password: demo-shots" in the README, a credential that opens nothing
  // anybody reading it can reach. 2026-09-13 run did exactly that.
  if ((await dpage.locator('body').innerText()).includes(PASSWORD)) {
    throw new Error(
      `demo-landing would show this script's own password ("${PASSWORD}") — ` +
        'boot the demo instance without FILEX_DEMO_PASS so it shows the default',
    );
  }
  // ⚠ The landing runs past a 1000px window, and its last paragraph (the
  // "Also included" line) was sliced in two at the picture's foot (0.56).
  await growUntilShown(dpage, ['document'], { max: 2400, what: 'demo-landing.png' });
  await shot(dpage, 'demo-landing.png');
  await dctx.close();
}

/**
 * Boots a second, demo-mode instance of the same binary on its own port and
 * data dir, shoots the landing and stops it.
 *
 * ⚠ Until this existed `demo-landing.png` was a separate hand-run pass
 * (SHOTS_DEMO=1 against an instance booted in another shell), which is how a
 * release could get a landing picture from a different build than the rest.
 *
 * ⚠ FILEX_DEMO_USER / FILEX_DEMO_PASS are REMOVED from the inherited
 * environment, not merely left unset: the landing prints them, and the
 * picture must show the product's defaults.
 */
async function demoPass(browser) {
  const port = await freePort();
  const base = `http://127.0.0.1:${port}`;
  const data = mkdtempSync(join(tmpdir(), 'filex-shots-demo-'));
  const env = {
    ...process.env,
    FILEX_LISTEN: `127.0.0.1:${port}`,
    FILEX_DATA_DIR: data,
    FILEX_ADMIN_EMAIL: EMAIL,
    FILEX_ADMIN_PASSWORD: PASSWORD,
    FILEX_DEFAULT_LOCALE: 'en',
    FILEX_PUBLIC_URL: PUBLIC_URL,
    FILEX_DEMO_MODE: 'true',
    FILEX_SECRET_KEY: 'screenshots-only-key-not-a-real-secret',
    // The apps on the scene's clock (clock.mjs, part 5).
    ...sceneServerEnv(),
  };
  delete env.FILEX_DEMO_USER;
  delete env.FILEX_DEMO_PASS;
  log(`booting a demo-mode instance on :${port} for demo-landing.png`);
  const demo = spawn(binPath, ['serve'], { env, stdio: ['ignore', 'pipe', 'pipe'] });
  demo.stdout.on('data', (d) => process.env.SHOTS_VERBOSE && process.stdout.write(d));
  demo.stderr.on('data', (d) => process.env.SHOTS_VERBOSE && process.stderr.write(d));
  let exited = false;
  demo.on('exit', () => {
    exited = true;
  });
  try {
    await waitForHealth(30_000, base);
    if (exited) throw new Error(`the demo-mode instance exited — is :${port} taken?`);
    await shootDemoLanding(browser, base);
  } finally {
    demo.kill();
    for (let i = 0; i < 50 && !exited; i++) await sleep(100);
    rmSync(data, { recursive: true, force: true });
  }
}

async function run() {
  const proc = await boot();
  let sink = null;
  try {
    const token = await seed();
    // Mail set up and verified, on an instance this script started: the share
    // dialog below then offers "send by email" as a configured install does,
    // instead of an administrator's "Email is not set up" line under it
    // (share-modal.png, 0.52.0 and 0.53.0). Never on somebody else's instance
    // (SHOTS_URL): its mail settings are not this script's to overwrite.
    if (proc) {
      sink = await startMailSink();
      await configureMail((path, init) => api(token, path, init), sink.port);
      log(`mail goes to a sink on :${sink.port}`);
    } else {
      log('⚠ SHOTS_URL: mail left as the instance has it - the share dialog may say "Email is not set up"');
    }
    await backfillThumbs(binPath);
    // SHOTS_SEED_ONLY prepares an instance and stops. Two reasons to want it:
    // a server that has to be reached over a network cannot have its
    // `thumb backfill` driven from here, and the shots themselves leave traces
    // (created and revoked links) that would otherwise show up as the
    // dashboard's "recent activity" on the next run.
    if (process.env.SHOTS_SEED_ONLY) {
      log('seeded — rerun with SHOTS_SKIP_SEED=1 to capture');
      return;
    }
    await waitForThumbs(token);

    const browser = await chromium.launch();

    // SHOTS_DEMO: the instance at SHOTS_URL is a demo-mode one somebody booted
    // by hand, and the landing is the only thing to take from it.
    if (process.env.SHOTS_DEMO) {
      await shootDemoLanding(browser, URL);
      await browser.close();
      return;
    }

    // 1 + 2 — the hero: the explorer's thumbnail grid, both schemes.
    for (const scheme of ['light', 'dark']) {
      const ctx = await newContext(browser, scheme, 620);
      const page = await ctx.newPage();
      await signIn(page);
      await openExplorer(page, 'Photos');
      await setGridView(page);
      // ⚠ Playwright leaves the mouse where it last clicked, and the card
      // under it wears its hover state — a checkbox and a star nobody asked
      // for, on the one picture the README opens with. (The sidebar grew a
      // "My shares" entry in v0.43.0, which moved that leftover point onto a
      // thumbnail.) Park it somewhere neutral and let the hover settle.
      await page.mouse.move(4, 4);
      // ⚠ The navigation panel scrolls on its own, and at 620px its last
      // section (Connections) ended the panel as a bare heading: both of its
      // entries were below the fold, which reads as a heading over nothing
      // (0.56 README). The window grows until the panel hides nothing.
      await growUntilShown(page, ['.fe-sidenav__scroll'], { max: 1000, what: `explorer-grid-${scheme}.png` });
      await sleep(250);
      await shot(page, `explorer-grid-${scheme}.png`);
      await ctx.close();
    }

    const ctx = await newContext(browser, 'light');
    const page = await ctx.newPage();
    await signIn(page);

    // 3 — the operator panel. Taken FIRST: the share and preview steps below
    // land in the audit feed, and a dashboard whose "recent activity" is this
    // script's own share.create/share.delete churn tells the reader nothing.
    await page.goto(`${URL}/admin/dashboard`);
    await page.waitForSelector('.card', { timeout: 15_000 });
    await sleep(1200);
    await shot(page, 'admin-dashboard.png');

    // 3a - Plugins. A storage driver filex does not ship is the headline of
    // this release, and a picture of the empty table would show none of it,
    // so the example plugin is really installed and really running here.
    if (await installExamplePlugin(token)) {
      await page.goto(`${URL}/admin/plugins`);
      await page.waitForSelector('[data-testid="plugin-memfs"]', { timeout: 15_000 });
      await sleep(600);
      await shot(page, 'admin-plugins.png');
    } else {
      skipped.push('admin-plugins.png');
    }

    // 3b — the connection guide. filex being reachable AS S3, SFTP, FTPS and
    // NFS is the largest thing in this release and the README had no picture of
    // it; the guide is also the honest one to show, because it is built from
    // the live deployment rather than being a template with angle brackets.
    //
    // ⚠ SFTP on purpose: it is the protocol most readers already have a client
    // for, and its page shows both halves — the credential panel above and the
    // real commands below.
    await page.goto(`${URL}/admin/connections`);
    await page.waitForSelector('[data-testid="guide-protocol"]', { timeout: 15_000 });
    // The protocol is core's own list (ChoiceSelect, #160): click it, click SFTP.
    await page.locator('[data-testid="guide-protocol"]').click();
    await page.locator('[role="listbox"] [role="option"][data-value="sftp"]').click();
    await page.waitForSelector('[data-testid="guide-facts"]', { timeout: 15_000 });
    await sleep(800);
    // ⚠ At 940px the page ran on past the window and the picture stopped half
    // way through the sign-in line (0.56 README): the whole guide, then.
    {
      const before = page.viewportSize();
      await growUntilShown(page, ['document'], { max: 2400, what: 'connections-guide.png' });
      await shot(page, 'connections-guide.png');
      await page.setViewportSize(before);
    }

    // 4 — the share dialog, showing what it can actually do today: a PIN, an
    // expiry, a DOWNLOAD LIMIT and the one-line curl for the finished link.
    await clearShares(token, 'demo://Photos/aurora.png');
    await openExplorer(page, 'Photos');
    // The list, whatever view the account last left: the checkbox below is a
    // list row's (and the hero passes above chose the grid).
    await page.getByTestId('view-list').click();
    await page.waitForSelector('.fe-list__row', { timeout: 10_000 });
    // Select it through its checkbox — the one click that selects (issue #26).
    await page.locator('.fe-list__row .fe-list__check').first().click();
    await sleep(400);
    await openAccess(page);
    await page.waitForSelector('.fx-perm-modal', { timeout: 10_000 });
    // gorunum:v2-share — the dialog leads with the link switch and folds the
    // rest into named sections; the PIN / expiry / download-limit trio and the
    // one-line curl live under "Link options". (It used to be a `Link` tab.)
    await page.locator('[data-testid="share-options-toggle"]').click();
    await sleep(400);
    // The download limit is core's own list (ChoiceSelect, #160).
    await page.getByTestId('share-max-downloads').click();
    await page.locator('[role="listbox"] [role="option"][data-value="3"]').click();
    await page.locator('.fx-perm-create').click();
    await page.waitForSelector('.fx-perm-cli', { timeout: 10_000 });
    await sleep(600);
    await shot(page.locator('.fx-perm-modal'), 'share-modal.png');

    /* 3b — …and what the person at the other end opens.
       filex has ONE outward-facing screen — a share, a file request, an
       app's signing page and a PIN gate are all the same shell — and it is
       the only screen a stranger ever sees, so the README ought to show it.
       ⚠ The link is read out of the dialog that just created it, and opened
       in a context that has never met this instance: no session, no cookie,
       nothing of the explorer. A picture taken in the signed-in browser
       would be a different page than the one the recipient gets. */
    await page.keyboard.press('Escape');
    /* ⚠ The token comes from the SERVER's own record of the link, not from
       the dialog's text: the link is drawn ellipsised (`…ample.com/s/ab7f5a1…`)
       and a token read out of that is a 404 — which is a picture of the "not
       available" page, the one screen this shot must not be. */
    const shareList = await (await api(token, `/api/files/share?path=${encodeURIComponent('demo://Photos/aurora.png')}`)).json();
    const shareUrl = (shareList.shares ?? []).map((x) => x.url).filter(Boolean).pop() ?? '';
    const shareToken = (shareUrl.match(/\/s\/([A-Za-z0-9_-]{8,})/) ?? [])[1] ?? '';
    if (!shareToken) throw new Error(`no share link to open: ${JSON.stringify(shareList).slice(0, 200)}`);
    const pctx = await newContext(browser, 'light', 900);
    const ppage = await pctx.newPage();
    await ppage.goto(`${URL}/s/${shareToken}`);
    await ppage.waitForSelector('[data-testid="public-share-download"]', { timeout: 20_000 });
    /* ⚠ The picture of aurora.png is an <img> that loads after the card is
       drawn: shot as soon as Download is there, it can still be missing. The
       v0.50.0 release run took this README picture with a dot where the
       picture should be (the run before it had the picture). Wait for the
       picture itself to be decoded. */
    await ppage.waitForFunction(
      () => {
        const imgs = [...document.querySelectorAll('[data-testid="public-share-file"] img')];
        return imgs.length > 0 && imgs.every((i) => i.complete && i.naturalWidth > 0);
      },
      null,
      { timeout: 20_000 },
    );
    await ppage.mouse.move(0, 0);
    await sleep(700);
    await shot(ppage, 'public-share.png');
    await pctx.close();

    // 4 — the markdown VIEWER.
    // ⚠ Neither a double-click nor Space: double-clicking a .md opens the
    // standalone EDITOR (the first attempt at this shot was a raw-text pane),
    // and Space is the quick-look peek, which caught itself mid-animation.
    // The read-only preview is the context menu's "Preview" — the same route a
    // reader would take.
    await openExplorer(page, '');
    const readme = page.locator('[data-fe-path="demo://README.md"]').first();
    await readme.click({ button: 'right' });
    await sleep(500);
    // ⚠ Not /^Preview$/ — every context-menu item is prefixed with an emoji
    // ("👁Preview"), so an anchored match finds nothing.
    await page.locator('.fe-ctx__item', { hasText: 'Preview' }).first().click();
    // The CARD, not its body: the viewer's title bar and its actions are part
    // of what the picture is claiming to show.
    await page.waitForSelector('.fe-modal__card', { timeout: 15_000 });
    /* ⚠ The card is drawn before the file is read: a fixed two seconds after
       it appears is not enough on a busy machine. The v0.50.0 release run took
       this README picture of a card that said "Loading…" and nothing else.
       Wait for the rendered Markdown itself (README.md opens with a heading)
       and for the loading line to be gone. */
    await page.waitForFunction(
      () => {
        const card = document.querySelector('.fe-modal__card');
        return !!card && !!card.querySelector('.fe-preview__md h1') && !card.querySelector('.fe-preview__fallback');
      },
      null,
      { timeout: 20_000 },
    );
    await sleep(700);
    await shot(page.locator('.fe-modal__card').first(), 'viewer-markdown.png');
    await page.keyboard.press('Escape');

    await ctx.close();

    // The demo landing, from an instance of its own — only when this script
    // started the main one. Pointed at SHOTS_URL it has no binary to boot.
    if (proc) await demoPass(browser);
    await browser.close();

    if (skipped.length && !process.env.SHOTS_ALLOW_SKIP) {
      throw new Error(
        `not taken: ${skipped.join(', ')} — the committed picture stays, which ` +
        `means the release would ship a stale one. Fix the cause, or set ` +
        `SHOTS_ALLOW_SKIP=1 if you meant a partial run.`,
      );
    }
  } finally {
    if (proc && !process.env.SHOTS_KEEP) proc.kill();
    if (process.env.SHOTS_KEEP) log('instance left running (SHOTS_KEEP=1)');
    else if (sink) await sink.close();
  }
}

run().catch((e) => {
  console.error('✗', e.message);
  process.exit(1);
});
