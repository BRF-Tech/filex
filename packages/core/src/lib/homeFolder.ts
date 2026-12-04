/**
 * People's own folders (task #400, GitHub discussion #148): the folder the
 * New accounts setting gives every account filex opens by itself. On the
 * storage it is named after the account's uid, which never changes, so a
 * rename of the person or a username taken again cannot point it at someone
 * else. People read it by a name instead, in every surface that draws a row or
 * a path:
 *
 *   - the caller's own folder reads "My folder" (`node.home_folder`);
 *   - somebody else's reads that person's name, for a caller the folder
 *     appears to (an administrator, or someone it is shared with).
 *
 * The rows' names (useLocale `nodeName`), the Location column and every view's
 * parent line (useLocale `parentDirName`), the inspector's path (useLocale
 * `nodePathName`), the path segments (the name view's `segmentLabel`:
 * breadcrumb, tab, details panel, move toast) and the command palette's search
 * hits (its `hitName` and `hitCrumb`, through useLocale `homeFolderName`) all
 * ask `homeFolderLabel` when they draw, and nothing else names these folders.
 * A new surface that prints a stored path or a parent line asks the same
 * useLocale helpers, or it shows people a uid. Display only: every request
 * keeps the stored path.
 *
 * The server says which folders they are: capabilities `home_folder` (the
 * caller's own, a wire path `<storage>://<rel>`) and `home_folders` (wire path
 * -> the owner's name, only for folders the caller can see). A folder whose
 * account was deleted is in neither, and keeps its stored name.
 */

import type { InjectionKey, Ref } from 'vue';

/** Which folders are people's own, for this explorer's caller. */
export interface HomeFolders {
  /** The caller's own folder (wire path), or null. */
  own: string | null;
  /** Other people's folders the caller can see: trimmed wire path -> name. */
  others: Readonly<Record<string, string>>;
}

export const NO_HOME_FOLDERS: HomeFolders = Object.freeze({ own: null, others: Object.freeze({}) });

/** The explorer's answer to "which folders are people's own". */
export const EXPLORER_HOME_FOLDER: InjectionKey<Readonly<Ref<HomeFolders>>> = Symbol('filex-explorer-home-folder');

function trimWire(p: string): string {
  const idx = p.indexOf('://');
  if (idx === -1) return p.replace(/^\/+|\/+$/g, '');
  return p.slice(0, idx + 3) + p.slice(idx + 3).replace(/^\/+|\/+$/g, '');
}

/** A wire path that names a folder, not a storage root or a bare name. */
function isFolderWire(p: string): boolean {
  const idx = p.indexOf('://');
  return idx !== -1 && p.length > idx + 3;
}

/** The capabilities answer's two fields, as HomeFolders. */
export function homeFoldersOf(caps: { home_folder?: unknown; home_folders?: unknown } | null | undefined): HomeFolders {
  const own = typeof caps?.home_folder === 'string' && caps.home_folder.includes('://') ? trimWire(caps.home_folder) : null;
  const others: Record<string, string> = {};
  const raw = caps?.home_folders;
  if (raw && typeof raw === 'object' && !Array.isArray(raw)) {
    for (const [wire, name] of Object.entries(raw as Record<string, unknown>)) {
      const w = trimWire(wire);
      if (typeof name === 'string' && name.trim() && isFolderWire(w) && w !== own) others[w] = name.trim();
    }
  }
  if (own === null && Object.keys(others).length === 0) return NO_HOME_FOLDERS;
  return { own: own && isFolderWire(own) ? own : null, others };
}

/** Is `wire` the caller's own folder `home`? */
export function isHomeFolder(wire: string | null | undefined, home: string | null | undefined): boolean {
  if (!wire || !home) return false;
  const h = trimWire(home);
  return isFolderWire(h) && trimWire(wire) === h;
}

/**
 * The name `wire` is read by when it is somebody's own folder: `mine` for the
 * caller's own, the owner's name for another person's the caller can see, and
 * null for every other path (a folder inside one keeps its own name).
 */
export function homeFolderLabel(
  wire: string | null | undefined,
  homes: HomeFolders | null | undefined,
  mine: () => string,
): string | null {
  if (!wire || !homes || homes === NO_HOME_FOLDERS) return null;
  const w = trimWire(wire);
  if (!isFolderWire(w)) return null;
  if (homes.own !== null && w === homes.own) return mine();
  const other = homes.others[w];
  return typeof other === 'string' ? other : null;
}

/**
 * A row's parent folder as shown (`shownDir`, adapter-stripped: the stored
 * path, or an encrypted folder's plaintext), with every segment that is
 * somebody's own folder read by its name. `rowWire` is the row's own wire
 * path; the segments of `shownDir` stand one for one for its parent's.
 */
export function labelHomeSegments(rowWire: string, shownDir: string, labelOf: (wire: string) => string | null): string {
  if (!shownDir) return shownDir;
  const idx = rowWire.indexOf('://');
  if (idx === -1) return shownDir;
  const storage = rowWire.slice(0, idx + 3);
  const stored = rowWire.slice(idx + 3).replace(/^\/+|\/+$/g, '').split('/').slice(0, -1);
  const shown = shownDir.split('/');
  if (stored.length !== shown.length) return shownDir;
  let changed = false;
  for (let i = 0; i < stored.length; i++) {
    const label = labelOf(storage + stored.slice(0, i + 1).join('/'));
    if (label !== null) {
      shown[i] = label;
      changed = true;
    }
  }
  return changed ? shown.join('/') : shownDir;
}
