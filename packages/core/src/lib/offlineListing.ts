/**
 * offlineListing - a folder while the server cannot be reached, from what the
 * host keeps on this computer (`desktopSync.offline`).
 *
 * The explorer draws it with its own listing, read only: the level is
 * `viewer`, so nothing that needs the server is offered. What this tab had
 * listed there before stays on screen beside it, marked as online only - in
 * memory, never written down.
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

/** `whole`: all of the folder is kept, so what is not listed is not there. */
export type OfflineListing = { kind: 'here'; items: OfflineItem[]; whole: boolean } | { kind: 'encrypted' } | { kind: 'not_here' };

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
