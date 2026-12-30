<script setup lang="ts">
/**
 * PendingOpsTray — bottom-right consolidated progress tracker.
 *
 * Mounted at the AdminLayout level (visible everywhere in the SPA). One
 * card per op:
 *   [copy] 12 / 50 files · 24%   [×]
 *
 * Done ops fade out after 3s; failed ops show red + a Retry button and
 * stick until dismissed. The store handles all the polling logic — this
 * component is purely presentational.
 *
 * Initial mount kicks off polling; if the backend doesn't expose a list
 * endpoint the tray simply stays hidden.
 *
 * A transfer says how fast it goes and how long is left (GitHub #144), with
 * the same rule as the explorer's operations center: core lib/transferRate
 * measures, core lib/opProgress `opTransferBytes` says which bytes count.
 *
 * A staged upload's commit (`upload-commit`) that the explorer's upload row
 * already shows is not a row here (core lib/uploadOps, the explorer tray's
 * rule too); one nothing shows says "Saving to the storage", the upload row's
 * word read from the explorer's catalogue - it fell through to "Copying".
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { useI18n } from 'vue-i18n';
import { Archive, CloudDownload, Copy, Image as ImageIcon, Move, PenLine, Trash2, Undo2, Upload, RotateCcw, X, AlertTriangle, Check } from 'lucide-vue-next';

import {
  createRateBook,
  createTicker,
  durationWordsOf,
  isUploadCommit,
  opObjects,
  opPercent,
  opShownByUpload,
  opTransferBytes,
  savingVerb,
  sayDuration,
  translate,
  type RateEstimate,
} from '@brftech/filex-core';
import { usePendingOpsStore } from '@/stores/pendingOps';
import { formatBytes } from '@/lib/format';
import type { PendingOp } from '@/api/ops';
import Spinner from '@/components/ui/Spinner.vue';

const { t, locale } = useI18n();
const store = usePendingOpsStore();

onMounted(() => {
  store.start();
});

onBeforeUnmount(() => {
  store.stop();
  ticker.stop();
});

// ---- speed and time left (#144) ----
/** Each poll's byte counts, measured (core lib/transferRate). */
const rates = createRateBook();
const TICK_MS = 1000;
/** A second of the clock: the time left counts down, and "stalled" appears,
 *  between two polls. */
const tick = ref(0);
const ticker = createTicker(() => (tick.value += 1), TICK_MS);

/** The rows this tray draws: every op but an upload commit the explorer's
 *  upload row already shows (core lib/uploadOps). */
const shownItems = computed(() => store.items.filter((it) => !opShownByUpload(it.op)));

/** The counts of every transfer, as one value that changes when one moves. */
const readings = computed(() =>
  shownItems.value
    .map((it) => {
      const bytes = opTransferBytes(it.op);
      return bytes ? `${it.op.id}:${bytes.done}:${bytes.total}` : '';
    })
    .filter(Boolean)
    .join(','),
);

watch(
  readings,
  () => {
    const kept: string[] = [];
    for (const it of shownItems.value) {
      const bytes = opTransferBytes(it.op);
      if (!bytes) continue;
      kept.push(String(it.op.id));
      rates.push(String(it.op.id), 'transfer', bytes.done);
    }
    rates.keep(kept);
    ticker.set(kept.length > 0);
  },
  { immediate: true },
);

/** The catalogue keys this screen says a time with. */
const DURATION_KEYS = {
  seconds: 'pendingOps.duration.seconds',
  minutes: 'pendingOps.duration.minutes',
  hours: 'pendingOps.duration.hours',
  hoursMinutes: 'pendingOps.duration.hoursMinutes',
};

/** A stretch of time in this screen's words (lib/transferRate `sayDuration`).
 *  ⚠ A function: the words are read when the time is said, in the language
 *  on screen then, not once at setup. */
function sayTime(seconds: number, opts: { nearest?: boolean } = {}): string {
  return sayDuration(seconds, durationWordsOf((key, vars) => t(key, vars), DURATION_KEYS), opts);
}

function rateOf(op: PendingOp): RateEstimate | null {
  void tick.value;
  const bytes = opTransferBytes(op);
  return bytes && bytes.total > 0 ? rates.estimate(String(op.id), bytes.total) : null;
}

function rateText(rate: number): string {
  return t('pendingOps.rate', { size: formatBytes(rate, locale.value) });
}

/** " · 85 MB/s · ~6 min left", " · calculating…" or " · stalled", or ''. */
function paceSuffix(op: PendingOp): string {
  const e = rateOf(op);
  if (!e) return '';
  if (e.state === 'estimating') return ` · ${t('pendingOps.estimating')}`;
  if (e.state === 'stalled') return ` · ${t('pendingOps.stalled')}`;
  const parts = e.rate !== null ? [rateText(e.rate)] : [];
  if (e.etaSeconds !== null && e.etaSeconds > 0) parts.push(t('pendingOps.eta', { time: sayTime(e.etaSeconds) }));
  return parts.map((p) => ` · ${p}`).join('');
}

/** The hover text: the average speed and how long it has run. */
function paceTitle(op: PendingOp): string | undefined {
  const e = rateOf(op);
  if (!e) return undefined;
  const parts: string[] = [];
  if (e.averageRate !== null && e.averageRate > 0) parts.push(t('pendingOps.average', { rate: rateText(e.averageRate) }));
  parts.push(t('pendingOps.elapsed', { time: sayTime(e.elapsedMs / 1000, { nearest: true }) }));
  return parts.join(' · ');
}

const visibleItems = computed(() => shownItems.value.slice().reverse());

function iconFor(opType: string) {
  if (isUploadCommit({ op_type: opType })) return Upload;
  if (opType === 'archive-create' || opType === 'archive-extract') return Archive;
  if (opType === 'move') return Move;
  if (opType === 'rename' || opType === 'rename-batch') return PenLine;
  if (opType === 'restore') return Undo2;
  if (opType === 'delete' || opType === 'trash-empty' || opType === 'purge') return Trash2;
  if (opType === 'thumb-repair') return ImageIcon;
  if (opType === 'import') return CloudDownload;
  return Copy;
}

function verbFor(opType: string): string {
  // An upload being saved: the explorer's own word for it, from its
  // catalogue (one source), not a second sentence here.
  if (isUploadCommit({ op_type: opType })) return savingVerb((key) => translate(locale.value, key));
  switch (opType) {
    case 'archive-create':
      return t('pendingOps.verb.archiveCreate');
    case 'archive-extract':
      return t('pendingOps.verb.archiveExtract');
    case 'move':
      return t('pendingOps.verb.move');
    // A folder rename and a restore from the trash are jobs of the queue too;
    // falling through to "Copying" named them as something they are not.
    case 'rename':
    case 'rename-batch':
      return t('pendingOps.verb.rename');
    case 'restore':
      return t('pendingOps.verb.restore');
    case 'rewind':
      return t('pendingOps.verb.rewind');
    case 'rewind-preview':
      return t('pendingOps.verb.rewindPreview');
    case 'purge':
      return t('pendingOps.verb.purge');
    case 'delete':
      return t('pendingOps.verb.delete');
    case 'trash-empty':
      return t('pendingOps.verb.trash');
    case 'thumb-repair':
      return t('pendingOps.verb.thumbs');
    case 'import':
      return t('pendingOps.verb.import');
    case 'copy':
    default:
      return t('pendingOps.verb.copy');
  }
}

/* issue #27 — the shared rule (core lib/opProgress): bytes when a transfer
 * reports them, `null` (indeterminate bar, no percentage) when there is no
 * honest number, per-source otherwise. */
function percentFor(op: PendingOp): number | null {
  return opPercent(op);
}

function progressLine(op: PendingOp): string {
  // Why a queued job has not started, when the server says (#127): the same
  // sentence the explorer's operations centre shows, in the reader's words.
  if (op.status === 'pending' && op.wait_text) return op.wait_text;
  const bytesDone = op.bytes_done ?? 0;
  const bytesTotal = op.bytes_total ?? 0;
  if (bytesTotal > 0) {
    return (
      t('pendingOps.progressBytes', {
        done: formatBytes(bytesDone, locale.value),
        total: formatBytes(bytesTotal, locale.value),
        percent: percentFor(op) ?? 0,
      }) + paceSuffix(op)
    );
  }
  if (bytesDone > 0) {
    return t('pendingOps.progressBytesOpen', { done: formatBytes(bytesDone, locale.value) });
  }
  const percent = percentFor(op);
  if ((op.op_type === 'archive-create' || op.op_type === 'archive-extract') && percent !== null) {
    return t('pendingOps.progressPercent', { percent });
  }
  // One source (a folder) whose objects the server counts: "25 of 100 items"
  // rather than "0 / 1 files" (core lib/opProgress — the one copy of the rule).
  const objects = opObjects(op);
  if (objects && percent !== null) {
    return t('pendingOps.progressItems', { done: objects.done, total: objects.total, percent });
  }
  if (percent === null) return t('pendingOps.working');
  return t('pendingOps.progress', { done: op.progress_done, total: op.progress_total, percent });
}

function isTerminal(status: string): boolean {
  return status === 'done' || status === 'error' || status === 'cancelled';
}
</script>

<template>
  <div
    v-if="shownItems.length > 0"
    class="pointer-events-none fixed inset-x-0 bottom-0 z-40 flex justify-end p-4 sm:p-6"
    aria-live="polite"
  >
    <div class="pointer-events-auto flex w-full max-w-sm flex-col gap-2">
      <transition-group
        name="tray"
        tag="div"
        class="flex flex-col gap-2"
      >
        <div
          v-for="item in visibleItems"
          :key="item.op.id"
          class="rounded-lg border bg-white shadow-lg dark:bg-zinc-900"
          :class="
            item.op.status === 'error'
              ? 'border-rose-300 dark:border-rose-700'
              : item.op.status === 'done'
                ? 'border-emerald-300 dark:border-emerald-700'
                : 'border-zinc-200 dark:border-zinc-700'
          "
        >
          <div class="flex items-start gap-3 px-3 py-2">
            <span
              class="mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-full"
              :class="
                item.op.status === 'error'
                  ? 'bg-rose-100 text-rose-600 dark:bg-rose-900/40 dark:text-rose-300'
                  : item.op.status === 'done'
                    ? 'bg-emerald-100 text-emerald-600 dark:bg-emerald-900/40 dark:text-emerald-300'
                    : 'bg-brand-100 text-brand-600 dark:bg-brand-900/40 dark:text-brand-300'
              "
            >
              <AlertTriangle v-if="item.op.status === 'error'" class="h-4 w-4" />
              <Check v-else-if="item.op.status === 'done'" class="h-4 w-4" />
              <component v-else :is="iconFor(item.op.op_type)" class="h-4 w-4" />
            </span>

            <div class="min-w-0 flex-1">
              <div class="flex items-center gap-2">
                <span class="text-sm font-medium text-zinc-900 dark:text-zinc-100 truncate">
                  {{ verbFor(item.op.op_type) }}
                </span>
                <Spinner
                  v-if="!isTerminal(item.op.status)"
                  size="xs"
                  class="text-brand-500"
                  :label="t('common.loading')"
                />
              </div>
              <p
                class="mt-0.5 text-xs text-zinc-600 dark:text-zinc-400"
                :title="item.op.status === 'error' ? undefined : paceTitle(item.op)"
              >
                <template v-if="item.op.status === 'error'">
                  {{ item.op.error_message || t('pendingOps.failed') }}
                </template>
                <template v-else>
                  {{ progressLine(item.op) }}
                </template>
              </p>
              <div
                v-if="!isTerminal(item.op.status)"
                class="mt-1.5 h-1 w-full overflow-hidden rounded-full bg-zinc-200 dark:bg-zinc-800"
                aria-hidden="true"
              >
                <span
                  v-if="percentFor(item.op) !== null"
                  class="block h-full bg-brand-500 transition-all duration-200"
                  :style="{ width: `${percentFor(item.op)}%` }"
                />
                <span
                  v-else
                  class="fx-tray-indeterminate block h-full w-1/3 bg-brand-500"
                  data-testid="tray-indeterminate"
                />
              </div>
            </div>

            <div class="flex shrink-0 items-center gap-1">
              <button
                v-if="item.op.status === 'error'"
                type="button"
                class="rounded p-1 text-zinc-500 hover:bg-zinc-100 hover:text-zinc-900 dark:text-zinc-400 dark:hover:bg-zinc-800 dark:hover:text-zinc-100"
                :title="t('pendingOps.retry')"
                :aria-label="t('pendingOps.retry')"
                @click="store.retry(item.op.id)"
              >
                <RotateCcw class="h-3.5 w-3.5" />
              </button>
              <button
                v-if="isTerminal(item.op.status) || item.op.cancellable"
                type="button"
                class="rounded p-1 text-zinc-500 hover:bg-zinc-100 hover:text-zinc-900 dark:text-zinc-400 dark:hover:bg-zinc-800 dark:hover:text-zinc-100"
                :title="isTerminal(item.op.status) ? t('pendingOps.dismiss') : t('pendingOps.cancel')"
                :aria-label="isTerminal(item.op.status) ? t('pendingOps.dismiss') : t('pendingOps.cancel')"
                @click="
                  isTerminal(item.op.status) ? store.dismiss(item.op.id) : store.cancel(item.op.id)
                "
              >
                <X class="h-3.5 w-3.5" />
              </button>
            </div>
          </div>
        </div>
      </transition-group>
    </div>
  </div>
</template>

<style scoped>
/* issue #27 — no honest percentage: a sliding segment, not a bar frozen at 0%. */
.fx-tray-indeterminate {
  animation: fx-tray-slide 1.2s ease-in-out infinite;
}
@keyframes fx-tray-slide {
  /* ⚠ RTL: the sweep runs the way the line reads (--filex-dir-x, core base.css). */
  0% { transform: translateX(calc(-100% * var(--filex-dir-x, 1))); }
  100% { transform: translateX(calc(300% * var(--filex-dir-x, 1))); }
}
@media (prefers-reduced-motion: reduce) {
  .fx-tray-indeterminate { animation: none; width: 100%; opacity: 0.45; }
}
.tray-enter-active,
.tray-leave-active {
  transition: all 200ms ease;
}
.tray-enter-from,
.tray-leave-to {
  opacity: 0;
  transform: translateY(8px);
}
</style>
