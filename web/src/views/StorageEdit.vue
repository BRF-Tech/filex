<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { useI18n } from 'vue-i18n';
import {
  ArrowLeft,
  Save,
  RefreshCcw,
  Trash2,
  Activity,
  AlertTriangle,
} from 'lucide-vue-next';

import { StoragesApi } from '@/api/storages';
import { useStoragesStore } from '@/stores/storages';
import { useSyncNow } from '@/composables/useSyncNow';
import { useStorageDelete } from '@/composables/useStorageDelete';
import { useStorageDriversStore } from '@/stores/storageDrivers';
import { useToastStore } from '@/stores/toast';
import { useCapabilitiesStore } from '@/stores/capabilities';
import { extractError } from '@/api/client';
import { secretNeededOf, type SecretNeeded } from '@/lib/secretNeeded';
import type { DriftReport, OpenStorage, StorageRef, SyncMode, SyncRun } from '@/api/types';
import { formatBytes, formatDate, formatDuration, formatNumber, formatRelative } from '@/lib/format';
import { minutesFromSeconds, secondsFromMinutes } from '@/lib/syncInterval';
import { publicActiveOf, withPublicActive } from '@/lib/storagePublicActive';
import { protocolVersionsOf, withProtocolVersions } from '@/lib/storageProtocolVersions';
import StorageProtocolVersions from '@/components/StorageProtocolVersions.vue';

import Button from '@/components/ui/Button.vue';
import Input from '@/components/ui/Input.vue';
import Toggle from '@/components/ui/Toggle.vue';
import Badge from '@/components/ui/Badge.vue';
import Modal from '@/components/ui/Modal.vue';
import Spinner from '@/components/ui/Spinner.vue';
import { DataTable, StorageTags, type DataColumn } from '@brftech/filex-core';
import { syncStateLabel, syncTone } from '@/lib/syncTone';
import StorageDriverFields from '@/components/StorageDriverFields.vue';
import StorageSyncMode from '@/components/StorageSyncMode.vue';
import StorageIntervalAdvice from '@/components/StorageIntervalAdvice.vue';
import StorageLiveWatchOffer from '@/components/StorageLiveWatchOffer.vue';
import StorageCatalogStatus from '@/components/StorageCatalogStatus.vue';
import StorageAccess from '@/components/StorageAccess.vue';
import StorageWatchAgent from '@/components/StorageWatchAgent.vue';
import OpenFirstSignInNotice from '@/components/OpenFirstSignInNotice.vue';
import StoragePublicAccess from '@/components/StoragePublicAccess.vue';

const { t, locale } = useI18n();
const route = useRoute();
const router = useRouter();
const storages = useStoragesStore();
const drivers = useStorageDriversStore();
const toast = useToastStore();
const caps = useCapabilitiesStore();
/** Where a storage points is the platform operator's; the server refuses a
 *  tenant's administrator the change. */
const locationLocked = computed(() => caps.data?.caller_platform === false);

const id = computed(() => Number(route.params.id));
const item = ref<StorageRef | null>(null);
const loading = ref(true);
/** How many files this storage counts — the number "{n} files" agrees with. */
const fileCount = computed(() => item.value?.stats?.file_count ?? item.value?.file_count ?? 0);

const name = ref('');
const enabled = ref(true);
const readOnly = ref(false);
const publicRead = ref(false);
/** Its pages and scripts run on the S3 address (task #506); in `config`. */
const publicActive = ref(false);
/** Versions of files overwritten over SFTP, FTPS and NFS; in `config`. */
const protocolVersions = ref(false);
const rbacEnabled = ref(false);
/** Poll cadence in minutes; '' = the server default. Seconds on the wire. */
const syncIntervalMin = ref<number | ''>('');
/** How the catalog is kept current (StorageSyncMode). */
const syncMode = ref<SyncMode | 'push' | ''>('');
const config = ref<Record<string, unknown>>({});
/** The storage's scan settings (issue #44), kept in the same config map. */
const scanFields = computed(() => drivers.scanFields(item.value?.driver));

// Renaming is not cosmetic: the name is the first path segment on every file
// protocol, so a mount or bookmark that used the old one stops resolving. The
// warning is shown while the field differs from what is saved, which is the
// only moment it can still be reconsidered.
/**
 * Task #381 - this storage is open to every account a sign-in provider opens at
 * a first sign-in (`open_first_sign_in`, the server's judgement). Read with
 * the SAVED switch: the moment access control is on (the Access section's
 * dialog, or a save), the warning goes, without waiting for a reload.
 */
const openHere = computed<OpenStorage[]>(() => {
  const s = item.value;
  if (!s || s.rbac_enabled !== false || !s.open_first_sign_in?.length) return [];
  return [{ id: s.id, name: s.name, providers: s.open_first_sign_in }];
});

const nameChanged = computed(
  () => !!item.value && name.value.trim() !== '' && name.value.trim() !== item.value.name,
);

async function copyUID() {
  if (!item.value?.uid) return;
  try {
    await navigator.clipboard.writeText(item.value.uid);
    toast.success(t('common.copied'));
  } catch {
    // A page served without a secure context has no clipboard. The value is
    // on screen and selectable, so there is nothing to rescue and nothing
    // worth an error toast about.
  }
}

const saving = ref(false);
const showDelete = ref(false);
const del = useStorageDelete();
const deleting = del.busy;

const testing = ref(false);
const testResult = ref<{ ok: boolean; error?: string } | null>(null);
/** The server asked for a saved credential again: said under its field. */
const secretNeeded = ref<SecretNeeded | null>(null);

const runs = ref<SyncRun[]>([]);
const runsLoading = ref(false);
const drift = ref<DriftReport | null>(null);
const driftLoading = ref(false);

async function load() {
  loading.value = true;
  try {
    const s = await StoragesApi.get(id.value);
    item.value = s;
    name.value = s.name;
    enabled.value = s.enabled;
    readOnly.value = s.read_only;
    publicRead.value = s.public_access === 'read';
    publicActive.value = publicRead.value && publicActiveOf(s.config);
    protocolVersions.value = protocolVersionsOf(s.config);
    rbacEnabled.value = s.rbac_enabled ?? false;
    syncIntervalMin.value = minutesFromSeconds(s.sync_interval_s);
    syncMode.value = s.sync_mode ?? '';
    config.value = { ...(s.config ?? {}) };
    await Promise.allSettled([loadRuns(), loadDrift()]);
  } catch (e: unknown) {
    toast.error(extractError(e, t('errors.generic')));
    router.replace({ name: 'storages' });
  } finally {
    loading.value = false;
  }
}

/**
 * The lazy catalog's block, refreshed on its own (every few seconds while the
 * background pass works), never through load(), which would overwrite a form
 * somebody is in the middle of editing.
 */
async function refreshCatalogue() {
  try {
    const s = await StoragesApi.get(id.value);
    if (item.value) {
      item.value = {
        ...item.value,
        catalogue: s.catalogue,
        coverage: s.coverage,
        stats: s.stats,
        last_sync_at: s.last_sync_at,
        // #351: a save answers with the row alone; what is offered about
        // watching it comes from here.
        sync_suggestion: s.sync_suggestion,
        filesystem: s.filesystem,
        // #381: a save answers with the row alone; whether a first sign-in
        // opens the storage comes from here (a save that turns access
        // control off draws the warning).
        open_first_sign_in: s.open_first_sign_in,
      };
    }
  } catch {
    // The next tick tries again; the block keeps what it showed.
  }
}
let catalogueTimer: ReturnType<typeof setInterval> | undefined;
onMounted(() => {
  catalogueTimer = setInterval(() => {
    if (item.value?.catalogue && !item.value.catalogue.complete) void refreshCatalogue();
  }, 5000);
});
onUnmounted(() => {
  if (catalogueTimer) clearInterval(catalogueTimer);
});

async function loadRuns() {
  runsLoading.value = true;
  try {
    runs.value = await StoragesApi.syncHistory(id.value, 10);
  } finally {
    runsLoading.value = false;
  }
}

async function loadDrift() {
  driftLoading.value = true;
  try {
    drift.value = await StoragesApi.drift(id.value);
  } catch {
    drift.value = null;
  } finally {
    driftLoading.value = false;
  }
}

async function save() {
  saving.value = true;
  secretNeeded.value = null;
  try {
    const updated = await storages.update(id.value, {
      name: name.value.trim(),
      enabled: enabled.value,
      read_only: readOnly.value,
      public_access: publicRead.value ? 'read' : '',
      rbac_enabled: rbacEnabled.value,
      sync_interval_s: secondsFromMinutes(syncIntervalMin.value),
      // A legacy `push` row keeps what it has: the server refuses to write it.
      ...(syncMode.value && syncMode.value !== 'push' ? { sync_mode: syncMode.value } : {}),
      config: withProtocolVersions(
        withPublicActive(config.value, publicRead.value, publicActive.value),
        protocolVersions.value,
      ),
    });
    item.value = updated;
    void refreshCatalogue();
    toast.success(t('storages.updatedOk'));
  } catch (e: unknown) {
    secretNeeded.value = secretNeededOf(e, t('errors.generic'));
    toast.error(extractError(e, t('errors.generic')));
  } finally {
    saving.value = false;
  }
}

// The runs table is read again when the scan starts and when it ends.
const scan = useSyncNow({ onEnd: () => loadRuns() });

/**
 * #351 - the storage was switched to live watching with the offer's one
 * click. The form's own mode follows, so its next Save does not put `poll`
 * back.
 */
function onLiveWatching(updated: StorageRef) {
  syncMode.value = 'lazy';
  if (item.value) item.value = { ...item.value, sync_mode: updated.sync_mode ?? 'lazy', sync_suggestion: undefined };
  void refreshCatalogue();
}

/**
 * #117 — the Access section turned per-item access control on (its own
 * dialog, after choosing who keeps access). The form's switch follows: left
 * at its old value, the next Save would have turned it off again.
 */
function onRbacEnabled(updated: StorageRef) {
  rbacEnabled.value = true;
  if (item.value) item.value = { ...item.value, rbac_enabled: updated.rbac_enabled ?? true };
}

async function syncNow() {
  await scan.press(id.value, name.value || storages.find(id.value)?.name || `#${id.value}`);
  await loadRuns();
}

async function confirmDelete() {
  const gone = await del.remove({ id: id.value, name: name.value || `#${id.value}` });
  showDelete.value = false;
  // The list says "Deleting…" on a storage the server is still deleting, and
  // drops it when it is done.
  if (gone) router.replace({ name: 'storages' });
}

async function test() {
  if (!item.value) return;
  testing.value = true;
  secretNeeded.value = null;
  testResult.value = null;
  try {
    testResult.value = await StoragesApi.testConnection({
      // The saved storage: a password the form was shown masked is tested
      // with the one the server keeps.
      id: id.value,
      name: name.value,
      driver: item.value.driver,
      config: config.value,
      read_only: readOnly.value,
    });
  } catch (e: unknown) {
    secretNeeded.value = secretNeededOf(e, t('errors.generic'));
    testResult.value = { ok: false, error: extractError(e, t('errors.generic')) };
  } finally {
    testing.value = false;
  }
}

function rowDuration(r: SyncRun): string {
  if (!r.finished_at) return '-';
  const ms = new Date(r.finished_at).getTime() - new Date(r.started_at).getTime();
  return formatDuration(ms / 1000, locale.value);
}

// Defensive zero-fill so rows with missing fields render "0"
// instead of literal "undefined".
function num(n: number | null | undefined): string {
  return typeof n === 'number' && Number.isFinite(n) ? String(n) : '0';
}

/** How long a run took, in ms — what the Duration column SORTS by, so "2m"
 *  lands after "45s" rather than before it. Unfinished runs sort last. */
function runMs(r: SyncRun): number | null {
  if (!r.finished_at) return null;
  return new Date(r.finished_at).getTime() - new Date(r.started_at).getTime();
}

/* The explorer's table (DataTable), remembered on the account under
 * `admin.storage.runs`. The last ten runs are all on screen, so sorting them
 * is honest. */
const runColumns = computed<DataColumn<SyncRun>[]>(() => [
  {
    id: 'started_at',
    label: t('sync.fields.started'),
    sortable: true,
    sortDir: 'desc',
    width: 170,
    format: (r: SyncRun) => (r.started_at ? formatDate(r.started_at, locale.value) : '-'),
    sortValue: (r: SyncRun) => (r.started_at ? Date.parse(r.started_at) : null),
  },
  {
    id: 'duration',
    label: t('sync.fields.duration'),
    sortable: true,
    width: 110,
    format: rowDuration,
    sortValue: runMs,
  },
  { id: 'state', label: t('sync.fields.state'), sortable: true, width: 110, sortValue: (r) => syncStateLabel(r.state, t) },
  {
    id: 'added',
    label: '+',
    align: 'right',
    sortable: true,
    width: 70,
    format: (r: SyncRun) => num(r.added),
    sortValue: (r: SyncRun) => r.added ?? 0,
  },
  {
    id: 'updated',
    label: '~',
    align: 'right',
    sortable: true,
    width: 70,
    format: (r: SyncRun) => num(r.updated),
    sortValue: (r: SyncRun) => r.updated ?? 0,
  },
  {
    id: 'deleted',
    label: '-',
    align: 'right',
    sortable: true,
    width: 70,
    format: (r: SyncRun) => num(r.deleted),
    sortValue: (r: SyncRun) => r.deleted ?? 0,
  },
  // #353: the most memory filex held while the run walked (the whole
  // process); '-' for a run from before it was measured.
  {
    id: 'peak_mem',
    label: t('sync.fields.peakMemory'),
    align: 'right',
    sortable: true,
    width: 120,
    format: (r: SyncRun) => (r.peak_mem_bytes ? formatBytes(r.peak_mem_bytes, locale.value, 1024) : '-'),
    sortValue: (r: SyncRun) => r.peak_mem_bytes ?? 0,
  },
]);

onMounted(load);
</script>

<template>
  <div
    v-if="loading"
    class="card card-body text-center text-zinc-500"
  >
    <Spinner />
  </div>
  <div
    v-else-if="item"
    class="space-y-5"
  >
    <div class="flex items-end justify-between gap-4 flex-wrap">
      <div class="min-w-0">
        <h1 class="text-xl font-semibold flex items-center gap-2">
          {{ item.name }}
          <StorageTags :driver="item.driver" :read-only="item.read_only" :enabled="item.enabled" :locale="locale" />
          <Badge v-if="item.public_access === 'read'" tone="rose" data-testid="storage-public-badge">
            {{ t('storages.publicAccess.badge') }}
          </Badge>
        </h1>
        <p class="text-sm text-zinc-500 dark:text-zinc-400">
          {{ formatBytes(item.stats?.total_size_bytes ?? item.total_bytes ?? 0, locale) }} ·
          <!-- ⚠ The count is IN the message ("{n} files"), with its plural
               forms — see Storages.vue, which draws the same line. -->
          {{ t('storages.fileCount', { n: formatNumber(fileCount, locale) }, fileCount) }}
        </p>
      </div>
      <div class="flex items-center gap-2">
        <Button
          variant="ghost"
          size="sm"
          @click="router.push({ name: 'storages' })"
        >
          <ArrowLeft class="h-4 w-4" />
          {{ t('common.back') }}
        </Button>
        <Button
          variant="outline"
          size="sm"
          :loading="scan.isBusy(id)"
          :disabled="storages.deleting(id)"
          @click="syncNow"
        >
          <RefreshCcw class="h-4 w-4" />
          {{ t('common.syncNow') }}
        </Button>
      </div>
    </div>

    <OpenFirstSignInNotice :storages="openHere" here />

    <form
      class="card card-body space-y-3"
      @submit.prevent="save"
    >
      <Input
        v-model="name"
        :label="t('storages.fields.name')"
        required
      />
      <p
        v-if="nameChanged"
        class="-mt-1 text-xs text-amber-600 dark:text-amber-500"
      >
        {{ t('storages.fields.nameChangedWarning') }}
      </p>

      <div
        v-if="item.uid"
        class="rounded-md border border-zinc-200 dark:border-zinc-700 p-3 text-xs space-y-2"
      >
        <p class="font-medium text-zinc-700 dark:text-zinc-200">
          {{ t('storages.fields.stableAddress') }}
        </p>
        <p class="text-zinc-500 dark:text-zinc-400">
          {{ t('storages.fields.stableAddressHint') }}
        </p>
        <button
          type="button"
          class="font-mono break-all text-start w-full rounded bg-zinc-100 dark:bg-zinc-800 px-2 py-1 hover:bg-zinc-200 dark:hover:bg-zinc-700"
          :title="t('common.copy')"
          @click="copyUID"
        >
          {{ item.uid }}
        </button>
        <p class="font-mono text-zinc-500 dark:text-zinc-400 break-all">
          /dav/{{ item.uid }}/
        </p>
      </div>
      <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
        <Toggle
          v-model="enabled"
          :label="t('common.enabled')"
        />
        <Toggle
          v-model="readOnly"
          :label="t('storages.fields.readOnly')"
        />
        <Toggle
          v-model="rbacEnabled"
          :label="t('storages.fields.rbac')"
        />
        <p class="text-xs text-zinc-500 dark:text-zinc-400 -mt-1">
          {{ t('storages.fields.rbacHint') }}
        </p>
      </div>
      <StoragePublicAccess
        v-model="publicRead"
        v-model:active-content="publicActive"
        :locked="item.can_set_public_access === false"
        :active-locked="item.can_set_public_active_content === false"
      />
      <StorageProtocolVersions v-model="protocolVersions" />
      <Input
        v-model="syncIntervalMin"
        type="number"
        :min="1"
        :step="1"
        :label="t('storages.fields.syncInterval')"
        :hint="t('storages.fields.syncIntervalHint')"
        placeholder="15"
        data-testid="storage-sync-interval"
      />
      <StorageIntervalAdvice
        :storage-id="id"
        :mode="syncMode === 'push' ? '' : syncMode"
        :interval-min="syncIntervalMin"
        @apply="(m: number) => (syncIntervalMin = m)"
      />
      <StorageSyncMode
        v-model:mode="syncMode"
        v-model:config="config"
        :driver="item.driver"
      />
      <hr class="divider" />
      <StorageDriverFields
        v-model="config"
        :driver="item.driver"
        :secret-needed="secretNeeded"
        :location-locked="locationLocked"
        data-testid="storage-driver-fields"
      />
      <template v-if="scanFields.length">
        <hr class="divider" />
        <StorageDriverFields
          v-model="config"
          :fields="scanFields"
          data-testid="storage-scan-fields"
        />
      </template>

      <div
        v-if="testResult"
        class="rounded-md border p-3 text-sm"
        :class="testResult.ok ? 'border-emerald-300 bg-emerald-50 dark:bg-emerald-500/10 dark:border-emerald-500/30 text-emerald-700 dark:text-emerald-300' : 'border-rose-300 bg-rose-50 dark:bg-rose-500/10 dark:border-rose-500/30 text-rose-700 dark:text-rose-300'"
      >
        <p v-if="testResult.ok">
          {{ t('storages.actions.ok') }}
        </p>
        <p
          v-else
          class="font-mono break-all"
        >
          {{ testResult.error }}
        </p>
      </div>

      <div class="flex flex-wrap items-center justify-between gap-2 pt-2">
        <Button
          type="button"
          variant="outline"
          :loading="testing"
          @click="test"
        >
          <Activity class="h-4 w-4" />
          {{ t('storages.actions.test') }}
        </Button>
        <div class="flex items-center gap-2">
          <Button
            type="button"
            variant="danger"
            @click="showDelete = true"
          >
            <Trash2 class="h-4 w-4" />
            {{ t('common.delete') }}
          </Button>
          <Button
            type="submit"
            :loading="saving"
          >
            <Save class="h-4 w-4" />
            {{ t('common.save') }}
          </Button>
        </div>
      </div>
    </form>

    <!-- #351 - live watching offered to a storage that polls, and a word on a
         network filesystem, where a watch cannot be trusted. -->
    <StorageLiveWatchOffer
      :storage="item"
      @switched="onLiveWatching"
    />

    <!-- #117 — the whole storage given to people and groups, right under the
         form whose switch decides whether any of it applies. -->
    <StorageAccess
      :storage-id="id"
      :storage-name="item.name"
      :rbac-enabled="item.rbac_enabled ?? false"
      @rbac-enabled="onRbacEnabled"
    />
    <StorageWatchAgent :storage-id="id" :driver="item.driver" />

    <section
      v-if="item.catalogue"
      class="card"
    >
      <header class="card-header flex items-center justify-between">
        <h2 class="text-sm font-semibold">
          {{ t('storages.catalog.title') }}
        </h2>
        <Button
          variant="ghost"
          size="xs"
          :aria-label="t('common.refresh')"
          @click="refreshCatalogue"
        >
          <RefreshCcw class="h-3.5 w-3.5" />
        </Button>
      </header>
      <div class="card-body">
        <StorageCatalogStatus :catalogue="item.catalogue" />
      </div>
    </section>

    <section class="card">
      <header class="card-header flex items-center justify-between">
        <h2 class="text-sm font-semibold">
          {{ t('storages.actions.syncHistory') }}
        </h2>
        <Button
          variant="ghost"
          size="xs"
          :loading="runsLoading"
          @click="loadRuns"
        >
          <RefreshCcw class="h-3.5 w-3.5" />
        </Button>
      </header>
      <DataTable
        table-id="admin.storage.runs"
        :columns="runColumns"
        :rows="runs"
        row-key="id"
        :loading="runsLoading"
        :empty="t('sync.noResults')"
      >
        <template #cell-state="{ row }">
          <Badge :tone="syncTone((row as SyncRun).state)" size="xs" data-testid="storage-run-state">
            {{ syncStateLabel((row as SyncRun).state, t) }}
          </Badge>
        </template>
      </DataTable>
    </section>

    <section class="card">
      <header class="card-header flex items-center justify-between">
        <h2 class="text-sm font-semibold">
          {{ t('storages.actions.drift') }}
        </h2>
        <Button
          variant="ghost"
          size="xs"
          :loading="driftLoading"
          @click="loadDrift"
        >
          <RefreshCcw class="h-3.5 w-3.5" />
        </Button>
      </header>
      <div class="card-body">
        <div
          v-if="driftLoading"
          class="text-center text-zinc-500"
        >
          <Spinner />
        </div>
        <div
          v-else-if="!drift"
          class="text-sm text-zinc-500"
        >
          -
        </div>
        <div
          v-else
          class="grid grid-cols-2 sm:grid-cols-4 gap-3 text-sm"
        >
          <div>
            <p class="text-xs text-zinc-500">
              {{ t('storages.drift.missingInDb') }}
            </p>
            <p class="font-semibold">
              {{ drift.missing_in_db }}
            </p>
          </div>
          <div>
            <p class="text-xs text-zinc-500">
              {{ t('storages.drift.missingInStorage') }}
            </p>
            <p class="font-semibold">
              {{ drift.missing_in_storage }}
            </p>
          </div>
          <div>
            <p class="text-xs text-zinc-500">
              {{ t('storages.drift.sizeMismatch') }}
            </p>
            <p class="font-semibold">
              {{ drift.size_mismatch }}
            </p>
          </div>
          <div>
            <p class="text-xs text-zinc-500">
              {{ t('storages.drift.hashMismatch') }}
            </p>
            <p class="font-semibold">
              {{ drift.hash_mismatch }}
            </p>
          </div>
          <div class="col-span-full text-xs text-zinc-500">
            {{ formatRelative(drift.generated_at, locale) }}
          </div>
        </div>
      </div>
    </section>

    <Modal
      v-model="showDelete"
      :title="t('common.delete')"
      size="sm"
    >
      <p class="text-sm text-zinc-700 dark:text-zinc-300 flex items-start gap-2">
        <AlertTriangle class="h-4 w-4 text-amber-500 shrink-0 mt-0.5" />
        <span>{{ t('storages.deleteConfirm', { name: item.name }) }}</span>
      </p>
      <template #footer>
        <Button
          variant="ghost"
          @click="showDelete = false"
        >
          {{ t('common.cancel') }}
        </Button>
        <Button
          variant="danger"
          :loading="deleting"
          @click="confirmDelete"
        >
          {{ t('common.yesDelete') }}
        </Button>
      </template>
    </Modal>
  </div>
</template>
