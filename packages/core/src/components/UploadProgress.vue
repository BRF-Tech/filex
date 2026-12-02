<script setup lang="ts">
/**
 * UploadProgress — renderless upload publisher (wiring:c3).
 *
 * Historically this drew its own floating bottom-right footer. Since the
 * unified operations center it renders NOTHING: it reconciles the host's
 * `jobs` list into the shared useOperations store, and the visible UI is
 * OperationsCenter's badge + panel. The original emit contract is kept —
 * cancel/dismiss (and the new retry) still bubble to the host, which owns
 * the actual upload machinery. Mount it exactly as before; just pass the
 * store via `center`.
 *
 * #144 - the upload commits its rows follow are held (lib/uploadOps), so
 * neither tray draws the same upload a second time as a queue row.
 */
import { onBeforeUnmount, watch } from 'vue';
import type { UploadJob } from '../composables/useUploadChunked';
import type { LocaleCode } from '../types/ExplorerConfig';
import type { OperationsStore, OperationStatus } from '../composables/useOperations';
import { useLocale } from '../composables/useLocale';
import { holdUploadOps, releaseUploadOps } from '../lib/uploadOps';

const props = defineProps<{
  jobs: UploadJob[];
  /** The row's words while the server writes a file (`upload.saving`); the
   *  rest of an upload's strings render in OperationsCenter. */
  locale: LocaleCode;
  center: OperationsStore;
}>();

const { t } = useLocale(() => props.locale);

/**
 * Every byte is in filex and the server is writing the file to its storage:
 * the commit, then the queue's transfer. ⚠ That is not "100%": on a slow
 * uplink it is minutes, and the row read "X MB / X MB" over a full bar, the
 * badge "100%", for all of it.
 */
function saving(status: UploadJob['status']): boolean {
  return status === 'committing' || status === 'transferring';
}

/**
 * The bytes the row counts. While the file is sent: the bytes sent. While it
 * is saved: the bytes the server has written into the storage, once it says
 * (GitHub #144: "Saving · 40% · 120 MB/s · ~2 min left") - and none before
 * that, so the row does not read "100 MB / 100 MB" over a stalled speed. The
 * `saving` phase gives the store's speed a new measurement: the browser's
 * upload speed is not the storage's.
 */
function bytesOf(j: UploadJob) {
  if (!saving(j.status)) {
    return {
      percent: j.totalBytes > 0 || j.status === 'done' ? j.percent : null,
      uploadedBytes: j.uploadedBytes,
      totalBytes: j.totalBytes,
      phase: null,
    };
  }
  const total = j.transferTotal ?? 0;
  if (total <= 0) return { percent: null, phase: 'saving' as const };
  const done = Math.min(total, Math.max(0, j.transferBytes ?? 0));
  return {
    percent: Math.min(100, Math.round((done / total) * 100)),
    uploadedBytes: done,
    totalBytes: total,
    phase: 'saving' as const,
  };
}

const emit = defineEmits<{
  (e: 'cancel', job: UploadJob): void;
  (e: 'dismiss', job: UploadJob): void;
  (e: 'retry', job: UploadJob): void;
}>();

function mapStatus(s: UploadJob['status']): OperationStatus {
  if (s === 'done') return 'done';
  if (s === 'error') return 'error';
  if (s === 'aborted') return 'aborted';
  // pending | initializing | uploading | committing | transferring — all of
  // them are still in flight as far as the tray is concerned.
  return 'running';
}

/**
 * The upload commits this component's rows have shown (lib/uploadOps). Kept
 * until it unmounts, not only while the row runs: the queue lists a finished
 * op for a moment after the upload row has said "done", and a row dismissed
 * early would otherwise come back as a queue row.
 */
const holder = {};
const shownOps = new Set<number>();
onBeforeUnmount(() => releaseUploadOps(holder));

watch(
  () => props.jobs,
  (jobs) => {
    for (const j of jobs) if (typeof j.opId === 'number') shownOps.add(j.opId);
    holdUploadOps(holder, shownOps);
    props.center.sync(
      'upload',
      jobs.map((j) => ({
        input: {
          id: j.id,
          kind: 'upload' as const,
          name: j.displayName ?? j.file.name,
          ...bytesOf(j),
          message: saving(j.status) ? t('upload.saving') : null,
          status: mapStatus(j.status),
          error: j.error ?? null,
          // Cancellable only while chunks are still moving: once the commit is
          // accepted the bytes are filex's and the ops worker owns the rest.
          cancellable: j.status === 'uploading' || j.status === 'initializing',
          retryable: j.status === 'error',
        },
        actions: {
          cancel: () => emit('cancel', j),
          dismiss: () => emit('dismiss', j),
          retry: () => emit('retry', j),
        },
      })),
    );
  },
  { immediate: true },
);
</script>

<template>
  <i v-if="false" />
</template>
