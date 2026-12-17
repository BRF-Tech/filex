/**
 * Task #453 - the explorer finds the storages itself when it is given none.
 *
 * Before 0.70 the explorer mirrored `config.storages` and nothing else. An
 * embedder that passed none got an explorer opening an adapter called `brf`,
 * which a server without one answers with 404: an empty folder that reads as
 * a dead connection (measured on the phone app's proof of concept). So every
 * host carried the same step - the web app (`views/Explore.vue`), the desktop
 * app (`ui/app.html` mountExplorer) and the phone app's shell each asked the
 * manager root for `storages` and passed `storages`, `multiStorageRoot` and
 * `initialPath` themselves.
 *
 * Now the explorer asks the same question itself, the way the web app always
 * did for a person who is not an administrator: `GET /api/files/manager
 * ?action=index&path=` answers `storages` (RBAC-filtered on the server) and
 * `storage_info` (read-only flag, the administrator's position, the caller's
 * level at the root). A host that passes `storages` keeps its own list: the
 * web app's carries sizes from the admin and usage endpoints.
 */

import { shallowRef, type ShallowRef } from 'vue';
import { rootLevel, type RootLevel } from './storageRoot';

/** A storage as the manager root says it: the shape of `config.storages`. */
export interface DiscoveredStorage {
  name: string;
  readOnly?: boolean;
  /** #57 - the administrator's position (1 = first). */
  sortOrder?: number;
  /** #117 - the caller's level at the storage's root. */
  perm?: RootLevel;
}

/** What decides whether the explorer looks for the storages itself. */
export interface DiscoveryConfig {
  storages?: readonly unknown[] | null;
  defaultAdapter?: string;
  rootPath?: string;
  multiStorageRoot?: boolean;
}

/**
 * The explorer finds the storages itself when nothing says which one to open:
 * no `storages`, no `defaultAdapter` and no `rootPath`. An empty `storages`
 * array is a host's answer ("none") and is kept; a `defaultAdapter` or a
 * `rootPath` names the storage, and those embeds stay as they were.
 */
export function discoversStorages(config: DiscoveryConfig): boolean {
  return config.storages == null && !config.defaultAdapter && !(config.rootPath ?? '').trim();
}

/**
 * Whether "/" is the drives root. The host's `multiStorageRoot` when it says;
 * otherwise whenever nothing names the storage to open (no `defaultAdapter`,
 * no `rootPath`), whether the explorer found the storages or the host passed
 * them. With one storage the drives root opens that storage, as it always
 * has. Before 0.70 the default was off, and an explorer with nothing naming
 * a storage opened one called `brf`.
 */
export function drivesRoot(config: DiscoveryConfig): boolean {
  if (config.multiStorageRoot !== undefined) return config.multiStorageRoot === true;
  return !config.defaultAdapter && !(config.rootPath ?? '').trim();
}

/**
 * The manager root's `storages` (names, in the administrator's order) with
 * what `storage_info` says about each. An older server sends no
 * `storage_info`: the names alone, unmarked.
 */
export function storagesFromManagerRoot(body: unknown): DiscoveredStorage[] {
  const b = body as { storages?: unknown; storage_info?: unknown } | null | undefined;
  const names = b?.storages;
  if (!Array.isArray(names)) return [];
  const info = new Map<string, { read_only?: unknown; sort_order?: unknown; perm?: unknown }>();
  if (Array.isArray(b?.storage_info)) {
    for (const i of b.storage_info) {
      const row = i as { name?: unknown };
      if (row && typeof row.name === 'string') info.set(row.name, i as never);
    }
  }
  const seen = new Set<string>();
  const out: DiscoveredStorage[] = [];
  for (const n of names) {
    if (typeof n !== 'string' || n === '' || seen.has(n)) continue;
    seen.add(n);
    const s: DiscoveredStorage = { name: n };
    const row = info.get(n);
    if (row) {
      s.readOnly = row.read_only === true;
      if (typeof row.sort_order === 'number') s.sortOrder = row.sort_order;
      const level = rootLevel(row.perm);
      if (level) s.perm = level;
    }
    out.push(s);
  }
  return out;
}

export interface StorageDiscovery {
  /** The storages found; null until the first answer. */
  list: ShallowRef<DiscoveredStorage[] | null>;
  /** The list, asked once; an ask that failed is asked again next time.
   *  Rejects with the request's error, so the listing that waits on it shows
   *  it (and its Retry asks again). */
  ensure(): Promise<DiscoveredStorage[]>;
  /** Ask again (Refresh): the list on screen stays until the answer. */
  refresh(): Promise<DiscoveredStorage[]>;
}

/** One question in flight at a time, however many listings wait on it. */
export function storageDiscovery(askRoot: () => Promise<unknown>): StorageDiscovery {
  const list = shallowRef<DiscoveredStorage[] | null>(null);
  let inFlight: Promise<DiscoveredStorage[]> | null = null;
  function ask(): Promise<DiscoveredStorage[]> {
    if (!inFlight) {
      inFlight = askRoot()
        .then((body) => {
          const found = storagesFromManagerRoot(body);
          list.value = found;
          return found;
        })
        .finally(() => {
          inFlight = null;
        });
    }
    return inFlight;
  }
  return {
    list,
    ensure: () => (list.value ? Promise.resolve(list.value) : ask()),
    refresh: ask,
  };
}
