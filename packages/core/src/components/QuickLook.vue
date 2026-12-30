<script setup lang="ts">
/**
 * QuickLook — wiring:c2 Space quick-look overlay.
 *
 * A thin behavioural wrapper over the existing PreviewModal (view
 * mode), so every viewer the modal knows (image/video/pdf/office/code/
 * 3D/archive/…) works in quick-look for free. What this layer adds:
 *
 *   - the quick-look key closes the peek again (Space by default — macOS
 *     Quick Look convention), and the open key promotes it into the full
 *     open flow (Enter by default, emit 'open-full'). Both come from the
 *     shortcut registry rather than from a comparison against the default
 *     key, so a remap reaches the overlay too
 *   - ← ↑ / → ↓ ask the host to move the selection; the host keeps the
 *     `file` prop in sync so the preview follows the selection. These are
 *     the peek's own arrows, not registry actions
 *   - a small floating hint bar naming those keys, read from the registry
 *
 * Keys are handled in window CAPTURE phase with stopPropagation so the
 * global shortcut registry never double-handles them; events that
 * originate in a form control inside a viewer (e.g. the CSV filter
 * input) are left alone. Esc is untouched — PreviewModal's own Modal
 * already closes on it.
 */
import { computed, onBeforeUnmount, watch } from 'vue';
import type { FileNode } from '../types/FileNode';
import type { LocaleCode } from '../types/ExplorerConfig';
import { useLocale } from '../composables/useLocale';
import { inlineKeyStep } from '../lib/direction';
import { eventMatchesShortcut, shortcutHint } from '../composables/useKeyboardShortcuts';
import PreviewModal from '../modals/PreviewModal.vue';
import { isTypingTarget } from '../lib/typingTarget';
import type { OpenHandler } from '../lib/appViewer';
import type { FileApi } from '../composables/useFileApi';

const props = defineProps<{
  open: boolean;
  locale: LocaleCode;
  file: FileNode | null;
  previewUrl: (path: string) => string;
  downloadUrl: (path: string) => string;
  onlyOfficeBase?: string | null;
  onlyOfficeConfigEndpoint?: string | null;
  authHeaders?: () => Record<string, string> | Promise<Record<string, string>>;
  authCredentials?: RequestCredentials;
  /** #494 - PreviewModal `fetchMedia`: the elements cannot carry the sign-in. */
  fetchMedia?: boolean;
  drawioUrl?: string | null;
  pdfWorkerUrl?: string | null;
  viewerBaseUrl?: string | null;
  theme?: 'light' | 'dark' | 'auto';
  /* === gorunum:v1-viewer — passed straight through to PreviewModal ===
   * The peek knows nothing about the listing either; the host that answers
   * `nav` is the one that can say "1 of 9". */
  /** 1-based position of `file` in the host's file list. */
  index?: number;
  /** How many files that list holds. */
  total?: number;
  /** API origin for the star toggle. */
  apiBase?: string;
  /** Draw the share action (the host must listen to `@share`). */
  shareEnabled?: boolean;
  /** #145 - the handlers that open the file (PreviewModal `openHandlers`):
   *  a video this browser cannot play offers "Open with <app>" here too, the
   *  explorer's viewer's own screen. */
  openHandlers?: OpenHandler[] | null;
  /** #630 - the peek follows the file's new versions (PreviewModal). */
  api?: FileApi | null;
  refreshCopy?: ((path: string) => Promise<boolean>) | null;
}>();

const emit = defineEmits<{
  (e: 'close'): void;
  /** Arrow navigation: -1 = previous file, +1 = next file. Now raised by the
   *  overlay's edge chevrons as well as by the arrow keys — ONE contract, two
   *  triggers, because a second navigation path would drift from this one. */
  (e: 'nav', delta: number): void;
  /** Enter — close the peek and open the file for real. */
  (e: 'open-full'): void;
  /** The viewer's share action (only reachable when `shareEnabled`). */
  (e: 'share'): void;
  /** The viewer's star toggle succeeded. */
  (e: 'starred', value: boolean): void;
  /** #145: "Open with <app>" from a video the viewer cannot play. */
  (e: 'open-with', id: string): void;
}>();

// ⚠ RTL: `dir` on the teleported hint, and ← is "next" in a right-to-left
// interface (the next file's chevron is on the left there).
const { t, dir } = useLocale(() => props.locale);

/**
 * The peek's own arrows. These are NOT registry actions — they only
 * mean anything while the overlay is up — so they are declared once
 * here and the hint bar prints this same constant. Two copies of a key
 * name is how a legend starts lying about the key it names.
 */
const NAV_KEYS = ['↑', '↓'] as const;

function onKeydown(e: KeyboardEvent) {
  if (!props.open) return;
  // The code editor is typing too, not only form controls (lib/typingTarget).
  if (isTypingTarget(e.target)) return;

  // ⚠ The registry first, and BEFORE the modifier bail-out: the user may
  // have remapped quick-look onto a combo that carries Ctrl or Alt. The
  // old version compared `e.key` to a hardcoded ' ' / 'Enter', so after a
  // remap the peek opened on the new key and still closed on the old one
  // — and the hint bar named the old one.
  if (eventMatchesShortcut(e, 'quicklook')) {
    e.preventDefault();
    e.stopPropagation();
    emit('close');
    return;
  }
  if (eventMatchesShortcut(e, 'open')) {
    e.preventDefault();
    e.stopPropagation();
    emit('open-full');
    return;
  }

  if (e.ctrlKey || e.metaKey || e.altKey) return;
  const step = e.key === 'ArrowDown' ? 1 : e.key === 'ArrowUp' ? -1 : inlineKeyStep(e.key, dir.value);
  if (step) {
    e.preventDefault();
    e.stopPropagation();
    emit('nav', step);
  }
}

/**
 * The legend, read from the live registry. A segment whose action the
 * user has unbound disappears rather than printing an empty key cap.
 */
const hintSegments = computed(() => {
  const segs: Array<{ id: string; keys: string[]; label: string }> = [];
  const close = shortcutHint('quicklook');
  if (close) segs.push({ id: 'quicklook', keys: [close], label: t('quicklook.hint_close') });
  segs.push({ id: 'nav', keys: [...NAV_KEYS], label: t('quicklook.hint_nav') });
  const open = shortcutHint('open');
  if (open) segs.push({ id: 'open', keys: [open], label: t('quicklook.hint_open') });
  return segs;
});

watch(
  () => props.open,
  (open) => {
    if (open) window.addEventListener('keydown', onKeydown, true);
    else window.removeEventListener('keydown', onKeydown, true);
  },
  { immediate: true },
);

onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown, true));
</script>

<template>
  <PreviewModal
    class="fe-quicklook"
    :open="open"
    :locale="locale"
    :file="file"
    :theme="theme"
    :preview-url="previewUrl"
    :download-url="downloadUrl"
    :only-office-base="onlyOfficeBase"
    :only-office-config-endpoint="onlyOfficeConfigEndpoint"
    open-mode="view"
    :auth-headers="authHeaders"
    :auth-credentials="authCredentials"
    :fetch-media="fetchMedia"
    :drawio-url="drawioUrl"
    :pdf-worker-url="pdfWorkerUrl"
    :viewer-base-url="viewerBaseUrl"
    :index="index"
    :total="total"
    :api-base="apiBase"
    :share-enabled="shareEnabled"
    :nav-enabled="true"
    :open-handlers="openHandlers"
    :api="api"
    :refresh-copy="refreshCopy"
    @close="emit('close')"
    @nav="(d: number) => emit('nav', d)"
    @share="emit('share')"
    @starred="(v: boolean) => emit('starred', v)"
    @open-with="(id: string) => emit('open-with', id)"
  />
  <!--
    Teleported under <body> for the same reason as ContextMenu and
    OnboardingTour: the hint carries the `fe` root class (that is how it
    reaches the `--fe-*` theme variables), so while it sits inside the
    explorer tree ANY host rule that reaches `.fe` by descendant also
    reaches the hint — and a host selector is always more specific than
    our own single class. web/src/views/Explore.vue sizes the embedded
    explorer with `.explore-host[data-v-…] .fe { height: 100% }`; that
    stretched the hint pill to the full viewport height (issue #22).
    Teleporting takes it out of every host container, so only the
    package's own rules can reach it.
  -->
  <Teleport to="body">
    <transition name="fe-toast">
      <div
        v-if="open"
        class="fe fe-ql-hint"
        :dir="dir"
        :class="{
          'fe--theme-light': theme === 'light',
          'fe--theme-dark': theme === 'dark',
        }"
        aria-hidden="true"
      >
        <template v-for="(seg, i) in hintSegments" :key="seg.id">
          <span v-if="i > 0" class="fe-ql-hint__sep">·</span>
          <span class="fe-ql-hint__seg">
            <kbd v-for="k in seg.keys" :key="k" class="fe-kbd">{{ k }}</kbd>
            {{ seg.label }}
          </span>
        </template>
      </div>
    </transition>
  </Teleport>
</template>
