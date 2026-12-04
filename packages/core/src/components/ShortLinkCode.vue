<script setup lang="ts">
/**
 * ShortLinkCode — the code of the person's own for a new short address
 * (filex 0.64.0, filex-shortlink#1), beside "Get short link".
 *
 * ONE field for every surface that offers "Get short link" (the share
 * dialog's link and file request, My shares), drawn only where the app
 * holding the link-shortener role said this person may choose the code
 * (composables/useShortLinks `offersCode`). Left empty, the app makes a
 * code by its own rule, exactly as before. Enter is the same as pressing
 * "Get short link".
 */
import { useLocale } from '../composables/useLocale';
import { SHORT_CODE_MAX_BYTES } from '../composables/useShortLinks';
import { resolveLocale } from '../locales/resolve';
import type { LocaleCode } from '../types/ExplorerConfig';

const props = defineProps<{
  modelValue: string;
  disabled?: boolean;
  /** The data-testid of the field; the input is `<testid>-input`. */
  testid?: string;
  locale?: LocaleCode;
}>();

const emit = defineEmits<{
  (e: 'update:modelValue', value: string): void;
  /** Enter in the field: "Get short link" with what was typed. */
  (e: 'submit'): void;
}>();

const { t } = useLocale(() => resolveLocale(props.locale));
const tid = () => props.testid ?? 'short-code';
</script>

<template>
  <label class="fe-share__field fe-shortcode" :data-testid="tid()">
    <span class="fe-share__fieldlabel">{{ t('access.ui.short_code_label') }}</span>
    <input
      class="fe-share__input"
      type="text"
      dir="auto"
      autocomplete="off"
      autocapitalize="off"
      spellcheck="false"
      :maxlength="SHORT_CODE_MAX_BYTES"
      :value="modelValue"
      :placeholder="t('access.ui.short_code_placeholder')"
      :disabled="disabled"
      :data-testid="`${tid()}-input`"
      @input="emit('update:modelValue', ($event.target as HTMLInputElement).value)"
      @keydown.enter.prevent="emit('submit')"
    />
    <span class="fe-shortcode__help">{{ t('access.ui.short_code_help') }}</span>
  </label>
</template>
