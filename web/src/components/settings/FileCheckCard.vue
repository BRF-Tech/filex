<script setup lang="ts">
// The damaged file check on Admin -> Protection (docs/PROTECTION.md): the
// switch, how fast it reads, how often it runs, where the latest pass is, and
// the files it found. Every number and bound is the server's.
import { computed, ref, watch } from 'vue';
import { useI18n } from 'vue-i18n';
import { FileWarning, Save } from 'lucide-vue-next';
import { DataTable, type DataColumn } from '@brftech/filex-core';

import {
  ProtectionApi,
  type ProtectionDamagedFile,
  type ProtectionFileCheck,
  type ProtectionPatch,
} from '@/api/protection';
import { extractError } from '@/api/client';
import { useToastStore } from '@/stores/toast';
import { formatBytes, formatDateFull, formatNumber, formatRelative } from '@/lib/format';

import Button from '@/components/ui/Button.vue';
import Input from '@/components/ui/Input.vue';
import Toggle from '@/components/ui/Toggle.vue';

const check = defineModel<ProtectionFileCheck>({ required: true });

const { t, locale } = useI18n();
const toast = useToastStore();

const rate = ref<number>(check.value.mb_per_second);
const every = ref<number>(check.value.every_days);
const savingSwitch = ref(false);
const savingNumbers = ref(false);
const errRate = ref<string | null>(null);
const errEvery = ref<string | null>(null);

watch(() => check.value.mb_per_second, (v) => (rate.value = v));
watch(() => check.value.every_days, (v) => (every.value = v));

async function save(patch: ProtectionPatch) {
  const s = await ProtectionApi.update(patch);
  if (s.file_check) check.value = s.file_check;
  toast.success(t('protection.savedOk'));
}

async function saveEnabled(next: boolean) {
  savingSwitch.value = true;
  try {
    await save({ file_check_enabled: next });
  } catch (e: unknown) {
    toast.error(extractError(e, t('errors.generic')));
  } finally {
    savingSwitch.value = false;
  }
}

async function saveNumbers() {
  errRate.value = errEvery.value = null;
  savingNumbers.value = true;
  try {
    await save({ file_check_mb_per_second: rate.value, file_check_every_days: every.value });
  } catch (e: unknown) {
    // The server names the field it refused; its sentence goes under that one.
    const field = (e as { response?: { data?: { field?: string } } })?.response?.data?.field;
    const said = extractError(e, t('errors.generic'));
    if (field === 'file_check_every_days') errEvery.value = said;
    else errRate.value = said;
  } finally {
    savingNumbers.value = false;
  }
}

const status = computed(() => {
  const c = check.value;
  if (!c.started_at) return t('protection.fileCheck.never');
  const n = { files: formatNumber(c.files, locale.value), size: formatBytes(c.bytes, locale.value) };
  if (c.finished_at) {
    return t('protection.fileCheck.finished', { when: formatRelative(c.finished_at, locale.value), ...n });
  }
  if (!c.running) return t('protection.fileCheck.paused');
  return t('protection.fileCheck.running', { when: formatRelative(c.started_at, locale.value), ...n });
});

const counts = computed(() =>
  (['recorded', 'unread', 'skipped'] as const)
    .filter((k) => check.value[k] > 0)
    .map((k) => ({ k, text: t(`protection.fileCheck.${k}`, { n: formatNumber(check.value[k], locale.value) }) })),
);

const columns = computed<DataColumn<ProtectionDamagedFile>[]>(() => [
  { id: 'name', label: t('protection.fileCheck.colFile'), sortable: true, width: 180 },
  { id: 'storage', label: t('protection.fileCheck.colStorage'), sortable: true, width: 90 },
  { id: 'size', label: t('protection.fileCheck.colSize'), sortable: true, align: 'right', width: 70 },
  { id: 'found_at', label: t('protection.fileCheck.colFound'), sortable: true, width: 100 },
  { id: 'version', label: t('protection.fileCheck.colVersion'), width: 160 },
]);
</script>

<template>
  <div class="card card-body space-y-3" data-testid="file-check">
    <h2 class="flex items-center gap-2 text-base font-semibold">
      <FileWarning class="h-4 w-4" /> {{ t('protection.fileCheck.title') }}
    </h2>
    <p class="text-sm text-zinc-500 dark:text-zinc-400">{{ t('protection.fileCheck.desc') }}</p>

    <Toggle
      :model-value="check.enabled"
      :disabled="savingSwitch"
      :label="t('protection.fileCheck.enable')"
      :description="t('protection.fileCheck.enableHint')"
      name="file-check-enabled"
      data-testid="file-check-enabled"
      @update:model-value="saveEnabled"
    />

    <form class="space-y-3" novalidate data-testid="file-check-form" @submit.prevent="saveNumbers">
      <Input
        :model-value="rate"
        type="number"
        :min="check.mb_per_second_min"
        :max="check.mb_per_second_max"
        :step="1"
        :label="t('protection.fileCheck.rate')"
        :hint="t('protection.fileCheck.range', { min: check.mb_per_second_min, max: check.mb_per_second_max })"
        :error="errRate"
        class="max-w-xs"
        data-testid="file-check-rate"
        @update:model-value="(v) => ((rate = v as number), (errRate = null))"
      />
      <Input
        :model-value="every"
        type="number"
        :min="check.every_days_min"
        :max="check.every_days_max"
        :step="1"
        :label="t('protection.fileCheck.every')"
        :hint="t('protection.fileCheck.range', { min: check.every_days_min, max: check.every_days_max })"
        :error="errEvery"
        class="max-w-xs"
        data-testid="file-check-every"
        @update:model-value="(v) => ((every = v as number), (errEvery = null))"
      />
      <div class="flex justify-end pt-1">
        <Button type="submit" :loading="savingNumbers">
          <Save class="h-4 w-4" />
          {{ t('common.save') }}
        </Button>
      </div>
    </form>

    <div class="space-y-1 border-t border-zinc-200 pt-3 text-sm dark:border-zinc-800">
      <p data-testid="file-check-status">{{ status }}</p>
      <p v-for="c in counts" :key="c.k" class="text-zinc-500 dark:text-zinc-400">{{ c.text }}</p>
      <p v-if="check.left_out.length" class="text-amber-700 dark:text-amber-300" data-testid="file-check-left-out">
        {{ t('protection.fileCheck.leftOut', { names: check.left_out.join(', ') }) }}
      </p>
      <p v-if="check.finished_at && check.damaged_total === 0">{{ t('protection.fileCheck.none') }}</p>
    </div>

    <div v-if="check.damaged_total > 0" class="space-y-2" data-testid="file-check-damaged">
      <p class="text-sm font-semibold text-rose-700 dark:text-rose-300">
        {{ t('protection.fileCheck.damaged', { n: formatNumber(check.damaged_total, locale) }, check.damaged_total) }}
      </p>
      <p class="text-sm text-zinc-500 dark:text-zinc-400">
        {{ t('protection.fileCheck.damagedHint') }}
        <template v-if="check.damaged.length < check.damaged_total">
          {{ t('protection.fileCheck.shown', { n: formatNumber(check.damaged.length, locale) }) }}
        </template>
      </p>
      <DataTable table-id="admin.protection.damaged" :columns="columns" :rows="check.damaged" row-key="id">
        <template #cell-name="{ row }">
          <span class="font-medium">{{ row.name }}</span>
          <span class="tbl-sub tbl-mono tbl-clamp" :title="row.path">{{ row.path }}</span>
        </template>
        <template #cell-size="{ row }">
          <span class="tabular-nums whitespace-nowrap">{{ formatBytes(row.size, locale) }}</span>
        </template>
        <template #cell-found_at="{ row }">
          <span :title="formatDateFull(row.found_at, locale)">{{
            formatRelative(row.found_at, locale)
          }}</span>
        </template>
        <template #cell-version="{ row }">
          <template v-if="row.version">
            <span :title="formatDateFull(row.version.created_at, locale)">{{
              t('protection.fileCheck.version', {
                n: row.version.version_n,
                when: formatRelative(row.version.created_at, locale),
              })
            }}</span>
            <span class="tbl-sub">{{
              t(row.version.same ? 'protection.fileCheck.versionSame' : 'protection.fileCheck.versionOlder')
            }}</span>
          </template>
          <span v-else class="text-zinc-500 dark:text-zinc-400">{{ t('protection.fileCheck.versionNone') }}</span>
        </template>
      </DataTable>
    </div>
  </div>
</template>
