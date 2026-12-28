<script setup lang="ts">
// An administrator turns a person's two-factor authentication off: they lost
// the authenticator and the recovery codes. The user list and the person's
// page open the same dialog, as they do for a new password.
import { ref, watch } from 'vue';
import { useI18n } from 'vue-i18n';

import { UsersApi } from '@/api/users';
import { useToastStore } from '@/stores/toast';
import { useAuthStore } from '@/stores/auth';
import { extractError } from '@/api/client';
import type { User } from '@/api/types';

import Button from '@/components/ui/Button.vue';
import Input from '@/components/ui/Input.vue';
import Modal from '@/components/ui/Modal.vue';
import EndAllAccess from '@/components/EndAllAccess.vue';

const props = defineProps<{ user: Pick<User, 'id' | 'email'> | null }>();
const emit = defineEmits<{ close: []; done: [id: number] }>();

const { t } = useI18n();
const toast = useToastStore();
const auth = useAuthStore();

const busy = ref(false);
const password = ref('');
const endAll = ref(false);

watch(
  () => props.user?.id,
  () => {
    password.value = '';
    endAll.value = false;
  },
);

async function confirm() {
  if (!props.user || busy.value) return;
  busy.value = true;
  try {
    await UsersApi.resetTwoFactor(props.user.id, password.value, endAll.value);
    toast.success(t('users.resetTwoFactorOk'));
    emit('done', props.user.id);
    close();
  } catch (e: unknown) {
    toast.error(extractError(e, t('errors.generic')));
  } finally {
    busy.value = false;
  }
}

function close() {
  password.value = '';
  emit('close');
}
</script>

<template>
  <Modal :model-value="user !== null" :title="t('users.resetTwoFactor')" size="sm" :prevent-close="busy" @close="close">
    <form id="reset-2fa" class="space-y-3" @submit.prevent="confirm">
      <p class="text-sm" data-testid="user-reset-2fa-question">
        {{ t('users.resetTwoFactorConfirm', { email: user?.email }) }}
      </p>
      <EndAllAccess v-model="endAll" :user-id="user?.id" />
      <Input
        v-if="auth.user?.has_password !== false"
        v-model="password"
        type="password"
        autocomplete="current-password"
        :label="t('users.resetTwoFactorPassword')"
        data-testid="user-reset-2fa-password"
      />
    </form>
    <template #footer>
      <Button variant="ghost" @click="close">{{ t('common.cancel') }}</Button>
      <Button type="submit" form="reset-2fa" variant="danger" :loading="busy" data-testid="user-reset-2fa-confirm">
        {{ t('users.resetTwoFactor') }}
      </Button>
    </template>
  </Modal>
</template>
