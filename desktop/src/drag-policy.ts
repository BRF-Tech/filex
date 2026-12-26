// What a drag out of the window does before the OS takes it. Rules only
// (node:test drives them); main.ts has the drag, drag-cache.ts the copies.

import type { DragItem } from './drag-cache.ts';

/**
 * Up to here a drag that was not ready waits a moment for the whole files, so
 * that a program they are dropped on gets them on the first try. Above it only
 * for a copy that is on this computer already: a drag must begin while the
 * person is still holding it.
 */
export const WAIT_MAX_BYTES = 25 * 1024 * 1024;
export const WAIT_MS = 1500;
/** A folder nobody told the size of: worth a try, not worth being felt. */
const WAIT_UNKNOWN_MS = 500;
/** How long a drag waits for the server to say that the files may still go
 *  out, whatever their size. No answer by then is a stand-in, not a refusal. */
export const ASK_MS = 1000;

export function dragWaitMs(items: readonly DragItem[]): number {
  let bytes = 0;
  let unknown = false;
  for (const i of items) {
    // An empty file is known to be empty; a folder at 0 has not been counted.
    if (i.size === undefined || (i.type === 'dir' && i.size === 0)) unknown = true;
    else bytes += i.size;
  }
  if (bytes > WAIT_MAX_BYTES) return 0;
  return unknown ? WAIT_UNKNOWN_MS : WAIT_MS;
}

/** The selection as it was listed. */
export function dragKeyOf(items: readonly DragItem[]): string {
  return items
    .map((i) => [i.path, i.size ?? '', i.modified ?? ''].join('\t'))
    .sort()
    .join('\n');
}

// ── what can go wrong, as the window is told it ─────────────────────────────

/**
 * Why files could not be handed out. A code, never a sentence: the explorer
 * words it in the reader's language (core lib/dragOut DRAG_ERRORS), and main.ts
 * does for a notification. What really happened is in the log.
 */
export const DRAG_ERROR_CODES = [
  'too_large',
  'too_many_files',
  'unreachable',
  'no_access',
  'gone',
  'busy',
  'disk_full',
  'not_written',
  'failed',
] as const;
export type DragErrorCode = (typeof DRAG_ERROR_CODES)[number];

export class DragError extends Error {
  readonly code: DragErrorCode;
  constructor(code: DragErrorCode, detail: string = code) {
    super(detail);
    this.code = code;
  }
}

const DISK_FULL = new Set(['ENOSPC', 'EDQUOT']);
const NOT_WRITTEN = new Set(['EACCES', 'EPERM', 'EROFS', 'EBUSY', 'ENOENT', 'ENOTDIR', 'ENAMETOOLONG']);

export function dragErrorCode(e: unknown): DragErrorCode {
  if (e instanceof DragError) return e.code;
  const errno = (e as NodeJS.ErrnoException | null)?.code ?? '';
  if (DISK_FULL.has(errno)) return 'disk_full';
  return NOT_WRITTEN.has(errno) ? 'not_written' : 'failed';
}

/** What a file's answer says of its version beside size and Last-Modified,
 *  which knows no more than the second: `X-Filex-Version` (`<size>:<ms>`) and
 *  `X-Filex-Content`. A server from before them says neither. */
export function finerVersion(version: string, content: string): Pick<Version, 'modifiedMs' | 'content'> {
  const ms = /^\d+:(\d+)$/.exec(version)?.[1];
  return { modifiedMs: ms === undefined ? undefined : Number(ms), content: content || undefined };
}

/** What a server's refusal means to the person, or null when it is not one. */
export function refusalOf(status: number): DragErrorCode | 'away' | null {
  if (status === 200 || status === 206) return null;
  if (status === 401 || status === 403) return 'no_access';
  if (status === 404 || status === 410) return 'gone';
  if (status === 413) return 'too_many_files';
  if (status === 202 || status === 429) return 'busy';
  // A proxy answering for a server that is not there (502-504, Cloudflare's 52x).
  if ((status >= 502 && status <= 504) || (status >= 520 && status <= 530)) return 'away';
  return 'failed';
}

// ── which bytes a drag may hand out ─────────────────────────────────────────

/** What tells one state of a file or a folder from another. */
export interface Version {
  size?: number;
  /** Unix seconds. */
  modified?: number;
  /** The same time in milliseconds, from a server that says it. */
  modifiedMs?: number;
  /** A name for the bytes themselves, where the storage keeps one. */
  content?: string;
  /** A folder's: what is in it (the server's `signature`, docs/API.md). */
  signature?: string;
}

/** What the server says of an item, asked for every drag. */
export type ServerSays =
  | { kind: 'there'; version: Version; /** Where a folder's archive is fetched. */ url?: string; withheld?: number; /** A folder with nothing in it. */ empty?: boolean }
  | { kind: 'refused'; error: DragErrorCode }
  | { kind: 'away' };

/** A server that does not say what a version is: its copy stands this long. */
const UNPROVEN_FRESH_MS = 10 * 60_000;

/** Is a copy taken of `was`, `ageMs` ago, still what the server has? */
export function sameVersion(was: Version, now: Version, ageMs: number): boolean {
  if (was.signature || now.signature) return was.signature === now.signature;
  if (was.size === undefined || was.size !== now.size) return false;
  if (was.content && now.content) return was.content === now.content;
  // Two saves of one length within a second have the same `modified`.
  if (was.modifiedMs !== undefined && now.modifiedMs !== undefined) return was.modifiedMs === now.modifiedMs;
  if (was.modified !== undefined && now.modified !== undefined) return was.modified === now.modified;
  return ageMs < UNPROVEN_FRESH_MS;
}

/**
 * Where a dragged item's bytes come from.
 *
 * ⚠ What lies on this computer is handed out only on the server's word: a
 * file whose permission was taken away, or that was saved again since, is not
 * the one the person sees in the window. A server that cannot be reached gives
 * no word, and then only what the person KEEPS on this computer goes out.
 */
export function pickSource(
  says: ServerSays,
  here: { copy?: { version: Version; ageMs: number } | null; mirror?: Version | null },
): 'copy' | 'mirror' | 'server' | DragErrorCode {
  if (says.kind === 'refused') return says.error;
  if (says.kind === 'away') return here.mirror ? 'mirror' : 'unreachable';
  if (here.copy && sameVersion(here.copy.version, says.version, here.copy.ageMs)) return 'copy';
  // Proven the same, never only young enough: a kept file has no age.
  if (here.mirror && sameVersion(here.mirror, says.version, Number.POSITIVE_INFINITY)) return 'mirror';
  return 'server';
}
