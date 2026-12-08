<script setup lang="ts">
/**
 * LookPicker — a form field's `color` or `emblem` value, chosen by sight
 * (GitHub #157: an app's "Folder colour" dialog; any app may ask for either).
 *
 *   - `color`: the swatches (the field's own `options`, else lib/folderLook
 *     LOOK_PALETTE), "Default" first, and a HEX box beside them. The value is
 *     `#rrggbb` or '' (the folder's own colour).
 *   - `emblem`: the emblems the field offers (`options`, the app takes them
 *     from pluginkit.FolderEmblems), "None" first. Each is drawn the way a
 *     folder draws it — filex's own picture as a mask (lib/folderLook) — so
 *     the picker shows exactly what the folder will.
 *
 * One radio group, the same keys as ChoiceButtons (one tab stop, the arrows
 * along the line, mirrored in right-to-left, Home / End). Never a native
 * select. No `<style>`: the rules are `.fe-look-pick*` in styles/base.css.
 */
import { computed, inject, ref, watch } from 'vue';
import { dirOfElement, inlineKeyStep } from '../lib/direction';
import { FOLDER_LOOK_ICONS, LOOK_PALETTE, emblemUrl, inkOn } from '../lib/folderLook';

export interface LookPickOption {
  value: string;
  label: string;
}

const props = defineProps<{
  kind: 'color' | 'emblem';
  modelValue: string;
  options: LookPickOption[];
  /** The words of the first cell ("Default" / "None") and of the HEX box. */
  noneLabel: string;
  hexLabel?: string;
  disabled?: boolean;
  invalid?: boolean;
  ariaLabel?: string;
  id?: string;
  testidPrefix?: string;
}>();

const emit = defineEmits<{
  (e: 'update:modelValue', v: string): void;
}>();

const maskOf = inject(FOLDER_LOOK_ICONS, null);
const HEX = /^#[0-9a-f]{6}$/;

/** The cells, "none" first. A colour field with no options of its own offers
 *  the palette; an option that is not a colour (or not an emblem name) is not
 *  drawn: the server refuses it anyway. */
const cells = computed<LookPickOption[]>(() => {
  let given = props.options;
  if (props.kind === 'color') {
    if (!given.length) given = LOOK_PALETTE.map((c) => ({ value: c, label: c }));
    given = given.filter((o) => HEX.test(o.value.toLowerCase())).map((o) => ({ ...o, value: o.value.toLowerCase() }));
  } else {
    given = given.filter((o) => emblemUrl(o.value) !== '');
  }
  return [{ value: '', label: props.noneLabel }, ...given];
});

const current = computed(() => (props.kind === 'color' ? (props.modelValue ?? '').toLowerCase() : (props.modelValue ?? '')));

/** A colour typed in the box that is not on the palette is still the value:
 *  no swatch is checked, the box shows it. */
const onPalette = computed(() => cells.value.some((c) => c.value === current.value));

function choose(v: string) {
  if (props.disabled) return;
  emit('update:modelValue', v);
}

function tabIndexOf(v: string, i: number): number {
  if (onPalette.value) return v === current.value ? 0 : -1;
  return i === 0 ? 0 : -1;
}

function onKey(e: KeyboardEvent, i: number) {
  const n = cells.value.length;
  let next = -1;
  const step = inlineKeyStep(e.key, dirOfElement(e.currentTarget as Element));
  if (step !== 0) next = (i + step + n) % n;
  else if (e.key === 'ArrowDown') next = (i + 1) % n;
  else if (e.key === 'ArrowUp') next = (i - 1 + n) % n;
  else if (e.key === 'Home') next = 0;
  else if (e.key === 'End') next = n - 1;
  if (next < 0) return;
  e.preventDefault();
  choose(cells.value[next].value);
  const group = (e.currentTarget as HTMLElement).parentElement;
  (group?.children[next] as HTMLElement | undefined)?.focus();
}

/** The swatch's own look: its colour (CSSOM, never a style attribute in
 *  markup), or the emblem's picture as a mask once it is loaded. */
function cellStyle(c: LookPickOption): Record<string, string> | undefined {
  if (!c.value) return undefined;
  if (props.kind === 'color') return { '--flook': c.value, '--flook-ink': inkOn(c.value) };
  const blob = maskOf ? maskOf(emblemUrl(c.value)) : null;
  return blob && /^blob:[^\s"'()\<>]+$/.test(blob)
    ? { '--flook-emblem': `url("${blob}")`, '--flook-ink': 'currentColor' }
    : undefined;
}

/* ── the HEX box ─────────────────────────────────────────────────────── */
const hex = ref(current.value);
watch(current, (v) => {
  if (v !== hex.value.trim().toLowerCase()) hex.value = v;
});
const hexBad = computed(() => {
  const v = hex.value.trim();
  return v !== '' && !HEX.test(normaliseHex(v));
});
function normaliseHex(v: string): string {
  const s = v.trim().toLowerCase();
  return s.startsWith('#') ? s : `#${s}`;
}
function onHex(v: string) {
  hex.value = v;
  const s = v.trim();
  if (s === '') return choose('');
  const n = normaliseHex(s);
  if (HEX.test(n)) choose(n);
}
</script>

<template>
  <div class="fe-look-pick" :class="[`fe-look-pick--${kind}`, { 'is-invalid': invalid }]">
    <div
      class="fe-look-pick__cells"
      role="radiogroup"
      :aria-label="ariaLabel"
      :data-testid="testidPrefix ? `${testidPrefix}-cells` : undefined"
    >
      <button
        v-for="(c, i) in cells"
        :key="c.value || '-'"
        type="button"
        role="radio"
        class="fe-look-pick__cell"
        :class="{ 'is-on': c.value === current, 'is-none': !c.value }"
        :aria-checked="c.value === current ? 'true' : 'false'"
        :aria-label="c.label"
        :title="c.label"
        :tabindex="tabIndexOf(c.value, i)"
        :disabled="disabled"
        :style="cellStyle(c)"
        :data-testid="testidPrefix ? `${testidPrefix}-${c.value ? c.value.replace('#', '') : 'none'}` : undefined"
        @click="choose(c.value)"
        @keydown="onKey($event, i)"
      >
        <span v-if="kind === 'emblem' && c.value" class="fe-look-pick__emblem" aria-hidden="true"></span>
      </button>
    </div>
    <label v-if="kind === 'color'" class="fe-look-pick__hex">
      <span class="fe-look-pick__hexlabel">{{ hexLabel || 'HEX' }}</span>
      <span class="fe-look-pick__preview" :style="HEX.test(current) ? { '--flook': current } : undefined" aria-hidden="true"></span>
      <input
        :id="id"
        class="fe-cfield__input fe-cfield__input--mono fe-look-pick__input"
        :class="{ 'is-invalid': hexBad }"
        type="text"
        dir="ltr"
        inputmode="text"
        autocomplete="off"
        spellcheck="false"
        maxlength="7"
        placeholder="#3b82f6"
        :value="hex"
        :disabled="disabled"
        :aria-invalid="hexBad ? 'true' : undefined"
        :data-testid="testidPrefix ? `${testidPrefix}-hex` : undefined"
        @input="onHex(($event.target as HTMLInputElement).value)"
      />
    </label>
  </div>
</template>
