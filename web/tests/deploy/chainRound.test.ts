// The test round (scripts/chain/run.sh round): several arms of the chain side
// by side, and no starting over after a red.
//
// ⚠ Why this exists (#627): through 0.75.0 a red meant the whole list again,
// and the scripts that avoided it were written by hand on a rented server.
// What must hold: what passed is not run again after a fix; the last pass runs
// what is green only on an earlier commit, and nothing else; and a step that
// did not run is named and never lets the list be called green.

import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterAll, describe, expect, it } from 'vitest';

import { buildPlan, loadLists, pickPlan, planJson, splitRound } from '../../../scripts/chain/plan.mjs';
import { EXIT, armShares, assignArms, currentCycle, defaultArms, matcher, parseLedger, report, reportText, resultEntries, selectSteps, standings } from '../../../scripts/chain/round-lib.mjs';
import { APPS_SH, FINISH_SH, PREPARE_SH, parseInstallArgs, parseRoundArgs } from '../../../scripts/chain/round.mjs';
import { appDirs } from '../../../scripts/chain/run.mjs';

const REPO = path.resolve(__dirname, '..', '..', '..');
const A = 'a'.repeat(40);
const B = 'b'.repeat(40);

type Step = { name: string; kind: string; lane: string; needs: string[]; expect: number; def: string };
const step = (name: string, over: Partial<Step> = {}): Step => ({ name, kind: 'go', lane: 'pool', needs: ['build'], expect: 5, def: `def-${name}`, ...over });
const steps: Step[] = [step('build', { kind: 'build', needs: [], expect: 3 }), step('web'), step('go-a'), step('go-b'), step('e2e-x', { kind: 'local', lane: 'track', expect: 20 })];
const all = steps.map((s) => s.name);
const round = (id: string, mode: string, sha: string, names: string[]) => ({ type: 'round', id, mode, sha, profile: 'full', arms: [{ arm: 1, steps: names }], steps });
const res = (id: string, sha: string, name: string, status = 'passed', over = {}) => ({ type: 'step', round: id, arm: 1, step: name, sha, def: `def-${name}`, status, exit: status === 'passed' ? 0 : 1, secs: 9, summary: '', ...over });

describe('what is left to run', () => {
  // Round 1 on A: go-a is red, the rest passes.
  const first = [round('r1', 'all', A, all), ...all.map((n) => res('r1', A, n, n === 'go-a' ? 'failed' : 'passed'))];
  const standing = (entries: object[], sha: string, of = steps) => standings({ steps: of, cycle: currentCycle(entries), sha });
  const pick = (mode: string, entries: object[], sha: string, only = '') => selectSteps({ mode, steps, standing: standing(entries, sha), only });

  it('after a fix, --resume runs the red alone, not what passed on the commit before', () => {
    expect(pick('resume', first, B)).toEqual(['go-a']);
  });

  it('--resume also runs what was skipped, stopped or never started', () => {
    const cut = [round('r1', 'all', A, all), res('r1', A, 'build'), res('r1', A, 'web', 'stopped'), res('r1', A, 'go-a', 'skipped')];
    expect(pick('resume', cut, A)).toEqual(['web', 'go-a', 'go-b', 'e2e-x']);
  });

  it('--final waits until every step has passed, then runs what is green on an earlier commit only', () => {
    expect(() => pick('final', first, B)).toThrow(/still open: go-a \(run --resume\)/);
    const fixed = [...first, round('r2', 'resume', B, ['build', 'go-a']), res('r2', B, 'build'), res('r2', B, 'go-a')];
    expect(pick('resume', fixed, B)).toEqual([]);
    expect(pick('final', fixed, B)).toEqual(['web', 'go-b', 'e2e-x']);
    expect(pick('final', fixed, B, 'e2e-.*')).toEqual(['e2e-x']);
  });

  it('a new cycle starts from nothing: the greens of the one before do not count', () => {
    expect(pick('resume', [...first, round('r9', 'all', B, all)], B)).toEqual(all);
  });

  it('a skipped attempt neither gives a green nor takes one away', () => {
    const s = standing([...first, round('r2', 'final', B, ['web']), res('r2', B, 'web', 'skipped')], B);
    expect(s.get('web')!.state).toBe('older');
    expect(s.get('web')!.attempt!.status).toBe('skipped');
  });

  it('a step whose tests changed is open again: its green was for other tests', () => {
    const moved = steps.map((s) => (s.name === 'go-b' ? { ...s, def: 'other' } : s));
    expect(standing(first, A, moved).get('go-b')!.state).toBe('changed');
  });

  it('a build that was red in one arm is red, whatever another arm said after it', () => {
    const s = standing([round('r1', 'all', A, all), res('r1', A, 'build', 'failed'), res('r1', A, 'build', 'passed', { arm: 2 })], A);
    expect(s.get('build')!.state).toBe('red');
  });

  it('--only matches whole names, takes several, and refuses a pattern that matches nothing', () => {
    expect(all.filter(matcher('go-.*, web'))).toEqual(['web', 'go-a', 'go-b']);
    expect(matcher('go')('go-a')).toBe(false);
    expect(pick('only', first, A, 'web')).toEqual(['web']);
    expect(() => pick('only', first, A, 'wbe')).toThrow(/matches no step/);
    expect(() => matcher('(')).toThrow(/--only \(/);
  });

  it('the ledger drops a last line a crash cut short, and refuses one in the middle', () => {
    expect(parseLedger('{"a":1}\n{"b"')).toEqual([{ a: 1 }]);
    expect(() => parseLedger('{"a"\n{"b":1}\n')).toThrow(/line 1/);
  });
});

describe('what the end says', () => {
  const say = (entries: object[], sha: string, gaps: string[] = []) => {
    const r = report({ steps, cycle: currentCycle(entries), sha, gaps });
    return { r, text: reportText(r, { profile: 'full' }) };
  };
  const green = [round('r1', 'all', A, all), ...all.map((n) => res('r1', A, n))];

  it('is green only with every step green on the one commit', () => {
    expect(say(green, A).r.verdict).toBe('green');
    expect(say(green, A).text).toContain('GREEN: 5 of 5 steps green on aaaaaaaaa');
    const b = say(green, B);
    expect(b.r.verdict).toBe('incomplete');
    expect(b.text).toContain('next: --final');
    expect(EXIT[b.r.verdict as keyof typeof EXIT]).toBe(4);
  });

  it('names a step that did not run and does not call the list green', () => {
    const { r, text } = say(green.filter((e) => !('step' in e) || e.step !== 'go-b'), A);
    expect(r.verdict).toBe('incomplete');
    expect(text).toMatch(/^go-b +NEVER PASSED .* DID NOT RUN$/m);
    expect(text).toContain('asked for in this round, and did not run to an end: go-b');
    expect(text).toContain('NOT GREEN YET: 4 of 5');
  });

  it('does not put an earlier round\'s words on a step that did not run in this one', () => {
    const { text } = say([...green.map((e) => ({ ...e, summary: 'tests=7' })), round('r2', 'only', B, ['web'])], B);
    expect(text).toMatch(/^web +green, other commit .* DID NOT RUN$/m);
  });

  it('names a step skipped because its build was red', () => {
    const { r, text } = say([round('r1', 'all', A, all), res('r1', A, 'build', 'failed'), res('r1', A, 'web', 'skipped', { summary: 'needs build' })], A);
    expect(r.verdict).toBe('red');
    expect(text).toMatch(/^web +NEVER PASSED .* SKIPPED {2}needs build$/m);
  });

  it('is not green while a setting lets tests skip themselves', () => {
    const { r, text } = say(green, A, ['CHAIN_REQUIRE_APPS=0: x']);
    expect(r.verdict).toBe('incomplete');
    expect(text).toContain('NOT COVERED: CHAIN_REQUIRE_APPS=0: x');
  });
});

describe("an arm's result", () => {
  const result = { sha: A, dirty_files: 0, jobs: [{ name: 'web', status: 'passed', exit: 0 }, { name: 'go-a', status: 'failed', exit: 137, summary: 'stopped' }, { name: 'go-b', status: 'running' }, { name: 'build', status: 'failed', exit: 1, summary: 'x' }] };
  it('a stopped step is not red, a running one is nothing yet', () => {
    const rows = resultEntries({ result, round: 'r1', arm: 2, sha: A, defs: { web: 'd' } });
    expect(rows.map((r) => [r.step, r.status])).toEqual([['web', 'passed'], ['go-a', 'stopped'], ['build', 'failed']]);
    expect(rows[0]).toMatchObject({ sha: A, def: 'd', arm: 2, round: 'r1' });
  });
  it('counts only on the commit asked for, in a clean tree', () => {
    expect(() => resultEntries({ result, round: 'r1', arm: 2, sha: B, defs: {} })).toThrow(/do not count/);
    expect(() => resultEntries({ result: { ...result, dirty_files: 1 }, round: 'r1', arm: 2, sha: A, defs: {} })).toThrow(/1 changed file/);
  });
});

describe('the arms', () => {
  const plan = planJson(buildPlan({ profile: 'full', lists: loadLists({}, { cwd: REPO }), env: { CHAIN_E2E_PARTS: '4' }, src: REPO }));
  const names = plan.steps.map((s) => s.name);
  const prepares = new Set(plan.steps.filter((s) => ['build', 'race-build'].includes(s.kind)).map((s) => s.name));

  it.each([1, 2, 3, 4, 8])('%i arms run every step of the full plan once, each with what it needs', (count) => {
    const arms = assignArms({ steps: plan.steps, chosen: names, count });
    const ran = arms.flatMap((a) => a.steps);
    expect([...new Set(ran)].sort()).toEqual([...names].sort());
    expect(ran.filter((n) => !prepares.has(n)).length).toBe(names.length - prepares.size);
    for (const a of arms) for (const n of a.steps) for (const need of plan.steps.find((s) => s.name === n)!.needs) expect(a.steps).toContain(need);
  });

  it('one step takes one arm, with its build; a build asked for alone still runs', () => {
    expect(assignArms({ steps, chosen: ['go-a'], count: 4 })).toEqual([{ arm: 1, steps: ['build', 'go-a'] }]);
    expect(assignArms({ steps, chosen: ['build'], count: 4 })).toEqual([{ arm: 1, steps: ['build'] }]);
  });

  it('share the processors without overlap, and refuse less memory than a build holds', () => {
    expect(armShares({ count: 3, cpus: 16, memGb: 48, buildGb: 5 }).map((s) => [s.cpuset, s.cpus, s.memGb])).toEqual([['0-4', 5, 16], ['5-9', 5, 16], ['10-15', 6, 16]]);
    expect(() => armShares({ count: 4, cpus: 16, memGb: 16, buildGb: 5 })).toThrow(/at most 3/);
    expect(defaultArms({ cpus: 32, memGb: 120 })).toBe(4);
    expect(defaultArms({ cpus: 4, memGb: 8 })).toBe(1);
  });
});

describe('the plan the steps come from', () => {
  const lists = loadLists({}, { cwd: REPO });
  const full = buildPlan({ profile: 'full', lists, src: REPO });

  it("--jobs keeps the jobs asked for and what they need, a line's port with it, and refuses an unknown name", () => {
    const last = full.track.at(-1)!;
    const p = pickPlan(full, ['race-handlers-1', last.name]);
    expect(p.partial).toBe(true);
    expect(p.pool.map((j: { name: string }) => j.name)).toEqual(['build', 'race-build-handlers', 'race-handlers-1']);
    expect(p.track.map((t: { index: number }) => t.index)).toEqual([last.index]);
    expect(() => pickPlan(full, ['docs', 'nope'])).toThrow(/nope/);
    expect(() => pickPlan(full, [])).toThrow(/names no job/);
  });

  it('CHAIN_E2E_PARTS cuts the whole-suite lines and leaves the narrowed ones', () => {
    const cut = splitRound(lists.e2e, 3);
    const chromium = cut.filter((t: { name: string }) => t.name.startsWith('chromium'));
    expect(chromium.map((t: { args: string[] }) => t.args)).toEqual([['--shard', '1/3'], ['--shard', '2/3'], ['--shard', '3/3']]);
    expect(cut.find((t: { name: string }) => t.name === 's3')).toEqual(lists.e2e.find((t: { name: string }) => t.name === 's3'));
    expect(() => buildPlan({ profile: 'full', lists, env: { CHAIN_E2E_PARTS: 'x' }, src: REPO })).toThrow(/CHAIN_E2E_PARTS=x/);
  });

  it("a step's digest follows its tests, not its place", () => {
    const def = (l: typeof lists) => new Map(planJson(buildPlan({ profile: 'full', lists: l, src: REPO })).steps.map((s: { name: string; def: string }) => [s.name, s.def]));
    const [head, ...rest] = lists.go;
    const now = def(lists);
    const then = def({ ...lists, go: [{ ...head, pkgs: [...head.pkgs, './internal/new'] }, ...rest] });
    expect(then.get(`go-${head.name}`)).not.toBe(now.get(`go-${head.name}`));
    expect(then.get('web')).toBe(now.get('web'));
  });
});

describe('the options', () => {
  it('reads them, and refuses what it does not know', () => {
    expect(parseRoundArgs([])).toMatchObject({ mode: 'all', profile: 'full' });
    expect(parseRoundArgs(['--only', 'web'])).toMatchObject({ mode: 'only', only: 'web' });
    expect(parseRoundArgs(['--resume', '--only', 'web', '--arms', '3'])).toMatchObject({ mode: 'resume', only: 'web', arms: 3 });
    expect(() => parseRoundArgs(['--resume', '--final'])).toThrow(/not both/);
    expect(() => parseRoundArgs(['--arms', '0'])).toThrow(/whole number/);
    expect(() => parseRoundArgs(['--skip'])).toThrow(/unknown option/);
  });
  it('install takes only a plain path: it goes into commands on the server', () => {
    expect(parseInstallArgs(['--ssh', 'root@server', '--root', '/srv/filex-round'])).toMatchObject({ commit: 'HEAD', packages: false });
    for (const bad of ['/srv', '/', 'srv/x', '/srv/a b', '/srv/$(id)', '/srv/../etc']) expect(() => parseInstallArgs(['--ssh', 's', '--root', bad])).toThrow(/--root/);
    expect(() => parseInstallArgs(['--ssh', 's', '--root', 'C:/Program Files/Git/srv/x'])).toThrow(/MSYS_NO_PATHCONV/);
    expect(() => parseInstallArgs(['--ssh', '-oProxyCommand=x', '--root', '/srv/x'])).toThrow();
  });
});

// The whole thing on Linux: run.sh, round.mjs and one real run.mjs an arm, on
// a small repository of its own, with a `docker` that runs nothing: a job is
// red when the commit's red.txt names it.
describe.skipIf(process.platform !== 'linux')('a round, from the first red to the green list', () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'chain-round-'));
  afterAll(() => fs.rmSync(dir, { recursive: true, force: true }));
  const repo = path.join(dir, 'repo');
  const jobs = path.join(dir, 'jobs.log');
  const DOCKER = `#!/bin/bash
last="\${@: -1}"
case "$1" in
  version) echo 1; exit 0 ;;
  ps) id="\${last##*=}"; [ -f "$FAKE_JOBS.$id" ] && echo "$id"; exit 0 ;;
  rm) [ -f "$FAKE_JOBS.$last" ] && kill "$(cat "$FAKE_JOBS.$last")"; exit 0 ;;
esac
[ "$1 $2" = "run --rm" ] || exit 0
src= job= run=
while [ $# -gt 0 ]; do
  case "$1" in
    -v) case "$2" in *:/w/src) src="\${2%:/w/src}" ;; esac ;;
    -e) case "$2" in JOB=*) job="\${2#JOB=}" ;; esac ;;
    --label) case "$2" in filex-chain-run=*) run="\${2#*=}" ;; esac ;;
  esac
  shift
done
echo "$job $(git -C "$src" log -1 --format=%s)" >> "$FAKE_JOBS"
if grep -qx "slow $job" "$src/red.txt"; then echo $$ > "$FAKE_JOBS.$run"; exec sleep 90; fi
if grep -qx "$job" "$src/red.txt"; then echo "SUMMARY broken"; exit 1; fi
echo "SUMMARY fine"
`;
  const gitIn = (cwd: string, ...args: string[]) => {
    const r = spawnSync('git', ['-c', 'user.name=t', '-c', 'user.email=t@example.com', '-c', 'commit.gpgsign=false', ...args], { cwd, encoding: 'utf8' });
    expect(r.status, r.stderr).toBe(0);
  };
  const commit = (subject: string, red: string) => {
    fs.writeFileSync(path.join(repo, 'red.txt'), `${subject}\n${red}\n`);
    gitIn(repo, 'add', '-A');
    gitIn(repo, 'commit', '-qm', subject);
  };
  const env = () => ({
    ...Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith('CHAIN_'))),
    PATH: [path.join(dir, 'bin'), path.dirname(process.execPath), process.env.PATH ?? ''].join(':'),
    FAKE_JOBS: jobs,
  });
  const go = (...given: Array<string | string[]>) => {
    fs.rmSync(jobs, { force: true });
    // A first argument that is a list goes in front of the command.
    const front = Array.isArray(given[0]) ? given[0] : [];
    const [cmd, ...args] = [...front, 'bash', path.join(repo, 'scripts/chain/run.sh'), 'round', '--env', path.join(dir, 'chain.env'), ...given.flat().slice(front.length)];
    const r = spawnSync(cmd, args, { cwd: dir, encoding: 'utf8', env: env() as NodeJS.ProcessEnv, timeout: 110_000 });
    const ran = fs.existsSync(jobs) ? fs.readFileSync(jobs, 'utf8').trim().split('\n') : [];
    return { code: r.status, out: `${r.stdout}\n${r.stderr}`, ran: [...new Set(ran)].sort() };
  };

  it('sets the repository up', () => {
    for (const d of ['scripts/chain', 'scripts/lib', 'scripts/release']) fs.cpSync(path.join(REPO, d), path.join(repo, d), { recursive: true });
    for (const f of ['backend/go.mod', 'pnpm-lock.yaml', 'e2e/lib/s3server.mjs', 'scripts/test-shards.json']) {
      fs.mkdirSync(path.dirname(path.join(repo, f)), { recursive: true });
      fs.copyFileSync(path.join(REPO, f), path.join(repo, f));
    }
    fs.mkdirSync(path.join(dir, 'bin'));
    fs.writeFileSync(path.join(dir, 'bin', 'docker'), DOCKER, { mode: 0o755 });
    fs.mkdirSync(path.join(dir, 'go', 'bin'), { recursive: true });
    fs.writeFileSync(path.join(dir, 'go', 'bin', 'go'), '');
    fs.writeFileSync(path.join(dir, 'go.lst'), 'a - ./a\nb - ./b\n');
    fs.writeFileSync(path.join(dir, 'race.lst'), 'h ^(TestH)$ ./h\n');
    fs.writeFileSync(path.join(dir, 'e2e.lst'), 'cypress cypress - 0\n');
    const s = { CHAIN_ROOT: `${dir}/root`, CHAIN_GOROOT: `${dir}/go`, CHAIN_GO_LIST: `${dir}/go.lst`, CHAIN_RACE_LIST: `${dir}/race.lst`, CHAIN_E2E_LIST: `${dir}/e2e.lst`,
      CHAIN_GO_USER: `${process.getuid!()}:${process.getgid!()}`, CHAIN_START_GAP_S: 0, CHAIN_PSI_MEM_MAX: 0, CHAIN_PSI_IO_MAX: 0, CHAIN_MEM_WAIT_MIN: 0, CHAIN_MEM_RESERVE_GB: 0 };
    fs.writeFileSync(path.join(dir, 'chain.env'), Object.entries(s).map(([k, v]) => `${k}=${v}\n`).join(''));
    gitIn(dir, 'init', '-q', repo);
  });

  const two = ['--arms', '2', '--cpus', '2', '--mem', '40'];

  it('refuses to carry on where nothing was started', () => {
    commit('one', 'go-b');
    const r = go('--resume', ...two);
    expect(r.code, r.out).toBe(2);
    expect(r.out).toContain('no round to carry on');
  }, 120_000);

  it('runs every step in two arms, names the red one, and exits 1', () => {
    const r = go(...two);
    expect(r.code, r.out).toBe(1);
    expect(r.ran.map((j) => j.split(' ')[0])).toEqual(['build', 'desktop', 'docs', 'e2e-cypress', 'e2etsc', 'go-a', 'go-b', 'migrate', 'race-build-h', 'race-h', 'shards-check', 'web']);
    expect(r.out).toContain('arm 2 (cpus 1, 20 GiB)');
    expect(r.out).toMatch(/^RED: go-b$/m);
  }, 120_000);

  it('after the fix, --resume runs the red one (and its build) alone; the list is not green yet', () => {
    commit('two', '');
    const r = go('--resume', ...two);
    expect(r.ran, r.out).toEqual(['build two', 'go-b two']);
    expect(r.code).toBe(4);
    expect(r.out).toContain('next: --final');
  }, 120_000);

  it('--final runs what is green on the commit before, not go-b, and the list is green', () => {
    const r = go('--final', ...two);
    expect(r.ran.filter((j) => !j.endsWith(' two')), r.out).toEqual([]);
    expect(r.ran.map((j) => j.split(' ')[0])).toEqual(['build', 'desktop', 'docs', 'e2e-cypress', 'e2etsc', 'go-a', 'migrate', 'race-build-h', 'race-h', 'shards-check', 'web']);
    expect(r.code, r.out).toBe(0);
    expect(r.out).toContain('GREEN: 12 of 12 steps green');
    const again = go('--summary');
    expect(again.code, again.out).toBe(0);
    expect(again.ran).toEqual([]);
  }, 120_000);

  it('a red build: every step after it is SKIPPED by name, and the list is red', () => {
    commit('three', 'build');
    const r = go(...two);
    expect(r.code, r.out).toBe(1);
    expect(r.ran).toEqual(['build three']);
    expect(r.out).toMatch(/^web +NEVER PASSED .* SKIPPED {2}needs build$/m);
  }, 120_000);

  it('a round that is stopped: the step it cut is STOPPED, not red, and --resume takes it', () => {
    commit('four', 'slow go-a');
    const r = go(['timeout', '--preserve-status', '20'], '--only', 'go-a', ...two);
    expect(r.code, r.out).toBe(130);
    expect(r.out).toMatch(/^go-a +NEVER PASSED .* STOPPED/m);
    expect(r.out).not.toMatch(/^RED: /m);
    commit('five', '');
    const next = go('--resume', '--only', 'go-.*', ...two);
    expect(next.ran, next.out).toEqual(['build five', 'go-a five', 'go-b five']);
    expect(next.code).toBe(4);
  }, 180_000);

  it('install writes scripts that bash reads, and a starter that carries its options', () => {
    for (const s of [PREPARE_SH, FINISH_SH, APPS_SH]) expect(spawnSync('bash', ['-n'], { input: s, encoding: 'utf8' }).status).toBe(0);
    const root = path.join(dir, 'server');
    gitIn(dir, 'clone', '-q', repo, path.join(root, 'filex'));
    const r = spawnSync('bash', ['-s', '--', root, 'HEAD'], { input: FINISH_SH, encoding: 'utf8' });
    expect(r.status, r.stderr).toBe(0);
    expect(fs.readFileSync(path.join(root, 'round'), 'utf8')).toBe(
      `#!/bin/bash\nexport PATH="${root}/bin:$PATH" CHAIN_ROOT="\${CHAIN_ROOT:-${root}/chain}" CHAIN_APPS_DIR="\${CHAIN_APPS_DIR:-${root}/apps}"\nexec bash "${root}/filex/scripts/chain/run.sh" round "$@"\n`,
    );
  }, 60_000);

  it('install fetches the apps, and a download that fails leaves the last set', () => {
    const root = path.join(dir, 'server');
    const prep = path.join(root, 'filex/scripts/ci/browser-prep.mjs');
    fs.mkdirSync(path.dirname(prep), { recursive: true });
    const fetched = (body: string) => {
      fs.writeFileSync(prep, `import fs from 'node:fs';\nconst [, , what, to] = process.argv;\nif (what !== 'apps') process.exit(2);\nfs.mkdirSync(to + '/sign', { recursive: true });\n${body}`);
      return spawnSync('bash', ['-s', '--', root], { input: APPS_SH, encoding: 'utf8' });
    };
    expect(fetched("fs.writeFileSync(to + '/sign/filex-app.json', '{}');").status).toBe(0);
    expect(fetched('process.exit(1);').status).not.toBe(0);
    const apps = path.join(root, 'apps');
    expect(fs.existsSync(path.join(apps, 'sign/filex-app.json'))).toBe(true);
    // A server whose folder is a link is the same server.
    const link = path.join(dir, 'link');
    fs.symlinkSync(root, link);
    fs.writeFileSync(prep, `import fs from 'node:fs';\nimport { pathToFileURL } from 'node:url';\nif (pathToFileURL(process.argv[1]).href === import.meta.url) fs.mkdirSync(process.argv[3], { recursive: true });`);
    expect(spawnSync('bash', ['-s', '--', link], { input: APPS_SH, encoding: 'utf8' }).status).toBe(0);
    fs.mkdirSync(path.join(apps, 'sign'));
    fs.writeFileSync(path.join(apps, 'sign/filex-app.json'), '{}');
    // What the starter names is found there; an app's own setting wins.
    expect(appDirs({ CHAIN_APPS_DIR: apps })).toMatchObject({ sign: path.join(apps, 'sign'), convert: '' });
    expect(appDirs({ CHAIN_APPS_DIR: apps, CHAIN_SIGN_APP_DIR: '/mine' }).sign).toBe('/mine');
    expect(appDirs({}).sign).toBe('');
  });
});
