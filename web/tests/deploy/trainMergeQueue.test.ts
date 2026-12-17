// The train's merge queue (scripts/train/merge-queue.mjs), proved on a
// throwaway repository: branches merged one after another with --no-ff and
// their own messages, the CHANGELOG conflict merged by section, a conflict
// anywhere else aborted for a person, and a second run carrying on where the
// first stopped.
//
// ⚠ Why this exists (#179): the 0.52 and 0.53 rounds merged their branches by
// hand in the main session, five commands a branch, the CHANGELOG conflict
// solved with a scratch script and the build checked once at the end. An
// agent cannot merge onto main (the permission system refuses it), so this is
// the one command the main session approves for the whole queue - and the
// order, the refusal and the resume are what a unit test cannot show.
//
// ⚠⚠ And since #329 (2026-11-11): the merge is made and checked in the
// queue's own worktree, and the release branch moves only to a green merge.
// That day a red check left its merge on main twice - once a real red (#314),
// once a web check reading the checkout's packages/core/dist, built from an
// older core (#321). "A red check does not move main" and "a stale dist is
// not what the checks read" below were red against the queue before it.
//
// Nothing here touches the network or the user's git configuration
// (GIT_CONFIG_GLOBAL, GIT_CONFIG_NOSYSTEM), and the queue is told about an
// empty settings file, so it notifies nobody.

import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterAll, describe, expect, it } from 'vitest';

import { goShellArgv } from '../../../scripts/lib/go-build.mjs';
import { parseBody, splitUnreleased, unreleasedProblems } from '../../../scripts/train/changelog-merge.mjs';
import { isEmbargoed } from '../../../scripts/lib/embargo.mjs';
import { shq } from '../../../scripts/release/engine.mjs';
import {
  branchTask,
  CANDIDATE_REL,
  embargoGoGate,
  goCheckScript,
  msgName,
  parseArgs,
  parseQueue,
  samePath,
  splitConflicts,
  STYLESHEET_PATHS,
  stylesheetGate,
  taskBoard,
  WEB_SIZE_PATHS,
  webSizeGate,
  withTaskTrailer,
  workspaceLibraries,
  workspaceProjects,
} from '../../../scripts/train/merge-queue.mjs';

const REPO = path.resolve(__dirname, '..', '..', '..');
const QUEUE = path.join(REPO, 'scripts', 'train', 'merge-queue.mjs');
const TIMEOUT = 180_000;

const roots: string[] = [];
afterAll(() => {
  for (const r of roots) fs.rmSync(r, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
});

describe('the queue file', () => {
  it('reads the first ```queue block of a note, comments and blank lines aside', () => {
    const dir = path.resolve('/q');
    const q = parseQueue('# Release 0.53\n\n```queue\n# branch  message\nfeat/a  msg/a.txt\n\nfix/b   # its message is in msg/\n```\n\nfeat/not-in-the-block\n', {
      dir,
      msgDir: path.join(dir, 'msg'),
    });
    expect(q).toEqual([
      { branch: 'feat/a', msg: path.resolve(dir, 'msg/a.txt') },
      { branch: 'fix/b', msg: path.resolve(dir, path.join(dir, 'msg', 'fix-b.txt')) },
    ]);
  });

  it('reads every line of a plain file', () => {
    const dir = path.resolve('/q');
    expect(parseQueue('feat/a\nfeat/b\n', { dir, msgDir: dir }).map((l: { branch: string }) => l.branch)).toEqual(['feat/a', 'feat/b']);
  });

  it('refuses what it could misread', () => {
    const o = { dir: path.resolve('/q'), msgDir: path.resolve('/q') };
    expect(() => parseQueue('feat/a msg/a b.txt\n', o)).toThrow(/at most one message file/);
    expect(() => parseQueue('feat/a\nfeat/a\n', o)).toThrow(/listed twice/);
    expect(() => parseQueue('-x\n', o)).toThrow(/not a branch name/);
  });

  it('names a message file after its branch', () => {
    expect(msgName('feat/178-ship')).toBe('feat-178-ship.txt');
    expect(msgName('sec/053-root')).toBe('sec-053-root.txt');
  });

  it('wants a queue, and takes repeatable checks', () => {
    expect(() => parseArgs([])).toThrow(/--queue/);
    const o = parseArgs(['--queue', 'q.md', '--check', 'a', '--check', 'b', '--no-go', '--onto', 'int/053']);
    expect(o).toMatchObject({ queue: 'q.md', checks: ['a', 'b'], go: false, onto: 'int/053', packages: true, pnpm: 'pnpm' });
    expect(parseArgs(['--queue', 'q.md', '--no-packages', '--pnpm', 'corepack pnpm'])).toMatchObject({ packages: false, pnpm: 'corepack pnpm' });
    expect(parseArgs(['--queue', 'q.md'])).toMatchObject({ web: true });
    expect(parseArgs(['--queue', 'q.md', '--no-web'])).toMatchObject({ web: false, packages: true });
  });
});

describe('the admin app built after a merge that can grow its main chunk', () => {
  // 0.63: eight branches merged green, and the first build of the admin app
  // (the image build) failed - its main chunk was 2.1 MB, over the 2 MiB the
  // service worker precaches. No test imports the build.
  it('builds the app and measures its main chunk when the explorer, app-ui or the app changed', () => {
    for (const f of ['packages/core/src/components/plugin/nodes/SurfacePreview.vue', 'packages/app-ui/src/index.ts', 'web/src/App.vue', 'web/pwa.config.ts', 'web/vite.config.ts', 'web/package.json', 'pnpm-lock.yaml']) {
      const g = webSizeGate({ changed: ['CHANGELOG.md', f], pnpm: 'corepack pnpm', after: ['ws'] });
      expect(g, f).not.toBeNull();
      expect(g!.sh).toBe('corepack pnpm -C web build && corepack pnpm -C web size');
      expect(g!.after, 'after the workspace packages are built from the merge').toEqual(['ws']);
      expect(g!.env.NODE_OPTIONS).toMatch(/--max-old-space-size=\d+/);
    }
  });

  it('leaves a merge alone that changed nothing the chunk is made of', () => {
    for (const f of ['backend/internal/wasmplugin/engines.go', 'docs/PLUGIN-KIT.md', 'web/tests/lib/adminSearch.test.ts', 'web/scripts/size.mjs', 'charts/filex/values.yaml', 'packages/react/src/index.ts']) {
      expect(webSizeGate({ changed: [f] }), f).toBeNull();
    }
    expect(WEB_SIZE_PATHS.test('web/srcx/a.ts')).toBe(false);
  });
});

describe("core's and the web component's style.css compared after a merge that changes either", () => {
  // 0.63: the Connections overlay became a lazy surface of the explorer, core
  // reached it later than the web component did, and the two shipped sheets
  // held the same rules in another order. packageLook.test.ts saw it only
  // where the packages were built; nothing the queue ran did.
  it('compares the two dists the workspace gate built when core, app-ui or the web component changed', () => {
    for (const f of ['packages/core/src/index.ts', 'packages/app-ui/src/style.css', 'packages/webcomponent/src/index.ts', 'packages/webcomponent/vite.config.ts']) {
      const g = stylesheetGate({ changed: ['CHANGELOG.md', f], libs: ['packages/app-ui', 'packages/core', 'packages/webcomponent'], after: ['ws'] });
      expect(g, f).not.toBeNull();
      expect(g!.sh).toBe('cmp packages/core/dist/style.css packages/webcomponent/dist/style.css');
      expect(g!.after, 'after the workspace packages are built from the merge').toEqual(['ws']);
    }
  });

  it('builds a sheet the workspace gate does not, so it never compares a dist older than the merge', () => {
    const g = stylesheetGate({ changed: ['packages/webcomponent/src/index.ts'], libs: ['packages/core'], pnpm: 'corepack pnpm' });
    expect(g!.sh).toBe('corepack pnpm --filter ./packages/webcomponent run build && cmp packages/core/dist/style.css packages/webcomponent/dist/style.css');
    expect(g!.env!.NODE_OPTIONS).toMatch(/--max-old-space-size=\d+/);
    const both = stylesheetGate({ changed: ['packages/core/src/a.vue'] });
    expect(both!.sh).toBe('pnpm --filter ./packages/core --filter ./packages/webcomponent run build && cmp packages/core/dist/style.css packages/webcomponent/dist/style.css');
  });

  it('leaves a merge alone that changed nothing either sheet is made of', () => {
    for (const f of ['web/src/App.vue', 'packages/react/src/index.ts', 'backend/go.mod', 'docs/CONTRIBUTING.md', 'pnpm-lock.yaml']) {
      expect(stylesheetGate({ changed: [f] }), f).toBeNull();
    }
    expect(STYLESHEET_PATHS.test('packages/corex/a.ts')).toBe(false);
  });
});

describe('the workspace packages a check imports', () => {
  it('are the ones another project of this workspace depends on, dependencies first', () => {
    expect(workspaceProjects(REPO)).toEqual(expect.arrayContaining(['packages/core', 'packages/app-ui', 'web']));
    const libs = workspaceLibraries(REPO).map((l: { dir: string }) => l.dir);
    // web imports @brftech/filex-core from its built main, and core imports
    // @brftech/filex-app-ui the same way: both are built before a check.
    expect(libs).toContain('packages/core');
    expect(libs.indexOf('packages/app-ui')).toBeGreaterThanOrEqual(0);
    expect(libs.indexOf('packages/app-ui')).toBeLessThan(libs.indexOf('packages/core'));
    // Nothing in the workspace imports the React wrapper: not built.
    expect(libs).not.toContain('packages/react');
  });

  it('lives in a worktree of its own inside the repository, which the repository ignores', () => {
    expect(CANDIDATE_REL.split(path.sep).join('/')).toBe('.claude/worktrees/merge-queue');
    const ignore = spawnSync('git', ['-C', REPO, 'check-ignore', '-q', '.claude/worktrees/merge-queue/'], { encoding: 'utf8' });
    expect(ignore.status).toBe(0);
    expect(samePath('/a/b/', '/a/b')).toBe(true);
    expect(samePath('/a/b', '/a/c')).toBe(false);
  });
});

describe('what it does with a conflict', () => {
  it('merges CHANGELOG.md itself and leaves every other file to a person', () => {
    expect(splitConflicts(['CHANGELOG.md', 'src/a.txt', ''])).toEqual({ changelog: true, others: ['src/a.txt'] });
    expect(splitConflicts(['CHANGELOG.md'])).toEqual({ changelog: true, others: [] });
  });
});

describe('the Go check after every merge', () => {
  it('builds and vets the module, with the embed directories go:embed needs', () => {
    const s = goCheckScript();
    expect(s).toContain('go build ./... && go vet ./...');
    expect(s).toContain('embed/admin');
    expect(s).toContain('embed/web');
  });

  it('runs Go the one way this repository runs it (scripts/lib/go-build.mjs), as the release gates do', () => {
    const dir = path.join(REPO, 'backend');
    const native = goShellArgv({ dir, checkout: REPO, script: 'go vet ./...', toolchain: 'native', bash: 'bash' });
    expect(native[0]).toBe('bash');
    expect(native[2]).toMatch(/^export FILEX_CHECKOUT='[^']+' GOTOOLCHAIN=go\d+\.\d+\.\d+ && cd '[^']+backend' && go vet \.\/\.\.\.$/);
    const wsl = goShellArgv({ dir, checkout: REPO, script: 'go vet ./...', toolchain: 'wsl' });
    expect(wsl.slice(0, 4)).toEqual(['wsl', '-e', 'bash', '-lc']);
    expect(wsl[4]).toContain('GOFLAGS=-buildvcs=false');
    expect(wsl[4]).toContain('rsync -a --delete');
    // The release plan's Go gates build their command through the same
    // function; a second copy of the WSL recipe is how one of them drifts.
    const planSrc = fs.readFileSync(path.join(REPO, 'scripts', 'release', 'plan.mjs'), 'utf8');
    expect(planSrc).toContain('goShellArgv(');
    expect(planSrc).not.toMatch(/\['wsl', '-e'/);
  });
});

// ── the queue on a real history ─────────────────────────────────────────────

function isolatedEnv(root: string): NodeJS.ProcessEnv {
  const gitconfig = path.join(root, 'gitconfig');
  fs.writeFileSync(
    gitconfig,
    '[user]\n\tname = Queue Test\n\temail = queue@test.invalid\n[init]\n\tdefaultBranch = main\n' +
      '[core]\n\tautocrlf = false\n[commit]\n\tgpgSign = false\n[tag]\n\tgpgSign = false\n',
  );
  const settings = path.join(root, 'train.env');
  fs.writeFileSync(settings, '# nobody is told anything\n');
  const env: NodeJS.ProcessEnv = { ...process.env };
  for (const k of Object.keys(env)) if (k.startsWith('GIT_') || k.startsWith('FILEX_WAKE') || k.startsWith('FILEX_NOTIFY')) delete env[k];
  return { ...env, GIT_CONFIG_GLOBAL: gitconfig, GIT_CONFIG_NOSYSTEM: '1', GIT_TERMINAL_PROMPT: '0', NO_COLOR: '1', FILEX_TRAIN_ENV: settings };
}

function sh(env: NodeJS.ProcessEnv, bin: string, args: string[], cwd?: string) {
  const r = spawnSync(bin, args, { cwd, env, encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });
  if (r.status !== 0) throw new Error(`${bin} ${args.join(' ')} -> ${r.status}\n${r.stdout}\n${r.stderr}`);
  return r.stdout.trim();
}

function write(file: string, text: string) {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, text);
}

const A = '- **A.** There before the train.';
const O = '- **One.** The first branch.';
const T = '- **Two.** The second branch.';
const F = '- **Fix.** The second branch fixed something.';
const changelog = (added: string[], fixed: string[] = []) =>
  `# Changelog\n\n## [Unreleased]\n\n### Added\n\n${added.join('\n')}\n\n${fixed.length ? `### Fixed\n\n${fixed.join('\n')}\n\n` : ''}## [0.1.0] - 2026-01-01\n\n### Added\n\n- **First.** It exists.\n`;

function makeFixture() {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-queue-test-'));
  roots.push(root);
  const env = isolatedEnv(root);
  const repo = path.join(root, 'repo');
  fs.mkdirSync(repo);
  const git = (...args: string[]) => sh(env, 'git', ['-C', repo, ...args]);
  git('init', '-q');
  write(path.join(repo, 'CHANGELOG.md'), changelog([A]));
  write(path.join(repo, 'src/a.txt'), 'one\ntwo\nthree\n');
  git('add', '-A');
  git('commit', '-q', '-m', 'start');

  git('checkout', '-q', '-b', 'feat/one');
  write(path.join(repo, 'CHANGELOG.md'), changelog([O, A]));
  write(path.join(repo, 'src/a.txt'), 'ONE\ntwo\nthree\n');
  git('commit', '-q', '-am', 'feat: one');

  git('checkout', '-q', 'main');
  git('checkout', '-q', '-b', 'feat/two');
  write(path.join(repo, 'CHANGELOG.md'), changelog([T, A], [F]));
  write(path.join(repo, 'src/new.txt'), 'new\n');
  git('add', '-A');
  git('commit', '-q', '-m', 'feat: two');

  git('checkout', '-q', 'main');
  git('checkout', '-q', '-b', 'feat/three');
  write(path.join(repo, 'src/a.txt'), 'uno\ntwo\nthree\n');
  git('commit', '-q', '-am', 'feat: three');
  git('checkout', '-q', 'main');

  write(path.join(root, 'msg', 'feat-one.txt'), 'Merge feat/one: the first branch.\n\n#178 a line that starts with a number sign stays.\n');
  write(path.join(root, 'msg', 'feat-two.txt'), 'Merge feat/two: the second branch.\n');
  write(path.join(root, 'msg', 'feat-three.txt'), 'Merge feat/three: the third branch.\n');
  const queue = path.join(root, 'RELEASE.md');
  write(queue, '# Release\n\n```queue\nfeat/one\nfeat/two    # CHANGELOG conflicts with feat/one\nfeat/three  # src/a.txt conflicts with feat/one\n```\n');
  const runQueue = (...extra: string[]) =>
    spawnSync(process.execPath, [QUEUE, '--queue', queue, '--repo', repo, '--no-go', ...extra], { cwd: root, env, encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });
  return { root, repo, env, git, runQueue, cand: path.join(repo, CANDIDATE_REL) };
}

describe('the merge queue on a real history', () => {
  it(
    'merges in order, solves the changelog, stops for a person on code, and carries on after',
    () => {
      const f = makeFixture();

      // --plan merges nothing.
      const plan = f.runQueue('--plan');
      expect(plan.status, plan.stdout + plan.stderr).toBe(0);
      expect(plan.stdout).toContain('feat/three');
      expect(f.git('rev-list', '--count', 'HEAD')).toBe('1');

      // It never switches branches.
      f.git('checkout', '-q', 'feat/one');
      const wrong = f.runQueue();
      expect(wrong.status).toBe(1);
      expect(wrong.stdout).toContain('check out main first');
      f.git('checkout', '-q', 'main');

      const first = f.runQueue('--check', 'test -f src/a.txt');
      expect(first.status, first.stdout + first.stderr).toBe(3);
      expect(first.stdout).toContain('WAITING FOR A PERSON');
      expect(first.stdout).toContain('src/a.txt');
      expect(first.stdout).toContain('CHANGELOG.md merged by section');

      // Two merge commits, each with two parents and its own message.
      expect(f.git('log', '--first-parent', '--format=%s', '-2')).toBe('Merge feat/two: the second branch.\nMerge feat/one: the first branch.');
      for (const ref of ['HEAD', 'HEAD~1']) expect(f.git('rev-list', '--parents', '-n', '1', ref).split(' ')).toHaveLength(3);
      expect(f.git('log', '-1', '--format=%B', 'HEAD~1')).toContain('#178 a line that starts with a number sign stays.');

      // The changelog: both entries under one heading, the fix in its section.
      const text = fs.readFileSync(path.join(f.repo, 'CHANGELOG.md'), 'utf8');
      const sections = parseBody(splitUnreleased(text)!.body).sections.map((s: { title: string; blocks: Array<{ text: string }> }) => ({
        title: s.title,
        entries: s.blocks.map((b) => b.text),
      }));
      expect(sections).toEqual([
        { title: 'Added', entries: [O, T, A] },
        { title: 'Fixed', entries: [F] },
      ]);
      expect(unreleasedProblems(text)).toEqual([]);

      // The third merge was aborted: nothing half-done is left behind, in
      // the checkout or in the queue's worktree.
      expect(f.git('status', '--porcelain')).toBe('');
      expect(spawnSync('git', ['-C', f.repo, 'rev-parse', '-q', '--verify', 'MERGE_HEAD'], { env: f.env }).status).not.toBe(0);
      expect(spawnSync('git', ['-C', f.cand, 'rev-parse', '-q', '--verify', 'MERGE_HEAD'], { env: f.env }).status).not.toBe(0);
      expect(fs.readFileSync(path.join(f.repo, 'src/a.txt'), 'utf8')).toBe('ONE\ntwo\nthree\n');

      // A person resolves the third once, where the queue says - in its
      // worktree, with rerere on. That moves nothing: main is where it was.
      expect(first.stdout).toContain(`git -C ${f.cand.split(path.sep).join('/')}`);
      const inCand = (...args: string[]) => sh(f.env, 'git', ['-C', f.cand, ...args]);
      spawnSync('git', ['-C', f.cand, '-c', 'rerere.enabled=true', 'merge', '--no-ff', '--no-commit', 'feat/three'], { env: f.env });
      write(path.join(f.cand, 'src/a.txt'), 'ONE (uno)\ntwo\nthree\n');
      inCand('add', 'src/a.txt');
      inCand('-c', 'rerere.enabled=true', 'commit', '--cleanup=whitespace', '-F', path.join(f.root, 'msg', 'feat-three.txt'));
      expect(f.git('log', '-1', '--format=%s')).toBe('Merge feat/two: the second branch.');

      // The next run starts the third over from main, the resolution
      // replays, the checks run on it, and only then main moves.
      const second = f.runQueue('--check', 'grep -q "ONE (uno)" src/a.txt');
      expect(second.status, second.stdout + second.stderr).toBe(0);
      expect(second.stdout.match(/already in/g)).toHaveLength(2);
      expect(f.git('log', '--first-parent', '--format=%s', '-1')).toBe('Merge feat/three: the third branch.');
      expect(fs.readFileSync(path.join(f.repo, 'src/a.txt'), 'utf8')).toBe('ONE (uno)\ntwo\nthree\n');
      expect(f.git('status', '--porcelain')).toBe('');

      // And a run after that finds nothing left to do.
      const third = f.runQueue();
      expect(third.status, third.stdout + third.stderr).toBe(0);
      expect(third.stdout.match(/already in/g)).toHaveLength(3);
      expect(third.stdout).toContain('every branch is in main');
    },
    TIMEOUT,
  );

  it(
    'does not start without a message for every branch it has to merge',
    () => {
      const f = makeFixture();
      fs.rmSync(path.join(f.root, 'msg', 'feat-two.txt'));
      const r = f.runQueue();
      expect(r.status).toBe(1);
      expect(r.stdout).toContain('feat/two: no message');
      expect(f.git('rev-list', '--count', 'HEAD')).toBe('1');
    },
    TIMEOUT,
  );

  it(
    'a red check does not move main: the red merge stays in the queue\'s worktree',
    () => {
      const f = makeFixture();
      const r = f.runQueue('--check', 'test -f does-not-exist');
      expect(r.status, r.stdout + r.stderr).toBe(1);
      expect(r.stdout).toContain('is red');
      expect(r.stdout).toContain('main did not move');
      expect(r.stdout).not.toContain('reset --hard');
      // main, its working tree and its history are as they were.
      expect(f.git('rev-list', '--count', 'HEAD')).toBe('1');
      expect(f.git('log', '-1', '--format=%s')).toBe('start');
      expect(f.git('status', '--porcelain')).toBe('');
      expect(fs.readFileSync(path.join(f.repo, 'src/a.txt'), 'utf8')).toBe('one\ntwo\nthree\n');
      // The merge that was checked is there to look at.
      expect(sh(f.env, 'git', ['-C', f.cand, 'log', '-1', '--format=%s'])).toBe('Merge feat/one: the first branch.');

      // Run again with the check green: the worktree is put back at main's
      // tip, and the merges land one by one.
      const again = f.runQueue('--check', 'test -f src/a.txt');
      expect(again.status, again.stdout + again.stderr).toBe(3);
      expect(f.git('log', '--first-parent', '--format=%s', '-2')).toBe('Merge feat/two: the second branch.\nMerge feat/one: the first branch.');
    },
    TIMEOUT,
  );

  it(
    'does not use, or delete, a directory in its place that is not its worktree',
    () => {
      const f = makeFixture();
      write(path.join(f.cand, 'somebody.txt'), 'mine\n');
      const r = f.runQueue();
      expect(r.status, r.stdout + r.stderr).toBe(1);
      expect(r.stdout).toContain("is not this repository's worktree");
      expect(fs.readFileSync(path.join(f.cand, 'somebody.txt'), 'utf8')).toBe('mine\n');
      expect(f.git('rev-list', '--count', 'HEAD')).toBe('1');
    },
    TIMEOUT,
  );
});

// ── a check reads the workspace packages built from the merge ───────────────
//
// web imports @brftech/filex-core from packages/core/dist. On 2026-11-11 the
// queue's web check ran in the checkout, whose dist was built from an older
// core, and was red for a merge that was right (#321). The fixture: a
// workspace whose `web` depends on `lib`, a checkout holding a dist built
// from lib's OLD source, a branch changing that source, and a check that
// reads the dist. pnpm is a stand-in (--pnpm) that records what it was asked.

function makeWorkspaceFixture(opts: { sheets?: boolean } = {}) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-queue-ws-'));
  roots.push(root);
  const env = isolatedEnv(root);
  const repo = path.join(root, 'repo');
  fs.mkdirSync(repo);
  const git = (...args: string[]) => sh(env, 'git', ['-C', repo, ...args]);
  git('init', '-q');
  write(path.join(repo, '.gitignore'), 'node_modules/\ndist/\n');
  write(path.join(repo, 'pnpm-workspace.yaml'), 'packages:\n  - "packages/*"\n  - "web"\n');
  write(path.join(repo, 'pnpm-lock.yaml'), "lockfileVersion: '9.0'\n");
  write(path.join(repo, 'package.json'), '{ "name": "ws", "private": true }\n');
  write(path.join(repo, 'packages/lib/package.json'), JSON.stringify({ name: 'lib', main: 'dist/lib.js', scripts: { build: 'node build.mjs' } }, null, 2));
  write(
    path.join(repo, 'packages/lib/build.mjs'),
    "import fs from 'node:fs';\nconst v = fs.readFileSync('src/value.txt', 'utf8').trim();\nfs.mkdirSync('dist', { recursive: true });\nfs.writeFileSync('dist/lib.js', `export default ${JSON.stringify(v)};\\n`);\n",
  );
  write(path.join(repo, 'packages/lib/src/value.txt'), 'old\n');
  // A package nobody imports: never built (its build would fail).
  write(path.join(repo, 'packages/solo/package.json'), JSON.stringify({ name: 'solo', main: 'dist/solo.js', scripts: { build: 'node -e "process.exit(7)"' } }, null, 2));
  write(path.join(repo, 'web/package.json'), JSON.stringify({ name: 'web', private: true, dependencies: { lib: 'workspace:*' } }, null, 2));
  if (opts.sheets) {
    // Two packages that ship one stylesheet each from core's sources, in the
    // order each one's order.txt lists them. Nothing imports the web
    // component, so the stylesheet check builds both itself.
    const sheet = (dir: string, name: string, deps: Record<string, string>, src: string) => {
      write(path.join(repo, dir, 'package.json'), JSON.stringify({ name, main: 'dist/index.js', dependencies: deps, scripts: { build: 'node build.mjs' } }, null, 2));
      write(
        path.join(repo, dir, 'build.mjs'),
        [
          "import fs from 'node:fs';",
          "const order = fs.readFileSync('order.txt', 'utf8').split(/\\r?\\n/).filter(Boolean);",
          "fs.mkdirSync('dist', { recursive: true });",
          `fs.writeFileSync('dist/style.css', order.map((f) => fs.readFileSync(${JSON.stringify(src)} + f, 'utf8')).join(''));`,
          "fs.writeFileSync('dist/index.js', 'export {};');",
          '',
        ].join('\n'),
      );
      write(path.join(repo, dir, 'order.txt'), 'a.css\nb.css\n');
    };
    write(path.join(repo, 'packages/core/src/a.css'), '.a{color:red}\n');
    write(path.join(repo, 'packages/core/src/b.css'), '.b{color:blue}\n');
    sheet('packages/core', 'core', {}, 'src/');
    sheet('packages/webcomponent', 'wc', { core: 'workspace:*' }, '../core/src/');
  }
  git('add', '-A');
  git('commit', '-q', '-m', 'start');
  // The checkout's dist, built from the old source - what the maintainer's checkout held.
  write(path.join(repo, 'packages/lib/dist/lib.js'), 'export default "old";\n');

  const branch = (name: string, file: string, text: string | null) => {
    git('checkout', '-q', '-b', name, 'main');
    if (text === null) git('rm', '-q', file);
    else {
      write(path.join(repo, file), text);
      git('add', '-A');
    }
    git('commit', '-q', '-m', name);
    git('checkout', '-q', 'main');
    write(path.join(root, 'msg', msgName(name)), `Merge ${name}.\n`);
  };
  branch('feat/lib', 'packages/lib/src/value.txt', 'new\n');
  branch('feat/docs', 'README.md', 'docs\n');
  branch('feat/more', 'NOTES.md', 'more\n');
  branch('feat/broken', 'packages/lib/src/value.txt', null);
  branch('feat/web', 'web/src/main.ts', 'export {};\n');
  branch('feat/web-big', 'web/src/big.txt', 'a dialog in the shell\n');
  if (opts.sheets) {
    branch('feat/sheet', 'packages/core/src/a.css', '.a{color:green}\n');
    branch('feat/sheet-drift', 'packages/webcomponent/order.txt', 'b.css\na.css\n');
  }

  const calls = path.join(root, 'pnpm-calls.log');
  const fake = path.join(root, 'fake-pnpm.mjs');
  write(
    fake,
    [
      "import { execSync } from 'node:child_process';",
      "import fs from 'node:fs';",
      "import path from 'node:path';",
      'const args = process.argv.slice(2);',
      `const log = (l) => fs.appendFileSync(${JSON.stringify(calls)}, l + '\\n');`,
      "if (args[0] === 'install') { log('install'); fs.mkdirSync('node_modules', { recursive: true }); process.exit(0); }",
      // `-C web build` / `-C web size`: the size check is red while web/src/big.txt is there.
      "if (args[0] === '-C') { log(args[1] + ' ' + args[2]); process.exit(args[2] === 'size' && fs.existsSync(path.join(args[1], 'src', 'big.txt')) ? 1 : 0); }",
      // `--filter ./a [--filter ./b] run build`: each one built, in that order.
      "const dirs = args.flatMap((a, i) => (args[i - 1] === '--filter' ? [a.replace(/^\\.\\//, '')] : []));",
      'for (const dir of dirs) {',
      "  log('build ' + dir);",
      "  const pkg = JSON.parse(fs.readFileSync(path.join(dir, 'package.json'), 'utf8'));",
      "  try { execSync(pkg.scripts.build, { cwd: dir, stdio: 'inherit' }); } catch (e) { process.exit(e.status || 1); }",
      '}',
      '',
    ].join('\n'),
  );
  const q = (s: string) => `'${s.split(path.sep).join('/')}'`;
  const pnpm = `${q(process.execPath)} ${q(fake)}`;
  const check = `grep -q '"new"' packages/lib/dist/lib.js`;
  const runQueue = (branches: string[], ...extra: string[]) => {
    write(path.join(root, 'RELEASE.md'), `\`\`\`queue\n${branches.join('\n')}\n\`\`\`\n`);
    return spawnSync(process.execPath, [QUEUE, '--queue', path.join(root, 'RELEASE.md'), '--repo', repo, '--no-go', '--pnpm', pnpm, '--check', check, ...extra], {
      cwd: root,
      env,
      encoding: 'utf8',
      maxBuffer: 64 * 1024 * 1024,
    });
  };
  const called = () => (fs.existsSync(calls) ? fs.readFileSync(calls, 'utf8').trim().split('\n') : []);
  return { root, repo, env, git, runQueue, called, cand: path.join(repo, CANDIDATE_REL) };
}

describe('a check reads the workspace packages built from the merge', () => {
  it(
    'a stale dist is not what the checks read: the merge\'s own source is built, once, and proved after',
    () => {
      const f = makeWorkspaceFixture();
      const r = f.runQueue(['feat/lib', 'feat/docs']);
      expect(r.status, r.stdout + r.stderr).toBe(0);
      // Installed once, lib built once - from feat/lib's source - and proved
      // for feat/docs; solo, which nothing imports, never built.
      expect(f.called()).toEqual(['install', 'build packages/lib']);
      expect(r.stdout).toContain('packages/lib already built from this source');
      expect(f.git('log', '--first-parent', '--format=%s', '-2')).toBe('Merge feat/docs.\nMerge feat/lib.');
      // The checkout's own dist is not the queue's: untouched.
      expect(fs.readFileSync(path.join(f.repo, 'packages/lib/dist/lib.js'), 'utf8')).toBe('export default "old";\n');

      // A dist that is not the file the queue built is not trusted.
      write(path.join(f.cand, 'packages/lib/dist/lib.js'), 'export default "tampered";\n');
      const more = f.runQueue(['feat/more']);
      expect(more.status, more.stdout + more.stderr).toBe(0);
      expect(f.called()).toEqual(['install', 'build packages/lib', 'build packages/lib']);
      expect(more.stdout).toContain('built packages/lib');
    },
    TIMEOUT,
  );

  it(
    'a build that fails is red, the checks do not run, and main does not move',
    () => {
      const f = makeWorkspaceFixture();
      const before = f.git('rev-parse', 'HEAD');
      const r = f.runQueue(['feat/broken']);
      expect(r.status, r.stdout + r.stderr).toBe(1);
      expect(r.stdout).toContain('packages/lib: its build failed');
      expect(r.stdout).toMatch(/not run: it needs "workspace packages/);
      expect(f.git('rev-parse', 'HEAD')).toBe(before);
      expect(r.stdout).toContain('main did not move');
    },
    TIMEOUT,
  );

  it(
    'a merge that changed the admin app is built and its main chunk measured, after the packages; over the limit is red',
    () => {
      const f = makeWorkspaceFixture();
      // feat/lib first: the fixture's check reads lib's new value.
      const r = f.runQueue(['feat/lib', 'feat/web', 'feat/docs']);
      expect(r.status, r.stdout + r.stderr).toBe(0);
      // feat/lib changed no part of the app, feat/web did (lib proved, the
      // app built once), feat/docs changed nothing the chunk is made of.
      expect(f.called()).toEqual(['install', 'build packages/lib', 'web build', 'web size']);
      expect(r.stdout).toContain('web: the admin app builds and its main chunk fits the precache');

      const before = f.git('rev-parse', 'HEAD');
      const big = f.runQueue(['feat/web-big']);
      expect(big.status, big.stdout + big.stderr).toBe(1);
      expect(f.called().slice(-2)).toEqual(['web build', 'web size']);
      expect(f.git('rev-parse', 'HEAD')).toBe(before);
      expect(big.stdout).toContain('main did not move');

      const skipped = f.runQueue(['feat/web-big'], '--no-web');
      expect(skipped.status, skipped.stdout + skipped.stderr).toBe(0);
      expect(f.called().filter((c) => c.startsWith('web ')), '--no-web builds no app').toHaveLength(4);
    },
    TIMEOUT,
  );

  it(
    "a merge that changed core or the web component compares their shipped style.css; another order is red",
    () => {
      const f = makeWorkspaceFixture({ sheets: true });
      const r = f.runQueue(['feat/lib', 'feat/sheet']);
      expect(r.status, r.stdout + r.stderr).toBe(0);
      // feat/lib touched neither sheet. feat/sheet changed core: core built
      // again by the workspace gate, the app measured, and the web component
      // (which nothing imports here) built by the check itself.
      expect(f.called()).toEqual([
        'install',
        'build packages/core',
        'build packages/lib',
        'build packages/core',
        'web build',
        'web size',
        'build packages/webcomponent',
      ]);
      expect(r.stdout).toContain("packages: the web component's style.css is core's, byte for byte");

      // The same rules in another order: what 0.63's lazy Connections overlay did.
      const before = f.git('rev-parse', 'HEAD');
      const drift = f.runQueue(['feat/sheet-drift']);
      expect(drift.status, drift.stdout + drift.stderr).toBe(1);
      expect(f.called().slice(-1)).toEqual(['build packages/webcomponent']);
      expect(f.called().filter((c) => c.startsWith('web ')), 'the web component is not in the app').toHaveLength(2);
      expect(f.git('rev-parse', 'HEAD')).toBe(before);
      expect(drift.stdout).toContain('main did not move');

      const skipped = f.runQueue(['feat/sheet-drift'], '--no-web');
      expect(skipped.status, skipped.stdout + skipped.stderr).toBe(0);
      expect(f.called().filter((c) => c === 'build packages/webcomponent'), '--no-web compares no sheet').toHaveLength(2);
    },
    TIMEOUT,
  );
});

// ── an embargoed branch is tested here, since no CI sees it (#361) ──────────
//
// The owner's decision of 2026-11-18: the private forge runs no pipeline any
// more. GitHub cannot see an embargoed branch (sec/<name>) before the patch
// release that ships it, and GitHub's temporary private forks of a security
// advisory run no CI. So the queue tests it where it runs: the build and vet
// every merge gets, and the Go tests of the packages it changed and of their
// importers. Until then the forge's runner ran the whole chain on it and the
// queue refused a tip without a green one (task #182, --embargo-unchecked).

describe('an embargoed branch, tested by the queue', () => {
  const has = (dirs: string[]) => (d: string) => dirs.includes(d.replace(/^\.\//, ''));
  const wt = path.join(os.tmpdir(), 'mq-wt');

  it('runs the tests of the Go packages an embargoed branch changed, and their importers', () => {
    expect(isEmbargoed('sec/hole')).toBe(true);
    expect(isEmbargoed('fix/sec-thing')).toBe(false);
    // A toolchain named, not this machine's: the build host's web job runs in
    // an image without Go, where goShellArgv answers "no Go toolchain" (#471).
    const g = embargoGoGate({ branch: 'sec/hole', changed: ['backend/internal/perm/upgrade.go', 'CHANGELOG.md'], wt, bash: 'bash', hasGoFiles: has(['internal/perm']), toolchain: 'native' })!;
    expect(g.name).toMatch(/^go: test the packages sec\/hole changed and their importers/);
    const line = g.cmd.join(' ');
    expect(line).toContain(`FILEX_GO_DIRS=${shq('./internal/perm')}`);
    expect(line).toContain('scripts/release/gates/go-targeted.sh');
    expect(line, 'the app-plugin tests need the echo fixture').toContain('scripts/build-wasm-fixture.sh');
    expect(line).not.toContain('FILEX_GO_RACE');
  });

  it('tests the whole module for a change it cannot place, and nothing for a branch that is not embargoed or changed no Go', () => {
    const all = embargoGoGate({ branch: 'sec/hole', changed: ['backend/go.mod'], wt, bash: 'bash', hasGoFiles: has([]), toolchain: 'native' })!;
    expect(all.cmd.join(' ')).toContain(`FILEX_GO_DIRS=${shq('./...')}`);
    expect(embargoGoGate({ branch: 'fix/thing', changed: ['backend/internal/perm/upgrade.go'], wt, bash: 'bash', hasGoFiles: has(['internal/perm']) })).toBeNull();
    expect(embargoGoGate({ branch: 'sec/docs', changed: ['docs/SECURITY.md'], wt, bash: 'bash', hasGoFiles: has([]) })).toBeNull();
  });

  it('asks the forge nothing, and takes no --embargo-unchecked', () => {
    expect(() => parseArgs(['--queue', 'q', '--embargo-unchecked', 'why'])).toThrow(/unknown option --embargo-unchecked/);
    const src = fs.readFileSync(path.join(REPO, 'scripts', 'train', 'merge-queue.mjs'), 'utf8');
    expect(src).not.toMatch(/EMBARGO_API|EMBARGO_TOKEN_FILE|pipelinesFor|Embargo-Unchecked/);
    expect(fs.existsSync(path.join(REPO, '.gitlab-ci.yml')), 'no pipeline on the private forge').toBe(false);
  });

  it(
    'on a real history: an embargoed branch merges like any other, without a word to a forge',
    () => {
      const f = makeFixture();
      f.git('checkout', '-q', '-b', 'sec/hole');
      write(path.join(f.repo, 'src/hole.txt'), 'closed\n');
      f.git('add', '-A');
      f.git('commit', '-q', '-m', 'fix: the hole');
      f.git('checkout', '-q', 'main');
      write(path.join(f.root, 'msg', 'sec-hole.txt'), 'Merge sec/hole: the hole is closed.\n');
      write(path.join(f.root, 'RELEASE.md'), '```queue\nsec/hole\n```\n');
      const r = f.runQueue();
      expect(r.status, r.stdout + r.stderr).toBe(0);
      const body = f.git('log', '-1', '--format=%B');
      expect(body).toContain('Merge sec/hole: the hole is closed.');
      expect(body).not.toContain('Embargo-Unchecked');
    },
    TIMEOUT,
  );
});


// ── the task trailer ────────────────────────────────────────────────────────
//
// 2026-12-17: the maintainers' board moves a task by the trailers of the
// commits on the release branch - `Task: <board>#<n>` finishes it,
// `Refs-Task: <board>#<n>` only names it. Until then a task's number stood in
// a subject as "(#173)", a board task one day and a GitHub pull request the
// next, and finished tasks waited on the board for somebody to move them. The
// board here is a placeholder: the real one is the checkout's own setting.

/** What `git interpret-trailers --parse` reads out of a message. */
function trailersOf(message: string): string[] {
  const r = spawnSync('git', ['interpret-trailers', '--parse'], { input: message, encoding: 'utf8' });
  expect(r.status, r.stderr).toBe(0);
  return r.stdout.split('\n').filter(Boolean);
}

describe('the task trailer', () => {
  it('reads the task a branch is named for, and no number that is a release wave', () => {
    expect(branchTask('feat/503-task-trailers')).toBe(503);
    expect(branchTask('fix/7')).toBe(7);
    expect(branchTask('docs/68-winget-desktop-live')).toBe(68);
    expect(branchTask('sec/12-hole')).toBe(12);
    for (const b of ['docs/069-audit', 'docs/0692-flaky-ops', 'fix/055-desktop-upgrade', 'feat/one', 'feat/12x', 'Feat/12-x', 'feat/a/12-x', 'main', 'sec/serve-inert-doors', '', '503-x']) {
      expect(branchTask(b), b).toBeNull();
    }
  });

  it('adds "Task: <board>#<n>" as a trailer git reads, to the trailer block when there is one', () => {
    const plain = withTaskTrailer('Merge feat/12-x: a change\n', { branch: 'feat/12-x', board: 'acme-board' });
    expect(plain).toEqual({ message: 'Merge feat/12-x: a change\n\nTask: acme-board#12\n', trailer: 'Task: acme-board#12' });
    expect(trailersOf(plain.message)).toEqual(['Task: acme-board#12']);

    const withBlock = withTaskTrailer('Merge feat/12-x: a change\n\nWhat it does.\n\nCo-Authored-By: Someone <someone@example.com>\n\n', {
      branch: 'feat/12-x',
      board: 'acme-board',
    });
    expect(withBlock.message).toBe('Merge feat/12-x: a change\n\nWhat it does.\n\nCo-Authored-By: Someone <someone@example.com>\nTask: acme-board#12\n');
    expect(trailersOf(withBlock.message)).toEqual(['Co-Authored-By: Someone <someone@example.com>', 'Task: acme-board#12']);

    // A last paragraph of prose is not a trailer block: the line gets its own.
    const prose = withTaskTrailer('Merge fix/9-y: a fix\n\nChecked on a build host (go 1.27): ok.\n', { branch: 'fix/9-y', board: 'acme-board' });
    expect(prose.message.endsWith('ok.\n\nTask: acme-board#9\n')).toBe(true);
    expect(trailersOf(prose.message)).toEqual(['Task: acme-board#9']);

    // A message written on Windows keeps no carriage return beside the line.
    expect(withTaskTrailer('Merge fix/9-y: a fix\r\n', { branch: 'fix/9-y', board: 'b' }).message).toBe('Merge fix/9-y: a fix\n\nTask: b#9\n');
  });

  it('leaves a message alone that names a task already, a branch named for none, and a checkout with no board', () => {
    for (const m of [
      'Merge feat/12-x: a change\n\nTask: acme-board#40\n',
      'Merge feat/12-x: a change\n\nRefs-Task: acme-board#12\nCo-Authored-By: Someone <someone@example.com>\n',
      'Merge feat/12-x: a change\n\nrefs-task: other#3\n',
    ]) {
      expect(withTaskTrailer(m, { branch: 'feat/12-x', board: 'acme-board' }), m).toEqual({ message: m, trailer: null });
    }
    const m = 'Merge docs/069-audit: the audit\n';
    expect(withTaskTrailer(m, { branch: 'docs/069-audit', board: 'acme-board' })).toEqual({ message: m, trailer: null });
    expect(withTaskTrailer(m, { branch: 'feat/12-x', board: null })).toEqual({ message: m, trailer: null });
    expect(withTaskTrailer(m, { branch: 'feat/12-x', board: 'two words' })).toEqual({ message: m, trailer: null });
  });

  it('names no board in the script: the checkout names its own', () => {
    const src = fs.readFileSync(path.join(REPO, 'scripts', 'train', 'merge-queue.mjs'), 'utf8');
    const boards = [...src.matchAll(/Task: ([A-Za-z0-9._-]+)#/g)].map((m) => m[1]);
    expect(boards.filter((b) => b !== '<board>' && b !== '$')).toEqual([]);
    expect(src).toContain("'config', '--get', 'filex.taskBoard'");
  });

  function makeTaskFixture(board: string | null) {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), 'filex-queue-task-'));
    roots.push(root);
    const env = isolatedEnv(root);
    const repo = path.join(root, 'repo');
    fs.mkdirSync(repo);
    const git = (...args: string[]) => sh(env, 'git', ['-C', repo, ...args]);
    git('init', '-q');
    if (board) git('config', 'filex.taskBoard', board);
    write(path.join(repo, 'src/a.txt'), 'a\n');
    git('add', '-A');
    git('commit', '-q', '-m', 'start');
    const branch = (name: string, file: string) => {
      git('checkout', '-q', '-b', name, 'main');
      write(path.join(repo, file), `${name}\n`);
      git('add', '-A');
      git('commit', '-q', '-m', `work on ${name}`);
      git('checkout', '-q', 'main');
    };
    branch('feat/12-numbered', 'src/twelve.txt');
    branch('fix/13-named', 'src/thirteen.txt');
    branch('docs/069-wave', 'src/wave.txt');
    write(path.join(root, 'msg', 'feat-12-numbered.txt'), 'Merge feat/12-numbered: a numbered branch\n\nCo-Authored-By: Queue Test <queue@test.invalid>\n');
    write(path.join(root, 'msg', 'fix-13-named.txt'), 'Merge fix/13-named: it names its own task\n\nRefs-Task: acme-board#99\n');
    write(path.join(root, 'msg', 'docs-069-wave.txt'), 'Merge docs/069-wave: a release wave\n');
    const queue = path.join(root, 'RELEASE.md');
    write(queue, '```queue\nfeat/12-numbered\nfix/13-named\ndocs/069-wave\n```\n');
    const runQueue = (...extra: string[]) =>
      spawnSync(process.execPath, [QUEUE, '--queue', queue, '--repo', repo, '--no-go', ...extra], { cwd: root, env, encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });
    return { root, git, runQueue };
  }

  it(
    'on a real history: the merge of a numbered branch says "Task:", the others are as written',
    () => {
      const f = makeTaskFixture('acme-board');
      const plan = f.runQueue('--plan');
      expect(plan.status, plan.stdout + plan.stderr).toBe(0);
      expect(plan.stdout).toContain('Task: acme-board#12');
      expect(plan.stdout).not.toContain('Task: acme-board#13');

      const r = f.runQueue();
      expect(r.status, r.stdout + r.stderr).toBe(0);
      expect(r.stdout).toContain('its message says "Task: acme-board#12"');
      const trailers = (ref: string) => f.git('log', '-1', '--format=%(trailers:only,unfold)', ref).split('\n').filter(Boolean);
      // HEAD~2 is the first merge, HEAD the last (first parents).
      expect(trailers('HEAD~2')).toEqual(['Co-Authored-By: Queue Test <queue@test.invalid>', 'Task: acme-board#12']);
      expect(trailers('HEAD~1')).toEqual(['Refs-Task: acme-board#99']);
      expect(trailers('HEAD')).toEqual([]);
      expect(f.git('log', '-1', '--format=%B', 'HEAD~2')).toBe('Merge feat/12-numbered: a numbered branch\n\nCo-Authored-By: Queue Test <queue@test.invalid>\nTask: acme-board#12');
      // The message file the queue was given is as it was written.
      expect(fs.readFileSync(path.join(f.root, 'msg', 'feat-12-numbered.txt'), 'utf8')).not.toContain('Task:');
    },
    TIMEOUT,
  );

  it(
    'on a real history: with no board it adds nothing, and says which branches go without',
    () => {
      const f = makeTaskFixture(null);
      const r = f.runQueue();
      expect(r.status, r.stdout + r.stderr).toBe(0);
      expect(r.stdout).toContain('task trailers: off');
      expect(r.stdout).toContain('feat/12-numbered, fix/13-named get no "Task:" line');
      expect(f.git('log', '-1', '--format=%(trailers:only,unfold)', 'HEAD~2').trim()).toBe('Co-Authored-By: Queue Test <queue@test.invalid>');
    },
    TIMEOUT,
  );

  it(
    'does not start on a board name it cannot write into a trailer',
    () => {
      const f = makeTaskFixture('two words');
      const r = f.runQueue();
      expect(r.status).toBe(1);
      expect(r.stdout).toContain('git config filex.taskBoard is "two words"');
      expect(f.git('rev-list', '--count', 'HEAD')).toBe('1');
      expect(taskBoard(path.join(f.root, 'repo'))).toMatchObject({ board: null });
    },
    TIMEOUT,
  );
});
