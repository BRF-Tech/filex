/**
 * plaintextRow - a file that lies in an encrypted folder and is NOT encrypted.
 *
 * Written there over a file protocol by an earlier filex, put on the storage past
 * filex, or brought back from the trash, it is readable on the server while it
 * looks like the files beside it. The server says which ones they are:
 * `plaintext: true` on the row, from the file's first bytes (backend
 * handlers/e2e_rows.go plaintextAmong). Nothing here guesses it from a name.
 *
 * One reader, as lib/unavailable is: the badge of every view and the line in
 * the details panel take their words from here.
 */
import type { FileNode } from '../types/FileNode';

/** What `plaintextWordsFor` needs from the caller's locale. */
export interface PlaintextWordsHost {
  t: (key: string, vars?: Record<string, string | number>) => string;
}

/** The words for such a file. */
export interface PlaintextWords {
  /** The badge's visible text. */
  badge: string;
  /** What it means and what to do about it. */
  why: string;
}

/** The words for a file that should be encrypted and is not, or `null`. */
export function plaintextWordsFor(
  node: Pick<FileNode, 'plaintext' | 'type'> | null | undefined,
  host: PlaintextWordsHost,
): PlaintextWords | null {
  if (!node || node.type === 'dir' || node.plaintext !== true) return null;
  return { badge: host.t('plaintext.badge'), why: host.t('plaintext.why') };
}
