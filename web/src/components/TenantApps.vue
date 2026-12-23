<script setup lang="ts">
/**
 * The platform's apps in one tenant (docs/MULTI-TENANCY.md → Apps in a
 * tenant): whether each runs here, the tenant's own value of the settings an
 * app lets a tenant have, and the tenant's own answers to its setup. Part of
 * TenantSelfService, so the tenant's administrator and the platform operator
 * see one thing. Which app is installed, and whether it may run here at all,
 * is the operator's (AppPluginTenants).
 *
 * A setting has its own value or it does not: a switch says which, and
 * without one the platform's is named under it - never a secret's, only that
 * there is one. Saving sends every switch, `null` for "the platform's".
 */
import { computed, onMounted, reactive, ref, watch } from 'vue';
import { useI18n } from 'vue-i18n';
import { Blocks, Lock, Save, Settings2 } from 'lucide-vue-next';
import { pluginLabelOf, storageFieldOf, StorageFields } from '@brftech/filex-core';

import { TenantAppsApi, type SetupViewEvent, type TenantApp, type TenantAppDetail, type TenantAppField } from '@/api/tenantApps';
import { extractError } from '@/api/client';
import { settingFromWire, settingToWire } from '@/lib/appSettings';
import { formatDate } from '@/lib/format';
import { useToastStore } from '@/stores/toast';
import Badge from '@/components/ui/Badge.vue';
import Button from '@/components/ui/Button.vue';
import Modal from '@/components/ui/Modal.vue';
import Toggle from '@/components/ui/Toggle.vue';
import AppSetupAppStep from '@/components/plugins/AppSetupAppStep.vue';

const props = defineProps<{ tenantId?: number; operator?: boolean }>();

const { t, locale } = useI18n();
const toast = useToastStore();

const apps = ref<TenantApp[]>([]);
const loadError = ref('');
const busy = ref('');

/** One app's open settings: the server's answer and what is being typed. */
interface Open {
  detail: TenantAppDetail;
  own: Record<string, boolean>;
  values: Record<string, unknown>;
  errors: Record<string, string>;
}
const open = reactive<Record<string, Open | undefined>>({});
const setupOf = ref<TenantApp | null>(null);

const uiLocale = computed<'en' | 'tr'>(() => (locale.value === 'tr' ? 'tr' : 'en'));
const label = (a: TenantApp) => pluginLabelOf(a.label, locale.value) || a.name;

async function load() {
  loadError.value = '';
  try {
    apps.value = await TenantAppsApi.list(props.tenantId);
  } catch (e: unknown) {
    loadError.value = extractError(e, t('errors.loadFailed'));
  }
}
onMounted(load);
watch(
  () => props.tenantId,
  () => {
    for (const k of Object.keys(open)) delete open[k];
    void load();
  },
);

function take(d: TenantAppDetail) {
  apps.value = apps.value.map((a) => (a.name === d.name ? d : a));
}

function seed(d: TenantAppDetail): Open {
  const own: Record<string, boolean> = {};
  const values: Record<string, unknown> = {};
  for (const f of d.fields) {
    own[f.field.key] = f.own;
    // A field given its own value starts from what holds today; a secret
    // starts empty, since the platform's is not the tenant's to copy.
    values[f.field.key] = settingFromWire(f.field, f.own ? f.value : f.inherited);
  }
  return { detail: d, own, values, errors: {} };
}

async function toggleSettings(a: TenantApp) {
  if (open[a.name]) {
    delete open[a.name];
    return;
  }
  busy.value = `open-${a.name}`;
  try {
    open[a.name] = seed(await TenantAppsApi.get(props.tenantId, a.name));
  } catch (e: unknown) {
    toast.error(extractError(e, t('errors.loadFailed')));
  } finally {
    busy.value = '';
  }
}

async function setEnabled(a: TenantApp, on: boolean) {
  busy.value = `enabled-${a.name}`;
  try {
    take(await TenantAppsApi.setEnabled(props.tenantId, a.name, on));
    toast.success(t(on ? 'tenantSelf.apps.switchedOn' : 'tenantSelf.apps.switchedOff', { name: label(a) }));
  } catch (e: unknown) {
    toast.error(extractError(e, t('errors.actionFailed')));
    await load();
  } finally {
    busy.value = '';
  }
}

async function save(o: Open) {
  const values: Record<string, string | null> = {};
  for (const f of o.detail.fields) {
    const k = f.field.key;
    // A locked one is the operator's: sending it at all is refused.
    if (f.locked) continue;
    if (o.own[k]) values[k] = settingToWire(o.values[k]);
    else if (f.own) values[k] = null;
  }
  o.errors = {};
  busy.value = `save-${o.detail.name}`;
  try {
    const d = await TenantAppsApi.putSettings(props.tenantId, o.detail.name, values);
    take(d);
    open[d.name] = seed(d);
    toast.success(t('tenantSelf.apps.saved'));
  } catch (e: unknown) {
    const r = (e as { response?: { data?: { field?: string; message?: string } } }).response?.data;
    if (r?.field && r.message) o.errors = { [r.field]: r.message };
    else toast.error(extractError(e, t('errors.saveFailed')));
  } finally {
    busy.value = '';
  }
}

function platformValue(f: TenantAppField): string {
  if (f.field.secret || f.field.type === 'password') return t(f.inherited_set ? 'tenantSelf.apps.platformSecret' : 'tenantSelf.apps.platformEmpty');
  if (f.field.type === 'bool') {
    return t('tenantSelf.apps.platformValue', { value: t(settingFromWire(f.field, f.inherited) ? 'common.yes' : 'common.no') });
  }
  if (!f.inherited) return t('tenantSelf.apps.platformEmpty');
  const picked = f.field.type === 'select' ? [settingFromWire(f.field, f.inherited)].flat() : [f.inherited];
  const names = picked.map((v) => pluginLabelOf(f.field.options?.find((o) => o.value === v)?.label, locale.value) || String(v));
  return t('tenantSelf.apps.platformValue', { value: names.join(', ') });
}

const hasSecret = (o: Open) => o.detail.fields.some((f) => f.field.secret && !f.locked);

const send = (body?: SetupViewEvent) => TenantAppsApi.setupView(props.tenantId, setupOf.value?.name ?? '', body);
</script>

<template>
  <div v-if="apps.length || loadError" class="card card-body space-y-3" data-testid="tenant-apps">
    <h2 class="flex items-center gap-2 text-base font-semibold"><Blocks class="h-4 w-4" aria-hidden="true" /> {{ t('tenantSelf.apps.title') }}</h2>
    <p class="text-sm text-zinc-500 dark:text-zinc-400">{{ t(operator ? 'tenantSelf.apps.hintOperator' : 'tenantSelf.apps.hint') }}</p>
    <p v-if="loadError" class="error-text" role="alert">{{ loadError }}</p>

    <div v-for="a in apps" :key="a.name" class="space-y-3 rounded-lg border border-zinc-200 p-3 dark:border-zinc-700" :data-testid="`tenant-app-${a.name}`">
      <div class="flex items-start justify-between gap-3">
        <div class="min-w-0 space-y-1">
          <h3 class="flex flex-wrap items-center gap-2 text-sm font-semibold">
            {{ label(a) }}
            <Badge v-if="a.blocked" tone="amber">{{ t('tenantSelf.apps.blocked') }}</Badge>
            <Badge v-else-if="!a.enabled">{{ t('tenantSelf.apps.off') }}</Badge>
          </h3>
          <p v-if="pluginLabelOf(a.description, locale)" class="text-xs text-zinc-500 dark:text-zinc-400">{{ pluginLabelOf(a.description, locale) }}</p>
          <p v-if="a.setup" class="text-xs text-zinc-500 dark:text-zinc-400" :data-testid="`tenant-app-setup-state-${a.name}`">
            {{ a.setup.done_at ? t('tenantSelf.apps.setupDone', { when: formatDate(a.setup.done_at, locale) }) : t('tenantSelf.apps.setupNeeded') }}
          </p>
        </div>
        <Toggle
          :model-value="a.enabled && !a.blocked"
          :disabled="a.blocked || busy === `enabled-${a.name}`"
          :label="t('common.enabled')"
          :name="`tenant-app-enabled-${a.name}`"
          :data-testid="`tenant-app-enabled-${a.name}`"
          @update:model-value="(v: boolean) => setEnabled(a, v)"
        />
      </div>

      <div v-if="a.settings || a.setup" class="flex flex-wrap gap-2">
        <Button
          v-if="a.settings"
          variant="outline"
          size="sm"
          :aria-expanded="!!open[a.name]"
          :loading="busy === `open-${a.name}`"
          :data-testid="`tenant-app-settings-${a.name}`"
          @click="toggleSettings(a)"
        >
          <Settings2 class="h-4 w-4" /> {{ t('tenantSelf.apps.settings') }}
        </Button>
        <Button v-if="a.setup" variant="outline" size="sm" :disabled="a.blocked" :data-testid="`tenant-app-setup-${a.name}`" @click="setupOf = a">
          {{ t('tenantSelf.apps.setupOpen') }}
        </Button>
      </div>

      <form v-if="open[a.name]" class="space-y-4" :data-testid="`tenant-app-form-${a.name}`" @submit.prevent="save(open[a.name]!)">
        <div v-for="f in open[a.name]!.detail.fields" :key="f.field.key" class="space-y-2" :data-testid="`tenant-app-field-${f.field.key}`">
          <p v-if="f.locked" class="flex items-center gap-1.5 text-sm">
            <Lock class="h-3.5 w-3.5 text-zinc-500" aria-hidden="true" />
            <span class="font-medium">{{ pluginLabelOf(f.field.label, locale) || f.field.key }}</span>
            <span class="text-xs text-zinc-500 dark:text-zinc-400">{{ t('tenantSelf.apps.locked') }}</span>
          </p>
          <template v-else>
            <Toggle
              :model-value="open[a.name]!.own[f.field.key]"
              :label="`${pluginLabelOf(f.field.label, locale) || f.field.key}: ${t('tenantSelf.apps.ownValue')}`"
              :description="open[a.name]!.own[f.field.key] ? undefined : platformValue(f)"
              :name="`tenant-app-own-${f.field.key}`"
              :data-testid="`tenant-app-own-${f.field.key}`"
              @update:model-value="(v: boolean) => (open[a.name]!.own[f.field.key] = v)"
            />
            <StorageFields
              v-if="open[a.name]!.own[f.field.key]"
              v-model="open[a.name]!.values"
              :fields="[storageFieldOf(f.field, uiLocale)]"
              :errors="open[a.name]!.errors"
              :locale="uiLocale"
            />
            <p v-else-if="open[a.name]!.errors[f.field.key]" class="error-text" role="alert">{{ open[a.name]!.errors[f.field.key] }}</p>
          </template>
        </div>
        <p v-if="hasSecret(open[a.name]!)" class="text-xs text-zinc-500 dark:text-zinc-400">{{ t('tenantSelf.apps.secretNote') }}</p>
        <div class="flex justify-end">
          <Button type="submit" size="sm" :loading="busy === `save-${a.name}`" :data-testid="`tenant-app-save-${a.name}`">
            <Save class="h-4 w-4" /> {{ t('common.save') }}
          </Button>
        </div>
      </form>
    </div>

    <Modal
      :model-value="setupOf !== null"
      :title="setupOf ? t('tenantSelf.apps.setupTitle', { name: label(setupOf) }) : ''"
      @update:model-value="(v: boolean) => !v && (setupOf = null)"
    >
      <AppSetupAppStep v-if="setupOf" :key="setupOf.name" :plugin="setupOf.name" :view="setupOf.setup?.view ?? ''" :done="false" :send="send" @done="load" />
      <template #footer>
        <Button size="sm" variant="outline" data-testid="tenant-app-setup-close" @click="setupOf = null">{{ t('common.close') }}</Button>
      </template>
    </Modal>
  </div>
</template>
