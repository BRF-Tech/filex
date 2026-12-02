/**
 * uploadBatch - the files of one pick, or of one dropped folder tree, that
 * have not started yet (GitHub #144, task #384).
 *
 * The explorer sends files one after another, and a file's row appears in the
 * operations center only when it starts. What still waits is told to the
 * center as a backlog, so its total time left counts those bytes too and its
 * head can say "File 3 of 5".
 *
 * ⚠ A dropped folder tree is one batch, not one per folder. It is uploaded
 * folder by folder (lib/dropUpload `uploadDroppedTree`), each folder through
 * its own `uploadFiles` call, and each call used to count only its own files:
 * a tree of 40 files in 4 folders read "File 3 of 10" and started over at
 * "File 1 of 10" three times, its time left blind to the 30 files in the other
 * folders. The tree's batch is made once from every file in it, and each
 * folder's call takes its files off that batch.
 */

export interface UploadBatch {
  /** The files that have not started, in the order they will go. */
  readonly files: File[];
  /** How many files the batch was made of. */
  readonly of: number;
}

export interface UploadBacklog {
  /** Files not started yet. */
  count: number;
  /** Their bytes. */
  bytes: number;
  /** Files in every running batch, started or not ("of 5"). */
  files: number;
}

export function createUploadBatch(files: readonly File[]): UploadBatch {
  return { files: [...files], of: files.length };
}

/** The file has started - or will never start (its folder could not be made,
 *  the upload stopped): it no longer waits. Taking one twice is harmless. */
export function takeFromBatch(batch: UploadBatch, file: File | null | undefined): void {
  if (!file) return;
  const i = batch.files.indexOf(file);
  if (i !== -1) batch.files.splice(i, 1);
}

/** What every running batch still holds, for the operations center
 *  (useOperations `setBacklog`). */
export function backlogOf(batches: Iterable<UploadBatch>): UploadBacklog {
  let count = 0;
  let bytes = 0;
  let files = 0;
  for (const b of batches) {
    count += b.files.length;
    files += b.of;
    for (const f of b.files) bytes += f.size;
  }
  return { count, bytes, files };
}
