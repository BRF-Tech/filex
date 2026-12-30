<script setup lang="ts">
/**
 * Admin → Storage space (GitHub #212): what a storage quota's figure is made
 * of, what lies beside it, and the uploads still holding space - with a way to
 * end one that nobody comes back for.
 *
 * ⚠ The version history is shown APART and said not to count: added to the
 * others it would make a total no quota is held to.
 */
import { computed, onMounted, ref } from 'vue';
import { useI18n } from 'vue-i18n';
import { RefreshCw } from 'lucide-vue-next';
import { DataTable, type ContextAction, type DataColumn } from '@brftech/filex-core';

import { extractError } from '@/api/client';
import { storageSpaceApi, type OpenUpload, type OpenUploadsPage, type QuotaBreakdown } from '@/api/storageSpace';
import { useOperatorTenants } from '@/composables/useOperatorTenants';
import { useToastStore } from '@/stores/toast';
import { formatBytes, formatDate, formatInterval, formatNumber, formatPercent } from '@/lib/format';
import Badge from '@/components/ui/Badge.vue';
import Button from '@/components/ui/Button.vue';
import Modal from '@/components/ui/Modal.vue';
import Select from '@/components/ui/Select.vue';

const PAGE_SIZE = 50;

const { t, locale } = useI18n();
const toast = useToastStore();
const { operator, load: loadTenants, options: tenantOptions } = useOperatorTenants();

const tenant = ref<number | undefined>(undefined);
const parts = ref<QuotaBreakdown | null>(null);
const partsError = ref('');
const list = ref<OpenUploadsPage>({ uploads: [], total: 0 });
const loading = ref(false);
const page = ref(1);
const sort = ref<{ key: string; dir: 'asc' | 'desc' }>({ key: 'last_activity', dir: 'asc' });

/** Only the answer to the last question is drawn: another tenant may have
 *  been picked while this one was being counted. */
let asked = 0;

async function loadUploads(mine = ++asked) {
  loading.value = true;
  try {
    const res = await storageSpaceApi.uploads({
      tenant: tenant.value,
      limit: PAGE_SIZE,
      offset: (page.value - 1) * PAGE_SIZE,
      sort: sort.value.key,
      dir: sort.value.dir,
    });
    if (mine !== asked) return;
    list.value = res;
    // The page's last upload ended: back to the last page there is.
    const last = Math.max(1, Math.ceil(res.total / PAGE_SIZE));
    if (page.value > last) {
      page.value = last;
      await loadUploads();
    }
  } catch (err) {
    if (mine === asked) toast.error(extractError(err, t('errors.generic')));
  } finally {
    if (mine === asked) loading.value = false;
  }
}

async function load() {
  const mine = ++asked;
  const of = tenant.value;
  void loadUploads(mine);
  try {
    const b = await storageSpaceApi.breakdown(of);
    if (of !== tenant.value) return;
    parts.value = b;
    partsError.value = '';
  } catch (err) {
    if (of !== tenant.value) return;
    parts.value = null;
    partsError.value = extractError(err, t('errors.generic'));
  }
}

function pickTenant(v: string | number | null) {
  tenant.value = v == null || v === '' ? undefined : Number(v);
  parts.value = null;
  page.value = 1;
  void load();
}

function goPage(p: number) {
  page.value = p;
  void loadUploads();
}

function onSort(s: { key: string; dir: 'asc' | 'desc' }) {
  sort.value = s;
  page.value = 1;
  void loadUploads();
}

const scopeOptions = computed(() => [{ value: '', label: t('storageSpace.wholeServer') }, ...tenantOptions.value]);

const bytes = (n: number) => formatBytes(n, locale.value);

interface Line {
  id: string;
  label: string;
  value: string;
  hint?: string;
}

const counted = computed<Line[]>(() => {
  const p = parts.value;
  if (!p) return [];
  const out: Line[] = [
    { id: 'live', label: t('storageSpace.live'), value: bytes(p.live_bytes) },
    { id: 'trash', label: t('storageSpace.trash'), value: bytes(p.trash_bytes), hint: t('storageSpace.trashHint') },
    { id: 'pending', label: t('storageSpace.pending'), value: bytes(p.pending_bytes), hint: t('storageSpace.pendingHint') },
  ];
  if (p.unmatched_bytes !== 0) {
    const sign = p.unmatched_bytes < 0 ? '-' : '';
    out.push({
      id: 'unmatched',
      label: t('storageSpace.unmatched'),
      value: sign + bytes(Math.abs(p.unmatched_bytes)),
      hint: t('storageSpace.unmatchedHint', { action: t('users.quota.recompute') }),
    });
  }
  return out;
});

const total = computed(() => {
  const p = parts.value;
  if (!p) return '';
  if (!p.quota_bytes) return bytes(p.counted_bytes);
  return t('storageSpace.ofQuota', {
    used: bytes(p.counted_bytes),
    quota: bytes(p.quota_bytes),
    percent: formatPercent((p.counted_bytes / p.quota_bytes) * 100, locale.value),
  });
});

const totalHint = computed(() => {
  const p = parts.value;
  if (!p) return '';
  if (p.scope === 'server') return t('storageSpace.serverTotalHint');
  return p.quota_bytes ? '' : t('storageSpace.noQuota');
});

const beside = computed<Line[]>(() => {
  const p = parts.value;
  if (!p) return [];
  const gone = p.gone_version_bytes
    ? ` ${t('storageSpace.versionsGoneHint', { size: bytes(p.gone_version_bytes) })}`
    : '';
  const out: Line[] = [
    {
      id: 'versions',
      label: t('storageSpace.versions'),
      value: bytes(p.version_bytes),
      hint: t('storageSpace.versionsHint', { n: formatNumber(p.version_count, locale.value) }, p.version_count) + gone,
    },
  ];
  if (p.shared_storage_bytes) {
    out.push({ id: 'shared', label: t('storageSpace.shared'), value: bytes(p.shared_storage_bytes), hint: t('storageSpace.sharedHint') });
  }
  if (p.unowned_bytes) {
    out.push({ id: 'unowned', label: t('storageSpace.unowned'), value: bytes(p.unowned_bytes), hint: t('storageSpace.unownedHint') });
  }
  return out;
});

const columns = computed<DataColumn<OpenUpload>[]>(() => [
  { id: 'path', label: t('storageSpace.uploads.file'), width: 260 },
  { id: 'owner', label: t('storageSpace.uploads.owner'), width: 140 },
  { id: 'state', label: t('storageSpace.uploads.state'), width: 130 },
  { id: 'reserved_bytes', label: t('storageSpace.uploads.reserved'), align: 'right', width: 110 },
  { id: 'received_bytes', label: t('storageSpace.uploads.received'), align: 'right', sortable: true, sortDir: 'desc', width: 150 },
  { id: 'last_activity', label: t('storageSpace.uploads.lastActivity'), sortable: true, width: 170, min: 150 },
  { id: 'cleanup_at', label: t('storageSpace.uploads.cleanup'), width: 170, min: 150 },
]);

const STATE_TONE = { staging: 'sky', committing: 'emerald', failed: 'rose' } as const;

function cleanupText(u: OpenUpload): string {
  if (!u.cleanup_at) return '-';
  return Date.parse(u.cleanup_at) <= Date.now() ? t('storageSpace.uploads.cleanupDue') : formatDate(u.cleanup_at, locale.value);
}

const footNote = computed(() => {
  const { idle_ttl_seconds: ttl, sweep_interval_seconds: every } = list.value;
  if (!ttl || !every) return undefined;
  return t('storageSpace.uploads.cleanupNote', {
    ttl: formatInterval(ttl, locale.value),
    every: formatInterval(every, locale.value),
  });
});

function rowActions(u: OpenUpload): ContextAction[] {
  return [
    {
      key: 'cancel',
      label: t('storageSpace.cancel.action'),
      icon: 'delete',
      danger: true,
      disabled: !u.cancellable,
      title: u.cancellable ? undefined : t(`storageSpace.cancel.not_${u.state === 'committing' ? 'stored' : 'file'}`),
    },
  ];
}

const cancelling = ref<OpenUpload | null>(null);
const cancelBusy = ref(false);

async function cancelUpload() {
  const u = cancelling.value;
  if (!u || cancelBusy.value) return;
  cancelBusy.value = true;
  try {
    await storageSpaceApi.cancelUpload(u.id);
    toast.success(t('storageSpace.cancel.done', { size: bytes(u.reserved_bytes) }));
  } catch (err) {
    // Finished or gone meanwhile: the server's sentence, and the list as it is.
    toast.error(extractError(err, t('errors.generic')));
  } finally {
    cancelBusy.value = false;
    cancelling.value = null;
  }
  await load();
}

function nameOf(u: OpenUpload): string {
  return u.path.split('/').pop() || t('storageSpace.uploads.elsewhere');
}

onMounted(() => {
  void loadTenants();
  void load();
});
</script>

<template>
  <section class="space-y-4">
    <header class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h1 class="text-2xl font-semibold">{{ t('storageSpace.title') }}</h1>
        <p class="text-sm text-zinc-500">{{ t('storageSpace.subtitle') }}</p>
      </div>
      <div class="flex items-center gap-2">
        <Select
          v-if="operator"
          data-testid="space-tenant"
          class="w-56"
          size="sm"
          :aria-label="t('storageSpace.scope')"
          :model-value="tenant == null ? '' : tenant"
          :options="scopeOptions"
          @update:model-value="pickTenant"
        />
        <Button variant="ghost" data-testid="space-refresh" :aria-label="t('common.refresh')" :title="t('common.refresh')" @click="load">
          <RefreshCw :size="14" />
        </Button>
      </div>
    </header>

    <p v-if="partsError" class="error-text" role="alert" data-testid="space-error">{{ partsError }}</p>
    <div v-else class="grid gap-4 lg:grid-cols-2">
      <div class="card card-body" data-testid="space-counted">
        <h2 class="font-semibold">{{ t('storageSpace.countedTitle') }}</h2>
        <p v-if="!parts" class="mt-3 text-sm text-zinc-500" role="status">{{ t('storageSpace.counting') }}</p>
        <dl v-else class="fx-space">
          <div v-for="l in counted" :key="l.id" class="fx-space__line" :data-testid="`space-${l.id}`">
            <dt>
              {{ l.label }}<span v-if="l.hint" class="fx-space__hint">{{ l.hint }}</span>
            </dt>
            <dd>{{ l.value }}</dd>
          </div>
          <div class="fx-space__line fx-space__line--total" data-testid="space-total">
            <dt>
              {{ t('storageSpace.total') }}<span v-if="totalHint" class="fx-space__hint">{{ totalHint }}</span>
            </dt>
            <dd>{{ total }}</dd>
          </div>
        </dl>
      </div>
      <div class="card card-body" data-testid="space-beside">
        <h2 class="font-semibold">{{ t('storageSpace.besideTitle') }}</h2>
        <p v-if="!parts" class="mt-3 text-sm text-zinc-500" role="status">{{ t('storageSpace.counting') }}</p>
        <template v-else>
          <dl class="fx-space">
            <div v-for="l in beside" :key="l.id" class="fx-space__line" :data-testid="`space-${l.id}`">
              <dt>
                {{ l.label }}<span v-if="l.hint" class="fx-space__hint">{{ l.hint }}</span>
              </dt>
              <dd>{{ l.value }}</dd>
            </div>
          </dl>
          <p class="fx-space__hint mt-3">{{ t('storageSpace.measuredAt', { when: formatDate(parts.measured_at, locale) }) }}</p>
        </template>
      </div>
    </div>

    <div>
      <h2 class="font-semibold">{{ t('storageSpace.uploads.title') }}</h2>
      <p class="text-sm text-zinc-500">{{ t('storageSpace.uploads.subtitle') }}</p>
    </div>
    <DataTable
      table-id="admin.storage-space.uploads"
      :columns="columns"
      :rows="list.uploads"
      :loading="loading"
      row-key="id"
      :sort="sort"
      :total="list.total"
      :page="page"
      :page-size="PAGE_SIZE"
      :foot-note="footNote"
      :empty="t('storageSpace.uploads.empty')"
      :row-actions="(row: OpenUpload) => rowActions(row)"
      :row-actions-test-id="(row: OpenUpload) => `space-actions-${row.id}`"
      @row-action="(_key: string, row: OpenUpload) => (cancelling = row)"
      @sort="onSort"
      @page="goPage"
    >
      <template #cell-path="{ row }">
        <div>
          <span class="font-medium">{{ nameOf(row) }}</span>
          <span v-if="row.path" class="tbl-sub tbl-clamp" :title="`${row.storage_name}:/${row.path}`">{{ row.storage_name }}:/{{ row.path }}</span>
        </div>
      </template>
      <template #cell-owner="{ row }">
        <span class="tbl-clamp" :title="row.owner_name">{{ row.owner_name || '-' }}</span>
      </template>
      <template #cell-state="{ row }">
        <Badge :tone="STATE_TONE[row.state as OpenUpload['state']] ?? 'zinc'">{{ t(`storageSpace.uploads.state_${row.state}`) }}</Badge>
      </template>
      <template #cell-reserved_bytes="{ row }">
        <span class="tabular-nums">{{ bytes(row.reserved_bytes) }}</span>
      </template>
      <template #cell-received_bytes="{ row }">
        <span class="tabular-nums">{{
          t('storageSpace.uploads.receivedOf', { received: bytes(row.received_bytes), total: bytes(row.total_bytes) })
        }}</span>
      </template>
      <template #cell-last_activity="{ row }">
        <span class="whitespace-nowrap">{{ formatDate(row.last_activity_at, locale) }}</span>
      </template>
      <template #cell-cleanup_at="{ row }">
        <span class="whitespace-nowrap">{{ cleanupText(row) }}</span>
      </template>
    </DataTable>

    <Modal
      :model-value="cancelling !== null"
      :title="t('storageSpace.cancel.title')"
      :prevent-close="cancelBusy"
      @update:model-value="(v: boolean) => { if (!v) cancelling = null; }"
    >
      <template v-if="cancelling">
        <p class="text-sm">
          {{
            t('storageSpace.cancel.body', {
              name: nameOf(cancelling),
              owner: cancelling.owner_name || '-',
              received: bytes(cancelling.received_bytes),
              total: bytes(cancelling.total_bytes),
            })
          }}
        </p>
        <p class="mt-3 text-sm font-medium" data-testid="space-cancel-warning">{{ t('storageSpace.cancel.warning') }}</p>
      </template>
      <template #footer>
        <Button variant="ghost" :disabled="cancelBusy" @click="cancelling = null">{{ t('storageSpace.cancel.keep') }}</Button>
        <Button variant="danger" data-testid="space-cancel-confirm" :loading="cancelBusy" @click="cancelUpload">
          {{ t('storageSpace.cancel.action') }}
        </Button>
      </template>
    </Modal>
  </section>
</template>

<style scoped>
.fx-space {
  margin-top: 0.75rem;
}
.fx-space__line {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 1rem;
  padding: 0.5rem 0;
  border-top: 1px solid var(--fe-border-soft);
  font-size: 0.875rem;
}
.fx-space__line dd {
  flex: none;
  font-variant-numeric: tabular-nums;
  text-align: end;
}
.fx-space__line--total {
  font-weight: 600;
}
.fx-space__line--total dd {
  max-width: 60%;
}
.fx-space__hint {
  display: block;
  font-size: 0.75rem;
  font-weight: 400;
  color: var(--fe-text-muted);
}
</style>
