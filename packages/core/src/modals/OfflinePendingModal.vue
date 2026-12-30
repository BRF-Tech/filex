<script setup lang="ts">
/**
 * OfflinePendingModal - what was changed on this computer and is not on the
 * server yet, and what ended otherwise than it was meant and why
 * (`desktopSync.offlinePending`).
 */
import { computed } from 'vue';
import type { LocaleCode, ThemeMode } from '../types/ExplorerConfig';
import type { OfflinePending, OfflineWaiting } from '../lib/offlineListing';
import { problemKey } from '../lib/offlineListing';
import { useLocale } from '../composables/useLocale';
import type { ContextAction } from '../components/ContextMenu.vue';
import DataTable, { type DataColumn } from '../components/DataTable.vue';
import Modal from './Modal.vue';

const props = defineProps<{
  open: boolean;
  locale: LocaleCode;
  theme?: ThemeMode;
  pending: OfflinePending;
}>();
const emit = defineEmits<{
  (e: 'close'): void;
  (e: 'reveal', item: OfflineWaiting): void;
  /** Without an item: every problem that is over. */
  (e: 'dismiss', item?: OfflineWaiting): void;
}>();
const { t, formatDate } = useLocale(() => props.locale);

const nameOf = (p: string): string => p.slice(p.lastIndexOf('/') + 1) || p.replace('://', '');
const folderOf = (p: string): string => p.slice(0, Math.max(p.lastIndexOf('/'), 0)).replace(':/', '').replace('//', '/');

function whatOf(i: OfflineWaiting): string {
  if (i.kind === 'move' && i.from) {
    return folderOf(i.from) === folderOf(i.path) ? t('offline.kind.renamed', { from: nameOf(i.from) }) : t('offline.kind.moved', { from: folderOf(i.from) });
  }
  if (i.kind === '') return t('offline.kind.done');
  return t(`offline.kind.${i.kind}`);
}
const noteOf = (i: OfflineWaiting): string => (i.problem ? t(problemKey(i.problem), { name: i.name ? nameOf(i.name) : nameOf(i.path) }) : '');

const rows = computed(() => props.pending.items.map((i, n) => ({ ...i, key: `${i.pair}:${i.seq ?? ''}:${i.kind}:${i.path}:${n}` })));
const over = computed(() => props.pending.items.filter((i) => i.seq));

const columns = computed<DataColumn[]>(() => [
  { id: 'file', label: t('offline.col.file'), width: 220, min: 140, sortable: true, lead: true, sortValue: (i) => nameOf(i.path), title: (i) => i.path },
  { id: 'what', label: t('offline.col.what'), width: 200, sortable: true, format: whatOf, title: whatOf },
  { id: 'since', label: t('offline.col.when'), width: 180, sortable: true, sortValue: (i) => i.since ?? null, format: (i) => (i.since ? formatDate(i.since, { time: true }) : '') },
  { id: 'note', label: t('offline.col.note'), width: 340, min: 200, max: 900, sortable: true, format: noteOf, title: noteOf },
]);

function actionsOf(i: OfflineWaiting): ContextAction[] {
  return [
    { key: 'reveal', label: t('ctx.keep_reveal'), hidden: i.kind === 'remove' },
    { key: 'dismiss', label: t('offline.dismiss'), hidden: !i.seq },
  ].filter((a) => !a.hidden);
}
function onAction(key: string, i: OfflineWaiting): void {
  if (key === 'reveal') emit('reveal', i);
  else emit('dismiss', i);
}
</script>

<template>
  <Modal :open="open" :title="t('offline.list.title')" :locale="locale" size="xl" @close="emit('close')">
    <p>{{ t(pending.paused ? 'offline.list.paused' : 'offline.list.intro') }}</p>
    <DataTable
      table-id="explorer.offline-waiting"
      data-testid="offline-waiting"
      :columns="columns"
      :rows="rows"
      row-key="key"
      :locale="locale"
      :theme="theme"
      :empty="t('offline.list.empty')"
      :aria-label="t('offline.list.title')"
      :row-actions="actionsOf"
      :row-attrs="(i: OfflineWaiting) => ({ 'data-waiting': i.path, 'data-problem': i.problem ?? '' })"
      @row-action="(key: string, i: OfflineWaiting) => onAction(key, i)"
    >
      <template #cell-file="{ row }">
        <span class="fe-waiting__file">
          <bdi>{{ nameOf(row.path) }}</bdi>
          <bdi class="fe-waiting__folder">{{ folderOf(row.path) }}</bdi>
        </span>
      </template>
      <!-- Whole, over as many lines as it takes: it says what became of a file. -->
      <template #cell-note="{ row }">
        <span class="fe-waiting__note">{{ noteOf(row) }}</span>
      </template>
    </DataTable>
    <p v-if="pending.total > pending.items.length">{{ t('offline.list.more', { count: pending.total - pending.items.length }) }}</p>
    <template #actions>
      <button v-if="over.length > 1" type="button" class="fe-btn" data-testid="offline-dismiss-all" @click="emit('dismiss')">{{ t('offline.dismiss_all') }}</button>
      <button type="button" class="fe-btn fe-btn--primary" @click="emit('close')">{{ t('modal.close') }}</button>
    </template>
  </Modal>
</template>
