<script setup lang="ts">
/**
 * QuotaField: a storage quota as the panel asks for one, Unlimited or a limit
 * in GB (GitHub #152). ONE field for every place that sets one: a person's
 * quota (UserEdit), the quota a new account starts with (Settings → New
 * accounts, for every new account and for a role) and the Add user form.
 *
 * The value is bytes: 0 is unlimited, a positive number the limit, and -1 a
 * limit whose size is not a number above 0 yet. The caller holds its save
 * back on -1; the field says why under the box (once it is typed in, or
 * `check` once a save was tried).
 *
 * ⚠ Unlimited is a choice of its own, not "type 0": the box used to say
 * "0 = unlimited" in its hint, so a limit cleared by mistake read as a
 * choice nobody made.
 */
import { computed, ref, watch } from 'vue';
import { useI18n } from 'vue-i18n';
import { ChoiceButtons, type ChoiceOption } from '@brftech/filex-core';

import Input from '@/components/ui/Input.vue';

const props = withDefaults(
  defineProps<{
    /** Bytes: 0 unlimited, -1 a limit with no size yet. */
    modelValue: number;
    /** The field's name; also the boxes' `name` and the test ids' prefix. */
    name: string;
    label?: string;
    hint?: string;
    /** The server's refusal, said under the field. */
    error?: string | null;
    disabled?: boolean;
    size?: 'sm' | 'md';
    /** A save was tried: a limit with no size is said before the box is touched. */
    check?: boolean;
  }>(),
  { size: 'md', label: undefined, hint: undefined, error: null },
);

const emit = defineEmits<{ (e: 'update:modelValue', v: number): void }>();
const { t } = useI18n();

/* 1000³: the base formatBytes shows sizes in, so the "10" typed here is the
 * "10 GB" the usage bar then says. */
const GB = 1_000_000_000;
const NO_SIZE = -1;

const toGb = (bytes: number) => Math.round((bytes / GB) * 100) / 100;
function bytesOf(v: number | string | null): number {
  const n = typeof v === 'number' ? v : Number(String(v ?? '').trim().replace(',', '.'));
  return v !== '' && v !== null && Number.isFinite(n) && n > 0 ? Math.round(n * GB) : NO_SIZE;
}

const mode = ref<'unlimited' | 'limit'>(props.modelValue === 0 ? 'unlimited' : 'limit');
/* Kept while Unlimited is chosen, so choosing Limit again brings it back. */
const gb = ref<number | string | null>(props.modelValue > 0 ? toGb(props.modelValue) : null);
const touched = ref(false);

/** What the field holds, in bytes. */
const current = computed(() => (mode.value === 'unlimited' ? 0 : bytesOf(gb.value)));

/* A value from outside (the server's, a role switched on the form): the
 * field follows it. Its own value coming back is not one. */
watch(
  () => props.modelValue,
  (v) => {
    if (v === current.value) return;
    touched.value = false;
    if (v === 0) {
      mode.value = 'unlimited';
      return;
    }
    mode.value = 'limit';
    gb.value = v > 0 ? toGb(v) : null;
  },
);

// ⚠ computed: a label built once keeps the language the page opened in.
const modes = computed<ChoiceOption[]>(() => [
  { value: 'unlimited', label: t('quota.unlimited') },
  { value: 'limit', label: t('quota.limit') },
]);

function pick(v: string | string[]) {
  const next = v === 'limit' ? 'limit' : 'unlimited';
  if (next === mode.value) return;
  mode.value = next;
  emit('update:modelValue', current.value);
}

function typed(v: string | number | null) {
  gb.value = v;
  touched.value = true;
  emit('update:modelValue', current.value);
}

const sizeError = computed(() =>
  mode.value === 'limit' && current.value < 0 && (touched.value || props.check) ? t('quota.sizeNeeded') : null,
);
const labelId = computed(() => `${props.name}-label`);
</script>

<template>
  <div class="space-y-1" :data-testid="name">
    <p v-if="label" :id="labelId" class="label-base">{{ label }}</p>
    <div class="flex flex-wrap items-end gap-2">
      <ChoiceButtons
        :options="modes"
        :model-value="mode"
        segmented
        :disabled="disabled"
        :invalid="!!error"
        :aria-labelledby="label ? labelId : undefined"
        :aria-label="label ? undefined : t('quota.title')"
        :testid="`${name}-mode`"
        :testid-prefix="name"
        @update:model-value="pick"
      />
      <Input
        v-if="mode === 'limit'"
        :model-value="gb"
        type="number"
        :min="0"
        :step="0.5"
        :label="t('users.quota.limitLabel')"
        :name="`${name}-gb`"
        :size="size"
        :disabled="disabled"
        :error="sizeError"
        class="w-36"
        @update:model-value="typed"
      />
    </div>
    <p v-if="error" class="text-xs text-rose-600 dark:text-rose-400" :data-testid="`${name}-error`">{{ error }}</p>
    <p v-else-if="hint" class="text-xs text-zinc-500 dark:text-zinc-400">{{ hint }}</p>
  </div>
</template>
