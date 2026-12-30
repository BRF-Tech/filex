<script setup lang="ts">
/**
 * Rewind, step 1: which place, which moment, whose changes, and what becomes
 * of the files made since. Nothing changes here - it asks the server for a
 * preview.
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { useI18n } from 'vue-i18n';
import { FolderOpen } from 'lucide-vue-next';
import {
  DataTable,
  DestinationPickerModal,
  TimeZonePicker,
  personName,
  resolvedTimeZone,
  useFileApi,
  type DataColumn,
  type ExplorerConfig,
} from '@brftech/filex-core';

import { RewindApi, type Rewind, type RewindAccount, type RewindNewFiles } from '@/api/rewind';
import { extractError } from '@/api/client';
import { getServerRoot } from '@/api/runtimeConfig';
import { explorerAuth } from '@/lib/explorerConfig';
import { formatNumber } from '@/lib/format';
import { liveTheme } from '@/lib/theme';
import { deviceTimeZone } from '@/lib/timezone';
import { formatInZone, instantToWall, wallToInstant } from '@/lib/zonedTime';
import { useStoragesStore } from '@/stores/storages';
import Button from '@/components/ui/Button.vue';
import Input from '@/components/ui/Input.vue';
import Radios from '@/components/ui/Radios.vue';
import Select from '@/components/ui/Select.vue';
import RewindTimeline from './RewindTimeline.vue';

const props = defineProps<{
  /** The preview being changed: its answers are the ones to start from. */
  from?: Rewind | null;
}>();
/** The zone picked for the moment; '' is the viewer's own. */
const zonePick = defineModel<string>('zone', { required: true });
const emit = defineEmits<{ (e: 'created', id: number): void }>();

const { t, locale } = useI18n();
const storages = useStoragesStore();

const zone = computed(() => zonePick.value || resolvedTimeZone().zone || deviceTimeZone());

const storageId = ref<number | null>(null);
const path = ref('');
const date = ref('');
const time = ref('');
const whose = ref<'all' | 'some'>('all');
const picked = ref<Set<number>>(new Set());
const newFiles = ref<RewindNewFiles>('trash');
const folder = ref('');

const storage = computed(() => storages.items.find((s) => s.id === storageId.value));
const storageOptions = computed(() => storages.items.map((s) => ({ value: s.id, label: s.name })));

onMounted(async () => {
  const r = props.from;
  if (r) {
    storageId.value = r.storage_id;
    path.value = clean(r.path);
    choose(new Date(r.at));
    whose.value = r.account_ids?.length ? 'some' : 'all';
    picked.value = new Set(r.account_ids ?? []);
    newFiles.value = r.new_files;
    folder.value = clean(r.new_files_folder ?? '');
  }
  await storages.fetch();
  if (storageId.value === null && storages.items.length === 1) storageId.value = storages.items[0]!.id;
});

function clean(p: string): string {
  return p.replace(/^\/+|\/+$/g, '');
}

function pickStorage(v: string | number | null) {
  if (v === storageId.value) return;
  storageId.value = v === null ? null : Number(v);
  // A folder and an account's changes belong to the storage they were on.
  path.value = '';
  folder.value = '';
  picked.value = new Set();
}

/* ── the folder choosers ───────────────────────────────────────────────── */
const choosing = ref<'path' | 'folder' | null>(null);
const api = useFileApi({ apiBase: getServerRoot(), auth: explorerAuth() } as ExplorerConfig);
function onFolder(wire: string) {
  const p = clean(wire.slice(wire.indexOf('://') + 3));
  if (choosing.value === 'path') path.value = p;
  else folder.value = p;
  choosing.value = null;
}

/* ── the moment ────────────────────────────────────────────────────────── */
const moment = computed(() => wallToInstant(date.value, time.value, zone.value));
const future = computed(() => !!moment.value && moment.value.at.getTime() > Date.now());
const at = computed(() => (moment.value && !future.value ? moment.value.at : null));
const today = computed(() => instantToWall(new Date(), zone.value).date);

function choose(instant: Date) {
  const w = instantToWall(instant, zone.value);
  date.value = w.date;
  time.value = w.time;
}

const since = ref<string | null | undefined>(undefined);
watch([storageId, path], () => (since.value = undefined));
const beforeRecord = computed(
  () => !!at.value && since.value !== undefined && (since.value === null || at.value.getTime() < Date.parse(since.value)),
);

/* ── whose changes ─────────────────────────────────────────────────────── */
const accounts = ref<RewindAccount[]>([]);
const accountsLoading = ref(false);
const accountsError = ref('');
let asked = 0;
let typing: ReturnType<typeof setTimeout> | undefined;
watch(
  () => (whose.value === 'some' && storageId.value !== null && at.value ? [storageId.value, path.value, at.value.toISOString()] : null),
  (now, before) => {
    if (JSON.stringify(now) === JSON.stringify(before)) return;
    clearTimeout(typing);
    const mine = ++asked;
    accounts.value = [];
    accountsError.value = '';
    accountsLoading.value = now !== null;
    if (!now) return;
    typing = setTimeout(async () => {
      try {
        const got = await RewindApi.accounts(storageId.value!, path.value, now[2] as string);
        if (mine === asked) accounts.value = got;
      } catch (e: unknown) {
        if (mine === asked) accountsError.value = extractError(e, t('errors.loadFailed'));
      } finally {
        if (mine === asked) accountsLoading.value = false;
      }
    }, 300);
  },
);
onBeforeUnmount(() => {
  clearTimeout(typing);
  asked++;
});

/** Picked, and with changes after the moment on screen now. */
const chosenAccounts = computed(() => accounts.value.filter((a) => picked.value.has(a.id)).map((a) => a.id));
function toggle(a: RewindAccount) {
  const next = new Set(picked.value);
  if (!next.delete(a.id)) next.add(a.id);
  picked.value = next;
}
const called = (a: RewindAccount) => personName(a) || `#${a.id}`;
const accountColumns = computed<DataColumn<RewindAccount>[]>(() => [
  { id: 'name', label: t('rewind.accounts.name'), sortable: true, width: 260, format: called },
  { id: 'changes', label: t('rewind.accounts.changes'), sortable: true, sortDir: 'desc', align: 'right', width: 110, format: (a) => formatNumber(a.changes, locale.value), sortValue: (a) => a.changes },
  { id: 'last_at', label: t('rewind.accounts.last'), sortable: true, sortDir: 'desc', width: 180, format: (a) => a.last_at && formatInZone(a.last_at, locale.value, zone.value), sortValue: (a) => (a.last_at ? Date.parse(a.last_at) : null) },
]);

/* ── asking for the preview ────────────────────────────────────────────── */
const sending = ref(false);
const refused = ref('');
/** Why the button is off, in words. */
const missing = computed(() => {
  if (!storage.value) return t('rewind.need.storage');
  if (future.value) return t('rewind.need.past');
  if (!at.value) return t('rewind.need.moment');
  if (whose.value === 'some' && !chosenAccounts.value.length) return t('rewind.need.account');
  if (newFiles.value === 'folder' && !folder.value) return t('rewind.need.folder');
  return '';
});

async function preview() {
  if (missing.value || sending.value) return;
  sending.value = true;
  refused.value = '';
  try {
    const id = await RewindApi.create({
      storage_id: storageId.value!,
      path: path.value,
      at: at.value!.toISOString(),
      account_ids: whose.value === 'some' ? chosenAccounts.value : [],
      new_files: newFiles.value,
      ...(newFiles.value === 'folder' ? { new_files_folder: folder.value } : {}),
    });
    emit('created', id);
  } catch (e: unknown) {
    refused.value = extractError(e, t('errors.generic'));
  } finally {
    sending.value = false;
  }
}

const whoseOptions = computed(() => [
  { value: 'all' as const, label: t('rewind.whose.all'), description: t('rewind.whose.allHint') },
  { value: 'some' as const, label: t('rewind.whose.some'), description: t('rewind.whose.someHint') },
]);
const newFilesOptions = computed(() =>
  (['trash', 'folder', 'keep'] as const).map((v) => ({
    value: v,
    label: t(`rewind.newFiles.${v}`),
    description: t(`rewind.newFiles.${v}Hint`),
  })),
);
</script>

<template>
  <form class="card card-body space-y-6" data-testid="rewind-form" novalidate @submit.prevent="preview">
    <div class="grid gap-4 md:grid-cols-2">
      <Select
        :model-value="storageId"
        :options="storageOptions"
        :label="t('rewind.storage')"
        :placeholder="t('rewind.pickStorage')"
        data-testid="rewind-storage"
        @update:model-value="pickStorage"
      />
      <div class="min-w-0 space-y-1">
        <span id="rewind-folder-label" class="label-base">{{ t('rewind.folder') }}</span>
        <div class="flex flex-wrap items-center gap-2" role="group" aria-labelledby="rewind-folder-label">
          <span class="min-w-0 break-words text-sm" data-testid="rewind-path"><bdi>{{ path || t('rewind.wholeStorage') }}</bdi></span>
          <Button size="sm" variant="outline" :disabled="!storage" data-testid="rewind-choose-folder" @click="choosing = 'path'">
            <FolderOpen class="h-4 w-4" />{{ t('rewind.chooseFolder') }}
          </Button>
          <Button v-if="path" size="sm" variant="ghost" @click="path = ''">{{ t('rewind.useWhole') }}</Button>
        </div>
      </div>
    </div>

    <fieldset class="min-w-0 space-y-4">
      <legend class="text-base font-semibold">{{ t('rewind.moment') }}</legend>
      <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-[12rem,9rem,minmax(0,22rem)]">
        <Input v-model="date" type="date" size="sm" :max="today" :label="t('rewind.date')" data-testid="rewind-date" />
        <Input v-model="time" type="time" size="sm" :label="t('rewind.time')" data-testid="rewind-time" />
        <div class="min-w-0 sm:col-span-2 lg:col-span-1">
          <label for="rewind-zone" class="label-base">{{ t('rewind.zone') }}</label>
          <TimeZonePicker
            v-model="zonePick"
            :locale="locale"
            :fallback="resolvedTimeZone()"
            :label="t('rewind.zone')"
            input-id="rewind-zone"
            testid="rewind-zone"
          />
        </div>
      </div>
      <div class="space-y-1 text-sm" aria-live="polite">
        <p v-if="future" class="error-text" data-testid="rewind-utc">{{ t('rewind.need.past') }}</p>
        <p v-else data-testid="rewind-utc">
          {{ at ? t('rewind.utc', { when: formatInZone(at, locale, 'UTC') }) : t('rewind.utcEmpty') }}
        </p>
        <p v-if="at && moment?.note" class="help-text">{{ t(`rewind.clock.${moment.note}`) }}</p>
        <p v-if="beforeRecord" class="rwf__warn" data-testid="rewind-before-record">{{ t('rewind.beforeRecord') }}</p>
      </div>
      <RewindTimeline
        v-if="storageId !== null"
        :storage-id="storageId"
        :path="path"
        :zone="zone"
        :at="at"
        @pick="choose"
        @since="(v) => (since = v)"
      />
    </fieldset>

    <div class="space-y-3">
      <Radios v-model="whose" :legend="t('rewind.whose.title')" :options="whoseOptions" data-testid="rewind-whose" />
      <template v-if="whose === 'some'">
        <p v-if="!storage || !at" class="help-text">{{ t('rewind.accounts.first') }}</p>
        <p v-else-if="accountsError" class="error-text" role="alert">{{ accountsError }}</p>
        <DataTable
          v-else
          table-id="admin.rewind.accounts"
          :columns="accountColumns"
          :rows="accounts"
          :loading="accountsLoading"
          :empty="t('rewind.accounts.none')"
          :aria-label="t('rewind.accounts.title')"
          row-key="id"
          selectable
          :is-selected="(a: RewindAccount) => picked.has(a.id)"
          @check-click="toggle"
          @row-click="toggle"
        >
          <template #cell-name="{ row }">
            <div class="min-w-0">
              <span class="font-medium"><bdi>{{ called(row) }}</bdi></span>
              <span v-if="row.name && row.email" class="tbl-sub tbl-clamp" :title="row.email">{{ row.email }}</span>
            </div>
          </template>
        </DataTable>
      </template>
    </div>

    <div class="space-y-3">
      <Radios v-model="newFiles" :legend="t('rewind.newFiles.title')" :options="newFilesOptions" data-testid="rewind-new-files" />
      <div v-if="newFiles === 'folder'" class="flex flex-wrap items-center gap-2 ps-6">
        <span class="min-w-0 break-words text-sm" data-testid="rewind-new-folder"><bdi>{{ folder || t('rewind.newFiles.noFolder') }}</bdi></span>
        <Button size="sm" variant="outline" :disabled="!storage" data-testid="rewind-choose-new-folder" @click="choosing = 'folder'">
          <FolderOpen class="h-4 w-4" />{{ t('rewind.chooseFolder') }}
        </Button>
      </div>
    </div>

    <div class="flex flex-wrap items-center gap-3">
      <Button type="submit" :loading="sending" :disabled="!!missing" aria-describedby="rewind-missing" data-testid="rewind-preview">
        {{ t('rewind.preview') }}
      </Button>
      <p id="rewind-missing" class="min-w-0 flex-1 text-sm rwf__muted">{{ missing || t('rewind.previewHint') }}</p>
    </div>
    <p v-if="refused" class="error-text" role="alert" data-testid="rewind-refused">{{ refused }}</p>

    <DestinationPickerModal
      v-if="storage"
      :open="choosing !== null"
      :api="api"
      :locale="locale"
      :theme="liveTheme"
      :storages="[storage.name]"
      :start-at="`${storage.name}://${choosing === 'folder' ? folder : path}`"
      :title="t(choosing === 'folder' ? 'rewind.newFiles.pickTitle' : 'rewind.pickTitle')"
      mode="choose"
      @pick="onFolder"
      @close="choosing = null"
    />
  </form>
</template>

<style scoped>
.rwf__muted {
  color: var(--fe-text-muted);
}
.rwf__warn {
  padding-inline-start: 8px;
  border-inline-start: 3px solid var(--fe-warning);
}
</style>
