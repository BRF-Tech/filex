<script setup lang="ts">
/**
 * Where a grant is, as every admin table that lists grants shows it (Folder
 * access, a group's folders).
 *
 * #117: a grant on the storage's root is the whole storage, said in words.
 * #403: a grant on something in the trash comes from the server at the path
 * the item came from (never its `.filex-trash/…` key) with `in_trash`: it is
 * marked "In the trash" and links the trash entry, where the item can be
 * restored (and its access with it). Such a grant can only be revoked.
 */
import { computed } from 'vue';
import { useI18n } from 'vue-i18n';
import { RouterLink } from 'vue-router';

import Badge from '@/components/ui/Badge.vue';
import { grantPlace, isWholeStorage, type GrantPlaceLike } from '@/lib/grantPlace';

const props = withDefaults(
  defineProps<{
    grant: GrantPlaceLike & { is_dir?: boolean };
    /** Name the storage too (`alpha://Team`), for a table with no storage
     *  column of its own. */
    storage?: boolean;
    /** Mark a folder's grant with a trailing `/…` (it reaches what is in it). */
    dirMark?: boolean;
  }>(),
  { storage: false, dirMark: false },
);

const { t } = useI18n();

const whole = computed(() => isWholeStorage(props.grant));
const text = computed(() =>
  props.storage ? grantPlace(props.grant, t) : props.grant.path_prefix.replace(/^\/+/, ''),
);
const entryLink = computed(() =>
  props.grant.in_trash && props.grant.trash_entry_id
    ? {
        name: 'trash',
        query: {
          entry: String(props.grant.trash_entry_id),
          ...(props.grant.storage_id ? { storage_id: String(props.grant.storage_id) } : {}),
        },
      }
    : null,
);
</script>

<template>
  <div class="flex flex-wrap items-center gap-x-2 gap-y-0.5">
    <Badge v-if="whole && !storage" tone="brand" size="xs" data-testid="grant-whole-storage">{{ t('grants.wholeStorage') }}</Badge>
    <span v-else class="tbl-mono"
      ><bdi>{{ text }}</bdi><span v-if="dirMark && grant.is_dir && !whole">/…</span></span
    >
    <template v-if="grant.in_trash">
      <Badge tone="amber" size="xs" data-testid="grant-in-trash" :title="t('grants.inTrashHint')">{{ t('grants.inTrash') }}</Badge>
      <RouterLink
        v-if="entryLink"
        :to="entryLink"
        class="text-xs text-brand-600 hover:underline dark:text-brand-400"
        data-testid="grant-trash-link"
        >{{ t('grants.openInTrash') }}</RouterLink
      >
    </template>
  </div>
</template>
