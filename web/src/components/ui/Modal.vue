<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue';
// The module-level `t` (no injection): this dialog is mounted by component
// tests that install no i18n plugin, and the one word it says must still
// follow the active language.
import { t } from '@/i18n';

interface Props {
  modelValue: boolean;
  title?: string;
  size?: 'sm' | 'md' | 'lg' | 'xl';
  closeOnBackdrop?: boolean;
  preventClose?: boolean;
}

const props = withDefaults(defineProps<Props>(), {
  size: 'md',
  closeOnBackdrop: true,
});

const emit = defineEmits<{
  (e: 'update:modelValue', v: boolean): void;
  (e: 'close'): void;
}>();

const dialog = ref<HTMLDialogElement | null>(null);

function close() {
  if (props.preventClose) return;
  emit('update:modelValue', false);
  emit('close');
}

watch(
  () => props.modelValue,
  (v) => {
    const el = dialog.value;
    if (!el) return;
    if (v && !el.open) {
      el.showModal();
    } else if (!v && el.open) {
      el.close();
    }
  },
  { flush: 'post' },
);

function onCancel(ev: Event) {
  // The native <dialog> 'cancel' event fires on Esc; honor preventClose.
  if (props.preventClose) {
    ev.preventDefault();
    return;
  }
  emit('update:modelValue', false);
  emit('close');
}

function onBackdropClick(ev: MouseEvent) {
  if (!props.closeOnBackdrop) return;
  if (ev.target === dialog.value) close();
}

let unmounted = false;

/**
 * The <dialog> closed by itself, not through this component (its own close()
 * and the watch above go through modelValue first). ⚠ A browser does that on
 * a SECOND Escape even when `cancel` was prevented: without a click between
 * the two, the second one's cancel cannot be prevented (the close-watcher
 * rule against a page that traps its reader; Chromium). A dialog that must
 * stay (`preventClose` - an install on its way, a key being made) is opened
 * again; any other one tells its owner it closed, so `modelValue` never says
 * open over a closed dialog.
 */
function onNativeClose() {
  const el = dialog.value;
  if (unmounted || !el || !props.modelValue || el.open) return;
  if (props.preventClose) {
    if (el.isConnected) el.showModal();
    return;
  }
  emit('update:modelValue', false);
  emit('close');
}

onBeforeUnmount(() => {
  unmounted = true;
  if (dialog.value?.open) dialog.value.close();
});

const sizeClass = {
  sm: 'max-w-sm',
  md: 'max-w-md',
  lg: 'max-w-2xl',
  xl: 'max-w-4xl',
}[props.size];
</script>

<template>
  <dialog
    ref="dialog"
    class="m-0 w-full max-w-none rounded-lg bg-transparent px-3 py-0 backdrop:bg-zinc-950/60 backdrop:backdrop-blur-sm"
    @cancel="onCancel"
    @close="onNativeClose"
    @click="onBackdropClick"
  >
    <div
      class="card mx-auto my-10 w-full animate-scale-in"
      :class="sizeClass"
      role="dialog"
      aria-modal="true"
    >
      <header v-if="title || $slots.header" class="card-header flex items-start justify-between gap-4">
        <div class="min-w-0">
          <slot name="header">
            <h2 class="text-base font-semibold text-zinc-900 dark:text-zinc-100 truncate">
              {{ title }}
            </h2>
          </slot>
        </div>
        <button
          v-if="!preventClose"
          type="button"
          class="rounded-md p-1 text-zinc-500 hover:text-zinc-800 hover:bg-zinc-100 dark:hover:text-zinc-100 dark:hover:bg-zinc-800"
          :aria-label="t('common.close')"
          @click="close"
        >
          <svg class="h-5 w-5" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true">
            <path
              fill-rule="evenodd"
              d="M4.22 4.22a.75.75 0 011.06 0L10 8.94l4.72-4.72a.75.75 0 111.06 1.06L11.06 10l4.72 4.72a.75.75 0 11-1.06 1.06L10 11.06l-4.72 4.72a.75.75 0 01-1.06-1.06L8.94 10 4.22 5.28a.75.75 0 010-1.06z"
              clip-rule="evenodd"
            />
          </svg>
        </button>
      </header>

      <div class="card-body">
        <slot />
      </div>

      <footer v-if="$slots.footer" class="card-header flex items-center justify-end gap-2 border-t border-zinc-200 dark:border-zinc-800 border-b-0">
        <slot name="footer" />
      </footer>
    </div>
  </dialog>
</template>
