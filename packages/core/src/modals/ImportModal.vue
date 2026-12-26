<script setup lang="ts">
/**
 * ImportModal - ImportPanel in a dialog, for the explorer's "New" menu and
 * its command palette. The same panel is a tab of the user settings.
 */
import Modal from './Modal.vue';
import ImportPanel from '../components/ImportPanel.vue';
import { useLocale } from '../composables/useLocale';
import type { FileApi } from '../composables/useFileApi';
import type { ImportsClient } from '../lib/imports';
import type { LocaleCode } from '../types/ExplorerConfig';

const props = defineProps<{
  open: boolean;
  client: ImportsClient;
  locale: LocaleCode;
  theme?: 'light' | 'dark' | 'auto';
  errorText: (err: unknown, fallback: string) => string;
  startAt?: string;
  lister?: Pick<FileApi, 'index'>;
}>();
const emit = defineEmits<{ (e: 'close'): void; (e: 'started', op: Record<string, unknown>): void }>();
const { t } = useLocale(() => props.locale);
</script>

<template>
  <Modal :open="open" :title="t('imports.title')" :locale="locale" :theme="theme" size="lg" :close-on-backdrop="false" @close="emit('close')">
    <ImportPanel
      v-if="open"
      :client="client"
      :locale="locale"
      :theme="theme"
      :error-text="errorText"
      :start-at="startAt"
      :lister="lister"
      @started="(op: Record<string, unknown>) => emit('started', op)"
    />
  </Modal>
</template>
