/**
 * usePendingOps — track async copy/move/delete operations.
 *
 * Backend POST /files/{copy,move,delete} returns `{op}` immediately
 * (status='pending') and the actual S3 work runs in a worker. The
 * client polls `/files/ops` every 2s while there's anything still
 * pending or running so the user gets live feedback ("3/5 copied").
 *
 * Polling is reference-counted: callers `register(op)` after starting a
 * new op; an interval ticks while the registered set has any non-
 * terminal entries. Terminal ops (done/error) stay in the local cache
 * for `RETAIN_MS` so the UI can flash a final state before they fade
 * out, then a sweep removes them.
 */

import { computed, ref, onBeforeUnmount } from 'vue';
import type { ExplorerConfig } from '../types/ExplorerConfig';
import type { SurfaceOpenRequest } from '../types/Plugins';
import type { FileApi } from './useFileApi';
import { isOpenRequest } from '../lib/surfaceOpen';

/**
 * The queue kinds this package knows by name. A server may emit others (an
 * app-plugin job is `plugin-action` on the wire and `plugin` here); anything
 * unknown is carried through verbatim rather than being read as a delete.
 */
export type PendingOpType = 'copy' | 'move' | 'delete' | 'plugin' | 'trash-empty' | (string & {});

/** One produced file of a finished plugin job, as an adapter-qualified path. */
export interface PendingOpOutput {
  path: string;
}

export interface PendingOp {
  id: number;
  op_type: PendingOpType;
  /**
   * What the server lets THIS caller do with the row (#236), decided in Go
   * per caller: a cross-storage transfer (`transfer`), and whether Pause,
   * Resume and Retry are offered to them. An administrator sees other
   * people's jobs and may not steer them, so none of these is worked out
   * here from the row's kind or storages. Absent (an older server): false.
   */
  transfer?: boolean;
  can_pause?: boolean;
  can_resume?: boolean;
  can_retry?: boolean;
  /** `cancelled` — somebody stopped it (POST /ops/{id}/cancel). */
  status: 'pending' | 'paused' | 'pausing' | 'running' | 'cancelling' | 'done' | 'error' | 'cancelled';
  progress_total: number;
  progress_done: number;
  /** Running cross-storage transfer's bytes (issue #27); absent otherwise. */
  bytes_total?: number;
  bytes_done?: number;
  /** Objects a running same-storage copy/move/delete has found and finished
   *  inside its sources (the storage driver's count); absent otherwise. */
  objects_total?: number;
  objects_done?: number;
  target_path: string | null;
  source_dir: string | null;
  source_count: number;
  error_message: string | null;
  /** A failed APP job, classified by the server (lib/errorWords `jobFailure`
   *  says it); absent on copy/move/delete rows and on an older server. */
  error_code?: string;
  /** The engine a job needed and the server lacks (`error_code: engine_missing`). */
  error_engine?: string;
  /** The server's sentence for the failure, in the reader's language
   *  (backend ops/errcode.go): what lib/errorWords `opFailure` shows. */
  error_text?: string;
  cancellable: boolean;
  started_at: string | null;
  finished_at: string | null;
  created_at: string | null;
  /* App-plugin jobs (`op_type: "plugin-action"` on the wire) — absent on
   * copy/move/delete rows. See docs/APP-PLUGINS-API.md → Ops rows. */
  plugin?: string;
  action?: string;
  /** The action's label in the caller's locale — the tray's row title. */
  label?: string;
  /** The last `job_progress` message. */
  message?: string;
  /** Where a trash job (restore, permanent delete, "empty the trash") stands,
   *  said by the server in the reader's language (0.54, findings A4/A15):
   *  what the explorer says when the job ends. Absent on other rows. */
  summary?: string;
  /** Why a queued row has not started yet, said by the server in the
   *  reader's language (0.57.5, #127): a scan of its storage holds the job
   *  back for a moment (`wait_reason: "storage_scan"`). Shown instead of a
   *  bare "Queued"; absent when the row simply waits its turn in the queue. */
  wait_text?: string;
  /** Files the job committed, once finished. */
  outputs?: PendingOpOutput[];
  /**
   * Where the FINISHED job sends the person who queued it: one of its outputs
   * and the app's own screen to start there (the job result's `surface.open`,
   * docs/APP-PLUGINS-API.md → Ops rows). Absent while it runs, after it
   * failed, and on every row whose app asked for nothing.
   *
   * ⚠ Followed only by the screen that queued the job (PluginPageView, the
   * explorer's own registered jobs): an administrator's list carries other
   * people's rows too, and their jobs must not move this person's screen.
   */
  open?: SurfaceOpenRequest;
}

const POLL_MS = 2000;
/**
 * The pace while every job left is paused: nothing moves until somebody
 * resumes one, so the list is read this rarely instead of every POLL_MS
 * forever (#236). A job queued or steered here, or the window coming back
 * into focus, reads it at once and returns to POLL_MS.
 */
const PAUSED_POLL_MS = 30_000;
const RETAIN_MS = 8000;

/** A row that has not ended: queued, running, stopping, pausing or paused. */
function unfinished(op: Pick<PendingOp, 'status'>): boolean {
  return op.status === 'paused' || op.status === 'pausing' || op.status === 'pending' || op.status === 'running' || op.status === 'cancelling';
}

/**
 * normalizeOp maps the backend ops row (`{kind,total,done,failed,error,dest,
 * status:'ok'|'failed'|'partial'|…}`) onto the PendingOp contract the tray
 * renders (`{op_type,progress_total,progress_done,error_message,status:'done'|
 * 'error'|…}`). Without this the tray showed "undefined/undefined" for a
 * running op (progress_* were undefined) and never treated an 'ok'/'failed'
 * row as terminal. Tolerant of an already-normalized shape (idempotent).
 */
export function normalizeOp(raw: Record<string, unknown>): PendingOp {
  const num = (...vals: unknown[]): number => {
    for (const v of vals) if (typeof v === 'number') return v;
    return 0;
  };
  const str = (...vals: unknown[]): string | null => {
    for (const v of vals) if (typeof v === 'string' && v !== '') return v;
    return null;
  };
  const rawStatus = String(raw.status ?? 'pending');
  // ⚠ `cancelled` is an ending of its own. It used to fall through to
  // 'pending', so a job somebody cancelled sat in the operations centre as
  // "Queued" for as long as the list still carried the row.
  const status: PendingOp['status'] =
    rawStatus === 'ok' || rawStatus === 'done'
      ? 'done'
      : rawStatus === 'failed' || rawStatus === 'partial' || rawStatus === 'error'
        ? 'error'
        : rawStatus === 'cancelled'
          ? 'cancelled'
          : rawStatus === 'cancelling'
            ? 'cancelling'
            : rawStatus === 'running' || rawStatus === 'paused' || rawStatus === 'pausing'
              ? rawStatus
              : 'pending';
  const sources = Array.isArray(raw.sources) ? raw.sources : [];
  // ⚠ Unknown kinds pass through. This used to fold everything that was not
  // copy/move into `delete`, which drew a bin beside a plugin job and read
  // "Deleted (1)" when it finished. `plugin-action` (the wire name) becomes
  // `plugin`; a row with no kind at all is the one case still read as delete
  // (the legacy delete endpoint's rows carried none).
  const opType = str(raw.op_type, raw.kind) ?? 'delete';
  const outputs = Array.isArray(raw.outputs)
    ? (raw.outputs as unknown[])
        .map((o) => (o && typeof o === 'object' ? str((o as { path?: unknown }).path) : null))
        .filter((p): p is string => p !== null)
        .map((path) => ({ path }))
    : undefined;
  // Only a request the client can act on, and only the fields the contract
  // has (path, action, view - lib/surfaceOpen), never whatever else rode along.
  let open: SurfaceOpenRequest | undefined;
  if (isOpenRequest(raw.open)) {
    const action = str(raw.open.action);
    const view = str(raw.open.view);
    open = { path: raw.open.path, ...(action ? { action } : {}), ...(view ? { view } : {}) };
  }
  return {
    id: num(raw.id),
    transfer: raw.transfer === true,
    can_pause: raw.can_pause === true,
    can_resume: raw.can_resume === true,
    can_retry: raw.can_retry === true,
    op_type: opType === 'plugin-action' ? 'plugin' : opType,
    status,
    progress_total: num(raw.progress_total, raw.total, sources.length),
    progress_done: num(raw.progress_done, raw.done),
    bytes_total: num(raw.bytes_total),
    bytes_done: num(raw.bytes_done),
    objects_total: num(raw.objects_total),
    objects_done: num(raw.objects_done),
    target_path: str(raw.target_path, raw.dest),
    source_dir: str(raw.source_dir),
    source_count: num(raw.source_count, sources.length),
    error_message: str(raw.error_message, raw.error),
    error_code: str(raw.error_code) ?? undefined,
    error_engine: str(raw.error_engine) ?? undefined,
    error_text: str(raw.error_text) ?? undefined,
    cancellable: raw.cancellable === true,
    started_at: str(raw.started_at),
    finished_at: str(raw.finished_at),
    created_at: str(raw.created_at),
    plugin: str(raw.plugin) ?? undefined,
    action: str(raw.action) ?? undefined,
    label: str(raw.label) ?? undefined,
    message: str(raw.message) ?? undefined,
    summary: str(raw.summary) ?? undefined,
    wait_text: str(raw.wait_text) ?? undefined,
    outputs,
    ...(open ? { open } : {}),
  };
}

export interface UsePendingOpsOptions {
  /**
   * Called once a job THIS instance registered (`register`) flips into a
   * terminal state (done|error|cancelled).
   *
   * ⚠ Only those. The list also carries other people's running jobs (an
   * administrator sees every account's, #58), and they end too: an admin's
   * explorer said "Renamed" and "3 items restored", and read its listing
   * again, for every colleague's rename and restore (#61).
   */
  onSettled?: (op: PendingOp) => void;
}

export function usePendingOps(
  config: ExplorerConfig,
  api: FileApi,
  opts: UsePendingOpsOptions = {},
) {
  void config; // kept for future per-instance config knobs
  const ops = ref<PendingOp[]>([]);
  const recent = ref<PendingOp[]>([]);
  const announced = new Set<number>();
  /** The jobs registered here, still to be announced when they end. */
  const mine = new Set<number>();
  const settledAt = new Map<number, number>();
  // First poll after mount returns the server's recent-history window
  // (last 5 min of done/error rows). They are marked announced silently —
  // none was registered here (`mine`), so no toast fires twice on F5 — and
  // restored only to history.
  let firstPollDone = false;

  const hasActive = computed(() => ops.value.some(unfinished));

  let timer: ReturnType<typeof setInterval> | undefined;
  /** The interval `timer` runs at: POLL_MS, or PAUSED_POLL_MS. */
  let pace = 0;

  function schedule(ms: number) {
    if (timer && pace === ms) return;
    if (timer) clearInterval(timer);
    pace = ms;
    timer = setInterval(() => {
      void poll();
    }, ms);
  }

  /** Read the list now and keep reading it every POLL_MS - also out of the
   *  slow pace a list of paused jobs is read at. */
  function startPolling() {
    if (!api.endpoints.opsList) return;
    if (timer && pace === POLL_MS) return;
    schedule(POLL_MS);
    // Kick a poll right away.
    void poll();
  }

  function stopPolling() {
    if (timer) {
      clearInterval(timer);
      timer = undefined;
    }
    pace = 0;
  }

  /** Back to the window: a job resumed elsewhere shows now, not in 30 s. */
  function onFocus() {
    if (timer && pace === PAUSED_POLL_MS) startPolling();
  }
  if (typeof window !== 'undefined') window.addEventListener('focus', onFocus);

  async function poll(): Promise<void> {
    if (!api.endpoints.opsList) return;
    try {
      // ⚠ `lang=`: an app job's label and result are said in the reader's
      // language when the list is READ (backend wasmplugin/jobtext.go) — the
      // language on this screen, not the account's (an embed's config.locale).
      const res = await api.jsonFetch<{ ops: Record<string, unknown>[] }>(api.withScreenLang(api.endpoints.opsList));
      const incoming = (res.ops || []).map(normalizeOp);

      for (const op of incoming) {
        if ((op.status === 'done' || op.status === 'error' || op.status === 'cancelled') && !announced.has(op.id)) {
          announced.add(op.id);
          settledAt.set(op.id, Date.now());
          // Only a job this tab queued is announced — on the first look too:
          // one that ended before it would otherwise go unsaid. (What the
          // first look finds from before a reload was never registered here.)
          if (mine.delete(op.id)) opts.onSettled?.(op);
        }
      }

      // Filter incoming: pending/running always; settled only if user
      // is currently seeing them in the local tray.
      const localIds = new Set(ops.value.map((o) => o.id));
      if (!firstPollDone) {
        recent.value = incoming.filter((op) => !localIds.has(op.id) &&
          ['done', 'error', 'cancelled'].includes(op.status)).slice(0, 50);
      }
      const visibleIncoming = incoming.filter((op) => {
        if (unfinished(op)) return true;
        if (!firstPollDone) return false;
        return localIds.has(op.id);
      });

      const visibleIds = new Set(visibleIncoming.map((o) => o.id));
      const local = ops.value.filter((o) => !visibleIds.has(o.id));
      const merged = [...visibleIncoming, ...local];

      firstPollDone = true;

      // Sweep: drop terminal ops past RETAIN_MS.
      const now = Date.now();
      const after = merged.filter((o) => {
        if (unfinished(o)) return true;
        const at = settledAt.get(o.id);
        return at !== undefined && now - at < RETAIN_MS;
      });
      ops.value = after;

      if (!hasActive.value && after.length === 0) {
        stopPolling();
      } else if (timer) {
        // Only paused jobs left (no ending one still on show): slow down.
        schedule(after.length > 0 && after.every((o) => o.status === 'paused') ? PAUSED_POLL_MS : POLL_MS);
      }
    } catch (err) {
      // eslint-disable-next-line no-console
      console.warn('[usePendingOps] poll failed:', err);
    }
  }

  function register(raw: PendingOp | Record<string, unknown>): void {
    const op = normalizeOp(raw as Record<string, unknown>);
    if (!announced.has(op.id)) mine.add(op.id);
    const exists = ops.value.some((o) => o.id === op.id);
    if (!exists) {
      ops.value = [op, ...ops.value];
    }
    startPolling();
  }

  async function control(id: number, action: 'pause' | 'resume' | 'retry') {
    const base = api.endpoints.opsList;
    if (!base) throw new Error('opsList endpoint not configured');
    const url = base.replace(/\/?(?=[?#]|$)/, `/${id}/${action}`);
    const res = await api.jsonFetch<{ op: Record<string, unknown> }>(api.withScreenLang(url), { method: 'POST' });
    const op = normalizeOp(res.op);
    if (action === 'retry') {
      announced.delete(id);
      settledAt.delete(id);
      mine.add(id);
      recent.value = recent.value.filter((o) => o.id !== id);
    }
    ops.value = [op, ...ops.value.filter((o) => o.id !== id)];
    startPolling();
  }

  function dismiss(id: number): void {
    ops.value = ops.value.filter((o) => o.id !== id);
    settledAt.delete(id);
  }

  onBeforeUnmount(() => {
    stopPolling();
    if (typeof window !== 'undefined') window.removeEventListener('focus', onFocus);
  });

  return {
    ops,
    recent,
    control,
    hasActive,
    register,
    dismiss,
    poll,
    startPolling,
    stopPolling,
  };
}
