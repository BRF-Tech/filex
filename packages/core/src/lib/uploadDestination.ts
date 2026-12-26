/**
 * Where an upload lands: in a plain folder, in an encrypted one or in a vault.
 *
 * ⚠ The question is about the folder the files go INTO, never about the one on
 * screen. A folder dropped from the computer merges with the folder of that
 * name that is already there, so a tree dropped on a plain folder can have a
 * part that lands in an encrypted one, below the screen and never opened in
 * this tab. The server says it (`e2e_root` / `e2e_vault_root` of a listing of
 * the folder; the answer to a search has neither, whatever folder it is of).
 *
 * A folder this tree makes holds nothing and cannot be encrypted, so only the
 * folders that were there before are asked about, one listing each.
 */
import type { ManagerResponse } from '../composables/useFileApi';
import { trimName } from './nameRule';

export interface UploadDestination {
  /** The encrypted folder (or vault folder) it is or lies in; null: plain. */
  root: string | null;
  /** That folder is a vault. */
  vault: boolean;
  /** Folders already in it, by `fold`; null: not known, the folder is encrypted
   *  or was not listed. Empty: this upload made it. */
  folders: ReadonlySet<string> | null;
  /** The same folders as they are written. */
  names?: ReadonlySet<string>;
  /** Its listing says this person may not write in it. */
  readOnly?: boolean;
}

const NEW_FOLDER: UploadDestination = { root: null, vault: false, folders: new Set() };

/** Two names one disk may take for one: another case, another way of writing
 *  the same accent. Too wide a match costs a listing, too narrow a plaintext. */
const fold = (name: string) => name.normalize('NFC').toLowerCase();

/** Without its closing slash; a storage's own root keeps its `://`. */
export const bareWire = (wire: string) => wire.replace(/([^:/])\/+$/, '$1');

type Listing = Pick<ManagerResponse, 'files' | 'e2e_unknown' | 'e2e_root' | 'e2e_vault_root' | 'perm' | 'read_only'>;

export function destinationOf(listing: Listing): UploadDestination {
  const readOnly = listing.read_only === true || listing.perm === 'viewer' || listing.perm === 'none';
  const vault = typeof listing.e2e_vault_root === 'string' && listing.e2e_vault_root ? bareWire(listing.e2e_vault_root) : null;
  const root = vault ?? (typeof listing.e2e_root === 'string' && listing.e2e_root ? bareWire(listing.e2e_root) : null);
  if (root) return { root, vault: vault !== null, folders: null, readOnly };
  if (listing.e2e_unknown) throw new Error('the server could not tell whether the folder is encrypted');
  const dirs = (listing.files ?? []).filter((n) => n.type === 'dir');
  return {
    root: null,
    vault: false,
    readOnly,
    folders: new Set(dirs.map((n) => fold(n.basename))),
    names: new Set(dirs.map((n) => n.basename)),
  };
}

/**
 * The folder `name` in `parent`, before it is made. `ask` reads the listing of
 * the folder that is there already; a "not found" is a folder still to be made
 * (a disk that tells `Docs` from `docs`), any other failure is thrown: an
 * upload that does not know where it lands does not start.
 */
export async function destinationIn(
  parent: UploadDestination,
  name: string,
  ask: () => Promise<ManagerResponse>,
): Promise<UploadDestination> {
  if (parent.root) return { ...parent, folders: null };
  if (parent.folders && !parent.folders.has(fold(name))) return NEW_FOLDER;
  try {
    return destinationOf(await ask());
  } catch (err) {
    if ((err as { status?: number } | null)?.status === 404) return NEW_FOLDER;
    throw err;
  }
}

/**
 * Whether `target`, or a folder of a tree dropped on it, is or lies in an
 * encrypted folder. Asked before the tree is handed to somebody who would send
 * it as it is (a host's own upload). Not known counts as yes, and so does a
 * folder that takes nothing here: the explorer says so itself.
 */
export async function treeReachesEncrypted(
  target: string,
  dirs: readonly string[],
  index: (wire: string) => Promise<ManagerResponse>,
): Promise<boolean> {
  try {
    const base = target.endsWith('/') ? target : `${target}/`;
    const places = new Map([['', destinationOf(await index(target))]]);
    if (places.get('')!.root || places.get('')!.readOnly) return true;
    for (const dir of dirs) {
      const cut = dir.lastIndexOf('/');
      const parent = places.get(cut === -1 ? '' : dir.slice(0, cut));
      if (!parent) return true;
      const place = await destinationIn(parent, trimName(dir.slice(cut + 1)), () => index(base + dir));
      if (place.root || place.readOnly) return true;
      places.set(dir, place);
    }
    return false;
  } catch {
    return true;
  }
}

/**
 * The encrypted folders this tab has been told of, open or locked. A locked
 * one is in no key ring, and the screen forgets it the moment a listing fails
 * (a dead link) while the folder in the address is still that one.
 */
export function createSeenEncrypted() {
  const roots = new Set<string>();
  const under = (wire: string, root: string) => wire === root || wire.startsWith(root.endsWith('/') ? root : `${root}/`);
  return {
    /** What a listing of `dir` said; null: neither it nor a folder above it is
     *  encrypted (any more). Not for an answer that could not tell. */
    listed(dir: string, root: string | null) {
      if (root) roots.add(bareWire(root));
      else for (const r of [...roots]) if (under(bareWire(dir), r)) roots.delete(r);
    },
    /** `wire` is one of them, or lies in one. */
    holds: (wire: string) => [...roots].some((r) => under(bareWire(wire), r)),
  };
}

/** The folder is encrypted and not open in this tab: nothing is sent there. */
export class DestinationLocked extends Error {
  constructor(public root: string) {
    super('the destination is an encrypted folder that is not unlocked');
    this.name = 'DestinationLocked';
  }
}
