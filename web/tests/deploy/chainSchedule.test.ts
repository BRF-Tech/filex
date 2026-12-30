// The test chain of scripts/chain/: what a profile runs, how it shares the
// build host's memory, and how long it is expected to take.
//
// ⚠ Why this exists (#170): through 0.52 the chain was a shell script written
// by hand for each release on the build host, every job one after another.
// 0.51's took 4 h 42 min - 115 of them four -race shards in a row, ~100 three
// browser engines in a row - and nobody could say in advance what a change of
// order would cost. The plan and the scheduler are pure now, so the budget
// and the three-hour bound are held here, against the minutes the host
// measured, before anyone spends an afternoon on a run.
//
// The Go and -race jobs are the shards of scripts/test-shards.json (#171),
// the list every runner takes its Go parts from: these tests hold the chain
// to that list, so a second list of the chain's own cannot come back.

import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

import {
  DS_EXTRAS,
  EXPECTED_MINUTES,
  EXTRAS,
  IO_HEAVY_JOBS,
  JOB_WEIGHTS,
  NIGHTLY_EXTRAS,
  SHARD_LISTS,
  SHARD_TIMING,
  WEIGHTS,
  argsEnv,
  argsShown,
  buildPlan,
  expectedMinutes,
  fastGates,
  ioOf,
  loadLists,
  nightlyExtras,
  parseE2eList,
  parseTestList,
  shardMinutes,
  shotsOnly,
  trackShare,
  trackWeight,
  weightOf,
} from '../../../scripts/chain/plan.mjs';
import { KIND, e2eRecordOf, jobImages, jobWarnings, parseArgs, parseEnvFile } from '../../../scripts/chain/run.mjs';
import { recordSettings } from '../../../e2e/helpers/record';
import { ioWaits, pickJobs, poolBudget, poolCeiling, readyJobs, simulate } from '../../../scripts/chain/schedule.mjs';
import { findBash } from '../../../scripts/release/engine.mjs';

const REPO = path.resolve(__dirname, '..', '..', '..');
const CHAIN = path.join(REPO, 'scripts', 'chain');
const lists = loadLists({}, { cwd: REPO });
const full = buildPlan({ profile: 'full', lists, src: REPO });
const names = (jobs: Array<{ name: string }>) => jobs.map((j) => j.name);
const shardList = JSON.parse(fs.readFileSync(path.join(REPO, 'scripts', 'test-shards.json'), 'utf8'));
const shardJobs = (profile: string) => shardList.profiles[profile].map((s: { name: string }) => s.name);

type Job = { name: string; weight: number; prio: number; needs: string[]; kind: string; io?: string };
const job = (name: string, weight: number, prio = 1, needs: string[] = []): Job => ({ name, weight, prio, needs, kind: 'race' });
const heavy = (name: string, weight: number, prio = 1): Job => ({ ...job(name, weight, prio), io: 'heavy' });

// memGb: what the build host gives a run, 9.75-10.25 GiB above the reserve
// on the nights of 0.56 (CHAIN_MEM_GB 10). ioMax: CHAIN_IO_HEAVY_MAX, 1 on the
// build host (#194). trackShares: the round's share while each line runs, as
// run.mjs budgetOf gives it.
function budgetOf(plan: ReturnType<typeof buildPlan>, memGb = 10, poolMax = 3, ioMax = 1) {
  return {
    memGb,
    trackGb: trackWeight(plan.track),
    trackShares: plan.track.map((_: unknown, i: number) => trackShare(plan.track, i)),
    dbGb: plan.pool.some((j: { db: boolean }) => j.db) ? WEIGHTS.db : 0,
    poolMax,
    ioMax,
  };
}

describe('the default lists', () => {
  it('take the Go and -race jobs from scripts/test-shards.json, and from nothing else', () => {
    expect(SHARD_LISTS.go).toBe('cmd:node scripts/test-shards.mjs go --profile go --format chain');
    expect(SHARD_LISTS.race).toBe('cmd:node scripts/test-shards.mjs go --profile race --format chain');
    expect(names(full.pool.filter((j: Job) => j.kind === 'go'))).toEqual(shardJobs('go').map((n: string) => `go-${n}`));
    expect(names(full.pool.filter((j: Job) => j.kind === 'race'))).toEqual(shardJobs('race').map((n: string) => `race-${n}`));
    // The chain's own Go lists (0.52's -race split by first letter, which left
    // Example and Fuzz functions in no shard, lesson #1119) are gone for good.
    expect(fs.existsSync(path.join(CHAIN, 'lists', 'race.txt'))).toBe(false);
    expect(fs.existsSync(path.join(CHAIN, 'lists', 'go.txt'))).toBe(false);
  });

  it('run the build, the gates, the shard check and the migrations next to the shards, and the same browser round', () => {
    const pool = names(full.pool);
    for (const n of ['build', 'web', 'docs', 'e2etsc', 'shards-check', 'migrate']) expect(pool).toContain(n);
    expect(full.pool.find((j: Job) => j.name === 'shards-check')).toMatchObject({ kind: 'shards-check', needs: ['build'] });
    expect(KIND['shards-check']).toMatchObject({ image: 'node', goroot: true, script: 'shards-check.sh' });
    expect(names(full.track)).toEqual(['e2e-cypress', 'e2e-chromium', 'e2e-firefox', 'e2e-webkit', 'e2e-nods', 'e2e-nopub', 'e2e-s3']);
    expect(full.track.filter((t: { ds: boolean }) => t.ds).map((t: { name: string }) => t.name)).toEqual(['e2e-chromium', 'e2e-firefox', 'e2e-webkit']);
  });

  it('build each sharded package once, and every shard of it waits for that build', () => {
    const builds = full.pool.filter((j: Job) => j.kind === 'race-build');
    expect(names(builds)).toEqual(['race-build-handlers', 'race-build-wasmplugin']);
    for (const shard of full.pool.filter((j: Job & { env: Record<string, string> }) => j.kind === 'race' && j.env.RUN)) {
      const b = builds.find((x: Job & { env: Record<string, string> }) => x.env.PKG === shard.env.PKGS);
      expect(shard.needs, shard.name).toEqual(['build', b.name]);
    }
  });

  it('queue a package -race shard that writes little with the cut shards, not before the -race builds (#174)', () => {
    const cut = full.pool.filter((j: Job & { env: Record<string, string> }) => j.kind === 'race' && j.env.BIN);
    const whole = full.pool.filter((j: Job & { env: Record<string, string> }) => j.kind === 'race' && !j.env.BIN);
    const builds = full.pool.filter((j: Job) => j.kind === 'race-build');
    for (const j of whole.filter((x: Job) => x.io === 'heavy')) expect(j.prio, j.name).toBe(40);
    const light = whole.filter((x: Job) => x.io !== 'heavy');
    expect(names(light)).toEqual(['race-auth']);
    for (const j of light) {
      expect(j.prio, j.name).toBeGreaterThan(Math.max(...builds.map((b: Job) => b.prio)));
      expect(j.prio, j.name).toBeGreaterThan(Math.min(...cut.map((c: Job) => c.prio)));
    }
  });

  it('run the packages the -run shards cut nowhere else in the -race round', () => {
    const sharded = [...new Set(lists.race.filter((r: { run: string }) => r.run).map((r: { pkgs: string[] }) => r.pkgs[0]))];
    expect(sharded.sort()).toEqual(Object.keys(shardList.units).sort());
    for (const r of lists.race.filter((x: { run: string; pkgs: string[] }) => !x.run && x.pkgs.includes('./...'))) {
      for (const pkg of sharded) expect(r.exclude, `${r.name} leaves out ${pkg}`).toContain(pkg);
    }
  });

  it("expect each Go and -race job to take what scripts/test-shards.json's weights say", () => {
    const table = shardMinutes(REPO);
    for (const j of full.pool.filter((x: Job) => x.kind === 'go' || x.kind === 'race')) {
      expect(table[j.name], `${j.name} has no weight in scripts/test-shards.json`).toBeGreaterThan(0);
      expect(j.expect, j.name).toBe(table[j.name]);
    }
    const unit = (name: string) => [...Object.values(shardList.units).flat(), ...shardList.packages].find((u: { name: string }) => u.name === name) as { weight_s: number };
    // The weights are GitHub's runner's seconds (scripts/test-times.json); this host takes HOST_SPEED of them.
    expect(table['race-handlers-1']).toBe(Math.round((unit('handlers-1').weight_s / 60) * SHARD_TIMING.HOST_SPEED * 10) / 10);
  });

  it('name a job kind run.mjs knows and a job script that exists, for every job', () => {
    for (const j of [...full.pool, ...full.track]) {
      expect(KIND[j.kind], j.name).toBeTruthy();
      expect(fs.existsSync(path.join(CHAIN, 'job', KIND[j.kind].script)), KIND[j.kind].script).toBe(true);
    }
  });
});

describe('the list format', () => {
  it('refuses a run-regex over more than one package', () => {
    expect(() => parseTestList('x ^TestA ./a ./b')).toThrow(/exactly one package/);
    expect(() => parseTestList('x ^TestA ./...')).toThrow(/exactly one package/);
  });

  it('refuses a name twice, a bad name, and a line without a package', () => {
    expect(() => parseTestList('a - ./x\na - ./y')).toThrow(/twice/);
    expect(() => parseTestList('A_b - ./x')).toThrow(/job name/);
    expect(() => parseTestList('a -')).toThrow(/package/);
  });

  it('refuses a list cut on its way', () => {
    const whole = 'a ^(TestA|TestB)$ ./x\nb - ./y\n# end: 2 jobs\n';
    expect(parseTestList(whole, SHARD_LISTS.go).map((j: { name: string }) => j.name)).toEqual(['a', 'b']);
    // Cut between two lines, inside the regex, and with a line lost on the way.
    expect(() => parseTestList('a ^(TestA|TestB)$ ./x\n', SHARD_LISTS.go)).toThrow(/cut short/);
    expect(() => parseTestList('a ^(TestA|Tes ./x\n')).toThrow(/cut short/);
    expect(() => parseTestList('a ^(TestA|TestB)$ ./x\n# end: 2 jobs\n')).toThrow(/says 2 jobs and has 1/);
  });

  it('reads exclusions and the rest of an e2e line as its arguments', () => {
    expect(parseTestList('# c\n\np - ./... !./a !./b')).toEqual([{ name: 'p', run: '', pkgs: ['./...'], exclude: ['./a', './b'] }]);
    expect(parseE2eList('s3 s3 chromium,webkit 0 --grep (a|b)\\.spec')).toEqual([
      { name: 's3', kind: 's3', engines: ['chromium', 'webkit'], ds: false, args: ['--grep', '(a|b)\\.spec'], shard: null },
    ]);
    expect(() => parseE2eList('x selenium chromium 0')).toThrow(/kind/);
    expect(() => parseE2eList('x local - 0')).toThrow(/engines/);
    expect(() => parseE2eList('x local chromium yes')).toThrow(/ds is 0 or 1/);
  });

  it('reads a part of a split Playwright run, and refuses a malformed one', () => {
    expect(parseE2eList('c1 local chromium 1 --shard 1/4')[0].shard).toEqual({ current: 1, total: 4 });
    expect(parseE2eList('c2 local chromium 1 --grep x --shard=2/4')[0].shard).toEqual({ current: 2, total: 4 });
    expect(parseE2eList('c local chromium 1')[0].shard).toBeNull();
    expect(() => parseE2eList('c local chromium 1 --shard 5/4')).toThrow(/--shard/);
    expect(() => parseE2eList('c local chromium 1 --shard 1/4 --shard 2/4')).toThrow(/--shard/);
    expect(() => parseE2eList('cy cypress - 0 --shard 1/2')).toThrow(/not Cypress/);
  });

  it.skipIf(process.platform === 'win32')('takes a list from a command (cmd:)', () => {
    const l = loadLists({ CHAIN_RACE_LIST: "cmd:printf 'a ^TestA ./internal/x\\n'" }, { cwd: REPO });
    expect(l.race).toEqual([{ name: 'a', run: '^TestA', pkgs: ['./internal/x'], exclude: [] }]);
  });
});

describe('the profiles', () => {
  it('nightly runs what full runs: its extras all left for GitHub (#175, #365, #367)', () => {
    // ⚠ Before #175 nightly was full under another name: its extras ran in no
    // chain at all - the Go test skipped itself, the shot scripts rotted until
    // a release day needed pictures, realenv ran when someone remembered.
    // Since #365 every scene, realenv and the live S3 tests run every week on
    // GitHub (#364: shots.yml, realenv.yml, s3-live.yml - the last against an
    // S3 gateway of its own), and since #367 the Document Server's Go test
    // (ds-go) runs on every push of main and of nightly in ci.yml's Chromium
    // row of playwright-ds, where a skip of it is red. The profile has nothing
    // left to add: it plans exactly what full plans - the same jobs, weights,
    // minutes, ports and Document Server lines - so a run of it skips nothing
    // for want of an extra, and its result and notification are full's under
    // the name nightly (latest-nightly.json, "filex chain nightly: ...").
    const nightly = buildPlan({ profile: 'nightly', lists, src: REPO });
    expect(NIGHTLY_EXTRAS).toEqual([]);
    expect(EXTRAS).toEqual(['shots']);
    // shots needs the Document Server (its ONLYOFFICE scene, #187), on the
    // targeted run that takes it.
    expect(DS_EXTRAS).toEqual(['shots']);
    expect(nightly.profile).toBe('nightly');
    expect({ ...nightly, profile: 'full' }).toEqual(full);
    for (const v of [undefined, '', '  ', 'none', ' none ']) expect(nightlyExtras({ CHAIN_NIGHTLY_EXTRAS: v }), String(v)).toEqual([]);
    expect(buildPlan({ profile: 'nightly', lists, src: REPO, env: { CHAIN_NIGHTLY_EXTRAS: 'none' } })).toEqual(nightly);
  });


  it('shots takes every scene, or the scripts CHAIN_SHOTS_ONLY names (#187)', () => {
    // A release whose language packs are behind takes the rest this way, and
    // the published language pack picture stands (CONTRIBUTING, release step 2).
    expect(shotsOnly({})).toBe('');
    expect(shotsOnly({ CHAIN_SHOTS_ONLY: '  ' })).toBe('');
    expect(shotsOnly({ CHAIN_SHOTS_ONLY: 'apps, signing.mjs ,csvoffice' })).toBe('apps,signing,csvoffice');
    expect(() => shotsOnly({ CHAIN_SHOTS_ONLY: 'apps;rm' })).toThrow(/CHAIN_SHOTS_ONLY/);
    const env = { CHAIN_SHOTS_ONLY: 'apps,signing' };
    const shots = (profile: string, more: Record<string, string> = {}) =>
      buildPlan({ profile, lists, src: REPO, env: { ...env, ...more } }).track.find((t: { name: string }) => t.name === 'shots');
    expect(shots('targeted', { CHAIN_EXTRAS: 'shots' })).toMatchObject({ ds: true, env: { SHOTS_ONLY: 'apps,signing' } });
    // Only the shots job reads it, and a profile without shots never does.
    for (const t of buildPlan({ profile: 'nightly', lists, src: REPO, env }).track) expect(t.env ?? {}, t.name).not.toHaveProperty('SHOTS_ONLY');
    expect(shots('nightly')).toBeUndefined();
    expect(() => buildPlan({ profile: 'full', lists, src: REPO, env: { CHAIN_SHOTS_ONLY: 'apps;rm' } })).not.toThrow();
  });

  it('a targeted run leaves the fast gates out on CHAIN_TARGETED_GATES=0: the build, then the shots job alone (0.63.0)', () => {
    // 0.63.0's pictures on the build host: the commit had passed web, docs and
    // e2etsc in the merge queue and on GitHub, and a 3.25 GiB web job beside
    // the shots job and its Document Server did not fit the window.
    const plan = (env: Record<string, string> = {}, profile = 'targeted') =>
      buildPlan({ profile, lists, src: REPO, env: { CHAIN_EXTRAS: 'shots', ...env } });
    expect(names(plan().pool)).toEqual(['build', 'web', 'docs', 'e2etsc']);
    expect(plan({ CHAIN_TARGETED_GATES: '1' })).toEqual(plan());
    const lean = plan({ CHAIN_TARGETED_GATES: '0' });
    expect(names(lean.pool)).toEqual(['build']);
    expect(names(lean.track)).toEqual(['shots']);
    expect(lean.track[0]).toMatchObject({ ds: true, needs: ['build'] });
    expect(fastGates('targeted', { CHAIN_TARGETED_GATES: ' 0 ' })).toBe(false);
    expect(fastGates('full')).toBe(true);
    expect(() => fastGates('targeted', { CHAIN_TARGETED_GATES: 'no' })).toThrow(/CHAIN_TARGETED_GATES=no: 1 \(the default\) or 0/);
    // The full and nightly profiles keep every gate: 0 there is refused, not ignored.
    expect(() => plan({ CHAIN_TARGETED_GATES: '0' }, 'full')).toThrow(/for a targeted run, not full/);
    expect(() => plan({ CHAIN_TARGETED_GATES: '0' }, 'nightly')).toThrow(/for a targeted run, not nightly/);
  });

  it('a language pack behind the tree turns the shots job red, wherever it runs (#187, #365)', () => {
    // Until #365 the nightly profile's shots job was green with a warning when
    // that was its only failure (SHOTS_PACKS_BEHIND=warn, the maintainer
    // 2026-10-08); a release run was always red. The release run is what is left.
    const shots = (env: Record<string, string> = {}) =>
      buildPlan({ profile: 'targeted', lists, src: REPO, env: { CHAIN_EXTRAS: 'shots', ...env } }).track.find((t: { name: string }) => t.name === 'shots');
    expect(shots().env).toEqual({});
    expect(shots({ CHAIN_SHOTS_ONLY: 'langpack' }).env).toEqual({ SHOTS_ONLY: 'langpack' });
    const job = fs.readFileSync(path.join(CHAIN, 'job', 'shots.sh'), 'utf8').replace(/\r\n/g, '\n');
    expect(job).not.toMatch(/SHOTS_PACKS_BEHIND:-|onlyPacksBehind\(|\bwarn "/);
    expect(job).toMatch(/summary "shots=\$rc taken=\$taken of \$total in \$REL, \$scope[^"]*"\nexit \$rc\n$/);
  });

  it("keeps a job's JOBWARN lines as its warnings, for the end of the run", () => {
    const log = ['JOBSTART x', 'JOBWARN shots: the language packs are behind this tree', 'noise JOBWARN not at the start', 'SUMMARY shots=0', 'JOBWARN   ', 'JOBWARN second\r', 'JOBEXIT=0'].join('\n');
    expect(jobWarnings(log)).toEqual(['shots: the language packs are behind this tree', 'second']);
    expect(jobWarnings('')).toEqual([]);
    expect(fs.readFileSync(path.join(CHAIN, 'run.mjs'), 'utf8')).toContain('...(warnings.length ? { warnings } : {}),');
  });

  it('nightly takes no extra by name any more, and refuses one it does not know (#367)', () => {
    expect(() => nightlyExtras({ CHAIN_NIGHTLY_EXTRAS: 'lighthouse' })).toThrow(/CHAIN_NIGHTLY_EXTRAS: "lighthouse" is no extra of the nightly profile, which has none left \(none, or leave it unset\)$/);
    expect(() => nightlyExtras({ CHAIN_NIGHTLY_EXTRAS: ' lighthouse , ' })).toThrow(/"lighthouse"/);
    // The full profile never reads it, whatever the environment says.
    expect(buildPlan({ profile: 'full', lists, src: REPO, env: { CHAIN_NIGHTLY_EXTRAS: 'ds-go' } })).toEqual(full);
  });

  it('refuses shots, realenv, s3-live and ds-go in the nightly profile, and says where they run now (#365, #367)', () => {
    // A settings file from before #365 or #367 that still names them is
    // refused at the plan, before anything starts, with the place each one went.
    const none = /is no extra of the nightly profile, which has none left \(none, or leave it unset\)/;
    expect(() => nightlyExtras({ CHAIN_NIGHTLY_EXTRAS: 'shots' })).toThrow(none);
    expect(() => nightlyExtras({ CHAIN_NIGHTLY_EXTRAS: 'ds-go,shots' })).toThrow(/"ds-go" is no extra of the nightly profile/);
    expect(() => nightlyExtras({ CHAIN_NIGHTLY_EXTRAS: 'shots' })).toThrow(/"shots" [^:]*: since #365 every scene runs every week on GitHub \(shots\.yml\); a release takes its set with CHAIN_EXTRAS=shots/);
    expect(() => nightlyExtras({ CHAIN_NIGHTLY_EXTRAS: 'realenv' })).toThrow(/since #365 realenv runs every week on GitHub \(realenv\.yml\), and by hand with e2e\/realenv\/run\.sh/);
    expect(() => buildPlan({ profile: 'targeted', lists, env: { CHAIN_EXTRAS: 'realenv' } })).toThrow(/CHAIN_EXTRAS: "realenv" is none of shots \(or none\): since #365 realenv runs every week on GitHub/);
    // The settings of a run before the live S3 tests left (CHAIN_NIGHTLY_EXTRAS=ds-go,s3-live,
    // CHAIN_EXTRAS=s3-live) are refused the same way, with where those tests run now.
    const s3 = /since #365 the live S3 tests run every week on GitHub against an S3 gateway of their own \(s3-live\.yml\), and by hand with gh workflow run s3-live\.yml -R BRF-Tech\/filex/;
    expect(() => nightlyExtras({ CHAIN_NIGHTLY_EXTRAS: 's3-live' })).toThrow(s3);
    expect(() => buildPlan({ profile: 'nightly', lists, src: REPO, env: { CHAIN_NIGHTLY_EXTRAS: 's3-live' } })).toThrow(s3);
    expect(() => buildPlan({ profile: 'targeted', lists, env: { CHAIN_EXTRAS: 's3-live' } })).toThrow(/CHAIN_EXTRAS: "s3-live" is none of shots \(or none\): since #365 the live S3 tests/);
    // And the Document Server's Go test, by either setting, with the job that runs it now.
    const ds = /since #367 the Document Server's Go test runs on GitHub on every push of main and of nightly \(ci\.yml, the Chromium row of playwright-ds: "Playwright \+ Document Server \(chromium\)"\), against the server ci-docserver\.sh pins and the Convert app's latest release/;
    expect(() => nightlyExtras({ CHAIN_NIGHTLY_EXTRAS: 'ds-go' })).toThrow(ds);
    expect(() => buildPlan({ profile: 'nightly', lists, src: REPO, env: { CHAIN_NIGHTLY_EXTRAS: 'ds-go' } })).toThrow(ds);
    expect(() => buildPlan({ profile: 'targeted', lists, env: { CHAIN_EXTRAS: 'ds-go' } })).toThrow(/CHAIN_EXTRAS: "ds-go" is none of shots \(or none\): since #367 the Document Server's Go test/);
    expect(() => buildPlan({ profile: 'targeted', lists, env: { CHAIN_EXTRAS: 'shots, ds-go' } })).toThrow(ds);
    // Their jobs left with them: the chain's jobs are all containers again,
    // nothing of the chain holds a bucket's key any more, and no job of it
    // reads the Document Server's secret but a browser line.
    for (const gone of ['realenv', 's3-live', 'ds-go']) {
      expect(KIND[gone], gone).toBeUndefined();
      expect(fs.existsSync(path.join(CHAIN, 'job', `${gone}.sh`)), gone).toBe(false);
    }
    for (const [name, k] of Object.entries(KIND)) expect(k.image, name).toBeTruthy();
    for (const [name, k] of Object.entries(KIND)) expect(k, name).not.toHaveProperty('dsEnv');
    for (const [name, k] of Object.entries(KIND)) expect(k, name).not.toHaveProperty('apps');
    for (const gone of ['ds-go']) {
      expect(WEIGHTS, gone).not.toHaveProperty(gone);
      expect(EXPECTED_MINUTES, gone).not.toHaveProperty(gone);
    }
    const runMjs = fs.readFileSync(path.join(CHAIN, 'run.mjs'), 'utf8');
    expect(runMjs).not.toMatch(/CHAIN_REALENV_|hostJobEnv|detached: true/);
    expect(runMjs).not.toMatch(/FILEX_TEST_S3_|s3Live|s3-live\.env/);
    expect(runMjs).not.toMatch(/k\.dsEnv|k\.apps|'ds-go'/);
    const example = fs.readFileSync(path.join(CHAIN, 'chain.env.example'), 'utf8');
    expect(example).not.toMatch(/FILEX_TEST_S3_|EXTRAS=.*s3-live/);
    expect(example).not.toMatch(/^# CHAIN_(NIGHTLY_)?EXTRAS=.*ds-go/m);
  });

  it('runs every job of a nightly run and of a release shots run in a kind run.mjs knows, with a job script that exists', () => {
    const nightly = buildPlan({ profile: 'nightly', lists, src: REPO });
    const release = buildPlan({ profile: 'targeted', lists, src: REPO, env: { CHAIN_EXTRAS: 'shots' } });
    for (const j of [...nightly.pool, ...nightly.track, ...release.track]) {
      expect(KIND[j.kind], j.name).toBeTruthy();
      expect(fs.existsSync(path.join(CHAIN, 'job', KIND[j.kind].script)), KIND[j.kind].script).toBe(true);
    }
    // shots builds its stamped binary and the plugins scene's example plugin.
    expect(KIND.shots).toMatchObject({ image: 'pw', browser: true, goroot: true });
    // One image a kind, each asked of Docker once.
    const images = { pw: 'pw:1', go: 'go:1', node: 'node:1' };
    expect(jobImages(new Set(['shots', 'race', 'go', 'build']), images).sort()).toEqual(['go:1', 'node:1', 'pw:1']);
  });

  // #483 (the owner, 2026-12-19): the desktop app on the real Electron in
  // every full and nightly run, and a targeted run by asking.
  it('runs the desktop app on the real Electron in a full and a nightly run, and in a targeted run on CHAIN_DESKTOP=1', () => {
    for (const plan of [full, buildPlan({ profile: 'nightly', lists, src: REPO })]) {
      // Last in the pool: it fills the room the Go and -race jobs leave, and
      // the full run ends when it did without it.
      expect(plan.pool.find((j: Job) => j.name === 'desktop')).toMatchObject({ kind: 'desktop', needs: ['build'], weight: WEIGHTS.desktop, io: 'light' });
      expect(Math.max(...plan.pool.filter((j: Job) => j.name !== 'desktop').map((j: Job) => j.prio))).toBeLessThan(plan.pool.find((j: Job) => j.name === 'desktop').prio);
    }
    expect(KIND.desktop).toMatchObject({ image: 'pw', script: 'desktop.sh', browserTmp: true });
    expect(fs.existsSync(path.join(CHAIN, 'job', 'desktop.sh'))).toBe(true);
    expect(names(buildPlan({ profile: 'targeted', lists, env: { CHAIN_DESKTOP: '1' } }).pool)).toEqual(['build', 'web', 'docs', 'e2etsc', 'desktop']);
    expect(names(buildPlan({ profile: 'targeted', lists, env: { CHAIN_DESKTOP: '1', CHAIN_TARGETED_GATES: '0' } }).pool)).toEqual(['build', 'desktop']);
    expect(names(buildPlan({ profile: 'targeted', lists, env: { CHAIN_DESKTOP: '0' } }).pool)).not.toContain('desktop');
    expect(() => buildPlan({ profile: 'full', lists, src: REPO, env: { CHAIN_DESKTOP: '0' } })).toThrow(/CHAIN_DESKTOP=0 is for a targeted run/);
    expect(() => buildPlan({ profile: 'targeted', lists, env: { CHAIN_DESKTOP: 'yes' } })).toThrow(/CHAIN_DESKTOP=yes/);
    expect(fs.readFileSync(path.join(CHAIN, 'chain.env.example'), 'utf8')).toContain('# CHAIN_DESKTOP=1');
  });

  it('targeted runs the build and its fast gates, then only what is asked for', () => {
    const bare = buildPlan({ profile: 'targeted', lists, env: {} });
    expect(names(bare.pool)).toEqual(['build', 'web', 'docs', 'e2etsc']);
    expect(bare.track).toEqual([]);
    const asked = buildPlan({
      profile: 'targeted',
      lists,
      env: {
        CHAIN_GO_PKGS: './internal/auth/... ./internal/db/...',
        CHAIN_RACE_PKGS: './internal/auth/...',
        CHAIN_MIGRATE: '1',
        CHAIN_CY_SPECS: 'cypress/e2e/05-routing.cy.ts',
        CHAIN_E2E_GREP: '(98|116)-[a-z-]+\\.spec',
        CHAIN_E2E_BROWSERS: 'chromium,firefox,webkit',
      },
    });
    expect(names(asked.pool)).toEqual(['build', 'web', 'docs', 'e2etsc', 'go-targeted', 'migrate', 'race-targeted']);
    expect(asked.pool.find((j: Job) => j.name === 'go-targeted').env.PKGS).toBe('./internal/auth/... ./internal/db/...');
    expect(names(asked.track)).toEqual(['e2e-cypress', 'e2e-targeted']);
    expect(asked.track[1]).toMatchObject({ engines: ['chromium', 'firefox', 'webkit'], ds: true, args: ['--grep', '(98|116)-[a-z-]+\\.spec'] });
  });

  it("targeted runs an extra by name, alone: a release's pictures (CHAIN_EXTRAS)", () => {
    const shots = buildPlan({ profile: 'targeted', lists, env: { CHAIN_EXTRAS: 'shots' } });
    expect(names(shots.pool)).toEqual(['build', 'web', 'docs', 'e2etsc']);
    expect(shots.track.map((t: { name: string; kind: string }) => `${t.name}:${t.kind}`)).toEqual(['shots:shots']);
    expect(buildPlan({ profile: 'targeted', lists, env: { CHAIN_EXTRAS: ' shots , ' } })).toEqual(shots);
    // A release's pictures (CHAIN_EXTRAS=shots) come with the Document
    // Server run.mjs starts for them: the ONLYOFFICE scene is taken there too.
    expect(buildPlan({ profile: 'targeted', lists, env: { CHAIN_EXTRAS: 'shots' } }).track).toMatchObject([{ name: 'shots', kind: 'shots', ds: true }]);
    expect(trackWeight(buildPlan({ profile: 'targeted', lists, env: { CHAIN_EXTRAS: 'shots' } }).track)).toBe(WEIGHTS.shots + WEIGHTS.ds);
    expect(buildPlan({ profile: 'targeted', lists, env: { CHAIN_EXTRAS: 'none' } }).track).toEqual([]);
    expect(() => buildPlan({ profile: 'targeted', lists, env: { CHAIN_EXTRAS: 'lighthouse' } })).toThrow(/CHAIN_EXTRAS/);
    // The full and nightly profiles never read it.
    expect(buildPlan({ profile: 'full', lists, src: REPO, env: { CHAIN_EXTRAS: 'shots' } })).toEqual(full);
    expect(buildPlan({ profile: 'nightly', lists, src: REPO, env: { CHAIN_EXTRAS: 'shots' } })).toEqual(buildPlan({ profile: 'nightly', lists, src: REPO }));
    // The live S3 tests by hand are s3-live.yml's now (#365), not the chain's.
    expect(fs.readFileSync(path.join(CHAIN, 'nightly.env.example'), 'utf8')).toContain('gh workflow run s3-live.yml -R BRF-Tech/filex');
  });

  it('refuses a profile it does not have', () => {
    expect(() => buildPlan({ profile: 'quick', lists })).toThrow(/profile/);
    expect(() => parseArgs(['--profile', 'quick'])).toThrow(/profile/);
    expect(() => parseArgs(['--fast'])).toThrow(/unknown option/);
  });
});

describe("a browser line's arguments reach Playwright as they were (#244)", () => {
  // ⚠ 2026-10-10: the arguments went to job/e2e.sh joined with spaces and
  // e2e.sh split them into words. A targeted run's CHAIN_E2E_GREP="Two people
  // edit one file together|Editing together: watchers" gave Playwright
  // `--grep Two` and eight file filters: the spec asked for never ran, the
  // halves of serial describes in seven others did and went red for being
  // cut. Another ran most of the suite on three engines.
  const e2eSh = fs.readFileSync(path.join(CHAIN, 'job', 'e2e.sh'), 'utf8');
  const runMjs = fs.readFileSync(path.join(CHAIN, 'run.mjs'), 'utf8');
  // What e2e.sh does with ARGS, from its own text: everything between its
  // `cd` into the tree and the line that starts reading the shard label.
  const decode = e2eSh.slice(e2eSh.indexOf('cd /w/src || exit 1\n') + 'cd /w/src || exit 1\n'.length, e2eSh.indexOf('\nLABEL=""'));
  // Git Bash on Windows, never whatever `bash` the PATH finds first (WSL's
  // System32 copy): scripts/release/engine.mjs.
  const bash = findBash();
  const PATTERNS = [
    '01-smoke 02-',
    'Two people edit one file together|Editing together: watchers',
    '(98|116)-[a-z-]+\\.spec',
    `a "quoted" title (it's) | the other one`,
    'two  spaces\tand a tab',
    '236-app-* ?',
    ' leading and trailing ',
  ];

  // The array e2e.sh hands to e2e/run.mjs for this ARGS (NUL after each, on
  // stdout), and its args= line (on stderr). common.sh sets -u and -f.
  function e2eArgs(value: string) {
    const script = `set -u\nset -f\n${decode}\necho "args=\${EXTRA[*]@Q}" >&2\n[ \${#EXTRA[@]} -eq 0 ] || printf '%s\\0' "\${EXTRA[@]}"\n`;
    const r = spawnSync(bash!, ['-c', script], { encoding: 'utf8', env: { ...process.env, ARGS: value }, windowsHide: true });
    expect(r.status, r.stderr).toBe(0);
    const args = r.stdout === '' ? [] : r.stdout.split('\0').slice(0, -1);
    return { args, line: r.stderr.replace(/\r\n/g, '\n').split('\n').find((l) => l.startsWith('args=')) };
  }

  it('carries them one a line, and refuses one that holds a line break', () => {
    expect(argsEnv(['--grep', '01-smoke 02-'])).toBe('--grep\n01-smoke 02-');
    expect(argsEnv(['--shard', '2/4', '--grep', 'a b'])).toBe('--shard\n2/4\n--grep\na b');
    expect(argsEnv([])).toBe('');
    expect(() => argsEnv(['--grep', 'a\nb'], 'e2e-targeted')).toThrow(/e2e-targeted: .*line break/);
    expect(runMjs).toContain('ARGS: argsEnv(job.args, job.name),');
    expect(runMjs).not.toMatch(/ARGS: job\.args\.join\(' '\)/);
    expect(e2eSh).not.toMatch(/read -r -a EXTRA/);
  });

  it('keeps a targeted run\'s CHAIN_E2E_GREP one argument, and refuses one with a line break before the run starts', () => {
    for (const p of PATTERNS) {
      const plan = buildPlan({ profile: 'targeted', lists, env: { CHAIN_E2E_GREP: p } });
      expect(plan.track[0].args).toEqual(['--grep', p]);
      expect(argsEnv(plan.track[0].args).split('\n')).toEqual(['--grep', p]);
    }
    expect(() => buildPlan({ profile: 'targeted', lists, env: { CHAIN_E2E_GREP: 'a\nb' } })).toThrow(/e2e-targeted: .*line break/);
    expect(() => buildPlan({ profile: 'targeted', lists, env: { CHAIN_CY_SPECS: 'a.cy.ts\nb.cy.ts' } })).toThrow(/e2e-cypress: .*line break/);
  });

  it.skipIf(!bash)('e2e.sh hands e2e/run.mjs each argument whole: spaces, |, parentheses, quotes, a tab, a glob', () => {
    for (const p of PATTERNS) {
      const { args, line } = e2eArgs(argsEnv(['--grep', p]));
      expect(args, p).toEqual(['--grep', p]);
      // Quoted whole ($'...' when it holds a tab).
      expect(line).toMatch(/^args='--grep' \$?'/);
    }
    // The two-part pattern of a run that checks this on the build host.
    expect(e2eArgs(argsEnv(['--grep', '01-smoke 02-'])).line).toBe("args='--grep' '01-smoke 02-'");
    // A line of the list: its words, as before; a part's label still found.
    expect(e2eArgs(argsEnv(['--shard', '2/4', '--grep', 'x'])).args).toEqual(['--shard', '2/4', '--grep', 'x']);
    expect(e2eArgs('').args).toEqual([]);
    expect(e2eArgs('').line).toBe('args=');
    // And it hands them on as they are.
    expect(e2eSh).toContain('node e2e/run.mjs local --binary "$BIN" "${PORTARG[@]}" "${EXTRA[@]}"');
    expect(e2eSh).toContain('echo "kind=$KIND engines=${ENGINES:--} ds=${DS:-0} args=${EXTRA[*]@Q}"');
  });

  it('shows them in --plan as a shell would take them', () => {
    expect(argsShown(['--grep', '01-smoke 02-'])).toBe("--grep '01-smoke 02-'");
    expect(argsShown(['--shard', '2/4', '--grep', '236-app-vault-edit'])).toBe('--shard 2/4 --grep 236-app-vault-edit');
    expect(argsShown(['--grep', "it's (a|b)"])).toBe("--grep 'it'\\''s (a|b)'");
    expect(runMjs).toContain('${t.args.length ? `  ${argsShown(t.args)}` : \'\'}');
  });
});

describe('the scheduler', () => {
  it('reserves memory for a job that does not fit, so lighter jobs behind it cannot take it', () => {
    const big = job('big', 3, 1);
    const small = job('small', 1, 2);
    expect(pickJobs({ ready: [big, small], running: [job('r', 1.5)], budget: 4, maxJobs: 3 })).toEqual([]);
    expect(pickJobs({ ready: [small, big], running: [job('r', 1.5)], budget: 4, maxJobs: 3 })).toEqual([small]);
  });

  it('starts a job heavier than the budget when nothing else runs, and never more than maxJobs', () => {
    expect(pickJobs({ ready: [job('huge', 9)], running: [], budget: 4, maxJobs: 3 })).toEqual([job('huge', 9)]);
    const three = [1, 2, 3, 4].map((i) => job(`j${i}`, 0.5, i));
    expect(pickJobs({ ready: three, running: [], budget: 8, maxJobs: 3 })).toHaveLength(3);
  });

  it('skips a job whose need failed, and holds one whose need has not passed yet', () => {
    const pool = [job('build', 1, 0), job('a', 1, 1, ['build']), job('b', 1, 2, ['a'])];
    expect(readyJobs(pool, { build: 'failed', a: 'pending', b: 'pending' }).skip.map((j: Job) => j.name)).toEqual(['a']);
    expect(readyJobs(pool, { build: 'passed', a: 'running', b: 'pending' }).ready).toEqual([]);
  });

  it('gives the pool what the browser round and the databases do not hold', () => {
    expect(poolBudget({ memGb: 8, trackActive: true, trackGb: 4.5, dbUp: true, dbGb: 0.75 })).toBe(2.75);
    expect(poolBudget({ memGb: 8, trackActive: false, trackGb: 4.5, dbUp: false, dbGb: 0.75 })).toBe(8);
  });

  it("waits for the round's share instead of starting a job heavier than what the pool has beside it (#194)", () => {
    // ⚠ The web gates (3 GiB) beside the round's 5 and the databases' 1, of
    // 8: the pool has 2 now and 7 once the round ends. Until #194 such a job
    // started "alone" and the run held 9 GiB of 8 - the opening minute in
    // which the build host stalled (PSI memory full 0.55-0.73) in three of the
    // five runs of 2026-10-06/07.
    const web = job('web', 3, 10);
    const docs = job('docs', 0.5, 11);
    expect(poolCeiling({ memGb: 8, dbUp: true, dbGb: 1 })).toBe(7);
    expect(pickJobs({ ready: [web, docs], running: [], budget: 2, ceiling: 7, maxJobs: 3 })).toEqual([docs]);
    expect(pickJobs({ ready: [web, docs], running: [], budget: 3, ceiling: 7, maxJobs: 3 })).toEqual([web]);
    // Heavier than the ceiling too: it waits for the round, then runs alone,
    // and the pool drains for it.
    const huge = job('huge', 9);
    expect(pickJobs({ ready: [huge], running: [], budget: 2, ceiling: 7, maxJobs: 3 })).toEqual([]);
    expect(pickJobs({ ready: [huge], running: [], budget: 7, ceiling: 7, maxJobs: 3 })).toEqual([huge]);
    expect(pickJobs({ ready: [huge, docs], running: [job('r', 1)], budget: 7, ceiling: 7, maxJobs: 3 })).toEqual([]);
  });
});

describe('the weights (#194)', () => {
  // The most each job's cgroup held on the nights of 2026-10-10, -12 and -13
  // (0.56; result.json `load.mem_gb`, sampled every 5 s, GiB). The sidecars
  // are not sampled: the Document Server and the databases are 0.53's
  // cAdvisor numbers (MySQL 0.77 + PostgreSQL 0.14 + Redis and Samba 0.04).
  // ⚠ Until 0.57 every Playwright line was budgeted at 4.25 and the Chromium
  // line held 6.62-6.85 (7.15 on its own, 2026-10-15): its /tmp is a tmpfs
  // since 0.55, and its one worker kept what recording every test left it.
  // Chromium is the line measured on its own recording nothing (2026-10-15,
  // 4.15 GiB), what the chain runs now (CHAIN_E2E_RECORD=retry); the other
  // lines are the nights' numbers, recorded, until a night measures them
  // without (plan.mjs WEIGHTS says more).
  const MEASURED: Record<string, number> = {
    build: 4.84, web: 3.05, docs: 1.39, e2etsc: 0.41, 'shards-check': 1.07, migrate: 0.02,
    'go-db': 0.63, 'go-io-rest': 1.22, 'go-wasmplugin-1-2': 0.38,
    'race-build-handlers': 1.11, 'race-build-wasmplugin': 0.33, 'race-db-io': 1.67, 'race-auth': 0.74,
    'race-handlers-1': 0.7, 'race-handlers-2': 0.15, 'race-handlers-3': 0.58, 'race-handlers-4': 0.52, 'race-handlers-5': 0.94,
    'race-handlers-6': 0.65, 'race-handlers-7': 0.63, 'race-handlers-8': 0.67,
    'race-wasmplugin-1': 0.59, 'race-wasmplugin-2': 0.53, 'race-wasmplugin-3': 0.95,
    'e2e-cypress': 1.7, 'e2e-chromium': 4.15, 'e2e-firefox': 5.64, 'e2e-webkit': 5.31, 'e2e-nods': 1.6, 'e2e-nopub': 1.74, 'e2e-s3': 0.71,
    shots: 2.52,
    // #483: the desktop app on the real Electron, both unkeep answers
    // (targeted-20261219-191355Z on the build host; 1.45 at its peak).
    desktop: 0.8,
  };
  // Jobs cut since those nights, each held to the most its siblings were
  // measured to hold until a night measures it (it then moves up into
  // MEASURED): #601 cut the handlers into twelve units, run four a plain Go
  // job (the four jobs of two held 0.42-1.04: go-handlers-1-2 1.04, -3-4
  // 0.91, -5-6 0.49, -7-8 0.42) and one a -race job (0.15-0.94), and
  // internal/wasmplugin into four, two a plain Go job (0.38, and 0.43 for its
  // third unit alone); #401 moved internal/sync from race-db-io (1.67 with
  // it) to race-rest (1.35 without).
  const NOT_YET_MEASURED: Record<string, number> = {
    'go-handlers-1-4': 1.04, 'go-handlers-5-8': 1.04, 'go-handlers-9-12': 1.04, 'go-wasmplugin-3-4': 0.43,
    'race-handlers-9': 0.94, 'race-handlers-10': 0.94, 'race-handlers-11': 0.94, 'race-handlers-12': 0.94,
    'race-wasmplugin-4': 0.95, 'race-rest': 1.67,
  };
  const SIDECARS: Record<string, number> = { ds: 0.72, db: 0.95 };
  const nightly = buildPlan({ profile: 'nightly', lists, src: REPO });
  // shots, measured on the nights until #365, runs on a release's targeted run now.
  const release = buildPlan({ profile: 'targeted', lists, src: REPO, env: { CHAIN_EXTRAS: 'shots' } });

  it("budget every job of a full, a nightly and a release's shots run for at least what it was measured to hold", () => {
    const jobs = [...nightly.pool, ...nightly.track, ...release.track];
    expect(Object.keys(NOT_YET_MEASURED).filter((n) => n in MEASURED), 'measured now: drop it from NOT_YET_MEASURED').toEqual([]);
    for (const [name, gb] of Object.entries({ ...MEASURED, ...NOT_YET_MEASURED })) {
      const j = jobs.find((x: Job) => x.name === name);
      expect(j, `${name} is no job of these plans: rename it in MEASURED`).toBeTruthy();
      expect(j.weight, name).toBeGreaterThanOrEqual(gb);
      expect(j.weight, name).toBe(weightOf(name, j.weightKind ?? (j.kind === 'local' || j.kind === 'nopub' || j.kind === 's3' ? 'e2e' : j.kind)));
    }
    for (const [kind, gb] of Object.entries(SIDECARS)) expect(WEIGHTS[kind as keyof typeof WEIGHTS], kind).toBeGreaterThanOrEqual(gb);
    // Every job of these plans has been measured, or stands in for jobs that
    // were (realenv, never measured, left the chain in #365).
    expect(jobs.map((j: Job) => j.name).filter((n: string) => !(n in MEASURED) && !(n in NOT_YET_MEASURED))).toEqual([]);
  });

  it('budget a Playwright line the plan does not name for the heaviest engine', () => {
    // A targeted run's line, or a part of a split one: it may run the whole suite on Chromium.
    const [part] = parseE2eList('chromium-2 local chromium 1 --shard 2/4');
    expect(weightOf(`e2e-${part.name}`, 'e2e')).toBe(WEIGHTS.e2e);
    expect(WEIGHTS.e2e).toBeGreaterThanOrEqual(Math.max(MEASURED['e2e-chromium'], MEASURED['e2e-firefox'], MEASURED['e2e-webkit']));
    const targeted = buildPlan({ profile: 'targeted', lists, env: { CHAIN_E2E_GREP: '01-smoke', CHAIN_E2E_BROWSERS: 'chromium' } });
    expect(targeted.track.find((t: Job) => t.name === 'e2e-targeted').weight).toBe(WEIGHTS.e2e);
  });

  it('give a job its own weight where it has one, and a renamed shard or line cannot silently drop it', () => {
    for (const [name, gb] of Object.entries(JOB_WEIGHTS)) {
      const j = [...full.pool, ...full.track].find((x: Job) => x.name === name);
      expect(j, `${name} is no job of the full plan: rename it in JOB_WEIGHTS`).toBeTruthy();
      expect(j.weight, name).toBe(gb);
    }
    expect(full.pool.find((j: Job) => j.name === 'web').weight).toBe(WEIGHTS.web);
    expect(full.pool.find((j: Job) => j.name === 'go-db').weight).toBe(WEIGHTS.go);
  });
});

describe("the browser round's share (#194)", () => {
  // ⚠ The round held its heaviest line's share from its first line to its
  // last - Firefox's 6.5 GiB with the Document Server, through the light lines
  // at its end too. The share is now the heaviest line STILL TO RUN.
  const shares = full.track.map((_: unknown, i: number) => trackShare(full.track, i));

  it("is the heaviest line still to run, plus the Document Server while a line still to run needs it", () => {
    expect(names(full.track)).toEqual(['e2e-cypress', 'e2e-chromium', 'e2e-firefox', 'e2e-webkit', 'e2e-nods', 'e2e-nopub', 'e2e-s3']);
    const ds = WEIGHTS.ds;
    const w = (n: string) => full.track.find((t: Job) => t.name === n).weight;
    expect(shares).toEqual([
      w('e2e-firefox') + ds,
      w('e2e-firefox') + ds,
      w('e2e-firefox') + ds,
      w('e2e-webkit') + ds,
      Math.max(w('e2e-nods'), w('e2e-nopub'), w('e2e-s3')),
      Math.max(w('e2e-nopub'), w('e2e-s3')),
      w('e2e-s3'),
    ]);
    expect(trackShare(full.track, 0)).toBe(trackWeight(full.track));
    expect(trackShare([], 0)).toBe(0);
  });

  it('only shrinks as the round goes, and always covers the line running: the round never waits for memory the pool took', () => {
    for (const plan of [full, buildPlan({ profile: 'nightly', lists, src: REPO })]) {
      plan.track.forEach((t: Job & { ds: boolean }, i: number) => {
        const share = trackShare(plan.track, i);
        expect(share, t.name).toBeGreaterThanOrEqual(t.weight + (t.ds ? WEIGHTS.ds : 0));
        if (i > 0) expect(share, t.name).toBeLessThanOrEqual(trackShare(plan.track, i - 1));
      });
    }
  });

  it('gives the pool back what a line that ended held: never a longer run, and the web gates start sooner', () => {
    for (const plan of [full, buildPlan({ profile: 'nightly', lists, src: REPO })]) {
      const sim = simulate(plan, { ...budgetOf(plan), minutes: expectedMinutes });
      // The round's opening share for the whole round instead.
      const fixed = simulate(plan, { ...budgetOf(plan), trackShares: [], minutes: expectedMinutes });
      expect(sim.wall, plan.profile).toBeLessThanOrEqual(fixed.wall);
      const web = (s: typeof sim) => s.timeline.find((e: { name: string }) => e.name === 'web').start;
      expect(web(sim), plan.profile).toBeLessThan(web(fixed));
    }
  });

  it('is what run.mjs gives the pool while each line runs', () => {
    const runMjs = fs.readFileSync(path.join(CHAIN, 'run.mjs'), 'utf8');
    expect(runMjs).toMatch(/const trackShares = plan\.track\.map\(\(_, i\) => trackShare\(plan\.track, i\)\);/);
    expect(runMjs).toMatch(/const later = track\.slice\(i \+ 1\);\n\s*this\.trackAt = i;/);
    expect(runMjs).toMatch(/const trackGb = this\.budget\.trackShares\[this\.trackAt\] \?\? this\.budget\.trackGb;/);
  });
});

describe('a full run, replayed with the minutes the build host measured', () => {
  const b = budgetOf(full);
  const sim = simulate(full, { ...b, minutes: expectedMinutes });
  const at = (name: string) => sim.timeline.find((e: { name: string }) => e.name === name);

  it('never holds more than the 10 GiB budget, and runs at most three pool jobs at once, and the one heavy writer', () => {
    expect(sim.peakGb).toBeLessThanOrEqual(10 + 1e-9);
    // The heavy writer runs in its own lane, in the place the round's heavy line held (#194).
    expect(sim.maxRunning).toBeLessThanOrEqual(3 + 1);
    expect(sim.maxHeavy).toBe(1);
  });

  it('runs the Go shards and -race next to Chromium and Firefox, and has every light one done before WebKit', () => {
    // ⚠ #194: the round holds Firefox's 6.5 GiB (with the Document Server)
    // until Firefox is done, the databases 1: the pool has 2.5 of 10 beside
    // Chromium and Firefox, 2.75 beside WebKit.
    const c = at('e2e-chromium');
    const beside = sim.timeline.filter((e: { name: string; start: number; end: number }) => e.lane === 'pool' && e.start < c.end && e.end > c.start);
    expect(beside.filter((e: { name: string }) => e.name.startsWith('go-')).length).toBeGreaterThanOrEqual(3);
    // Next to WebKit too until 0.76, whose test setup made a cut -race shard
    // a tenth of what it was: what may run beside an engine is done by then.
    const light = full.pool.filter((j: Job) => /^(go|race)-/.test(j.name) && ioOf(j) === 'light');
    expect(light.length).toBeGreaterThan(20);
    expect(light.filter((j: Job) => at(j.name).end > at('e2e-webkit').start).map((j: Job) => j.name)).toEqual([]);
    for (const line of ['e2e-chromium', 'e2e-firefox']) {
      const l = at(line);
      const race = sim.timeline.filter(
        (e: { name: string; start: number; end: number }) => e.name.startsWith('race-') && !e.name.startsWith('race-build') && e.start < l.end && e.end > l.start,
      );
      expect(race.length, line).toBeGreaterThanOrEqual(2);
    }
  });

  it('ends within three hours (0.51 took 4 h 42 min)', () => {
    expect(sim.wall).toBeLessThanOrEqual(180);
  });

  it("still ends within three and a quarter hours on 0.51's slower minutes (Firefox 42, Chromium 28, Cypress 10.5, the Go jobs half as slow again)", () => {
    // ⚠ Three hours until #601. The suite grew by more than 40 minutes of
    // -race time between 0.64 and 0.74 (handlers 26, wasmplugin 8, mountfs 5,
    // auth 3), and this replay reached 180.2 with no job in the
    // wrong place: the pool is full from the first line to the last. The run
    // as the host does it stays under three hours (above); this one has room
    // for the tests a release adds.
    const slow: Record<string, number> = { 'e2e-firefox': 42, 'e2e-chromium': 28, 'e2e-cypress': 10.5 };
    const s = simulate(full, {
      ...b,
      minutes: (j: Job) => slow[j.name] ?? (j.kind === 'go' ? expectedMinutes(j) * 1.5 : expectedMinutes(j)),
    });
    expect(s.wall).toBeLessThanOrEqual(195);
  });

  it("starts the web gates where they fit: beside the round's light lines and the databases, never beside an engine (#194)", () => {
    // ⚠ The web gates (3.25 GiB) beside the round and the databases started
    // the run over its budget until #194, the opening minute in which the
    // build host stalled. With the round's share shrinking (trackShare) they
    // fit once the engines are done: 3.25 + 1.75 + 1 of 10.
    const engines = ['e2e-chromium', 'e2e-firefox', 'e2e-webkit'].map((n) => at(n));
    for (const e of engines) expect(at('web').start >= e.end || at('web').end <= e.start, `web beside ${e.name}`).toBe(true);
    expect(at('web').start).toBeGreaterThanOrEqual(at('e2e-webkit').end);
  });
});

describe('a run on a host with less to give (#194)', () => {
  it('runs every job however small the budget: a job heavier than the pool has waits for the round, never for good', () => {
    for (const memGb of [9, 8, 7.25, 6.75, 6, 4, 2]) {
      const s = simulate(full, { ...budgetOf(full, memGb), minutes: expectedMinutes });
      const ran = new Set(s.timeline.map((e: { name: string }) => e.name));
      expect([...full.pool, ...full.track].filter((j: Job) => !ran.has(j.name)).map((j: Job) => j.name), `budget ${memGb}`).toEqual([]);
      // The budget, or - below the round's and the databases' shares - nothing but those two.
      expect(s.peakGb, `budget ${memGb}`).toBeLessThanOrEqual(Math.max(memGb, trackWeight(full.track) + WEIGHTS.db) + 1e-9);
    }
  });

  it('is slower, never redder: on the 7.25 GiB the build host leaves while its Android emulator runs, a full run ends within four and a quarter hours', () => {
    // 2026-10-15, a chain started without its pause hook: MemAvailable 8.4 GiB
    // at the start, the emulator holding 2.6. Nothing runs beside Chromium,
    // and the pool waits for the round's share to shrink. Four hours until
    // #601, which measured the suite again: 236.8 minutes, nothing left for
    // the tests a release adds.
    for (const memGb of [7.25, 6.75]) {
      const s = simulate(full, { ...budgetOf(full, memGb), minutes: expectedMinutes });
      expect(s.peakGb, `${memGb}`).toBeLessThanOrEqual(trackWeight(full.track) + WEIGHTS.db + 1e-9);
      expect(s.wall, `${memGb}`).toBeLessThanOrEqual(255);
    }
  });
});

describe('the disk: one heavy writer at a time (#194)', () => {
  // ⚠ The two full runs of 2026-10-09 kept their memory under the budget and
  // still stalled the build host's disk (writes of 2.0 and 4.7 s, the host
  // stalled 65 and 90 s): every stall had a Playwright line beside race-db-io
  // and race-rest, or go-io-rest beside Chromium, and the tests that wait a
  // fixed time went red in those minutes (168, 172, 213). result.json
  // `load.written_gb`: Firefox 11.4, Chromium 3.4-4.5, WebKit 2.7, race-rest
  // 1.3-2.1, go-io-rest 1.0-1.7, race-db-io 0.6-1.4; every other job of the
  // full run 0.8 at most. race-auth (#174: cut from race-rest and race-db-io)
  // is light until a night measures it (plan.mjs IO_HEAVY_JOBS says why).
  const HEAVY = ['e2e-chromium', 'e2e-firefox', 'e2e-webkit', 'go-io-rest', 'race-db-io', 'race-rest'];
  const heavyOf = (plan: ReturnType<typeof buildPlan>) =>
    [...plan.pool, ...plan.track].filter((j: Job) => j.io === 'heavy').map((j: Job) => j.name).sort();

  it('marks the writers it measured heavy, and every other job of the full run light', () => {
    expect(heavyOf(full)).toEqual(HEAVY);
    for (const j of [...full.pool, ...full.track]) expect(['heavy', 'light'], j.name).toContain(j.io);
  });

  it('names a job of the full plan in IO_HEAVY_JOBS: a renamed shard cannot silently lose its mark', () => {
    for (const name of IO_HEAVY_JOBS) {
      const j = full.pool.find((x: Job) => x.name === name);
      expect(j, `${name} is no job of the full plan: rename it in IO_HEAVY_JOBS`).toBeTruthy();
      expect(j.io, name).toBe('heavy');
    }
  });

  it('takes a Playwright line that runs the suite, or a part of it, for heavy, and one a --grep narrows for light', () => {
    const [whole, part, grep, cy] = parseE2eList(
      ['chromium local chromium 1', 'chromium-2 local chromium 1 --shard 2/4', 'nods local chromium 0 --grep 90-deployment-smoke', 'cypress cypress - 0'].join('\n'),
    );
    expect([whole, part, grep, cy].map((t) => ioOf(t))).toEqual(['heavy', 'heavy', 'light', 'light']);
    expect(ioOf({ name: 'shots', kind: 'shots' })).toBe('heavy');
    expect(ioOf({ name: 'race-handlers-1', kind: 'race' })).toBe('light');
  });

  it('starts no heavy pool job beside the round\'s heavy line, and lets the light jobs behind it go on', () => {
    const io = heavy('race-db-io', 1.5, 40);
    const shard = job('race-handlers-1', 1, 50);
    // ioHeld: the round's heavy line runs, or is about to start.
    expect(pickJobs({ ready: [io, shard], running: [], budget: 2, maxJobs: 3, ioMax: 1, ioHeld: 1 })).toEqual([shard]);
    expect(pickJobs({ ready: [io, shard], running: [], budget: 3, maxJobs: 3, ioMax: 1, ioHeld: 0 })).toEqual([io, shard]);
    // No limit (CHAIN_IO_HEAVY_MAX=0): as before.
    expect(pickJobs({ ready: [io, shard], running: [], budget: 3, maxJobs: 3, ioMax: 0, ioHeld: 1 })).toEqual([io, shard]);
  });

  it('runs one heavy pool job at a time', () => {
    const a = heavy('race-db-io', 1.5, 40);
    const b = heavy('race-rest', 1.5, 40);
    expect(pickJobs({ ready: [a, b], running: [], budget: 7, maxJobs: 3, ioMax: 1 })).toEqual([a]);
    expect(pickJobs({ ready: [b], running: [a], budget: 7, maxJobs: 3, ioMax: 1 })).toEqual([]);
    expect(pickJobs({ ready: [a, b], running: [], budget: 7, maxJobs: 3, ioMax: 2 })).toEqual([a, b]);
  });

  it('gives the heavy writer a lane of its own: the light jobs that filled the pool through the round do not hold it back', () => {
    const io = heavy('go-io-rest', 1.25, 26);
    const light = [1, 2, 3].map((i) => job(`race-handlers-${i}`, 1, 50 + i));
    expect(pickJobs({ ready: [io], running: light, budget: 7, maxJobs: 3, ioMax: 1 })).toEqual([io]);
    expect(pickJobs({ ready: [job('race-handlers-4', 1, 54)], running: [...light.slice(0, 2), io], budget: 7, maxJobs: 3, ioMax: 1 })).toEqual([
      job('race-handlers-4', 1, 54),
    ]);
    // Without the limit a heavy job is one of the pool's maxJobs, as before.
    expect(pickJobs({ ready: [io], running: light, budget: 7, maxJobs: 3, ioMax: 0 })).toEqual([]);
  });

  it("holds the round's heavy line while a heavy pool job runs, never a light one", () => {
    const line = { name: 'e2e-firefox', io: 'heavy' };
    expect(ioWaits(line, [heavy('race-rest', 1.5)], 1)).toBe(true);
    expect(ioWaits(line, [job('race-handlers-1', 1)], 1)).toBe(false);
    expect(ioWaits({ name: 'e2e-nods', io: 'light' }, [heavy('race-rest', 1.5)], 1)).toBe(false);
    expect(ioWaits(line, [heavy('race-rest', 1.5)], 0)).toBe(false);
  });

  for (const profile of ['full', 'nightly'] as const) {
    it(`never runs two heavy writers at once in a ${profile} run, the round's lines included`, () => {
      const plan = profile === 'full' ? full : buildPlan({ profile, lists, src: REPO });
      for (const memGb of [10, 7.25]) {
        const s = simulate(plan, { ...budgetOf(plan, memGb), minutes: expectedMinutes });
        expect(s.maxHeavy, `${profile} ${memGb}`).toBe(1);
        const heavyRuns = s.timeline.filter((e: { name: string }) => [...plan.pool, ...plan.track].find((j: Job) => j.name === e.name)?.io === 'heavy');
        for (const x of heavyRuns) {
          for (const y of heavyRuns) {
            if (x !== y) expect(x.start >= y.end || y.start >= x.end, `${x.name} beside ${y.name} (${profile} ${memGb})`).toBe(true);
          }
        }
      }
    });
  }

  it('runs them together without the rule: an engine beside race-db-io and race-rest, the minutes the disk stalled', () => {
    const s = simulate(full, { ...budgetOf(full, 10, 3, 0), minutes: expectedMinutes });
    expect(s.maxHeavy).toBeGreaterThanOrEqual(3);
  });
});

describe('what run.mjs does with the host (#194)', () => {
  const runMjs = fs.readFileSync(path.join(CHAIN, 'run.mjs'), 'utf8');
  const webSh = fs.readFileSync(path.join(CHAIN, 'job', 'web.sh'), 'utf8');

  it('caps vitest at CHAIN_WEB_WORKERS forks, with the minimum vitest 2 would otherwise keep above the cap', () => {
    // vitest 2 starts as many forks as cores but one (19 on the build host)
    // and keeps that as its minimum; tinypool refuses a maximum under it.
    expect(webSh).toMatch(/--maxWorkers="\$VITEST_WORKERS" --minWorkers=1/);
    expect(webSh).toMatch(/vitest run "\$\{workers\[@\]\}"/);
    expect(runMjs).toMatch(/if \(job\.kind === 'web' && c\.webWorkers > 0\) env\.VITEST_WORKERS = String\(c\.webWorkers\);/);
    expect(runMjs).toMatch(/webWorkers: num\('CHAIN_WEB_WORKERS', 8\)/);
  });

  it("gives a Go test job a tmpfs /tmp that may run what is written there, and keeps the Go build directory on the disk", () => {
    for (const k of ['go', 'race']) expect(KIND[k].tmp, k).toBe(true);
    for (const k of ['build', 'web', 'docs', 'e2etsc', 'shards-check', 'race-build', 'migrate']) expect(KIND[k].tmp, k).toBeFalsy();
    // Not a browser line's: that one is `browserTmp`, of its own size (below).
    for (const k of ['cypress', 'local', 'nopub', 's3', 'shots']) expect(KIND[k].tmp, k).toBeFalsy();
    expect(runMjs).toContain("tmp.push('--tmpfs', `/tmp:rw,exec,nosuid,nodev,size=${c.tmpfsGb}g,mode=1777`)");
    expect(runMjs).toMatch(/if \(k\.tmp && k\.image === 'go' && c\.tmpfsGb > 0\) env\.GOTMPDIR = '\/w\/run\/tmp';/);
  });

  it("gives a Playwright line a tmpfs output directory: every test's trace and video is written there and deleted when it passes", () => {
    for (const k of ['local', 'nopub', 's3']) expect(KIND[k].results, k).toBe(true);
    for (const k of ['cypress', 'shots', 'go', 'race', 'web']) expect(KIND[k].results, k).toBeFalsy();
    expect(runMjs).toContain("tmp.push('--tmpfs', `/w/src/e2e/test-results:rw,nosuid,nodev,size=${c.tmpfsGb}g,mode=1777`)");
    // What the run keeps of it - a red test's trace and video - is copied out
    // before the container (and its tmpfs) ends.
    const e2eSh = fs.readFileSync(path.join(CHAIN, 'job', 'e2e.sh'), 'utf8');
    expect(e2eSh).toContain('cp -a "e2e/test-results/$LABEL" "$OUT/test-results"');
    expect(e2eSh).toMatch(/e2e\/test-results\/\*\) cp -a "\$e" "\$OUT\/test-results\/" ;;/);
    const pw = fs.readFileSync(path.join(REPO, 'e2e', 'playwright.config.ts'), 'utf8');
    expect(pw).toMatch(/trace: RECORD\.trace,/);
    expect(pw).toMatch(/video: RECORD\.video,/);
  });

  it('records a test only when it fails, on its second attempt, and keeps the line red (#194)', () => {
    // ⚠ The build host on 2026-10-15, the whole suite on Chromium: recording
    // every test, the line's one Playwright worker grew to 3.4 GiB and the
    // line held 7.15; recording nothing, 4.15 (the worker 1.2 at its end).
    expect(e2eRecordOf(undefined)).toBe('retry');
    expect(e2eRecordOf('')).toBe('retry');
    expect(e2eRecordOf('failures')).toBe('failures');
    expect(() => e2eRecordOf('all')).toThrow(/CHAIN_E2E_RECORD/);
    expect(runMjs).toMatch(/e2eRecord: e2eRecordOf\(env\.CHAIN_E2E_RECORD\),/);
    expect(runMjs).toMatch(/\.\.\.\(k\.results \? \{ E2E_RECORD: c\.e2eRecord \} : \{\}\),/);

    // retry: nothing on a first attempt; a failed test once more, recorded;
    // a test that passes only then is flaky, and a flaky test fails the run.
    expect(recordSettings('retry')).toEqual({
      mode: 'retry', retries: 1, failOnFlakyTests: true, trace: 'on-first-retry', video: 'on-first-retry',
    });
    // failures (a person's run, GitHub's): every test recorded, a failure's
    // first attempt on record (task #81), as before.
    expect(recordSettings(undefined)).toEqual({
      mode: 'failures', retries: 0, failOnFlakyTests: false, trace: 'retain-on-failure', video: 'retain-on-failure',
    });
    expect(recordSettings('', { ci: true }).retries).toBe(1);
    expect(() => recordSettings('everything')).toThrow(/E2E_RECORD/);
    const pw = fs.readFileSync(path.join(REPO, 'e2e', 'playwright.config.ts'), 'utf8');
    expect(pw).toMatch(/const RECORD = recordSettings\(process\.env\.E2E_RECORD, \{ ci: !!process\.env\.CI \}\);/);
    expect(pw).toMatch(/retries: RECORD\.retries,\n\s*failOnFlakyTests: RECORD\.failOnFlakyTests,/);
  });

  it("gives a Playwright line a tmpfs /tmp of its own size: the browser's profile, the server's data directory, Chromium's shared memory", () => {
    // ⚠ The build host's night of 2026-10-09: everything the Firefox line
    // wrote (11.8 GB) went under /tmp - its contexts' Cache API storage, its
    // profile, the server's index and database, the specs' storages - with 74
    // fsyncs a second; the Chromium line wrote its shared memory files
    // (Playwright's --disable-dev-shm-usage) and the server's. The same 125
    // Firefox tests wrote 2.11 GiB with /tmp on the disk and nothing on this
    // tmpfs, in 4 min 19 s against 7 min 51 s.
    for (const k of ['local', 'nopub', 's3']) expect(KIND[k].browserTmp, k).toBe(true);
    for (const k of ['cypress', 'go', 'race', 'web', 'build', 'docs', 'e2etsc']) {
      expect(KIND[k].browserTmp, k).toBeFalsy();
    }
    // One /tmp mount a container: docker refuses a second at the same point.
    for (const [name, k] of Object.entries(KIND)) expect(Boolean(k.tmp && k.browserTmp), name).toBe(false);
    expect(runMjs).toMatch(/browserTmpGb: num\('CHAIN_BROWSER_TMPFS_GB', 6\)/);
    expect(runMjs).toContain(
      "if (k.browserTmp && c.browserTmpGb > 0) tmp.push('--tmpfs', `/tmp:rw,exec,nosuid,nodev,size=${c.browserTmpGb}g,mode=1777`);",
    );
    // The mounts go before the image: everything after it is the job's command.
    const args = runMjs.slice(runMjs.indexOf('  containerArgs(job) {'));
    expect(args.indexOf('...tmp, ...user, ...mounts')).toBeLessThan(args.indexOf("c.images[k.image], 'bash'"));
    const example = fs.readFileSync(path.join(CHAIN, 'chain.env.example'), 'utf8');
    expect(example).toMatch(/^# CHAIN_BROWSER_TMPFS_GB=6$/m);
  });

  it('gives the shots job the same tmpfs /tmp: the same harness, and it runs the binary it builds from there', () => {
    // Two nights before 2026-10-10: the shots job wrote 1.3 and 1.43 GiB
    // (Chromium, a filex server a scene). What it writes besides its pictures
    // is under /tmp: its run directory - the stamped binary, each scene's
    // server data - the browser's profile and Chromium's shared memory.
    expect(KIND.shots.browserTmp).toBe(true);
    expect(KIND.shots.tmp).toBeFalsy();
    const shotsMjs = fs.readFileSync(path.join(REPO, 'scripts', 'shots.mjs'), 'utf8');
    expect(shotsMjs).toContain('runDir = fs.mkdtempSync(path.join(os.tmpdir(), RUN_PREFIX));');
    expect(shotsMjs).toContain("runBin = path.join(runDir, IS_WIN ? 'filex.exe' : 'filex');");
    // So the tmpfs must let it run what is there (exec), as the disk did.
    expect(runMjs).toContain('`/tmp:rw,exec,nosuid,nodev,size=${c.browserTmpGb}g,mode=1777`');
    // The pictures stay in the tree and are copied to the run, as before.
    const shotsSh = fs.readFileSync(path.join(CHAIN, 'job', 'shots.sh'), 'utf8');
    expect(shotsSh).toContain('[ -d "$REL" ] && cp -a "$REL/." "$OUT/screenshots/"');
    // Still a heavy writer to the scheduler until a night measures it again.
    expect(ioOf({ name: 'shots', kind: 'shots', args: [] })).toBe('heavy');
  });

  it('starts one pool job per CHAIN_START_GAP_S, and none while the host is stalled (for at most CHAIN_PSI_WAIT_MIN)', () => {
    expect(runMjs).toMatch(/const picks = this\.trackWaiting \? \[\] : pickJobs\(\{ ready, running: runningPool, budget, ceiling, maxJobs: this\.cfg\.poolMax, ioMax: this\.cfg\.ioHeavyMax, ioHeld \}\);/);
    expect(runMjs).toMatch(/if \(picks\.length && this\.admit\(\)\) \{/);
    expect(runMjs).toMatch(/if \(this\.cfg\.startGapS > 0\) break;/);
    expect(runMjs).toMatch(/memMax: num\('CHAIN_PSI_MEM_MAX', 0\.1\)/);
    expect(runMjs).toMatch(/if \(held < waitMin \* 60_000\) return false;/);
  });

  it('runs one heavy writer at a time unless CHAIN_IO_HEAVY_MAX says otherwise, and records how long the round waited for the disk', () => {
    expect(runMjs).toMatch(/ioHeavyMax: num\('CHAIN_IO_HEAVY_MAX', 1\)/);
    expect(runMjs).toMatch(/ioWaitMin: num\('CHAIN_IO_WAIT_MIN', 45\)/);
    // The round's line holds the pool's heavy jobs back from the moment the
    // round turns to it, and waits for the heavy ones running before it starts.
    expect(runMjs).toMatch(/this\.trackIo = job\.io === 'heavy';\n[^\n]*await this\.cool\(job\);\n\s*await this\.trackMemory\(job\);\n\s*await this\.trackDisk\(job\);\n\s*await this\.startJob\(job, 'e2e'\);\n\s*this\.trackIo = false;/);
    expect(runMjs).toMatch(/const ioHeld = this\.trackIo \? 1 : 0;/);
    expect(runMjs).toMatch(/io_wait_secs: Math\.round\(h\.ioWaitMs \/ 1000\)/);
    expect(runMjs).toMatch(/return \{ memGb, trackGb, trackShares, dbGb, poolMax: cfg\.poolMax, ioMax: cfg\.ioHeavyMax \};/);
  });

  it('waits for a cool disk at most CHAIN_TEMP_WAIT_TOTAL_MIN in a whole run', () => {
    // The night of 2026-10-07 read a sensor that stayed at 85-90 C while the
    // pool wrote: every Playwright line would have waited its 30 min.
    expect(runMjs).toMatch(/totalMin: num\('CHAIN_TEMP_WAIT_TOTAL_MIN', 30\)/);
    expect(runMjs).toMatch(/Math\.min\(waitMin \* 60_000, totalMin \* 60_000 - this\.hostState\.tempWaitMs\)/);
  });
});

describe('a nightly run, replayed with the same minutes', () => {
  const nightly = buildPlan({ profile: 'nightly', lists, src: REPO });
  const b = budgetOf(nightly);
  const sim = simulate(nightly, { ...b, minutes: expectedMinutes });
  const at = (name: string) => sim.timeline.find((e: { name: string }) => e.name === name);

  it('holds the browser round to the same share as the full run: the extras weigh no more than an engine', () => {
    expect(trackWeight(nightly.track)).toBe(trackWeight(full.track));
    expect(sim.peakGb).toBeLessThanOrEqual(10 + 1e-9);
  });

  it('runs nothing that left the profile, and ends when full would (#365, #367)', () => {
    for (const gone of ['shots', 'realenv', 's3-live', 'ds-go']) expect(at(gone), gone).toBeUndefined();
    expect(sim.wall).toBe(simulate(full, { ...budgetOf(full), minutes: expectedMinutes }).wall);
  });

  it('ends within 3 h 30 min: started at 22:00 UTC it is over before a window at 01:45 UTC, less a 15 min margin', () => {
    // scripts/chain/nightly.env.example's NIGHTLY_QUIET keeps the Monday
    // morning clear (a weekly round on the same host at 02:00 UTC).
    expect(sim.wall).toBeLessThanOrEqual(210);
  });
});

describe('a browser round cut into parts', () => {
  const cut = buildPlan({
    profile: 'full',
    src: REPO,
    lists: { ...lists, e2e: parseE2eList([1, 2, 3, 4].map((i) => `chromium-${i} local chromium 1 --shard ${i}/4`).join('\n')) },
  });
  const e2eSh = fs.readFileSync(path.join(CHAIN, 'job', 'e2e.sh'), 'utf8');
  const runMjs = fs.readFileSync(path.join(CHAIN, 'run.mjs'), 'utf8');

  it("expects each part to take its share of the engine's minutes", () => {
    for (const t of cut.track) expect(t.expect, t.name).toBe(6);
  });

  it('gives every line a port of its own for the Document Server to call back on', () => {
    expect(cut.track.map((t: { index: number }) => t.index)).toEqual([0, 1, 2, 3]);
    expect(runMjs).toMatch(/PORT: String\(c\.e2ePort \+ \(job\.index \?\? 0\)\)/);
  });

  it("clears and keeps only the part's own output (lesson #1118)", () => {
    // Playwright empties its output directory when a run starts, and e2e/run.mjs
    // gives a part test-results/shard-i-of-N and .artifacts/shard-i-of-N for
    // that reason: a job that cleared the shared directories would delete
    // another part's traces mid-run.
    expect(e2eSh).toContain('rm -rf "e2e/test-results/$LABEL" "e2e/.artifacts/$LABEL"');
    expect(e2eSh).not.toMatch(/rm -rf e2e\/test-results(\s|$)/m);
    expect(e2eSh).not.toMatch(/rm -rf[^\n]*e2e\/\.artifacts(\s|$)/m);
    expect(e2eSh).toMatch(/! -name 'shard-\*'/);
  });
});

describe('run.mjs settings', () => {
  it('reads KEY=VALUE files without expanding anything', () => {
    expect(
      parseEnvFile('# c\nexport A=1\nB="x y"\nC=max(t{chip=~".*nvme.*"})\nD=$HOME\n'),
    ).toEqual({ A: '1', B: 'x y', C: 'max(t{chip=~".*nvme.*"})', D: '$HOME' });
    expect(() => parseEnvFile('not a pair')).toThrow(/KEY=VALUE/);
  });
});

describe('the docker shim of the S3 run', () => {
  const shim = fs.readFileSync(path.join(CHAIN, 'shim', 'docker'), 'utf8');
  const runMjs = fs.readFileSync(path.join(REPO, 'e2e', 'run.mjs'), 'utf8');

  it('expects the credentials e2e/run.mjs starts the gateway with', () => {
    const access = /const access = '([^']+)'/.exec(runMjs)?.[1];
    const secret = /const secret = '([^']+)'/.exec(runMjs)?.[1];
    expect(access && secret).toBeTruthy();
    expect(shim).toContain(`ROOT_ACCESS_KEY=${access}`);
    expect(shim).toContain(`ROOT_SECRET_KEY=${secret}`);
  });

  it('is made executable by the job, not by the checkout', () => {
    // ⚠ The public export does not keep the executable bit (e2e/realenv/run.sh
    // is 100755 here and 100644 there, measured 2026-10-06), and the chain's
    // directory is mounted read-only: a shim put on PATH as it is checked out
    // is "Permission denied" in the public tree, and --s3 fails at its first
    // `docker version`.
    const e2e = fs.readFileSync(path.join(CHAIN, 'job', 'e2e.sh'), 'utf8');
    expect(e2e).toMatch(/chmod 755 \/tmp\/chain-shim\/docker/);
    expect(e2e).not.toMatch(/PATH="\/w\/chain\/shim/);
  });
});

describe('the web job lints web: an error turns it red, warnings do not (#471)', () => {
  // ⚠ #468 (2026-12-10): four ESLint errors sat on main because no gate ran
  // ESLint - vitest passed them - and the first outside contributor who ran
  // `pnpm run lint` found them. About 5100 warnings stand beside them, which
  // must not turn the job red.
  const webSh = fs.readFileSync(path.join(CHAIN, 'job', 'web.sh'), 'utf8').replace(/\r\n/g, '\n');
  const bash = findBash();
  const WARNINGS = [
    '',
    '/w/src/web/src/views/Users.vue',
    "  12:9  warning  'x' is assigned a value but never used  @typescript-eslint/no-unused-vars",
    '  40:1  warning  Unexpected any. Specify a different type   @typescript-eslint/no-explicit-any',
    '',
    '✖ 2 problems (0 errors, 2 warnings)',
    '',
  ].join('\n');
  const AN_ERROR = [
    '',
    '/w/src/web/src/views/Users.vue',
    "  12:9  warning  'x' is assigned a value but never used  @typescript-eslint/no-unused-vars",
    '',
    '/w/src/web/tests/components/a.test.ts',
    '  25:7  error  Spaces are hard to count. Use {2}  no-regex-spaces',
    '',
    '✖ 2 problems (1 error, 1 warning)',
    '',
  ].join('\n');

  // web.sh after `use_pnpm`, in a scratch tree, with pnpm a stand-in that
  // prints the ESLint output given (from a file: byte for byte, the tally's
  // mark too) and exits LINT_RC for `pnpm run lint`, and passes everything
  // else (vitest, the builds, vue-tsc, the desktop checks).
  function runWebJob(lintOut: string, lintRc: number) {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-chain-web-'));
    try {
      for (const d of ['web', 'packages/core', 'desktop', 'out']) fs.mkdirSync(path.join(dir, d), { recursive: true });
      fs.writeFileSync(path.join(dir, 'lint.txt'), lintOut);
      const body = webSh.slice(webSh.indexOf('\nuse_pnpm\n') + '\nuse_pnpm\n'.length);
      const script = [
        'set -u',
        'set -f',
        'OUT="$PWD/out"',
        'FIXTURE="$PWD/lint.txt"',
        'summary() { echo "SUMMARY $*"; }',
        'pnpm() { if [ "$*" = "run lint" ]; then cat "$FIXTURE"; return "$LINT_RC"; fi; return 0; }',
        body,
      ].join('\n');
      const r = spawnSync(bash!, ['-c', script], {
        cwd: dir,
        encoding: 'utf8',
        env: { ...process.env, LINT_RC: String(lintRc) },
        windowsHide: true,
      });
      const stdout = (r.stdout ?? '').replace(/\r\n/g, '\n');
      const lintFile = fs.readFileSync(path.join(dir, 'out', 'web-lint.out'), 'utf8');
      return { status: r.status, stdout, stderr: r.stderr, lintFile, summary: stdout.split('\n').find((l) => l.startsWith('SUMMARY ')) };
    } finally {
      fs.rmSync(dir, { recursive: true, force: true });
    }
  }

  it("runs web's own lint script, the one CONTRIBUTING asks for, and it has no --max-warnings", () => {
    expect(webSh).toContain('(cd web && pnpm run lint > "$OUT/web-lint.out" 2>&1); weblint=$?');
    const pkg = JSON.parse(fs.readFileSync(path.join(REPO, 'web', 'package.json'), 'utf8'));
    expect(pkg.scripts.lint).toBe('eslint .');
    expect(fs.readFileSync(path.join(REPO, 'docs', 'CONTRIBUTING.md'), 'utf8')).toContain('`pnpm run lint`');
  });

  it('stays green on warnings alone and says how many there were', () => {
    const r = runWebJob(WARNINGS, 0);
    expect(r.status, r.stderr).toBe(0);
    expect(r.lintFile).toBe(WARNINGS);
    expect(r.summary).toBe('SUMMARY vitest=0 () core-build=0 core-vue-tsc=0 web-vue-tsc=0 web-lint=0 (0 errors, 2 warnings) desktop-tsc=0 desktop-test=0');
    expect(r.stdout).toContain('eslint: exit 0 (0 errors, 2 warnings)');
    expect(r.stdout).not.toContain('Users.vue');
  });

  it('turns red on an error and shows it under its file, without the warnings', () => {
    const r = runWebJob(AN_ERROR, 1);
    expect(r.status).toBe(1);
    expect(r.summary).toBe('SUMMARY vitest=0 () core-build=0 core-vue-tsc=0 web-vue-tsc=0 web-lint=1 (1 error, 1 warning) desktop-tsc=0 desktop-test=0');
    expect(r.stdout).toContain('/w/src/web/tests/components/a.test.ts\n  25:7  error  Spaces are hard to count. Use {2}  no-regex-spaces\n');
    expect(r.stdout).not.toContain('Users.vue');
  });

  it('turns red when ESLint itself fails, with no tally to show', () => {
    const r = runWebJob('Oops! Something went wrong! :(\n', 2);
    expect(r.status).toBe(1);
    expect(r.summary).toBe('SUMMARY vitest=0 () core-build=0 core-vue-tsc=0 web-vue-tsc=0 web-lint=2 desktop-tsc=0 desktop-test=0');
    expect(r.stdout).toContain('eslint: exit 2\n');
  });
});
