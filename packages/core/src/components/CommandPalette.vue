<script setup lang="ts">
/**
 * CommandPalette — Ctrl/Cmd+K quick launcher.
 *
 * Sources (no new backend calls — everything comes from props):
 *   1. Files/folders of the CURRENT listing (`files` prop), filtered by a
 *      tiny scored-includes matcher (no fuzzy-search dependency).
 *   2. Commands mapped 1:1 onto existing FileExplorer actions, surfaced as
 *      individual emits so the host wires each to code it already has.
 *   3. Path jump: any query containing `/` offers a "go to path" entry.
 *
 * Keyboard: ↑/↓ move, Enter selects, Esc closes; the listener sits on the
 * document in CAPTURE phase so it wins over useKeyboardShortcuts' window
 * handler (otherwise Enter would also fire the explorer's own onOpen).
 *
 * bul:s3 additions:
 *   4. "Everywhere" group — ≥3-char queries also hit the global files-search
 *      endpoint (debounced 250ms, max 8 rows) via the `globalSearch` prop.
 *      Content matches get an "In content" badge + a «»-highlighted snippet
 *      rendered as pure text nodes (no innerHTML).
 *   5. Saved searches — the account's own (#224) where the explorer above
 *      is told the server keeps them for this caller
 *      (`capabilities.saved_searches`); the browser's own list
 *      (`filex.saved-searches`, max 10) everywhere else, as before.
 *      "save current query" command + per-row delete.
 *
 * #47 — a hit is something to act on, not only to open:
 *   6. Each hit row carries a Download button (`download-hit`) and drags out
 *      (`drag-hit`, with the DragEvent). The palette only says WHICH hit; the
 *      explorer answers through the same hooks a listing row uses, and
 *      `hitCan` lets it withhold a verb it cannot serve for that hit.
 *   7. Hits stamped with an `account` (a host with several accounts — the
 *      desktop rail) are drawn one group per account under a badge, each
 *      group capped on its own. Unstamped hits draw exactly as before.
 *   8. A drag let go INSIDE the palette is swallowed (`drop-inside`): the
 *      explorer's root turns an OS file drop into an UPLOAD, and the palette
 *      sits inside that root.
 *
 * #71 — `warm-hit` when the pointer rests on / presses a draggable hit: the
 *   explorer may need a server-minted link for the drag, and `dragstart` is
 *   too late to ask (lib/dragOut createDragLinks).
 */
import { BROWSER_SEARCHES_KEY, savedSearchFailureKey, useSavedSearches } from '../composables/useSavedSearches';
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue';
import type { LocaleCode, SearchAccount } from '../types/ExplorerConfig';
import type { FileNode, ViewMode } from '../types/FileNode';
import type { GlobalSearchHit } from '../composables/useFileApi';
import { groupHitsByAccount } from '../lib/searchHit';
import { matchedInContent, snippetSegments } from '../lib/snippet';
import { actionIconSvg } from '../lib/actionIcons';
import { fileIconTile } from '../lib/fileIcons';
import { useLookVars } from '../lib/folderLook';
import { foldText } from '../lib/fileFilters';
import { visibleName } from '../lib/nameRule';
import { useLocale } from '../composables/useLocale';
import { labelHomeSegments } from '../lib/homeFolder';
import { sayFailure } from '../lib/errorWords';

/** Folder appearance (GitHub #157): a folder row's mark takes its look. */
const lookOf = useLookVars();

const folders = useSavedSearches();
const props = defineProps<{
  open: boolean;
  /** Offer "Import from Nextcloud" (`capabilities.imports`). */
  canImport?: boolean;
  locale: LocaleCode;
  files: FileNode[];
  viewMode: ViewMode;
  /** Gates the mutating commands (new folder / upload). */
  canWrite?: boolean;
  /** Gates the "up one level" command. */
  canGoUp?: boolean;
  /* bul:s3 — global search callback; absent = older host, group hidden. */
  globalSearch?: (q: string) => Promise<GlobalSearchHit[]>;
  /* wiring:d1 — false hides the split command (narrow embeds). */
  splitEnabled?: boolean;
  /**
   * surucu:d1 — the query this palette opens WITH.
   *
   * The drive shell's header field searches the folder you are in; ⌘K from
   * inside it opens this palette carrying the same words, so "not in this
   * folder — try everywhere" costs no retyping. Empty (the default) is the
   * behaviour every other caller has had: a blank palette.
   */
  initialQuery?: string;
  /**
   * #47 — may this hit be downloaded / dragged out? Absent = yes to both.
   * The explorer knows what a hit's account and this host can do (a folder
   * cannot ride the browser's single-file drag; another account's hit needs
   * the host's hook); the palette only draws the answer.
   */
  hitCan?: (hit: GlobalSearchHit, action: 'download' | 'drag') => boolean;
}>();

const emit = defineEmits<{
  (e: 'close'): void;
  (e: 'open-node', node: FileNode): void;
  (e: 'navigate', path: string): void;
  (e: 'new-folder'): void;
  (e: 'upload'): void;
  (e: 'toggle-view'): void;
  (e: 'open-trash'): void;
  (e: 'refresh'): void;
  (e: 'go-up'): void;
  /* bul:s3 — an "everywhere" hit was chosen. */
  (e: 'open-hit', hit: GlobalSearchHit): void;
  /* #47 — the hit's Download button / a drag started on its row / a drag let
     go inside the palette (swallowed here — see the file header, point 8). */
  (e: 'download-hit', hit: GlobalSearchHit): void;
  (e: 'drag-hit', hit: GlobalSearchHit, ev: DragEvent): void;
  (e: 'drop-inside'): void;
  /* #71 — the pointer rests on (`press` false) / presses (`press` true) a
     draggable hit. #235: only a press costs a folder its ZIP link. */
  (e: 'warm-hit', hit: GlobalSearchHit, press: boolean): void;
  /* wiring:int — settings surfaces reachable from anywhere via the palette */
  (e: 'open-theme'): void;
  (e: 'open-shortcut-settings'): void;
  (e: 'start-tour'): void;
  /* wiring:d1 — tab / split commands */
  (e: 'tab-new'): void;
  (e: 'split-toggle'): void;
  /* #236 — the operations center, opened whether or not its badge is up */
  (e: 'open-operations'): void;
  (e: 'import-cloud'): void;
}>();

const { t, nodeDisplayName, homeFolderName } = useLocale(() => props.locale);

const query = ref('');
const active = ref(0);
const inputEl = ref<HTMLInputElement | null>(null);
const listEl = ref<HTMLElement | null>(null);

type PaletteItem =
  | { kind: 'goto'; id: string; label: string; icon: string; path: string }
  | { kind: 'file'; id: string; label: string; icon: string; node: FileNode }
  | { kind: 'command'; id: string; label: string; icon: string; command: string }
  /* bul:s3 — everywhere hit / saved search / save-current-query. */
  | {
      kind: 'hit'; id: string; label: string; icon: string; hit: GlobalSearchHit; crumb: string; inContent: boolean; snippet: string;
      /* #47 — the account badge drawn ABOVE this row (first row of its group only). */
      groupHead?: SearchAccount;
      canDownload: boolean;
      canDrag: boolean;
    }
  | { kind: 'saved'; id: string; label: string; icon: string; query: string }
  | { kind: 'save'; id: string; label: string; icon: string; query: string };

/* bul:s3 — narrowed aliases so the template doesn't need kind-guards. */
type HitItem = Extract<PaletteItem, { kind: 'hit' }>;
type SavedGroupItem = Extract<PaletteItem, { kind: 'saved' | 'save' }>;

/* === ikon:emoji — the palette's marks =================================
 *
 * `icon` used to be the glyph itself and the template printed it as TEXT:
 * `➜ 📁 📄 ⬆ ▦ 🗑 ⟳ ↑ 🎨 ⌨ 🎓 ⧉ ◫ 💾 🔖`, i.e. two colour-emoji sets, a
 * geometric-shapes set and an arrows set, in one 20px column — beside a
 * context menu and a toolbar that draw the same actions from
 * `lib/actionIcons`. It is a KEY now, resolved the way ContextMenu resolves
 * a row's key, and the two groups that list FILES resolve through
 * `lib/fileIcons` instead, so a result row in the palette wears the same
 * tile as the same file in the listing behind it.
 */

/** `name.ext` → `ext`, for a search hit (which carries no `extension`). */
function extOf(name: string): string {
  const dot = name.lastIndexOf('.');
  return dot > 0 ? name.slice(dot + 1) : '';
}

/**
 * The row's mark. Static markup from our own two icon modules — never a
 * string that came off the wire, which is what lets the template v-html it.
 */
/** A folder row's mark takes its look (lib/folderLook); every other row none. */
function markLook(it: PaletteItem): Record<string, string> | undefined {
  return it.kind === 'file' ? lookOf(it.node) : undefined;
}

function iconHtml(it: PaletteItem): string {
  if (it.kind === 'file') return fileIconTile(it.node);
  if (it.kind === 'hit') {
    const name = String(it.hit.name ?? '');
    return fileIconTile({
      type: it.hit.type === 'dir' ? 'dir' : 'file',
      extension: extOf(name),
      basename: name,
    });
  }
  return actionIconSvg(it.icon);
}

/**
 * Scored includes: -1 = no match; otherwise earlier + prefix matches rank
 * higher and shorter names get a small edge. Good enough without a fuzzy
 * dependency.
 */
function matchScore(label: string, q: string): number {
  if (!q) return 0;
  // The explorer's own folding (lib/fileFilters foldText, the rule its "Filter
  // in this folder" answers with locally), not `toLocaleLowerCase` (task
  // #238): a name a Mac uploaded DECOMPOSED never answered the composed word
  // typed here, and a browser in Turkish lower-cased `FILE.txt` to `fıle.txt`,
  // so "file" missed it.
  const n = foldText(label);
  const s = foldText(q);
  const i = n.indexOf(s);
  if (i === -1) return -1;
  let sc = 100 - Math.min(i, 50);
  if (i === 0) sc += 40;
  sc -= Math.min(n.length, 40) / 4;
  return sc;
}

const gotoItems = computed<PaletteItem[]>(() => {
  const q = query.value.trim();
  if (!q.includes('/')) return [];
  const clean = q.replace(/^\/+|\/+$/g, '');
  if (!clean) return [];
  return [
    { kind: 'goto', id: `goto:${clean}`, label: `${t('palette.goto')}: ${clean}`, icon: 'goto', path: clean },
  ];
});

const fileItems = computed<PaletteItem[]>(() => {
  const q = query.value.trim();
  const scored = props.files
    .map((f) => ({ f, name: nodeDisplayName(f), s: matchScore(nodeDisplayName(f), q) }))
    .filter((r) => r.s >= 0);
  if (q) scored.sort((a, b) => b.s - a.s);
  return scored.slice(0, 8).map((r) => ({
    kind: 'file' as const,
    id: `file:${r.f.path}`,
    label: r.name,
    icon: '', // file rows draw their real tile — see iconHtml()
    node: r.f,
  }));
});

const commandItems = computed<PaletteItem[]>(() => {
  const q = query.value.trim();
  const defs: Array<{ command: string; label: string; icon: string; enabled: boolean }> = [
    { command: 'new-folder', label: t('toolbar.new_folder'), icon: 'new-folder', enabled: props.canWrite !== false },
    { command: 'upload', label: t('toolbar.upload'), icon: 'upload', enabled: props.canWrite !== false },
    /* wiring:d2 — the mark is the NEXT mode (list→grid→gallery→list), which is
       what pressing the row gets you; the three keys are the ViewSwitcher's own. */
    { command: 'toggle-view', label: t('cmd.view_toggle'), icon: props.viewMode === 'list' ? 'view-grid' : props.viewMode === 'grid' ? 'view-gallery' : 'view-list', enabled: true },
    { command: 'open-trash', label: t('cmd.trash'), icon: 'open-trash', enabled: true },
    { command: 'refresh', label: t('toolbar.refresh'), icon: 'refresh', enabled: true },
    { command: 'go-up', label: t('toolbar.go_up'), icon: 'go-up', enabled: props.canGoUp !== false },
    /* wiring:int */
    { command: 'open-theme', label: t('theme.menu'), icon: 'theme', enabled: true },
    { command: 'open-shortcut-settings', label: t('shortcuts.settings.menu'), icon: 'shortcut-settings', enabled: true },
    { command: 'start-tour', label: t('tour.restart'), icon: 'tour', enabled: true },
    /* wiring:d1 — tabs + split */
    { command: 'tab-new', label: t('cmd.tab_new'), icon: 'tab-new', enabled: true },
    { command: 'split-toggle', label: t('cmd.split_toggle'), icon: 'split', enabled: props.splitEnabled !== false },
    /* #236 — the badge floats only while something is on show; the panel,
       with its history, is always one command away. */
    { command: 'open-operations', label: t('cmd.operations'), icon: 'progress', enabled: true },
    { command: 'import-cloud', label: t('drive.new.import'), icon: 'import-cloud', enabled: props.canImport === true },
  ];
  return defs
    .filter((d) => d.enabled && matchScore(d.label, q) >= 0)
    .map((d) => ({ kind: 'command' as const, id: `cmd:${d.command}`, label: d.label, icon: d.icon, command: d.command }));
});

/* === bul:s3 — "everywhere" global search ================================ */

const EVERYWHERE_MIN_CHARS = 3;
const EVERYWHERE_LIMIT = 8;
const EVERYWHERE_DEBOUNCE_MS = 250;

const everywhere = ref<GlobalSearchHit[]>([]);
const everywhereLoading = ref(false);
/** ⚠ The last search could not be made. A failure used to be drawn as an
 *  empty answer — the group simply went away, as it does when nothing was
 *  found — and a person believed the file was not there. */
const everywhereFailed = ref(false);
/** Why it could not search, in the failure's own words (lib/errorWords): a
 *  refusal, an outage and an unreachable server are different sentences —
 *  #65 said "could not reach the server" for every one of them. */
const everywhereFailure = ref('');
let everywhereTimer: ReturnType<typeof setTimeout> | undefined;
let everywhereSeq = 0;

function scheduleEverywhere(q: string) {
  if (everywhereTimer) clearTimeout(everywhereTimer);
  const fn = props.globalSearch;
  if (!fn || q.length < EVERYWHERE_MIN_CHARS) {
    everywhere.value = [];
    everywhereLoading.value = false;
    everywhereFailed.value = false;
    return;
  }
  everywhereLoading.value = true;
  everywhereTimer = setTimeout(async () => {
    const seq = ++everywhereSeq;
    try {
      const hits = await fn(q);
      if (seq !== everywhereSeq) return; // stale response — a newer query won
      // #47 — capped per ACCOUNT in hitItems (groupHitsByAccount), not here: a
      // flat cut would let the first account's eight rows hide every other.
      everywhere.value = Array.isArray(hits) ? hits : [];
      everywhereFailed.value = false;
    } catch (err) {
      if (seq === everywhereSeq) {
        everywhere.value = [];
        everywhereFailed.value = true;
        everywhereFailure.value = sayFailure(err, t('palette.everywhere_failed'), { t }).text;
      }
    } finally {
      if (seq === everywhereSeq) everywhereLoading.value = false;
    }
  }, EVERYWHERE_DEBOUNCE_MS);
}

/** The hit's wire path (`<storage>://<rel>`), or null when it names no storage. */
function hitWire(h: GlobalSearchHit): string | null {
  const storage =
    (typeof h.storage === 'string' && h.storage) ||
    (typeof h.storage_name === 'string' && h.storage_name) ||
    '';
  if (!storage) return null;
  return `${storage}://${String(h.path ?? '').replace(/^\/+|\/+$/g, '')}`;
}

/** The hit's name as shown: a person's own folder by its name (lib/homeFolder). */
function hitName(h: GlobalSearchHit): string {
  return homeFolderName(hitWire(h)) ?? String(h.name ?? h.path ?? '');
}

/** Parent-path crumb for a hit row (storage label when the hit carries one). */
function hitCrumb(h: GlobalSearchHit): string {
  const wire = hitWire(h);
  /* Task #400 — people's own folders on the way read by their names
     (lib/homeFolder), as in every view's Location line. */
  const named = (dir: string) => (wire ? labelHomeSegments(wire, dir, homeFolderName) : dir);
  /* wiring:e2 names — a hit inside an encrypted folder carries its plaintext
     parent (the explorer's name view); the stored path would print ciphertext. */
  if (typeof h.e2e_display_dir === 'string') {
    const drive = (typeof h.storage === 'string' && h.storage) || '';
    return [drive, named(h.e2e_display_dir)].filter(Boolean).join('/') || '/';
  }
  const rel = String(h.path ?? '').replace(/^\/+|\/+$/g, '');
  const slash = rel.lastIndexOf('/');
  const parent = named(slash === -1 ? '' : rel.slice(0, slash));
  const storage =
    (typeof h.storage === 'string' && h.storage) ||
    (typeof h.storage_name === 'string' && h.storage_name) ||
    '';
  if (storage && parent) return `${storage}/${parent}`;
  if (storage) return storage;
  return parent || '/';
}

/* #47 — flattened in DRAWN order: group by group, so the keyboard's ↑/↓ and
   the rows on screen walk the same sequence. */
const hitItems = computed<HitItem[]>(() => {
  const can = props.hitCan;
  const out: HitItem[] = [];
  for (const group of groupHitsByAccount(everywhere.value, EVERYWHERE_LIMIT)) {
    group.hits.forEach((h, i) => {
      out.push({
        kind: 'hit' as const,
        // The account is part of the key: two accounts can both hold node 7
        // at `a.txt` on storage 1.
        id: `hit:${h.account?.id ?? ''}:${h.storage_id ?? ''}:${h.path ?? ''}:${h.id ?? ''}`,
        // Shown through `visibleName` (lib/nameRule, task #238): a bidi
        // control in a found name cannot hide its extension here either.
        label: visibleName(hitName(h)),
        icon: '', // hit rows draw their real tile — see iconHtml()
        hit: h,
        crumb: visibleName(hitCrumb(h)),
        inContent: matchedInContent(h.matched),
        snippet: typeof h.snippet === 'string' ? h.snippet : '',
        groupHead: i === 0 ? group.account : undefined,
        canDownload: can ? can(h, 'download') : true,
        canDrag: can ? can(h, 'drag') : true,
      });
    });
  }
  return out;
});

/* === #47 — hit verbs ==================================================== */

function downloadHit(it: HitItem) {
  if (!it.canDownload) return;
  emit('download-hit', it.hit);
}

function warmHit(it: HitItem, press: boolean) {
  if (it.canDrag) emit('warm-hit', it.hit, press);
}

function onHitDragStart(it: HitItem, ev: DragEvent) {
  if (!it.canDrag) {
    ev.preventDefault();
    return;
  }
  emit('drag-hit', it.hit, ev);
}

/**
 * Everything dragged over the palette stops here. The explorer's root owns
 * `dragenter`/`dragover`/`drop` for uploads, and the palette is inside it: a
 * hit dragged out through the desktop shell is an OS FILE drag, so letting it
 * bubble would light the upload overlay and, on release, upload the shell's
 * stand-in copy into whatever folder is open behind the palette.
 */
function onBackdropDragOver(ev: DragEvent) {
  ev.preventDefault();
}
function onBackdropDrop(ev: DragEvent) {
  ev.preventDefault();
  emit('drop-inside');
}

/* === bul:s3 — saved searches ============================================
 * The account's list (#224) when the explorer above says the server keeps one
 * for this caller; the browser's own list when it says it does not, or when
 * there is no explorer above (`useSavedSearches()` is null). Neither while
 * the explorer has not heard yet: a query saved in that moment would land in
 * the wrong place. */

/** The account's list, or null where the browser's is kept. */
const accountSearches = computed(() => (folders?.home.value === 'account' ? folders : null));
/** The browser's own list is this palette's. */
const browserList = computed(() => !folders || folders.home.value === 'browser');

/** What the account's list says when a change did not happen. */
const savedFailureText = computed(() => t(savedSearchFailureKey(accountSearches.value?.failed.value ?? '')));

/** The one-time offer to take the browser's list into the account, naming
 *  the account it would go to. */
const importText = computed(() => {
  const account = accountSearches.value?.account() ?? '';
  return account ? t('palette.saved.import_to', { account }) : t('palette.saved.import');
});

const SAVED_LS_KEY = BROWSER_SEARCHES_KEY;
const SAVED_MAX = 10;

const savedSearches = ref<string[]>([]);

function readSavedSearches(): string[] {
  try {
    const raw = localStorage.getItem(SAVED_LS_KEY);
    if (!raw) return [];
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter((x): x is string => typeof x === 'string' && x.trim() !== '').slice(0, SAVED_MAX);
  } catch {
    return [];
  }
}

function writeSavedSearches(list: string[]) {
  savedSearches.value = list.slice(0, SAVED_MAX);
  try {
    localStorage.setItem(SAVED_LS_KEY, JSON.stringify(savedSearches.value));
  } catch {
    /* private mode / quota — the in-memory list still works this session */
  }
}

function saveSearch(q: string) {
  const clean = q.trim();
  if (!clean) return;
  const account = accountSearches.value;
  if (account) { void account.saveQuery(clean); return; }
  if (!browserList.value) return;
  const list = savedSearches.value.filter((s) => s !== clean);
  list.unshift(clean); // newest first; cap enforced by writeSavedSearches
  writeSavedSearches(list);
}

function removeSavedSearch(item: SavedGroupItem) {
  const account = accountSearches.value;
  if (account) { void account.remove(item.id); return; }
  const q = item.query;
  writeSavedSearches(savedSearches.value.filter((s) => s !== q));
  if (active.value >= flat.value.length) active.value = Math.max(0, flat.value.length - 1);
}

const savedItems = computed<SavedGroupItem[]>(() => {
  const q = query.value.trim();
  const out: SavedGroupItem[] = [];
  const account = accountSearches.value;
  if (account) {
    if (!account.ready.value) return [];
    if (q && account.maySave() && !account.rows.value.some(row => row.query === q && row.name === q && !row.target && row.scope === 'all')) {
      out.push({ kind: 'save', id: `save:${q}`, label: `${t('palette.save')}: ${q}`, icon: 'save-search', query: q });
    }
    for (const row of account.rows.value) {
      if (!q || matchScore(row.name, q) >= 0 || matchScore(row.query, q) >= 0) {
        out.push({ kind: 'saved', id: row.id, label: row.name, icon: 'bookmark', query: row.query });
      }
    }
    return out;
  }
  if (!browserList.value) return [];
  // "Save this query" command — only when there IS a query and it isn't saved yet.
  if (q && !savedSearches.value.includes(q)) {
    out.push({ kind: 'save', id: `save:${q}`, label: `${t('palette.save')}: ${q}`, icon: 'save-search', query: q });
  }
  const scored = savedSearches.value
    .map((s) => ({ s, sc: matchScore(s, q) }))
    .filter((r) => r.sc >= 0 || !q);
  for (const r of scored) {
    out.push({ kind: 'saved', id: `saved:${r.s}`, label: r.s, icon: 'bookmark', query: r.s });
  }
  return out;
});

/* ======================================================================== */

const flat = computed<PaletteItem[]>(() => [
  ...gotoItems.value,
  ...fileItems.value,
  ...hitItems.value,
  ...savedItems.value,
  ...commandItems.value,
]);
const fileOffset = computed(() => gotoItems.value.length);
const hitOffset = computed(() => fileOffset.value + fileItems.value.length);
const savedOffset = computed(() => hitOffset.value + hitItems.value.length);
const cmdOffset = computed(() => savedOffset.value + savedItems.value.length);

watch(query, (q) => {
  active.value = 0;
  scheduleEverywhere(q.trim()); /* bul:s3 */
});

function move(delta: number) {
  const n = flat.value.length;
  if (!n) return;
  active.value = (active.value + delta + n) % n;
  void nextTick(() => {
    listEl.value?.querySelector('.is-active')?.scrollIntoView({ block: 'nearest' });
  });
}

function choose(item?: PaletteItem) {
  const it = item ?? flat.value[active.value];
  if (!it) return;
  /* bul:s3 — saved-search rows keep the palette OPEN: picking one re-runs
   * the palette with that query; saving just persists it. */
  if (it.kind === 'saved') {
    const account = accountSearches.value;
    if (account) {
      const row = account.rows.value.find(s => s.id === it.id);
      if (row) { emit('close'); account.open(row); }
      return;
    }
    query.value = it.query;
    void nextTick(() => inputEl.value?.focus());
    return;
  }
  if (it.kind === 'save') {
    saveSearch(it.query);
    void nextTick(() => inputEl.value?.focus());
    return;
  }
  emit('close');
  if (it.kind === 'hit') {
    emit('open-hit', it.hit);
    return;
  }
  if (it.kind === 'file') {
    emit('open-node', it.node);
  } else if (it.kind === 'goto') {
    emit('navigate', it.path);
  } else {
    switch (it.command) {
      case 'new-folder': emit('new-folder'); break;
      case 'upload': emit('upload'); break;
      case 'toggle-view': emit('toggle-view'); break;
      case 'open-trash': emit('open-trash'); break;
      case 'refresh': emit('refresh'); break;
      case 'go-up': emit('go-up'); break;
      /* wiring:int */
      case 'open-theme': emit('open-theme'); break;
      case 'open-shortcut-settings': emit('open-shortcut-settings'); break;
      case 'start-tour': emit('start-tour'); break;
      /* wiring:d1 */
      case 'tab-new': emit('tab-new'); break;
      case 'split-toggle': emit('split-toggle'); break;
      /* #236 */
      case 'open-operations': emit('open-operations'); break;
      case 'import-cloud': emit('import-cloud'); break;
    }
  }
}

function onDocKeydown(e: KeyboardEvent) {
  if (!props.open) return;
  switch (e.key) {
    case 'ArrowDown':
      e.preventDefault();
      e.stopPropagation();
      move(1);
      break;
    case 'ArrowUp':
      e.preventDefault();
      e.stopPropagation();
      move(-1);
      break;
    case 'Enter':
      e.preventDefault();
      e.stopPropagation();
      choose();
      break;
    case 'Escape':
      e.preventDefault();
      e.stopPropagation();
      emit('close');
      break;
  }
}

watch(
  () => props.open,
  (v) => {
    if (v) {
      // ⚠ Read at OPEN, not watched: a seed that kept overwriting the field
      // would undo every keystroke of whoever is typing here now.
      query.value = props.initialQuery ?? '';
      active.value = 0;
      /* bul:s3 — fresh session state for the new groups. */
      everywhere.value = [];
      everywhereLoading.value = false;
      if (accountSearches.value) void accountSearches.value.refresh();
      else savedSearches.value = readSavedSearches();
      document.addEventListener('keydown', onDocKeydown, true);
      void nextTick(() => {
        inputEl.value?.focus();
        // Selected, not appended to: the seed is a starting point, and the
        // next keystroke should be able to replace it outright.
        inputEl.value?.select();
      });
    } else {
      if (everywhereTimer) clearTimeout(everywhereTimer); /* bul:s3 */
      document.removeEventListener('keydown', onDocKeydown, true);
    }
  },
);

onBeforeUnmount(() => {
  if (everywhereTimer) clearTimeout(everywhereTimer); /* bul:s3 */
  document.removeEventListener('keydown', onDocKeydown, true);
});
</script>

<template>
  <transition name="fe-modal">
    <div
      v-if="open"
      class="fe-modal__backdrop fe-cmdp__backdrop"
      role="presentation"
      @click="emit('close')"
      @dragenter.stop="onBackdropDragOver"
      @dragover.stop="onBackdropDragOver"
      @dragleave.stop
      @drop.stop="onBackdropDrop"
    >
      <div
        class="fe-cmdp"
        role="dialog"
        aria-modal="true"
        :aria-label="t('palette.placeholder')"
        @click.stop
      >
        <div class="fe-cmdp__inputwrap">
          <svg
            class="fe-cmdp__glyph"
            width="16"
            height="16"
            viewBox="0 0 16 16"
            fill="none"
            stroke="currentColor"
            stroke-width="1.5"
            stroke-linecap="round"
            aria-hidden="true"
          >
            <circle cx="7" cy="7" r="4.5" />
            <path d="m10.5 10.5 3.5 3.5" />
          </svg>
          <input
            ref="inputEl"
            v-model="query"
            type="text"
            class="fe-cmdp__input"
            :placeholder="t('palette.placeholder')"
            autocomplete="off"
            spellcheck="false"
          />
        </div>

        <div ref="listEl" class="fe-cmdp__list" role="listbox">
          <button
            v-for="(it, i) in gotoItems"
            :key="it.id"
            type="button"
            class="fe-cmdp__item"
            :class="{ 'is-active': i === active }"
            role="option"
            :aria-selected="i === active"
            @mouseenter="active = i"
            @click="choose(it)"
          >
            <!-- eslint-disable-next-line vue/no-v-html — static markup from lib/actionIcons + lib/fileIcons -->
            <span class="fe-cmdp__icon" aria-hidden="true" :style="markLook(it)" v-html="iconHtml(it)"></span>
            <span class="fe-cmdp__label"><bdi>{{ it.label }}</bdi></span>
          </button>

          <template v-if="fileItems.length">
            <div class="fe-cmdp__group">{{ t('palette.files') }}</div>
            <button
              v-for="(it, i) in fileItems"
              :key="it.id"
              type="button"
              class="fe-cmdp__item"
              :class="{ 'is-active': fileOffset + i === active }"
              role="option"
              :aria-selected="fileOffset + i === active"
              @mouseenter="active = fileOffset + i"
              @click="choose(it)"
            >
              <!-- eslint-disable-next-line vue/no-v-html — static markup from lib/actionIcons + lib/fileIcons -->
              <span class="fe-cmdp__icon" aria-hidden="true" :style="markLook(it)" v-html="iconHtml(it)"></span>
              <span class="fe-cmdp__label"><bdi>{{ it.label }}</bdi></span>
            </button>
          </template>

          <!-- bul:s3 — "Everywhere" global-search hits -->
          <template v-if="hitItems.length || everywhereLoading || everywhereFailed">
            <div class="fe-cmdp__group">{{ t('palette.everywhere') }}</div>
            <div v-if="everywhereLoading && !hitItems.length" class="fe-cmdp__loading">
              {{ t('palette.searching') }}
            </div>
            <div
              v-else-if="everywhereFailed && !hitItems.length"
              class="fe-cmdp__loading"
              role="alert"
              data-testid="palette-everywhere-failed"
            >
              {{ everywhereFailure || t('palette.everywhere_failed') }}
            </div>
            <template v-for="(it, i) in hitItems" :key="it.id">
              <!-- #47 — one badge per signed-in account, above its first row. -->
              <div
                v-if="it.groupHead"
                class="fe-cmdp__acct"
                data-testid="palette-account-group"
                :data-account="it.groupHead.id"
              >
                <span
                  class="fe-cmdp__acct-dot"
                  aria-hidden="true"
                  :style="it.groupHead.color ? { background: it.groupHead.color } : undefined"
                ></span>
                <span class="fe-cmdp__acct-label"><bdi>{{ it.groupHead.label }}</bdi></span>
                <span v-if="it.groupHead.detail" class="fe-cmdp__acct-detail"><bdi>{{ it.groupHead.detail }}</bdi></span>
              </div>
              <!-- A div, not a button: the row now holds its own Download button,
                   and a button inside a button is not HTML (same shape as the
                   saved-search rows below). -->
              <div
                class="fe-cmdp__item fe-cmdp__item--hit"
                :class="{ 'is-active': hitOffset + i === active }"
                role="option"
                tabindex="-1"
                :aria-selected="hitOffset + i === active"
                :data-account="it.hit.account?.id"
                :draggable="it.canDrag ? 'true' : 'false'"
                @mouseenter="active = hitOffset + i; warmHit(it, false)"
                @pointerdown="warmHit(it, true)"
                @click="choose(it)"
                @keydown.enter.prevent="choose(it)"
                @dragstart="onHitDragStart(it, $event)"
              >
                <!-- eslint-disable-next-line vue/no-v-html — static markup from lib/actionIcons + lib/fileIcons -->
                <span class="fe-cmdp__icon" aria-hidden="true" :style="markLook(it)" v-html="iconHtml(it)"></span>
                <span class="fe-cmdp__hitbody">
                  <span class="fe-cmdp__hitline">
                    <span class="fe-cmdp__label"><bdi>{{ it.label }}</bdi></span>
                    <span v-if="it.inContent" class="fe-cmdp__badge">{{ t('search.in_content') }}</span>
                  </span>
                  <span v-if="it.crumb" class="fe-cmdp__crumb" :title="it.crumb">{{ it.crumb }}</span>
                  <!-- Snippet: «»-highlights become <mark> via TEXT segments — never innerHTML. -->
                  <span v-if="it.snippet" class="fe-cmdp__snippet">
                    <template v-for="(seg, si) in snippetSegments(it.snippet)" :key="si">
                      <mark v-if="seg.match" class="fe-cmdp__mark">{{ seg.text }}</mark>
                      <template v-else>{{ seg.text }}</template>
                    </template>
                  </span>
                </span>
                <button
                  v-if="it.canDownload"
                  type="button"
                  class="fe-cmdp__hitact"
                  data-testid="palette-hit-download"
                  :title="t('ctx.download')"
                  :aria-label="t('ctx.download')"
                  draggable="false"
                  @click.stop="downloadHit(it)"
                ><!-- eslint-disable-next-line vue/no-v-html — static markup from lib/actionIcons --><span aria-hidden="true" v-html="actionIconSvg('download')"></span></button>
              </div>
            </template>
          </template>

          <div v-if="accountSearches?.failed.value" class="fe-cmdp__loading" role="alert" data-testid="saved-failed">
            {{ savedFailureText }}
          </div>
          <template v-if="accountSearches?.ready.value && accountSearches.legacy.value.length">
            <button type="button" class="fe-cmdp__item" :disabled="accountSearches.busy.value" data-testid="saved-import"
                    @click="accountSearches.importLegacy()">{{ importText }}</button>
            <button type="button" class="fe-cmdp__item" data-testid="saved-import-decline"
                    @click="accountSearches.declineLegacy()">{{ t('palette.saved.import_decline') }}</button>
          </template>
          <!-- bul:s3 — saved searches -->
          <template v-if="savedItems.length">
            <div class="fe-cmdp__group">{{ t('palette.saved') }}</div>
            <div
              v-for="(it, i) in savedItems"
              :key="it.id"
              class="fe-cmdp__item fe-cmdp__item--saved"
              :class="{ 'is-active': savedOffset + i === active }"
              role="option"
              :aria-selected="savedOffset + i === active"
              tabindex="-1"
              @mouseenter="active = savedOffset + i"
              @click="choose(it)"
              @keydown.enter.prevent="choose(it)"
            >
              <!-- eslint-disable-next-line vue/no-v-html — static markup from lib/actionIcons + lib/fileIcons -->
              <span class="fe-cmdp__icon" aria-hidden="true" :style="markLook(it)" v-html="iconHtml(it)"></span>
              <span class="fe-cmdp__label"><bdi>{{ it.label }}</bdi></span>
              <button
                v-if="it.kind === 'saved'"
                type="button"
                class="fe-cmdp__del"
                :title="t('palette.saved.delete')"
                :aria-label="t('palette.saved.delete')"
                @click.stop="removeSavedSearch(it)"
              ><!-- eslint-disable-next-line vue/no-v-html — static markup from lib/actionIcons --><span aria-hidden="true" v-html="actionIconSvg('delete')"></span></button>
            </div>
          </template>

          <template v-if="commandItems.length">
            <div class="fe-cmdp__group">{{ t('palette.commands') }}</div>
            <button
              v-for="(it, i) in commandItems"
              :key="it.id"
              type="button"
              class="fe-cmdp__item"
              :class="{ 'is-active': cmdOffset + i === active }"
              role="option"
              :aria-selected="cmdOffset + i === active"
              @mouseenter="active = cmdOffset + i"
              @click="choose(it)"
            >
              <!-- eslint-disable-next-line vue/no-v-html — static markup from lib/actionIcons + lib/fileIcons -->
              <span class="fe-cmdp__icon" aria-hidden="true" :style="markLook(it)" v-html="iconHtml(it)"></span>
              <span class="fe-cmdp__label"><bdi>{{ it.label }}</bdi></span>
            </button>
          </template>

          <div v-if="flat.length === 0 && !everywhereLoading && !everywhereFailed" class="fe-cmdp__empty">
            {{ t('palette.empty') }}
          </div>
        </div>

        <div class="fe-cmdp__hint">{{ t('palette.hint') }}</div>
      </div>
    </div>
  </transition>
</template>
