/**
 * offlineListing - a folder while the server cannot be reached, from what the
 * host keeps on this computer (`desktopSync.offline`).
 *
 * The explorer draws it with its own listing, read only: the level is
 * `viewer`, so nothing that needs the server is offered. The few changes this
 * computer can make by itself (`desktopSync.offlineDo`) are offered by name,
 * where `can_write` says so. What this tab had listed there before stays on
 * screen beside it, marked as online only - in memory, never written down.
 */
import type { ManagerResponse } from '../composables/useFileApi';
import type { FileNode } from '../types/FileNode';

/** What a host says of one item on this computer. */
export interface OfflineItem {
  /** `docs://reports/q3.xlsx` */
  path: string;
  basename: string;
  type: 'file' | 'dir';
  size: number;
  /** Unix milliseconds. */
  modified: number;
  /** false: only its name is on this computer. */
  here: boolean;
  /** An end-to-end encrypted folder. */
  encrypted?: boolean;
}

/** `whole`: all of the folder is kept, so what is not listed is not there.
 *  `can_write`: the server, last asked, let this account write into it. */
export type OfflineListing = { kind: 'here'; items: OfflineItem[]; whole: boolean; can_write?: boolean } | { kind: 'encrypted' } | { kind: 'not_here' };

/** One change in a kept folder, in wire paths. `add`: the file or folder of
 *  this computer comes beside it. */
export type OfflineOp =
  | { op: 'mkdir'; path: string }
  | { op: 'add'; path: string }
  | { op: 'move'; path: string; to: string }
  | { op: 'remove'; path: string }
  | { op: 'dismiss'; pair: string; seq?: number };

/** `code`: why not, one of OFFLINE_REFUSALS; nothing was changed then. */
export type OfflineDone = { ok: true } | { ok: false; code: string };

/** What was changed here and is not on the server yet, or ended otherwise
 *  than it was meant (`problem`, one of OFFLINE_PROBLEMS). */
export interface OfflineWaiting {
  /** The kept folder it is in, by the host's name for it. */
  pair: string;
  path: string;
  /** '' for a problem that is over: only to be read. */
  kind: 'new' | 'changed' | 'move' | 'remove' | '';
  /** Where a moved item was. */
  from?: string;
  /** Another name that matters to the problem. */
  name?: string;
  dir: boolean;
  /** Unix milliseconds; absent when nobody knows. */
  since?: number;
  problem?: string;
  /** Names the problem for `dismiss`; absent for one that goes by itself. */
  seq?: number;
}

export interface OfflinePending {
  items: OfflineWaiting[];
  /** All of them; `items` can be cut. */
  total: number;
  /** The host's sync is paused: nothing is sent until it goes on. */
  paused: boolean;
}

/** Each has a sentence, `offline.no.<code>`; an unknown one reads as `failed`. */
export const OFFLINE_REFUSALS = [
  'name_taken', 'name_invalid', 'not_here', 'encrypted', 'read_only', 'outside_pair', 'sync_running', 'disk_full', 'in_use', 'server_refused',
  'signed_out', 'needs_server', 'failed',
] as const;
/** Each has a sentence, `offline.problem.<code>`. */
export const OFFLINE_PROBLEMS = [
  'name_taken_there', 'gone_there', 'refused_there', 'folder_made_again', 'busy_there', 'in_use', 'both_kept', 'came_back', 'kept_edit',
  'delete_refused', 'name_taken_undone',
] as const;

export const refusalKey = (code: string): string => `offline.no.${(OFFLINE_REFUSALS as readonly string[]).includes(code) ? code : 'failed'}`;
export const problemKey = (code: string): string => `offline.problem.${(OFFLINE_PROBLEMS as readonly string[]).includes(code) ? code : 'busy_there'}`;

/** How opening a file with this computer's own program went. */
export type OfflineOpened = 'opened' | 'shown' | 'encrypted' | 'not_here' | 'failed';

/**
 * Did the server not answer? No answer at all, or a proxy's word that there is
 * nobody behind it. ⚠ Any answer of the server itself is not that: a folder it
 * refuses is refused, whatever lies on this disk.
 */
export function serverIsAway(err: unknown): boolean {
  const e = err as { status?: number; said?: boolean; server?: string; name?: string } | null;
  if (!e || e.name === 'AbortError') return false;
  if (e.status === undefined) return e.said === true && !e.server;
  return !e.server && ((e.status >= 502 && e.status <= 504) || (e.status >= 520 && e.status <= 530));
}

/** The folders this tab has listed, the newest kept. */
export class SeenFolders {
  private readonly seen = new Map<string, FileNode[]>();
  constructor(private readonly max = 200) {}

  keep(dir: string, rows: FileNode[]): void {
    this.seen.delete(dir);
    this.seen.set(dir, rows);
    if (this.seen.size > this.max) this.seen.delete(this.seen.keys().next().value as string);
  }

  /** Forgets a folder and everything below it: the server refused it. */
  forget(dir: string): void {
    const below = dir.endsWith('://') ? dir : `${dir}/`;
    for (const k of [...this.seen.keys()]) if (k === dir || k.startsWith(below)) this.seen.delete(k);
  }

  rows(dir: string): FileNode[] {
    return this.seen.get(dir) ?? [];
  }
}

const extensionOf = (name: string): string => (name.lastIndexOf('.') > 0 ? name.slice(name.lastIndexOf('.') + 1).toLowerCase() : '');

/** The listing of `dir` (wire form), as the server would have answered. */
export function offlineResponse(dir: string, items: OfflineItem[], seen: FileNode[]): ManagerResponse {
  const adapter = dir.slice(0, dir.indexOf('://'));
  const files: FileNode[] = items.map((i) => ({
    path: i.path,
    basename: i.basename,
    type: i.type,
    extension: i.type === 'file' ? extensionOf(i.basename) : '',
    size: i.size,
    last_modified: i.modified || undefined,
    ...(i.encrypted ? { e2e: true } : {}),
    ...(i.here ? {} : { online_only: true }),
  }));
  const here = new Set(items.map((i) => i.path));
  for (const n of seen) if (!here.has(n.path)) files.push({ ...n, thumb_url: null, preview: null, online_only: true });
  return { adapter, storages: [], dirname: dir, read_only: true, perm: 'viewer', files };
}
