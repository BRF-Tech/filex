<script setup lang="ts">
// What a reset leaves open on the account, and the one box that ends it too:
// the part the password and the two-factor reset dialogs share. The numbers
// are the server's (GET /api/admin/users/{id}/standing-access).
import { computed, ref, watch } from 'vue';
import { useI18n } from 'vue-i18n';

import { UsersApi, type StandingAccess } from '@/api/users';
import Checkbox from '@/components/ui/Checkbox.vue';

const props = defineProps<{ userId: number | undefined; modelValue: boolean }>();
const emit = defineEmits<{ 'update:modelValue': [v: boolean] }>();

const { t } = useI18n();
const left = ref<StandingAccess | null>(null);

watch(
  () => props.userId,
  async (id) => {
    left.value = null;
    if (id === undefined) return;
    try {
      const n = await UsersApi.standingAccess(id);
      if (props.userId === id) left.value = n;
    } catch {
      // The box says what it does without the numbers.
    }
  },
  { immediate: true },
);

const said = computed(() => {
  const n = left.value;
  if (!n) return '';
  const parts = [
    n.keys && t('users.accessKeys', { count: n.keys }, n.keys),
    n.ssh_keys && t('users.accessSshKeys', { count: n.ssh_keys }, n.ssh_keys),
    n.s3_keys && t('users.accessS3Keys', { count: n.s3_keys }, n.s3_keys),
    n.nfs_exports && t('users.accessNfsExports', { count: n.nfs_exports }, n.nfs_exports),
  ].filter(Boolean);
  return parts.length ? t('users.accessLeft', { list: parts.join(', ') }) : t('users.accessNone');
});
</script>

<template>
  <div class="space-y-2">
    <p v-if="said" class="text-sm text-zinc-600 dark:text-zinc-400" data-testid="user-access-left">{{ said }}</p>
    <div data-testid="user-end-all-access">
      <Checkbox
        :model-value="modelValue"
        :label="t('users.endAllAccess')"
        :description="t('users.endAllAccessHint')"
        @update:model-value="(v) => emit('update:modelValue', v)"
      />
    </div>
  </div>
</template>
