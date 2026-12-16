<script setup lang="ts">
/**
 * Public or private (PR #185; the maintainer's decision of 2026-12-16, task
 * #487): a public storage is read by anybody over the S3 gateway, signed in or
 * not, and the storage's per-item access rules (RBAC) no longer protect
 * reading there. The one switch for it, on the new-storage form and the
 * storage page alike.
 *
 * Turning it ON asks first, in a dialog that says what it means; turning it
 * OFF needs no question. While it is on, the warning stays on the form.
 *
 * The SERVER decides who may change it (handlers/storages_public_access.go:
 * the top administrator; in multi-tenant mode a tenant's administrator only
 * on the tenant's own storage): `locked` is its answer
 * (`can_set_public_access` false), and a save is refused either way.
 */
import { ref } from 'vue';
import { useI18n } from 'vue-i18n';
import { Globe, ShieldAlert } from 'lucide-vue-next';

import Toggle from '@/components/ui/Toggle.vue';
import Modal from '@/components/ui/Modal.vue';
import Button from '@/components/ui/Button.vue';

const props = defineProps<{
  modelValue: boolean;
  /** The server says this caller may not change it. */
  locked?: boolean;
}>();
const emit = defineEmits<{ (e: 'update:modelValue', v: boolean): void }>();

const { t } = useI18n();
const asking = ref(false);

function onToggle(v: boolean) {
  if (props.locked) return;
  if (v) {
    asking.value = true;
    return;
  }
  emit('update:modelValue', false);
}

function confirmPublic() {
  asking.value = false;
  emit('update:modelValue', true);
}
</script>

<template>
  <div class="spa" data-testid="storage-public-access">
    <Toggle
      :model-value="modelValue"
      :label="t('storages.publicAccess.label')"
      :description="t('storages.publicAccess.hint')"
      :disabled="locked"
      data-testid="storage-public-access-switch"
      @update:model-value="onToggle"
    />
    <p v-if="locked" class="spa__locked" data-testid="storage-public-access-locked">
      {{ t('storages.publicAccess.locked') }}
    </p>
    <div v-if="modelValue" class="spa__warn" role="alert" data-testid="storage-public-access-warning">
      <ShieldAlert class="spa__icon" aria-hidden="true" />
      <div>
        <p class="spa__title">{{ t('storages.publicAccess.warningTitle') }}</p>
        <p>{{ t('storages.publicAccess.warningBody') }}</p>
      </div>
    </div>

    <Modal v-model="asking" :title="t('storages.publicAccess.confirmTitle')" size="md">
      <div class="spa__warn spa__warn--dialog" data-testid="storage-public-access-confirm">
        <Globe class="spa__icon" aria-hidden="true" />
        <div>
          <p class="spa__title">{{ t('storages.publicAccess.warningTitle') }}</p>
          <p>{{ t('storages.publicAccess.warningBody') }}</p>
          <p class="spa__more">{{ t('storages.publicAccess.confirmBody') }}</p>
        </div>
      </div>
      <template #footer>
        <Button variant="ghost" data-testid="storage-public-access-cancel" @click="asking = false">
          {{ t('common.cancel') }}
        </Button>
        <Button variant="danger" data-testid="storage-public-access-confirm-button" @click="confirmPublic">
          {{ t('storages.publicAccess.confirmAction') }}
        </Button>
      </template>
    </Modal>
  </div>
</template>

<style scoped>
.spa {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.spa__locked {
  font-size: 12px;
  color: var(--fe-text-muted, #71717a);
}
/* The palette's danger colour, like OnlyOfficeSecretAlert: it moves with the
   theme the operator picked. Large on purpose: everything in the storage is
   readable by anybody while this is shown. */
.spa__warn {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  padding: 14px 16px;
  border: 2px solid var(--fe-danger, #e11d48);
  border-radius: var(--fe-radius-lg, 12px);
  background: color-mix(in srgb, var(--fe-danger, #e11d48) 10%, var(--fe-bg-elev, transparent));
  color: var(--fe-text);
  font-size: 15px;
  line-height: 1.5;
}
.spa__warn--dialog {
  font-size: 16px;
}
.spa__icon {
  width: 28px;
  height: 28px;
  flex-shrink: 0;
  color: var(--fe-danger, #e11d48);
}
.spa__title {
  font-weight: 700;
  font-size: 1.1em;
  margin-bottom: 4px;
}
.spa__more {
  margin-top: 8px;
}
</style>
