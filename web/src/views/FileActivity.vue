<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { useI18n } from 'vue-i18n';
import { Download, RefreshCcw } from 'lucide-vue-next';

import {
  FileActivityApi,
  type FileActivityFilter,
  type FileActivityPage,
  type FileActivityRow,
} from '@/api/fileActivity';
import { extractError } from '@/api/client';
import { formatBytes, formatDate, shownAddress } from '@/lib/format';

import Button from '@/components/ui/Button.vue';
import Input from '@/components/ui/Input.vue';
import Select from '@/components/ui/Select.vue';
import Modal from '@/components/ui/Modal.vue';
import Badge from '@/components/ui/Badge.vue';
import { DataTable, personName, type DataColumn } from '@brftech/filex-core';

/*
 * The file activity log (GitHub #191): what happened to files, on every
 * protocol - one row per operation, newest first, read-only.
 *
 * ⚠ Everything that decides what a row says and who may read it is the
 * server's (handlers/file_activity.go): the tenant a tenant administrator is
 * kept to, the words of the action, protocol and result, the CSV. The page
 * only asks.
 */
const { t, locale } = useI18n();

const EMPTY: FileActivityPage = {
  items: [],
  total: 0,
  page: 1,
  page_size: 50,
  actions: [],
  protocols: [],
  results: [],
  storages: [],
  stats: { written: 0, dropped: 0, queued: 0 },
};

const data = ref<FileActivityPage>(EMPTY);
const loading = ref(false);
const exporting = ref(false);
const error = ref<string | null>(null);

const from = ref('');
const to = ref('');
const user = ref('');
const path = ref('');
const storage = ref('');
const action = ref('');
const protocol = ref('');
const client = ref('');
const result = ref('');
const tenant = ref('');
const page = ref(1);
const pageSize = 50;

const detail = ref<FileActivityRow | null>(null);

function filter(): FileActivityFilter {
  return {
    from: from.value || undefined,
    to: to.value || undefined,
    user: user.value.trim() || undefined,
    path: path.value.trim() || undefined,
    storage_id: storage.value ? Number(storage.value) : undefined,
    action: action.value || undefined,
    protocol: protocol.value || undefined,
    client: client.value || undefined,
    result: result.value || undefined,
    tenant_id: tenant.value ? Number(tenant.value) : undefined,
  };
}

async function load() {
  loading.value = true;
  error.value = null;
  try {
    data.value = await FileActivityApi.list(filter(), page.value, pageSize);
  } catch (e: unknown) {
    error.value = extractError(e, t('errors.loadFailed'));
  } finally {
    loading.value = false;
  }
}

async function exportCsv() {
  exporting.value = true;
  error.value = null;
  try {
    await FileActivityApi.exportCsv(filter());
  } catch (e: unknown) {
    error.value = extractError(e, t('errors.loadFailed'));
  } finally {
    exporting.value = false;
  }
}

function again() {
  page.value = 1;
  load();
}

watch([from, to, storage, action, protocol, client, result, tenant], again);

// The two text boxes ask once the typing stops.
let typing: ReturnType<typeof setTimeout> | undefined;
watch([user, path], () => {
  clearTimeout(typing);
  typing = setTimeout(again, 350);
});
onBeforeUnmount(() => clearTimeout(typing));

// The rows' words are the server's, said in the screen's language.
watch(locale, () => load());

// Six lists side by side: the choice that filters nothing says which list
// it is ("Action: all"), or they would read "All" six times.
const all = (field: string) => ({ value: '', label: t('fileActivity.any', { field: t(`fileActivity.fields.${field}`) }) });
const actionOptions = computed(() => [all('action'), ...data.value.actions]);
const protocolOptions = computed(() => [all('protocol'), ...data.value.protocols]);
const clientOptions = computed(() => [all('client'), ...(data.value.clients ?? [])]);
const resultOptions = computed(() => [all('result'), ...data.value.results]);
const storageOptions = computed(() => [
  all('storage'),
  ...data.value.storages.map((s) => ({ value: String(s.id), label: s.name })),
]);
const tenantOptions = computed(() =>
  data.value.tenants
    ? [all('tenant'), ...data.value.tenants.map((s) => ({ value: String(s.id), label: s.name }))]
    : null,
);

/** "person · credential": one account's keys and links stay apart. */
function whoOf(r: FileActivityRow): string {
  const who = personName({ name: r.user_name, email: r.user }) || r.user || '-';
  return r.credential ? `${who} · ${r.credential}` : who;
}

function whereOf(r: FileActivityRow): string {
  return r.dest_path ? `${r.path ?? ''} → ${r.dest_path}` : r.path || '-';
}

function sizeOf(r: FileActivityRow): string {
  const b = r.size_before;
  const a = r.size_after;
  const say = (n: number | null | undefined) => (n === null || n === undefined ? '' : formatBytes(n, locale.value));
  if (b !== null && b !== undefined && a !== null && a !== undefined && b !== a) return `${say(b)} → ${say(a)}`;
  return say(a ?? b) || '-';
}

function addressOf(r: FileActivityRow): string {
  return shownAddress(r.ip, t('demo.hiddenAddress')) || '-';
}

/* The explorer's table (DataTable), remembered under `admin.file-activity`.
 * The log is paged by the server, newest first; it has no sort parameter, so
 * the table closes its headers while the log spans more than one page. */
const columns = computed<DataColumn<FileActivityRow>[]>(() => [
  {
    id: 'at',
    label: t('fileActivity.fields.time'),
    sortable: true,
    sortDir: 'desc',
    width: 170,
    format: (r) => formatDate(r.at, locale.value),
    sortValue: (r) => (r.at ? Date.parse(r.at) : null),
  },
  { id: 'user', label: t('fileActivity.fields.user'), sortable: true, width: 220, format: whoOf },
  { id: 'action', label: t('fileActivity.fields.action'), sortable: true, width: 160, sortValue: (r) => r.action_label },
  { id: 'storage_name', label: t('fileActivity.fields.storage'), sortable: true, width: 140, format: (r) => r.storage_name || '-' },
  { id: 'path', label: t('fileActivity.fields.path'), sortable: true, width: 320, format: whereOf },
  { id: 'size', label: t('fileActivity.fields.size'), sortable: true, width: 130, format: sizeOf, sortValue: (r) => r.size_after ?? r.size_before ?? null },
  { id: 'protocol', label: t('fileActivity.fields.protocol'), sortable: true, width: 120, format: (r) => r.protocol_label || r.protocol },
  { id: 'client', label: t('fileActivity.fields.client'), sortable: true, width: 140, format: (r) => r.client_label || r.client || '-' },
  { id: 'ip', label: t('fileActivity.fields.ip'), sortable: true, width: 130, format: addressOf },
  { id: 'result', label: t('fileActivity.fields.result'), sortable: true, width: 100, sortValue: (r) => r.result },
]);

onMounted(load);
</script>

<template>
  <div class="space-y-4">
    <div class="flex items-end justify-between gap-4 flex-wrap">
      <div>
        <h1 class="text-xl font-semibold">{{ t('fileActivity.title') }}</h1>
        <p class="text-sm text-zinc-500 dark:text-zinc-400">{{ t('fileActivity.subtitle') }}</p>
      </div>
      <div class="flex items-center gap-2">
        <Button variant="outline" size="sm" :loading="exporting" data-testid="file-activity-csv" @click="exportCsv">
          <Download class="h-4 w-4" />
          {{ t('fileActivity.exportCsv') }}
        </Button>
        <Button variant="outline" size="sm" :loading="loading" @click="load">
          <RefreshCcw class="h-4 w-4" />
          {{ t('common.refresh') }}
        </Button>
      </div>
    </div>

    <p v-if="error" class="text-sm text-rose-600 dark:text-rose-400" role="alert">{{ error }}</p>
    <p
      v-if="data.stats.dropped > 0"
      class="rounded-md border border-amber-300 bg-amber-50 px-3 py-2 text-sm text-amber-900 dark:border-amber-700 dark:bg-amber-950 dark:text-amber-200"
      data-testid="file-activity-dropped"
    >
      {{ t('fileActivity.dropped', { count: data.stats.dropped }, data.stats.dropped) }}
    </p>

    <DataTable
      table-id="admin.file-activity"
      :columns="columns"
      :rows="data.items"
      :loading="loading"
      :empty="t('fileActivity.noResults')"
      :page="page"
      :page-size="pageSize"
      :total="data.total"
      row-key="id"
      @page="(p: number) => ((page = p), load())"
      @row-click="(r: FileActivityRow) => (detail = r)"
    >
      <template #toolbar>
        <Input v-model="from" type="datetime-local" size="sm" class="w-52" :placeholder="t('fileActivity.fields.from')" />
        <Input v-model="to" type="datetime-local" size="sm" class="w-52" :placeholder="t('fileActivity.fields.to')" />
        <Input v-model="user" size="sm" class="w-44" :placeholder="t('fileActivity.fields.user')" data-testid="file-activity-user" />
        <Input v-model="path" size="sm" class="w-44" :placeholder="t('fileActivity.fields.path')" data-testid="file-activity-path" />
        <Select
          v-if="tenantOptions"
          :model-value="tenant"
          :options="tenantOptions"
          :aria-label="t('fileActivity.fields.tenant')"
          size="sm"
          class="w-40"
          data-testid="file-activity-tenant"
          @update:model-value="(v) => (tenant = String(v ?? ''))"
        />
        <Select
          :model-value="storage"
          :options="storageOptions"
          :aria-label="t('fileActivity.fields.storage')"
          size="sm"
          class="w-40"
          data-testid="file-activity-storage"
          @update:model-value="(v) => (storage = String(v ?? ''))"
        />
        <Select
          :model-value="action"
          :options="actionOptions"
          :aria-label="t('fileActivity.fields.action')"
          size="sm"
          class="w-44"
          data-testid="file-activity-action"
          @update:model-value="(v) => (action = String(v ?? ''))"
        />
        <Select
          :model-value="protocol"
          :options="protocolOptions"
          :aria-label="t('fileActivity.fields.protocol')"
          size="sm"
          class="w-40"
          data-testid="file-activity-protocol"
          @update:model-value="(v) => (protocol = String(v ?? ''))"
        />
        <Select
          :model-value="client"
          :options="clientOptions"
          :aria-label="t('fileActivity.fields.client')"
          size="sm"
          class="w-44"
          data-testid="file-activity-client"
          @update:model-value="(v) => (client = String(v ?? ''))"
        />
        <Select
          :model-value="result"
          :options="resultOptions"
          :aria-label="t('fileActivity.fields.result')"
          size="sm"
          class="w-32"
          data-testid="file-activity-result"
          @update:model-value="(v) => (result = String(v ?? ''))"
        />
      </template>

      <template #cell-action="{ row }">
        <Badge size="xs" tone="violet" :title="(row as FileActivityRow).action">{{
          (row as FileActivityRow).action_label || (row as FileActivityRow).action
        }}</Badge>
      </template>
      <template #cell-result="{ row }">
        <Badge size="xs" :tone="(row as FileActivityRow).result === 'ok' ? 'emerald' : 'rose'">{{
          (row as FileActivityRow).result_label || (row as FileActivityRow).result
        }}</Badge>
      </template>
    </DataTable>

    <Modal
      :model-value="detail !== null"
      :title="t('common.details')"
      size="lg"
      @update:model-value="(v) => (v ? null : (detail = null))"
    >
      <dl v-if="detail" class="grid grid-cols-[auto,1fr] gap-x-4 gap-y-1.5 text-sm" data-testid="file-activity-detail">
        <dt class="text-zinc-500">{{ t('fileActivity.fields.time') }}</dt>
        <dd>{{ formatDate(detail.at, locale) }}</dd>
        <dt class="text-zinc-500">{{ t('fileActivity.fields.user') }}</dt>
        <dd>{{ whoOf(detail) }}</dd>
        <dt class="text-zinc-500">{{ t('fileActivity.fields.action') }}</dt>
        <dd>{{ detail.action_label || detail.action }}</dd>
        <dt class="text-zinc-500">{{ t('fileActivity.fields.storage') }}</dt>
        <dd>{{ detail.storage_name || '-' }}</dd>
        <dt class="text-zinc-500">{{ t('fileActivity.fields.path') }}</dt>
        <dd class="break-all">{{ whereOf(detail) }}</dd>
        <dt class="text-zinc-500">{{ t('fileActivity.fields.size') }}</dt>
        <dd>{{ sizeOf(detail) }}</dd>
        <template v-if="detail.version">
          <dt class="text-zinc-500">{{ t('fileActivity.fields.version') }}</dt>
          <dd class="break-all">{{ detail.version }}</dd>
        </template>
        <dt class="text-zinc-500">{{ t('fileActivity.fields.protocol') }}</dt>
        <dd>{{ detail.protocol_label || detail.protocol }}</dd>
        <template v-if="detail.client">
          <dt class="text-zinc-500">{{ t('fileActivity.fields.client') }}</dt>
          <dd>{{ detail.client_label || detail.client }}</dd>
        </template>
        <dt class="text-zinc-500">{{ t('fileActivity.fields.ip') }}</dt>
        <dd>{{ addressOf(detail) }}</dd>
        <dt class="text-zinc-500">{{ t('fileActivity.fields.result') }}</dt>
        <dd>{{ detail.result_label || detail.result }}</dd>
      </dl>
      <details v-if="detail" class="mt-3 text-xs">
        <summary class="cursor-pointer text-zinc-500">{{ t('audit.rawRecord') }}</summary>
        <pre class="mt-2 overflow-auto rounded-md bg-zinc-50 dark:bg-zinc-800 p-3 font-mono">{{
          JSON.stringify(detail, null, 2)
        }}</pre>
      </details>
    </Modal>
  </div>
</template>
