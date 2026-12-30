// What the window can show while the server cannot be reached: the folders this
// computer keeps, read from the disk and named as the server names them.
//
// What a person changes in a file here is an ordinary change in a synced
// folder: the engine sends it when the server is back, by its own rules (a
// delete never beats an edit, a conflict keeps both - docs/SYNC.md). New
// folders, renames, moves and deletions go through the engine too
// (`filex sync do`), which alone writes in a pair; offlinePlan says to which.
//
// ⚠ No `electron` import, so node:test can drive it. main.ts has the pairs.

import fs from 'node:fs';
import path from 'node:path';

import { exactLocalPath, reallyInside, serverRelFor } from './local-name.ts';
import { notSynced } from './zipfile.ts';

/** What the server last said the account may do in a pair, by folder ('' is
 *  the pair's own): the engine's access/<id>.json. */
export interface OfflineAccess {
  refused?: boolean;
  read_only?: readonly string[];
  writable?: readonly string[];
}

export interface OfflinePair {
  /** The engine's id of it. */
  id: string;
  local: string;
  /** Wire form: `docs://reports`, a whole storage `docs://`. */
  remote: string;
  file?: boolean;
  /** Files On-Demand: a file here can be a name without its content. */
  onDemand?: boolean;
  /** Server path → path here, both relative to the pair (names/<id>.json). */
  names: Readonly<Record<string, string>>;
  access?: OfflineAccess;
}

export interface OfflineItem {
  path: string;
  basename: string;
  type: 'file' | 'dir';
  size: number;
  /** Unix milliseconds. */
  modified: number;
  /** false: its name is here and its content is not. */
  here: boolean;
  /** An end-to-end encrypted folder. */
  encrypted?: boolean;
}

export type OfflineListing =
  /** `whole`: a kept folder, so what is not in it is not there; else only the
   *  way to one. `can_write`: the server let the account write into it. */
  | { kind: 'here'; items: OfflineItem[]; whole: boolean; can_write?: boolean }
  /** Inside an encrypted folder: the disk has ciphertext, its key does not open here. */
  | { kind: 'encrypted' }
  /** Not kept on this computer. */
  | { kind: 'not_here' };

export type OfflineFile = { kind: 'file'; local: string } | { kind: 'encrypted' } | { kind: 'not_here' };

/** A proxy's word that nobody is behind it. Any other status is the server's. */
export const nobodyBehind = (status: number): boolean => (status >= 502 && status <= 504) || (status >= 520 && status <= 530);

const E2E_KEY_FILE = '.filex-e2e.json';
/** What a file encrypted by filex begins with (core e2ecrypto E2E_MAGIC, e2efile FXE_MAGIC). */
const ENCRYPTED_FILE = ['filexe2e', 'filexfxe'];

/** The part of `remote` below `parent` ('' for itself), or null. */
export function below(remote: string, parent: string): string | null {
  if (remote === parent) return '';
  const start = parent.endsWith('://') ? parent : `${parent}/`;
  return remote.startsWith(start) ? remote.slice(start.length) : null;
}

const joinRemote = (parent: string, rel: string): string => (!rel ? parent : parent.endsWith('://') ? parent + rel : `${parent}/${rel}`);

/** The engine's pairing read forwards: the deepest one that is the path or one
 *  of its folders (serverRelFor reads it backwards). */
function localRelFor(rel: string, names: Readonly<Record<string, string>>): string {
  for (let p = rel; p; p = p.includes('/') ? p.slice(0, p.lastIndexOf('/')) : '') {
    if (Object.hasOwn(names, p)) return names[p]! + rel.slice(p.length);
  }
  return rel;
}

const readdir = (dir: string): string[] | null => {
  try {
    return fs.readdirSync(dir);
  } catch {
    return null;
  }
};

/** The rule of the engine's Access.CanWrite: the deepest word about a folder
 *  or one it is in. */
export function canWriteIn(access: OfflineAccess | undefined, dir: string): boolean {
  if (access?.refused) return false;
  for (let p = dir; ; p = p.includes('/') ? p.slice(0, p.lastIndexOf('/')) : '') {
    if (access?.writable?.includes(p)) return true;
    if (access?.read_only?.includes(p)) return false;
    if (!p) return true;
  }
}

interface Place {
  pair: OfflinePair;
  /** Relative to the pair, as this computer names it. */
  rel: string;
  abs: string;
}

function placeOf(pairs: readonly OfflinePair[], remote: string): Place | null {
  for (const pair of pairs) {
    const at = below(remote, pair.remote);
    if (at === null || (pair.file && at)) continue;
    const rel = localRelFor(at, pair.names);
    const abs = exactLocalPath(pair.local, rel.split('/').filter(Boolean), readdir, path.join);
    return abs && reallyInside(pair.local, abs) ? { pair, rel, abs } : null;
  }
  return null;
}

/** Is `rel` in an encrypted folder of the pair, or one itself? */
function encryptedAt(place: Place, folder: boolean): boolean {
  if (place.pair.file) return false;
  const segs = place.rel.split('/').filter(Boolean);
  if (!folder) segs.pop();
  for (let n = segs.length; n >= 0; n--) {
    if (fs.existsSync(path.join(place.pair.local, ...segs.slice(0, n), E2E_KEY_FILE))) return true;
  }
  return false;
}

/** Is the content on this disk? A Files On-Demand name takes no room on it.
 *  ⚠ Windows says "no room" of a small file as well (it lies in the file
 *  table), so one below a cluster is taken to be here; opening it says no. */
const hasContent = (pair: OfflinePair, st: fs.Stats): boolean => !pair.onDemand || st.size < 4096 || st.blocks > 0;

/**
 * The folder `remote` as this computer has it. Above a kept folder, only the
 * way to it. `pairs`: the ones whose first sync has ended - of another nobody
 * could say what is still missing.
 */
export async function offlineListing(pairs: readonly OfflinePair[], remote: string): Promise<OfflineListing> {
  const place = placeOf(pairs, remote);
  if (!place) return onTheWay(pairs, remote);
  if (place.pair.file) return { kind: 'not_here' };
  if (encryptedAt(place, true)) return { kind: 'encrypted' };
  const entries = await fs.promises.readdir(place.abs, { withFileTypes: true }).catch(() => null);
  if (!entries) return { kind: 'not_here' };
  const items: OfflineItem[] = [];
  for (const e of entries) {
    // Links are not followed, as the engine does not.
    if (notSynced(e.name) || (!e.isFile() && !e.isDirectory())) continue;
    const abs = path.join(place.abs, e.name);
    const st = await fs.promises.stat(abs).catch(() => null);
    if (!st) continue;
    const rel = serverRelFor(place.rel ? `${place.rel}/${e.name}` : e.name, place.pair.names);
    const dir = e.isDirectory();
    items.push({
      path: joinRemote(place.pair.remote, rel),
      basename: rel.slice(rel.lastIndexOf('/') + 1),
      type: dir ? 'dir' : 'file',
      size: dir ? 0 : st.size,
      modified: Math.floor(st.mtimeMs),
      here: dir || hasContent(place.pair, st),
      ...(dir && fs.existsSync(path.join(abs, E2E_KEY_FILE)) ? { encrypted: true } : {}),
    });
  }
  return { kind: 'here', items, whole: true, can_write: canWriteIn(place.pair.access, below(remote, place.pair.remote) ?? '') };
}

async function onTheWay(pairs: readonly OfflinePair[], remote: string): Promise<OfflineListing> {
  const items = new Map<string, OfflineItem>();
  for (const pair of pairs) {
    const rest = below(pair.remote, remote);
    if (!rest) continue;
    const name = rest.split('/')[0]!;
    const own = name === rest;
    const st = own ? await fs.promises.stat(pair.local).catch(() => null) : null;
    const file = own && pair.file === true;
    if (file && !st) continue;
    items.set(name, {
      path: joinRemote(remote, name),
      basename: name,
      type: file ? 'file' : 'dir',
      size: file ? st!.size : 0,
      modified: st ? Math.floor(st.mtimeMs) : 0,
      here: true,
      ...(own && !file && fs.existsSync(path.join(pair.local, E2E_KEY_FILE)) ? { encrypted: true } : {}),
    });
  }
  return items.size ? { kind: 'here', items: [...items.values()], whole: false } : { kind: 'not_here' };
}

/** The file `remote` on this computer, to be opened by a program here. */
export async function offlineFile(pairs: readonly OfflinePair[], remote: string): Promise<OfflineFile> {
  const place = placeOf(pairs, remote);
  const st = place ? await fs.promises.lstat(place.abs).catch(() => null) : null;
  if (!place || !st?.isFile() || !hasContent(place.pair, st)) return { kind: 'not_here' };
  if (encryptedAt(place, false) || (await beginsEncrypted(place.abs))) return { kind: 'encrypted' };
  return { kind: 'file', local: place.abs };
}

async function beginsEncrypted(file: string): Promise<boolean> {
  const fh = await fs.promises.open(file, 'r').catch(() => null);
  if (!fh) return false;
  try {
    const { buffer, bytesRead } = await fh.read(Buffer.alloc(8), 0, 8, 0);
    return ENCRYPTED_FILE.includes(buffer.toString('latin1', 0, bytesRead));
  } finally {
    await fh.close();
  }
}

/**
 * Kinds a double click hands to this computer's program for them.
 *
 * ⚠⚠ A list of what may be opened, never of what may not. In the window a
 * double click shows a file; handed to the system it RUNS a program or a
 * script, and a shared folder holds what other people put there. Anything else
 * is shown in its folder, where the person decides.
 */
const DOCUMENTS = new Set(
  (
    'txt md markdown log csv tsv json xml yaml yml ini conf toml tex srt vtt rtf pdf epub ' +
    'doc docx odt xls xlsx ods ppt pptx odp vsdx ' +
    'jpg jpeg png gif webp bmp tif tiff heic avif psd ai ' +
    'mp3 wav flac ogg opus m4a aac mp4 m4v mov mkv webm avi ogv ' +
    'zip 7z rar tar gz dwg dxf drawio dio stl obj glb gltf'
  ).split(' '),
);

export function opensAsDocument(name: string): boolean {
  const dot = name.lastIndexOf('.');
  return dot > 0 && DOCUMENTS.has(name.slice(dot + 1).toLowerCase());
}

// ── changes made without a server ──

/** What the window asks for, in wire paths. `add`: the file or folder of this
 *  computer comes beside it. */
export type OfflineOp =
  | { op: 'mkdir'; path: string }
  | { op: 'add'; path: string }
  | { op: 'move'; path: string; to: string }
  | { op: 'remove'; path: string }
  | { op: 'dismiss'; pair: string; seq?: number };

/** One change as `filex sync do` takes it, and the pair it is in. */
export type OfflinePlan = { pair: OfflinePair; op: Record<string, unknown> } | { code: string };

const parentOf = (remote: string): string => {
  const root = remote.indexOf('://') + 3;
  const cut = remote.lastIndexOf('/');
  return cut < root ? remote.slice(0, root) : remote.slice(0, cut);
};

/** Which pair a change belongs to. ⚠ The page names paths, never a place on
 *  this disk: what is outside the account's own pairs is refused here, and
 *  the engine checks the rest. */
export function offlinePlan(pairs: readonly OfflinePair[], op: OfflineOp, local?: string): OfflinePlan {
  const refused = (code: string): OfflinePlan => ({ code });
  if (op.op === 'dismiss') {
    const pair = pairs.find((p) => p.id === op.pair);
    return pair ? { pair, op: { op: 'dismiss', seq: Math.trunc(Number(op.seq) || 0) } } : refused('outside_pair');
  }
  /** The pair a folder is kept in, for an item in it. */
  const into = (remote: string): { pair: OfflinePair; rel: string } | null => {
    const pair = placeOf(pairs, parentOf(remote))?.pair;
    const rel = pair && !pair.file ? below(remote, pair.remote) : null;
    return pair && rel ? { pair, rel } : null;
  };
  if (op.op === 'mkdir' || op.op === 'add') {
    const at = into(op.path);
    if (!at) return refused('outside_pair');
    if (op.op === 'mkdir') return { pair: at.pair, op: { op: 'mkdir', path: at.rel } };
    if (!local || !path.isAbsolute(local)) return refused('not_here');
    return { pair: at.pair, op: { op: 'add', path: at.rel, local, free: true } };
  }
  if (op.op !== 'move' && op.op !== 'remove') return refused('failed');
  const from = placeOf(pairs, op.path);
  if (!from) return refused('not_here');
  const rel = below(op.path, from.pair.remote) ?? '';
  if (op.op === 'remove') return rel || from.pair.file ? { pair: from.pair, op: { op: 'remove', path: rel } } : refused('outside_pair');
  const to = into(op.to);
  // Another folder kept here is another place on the server: the move would
  // be a copy and a deletion, and what belongs to the item would stay behind.
  if (!rel || !to || to.pair.id !== from.pair.id) return refused('outside_pair');
  return { pair: from.pair, op: { op: 'move', path: rel, to: to.rel } };
}

/** One line of what waits, in wire paths. */
export interface OfflineWaiting {
  pair: string;
  path: string;
  kind: 'new' | 'changed' | 'move' | 'remove' | '';
  from?: string;
  /** Another name that matters to the problem. */
  name?: string;
  dir: boolean;
  /** Unix milliseconds. */
  since?: number;
  problem?: string;
  seq?: number;
}

export interface OfflinePending {
  items: OfflineWaiting[];
  total: number;
  /** Sync is paused: nothing is sent until it goes on. */
  paused: boolean;
}

/** The answer of `filex sync pending --json` for the window. ⚠ Only of the
 *  pairs it may see: one that was refused is not listed. */
export function pendingFrom(json: string, pairs: readonly OfflinePair[]): Omit<OfflinePending, 'paused'> {
  const raw = JSON.parse(json) as { items?: Array<Record<string, unknown>>; total?: number };
  const items: OfflineWaiting[] = [];
  let hidden = 0;
  for (const it of raw.items ?? []) {
    const pair = pairs.find((p) => p.id === it.pair);
    if (!pair) {
      hidden++;
      continue;
    }
    const since = Date.parse(String(it.since ?? ''));
    items.push({
      pair: pair.id,
      path: joinRemote(pair.remote, String(it.path ?? '')),
      kind: (it.kind as OfflineWaiting['kind']) ?? '',
      ...(it.from ? { from: joinRemote(pair.remote, String(it.from)) } : {}),
      ...(it.name ? { name: String(it.name) } : {}),
      dir: it.dir === true,
      ...(Number.isFinite(since) ? { since } : {}),
      ...(it.problem ? { problem: String(it.problem) } : {}),
      ...(it.seq ? { seq: Number(it.seq) } : {}),
    });
  }
  return { items, total: Math.max(items.length, Number(raw.total ?? 0) - hidden) };
}
