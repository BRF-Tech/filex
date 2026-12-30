<script setup lang="ts">
/**
 * FilePane — pane:p1 THE pane. One component, rendered once per half of the
 * window.
 *
 * ⚠⚠ WHY THIS FILE EXISTS, and why adding the missing controls to the old
 * `SecondaryPane` would have been the wrong fix for the second time.
 *
 * The split view used to be two IMPLEMENTATIONS of a pane: `.fe__primary`
 * inside `FileExplorer.vue` on the left, `SecondaryPane.vue` on the right.
 * They shared the three view components and nothing else, so every control
 * that hangs off a listing had to be written twice or it existed only on the
 * left. It was written twice exactly once — the right-click menu, in July
 * 2026, after the owner reported the two halves offering different actions —
 * and the underlying shape was left alone. Two months later the right half was
 * missing six more things: the breadcrumb was a private 28-line computed
 * instead of `Breadcrumb.vue`, and there was no filter row, no view switcher,
 * no sort control, no per-folder column menu and no selection bar at all.
 *
 * So the rule this file enforces is not "keep them in sync". It is that there
 * is only one of them:
 *
 *     a feature added to a pane cannot miss the other pane,
 *     because there is only one pane.
 *
 * ⚠ THE THREE DIFFERENCES THAT ARE REAL. Everything else is identical by
 * construction:
 *
 *   1. **Which pane has the keyboard** — `focused`, drawn as the accent line
 *      (`.fe-pane--focus`). It is the only signal of where a shortcut lands,
 *      so it is a prop and never an internal guess.
 *   2. **Where the listing came from** — the main pane's rows are produced by
 *      the explorer's own loader, which also serves search, the trash, the
 *      panel's virtual views and encrypted folders; the split pane asks the
 *      backend for one folder. Expressed as `selfDriven`: false = the host
 *      hands over `rows` / `loading` / `error`, true = this pane runs
 *      `loadFolder()` below. Nothing else in the component branches on it.
 *   3. **Whether it can be closed** — `closable`. A window always has a main
 *      pane; the second one is the one you opened.
 *
 * ⚠ WHAT STAYS WITH THE HOST, and why none of it is pane state: the API
 * client, the clipboard, the context menu and `dispatchItemAction`, uploads,
 * quick look, the inspector, the onboarding tour's targets and the tab strip.
 * Those are properties of the WINDOW — there is one clipboard and one context
 * menu no matter how many panes are open — so a pane that owned any of them
 * would be a second window.
 *
 * ⚠ Selection is HOST-HELD and passed in, which is not a compromise: the
 * explorer routes cut/copy/paste, the inspector, the toolbar's count and every
 * keyboard shortcut through "the active pane's selection", so it needs to hold
 * both. It holds two instances of ONE composable (`useSelection`), which is
 * the same single-definition rule one level up. Same for the filters
 * (`lib/fileFilters`) and the sort (`lib/sortOrder`).
 *
 * ⚠⚠ THE SORT IS PER PANE and this component is what makes it so. It creates
 * its own `SortStore` and `provide()`s it, so the filter row's sort control
 * and the list view's column headers inside THIS pane drive THIS pane's order
 * — measured 2026-09-13: with the old module-level singleton, choosing
 * "Size ↓" in the right pane silently re-ordered the left one. The main pane
 * keeps the default store, because the explorer's per-folder view memory reads
 * and writes exactly that state.
 *
 * Unscoped styles (`fe-pane*`, and the `fe__primary` / `fe-subhead` / `fe__body`
 * classes the layout already owns) — webcomponent data-v rule.
 */
import { computed, inject, onBeforeUnmount, onMounted, provide, ref, watch } from 'vue';
import { E2E_NAME_VIEW } from '../composables/useE2eNames';
import { E2E_LOCK } from '../composables/useE2eLock';
import E2eLockScreen from './E2eLockScreen.vue';

import type { FileApi } from '../composables/useFileApi';
import type { ClickMod } from '../composables/useRowTouch';
import type { ContextAction } from './ContextMenu.vue';
import type { FileNode, ViewMode } from '../types/FileNode';
import type { LocaleCode, ThemeMode } from '../types/ExplorerConfig';
import { useLocale } from '../composables/useLocale';
import {
  filterListing,
  injectTrashRow,
  hydrateTrashRow,
  isVirtualViewPath,
} from '../lib/listing';
import { iconFamilyFor } from '../lib/fileIcons';
import { applyFilters, filtersActive, nameNeedle, type DriveFilters } from '../lib/fileFilters';
import { useServerNameFilter } from '../lib/nameFilter';
import {
  SORT_STORE_KEY,
  createSortStore,
  useSortStore,
  type ListingOrder,
  type SortStore,
} from '../lib/sortOrder';
import { hasInternalDrag, internalDragItems, internalDragOrigin, isExternalFileDrag } from '../lib/dragOut';
import Breadcrumb from './Breadcrumb.vue';
import FilterBar from './FilterBar.vue';
import ViewSwitcher from './ViewSwitcher.vue';
import ListView from './ListView.vue';
import GridView from './GridView.vue';
import GalleryView from './GalleryView.vue';
import FolderPeek from './FolderPeek.vue';
import { useFolderPeek } from '../composables/useFolderPeek';
import {
  SPRING_LOAD,
  beginSpringDrag,
  createSpringTimer,
  crumbKey,
  endSpringDrag,
  isBeingDragged,
  springDelayOf,
  springSettingOf,
  type SpringLoadHandle,
} from '../composables/useSpringLoad';
import { currentPrefs } from '../lib/prefs';
import { visibleName } from '../lib/nameRule';
import { rowKeyOf } from '../lib/rowKey'; /* GitHub #198 - which row, where a path repeats (the Trash) */

/** The same literals the view components hardcode for the internal DnD
 *  channel; `-src` carries the ORIGIN DIRECTORY so the host can move across
 *  panes and undo it afterwards. */
const FE_DND_MIME = 'application/x-brf-files';
const FE_DND_SRC_MIME = 'application/x-brf-files-src';

export type PaneId = 'main' | 'split';

const props = withDefaults(
  defineProps<{
    /** Which half this is. Also the `data-pane` hook every measurement uses. */
    paneId: PaneId;
    api: FileApi;
    locale: LocaleCode;
    /** Resolved theme — forwarded to the children whose popovers are teleported
     *  out of `.fe`, where the token scope no longer reaches them. */
    theme?: ThemeMode;
    /** This pane owns the keyboard. The accent line, and nothing else. */
    focused?: boolean;
    /** Offer the × (the split pane). */
    closable?: boolean;

    // ── addressing ────────────────────────────────────────────────────
    /** The pane's location, in the host's user-path form. With
     *  `selfDriven` it is the OPENING location and this pane moves on from
     *  there; otherwise it is the address, full stop. */
    path: string;
    /** true → this pane fetches its own folder (see difference 2 above). */
    selfDriven?: boolean;
    /** user path → wire `<adapter>://<rel>`. */
    qualify: (p: string) => string;
    /** wire → user path (multi-storage aware). */
    toUser: (wire: string) => string;
    /** rootFloor clamp — keeps the pane inside the confine. */
    clamp: (p: string) => string;
    /** Override for the storage crumb's label. ⚠ Optional, and normally
     *  omitted: the pane derives it from its OWN wire path (`paneAdapter`), so
     *  two panes sitting in two different storages each name their own. The
     *  old right-hand pane was handed the window's label and printed "/" for a
     *  folder called `thumbfix` — measured 2026-09-13, and the exact shape of
     *  bug a second implementation produces. */
    rootLabel?: string;
    /** The confine in WIRE form, for `Breadcrumb`'s own floor handling. */
    rootPath?: string;
    /** rootFloor in user-path form ('' when unconfined). */
    floor?: string;
    /** Multi-storage mode: '' is the virtual drives root (no fetch). */
    multiRoot?: boolean;
    /** Synthesized storage rows for the virtual drives root. */
    virtualRows?: () => FileNode[];
    /** Mirror the virtual `.trash` row at a storage root. Defaults on. */
    trashVisible?: boolean;
    /** The navigation panel is already offering Trash, so no pane draws the
     *  virtual row. Passed down rather than worked out here: the panel is a
     *  sibling of BOTH panes, and a pane that guessed would list a row the
     *  other one does not. */
    navOffersTrash?: boolean;

    // ── the rows, when the host drives them ───────────────────────────
    rows?: FileNode[];
    loading?: boolean;
    error?: string;
    /** Where these rows got their order (`lib/sortOrder`). A ranked answer
     *  keeps the server's order and closes every sort control over it. */
    order?: ListingOrder;

    // ── chrome ────────────────────────────────────────────────────────
    viewMode: ViewMode;
    viewModes?: ViewMode[];
    /** Draw the address row. Off for a host that supplies its own heading. */
    showCrumbs?: boolean;
    /** Draw the filter row (and with it the sort control). */
    showFilterBar?: boolean;
    /**
     * surucu:d1-scope — `find` reduces the filter row to its name box (see
     * `FilterBar`'s own note). The host asks for it where the BODY is not a
     * listing of files at all — Home. It is NOT asked for at the multi-storage
     * root: a pane knows perfectly well when it is showing the drive list
     * (`atVirtualRoot`), and making the host say so for the main pane would
     * leave the split pane's own drive list with four chips that narrow nothing.
     */
    filterMode?: 'full' | 'find';
    /** What the name box says it narrows, already translated. Ignored at the
     *  drive root, which names itself. */
    findLabel?: string;
    /** Draw the view switcher in the address row. */
    showViewSwitcher?: boolean;
    /** Override for what the last crumb's "Subfolders" chevron lists. ⚠
     *  Optional, and normally omitted: the pane already HOLDS the folder's
     *  listing, so it answers "what is inside this folder" from its own rows.
     *  Passing it from the host is how only one pane ended up with the
     *  chevron. */
    crumbSubfolders?: { label: string; adapterPath: string }[];
    /** Per-folder memory key, for the column menu's two folder rows. */
    folderKey?: string;
    /** Print each row's parent folder (a search, a cross-folder view). */
    showParentPath?: boolean;
    /** These rows are the Trash (ListView `trash`: deleted-on, deleted-from, time left). */
    trash?: boolean;
    /** Paths that were cut — dimmed, and never dragged. */
    clipped?: Set<string>;
    /** A second narrowing composed AFTER this pane's own filter row (the
     *  advanced-search dialog's). Null when there is none. */
    extraFilters?: DriveFilters | null;
    /** The server already applied `extraFilters` to these rows (a search it
     *  ran with the narrowing as parameters, task #207): the pane counts them
     *  as on - the empty state, "Clear" - but does not narrow again. */
    extraFiltersOnServer?: boolean;
    canWrite?: boolean;
    canPaste?: boolean;
    /**
     * #230 - files dragged in from the operating system land in THIS pane's
     * folder: the explorer's own pane (main). Only then may such a drag open
     * a folder of this pane on the way (useSpringLoad). The explorer uploads a
     * drop of files into the folder on its screen, following that folder's
     * encryption (FileExplorer `uploadDrop`), and the split pane is a second
     * view, not that folder: a folder opened there would not be where the
     * files went. Rows dragged inside filex open folders in either pane.
     */
    receivesUploads?: boolean;

    // ── the listing's own state, held by the host ─────────────────────
    selected: Set<string>;
    filters: DriveFilters;

    // ── forwarded to the view components ──────────────────────────────
    thumbSrc?: (n: FileNode) => string | null;
    /** What a swiped row uncovers on a phone's list (ListView). */
    swipeActions?: (n: FileNode) => ContextAction[];
    /** Folder previews are on (capabilities `folder_previews`): the peek on
     *  a resting pointer. Absent: on. The cards follow the listing, which
     *  sends no `preview` while they are off. */
    folderPreviews?: boolean;
    keepBadgeFor?: (n: FileNode) => 'kept' | 'syncing' | 'cloud' | 'partial' | 'waiting' | null;
    starredIds?: Set<number>;
    /** Stars the person just toggled (id -> starred), until the next answer
     *  says it itself. The pane's own rows carry `starred` (task #207). */
    starOverrides?: Map<number, boolean>;
    starEnabled?: boolean;
    apiBase?: string;
    authHeaders?: () => Record<string, string> | Promise<Record<string, string>>;
    authCredentials?: RequestCredentials;
    /** No reading file bytes for a card preview inside an encrypted folder. */
    e2eActive?: boolean;

    /** The host is drawing the body itself (Home, a dead deep link, the
     *  encrypted lock screen) — those are WINDOW states with no listing
     *  behind them, so the pane's own state chain must not also run. */
    bodyOverride?: boolean;

    /** Mouse open gesture — 'double' (single selects, double opens) or
     *  'single' (first click opens). Touch always opens on tap; the checkbox
     *  always selects. See onViewClick. */
    openTrigger?: 'single' | 'double';
  }>(),
  {
    showCrumbs: true,
    showFilterBar: true,
    showViewSwitcher: true,
    trashVisible: true,
    openTrigger: 'double',
  },
);

const emit = defineEmits<{
  /** This pane was touched — it now owns the keyboard. */
  (e: 'activate'): void;
  (e: 'close'): void;
  /** The pane's location changed (self-driven) or was asked to change. */
  (e: 'navigate', path: string): void;
  /** A row was double-clicked / activated. */
  (e: 'open', node: FileNode): void;
  /** The virtual `.trash` row was opened — the trash view carries the restore
   *  actions and belongs to the main pane, so the host decides. */
  (e: 'open-trash'): void;
  (e: 'click-row', node: FileNode, mod: { ctrl: boolean; shift: boolean }): void;
  /** Right-click. `null` = empty space (nothing selected → "Paste" only). */
  (e: 'context', node: FileNode | null, ev: MouseEvent): void;
  (e: 'clear-selection'): void;
  (e: 'swipe-action', node: FileNode, key: string): void;
  (e: 'display-order', nodes: FileNode[]): void;
  (e: 'item-drag-start', node: FileNode, ev: DragEvent): void;
  (e: 'item-drop-into', target: FileNode, ev: DragEvent): void;
  /** A drop on the pane background / a crumb: the host owns move-vs-copy. */
  (e: 'transfer', p: { sources: string[]; targetWire: string; originWire?: string }): void;
  (e: 'update:viewMode', v: ViewMode): void;
  (e: 'update:filters', v: DriveFilters): void;
  (e: 'crumb-context', payload: { x: number; y: number; adapterPath: string; label: string }): void;
  (e: 'copy-path', adapterPath: string): void;
  (e: 'crumb-drop', adapterPath: string, ev: DragEvent): void;
  (e: 'new-folder'): void;
  (e: 'upload'): void;
  (e: 'paste'): void;
  (e: 'select-all'): void;
  (e: 'clear-filters'): void;
  (e: 'star-change', node: FileNode, value: boolean): void;
  /** The listing failed and the person asked for it again. */
  (e: 'retry'): void;
}>();

const { t } = useLocale(() => props.locale);

/* ── the pane's sort ───────────────────────────────────────────────────
 * ⚠⚠ The main pane keeps the DEFAULT store on purpose. The explorer's
 * per-folder view memory (`lib/viewPrefs`) restores and records through the
 * module-level `applySort` / `activeSortKey`, i.e. through that store; handing
 * the main pane a fresh one would leave the memory writing to a piece of state
 * nothing renders. The split pane gets its own, which is what makes two sort
 * controls two sorts. */
const sort: SortStore = props.paneId === 'main' ? useSortStore() : createSortStore();
provide(SORT_STORE_KEY, sort);

/* ── self-driven listing (difference 2) ──────────────────────────────── */

const ownPath = ref<string>('');
const ownRows = ref<FileNode[]>([]);
const ownLoading = ref(false);
const ownError = ref('');
/** koru:k1 — the folder's RBAC level as the last `index` reported it. Kept
 *  because the details panel asks the FOCUSED pane for it, and until now the
 *  split pane had no answer to give. */
const ownPerm = ref('');

function isStorageRow(n: FileNode): boolean {
  return iconFamilyFor(n) === 'storage';
}

/** THE location this pane is showing, whichever side is driving. */
/* wiring:e2 names — provided by FileExplorer; absent when the pane is used alone. */
const e2eNameView = inject(E2E_NAME_VIEW, null);
/* wiring:e2 — the explorer's lock: a self-driven pane standing inside a
   locked encrypted folder draws the same lock screen the main pane does, and
   the same unlock opens the folder for both (composables/useE2eLock). */
const e2eLock = inject(E2E_LOCK, null);
/** The encrypted folder this pane's listing is inside ('' = none). */
const ownE2eRoot = ref('');
const paneUnlockBusy = ref(false);
const paneUnlockErr = ref('');
const paneLocked = computed(
  () => props.selfDriven && !!e2eLock && !!ownE2eRoot.value && e2eLock.locked(ownE2eRoot.value),
);
async function onPaneUnlock(password: string) {
  if (!e2eLock || !ownE2eRoot.value || paneUnlockBusy.value) return;
  paneUnlockBusy.value = true;
  paneUnlockErr.value = '';
  try {
    const err = await e2eLock.unlock(ownE2eRoot.value, password);
    if (err) paneUnlockErr.value = err;
    else await loadFolder(ownPath.value);
  } finally {
    paneUnlockBusy.value = false;
  }
}
const panePath = computed(() => (props.selfDriven ? ownPath.value : (props.path ?? '')));
const paneRows = computed<FileNode[]>(() =>
  props.selfDriven ? ownRows.value : (props.rows ?? []),
);
const paneLoading = computed(() => (props.selfDriven ? ownLoading.value : !!props.loading));
const paneError = computed(() => (props.selfDriven ? ownError.value : (props.error ?? '')));

const atVirtualRoot = computed(
  () => !!props.multiRoot && !(panePath.value ?? '').replace(/^\/+|\/+$/g, ''),
);

/**
 * One folder, through the SAME `api.index` + `lib/listing` helpers the host's
 * own loader uses — so the two panes cannot end up listing different rows for
 * the same folder (the internal-entry filter and the virtual `.trash` row are
 * both shared functions, not copies).
 */
async function loadFolder(target?: string): Promise<void> {
  const requested = props.clamp(target ?? ownPath.value ?? '');
  ownLoading.value = true;
  ownError.value = '';
  try {
    // Multi-storage virtual root: synthesize the drives list, no backend call.
    if (props.multiRoot && !requested) {
      ownRows.value = props.virtualRows ? props.virtualRows() : [];
      ownPerm.value = ''; /* the drive list is not a folder — no level to carry */
      ownE2eRoot.value = '';
      ownPath.value = '';
      emit('navigate', '');
      return;
    }
    const resp = await props.api.index(props.qualify(requested));
    ownPerm.value = ((resp as { perm?: unknown }).perm as string) || '';
    /* wiring:e2 names — the split pane names encrypted items the way the main
       pane does (plaintext when unlocked, "🔒 Encrypted item" when not):
       through the explorer's one name view, before the hidden-file filter. */
    const e2eRootHere = typeof resp.e2e_root === 'string' ? resp.e2e_root : '';
    if (e2eRootHere !== ownE2eRoot.value) paneUnlockErr.value = '';
    ownE2eRoot.value = e2eRootHere;
    const shown = e2eNameView ? await e2eNameView.decorate(resp.files, { root: e2eRootHere || null }) : resp.files;
    ownRows.value = filterListing(shown);
    if (
      injectTrashRow(ownRows.value, resp.adapter, resp.dirname, props.trashVisible !== false, {
        navOffersTrash: props.navOffersTrash,
      })
    ) {
      void hydrateTrashRow(ownRows.value, resp.adapter, props.api);
    }
    ownPath.value = props.toUser(resp.dirname);
    emit('navigate', ownPath.value);
  } catch (err) {
    ownError.value = err instanceof Error ? err.message : String(err);
  } finally {
    ownLoading.value = false;
  }
}

if (props.selfDriven) void loadFolder(props.path ?? '');

/** Navigate THIS pane. Self-driven panes fetch; a host-driven pane asks its
 *  host, which is the only thing that knows how to leave a search or a
 *  virtual view on the way. */
function goTo(target: string) {
  emit('activate');
  if (props.selfDriven) void loadFolder(target);
  else emit('navigate', target);
}

/* ── the address row ───────────────────────────────────────────────────
 * `Breadcrumb.vue`, not a private crumb computed. It already knows about the
 * multi-storage "/" crumb, the confined root, the virtual segments' labels,
 * the ✏ path editor and drops onto a crumb — all of which the old right-hand
 * pane either lacked or re-derived. */
/**
 * ⚠⚠ A VIRTUAL VIEW IS NOT QUALIFIED, and this line is the whole of bug #1.
 *
 * `qualify()` turns a user path into `<adapter>://<rel>` for the backend, and
 * in multi-storage mode it does that by splitting the FIRST SEGMENT off as the
 * storage. Handed `.starred` it answers `.starred://` — perfectly reasonable
 * for `thumbfix`, catastrophic for a sentinel: from there the sentinel is the
 * ADAPTER, `Breadcrumb` draws it as the storage crumb, and a storage crumb is
 * never run through `virtualSegmentLabel`. The resolver was reached on every
 * render and could not possibly match. (Before tonight the host handed
 * `Breadcrumb` its own `dirname`/`adapter` refs, which the virtual views set to
 * `.starred` / `''` — unqualified — so this never arose until each pane began
 * deriving its own.)
 *
 * A view has no storage: `.recent` spans every one of them. So the wire form IS
 * the sentinel, `paneAdapter` below comes out empty, and the segment reaches
 * the resolver as a segment.
 */
const paneWire = computed(() =>
  isVirtualViewPath(panePath.value) ? panePath.value : props.qualify(panePath.value),
);
/** The adapter THIS pane is inside. In multi-storage mode the two panes can
 *  be in different storages, so it is read off the pane's own wire path
 *  rather than taken from the window. */
const paneAdapter = computed(() => {
  const w = paneWire.value;
  const i = w.indexOf('://');
  return i === -1 ? '' : w.slice(0, i);
});

function onCrumbNavigate(adapterPath: string) {
  emit('activate');
  if (!props.selfDriven) {
    emit('navigate', adapterPath);
    return;
  }
  // Multi-storage emits '' for the global "/" crumb — the virtual drives root.
  if (props.multiRoot && !adapterPath) {
    void loadFolder('');
    return;
  }
  void loadFolder(props.toUser(adapterPath));
}

/* ── the rows this pane draws ──────────────────────────────────────────
 * The filter row's narrowing, then the host's extra one (the advanced-search
 * dialog composes with the chips rather than replacing them), then the order.
 *
 * ⚠ Sorted HERE, at the pane, and not inside each view: "sorted by size" is a
 * fact about the LISTING, and three components each sorting for themselves is
 * how the grid and the list drifted apart in the first place (filex #67). */
/* Folder previews (0.50): what a folder holds, shown when the pointer rests
   on it in the list or the grid (useFolderPeek, FolderPeek). Listed through
   this pane's own `api.index`, so a peek shows what opening shows. */
const peek = useFolderPeek(
  (path) => props.api.index(path),
  () => props.folderPreviews !== false,
);
function peekSrc(n: FileNode): string | null {
  return props.thumbSrc ? props.thumbSrc(n) : (n.thumb_url ?? null);
}
function peekEnd() {
  peek.leave();
}
/* A new listing (a reload, a realtime change) can mean changed folders: the
   next peek lists them again rather than answering from before. */
watch(paneRows, () => peek.forget());
onMounted(() => {
  window.addEventListener('scroll', peekEnd, true);
  window.addEventListener('dragstart', peekEnd, true);
  window.addEventListener('keydown', peekEnd, true);
});
onBeforeUnmount(() => {
  window.removeEventListener('scroll', peekEnd, true);
  window.removeEventListener('dragstart', peekEnd, true);
  window.removeEventListener('keydown', peekEnd, true);
  peek.leave();
});

/* ── #230: folders that open while a drag rests on them ─────────────────
 * One countdown for this pane (composables/useSpringLoad), handed to the
 * list, the grid, the gallery and the breadcrumb through SPRING_LOAD. The
 * pane decides which drags may open which folders; the views only say where
 * the drag is. The person's setting (Preferences -> "Open folders while
 * dragging", lib/prefs `springLoad`) is read each time a folder is armed. */
const spring = createSpringTimer(() => springDelayOf(springSettingOf(currentPrefs().springLoad)));
/** A short sentence for a screen reader: which folder opened under the drag. */
const springSaid = ref('');

/** May this drag open a folder of this pane? */
function springDrag(ev: DragEvent): boolean {
  if (props.trash || paneLoading.value || props.bodyOverride) return false;
  if (hasInternalDrag(ev)) return true;
  return !!props.receivesUploads && isExternalFileDrag(ev);
}

/** The countdown ran out: open the folder and say so. */
function springOpen(n: FileNode) {
  springSaid.value = t('spring.opened', { name: visibleName(n.basename) });
  onRowOpen(n);
}

const springHandle: SpringLoadHandle = {
  armed: spring.armed,
  overFolder(n, ev) {
    if (n.type !== 'dir' || n.basename === '.trash' || !springDrag(ev)) return;
    // The folder being dragged does not open under the pointer dragging it
    // (a row of filex; files from the computer are never a row of this pane).
    if (hasInternalDrag(ev) && isBeingDragged(n.path)) return;
    spring.over(n.path, () => springOpen(n));
  },
  overCrumb(adapterPath, current, ev) {
    if (current || !springDrag(ev)) return;
    spring.over(crumbKey(adapterPath), () => onCrumbNavigate(adapterPath));
  },
  leave: (key) => spring.leave(key),
};
provide(SPRING_LOAD, springHandle);
/* How long the "about to open" fill takes: the delay the setting asks for,
   for `.is-springing` (base.css). Read when the drag arms a folder, like the
   countdown itself, so the two cannot disagree. */
const springStyle = computed(() => {
  void spring.armed.value;
  const ms = springDelayOf(springSettingOf(currentPrefs().springLoad));
  return ms === null ? undefined : { '--fspring-ms': `${ms}ms` };
});

/** The drag is over (dropped, cancelled with Escape, ended outside; the
 *  desktop app's own OS drag has no `dragend` here, and ends with the
 *  pointer's release, as FileExplorer's `onGlobalPointerUp` reads it). */
function springEnd() {
  spring.cancel();
  endSpringDrag();
}
const SPRING_END_EVENTS = ['dragend', 'drop', 'pointerup'] as const;
/* A drag that ended where this window heard nothing of it (the desktop app's
   OS drag let go over another program) leaves its rows behind; the next drag
   to start forgets them before its own row is recorded (capture runs first). */
onMounted(() => {
  for (const e of SPRING_END_EVENTS) window.addEventListener(e, springEnd, true);
  window.addEventListener('dragstart', endSpringDrag, true);
});
onBeforeUnmount(() => {
  for (const e of SPRING_END_EVENTS) window.removeEventListener(e, springEnd, true);
  window.removeEventListener('dragstart', endSpringDrag, true);
  spring.cancel();
});
/* The pane moved (a folder opened, a crumb, the host navigated): whatever
   was counting down belonged to the rows that were on screen. */
watch(panePath, () => spring.cancel());

/* #207 (audit D5) — "Filter in this folder": the server's name rule, asked
   about the names this pane holds (lib/nameFilter: debounced, the question
   typed past aborted, a decrypted name matched here and never sent). */
const nameFilter = useServerNameFilter<FileNode>(
  () => nameNeedle(props.filters),
  () => paneRows.value,
  (n) => n.basename || '',
  () => props.api.matchNames,
);
const displayFiles = computed<FileNode[]>(() => {
  const base = nameFilter.apply(applyFilters(paneRows.value, props.filters));
  return sort.sortListing(
    props.extraFilters && !props.extraFiltersOnServer ? applyFilters(base, props.extraFilters) : base,
    props.order ?? 'sort',
  );
});

/* #207 (audit D4) — which rows are starred: what each row says (`starred`,
   the server's), what the host knows, and what the person just toggled. */
const paneStarredIds = computed(() => {
  const out = new Set<number>(props.starredIds ?? []);
  for (const n of paneRows.value) {
    if (typeof n.id === 'number' && (n as Record<string, unknown>).starred === true) out.add(n.id);
  }
  for (const [id, on] of props.starOverrides ?? new Map<number, boolean>()) {
    if (on) out.add(id);
    else out.delete(id);
  }
  return out;
});
const filtersOn = computed(() => filtersActive(props.filters) || !!props.extraFilters);

/* surucu:d1-scope — the filter row's shape, decided HERE rather than by the
 * host, for the reason the `filterMode` prop documents: the drive list is a
 * state a pane is in, and both panes can be in it independently. */
const paneFilterMode = computed<'full' | 'find'>(() =>
  atVirtualRoot.value ? 'find' : (props.filterMode ?? 'full'),
);
const paneFindLabel = computed(() =>
  atVirtualRoot.value ? t('filter.find.storages') : (props.findLabel ?? ''),
);

/* What the last crumb's chevron lists.
 *
 * ⚠ Off `paneRows`, not `displayFiles`: the chevron answers "what is inside
 * this folder", and a filter row that is hiding half the listing must not also
 * decide where you are allowed to navigate — a folder you cannot see is still a
 * folder you can walk into.
 * ⚠ An empty array rather than undefined when there are no subfolders: the
 * prop's presence is what draws the control, and a control that vanishes in
 * leaf folders is one nobody learns to look for. */
const paneSubfolders = computed(() =>
  paneRows.value
    .filter((f) => f.type === 'dir')
    .map((f) => ({ label: f.basename, adapterPath: f.path })),
);

/* ── selection + activation ────────────────────────────────────────────
 * The pane never mutates the selection; it reports the gesture and the host's
 * `useSelection` instance for this pane answers. One set of Ctrl/Shift
 * semantics for both panes — the old right pane had a simplified copy in
 * which Shift behaved as Ctrl. */
/* issue #26 — any click that is not on the checkbox OPENS, so the second click
 * of a habitual double-click lands on whatever the NEW listing put under the
 * pointer (the folder already opened on the first click). Without this guard
 * that click would open a row the user never aimed at — or tick its box — and
 * a file would open twice (two viewer tabs).
 *
 * ⚠ Measured between the CLICKS (ClickMod.at), not between the runs of this
 * code: a page busy drawing the new listing handled the second click 600 ms
 * after the first one, though it had been made 250 ms after it, and opened the
 * row under the pointer. */
const OPEN_GUARD_MS = 500;
let openedAt = -Infinity;

function withinOpenGuard(at: number): boolean {
  return at - openedAt < OPEN_GUARD_MS;
}

function onViewClick(n: FileNode, mod: ClickMod) {
  const at = mod.at ?? performance.now();
  if (withinOpenGuard(at)) return;
  /* The checkbox is the one click that always reaches the selection — issue
   * #26's rule, kept on every device and in either open mode. A shift-tick
   * still extends the range; a plain tick toggles (ctrl: true). */
  if (mod.check) {
    emit('activate');
    emit('click-row', n, { ctrl: true, shift: mod.shift });
    return;
  }
  /* A finger tap always OPENS (the mobile convention — there is no
   * hover-to-select on a touchscreen). For a mouse the host's `openTrigger`
   * decides: 'single' opens on this click; 'double' (default) makes a single
   * click SELECT and leaves opening to onViewDbl. issue #26's "any click
   * opens" is `openTrigger: 'single'`. */
  if (mod.touch || props.openTrigger === 'single') {
    openedAt = at;
    onRowOpen(n);
    return;
  }
  emit('activate');
  emit('click-row', n, { ctrl: mod.ctrl, shift: mod.shift });
}

function onViewDbl(n: FileNode, ev: MouseEvent) {
  if (withinOpenGuard(ev.timeStamp)) return;
  openedAt = ev.timeStamp;
  onRowOpen(n);
}

function onViewContext(n: FileNode, ev: MouseEvent) {
  ev.preventDefault();
  ev.stopPropagation();
  emit('activate');
  emit('context', n, ev);
}

/** Right-click on genuinely empty space: a selection-less menu ("Paste"). The
 *  row menu calls stopPropagation, so this only fires on the background. */
function onBgContext(ev: MouseEvent) {
  ev.preventDefault();
  ev.stopPropagation();
  emit('activate');
  emit('clear-selection');
  emit('context', null, ev);
}

function onBgClick() {
  emit('clear-selection');
}

function onRowOpen(n: FileNode) {
  emit('activate');
  if (n.basename === '.trash') {
    emit('open-trash');
    return;
  }
  if (n.type === 'dir' && props.selfDriven) {
    void loadFolder(isStorageRow(n) ? n.path : props.toUser(n.path));
    return;
  }
  emit('open', n);
}

/* ── drag source ───────────────────────────────────────────────────────
 * The pane writes the standard payload (the internal MIME, the ORIGIN
 * directory that makes a cross-pane move undoable, and a plain-text
 * fallback) and then hands the event on. The host can still take the drag
 * over — the desktop shell turns it into a real OS drag — which is why the
 * emit comes last and the host is free to `preventDefault`. */
function onRowDragStart(n: FileNode, ev: DragEvent) {
  if (!ev.dataTransfer) return;
  if (isStorageRow(n) || atVirtualRoot.value || n.basename === '.trash') {
    ev.preventDefault();
    return;
  }
  const items = paneRows.value
    .filter((f) => props.selected.has(rowKeyOf(f)) && !isStorageRow(f))
    .filter((f) => !props.clipped?.has(rowKeyOf(f)))
    .map((f) => ({ path: f.path, basename: f.basename, type: f.type }));
  const payload = items.length > 0 ? items : [{ path: n.path, basename: n.basename, type: n.type }];
  beginSpringDrag(payload.map((i) => i.path)); /* #230 — never opened under its own drag */
  ev.dataTransfer.setData(FE_DND_MIME, JSON.stringify(payload));
  ev.dataTransfer.setData(FE_DND_SRC_MIME, paneWire.value);
  ev.dataTransfer.setData('text/plain', payload.map((i) => i.path).join('\n'));
  ev.dataTransfer.effectAllowed = 'move';
  emit('item-drag-start', n, ev);
}

/* ── drop target (dir rows + the pane background) ─────────────────────── */

const dropBg = ref(false);

function acceptDrag(ev: DragEvent): boolean {
  return hasInternalDrag(ev);
}

function handleDropPayload(ev: DragEvent, targetWire: string) {
  const items = internalDragItems(ev);
  if (!items || !targetWire) return;
  const origin = internalDragOrigin(ev);
  const sources = items
    .map((i) => i.path)
    .filter((p) => p && p !== targetWire && !targetWire.startsWith(p + '/'));
  if (sources.length === 0) return;
  ev.preventDefault();
  ev.stopPropagation();
  emit('transfer', { sources, targetWire, originWire: origin });
}

function onViewDropInto(target: FileNode, ev: DragEvent) {
  dropBg.value = false;
  if (target.type !== 'dir' || isStorageRow(target)) return;
  if (!acceptDrag(ev)) return;
  emit('item-drop-into', target, ev);
}

function onBgDragOver(ev: DragEvent) {
  if (!acceptDrag(ev) || atVirtualRoot.value) return;
  ev.preventDefault();
  ev.stopPropagation();
  if (ev.dataTransfer) ev.dataTransfer.dropEffect = 'move';
  dropBg.value = true;
}

function onBgDragLeave() {
  dropBg.value = false;
}

function onBgDrop(ev: DragEvent) {
  dropBg.value = false;
  if (!acceptDrag(ev) || atVirtualRoot.value) return;
  handleDropPayload(ev, paneWire.value);
}

/* ── the host's handle on this pane ────────────────────────────────────
 * Keyboard routing, cut/copy/paste and the context menu all act on "the
 * active pane"; these are the four things the host cannot work out from its
 * own state. Both panes expose the SAME handle, so the routing in the host is
 * one branch on an id rather than two code paths. */
function reload(): Promise<void> {
  return props.selfDriven ? loadFolder() : Promise.resolve();
}

function goUp() {
  const cur = (panePath.value ?? '').replace(/^\/+|\/+$/g, '');
  const floor = (props.floor || '').replace(/^\/+|\/+$/g, '');
  if (!cur || cur === floor) return;
  const idx = cur.lastIndexOf('/');
  goTo(idx === -1 ? '' : cur.slice(0, idx));
}

function getPath(): string {
  return panePath.value;
}

/** What is on screen, in the order it is drawn — the list a Select-all or a
 *  Shift-range has to be arithmetic over. */
function visibleNodes(): FileNode[] {
  return displayFiles.value.filter((n) => !isStorageRow(n));
}

/**
 * How many rows this pane's folder holds — BEFORE the filter row narrows them,
 * which is what "12 items" in the details panel means (`visibleNodes()` is the
 * other question: what is drawn right now).
 */
function rowCount(): number {
  return paneRows.value.length;
}

/**
 * The paths this pane's folder HOLDS — unfiltered, and that is the point.
 *
 * ⚠ Not `visibleNodes()`. The one caller asks "does this row still exist?", and
 * `visibleNodes()` answers "is this row currently drawn?" — two different
 * questions that only agree while the filter row is empty. Answering the first
 * with the second would make typing in the filter box look exactly like a
 * deletion to whoever is asking.
 */
function rowPaths(): string[] {
  return paneRows.value.map((n) => n.path);
}

/**
 * koru:k1 — the RBAC level of the folder this pane is in, '' when ACL is not
 * enforced (or when the host drives the rows: it answered the request, so it
 * is holding the `perm` this pane never saw).
 */
function dirPerm(): string {
  return props.selfDriven ? ownPerm.value : '';
}

/**
 * wiring:e2 - the encrypted folder this pane's listing is inside, '' for none
 * (or when the host drives the rows: the host knows its own). The details
 * panel asks it so its "Create link" follows the Share row (lib/e2eLinks).
 */
function e2eRoot(): string {
  return props.selfDriven ? ownE2eRoot.value : '';
}

/** The view on screen (list, grid or gallery — one at a time). */
const viewRef = ref<{ revealPath?: (path: string) => Promise<void> } | null>(null);

/**
 * Bring a row into view and into the DOM, in whichever view is on screen.
 * A big folder draws only the rows near the viewport, so a row far from it
 * has no element to find until this has scrolled to it; after it resolves the
 * row's `[data-fe-path]` element exists (when the row is in the listing).
 */
async function revealPath(path: string): Promise<void> {
  await viewRef.value?.revealPath?.(path);
}

defineExpose({ reload, goUp, getPath, visibleNodes, loadFolder, rowCount, rowPaths, dirPerm, e2eRoot, revealPath });

/* A host-driven pane whose address moved (a tab switch, a search) has to drop
 * any drop-highlight it was showing; nothing else here is stateful across a
 * navigation. */
watch(panePath, () => {
  dropBg.value = false;
});
</script>

<template>
  <section
    class="fe__primary fe-pane"
    :class="{
      'fe-pane--focus': focused,
      'fe-pane--split': paneId === 'split',
      'fe-pane--dropover': dropBg,
    }"
    :data-pane="paneId"
    :data-testid="`pane-${paneId}`"
    :style="springStyle"
    role="region"
    :aria-label="paneId === 'split' ? t('split.pane') : t('toolbar.view_label')"
    @pointerdown.capture="emit('activate')"
  >
    <!-- The address row. `Breadcrumb.vue` in BOTH panes — the right-hand half
         used to draw a private crumb strip that knew nothing about the
         multi-storage root, the confine, the ✏ editor or crumb drops.

         ⚠ Not drawn when it would be EMPTY. Home asks for no crumbs (its cards
         come from every folder in every storage, so a trail would have to name
         one) and no view switcher, and as of 2026-09-13 it supplies no heading
         either — so without this guard the page opened with a 38px bordered
         strip containing nothing, which reads as a rendering fault rather than
         as a design. -->
    <div v-if="showCrumbs || !!$slots.heading || showViewSwitcher || closable" class="fe-subhead">
      <slot name="heading">
        <Breadcrumb
          v-if="showCrumbs"
          :dirname="paneWire"
          :adapter="paneAdapter"
          :root-label="rootLabel || paneAdapter"
          :locale="locale"
          :multi-storage-root="multiRoot"
          :root-path="rootPath"
          :subfolders="crumbSubfolders ?? paneSubfolders"
          @navigate="onCrumbNavigate"
          @copy-path="(p: string) => emit('copy-path', p)"
          @crumb-context="(p) => emit('crumb-context', p)"
          @crumb-drop="(p: string, ev: DragEvent) => emit('crumb-drop', p, ev)"
        />
      </slot>
      <div class="fe-subhead__actions">
        <ViewSwitcher
          v-if="showViewSwitcher"
          :view-mode="viewMode"
          :locale="locale"
          :modes="viewModes"
          @update:view-mode="(v: ViewMode) => { emit('activate'); emit('update:viewMode', v); }"
        />
        <button
          v-if="closable"
          type="button"
          class="fe-btn fe-btn--icon-only fe-pane__close"
          :title="t('split.close')"
          :aria-label="t('split.close')"
          data-testid="pane-close"
          @click="emit('close')"
        >
          <svg
            class="fe-ficon"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="1.8"
            stroke-linecap="round"
            aria-hidden="true"
            focusable="false"
          >
            <path d="M6 6l12 12M18 6L6 18" />
          </svg>
        </button>
      </div>
    </div>

    <!-- Where the selection bar lands. Rendered by the pane, declaratively and
         in the right place, because the row above it only exists after the
         first tab is seeded — a node inserted by script would end up above it
         for the rest of the session. The filter row hides behind
         `.fe-selbar-slot.is-active ~ .fe-filterbar`. -->
    <div class="fe-selbar-slot"></div>

    <!-- ⚠ No `&& !atVirtualRoot` any more. The drive list KEEPS this row — it
         is the one place a person can narrow a long list of storages by name —
         but as the name box alone (`paneFilterMode`), because a drive answers
         none of the four chips. -->
    <FilterBar
      v-if="showFilterBar"
      :value="filters"
      :locale="locale"
      :theme="theme"
      :mode="paneFilterMode"
      :find-label="paneFindLabel"
      :order="order"
      :shown="displayFiles.length"
      :total="paneRows.length"
      :files="paneRows"
      :can-paste="canPaste"
      :can-write="canWrite"
      @update:value="(v: DriveFilters) => { emit('activate'); emit('update:filters', v); }"
      @new-folder="emit('activate'); emit('new-folder')"
      @upload="emit('activate'); emit('upload')"
      @paste="emit('activate'); emit('paste')"
      @select-all="emit('activate'); emit('select-all')"
    />

    <!-- Strips that belong to the WINDOW's state rather than to the listing
         (live presence, the encrypted-folder banners, the trash banner). Only
         the host can know about them, so it puts them here. -->
    <slot name="banners"></slot>

    <div
      class="fe__body"
      :class="{ 'is-dropover': dropBg }"
      @click.self="onBgClick"
      @contextmenu="onBgContext"
      @dragover="onBgDragOver"
      @dragleave="onBgDragLeave"
      @drop="onBgDrop"
    >
      <!-- The host draws the body itself for the states that have no listing
           behind them (Home, a dead deep link, the lock screen). -->
      <slot v-if="bodyOverride" name="body"></slot>

      <!-- wiring:e2 — inside a locked encrypted folder: its lock screen, not
           rows of "🔒 Encrypted item". -->
      <E2eLockScreen
        v-else-if="paneLocked"
        compact
        :locale="locale"
        :busy="paneUnlockBusy"
        :error="paneUnlockErr"
        @unlock="onPaneUnlock"
        @recovery="e2eLock?.recovery(ownE2eRoot)"
      />

      <!-- Initial load: skeleton ghosts (view-mode aware) instead of an
           empty/"no files" flash. Only when there is nothing yet — navigation
           keeps the current list. -->
      <div v-else-if="paneLoading && paneRows.length === 0" class="fe__skeleton" role="status">
        <span class="fe-sr-only">{{ t('loading') }}</span>
        <div v-if="viewMode !== 'list'" class="fe-skel-grid" aria-hidden="true">
          <div v-for="i in 8" :key="i" class="fe-skel-card">
            <div class="fe-skel fe-skel--thumb"></div>
            <div class="fe-skel fe-skel--label"></div>
          </div>
        </div>
        <div v-else class="fe-skel-list" aria-hidden="true">
          <div v-for="i in 8" :key="i" class="fe-skel-row">
            <div class="fe-skel fe-skel--icon"></div>
            <div class="fe-skel fe-skel--name"></div>
            <div class="fe-skel fe-skel--size"></div>
            <div class="fe-skel fe-skel--date"></div>
          </div>
        </div>
      </div>

      <!-- Listing failed with nothing else to show: a retryable error state in
           the same visual language, in BOTH panes. The right-hand half used to
           print one unstyled line and a bare button. -->
      <div v-else-if="paneError && paneRows.length === 0" class="fe-state">
        <svg
          class="fe-state__art"
          viewBox="0 0 120 100"
          width="110"
          height="92"
          fill="none"
          stroke="currentColor"
          stroke-width="2"
          stroke-linecap="round"
          stroke-linejoin="round"
          aria-hidden="true"
        >
          <circle cx="60" cy="50" r="28" />
          <path d="M60 36v18" />
          <circle cx="60" cy="63" r="1.8" fill="currentColor" stroke="none" />
          <path d="M24 88h72" stroke-dasharray="3 5" />
        </svg>
        <p class="fe-state__title">{{ t('error.title') }}</p>
        <p class="fe-state__hint">{{ t('error.hint') }}</p>
        <div class="fe-state__actions">
          <button
            type="button"
            class="fe-btn fe-btn--primary"
            @click="selfDriven ? loadFolder() : emit('retry')"
          >
            {{ t('error.retry') }}
          </button>
        </div>
        <details class="fe-state__details">
          <summary class="fe-state__details-summary">{{ t('error.details') }}</summary>
          <pre class="fe-state__details-pre">{{ paneError }}</pre>
        </details>
      </div>

      <!-- The folder HAS rows and the filters hid all of them. "This folder is
           empty" would be false, and the way back is the chip row just above,
           so the message names it and offers the button. -->
      <div
        v-else-if="!paneLoading && filtersOn && displayFiles.length === 0 && paneRows.length > 0"
        class="fe-state"
        data-testid="empty-filtered"
      >
        <svg
          class="fe-state__art"
          viewBox="0 0 120 100"
          width="110"
          height="92"
          fill="none"
          stroke="currentColor"
          stroke-width="2"
          stroke-linecap="round"
          stroke-linejoin="round"
          aria-hidden="true"
        >
          <path d="M26 28h68L68 58v24l-16 8V58z" />
        </svg>
        <p class="fe-state__title">{{ t('filter.empty.title') }}</p>
        <p class="fe-state__hint">{{ t('filter.empty.hint') }}</p>
        <div class="fe-state__actions">
          <button type="button" class="fe-btn" @click="emit('clear-filters')">
            {{ t('filter.clear') }}
          </button>
        </div>
      </div>

      <!-- Loaded, zero rows: the host's own empty state when it has one to
           offer (an empty search, an empty panel view, an empty trash), this
           pane's plain one otherwise. -->
      <slot
        v-else-if="!paneLoading && paneRows.length === 0"
        name="empty"
      >
        <div class="fe-state">
          <svg
            class="fe-state__art"
            viewBox="0 0 120 100"
            width="110"
            height="92"
            fill="none"
            stroke="currentColor"
            stroke-width="2"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
          >
            <path d="M18 36v42a6 6 0 0 0 6 6h72a6 6 0 0 0 6-6V44a6 6 0 0 0-6-6H62l-9-10H24a6 6 0 0 0-6 6z" />
          </svg>
          <p class="fe-state__title">{{ t('empty.folder') }}</p>
        </div>
      </slot>

      <ListView
        ref="viewRef"
        v-else-if="viewMode === 'list'"
        :files="displayFiles"
        :order="order"
        :selected="selected"
        :clipped="clipped"
        :show-parent-path="showParentPath"
        :trash="trash"
        :locale="locale"
        :loading="paneLoading"
        :folder-key="folderKey"
        :theme="theme"
        :thumb-src="thumbSrc"
        :keep-badge-for="keepBadgeFor"
        :starred-ids="paneStarredIds"
        :star-enabled="starEnabled"
        :api-base="apiBase"
        :auth-headers="authHeaders"
        :auth-credentials="authCredentials"
        @click-row="onViewClick"
        @display-order="(nodes: FileNode[]) => emit('display-order', nodes)"
        :swipe-actions="swipeActions"
        @dbl-row="onViewDbl"
        @swipe-action="(n: FileNode, key: string) => emit('swipe-action', n, key)"
        @context-row="onViewContext"
        @item-drag-start="onRowDragStart"
        @item-drop-into="onViewDropInto"
        @star-change="(n: FileNode, v: boolean) => emit('star-change', n, v)"
        @peek="peek.enter"
        @peek-end="peekEnd"
      />
      <GridView
        ref="viewRef"
        v-else-if="viewMode === 'grid'"
        :files="displayFiles"
        :order="order"
        :sections="true"
        :selected="selected"
        :clipped="clipped"
        :show-parent-path="showParentPath"
        :locale="locale"
        :loading="paneLoading"
        :keep-badge-for="keepBadgeFor"
        :thumb-src="thumbSrc"
        :e2e-active="e2eActive"
        :starred-ids="paneStarredIds"
        :star-enabled="starEnabled"
        :api-base="apiBase"
        :auth-headers="authHeaders"
        :auth-credentials="authCredentials"
        @click-card="onViewClick"
        @display-order="(nodes: FileNode[]) => emit('display-order', nodes)"
        @dbl-card="onViewDbl"
        @context-card="onViewContext"
        @item-drag-start="onRowDragStart"
        @item-drop-into="onViewDropInto"
        @star-change="(n: FileNode, v: boolean) => emit('star-change', n, v)"
        @peek="peek.enter"
        @peek-end="peekEnd"
      />
      <GalleryView
        ref="viewRef"
        v-else
        :files="displayFiles"
        :order="order"
        :selected="selected"
        :clipped="clipped"
        :show-parent-path="showParentPath"
        :locale="locale"
        :loading="paneLoading"
        :thumb-src="thumbSrc"
        :e2e-active="e2eActive"
        :starred-ids="paneStarredIds"
        :star-enabled="starEnabled"
        :api-base="apiBase"
        :auth-headers="authHeaders"
        :auth-credentials="authCredentials"
        @click-card="onViewClick"
        @dbl-card="onViewDbl"
        @context-card="onViewContext"
        @item-drag-start="onRowDragStart"
        @item-drop-into="onViewDropInto"
        @star-change="(n: FileNode, v: boolean) => emit('star-change', n, v)"
      />
    </div>
    <FolderPeek :state="peek.state.value" :src-of="peekSrc" :locale="locale" />
    <!-- #230 — said when a folder opens under a drag (a polite status, no
         focus moves): the address row changed without a click. -->
    <span class="fe-sr-only" role="status" aria-live="polite" data-testid="pane-spring-said">{{ springSaid }}</span>
  </section>
</template>
