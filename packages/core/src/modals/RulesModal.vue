<script setup lang="ts">
/**
 * RulesModal - RulesPanel in a dialog, for a folder's menu ("Rules…"). The
 * same panel is a tab of the user settings.
 */
import Modal from './Modal.vue';
import RulesPanel from '../components/RulesPanel.vue';
import { useLocale } from '../composables/useLocale';
import type { FileApi } from '../composables/useFileApi';
import type { RulesClient } from '../lib/rules';
import type { LocaleCode } from '../types/ExplorerConfig';

const props = defineProps<{
  open: boolean;
  client: RulesClient;
  locale: LocaleCode;
  theme?: 'light' | 'dark' | 'auto';
  errorText: (err: unknown, fallback: string) => string;
  /** The folder a new rule is offered for. */
  startAt?: string;
  lister?: Pick<FileApi, 'index'>;
}>();
const emit = defineEmits<{ (e: 'close'): void }>();
const { t } = useLocale(() => props.locale);
</script>

<template>
  <Modal :open="open" :title="t('rules.title')" :locale="locale" :theme="theme" size="lg" :close-on-backdrop="false" @close="emit('close')">
    <RulesPanel
      v-if="open"
      :client="client"
      :locale="locale"
      :theme="theme"
      :error-text="errorText"
      :start-at="startAt"
      :lister="lister"
    />
  </Modal>
</template>
