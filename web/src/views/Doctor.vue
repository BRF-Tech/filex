<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue';
import { DataTable, type DataColumn } from '@brftech/filex-core';
import { useI18n } from 'vue-i18n';
import { api } from '@/api/client';
import { langParam } from '@/api/screenLang';
import Button from '@/components/ui/Button.vue';
import Checkbox from '@/components/ui/Checkbox.vue';
import Spinner from '@/components/ui/Spinner.vue';
import { formatBytes } from '@/lib/format';

type Level = 'ok' | 'warning' | 'error';
/** `name` is what people call the subject (a storage's name); `subject`
 *  keeps its id for scripts. */
interface Check { code: string; level: Level; subject?: string; name?: string; message: string }
interface Report { version: string; level: Level; checks: Check[] }

/** A status sorts by how bad it is, not by its word in this language. */
const SEVERITY: Record<Level, number> = { ok: 0, warning: 1, error: 2 };

const { t, locale } = useI18n();
const columns = computed<DataColumn<Check>[]>(() => [
  { id: 'message', label: t('doctor.check'), sortable: true, width: 410, sortValue: (r) => r.message },
  { id: 'level', label: t('doctor.status'), sortable: true, width: 130, sortValue: (r) => SEVERITY[r.level] },
]);
const offline = ref(false);
const report = ref<Report>();
/** Why the last run gave no report: a run already going (429), or anything else. */
const failed = ref<'' | 'busy' | 'failed'>('');
const running = ref(false);
const tone = {
  ok: 'text-emerald-700 dark:text-emerald-300',
  warning: 'text-amber-700 dark:text-amber-300',
  error: 'text-rose-700 dark:text-rose-300',
};
let request: AbortController | undefined;
function reset() {
  request?.abort();
  report.value = undefined;
  failed.value = '';
}
watch([locale, offline], reset);
onUnmounted(reset);

/** The answer while another run (a second tab, another operator) is going. */
const HTTP_TOO_MANY = 429;
/** How long a run may take here: the server's two-minute budget for the
 *  checks, the update feed's own wait after it, and the way there and back. */
const RUN_WAIT_MS = 150_000;

// No automatic request on mount, locale change or retry: probes can be billed.
async function run() {
  if (running.value) return;
  reset();
  running.value = true;
  request = new AbortController();
  try {
    // POST: a run writes to every writable storage (#237).
    const { data } = await api.post<Report>('/admin/doctor', null, {
      params: { ...langParam(), offline: offline.value },
      timeout: RUN_WAIT_MS, signal: request.signal,
    });
    if (!request.signal.aborted) report.value = data;
  } catch (e) {
    if (!request.signal.aborted) {
      failed.value = (e as { response?: { status?: number } })?.response?.status === HTTP_TOO_MANY ? 'busy' : 'failed';
    }
  } finally {
    running.value = false;
  }
}
</script>

<template>
  <div class="max-w-2xl space-y-4">
    <h1 class="text-xl font-semibold">{{ t('doctor.title') }}</h1>
    <p class="text-sm text-zinc-600 dark:text-zinc-300">{{ t('doctor.hint') }}</p>
    <div class="flex flex-wrap items-center gap-4">
      <Checkbox v-model="offline" name="doctor-offline" :label="t('doctor.offline')" :disabled="running" />
      <Button :disabled="running" @click="run">
        <Spinner v-if="running" /> {{ t('doctor.run') }}
      </Button>
    </div>
    <p v-if="failed" role="alert" :class="tone.error">{{ t(`doctor.${failed}`) }}</p>
    <section aria-live="polite" :aria-busy="running">
      <div v-if="report" class="card card-body space-y-3">
        <h2 class="flex justify-between gap-2 font-semibold">
          filex {{ report.version }}
          <span :class="tone[report.level]">{{ t(`doctor.${report.level}`) }}</span>
        </h2>
        <DataTable table-id="admin.doctor.checks" :columns="columns" :rows="report.checks">
          <template #cell-message="{ row }">
            <div class="min-w-0 break-words whitespace-normal">
              {{ row.message }}
              <strong v-if="row.name || row.subject" class="ms-1">
                {{ row.name || (row.code.startsWith('doctor.staging_') ? formatBytes(Number(row.subject), locale) : row.subject) }}
              </strong>
              <code class="block text-xs opacity-75">{{ row.code }}</code>
            </div>
          </template>
          <template #cell-level="{ row }">
            <span :class="tone[row.level as Level]">{{ t('doctor.' + row.level) }}</span>
          </template>
        </DataTable>
      </div>
    </section>
  </div>
</template>
