// Where did the user drop it?
//
// The OS copies a dragged file at the moment of the drop, from a real path.
// That is why a big file used to have to be downloaded BEFORE the drag could
// start. The way round it is the one every "drag out of an archive" program
// ends up at: hand the shell a **placeholder** — an empty file with the right
// name, which copies in microseconds — then find out where that copy landed and
// put the real bytes there instead.
//
// Finding it is this module's whole job, and the hard part is not the watching.
// It is WHERE the watching runs:
//
// ⚠⚠ `webContents.startDrag()` hands control to the operating system's own drag
// loop, and on Windows that loop is modal — it does not return until the user
// lets go. The main process's JavaScript is therefore NOT RUNNING for the whole
// gesture, including the moment of the drop. And a recursive `fs.watch` whose
// loop is blocked does not merely deliver late: it MISSES the change outright.
// Measured 2026-08-29 — a file created during a 4-second block was never
// reported, before or after:
//
//	block ended (4065 ms), seen up to that point: null
//	seen after the block: NOTHING
//
// So the watchers live in a WORKER THREAD, whose event loop keeps running while
// the main thread is inside the drag loop. The same measurement with a worker
// reported the file the moment the main thread was free again. This is the
// difference between "the folder fills in" and the maintainer's "I drag a folder onto the
// desktop and its insides still come over empty" (translated from Turkish).
//
// ⚠ What this still cannot do: if the drop target is an APPLICATION rather than
// a folder, nothing is written to disk, so there is nothing to find. The caller
// keeps the prepared-copy path for small selections for exactly that reason.
//
// ⚠ On Linux nothing is watched. The kernel has no recursive watch, so Node
// makes one by walking the tree and watching every directory AND file in it:
// asked for `/`, as this module did, it throws at the first place it may not
// watch (measured on Node 22: EACCES in /dev for a user, EPERM in /proc for root), so
// no dropped stand-in was ever found on Linux; and a home folder of 3,000
// folders costs 3,000 watches. There the worker looks instead: it goes through the folders a person
// drops into (their home, the drives they mounted) and asks each one whether
// the stand-in is in it, resting longer than it works, until it is found.

import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { Worker } from 'node:worker_threads';

export interface DropLocation {
  /** The folder the placeholder landed in. */
  dir: string;
  /** The placeholder file the shell created there (already the real name). */
  droppedPath: string;
  /** Which of the watched names it was. */
  name: string;
  /** How long the drop took to appear, for the log. */
  ms: number;
}

/**
 * Where a drop is looked for: every local drive on Windows; elsewhere the
 * person's home and the drives they mounted, never the root of the disk.
 */
export function dropRoots(platform: NodeJS.Platform = process.platform, home = os.homedir()): string[] {
  if (platform === 'win32') {
    const out: string[] = [];
    for (let c = 'A'.charCodeAt(0); c <= 'Z'.charCodeAt(0); c++) {
      const root = `${String.fromCharCode(c)}:\\`;
      try {
        if (fs.existsSync(root)) out.push(root);
      } catch {
        /* an unreadable drive letter is not a drop target */
      }
    }
    return out;
  }
  const user = path.posix.basename(home);
  const mounts = platform === 'darwin' ? ['/Volumes'] : [`/media/${user}`, `/run/media/${user}`, '/mnt'];
  return [home, ...mounts.flatMap(foldersIn)];
}

/** The folders in `dir`, links left out (`/Volumes/Macintosh HD` is one, to `/`). */
function foldersIn(dir: string): string[] {
  try {
    return fs
      .readdirSync(dir, { withFileTypes: true })
      .filter((e) => e.isDirectory())
      .map((e) => path.join(dir, e.name));
  } catch {
    return [];
  }
}

export interface WatchOptions {
  /** Basenames to look for — the placeholders handed to the OS drag. */
  names: string[];
  /** Our own cache: a hit inside it is the placeholder itself, not a drop. */
  ignoreDirs: string[];
  /** Give up after this long. */
  timeoutMs?: number;
  /** Where to look; defaults to dropRoots(). */
  roots?: string[];
  /** Go through the folders instead of watching them; defaults to true where
   *  the system has no recursive watch (Linux). */
  walk?: boolean;
}

/**
 * When a file came into being, as well as the disk can tell. A file system
 * with no birth time (NFS, some FUSE and FAT drives) says 0, and a file of any
 * age then passed for the stand-in just dropped. Its last change of any kind
 * is no earlier than its making.
 */
export function bornMs(st: { birthtimeMs: number; ctimeMs: number }): number {
  return st.birthtimeMs || st.ctimeMs;
}

/** A home with more folders than this is looked through no further. */
const WALK_MAX_DIRS = 40_000;

/**
 * The worker's whole program, as source.
 *
 * Inlined and run with `eval: true` rather than shipped as a second file: the
 * main process is bundled to one `dist/main.js`, and a worker kept in its own
 * file would have to be built, copied into the package and found again at
 * runtime — three more things to get wrong at packaging time for twenty lines
 * of code.
 *
 * The guard lives here, with the watching: what we handed the shell is known
 * exactly — an EMPTY file, created inside this drag's
 * window — so anything with content of its own belongs to somebody else and is
 * ignored. Without that, a file that merely shares the name (a backup job,
 * another download) would be treated as the drop and the user's file written
 * into that folder.
 */
const WORKER_SOURCE = `
const bornMs = ${bornMs.toString()};
const fs = require('node:fs');
const path = require('node:path');
const { parentPort, workerData } = require('node:worker_threads');

const started = workerData.started;
const names = new Set(workerData.names.map((n) => n.toLowerCase()));
const ignore = workerData.ignoreDirs.map((d) => path.resolve(d).toLowerCase());
const watchers = [];
let done = false;

function finish(loc) {
  if (done) return;
  done = true;
  for (const w of watchers) { try { w.close(); } catch (e) {} }
  parentPort.postMessage(loc);
}

function look(full) {
  const lower = path.resolve(full).toLowerCase();
  if (ignore.some((d) => lower.startsWith(d))) return;
  let st;
  try { st = fs.lstatSync(full); } catch (e) { return; }
  if (!st.isFile() || st.size !== 0) return;
  if (bornMs(st) + 1000 < started) return;
  finish({ dir: path.dirname(full), droppedPath: full, name: path.basename(full), ms: Date.now() - started });
}

// ⚠ Readiness is ANNOUNCED, not assumed. Spawning a worker and arming five
// recursive volume watchers takes a moment; a drag that starts before that is
// a drag whose drop nobody is listening for. The main thread waits for this
// line before it hands control to the OS.
if (workerData.walk) {
  parentPort.postMessage({ ready: true, watching: 0 });
  // Shallow folders first: a drop is on the desktop far more often than ten
  // levels down. Hidden folders and package trees are not drop targets.
  const rest = new Int32Array(new SharedArrayBuffer(4));
  while (!done) {
    const t = Date.now();
    const queue = workerData.roots.slice();
    for (let at = 0; at < queue.length && at < ${WALK_MAX_DIRS} && !done; at++) {
      const dir = queue[at];
      for (const n of workerData.names) look(path.join(dir, n));
      if (done) break;
      let entries;
      try { entries = fs.readdirSync(dir, { withFileTypes: true }); } catch (e) { continue; }
      for (const e of entries) {
        if (e.isDirectory() && e.name[0] !== '.' && e.name !== 'node_modules') queue.push(path.join(dir, e.name));
      }
    }
    if (!done) Atomics.wait(rest, 0, 0, Math.max(250, 2 * (Date.now() - t)));
  }
} else {
  for (const root of workerData.roots) {
    try {
      const w = fs.watch(root, { recursive: true }, (_event, file) => {
        if (!file || done) return;
        const rel = String(file);
        if (names.has(path.basename(rel).toLowerCase())) look(path.join(root, rel));
      });
      w.on('error', () => { try { w.close(); } catch (e) {} });
      watchers.push(w);
    } catch (e) { /* a drive that refuses a recursive watch is skipped */ }
  }
  parentPort.postMessage({ ready: true, watching: watchers.length });
  if (watchers.length === 0) finish(null);
}
parentPort.on('message', (m) => { if (m === 'cancel') finish(null); });
`;

/**
 * Waits for one of `names` to appear in one of the roots.
 *
 * Resolves with the location, or `null` on timeout/cancel. The worker is always
 * terminated — a recursive volume watcher left running is a stream of every
 * file event on the machine.
 */
export function watchForDrop(opts: WatchOptions): {
  promise: Promise<DropLocation | null>;
  /** Resolves once the worker's watchers are actually up. Await it before
   *  starting the OS drag: a drop that happens first is a drop nobody sees. */
  ready: Promise<void>;
  cancel: () => void;
} {
  const started = Date.now();
  const roots = opts.roots ?? dropRoots();
  let settled = false;
  let worker: Worker | null = null;
  let timer: NodeJS.Timeout | undefined;
  let finish: (v: DropLocation | null) => void = () => {};

  let markReady: () => void = () => {};
  const ready = new Promise<void>((resolve) => {
    markReady = resolve;
  });

  const promise = new Promise<DropLocation | null>((resolve) => {
    finish = (v) => {
      if (settled) return;
      settled = true;
      markReady(); // nobody may be left waiting on a watch that is over
      if (timer) clearTimeout(timer);
      void worker?.terminate().catch(() => undefined);
      worker = null;
      resolve(v);
    };

    try {
      worker = new Worker(WORKER_SOURCE, {
        eval: true,
        workerData: {
          names: opts.names,
          ignoreDirs: opts.ignoreDirs,
          roots,
          started,
          walk: opts.walk ?? (process.platform !== 'win32' && process.platform !== 'darwin'),
        },
      });
    } catch {
      markReady();
      finish(null);
      return;
    }
    worker.on('message', (msg: DropLocation | { ready: true } | null) => {
      if (msg && typeof msg === 'object' && 'ready' in msg) {
        markReady();
        return;
      }
      finish(msg as DropLocation | null);
    });
    worker.on('error', () => {
      markReady();
      finish(null);
    });
    // ⚠ `unref` so a watch still running cannot hold the app open at quit; the
    // drag is over long before anybody closes the window.
    worker.unref();
    timer = setTimeout(() => finish(null), opts.timeoutMs ?? 30_000);
  });

  return {
    promise,
    ready,
    cancel: () => {
      try {
        worker?.postMessage('cancel');
      } catch {
        /* already gone */
      }
      finish(null);
    },
  };
}
