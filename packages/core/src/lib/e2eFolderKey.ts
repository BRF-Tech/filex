/**
 * Opening an end-to-end encrypted folder: its key file read, a password tried
 * on it, the keys that come out. ONE way, for every surface that opens one -
 * the explorer's panes and the page of a single document
 * (composables/useE2eDocument). What a surface does with the keys (its ring,
 * its offers, a vault's engine) is its own.
 *
 * The password is checked here, against the key file. It is sent nowhere.
 */
import {
  E2E_MARKER_NAME,
  decryptFileAny,
  hasMagic,
  markerHasNames,
  parseMarkerDetailed,
  rekeyPending,
  unlockNameKey,
  unlockPrevious,
  unlockWithPasswordDetailed,
  type E2eMarker,
} from './e2ecrypto';
import type { E2eNameKey } from './e2enames';
import { wireJoinPath } from '../composables/useE2eNames';

/** Why a folder was not opened. */
export type FolderKeyProblem =
  /** The key file cannot be read, or is not one. */
  | 'marker_missing'
  /** It asks for a feature this build does not know (`features`). */
  | 'unsupported'
  | 'wrong'
  /** The password is right and the key file is damaged. */
  | 'damaged'
  /** The names are encrypted and their key does not open. */
  | 'names';

export interface FolderKeyRefusal {
  problem: FolderKeyProblem;
  features?: string[];
}

export interface FolderKeys {
  fmk: CryptoKey;
  /** The key of the folder's names, where they are encrypted. */
  names: E2eNameKey | null;
  /** The key before, while the folder is re-keyed. */
  previous: CryptoKey | null;
}

export interface FolderKeySource {
  fetchBlob(path: string, opts?: { fresh?: boolean }): Promise<{ blob: Blob; url: string }>;
}

/** The key file of the encrypted folder at `root` (a wire path). */
export async function readFolderMarker(api: FolderKeySource, root: string): Promise<{ marker: E2eMarker } | FolderKeyRefusal> {
  let text = '';
  try {
    const { blob, url } = await api.fetchBlob(wireJoinPath(root, E2E_MARKER_NAME), { fresh: true });
    URL.revokeObjectURL(url);
    text = await blob.text();
  } catch {
    return { problem: 'marker_missing' };
  }
  const parsed = parseMarkerDetailed(text);
  if (!parsed) return { problem: 'marker_missing' };
  // A feature this build does not know is refused by name, not opened:
  // opening it is how an older client writes plaintext into a folder that
  // promised otherwise.
  if (parsed.unsupported.length > 0) return { problem: 'unsupported', features: parsed.unsupported };
  return { marker: parsed.marker };
}

/** The folder key, by password. */
export async function folderKeyByPassword(marker: E2eMarker, password: string): Promise<{ fmk: CryptoKey } | FolderKeyRefusal> {
  const opened = await unlockWithPasswordDetailed(marker, password);
  if ('error' in opened) return { problem: opened.error === 'damaged' ? 'damaged' : 'wrong' };
  return { fmk: opened.fmk };
}

/**
 * Every key the folder key opens (not a vault's: its engine takes the folder
 * key itself). Null when one that the key file promises does not open: the
 * folder would show and write garbage, so it is not opened at all.
 */
export async function folderKeysOf(marker: E2eMarker, fmk: CryptoKey): Promise<FolderKeys | null> {
  let names: E2eNameKey | null = null;
  if (markerHasNames(marker)) {
    names = await unlockNameKey(marker, fmk);
    if (!names) return null;
  }
  // Mid re-key, the files not re-wrapped yet are under the previous key,
  // which the key file seals under the new one.
  let previous: CryptoKey | null = null;
  if (rekeyPending(marker)) {
    previous = await unlockPrevious(marker, fmk);
    if (!previous) return null;
  }
  return { fmk, names, previous };
}

/**
 * Whether `now`, the key file as it is, is for another folder key than `fmk`,
 * which this page took from `held`. A password that was only changed is not:
 * the page goes on. Where it cannot be told, yes - the password is asked again,
 * and no file is written that nobody else can read.
 */
export async function folderKeyChanged(held: E2eMarker | null, now: E2eMarker, fmk: CryptoKey): Promise<boolean> {
  if (markerHasNames(now)) return (await unlockNameKey(now, fmk)) === null;
  if (rekeyPending(now) && (await unlockPrevious(now, fmk))) return false;
  if (held && held.salt === now.salt && held.verify === now.verify) return false;
  // The recovery slot holds the folder key itself: only a new key, or a new
  // recovery key, writes it again.
  return !(held?.rk && now.rk && JSON.stringify(held.rk) === JSON.stringify(now.rk));
}

/** What a lock screen says for a refusal. */
export function folderKeyProblemText(
  t: (key: string, vars?: Record<string, string | number>) => string,
  r: FolderKeyRefusal,
): string {
  switch (r.problem) {
    case 'unsupported':
      return t('e2e.unlock.unsupported', { features: (r.features ?? []).join(', ') });
    case 'wrong':
      return t('e2e.unlock.wrong');
    case 'damaged':
      return t('e2e.unlock.damaged');
    case 'names':
      return t('e2e.names.key_failed');
    default:
      return t('e2e.unlock.marker_missing');
  }
}

/**
 * A file of the folder, decrypted into a `blob:` address for filex's own
 * viewers. Null for a file that is not encrypted (something wrote it past the
 * browser): the caller shows what the server holds. A wrong key or damaged
 * data throws E2eDecryptError.
 */
export async function decryptedCopyUrl(
  api: { fetchArrayBuffer(path: string, opts?: { fresh?: boolean }): Promise<ArrayBuffer> },
  keys: Pick<FolderKeys, 'fmk' | 'previous'>,
  path: string,
  mime: string,
): Promise<string | null> {
  // Never the browser's copy of a minute ago: the file may have been saved here.
  const buf = await api.fetchArrayBuffer(path, { fresh: true });
  if (!hasMagic(buf)) return null;
  const plain = await decryptFileAny(keys.fmk, keys.previous, buf);
  return URL.createObjectURL(new Blob([plain], { type: mime }));
}
