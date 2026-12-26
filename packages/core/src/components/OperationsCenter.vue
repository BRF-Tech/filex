<script setup lang="ts">
/**
 * OperationsCenter — the single visible surface for long-running work
 * (wiring:c3). Compact bottom-right badge (active count + aggregate
 * progress ring; hidden when idle) that expands into a panel: active
 * operations on top, session history below.
 *
 * Renders whatever the useOperations store aggregates — uploads, ops-queue
 * jobs, future convert/archive kinds — with one uniform row template.
 * Cancel / retry / dismiss route back through the store's action registry
 * to the owning publisher.
 *
 * A row that carries bytes says how fast they go and how long is left
 * (GitHub #144): "12.4 GB / 40 GB · 85 MB/s · ~6 min left", the average speed
 * and the time it has run on hover, and the badge the time left for all of it.
 * The numbers are the store's (`rateOf`, `totalEstimate`, lib/transferRate);
 * this file only says them. A clock ticks here while a row carries bytes, so
 * the time left counts down, and "stalled" appears, between two readings.
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import type { LocaleCode } from '../types/ExplorerConfig';
import type { Operation, OperationsStore } from '../composables/useOperations';
import { useLocale } from '../composables/useLocale';
import { createTicker, durationWordsOf, sayDuration, type RateEstimate } from '../lib/transferRate';

const props = defineProps<{
  center: OperationsStore;
  locale: LocaleCode;
  narrow?: boolean;
}>();

const { t, formatSize } = useLocale(() => props.locale);

const open = ref(false);
const rootEl = ref<HTMLElement | null>(null);

const active = computed(() => props.center.active.value);
const history = computed(() => props.center.history.value);
const hasError = computed(() => props.center.hasError.value);
const overall = computed(() => props.center.overallPercent.value);
const runningCount = computed(() => props.center.runningCount.value);

// #236 — the badge floats while something is active: a job running, one
// that just ended (its row lingers a few seconds, useOperations
// DONE_LINGER_MS) and a failure nobody has dismissed yet (error rows stay
// until dismissed or retried). Once the panel is open it stays up, showing
// the history, until the person closes it.
//
// After a page load it also floats for the jobs restored from the server
// that ended in the last minutes (useOperations `recent`, RECENT_WINDOW_MS),
// so a reload does not hide what just finished. They let go of it when they
// leave that window or when the person closes the panel on them. Older
// history never raises it. ⚠ `recent` is optional-chained, like
// `revealRequests`: a store written by hand may not carry it.
const recent = computed(() => props.center.recent?.value ?? []);
const visible = computed(() => active.value.length > 0 || recent.value.length > 0 || open.value);

watch(visible, (v) => {
  if (!v) open.value = false;
});

watch(open, (isOpen, wasOpen) => {
  if (wasOpen && !isOpen) props.center.acknowledgeRecent?.();
});

/** Only restored rows on show: the badge counts those and draws them ended. */
const recentOnly = computed(() => active.value.length === 0 && recent.value.length > 0);
const badgeCount = computed(() => (recentOnly.value ? recent.value.length : active.value.length));
const badgeError = computed(() => hasError.value || (recentOnly.value && recent.value.some((o) => o.status === 'error')));

// A job the person just started opens the panel on its row (useOperations
// `reveal`). ⚠ Optional-chained: a store written by hand for a test or an
// embed may not carry it, and a missing counter must not break the badge.
watch(
  () => props.center.revealRequests?.value ?? 0,
  (n, before) => {
    if (n > before) open.value = true;
  },
);

// ---- progress ring ----
const RING_R = 8.5;
const RING_C = 2 * Math.PI * RING_R;
const ringOffset = computed(() => {
  if (recentOnly.value) return 0; // ended: a full ring
  const p = overall.value;
  if (p === null) return RING_C * 0.72; // spinner arc
  return RING_C * (1 - Math.min(100, Math.max(0, p)) / 100);
});
const ringSpin = computed(() => overall.value === null && runningCount.value > 0);

const pctText = computed(() => {
  if (runningCount.value === 0 || overall.value === null) return '';
  return t('opc.percent', { n: overall.value });
});

const badgeAria = computed(() => t('opc.aria_badge', { n: badgeCount.value }));

// ---- speed and time left (#144) ----
/** One second of the clock the estimates are read on. */
const TICK_MS = 1000;
const tick = ref(0);
const ticker = createTicker(() => (tick.value += 1), TICK_MS);

/** A running row with a byte total: what has a speed and a time left. */
function measured(o: Operation): boolean {
  return o.status === 'running' && !o.queued && o.pauseState !== 'paused' && !o.cancelling && (o.totalBytes ?? 0) > 0;
}

const measuring = computed(() => active.value.some(measured));

watch(measuring, (on) => ticker.set(on), { immediate: true });

/** The catalogue keys this screen says a time with. */
const DURATION_KEYS = {
  seconds: 'opc.duration.seconds',
  minutes: 'opc.duration.minutes',
  hours: 'opc.duration.hours',
  hoursMinutes: 'opc.duration.hours_minutes',
};

/** A stretch of time in this screen's words (lib/transferRate `sayDuration`).
 *  ⚠ A function: the words are read when the time is said, in the language
 *  on screen then, not once at setup. */
function sayTime(seconds: number, opts: { nearest?: boolean } = {}): string {
  return sayDuration(seconds, durationWordsOf(t, DURATION_KEYS), opts);
}

/**
 * Where a row's bytes stand, now. ⚠ Optional-chained, like `revealRequests`:
 * a store written by hand (a test, an embed) may not measure speeds, and then
 * the row says its bytes and nothing more.
 */
function rateOf(o: Operation): RateEstimate | null {
  void tick.value;
  return measured(o) ? (props.center.rateOf?.(o.key) ?? null) : null;
}

function rateText(rate: number): string {
  return t('opc.rate', { size: formatSize(rate) });
}

/** "85 MB/s · ~6 min left", "calculating…" or "stalled" - never "0 B/s" or
 *  an endless time left. */
function paceParts(e: RateEstimate | null): string[] {
  if (!e) return [];
  if (e.state === 'estimating') return [t('opc.estimating')];
  if (e.state === 'stalled') return [t('opc.stalled')];
  const parts = e.rate !== null ? [rateText(e.rate)] : [];
  if (e.etaSeconds !== null && e.etaSeconds > 0) parts.push(t('opc.eta', { time: sayTime(e.etaSeconds) }));
  return parts;
}

/**
 * The bytes, the speed and the time left, as the parts of the row's line. An
 * upload being saved says its percentage instead of its sizes: the sizes are
 * the ones it just finished sending.
 */
function transferParts(o: Operation): string[] {
  if (!measured(o)) return [];
  const amount =
    o.phase === 'saving' && o.percent !== null
      ? t('opc.percent', { n: o.percent })
      : `${formatSize(o.uploadedBytes ?? 0)} / ${formatSize(o.totalBytes)}`;
  return [amount, ...paceParts(rateOf(o))];
}

/** The hover text: the average speed and how long the row has run. */
function paceTitle(o: Operation): string | undefined {
  const e = rateOf(o);
  if (!e) return undefined;
  const parts: string[] = [];
  if (e.averageRate !== null && e.averageRate > 0) parts.push(t('opc.average', { rate: rateText(e.averageRate) }));
  parts.push(t('opc.elapsed', { time: sayTime(e.elapsedMs / 1000, { nearest: true }) }));
  return parts.join(' · ');
}

/** "File 3 of 5" while a batch of files goes one after another (an upload's
 *  pick, or a whole dropped folder tree - lib/uploadBatch): the one going
 *  now, counted from the start of the batch. */
const batchText = computed(() => {
  const b = props.center.backlog?.value;
  const files = b?.files ?? 0;
  if (!b || files < 2) return '';
  return t('opc.batch', { n: Math.min(files, files - b.count), total: files });
});

/** The time left for everything running, and what still waits its turn. */
const totalEta = computed<string>(() => {
  void tick.value;
  if (!measuring.value) return '';
  const e = props.center.totalEstimate?.() ?? null;
  if (!e || e.state !== 'moving' || e.etaSeconds === null || e.etaSeconds <= 0) return '';
  return sayTime(e.etaSeconds);
});

const headLine = computed(() => {
  const parts: string[] = [];
  if (batchText.value) parts.push(batchText.value);
  if (totalEta.value) parts.push(t('opc.total_eta', { time: totalEta.value }));
  return parts.join(SEP);
});

// ---- row helpers ----
const KIND_ICONS: Record<Operation['kind'], string> = {
  sync: 'M4 10a8 8 0 0 1 14-4l2 3M20 4v5h-5M20 14a8 8 0 0 1-14 4l-2-3M4 20v-5h5',
  'drag-out': 'M12 4v12m-5-5 5 5 5-5M4 19h16',
  upload: 'M12 16V5M7 9.5 12 5l5 4.5M5 19h14',
  copy: 'M9 9h11v11H9zM5 15V4h11',
  move: 'M4 12h13M12 6l6 6-6 6',
  delete: 'M5 7h14M9 7V5h6v2M8 7l1 13h6l1-13',
  /* A folder given a new name, and one brought back from the trash. */
  rename: 'M4 20h4L18.5 9.5l-4-4L4 16zM13 7l4 4',
  restore: 'M9 14 4 9l5-5M4 9h10.5a5.5 5.5 0 0 1 0 11H11',
  /* A trash entry taken out for good: the bin, crossed. */
  purge: 'M5 7h14M9 7V5h6v2M8 7l1 13h6l1-13M10 11l4 5M14 11l-4 5',
  convert: 'M20 8A8 8 0 0 0 6 6L4 8M4 16a8 8 0 0 0 14 2l2-2M20 3v5h-5M4 21v-5h5',
  archive: 'M4 8V5h16v3zM5 8h14v12H5zM10 12h4',
  /* "Empty the trash" — the bin, with the lines of what is going. */
  trash: 'M5 7h14M9 7V5h6v2M8 7l1 13h6l1-13M10.5 11v5M13.5 11v5',
  /* "Repair thumbnails" (Admin → Tools): a picture, its frame and its hill. */
  thumbs: 'M4 5h16v14H4zM4 16l5-5 4 4 3-3 4 4M15 9.5h.01',
  /* Files coming in from another cloud (lib/actionIcons `import-cloud`). */
  import: 'M7.2 15.5a4.3 4.3 0 0 1-.4-8.5 5.6 5.6 0 0 1 10.8 1.3 3.7 3.7 0 0 1 .2 7.2M12 11v9.5M8.8 17.4l3.2 3.2 3.2-3.2',
  /* An app-plugin job — the puzzle piece its menu row wears (lib/actionIcons). */
  plugin:
    'M9.5 4.5a2 2 0 1 1 4 0h3a1.5 1.5 0 0 1 1.5 1.5v3a2 2 0 1 1 0 4v3a1.5 1.5 0 0 1-1.5 1.5h-3a2 2 0 1 1-4 0h-3A1.5 1.5 0 0 1 5 16v-3a2 2 0 1 1 0-4V6a1.5 1.5 0 0 1 1.5-1.5z',
  'archive-create': 'M4 8V5h16v3zM5 8h14v12H5zM10 12h4',
  'archive-extract': 'M4 8V5h16v3zM5 8h14v12H5zM10 12h4',
};

function kindLabel(o: Operation): string {
  return t(`opc.kind.${o.kind}`);
}

function rowTitle(o: Operation): string {
  return o.name || kindLabel(o);
}

/**
 * The words for an app job's output mode, or `''`. ⚠ Only the two WRITING
 * modes get a chip: `none` is the normal case for a job that reports rather
 * than produces (a probe, a notification), and labelling it "no output"
 * would put a badge on almost every row for no information.
 */
function outputModeLabel(o: Operation): string {
  if (o.outputMode === 'sibling') return t('plugin.output.sibling');
  if (o.outputMode === 'version') return t('plugin.output.version');
  return '';
}

function outputModeTitle(o: Operation): string {
  if (o.outputMode === 'sibling') return t('plugin.output.sibling_title');
  if (o.outputMode === 'version') return t('plugin.output.version_title');
  return '';
}

const SEP = ' · ';
const TRAILING_ELLIPSIS = /\s*(…|\.\.\.)$/;

function statusText(o: Operation): string {
  if (o.status === 'running') {
    if (o.pauseState === 'paused' || o.pauseState === 'pausing') return t(`opc.status.${o.pauseState}`);
    if (o.cancelling) return t('opc.cancelling');
    // Why it has not started, when the server says (#127: a scan of the
    // storage holds it back for a moment), in the reader's words already.
    if (o.queued) return o.waitText || t('opc.queued');
    const transfer = transferParts(o);
    // A plugin job says what it is doing in its own words (`job_progress`
    // message); that beats a bare count. An upload being saved says so, then
    // how far along the save is (#144) - its sentence's trailing "…" gives
    // way to the numbers that follow it.
    if (o.message) return transfer.length > 0 ? [o.message.replace(TRAILING_ELLIPSIS, ''), ...transfer].join(SEP) : o.message;
    if (transfer.length > 0) return transfer.join(SEP);
    if ((o.kind === 'archive-create' || o.kind === 'archive-extract') && o.percent !== null) {
      return t('opc.percent', { n: o.percent });
    }
    if (o.itemsTotal && o.itemsTotal > 0) {
      return t('opc.items', { done: o.itemsDone ?? 0, total: o.itemsTotal });
    }
    // ⚠ Not "0/1": one selected folder is one source until it ends, and a
    // count that cannot move reads as a job that died. It is running; the
    // moving indicator beside it says so. Whether a count is honest is
    // lib/opProgress's to decide (`percent === null`), not a second rule here.
    if (o.percent !== null && o.totalCount && o.totalCount > 1) {
      return `${o.doneCount ?? 0}/${o.totalCount}`;
    }
    return t('opc.status.running');
  }
  if (o.status === 'done') return o.message || t('opc.status.done');
  if (o.status === 'aborted') return t('opc.status.aborted');
  return o.error || t('opc.status.error');
}

/** A finished job that produced files can be opened from its row. */
function canOpen(o: Operation): boolean {
  return o.status === 'done' && o.outputs.length > 0;
}

function chipText(o: Operation): string {
  return t(`opc.status.${o.status === 'running' ? 'running' : o.status}`);
}

// ---- outside click + Escape ----
function onDocPointerDown(ev: MouseEvent) {
  if (!open.value) return;
  const el = rootEl.value;
  if (el && ev.target instanceof Node && !el.contains(ev.target)) open.value = false;
}
function onDocKeydown(ev: KeyboardEvent) {
  if (open.value && ev.key === 'Escape') open.value = false;
}
onMounted(() => {
  document.addEventListener('mousedown', onDocPointerDown);
  document.addEventListener('keydown', onDocKeydown);
});
onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocPointerDown);
  document.removeEventListener('keydown', onDocKeydown);
  ticker.stop();
});
</script>

<template>
  <div
    v-if="visible"
    ref="rootEl"
    class="fe-opc"
    :class="{ 'fe-opc--narrow': narrow, 'fe-opc--open': open }"
  >
    <transition name="fe-opc-pop">
      <section v-if="open" class="fe-opc__panel" role="dialog" :aria-label="t('opc.title')">
        <header class="fe-opc__head">
          <strong>{{ t('opc.title') }}</strong>
          <span v-if="headLine" class="fe-opc__total" data-testid="opc-total">{{ headLine }}</span>
          <button
            type="button"
            class="fe-opc__x"
            :aria-label="t('opc.close')"
            @click="open = false"
          >×</button>
        </header>
        <div class="fe-opc__body">
          <div v-if="active.length > 0" class="fe-opc__section" aria-live="polite">
            <h3 class="fe-opc__section-title">{{ t('opc.active') }}</h3>
            <ul class="fe-opc__list">
              <li
                v-for="o in active"
                :key="o.key"
                class="fe-opc__item"
                :class="`is-${o.status}`"
              >
                <svg
                  class="fe-opc__kicon"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  stroke-width="1.8"
                  stroke-linecap="round"
                  stroke-linejoin="round"
                  aria-hidden="true"
                  focusable="false"
                >
                  <path :d="KIND_ICONS[o.kind]" />
                </svg>
                <div class="fe-opc__mid">
                  <div class="fe-opc__name" :title="rowTitle(o)">{{ rowTitle(o) }}</div>
                  <div class="fe-opc__sub">
                    <span class="fe-opc__kind">{{ kindLabel(o) }}</span>
                    <template v-if="outputModeLabel(o)">
                      <span class="fe-opc__dot" aria-hidden="true">·</span>
                      <span class="fe-opc__outmode" :title="outputModeTitle(o)" data-testid="opc-output-mode">
                        {{ outputModeLabel(o) }}
                      </span>
                    </template>
                    <span class="fe-opc__dot" aria-hidden="true">·</span>
                    <span class="fe-opc__state" :title="paceTitle(o)">{{ statusText(o) }}</span>
                  </div>
                  <!-- Why a job on hold does not go on by itself. -->
                  <div
                    v-if="o.pauseState === 'paused' && o.message"
                    class="fe-opc__sub fe-opc__sub--err"
                    data-testid="opc-on-hold"
                  >
                    {{ o.message }}
                  </div>
                  <!-- An administrator's second line (lib/errorWords): the raw
                       words behind the sentence above. Nobody else gets them. -->
                  <div
                    v-if="o.status === 'error' && o.errorDetail"
                    class="fe-opc__sub fe-opc__sub--detail"
                    data-testid="opc-error-detail"
                  >
                    {{ o.errorDetail }}
                  </div>
                  <div
                    v-if="o.status === 'running' && o.percent !== null"
                    class="fe-opc__bar"
                    role="progressbar"
                    :aria-valuenow="o.percent"
                    aria-valuemin="0"
                    aria-valuemax="100"
                  >
                    <div class="fe-opc__bar-fill" :style="{ width: o.percent + '%' }" />
                  </div>
                </div>
                <span
                  v-if="o.status === 'running' && o.percent === null && !o.queued && o.pauseState !== 'paused'"
                  class="fe-opc__spin"
                  aria-hidden="true"
                />
                <div class="fe-opc__acts">
                  <button
                    v-if="o.status === 'running' && (o.resumable || o.pausable)"
                    type="button"
                    class="fe-opc__act"
                    data-testid="opc-pause"
                    @click="center.togglePause(o.key)"
                  >{{ t(o.resumable ? 'opc.resume' : 'opc.pause') }}</button>
                  <button
                    v-if="o.status === 'running' && o.cancellable"
                    type="button"
                    class="fe-opc__act"
                    @click="center.cancel(o.key)"
                  >{{ t('opc.cancel') }}</button>
                  <button
                    v-if="canOpen(o)"
                    type="button"
                    class="fe-opc__act"
                    data-testid="opc-open"
                    @click="center.open(o.key)"
                  >{{ t('opc.open') }}</button>
                  <button
                    v-if="o.status !== 'running' && o.retryable"
                    type="button"
                    class="fe-opc__act fe-opc__act--retry"
                    @click="center.retry(o.key)"
                  >{{ t('opc.retry') }}</button>
                  <button
                    v-if="o.status !== 'running'"
                    type="button"
                    class="fe-opc__x"
                    :aria-label="t('opc.dismiss')"
                    @click="center.dismiss(o.key)"
                  >×</button>
                </div>
              </li>
            </ul>
          </div>

          <div v-if="history.length > 0" class="fe-opc__section">
            <h3 class="fe-opc__section-title">
              {{ t('opc.history') }}
              <button type="button" class="fe-opc__act" @click="center.clearHistory()">
                {{ t('opc.clear') }}
              </button>
            </h3>
            <ul class="fe-opc__list fe-opc__list--history">
              <li
                v-for="o in history"
                :key="'h-' + o.key"
                class="fe-opc__item fe-opc__item--history"
                :class="`is-${o.status}`"
              >
                <svg
                  class="fe-opc__kicon"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  stroke-width="1.8"
                  stroke-linecap="round"
                  stroke-linejoin="round"
                  aria-hidden="true"
                  focusable="false"
                >
                  <path :d="KIND_ICONS[o.kind]" />
                </svg>
                <div class="fe-opc__mid">
                  <div class="fe-opc__name" :title="rowTitle(o)">{{ rowTitle(o) }}</div>
                  <!-- ⚠ The history row keeps the chip: in `version` mode
                       "Open" lands on the file the job started from, and
                       without these words that reads as "it did nothing". -->
                  <div v-if="outputModeLabel(o)" class="fe-opc__sub">
                    <span class="fe-opc__outmode" :title="outputModeTitle(o)" data-testid="opc-output-mode">
                      {{ outputModeLabel(o) }}
                    </span>
                  </div>
                  <div v-if="o.status === 'error' && o.error" class="fe-opc__sub fe-opc__sub--err">
                    {{ o.error }}
                  </div>
                  <!-- An administrator's second line: the raw words behind the
                       sentence (lib/errorWords). Nobody else is given them. -->
                  <div
                    v-if="o.status === 'error' && o.errorDetail"
                    class="fe-opc__sub fe-opc__sub--detail"
                    data-testid="opc-error-detail"
                  >
                    {{ o.errorDetail }}
                  </div>
                </div>
                <button
                  v-if="canOpen(o)"
                  type="button"
                  class="fe-opc__act"
                  @click="center.open(o.key)"
                >{{ t('opc.open') }}</button>
                <button v-if="o.retryable && o.key.startsWith('ops:')" type="button" class="fe-opc__act" @click="center.retry(o.key)">
                  {{ t('opc.retry') }}
                </button>
                <span class="fe-opc__chip" :class="`is-${o.status}`">{{ chipText(o) }}</span>
              </li>
            </ul>
          </div>

          <p v-if="active.length === 0 && history.length === 0" class="fe-opc__empty">
            {{ t('opc.empty') }}
          </p>
        </div>
      </section>
    </transition>

    <button
      type="button"
      class="fe-opc__badge"
      :class="{ 'is-error': badgeError }"
      :aria-expanded="open"
      :aria-label="badgeAria"
      @click="open = !open"
    >
      <svg
        class="fe-opc__ring"
        :class="{ 'fe-opc__ring--spin': ringSpin }"
        viewBox="0 0 22 22"
        aria-hidden="true"
        focusable="false"
      >
        <circle class="fe-opc__ring-track" cx="11" cy="11" :r="RING_R" fill="none" stroke-width="2.5" />
        <circle
          class="fe-opc__ring-fill"
          cx="11"
          cy="11"
          :r="RING_R"
          fill="none"
          stroke-width="2.5"
          stroke-linecap="round"
          :stroke-dasharray="RING_C"
          :stroke-dashoffset="ringOffset"
          transform="rotate(-90 11 11)"
        />
      </svg>
      <span class="fe-opc__count" data-testid="opc-count">{{ badgeCount }}</span>
      <span v-if="pctText" class="fe-opc__pct">{{ pctText }}</span>
      <span v-if="totalEta" class="fe-opc__eta" data-testid="opc-badge-eta">{{ t('opc.eta', { time: totalEta }) }}</span>
    </button>
  </div>
</template>
