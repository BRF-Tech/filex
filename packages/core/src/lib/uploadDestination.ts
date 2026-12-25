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
}

const NEW_FOLDER: UploadDestination = { root: null, vault: false, folders: new Set() };

/** Two names one disk may take for one: another case, another way of writing
 *  the same accent. Too wide a match costs a listing, too narrow a plaintext. */
const fold = (name: string) => name.normalize('NFC').toLowerCase();

/** Without its closing slash; a storage's own root keeps its `://`. */
export const bareWire = (wire: string) => wire.replace(/([^:/])\/+$/, '$1');

export function destinationOf(listing: Pick<ManagerResponse, 'files' | 'e2e_unknown' | 'e2e_root' | 'e2e_vault_root'>): UploadDestination {
  const vault = typeof listing.e2e_vault_root === 'string' && listing.e2e_vault_root ? bareWire(listing.e2e_vault_root) : null;
  const root = vault ?? (typeof listing.e2e_root === 'string' && listing.e2e_root ? bareWire(listing.e2e_root) : null);
  if (root) return { root, vault: vault !== null, folders: null };
  if (listing.e2e_unknown) throw new Error('the server could not tell whether the folder is encrypted');
  const dirs = (listing.files ?? []).filter((n) => n.type === 'dir');
  return {
    root: null,
    vault: false,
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

/** The folder is encrypted and not open in this tab: nothing is sent there. */
export class DestinationLocked extends Error {
  constructor(public root: string) {
    super('the destination is an encrypted folder that is not unlocked');
    this.name = 'DestinationLocked';
  }
}
