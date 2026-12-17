#!/usr/bin/env node
// The train's merge queue: a release's branches merged one after another onto
// the release branch - each on top of the one before, each with --no-ff and
// its own message file - CHANGELOG conflicts merged by section, and every
// merge built and checked in a worktree of its own BEFORE the release branch
// moves to it.
//
//   node scripts/train/merge-queue.mjs --queue <file> [options]
//
//   --queue FILE     the queue: plain lines, or the first ```queue block of a
//                    Markdown file (the train's RELEASE note, new-train.mjs)
//   --onto BRANCH    the branch the queue merges into (default: main). It must
//                    be the one checked out: the queue never switches branches
//   --msg-dir DIR    where a line without a message file finds one:
//                    DIR/<branch, "/" as "-">.txt (default: msg/ beside the queue)
//   --repo DIR       the checkout (default: the one the current directory is in)
//   --plan           print the queue - tip, commits ahead, message, merged or
//                    not - and merge nothing
//   --check 'CMD'    one more check after every merge (repeatable; bash, in the
//                    queue's worktree), e.g. --check 'cd web && npx vitest run'
//   --no-go          skip the Go build + vet after every merge
//   --no-packages    skip the install and the workspace packages' builds that
//                    come before the --check commands (and with them the
//                    web build and size check, which read them)
//   --no-web         skip that web build and size check: `pnpm -C web build
//                    && pnpm -C web size` after a merge that changed
//                    packages/core, packages/app-ui or web/src, and the
//                    stylesheet check (core's and the web component's
//                    style.css, byte for byte) after one that changed
//                    packages/core, packages/app-ui or packages/webcomponent
//   --pnpm CMD       the pnpm to install and build with (default: pnpm)
//   --env FILE       settings (default: $FILEX_TRAIN_ENV, else
//                    ~/.config/filex-train.env): who is told when it ends
//
// A queue line:   <branch> [<message file>]     (# starts a comment)
//
// Exit: 0 every branch is in and every check green; 1 a check is red or the
// queue could not start; 3 a conflict waits for a person (the merge was
// aborted, the release branch is where it was).
//
// ⚠ Why this exists (#179): the 0.52 and 0.53 rounds merged ten to fifteen
// branches each by hand in the main session - the same five commands per
// branch, the CHANGELOG conflict resolved with a scratch script, and the
// build checked only at the end. An agent's own merge onto main is refused by
// the permission system, so every merge waited for the main session's turn.
// One command, approved once, does the whole queue and stops only where a
// person is needed.
//
// ⚠⚠ Why the merge is made and checked in a worktree of its own (#329): until
// 2026-11-11 the queue committed each merge on the checked-out release branch
// and checked it there afterwards. A red check left the red merge on main -
// the queue never undid it, and the `git reset --hard` it printed is refused
// by the permission system an agent runs under - so the fix went in as a
// second merge and main's history kept a merge whose checks were red (#314,
// 76a9bc473). The same day a web check ran against the checkout's
// packages/core/dist, built from an older core, and was red for a change that
// was right (#321, 92ac09a00; lessons #1867, #1873). Now the merge is made in
// <repo>/.claude/worktrees/merge-queue (detached, the queue's own), the
// workspace packages the --check commands import are built there from that
// merge's own source (or proved built from it already), the checks run there,
// and only a green merge moves the release branch - by a fast-forward.
//
// What it does for each line, in order:
//   1. a branch whose tip is already in the release branch is skipped - so
//      running the queue again after a stop carries on where it stopped;
//   2. the queue's worktree is put at the release branch's tip, and
//      `git merge --no-ff --no-commit <tip>` runs there with rerere on: a
//      conflict resolved once (in a rehearsal, or by hand) is resolved again
//      by itself;
//   3. CHANGELOG.md in conflict: merged by Keep a Changelog section
//      (changelog-merge.mjs); any other file still in conflict: the merge is
//      aborted and the queue stops for a person;
//   4. [Unreleased] gets one heading per kind (a clean merge can leave
//      `### Changed` twice, lesson #706);
//   5. committed with the line's message file, as written (in the worktree) -
//      with one line added for a branch named for a task (below);
//   6. checked there: [Unreleased] is well formed, the Go module builds and
//      vets, an embargoed branch's (sec/<name>) Go packages and their
//      importers are tested (below), the workspace packages are installed and
//      built from this merge (only those another workspace project depends
//      on; one whose dist was built from exactly this source is proved so and
//      not built again), the admin app's build and its main chunk against the
//      2 MiB precache limit when the merge touched packages/core, packages/
//      app-ui or web/src (webSizeGate, below), core's and the web
//      component's style.css byte for byte when it touched packages/core,
//      packages/app-ui or packages/webcomponent (stylesheetGate, below), and
//      every --check;
//   7. green: the release branch fast-forwards to the checked merge. Red: the
//      release branch does not move, the merge stays in the worktree to look
//      at, and the queue stops - fix the branch and run the queue again.
// When the queue ends, however it ends, it says so (scripts/lib/notify.mjs).
//
// ⚠⚠ An embargoed branch (sec/<name>) has no CI before its release (#361,
// the owner's decision of 2026-11-18). GitHub cannot see it - the public
// repository gets it only with the export of the patch release that ships it
// - and GitHub's temporary private forks of a security advisory run no CI
// ("integrations, including CI, cannot access temporary private forks").
// Until 2026-11-18 the private forge's runner ran the whole chain on every
// push of one, on the build host, and this queue refused a tip without a
// green chain (task #182). Now the queue itself runs the light check on it,
// where it runs: the build and vet every merge gets, and the tests of the Go
// packages the branch changed and of every package that imports one
// (scripts/release/gates/go-targeted.sh, without -race). GitHub's full
// matrix runs on it at the patch release's gate, before anything is tagged.
//
// ⚠⚠ Why a merge touching the explorer or the admin app is built (0.63,
// 2026-12-02): the admin app's main chunk (web/dist/assets/index-*.js, the
// app shell with the explorer from packages/core) is precached by the service
// worker, and vite-plugin-pwa fails the build when it is over 2 MiB
// (web/pwa.config.ts). No test sees that: vitest imports the source, and the
// queue's checks built only the workspace packages. 0.54's integration branch
// was over it (lesson #1276) and 0.63's was too - 2.1 MB once eight branches
// were in, with the video viewer reaching the shell through an app surface's
// preview node - and both times the first thing that built the app was the
// image build after the merge. Now the queue builds it after every merge that
// can grow it, and `pnpm -C web size` says how much room is left.
//
// ⚠⚠ Why the two shipped stylesheets are compared (0.63, 2026-12-02):
// web/tests/deploy/packageLook.test.ts holds that @brftech/filex's style.css
// is @brftech/filex-core's, byte for byte, and it runs only where the
// packages are built (it.runIf(built)), so neither vitest on a fresh
// checkout nor the checks above saw it go red. Both files are written by the
// UMD build in the order modules are first reached: when 0.63 made the
// Connections overlay a lazy surface of the explorer, core reached it later
// than the web component did, and 64 rules stood in another place (lesson
// #2066). The workspace gate builds both dists from the merge, so the check
// itself is a `cmp`.
//
// ⚠⚠ The task trailer (2026-12-17, the owner's decision): the maintainers'
// board moves a task by the trailers of the commits on the release branch -
// `Task: <board>#<n>` finishes it (the merge is in: the task waits for the
// release; the tag that contains it: done), `Refs-Task: <board>#<n>` only
// names it. A branch named for a task, `<kind>/<n>-<words>` (branchTask), is
// that task's work, so its merge says `Task:` - added here, where every merge
// is made, and not left to whoever writes the message: until then a task's
// number stood in a subject as "(#173)", which was a board task one day and a
// GitHub pull request the next, and finished tasks waited on the board for
// somebody to move them by hand. A message that already names a task
// (`Task:` or `Refs-Task:`) is left as written. The board's name is not in
// this file: the public repository has this script and no board, so a
// checkout names its own, `git config filex.taskBoard <board>`, and without
// one the queue adds nothing and says so.

import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { isEmbargoed } from '../lib/embargo.mjs';
import { goShellArgv } from '../lib/go-build.mjs';
import { announce } from '../lib/notify.mjs';
import { loadSettings } from '../lib/settings.mjs';
import { goPackageDirs } from '../release/checks.mjs';
import { Gates, banner, bold, dim, findBash, git, gitOut, green, red, revParse, run, shq, slash, yellow } from '../release/engine.mjs';
import { normalizeChangelog, resolveInGit, unreleasedProblems } from './changelog-merge.mjs';
import { since, usageOf } from './cli.mjs';

const CHANGELOG = 'CHANGELOG.md';
const WORKSPACE_GATE = 'workspace packages: installed and built from this merge';
/** Where the queue merges and checks, relative to the repository's top. */
export const CANDIDATE_REL = path.join('.claude', 'worktrees', 'merge-queue');
const STATE_FILE = 'filex-merge-queue.json';

/** `branch` as a file name: feat/178-ship -> feat-178-ship. */
export const msgName = (branch) => `${branch.replace(/[\\/]+/g, '-')}.txt`;

/**
 * The queue's lines: [{ branch, msg }] with `msg` an absolute path. Reads the
 * first ```queue block when the text has one, else every line. A path is
 * relative to `dir`; a line without one takes `msgDir/<msgName>`.
 */
export function parseQueue(text, { dir, msgDir }) {
  const s = String(text).replace(/\r\n/g, '\n');
  const fence = /^```queue[^\n]*\n([\s\S]*?)^```/m.exec(s);
  const body = fence ? fence[1] : s;
  const out = [];
  const seen = new Set();
  for (const raw of body.split('\n')) {
    const line = raw.replace(/#.*$/, '').trim();
    if (!line) continue;
    const parts = line.split(/\s+/);
    if (parts.length > 2) throw new Error(`queue line "${raw.trim()}": a branch and at most one message file (a path with spaces is not supported)`);
    const [branch, msg] = parts;
    if (!/^[A-Za-z0-9._/-]+$/.test(branch) || branch.startsWith('-')) throw new Error(`queue line "${raw.trim()}": "${branch}" is not a branch name`);
    if (seen.has(branch)) throw new Error(`queue: ${branch} is listed twice`);
    seen.add(branch);
    out.push({ branch, msg: path.resolve(dir, msg ?? path.join(msgDir, msgName(branch))) });
  }
  return out;
}

// ── the task trailer ────────────────────────────────────────────────────────

/**
 * The task a branch is named for: `<kind>/<n>-<words>` (or `<kind>/<n>`) ->
 * n, anything else -> null. A number with a leading zero is a release wave,
 * not a task (docs/069-audit, fix/055-desktop-upgrade, docs/0692-flaky-ops).
 */
export function branchTask(branch) {
  const m = /^[a-z][a-z0-9]*\/([1-9]\d*)(?:-|$)/.exec(String(branch ?? ''));
  return m ? Number(m[1]) : null;
}

/** A line that already says which task a commit is about. */
const TASK_LINE = /^(?:refs-)?task:[ \t]/im;
/** A line git reads as a trailer (`Token: value`). */
const TRAILER_LINE = /^[A-Za-z0-9][A-Za-z0-9-]*:[ \t]*\S/;
/** What `git config filex.taskBoard` may name. */
const BOARD = /^[A-Za-z0-9][A-Za-z0-9._-]*$/;

/**
 * The merge's message with `Task: <board>#<n>` for a branch named for task n
 * (branchTask) - unless the message already names a task (`Task:` or
 * `Refs-Task:`, any case) or there is no board. The line joins the message's
 * trailer block when its last paragraph is one (Co-Authored-By: ...), else it
 * is a paragraph of its own, so `git interpret-trailers --parse` reads it.
 * Returns { message, trailer } - trailer null when nothing was added (and the
 * message is then exactly what was given).
 */
export function withTaskTrailer(message, { branch, board }) {
  const text = String(message ?? '');
  const n = branchTask(branch);
  if (!n || !board || !BOARD.test(board) || TASK_LINE.test(text)) return { message: text, trailer: null };
  const trailer = `Task: ${board}#${n}`;
  const body = text.replace(/\r\n/g, '\n').replace(/\s+$/, '');
  const paras = body.split(/\n[ \t]*\n/);
  const last = paras[paras.length - 1].split('\n');
  const block = paras.length > 1 && last.every((l) => TRAILER_LINE.test(l) || /^[ \t]+\S/.test(l)) && TRAILER_LINE.test(last[0]);
  return { message: `${body}${block ? '\n' : '\n\n'}${trailer}\n`, trailer };
}

/**
 * The board this checkout's task trailers name: `git config filex.taskBoard`.
 * { board } (null when it names none) or { board: null, problem }.
 */
export function taskBoard(repo) {
  const r = git(repo, 'config', '--get', 'filex.taskBoard');
  const v = r.status === 0 ? r.stdout.trim() : '';
  if (!v) return { board: null };
  if (!BOARD.test(v)) return { board: null, problem: `git config filex.taskBoard is "${v}", not a board name (letters, digits, . _ -)` };
  return { board: v };
}

/** The files a conflicted merge still holds in conflict, CHANGELOG.md apart. */
export function splitConflicts(unmerged) {
  const files = unmerged.filter(Boolean);
  return { changelog: files.includes(CHANGELOG), others: files.filter((f) => f !== CHANGELOG) };
}

const MARKER = /^(<{7}|>{7})( |$)/m;

/** The Go check: build and vet the module, with the embed directories it needs. */
export function goCheckScript() {
  const keep = (d) => `{ [ -n "$(ls -A embed/${d} 2>/dev/null)" ] || touch embed/${d}/.placeholder; }`;
  return `mkdir -p embed/admin embed/web && ${keep('admin')} && ${keep('web')} && go build ./... && go vet ./...`;
}

/** The command line, parsed. */
export function parseArgs(argv) {
  const o = { queue: null, onto: 'main', msgDir: null, repo: null, plan: false, checks: [], go: true, packages: true, web: true, pnpm: 'pnpm', env: '' };
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    const next = () => {
      const v = argv[++i];
      if (v === undefined) throw new Error(`${a} needs a value`);
      return v;
    };
    if (a === '--queue') o.queue = next();
    else if (a === '--onto') o.onto = next();
    else if (a === '--msg-dir') o.msgDir = next();
    else if (a === '--repo') o.repo = next();
    else if (a === '--plan') o.plan = true;
    else if (a === '--check') o.checks.push(next());
    else if (a === '--no-go') o.go = false;
    else if (a === '--no-packages') o.packages = false;
    else if (a === '--no-web') o.web = false;
    else if (a === '--pnpm') o.pnpm = next();
    else if (a === '--env') o.env = next();
    else if (a === '-h' || a === '--help') o.help = true;
    else throw new Error(`unknown option ${a}`);
  }
  if (!o.help && !o.queue) throw new Error('--queue FILE is required');
  return o;
}

/**
 * #361: the Go check an embargoed branch (sec/<name>) gets beside the build
 * and vet of every merge, since nothing else tests it before its release:
 * the tests of the packages it changed and of every package that imports
 * one (scripts/release/gates/go-targeted.sh, without -race), with the echo
 * app fixture the app-plugin tests need. `changed` are the files the merge
 * changed against the release branch; a change it cannot place (go.mod, a
 * file at the module root) tests the whole module. null when the branch is
 * not embargoed or changed no Go file. `toolchain` is this machine's Go
 * (goToolchain); a test names one, so what it reads does not hang on whether
 * the machine running it has Go (#471: the build host's web job runs in an
 * image without Go, and these tests were red there on every run).
 */
export function embargoGoGate({ branch, changed, wt, bash, hasGoFiles, toolchain }) {
  if (!isEmbargoed(branch)) return null;
  const r = goPackageDirs(changed, hasGoFiles);
  if (!r.all && !r.dirs.length) return null;
  const dirs = r.all ? './...' : r.dirs.join(' ');
  return {
    name: `go: test the packages ${branch} changed and their importers (no CI sees an embargoed branch)`,
    cmd: goShellArgv({
      dir: path.join(wt, 'backend'),
      checkout: wt,
      script: 'FILEX_BACKEND_DIR="$PWD" bash "$FILEX_CHECKOUT/scripts/build-wasm-fixture.sh" >/dev/null && bash "$FILEX_CHECKOUT/scripts/release/gates/go-targeted.sh"',
      more: ` FILEX_GO_DIRS=${shq(dirs)}`,
      bash: bash ?? 'bash',
      ...(toolchain ? { toolchain } : {}),
    }),
  };
}

/** What can grow the admin app's main chunk: the explorer and the packages it
 *  imports, the app's own source, its build settings, the lockfile. */
export const WEB_SIZE_PATHS = /^(packages\/(core|app-ui)\/|web\/(src|public)\/|web\/(vite|pwa)\.config\.ts$|web\/(package\.json|index\.html)$|pnpm-lock\.yaml$)/;

/**
 * The admin app's build and its main chunk against the precache limit, for a
 * merge that changed what goes into it (`changed`: the files the merge changed
 * against the release branch). It runs `after` the workspace packages are
 * built from the merge, since the app imports packages/core's dist. null when
 * the merge changed nothing the chunk is made of.
 */
export function webSizeGate({ changed, pnpm = 'pnpm', after = [] }) {
  if (!changed.some((f) => WEB_SIZE_PATHS.test(f))) return null;
  return {
    name: 'web: the admin app builds and its main chunk fits the precache (pnpm -C web build && pnpm -C web size)',
    sh: `${pnpm} -C web build && ${pnpm} -C web size`,
    env: { NODE_OPTIONS: process.env.NODE_OPTIONS || '--max-old-space-size=4096' },
    after,
  };
}

/** What goes into core's or the web component's shipped style.css. */
export const STYLESHEET_PATHS = /^packages\/(core|app-ui|webcomponent)\//;

const SHEETS = ['packages/core', 'packages/webcomponent'];

/**
 * core's and the web component's style.css, byte for byte, for a merge that
 * changed what goes into either (`changed`, as for webSizeGate). `libs` are
 * the workspace packages the workspace gate builds (workspaceLibraries): the
 * web component is one of them while @brftech/filex-react imports it, and the
 * check is then a `cmp` of the two dists it built. A sheet's package the gate
 * does not build is built here first, so the check never reads a dist older
 * than the merge. null when the merge changed nothing that goes into them.
 */
export function stylesheetGate({ changed, libs = [], pnpm = 'pnpm', after = [] }) {
  if (!changed.some((f) => STYLESHEET_PATHS.test(f))) return null;
  const build = SHEETS.filter((d) => !libs.includes(d));
  const cmp = `cmp ${SHEETS.map((d) => `${d}/dist/style.css`).join(' ')}`;
  return {
    name: "packages: the web component's style.css is core's, byte for byte",
    sh: build.length ? `${pnpm} ${build.map((d) => `--filter ./${d}`).join(' ')} run build && ${cmp}` : cmp,
    ...(build.length ? { env: { NODE_OPTIONS: process.env.NODE_OPTIONS || '--max-old-space-size=4096' } } : {}),
    after,
  };
}

// ── the queue's own worktree ────────────────────────────────────────────────

/** Two paths name the same place (Windows: either slash, any case). */
export function samePath(a, b) {
  const norm = (p) => {
    const r = path.resolve(String(p)).replace(/[\\/]+$/, '');
    return process.platform === 'win32' ? r.replace(/\//g, '\\').toLowerCase() : r;
  };
  return norm(a) === norm(b);
}

/**
 * Where the queue merges and checks: <top>/.claude/worktrees/merge-queue,
 * with <top> the main checkout (the directory holding the common .git), so a
 * queue started from a worktree still puts its own beside the others.
 */
export function candidatePath(repo) {
  const common = gitOut(repo, 'rev-parse', '--path-format=absolute', '--git-common-dir');
  const top = path.basename(common) === '.git' ? path.dirname(common) : repo;
  return path.join(top, CANDIDATE_REL);
}

/**
 * The queue's worktree, made or reused, at `tip` with nothing else in it.
 * Returns { dir } or { problem }. A directory there that is not this
 * repository's worktree is refused, never removed: it is somebody's.
 */
export function prepareCandidate(repo, tip) {
  const dir = candidatePath(repo);
  const top = path.dirname(path.dirname(path.dirname(dir)));
  // Kept out of `git status`: the repository's .gitignore says so in filex;
  // anywhere else the queue says it in .git/info/exclude.
  if (git(top, 'check-ignore', '-q', `${slash(CANDIDATE_REL)}/`).status !== 0) {
    const exclude = path.join(gitOut(repo, 'rev-parse', '--path-format=absolute', '--git-common-dir'), 'info', 'exclude');
    fs.mkdirSync(path.dirname(exclude), { recursive: true });
    const had = fs.existsSync(exclude) ? fs.readFileSync(exclude, 'utf8') : '';
    fs.writeFileSync(exclude, `${had}${had && !had.endsWith('\n') ? '\n' : ''}/.claude/worktrees/\n`);
  }
  if (!fs.existsSync(dir)) {
    git(repo, 'worktree', 'prune');
    const add = git(repo, 'worktree', 'add', '-q', '--detach', dir, tip);
    if (add.status !== 0) return { problem: `the queue's worktree ${slash(dir)} could not be made: ${(add.stderr || add.stdout).trim()}` };
    return { dir };
  }
  const own = git(dir, 'rev-parse', '--path-format=absolute', '--show-toplevel', '--git-common-dir');
  const [ownTop, ownCommon] = own.stdout.trim().split('\n');
  const repoCommon = gitOut(repo, 'rev-parse', '--path-format=absolute', '--git-common-dir');
  if (own.status !== 0 || !samePath(ownTop, dir) || !samePath(ownCommon, repoCommon)) {
    return {
      problem: `${slash(dir)} is there and is not this repository's worktree - look at it and move it away (scripts/wt-clean.sh calls such a leftover OKSUZ); the queue does not delete it`,
    };
  }
  if (revParse(dir, 'MERGE_HEAD')) git(dir, 'merge', '--abort');
  for (const args of [
    ['reset', '-q', '--hard'],
    ['checkout', '-q', '--detach', tip],
    ['clean', '-fdq'],
  ]) {
    const r = git(dir, ...args);
    if (r.status !== 0) return { problem: `the queue's worktree ${slash(dir)}: git ${args.join(' ')} failed: ${(r.stderr || r.stdout).trim()}` };
  }
  return { dir };
}

// ── the workspace packages a check imports ──────────────────────────────────

/** The projects pnpm-workspace.yaml names: ['packages/core', 'web', ...]. */
export function workspaceProjects(dir) {
  let text;
  try {
    text = fs.readFileSync(path.join(dir, 'pnpm-workspace.yaml'), 'utf8');
  } catch {
    return [];
  }
  const out = [];
  let inPackages = false;
  for (const raw of text.replace(/\r\n/g, '\n').split('\n')) {
    if (/^\S/.test(raw)) inPackages = /^packages\s*:/.test(raw);
    const m = inPackages && /^\s+-\s*['"]?([^'"#\s]+)['"]?/.exec(raw);
    if (!m || m[1].startsWith('!')) continue;
    const entry = m[1].replace(/\/+$/, '');
    if (entry.endsWith('/*')) {
      const base = entry.slice(0, -2);
      let names = [];
      try {
        names = fs.readdirSync(path.join(dir, base), { withFileTypes: true }).filter((d) => d.isDirectory()).map((d) => d.name).sort();
      } catch {
        names = [];
      }
      for (const n of names) if (fs.existsSync(path.join(dir, base, n, 'package.json'))) out.push(`${base}/${n}`);
    } else if (fs.existsSync(path.join(dir, entry, 'package.json'))) out.push(entry);
  }
  return [...new Set(out)];
}

/**
 * The workspace packages some other project of the workspace depends on
 * (`workspace:`), and that have a build: what an import of one reads is its
 * built `main`, not its source. Dependencies first. [{ dir, name, main, deps }]
 */
export function workspaceLibraries(dir) {
  const projects = workspaceProjects(dir).map((p) => {
    let pkg = {};
    try {
      pkg = JSON.parse(fs.readFileSync(path.join(dir, p, 'package.json'), 'utf8'));
    } catch {
      pkg = {};
    }
    const wanted = new Set();
    for (const field of ['dependencies', 'devDependencies', 'peerDependencies', 'optionalDependencies']) {
      for (const [name, range] of Object.entries(pkg[field] ?? {})) if (String(range).startsWith('workspace:')) wanted.add(name);
    }
    return { dir: p, name: pkg.name ?? '', main: pkg.main ?? pkg.module ?? '', build: !!pkg.scripts?.build, wanted: [...wanted] };
  });
  const byName = new Map(projects.filter((p) => p.name).map((p) => [p.name, p]));
  const needed = new Set();
  for (const p of projects) for (const n of p.wanted) if (byName.has(n)) needed.add(n);
  const order = [];
  const seen = new Set();
  const visit = (name) => {
    if (seen.has(name)) return;
    seen.add(name);
    const p = byName.get(name);
    for (const n of p.wanted) if (byName.has(n)) visit(n);
    if (p.build) order.push({ dir: p.dir, name: p.name, main: p.main, deps: p.wanted.filter((n) => byName.has(n)).map((n) => byName.get(n).dir) });
  };
  for (const name of [...needed].sort()) visit(name);
  return order;
}

/** What a build of the workspace depends on outside its own directory. */
const ROOT_INPUTS = ['pnpm-lock.yaml', 'package.json', 'pnpm-workspace.yaml', 'tsconfig.json', 'tsconfig.base.json'];

function objectIds(dir, specs) {
  return specs.map((s) => `${s}=${revParse(dir, `HEAD:${s}`) ?? '-'}`);
}

/** The source a library's dist is built from, as one id (null: not committed). */
export function libraryFingerprint(dir, lib, depPrints) {
  const tree = revParse(dir, `HEAD:${lib.dir}`);
  if (!tree) return null;
  const parts = [`${lib.dir}=${tree}`, ...objectIds(dir, ROOT_INPUTS), ...lib.deps.map((d) => `dep ${d}=${depPrints[d] ?? '-'}`)];
  return crypto.createHash('sha256').update(parts.join('\n')).digest('hex');
}

/** What node_modules was installed from, as one id. */
export function installFingerprint(dir) {
  return crypto.createHash('sha256').update(objectIds(dir, ROOT_INPUTS.slice(0, 3)).join('\n')).digest('hex');
}

function readState(file) {
  try {
    return JSON.parse(fs.readFileSync(file, 'utf8'));
  } catch {
    return {};
  }
}

/**
 * The workspace gate: node_modules installed from this merge's lockfile, and
 * every library's dist built from this merge's source. A dist is proved
 * fresh - and not built again - only when the queue built it itself from the
 * same source and it is the very file it left (its built `main`, by mtime and
 * size); anything else is built. Returns { ok, detail, log }.
 */
export function freshenWorkspace({ dir, bash, pnpm = 'pnpm', stateFile }) {
  const libs = workspaceLibraries(dir);
  const state = readState(stateFile);
  state.packages ??= {};
  const save = () => fs.writeFileSync(stateFile, `${JSON.stringify(state, null, 2)}\n`);
  const log = [];
  const sh = (cmd) => {
    log.push(`$ ${cmd}`);
    const r = run(bash, ['-c', cmd], { cwd: dir, env: { NODE_OPTIONS: process.env.NODE_OPTIONS || '--max-old-space-size=4096' } });
    log.push(`${r.stdout}${r.stderr}`.trim(), `(exit ${r.status})`);
    return r.status === 0;
  };
  if (!bash) return { ok: false, detail: 'no bash to install and build with (Git for Windows\' bin/bash.exe was not found)' };
  const t0 = Date.now();
  const said = [];
  const lock = installFingerprint(dir);
  if (state.install !== lock || !fs.existsSync(path.join(dir, 'node_modules'))) {
    delete state.install;
    save();
    if (!sh(`${pnpm} install --frozen-lockfile --prefer-offline`)) return { ok: false, detail: `${pnpm} install --frozen-lockfile failed (log)`, log: log.join('\n') };
    state.install = lock;
    save();
    said.push('installed');
  }
  const prints = {};
  const built = [];
  const proved = [];
  for (const lib of libs) {
    const fp = libraryFingerprint(dir, lib, prints);
    prints[lib.dir] = fp ?? `uncommitted-${Date.now()}`;
    const entry = lib.main ? path.join(dir, lib.dir, lib.main) : null;
    const was = state.packages[lib.dir];
    let st = null;
    try {
      st = entry ? fs.statSync(entry) : null;
    } catch {
      st = null;
    }
    if (fp && was?.fp === fp && st && was.mtimeMs === st.mtimeMs && was.size === st.size) {
      proved.push(lib.dir);
      continue;
    }
    delete state.packages[lib.dir];
    save();
    if (!sh(`${pnpm} --filter ./${lib.dir} run build`)) return { ok: false, detail: `${lib.dir}: its build failed (log)`, log: log.join('\n') };
    let now = null;
    try {
      now = entry ? fs.statSync(entry) : null;
    } catch {
      now = null;
    }
    if (entry && !now) return { ok: false, detail: `${lib.dir}: its build passed and left no ${lib.main}`, log: log.join('\n') };
    if (fp && now) state.packages[lib.dir] = { fp, main: lib.main, mtimeMs: now.mtimeMs, size: now.size };
    save();
    built.push(lib.dir);
  }
  if (built.length) said.push(`built ${built.join(', ')}`);
  if (proved.length) said.push(`${proved.join(', ')} already built from this source`);
  if (!libs.length) said.push('no workspace package is imported by another');
  return { ok: true, detail: `${said.join('; ')} (${since(t0)})`, log: log.join('\n') };
}

const USAGE = usageOf(import.meta.url);

async function main(argv) {
  let o;
  try {
    o = parseArgs(argv);
  } catch (e) {
    console.error(`merge-queue: ${e.message}\n\n${USAGE}`);
    return 2;
  }
  if (o.help) {
    console.log(USAGE);
    return 0;
  }
  const settings = loadSettings({ file: o.env, envVar: 'FILEX_TRAIN_ENV', fallback: 'filex-train.env' });
  const repo = path.resolve(o.repo ?? gitOut(process.cwd(), 'rev-parse', '--show-toplevel'));
  const queueFile = path.resolve(o.queue);
  const queueDir = path.dirname(queueFile);
  const msgDir = path.resolve(o.msgDir ?? path.join(queueDir, 'msg'));
  let queue;
  try {
    queue = parseQueue(fs.readFileSync(queueFile, 'utf8'), { dir: queueDir, msgDir });
  } catch (e) {
    console.error(`merge-queue: ${e.message}`);
    return 2;
  }
  if (queue.length === 0) {
    console.error(`merge-queue: ${slash(queueFile)} lists no branch`);
    return 2;
  }

  // ── where it stands ───────────────────────────────────────────────────────
  const problems = [];
  const head = git(repo, 'symbolic-ref', '--short', '-q', 'HEAD').stdout.trim();
  if (head !== o.onto) problems.push(`${slash(repo)} has ${head || 'a detached HEAD'} checked out, not ${o.onto} - check out ${o.onto} first (the queue never switches branches)`);
  if (revParse(repo, 'MERGE_HEAD')) problems.push('a merge is already in progress here - finish it (commit) or abort it first');
  const dirty = git(repo, 'status', '--porcelain', '--untracked-files=no').stdout.trim();
  if (dirty) problems.push(`the tree has changes to tracked files:\n${dirty}`);
  const rows = queue.map((q) => {
    const tip = revParse(repo, `${q.branch}^{commit}`);
    const merged = tip ? git(repo, 'merge-base', '--is-ancestor', tip, 'HEAD').status === 0 : false;
    const ahead = tip ? git(repo, 'rev-list', '--count', `HEAD..${tip}`).stdout.trim() : '?';
    let msgOk = false;
    try {
      msgOk = fs.readFileSync(q.msg, 'utf8').trim().length > 0;
    } catch {
      msgOk = false;
    }
    return { ...q, tip, merged, ahead, msgOk };
  });
  for (const r of rows) {
    if (!r.tip) problems.push(`${r.branch}: no such branch`);
    else if (!r.merged && !r.msgOk) problems.push(`${r.branch}: no message - write ${slash(r.msg)} (English, the merge commit's whole message)`);
    else if (!r.merged && isEmbargoed(r.branch) && !o.go && fs.existsSync(path.join(repo, 'backend', 'go.mod'))) problems.push(`${r.branch}: an embargoed branch is tested here, and nowhere else before its release - --no-go would leave it untested`);
  }
  const tb = taskBoard(repo);
  if (tb.problem) problems.push(tb.problem);
  const board = tb.board;

  const cand = candidatePath(repo);
  console.log(`${bold('merge queue')} onto ${bold(o.onto)} in ${slash(repo)} ${dim(`(${slash(queueFile)})`)}`);
  console.log(dim(`merged and checked in ${slash(cand)}; ${o.onto} moves only to a green merge`));
  const numbered = rows.filter((r) => !r.merged && branchTask(r.branch));
  if (board) console.log(dim(`task trailers: a merge of <kind>/<n>-... says "Task: ${board}#<n>" unless its message names a task\n`));
  else if (numbered.length) console.log(`${yellow('task trailers: off')} - git config filex.taskBoard names no board, so ${numbered.map((r) => r.branch).join(', ')} get no "Task:" line\n`);
  else console.log('');
  rows.forEach((r, i) => {
    const state = !r.tip ? red('missing') : r.merged ? green('in') : `${r.ahead} commit(s)`;
    let task = '';
    if (!r.merged && r.msgOk && board) {
      const t = withTaskTrailer(fs.readFileSync(r.msg, 'utf8'), { branch: r.branch, board });
      if (t.trailer) task = `  ${t.trailer}`;
    }
    console.log(`  ${String(i + 1).padStart(2)}. ${r.branch.padEnd(40)} ${(r.tip ?? '').slice(0, 10).padEnd(10)} ${state}  ${dim(slash(r.msg))}${task}`);
  });
  if (o.plan) {
    if (problems.length) console.log(`\n${yellow('would not start:')}\n${problems.map((p) => `  - ${p}`).join('\n')}`);
    return problems.length ? 1 : 0;
  }
  if (problems.length) {
    console.log(`\n${red(bold('NOT STARTED'))}:\n${problems.map((p) => `  - ${p}`).join('\n')}`);
    return 1;
  }

  // ── the merges ────────────────────────────────────────────────────────────
  const t0 = Date.now();
  const bash = findBash();
  const gitDir = gitOut(repo, 'rev-parse', '--absolute-git-dir');
  const runDir = path.join(gitDir, 'filex-train', 'queue', new Date().toISOString().replace(/[:.]/g, '-'));
  const done = [];
  let exit = 0;
  let stop = '';
  const rr = ['-c', 'rerere.enabled=true', '-c', 'rerere.autoupdate=true'];

  for (const [i, r] of rows.entries()) {
    // Asked again here, not only at the start: a branch built on an earlier
    // one of the queue is already in once that one is merged.
    if (r.merged || git(repo, 'merge-base', '--is-ancestor', r.tip, 'HEAD').status === 0) {
      done.push(`${r.branch}: already in`);
      continue;
    }
    banner(`${i + 1}/${rows.length} ${r.branch}`, dim(`${r.ahead} commit(s), tip ${r.tip.slice(0, 10)}`));
    const before = revParse(repo, 'HEAD');
    const c0 = prepareCandidate(repo, before);
    if (c0.problem) {
      stop = `${r.branch}: ${c0.problem}`;
      exit = 1;
      break;
    }
    const wt = c0.dir;
    const tm = Date.now();
    const m = run('git', ['-C', wt, ...rr, 'merge', '--no-ff', '--no-commit', r.tip], { env: { GIT_MERGE_AUTOEDIT: 'no' } });
    if (m.status !== 0 && !revParse(wt, 'MERGE_HEAD')) {
      stop = `${r.branch}: git merge did not start:\n${(m.stderr || m.stdout).trim()}`;
      exit = 1;
      break;
    }
    const byHand = [
      'Resolve it once, with rerere on, in the queue\'s worktree (the next run replays your resolution, checks it, and only then moves the branch):',
      `    git -C ${slash(wt)} ${rr.join(' ')} merge --no-ff --no-commit ${r.tip}`,
      `    node scripts/train/changelog-merge.mjs --git --repo ${slash(wt)}     # if CHANGELOG.md is in conflict too`,
      '    (resolve the rest, git add them)',
      `    git -C ${slash(wt)} -c rerere.enabled=true commit --cleanup=whitespace -F ${slash(r.msg)}`,
      'then run the queue again: it starts this branch over from the tip, and the recorded resolution replays.',
    ];
    const unmerged = git(wt, 'diff', '--name-only', '--diff-filter=U').stdout.split('\n').map((s) => s.trim());
    const c = splitConflicts(unmerged);
    if (c.others.length) {
      git(wt, 'merge', '--abort');
      stop = [`${r.branch}: in conflict beyond the changelog - ${c.others.join(', ')}. The merge was aborted; ${o.onto} did not move.`, ...byHand].join('\n');
      exit = 3;
      break;
    }
    if (c.changelog) {
      const res = resolveInGit(wt, CHANGELOG);
      if (!res.ok) {
        git(wt, 'merge', '--abort');
        stop = [`${r.branch}: CHANGELOG.md could not be merged by section, and that is a person's call:\n${res.why}\nThe merge was aborted; ${o.onto} did not move.`, ...byHand].join('\n');
        exit = 3;
        break;
      }
      console.log(`  ${green('ok    ')}  CHANGELOG.md merged by section`);
    }
    // One heading per kind, whether or not git saw a conflict.
    const staged = git(wt, 'diff', '--cached', '--name-only', 'HEAD').stdout.split('\n').map((s) => s.trim()).filter(Boolean);
    if (staged.includes(CHANGELOG)) {
      const file = path.join(wt, CHANGELOG);
      const n = normalizeChangelog(fs.readFileSync(file, 'utf8'));
      if (n.changed) {
        fs.writeFileSync(file, n.text);
        git(wt, 'add', '--', CHANGELOG);
        console.log(`  ${green('ok    ')}  [Unreleased]: one heading per kind`);
      }
    }
    const marked = staged.filter((f) => {
      const show = git(wt, 'show', `:${f}`);
      return show.status === 0 && MARKER.test(show.stdout);
    });
    if (marked.length) {
      git(wt, 'merge', '--abort');
      stop = `${r.branch}: conflict markers would be committed in ${marked.join(', ')} (a rerere replay gone wrong?). The merge was aborted; ${o.onto} did not move.`;
      exit = 1;
      break;
    }
    // The line's message, as written - with "Task: <board>#<n>" added for a
    // branch named for a task (withTaskTrailer), in a copy beside the logs.
    const tt = withTaskTrailer(fs.readFileSync(r.msg, 'utf8'), { branch: r.branch, board });
    let msgFile = r.msg;
    if (tt.trailer) {
      fs.mkdirSync(runDir, { recursive: true });
      msgFile = path.join(runDir, `${String(i + 1).padStart(2, '0')}-${msgName(r.branch)}`);
      fs.writeFileSync(msgFile, tt.message);
    }
    const commit = run('git', ['-C', wt, '-c', 'rerere.enabled=true', 'commit', '--cleanup=whitespace', '-F', msgFile]);
    if (commit.status !== 0) {
      git(wt, 'merge', '--abort');
      stop = `${r.branch}: git commit failed (the merge was aborted; ${o.onto} did not move):\n${(commit.stderr || commit.stdout).trim()}`;
      exit = 1;
      break;
    }
    const after = revParse(wt, 'HEAD');
    console.log(`  ${green('ok    ')}  merged as ${after.slice(0, 10)} in the queue's worktree ${dim(`(${since(tm)})`)}`);
    if (tt.trailer) console.log(`  ${green('ok    ')}  its message says "${tt.trailer}" (the task the branch is named for)`);

    // ── the checks, in the worktree ────────────────────────────────────────
    const gates = new Gates({ logsDir: path.join(runDir, `${String(i + 1).padStart(2, '0')}-${msgName(r.branch).replace(/\.txt$/, '')}`), bash, repo: wt });
    const changed = gitOut(wt, 'diff', '--name-only', '--no-renames', before, after).split('\n').filter(Boolean);
    const hasWorkspace = fs.existsSync(path.join(wt, 'pnpm-workspace.yaml'));
    const web = o.web && o.packages && hasWorkspace ? webSizeGate({ changed, pnpm: o.pnpm, after: [WORKSPACE_GATE] }) : null;
    const sheet =
      o.web && o.packages && hasWorkspace
        ? stylesheetGate({ changed, libs: workspaceLibraries(wt).map((l) => l.dir), pnpm: o.pnpm, after: [WORKSPACE_GATE] })
        : null;
    const workspace = o.packages && (o.checks.length > 0 || !!web || !!sheet) && hasWorkspace;
    const stateFile = path.join(gitOut(wt, 'rev-parse', '--absolute-git-dir'), STATE_FILE);
    const specs = [
      {
        name: '[Unreleased] holds each heading once and no conflict marker',
        check: () => {
          let text = '';
          try {
            text = fs.readFileSync(path.join(wt, CHANGELOG), 'utf8');
          } catch {
            return { ok: true, detail: 'no CHANGELOG.md here' };
          }
          const p = unreleasedProblems(text);
          return p.length ? { ok: false, detail: p.join('\n') } : { ok: true };
        },
      },
      ...(o.go && fs.existsSync(path.join(wt, 'backend', 'go.mod'))
        ? [{ name: 'go: build + vet', cmd: goShellArgv({ dir: path.join(wt, 'backend'), checkout: wt, script: goCheckScript(), bash: bash ?? 'bash' }) }]
        : []),
      ...(() => {
        if (!o.go || !fs.existsSync(path.join(wt, 'backend', 'go.mod'))) return [];
        const hasGoFiles = (d) => {
          try {
            return fs.readdirSync(path.join(wt, 'backend', d)).some((f) => f.endsWith('.go'));
          } catch {
            return false;
          }
        };
        const g = embargoGoGate({ branch: r.branch, changed, wt, bash, hasGoFiles });
        return g ? [{ ...g, after: ['go: build + vet'] }] : [];
      })(),
      ...(workspace ? [{ name: WORKSPACE_GATE, check: () => freshenWorkspace({ dir: wt, bash, pnpm: o.pnpm, stateFile }) }] : []),
      ...(web ? [web] : []),
      ...(sheet ? [sheet] : []),
      ...o.checks.map((sh, k) => ({ name: `check ${k + 1}: ${sh}`, sh, ...(workspace ? { after: [WORKSPACE_GATE] } : {}) })),
    ];
    const green_ = await gates.all('merge', specs, {});
    if (!green_) {
      stop = [
        `${r.branch}: its merge ${after.slice(0, 10)} is red (logs above); ${o.onto} did not move, it is still ${before.slice(0, 10)}.`,
        `The red merge is left in ${slash(wt)} to look at. Fix the branch and run the queue again.`,
      ].join('\n');
      exit = 1;
      done.push(`${r.branch}: checks RED on ${after.slice(0, 10)}, ${o.onto} not moved`);
      break;
    }

    // ── green: the release branch moves to the merge that was checked ──────
    const now = revParse(repo, 'HEAD');
    if (now !== before) {
      stop = `${r.branch}: ${o.onto} moved while the queue checked (${before.slice(0, 10)} -> ${(now ?? '?').slice(0, 10)}); the queue did not move it. The green merge ${after.slice(0, 10)} is in ${slash(wt)}; run the queue again to merge onto the new tip.`;
      exit = 1;
      break;
    }
    const ff = run('git', ['-C', repo, 'merge', '--ff-only', '-q', after]);
    if (ff.status !== 0 || revParse(repo, 'HEAD') !== after) {
      stop = `${r.branch}: green, but ${o.onto} could not fast-forward to ${after.slice(0, 10)}:\n${(ff.stderr || ff.stdout).trim()}\nThe green merge is in ${slash(wt)}: git -C ${slash(repo)} merge --ff-only ${after.slice(0, 10)}`;
      exit = 1;
      break;
    }
    console.log(`  ${green('ok    ')}  ${o.onto} fast-forwarded to ${after.slice(0, 10)}`);
    done.push(`${r.branch}: merged ${after.slice(0, 10)} (${since(tm)})`);
  }

  // ── the end ───────────────────────────────────────────────────────────────
  const left = rows.filter((r) => !done.some((d) => d.startsWith(`${r.branch}:`))).map((r) => r.branch);
  console.log(`\n${bold('merge queue')} ${dim(`(${since(t0)})`)}`);
  for (const d of done) console.log(`  ${d}`);
  if (left.length) console.log(`  ${dim(`not reached: ${left.join(', ')}`)}`);
  if (stop) console.log(`\n${exit === 3 ? yellow(bold('WAITING FOR A PERSON')) : red(bold('STOPPED'))}\n${stop}`);
  else console.log(`\n${green(bold(`every branch is in ${o.onto}, every check green`))}`);

  const result = exit === 0 ? 'ok' : exit === 3 ? 'waiting' : 'red';
  const title = `filex merge queue onto ${o.onto}: ${exit === 0 ? 'done' : exit === 3 ? 'waiting for a person' : 'RED'} (${since(t0)})`;
  await announce(settings.env, { title, message: [...done, ...(left.length ? [`not reached: ${left.join(', ')}`] : []), ...(stop ? ['', stop] : [])].join('\n'), result }, {
    log: (l) => console.log(`  ${dim(l)}`),
  });
  return exit;
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main(process.argv.slice(2)).then(
    (code) => process.exit(code),
    (e) => {
      console.error(`merge-queue: ${e?.stack ?? e}`);
      process.exit(1);
    },
  );
}
