<script setup lang="ts">
/**
 * BulkRenameModal — new names for a whole selection at once.
 *
 * ⚠⚠ This dialog makes no name. The rule goes to the server
 * (`?action=rename-preview`), and every name, and every reason one cannot be
 * given, comes back from it: the same function makes the names of the rename
 * itself (backend internal/bulkname). `plan` in the answer is the preview the
 * person confirms, and the server refuses a rename whose preview has changed
 * since. An example computed here would sooner or later promise another name.
 */
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import type { LocaleCode, ThemeMode } from '../types/ExplorerConfig';
import type { RenamePreview, RenamePreviewItem, RenameRule } from '../composables/useFileApi';
import { useLocale } from '../composables/useLocale';
import ChoiceButtons, { type ChoiceOption } from '../components/ChoiceButtons.vue';
import DataTable, { type DataColumn } from '../components/DataTable.vue';
import Modal from './Modal.vue';

const props = defineProps<{
  open: boolean;
  locale: LocaleCode;
  theme?: ThemeMode;
  count: number;
  /** Asks the server what the items would be called. */
  preview: (rule: RenameRule) => Promise<RenamePreview>;
  /** Words for a request that failed. */
  failure: (err: unknown) => string;
  busy?: boolean;
  /** Why the last attempt did not happen. */
  error?: string | null;
}>();

const emit = defineEmits<{
  (e: 'close'): void;
  (e: 'submit', value: { rule: RenameRule; plan: string; count: number }): void;
}>();

/** How long the form rests before the server is asked. */
const REST_MS = 250;

const { t } = useLocale(() => props.locale);

const mode = ref<RenameRule['mode']>('number');
const name = ref('');
const start = ref<number | ''>(1);
const digits = ref<number | ''>('');
const find = ref('');
const replace = ref('');
const matchCase = ref(false);
const extension = ref(false);
const date = ref<'modified' | 'today'>('modified');
const position = ref<'before' | 'after'>('before');
const format = ref<'iso' | 'compact' | 'dmy'>('iso');

const answer = ref<RenamePreview | null>(null);
const asking = ref(false);
const failed = ref('');

const modes = computed<ChoiceOption[]>(() => [
  { value: 'number', label: t('bulk_rename.mode.number') },
  { value: 'replace', label: t('bulk_rename.mode.replace') },
  { value: 'date', label: t('bulk_rename.mode.date') },
]);
const dates = computed<ChoiceOption[]>(() => [
  { value: 'modified', label: t('bulk_rename.date.modified') },
  { value: 'today', label: t('bulk_rename.date.today') },
]);
const positions = computed<ChoiceOption[]>(() => [
  { value: 'before', label: t('bulk_rename.position.before') },
  { value: 'after', label: t('bulk_rename.position.after') },
]);
const formats = computed<ChoiceOption[]>(() => [
  { value: 'iso', label: t('bulk_rename.format.iso') },
  { value: 'compact', label: t('bulk_rename.format.compact') },
  { value: 'dmy', label: t('bulk_rename.format.dmy') },
]);

/** The rule as the server takes it; null while there is nothing to ask. */
const rule = computed<RenameRule | null>(() => {
  if (mode.value === 'number') {
    return {
      mode: 'number',
      name: name.value.trim(),
      start: Math.max(0, Math.trunc(Number(start.value) || 0)),
      digits: Math.max(0, Math.trunc(Number(digits.value) || 0)),
    };
  }
  if (mode.value === 'replace') {
    if (!find.value) return null;
    return {
      mode: 'replace',
      find: find.value,
      replace: replace.value,
      match_case: matchCase.value,
      extension: extension.value,
    };
  }
  return { mode: 'date', date: date.value, position: position.value, format: format.value };
});

let timer: ReturnType<typeof setTimeout> | undefined;
let asked = 0;

async function ask() {
  const turn = ++asked;
  const r = rule.value;
  failed.value = '';
  if (!props.open || !r) {
    answer.value = null;
    asking.value = false;
    return;
  }
  asking.value = true;
  try {
    const got = await props.preview(r);
    if (turn === asked) answer.value = got;
  } catch (err) {
    if (turn !== asked) return;
    answer.value = null;
    failed.value = props.failure(err);
  } finally {
    if (turn === asked) asking.value = false;
  }
}

function askSoon() {
  clearTimeout(timer);
  asked++; // an answer still on its way is about another rule
  asking.value = !!rule.value;
  timer = setTimeout(() => void ask(), REST_MS);
}

watch(
  () => props.open,
  (open) => {
    clearTimeout(timer);
    asked++;
    if (!open) return;
    mode.value = 'number';
    name.value = '';
    start.value = 1;
    digits.value = '';
    find.value = '';
    replace.value = '';
    matchCase.value = false;
    extension.value = false;
    answer.value = null;
    void ask();
  },
  { immediate: true },
);
watch(rule, () => {
  if (props.open) askSoon();
});
// A refused rename: what the folder holds may have changed, so it is asked
// again and the row that stands in the way is shown.
watch(
  () => props.error,
  (e) => {
    if (e && props.open) void ask();
  },
);
onBeforeUnmount(() => clearTimeout(timer));

const columns = computed<DataColumn<RenamePreviewItem>[]>(() => [
  { id: 'name', label: t('bulk_rename.col.name'), width: 280, min: 140, lead: true },
  { id: 'new_name', label: t('bulk_rename.col.new_name'), width: 380, min: 160, hideable: false },
]);
const rows = computed(() => answer.value?.items ?? []);
const ready = computed(
  () => !asking.value && !props.busy && !!answer.value && answer.value.problems === 0 && answer.value.changed > 0,
);

const summary = computed(() => {
  if (failed.value) return '';
  if (!rule.value) return t('bulk_rename.find_first');
  const a = answer.value;
  if (!a) return t('bulk_rename.asking');
  if (a.problems > 0) return t('bulk_rename.problems', { n: a.problems });
  if (a.changed === 0) return t('bulk_rename.nothing');
  return t('bulk_rename.changed', { n: a.changed });
});

function submit() {
  if (!ready.value || !rule.value || !answer.value) return;
  emit('submit', { rule: rule.value, plan: answer.value.plan, count: answer.value.changed });
}
</script>

<template>
  <Modal :open="open" :title="t('bulk_rename.title', { n: count })" :locale="locale" size="lg" :busy="busy" @close="emit('close')">
    <form class="fe-form fe-bulkname" data-testid="bulk-rename" @submit.prevent="submit">
      <ChoiceButtons
        v-model="mode"
        segmented
        :options="modes"
        :aria-label="t('bulk_rename.mode')"
        testid-prefix="bulk-rename-mode"
      />
      <div v-if="mode === 'number'" class="fe-bulkname__fields">
        <label class="fe-field fe-bulkname__wide">
          <span class="fe-field__label">{{ t('bulk_rename.number.name') }}</span>
          <input
            v-model="name"
            class="fe-input"
            type="text"
            maxlength="255"
            autocomplete="off"
            :placeholder="t('bulk_rename.number.name_hint')"
            data-testid="bulk-rename-name"
          />
        </label>
        <label class="fe-field">
          <span class="fe-field__label">{{ t('bulk_rename.number.start') }}</span>
          <input v-model.number="start" class="fe-input" type="number" min="0" data-testid="bulk-rename-start" />
        </label>
        <label class="fe-field">
          <span class="fe-field__label">{{ t('bulk_rename.number.digits') }}</span>
          <input
            v-model.number="digits"
            class="fe-input"
            type="number"
            min="1"
            max="9"
            :placeholder="t('bulk_rename.number.digits_auto')"
            data-testid="bulk-rename-digits"
          />
        </label>
      </div>
      <template v-else-if="mode === 'replace'">
        <div class="fe-bulkname__fields">
          <label class="fe-field fe-bulkname__wide">
            <span class="fe-field__label">{{ t('bulk_rename.replace.find') }}</span>
            <input v-model="find" class="fe-input" type="text" maxlength="255" autocomplete="off" data-testid="bulk-rename-find" />
          </label>
          <label class="fe-field fe-bulkname__wide">
            <span class="fe-field__label">{{ t('bulk_rename.replace.with') }}</span>
            <input v-model="replace" class="fe-input" type="text" maxlength="255" autocomplete="off" data-testid="bulk-rename-replace" />
          </label>
        </div>
        <div class="fe-bulkname__fields">
          <label class="fe-checkbox">
            <input v-model="matchCase" type="checkbox" />
            <span>{{ t('bulk_rename.replace.match_case') }}</span>
          </label>
          <label class="fe-checkbox">
            <input v-model="extension" type="checkbox" data-testid="bulk-rename-extension" />
            <span>{{ t('bulk_rename.replace.extension') }}</span>
          </label>
        </div>
      </template>
      <div v-else class="fe-bulkname__fields">
        <ChoiceButtons v-model="date" segmented :options="dates" :aria-label="t('bulk_rename.date')" testid-prefix="bulk-rename-date" />
        <ChoiceButtons v-model="position" segmented :options="positions" :aria-label="t('bulk_rename.position')" testid-prefix="bulk-rename-position" />
        <ChoiceButtons v-model="format" segmented :options="formats" :aria-label="t('bulk_rename.format')" testid-prefix="bulk-rename-format" />
      </div>

      <p
        class="fe-bulkname__summary"
        :class="{ 'is-problem': !!answer && answer.problems > 0 }"
        role="status"
        data-testid="bulk-rename-summary"
      >{{ summary }}</p>
      <div class="fe-bulkname__table">
        <DataTable
          :rows="rows"
          :columns="columns"
          row-key="path"
          table-id="bulk-rename"
          :locale="locale"
          :theme="theme"
          :loading="asking"
          empty=""
          :aria-label="t('bulk_rename.table')"
          :row-attrs="(r: RenamePreviewItem) => ({ 'data-problem': r.problem || undefined })"
        >
          <template #cell-new_name="{ row }">
            <div class="fe-bulkname__new">
              <bdi :class="{ 'is-same': !row.changed }">{{ row.new_name }}</bdi>
              <span v-if="row.problem" class="fe-bulkname__problem">{{ row.problem_text }}</span>
            </div>
          </template>
        </DataTable>
      </div>
      <p v-if="failed || error" class="fe-form__error" role="alert" data-testid="bulk-rename-error">{{ failed || error }}</p>
    </form>
    <template #actions>
      <button type="button" class="fe-btn" :disabled="busy" @click="emit('close')">{{ t('modal.rename.cancel') }}</button>
      <button
        type="button"
        class="fe-btn fe-btn--primary"
        :disabled="!ready"
        :aria-busy="busy ? 'true' : undefined"
        data-testid="bulk-rename-submit"
        @click="submit"
      >
        {{ busy ? t('modal.rename.saving') : t('bulk_rename.apply') }}
      </button>
    </template>
  </Modal>
</template>
