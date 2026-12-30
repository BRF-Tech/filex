<script setup lang="ts">
/**
 * E2eDocumentGate - what the page of one document shows instead of the
 * document while it cannot be opened there (composables/useE2eDocument): the
 * folder's lock screen, the word that a vault's file or a `.fxe` is opened in
 * its folder, or that the file did not decrypt.
 */
import { computed } from 'vue';
import type { LocaleCode } from '../types/ExplorerConfig';
import type { E2eDocument } from '../composables/useE2eDocument';
import { useLocale } from '../composables/useLocale';
import { wireBaseName } from '../composables/useE2eNames';
import { visibleName } from '../lib/nameRule';
import E2eLockScreen from './E2eLockScreen.vue';

const props = defineProps<{
  document: E2eDocument;
  locale: LocaleCode;
}>();
const emit = defineEmits<{
  /** Go to the folder in the explorer: its other doors (a recovery key), and
   *  what only it can open. */
  (e: 'open-folder', wire: string): void;
}>();
const { t } = useLocale(() => props.locale);
const state = computed(() => props.document.state.value);
const root = computed(() => props.document.root.value);
const busy = computed(() => props.document.busy.value);
const error = computed(() => props.document.error.value);
const folder = computed(() => visibleName(wireBaseName(root.value)));
</script>

<template>
  <E2eLockScreen
    v-if="state === 'locked'"
    :locale="locale"
    :folder="folder"
    :busy="busy"
    :error="error"
    @unlock="(pw) => document.unlock(pw)"
    @recovery="emit('open-folder', root)"
  />
  <div v-else class="fe-state" data-testid="e2e-elsewhere">
    <template v-if="state === 'elsewhere'">
      <p class="fe-state__title">{{ t('e2e.page.elsewhere') }}</p>
      <p class="fe-state__hint">{{ t('e2e.page.elsewhere_hint') }}</p>
    </template>
    <p v-else class="fe-state__title" role="alert">{{ error }}</p>
    <div class="fe-state__actions">
      <button type="button" class="fe-btn fe-btn--primary" data-testid="e2e-open-folder" @click="emit('open-folder', root)">
        {{ t('e2e.page.open_folder') }}
      </button>
    </div>
  </div>
</template>
