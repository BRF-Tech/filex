<script setup lang="ts">
/**
 * Rewind (GitHub #213): a storage or a folder back to an earlier moment, in
 * three steps on one page - choose, look at the preview, start and watch.
 *
 * The preview on screen is in the address (`?id=`), so a reload, a second tab
 * or a link sent to a colleague opens the same one.
 */
import { computed, onMounted, ref } from 'vue';
import { useI18n } from 'vue-i18n';
import { useRoute, useRouter } from 'vue-router';
import { RotateCcw } from 'lucide-vue-next';
import { DataTable, resolvedTimeZone, type ContextAction, type DataColumn } from '@brftech/filex-core';

import { RewindApi, type Rewind } from '@/api/rewind';
import { extractError } from '@/api/client';
import { formatNumber } from '@/lib/format';
import { deviceTimeZone } from '@/lib/timezone';
import { formatInZone } from '@/lib/zonedTime';
import Badge from '@/components/ui/Badge.vue';
import Button from '@/components/ui/Button.vue';
import RewindForm from '@/components/rewind/RewindForm.vue';
import RewindReview from '@/components/rewind/RewindReview.vue';
import { STATE_TONE, placeOf } from '@/components/rewind/words';

const { t, locale } = useI18n();
const route = useRoute();
const router = useRouter();

const zonePick = ref('');
const zone = computed(() => zonePick.value || resolvedTimeZone().zone || deviceTimeZone());

const id = computed(() => {
  const v = Number(route.query.id);
  return Number.isInteger(v) && v > 0 ? v : null;
});
/** The preview whose answers step 1 is showing again. */
const changing = ref<Rewind | null>(null);
const state = ref<Rewind['state'] | null>(null);
/** 1 choose, 2 the preview, 3 the run. */
const step = computed(() => {
  if (!id.value) return 1;
  return state.value === 'running' || state.value === 'stopped' || state.value === 'done' ? 3 : 2;
});

function open(to: number | null) {
  state.value = null;
  return router.replace({ query: { ...route.query, id: to === null ? undefined : String(to) } });
}
async function created(next: number, old: Rewind | null = changing.value) {
  changing.value = null;
  await open(next);
  // A preview nobody started is of no use once its successor exists.
  if (old && !old.started_at) await RewindApi.remove(old.id).catch(() => undefined);
  load();
}
function change(r: Rewind) {
  changing.value = r;
  open(null);
}
function fresh() {
  changing.value = null;
  open(null);
}
function onState(r: Rewind) {
  state.value = r.state;
  load();
}

/* ── earlier rewinds ───────────────────────────────────────────────────── */
const list = ref<Rewind[]>([]);
const cursors = ref<Array<string | undefined>>([undefined]);
const page = ref(1);
const loading = ref(false);
const error = ref('');
let asked = 0;

async function load() {
  const mine = ++asked;
  loading.value = true;
  try {
    const got = await RewindApi.list(cursors.value[page.value - 1]);
    if (mine !== asked) return;
    list.value = got.items ?? [];
    cursors.value = got.next_cursor ? [...cursors.value.slice(0, page.value), got.next_cursor] : cursors.value.slice(0, page.value);
    error.value = '';
  } catch (e: unknown) {
    if (mine === asked) error.value = extractError(e, t('errors.loadFailed'));
  } finally {
    if (mine === asked) loading.value = false;
  }
}
onMounted(load);
function go(p: number) {
  page.value = p;
  load();
}

const columns = computed<DataColumn<Rewind>[]>(() => [
  { id: 'place', label: t('rewind.list.place'), width: 260, format: placeOf },
  { id: 'at', label: t('rewind.list.at'), width: 190, format: (r) => formatInZone(r.at, locale.value, zone.value) },
  { id: 'state', label: t('rewind.list.state'), width: 150 },
  { id: 'files', label: t('rewind.list.files'), width: 120, align: 'right', format: (r) => formatNumber(r.started_at ? r.progress.done : r.selected_count, locale.value) },
  { id: 'by', label: t('rewind.list.by'), width: 170, format: (r) => r.created_by?.name },
  { id: 'created_at', label: t('rewind.list.created'), width: 180, format: (r) => formatInZone(r.created_at, locale.value, zone.value) },
]);
function rowActions(r: Rewind): ContextAction[] {
  const out: ContextAction[] = [{ key: 'open', label: t('rewind.list.open'), icon: 'open' }];
  if (!r.started_at) out.push({ key: 'delete', label: t('rewind.list.delete'), icon: 'delete', danger: true });
  return out;
}
async function onRowAction(key: string, r: Rewind) {
  if (key === 'open') return openRow(r);
  try {
    await RewindApi.remove(r.id);
    if (r.id === id.value) fresh();
  } catch (e: unknown) {
    error.value = extractError(e, t('errors.generic'));
    return;
  }
  load();
}
const top = ref<HTMLElement | null>(null);
function openRow(r: Rewind) {
  changing.value = null;
  if (r.id !== id.value) open(r.id);
  top.value?.focus();
  top.value?.scrollIntoView({ block: 'start' });
}
</script>

<template>
  <div class="space-y-4">
    <div class="flex flex-wrap items-end justify-between gap-4">
      <div class="min-w-0">
        <h1 ref="top" tabindex="-1" class="text-xl font-semibold outline-none">{{ t('rewind.title') }}</h1>
        <p class="text-sm text-zinc-500 dark:text-zinc-400">{{ t('rewind.subtitle') }}</p>
      </div>
      <Button v-if="id" size="sm" variant="outline" data-testid="rewind-new" @click="fresh">
        <RotateCcw class="h-4 w-4" />{{ t('rewind.new') }}
      </Button>
    </div>

    <ol class="flex flex-wrap gap-x-6 gap-y-1 text-sm" data-testid="rewind-steps">
      <li
        v-for="s in [1, 2, 3]"
        :key="s"
        :aria-current="s === step ? 'step' : undefined"
        :class="s === step ? 'font-semibold' : 'text-zinc-500 dark:text-zinc-400'"
      >
        {{ s }}. {{ t(`rewind.step.${s}`) }}
      </li>
    </ol>

    <RewindReview v-if="id" :id="id" :zone="zone" @change="change" @created="created" @state="onState" />
    <RewindForm v-else :key="changing?.id ?? 0" v-model:zone="zonePick" :from="changing" @created="(n: number) => created(n)" />

    <section class="space-y-2" aria-labelledby="rewind-list-title">
      <h2 id="rewind-list-title" class="text-base font-semibold">{{ t('rewind.list.title') }}</h2>
      <p v-if="error" class="error-text" role="alert">{{ error }}</p>
      <DataTable
        table-id="admin.rewind.list"
        :columns="columns"
        :rows="list"
        :loading="loading && !list.length"
        :empty="error ? '' : t('rewind.list.empty')"
        :aria-label="t('rewind.list.title')"
        row-key="id"
        :page="page"
        :pages="cursors.length"
        :row-actions="rowActions"
        :row-actions-test-id="(r: Rewind) => `rewind-actions-${r.id}`"
        @row-action="onRowAction"
        @row-click="openRow"
        @page="go"
      >
        <template #cell-state="{ row }">
          <Badge :tone="STATE_TONE[(row as Rewind).state]">{{ t(`rewind.state.${row.state}`) }}</Badge>
        </template>
      </DataTable>
    </section>
  </div>
</template>
