// A folder kept on this computer as one ZIP, and what a ZIP holds.
//
// A folder leaves the window as a ZIP (drag-cache.ts). The server makes it when
// it can be reached; the folder the sync engine keeps here is packed from here,
// so that it goes out without a connection too. Written as a stream, a chunk at
// a time: sizes follow each member (a data descriptor), and ZIP64 is used where
// a size or a count needs it.
//
// ⚠ No `electron` import, so node:test can drive it.

import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { pipeline } from 'node:stream';
import zlib from 'node:zlib';

import { isInternalName } from '../../packages/core/src/lib/internalPaths.ts';
import { CANCELLED } from './download-guard.ts';
import { safeLocalName, uniqueLocalName } from './local-name.ts';

export interface TreeFile {
  /** Where it is on this computer. */
  abs: string;
  /** Its path in the folder, with `/`. */
  rel: string;
  size: number;
  mtimeMs: number;
}

export interface LocalTree {
  files: TreeFile[];
  /** The folders in it that hold nothing ('' for the folder itself). */
  empty: string[];
  bytes: number;
}

/** What the sync engine leaves out of a folder beside filex's own names
 *  (backend internal/filesync skipNames, its half-written downloads): never on
 *  the server, so never in the ZIP. */
const NOT_SYNCED = new Set(['.filex-sync', '.ds_store', 'thumbs.db', 'desktop.ini', '.trash-1000', '$recycle.bin', 'system volume information']);

export function notSynced(name: string): boolean {
  return isInternalName(name) || NOT_SYNCED.has(name.toLowerCase()) || name.startsWith('.filex-part-');
}

/** Everything the sync engine keeps in `root`. Links are not followed, as the
 *  engine does not: one can lead out of the folder. */
export async function localTree(root: string, signal?: AbortSignal): Promise<LocalTree> {
  const tree: LocalTree = { files: [], empty: [], bytes: 0 };
  const queue = [''];
  while (queue.length > 0) {
    if (signal?.aborted) throw new Error(CANCELLED);
    const rel = queue.shift()!;
    const dir = path.join(root, rel);
    const entries = (await fs.promises.readdir(dir, { withFileTypes: true })).filter((e) => !notSynced(e.name));
    if (entries.length === 0) tree.empty.push(rel);
    for (const e of entries) {
      const at = rel ? `${rel}/${e.name}` : e.name;
      if (e.isDirectory()) queue.push(at);
      else if (e.isFile()) {
        const st = await fs.promises.stat(path.join(root, at));
        tree.files.push({ abs: path.join(root, at), rel: at, size: st.size, mtimeMs: st.mtimeMs });
        tree.bytes += st.size;
      }
    }
  }
  return tree;
}

/**
 * What the server calls this content (`signature`, docs/API.md "Downloading a
 * selection"; backend internal/sharezip Signature): one line a member, by its
 * path in the archive, sorted by its bytes.
 */
export function treeSignature(tree: LocalTree, top: string): string {
  const rows = [
    ...tree.files.map((f) => ({ rel: `${top}/${f.rel}`, size: f.size, at: Math.floor(f.mtimeMs / 1000) })),
    ...tree.empty.map((d) => ({ rel: d ? `${top}/${d}/` : `${top}/`, size: 0, at: 0 })),
  ].map((r) => ({ key: Buffer.from(r.rel, 'utf8'), line: `${r.rel}\0${r.size}\0${r.at}\n` }));
  rows.sort((a, b) => Buffer.compare(a.key, b.key));
  const sum = crypto.createHash('md5');
  for (const r of rows) sum.update(r.line, 'utf8');
  return sum.digest('hex').slice(0, 16);
}

const MAX32 = 0xffffffff;
const MAX16 = 0xffff;
/** Sizes follow the data; the name is UTF-8. */
const FLAGS = 0x0808;
/** From here a member's sizes are written in 64 bits: well below 4 GiB, as the
 *  packed size of a file that does not pack is a little over its own. */
const WIDE = 0xf0000000;

interface Entry {
  name: Buffer;
  dir: boolean;
  time: number;
  date: number;
  crc: number;
  packed: number;
  size: number;
  at: number;
}

function dosTime(ms: number): { time: number; date: number } {
  const d = new Date(ms);
  const year = Math.min(127, Math.max(0, d.getFullYear() - 1980));
  return {
    time: (d.getHours() << 11) | (d.getMinutes() << 5) | (d.getSeconds() >> 1),
    date: (year << 9) | ((d.getMonth() + 1) << 5) | d.getDate(),
  };
}

function localHeader(e: Entry, wide: boolean): Buffer {
  const b = Buffer.alloc(30 + e.name.length + (wide ? 20 : 0));
  b.writeUInt32LE(0x04034b50, 0);
  b.writeUInt16LE(wide ? 45 : 20, 4);
  b.writeUInt16LE(e.dir ? 0x0800 : FLAGS, 6);
  b.writeUInt16LE(e.dir ? 0 : 8, 8);
  b.writeUInt16LE(e.time, 10);
  b.writeUInt16LE(e.date, 12);
  if (wide) {
    b.writeUInt32LE(MAX32, 18);
    b.writeUInt32LE(MAX32, 22);
  }
  b.writeUInt16LE(e.name.length, 26);
  b.writeUInt16LE(wide ? 20 : 0, 28);
  e.name.copy(b, 30);
  if (wide) {
    b.writeUInt16LE(1, 30 + e.name.length);
    b.writeUInt16LE(16, 32 + e.name.length);
  }
  return b;
}

function descriptor(e: Entry, wide: boolean): Buffer {
  const b = Buffer.alloc(wide ? 24 : 16);
  b.writeUInt32LE(0x08074b50, 0);
  b.writeUInt32LE(e.crc, 4);
  if (wide) {
    b.writeBigUInt64LE(BigInt(e.packed), 8);
    b.writeBigUInt64LE(BigInt(e.size), 16);
  } else {
    b.writeUInt32LE(e.packed, 8);
    b.writeUInt32LE(e.size, 12);
  }
  return b;
}

function centralHeader(e: Entry): Buffer {
  const wide = e.size >= MAX32 || e.packed >= MAX32 || e.at >= MAX32;
  const b = Buffer.alloc(46 + e.name.length + (wide ? 28 : 0));
  b.writeUInt32LE(0x02014b50, 0);
  b.writeUInt16LE((3 << 8) | 45, 4);
  b.writeUInt16LE(wide ? 45 : 20, 6);
  b.writeUInt16LE(e.dir ? 0x0800 : FLAGS, 8);
  b.writeUInt16LE(e.dir ? 0 : 8, 10);
  b.writeUInt16LE(e.time, 12);
  b.writeUInt16LE(e.date, 14);
  b.writeUInt32LE(e.crc, 16);
  b.writeUInt32LE(wide ? MAX32 : e.packed, 20);
  b.writeUInt32LE(wide ? MAX32 : e.size, 24);
  b.writeUInt16LE(e.name.length, 28);
  b.writeUInt16LE(wide ? 28 : 0, 30);
  b.writeUInt32LE((((e.dir ? 0o40755 : 0o100644) << 16) | (e.dir ? 0x10 : 0)) >>> 0, 38);
  b.writeUInt32LE(wide ? MAX32 : e.at, 42);
  e.name.copy(b, 46);
  if (wide) {
    const x = 46 + e.name.length;
    b.writeUInt16LE(1, x);
    b.writeUInt16LE(24, x + 2);
    b.writeBigUInt64LE(BigInt(e.size), x + 4);
    b.writeBigUInt64LE(BigInt(e.packed), x + 12);
    b.writeBigUInt64LE(BigInt(e.at), x + 20);
  }
  return b;
}

function ending(count: number, size: number, at: number): Buffer {
  const wide = count >= MAX16 || size >= MAX32 || at >= MAX32;
  const b = Buffer.alloc((wide ? 76 : 0) + 22);
  let o = 0;
  if (wide) {
    b.writeUInt32LE(0x06064b50, 0);
    b.writeBigUInt64LE(44n, 4);
    b.writeUInt16LE((3 << 8) | 45, 12);
    b.writeUInt16LE(45, 14);
    b.writeBigUInt64LE(BigInt(count), 24);
    b.writeBigUInt64LE(BigInt(count), 32);
    b.writeBigUInt64LE(BigInt(size), 40);
    b.writeBigUInt64LE(BigInt(at), 48);
    b.writeUInt32LE(0x07064b50, 56);
    b.writeBigUInt64LE(BigInt(at + size), 64);
    b.writeUInt32LE(1, 72);
    o = 76;
  }
  b.writeUInt32LE(0x06054b50, o);
  b.writeUInt16LE(Math.min(count, MAX16), o + 8);
  b.writeUInt16LE(Math.min(count, MAX16), o + 10);
  b.writeUInt32LE(Math.min(size, MAX32), o + 12);
  b.writeUInt32LE(Math.min(at, MAX32), o + 16);
  return b;
}

/** `tree` as a ZIP that unpacks into one folder, `top`. A file that cannot be
 *  read ends it: half a folder is not handed out as one. */
export async function* zipOf(tree: LocalTree, top: string): AsyncGenerator<Buffer> {
  const taken = new Set<string>();
  const nameOf = (rel: string) =>
    uniqueLocalName([top, ...rel.split('/')].filter(Boolean).map((s) => safeLocalName(s)).join('/'), taken);
  const entries: Entry[] = [];
  let at = 0;
  for (const rel of tree.empty) {
    const e: Entry = { name: Buffer.from(`${nameOf(rel)}/`, 'utf8'), dir: true, ...dosTime(Date.now()), crc: 0, packed: 0, size: 0, at };
    entries.push(e);
    const head = localHeader(e, false);
    at += head.length;
    yield head;
  }
  for (const f of tree.files) {
    const e: Entry = { name: Buffer.from(nameOf(f.rel), 'utf8'), dir: false, ...dosTime(f.mtimeMs), crc: 0, packed: 0, size: 0, at };
    entries.push(e);
    const wide = f.size >= WIDE;
    const head = localHeader(e, wide);
    at += head.length;
    yield head;
    const packer = zlib.createDeflateRaw();
    pipeline(
      fs.createReadStream(f.abs),
      async function* (source: AsyncIterable<Buffer>) {
        for await (const chunk of source) {
          e.crc = zlib.crc32(chunk, e.crc);
          e.size += chunk.length;
          yield chunk;
        }
      },
      packer,
      // The error reaches the reader below through `packer`.
      () => undefined,
    );
    for await (const chunk of packer as AsyncIterable<Buffer>) {
      e.packed += chunk.length;
      at += chunk.length;
      yield chunk;
    }
    if (!wide && (e.size >= MAX32 || e.packed >= MAX32)) throw new Error(`${f.rel} grew while it was packed`);
    const tail = descriptor(e, wide);
    at += tail.length;
    yield tail;
  }
  const start = at;
  for (const e of entries) {
    const row = centralHeader(e);
    at += row.length;
    yield row;
  }
  yield ending(entries.length, at - start, start);
}

/** The names in the ZIP at `file`, read from its directory at the end. */
export async function zipNames(file: string): Promise<string[]> {
  const fh = await fs.promises.open(file, 'r');
  try {
    const read = async (from: number, length: number): Promise<Buffer> => {
      const b = Buffer.alloc(length);
      const { bytesRead } = await fh.read(b, 0, length, from);
      if (bytesRead !== length) throw new Error('not a whole ZIP');
      return b;
    };
    const { size } = await fh.stat();
    const tailAt = Math.max(0, size - (MAX16 + 22));
    const tail = await read(tailAt, size - tailAt);
    let end = tail.length - 22;
    while (end >= 0 && tail.readUInt32LE(end) !== 0x06054b50) end--;
    if (end < 0) throw new Error('not a whole ZIP');
    let length = tail.readUInt32LE(end + 12);
    let from = tail.readUInt32LE(end + 16);
    if (end >= 20 && tail.readUInt32LE(end - 20) === 0x07064b50) {
      const wide = await read(Number(tail.readBigUInt64LE(end - 12)), 56);
      length = Number(wide.readBigUInt64LE(40));
      from = Number(wide.readBigUInt64LE(48));
    }
    const rows = await read(from, length);
    const names: string[] = [];
    for (let p = 0; p + 46 <= rows.length && rows.readUInt32LE(p) === 0x02014b50; ) {
      const n = rows.readUInt16LE(p + 28);
      names.push(rows.toString('utf8', p + 46, p + 46 + n));
      p += 46 + n + rows.readUInt16LE(p + 30) + rows.readUInt16LE(p + 32);
    }
    return names;
  } finally {
    await fh.close();
  }
}
