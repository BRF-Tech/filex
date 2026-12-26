// What the window can show while the server cannot be reached: the folders this
// computer keeps, read from the disk and named as the server names them.
//
// Read only. What a person changes in a file here is an ordinary change in a
// synced folder: the engine sends it when the server is back, by its own rules
// (a delete never beats an edit, a conflict keeps both - docs/SYNC.md).
//
// ⚠ No `electron` import, so node:test can drive it. main.ts has the pairs.

import fs from 'node:fs';
import path from 'node:path';

import { exactLocalPath, reallyInside, serverRelFor } from './local-name.ts';
import { notSynced } from './zipfile.ts';

export interface OfflinePair {
  local: string;
  /** Wire form: `docs://reports`, a whole storage `docs://`. */
  remote: string;
  file?: boolean;
  /** Files On-Demand: a file here can be a name without its content. */
  onDemand?: boolean;
  /** Server path → path here, both relative to the pair (names/<id>.json). */
  names: Readonly<Record<string, string>>;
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
   *  way to one. */
  | { kind: 'here'; items: OfflineItem[]; whole: boolean }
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
  return { kind: 'here', items, whole: true };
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
