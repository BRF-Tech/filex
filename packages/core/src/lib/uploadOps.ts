/**
 * uploadOps - the server's upload commits that an upload row on this page is
 * already showing (GitHub #144, task #384).
 *
 * A staged upload ends in an op of the queue (`upload-commit`): the server
 * writes the staged file into its storage. The upload's own row in the
 * operations center follows that op (useUploadChunked `waitForOp`) and says
 * "Saving · 40% · 120 MB/s · ~2 min left", so the queue's row for the same op
 * was the same upload said a second time - as "App", the kind the center had
 * no glyph for - and the admin panel's tray called it "Copying".
 *
 * One rule for both trays (the explorer's PendingOpsTray and the admin
 * panel's): an upload commit an upload row holds is not drawn as a queue row.
 * One that nothing on the page holds - another tab's upload, the desktop
 * app's, an uploader key's - is drawn, and says what it is with the upload
 * row's own word, `upload.saving` (`savingVerb`).
 *
 * Who holds: UploadProgress, for every upload it has shown with an op id,
 * until it unmounts. When the explorer is left while the server still writes,
 * nothing holds the op any more and the admin panel's tray takes the row over.
 */
import { shallowReactive } from 'vue';

/** The queue kind of a staged upload's commit (backend ops.OpUploadCommit). */
export const UPLOAD_COMMIT = 'upload-commit';

/** The op ids each holder shows, by holder. Reactive: a tray that reads
 *  `opShownByUpload` redraws when a holder takes or lets go of an op. */
const holders = shallowReactive(new Map<object, ReadonlySet<number>>());

/** `holder` shows these upload commits (it replaces what it held before). */
export function holdUploadOps(holder: object, ids: Iterable<number | null | undefined>): void {
  const held = new Set<number>();
  for (const id of ids) if (typeof id === 'number' && Number.isFinite(id) && id > 0) held.add(id);
  const before = holders.get(holder);
  // ⚠ Unchanged, untouched: the upload row reports every chunk, and each
  // write here re-runs every tray's sync (and its speed readings).
  if (before ? sameIds(before, held) : held.size === 0) return;
  if (held.size === 0) holders.delete(holder);
  else holders.set(holder, held);
}

function sameIds(a: ReadonlySet<number>, b: ReadonlySet<number>): boolean {
  if (a.size !== b.size) return false;
  for (const id of a) if (!b.has(id)) return false;
  return true;
}

/** `holder` shows none any more (it unmounted). */
export function releaseUploadOps(holder: object): void {
  holders.delete(holder);
}

/** The op is a staged upload's commit. */
export function isUploadCommit(op: { op_type?: string | null }): boolean {
  return op.op_type === UPLOAD_COMMIT;
}

/** The op is an upload commit an upload row on this page already shows: no
 *  queue row of its own, in either tray. */
export function opShownByUpload(op: { id: number; op_type?: string | null }): boolean {
  if (!isUploadCommit(op)) return false;
  for (const held of holders.values()) if (held.has(op.id)) return true;
  return false;
}

/** "Saving to the storage" - the upload row's word for the server's write,
 *  without the sentence's trailing "…", for a tray that names a row by what
 *  it does ("Copying", "Moving"). `say` is the reader's catalogue. */
export function savingVerb(say: (key: string) => string): string {
  return say('upload.saving').replace(/\s*(…|\.\.\.)$/, '');
}
