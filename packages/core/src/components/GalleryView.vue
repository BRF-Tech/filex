<script setup lang="ts">
// (unscoped styles by design — see base.css wiring:d2 block; SFC scoped
// styles are banned for webcomponent data-v hash mismatch reasons.)
/**
 * GalleryView — wiring:d2. Third view mode: large-thumbnail gallery for
 * visual browsing (photos/videos). Derived from GridView (same props/emits,
 * same listbox a11y, same selection/drag/touch contract) but renders big
 * square tiles: thumbnail (or SVG file-type icon fallback) with the name
 * below and size+date revealed on hover/focus. GridView itself is untouched.
 */
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import { useFolderDropTarget } from '../composables/useFolderDropTarget'; /* #230 */
import { useVirtualWindow, VIRTUAL_MIN_ITEMS, findScrollParent } from '../composables/useVirtualWindow';
import type { FileNode } from '../types/FileNode';
import type { LocaleCode } from '../types/ExplorerConfig';
import { useLocale } from '../composables/useLocale';
import { lockOf, lockWords } from '../lib/appLock';
import { linkWordsFor } from '../lib/symlink'; /* issue #34 — a link that will not open */
import { unavailableWordsFor } from '../lib/unavailable'; /* issue #104 - an entry the storage could not answer for */
import { thumbNoteWords } from '../lib/thumbNote'; /* 0.50 - why a file has no thumbnail */
import { checkMod, clickMod, useRowTouch, type ClickMod } from '../composables/useRowTouch';
import ItemCheck from './ItemCheck.vue';
import { encryptedFolderTile, fileIconTile, isEncryptedFolder } from '../lib/fileIcons';
import { useLookVars } from '../lib/folderLook';
import {
  createFilePreviews,
  drawsAsPage,
  drawsAsVideo,
  type FilePreview,
} from '../lib/filePreview'; /* gorunum:v1-preview */
import StarButton from './StarButton.vue';
import ThumbTile from './ThumbTile.vue';
import FolderMosaic from './FolderMosaic.vue';
import { applyDragGhost } from '../lib/dragGhost';
import {
  groupByDate,
  groupingActive,
} from '../lib/dateGroups'; /* gruplama */
import { useSortStore, type ListingOrder } from '../lib/sortOrder'; /* gruplama */
import { contentDir } from '../lib/direction';

/** Folder appearance (GitHub #157): the custom properties a folder tile's host takes. */
const lookOf = useLookVars();

const props = withDefaults(defineProps<{
  files: FileNode[];
  selected: Set<string>;
  clipped?: Set<string>;
  showParentPath?: boolean;
  locale: LocaleCode;
  loading?: boolean;
  /** Authenticated thumb resolver (useThumbs.src) — same contract as
   *  GridView: raw `thumb_url` is root-relative and unauthenticated, so
   *  embedded hosts NEED this. null = icon fallback. */
  thumbSrc?: (n: FileNode) => string | null;
  /**
   * Starring on a card. Same contract as ListView: the id set the explorer
   * keeps, plus the API wiring StarButton needs. Absent apiBase → no star is
   * rendered at all, exactly as in the list.
   *
   * ⚠ Not list-only. The Starred VIEW shipped before starring was reachable
   * from anywhere but the list, so a user in grid view — the mode the panel's
   * own screenshots show — had a view they could not fill.
   */
  starredIds?: Set<number>;
  /**
   * Offer the star affordance at all. Follows the Starred view: when the panel
   * leaves that view out — a shared app token has no single person behind it,
   * so "your starred files" is one list shown to strangers — offering to star
   * something is offering to write into that same shared list. Owner's call,
   * 2026-09-05, verbatim (translated from Turkish): "if the starred place is
   * not visible, then star/unstar should not be visible either".
   */
  starEnabled?: boolean;
  apiBase?: string;
  authHeaders?: () => Record<string, string> | Promise<Record<string, string>>;
  authCredentials?: RequestCredentials;
  /** gorunum:v1-preview — inside an E2E-encrypted folder every body is
   *  ciphertext, so the text preview stays off. Same prop, same meaning and
   *  same default as GridView's. */
  e2eActive?: boolean;
  /**
   * gruplama — where these rows got their order, the same prop the list and
   * the grid take (`lib/sortOrder.ListingOrder`). Read for one thing only: a
   * date heading over the server's RANKED answer would be a claim about an
   * order the tiles are not in. Omitted = an ordinary folder listing.
   */
  order?: ListingOrder;
  /**
   * issue #26 — draw the checkbox on each card, the one click that selects.
   * Default on. Same prop, same meaning as GridView's.
   */
  selectable?: boolean;
}>(), {
  // ⚠ Not left to `undefined`: Vue casts an absent boolean prop to false, and
  // the listing would lose its checkboxes wherever the host said nothing.
  selectable: true,
});

const emit = defineEmits<{
  (e: 'click-card', node: FileNode, mod: ClickMod): void;
  (e: 'dbl-card', node: FileNode): void;
  (e: 'context-card', node: FileNode, ev: MouseEvent): void;
  (e: 'item-drag-start', node: FileNode, ev: DragEvent): void;
  (e: 'item-drop-into', target: FileNode, ev: DragEvent): void;
  (e: 'star-change', node: FileNode, value: boolean): void;
}>();

// parentDirName: the folder a row sits in, one rule for every view (useLocale).
const { t, formatSize, nodeDisplayName, parentDirName, formatDate, formatMonthYear, zonedYearMonth, toDate } =
  useLocale(() => props.locale);

/* App plugins — an app's hold on a row (docs/APP-PLUGINS-API.md → "File
   locks"). The listing already caps `perm` at viewer, so the write verbs are
   gone without this; the badge is what stops that reading as a bug. ⚠ One
   source of words for every view and the details panel (lib/appLock). */
function lockTitleOf(n: FileNode): string {
  return lockWords(lockOf(n), { t, formatDate, locale: props.locale });
}

/* issue #34 — a symlink the server will not follow. Same shape as the lock
   badge above and for the same reason: the words live in ONE module
   (lib/symlink), so the row, the details panel and the toast that explains a
   refused open cannot drift apart. `null` for every ordinary row — a link
   whose target is inside the root was already followed and arrives as that
   target, so it is not one of these. */
function linkOf(n: FileNode) {
  return linkWordsFor(n, { t });
}

/* issue #104 - an entry the storage could not answer for: "!" with the
   sentence and the storage's own answer, from the one module (lib/unavailable)
   the details panel and the refused-open toast read too. */
function unavailableOf(n: FileNode) {
  return unavailableWordsFor(n, { t });
}
/** Why the file has no thumbnail, when the reason is its own (lib/thumbNote,
 *  the same rule in the list, the grid and the gallery). */
function thumbNoteOf(n: FileNode) {
  return thumbNoteWords(n, { t });
}


/* gruplama — this pane's sort, by injection, so the gallery cannot disagree
 * with the list beside it about whether a date heading is honest right now. */
const sort = useSortStore();

/**
 * gruplama — THE DATE HEADINGS, from the one module that owns the ladder
 * (`lib/dateGroups`), read identically by ListView and GridView.
 *
 * ⚠ The gallery has no Folders / Files sections to collide with, so nothing
 * here replaces anything: folders keep a run of their own at the top — with no
 * heading, because the gallery has never named one — and each day of files
 * gets its label. Any sort key but `modified` draws nothing at all, exactly as
 * before this existed.
 *
 * ⚠ The tiles are handed to us ALREADY sorted (`FilePane.displayFiles` runs
 * the pane's comparator, folders first, then the key), which is why this
 * groups `props.files` in place rather than re-sorting: a second sort here is
 * a second opinion about the order, and the grid learned that lesson once.
 */
const grouped = computed(() =>
  groupByDate(props.files, {
    active: groupingActive(sort.key.value, props.order),
    dateOf: (n) => toDate(n.last_modified),
    aside: (n) => (n.type === 'dir' ? { id: 'dirs' } : null),
    labels: { t, formatMonthYear, zonedYearMonth },
  }),
);

/** Some folder here has files to show: every folder is then drawn large
 *  (FolderMosaic), so the tiles keep one look. Folder previews off: none. */
const folderPreviews = computed(() => props.files.some((n) => n.type === 'dir' && (n.preview?.length ?? 0) > 0));

function thumbOf(n: FileNode): string | null {
  return props.thumbSrc ? props.thumbSrc(n) : (n.thumb_url ?? null);
}

/* gorunum:v1-preview — the SAME preview the grid card draws, from the same
 * module and with the same bounds. Not a gallery variant: a text file in a
 * gallery is the identical hole (the backend's generic extension-card), and
 * "open it on the desktop, leave the embeds on the old behaviour" is how one
 * product becomes two. Only the type scale differs, and that is CSS. */
const previews = createFilePreviews({
  apiBase: props.apiBase,
  authHeaders: props.authHeaders ? () => props.authHeaders!() : undefined,
  credentials: props.authCredentials,
  disabled: () => props.e2eActive === true,
});
onBeforeUnmount(() => previews.dispose());

function previewKind(n: FileNode) {
  return previews.kindFor(n);
}

/** At most one element — a typed local for the template, no `!` per loop. */
function previewFor(n: FileNode): FilePreview[] {
  const p = previews.get(n);
  return p ? [p] : [];
}

function bindPreview(el: unknown, n: FileNode) {
  previews.bind(el instanceof Element ? el : null, n);
}

/** A card carries a star when the host wired the API and the node is a file
 *  with a server id — the same rule the list row uses. */
function canStar(n: FileNode): boolean {
  if (props.starEnabled === false) return false;
  return props.apiBase !== undefined && typeof n.id === 'number' && n.type === 'file';
}

function isSelected(n: FileNode): boolean {
  return props.selected.has(n.path);
}

/**
 * issue #26 — the card's checkbox is the one click that selects (a click
 * anywhere else on the card opens it), routed exactly like the list row's:
 * one `click-card` emit marked `check`, one `useSelection.click`.
 */
function onCheckClick(n: FileNode, ev: MouseEvent) {
  emit('click-card', n, checkMod(ev));
}

function onClick(n: FileNode, ev: MouseEvent) {
  emit('click-card', n, clickMod(ev, touch.isTap(ev)));
}

function onDbl(n: FileNode) {
  emit('dbl-card', n);
}

function onCtx(n: FileNode, ev: MouseEvent) {
  ev.preventDefault();
  ev.stopPropagation();
  emit('context-card', n, ev);
}

function onItemDragStart(n: FileNode, ev: DragEvent) {
  applyDragGhost(
    ev,
    nodeDisplayName(n),
    props.selected.has(n.path) ? props.selected.size : 1,
  );
  emit('item-drag-start', n, ev);
}

// Drop-target highlight and #230's countdown to opening, the one copy the
// three views share (composables/useFolderDropTarget).
const drop = useFolderDropTarget((n, ev) => emit('item-drop-into', n, ev));
const dropTargetPath = drop.dropTargetPath;

/* Long press → the card's menu; a tap is reported as a tap (issue #26). */
const touch = useRowTouch<FileNode>(
  (n, at) =>
    emit('context-card', n, { ...at, preventDefault: () => {}, stopPropagation: () => {} } as unknown as MouseEvent),
  {
    // A finger lifted on the item, off its controls, opens at touchend — see useRowTouch.
    onTap: (n) => emit('click-card', n, { ctrl: false, shift: false, touch: true }),
  },
);

/**
 * zaman:z1 — routed through useLocale.formatDate, the package's one date
 * formatter. It was a bare `toLocaleString()`, i.e. the BROWSER's locale and
 * the BROWSER's zone: the same file's timestamp came out in a different
 * language here than in the list two clicks away, and in a different clock
 * than the viewer had chosen. Neither of those is a gallery decision.
 */
function displayDate(ms: number | undefined): string {
  return formatDate(ms, { time: true });
}

// Hover meta line: size for files, entry count (when known) for dirs.
function metaFor(n: FileNode): string {
  const date = displayDate(n.last_modified);
  const size = n.type === 'dir' ? '' : formatSize(n.size);
  return [size, date].filter((s) => !!s).join(' · ');
}

// ── windowed rendering ────────────────────────────────────────────────
//
// Same contract as GridView's (see its comment): past VIRTUAL_MIN_ITEMS the
// gallery draws only the visual rows near the viewport. A visual row is what
// `.fe-gal`'s auto-fill would make of the tiles — up to `cols` cards, or a
// date heading alone — and each rendered unit keeps its place with explicit
// grid-row/grid-column while two spacers hold the scroll height.

type GalUnit =
  | { kind: 'heading'; key: string; label: string }
  | { kind: 'card'; key: string; n: FileNode };

type PlacedUnit = GalUnit & { pos?: { gridRow: number; gridColumn: number | string } };

interface GalRow {
  key: string;
  heading: boolean;
  units: PlacedUnit[];
}

const galUnits = computed<GalUnit[]>(() => {
  const out: GalUnit[] = [];
  for (const n of props.files) {
    const h = grouped.value.headingBefore(n);
    if (h) out.push({ kind: 'heading', key: `h:${n.path}`, label: h });
    out.push({ kind: 'card', key: `c:${n.path}`, n });
  }
  return out;
});

const galEl = ref<HTMLElement | null>(null);
const scrollEl = ref<HTMLElement | null>(null);
const colCount = ref(1);
const gapPx = ref(12);
const trackPx = ref(190);
const measured = ref(false);
let galRO: ResizeObserver | null = null;

/** Resolved tracks, same reasoning as GridView.measureGrid: count what the
 *  stylesheet's auto-fill produced rather than recomputing the formula, so
 *  the .fe--narrow / .fe--density-compact variants cannot drift from it. */
function measureGal() {
  const el = galEl.value;
  if (!el) return;
  const cs = getComputedStyle(el);
  const tracks = (cs.gridTemplateColumns || '').trim().split(/\s+/).filter(Boolean);
  const gap = parseFloat(cs.columnGap) || parseFloat(cs.gap) || 12;
  gapPx.value = gap;
  if (tracks.length > 0 && tracks[0] !== 'none') {
    colCount.value = tracks.length;
    const padX = (parseFloat(cs.paddingLeft) || 0) + (parseFloat(cs.paddingRight) || 0);
    trackPx.value = Math.max(84, (el.clientWidth - padX - gap * (tracks.length - 1)) / tracks.length);
  } else {
    colCount.value = Math.max(1, Math.floor((el.clientWidth - gap * 2 + gap) / (190 + gap)));
    trackPx.value = 190;
  }
  measured.value = true;
}

watch(
  galEl,
  (el) => {
    galRO?.disconnect();
    galRO = null;
    scrollEl.value = findScrollParent(el);
    if (el && typeof ResizeObserver !== 'undefined') {
      galRO = new ResizeObserver(() => {
        measureGal();
        vw.refresh();
      });
      galRO.observe(el);
    }
    measureGal();
  },
  { flush: 'post' },
);

onBeforeUnmount(() => {
  galRO?.disconnect();
  galRO = null;
});

const virtual = computed(() => galUnits.value.length >= VIRTUAL_MIN_ITEMS);

const rows = computed<GalRow[]>(() => {
  const usePos = virtual.value && measured.value;
  const cols = Math.max(1, colCount.value);
  const out: GalRow[] = [];
  let cards: PlacedUnit[] = [];
  const flush = () => {
    if (!cards.length) return;
    const r = out.length + 1;
    if (usePos) cards.forEach((u, i) => { u.pos = { gridRow: r, gridColumn: i + 1 }; });
    out.push({ key: `r${out.length}`, heading: false, units: cards });
    cards = [];
  };
  for (const it of galUnits.value) {
    if (it.kind === 'heading') {
      flush();
      const r = out.length + 1;
      const u: PlacedUnit = { ...it };
      if (usePos) u.pos = { gridRow: r, gridColumn: '1 / -1' };
      out.push({ key: `h${out.length}`, heading: true, units: [u] });
    } else {
      cards.push({ ...it });
      if (cards.length >= cols) flush();
    }
  }
  flush();
  return out;
});

/** A tile is its square thumb plus the name line (and the hover meta the
 *  tile reserves); the estimate reads the measured track so it is close
 *  before the first ResizeObserver pass lands. */
function unitEstimate(u: PlacedUnit): number {
  if (u.kind === 'heading') return 34;
  return trackPx.value + 64;
}

const vw = useVirtualWindow({
  scroll: scrollEl,
  count: () => rows.value.length,
  keyOf: (i) => rows.value[i]?.key ?? String(i),
  estimate: (i) => {
    const row = rows.value[i];
    if (!row) return trackPx.value + 64;
    if (row.heading) return vw.heights.get(row.units[0].key) ?? 34;
    let h = 0;
    for (const u of row.units) {
      const uh = vw.heights.get(u.key) ?? unitEstimate(u);
      if (uh > h) h = uh;
    }
    return h || trackPx.value + 64;
  },
});

const shownUnits = computed<PlacedUnit[]>(() => {
  if (!virtual.value) return rows.value.flatMap((r) => r.units);
  if (!measured.value) return [];
  const { start, end } = vw.range.value;
  return rows.value.slice(start, end).flatMap((r) => r.units);
});

const padBottomPx = computed(() =>
  virtual.value ? Math.max(0, vw.padBottom.value - gapPx.value) : 0,
);
const padTopPx = computed(() => (virtual.value ? vw.padTop.value : 0));
const lastRowIndex = computed(() => rows.value.length + 1);
</script>

<template>
  <div
    ref="galEl"
    class="fe-gal"
    :class="{ 'is-loading': loading, 'has-selection': selectable && selected.size > 0 }"
    role="listbox"
    aria-multiselectable="true"
    :aria-label="t('gallery.aria')"
    :aria-busy="loading ? 'true' : undefined"
  >
    <div
      v-if="virtual && padTopPx > 0"
      class="fe-gal__vspacer"
      role="presentation"
      aria-hidden="true"
      :style="{ gridRow: 1, gridColumn: '1 / -1', height: padTopPx + 'px' }"
    ></div>
    <template v-for="u in shownUnits" :key="u.key">
    <!-- gruplama — the date label: a grid item spanning every column, so the
         tiles keep flowing under it. The cards keep `role="option"`; the
         heading is aria-hidden and the day it names is already in each
         card's own hover text. -->
    <p v-if="u.kind === 'heading'" class="fe-gal__heading" aria-hidden="true" :style="u.pos" :ref="(el) => vw.bind(el, u.key)">{{ u.label }}</p>
    <div
      v-else
      :ref="(el) => vw.bind(el, u.key)"
      :style="u.pos"
      class="fe-gal__card"
      :class="{
        'is-selected': isSelected(u.n),
        'is-dir': u.n.type === 'dir',
        'is-trash': u.n.trashed,
        'is-clipped': clipped?.has(u.n.path),
        'is-droptarget': dropTargetPath === u.n.path,
        'is-springing': drop.springing(u.n) /* #230 */,
      }"
      tabindex="0"
      role="option"
      :aria-selected="isSelected(u.n) ? 'true' : 'false'"
      :aria-label="nodeDisplayName(u.n)"
      :data-fe-path="u.n.path /* wiring:d1 - middle-click new-tab delegation */"
      draggable="true"
      @click="onClick(u.n, $event)"
      @dblclick="onDbl(u.n)"
      @contextmenu="onCtx(u.n, $event)"
      @dragstart="onItemDragStart(u.n, $event)"
      @dragover="drop.onDragOver(u.n, $event)"
      @dragleave="drop.onDragLeave(u.n)"
      @drop="drop.onDrop(u.n, $event)"
      @touchstart.passive="touch.onTouchStart(u.n, $event)"
      @touchend="touch.onTouchEnd"
      @touchmove.passive="touch.onTouchMove"
    >
      <div class="fe-gal__thumb" :ref="(el) => bindPreview(el, u.n)">
        <!-- gorunum:v1-preview — a text-readable file shows its own first
             lines; it never reaches the <img> branch, so no generic
             placeholder thumbnail is fetched for it either. -->
        <template v-if="previewKind(u.n)">
          <!-- ⚠ Interpolated, never v-html: this is somebody's file content. -->
          <div
            v-for="p in previewFor(u.n)"
            :key="'fprev'"
            class="fe-fprev"
            :dir="contentDir(p.kind)"
            :class="'fe-fprev--' + p.kind"
            :style="p.kind === 'table' ? { '--fprev-cols': String(p.cols) } : undefined"
            aria-hidden="true"
          >
            <!-- One grid, cells emitted flat: <template> makes no DOM, so a
                 short row's padding cells keep every column aligned. -->
            <template v-if="p.kind === 'table'">
              <template v-for="(row, ri) in p.rows" :key="ri">
                <span
                  v-for="(cell, ci) in row"
                  :key="ci"
                  class="fe-fprev__cell"
                  :class="{ 'is-head': ri === 0 }"
                >{{ cell }}</span>
              </template>
            </template>
            <template v-else>
              <div v-for="(ln, li) in p.lines" :key="li" class="fe-fprev__line"><span
                v-if="ln.tint"
                class="fe-fprev__tint"
              >{{ ln.indent }}{{ ln.tint }}</span>{{ ln.text }}</div>
            </template>
          </div>
          <!-- eslint-disable-next-line vue/no-v-html — static markup from lib/fileIcons -->
          <span
            v-if="previewFor(u.n).length === 0"
            class="fe-gal__icon fe-gal__icon--svg"
            :style="lookOf(u.n)" v-html="fileIconTile(u.n)"
          ></span>
        </template>
        <!-- ⚠⚠ Through ThumbTile, as in GridView: read in this template, each
             thumbnail that arrived re-rendered every tile of the folder. The
             tile draws the <img> (draggable="false", same reason as GridView)
             and the play badge over a video frame; its slot until then. -->
        <!-- Folder previews (0.50): the files that came into a folder last,
             fanned out as prints in front of the folder drawn large
             (FolderMosaic, the gallery's shape); once any folder here has
             files to show, every folder is drawn so, an empty one empty. -->
        <FolderMosaic
          v-else-if="u.n.type === 'dir' && folderPreviews && !isEncryptedFolder(u.n)"
          shape="fan"
          :node="u.n"
          :src-of="thumbOf"
        />
        <ThumbTile
          v-else
          :node="u.n"
          :src-of="thumbOf"
          :video-badge="drawsAsVideo(u.n)"
          :note="thumbNoteOf(u.n)"
          :alt="u.n.basename"
          :class="{ 'fe-thumb--page': drawsAsPage(u.n) /* gorunum:v1-preview — crop a page from its TOP */ }"
        >
          <!-- ikon:emoji — see GridView: the folder shape survives, the padlock
               is cut out of it, and the name the 🔒 never had is on the span. -->
          <!-- eslint-disable-next-line vue/no-v-html — static markup from lib/fileIcons -->
          <span
            v-if="isEncryptedFolder(u.n)"
            class="fe-gal__icon fe-gal__icon--svg"
            role="img"
            :aria-label="t('e2e.badge')"
            :style="lookOf(u.n)" v-html="encryptedFolderTile(u.n)"
          ></span>
          <!-- eslint-disable-next-line vue/no-v-html — static markup from lib/fileIcons -->
          <span v-else class="fe-gal__icon fe-gal__icon--svg" :style="lookOf(u.n)" v-html="fileIconTile(u.n)"></span>
        </ThumbTile>
        <!-- Same star chip as the grid, same component, same rule: painted
             when starred, on hover/focus otherwise. It sits above .fe-gal__meta
             (which is aria-hidden and covers the tile's foot on hover). -->
        <!-- issue #26 — the card's checkbox, the one click that selects: the
             corner opposite the star, on the same reveal rule plus "anything
             is selected" (styles/base.css .fe-item-check). -->
        <span
          v-if="selectable"
          class="fe-item-check fe-gal__check"
          data-fe-control
          @click.stop="onCheckClick(u.n, $event)"
          @dblclick.stop
        >
          <ItemCheck :on="isSelected(u.n)" :label="nodeDisplayName(u.n)" />
        </span>
        <div v-if="canStar(u.n)" class="fe-gal__star" @click.stop @dblclick.stop>
          <StarButton
            :starred="!!starredIds?.has(u.n.id!)"
            :node-id="u.n.id!"
            :api-base="apiBase"
            :auth-headers="authHeaders"
            :auth-credentials="authCredentials"
            :locale="locale"
            compact
            card
            @change="(val: boolean) => emit('star-change', u.n, val)"
          />
        </div>
        <div class="fe-gal__meta" aria-hidden="true">
          <span v-if="metaFor(u.n)" class="fe-gal__meta-line">{{ metaFor(u.n) }}</span>
          <span
            v-if="showParentPath && parentDirName(u.n)"
            class="fe-gal__meta-line fe-gal__meta-line--path"
            :title="parentDirName(u.n)"
          ><bdi>{{ parentDirName(u.n) }}</bdi></span>
        </div>
      </div>
      <div class="fe-gal__label" :title="nodeDisplayName(u.n)">
        <bdi>{{ nodeDisplayName(u.n) }}</bdi>
      </div>
      <!-- issue #34 — a symlink the server will not follow. Its own line: a
           gallery card has no caption row to hang it off, and a badge that
           only appeared in two of the three views is how the same fix reaches
           some people and not others. -->
      <div v-if="linkOf(u.n)" class="fe-gal__meta-line">
        <span
        class="fe-symlink"
        :class="'fe-symlink--' + linkOf(u.n)!.state"
        role="img"
        :title="linkOf(u.n)!.why"
        :aria-label="linkOf(u.n)!.why"
        data-testid="symlink-badge"
        :data-link-state="linkOf(u.n)!.state"
        ><span class="fe-symlink__glyph" aria-hidden="true">&#128279;</span>{{ linkOf(u.n)!.badge }}</span>
      </div>
      <!-- issue #104 - an entry the storage could not answer for. -->
      <div v-if="unavailableOf(u.n)" class="fe-gal__meta-line">
        <span
        class="fe-unavailable"
        role="img"
        :title="unavailableOf(u.n)!.full"
        :aria-label="unavailableOf(u.n)!.full"
        data-testid="unavailable-badge"
        >{{ unavailableOf(u.n)!.badge }}</span>
      </div>
      <div v-if="lockTitleOf(u.n)" class="fe-gal__meta-line">
        <span
        v-if="lockTitleOf(u.n)"
        class="fe-applock"
        role="img"
        :title="lockTitleOf(u.n)"
        :aria-label="lockTitleOf(u.n)"
        data-testid="lock-badge"
            ><span class="fe-applock__glyph" aria-hidden="true">&#128274;</span>{{ t('applock.badge') }}</span>
      </div>
    </div>
    </template>
    <div
      v-if="virtual && padBottomPx > 0"
      class="fe-gal__vspacer"
      role="presentation"
      aria-hidden="true"
      :style="{ gridRow: lastRowIndex, gridColumn: '1 / -1', height: padBottomPx + 'px' }"
    ></div>
    <div v-if="!loading && files.length === 0" class="fe-gal__empty">
      {{ t('empty.folder') }}
    </div>
  </div>
</template>
