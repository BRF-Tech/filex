<script setup lang="ts">
/**
 * ChipInput — a short list of tokens (extensions, MIME types, tags) typed one
 * at a time. Enter, comma or space commits the token; Backspace on an empty
 * box removes the last one; each chip has its own ×. With `split`, a pasted
 * list ("acme.com, acme.co.uk") becomes a chip each; without it the paste is
 * one token, for lists whose items may hold a space or a comma (a folder's
 * path, a directory group's name).
 */
import { computed, ref, useId } from 'vue';
import { X } from 'lucide-vue-next';
import { isListSeparatorKey, splitList } from '@brftech/filex-core';

interface Props {
  modelValue: string[];
  label?: string;
  hint?: string;
  /** What is wrong with the list: said under the box, in place of the hint. */
  error?: string | null;
  placeholder?: string;
  disabled?: boolean;
  /** Break a pasted list into its items. */
  split?: boolean;
  /** Applied to every token before it is kept (lower-casing, trimming a dot…). */
  normalize?: (raw: string) => string;
  name?: string;
}

const props = defineProps<Props>();
const emit = defineEmits<{ (e: 'update:modelValue', v: string[]): void }>();

const fallback = useId();
const id = computed(() => props.name ?? fallback);
const draft = ref('');

function clean(raw: string): string {
  const s = raw.trim();
  return props.normalize ? props.normalize(s) : s;
}

function commit() {
  const tokens = (props.split ? splitList(draft.value, { spaces: true, semicolons: true }) : [draft.value]).map(clean);
  draft.value = '';
  const next = [...props.modelValue];
  for (const token of tokens) if (token && !next.includes(token)) next.push(token);
  if (next.length !== props.modelValue.length) emit('update:modelValue', next);
}

function remove(idx: number) {
  emit('update:modelValue', props.modelValue.filter((_, i) => i !== idx));
}

function onKey(e: KeyboardEvent) {
  // ⚠ "،" / "，" end a chip too (core lib/listInput — an Arabic or CJK keyboard).
  if (e.key === 'Enter' || isListSeparatorKey(e.key) || e.key === ' ') {
    e.preventDefault();
    commit();
  } else if (e.key === 'Backspace' && draft.value === '' && props.modelValue.length) {
    remove(props.modelValue.length - 1);
  }
}
</script>

<template>
  <div class="space-y-1">
    <label v-if="label" :for="id" class="label-base">{{ label }}</label>
    <div
      class="flex min-h-[38px] flex-wrap items-center gap-1 rounded-lg border bg-white px-2 py-1 text-sm focus-within:ring-2 focus-within:ring-brand-500 dark:bg-zinc-900"
      :class="[error ? 'border-rose-500' : 'border-zinc-300 dark:border-zinc-700', disabled && 'opacity-60']"
    >
      <span
        v-for="(chip, i) in modelValue"
        :key="chip"
        class="inline-flex items-center gap-1 rounded bg-zinc-100 px-1.5 py-0.5 font-mono text-xs dark:bg-zinc-800"
        data-testid="chip"
      >
        {{ chip }}
        <button
          v-if="!disabled"
          type="button"
          class="rounded hover:text-rose-600"
          :aria-label="`${chip} ×`"
          @click="remove(i)"
        >
          <X class="h-3 w-3" />
        </button>
      </span>
      <input
        :id="id"
        v-model="draft"
        type="text"
        class="min-w-[6rem] flex-1 border-0 bg-transparent p-1 text-sm outline-none"
        :placeholder="placeholder"
        :disabled="disabled"
        :name="name"
        :aria-invalid="error ? 'true' : undefined"
        :aria-describedby="error ? `${id}-err` : hint ? `${id}-hint` : undefined"
        @keydown="onKey"
        @blur="commit"
      />
    </div>
    <p v-if="error" :id="`${id}-err`" class="error-text" data-testid="field-error">{{ error }}</p>
    <p v-else-if="hint" :id="`${id}-hint`" class="text-xs text-zinc-500">{{ hint }}</p>
  </div>
</template>
