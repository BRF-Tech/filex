/**
 * notSaved - a file filex received and did not get onto the storage.
 *
 * An upload is answered once its last byte arrives; the write to the storage
 * follows, and can fail or be cancelled. The file then lists and opens like any
 * other, from the server's staging area, while the storage - and a backup taken
 * of it - does not have it. The server says which files they are:
 * `transfer_state: 'failed'` on the row (docs/UPLOADS.md). `'staged'`, one on
 * its way, is no fault and gets no words.
 *
 * One reader, as lib/plaintextRow is: the badge of every view and the line in
 * the details panel take their words from here.
 */
import type { FileNode } from '../types/FileNode';

/** What `notSavedWordsFor` needs from the caller's locale. */
export interface NotSavedWordsHost {
  t: (key: string, vars?: Record<string, string | number>) => string;
}

/** The words for such a file. */
export interface NotSavedWords {
  /** The badge's visible text. */
  badge: string;
  /** What it means and what to do about it. */
  why: string;
}

/** The words for a file that did not reach the storage, or `null`. */
export function notSavedWordsFor(
  node: Pick<FileNode, 'transfer_state' | 'type'> | null | undefined,
  host: NotSavedWordsHost,
): NotSavedWords | null {
  if (!node || node.type === 'dir' || node.transfer_state !== 'failed') return null;
  return { badge: host.t('notSaved.badge'), why: host.t('notSaved.why') };
}
