// The copies a drag out of the window hands to the operating system.
//
// A native drag needs real paths: the shell copies the bytes at DROP time,
// reading them off the disk. There is no lazy or virtual-file API to borrow
// (Win32's `IDataObject`, which lets WinRAR extract on drop, is not reachable
// from Chromium), so before the gesture starts something has to BE here. There
// are two ways out, and this module implements both:
//
//   • **Prepared copies** - the bytes are put into a cache first and the OS is
//     handed real, complete files. Correct for every drop target, including
//     programs that read the file the instant they receive it.
//   • **Stand-ins** - an empty file with the right name is handed to the drag,
//     and it copies in microseconds. We then find out WHERE it landed (see
//     dropwatch.ts) and put the real bytes into that folder: no waiting and no
//     size ceiling.
//
// ⚠ A stand-in trades one thing away: a drop onto a PROGRAM writes nothing to
// disk, so there is no landing place to find and the program keeps the empty
// file. So the files are prepared in the background as well, on screen, and the
// window says when they can be dragged again.
//
// A folder leaves as ONE ZIP whichever way it goes: a program takes a file and
// not a folder, and the person cannot know before letting go which way it was.
//
// ⚠⚠ It always drags a COPY, never the file inside a synced folder, even when
// that mirror is right there and identical. A native drag can be completed by
// the target as a MOVE, and moving the mirror out of a synced folder deletes it
// — locally and then, on the next sync run, on the server. A temp copy makes
// the worst case a wasted temp file.
//
// ⚠ No `electron` import, so node:test can drive it: the server is `DragRemote`
// (dragout.ts), when a drag waits and what it may hand out is drag-policy.ts.

import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { Readable } from 'node:stream';

import { CANCELLED, landViaPart } from './download-guard.ts';
import { DragError, dragErrorCode, pickSource, type DragErrorCode, type ServerSays, type Version } from './drag-policy.ts';
import { safeLocalName, uniqueLocalName } from './local-name.ts';
import { localTree, treeSignature, zipNames, zipOf, type LocalTree } from './zipfile.ts';

export interface DragItem {
  path: string; // wire path: `<depo>://rel`
  basename: string;
  type: 'file' | 'dir';
  /** Bytes, when the listing knows them (a folder's is the sum it was told). */
  size?: number;
  /** The listing's last-modified time. */
  modified?: number;
}

/** What a person has to be told of files that did go out. */
export interface Remarks {
  /** Something of a folder is not in its ZIP. */
  incomplete?: boolean;
  /** A folder in it is encrypted, and still is. */
  locked?: boolean;
  /** The server gave no answer: this is the copy kept here, as last synced. */
  offline?: boolean;
}

export interface DragProgress extends Remarks {
  done: number;
  total: number;
  name?: string;
  finished?: boolean;
  error?: string;
  /** Files written so far. */
  files?: number;
  /** Bytes that have arrived, and how many there will be when that is known. */
  bytes?: number;
  size?: number;
  /** Everything is on this computer: the next drag hands over whole files. */
  ready?: boolean;
}

/** The server, as a drag needs it (dragout.ts). */
export interface DragRemote {
  /** May the person still have this, and which version is it? */
  ask(item: DragItem, signal?: AbortSignal): Promise<ServerSays>;
  /** Its bytes: the file, or the ZIP `says` named. */
  open(item: DragItem, says: ServerSays, signal?: AbortSignal): Promise<NodeJS.ReadableStream>;
}

export interface PrepareContext {
  accountId: string;
  remote: DragRemote;
  /** The sync engine's local mirror for a wire path, if it keeps one. */
  mirrorFor?: (remote: string) => string | null;
  onProgress?: (p: DragProgress) => void;
  /** The server has answered for every item; `here`: none of it is fetched. */
  onAsked?: (here: boolean) => void;
  log?: (step: string, detail?: unknown) => void;
}

export interface Prepared extends Remarks {
  ready: boolean;
  paths: string[];
  error?: string;
}

/** Ceilings, so a mis-click on a huge folder cannot quietly fill the disk. */
const MAX_BYTES = 4 * 1024 * 1024 * 1024; // 4 GiB per drag
/** A copy nobody has dragged for this long is swept at boot. */
const CACHE_TTL_MS = 7 * 24 * 60 * 60 * 1000;
/** Questions to the server at the same time. */
const ASK_AT_ONCE = 6;
/** The note the server puts beside what it could not pack (archive_download.go). */
const INCOMPLETE_NOTE = '_FILEX-INCOMPLETE';
const E2E_KEY_FILE = '.filex-e2e.json';

/** What is written beside a copy. Its own time is when the copy was last used. */
interface CopyNote extends Remarks {
  /** The file, relative to the account's folder in the cache. */
  file: string;
  version: Version;
  at: number;
  /** The copy as it was written: a program it was dropped on can save into it. */
  size: number;
  mtimeMs: number;
}

/** An item kept on this computer by the sync engine. */
interface Mirror {
  path: string;
  version: Version;
  bytes: number;
  tree?: LocalTree;
}

/** One item, the server asked and the source chosen. */
interface Sourced {
  item: DragItem;
  says: ServerSays;
  from: 'copy' | 'mirror' | 'server';
  copy: (CopyNote & { abs: string }) | null;
  mirror: Mirror | null;
}

export class DragOutCache {
  private readonly root: string;
  /** Accounts signed out: a copy still on its way is not kept. */
  private readonly gone = new Set<string>();

  constructor(root: string) {
    this.root = root;
  }

  /** Where the cache lives — the stand-ins' throwaway folders are under here
   *  too, and the drop watcher must ignore that whole subtree. */
  get rootDir(): string {
    return this.root;
  }

  private notePath(accountId: string, item: DragItem): string {
    const h = crypto.createHash('sha1').update(`${item.type}\n${item.path}`).digest('hex').slice(0, 16);
    return path.join(this.root, accountId, `${h}.json`);
  }

  /** The copy of `item`, when it is as it was written. One that a program
   *  saved into is somebody's document now, and not the server's. */
  private async copyOf(accountId: string, item: DragItem): Promise<Sourced['copy']> {
    try {
      const note = JSON.parse(await fs.promises.readFile(this.notePath(accountId, item), 'utf8')) as CopyNote;
      const abs = path.join(this.root, accountId, note.file);
      const st = await fs.promises.stat(abs);
      return st.isFile() && st.size === note.size && st.mtimeMs === note.mtimeMs ? { ...note, abs } : null;
    } catch {
      return null;
    }
  }

  /** Forgets everything of an account: it signed out of this computer. */
  async forget(accountId: string): Promise<void> {
    this.gone.add(accountId);
    for (const dir of [path.join(this.root, accountId), path.join(this.root, 'pending', accountId)]) {
      await fs.promises.rm(dir, { recursive: true, force: true, maxRetries: 3 }).catch(() => undefined);
    }
  }

  /**
   * Deletes the copies nobody has dragged in a week, and everything of an
   * account that is not one of `accounts`. Called at boot; a failure here is
   * never worth surfacing — it is a cache.
   */
  async sweep(accounts: readonly string[], now = Date.now()): Promise<void> {
    const list = (dir: string) => fs.promises.readdir(dir).catch(() => [] as string[]);
    const remove = (p: string) => fs.promises.rm(p, { recursive: true, force: true }).catch(() => undefined);
    const old = async (p: string) => {
      const st = await fs.promises.stat(p).catch(() => null);
      return !!st && st.mtimeMs < now - CACHE_TTL_MS;
    };
    for (const acc of await list(this.root)) {
      const dir = path.join(this.root, acc);
      if (acc !== 'pending' && !accounts.includes(acc)) {
        await remove(dir);
        continue;
      }
      const entries = await list(dir);
      const used = new Set<string>();
      for (const e of entries.filter((n) => n.endsWith('.json'))) {
        const note = path.join(dir, e);
        if (await old(note)) {
          await remove(note);
          continue;
        }
        try {
          used.add((JSON.parse(await fs.promises.readFile(note, 'utf8')) as CopyNote).file.split(/[\\/]/)[0]!);
        } catch {
          await remove(note);
        }
      }
      for (const e of entries) {
        if (!e.endsWith('.json') && !used.has(e) && (await old(path.join(dir, e)))) await remove(path.join(dir, e));
      }
    }
  }

  private async mirrorOf(ctx: PrepareContext, item: DragItem, signal?: AbortSignal): Promise<Mirror | null> {
    const at = ctx.mirrorFor?.(item.path) ?? null;
    const st = at ? await fs.promises.stat(at).catch(() => null) : null;
    if (!at || !st) return null;
    if (item.type === 'file') {
      return st.isFile() ? { path: at, bytes: st.size, version: { size: st.size, modified: Math.floor(st.mtimeMs / 1000), modifiedMs: Math.floor(st.mtimeMs) } } : null;
    }
    if (!st.isDirectory()) return null;
    const tree = await localTree(at, signal);
    return { path: at, bytes: tree.bytes, tree, version: { size: tree.bytes, signature: treeSignature(tree, item.basename) } };
  }

  /** Asks the server about `item` and says where its bytes come from. */
  private async source(ctx: PrepareContext, item: DragItem, signal?: AbortSignal): Promise<Sourced> {
    const says = await ctx.remote.ask(item, signal);
    if (signal?.aborted) throw new Error(CANCELLED);
    if (says.kind === 'refused') {
      // Not theirs any more, or not there: the copy goes too.
      if (says.error === 'no_access' || says.error === 'gone') await this.drop(ctx.accountId, item);
      throw new DragError(says.error);
    }
    const copy = says.kind === 'there' ? await this.copyOf(ctx.accountId, item) : null;
    const seen = copy ? { version: copy.version, ageMs: Date.now() - copy.at } : null;
    let from = pickSource(says, { copy: seen });
    let mirror: Mirror | null = null;
    if (from !== 'copy') {
      mirror = await this.mirrorOf(ctx, item, signal);
      from = pickSource(says, { mirror: mirror?.version });
    }
    if (from !== 'copy' && from !== 'mirror' && from !== 'server') throw new DragError(from);
    return { item, says, from, copy, mirror };
  }

  private async drop(accountId: string, item: DragItem): Promise<void> {
    const copy = await this.copyOf(accountId, item);
    await fs.promises.rm(this.notePath(accountId, item), { force: true }).catch(() => undefined);
    if (copy) await fs.promises.rm(path.dirname(copy.abs), { recursive: true, force: true }).catch(() => undefined);
  }

  /** Puts the item's bytes at `dest` and says what there is to say of them. */
  private async land(
    ctx: PrepareContext,
    s: Sourced,
    dest: string,
    how: { suffix: string; signal?: AbortSignal; onBytes?: (landed: number) => void },
  ): Promise<{ size: number } & Remarks> {
    const { item, says, from, mirror } = s;
    ctx.log?.(item.type === 'dir' ? 'zip ->' : 'file ->', { path: item.path, from });
    if (from === 'copy') {
      const size = await landViaPart(fs.createReadStream(s.copy!.abs), dest, how);
      return { size, incomplete: s.copy!.incomplete, locked: s.copy!.locked };
    }
    const offline = says.kind === 'away' || undefined;
    let bytes: NodeJS.ReadableStream;
    if (item.type === 'file') bytes = from === 'mirror' ? fs.createReadStream(mirror!.path) : await ctx.remote.open(item, says, how.signal);
    else if (from === 'mirror') bytes = Readable.from(zipOf(mirror!.tree!, item.basename), { objectMode: false });
    else if (says.kind === 'there' && says.empty) bytes = Readable.from(zipOf({ files: [], empty: [''], bytes: 0 }, item.basename), { objectMode: false });
    else bytes = await ctx.remote.open(item, says, how.signal);
    const size = await landViaPart(bytes, dest, how);
    const modified = says.kind === 'there' ? says.version.modified : mirror?.version.modified;
    if (item.type === 'file') {
      if (modified) await fs.promises.utimes(dest, modified, modified).catch(() => undefined);
      return { size, offline };
    }
    const names = await zipNames(dest);
    return {
      size,
      offline,
      incomplete: (says.kind === 'there' && !!says.withheld) || names.some((n) => !n.includes('/') && n.startsWith(INCOMPLETE_NOTE)) || undefined,
      locked: names.some((n) => n.endsWith(`/${E2E_KEY_FILE}`)) || undefined,
    };
  }

  /**
   * Puts `items` on this computer and returns the paths to hand the OS drag.
   *
   * `ready: false` with an `error` (a DragErrorCode, or CANCELLED) is an honest
   * refusal: nothing is dragged, and the window says why.
   */
  async prepare(items: DragItem[], ctx: PrepareContext, signal?: AbortSignal): Promise<Prepared> {
    const total = items.length;
    let done = 0;
    let name = items[0]?.basename;
    const over = new AbortController();
    const stop = signal ? AbortSignal.any([signal, over.signal]) : over.signal;
    try {
      const sourced = await eachOf(items, ASK_AT_ONCE, (item) => this.source(ctx, item, stop));
      let size: number | undefined = 0;
      for (const s of sourced) {
        const bytes: number | undefined = s.says.kind === 'there' ? s.says.version.size : s.mirror?.bytes;
        size = size === undefined || bytes === undefined ? undefined : size + bytes;
      }
      if (size !== undefined && size > MAX_BYTES) throw new DragError('too_large');
      ctx.onAsked?.(sourced.every((s) => s.from !== 'server'));
      const paths: string[] = [];
      const remarks: Remarks = {};
      let before = 0;
      for (const s of sourced) {
        name = s.item.basename;
        const say = (bytes: number) => ctx.onProgress?.({ done, total, name, bytes: before + bytes, size });
        if (s.from !== 'copy') say(0);
        const copy = s.from === 'copy' ? s.copy! : await this.keep(ctx, s, {
          suffix: '.part',
          signal: stop,
          // Stopped above the ceiling while it arrives: a folder's size is only a hint.
          onBytes: (n) => (before + n > MAX_BYTES ? over.abort() : say(n)),
        });
        const now = new Date();
        await fs.promises.utimes(this.notePath(ctx.accountId, s.item), now, now).catch(() => undefined);
        addRemarks(remarks, copy);
        before += copy.size;
        paths.push(copy.abs);
        done++;
      }
      if (this.gone.has(ctx.accountId)) throw new DragError('no_access');
      return { ready: true, paths, ...remarks };
    } catch (e) {
      const error: DragErrorCode | typeof CANCELLED = signal?.aborted ? CANCELLED : over.signal.aborted ? 'too_large' : dragErrorCode(e);
      ctx.log?.('not prepared', { name, error, why: String((e as Error)?.stack ?? e) });
      ctx.onProgress?.({ done, total, name, finished: true, error });
      return { ready: false, paths: [], error };
    }
  }

  /** Lands `s` in the cache, in a folder of its own: the file before it may be
   *  open in a program, or hold what somebody saved there. */
  private async keep(
    ctx: PrepareContext,
    s: Sourced,
    how: { suffix: string; signal?: AbortSignal; onBytes?: (landed: number) => void },
  ): Promise<CopyNote & { abs: string }> {
    const file = path.join(crypto.randomUUID(), safeName(dropName(s.item)));
    const abs = path.join(this.root, ctx.accountId, file);
    const before = await this.copyOf(ctx.accountId, s.item);
    await fs.promises.mkdir(path.dirname(abs), { recursive: true });
    try {
      // `offline` is said of this drag, not of the copy.
      const { size, offline, ...kept } = await this.land(ctx, s, abs, how);
      const { mtimeMs } = await fs.promises.stat(abs);
      const version = s.says.kind === 'there' ? s.says.version : s.mirror!.version;
      const note: CopyNote = { file, version, at: Date.now(), size, mtimeMs, ...kept };
      if (this.gone.has(ctx.accountId)) throw new DragError('no_access');
      await fs.promises.writeFile(this.notePath(ctx.accountId, s.item), JSON.stringify(note));
      if (before) await fs.promises.rm(path.dirname(before.abs), { recursive: true, force: true }).catch(() => undefined);
      return { ...note, offline, abs };
    } catch (e) {
      await fs.promises.rm(path.dirname(abs), { recursive: true, force: true }).catch(() => undefined);
      throw e;
    }
  }

  /**
   * One item to an exact destination path, for a drop being filled in: the
   * server is asked here as well. Nothing ever wears the final name
   * half-written, and `signal` stops it mid-file.
   */
  async landItemTo(
    ctx: PrepareContext,
    item: DragItem,
    dest: string,
    opts: { signal?: AbortSignal; prepared?: string; onBytes?: (landed: number) => void } = {},
  ): Promise<{ size: number } & Remarks> {
    const { signal, prepared, onBytes } = opts;
    if (signal?.aborted) throw new Error(CANCELLED);
    const how = { suffix: '.filexpart', signal, onBytes };
    const landed = prepared
      ? { size: await landViaPart(fs.createReadStream(prepared), dest, how) }
      : await this.land(ctx, await this.source(ctx, item, signal), dest, how);
    ctx.log?.('file ok', { dest, size: landed.size });
    return landed;
  }
}

/** `work` over `items`, at most `limit` at a time, answers in their order. The
 *  first failure is the whole's. */
async function eachOf<T, R>(items: readonly T[], limit: number, work: (item: T) => Promise<R>): Promise<R[]> {
  const out: R[] = new Array<R>(items.length);
  let next = 0;
  const lane = async () => {
    while (next < items.length) {
      const i = next++;
      out[i] = await work(items[i]!);
    }
  };
  await Promise.all(Array.from({ length: Math.min(limit, items.length) }, lane));
  return out;
}

function addRemarks(to: Remarks, from: Remarks): void {
  if (from.incomplete) to.incomplete = true;
  if (from.locked) to.locked = true;
  if (from.offline) to.offline = true;
}

/**
 * A drag that handed the OS stand-ins and is now waiting to learn where they
 * landed. Held by the main process for the life of one drag.
 */
export interface PlaceholderSession {
  /** Absolute paths given to the OS drag (all inside `dir`). */
  paths: string[];
  /** The throwaway folder holding them. */
  dir: string;
  /** What each stand-in stands for. */
  items: DragItem[];
}

/**
 * Creates one empty stand-in per item and returns the paths to drag.
 *
 * Empty is the point: the shell copies it instantly, so the drag starts with no
 * transfer at all.
 */
export async function createPlaceholders(
  root: string,
  accountId: string,
  items: DragItem[],
): Promise<PlaceholderSession> {
  const dir = path.join(root, 'pending', accountId, crypto.randomUUID());
  await fs.promises.mkdir(dir, { recursive: true });
  const paths: string[] = [];
  for (const name of namesInOneFolder(items)) {
    const target = path.join(dir, name);
    await fs.promises.writeFile(target, '');
    paths.push(target);
  }
  return { paths, dir, items };
}

/**
 * Replaces the stand-ins the shell copied into `dropDir` with the real thing:
 * each is removed and the actual bytes are written in its place.
 *
 * ⚠ Downloads land on `<name>.filexpart` and are renamed only when complete.
 * Writing straight to the final name would leave a half file that looks
 * finished to anyone who opens the folder while it is still arriving.
 *
 * `prepared`: the items' copies, when the preparation of this same drag had
 * already ended - nothing is fetched twice.
 */
export async function fulfilDrop(
  cache: DragOutCache,
  dropDir: string,
  items: DragItem[],
  ctx: PrepareContext,
  signal?: AbortSignal,
  prepared?: Prepared,
): Promise<{ ok: boolean; written: string[]; error?: string }> {
  const written: string[] = [];
  let files = 0;
  const total = items.length;
  const names = namesInOneFolder(items);
  const remarks: Remarks = {};
  if (prepared) addRemarks(remarks, prepared);
  for (const [done, item] of items.entries()) {
    const name = names[done]!;
    const dest = path.join(dropDir, name);
    ctx.onProgress?.({ done, total, name, files });
    try {
      if (signal?.aborted) throw new Error(CANCELLED);
      // The empty stand-in goes first: the real content takes its place, and a
      // failure must not leave a zero-byte file wearing the right name.
      await fs.promises.rm(dest, { force: true });
      addRemarks(remarks, await cache.landItemTo(ctx, item, dest, {
        signal,
        prepared: prepared?.paths[done],
        onBytes: (bytes) => ctx.onProgress?.({ done, total, name, files, bytes, size: item.size || undefined }),
      }));
      files++;
      written.push(dest);
    } catch (e) {
      const error = signal?.aborted ? CANCELLED : dragErrorCode(e);
      ctx.log?.('not filled in', { dest, error, why: String((e as Error)?.stack ?? e) });
      // The stand-ins that will not be filled in are empty files under the
      // names of the person's own.
      for (const rest of names.slice(done)) await removeEmpty(path.join(dropDir, rest));
      ctx.onProgress?.({ done, total, name, finished: true, error, files });
      return { ok: false, written, error };
    }
  }
  ctx.onProgress?.({ done: total, total, finished: true, files, ...remarks });
  return { ok: true, written };
}

async function removeEmpty(file: string): Promise<void> {
  const st = await fs.promises.lstat(file).catch(() => null);
  if (st?.isFile() && st.size === 0) await fs.promises.rm(file, { force: true }).catch(() => undefined);
}

/** One path segment as the copy on this computer is called: local-name.ts's
 *  one rule (the same as the sync engine's and the server's download name),
 *  with room for the `.part` / `.filexpart` suffix a copy wears while it is
 *  written. */
function safeName(name: string): string {
  return safeLocalName(name, { reserve: '.filexpart'.length });
}

/** What an item is called once it has left: a folder leaves as a ZIP. */
function dropName(item: DragItem): string {
  return item.type === 'dir' ? `${item.basename}.zip` : item.basename;
}

/** The names a list of items gets side by side in ONE folder: safe, and two
 *  that are one name on this computer (`Rapor.docx` / `rapor.docx`) kept
 *  apart as `rapor (2).docx` - one would otherwise land on the other. The
 *  stand-ins and the drop they are filled in by use this same list. */
function namesInOneFolder(items: readonly DragItem[]): string[] {
  const taken = new Set<string>();
  return items.map((i) => uniqueLocalName(safeName(dropName(i)), taken));
}
