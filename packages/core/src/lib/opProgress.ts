/**
 * opProgress — the one rule for "how far along is this queued operation".
 *
 * Both progress surfaces read it: the explorer's operations center
 * (PendingOpsTray → OperationsCenter) and the admin app's bottom-right tray.
 * Two copies of this rule are how one tray starts saying something the other
 * does not (filex lesson #119).
 *
 * Issue #27: a queued op counts SOURCES, so moving one large file — or one
 * folder of a thousand files — is "0 of 1" until the very end. Drawn as a
 * percentage that is a bar frozen at 0% that then vanishes, which the reporter
 * read as stuck. So:
 *
 *   - a running cross-storage transfer reports bytes (`bytes_done` /
 *     `bytes_total`), and so does an upload's commit (#144); when the total
 *     is known that is the percentage, and those bytes are what the speed
 *     and the time left are measured from (`opTransferBytes`,
 *     lib/transferRate);
 *   - bytes moving with no total yet, or a single source with nothing but a
 *     source count, has NO honest percentage: `null`, and the surface shows
 *     an indeterminate indicator instead of a fake 0%;
 *   - a single source whose storage driver counts the objects it works
 *     through (`objects_done` / `objects_total`: one folder on an object store
 *     is minutes of objects) draws those;
 *   - several sources still report per source, as before.
 */

export interface OpProgressLike {
  status: string;
  progress_total: number;
  progress_done: number;
  bytes_total?: number;
  bytes_done?: number;
  objects_total?: number;
  objects_done?: number;
  /** The queue kind (`copy`, `move`, `upload-commit`, …): only needed by
   *  `opTransferBytes`. */
  op_type?: string;
}

/**
 * The kinds whose `bytes_done` / `bytes_total` are bytes CARRIED, at a speed
 * worth saying: a transfer between two storages, and an upload's commit (the
 * staged file written into its storage, GitHub #144). An app job reports its
 * own done/total through the same fields in whatever unit it likes, and an
 * emptied trash counts bytes freed, so neither has a speed or a time left.
 */
const CARRYING_KINDS: ReadonlySet<string> = new Set(['copy', 'move', 'upload-commit']);

/**
 * A running op's carried bytes - what a surface measures a speed and a time
 * left from (lib/transferRate) - or null. `total` is 0 while the server is
 * still measuring the sources.
 */
export function opTransferBytes(op: OpProgressLike): { done: number; total: number } | null {
  if (op.status !== 'running' || !CARRYING_KINDS.has(op.op_type ?? '')) return null;
  const done = op.bytes_done ?? 0;
  const total = op.bytes_total ?? 0;
  return done > 0 || total > 0 ? { done, total } : null;
}

function clampPercent(n: number): number {
  return Math.max(0, Math.min(100, Math.round(n)));
}

/**
 * The objects ONE source is made of, when its storage driver counts them (a
 * folder job on one storage): "25 of 100 items" rather than a source count of
 * 0/1 — or null. ⚠ The one copy of this rule: #67 wrote it here, in the
 * explorer's PendingOpsTray and in the admin app's.
 */
export function opObjects(op: OpProgressLike): { done: number; total: number } | null {
  if (op.progress_total > 1) return null;
  const total = op.objects_total ?? 0;
  return total > 0 ? { done: op.objects_done ?? 0, total } : null;
}

/** 0–100, or `null` when there is no honest number to draw. */
export function opPercent(op: OpProgressLike): number | null {
  if (op.status === 'done') return 100;
  const bytesTotal = op.bytes_total ?? 0;
  const bytesDone = op.bytes_done ?? 0;
  if (bytesTotal > 0) return clampPercent((bytesDone / bytesTotal) * 100);
  if (bytesDone > 0) return null;
  if (op.progress_total <= 1) {
    const objects = opObjects(op);
    return objects ? clampPercent((objects.done / objects.total) * 100) : null;
  }
  return clampPercent((op.progress_done / op.progress_total) * 100);
}
