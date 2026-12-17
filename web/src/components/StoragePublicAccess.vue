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
 *
 * Under it, while the storage is public, the second switch (PR #187; the
 * maintainer's decision of 2026-12-17, task #506): its pages and scripts run
 * on the dedicated S3 address (`public_active_content` in the storage's
 * config). It takes away the inert policy every file filex serves carries, so
 * it is off unless turned on and stands with the one warning every such
 * setting carries (SecurityOffNote), at all times, to be read before it is
 * turned on. Only the install's operator may turn it on (`activeLocked`:
 * `can_set_public_active_content` false); turning the storage private turns
 * it off too, and the server drops it from a storage that is not public.
 */
import { ref } from 'vue';
import { useI18n } from 'vue-i18n';
import { Globe, ShieldAlert } from 'lucide-vue-next';

import Toggle from '@/components/ui/Toggle.vue';
import Modal from '@/components/ui/Modal.vue';
import Button from '@/components/ui/Button.vue';
import SecurityOffNote from '@/components/ui/SecurityOffNote.vue';

const props = defineProps<{
  modelValue: boolean;
  /** The server says this caller may not change it. */
  locked?: boolean;
  /** Its pages and scripts run on the S3 address (`public_active_content`). */
  activeContent?: boolean;
  /** The server says this caller may not turn that on. */
  activeLocked?: boolean;
}>();
const emit = defineEmits<{
  (e: 'update:modelValue', v: boolean): void;
  (e: 'update:activeContent', v: boolean): void;
}>();

const { t } = useI18n();
const asking = ref(false);

function onToggle(v: boolean) {
  if (props.locked) return;
  if (v) {
    asking.value = true;
    return;
  }
  emit('update:modelValue', false);
  // A private storage has no pages on the S3 address: the server drops the
  // switch, and making the storage public again starts inert.
  if (props.activeContent) emit('update:activeContent', false);
}

function onActiveToggle(v: boolean) {
  // Off is never refused; on is the install's operator's.
  if (props.locked || (v && props.activeLocked)) return;
  emit('update:activeContent', v);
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
    <div v-if="modelValue" class="spa__active" data-testid="storage-public-active">
      <Toggle
        :model-value="!!activeContent"
        :label="t('storages.publicAccess.activeContent')"
        :description="t('storages.publicAccess.activeContentHint')"
        :disabled="locked || (activeLocked && !activeContent)"
        data-testid="storage-public-active-switch"
        @update:model-value="onActiveToggle"
      />
      <SecurityOffNote :risk="t('storages.publicAccess.activeContentRisk')" />
      <p v-if="activeLocked" class="spa__locked" data-testid="storage-public-active-locked">
        {{ t('storages.publicAccess.activeContentLocked') }}
      </p>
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
.spa__active {
  display: flex;
  flex-direction: column;
  gap: 6px;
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
