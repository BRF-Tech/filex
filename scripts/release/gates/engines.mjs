#!/usr/bin/env node
// The three-engine migration gate of `pnpm release`: the db suite on sqlite,
// on a FRESH PostgreSQL and on a FRESH MySQL, and proof that the last two
// really ran.
//
// ⚠⚠ TestSchemaParityAcrossEngines and TestMigrationsApplyOnEveryEngine SKIP
// postgres and mysql when their DSN is unset — they then compare sqlite with
// sqlite and PASS. Before 2026-09-20 every "schema parity green" meant only
// "sqlite green": migrations 00042-00051 had never been executed on postgres
// or mysql by anything, and filex ships on all three. A migration that only
// works on sqlite bricks the first boot after an upgrade for everybody else.
// So exit 0 is not enough here: the run must NAME both engines.
//
// ⚠ The ports are deliberately not 5432/3306: a local PostgreSQL or MySQL
// would be tested instead of a fresh one, and a fresh one is the point.
// ⚠ Under WSL the DSNs are written INTO the command WSL runs: an environment
// variable that failed to cross the Windows → WSL boundary would skip the
// engine, and a skipped engine is a pass.

import { spawnSync } from 'node:child_process';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { nativeGo, wslGo, wslMirrorCd } from '../../lib/go-build.mjs';
import { docker as dockerRun } from '../engine.mjs';

const REPO = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..', '..');
const PG = { name: 'filex-release-gate-pg', port: 5444 };
const MY = { name: 'filex-release-gate-mysql', port: 3317 };
const PG_DSN = `postgres://filex:filex@127.0.0.1:${PG.port}/postgres?sslmode=disable`;
const MY_DSN = `root:filex@tcp(127.0.0.1:${MY.port})/mysql?parseTime=true&loc=UTC&charset=utf8mb4`;

const sh = (bin, args, opts = {}) => spawnSync(bin, args, { encoding: 'utf8', windowsHide: true, maxBuffer: 256 * 1024 * 1024, ...opts });
const docker = (...args) => dockerRun(args);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function down() {
  docker('rm', '-f', PG.name, MY.name);
}

async function up() {
  down();
  const a = docker('run', '-d', '--name', PG.name, '-e', 'POSTGRES_PASSWORD=filex', '-e', 'POSTGRES_USER=filex', '-p', `${PG.port}:5432`, 'postgres:16-alpine');
  if (a.status !== 0) throw new Error(`postgres did not start: ${a.stderr}`);
  const b = docker('run', '-d', '--name', MY.name, '-e', 'MYSQL_ROOT_PASSWORD=filex', '-p', `${MY.port}:3306`, 'mysql:8.4');
  if (b.status !== 0) throw new Error(`mysql did not start: ${b.stderr}`);
  let pg = false;
  let my = false;
  for (let i = 0; i < 90 && !(pg && my); i++) {
    // ⚠ Over TCP: while the image runs initdb its temporary server listens on
    // the Unix socket alone, and a socket probe says ready before the port
    // the tests use opens (task #425). MySQL's the same: its image
    // initializes with a temporary server started with --skip-networking
    // (task #429).
    pg ||= docker('exec', PG.name, 'pg_isready', '-h', '127.0.0.1', '-U', 'filex').status === 0;
    my ||= docker('exec', MY.name, 'mysqladmin', 'ping', '-h', '127.0.0.1', '--protocol=tcp', '-uroot', '-pfilex').status === 0;
    if (!(pg && my)) await sleep(2000);
  }
  if (!pg) throw new Error('postgres never came up');
  if (!my) throw new Error('mysql never came up');
  console.log('both engines ready');
}

function goTest() {
  const backend = path.join(REPO, 'backend');
  // -timeout 60m: on a slow disk MySQL's DDL alone took internal/db past go
  // test's default 10 minutes (the 0.50 integration run, a loaded test machine),
  // and the package outgrew 30 minutes too: v0.57.2's pretag on the build host
  // timed out at 30m0s twice (once loaded, once quiet), every engine test
  // passing, in TestSubtreeQuestionsHoldAtTheEdgeOfTheIndexKeyOnEveryEngine/mysql.
  const test = 'go test -count=1 -timeout 60m -v ./internal/db/...';
  if (nativeGo()) {
    return sh('go', ['test', '-count=1', '-timeout', '60m', '-v', './internal/db/...'], {
      cwd: backend,
      env: { ...process.env, FILEX_TEST_PG_DSN: PG_DSN, FILEX_TEST_MYSQL_DSN: MY_DSN },
    });
  }
  if (wslGo()) {
    const q = (s) => `'${s.split("'").join(`'"'"'`)}'`;
    return sh('wsl', ['-e', 'bash', '-lc',
      `${wslMirrorCd(backend)} && export PATH=/usr/local/go/bin:$PATH GOFLAGS=-buildvcs=false && FILEX_TEST_PG_DSN=${q(PG_DSN)} FILEX_TEST_MYSQL_DSN=${q(MY_DSN)} ${test}`]);
  }
  return { status: 1, stdout: '', stderr: 'no Go toolchain: go is not on PATH, and WSL has none either' };
}

let code = 1;
try {
  await up();
  const r = goTest();
  process.stdout.write(r.stdout ?? '');
  process.stderr.write(r.stderr ?? '');
  const out = `${r.stdout}\n${r.stderr}`;
  const missing = ['parity/postgres', 'parity/mysql'].filter((m) => !out.includes(m));
  const skipped = (out.match(/^\s*--- SKIP/gm) ?? []).length;
  console.log(`\nskipped subtests: ${skipped}`);
  if (r.status !== 0) console.log(`go test exited ${r.status}`);
  else if (missing.length) console.log(`these engines never ran: ${missing.join(', ')} — the DSN did not reach the test`);
  else {
    console.log('postgres and mysql both ran for real');
    code = 0;
  }
} catch (e) {
  console.error(e.message);
} finally {
  down();
}
process.exit(code);
