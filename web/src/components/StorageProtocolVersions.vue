<script setup lang="ts">
/**
 * Whether the storage keeps a version of a file that is overwritten over SFTP,
 * FTPS or NFS (`protocol_versions` in its config, GitHub #213), on the
 * new-storage form and the storage page alike. Off unless turned on: a sync
 * tool or a camera writes over these all day, and each version is a whole copy
 * on this storage - which the text under the switch says.
 */
import { useI18n } from 'vue-i18n';

import Toggle from '@/components/ui/Toggle.vue';

defineProps<{ modelValue: boolean }>();
const emit = defineEmits<{ (e: 'update:modelValue', v: boolean): void }>();

const { t } = useI18n();
</script>

<template>
  <div class="space-y-1" data-testid="storage-protocol-versions">
    <Toggle
      :model-value="modelValue"
      :label="t('storages.protocolVersions.label')"
      :description="t('storages.protocolVersions.hint')"
      data-testid="storage-protocol-versions-switch"
      @update:model-value="(v: boolean) => emit('update:modelValue', v)"
    />
    <p class="ps-12 text-xs text-amber-600 dark:text-amber-500">{{ t('storages.protocolVersions.disk') }}</p>
  </div>
</template>
