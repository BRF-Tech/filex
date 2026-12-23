<script setup lang="ts">
/**
 * An app's Tenants section (docs/MULTI-TENANCY.md → Apps in a tenant), the
 * platform operator's half: which tenants the app may run in, and which of
 * its settings a tenant may have its own value of. The tenant's half - its
 * own switch, values and setup - is TenantApps on the tenant's page.
 *
 * Draws nothing on a single-tenant installation, and nothing for what runs
 * nowhere in particular (a language pack): the server says which.
 */
import { computed, ref, watch } from 'vue';
import { useI18n } from 'vue-i18n';
import { DataTable, pluginLabelOf, type DataColumn } from '@brftech/filex-core';

import { TenantAppsApi, type AppTenantRow, type AppTenants } from '@/api/tenantApps';
import { extractError } from '@/api/client';
import { formatDate } from '@/lib/format';
import { useToastStore } from '@/stores/toast';
import Badge from '@/components/ui/Badge.vue';
import Toggle from '@/components/ui/Toggle.vue';

const props = defineProps<{ pluginId: number }>();

const { t, locale } = useI18n();
const toast = useToastStore();

const ans = ref<AppTenants | null>(null);
const loadError = ref('');
const saving = ref(false);

async function load() {
  loadError.value = '';
  try {
    ans.value = await TenantAppsApi.tenants(props.pluginId);
  } catch (e: unknown) {
    loadError.value = extractError(e, t('errors.loadFailed'));
  }
}
watch(() => props.pluginId, () => void load(), { immediate: true });

const columns = computed<DataColumn<AppTenantRow>[]>(() => [
  { id: 'name', label: t('appPlugins.detail.tenants.colTenant'), sortable: true },
  { id: 'allowed', label: t('appPlugins.detail.tenants.colAllowed') },
  { id: 'state', label: t('appPlugins.detail.tenants.colState'), width: 230 },
  { id: 'own', label: t('appPlugins.detail.tenants.colOwn'), width: 200 },
]);

const settingName = (key: string) => {
  const s = ans.value?.settings.find((x) => x.key === key);
  return pluginLabelOf(s?.field.label, locale.value) || key;
};

async function change(run: () => Promise<AppTenants>, said: string) {
  if (saving.value) return;
  saving.value = true;
  try {
    ans.value = await run();
    toast.success(said);
  } catch (e: unknown) {
    toast.error(extractError(e, t('errors.actionFailed')));
    await load();
  } finally {
    saving.value = false;
  }
}

function allow(row: AppTenantRow, on: boolean) {
  return change(
    () => TenantAppsApi.allow(props.pluginId, row.id, on),
    t(on ? 'appPlugins.detail.tenants.allowedToast' : 'appPlugins.detail.tenants.blockedToast', { name: row.name }),
  );
}

function setOpen(key: string, may: boolean) {
  const locked = new Set((ans.value?.settings ?? []).filter((s) => s.locked).map((s) => s.key));
  if (may) locked.delete(key);
  else locked.add(key);
  return change(() => TenantAppsApi.lock(props.pluginId, [...locked]), t('appPlugins.detail.tenants.lockSaved'));
}
</script>

<template>
  <section v-if="loadError || ans?.multi_tenant" class="space-y-3" data-testid="app-tenants">
    <h3 class="text-sm font-semibold">{{ t('appPlugins.detail.tenants.title') }}</h3>
    <p v-if="loadError" class="text-sm text-rose-700 dark:text-rose-300" role="alert">{{ loadError }}</p>
    <template v-else-if="ans">
      <p class="text-xs text-zinc-500">{{ t('appPlugins.detail.tenants.desc') }}</p>
      <DataTable table-id="admin.apps.detail.tenants" :columns="columns" :rows="ans.tenants" row-key="id" :empty="t('appPlugins.detail.tenants.noTenants')">
        <template #cell-allowed="{ row }">
          <Toggle
            :model-value="row.allowed"
            :disabled="saving"
            :name="`app-tenant-allowed-${row.id}`"
            :data-testid="`app-tenant-allowed-${row.id}`"
            @update:model-value="(v: boolean) => allow(row, v)"
          />
        </template>
        <template #cell-state="{ row }">
          <div class="space-y-0.5">
            <Badge v-if="!row.allowed" tone="amber">{{ t('appPlugins.detail.tenants.blocked') }}</Badge>
            <Badge v-else-if="!row.enabled">{{ t('appPlugins.detail.tenants.off') }}</Badge>
            <Badge v-else tone="emerald">{{ t('appPlugins.detail.tenants.on') }}</Badge>
            <div v-if="row.setup_done_at" class="text-[11px] text-zinc-500">
              {{ t('appPlugins.detail.tenants.setUp', { when: formatDate(row.setup_done_at, locale) }) }}
            </div>
          </div>
        </template>
        <template #cell-own="{ row }">
          <span class="text-xs">{{ row.own.map(settingName).join(', ') || '-' }}</span>
        </template>
      </DataTable>

      <div v-if="ans.settings.length" class="space-y-3" data-testid="app-setting-locks">
        <div>
          <h4 class="text-xs font-medium text-zinc-500">{{ t('appPlugins.detail.tenants.locksTitle') }}</h4>
          <p class="text-xs text-zinc-500">{{ t('appPlugins.detail.tenants.locksDesc') }}</p>
        </div>
        <Toggle
          v-for="s in ans.settings"
          :key="s.key"
          :model-value="!s.locked"
          :disabled="saving"
          :label="pluginLabelOf(s.field.label, locale) || s.key"
          :description="s.withheld ? t('appPlugins.detail.tenants.withheld') : undefined"
          :name="`app-setting-open-${s.key}`"
          :data-testid="`app-setting-open-${s.key}`"
          @update:model-value="(v: boolean) => setOpen(s.key, v)"
        />
      </div>
    </template>
  </section>
</template>
