// One way to run `go build` from a node script, on every machine this repo is
// built on.
//
// ⚠ Why this is not simply `go build`: on the maintainer's Windows workstation
// the Go toolchain lives in WSL while node and pnpm run on Windows. A plain
// `go build` there is ENOENT, and `pnpm run build:backend` — a documented step
// of `build:all` — could not run at all. The fallback cross-builds a Windows
// binary through WSL instead. That is the only platform-specific branch, and it
// is about where the TOOLCHAIN lives, not about filex behaving differently.
//
// ⚠ The WSL build writes into the Linux side's own /tmp and only then copies
// the result out. Building straight onto /mnt/<drive> means the linker writes a
// ~180 MB file through the 9p bridge in many small seeks; one copy is the
// cheaper and the more predictable of the two.
//
// Used by scripts/build-backend.mjs (the backend binary),
// e2e/shots/capture.mjs (the example plugin its plugins screenshot installs)
// and e2e/shots/scene.mjs (a LINUX build of this tree, for the scene that runs
// inside the full container image — `goos`/`goarch` below), and by
// scripts/release/plan.mjs (which toolchain runs the release's Go gates).

import { spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, readFileSync, rmSync, statSync } from 'node:fs';
import { randomBytes } from 'node:crypto';
import path from 'node:path';

const lastLines = (s, n) => String(s ?? '').trim().split(/\r?\n/).slice(-n).join('\n');

export function nativeGo() {
  const r = spawnSync('go', ['version'], { encoding: 'utf8', windowsHide: true });
  return r.status === 0 ? r.stdout.trim() : null;
}

export function wslGo() {
  if (process.platform !== 'win32') return null;
  const r = spawnSync('wsl', ['-e', 'bash', '-lc', 'go version'], { encoding: 'utf8', windowsHide: true });
  return r.status === 0 ? r.stdout.trim() : null;
}

/**
 * C:\a\b → /mnt/c/a/b. On Windows only drive-letter paths can be reached from
 * WSL. Off Windows there is no WSL in between: an absolute path already is the
 * path Linux reads, and is returned as it is (the repo's own tests build these
 * snippets on a Linux CI runner too — 2026-09-26, v0.46.1's first CI run).
 */
export function toWslPath(winPath) {
  const drive = /^([A-Za-z]):[\\/](.*)$/;
  const m = drive.exec(String(winPath)) ?? drive.exec(path.resolve(winPath));
  if (m) return `/mnt/${m[1].toLowerCase()}/${m[2].replace(/\\/g, '/')}`;
  if (process.platform !== 'win32' && path.isAbsolute(winPath)) return path.resolve(winPath);
  throw new Error(`cannot express ${path.resolve(winPath)} as a WSL path (not on a drive letter)`);
}

/** Single-quote a word for bash. */
const shq = (s) => `'${String(s).split("'").join(`'"'"'`)}'`;

/** The nearest directory above `dir` (itself included) holding `marker`. */
function upTo(dir, marker) {
  let d = path.resolve(dir);
  for (;;) {
    if (existsSync(path.join(d, marker))) return d;
    const up = path.dirname(d);
    if (up === d) return null;
    d = up;
  }
}

/** The repository `dir` belongs to (a worktree's `.git` is a file). */
export function repoRootOf(dir) {
  return upTo(dir, '.git') ?? path.resolve(dir);
}

/** The Go module `dir` belongs to: the directory holding its go.mod. */
export function moduleRootOf(dir) {
  return upTo(dir, 'go.mod') ?? path.resolve(dir);
}

/**
 * A bash snippet that mirrors the Go module `dir` belongs to onto WSL's own
 * disk (~/wt/<repository>/<module path in it>) and changes into `dir`'s place
 * inside the mirror. Every Go call this repository makes through WSL starts
 * with it. Only the module is copied: no Go test here reads outside backend/
 * (web/tests/deploy/goWslMirror.test.ts, "no Go test reads a file outside the
 * backend module"), and it is a third of the tree.
 *
 * ⚠⚠ Never run Go on /mnt/<drive>. /mnt/g is a 9P bridge: Go reads and hashes
 * every package source on each build, and each read goes through dllhost.exe
 * (Plan9FileSystem) on the Windows side — 0.5-0.9 of a core per test run, 8.4
 * hours of CPU in two days, a workstation stuck at 60-80% (2026-09-26, lessons
 * #577 and #578). rsync copies only what changed, so a later run costs seconds.
 * The second rsync is not a typo: a file saved while the first one reads it
 * (an editor's temp file) ends that pass with code 23/24.
 */
export function wslMirrorCd(dir) {
  const mod = moduleRootOf(dir);
  const repo = repoRootOf(mod);
  const slashed = (p) => p.split(path.sep).join('/');
  const name = path.basename(repo).replace(/[^A-Za-z0-9._-]/g, '_');
  const modRel = slashed(path.relative(repo, mod));
  const rel = slashed(path.relative(mod, path.resolve(dir)));
  const mirror = `$HOME/wt/${name}${modRel ? `/${modRel}` : ''}`;
  const sync = `rsync -a --delete --exclude node_modules --exclude .git ${shq(`${toWslPath(mod)}/`)} "${mirror}/"`;
  return [
    'command -v rsync >/dev/null || { echo "rsync is not installed in WSL (sudo apt install rsync)" >&2; exit 1; }',
    `mkdir -p "${mirror}"`,
    `{ ${sync} || ${sync}; }`,
    `cd "${mirror}${rel ? `/${rel}` : ''}"`,
  ].join(' && ');
}

let toolchainSeen = null;

/**
 * Where Go runs on this machine: 'native', 'wsl' (the maintainer's Windows
 * workstation) or 'none'. Asked once per process.
 */
export function goToolchain() {
  if (toolchainSeen === null) toolchainSeen = nativeGo() ? 'native' : wslGo() ? 'wsl' : 'none';
  return toolchainSeen;
}

/**
 * [bin, ...args] that run the shell `script` in `dir` with this machine's Go:
 * natively in `dir` itself, or under WSL in the mirror of `dir`'s Go module
 * (wslMirrorCd - never on /mnt). `$FILEX_CHECKOUT` is the checkout as that
 * shell reaches it: a script is read from it, or one built file written back
 * into it; Go never runs on it. `more` is appended to the same `export`
 * (` NAME=value ...`, already quoted): written into the command, never the
 * environment, because a variable that fails to cross from Windows into WSL
 * is a variable the command silently goes without.
 *
 * Under WSL GOFLAGS=-buildvcs=false: a worktree's `.git` file names a Windows
 * path WSL's git cannot follow, and `go build` stamps VCS info by default
 * (lesson #450).
 *
 * The release's Go gates (scripts/release/plan.mjs) and the train's merge
 * queue (scripts/train/merge-queue.mjs) both run Go through this.
 */
/**
 * The Go version the module in `dir` asks for, as a GOTOOLCHAIN value
 * ("go1.26.11"): its `toolchain` line when it has one, else its `go` line
 * ("go1.26.0"); null when no go.mod can be read. `dir` may be the module
 * directory or one below it.
 *
 * ⚠ The toolchain line wins (0.64.0): go 1.26.0 builds a wasip1 module that
 * starts with 36 MiB of memory (575 pages; 1.26.5 and later: 63), over the
 * 32 MB an administrator may give a thumbnail app, so the echo fixture built
 * on GitHub (setup-go reads only the go line, 1.26.0) failed
 * TestDrawThumbnail_LimitsTheAdministratorSets while every machine with a
 * newer Go passed it. The go line stays the minimum the module asks of
 * whoever builds against it; the toolchain line is the Go its own builds and
 * tests run (the go command switches to it by itself, as CI's does).
 *
 * WHY every Go gate is pinned to it: the machine's own Go is not the Go the
 * release ships. The images build with go.mod's golang:<major.minor> and CI reads
 * `go-version-file: backend/go.mod`, while a workstation or a release
 * workspace may have anything newer. Go 1.26 changed http.Client (a jar's
 * cookies are now chosen by req.Host), which turned two passing tests red on
 * a 1.27 machine for a release built with 1.25 (task #254): the gate was
 * answering about a toolchain nobody ships. go.mod is the single source.
 */
export function goModToolchain(dir) {
  let at = path.resolve(String(dir ?? '.'));
  for (let up = 0; up < 4; up++) {
    const f = path.join(at, 'go.mod');
    if (existsSync(f)) {
      const text = readFileSync(f, 'utf8');
      const tc = /^toolchain\s+go(\d+)\.(\d+)\.(\d+)\s*$/m.exec(text);
      if (tc) return `go${tc[1]}.${tc[2]}.${tc[3]}`;
      const m = /^go\s+(\d+)\.(\d+)(?:\.(\d+))?\s*$/m.exec(text);
      return m ? `go${m[1]}.${m[2]}.${m[3] ?? '0'}` : null;
    }
    const parent = path.dirname(at);
    if (parent === at) break;
    at = parent;
  }
  return null;
}

export function goShellArgv({ dir, checkout, script, more = '', toolchain = goToolchain(), bash = 'bash', gotoolchain = goModToolchain(dir) }) {
  // GOTOOLCHAIN from the module's go.mod, so the gate answers about the Go
  // the release ships, not about the machine's (task #254).
  const pin = gotoolchain ? ` GOTOOLCHAIN=${gotoolchain}` : '';
  const fwd = (p) => String(p).split('\\').join('/');
  if (toolchain === 'native') return [bash, '-c', `export FILEX_CHECKOUT=${shq(fwd(checkout))}${pin}${more} && cd ${shq(fwd(dir))} && ${script}`];
  if (toolchain === 'wsl') {
    return ['wsl', '-e', 'bash', '-lc', `${wslMirrorCd(dir)} && export PATH=/usr/local/go/bin:$PATH GOFLAGS=-buildvcs=false FILEX_CHECKOUT=${shq(toWslPath(checkout))}${pin}${more} && ${script}`];
  }
  return ['node', '-e', 'console.error("no Go toolchain: go is not on PATH, and WSL has none either"); process.exit(1)'];
}

/**
 * goBuild builds `pkg` (relative to `cwd`, e.g. `./cmd/filex`) into `out`.
 *
 * Always CGO_ENABLED=0 — the same as CI and goreleaser, and the only setting
 * the WSL cross-build can honour. Throws with the compiler's own output when
 * the build fails, and with an explanation when there is no toolchain at all.
 *
 * `goos`/`goarch` name a target other than the machine running node. Unset,
 * nothing changes: a native toolchain builds for its own host, and the WSL
 * branch builds windows/amd64, because that is the host node runs on.
 *
 * `buildmode` is passed as `-buildmode=<it>` when set: an app module is
 * `goos: 'wasip1', goarch: 'wasm', buildmode: 'c-shared'` (a reactor whose
 * `//go:wasmexport` functions are the module's exports).
 *
 * Returns `{ out, toolchain }`, where toolchain says which branch was taken.
 */
export function goBuild({ cwd, pkg, out, ldflags = '-s -w', trimpath = true, log = () => {}, goos = '', goarch = '', buildmode = '' }) {
  const outAbs = path.resolve(out);
  mkdirSync(path.dirname(outAbs), { recursive: true });
  const flags = [
    ...(trimpath ? ['-trimpath'] : []),
    ...(ldflags ? [`-ldflags=${ldflags}`] : []),
    ...(buildmode ? [`-buildmode=${buildmode}`] : []),
  ];

  const native = nativeGo();
  if (native) {
    log(`${native}${goos ? ` (for ${goos}/${goarch || 'amd64'})` : ''} → ${outAbs}`);
    const r = spawnSync('go', ['build', ...flags, '-o', outAbs, pkg], {
      cwd,
      env: {
        ...process.env,
        CGO_ENABLED: '0',
        ...(goos ? { GOOS: goos, GOARCH: goarch || 'amd64' } : {}),
      },
      stdio: ['ignore', 'inherit', 'pipe'],
      encoding: 'utf8',
      windowsHide: true,
    });
    if (r.status !== 0) {
      throw new Error(`go build ${pkg} failed (exit ${r.status})\n${lastLines(r.stderr, 40)}`);
    }
    return { out: outAbs, toolchain: native };
  }

  const wsl = wslGo();
  if (!wsl) {
    throw new Error(
      'no Go toolchain: `go` is not on this PATH' +
        (process.platform === 'win32' ? ', and `wsl -e bash -lc "go version"` failed too' : '') +
        '. Install Go (backend/go.mod names the version) and re-run.',
    );
  }
  const targetOS = goos || 'windows';
  const targetArch = goarch || 'amd64';
  const scratch = `/tmp/filex-gobuild-${randomBytes(6).toString('hex')}${path.extname(outAbs)}`;
  const script = [
    wslMirrorCd(cwd),
    `CGO_ENABLED=0 GOOS=${shq(targetOS)} GOARCH=${shq(targetArch)} go build ${flags.map(shq).join(' ')} -o ${shq(scratch)} ${shq(pkg)}`,
    `cp ${shq(scratch)} ${shq(toWslPath(outAbs))}`,
  ].join(' && ');
  log(`${wsl} (WSL, cross-building for ${targetOS}/${targetArch}) → ${outAbs}`);
  rmSync(outAbs, { force: true });
  const r = spawnSync('wsl', ['-e', 'bash', '-lc', script], {
    stdio: ['ignore', 'inherit', 'pipe'],
    encoding: 'utf8',
    windowsHide: true,
  });
  spawnSync('wsl', ['-e', 'rm', '-f', scratch], { stdio: 'ignore', windowsHide: true });
  if (r.status !== 0) {
    throw new Error(`go build ${pkg} through WSL failed (exit ${r.status})\n${lastLines(r.stderr, 40)}`);
  }
  if (!existsSync(outAbs) || statSync(outAbs).size === 0) {
    throw new Error(`go build through WSL reported success but ${outAbs} is missing or empty`);
  }
  return { out: outAbs, toolchain: `${wsl} via WSL` };
}
