// The test chain is ci.yml's matrix: a job per part, side by side (#173).
//
// ⚠⚠ Why (#165, measured 0.45-0.52): the heavy suites ran one after another
// on one build host before every release - 4 h 42 min on 0.51, the Go suite
// five times and vitest eight times over one release - and that, not the
// code, was most of a release day. The push of main now runs every part on
// GitHub's runners at once, and the release reads that run part by part.
//
// What must hold, each one careless edit away:
//   - every job is named the way scripts/ci-parts.mjs names it: the release
//     gate (scripts/release/stages.mjs) and a tag run's `verify` read the run
//     by those names, and a part renamed here is a part they wait for in vain;
//   - the Go parts are scripts/test-shards.json's shards (the one list every
//     runner takes, #171), beside every service the build host gives them;
//   - Playwright is split per engine by `--shard`, the Document Server specs
//     run again with one, and the build host's own browser lines are here;
//   - one verdict job, green only when every part of the profile was;
//   - a push of main is never cancelled: each commit keeps its verdict.
//
// The workflows live in the PUBLIC checkout only (see
// releaseGatesImages.test.ts): read from `<repo>/.github/workflows` or
// FILEX_WORKFLOWS_DIR, and the release tool names these titles in its
// workflow guards (scripts/release/plan.mjs, WORKFLOW_GUARDS), so a skip there
// is red. The workflow reaches the public checkout as its own commit, landed
// with the export that brings these guards (packaging/ci/ci-full-matrix.patch;
// the browser parts' preparation, packaging/ci/ci-browser-prep.patch).
// The tests of scripts/ci-parts.mjs alone run everywhere.
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

import { APP_LOCATIONS } from '../../../e2e/helpers/app-locations.mjs';
import {
  BROWSER_BUILD,
  DS_GREP,
  DS_SPECS,
  E2E_ENGINES,
  E2E_SHARDS,
  EXTRA,
  FIXED,
  GO_SERVICES,
  KEEP_ROWS,
  MATRIX_KEYS,
  ciMatrix,
  ciParts,
  completeName,
  gateParts,
  githubOutput,
  keepName,
  runsIn,
} from '../../../scripts/ci-parts.mjs';
import { findBash, slash } from '../../../scripts/release/engine.mjs';

const REPO = path.resolve(__dirname, '../../..');
const DIR = [process.env.FILEX_WORKFLOWS_DIR, path.join(REPO, '.github', 'workflows')].find((d) => d && fs.existsSync(path.join(d, 'ci.yml')));
const bash = findBash();
const hasJq = !spawnSync('jq', ['--version'], { encoding: 'utf8' }).error;

/** The typecheck part's ESLint step (#473, packaging/ci/ci-web-lint.patch), line by line, trimmed. */
const LINT_STEP = "The admin app's lint (ESLint errors fail, warnings do not)";
const LINT_STEP_LINES = [`- name: ${LINT_STEP}`, 'if: ${{ !cancelled() }}', 'working-directory: web', 'run: pnpm run lint'];
/** Whether the public ci.yml has that step yet (it lands with a release's workflow commits). */
const lintLanded = () => fs.readFileSync(path.join(DIR!, 'ci.yml'), 'utf8').includes(`- name: ${LINT_STEP}`);

/** The matrix jobs of ci.yml, and the plan output each one reads its rows from. */
const MATRIX_JOBS: Record<string, string> = { go: 'go', race: 'race', frontend: 'frontend', playwright: 'playwright', 'playwright-ds': 'ds', 'playwright-extra': 'extra' };

/**
 * #483: the desktop app's keep-e2e part (packaging/ci/ci-desktop-keep.patch).
 * scripts/ci-parts.mjs has its matrix from the merge on; the public ci.yml
 * has the job from the release that lands the patch. Until then the nightly
 * export's run reads a ci.yml without it, and the guards below hold the
 * workflow to it only where it landed, or where the release tool points them
 * (FILEX_WORKFLOWS_DIR, the export gate, where a skip is red).
 */
const KEEP_JOB = 'keep';
const keepLanded = () => /\n {2}keep:\s*\n/.test(fs.readFileSync(path.join(DIR!, 'ci.yml'), 'utf8'));
/** MATRIX_JOBS, and the keep part once ci.yml has it. */
const matrixJobs = (): Record<string, string> => (DIR && keepLanded() ? { ...MATRIX_JOBS, [KEEP_JOB]: 'keep' } : MATRIX_JOBS);

/**
 * #528: the Go parts mount for real (packaging/ci/ci-mount-live.patch): the
 * live tests of backend/internal/mountfs skip where there is no FUSE, and
 * FILEX_MOUNT_TEST=1 makes that a failure.
 */
const MOUNT_LINE = 'FILEX_MOUNT_TEST: "1"';
/** Whether the public ci.yml has it yet (it lands with a release's workflow commits). */
const mountLanded = () => fs.readFileSync(path.join(DIR!, 'ci.yml'), 'utf8').includes(MOUNT_LINE);

/**
 * GitHub #204: the update package's tests on Windows, in the keep part's
 * Windows rows (packaging/ci/ci-windows-update.patch). The Go shards run on
 * Linux, where a running program can be replaced and the test that does it is
 * not even built.
 */
const UPDATE_STEP = 'The update package on Windows, a running program replaced';
/** Whether the public ci.yml has it yet (it lands with a release's workflow commits). */
const updateLanded = () => fs.readFileSync(path.join(DIR!, 'ci.yml'), 'utf8').includes(`- name: ${UPDATE_STEP}`);

/** ci.yml without comment-only lines, LF. */
const ciCode = () =>
  fs
    .readFileSync(path.join(DIR!, 'ci.yml'), 'utf8')
    .split(/\r?\n/)
    .filter((l) => !/^\s*#/.test(l))
    .join('\n');

/** The lines of one job, up to the next job. */
function job(text: string, name: string): string {
  const lines = text.split('\n');
  const start = lines.findIndex((l) => l === `  ${name}:`);
  expect(start, `ci.yml job "${name}"`).toBeGreaterThanOrEqual(0);
  const next = lines.findIndex((l, i) => i > start && /^ {2}[A-Za-z0-9_-]+:\s*$/.test(l));
  return lines.slice(start, next < 0 ? undefined : next).join('\n');
}

/** The `run: |` block of one step of a job's lines, by the step's name, unindented. */
function stepScript(block: string, name: string): string {
  const lines = block.split('\n');
  const named = lines.findIndex((l) => l.trim() === `- name: ${name}`);
  expect(named, `the step "${name}"`).toBeGreaterThanOrEqual(0);
  const at = lines.findIndex((l, i) => i > named && /^\s+run: \|\s*$/.test(l));
  expect(at, `the step "${name}" runs a block`).toBeGreaterThan(named);
  const body = lines.slice(at + 1);
  const indent = body[0].length - body[0].trimStart().length;
  const end = body.findIndex((l) => !!l.trim() && l.length - l.trimStart().length < indent);
  return body.slice(0, end < 0 ? undefined : end).map((l) => l.slice(indent)).join('\n');
}

function jobNames(text: string): string[] {
  const lines = text.split('\n');
  const start = lines.findIndex((l) => l === 'jobs:');
  return lines.slice(start + 1).map((l) => /^ {2}([A-Za-z0-9_-]+):\s*$/.exec(l)?.[1]).filter((n): n is string => !!n);
}

const nameOf = (block: string) => /\n {4}name:\s*(.+)/.exec(block)?.[1].trim() ?? '';
const ifOf = (block: string) => /\n {4}if:\s*(.+)/.exec(block)?.[1].trim() ?? '';
function needsOf(block: string): string[] {
  const inline = /\n {4}needs:\s*(.+)/.exec(block)?.[1] ?? '';
  return inline.replace(/[[\]]/g, '').split(',').map((s) => s.trim()).filter(Boolean);
}

/** The build host's browser list (scripts/chain/lists/e2e.txt). */
const chainList = () => fs.readFileSync(path.join(REPO, 'scripts', 'chain', 'lists', 'e2e.txt'), 'utf8');
/** The --grep of one line of that list, by its name. */
const chainGrep = (name: string) => new RegExp(`^${name}\\s+\\S+\\s+\\S+\\s+\\d\\s+--grep\\s+(\\S+)`, 'm').exec(chainList())?.[1];

describe('scripts/ci-parts.mjs: the parts of the matrix', () => {
  it('names every part once, and the pull request profile is the full one less -race, the Document Server and the extra lines', () => {
    const full = ciParts(REPO, 'full');
    expect(new Set(full).size, 'a part named twice').toBe(full.length);
    expect(full.at(-1)).toBe(completeName('full'));
    expect(completeName('full')).toBe('All tests (full)');
    const pr = ciParts(REPO, 'pr');
    expect(pr.at(-1)).toBe('All tests (pr)');
    const m = ciMatrix(REPO, 'full');
    const left = [...m.race.include, ...m.ds.include, ...m.extra.include].map((r) => r.name);
    for (const n of left) expect(pr, n).not.toContain(n);
    const onlyFirstEngine = m.playwright.include.filter((r) => r.engine !== E2E_ENGINES[0]).map((r) => r.name);
    for (const n of onlyFirstEngine) expect(pr, n).not.toContain(n);
    // keep-e2e: the Linux row alone (#483; the Windows runners stay free).
    const onlyFirstKeep = m.keep.include.slice(1).map((r: { name: string }) => r.name);
    for (const n of onlyFirstKeep) expect(pr, n).not.toContain(n);
    for (const n of full.filter((x) => !left.includes(x) && !onlyFirstEngine.includes(x) && !onlyFirstKeep.includes(x) && x !== completeName('full'))) expect(pr, n).toContain(n);
    expect(['race', 'ds', 'extra'].map((k) => runsIn(k, 'pr'))).toEqual([false, false, false]);
    expect(() => ciParts(REPO, 'nightly')).toThrow('profile "nightly"');
  });

  it('cuts the Go suite as scripts/test-shards.json does, and Playwright into parts of every engine', () => {
    const cfg = JSON.parse(fs.readFileSync(path.join(REPO, 'scripts', 'test-shards.json'), 'utf8'));
    const m = ciMatrix(REPO, 'full');
    expect(m.go.include.map((r: { shard: string }) => r.shard)).toEqual(cfg.profiles.go.map((s: { name: string }) => s.name));
    expect(m.race.include.map((r: { shard: string }) => r.shard)).toEqual(cfg.profiles.race.map((s: { name: string }) => s.name));
    expect(m.playwright.include).toHaveLength(E2E_ENGINES.length * E2E_SHARDS);
    for (const engine of E2E_ENGINES) {
      for (let i = 1; i <= E2E_SHARDS; i++) expect(m.playwright.include).toContainEqual(expect.objectContaining({ engine, shard: `${i}/${E2E_SHARDS}` }));
    }
    expect(m.ds.include.map((r: { engine: string }) => r.engine)).toEqual(E2E_ENGINES);
    expect(ciMatrix(REPO, 'pr').playwright.include.map((r: { engine: string }) => r.engine)).toEqual(Array(E2E_SHARDS).fill(E2E_ENGINES[0]));
  });

  it('runs again with a Document Server every spec the build host runs without one, and the build host\'s own lines', () => {
    const nods = chainGrep('nods');
    expect(nods, 'scripts/chain/lists/e2e.txt has no nods line').toBeTruthy();
    for (const spec of /^\(([^)]*)\)/.exec(nods!)![1].split('|')) expect(DS_SPECS, spec).toContain(spec);
    const specs = fs.readdirSync(path.join(REPO, 'e2e', 'tests'));
    for (const spec of DS_SPECS) expect(specs.some((f) => f.startsWith(`${spec}.spec.`)), `${spec} is no spec (a rename greps nothing)`).toBe(true);
    expect(DS_GREP).toBe(`(${DS_SPECS.join('|')})\\.spec`);
    expect(EXTRA.find((x) => x.kind === 'nopub')?.grep).toBe(chainGrep('nopub'));
    expect(EXTRA.find((x) => x.kind === 's3')?.grep).toBe(chainGrep('s3'));
    expect(Object.fromEntries(EXTRA.map((x) => [x.kind, x.flag]))).toEqual({ nopub: '--no-public-url', s3: '--s3' });
  });

  it('writes one key=value line per output, every matrix a non-empty include (GitHub fails an empty one)', () => {
    for (const profile of ['full', 'pr']) {
      const lines = githubOutput(REPO, profile);
      const keys = lines.map((l) => l.slice(0, l.indexOf('=')));
      expect(keys).toEqual(['profile', ...MATRIX_KEYS, 'ds_grep', 'e2e_shards', 'e2e_engines']);
      expect(MATRIX_KEYS).toEqual([...Object.values(MATRIX_JOBS), 'keep']);
      for (const l of lines) expect(l, 'a value on one line').not.toMatch(/\n/);
      for (const key of MATRIX_KEYS) {
        const v = JSON.parse(lines.find((l) => l.startsWith(`${key}=`))!.slice(key.length + 1));
        expect(v.include.length, `${profile} ${key}`).toBeGreaterThan(0);
        for (const row of v.include) expect(typeof row.name, `${key}: a row without its job's name`).toBe('string');
      }
    }
  });
});

describe('scripts/ci-parts.mjs: the desktop app end to end (#483)', () => {
  // The owner, 2026-12-19: no release while the desktop app's tests are red,
  // and nobody has to ask for them. Linux and both Windows architectures on a
  // push and a run by hand, Linux on a pull request; the release gate waits
  // for every one of them by name.
  it('runs keep-e2e on Linux, Windows x64 and Windows arm64 in a full run, on Linux in a pull request, and the release gate reads all three', () => {
    expect(KEEP_ROWS.map((r) => r.os)).toEqual(['ubuntu-24.04', 'windows-latest', 'windows-11-arm']);
    const full = ciMatrix(REPO, 'full').keep.include;
    expect(full.map((r: { name: string }) => r.name)).toEqual(['Desktop keep-e2e (Linux x64)', 'Desktop keep-e2e (Windows x64)', 'Desktop keep-e2e (Windows arm64)']);
    for (const r of full) expect(r, r.name).toEqual({ name: keepName(KEEP_ROWS.find((k) => k.os === r.os)!.platform), os: r.os, slug: expect.stringMatching(/^[a-z0-9-]+$/) });
    expect(new Set(full.map((r: { slug: string }) => r.slug)).size, 'one artifact name a row').toBe(full.length);
    expect(ciMatrix(REPO, 'pr').keep.include).toEqual([full[0]]);
    expect(runsIn('keep', 'pr')).toBe(true);
    for (const r of full) expect(ciParts(REPO, 'full'), r.name).toContain(r.name);
    expect(ciParts(REPO, 'pr')).toContain(full[0].name);
    for (const r of full.slice(1)) expect(ciParts(REPO, 'pr'), r.name).not.toContain(r.name);
    expect(gateParts(REPO).keep).toEqual(full.map((r: { name: string }) => r.name));
  });
});

describe('ci.yml: the full matrix', () => {
  it.runIf(!DIR)('has no workflows to read here (they live in the public checkout)', () => {
    // Not a pass: the private tree has no .github/workflows. The local release
    // run sets FILEX_WORKFLOWS_DIR so the cases below run there too.
    expect(DIR).toBeUndefined();
  });

  it.runIf(!!DIR)('names every part as scripts/ci-parts.mjs does: the fixed jobs, and every matrix job by its row', () => {
    const ci = ciCode();
    for (const [key, name] of Object.entries(FIXED)) expect(nameOf(job(ci, key)), key).toBe(name);
    const matrices = matrixJobs();
    for (const [key, out] of Object.entries(matrices)) {
      const block = job(ci, key);
      expect(nameOf(block), `${key} is named by its row`).toBe('${{ matrix.name }}');
      expect(block, key).toContain(`matrix: \${{ fromJSON(needs.plan.outputs.${out}) }}`);
    }
    expect(nameOf(job(ci, 'all'))).toBe('All tests (${{ needs.plan.outputs.profile }})');
    // A job ci-parts does not know is a part the release never reads.
    expect(jobNames(ci).sort()).toEqual([...Object.keys(FIXED), ...Object.keys(matrices), 'all'].sort());
    const plan = job(ci, 'plan');
    expect(plan).toContain('node scripts/ci-parts.mjs github-output --profile "$PROFILE"');
    for (const line of githubOutput(REPO, 'full')) {
      const key = line.slice(0, line.indexOf('='));
      if (key === 'keep' && !(KEEP_JOB in matrices)) continue;
      expect(plan, `the plan job hands on ${key}`).toContain(`${key}: \${{ steps.m.outputs.${key} }}`);
    }
  });

  it.runIf(!!DIR)('the Go parts are the shards of scripts/test-shards.json, plain beside every service and under -race without one', () => {
    const ci = ciCode();
    const go = job(ci, 'go');
    expect(go).toContain('node scripts/test-shards.mjs go --profile go --shard "$SHARD" --format args');
    expect(go).toMatch(/go test -count=1 -timeout 30m "\$\{A\[@\]\}"/);
    // GO_SERVICES: the list CircleCI's Go job is held to as well.
    for (const [v, svc] of Object.entries(GO_SERVICES)) {
      expect(go, `the Go parts run beside ${svc}`).toMatch(new RegExp(`\\n {6}${svc}:\\n`));
      expect(go, v).toMatch(new RegExp(`\\n {6}${v}: \\S`));
    }
    const race = job(ci, 'race');
    expect(race).toContain('node scripts/test-shards.mjs go --profile race --shard "$SHARD" --format args');
    expect(race).toMatch(/go test -race -count=1 -timeout 60m -v "\$\{A\[@\]\}"/);
    expect(race, 'the engines are the Go parts\' job').not.toMatch(/FILEX_TEST_(PG|MYSQL)_DSN|\n {4}services:/);
    expect(race, 'a shard that ran no test is red').toMatch(/ran no test/);
    for (const key of ['go', 'race']) {
      const b = job(ci, key);
      expect(b, key).toContain('bash scripts/build-wasm-fixture.sh');
      expect(b, key).toContain('FILEX_REQUIRE_WASM_FIXTURE: "1"');
      expect(b.indexOf('build-wasm-fixture.sh'), `${key} builds the fixture before it tests`).toBeLessThan(b.indexOf('go test'));
    }
    const vet = job(ci, 'vet');
    expect(vet).toMatch(/run: go vet \.\/\.\.\./);
    expect(vet).toMatch(/run: go build \.\/\.\.\./);
    const shards = job(ci, 'shards');
    expect(shards).toContain('node scripts/test-shards.mjs check');
    expect(shards).toContain('node scripts/test-shards.mjs e2e-check --shards "$E2E_SHARDS" --browsers "$E2E_ENGINES"');
  });

  // Run 37661356185 (task #199, lesson #1274): two Playwright parts hung for
  // 44 minutes in `playwright install --with-deps` (apt-get update) and were
  // cancelled at the job's 45-minute limit; the run took 69.7 minutes. Each
  // browser install has a limit of its own, so a hang ends early and the part
  // is re-run. Since task #306 the install is ci-browsers.sh (below).
  it.runIf(!!DIR)('every browser install step has a time limit of its own, well under the job\'s', () => {
    const code = ciCode();
    const lines = code.split('\n');
    const installs = lines.flatMap((l, i) => (/\brun: bash \.github\/workflows\/scripts\/ci-browsers\.sh "\$HOME\/\.cache\/filex-ci-debs" /.test(l) ? [i] : []));
    expect(installs.length, 'the browser installs (Playwright, with a Document Server, the extra lines)').toBeGreaterThanOrEqual(3);
    expect(code, 'every install goes through ci-browsers.sh').not.toMatch(/playwright install --with-deps/);
    for (const at of installs) {
      let start = at;
      while (start > 0 && !/^\s+- name:/.test(lines[start])) start--;
      const step = lines.slice(start, at + 1).join('\n');
      const limit = /\n\s+timeout-minutes: (\d+)\n/.exec(step);
      expect(limit, `${lines[start].trim()}: no time limit of its own`).not.toBeNull();
      expect(Number(limit![1]), lines[start].trim()).toBeLessThanOrEqual(15);
    }
  });

  // v0.58.1, v0.58.2 and v0.59.0 (runs 42066697121, 42167295823, 42290540824;
  // task #306): apt-get update read the index in a second, then the packages
  // came from Azure's Ubuntu mirror at 40-60 kB/s, and Firefox's 49 MB and
  // WebKit's 114 MB never arrived inside the step's 10 minutes. All six red
  // parts ran in westus2, and a re-run that landed there again was red again.
  // So the package files of each engine are kept between runs, and the step
  // names stay the ones the release gate re-runs (checks.mjs, INFRA_STEPS).
  it.runIf(!!DIR)('every browser install starts from the package files its engine fetched last time, kept per engine and lockfile', () => {
    const ci = ciCode();
    for (const key of ['playwright', 'playwright-ds', 'playwright-extra']) {
      const b = job(ci, key);
      const cacheAt = b.indexOf("- name: Cache the browsers' system packages");
      const installAt = b.search(/- name: The browsers?, with (?:its|their) system libraries\n/);
      expect(cacheAt, `${key} keeps the package files`).toBeGreaterThan(0);
      expect(installAt, `${key} installs after it, under the name the gate knows`).toBeGreaterThan(cacheAt);
      const cache = b.slice(cacheAt, installAt);
      expect(cache, key).toMatch(/uses: actions\/cache@[0-9a-f]{40} # v\d/);
      expect(cache, key).toContain('path: ~/.cache/filex-ci-debs');
      const cacheKey = /\n\s+key: (.+)\n/.exec(cache)?.[1].trim() ?? '';
      const restore = /\n\s+restore-keys: (.+)/.exec(cache)?.[1].trim() ?? '';
      expect(cacheKey, key).toMatch(/^ci-debs-\$\{\{ runner\.os \}\}-.+-\$\{\{ hashFiles\('pnpm-lock\.yaml'\) \}\}$/);
      expect(restore.endsWith('-') && cacheKey.startsWith(restore), `${key}: a new lockfile starts from the files of the old one`).toBe(true);
      expect(cacheKey, `${key}: a cache key holds no comma, and e2e_engines is a list`).not.toContain('e2e_engines');
    }
  });

  // 2026-11 (runs 43628691570, 43633299065; task #350): ubuntu-latest became
  // Ubuntu 26.04, and the Playwright pnpm-lock.yaml pins (1.59.1) had neither a
  // browser build nor a package list for it - every browser part ended at
  // "Playwright does not support chromium on ubuntu26.04-x64". The jobs that
  // install a browser name their Ubuntu, so a new image is a change made on
  // purpose, together with a Playwright that knows it; and the package files
  // the cache above keeps are that Ubuntu's.
  it.runIf(!!DIR)('every job that installs a browser runs on an Ubuntu it names, not ubuntu-latest', () => {
    const ci = ciCode();
    const runsOn = (block: string) => /\n {4}runs-on:\s*(\S+)/.exec(block)?.[1];
    for (const key of ['playwright', 'playwright-ds', 'playwright-extra']) expect(runsOn(job(ci, key)), key).toMatch(/^ubuntu-\d{2}\.\d{2}$/);
    const shots = path.join(DIR!, 'shots.yml');
    if (fs.existsSync(shots)) expect(runsOn(fs.readFileSync(shots, 'utf8').replace(/\r\n/g, '\n')), 'shots.yml').toMatch(/^ubuntu-\d{2}\.\d{2}$/);
  });

  it.runIf(!!DIR && !!bash)("ci-browsers.sh installs from the last run's package files, gives Azure's mirror one try and the next mirror another, and keeps the files", () => {
    const script = path.join(DIR!, 'scripts', 'ci-browsers.sh');
    expect(fs.existsSync(script), 'ci-browsers.sh').toBe(true);
    const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'ci-browsers-'));
    const shims = path.join(tmp, 'bin');
    const archives = path.join(tmp, 'archives');
    const mirrors = path.join(tmp, 'apt-mirrors.txt');
    const log = path.join(tmp, 'log');
    const debs = path.join(tmp, 'debs');
    const MIRRORS = 'http://azure.archive.ubuntu.com/ubuntu/\tpriority:1\nhttps://archive.ubuntu.com/ubuntu/\tpriority:2\nhttps://security.ubuntu.com/ubuntu/\tpriority:3\n';
    const DRY = 'sudo -- sh -c "apt-get update&& apt-get install -y --no-install-recommends libfoo libbar fonts-baz"';
    // Stand-ins: sudo runs the command (and says which limit a try had),
    // pnpm answers the dry run with DRY, and apt-get "fetches" a package by
    // writing <name>_1.0_all.deb - or hangs while FAKE_SLOW says its mirror
    // is slow - and installs only from files it already has.
    const write = (name: string, body: string[]) => fs.writeFileSync(path.join(shims, name), `${body.join('\n')}\n`, { mode: 0o755 });
    fs.mkdirSync(shims);
    write('sudo', ['#!/bin/sh', 'if [ "$1" = timeout ]; then echo "sudo timeout $3" >> "$FAKE_LOG"; fi', 'exec "$@"']);
    write('pnpm', [
      '#!/usr/bin/env bash',
      'set -eu',
      'case "$*" in',
      '  "--dir e2e exec playwright install-deps --dry-run "*) printf "%s\\n" "$FAKE_DRY" ;;',
      '  *) echo "pnpm $*" >> "$FAKE_LOG" ;;',
      'esac',
    ]);
    write('apt-get', [
      '#!/usr/bin/env bash',
      'set -eu',
      'log() { echo "$*" >> "$FAKE_LOG"; }',
      'slow() { case "$FAKE_SLOW" in all) return 0 ;; azure) grep -q azure "$CI_APT_MIRRORS" ;; *) return 1 ;; esac; }',
      'case " $* " in',
      '  *" update "*) log update; exit 0 ;;',
      '  *" autoclean "*) log autoclean; rm -f "$CI_APT_ARCHIVES"/*_0.9_all.deb; exit 0 ;;',
      'esac',
      'dl=0',
      'case " $* " in *" --download-only "*) dl=1 ;; esac',
      'for p in "$@"; do',
      '  case "$p" in -*|install) continue ;; esac',
      '  f="$CI_APT_ARCHIVES/$p"_1.0_all.deb',
      '  if [ -f "$f" ]; then',
      '    if [ "$dl" = 0 ]; then log "install $p"; fi',
      '    continue',
      '  fi',
      '  if [ "$dl" = 0 ]; then log "network $p"; exit 100; fi',
      '  if slow; then log "slow $p"; exec sleep 30; fi',
      '  echo "$p" > "$f"',
      '  log "fetch $p"',
      'done',
    ]);
    // ⚠ Not BASH_ENV (nor sh's ENV): CircleCI's "pnpm, as package.json pins
    // it" writes `export PATH=$HOME/.local/bin:$PATH` there, every bash that
    // starts sources it, and the real pnpm went in front of the stand-in -
    // its error landed in $plan and the script ended 1 with nothing said
    // (CircleCI job 120, on 0b86a344).
    const pathKey = Object.keys(process.env).find((k) => /^path$/i.test(k)) ?? 'PATH';
    const baseEnv: NodeJS.ProcessEnv = {};
    for (const [k, v] of Object.entries(process.env)) if (!/^(path|bash_env|env)$/i.test(k)) baseEnv[k] = v;
    const files = (d: string) => (fs.existsSync(d) ? fs.readdirSync(d).sort() : []);
    const run = (engines: string[], opts: { slow?: string; limits?: string; dry?: string; keep?: string[] } = {}) => {
      for (const d of [archives, debs]) fs.rmSync(d, { recursive: true, force: true });
      fs.mkdirSync(archives);
      fs.writeFileSync(mirrors, MIRRORS);
      fs.writeFileSync(log, '');
      if (opts.keep) {
        fs.mkdirSync(debs);
        for (const f of opts.keep) fs.writeFileSync(path.join(debs, f), f);
      }
      const r = spawnSync(bash!, [slash(script), slash(debs), ...engines], {
        cwd: tmp,
        encoding: 'utf8',
        timeout: 90_000,
        env: {
          ...baseEnv,
          PATH: `${shims}${path.delimiter}${process.env[pathKey] ?? ''}`,
          CI_APT_ARCHIVES: slash(archives),
          CI_APT_MIRRORS: slash(mirrors),
          CI_APT_LIMITS: opts.limits ?? '20 20',
          FAKE_LOG: slash(log),
          FAKE_SLOW: opts.slow ?? '',
          FAKE_DRY: opts.dry ?? DRY,
        },
      });
      const said = `${r.stdout}\n${r.stderr}`;
      return { status: r.status, said, log: fs.readFileSync(log, 'utf8').trim().split('\n').filter(Boolean), kept: files(debs), mirrors: fs.readFileSync(mirrors, 'utf8') };
    };
    const ALL = ['fonts-baz_1.0_all.deb', 'libbar_1.0_all.deb', 'libfoo_1.0_all.deb'];
    const installed = ['install libfoo', 'install libbar', 'install fonts-baz'];
    try {
      // Nothing kept yet, a fast mirror: one try, the files kept.
      let r = run(['firefox']);
      expect(r.status, r.said).toBe(0);
      expect(r.log, r.said).toEqual(['sudo timeout 20', 'update', 'fetch libfoo', 'fetch libbar', 'fetch fonts-baz', ...installed, 'pnpm --dir e2e exec playwright install firefox', 'autoclean']);
      expect(r.kept).toEqual(ALL);
      expect(r.mirrors).toBe(MIRRORS);

      // The files of the last run, and one apt no longer offers: nothing is
      // fetched though every mirror hangs, and the stale file is not kept.
      r = run(['firefox'], { slow: 'all', keep: [...ALL, 'libold_0.9_all.deb'] });
      expect(r.status, r.said).toBe(0);
      expect(r.said).toContain('package files from the last run: 4');
      expect(r.log.filter((l) => /^(fetch|slow|network) /.test(l)), r.said).toEqual([]);
      expect(r.log).toEqual(expect.arrayContaining([...installed, 'pnpm --dir e2e exec playwright install firefox']));
      expect(r.kept).toEqual(ALL);

      // Azure's mirror hangs: its try ends at its limit, the next mirror
      // fetches, and the run is green with a warning.
      // ⚠ What the first try logged before its 1 s ran out depends on the
      // machine's load, not on the script: on a busy workstation the
      // stand-ins had not even started apt-get's "slow" line when the limit
      // killed them (2026-11-18, a full deploy run beside a merge queue). So
      // the first try is judged by what it did NOT do - fetch anything - and
      // the second by what it did.
      r = run(['webkit'], { slow: 'azure', limits: '1 20' });
      expect(r.status, r.said).toBe(0);
      expect(r.said).toContain("::warning::apt did not fetch the system libraries in 1s; trying the mirrors after Azure's");
      expect(r.log[0], r.said).toBe('sudo timeout 1');
      const second = r.log.indexOf('sudo timeout 20');
      expect(second, r.said).toBeGreaterThan(0);
      expect(r.log.slice(1, second).filter((l) => !['update', 'slow libfoo'].includes(l)), `the first try did more than hang: ${r.said}`).toEqual([]);
      expect(r.log.slice(second, second + 3), r.said).toEqual(['sudo timeout 20', 'update', 'fetch libfoo']);
      expect(r.log).toEqual(expect.arrayContaining([...installed, 'pnpm --dir e2e exec playwright install webkit']));
      expect(r.mirrors).toBe('https://archive.ubuntu.com/ubuntu/\tpriority:2\nhttps://security.ubuntu.com/ubuntu/\tpriority:3\n');
      expect(r.kept).toEqual(ALL);

      // Every mirror hangs: red after the second try, nothing installed.
      r = run(['webkit'], { slow: 'all', limits: '1 1' });
      expect(r.status, r.said).toBe(1);
      expect(r.said).toContain('::error::apt did not fetch the system libraries from any mirror');
      expect(r.log.filter((l) => /^(install|pnpm) /.test(l)), r.said).toEqual([]);

      // A dry run it cannot read: Playwright's own install, with a warning.
      r = run(['chromium', 'firefox'], { dry: 'nothing to read' });
      expect(r.status, r.said).toBe(0);
      expect(r.said).toContain("::warning::no package list in 'playwright install-deps --dry-run'");
      expect(r.log).toEqual(['pnpm --dir e2e exec playwright install --with-deps chromium firefox']);

      // A wrong call says how to call it.
      const wrong = spawnSync(bash!, [slash(script), slash(debs)], { encoding: 'utf8' });
      expect(wrong.status).toBe(2);
      expect(wrong.stderr).toContain('usage: bash .github/workflows/scripts/ci-browsers.sh <package dir> <engine>...');
    } finally {
      fs.rmSync(tmp, { recursive: true, force: true });
    }
  }, 180_000);

  // v0.53.0's first full matrix (run 37596680800, lesson #1236): GitHub runs
  // a `run:` block as `bash -e`, and `set -uo pipefail` left -e on. A green
  // shard's grep for failure lines found none and ended the step red (handlers-5:
  // "ok 735s", exit 1); a red go test ended it before rc was read. The step runs
  // here as GitHub runs it, with a stand-in `go`.
  it.runIf(!!DIR && !!bash)('the -race step under bash -e: a green shard ends 0, a red one with its own code and its summary line, an empty one red', () => {
    const step = stepScript(job(ciCode(), 'race'), 'The shard, under -race');
    const fakeGo = [
      'go() {',
      '  case "${FAKE_GO:-}" in',
      '    red) echo "--- FAIL: TestRace (0.01s)"; echo FAIL; return 1 ;;',
      '    none) echo "ok    example.com/x    0.01s [no tests to run]" ;;',
      '    *) echo "--- PASS: TestRace (0.01s)"; echo PASS ;;',
      '  esac',
      '}',
    ].join('\n');
    const shard = JSON.parse(fs.readFileSync(path.join(REPO, 'scripts', 'test-shards.json'), 'utf8')).profiles.race[0].name as string;
    const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'ci-race-'));
    try {
      fs.writeFileSync(path.join(tmp, 'race.sh'), `${fakeGo}\n${step}\n`);
      const summary = path.join(tmp, 'summary.md');
      const run = (fake: string) => {
        fs.rmSync(summary, { force: true });
        const r = spawnSync(bash!, ['--noprofile', '--norc', '-e', path.join(tmp, 'race.sh')], {
          cwd: REPO,
          encoding: 'utf8',
          env: { ...process.env, FAKE_GO: fake, SHARD: shard, RUNNER_TEMP: slash(tmp), GITHUB_STEP_SUMMARY: slash(summary) },
        });
        return { ...r, summary: fs.existsSync(summary) ? fs.readFileSync(summary, 'utf8') : '' };
      };
      const green = run('green');
      expect(green.status, `${green.stdout}\n${green.stderr}`).toBe(0);
      expect(green.summary).toContain(`### -race ${shard}: 1 tests, exit 0`);
      const red = run('red');
      expect(red.status).toBe(1);
      expect(red.stdout).toContain('--- FAIL: TestRace');
      expect(red.summary, 'a red shard still writes its line').toContain(`### -race ${shard}: 1 tests, exit 1`);
      const none = run('none');
      expect(none.status).toBe(1);
      expect(none.stdout).toContain(`::error::shard ${shard} ran no test`);
    } finally {
      fs.rmSync(tmp, { recursive: true, force: true });
    }
  });

  it.runIf(!!DIR)('splits Playwright into parts of each engine, and runs the Document Server specs again with one, on every engine', () => {
    const ci = ciCode();
    const pw = job(ci, 'playwright');
    expect(pw).toContain('E2E_BROWSERS: ${{ matrix.engine }}');
    expect(pw).toContain('node e2e/run.mjs local --binary bin/filex --shard "$SHARD"');
    expect(pw, 'a part with a Document Server is the other job').not.toContain('ci-docserver.sh');
    const ds = job(ci, 'playwright-ds');
    expect(ds).toContain('E2E_BROWSERS: ${{ matrix.engine }}');
    expect(ds).toContain('DS_GREP: ${{ needs.plan.outputs.ds_grep }}');
    expect(ds).toContain('bash .github/workflows/scripts/ci-docserver.sh "$E2E_PORT" 18080');
    expect(ds).toContain('node e2e/run.mjs local --binary bin/filex --port "$E2E_PORT" --grep "$DS_GREP"');
    // The Go test of the office engine reads the Convert app browser-prep fetched.
    const apps = ds.indexOf('node scripts/ci/browser-prep.mjs apps ');
    expect(apps).toBeGreaterThan(0);
    expect(apps).toBeLessThan(ds.indexOf('ci-docserver.sh'));
    expect(ds).toMatch(/go test -count=1 -v -run '\^TestOfficeEngine_TheConvertAppOnARealDocumentServer\$' \.\/internal\/server\//);
    const docserver = fs.readFileSync(path.join(DIR!, 'scripts', 'ci-docserver.sh'), 'utf8');
    expect(docserver).toContain('--add-host filex:host-gateway');
    expect(docserver, 'filex listens on 127.0.0.1: the server reaches it through a forwarder').toContain('node scripts/chain/job/forward.mjs "$gw:$port" "127.0.0.1:$port"');
    for (const v of ['FILEX_ONLYOFFICE_URL', 'FILEX_ONLYOFFICE_JWT', 'FILEX_ONLYOFFICE_CALLBACK_URL', 'FILEX_TEST_OO_URL', 'FILEX_TEST_OO_JWT', 'FILEX_TEST_OO_LISTEN', 'FILEX_TEST_OO_CALLBACK', 'FILEX_TEST_OO_FIXTURES', 'FILEX_TEST_CONVERT']) {
      expect(docserver, v).toContain(`echo "${v}=`);
    }
    expect(docserver, 'the secret is masked').toContain('echo "::add-mask::$secret"');
  });

  // #367: until 2026-11-18 the build host's chain ran the office engine's Go
  // test a second time (ds-go, job/ds-go.sh), and only that job held a skip
  // to be red; this step read go test's exit code alone, and the test skips
  // itself without FILEX_TEST_OO_* and FILEX_TEST_CONVERT. ds-go left the
  // chain, so this step is the test's one run and holds a skip red itself.
  // It runs here as GitHub runs it (bash -e), with a stand-in `go`
  // (packaging/ci/ci-ds-go-skip-red.patch).
  it.runIf(!!DIR && !!bash)("runs the office engine's Go test on the Document Server with every variable it reads, red when it only skipped", () => {
    const ds = job(ciCode(), 'playwright-ds');
    const test = fs.readFileSync(path.join(REPO, 'backend', 'internal', 'server', 'office_engine_ds_test.go'), 'utf8');
    const step = stepScript(ds, 'The office engine on a real Document Server (Go)');
    const name = /-run '\^(\w+)\$' \.\/internal\/server\//.exec(step)?.[1];
    expect(name, 'the step names its test').toBe('TestOfficeEngine_TheConvertAppOnARealDocumentServer');
    expect(test).toContain(`func ${name}(t *testing.T)`);
    expect(ds).toMatch(/- name: The office engine on a real Document Server \(Go\)\n\s+if: matrix\.engine == 'chromium'\n\s+working-directory: backend\n/);
    // What the test reads is what ci-docserver.sh hands the steps after it.
    const docserver = fs.readFileSync(path.join(DIR!, 'scripts', 'ci-docserver.sh'), 'utf8');
    const reads = [...test.matchAll(/os\.Getenv\("(FILEX_TEST_[A-Z_]+)"\)/g)].map((m) => m[1]);
    expect(reads).toEqual(expect.arrayContaining(['FILEX_TEST_OO_URL', 'FILEX_TEST_OO_JWT', 'FILEX_TEST_CONVERT']));
    for (const v of reads) expect(docserver, v).toContain(`echo "${v}=`);
    expect(docserver).toContain('echo "FILEX_TEST_OO_FIXTURES=$PWD/e2e/fixtures/file-types"');
    for (const f of ['letter.docx', 'report.xlsx']) expect(fs.existsSync(path.join(REPO, 'e2e', 'fixtures', 'file-types', f)), f).toBe(true);

    const fakeGo = [
      'go() {',
      '  case "${FAKE_GO:-}" in',
      `    skip) echo "--- SKIP: ${name} (0.00s)"; echo ok ;;`,
      `    red) echo "--- FAIL: ${name} (6.10s)"; echo FAIL; return 1 ;;`,
      '    none) echo "ok    example.com/x    0.01s [no tests to run]" ;;',
      `    *) echo "=== RUN   ${name}"; echo "--- PASS: ${name} (6.96s)"; echo ok ;;`,
      '  esac',
      '}',
    ].join('\n');
    const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'ci-ds-go-'));
    try {
      fs.writeFileSync(path.join(tmp, 'ds-go.sh'), `${fakeGo}\n${step}\n`);
      const run = (fake: string) =>
        spawnSync(bash!, ['--noprofile', '--norc', '-e', '-o', 'pipefail', path.join(tmp, 'ds-go.sh')], {
          cwd: REPO,
          encoding: 'utf8',
          env: { ...process.env, FAKE_GO: fake, RUNNER_TEMP: slash(tmp) },
        });
      const refused = `::error::${name} did not pass: a skip is not a pass here`;
      const green = run('pass');
      expect(green.status, `${green.stdout}\n${green.stderr}`).toBe(0);
      expect(green.stdout, 'the log shows the test').toContain(`--- PASS: ${name} (6.96s)`);
      expect(green.stdout).not.toContain('::error::');
      for (const fake of ['skip', 'none']) {
        const r = run(fake);
        expect(r.status, fake).toBe(1);
        expect(r.stdout, fake).toContain(refused);
      }
      const red = run('red');
      expect(red.status).toBe(1);
      expect(red.stdout).toContain(`--- FAIL: ${name}`);
      expect(red.stdout, "a red test is go test's red, not a skip").not.toContain(refused);
    } finally {
      fs.rmSync(tmp, { recursive: true, force: true });
    }
  });

  it.runIf(!!DIR)('runs the browser lines the build host runs on their own: the store install without a public URL, and S3', () => {
    const ci = ciCode();
    const extra = job(ci, 'playwright-extra');
    expect(extra).toContain('E2E_BROWSERS: ${{ needs.plan.outputs.e2e_engines }}');
    expect(extra).toContain('node e2e/run.mjs local --binary bin/filex "$FLAG" --grep "$GREP"');
    expect(extra).toMatch(/- name: An S3 gateway for the multi-storage spec\n\s+if: matrix\.kind == 's3'\n\s+run: bash \.github\/workflows\/scripts\/ci-s3\.sh/);
    const s3 = fs.readFileSync(path.join(DIR!, 'scripts', 'ci-s3.sh'), 'utf8');
    for (const v of ['E2E_S3_BUCKET', 'E2E_S3_ENDPOINT=http://127.0.0.1:7070', 'E2E_S3_PATH_STYLE=1', 'E2E_S3_REGION=us-east-1']) expect(s3, v).toContain(v);
    expect(s3, 'the image is the harness\'s').toContain('S3_IMAGE_DEFAULT');
  });

  it.runIf(!!DIR)('the verdict job is green only when every part of its profile is, and a pull request leaves out exactly what ci-parts says', () => {
    const ci = ciCode();
    const jobs = jobNames(ci);
    const all = job(ci, 'all');
    expect(needsOf(all).sort(), 'the verdict waits for every part').toEqual(jobs.filter((j) => j !== 'all').sort());
    expect(ifOf(all), 'a red part turns it red, not skipped').toBe('always()');
    const heavy = jobs.filter((j) => ifOf(job(ci, j)) === "needs.plan.outputs.profile == 'full'").sort();
    expect(heavy).toEqual(['playwright-ds', 'playwright-extra', 'race']);
    for (const [key, out] of Object.entries(matrixJobs())) expect(runsIn(out, 'pr'), key).toBe(!heavy.includes(key));
    const mayBeSkipped = [...all.matchAll(/\.key == "([\w-]+)"/g)].map((m) => m[1]).sort();
    expect(mayBeSkipped, 'what a pull request may leave out').toEqual(heavy);
    for (const j of jobs.filter((x) => !heavy.includes(x) && x !== 'all')) expect(ifOf(job(ci, j)), `${j} can be switched off`).toBe('');
  });

  it.runIf(!!DIR && !!bash && hasJq)('the verdict script: a red or skipped part is red, a pull request may skip exactly the heavy parts', () => {
    const all = job(ciCode(), 'all');
    const at = all.split('\n').findIndex((l) => /^\s+run: \|\s*$/.test(l));
    const lines = all.split('\n').slice(at + 1);
    const indent = lines[0].length - lines[0].trimStart().length;
    const script = lines.filter((l) => !l.trim() || l.length - l.trimStart().length >= indent).map((l) => l.slice(indent)).join('\n');
    const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'ci-verdict-'));
    try {
      fs.writeFileSync(path.join(tmp, 'all.sh'), `${script}\n`);
      const run = (needs: Record<string, string>, profile: string) =>
        spawnSync(bash!, [path.join(tmp, 'all.sh')], {
          encoding: 'utf8',
          env: { ...process.env, NEEDS: JSON.stringify(Object.fromEntries(Object.entries(needs).map(([k, v]) => [k, { result: v }]))), PROFILE: profile, GITHUB_STEP_SUMMARY: slash(path.join(tmp, 'summary.md')) },
        });
      const green = Object.fromEntries(needsOf(all).map((n) => [n, 'success']));
      expect(run(green, 'full').status).toBe(0);
      expect(run({ ...green, race: 'skipped' }, 'full').status, 'a full run that skipped -race').not.toBe(0);
      expect(run({ ...green, race: 'skipped', 'playwright-ds': 'skipped', 'playwright-extra': 'skipped' }, 'pr').status).toBe(0);
      expect(run({ ...green, playwright: 'skipped' }, 'pr').status, 'a pull request that skipped Playwright').not.toBe(0);
      const red = run({ ...green, go: 'failure' }, 'full');
      expect(red.status).not.toBe(0);
      expect(red.stdout).toContain('::error::go: failure');
      expect(run(green, '').status, 'no plan, no verdict').not.toBe(0);
    } finally {
      fs.rmSync(tmp, { recursive: true, force: true });
    }
  });

  it.runIf(!!DIR)('a pull request runs the light profile; a push of main or of the nightly branch, and a run by hand, run the full one', () => {
    const ci = ciCode();
    const on = ci.slice(ci.indexOf('\non:'), ci.indexOf('\npermissions:'));
    // `nightly` (#361): the build host pushes the night's export there, and
    // nightly-desktop.yml builds from a green run of it.
    expect(on).toMatch(/\n {2}push:\n {4}branches: \[main, nightly\]/);
    expect(on).toMatch(/\n {2}pull_request:/);
    expect(on).toMatch(/\n {2}workflow_dispatch:/);
    expect(on, 'nothing calls ci.yml since #174').not.toMatch(/workflow_call/);
    expect(job(ci, 'plan')).toContain("PROFILE: ${{ github.event_name == 'pull_request' && 'pr' || 'full' }}");
  });

  it.runIf(!!DIR)('never cancels the run of a push: each commit keeps its own verdict', () => {
    const ci = ciCode();
    const block = ci.slice(ci.indexOf('\nconcurrency:'), ci.indexOf('\njobs:'));
    expect(block).toContain("group: ci-${{ github.workflow }}-${{ github.event_name == 'pull_request' && github.ref || github.sha }}");
    expect(block).toContain("cancel-in-progress: ${{ github.event_name == 'pull_request' }}");
  });

  it.runIf(!!DIR)('takes every migration up, three steps down and up again through the CLI, on three engines', () => {
    const engines = job(ciCode(), 'engines');
    for (const svc of ['postgres', 'mysql']) expect(engines).toMatch(new RegExp(`\\n {6}${svc}:\\n`));
    expect(engines).toContain('go test -timeout 30m ./internal/db/ ./internal/queue/ ./internal/ops/');
    expect(engines).toContain("psql -U filex -d filex -c 'CREATE DATABASE cimig'");
    expect(engines).toContain("mysql -uroot -e 'CREATE DATABASE cimig'");
    expect(engines).toContain('MIG_DOWN: "3"');
    for (const e of ['sqlite', 'postgres', 'mysql']) expect(engines, e).toMatch(new RegExp(`\\n\\s+MIG_DSN_${e}: \\S`));
    expect(engines).toContain('bash .github/workflows/scripts/migrate-roundtrip.sh "$RUNNER_TEMP/filex"');
  });

  // #425: while the postgres image runs initdb, its temporary server listens
  // on the Unix socket alone. `pg_isready -U filex` asked that socket, so a
  // service turned healthy and the job's steps started before anything
  // listened on 5432, where the tests connect
  // (packaging/ci/ci-postgres-tcp-probe.patch).
  it.runIf(!!DIR)('every PostgreSQL service is probed over TCP, never through its socket', () => {
    const ci = ciCode();
    const services = ci.match(/\n\s+image: postgres:/g) ?? [];
    const probes = ci.match(/pg_isready[^"\n]*/g) ?? [];
    expect(services.length, 'ci.yml runs PostgreSQL services').toBeGreaterThanOrEqual(2);
    expect(probes.length, 'every PostgreSQL service has a pg_isready health check').toBe(services.length);
    for (const p of probes) expect(p, `"${p}" asks the socket`).toMatch(/\s-h\s+127\.0\.0\.1(\s|$)/);
  });

  // #429: MySQL's image initializes with a temporary server started with
  // --skip-networking (port 0), on the Unix socket alone. `mysqladmin ping
  // -pfilex` asked that socket: measured on the build host (mysql:8.4.13,
  // 2026-12-09), the ping answered the temporary server about two seconds
  // before anything listened on 3306, where the tests connect - a ping is
  // "alive" even when the password is refused
  // (packaging/ci/ci-mysql-tcp-probe.patch).
  // The two other places that start these images for the tests probe them
  // the same way: the build host's chain and the release's engine gate.
  it("the build host's chain and the release's engine gate wait for both databases over TCP", () => {
    for (const rel of ['scripts/chain/run.mjs', 'scripts/release/gates/engines.mjs']) {
      const src = fs.readFileSync(path.join(REPO, rel), 'utf8');
      const pg = src.match(/'pg_isready'[^)]*/g) ?? [];
      const my = src.match(/'(?:mysql|mysqladmin)',[^)]*'(?:select 1|ping)'[^)]*|'mysqladmin', 'ping'[^)]*/g) ?? [];
      expect(pg.length, `${rel} waits for PostgreSQL`).toBeGreaterThan(0);
      expect(my.length, `${rel} waits for MySQL`).toBeGreaterThan(0);
      for (const p of [...pg, ...my]) expect(p, `${rel}: ${p}`).toContain("'-h', '127.0.0.1'");
      for (const p of my) expect(p, `${rel}: ${p}`).toContain("'--protocol=tcp'");
    }
  });

  it.runIf(!!DIR)('every MySQL service is probed over TCP, never through its socket', () => {
    const ci = ciCode();
    const services = ci.match(/\n\s+image: mysql:/g) ?? [];
    const probes = ci.match(/--health-cmd "mysqladmin[^"\n]*/g) ?? [];
    expect(services.length, 'ci.yml runs MySQL services').toBeGreaterThanOrEqual(2);
    expect(probes.length, 'every MySQL service has a mysqladmin health check').toBe(services.length);
    for (const p of probes) {
      expect(p, `"${p}" asks the socket`).toMatch(/\s-h\s+127\.0\.0\.1(\s|$)/);
      expect(p, `"${p}" may fall back to the socket`).toMatch(/\s--protocol=tcp(\s|$)/);
    }
  });

  // #473: the admin app's ESLint, in the typecheck part
  // (packaging/ci/ci-web-lint.patch). #468: four ESLint errors sat on main
  // because no CI ran ESLint, and the first outside contributor who ran
  // `pnpm run lint` found them in his own pull request.
  // ⚠ The step reaches the public ci.yml with the release that lands the
  // patch, while this file reaches GitHub every night with the nightly
  // export: until then the nightly's run reads a ci.yml without the step. So
  // this guard runs where the release tool points it (FILEX_WORKFLOWS_DIR, the
  // export gate, where a skip is red) and wherever the step already is, and
  // a night between the merge and that release stays green.
  it.runIf(!!DIR && (!!process.env.FILEX_WORKFLOWS_DIR || lintLanded()))(
    'lints the admin app in the typecheck part, on a pull request too and with no secret: an ESLint error fails it, a warning does not',
    () => {
      const ci = ciCode();
      const tc = job(ci, 'typecheck');
      const lines = tc.split('\n');
      const at = lines.findIndex((l) => l.trim() === `- name: ${LINT_STEP}`);
      expect(at, `the typecheck part has the step "${LINT_STEP}"`).toBeGreaterThan(0);
      const indent = lines[at].indexOf('-');
      const end = lines.findIndex((l, i) => i > at && !!l.trim() && l.length - l.trimStart().length <= indent);
      // web's own lint script, as it is: no --max-warnings (a warning would
      // fail it), no continue-on-error (an error would not), no env.
      expect(lines.slice(at, end < 0 ? undefined : end).map((l) => l.trim()).filter(Boolean)).toEqual(LINT_STEP_LINES);
      expect(JSON.parse(fs.readFileSync(path.join(REPO, 'web', 'package.json'), 'utf8')).scripts.lint).toBe('eslint .');
      // Every event runs the part, a pull request included, and the verdict
      // waits for it on both profiles.
      expect(ifOf(tc), 'the typecheck part can be switched off').toBe('');
      const all = job(ci, 'all');
      expect(needsOf(all)).toContain('typecheck');
      expect([...all.matchAll(/\.key == "([\w-]+)"/g)].map((m) => m[1]), 'a pull request may skip it').not.toContain('typecheck');
      const on = ci.slice(ci.indexOf('\non:'), ci.indexOf('\npermissions:'));
      expect(on).toMatch(/\n {2}pull_request:/);
      // A fork's pull request: `pull_request`, never `pull_request_target`, a
      // read-only token, and no secret or environment in the part.
      expect(on).not.toMatch(/pull_request_target/);
      expect(ci.slice(ci.indexOf('\npermissions:'), ci.indexOf('\nconcurrency:'))).toMatch(/\n {2}contents: read\n/);
      expect(tc).not.toMatch(/secrets\./);
      expect(tc).not.toMatch(/\n {4}environment:/);
    },
  );

  it('the patch that lands the lint step carries that very step, after the last typecheck', () => {
    const patch = fs.readFileSync(path.join(REPO, 'packaging', 'ci', 'ci-web-lint.patch'), 'utf8').replace(/\r\n/g, '\n');
    expect(patch.startsWith('diff --git a/.github/workflows/ci.yml b/.github/workflows/ci.yml\n')).toBe(true);
    const added = patch
      .split('\n')
      .filter((l) => l.startsWith('+') && !l.startsWith('+++'))
      .map((l) => l.slice(1).trim())
      .filter((l) => l && !l.startsWith('#'));
    expect(added).toEqual(LINT_STEP_LINES);
    expect(patch.split('\n').filter((l) => l.startsWith('-') && !l.startsWith('---')), 'it removes nothing').toEqual([]);
    expect(patch).toMatch(/\n {9}working-directory: e2e\n {9}run: pnpm exec tsc -p tsconfig\.json\n\+/);
  });

  // #483: the desktop app's keep-e2e part (packaging/ci/ci-desktop-keep.patch).
  // Strict where the release tool points it (FILEX_WORKFLOWS_DIR, the export
  // gate) and wherever the job already is; a night between the merge and the
  // release that lands the patch stays green (keepLanded above).
  it.runIf(!!DIR && (!!process.env.FILEX_WORKFLOWS_DIR || keepLanded()))(
    'runs the desktop app end to end on the real Electron, on Linux and both Windows architectures, with no secret, and the verdict waits for it',
    () => {
      const ci = ciCode();
      const keep = job(ci, KEEP_JOB);
      expect(nameOf(keep)).toBe('${{ matrix.name }}');
      expect(keep).toContain('matrix: ${{ fromJSON(needs.plan.outputs.keep) }}');
      expect(keep).toMatch(/\n {4}runs-on: \$\{\{ matrix\.os \}\}\n/);
      expect(keep).toMatch(/\n {6}fail-fast: false\n/);
      expect(needsOf(keep)).toEqual(['plan']);
      expect(ifOf(keep), 'the keep part can be switched off').toBe('');
      expect(job(ci, 'plan')).toContain('keep: ${{ steps.m.outputs.keep }}');
      const limit = Number(/\n {4}timeout-minutes: (\d+)\n/.exec(keep)?.[1]);
      expect(limit, 'a time limit of its own').toBeGreaterThanOrEqual(30);
      expect(limit).toBeLessThanOrEqual(60);
      // Linux: the build host's job script, with the Secret Service, xvfb and
      // gio it installs only as root (scripts/chain/job/desktop.sh).
      const apt = stepScript(keep, 'A Secret Service, xvfb and gio');
      for (const pkg of ['dbus-x11', 'gnome-keyring', 'libsecret-1-0', 'libglib2.0-bin', 'xvfb', 'xauth']) expect(apt, pkg).toMatch(new RegExp(`(^|\\s)${pkg.replace(/\./g, '\\.')}(\\s|$)`, 'm'));
      expect(keep).toContain('run: bash scripts/chain/job/desktop.sh');
      expect(keep).toMatch(/\n {10}JOB: desktop\n/);
      // Windows: the lab's runner, once per answer to the unkeep question.
      for (const choice of ['1', '0']) expect(keep).toContain(`./packaging/windows-lab/keep.ps1 -Filex "$env:GITHUB_WORKSPACE" -Choice ${choice} `);
      expect(keep).toContain('node scripts/fetch-cli.mjs --platform win32');
      expect(keep, 'Cypress has no Windows arm64 build').toContain('CYPRESS_INSTALL_BINARY: "0"');
      for (const f of ['scripts/chain/job/desktop.sh', 'packaging/windows-lab/keep.ps1', 'desktop/scripts/keep-e2e.mjs', 'desktop/scripts/lib/keep-storage.mjs']) expect(fs.existsSync(path.join(REPO, f)), f).toBe(true);
      // No secret: a fork's pull request runs it with a read-only token.
      expect(keep).not.toMatch(/secrets\./);
      expect(keep).not.toMatch(/\n {4}environment:/);
      const all = job(ci, 'all');
      expect(needsOf(all)).toContain(KEEP_JOB);
      expect([...all.matchAll(/\.key == "([\w-]+)"/g)].map((m) => m[1]), 'a pull request may skip it').not.toContain(KEEP_JOB);
    },
  );

  // GitHub #195 (#528): `filex mount` served a file's old bytes, and no test
  // mounted anything. Strict where the release tool points it, like the keep
  // part above.
  it.runIf(!!DIR && (!!process.env.FILEX_WORKFLOWS_DIR || mountLanded()))(
    "mounts for real in the Go parts, with and without -race: a runner that cannot is red, not skipped",
    () => {
      const ci = ciCode();
      for (const key of ['go', 'race']) {
        const b = job(ci, key);
        // The job's env, so every shard has it, whichever one runs mountfs.
        expect(b.slice(0, b.indexOf('\n    steps:')), key).toContain(`\n      ${MOUNT_LINE}`);
        expect(b, `${key} runs on the machine itself: no container, where /dev/fuse is missing`).not.toMatch(/\n {4}container:/);
        expect(b, key).toMatch(/\n {4}runs-on: ubuntu-/);
      }
    },
  );

  it('the patch that makes a missing FUSE red adds that variable to the two Go jobs and changes nothing else', () => {
    const patch = fs.readFileSync(path.join(REPO, 'packaging', 'ci', 'ci-mount-live.patch'), 'utf8').replace(/\r\n/g, '\n');
    expect(patch.startsWith('diff --git a/.github/workflows/ci.yml b/.github/workflows/ci.yml\n')).toBe(true);
    expect(patch.match(/^diff --git /gm), 'one file').toHaveLength(1);
    const lines = patch.split('\n');
    expect(lines.filter((l) => l.startsWith('-') && !l.startsWith('---')), 'it removes nothing').toEqual([]);
    const added = lines.filter((l) => l.startsWith('+') && !l.startsWith('+++')).map((l) => l.slice(1).trim()).filter((l) => !l.startsWith('#'));
    expect(added).toEqual([MOUNT_LINE, MOUNT_LINE]);
    // The variable is the one the tests read.
    const live = fs.readFileSync(path.join(REPO, 'backend', 'internal', 'mountfs', 'live_test.go'), 'utf8');
    expect(live).toContain(`const liveEnv = "${MOUNT_LINE.split(':')[0]}"`);
  });

  // GitHub #204: `filex self-update` could not replace a running filex.exe,
  // and no Go test ran on Windows. Strict where the release tool points it.
  it.runIf(!!DIR && (!!process.env.FILEX_WORKFLOWS_DIR || updateLanded()))(
    'tests the update package on Windows, over a program that is running: a run without that test is red, not green',
    () => {
      const keep = job(ciCode(), KEEP_JOB);
      const step = keep.slice(keep.indexOf(`- name: ${UPDATE_STEP}`));
      expect(step.split('\n')[1].trim()).toBe("if: runner.os == 'Windows'");
      const script = stepScript(keep, UPDATE_STEP);
      expect(script).toMatch(/^set -euo pipefail$/m);
      expect(script).toMatch(/^go test -count=1 -v \.\/internal\/update\/ \| tee /m);
      expect(script).toContain("grep -q -- '^--- PASS: TestReplaceBinaryOverARunningProgram '");
      const src = fs.readFileSync(path.join(REPO, 'backend', 'internal', 'update', 'replace_windows_test.go'), 'utf8');
      expect(src).toContain('func TestReplaceBinaryOverARunningProgram(');
      expect(KEEP_ROWS.filter((r) => r.os.startsWith('windows')).length, 'x64 and arm64').toBe(2);
    },
  );

  it('the patch that tests the update package on Windows adds that step and changes nothing else', () => {
    const patch = fs.readFileSync(path.join(REPO, 'packaging', 'ci', 'ci-windows-update.patch'), 'utf8').replace(/\r\n/g, '\n');
    expect(patch.startsWith('diff --git a/.github/workflows/ci.yml b/.github/workflows/ci.yml\n')).toBe(true);
    expect(patch.match(/^diff --git /gm), 'one file').toHaveLength(1);
    const lines = patch.split('\n');
    expect(lines.filter((l) => l.startsWith('-') && !l.startsWith('---')), 'it removes nothing').toEqual([]);
    const added = lines.filter((l) => l.startsWith('+') && !l.startsWith('+++')).map((l) => l.slice(1));
    expect(added.filter((l) => l.trim().startsWith('- '))).toEqual([`      - name: ${UPDATE_STEP}`]);
  });

  it('the patch that lands the keep part adds the job, its plan output and the verdict\'s wait, and changes nothing else', () => {
    const patch = fs.readFileSync(path.join(REPO, 'packaging', 'ci', 'ci-desktop-keep.patch'), 'utf8').replace(/\r\n/g, '\n');
    expect(patch.startsWith('diff --git a/.github/workflows/ci.yml b/.github/workflows/ci.yml\n')).toBe(true);
    expect(patch.match(/^diff --git /gm), 'one file').toHaveLength(1);
    const added = patch.split('\n').filter((l) => l.startsWith('+') && !l.startsWith('+++')).map((l) => l.slice(1));
    const removed = patch.split('\n').filter((l) => l.startsWith('-') && !l.startsWith('---')).map((l) => l.slice(1));
    expect(added).toContain('      keep: ${{ steps.m.outputs.keep }}');
    expect(added).toContain('  keep:');
    expect(added).toContain('      matrix: ${{ fromJSON(needs.plan.outputs.keep) }}');
    // The one line it takes out is the verdict's needs, given back with keep.
    expect(removed).toHaveLength(1);
    expect(removed[0]).toMatch(/^ {4}needs: \[plan, .*\]$/);
    expect(added).toContain(removed[0].replace(/\]$/, ', keep]'));
    for (const l of added.filter((x) => /\buses: /.test(x))) expect(l, 'pinned to a commit, its tag beside it').toMatch(/uses: [\w./-]+@[0-9a-f]{40} # v\d/);
  });

  it.runIf(!!DIR && !!bash)('migrate-roundtrip.sh is red when a down does not undo exactly one migration, or an up does not bring them all back', () => {
    const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'migrate-roundtrip-'));
    try {
      // A stand-in CLI: five migrations, its count per engine in a file; it
      // misbehaves when told to.
      const bin = path.join(tmp, 'filex');
      fs.writeFileSync(
        bin,
        [
          '#!/usr/bin/env bash',
          'f="$FAKE_STATE/$FILEX_DB_DRIVER"',
          'n=$(cat "$f" 2>/dev/null || echo 0)',
          'total=5',
          'case "$1 $2" in',
          '  "migrate up") if [ -e "$f" ] && [ -n "${FAKE_UP_SHORT:-}" ]; then n=$((total - 1)); else n=$total; fi ;;',
          '  "migrate down") step=1; [ -n "${FAKE_DOWN_TWO:-}" ] && step=2; n=$((n - step)) ;;',
          '  "migrate status") for i in $(seq 1 $total); do if [ "$i" -le "$n" ]; then echo "    Mon Jan  5 2026 -- 0000${i}_m.sql"; else echo "    Pending -- 0000${i}_m.sql"; fi; done; exit 0 ;;',
          '  *) exit 9 ;;',
          'esac',
          'echo "$n" > "$f"',
          '',
        ].join('\n'),
      );
      fs.chmodSync(bin, 0o755);
      const script = path.join(DIR!, 'scripts', 'migrate-roundtrip.sh');
      const run = (extra: Record<string, string>) => {
        const state = fs.mkdtempSync(path.join(tmp, 'state-'));
        return spawnSync(bash!, [slash(script), slash(bin)], {
          encoding: 'utf8',
          env: {
            ...process.env,
            RUNNER_TEMP: slash(tmp),
            GITHUB_STEP_SUMMARY: slash(path.join(tmp, 'summary.md')),
            FAKE_STATE: slash(state),
            MIG_ENGINES: 'sqlite postgres',
            MIG_DSN_sqlite: 'file:x.db',
            MIG_DSN_postgres: 'postgres://x',
            ...extra,
          },
        });
      };
      const ok = run({});
      expect(ok.status, `${ok.stdout}${ok.stderr}`).toBe(0);
      expect(ok.stdout).toContain('sqlite: applied 5>4>3>2>5');
      expect(ok.stdout).toContain('postgres: applied 5>4>3>2>5');
      const two = run({ FAKE_DOWN_TWO: '1' });
      expect(two.status).not.toBe(0);
      expect(two.stdout).toContain('after down 1, 3 applied (expected 4)');
      const short = run({ FAKE_UP_SHORT: '1' });
      expect(short.status).not.toBe(0);
      expect(short.stdout).toContain('up again left 4 applied (the first up: 5)');
      const noDsn = run({ MIG_ENGINES: 'sqlite mysql' });
      expect(noDsn.status).not.toBe(0);
      expect(noDsn.stdout).toContain('mysql: no MIG_DSN_mysql');
    } finally {
      fs.rmSync(tmp, { recursive: true, force: true });
    }
  });

  // ⚠⚠ The preparation is scripts/ci/browser-prep.mjs, the script CircleCI's
  // Playwright job calls too (task #181): its first run had no app at all and
  // every app spec failed to load, while GitHub fetched them in a script and
  // a list of its own. One script, its list app-locations.mjs, its font map
  // the chain's (ciBrowserPrep.test.ts holds both).
  it.runIf(!!DIR)('every browser part is prepared by the script CircleCI calls too, and runs e2e/run.mjs', () => {
    const ci = ciCode();
    for (const key of ['playwright', 'playwright-ds', 'playwright-extra']) {
      const b = job(ci, key);
      const apps = b.indexOf('node scripts/ci/browser-prep.mjs apps "$RUNNER_TEMP/apps"');
      const fonts = b.indexOf('node scripts/ci/browser-prep.mjs fonts "$RUNNER_TEMP/fc"');
      const run = b.indexOf('node e2e/run.mjs local --binary bin/filex');
      expect(apps, `${key} fetches the apps`).toBeGreaterThan(0);
      expect(fonts, `${key} maps the fonts`).toBeGreaterThan(0);
      expect(run, `${key} runs after both`).toBeGreaterThan(Math.max(apps, fonts));
      expect(b, key).toContain('FILEX_REQUIRE_WASM_FIXTURE: "1"');
      expect(needsOf(b), key).toContain('build');
      expect(b, `${key} runs the binary the build job made`).toContain('name: e2e-build');
      // An artifact keeps neither the bit nor the time, and the specs refuse
      // an echo.wasm older than the sources beside it.
      expect(b).toContain('chmod +x bin/filex');
      expect(b).toContain('touch backend/internal/wasmplugin/testdata/echo/echo.wasm');
    }
    const build = job(ci, 'build');
    expect(build).toContain('pnpm run build:all');
    expect(build).toContain('bash scripts/build-wasm-fixture.sh');
    expect(build).toContain('node scripts/check-embed.mjs --binary bin/filex');
    // BROWSER_BUILD, the list CircleCI's workspace is held to as well:
    // packages/core/dist rides along, 173 builds a real .fxe with the
    // product's own library (v0.53.0's first full matrix: "Cannot find module
    // packages/core/dist/filex-core.js" in Playwright chromium 2/4).
    const carried = /name: e2e-build\n\s+path: \|\n((?:\s+\S+\n)+?)\s+if-no-files-found:/.exec(build)?.[1];
    expect(carried, 'the build uploads e2e-build').toBeTruthy();
    expect(carried!.trim().split(/\n/).map((l) => l.trim())).toEqual(BROWSER_BUILD);
    // No second copy of the preparation: the GitHub-only scripts are gone, and
    // the workflow names no app of its own.
    for (const gone of ['ci-apps.sh', 'ci-fonts.sh']) expect(fs.existsSync(path.join(DIR!, 'scripts', gone)), gone).toBe(false);
    expect(Object.keys(APP_LOCATIONS).length).toBeGreaterThan(0);
    for (const spot of Object.values(APP_LOCATIONS) as Array<{ env: string; repo: string }>) {
      expect(ci, `ci.yml names ${spot.env}`).not.toContain(spot.env);
      expect(ci, `ci.yml names ${spot.repo}`).not.toContain(spot.repo);
    }
  });
});
