<script setup lang="ts">
/**
 * "Files without an entry" on the admin's Trash page: files under a storage's
 * trash folder that no row of the catalogue stands for. A delete that was cut
 * short left them there; the list above never shows them, retention never
 * removes them, and nobody knows whose they were. So only this page, an
 * administrator's, shows them, and nothing happens to them on its own.
 *
 * The SERVER looks (`GET /admin/trash/strays`, trash.Service.Strays) and does
 * both ways out: into a folder of the same storage, or gone for good, asked
 * twice. A look reads the storage's whole trash folder, so it runs when it is
 * asked for, one storage at a time.
 */
import { computed, ref, watch } from 'vue';
import { useI18n } from 'vue-i18n';
import {
  DataTable,
  DestinationPickerModal,
  useFileApi,
  type ContextAction,
  type DataColumn,
  type ExplorerConfig,
} from '@brftech/filex-core';

import { trashApi, type TrashStray, type TrashStrayResult } from '@/api/trash';
import { extractError } from '@/api/client';
import { getServerRoot } from '@/api/runtimeConfig';
import { explorerAuth } from '@/lib/explorerConfig';
import { formatBytes, formatDate } from '@/lib/format';
import { liveTheme } from '@/lib/theme';
import { useToastStore } from '@/stores/toast';
import ProtectedDeleteDialog from '@/components/ProtectedDeleteDialog.vue';
import Button from '@/components/ui/Button.vue';
import Modal from '@/components/ui/Modal.vue';
import Select from '@/components/ui/Select.vue';

const props = defineProps<{ storages: Array<{ id: number; name: string }> }>();

const { t, locale } = useI18n();
const toast = useToastStore();

/** How many files one request takes: a long selection shows how far it is. */
const PART = 50;
const PAGE = 100;

const storageId = ref('');
const storage = computed(() => props.storages.find((s) => String(s.id) === storageId.value));
const options = computed(() => props.storages.map((s) => ({ value: String(s.id), label: s.name })));
watch(
  () => props.storages,
  (all) => {
    // One storage: nothing to choose.
    if (!storageId.value && all.length === 1) storageId.value = String(all[0]!.id);
  },
  { immediate: true },
);

const files = ref<TrashStray[]>([]);
/** The storage `files` was looked up on; null before the first look. */
const looked = ref<number | null>(null);
const looking = ref(false);
const next = ref('');
const partial = ref(false);
const recent = ref(0);
const links = ref(0);
const page = ref(1);
const picked = ref<Set<string>>(new Set());

function forget() {
  files.value = [];
  looked.value = null;
  next.value = '';
  partial.value = false;
  recent.value = 0;
  links.value = 0;
  page.value = 1;
  picked.value = new Set();
}
watch(storageId, forget);

async function look(after = '') {
  const id = storage.value?.id;
  if (!id || looking.value) return;
  looking.value = true;
  if (!after) forget();
  try {
    const res = await trashApi.strays(id, after || undefined);
    // Another storage was picked meanwhile: this answer is not its.
    if (storage.value?.id !== id) return;
    files.value = [...files.value, ...res.entries];
    next.value = res.next ?? '';
    partial.value = partial.value || !!res.partial;
    recent.value += res.recent ?? 0;
    links.value += res.links ?? 0;
    looked.value = id;
  } catch (err: any) {
    toast.error(extractError(err, t('errors.generic')));
  } finally {
    looking.value = false;
  }
}

const rows = computed(() => files.value.slice((page.value - 1) * PAGE, page.value * PAGE));
const chosen = computed(() => files.value.filter((f) => picked.value.has(f.key)));

function sizeOf(list: TrashStray[]) {
  return formatBytes(list.reduce((n, f) => n + f.size, 0), locale.value);
}

function toggle(f: TrashStray) {
  const now = new Set(picked.value);
  if (!now.delete(f.key)) now.add(f.key);
  picked.value = now;
}

const columns = computed<DataColumn<TrashStray>[]>(() => [
  { id: 'name', label: t('trash.col_name'), sortable: true, lead: true, width: 320, sortValue: (f) => f.path },
  { id: 'size', label: t('trash.col_size'), align: 'right', sortable: true, width: 100, sortValue: (f) => f.size },
  {
    id: 'deleted_at',
    label: t('trash.col_deleted_at'),
    sortable: true,
    sortDir: 'desc',
    width: 170,
    min: 150,
    sortValue: (f) => (f.deleted_at ? Date.parse(f.deleted_at) : null),
  },
]);

/* ── The two ways out ───────────────────────────────────────────────────── */
const target = ref<TrashStray[]>([]);
const picking = ref(false);
const confirming = ref(false);
const working = ref<{ done: number; total: number } | null>(null);
const api = useFileApi({ apiBase: getServerRoot(), auth: explorerAuth() } as ExplorerConfig);

function ask(what: 'restore' | 'delete', list: TrashStray[]) {
  if (working.value || list.length === 0) return;
  target.value = list;
  if (what === 'restore') picking.value = true;
  else confirming.value = true;
}

/** Sends `target` in parts; what went leaves the list, what did not stays. */
async function run(send: (id: number, keys: string[]) => Promise<TrashStrayResult>, said: (n: number) => string) {
  const id = looked.value;
  if (!id || working.value) return;
  // An encrypted folder's key file goes with the first part: the server puts it
  // into an empty folder only.
  const isKey = (f: TrashStray) => f.name.toLowerCase() === '.filex-e2e.json';
  const keys = [...target.value].sort((a, b) => Number(isKey(b)) - Number(isKey(a))).map((f) => f.key);
  let done = 0;
  const failures: TrashStrayResult['failures'] = [];
  let mayOverride = false;
  working.value = { done: 0, total: keys.length };
  try {
    for (let i = 0; i < keys.length; i += PART) {
      const part = keys.slice(i, i + PART);
      const res = await send(id, part);
      done += res.done;
      failures.push(...res.failures);
      mayOverride ||= res.can_override === true;
      // Gone already is gone from the list too.
      const kept = new Set(res.failures.filter((f) => f.error !== 'stray_gone').map((f) => f.key));
      const left = new Set(part.filter((k) => !kept.has(k)));
      files.value = files.value.filter((f) => !left.has(f.key));
      picked.value = new Set([...picked.value].filter((k) => !left.has(k)));
      working.value = { done: Math.min(i + PART, keys.length), total: keys.length };
    }
  } catch (err: any) {
    toast.error(extractError(err, t('errors.generic')));
  } finally {
    working.value = null;
    page.value = Math.min(page.value, Math.max(1, Math.ceil(files.value.length / PAGE)));
  }
  if (done) toast.success(said(done));
  // What the protection period holds: the operator is asked for a reason.
  const held = new Set(failures.filter((f) => f.error === 'protected').map((f) => f.key));
  if (mayOverride && held.size) {
    heldSaid.value = failures.find((f) => f.error === 'protected')!.message;
    target.value = files.value.filter((f) => held.has(f.key));
    overriding.value = true;
  }
  if (failures.length) {
    toast.error(t('trash.strays.failed', { count: failures.length, reason: failures[0]!.message }, failures.length));
  }
}

function restoreInto(dest: string) {
  picking.value = false;
  void run(
    (id, keys) => trashApi.restoreStrays(id, keys, dest),
    (n) => t('trash.strays.restored', { count: n, folder: dest }, n),
  );
}

const overriding = ref(false);
const heldSaid = ref('');

function deleteForGood(reason?: string) {
  confirming.value = false;
  overriding.value = false;
  void run(
    (id, keys) => trashApi.deleteStrays(id, keys, reason),
    (n) => t('trash.strays.deleted', { count: n }, n),
  );
}

function rowActions(): ContextAction[] {
  const disabled = working.value !== null;
  return [
    { key: 'restore', label: t('trash.strays.restore'), icon: 'restore', disabled },
    { key: 'delete', label: t('trash.strays.delete'), icon: 'delete', danger: true, disabled },
  ];
}
</script>

<template>
  <section class="card card-body space-y-3" data-testid="trash-strays" aria-labelledby="trash-strays-title">
    <div>
      <h2 id="trash-strays-title" class="text-lg font-semibold">{{ t('trash.strays.title') }}</h2>
      <p class="strays__muted text-sm">{{ t('trash.strays.body') }}</p>
    </div>
    <div class="flex flex-wrap items-center gap-2">
      <Select
        v-if="storages.length > 1"
        v-model="storageId"
        :options="options"
        :placeholder="t('trash.strays.pick')"
        :aria-label="t('trash.strays.storage')"
        size="sm"
        class="w-56"
        data-testid="trash-strays-storage"
      />
      <Button
        size="sm"
        variant="secondary"
        :loading="looking"
        :disabled="!storage || working !== null"
        data-testid="trash-strays-look"
        @click="look()"
      >{{ looking ? t('trash.strays.looking') : t('trash.strays.look') }}</Button>
    </div>

    <template v-if="looked !== null">
      <p v-if="files.length === 0" role="status" data-testid="trash-strays-none">
        {{ next ? t('trash.strays.none_so_far') : t('trash.strays.none') }}
      </p>
      <DataTable
        v-else
        table-id="admin.trash.strays"
        :columns="columns"
        :rows="rows"
        row-key="key"
        selectable
        :is-selected="(f: TrashStray) => picked.has(f.key)"
        :total="files.length"
        :page="page"
        :page-size="PAGE"
        :foot-note="t('trash.strays.found', { count: files.length, size: sizeOf(files) }, files.length)"
        :row-attrs="(f: TrashStray) => ({ 'data-stray': f.path })"
        :row-actions="rowActions"
        :row-actions-test-id="(f: TrashStray) => `trash-stray-actions-${f.path}`"
        @check-click="toggle"
        @page="(n: number) => (page = n)"
        @row-action="(key: string, f: TrashStray) => ask(key === 'restore' ? 'restore' : 'delete', [f])"
      >
        <template #toolbar>
          <div class="flex flex-wrap items-center gap-2">
            <Button
              size="sm"
              variant="ghost"
              data-testid="trash-strays-all"
              @click="picked = chosen.length === files.length ? new Set() : new Set(files.map((f) => f.key))"
            >{{ chosen.length === files.length ? t('trash.strays.select_none') : t('trash.strays.select_all') }}</Button>
            <Button
              size="sm"
              variant="secondary"
              :disabled="!chosen.length || working !== null"
              data-testid="trash-strays-restore"
              @click="ask('restore', chosen)"
            >{{ t('trash.strays.restore') }}</Button>
            <Button
              size="sm"
              variant="danger"
              :disabled="!chosen.length || working !== null"
              data-testid="trash-strays-delete"
              @click="ask('delete', chosen)"
            >{{ t('trash.strays.delete') }}</Button>
            <span class="strays__muted text-sm tabular-nums" role="status">
              {{ working ? t('trash.strays.working', working) : chosen.length ? t('trash.strays.selected', { count: chosen.length }) : '' }}
            </span>
          </div>
        </template>
        <template #cell-name="{ row }">
          <div>
            <span class="font-medium" dir="auto">{{ row.name }}</span>
            <span v-if="row.path !== row.name" class="tbl-sub tbl-clamp" dir="auto" :title="row.path">{{ row.path }}</span>
          </div>
        </template>
        <template #cell-size="{ row }"><span class="tabular-nums">{{ formatBytes(row.size, locale) }}</span></template>
        <template #cell-deleted_at="{ row }">
          <span class="whitespace-nowrap">{{ row.deleted_at ? formatDate(row.deleted_at, locale) : '-' }}</span>
        </template>
      </DataTable>
      <p v-if="partial" class="text-sm">{{ t('trash.strays.partial') }}</p>
      <div v-if="next" class="flex flex-wrap items-center gap-2 text-sm">
        <span v-if="files.length">{{ t('trash.strays.more') }}</span>
        <Button size="sm" variant="secondary" :loading="looking" data-testid="trash-strays-next" @click="look(next)">
          {{ t('trash.strays.go_on') }}
        </Button>
      </div>
      <p v-if="recent" class="strays__muted text-sm" data-testid="trash-strays-recent">
        {{ t('trash.strays.recent', { count: recent }, recent) }}
      </p>
      <p v-if="links" class="strays__muted text-sm" data-testid="trash-strays-links">
        {{ t('trash.strays.links', { count: links }, links) }}
      </p>
    </template>

    <DestinationPickerModal
      v-if="storage"
      :open="picking"
      :api="api"
      :locale="locale"
      :theme="liveTheme"
      :storages="[storage.name]"
      :start-at="`${storage.name}://`"
      :title="t('trash.strays.restore_title')"
      mode="choose"
      @pick="restoreInto"
      @close="picking = false"
    />
    <Modal v-model="confirming" :title="t('trash.strays.delete_title')">
      <p class="text-sm">{{ t('trash.strays.delete_body', { count: target.length, size: sizeOf(target) }, target.length) }}</p>
      <template #footer>
        <Button variant="ghost" @click="confirming = false">{{ t('common.cancel') }}</Button>
        <Button variant="danger" data-testid="trash-strays-delete-confirm" @click="deleteForGood()">
          {{ t('trash.strays.delete') }}
        </Button>
      </template>
    </Modal>

    <ProtectedDeleteDialog v-model="overriding" :message="heldSaid" @confirm="deleteForGood" />
  </section>
</template>

<style scoped>
.strays__muted {
  color: var(--fe-text-muted);
}
</style>
