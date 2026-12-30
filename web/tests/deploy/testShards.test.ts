// The test shards (tasks #171, #180, #174): the browser suite split by Playwright's
// --shard, each part on a server of its own; the Go suite split by one list,
// scripts/test-shards.json, that the build host's chain, GitHub and CircleCI
// all read.
//
// ⚠ What these hold, and why each one matters:
//   - the parts of a split add up to the whole: a test in no part is a test
//     that stopped running with every runner green;
//   - a Go test file nobody listed still runs (in its package's rest unit),
//     and a package nobody listed still runs (in the package rest): a new
//     file or package must not need an edit of the list to be tested;
//   - two parts on one machine share no output directory: Playwright EMPTIES
//     its output directory when a run starts, so a second part would delete
//     the first one's traces mid-run;
//   - an option run.mjs cannot read stops the run (lib/args.mjs);
//   - no -race shard is estimated past RACE_BUDGET_MIN on the runner
//     scripts/test-times.json was measured on, with the tree as it is: the
//     longest -race shard is how long ci.yml's full run - the release's
//     land → green gate - takes.
//
// The real list is held to the real tree here without a Go toolchain (the
// package list is walked, the tests are read from the sources);
// `node scripts/test-shards.mjs check` asks `go list ./...` and
// `go test -list` themselves.
import { spawn, spawnSync } from 'node:child_process';
import { closeSync, mkdirSync, mkdtempSync, openSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { afterAll, describe, expect, it } from 'vitest';

import { unknownOptions, VALUE_OPTIONS } from '../../../e2e/lib/args.mjs';
import {
  artifactsDir,
  localSpecs,
  outputDir,
  parseListing,
  parseShard,
  shardFromArgv,
  shardLabel,
  shardPlaywrightArgs,
  verifyPartition,
} from '../../../e2e/lib/shard.mjs';
import {
  binPack,
  chainLines,
  estimateRace,
  fileWeigher,
  formatTimes,
  goTestArgs,
  goTestNames,
  isTestName,
  MAX_RUN_CHARS,
  measureJobs,
  measureTimes,
  scaleTimes,
  median,
  MODEL_TOLERANCE_MIN,
  modelAgainstJobs,
  modelMisfits,
  packageShardSeconds,
  packageTests,
  packageUnitSeconds,
  parseGoPackageTimes,
  parseGoTestTimes,
  planProfile,
  RACE_BUDGET_MIN,
  rebalanceUnits,
  runRegex,
  testsReport,
  unionReport,
  validateConfig,
  walkGoPackages,
} from '../../../scripts/lib/test-shards.mjs';

const REPO = path.resolve(__dirname, '../../..');
const E2E = path.join(REPO, 'e2e');
const read = (rel: string) => readFileSync(path.join(REPO, rel), 'utf8');
const CONFIG = JSON.parse(read('scripts/test-shards.json'));
const TIMES = JSON.parse(read('scripts/test-times.json'));
const BACKEND = path.join(REPO, CONFIG.module);

const scratch: string[] = [];
afterAll(() => {
  for (const d of scratch) rmSync(d, { recursive: true, force: true });
});

/** A throwaway Go module: { 'rel/path.go': 'source' }. */
function goTree(files: Record<string, string>): string {
  const dir = mkdtempSync(path.join(tmpdir(), 'filex-shards-'));
  scratch.push(dir);
  writeFileSync(path.join(dir, 'go.mod'), 'module example.com/m\n\ngo 1.25\n');
  for (const [rel, src] of Object.entries(files)) {
    mkdirSync(path.dirname(path.join(dir, rel)), { recursive: true });
    writeFileSync(path.join(dir, rel), src);
  }
  return dir;
}

const testFile = (pkg: string, ...names: string[]) =>
  [`package ${pkg}`, '', 'import "testing"', '', ...names.map((n) => `func ${n}(t *testing.T) {}`), ''].join('\n');

// ── e2e: --shard ────────────────────────────────────────────────────────────

describe('e2e/run.mjs --shard i/N', () => {
  it('reads i/N, 1-based, the way Playwright does', () => {
    expect(parseShard('1/1')).toEqual({ current: 1, total: 1 });
    expect(parseShard('2/4')).toEqual({ current: 2, total: 4 });
    expect(parseShard('4/4')).toEqual({ current: 4, total: 4 });
  });

  it('refuses a shard it cannot read, instead of running the whole suite', () => {
    for (const bad of ['0/4', '5/4', '4', 'a/b', '1/0', '1/65', '', '2/4/1', '-1/4']) {
      expect(() => parseShard(bad), bad).toThrow(/--shard/);
    }
  });

  it('takes --shard i/N and --shard=i/N, and refuses it empty or twice', () => {
    expect(shardFromArgv(['--binary', 'bin/filex'])).toBeNull();
    expect(shardFromArgv(['--shard', '2/4'])).toEqual({ current: 2, total: 4 });
    expect(shardFromArgv(['--keep', '--shard=3/4'])).toEqual({ current: 3, total: 4 });
    expect(() => shardFromArgv(['--shard'])).toThrow();
    expect(() => shardFromArgv(['--shard', '--keep'])).toThrow();
    expect(() => shardFromArgv(['--shard', '1/4', '--shard', '2/4'])).toThrow(/once/);
  });

  it('is an option run.mjs knows (an unknown one stops the run)', () => {
    expect(VALUE_OPTIONS).toContain('shard');
    expect(unknownOptions(['--shard', '2/4', '--binary', 'bin/filex'])).toEqual([]);
    expect(unknownOptions(['--shard=2/4'])).toEqual([]);
  });

  it('a part keeps its output and its server log apart from every other part', () => {
    const parts = [1, 2, 3, 4].map((current) => ({ current, total: 4 }));
    const outs = parts.map((s) => outputDir(E2E, s));
    const logs = parts.map((s) => artifactsDir(E2E, s));
    expect(new Set(outs).size).toBe(4);
    expect(new Set(logs).size).toBe(4);
    expect(shardLabel({ current: 2, total: 4 })).toBe('shard-2-of-4');
    // Under the directories CI already uploads, so nothing new to collect.
    for (const o of outs) expect(o.startsWith(path.join(E2E, 'test-results') + path.sep)).toBe(true);
    for (const l of logs) expect(l.startsWith(path.join(E2E, '.artifacts') + path.sep)).toBe(true);
  });

  it('without --shard nothing changes: the same directories, no extra Playwright argument', () => {
    expect(outputDir(E2E, null)).toBe(path.join(E2E, 'test-results'));
    expect(artifactsDir(E2E, null)).toBe(path.join(E2E, '.artifacts'));
    expect(shardPlaywrightArgs(E2E, null)).toEqual([]);
  });

  it('hands Playwright its own --shard and an output directory per part', () => {
    expect(shardPlaywrightArgs(E2E, { current: 2, total: 4 })).toEqual([
      '--shard=2/4',
      `--output=${path.join(E2E, 'test-results', 'shard-2-of-4')}`,
    ]);
  });

  it('run.mjs wires it: reads it, refuses it outside local, passes it on, keeps the log per part', () => {
    const src = read('e2e/run.mjs');
    expect(src).toContain("from './lib/shard.mjs'");
    expect(src).toMatch(/SHARD = shardFromArgv\(argv\.slice\(1\)\)/);
    expect(src).toMatch(/if \(SHARD && profile !== 'local'\)[\s\S]{0,200}process\.exit\(2\)/);
    expect(src).toContain('args.push(...shardPlaywrightArgs(E2E_DIR, SHARD))');
    expect(src).toContain('artifactsDir(E2E_DIR, SHARD)');
    // The spec list is the one e2e-check lists too.
    expect(src).toContain('localSpecs(E2E_DIR)');
    expect(read('scripts/test-shards.mjs')).toMatch(/import \{[^}]*localSpecs[^}]*\} from '\.\.\/e2e\/lib\/shard\.mjs'/);
  });

  it('run.mjs tries another port when a part loses its port, but never one --port named', () => {
    const src = read('e2e/run.mjs');
    expect(src).toMatch(/const attempts = fixed \? 1 : 3/);
    expect(src).toMatch(/if \(!\(err instanceof PortTaken\)\) throw err/);
    expect(src).toMatch(/BIND_FAILURE\.test\(serverLog\(\)\)[\s\S]{0,120}throw new PortTaken/);
  });

  it('lists the same specs run.mjs has always run: all but the deployment smoke, sorted', () => {
    const specs = localSpecs(E2E);
    expect(specs.length).toBeGreaterThan(50);
    expect(specs.some((f: string) => f.startsWith('90-deployment-smoke'))).toBe(false);
    expect([...specs].sort()).toEqual(specs);
  });
});

describe('e2e-check: do the parts add up to the whole?', () => {
  const listing = (...tests: string[]) =>
    ['Listing tests:', ...tests.map((t) => `  ${t}`), `Total: ${tests.length} ${tests.length === 1 ? 'test' : 'tests'} in 1 file`].join('\n');

  it('reads a `playwright test --list` listing', () => {
    const got = parseListing(listing('[chromium] › tests/00-smoke.spec.ts:3:1 › one', '[chromium] › tests/00-smoke.spec.ts:9:1 › two'));
    expect(got.total).toBe(2);
    expect(got.tests).toEqual(['[chromium] › tests/00-smoke.spec.ts:3:1 › one', '[chromium] › tests/00-smoke.spec.ts:9:1 › two']);
    expect(parseListing('Listing tests:\nTotal: 0 tests in 0 files\n')).toEqual({ tests: [], total: 0 });
  });

  const whole = Array.from({ length: 10 }, (_, i) => `t${i}`);

  it('a split where every test is in exactly one part is OK', () => {
    const v = verifyPartition(whole, [whole.slice(0, 3), whole.slice(3, 5), whole.slice(5, 8), whole.slice(8)]);
    expect(v.ok).toBe(true);
    expect(v.sum).toBe(10);
  });

  it('a test in no part is caught', () => {
    const v = verifyPartition(whole, [whole.slice(0, 3), whole.slice(4)]);
    expect(v.ok).toBe(false);
    expect(v.missing).toEqual(['t3']);
  });

  it('a test in two parts is caught, even when the sum would hide a missing one', () => {
    const v = verifyPartition(whole, [whole.slice(0, 4), [...whole.slice(3, 9)]]);
    expect(v.ok).toBe(false);
    expect(v.twice).toEqual(['t3 (parts 1, 2)']);
    expect(v.missing).toEqual(['t9']);
  });

  it('a test that is in a part and not in the whole run is caught', () => {
    const v = verifyPartition(whole, [whole.slice(0, 5), [...whole.slice(5), 'stray']]);
    expect(v.ok).toBe(false);
    expect(v.extra).toEqual(['stray']);
  });
});

// ── Go: reading the tests ───────────────────────────────────────────────────

describe('Go test names, as go test sees them', () => {
  it("follows Go's rule: Test, Example, Fuzz, then nothing or not a lower-case letter", () => {
    for (const ok of ['Test', 'TestX', 'Test_x', 'Test2', 'Example', 'ExampleFoo', 'Example_suffix', 'FuzzParse']) {
      expect(isTestName(ok), ok).toBe(true);
    }
    for (const no of ['Testable', 'Exampled', 'Fuzzy', 'testX', 'Helper', 'BenchmarkX']) {
      expect(isTestName(no), no).toBe(false);
    }
  });

  it('reads top-level tests only: no TestMain, no method, nothing inside a string or a comment', () => {
    const src = [
      'package x',
      '',
      'import "testing"',
      '',
      'func TestMain(m *testing.M) { m.Run() }',
      'func TestOne(t *testing.T) {}',
      'func Test_two(t *testing.T) {}',
      'func Testable() bool { return true }',
      'func (s *suite) TestMethod(t *testing.T) {}',
      'func ExampleOne() {}',
      'func FuzzOne(f *testing.F) {}',
      '// func TestInAComment(t *testing.T) {}',
      '/*',
      'func TestInABlock(t *testing.T) {}',
      '*/',
      'const prog = `package main',
      'func TestInARawString(t *testing.T) {}',
      '`',
      'var s = "func TestInAString(t *testing.T) {}"',
      'func testHelper(t *testing.T) {}',
      '',
    ].join('\n');
    expect(goTestNames(src)).toEqual(['TestOne', 'Test_two', 'ExampleOne', 'FuzzOne']);
  });

  it('reads CRLF sources the same', () => {
    expect(goTestNames(testFile('x', 'TestA', 'TestB').replace(/\n/g, '\r\n'))).toEqual(['TestA', 'TestB']);
  });

  it('names tests exactly: a -run group never takes a test whose name merely starts the same', () => {
    const re = new RegExp(runRegex(['TestA', 'TestB']));
    expect(re.test('TestA')).toBe(true);
    expect(re.test('TestB')).toBe(true);
    expect(re.test('TestAB')).toBe(false);
    expect(re.test('XTestA')).toBe(false);
    expect(runRegex([])).toBe('');
  });
});

// ── Go: the real list against the real tree ─────────────────────────────────

describe('scripts/test-shards.json, held to the tree', () => {
  const goPackages = walkGoPackages(BACKEND);
  const sharded = Object.keys(CONFIG.units);
  const parsed = new Map(sharded.map((pkg) => [pkg, packageTests(BACKEND, pkg)]));

  it('has a sound shape', () => {
    expect(validateConfig(CONFIG)).toEqual([]);
  });

  it('cuts the two packages that outrun every other one', () => {
    expect(sharded.sort()).toEqual(['./internal/api/handlers', './internal/wasmplugin']);
    expect(goPackages.length).toBeGreaterThan(100);
  });

  it('names no test file that is not on disk (a rename moves its tests to the rest, unbalanced)', () => {
    for (const profile of Object.keys(CONFIG.profiles)) {
      const plan = planProfile(CONFIG, profile, { backendDir: BACKEND });
      expect(Object.fromEntries(plan.notes.stale), profile).toEqual({});
    }
  });

  for (const profile of Object.keys(CONFIG.profiles)) {
    describe(`profile ${profile}`, () => {
      const plan = planProfile(CONFIG, profile, { backendDir: BACKEND });

      it('runs every package exactly once, and none that does not exist', () => {
        expect(unionReport(plan, goPackages)).toEqual({ missing: [], extra: [], twice: [] });
      });

      it('runs every test of a cut package in exactly one shard, and no shard runs nothing', () => {
        const r = testsReport(plan, parsed);
        expect(r).toEqual({ unrun: [], twice: [], empty: [], tooLong: [] });
        for (const pkg of sharded) {
          const all = new Set([...parsed.get(pkg)!.values()].flat());
          const ran = plan.shards.filter((s: { run: string; packages: string[]; tests: number }) => s.run && s.packages[0] === pkg).reduce((n: number, s: { tests: number }) => n + s.tests, 0);
          expect(ran, pkg).toBe(all.size);
        }
      });

      it('keeps every -run regex short enough to pass as one argument', () => {
        for (const s of plan.shards) expect(s.run.length, s.name).toBeLessThanOrEqual(MAX_RUN_CHARS);
      });

      it("prints lines scripts/chain's lists can read: a regex names exactly one package", () => {
        for (const line of chainLines(plan)) {
          const [name, run, ...pkgs] = line.split(' ');
          expect(name).toMatch(/^[a-z0-9][a-z0-9-]*$/);
          if (run !== '-') {
            expect(pkgs, name).toHaveLength(1);
            expect(pkgs[0]).not.toContain('...');
          }
        }
      });
    });
  }
});

// ── Go: the rest units, on a tree of our own ────────────────────────────────

describe('the list through a pipe', () => {
  // ⚠ The reader has to be slow and the pipe a shell's own: a reader that keeps
  // up, or the socket Node gives its children, can hide a cut list.
  const piped = (command: string) =>
    new Promise<string>((done, fail) => {
      const child = spawn(command, { cwd: REPO, shell: process.platform === 'win32' ? true : 'bash', stdio: ['ignore', 'pipe', 'ignore'], windowsHide: true });
      const got: Buffer[] = [];
      child.stdout.on('data', (b: Buffer) => got.push(b));
      child.on('error', fail);
      child.on('close', () => done(Buffer.concat(got).toString('utf8')));
    });

  it.each(['go', 'race'])('%s: a slow reader gets every byte a file gets', async (profile) => {
    const dir = mkdtempSync(path.join(tmpdir(), 'shards-pipe-'));
    try {
      const args = ['scripts/test-shards.mjs', 'go', '--profile', profile, '--format', 'chain'];
      const file = path.join(dir, 'list.txt');
      const fd = openSync(file, 'w');
      const r = spawnSync(process.execPath, args, { cwd: REPO, stdio: ['ignore', fd, 'ignore'] });
      closeSync(fd);
      expect(r.status).toBe(0);
      const whole = readFileSync(file, 'utf8');
      expect(whole.length, 'the list has to outgrow a pipe for this test to say anything').toBeGreaterThan(65_536);
      const reader = path.join(dir, 'slow.mjs');
      writeFileSync(reader, 'setTimeout(() => process.stdin.pipe(process.stdout), 1500);\n');
      const got = await piped(`"${process.execPath}" ${args.join(' ')} | "${process.execPath}" "${reader}"`);
      expect(got.length).toBe(whole.length);
      expect(got).toBe(whole);
      expect(whole).toMatch(/\n# end: \d+ jobs\n$/);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  }, 60_000);
});

describe('a new test file, a new package: they run without an edit of the list', () => {
  const tree = () =>
    goTree({
      'internal/big/a_test.go': testFile('big', 'TestA1', 'TestA2'),
      'internal/big/b_test.go': testFile('big', 'TestB1'),
      'internal/big/c_test.go': testFile('big', 'TestNewInAnUnlistedFile'),
      'internal/big/big.go': 'package big\n',
      'internal/db/db.go': 'package db\n',
      'internal/fresh/fresh.go': 'package fresh\n',
      'cmd/x/main.go': 'package main\n',
    });
  const cfg = {
    module: '.',
    units: {
      './internal/big': [
        { name: 'big-1', files: ['a_test.go'] },
        { name: 'big-2', rest: true, files: ['b_test.go'] },
      ],
    },
    packages: [
      { name: 'db', packages: ['./internal/db'] },
      { name: 'rest', rest: true },
    ],
    profiles: {
      race: [
        { name: 'big-1', units: ['big-1'] },
        { name: 'big-2', units: ['big-2'] },
        { name: 'db', units: ['db'] },
        { name: 'rest', units: ['rest'] },
      ],
    },
  };

  it('a test file no unit lists runs in the rest unit of its package', () => {
    const dir = tree();
    const plan = planProfile(cfg, 'race', { backendDir: dir });
    const rest = plan.shards.find((s: { name: string }) => s.name === 'big-2');
    expect(rest.files).toEqual(['b_test.go', 'c_test.go']);
    expect(new RegExp(rest.run).test('TestNewInAnUnlistedFile')).toBe(true);
    expect(Object.fromEntries(plan.notes.unplaced)).toEqual({ './internal/big': ['c_test.go'] });
    expect(testsReport(plan, new Map([['./internal/big', packageTests(dir, './internal/big')]])).unrun).toEqual([]);
  });

  it('a package no unit names runs in the package rest', () => {
    const dir = tree();
    const plan = planProfile(cfg, 'race', { backendDir: dir });
    const rest = plan.shards.find((s: { name: string }) => s.name === 'rest');
    expect(rest.packages).toEqual(['./...']);
    expect(rest.exclude).toEqual(['./internal/big', './internal/db']);
    const goPackages = walkGoPackages(dir);
    expect(goPackages).toEqual(['./cmd/x', './internal/big', './internal/db', './internal/fresh']);
    expect(goTestArgs(rest, goPackages)).toEqual(['./cmd/x', './internal/fresh']);
    expect(unionReport(plan, goPackages)).toEqual({ missing: [], extra: [], twice: [] });
  });

  it('a cut shard hands go test its -run and its one package', () => {
    const dir = tree();
    const plan = planProfile(cfg, 'race', { backendDir: dir });
    const one = plan.shards.find((s: { name: string }) => s.name === 'big-1');
    expect(goTestArgs(one, [])).toEqual(['-run', '^(TestA1|TestA2)$', './internal/big']);
    expect(chainLines({ shards: [one] })).toEqual(['big-1 ^(TestA1|TestA2)$ ./internal/big']);
    const rest = plan.shards.find((s: { name: string }) => s.name === 'rest');
    expect(chainLines({ shards: [rest] })).toEqual(['rest - ./... !./internal/big !./internal/db']);
  });

  it('a name the list gives that the tree does not have is reported, not run blind', () => {
    const dir = tree();
    const stale = { ...cfg, units: { './internal/big': [{ name: 'big-1', files: ['a_test.go', 'gone_test.go'] }, { name: 'big-2', rest: true, files: ['b_test.go'] }] } };
    const plan = planProfile(stale, 'race', { backendDir: dir });
    expect(Object.fromEntries(plan.notes.stale)).toEqual({ './internal/big': ['gone_test.go'] });
  });
});

describe('the checks are red when the list and the tree disagree', () => {
  const shard = (name: string, packages: string[], extra: Record<string, unknown> = {}) => ({ name, units: [name], packages, exclude: [], run: '', ...extra });

  it('a package in no shard, a package go list does not know, a package run twice', () => {
    const plan = { shards: [shard('a', ['./a']), shard('c', ['./c']), shard('a2', ['./a'])] };
    expect(unionReport(plan, ['./a', './b'])).toEqual({ missing: ['./b'], extra: ['./c'], twice: ['./a (a, a2)'] });
  });

  it('a cut package that a package shard runs whole as well', () => {
    const plan = { shards: [shard('big-1', ['./big'], { run: '^(TestA)$' }), shard('rest', ['./...'])] };
    expect(unionReport(plan, ['./big', './x']).twice).toEqual(['./big (rest, its units)']);
  });

  it('a test the compiler knows and no shard names (go test -list against the sources)', () => {
    const plan = { shards: [shard('big-1', ['./big'], { run: '^(TestA)$' })] };
    const parsed = new Map([['./big', new Map([['a_test.go', ['TestA']]])]]);
    const authoritative = new Map([['./big', ['TestA', 'TestDeclaredSomeOtherWay']]]);
    expect(testsReport(plan, parsed, authoritative).unrun).toEqual(['./big TestDeclaredSomeOtherWay']);
  });

  it('a test in two shards, a shard that runs nothing, a regex too long to pass', () => {
    const long = `^(${Array.from({ length: 5000 }, (_, i) => `TestAVeryLongNameNumber${i}`).join('|')})$`;
    const plan = {
      shards: [
        shard('one', ['./big'], { run: '^(TestA|TestB)$' }),
        shard('two', ['./big'], { run: '^(TestB)$' }),
        shard('none', ['./big'], { run: '^()$' }),
        shard('long', ['./other'], { run: long }),
      ],
    };
    const r = testsReport(plan, new Map());
    expect(r.twice).toEqual(['./big TestB (one, two)']);
    expect(r.empty).toEqual(['none']);
    expect(r.tooLong).toEqual([`long (${long.length} characters)`]);
  });

  it("the list's own shape: two rests, a file in two units, a unit no profile runs, a shard mixing kinds", () => {
    const bad = {
      module: 'backend',
      units: {
        './internal/big': [
          { name: 'big-1', rest: true, files: ['a_test.go'] },
          { name: 'big-2', rest: true, files: ['a_test.go'] },
        ],
      },
      packages: [{ name: 'db', packages: ['./internal/db', './internal/big'] }],
      profiles: { race: [{ name: 'mixed', units: ['big-1', 'db'] }] },
    };
    const errors = validateConfig(bad).join('\n');
    expect(errors).toMatch(/units \.\/internal\/big: exactly one unit is the rest/);
    expect(errors).toMatch(/a_test\.go is in big-1 and big-2/);
    expect(errors).toMatch(/packages: exactly one unit is the rest/);
    expect(errors).toMatch(/\.\/internal\/big is a sharded package/);
    expect(errors).toMatch(/the unit big-2 runs in no shard/);
    expect(errors).toMatch(/mixed: a shard runs the units of ONE sharded package/);
  });
});

// ── Go: timings and rebalancing ─────────────────────────────────────────────

describe('rebalance: from the times a run measured', () => {
  it('reads -v and -json output, top-level tests only, the longest time when seen twice', () => {
    const v = ['=== RUN   TestA', '--- PASS: TestA (1.50s)', '    --- PASS: TestA/sub (1.00s)', '--- FAIL: TestB (0.25s)', '--- PASS: TestA (2.00s)'].join('\n');
    expect(Object.fromEntries(parseGoTestTimes(v))).toEqual({ TestA: 2, TestB: 0.25 });
    const json = [
      '{"Action":"pass","Package":"m/internal/api/handlers","Test":"TestC","Elapsed":3.5}',
      '{"Action":"pass","Package":"m/internal/api/handlers","Test":"TestC/sub","Elapsed":3}',
      '{"Action":"pass","Package":"m/internal/other","Test":"TestD","Elapsed":9}',
      '{"Action":"output","Package":"m/internal/api/handlers","Test":"TestC","Output":"x"}',
      '{"Action":"pass","Package":"m/internal/api/handlers","Elapsed":12}',
    ].join('\n');
    expect(Object.fromEntries(parseGoTestTimes(json, 'internal/api/handlers'))).toEqual({ TestC: 3.5 });
  });

  it('packs heaviest first into the lightest bin, the same way every time', () => {
    const items = [
      { key: 'a', weight: 5 },
      { key: 'b', weight: 4 },
      { key: 'c', weight: 3 },
      { key: 'd', weight: 3 },
      { key: 'e', weight: 1 },
    ];
    const bins = binPack(items, 2);
    expect(bins.map((b: { total: number }) => b.total).sort()).toEqual([8, 8]);
    expect(binPack(items, 2)).toEqual(bins);
  });

  it('places every file on disk, drops stale names, keeps the units and the rest', () => {
    const dir = goTree({
      'internal/big/a_test.go': testFile('big', 'TestA'),
      'internal/big/b_test.go': testFile('big', 'TestB'),
      'internal/big/c_test.go': testFile('big', 'TestC'),
      'internal/big/d_test.go': testFile('big', 'TestD'),
    });
    const cfg = {
      units: {
        './internal/big': [
          { name: 'big-1', files: ['a_test.go', 'gone_test.go'] },
          { name: 'big-2', rest: true, files: ['b_test.go'] },
        ],
      },
    };
    const weights = new Map([
      ['TestA', 10],
      ['TestB', 9],
      ['TestC', 2],
    ]);
    const { units, totals } = rebalanceUnits(cfg, './internal/big', { backendDir: dir, weights });
    expect(units.map((u: { name: string }) => u.name)).toEqual(['big-1', 'big-2']);
    expect(units[1].rest).toBe(true);
    expect(units.flatMap((u: { files: string[] }) => u.files).sort()).toEqual(['a_test.go', 'b_test.go', 'c_test.go', 'd_test.go']);
    // TestD has no time: it counts as the median (9), so 10+2 | 9+9.
    expect(totals).toEqual([18, 12]);
  });
});

// ── Go: measured times and the -race budget (#174) ──────────────────────────
//
// ⚠ 0.53's split was an estimate nobody re-cut: by 0.55 the handlers' rest
// unit had taken every new test file (244 → 437 tests), ran 57 minutes on
// GitHub, and held ci.yml's full run - the release's land → green gate - to
// 58-75 minutes against 50. These hold the measured times, the split cut from
// them, and an estimate that turns red while the tree outgrows the split.

const TAB = String.fromCharCode(9);

describe('times: what a run measured, per test file and per package', () => {
  const tree = () =>
    goTree({
      'internal/big/a_test.go': testFile('big', 'TestA1', 'TestA2'),
      'internal/big/b_test.go': testFile('big', 'TestB1'),
      'internal/big/c_test.go': testFile('big', 'TestC1', 'TestCNew'),
      'internal/big/big.go': 'package big\n',
      'internal/db/db.go': 'package db\n',
      'internal/io/io.go': 'package io\n',
      'internal/none/none.go': 'package none\n',
    });
  const cfg = {
    module: '.',
    units: {
      './internal/big': [
        { name: 'big-1', files: ['a_test.go'] },
        { name: 'big-2', rest: true, files: ['b_test.go'] },
      ],
    },
    packages: [
      { name: 'db', packages: ['./internal/db'] },
      { name: 'rest', rest: true },
    ],
    profiles: {
      race: [
        { name: 'big-1', units: ['big-1'] },
        { name: 'big-2', units: ['big-2'] },
        { name: 'db', units: ['db'] },
        { name: 'rest', units: ['rest'] },
      ],
    },
  };
  const pass = (name: string, secs: number) => `--- PASS: ${name} (${secs.toFixed(2)}s)`;
  const ok = (pkg: string, secs: number, module = 'example.com/m') => `ok  ${TAB}${module}/${pkg}${TAB}${secs.toFixed(3)}s`;

  it('reads the package lines: ok, FAIL, no test files as 0, and -json', () => {
    const text = [
      ok('internal/db', 12.5),
      `FAIL${TAB}example.com/m/internal/io${TAB}3.250s`,
      `?   ${TAB}example.com/m/internal/none${TAB}[no test files]`,
      `ok  ${TAB}example.com/m/internal/db${TAB}(cached)`,
      'ok  elsewhere.org/x/y 9.000s',
      JSON.stringify({ Action: 'pass', Package: 'example.com/m/cmd/x', Elapsed: 4.5 }),
      JSON.stringify({ Action: 'pass', Package: 'example.com/m/cmd/x', Test: 'TestX', Elapsed: 4 }),
    ].join('\n');
    expect(Object.fromEntries(parseGoPackageTimes(text, 'example.com/m'))).toEqual({ './internal/db': 12.5, './internal/io': 3.25, './internal/none': 0, './cmd/x': 4.5 });
  });

  it("reads the public repository's logs too: its module path is this one's, renamed by the export", () => {
    const text = [ok('internal/db', 7, 'github.com/brf-tech/filex/backend'), ok('', 1, 'github.com/brf-tech/filex/backend').replace(`backend/${TAB}`, `backend${TAB}`)].join('\n');
    expect(Object.fromEntries(parseGoPackageTimes(text, 'gitlab.example/brftech/filemanager/backend'))).toEqual({ './internal/db': 7, '.': 1 });
  });

  it("gives a cut shard's tests to its package, the median of the runs, and every other package its own time", () => {
    const dir = tree();
    const run = (a1: number, rest: number) => [
      { name: `big-1`, text: [pass('TestA1', a1), pass('TestA2', 2), ok('internal/big', a1 + 2)].join('\n') },
      { name: `big-2`, text: [pass('TestB1', 5), pass('TestC1', 1), pass('TestGone', 3), ok('internal/big', 9)].join('\n') },
      // A package log names tests of many packages: none of them is big's.
      { name: 'rest', text: [pass('TestA1', 999), ok('internal/db', rest), ok('internal/io', 2)].join('\n') },
    ];
    const got = measureTimes(cfg, { backendDir: dir, logs: [...run(10, 30), ...run(20, 40), ...run(60, 50)] });
    expect(got.files).toEqual({ './internal/big': { 'a_test.go': [22, 2], 'b_test.go': [5, 1], 'c_test.go': [1, 1] } });
    expect(got.packages).toEqual({ './internal/db': 40, './internal/io': 2 });
    expect(got.unknownTests).toEqual({ './internal/big': ['TestGone'] });
    expect(got.skipped).toEqual([]);
  });

  it("takes a log with no package line (the chain's prebuilt binaries) only for the --package it is given", () => {
    const dir = tree();
    const logs = [{ name: 'race-big-1/race.out', text: [pass('TestA1', 4), 'PASS'].join('\n') }];
    expect(measureTimes(cfg, { backendDir: dir, logs }).skipped).toEqual(['race-big-1/race.out']);
    expect(measureTimes(cfg, { backendDir: dir, logs, pkg: './internal/big' }).files['./internal/big']).toEqual({ 'a_test.go': [4, 1] });
    expect(() => measureTimes(cfg, { backendDir: dir, logs, pkg: './internal/db' })).toThrow(/not a cut package/);
  });

  it('weighs a test the times do not know at its package mean, and a package they do not know at the median one', () => {
    const dir = tree();
    const times = { model: { setup_min: 2, package_slots: 4, package_build_s: 0 }, files: { './internal/big': { 'a_test.go': [20, 2], 'b_test.go': [4, 1], 'c_test.go': [6, 1] } }, packages: { './internal/db': 60, './internal/none': 0 } };
    const w = fileWeigher(times, './internal/big', packageTests(dir, './internal/big'));
    // 30 s over 4 tests: TestCNew, which no run measured, weighs 7.5.
    expect([w('a_test.go'), w('b_test.go'), w('c_test.go'), w('gone_test.go')]).toEqual([20, 4, 13.5, 0]);
    // internal/io is unknown: the median of the measured packages with tests (60).
    const units = packageUnitSeconds(cfg, times, walkGoPackages(dir));
    expect(Object.fromEntries(units)).toEqual({ db: 60, rest: 60 });
    const est = estimateRace(cfg, times, { backendDir: dir, goPackages: walkGoPackages(dir) });
    expect(est.map((e: { name: string; minutes: number }) => [e.name, e.minutes])).toEqual([
      ['big-1', 2.3],
      ['big-2', 2.3],
      ['db', 3],
      ['rest', 3],
    ]);
    // The model a package shard was estimated by before #401 is refused, not half read.
    expect(() => estimateRace(cfg, { ...times, model: { setup_min: 2, package_parallel: 3.2 } }, { backendDir: dir, goPackages: walkGoPackages(dir) })).toThrow(/package_slots/);
  });

  it('stretches a cut shard by cut_factor, never a package shard, and refuses one under 1 (#601)', () => {
    // What runs between two tests is in no test's time, so a cut job ran 2.1
    // minutes over its tests at 31 minutes of them and up to 3.0 at 42: one
    // setup_min fits both ends only with a factor on the tests' minutes.
    const dir = tree();
    const model = { setup_min: 2, package_slots: 4, package_build_s: 0 };
    const times = { model, files: { './internal/big': { 'a_test.go': [600, 2], 'b_test.go': [600, 1], 'c_test.go': [0, 1] } }, packages: { './internal/db': 600, './internal/io': 600, './internal/none': 0 } };
    const minutes = (m: Record<string, number>) =>
      Object.fromEntries(estimateRace(cfg, { ...times, model: m }, { backendDir: dir, goPackages: walkGoPackages(dir) }).map((e: { name: string; minutes: number }) => [e.name, e.minutes]));
    const plain = minutes(model);
    expect(plain['big-1']).toBe(12);
    expect(minutes({ ...model, cut_factor: 1 })).toEqual(plain);
    const stretched = minutes({ ...model, cut_factor: 1.1 });
    expect(stretched['big-1']).toBe(13);
    expect([stretched.db, stretched.rest]).toEqual([plain.db, plain.rest]);
    const jobs = { 'big-1': { runs: [[13, 10]] }, rest: { packages: ['./a'], runs: [[12, [600]]] } };
    expect(modelAgainstJobs({ model: { ...model, cut_factor: 1.1 }, jobs, files: {}, packages: {} }).map((r: { estimated: number }) => r.estimated)).toEqual([13, 12]);
    expect(() => minutes({ ...model, cut_factor: 0.9 })).toThrow(/cut_factor/);
  });

  it("schedules a package shard's packages as go test does: -p at a time, in the order given, so the last long one decides (#401)", () => {
    // ⚠ db-io's packages add up to 101 minutes; a fixed parallelism of 3.2
    // put the job at 34.0 while it ran 35.8-36.9 in every run of the source.
    // cmd/go starts the packages by their place on the command line: db-io's
    // internal/sync sorts last, started once its three 18-minute packages had
    // the other slots, and ended alone (task #401).
    const secs: Record<string, number> = { './a': 10, './b': 10, './c': 100, './none': 0 };
    const weigh = (p: string) => secs[p];
    const slots = (n: number, build = 0) => ({ setup_min: 0, package_slots: n, package_build_s: build });
    expect(packageShardSeconds(['./a', './b', './c', './none'], weigh, slots(2))).toBe(110);
    expect(packageShardSeconds(['./c', './a', './b'], weigh, slots(2))).toBe(100);
    expect(packageShardSeconds(['./a', './b', './c'], weigh, slots(1))).toBe(120);
    // A package with tests holds its slot for its test binary too; one with none holds nothing.
    expect(packageShardSeconds(['./a', './b', './c', './none'], weigh, slots(2, 5))).toBe(120);
  });

  it('keeps what each -race job took beside what it ran, each run its own (#401)', () => {
    const dir = tree();
    const logs = [
      { name: 'race-big-1/a.out', shard: 'big-1', minutes: 3.04, text: [pass('TestA1', 30), pass('TestA2', 6), ok('internal/big', 36)].join('\n') },
      { name: 'race-big-1/b.out', shard: 'big-1', minutes: 4, text: [pass('TestA1', 60), pass('TestA2', 6), ok('internal/big', 66)].join('\n') },
      { name: 'race-rest/a.out', shard: 'rest', minutes: 5, text: [ok('internal/io', 120), ok('internal/db', 60), `?   ${TAB}example.com/m/internal/none${TAB}[no test files]`].join('\n') },
      { name: 'race-rest/b.out', shard: 'rest', minutes: 6, text: ok('internal/io', 150) },
      // No job list beside it: no minutes, left out.
      { name: 'race-db/a.out', shard: 'db', text: ok('internal/db', 60) },
    ];
    expect(measureJobs(cfg, { backendDir: dir, logs })).toEqual({
      'big-1': { runs: [[3, 0.6], [4, 1.1]] },
      rest: { packages: ['./internal/db', './internal/io'], runs: [[5, [60, 120]], [6, [0, 150]]] },
    });
  });

  it('holds the model to each measured run, and a job over the budget estimated under it is off however close (#401)', () => {
    const times = {
      model: { setup_min: 2, package_slots: 2, package_build_s: 0 },
      jobs: {
        'big-1': { runs: [[32.1, 30], [40, 36]] },
        rest: { packages: ['./a', './b', './c'], runs: [[3.9, [6, 6, 60]]] },
        'big-2': { runs: [[35.4, 32.6]] },
        'big-3': { runs: [[36, 33.5]] },
      },
      files: {},
      packages: {},
    };
    const rows = modelAgainstJobs(times);
    expect(rows).toEqual([
      { job: 'big-1 (run 1)', measured: 32.1, estimated: 32 },
      { job: 'big-1 (run 2)', measured: 40, estimated: 38 },
      { job: 'rest (run 1)', measured: 3.9, estimated: 3.1 },
      { job: 'big-2 (run 1)', measured: 35.4, estimated: 34.6 },
      { job: 'big-3 (run 1)', measured: 36, estimated: 35.5 },
    ]);
    expect(MODEL_TOLERANCE_MIN).toBe(1);
    expect(modelMisfits(rows, 35).map((r: { job: string }) => r.job)).toEqual(['big-1 (run 2)', 'big-2 (run 1)']);
  });

  it("turns another machine's seconds into the runner's, and leaves the counts alone (times --scale)", () => {
    const got = { files: { './internal/big': { 'a_test.go': [20, 2] } }, packages: { './internal/db': 10.1 }, logs: 2, skipped: [], unknownTests: {} };
    expect(scaleTimes(got, 1.5)).toEqual({ ...got, files: { './internal/big': { 'a_test.go': [30, 2] } }, packages: { './internal/db': 15.2 } });
  });

  it('rebalance cuts the units from the times: every file placed, the rest the lightest', () => {
    const dir = tree();
    const times = { files: { './internal/big': { 'a_test.go': [20, 2], 'b_test.go': [4, 1], 'c_test.go': [6, 1] } }, packages: {} };
    const fileWeight = fileWeigher(times, './internal/big', packageTests(dir, './internal/big'));
    const { units, totals } = rebalanceUnits(cfg, './internal/big', { backendDir: dir, fileWeight });
    expect(units.map((u: { files: string[] }) => u.files)).toEqual([['a_test.go'], ['b_test.go', 'c_test.go']]);
    expect(units[1].rest).toBe(true);
    expect(totals).toEqual([20, 17.5]);
  });

  it('writes the times one line a job and a file, and reads back what it wrote', () => {
    const times = {
      $comment: ['x'],
      source: 'runs 1, 2',
      model: { setup_min: 2.1, package_slots: 4, package_build_s: 2 },
      jobs: { 'big-1': { runs: [[3, 0.6]] }, rest: { packages: ['./internal/db'], runs: [[5, [60]]] } },
      files: { './internal/big': { 'a_test.go': [20.5, 2] } },
      packages: { './internal/db': 40 },
    };
    const text = formatTimes(times);
    expect(JSON.parse(text)).toEqual(times);
    expect(text).toContain('\n    "big-1": {"runs":[[3,0.6]]},\n    "rest": {"packages":["./internal/db"],"runs":[[5,[60]]]}\n  },');
    expect(text).toContain('\n      "a_test.go": [20.5,2]');
    expect(text).toContain('\n    "./internal/db": 40\n');
    expect(median([3, 1, 2])).toBe(2);
    expect(median([4, 1, 2, 3])).toBe(2.5);
  });
});

describe('scripts/test-times.json and the -race shards cut from it (#174)', () => {
  const goPackages = walkGoPackages(BACKEND);
  const estimate = estimateRace(CONFIG, TIMES, { backendDir: BACKEND, goPackages });

  it('holds what GitHub measured: every cut package, the other packages, the model, and where it came from', () => {
    expect(Object.keys(TIMES.files).sort()).toEqual(Object.keys(CONFIG.units).sort());
    for (const [pkg, files] of Object.entries(TIMES.files as Record<string, Record<string, [number, number]>>)) {
      expect(Object.keys(files).length, pkg).toBeGreaterThan(10);
      for (const [file, [secs, n]] of Object.entries(files)) {
        expect(file.endsWith('_test.go'), file).toBe(true);
        expect(secs >= 0 && Number.isInteger(n) && n > 0, `${pkg} ${file}`).toBe(true);
      }
    }
    expect(Object.keys(TIMES.packages).length).toBeGreaterThan(100);
    expect(TIMES.model.setup_min).toBeGreaterThan(0);
    expect(Number.isInteger(TIMES.model.package_slots) && TIMES.model.package_slots > 1).toBe(true);
    expect(TIMES.model.package_build_s).toBeGreaterThanOrEqual(0);
    expect(TIMES.model.cut_factor).toBeGreaterThanOrEqual(1);
    expect(TIMES.source).toMatch(/GitHub/);
    expect(read('scripts/test-times.json')).toBe(formatTimes(TIMES));
  });

  it(`holds the model to the jobs it was measured on: within MODEL_TOLERANCE_MIN of each run, and over ${RACE_BUDGET_MIN} wherever a job was (#401)`, () => {
    // ⚠ The budget below is only as good as the model: with a fixed
    // parallelism of 3.2 every package shard was "measured", and db-io was
    // estimated at 34.0 while each of its jobs ran 35.8-36.9 minutes - over the
    // budget, and green here. Now each run of the source is estimated from its
    // own times (one runner was 50% slower than the next) against the minutes
    // GitHub gave the job: a model that is off, or that puts a job that was
    // over the budget under it, is red until test-times.json's model is set
    // from the runs again (docs/CONTRIBUTING.md, Testing -> Shards).
    const jobs = Object.values(TIMES.jobs as Record<string, { packages?: string[]; runs: Array<[number, number | number[]]> }>);
    expect(jobs.filter((j) => j.packages).length, 'package shards measured').toBeGreaterThan(0);
    expect(jobs.filter((j) => !j.packages).length, 'cut shards measured').toBeGreaterThan(0);
    for (const j of jobs) {
      expect(j.runs.length).toBeGreaterThan(0);
      for (const [minutes, own] of j.runs) {
        expect(minutes).toBeGreaterThan(0);
        if (j.packages) expect((own as number[]).length).toBe(j.packages.length);
      }
    }
    const rows = modelAgainstJobs(TIMES);
    const off = modelMisfits(rows, RACE_BUDGET_MIN).map((r: { job: string; measured: number; estimated: number }) => `${r.job}: ran ${r.measured}, estimated ${r.estimated}`);
    expect(off, 'node scripts/test-shards.mjs estimate prints the model against every measured job').toEqual([]);
  });

  it(`estimates no -race shard above ${RACE_BUDGET_MIN} minutes (RACE_BUDGET_MIN) with the tree as it is`, () => {
    expect(estimate.map((e: { name: string }) => e.name)).toEqual(CONFIG.profiles.race.map((s: { name: string }) => s.name));
    const over = estimate.filter((e: { minutes: number }) => e.minutes > RACE_BUDGET_MIN).map((e: { name: string; minutes: number }) => `${e.name} ${e.minutes} min`);
    expect(over, 'node scripts/test-shards.mjs rebalance --write (a cut package), or move a package between package units: docs/CONTRIBUTING.md, Testing → Shards').toEqual([]);
  });

  it("gives every unit the weight the times give it: the chain's minutes come from weight_s", () => {
    const pkgSecs = packageUnitSeconds(CONFIG, TIMES, goPackages);
    for (const u of CONFIG.packages) expect(Math.abs(u.weight_s - pkgSecs.get(u.name)!), u.name).toBeLessThanOrEqual(Math.max(60, pkgSecs.get(u.name)! * 0.25));
    for (const [pkg, units] of Object.entries(CONFIG.units as Record<string, Array<{ name: string; files: string[]; weight_s: number }>>)) {
      const w = fileWeigher(TIMES, pkg, packageTests(BACKEND, pkg));
      for (const u of units) {
        const secs = u.files.reduce((n, f) => n + w(f), 0);
        expect(u.weight_s, u.name).toBeGreaterThan(0);
        expect(Math.abs(u.weight_s - secs), u.name).toBeLessThanOrEqual(Math.max(60, secs * 0.25));
      }
    }
  });

  it("counts GitHub's Go jobs: 19 -race shards and 7 plain ones, a job more only where the times ask for it (#401, #601)", () => {
    // ⚠ A job more is a runner fewer for the rest of the run: the
    // organisation runs 20 jobs at once, shared with every BRF-Tech
    // repository, and a full run has more than twice that many. #401 paid for
    // its -race job more with a plain one fewer (22 in all). #601 could not:
    // measured again, nine of the fifteen -race shards were past the budget
    // (the longest at 43.8 minutes), and the plain jobs are short (a job
    // fewer saves its setup, about two minutes). It added four -race jobs,
    // three for the handlers and one for wasmplugin: 14 runner minutes more on
    // a full run of about 885, the last -race job done ten minutes sooner, and
    // the run's end within two minutes of where it was (docs/CONTRIBUTING.md,
    // Testing -> Shards). CircleCI runs the go profile on one copy per shard:
    // still seven.
    expect([CONFIG.profiles.race.length, CONFIG.profiles.go.length]).toEqual([19, 7]);
    const handlers = (profile: string) =>
      CONFIG.profiles[profile].filter((s: { units: string[] }) => s.units.every((u: string) => /^handlers-\d+$/.test(u)));
    expect(handlers('race').map((s: { units: string[] }) => s.units.length)).toEqual(Array(CONFIG.units['./internal/api/handlers'].length).fill(1));
    expect(handlers('go').map((s: { units: string[] }) => s.units.length)).toEqual([4, 4, 4]);
  });
});
