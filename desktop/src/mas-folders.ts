// The folders a Mac App Store copy may reach.
//
// Inside the App Sandbox the app sees its own container and nothing else of
// the disk. A folder the person picks in the system's own dialog is opened to
// it - until the app quits. A SECURITY-SCOPED BOOKMARK is how that lasts: the
// dialog hands one back, the app keeps it with its settings, and at the next
// start it is given to the system again before the folder is touched
// (Electron: `securityScopedBookmarks` in showOpenDialog and
// `app.startAccessingSecurityScopedResource`; the entitlement is
// `com.apple.security.files.bookmarks.app-scope`, build/entitlements.mas.plist).
//
// The sync engine is a child process and works in the same sandbox
// (`com.apple.security.inherit`). ⚠ Whether it may reach what this process has
// opened is NOT measured: Apple documents that a child inherits the sandbox,
// not what was granted to the parent while it ran. packaging/mac/check.sh
// measures it on a Mac. If it does not, the engine opens the bookmarks itself:
// it is given them on every start (sync.ts → FILEX_FOLDER_BOOKMARKS), and an
// engine built with `fetch-cli.mjs --bookmarks` uses them
// (backend/internal/macfolders). Either way a folder opened later needs the
// engine's watchers started again (main.ts → refreshPairs, `takeNews`).
//
// ⚠ No `electron` import, so node:test can drive it; opening a bookmark is a
// parameter.

import path from 'node:path';

/** folder → its bookmark (base64), as stored in the app's state. */
export type FolderBookmarks = Record<string, string>;

/** Gives a bookmark to the system; answers the function that lets it go. */
export type OpenBookmark = (bookmark: string) => () => void;

const inside = (dir: string, p: string): boolean => {
  const rel = path.posix.relative(path.posix.normalize(dir), path.posix.normalize(p));
  return rel === '' || (rel !== '..' && !rel.startsWith('../'));
};

/** The stored bookmarks nothing uses any more: no synced folder or file, and
 *  no filex folder of an account, is at or under them. */
export function unusedBookmarks(bookmarks: FolderBookmarks, inUse: readonly string[]): string[] {
  return Object.keys(bookmarks).filter((dir) => !inUse.some((p) => inside(dir, p)));
}

/** What is synced for the accounts of this app: their folders' pairs and their
 *  filex folders. The pairs of an account that was signed out stay in the
 *  engine's list and use nothing. */
export function foldersInUse(
  pairs: readonly { local: string; account?: string }[],
  accounts: readonly { id: string; syncRoot?: string | null }[],
): string[] {
  const here = new Set(accounts.map((a) => a.id));
  return [
    ...pairs.filter((p) => !p.account || here.has(p.account)).map((p) => p.local),
    ...accounts.map((a) => a.syncRoot).filter((r): r is string => !!r),
  ];
}

export class FolderAccess {
  private readonly open: OpenBookmark;
  private readonly held = new Map<string, () => void>();
  private news = false;

  constructor(open: OpenBookmark) {
    this.open = open;
  }

  /** Opens every stored folder; answers the ones the system refused (the
   *  folder was deleted, or is on a drive that is not connected). */
  openAll(bookmarks: FolderBookmarks): string[] {
    const refused: string[] = [];
    for (const [dir, bookmark] of Object.entries(bookmarks)) {
      if (!this.openOne(dir, bookmark)) refused.push(dir);
    }
    this.news = false; // no watcher is running yet
    return refused;
  }

  /** A folder just picked. The new bookmark replaces an older one of the same folder. */
  add(bookmarks: FolderBookmarks, dir: string, bookmark: string): FolderBookmarks {
    if (this.openOne(dir, bookmark)) this.news = true;
    return { ...bookmarks, [dir]: bookmark };
  }

  /** Lets go of folders and forgets their bookmarks. */
  drop(bookmarks: FolderBookmarks, dirs: readonly string[]): FolderBookmarks {
    const left = { ...bookmarks };
    for (const dir of dirs) {
      this.close(dir);
      delete left[dir];
    }
    return left;
  }

  /** True once after a folder was opened that running watchers cannot reach. */
  takeNews(): boolean {
    const n = this.news;
    this.news = false;
    return n;
  }

  /** Lets go of everything (the app is quitting): the system counts them. */
  closeAll(): void {
    for (const dir of [...this.held.keys()]) this.close(dir);
  }

  private openOne(dir: string, bookmark: string): boolean {
    let stop: () => void;
    try {
      stop = this.open(bookmark);
    } catch {
      return false;
    }
    this.close(dir);
    this.held.set(dir, stop);
    return true;
  }

  private close(dir: string): void {
    const stop = this.held.get(dir);
    this.held.delete(dir);
    try {
      stop?.();
    } catch {
      /* already gone */
    }
  }
}
