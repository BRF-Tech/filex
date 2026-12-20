#!/usr/bin/env node
// The release's keep-e2e gate on Linux, where it runs on this machine
// (scripts/release/plan.mjs, KEEP_E2E; #483, the owner on 2026-12-19: no
// release while the desktop app's tests are red, and nobody has to ask for
// them): a `full` release, or a gate source without ci.yml's keep parts. The
// desktop app, the real Electron driven by Playwright, keeps folders and
// files of the server binary the release built (desktop/scripts/keep-e2e.mjs,
// both answers to the unkeep question). It runs the chain's own job script
// (scripts/chain/job/desktop.sh) in the chain's Playwright image, so what
// the build host's chain proves, what ci.yml's Linux part runs and what holds
// a release here are one script.
//
//   node scripts/release/gates/desktop-keep.mjs <server binary, relative to the checkout>
//
// The checkout is mounted at its own path. On a machine of its own that is
// the directory itself (a bind mount). Inside a container - the release
// workspace, whose Docker is the build host's - the host's Docker cannot see
// this container's paths, so the gate mounts what this container has the
// checkout on (its volume, at the checkout's subpath, or its bind), read with
// `docker inspect`: FILEX_RELEASE_CONTAINER names the container, else the id
// in /proc/self/mountinfo. Everything after the system packages runs as this
// user (DESKTOP_USER), so the checkout is left no file of root's. The
// container gets the release's CPUs (FILEX_RELEASE_CPUS, 4 by default) and
// 6 GiB, and is removed when the gate ends, however it ends.
import { spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { playwrightImageOf } from '../../chain/run.mjs';

const REPO = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..', '..');

/** At most this long, then the container is removed and the gate is red. */
export const LIMIT_MIN = 45;

/**
 * The container id in a /proc/self/mountinfo: Docker bind-mounts the
 * container's own hostname, resolv.conf and hosts files from
 * /var/lib/docker/containers/<id>/. Null when there is none.
 */
export function selfContainerId(mountinfo) {
  const m = /\/containers\/([0-9a-f]{64})\/(?:hostname|hosts|resolv\.conf)\s/.exec(String(mountinfo ?? ''));
  return m ? m[1] : null;
}

/**
 * The `docker run` arguments that mount `repo` at its own path, from the
 * mounts of the container the gate runs in (`docker inspect`'s .Mounts:
 * Type, Name, Source, Destination). The mount whose destination holds the
 * checkout and is the deepest wins. A volume is mounted at the checkout's
 * subpath, a bind at its source; anything else is refused.
 */
export function checkoutMount(repo, mounts) {
  const inside = (dest) => repo === dest || repo.startsWith(dest.endsWith('/') ? dest : `${dest}/`);
  const m = (mounts ?? [])
    .filter((x) => x && typeof x.Destination === 'string' && inside(x.Destination))
    .sort((a, b) => b.Destination.length - a.Destination.length)[0];
  if (!m) throw new Error(`no mount of this container holds ${repo}: the host's Docker cannot see it`);
  const rel = path.posix.relative(m.Destination, repo);
  if (m.Type === 'volume') {
    if (!m.Name) throw new Error(`the volume at ${m.Destination} has no name`);
    return ['--mount', `type=volume,src=${m.Name},dst=${repo}${rel ? `,volume-subpath=${rel}` : ''}`];
  }
  if (m.Type === 'bind') return ['--mount', `type=bind,src=${path.posix.join(m.Source, rel)},dst=${repo}`];
  throw new Error(`${repo} is on a ${m.Type} mount of this container, which another container cannot share`);
}

function docker(args) {
  return spawnSync('docker', args, { encoding: 'utf8', maxBuffer: 16 * 1024 * 1024, windowsHide: true });
}

/** How the checkout is mounted here: this container's mount of it, or the directory. */
function mountHere(repo) {
  if (!fs.existsSync('/.dockerenv')) return ['--mount', `type=bind,src=${repo},dst=${repo}`];
  let id = process.env.FILEX_RELEASE_CONTAINER || '';
  if (!id) {
    try {
      id = selfContainerId(fs.readFileSync('/proc/self/mountinfo', 'utf8')) ?? '';
    } catch {
      id = '';
    }
  }
  if (!id) throw new Error('this is a container, and neither FILEX_RELEASE_CONTAINER nor /proc/self/mountinfo names it');
  const r = docker(['inspect', '--format', '{{json .Mounts}}', id]);
  if (r.status !== 0) throw new Error(`docker inspect ${id}: ${r.stderr.trim()}`);
  return checkoutMount(repo, JSON.parse(r.stdout));
}

async function main() {
  const rel = process.argv[2];
  if (!rel) {
    console.error('usage: desktop-keep.mjs <server binary, relative to the checkout>');
    return 2;
  }
  if (process.platform !== 'linux') {
    console.error('this gate runs on Linux with Docker; Windows runs packaging/windows-lab/keep.ps1');
    return 2;
  }
  const bin = path.resolve(REPO, rel);
  if (!fs.existsSync(bin)) {
    console.error(`no ${bin}: the server binary gate runs first`);
    return 1;
  }
  const image = process.env.FILEX_DESKTOP_E2E_IMAGE || playwrightImageOf(REPO);
  const mount = mountHere(REPO);
  const { uid, gid } = os.userInfo();
  const name = `filex-release-keep-${process.pid}`;
  // The release hands its commands GOMAXPROCS from FILEX_RELEASE_CPUS
  // (scripts/release/cpu-limits.mjs); the settings file itself is not their
  // environment.
  const cpus = process.env.FILEX_RELEASE_CPUS || process.env.GOMAXPROCS || '4';
  if (docker(['image', 'inspect', image]).status !== 0) {
    console.log(`pulling ${image}`);
    const p = docker(['pull', '--quiet', image]);
    if (p.status !== 0) {
      console.error(`docker pull ${image}: ${p.stderr.trim()}`);
      return 1;
    }
  }
  const args = [
    'run', '--rm', '--init', '--name', name, '--memory', '6g', '--cpus', cpus, '--shm-size', '2g',
    '--tmpfs', '/tmp:rw,exec,nosuid,nodev,size=6g,mode=1777', ...mount,
    '-e', 'JOB=desktop', '-e', 'JOB_OUT=/tmp/out', '-e', `DESKTOP_SRC=${REPO}`, '-e', `DESKTOP_BIN=${bin}`,
    '-e', `DESKTOP_USER=${uid}:${gid}`, '-e', 'COREPACK_ENABLE_DOWNLOAD_PROMPT=0',
    '-w', REPO, image, 'bash', path.posix.join(REPO, 'scripts/chain/job/desktop.sh'),
  ];
  console.log(`${image}, the checkout ${mount[1]}, as ${uid}:${gid}`);
  return new Promise((resolve) => {
    const child = spawn('docker', args, { stdio: ['ignore', 'inherit', 'inherit'], windowsHide: true });
    let timedOut = false;
    const timer = setTimeout(() => {
      timedOut = true;
      console.error(`keep-e2e did not end within ${LIMIT_MIN} min: the container is removed`);
      docker(['rm', '-f', name]);
    }, LIMIT_MIN * 60 * 1000);
    const stop = () => docker(['rm', '-f', name]);
    process.once('SIGTERM', stop);
    process.once('SIGINT', stop);
    child.on('exit', (code) => {
      clearTimeout(timer);
      resolve(timedOut ? 1 : (code ?? 1));
    });
    child.on('error', (e) => {
      clearTimeout(timer);
      console.error(`docker: ${e.message}`);
      resolve(1);
    });
  });
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main().then(
    (code) => process.exit(code),
    (e) => {
      console.error(e.message);
      process.exit(2);
    },
  );
}
