<script setup lang="ts">
/**
 * "Deleted folders the trash cannot empty" (issue #383): a deleted folder row
 * that items which are not deleted still name as their parent. An older
 * version's scan deleted the folder's row alone when a listing came back
 * short (the files passed their own check, the folder had none), and the
 * next scan made a new row for the folder without moving the files into it:
 * the files are in the storage, and the file manager shows the folder empty.
 * The purge keeps such a folder (deleting it would take the files' rows with
 * it), and it used to say so as a warning every day, to the error tracker.
 *
 * The SERVER finds them (`GET /admin/trash/held`, trash.Service.HeldFolders)
 * and does both ways out; this only draws the list and asks:
 *   • Put back: the items are moved under the live folder at their path (only
 *     their parent changes; ids, shares, versions and comments stay), or the
 *     folder itself comes back when none is there. Nothing is deleted.
 *   • Move to trash: the same, then the folder's ordinary delete as a job of
 *     the queue; restorable from the trash until retention ends.
 *
 * ⚠ Persistent by design: no close button. It goes when nothing is held.
 * Never shown on a server without the endpoint (trashApi.held answers []).
 */
import { onMounted, ref } from 'vue';
import { useI18n } from 'vue-i18n';
import { FolderX } from 'lucide-vue-next';

import { trashApi, type HeldFolder } from '@/api/trash';
import { extractError } from '@/api/client';
import { useToastStore } from '@/stores/toast';
import { usePendingOpsStore } from '@/stores/pendingOps';
import Button from '@/components/ui/Button.vue';
import { formatDate } from '@/lib/format';

const emit = defineEmits<{
  /** Something moved: the trash list beside it may have changed. */
  (e: 'changed'): void;
}>();

const { t, locale } = useI18n();
const toast = useToastStore();
const pendingOps = usePendingOpsStore();

const folders = ref<HeldFolder[]>([]);
/** The folder being worked on, by id: one press at a time per row. */
const busy = ref<Record<number, boolean>>({});

async function load() {
  try {
    folders.value = await trashApi.held();
  } catch (err: any) {
    // The trash list beside it still works; the notice says nothing rather
    // than a second error toast for one page.
    folders.value = [];
    if (err?.response && err.response.status >= 500) toast.error(extractError(err, t('errors.generic')));
  }
}

function setBusy(id: number, on: boolean) {
  const next = { ...busy.value };
  if (on) next[id] = true;
  else delete next[id];
  busy.value = next;
}

/** A refusal is the SERVER's sentence (`message`), never its code. */
function sayRefusal(err: any) {
  if (!err?.response) return;
  toast.error(extractError(err, t('errors.generic')));
}

async function reattach(f: HeldFolder) {
  if (busy.value[f.id]) return;
  if (!confirm(t('trash.held.reattach_confirm', { path: f.path, count: f.live_rows }, f.live_rows))) return;
  setBusy(f.id, true);
  try {
    const res = await trashApi.reattachHeld(f.id);
    if (res.revived) toast.success(t('trash.held.revived', { path: f.path }));
    else toast.success(t('trash.held.reattached', { path: f.path, count: res.moved }, res.moved));
    if (res.skipped > 0) toast.error(t('trash.held.skipped', { count: res.skipped }, res.skipped));
    emit('changed');
  } catch (err: any) {
    sayRefusal(err);
  } finally {
    setBusy(f.id, false);
    await load();
  }
}

async function discard(f: HeldFolder) {
  if (busy.value[f.id]) return;
  // ⚠ The delete is of the folder at the path as the file manager shows it:
  // what the folder found again holds goes too, and the question says so.
  const more = f.replaced_rows ?? 0;
  const question = more > 0
    ? t('trash.held.discard_confirm_more', { path: f.path, count: f.live_rows, more }, f.live_rows)
    : t('trash.held.discard_confirm', { path: f.path, count: f.live_rows }, f.live_rows);
  if (!confirm(question)) return;
  setBusy(f.id, true);
  try {
    const { op } = await trashApi.discardHeld(f.id);
    // The tray follows the job; the trash list shows the folder when it is in.
    if (op) pendingOps.track(op.id);
    toast.success(t('trash.held.discard_queued', { path: f.path }));
    emit('changed');
  } catch (err: any) {
    sayRefusal(err);
  } finally {
    setBusy(f.id, false);
    await load();
  }
}

onMounted(load);

defineExpose({ load });
</script>

<template>
  <div v-if="folders.length" class="held" role="alert" data-testid="trash-held">
    <FolderX class="held__icon" aria-hidden="true" />
    <div class="held__text">
      <p class="held__title">{{ t('trash.held.title') }}</p>
      <p>{{ t('trash.held.body', { count: folders.length }, folders.length) }}</p>
      <ul class="held__list">
        <li v-for="f in folders" :key="f.id" class="held__row" :data-testid="`trash-held-${f.id}`">
          <div class="held__what">
            <span class="held__path" dir="auto">{{ f.storage_name ? `${f.storage_name}: ` : '' }}{{ f.path }}</span>
            <span class="held__meta">
              {{ t('trash.held.row', { count: f.live_rows, date: formatDate(f.deleted_at, locale) }, f.live_rows) }}
              <template v-if="f.replaced_by"> · {{ t('trash.held.replaced') }}</template>
            </span>
          </div>
          <div class="held__actions">
            <Button
              size="sm"
              variant="secondary"
              :title="t('trash.held.reattach_hint')"
              :disabled="busy[f.id]"
              :data-testid="`trash-held-reattach-${f.id}`"
              @click="reattach(f)"
            >{{ t('trash.held.reattach') }}</Button>
            <Button
              size="sm"
              variant="ghost"
              :title="t('trash.held.discard_hint')"
              :disabled="busy[f.id]"
              :data-testid="`trash-held-discard-${f.id}`"
              @click="discard(f)"
            >{{ t('trash.held.discard') }}</Button>
          </div>
        </li>
      </ul>
    </div>
  </div>
</template>

<style scoped>
/* The palette's warning colour, like OpenFirstSignInNotice: it moves with the
   theme the operator picked. */
.held {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  padding: 14px 16px;
  border: 1px solid var(--fe-warning);
  border-radius: var(--fe-radius-lg, 12px);
  background: color-mix(in srgb, var(--fe-warning) 10%, var(--fe-bg-elev, transparent));
  color: var(--fe-text);
  font-size: 14px;
  line-height: 1.5;
}
.held__icon {
  flex: none;
  width: 20px;
  height: 20px;
  margin-top: 2px;
  color: var(--fe-warning);
}
.held__text {
  min-width: 0;
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.held__title {
  font-weight: 600;
}
.held__list {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-top: 4px;
}
.held__row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding-top: 6px;
  border-top: 1px solid color-mix(in srgb, var(--fe-warning) 30%, transparent);
}
.held__what {
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.held__path {
  font-family: var(--fe-font-mono, ui-monospace, monospace);
  overflow-wrap: anywhere;
}
.held__meta {
  color: var(--fe-text-muted, inherit);
  font-size: 13px;
}
.held__actions {
  display: flex;
  gap: 6px;
  flex: none;
}
</style>
