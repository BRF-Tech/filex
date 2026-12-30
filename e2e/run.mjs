#!/usr/bin/env node
/**
 * e2e/run.mjs — the one entry point for filex's end-to-end suite.
 *
 * Three profiles, deliberately kept apart (and one diagnostic, boot-stress):
 *
 *   local        Hermetic Playwright run. Starts a filex binary on a free port
 *                against a throwaway data dir with a deterministic admin, waits
 *                for /healthz, runs every spec except the deployment smoke, and
 *                tears the whole thing down again. This is the release gate.
 *
 *   cypress      The SAME hermetic instance, driving web/cypress instead of
 *                Playwright. The two suites are not duplicates: Playwright
 *                walks user journeys through the UI, Cypress pins the HTTP
 *                contracts the UI is built on plus the admin screens that read
 *                them (web/cypress/README.md has the split). Both have to run
 *                with no secrets and against no live host.
 *
 *   deployment   Read-only smoke against a URL that is already live. Never
 *                run as part of a build check.
 *
 *   boot-stress  The same hermetic instance, and the sign-in page opened in
 *                fresh browser contexts back to back (lib/boot-stress.mjs,
 *                task #81). A diagnostic, not a gate.
 *
 * Mixing the live one into the others is what made the old setup unable to
 * answer the only question that matters before a release — "is this build
 * good?" — because a local run could go red merely because production was
 * slow. Keeping them separate is the point of this file.
 *
 * Usage:
 *   node e2e/run.mjs local
 *   node e2e/run.mjs local --s3                 # + an S3 server container and an s3 storage
 *   node e2e/run.mjs local --binary ../bin/filex.exe --keep
 *   node e2e/run.mjs local --base-path /filex   # served under a sub-path, behind a proxy
 *   node e2e/run.mjs local --shard 2/4          # one part of four, on a server of its own
 *   node e2e/run.mjs cypress
 *   node e2e/run.mjs cypress --spec "cypress/e2e/13-navigation-ui.cy.ts"
 *   node e2e/run.mjs deployment --url https://fm.example.com
 *   node e2e/run.mjs boot-stress --binary bin/filex --loads 1000
 *
 * Exit code is the suite's. A profile that cannot set up what it promised
 * fails loudly; it never quietly runs a smaller suite than you asked for.
 */

import { spawn, spawnSync } from 'node:child_process';
import { createServer } from 'node:net';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { unknownOptions, unknownOptionMessage } from './lib/args.mjs';
import { S3_HEALTH_PATH, S3_REGION, s3BucketArgs, s3Image, s3RemoveArgs, s3RunArgs } from './lib/s3server.mjs';
import { REPORT_PATH } from './lib/subpath-proxy.mjs';
import { artifactsDir, localSpecs, shardFromArgv, shardLabel, shardPlaywrightArgs } from './lib/shard.mjs';

const E2E_DIR = path.dirname(fileURLToPath(import.meta.url));
const REPO = path.resolve(E2E_DIR, '..');

const ADMIN_EMAIL = 'admin@local';
const ADMIN_PASSWORD = 'admin';

// ── argv ────────────────────────────────────────────────────────────────────

const argv = process.argv.slice(2);
const profile = argv[0];
const flag = (name) => argv.includes(`--${name}`);
const value = (name, fallback = undefined) => {
  const i = argv.indexOf(`--${name}`);
  return i >= 0 && argv[i + 1] && !argv[i + 1].startsWith('--') ? argv[i + 1] : fallback;
};

const PROFILES = ['local', 'cypress', 'deployment', 'boot-stress'];
if (!PROFILES.includes(profile)) {
  console.error(`usage: node e2e/run.mjs <${PROFILES.join('|')}> [options]\n`);
  console.error('  local       hermetic Playwright run against a binary this script starts');
  console.error('    --binary <path>   filex binary (default: bin/filex[.exe], or --build)');
  console.error('    --build           build the frontend + binary first');
  console.error('    --s3              also start an S3 server (versitygw) and register an s3 storage');
  console.error('    --port <n>        server port (default: a free one)');
  console.error('    --keep            leave the server (and data dir) running afterwards');
  console.error('    --grep <pattern>  pass through to playwright');
  console.error('    --grep-invert <p> pass through to playwright (leave these OUT)');
  console.error('    --base-path <p>   serve filex under this sub-path (FILEX_BASE_PATH, e.g. /filex)');
  console.error('                      behind a proxy that passes the full path (lib/subpath-proxy.mjs)');
  console.error('    --no-public-url   start filex without FILEX_PUBLIC_URL (it then reads its own address');
  console.error('                      from each request - 202-store-install holds a link to that)');
  console.error('    --shard <i/N>     run part i of N (Playwright --shard), on a server, port and output');
  console.error('                      directory of its own, so N parts can run side by side');
  console.error('');
  console.error('  cypress     hermetic Cypress run against the same kind of instance');
  console.error('    --binary / --build / --port / --keep as above');
  console.error('    --spec <pattern>  pass through to cypress (default: every spec)');
  console.error('    --browser <name>  cypress browser (default: electron, always present)');
  console.error('    --headed          show the browser');
  console.error('');
  console.error('  deployment  read-only smoke against a live URL');
  console.error('    --url <url>       required, e.g. https://fm.example.com');
  console.error('');
  console.error('  boot-stress the sign-in page in fresh contexts, back to back (task #81, lib/boot-stress.mjs)');
  console.error('    --binary / --build / --port / --keep as above');
  console.error('    --loads <n>       how many loads (default 1000)');
  console.error('    --close-after <ms|rand>  when each context closes after its form (default rand)');
  process.exit(2);
}

// ⚠⚠ An option this script does not know is an ERROR, not a no-op. See
// lib/args.mjs: a release gate once asked for three specs to be left out with
// an option that did not exist, got the whole suite instead, and the three it
// meant to exclude are what turned it red.
const strays = unknownOptions(argv.slice(1));
if (strays.length) {
  console.error(unknownOptionMessage(strays));
  process.exit(2);
}

// One part of the suite (lib/shard.mjs says why the split is Playwright's).
// A malformed --shard stops the run for the same reason an unknown option
// does: ignored, it would report a whole run as a part, or a part as a whole.
let SHARD = null;
try {
  SHARD = shardFromArgv(argv.slice(1));
} catch (err) {
  console.error(`[e2e] ${err.message}`);
  process.exit(2);
}
if (SHARD && profile !== 'local') {
  console.error(`[e2e] --shard splits the Playwright suite of the local profile; ${profile} does not take it`);
  process.exit(2);
}

// A sub-path deployment (FILEX_BASE_PATH): the server is started under this
// base and the suite reaches it through lib/subpath-proxy.mjs. '' = the root.
const BASE_PATH = value('base-path', '');
if (BASE_PATH && !/^(\/[A-Za-z0-9_~.-]+)+$/.test(BASE_PATH)) {
  console.error(`--base-path ${BASE_PATH}: a path like /filex (leading slash, no trailing slash)`);
  process.exit(2);
}

const cleanups = [];
let cleaning = false;
async function cleanup(why) {
  if (cleaning) return;
  cleaning = true;
  for (const fn of cleanups.reverse()) {
    try {
      await fn();
    } catch (err) {
      console.error(`[e2e] cleanup (${why}) failed: ${err.message}`);
    }
  }
}
for (const sig of ['SIGINT', 'SIGTERM']) {
  process.on(sig, async () => {
    await cleanup(sig);
    process.exit(130);
  });
}

// ── helpers ─────────────────────────────────────────────────────────────────

const log = (msg) => console.log(`[e2e] ${msg}`);

// The fake GitHub's directory (startServer), for the specs' environment.
let fakeGitHubDir = '';

function freePort() {
  return new Promise((resolve, reject) => {
    const srv = createServer();
    srv.on('error', reject);
    srv.listen(0, '127.0.0.1', () => {
      const { port } = srv.address();
      srv.close(() => resolve(port));
    });
  });
}

/**
 * Poll `url` until it answers 2xx. `stopIf`, when given, is asked before each
 * try and ends the wait at once with its reason (the process that should
 * answer has exited: 90 more seconds will not bring it back).
 */
async function waitFor(url, what, timeoutMs = 90_000, stopIf = () => null) {
  const deadline = Date.now() + timeoutMs;
  let lastErr = 'no attempt made';
  while (Date.now() < deadline) {
    const stop = stopIf();
    if (stop) throw new Error(`${what} never became ready at ${url}: ${stop}`);
    try {
      const res = await fetch(url, { signal: AbortSignal.timeout(3_000) });
      if (res.ok) return;
      lastErr = `HTTP ${res.status}`;
    } catch (err) {
      lastErr = err.message;
    }
    await new Promise((r) => setTimeout(r, 500));
  }
  throw new Error(`${what} never became ready at ${url} (${timeoutMs}ms): ${lastErr}`);
}

function run(cmd, args, opts = {}) {
  const res = spawnSync(cmd, args, { stdio: 'inherit', shell: process.platform === 'win32', ...opts });
  if (res.error) throw res.error;
  if (res.status !== 0) throw new Error(`${cmd} ${args.join(' ')} exited ${res.status}`);
}

function tryRun(cmd, args) {
  const res = spawnSync(cmd, args, { stdio: 'ignore', shell: process.platform === 'win32' });
  return res.status === 0;
}

/**
 * Run Playwright from THIS repo's install, never `npx`.
 *
 * ⚠ `npx playwright test` looks fine and is not. When the workspace install is
 * incomplete, npx quietly downloads its own copy — measured here: the project
 * pins 1.59.1 and npx fetched **1.62.1**, then failed to resolve
 * `@playwright/test` because the config imports the local one. A test runner
 * that silently swaps its own version is a suite you cannot reason about, and
 * the failure it produces points at the config rather than at the install.
 *
 * So: resolve the binary, and if it is not there, say what to run. A loud
 * failure beats a run on an unknown version.
 */
function playwright(specs, env) {
  const bin = path.join(
    E2E_DIR,
    'node_modules',
    '.bin',
    process.platform === 'win32' ? 'playwright.cmd' : 'playwright',
  );
  if (!fs.existsSync(bin)) {
    throw new Error(
      `Playwright is not installed in ${E2E_DIR}.\n` +
        `Run:  cd ${REPO} && pnpm install --force\n` +
        `(a plain \`pnpm install\` reports "Already up to date" when the store ` +
        `entry is missing — it validates the lockfile, not the files on disk).`,
    );
  }
  const args = ['test', ...specs, '--reporter=list'];
  const grep = value('grep');
  if (grep) args.push('--grep', grep);
  const grepInvert = value('grep-invert');
  if (grepInvert) args.push('--grep-invert', grepInvert);
  // A part: Playwright's --shard, and an output directory of its own
  // (Playwright empties its output directory when a run starts).
  args.push(...shardPlaywrightArgs(E2E_DIR, SHARD));

  // Windows needs a shell to run playwright.cmd, and a shell re-parses the
  // argument list. `--grep "a|b"` then loses its quotes and the `|` becomes a
  // pipe: measured here as `'locale' is not recognized as an internal or
  // external command`, which reads like a broken install rather than a quoting
  // bug. Quote anything that is not plainly safe.
  const useShell = process.platform === 'win32';
  const shellSafe = (a) => (/^[\w.:/\\=-]+$/.test(a) ? a : `"${a.replace(/(["\\])/g, '\\$1')}"`);
  const res = spawnSync(bin, useShell ? args.map(shellSafe) : args, {
    cwd: E2E_DIR,
    stdio: 'inherit',
    shell: useShell,
    env: { ...process.env, ...env },
  });
  return res.status ?? 1;
}

/**
 * Run Cypress from THIS repo's install (web/node_modules), never `npx` — the
 * same reason the Playwright launcher above refuses to: a runner that silently
 * fetches its own version is a suite you cannot reason about.
 *
 * The browser defaults to `electron`, which ships inside the Cypress binary.
 * Chrome is a fine choice on a workstation but it is not guaranteed on a CI
 * runner, and "the browser is missing" and "the app is broken" produce the
 * same red run.
 */
function cypress(env) {
  const webDir = path.join(REPO, 'web');
  const bin = path.join(
    webDir,
    'node_modules',
    '.bin',
    process.platform === 'win32' ? 'cypress.cmd' : 'cypress',
  );
  if (!fs.existsSync(bin)) {
    throw new Error(
      `Cypress is not installed in ${webDir}.\n` +
        `Run:  cd ${REPO} && pnpm install --force\n` +
        `(a plain \`pnpm install\` reports "Already up to date" when the store ` +
        `entry is missing — it validates the lockfile, not the files on disk).`,
    );
  }
  const args = ['run', '--browser', value('browser', 'electron')];
  if (flag('headed')) args.push('--headed');
  const spec = value('spec');
  if (spec) args.push('--spec', spec);

  // Windows needs a shell to run cypress.cmd, and a shell re-parses the
  // argument list — a glob like `cypress/e2e/1*.cy.ts` would be mangled. Same
  // quoting rule as the Playwright launcher.
  const useShell = process.platform === 'win32';
  const shellSafe = (a) => (/^[\w.:/\\=-]+$/.test(a) ? a : `"${a.replace(/(["\\])/g, '\\$1')}"`);
  const res = spawnSync(bin, useShell ? args.map(shellSafe) : args, {
    cwd: webDir,
    stdio: 'inherit',
    shell: useShell,
    env: { ...process.env, ...env },
  });
  return res.status ?? 1;
}

// ── local profile ───────────────────────────────────────────────────────────

function resolveBinary() {
  const explicit = value('binary');
  if (explicit) {
    const p = path.resolve(process.cwd(), explicit);
    if (!fs.existsSync(p)) throw new Error(`--binary ${p} does not exist`);
    return p;
  }
  const name = process.platform === 'win32' ? 'filex.exe' : 'filex';
  const p = path.join(REPO, 'bin', name);
  if (!fs.existsSync(p)) {
    throw new Error(
      `no binary at ${p}. Build one with --build, or point at yours with --binary <path>.`,
    );
  }
  return p;
}

function build() {
  log('building packages, web, embed assets and the binary…');
  run('pnpm', ['-r', '--filter', './packages/*', 'build'], { cwd: REPO });
  run('pnpm', ['--filter', './web', 'build'], { cwd: REPO });
  run('node', ['scripts/sync-embed.mjs'], { cwd: REPO });
  const out = path.join(REPO, 'bin', process.platform === 'win32' ? 'filex.exe' : 'filex');
  fs.mkdirSync(path.dirname(out), { recursive: true });
  // Through build-backend (goBuild): a native Go where there is one, else WSL
  // building from its own disk (~/wt mirror). A raw `go build` here failed on a
  // Windows machine whose only Go lives in WSL (2026-09-27).
  run('node', ['scripts/build-backend.mjs', '--out', out], { cwd: REPO });
  return out;
}

/** What filex writes when its port is already held (the guard below reads the same). */
const BIND_FAILURE = /bind:|address already in use|Only one usage of each socket address/i;

/** This attempt's port was taken between freePort() and filex's bind. */
class PortTaken extends Error {
  constructor(port, detail) {
    super(`port ${port} was taken by another process before filex bound it`);
    this.port = port;
    this.detail = detail;
  }
}

/**
 * Start the server on a free port; when that port is taken before filex binds
 * it, start again on another one (three attempts), unless --port named it.
 *
 * ⚠ Why: freePort() can only find a port that is free NOW. It closes its probe
 * and filex binds ~1.3 s later, after its migrations. Parts of a sharded run
 * (`--shard i/N`) start side by side on one machine, each asking for free
 * ports at the same moment, and the second one to ask can be handed the port
 * the first is about to bind. assertOurOwnInstance turns that into a refusal,
 * never into a run against the other part's server; this turns the refusal
 * into a second try.
 */
async function startServer(binary) {
  const fixed = Number(value('port')) || 0;
  const attempts = fixed ? 1 : 3;
  for (let attempt = 1; ; attempt++) {
    try {
      return await startServerOn(binary, fixed || (await freePort()));
    } catch (err) {
      if (!(err instanceof PortTaken)) throw err;
      if (attempt >= attempts) throw new Error(`${err.message}\n${err.detail}`);
      log(`${err.message}; trying another port (attempt ${attempt + 1} of ${attempts})`);
    }
  }
}

async function startServerOn(binary, port) {
  const dataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-e2e-'));
  // Set when this attempt lost its port: its cleanup then removes it even
  // under --keep, and keeps its log under a name of its own.
  let portTaken = false;
  // 127.0.0.1, never "localhost": on Windows localhost resolves to ::1 first,
  // and a server bound to 127.0.0.1 answers that with ECONNREFUSED. The health
  // probe and Playwright both hit this, and it looks exactly like a server that
  // failed to start.
  const baseURL = `http://127.0.0.1:${port}`;
  // Under --base-path the suite talks to a proxy, and the server's public URL
  // is the proxy's address plus the base; the harness itself (seeding, the
  // freshness check) talks to the server directly, under the base.
  const proxyPort = BASE_PATH ? await freePort() : 0;
  const publicURL = BASE_PATH ? `http://127.0.0.1:${proxyPort}${BASE_PATH}` : baseURL;
  const apiRoot = `${baseURL}${BASE_PATH}`;

  log(`starting ${path.basename(binary)} on ${baseURL}`);
  log(`data dir ${dataDir}`);

  const logFile = path.join(dataDir, 'server.log');

  // ⚠ The server's stdout/stderr go STRAIGHT to a file descriptor — never
  // through a Node pipe.
  //
  // The obvious version of this (`stdio: ['ignore','pipe','pipe']` plus
  // `child.stdout.pipe(createWriteStream(...))`) wedges the server it just
  // started, and it took a full red suite to notice. Draining a pipe needs
  // Node's event loop, but we run Playwright with `spawnSync`, which blocks
  // that loop for the entire suite. So nothing drains: the OS pipe buffer
  // (64 KiB on Windows) fills up, and filex — which logs one line per HTTP
  // request from inside the request path — blocks forever in write(2). Every
  // handler stops, /healthz included.
  //
  // Measured: the server answered 551 requests and then went dead to
  // everything for the rest of the run, which reads exactly like a product
  // deadlock. Handing the child a real fd takes Node out of the path.
  const logFd = fs.openSync(logFile, 'a');

  // A stand-in for GitHub's raw host (e2e/lib/fake-github.mjs): the specs
  // that install "from GitHub" (202-store-install) publish a repository by
  // writing files into fakeGitHubDir. Its own process, for the reason the
  // server's output is a file descriptor (above).
  const fakeGitHubPort = await freePort();
  fakeGitHubDir = path.join(dataDir, 'fake-github');
  fs.mkdirSync(fakeGitHubDir, { recursive: true });
  const ghLogFd = fs.openSync(path.join(dataDir, 'fake-github.log'), 'a');
  const gh = spawn(process.execPath, [path.join(E2E_DIR, 'lib', 'fake-github.mjs'), fakeGitHubDir, String(fakeGitHubPort)], {
    stdio: ['ignore', ghLogFd, ghLogFd],
  });
  cleanups.push(() => {
    gh.kill();
    try {
      fs.closeSync(ghLogFd);
    } catch {
      /* already gone */
    }
  });

  const child = spawn(binary, ['serve'], {
    env: {
      ...process.env,
      FILEX_DATA_DIR: dataDir,
      FILEX_LISTEN: `127.0.0.1:${port}`,
      // --no-public-url: filex judges its own address from each request (a
      // store link's filex_origin, among others) - the case an install
      // without FILEX_PUBLIC_URL is in. Not with --base-path, whose proxy
      // needs the public URL.
      ...(flag('no-public-url') && !BASE_PATH ? {} : { FILEX_PUBLIC_URL: publicURL }),
      ...(BASE_PATH ? { FILEX_BASE_PATH: BASE_PATH } : {}),
      FILEX_ADMIN_EMAIL: ADMIN_EMAIL,
      FILEX_ADMIN_PASSWORD: ADMIN_PASSWORD,
      // The prepared-copy cache normally starts at 64 MiB. 86-slow-storage-cache
      // needs a file over the threshold; moving the threshold costs 3 MiB per
      // case instead of 200. It changes nothing for the other specs — a storage
      // still has to be marked (or measured) slow before anything is prepared.
      FILEX_CACHE_MIN_SIZE: '1048576',
      // ⚠ Required for S3 access keys. Unlike an API token, an S3 secret has
      // to be recoverable — SigV4 sends a derived HMAC, not the secret — so it
      // is sealed at rest and issuing refuses outright without a key. Without
      // this the connections panel answers "no secret key configured", which is
      // the honest message and also exactly what 25-connections would measure.
      FILEX_SECRET_KEY: 'e2e-secret-key-not-for-production',
      // The SFTP endpoint is off by default (it opens a TCP port of its own),
      // but the connections panel is measured with it ON — a suite that ran
      // against a disabled endpoint would be measuring the "ask your operator"
      // state and calling it a pass.
      FILEX_SFTP: '1',
      FILEX_SFTP_ADDR: '127.0.0.1:0',
      // FTPS too, for the same reason: the connections panel is measured with
      // the endpoint ON, or the suite is measuring the "ask your operator"
      // state and calling it a pass.
      FILEX_FTPS: '1',
      FILEX_FTPS_ADDR: '127.0.0.1:0',
      // NFS too. ⚠ It is off by default in the product because NFSv3 has no
      // transport security; the suite turns it on because the panel is what is
      // being measured, and it binds to loopback only.
      FILEX_NFS: '1',
      FILEX_NFS_ADDR: '127.0.0.1:0',
      // ⚠ The app sources 171-app-plugin-updates and 177-plugin-requests
      // install from are small HTTP servers on 127.0.0.1. Plugin and app
      // downloads reach public addresses only (0.50.0, netguard); this opens
      // THIS machine to them and nothing else. Development and tests only -
      // never set on a server.
      FILEX_PLUGIN_LOOPBACK_SOURCES: '1',
      // GitHub installs read repositories from the fake GitHub above.
      FILEX_APP_GITHUB_RAW_BASE: `http://127.0.0.1:${fakeGitHubPort}`,
      // Debug unless the caller chose: the access line is written when an
      // answer FINISHES, and only the debug level also writes each request's
      // arrival with its socket (`http start ... peer=`). Without it a page
      // whose script "never reached the server" (task #81, a blank sign-in
      // page once in a few hundred loads) cannot be told from one whose
      // request arrived and hung. The log roughly doubles; it is kept in
      // e2e/.artifacts/server.log either way.
      FILEX_LOG_LEVEL: process.env.FILEX_LOG_LEVEL ?? 'debug',
    },
    stdio: ['ignore', logFd, logFd],
  });

  let exited = null;
  child.on('exit', (code, signal) => {
    exited = signal ? `signal ${signal}` : `code ${code}`;
  });

  cleanups.push(async () => {
    if (flag('keep') && !portTaken) {
      log(`--keep: server still on ${baseURL}, data dir ${dataDir}`);
      return;
    }
    child.kill();
    await new Promise((r) => setTimeout(r, 300));
    try {
      fs.closeSync(logFd);
    } catch {
      /* already gone */
    }
    // ⚠ Keep the server's log before the data dir goes.
    //
    // The dir is a mkdtemp and this line used to delete it unconditionally, so
    // the ONE file that says why a run went red was thrown away by the run
    // itself. That is not hypothetical: the local auth driver carries a
    // comment about a Cypress run where every login answered 401 with nothing
    // in the log to say why and it could not be reproduced — the reasons are
    // logged now, and this is what stops them being deleted before anyone
    // reads them. CI uploads this path with the screenshots and video.
    //
    // A part of a sharded run keeps its log in a directory of its own
    // (.artifacts/shard-i-of-N): parts run side by side and would otherwise
    // overwrite each other's. An attempt that lost its port keeps its log
    // under another name, so it cannot overwrite the log of the attempt that
    // ran the suite (cleanups run newest first).
    try {
      const keepDir = artifactsDir(E2E_DIR, SHARD);
      fs.mkdirSync(keepDir, { recursive: true });
      if (fs.existsSync(logFile)) {
        fs.copyFileSync(logFile, path.join(keepDir, portTaken ? `server-port-${port}-taken.log` : 'server.log'));
      }
      const proxyLogFile = path.join(dataDir, 'subpath-proxy.log');
      if (fs.existsSync(proxyLogFile)) {
        fs.copyFileSync(proxyLogFile, path.join(keepDir, 'subpath-proxy.log'));
      }
    } catch (err) {
      log(`could not keep the server log: ${err.message}`);
    }
    fs.rmSync(dataDir, { recursive: true, force: true });
  });

  const serverLog = () => (fs.existsSync(logFile) ? fs.readFileSync(logFile, 'utf8') : '');
  try {
    try {
      await waitFor(`${baseURL}/healthz`, 'filex', 90_000, () => (exited ? `the process exited (${exited})` : null));
    } catch (err) {
      const tail = serverLog().slice(-2000);
      throw new Error(`${err.message}${exited ? ` (process exited: ${exited})` : ''}\n${tail}`);
    }
    await assertOurOwnInstance(apiRoot, () => exited, logFile);
  } catch (err) {
    // Lost the port to another process (see startServer): say so, so the
    // caller can try another one. Anything else is the error it was.
    if (BIND_FAILURE.test(serverLog())) {
      portTaken = true;
      child.kill();
      throw new PortTaken(port, err.message);
    }
    throw err;
  }
  log('server is up');
  if (!BASE_PATH) return { baseURL, apiRoot, dataDir, proxy: null };

  // ⚠ Its own process, logging to a file descriptor — the same two reasons
  // the server gets them (see above, and lib/subpath-proxy.mjs).
  const proxyURL = `http://127.0.0.1:${proxyPort}`;
  const proxyLog = fs.openSync(path.join(dataDir, 'subpath-proxy.log'), 'a');
  const proxyChild = spawn(
    process.execPath,
    [path.join(E2E_DIR, 'lib', 'subpath-proxy.mjs'), '--base', BASE_PATH, '--upstream', baseURL, '--port', String(proxyPort)],
    { stdio: ['ignore', proxyLog, proxyLog] },
  );
  cleanups.push(() => {
    proxyChild.kill();
    try {
      fs.closeSync(proxyLog);
    } catch {
      /* already gone */
    }
  });
  await waitFor(`${proxyURL}${REPORT_PATH}`, 'the sub-path proxy', 20_000);
  await waitFor(`${proxyURL}${BASE_PATH}/healthz`, 'filex through the sub-path proxy', 20_000);
  log(`sub-path proxy on ${proxyURL}, filex under ${BASE_PATH} (public URL ${publicURL})`);
  return { baseURL: proxyURL, apiRoot, dataDir, proxy: proxyURL };
}

/**
 * The verdict of a --base-path run: every request the APP made went under the
 * base (lib/subpath-proxy.mjs says why that is the question). Returns the
 * exit code to report.
 */
async function subpathVerdict(proxyURL, code) {
  let r;
  let lastErr = null;
  // ⚠ A few tries: the connection the readiness probe left in fetch's pool has
  // long been closed by the proxy when the suite ends, and the first reuse of
  // it fails with a bare "fetch failed".
  for (let i = 0; i < 5 && !r; i++) {
    try {
      r = await (await fetch(`${proxyURL}${REPORT_PATH}`, { headers: { connection: 'close' } })).json();
    } catch (err) {
      lastErr = err;
      await new Promise((ok) => setTimeout(ok, 300));
    }
  }
  if (!r) {
    console.error(`[e2e] ✗ could not read the sub-path proxy's report: ${lastErr?.message} ${lastErr?.cause?.message ?? ''}`);
    return code || 1;
  }
  log(`sub-path proxy: ${r.forwarded} requests under ${BASE_PATH}, ${r.rescued} test-made ones redirected into it`);
  if (r.rescuedSamples.length) log(`  e.g. ${r.rescuedSamples.slice(0, 5).join(' · ')}`);
  if (!r.violations.length) {
    log('sub-path proxy: the app made no request outside the base');
    return code;
  }
  console.error(`[e2e] ✗ the APP made ${r.violations.length} request(s) outside ${BASE_PATH}:`);
  for (const v of r.violations.slice(0, 50)) {
    console.error(`[e2e]   ${v.method} ${v.url}  (site=${v.site} dest=${v.dest} referer=${v.referer})`);
  }
  return code || 1;
}

/**
 * Refuse to run against an instance this process did not start.
 *
 * ⚠ Measured 2026-09-05, twice in one afternoon and by two different agents.
 * When a port is already taken, `filex serve` fails to bind and exits — but
 * `/healthz` answers anyway, from the STRANGER, and `waitFor` cannot tell the
 * difference. Everything downstream then talks to somebody else's tree: the
 * seeder creates its storage there, the suite measures it, and the run reports
 * a confident number about a build nobody asked about. One probe came back
 * carrying storages ("My files", "Marketing") and tags ("design", "invoices")
 * it had never created, which is the only reason it was noticed at all.
 * Nothing errored, and nothing would have.
 *
 * Two independent checks, because either alone can be fooled:
 *
 *   1. the child process this run started is still alive. A bind failure is an
 *      exit — but the exit can arrive after `/healthz` has already answered,
 *      so it is checked here rather than at spawn time.
 *   2. the instance reports ZERO storages. A first-boot filex has none, so a
 *      non-empty list means the data directory behind this port is not the
 *      throwaway one we just made. This also catches a leftover instance of
 *      our own from an earlier unclean run.
 *
 * ⚠ Ordering matters: this runs BEFORE any seeding, so a refusal cannot leave
 * a storage row behind in somebody else's instance.
 */
async function assertOurOwnInstance(baseURL, exitedRef, logFile) {
  const readLog = () => (fs.existsSync(logFile) ? fs.readFileSync(logFile, 'utf8') : '');
  const why = (msg) =>
    new Error(
      `${msg}
${baseURL} is answering, but it is not the server this run started — most ` +
        `likely another agent or a leftover process already holds that port. Pick a ` +
        `different --port, or omit it and let a free one be chosen.
${readLog().slice(-1500)}`,
    );

  // 1. Did OUR child fail to bind?
  //
  // ⚠ Two earlier versions of this check let a foreign instance straight
  // through, and both failures are worth keeping written down because they are
  // the same mistake in two disguises: sampling a race instead of waiting for
  // its verdict.
  //
  //  a) "is `exited` set?", asked once, right after `waitFor`. `waitFor`
  //     returns on the FIRST 200 from /healthz, and when a stranger already
  //     holds the port that 200 arrives in milliseconds — while our own child
  //     is still running migrations. Nothing had exited yet, so the check
  //     passed and the seeder wrote a storage into the other agent's instance.
  //  b) the same, plus a fixed 1.5s settle. Measured: our child spends ~1.3s on
  //     migrations, cache setup and generating SFTP/FTPS keys BEFORE it ever
  //     touches the port, so the settle expired before the bind was attempted.
  //
  // So the wait has to be anchored to the child's own progress, not to a
  // stopwatch. `server.Run` logs `filex listening addr=…` on the line directly
  // above `ListenAndServe`, which makes it the marker for "the bind is about to
  // happen". Measured on a child whose port was taken: that line, then
  // `Error: listen tcp … bind: Only one usage of each socket address…`, then
  // exit 1 — all within ~2ms. So: wait for the marker, then settle briefly.
  //
  // ⚠ The marker alone proves nothing (the FAILING child logs it too). It is
  // only the starting gun for the settle window. (BIND_FAILURE is defined at
  // startServer, which also reads it to try another port.)
  const AT_BIND = /filex listening/;
  const deadline = Date.now() + 90_000;
  let settleUntil = null;
  for (;;) {
    const exited = exitedRef();
    if (exited) throw why(`the filex process this run started has exited (${exited}).`);
    const out = readLog();
    if (BIND_FAILURE.test(out)) {
      throw why('the filex process this run started could not bind the port.');
    }
    if (settleUntil === null && AT_BIND.test(out)) settleUntil = Date.now() + 750;
    if (settleUntil !== null && Date.now() >= settleUntil) break;
    if (Date.now() >= deadline) {
      throw why('the filex process this run started never reached its listener.');
    }
    await new Promise((r) => setTimeout(r, 50));
  }

  // 2. Is the instance FRESH?
  //
  // A first-boot filex has no storages, so a non-empty list means the data
  // directory behind this port is not the throwaway one we just made. This
  // catches the case the liveness check cannot: a leftover instance of our own,
  // or a stranger that has already been seeded — including by an earlier run
  // of this harness that went to the wrong place.
  //
  // ⚠ Ordering matters: both checks run BEFORE any seeding, so a refusal
  // cannot leave a storage row behind in somebody else's instance.
  let rows;
  try {
    const cookie = await adminCookie(baseURL);
    const res = await fetch(`${baseURL}/api/admin/storages`, { headers: { cookie } });
    if (!res.ok) throw new Error(`GET /api/admin/storages answered ${res.status}`);
    rows = await res.json();
  } catch (err) {
    // ⚠ Not swallowed into a pass. Being unable to ask the question is not the
    // same as the answer being "fresh", and this guard exists precisely for the
    // case where the thing on the other end is not what we think it is.
    throw why(`could not verify the instance is fresh: ${err.message}`);
  }
  const names = Array.isArray(rows) ? rows.map((s) => s?.name) : [];
  if (names.length > 0) {
    throw why(
      `a freshly started filex has no storages, and this one lists ${names.length}: ${names.join(', ')}.`,
    );
  }
}

/** Session cookie for the deterministic admin, the way a browser gets one. */
async function adminCookie(baseURL) {
  const login = await fetch(`${baseURL}/api/auth/login`, {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({ email: ADMIN_EMAIL, password: ADMIN_PASSWORD }),
  });
  if (!login.ok) throw new Error(`admin login failed: ${login.status} ${await login.text()}`);
  return (login.headers.getSetCookie?.() ?? []).map((c) => c.split(';')[0]).join('; ');
}

/**
 * Turn the protection period off (docs/TRASH-VERSIONING.md). It is on by
 * default and holds what was deleted for 30 days; the specs delete a file and
 * then purge it, or empty the trash, and look at what is gone.
 */
async function protectionPeriodOff(baseURL) {
  const res = await fetch(`${baseURL}/api/admin/protection`, {
    method: 'PATCH',
    headers: { 'content-type': 'application/json', cookie: await adminCookie(baseURL) },
    body: JSON.stringify({ recovery_days: 0 }),
  });
  if (!res.ok) throw new Error(`turning the protection period off failed: ${res.status} ${await res.text()}`);
}

/**
 * One local-driver storage, so the Cypress suite measures a populated instance.
 *
 * ⚠ A bare instance has ZERO storages, and most of these specs discover "the
 * first storage" and then quietly do nothing when there is none. That run
 * reports green while asserting almost nothing — the failure mode this whole
 * exercise exists to remove. Seeding one deterministic storage is what makes
 * the pass/fail number mean something.
 *
 * ⚠ The root of a local storage is `config.path`, not `mount_path` and not
 * `config.root` — `local.Driver.Init` reads `path` first (e2e/helpers/seed.ts
 * carries the full story and the bug it caused). It lives under the throwaway
 * data dir so a run cannot inherit the previous one's files.
 */
async function seedCypressStorage(baseURL, dataDir) {
  const root = path.join(dataDir, 'storages', 'cypress-local');
  fs.mkdirSync(root, { recursive: true });
  const cookie = await adminCookie(baseURL);
  const name = 'cypress-local';
  const res = await fetch(`${baseURL}/api/admin/storages`, {
    method: 'POST',
    headers: { 'content-type': 'application/json', cookie },
    body: JSON.stringify({
      name,
      driver: 'local',
      mount_path: root,
      enabled: true,
      // #351: a local storage nobody chose a mode for is born on live
      // watching (lazy) since 0.61. The specs on this storage were written
      // against a polled one (a full first scan, Sync now picking up files
      // written to disk), so it says so; 147-lazy-catalog covers the other.
      sync_mode: 'poll',
      // #381: new storages are born with per-item access control on since 0.63; the
      // Cypress specs open this storage as accounts nothing was granted to.
      rbac_enabled: false,
      config: { path: root },
    }),
  });
  if (!res.ok) {
    throw new Error(`seeding the cypress storage failed: ${res.status} ${await res.text()}`);
  }
  // Assert the server kept the root we asked for. A storage that silently
  // resolved somewhere else is how every spec ends up sharing one directory.
  const made = await res.json();
  const stored = made?.config?.path ?? made?.storage?.config?.path;
  if (stored && path.resolve(stored) !== path.resolve(root)) {
    throw new Error(`storage root drifted: asked ${root}, server stored ${stored}`);
  }
  log(`seeded local storage "${name}" at ${root}`);
  return name;
}

/**
 * An S3 server in Docker (lib/s3server.mjs: Versity S3 Gateway, posix
 * backend), plus an s3 storage registered through the admin API.
 */
async function startS3(baseURL) {
  if (!tryRun('docker', ['version'])) {
    throw new Error('--s3 needs Docker, and `docker version` failed. Not skipping silently.');
  }
  const image = s3Image();
  if (!tryRun('docker', ['image', 'inspect', image])) {
    log(`pulling ${image}…`);
    if (!tryRun('docker', ['pull', image])) {
      throw new Error(`--s3 could not pull ${image}. Set E2E_S3_IMAGE to a versitygw image this Docker has or can pull.`);
    }
  }

  const port = await freePort();
  const name = `filex-e2e-s3-${port}`;
  const access = 'filexe2e';
  const secret = 'filexe2esecret';
  const bucket = 'filex-e2e';

  run('docker', s3RunArgs({ image, name, hostPort: port, accessKey: access, secretKey: secret }));
  cleanups.push(() => {
    if (flag('keep')) {
      log(`--keep: the S3 server is still on http://127.0.0.1:${port} (container ${name})`);
      return;
    }
    tryRun('docker', s3RemoveArgs(name));
  });

  await waitFor(`http://127.0.0.1:${port}${S3_HEALTH_PATH}`, 'the S3 server');
  run('docker', s3BucketArgs(name, bucket));
  log(`S3 server (${image}) up on http://127.0.0.1:${port}, bucket ${bucket}`);

  // Register the storage the same way a human would: through the admin API.
  const login = await fetch(`${baseURL}/api/auth/login`, {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({ email: ADMIN_EMAIL, password: ADMIN_PASSWORD }),
  });
  if (!login.ok) throw new Error(`admin login failed: ${login.status} ${await login.text()}`);
  const cookie = (login.headers.getSetCookie?.() ?? []).map((c) => c.split(';')[0]).join('; ');

  // Two storages on the one server. The second lets a spec move between two
  // object stores: the source then hands the writer a network stream that
  // cannot rewind, a case a local-disk source never reaches (a file on disk
  // is seekable). Issue #27 lived exactly there.
  const [storageName, secondStorageName] = ['s3-e2e', 's3-e2e-b'];
  for (const [nameOf, prefix] of [[storageName, 'e2e'], [secondStorageName, 'e2e-b']]) {
    const create = await fetch(`${baseURL}/api/admin/storages`, {
      method: 'POST',
      headers: { 'content-type': 'application/json', cookie },
      body: JSON.stringify({
        name: nameOf,
        driver: 's3',
        mount_path: '/',
        enabled: true,
        // #381: new storages are born with per-item access control on since 0.63; the
        // specs on it were written against one open to every account by role.
        rbac_enabled: false,
        config: {
          endpoint: `http://127.0.0.1:${port}`,
          region: S3_REGION,
          bucket,
          prefix,
          access_key: access,
          secret_key: secret,
          path_style: true,
        },
      }),
    });
    if (!create.ok) {
      throw new Error(`registering the s3 storage ${nameOf} failed: ${create.status} ${await create.text()}`);
    }
    log(`s3 storage "${nameOf}" registered`);
  }
  return { storageName, secondStorageName, endpoint: `http://127.0.0.1:${port}`, bucket };
}

// ── main ────────────────────────────────────────────────────────────────────

async function main() {
  if (profile === 'deployment') {
    const url = value('url');
    if (!url) throw new Error('deployment profile needs --url (e.g. --url https://fm.example.com)');
    log(`read-only smoke against ${url}`);
    return playwright(['tests/90-deployment-smoke.spec.ts'], { E2E_BASE_URL: url });
  }

  const binary = flag('build') ? build() : resolveBinary();
  const { baseURL, apiRoot, dataDir, proxy } = await startServer(binary);
  const storageRootDir = path.join(dataDir, 'storages');
  fs.mkdirSync(storageRootDir, { recursive: true });
  await protectionPeriodOff(apiRoot);

  if (profile === 'boot-stress') {
    const { bootStress } = await import('./lib/boot-stress.mjs');
    const loads = Number(value('loads', '1000'));
    const closeAfter = value('close-after', 'rand');
    if (!Number.isInteger(loads) || loads < 1) throw new Error(`--loads ${value('loads')}: a whole number of loads`);
    if (closeAfter !== 'rand' && !/^\d+$/.test(closeAfter)) throw new Error(`--close-after ${closeAfter}: milliseconds or rand`);
    log(`boot stress: ${loads} loads, closing each context ${closeAfter === 'rand' ? '0.1-1.1 s' : `${closeAfter} ms`} after its form`);
    return bootStress({ baseURL, loads, closeAfter, outDir: path.join(E2E_DIR, '.artifacts', 'boot-stress'), log });
  }

  if (profile === 'cypress') {
    const storageName = await seedCypressStorage(apiRoot, dataDir);
    log('running the Cypress suite');
    return cypress({
      // ⚠ CYPRESS_BASE_URL, not a --config flag: cypress.config.ts reads this
      // and it is also the ONLY way a human points the suite somewhere else.
      // Keeping one knob means the hermetic run and the opt-in live run differ
      // by a value, not by a code path.
      CYPRESS_BASE_URL: baseURL,
      CYPRESS_ADMIN_EMAIL: ADMIN_EMAIL,
      CYPRESS_ADMIN_PASSWORD: ADMIN_PASSWORD,
      CYPRESS_SEEDED_STORAGE: storageName,
    });
  }

  const env = {
    E2E_BASE_URL: baseURL,
    E2E_ADMIN_EMAIL: ADMIN_EMAIL,
    E2E_ADMIN_PASSWORD: ADMIN_PASSWORD,
    // Every storage a spec seeds is rooted under the throwaway data dir, so a
    // run cannot inherit the previous run's files. Specs write POSIX-looking
    // mounts (`/tmp/filex-e2e-files`) and several of them are FIXED names, so
    // without this they resolved to the same directory on every run: a delete
    // would hit a trash sidecar left behind an hour earlier and fail. 211 such
    // directories had piled up in the OS temp dir before this landed.
    E2E_STORAGE_ROOT: storageRootDir,
    // The binary under test, for specs that run its CLI side against what the
    // server stored (172-e2e-names: `filex decrypt` on a folder the browser
    // encrypted).
    E2E_FILEX_BIN: binary,
    // Where a spec publishes a repository for a GitHub install (fake-github.mjs).
    E2E_FAKE_GITHUB_DIR: fakeGitHubDir,
  };
  if (flag('s3')) {
    const s3 = await startS3(apiRoot);
    env.E2E_S3_STORAGE = s3.storageName;
    env.E2E_S3_STORAGE_B = s3.secondStorageName;
  }

  if (BASE_PATH) env.E2E_BASE_PATH = BASE_PATH;

  const specs = localSpecs(E2E_DIR).map((f) => `tests/${f}`);
  if (SHARD) {
    log(
      `${shardLabel(SHARD)}: Playwright runs part ${SHARD.current} of ${SHARD.total} of ${specs.length} spec files ` +
        `(output e2e/test-results/${shardLabel(SHARD)}, server log e2e/.artifacts/${shardLabel(SHARD)})`,
    );
  } else {
    log(`running ${specs.length} spec files`);
  }
  const code = playwright(specs, env);
  return proxy ? await subpathVerdict(proxy, code) : code;
}

let code = 1;
try {
  code = await main();
} catch (err) {
  console.error(`[e2e] ${err.message}`);
  code = 1;
} finally {
  await cleanup('exit');
}
process.exit(code);
