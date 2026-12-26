<script setup lang="ts">
/**
 * PendingOpsTray — renderless ops-queue publisher (wiring:c3).
 *
 * Historically a bottom-left toast list for queued copy/move/delete. Since
 * the unified operations center it renders NOTHING: it reconciles the
 * usePendingOps rows into the shared useOperations store; OperationsCenter
 * draws them. Terminal-state lingering ("done" flash → history) and sticky
 * errors are handled by the store — note usePendingOps sweeps terminal rows
 * after its RETAIN window, which the store treats as "move to history"
 * (errors stay pinned until the user dismisses them).
 *
 * Replays use the stored server row, never the truncated source preview.
 *
 * #144 - a staged upload's commit (`upload-commit`) that an upload row on
 * this page follows is that row's, not a second row here (lib/uploadOps, the
 * rule the admin panel's tray keeps too). One nothing here follows - another
 * tab's upload, the desktop app's - is drawn as an upload being saved, with
 * the upload row's words, never as "App".
 */
import { watch } from 'vue';
import type { LocaleCode } from '../types/ExplorerConfig';
import type { PendingOp } from '../composables/usePendingOps';
import type { OperationKind, OperationsStore, OperationStatus } from '../composables/useOperations';
import { opObjects, opPercent, opTransferBytes } from '../lib/opProgress';
import { opFailure } from '../lib/errorWords';
import { isUploadCommit, opShownByUpload } from '../lib/uploadOps';
import { useLocale } from '../composables/useLocale';

const props = defineProps<{
  ops: PendingOp[];
  recent?: PendingOp[];
  /** Kept for mount compatibility — strings now render in OperationsCenter. */
  locale: LocaleCode;
  center: OperationsStore;
  /**
   * An app-plugin job's output mode, as the host resolves it (the explorer
   * reads the cached actions list). ⚠ A resolver rather than a field on the
   * row: the ops endpoint does not carry it, so only a caller that holds the
   * actions list can answer — and one that does not simply draws no chip.
   */
  outputModeOf?: (op: PendingOp) => string | undefined;
  /** May the viewer administer this instance? Then a failure's raw words are
   *  shown as a second line (lib/errorWords); nobody else ever sees them. */
  callerAdmin?: boolean;
}>();

const { t } = useLocale(() => props.locale);

/** A failed op, said — lib/errorWords `opFailure`, the same call the
 *  explorer's toast makes. */
function failureOf(op: PendingOp) {
  return opFailure(op, t, { callerAdmin: props.callerAdmin === true });
}

const emit = defineEmits<{
  (e: 'dismiss', id: number): void;
  /** A plugin job's Cancel — the explorer posts `opsCancel`. */
  (e: 'cancel', id: number): void;
  (e: 'control', id: number, action: 'pause' | 'resume' | 'retry'): void;
  /** "Open" on a finished job: reveal this output path in the listing. */
  (e: 'open', id: number, path: string): void;
}>();

function mapStatus(op: PendingOp): OperationStatus {
  if (op.status === 'done') return 'done';
  if (op.status === 'cancelled') return 'aborted';
  if (op.status === 'error') return 'error';
  return 'running'; // pending | running
}

const DRAWN_KINDS: ReadonlySet<string> = new Set([
  'copy', 'move', 'delete', 'rename', 'restore', 'purge', 'plugin', 'archive-create', 'archive-extract', 'import',
]);

/** A queue kind the center can draw. Anything it has no glyph for is shown as
 *  a generic job (`plugin`), never folded into delete. */
function mapKind(op: PendingOp): OperationKind {
  if (isUploadCommit(op)) return 'upload';
  if (op.op_type === 'trash-empty') return 'trash';
  if (op.op_type === 'thumb-repair') return 'thumbs';
  if (op.op_type === 'rename-batch') return 'rename';
  return (DRAWN_KINDS.has(op.op_type) ? op.op_type : 'plugin') as OperationKind;
}

function isPluginJob(op: PendingOp): boolean {
  return op.op_type === 'plugin';
}

/** Who may stop a row: a plugin job's starter (the server answers anyone
 *  else 403), and an "empty the trash" — which only an administrator
 *  starts — for an administrator. */
function mayCancel(op: PendingOp): boolean {
  if (op.transfer) return op.cancellable;
  if (op.status !== 'pending' && op.status !== 'running') return false;
  if (op.op_type === 'archive-create' || op.op_type === 'archive-extract' || op.op_type === 'import') return op.cancellable;
  if (isPluginJob(op)) return true;
  return (op.op_type === 'trash-empty' || op.op_type === 'thumb-repair') && props.callerAdmin === true;
}

/* issue #27 — bytes when a cross-storage transfer reports them, no fake 0%
 * otherwise; the rule is shared with the admin tray (lib/opProgress). */
const percentOf = (op: PendingOp): number | null => opPercent(op);
/**
 * The row's title. A trash empty names no file: its kind is its title. A
 * restore or a permanent delete names trash entries by id — no destination,
 * no source folder — so it says how many it works on; it read its bare kind
 * ("Restore") before.
 */
function nameOf(op: PendingOp): string {
  if (op.op_type === 'trash-empty' || op.op_type === 'thumb-repair') return '';
  // Many names at once: how many, not the first of them.
  if (op.op_type === 'rename-batch') return t('opc.rename_items', { n: op.progress_total || op.source_count });
  const named = op.label || op.target_path || op.source_dir || '';
  if (named) return named;
  if (op.op_type === 'restore' || op.op_type === 'purge') {
    return t('opc.trash_items', { n: op.progress_total || op.source_count });
  }
  return '';
}

/** When a row that has ended ended, by the server's clock (`finished_at`):
 *  what tells a job restored on page open that ended a moment ago (#236,
 *  useOperations RECENT_WINDOW_MS) from an old one. */
function settledOf(op: PendingOp): { settledAt?: number } {
  if (!op.finished_at || mapStatus(op) === 'running') return {};
  const at = Date.parse(op.finished_at);
  return Number.isFinite(at) ? { settledAt: at } : {};
}

/** "25 of 100 items" for one source whose objects the server counts. */
function itemsOf(op: PendingOp): { itemsDone?: number; itemsTotal?: number } {
  const objects = opObjects(op);
  return objects ? { itemsDone: objects.done, itemsTotal: objects.total } : {};
}

/** A transfer's bytes: what the row's speed and time left are measured from
 *  (#144, lib/opProgress `opTransferBytes`). An app job's own units are not. */
function bytesOf(op: PendingOp): { uploadedBytes?: number; totalBytes?: number } {
  const bytes = opTransferBytes(op);
  return bytes ? { uploadedBytes: bytes.done, totalBytes: bytes.total } : {};
}

/** An upload commit nothing here follows, while it runs: an upload being
 *  saved, in the upload row's words and with its measurement (#144). */
function savingOf(op: PendingOp): { phase?: 'saving'; message?: string } {
  if (!isUploadCommit(op) || op.status !== 'running') return {};
  return { phase: 'saving', message: t('upload.saving') };
}

function publish(op: PendingOp): Parameters<OperationsStore['restore']>[1][number] {
  return {
    input: {
      id: op.id,
      kind: mapKind(op),
      name: nameOf(op),
      percent: percentOf(op),
      status: mapStatus(op),
      error: op.status === 'error' ? failureOf(op).text : null,
      errorDetail: op.status === 'error' ? (failureOf(op).detail ?? null) : null,
      queued: op.status === 'pending',
      waitText: op.status === 'pending' ? (op.wait_text ?? null) : null,
      cancelling: op.status === 'cancelling',
      doneCount: op.progress_done,
      totalCount: op.progress_total,
      ...itemsOf(op),
      ...bytesOf(op),
      cancellable: mayCancel(op),
      // #236 — what this caller may do is the server's answer for them
      // (`can_retry`, `can_pause`, `can_resume`), never worked out here: an
      // administrator sees other people's transfers and may not steer them.
      retryable: op.can_retry === true,
      pausable: op.can_pause === true,
      resumable: op.can_resume === true,
      pauseState: op.status === 'paused' || op.status === 'pausing' ? op.status : undefined,
      // Why a job on hold does not go on by itself (the server says it).
      message: (op.status === 'paused' ? op.error_text : null) ?? op.message ?? null,
      ...savingOf(op),
      outputs: (op.outputs ?? []).map((o) => o.path),
      outputMode: (isPluginJob(op) ? props.outputModeOf?.(op) : undefined) ?? null,
      ...settledOf(op),
    },
    actions: {
      cancel: () => emit('cancel', op.id),
      togglePause: () => emit('control', op.id, op.can_resume ? 'resume' : 'pause'),
      retry: () => emit('control', op.id, 'retry'),
      dismiss: () => emit('dismiss', op.id),
      open: (path: string) => emit('open', op.id, path),
    },
  };
}

watch(
  () => props.ops.filter((op) => !opShownByUpload(op)),
  (ops) => props.center.sync('ops', ops.map(publish)),
  { immediate: true },
);
watch(
  () => props.recent,
  (ops) => { if (ops?.length) props.center.restore('ops', ops.filter((op) => !opShownByUpload(op)).map(publish)); },
  { immediate: true },
);
</script>

<template>
  <i v-if="false" />
</template>
