// What a chain run does: the jobs of a profile, with the memory each one is
// budgeted for and the time it is expected to take.
//
// The Go and -race jobs are the shards of scripts/test-shards.json (task
// #171), the one list the chain, GitHub and CircleCI all take their Go parts
// from: `node scripts/test-shards.mjs go --profile go|race --format chain`
// prints them in the line format below. The browser round is
// scripts/chain/lists/e2e.txt. CHAIN_GO_LIST, CHAIN_RACE_LIST and
// CHAIN_E2E_LIST replace either one (a file, or cmd:<command>).
//
// Pure apart from reading the lists: scripts/chain/run.mjs runs the plan,
// web/tests/deploy/chainSchedule.test.ts holds its shape.

import { spawnSync } from 'node:child_process';
import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { DS_EXTRAS, EXTRAS, NIGHTLY_EXTRAS, extrasWords, movedWords, nightlyExtras } from './nightly-lib.mjs';

export const CHAIN_DIR = path.dirname(fileURLToPath(import.meta.url));

export const PROFILES = ['full', 'targeted', 'nightly'];

// The extras a run can add to the full chain (shots), and the ones the
// nightly profile adds (none since #367), are defined in nightly-lib.mjs, where the
// nightly that started that profile until #361 kept its decisions.
export { DS_EXTRAS, EXTRAS, NIGHTLY_EXTRAS, nightlyExtras };

/** Where the Go and -race jobs come from unless CHAIN_GO_LIST / CHAIN_RACE_LIST say otherwise. */
export const SHARD_LISTS = {
  go: 'cmd:node scripts/test-shards.mjs go --profile go --format chain',
  race: 'cmd:node scripts/test-shards.mjs go --profile race --format chain',
};

/**
 * GiB each job is budgeted for: the most its container held on the build
 * host (cAdvisor working set, anonymous memory plus the page cache it keeps
 * active), rounded up. run.mjs also refuses to start a job while the host's
 * MemAvailable is short (CHAIN_MEM_RESERVE_GB), and records what each job
 * really held (result.json `load`): re-read these from there.
 *
 * ⚠ Task #194: until 0.53 the web job was budgeted at 1 GiB from the 0.51
 * rounds' 0.68 (2.04). The 0.53 runs measured 2.0-3.03 - vitest's 19 forks
 * on a 20-core host, and the type-checks after them came to 2.91 - so the web
 * job, Cypress, the shard check and the first Go job started together beside
 * the databases, and the host stalled for a minute at the start of three of
 * five runs (PSI memory "full" 0.55-0.73) while the budget said 8 of 8 GiB.
 *
 * measured (result.json `load.mem_gb`, the job's cgroup sampled every 5 s:
 * the nights of 2026-10-10, -12 and -13, 0.56; min-max of the per-run peaks):
 *   build 4.75-4.84 · web 2.94-3.05 · docs 1.12-1.39 · shards-check
 *   0.98-1.07 · e2etsc 0.03-0.41 · go 0.28-0.91, go-handlers-1-2 0.43-1.04
 *   (two handlers units a job until #401, three since: below),
 *   go-io-rest 0.96-1.22 · race-build 0.25-1.11 · race-db-io 1.55-1.67,
 *   race-rest 1.05-1.35, race-auth 0.64-0.74 · race shard 0.14-0.95 ·
 *   Cypress 1.40-1.70 · Playwright chromium 6.62-6.85 (7.15 on its own,
 *   2026-10-15; 4.15 recording nothing, below), firefox 5.52-5.64, webkit
 *   4.98-5.31, nopub 1.66-1.74, nods 1.53-1.60, s3 0.46-0.71 ·
 *   shots 2.28-2.52 (ds-go, 0.87-1.01, left the chain in #367)
 * and before them (0.53, cAdvisor): Document Server 0.63-0.72, MySQL
 * 0.68-0.77 + PostgreSQL 0.14 + Redis and Samba 0.04.
 *
 * ⚠⚠ Task #194, third part (2026-10-15): until 0.57 a Playwright line was
 * budgeted at 4.25 from the 0.53 runs, and the Chromium line held 6.62-6.85
 * every night of 0.56. What it holds besides the browser: its /tmp, a tmpfs
 * since 0.55 (the server's data and the specs' storages are memory: 173's
 * 1 GiB file holds 1.5 GiB of it for a minute), and the one Playwright worker
 * that runs every spec of a line. A Chromium line measured on its own on
 * 2026-10-15 grew to its end: the worker 1.5 GiB resident seven minutes in,
 * 3.4 fifteen minutes later, the line 7.15 GiB in its last minute with 0.6 in
 * the tmpfs. The same line recording nothing: the worker 1.2 GiB at its end,
 * the line 4.15 GiB (memory.peak 4.36), 23.5 minutes instead of 27.9 - the
 * worker kept what recording every test (trace and video) left it. The chain
 * records a test only when it fails, on its second attempt
 * (CHAIN_E2E_RECORD=retry, e2e/helpers/record.ts), and Chromium is budgeted
 * for that; Firefox, WebKit and the narrowed lines keep what they held
 * recording until a night measures them without.
 *
 * The nights stayed calm only because CHAIN_MEM_GB (8) was itself 2 GiB short
 * of what the host gave: the budget said 8 of 8 while the jobs held more. The
 * weights say what the jobs hold again; the budget is what the host gives
 * (CHAIN_MEM_GB 10, and less when MemAvailable is less); and the browser
 * round holds only what its heaviest line STILL TO RUN needs (trackShare), so
 * the pool gets an engine's share back once no line after it needs as much.
 */
export const WEIGHTS = {
  build: 5,
  web: 3.25,
  docs: 1.5,
  e2etsc: 0.5,
  'shards-check': 1.25,
  go: 1,
  migrate: 0.25,
  'race-build': 1.25,
  race: 1.5,
  'race-shard': 1,
  cypress: 1.75,
  // A Playwright line the plan does not name (a targeted run's line, a part
  // of a split one): the heaviest engine line measured (Firefox).
  e2e: 5.75,
  ds: 0.75,
  db: 1,
  shots: 2.75,
  // The desktop app on the real Electron (job/desktop.sh, #483): 0.8 GiB held,
  // 1.45 at its peak (targeted-20261219-191355Z: the desktop build, a filex
  // serve, the app and its CLI, the kept folders on the job's tmpfs /tmp),
  // budgeted with room for a slower run's bigger /tmp.
  desktop: 2.5,
};

/**
 * Jobs whose own measurement is not their kind's, by job name (a shard of
 * scripts/test-shards.json, a line of scripts/chain/lists/e2e.txt):
 * web/tests/deploy/chainSchedule.test.ts holds that each still names a job of
 * the full plan, so a renamed shard or line cannot silently lose its weight.
 */
export const JOB_WEIGHTS = {
  // internal/io and the rest of the packages: 0.96-1.22 GiB against 0.28-0.91 for most Go shards.
  'go-io-rest': 1.25,
  // The handlers' plain test binary: 0.43-1.04 for two units a job. A job runs
  // its units one after another in one process, and has held three since #401
  // and four since #601 (twelve units): each of the three jobs holds up to the
  // heaviest pair's budget until a night measures it.
  'go-handlers-1-4': 1.25,
  'go-handlers-5-8': 1.25,
  'go-handlers-9-12': 1.25,
  // ops, dav, s3api and the database packages under -race: 1.55-1.67, with
  // internal/sync among them until #401 moved it to the rest.
  'race-db-io': 1.75,
  // The rest under -race: 1.05-1.35 without internal/sync. #401 moved sync in
  // from race-db-io (it sorted last there and held the job past the budget),
  // so the rest holds race-db-io's budget until a night measures it.
  'race-rest': 1.75,
  // The engines: the suite's worker, the browser and the line's tmpfs together.
  // Chromium recording only a failed test's second attempt (4.15 measured).
  'e2e-chromium': 4.5,
  'e2e-firefox': 5.75,
  'e2e-webkit': 5.5,
  'e2e-nopub': 1.75,
  'e2e-nods': 1.75,
  'e2e-s3': 0.75,
};

/** A job's weight: its own (JOB_WEIGHTS), else its kind's. */
export function weightOf(name, kind) {
  return JOB_WEIGHTS[name] ?? WEIGHTS[kind];
}

/**
 * The jobs that write to the run's disk heavily (`io: 'heavy'`): the
 * scheduler runs at most CHAIN_IO_HEAVY_MAX of them at once, the browser
 * round's line included (schedule.mjs pickJobs, ioWaits).
 *
 * ⚠ Task #194: with the memory budget right, the build host still stalled on
 * its disk - a DRAM-less NVMe, 91% full, that stops for seconds while two
 * writers fsync. Every stall of the two full runs of 2026-10-09
 * (full-20261009-091337Z, -120857Z: writes of 1.0-4.7 s, the host stalled 90
 * and 65 s) and of the night before had the same company: a Playwright line
 * beside race-db-io and race-rest (14 PRESSURE minutes with Chromium), or
 * go-io-rest beside Chromium (3.4 s), or two of those three together (1.1 and
 * 1.3 s). The tests that wait a fixed time went red in those minutes
 * (168, 172, 213).
 *
 * measured (result.json `load.written_gb`, GiB per job, the two full runs of
 * 2026-10-09 and the night of 2026-10-08):
 *   e2e-firefox 11.4-11.8 · e2e-chromium 3.4-4.5 · e2e-webkit 2.7-3.1 ·
 *   race-rest 1.3-2.1 · go-io-rest 1.0-1.7 · race-db-io 0.6-1.4 · shots 1.3
 *   - and every other job 0.8 at most (build 0.2-0.8, e2e-nopub 0.35,
 *   go-handlers-1-2 0.07-0.3, go-db 0.08-0.24, the -race shards 0).
 *
 * A Playwright line that runs the suite, or a part of it, is heavy; one that
 * a --grep narrows to a few specs is not (e2e-nods 0.15, e2e-s3 0.01).
 *
 * race-auth (task #174 cut it from race-rest and race-db-io: the auth
 * packages, and the SFTP, FTP and NFS servers with protocolauth) is light
 * until a night measures it: the auth packages' tests hold their state in
 * memory (6 t.TempDir() in the tests of 10 packages), the three servers
 * write little (11), and the packages whose tests write the most stay in the
 * heavy jobs (ops, dav and s3api in race-db-io, thumb, server and - since
 * #401 - sync in race-rest: 92 between them). Marked heavy, it would run after race-db-io and
 * before race-rest instead of beside them: 8 minutes more on a full run, 16
 * on 0.51's slower minutes (web/tests/deploy/chainSchedule.test.ts's replay).
 * Its first night's `load.written_gb` decides: past ~1 GiB it goes here.
 */
export const IO_HEAVY_JOBS = ['go-io-rest', 'race-db-io', 'race-rest'];
export const IO_HEAVY_KINDS = ['shots'];
const PLAYWRIGHT_KINDS = ['local', 'nopub', 's3'];

/** 'heavy' when a job writes to the disk as the jobs above do, else 'light'. */
export function ioOf(job) {
  if (IO_HEAVY_JOBS.includes(job.name) || IO_HEAVY_KINDS.includes(job.kind)) return 'heavy';
  const grep = (job.args ?? []).some((a) => a === '--grep' || a.startsWith('--grep='));
  return PLAYWRIGHT_KINDS.includes(job.kind) && !grep ? 'heavy' : 'light';
}

/**
 * Minutes a job is expected to take, for `run.mjs --plan` and the scheduling
 * test, where scripts/test-shards.json has nothing to say: measured on the
 * build host (chain.log of 0.51 and 0.52). The Go and -race shards' minutes
 * come from that file's weights (shardMinutes below), and a Playwright line
 * cut with --shard i/N takes 1/N of its engine's.
 */
export const EXPECTED_MINUTES = {
  build: 3.5,
  // 2.4-4.7 in the 0.53 runs and the first night: vitest, then four type-checks.
  web: 4,
  docs: 0.5,
  e2etsc: 3,
  'shards-check': 3,
  go: 13.5,
  migrate: 1,
  'race-build': 3,
  race: 32,
  'race-shard': 30,
  cypress: 5,
  local: 25,
  nopub: 3,
  s3: 1,
  'e2e-chromium': 24,
  'e2e-firefox': 34,
  'e2e-webkit': 31,
  'e2e-nods': 3,
  // The extra: shots as `pnpm shots` took on the host (8.6-9.9 min,
  // 0.50-0.52).
  shots: 10,
  // keep-e2e twice (both unkeep answers, a server each) after the desktop
  // app's build: 2 min on the build host (targeted-20261219-191355Z).
  desktop: 3,
};

/**
 * How scripts/test-shards.json's weights (seconds under -race, summed over a
 * unit's packages) become a job's minutes:
 *   - a unit cut by test file runs as one process: its seconds are its time;
 *   - a package unit runs `go test -p` packages at once (race.sh: 3,
 *     CHAIN_GO_P: 6), so its wall time is about its sum over that many
 *     (0.52: 90 minutes of packages took 32 under -p 3);
 *   - plain `go test` is about RACE_SLOWDOWN times faster than -race
 *     (0.52: handlers 785 s plain against ~150 min under -race, wasmplugin
 *     424 s against ~70 min), and every Go job first compiles for about
 *     GO_COMPILE_MIN minutes;
 *   - the weights are seconds on GitHub's runner (scripts/test-times.json,
 *     task #174), and this host takes HOST_SPEED of them for a unit cut by
 *     test file, HOST_SPEED_PACKAGES for a package unit (GitHub measures its
 *     packages four at a time on four cores, this host three at a time on
 *     twenty): the nights of 2026-10-08 and -09 ran the cut -race shards in
 *     0.76-0.81 of the times' sum (0.63-0.97 a shard), and race-db-io and
 *     race-rest in 0.55-0.79 of their sum over RACE_P. ⚠ Both are a ratio to
 *     GitHub's runner, so they move with test-times.json: measured again
 *     (#601), the same test files took GitHub 1.107 times what they took in
 *     #401's runs and the same packages 1.139 times, on a runner that had
 *     become slower. This host had not, so 0.8 became 0.72 and 0.67 became
 *     0.59. Set them again with every re-measurement.
 */
export const SHARD_TIMING = { RACE_P: 3, GO_P: 6, RACE_SLOWDOWN: 10, GO_COMPILE_MIN: 2, HOST_SPEED: 0.72, HOST_SPEED_PACKAGES: 0.59 };

/** Expected minutes per Go and -race job name (go-<shard>, race-<shard>), from scripts/test-shards.json in `src`. */
export function shardMinutes(src) {
  let cfg;
  try {
    cfg = JSON.parse(fs.readFileSync(path.join(src, 'scripts', 'test-shards.json'), 'utf8'));
  } catch {
    return {};
  }
  const secs = new Map();
  const cut = new Set();
  for (const units of Object.values(cfg.units ?? {})) {
    for (const u of units) {
      secs.set(u.name, u.weight_s ?? 0);
      cut.add(u.name);
    }
  }
  for (const u of cfg.packages ?? []) secs.set(u.name, u.weight_s ?? 0);
  const { RACE_P, GO_P, RACE_SLOWDOWN, GO_COMPILE_MIN, HOST_SPEED, HOST_SPEED_PACKAGES } = SHARD_TIMING;
  const round = (m) => Math.round(m * 10) / 10;
  const out = {};
  for (const [profile, shards] of Object.entries(cfg.profiles ?? {})) {
    for (const s of shards) {
      const byFile = s.units.every((u) => cut.has(u));
      const total = (s.units.reduce((n, u) => n + (secs.get(u) ?? 0), 0) / 60) * (byFile ? HOST_SPEED : HOST_SPEED_PACKAGES);
      if (profile === 'race') out[`race-${s.name}`] = round(byFile ? total : total / RACE_P);
      if (profile === 'go') out[`go-${s.name}`] = round(GO_COMPILE_MIN + (byFile ? total : total / GO_P) / RACE_SLOWDOWN);
    }
  }
  return out;
}

/** A job's expected minutes: what the plan gave it, or the table by name and kind. */
export function expectedMinutes(job, table = EXPECTED_MINUTES) {
  if (Number.isFinite(job.expect)) return job.expect;
  return table[job.name] ?? table[job.weightKind ?? job.kind] ?? table[job.kind] ?? 10;
}

const NAME = /^[a-z0-9][a-z0-9-]*$/;
const KINDS = ['cypress', 'local', 'nopub', 's3'];

function lines(text) {
  return text
    .split('\n')
    .map((l) => l.replace(/\r$/, ''))
    .filter((l) => l.trim() && !l.trimStart().startsWith('#'))
    .map((l) => l.trim().split(/\s+/));
}

/**
 * A Go or -race list: `name run-regex package...` (scripts/test-shards.mjs
 * --format chain prints it).
 *
 * ⚠ A list cut on its way here reads as a shorter list, and the jobs it lost
 * never run with every job green. So the shards' own list has to close with
 * `# end: N jobs`, N has to be the jobs above it, and a `^(...)$` regex has to
 * be whole. A list from elsewhere may leave the closing line out.
 */
export function parseTestList(text, source = 'list') {
  const out = [];
  const ends = [...text.matchAll(/^# end: (\d+) jobs\r?$/gm)];
  for (const [name, run, ...rest] of lines(text)) {
    if (!NAME.test(name)) throw new Error(`${source}: "${name}" is not a job name ([a-z0-9-])`);
    if (!run || rest.length === 0) throw new Error(`${source}: ${name} needs a run-regex (or -) and at least one package`);
    const pkgs = rest.filter((p) => !p.startsWith('!'));
    const exclude = rest.filter((p) => p.startsWith('!')).map((p) => p.slice(1));
    if (pkgs.length === 0) throw new Error(`${source}: ${name} names no package to test`);
    const regex = run === '-' ? '' : run;
    if (regex.startsWith('^(') && !regex.endsWith(')$')) throw new Error(`${source}: ${name}: its run-regex is cut short (no ")$" at its end)`);
    if (regex && (pkgs.length !== 1 || pkgs[0].includes('...') || exclude.length)) {
      throw new Error(`${source}: ${name} has a run-regex, so it names exactly one package (not ${rest.join(' ')})`);
    }
    out.push({ name, run: regex, pkgs, exclude });
  }
  if (ends.length === 0 && /^cmd:.*test-shards\.mjs/.test(source)) {
    throw new Error(`${source}: the list is cut short: ${out.length} jobs and no "# end: N jobs" line`);
  }
  if (ends.length && Number(ends[0][1]) !== out.length) {
    throw new Error(`${source}: the list is cut short: it says ${ends[0][1]} jobs and has ${out.length}`);
  }
  assertUnique(out, source);
  return out;
}

/**
 * The `--shard i/N` of a browser line's arguments (`--shard i/N` or
 * `--shard=i/N`), or null. e2e/run.mjs refuses a malformed one; so does the
 * list, before a run is spent on it.
 */
export function shardOf(args, source = 'list') {
  const found = [];
  args.forEach((a, i) => {
    if (a === '--shard') found.push(args[i + 1] ?? '');
    else if (a.startsWith('--shard=')) found.push(a.slice(8));
  });
  if (found.length === 0) return null;
  const m = found.length === 1 ? /^(\d+)\/(\d+)$/.exec(found[0]) : null;
  const current = m ? Number(m[1]) : 0;
  const total = m ? Number(m[2]) : 0;
  if (!m || total < 1 || current < 1 || current > total) throw new Error(`${source}: --shard ${found.join(' ')}: one i/N, 1 <= i <= N`);
  return { current, total };
}

/**
 * A browser line's arguments as its job's ARGS (run.mjs passes it with
 * `-e`): one argument a line, which job/e2e.sh reads back with mapfile, so an
 * argument with spaces - a `--grep` pattern such as CHAIN_E2E_GREP="01-smoke
 * 02-" or a test title - reaches Playwright as the one argument it was.
 *
 * ⚠ Task #244: the arguments went joined with spaces and e2e.sh split them
 * into words (`read -a`). Playwright took the pattern's first word for
 * --grep and every other word for a file filter: on 2026-10-10 a targeted
 * run asked for one spec by its title ran none of it and the halves of
 * serial describes in seven others, which went red only for being cut, and
 * another started on most of the suite, on three engines, holding the lock.
 *
 * An argument with a line break (or a NUL) cannot travel so and is refused:
 * buildPlan calls this for every line of the round, before anything starts.
 */
export function argsEnv(args, source = 'list') {
  const bad = args.find((a) => /[\n\0]/.test(a));
  if (bad !== undefined) throw new Error(`${source}: the argument ${JSON.stringify(bad)} holds a line break; ARGS carries one argument a line`);
  return args.join('\n');
}

/**
 * A browser line's arguments as a person reads them (run.mjs --plan): one
 * that is not a plain word in single quotes, as a shell would take it, so a
 * pattern's spaces are seen to stay in it. (e2e.sh's `args=` line quotes
 * every argument, bash's ${EXTRA[*]@Q}.)
 */
export function argsShown(args) {
  return args.map((a) => (/^[\w.,:/=@%+-]+$/.test(a) ? a : `'${a.replace(/'/g, "'\\''")}'`)).join(' ');
}

/** The browser list: `name kind engines ds args...`. */
export function parseE2eList(text, source = 'list') {
  const out = [];
  for (const [name, kind, engines, ds, ...args] of lines(text)) {
    if (!NAME.test(name)) throw new Error(`${source}: "${name}" is not a job name ([a-z0-9-])`);
    if (!KINDS.includes(kind)) throw new Error(`${source}: ${name}: kind "${kind}" is none of ${KINDS.join(', ')}`);
    if (!engines) throw new Error(`${source}: ${name} names no engines (- for Cypress)`);
    if (ds !== '0' && ds !== '1') throw new Error(`${source}: ${name}: ds is 0 or 1, not "${ds}"`);
    if (kind !== 'cypress' && engines === '-') throw new Error(`${source}: ${name}: a Playwright line names its engines`);
    const shard = shardOf(args, `${source}: ${name}`);
    if (shard && kind === 'cypress') throw new Error(`${source}: ${name}: --shard cuts the Playwright suite, not Cypress`);
    out.push({ name, kind, engines: engines === '-' ? [] : engines.split(','), ds: ds === '1', args, shard });
  }
  assertUnique(out, source);
  return out;
}

function assertUnique(rows, source) {
  const seen = new Set();
  for (const r of rows) {
    if (seen.has(r.name)) throw new Error(`${source}: ${r.name} is listed twice`);
    seen.add(r.name);
  }
}

/**
 * A list's text: `spec` is a file path, or `cmd:<command>` whose standard
 * output is the list, run in `cwd` (the tree under test) by bash, or by the
 * Windows shell where `run.mjs --plan` is asked on Windows.
 */
export function readList(spec, { cwd }) {
  if (spec.startsWith('cmd:')) {
    const cmd = spec.slice(4);
    const r = spawnSync(cmd, {
      cwd,
      shell: process.platform === 'win32' ? true : 'bash',
      encoding: 'utf8',
      maxBuffer: 64 * 1024 * 1024,
      windowsHide: true,
    });
    if (r.status !== 0) throw new Error(`list command failed (${r.status}): ${cmd}\n${r.stderr}`);
    return r.stdout;
  }
  return fs.readFileSync(path.isAbsolute(spec) ? spec : path.resolve(cwd, spec), 'utf8');
}

/** The lists a profile reads: the environment's, else the shards of scripts/test-shards.json and lists/e2e.txt. */
export function loadLists(env, { cwd }) {
  const go = env.CHAIN_GO_LIST || SHARD_LISTS.go;
  const race = env.CHAIN_RACE_LIST || SHARD_LISTS.race;
  const e2e = env.CHAIN_E2E_LIST || path.join(CHAIN_DIR, 'lists', 'e2e.txt');
  return {
    go: parseTestList(readList(go, { cwd }), go),
    race: parseTestList(readList(race, { cwd }), race),
    e2e: parseE2eList(readList(e2e, { cwd }), e2e),
  };
}

const slug = (pkg) => pkg.replace(/^\.\//, '').replace(/[^a-z0-9]+/gi, '-').replace(/^-|-$/g, '').toLowerCase() || 'root';

/** A short name per package: its last path element, or the whole path where two would share one. */
function shortNames(pkgs) {
  const last = (p) => slug(p.split('/').filter(Boolean).at(-1) || p);
  const count = new Map();
  for (const p of pkgs) count.set(last(p), (count.get(last(p)) ?? 0) + 1);
  return new Map(pkgs.map((p) => [p, count.get(last(p)) > 1 ? slug(p) : last(p)]));
}

/** Minutes for a browser line: its own, else its engine's (a single-engine Playwright line), cut by --shard. */
function trackMinutes(t, table) {
  const engine = t.engines.length === 1 && t.kind === 'local' && t.ds ? table[`e2e-${t.engines[0]}`] : undefined;
  const whole = table[`e2e-${t.name}`] ?? engine ?? table[t.kind] ?? 10;
  return t.shard && table[`e2e-${t.name}`] === undefined ? Math.round((whole / t.shard.total) * 10) / 10 : whole;
}

/**
 * Whether a run plans the build's three fast gates (web, docs, e2etsc).
 * Every profile does, unless a targeted run says CHAIN_TARGETED_GATES=0: a
 * release's pictures (CHAIN_EXTRAS=shots) on a commit those gates already
 * passed on (the merge queue, the release's gate on GitHub) need the build
 * alone. On the build host that is the difference between a run that fits a
 * window beside other work and one that does not: without the gates the
 * build runs by itself, then the shots job and its Document Server, and
 * nothing of the browser round runs beside a 3.25 GiB web job (0.63.0's
 * pictures, 2026-12-02). Anything but unset, 1 or 0 is refused.
 */
export function fastGates(profile, env = {}) {
  const v = String(env.CHAIN_TARGETED_GATES ?? '').trim();
  if (!['', '0', '1'].includes(v)) throw new Error(`CHAIN_TARGETED_GATES=${v}: 1 (the default) or 0`);
  if (v === '0' && profile !== 'targeted') throw new Error(`CHAIN_TARGETED_GATES=0 is for a targeted run, not ${profile}`);
  return v !== '0';
}

/**
 * Whether a run plans the `desktop` job: the desktop app on the real Electron
 * (job/desktop.sh, desktop/scripts/keep-e2e.mjs, #483 - the owner,
 * 2026-12-19: no release while the desktop app's tests are red). The full and
 * nightly profiles always do; a targeted run when CHAIN_DESKTOP=1 asks for
 * it (with CHAIN_TARGETED_GATES=0: the build, then this job alone). Anything
 * but unset, 1 or 0 is refused, and 0 is for a targeted run only: a full run
 * without the desktop app is no full run.
 */
export function desktopJob(profile, env = {}) {
  const v = String(env.CHAIN_DESKTOP ?? '').trim();
  if (!['', '0', '1'].includes(v)) throw new Error(`CHAIN_DESKTOP=${v}: 1 or 0`);
  if (v === '0' && profile !== 'targeted') throw new Error(`CHAIN_DESKTOP=0 is for a targeted run, not ${profile}: a ${profile} run always runs the desktop app`);
  return profile === 'targeted' ? v === '1' : true;
}

/**
 * The plan of a profile.
 *
 *   full      the build; the web, docs and e2e-typecheck gates; the shard
 *             list's own check (scripts/test-shards.mjs check); the desktop
 *             app on the real Electron (desktopJob); the Go jobs (with
 *             PostgreSQL, MySQL, Redis, SMB); the migrations up and down on
 *             SQLite, PostgreSQL and MySQL; the -race jobs; and the browser
 *             list.
 *   nightly   what full runs, and the NIGHTLY_EXTRAS CHAIN_NIGHTLY_EXTRAS
 *             asks for in the browser round - one that needs the Document
 *             Server (DS_EXTRAS) right after the last line with it. A
 *             person's run since #361 (task #175 had a timer start it every
 *             night); shots, realenv and s3-live left it in #365 and ds-go in
 *             #367, so it runs what full runs.
 *   targeted  the build and its three fast gates (CHAIN_TARGETED_GATES=0:
 *             the build alone, fastGates), then only what is asked
 *             for: CHAIN_GO_PKGS, CHAIN_RACE_PKGS, CHAIN_MIGRATE=1,
 *             CHAIN_CY_SPECS, CHAIN_E2E_GREP (on CHAIN_E2E_BROWSERS, with
 *             the Document Server unless CHAIN_E2E_DS=0), CHAIN_DESKTOP=1
 *             (the desktop app on the real Electron), and the extras
 *             CHAIN_EXTRAS names (targetedExtras: shots, a release's
 *             pictures).
 *
 * The shots job takes every scene (`pnpm shots --all`); CHAIN_SHOTS_ONLY
 * (comma-separated script names) narrows it to those, with `--only`
 * (shotsOnly).
 *
 * `src` is the tree under test: the Go and -race jobs' expected minutes are
 * read from its scripts/test-shards.json.
 */
export function buildPlan({ profile, lists, env = {}, src = path.resolve(CHAIN_DIR, '..', '..') }) {
  if (!PROFILES.includes(profile)) throw new Error(`profile "${profile}" is none of ${PROFILES.join(', ')}`);
  const table = { ...EXPECTED_MINUTES, ...shardMinutes(src) };
  const pool = [];
  const add = (job) => {
    const j = { needs: ['build'], db: false, env: {}, ...job };
    pool.push({ ...j, expect: expectedMinutes(j, table) });
  };
  add({ name: 'build', kind: 'build', needs: [], prio: 0, weight: WEIGHTS.build });
  if (fastGates(profile, env)) {
    add({ name: 'web', kind: 'web', prio: 10, weight: WEIGHTS.web });
    add({ name: 'docs', kind: 'docs', prio: 11, weight: WEIGHTS.docs });
    add({ name: 'e2etsc', kind: 'e2etsc', prio: 12, weight: WEIGHTS.e2etsc });
  }

  let goList = lists.go;
  let raceList = lists.race;
  let track = lists.e2e;
  let migrate = true;
  let shardsCheck = true;
  if (profile === 'targeted') {
    const words = (v) => (v || '').trim().split(/\s+/).filter(Boolean);
    goList = env.CHAIN_GO_PKGS ? [{ name: 'targeted', run: env.CHAIN_GO_RUN || '', pkgs: words(env.CHAIN_GO_PKGS), exclude: [] }] : [];
    raceList = env.CHAIN_RACE_PKGS ? [{ name: 'targeted', run: '', pkgs: words(env.CHAIN_RACE_PKGS), exclude: [] }] : [];
    migrate = env.CHAIN_MIGRATE === '1';
    shardsCheck = false;
    track = [];
    if (env.CHAIN_CY_SPECS) track.push({ name: 'cypress', kind: 'cypress', engines: [], ds: false, args: ['--spec', env.CHAIN_CY_SPECS], shard: null });
    if (env.CHAIN_E2E_GREP) {
      track.push({
        name: 'targeted',
        kind: 'local',
        engines: words((env.CHAIN_E2E_BROWSERS || 'chromium').replace(/,/g, ' ')),
        ds: env.CHAIN_E2E_DS !== '0',
        args: ['--grep', env.CHAIN_E2E_GREP],
        shard: null,
      });
    }
  }
  if (shardsCheck) add({ name: 'shards-check', kind: 'shards-check', prio: 13, weight: WEIGHTS['shards-check'] });
  if (desktopJob(profile, env)) add({ name: 'desktop', kind: 'desktop', prio: 90, weight: WEIGHTS.desktop });

  goList.forEach((g, i) =>
    add({ name: `go-${g.name}`, kind: 'go', prio: 20 + i, weight: weightOf(`go-${g.name}`, 'go'), db: true, env: testEnv(g) }),
  );
  if (migrate) add({ name: 'migrate', kind: 'migrate', prio: 35, weight: WEIGHTS.migrate, db: true });

  // A shard with a -run regex names one package; that package's -race test
  // binary is built once, by a job of its own, and every shard of it runs it.
  const built = new Map();
  const short = shortNames([...new Set(raceList.filter((r) => r.run).map((r) => r.pkgs[0]))]);
  raceList.forEach((r, i) => {
    if (r.run) {
      const pkg = r.pkgs[0];
      const bin = `${slug(pkg)}.race.test`;
      if (!built.has(pkg)) {
        const name = `race-build-${short.get(pkg)}`;
        built.set(pkg, name);
        add({ name, kind: 'race-build', prio: 40 + built.size, weight: WEIGHTS['race-build'], env: { PKG: pkg, BIN: bin } });
      }
      add({
        name: `race-${r.name}`,
        kind: 'race',
        weightKind: 'race-shard',
        prio: 50 + i,
        weight: weightOf(`race-${r.name}`, 'race-shard'),
        needs: ['build', built.get(pkg)],
        env: { ...testEnv(r), BIN: bin },
      });
    } else {
      // A package shard that writes heavily waits for the browser round's
      // heavy lines anyway; one that does not (race-auth, #174) queues with
      // the cut shards, so it does not take the place beside Chromium that
      // the -race builds and the first cut shards would have.
      const name = `race-${r.name}`;
      const prio = ioOf({ name, kind: 'race' }) === 'heavy' ? 40 : 50 + i;
      add({ name, kind: 'race', prio, weight: weightOf(name, 'race'), env: testEnv(r) });
    }
  });

  const round = splitRound(track, e2eParts(profile, env)).map((t) => ({
    ...t,
    name: `e2e-${t.name}`,
    needs: ['build'],
    weight: weightOf(`e2e-${t.name}`, t.kind === 'cypress' ? 'cypress' : 'e2e'),
    expect: trackMinutes(t, table),
  }));
  // Refused here rather than when the round reaches the line (argsEnv).
  for (const t of round) argsEnv(t.args, t.name);
  const extra = (name) => {
    const only = name === 'shots' ? shotsOnly(env) : '';
    const j = {
      name,
      kind: name,
      engines: [],
      ds: DS_EXTRAS.includes(name),
      args: [],
      shard: null,
      needs: ['build'],
      weight: WEIGHTS[name],
      // job/shots.sh: `--only` these scripts instead of `--all`.
      env: only ? { SHOTS_ONLY: only } : {},
    };
    return { ...j, expect: expectedMinutes(j, table) };
  };
  if (profile === 'targeted') for (const name of targetedExtras(env)) round.push(extra(name));
  if (profile === 'nightly') {
    const extras = nightlyExtras(env);
    // The Document Server is stopped once no later line needs it
    // (run.mjs runTrack): an extra that needs it goes where it is still up,
    // right after the last browser line with it, so it is not kept running
    // through the lines without it (ds-go did, until #367; none is left).
    const withDs = extras.filter((name) => DS_EXTRAS.includes(name));
    round.splice(round.map((t) => t.ds).lastIndexOf(true) + 1, 0, ...withDs.map(extra));
    for (const name of extras) if (!DS_EXTRAS.includes(name)) round.push(extra(name));
  }
  // `index` is the line's place in the round: run.mjs gives each line the port
  // CHAIN_E2E_PORT + index. `io`: how the job writes to the disk (ioOf).
  return {
    profile,
    pool: pool.map((j) => ({ ...j, io: ioOf(j) })),
    track: round.map((t, index) => ({ ...t, index, io: ioOf(t) })),
  };
}

/**
 * CHAIN_E2E_PARTS: how many parts each whole-suite Playwright line is cut in
 * (1, the default: none). The lines of one run go one at a time, so parts
 * help where several runs share the list (scripts/chain/round.mjs, its arms),
 * and there a red part costs its own minutes again, not its engine's.
 */
export function e2eParts(profile, env = {}) {
  const v = String(env.CHAIN_E2E_PARTS ?? '').trim();
  if (!v || v === '1') return 1;
  if (!/^\d+$/.test(v) || Number(v) < 1 || Number(v) > 32) throw new Error(`CHAIN_E2E_PARTS=${v}: a whole number from 1 to 32`);
  return profile === 'targeted' ? 1 : Number(v);
}

/** The browser list with every whole-suite Playwright line cut in `parts` (`<name>-<i>`, `--shard i/parts`). */
export function splitRound(track, parts) {
  if (parts <= 1) return track;
  return track.flatMap((t) => {
    if (t.shard || ioOf(t) !== 'heavy' || !PLAYWRIGHT_KINDS.includes(t.kind)) return [t];
    return Array.from({ length: parts }, (_, i) => ({
      ...t,
      name: `${t.name}-${i + 1}`,
      args: [...t.args, '--shard', `${i + 1}/${parts}`],
      shard: { current: i + 1, total: parts },
    }));
  });
}

/**
 * The plan cut down to the jobs `names` lists and the ones they need
 * (run.mjs --jobs). A browser line keeps its `index`, and so its port. A name
 * the plan does not have is refused: a job asked for and not run must not
 * read as a green run.
 */
export function pickPlan(plan, names) {
  const all = new Map([...plan.pool, ...plan.track].map((j) => [j.name, j]));
  const unknown = names.filter((n) => !all.has(n));
  if (unknown.length || names.length === 0) throw new Error(`--jobs: ${unknown.length ? `not in the ${plan.profile} plan: ${unknown.join(', ')}` : 'names no job'}`);
  const keep = new Set();
  const add = (n) => {
    if (keep.has(n)) return;
    keep.add(n);
    for (const need of all.get(n).needs) add(need);
  };
  names.forEach(add);
  const pool = plan.pool.filter((j) => keep.has(j.name));
  const track = plan.track.filter((j) => keep.has(j.name));
  return { ...plan, pool, track, partial: keep.size < all.size };
}

/**
 * The plan as scripts/chain/round.mjs reads it, in the plan's order. `def` is
 * a digest of what the job runs (its kind, tests, engines and arguments): a
 * shard that got a new test file is another step under the same name, and its
 * earlier green does not speak for it.
 */
export function planJson(plan) {
  const row = (j, lane) => ({
    name: j.name,
    kind: j.kind,
    lane,
    needs: j.needs,
    weight: j.weight,
    expect: expectedMinutes(j),
    def: crypto
      .createHash('sha256')
      .update(JSON.stringify([j.kind, j.env ?? {}, j.engines ?? [], Boolean(j.ds), j.args ?? []]))
      .digest('hex')
      .slice(0, 12),
  });
  return { schema: 1, profile: plan.profile, steps: [...plan.pool.map((j) => row(j, 'pool')), ...plan.track.map((j) => row(j, 'track'))] };
}

/**
 * The extras a targeted run adds: CHAIN_EXTRAS (comma-separated, the names
 * of EXTRAS), none by default. `CHAIN_EXTRAS=shots` is a release's
 * pictures; s3-live, the live S3 tests, left the chain in #365 (s3-live.yml
 * runs them against an S3 gateway of its own) and ds-go, the Document
 * Server's Go test, in #367 (ci.yml's playwright-ds runs it), and their names
 * are refused with where they run now (MOVED_EXTRAS).
 */
export function targetedExtras(env = {}) {
  const v = String(env.CHAIN_EXTRAS ?? '').trim();
  if (!v || v === 'none') return [];
  const asked = v.split(/[\s,]+/).filter(Boolean);
  for (const a of asked) {
    if (!EXTRAS.includes(a)) throw new Error(`CHAIN_EXTRAS: "${a}" is ${extrasWords(EXTRAS, 'a targeted run')}${movedWords(a)}`);
  }
  return EXTRAS.filter((x) => asked.includes(x));
}

/**
 * The shot scripts CHAIN_SHOTS_ONLY narrows the shots job to (comma-separated
 * names, without .mjs), as one `--only` value, or '' for every scene. A
 * release whose language packs are behind takes the rest this way, and the
 * published language pack picture stands (docs/CONTRIBUTING.md → Release
 * process, step 2). scripts/shots.mjs refuses a name that is no shot script.
 */
export function shotsOnly(env = {}) {
  const v = String(env.CHAIN_SHOTS_ONLY ?? '').trim();
  if (!v) return '';
  const names = v.split(/[\s,]+/).filter(Boolean).map((n) => n.replace(/\.mjs$/, ''));
  for (const n of names) {
    if (!NAME.test(n)) throw new Error(`CHAIN_SHOTS_ONLY: "${n}" is not a shot script name ([a-z0-9-])`);
  }
  return names.join(',');
}

function testEnv(row) {
  return { RUN: row.run, PKGS: row.pkgs.join(' '), EXCLUDE: row.exclude.join(' ') };
}

/** GiB the browser round holds while it runs: its heaviest job, plus the Document Server if any job needs it. */
export function trackWeight(track) {
  if (track.length === 0) return 0;
  return Math.max(...track.map((t) => t.weight)) + (track.some((t) => t.ds) ? WEIGHTS.ds : 0);
}

/**
 * GiB the browser round holds while its line `at` (an index into the round)
 * runs: the heaviest line from there on, plus the Document Server while a line
 * still to run needs it (run.mjs stops it once none does).
 *
 * ⚠ Task #194: the share of the heaviest line STILL TO RUN, not of the line
 * running. The lines run in list order and the share only shrinks, so what
 * the pool takes once Firefox is done (its 5.75 GiB) is never memory a later
 * line needs: the round never waits on the pool. A share of the running line
 * alone would let the pool fill up beside Cypress (1.75) and leave Firefox
 * waiting behind it.
 */
export function trackShare(track, at = 0) {
  return trackWeight(track.slice(Math.max(0, at)));
}
