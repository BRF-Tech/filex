<script setup lang="ts">
/**
 * Rewind, steps 2 and 3: what a preview found, which files go back, and - once
 * started - how far it is and how each file ended.
 *
 * ⚠ Every number and every reason here is the server's. After each change the
 * rewind is read again instead of being counted on the page: the preview may
 * hold a hundred thousand files and the page holds fifty of them.
 */
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import { useI18n } from 'vue-i18n';
import { Download, Pencil, Play, RefreshCcw, RotateCw, Square } from 'lucide-vue-next';
import { DataTable, personName, type ContextAction, type DataColumn } from '@brftech/filex-core';

import {
  NEVER,
  RewindApi,
  SUGGESTED,
  type Rewind,
  type RewindItem,
  type RewindNewFiles,
  type RewindResult,
  type RewindStatus,
} from '@/api/rewind';
import { extractError } from '@/api/client';
import { formatBytes, formatNumber } from '@/lib/format';
import { formatInZone } from '@/lib/zonedTime';
import { usePendingOpsStore } from '@/stores/pendingOps';
import Badge from '@/components/ui/Badge.vue';
import Button from '@/components/ui/Button.vue';
import Input from '@/components/ui/Input.vue';
import Modal from '@/components/ui/Modal.vue';
import Select from '@/components/ui/Select.vue';
import Spinner from '@/components/ui/Spinner.vue';
import { RESULT_TONE, STATE_TONE, STATUSES, STATUS_TONE, placeOf } from './words';

const props = defineProps<{ id: number; zone: string }>();
const emit = defineEmits<{
  /** Back to step 1 with this preview's answers. */
  (e: 'change', r: Rewind): void;
  /** Another preview with the same answers was made. */
  (e: 'created', id: number, old: Rewind): void;
  (e: 'state', r: Rewind): void;
}>();

const { t, locale } = useI18n();
const tray = usePendingOpsStore();

const PAGE = 50;
const POLL_MS = 1500;
/** A preview may be started for a day (the server refuses it after). */
const FRESH_MS = 24 * 3_600_000;

const n = (v: number) => formatNumber(v, locale.value);
const say = (at: string) => formatInZone(at, locale.value, props.zone);

/* ── the rewind itself ─────────────────────────────────────────────────── */
const rewind = ref<Rewind | null>(null);
const error = ref('');
const actionError = ref('');
let alive = true;
let asked = 0;
let timer: ReturnType<typeof setTimeout> | undefined;

function take(r: Rewind) {
  const before = rewind.value;
  rewind.value = r;
  if (before?.state !== r.state) {
    emit('state', r);
    if (r.op_id && r.state === 'running') tray.track(r.op_id);
  }
  if (r.state !== 'preparing' && (before?.state !== r.state || moved(before, r))) loadItems(true);
}
function moved(a: Rewind, b: Rewind): boolean {
  return a.progress?.done !== b.progress?.done || a.progress?.failed !== b.progress?.failed || a.progress?.skipped !== b.progress?.skipped;
}

async function read() {
  const mine = ++asked;
  clearTimeout(timer);
  let wait = 0;
  try {
    const got = await RewindApi.get(props.id);
    if (mine !== asked || !alive) return;
    error.value = '';
    take(got);
    if (got.state === 'preparing' || got.state === 'running') wait = POLL_MS;
  } catch (e: unknown) {
    if (mine !== asked || !alive) return;
    error.value = extractError(e, t('errors.loadFailed'));
    // The server restarting must not end the watch on a running rewind.
    if (rewind.value?.state === 'preparing' || rewind.value?.state === 'running') wait = POLL_MS * 4;
  }
  if (wait) timer = setTimeout(read, wait);
}
onBeforeUnmount(() => {
  alive = false;
  clearTimeout(timer);
  clearTimeout(typing);
});

const editable = computed(() => rewind.value?.state === 'ready');
const started = computed(() => !!rewind.value?.started_at);
const past = computed(() => ['done', 'stopped'].includes(rewind.value?.state ?? '') || (started.value && rewind.value?.state === 'failed'));

/* ── its files ─────────────────────────────────────────────────────────── */
const items = ref<RewindItem[]>([]);
const itemsLoading = ref(false);
const itemsError = ref('');
const status = ref<RewindStatus | ''>('');
const picks = ref<'' | 'yes' | 'no'>('');
const result = ref<RewindResult | ''>('');
const search = ref('');
const q = ref('');
/** The cursor each page began with; the last one may be a page not read yet. */
const cursors = ref<Array<string | undefined>>([undefined]);
const page = ref(1);
let listAsked = 0;
let typing: ReturnType<typeof setTimeout> | undefined;

async function loadItems(quiet = false) {
  const mine = ++listAsked;
  if (!quiet) itemsLoading.value = true;
  try {
    const got = await RewindApi.items(props.id, {
      tz: props.zone,
      status: status.value || undefined,
      q: q.value || undefined,
      selected: started.value || !picks.value ? undefined : picks.value === 'yes',
      result: started.value && result.value ? result.value : undefined,
      cursor: cursors.value[page.value - 1],
      limit: PAGE,
    });
    if (mine !== listAsked || !alive) return;
    items.value = got.items ?? [];
    cursors.value = got.next_cursor ? [...cursors.value.slice(0, page.value), got.next_cursor] : cursors.value.slice(0, page.value);
    itemsError.value = '';
  } catch (e: unknown) {
    if (mine !== listAsked || !alive) return;
    itemsError.value = extractError(e, t('errors.loadFailed'));
  } finally {
    if (mine === listAsked) itemsLoading.value = false;
  }
}
function first() {
  page.value = 1;
  cursors.value = [undefined];
  if (rewind.value && rewind.value.state !== 'preparing') loadItems();
}
function go(p: number) {
  page.value = p;
  loadItems();
}
watch([status, picks, result, q], first);
watch(search, (v) => {
  clearTimeout(typing);
  typing = setTimeout(() => (q.value = v.trim()), 300);
});
// What was being picked over is no longer the question once it runs.
watch(started, () => {
  status.value = '';
  picks.value = '';
  result.value = '';
});

watch(
  () => props.id,
  () => {
    asked++;
    listAsked++;
    rewind.value = null;
    items.value = [];
    status.value = picks.value = result.value = '';
    search.value = q.value = '';
    page.value = 1;
    cursors.value = [undefined];
    actionError.value = '';
    read();
  },
  { immediate: true },
);
// The reasons and the results are sentences the server wrote for this reader.
watch([locale, () => props.zone], () => {
  read();
  if (rewind.value && rewind.value.state !== 'preparing') loadItems(true);
});

/* ── ticking ───────────────────────────────────────────────────────────── */
const busy = ref(false);
let line: Promise<unknown> = Promise.resolve();
let waiting = 0;

/** One change of the selection. They go one after another, in the order they
 *  were made, and the numbers are read again after the last. */
function change(run: () => Promise<unknown>) {
  waiting++;
  busy.value = true;
  actionError.value = '';
  line = line.then(async () => {
    try {
      await run();
    } catch (e: unknown) {
      actionError.value = extractError(e, t('errors.generic'));
    }
    if (--waiting) return;
    await Promise.all([read(), loadItems(true)]);
    busy.value = waiting > 0;
  });
  return line;
}
const canTick = (i: RewindItem) => !NEVER.includes(i.status);
function tick(i: RewindItem) {
  // Shown at once: somebody going down the list must not wait for each answer.
  const selected = !i.selected;
  i.selected = selected;
  return change(() => RewindApi.change(props.id, { ids: [i.id] }, { selected }));
}

/** Which statuses a bulk button is about: the one on screen, or - with none
 *  chosen - the suggested ones for ticking and all of them for clearing. */
function sweep(on: boolean): RewindStatus[] {
  if (status.value) return NEVER.includes(status.value) ? [] : [status.value];
  const all = on ? SUGGESTED : STATUSES.filter((s) => !NEVER.includes(s));
  return all.filter((s) => (rewind.value?.counts[s] ?? 0) > 0);
}
const tickAll = (on: boolean) =>
  change(async () => {
    for (const s of sweep(on)) await RewindApi.change(props.id, { filter: { status: s, q: q.value || undefined } }, { selected: on });
  });

/* ── where files made since then go ────────────────────────────────────── */
const fates = computed<RewindNewFiles[]>(() => (rewind.value?.new_files_folder ? ['trash', 'folder', 'keep'] : ['trash', 'keep']));
const fateOptions = computed(() => fates.value.map((v) => ({ value: v, label: t(`rewind.fate.${v}`) })));
const fateAll = (v: string | number | null) =>
  change(() => RewindApi.change(props.id, { filter: { status: 'created', q: q.value || undefined } }, { new_files: v as RewindNewFiles }));

function rowActions(i: RewindItem): ContextAction[] {
  if (!editable.value || i.status !== 'created') return [];
  const now = i.new_files ?? rewind.value!.new_files;
  const icon = { trash: 'delete', folder: 'new-folder', keep: 'keep-local' } as const;
  return fates.value.filter((f) => f !== now).map((f) => ({ key: f, label: t(`rewind.fateDo.${f}`), icon: icon[f] }));
}
const onRowAction = (key: string, i: RewindItem) =>
  change(() => RewindApi.change(props.id, { ids: [i.id] }, { new_files: key as RewindNewFiles }));

/* ── the table ─────────────────────────────────────────────────────────── */
const columns = computed<DataColumn<RewindItem>[]>(() => [
  { id: 'path', label: t('rewind.col.path'), width: 270 },
  { id: 'status', label: t('rewind.col.status'), width: 230 },
  ...(started.value ? [{ id: 'result', label: t('rewind.col.result'), width: 190 } as DataColumn<RewindItem>] : []),
  { id: 'changed_by', label: t('rewind.col.by'), width: 150, format: (i) => i.changed_by.map((p) => p.name).join(', ') || null },
  { id: 'last_changed_at', label: t('rewind.col.last'), width: 190, format: (i) => i.last_changed_at && say(i.last_changed_at) },
  ...(started.value ? [] : [{ id: 'version_at', label: t('rewind.col.version'), width: 185, format: (i: RewindItem) => i.version_at && say(i.version_at) }]),
  { id: 'size', label: t('rewind.col.size'), width: 165, format: sizes },
]);
function sizes(i: RewindItem): string {
  if (i.kind === 'folder') return '-';
  const now = formatBytes(i.size_now, locale.value);
  if (i.status === 'created' || i.size_then === null) return now;
  const then = formatBytes(i.size_then, locale.value);
  return i.status === 'from_trash' || i.size_now === i.size_then ? then : t('rewind.sizes', { now, then });
}
function fateOf(i: RewindItem): string {
  if (i.status !== 'created') return '';
  if (!i.selected) return t('rewind.fate.keep');
  return t(`rewind.fate.${i.new_files ?? rewind.value?.new_files ?? 'trash'}`);
}
const rowAttrs = (i: RewindItem) => ({ 'data-status': i.status, 'data-item': i.id });

const picksOptions = computed(() => [
  { value: '', label: t('rewind.picks.all') },
  { value: 'yes', label: t('rewind.picks.yes') },
  { value: 'no', label: t('rewind.picks.no') },
]);
const resultOptions = computed(() => [
  { value: '', label: t('rewind.result.all') },
  ...(['done', 'failed', 'skipped', 'pending'] as const).map((v) => ({ value: v, label: t(`rewind.result.${v}`) })),
]);

/* ── starting ──────────────────────────────────────────────────────────── */
const r = computed(() => rewind.value!);
const short = computed(() => {
  const free = rewind.value?.bytes_free;
  return free === null || free === undefined ? 0 : Math.max(0, r.value.bytes_needed - free);
});
/** Why Start is off, in words. */
const blocked = computed(() => {
  if (!rewind.value) return '';
  if (Date.now() - Date.parse(r.value.ready_at ?? r.value.created_at) > FRESH_MS) return t('rewind.block.old');
  if (short.value) return t('rewind.block.space', { size: formatBytes(short.value, locale.value) });
  if (!r.value.selected_count) return t('rewind.block.none');
  return '';
});

const confirming = ref(false);
const names = ref<Record<number, string>>({});
/** The accounts named in the reminder: the chosen ones, by name. */
watch(
  () => (rewind.value?.account_ids?.length ? rewind.value.id : null),
  async (id) => {
    if (!id) return;
    try {
      const list = await RewindApi.accounts(r.value.storage_id, r.value.path, r.value.at);
      names.value = Object.fromEntries(list.map((a) => [a.id, personName(a) || `#${a.id}`]));
    } catch {
      /* the number stands in for the name */
    }
  },
);
const accounts = computed(() => (rewind.value?.account_ids ?? []).map((id) => ({ id, name: names.value[id] ?? `#${id}` })));

const plan = computed(() => {
  if (!rewind.value) return [];
  const c = r.value.selected_counts;
  const f = r.value.selected_new_files;
  const lines: Array<[string, number]> = [
    ['restore', c?.restore ?? 0],
    ['from_trash', c?.from_trash ?? 0],
    ['uncertain', c?.uncertain ?? 0],
    ['conflict', c?.conflict ?? 0],
    ['trash', f?.trash ?? 0],
    ['folder', f?.folder ?? 0],
    ['keep', f?.keep ?? 0],
  ];
  return lines
    .filter(([, v]) => v > 0)
    .map(([k, v]) => ({ key: k, text: t(`rewind.plan.${k}`, { count: n(v), folder: r.value.new_files_folder ?? '' }, v) }));
});

const acting = ref('');
async function act(verb: 'start' | 'stop' | 'resume') {
  if (acting.value) return;
  acting.value = verb;
  actionError.value = '';
  try {
    const got = await RewindApi.act(props.id, verb);
    asked++;
    take(got);
    confirming.value = false;
  } catch (e: unknown) {
    confirming.value = false;
    actionError.value = extractError(e, t('errors.generic'));
  } finally {
    acting.value = '';
  }
  read();
}

async function again() {
  if (acting.value) return;
  acting.value = 'again';
  actionError.value = '';
  try {
    const was = r.value;
    const id = await RewindApi.create({
      storage_id: was.storage_id,
      path: was.path,
      at: was.at,
      account_ids: was.account_ids ?? [],
      new_files: was.new_files,
      ...(was.new_files_folder ? { new_files_folder: was.new_files_folder } : {}),
    });
    emit('created', id, was);
  } catch (e: unknown) {
    actionError.value = extractError(e, t('errors.generic'));
  } finally {
    acting.value = '';
  }
}

async function csv() {
  acting.value = 'csv';
  actionError.value = '';
  try {
    await RewindApi.csv(props.id, props.zone);
  } catch (e: unknown) {
    actionError.value = extractError(e, t('errors.loadFailed'));
  } finally {
    acting.value = '';
  }
}

const through = computed(() => (rewind.value?.progress ? r.value.progress.done + r.value.progress.failed + r.value.progress.skipped : 0));
const percent = computed(() => {
  const total = rewind.value?.progress?.total ?? 0;
  return total ? Math.min(100, Math.floor((through.value / total) * 100)) : 0;
});
const missed = computed(() => (rewind.value?.progress ? r.value.progress.failed + r.value.progress.skipped : 0));
</script>

<template>
  <div class="space-y-4" data-testid="rewind-review">
    <p v-if="error" class="error-text" role="alert">{{ error }}</p>
    <div v-if="!rewind && !error" class="card card-body flex justify-center"><Spinner /></div>

    <template v-if="rewind">
      <section class="card card-body flex flex-wrap items-start justify-between gap-3" data-testid="rewind-summary">
        <div class="min-w-0 space-y-1 text-sm">
          <p class="flex flex-wrap items-center gap-2">
            <span class="min-w-0 break-words font-medium"><bdi>{{ placeOf(rewind) }}</bdi></span>
            <Badge :tone="STATE_TONE[rewind.state]" data-testid="rewind-state">{{ t(`rewind.state.${rewind.state}`) }}</Badge>
          </p>
          <p>
            {{ say(rewind.at) }} <span class="rwr__muted">({{ zone }})</span>
          </p>
          <p class="rwr__muted">{{ t('rewind.utc', { when: formatInZone(rewind.at, locale, 'UTC') }) }}</p>
          <p class="rwr__muted break-words">
            {{ accounts.length ? t('rewind.onlyAccounts', { names: accounts.map((a) => a.name).join(', ') }) : t('rewind.whose.all') }}
          </p>
        </div>
        <div class="flex flex-wrap gap-2">
          <Button v-if="!started" size="sm" variant="outline" data-testid="rewind-change" @click="emit('change', rewind)">
            <Pencil class="h-4 w-4" />{{ t('rewind.change') }}
          </Button>
          <Button
            v-if="rewind.state !== 'preparing' && rewind.state !== 'running'"
            size="sm"
            variant="outline"
            :loading="acting === 'again'"
            data-testid="rewind-again"
            @click="again"
          >
            <RefreshCcw class="h-4 w-4" />{{ t('rewind.again') }}
          </Button>
          <Button v-if="rewind.state !== 'preparing'" size="sm" variant="outline" :loading="acting === 'csv'" data-testid="rewind-csv" @click="csv">
            <Download class="h-4 w-4" />{{ t('rewind.csv') }}
          </Button>
        </div>
      </section>

      <div v-if="rewind.state === 'preparing'" class="card card-body flex items-center gap-3 text-sm" role="status" data-testid="rewind-preparing">
        <Spinner size="sm" />{{ t('rewind.preparing') }}
      </div>
      <p v-if="rewind.state === 'failed'" class="card card-body text-sm rwr__bad" role="alert" data-testid="rewind-error">
        {{ rewind.error || t('rewind.failed') }}
      </p>

      <section v-if="started" class="card card-body space-y-3" aria-labelledby="rewind-run-title" data-testid="rewind-run">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <h2 id="rewind-run-title" class="text-base font-semibold" role="status">{{ t(`rewind.run.${rewind.state}`) }}</h2>
          <Button v-if="rewind.state === 'running'" size="sm" variant="secondary" :loading="acting === 'stop'" data-testid="rewind-stop" @click="act('stop')">
            <Square class="h-4 w-4" />{{ t('rewind.stop') }}
          </Button>
          <Button v-if="rewind.state === 'stopped' || rewind.state === 'failed'" size="sm" :loading="acting === 'resume'" data-testid="rewind-resume" @click="act('resume')">
            <RotateCw class="h-4 w-4" />{{ t('rewind.resume') }}
          </Button>
        </div>
        <div
          class="rwr__track"
          role="progressbar"
          aria-valuemin="0"
          aria-valuemax="100"
          :aria-valuenow="percent"
          :aria-label="t('rewind.progress')"
        >
          <div class="rwr__fill" :style="{ width: `${percent}%` }" />
        </div>
        <p class="text-sm tabular-nums" data-testid="rewind-progress">
          {{ t('rewind.run.through', { count: n(rewind.progress.total), done: n(rewind.progress.done) }, rewind.progress.total) }}
          <span v-if="rewind.progress.failed" class="rwr__bad">{{ t('rewind.run.failedN', { count: n(rewind.progress.failed) }, rewind.progress.failed) }}</span>
          <span v-if="rewind.progress.skipped">{{ ' ' }}{{ t('rewind.run.skippedN', { count: n(rewind.progress.skipped) }, rewind.progress.skipped) }}</span>
        </p>
        <template v-if="past">
          <p v-if="missed" class="text-sm">{{ t('rewind.run.missedHint') }}</p>
          <p class="text-sm rwr__muted">{{ t('rewind.run.undo') }}</p>
        </template>
      </section>

      <template v-if="rewind.state !== 'preparing' && !(rewind.state === 'failed' && !started)">
        <div class="grid grid-cols-2 gap-2 sm:grid-cols-4 xl:grid-cols-7" role="group" :aria-label="t('rewind.tilesLabel')">
          <button
            v-for="s in STATUSES"
            :key="s"
            type="button"
            class="rwr__tile"
            :class="{ 'is-on': status === s, 'is-bad': s === 'impossible' && rewind.counts[s] > 0 }"
            :aria-pressed="status === s"
            :data-testid="`rewind-tile-${s}`"
            @click="status = status === s ? '' : s"
          >
            <span class="text-lg font-semibold">{{ n(rewind.counts[s] ?? 0) }}</span>
            <span class="text-xs">{{ t(`rewind.status.${s}`) }}</span>
          </button>
        </div>
        <p v-if="status" class="text-sm rwr__muted" data-testid="rewind-status-hint">{{ t(`rewind.statusHint.${status}`) }}</p>
        <p v-else-if="editable && rewind.counts.conflict > 0" class="text-sm rwr__note">
          {{ t('rewind.conflictNote', { count: n(rewind.counts.conflict) }, rewind.counts.conflict) }}
        </p>

        <DataTable
          table-id="admin.rewind.items"
          :columns="columns"
          :rows="items"
          :loading="itemsLoading"
          :empty="itemsError ? '' : status || q || picks || result ? t('rewind.noMatch') : t('rewind.nothing')"
          :aria-label="t('rewind.itemsLabel')"
          row-key="id"
          :selectable="editable"
          :is-selected="(i: RewindItem) => editable && i.selected"
          :is-selectable="canTick"
          :page="page"
          :pages="cursors.length"
          :foot-note="editable ? t('rewind.selected', { count: n(rewind.selected_count) }, rewind.selected_count) : undefined"
          :row-actions="editable ? rowActions : undefined"
          :row-actions-test-id="(i: RewindItem) => `rewind-item-actions-${i.id}`"
          :row-attrs="rowAttrs"
          @check-click="tick"
          @row-action="onRowAction"
          @page="go"
        >
          <template #toolbar>
            <Input v-model="search" size="sm" class="w-56" :placeholder="t('rewind.search')" data-testid="rewind-search" />
            <Select v-if="editable" v-model="picks" :options="picksOptions" size="sm" class="w-44" :aria-label="t('rewind.picks.label')" data-testid="rewind-picks" />
            <Select v-if="started" v-model="result" :options="resultOptions" size="sm" class="w-44" :aria-label="t('rewind.col.result')" data-testid="rewind-result" />
            <template v-if="editable">
              <Button size="sm" variant="secondary" :disabled="busy || !sweep(true).length" data-testid="rewind-tick-all" @click="tickAll(true)">
                {{ t(status ? 'rewind.tickThese' : 'rewind.tickSuggested') }}
              </Button>
              <Button size="sm" variant="ghost" :disabled="busy || !sweep(false).length" data-testid="rewind-tick-none" @click="tickAll(false)">
                {{ t('rewind.tickNone') }}
              </Button>
              <Select
                v-if="rewind.counts.created > 0 && (!status || status === 'created')"
                :model-value="null"
                :options="fateOptions"
                size="sm"
                class="w-60"
                :disabled="busy"
                :placeholder="t('rewind.fate.all')"
                :aria-label="t('rewind.fate.all')"
                data-testid="rewind-fate-all"
                @update:model-value="fateAll"
              />
            </template>
          </template>
          <template #cell-path="{ row }">
            <div class="min-w-0 max-w-full">
              <span class="font-medium break-words"><bdi>{{ row.path }}</bdi></span>
              <span v-if="row.moved_from" class="tbl-sub break-words">{{ t('rewind.movedFrom', { path: row.moved_from }) }}</span>
            </div>
          </template>
          <template #cell-status="{ row }">
            <div class="min-w-0">
              <Badge :tone="STATUS_TONE[row.status as RewindStatus]">{{ t(`rewind.status.${row.status}`) }}</Badge>
              <span v-if="fateOf(row)" class="tbl-sub" :data-testid="`rewind-fate-${row.id}`">{{ fateOf(row) }}</span>
              <span v-if="row.reason_text" class="tbl-sub whitespace-normal">{{ row.reason_text }}</span>
            </div>
          </template>
          <template #cell-result="{ row }">
            <div v-if="row.result" class="min-w-0">
              <Badge :tone="RESULT_TONE[row.result as RewindResult]">{{ t(`rewind.result.${row.result}`) }}</Badge>
              <span v-if="row.result_text" class="tbl-sub whitespace-normal">{{ row.result_text }}</span>
            </div>
            <span v-else>-</span>
          </template>
        </DataTable>
        <p v-if="itemsError" class="error-text" role="alert">{{ itemsError }}</p>
      </template>

      <section v-if="editable" class="card card-body space-y-3" aria-labelledby="rewind-start-title" data-testid="rewind-start-bar">
        <h2 id="rewind-start-title" class="text-base font-semibold">
          {{ t('rewind.selected', { count: n(rewind.selected_count) }, rewind.selected_count) }}
        </h2>
        <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
          <Button :disabled="!!blocked || busy" aria-describedby="rewind-impossible rewind-blocked" data-testid="rewind-start" @click="confirming = true">
            <Play class="h-4 w-4" />{{ t('rewind.start') }}
          </Button>
          <p id="rewind-impossible" class="text-sm font-medium" :class="{ rwr__bad: rewind.counts.impossible > 0 }" data-testid="rewind-impossible">
            {{ t('rewind.impossible', { count: n(rewind.counts.impossible) }, rewind.counts.impossible) }}
          </p>
          <p class="text-sm rwr__muted" data-testid="rewind-space">
            {{
              rewind.bytes_free === null
                ? t('rewind.spaceUnknown', { need: formatBytes(rewind.bytes_needed, locale) })
                : t('rewind.space', { need: formatBytes(rewind.bytes_needed, locale), free: formatBytes(rewind.bytes_free, locale) })
            }}
          </p>
        </div>
        <p id="rewind-blocked" class="text-sm" :class="blocked ? 'rwr__note' : 'rwr__muted'" data-testid="rewind-blocked">
          {{ blocked || t('rewind.startHint') }}
        </p>
      </section>
      <p v-if="actionError" class="error-text" role="alert" data-testid="rewind-action-error">{{ actionError }}</p>

      <Modal v-model="confirming" :title="t('rewind.confirm.title')">
        <div class="space-y-4 text-sm" data-testid="rewind-confirm">
          <p class="break-words">{{ t('rewind.confirm.what', { place: placeOf(rewind), when: say(rewind.at) }) }}</p>
          <ul class="list-disc space-y-1 ps-5">
            <li v-for="line in plan" :key="line.key" class="break-words" :data-plan="line.key">{{ line.text }}</li>
          </ul>
          <p class="font-medium" :class="{ rwr__bad: rewind.counts.impossible > 0 }">
            {{ t('rewind.impossible', { count: n(rewind.counts.impossible) }, rewind.counts.impossible) }}
          </p>
          <div class="rwr__note space-y-1" data-testid="rewind-reminder">
            <p class="font-medium">{{ t('rewind.confirm.first') }}</p>
            <p>{{ t('rewind.confirm.firstBody') }}</p>
            <ul class="flex flex-wrap gap-x-4 gap-y-1">
              <li v-for="a in accounts" :key="a.id">
                <RouterLink :to="{ name: 'users.edit', params: { id: a.id } }" target="_blank" class="font-medium underline"><bdi>{{ a.name }}</bdi></RouterLink>
              </li>
              <li v-if="!accounts.length">
                <RouterLink :to="{ name: 'users' }" target="_blank" class="font-medium underline">{{ t('rewind.confirm.openUsers') }}</RouterLink>
              </li>
            </ul>
          </div>
        </div>
        <template #footer>
          <Button variant="secondary" @click="confirming = false">{{ t('common.cancel') }}</Button>
          <Button :loading="acting === 'start'" data-testid="rewind-confirm-start" @click="act('start')">{{ t('rewind.start') }}</Button>
        </template>
      </Modal>
    </template>
  </div>
</template>

<style scoped>
.rwr__muted {
  color: var(--fe-text-muted);
}
.rwr__bad {
  color: var(--fe-danger);
}
.rwr__note {
  padding-inline-start: 8px;
  border-inline-start: 3px solid var(--fe-warning);
}
.rwr__tile {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  min-width: 0;
  padding: 8px 10px;
  text-align: start;
  overflow-wrap: anywhere;
  background: var(--fe-bg);
  border: 1px solid var(--fe-border);
  border-radius: 8px;
}
.rwr__tile:hover {
  background: var(--fe-bg-hover);
}
.rwr__tile:focus-visible {
  outline: 2px solid var(--fe-primary);
  outline-offset: 1px;
}
.rwr__tile.is-on {
  border-color: var(--fe-primary);
  background: var(--fe-bg-selected);
}
.rwr__tile.is-bad > :first-child {
  color: var(--fe-danger);
}
.rwr__track {
  height: 8px;
  overflow: hidden;
  background: var(--fe-bg-hover);
  border-radius: 999px;
}
.rwr__fill {
  height: 100%;
  background: var(--fe-primary);
  transition: width 0.3s;
}
</style>
