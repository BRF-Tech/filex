<script setup lang="ts">
/**
 * An app's Share links section (filex 0.63): "Run on share links", the
 * administrator's switch that lets the app's viewer open a shared file right
 * on a share link's page, for a visitor nobody signed in
 * (backend wasmplugin/share_view.go, docs/APP-PLUGINS.md → On share links).
 *
 * Off until an administrator turns it on; the app's manifest cannot. An app
 * with no viewer that could run on a link (an interface of its own, no user
 * permission) shows why the switch is off and cannot be turned on.
 */
import { computed, ref, watch } from 'vue';
import { useI18n } from 'vue-i18n';

import { AppPluginsApi, type AppShareLinksAnswer } from '@/api/appPlugins';
import { extractError } from '@/api/client';
import { useToastStore } from '@/stores/toast';

import Toggle from '@/components/ui/Toggle.vue';

const props = defineProps<{ pluginId: number }>();

const { t } = useI18n();
const toast = useToastStore();

const ans = ref<AppShareLinksAnswer | null>(null);
const loadError = ref('');
const saving = ref(false);

async function load() {
  loadError.value = '';
  try {
    ans.value = await AppPluginsApi.shareLinks(props.pluginId);
  } catch (e: unknown) {
    loadError.value = extractError(e, t('errors.loadFailed'));
  }
}

watch(() => props.pluginId, () => void load(), { immediate: true });

const viewers = computed(() => (ans.value?.viewers ?? []).join(', '));
const canTurnOn = computed(() => (ans.value?.viewers.length ?? 0) > 0);

async function set(on: boolean) {
  if (!ans.value || saving.value || (on && !canTurnOn.value)) return;
  saving.value = true;
  try {
    ans.value = await AppPluginsApi.putShareLinks(props.pluginId, on);
    toast.success(t(on ? 'appPlugins.detail.shareLinks.on' : 'appPlugins.detail.shareLinks.off'));
  } catch (e: unknown) {
    toast.error(extractError(e, t('errors.actionFailed')));
    await load();
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <section class="space-y-3" data-testid="app-share-links">
    <h3 class="text-sm font-semibold">{{ t('appPlugins.detail.shareLinks.title') }}</h3>
    <p v-if="loadError" class="text-sm text-rose-700 dark:text-rose-300" role="alert">{{ loadError }}</p>
    <template v-else-if="ans">
      <Toggle
        :model-value="ans.enabled"
        :label="t('appPlugins.detail.shareLinks.toggle')"
        :description="canTurnOn ? t('appPlugins.detail.shareLinks.desc', { viewers }) : t('appPlugins.detail.shareLinks.none')"
        :disabled="saving || (!canTurnOn && !ans.enabled)"
        name="app-share-links"
        data-testid="app-share-links-toggle"
        @update:model-value="set"
      />
    </template>
  </section>
</template>
