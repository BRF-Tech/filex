// The Go test shards: what scripts/test-shards.json says, read and checked.
//
// One list for every runner (task #171): the build host's chain
// (scripts/chain), GitHub Actions and CircleCI all ask scripts/test-shards.mjs
// for the same shards, so the three cannot drift apart. Pure apart from
// reading the backend's files; the Go toolchain is only asked by the CLI
// (`go list ./...`, `go test -list`), never here.
//
// The list has three layers:
//
//   units     the smallest pieces. A sharded package (internal/api/handlers,
//             internal/wasmplugin: each alone runs longer than any other
//             package) is cut into units by TEST FILE; the unit's -run regex
//             is the exact names of the tests in its files. Every other
//             package belongs to a package unit.
//   rest      in each sharded package one unit is marked `rest`: it also
//             takes every test file no unit lists - a file added tomorrow
//             runs there, without anyone editing the list. Among the package
//             units one is `rest` as well: every package `go list ./...`
//             knows that no unit names (a package added tomorrow).
//   profiles  how the units are run: `go` (plain go test, the Go gate) runs
//             three handlers units per job, `race` (go test -race) one. A
//             profile uses every unit exactly once.
//
// ⚠ The -run regex names tests exactly (`^(TestA|TestB)$`), not by a prefix
// or a letter range: a range splits by how tests happen to be NAMED, and a
// new test then lands wherever its name falls, balanced or not. A file is a
// feature's tests, written together and of a similar cost; it moves as one.

import fs from 'node:fs';
import path from 'node:path';

/** A unit or shard name: what a CI job and the chain's job name are built from. */
export const NAME = /^[a-z0-9][a-z0-9-]*$/;

/**
 * Longest -run regex a shard may carry. Linux limits ONE argument (or one
 * environment entry, the chain passes it as RUN=...) to 128 KiB
 * (MAX_ARG_STRLEN); past it the exec fails with "Argument list too long".
 */
export const MAX_RUN_CHARS = 100_000;

const PKG_PATH = /^\.\/[A-Za-z0-9_.\-/]+$/;

// ── Go source ───────────────────────────────────────────────────────────────

/**
 * The Go source with every comment and every string/rune literal's contents
 * blanked to spaces (newlines kept), so a test written INSIDE a raw string -
 * a Go program a test compiles, `func TestX` on a line of its own - is not
 * read as a test of this package.
 */
export function maskGo(src) {
  const out = src.split('');
  const blank = (i) => {
    if (out[i] !== '\n') out[i] = ' ';
  };
  let i = 0;
  while (i < src.length) {
    const c = src[i];
    const n = src[i + 1];
    if (c === '/' && n === '/') {
      while (i < src.length && src[i] !== '\n') blank(i++);
      continue;
    }
    if (c === '/' && n === '*') {
      const end = src.indexOf('*/', i + 2);
      const stop = end < 0 ? src.length : end + 2;
      while (i < stop) blank(i++);
      continue;
    }
    if (c === '"' || c === "'") {
      i++;
      while (i < src.length && src[i] !== c && src[i] !== '\n') {
        if (src[i] === '\\') blank(i++);
        if (i < src.length) blank(i++);
      }
      i++;
      continue;
    }
    if (c === '`') {
      i++;
      while (i < src.length && src[i] !== '`') blank(i++);
      i++;
      continue;
    }
    i++;
  }
  return out.join('');
}

/**
 * Go's own rule (testing's isTest): `Test`, `Example` or `Fuzz`, then nothing
 * or a character that is not a lower-case letter. `Testable` is a helper.
 */
export function isTestName(name) {
  for (const prefix of ['Test', 'Example', 'Fuzz']) {
    if (!name.startsWith(prefix)) continue;
    if (name.length === prefix.length) return true;
    const next = name[prefix.length];
    return !(next.toLowerCase() === next && next.toUpperCase() !== next);
  }
  return false;
}

/**
 * The tests, examples and fuzz targets a Go test file declares: top-level
 * functions only (a method `func (s *x) TestY` is not a test), TestMain left
 * out (it is the entry point, and it runs whatever -run says). Source order.
 */
export function goTestNames(src) {
  const masked = maskGo(src);
  const names = [];
  // Go identifiers are Unicode letters, digits and _: a name read short would
  // be a test in no -run group.
  for (const m of masked.matchAll(/^func[ \t]+([\p{L}_][\p{L}\p{Nd}_]*)[ \t]*\(/gmu)) {
    const name = m[1];
    if (name === 'TestMain' || !isTestName(name)) continue;
    if (!names.includes(name)) names.push(name);
  }
  return names;
}

/** The `*_test.go` files directly in `dir` (not its sub-packages), sorted. */
export function testFilesIn(dir) {
  if (!fs.existsSync(dir)) return [];
  return fs
    .readdirSync(dir, { withFileTypes: true })
    .filter((e) => e.isFile() && e.name.endsWith('_test.go'))
    .map((e) => e.name)
    .sort();
}

/** file → its test names, for every test file of the package `pkg` (./internal/x). */
export function packageTests(backendDir, pkg) {
  const dir = path.join(backendDir, pkg);
  const out = new Map();
  for (const f of testFilesIn(dir)) out.set(f, goTestNames(fs.readFileSync(path.join(dir, f), 'utf8')));
  return out;
}

/** The module path go.mod declares (`module …`). */
export function modulePath(backendDir) {
  const m = /^module\s+(\S+)/m.exec(fs.readFileSync(path.join(backendDir, 'go.mod'), 'utf8'));
  if (!m) throw new Error(`${path.join(backendDir, 'go.mod')}: no module line`);
  return m[1];
}

/** An import path `go list` prints → `./internal/x` (the module's root package is `.`). */
export function relPackage(importPath, module) {
  if (importPath === module) return '.';
  if (!importPath.startsWith(`${module}/`)) throw new Error(`${importPath} is not in module ${module}`);
  return `./${importPath.slice(module.length + 1)}`;
}

/**
 * The packages under `backendDir`, as `go list ./...` would name them - an
 * approximation for where there is no Go toolchain (the web unit suite):
 * every directory with a .go file that is not `//go:build ignore`, skipping
 * testdata, vendor, `.x` and `_x` directories and nested modules. The CLI's
 * `check` asks `go list` itself.
 */
export function walkGoPackages(backendDir) {
  const out = [];
  const walk = (dir) => {
    const entries = fs.readdirSync(dir, { withFileTypes: true });
    const goFiles = entries.filter((e) => e.isFile() && e.name.endsWith('.go'));
    const buildable = goFiles.some((e) => !/^\/\/go:build ignore\s*$/m.test(fs.readFileSync(path.join(dir, e.name), 'utf8')));
    if (buildable) {
      const rel = path.relative(backendDir, dir).split(path.sep).join('/');
      out.push(rel ? `./${rel}` : '.');
    }
    for (const e of entries) {
      if (!e.isDirectory()) continue;
      if (e.name === 'testdata' || e.name === 'vendor' || e.name === 'node_modules') continue;
      if (e.name.startsWith('.') || e.name.startsWith('_')) continue;
      const sub = path.join(dir, e.name);
      if (fs.existsSync(path.join(sub, 'go.mod'))) continue;
      walk(sub);
    }
  };
  walk(backendDir);
  return out.sort();
}

// ── the list ────────────────────────────────────────────────────────────────

/** Every unit by name: `{ kind: 'tests', pkg, unit }` or `{ kind: 'packages', unit }`. */
export function unitIndex(cfg) {
  const index = new Map();
  for (const [pkg, units] of Object.entries(cfg.units ?? {})) {
    for (const unit of units ?? []) index.set(unit.name, { kind: 'tests', pkg, unit });
  }
  for (const unit of cfg.packages ?? []) index.set(unit.name, { kind: 'packages', unit });
  return index;
}

/**
 * What is wrong with the list's shape, one sentence each; [] when nothing is.
 * Only the list itself is read here - whether its files and packages exist is
 * planProfile's and unionReport's question.
 */
export function validateConfig(cfg) {
  const errors = [];
  const seen = new Set();
  const named = (where, name) => {
    if (typeof name !== 'string' || !NAME.test(name)) {
      errors.push(`${where}: "${name}" is not a name ([a-z0-9-], starting with a letter or digit)`);
      return;
    }
    if (seen.has(name)) errors.push(`${where}: the name "${name}" is used twice`);
    seen.add(name);
  };
  if (typeof cfg.module !== 'string' || !cfg.module) errors.push('module: the Go module directory (e.g. "backend") is missing');

  const sharded = Object.keys(cfg.units ?? {});
  if (sharded.length === 0) errors.push('units: no sharded package');
  for (const pkg of sharded) {
    if (!PKG_PATH.test(pkg) || pkg.includes('...')) errors.push(`units: "${pkg}" is not a package path like ./internal/x`);
    const units = cfg.units[pkg];
    if (!Array.isArray(units) || units.length === 0) {
      errors.push(`units ${pkg}: no unit`);
      continue;
    }
    const rests = units.filter((u) => u.rest === true);
    if (rests.length !== 1) errors.push(`units ${pkg}: exactly one unit is the rest (it takes the files no unit lists); found ${rests.length}`);
    const fileOwner = new Map();
    for (const u of units) {
      named(`units ${pkg}`, u.name);
      if (u.files !== undefined && !Array.isArray(u.files)) errors.push(`units ${pkg} ${u.name}: files is a list`);
      if (u.rest !== true && (!Array.isArray(u.files) || u.files.length === 0)) {
        errors.push(`units ${pkg} ${u.name}: a unit that is not the rest lists at least one file`);
      }
      for (const f of u.files ?? []) {
        if (typeof f !== 'string' || !f.endsWith('_test.go') || f.includes('/') || f.includes('\\')) {
          errors.push(`units ${pkg} ${u.name}: "${f}" is not a test file name (x_test.go, no directory)`);
          continue;
        }
        if (fileOwner.has(f)) errors.push(`units ${pkg}: ${f} is in ${fileOwner.get(f)} and ${u.name}`);
        else fileOwner.set(f, u.name);
      }
    }
  }

  const pkgUnits = cfg.packages ?? [];
  if (!Array.isArray(pkgUnits) || pkgUnits.length === 0) errors.push('packages: no package unit');
  const pkgRests = (Array.isArray(pkgUnits) ? pkgUnits : []).filter((u) => u.rest === true);
  if (pkgRests.length !== 1) errors.push(`packages: exactly one unit is the rest (every package no unit names); found ${pkgRests.length}`);
  const pkgOwner = new Map();
  for (const u of Array.isArray(pkgUnits) ? pkgUnits : []) {
    named('packages', u.name);
    if (u.rest === true && (u.packages ?? []).length) errors.push(`packages ${u.name}: the rest names no package (it is what is left)`);
    if (u.rest !== true && (!Array.isArray(u.packages) || u.packages.length === 0)) errors.push(`packages ${u.name}: names no package`);
    for (const p of u.packages ?? []) {
      if (typeof p !== 'string' || !(p === '.' || PKG_PATH.test(p)) || p.includes('...')) {
        errors.push(`packages ${u.name}: "${p}" is not a package path like ./internal/x (no ...)`);
        continue;
      }
      if (sharded.includes(p)) errors.push(`packages ${u.name}: ${p} is a sharded package; its units run it`);
      if (pkgOwner.has(p)) errors.push(`packages: ${p} is in ${pkgOwner.get(p)} and ${u.name}`);
      else pkgOwner.set(p, u.name);
    }
  }

  const index = unitIndex(cfg);
  const profiles = Object.entries(cfg.profiles ?? {});
  if (profiles.length === 0) errors.push('profiles: none');
  for (const [profile, shards] of profiles) {
    if (!Array.isArray(shards) || shards.length === 0) {
      errors.push(`profiles ${profile}: no shard`);
      continue;
    }
    const used = new Map();
    const shardNames = new Set();
    for (const s of shards) {
      if (typeof s.name !== 'string' || !NAME.test(s.name)) errors.push(`profiles ${profile}: "${s.name}" is not a shard name ([a-z0-9-])`);
      if (shardNames.has(s.name)) errors.push(`profiles ${profile}: the shard "${s.name}" is listed twice`);
      shardNames.add(s.name);
      if (!Array.isArray(s.units) || s.units.length === 0) {
        errors.push(`profiles ${profile} ${s.name}: runs no unit`);
        continue;
      }
      const kinds = new Set();
      for (const name of s.units) {
        const hit = index.get(name);
        if (!hit) {
          errors.push(`profiles ${profile} ${s.name}: no unit is called "${name}"`);
          continue;
        }
        kinds.add(hit.kind === 'tests' ? `tests ${hit.pkg}` : 'packages');
        if (used.has(name)) errors.push(`profiles ${profile}: the unit ${name} runs in ${used.get(name)} and ${s.name}`);
        else used.set(name, s.name);
      }
      if (kinds.size > 1) {
        errors.push(
          `profiles ${profile} ${s.name}: a shard runs the units of ONE sharded package, or package units - not ${[...kinds].join(' + ')} ` +
            '(a -run regex would apply to every package of the go test call)',
        );
      }
    }
    for (const name of index.keys()) {
      if (!used.has(name)) errors.push(`profiles ${profile}: the unit ${name} runs in no shard`);
    }
  }
  return errors;
}

/** `^(A|B)$` - the exact names; '' for none. */
export function runRegex(names) {
  return names.length ? `^(${names.join('|')})$` : '';
}

/**
 * The shards of `profile`, resolved against the tree under `backendDir`.
 *
 * A test-unit shard: `{ name, units, packages: [pkg], exclude: [], run,
 * tests, files }` - `files` the test files it runs, the rest unit's own plus
 * every file no unit lists. A package shard: `{ name, units, packages,
 * exclude, run: '' }`, where a shard holding the package rest is `./...`
 * minus every sharded package and every package another unit names.
 *
 * `notes.unplaced` (pkg → files no unit lists, running in the rest) and
 * `notes.stale` (pkg → files a unit lists that are not on disk) come back for
 * the caller to report; planProfile throws on neither.
 */
export function planProfile(cfg, profile, { backendDir }) {
  const errors = validateConfig(cfg);
  if (errors.length) throw new Error(`scripts/test-shards.json:\n  ${errors.join('\n  ')}`);
  const shards = cfg.profiles[profile];
  if (!shards) throw new Error(`no profile "${profile}" (known: ${Object.keys(cfg.profiles).join(', ')})`);
  const index = unitIndex(cfg);

  // Per sharded package: its files on disk, and which unit runs each one.
  const unplaced = new Map();
  const stale = new Map();
  const filesOfUnit = new Map();
  const tests = new Map();
  for (const [pkg, units] of Object.entries(cfg.units)) {
    const onDisk = packageTests(backendDir, pkg);
    tests.set(pkg, onDisk);
    const listed = new Set(units.flatMap((u) => u.files ?? []));
    const missing = [...listed].filter((f) => !onDisk.has(f)).sort();
    if (missing.length) stale.set(pkg, missing);
    const loose = [...onDisk.keys()].filter((f) => !listed.has(f)).sort();
    if (loose.length) unplaced.set(pkg, loose);
    for (const u of units) {
      const own = (u.files ?? []).filter((f) => onDisk.has(f));
      filesOfUnit.set(u.name, u.rest === true ? [...own, ...loose] : own);
    }
  }

  const sharded = Object.keys(cfg.units);
  const out = shards.map((s) => {
    const first = index.get(s.units[0]);
    if (first.kind === 'tests') {
      const pkg = first.pkg;
      const files = s.units.flatMap((u) => filesOfUnit.get(u)).sort();
      const onDisk = tests.get(pkg);
      const names = [...new Set(files.flatMap((f) => onDisk.get(f) ?? []))].sort();
      return { name: s.name, units: [...s.units], packages: [pkg], exclude: [], run: runRegex(names), tests: names.length, files };
    }
    const own = s.units.map((u) => index.get(u).unit);
    if (own.some((u) => u.rest === true)) {
      const elsewhere = cfg.packages.filter((u) => !s.units.includes(u.name)).flatMap((u) => u.packages ?? []);
      return { name: s.name, units: [...s.units], packages: ['./...'], exclude: [...new Set([...sharded, ...elsewhere])].sort(), run: '' };
    }
    return { name: s.name, units: [...s.units], packages: own.flatMap((u) => u.packages).sort(), exclude: [], run: '' };
  });
  return { profile, shards: out, notes: { unplaced, stale } };
}

/** A shard's packages as a list: `./...` resolved against `goPackages` (what `go list ./...` printed, as ./paths). */
export function expandPackages(shard, goPackages) {
  if (!shard.packages.includes('./...')) return [...shard.packages];
  const out = new Set(shard.packages.filter((p) => p !== './...'));
  for (const p of goPackages) if (!shard.exclude.includes(p)) out.add(p);
  return [...out].sort();
}

/**
 * Does the profile test exactly the packages `go list ./...` knows?
 *
 *   missing  a package no shard runs
 *   extra    a package a shard names that `go list` does not know (renamed,
 *            deleted, a typo) - a shard asking for it fails, or tests nothing
 *   twice    a package two package shards run, or a sharded package a
 *            package shard runs as well (it would run whole, past its units)
 *
 * The sharded packages count once however many shards cut them: whether
 * their shards together run every test is testsReport's question.
 */
export function unionReport(plan, goPackages) {
  const known = new Set(goPackages);
  const runs = new Map();
  const shardedPkgs = new Set();
  for (const s of plan.shards) {
    if (s.run) {
      for (const p of s.packages) shardedPkgs.add(p);
      continue;
    }
    for (const p of expandPackages(s, goPackages)) runs.set(p, [...(runs.get(p) ?? []), s.name]);
  }
  const twice = [];
  for (const [p, by] of runs) if (by.length > 1 || shardedPkgs.has(p)) twice.push(`${p} (${[...by, ...(shardedPkgs.has(p) ? ['its units'] : [])].join(', ')})`);
  const union = new Set([...runs.keys(), ...shardedPkgs]);
  return {
    missing: goPackages.filter((p) => !union.has(p)).sort(),
    extra: [...union].filter((p) => !known.has(p)).sort(),
    twice: twice.sort(),
  };
}

/**
 * Do the shards of each sharded package run each of its tests exactly once?
 * `parsed`: pkg → (file → names) as packageTests reads them; `authoritative`
 * (optional): pkg → names `go test -list` printed. A name the compiler knows
 * and no shard names is `unrun` - the one failure that would let a test
 * silently stop running.
 */
export function testsReport(plan, parsed, authoritative = new Map()) {
  const out = { unrun: [], twice: [], empty: [], tooLong: [] };
  const byPkg = new Map();
  for (const s of plan.shards) {
    if (!s.run) continue;
    const pkg = s.packages[0];
    if (!byPkg.has(pkg)) byPkg.set(pkg, new Map());
    const names = s.run.slice(2, -2).split('|').filter(Boolean);
    if (names.length === 0) out.empty.push(s.name);
    if (s.run.length > MAX_RUN_CHARS) out.tooLong.push(`${s.name} (${s.run.length} characters)`);
    for (const n of names) {
      const seen = byPkg.get(pkg);
      seen.set(n, [...(seen.get(n) ?? []), s.name]);
    }
  }
  for (const [pkg, seen] of byPkg) {
    for (const [n, by] of seen) if (by.length > 1) out.twice.push(`${pkg} ${n} (${by.join(', ')})`);
    const all = new Set([...(parsed.get(pkg)?.values() ?? [])].flat());
    for (const n of authoritative.get(pkg) ?? []) all.add(n);
    for (const n of [...all].sort()) if (!seen.has(n)) out.unrun.push(`${pkg} ${n}`);
  }
  return out;
}

// ── output ──────────────────────────────────────────────────────────────────

/**
 * The chain's list format (scripts/chain/plan.mjs parseTestList): `name run-regex
 * package...`, `-` for no regex, `!./pkg` to leave a package out of `./...`.
 */
export function chainLines(plan) {
  return plan.shards.map((s) => [s.name, s.run || '-', ...s.packages, ...s.exclude.map((p) => `!${p}`)].join(' '));
}

/** The arguments a shard adds to `go test`: `-run <regex>` (when cut) and its packages. */
export function goTestArgs(shard, goPackages) {
  const pkgs = shard.packages.includes('./...') ? expandPackages(shard, goPackages) : shard.packages;
  return [...(shard.run ? ['-run', shard.run] : []), ...pkgs];
}

/**
 * The shard copy i of a job that a CI runs N times side by side runs:
 * `--node i/N`, 1-based like Playwright's --shard (task #181). CircleCI's
 * `parallelism: N` is `$((CIRCLE_NODE_INDEX + 1))/$CIRCLE_NODE_TOTAL`,
 * GitLab's `parallel: N` is `$CI_NODE_INDEX/$CI_NODE_TOTAL`. The job then
 * names no shard of its own: it holds a number, and the list stays here.
 *
 * ⚠ N must be the profile's number of shards, and anything else is an error
 * that names both. A job run on fewer copies than there are shards leaves the
 * last shards out with every copy green; one run on more has a copy with
 * nothing to run, and a copy that runs nothing reads as a pass.
 */
export function shardAtNode(shards, raw, profile = '') {
  const m = /^(\d+)\/(\d+)$/.exec(String(raw ?? '').trim());
  if (!m) throw new Error(`--node ${raw ?? ''}: expected i/N, for example --node 3/8 (1-based, like --shard)`);
  const i = Number(m[1]);
  const n = Number(m[2]);
  const of = profile ? `profile ${profile}` : 'the profile';
  if (n !== shards.length) {
    throw new Error(`--node ${raw}: ${of} has ${shards.length} shard(s) and this job runs on ${n} - run it on ${shards.length} (CircleCI: parallelism: ${shards.length})`);
  }
  if (i < 1 || i > n) throw new Error(`--node ${raw}: i is 1 to ${n} (1-based)`);
  return shards[i - 1];
}

// ── timings ─────────────────────────────────────────────────────────────────

/**
 * Seconds per top-level test, from `go test -json` output or `-v` output
 * (`--- PASS: TestX (1.23s)` at the start of a line; a subtest's line is
 * indented and is not counted twice). A test seen more than once keeps its
 * longest time. `pkg` (an import path suffix, e.g. internal/api/handlers)
 * limits -json events to that package.
 */
export function parseGoTestTimes(text, pkg = '') {
  const times = new Map();
  const keep = (name, secs) => {
    if (!name || name.includes('/') || !Number.isFinite(secs)) return;
    times.set(name, Math.max(times.get(name) ?? 0, secs));
  };
  for (const line of String(text).split(/\r?\n/)) {
    if (line.startsWith('{')) {
      let ev;
      try {
        ev = JSON.parse(line);
      } catch {
        continue;
      }
      if (!['pass', 'fail', 'skip'].includes(ev.Action) || !ev.Test) continue;
      if (pkg && !(ev.Package === pkg || String(ev.Package ?? '').endsWith(`/${pkg}`))) continue;
      keep(ev.Test, Number(ev.Elapsed));
      continue;
    }
    const m = /^--- (?:PASS|FAIL|SKIP): (\S+) \(([0-9.]+)s\)/.exec(line);
    if (m) keep(m[1], Number(m[2]));
  }
  return times;
}

/**
 * Longest-processing-time-first: each item, heaviest first, to the bin that
 * is lightest so far. `items`: [{ key, weight }]. Returns `k` arrays of keys
 * (ties broken by key, so the same input always gives the same split).
 */
export function binPack(items, k) {
  const bins = Array.from({ length: k }, () => ({ total: 0, keys: [] }));
  const sorted = [...items].sort((a, b) => b.weight - a.weight || (a.key < b.key ? -1 : a.key > b.key ? 1 : 0));
  for (const it of sorted) {
    let best = 0;
    for (let i = 1; i < k; i++) if (bins[i].total < bins[best].total) best = i;
    bins[best].total += it.weight;
    bins[best].keys.push(it.key);
  }
  return bins.map((b) => ({ total: b.total, keys: b.keys.sort() }));
}

/**
 * New file lists for the units of `pkg`: every test file on disk is placed
 * (stale names dropped), the units keep their names and their order, the
 * rest stays the rest. The weights are either `weights`, seconds per test
 * from one log (a test with no weight - it did not run where the timings came
 * from: skipped, another OS - counts as the median of those that have one),
 * or `fileWeight`, seconds per test file (fileWeigher: the measured times
 * of scripts/test-times.json). Returns { units, totals } - `totals` the
 * weight each unit got, in unit order.
 */
export function rebalanceUnits(cfg, pkg, { backendDir, weights, fileWeight }) {
  const units = cfg.units?.[pkg];
  if (!units) throw new Error(`${pkg} is not a sharded package (known: ${Object.keys(cfg.units ?? {}).join(', ')})`);
  const onDisk = packageTests(backendDir, pkg);
  let weigh = fileWeight;
  if (!weigh) {
    const known = [...weights.values()].sort((a, b) => a - b);
    const median = known.length ? known[Math.floor(known.length / 2)] : 1;
    weigh = (file) => onDisk.get(file).reduce((sum, n) => sum + (weights.has(n) ? weights.get(n) : median), 0);
  }
  const items = [...onDisk.keys()].map((file) => ({ key: file, weight: weigh(file) }));
  const bins = binPack(items, units.length);
  // The heaviest bin goes to the first unit, and so on: the order is only a
  // name, but a stable one keeps a diff of the list readable.
  bins.sort((a, b) => b.total - a.total);
  return {
    units: units.map((u, i) => ({ ...u, files: bins[i].keys })),
    totals: bins.map((b) => b.total),
  };
}

// ── measured times: scripts/test-times.json (task #174) ─────────────────────
//
// ⚠ The -race shards are the longest jobs of ci.yml's full run, and that run
// is the release's land → green gate (≤ 50 minutes). 0.53's split was an
// estimate and nobody re-cut it: by 0.55 the rest unit of the handlers had
// taken every new test file (244 → 437 tests) and ran 57 minutes, the run
// 58-75. So the times a real run measured are kept in a file of their own,
// `rebalance` cuts the units from that file, and `estimate` (and
// web/tests/deploy/testShards.test.ts) holds every -race shard to
// RACE_BUDGET_MIN with the tree as it is - a test file added since the
// measurement counts at its package's mean, so the rest unit's growth shows
// up before a release waits on it.

/**
 * Minutes a -race shard may be estimated at on the runner the times were
 * measured on. ci.yml's full run must be green within 50 minutes of the push;
 * a -race job also waits up to ~8 minutes for one of the organisation's 20
 * runners, and a slow runner takes up to 30% longer than the median one
 * (60 cut -race jobs of 0.53-0.55: 0.62-1.29 of their tests' medians, 1.14
 * at the 90th percentile). The estimate is the median runner's.
 */
export const RACE_BUDGET_MIN = 35;

/** The median of a list of numbers; NaN for none. */
export function median(values) {
  const s = [...values].sort((a, b) => a - b);
  if (s.length === 0) return Number.NaN;
  const m = Math.floor(s.length / 2);
  return s.length % 2 ? s[m] : (s[m - 1] + s[m]) / 2;
}

/**
 * Seconds per package, from the package lines of `go test` output
 * (`ok  <import path>  12.3s`, `FAIL <import path> 12.3s`, and `?  <import
 * path>  [no test files]` as 0) or from `go test -json` (a pass or fail event
 * without a Test). Keys are ./paths of `module`; a path outside it is left out.
 *
 * ⚠ The public repository's module path is not this one's (the export renames
 * it), and its CI runs are where the times come from: a path outside `module`
 * that has the module's last element in it (`…/backend/internal/x`) is read
 * as `./internal/x`.
 */
export function parseGoPackageTimes(text, module) {
  const out = new Map();
  const last = module.split('/').pop();
  const rel = (importPath) => {
    if (importPath === module || importPath.startsWith(`${module}/`)) return relPackage(importPath, module);
    if (importPath.endsWith(`/${last}`)) return '.';
    const at = importPath.indexOf(`/${last}/`);
    return at < 0 ? null : `./${importPath.slice(at + last.length + 2)}`;
  };
  const put = (importPath, secs) => {
    const p = rel(importPath);
    if (p && Number.isFinite(secs)) out.set(p, secs);
  };
  for (const line of String(text).split(/\r?\n/)) {
    if (line.startsWith('{')) {
      let ev;
      try {
        ev = JSON.parse(line);
      } catch {
        continue;
      }
      if (['pass', 'fail'].includes(ev.Action) && !ev.Test && ev.Package) put(ev.Package, Number(ev.Elapsed));
      continue;
    }
    const done = /^(?:ok|FAIL)\s+(\S+)\s+([0-9.]+)s(?:\s|$)/.exec(line);
    if (done) {
      put(done[1], Number(done[2]));
      continue;
    }
    const none = /^\?\s+(\S+)\s+\[no test files\]/.exec(line);
    if (none) put(none[1], 0);
  }
  return out;
}

/**
 * What scripts/test-times.json holds, from the logs of one or more runs
 * (`go test -race -v`, one shard a log: GitHub keeps each -race job's as the
 * artifact race-<shard>, the chain as out/race-<shard>/race.out).
 *
 *   files     per cut package, per test file on disk: [seconds, tests] - the
 *             seconds its measured tests took, and how many were measured
 *   packages  every other package a log ran: its seconds
 *
 * `logs`: [{ name, text }]. A log's test lines belong to a cut package only
 * when that package is the one package the log ran (a cut shard's log): a
 * test name is unique within a package, not across them. The chain runs a cut
 * shard's binary directly and prints no package line: such a log counts for
 * `pkg` when one is given, and is reported in `skipped` otherwise. Every time
 * is the median over the logs it appears in, so one slow runner does not move
 * the split.
 */
export function measureTimes(cfg, { backendDir, logs, pkg = '' }) {
  const module = modulePath(backendDir);
  const cut = new Set(Object.keys(cfg.units ?? {}));
  if (pkg && !cut.has(pkg)) throw new Error(`${pkg} is not a cut package (known: ${[...cut].join(', ')})`);
  const testSamples = new Map();
  const pkgSamples = new Map();
  const skipped = [];
  for (const log of logs) {
    const pkgs = parseGoPackageTimes(log.text, module);
    for (const [p, secs] of pkgs) if (!cut.has(p)) pkgSamples.set(p, [...(pkgSamples.get(p) ?? []), secs]);
    const only = pkgs.size === 1 ? [...pkgs.keys()][0] : '';
    const owner = cut.has(only) ? only : pkgs.size === 0 ? pkg : '';
    if (!owner) {
      if (pkgs.size === 0) skipped.push(log.name);
      continue;
    }
    if (!testSamples.has(owner)) testSamples.set(owner, new Map());
    const samples = testSamples.get(owner);
    for (const [name, secs] of parseGoTestTimes(log.text)) samples.set(name, [...(samples.get(name) ?? []), secs]);
  }
  const round1 = (n) => Math.round(n * 10) / 10;
  const files = {};
  const unknownTests = {};
  for (const p of [...cut].sort()) {
    const samples = testSamples.get(p);
    if (!samples) continue;
    const perFile = {};
    const placed = new Set();
    for (const [file, names] of packageTests(backendDir, p)) {
      const measured = names.filter((n) => samples.has(n));
      for (const n of measured) placed.add(n);
      if (measured.length) perFile[file] = [round1(measured.reduce((s, n) => s + median(samples.get(n)), 0)), measured.length];
    }
    files[p] = perFile;
    const gone = [...samples.keys()].filter((n) => !placed.has(n));
    if (gone.length) unknownTests[p] = gone.sort();
  }
  const packages = {};
  for (const p of [...pkgSamples.keys()].sort()) packages[p] = round1(median(pkgSamples.get(p)));
  return { files, packages, logs: logs.length, skipped, unknownTests };
}

/** What measureTimes measured on another machine, in the seconds of the GitHub runner (`times --scale`). */
export function scaleTimes(got, scale) {
  const by = (n) => Math.round(n * scale * 10) / 10;
  const each = (o, f) => Object.fromEntries(Object.entries(o).map(([k, v]) => [k, f(v)]));
  return { ...got, files: each(got.files, (perFile) => each(perFile, ([secs, n]) => [by(secs), n])), packages: each(got.packages, by) };
}

/**
 * Seconds a test file of `pkg` weighs by `times` (scripts/test-times.json),
 * for the files `onDisk` (packageTests) has now: what its measured tests
 * took, plus the package's mean per test for each test it has that the times
 * do not know (a file added since, or a test added to it).
 */
export function fileWeigher(times, pkg, onDisk) {
  const files = times.files?.[pkg] ?? {};
  let secs = 0;
  let count = 0;
  for (const [s, n] of Object.values(files)) {
    secs += s;
    count += n;
  }
  const mean = count ? secs / count : 1;
  return (file) => {
    const names = onDisk.get(file) ?? [];
    const [s, n] = files[file] ?? [0, 0];
    return s + Math.max(0, names.length - n) * mean;
  };
}

/**
 * Seconds a package weighs by `times`: what it took, or, for a package the
 * times do not know, the median of the measured packages that have tests.
 */
export function packageWeigher(times) {
  const known = Object.values(times.packages ?? {}).filter((s) => s > 0);
  const fallback = known.length ? median(known) : 0;
  return (p) => times.packages?.[p] ?? fallback;
}

/**
 * Seconds each package unit weighs by `times`: its packages' sum (the rest
 * unit: every package of `goPackages` no other unit names, sharded ones
 * aside). A package the times do not know weighs the median of the measured
 * packages that have tests.
 */
export function packageUnitSeconds(cfg, times, goPackages) {
  const weigh = packageWeigher(times);
  const named = new Set((cfg.packages ?? []).flatMap((u) => u.packages ?? []));
  const sharded = new Set(Object.keys(cfg.units ?? {}));
  const out = new Map();
  for (const u of cfg.packages ?? []) {
    const pkgs = u.rest === true ? goPackages.filter((p) => !named.has(p) && !sharded.has(p)) : (u.packages ?? []);
    out.set(u.name, pkgs.reduce((s, p) => s + weigh(p), 0));
  }
  return out;
}

/**
 * The model's numbers, checked: `setup_min` (a job's minutes besides its
 * tests), `cut_factor` (what a cut shard's job takes per second its tests
 * report: what runs between two tests is in no test's time; 1 when not given),
 * `package_slots` (go test -p: the runner's CPUs) and
 * `package_build_s` (the seconds a package with tests holds its slot besides
 * them).
 */
export function timesModel(times) {
  const model = times.model ?? {};
  if (!(model.setup_min >= 0) || !(Number.isInteger(model.package_slots) && model.package_slots > 0) || !(model.package_build_s >= 0)) {
    throw new Error('scripts/test-times.json: model.setup_min, model.package_slots and model.package_build_s are missing');
  }
  if (model.cut_factor !== undefined && !(model.cut_factor >= 1)) throw new Error('scripts/test-times.json: model.cut_factor is under 1');
  return { cut_factor: 1, ...model };
}

/**
 * Seconds `go test` takes over the packages `pkgs`, in the order it is given
 * them (task #401). go test runs them `model.package_slots` at a time (-p,
 * the runner's CPUs) and cmd/go starts each package's build and run by its
 * place on the command line, so each package goes to the slot that frees
 * first and the job ends with the slot that drew the last long package: a
 * package shard's minutes are not its sum over a fixed parallelism. A package
 * with tests holds its slot `model.package_build_s` longer (its test binary);
 * one with none (0 seconds) holds none.
 */
export function packageShardSeconds(pkgs, weigh, model) {
  const slots = Array(model.package_slots).fill(0);
  for (const p of pkgs) {
    const secs = weigh(p);
    if (!(secs > 0)) continue;
    let i = 0;
    for (let j = 1; j < slots.length; j++) if (slots[j] < slots[i]) i = j;
    slots[i] += secs + model.package_build_s;
  }
  return Math.max(...slots);
}

/**
 * Minutes each shard of the `race` profile is expected to take on the runner
 * `times` was measured on: `model.setup_min` plus its tests - a cut shard's
 * run one after another (its files' seconds), a package shard's side by side
 * as go test schedules them (packageShardSeconds, in the order the shard
 * passes them). Returns [{ name, minutes, seconds }] in profile order.
 */
export function estimateRace(cfg, times, { backendDir, goPackages, profile = 'race' }) {
  const model = timesModel(times);
  const plan = planProfile(cfg, profile, { backendDir });
  const weigh = packageWeigher(times);
  const weighers = new Map();
  const weigherOf = (pkg) => {
    if (!weighers.has(pkg)) weighers.set(pkg, fileWeigher(times, pkg, packageTests(backendDir, pkg)));
    return weighers.get(pkg);
  };
  return plan.shards.map((s) => {
    const seconds = s.run ? s.files.reduce((n, f) => n + weigherOf(s.packages[0])(f), 0) * model.cut_factor : packageShardSeconds(expandPackages(s, goPackages), weigh, model);
    return { name: s.name, minutes: Math.round((model.setup_min + seconds / 60) * 10) / 10, seconds };
  });
}

/**
 * What each -race job of the measured runs took, beside what it ran, so the
 * model can be held to it (task #401). `logs`: [{ name, text, shard, minutes }]
 * - minutes, the job's own on GitHub (started_at to completed_at); a log with
 * none is left out. Each job is held to its own run: a runner can be 50%
 * slower than the next (#401: race-rest 22.6, 27.9 and 35.9 minutes for the
 * same packages), and what a job runs changes with every rebalance.
 *
 *   a cut shard's job      { runs: [[minutes, its tests' minutes], ...] } -
 *                          the tests of one package, one after another
 *   a package shard's job  { packages: [...], runs: [[minutes, [seconds,
 *                          ...]], ...] } - each package it tested (a time
 *                          above 0, in any run), and per run each one's
 *                          seconds in that log, 0 where that run had none
 *
 * Sorted by shard name, one decimal.
 */
export function measureJobs(cfg, { backendDir, logs }) {
  const module = modulePath(backendDir);
  const cut = new Set(Object.keys(cfg.units ?? {}));
  const round1 = (n) => Math.round(n * 10) / 10;
  const byShard = new Map();
  for (const log of logs) {
    if (!log.shard || !(log.minutes > 0)) continue;
    const pkgs = parseGoPackageTimes(log.text, module);
    if (pkgs.size === 0) continue;
    const only = pkgs.size === 1 ? [...pkgs.keys()][0] : '';
    if (!byShard.has(log.shard)) byShard.set(log.shard, []);
    if (cut.has(only)) {
      const tests = [...parseGoTestTimes(log.text).values()].reduce((a, b) => a + b, 0);
      byShard.get(log.shard).push({ minutes: log.minutes, tests: tests / 60 });
    } else {
      byShard.get(log.shard).push({ minutes: log.minutes, pkgs });
    }
  }
  const jobs = {};
  for (const shard of [...byShard.keys()].sort()) {
    const runs = byShard.get(shard);
    if (runs.every((r) => r.tests !== undefined)) {
      jobs[shard] = { runs: runs.map((r) => [round1(r.minutes), round1(r.tests)]) };
      continue;
    }
    const withPkgs = runs.filter((r) => r.pkgs);
    const packages = [...new Set(withPkgs.flatMap((r) => [...r.pkgs].filter(([, s]) => s > 0).map(([p]) => p)))].sort();
    jobs[shard] = { packages, runs: withPkgs.map((r) => [round1(r.minutes), packages.map((p) => round1(r.pkgs.get(p) ?? 0))]) };
  }
  return jobs;
}

/**
 * Minutes the model gives each run of each measured job (`times.jobs`),
 * from that run's own times, against what the job took (task #401): a cut
 * job, setup_min plus its tests' minutes times cut_factor; a package job, setup_min plus
 * packageShardSeconds over its packages at their seconds in that run, in
 * the order go test was given them. Returns [{ job, measured, estimated }].
 */
export function modelAgainstJobs(times) {
  const model = timesModel(times);
  const round1 = (n) => Math.round(n * 10) / 10;
  const rows = [];
  for (const [shard, job] of Object.entries(times.jobs ?? {})) {
    job.runs.forEach(([minutes, own], i) => {
      const seconds = job.packages ? packageShardSeconds(job.packages, (p) => own[job.packages.indexOf(p)] ?? 0, model) : own * 60 * model.cut_factor;
      rows.push({ job: `${shard} (run ${i + 1})`, measured: minutes, estimated: round1(model.setup_min + seconds / 60) });
    });
  }
  return rows;
}

/**
 * How far the model may be from a measured job, in minutes, either way: the
 * runs of #401 were within 0.7 of it, cut jobs and package jobs alike.
 */
export const MODEL_TOLERANCE_MIN = 1;

/**
 * The measured jobs the model gets wrong: further than MODEL_TOLERANCE_MIN
 * from what the job took, or under `budget` where the job was over it - an
 * estimate that hides a job over the budget is wrong however close it is.
 */
export function modelMisfits(rows, budget) {
  return rows.filter((r) => Math.abs(r.estimated - r.measured) > MODEL_TOLERANCE_MIN || (r.measured > budget && !(r.estimated > budget)));
}

/**
 * scripts/test-times.json as text: the header and model pretty, one line per
 * job, per file and per package, so a re-measure reads as a diff of numbers.
 */
export function formatTimes(times) {
  const q = (v) => JSON.stringify(v);
  const block = (obj, indent) =>
    Object.keys(obj).length === 0
      ? '{}'
      : `{\n${Object.entries(obj)
          .map(([k, v]) => `${indent}  ${q(k)}: ${q(v)}`)
          .join(',\n')}\n${indent}}`;
  const head = Object.entries(times)
    .filter(([k]) => k !== 'jobs' && k !== 'files' && k !== 'packages')
    .map(([k, v]) => `  ${q(k)}: ${JSON.stringify(v, null, 2).split('\n').join('\n  ')}`);
  const jobs = times.jobs === undefined ? [] : [`  "jobs": ${block(times.jobs, '  ')}`];
  const files = `  "files": {\n${Object.entries(times.files ?? {})
    .map(([pkg, f]) => `    ${q(pkg)}: ${block(f, '    ')}`)
    .join(',\n')}\n  }`;
  const packages = `  "packages": ${block(times.packages ?? {}, '  ')}`;
  return `{\n${[...head, ...jobs, files, packages].join(',\n')}\n}\n`;
}
