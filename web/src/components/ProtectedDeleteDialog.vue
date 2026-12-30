<script setup lang="ts">
/**
 * "Delete before the protection period ends?": the platform operator's way
 * past the protection period (docs/PROTECTION.md), on the Trash page and a
 * file's versions. The server refused, or counted what it keeps, and says so in
 * `message`; the reason typed here goes with the second request and into the
 * audit log. The server decides who may: this dialog is only opened when it
 * said `can_override`.
 */
import { ref, watch } from 'vue';
import { useI18n } from 'vue-i18n';

import Button from '@/components/ui/Button.vue';
import Modal from '@/components/ui/Modal.vue';
import Textarea from '@/components/ui/Textarea.vue';

const props = defineProps<{ modelValue: boolean; message: string; busy?: boolean }>();
const emit = defineEmits<{
  (e: 'update:modelValue', v: boolean): void;
  (e: 'confirm', reason: string): void;
}>();

const { t } = useI18n();
const reason = ref('');

watch(
  () => props.modelValue,
  (open) => {
    if (open) reason.value = '';
  },
);

function confirm() {
  const said = reason.value.trim();
  if (said && !props.busy) emit('confirm', said);
}
</script>

<template>
  <Modal
    :model-value="modelValue"
    :title="t('protectedDelete.title')"
    @update:model-value="(v: boolean) => emit('update:modelValue', v)"
  >
    <p class="text-sm font-medium" data-testid="protected-delete-message">{{ message }}</p>
    <p class="mt-2 text-sm text-zinc-600 dark:text-zinc-400">{{ t('protectedDelete.body') }}</p>
    <Textarea
      v-model="reason"
      class="mt-3"
      :label="t('protectedDelete.reason')"
      :rows="3"
      data-testid="protected-delete-reason"
    />
    <template #footer>
      <Button variant="ghost" :disabled="busy" @click="emit('update:modelValue', false)">
        {{ t('common.cancel') }}
      </Button>
      <Button
        variant="danger"
        :loading="busy"
        :disabled="!reason.trim()"
        data-testid="protected-delete-confirm"
        @click="confirm"
      >
        {{ t('protectedDelete.confirm') }}
      </Button>
    </template>
  </Modal>
</template>
