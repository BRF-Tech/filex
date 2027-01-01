<script setup lang="ts">
/**
 * SideNav — the explorer's navigation panel.
 *
 * A left column inside `.fe__main`, sibling to `.fe__primary` and the mirror
 * image of `InspectorPanel` on the other side. Three sections, top to bottom:
 * the primary action (Upload, with New folder as a secondary), the views
 * (Recent / Starred / Shared with me / Trash), and the storages the caller can
 * see.
 *
 * Why it exists (GitHub #14): the explorer's shape — split pane, tabs, three
 * view modes, "Connections" — is a power-user tool, and the reporter's
 * users read that as a file manager they would have to relearn. The answer is
 * not a second UI: it is one explorer with the navigation people already know
 * from Drive, that anyone can collapse when they want the width back.
 *
 * Collapse goes to a RAIL, not to nothing. A panel that vanishes takes its own
 * re-open affordance with it; the rail keeps every destination one click away
 * and every icon tab-reachable, with its label in `title` + `aria-label`.
 *
 * ⚠ Presentational only. It fetches nothing and owns no listing state — the
 * host (FileExplorer) loads the views and tells this component which one is
 * active, exactly as it does for Toolbar. Two components fetching the same
 * list is how the panel and the pane end up disagreeing.
 *
 * ⚠ No `<style>` block, scoped or otherwise: the package's CSS lives in
 * `styles/base.css`. A scoped block compiles to `.cls[data-v-HASH]` and the
 * hash does not match in the web-component build, so the rules silently stop
 * applying in every embed (measured on the share dialog: raw unstyled HTML).
 */
import { useSavedSearches } from '../composables/useSavedSearches';
import { computed, nextTick, onBeforeUnmount, ref } from 'vue';
import { useLocale } from '../composables/useLocale';
import { useReorderDrag } from '../composables/useReorderDrag';
import { inlineStartX } from '../lib/direction';
import { dropStorageAt, moveStorage, sortStoragesByName, storageOrderKey } from '../lib/storageOrder';
import type { LocaleCode, ThemeMode } from '../types/ExplorerConfig';
import { actionIconSvg } from '../lib/actionIcons';
import type { TagItem, TagKind } from '../lib/tags';
import TagKindIcon from './TagKindIcon.vue';
import StorageTags from './StorageTags.vue';
import ContextMenu, { type ContextAction } from './ContextMenu.vue';

/** The virtual listings the panel can open. '' = an ordinary folder.
 *  ⚠ `home` is not a listing: it is the overview (storages · recent · starred)
 *  the reference shell lands on, and the explorer renders it instead of a file
 *  list. It is in this union because the panel's selected-row logic, the
 *  address bar and the tab strip all key off ONE type — a second mechanism for
 *  "which destination am I on" is how two of them end up disagreeing. */
export type NavView = '' | 'home' | 'recent' | 'starred' | 'shared' | 'drafts' | 'trash' | 'tag' | 'search';

/**
 * A row in the panel's first group — what `open-view` carries.
 *
 * ⚠ It is NOT `NavView`. "My files" is a destination without being a view: it
 * opens the root LISTING, so the explorer answers it with an ordinary
 * navigation and `activeView` goes back to `''`. Giving it a NavView value
 * would mean a mode that every `if (navView)` in the explorer — "is this a
 * cross-folder view?", "is there a folder to upload into?", "what does Up do?"
 * — would answer wrongly, for a row whose whole job is to be an ordinary
 * folder again.
 */
export type NavDest = Exclude<NavView, '' | 'tag' | 'search'> | 'myfiles';

export interface NavStorage {
  name: string;
  /** The storage's immutable id, when the host knows it — what a saved order keys on (#57). */
  uid?: string;
  label?: string;
  driver?: string;
  readOnly?: boolean;
}

/**
 * A row of the "Apps" section — an app plugin's `home` view, already read in
 * the viewer's language by the host (docs/APP-PLUGINS-API.md → Placements).
 */
export interface NavApp {
  /** `<plugin>/<view>` — what `open-app` carries back. */
  key: string;
  label: string;
  /** A manifest icon name; drawn when `lib/actionIcons` has it, else the plugin glyph. */
  icon?: string;
}

const folders = useSavedSearches();
const props = withDefaults(defineProps<{
  /** Expanded (labels visible) vs collapsed to the icon rail. */
  expanded: boolean;
  /** Narrow/embed mode — the panel is a drawer over the listing, not a column. */
  narrow?: boolean;
  /** Which virtual view is on screen, so the row can read as selected. */
  activeView: NavView;
  /** Storage currently open ('' at the multi-storage root). */
  activeStorage?: string;
  /**
   * Storages the caller can see (ExplorerConfig.storages), ALREADY in the
   * person's order (#57, `lib/storageOrder`). The panel draws them as handed
   * and announces a new order with `reorder-storages`; it stores nothing.
   */
  storages: NavStorage[];
  /**
   * The person has an order of their own (#57) — "Use default order" is live only
   * then. Absent = the host's order, and the row is greyed out.
   */
  storageOrderCustom?: boolean;
  /**
   * Names of storages the caller reaches through a GRANT rather than their own
   * role — Drive's "shared drives". Marked, not sorted out: the reporter's ask
   * was that they "just appear there", one click, no mount instructions.
   */
  sharedStorages?: string[];
  /** Show the Trash entry (mirrors ExplorerConfig.trashVisible). */
  trashVisible?: boolean;
  /**
   * Drafts (issue #71): draw the "Drafts" row — true when the server keeps
   * drafts for this caller (`capabilities.drafts`). Absent means no: an older
   * server, an app token or a confined embed has no drafts to show.
   */
  draftsVisible?: boolean;
  /** How many drafts the person keeps — the row's badge. 0 draws none: a
   *  count, never a notification. */
  draftCount?: number;
  /* === etiket:t1 — the Tags section ==================================
   * "Tagged files should show up inside the tag." Tags are the one
   * navigation family whose entries are USER data: unbounded in number and
   * dynamic in name. Still presentational here — the host fetches
   * `tags/all` (once, cached) and hands the list over, exactly as it does
   * for storages. */
  /** Every tag the person can see, alphabetical, WITH its kind (v0.43:
   *  personal or team). Empty → the section shows its own "no tags yet" line
   *  rather than disappearing. */
  tags?: TagItem[];
  /** False until the first answer arrives, so "no tags yet" is never shown
   *  to somebody who is simply still waiting. */
  tagsLoaded?: boolean;
  /** The tag currently on screen (activeView === 'tag'). */
  activeTag?: string;
  /** …and its kind ('' = a view of both kinds, e.g. an old `#.tag~x` link). */
  activeTagKind?: TagKind | '';
  /**
   * Show the Connections section's entries — "Connections" and "API keys".
   * ⚠ Never derived from a role here or anywhere: the backend decides what a
   * caller may see, and hiding the surface client-side only hides it from the
   * accounts that need it (see ExplorerConfig.connections).
   */
  showConnections?: boolean;
  /**
   * paylas:m1 — draw the "My shares" row (mirrors ExplorerConfig.mySharesVisible).
   *
   * ⚠ Absent means NO, and that is the one place this prop differs from
   * `trashVisible` beside it: the row's destination is a page of the HOST, so
   * a panel that draws it without being asked draws a button that does
   * nothing. Vue casts an absent Boolean prop to `false`, which is exactly the
   * answer wanted here — a host that says nothing has not promised a screen.
   * (The inverse default is the trap lib-wide; see ExplorerConfig.trashVisible,
   * read as `!== false`, and `withDefaults` everywhere a default is ON.)
   */
  showMyShares?: boolean;
  /**
   * #162 - draw the "App store" row under "Apps" (FileExplorer decides it,
   * lib/appStoreRow: the host's `appStorePage`, a person, the server's
   * answer). Absent means no, as for `showMyShares`: the screen is the
   * host's.
   */
  showAppStore?: boolean;
  /**
   * Draw the surfaces that only mean something for ONE person: API keys,
   * Recent, Starred, Shared with me. False when the caller is an app token —
   * a host proxy's shared credential, where "your keys" would be the proxy's
   * own and "your Recent" would be the token owner's history shown to a
   * stranger (see ExplorerConfig.callerKind).
   *
   * ⚠ This is a KIND check, not the role check the comment above forbids, and
   * it is not the whole panel: Upload, the storages, Trash and "How to
   * connect" stay — an embed's users still upload and still mount. An embedder
   * who wants no panel at all already has `sideNav: false`.
   */
  showIdentitySurfaces?: boolean;
  /** The person turned "Show recent files" off (lib/recentShown). */
  hideRecent?: boolean;
  /** RBAC/root state — false hides the write affordances. */
  canWrite?: boolean;
  locale: LocaleCode;
  /* === surucu:d1 — the shell ========================================== */
  /**
   * ⚠ There is no `newMenu` prop any more. The two-button block (Upload as the
   * primary, New folder one step quieter) is gone and the "+ New" menu is what
   * this panel draws, everywhere — it is the shell, not a profile. Nothing was
   * removed: the menu holds what the explorer could already do — upload files,
   * make a folder (the modal offers the encrypted variant from inside itself),
   * and ask somebody else for files.
   *
   * There is no "Upload folder" entry here. A folder DROPPED onto the
   * explorer is made again, folders and all (FileExplorer uploadDrop,
   * lib/dropUpload, #94); a picker for a whole folder would have to go the
   * same way, never through the flat `File[]` upload - an entry that quietly
   * flattens someone's folder into one heap is worse than no entry.
   */
  /** Offer "Request files" in that menu — a folder we may write to and share. */
  canRequestFiles?: boolean;
  /**
   * May this account make file requests at all here (`share.upload_links`)?
   * `false` drops the row — like every action the account's role does not
   * allow, it is not offered — where `canRequestFiles` only greys it for a
   * folder that cannot take one. Absent = allowed: the server decides.
   */
  requestFilesAllowed?: boolean;
  /**
   * belge:n1 — offer "New document" in that menu. False on a server that
   * publishes no `newdoc_types`, and on one where every type it publishes
   * needs an editor service this deployment has not got.
   */
  canNewDocument?: boolean;
  /** Offer "Import from Nextcloud" in that menu (`capabilities.imports`). */
  canImport?: boolean;
  /**
   * The storage line, as `lib/storageLine` decided it. Null (the default)
   * renders nothing at all.
   *
   * ⚠ Which number it is depends on the person, and the label covers both:
   * with a quota, their own uploads against it ("X of Y"); without one, the
   * size of the drives listed above — the figure Home's cards print, in the
   * same sentence. `partial` makes that size a lower bound ("at least X").
   * The mockup labels it with one drive's name; the line may sum several, so
   * the label says "Storage" and the drive names stay out of it.
   */
  quota?: { used: number; total: number; unlimited: boolean; partial?: boolean } | null;
  /** Resolved theme — the teleported New menu leaves the `.fe` variable scope. */
  theme?: ThemeMode;
  /**
   * App plugins — the `home` views, one row each under "Apps". Empty or
   * absent hides the section entirely: a heading over nothing is a promise
   * the deployment cannot keep.
   */
  apps?: NavApp[];
}>(), {
  // An absent Boolean prop is `false` in Vue; this one defaults to ON — a
  // host that says nothing lets the server decide.
  requestFilesAllowed: true,
});

const emit = defineEmits<{
  (e: 'toggle'): void;
  (e: 'open-view', view: NavDest): void;
  (e: 'open-tag', tag: string, kind: TagKind): void;
  (e: 'open-storage', name: string): void;
  (e: 'open-root'): void;
  (e: 'upload'): void;
  (e: 'new-folder'): void;
  (e: 'new-document'): void;
  (e: 'import-cloud'): void;
  (e: 'open-connections'): void;
  (e: 'open-tokens'): void;
  /**
   * "My shares" — the public links THIS person handed out.
   *
   * ⚠ Unlike every other row in the views group, it does not change the
   * listing: the screen lives in the HOST (the SPA's `my-shares` route), so
   * the panel can only announce the intent and the host decides where it
   * lands. A host with no such screen does not listen, and nothing here
   * pretends otherwise.
   */
  (e: 'open-my-shares'): void;
  /** #162 - the "App store" row: the host opens its store screen. */
  (e: 'open-app-store'): void;
  /** App plugins — an "Apps" row: open that `home` view. */
  (e: 'open-app', key: string): void;
  /* surucu:d1 — "Request files": the access modal on THIS folder, drop tab. */
  (e: 'request-files'): void;
  /**
   * #57 — the storages were reordered: a drag, "Move up/down" or "Sort by
   * name". Carries the WHOLE new order as storage keys (`uid`, else the name);
   * `[]` is "Use default order". The host stores it (`lib/storageOrder`).
   */
  (e: 'reorder-storages', keys: string[]): void;
  /** Drawer scrim / Esc — narrow mode only. */
  (e: 'close'): void;
}>();

const { t, formatSize, dir } = useLocale(() => props.locale);

// In drawer mode "expanded" is the only meaningful state: a rail inside an
// overlay would be an overlay that shows nothing but icons while covering the
// listing anyway.
const showLabels = computed(() => props.expanded || !!props.narrow);

const sharedSet = computed(() => new Set(props.sharedStorages ?? []));

/** The views that answer "what did *I* do" — dropped for an app token. */
const IDENTITY_VIEWS = new Set<string>(['recent', 'starred', 'shared', 'drafts']);

/**
 * gorunum:v3-shell — the destinations, and their ORDER.
 *
 * Home · My files · Shared with me · Recent · Starred · Trash. The order is
 * not a taste: it runs from the widest answer to the narrowest — everything
 * you have, then your own tree, then somebody else's, then two slices of your
 * own, then what you threw away. The panel used to open with Recent, which
 * put a slice of the tree above the tree.
 *
 * ⚠⚠ "My files" is drawn ONLY where it can honestly mean "my files" — a
 * deployment whose caller can see at most ONE storage. There it opens that
 * storage's root and the label is the truth (measured: `soleStorageName` in
 * FileExplorer sends `load('')` straight to the storage, so the row lands on
 * the file list, exactly as the reference build's own "My files" does).
 *
 * With SEVERAL storages it cannot mean that, and what it actually did was open
 * the multi-storage root — a listing OF THE DRIVES. Owner, 2026-09-13: "my
 * files kısmında yüklediğimiz dosyalar gelmesi lazım ama onun yerine storages
 * gösteren ana bölge geliyor… direk silebiliriz." Three reasons it goes rather
 * than gets repointed:
 *
 *   1. it was the THIRD copy of that list. Home's "Storages" section draws the
 *      same drives as cards with a size caption, and this panel's own STORAGES
 *      group draws them one click away — and all three are on screen together.
 *      "Aynı işlevi yapan iki buton olmaması lazım."
 *   2. it was the worst of the three. The drives are synthesized rows, so the
 *      listing shows them under Type / Modified / Size columns that are all
 *      "—", owner "System", and with no filter row at all.
 *   3. nothing is stranded. Measured in the browser: the breadcrumb's house
 *      crumb (`crumbs[0]`, `adapterPath: ''`) and Alt+↑ from a storage root
 *      both land on exactly that listing, and both leave the panel in the same
 *      state this row used to.
 *
 * ⚠ `<= 1`, not `=== 1`: a caller who can see NO storage keeps the row, so an
 * account with nothing mounted still has a door back to the root listing and
 * its "no storages" message, rather than a panel of views with no files in it.
 * ⚠ It is still not an identity view — where it IS drawn it stays drawn for an
 * app token, which has no Recent and no Starred to escape through.
 */
const views = computed(() => {
  const list: Array<{ key: NavDest; label: string }> = [
    { key: 'home', label: t('sidenav.home') },
    ...(props.storages.length <= 1
      ? [{ key: 'myfiles' as NavDest, label: t('sidenav.myfiles') }]
      : []),
    { key: 'shared', label: t('sidenav.shared') },
    ...(props.hideRecent ? [] : [{ key: 'recent' as NavDest, label: t('sidenav.recent') }]),
    { key: 'starred', label: t('sidenav.starred') },
  ];
  // Drafts (issue #71): beside Trash, the other place a document waits.
  if (props.draftsVisible) list.push({ key: 'drafts', label: t('sidenav.drafts') });
  if (props.trashVisible !== false) list.push({ key: 'trash', label: t('sidenav.trash') });
  // Filtered at the end rather than built conditionally: Trash is shared by
  // everyone and the list keeps growing, so one rule at the bottom beats a
  // condition wrapped around each entry.
  if (props.showIdentitySurfaces === false) return list.filter((v) => !IDENTITY_VIEWS.has(v.key));
  return list;
});

const writable = computed(() => props.canWrite !== false);

/** App plugins — the "Apps" rows, with a glyph the icon library knows. */
const appRows = computed(() =>
  (props.apps ?? []).map((a) => ({
    ...a,
    svg: actionIconSvg(a.icon && actionIconSvg(a.icon) !== '' ? a.icon : 'plugin'),
  })),
);

/**
 * The storage the listing is in is mounted read-only. Its "+ New" menu is not
 * disabled but GONE: on a read-only mount there is no folder where any of
 * its rows could ever work, and a disabled menu invites the question a menu
 * cannot answer. The row itself says why — see the tag on it (issue #30).
 */
const activeReadOnly = computed(
  () => !!props.activeStorage && props.storages.some((s) => s.name === props.activeStorage && s.readOnly === true),
);

/**
 * The Trash is read-only in the same sense, and gets the same answer: no
 * "+ New". It used to stand there with every row greyed (QA, 2026-09-21) —
 * nothing is ever made inside the Trash, so a menu of things you cannot make
 * there only asks a question it cannot answer.
 */
const newShown = computed(() => !activeReadOnly.value && props.activeView !== 'trash');

/**
 * Which row reads as the one you are standing on.
 *
 * Every view answers for itself. "My files" is the exception, because it has
 * no view value to compare against: it is lit when the explorer is showing the
 * ROOT of the tree and nothing else — no virtual view, and no storage opened,
 * which is the state where the storage rows below all read as inactive too.
 * Inside a storage the storage's own row is the active one, so lighting both
 * would claim the selection is in two places.
 */
/**
 * A row's name as it is announced: its label, and for Drafts the count the
 * badge draws — the badge itself is aria-hidden, so a screen reader hears
 * "Drafts, 3 drafts" once rather than a stray number.
 */
function viewLabel(v: { key: NavDest; label: string }): string {
  const n = props.draftCount ?? 0;
  if (v.key !== 'drafts' || n <= 0) return v.label;
  return `${v.label}, ${t('sidenav.drafts.count', { n })}`;
}

function isActiveDest(key: NavDest): boolean {
  if (key === 'myfiles') return !props.activeView && !props.activeStorage;
  return props.activeView === key;
}

/* === etiket:t1 — an unbounded list in a fixed panel ====================
 * A user with sixty tags must not push Storages and Connections off the
 * bottom of the panel, and must not be handed sixty identical glyphs on a
 * 56px rail either.
 *
 *   expanded / drawer → the first TAG_PEEK, then "Show all (N)". Both states
 *                       scroll (.fe-sidenav__scroll), so this is about the
 *                       sections BELOW staying reachable, not about overflow.
 *   rail             → ONE "Tags" button that opens the panel. Sixty rail
 *                       icons would be sixty copies of the same glyph with no
 *                       label — the rail's contract is "every destination one
 *                       click away", and this keeps it with one click more.
 */
const TAG_PEEK = 8;
const tagsExpanded = ref(false);
const allTags = computed(() => props.tags ?? []);
/* etiket:k2 (v0.43.0) — the list is two GROUPS, Personal then Team, each under
 * its own caption with the kind's glyph, and each row repeats the glyph. Until
 * this release there was one kind, shared with every account on the server,
 * and the panel never said so (tester, 2026-09-22). The peek applies per
 * group: sixty personal tags must not push the team's off the panel. */
const tagGroups = computed(() =>
  (['personal', 'team'] as TagKind[])
    .map((kind) => {
      const list = allTags.value.filter((tag) => tag.kind === kind);
      return { kind, list, visible: tagsExpanded.value ? list : list.slice(0, TAG_PEEK) };
    })
    .filter((g) => g.list.length > 0),
);
const hiddenTagCount = computed(() =>
  tagGroups.value.reduce((n, g) => n + g.list.length - g.visible.length, 0),
);
const anyGroupLong = computed(() => tagGroups.value.some((g) => g.list.length > TAG_PEEK));

function tagIsActive(tag: TagItem): boolean {
  if (props.activeView !== 'tag' || props.activeTag !== tag.name) return false;
  return !props.activeTagKind || props.activeTagKind === tag.kind;
}
/* The section is rendered as soon as the panel knows there ARE tags, and also
 * once the answer came back empty — an empty section that says why is how a
 * user learns the feature exists at all. It stays hidden only while the first
 * answer is still in flight. */
const showTags = computed(() => !!props.tagsLoaded || allTags.value.length > 0);

/* === surucu:d1 — the "+ New" menu ====================================
 * One primary action instead of two buttons, the shape the reporter drew and
 * the shape Drive/FileRun/Nextcloud share. It is the SAME ContextMenu the
 * right-click menu uses — teleported to <body>, so the panel's own scroll
 * container cannot clip it, and one keyboard/focus behaviour for both. */
const newBtnEl = ref<HTMLElement | null>(null);
const newMenuRef = ref<InstanceType<typeof ContextMenu> | null>(null);

const newActions = computed<ContextAction[]>(() => {
  const list: ContextAction[] = [
    /* ⚠ NO `icon:` on any of these three, and that is the fix rather than an
       omission. `ContextMenu.iconFor` resolves `actionIconSvg(a.icon || a.key)`,
       so an `icon` string is an OVERRIDE — and `'⬆'` / `'📁'` / `'🔗'` are not
       keys, so the lookup missed, the component fell through to its literal
       branch and printed the emoji. Meanwhile `new-document`, which carries no
       override, resolved by key and drew a proper glyph: one menu, two icon
       systems, three rows apart. All three keys have had stroked glyphs in
       `lib/actionIcons.ts` the whole time (`upload`, `new-folder`,
       `request-files`); dropping the override is what reaches them.
       ⚠ Emoji in markup is forbidden here for a reason that is visible in this
       very menu: they are rendered by whatever font the OS ships, so the row
       came out flat-grey on one machine and full-colour on another, at a weight
       that matched nothing beside it. */
    { key: 'upload', label: t('drive.new.upload'), disabled: !writable.value },
    { key: 'new-folder', label: t('drive.new.folder'), disabled: !writable.value },
  ];
  // belge:n1 — DROPPED rather than disabled when unavailable, unlike
  // "Request files": a disabled row invites the question "why?" and cannot
  // answer it. The dialog behind it explains what is missing; a greyed row
  // in a menu has nowhere to say so.
  if (props.canNewDocument) {
    list.push({ key: 'new-document', label: t('drive.new.document'), disabled: !writable.value });
  }
  // Only when there is a real folder to hang a drop link on. Rendered as a
  // disabled row rather than dropped, so the menu does not change height
  // between folders — a menu whose items move is a menu people misclick.
  // ⚠ Except when the account may not make file requests at all
  // (`share.upload_links`): then it is not offered, like every other action
  // the role does not allow. It used to stay, and the server said no.
  if (props.requestFilesAllowed !== false) {
    list.push({ divider: true, key: 'new-sep', label: '' });
    list.push({
      key: 'request-files',
      label: t('drive.new.request'),
      disabled: !props.canRequestFiles,
    });
  }
  // Never greyed: it asks where the files go, so the folder on screen does
  // not have to be one the person may write to.
  if (props.canImport) {
    list.push({ divider: true, key: 'import-sep', label: '' });
    list.push({ key: 'import-cloud', label: t('drive.new.import'), testid: 'new-import' });
  }
  return list;
});

function openNewMenu() {
  const r = newBtnEl.value?.getBoundingClientRect();
  newMenuRef.value?.show(
    // ⚠ RTL: hangs from the pill's START edge (its right side in RTL).
    { clientX: r ? inlineStartX(r, dir.value) : 0, clientY: r ? r.bottom + 6 : 0 } as MouseEvent,
    [],
  );
}

function onNewSelect(a: ContextAction) {
  if (a.key === 'upload') emit('upload');
  else if (a.key === 'new-document') emit('new-document');
  else if (a.key === 'new-folder') emit('new-folder');
  else if (a.key === 'request-files') emit('request-files');
  else if (a.key === 'import-cloud') emit('import-cloud');
}

/* === surucu:d1 — the storage line ===================================
 * The size comes from `useLocale.formatSize`, the same call `HomeView` makes
 * for the same `drive.storage.*` string. There was a private byte formatter
 * here with hardcoded English units and its own rounding, so one quota
 * rendered two ways — "9.3 GB" in this rail, "9.31 GB" on the home screen,
 * and "10 GB" in the admin panel that set it. */

const quotaPercent = computed(() => {
  const q = props.quota;
  if (!q || q.unlimited || q.total <= 0) return 0;
  return Math.max(0, Math.min(100, Math.round((q.used / q.total) * 100)));
});

const quotaText = computed(() => {
  const q = props.quota;
  if (!q) return '';
  if (q.unlimited || q.total <= 0) {
    // The drives' size — said as Home's card says it (HomeView.storageCaption).
    return q.partial
      ? t('drive.storage.used_partial', { used: formatSize(q.used) })
      : t('drive.storage.used_unlimited', { used: formatSize(q.used) });
  }
  return t('drive.storage.used', { used: formatSize(q.used), total: formatSize(q.total) });
});

/** Only the drawer draws this control now (see the template). */
const toggleLabel = computed(() => t('sidenav.close'));

/* === #57 — reordering the storages ======================================
 * "Is it possible to implement sorting or even better — manual reordering for
 * sidebar Storages?" Three doors to one verb, each announcing the WHOLE new
 * order through `reorder-storages` (the explorer stores it, `lib/storageOrder`):
 *
 *   · drag a row (mouse or pen: once it has travelled DRAG_SLOP; a finger:
 *     after a long press, so a finger that only wanted to scroll the panel
 *     scrolls it);
 *   · the row's menu — right click, a finger's long press lifted without
 *     moving, or Shift+F10 / the Menu key on a focused row: Move up, Move
 *     down, Sort by name, Use default order. This is the keyboard's way in, and
 *     the way for anybody who cannot drag;
 *   · "Sort by name" is part of that menu and WRITES an order — there is no
 *     sort mode that could disagree with the hand-made one.
 *
 * ⚠ With fewer than two storages there is nothing to order: no menu, no drag,
 * and the browser's own context menu is left alone. */
const canReorder = computed(() => props.storages.length > 1);

/** The row buttons, by storage key — for focus after a move and for the drop geometry. */
const rowEls = new Map<string, HTMLElement>();
function setRowEl(key: string, el: unknown) {
  if (el instanceof HTMLElement) rowEls.set(key, el);
  else rowEls.delete(key);
}
const navEl = ref<HTMLElement | null>(null);

const storageMenuRef = ref<InstanceType<typeof ContextMenu> | null>(null);
/** The storage whose menu is open. */
const menuKey = ref('');
/** Opened by a finger: the menu comes up as the bottom sheet the file rows use. */
const menuSheet = ref(false);

function indexOfKey(key: string): number {
  return props.storages.findIndex((s) => storageOrderKey(s) === key);
}

const storageActions = computed<ContextAction[]>(() => {
  const i = indexOfKey(menuKey.value);
  const n = props.storages.length;
  const current = props.storages.map(storageOrderKey);
  const sorted = sortStoragesByName(props.storages);
  const alreadySorted = sorted.every((k, j) => k === current[j]);
  return [
    {
      key: 'storage-move-up',
      icon: 'move-up',
      label: t('sidenav.storage.moveUp'),
      disabled: i <= 0,
      testid: 'sidenav-storage-move-up',
    },
    {
      key: 'storage-move-down',
      icon: 'move-down',
      label: t('sidenav.storage.moveDown'),
      disabled: i < 0 || i >= n - 1,
      testid: 'sidenav-storage-move-down',
    },
    { divider: true, key: 'storage-order-sep', label: '' },
    {
      key: 'storage-sort-name',
      icon: 'sort-name',
      label: t('sidenav.storage.sortName'),
      disabled: alreadySorted,
      // ⚠ A greyed row says why, or it reads as broken (ContextAction.title).
      title: alreadySorted ? t('sidenav.storage.sortName.done') : undefined,
      testid: 'sidenav-storage-sort-name',
    },
    {
      // "Use default order": drop the person's own order and fall back to the
      // administrator's (or, with none, the host's). Not "Reset": nothing of
      // the default is being reset, the person's order is being let go.
      key: 'storage-default-order',
      icon: 'reset-order',
      label: t('sidenav.storage.defaultOrder'),
      disabled: !props.storageOrderCustom,
      title: props.storageOrderCustom ? undefined : t('sidenav.storage.defaultOrder.none'),
      testid: 'sidenav-storage-default-order',
    },
  ];
});

/**
 * Open a storage row's menu. `at` is the pointer; without one (the keyboard,
 * a finger) the menu hangs from the row's start edge, like "+ New" does.
 */
function openStorageMenu(s: NavStorage, at: { clientX: number; clientY: number } | null, sheet = false) {
  if (!canReorder.value) return;
  const key = storageOrderKey(s);
  menuKey.value = key;
  menuSheet.value = sheet;
  let point = at;
  if (!point) {
    const r = rowEls.get(key)?.getBoundingClientRect();
    point = r ? { clientX: inlineStartX(r, dir.value), clientY: r.bottom + 4 } : { clientX: 0, clientY: 0 };
  }
  void storageMenuRef.value?.show(point, []);
}

function onStorageContextMenu(s: NavStorage, ev: MouseEvent) {
  if (!canReorder.value) return;
  ev.preventDefault();
  // ⚠⚠ Stopped HERE: FileExplorer's root answers every contextmenu that
  // reaches it with the blank-canvas menu, whose backdrop then lands on top
  // of this one and swallows every click (measured, e2e 158).
  ev.stopPropagation();
  // A finger's long press: the gesture decides — lifted where it was, it opens
  // the menu (onStoragePointerUp); moved, it drags. The browser's own
  // long-press event would otherwise open it under the moving finger.
  if (reorder.touchActive()) return;
  openStorageMenu(s, { clientX: ev.clientX, clientY: ev.clientY });
}

/**
 * ⚠ The browser can answer the SAME gesture with a `contextmenu` of its own,
 * AFTER this component has already opened the menu — and the menu's backdrop
 * closes on a contextmenu ("a right click outside closes me"), so the menu
 * would shut the moment it opened:
 *
 *   · the keyboard: on Windows the Menu key raises one when the key is
 *     RELEASED, aimed at whatever has focus — by then the menu's first entry.
 *     Preventing the keydown does not stop it.
 *   · a finger: a browser that shows its context menu on the long TAP (the
 *     finger lifting) aims it at the point under the finger — by then the
 *     sheet's backdrop. (One that shows it while the finger is still down
 *     aims it at the row, where `onStorageContextMenu` ignores it.)
 *
 * Neither is reproducible headless — Playwright's keys never reach the
 * system, and its touch emulation sends no long-tap contextmenu — so the unit
 * tests dispatch both echoes themselves. (What the emulation DOES send after a
 * held finger, an emulated click, is `useReorderDrag`'s to cancel.) For the
 * next second the one contextmenu that lands inside a menu (or, for a finger,
 * anywhere — the lifted finger is not a right click) is that echo, and it is
 * swallowed before anything sees it.
 */
let echoOff: (() => void) | null = null;
function swallowMenuEcho(anywhere = false) {
  echoOff?.();
  const swallow = (ev: Event) => {
    const target = ev.target as Element | null;
    const inMenu = typeof target?.closest === 'function' && !!target.closest('.fe-ctx-backdrop');
    if (!anywhere && !inMenu) return;
    ev.preventDefault();
    ev.stopPropagation();
    off();
  };
  const timer = setTimeout(() => off(), 1000);
  function off() {
    clearTimeout(timer);
    window.removeEventListener('contextmenu', swallow, true);
    echoOff = null;
  }
  window.addEventListener('contextmenu', swallow, true);
  echoOff = off;
}
onBeforeUnmount(() => echoOff?.());

function onStorageKeydown(s: NavStorage, ev: KeyboardEvent) {
  if (ev.key !== 'ContextMenu' && !(ev.key === 'F10' && ev.shiftKey)) return;
  if (!canReorder.value) return;
  ev.preventDefault();
  ev.stopPropagation();
  swallowMenuEcho();
  openStorageMenu(s, null);
}

/** Announce an order, then put focus back on the row that moved. */
async function commitOrder(keys: string[] | null, focusKey: string) {
  if (keys === null) return;
  emit('reorder-storages', keys);
  // ⚠ The row's element is MOVED in the DOM by the re-render (the list is
  // keyed), and a node that is moved loses focus — the menu's own focus
  // restore ran before the move. Without this a keyboard user who pressed
  // "Move down" would find focus on <body>.
  await nextTick();
  rowEls.get(focusKey)?.focus();
}

function onStorageMenuSelect(a: ContextAction) {
  const key = menuKey.value;
  if (a.key === 'storage-move-up') void commitOrder(moveStorage(props.storages, key, -1), key);
  else if (a.key === 'storage-move-down') void commitOrder(moveStorage(props.storages, key, 1), key);
  else if (a.key === 'storage-sort-name') void commitOrder(sortStoragesByName(props.storages), key);
  else if (a.key === 'storage-default-order') void commitOrder([], key);
}

/* ── the drag ────────────────────────────────────────────────────────────
 * The gesture is `useReorderDrag`'s — the same one the admin Storages table
 * drags its rows with. A finger long-presses a row (a finger that only wanted
 * to scroll the panel scrolls it); lifted where it was, that long press is the
 * row's menu, as the bottom sheet. */
const reorder = useReorderDrag({
  keys: () => props.storages.map(storageOrderKey),
  rowEl: (key) => rowEls.get(key),
  scroller: () => navEl.value?.querySelector('.fe-sidenav__scroll'),
  onDrop: (key, gap) => void commitOrder(dropStorageAt(props.storages, key, gap), key),
  onHold: (key) => {
    const s = props.storages.find((x) => storageOrderKey(x) === key);
    if (!s) return;
    swallowMenuEcho(true);
    openStorageMenu(s, null, true);
  },
});
const { dragKey, dropGap, reordering, onClickCapture: onStorageClickCapture } = reorder;

function onStoragePointerDown(s: NavStorage, ev: PointerEvent) {
  if (!canReorder.value) return;
  reorder.onPointerDown(storageOrderKey(s), ev);
}
</script>

<template>
  <nav
    ref="navEl"
    class="fe-sidenav"
    :class="{
      'fe-sidenav--rail': !expanded && !narrow,
      'fe-sidenav--drawer': narrow,
      'fe-sidenav--reordering': reordering /* #57 */,
    }"
    role="navigation"
    :aria-label="t('sidenav.title')"
    data-testid="sidenav"
  >
    <!-- gorunum:v3-shell — the panel's own edge control is now the DRAWER's
         close button and nothing else.
         ⚠ At 560px and up it is gone, deliberately: the collapse button lives
         at the far left of the top bar (`.fe-toolbar__brand`), above the panel
         rather than inside it, which is where the reference puts it and where
         it still exists when the panel is a 56px rail. Two buttons for one
         verb, one of them inside the thing it collapses, was the duplicate
         this removed. At 390px the panel is an overlay ON TOP of the files, so
         it keeps a dismiss of its own — the same reason a dialog has one. -->
    <div v-if="narrow" class="fe-sidenav__head">
      <button
        type="button"
        class="fe-sidenav__toggle"
        :aria-expanded="showLabels"
        :title="toggleLabel"
        :aria-label="toggleLabel"
        data-testid="sidenav-toggle"
        @click="emit('close')"
      >
        <svg
          class="fe-ficon"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          stroke-width="1.8"
          stroke-linecap="round"
          stroke-linejoin="round"
          aria-hidden="true"
          focusable="false"
        >
          <path d="M6 6l12 12M18 6L6 18" />
        </svg>
      </button>
    </div>

    <!-- Primary action. Making something is what people come to this panel to
         do, so it reads as the main button rather than one toolbar icon among
         fourteen. -->
    <!-- Rendered even with nowhere to write, and disabled instead. A block
         that appears and disappears makes every row below it jump by 90px each
         time the user opens a view, which reads as the panel reloading. -->
    <div class="fe-sidenav__primary">
      <!-- surucu:d1 — ONE primary action, the shape #14's mockups draw, in
           every profile and every embed. The two-button block that used to
           stand here behind `v-if="!newMenu"` (Upload + New folder) is gone:
           both verbs are the first two rows of this menu. -->
      <button
        v-if="newShown"
        ref="newBtnEl"
        type="button"
        class="fe-sidenav__new"
        aria-haspopup="menu"
        :title="t('drive.new')"
        :aria-label="t('drive.new')"
        data-testid="sidenav-new"
        @click="openNewMenu"
      >
        <!-- ⚠⚠ TWO SPANS AND A DIVIDER, NOT A SPLIT BUTTON. The reference draws
             a label half, a hairline and a chevron half; the owner asked twice
             for the chevron ("new tuşunun yanına caret koymamışsın, onu koymanı
             istiyorum") because a button that opens a menu has to look like
             one. But it stays ONE `<button aria-haspopup="menu">`: a real split
             button needs two focusable regions with two different actions, and
             here both halves do the same thing. Copying the shape without
             copying the mechanism is deliberate — two tab stops that lead to
             one menu is a keyboard user counting controls that do not exist.
             ⚠ The divider is `aria-hidden` decoration; it is 16px inset inside
             a 34px pill, not full height, or it reads as a seam between two
             buttons — which is exactly the thing this is not. -->
        <span class="fe-sidenav__new-main">
          <svg
            class="fe-ficon"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="2"
            stroke-linecap="round"
            aria-hidden="true"
            focusable="false"
          >
            <path d="M12 5v14M5 12h14" />
          </svg>
          <span v-if="showLabels" class="fe-sidenav__text">{{ t('drive.new') }}</span>
        </span>
        <span v-if="showLabels" class="fe-sidenav__new-rule" aria-hidden="true"></span>
        <span v-if="showLabels" class="fe-sidenav__new-caret" aria-hidden="true">
          <svg
            class="fe-ficon"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="2"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
            focusable="false"
          >
            <path d="M7 10l5 5 5-5" />
          </svg>
        </span>
      </button>
    </div>

    <div class="fe-sidenav__scroll">
      <ul class="fe-sidenav__group" :aria-label="t('sidenav.views')">
        <template v-for="v in views" :key="v.key">
          <li>
            <button
              type="button"
              class="fe-sidenav__item"
              :class="{ 'is-active': isActiveDest(v.key) }"
              :aria-current="isActiveDest(v.key) ? 'page' : undefined"
              :title="viewLabel(v)"
              :aria-label="viewLabel(v)"
              :data-testid="`sidenav-view-${v.key}`"
              @click="emit('open-view', v.key)"
            >
              <svg
                class="fe-ficon"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="1.8"
                stroke-linecap="round"
                stroke-linejoin="round"
                aria-hidden="true"
                focusable="false"
              >
                <template v-if="v.key === 'home'">
                  <path d="M4 10.5L12 4l8 6.5" />
                  <path d="M6 9.8V19a1 1 0 0 0 1 1h10a1 1 0 0 0 1-1V9.8" />
                  <path d="M10 20v-5.5h4V20" />
                </template>
                <template v-else-if="v.key === 'myfiles'">
                  <path d="M3.5 7.5A1.5 1.5 0 0 1 5 6h4l2 2.5h8A1.5 1.5 0 0 1 20.5 10v7.5A1.5 1.5 0 0 1 19 19H5a1.5 1.5 0 0 1-1.5-1.5z" />
                </template>
                <template v-else-if="v.key === 'recent'">
                  <circle cx="12" cy="12" r="8.5" />
                  <path d="M12 7.5V12l3 2" />
                </template>
                <template v-else-if="v.key === 'starred'">
                  <path d="M12 4l2.4 4.9 5.4.8-3.9 3.8.9 5.4-4.8-2.5-4.8 2.5.9-5.4-3.9-3.8 5.4-.8z" />
                </template>
                <template v-else-if="v.key === 'shared'">
                  <circle cx="17.5" cy="6.5" r="2.5" />
                  <circle cx="6.5" cy="12" r="2.5" />
                  <circle cx="17.5" cy="17.5" r="2.5" />
                  <path d="M8.8 10.8l6.4-3.2M8.8 13.2l6.4 3.2" />
                </template>
                <template v-else-if="v.key === 'drafts'">
                  <path d="M13.5 4H7a1.5 1.5 0 0 0-1.5 1.5v13A1.5 1.5 0 0 0 7 20h10a1.5 1.5 0 0 0 1.5-1.5V9z" />
                  <path d="M13.5 4v5h5" />
                  <path d="M9 15.5l4.8-4.8 1.7 1.7-4.8 4.8H9z" />
                </template>
                <template v-else>
                  <path d="M4.5 7h15" />
                  <path d="M9.5 7V5.2A1.2 1.2 0 0 1 10.7 4h2.6a1.2 1.2 0 0 1 1.2 1.2V7" />
                  <path d="M6.5 7l.9 11.1A1.4 1.4 0 0 0 8.8 19.4h6.4a1.4 1.4 0 0 0 1.4-1.3L17.5 7" />
                </template>
              </svg>
              <span v-if="showLabels" class="fe-sidenav__text">{{ v.label }}</span>
              <!-- Drafts (issue #71): how many, as a count — never a
                   notification. On the rail it sits on the icon's corner. -->
              <span
                v-if="v.key === 'drafts' && (draftCount ?? 0) > 0"
                class="fe-sidenav__count"
                :class="{ 'fe-sidenav__count--rail': !showLabels }"
                aria-hidden="true"
                data-testid="sidenav-drafts-count"
              >{{ draftCount }}</span>
            </button>
          </li>

          <!-- paylas:m1 — "My shares", directly under "Shared with me".
               The pair is one question asked in both directions: what other
               people handed to me, and what I handed out. A person hunting for
               a link they minted looks where the sharing rows are, not under
               Connections — that group is the one-time setup corner (how to
               mount this, which API keys exist), and burying a daily lookup in
               it is how a screen stays undiscovered.

               ⚠ Anchored to the 'shared' row rather than appended to the group:
               it has to sit BESIDE its mirror, and `views` may or may not carry
               "My files" above it. That anchoring also carries the app-token
               rule for free — `views` drops the identity rows for an app token,
               so "Shared with me" goes and this row goes with it, which is
               right: an app token is not a person and has shared nothing.

               ⚠ It emits rather than navigates. The destination is a host
               route, not a listing this panel can open — which is exactly why
               `showMyShares` gates it and why that gate is OFF unless a host
               asks. In an embed (`<filex-explorer>` on work.example.com, in the
               fishapp, on fm.example.com) nothing listens for `open-my-shares`, so
               an ungated row would be the one entry in this panel that draws,
               takes a click and leads nowhere. Every other row is either
               handled inside FileExplorer or gated by a flag of its own
               (`trashVisible`, `showConnections`); this one now is too. -->
          <li v-if="v.key === 'shared' && showMyShares">
            <button
              type="button"
              class="fe-sidenav__item"
              :title="t('sidenav.myshares')"
              :aria-label="t('sidenav.myshares')"
              data-testid="sidenav-my-shares"
              @click="emit('open-my-shares')"
            >
              <!-- A chain link, against the three-node graph the row above
                   draws: what leaves here is a URL. -->
              <svg
                class="fe-ficon"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="1.8"
                stroke-linecap="round"
                stroke-linejoin="round"
                aria-hidden="true"
                focusable="false"
              >
                <path d="M10 13.5a4.5 4.5 0 0 0 6.8.5l2.7-2.7a4.5 4.5 0 0 0-6.36-6.36L11.6 6.5" />
                <path d="M14 10.5a4.5 4.5 0 0 0-6.8-.5l-2.7 2.7a4.5 4.5 0 0 0 6.36 6.36l1.53-1.53" />
              </svg>
              <span v-if="showLabels" class="fe-sidenav__text">{{ t('sidenav.myshares') }}</span>
            </button>
          </li>
        </template>
      </ul>

      <!-- #224 — saved searches, the account's own. On the rail they collapse
           to one button that opens the panel, as the tags below do: a row
           of identical magnifiers with no names is no way to tell them apart. -->
      <div v-if="folders?.rows.value.length" class="fe-sidenav__section">
        <template v-if="showLabels">
          <p class="fe-sidenav__heading">{{ t('palette.saved') }}</p>
          <ul class="fe-sidenav__group" :aria-label="t('palette.saved')">
            <li v-for="row in folders.rows.value" :key="row.id">
              <button type="button" class="fe-sidenav__item"
                      :class="{ 'is-active': activeView === 'search' && folders.activeId.value === row.id }"
                      :aria-current="activeView === 'search' && folders.activeId.value === row.id ? 'page' : undefined"
                      :title="row.query" data-testid="sidenav-saved-search" @click="folders.open(row)">
                <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">
                  <circle cx="10" cy="10" r="7" /><path d="m15 15 6 6" />
                </svg>
                <span class="fe-sidenav__text">{{ row.name }}</span>
              </button>
            </li>
          </ul>
        </template>
        <template v-else>
          <hr class="fe-sidenav__rule" aria-hidden="true" />
          <ul class="fe-sidenav__group" :aria-label="t('palette.saved')">
            <li>
              <button
                type="button"
                class="fe-sidenav__item"
                :class="{ 'is-active': activeView === 'search' }"
                :title="t('palette.saved')"
                :aria-label="t('palette.saved')"
                data-testid="sidenav-saved-rail"
                @click="emit('toggle')"
              >
                <svg class="fe-ficon" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true" focusable="false">
                  <circle cx="10" cy="10" r="7" /><path d="m15 15 6 6" />
                </svg>
              </button>
            </li>
          </ul>
        </template>
      </div>

      <!-- etiket:t1 — Tags. Between the views and the storages because a tag
           IS a view (a listing with no folder behind it), not a place files
           live. On the rail it collapses to one button that opens the panel:
           sixty tags would otherwise be sixty copies of one glyph with no
           label, and the rail's promise is that every destination stays one
           click away. -->
      <div v-if="showTags" class="fe-sidenav__section">
        <template v-if="showLabels">
          <p class="fe-sidenav__heading">{{ t('sidenav.tags') }}</p>
          <template v-for="g in tagGroups" :key="g.kind">
            <!-- etiket:k2 — whose tags these are, in words and in the glyph
                 every tag chip carries. -->
            <p class="fe-sidenav__subheading" :data-testid="`sidenav-tags-${g.kind}`">
              <TagKindIcon :kind="g.kind" :size="12" />
              <span>{{ t(`sidenav.tags.${g.kind}`) }}</span>
            </p>
            <ul
              class="fe-sidenav__group"
              :aria-label="`${t('sidenav.tags')} - ${t(`sidenav.tags.${g.kind}`)}`"
            >
              <li v-for="tag in g.visible" :key="`${tag.kind}:${tag.name}`">
                <button
                  type="button"
                  class="fe-sidenav__item fe-sidenav__item--tag"
                  :class="{ 'is-active': tagIsActive(tag) }"
                  :aria-current="tagIsActive(tag) ? 'page' : undefined"
                  :title="t(`tags.chip.${tag.kind}`, { tag: tag.name })"
                  :aria-label="t(`tags.chip.${tag.kind}`, { tag: tag.name })"
                  :data-testid="`sidenav-tag-${tag.name}`"
                  :data-tag-kind="tag.kind"
                  @click="emit('open-tag', tag.name, tag.kind)"
                >
                  <TagKindIcon class="fe-ficon" :kind="tag.kind" :size="16" />
                  <span class="fe-sidenav__text">{{ tag.name }}</span>
                </button>
              </li>
            </ul>
          </template>
          <ul class="fe-sidenav__group" :aria-label="t('sidenav.tags')">
            <!-- Nothing tagged yet: the section stays, and says how tags get
                 made. A section that only exists once you already know the
                 feature teaches nobody. -->
            <li v-if="allTags.length === 0">
              <p class="fe-sidenav__hint">{{ t('sidenav.tags.empty') }}</p>
            </li>
            <li v-if="hiddenTagCount > 0">
              <button
                type="button"
                class="fe-sidenav__more"
                data-testid="sidenav-tags-more"
                @click="tagsExpanded = true"
              >
                {{ t('sidenav.tags.more', { count: hiddenTagCount }) }}
              </button>
            </li>
            <li v-else-if="tagsExpanded && anyGroupLong">
              <button
                type="button"
                class="fe-sidenav__more"
                data-testid="sidenav-tags-less"
                @click="tagsExpanded = false"
              >
                {{ t('sidenav.tags.less') }}
              </button>
            </li>
          </ul>
        </template>
        <template v-else>
          <hr class="fe-sidenav__rule" aria-hidden="true" />
          <ul class="fe-sidenav__group" :aria-label="t('sidenav.tags')">
            <li>
              <button
                type="button"
                class="fe-sidenav__item"
                :class="{ 'is-active': activeView === 'tag' }"
                :title="t('sidenav.tags')"
                :aria-label="t('sidenav.tags')"
                data-testid="sidenav-tags-rail"
                @click="emit('toggle')"
              >
                <svg
                  class="fe-ficon"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  stroke-width="1.8"
                  stroke-linecap="round"
                  stroke-linejoin="round"
                  aria-hidden="true"
                  focusable="false"
                >
                  <path d="M4 4.5h7l9 9-6.5 6.5-9-9z" />
                  <circle cx="8" cy="8.5" r="1.4" />
                </svg>
              </button>
            </li>
          </ul>
        </template>
      </div>

      <div v-if="storages.length" class="fe-sidenav__section">
        <p v-if="showLabels" class="fe-sidenav__heading">{{ t('sidenav.storages') }}</p>
        <hr v-else class="fe-sidenav__rule" aria-hidden="true" />
        <!-- #57 — the rows can be reordered: dragged, or from their own menu
             (right click, a long press, Shift+F10). The drop marker is the
             `is-drop-*` class on the <li> the row would land beside. -->
        <ul
          class="fe-sidenav__group"
          :aria-label="t('sidenav.storages')"
          data-testid="sidenav-storages"
          @click.capture="onStorageClickCapture"
        >
          <li
            v-for="(s, i) in storages"
            :key="s.name"
            :class="{
              'is-drop-before': dropGap === i,
              'is-drop-after': dropGap === storages.length && i === storages.length - 1,
            }"
          >
            <button
              :ref="(el) => setRowEl(storageOrderKey(s), el)"
              type="button"
              class="fe-sidenav__item fe-sidenav__item--storage"
              :class="{
                'is-active': !activeView && activeStorage === s.name,
                'is-dragging': dragKey === storageOrderKey(s),
              }"
              :title="
                sharedSet.has(s.name)
                  ? `${s.label || s.name} - ${t('sidenav.storage.shared')}`
                  : s.label || s.name
              "
              :aria-label="
                sharedSet.has(s.name)
                  ? `${s.label || s.name} - ${t('sidenav.storage.shared')}`
                  : s.label || s.name
              "
              :data-testid="`sidenav-storage-${s.name}`"
              @click="emit('open-storage', s.name)"
              @contextmenu="onStorageContextMenu(s, $event)"
              @keydown="onStorageKeydown(s, $event)"
              @pointerdown="onStoragePointerDown(s, $event)"
            >
              <!-- A granted storage gets a different glyph, not a badge glued
                   into the label: a badge inside the name span changes the
                   row's textContent and breaks every selector that finds a row
                   by its name (measured on the compliance badges, PR #12). -->
              <svg
                class="fe-ficon"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="1.8"
                stroke-linecap="round"
                stroke-linejoin="round"
                aria-hidden="true"
                focusable="false"
              >
                <template v-if="sharedSet.has(s.name)">
                  <path d="M3 8.5A1.5 1.5 0 0 1 4.5 7h5L11 9h8.5A1.5 1.5 0 0 1 21 10.5v7A1.5 1.5 0 0 1 19.5 19h-15A1.5 1.5 0 0 1 3 17.5z" />
                  <circle cx="15.6" cy="13.6" r="1.6" />
                  <circle cx="9.4" cy="15.4" r="1.6" />
                  <path d="M10.9 14.7l3.3-.9" />
                </template>
                <template v-else>
                  <rect x="3" y="5" width="18" height="6" rx="1.6" />
                  <rect x="3" y="13" width="18" height="6" rx="1.6" />
                  <path d="M6.5 8h.01M6.5 16h.01" />
                </template>
              </svg>
              <span v-if="showLabels" class="fe-sidenav__text">{{ s.label || s.name }}</span>
              <span
                v-if="showLabels && sharedSet.has(s.name)"
                class="fe-sidenav__tag"
                role="img"
                :aria-label="t('sidenav.storage.shared')"
                >{{ t('sidenav.storage.shared') }}</span
              >
              <!-- A read-only mount says so on the row, where the user looks
                   for it. The admin list had an "RO" badge; the people it
                   applied to never saw one (issue #30). -->
              <StorageTags
                v-if="showLabels && s.readOnly"
                read-only
                :locale="locale"
                class="fe-sidenav__stags"
                data-testid="sidenav-storage-readonly"
              />
            </button>
          </li>
        </ul>
      </div>

      <!-- App plugins — "Apps": one row per `home` view. Between the storages
           and Connections: an app is a place you go, like a drive, not a
           setting. Hidden entirely when there are none. -->
      <div v-if="appRows.length || showAppStore" class="fe-sidenav__section" data-testid="sidenav-apps">
        <p v-if="showLabels" class="fe-sidenav__heading">{{ t('sidenav.apps') }}</p>
        <hr v-else class="fe-sidenav__rule" aria-hidden="true" />
        <ul class="fe-sidenav__group" :aria-label="t('sidenav.apps')">
          <li v-for="a in appRows" :key="a.key">
            <button
              type="button"
              class="fe-sidenav__item"
              :title="a.label"
              :aria-label="a.label"
              :data-testid="`sidenav-app-${a.key}`"
              @click="emit('open-app', a.key)"
            >
              <!-- eslint-disable-next-line vue/no-v-html -- static markup from lib/actionIcons -->
              <span class="fe-sidenav__appicon" aria-hidden="true" v-html="a.svg"></span>
              <span v-if="showLabels" class="fe-sidenav__text">{{ a.label }}</span>
            </button>
          </li>
          <!-- #162 - the store screen: where a person reads the catalog of the
               stores an administrator turned on and asks for an app. The last
               row of the group: the apps a person has come first. The screen
               is the host's (showAppStore gates it, off by default). -->
          <li v-if="showAppStore">
            <button
              type="button"
              class="fe-sidenav__item"
              :title="t('sidenav.appstore')"
              :aria-label="t('sidenav.appstore')"
              data-testid="sidenav-app-store"
              @click="emit('open-app-store')"
            >
              <!-- A shop front: an awning over a door. -->
              <svg
                class="fe-ficon"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="1.8"
                stroke-linecap="round"
                stroke-linejoin="round"
                aria-hidden="true"
                focusable="false"
              >
                <path d="M3 9l1.5-5h15L21 9" />
                <path d="M3 9a3 3 0 0 0 6 0a3 3 0 0 0 6 0a3 3 0 0 0 6 0" />
                <path d="M5 11.5V20h14v-8.5" />
                <path d="M10 20v-5h4v5" />
              </svg>
              <span v-if="showLabels" class="fe-sidenav__text">{{ t('sidenav.appstore') }}</span>
            </button>
          </li>
        </ul>
      </div>

      <!-- Connections. Last, because it is where you go once rather than every
           day — and in core rather than in the host app, so an embedded
           explorer's users can reach the guides and mint their own keys
           instead of being told to ask an administrator.
           ⚠ No visible heading (the owner, 2026-10-15, task #258): the row is
           itself "Connections", and a heading of the same word over it said
           it twice. The rule the collapsed rail already draws separates the
           section at every width; the list keeps its name for a screen
           reader. -->
      <div v-if="showConnections" class="fe-sidenav__section" data-testid="sidenav-connections">
        <hr class="fe-sidenav__rule" aria-hidden="true" />
        <ul class="fe-sidenav__group" :aria-label="t('sidenav.connections')">
          <li>
            <button
              type="button"
              class="fe-sidenav__item"
              :title="t('sidenav.connect')"
              :aria-label="t('sidenav.connect')"
              data-testid="sidenav-connect"
              @click="emit('open-connections')"
            >
              <svg
                class="fe-ficon"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="1.8"
                stroke-linecap="round"
                stroke-linejoin="round"
                aria-hidden="true"
                focusable="false"
              >
                <path d="M9.5 14.5l-2.6 2.6a3.7 3.7 0 0 1-5.2-5.2l2.6-2.6" />
                <path d="M14.5 9.5l2.6-2.6a3.7 3.7 0 0 1 5.2 5.2l-2.6 2.6" />
                <path d="M9 15l6-6" />
              </svg>
              <span v-if="showLabels" class="fe-sidenav__text">{{ t('sidenav.connect') }}</span>
            </button>
          </li>
          <!-- API keys is the person half of this section: "Connections"
               stays for an app token (mount instructions are not identity),
               the keys go. -->
          <li v-if="showIdentitySurfaces !== false">
            <button
              type="button"
              class="fe-sidenav__item"
              :title="t('sidenav.apikeys')"
              :aria-label="t('sidenav.apikeys')"
              data-testid="sidenav-apikeys"
              @click="emit('open-tokens')"
            >
              <svg
                class="fe-ficon"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="1.8"
                stroke-linecap="round"
                stroke-linejoin="round"
                aria-hidden="true"
                focusable="false"
              >
                <circle cx="8" cy="12" r="3.5" />
                <path d="M11.5 12H21" />
                <path d="M17.5 12v3.2M20 12v2.2" />
              </svg>
              <span v-if="showLabels" class="fe-sidenav__text">{{ t('sidenav.apikeys') }}</span>
            </button>
          </li>
        </ul>
      </div>
    </div>

    <!-- surucu:d1 — the storage line. Under the navigation, above nothing:
         it is the last thing in the panel because it is a status, not a
         destination. Hidden entirely when the server did not answer (an app
         token has no person to have a quota) rather than drawn empty. -->
    <div v-if="quota" class="fe-sidenav__quota" data-testid="sidenav-quota">
      <p v-if="showLabels" class="fe-sidenav__quota-label">{{ t('drive.storage.label') }}</p>
      <div
        class="fe-sidenav__quota-bar"
        role="progressbar"
        :aria-valuenow="quotaPercent"
        aria-valuemin="0"
        aria-valuemax="100"
        :aria-label="quotaText"
        :title="quotaText"
      >
        <span class="fe-sidenav__quota-fill" :style="{ width: quotaPercent + '%' }"></span>
      </div>
      <p v-if="showLabels" class="fe-sidenav__quota-text">{{ quotaText }}</p>
    </div>

    <ContextMenu
      ref="newMenuRef"
      :locale="locale"
      :theme="theme"
      :actions="newActions"
      @select="onNewSelect"
    />
    <!-- #57 — a storage row's order menu. The same ContextMenu as every other
         menu here (teleported, one keyboard grammar), a sheet when a finger
         opened it. -->
    <ContextMenu
      ref="storageMenuRef"
      :locale="locale"
      :theme="theme"
      :sheet="menuSheet"
      :actions="storageActions"
      @select="onStorageMenuSelect"
    />
  </nav>
</template>
