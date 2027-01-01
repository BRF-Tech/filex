#!/usr/bin/env node
// The test chain on a server of its own, in several arms side by side, and
// without starting over after a red: docs/CONTRIBUTING.md -> "The whole chain
// on a throwaway server". What it decides is in round-lib.mjs; each arm is one
// scripts/chain/run.mjs (its budget, its sidecars, its result.json) on a
// checkout of its own, because the jobs of a run write into their tree.
//
// Under $CHAIN_ROOT/round/:
//   ledger.jsonl          every round and every step's result, with its commit
//   arms/<n>/src          the arm's checkout; arms/<n>/runs/<id>/ its runs
//   rounds/<id>/          summary.txt, summary.json, arm-<n>.log
//
// Started by run.sh, which holds the lock for the whole round:
//   bash scripts/chain/run.sh round --help

import { spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { postNotify } from '../lib/notify.mjs';
import { CHAIN_DIR, PROFILES, WEIGHTS } from './plan.mjs';
import { EXIT, armShares, assignArms, currentCycle, defaultArms, parseLedger, report, reportText, resultEntries, selectSteps, standings } from './round-lib.mjs';
import { environment, hookLines, settings } from './run.mjs';
import { hostBudget } from './schedule.mjs';

const REPO = path.resolve(CHAIN_DIR, '..', '..');

const USAGE = `usage: bash scripts/chain/run.sh round [options]
       node scripts/chain/round.mjs install --ssh HOST --root DIR [--commit REV] [--packages]

A round runs the chain's steps in several arms and writes each step's result,
with its commit, to a ledger. The steps are the plan's at the commit.

  (nothing)        every step, a new cycle
  --resume         only what has no green in this cycle yet, on any commit
  --final          once everything has passed: on this commit, the steps whose
                   green is on an earlier one
  --only PATTERN   only the steps whose whole name matches (a regular
                   expression; commas separate several); with --resume or
                   --final, of those
  --summary        where every step stands; runs nothing
  --plan           the steps this round would run, by arm; runs nothing

  --commit REV     the commit to test (default: the source's HEAD)
  --src DIR        the repository to take it from (default: the one this file is in)
  --arms N         arms side by side (default: by processors and memory, at most 4)
  --cpus N         processors to share out (default: all)
  --mem GB         memory to share out (default: what is available, less the reserve)
  --max-min N      stop the round after N minutes; --resume carries on
  --profile P      ${PROFILES.join(', ')} (default: full)
  --env FILE       the chain's settings file (scripts/chain/chain.env.example)

Exit: 0 every step green on the commit; 1 a step red; 4 nothing red, but a step
is missing or its green is on an earlier commit; 2 a setup error; 130 stopped;
run.sh: 3 the lock was not free.

install sends a commit to a server (over ssh, with git push), checks that it
has what a round needs, and writes DIR/round, which starts one there.
--packages lets it install Docker and git with apt first. The apps the browser
steps install are fetched into DIR/apps, from their latest releases.`;

export function parseRoundArgs(argv) {
  const a = { profile: 'full', mode: 'all' };
  const modes = [];
  for (let i = 0; i < argv.length; i += 1) {
    const k = argv[i];
    const val = () => {
      const v = argv[i + 1];
      if (v === undefined || v.startsWith('--')) throw new Error(`${k} needs a value`);
      i += 1;
      return v;
    };
    const count = () => {
      const v = val();
      if (!/^[1-9]\d*$/.test(v)) throw new Error(`${k} ${v}: a whole number, 1 or more`);
      return Number(v);
    };
    if (k === '--resume' || k === '--final') modes.push(k.slice(2));
    else if (k === '--only') a.only = val();
    else if (k === '--summary') a.summary = true;
    else if (k === '--plan') a.plan = true;
    else if (k === '--commit') a.commit = val();
    else if (k === '--src') a.src = val();
    else if (k === '--arms') a.arms = count();
    else if (k === '--cpus') a.cpus = count();
    else if (k === '--mem') a.mem = count();
    else if (k === '--max-min') a.maxMin = count();
    else if (k === '--profile') a.profile = val();
    else if (k === '--env') a.env = val();
    else if (k === '--print-lock') a.printLock = true;
    else if (k === '--print-hooks') a.printHooks = true;
    else if (k === '--help' || k === '-h') a.help = true;
    else throw new Error(`unknown option ${k}`);
  }
  if (modes.length > 1) throw new Error('--resume or --final, not both');
  if (modes.length) a.mode = modes[0];
  else if (a.only) a.mode = 'only';
  if (!PROFILES.includes(a.profile)) throw new Error(`--profile ${a.profile}: one of ${PROFILES.join(', ')}`);
  return a;
}

export function parseInstallArgs(argv) {
  const a = { commit: 'HEAD', packages: false };
  for (let i = 0; i < argv.length; i += 1) {
    const k = argv[i];
    if (k === '--packages') a.packages = true;
    else if (['--ssh', '--root', '--commit'].includes(k) && argv[i + 1] && !argv[i + 1].startsWith('-')) {
      a[k.slice(2)] = argv[i + 1];
      i += 1;
    } else throw new Error(`install: unknown option, or no value: ${k}`);
  }
  if (!a.ssh || !/^[\w.@-]+$/.test(a.ssh)) throw new Error('install: --ssh HOST, a name your ssh knows, or user@host');
  if (/^[A-Za-z]:/.test(a.root ?? '')) throw new Error(`install: --root ${a.root}: Git Bash rewrites an argument that starts with /; set MSYS_NO_PATHCONV=1`);
  // It goes into commands on the server: a plain path at least two levels deep.
  if (!a.root || !/^(\/[A-Za-z0-9_][\w.-]*){2,}$/.test(a.root)) throw new Error('install: --root DIR, an absolute path on the server of two levels or more, letters, digits and . _ - only');
  return a;
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

/** git, on trees another user may own (a server's checkout, a container's leavings). */
function git(args, opts = {}) {
  const env = { ...process.env, GIT_CONFIG_COUNT: '1', GIT_CONFIG_KEY_0: 'safe.directory', GIT_CONFIG_VALUE_0: '*' };
  const r = spawnSync('git', args, { encoding: 'utf8', maxBuffer: 64 * 1024 * 1024, windowsHide: true, env, ...opts });
  if (r.status !== 0) throw new Error(`git ${args.join(' ')}: ${(r.stderr || r.error?.message || `exit ${r.status}`).trim()}`);
  return r.stdout.trim();
}

function memAvailableGb() {
  try {
    return Number(/^MemAvailable:\s+(\d+) kB/m.exec(fs.readFileSync('/proc/meminfo', 'utf8'))[1]) / 1048576;
  } catch {
    return os.freemem() / 2 ** 30;
  }
}

class Round {
  constructor(args, env, envFile) {
    this.args = args;
    this.env = env;
    this.envFile = envFile;
    this.cfg = settings(env, { src: args.src });
    this.dir = path.join(this.cfg.root, 'round');
    this.ledgerFile = path.join(this.dir, 'ledger.jsonl');
    this.children = new Map();
    this.stopping = '';
    this.gaps = this.cfg.requireApps ? [] : ['CHAIN_REQUIRE_APPS=0: a browser spec whose app is missing skips itself'];
  }

  ledger() {
    return fs.existsSync(this.ledgerFile) ? parseLedger(fs.readFileSync(this.ledgerFile, 'utf8')) : [];
  }

  append(entries) {
    if (!entries.length) return;
    // A line a crash cut short goes first, or the next one would be glued to it.
    const old = fs.existsSync(this.ledgerFile) ? fs.readFileSync(this.ledgerFile, 'utf8') : '';
    if (old && !old.endsWith('\n')) fs.truncateSync(this.ledgerFile, Buffer.byteLength(old.slice(0, old.lastIndexOf('\n') + 1)));
    fs.appendFileSync(this.ledgerFile, entries.map((e) => `${JSON.stringify(e)}\n`).join(''));
  }

  armDir(n) {
    return path.join(this.dir, 'arms', String(n));
  }

  /** The arm's checkout at exactly the commit. What git ignores (node_modules, build output) stays; the arm's build renews it. */
  checkout(n, sha) {
    const src = path.join(this.armDir(n), 'src');
    if (!fs.existsSync(path.join(src, '.git'))) {
      fs.mkdirSync(this.armDir(n), { recursive: true });
      git(['clone', '--quiet', '--no-checkout', this.cfg.src, src]);
    }
    // A stop in the middle of a checkout leaves it; the round's lock says nobody else is in there.
    fs.rmSync(path.join(src, '.git', 'index.lock'), { force: true });
    git(['-C', src, 'fetch', '--quiet', this.cfg.src, sha]);
    git(['-C', src, 'checkout', '--quiet', '--force', '--detach', sha]);
    const head = git(['-C', src, 'rev-parse', 'HEAD']);
    const dirty = git(['-C', src, 'status', '--porcelain', '--untracked-files=no']);
    if (head !== sha || dirty) throw new Error(`arm ${n}: the checkout is not a clean ${sha.slice(0, 9)}${dirty ? `:\n${dirty}` : ''}`);
    return src;
  }

  /** The steps, asked of the commit's own chain: a commit that moves a shard moves the step. */
  steps(src) {
    const argv = [path.join(src, 'scripts', 'chain', 'run.mjs'), '--plan-json', '--profile', this.args.profile, '--src', src, ...(this.envFile ? ['--env', this.envFile] : [])];
    const r = spawnSync(process.execPath, argv, { encoding: 'utf8', maxBuffer: 64 * 1024 * 1024, windowsHide: true, env: process.env });
    if (r.status !== 0) throw new Error(`no plan from the commit (it needs run.mjs --plan-json): ${(r.stderr || `exit ${r.status}`).trim().split('\n')[0]}`);
    return JSON.parse(r.stdout).steps;
  }

  /** Every result the round's arms have written and the ledger does not have yet. Runs again after a crash. */
  collect(round) {
    const known = new Set(this.ledger().filter((e) => e.type === 'step' && e.round === round.id).map((e) => `${e.arm} ${e.step}`));
    const defs = Object.fromEntries(round.steps.map((s) => [s.name, s.def]));
    const fresh = [];
    for (const { arm } of round.arms) {
      const file = path.join(this.armDir(arm), 'runs', `${round.id}-a${arm}`, 'result.json');
      if (!fs.existsSync(file)) continue;
      const rows = resultEntries({ result: JSON.parse(fs.readFileSync(file, 'utf8')), round: round.id, arm, sha: round.sha, defs });
      fresh.push(...rows.filter((e) => !known.has(`${arm} ${e.step}`)));
    }
    this.append(fresh);
    return fresh;
  }

  armEnv(arm, share) {
    const root = this.armDir(arm);
    const c = this.cfg;
    const octets = c.dsSubnet.split('.');
    octets[2] = String(Number(octets[2]) + arm - 1);
    const sharedGo = fs.existsSync(path.join(c.cache.goroot, 'bin', 'go'));
    return {
      ...process.env,
      CHAIN_ROOT: root,
      CHAIN_LOCK_HELD: process.env.CHAIN_LOCK_HELD || 'round',
      CHAIN_PREFIX: `${c.prefix}-a${arm}`,
      CHAIN_DS_SUBNET: octets.join('.'),
      CHAIN_MEM_GB: String(share.memGb),
      CHAIN_CPUSET: share.cpuset,
      CHAIN_CPUS: String(share.cpus),
      CHAIN_WEB_WORKERS: String(Math.min(c.webWorkers || share.cpus, share.cpus)),
      // Shared by the arms: their tools lock what they write. Not the home, nor
      // a Go toolchain that is still to be copied: two arms would write it at once.
      CHAIN_GOMODCACHE: c.cache.gomod,
      CHAIN_GOCACHE: c.cache.gocache,
      CHAIN_GOCACHE_ROOT: c.cache.gocacheRoot,
      CHAIN_PNPM_STORE: c.cache.pnpm,
      CHAIN_CYPRESS_CACHE: c.cache.cypress,
      CHAIN_ELECTRON_CACHE: c.cache.electron,
      CHAIN_HOME: path.join(root, 'cache', 'home'),
      CHAIN_GOROOT: sharedGo ? c.cache.goroot : path.join(root, 'cache', path.basename(c.cache.goroot)),
      // The round posts its end, not each arm.
      CHAIN_NOTIFY_URL: '',
    };
  }

  start(round, { arm, steps }, share) {
    const src = path.join(this.armDir(arm), 'src');
    const log = path.join(this.dir, 'rounds', round.id, `arm-${arm}.log`);
    const fd = fs.openSync(log, 'a');
    const argv = [
      path.join(src, 'scripts', 'chain', 'run.mjs'), '--profile', this.args.profile, '--src', src,
      '--run-id', `${round.id}-a${arm}`, '--jobs', steps.join(','), ...(this.envFile ? ['--env', this.envFile] : []),
    ];
    const child = spawn(process.execPath, argv, { cwd: src, env: this.armEnv(arm, share), stdio: ['ignore', fd, fd], windowsHide: true });
    fs.closeSync(fd);
    this.children.set(arm, child);
    const gone = (why) => {
      this.children.delete(arm);
      console.log(`${clock()} arm ${arm} ended: ${why} (${log})`);
    };
    child.on('error', (e) => gone(e.message));
    child.on('exit', (code, sig) => gone(sig ?? `exit ${code}`));
  }

  stop(why) {
    if (this.stopping) return;
    this.stopping = why;
    console.log(`${clock()} stopping (${why}): each arm removes its own containers`);
    for (const c of this.children.values()) c.kill('SIGTERM');
  }

  finish(round, entries) {
    const r = report({ steps: round.steps, cycle: currentCycle(entries), sha: round.sha, gaps: this.gaps });
    return { r, text: reportText(r, { profile: round.profile }) };
  }

  summary() {
    const entries = this.ledger();
    const round = currentCycle(entries)?.rounds.at(-1);
    if (!round) throw new Error(`no round yet in ${this.dir}`);
    const { r, text } = this.finish(round, entries);
    console.log(text);
    return EXIT[r.verdict];
  }

  async run() {
    const { args, cfg } = this;
    const sha = git(['-C', cfg.src, 'rev-parse', '--verify', `${args.commit ?? 'HEAD'}^{commit}`]);
    const before = currentCycle(this.ledger());
    if (args.mode !== 'all') {
      if (!before) throw new Error(`no round to carry on in ${this.dir}: start one without --resume, --final or --only`);
      const was = before.rounds.at(-1).profile;
      if (was !== args.profile) throw new Error(`this cycle runs the ${was} profile, not ${args.profile}`);
      // What an earlier round's arms finished after its own process was gone.
      if (!args.plan) this.collect(before.rounds.at(-1));
    }
    if (!args.plan) fs.mkdirSync(this.dir, { recursive: true });
    const first = args.plan ? cfg.src : this.checkout(1, sha);
    if (args.plan && git(['-C', cfg.src, 'rev-parse', 'HEAD']) !== sha) throw new Error('--plan reads the source as it is checked out: check the commit out, or leave --commit out');
    const steps = this.steps(first);
    const cycle = args.mode === 'all' ? null : currentCycle(this.ledger());
    const chosen = selectSteps({ mode: args.mode, steps, standing: standings({ steps, cycle, sha }), only: args.only });

    if (chosen.length === 0) {
      // Nothing to run is an answer about the ledger, not a green of its own.
      const r = report({ steps, cycle, sha, gaps: this.gaps });
      console.log(`nothing to run\n${reportText(r, { profile: args.profile })}`);
      return EXIT[r.verdict];
    }
    const cpus = args.cpus ?? os.cpus().length;
    const memGb = args.mem ?? hostBudget({ memGb: Infinity, availGb: memAvailableGb(), reserveGb: cfg.reserveGb }).gb;
    const arms = assignArms({ steps, chosen, count: args.arms ?? defaultArms({ cpus, memGb }) });
    const shares = armShares({ count: arms.length, cpus, memGb, buildGb: WEIGHTS.build });
    const id = `${new Date().toISOString().replace(/[-:]/g, '').replace(/\..*/, '').replace('T', '-')}Z-${sha.slice(0, 9)}`;
    console.log(`round ${id}: ${args.mode}${args.only ? ` (${args.only})` : ''}, ${chosen.length} of ${steps.length} steps on ${sha.slice(0, 9)}, ${arms.length} arm(s)`);
    arms.forEach((a, i) => console.log(`  arm ${a.arm} (cpus ${shares[i].cpuset}, ${shares[i].memGb} GiB): ${a.steps.join(' ')}`));
    if (args.plan) return 0;

    for (const a of arms) this.checkout(a.arm, sha);
    fs.mkdirSync(path.join(this.dir, 'rounds', id), { recursive: true });
    const round = {
      type: 'round', id, time: new Date().toISOString(), mode: args.mode, only: args.only ?? null, sha, profile: args.profile,
      arms, steps: steps.map(({ name, kind, def }) => ({ name, kind, def })),
    };
    this.append([round]);
    for (const sig of ['SIGINT', 'SIGTERM']) process.on(sig, () => this.stop(sig));
    arms.forEach((a, i) => this.start(round, a, shares[i]));
    const deadline = args.maxMin ? Date.now() + args.maxMin * 60_000 : Infinity;
    const tell = (e) => console.log(`${clock()} arm ${e.arm} ${e.status === 'passed' ? 'ok ' : e.status === 'failed' ? 'RED' : e.status} ${e.step} ${e.secs ?? '-'}s ${e.summary}`);
    while (this.children.size) {
      await sleep(2000);
      this.collect(round).forEach(tell);
      if (Date.now() > deadline) this.stop(`--max-min ${args.maxMin}`);
    }
    this.collect(round).forEach(tell);

    const { r, text } = this.finish(round, this.ledger());
    const out = path.join(this.dir, 'rounds', id);
    fs.writeFileSync(path.join(out, 'summary.txt'), `${text}\n`);
    fs.writeFileSync(path.join(out, 'summary.json'), `${JSON.stringify({ schema: 1, profile: args.profile, stopped: this.stopping || null, ...r }, null, 2)}\n`);
    console.log(`\n${text}\n${path.join(out, 'summary.json')}`);
    if (cfg.notify.url) {
      const { verdict } = r;
      await postNotify(cfg.notify, {
        severity: verdict === 'green' ? 'success' : verdict === 'red' ? 'danger' : 'warning',
        title: `filex test round: ${verdict} (${sha.slice(0, 9)})`,
        message: text.slice(text.lastIndexOf('\n\n') + 2),
      }, { log: (m) => console.log(m), keyVar: 'CHAIN_NOTIFY_KEY_FILE' });
    }
    return this.stopping ? 130 : EXIT[r.verdict];
  }
}

const clock = () => new Date().toISOString().slice(11, 19);

// ── install ─────────────────────────────────────────────────────────────────

/**
 * What runs on the server before the push: the tools, the repository. Node
 * comes out of its image when the server has none (its official build needs
 * glibc 2.28), so nothing is added to the server's package sources.
 */
export const PREPARE_SH = `set -eu
root=$1; packages=$2
if [ "$packages" = 1 ]; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq
  apt-get install -y -qq docker.io git util-linux > /dev/null
fi
for t in docker git flock setsid; do
  command -v "$t" > /dev/null || { echo "the server has no $t (--packages installs Docker and git with apt)" >&2; exit 1; }
done
docker version --format 'docker {{.Server.Version}}'
mkdir -p "$root/bin" "$root/chain"
PATH="$root/bin:$PATH"
if ! node -e 'process.exit(Number(process.versions.node.split(".")[0]) >= 20 ? 0 : 1)' 2> /dev/null; then
  docker rm -f filex-round-node > /dev/null 2>&1 || true
  docker create --name filex-round-node node:22 > /dev/null
  docker cp -q filex-round-node:/usr/local/bin/node "$root/bin/node"
  docker rm filex-round-node > /dev/null
fi
echo "node $(node --version)"
[ -d "$root/filex/.git" ] || git init -q "$root/filex"
`;

/** What runs after the push: the commit checked out, and the command that starts a round. */
export const FINISH_SH = `set -eu
root=$1; sha=$2
git -C "$root/filex" checkout -q --force --detach "$sha"
cat > "$root/round" <<END
#!/bin/bash
export PATH="$root/bin:\\$PATH" CHAIN_ROOT="\\\${CHAIN_ROOT:-$root/chain}" CHAIN_APPS_DIR="\\\${CHAIN_APPS_DIR:-$root/apps}"
exec bash "$root/filex/scripts/chain/run.sh" round "\\$@"
END
chmod 755 "$root/round"
git -C "$root/filex" log -1 --format='%h %s'
`;

/**
 * The apps the browser specs install, from their latest releases, where the
 * starter's CHAIN_APPS_DIR looks. Without them every browser step is red
 * within seconds. They land in apps.new first: a download that fails leaves
 * the last set in place. (Without the CI's variables the paths are printed.)
 * ⚠ The real path: node runs browser-prep.mjs by it, and the script, asked for
 * through a link, would take itself for an import and do nothing.
 */
export const APPS_SH = `set -eu
root=$(cd -P "$1" && pwd -P)
PATH="$root/bin:$PATH"
rm -rf "$root/apps.new"
env -u GITHUB_ENV -u BASH_ENV node "$root/filex/scripts/ci/browser-prep.mjs" apps "$root/apps.new" > /dev/null
rm -rf "$root/apps"
mv "$root/apps.new" "$root/apps"
`;

function install(argv) {
  const a = parseInstallArgs(argv);
  const sha = git(['-C', REPO, 'rev-parse', '--verify', `${a.commit}^{commit}`]);
  const remote = (script, ...rest) => {
    const r = spawnSync('ssh', ['-o', 'BatchMode=yes', a.ssh, 'bash', '-s', '--', ...rest], { input: script, encoding: 'utf8', stdio: ['pipe', 'inherit', 'inherit'], windowsHide: true });
    if (r.status !== 0) throw new Error(`the server answered ${r.status ?? r.error?.message}`);
  };
  remote(PREPARE_SH, a.root, a.packages ? '1' : '0');
  // A ref of its own, one a commit: never the branch the server has checked out.
  git(['-C', REPO, 'push', '--quiet', '--no-verify', `${a.ssh}:${a.root}/filex`, `${sha}:refs/round/${sha}`], { stdio: ['ignore', 'pipe', 'pipe'] });
  remote(FINISH_SH, a.root, sha);
  remote(APPS_SH, a.root);
  console.log(`\ninstalled in ${a.ssh}:${a.root}. Start a round there, for example:\n  ssh ${a.ssh} 'nohup ${a.root}/round > ${a.root}/round.log 2>&1 < /dev/null &'\nand read it with ${a.root}/round --summary`);
  return 0;
}

// ── main ────────────────────────────────────────────────────────────────────

async function main() {
  const argv = process.argv.slice(2);
  if (argv[0] === 'install') return install(argv.slice(1));
  const args = parseRoundArgs(argv);
  if (args.help) {
    console.log(USAGE);
    return 0;
  }
  const { env, file } = environment(args);
  const round = new Round(args, env, file ? path.resolve(file) : '');
  if (args.printLock) console.log(round.cfg.lock);
  else if (args.printHooks) console.log(hookLines(round.cfg.hooks));
  else if (args.summary) return round.summary();
  else if (args.plan) return round.run();
  else if (process.platform !== 'linux') throw new Error('a round runs on Linux with Docker (--plan and install work anywhere)');
  else if (!process.env.CHAIN_LOCK_HELD) throw new Error(`start a round with scripts/chain/run.sh round: it takes the lock (${round.cfg.lock}) first`);
  else return round.run();
  return 0;
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main().then(
    // Not process.exit: it would cut a long summary on a pipe.
    (code) => {
      process.exitCode = code;
    },
    (e) => {
      console.error(e.message);
      process.exitCode = 2;
    },
  );
}
