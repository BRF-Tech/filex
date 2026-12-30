<script setup lang="ts" generic="V extends string">
/**
 * One choice of a few, all of them on screen with what each one does. For a
 * list to pick from, ui/Select.
 */
import { useId } from 'vue';

defineProps<{
  modelValue: V;
  /** What is being chosen: the group's visible heading and its name. */
  legend: string;
  options: Array<{ value: V; label: string; description?: string }>;
  disabled?: boolean;
}>();
const emit = defineEmits<{ (e: 'update:modelValue', v: V): void }>();

const name = useId();
</script>

<template>
  <fieldset class="min-w-0 space-y-2" :disabled="disabled">
    <legend class="label-base">{{ legend }}</legend>
    <label v-for="o in options" :key="o.value" class="flex cursor-pointer items-start gap-2">
      <input
        type="radio"
        class="mt-0.5 h-4 w-4 shrink-0 border-zinc-300 text-brand-600 focus:ring-brand-500 dark:border-zinc-600 dark:bg-zinc-900"
        :name="name"
        :value="o.value"
        :checked="o.value === modelValue"
        :data-testid="`radio-${o.value}`"
        @change="emit('update:modelValue', o.value)"
      />
      <span class="flex min-w-0 flex-col leading-tight">
        <span class="text-sm">{{ o.label }}</span>
        <span v-if="o.description" class="text-xs text-zinc-500 dark:text-zinc-400">{{ o.description }}</span>
      </span>
    </label>
  </fieldset>
</template>
