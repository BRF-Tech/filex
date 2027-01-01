<script setup lang="ts">
/**
 * FileExplorer — the public Vue component, panel + PWA + standalone use.
 *
 * Orchestrates:
 *   - Directory listing (useFileApi)
 *   - Chunked multipart upload (useUploadChunked) + drag & drop
 *   - Selection + keyboard shortcuts
 *   - Context menu (Teleport-based) with per-target actions
 *   - Modal flows: newFolder / rename / delete / share / preview
 *   - Eager Monaco preload so the code-edit path is snappy
 *
 * All backend endpoints arrive via the `config` prop. Auth is bearer
 * (PWA / OIDC) / CSRF (panel) / basic / none — `useFileApi` swallows
 * the difference.
 */
import { computed, defineAsyncComponent, markRaw, nextTick, onBeforeUnmount, onMounted, onScopeDispose, provide, reactive, ref, shallowReactive, shallowRef, watch, watchEffect } from 'vue';
import type { ExplorerAccountSettings, ExplorerConfig, HostSend, HostSendOutcome, SearchAccount, ThemeMode } from './types/ExplorerConfig';
import type {
  FileNode,
  ShareInfo,
  ViewMode,
  ClipboardState,
  Capabilities,
  ArchiveCreateFormat,
  E2eAnswer,
  E2eRequestKind,
  TrashEntry,
} from './types/FileNode';
import { isExternalUsable } from './types/FileNode';
import { useFileApi, type GlobalSearchHit, type ManagerResponse, type PendingOpDto, type QuotaSnapshot, type RenameRule, type TrashBatchAnswer, type TrashEmptyPreview } from './composables/useFileApi';
import {
  useUploadChunked,
  isStagedUnsupported,
  type UploadJob,
} from './composables/useUploadChunked';
import { useSelection } from './composables/useSelection';
import { useKeyboardShortcuts } from './composables/useKeyboardShortcuts';
import { EXPLORER_LOCALE, useLocale, localeTag } from './composables/useLocale';
import { passPdfFiles } from './composables/usePdfFiles';
import { useSystemDark } from './composables/useSystemDark';
import { usePendingOps, type PendingOp } from './composables/usePendingOps';
import { usePluginActions } from './composables/usePluginActions'; /* App plugins — docs/APP-PLUGINS-API.md */
import { useRealtime } from './composables/useRealtime';
import { onAppsNews } from './lib/appsNews';
import { onBellNews } from './lib/bellNews';
import { useThumbs } from './composables/useThumbs';
import { useLookIcons } from './composables/useLookIcons';
import { FOLDER_LOOK_ICONS } from './lib/folderLook';
import { preloadEditor } from './composables/useMonacoLoader';
import PresenceBar from './components/PresenceBar.vue';

import Toolbar, { type SelectionMode } from './components/Toolbar.vue';
import StarButton from './components/StarButton.vue';
import TagPicker from './components/TagPicker.vue';
import {
  activeSortDir,
  activeSortKey,
  applySort,
  defaultSort,
  defaultSortDir,
  setSortLocale,
  type ListingOrder,
} from './lib/sortOrder'; /* surucu:d1-sort */
import {
  ROOT_FOLDER_KEY,
  defaultFolderView,
  folderIsRemembered,
  folderKey as makeFolderKey,
  folderPrefs,
  onViewPrefsApplied,
  rememberFolder,
  resolveFolderView,
  setPersonFolderDefault,
  touchFolder,
  viewPrefsReady,
} from './lib/viewPrefs'; /* tablo:t1 */
import { attachViewPrefsHttp } from './lib/viewPrefsHttp';
import { underApiBase } from './lib/appBase';
import { provideTableEnv } from './lib/tableEnv';
import { gateOnService } from './lib/serviceGate';
import { isOfficeExt } from './lib/serverRules';
import { editsAsText } from './lib/textKinds';
import { canShareAny, sharingHeld, type SharingHeld } from './lib/sharingHeld';
import {
  managesStorageRoot,
  rootLevelFor,
  rootLevelsOf,
  storageRootTarget,
  storageRowMenu,
  type RootLevel,
} from './lib/storageRoot'; /* #117 — a whole storage, given to people */
import { discoversStorages, drivesRoot, storageDiscovery } from './lib/storageDiscovery'; /* #453 */
import { keepMenuRows, type KeepState } from './lib/keepMenu'; /* #481 — the desktop app's sync rows */
import { SeenFolders, offlineResponse, refusalKey, serverIsAway, type OfflineListing, type OfflineOp, type OfflineWaiting } from './lib/offlineListing'; /* #486 */
import { useOfflineWork } from './composables/useOfflineWork';
import OfflinePendingModal from './modals/OfflinePendingModal.vue';
import { connectionDown, noteRequestFailed, noteRequestSucceeded } from './lib/connection';
import { appStoreAsks, appStoreRowShown } from './lib/appStoreRow';
import { publicLinksOff } from './lib/e2eLinks';
import { opFailure, requestFailure, sayFailure, serverWords } from './lib/errorWords';
import { jobOpenOf } from './lib/jobOpen'; /* filex #78 - a finished job's `open` */
import { resolveUiProfile } from './lib/uiProfile';
import RecentlyOpened from './components/RecentlyOpened.vue';
import {
  EMPTY_FILTERS,
  applyFilters,
  filtersActive,
  nameMatches,
  type DriveFilters,
} from './lib/fileFilters' /* surucu:d1 */;
import ContextMenu, { type ContextAction } from './components/ContextMenu.vue';
import UploadProgress from './components/UploadProgress.vue';
import { provideSavedSearches, savedSearchNamer, type SavedSearch } from './composables/useSavedSearches';
import { createTransferPublisher } from './composables/transferPublisher';
import PendingOpsTray from './components/PendingOpsTray.vue';
import InspectorPanel from './components/InspectorPanel.vue'; /* koru:k1 */
import AssistantPanel from './components/AssistantPanel.vue';
import { assistantBase, assistantClient } from './lib/assistant';
import { importsCall, importsClient } from './lib/imports';
import { rulesClient } from './lib/rules';
import SideNav, { type NavDest } from './components/SideNav.vue'; /* gezinti:g1 */
import HomeView from './components/HomeView.vue'; /* gorunum:v3-shell */
import DraftsView from './components/DraftsView.vue'; /* Drafts, issue #71 */
/* cila:c wiring */
import {
  advFilterParams,
  advQueryString,
  advSearchTruncated,
  type AdvCountResult,
  type AdvScope,
  type AdvSearchRequest,
} from './lib/advSearch' /* gorunum:v1-advsearch */;
import { meaningOffered } from './lib/aiSearch';
import ShortcutsHelp from './components/ShortcutsHelp.vue';
/* /cila:c wiring */
import { coverageByStorage, coverageNotice, type CatalogCoverage } from './lib/catalogCoverage';
import { listingTickets } from './lib/listingTickets';
import { pendingAnswers } from './lib/pendingAnswers'; /* #196 — a row's menu opens on its answers */
import { menuAnswerStore, type MenuQuestion } from './lib/menuAnswers'; /* #196 — remembered before the menu opens */
import { needsMeasuredDrives, storageLine, type MeasuredDrive } from './lib/storageLine'; /* surucu:d1 — which number the storage line prints */
/* wiring:c1 — tema galerisi */
import ThemeGallery from './components/ThemeGallery.vue';
import {
  useThemeState,
  useThemeModeState,
  applyThemeToEl,
  applyStoredPalette,
  syncThemeStyle,
  type ThemeModePref,
} from './lib/themes';
import { configurePrefs, hydratePrefs, savePref } from './lib/prefs';
import { recentHidden } from './lib/recentShown';
import { applyAccountDensity } from './lib/density';
/* /wiring:c1 */
/* zaman:z3 — the embed's own time-zone setting + this instance's tiers */
import { useExplorerTimeZone } from './composables/useExplorerTimeZone';
import { connectionsBase } from './composables/useConnections';
/* wiring:c2 — shortcut settings modal + Space quick-look overlay */
/* /wiring:c2 */
/* wiring:c3 — unified operations center */
import OperationsCenter from './components/OperationsCenter.vue';
import { useOperations } from './composables/useOperations';
/* /wiring:c3 */
/* wiring:c4 */
import { markTourSeen, offerTourOnce } from './lib/tour'; /* the tour is offered to a person once */
import { orderStorages, saveStorageOrder, useStorageOrder } from './lib/storageOrder'; /* #57 — the person's storage order */
/* /wiring:c4 */
/* wiring:d1 — tabs + per-tab split */
import TabBar from './components/TabBar.vue';
import FilePane from './components/FilePane.vue';
import { useTabs, type TabState } from './composables/useTabs';
/* /wiring:d1 */
/* wiring:e2 — end-to-end encrypted folders (docs/E2E-ENCRYPTION.md) */
import type { E2eChangePasswordPayload } from './components/E2eChangePasswordModal.vue';
import E2eLockScreen from './components/E2eLockScreen.vue';
import { E2E_LOCK } from './composables/useE2eLock';
import {
  createKeyRing,
  createEncryptedFolder,
  createVault /* wiring:e2 vault */,
  markerIsVault /* wiring:e2 vault */,
  upgradeMarkerV1,
  addEscrowSlot,
  declineEscrowSlot,
  escrowOfferState,
  parseMarker,
  unlockWithRecoveryKey,
  unlockWithEscrowKey,
  importEscrowPrivateKey,
  markerHasRecovery,
  escrowAvailability,
  bytesToB64,
  b64ToBytes,
  encryptFile,
  decryptFile,
  hasMagic,
  E2E_MARKER_NAME,
  E2E_MAX_FILE_BYTES,
  type E2eMarker,
  markerHasNames,
  enableNames,
  finishNames,
  encryptionLevel,
  canRaiseToNames,
  conversionPending,
  startConversion,
  finishConversion,
  type ChoosableLevel,
  changePassword,
  startRekey,
  finishRekey,
  rewrapFileKey,
  rekeyPending,
  passwordChangeNeedsRekey,
  markerHasEscrow,
  E2eDecryptError,
  E2eRekeyEscrowError,
  type E2eCredential,
} from './lib/e2ecrypto';
import {
  createE2eNameView,
  isBelowRoot,
  storedName,
  E2E_NAME_VIEW,
  wireJoinPath,
  wireParentPath,
} from './composables/useE2eNames';
import { classifyStoredName, namePlainProblem } from './lib/e2enames';
import { numberedName, runNamePass, type NamePassProgress } from './lib/e2enamepass';
import { runConversion, type ConvertProgress } from './lib/e2econvert';
import { registerE2eNameResolver } from './lib/e2eNameRegistry';
import { documentPageUrl } from './lib/documentPage';
import { decryptedCopyUrl, folderKeyByPassword, folderKeyProblemText, folderKeysOf, readFolderMarker } from './lib/e2eFolderKey';
/* wiring:e2 fxe — single encrypted files, and the streamed paths of encrypted
   folders (composables/useE2eFiles). */
import E2eTooBigModal from './components/E2eTooBigModal.vue';
import { useE2eFiles, isFxeActionKey, isFxeRow, fxeEncryptTarget } from './composables/useE2eFiles';
/* wiring:e2 vault — level 3, the vault (docs/E2E-VAULT-FORMAT.md): its tree
   lives in an encrypted index and exists only in this tab. ⚠ Only the light
   half here: the vault's code (composables/e2eVaultEngine + lib/e2evault) and
   its strip are loaded when a vault is opened or made, never with the
   explorer (web/tests/quality/vaultLazy.test.ts). */
import { useE2eVault } from './composables/useE2eVault';
/* wiring:e2 policy — asking an administrator to allow one encryption */
import E2eRequestModal from './components/E2eRequestModal.vue';
import { e2eMimeForExt } from './lib/e2emime';
import type { UploadSource } from './lib/uploadSource';
import { ownedByViewer, ownerNameOf } from './lib/fileFilters';
/* /wiring:e2 fxe */
/* /wiring:e2 */

/* ui-fix — listing helpers shared with SecondaryPane (single source: the
   internal-entry filter + virtual `.trash` row must be identical in both
   panes or split view shows mismatched rows). */
import {
  filterListing,
  virtualSegmentLabel,
  isVirtualViewPath,
  savedSearchId,
  makeTagSegment,
  tagOfPath,
  tagKindOfPath,
  showHiddenFiles,
  setShowHiddenFiles,
  injectTrashRow,
  hydrateTrashRow as hydrateTrashRowShared,
} from './lib/listing';
import { nodeRowToFileNode as nodeRowToFileNodePure } from './lib/nodeRow'; /* Recent / Starred / tag / Home rows — one shape, with `perm` + `read_only` */
import { fallbackRowLevel, withListingLevel } from './lib/rowLevel'; /* #103 - a row keeps the level it was listed with */
import { iconFamilyFor, isStorageRow } from './lib/fileIcons'; /* pane:p1 — the storage-row predicate's one home */
import { openSurface } from './lib/openSurface';
import { actionIconSvg } from './lib/actionIcons'; /* inceleme:r1 — the drop overlay's mark, off the emoji font */
import { gatedNeedWords, isPluginActionKey, pluginActionKey, pluginMenuRows } from './lib/pluginMenu'; /* App plugins - the menu block, pure */
import { isPagePlacement, pluginPageUrl } from './lib/pluginPage'; /* App plugins — a `page` view opens in a new tab */
import { lockOf, lockWords, lockedRefusal } from './lib/appLock'; /* App plugins — an app's hold on a file */
import { linkWordsFor } from './lib/symlink'; /* issue #34 — a link the server will not follow */
import { isUnavailable, unavailableWordsFor } from './lib/unavailable'; /* issue #104 - an entry the storage could not answer for */
import { labelOf as pluginLabelOf } from './lib/pluginLabel';
import type { OpenRule, PluginActionRow, PluginSurface, PluginViewRow } from './types/Plugins';
import type { NavApp } from './components/SideNav.vue';
import { setNodeStarred } from './lib/star';
import { emptyTrashAndFollow, TrashEmptyBusy, type TrashEmptyStatus } from './lib/trashEmpty';
import { fetchAllTags, fetchTaggedPage, onTagsChanged, type TagItem, type TagKind } from './lib/tags';
import { resolveTransfer, type TransferIntent } from './lib/transfer';
import { downloadArchive, requestArchiveDragLink, requestFileLink } from './lib/downloadSelection'; /* tasi:m1, #71 */
import { hitItem, hitRelPath, hitStorageName, hitToNode, type HitDriveContext } from './lib/searchHit'; /* #47 */
import { labelOfWire } from './lib/destinationTree'; /* tasi:m1 */
import {
  activeNativeDrag,
  beginNativeDrag,
  canDownloadUrlDrag,
  createArchiveDragLinks,
  createDragLinks,
  dragItemOf,
  dragKey,
  dragErrorText,
  dragOutItems,
  downloadUrlPayload,
  endNativeDrag,
  hasInternalDrag,
  internalDragItems,
  internalDragOrigin,
  isExternalFileDrag,
  mayDragOut,
  mayMintDragLink,
  sayDragProgress,
  type DragItem,
  type DragOutRow,
} from './lib/dragOut';
import { mediaNeedsFetch } from './lib/mediaSource';
import { startFileDownload } from './lib/hostDownload';
import { hostTakesShare, startFileShare } from './lib/hostShare';
import { createHostUploads, uploadOfTree, type ExplorerUpload } from './lib/hostUpload';
import { pressEscape, topLayerElement } from './lib/hostLayers';
import { emptyDirs, readDrop, droppedAsOne, takeDrop, uploadDroppedTree, withRelativePath, type DroppedTree, type DropSource } from './lib/dropUpload';
import { DestinationLocked, bareWire, createSeenEncrypted, destinationIn, destinationOf, treeReachesEncrypted, type UploadDestination } from './lib/uploadDestination';
import { backlogOf, createUploadBatch, takeFromBatch, type UploadBatch } from './lib/uploadBatch';

import NewFolderModal from './modals/NewFolderModal.vue';
import ArchiveExtractModal from './modals/ArchiveExtractModal.vue';
import ArchivePasswordModal from './modals/ArchivePasswordModal.vue';
import DraftConflictModal from './modals/DraftConflictModal.vue'; /* Drafts, issue #71 */
import { draftFolderLabel, type DraftDto } from './lib/drafts';
import { draftKeyOf } from './lib/internalPaths';
import { trimName } from './lib/nameRule';
import { useDraftSave, type SavedDraft } from './composables/useDraftSave';
import RenameModal from './modals/RenameModal.vue';
import DeleteConfirmModal from './modals/DeleteConfirmModal.vue';
import Modal from './modals/Modal.vue'; /* tablo:t1 — the empty-trash confirmation */
import { type UndoOutcome } from './lib/undoWords';
import { afterActionWords, slotTakenBy, type ToastAfter, type ToastSource } from './lib/toastSlot';
import { useDialogRequest, type DialogRequest } from './composables/useDialogRequest';
import { createStorageWatch, type StorageWatch, type WatchedStorageRow } from './lib/storageWatch';
import PluginViewModal from './components/plugin/PluginViewModal.vue'; /* App plugins */
import AppFrameModal from './components/plugin/AppFrameModal.vue'; /* App plugins — an app's own interface */
import { appliesItemOf, appliesMatches } from './lib/pluginApplies';
import {
  BUILTIN_VIEWER,
  openHandlerLabel,
  isOfficeHandler,
  nameHiddenFromServer,
  officeOpensKind,
  onlyBuiltinOpens,
  openHandlersFor,
  openKindOf,
  pickOpenHandler,
  ONLYOFFICE_VIEWER,
  type OpenHandler,
  type OpenHandlerOptions,
} from './lib/appViewer';
import { HeaderLog, moveSessions } from './lib/coeditRekey';
import { createAppPlaintextDoor, createAppVaultDoor, type PlaintextKeys } from './lib/appPlaintext';
import { conflictCopyName } from './lib/appSaveAside';
import { createE2eFolderNews } from './composables/useE2eFolderNews';
import { followOpenWithChoices, openWithChoice, setOpenWithChoice } from './lib/openWith';
import OpenWithDialog from './modals/OpenWithDialog.vue';
import PluginConfirmModal from './components/plugin/PluginConfirmModal.vue';
import DestinationPickerModal from './modals/DestinationPickerModal.vue'; /* tasi:m1 */
import { navigatorLanguages } from './locales/resolve';
import {
  accountLanguage,
  embedLocaleChoice,
  explorerIsEmbedded,
  pickEmbedLanguage,
  resolveExplorerLocale,
  type AccountLanguageDeps,
} from './lib/explorerLocale';
import { LOCALES_LIST_TIMEOUT_MS, loadLocalesOnce } from './lib/uiLocales';
/* The bell, the full list and the avatar — the web's own components, drawn here
   for a host that asks through `config.notifications` / `config.account`. */
import NotificationBell from './components/NotificationBell.vue';
import NotificationsPanel from './components/NotificationsPanel.vue';
import AccountMenu from './components/AccountMenu.vue';
import { accountZoneControl, activeTimeZoneFor, deviceTimeZone } from './lib/timezone';
import { EXPLORER_HOME_FOLDER, homeFolderLabel, homeFoldersOf } from './lib/homeFolder';
import {
  userSettingsApi,
  type SettingsCapabilities,
  type SettingsThemeMode,
  type SettingsUser,
  type UserSettingsHost,
} from './lib/userSettingsHost';
import {
  NOTIFY_POLL_MS,
  createNotificationFeed,
  notificationsTransport,
  type NotificationFeed,
  type NotificationRowData,
} from './composables/useNotificationFeed';
import {
  TRASH_VIEW_PATH,
  encodeHashPath,
  explorerPathOf,
  resolveNotificationTarget,
  API_KEYS_PLACE,
  type SettingsPane,
  sameRowPath,
  shareHref,
  type NotificationDestination,
} from './lib/notificationTarget';
import {
  EXPLORER_DRAWN_ROWS,
  SETTINGS_DIALOG_ROWS,
  accountMenuRows,
  explorerRowKey,
  type AccountAction,
  type AccountPerson,
  type ExplorerMenuRow,
} from './lib/accountMenu';
import { personName } from './lib/personName';
import { newId } from './lib/uid';
import { lazySurface } from './lib/lazySurface';
import { rowKeyOf } from './lib/rowKey';
import { trashRowsOf as trashRowsFrom } from './lib/trashRows';

/* wiring:e2 vault — the vault strip, loaded with the vault (see the import
   of useE2eVault above). */
const loadVaultStrip = () => import('./components/E2eVaultStrip.vue');
const E2eVaultStrip = defineAsyncComponent(loadVaultStrip);
/* ⚠ The surfaces a person OPENS - the viewer, sharing, settings, search, the
   encryption dialogs - load when the explorer mounts them, not with it: the
   web app's main chunk carries the explorer and has to fit workbox's 2 MiB
   precache limit (web/pwa.config.ts), or the build fails (0.54, lesson
   #1276). Same components, same template; their code is a chunk of its own.
   The list is packages/core/lazySurfaces.ts (the library build gives each
   its own chunk there), and web/tests/quality/lazySurfaces.test.ts fails
   when one of them is imported statically again. A new dialog of this kind
   goes here, not into the imports above. */
const PreviewModal = lazySurface(() => import('./modals/PreviewModal.vue'));
const QuickLook = lazySurface(() => import('./components/QuickLook.vue'));
const UserSettingsDialog = lazySurface(() => import('./components/UserSettingsDialog.vue'));
const TimeZoneDialog = lazySurface(() => import('./components/TimeZoneDialog.vue'));
const LanguageDialog = lazySurface(() => import('./components/LanguageDialog.vue'));
const PermissionsModal = lazySurface(() => import('./modals/PermissionsModal.vue'));
const AdvancedSearch = lazySurface(() => import('./components/AdvancedSearch.vue'));
const CommandPalette = lazySurface(() => import('./components/CommandPalette.vue'));
const NewDocumentModal = lazySurface(() => import('./modals/NewDocumentModal.vue'));
const ArchiveCreateModal = lazySurface(() => import('./modals/ArchiveCreateModal.vue'));
const ImportModal = lazySurface(() => import('./modals/ImportModal.vue'));
const RulesModal = lazySurface(() => import('./modals/RulesModal.vue'));
const BulkRenameModal = lazySurface(() => import('./modals/BulkRenameModal.vue'));
const OnboardingTour = lazySurface(() => import('./components/OnboardingTour.vue'));
const ShortcutSettings = lazySurface(() => import('./components/ShortcutSettings.vue'));
const EncryptedFolderModal = lazySurface(() => import('./components/EncryptedFolderModal.vue'));
const E2eSettingsModal = lazySurface(() => import('./components/E2eSettingsModal.vue'));
const E2eChangePasswordModal = lazySurface(() => import('./components/E2eChangePasswordModal.vue'));
const RecoveryKeyModal = lazySurface(() => import('./components/RecoveryKeyModal.vue'));
const E2eRecoveryUnlockModal = lazySurface(() => import('./components/E2eRecoveryUnlockModal.vue'));
const E2eFileEncryptModal = lazySurface(() => import('./components/E2eFileEncryptModal.vue'));
const E2eFileUnlockModal = lazySurface(() => import('./components/E2eFileUnlockModal.vue'));
/* gezinti:g1 - the Connections and API-keys overlays, opened from the
   navigation panel, with the connection guide and the key panels they draw
   (0.63: the main chunk was at 2,092,028 of 2,097,152 bytes). */
const ConnectionsPanel = lazySurface(() => import('./components/ConnectionsPanel.vue'));
const TokensPanel = lazySurface(() => import('./components/TokensPanel.vue'));

const props = defineProps<{
  config: ExplorerConfig;
}>();

const emit = defineEmits<{
  (e: 'share-created', payload: { path: string; url: string; pin: string | null }): void;
  (e: 'file-opened', file: { path: string; basename: string }): void;
  (e: 'error', err: { message: string; context?: unknown }): void;
  (e: 'upload-progress', p: { uploadId: string; percent: number; done: boolean }): void;
  (
    e: 'selection-change',
    items: Array<{ path: string; basename: string; type: 'file' | 'dir' }>,
  ): void;
  // Fires whenever the viewed folder changes (virtual `<storage>/<rel>` form).
  // Lets a host (e.g. the Explore page's realtime layer) track the current
  // folder without reaching into internal state.
  (e: 'navigate', p: { path: string }): void;
  /**
   * gorunum:v2-topbar — the user asked for a refresh (the header's button or
   * the palette's command; both reach `refreshAll`).
   *
   * The explorer reloads the LISTING itself; this is for the half it cannot
   * know about. `config.storages` is the host's answer to "which drives may I
   * show you", computed before the explorer was mounted, and nothing inside
   * here can recompute it — so a drive added from somewhere else stayed
   * invisible until the whole page was reloaded. The Explore page used to
   * paper over that with a Refresh button of its own in the page bar; the bar
   * is gone, so the one Refresh has to mean both halves.
   *
   * ⚠ A notification, not a request: the explorer does not wait for the host
   * and does not care whether it does anything. An embedder with a fixed
   * storage list simply ignores it.
   */
  (e: 'refresh'): void;
  /**
   * paylas:m1 — the navigation panel's "My shares" row was pressed.
   *
   * ⚠ Passed through, not acted on. "Connections" and "API keys" are
   * surfaces this component OWNS, so it opens them itself; the list of links a
   * person minted is a page of the host application (the SPA's `my-shares`
   * route), and the explorer has no business deciding what a host's URLs look
   * like.
   *
   * ⚠ Which is why the row is behind `config.mySharesVisible` and that flag is
   * OFF by default: an embedder who does not listen would otherwise be given
   * the one row in the panel that leads nowhere. Listening and setting the
   * flag are the same decision, made once — see the note on the row itself in
   * SideNav.vue.
   */
  (e: 'open-my-shares'): void;
  /**
   * #162 - the navigation panel's "App store" row was pressed. Passed
   * through, like `open-my-shares`: the store screen is a page of the host
   * (`config.appStorePage`).
   */
  (e: 'open-app-store'): void;
  /**
   * An "Apps" row was pressed and the host draws app home pages itself
   * (`config.appHomePage`): the plugin and its `home` view. ⚠ Passed
   * through, like `open-my-shares` — the page and its address are the
   * host's.
   */
  (e: 'open-app-home', p: { plugin: string; view: string }): void;
  /**
   * Light or dark, as it is on screen: at the mount, and whenever the person,
   * the host's `config.theme` or the device changes it. `mode` is the setting,
   * `dark` what it comes to - for a host that draws its own bars around the
   * explorer in the same light.
   */
  (e: 'theme-change', p: { mode: ThemeMode; dark: boolean }): void;
}>();

// --------------------------------------------------------------------
// State
// --------------------------------------------------------------------

// Locale up-front: the pendingOps onSettled callback below (and the undo-toast
// helpers) need `t()` at runtime, so the catalogue must be constructed before
// they are wired - and the API client says things in it (`screenLocale`), so
// it comes before that too. Depends only on props and two refs — safe this
// early.
//
// ⚠⚠ Which language, and in what order, is lib/explorerLocale's
// (`resolveExplorerLocale`), never decided here:
//   - the web app and the desktop app (#191, the maintainers' rule,
//     2026-10-08): the language of the ACCOUNT behind the credential - the one
//     its notifications, the person's phone and their emails speak - then the
//     host's `locale` (what it draws until the account answers, what a page
//     with nobody signed in keeps, and the starting value an account with no
//     language of its own takes, `adoptAccountLocale` below). A host that
//     changes its language while mounted (both write the account first) is
//     followed.
//   - an embed (#275, the owner's rule, 2026-10-19): the person's own pick in
//     this browser ("⋯" → Language), the account's language when a person is
//     behind the credential, the browser's languages, the host's `locale`,
//     English.
const accountLocale = ref('');
/** Embedded in another product (no host wired the account's preferences). */
const embedded = computed(() => explorerIsEmbedded(props.config));
const resolvedLocale = computed(() =>
  resolveExplorerLocale({
    embedded: embedded.value,
    chosen: embedLocaleChoice(),
    account: accountLocale.value,
    browser: navigatorLanguages(),
    host: props.config.locale,
  }),
);
const locale = computed(() => resolvedLocale.value.locale);
/** The host's config in the language on screen, for the panels this explorer
 *  opens over itself (Connections, API keys): they read `config.locale`. The
 *  host's own object when the two already agree. */
const screenConfig = computed<ExplorerConfig>(() =>
  props.config.locale === locale.value ? props.config : { ...props.config, locale: locale.value },
);

const api = useFileApi(props.config, { screenLocale: () => locale.value });

/* #453 — the storages: the host's list when it passes one, else the ones the
 * explorer found itself (lib/storageDiscovery). Every reader below goes
 * through `configStorages`, so a found list draws the drives root, the
 * navigation panel, Home and the dialogs exactly as a host's list does.
 * Asked by the first listing (loadListing), so a failure is that listing's
 * error, with its Retry. */
const discoversHere = computed(() => discoversStorages(props.config));
const discovery = storageDiscovery(() => api.index(''));
type HostStorage = NonNullable<ExplorerConfig['storages']>[number];
const configStorages = computed<HostStorage[]>(
  () => props.config.storages ?? (discoversHere.value ? (discovery.list.value ?? []) : []),
);

/* The account's permissions (filex internal/perm). The host may pass them
 * (`config.permissions` / `permissionsByFolder` — the web app does); when it
 * passes none, the explorer reads them from `/api/auth/me` itself, so the
 * desktop app and the work / fishapp embeds hide exactly what the web app
 * hides without each host wiring it (one surface, one behaviour). An
 * administrator holds everything — the same as not narrowing — and a failed
 * or permission-less answer leaves it unknown: every action stays and the
 * server decides, as before. */
const fetchedPermissions = ref<{ permissions: string[]; byFolder: string[] } | null>(null);
const heldPermissions = computed<string[] | undefined>(
  () => props.config.permissions ?? fetchedPermissions.value?.permissions,
);
const heldByFolder = computed<string[] | undefined>(() =>
  props.config.permissions ? props.config.permissionsByFolder : fetchedPermissions.value?.byFolder,
);
/* #196 - settled once the account's own permissions are in (or will not
 * come): the remembered menu answers are read under them (attachMenuAnswers). */
let ownPermissionsAsked: Promise<void> = Promise.resolve();
function loadOwnPermissions(): void {
  if (props.config.permissions) return;
  ownPermissionsAsked = api.myPermissions().then(
    (res) => {
      fetchedPermissions.value = res && !res.admin ? { permissions: res.permissions, byFolder: res.byFolder } : null;
    },
    () => {
      fetchedPermissions.value = null;
    },
  );
}
onMounted(loadOwnPermissions);

// Every dialog under this explorer speaks its language (EXPLORER_LOCALE).
provide(EXPLORER_LOCALE, () => locale.value);
// Whatever draws a PDF under this explorer takes pdf.js's files from here.
passPdfFiles(() => props.config);
/* surucu:d1-sort — the alphabet the `type` key sorts in (lib/sortOrder sorts
 * by the word the Type column PRINTS, so "Image" and "Görsel" each fall in
 * their own order).
 * ⚠ Pushed from HERE as well as from FilterBar and ListView, and that is not a
 * third copy of a decision — it is one value, pushed by the component that
 * always exists. This file is now the one that sorts; the filter row is absent
 * at a virtual root and the list is absent in grid and gallery, so relying on
 * either would leave the comparator on a stale alphabet exactly when they are
 * not mounted. */
watch(locale, (l) => setSortLocale(l), { immediate: true });
const { t, formatDate, dir } = useLocale(locale); /* `formatDate` reads an app lock's end on the user's clock */
// ⚠ RTL — `dir` goes on the root: the explorer's direction is its OWN locale's,
// never the host page's (lib/direction has the rule and why).

// Live collaboration (WebSocket file-change events + presence), bundled into the
// core so every consumer — the native panel AND the embedded webcomponent —
// gets it. Auth is a short-lived ticket fetched through the same API (works
// same-origin and proxied cross-origin); it degrades to polling when no live
// socket is available.
/* wiring:e2 vault — the explorer's vault mode (composables/useE2eVault). Made
   here, before the realtime layer that hands it `vault.*` events; everything
   it calls back is read when it calls, not now. */
const vault = useE2eVault({
  http: {
    endpoints: api.endpoints,
    authHeaders: (extra) => api.authHeaders(extra),
    credentialsMode: () => api.credentialsMode(),
    downloadUrl: (p) => api.downloadUrl(p),
    acceptLanguage: () => localeTag(locale.value),
  },
  headersNow: () => api.authHeadersSync(),
  t: (key, vars) => t(key, vars),
  toast: (message, error) => showToast({ message }, error ? ERROR_TOAST_MS : FLASH_TOAST_MS),
  emitError: (message, op) => emit('error', { message, context: { op } }),
  // The lock's holder says which client: the desktop app is the explorer that
  // was handed the shell's hooks.
  clientKind: () => (props.config.desktopSync || props.config.dragOut ? 'desktop' : 'web'),
  dropKeys: (root) => vaultDropKeys(root),
  formatCount: (n) => new Intl.NumberFormat(localeTag(locale.value)).format(n),
  onLocked: (root, why) => vaultLocked(root, why),
  onChanged: (root) => vaultChanged(root),
  onLockSoon: (root, words) => vaultLockSoon(root, words) /* 0.56 - an app's unsaved changes, a minute before */,
  askName: (q) => askTakenName(q),
});
/** wiring:e2 vault — an upload's name is taken in the vault: the explorer's
 *  "already there" dialog (DraftConflictModal, kind upload) asks whether it
 *  goes up under the free name. One question at a time, in order. `twin`: two
 *  files of one name in what a host sends (settleTwins). */
const vaultNameQuestion = ref<{ name: string; folder: string; suggested: string; twin?: boolean; resolve: (ok: boolean) => void } | null>(null);
function askTakenName(q: { name: string; folder: string; suggested: string; twin?: boolean }): Promise<boolean> {
  return new Promise<boolean>((resolve) => {
    vaultNameQuestion.value = { ...q, resolve };
  });
}
function answerVaultName(ok: boolean): void {
  const q = vaultNameQuestion.value;
  vaultNameQuestion.value = null;
  q?.resolve(ok);
}
/** wiring:e2 vault — a path inside a vault is asked about as the vault folder:
 *  the server never hears of a path below it (permissions, policy answers). */
function vaultAskPath(wire: string): string {
  return vault.rootOf(wire) ?? wire;
}
/** wiring:e2 vault — the rows of a folder inside an open vault, answered as a
 *  listing would be. Null when `wire` is not in an open vault. */
function vaultListing(wire: string): ManagerResponse | null {
  const w = String(wire ?? '').replace(/\/+$/, '');
  const root = vault.rootOf(w);
  if (!root || !vault.isOpen(root)) return null;
  const at = vault.rows(w) ? w : root;
  const perm = vault.permOf(root) as ManagerResponse['perm'];
  return {
    adapter: at.slice(0, at.indexOf('://')),
    storages: [],
    dirname: at,
    read_only: false,
    ...(perm ? { perm } : {}),
    e2e_root: root,
    e2e_vault_root: root,
    files: filterListing(vault.rows(at) ?? []),
  };
}
/** wiring:e2 vault — a server listing of a folder in a vault (the server says
 *  so, `e2e_vault_root`, or this browser knows it) is the vault's own layout
 *  on the storage - `v/`, packs, index files - and nothing to show: no row of
 *  it is a folder a person opens or chooses. */
function withoutVaultLayout(resp: ManagerResponse): ManagerResponse {
  const dir = String(resp.dirname ?? '').replace(/\/+$/, '');
  const named = typeof resp.e2e_vault_root === 'string' && resp.e2e_vault_root ? resp.e2e_vault_root : vault.rootOf(dir);
  return named ? { ...resp, e2e_vault_root: named, files: [] } : resp;
}
/** wiring:e2 vault — the panes list through this, the main one's folder
 *  previews included: a folder inside an open vault comes from its index, and
 *  one inside a vault that is locked here is its vault folder (the lock
 *  screen). */
const paneApi: typeof api = {
  ...api,
  index: async (path: string) => {
    const listed = vaultListing(path);
    if (listed) return listed;
    const root = vault.rootOf(String(path ?? ''));
    return withoutVaultLayout(await api.index(root ?? path));
  },
};
/** wiring:e2 vault — the details panel asks the server about the item it
 *  shows (links, people); about an item inside a vault it asks nothing. */
const vaultRefused = () => Promise.reject(new Error('vault: not asked'));
const inspectorApi: typeof api = {
  ...api,
  listShares: (path: string) => (vault.rootOf(path) ? vaultRefused() : api.listShares(path)),
  listPermissions: (path: string) => (vault.rootOf(path) ? vaultRefused() : api.listPermissions(path)),
  createShare: (payload: Parameters<typeof api.createShare>[0]) => (vault.rootOf(payload.path) ? vaultRefused() : api.createShare(payload)),
};
function vaultOnVisible(): void {
  if (typeof document !== 'undefined' && document.visibilityState === 'visible') vault.onVisible();
}
onMounted(() => {
  if (typeof document !== 'undefined') document.addEventListener('visibilitychange', vaultOnVisible);
  if (typeof window !== 'undefined') window.addEventListener('pagehide', vault.onPageHide);
});
onBeforeUnmount(() => {
  if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', vaultOnVisible);
  if (typeof window !== 'undefined') window.removeEventListener('pagehide', vault.onPageHide);
  vault.closeAll('manual');
});
/* /wiring:e2 vault */
const realtime = useRealtime(api, {
  reload: () => load(),
  onVault: (m) => vault.onEvent(m) /* wiring:e2 vault */,
  onAccess: (news) => onAccessChanged(news) /* #196 */,
  /* #630 - the encrypted folders open here (createE2eFolderNews, below). */
  e2e: {
    note: (root, note, from) => e2eNews.events.note(root, note, from),
    missed: (root) => e2eNews.events.missed(root),
    otherKey: (root) => e2eNews.events.otherKey(root),
  },
});
const presenceUsers = realtime.presenceUsers;
// True while the live socket is unavailable and the explorer runs on the
// polling fallback — drives the small "no live connection" badge. Healthy
// connections show nothing.
const realtimeDegraded = realtime.degraded;
function realtimeRoom(vp: string): string | null {
  const p = (vp || '').replace(/^\/+|\/+$/g, '');
  if (p === '.trash' || p.startsWith('.trash/')) return null;
  // The wire form must go through the mode-aware qualify(), exactly like every
  // API call: in single-storage mode currentPath is a BARE relative path
  // ("projeler/5") — virtualToWire would mistake its first segment for an
  // adapter ("projeler://5") and subscribe a nonexistent room, so presence and
  // live changes silently missed the real folder. An empty p is the storage
  // root — a real room ("main://") — not "no room"; only the multi-storage
  // drives list (no adapter yet) has none.
  const wire = qualify(p);
  if (!wire || !wire.includes('://') || wire.startsWith('://')) return null;
  // wiring:e2 vault — inside a vault, the vault folder's room: a path below
  // it is never sent.
  return vault.rootOf(wire) ?? wire;
}
onMounted(() => {
  realtime.start();
  realtime.subscribe(realtimeRoom(currentPath.value));
});
onBeforeUnmount(() => realtime.stop());

// Authenticated thumbnails — raw thumb_url is root-relative + header-less,
// which only ever worked for the native same-origin SPA (embedded hosts got
// empty/broken <img>s). See useThumbs.
const thumbs = useThumbs(props.config.apiBase, api);

// Folder appearance (GitHub #157): the icons' pictures, fetched the same way
// and painted by every view as a mask (lib/folderLook, useLookIcons).
const lookIcons = useLookIcons(props.config.apiBase, api);
provide(FOLDER_LOOK_ICONS, lookIcons.maskOf);

const chunked = useUploadChunked(props.config, api);

// Undo registry for async pending ops: when a cleanly-invertible operation
// (move → reverse move, trash-delete → restore) is queued, its inverse is
// registered under the op id; once the op settles OK the toast grows a
// "Geri Al" action. Ops without an entry keep the plain settled toast.
const opUndo = new Map<number, { message: string; fn: () => Promise<UndoOutcome> }>();

const pendingOps = usePendingOps(props.config, api, {
  onSettled: (op: PendingOp) => {
    const undo = opUndo.get(op.id);
    opUndo.delete(op.id);
    /* "Empty the trash" says how it ended itself (emptyTrash below), and a
     * row somebody cancelled is not announced as done. */
    if (op.op_type === 'trash-empty') {
      void load();
      return;
    }
    /* A permanent delete this explorer queued (one job per storage): its
     * rows stop saying "Deleting…", the job's own summary — the server's
     * sentence for what it deleted, what it did not and why (ops say.go) — is
     * said once, and the trash is read once (#69, finding A15). */
    const purgedRows = purgeJobRows.get(op.id);
    if (purgedRows) {
      purgeJobRows.delete(op.id);
      markPurging(purgedRows, false);
      const words = op.summary || (op.status === 'error' ? opFailure(op, t).text : '');
      if (words && op.status !== 'cancelled') {
        showToast({ message: words }, op.status === 'done' ? FLASH_TOAST_MS : ERROR_TOAST_MS);
      }
      if (trashMode.value) void loadTrash();
      return;
    }
    if (op.status === 'cancelled') {
      const message = op.op_type === 'archive-extract'
        ? t('archive.extraction_cancelled', { count: op.progress_done })
        : t('opc.status.aborted');
      flashToast(message);
    } else if (op.op_type === 'restore' && op.summary) {
      // A restore job says how it ended: how many came back, how many did not
      // and why — the server's sentence (ops say.go), not one built here.
      showToast({ message: op.summary }, op.status === 'done' ? FLASH_TOAST_MS : ERROR_TOAST_MS);
    } else if (op.status === 'error') {
      // Said, not printed: the server's error text is English and sometimes
      // plumbing ("engine libreoffice is not installed on this host").
      flashToast(opFailure(op, t).text);
    } else if (undo) {
      // A rename is one item: no count after it.
      // A bulk rename's message carries its count already.
      undoToast(op.op_type === 'rename' || op.op_type === 'rename-batch' ? undo.message : `${undo.message} (${op.progress_total})`, undo.fn);
    } else if (op.op_type === 'plugin') {
      /* App plugins — the job's own last words, else "<label> finished". */
      flashToast(op.message || t('plugin.done', { label: pluginOpLabel(op) }));
      /* ...and where the job's result sends the person who queued it: one of
       * its outputs, with the app's screen on it (`surface.open`, filex #78 -
       * a conversion carries its person on to what it wrote). The folder
       * is opened by onSurfaceOpen, so the listing is not read twice. ⚠ Not
       * over a screen the person has opened since: the job does not get to
       * take that one away. */
      const go = jobOpenOf(op, { busy: !!pluginView.value || !!appFrameView.value });
      if (go) {
        void onSurfaceOpen(go.plugin, go.open);
        void splitPaneRef.value?.reload();
        return;
      }
    } else if (op.op_type === 'rename') {
      flashToast(t('toast.renamed'));
    } else if (op.op_type === 'rename-batch') {
      flashToast(t('toast.renamed_n', { n: op.progress_done }));
    } else if (op.op_type === 'restore') {
      flashToast(t('toast.restored', { n: op.progress_done }));
    } else {
      const verb =
        op.op_type === 'archive-create'
          ? t('archive.created')
          : op.op_type === 'archive-extract'
            ? t('archive.extraction_completed')
            : op.op_type === 'copy'
              ? t('toast.copied')
              : op.op_type === 'move'
                ? t('toast.moved')
                : t('toast.deleted');
      flashToast(op.op_type.startsWith('archive-') ? verb : `${verb} (${op.progress_total})`);
    }
    void load();
    void splitPaneRef.value?.reload(); /* wiring:d1 — refresh the secondary pane too */
  },
});

const loading = ref(false);
// rootPath confinement (UX): when set, the explorer treats this folder as its
// floor — it opens there, never lists the drives root, and can't navigate
// above it. Security is enforced server-side (X-Filex-Root / token root scope);
// this is purely the clean-embed presentation. `rootFloor` is the virtual form
// (`<storage>/<rel>`) used for path comparisons in multi-storage mode.
const rootPathProp = (props.config.rootPath || '').trim(); // qualified `<adapter>://<rel>`
const rootFloor = rootPathProp.replace('://', '/').replace(/^\/+|\/+$/g, '');
const initialFloorPath = rootFloor || props.config.initialPath || '';
const currentPath = ref<string>(initialFloorPath);

/**
 * How an address change reaches the browser's history. A folder the person
 * navigated to earns a Back/Forward entry; the explorer's own corrections —
 * the first load, a clamped root, a dead-link cleanup, and a load caused BY
 * Back/Forward — only replace the entry they are standing on.
 */
type PathWriteMode = 'push' | 'replace';
interface LoadOptions {
  history?: PathWriteMode;
}
let pendingPathWrite: PathWriteMode = 'push';

/**
 * Commit the address on screen. The watch below writes it to the URL after
 * Vue has batched the change; this variable carries the caller's reason for
 * the change across that gap. Intermediate commits collapse in the watcher
 * the way the watcher already collapsed the path itself.
 */
function commitCurrentPath(path: string, mode: PathWriteMode = 'push') {
  if ((currentPath.value ?? '') === path) return;
  pendingPathWrite = mode;
  currentPath.value = path;
}

function consumePendingPathWrite(): PathWriteMode {
  const mode = pendingPathWrite;
  pendingPathWrite = 'push';
  return mode;
}
/* ⚠⚠ One listing at a time is the one on screen: the NEWEST asked for, and
 * a reload with no path goes where the newest folder load is going
 * (lib/listingTickets - the measured case, a breadcrumb click undone by the
 * late reload of the folder being left, is written there). Declared beside
 * the address it guards, before anything in setup can call a loader. */
const tickets = listingTickets();
const isNewestLoad = (ticket: number) => tickets.isNewest(ticket);
const adapter = ref<string>(props.config.defaultAdapter || 'brf');
const dirname = ref<string>(initialFloorPath);
const files = ref<FileNode[]>([]);
// RBAC effective level for the current directory ('' = ACL not enforced on
// this storage → no gating). Drives which write/manage actions are offered.
const dirPerm = ref<string>('');
/** The level held on the folder a search is of, as its own listing said it;
 *  null when it was not listed (the search went along to another folder).
 *  ⚠ The search answer does not carry one, and must not: an older package
 *  embedded somewhere takes it for leave to upload without asking what kind of
 *  folder it is. Nor is this one handed to a row: hits come from everywhere,
 *  and `dirPerm` is a row's fallback. */
const searchedPerm = ref<string | null>('');
/** The last folder listed, with what its listing said of writing to it. */
let listedFolder: { dir: string; perm: string; readOnly: boolean } | null = null;
/** The listed folder sits on a read-only storage (`read_only` on the index
 *  response). Folded into permCanEdit so every write affordance — toolbar,
 *  sidebar menu, context menu, drop zone, editor mode — reads the same fact. */
const dirReadOnly = ref(false);
// The dead deep-link state: set to the requested path when a listing came
// back 404 (folder doesn't exist) or 403 (RBAC-hidden — rendered identically
// on purpose so a denied folder doesn't reveal that it exists). '' = none.
const notFoundPath = ref<string>('');
// Listing failure that is NOT a dead link (network error, 5xx): remembered so
// the body can render a retryable error state instead of a misleading "this
// folder is empty". Only shown when no listing is visible — a failed
// navigation away from a healthy listing keeps the current list + toast,
// exactly as before.
const loadError = ref<string>('');
let loadErrorPath: string | undefined;
function retryLoad() {
  void load(loadErrorPath);
}

/**
 * The first-paint cache of the DEFAULT view mode (`lib/viewPrefs` writes it
 * from the person's or the instance's default). ⚠ Read here, never written:
 * see below.
 */
const VIEW_MODE_KEY = 'brf-file-explorer:view-mode';
/**
 * The view mode on screen.
 *
 * ⚠⚠ Setting it writes NOTHING global, and that is the fix for the owner's
 * report of 2026-09-21 — "Explore içindeki değişikliklerimiz o klasör özelinde
 * olmalı; tüm klasörlerde görünüm değişikliği geçerli oluyor." It used to
 * write `brf-file-explorer:view-mode` AND the account's global default on
 * every change, under the rule "your last choice becomes the default for every
 * folder you have never set up": switch folder A to grid and folder B, never
 * touched, came up as grid. A change is now recorded against the folder it was
 * made in (the recorder below) and nowhere else; the default is set on purpose
 * in the person's settings or by the operator.
 */
const viewMode = ref<ViewMode>(
  (() => {
    try {
      const stored = localStorage.getItem(VIEW_MODE_KEY);
      if (stored === 'list' || stored === 'grid' || stored === 'gallery') return stored; /* wiring:d2 */
    } catch {
      /* private mode */
    }
    return props.config.viewMode ?? 'list';
  })(),
);
/* cila:a density — Toolbar owns the persisted preference (filex.density);
   mirrored here only so the root `.fe` can carry fe--density-compact. */
const density = ref<'comfortable' | 'compact'>('comfortable');
const searchQuery = ref('');
/** The search answer on screen was cut: more rows matched than came back
 *  (`truncated` on the response; lib/advSearch `advSearchTruncated`). Reset by
 *  every load(), so it can only ever describe the listing that is showing. */
const searchTruncated = ref(false);
/** The manager's search action asks the index for this many hits
 *  (handlers.Manager, managerSearchPage) — the page an older server's full
 *  answer is recognised by. */
const MANAGER_SEARCH_PAGE = 250;
/**
 * How much of each storage its catalog covers, from the last response that
 * said (`storage_info` on every listing and search — lib/catalogCoverage).
 * Kept across loads: the content search (`/api/files/search`) does not carry
 * it, and its banner still has to name a storage the catalog does not cover.
 */
const coverageMap = ref<Record<string, CatalogCoverage | null>>({});
/** #117 — the caller's level at each storage's root, from the last response
 *  that said (`storage_info[].perm`; lib/storageRoot rootLevelsOf). A host's
 *  own `config.storages[].perm` wins over it (rootLevelFor). */
const rootLevels = ref<Record<string, RootLevel>>({});
/** "Catalog everything" per storage, by name: `0` while its scan is being
 *  asked for, the storage's id while the scan is followed. ⚠ Per storage —
 *  one flag for all of them held every storage's button and banner. */
const catalogRuns = ref<Record<string, number>>({});
/* The follower of those scans (lib/storageWatch), made on the first press
 * and stopped with the explorer. */
let catalogWatcher: StorageWatch | null = null;
function catalogWatch(): StorageWatch {
  if (!catalogWatcher) {
    const base = connectionsBase(props.config);
    catalogWatcher = createStorageWatch({
      list: async () => {
        const rows = await api.jsonFetch<WatchedStorageRow[]>(`${base}/api/admin/storages`);
        return Array.isArray(rows) ? rows : [];
      },
    });
  }
  return catalogWatcher;
}
/** Is "Catalog everything" under way for this storage? */
function catalogBusy(storage: string | undefined): boolean {
  return !!storage && storage in catalogRuns.value;
}
// trashMode — true while viewing the filex trash (soft-deleted nodes from the
// backend trash endpoint), entered by opening the virtual `.trash` row and
// exited by any normal navigation (load() resets it). Replaces a brittle
// `currentPath.startsWith('fileman/.trash')` check that never matched the
// filex backend's storage layout, so trash always looked empty.
const trashMode = ref(false);
// The storage the trash view was entered from, so "up" returns there (not the
// global root). Set in loadTrash().
const trashOrigin = ref<string>('');
const trashActive = computed(() => trashMode.value);

/* === gezinti:g1 — the navigation panel's virtual views ===================
 * Recent / Starred / Shared with me / Trash are listings with no folder behind
 * them: the rows come from a per-user endpoint and each carries its own
 * adapter-qualified path, so opening one navigates the ordinary way. The
 * pattern is trashMode's, generalised — including the part that matters most,
 * that load() clears the mode, or the view sticks and every later navigation
 * renders under the wrong heading. */
type NavView = '' | 'search' | 'home' | 'recent' | 'starred' | 'shared' | 'drafts' | 'trash' | 'tag';
const navView = ref<NavView>('');
/** Where the view was entered from, so "up" goes back there. */
const navViewOrigin = ref<string>('');

/**
 * gorunum:v1 — when a row's NAME is not enough to know where it is.
 *
 * Recent, Starred, Shared with me and a tag view each draw rows gathered from
 * every folder in the storage, so two files called `report.pdf` are two
 * identical lines. The listing already knows how to print a row's folder — it
 * did it for search hits only. Trash is left out on purpose: a trashed row's
 * stored path is its trash key, not the folder it came from, so the column
 * would print an internal name.
 */
const crossFolderView = computed(
  () => navView.value !== '' && navView.value !== 'trash' && navView.value !== 'home',
);
/**
 * #207 (audit D3) — Recent, Starred, Shared with me and a tag are in the
 * SERVER's order: the person's own time on each row (opened_at, starred_at,
 * shared_at) newest first, or the order they chose for that view, which is
 * sent to the server as `sort` (navSortParam) so it orders the whole set and
 * not the page in hand. The pane keeps the rows as they came (`relevance`).
 * Before 0.54 the pane re-sorted them, and Recent was seeded "modified ↓":
 * the files' modification order, which is not "what I opened last".
 */
// ⚠ A saved search (#224) is NOT one of them: the search endpoints take no
// `sort`, so a header click there sorted nothing and ran the whole query
// again. Its rows are a smart folder's, sorted here like a folder's.
const serverOrderedView = computed(
  () => navView.value === 'recent' || navView.value === 'starred' || navView.value === 'shared' || navView.value === 'tag',
);

/* === tablo:t1 — per-folder view memory ==================================
 * "x folder'ında son görünüm nasıl kaldı ise öyle görünümde göstermemiz
 * lazım." A folder opens the way you left it. The rule, the cap and the split
 * between what is per-folder and what is a global preference are all argued in
 * `lib/viewPrefs`; this is only the wiring — the two moments the explorer is
 * the one that knows something: a navigation ended, and a person changed a
 * view.
 */

/** An embed's opt-out. A product mounting filex in a two-inch panel does not
 *  want a remembered gallery view arriving from somebody's main window. */
const folderMemoryOn = computed(() => props.config.rememberFolderView !== false);

/**
 * The key the folder on screen is remembered under.
 *
 * `currentPath` is already the qualified `<storage>/<rel>` form, so the first
 * segment is the storage ref — and the ref is swapped for the storage's
 * immutable `uid` when the host supplies one (`config.storages[].uid`), which
 * is the difference between a memory that survives a rename and one that does
 * not. See the note on `folderKey` for what happens until it does.
 *
 * The virtual views (`.recent`, `.starred`, `.tag~x`) have no storage and so
 * key on their own sentinel — which is how Recent gets a remembered sort of
 * its own without a special case anywhere.
 */
const currentFolderKey = computed(() => {
  if (!folderMemoryOn.value) return '';
  const path = String(currentPath.value ?? '').replace(/^\/+|\/+$/g, '');
  /* The listing of every storage is a place too: a person who sorts their
     drives expects them to stay sorted, and `''` would mean "no folder", whose
     changes land on the person's DEFAULT. */
  if (!path) return ROOT_FOLDER_KEY;
  const [first, ...rest] = path.split('/');
  const st = configStorages.value.find((s) => s.name === first);
  return makeFolderKey(st?.uid || first, rest.join('/'));
});

/**
 * The DEFAULT view mode — what a folder nobody has configured opens as: the
 * person's default, else the instance's (`lib/viewPrefs.defaultFolderView`),
 * else this host's `config.viewMode`, else list. Until the account's document
 * has landed, this browser's cached copy of that answer stands in for it.
 */
function defaultViewMode(): ViewMode {
  const d = defaultFolderView().v;
  if (d) return d;
  if (!viewPrefsReady()) {
    try {
      const stored = localStorage.getItem(VIEW_MODE_KEY);
      if (stored === 'list' || stored === 'grid' || stored === 'gallery') return stored;
    } catch {
      /* private mode */
    }
  }
  return props.config.viewMode ?? 'list';
}

/**
 * The stored document landed — or another browser's newer one did when this
 * tab came back to the front, or the operator's default arrived with it.
 * Re-apply the folder on screen: its own memory wins, and a folder with none
 * follows whatever the default now is.
 *
 * ⚠ Unsubscribed with the component: the registry is module-level and two
 * explorers can be mounted at once.
 */
onScopeDispose(
  onViewPrefsApplied(() => {
    if (!viewPrefsReady()) return;
    applyFolderView(currentFolderKey.value);
  }),
);

/**
 * What the folder on screen was last put into — by the applier, or by the
 * recorder after it wrote a change down. The recorder compares against it to
 * tell a person's change from a restore's echo, and to know WHICH field
 * changed.
 *
 * ⚠⚠ A record and not a `restoring = true … false` fence: Vue's watchers are
 * asynchronous, so a fence around an assignment is already back down by the
 * time the recorder runs, and every navigation would record itself as a
 * deliberate choice — walking through a folder would configure it.
 */
let applied: { key: string; v: ViewMode; k: string; d: string } | null = null;

/** A navigation ended (or the defaults changed): put this folder back the way
 *  it was left — its own memory, else the default, field by field. */
function applyFolderView(key: string) {
  if (!key && folderMemoryOn.value) return;
  touchFolder(key); // LRU clock — only bumps folders already remembered
  const p = key ? resolveFolderView(key) : {};
  /* ⚠ The `else` halves matter as much as the `if`s. Without them a folder
   * with no memory of its own would inherit whatever the PREVIOUS folder was
   * put into — walk from a remembered gallery into a plain folder and it
   * comes up as a gallery, which is the leak wearing a different hat. */
  const wantView = p.v ?? defaultViewMode();
  if (wantView !== viewMode.value) viewMode.value = wantView;
  if (p.k) applySort(p.k, p.d ?? defaultSortDir(p.k));
  else {
    const g = defaultSort();
    applySort(g.key, g.dir);
  }
  applied = { key, v: viewMode.value, k: activeSortKey(), d: activeSortDir() };
}

/**
 * tablo:t1 — hand `lib/viewPrefs` its transport.
 *
 * The document lives on the user row (migration 00039), so this is the one
 * place that knows the base URL, the auth headers and the credentials mode.
 * Started in `onMounted`, i.e. in the same turn as the first listing — the
 * prefs are a single row and the listing has to walk a storage, so the prefs
 * land first in practice, and nothing is applied to a folder until they do.
 */
onMounted(() => {
  /* The one transport (`lib/viewPrefsHttp`), shared with the admin app. A
   * no-op when the host already attached it — which the admin app does on
   * sign-in, because its tables keep their columns in the same document. */
  attachViewPrefsHttp({
    apiBase: props.config.apiBase ?? '',
    headers: buildAuthHeaders,
    credentials: api.credentialsMode(),
  });
});

/* ⚠ `flush: 'post'` so this is the LAST word in the tick. A tab switch sets
 * the path and the tab's own remembered view mode in the same turn; running
 * before it would apply the folder's memory and then have the tab overwrite
 * it, which is the one arrangement in which the feature silently does nothing
 * on exactly the gesture people use most.
 *
 * ⚠⚠ `viewPrefsReady()` is a DEPENDENCY, not a guard, and that is what stops
 * the flash the other way round: the first folder is usually open before the
 * document lands, so this has to re-run when it does. Reading it here means
 * the applier fires once more the moment the answer exists, and the folder
 * settles into its remembered view without anybody having navigated again. */
watch(
  [currentFolderKey, () => viewPrefsReady()],
  ([key, rdy]) => {
    if (!rdy) return;
    applyFolderView(key);
  },
  { immediate: true, flush: 'post' },
);

/**
 * A person changed a view. Record it against THE FOLDER — and only the field
 * that changed: switching to grid records the view mode and leaves the
 * folder's sort following the default, so a default sort chosen later still
 * reaches it.
 *
 * ⚠⚠ Nothing global is written here or anywhere else on a click. This is the
 * fix for "tüm klasörlerde görünüm değişikliği geçerli oluyor".
 *
 * ⚠ A host that switched the per-folder memory OFF (`rememberFolderView:
 * false`) has no folder to record against (`currentFolderKey` is ''), and asked
 * for one arrangement everywhere — so for it, and only for it, a change is the
 * person's default.
 */
watch(
  () => [currentFolderKey.value, viewMode.value, activeSortKey(), activeSortDir()] as const,
  ([key, v, k, d]) => {
    /* ⚠ Nothing is recorded before the document has landed: until then the
     * state on screen is this session's defaults, not the person's choices. */
    if (!viewPrefsReady()) return;
    if (!applied || applied.key !== key) return; // a navigation — the applier's turn
    const patch: { v?: ViewMode; k?: typeof k; d?: typeof d } = {};
    if (v !== applied.v) patch.v = v;
    if (k !== applied.k || d !== applied.d) {
      patch.k = k;
      patch.d = d;
    }
    applied = { key, v, k, d };
    if (!Object.keys(patch).length) return;
    if (key) rememberFolder(key, patch);
    else if (!folderMemoryOn.value) setPersonFolderDefault(patch);
  },
  /* ⚠⚠ `post`, and registered AFTER the applier: a navigation changes
   * `currentFolderKey`, which both watchers depend on. Pre-flush this would
   * run first, while the view state is still the folder you LEFT, and record
   * that folder's setup against the one you arrived in. */
  { flush: 'post' },
);

/* "Forget this folder's view" (the column menu): put the folder on screen
 * back onto the default straight away, rather than at the next navigation. */
watch(
  () => folderIsRemembered(currentFolderKey.value),
  (now, was) => {
    if (was && !now && viewPrefsReady()) applyFolderView(currentFolderKey.value);
  },
);
/** The tag being browsed while navView === 'tag' ('' otherwise). */
const navTag = ref<string>('');
/** …and which KIND of it (etiket:k2, v0.43): 'personal', 'team', or '' for
 *  both — what a `#.tag~x` link from before kinds existed still opens. */
const navTagKind = ref<TagKind | ''>('');
/** Sentinel parked in `dirname` so the breadcrumb can label the view. The tag
 *  view's sentinel is built per tag (`makeTagSegment`) — see lib/listing. */
const NAV_VIEW_DIRNAME: Record<Exclude<NavView, '' | 'trash' | 'tag'>, string> = {
  home: '.home',
  recent: '.recent',
  search: '.search',
  starred: '.starred',
  shared: '.shared',
  drafts: '.drafts',
};

/**
 * A path that is a virtual view rather than a folder. Used by load() so a
 * sentinel reaching it — a restored tab, a pasted `#.tag~invoices`, a reload,
 * the breadcrumb's own crumb — opens the VIEW instead of asking the backend
 * for a folder called `.starred` and landing on "not found". (That was already
 * true of the four shipped views; the tag view would have inherited it.)
 */
function virtualViewOf(
  path: string,
): { kind: Exclude<NavView, ''>; tag: string; tagKind: TagKind | '' } | null {
  /* ⚠ The "is this a sentinel at all?" half is `lib/listing`'s
     `isVirtualViewPath`, not a second reading of the map here: FilePane has to
     answer the same question before it qualifies a path (a qualified sentinel
     becomes an adapter and stops being translatable), and two answers to it is
     how the breadcrumb ended up printing `.starred`. This function adds only
     what the panel needs on top: WHICH view. */
  if (!isVirtualViewPath(path)) return null;
  const clean = String(path ?? '').replace(/^\/+|\/+$/g, '');
  if (savedSearchId(clean)) return { kind: 'search', tag: '', tagKind: '' };
  const tag = tagOfPath(clean);
  if (tag) return { kind: 'tag', tag, tagKind: tagKindOfPath(clean) };
  const kind = clean.slice(1) as Exclude<NavView, '' | 'tag'>;
  return { kind, tag: '', tagKind: '' };
}

// When the caller can see exactly ONE storage, the multi-storage root is a
// one-row list that carries no information — the user clicks through it every
// single time. Treat that storage as the floor instead: open it directly and
// stop offering an "up" that only leads back to the one row.
//
// Empty string means "not in that situation" (single-storage mode, or more
// than one storage visible), which leaves every existing path untouched.
const soleStorageName = computed(() => {
  if (!multiStorageRoot.value) return '';
  const list = configStorages.value;
  return list.length === 1 ? list[0].name : '';
});

// canGoUp/goUp — toolbar's "↑ Up one level" button. In single-storage
// mode "" means the storage root; in multi-storage mode "" means
// the global root (storage list). Both → no parent → button hidden.
const canGoUp = computed(() => {
  const p = (currentPath.value ?? '').replace(/^\/+|\/+$/g, '');
  if (rootFloor && p === rootFloor) return false; // at the confined floor — nowhere above
  if (soleStorageName.value && p === soleStorageName.value) return false;
  return p.length > 0;
});

// True when the explorer is showing the synthetic storage list and
// there's no real backend folder to mutate. New Folder / Upload /
// Paste are hidden in this state.
const atVirtualRoot = computed(() => {
  // gezinti:g1 — a virtual view (Recent / Starred / Shared with me) has no
  // backend folder behind it either. "New folder" there would have to invent a
  // destination, and "upload" would have to guess one.
  //
  // ⚠ gorunum:v3-shell — Home is in that set, and it is now the LANDING view,
  // so the "+ New" menu opens with its three rows disabled on the first screen
  // a person sees. That is deliberate and it is not a bug to "fix" by picking
  // a drive: with several storages there is no honest answer to "upload where",
  // and an entry that silently chose one would put somebody's file in a place
  // they did not name. (With exactly one visible storage the question does not
  // arise — `soleStorageName` opens that storage as the root, so "My files" is
  // a real folder.) The reference stand enables it because it has one drive.
  if (navView.value && navView.value !== 'trash') return true;
  if (!multiStorageRoot.value) return false;
  return !((currentPath.value ?? '').replace(/^\/+|\/+$/g, ''));
});

/* surucu:d1-scope — WHERE THE FILTER ROW IS DRAWN, 2026-09-13.
 *
 * ⚠⚠ There is no longer a LIST of places. The row is drawn everywhere, and the
 * only question left is which SHAPE it takes — and that is answered by what the
 * rows are, not by which view you are in:
 *
 *     rows are files  → the whole row (Type · People · Modified · Size · find ·
 *                       sort · ⋮). A folder, the trash, Starred, Shared,
 *                       Recent, a tag — "it is a listing like any other"
 *                       (owner, on the tag view), and the four chips answer
 *                       from fields those rows carry.
 *     rows are not    → the name box alone. The drive list (each row is a
 *                       storage) and Home (three blocks of cards).
 *
 * ⚠ It used to be `!atVirtualRoot`, which is a different question altogether:
 * that flag answers "is there a backend folder here to create in / upload to".
 * Borrowing it cost the row its place in six views at once, including the two
 * the owner asked for it back in ("root folder'da filtre barı kalsın … orada
 * adam isterse storage ismi aratabilir" and "Home sayfasında da filtreleme
 * barını getirelim").
 */
/** Home's body is three blocks of cards, not a listing — name box only. The
 *  drive root reaches the same shape through the pane's own `atVirtualRoot`,
 *  because a pane knows when it is showing drives and both panes can be. */
const filterRowMode = computed<'full' | 'find'>(() =>
  navView.value === 'home' ? 'find' : 'full',
);

/**
 * Where "up" goes from here, or null when this is as far up as the explorer
 * goes (the drives root, the confined floor, the one storage it opens as its
 * root). One answer for the Up button, Alt+↑ / Backspace and a host's
 * `canGoUp()` / `goUp()` (task #491), so they cannot disagree.
 */
function upTarget(): string | null {
  // Leaving the trash view returns to the storage it was opened from, not the
  // global storage-list root.
  if (trashMode.value) return trashOrigin.value;
  /* gezinti:g1 — the other virtual views behave the same way. */
  if (navView.value) return navViewOrigin.value;
  const cur = (currentPath.value ?? '').replace(/^\/+|\/+$/g, '');
  if (!cur || cur === rootFloor) return null;
  // The button is hidden here, but Alt+↑ / Backspace still route through.
  if (soleStorageName.value && cur === soleStorageName.value) return null;
  const idx = cur.lastIndexOf('/');
  let parent = idx === -1 ? '' : cur.slice(0, idx);
  // Never step above the confined floor.
  if (rootFloor && !(parent === rootFloor || parent.startsWith(rootFloor + '/'))) parent = rootFloor;
  return parent;
}

function goUp() {
  const target = upTarget();
  if (target !== null) void load(target);
}

/** A host's "up" (task #491): resolves true when the explorer moved. */
async function goUpFromHost(): Promise<boolean> {
  const target = upTarget();
  if (target === null) return false;
  await load(target);
  return true;
}

/**
 * A host's "dismiss" (task #491; a phone's Back): close the explorer's layer
 * in front and say whether there was one. In order:
 *
 *   1. a dialog, a menu or the tour (lib/hostLayers): the one in front gets
 *      the Escape a keyboard would press on it, so its own rules apply (a busy
 *      dialog stays, a draft asks first);
 *   2. the Connections / API keys overlay, the navigation drawer, the
 *      narrow-screen details panel: the layers the explorer's own Escape
 *      closes (keyboard `onClose`), one per call.
 *
 * `false` means nothing was open: the host goes on to `goUp()`, and from the
 * top to whatever leaving means for it.
 */
function closeTopLayer(): boolean {
  const front = topLayerElement(rootEl.value);
  if (front) {
    pressEscape(front);
    return true;
  }
  if (anyOverlayOpen.value) {
    closeOverlays();
    return true;
  }
  if (navDrawerOpen.value) {
    closeNavDrawer();
    return true;
  }
  if (isNarrow.value && showInspector.value) {
    closeInspector();
    return true;
  }
  return false;
}

/**
 * gorunum:v1 — what the ACTIVE view is showing, in the order it shows it.
 *
 * A shift-range is arithmetic over a list, and this used to run it over
 * `files` — the backend's answer — while the user was looking at a sorted or
 * folder-hoisted one. Measured on a seeded storage: shift-clicking the first
 * and fourth visible rows selected eight, because the folder the view had
 * lifted to the top still sat last in `files`. The view now says what it drew
 * (`display-order`) and the range is computed over that; `files` remains the
 * fallback for the moment before the first paint and for surfaces that publish
 * nothing.
 */
const displayOrder = ref<FileNode[]>([]);

/**
 * gorunum:v1 — where the previewed file sits in what the user is looking at.
 *
 * Counted over the DISPLAYED order, not over `files`: the viewer's "3 of 9"
 * and its chevrons have to agree with the listing behind them, and that order
 * is the view's, not the backend's. Directories are skipped — the viewer
 * cannot open one, so counting them would promise a step that does nothing.
 */
const previewables = computed<FileNode[]>(() =>
  (displayOrder.value.length ? displayOrder.value : files.value).filter((n) => n.type !== 'dir'),
);
const previewPosition = computed(() => {
  const list = previewables.value;
  const path = previewTarget.value?.path;
  const i = path ? list.findIndex((n) => n.path === path) : -1;
  return { index: i === -1 ? 0 : i + 1, total: i === -1 ? 0 : list.length };
});
async function onPreviewNav(delta: number) {
  const list = previewables.value;
  const i = list.findIndex((n) => n.path === previewTarget.value?.path);
  if (i === -1) return;
  const next = list[i + delta];
  if (!next) return;
  /* wiring:e2 fxe — the next file is a single encrypted file: its unlock. */
  if (isFxeRow(next) && !e2eActive.value && !next.e2e_root) {
    showPreview.value = false;
    void e2eFiles.open(next);
    return;
  }
  /* wiring:e2 — inside an encrypted folder the next file is decrypted
     BEFORE it becomes the preview target; switching first handed the viewer
     the raw URL, i.e. ciphertext. */
  if (e2eUnlocked.value && next.type === 'file') {
    try {
      await e2eFetchDecrypted(next);
    } catch {
      flashToast(t('e2e.decrypt_failed'));
      return;
    }
  }
  previewTarget.value = next;
}
/**
 * #110: the viewer saved the file in view (an app's interface, the code or
 * Markdown editor). Its row says the new size and time at once, here and in
 * the listing behind the viewer, instead of what the file was when it was
 * opened; the next listing of the folder brings the server's own numbers.
 */
function onPreviewSaved(saved: { path: string; size?: number }): void {
  if (e2eUrls.has(saved.path)) previewCopyOld = saved.path;
  const encrypted = e2eNames.rootOf(saved.path);
  if (encrypted) void e2eNews.say(encrypted, 'saved', saved.path);
  const at = Date.now();
  const rows = new Set<FileNode>([...files.value, ...displayOrder.value]);
  if (previewTarget.value) rows.add(previewTarget.value);
  for (const n of rows) {
    if (n.path !== saved.path) continue;
    if (typeof saved.size === 'number') n.size = saved.size;
    n.last_modified = at;
  }
}
const selection = useSelection(() => (displayOrder.value.length ? displayOrder.value : files.value));
watch(
  () => [...selection.selected.value],
  () => {
    emit(
      'selection-change',
      /* wiring:e2 names — `basename` stays what the server calls the item
         (hosts pass it back to the API); an encrypted-names row adds its
         plaintext as `display_name` for a host that draws it. */
      selection.nodes.value.map((n) => ({
        path: n.path,
        basename: storedName(n),
        type: n.type,
        ...(n.e2e_stored ? { display_name: n.basename } : {}),
      })),
    );
    // Presence focus: a single selected file is what the user is "on"; a
    // multi-select or folder selection clears it.
    // ⚠ wiring:e2 names — presence is broadcast by the SERVER to everyone in
    // the folder: the stored name, never the plaintext one.
    const focusFiles = selection.nodes.value.filter((n) => n.type === 'file');
    // wiring:e2 vault — a vault's names never leave this tab.
    realtime.setFocus(focusFiles.length === 1 && !vault.isVaultRow(focusFiles[0]) ? storedName(focusFiles[0]) : null);
  },
);

const clipboard = ref<ClipboardState>({ mode: null, items: [], sourcePath: null });

const capabilitiesData = ref<Capabilities | null>(null);

/** The host's choice, else the server's default (`default_open_trigger`). */
const openTriggerInForce = computed<'single' | 'double'>(
  () => props.config.openTrigger ?? capabilitiesData.value?.default_open_trigger ?? 'double',
);

/**
 * `GET /api/capabilities`, asked once — RETRIED, and AWAITABLE.
 *
 * ⚠⚠ This used to be a fire-and-forget `.then(…).catch(() => {})` in
 * `onMounted`, and that one swallowed catch was a silent, page-wide feature
 * kill. Everything gated on capabilities reads a ref that a failed or slow
 * call simply leaves null: app plugins (`pluginsEnabled` below), OnlyOffice,
 * draw.io, new-document types. Nothing retried, so ONE
 * unlucky request — a reload during a backend restart, a proxy hiccup — turned
 * every plugin deep link on that page load into a no-op, for the whole life of
 * the page, with nothing in the console to say why.
 *
 * ⚠⚠ And it was a RACE as well as a failure mode. A notification's deep link
 * arrives from the host (Explore.vue → `openAppTarget`) as soon as the row is
 * revealed, which can be before this answer lands; `openAppTarget` then read
 * `pluginsEnabled` as false and returned. Awaiting THIS PROMISE is the fix —
 * not a delay before trying, which would only move the coin toss.
 *
 * ⚠ `settled`, not `loaded`: a caller waits for the question to be ANSWERED,
 * including "the server would not say". Resolving only on success would hang
 * every awaiting caller on an instance that has no such endpoint.
 */
const CAPABILITIES_TRIES = 3;
let capabilitiesSettled: Promise<void> | null = null;

function loadCapabilities(): Promise<void> {
  if (capabilitiesSettled) return capabilitiesSettled;
  if (!api.endpoints.capabilities) {
    capabilitiesSettled = Promise.resolve();
    return capabilitiesSettled;
  }
  capabilitiesSettled = (async () => {
    for (let attempt = 1; attempt <= CAPABILITIES_TRIES; attempt++) {
      try {
        capabilitiesData.value = await api.capabilities();
        return;
      } catch (e) {
        if (attempt === CAPABILITIES_TRIES) {
          // ⚠ SAID, not swallowed. The host logs this (Explore.vue →
          // onExplorerError) so "my apps disappeared" has an answer in the
          // console instead of being indistinguishable from "this instance
          // has no apps".
          emit('error', {
            message: `capabilities: ${(e as Error)?.message ?? String(e)}`,
            context: { what: 'capabilities', attempts: attempt },
          });
          return;
        }
        await new Promise((r) => setTimeout(r, 200 * attempt));
      }
    }
  })();
  return capabilitiesSettled;
}

/**
 * The same question again, when the server says the apps changed
 * (lib/appsNews): whether there are any, what the New menu can make, whether a
 * link can be shortened. An answer that did not change moves nothing, no
 * answer keeps the one there is, and while a file is open in the viewer it
 * waits for the viewer to close: the ONLYOFFICE address in it decides what is
 * open there.
 */
let capabilitiesAsked = 0;
let heldCapabilities: Capabilities | null = null;
async function refreshCapabilities(): Promise<void> {
  if (!api.endpoints.capabilities) return;
  const mine = ++capabilitiesAsked;
  let now: Capabilities;
  try {
    now = await api.capabilities();
  } catch {
    return;
  }
  if (mine !== capabilitiesAsked) return;
  heldCapabilities = null;
  if (JSON.stringify(now) === JSON.stringify(capabilitiesData.value)) return;
  if (showPreview.value) heldCapabilities = now;
  else capabilitiesData.value = now;
}
onBeforeUnmount(onAppsNews(() => void refreshCapabilities()));

/* zaman:z3 — the two clock tiers only an explorer instance can know: the zone
 * its host configured, and the account behind its credential when that
 * credential is a person's. Ranked in lib/timezone, never here. */
const showTimeZone = ref(false);
/** `/api/auth/me` once per mount — the account's time zone and the avatar ask
 *  the same question, and a second request for one answer is a cost for
 *  nothing. A failure is forgotten, so the next asker tries again. */
let meOnce: Promise<MeBody | undefined> | null = null;
interface MeBody {
  user?: (AccountPerson & SettingsUser) | null;
}
function fetchMeOnce(): Promise<MeBody | undefined> {
  if (!meOnce) {
    meOnce = api.jsonFetch<MeBody | undefined>(`${connectionsBase(props.config)}/api/auth/me`);
    meOnce.catch(() => {
      meOnce = null;
    });
  }
  return meOnce;
}

const tzOwner = useExplorerTimeZone({
  config: () => props.config,
  capabilities: capabilitiesData,
  fetchMe: () => fetchMeOnce(),
});

/* === The bell and the avatar, for a host that cannot fill the slot ========
 *
 * 2026-09-27, owner: the desktop app raised an OS notification for every row
 * and had nowhere inside its window to read one, and its header had no account
 * menu at all — while the web draws both. The desktop mounts
 * `<filex-explorer>`, which no slot reaches (see ExplorerConfig.brand), so the
 * explorer draws them itself when the host asks (`config.notifications`,
 * `config.account`). The components are the web's own, moved into this
 * package; only the transport (this explorer's credential) and the landing
 * (this explorer, navigated in place) are the explorer's.
 */

/**
 * The feed the explorer's own bell reads — `null` unless the host asked.
 *
 * ⚠ Decided once, at setup, like `api` itself: a host that turns the bell on
 * or off re-mounts the explorer (the desktop swaps the whole element on an
 * account switch), and a feed created mid-life would start with no baseline.
 */
const notifFeed: NotificationFeed | null = props.config.notifications
  ? (reactive(
      createNotificationFeed({
        // The server says each row in the language on screen (`lang=`).
        // Panel pages only for a host that opens them: without one the row stays
        // what it was, never a click that does nothing.
        transport: notificationsTransport(api.jsonFetch, connectionsBase(props.config), {
          panel: !!props.config.notifications.openPanel,
        }),
        errorText: (e) => (e as Error)?.message || t('inspector.error'),
        onRead: () => props.config.notifications?.onRead?.(),
      }),
    ) as NotificationFeed)
  : null;
let notifTimer: ReturnType<typeof setInterval> | null = null;
let stopBellNews: (() => void) | null = null;
onMounted(() => {
  const cfg = props.config.notifications;
  if (!notifFeed || !cfg) return;
  void notifFeed.refreshFeed();
  // ⚠ One loop per explorer, and none at all when the host already polls
  // (the desktop's main process does, for the OS notifications) — it hands
  // the count over instead, and a count that disagrees with the list's
  // refreshes the list (acceptCount).
  if (cfg.poll !== false) notifTimer = setInterval(() => void notifFeed.syncUnread(), NOTIFY_POLL_MS);
  cfg.onUnread?.((n) => void notifFeed.acceptCount(n));
  // The live socket says when there is something new, whoever polls; the loop
  // is what is left when it is down.
  stopBellNews = onBellNews(() => void notifFeed.syncUnread(true));
});
onBeforeUnmount(() => {
  stopBellNews?.();
  if (notifTimer) clearInterval(notifTimer);
  notifTimer = null;
});
// The words are the server's, said in the ACCOUNT's language: a host that
// changes the language changes the account's (the web panel, the desktop app),
// so another language on screen asks again and every row is said anew.
watch(locale, () => {
  if (!notifFeed) return;
  void notifFeed.refreshFeed();
  if (notifFeed.panelOpen) void notifFeed.fetchMine();
});

/**
 * The administrators' door on the bell — when the host gave one AND the server
 * says this is an administrator: the capabilities' own verdict for this
 * credential, or the account's role when the avatar asked `/api/auth/me`. A
 * door drawn for everybody would send an ordinary person to a console that
 * bounces them.
 */
const notifManageHref = computed(() => {
  const href = props.config.notifications?.manage?.href;
  if (!href) return undefined;
  const admin = callerAdmin.value || accountPerson.value?.role === 'admin';
  return admin ? href : undefined;
});
function onNotifManage() {
  props.config.notifications?.manage?.open();
}

/** Resolves once the first listing has landed — a reveal must not race it,
 *  or the mount's own `load()` would finish last and take the reader back. */
let markFirstLoad: () => void = () => {};
const firstLoad = new Promise<void>((resolve) => {
  markFirstLoad = resolve;
});

/**
 * Take the reader to a notification's destination, IN THIS EXPLORER: the
 * folder with the row selected (and the app screen the notice asked for), the
 * Trash view with the deleted item selected, an app's home view, or — for a
 * share — the public page in a new window. `none` goes nowhere.
 *
 * ⚠⚠ The destination comes from `resolveNotificationTarget`, the ONE resolver
 * the web bell, the browser toast and the desktop OS toast all use; this only
 * carries it out. It is exposed (and forwarded by the web component) so the
 * desktop app hands a clicked OS notification to the same code its in-window
 * bell uses, instead of re-mounting the explorer and ticking checkboxes from
 * outside.
 *
 * ⚠ The row is selected through the explorer's own selection, after the
 * listing has finished — `onOpenOpOutput`'s shape. A host that ticked the
 * row's checkbox from outside had to retry for eight seconds, because the
 * listing clears the selection when it lands and the host could not see when.
 */
async function revealNotification(dest: NotificationDestination): Promise<boolean> {
  await firstLoad;
  if (dest.kind === 'none') return false;
  if (dest.kind === 'share') {
    // A public share page is an anonymous web page, not a place in this
    // explorer — a new window (the desktop's window-open handler sends it to
    // the system browser).
    window.open(shareHref(dest.token, connectionsBase(props.config)), '_blank', 'noopener');
    return true;
  }
  if (dest.kind === 'app') {
    await loadCapabilities();
    await pluginActions.refresh();
    await openPluginHome(`${dest.plugin}/${dest.view}`);
    return true;
  }
  if (dest.kind === 'admin') {
    const openPanel = props.config.notifications?.openPanel;
    openPanel?.(dest.page, dest.record);
    return !!openPanel;
  }
  if (dest.kind === 'settings') {
    if (dest.pane === API_KEYS_PLACE) {
      if (callerIsApp.value) return false;
      openTokens();
      return true;
    }
    // The person's own settings, over what is on screen. An embed without the
    // dialog has nothing to open.
    if (!props.config.account?.settings) return false;
    openSettings(dest.pane);
    return true;
  }
  const address = explorerPathOf(dest);
  if (!address) return false;
  // The explorer's own address forms: a view sentinel as it is, a folder as
  // the breadcrumb hands it over (`onNavigate`).
  if (address === TRASH_VIEW_PATH) await load(TRASH_VIEW_PATH);
  else await load(multiStorageRoot.value ? wireToVirtual(address) : stripAdapter(address));
  const pick = dest.select;
  if (pick) {
    const node = files.value.find((f) => sameRowPath(f.path, pick));
    if (node) {
      selection.click(rowKeyOf(node));
      // A big folder draws only the rows near the viewport (useVirtualWindow):
      // the pane scrolls to the row's computed place first, so the element
      // looked up below exists however far down the folder it is.
      await mainPaneRef.value?.revealPath(node.path);
      await nextTick();
      const row = Array.from(rootEl.value?.querySelectorAll<HTMLElement>('[data-fe-path]') ?? []).find((el) =>
        sameRowPath(el.getAttribute('data-fe-path'), pick),
      );
      row?.scrollIntoView({ block: 'center' });
    }
  }
  if (dest.kind === 'folder' && dest.open) {
    const path = dest.select || address;
    await openAppTarget({ plugin: dest.open.plugin, action: dest.open.action, view: dest.open.view, path });
  }
  return true;
}

/** A bell row (or a full-list row) was clicked — already marked read. */
function onNotificationOpen(item: NotificationRowData) {
  void revealNotification(resolveNotificationTarget(item.target));
}

/* ── the avatar ─────────────────────────────────────────────────────────── */

/* ── the account's language (#191) ─────────────────────────────────────── */

/** A PERSON is behind this credential (a cookie session or their own API key). */
const personCaller = computed(() => (props.config.callerKind ?? capabilitiesData.value?.caller_kind) === 'user');
/** The account behind this credential, as lib/explorerLocale asks it. */
function accountLanguageDeps(): AccountLanguageDeps {
  return {
    person: personCaller.value,
    embedded: embedded.value,
    host: props.config.locale,
    me: fetchMeOnce,
    updateProfile: (patch) => userSettingsApi(api.jsonFetch, connectionsBase(props.config)).updateProfile(patch),
  };
}
/**
 * Takes the language of the account behind this credential (`users.locale`,
 * from `/api/auth/me`) - lib/explorerLocale `accountLanguage` says when it is
 * asked, and when an account with none takes the host's (the web and desktop
 * apps, never an embed).
 */
function adoptAccountLocale(): void {
  void accountLanguage(accountLanguageDeps())
    .then((own) => {
      if (own) accountLocale.value = own;
    })
    .finally(() => {
      accountLocaleAnswered.value = true;
    });
}
const accountLocaleAnswered = ref(false);
/** The language is decided: the account answered, or there is none to ask. */
const languageSettled = computed(
  () => accountLocaleAnswered.value || (!personCaller.value && !!(props.config.callerKind ?? capabilitiesData.value)),
);
// Only for a PERSON's credential - the same question the account's time zone
// asks (useExplorerTimeZone): an app's token is nobody's account, and its
// host's language stays.
let accountLocaleAsked = false;
watch(
  personCaller,
  (person) => {
    if (!person) {
      accountLocale.value = '';
      return;
    }
    if (accountLocaleAsked) return;
    accountLocaleAsked = true;
    adoptAccountLocale();
  },
  { immediate: true },
);
// The host moved to another language while mounted: follow it (a host that
// binds its language to the account - the web panel, the desktop app - has
// written the account already). ⚠ Not in an embed: there the host's language
// ranks below the account's, so a new default from the host changes nothing
// the account said.
watch(
  () => props.config.locale,
  () => {
    if (embedded.value) return;
    accountLocale.value = '';
  },
);

/* ── an embed's own language setting (#275) ────────────────────────────── */

/** "⋯" → Language: an embed's only door to its language (lib/explorerLocale). */
const showLanguage = ref(false);
/** What this explorer speaks with no pick of this browser's - the dialog's first row names it. */
const embedLocaleFallback = computed(() =>
  resolveExplorerLocale({
    embedded: true,
    chosen: '',
    account: accountLocale.value,
    browser: navigatorLanguages(),
    host: props.config.locale,
  }),
);
/** A language picked in the embed's dialog: this browser, and a personal embed's account. Applied at once, without remounting. */
function pickEmbedLocale(code: string): void {
  const picked = pickEmbedLanguage(code, accountLanguageDeps());
  if (picked && personCaller.value) accountLocale.value = picked;
}
// An embed asks this server which languages it offers (its language packs),
// or the browser's language could only ever match English or Turkish. Once
// per page: a host that loaded the list itself, or a second explorer, costs
// no second request. Not on the app surfaces - the web app reads the list
// with its branding and the desktop app per account.
onMounted(() => {
  if (!embedded.value) return;
  void loadLocalesOnce({
    base: connectionsBase(props.config),
    headers: () => api.authHeaders(),
    timeoutMs: LOCALES_LIST_TIMEOUT_MS,
  });
});

/** Who is signed in — the host's word, or `/api/auth/me` with this credential. */
const accountPerson = ref<(AccountPerson & SettingsUser) | null>(props.config.account?.person ?? null);
onMounted(() => {
  if (!props.config.account || props.config.account.person) return;
  fetchMeOnce()
    .then((body) => {
      accountPerson.value = body?.user ?? null;
    })
    .catch(() => {
      /* the avatar draws its fallback glyph and label; nothing else waits on it */
    });
});

/**
 * The toolbar's "⋯" rows, CLAIMED — the same contract the web page uses
 * (Toolbar `fe:header-menu`): setting `claimed` synchronously tells the
 * toolbar to stop drawing its own "⋯" for them, so the corner holds one menu.
 *
 * ⚠ Only when the host asked for the avatar. Without `config.account` this
 * explorer claims nothing and a listening page (the web's Explore.vue) keeps
 * the job it has always had. When it DOES claim, the event stops here, so a
 * page listener cannot fold the same rows into a second menu.
 */
const explorerMenuRows = ref<ExplorerMenuRow[]>([]);
let runExplorerMenuRow: ((key: string) => void) | null = null;
function onOwnHeaderMenu(ev: Event) {
  if (!props.config.account) return;
  const detail = (ev as CustomEvent).detail as
    | { items?: ExplorerMenuRow[]; run?: (key: string) => void; claimed?: boolean }
    | undefined;
  if (!detail || !Array.isArray(detail.items)) return;
  detail.claimed = true;
  ev.stopPropagation();
  explorerMenuRows.value = detail.items;
  runExplorerMenuRow = typeof detail.run === 'function' ? detail.run : null;
}
onMounted(() => rootEl.value?.addEventListener('fe:header-menu', onOwnHeaderMenu));
onBeforeUnmount(() => rootEl.value?.removeEventListener('fe:header-menu', onOwnHeaderMenu));

const accountRows = computed<AccountAction[]>(() => {
  const acc = props.config.account;
  if (!acc) return [];
  const person = accountPerson.value;
  const hostRows = typeof acc.actions === 'function' ? acc.actions(person) : acc.actions ?? [];
  // The person's own settings, first — opened HERE (below), not by the host.
  const own = acc.settings
    ? [{ key: SETTINGS_ROW, label: t('userSettings.open'), icon: 'account' }, ...hostRows]
    : hostRows;
  const tail = typeof acc.tail === 'function' ? acc.tail(person) : acc.tail ?? [];
  // The rows whose control this explorer draws itself stay out of the menu
  // (EXPLORER_DRAWN_ROWS) — measured in the desktop window: Grid, Gallery and
  // Details sat in the avatar two inches from the view switcher and the ⓘ.
  const drawn = EXPLORER_DRAWN_ROWS.filter((k) => k !== 'inspector' || props.config.showInfoPanel !== false);
  // ⚠ With the settings dialog here, the explorer rows whose control it
  // carries leave the menu (lib/accountMenu SETTINGS_DIALOG_ROWS, the list
  // the web page uses too): one door each.
  const inDialog = acc.settings ? SETTINGS_DIALOG_ROWS : [];
  return accountMenuRows(own, explorerMenuRows.value, {
    omit: [...drawn, ...inDialog, ...(acc.omit ?? [])],
    tail,
  });
});

/** One place a row is acted on: the explorer's through its own handler (the
 *  SAME one its "⋯" uses), the host's through the host. */
function onAccountSelect(key: string) {
  const own = explorerRowKey(key);
  if (own !== null) {
    runExplorerMenuRow?.(own);
    return;
  }
  if (key === SETTINGS_ROW && props.config.account?.settings) {
    openSettings();
    return;
  }
  props.config.account?.select(key, accountPerson.value);
}

/* ── the user settings dialog, in this window ───────────────────────────
 *
 * Owner, 2026-09-27: *"Kullanıcı ayarları uygulamanın İÇİNDE açılsın"* — the
 * desktop app used to send the person to the web app in their browser for it.
 * The dialog is the admin app's own (components/UserSettingsDialog.vue, moved
 * into this package); what it needs from a host is built here from this
 * explorer's own state: its credential for the account's endpoints, the person
 * `/api/auth/me` answered, its capabilities, its toast, the account zone it
 * registered (`tzOwner`) and its own theme mode.
 *
 * ⚠ The rows only some surfaces have are the HOST's to give
 * (`account.settings` as an object, task #258): the desktop app hands in its
 * language, its click setting and its own notifications, which moved here
 * from its own settings screen - one door each. The start page, the
 * desktop-app downloads and the browser's notifications are the admin app's
 * and are not drawn in an explorer.
 */
const SETTINGS_ROW = 'user-settings';
const settingsOpen = ref(false);
/** The pane it opens on; the dialog's first when nothing asked for one. */
const settingsStart = ref<SettingsPane>();
function openSettings(pane?: SettingsPane): void {
  settingsStart.value = pane;
  settingsOpen.value = true;
}
const settingsHost: UserSettingsHost = {
  get locale() {
    return String(locale.value);
  },
  get user() {
    return accountPerson.value;
  },
  get isAdmin() {
    return accountPerson.value?.role === 'admin';
  },
  get demoReadOnly() {
    return capabilitiesData.value?.demo_mode === true;
  },
  get capabilities() {
    return capabilitiesData.value as SettingsCapabilities | null;
  },
  api: userSettingsApi(api.jsonFetch, connectionsBase(props.config)),
  setUser(u) {
    accountPerson.value = { ...(accountPerson.value ?? {}), ...u };
  },
  toast(kind, message) {
    showToast({ message }, kind === 'success' ? FLASH_TOAST_MS : ERROR_TOAST_MS);
  },
  errorText: (err, fallback) => (err as Error)?.message || fallback,
  zone: accountZoneControl(tzOwner),
  mode: {
    get: (): SettingsThemeMode => {
      const m = themeModePref.value === 'host' ? props.config.theme || 'auto' : themeModePref.value;
      return m === 'light' || m === 'dark' ? m : 'auto';
    },
    set: (v) => pickThemeMode(v),
  },
  // The rows only the host can carry out (ExplorerConfig.account.settings as
  // an object, task #258): the desktop app's language, its click setting and
  // its own notifications. Read per access, so a host that swaps its config
  // is followed.
  get language() {
    return accountSettingsHooks()?.language;
  },
  get openTrigger() {
    const row = accountSettingsHooks()?.openTrigger;
    // Nothing chosen on this device: the dialog shows what is in force.
    return row && { get: () => row.get() ?? openTriggerInForce.value, set: row.set.bind(row) };
  },
  get deviceNotifications() {
    return accountSettingsHooks()?.deviceNotifications;
  },
};

/** `account.settings` when it is an object of host rows; `undefined` for `true`. */
function accountSettingsHooks(): ExplorerAccountSettings | undefined {
  const s = props.config.account?.settings;
  return s && typeof s === 'object' ? s : undefined;
}

/* ── the account's look (ExplorerConfig.accountPrefs, task #258) ─────────
 *
 * A host that names its surface keeps the person's light/dark, palette and
 * density on the ACCOUNT, as the web app does: core's preferences store
 * (lib/prefs) is pointed at that surface's document with this explorer's own
 * credential, read once mounted, and painted. ⚠ Read and painted, not sent
 * back: `applyStoredPalette` / `applyAccountDensity` and the mode setter
 * below do not echo a hydrated value to the server (a read that writes is
 * every open window becoming a writer). An embed that sets nothing keeps
 * this browser's copy, as it always did.
 */
function pickThemeMode(m: ThemeModePref): void {
  setThemeModePref(m);
  if (props.config.accountPrefs?.surface && (m === 'light' || m === 'dark' || m === 'auto')) savePref('theme', m);
}
onMounted(() => {
  const surface = props.config.accountPrefs?.surface;
  if (!surface) return;
  configurePrefs({ surface, base: connectionsBase(props.config), headers: () => api.authHeaders() });
  void hydratePrefs().then((p) => {
    if (!p) return;
    if (p.theme === 'light' || p.theme === 'dark' || p.theme === 'auto') setThemeModePref(p.theme);
    applyStoredPalette(p.palette);
    applyAccountDensity(p.density);
  });
});
// Longest life a new share link may be given (server setting, days; 0 = no
// ceiling). Both share dialogs derive their expiry choices from it.
// THIS person's ceiling (the install's or their permission rules'); an older
// server says only the install's.
const shareMaxTtlDays = computed(
  () => capabilitiesData.value?.share_link_max_days ?? capabilitiesData.value?.share_max_ttl_days ?? 0,
);

/* === App plugins (docs/APP-PLUGINS-API.md) ==============================
 * Rows a WebAssembly plugin adds to the file menu, run as ops jobs. The
 * feature follows `capabilities.app_plugins.enabled` unless the host decides
 * (`config.plugins`); while it is off the explorer makes no plugin request.
 * The actions list is fetched once and shared across instances
 * (usePluginActions); the menu block is pure (lib/pluginMenu). */
const pluginsEnabled = computed<boolean>(() => {
  if (typeof props.config.plugins === 'boolean') return props.config.plugins;
  return capabilitiesData.value?.app_plugins?.enabled === true;
});
const pluginActions = usePluginActions(api, () => pluginsEnabled.value);

/** The open `modal` view: which plugin/view, its first surface, the row it was opened on. */
const pluginView = ref<{
  plugin: string;
  view: string;
  /** null while the first screen is on its way (`openingPluginView`). */
  surface: PluginSurface | null;
  path?: string;
  /** Every row the view was opened on — a menu action on a selection (#64). */
  paths?: string[];
  /** A `home` view is drawn full-size whatever the surface says. */
  size?: 'xl';
  /** The action's name, the dialog's title until the screen names itself. */
  label?: string;
  /** Which opening this dialog is, so a late answer can tell it is still wanted. */
  ticket?: number;
} | null>(null);

/* ⚠ An action with a screen opens its dialog AT ONCE, saying it is loading.
 * The first screen is the app's answer to `run`, and until it came the menu
 * closed and nothing on the page moved. The ticket lets the answer know the
 * dialog it was for is still the one on screen: closed in the meantime, the
 * screen is dropped (a `run` that answers with a screen has queued nothing). */
let pluginViewTickets = 0;
/**
 * How long an app's first screen may take before its dialog opens saying it
 * is loading. ⚠ #65 opened that dialog at once, at `md`, for every action
 * with a screen: an app that answered at once with a queued job flashed an
 * empty dialog, and one that answered with a larger screen opened at `md`
 * and jumped to its size. A prompt answer now opens the dialog on its own
 * screen at its own size — or, for a queued job, not at all.
 *
 * Measured (2026-09-26, the convert app's options screen on a local build):
 * `run` answered in ~430 ms, and a 400 ms grace still flashed "Loading…" for
 * one frame. 800 ms is past that and still under the ~1 s after which a
 * wait needs saying.
 */
const PLUGIN_OPENING_GRACE_MS = 800;
/** The answer is late: the dialog says it is loading. */
const pluginOpeningLate = ref(false);
let pluginOpeningTimer: ReturnType<typeof setTimeout> | undefined;
onBeforeUnmount(() => clearTimeout(pluginOpeningTimer));
function openingPluginView(v: Omit<NonNullable<typeof pluginView.value>, 'surface' | 'ticket'>): number {
  const ticket = ++pluginViewTickets;
  pluginView.value = { ...v, surface: null, ticket };
  pluginOpeningLate.value = false;
  clearTimeout(pluginOpeningTimer);
  pluginOpeningTimer = setTimeout(() => {
    if (stillOpening(ticket)) pluginOpeningLate.value = true;
  }, PLUGIN_OPENING_GRACE_MS);
  return ticket;
}
/** The app's dialog is on screen: its screen has come, or it is late. */
const pluginViewShown = computed(
  () => !!pluginView.value && (pluginView.value.surface !== null || pluginOpeningLate.value),
);
function stillOpening(ticket: number): boolean {
  return ticket > 0 && pluginView.value?.ticket === ticket;
}

/**
 * v4 — an app's OWN interface opened as a dialog (a `modal` action whose view
 * has a `ui` file) or as a home screen: the frame, not a surface. One at a
 * time, like `pluginView`.
 */
const appFrameView = ref<{
  plugin: string;
  view: string;
  placement: 'modal' | 'home';
  ui: NonNullable<PluginViewRow['ui']>;
  label: string;
  files: { path: string; name: string; size?: number; mime?: string; readOnly?: boolean; encrypted?: FileNode['encrypted'] }[];
} | null>(null);

/** The file rows an interface is opened with (never more than it needs). */
function appFrameFiles(targets: FileNode[]) {
  return targets
    .filter((n) => n.type === 'file')
    .map((n) => ({
      path: n.path,
      name: n.basename,
      size: n.size,
      mime: n.mime_type,
      readOnly: !!n.read_only || !nodeCanEdit(n),
      ...(n.encrypted ? { encrypted: n.encrypted } : {}),
    }));
}

/** v4 — the views the server lists; `[]` while the feature is off. The rule
 *  for which app opens a file is lib/appViewer's, shared with the editor tab. */
const pluginViewList = computed<PluginViewRow[]>(() => (pluginsEnabled.value ? pluginActions.views.value : []));

/** 0.50 - the administrator's open rules, by kind (Default apps). */
const pluginOpenRules = computed(() => (pluginsEnabled.value ? pluginActions.openRules.value : {}));

/** What only this explorer knows about the handlers (lib/appViewer): 0.51 -
 *  ONLYOFFICE opens a .csv while it is configured and answering, the same
 *  answer an office document's Open reads (effectiveOnlyOfficeBase). */
const openOpts = computed<OpenHandlerOptions>(() => ({ onlyOffice: !!effectiveOnlyOfficeBase.value }));

/** What only this explorer knows about a file's handlers: ONLYOFFICE's
 *  answer, and whether the file is where everything is end-to-end encrypted -
 *  this encrypted folder's listing, or a vault this tab has open (also seen
 *  from the other pane). lib/appViewer then gives such a file, and any row
 *  that says it is encrypted (Recent, Starred, a tag view, a search, Shared
 *  with me: lib/encryptedRow), filex's own viewer and nothing else. */
function openOptsFor(n: FileNode | null | undefined): OpenHandlerOptions {
  return { ...openOpts.value, inEncrypted: e2eActive.value || vault.isVaultRow(n), e2ePlaintext: !!e2ePlainRootOf(n) };
}

/**
 * filex 0.56 (task #189) - the encrypted folder whose key lets this tab hand
 * the file to an app in the clear (lib/appPlaintext), or null: a file of an
 * encrypted folder unlocked here (not a vault's, not a `.fxe`) and the
 * server's switch on (capabilities `apps_e2e_plaintext`; an older server,
 * which has no such door, never says it). Which app is lib/appViewer's
 * (`e2ePlaintext`): the browser's kind rule, by the row's decrypted name - in
 * a folder whose names are encrypted too (level 2), where the server cannot
 * read the kind and neither the name nor its extension is sent to it.
 */
function e2ePlainRootOf(n: FileNode | null | undefined): string | null {
  void e2eRingVer.value;
  if (!n || n.type !== 'file' || isFxeRow(n)) return null;
  if (capabilitiesData.value?.apps_e2e_plaintext !== true) return null;
  if (vault.isVaultRow(n)) return vaultAppRootOf(n);
  if (n.encrypted && n.encrypted !== 'folder') return null;
  const hint = (typeof n.e2e_root === 'string' && n.e2e_root) || (e2eActive.value ? e2eRoot.value : null);
  const root = e2eNames.rootOf(n.path, hint);
  if (!root) return null;
  // #630 - the folder got a new key while an app has this file open: the app
  // stays, and its own form asks for the new password (previewAppUnlock).
  const openHere = () => showPreview.value && previewTarget.value?.path === n.path && e2eOldKeys.has(root);
  return e2eRing.has(root) || openHere() ? root : null;
}

/**
 * filex 0.56 (task #189) - a VAULT's file: its vault, while the vault is open
 * in this tab (its keys in the engine). The app is handed the file by the
 * vault engine itself (lib/appPlaintext createAppVaultDoor): read from the
 * packs, saved as the vault's next generation under its write lock - the
 * server's app doors, which refuse a vault, are never asked. Which app is
 * lib/appViewer's vaultPlaintextViewersFor (the kind read from the name this
 * tab decrypted).
 */
function vaultAppRootOf(n: FileNode): string | null {
  void vault.version.value;
  const root = typeof n.vault_root === 'string' ? n.vault_root : '';
  return root && vault.isOpen(root) ? root : null;
}

/**
 * filex 0.56 - an encrypted file opened IN AN APP (the handler the person's
 * choice, their "always open with" or the administrator's order picks, when
 * lib/appViewer offers one): no decrypted copy is made in this page - the
 * app's frame is handed the plaintext itself (AppFrame `e2e`). False when no
 * app opens it: the caller decrypts it for filex's own viewer.
 */
function openEncryptedInApp(n: FileNode, choice: string | null, mode: 'view' | 'edit'): boolean {
  const h = pickOpenHandler(pluginViewList.value, n, choice, pluginOpenRules.value, personalOpenChoice(n), openOptsFor(n));
  if (!h?.view) return false;
  previewAppChoice.value = choice;
  previewMode.value = mode === 'edit' && nodeCanEdit(n) ? 'edit' : 'view';
  previewTarget.value = n;
  showPreview.value = true;
  openedHere(n);
  void markRecent(n);
  return true;
}

/**
 * An encrypted file opened in this page, said to the embedder. Not to a host
 * that opens files itself (`config.openInHost`): there `file-opened` asks for
 * a window, and it got one on top of the file already open here - on the
 * ciphertext, and for a vault's file with its name in the address.
 */
function openedHere(n: FileNode): void {
  if (!props.config.openInHost) emit('file-opened', { path: n.path, basename: n.basename });
}

/** The handlers that open a file (lib/appViewer): on, in the administrator's
 *  order, and off. */
function openHandlersOf(n: FileNode | null | undefined) {
  return openHandlersFor(pluginViewList.value, n, pluginOpenRules.value, openOptsFor(n));
}

/** The person's "always open with" choice for a file's kind (lib/openWith). */
function personalOpenChoice(n: FileNode | null | undefined): string | null {
  return n ? openWithChoice(openKindOf(n)) : null;
}

/**
 * Which app opens the file being previewed: what "Open with" chose, else the
 * person's own choice for the kind, else the first handler the administrator
 * left on (lib/appViewer) - each only while it is on. `builtin` is filex's
 * own viewer.
 */
const previewAppChoice = ref<string | null>(null);
/* wiring:e2 - an encrypted file (this listing's, a vault's - an app would ask
   the server for it by its path - or one whose row says so) gets filex's own
   viewer here: openOptsFor + lib/appViewer. */
/* ⚠ Read off the list as it was when the file was opened. The list is asked
   for again while the viewer is open (lib/appsNews), and an app switched off,
   updated or put behind another one must not replace what the person is
   working in (previewApps, below previewTarget). */
const previewApps = shallowRef<{ views: PluginViewRow[]; rules: Record<string, OpenRule> } | null>(null);
const previewHandler = computed<OpenHandler | null>(() =>
  pickOpenHandler(
    previewApps.value?.views ?? pluginViewList.value,
    previewTarget.value,
    previewAppChoice.value,
    previewApps.value?.rules ?? pluginOpenRules.value,
    personalOpenChoice(previewTarget.value),
    openOptsFor(previewTarget.value),
  ),
);
const previewAppViewer = computed<PluginViewRow | null>(() => previewHandler.value?.view ?? null);
/** 0.51 - the file being previewed opens in ONLYOFFICE (a .csv, by default
 *  while ONLYOFFICE is configured, or chosen in "Open with"). */
const previewInOffice = computed(() => isOfficeHandler(previewHandler.value));

/** A handler as the file menu names it (lib/appViewer, the one label). */
function openWithLabel(h: OpenHandler): string {
  return openHandlerLabel(h, t, locale.value);
}

/**
 * #145 - the handlers that open the file being previewed, for the viewer's
 * own offer when it cannot show the file (a video this browser cannot play):
 * "Open with <app>" for each app, the same list as the file menu's.
 */
const previewOpenHandlers = computed<OpenHandler[]>(() => openHandlersOf(previewTarget.value).on);

/** The viewer's "Open with <app>": the file in view, as Open with opens it. */
function previewOpenWith(id: string): void {
  const n = previewTarget.value;
  if (!n) return;
  openWithTarget.value = n;
  openWithChosen(id, false);
}

/**
 * "Open with" rows for one file: every handler that is on for its kind, and
 * "Choose an app…" (the dialog that can make one the default) - only when
 * there is more than one way to open it.
 *
 * 0.51 - a kind ONLYOFFICE opens (a .csv) while ONLYOFFICE is not there: the
 * owner's rule for a missing service (lib/serviceGate) - an administrator
 * sees "Open with ONLYOFFICE" greyed with where to set it up, everybody else
 * nothing.
 */
function openWithRows(sel: FileNode[]): ContextAction[] {
  if (sel.length !== 1) return [];
  const { on } = openHandlersOf(sel[0]);
  const missing: ContextAction[] =
    !onlyBuiltinOpens(sel[0], openOptsFor(sel[0])) &&
    sel[0]?.type === 'file' &&
    officeOpensKind(openKindOf(sel[0])) &&
    !openOpts.value.onlyOffice
      ? [
          {
            key: `open-with:${ONLYOFFICE_VIEWER}`,
            label: t('ctx.open_with', { app: 'ONLYOFFICE' }),
            icon: 'open',
            testid: `ctx-open-with-${ONLYOFFICE_VIEWER}`,
            ...gateOnService(false, callerAdmin.value, t('ctx.needs_onlyoffice')),
          },
        ].filter((r) => !r.hidden)
      : [];
  if (on.length < 2 && missing.length === 0) return [];
  return [
    ...on.map((h) => ({ key: `open-with:${h.id}`, label: openWithLabel(h), icon: 'open', testid: `ctx-open-with-${h.id}` })),
    ...missing,
    ...(on.length < 2 ? [] : [{ key: 'open-with-choose', label: t('ctx.open_with_choose'), icon: 'open', testid: 'ctx-open-with-choose' }]),
  ];
}

/* ── "Choose an app…" (OpenWithDialog) ───────────────────────────────── */
const openWithTarget = ref<FileNode | null>(null);
const openWithHandlers = computed<OpenHandler[]>(() => openHandlersOf(openWithTarget.value).on);
/* filex 0.56 - a file whose name the server cannot read (level 2): no
   "Always use this app for .<ext> files", which would send its kind to the
   account (lib/appViewer nameHiddenFromServer). */
const openWithKind = computed(() =>
  openWithTarget.value && !nameHiddenFromServer(openWithTarget.value) ? openKindOf(openWithTarget.value) : '',
);
const openWithCurrent = computed(() => {
  const n = openWithTarget.value;
  if (!n) return null;
  return pickOpenHandler(pluginViewList.value, n, null, pluginOpenRules.value, personalOpenChoice(n), openOptsFor(n))?.id ?? null;
});

/** Open the file with the chosen handler; with `always`, keep it for the kind. */
function openWithChosen(id: string, always: boolean): void {
  const n = openWithTarget.value;
  if (!n) return;
  // ⚠ The kind is read off the FILE, not off openWithKind: that one is
  // computed from openWithTarget, which is cleared on the next line, so it
  // already answers '' here and "Always" would be dropped without a word.
  const kind = openKindOf(n);
  openWithTarget.value = null;
  if (always && kind) setOpenWithChoice(kind, id);
  /* filex 0.56 - an encrypted file: an app is handed it in the clear (no
     copy decrypted here), filex's own viewer gets the decrypted copy. */
  if ((e2eUnlocked.value || vault.isVaultRow(n)) && e2ePlainRootOf(n)) {
    if (id === BUILTIN_VIEWER || !openEncryptedInApp(n, id, 'edit')) {
      previewAppChoice.value = BUILTIN_VIEWER;
      void e2eOpenPreview(n);
    }
    return;
  }
  previewNode(n);
  previewAppChoice.value = id;
  if (id !== 'builtin' && nodeCanEdit(n)) previewMode.value = 'edit';
}

const stopFollowingOpenWith = followOpenWithChoices();
onBeforeUnmount(stopFollowingOpenWith);

/** The `inspector` views, for the details panel; `[]` while the feature is off. */
const pluginInspectorViews = computed<PluginViewRow[]>(() =>
  pluginsEnabled.value ? pluginActions.views.value.filter((v) => v.placement === 'inspector') : [],
);

/** The `home` views, as the navigation panel's "Apps" rows. */
const pluginHomeApps = computed<NavApp[]>(() =>
  pluginsEnabled.value
    ? pluginActions.views.value
        .filter((v) => v.placement === 'home')
        .map((v) => ({ key: `${v.plugin}/${v.id}`, label: pluginLabelOf(v.label, locale.value) || v.id, icon: v.icon }))
    : [],
);

/**
 * An "Apps" row: the host's own page for it when it has one (same tab, its
 * own address — `config.appHomePage`), else `GET …/views/{p}/{v}` with no
 * path, drawn full-size in a dialog.
 */
async function openPluginHome(key: string) {
  const view = pluginActions.views.value.find((v) => `${v.plugin}/${v.id}` === key);
  if (!view) return;
  closeNavDrawer();
  if (props.config.appHomePage === true) {
    emit('open-app-home', { plugin: view.plugin, view: view.id });
    return;
  }
  if (view.ui) {
    appFrameView.value = {
      plugin: view.plugin, view: view.id, placement: 'home', ui: view.ui,
      label: pluginLabelOf(view.label, locale.value) || view.plugin, files: [],
    };
    return;
  }
  try {
    const res = await api.pluginView(view.plugin, view.id);
    if (!res?.surface) {
      flashToast(t('plugin.view.error'));
      return;
    }
    pluginView.value = { plugin: view.plugin, view: view.id, surface: res.surface, size: 'xl' };
  } catch (e) {
    flashToast((e as Error)?.message || t('plugin.view.error'));
  }
}
/** An action whose manifest asks for confirmation, waiting for the answer. */
const pluginConfirm = ref<{ action: PluginActionRow; targets: FileNode[] } | null>(null);

/** Menu rows for a selection — hidden in the trash, inside an encrypted
 *  folder and (through `selectionActionList`'s early return) on storage rows.
 *  On a read-only storage the actions the server says a click would be
 *  refused there (`read_only_ok: false`) are left out: the folder's own flag for rows listed in it, each
 *  row's storage for Recent / Starred / a tag / Home, where no folder is. */
function pluginActionRows(sel: FileNode[]): ContextAction[] {
  if (!pluginsEnabled.value) return [];
  return pluginMenuRows(pluginActions.actions.value, sel, {
    locale: locale.value,
    trash: trashActive.value,
    e2e: e2eActive.value,
    readOnly: dirReadOnly.value || selReadOnly(sel),
    // The level each row answers with — the same one the built-in verbs
    // read — so an app's row a viewer could only be refused is not offered.
    permOf: (n) => rowPerm(n as FileNode),
    hasIcon: (name) => actionIconSvg(name) !== '',
    // Greyed rows with the reason are an ADMINISTRATOR's (the server sends
    // `gated` to them only; asked here too, so no other caller draws one).
    needWords: callerAdmin.value ? (need) => gatedNeedWords(need, t) : undefined,
  });
}

/** What a queued plugin job is called in a toast: its label, or the action id. */
function pluginOpLabel(op: PendingOp): string {
  return op.label || op.action || t('opc.kind.plugin');
}

/**
 * Where an app job's result lands — the tray's little "new file" / "new
 * version" chip.
 *
 * ⚠ Read from the CACHED ACTIONS LIST, because the ops row does not carry it:
 * the queue knows the plugin and the action, and the action's manifest output
 * is what the list already holds. Two consequences worth knowing rather than
 * discovering: a hidden action (never listed) and a surface that overrode the
 * output for that one job (`job.output`, which the browser never sees) both
 * answer `undefined`, and the chip is simply not drawn. A wrong chip would be
 * worse than none — it is the difference between "your file was replaced" and
 * "a copy appeared".
 */
function pluginOutputModeOf(op: PendingOp): string | undefined {
  if (!op.plugin || !op.action) return undefined;
  return pluginActions.actions.value.find((a) => a.plugin === op.plugin && a.id === op.action)?.output_mode;
}

/** The menu row was chosen: confirm if the manifest asks, then run. */
async function onPluginAction(key: string, targets: FileNode[]) {
  const action = pluginActions.byKey(key);
  if (!action || targets.length === 0) return;
  const confirm = pluginLabelOf(action.confirm, locale.value);
  if (confirm) {
    pluginConfirm.value = { action, targets };
    return;
  }
  await runPluginAction(action, targets);
}

async function onPluginConfirmed() {
  const pending = pluginConfirm.value;
  pluginConfirm.value = null;
  if (pending) await runPluginAction(pending.action, pending.targets);
}

/**
 * A `page` action: open the view as a whole page in a new tab and DO NOT run
 * anything here. The tab asks for the surface itself (`GET …/views/…?path=`)
 * and the job is born from its own submit — the same `{surface}` conversation
 * a modal has, in a frame that has room for a document.
 *
 * ⚠ Returns false when the host has not said where its pages live
 * (`config.pluginPageBase`) or when the browser refused the tab; the caller
 * then falls back to the dialog. A `page` action that silently does nothing
 * because a pop-up blocker spoke is indistinguishable from a broken app.
 */
function openPluginPage(action: PluginActionRow, targets: FileNode[]): boolean {
  const view = action.view;
  const base = props.config.pluginPageBase;
  if (!view || base === undefined) return false;
  const target = { plugin: action.plugin, view, path: targets[0]?.path };
  const url = pluginPageUrl(base, target);
  if (props.config.openPluginPage?.({ ...target, url }) === true) return true;
  // ⚠⚠ `noopener` is NOT in the feature string, and that is not an oversight.
  // Per the HTML spec a `window.open` that sets `noopener` returns **null**
  // even when the tab opened perfectly — so a caller that reads the return as
  // "was it blocked?" gets a false every single time. Measured: the wizard
  // opened in its own tab AND a dialog appeared behind it, because this
  // function answered false and the caller fell back to `…/run`. The opener
  // is severed on the handle instead, which keeps the guarantee and leaves
  // `null` meaning the one thing worth knowing: a pop-up blocker spoke.
  const win = window.open(url, '_blank');
  if (!win) {
    flashToast(t('plugin.page_view.blocked'));
    return false;
  }
  try {
    win.opener = null;
  } catch {
    /* a browser that will not let us sever it still opened the page */
  }
  return true;
}

/**
 * POST run. `{op}` → the ops tray (same path a copy takes); `{surface}` → the
 * view dialog, whose submit will bring the `{op}` later.
 */
/**
 * A mutation was refused. ⚠⚠ `423` is an APP LOCK, not a permission problem:
 * a named app is holding the file until a named date, and the person is
 * otherwise perfectly allowed to do what they just tried. Dropping it into
 * the generic path told them "Error (423)" and, once a caller mapped it onto
 * the permission text, "you are not allowed to do this" — a sentence they
 * can do nothing with. Every rename / move / delete catch goes through here
 * so there is exactly one place that decides.
 *
 * ⚠⚠ And every other refusal is SAID, on screen. It used to go out as
 * `emit('error')` only, and both first-party hosts write that event to the
 * console (web Explore.vue, desktop app.html): a paste, a drag-move, a
 * duplicate or a copy the server refused looked exactly like one that worked.
 * A dialog that shows the failure itself (rename, delete) passes `inDialog`,
 * so the sentence is not said twice; `words` is the sentence when the caller
 * has a more precise one than the failure's own (a rename's taken name).
 */
function reportMutationError(
  err: unknown,
  context: Record<string, unknown>,
  opts: { inDialog?: boolean; words?: string } = {},
): void {
  // A host that shows its own UI for `error` says so (`refusalToasts:
  // false`); the event goes out either way, and a dialog still shows its own.
  const toastIt = props.config.refusalToasts !== false;
  const held = lockedRefusal(err);
  if (held) {
    if (toastIt) flashToast(lockWords(held, { t, formatDate, locale: locale.value }));
  } else if (!opts.inDialog && toastIt) showToast({ message: opts.words ?? failureText(err) }, ERROR_TOAST_MS);
  emit('error', { message: (err as Error)?.message ?? String(err), context });
}

/**
 * A dialog's request was refused: the words go INTO the dialog while it is the
 * one on screen, and are said as a toast once it is not — closed, or opened
 * again on another item, while the request was on its way (lesson #498). The
 * host hears it either way (`error`).
 */
function refuseInDialog(
  req: DialogRequest,
  ticket: number,
  err: unknown,
  context: Record<string, unknown>,
  words: string = failureText(err),
): void {
  reportMutationError(err, context, { inDialog: req.refuse(ticket, words), words });
}

/** A caught failure in the reader's words (lib/errorWords); `fallback` for
 *  a failure that carries none a person can read (default "failed"). */
function failureText(err: unknown, fallback: string = t('toast.failed')): string {
  return sayFailure(err, fallback, { t, callerAdmin: callerAdmin.value }).text;
}

async function runPluginAction(action: PluginActionRow, targets: FileNode[]) {
  const label = pluginLabelOf(action.label, locale.value);
  if (isPagePlacement(action.view_placement) && openPluginPage(action, targets)) return;
  // v4 — the action opens the app's own interface: the frame, nothing run.
  if (action.ui) {
    appFrameView.value = {
      plugin: action.plugin, view: action.view || action.id, placement: 'modal', ui: action.ui,
      label: label || action.plugin, files: appFrameFiles(targets),
    };
    return;
  }
  // ⚠ `paths` too: the screen's later events must name the same files the
  // run did, or its second screen talks about targets[0] alone (#64).
  const shell = {
    plugin: action.plugin,
    view: action.view || action.id,
    path: targets[0]?.path,
    paths: targets.map((n) => n.path),
    label,
  };
  const ticket = action.view ? openingPluginView(shell) : 0;
  try {
    const res = await pluginActions.run(action, targets);
    if (res.surface) {
      if (action.view && !stillOpening(ticket)) return;
      pluginView.value = { ...shell, surface: res.surface, ticket: ticket || ++pluginViewTickets };
      return;
    }
    if (stillOpening(ticket)) pluginView.value = null;
    if (res.op) onPluginOpQueued(res.op, label);
  } catch (e) {
    if (stillOpening(ticket)) pluginView.value = null;
    const err = e as Error & { status?: number; detail?: string };
    const held = lockedRefusal(err);
    if (held) flashToast(lockWords(held, { t, formatDate, locale: locale.value }));
    // Said in the failure words (the server's sentence for a refusal a person
    // can act on - `read_only` and `not_applicable` among them, which this
    // explorer used to word itself - the app's failure otherwise), never a
    // raw message.
    else showToast({ message: failureText(err, t('plugin.failed', { label })) }, ERROR_TOAST_MS);
  }
}

/** A job was enqueued (by `run` or by a view's submit): track it, say so. */
function onPluginOpQueued(op: Record<string, unknown>, label?: string) {
  pendingOps.register(op);
  const name = label || (typeof op.label === 'string' ? op.label : '') || t('opc.kind.plugin');
  flashToast(t('plugin.queued', { label: name }));
}

/**
 * A notification's deep link (`target.open`): show the file and open what the
 * app asked for on it — its action, or its view.
 *
 * ⚠⚠ Why this is exposed rather than a config prop. A bell click does not
 * remount anything: the person is already standing in the explorer, the hash
 * changes, the listing reloads. An `initialPluginAction` prop would fire once,
 * at mount, and every click after the first would land on the file and stop
 * there — which is the bug this whole field exists to fix ("please sign" that
 * drops you in a folder instead of in the signing screen).
 *
 * ⚠ The row may not be in the listing yet (a fresh tab, a folder still
 * loading), so a path that is not on screen is carried as a bare node. The
 * server re-checks `applies` and the ACL on every run, so the worst case is
 * an honest 422 rather than a wrong screen.
 *
 * ⚠⚠ It AWAITS the capability answer before reading `pluginsEnabled`. That
 * flag comes from `GET /api/capabilities`, which the explorer asks for in its
 * own `onMounted` — so whether this function found it filled was a matter of
 * which of two unrelated requests came back first. Measured as "roughly one
 * opening in eight the signing screen does not come up"; it was never the
 * plugin LIST (that was already awaited two lines down), it was the flag
 * gating it. Awaiting the promise removes the timing question instead of
 * betting on it.
 *
 * ⚠ Every refusal below now SAYS something. Four `return false`s in this path
 * were silent, and a deep link that silently does nothing is the hardest
 * possible bug to report: the person clicked a notification, the folder
 * opened, and the thing they were asked to do never appeared.
 */
async function openAppTarget(p: {
  plugin: string;
  action?: string;
  view?: string;
  path: string;
}): Promise<boolean> {
  if (!p.plugin || !p.path) return false;
  await loadCapabilities();
  if (!pluginsEnabled.value) {
    emit('error', {
      message: 'app plugins are off on this instance - deep link ignored',
      context: { what: 'openAppTarget', plugin: p.plugin, path: p.path },
    });
    return false;
  }
  await pluginActions.refresh();
  const node: FileNode =
    files.value.find((f) => f.path === p.path) ??
    ({ path: p.path, basename: p.path.split('/').pop() ?? p.path, type: 'file' } as FileNode);
  if (p.action) {
    const action = pluginActions.byKey(`plugin:${p.plugin}/${p.action}`);
    if (!action) {
      // The server validated this pair when it stored the target, so getting
      // here means the app was removed, disabled, or is not visible to this
      // account — all of which are worth a sentence.
      flashToast(t('plugin.not_applicable'));
      emit('error', {
        message: `no such plugin action: ${p.plugin}/${p.action}`,
        context: { what: 'openAppTarget', path: p.path },
      });
      return false;
    }
    await onPluginAction(pluginActionKey(action), [node]);
    return true;
  }
  if (!p.view) return false;
  // A `page` view is never listed in `views[]` (only inspector/home are), so
  // its placement is learned from an action that opens it. Nothing else
  // knows, and guessing "page" for everything would take a dialog-sized
  // screen into a tab of its own.
  const owner = pluginActions.actions.value.find((a) => a.plugin === p.plugin && a.view === p.view);
  // ⚠ A page that could not get its tab - a host that keeps no page address
  // (`pluginPageBase`), or a browser that blocked a tab nobody clicked for
  // (a finished job's `open` arrives with no click behind it) - opens in the
  // dialog below, as the "new tab was blocked" toast says it will and as a
  // menu click already did (runPluginAction). It used to stop there.
  if (owner && isPagePlacement(owner.view_placement) && openPluginPage(owner, [node])) {
    return true;
  }
  try {
    const res = await api.pluginView(p.plugin, p.view, p.path);
    if (!res?.surface) {
      flashToast(t('plugin.view.error'));
      return false;
    }
    pluginView.value = { plugin: p.plugin, view: p.view, surface: res.surface, path: p.path };
    return true;
  } catch (e) {
    flashToast((e as Error)?.message || t('plugin.view.error'));
    return false;
  }
}

/**
 * v3 §3.0 — a surface answered "go to this file, and start that screen".
 *
 * ⚠⚠ In-app, through `openAppTarget`, rather than by navigating the window
 * to the deep link: the person is already standing in the explorer, and a
 * reload would throw away the folder, the selection and the tab strip to
 * arrive at a screen the explorer can simply open. The deep-link ADDRESS is
 * the right answer for a frame with no explorer under it (a plugin `page`
 * view navigates); it is the wrong one here.
 *
 * ⚠ The screen that asked is closed first — an answer carrying `done` has
 * already closed it, and one that does not would otherwise sit over the
 * screen the person was sent to.
 *
 * ⚠ No permission check here, and that is deliberate: the host verified the
 * screen belongs to the plugin that answered, and the server re-checked the
 * path against THIS person's rights before the answer left, dropping the
 * request rather than refusing the screen. A second, weaker copy of that
 * rule in the browser would be the kind of check that drifts.
 */
async function onSurfaceOpen(plugin: string, req: { path: string; action?: string; view?: string }): Promise<void> {
  if (!plugin || !req?.path) return;
  pluginView.value = null;
  // The folder first, so the person can SEE where they were taken — the same
  // walk `onOpenOpOutput` makes for a job's output.
  const sep = req.path.indexOf('://');
  const storageName = sep === -1 ? '' : req.path.slice(0, sep);
  const rel = stripAdapter(req.path).replace(/^\/+|\/+$/g, '');
  const slash = rel.lastIndexOf('/');
  const dirRel = slash === -1 ? '' : rel.slice(0, slash);
  const target = multiStorageRoot.value && storageName ? (dirRel ? `${storageName}/${dirRel}` : storageName) : dirRel;
  try {
    await load(target);
  } catch {
    /* the folder may be gone; the screen below still tries the file */
  }
  await openAppTarget({ plugin, action: req.action, view: req.view, path: req.path });
}

/**
 * "Open" on a finished job: go to the output's folder and select it. The
 * output is an adapter-qualified path (`docs://reports/nda-signed.pdf`); the
 * folder is loaded the way a search hit's is, then the row is picked out of
 * the fresh listing by its exact path.
 */
async function onOpenOpOutput(_id: number, path: string) {
  const sep = path.indexOf('://');
  const storageName = sep === -1 ? '' : path.slice(0, sep);
  const rel = stripAdapter(path).replace(/^\/+|\/+$/g, '');
  const slash = rel.lastIndexOf('/');
  const dirRel = slash === -1 ? '' : rel.slice(0, slash);
  const target = multiStorageRoot.value && storageName ? (dirRel ? `${storageName}/${dirRel}` : storageName) : dirRel;
  await load(target);
  const node = files.value.find((f) => f.path === path);
  if (node) {
    selection.click(rowKeyOf(node));
    return;
  }
  flashToast(t('plugin.output_missing'));
}
/* === /App plugins === */

// Creative UI state: starred / tags / recently-opened. The component
// helpers (StarButton, TagPicker, RecentlyOpened) handle their own
// API calls — the explorer just tracks the cross-row state needed to
// render inline stars and keep the recents tray in sync.
//
// ⚠⚠ 0.54 (task #207, audit D4): whether a row is starred is the ROW's own
// fact - every listing and search row the server sends carries
// `starred: true` (one query per answer on the server). The explorer used to
// fetch `star/list?limit=500` once and match ids, so a person's 501st star
// was never drawn and a star set on another device or by an agent appeared
// only after a reload. What is left here is the optimistic part: a star the
// person just toggled, until the next answer says it itself.
const starOverrides = ref(new Map<number, boolean>());
const showRecents = ref(false);
const showTagPicker = ref(false);
const tagPickerNode = ref<FileNode | null>(null);
const recentRefreshKey = ref(0);

/** Starred, as the person last set it here, else as the row says. */
function isStarred(n: FileNode): boolean {
  if (typeof n.id !== 'number') return false;
  const o = starOverrides.value.get(n.id);
  return o ?? (n as Record<string, unknown>).starred === true;
}

function setStarOverride(id: number, value: boolean) {
  const next = new Map(starOverrides.value);
  next.set(id, value);
  starOverrides.value = next;
}

/** The main pane's starred ids, for the views (FilePane adds its own rows'). */
const starredIds = computed(() => {
  const out = new Set<number>();
  for (const n of files.value) if (isStarred(n)) out.add(n.id as number);
  for (const [id, on] of starOverrides.value) if (on) out.add(id);
  return out;
});

function onStarChange(n: FileNode, value: boolean) {
  if (typeof n.id !== 'number') return;
  setStarOverride(n.id, value);
}

/* === yildiz:s1 — starring as an ACTION ================================
 * The star shipped as an indicator in ONE view: `StarButton` was rendered by
 * ListView and nowhere else, so a user in grid view (the mode the navigation
 * panel's own screenshots show) had a Starred view with no way to fill it.
 * It is a verb, like tagging — so it is a menu entry beside Tags, a chip on
 * every card, and a key.
 *
 * ⚠ ONE implementation of the request: `lib/star.ts`. StarButton calls it,
 * this calls it. A menu cannot render a component, but it must not grow its
 * own fetch either — that is the second path that drifts.
 */
/** Which of `targets` can carry a star: files the server knows by id.
 *
 * Empty when the identity surfaces are suppressed, which is the one
 * chokepoint the context menu, the toolbar and the keyboard action all go
 * through — so the affordance disappears everywhere at once rather than in
 * the two places somebody remembered. Offering to star a file while the
 * Starred view is hidden would write into a list the person cannot open,
 * and under a shared app token that list belongs to everyone at once. */
function starableNodes(targets: FileNode[]): FileNode[] {
  if (!identitySurfaces.value) return [];
  return targets.filter((n) => typeof n.id === 'number' && n.type === 'file');
}

/** True when EVERY starable target is starred — i.e. the action reads
 *  "Unstar". A mixed selection reads "Star" and stars the rest, which is the
 *  behaviour that needs no explanation. */
function selectionAllStarred(targets: FileNode[]): boolean {
  const list = starableNodes(targets);
  return list.length > 0 && list.every((n) => isStarred(n));
}

/**
 * Toggle the star on a selection. Optimistic like the button, and rolled back
 * per node on failure — a partial failure must not leave the set lying about
 * what the server holds.
 */
async function toggleStar(targets: FileNode[]) {
  const list = starableNodes(targets);
  if (list.length === 0) return;
  const next = !selectionAllStarred(list);
  const opts = {
    apiBase: props.config.apiBase ?? '',
    authHeaders: () => buildAuthHeaders(),
    authCredentials: api.credentialsMode(),
  };
  for (const n of list) setStarOverride(n.id as number, next);
  let failed = 0;
  await Promise.all(
    list.map(async (n) => {
      try {
        await setNodeStarred(n.id as number, next, opts);
      } catch {
        failed += 1;
        setStarOverride(n.id as number, !next);
      }
    }),
  );
  if (failed > 0) flashToast(t('star.failed'));
  // Starring is what fills the Starred view; if that IS the view on screen,
  // an unstar has to remove the row instead of leaving a listing that
  // disagrees with its own heading.
  if (navView.value === 'starred') await loadNavView('starred');
}
/* === /yildiz:s1 === */

async function markRecent(n: FileNode) {
  if (typeof n.id !== 'number') return;
  try {
    const base = props.config.apiBase ?? '';
    await fetch(`${base}/api/files/manager/recent`, {
      method: 'POST',
      headers: await buildAuthHeaders({ 'Content-Type': 'application/json' }),
      credentials: api.credentialsMode(),
      body: JSON.stringify({ node_id: n.id }),
    });
    recentRefreshKey.value += 1;
  } catch {
    // Silent — the open succeeds, recent tracking is best-effort.
  }
}

function openTagPickerFor(n: FileNode) {
  if (typeof n.id !== 'number') return;
  tagPickerNode.value = n;
  showTagPicker.value = true;
}

/* etiket:t1 — the user just changed a node's tags, so the cached "every tag
 * that exists" list is wrong RIGHT NOW, which is the only staleness anybody
 * notices. Drop it and re-ask; if a tag view is on screen, refresh it too —
 * removing a file's tag has to remove it from the listing that is named after
 * that tag. */
/**
 * etiket:t1 — "show me everything tagged this", from a FILE.
 *
 * ⚠⚠ The missing half of the tag feature, reported 2026-09-13 ("taglediğim
 * dosya klasör tag'ine gitmiyor"): the view existed, the panel's Tags section
 * listed every tag, and from a file's own chip there was no way in — you had to
 * read the word off the chip and go find it again in the panel.
 *
 * ⚠ It is `loadTagView`, not a variant of it. The panel's Tags section, a
 * restored tab, a pasted `#.tag~invoices` and now a chip all land in the one
 * loader, so there is one definition of what a tag view IS.
 *
 * ⚠ The modal is closed on the way. It is opened over a listing to EDIT tags;
 * once the chip has navigated, leaving it up means a dialog about one file
 * covering the view of all the others that share its tag.
 */
function openTagView(tag: string, kind: TagKind | '' = '') {
  showTagPicker.value = false;
  void loadTagView(tag, kind);
}

function onNodeTagsChanged() {
  // The cache is already dropped (lib/tags `announceTagsChanged`), so this
  // re-ask is real — and unforced, so every explorer on the page shares one.
  void loadNavTags();
  if (navView.value === 'tag' && navTag.value) void loadTagView(navTag.value, navTagKind.value);
}
/* etiket:k2 — the ONE path a tag write reaches the panel by: the module-level
 * announcement, which survives the picker being closed before the save
 * answered (a component emit does not) and reaches every explorer on the page.
 * The picker's own `change` / the details panel's `tags-changed` are no longer
 * wired here, or each save would reload the list twice. */
const offTagsChanged = onTagsChanged(onNodeTagsChanged);
onBeforeUnmount(offTagsChanged);

function onRecentOpen(entry: { id: number; storage_id?: number; path: string; name: string }) {
  // RecentlyOpened emits the bare row. The same converter Recent / Starred /
  // a tag / Home use gives openNode a row with its storage-qualified path AND
  // its own `perm` + `read_only`, so the editor-vs-preview split reads the
  // row's level, not the folder's. The bare synthesis stays as the fallback
  // for a row the converter cannot address (no storage name at a
  // multi-storage root) — it was the only shape until 2026-09-19.
  const node =
    nodeRowToFileNode(entry as unknown as Record<string, unknown>) ??
    ({
      type: 'file',
      path: entry.path,
      basename: entry.name,
      extension: (entry.name.split('.').pop() || '').toLowerCase(),
      id: entry.id,
    } as unknown as FileNode);
  showRecents.value = false;
  openNode(node);
}

/**
 * Right-click on a row of the Recently-opened tray: the SAME menu a listing
 * row gets (owner: "CONTEXT MENÜ HER YERDE AYNI OLMALI"). The tray's row is
 * the raw node row the endpoint answers with, so it goes through
 * `nodeRowToFileNode` like Recent / Starred / a tag / Home do and arrives
 * with its own `perm` + `read_only`; `onContextTarget` then treats it like a
 * Home card — a target outside this pane's listing. The tray closes first,
 * as it does on open: it is a modal over the listing, and the verb the menu
 * runs (Rename, Move to…) opens a dialog of its own.
 */
function onRecentContext(row: Record<string, unknown>, ev: MouseEvent) {
  const node = nodeRowToFileNode(row);
  if (!node) return;
  showRecents.value = false;
  void onContextTarget(node, ev);
}

// Resolution order for each external viewer: explicit config override → live
// backend probe. The probe is the source of truth: an operator can flip the
// service "on" but if last_check failed (state='error') we still hide the
// entry so users don't get 503s on click. Explicit config wins because
// embedders sometimes terminate TLS in front of filex and the backend can't
// see the public URL.
const effectiveOnlyOfficeBase = computed<string | null>(() => {
  if (props.config.onlyOfficeBase) return props.config.onlyOfficeBase;
  const ext = capabilitiesData.value?.external?.onlyoffice;
  if (ext && !isExternalUsable(ext)) return null;
  return capabilitiesData.value?.onlyoffice_url || null;
});

/**
 * Could this caller SET UP a missing optional service? The server's answer
 * (`caller_admin` — an administrator who can reach the instance settings;
 * a tenant admin and an API token cannot), never a role guessed here. It picks
 * between the owner's two answers for an action that needs a service that is
 * not there: "disabled with a reason for administrators, hidden for everybody
 * else" (lib/serviceGate).
 */
const callerAdmin = computed(() => capabilitiesData.value?.caller_admin === true);

/** Does the server run this change as a job of its operations queue when asked
 *  (`queued=1`)? A folder rename and a restore from the trash are one request
 *  per object on an object store; inside the request they outlasted the proxy
 *  with nothing on screen. An older server does not say, and is asked the old
 *  way. */
function serverQueues(kind: 'rename' | 'rename-batch' | 'restore' | 'purge'): boolean {
  return capabilitiesData.value?.queued?.includes(kind) === true;
}

/** "Delete the original for good" in the encrypt dialog: for the file's owner
 *  or an administrator who may delete it for good (E2E.PurgeOriginal). */
const mayPurgeOriginal = computed(() => {
  const n = e2eFiles.encryptTarget.value;
  return !!n && (callerAdmin.value || ownedByViewer(n)) && permHeldAt('files.purge', [n.path]);
});

const effectiveOnlyOfficeConfigEndpoint = computed<string | null>(() => {
  if (!effectiveOnlyOfficeBase.value) return null;
  return api.endpoints.onlyOfficeConfig || null;
});

const effectiveDrawioUrl = computed<string | null>(() => {
  const override = props.config.drawioUrl || props.config.drawioBase;
  if (override) return override;
  const ext = capabilitiesData.value?.external?.drawio;
  if (ext && !isExternalUsable(ext)) return null;
  return capabilitiesData.value?.drawio_url || null;
});

/* belge:n1 — what the SERVER can create, crossed with what WE could open.
 * `null` (a backend older than the feature) hides the entry entirely. */
const newDocTypes = computed(() => capabilitiesData.value?.newdoc_types ?? null);
const canNewDocument = computed(() => {
  const list = newDocTypes.value;
  if (!list || list.length === 0) return false;
  return list.some((ty) =>
    ty.requires === 'onlyoffice'
      ? !!effectiveOnlyOfficeBase.value
      : ty.requires === 'drawio'
        ? !!effectiveDrawioUrl.value
        : true,
  );
});

/* === Drafts (issue #71) =================================================
 * A new document is a DRAFT until its first save: New document writes it
 * into the person's own drafts area of the storage they chose, the editor
 * opens on it, and nothing appears in the folder until it is saved. The
 * server says whether it keeps drafts for this caller (`capabilities.drafts`
 * — a person acting for themselves: not an app token, not a confined embed);
 * without that answer New document creates the file, as it always did.
 *
 * This holds the explorer's half: the count on the panel's "Drafts" row, the
 * Drafts view's rows and its three verbs. The editor's half (the Save bar,
 * the close question) is PreviewModal's, so every host that mounts a viewer
 * gets it — not only this explorer.
 */
const draftsEnabled = computed(() => !!capabilitiesData.value?.drafts);
/** The panel row's badge — a count, never a notification. */
const draftCount = ref(0);
const draftRows = ref<DraftDto[]>([]);
const draftLimit = ref(0);
const draftsLoading = ref(false);
/** A verb is running on this draft (its row's actions are greyed). */
const draftBusyKey = ref<string | null>(null);

async function refreshDraftCount(): Promise<void> {
  if (!draftsEnabled.value) {
    draftCount.value = 0;
    return;
  }
  try {
    const { count, limit } = await api.drafts.count();
    draftCount.value = count;
    draftLimit.value = limit;
  } catch {
    /* A badge that could not be read keeps what it last said. */
  }
}

async function loadDraftRows(): Promise<void> {
  draftsLoading.value = true;
  try {
    const list = await api.drafts.list();
    draftRows.value = list.drafts;
    draftLimit.value = list.limit;
    draftCount.value = list.count;
  } catch (err) {
    draftRows.value = [];
    const msg = failureText(err);
    emit('error', { message: msg, context: { op: 'nav-view:drafts' } });
    flashToast(msg);
  } finally {
    draftsLoading.value = false;
  }
}

/** After any change to a draft: the badge, and the view when it is open. */
async function afterDraftsChanged(): Promise<void> {
  if (navView.value === 'drafts') await loadDraftRows();
  else await refreshDraftCount();
}

watch(draftsEnabled, (on) => void (on ? refreshDraftCount() : (draftCount.value = 0)), { immediate: true });

function extOfName(name: string): string {
  const dot = name.lastIndexOf('.');
  return dot > 0 ? name.slice(dot + 1).toLowerCase() : '';
}

/**
 * Open a draft in its editor — the same viewer a file opens in, on the
 * draft's path; the viewer finds the draft by that path and draws its bar.
 * A host that opens files in windows of its own (the desktop app) gets it
 * the same way it gets any file.
 */
function openDraft(d: DraftDto, appChoice: string | null = null): void {
  const node = {
    type: 'file',
    path: d.path,
    basename: d.name,
    extension: extOfName(d.name),
    storage: d.storage,
    size: d.size,
    file_size: d.size,
    mime_type: d.mime ?? '',
    visibility: 'private',
    extra_metadata: {},
  } as unknown as FileNode;
  if (openSurface(props.config, node) === 'host') {
    emit('file-opened', { path: node.path, basename: node.basename });
    return;
  }
  // The type it was MADE as: `LICENSE` made as Plain text opens in the text
  // editor (#56), as it did when it was created.
  previewOpenAs.value = d.type ? { path: node.path, ext: d.type } : null;
  previewAppChoice.value = appChoice;
  previewTarget.value = node;
  previewMode.value = 'edit';
  showPreview.value = true;
}

/** "Saved to …" — the file is where it belongs now. */
function sayDraftSaved(saved: SavedDraft): void {
  flashToast(t('draft.saved_to', { name: saved.name, folder: draftFolderLabel(saved.targetDir) }));
}

const draftListSave = useDraftSave(() => (draftsEnabled.value ? api.drafts : null), (err) => failureText(err));

async function saveDraftFromList(d: DraftDto): Promise<void> {
  if (draftBusyKey.value) return;
  draftBusyKey.value = d.key;
  try {
    const saved = await draftListSave.save(d);
    if (saved) {
      sayDraftSaved(saved);
      await afterDraftsChanged();
    }
  } catch (err) {
    showToast({ message: failureText(err) }, ERROR_TOAST_MS);
  } finally {
    draftBusyKey.value = null;
  }
}

/** Delete from the Drafts view: to the trash, like any deleted file. */
async function discardDraftFromList(d: DraftDto): Promise<void> {
  if (draftBusyKey.value) return;
  draftBusyKey.value = d.key;
  try {
    await api.drafts.discard(d.key);
    flashToast(t('draft.discarded', { name: d.name }));
    await afterDraftsChanged();
  } catch (err) {
    showToast({ message: failureText(err) }, ERROR_TOAST_MS);
  } finally {
    draftBusyKey.value = null;
  }
}

function onPreviewDraftSaved(saved: SavedDraft): void {
  sayDraftSaved(saved);
  void afterDraftsChanged();
  // Standing in the folder it went to: show it there.
  if (!navView.value && !trashMode.value) void load();
}

function onPreviewDraftDiscarded(): void {
  const name = previewTarget.value?.basename ?? '';
  flashToast(t('draft.discarded', { name }));
  void afterDraftsChanged();
}

/** The New document dialog's "Open Drafts" (at the draft limit). */
function openDraftsFromNewDocument(): void {
  showNewDocument.value = false;
  void loadNavView('drafts');
}

// Upload
const uploadJobs = ref<UploadJob[]>([]);
const fileInputEl = ref<HTMLInputElement | null>(null);

// Modals
const showNewFolder = ref(false);
const showNewDocument = ref(false); /* belge:n1 */
/* Import from another cloud (modals/ImportModal), offered while the server
   says this person may (`capabilities.imports`). */
const showImport = ref(false);
const importOffered = computed(() => capabilitiesData.value?.imports === true);
const importError = (err: unknown, fallback: string): string => (err as Error)?.message || fallback;
const importsApi = importsClient(importsCall(api.jsonFetch, api.endpoints.manager));
/* A folder's rules (modals/RulesModal): the folder they are asked of. */
const rulesFor = ref<string | null>(null);
const rulesOffered = computed(() => capabilitiesData.value?.rules === true);
const rulesApi = rulesClient(importsCall(api.jsonFetch, api.endpoints.manager));
const showRename = ref(false);
const showDelete = ref(false);
const showPreview = ref(false);
const showArchiveCreate = ref(false);
const showArchiveExtract = ref(false);
const showArchivePassword = ref(false);
const archiveTargets = ref<FileNode[]>([]);
const archiveTarget = ref<FileNode | null>(null);
const archiveDestinationDir = ref('');
/** A "Create archive" request is on its way. */
const archiveCreateBusy = ref(false);
/**
 * The archives an extraction is being prepared for (the server downloads and
 * inspects the whole archive before it can queue the job), by path. ⚠ Per
 * archive: #67 held one flag for creating AND extracting, so an "Extract
 * here" was dropped, silently, whenever an unrelated archive was being made.
 */
const archiveExtracting = ref<Set<string>>(new Set());
const archiveError = ref('');
const archiveInPane = ref(false);
const archivePasswordError = ref('');
const archivePasswordAction = ref<{
  target: FileNode;
  dest: string;
  inPane: boolean;
} | null>(null);

const archiveSuggestedName = computed(() => {
  if (archiveTargets.value.length !== 1) return 'archive';
  return archiveTargets.value[0]?.basename.replace(/\.[^.]+$/, '') || 'archive';
});
const ARCHIVE_CREATE_FORMATS: ArchiveCreateFormat[] = ['zip', '7z', 'tar', 'tar.gz', 'tar.bz2', 'tar.xz'];
/* The formats THIS server can make (capabilities.archive): every one but a
 * plain ZIP needs 7-Zip there, so a server without it offers ZIP alone. A
 * server with no `archive` block predates archive creation: nothing is
 * offered, and "Create archive…" is not in the menu. */
const archiveAllowedFormats = computed<ArchiveCreateFormat[]>(() => {
  const configured = capabilitiesData.value?.archive?.allowed_formats ?? [];
  return configured.filter((format): format is ArchiveCreateFormat => ARCHIVE_CREATE_FORMATS.includes(format));
});
const archiveDefaultFormat = computed<ArchiveCreateFormat>(() => {
  const configured = capabilitiesData.value?.archive?.default_format;
  if (configured && archiveAllowedFormats.value.includes(configured)) return configured;
  return archiveAllowedFormats.value.includes('7z') ? '7z' : archiveAllowedFormats.value[0] ?? 'zip';
});
const archiveEncryption = computed(() => capabilitiesData.value?.archive?.encryption !== false);
const archiveSuggestedFolder = computed(() =>
  (archiveTarget.value?.basename || 'archive')
    .replace(/\.(tar\.(gz|bz2|xz)|zip|7z|rar|tgz|gz|bz2|xz)$/i, '') || 'archive',
);
const renameTarget = ref<FileNode | null>(null);
/* The request each dialog sends (composables/useDialogRequest): busy while it
 * is on its way — the dialog cannot be closed under it (Modal `busy`) and a
 * second press sends nothing (a folder rename on an object store copies every
 * object inside the request; a second Save met the half-copied folder and was
 * refused as "already here") — and its refusal IN the dialog while that dialog
 * is on screen, a toast once it is not (lesson #498). Every opening is a new
 * session: an earlier request's busy state and refusal never show against a
 * new target.
 *
 * Why the dialog shows the refusal at all: a failure used to be only EMITTED,
 * which the stock web app logs to the console — the dialog stayed open and
 * silent, the one answer a person can act on (the name is taken) unseen. */
const renameReq = useDialogRequest(showRename);
const newFolderReq = useDialogRequest(showNewFolder);
const deleteReq = useDialogRequest(showDelete);
const { busy: renameBusy, error: renameError } = renameReq;
const { busy: newFolderBusy, error: newFolderError } = newFolderReq;
const { busy: deleteBusy, error: deleteError } = deleteReq;
/* ui-fix — does the open rename/delete/new-folder modal belong to the side
 * pane? (the menu is identical to the main pane's; this routes the mutation
 * to the right one.) */
const mutationInPane = ref(false);
const previewTarget = ref<FileNode | null>(null);
/** Is the list of apps in: the answer came, or there is none to wait for? */
const appsAnswered = computed(
  () => (typeof props.config.plugins === 'boolean' || !!capabilitiesData.value) && (!pluginsEnabled.value || pluginActions.loaded.value),
);
watch(
  () => [showPreview.value, previewTarget.value?.path, previewAppChoice.value, appsAnswered.value] as const,
  ([shown, path, choice, answered], [, wasPath, wasChoice]) => {
    if (previewApps.value && shown && path === wasPath && choice === wasChoice) return;
    previewApps.value = shown && answered ? { views: pluginViewList.value, rules: pluginOpenRules.value } : null;
  },
  { flush: 'sync' },
);
watch(showPreview, (shown) => {
  if (shown || !heldCapabilities) return;
  capabilitiesData.value = heldCapabilities;
  heldCapabilities = null;
});
const previewMode = ref<'edit' | 'view'>('edit');
/* #56 — the type a document was just CREATED as, for the viewer's `openAs`:
 * `LICENSE` made as Plain text opens in the text editor although its name
 * picks no viewer. Tied to that one path (prev/next to another file drops it)
 * and forgotten when the viewer closes — a later open goes by the file itself,
 * like every other open. */
const previewOpenAs = ref<{ path: string; ext: string } | null>(null);
const previewOpenAsExt = computed(() =>
  previewOpenAs.value && previewTarget.value?.path === previewOpenAs.value.path
    ? previewOpenAs.value.ext
    : null,
);
watch(showPreview, (open) => {
  if (!open) previewOpenAs.value = null;
  // Drafts: a draft's editor closed — its row changed (and may be gone).
  if (!open && draftsEnabled.value && previewTarget.value && draftKeyOf(previewTarget.value.path)) {
    void afterDraftsChanged();
  }
});
const showPerm = ref(false);
const permTarget = ref<FileNode | null>(null);
/* tasi:m1 — "Move to…" / "Copy to…" ask the SAME dialog where; only the mode
 * differs, so there is one piece of state and not two dialogs. */
const showDestPicker = ref(false);
const destPickerMode = ref<'move' | 'copy'>('move');
const destPickerTargets = ref<FileNode[]>([]);
/* wiring:e2 vault — what the folder chooser knows of vaults: the ones this
   tab knows, and the vault the chosen items are in (null: outside every
   vault). Inside a vault only that vault is a destination; outside, none is. */
const destPickerVaultRoots = computed(() => {
  void vault.version.value;
  void showDestPicker.value;
  return vault.roots();
});
const destPickerVaultFrom = computed(() => {
  const first = destPickerTargets.value[0];
  return first ? vault.rootOf(first.path) : null;
});
const destPickerBusy = ref(false);

/* === koru:k1 — inspector (details) panel ===
 * Open/closed preference persists under `filex.inspector`; the panel itself
 * mounts with v-if so the closed state leaves zero DOM behind. */
const INSPECTOR_LS_KEY = 'filex.inspector';
const showInspector = ref<boolean>(
  (() => {
    try {
      return localStorage.getItem(INSPECTOR_LS_KEY) === '1';
    } catch {
      return false;
    }
  })(),
);
function persistInspector(v: boolean) {
  try {
    localStorage.setItem(INSPECTOR_LS_KEY, v ? '1' : '0');
  } catch {
    /* quota / private mode */
  }
}
function toggleInspector() {
  showInspector.value = !showInspector.value;
  persistInspector(showInspector.value);
  // One panel on the right at a time: the details or the assistant.
  if (showInspector.value) showAssistant.value = false;
}
function openInspector() {
  if (!showInspector.value) {
    showInspector.value = true;
    persistInspector(true);
  }
  showAssistant.value = false;
}

/* === the AI assistant (task #269) ========================================
 * The button is the server's to offer (`capabilities.assistant.button`: on,
 * set up, not hidden by the administrator, and the person holds
 * ai.assistant) - every surface draws it from that and from nothing else.
 * The panel docks where the details panel does; one of the two at a time.
 * Its client rides this explorer's own transport: the same credential, the
 * same language, the same proxy (/api/files/assistant). */
const showAssistant = ref(false);
const assistantButton = computed(() => capabilitiesData.value?.assistant?.button === true);
const assistantApi = assistantClient(
  {
    request: api.rawRequest,
    json: api.jsonFetch,
    failure: (status: number, body: string) => requestFailure(status, body, locale.value),
  },
  assistantBase(api.endpoints.manager),
);
function toggleAssistant() {
  showAssistant.value = !showAssistant.value;
  if (showAssistant.value && showInspector.value) {
    showInspector.value = false;
    persistInspector(false);
  }
}
/* The paths the assistant is offered with a message: the focused pane's
   selection, as the selection bar counts it. */
const assistantSelection = computed(() => activeTargets().map((n) => n.path));
watch(assistantButton, (on) => {
  if (!on) showAssistant.value = false;
});
function closeInspector() {
  if (showInspector.value) {
    showInspector.value = false;
    persistInspector(false);
  }
}

/* === gezinti:g1 — navigation panel (SideNav) =============================
 * One explorer with the navigation everybody already knows, collapsible so the
 * existing UI keeps its width when somebody does not want it (GitHub #14).
 *
 * The panel is NOT gated on role or profile: administrators get it too, and
 * so is everything else the header and the panel draw. Gating any of it would
 * be exactly the "one behaviour on one surface" split this shared package
 * exists to prevent — which is precisely what a per-role profile in the web
 * app turned out to be. */
const uiProfile = computed(() => resolveUiProfile(props.config.uiProfile));
/**
 * Is this the REDUCED explorer — one pane, one folder, list/grid only?
 *
 * ⚠⚠ This is the only question `uiProfile` still answers, and it is a question
 * about REDUCTION, never about LOOK. The shell (the header with its one search
 * field, the filter row, "+ New", the Folders/Files sections, the info panel's
 * tabs, the storage line) is what filex IS — it is not a profile anything can
 * be put into, so nothing below reads a profile to decide whether to draw it.
 * The day that distinction blurs again, the profiles become two products with
 * one name, which is exactly what this pass undid.
 *
 * ⚠ There are TWO values, and the rule for everything else — a typo, or the
 * profile removed after v0.40.0 — lives in `lib/uiProfile` together with the
 * argument for it. Nothing here branches on a retired name; this file asks one
 * question of a value that has already been resolved.
 */
const simpleUi = computed(() => uiProfile.value === 'simple');

/**
 * ⚠ `showInfoPanel` is documented public API ("whether the info panel toggle
 * is visible") and until now nothing read it: an embedder who set it to false
 * got the toggle anyway. Default stays TRUE, so every existing embed —
 * including the admin SPA, which passes `showInfoPanel: true` — is unchanged.
 * It hides the TOGGLE, exactly as documented; the inspector itself stays
 * reachable from the context menu, which is what the option says.
 */
const infoPanelToggle = computed(() => props.config.showInfoPanel !== false);
/* === surucu:d1 — the shell (GitHub #14, the reporter's mockups) ===========
 * There is no `driveShell` computed any more, and its absence is the point:
 * the filter row, "+ New", the info-panel tabs and the storage line are drawn
 * because this is filex, not because a caller passed a string. Grep for
 * `surucu:d1` to find them; every one of them is now unconditional or gated on
 * something real (a folder to filter, a person to have a quota).
 */

const SIDENAV_LS_KEY = 'filex.sidenav';
const sideNavExpanded = ref<boolean>(
  (() => {
    try {
      const v = localStorage.getItem(SIDENAV_LS_KEY);
      if (v === '1') return true;
      if (v === '0') return false;
    } catch {
      /* private mode / embed with site data blocked */
    }
    // No stored choice: expanded. A collapsed default would ship a navigation
    // panel most people never discover, which is the problem it was built for.
    return true;
  })(),
);
function persistSideNav(v: boolean) {
  try {
    localStorage.setItem(SIDENAV_LS_KEY, v ? '1' : '0');
  } catch {
    /* quota / private mode — the choice just will not survive the session */
  }
}
/**
 * Narrow mode: the panel is a drawer over the listing, and this is its open
 * state. Deliberately NOT persisted and NOT the same ref as the desktop
 * collapse: at 390px a remembered "expanded" would reopen the drawer on top of
 * the files every single time the explorer mounts.
 */
const navDrawerOpen = ref(false);
/**
 * Is the panel part of this deployment at all? On by default everywhere —
 * except under `rootPath`, where there is no storage list to show and the views
 * would list files from outside the folder the embed was confined to.
 */
const sideNavEnabled = computed(() => props.config.sideNav ?? !rootPathProp);
const navVisible = computed(
  () => sideNavEnabled.value && (isNarrow.value ? navDrawerOpen.value : true),
);
/**
 * Is the navigation panel already offering Trash as a destination?
 *
 * ⚠ Keyed to `sideNavEnabled`, NOT to `navVisible`. Three cases decided here,
 * and each one is a judgement about whether the person has a way to the bin
 * that is not this row:
 *
 *   - collapsed to the icon rail → OFFERING. The entry is still rendered, still
 *     one click, still labelled for a screen reader; only its text is gone.
 *   - the drawer under 560px, closed → OFFERING. The toolbar's panel toggle is
 *     on screen at every width, so the destination is one tap away. Keying this
 *     to `navVisible` instead would add and remove a row from the LISTING every
 *     time somebody opened or closed the drawer — the folder changing under
 *     them for a reason that has nothing to do with the folder.
 *   - no panel at all (`sideNav: false`, or the default under `rootPath`) → NOT
 *     offering, and the row stays. That is the case it was invented for: a
 *     listing with no other door to the bin.
 *
 * `trashVisible: false` is handled inside the helper and outranks all of it —
 * it means no Trash anywhere, panel entry included.
 */
const navOffersTrash = computed(
  () => sideNavEnabled.value && props.config.trashVisible !== false,
);

/** What the toolbar toggle reports as pressed. */
const navToggleOn = computed(() =>
  isNarrow.value ? navDrawerOpen.value : sideNavExpanded.value,
);
function toggleSideNav() {
  if (!sideNavEnabled.value) return;
  if (isNarrow.value) {
    navDrawerOpen.value = !navDrawerOpen.value;
    return;
  }
  sideNavExpanded.value = !sideNavExpanded.value;
  persistSideNav(sideNavExpanded.value);
}
function closeNavDrawer() {
  navDrawerOpen.value = false;
}

/** Storages the caller reaches only through a grant — marked in the panel. */
const sharedStorageNames = ref<string[]>([]);

/**
 * The Connections section's entries — "Connections" and "API keys" — and the two
 * overlays they open. Both surfaces already lived in this package
 * (ConnectionsPanel, TokensPanel) and neither was reachable from inside the
 * explorer: our own web app wired the buttons in its page shell, so an
 * embedder's users had no path to a protocol guide or to the API token those
 * guides tell them to use.
 *
 * ⚠ Not gated on role. The backend decides — ConnectionsPanel is the protocol
 * guides and the credentials they need, which every caller may read, and
 * /api/tokens caps every scope against the caller's own role.
 */
const connectionsEnabled = computed(() => props.config.connections ?? !simpleUi.value);

/**
 * paylas:m1 — may the panel draw its "My shares" row?
 *
 * ⚠ `=== true`, not `?? <default>`: the row's screen is the HOST's, this
 * component only announces the intent, and an embedder who has not said yes
 * has not built that screen. Silence therefore has to mean no — the inverse of
 * `connectionsEnabled` above, whose panel this component draws itself and can
 * always deliver on.
 */
const mySharesEnabled = computed(() => props.config.mySharesVisible === true);

/**
 * Is this caller an integration rather than a person (backend migration 00030)?
 *
 * A filex API token authenticates AS its owner, so from here a shared embed
 * token and somebody's own token are indistinguishable — only the server knows
 * which kind it is, and it says so in `capabilities.caller_kind`. A host that
 * already knows can say so with `config.callerKind`, which wins — purely to
 * spare the flash of a Starred row that appears and then disappears when
 * capabilities land.
 *
 * ⚠ Defaults to "person" in every unknown state — no config, capabilities not
 * back yet, or a server too old to answer. The cost of guessing wrong that way
 * is one row too many for a moment; guessing the other way would hide Recent
 * and API keys from every ordinary user of every older server.
 */
const callerIsApp = computed(
  () => (props.config.callerKind ?? capabilitiesData.value?.caller_kind) === 'app',
);
/**
 * The identity-bearing surfaces: API keys, Recent, Starred, Shared with me.
 * ⚠ Suppression is per token KIND, never per role — a viewer is still a person
 * with their own recents. And it is not the whole panel: Upload, the storages,
 * Trash and "Connections" stay useful inside an embed.
 */
const identitySurfaces = computed(() => !callerIsApp.value);
/**
 * #162 - may the panel draw its "App store" row? ONE rule for every host
 * (lib/appStoreRow): the host has the page (`config.appStorePage`), the caller
 * is a person, and the server shows this person the screen - asked here, once
 * per host decision and caller kind, never by the host. The web SPA and the
 * desktop app read the same answer from the same code.
 */
const appStoreVisible = ref(false);
let appStoreAsk = 0;
watch(
  () => [props.config.appStorePage === true, callerIsApp.value] as const,
  async ([hostHasPage, isApp]) => {
    const seq = ++appStoreAsk;
    if (!appStoreAsks(hostHasPage, isApp)) {
      appStoreVisible.value = false;
      return;
    }
    const status = await api.appStoreStatus();
    // A newer question (the caller kind landed meanwhile) owns the answer.
    if (seq === appStoreAsk) appStoreVisible.value = appStoreRowShown(hostHasPage, isApp, status);
  },
  { immediate: true },
);
const appStoreEnabled = computed(() => appStoreRowShown(props.config.appStorePage === true, callerIsApp.value, { visible: appStoreVisible.value }));
const showConnections = ref(false);
const showTokens = ref(false);
function openConnections() {
  showTokens.value = false;
  showConnections.value = true;
}
function openTokens() {
  // Belt and braces: the panel entry is gone for an app token, but a host may
  // also open this overlay from its own chrome, and /api/tokens would answer
  // that caller with a 403 it has nowhere to show.
  if (callerIsApp.value) return;
  showConnections.value = false;
  showTokens.value = true;
}
function closeOverlays() {
  showConnections.value = false;
  showTokens.value = false;
}
const anyOverlayOpen = computed(() => showConnections.value || showTokens.value);
/** ConnectionsPanel reports its own failures; surface them the way the
 *  explorer surfaces everything else rather than swallowing them. */
function onConnectionsError(err: unknown) {
  const msg = err instanceof Error ? err.message : String(err);
  emit('error', { message: msg, context: { op: 'connections' } });
  flashToast(msg);
}

/**
 * View modes the toolbar offers. `simple` drops gallery: a four-way switcher
 * is one of the things #14 named as power-user chrome, and gallery is the one
 * nobody outside a photo folder reaches for.
 */
const allowedViewModes = computed<ViewMode[] | undefined>(() =>
  simpleUi.value ? ['list', 'grid'] : undefined,
);
// A stored 'gallery' outlives a switch to the simple profile, and the button
// that would take the user back out of it is the one the profile hides.
watchEffect(() => {
  if (simpleUi.value && viewMode.value === 'gallery') viewMode.value = 'grid';
});

/* === surucu:d1 — the filter row =========================================
 * Three chips over the listing in hand: Type · Modified · Size.
 *
 * ⚠ CLIENT-SIDE, and that is the honest place for them, not a shortcut. The
 * listing endpoint reads exactly six parameters (`action`, `path`, `filter`,
 * `storage`, `parent`, `cache`) and has no `limit`/`offset` either — so the
 * rows in hand ARE the folder, and filtering them here answers the whole
 * question rather than "the first page of it". Wiring a chip to a `min_size`
 * the server never reads would look identical and change nothing.
 *
 * ⚠ Reset on navigation. A filter that survives a folder change makes the next
 * folder look empty, and the reason is off-screen the moment you scroll.
 */
const driveFilters = ref<DriveFilters>({ ...EMPTY_FILTERS });
/* gorunum:v1-advsearch — declared HERE, beside the row's own state, and not
   down with the rest of the dialog's wiring: `filtersOn` and `displayFiles`
   read them, and a ref declared after a computed that touches it is the exact
   "Cannot access X before initialization" this file was taken down by once
   before (see the navVisible watcher note in onMounted). */
const advFilters = ref<DriveFilters | null>(null);
const advScope = ref<AdvScope>('name');
/**
 * surucu:d1-sort — WHERE THE ROWS IN HAND GOT THEIR ORDER, and the only place
 * in the bundle that knows. `files` is a search answer exactly when
 * `searchQuery` is set (`load()` picks `action=search` / `/api/files/search`
 * off that same ref), and a search answer is RANKED: the backend scores every
 * candidate (`internal/search/scorer.go`, ported from VS Code's Quick Open)
 * and returns best-first.
 *
 * ⚠⚠ Owner's ruling, 2026-09-12, verbatim (translated from Turkish): "the
 * filter in advanced search should belong to it alone. The other, ordinary
 * search and the ⌘K side must stay in relevance order." Measured the next day
 * on qldemo with the query `s`: the server ranked `Documents/server.ts` first
 * and the list drew it FIFTEENTH of seventeen, because the active sort key was
 * applied to everything the listing shows. Nothing looked broken — the grid
 * and the list agreed with each other and every test was green — because
 * re-alphabetising a ranked list is indistinguishable from sorting a folder.
 *
 * ⚠ Both scopes, one answer: the advanced dialog's content search lands in
 * `files` through this same ref, so it is covered without a second rule. The
 * ⌘K palette never needed one — it renders its own hits straight from
 * `paletteGlobalSearch` and reaches for no comparator (verified, not assumed).
 *
 * ⚠ Declared HERE, above `displayFiles`, for the reason the `advFilters` note
 * above gives: a ref/computed declared after the computed that reads it is the
 * "Cannot access X before initialization" this file was taken down by once.
 *
 * ⚠ And NOT a module-level flag in `lib/sortOrder`: the split view's secondary
 * pane only ever lists (`SecondaryPane.loadPane` calls `index`), so a global
 * "we are searching" would silently unsort the pane that is not.
 */
const listingOrder = computed<ListingOrder>(() =>
  searchQuery.value || serverOrderedView.value ? 'relevance' : 'sort',
);
/* pane:p1 — `filtersOn` and `displayFiles` USED TO LIVE HERE, and they are the
 * clearest example of what this refactor is for: they compose the filter row's
 * narrowing, the advanced dialog's narrowing and the sort into the rows a
 * listing draws — a PANE's job, done once in the host, which is why the split
 * view's right-hand half had no filter row for two months and would have had
 * to grow a second copy of this to get one. They are `FilePane`'s
 * `displayFiles` / `filtersOn` now, and every pane has them.
 *
 * ⚠ `advFilters` stays here, and it is not an exception: it belongs to the
 * advanced SEARCH, which is the window's (one search field, one dialog, one
 * set of results). It is handed to the main pane as `extra-filters`, which is
 * a narrowing composed AFTER the pane's own chips rather than instead of them.
 * ⚠ `listingOrder` stays here for the same reason and is passed as `order`:
 * whether the rows in hand were RANKED by the server is a fact about the
 * answer the host fetched, not a preference the pane holds. The split pane
 * only ever lists a folder, so it is never in relevance mode — which is
 * exactly why a global "we are searching" flag would have been wrong.
 */

/* gorunum:v2-topbar / pane:p1 — the breadcrumb's "Subfolders" chevron used to
 * be fed from here, which is why only the left-hand pane had one: the host
 * knows ONE folder's listing and there are two panes. It is derived inside
 * `FilePane` now, from the rows that pane is holding. */

function clearDriveFilters() {
  advFilters.value = null /* gorunum:v1-advsearch — the escape hatch clears BOTH */;
  setDriveFilters({ ...EMPTY_FILTERS });
}
function setDriveFilters(v: DriveFilters) {
  driveFilters.value = v;
  // A selection the filter just hid would still be what Delete acts on, with
  // nothing on screen to say so.
  selection.clear();
}
watch(
  () => `${currentPath.value}|${navView.value}`,
  () => {
    if (filtersActive(driveFilters.value)) driveFilters.value = { ...EMPTY_FILTERS };
    /* gorunum:v1-advsearch — the advanced filters belong to the search that
       set them, so they survive the rebase a search causes (a search moves
       `currentPath` to the storage root, which is what fires this watcher) and
       are dropped the moment there is no search left to belong to. */
    if (!searchQuery.value) advFilters.value = null;
  },
);

/* === gorunum:v1-advsearch — the Advanced search dialog ===================
 *
 * One results surface: whatever the dialog asks for lands in `files` through
 * the same `load()` a toolbar search lands in. There is no second list, no
 * "search results" page and no separate empty state — the dialog composes a
 * query, the explorer runs it, and the rows arrive where rows always arrive.
 *
 * Two things the dialog cannot do itself, and they live here because this is
 * where the API client is:
 *
 *  1. **Scope routing.** `name` is served by the manager's
 *     `?action=search&filter=…`, which is what the toolbar already uses and
 *     what returns adapter-qualified rows. `content`/`all` exist ONLY on
 *     `/api/files/search` (the manager's search action hardcodes
 *     `search.ScopeName`), whose rows are raw node rows — so they are mapped
 *     onto the listing shape below.
 *  2. **The live count**, which is a real query. See `advSearchCount`.
 */
const showAdvSearch = ref(false);
/* etiket:k2 — the dialog offers the person's tags, each with its kind, as
   picks under the Tags box. Asked for when it opens, through the same
   module-level cache as the panel's list, so it costs nothing when the panel
   already has them — and works in an embed that shows no panel at all. */
const advKnownTags = ref<TagItem[]>([]);
watch(showAdvSearch, async (open) => {
  if (!open) return;
  advKnownTags.value = await fetchAllTags({
    apiBase: props.config.apiBase ?? '',
    authHeaders: () => buildAuthHeaders(),
    authCredentials: api.credentialsMode(),
  });
});
/** The folder the dialog was opened from, frozen for its lifetime. */
const advPathBase = ref('');

/**
 * Whether the content scopes may be offered at all.
 *
 * ⚠ This USED to be a capability check: `/api/files/search` answered with a
 * `storage_id` and no storage name, the explorer has no id→name map, and a row
 * wearing the wrong drive's name is worse than a scope we did not offer — so
 * the tabs were gated to single-storage installs, where the guess could not be
 * wrong. `handlers/search.go` now labels every hit with its drive's name (and
 * its owner) in `describeHits`, so there is nothing left to guess and the
 * scopes are offered everywhere. Kept as a computed rather than deleted: the
 * prop is public API, and an embedder pointed at an older backend still gets
 * hits with no `storage` — which `hitToNode` (lib/searchHit) falls back for,
 * row by row.
 */
const advContentAvailable = computed(() => true);

/** How many hits we ask the content endpoint for. The manager's search action
 *  uses 250 internally; matching it keeps the two scopes comparable. */
const ADV_CONTENT_LIMIT = 250;

/**
 * #207 (audit D6) — the narrowing that travels WITH a search: the advanced
 * dialog's choices (type, dates, sizes, folder, owner) and the "show hidden
 * files" choice, as the server's parameters (lib/advSearch advFilterParams).
 * The server applies them before it cuts its page, so the rows that come
 * back are already the answer; the browser narrows nothing after them.
 */
function searchNarrow(f: DriveFilters | null = advFilters.value): Record<string, string> {
  return advFilterParams(f ?? EMPTY_FILTERS, Date.now(), { showHidden: showHiddenFiles.value });
}

/** True while the rows on screen are a search the BROWSER ran (inside an
 *  encrypted-names folder the server cannot read the names): only then is
 *  the advanced narrowing still the pane's to apply. */
const searchRanLocally = ref(false);

/** Run one advanced search and hand back the rows - narrowed by the server -
 *  and whether the answer was cut, in the server's own word (`truncated`). */
async function advFetchRows(
  scope: AdvScope,
  query: string,
  target: string,
  narrow: Record<string, string> = searchNarrow(),
): Promise<{ rows: FileNode[]; truncated: boolean; local: boolean }> {
  if (scope === 'name') {
    /* wiring:e2 names — inside an encrypted-names folder the name search is
       the browser's own (the server cannot read the names). */
    const local = await e2eSearchInside(target, query);
    const resp = local ?? (await api.search(target, query, narrow));
    return {
      rows: filterListing(await e2eNames.decorate(resp.files, { root: resp.e2e_root || null })),
      truncated: advSearchTruncated(resp.files.length, MANAGER_SEARCH_PAGE, resp.truncated),
      local: !!local,
    };
  }
  const page = await api.globalSearchPage(query, { limit: ADV_CONTENT_LIMIT, scope, narrow });
  const storageName = adapter.value || configStorages.value[0]?.name || '';
  return {
    rows: filterListing(await e2eNames.decorate(page.hits.map((h) => hitToNode(h, storageName)))),
    truncated: advSearchTruncated(page.hits.length, ADV_CONTENT_LIMIT, page.truncated),
    local: false,
  };
}

/** The target `load()` would use for the current position. */
function advTarget(): string {
  const requested = currentPath.value ?? '';
  return multiStorageRoot.value ? virtualToWire(requested) : qualify(requested);
}

/**
 * The dialog's live count — a REAL query, not an estimate.
 *
 * ⚠ It costs exactly what pressing Search costs: the same request, the same
 * rows, the same client-side narrowing. There is no cheaper way to answer it —
 * neither endpoint has a count mode — so the dialog prints that the number is
 * produced by running the search rather than letting it look free.
 *
 * `capped` is the other half of the honesty: when the server returned as many
 * hits as it was allowed to, the client-side filters narrowed a window and the
 * number describes the rows that came back, not the storage.
 */
async function advSearchCount(req: AdvSearchRequest): Promise<AdvCountResult> {
  const query = advQueryString(req);
  // The dialog's choices go to the server with the query (#207): the rows
  // that come back ARE the count. Only a search the browser ran itself (an
  // encrypted-names folder) is narrowed here, by the same choices.
  const { rows, truncated, local } = await advFetchRows(req.scope, query, advTarget(), searchNarrow(req.filters));
  const shown = local && filtersActive(req.filters) ? applyFilters(rows, req.filters) : rows;
  return {
    count: shown.length,
    capped: truncated,
  };
}

function openAdvancedSearch(seed: string) {
  advPathBase.value = qualify(currentPath.value ?? '') || '';
  advSearchSeed.value = seed;
  showAdvSearch.value = true;
}
const advSearchSeed = ref('');

function applyAdvancedSearch(req: AdvSearchRequest) {
  showAdvSearch.value = false;
  advScope.value = req.scope;
  advFilters.value = filtersActive(req.filters) ? { ...req.filters } : null;
  const q = advQueryString(req);
  // Same text as the box already holds → the `searchQuery` watcher will not
  // fire, so the reload (which the new scope/filters need) is issued here.
  if (q === searchQuery.value) void load();
  else searchQuery.value = q;
}

/** Typing in the toolbar field is a plain search again — it replaces whatever
 *  the dialog set rather than silently inheriting filters the user cannot see
 *  from a box that shows only words. */
function onToolbarSearch(v: string) {
  advFilters.value = null;
  advScope.value = 'name';
  /* gorunum:v3-shell — Home has no listing behind it, and `searchQuery` is
     watched by `load()`. Setting it here re-entered loadNavView('home') on
     every keystroke — two fetches per pause, for a narrowing that could not
     appear anywhere. The words are not lost: Enter hands them to the command
     palette (Toolbar `searchEscalates`), which is the "everywhere" search the
     field's own ⌘K chip advertises. */
  if (navView.value === 'home') return;
  searchQuery.value = v;
}
/* === /gorunum:v1-advsearch === */

/**
 * surucu:d1 — what the header field says it will search: the folder you are
 * standing in, by name. At a storage root that is the storage; in a panel view
 * ("Recent", a tag) it is that view's own name, because searching from there
 * searches what is on screen.
 */
const driveScopeLabel = computed(() => {
  /* ⚠ The field searches the WHOLE storage (`?action=search` filters by
     storage id only — see handlers/manager.go vfSearch), and at the virtual
     root every storage. Naming the open FOLDER here ("Search in Photos") was
     a lie the user found: results came from the whole storage. The scope is
     the storage; the folder-scoped box is FilterBar's "Filter in this
     folder…". Home, the virtual root and the cross-storage views (Recent,
     Starred, Shared, tags) have no single storage → the everywhere wording.
     ⚠ `multiStorageRoot` is the MODE (the admin explorer is always in it), not
     the place: inside a storage the scope is that storage. Gating on the mode
     printed "Search all storages" on every admin folder (caught by
     e2e/tests/107 on the v0.42.2 chain). */
  if (navView.value || atVirtualRoot.value) return '';
  const name = adapter.value;
  if (!name) return '';
  const st = configStorages.value.find((s) => s.name === name);
  return st?.label || name;
});

/**
 * surucu:d1 — the ⌘K escalation. The header field searches THIS folder (it
 * sets `searchQuery`, which the loader answers with `action=search`); this
 * hands the same words to the command palette, which is where "everywhere",
 * the saved searches and the commands live. One box, one shortcut, and the
 * hint printed on the box does what it says.
 */
const paletteSeed = ref('');
function openPaletteWith(q: string) {
  paletteSeed.value = q;
  showPalette.value = true;
}

/**
 * surucu:d1 — "Request files" from the New menu: the access modal on the
 * CURRENT folder, opened on its file-drop tab. The modal already owns that
 * surface; this only gives it a target, since the folder you are standing in
 * is not a selected row and has no FileNode of its own.
 */
const permInitialTab = ref<'perms' | 'share' | 'drop' | undefined>(undefined);
function openFileRequest() {
  const path = qualify(currentPath.value);
  if (!path || !requestFilesHeld.value) return;
  const segs = currentPath.value.split('/').filter(Boolean);
  permTarget.value = {
    path,
    basename: segs.length ? segs[segs.length - 1] : adapter.value,
    type: 'dir',
  };
  permInitialTab.value = 'drop';
  showPerm.value = true;
}

/** surucu:d1 — a link minted from the details panel; same event the share
 *  dialog emits, so a host listening for `share-created` hears both. */
function onInspectorShareCreated(payload: { path: string; url: string }) {
  emit('share-created', { path: payload.path, url: payload.url, pin: null });
  flashToast(t('inspector.copied'));
}

/* === surucu:d1 — the storage line under the navigation ==================
 * Fetched once per mount. The gate is `identitySurfaces` and nothing else: a
 * quota is one PERSON's ceiling, so an app token has nobody to have one, but
 * every surface that has a person behind it draws the same line — this is the
 * shell, not a profile. `quotaMe()` answers null for a server without the
 * route, and null renders nothing at all.
 *
 * ⚠ WHICH number the line prints is `lib/storageLine`'s decision, not this
 * function's. It used to print `used_bytes` for everybody — the person's
 * upload counter (`SUM(nodes.size) WHERE owner_id = me`, and the upload path
 * is the only one that sets an owner) — under "Storage", in the sentence
 * Home's card uses for a drive's size. Measured on a production install
 * (2026-09-25): card 245.3 GB, line 523.5 MB. Now a person with a quota sees
 * their share of it; everybody else sees the drives the panel lists, from the
 * same `homeStorages` the Home cards are drawn from, and the server is asked
 * only for the drives the host sent no size for (the desktop app sends names
 * only).
 */
const quotaMine = ref<QuotaSnapshot | null>(null);
const quotaDrives = ref<MeasuredDrive[] | null>(null);
/* ⚠ A lazy `computed`, and it has to stay one: `homeStorages` is declared
   further down, so anything that reads it at setup time — a `watch` on this
   line, say — throws "Cannot access before initialization" and takes the
   explorer down (the `isNarrow` note in onMounted). */
const quotaSnapshot = computed(() => storageLine(quotaMine.value, homeStorages.value, quotaDrives.value));
async function loadQuota() {
  if (!identitySurfaces.value) {
    quotaMine.value = null;
    return;
  }
  const q = await api.quotaMe();
  quotaMine.value = q;
  quotaDrives.value = needsMeasuredDrives(q, homeStorages.value) ? await api.storageUsage() : null;
}

/**
 * nodeRowToFileNode — the starred / recently-opened / tag endpoints answer
 * with raw node rows (relative `path`, numeric `storage_id`), not the listing
 * shape. The conversion itself lives in `lib/nodeRow` (pure, unit-tested);
 * this binds it to the explorer's config. Every view that lists such rows —
 * Recent, Starred, a tag, the Home cards, the Recently-opened tray — goes
 * through here, so they all carry the same `perm` + `read_only` the context
 * menu gates its write verbs on.
 */
function nodeRowToFileNode(row: Record<string, unknown>): FileNode | null {
  return nodeRowToFileNodePure(row, {
    storages: configStorages.value,
    multiStorageRoot: multiStorageRoot.value,
  });
}

/** How many rows one page of a per-person view asks for. */
const NAV_PAGE = 100;

/**
 * #207 — what the server said about the view on screen: how many rows it has
 * in all and whether more are left than were loaded. Null for every other
 * place. The strip under the listing reads it (`nav-more`).
 */
const navMore = ref<{
  kind: 'recent' | 'starred' | 'shared' | 'tag';
  total: number;
  truncated: boolean;
  /** The server offset of the next page (rows the browser drops - an
   *  encrypted folder's key file - must not shift it). */
  next: number;
} | null>(null);
const navMoreBusy = ref(false);

/** The order the person chose for the view on screen, as the server's
 *  `sort` (`-modified`, `name`...); '' = the server's own (their time,
 *  newest first). Read from the view's memory (lib/viewPrefs). */
const navSortParam = computed(() => {
  if (!serverOrderedView.value) return '';
  const key = currentFolderKey.value;
  if (!key || !folderIsRemembered(key)) return '';
  const p = folderPrefs(key);
  if (!p?.k) return '';
  return `${p.d === 'desc' ? '-' : ''}${p.k}`;
});
watch(navSortParam, (now, before) => {
  if (now === before || !serverOrderedView.value) return;
  if (navView.value === 'tag' && navTag.value) void loadTagView(navTag.value, navTagKind.value);
  else if (navView.value === 'recent' || navView.value === 'starred' || navView.value === 'shared') void loadNavView(navView.value);
});

/** GET one page of one of the view endpoints. Returns rows already in listing
 *  shape, with the server's total and whether more are left. */
async function fetchNavRows(
  kind: 'recent' | 'starred' | 'shared',
  offset = 0,
): Promise<{ rows: FileNode[]; total: number; truncated: boolean }> {
  const base = props.config.apiBase ?? '';
  const params = new URLSearchParams({ limit: String(NAV_PAGE), offset: String(offset) });
  if (navSortParam.value) params.set('sort', navSortParam.value);
  const url =
    kind === 'shared'
      ? `${base}/api/files/manager/shared-with-me?${params}`
      : kind === 'starred'
        ? `${base}/api/files/manager/star/list?${params}`
        : `${base}/api/files/manager/recent?${params}`;
  // ⚠ await. `buildAuthHeaders` is async because a token may be a function the
  // desktop shell resolves per call; spreading the un-awaited promise sends the
  // request with no Authorization header and it fails silently with a 401.
  const headers = await buildAuthHeaders();
  const res = await fetch(url, {
    headers,
    // ⚠ NOT 'include' — with a bearer token this is cross-origin for every
    // embedder serving the UI from another origin (the desktop app): a credentialed
    // cross-origin request cannot be answered with `ACAO: *`.
    credentials: api.credentialsMode(),
  }).catch((err) => {
    // Home asks nothing else, and shows an empty list for this one: without
    // the word here nobody learns that the server went, or that it is back.
    noteRequestFailed('background', Date.now(), err);
    throw err;
  });
  noteRequestSucceeded();
  if (!res.ok) throw new Error(String(res.status));
  const body = await res.json();
  const page = (rows: FileNode[]) => ({
    rows,
    total: typeof body?.total === 'number' ? body.total : offset + rows.length,
    truncated: body?.truncated === true,
  });
  if (kind === 'shared') {
    // The shared endpoint already answers in the listing shape, and reports
    // which storages are grant-only in the same call.
    sharedStorageNames.value = Array.isArray(body?.storages) ? body.storages : [];
    return page(await e2eNames.decorate((Array.isArray(body?.files) ? body.files : []) as FileNode[]));
  }
  const rows: Record<string, unknown>[] = Array.isArray(body?.nodes) ? body.nodes : [];
  /* wiring:e2 names — Recent, Starred and Home name an item inside an
     encrypted folder by its plaintext while that folder is unlocked, and as
     "🔒 Encrypted item" while it is not (rows carry `e2e_root`). */
  return page(await e2eNames.decorate(rows.map(nodeRowToFileNode).filter((n): n is FileNode => n !== null)));
}

/** #207 — the next page of the view on screen, appended in the server's
 *  order. The strip offers it while the server says more are left. */
async function loadMoreNav() {
  const more = navMore.value;
  if (!more || !more.truncated || navMoreBusy.value) return;
  navMoreBusy.value = true;
  const at = currentPath.value;
  try {
    const next =
      more.kind === 'tag'
        ? await fetchTagRows(navTag.value, navTagKind.value, more.next)
        : await fetchNavRows(more.kind, more.next);
    if (currentPath.value !== at) return;
    files.value = [...files.value, ...next.rows];
    navMore.value = { kind: more.kind, total: next.total, truncated: next.truncated, next: more.next + NAV_PAGE };
  } catch (err) {
    flashToast(err instanceof Error ? err.message : String(err));
  } finally {
    navMoreBusy.value = false;
  }
}

/* === gorunum:v3-shell — the Home view's own state ========================
 * Two lists and a flag, and nothing else: the storages are already
 * `config.storages` (the host's list, kept current by its own Refresh) and the
 * cards come from GridView, so Home adds no third source of truth about what
 * exists — it only asks the two per-user endpoints the panel's Recent and
 * Starred rows already ask.
 *
 * ⚠ `files` stays EMPTY while Home is open. Home is not a listing: it renders
 * its own sections, and putting its rows in `files` would hand the selection,
 * the inspector, the keyboard range and every `files.length` in this file a
 * list nobody is standing in.
 */
const homeRecent = ref<FileNode[]>([]);
const homeStarred = ref<FileNode[]>([]);
const homeLoading = ref(false);

/* === #57 — the order the person put their storages in ====================
 * `config.storages` is the HOST's order; the panel and Home draw the person's
 * (`lib/storageOrder`: none saved = the host's order, unchanged). The panel
 * announces a new order and it is stored here — on the account beside the
 * palette, with this browser's mirror for the first paint, or in the mirror
 * alone for an embed that wires no account document. */
const storageOrder = useStorageOrder();
const navStorages = computed(() => orderStorages(configStorages.value, storageOrder.saved.value));
function onReorderStorages(keys: string[]) {
  saveStorageOrder(keys, navStorages.value);
}

/**
 * The storages Home draws.
 *
 * ⚠ Straight from `config.storages`, NOT a second fetch. The host already
 * decided which drives this caller may see (RBAC on the server, then
 * `fetchVisibleStorages` in our own app) and the navigation panel two hundred
 * pixels to the left is rendering that same array — a Home that asked for its
 * own copy could show a drive the panel beside it hides.
 *
 * #57 — and in the SAME ORDER as that panel: the person's own
 * (`navStorages`), so a drive they moved to the top of the panel is not the
 * third card on Home.
 */
/* A drive's figure is a lower bound while its catalog does not cover all of
   it: the host says so (`usedPartial`, from the usage endpoint's `coverage`),
   or else the last listing did (coverageMap). */
const homeStorages = computed(() =>
  navStorages.value.map((s) =>
    s.usedPartial !== undefined || !(s.name in coverageMap.value)
      ? s
      : { ...s, usedPartial: coverageMap.value[s.name] !== null },
  ),
);

async function loadHome() {
  homeLoading.value = true;
  try {
    // ⚠ Both at once and neither fatal on its own: a server without the
    // starred endpoint must still be able to show somebody their recents.
    const [r, st] = await Promise.all([
      // Not asked for while the person has Recent turned off (lib/recentShown).
      recentHidden() ? [] : fetchNavRows('recent').then((p) => p.rows).catch(() => [] as FileNode[]),
      fetchNavRows('starred').then((p) => p.rows).catch(() => [] as FileNode[]),
    ]);
    homeRecent.value = r;
    homeStarred.value = st;
  } finally {
    homeLoading.value = false;
  }
}
// "Show recent files" turned back on while Home is open: its files were not asked for.
watch(recentHidden, (hidden) => {
  if (!hidden && navView.value === 'home') void loadHome();
});

/* === #224 — saved searches ==============================================
 * Kept on the account when the server says it keeps them for THIS caller
 * (`capabilities.saved_searches`). Told false — an app token, an explorer
 * confined to a folder, an older server — the server is never asked and the
 * palette keeps the browser's own list, as it did before (CommandPalette
 * bul:s3). Until capabilities answers: neither (`null`). When it never
 * answers: the browser's list. The rule is the capability, never the host. */
const capabilitiesAnswered = ref(false);
/** The account in words, for the one-time offer to take the browser's list. */
const savedSearchAccount = ref('');
const savedFolders = provideSavedSearches(api, advTarget, (row: SavedSearch) => {
  savedFolders.activeId.value = row.id;
  void loadNavView('search');
}, {
  maySave: () => !e2eActive.value,
  available: () => {
    if (capabilitiesData.value) return capabilitiesData.value.saved_searches === true;
    return capabilitiesAnswered.value ? false : null;
  },
  account: () => savedSearchAccount.value,
});
/** A saved search's own name, wherever a path segment is named. */
const savedSearchName = savedSearchNamer(savedFolders);
/** A saved search the address names that cannot be shown: gone, somebody
 *  else's, or a list that could not be read. Said over the empty listing. */
const savedSearchProblem = ref<'' | 'missing' | 'failed'>('');
onMounted(() => {
  void loadCapabilities().finally(() => {
    capabilitiesAnswered.value = true;
  });
});
watch(
  () => savedFolders.home.value === 'account' && savedFolders.legacy.value.length > 0 && !savedSearchAccount.value,
  (need) => {
    if (!need) return;
    const said = accountWords(props.config.account?.person ?? accountPerson.value);
    if (said) {
      savedSearchAccount.value = said;
      return;
    }
    fetchMeOnce()
      .then((body) => {
        savedSearchAccount.value = accountWords(body?.user);
      })
      .catch(() => {
        /* the offer then names no account: "this account" */
      });
  },
  { immediate: true },
);
/** Which account, unmistakably: the address before the display name. */
function accountWords(p: AccountPerson | null | undefined): string {
  return (p?.email || p?.username || personName(p) || '').trim();
}

/** Open one of the panel views in the main pane. */
async function loadNavView(kind: Exclude<NavView, ''>, options: LoadOptions = {}) {
  closeNavDrawer();
  // Every panel view supersedes a folder listing still out (the ticket note
  // at load()): Home and Drafts draw their own state, the others their rows.
  const ticket = tickets.view();
  offlineShown.value = false; // no view of the panel is this computer's list
  if (kind === 'home') {
    // ⚠ The mode is set BEFORE the fetch, unlike the listing views below: Home
    // renders its own sections with their own loading line, so there is
    // nothing to hold back — and setting it afterwards would leave the
    // previous folder's files on screen under the panel row that already reads
    // as selected.
    if (!navView.value) navViewOrigin.value = currentPath.value ?? '';
    navView.value = 'home';
    navTag.value = '';
    navTagKind.value = '';
    trashMode.value = false;
    e2eRoot.value = '';
    forgetFolderPerm();
    selection.clear();
    files.value = [];
    dirname.value = NAV_VIEW_DIRNAME.home;
    commitCurrentPath(NAV_VIEW_DIRNAME.home, options.history);
    adapter.value = '';
    await loadHome();
    return;
  }
  if (kind === 'tag') {
    // The tag view needs a name; the panel calls loadTagView directly.
    if (navTag.value) await loadTagView(navTag.value, navTagKind.value, options);
    return;
  }
  if (kind === 'drafts') {
    // Drafts (issue #71) is drawn by its own view (DraftsView), like Home: the
    // mode and the address move first (lesson #608 — a refresh in the gap
    // must reload THIS view), then the rows come.
    if (!navView.value) navViewOrigin.value = currentPath.value ?? '';
    navView.value = 'drafts';
    navTag.value = '';
    navTagKind.value = '';
    trashMode.value = false;
    e2eRoot.value = '';
    forgetFolderPerm();
    selection.clear();
    files.value = [];
    dirname.value = NAV_VIEW_DIRNAME.drafts;
    commitCurrentPath(NAV_VIEW_DIRNAME.drafts, options.history);
    adapter.value = '';
    await loadDraftRows();
    return;
  }
  if (kind === 'trash') {
    void probeTrashPolicy(); /* tablo:t1 — in parallel: the banner is above the
                                listing and must not wait behind it */
    await loadTrash(options);
    // ⚠ After loadTrash, not before: loadTrash goes through load()-adjacent
    // state and the mode has to be the last word, or the panel row for Trash
    // never lights up.
    if (!trashMode.value) return; // the person went on meanwhile
    navView.value = 'trash';
    navTag.value = '';
    navTagKind.value = '';
    return;
  }
  loading.value = true;
  // ⚠ Only when coming from a real folder. Stepping Starred → Recent used to
  // record `.starred` as the origin, so "up" out of Recent landed in Starred
  // and the user had to press it twice to get back to their files.
  if (!navView.value) navViewOrigin.value = currentPath.value ?? '';
  navView.value = kind;
  navTag.value = '';
  navTagKind.value = '';
  trashMode.value = false;
  e2eRoot.value = '';
  forgetFolderPerm();
  selection.clear();
  // ⚠⚠ The view's address moves NOW, with `navView`, not when its rows
  // arrive. A refresh re-reads `currentPath` (load() with no path: the
  // realtime layer's reload, the Refresh button, the end of an action); in
  // the gap it still said the view being LEFT, so a refresh landing there
  // loaded that view again and, answering last, put it back on screen — the
  // click was undone (Starred → Recent, v0.47.0 release gate, spec 106, two
  // full runs in two). Home already sets its address first, for its own
  // reason (its note above).
  const address = kind === 'search' ? `.search~${savedFolders.activeId.value}` : NAV_VIEW_DIRNAME[kind];
  dirname.value = address;
  commitCurrentPath(address, options.history);
  navMore.value = null;
  try {
    if (kind === 'search') {
      files.value = [];
      searchTruncated.value = false;
      savedSearchProblem.value = '';
      // A reload on `#.search~<id>` can arrive before capabilities: whether
      // the account keeps a list for this caller is its answer.
      await loadCapabilities();
      if (!savedFolders.ready.value) await savedFolders.refresh();
      if (!isNewestLoad(ticket)) return;
      const row = savedFolders.rows.value.find(item => item.id === savedFolders.activeId.value);
      if (!row) {
        // Gone, somebody else's, or a list this caller has none of: said,
        // never an empty listing that looks like a search with no results.
        savedSearchProblem.value = savedFolders.home.value === 'account' && !savedFolders.ready.value ? 'failed' : 'missing';
        return;
      }
      const result = await advFetchRows(row.scope, row.query, row.target, searchNarrow(row.filters));
      if (!isNewestLoad(ticket)) return;
      files.value = result.rows;
      searchTruncated.value = result.truncated;
      adapter.value = '';
      return;
    }
    const got = await fetchNavRows(kind);
    if (!isNewestLoad(ticket)) return;
    files.value = got.rows;
    navMore.value = { kind, total: got.total, truncated: got.truncated, next: NAV_PAGE };
    // These three span every storage, so the crumb reads "/ > Starred", not
    // "/ > My files > Starred", which would name a storage half the rows are
    // not in. Trash keeps its storage crumb: trash IS per-storage.
    adapter.value = '';
  } catch (err) {
    if (!isNewestLoad(ticket)) return;
    const msg = err instanceof Error ? err.message : String(err);
    files.value = [];
    emit('error', { message: msg, context: { op: `nav-view:${kind}` } });
    flashToast(msg);
  } finally {
    if (isNewestLoad(ticket)) loading.value = false;
  }
}

/** One page of a tag's rows, in the server's order (#207). */
async function fetchTagRows(
  name: string,
  kind: TagKind | '',
  offset: number,
): Promise<{ rows: FileNode[]; total: number; truncated: boolean }> {
  const got = await fetchTaggedPage(
    name,
    {
      apiBase: props.config.apiBase ?? '',
      authHeaders: () => buildAuthHeaders(),
      authCredentials: api.credentialsMode(),
    },
    { limit: NAV_PAGE, offset, kind, sort: navSortParam.value },
  );
  const rows = await e2eNames.decorate(got.rows.map(nodeRowToFileNode).filter((n): n is FileNode => n !== null));
  return { rows, total: got.total, truncated: got.truncated };
}

/* === etiket:t1 — the tag view ==========================================
 * "Tagged files should show up inside the tag." A tag is not a folder: its
 * files live all over the tree and in every storage, so this is the same
 * shape as Starred — a per-user endpoint answering with node rows, each
 * carrying its own qualified path, so opening one navigates normally.
 *
 * The sentinel is `.tag~<name>` (lib/listing). Every surface that renders a
 * path segment — tab strip, breadcrumb, inspector heading, the address-bar
 * hash — goes through `virtualSegmentLabel`, so none of them can print the
 * sentinel the way the strip once printed `.shared`.
 */
async function loadTagView(tag: string, kind: TagKind | '' = '', options: LoadOptions = {}) {
  closeNavDrawer();
  const name = String(tag ?? '').trim();
  if (!name) return;
  const ticket = tickets.view();
  offlineShown.value = false;
  loading.value = true;
  if (!navView.value) navViewOrigin.value = currentPath.value ?? '';
  navView.value = 'tag';
  navTag.value = name;
  navTagKind.value = kind;
  trashMode.value = false;
  e2eRoot.value = '';
  forgetFolderPerm();
  selection.clear();
  // etiket:k2 — the kind is part of the address (`.mytag~x` / `.teamtag~x`),
  // so a reload or a copied link opens the same one of two same-named tags.
  // Set before the rows arrive, like loadNavView: a refresh in the gap must
  // reload THIS tag, not the view being left (its note).
  const seg = makeTagSegment(name, kind);
  dirname.value = seg;
  commitCurrentPath(seg, options.history);
  navMore.value = null;
  try {
    const got = await fetchTagRows(name, kind, 0);
    if (!isNewestLoad(ticket)) return;
    files.value = got.rows;
    navMore.value = { kind: 'tag', total: got.total, truncated: got.truncated, next: NAV_PAGE };
    // Spans every storage, like Starred/Recent/Shared — so no storage crumb.
    adapter.value = '';
  } catch (err) {
    if (!isNewestLoad(ticket)) return;
    const msg = err instanceof Error ? err.message : String(err);
    files.value = [];
    emit('error', { message: msg, context: { op: `nav-view:tag:${kind ? `${kind}:` : ''}${name}` } });
    flashToast(msg);
  } finally {
    if (isNewestLoad(ticket)) loading.value = false;
  }
}

/**
 * The tags that exist, for the panel's Tags section.
 *
 * ⚠ WHEN this loads was a deliberate decision, not a default: `tags/all` is a
 * distinct-scan and the panel renders in every mounted explorer (a page can
 * hold several). It is therefore NOT fetched during mount — it is asked for
 * once the first listing is on screen, through a module-level cache that
 * dedupes concurrent callers and reuses the answer for a minute
 * (lib/tags.ts). N explorers on a page cost ONE query; a navigation costs
 * none. The cache is dropped the instant the user edits tags, which is the
 * only staleness anybody can notice.
 */
const navTags = ref<TagItem[]>([]);
const navTagsLoaded = ref(false);

async function loadNavTags(force = false) {
  if (!navVisible.value) return; // no panel → nobody can see the list
  navTags.value = await fetchAllTags({
    apiBase: props.config.apiBase ?? '',
    authHeaders: () => buildAuthHeaders(),
    authCredentials: api.credentialsMode(),
    force,
  });
  navTagsLoaded.value = true;
}

/* === /etiket:t1 === */

/**
 * gorunum:v3-shell — what the panel's first group does.
 *
 * ⚠ "My files" is answered with an ordinary navigation, not with a view. It
 * opens the ROOT — the storage list in a multi-storage install, the storage
 * root in a single-storage one, and the confined floor inside a `rootPath`
 * embed (load() clamps it, so the row cannot be used to climb out of a
 * confined explorer). `load('')` also clears `navView`, which is what takes
 * the panel's highlight off whichever view you were in.
 */
function openNavDest(dest: NavDest) {
  if (dest === 'myfiles') {
    closeNavDrawer();
    void load('');
    return;
  }
  void loadNavView(dest);
}

/** Panel to a storage root. */
function openNavStorage(name: string) {
  closeNavDrawer();
  void load(multiStorageRoot.value ? name : '');
}

/**
 * Which storages are grant-only, asked once at mount so the panel can mark them
 * before anybody opens the shared view. `limit=1` on purpose: the storage list
 * is built from every grant, the page size only bounds the item rows.
 */
async function loadSharedStorages() {
  try {
    const base = props.config.apiBase ?? '';
    const res = await fetch(`${base}/api/files/manager/shared-with-me?limit=1`, {
      headers: await buildAuthHeaders(),
      credentials: api.credentialsMode(),
    });
    if (!res.ok) return;
    const body = await res.json();
    sharedStorageNames.value = Array.isArray(body?.storages) ? body.storages : [];
  } catch {
    // Silent — an older backend has no such endpoint, and the panel is still
    // useful without the shared markers.
  }
}
/* === /gezinti:g1 === */
/**
 * What a user path READS AS — the folder's own name, or the view's.
 *
 * ⚠ Takes the path as an argument rather than reading `currentPath`, because
 * there are two panes and the details panel follows whichever one has the
 * keyboard (see `inspectorDirLabel`).
 *
 * ⚠ The `trashMode` special case it used to open with is gone, and that is a
 * removal, not an omission: the trash view parks `.trash` in `currentPath`, and
 * `virtualSegmentLabel('.trash')` is `t('node.trash')` — the same string, by
 * the same route as every other view. One of the two was going to be forgotten
 * the next time a view was added; it is the one that could be.
 */
function folderLabelOf(path: string): string {
  const p = (path ?? '').replace(/^\/+|\/+$/g, '');
  /* No path = the top of the tree. In multi-storage that is the DRIVE LIST, so
     naming it after `adapter` — whichever storage was loaded last — would head
     the panel with a drive the person is not looking at. */
  if (!p) return multiStorageRoot.value ? t('breadcrumb.root') : (adapter.value || t('breadcrumb.root'));
  const seg = p.split('/').pop() || p;
  /* etiket:t1 — a THIRD surface that renders a path segment, and it had the
     same hole the tab strip did: in a virtual view the details panel headed
     itself ".starred". Same shared resolver, so it cannot drift again. */
  const virtual = virtualSegmentLabel(seg, t, savedSearchName);
  if (virtual) return virtual;
  /* wiring:e2 names — the plaintext of an encrypted folder's subfolder. */
  const e2eLabel = e2eNames.segmentLabel(qualify(p));
  return e2eLabel ?? seg;
}
function onInspectorManage(n: FileNode) {
  permTarget.value = n;
  showPerm.value = true;
}
/* === /koru:k1 === */

// RBAC helpers. '' means ACL is not enforced on this storage → full access
// (the pre-RBAC default). Otherwise 'editor'/'owner' may write; only 'owner'
// manages permissions. Enforcement is server-side; this just shapes the menu.
function permCanEdit(p: string | undefined): boolean {
  // A read-only storage refuses every write on the server (403 "storage is
  // read-only") whatever level the ACL grants — an owner of a read-only mount
  // is an owner who cannot write. Say so here rather than after the click:
  // until this line the toolbar offered New folder / Upload and the sidebar's
  // "+ New" menu on a read-only mount, and the user found out from the error
  // (issue #30). The level itself is left alone: 'owner' still opens the
  // permissions panel, sharing a read-only file is still allowed.
  if (dirReadOnly.value) return false;
  // undefined = ACL not enforced (dev / unwired) → full access. In production
  // the backend always sends a level; 'none'/'viewer' cannot write, only
  // 'editor'/'owner' can.
  return p === undefined || p === 'editor' || p === 'owner';
}
function permIsOwner(p: string | undefined): boolean {
  return p === 'owner';
}
/* ⚠⚠ THE CONTEXT MENU MUST BE THE SAME EVERYWHERE (owner, 2026-09-19: "son
 * kullanılanlar, ana sayfa gibi sayfalarda context menu eksik kalıyor.
 * CONTEXT MENÜ HER YERDE AYNI OLMALI").
 *
 * `dirPerm` / `dirReadOnly` describe the FOLDER being listed, and only
 * `load()` sets them. Recent, Starred, Shared, a tag view and Home list rows
 * from every storage and have no folder — so whatever folder was open LAST
 * answered for them. On the landing page that is no folder at all
 * (`dirPerm === ''`), and `permCanEdit('')` is false, so the menu on a Home
 * card or a Recent row came up without Rename / Delete / Move to / Share.
 * After a writable folder had been visited the stale level said yes to
 * everything, including rows on a read-only mount. Intermittent, therefore
 * reported as "eksik kalıyor" rather than "yok".
 *
 * Three rules restore one menu:
 *   1. entering a virtual view forgets the folder (`forgetFolderPerm`), so
 *      nothing stale can leak into it;
 *   2. a row answers for itself — its own `perm` (every listing carries it
 *      now, `handlers/meta.go`) and its own storage's `read_only`;
 *   3. a multi-selection is as weak as its weakest row, because the server
 *      refuses the whole batch on the one row the caller may not touch.
 * What stays hidden in a virtual view is only what is structurally
 * impossible there — New folder, Upload, Paste need a destination folder
 * (`atVirtualRoot`).
 */
function forgetFolderPerm() {
  dirPerm.value = '';
  searchedPerm.value = '';
  dirReadOnly.value = false;
}
/** A view whose rows span every storage: no folder is behind it. */
const inVirtualView = computed(() => !!navView.value && navView.value !== 'trash');
/** The row's own level; the folder's when the row has none. In a virtual view
 *  a row without a level (a server older than `handlers/meta.go`'s `perm`)
 *  is ungated — the server enforces, this only shapes the menu — rather than
 *  gated by an empty folder level that would hide every write verb.
 *  ⚠ #103: and so is such a row while NO folder level is known (`dirPerm`
 *  is `''` between leaving a view and the folder's answer). A folder's own
 *  rows never get here: `load()` hands them the folder's level when it
 *  commits them (lib/rowLevel). */
function rowPerm(n: FileNode): string | undefined {
  if (typeof n.perm === 'string') return n.perm;
  return fallbackRowLevel(inVirtualView.value, dirPerm.value);
}
/** The row sits on a read-only storage: its own `read_only` (nav/tag rows),
 *  else the host's storage list — a folder listing's rows carry no flag of
 *  their own because `dirReadOnly` already answers for the whole folder. */
function nodeReadOnly(n: FileNode): boolean {
  if (n.read_only === true) return true;
  const storage = typeof n.storage === 'string' ? n.storage : '';
  if (!storage) return false;
  return configStorages.value.some((s) => s.name === storage && s.readOnly === true);
}
/** May the caller write THIS row — level and read-only mount folded together.
 *  The one predicate behind the editor/preview split and the menu's write
 *  verbs, so a Home card and a listing row cannot disagree. */
function nodeCanEdit(n: FileNode): boolean {
  return permCanEdit(rowPerm(n)) && !nodeReadOnly(n);
}
const PERM_RANK: Record<string, number> = { none: 0, viewer: 1, editor: 2, owner: 3 };
// Effective perm for a selection: a single entry's own perm, the WEAKEST of a
// multi-selection's own perms, else the directory perm (background / rows
// that carry no level).
function selPerm(sel: FileNode[]): string | undefined {
  if (sel.length === 0) return dirPerm.value;
  let weakest: string | undefined;
  let ungated = false;
  for (const n of sel) {
    const p = rowPerm(n);
    if (p === undefined) {
      ungated = true;
      continue;
    }
    if (weakest === undefined || (PERM_RANK[p] ?? 0) < (PERM_RANK[weakest] ?? 0)) weakest = p;
  }
  // An ungated row (no level, unwired ACL) never strengthens a selection
  // that also holds a gated one; alone, it stays ungated.
  return weakest ?? (ungated ? undefined : dirPerm.value);
}
/** Any row of the selection on a read-only storage → the selection is. */
function selReadOnly(sel: FileNode[]): boolean {
  return sel.some(nodeReadOnly);
}
/* #196 — every question a menu row waits on (the folder permissions here, the
 * encryption answer below, the desktop's keep state) is counted, so a row's
 * menu opens once they are answered instead of drawing rows late under the
 * pointer (`openCtxMenu`). */
const rowAnswers = pendingAnswers();
/* #196 - the answers themselves, asked BEFORE a menu opens and remembered per
 * person and storage (lib/menuAnswers): a listing asks every row's questions
 * in one batched request per question (prefetchMenuAnswers), the live socket
 * says when they went stale (`access.changed`, onAccessChanged), and a menu
 * reads them at once. Only a question nothing is known about yet holds a menu
 * that is about to open (rowAnswers, at most MENU_ANSWER_WAIT_MS). They only
 * shape the menu: the server decides every action again. */
const menuAnswers = menuAnswerStore();
onBeforeUnmount(() => menuAnswers.dispose());
/** The rule set each family of answers is asked under: a change drops that
 *  family's remembered answers (lib/menuAnswers `sign`). */
function menuSig(): { p: string; e: string } {
  const policy = capabilitiesData.value?.e2e_policy;
  return {
    p: [...(heldByFolder.value ?? [])].sort().join(','),
    e: policy ? `${policy.available}|${policy.policy}` : '',
  };
}
/** Whose remembered answers these are: this server, this account, its tenant
 *  and the root this explorer is confined to. Asked once there is something
 *  to remember (an encryption policy, or permissions that differ from folder
 *  to folder) and the rule sets are known. Until then, and when the account
 *  cannot be told, the answers live in memory for the page. */
async function attachMenuAnswers(): Promise<void> {
  await Promise.all([loadCapabilities(), ownPermissionsAsked]);
  if (!capabilitiesData.value?.e2e_policy && !heldByFolder.value?.length) return;
  let who: { id?: unknown; provider_id?: unknown } | null | undefined;
  try {
    who = (await fetchMeOnce())?.user as { id?: unknown; provider_id?: unknown } | null | undefined;
  } catch {
    who = null;
  }
  const origin = connectionsBase(props.config) || (typeof location !== 'undefined' ? location.origin : '');
  const scope = who && typeof who.id === 'number' ? [origin, who.id, who.provider_id ?? '', rootFloor].join('|') : null;
  menuAnswers.attach(scope, menuSig());
  prefetchMenuAnswers();
}
onMounted(() => void attachMenuAnswers());
/* Permissions that differ from folder to folder (`config.permissionsByFolder`
 * — a role allowing Delete only in Scratch) are asked of the server per path
 * and remembered here: path → the permissions held there. Until a path is
 * answered its folder-dependent actions stay hidden; a failed question offers
 * them, and the server decides as before. */
const folderAllowed = ref<Record<string, string[]>>({});
const folderAsking = new Set<string>();
// Bumped when the account's permissions change: an answer asked before is
// dropped, not written into the fresh cache.
let folderGen = 0;
watch(
  () => [heldPermissions.value, heldByFolder.value],
  () => {
    folderGen++;
    folderAsking.clear();
    folderAllowed.value = {};
    menuAnswers.sign('p', menuSig().p); /* #196 */
  },
);
function askFolderAllowed(paths: string[]): void {
  const byFolder = heldByFolder.value;
  if (!byFolder?.length) return;
  // #196 - asked again when it is not fresh (another era, or old); a
  // remembered answer is shown meanwhile (folderHeldAt).
  const missing = paths.filter((p) => !menuAnswers.fresh('p', p) && !folderAsking.has(p));
  if (!missing.length) return;
  missing.forEach((p) => folderAsking.add(p));
  const perms = [...byFolder];
  const gen = folderGen;
  const settle = (answers: string[][], ok: boolean) => {
    if (gen !== folderGen) return;
    const next = { ...folderAllowed.value };
    missing.forEach((p, i) => {
      next[p] = answers[i] ?? [];
      // A failed question offers every action (the server decides), for this
      // page only: it is not remembered as the answer.
      menuAnswers.put('p', p, next[p], ok);
      folderAsking.delete(p);
    });
    folderAllowed.value = next;
  };
  // #196 - only a question nothing is known about yet holds a menu that is
  // about to open; one with a remembered answer is asked in the background.
  const answered = missing.some((p) => folderHeldAt(p) === undefined) ? rowAnswers.start() : () => {};
  api
    .allowedAt(missing, perms)
    .then(
      (answers) => settle(answers, true),
      () => settle(missing.map(() => perms), false),
    )
    .finally(answered);
}
/** The per-folder permissions held at `path`: this page's answer, else the
 *  remembered one (#196), else undefined (never answered). */
function folderHeldAt(path: string): string[] | undefined {
  return folderAllowed.value[path] ?? (menuAnswers.peek('p', path) as string[] | undefined);
}
/** permHeld for an action on `paths`: every one of them must allow it. */
function permHeldAt(p: string, pathsIn: string[]): boolean {
  /* wiring:e2 vault — asked as the vault folder (vaultAskPath). */
  const paths = [...new Set(pathsIn.map(vaultAskPath))];
  if (!heldPermissions.value || !paths.length || !heldByFolder.value?.includes(p)) {
    return permHeld(p);
  }
  // ⚠ Starts a request from inside a computed; the answer lands later in
  // `folderAllowed`, which re-runs it. Nothing reactive is written now.
  askFolderAllowed(paths);
  return paths.every((x) => folderHeldAt(x)?.includes(p) ?? false);
}
/* wiring:e2 policy — may this account START encrypting here? The server's
 * answer per path (`POST /api/files/e2e/allowed`, backend internal/e2epolicy):
 * the platform operator's switch for the tenant, the tenant's policy,
 * `files.encrypt` on that path and — under the `approval` policy — an
 * approval: `allowed`, `request` or `denied`.
 *
 * ⚠ Asked for administrators too: the policy `off` stops them as well, and
 * the per-folder permission question above is never asked for them.
 * ⚠ It only shapes the menu — every door that creates a key file or a `.fxe`
 * asks the same rule on the server. A question that fails answers `allowed`
 * (useFileApi e2eAllowedAt), and a server older than the policy says nothing
 * in its capabilities, which reads `allowed` too: the menu of before, and the
 * server decides.
 * ⚠ And it only ever OFFERS what the account may do anyway: "allowed" is
 * necessary, not sufficient. The answer does not look at `files.create`, at a
 * read-only storage or at what a key may write, so every caller also asks the
 * question that was already there — `canWriteHere`, the row's own `w`.
 *
 * Remembered per path until the listing is read again (`load` forgets them),
 * so an approval granted meanwhile shows at the next visit. */
const e2eAnswers = ref<Record<string, E2eAnswer>>({});
const e2eAsking = new Set<string>();
// Bumped when the answers are forgotten: a question asked before is dropped,
// not written into the fresh cache.
let e2eGen = 0;
function forgetE2eAnswers(): void {
  e2eGen++;
  e2eAsking.clear();
  e2eAnswers.value = {};
  menuAnswers.sign('e', menuSig().e); /* #196 */
}
watch(
  () => [
    heldPermissions.value,
    heldByFolder.value,
    capabilitiesData.value?.e2e_policy?.available,
    capabilitiesData.value?.e2e_policy?.policy,
  ],
  forgetE2eAnswers,
);
/** The cache key of one question: the kind first (it holds no `:`), then the
 *  wire path. */
function e2eAskKey(path: string, kind: E2eRequestKind): string {
  return `${kind}:${path}`;
}
async function askE2eAnswers(asks: { path: string; kind: E2eRequestKind }[]): Promise<void> {
  // #196 - asked again when it is not fresh (another era, or old); the
  // remembered answer is shown meanwhile (e2eAnswerAt).
  const missing = asks.filter((a) => {
    const k = e2eAskKey(a.path, a.kind);
    return !menuAnswers.fresh(`e:${a.kind}`, a.path) && !e2eAsking.has(k);
  });
  if (!missing.length) return;
  for (const a of missing) e2eAsking.add(e2eAskKey(a.path, a.kind));
  const gen = e2eGen;
  // #196 — counted until the answer is in the cache, and only when nothing is
  // known about it yet: a menu waiting on it (`openCtxMenu`) then opens with
  // the row already in its place. A question with a remembered answer holds
  // no menu.
  const unknown = missing.some((a) => e2eKnownAt(a.path, a.kind) === undefined);
  const answered = unknown ? rowAnswers.start() : () => {};
  let failed = false;
  try {
    const answers = await api.e2eAllowedAt(missing, {
      onFailed: () => {
        failed = true;
      },
    });
    if (gen !== e2eGen) return;
    const next = { ...e2eAnswers.value };
    missing.forEach((a, i) => {
      const k = e2eAskKey(a.path, a.kind);
      next[k] = answers[i] ?? 'allowed';
      // The fallback of a failed question ("allowed", the server decides) is
      // this page's only: it is not remembered as the answer.
      menuAnswers.put(`e:${a.kind}`, a.path, next[k], !failed);
      e2eAsking.delete(k);
    });
    e2eAnswers.value = next;
  } finally {
    answered();
  }
}
/** #196 - the encryption answer known for a path and kind: this page's, else
 *  the remembered one, else undefined (never answered). */
function e2eKnownAt(path: string, kind: E2eRequestKind): E2eAnswer | undefined {
  return e2eAnswers.value[e2eAskKey(path, kind)] ?? (menuAnswers.peek(`e:${kind}`, path) as E2eAnswer | undefined);
}

/* #196 - the hot tier. Rows asked for at once when a folder is listed: more
 * than the server takes in one question (1000) would be several requests,
 * and a menu on a row past these asks for itself. */
const MENU_PREFETCH_MAX = 500;
/**
 * #196 - ask, before any menu opens, every question the rows of this folder's
 * menus depend on, in one batched request per question: the folder's own (New
 * folder, Upload: `new_folder`, its permissions) and each row's (`file` or
 * `folder`, its permissions); and, from what is remembered, the same questions
 * around it - the storage's root and its first level, the parent's level and
 * the level below (lib/menuAnswers `around`). Only what is not fresh goes out
 * (askFolderAllowed, askE2eAnswers). Nothing below a vault's folder: those
 * rows are asked about as the vault folder, by the menu itself.
 */
function prefetchMenuAnswers(): void {
  if (trashMode.value || navView.value || notFoundPath.value || loadError.value) return;
  const here = qualify(currentPath.value ?? '');
  if (!here.includes('://') || vault.rootOf(here)) return;
  const e2eOn = !!capabilitiesData.value?.e2e_policy && !e2eActive.value;
  const permsOn = !!heldPermissions.value && !!heldByFolder.value?.length;
  if (!e2eOn && !permsOn) return;
  const perms = new Set<string>();
  const e2e = new Map<string, { path: string; kind: E2eRequestKind }>();
  const add = (q: MenuQuestion, path: string) => {
    if (q === 'p') {
      if (permsOn) perms.add(path);
    } else if (e2eOn) {
      const kind = q.slice(2) as E2eRequestKind;
      e2e.set(e2eAskKey(path, kind), { path, kind });
    }
  };
  add('p', here);
  add('e:new_folder', here);
  for (const n of files.value.slice(0, MENU_PREFETCH_MAX)) {
    if (!n || typeof n.path !== 'string' || !n.path.includes('://') || isStorageRow(n) || vault.isVaultRow(n)) continue;
    add('p', n.path);
    // The encryption rows show only on rows this person can write (`w`), and
    // never on what is already encrypted.
    if (!nodeCanEdit(n) || n.e2e || n.e2e_root) continue;
    if (n.type === 'dir') add('e:folder', n.path);
    else if (!isFxeRow(n)) add('e:file', n.path);
  }
  for (const a of menuAnswers.around(here)) add(a.q, a.path);
  if (perms.size) askFolderAllowed([...perms].slice(0, 1000));
  if (e2e.size) void askE2eAnswers([...e2e.values()].slice(0, 1000));
}

/* #196 - the server said what this person may do may have changed
 * (`access.changed`), or the socket was down long enough to miss it. Every
 * remembered answer becomes stale (still shown, asked again when hot), the
 * account's own permissions are read again, and the folder is listed again -
 * its rows carry their own level - which asks the hot tier again. A change
 * everybody connected heard is spread over ACCESS_SPREAD_MS so a role edit
 * does not make every open explorer ask in the same instant. */
const ACCESS_SPREAD_MS = 2_000;
let accessTimer: ReturnType<typeof setTimeout> | null = null;
function onAccessChanged(news: { all: boolean; resync: boolean }): void {
  menuAnswers.stale();
  if (news.resync) {
    prefetchMenuAnswers();
    return;
  }
  if (accessTimer) return;
  accessTimer = setTimeout(
    () => {
      accessTimer = null;
      loadOwnPermissions();
      void load();
    },
    news.all ? Math.random() * ACCESS_SPREAD_MS : 0,
  );
}
onBeforeUnmount(() => {
  if (accessTimer) clearTimeout(accessTimer);
  accessTimer = null;
});
/** The encryption answer for one wire path and one kind of encryption:
 *  `new_folder` - a new encrypted folder made IN this folder (the New folder
 *  dialog); `folder` - this folder encrypted where it is; `file` - this file.
 *  ⚠ The kind is the server's too (operator decision 2026-10-03): an approval
 *  opens only the kind it was asked for, so asking without one would show
 *  "allowed" where the server then refuses. */
function e2eAnswerAt(pathIn: string, kind: E2eRequestKind): E2eAnswer {
  const path = vaultAskPath(pathIn); /* wiring:e2 vault */
  const policy = capabilitiesData.value?.e2e_policy;
  if (!policy) return 'allowed';
  // ⚠ Nothing is answered from the capabilities' row itself — not even "the
  // operator switched it off". It is the row of the CALLER'S OWN tenant; the
  // platform operator looking at another tenant's storage is answered by THAT
  // tenant's ceiling and policy, which can differ either way. Only the per-path
  // answer hides a door.
  // ⚠ Starts a request from inside a computed, as permHeldAt does; the answer
  // lands in `e2eAnswers`, which re-runs it.
  void askE2eAnswers([{ path, kind }]);
  // The remembered answer while a fresh one is asked (#196); 'denied' while
  // nothing is known: a row that appears a moment late is better than one
  // that appears and is taken back. A row's menu waits, briefly, only for an
  // answer nothing is known about (`openCtxMenu`).
  return e2eKnownAt(path, kind) ?? 'denied';
}
// Can the current user write into the directory being viewed? Gates the
// toolbar New Folder / Upload / Paste + drag-drop upload.
const canWriteHere = computed(
  () => permCanEdit(dirPerm.value) && permHeldAt('files.create', currentPath.value ? [qualify(currentPath.value)] : []),
);
/** Files may be uploaded here, a search of the folder on screen or not. ⚠ For
 *  uploads alone: they ask what kind of folder it is (uploadDestinationOf),
 *  the other writes go by the listing on screen, which a search has not got.
 *  Not known yet is a yes: that same question answers it (`readOnly`). */
const canUploadHere = computed(
  () => (searchedPerm.value === null ? !dirReadOnly.value : permCanEdit(dirPerm.value || searchedPerm.value)) && permHeldAt('files.create', currentPath.value ? [qualify(currentPath.value)] : []),
);
// Empty-state affordances: the "drop files here" hint + upload button only
// make sense in a real writable folder (not the virtual drives root, not the
// trash view).
const emptyCanUpload = computed(
  () => canUploadHere.value && !atVirtualRoot.value && !trashMode.value,
);
/* The sharing kinds the account holds on the folder being viewed and on the
 * share dialog's item (lib/sharingHeld). "+ New → Request files" makes a file
 * request here and the dialog makes links there, so each asks the same
 * permissions the server will ask — per folder when the role says so. */
const requestFilesHeld = computed(
  () => sharingAt(currentPath.value ? [qualify(currentPath.value)] : []).uploadLinks,
);
const permTargetSharing = computed<SharingHeld | undefined>(() =>
  permTarget.value && heldPermissions.value ? sharingAt([permTarget.value.path]) : undefined,
);

// Context menu
const ctxRef = ref<InstanceType<typeof ContextMenu> | null>(null);
const rootEl = ref<HTMLElement | null>(null);
const toolbarRef = ref<InstanceType<typeof Toolbar> | null>(null);

/* bag:b4 — narrow/embed mini mode.
 * isNarrow: container width < 560px (ResizeObserver on the .fe root, so it
 * tracks the EMBED container, not the viewport) → root gets `fe--narrow`,
 * the toolbar collapses and the upload FAB appears.
 * isCoarse: touch-first device → context menus render as a bottom sheet. */
const isNarrow = ref(false);
const isCoarse = ref(false);
let narrowRO: ResizeObserver | undefined;
let coarseMq: MediaQueryList | undefined;
function syncCoarsePointer(e?: MediaQueryListEvent | MediaQueryList) {
  isCoarse.value = !!(e && 'matches' in e && e.matches);
}
onMounted(() => {
  if (typeof ResizeObserver !== 'undefined' && rootEl.value) {
    narrowRO = new ResizeObserver((entries) => {
      const w = entries[0]?.contentRect?.width ?? rootEl.value?.clientWidth ?? 0;
      isNarrow.value = w > 0 && w < 560;
    });
    narrowRO.observe(rootEl.value);
  }
  if (typeof window !== 'undefined' && window.matchMedia) {
    coarseMq = window.matchMedia('(pointer: coarse)');
    syncCoarsePointer(coarseMq);
    coarseMq.addEventListener?.('change', syncCoarsePointer);
  }
});
onBeforeUnmount(() => {
  narrowRO?.disconnect();
  narrowRO = undefined;
  coarseMq?.removeEventListener?.('change', syncCoarsePointer);
  coarseMq = undefined;
});
/* /bag:b4 */

// Toast (tiny, no lib). Evolved into a snackbar: plain messages keep the old
// 2.5s auto-hide; messages carrying an action ("Geri Al") stay 8s and can be
// dismissed by click or Esc.
interface ToastState {
  message: string;
  actionLabel?: string;
  action?: () => UndoOutcome | Promise<UndoOutcome>;
  /** What pressing the action is (lib/toastSlot): an Undo (the default) or a
   *  plain action with its own words — a drag-out's Stop is not an Undo. */
  after?: ToastAfter;
  /** Who put it up, where that matters (lib/toastSlot `slotTakenBy`). */
  source?: ToastSource;
}
const toast = ref<ToastState | null>(null);
let toastTimer: ReturnType<typeof setTimeout> | undefined;
/** How long a plain message stays up. */
const FLASH_TOAST_MS = 2500;
/** How long a failure stays up: long enough to read a sentence. */
const ERROR_TOAST_MS = 6000;
/** A "still working on it" toast: up until the answer replaces it. */
const STICKY_TOAST_MS = 10 * 60 * 1000;
/** A drag-out's last word that came while another toast held the slot: said
 *  when that toast goes, rather than over it or never. */
let dragEndWaiting: { message: string; ms: number } | null = null;
function showToast(state: ToastState, ms: number) {
  toast.value = state;
  if (toastTimer) clearTimeout(toastTimer);
  toastTimer = setTimeout(slotFreed, ms);
}
function flashToast(msg: string) {
  showToast({ message: msg }, FLASH_TOAST_MS);
}
/** The slot's toast went (its time ran out, or it was clicked away). */
function slotFreed() {
  toastTimer = undefined;
  toast.value = null;
  const waiting = dragEndWaiting;
  dragEndWaiting = null;
  if (waiting) showToast({ message: waiting.message, source: 'drag-out' }, waiting.ms);
}
// The timer goes with the explorer: a sticky toast's is ten minutes.
onBeforeUnmount(() => {
  if (toastTimer) clearTimeout(toastTimer);
  toastTimer = undefined;
  dragEndWaiting = null;
});

/**
 * The catalog-coverage strip over a listing and over search results
 * (lib/catalogCoverage): what search, folder sizes and usage leave out, and
 * why. Not over a view that is not a storage's (Home, Recent, the trash) or a
 * dead link. A search typed at a storage's root spans every storage — the
 * server's own rule (handlers.Manager vfSearch) — so it names each one that is
 * not fully cataloged.
 */
const coverageShown = computed(() => {
  if (navView.value || trashActive.value || notFoundPath.value) return null;
  const searching = !!searchQuery.value;
  const atStorageRoot = stripAdapter(dirname.value).replace(/^\/+|\/+$/g, '') === '';
  return coverageNotice({
    map: coverageMap.value,
    adapter: adapter.value,
    searching,
    crossStorage: searching && atStorageRoot && Object.keys(coverageMap.value).length > 1,
    admin: callerAdmin.value,
  });
});

/**
 * "Catalog everything" (an administrator, a storage cataloged only on open):
 * the ordinary full sync of that storage, the one the admin panel's
 * "Sync now" starts. The storage's id is asked for at click time — the
 * listing carries names only, and nobody but an administrator needs the id.
 */
async function catalogAll(storage: string | undefined) {
  if (!storage || catalogBusy(storage)) return;
  catalogRuns.value = { ...catalogRuns.value, [storage]: 0 };
  const forget = () => {
    const { [storage]: _gone, ...rest } = catalogRuns.value;
    catalogRuns.value = rest;
  };
  let id: number;
  try {
    const base = connectionsBase(props.config);
    const rows = await api.jsonFetch<Array<{ id: number; name: string }>>(`${base}/api/admin/storages`);
    const row = Array.isArray(rows) ? rows.find((r) => r.name === storage) : undefined;
    if (!row) throw new Error('no such storage');
    const res = await api.jsonFetch<{ status?: string }>(`${base}/api/admin/storages/${row.id}/sync`, { method: 'POST' });
    id = row.id;
    catalogRuns.value = { ...catalogRuns.value, [storage]: id };
    // Said once the server has answered — never "started" over a refusal —
    // and "already running" when a scan held the storage before the press
    // (the server starts no second one and answers `status: "running"`).
    flashToast(res?.status === 'running' ? t('coverage.catalog_joined', { storage }) : t('coverage.catalog_started'));
  } catch (err) {
    forget();
    showToast({ message: failureText(err) }, ERROR_TOAST_MS);
    return;
  }
  /* ⚠ Followed to its end, through the one follower the admin panel's "Sync
   * now" uses too (lib/storageWatch: the storage list's `running` flag, one
   * read of the list for every storage followed). It used to flash "started"
   * and leave the banner and the button as they were for the hours a large
   * storage takes, with no word of the end. */
  const end = await catalogWatch().scan(id);
  forget();
  if (end === null) return;
  // The ends stay up as long as a failure (ERROR_TOAST_MS): each is the only
  // word about hours of work. Why a scan failed is the admin panel's to show
  // (the storage's sync runs) — the run's raw error is the server's English.
  if (end.status === 'ok') {
    flashToast(t('coverage.catalog_done', { storage }));
    await load();
  } else if (end.status === 'failed') {
    showToast({ message: t('coverage.catalog_failed', { storage }) }, ERROR_TOAST_MS);
  } else if (end.status === 'aborted') {
    showToast({ message: t('coverage.catalog_stopped', { storage }) }, ERROR_TOAST_MS);
  } else if (end.status === 'gone') {
    showToast({ message: t('coverage.catalog_gone', { storage }) }, ERROR_TOAST_MS);
  } else {
    showToast({ message: t('coverage.catalog_unfollowed', { storage }) }, ERROR_TOAST_MS);
  }
}
function undoToast(message: string, undo: () => Promise<UndoOutcome>) {
  showToast({ message, actionLabel: t('toast.undo'), action: undo, after: { kind: 'undo' } }, 8000);
}
/** A click on the toast: it goes, and a drag's last word waiting for the
 *  slot is said. */
function dismissToast() {
  if (toastTimer) clearTimeout(toastTimer);
  slotFreed();
}
async function runToastAction() {
  const shown = toast.value;
  const act = shown?.action;
  if (toastTimer) clearTimeout(toastTimer);
  toastTimer = undefined;
  toast.value = null;
  if (!shown || !act) return;
  const after = shown.after ?? { kind: 'undo' as const };
  // Said while it runs: undoing a large move or a restore takes a while, and
  // nothing was on screen until it ended. A plain action (a drag-out's Stop)
  // says its own words, and its "Stopping…" is not repainted by the drag's
  // progress still on its way (lib/toastSlot).
  const plain = after.kind === 'plain';
  const source: ToastSource | undefined = plain && shown.source ? 'drag-out-stopping' : undefined;
  showToast({ message: afterActionWords(after, 'running', undefined, t), source }, STICKY_TOAST_MS);
  try {
    const out = await act();
    // Not "Undone" about an undo that was only queued, or brought back part —
    // nor about anything that was not an undo.
    showToast({ message: afterActionWords(after, 'done', out, t), source }, FLASH_TOAST_MS);
    if (!plain) await load();
  } catch (err) {
    if (plain) showToast({ message: failureText(err) }, ERROR_TOAST_MS);
    else flashToast(t('toast.undo_failed'));
  }
}

// --------------------------------------------------------------------
// Data loading
// --------------------------------------------------------------------

// multiStorageRoot — when on, "/" is a virtual folder listing every
// configured storage as a clickable dir. Path semantics shift:
//
//   ""           → global root, list storages
//   "<storage>"  → that storage's root (api: `<storage>://`)
//   "<storage>/<rel>"  → deeper folder (api: `<storage>://<rel>`)
//
// `qualify()` is overridden inside this mode to translate the
// slash-separated user path into the wire `<adapter>://<rel>` form.
// #453 — the host's `multiStorageRoot` when it says; an explorer that finds
// its storages itself opens the drives root (lib/storageDiscovery drivesRoot).
const multiStorageRoot = computed(() => drivesRoot(props.config));

function splitVirtualPath(p: string): { adapter: string; rel: string } {
  const clean = p.replace(/^\/+|\/+$/g, '');
  if (!clean) return { adapter: '', rel: '' };
  const slash = clean.indexOf('/');
  if (slash === -1) return { adapter: clean, rel: '' };
  return { adapter: clean.slice(0, slash), rel: clean.slice(slash + 1) };
}

function virtualToWire(p: string): string {
  // Convert `s3-test/example` → `s3-test://example`. Pass-through
  // when the input already carries `://` (legacy callers).
  if (p.includes('://')) return p;
  const { adapter, rel } = splitVirtualPath(p);
  if (!adapter) return ''; // global root — no wire form
  return rel ? `${adapter}://${rel}` : `${adapter}://`;
}

function wireToVirtual(p: string): string {
  // Convert `s3-test://example` → `s3-test/example`.
  const idx = p.indexOf('://');
  if (idx === -1) return p.replace(/^\/+|\/+$/g, '');
  const adapter = p.slice(0, idx);
  const rel = p.slice(idx + 3).replace(/^\/+|\/+$/g, '');
  return rel ? `${adapter}/${rel}` : adapter;
}

/* #486 - the folder on screen came from this computer: the server did not
 * answer, and the host keeps folders here (`desktopSync.offline`). */
const offlineShown = ref(false);
const seenFolders = new SeenFolders();
const offlineResponses = new WeakSet<ManagerResponse>();
/** Folders the host says may be written into, by the listing they came with. */
const offlineWritables = new WeakSet<ManagerResponse>();
/** The folder on screen is this computer's, and may be changed here. */
const offlineWritable = ref(false);
/** After a change made here the folder is read from the disk again, without
 *  waiting for a server that was away a moment ago. */
let offlineFirst = false;

/** The folder from the server, or what this computer has of it when the server
 *  does not answer. ⚠ A listing for the screen, and nothing else: an upload,
 *  or anything that decides by what a folder IS, asks the server itself. */
async function listFolder(target: string): Promise<ManagerResponse> {
  if (offlineFirst) {
    const got = await offlineIndex(target).catch(() => null);
    if (got) return got;
  }
  try {
    return await api.index(target);
  } catch (err) {
    const ask = desktopSync.value?.offline;
    const dir = target.endsWith('://') ? target : target.replace(/\/+$/, '');
    // Refused, or gone: what was listed there before is not shown again.
    if ([401, 403, 404].includes((err as { status?: number }).status ?? 0)) seenFolders.forget(bareWire(dir));
    if (!ask || !serverIsAway(err)) throw err;
    // A host that fails here has nothing to show: the server's failure stands.
    const got = await ask(dir).catch(() => null);
    if (!got) throw err;
    if (got.kind === 'encrypted') throw new Error(t('offline.encrypted'));
    const seen = got.kind === 'here' && got.whole ? [] : seenFolders.rows(bareWire(dir));
    if (got.kind === 'not_here' && seen.length === 0) throw new Error(t('offline.not_here'));
    return offlineAnswer(dir, got, seen);
  }
}

function offlineAnswer(dir: string, got: OfflineListing, seen: FileNode[]): ManagerResponse {
  const resp = offlineResponse(dir, got.kind === 'here' ? got.items : [], seen);
  offlineResponses.add(resp);
  if (got.kind === 'here' && got.whole && got.can_write && desktopSync.value?.offlineDo) offlineWritables.add(resp);
  return resp;
}

/** A folder of this computer, nobody else asked. */
async function offlineIndex(target: string): Promise<ManagerResponse> {
  const dir = target.endsWith('://') ? target : target.replace(/\/+$/, '');
  const got = await desktopSync.value?.offline?.(dir);
  if (got?.kind !== 'here') throw new Error(t(got?.kind === 'encrypted' ? 'offline.encrypted' : 'offline.not_here'));
  return offlineAnswer(dir, got, []);
}
/** The folder chooser of "Move to…" while offline: it goes by the level. */
const offlineApi = {
  index: async (target: string): Promise<ManagerResponse> => {
    const resp = await offlineIndex(target);
    return offlineWritables.has(resp) ? { ...resp, read_only: false, perm: 'editor' } : resp;
  },
};

/** Opens a file while offline: with this computer's program for it. */
async function openOffline(n: FileNode): Promise<void> {
  const said = n.online_only ? 'not_here' : await (desktopSync.value?.openOffline?.(n.path) ?? Promise.resolve('not_here' as const)).catch(() => 'failed' as const);
  if (said === 'opened') return;
  flashToast(t(said === 'failed' ? 'offline.open_failed' : `offline.${said}`));
}

/* The host is told once the server is back (`desktopSync.online`): it may want
 * to mount this explorer anew, one that started without a server knows nothing
 * of the account. ⚠ Not in the middle of anything: a new mount ends what runs
 * here and closes what is open. */
let cameFromOffline = false;
let hostWait: ReturnType<typeof setTimeout> | undefined;
onBeforeUnmount(() => clearTimeout(hostWait));

function hostMustWait(): boolean {
  return (
    loading.value ||
    !!searchQuery.value ||
    // Home is a place to be mounted on; the other views are not.
    (!!navView.value && navView.value !== 'home') ||
    trashMode.value ||
    showPreview.value ||
    anyOverlayOpen.value ||
    showWaiting.value ||
    offlineBusy.value ||
    !!sendAsk.value ||
    // The desktop's own sync goes on whatever is mounted.
    opsCenter.active.value.some((o) => o.kind !== 'sync' && o.status === 'running') ||
    opsCenter.backlog.value.count > 0 ||
    !!topLayerElement(rootEl.value)
  );
}

function tellHostOnline(): void {
  if (!desktopSync.value?.online || hostWait) return;
  const go = (): void => {
    hostWait = undefined;
    // Gone again meanwhile: the next answer tells it.
    if (offlineShown.value) cameFromOffline = true;
    else if (hostMustWait()) hostWait = setTimeout(go, 1000);
    else {
      cameFromOffline = false;
      desktopSync.value?.online?.(navView.value === 'home' ? NAV_VIEW_DIRNAME.home : onStorageList.value ? '' : bareWire(dirname.value));
    }
  };
  hostWait = setTimeout(go, 0);
}

/** The server answered: what is on screen from here on is not this computer's
 *  list any more. A refusal is an answer too. */
function serverAnswered(ok: boolean): void {
  offlineShown.value = false;
  if (ok && cameFromOffline) tellHostOnline();
}

const offlineAsking = ref(false);
/** Asks the server again, for the banner's button and for a host that knows it
 *  is back. True when it answered. */
async function askServer(): Promise<boolean> {
  if (offlineAsking.value) return false;
  // It has answered, and the host is told as soon as nothing is in the way:
  // the folder under an upload is not read again for every question.
  if (hostWait && !offlineShown.value && !connectionDown.value) return true;
  offlineAsking.value = true;
  try {
    // The list of storages is drawn without asking anybody.
    const first = onStorageList.value ? configStorages.value[0]?.name : '';
    if (first) {
      await api.index(`${first}://`).catch((err) => {
        if (serverIsAway(err)) throw err;
      });
    }
    await load();
    if (offlineShown.value || connectionDown.value) return false;
    tellHostOnline();
    return true;
  } catch {
    return false; // the banner stays, and says it
  } finally {
    offlineAsking.value = false;
  }
}

/** Said above the rows: these are this computer's. On the list of storages
 *  nothing is asked of the server, so the shared notice says it is away. */
const onStorageList = computed(() => multiStorageRoot.value && !navView.value && !trashActive.value && !String(currentPath.value ?? '').replace(/^\/+|\/+$/g, ''));
const offlineBanner = computed(() => !!desktopSync.value?.offline && !navView.value && (offlineShown.value || (onStorageList.value && connectionDown.value)));

/** The menu while offline: what this computer can do by itself. */
function offlineActions(sel: FileNode[]): ContextAction[] {
  const w = offlineShown.value && offlineWritable.value;
  if (sel.length === 0) return w ? [{ key: 'new-folder', label: t('toolbar.new_folder') }] : [];
  const one = sel.length === 1 ? sel[0]! : null;
  return [
    { key: 'open', label: t('ctx.open'), hidden: !one },
    { key: 'keep-reveal', label: t('ctx.keep_reveal'), hidden: !one || one.online_only === true || !['kept', 'inherited'].includes(keepStateOf(keepRemoteOf(one))) },
    { key: 'rename', label: t('ctx.rename'), hidden: !one || !w },
    { key: 'move-to', label: t('ctx.move_to'), hidden: !w },
    { key: 'delete', label: t('ctx.delete'), danger: true, hidden: !w },
  ];
}

/* What is changed here without the server: the engine does it on the disk and
 * tells the server when it is back (useOfflineWork). */
const offlineBusy = ref(false);
const showWaiting = ref(false);
const offlineBannerText = computed(() =>
  t(!offlineWork.possible.value ? 'offline.banner' : offlineWork.pending.value.paused ? 'offline.banner_paused' : 'offline.banner_work'),
);

/** A key or a drop asks for a change here: false, said, where there is none. */
function offlineMayChange(): boolean {
  if (offlineWritable.value) return true;
  flashToast(t(desktopSync.value?.offlineDo ? refusalKey('read_only') : refusalKey('needs_server')));
  return false;
}

/** The changes one after another, up to the first that is refused; then the
 *  folder as it is now. Answers the refusal's sentence, '' when all are done. */
async function offlineChanges(ops: Array<{ op: OfflineOp; file?: File }>): Promise<string> {
  offlineBusy.value = true;
  let no = '';
  try {
    for (const { op, file } of ops) {
      const code = await offlineWork.run(op, file);
      if (!code) continue;
      no = t(refusalKey(code), { name: 'path' in op ? wireBasename(op.path) : '' });
      break;
    }
    offlineFirst = true;
    await load();
  } finally {
    offlineFirst = false;
    offlineBusy.value = false;
  }
  if (!no) flashToast(t('offline.kept_here'));
  return no;
}

/** Files or whole folders of this computer, copied into the folder on screen. */
async function offlineAdd(files: File[], target: string): Promise<void> {
  if (files.length === 0 || !offlineMayChange()) return;
  // Out of an encrypted folder into one that is not: asked as for an upload.
  try {
    if ((await props.config.confirmUpload?.(files)) === false) return;
  } catch (err) {
    return reportHookFailure('upload')(err);
  }
  const no = await offlineChanges(files.map((file) => ({ op: { op: 'add', path: wireJoin(target, file.name) }, file })));
  if (no) showToast({ message: no }, ERROR_TOAST_MS);
}

async function offlineMove(list: string[], targetWire: string, intent: TransferIntent): Promise<TransferOutcome> {
  const no = intent === 'copy'
    ? t(refusalKey('needs_server'))
    : await offlineChanges(list.map((p) => ({ op: { op: 'move', path: p, to: wireJoin(targetWire, wireBasename(p)) } })));
  if (!no) return 'done';
  showToast({ message: no }, ERROR_TOAST_MS);
  return 'refused';
}

async function dismissWaiting(item?: OfflineWaiting): Promise<void> {
  const pairs = item ? [item.pair] : [...new Set(offlineWork.pending.value.items.filter((i) => i.seq).map((i) => i.pair))];
  for (const pair of pairs) await offlineWork.run({ op: 'dismiss', pair, ...(item?.seq ? { seq: item.seq } : {}) });
}

function virtualStorageRows(): FileNode[] {
  // Synthesize a FileNode for every configured storage. Used as the
  // "/" listing in multi-storage mode.
  const list = configStorages.value;
  return list.map((s) => ({
    type: 'dir',
    path: s.name, // virtual path (no adapter prefix)
    basename: s.label || s.name,
    extension: '',
    storage: s.name,
    visibility: 'private',
    file_size: 0,
    mime_type: 'inode/storage',
    extra_metadata: { driver: s.driver, readOnly: s.readOnly },
  } as unknown as FileNode));
}

// Flip dot-file visibility. Both panes filter at load time rather than in a
// computed, so the listings are re-fetched instead of re-filtered — that keeps
// selection and the operations that read `files` working on exactly what is
// on screen.
function toggleHiddenFiles() {
  setShowHiddenFiles(!showHiddenFiles.value);
  void load();
  void splitPaneRef.value?.reload();
}

/**
 * gorunum:v2-topbar — what the Refresh control actually means.
 *
 * ⚠ ONE function behind BOTH doors (the header's button and the palette's
 * `refresh` command). They used to be two separate `() => load()` arrow
 * functions in the template, which is how one of them would have quietly kept
 * reloading only half of what the other does.
 *
 * The listing is ours; the storage list is the host's (`config.storages`), so
 * the host is told and re-answers it in its own time. Nothing here waits on
 * that: the folder is on screen again either way.
 *
 * surucu:d1 — the storage line is read again too: the person's usage and the
 * drives' sizes both move, and a host that sends no sizes (the desktop app)
 * would otherwise keep the figure the panel mounted with.
 */
function refreshAll() {
  /* #453 — an explorer that found its storages itself asks again, and the
     listing follows the answer, so a drive created meanwhile is on the drives
     root and in the panel; the list on screen stays until then. */
  if (discoversHere.value) void discovery.refresh().catch(() => null).finally(() => void load());
  else void load();
  void loadQuota();
  emit('refresh');
}

/**
 * Load a folder (or a view's sentinel) and resolve when the explorer shows the
 * newest listing asked for - this one, or one that overtook it on its way
 * (lib/listingTickets `follow`). A caller that awaits this and then reads the
 * rows or the address reads what is on screen.
 */
function load(path?: string, options: LoadOptions = {}): Promise<void> {
  return tickets.follow(() => loadListing(path, options));
}

async function loadListing(path?: string, options: LoadOptions = {}) {
  // Whatever an earlier search said about ITS answer, this listing has not
  // answered yet (the "more results than shown" strip reads this).
  searchTruncated.value = false;
  const { ticket, want } = tickets.begin(path, currentPath.value ?? '');
  // wiring:e2 policy — who may encrypt where, and the per-folder permissions,
  // are not forgotten here any more (#196): they stay the menu's answers and
  // this listing's rows are asked again once it is in (prefetchMenuAnswers)
  // where they are stale. The live socket says when they went stale (an
  // approval granted meanwhile, a grant, a role); without one nothing would,
  // so every read starts a new era - the old "asked again at every read",
  // without a menu that waits for it.
  if (!realtime.connected.value) menuAnswers.stale();
  /* === etiket:t1 — a sentinel is a VIEW, not a folder ===================
   * A restored tab, a reload on `#.trash` / `#.starred` / `#.tag~invoices`,
   * or the breadcrumb crumb for the view you are standing in all arrive here
   * as a plain path. Without this they went to the backend as a FOLDER NAME
   * and came back 404, so a view that exists and is merely empty greeted the
   * user with "Folder not found — this folder does not exist, was moved, or
   * you do not have access to it" (measured on `#.trash` and `#.starred`,
   * v0.30.1). The trash is not missing; it is empty, and it has a state that
   * says so.
   *
   * ⚠ Through `virtualViewOf` → the ONE map in lib/listing.ts, never a second
   * list of names here: two copies of that mapping are what printed `.shared`
   * in the tab strip two days ago, and the tag view adds a dynamic third kind.
   *
   * ⚠ Only a sentinel this build KNOWS is intercepted. Anything else keeps
   * going — a user may genuinely own a folder called `.config`, and with
   * hidden files shown they can open it.
   *
   * ⚠ And only when the view is actually REACHABLE here. Under `rootPath` the
   * panel is off on purpose (the views span storages and would list files
   * outside the folder the embed was confined to), so a stale hash from
   * another deployment must not smuggle them in: it falls back to the root —
   * which the floor clamp below then turns into the confined folder.
   *
   * ⚠ No recursion: neither loader calls load(), and the fallback passes '',
   * which is not a sentinel.
   */
  const asView = virtualViewOf(want);
  if (asView) {
    /* #453 — a view's rows are named by their storages (read-only flags,
       the drives' names): found first when the explorer finds them itself.
       A failure here is not the view's: it lists without them. */
    if (discoversHere.value && !discovery.list.value) {
      await discovery.ensure().catch(() => null);
      if (!isNewestLoad(ticket)) return;
    }
    const reachable =
      asView.kind === 'trash' ? props.config.trashVisible !== false : sideNavEnabled.value;
    if (!reachable) {
      // Move it to the root explicitly: if the fallback lands on the path we
      // are already on, watch(currentPath) never fires and the dead hash would
      // survive to the next reload (the same trap leaveNotFound documents).
      writePersistedPath('', 'replace');
      return await load('', { ...options, history: 'replace' });
    }
    if (asView.kind === 'search') savedFolders.activeId.value = savedSearchId(want.replace(/^[/]+|[/]+$/g, ''));
    if (asView.kind === 'tag') await loadTagView(asView.tag, asView.tagKind, options);
    else await loadNavView(asView.kind, options);
    return;
  }
  /* A different folder is a different listing, and a selection belongs to the
   * listing it was made in.
   *
   * ⚠⚠ Measured 2026-09-14 (v0.41.0 screenshot pass): double-clicking into an
   * encrypted folder left "1 selected" — cut, copy, DELETE — hanging over its
   * lock screen, and those actions were aimed at the folder the person was now
   * standing INSIDE. Two stale things carried it: the selection itself, and
   * `displayOrder`, the rows the view last drew. The lock screen (like the
   * not-found state) draws no view, so nothing replaced the parent's rows, and
   * `selection.nodes` kept resolving the double-clicked folder against them.
   * A plain folder hid the bug only because its own view re-published its rows
   * and the stale path stopped resolving — the selection was still there, and
   * stepping back up brought it back to life.
   *
   * ⚠ Only when the FOLDER changes. A reload of the same folder (a realtime
   * refresh, a mutation's re-render, a search rebased onto it) keeps what the
   * person picked. Same rule the split pane applies in `onPaneNavigate`. */
  const leaving = String(currentPath.value ?? '').replace(/^\/+|\/+$/g, '');
  const arriveAt = (to: string) => {
    if (String(to ?? '').replace(/^\/+|\/+$/g, '') === leaving) return;
    selection.clear();
    displayOrder.value = [];
  };
  loading.value = true;
  // Any normal navigation exits trash mode (the trash view is entered only
  // by opening the virtual `.trash` row, which calls loadTrash()).
  trashMode.value = false;
  /* gezinti:g1 — and every other virtual view, for the same reason: without
     this the mode sticks and the breadcrumb keeps saying "Starred" over a
     folder listing. */
  navView.value = '';
  navTag.value = '';
  navTagKind.value = '';
  let requested = want;
  tickets.going(want);
  try {
    notFoundPath.value = '';
    loadError.value = '';
    /* #453 — given no storages, the explorer asks the manager root which ones
       this caller may see before the first folder (lib/storageDiscovery).
       Awaited here, inside this try, so a server that cannot be reached is
       this listing's error with its Retry, never an empty drives root that
       reads as a dead connection. */
    if (discoversHere.value) {
      const found = await discovery.ensure();
      if (!isNewestLoad(ticket)) return;
      // A host that turned the drives root off still names no storage: the
      // first one the server lists is the one to open, not `brf`.
      if (!multiStorageRoot.value && adapter.value === 'brf' && found.length && !found.some((st) => st.name === 'brf')) {
        adapter.value = found[0].name;
      }
    }
    // Clamp to the confined floor: an empty/above-floor request (incl. a stale
    // persisted path or the drives root) snaps back to rootPath. This both
    // suppresses the multi-storage drives list and blocks up-navigation.
    if (rootFloor) {
      const p = String(requested).replace(/^\/+|\/+$/g, '');
      if (!p || !(p === rootFloor || p.startsWith(rootFloor + '/'))) requested = rootFloor;
    }

    // Multi-storage virtual root — synthesize a list of storages
    // instead of calling the backend.
    if (multiStorageRoot.value && !virtualToWire(requested)) {
      // One visible storage → skip the one-row list and open it. Recursion is
      // bounded: the recursive call carries a non-empty path, so
      // virtualToWire() resolves and this branch is not re-entered.
      if (soleStorageName.value) return await load(soleStorageName.value, options);
      arriveAt('');
      commitCurrentPath('', options.history);
      adapter.value = '';
      dirname.value = '';
      e2eRoot.value = ''; /* wiring:e2 — no lock screen at the virtual root */
      files.value = virtualStorageRows();
      return;
    }

    const target = multiStorageRoot.value
      ? virtualToWire(requested)
      : qualify(requested);

    /* wiring:e2 vault — inside an open vault the listing is its index, read
       in this tab (a search too: the index, by name). A folder below a vault
       that is not open here is its vault folder, where the lock screen is:
       the server never hears of a path below a vault. */
    const vaultRoot = vault.rootOf(target);
    if (vaultRoot) {
      const tgt = String(target).replace(/\/+$/, '');
      if (vault.isOpen(vaultRoot)) {
        const here = vault.rows(tgt) ? tgt : vaultRoot;
        const rowsHere = searchQuery.value ? vault.search(here, searchQuery.value) : vault.rows(here);
        if (!isNewestLoad(ticket)) return;
        vault.touch(here);
        searchTruncated.value = false;
        adapter.value = here.slice(0, here.indexOf('://'));
        dirname.value = here;
        dirPerm.value = vault.permOf(vaultRoot) || '';
        searchedPerm.value = '';
        dirReadOnly.value = !!vault.strips[vaultRoot]?.readOnly;
        offlineShown.value = false;
        e2eRoot.value = vaultRoot;
        const arrivedVault = paneToUser(here);
        arriveAt(arrivedVault);
        files.value = filterListing(rowsHere ?? []);
        commitCurrentPath(arrivedVault, options.history);
        return;
      }
      if (tgt !== vaultRoot) return await load(paneToUser(vaultRoot), options);
    }
    /* /wiring:e2 vault */

    /* gorunum:v1-advsearch — a content-scoped search cannot come from the
       manager's search action (it hardcodes `search.ScopeName`), so it is
       fetched from /api/files/search and projected onto the listing shape
       here. Everything downstream — the views, the selection, the inspector —
       sees ordinary rows, which is the point: one results surface. */
    const advContent = !!searchQuery.value && advScope.value !== 'name';
    const adv = advContent ? await advFetchRows(advScope.value, searchQuery.value, target) : null;
    let ranLocally = false;
    const resp: ManagerResponse = adv
      ? {
          adapter: adapter.value,
          storages: configStorages.value.map((s) => s.name),
          dirname: dirname.value,
          read_only: false,
          files: adv.rows,
          truncated: adv.truncated,
        }
      : searchQuery.value
        ? await (async () => {
            const local = await e2eSearchInside(target, searchQuery.value);
            ranLocally = !!local;
            return local ?? (await api.search(target, searchQuery.value, searchNarrow()));
          })()
        : await listFolder(target);
    /* wiring:e2 vault — the server says this folder is in a vault that is not
       open in this tab (one this browser may never have opened): a folder
       below it is its vault folder, where the lock screen is, and the vault
       folder's own listing is its layout on the storage (`v/`), not rows. */
    if (!adv && !searchQuery.value && typeof resp.e2e_vault_root === 'string' && resp.e2e_vault_root) {
      const vr = resp.e2e_vault_root.replace(/\/+$/, '');
      if (String(resp.dirname ?? '').replace(/\/+$/, '') !== vr) {
        if (!isNewestLoad(ticket)) return;
        return await load(paneToUser(vr), options);
      }
      resp.files = [];
    }
    /* wiring:e2 names — stored names become plaintext here, BEFORE the hidden
       -file filter, which judges the plaintext (`.gitignore` is a dotfile,
       its ciphertext is not). Content-only folders come back untouched.
       ⚠ Before ANY of the listing's state is committed below, and with the
       root read from the response, not from `e2eRoot`: everything after this
       await is assigned in one synchronous run. Awaiting between `e2eRoot`
       and `currentPath` opened a gap in which an upload read the NEW
       folder's key and the OLD folder's path — a file encrypted for one
       folder sent to another. e2e/shots/e2e-recovery.mjs, which uploads 1.2 s
       after opening a folder, once found nothing in the folder it had opened. */
    resp.files = await e2eNames.decorate(resp.files, {
      root: typeof resp.e2e_root === 'string' && resp.e2e_root ? resp.e2e_root : null,
    });
    // A newer load was asked for while this one was out: its answer is the
    // one to show, and this one touches nothing (the ticket note above).
    if (!isNewestLoad(ticket)) return;
    offlineWritable.value = offlineWritables.has(resp);
    if (offlineResponses.has(resp)) {
      offlineShown.value = true;
      cameFromOffline = true;
    } else {
      serverAnswered(!ranLocally);
      if (!searchQuery.value && !resp.e2e_root && !resp.e2e_vault_root && resp.e2e_unknown !== true) seenFolders.keep(bareWire(String(resp.dirname ?? '')), resp.files);
    }
    /* #103 - every row takes the folder's level now, with the rows, rather
       than reading `dirPerm` whenever it is clicked: by then the explorer
       may be showing (or loading) something else (lib/rowLevel). */
    resp.files = withListingLevel(resp.files, resp.perm);
    // A search that matched more than it returned says so (banner strip). The
    // server's `truncated` is the answer; an older server that does not send
    // it leaves the full-page guess the advanced search count always made.
    searchTruncated.value =
      !!searchQuery.value && advSearchTruncated(resp.files.length, MANAGER_SEARCH_PAGE, resp.truncated);
    searchRanLocally.value = !!searchQuery.value && (adv ? adv.local : ranLocally);
    if (Array.isArray(resp.storage_info)) {
      coverageMap.value = coverageByStorage(resp.storage_info);
      rootLevels.value = rootLevelsOf(resp.storage_info); /* #117 */
    }
    offlineWork.refresh();
    adapter.value = resp.adapter;
    dirname.value = resp.dirname;
    dirPerm.value = (resp.perm as string) || '';
    dirReadOnly.value = resp.read_only === true;
    {
      const dir = bareWire(String(resp.dirname ?? ''));
      if (!searchQuery.value) listedFolder = { dir, perm: dirPerm.value, readOnly: dirReadOnly.value };
      const known = searchQuery.value && listedFolder?.dir === dir ? listedFolder : null;
      searchedPerm.value = searchQuery.value ? (known?.perm ?? null) : '';
      // The answers put together here (contents, an encrypted folder) say false.
      if (known?.readOnly) dirReadOnly.value = true;
    }
    /* wiring:e2 — backend tells us when this dir sits inside an encrypted
       subtree; '' resets on every plain folder. Drives the lock screen. */
    e2eRoot.value = typeof resp.e2e_root === 'string' ? resp.e2e_root : '';
    folderKindKnown = !searchQuery.value && resp.e2e_unknown !== true;
    if (folderKindKnown) seenEncrypted.listed(String(resp.dirname ?? ''), resp.e2e_vault_root || resp.e2e_root || null);
    /* wiring:e2 vault — a folder remembered as a vault that is not an
       encrypted root any more (removed, replaced) is forgotten. */
    {
      const listedDir = String(resp.dirname ?? '').replace(/\/+$/, '');
      const listedRoot = typeof resp.e2e_root === 'string' ? resp.e2e_root.replace(/\/+$/, '') : '';
      if (vault.rootOf(listedDir) === listedDir && listedRoot !== listedDir) vault.forget(listedDir);
    }
    /* /wiring:e2 */
    // currentPath is the user-facing form: `s3-test/example` in
    // multi-storage mode, the bare relative path otherwise.
    const arrived = multiStorageRoot.value ? wireToVirtual(resp.dirname) : stripAdapter(resp.dirname);
    arriveAt(arrived);
    files.value = filterListing(resp.files);
    // Inject virtual `.trash` entry at root only — shared helper so the
    // split-view secondary pane shows the exact same row (no row-offset).
    // ⚠ …and NOT into a search result. The search response's `dirname` is the
    // scope it searched, so it is the storage root exactly as an `index` of
    // that folder would be; only this call site knows which of the two it just
    // asked for.
    if (
      injectTrashRow(files.value, resp.adapter, resp.dirname, props.config.trashVisible !== false && !offlineShown.value, {
        isSearchResult: !!searchQuery.value,
        navOffersTrash: navOffersTrash.value,
      })
    ) {
      void hydrateTrashRowShared(files.value, resp.adapter, api);
    }
    commitCurrentPath(arrived, options.history);
    // #196 - this folder's menu answers, before any menu is opened on it.
    prefetchMenuAnswers();
  } catch (err) {
    // A failure of a superseded load is not the person's folder failing.
    if (!isNewestLoad(ticket)) return;
    const e = err instanceof Error ? err.message : String(err);
    const status = (err as { status?: number }).status;
    if (status !== undefined && !serverIsAway(err)) serverAnswered(false);
    if (status === 404 || status === 403) {
      // Dead deep link (deleted folder, phantom path or RBAC-hidden dir):
      // show the dedicated not-found state instead of a toast over a stale
      // listing that reads as "this folder is empty".
      notFoundPath.value = String(requested);
      arriveAt(String(requested));
      e2eRoot.value = ''; /* wiring:e2 — no lock screen left over on a dead link */
      // ⚠ `currentPath` is still the folder before it, which may be an
      // encrypted one: nothing on screen says what kind it is (#555).
      folderKindKnown = false;
      // The only storage's own root is asked for as '': said by its name, or
      // the screen would call the folder before it empty.
      if (!notFoundPath.value) notFoundPath.value = adapter.value || '/';
      files.value = [];
      emit('error', { message: e, context: { path } });
      return;
    }
    // Real failure (network, 5xx). Never swallowed: the error still emits, and
    // it surfaces either as the retryable error state (nothing else on screen)
    // or as the classic toast over the still-visible previous listing.
    loadError.value = e;
    loadErrorPath = typeof requested === 'string' ? requested : undefined;
    emit('error', { message: e, context: { path } });
    if (files.value.length > 0) flashToast(e);
  } finally {
    // Only the newest load ends the loading state: an older one finishing
    // while a newer is out says nothing about the screen.
    if (isNewestLoad(ticket)) loading.value = false;
    tickets.end(ticket);
  }
}

function stripAdapter(p: string): string {
  const idx = p.indexOf('://');
  return idx === -1 ? p : p.slice(idx + 3);
}

// "Go to root" escape hatch on the not-found state. load('') clamps to the
// confined rootFloor on embeds, so this is safe everywhere.
function leaveNotFound() {
  notFoundPath.value = '';
  // Cold-load on a dead deep link: currentPath is still '' (the 404 never
  // committed it), so navigating to root doesn't change it and the
  // watch(currentPath) persistence never fires — the dead hash would
  // survive and a reload would land on the 404 again. Move it to the root
  // explicitly; if load('') clamps to a confined floor path, the watch fires
  // with the new path and rewrites the hash correctly anyway.
  writePersistedPath('', 'replace');
  void load('', { history: 'replace' });
}

// (hydrateTrashRow moved to lib/listing.ts — shared with SecondaryPane.)

// loadTrash — show the backend trash (soft-deleted nodes) as a flat listing.
// Entered by opening the virtual `.trash` row. Each row keeps its node `id`
// so restore can target it. Permanent delete is admin-only / auto-purge, so
// the only mutation offered here is Restore.
/* === tablo:t1 — the trash banner ======================================
 *
 * The reference build draws, above the listing: what the trash IS, and the one
 * irreversible action. We had neither — and the second half is a real
 * regression rather than a missing decoration, because the only "Empty trash"
 * in the whole repo is on the admin page `web/src/views/Trash.vue`, reached
 * from the admin panel's own sidebar. An end user, who never sees the admin
 * panel, had no way to empty their own trash at all.
 *
 * ⚠⚠ RETENTION IS A CLAIM, NOT A DECORATION. The reference says "30 days";
 * ours must say what THIS deployment actually does, and `trash.retention_days`
 * is a setting an operator changes. A banner stating the wrong number is worse
 * than no banner, because people act on it — they leave something in the
 * trash believing they have a month. So the number is asked for, and when the
 * answer does not come the wording drops the period instead of guessing one.
 *
 * ⚠⚠ ONE PROBE ANSWERS BOTH QUESTIONS. `GET /api/admin/protection` carries
 * the real retention and is refused to anyone who is not an operator — and
 * `POST /api/admin/trash/empty` is gated on exactly the same thing. So its
 * status code tells us the number AND whether this caller may empty anything,
 * without a UI-side role check. That matters here: this file's own rule is
 * that the BACKEND decides what a caller may see (see the note on
 * `connections` in ExplorerConfig), and a client-side `role === "admin"` would
 * be us guessing at an answer the server is willing to give.
 */
const trashRetentionDays = ref<number | null>(null);
/** True only when the server has confirmed this caller may purge. */
const trashCanEmpty = ref(false);
const trashEmptying = ref(false);
const showTrashConfirm = ref(false);
/** The purge being followed, while the server reports it as running. */
const trashEmptyRun = ref<TrashEmptyStatus | null>(null);
/* Set when the explorer is taken down: it stops the following — the purge
 * is the server's and carries on. */
let trashEmptyUnwatched = false;
onBeforeUnmount(() => {
  trashEmptyUnwatched = true;
  catalogWatcher?.stop();
});

/* ⚠ What is known stays until the answer replaces it. The probe used to set
 * both back to "not allowed" first, so "Delete permanently" left every menu
 * for the length of each probe — and #69 probed once per purge job that
 * ended. */
async function probeTrashPolicy() {
  try {
    const res = await fetch(`${props.config.apiBase ?? ''}/api/admin/protection`, {
      headers: await buildAuthHeaders(),
      credentials: api.credentialsMode(),
    });
    /* ⚠ A 403 is the ANSWER "you are not an operator", not a failure: it is
     * the ordinary case for every end user, and it must not reach the error
     * emitter or the toast. */
    if (!res.ok) {
      trashRetentionDays.value = null;
      trashCanEmpty.value = false;
      return;
    }
    const body = (await res.json()) as {
      trash_retention_days?: unknown;
      recovery_days?: unknown;
    };
    const d = body?.trash_retention_days;
    // The protection period keeps the trash at least that long.
    const period = typeof body?.recovery_days === 'number' ? body.recovery_days : 0;
    trashRetentionDays.value = typeof d === 'number' && d > 0 ? Math.max(d, period) : null;
    trashCanEmpty.value = true;
  } catch {
    /* offline / CORS — nothing is claimed that was not verified: a first
     * probe leaves both at "not allowed", a later one keeps the last answer */
  }
}

/** What the banner promises. Named the number, or explicitly not. */
const trashBannerText = computed(() =>
  trashRetentionDays.value !== null
    ? t('trash.retention', { days: trashRetentionDays.value })
    : t('trash.retention_unknown'),
);

/* ⚠⚠ What "Empty trash" deletes is counted by the SERVER (finding D1, 0.54).
 * The confirmation said "This permanently deletes 50 items (2 MB)" — the rows
 * this view had loaded, the first page of the listing — and the purge took
 * every entry the caller reaches: other people's deletes and the desktop
 * app's swept working copies too, 61,844 items on one install. The dialog now
 * asks the purge's own dry run (GET /api/admin/trash/empty/preview) and shows
 * its sentence; the button waits for it. */
const trashPreview = ref<TrashEmptyPreview | null>(null);
const trashPreviewError = ref('');
let trashPreviewAsk = 0;

async function openTrashConfirm() {
  trashPreview.value = null;
  trashPreviewError.value = '';
  showTrashConfirm.value = true;
  const ask = ++trashPreviewAsk;
  try {
    const preview = await api.trashEmptyPreview();
    if (ask === trashPreviewAsk) trashPreview.value = preview;
  } catch (err) {
    if (ask === trashPreviewAsk) trashPreviewError.value = serverWords(err, locale.value);
  }
}

/** Where a followed purge stands — the server's own sentence
 *  ("Emptying the trash… 120 of 61,844"). */
const trashEmptyProgress = computed(() => {
  const run = trashEmptyRun.value;
  return run?.running ? run.summary ?? '' : '';
});

/* ⚠⚠ A 2xx is not "emptied" any more. The endpoint used to purge inside the
 * request, so a large trash never answered — nginx's 504 at sixty seconds
 * became a toast reading "504". It now answers within seconds: the final
 * counts, or 202 while the purge goes on in the background, which
 * lib/trashEmpty follows on GET until the run ends. How it ended is the
 * server's sentence (`summary`, finding A4): never a status code, never "see
 * the server log". */
async function emptyTrash() {
  showTrashConfirm.value = false;
  if (!trashCanEmpty.value || trashEmptying.value) return;
  const url = api.endpoints.trashEmpty;
  if (!url) return;
  trashEmptying.value = true;
  try {
    const end = await emptyTrashAndFollow({
      start: async () =>
        fetch(api.withScreenLang(url), {
          method: 'POST',
          headers: await buildAuthHeaders(),
          credentials: api.credentialsMode(),
        }),
      status: async () =>
        fetch(api.withScreenLang(url), { headers: await buildAuthHeaders(), credentials: api.credentialsMode() }),
      locale: locale.value,
      /* The run is an ops row: it goes into the operations centre (progress,
       * Cancel) the moment the server names it — a run done within the wait
       * as well, like any other operation the person started. */
      onStart: (run) => {
        if (!run.op_id) return;
        pendingOps.register({
          id: run.op_id,
          kind: 'trash-empty',
          status: run.running ? (run.queued ? 'pending' : 'running') : run.cancelled ? 'cancelled' : 'ok',
          total: run.total ?? 0,
          done: run.scanned ?? 0,
        });
      },
      onProgress: (run) => {
        trashEmptyRun.value = run;
      },
      onBusy: (said) => {
        if (said) flashToast(said);
      },
      stopped: () => trashEmptyUnwatched,
    });
    if (end === null) return;
    /* Only the view that is still showing the trash is redrawn: somebody who
     * went on to a folder while it ran is not pulled back into the trash. */
    if (trashMode.value) await loadTrash();
    /* `{running: false}` with no start is a run the server no longer knows —
     * it restarted under it. The listing just reloaded says what is left, and
     * nothing is claimed about the rest. */
    if (!end.started_at || !end.summary) return;
    showToast({ message: end.summary }, end.error || end.failed ? ERROR_TOAST_MS : FLASH_TOAST_MS);
  } catch (err) {
    if (err instanceof TrashEmptyBusy) {
      flashToast(err.message);
      return;
    }
    const msg = serverWords(err, locale.value);
    emit('error', { message: (err as Error)?.message ?? String(err), context: { op: 'trash:empty' } });
    flashToast(msg);
  } finally {
    trashEmptyRun.value = null;
    trashEmptying.value = false;
  }
}

/* ⚠⚠ The Trash view is paged (finding D1, 0.54). It read the listing once,
 * with no limit — the server's default page of 50 — and ignored the `total`
 * beside it: entries older than the newest 50 could not be seen or restored,
 * and sorting by name hid that the list was cut. A page of TRASH_PAGE now,
 * the server's count and size above it (`summary`), and "Show more" reads the
 * next page until every entry is on screen. */
const TRASH_PAGE = 200;
/** The server's count of every entry the caller may see in the trash. */
const trashTotal = ref(0);
/** Entries read so far (the pages on screen). */
const trashLoaded = ref(0);
/** The server's sentence for the whole trash ("61,844 items in the trash,
 *  12.3 GB in all"). */
const trashSummary = ref('');
const trashMoreBusy = ref(false);
const trashShownText = computed(() => {
  const nf = new Intl.NumberFormat(localeTag(locale.value));
  return t('trash.shown_of', { shown: nf.format(trashLoaded.value), total: nf.format(trashTotal.value) });
});

/** Trash entries as explorer rows (lib/trashRows): each keeps its node `id`
 *  so restore and purge can target it, and is known by it (`row_key`). */
function trashRowsOf(entries: TrashEntry[]): FileNode[] {
  return trashRowsFrom(entries, trashPurging.value);
}

async function loadTrash(options: LoadOptions = {}) {
  const ticket = tickets.view();
  /* A reload of the trash on screen (a realtime refresh, Refresh, the end of
   * an action) keeps what the person picked, as a folder's reload does
   * (loadListing); only arriving in the trash starts with nothing picked.
   * ⚠ It cleared the selection on every load: a refresh that landed between
   * the right-click and the confirmation left "Delete permanently" nothing to
   * delete, and the dialog closed having sent no request (WebKit, GitHub full
   * matrix 37661356185 and 37702037032, e2e 163; task #199). A row that left
   * the trash drops out of `selection.nodes` by itself. */
  const reloading = trashMode.value;
  offlineShown.value = false;
  loading.value = true;
  trashOrigin.value = adapter.value || '';
  trashMode.value = true;
  e2eRoot.value = ''; /* wiring:e2 — the trash view is outside the encrypted context */
  if (!reloading) selection.clear();
  // ⚠⚠ The address moves with the mode, not when the rows arrive: a refresh
  // re-reads `currentPath`, and one that landed in the gap put the folder being
  // left back on screen under a panel row that said Trash (loadNavView's note).
  dirname.value = '.trash';
  commitCurrentPath('.trash', options.history);
  try {
    const page = await api.listTrash(undefined, { limit: TRASH_PAGE });
    /* wiring:e2 names — a trashed item keeps its stored name; decrypt it the
       way its folder would, and keep the long-name sidecars out of sight. */
    const shown = await e2eNames.decorate(trashRowsOf(page.entries));
    if (!isNewestLoad(ticket)) return;
    files.value = shown;
    trashLoaded.value = page.entries.length;
    trashTotal.value = page.total;
    trashSummary.value = page.summary ?? '';
  } catch (err) {
    if (!isNewestLoad(ticket)) return;
    const msg = err instanceof Error ? err.message : String(err);
    emit('error', { message: msg, context: { op: 'trash-list' } });
    flashToast(msg);
  } finally {
    if (isNewestLoad(ticket)) loading.value = false;
  }
}

/** The next page of the trash, appended under the ones on screen. A reload
 *  of the trash (or leaving it) meanwhile drops the answer. */
async function loadMoreTrash() {
  if (trashMoreBusy.value || trashLoaded.value >= trashTotal.value) return;
  const at = trashLoaded.value;
  trashMoreBusy.value = true;
  try {
    const page = await api.listTrash(undefined, { limit: TRASH_PAGE, offset: at });
    const shown = await e2eNames.decorate(trashRowsOf(page.entries));
    if (!trashMode.value || trashLoaded.value !== at) return;
    files.value = [...files.value, ...shown];
    trashLoaded.value = at + page.entries.length;
    trashTotal.value = page.total;
    trashSummary.value = page.summary ?? '';
  } catch (err) {
    showToast({ message: failureText(err) }, ERROR_TOAST_MS);
  } finally {
    trashMoreBusy.value = false;
  }
}

/**
 * qualify — return `<adapter>://<rel>` for backend calls.
 *
 * The backend's manager handler picks a storage by parsing the
 * adapter prefix. Without one it falls back to `storages[0]`,
 * which 404s on every non-default storage (S3/SFTP/WebDAV in a
 * multi-storage install). All API callers (rename/move/delete/
 * upload/preview/download/share/copy) must use a qualified path.
 *
 * In multi-storage mode `currentPath` is `<storage>/<rel>` (no
 * `://`), so qualify forwards through `virtualToWire` which
 * splits the first segment off as the adapter. In single-storage
 * mode the legacy bare-relative path is glued onto `adapter.value`.
 *
 * `stripAdapter()` stays for cosmetic display logic only
 * (breadcrumb root check, inRoot computation, openPageBase).
 */
function qualify(p: string): string {
  if (p && p.includes('://')) return p;
  if (multiStorageRoot.value) {
    const wire = virtualToWire(p ?? '');
    if (wire) return wire;
    return adapter.value ? `${adapter.value}://` : '';
  }
  if (!p) return `${adapter.value}://`;
  return `${adapter.value}://${p.replace(/^\/+/, '')}`;
}

// ----------------------------------------------------------------
// Undo helpers — compute the inverse of cleanly-invertible operations
// (move → reverse move, rename → rename back, trash → restore). All
// paths here are wire form (`<adapter>://<rel>`).
// ----------------------------------------------------------------

function wireBasename(p: string): string {
  const idx = p.indexOf('://');
  const rel = (idx === -1 ? p : p.slice(idx + 3)).replace(/\/+$/, '');
  const slash = rel.lastIndexOf('/');
  return slash === -1 ? rel : rel.slice(slash + 1);
}

function wireParent(p: string): string {
  const idx = p.indexOf('://');
  const prefix = idx === -1 ? '' : p.slice(0, idx + 3);
  const rel = (idx === -1 ? p : p.slice(idx + 3)).replace(/\/+$/, '');
  const slash = rel.lastIndexOf('/');
  return slash === -1 ? prefix : prefix + rel.slice(0, slash);
}

/* ui-fix — do two wire paths point at the SAME directory (safe against a
 * trailing slash and against the bare `adapter://` root)? Dropping an item
 * into the folder it is ALREADY in (source parent === target) must be a
 * no-op; otherwise the backend answers with a "copy onto itself" 400. */
function sameDir(a: string, b: string): boolean {
  const norm = (s: string) => {
    const i = s.indexOf('://');
    const pre = i === -1 ? '' : s.slice(0, i + 3);
    const rel = (i === -1 ? s : s.slice(i + 3)).replace(/\/+$/, '');
    return pre + rel;
  };
  return norm(a) === norm(b);
}

function wireJoin(dir: string, name: string): string {
  if (!dir) return name;
  return dir.endsWith('://') || dir.endsWith('/') ? dir + name : `${dir}/${name}`;
}

/**
 * Does anything in `targetWire` already carry the name of one of `sources`?
 * Asked BEFORE a move is queued, because the answer decides whether the move
 * can be undone.
 *
 * ⚠ The server never moves onto a taken name — it keeps both, and the moved
 * item lands as `name-copy` (ops.MoveDest). The undo moves `target/<name>`
 * back, so after a collision it would move the item that WAS ALREADY THERE.
 * A colliding move is therefore offered no undo, and says so.
 *
 * Case-insensitive, and "could not list" counts as a collision: both err on
 * the side of withholding an undo rather than offering one that moves the
 * wrong file.
 */
async function movedNamesCollide(sources: string[], targetWire: string): Promise<boolean> {
  try {
    const res = await api.index(targetWire);
    const taken = new Set((res.files ?? []).map((f) => String(f.basename ?? '').toLowerCase()));
    return sources.some((s) => taken.has(wireBasename(s).toLowerCase()));
  } catch {
    return true;
  }
}

// Register the inverse of a queued async move under its op id: once the op
// settles OK, the toast offers "Geri Al" which queues the reverse move. The
// inverse op deliberately gets NO undo entry of its own (no redo ping-pong).
function registerMoveUndo(
  opId: number,
  sources: string[],
  targetWire: string,
  originWire: string | undefined,
  collides: boolean,
) {
  if (!originWire || !targetWire || collides) return;
  const movedPaths = sources.map((p) => wireJoin(targetWire, wireBasename(p)));
  if (movedPaths.length === 0) return;
  opUndo.set(opId, {
    message: t('toast.moved'),
    fn: async () => {
      const { op } = await api.moveAsync(movedPaths, originWire, targetWire);
      pendingOps.register(op);
      return { queued: true };
    },
  });
}

watch(
  () => searchQuery.value,
  () => void load(),
);

// ----------------------------------------------------------------
// Path persistence
// ----------------------------------------------------------------
const PATH_LS_KEY = 'brf-file-explorer:path';

function persistMode(): 'hash' | 'localStorage' | 'hash+localStorage' | 'none' {
  return props.config.pathPersist ?? 'hash';
}

function hashPersistEnabled(): boolean {
  const m = persistMode();
  return m === 'hash' || m === 'hash+localStorage';
}

// A pasted/hand-edited hash can carry a stray `%` (a folder literally named
// "100%") that decodeURIComponent rejects — fall back to the raw text.
function safeDecode(s: string): string {
  try {
    return decodeURIComponent(s);
  } catch {
    return s;
  }
}

function readLsPath(): string {
  try {
    return localStorage.getItem(PATH_LS_KEY) || '';
  } catch {
    return '';
  }
}

function readHashPath(): string {
  const h = window.location.hash || '';
  if (!h.startsWith('#')) return '';
  return safeDecode(h.slice(1)).replace(/^\/+|\/+$/g, '');
}

/* readPersistedPath's internal marker for a hash that is present but names
 * the root (`#/`, or a trailing empty `#`). It cannot be `''`: the mount's
 * empty value is what lets initialPath/localStorage choose instead. */
const EXPLICIT_ROOT = '\u0000root';

function urlHasFragment(): boolean {
  return typeof window !== 'undefined' && window.location.href.includes('#');
}

function readPersistedPath(): string {
  if (typeof window === 'undefined') return '';
  const mode = persistMode();
  if (mode === 'none') return '';
  if (mode === 'localStorage') return readLsPath();
  const fromHash = readHashPath();
  if (fromHash) return fromHash;
  if (urlHasFragment()) return EXPLICIT_ROOT;
  if (mode === 'hash') return fromHash;
  // hash+localStorage with no hash at all: an explicit start path
  // (?storage= deep link / rootPath floor) outranks the remembered folder.
  if (initialFloorPath) return '';
  return readLsPath();
}

function writePersistedPath(path: string, historyWrite: PathWriteMode = 'push') {
  if (typeof window === 'undefined') return;
  const mode = persistMode();
  if (mode === 'none') return;
  if (mode === 'localStorage' || mode === 'hash+localStorage') {
    try {
      if (path) localStorage.setItem(PATH_LS_KEY, path);
      else localStorage.removeItem(PATH_LS_KEY);
    } catch {
      /* private mode / quota */
    }
    if (mode === 'localStorage') return;
  }
  writeHashPath(path, historyWrite);
}

/**
 * The address-bar half of writePersistedPath, alone: the hash, never the
 * folder localStorage remembers for a hashless visit.
 *
 * ⚠ On its own for the mount's canonicalisation below. Writing the opening
 * folder (`/home`'s Home, a `?storage=` deep link) to localStorage as well
 * made it the remembered folder: signing in landed on Home, and the next
 * hashless `/explore` opened Home instead of the last folder the person had
 * opened (e2e 180 on PR #169's CI run: `/explore` showed Home, not the one
 * storage). The opening folder is the host's choice, not a place the person
 * went, so it is not remembered - as it was not before PR #169.
 */
function writeHashPath(path: string, historyWrite: PathWriteMode = 'push') {
  if (typeof window === 'undefined') return;
  // Encode per segment so folder names with `%`/`#`/`?` survive the URL
  // round-trip while `/` separators stay readable. One writer, shared with the
  // links a notification opens (lib/notificationTarget encodeHashPath).
  // The root is `#/`, not a bare empty fragment: the marker survives a
  // remount and cannot be confused with a hashless URL, where initialPath or
  // localStorage is deliberately the one that chooses. `#/` already decoded
  // to the root before this (readHashPath strips the slash), so old links and
  // the marker speak the same address.
  const encoded = encodeHashPath(path) || '/';
  const target = `#${encoded}`;
  if ((window.location.hash || '') === target) return;

  if (historyWrite === 'push') {
    // A user navigation is an address of its own, so it goes through the
    // browser's hash navigation rather than pushState: the browser creates a
    // real Back/Forward entry and fires popstate, which lets a router host
    // (the admin SPA's vue-router) keep its own history.state bookkeeping.
    // Calling history.pushState here would silently fork that bookkeeping.
    window.location.hash = encoded;
    return;
  }

  // A correction replaces the entry it is standing on. replaceState never
  // fires `hashchange`, so onHashChange only ever sees genuine external edits
  // (paste, back/forward) — no self-echo to suppress.
  //
  // ⚠⚠ `history.state`, NEVER `null`. This mirrors the current folder into the
  // hash, and it runs inside a host that may be a router-driven SPA: the admin
  // app is vue-router, which keeps its own bookkeeping (scroll position, the
  // position counter, `back`/`forward` links) in `history.state`. Passing
  // `null` here erased it, vue-router warned
  //   "history.state seems to have been manually replaced without preserving
  //    the necessary values"
  // and the NEXT navigation — into Home, or out to the admin panel — rendered
  // a blank page. Measured 2026-09-13. Preserving the object costs nothing:
  // the explorer has no state of its own to put there, only a URL to change.
  history.replaceState(history.state, '', target);
}

function onHashChange() {
  if (!hashPersistEnabled()) return;
  const p = readHashPath();
  // Compare the addressable form, not necessarily the pane's exact path: a
  // folder inside a vault is intentionally persisted as its vault root, and
  // the hashchange echo of that write must not open the root under the person.
  if (p !== persistedPathFor(currentPath.value ?? '')) {
    // The browser already moved to this entry. Writing it again as a push
    // would destroy the Forward half of the very command being answered.
    void load(p, { history: 'replace' });
  }
}

function persistedPathFor(p: string): string {
  /* wiring:e2 vault — a path inside a vault exists only in this tab: the
     address kept (hash, local storage) and told to the host is the vault
     folder, so a reload never sends a path below it. */
  return vault.rootOf(qualify(p)) ? paneToUser(vault.rootOf(qualify(p))!) : p;
}

watch(currentPath, (p) => {
  const kept = persistedPathFor(p);
  writePersistedPath(kept, consumePendingPathWrite());
  emit('navigate', { path: kept });
  realtime.subscribe(realtimeRoom(p));
});

// Let a host force a soft re-fetch of the current folder (reusing the existing
// list-fetch) — used by the realtime layer to refresh on live change events
// without a full component remount.
defineExpose({
  reload: () => load(),
  /* #486 - a host that knows the server is back (`desktopSync.online`). */
  askServer,
  /* A host's navigation (task #491): the same "up" as the Up button and
     Alt+↑, and the layer a phone's Back closes first. */
  canGoUp: () => upTarget() !== null,
  goUp: goUpFromHost,
  closeTopLayer,
  /* App plugins — a notification's `target.open` lands here (see the
     function's own note for why this is a method and not a prop). */
  openAppTarget,
  /* A notification's destination, carried out in this explorer — the desktop
     app hands a clicked OS notification here (see the function's note). */
  revealNotification,
  /* #455 — files a host hands over (a share target, "Send to filex"),
     through the explorer's own upload (see the function's note). */
  uploadFiles: uploadFilesFromHost,
  /* The desktop app's "Send to filex": the same upload, once this explorer
     has asked where (see the function's note). */
  sendFiles: sendFilesFromHost,
});

onMounted(async () => {
  // Eagerly start fetching Monaco — the user doesn't pay for it
  // perceptually; click-to-edit hits an in-memory cache.
  preloadEditor();

  const fromPersist = readPersistedPath();
  const initialTarget = fromPersist === EXPLICIT_ROOT ? '' : fromPersist || undefined;
  try {
    await load(initialTarget, { history: 'replace' });
    // initialPath is already currentPath's initial value, so loading it does
    // not fire the watcher. Canonicalise it anyway: `/home` must really carry
    // `#.home`, because the bare entry it started from has no folder address
    // of its own for Back to return to. A rootPath floor needs no such marker
    // — under confinement the bare URL already means that floor.
    if (!notFoundPath.value && hashPersistEnabled() && !readHashPath() && currentPath.value && !rootFloor) {
      // The hash alone: the folder localStorage remembers stays the last one
      // the person opened (writeHashPath's note).
      writeHashPath(persistedPathFor(currentPath.value), 'replace');
    }
  } finally {
    // A reveal waits for this (revealNotification); a failed first listing
    // must not leave it waiting forever.
    markFirstLoad();
  }
  await nextTick();
  rootEl.value?.focus();
  // (0.54: no star list is fetched here any more - every row says `starred`.)
  /* gezinti:g1 — which storages are grant-only, so the panel can mark them
     before anybody opens the shared view. */
  void loadSharedStorages();
  /* etiket:t1 — the panel's tag list. AFTER the first listing has been
     awaited above, never racing it: `tags/all` is a distinct-scan and the
     folder the user asked for is the only thing on the critical path. The
     module-level cache in lib/tags.ts means several explorers on one page
     still cost a single query. */
  void loadNavTags();
  /* surucu:d1 — the storage line. After the listing, like the tag list: it is
     a status, and the folder somebody asked for is the critical path. */
  void loadQuota();
  /* ⚠ The panel is not always on screen at mount. Below 560px it is a DRAWER
     that starts closed, so `navVisible` is false and the call above returns
     without asking for anything — measured at 390px: the drawer opened with
     no Tags section at all. Ask again the first time the panel appears.
     ⚠ Registered HERE and not beside loadNavTags: `watch` evaluates its
     source immediately, `navVisible` reads `isNarrow`, and `isNarrow` is
     declared further down the file — so a watcher created at setup time threw
     "Cannot access 'isNarrow' before initialization" and took the whole
     explorer down with it (measured: blank pane, two TDZ errors in the
     console). In onMounted every ref exists. */
  watch(navVisible, (visible) => {
    if (visible && !navTagsLoaded.value) void loadNavTags();
  });
  if (hashPersistEnabled()) {
    window.addEventListener('hashchange', onHashChange);
  }
  if (api.endpoints.opsList) {
    pendingOps.startPolling();
  }
  // ⚠ Not awaited here — the listing must not wait on it — but tracked, so a
  // caller that genuinely needs the answer (openAppTarget) can await the same
  // promise instead of reading a ref that may not be filled yet.
  void loadCapabilities();
});

// --------------------------------------------------------------------
// Keyboard
// --------------------------------------------------------------------

/* cila:c wiring — command palette (Ctrl/Cmd+K) + shortcuts help (?) state */
const showPalette = ref(false);
const showShortcutsHelp = ref(false);
/* /cila:c wiring */

/* bul:s3 — palette "everywhere" search + open-hit navigation */

/** What this mount knows about drives, for a hit that does not name its own. */
function hitDrives(): HitDriveContext {
  return { configured: configStorages.value.map((s) => s.name), current: adapter.value };
}

/**
 * #47 — the account a hit belongs to when it is NOT this mount's own, else
 * null. Only a host that searches several accounts stamps hits at all.
 */
function foreignAccountOf(hit: GlobalSearchHit): SearchAccount | null {
  const hook = props.config.accountSearch;
  const acc = hit.account;
  if (!hook || !acc || acc.id === hook.self.id) return null;
  return acc;
}

/** #47 — the hit as an item. Another account's hit is addressed by what the
 *  HIT says and nothing else: this mount's drives are not that server's. */
function paletteHitItem(hit: GlobalSearchHit) {
  return hitItem(hit, foreignAccountOf(hit) ? { configured: [], current: '' } : hitDrives());
}

// Debounce/min-chars live in the palette; this is the API call — and, when
// the host holds several accounts (#47), one call per account through the
// host's hook, each answer stamped with its account. One account failing
// costs its own group, not the others'.
/**
 * wiring:e2 names — search hits that sit inside an encrypted-names folder,
 * named the way every other view names them: plaintext while the folder is
 * unlocked, the locked placeholder while it is not. The key file and
 * long-name sidecars are dropped. Hits outside such folders pass untouched.
 */
async function e2eNameHits(hits: GlobalSearchHit[]): Promise<GlobalSearchHit[]> {
  if (!hits.some((h) => typeof h.e2e_root === 'string' && h.e2e_root)) return hits;
  const storageName = adapter.value || configStorages.value[0]?.name || '';
  const named = await Promise.all(
    hits.map((h) => e2eNames.decorate([hitToNode(h, storageName)]).then((r) => r[0] ?? null)),
  );
  const out: GlobalSearchHit[] = [];
  hits.forEach((h, i) => {
    const n = named[i];
    if (!n) return;
    out.push(n.e2e_stored ? { ...h, name: n.basename, e2e_display_dir: n.e2e_display_dir } : h);
  });
  return out;
}

async function paletteGlobalSearch(q: string): Promise<GlobalSearchHit[]> {
  const own = api.globalSearch(q, { limit: 8, scope: 'all' }).then(e2eNameHits);
  const hook = props.config.accountSearch;
  if (!hook) return own;
  let others: SearchAccount[] = [];
  try {
    others = (await hook.others()) ?? [];
  } catch {
    others = [];
  }
  if (others.length === 0) return own;
  const accounts = [hook.self, ...others];
  const answers = await Promise.allSettled([
    own,
    ...others.map((a) => hook.search(a.id, q, { limit: 8, scope: 'all' })),
  ]);
  const out: GlobalSearchHit[] = [];
  answers.forEach((r, i) => {
    if (r.status !== 'fulfilled' || !Array.isArray(r.value)) return;
    for (const h of r.value) out.push({ ...h, account: accounts[i] });
  });
  return out;
}

/**
 * Open a global-search hit: navigate to the file's folder, then select +
 * preview it through the existing openNode mechanics. Hits come back as raw
 * node rows (in-storage relative `path`, numeric `storage_id`), so the
 * storage segment for multi-storage mode is resolved by `hitStorageName`
 * (lib/searchHit): the name on the hit > the only configured storage > the
 * storage currently open. A wrong guess lands on the existing "folder not
 * found" state, which is already a graceful dead-end.
 */
async function openSearchHit(hit: GlobalSearchHit) {
  const rel = hitRelPath(hit);
  if (!rel) return;
  const isDir = hit.type === 'dir';
  const slash = rel.lastIndexOf('/');
  const targetRel = isDir ? rel : slash === -1 ? '' : rel.slice(0, slash);
  let target = targetRel;
  if (multiStorageRoot.value) {
    const storageName = hitStorageName(hit, hitDrives());
    if (!storageName) return;
    target = targetRel ? `${storageName}/${targetRel}` : storageName;
  }
  await load(target);
  if (isDir) return;
  const name = String(hit.name ?? rel.slice(slash + 1));
  const node = files.value.find((f) => f.type === 'file' && f.basename === name);
  if (node) {
    selection.click(rowKeyOf(node));
    openNode(node);
  }
}

/* === #47 — the palette's hit verbs ====================================
 *
 * Open, download and drag out, each answered by what a LISTING row of the
 * same file already uses: `openSearchHit` → openNode, `downloadSelection`,
 * `handDragOut`. Another account's hit goes to the host's hook instead — the
 * explorer holds no credential for that server.
 */

function reportHookFailure(op: string) {
  return (err: unknown) => emit('error', { message: (err as Error)?.message ?? String(err), context: { op } });
}

function onPaletteOpenHit(hit: GlobalSearchHit) {
  const acc = foreignAccountOf(hit);
  const hook = props.config.accountSearch;
  if (acc && hook) {
    const item = paletteHitItem(hit);
    if (item) void Promise.resolve(hook.open(acc.id, dragItemOf(item))).catch(reportHookFailure('search-open'));
    return;
  }
  void openSearchHit(hit);
}

/** Which verbs a hit row offers. Mirrors what a listing row of it would do. */
function paletteHitCan(hit: GlobalSearchHit, action: 'download' | 'drag'): boolean {
  const item = paletteHitItem(hit);
  if (!item) return false;
  // #243 — a hit only ever drags OUT (the palette covers the listing), and a
  // file of an encrypted folder or a vault never leaves the window: the row
  // is not draggable at all, and asks for no link (warm-hit).
  if (action === 'drag' && !mayDragOut(item)) return false;
  if (foreignAccountOf(hit)) {
    const hook = props.config.accountSearch;
    return action === 'download' ? !!hook?.download : !!hook?.dragStart;
  }
  if (action === 'download') return true;
  // The shell carries real folders. A browser carries a folder as one ZIP
  // link (#235) - only from a server that mints one (`drag_zip`, and a mint
  // that answered in kind), as a file's link is only offered while the
  // server mints those (#71).
  return (
    !!dragOut.value ||
    (item.type === 'dir' && archiveDragAvailable.value) ||
    (item.type === 'file' && (canDownloadUrlDrag(props.config.auth) || dragLinksSupported.value))
  );
}

/** #71 — the pointer rests on / presses a hit: get its drag-out link ready.
 *  #235 — a folder's ZIP link only on the press (`onRowPointerPress`'s rule). */
function onPaletteWarmHit(hit: GlobalSearchHit, press: boolean) {
  if (foreignAccountOf(hit)) return;
  // The hit carries the server's `encrypted` / `e2e_root` (lib/searchHit
  // hitItem), so the rule reads it as it reads a listing row.
  const item = paletteHitItem(hit);
  if (item && press && !dragOut.value && !trashActive.value && archiveDragAvailable.value) archiveDragLinks.warm([item]);
  if (item && mayMintDragLink(item)) warmDragLink(item.path);
}

function downloadSearchHit(hit: GlobalSearchHit) {
  const item = paletteHitItem(hit);
  if (!item) return;
  const acc = foreignAccountOf(hit);
  if (acc) {
    const hook = props.config.accountSearch;
    if (hook?.download) {
      void Promise.resolve(hook.download(acc.id, dragItemOf(item))).catch(reportHookFailure('search-download'));
    }
    return;
  }
  // The same row the advanced search draws for this hit, through the same
  // download a selected listing row takes: a file is its own body, a folder
  // one streaming archive.
  void downloadSelection([hitToNode(hit, hitStorageName(hit, hitDrives()))]);
}

function onPaletteDragHit(hit: GlobalSearchHit, ev: DragEvent) {
  const item = paletteHitItem(hit);
  // #243 — the same rule as a listing row (lib/dragOut mayDragOut), read off
  // the hit itself: a file of an encrypted folder or a vault does not leave,
  // for this account's hit and another account's alike. A hit has nothing
  // else to be (the palette covers the listing), so the drag stops here.
  if (!item || !ev.dataTransfer || !mayDragOut(item)) {
    ev.preventDefault();
    return;
  }
  ev.dataTransfer.effectAllowed = 'copy';
  const acc = foreignAccountOf(hit);
  if (acc) {
    const hook = props.config.accountSearch;
    // Always the OS drag: the browser's own path would fetch another
    // server's file with THIS page's session.
    ev.preventDefault();
    if (hook?.dragStart) {
      dragOutStarting = true;
      void Promise.resolve(hook.dragStart(acc.id, [dragItemOf(item)]))
        .catch(reportHookFailure('drag-out'))
        .finally(() => {
          dragOutStarting = false;
        });
    }
    return;
  }
  // `null` origin: a hit is dragged OUT, never moved — the palette covers the
  // listing, so there is no folder in this window for it to land on. The
  // hit's own fields decide, not the folder open behind the palette.
  handDragOut(ev, [item], null, typeof hit.mime === 'string' ? hit.mime : undefined, false);
}

/** A hit drag let go inside the palette: the shell stops waiting for a drop. */
function onPaletteDropInside() {
  endNativeDrag();
  cancelShellDrag();
}
/* /bul:s3 */

useKeyboardShortcuts(rootEl, {
  onDelete: () => {
    // In the trash, only someone the server lets purge is asked; everybody
    // else is told how the trash empties itself.
    if (trashMode.value && !paneIsActive.value && !trashCanEmpty.value) {
      if (!selection.isEmpty.value) flashToast(t('toast.trash_retention'));
      return;
    }
    /* ui-fix — the shortcut goes to the active pane too (consistent with the menu). */
    if (paneIsActive.value) {
      const psel = splitSelection.nodes.value;
      if (psel.length) {
        paneCtxTargets.value = psel;
        mutationInPane.value = true;
        showDelete.value = true;
      }
    } else if (!selection.isEmpty.value) {
      if (offlineShown.value && !offlineMayChange()) return;
      mutationInPane.value = false;
      showDelete.value = true;
    }
  },
  onRename: () => {
    if (paneIsActive.value) {
      const psel = splitSelection.nodes.value;
      if (psel.length === 1) {
        renameTarget.value = psel[0];
        mutationInPane.value = true;
        showRename.value = true;
      } else if (offeredOn('rename-batch', psel)) {
        openBulkRename(psel, true);
      }
    } else if (selection.nodes.value.length === 1) {
      if (offlineShown.value && !offlineMayChange()) return;
      renameTarget.value = selection.nodes.value[0];
      mutationInPane.value = false;
      showRename.value = true;
    } else if (offeredOn('rename-batch', selection.nodes.value)) {
      openBulkRename(selection.nodes.value, false);
    }
  },
  onSelectAll: () => (paneIsActive.value ? splitSelection.selectAll() : selection.selectAll()) /* wiring:d1 pane-route */,
  onOpen: () => {
    /* wiring:d1 pane-route — one `openNode`, whichever pane asked. A folder
       opens IN the pane that had the keyboard; a file opens in the preview,
       which is the window's, so there is nothing to route. */
    if (paneIsActive.value) {
      const pn = splitSelection.nodes.value[0];
      if (pn) onPaneOpen('split', pn);
      return;
    }
    const n = selection.nodes.value[0];
    if (n) openNode(n);
  },
  onClose: () => {
    showNewFolder.value = false;
    showRename.value = false;
    showDelete.value = false;
    /* #71, #630: the viewer is not closed from here: its dialog answers
       Escape itself (modals/Modal → PreviewModal.requestClose), and asks when
       something in it is not saved: a draft, an app's document, a text edited
       together. Closing it from here as well dropped the document behind the
       question; on a phone, Back did (closeTopLayer presses this Escape). */
    ctxRef.value?.hide();
    dismissToast();
    /* gezinti:g1 — an open Connections / API-keys overlay is the topmost thing
       on screen, so Esc dismisses that before anything under it. */
    if (anyOverlayOpen.value) {
      closeOverlays();
      return;
    }
    /* gezinti:g1 — Esc closes the navigation drawer first. It is the topmost
       thing on a narrow screen, so dismissing something underneath it while it
       covers the listing reads as Esc doing nothing. */
    if (navDrawerOpen.value) {
      closeNavDrawer();
      return;
    }
    /* koru:k1 — Esc closes the narrow-mode inspector overlay only; the wide
       side panel is a persistent surface toggled by `i` / the toolbar. */
    if (isNarrow.value) closeInspector();
  },
  onFocusSearch: () => toolbarRef.value?.focusSearch(),
  onCut: () => (paneIsActive.value ? paneCut() : cut()) /* wiring:d1 pane-route */,
  onCopy: () => (paneIsActive.value ? paneCopy() : copyToClipboard()) /* wiring:d1 pane-route */,
  onPaste: () => (paneIsActive.value ? void panePaste() : void paste()) /* wiring:d1 pane-route */,
  onGoUp: () => (paneIsActive.value ? splitPaneRef.value?.goUp() : goUp()) /* wiring:d1 pane-route */,
  /* cila:c wiring */
  onPathJump: () => {
    /* surucu:d1 — the shortcut from anywhere else opens a BLANK palette. The
       seed belongs to the drive header's field; leaving the last one in place
       would reopen the palette pre-filled with a query the user has since
       moved on from. */
    paletteSeed.value = '';
    showPalette.value = true;
  },
  onShowHelp: () => {
    showShortcutsHelp.value = true;
  },
  /* /cila:c wiring */
  onQuickLook: () => quickLookToggle() /* wiring:c2 */,
  onToggleHidden: () => toggleHiddenFiles(),
  onStar: () => void toggleStar(selection.nodes.value) /* yildiz:s1 */,
  onToggleInspector: () => toggleInspector() /* koru:k1 */,
  /* wiring:d1 — tab actions (registry: tab-new/close/next/prev) */
  onTabNew: () => newTabHere(),
  onTabClose: () => closeTabById(tabsActiveId.value),
  onTabNext: () => nextTab(),
  onTabPrev: () => prevTab(),
  /* /wiring:d1 */
  /* tus:t1 — the menu verbs, routed through the SAME dispatcher the right-click
   * menu and the toolbar use (dispatchItemAction), so a key and a click cannot
   * drift apart. The ones that act on a selection do nothing without one, which
   * is what the menu does too. */
  onNewFolder: () => {
    if (offlineShown.value && !paneIsActive.value && !offlineMayChange()) return;
    showNewFolder.value = true;
  },
  onUpload: () => triggerUpload(),
  onRefresh: () => void load(),
  onDownload: () => void dispatchItemAction('download', activeTargets()),
  onPreview: () => void dispatchItemAction('preview', activeTargets()),
  /* The share dialog is a door that makes links: the key opens it only where
     the menu offers Share (a role without any sharing permission gets
     nothing from the key either). */
  onShare: () => {
    const targets = activeTargets();
    if (offeredOn('access', targets)) void dispatchItemAction('access', targets);
  },
  onTags: () => void dispatchItemAction('tags', activeTargets()),
  onOpenTab: () => void dispatchItemAction('open-tab', activeTargets()),
  onCopyPath: () => {
    const n = activeTargets()[0];
    if (n) void onCopyPath(n.path);
  },
  onCopyId: () => void dispatchItemAction('copy-id', activeTargets()),
  onRestore: () => void dispatchItemAction('restore', activeTargets()),
  /* /tus:t1 */
  hasSelection: () => !selection.isEmpty.value,
});

/**
 * tus:t1 / pane:p1 — THE rows a verb acts on, whoever asked for it.
 *
 * The active pane's selection when the split pane has focus, otherwise the
 * main listing's. It began as the keyboard's rule (hence tus:t1) and it is now
 * everybody's: the keyboard shortcuts, the selection bar's count and mode, the
 * action list the bar renders and the handler it dispatches through all read
 * this one function.
 *
 * ⚠ Measured 2026-09-13, before that was true: the toolbar read
 * `selection.nodes` directly, so ticking rows in the RIGHT pane raised no bar
 * at all while the LEFT pane's bar went on describing a selection nobody was
 * touching. Two answers to "what is selected" is how that happens; there is
 * one now.
 */
function activeTargets(): FileNode[] {
  if (paneIsActive.value) return splitSelection.nodes.value;
  return selection.nodes.value;
}

// --------------------------------------------------------------------
// Actions
// --------------------------------------------------------------------

/* Which files are office documents is the server's answer (lib/serverRules,
 * `capabilities.edit_kinds`, #211): the second list that stood here, and an
 * unused list of text types beside it, are gone. */

function openNode(n: FileNode) {
  // The virtual `.trash` row opens the backend trash listing, not a real dir.
  if (n.basename === '.trash') {
    void loadTrash();
    return;
  }
  /* ⚠⚠ issue #34 — A SYMLINK THE SERVER WILL NOT FOLLOW IS REFUSED HERE,
     OUT LOUD, and this is the ONE funnel every way of opening a row passes
     through (double-click, Enter, the menu's Open, the command palette, a
     deep link's auto-open), so the answer is the same everywhere.

     The reported bug was the silence: an out-of-root link arrived looking like
     an ordinary 0-byte file, and clicking it did nothing at all. Letting the
     request go instead is barely an improvement — the driver's containment
     refusal surfaces as a generic failure, which reads as "filex is broken"
     rather than "this boundary is a setting somebody chose". So: no request,
     and a toast carrying the sentence from lib/symlink, which is the same
     sentence the row's badge and the details panel already show. Nothing is
     lost by not asking; the server would refuse it too, and only this side
     knows the wording that names the setting. */
  const link = linkWordsFor(n, { t });
  if (link) {
    /* ⚠ 8 seconds, not flashToast's 2.5: this is a two-clause explanation
       that names a setting, and a sentence nobody finishes reading is the
       silence again with extra steps. Same budget undoToast uses for the
       other toast people are expected to act on. */
    showToast({ message: link.why }, 8000);
    return;
  }
  /* issue #104 - an entry the storage could not answer for: not opened, not
     navigated into. Refused here, through the same funnel and the same toast,
     because the server would refuse it too (409 ENTRY_UNAVAILABLE) and only
     this side shows the sentence beside the storage's own answer. */
  const gone = unavailableWordsFor(n, { t });
  if (gone) {
    showToast({ message: gone.full }, 8000);
    return;
  }
  if (n.type === 'dir') {
    // Multi-storage virtual rows have a bare path (`s3-test`); pass
    // them straight to load() which will treat them as the wire form
    // for that storage's root. Real backend rows still come back as
    // `<adapter>://<rel>` and stripAdapter turns them into the user
    // path semantics load() expects.
    const target = multiStorageRoot.value
      ? wireToVirtual(n.path)
      : stripAdapter(n.path);
    void load(target);
    return;
  }
  /* #486 - no server: this computer's own copy, in its own program. */
  if (offlineShown.value && !vault.isVaultRow(n)) {
    void openOffline(n);
    return;
  }
  /* wiring:e2 vault — a file of an open vault (from either pane): decrypted
     here, from its packs, into the read-only preview - unless an app granted
     files:e2e-plaintext opens it (filex 0.56): then the vault engine hands
     its frame the plaintext, and nothing is decrypted here. */
  if (vault.isVaultRow(n) && n.type === 'file') {
    if (openEncryptedInApp(n, null, 'edit')) return;
    void e2eOpenPreview(n);
    return;
  }
  /* wiring:e2 fxe — a single encrypted file: its password, then the viewers. */
  if (isFxeRow(n) && !e2eActive.value && !n.e2e_root) {
    void e2eFiles.open(n);
    return;
  }
  /* wiring:e2 — a file from Recent, Starred, a tag, search or Home that
     lives inside an encrypted folder is opened IN its folder: the lock
     screen when the folder is locked, the decrypted preview when it is not.
     Opening it here handed the viewer ciphertext. */
  if (n.type === 'file' && !e2eActive.value && typeof n.e2e_root === 'string' && n.e2e_root) {
    const parent = wireParentPath(n.path);
    void load(multiStorageRoot.value ? wireToVirtual(parent) : stripAdapter(parent));
    return;
  }
  /* wiring:e2 — opening a file inside an encrypted folder: while unlocked,
     decrypt + show a read-only preview (the blob URL feeds the existing
     viewers); while locked nothing opens at all (the lock screen already
     hides the listing). */
  if (e2eUnlocked.value && n.type === 'file') {
    /* filex 0.56 - unless an app granted files:e2e-plaintext opens it: then
       its frame is handed the plaintext, and nothing is decrypted here. */
    if (openEncryptedInApp(n, null, 'edit')) return;
    void e2eOpenPreview(n);
    return;
  }
  if (e2eLocked.value && n.type === 'file') return;
  /* /wiring:e2 */
  // Host-owned open (desktop app): a file opens in the host's OWN window per
  // document, not in the in-page overlay. Emit and stop — the host listens on
  // `file-opened` and spawns the window. Directories still navigate inline
  // (handled above); Space quick-look still peeks in-page. E2E files fell into
  // the decrypted in-page branch above, so a host window never gets ciphertext.
  if (openSurface(props.config, n) === 'host') {
    emit('file-opened', { path: n.path, basename: n.basename });
    void markRecent(n);
    return;
  }
  // "Aç" / double-click contract: open in a new tab against the
  // standalone editor route, regardless of file type. The editor page
  // picks the right viewer (OnlyOffice for office, Monaco for code/
  // text, drawio iframe for .drawio, image/PDF/3D viewers otherwise)
  // and wires save-on-change. This is the shape brf-mono ships and
  // what users expect from a Files-style file manager.
  //
  // Capability gate: if we already know the required backend is offline
  // (OnlyOffice for office docs, drawio for diagrams), don't launch a
  // new tab that we'd just render a "service not configured" fallback
  // inside — drop into the in-page preview instead, which is the same
  // dead-end UI but without the tab-switching whiplash.
  // Double-click contract: in-page modal preview. Office docs and
  // other read-only kinds open in view mode so a quick peek doesn't
  // mount an editing surface on top of the content. Code/markdown
  // open in edit so the user gets the fast "open, tweak, Ctrl+S"
  // loop. Modal's "Yeni sekmede aç" button still launches the
  // standalone fullscreen editor route when richer editing is wanted.
  const ext = (n.extension || '').toLowerCase();
  // RBAC: viewers (no edit on this item) always get the read-only preview
  // modal — never the editable surface. This is the "view vs edit" split.
  previewMode.value = nodeCanEdit(n)
    ? previewModeForExt(ext)
    : 'view';
  previewAppChoice.value = null;
  // An app's interface for this type edits it (unless this person may not):
  // the one the person's choice or the administrator's order opens it with.
  // 0.51 - ONLYOFFICE opening a .csv is an office document's open: a look
  // first (view), its Edit button to change it - as a .xlsx opens.
  const handler = pickOpenHandler(pluginViewList.value, n, null, pluginOpenRules.value, personalOpenChoice(n), openOptsFor(n));
  if (handler?.view && nodeCanEdit(n)) {
    previewMode.value = 'edit';
  } else if (isOfficeHandler(handler)) {
    previewMode.value = 'view';
  }
  previewTarget.value = n;
  showPreview.value = true;
  emit('file-opened', { path: n.path, basename: n.basename });
  void markRecent(n);
}

const VIEW_DEFAULT_EXTS = new Set<string>([
  'drawio', 'dio',
  'pdf', 'epub', 'ipynb', 'tiff', 'tif', 'psd',
  'mmd', 'mermaid',
  'glb', 'gltf', 'obj', 'stl', 'fbx', '3ds',
  'zip', 'rar', '7z', 'tar', 'gz', 'tgz',
  'jpg', 'jpeg', 'png', 'webp', 'gif', 'bmp', 'avif', 'svg', 'heic',
  'mp4', 'webm', 'mov', 'mkv', 'm4v', 'ogv',
  'mp3', 'wav', 'ogg', 'flac', 'm4a', 'aac', 'opus',
]);

function previewModeForExt(ext: string): 'view' | 'edit' {
  if (isOfficeExt(ext) || VIEW_DEFAULT_EXTS.has(ext)) return 'view';
  return 'edit';
}

/** A restore on its way. A folder is moved back object by object on an
 *  object store: minutes, and a second press met "something already has that
 *  name". */
const restoreBusy = ref(false);

async function restoreSelection(targets?: FileNode[]) {
  if (restoreBusy.value) return;
  const nodes = targets ?? selection.nodes.value;
  if (nodes.length === 0) return;
  restoreBusy.value = true;
  try {
    // filex trash: restore by node id, then refresh the trash listing.
    if (trashMode.value) {
      const ids = nodes
        .map((n) => (n as { id?: number }).id)
        .filter((x): x is number => typeof x === 'number');
      if (serverQueues('restore')) {
        // One request for the selection, answered at once with its jobs: the
        // operations centre follows them, and the trash listing, with what did
        // not come back and why, comes when each ends (onSettled).
        const { ops, summary } = await api.restoreQueued(ids);
        for (const op of ops) pendingOps.register(op);
        if (summary) flashToast(summary);
        selection.clear();
        return;
      }
      // ⚠ One request for the selection (finding A15): it was one per item,
      // tallied and worded here. The server restores each and says what came
      // back, what did not and why.
      const said = await api.restoreBatch(ids);
      showToast({ message: said.summary }, said.failed ? ERROR_TOAST_MS : FLASH_TOAST_MS);
      selection.clear();
      await loadTrash();
      return;
    }
    // Legacy path-based restore (brf-mono `.trash/` convention).
    if (!api.endpoints.restore) return;
    const items = nodes.map((n) => n.path); // qualified
    const { restored } = await api.restore(items);
    flashToast(t('toast.restored', { n: restored }));
    selection.clear();
    await load();
  } catch (err) {
    showToast({ message: failureText(err) }, ERROR_TOAST_MS);
    emit('error', { message: (err as Error).message, context: { op: 'restore' } });
  } finally {
    restoreBusy.value = false;
  }
}

function previewNode(n: FileNode) {
  /* wiring:e2 vault (+ filex 0.56: an app that opens it, for a look) */
  if (vault.isVaultRow(n) && n.type === 'file') {
    if (openEncryptedInApp(n, null, 'view')) return;
    void e2eOpenPreview(n, 'view');
    return;
  }
  /* wiring:e2 fxe */
  if (isFxeRow(n) && !e2eActive.value && !n.e2e_root) {
    void e2eFiles.open(n);
    return;
  }
  /* wiring:e2 — the preview is fed from the decrypted blob as well */
  if (e2eUnlocked.value && n.type === 'file') {
    /* filex 0.56 - an app that opens it is handed it itself (a look: view). */
    if (openEncryptedInApp(n, null, 'view')) return;
    void e2eOpenPreview(n, 'view');
    return;
  }
  /* /wiring:e2 */
  previewMode.value = 'view';
  previewAppChoice.value = null;
  previewTarget.value = n;
  showPreview.value = true;
  void markRecent(n);
}

/**
 * openNodeInNewTab — launches the standalone /files/edit route in a
 * fresh tab. Used by the context-menu "Aç" action; double-click stays
 * on the in-page modal path. Dirs still navigate inline (no editor for
 * directories). Falls back to the modal if no `openPageBase` is wired
 * by the embedder.
 */
function openNodeInNewTab(n: FileNode) {
  if (n.type === 'dir') {
    const target = multiStorageRoot.value
      ? wireToVirtual(n.path)
      : stripAdapter(n.path);
    void load(target);
    return;
  }
  if (offlineShown.value && !vault.isVaultRow(n)) {
    void openOffline(n);
    return;
  }
  /* wiring:e2 vault, fxe — neither has a page of its own: a vault's file is
     not on the storage and its name is never sent, a `.fxe` opens here. */
  if (vault.isVaultRow(n)) {
    openNode(n);
    return;
  }
  if (isFxeRow(n) && !e2eActive.value && !n.e2e_root) {
    void e2eFiles.open(n);
    return;
  }
  /* wiring:e2 — a file of an encrypted folder: its page asks for the folder's
     password itself (useE2eDocument). A file that is only looked at - no app
     opens it, and it is no text - needs no second password: it stays here. */
  if (e2eActive.value || n.e2e_root) {
    if (e2eLocked.value) return;
    if (e2eUnlocked.value && !openHandlersOf(n).on.some((h) => h.view) && !editsAsText(n)) {
      void e2eOpenPreview(n);
      return;
    }
    openEncryptedPage(n);
    return;
  }
  /* /wiring:e2 */
  // Host-owned open (desktop): the context-menu "Aç" opens the host window
  // too, so Enter/double-click/"Aç" are ONE open path — not a window here and
  // a system-browser tab there. openNode carries the `file-opened` emit.
  if (props.config.openInHost) {
    openNode(n);
    return;
  }
  // RBAC: a viewer (no edit on this item) can't use the editable "Aç"
  // surface — drop to the read-only in-page preview instead.
  if (!nodeCanEdit(n)) {
    previewNode(n);
    return;
  }
  const ext = (n.extension || '').toLowerCase();
  const base = props.config.openPageBase;
  if (!base) {
    // Embedder didn't supply a standalone editor route — keep the
    // in-page modal as the only available affordance.
    openNode(n);
    return;
  }
  // Context-menu "Aç" is the intent-to-edit action — request edit
  // mode so OnlyOffice / Monaco mount with write permissions.
  // Read-only inspection lives on the "Önizle" entry + the dbl-click
  // in-page modal.
  window.open(documentPageUrl(absolutePageUrl(base), n, { mode: 'edit', type: ext }), '_blank', 'noopener');
  emit('file-opened', { path: n.path, basename: n.basename });
  void markRecent(n);
}

/** The page of one file of an encrypted folder (openNodeInNewTab). */
function openEncryptedPage(n: FileNode): void {
  if (props.config.openInHost) {
    emit('file-opened', { path: n.path, basename: n.basename });
    void markRecent(n);
    return;
  }
  const base = props.config.openPageBase;
  if (!base) {
    openNode(n);
    return;
  }
  window.open(documentPageUrl(absolutePageUrl(base), n, { mode: nodeCanEdit(n) ? 'edit' : 'view' }), '_blank', 'noopener');
  openedHere(n);
  void markRecent(n);
}

type ContextMode = 'selection' | 'breadcrumb' | 'pane' /* ui-fix — side-pane right-click */;
const ctxMode = ref<ContextMode>('selection');
const breadcrumbCtxPath = ref<string>('');
/* ui-fix — target nodes of the side pane's right-click menu (pane selection). */
const paneCtxTargets = ref<FileNode[]>([]);
const breadcrumbCtxLabel = ref<string>('');

/* pane:p1 — `activeTargets()`, not `selection`: the bar describes the pane the
 * keyboard is in. See the function's own note for what reading `selection`
 * directly here used to cost. */
const selectionMode = computed<SelectionMode>(() => {
  const sel = activeTargets();
  if (sel.length === 0) return 'none';
  if (sel.length === 1) return sel[0].type === 'dir' ? 'single-dir' : 'single-file';
  return 'multi';
});

async function onToolbarAction(key: string) {
  const sel = activeTargets();
  // The toolbar's "Aç" opens the in-page preview/editor modal (quick peek);
  // everything else shares dispatchItemAction with the context menu so the two
  // identical menus also behave identically.
  if (key === 'open') {
    if (sel[0]) openNode(sel[0]);
    return;
  }
  await dispatchItemAction(key, sel);
}

// ─── desktop selective sync — "keep on this computer" ──────────────────
// Present only when the desktop shell passes config.desktopSync; the web
// admin and the embeds never see these entries. State is PULLED, not pushed:
// the kept list is re-read as a menu opens, so the component needs no event
// channel back to the shell and cannot go stale in a way that outlives one
// right-click.
const desktopSync = computed(() => props.config.desktopSync ?? null);
const keptPairs = ref<Array<{ remote: string; local: string }>>([]);
/* ⚠ Made here, below everything `offlineBanner` reads: it is read at once. */
const offlineWork = useOfflineWork(() => desktopSync.value, offlineBanner);

/* #196 - the shell has answered at least once. */
let keptKnown = false;
async function refreshKept(): Promise<void> {
  if (!desktopSync.value) return;
  // #196 — the menu's keep rows follow this answer. Only the FIRST one holds a
  // menu that is about to open (`openCtxMenu`); after that the menu opens on
  // the kept set it has and this refresh lands behind it.
  const answered = keptKnown ? () => {} : rowAnswers.start();
  try {
    keptPairs.value = await desktopSync.value.kept();
    keptKnown = true;
  } catch {
    // Shell went away mid-call; a stale entry only mislabels a menu item.
  } finally {
    answered();
  }
}

/** The folder the engine is working on RIGHT NOW (null between runs). Drives
 *  the ⟳ row badges and the bottom progress strip. */
const keepActive = ref<{
  remote: string;
  phase: 'inventory' | 'plan' | 'transfer' | 'settling';
  done: number;
  total: number;
} | null>(null);

async function refreshKeepStatus(): Promise<void> {
  const ds = desktopSync.value;
  if (!ds?.status) return;
  try {
    const state = await ds.status();
    keepActive.value = state.active ?? null;
    // Every change made while the server is away starts a pass that cannot
    // reach it: the line above the files says so, not a failed row for each.
    if (!offlineBanner.value) transfers.sync(state, { cancel: ds.cancel, retry: ds.retry });
  } catch {
    keepActive.value = null;
  }
}

// The shell pokes on every engine output line — during a transfer that can be
// several a second, and each refresh is an IPC round-trip. Trailing-edge
// throttle: at most one refresh per 300ms, and the FINAL poke always lands,
// so the strip cannot get stuck showing a finished transfer.
let keepPokeTimer: ReturnType<typeof setTimeout> | null = null;
// The shell holds the callback and only drops it on the NEXT mount, so a poke
// can arrive after this instance is gone — pokes then set refs nothing reads.
// Cheap to make explicit rather than rely on that being harmless.
let keepAlive = true;
function onKeepPoke(): void {
  if (keepPokeTimer || !keepAlive) return;
  keepPokeTimer = setTimeout(() => {
    keepPokeTimer = null;
    if (!keepAlive) return;
    void refreshKeepStatus();
    void refreshKept();
    offlineWork.refresh();
  }, 300);
}

onMounted(() => {
  void refreshKept();
  void refreshKeepStatus();
  offlineWork.refresh();
  desktopSync.value?.onChange?.(onKeepPoke);
});
onBeforeUnmount(() => {
  keepAlive = false;
  if (keepPokeTimer) {
    clearTimeout(keepPokeTimer);
    keepPokeTimer = null;
  }
});

/** Adapter-qualified remote for a row. Virtual storage rows carry a bare
 *  name (`docs`), real rows a wire path (`docs://reports`). */
function keepRemoteOf(node: FileNode): string {
  const p = String(node.path ?? '');
  return p.includes('://') ? p.replace(/\/+$/, '') : `${p}://`;
}

/** True when `child` lives strictly inside `parent` (both wire-form). */
function remoteInside(child: string, parent: string): boolean {
  if (parent.endsWith('://')) return child.startsWith(parent) && child !== parent;
  return child === parent ? false : child.startsWith(parent + '/');
}

/** How `remote` relates to the kept set: exactly a pair, inside one
 *  (inherited), an ancestor of some (partial), or unrelated. */
function keepStateOf(remote: string): KeepState {
  if (keptPairs.value.some((p) => p.remote === remote)) return 'kept';
  if (keptPairs.value.some((p) => remoteInside(remote, p.remote))) return 'inherited';
  if (keptPairs.value.some((p) => remoteInside(p.remote, remote))) return 'partial';
  return 'none';
}

type KeepBadge = 'kept' | 'syncing' | 'cloud' | 'partial' | 'waiting';

/**
 * The availability badge for one row: on this computer, being synced right
 * now, holding kept items somewhere below (partial), or online-only. Every
 * row gets one — that is the OneDrive/Drive grammar people already read —
 * except the rows where it would be a lie or noise: trash, and the `.trash`
 * row itself. `partial` is what saves the user from drilling into every
 * folder to find out whether anything inside is on this computer.
 */
function keepBadgeFor(n: FileNode): KeepBadge | null {
  if (!desktopSync.value || trashActive.value) return null;
  if (n.basename === '.trash') return null;
  if (n.online_only) return 'cloud';
  const r = keepRemoteOf(n);
  const act = keepActive.value;
  if (act && (r === act.remote || remoteInside(r, act.remote) || remoteInside(act.remote, r))) {
    return 'syncing';
  }
  // ⚠ Before the tick: what is changed here and not sent is not what the server has.
  if (offlineWork.waits(r)) return 'waiting';
  const st = keepStateOf(r);
  if (st === 'kept' || st === 'inherited') return 'kept';
  if (st === 'partial') return 'partial';
  return 'cloud';
}

/** Bottom strip: what to say while the engine works. */
const keepStripLabel = computed<string>(() => {
  const act = keepActive.value;
  if (!act) return '';
  const name = act.remote.endsWith('://')
    ? act.remote.slice(0, -'://'.length)
    : act.remote.slice(act.remote.lastIndexOf('/') + 1);
  if (act.phase === 'transfer' && act.total > 0) {
    return t('keep.strip_transfer', {
      name,
      done: String(act.done),
      total: String(act.total),
      pct: String(Math.min(100, Math.round((act.done * 100) / act.total))),
    });
  }
  if (act.phase === 'settling') return t('keep.strip_settling', { name });
  return t('keep.strip_inventory', { name });
});

const keepStripPercent = computed<number | null>(() => {
  const act = keepActive.value;
  if (!act || act.phase !== 'transfer' || act.total <= 0) return null;
  return Math.min(100, Math.round((act.done * 100) / act.total));
});

/**
 * #117 — a storage row's menu, wherever one is drawn (the virtual root and
 * the split pane): open, open in a new tab and, for whoever owns the
 * storage's root — an administrator, or a person given the storage as owner
 * (lib/storageRoot managesStorageRoot, the server's own rule) — "Access…",
 * the whole storage given to people and groups. Then the desktop app's keep
 * pair: a whole storage can be kept too, which IS the "sync everything"
 * shape, one pair, not one per subfolder.
 */
function storageRowActions(sel: FileNode[]): ContextAction[] {
  const row = sel[0] as (FileNode & { storage?: string }) | undefined;
  const name = String(row?.storage || row?.path || '');
  const level = rootLevelFor(name, configStorages.value, rootLevels.value);
  return [
    ...storageRowMenu(t, {
      manages: managesStorageRoot({ admin: callerAdmin.value, level }),
      shareUsers: permHeld('share.users'),
    }),
    ...keepActionsFor(sel),
  ];
}

/** Menu entries for one selected folder OR file, by its keep state. Empty
 *  for multi-selections, trash, encrypted folders, or a web mount. The rows
 *  themselves are lib/keepMenu's (#481: "Sync this folder…" beside Keep). */
function keepActionsFor(sel: FileNode[]): ContextAction[] {
  const ds = desktopSync.value;
  const single = sel.length === 1 && (sel[0]?.type === 'dir' || sel[0]?.type === 'file');
  if (!ds || !single || trashActive.value || e2eActive.value || sel[0]?.e2e === true) return [];
  return keepMenuRows(t, {
    state: keepStateOf(keepRemoteOf(sel[0]!)),
    dir: sel[0]!.type === 'dir',
    syncTo: typeof ds.syncTo === 'function',
    syncToFiles: ds.syncToFiles === true,
  });
}

/** Starts syncing `remote` one of the host's ways (Keep, Sync this folder…)
 *  and says how it went. The host may have asked something first - the
 *  filex folder, where on this computer - and been cancelled: success is
 *  said only when the pair is really there now. */
async function startKeeping(remote: string, start: () => Promise<void>): Promise<void> {
  try {
    await start();
    await refreshKept();
    if (keepStateOf(remote) !== 'none') flashToast(t('keep.started'));
  } catch (e) {
    await refreshKept();
    flashToast(`${t('keep.failed')}: ${String((e as Error)?.message ?? e)}`);
  }
}

/**
 * The context target when it is NOT part of this pane's listing.
 *
 * Home's Recent and Starred cards are the only rows in the product that a
 * person can right-click without them being in `files` — they come from their
 * own endpoints. `selection.nodes` can never resolve them (it filters the
 * listing by selected path), so without this the menu is built from an empty
 * selection and renders the blank-canvas menu. Empty in every other case, so
 * the ordinary selection path is unaffected.
 */
const ctxUnlistedTargets = ref<FileNode[]>([]);

/* #196 - how long a row's menu waits for an answer NOTHING is known about yet
 * before it opens anyway. Answers are asked when a folder is listed and
 * remembered (lib/menuAnswers), so a menu normally waits on nothing; this is
 * the first right-click in a folder faster than its listing's questions came
 * back. The maintainers' bound (2026-10-08): a menu that waits 400 ms is a
 * menu that does not open; about 40 ms is not seen. An answer slower than this
 * is added at the menu's end when it lands (lib/heldMenuRows), never in the
 * middle. */
const MENU_ANSWER_WAIT_MS = 40;
/* #196 - the newest menu asked for. An opening still waiting is dropped when a
 * later one came first: another right-click, a press anywhere, Esc. */
let ctxOpenSeq = 0;

/**
 * #196 - open the explorer's menu. A menu on rows first lists them, which asks
 * what some of them depend on (the encryption answer, a folder's permissions,
 * the desktop's keep state - `rowAnswers`). An answer asked before (the
 * listing asks them, lib/menuAnswers remembers them) is read at once; only one
 * nothing is known about holds the menu, at most MENU_ANSWER_WAIT_MS. The rows
 * are then in their places from the first frame. They used to be drawn when an
 * answer landed, with the menu already open: "Encrypt with E2EE..." pushed
 * every row below it down while the person was aiming, and in the 0.53 release
 * run (e2e 115, Firefox) a click pressed on "Tags" was released on "Star".
 * What lands after the menu is open moves nothing either (ContextMenu holds
 * its rows). A menu with nothing selected waits on nothing.
 */
async function openCtxMenu(at: { clientX: number; clientY: number }, targets: FileNode[]): Promise<void> {
  const seq = ++ctxOpenSeq;
  if (targets.length > 0) {
    // Listing the rows is what asks their questions.
    void contextActions.value;
    if (rowAnswers.count > 0 && typeof window !== 'undefined') {
      const drop = (e: Event) => {
        if (e.type === 'keydown' && (e as KeyboardEvent).key !== 'Escape') return;
        if (seq === ctxOpenSeq) ctxOpenSeq++;
      };
      window.addEventListener('pointerdown', drop, true);
      window.addEventListener('keydown', drop, true);
      try {
        await rowAnswers.settled(MENU_ANSWER_WAIT_MS);
      } finally {
        window.removeEventListener('pointerdown', drop, true);
        window.removeEventListener('keydown', drop, true);
      }
    }
  }
  if (seq !== ctxOpenSeq) return;
  ctxRef.value?.show(at, targets);
}

async function onContextTarget(node: FileNode, ev: MouseEvent) {
  ctxMode.value = 'selection';
  void refreshKept(); // menu labels react if the kept set changed since last look
  if (!selection.has(rowKeyOf(node))) {
    selection.click(rowKeyOf(node));
    await nextTick();
  }
  // ⚠⚠ Fall back to the node that was actually clicked.
  //
  // `selection.nodes` is the CURRENT LISTING filtered by the selected paths
  // (`useSelection(() => displayOrder ?? files)`), so it can only ever resolve
  // a row that is in this pane's listing. Home is not a listing: its Recent
  // and Starred cards come from their own endpoints and are absent from
  // `files`, so selecting one left `selection.nodes` EMPTY and the menu opened
  // with zero targets — which is the signature of a right-click on blank
  // canvas. Measured 2026-09-13: the ⋮ and the right-click on every Home card
  // opened a one-line "Show hidden files" menu instead of the fifteen-line
  // file menu, in both Recent and Starred. HomeView's own header says these
  // cards carry "the same right-click menu as the listing", so this is the
  // contract being restored, not a new behaviour.
  //
  // In a real listing `selection.nodes` is non-empty by the line above, so
  // multi-selection is untouched — this only rescues the case where the path
  // cannot be resolved against the current pane.
  //
  // ⚠ BOTH halves are needed. `show()` decides what the chosen action RUNS on;
  // `contextActions` decides what the menu LISTS, and it reads
  // `selection.nodes` on its own. Setting only the first left the actions
  // correct and the menu still empty, which looks identical to the bug.
  ctxUnlistedTargets.value = selection.nodes.value.length ? [] : [node];
  const targets = selection.nodes.value.length ? selection.nodes.value : [node];
  await openCtxMenu({ clientX: ev.clientX, clientY: ev.clientY }, targets);
}

function onContextCanvas(ev: MouseEvent) {
  ev.preventDefault();
  ctxMode.value = 'selection';
  selection.clear();
  // Blank canvas has no target — drop any node left over from a card menu, or
  // the next right-click on empty space would offer that file's actions.
  ctxUnlistedTargets.value = [];
  void openCtxMenu({ clientX: ev.clientX, clientY: ev.clientY }, []);
}

function onCrumbContext(payload: { x: number; y: number; adapterPath: string; label: string }) {
  ctxMode.value = 'breadcrumb';
  breadcrumbCtxPath.value = payload.adapterPath;
  breadcrumbCtxLabel.value = payload.label;
  void openCtxMenu({ clientX: payload.x, clientY: payload.y }, []);
}

/**
 * What a row swiped sideways uncovers: Share, Move and Delete, the three of
 * the row's own menu a phone reaches for. Entries of that menu, so whatever
 * hides one there (a permission, an encrypted folder, a read-only mount, an
 * app's hold) hides it here. Not in the trash, whose rows are not acted on
 * that way, nor on a storage.
 */
function rowSwipeActions(pane: 'main' | 'split', node: FileNode): ContextAction[] {
  if ((pane === 'main' && trashActive.value) || node.trashed || isStorageRow(node)) return [];
  const list = selectionActionList([node]);
  return (['access', 'move-to', 'delete'] as const).flatMap((key) => {
    const a = list.find((x) => x.key === key && !x.hidden && !x.disabled);
    // "Move to…" does not fit under an icon.
    return a ? [key === 'move-to' ? { ...a, label: t('swipe.move') } : a] : [];
  });
}

/** An action of the strip, on that row alone, through the menu's own door.
 *  Delete asks first, as it always does. ⚠ What is ticked stays ticked, and is
 *  not acted on: the strip belongs to one row, and a selection made on a phone
 *  one tick at a time is not lost to it. */
async function onRowSwipeAction(pane: 'main' | 'split', node: FileNode, key: string) {
  activePane.value = pane;
  if (pane === 'split') paneCtxTargets.value = [node];
  ctxMode.value = pane === 'split' ? 'pane' : 'selection';
  if (!offeredOn(key, [node])) return;
  await dispatchItemAction(key, [node]);
  if (key === 'delete' || key === 'move-to') oneRow.value = node;
}

/** The row the open Delete or Move dialog is about when it is not the
 *  selection (a swiped row); null: the selection. */
const oneRow = ref<FileNode | null>(null);
watch([showDelete, showDestPicker], ([del, dest]) => {
  if (!del && !dest) oneRow.value = null;
});
const deleteCount = computed(() => {
  if (oneRow.value) return 1;
  return mutationInPane.value ? paneCtxTargets.value.length : selection.size.value;
});
/** The rows a dialog acted on leave the selection: all of it, or the one row
 *  (`one`) the dialog was about. */
function leaveSelection(sel: typeof selection, one: FileNode | null) {
  if (one) sel.remove(rowKeyOf(one));
  else sel.clear();
}

/**
 * pane:p1 — right-click in EITHER pane, through one door.
 *
 * The menu itself was already single-source (`selectionActionList`); this is
 * the other half — the two panes no longer reach it through two different
 * handlers, so a change to how a right-click picks its targets cannot land in
 * one pane and miss the other. `node === null` is a right-click on empty
 * space: the selection-less menu ("New folder" + "Paste").
 */
async function onPaneMenu(pane: 'main' | 'split', node: FileNode | null, ev: MouseEvent) {
  void refreshKept(); // menu labels react if the kept set changed since last look
  if (pane === 'split') {
    activePane.value = 'split';
    const sel = splitSelection.nodes.value;
    if (node && !splitSelection.has(node.path)) {
      splitSelection.click(node.path);
      await nextTick();
    }
    const after = splitSelection.nodes.value;
    paneCtxTargets.value = node ? (after.length > 0 ? after : (sel.length > 0 ? sel : [node])) : [];
    ctxMode.value = 'pane';
    await openCtxMenu({ clientX: ev.clientX, clientY: ev.clientY }, paneCtxTargets.value);
    return;
  }
  activePane.value = 'main';
  ctxMode.value = 'selection';
  if (!node) {
    selection.clear();
    void openCtxMenu({ clientX: ev.clientX, clientY: ev.clientY }, []);
    return;
  }
  await onContextTarget(node, ev);
}

const contextActions = computed<ContextAction[]>(() => {
  if (ctxMode.value === 'breadcrumb') {
    return [
      { key: 'open', label: t('ctx.open') },
      { key: 'copy-path', label: t('breadcrumb.copy_path') },
    ];
  }
  if (offlineBanner.value) return offlineActions(ctxMode.value === 'pane' ? paneCtxTargets.value : selection.nodes.value);
  if (ctxMode.value === 'pane' /* ui-fix — side-pane menu is EXACTLY the main pane's */) {
    const psel = paneCtxTargets.value;
    if (psel.length === 0) {
      // Right-click on empty space: same as the main pane's canvas menu.
      return [
        { key: 'new-folder', label: t('toolbar.new_folder') },
        { key: 'paste', label: t('ctx.paste'), disabled: !clipboard.value.mode },
      ];
    }
    return selectionActionList(psel);
  }

  // `ctxUnlistedTargets` is non-empty only for a row that exists outside this
  // pane's listing (Home's Recent / Starred cards) — see `onContextTarget`.
  const sel = selection.nodes.value.length ? selection.nodes.value : ctxUnlistedTargets.value;
  const any = sel.length > 0;
  const single = sel.length === 1;

  if (trashActive.value) {
    if (!any) return [];
    // "Delete permanently" only for someone the server lets purge
    // (trashCanEmpty): offered to everyone, it did nothing for most.
    return [
      { key: 'restore', label: t('ctx.restore'), hidden: !permHeld('files.create') },
      ...(trashCanEmpty.value
        ? [
            { divider: true, key: 'sep1', label: '' },
            { key: 'delete', label: t('ctx.delete_perm'), danger: true, hidden: !permHeld('files.purge') },
          ]
        : []),
    ];
  }

  // Storage roots (the virtual rows shown at the multi-storage "/"
  // overview) aren't real filesystem entries — they're mount points.
  // Hide every mutation entry (rename/delete/share/cut/copy/new-folder/
  // paste) and only offer "Aç" so the menu doesn't surface actions
  // that would 4xx on the backend.
  //
  // PRIOR BUG: this used `currentPath === '/'` but the load() branch
  // for the virtual root sets currentPath to EMPTY string, not '/'.
  // So the guard never fired and every mutation action leaked into
  // the menu at the storage listing — including new-folder + paste,
  // which Ada called out in the most direct possible terms. Use
  // the same empty-after-trim test as `atVirtualRoot` above.
  const trimmedPath = (currentPath.value ?? '').replace(/^\/+|\/+$/g, '');
  const inStorageRoot = multiStorageRoot.value && trimmedPath === '';
  if (inStorageRoot) {
    if (!any) return [];
    if (!single) return [];
    return storageRowActions(sel);
  }

  // Empty background right-click: folder-level actions only. Viewers (no edit
  // on this dir) get nothing here.
  if (!any) {
    // Showing hidden files is a VIEW preference, so it stays available to
    // viewers too — the edit gate below only covers the mutating actions.
    const view: ContextAction[] = [
      {
        key: 'toggle-hidden',
        label: showHiddenFiles.value ? t('ctx.hide_hidden') : t('ctx.show_hidden'),
      },
    ];
    if (!permCanEdit(dirPerm.value)) return view;
    return [
      { key: 'new-folder', label: t('toolbar.new_folder') },
      { key: 'paste', label: t('ctx.paste'), disabled: !clipboard.value.mode },
      ...view,
    ];
  }

  return selectionActionList(sel);
});

// selectionActionList — the SINGLE source of truth for the actions offered on a
// selection. BOTH the right-click context menu AND the top toolbar render this
// exact list so they can never drift apart (Ada, translated from Turkish: "the
// right-click menu and the top menu don't match"). The toolbar filters out
// dividers/hidden; the context menu shows them. Action handling is unified in
// dispatchItemAction().
/* ── Per-user permissions (filex backend internal/perm) ──────────────────
 * The account's permissions — the host's `config.permissions`, or the list
 * the explorer read from `/api/auth/me` itself when the host passed none
 * (`heldPermissions`) — hide the actions the server would refuse with 403
 * `permission_denied`. One filter over the finished list, so the right-click
 * menu, the toolbar and the split pane — all built by selectionActionList —
 * agree. Only when neither is known (nothing passed, and nothing usable came
 * back) does every action stay and the server decide. */
function permHeld(p: string): boolean {
  const held = heldPermissions.value;
  return !held || held.includes(p);
}
const ACTION_PERMS: Record<string, string[]> = {
  rename: ['files.rename'],
  'rename-batch': ['files.rename'],
  cut: ['files.move'],
  'move-to': ['files.move'],
  delete: ['files.delete'],
  download: ['files.download'],
  convert: ['files.create'],
  'copy-to': ['files.create'],
  paste: ['files.create', 'files.move'],
  tags: ['files.tag'],
  /* wiring:e2 policy — the four rows that START an encryption make something,
     a key file or a `.fxe`, and the server asks files.create for that beside
     files.encrypt (backend perm.FilesEncrypt: "carved out of files.create,
     which the same write needs as well"). A place can allow the one and deny
     the other; the row is then hidden, not offered to be refused. */
  'fxe-encrypt': ['files.create'],
  'fxe-request': ['files.create'],
  'e2e-convert': ['files.create'],
  'e2e-request': ['files.create'],
};
/** The sharing kinds held on `paths` (lib/sharingHeld) — the one answer the
 *  Share action, the share dialog, "Request files" and the details panel's
 *  "Create link" all read. */
function sharingAt(paths: string[]): SharingHeld {
  return sharingHeld((p) => permHeldAt(p, paths));
}
function gateByPermissions(list: ContextAction[], sel: FileNode[]): ContextAction[] {
  if (!heldPermissions.value) return list;
  /* wiring:e2 vault — a vault's rows are gated at the vault folder, the only
     place the server knows (vaultActionList). */
  if (sel.length > 0 && sel.every((n) => vault.isVaultRow(n))) return list;
  const paths = sel.map((n) => n.path);
  return list.map((a) => {
    // Share opens a dialog with three kinds of sharing in it; it is offered
    // when one of them can be used HERE — and a file takes no file request.
    /* #493 - a file the host shares itself is sent, not linked: it needs
       what its Download needs. "Share by link…" beside it keeps the dialog's
       own rule below. */
    if (a.key === 'access' && hostSharesFile(sel)) {
      return permHeldAt('files.download', paths) ? a : { ...a, hidden: true };
    }
    if (a.key === 'access' || a.key === 'share-link') {
      const dirs = sel.length > 0 && sel.every((n) => n.type === 'dir');
      return canShareAny(sharingAt(paths), dirs) ? a : { ...a, hidden: true };
    }
    const needs = ACTION_PERMS[a.key];
    // Any one of the listed permissions is enough (paste is a copy or a move).
    return needs && !needs.some((p) => permHeldAt(p, paths)) ? { ...a, hidden: true } : a;
  });
}
/** Does the selection's own list offer `key`? The keyboard asks this before
 *  it acts, so a shortcut cannot open what the menu hides. */
function offeredOn(key: string, targets: FileNode[]): boolean {
  return selectionActionList(targets).some((a) => a.key === key && !a.hidden && !a.disabled);
}

function selectionActionList(sel: FileNode[]): ContextAction[] {
  const list = gateByPermissions(selectionActionListAll(sel), sel);
  /* issue #104 - an entry the storage could not answer for: the server
     refuses every operation on it (409 ENTRY_UNAVAILABLE), so the menu, the
     toolbar and the keyboard (offeredOn) offer none, for a selection that
     holds one. Its details stay: they say why. */
  if (sel.some(isUnavailable)) {
    return list.map((a) => (a.divider || a.key === 'details' ? a : { ...a, disabled: true }));
  }
  return list;
}

/**
 * wiring:e2 vault — the actions on rows of a vault: open (the decrypted
 * preview), download (decrypted), details, and the changes the vault makes
 * itself - rename, cut / copy / paste inside the vault, delete (for good: a
 * vault keeps no trash). Nothing that would hand the server a path or a
 * plaintext: no links, no tags, no versions, no apps, no "open in a new tab".
 * Writable as a whole or not at all: the vault folder's level, and not while
 * the vault is read-only for a reason (damaged, older than seen, newer filex).
 */
function vaultActionList(sel: FileNode[]): ContextAction[] {
  const root = String(sel[0].vault_root ?? '');
  const single = sel.length === 1;
  const isFile = single && sel[0].type === 'file';
  const w =
    permCanEdit(vault.permOf(root) as FileNode['perm']) &&
    !vault.strips[root]?.readOnly &&
    permHeldAt('files.create', [root]) &&
    permHeldAt('files.delete', [root]);
  return [
    { key: 'preview', label: t('ctx.preview'), hidden: !single, disabled: !isFile },
    { key: 'download', label: t('ctx.download'), disabled: sel.length === 0 },
    { key: 'details', label: t('ctx.details') },
    { divider: true, key: 'sep1', label: '', hidden: !w },
    { key: 'rename', label: t('ctx.rename'), hidden: !single || !w },
    { key: 'cut', label: t('ctx.cut'), hidden: !w },
    { key: 'copy', label: t('ctx.copy') },
    { key: 'paste', label: t('ctx.paste'), hidden: !w, disabled: !clipboard.value.mode },
    { divider: true, key: 'sep2', label: '', hidden: !w },
    { key: 'delete', label: t('ctx.delete'), danger: true, hidden: !w },
  ];
}

/**
 * #493 - does the host share this selection itself (`config.shareFile`)?
 * One plain file, outside an encrypted folder and a vault (the host would get
 * the ciphertext the server stores), not a storage row (lib/hostShare). Then
 * the row's Share goes to the host first and "Share by link…" opens the
 * dialog beside it. Without the hook: never, and the menu is what it was.
 */
function hostSharesFile(sel: FileNode[]): boolean {
  return hostTakesShare(sel, props.config.shareFile, {
    insideEncrypted: e2eActive.value,
    skip: (n) => isStorageRow(n) || vault.isVaultRow(n),
  });
}

/**
 * Can this selection be renamed as one job? Two or more items of one storage,
 * on a server that does it, and none of it under encryption: the names there
 * may be ciphertext, which only this browser's key makes (the server refuses
 * them too). An encrypted folder's own row counts as plain only while it is
 * renamed alone.
 */
function canBulkRename(sel: FileNode[]): boolean {
  if (sel.length < 2 || e2eActive.value || !serverQueues('rename-batch')) return false;
  const adapter = (n: FileNode) => n.path.split('://')[0];
  return sel.every((n) => adapter(n) === adapter(sel[0]) && !vault.isVaultRow(n) && !n.e2e_root);
}

function selectionActionListAll(sel: FileNode[]): ContextAction[] {
  /* wiring:e2 vault — inside a vault only what a vault does. */
  if (sel.length > 0 && sel.every((n) => vault.isVaultRow(n))) return vaultActionList(sel);
  const any = sel.length > 0;
  const single = sel.length === 1;
  /* pane:p1 — a STORAGE row is a mount point, not a file: rename, delete, cut,
   * copy and share all 4xx on it. The main listing answers this before it ever
   * gets here (the `inStorageRoot` branch in `contextActions`), but the split
   * pane lists the same virtual rows through no such branch — so its
   * right-click menu has been offering "Sil" on a whole storage, and with the
   * selection bar now reaching both panes it would be one click. Measured
   * 2026-09-13: download/share/cut/copy/delete, all of them, on `depoB`.
   * Answered HERE because this is the one list both surfaces render. */
  if (sel.some(isStorageRow)) {
    if (!single) return [];
    return storageRowActions(sel);
  }
  const isFile = single && sel[0]?.type === 'file';
  const tagsLabel = t('ctx.tags_menu');
  const isArchive = single && isArchiveFile(sel[0]);
  const singleHasId = single && typeof sel[0]?.id === 'number';
  /* yildiz:s1 */
  const canStar = starableNodes(sel).length > 0;
  const allStarred = selectionAllStarred(sel);
  // RBAC: gate mutating actions when the caller lacks edit on the target. The
  // "İzinler" (permissions) action shows only for owners on RBAC-on storages.
  const p = selPerm(sel);
  // May write to the selection: the weakest row's level, and no row on a
  // read-only mount — `selReadOnly` is what `dirReadOnly` cannot answer in a
  // view whose rows come from several storages (Recent, Starred, a tag, Home).
  const w = permCanEdit(p) && !selReadOnly(sel);
  // Unified "Paylaş / İzinler" popup: public share link (editor+) + per-user
  // permissions (owner-only, decided inside the modal).
  // Unified "Paylaş / İzinler" popup carries the public share link, per-user
  // permissions AND the folder-only "Dosya İste" (file-drop) tab — the user
  // picks the action from inside the modal, so there's no separate button.
  const accessLabel = t('shortcuts.share'); // the same words the shortcut list uses
  /* #493 - Share goes to the host's share sheet first (config.shareFile). */
  const hostShare = hostSharesFile(sel);
  /* ⚠ "Open" on an office document IS "open in ONLYOFFICE": every path it
   * takes (the standalone editor tab, the desktop's host window, the in-page
   * modal) ends at the document server. With none configured it used to open
   * a tab that printed `Config fetch 503: {"error":"onlyoffice not
   * configured"}`. The owner's rule (2026-09-21): an administrator sees it
   * greyed with where to set it up; everybody else is not offered it. Preview
   * stays — it says the same thing in words and offers the download. */
  const openExt = String(sel[0]?.extension ?? '').toLowerCase();
  const openGate = !isFile
    ? {}
    : isOfficeExt(openExt)
      ? gateOnService(!!effectiveOnlyOfficeBase.value, callerAdmin.value, t('ctx.needs_onlyoffice'))
      : openExt === 'drawio' || openExt === 'dio'
        ? gateOnService(!!effectiveDrawioUrl.value, callerAdmin.value, t('ctx.needs_drawio'))
        : {};
  /* wiring:e2 policy — the plain file "Encrypt with E2EE…" would encrypt. */
  const fxeTarget = fxeEncryptTarget(sel, { canWrite: w, inEncrypted: e2eActive.value });
  return [
    { key: 'open', label: t('ctx.open'), ...openGate, hidden: !single || openGate.hidden === true },
    { key: 'open-tab', label: t('ctx.open_new_tab'), hidden: !single || sel[0]?.type !== 'dir' } /* wiring:d1 — open the folder in a new tab */,
    { key: 'preview', label: t('ctx.preview'), hidden: !single, disabled: !isFile },
    /* tasi:m1 — Download works on ANY selection now. It used to disappear the
       moment a second row was ticked, because the only implementation was one
       `window.open` per node and the browser blocks the second popup; there is
       one streaming archive behind it now (lib/downloadSelection), and the
       server expands a selected folder itself, so a lone folder is a zip too.
       Inside an encrypted folder the server has no plaintext to zip: the zip
       is made in this tab (below), and a LOCKED folder downloads one row at
       a time. */
    /* wiring:e2 fxe — inside an unlocked encrypted folder a selection of any
       size downloads DECRYPTED now (a zip made in this tab); the ciphertext is
       "Download encrypted copy" below. */
    { key: 'download', label: t('ctx.download'), hidden: !any || (e2eLocked.value && !single), disabled: !any },
    /* wiring:e2 fxe — single encrypted files, and the ciphertext copy.
       wiring:e2 policy — "Encrypt with E2EE…" asks the answer for the file it
       would encrypt, and becomes "Request encryption…" under the approval
       policy (useE2eFiles menuRows). */
    ...e2eFiles.menuRows(sel, {
      canWrite: w,
      inEncrypted: e2eActive.value,
      unlockedEncryptedCopy: e2eUnlocked.value || (single && e2eUnlockedRootRow(sel[0]) !== null),
      encryptAnswer: fxeTarget ? e2eAnswerAt(fxeTarget.path, 'file') : undefined,
    }),
    { key: 'archive-create', label: t('ctx.archive_create'), hidden: !any || (single && isArchive) || !w || e2eActive.value || archiveAllowedFormats.value.length === 0, disabled: !any },
    { key: 'archive-extract', label: t('ctx.archive_extract'), hidden: !isArchive || !w || e2eActive.value, disabled: !isArchive },
    { key: 'archive-extract-here', icon: 'archive-extract', label: t('archive.extract_here'), hidden: !isArchive || !w || e2eActive.value, disabled: !isArchive },
    /* tasi:m1 — VISIBLE and grey above a multi-selection, not gone. Sharing
       really is one item at a time (a share link addresses one node), and the
       row now says so in its tooltip; vanishing taught the reader that filex
       cannot share the thing they are looking at. */
    {
      key: 'access',
      label: accessLabel,
      hidden: !any || !w || publicLinksOff(sel, e2eActive.value) /* wiring:e2 - never for an encrypted folder or anything in it, the folder's own row included (lib/e2eLinks; the server answers 409 E2E_ENCRYPTED) */,
      disabled: !single,
      title: single ? undefined : t('ctx.access.one_only'),
      /* #493 - a file the host shares itself is SENT, which a reader may do
         too: offered on the Download rule (gateByPermissions). hostSharesFile
         is false in an encrypted folder, so the wiring:e2 rule above holds. */
      ...(hostShare ? { hidden: false } : {}),
    },
    /* #493 - with the host's share sheet behind Share, filex's own dialog (a
       link, the people with access) is this row. Only then: without the hook
       Share IS the dialog, and a second row would say the same twice. */
    {
      key: 'share-link',
      label: t('ctx.share_link'),
      icon: 'link',
      hidden: !hostShare || !w || publicLinksOff(sel, e2eActive.value),
    },
    { key: 'details', label: t('ctx.details'), hidden: !any } /* koru:k1 */,
    /* wiring:e2 convert — encrypt a folder that already exists, in place.
       wiring:e2 policy — offered where the policy lets this account encrypt
       that folder; where it wants an approval, the menu asks for one. */
    { key: 'e2e-convert', label: t('e2e.convert.ctx'), icon: 'lock', hidden: !e2eConvertAnswerIs(sel, w, 'allowed') },
    { key: 'e2e-request', label: t('e2e.request.ctx'), icon: 'lock', hidden: !e2eConvertAnswerIs(sel, w, 'request') },
    /* ⚠ "Copy node id" is NOT here any more (owner's call, 2026-09-13): it is a
       developer's handle on a support ticket, not an everyday verb, and this
       list is rendered by BOTH the right-click menu and the selection bar — so
       one row put it in front of everyone, twice. It lives in the details
       panel now, beside Path and ETag, which is where the other technical
       facts about a file already are. The `copy-id` case below stays: the
       panel dispatches it. */
    { divider: true, key: 'sep1', label: '', hidden: !w },
    { key: 'rename', label: t('ctx.rename'), hidden: !single || !w, disabled: !single },
    /* Many at once, by a rule the server carries out (BulkRenameModal). */
    { key: 'rename-batch', label: t('ctx.rename_batch'), icon: 'rename', hidden: !w || !canBulkRename(sel) },
    { key: 'cut', label: t('ctx.cut'), hidden: !any || !w, disabled: !any },
    { key: 'copy', label: t('ctx.copy'), hidden: !any, disabled: !any },
    /* tasi:m1 — "somewhere else", without the clipboard. Cut+paste has always
       been able to do this, but only by navigating away from the rows you had
       just picked; these two ask WHERE in a dialog and leave the listing where
       it is.
       ⚠ `icon:` is not decoration here — `actionIconSvg` answers '' for a key
       it does not know, and a bar button with no glyph is an empty 28px box.
       They borrow the clipboard verbs' marks, which is what they are. */
    { key: 'move-to', label: t('ctx.move_to'), icon: 'cut', hidden: !any || !w, disabled: !any },
    { key: 'copy-to', label: t('ctx.copy_to'), icon: 'copy', hidden: !any, disabled: !any },
    /* Paste needs a destination folder; a virtual view (Recent / Starred /
       Shared / a tag / Home) has none, so it is the one write verb the row
       menu does not carry there — every per-row verb above and below does. */
    { key: 'paste', label: t('ctx.paste'), hidden: !w || atVirtualRoot.value, disabled: !clipboard.value.mode },
    { divider: true, key: 'sep-meta', label: '', hidden: !singleHasId && !canStar },
    /* yildiz:s1 — "star must be an action, like a tag" (owner, v0.30.0).
       Beside Tags on purpose: they are the same kind of verb, and this is the
       ONLY star a grid/gallery user reaches with the keyboard. Works on a
       multi-selection; the label follows the selection's state. */
    {
      key: 'star',
      label: allStarred ? t('ctx.unstar') : t('ctx.star'),
      icon: allStarred ? 'unstar' : 'star' /* gorunum:v1-icons — names the glyph, not an emoji */,
      hidden: !canStar,
    },
    { key: 'tags', label: tagsLabel, hidden: !singleHasId, disabled: !singleHasId },
    /* What happens by itself to files in this folder. Never an encrypted one:
       the server cannot read what is in it. */
    { key: 'rules', label: t('ctx.rules'), hidden: !rulesOffered.value || !single || sel[0]?.type !== 'dir' || e2eActive.value || sel[0]?.e2e === true },
    /* App plugins — one row per action whose `applies` rule accepts the
       selection, under its own `sep-plugins` divider; `[]` when the feature
       is off, in the trash, or inside an encrypted folder (lib/pluginMenu). */
    ...openWithRows(sel),
    ...pluginActionRows(sel),
    ...keepActionsFor(sel),
    { divider: true, key: 'sep2', label: '', hidden: !w },
    { key: 'delete', label: t('ctx.delete'), danger: true, hidden: !any || !w, disabled: !any },
  ];
}

const ARCHIVE_EXTENSIONS = new Set(['zip', '7z', 'rar', 'tar', 'gz', 'tgz', 'bz2', 'tbz2', 'xz', 'txz']);

function isArchiveFile(node: FileNode | undefined): boolean {
  return !!node && node.type === 'file' && ARCHIVE_EXTENSIONS.has((node.extension || '').toLowerCase());
}

// toolbarActions — what the top toolbar shows. Mirrors the context menu so the
// two stay identical for a selection; the empty/trash/virtual-root cases match
// the context menu's special branches.
const toolbarActions = computed<ContextAction[]>(() => {
  const sel = activeTargets();
  /* pane:p1 — the split pane's bar offers EXACTLY what its own right-click
   * menu offers (`contextActions`, ctxMode 'pane'). The three special branches
   * below describe the MAIN listing's state — the trash, the multi-storage
   * root — and the split pane reaches neither through this computed. */
  if (paneIsActive.value) return sel.length ? selectionActionList(sel).filter((a) => a.key !== 'archive-extract-here') : [];
  if (trashActive.value) {
    if (sel.length === 0) return [];
    return [
      { key: 'restore', label: t('ctx.restore'), hidden: !permHeld('files.create') },
      ...(trashCanEmpty.value
        ? [{ key: 'delete', label: t('ctx.delete_perm'), danger: true, hidden: !permHeld('files.purge') }]
        : []),
    ];
  }
  const trimmedPath = (currentPath.value ?? '').replace(/^\/+|\/+$/g, '');
  if (multiStorageRoot.value && trimmedPath === '') {
    return sel.length === 1 ? [{ key: 'open', label: t('ctx.open') }] : [];
  }
  if (sel.length === 0) return [];
  if (offlineBanner.value) return offlineActions(sel);
  return selectionActionList(sel).filter((a) => a.key !== 'archive-extract-here');
});

async function onContextAction(action: ContextAction, targets: FileNode[]) {
  if (ctxMode.value === 'breadcrumb') {
    if (action.key === 'open') {
      void load(stripAdapter(breadcrumbCtxPath.value));
    } else if (action.key === 'copy-path') {
      await onCopyPath(breadcrumbCtxPath.value);
    }
    return;
  }
  if (ctxMode.value === 'pane' /* ui-fix — side pane: same dispatch, pane-routed */) {
    await dispatchItemAction(action.key, paneCtxTargets.value);
    return;
  }
  await dispatchItemAction(action.key, targets);
}

// dispatchItemAction — unified handler for an action key on a target set. Both
// the right-click menu (onContextAction) and the toolbar (onToolbarAction)
// route here, so the two menus that now render the SAME list also behave the
// same. (Toolbar "Aç" is the one deliberate exception — see onToolbarAction.)
/**
 * pane:p1 — is this verb mutating the SPLIT pane?
 *
 * Two signals, and they agree in every case a menu produced: the pane menu
 * names itself (`ctxMode === 'pane'`), and every other door — the selection
 * bar, the keyboard — means "the pane that has the keyboard".
 *
 * ⚠ Reading only `ctxMode` was safe only while the toolbar acted on
 * `selection` no matter which pane had focus. It does not any more (see
 * `activeTargets`), so a Cut fired from the bar over the right-hand pane would
 * have taken the right pane's ROWS with the left pane's FOLDER as their
 * origin, and the paste would then have moved them out of a directory they
 * were never in.
 */
function actingInPane(): boolean {
  return ctxMode.value === 'pane' || paneIsActive.value;
}

async function dispatchItemAction(key: string, targets: FileNode[]) {
  /* App plugins — `plugin:<plugin>/<action>` rows are not in the switch: the
     set is whatever the server listed, so they are resolved by prefix. */
  if (isPluginActionKey(key)) {
    await onPluginAction(key, targets);
    return;
  }
  /* v4 - "Open with <app>": the preview, in that app's interface (or, with
     `builtin`, filex's own viewer). 0.50: "Choose an app…" asks first. */
  if (key === 'open-with-choose') {
    if (targets[0]) openWithTarget.value = targets[0];
    return;
  }
  if (key.startsWith('open-with:')) {
    const n = targets[0];
    if (n) {
      const id = key.slice('open-with:'.length);
      previewNode(n);
      previewAppChoice.value = id;
      if (id !== 'builtin' && nodeCanEdit(n)) previewMode.value = 'edit';
    }
    return;
  }
  /* wiring:e2 fxe */
  if (isFxeActionKey(key)) {
    await e2eFiles.dispatch(key, targets, (tg) => downloadSelection(tg, { encrypted: true }));
    return;
  }
  switch (key) {
    /* gorunum:v1 — the selection bar's × . It used to be delivered by
     * synthesising a click on the listing's background, because nothing here
     * answered the key; a gesture that works by imitating another gesture
     * breaks the first time that other one changes. */
    case 'clear-selection':
      if (paneIsActive.value) splitSelection.clear();
      else selection.clear();
      return;
    case 'open':
      // Context-menu "Aç" launches the standalone fullscreen route
      // in a new tab. Double-click (openNode) opens the in-page
      // modal — two distinct affordances on purpose: quick peek vs
      // dedicated editing surface.
      if (targets[0]) openNodeInNewTab(targets[0]);
      break;
    case 'preview':
      if (targets[0]) previewNode(targets[0]);
      break;
    case 'e2e-convert':
      if (targets[0]) e2eOpenConvert(targets[0]);
      break;
    /* wiring:e2 policy — a folder whose encryption needs an approval. */
    case 'e2e-request':
      if (targets[0]) openE2eRequest(targets[0].path, 'folder', targets[0].basename);
      break;
    case 'download':
      await downloadSelection(targets);
      break;
    case 'archive-create':
      if (targets.length === 0) break;
      archiveTargets.value = targets;
      archiveInPane.value = actingInPane();
      archiveDestinationDir.value = archiveInPane.value
        ? qualify(splitPaneRef.value?.getPath() ?? '')
        : qualify(currentPath.value);
      archiveError.value = '';
      showArchiveCreate.value = true;
      break;
    case 'archive-extract':
      if (!targets[0] || !isArchiveFile(targets[0])) break;
      archiveTarget.value = targets[0];
      archiveInPane.value = actingInPane();
      archiveDestinationDir.value = wireParent(targets[0].path);
      archiveError.value = '';
      showArchiveExtract.value = true;
      break;
    case 'archive-extract-here':
      if (!targets[0] || !isArchiveFile(targets[0])) break;
      archiveTarget.value = targets[0];
      archiveInPane.value = actingInPane();
      archiveDestinationDir.value = wireParent(targets[0].path);
      archiveError.value = '';
      await startArchiveExtraction(targets[0], archiveDestinationDir.value, archiveInPane.value);
      break;
    /* tasi:m1 — the same dialog, twice; only `mode` differs. */
    case 'move-to':
    case 'copy-to':
      if (targets.length === 0) break;
      destPickerMode.value = key === 'move-to' ? 'move' : 'copy';
      destPickerTargets.value = targets;
      destPickerBusy.value = false;
      showDestPicker.value = true;
      break;
    case 'keep-local': {
      const ds = desktopSync.value;
      const node = targets[0];
      if (!ds || !node) break;
      const remote = keepRemoteOf(node);
      await startKeeping(remote, () => ds.keep(remote, node.type === 'file' ? 'file' : 'dir'));
      break;
    }
    case 'sync-to': {
      /* #481 — the host's own "Sync a folder…" flow (it asks where on this
         computer), with this folder as the server side; #510 — or this file,
         where the host takes files (`syncToFiles`, lib/keepMenu). */
      const syncTo = desktopSync.value?.syncTo;
      const node = targets[0];
      if (!syncTo || !node) break;
      const remote = keepRemoteOf(node);
      const kind = node.type === 'file' ? 'file' : 'dir';
      await startKeeping(remote, () => syncTo(remote, kind));
      break;
    }
    case 'keep-online': {
      const ds = desktopSync.value;
      if (!ds || !targets[0]) break;
      try {
        await ds.unkeep(keepRemoteOf(targets[0]));
      } catch {
        // The shell owns the confirm dialog and reports its own failures.
      }
      await refreshKept();
      break;
    }
    case 'keep-reveal': {
      const ds = desktopSync.value;
      if (ds && targets[0]) void ds.reveal(keepRemoteOf(targets[0]));
      break;
    }
    case 'access':
      /* #493 - shareNode: the host's share sheet first for a file it shares
         itself, else (and always without the hook) the dialog. */
      if (targets.length === 1) shareNode(targets[0]);
      else if (targets[0]) openShareDialog(targets[0]);
      break;
    case 'share-link':
      if (targets[0]) openShareDialog(targets[0]);
      break;
    case 'storage-access':
      /* #117 — the same access dialog, on the storage's root: it offers
         people and groups only there (lib/storageRoot sharingAtTarget). */
      if (targets[0]) {
        permTarget.value = storageRootTarget(targets[0]);
        permInitialTab.value = 'perms';
        showPerm.value = true;
      }
      break;
    case 'details' /* koru:k1 */:
      openInspector();
      break;
    case 'copy-id':
      if (targets[0] && typeof targets[0].id === 'number') {
        const id = targets[0].id;
        navigator.clipboard?.writeText(String(id)).then(
          () => flashToast(t('toast.node_id_copied', { id })),
          () => flashToast(`#${id}`),
        );
      }
      break;
    case 'star':
      await toggleStar(targets);
      break;
    case 'tags':
      if (targets[0]) openTagPickerFor(targets[0]);
      break;
    case 'rules':
      if (targets[0]) rulesFor.value = qualify(targets[0].path);
      break;
    case 'rename':
      if (targets[0]) {
        renameTarget.value = targets[0];
        mutationInPane.value = actingInPane(); /* ui-fix */
        showRename.value = true;
      }
      break;
    case 'rename-batch':
      openBulkRename(targets, actingInPane());
      break;
    case 'cut':
      /* ui-fix — in a pane context the clipboard source must be the pane's dir. */
      if (actingInPane()) paneCut();
      else {
        clipboard.value = { mode: 'cut', items: targets, sourcePath: currentPath.value };
        flashToast(t('toast.cut_ready'));
      }
      break;
    case 'copy':
      if (actingInPane()) paneCopy();
      else {
        clipboard.value = { mode: 'copy', items: targets, sourcePath: currentPath.value };
        flashToast(t('toast.copy_ready'));
      }
      break;
    case 'paste':
      /* ui-fix — pasting from the right-click menu goes to the active pane too
       * (the keyboard shortcut was already pane-routed; the menu was not). */
      if (actingInPane()) await panePaste();
      else await paste();
      break;
    case 'delete': {
      /* ⚠ The confirm dialog reads `paneCtxTargets` in pane mode, and only the
       * pane MENU used to fill it. Coming from the selection bar there is no
       * menu, so the rows are handed over here or the dialog would delete
       * whatever the last right-click left behind. */
      const inPane = actingInPane(); /* ui-fix */
      if (inPane) paneCtxTargets.value = targets;
      mutationInPane.value = inPane;
      showDelete.value = true;
      break;
    }
    case 'restore':
      if (targets.length > 0) await restoreSelection(targets);
      break;
    case 'toggle-hidden':
      toggleHiddenFiles();
      break;
    case 'new-folder':
      mutationInPane.value = actingInPane(); /* ui-fix */
      showNewFolder.value = true;
      break;
    case 'duplicate':
      if (targets[0]) await duplicate(targets[0]);
      break;
    /* wiring:d1 — right-click "Yeni sekmede aç" (open in new tab) */
    case 'open-tab':
      if (targets[0]) openNodeInTab(targets[0]);
      break;
    /* /wiring:d1 */
  }
}

function cut() {
  if (selection.isEmpty.value) return;
  clipboard.value = { mode: 'cut', items: selection.nodes.value, sourcePath: currentPath.value };
  flashToast(t('toast.cut'));
}

function copyToClipboard() {
  if (selection.isEmpty.value) return;
  clipboard.value = { mode: 'copy', items: selection.nodes.value, sourcePath: currentPath.value };
  flashToast(t('toast.copied'));
}

/** A paste on its way. A cut paste lists the target folder before it queues
 *  (movedNamesCollide), and the clipboard is only emptied once it has: a second
 *  Ctrl+V meanwhile queued the same move twice. */
let pasting = false;

async function paste() {
  const cb = clipboard.value;
  if (!cb.mode || cb.items.length === 0 || pasting) return;
  pasting = true;
  try {
    const items = cb.items.map((n) => n.path); // already qualified (adapter://rel)
    const sourceDir = cb.sourcePath || '';
    const sameDir = cb.mode === 'cut' && sourceDir === currentPath.value;
    if (sameDir) {
      flashToast(t('toast.same_folder_cut'));
      return;
    }

    const targetWire = qualify(currentPath.value);
    /* wiring:e2 vault — inside a vault, the vault moves and copies; between a
       vault and anything outside it, nothing is moved on the server. */
    const vk = vaultTransferKind(items, targetWire);
    if (vk === 'cross') {
      flashToast(t('e2e.vault.cross'));
      return;
    }
    if (vk === 'inside') {
      const ok = cb.mode === 'cut' ? await vault.move(items, targetWire) : await vault.copy(items, targetWire);
      if (ok && cb.mode === 'cut') clipboard.value = { mode: null, items: [], sourcePath: null };
      return;
    }
    if (offlineShown.value) {
      const done = offlineMayChange() && (await offlineMove(items, targetWire, cb.mode === 'copy' ? 'copy' : 'move')) === 'done';
      if (done) clipboard.value = { mode: null, items: [], sourcePath: null };
      return;
    }
    // A different storage only changes the message: cut still CUTS
    // and copy still COPIES, even when the target lives on another storage.
    // The server does the transfer (the ops queue carries both the source
    // and the target storage).
    const plan = resolveTransfer(items, targetWire, cb.mode === 'cut' ? 'move' : 'copy');
    /* wiring:e2 names — inside an encrypted-names folder every item moves
       with its name re-sealed for the target folder (e2eTransferNamed). */
    const named = await e2eTransferNamed(cb.mode === 'cut' ? 'move' : 'copy', items, targetWire, qualify(sourceDir) || undefined);
    if (named) {
      if (named.undo && named.ops.length) {
        opUndo.set(named.ops[named.ops.length - 1].id, { message: t('toast.moved'), fn: named.undo });
      }
      if (named.ops.length) flashToast(cb.mode === 'cut' ? t('split.move_queued') : t('split.copy_queued'));
      clipboard.value = { mode: null, items: [], sourcePath: null };
      return;
    }
    if (cb.mode === 'cut') {
      const originWire = qualify(sourceDir) || undefined;
      const collides = await movedNamesCollide(items, targetWire);
      const { op } = await api.moveAsync(items, targetWire, originWire);
      registerMoveUndo(op.id, items, targetWire, originWire, collides);
      pendingOps.register(op);
      flashToast(
        collides
          ? t('toast.move_kept_both')
          : plan.cross
            ? t('split.cross_move')
            : t('split.move_queued'),
      );
    } else {
      const { op } = await api.copy(items, targetWire);
      pendingOps.register(op);
      flashToast(plan.cross ? t('split.cross_copy') : t('split.copy_queued'));
    }
    clipboard.value = { mode: null, items: [], sourcePath: null };
  } catch (err) {
    reportMutationError(err, { op: 'paste' });
  } finally {
    pasting = false;
  }
}

async function duplicate(n: FileNode) {
  try {
    const { op } = await api.copy([n.path], qualify(currentPath.value));
    pendingOps.register(op);
  } catch (err) {
    reportMutationError(err, { op: 'duplicate' });
  }
}

function downloadFile(n: FileNode) {
  /* wiring:e2 vault */
  if (vault.isVaultRow(n)) {
    void vault.download([n]);
    return;
  }
  /* wiring:e2 — downloading inside an encrypted folder: fetch the bytes,
     decrypt them, save under the original name (handing the user raw
     ciphertext would be pointless). */
  if (e2eUnlocked.value) {
    void e2eDownload(n);
    return;
  }
  /* /wiring:e2 */
  openFileDownload(n);
}

/**
 * One file's own body: the host's `downloadFile` takes it when it says so
 * (a host signed in with a key, which a new window does not carry: task #491,
 * lib/hostDownload), else the link opens in a new window as it always has.
 */
function openFileDownload(
  n: Pick<FileNode, 'path'> & Partial<Pick<FileNode, 'basename' | 'size' | 'mime_type'>>,
  opts: { encrypted?: boolean } = {},
) {
  // Keep `<adapter>://<rel>` so backend resolves the right storage
  // (stripping it would default to the first storage, which 404s for
  // any non-default storage like S3/SFTP/WebDAV).
  const url = api.downloadUrl(n.path);
  startFileDownload(
    {
      path: n.path,
      name: n.basename || wireBasename(n.path),
      size: typeof n.size === 'number' ? n.size : undefined,
      mime: n.mime_type || undefined,
      url,
      ...(opts.encrypted ? { encrypted: true } : {}),
    },
    props.config.downloadFile,
    (link) => window.open(link, '_blank'),
    reportHookFailure('download'),
  );
}

/**
 * One row's Share (the menu, the bar, the keyboard, the viewer). #493: a file
 * the host shares itself goes to its share sheet first (`config.shareFile`,
 * lib/hostShare); declined, or a hook that throws (reported as `error`, op
 * `share`), and it is the dialog, which is all it ever is without the hook.
 */
function shareNode(n: FileNode) {
  if (!hostSharesFile([n])) {
    openShareDialog(n);
    return;
  }
  startFileShare(
    {
      path: n.path,
      name: n.basename || wireBasename(n.path),
      size: typeof n.size === 'number' ? n.size : undefined,
      mime: n.mime_type || undefined,
      url: api.downloadUrl(n.path),
    },
    props.config.shareFile,
    () => openShareDialog(n),
    reportHookFailure('share'),
  );
}

/** filex's own share dialog (a link, the people with access) on `n`. */
function openShareDialog(n: FileNode) {
  permTarget.value = n;
  permInitialTab.value = undefined;
  showPerm.value = true;
}

/**
 * The viewer's Share. #85: the viewer names the file it shows - after a
 * draft's Save the saved file, where previewTarget is still the draft it was
 * opened on. #493: the host's share sheet first, as for the row's Share.
 */
function onViewerShare(f: FileNode | null | undefined) {
  const n = f ?? previewTarget.value;
  if (n) shareNode(n);
}

/** #493 - the viewer's "Share by link…", shown only beside a host's Share. */
function onViewerShareLink(f: FileNode | null | undefined) {
  const n = f ?? previewTarget.value;
  if (n) openShareDialog(n);
}

/**
 * The viewer's Download links (task #491): the host's `downloadFile` is asked
 * as for the listing's Download, and `true` keeps the link from being
 * followed. Not for bytes this tab decrypts (an encrypted folder, a `.fxe`, a
 * vault): the viewer's link is then a decrypted copy, the host's key cannot
 * fetch that, and it stays the viewer's, as `:download-url` says.
 */
function previewTakesDownload(path: string): boolean {
  const hook = props.config.downloadFile;
  if (!hook || e2eUnlocked.value || fxePreviewing.value || vault.rootOf(path)) return false;
  const n = previewTarget.value;
  const same = n && n.path === path ? n : null;
  return (
    startFileDownload(
      {
        path,
        name: same?.basename || wireBasename(path),
        size: typeof same?.size === 'number' ? same.size : undefined,
        mime: same?.mime_type || undefined,
        url: api.downloadUrl(path),
      },
      hook,
      () => undefined,
      reportHookFailure('download'),
    ) === 'host'
  );
}

/**
 * tasi:m1 — download WHATEVER is selected, as one thing.
 *
 * One file is still one navigation to its own body: it keeps the range
 * requests, the browser's own resume, and the encrypted-folder path that has
 * to decrypt in this tab. Anything else — several files, or a folder, whose
 * members the server expands itself — is one streaming archive behind a
 * single-use ticket (lib/downloadSelection explains why a POST then a
 * navigation, and why an iframe rather than `window.open`).
 *
 * ⚠ The old behaviour was not "download each one": the row HID itself above a
 * single selection, because the only implementation was one `window.open` per
 * node and the browser blocks the second as a popup.
 */
/** An archive download being prepared: a second press meanwhile asked the
 *  server to walk the same folders again, for a second archive. */
const archivePreparing = ref(false);

async function downloadSelection(targets: FileNode[], opts: { encrypted?: boolean } = {}): Promise<void> {
  if (targets.length === 0) return;
  /* wiring:e2 fxe — decrypted in this tab where there is a key for it (a
     `.fxe`, an unlocked encrypted folder or a selection inside one);
     `encrypted` is "Download encrypted copy": the bytes the server has. */
  /* wiring:e2 vault — decrypted in this tab: one file as itself, else a zip. */
  if (targets.every((n) => vault.isVaultRow(n))) {
    await vault.download(targets);
    return;
  }
  if (!opts.encrypted && (await e2eDownloadDecrypted(targets))) return;
  if (targets.length === 1 && targets[0].type === 'file') {
    if (opts.encrypted) {
      openFileDownload(targets[0], { encrypted: true });
      return;
    }
    downloadFile(targets[0]);
    return;
  }
  if (archivePreparing.value) return;
  archivePreparing.value = true;
  /* ⚠ Not a courtesy: minting asks the server to resolve and authorize every
   * member, which on a deep folder is not instant, and nothing else on screen
   * moves until the browser is handed the response. It stays up until the
   * answer replaces it — it used to be the 2.5 s toast, gone long before a
   * walk of a folder on an object store is. */
  showToast({ message: t('toast.archive.preparing') }, STICKY_TOAST_MS);
  try {
    const ticket = await downloadArchive(api, targets.map((n) => n.path));
    /* wiring:e2 names — the server names the zip after what it stores (the
       ciphertext of a folder inside an encrypted-names folder); the toast
       says which folder in the person's words. The zip keeps the server's
       name: sending the plaintext to name it would hand it to the server. */
    const shownName =
      targets.length === 1 && targets[0].e2e_stored ? `${targets[0].basename}.zip` : ticket.name;
    flashToast(t('toast.archive.started', { name: shownName, count: String(ticket.files) }));
  } catch (err) {
    const e = err as Error & { status?: number };
    /* 409 is the server saying the selection held nothing this account may
     * read — a different sentence from "it failed", and the only one that
     * tells the reader what to do next. */
    showToast({ message: e.status === 409 ? t('toast.archive.empty') : failureText(err) }, ERROR_TOAST_MS);
    emit('error', { message: e.message, context: { op: 'archive-download' } });
  } finally {
    archivePreparing.value = false;
  }
}

/**
 * tasi:m1 — the destination dialog came back with a folder.
 *
 * Everything the verb needs already exists: `transferItems` is the one gate
 * that moves and copies (cross-storage included) and owns the undo
 * registration, so this only says WHICH rows, WHERE, and WHICH intent.
 *
 * ⚠ `originWire` is the folder the rows came FROM, and it has to follow the
 * pane the selection belongs to — the same rule `actingInPane` states for
 * every other mutation.
 */
async function onDestinationPicked(dest: string): Promise<void> {
  const targets = destPickerTargets.value;
  const one = oneRow.value;
  if (!dest || targets.length === 0) {
    showDestPicker.value = false;
    return;
  }
  const move = destPickerMode.value === 'move';
  const originWire = actingInPane()
    ? qualify(splitPaneRef.value?.getPath() ?? '')
    : qualify(currentPath.value);
  destPickerBusy.value = true;
  try {
    const outcome = await transferItems(targets.map((n) => n.path), dest, originWire || undefined, move ? 'move' : 'copy');
    const name = e2eNames.segmentLabel(dest) ?? labelOfWire(dest, dest); /* wiring:e2 names */
    /* ⚠ `transferItems` has already flashed "queued". This REPLACES it rather
     * than stacking on it — there is one toast slot (`showToast`), and the
     * useful half of the sentence is the destination, which "queued" does not
     * carry. Do not add a second call expecting two messages; you would only
     * be choosing which one nobody reads.
     * ⚠⚠ Only when it WAS queued. This used to run whatever happened: a refused
     * move said "Moved to X" over the refusal, and past tense besides — the
     * job is only queued here; its own toast says when it is done. A move done
     * inside the request (a host with no async move endpoint) keeps its Undo
     * toast: "queued" over it was untrue, and lost the Undo. Sent where the
     * items already are, nothing is sent — and that is said. */
    if (outcome === 'queued') {
      flashToast(move ? t('toast.moved_to', { name }) : t('toast.copied_to', { name }));
    } else if (outcome === 'nothing') {
      flashToast(t('toast.already_there', { name }));
    }
    if (move && (outcome === 'queued' || outcome === 'done')) {
      leaveSelection(actingInPane() ? splitSelection : selection, one);
    }
  } finally {
    destPickerBusy.value = false;
    showDestPicker.value = false;
  }
}

// ------- Modals -------

/* belge:n1 — after creating it, OPEN it. Creating a file and leaving the
 * person looking at a listing is half the feature. */
async function onDocumentCreated(file: {
  path: string;
  name: string;
  ext: string;
  draft?: DraftDto;
  app?: { plugin: string; view: string };
}) {
  showNewDocument.value = false;
  // Made from an app's row (`new_documents`): it opens in the app's view the
  // row names, whatever else opens that extension ("Open with", decided).
  const appChoice = file.app ? `${file.app.plugin}/${file.app.view}` : null;
  // Drafts (issue #71): nothing was created in the folder — the document is a
  // draft, and its editor opens on it. The folder is not reloaded: there is
  // nothing new in it yet.
  if (file.draft) {
    draftCount.value += 1;
    openDraft(file.draft, appChoice);
    void refreshDraftCount();
    return;
  }
  const dir = file.path.slice(0, file.path.lastIndexOf('/'));
  if (dir && dir !== qualify(currentPath.value)) await load(dir);
  else await load();
  /* `file.ext` is the TYPE the bytes were made from, not the name's extension
   * (#56: a Plain text document may be `LICENSE`), so the stand-in row takes
   * its extension from the name, and the type goes to the viewer as openAs. */
  const dot = file.name.lastIndexOf('.');
  const node =
    files.value.find((n) => n.path === file.path) ??
    ({
      type: 'file',
      path: file.path,
      basename: file.name,
      extension: dot > 0 ? file.name.slice(dot + 1).toLowerCase() : '',
    } as unknown as FileNode);
  // Host-owned open (desktop): the new document goes to its own window like
  // any other open (lib/openSurface.ts) — not ALSO over the explorer.
  if (openSurface(props.config, node) === 'host') {
    emit('file-opened', { path: node.path, basename: node.basename });
    void markRecent(node);
    return;
  }
  previewOpenAs.value = file.ext ? { path: node.path, ext: file.ext } : null;
  previewAppChoice.value = appChoice;
  previewTarget.value = node;
  // ⚠ NOT previewModeForExt: that sends office types to 'view', which is right
  // for a peek at somebody else's file and wrong for the one you just made.
  previewMode.value = nodeCanEdit(node) ? 'edit' : 'view';
  showPreview.value = true;
  emit('file-opened', { path: node.path, basename: node.basename });
  void markRecent(node);
}

function archiveRequestCode(err: unknown): string | undefined {
  const detail = (err as { detail?: string })?.detail;
  if (!detail) return undefined;
  try {
    return (JSON.parse(detail) as { code?: string }).code;
  } catch {
    return undefined;
  }
}

function archiveRequestError(err: unknown): string {
  const detail = (err as { detail?: string })?.detail;
  if (detail) {
    try {
      const body = JSON.parse(detail) as { code?: string; error?: string };
      const byCode: Record<string, string> = {
        PASSWORD_REQUIRED: 'archive.password_required',
        BAD_PASSWORD: 'archive.bad_password',
        TARGET_EXISTS: 'archive.target_exists',
        PASSWORD_CHARSET: 'archive.password_charset',
        UNSUPPORTED_FORMAT: 'archive.error_unsupported',
        ARCHIVE_LIMIT_EXCEEDED: 'archive.error_limit',
        PROVIDER_UNAVAILABLE: 'archive.error_unavailable',
      };
      if (body.code && byCode[body.code]) return t(byCode[body.code]);
      if (body.error) return body.error;
    } catch {
      // The common API wrapper still supplies a friendly status message.
    }
  }
  return (err as Error)?.message || t('toast.failed');
}

async function submitArchiveCreate(value: {
  name: string;
  format: ArchiveCreateFormat;
  password?: string;
  encrypt_filenames: boolean;
  compression: number;
  solid?: boolean;
  dictionary_size_mb?: number;
}) {
  archiveCreateBusy.value = true;
  archiveError.value = '';
  try {
    const { op } = await api.archiveCreate({
      dest: wireJoin(archiveDestinationDir.value, value.name),
      sources: archiveTargets.value.map((node) => node.path),
      format: value.format,
      password: value.password,
      encrypt_filenames: value.encrypt_filenames,
      compression: value.compression,
      solid: value.solid,
      dictionary_size_mb: value.dictionary_size_mb,
    });
    pendingOps.register(op);
    showArchiveCreate.value = false;
    /* The dialog has closed and the job may run for minutes: its row, not the
     * corner badge alone, is what says it is under way (useOperations `reveal`). */
    opsCenter.reveal();
    flashToast(t('archive.queued'));
  } catch (err) {
    archiveError.value = archiveRequestError(err);
    emit('error', { message: archiveError.value, context: { op: 'archive-create' } });
  } finally {
    archiveCreateBusy.value = false;
  }
}

async function startArchiveExtraction(
  target: FileNode,
  dest: string,
  inPane: boolean,
  password?: string,
) {
  /* ⚠ One at a time per archive. Before the server can queue an extraction it
   * downloads the whole archive and inspects it (minutes for a large one on
   * an object store), and "Extract here" — no dialog, no button to shut —
   * could be chosen again meanwhile, starting a second download and a second
   * job. The second choice is SAID now, not dropped without a word; another
   * archive, or an archive being created, does not hold it. */
  if (archiveExtracting.value.has(target.path)) {
    flashToast(t('archive.already_preparing', { name: target.basename }));
    return;
  }
  archiveExtracting.value = new Set(archiveExtracting.value).add(target.path);
  archiveError.value = '';
  /* The same wait, said: "Extract here" had nothing on screen until the job
   * was queued. A dialog shows its own busy button, so only then. */
  const preparing = t('archive.preparing_extract', { name: target.basename });
  const sayPreparing = setTimeout(() => {
    if (!showArchiveExtract.value && !showArchivePassword.value) showToast({ message: preparing }, STICKY_TOAST_MS);
  }, 600);
  try {
    const result = await api.archiveExtract(target.path, {
      dest,
      password,
    });
    showArchiveExtract.value = false;
    showArchivePassword.value = false;
    archivePasswordAction.value = null;
    archivePasswordError.value = '';
    if (result.op) {
      pendingOps.register(result.op);
      opsCenter.reveal(); /* as for a new archive (submitArchiveCreate) */
      flashToast(t('archive.extraction_queued'));
      return;
    }
    if (inPane) await splitPaneRef.value?.reload();
    else await load();
    flashToast(t('archive.extracted', { count: result.count ?? 0 }));
  } catch (err) {
    const code = archiveRequestCode(err);
    if (code === 'PASSWORD_REQUIRED' || code === 'BAD_PASSWORD') {
      archivePasswordAction.value = { target, dest, inPane };
      archivePasswordError.value = code === 'BAD_PASSWORD' ? t('archive.bad_password') : '';
      showArchiveExtract.value = false;
      showArchivePassword.value = true;
      return;
    }
    const message = archiveRequestError(err);
    if (showArchivePassword.value) archivePasswordError.value = message;
    else if (showArchiveExtract.value) archiveError.value = message;
    /* "Extract here" opens no dialog, so an error written into one was never
     * seen: a refused archive (a link inside, too large, a format this server
     * cannot read) looked like a click that did nothing. */
    else showToast({ message }, 6000);
  } finally {
    clearTimeout(sayPreparing);
    // Whatever was said next replaced it; if nothing was, it goes now.
    if (toast.value?.message === preparing) toast.value = null;
    const left = new Set(archiveExtracting.value);
    left.delete(target.path);
    archiveExtracting.value = left;
  }
}

async function submitArchiveExtract(value: { folder: string }) {
  const target = archiveTarget.value;
  if (!target) return;
  await startArchiveExtraction(
    target,
    wireJoin(archiveDestinationDir.value, value.folder),
    archiveInPane.value,
  );
}

async function submitArchivePassword(password: string) {
  const action = archivePasswordAction.value;
  if (!action) return;
  archivePasswordError.value = '';
  await startArchiveExtraction(action.target, action.dest, action.inPane, password);
}

function closeArchivePassword() {
  showArchivePassword.value = false;
  archivePasswordAction.value = null;
  archivePasswordError.value = '';
}

/** What a refused Pause, Resume or Retry says when the server said nothing
 *  of its own: each its own sentence, never the Cancel one. */
const CONTROL_FAILED_KEYS = {
  pause: 'opc.pause_failed',
  resume: 'opc.resume_failed',
  retry: 'opc.retry_failed',
} as const;

async function controlPendingOp(id: number, action: 'pause' | 'resume' | 'retry') {
  try {
    await pendingOps.control(id, action);
  } catch (err) {
    showToast({ message: failureText(err, t(CONTROL_FAILED_KEYS[action])) }, ERROR_TOAST_MS);
  }
}

async function cancelPendingOp(id: number) {
  try {
    await api.opsCancel(id);
    await pendingOps.poll();
  } catch (err) {
    const op = pendingOps.ops.value.find((candidate) => candidate.id === id);
    const archive = op?.op_type === 'archive-create' || op?.op_type === 'archive-extract';
    showToast({ message: archive ? archiveRequestError(err) : failureText(err, t('plugin.cancel_failed')) }, ERROR_TOAST_MS);
  }
}

async function submitNewFolder(name: string) {
  // Busy until the answer, with the last refusal cleared first: the dialog
  // shows it again when it CHANGES, and a retry refused with the same
  // sentence would otherwise leave it untouched.
  const ticket = newFolderReq.begin();
  if (ticket === null) return;
  const inPane = mutationInPane.value; /* ui-fix — new folder in the side pane */
  try {
    const dirWire = inPane ? qualify(splitPaneRef.value?.getPath() ?? '') : qualify(currentPath.value);
    /* wiring:e2 vault — a folder in the vault's index, not on the server. */
    if (vault.rootOf(dirWire)) {
      if (await vault.mkdir(dirWire, name)) {
        showNewFolder.value = false;
        newFolderReq.end(ticket);
      }
      return;
    }
    if (offlineShown.value && !inPane) {
      const no = await offlineChanges([{ op: { op: 'mkdir', path: wireJoin(dirWire, trimName(name)) } }]);
      if (no) newFolderReq.refuse(ticket, no);
      else showNewFolder.value = false;
      return;
    }
    // The name is encrypted by the folder it goes into, as an upload is.
    const into = await uploadDestinationOf(dirWire);
    if (into.root && (into.vault || !e2eRing.has(into.root))) {
      flashToast(t('e2e.upload.locked'));
      return;
    }
    await createFolderAt(dirWire, name, into.root ?? '');
    showNewFolder.value = false;
    // Free now, not after the listing below: a New folder opened meanwhile is
    // a new dialog, not this one still busy.
    newFolderReq.end(ticket);
    if (inPane) await splitPaneRef.value?.reload();
    else await load();
  } catch (err) {
    refuseInDialog(newFolderReq, ticket, err, { op: 'newfolder' });
  } finally {
    newFolderReq.end(ticket);
  }
}

/**
 * Make folder `name` in `dirWire` on the server and answer the new folder's
 * wire path. New folder and a dropped folder (#94) both come here.
 * wiring:e2 names — inside an encrypted-names folder the server gets the
 * stored name only (and a long name's sidecar first). A vault's folders are
 * the vault's (vault.mkdir), not this.
 */
async function createFolderAt(dirWire: string, name: string, root: string): Promise<string> {
  /* ⚠ The name the SERVER makes: new folder trims its name (lib/nameRule
     trimName, Go's strings.TrimSpace). A dropped folder called ` Docs ` was
     created as `Docs` while its files were sent to ` Docs /…` (task #238). An
     encrypted name has no space to trim. */
  const wireName = trimName(await e2eWireName(dirWire, name, { isDir: true, root }));
  await api.newFolder(dirWire, wireName);
  return wireJoin(dirWire, wireName);
}

async function submitRename(name: string) {
  const target = renameTarget.value;
  if (!target) return;
  /* ⚠ The last refusal is cleared BEFORE the attempt (renameReq.begin), not
   * only when the dialog opens. The dialog drops the line as soon as the name
   * is edited and re-shows it when the ref CHANGES — so retrying the same
   * taken name, which fails with the identical sentence, left the ref
   * untouched, nothing re-rendered, and Save looked like it did nothing. */
  const ticket = renameReq.begin();
  if (ticket === null) return;
  const inPane = mutationInPane.value; /* ui-fix — rename from the side pane */
  try {
    const dirWire = inPane ? qualify(splitPaneRef.value?.getPath() ?? '') : qualify(currentPath.value);
    const oldPath = target.path; // qualified
    /* wiring:e2 vault — renamed in the vault's index. */
    if (vault.rootOf(oldPath)) {
      if (await vault.rename(oldPath, name)) {
        showRename.value = false;
        renameTarget.value = null;
        renameReq.end(ticket);
      }
      return;
    }
    if (offlineShown.value && !inPane) {
      const no = await offlineChanges([{ op: { op: 'move', path: oldPath, to: wireJoin(wireParent(oldPath), trimName(name)) } }]);
      if (no) renameReq.refuse(ticket, no);
      else {
        showRename.value = false;
        renameTarget.value = null;
      }
      return;
    }
    /* wiring:e2 names — both ends of a rename, and its undo, travel as STORED
       names: the plaintext never reaches the server. */
    const oldName = storedName(target);
    // A folder keeps its id (its contents are sealed under it).
    const wireName = await e2eWireName(
      wireParent(oldPath),
      name,
      target.type === 'dir' ? { keepIdOf: oldPath } : {},
    );
    // A folder is a job of the queue when the server runs it there: on an
    // object store every object inside it is a request of its own, and inside
    // this one the dialog outlasted the proxy with nothing on screen.
    const queued = target.type === 'dir' && serverQueues('rename');
    let job: PendingOpDto | undefined;
    if (queued) job = (await api.renameQueued(dirWire, oldPath, wireName)).op;
    else await api.rename(dirWire, oldPath, wireName);
    showRename.value = false;
    renameTarget.value = null;
    renameReq.end(ticket);
    // Clean inverse: rename the new path back to the old basename — as a job
    // too, when this one was.
    const newPath = wireJoin(wireParent(oldPath), wireName);
    const inFolder = job ? null : e2eNames.rootOf(oldPath);
    if (inFolder) void e2eNews.say(inFolder, 'renamed', newPath, { from: oldPath });
    const undo =
      wireName && wireName !== oldName
        ? async () => {
            if (!queued) {
              await api.rename(dirWire, newPath, oldName);
              return;
            }
            const back = (await api.renameQueued(dirWire, newPath, oldName)).op;
            if (back) pendingOps.register(back);
            return { queued: true };
          }
        : null;
    if (job) {
      // The operations centre follows the job; the listing, and the undo,
      // come when it ends (onSettled).
      if (undo) opUndo.set(job.id, { message: t('toast.renamed'), fn: undo });
      pendingOps.register(job);
      flashToast(t('toast.rename_queued', { name }));
      return;
    }
    if (inPane) await splitPaneRef.value?.reload();
    else await load();
    if (undo) undoToast(t('toast.renamed'), undo);
  } catch (err) {
    const e = err as Error & { status?: number };
    // 409 is the server refusing to replace what already has the name
    // (NAME_TAKEN). Everything else still says what went wrong — in the
    // dialog while it is on screen, as a toast once it is not.
    // wiring:e2 names — said with the name the person typed, never the stored one.
    const words =
      err instanceof E2eNameRefused
        ? t('e2e.names.bad_name', { name })
        : e.status === 409
          ? t('newdoc.err.exists', { name })
          : failureText(err);
    refuseInDialog(renameReq, ticket, err, { op: 'rename' }, words);
  } finally {
    renameReq.end(ticket);
  }
}

/* ── Many names at once ── The rule goes to the server, which makes the names
 * for the preview and for the job (BulkRenameModal). */
const showBulkRename = ref(false);
const bulkRenameTargets = ref<FileNode[]>([]);
const bulkRenameBusy = ref(false);
const bulkRenameError = ref<string | null>(null);

function openBulkRename(targets: FileNode[], inPane: boolean) {
  if (targets.length < 2) return;
  bulkRenameTargets.value = [...targets];
  bulkRenameError.value = null;
  mutationInPane.value = inPane;
  showBulkRename.value = true;
}

/** The zone the names' dates are written in: the one this explorer's own
 *  dates are printed in. */
const bulkRenameZone = () => activeTimeZoneFor(tzOwner) || deviceTimeZone();
const bulkRenamePaths = () => bulkRenameTargets.value.map((n) => n.path);

function previewBulkRename(rule: RenameRule) {
  return api.renamePreview(bulkRenamePaths(), rule, bulkRenameZone());
}

async function submitBulkRename({ rule, plan, count: n }: { rule: RenameRule; plan: string; count: number }) {
  if (bulkRenameBusy.value) return;
  bulkRenameBusy.value = true;
  bulkRenameError.value = null;
  try {
    const { op } = await api.renameBatch(bulkRenamePaths(), rule, bulkRenameZone(), plan);
    showBulkRename.value = false;
    // The names go back as a job too, from what this one's row says it did.
    opUndo.set(op.id, {
      message: t('toast.renamed_n', { n }),
      fn: async () => {
        pendingOps.register((await api.renameUndo(op.id)).op);
        return { queued: true };
      },
    });
    pendingOps.register(op);
    flashToast(t('toast.renaming_n', { n }));
  } catch (err) {
    bulkRenameError.value = failureText(err);
  } finally {
    bulkRenameBusy.value = false;
  }
}

/**
 * Trash entries (by node id) a permanent delete is on its way for — the
 * request, then its job of the queue. Their rows say "Deleting permanently…"
 * and are dimmed, and no second purge is sent for them.
 */
const trashPurging = ref<Set<number>>(new Set());
/** A queued purge's job → the trash entries it deletes (one job per
 *  storage). */
const purgeJobRows = new Map<number, number[]>();

function markPurging(ids: number[], on: boolean): void {
  const next = new Set(trashPurging.value);
  for (const id of ids) {
    if (on) next.add(id);
    else next.delete(id);
  }
  trashPurging.value = next;
  // The row says it (ListView's time-left cell reads `purging`).
  for (const n of files.value) {
    const id = (n as { id?: number }).id;
    const meta = (n as { extra_metadata?: Record<string, unknown> }).extra_metadata;
    if (typeof id === 'number' && ids.includes(id) && meta) meta.purging = on;
  }
}

/**
 * Purges the selected trash entries in ONE request (`api.purgeBatch`), as jobs
 * of the queue on a server that runs purges there (`capabilities.queued`): a
 * folder is purged object by object, which outlasts a request.
 *
 * ⚠ One request and the server's words (finding A15). It was one DELETE per
 * entry and a summary composed here (lib/purgeWords, gone); the answer now
 * says what was deleted (or is on its way) and what was not and why, and each
 * job's row says how it ended (onSettled).
 */
async function purgeSelection() {
  const all = selection.nodes.value
    .map((n) => (n as { id?: number }).id)
    .filter((x): x is number => typeof x === 'number');
  if (all.length === 0) {
    showDelete.value = false;
    return;
  }
  // A row whose purge is already on its way is not sent again: the second
  // request met a job still deleting it.
  const ids = all.filter((id) => !trashPurging.value.has(id));
  if (ids.length === 0) {
    showDelete.value = false;
    flashToast(t('trash.row_busy'));
    return;
  }
  const ticket = deleteReq.begin();
  if (ticket === null) return;
  const queued = serverQueues('purge');
  markPurging(ids, true);
  let said: TrashBatchAnswer;
  try {
    said = await api.purgeBatch(ids, { queued });
  } catch (err) {
    markPurging(ids, false);
    deleteReq.end(ticket);
    // In the dialog while it is on screen, a toast once it is not — and the
    // host hears it, like every refused change (reportMutationError).
    refuseInDialog(deleteReq, ticket, err, { op: 'purge' });
    return;
  }
  deleteReq.end(ticket);
  const jobs = said.ops ?? [];
  if (jobs.length === 0) markPurging(ids, false);
  const storageOf = (id: number) =>
    (files.value.find((n) => (n as { id?: number }).id === id) as unknown as { storage_id?: number } | undefined)
      ?.storage_id;
  const handed = new Set<number>();
  for (const op of jobs) {
    pendingOps.register(op);
    // Which rows a job deletes: its storage's (one job per storage).
    const sid = (op as unknown as { storage_id?: number }).storage_id;
    const rows = jobs.length === 1 ? ids : ids.filter((id) => storageOf(id) === sid);
    for (const id of rows) handed.add(id);
    purgeJobRows.set(op.id, rows);
  }
  // A row no job took (the server refused it) stops saying "Deleting…" now.
  if (jobs.length > 1) markPurging(ids.filter((id) => !handed.has(id)), false);
  if (said.done === 0) {
    refuseInDialog(deleteReq, ticket, new Error(said.summary), { op: 'purge' }, said.summary);
    return;
  }
  showDelete.value = false;
  selection.clear();
  showToast({ message: said.summary }, said.failed ? ERROR_TOAST_MS : FLASH_TOAST_MS);
  if (jobs.length === 0 && trashMode.value) await loadTrash();
}

async function confirmDelete() {
  if (deleteReq.busy.value) return;
  // In the trash view the items are already soft-deleted: "Delete
  // permanently" purges them. ⚠ It used to show a retention notice and delete
  // nothing, under a menu entry and a dialog that both promised a delete.
  // Only someone the server lets purge is offered it (trashCanEmpty); anyone
  // else reaching here is told how the trash empties itself.
  if (trashMode.value) {
    if (!trashCanEmpty.value) {
      showDelete.value = false;
      flashToast(t('toast.trash_retention'));
      return;
    }
    await purgeSelection();
    return;
  }
  /* ui-fix — yan panelden silme: hedefler + dizin + tazeleme pane'e ait. */
  const inPane = mutationInPane.value;
  const one = oneRow.value;
  const targets = one ? [one] : inPane ? paneCtxTargets.value : selection.nodes.value;
  const dirWire = inPane ? qualify(splitPaneRef.value?.getPath() ?? '') : qualify(currentPath.value);
  const items = targets.map((n) => n.path);
  if (items.length === 0) {
    showDelete.value = false;
    return;
  }
  /* wiring:e2 vault — deleted from the vault's index, for good (the dialog
     says so: `permanent`). Its packs go when the collection runs. */
  if (vault.rootOf(items[0])) {
    const vt = deleteReq.begin();
    if (vt === null) return;
    try {
      if (await vault.remove(items)) {
        showDelete.value = false;
        if (!inPane) leaveSelection(selection, one);
      }
    } finally {
      deleteReq.end(vt);
    }
    return;
  }
  if (offlineShown.value && !inPane) {
    const here = deleteReq.begin();
    if (here === null) return;
    try {
      const no = await offlineChanges(items.map((path) => ({ op: { op: 'remove', path } })));
      if (no) deleteReq.refuse(here, no);
      else {
        showDelete.value = false;
        leaveSelection(selection, one);
      }
    } finally {
      deleteReq.end(here);
    }
    return;
  }
  // Trash-delete is invertible via node-id restore — but only when EVERY
  // selected node carries a backend id and the restore endpoint exists.
  // A partial-undo offer would be a lie, so all-or-nothing.
  const nodeIds = targets
    .map((n) => (n as { id?: number }).id)
    .filter((x): x is number => typeof x === 'number');
  const restoreUndo =
    api.endpoints.trashRestore && nodeIds.length === targets.length
      ? async () => {
          const said = await api.restoreBatch(nodeIds);
          if (said.done === 0) throw new Error(said.summary);
          return { summary: said.summary };
        }
      : null;
  const ticket = deleteReq.begin();
  if (ticket === null) return;
  try {
    if (api.endpoints.deleteAsync) {
      const { op } = await api.deleteAsync(items, dirWire);
      if (restoreUndo) {
        opUndo.set(op.id, { message: t('toast.trashed'), fn: restoreUndo });
      }
      pendingOps.register(op);
      flashToast(t('toast.delete_queued'));
      showDelete.value = false;
      deleteReq.end(ticket);
    } else {
      await api.deleteItems(dirWire, items);
      for (const path of items) {
        const root = e2eNames.rootOf(path);
        if (root) void e2eNews.say(root, 'deleted', path);
      }
      // Closed and free before the listing is read again: a Delete opened
      // meanwhile is a new dialog, not this one still busy.
      showDelete.value = false;
      deleteReq.end(ticket);
      if (inPane) await splitPaneRef.value?.reload();
      else await load();
      if (restoreUndo) undoToast(t('toast.trashed'), restoreUndo);
    }
    if (inPane) void splitPaneRef.value?.reload();
    if (!inPane) leaveSelection(selection, one);
    else if (one) leaveSelection(splitSelection, one);
  } catch (err) {
    // Said in the dialog, which stays open over what was not deleted — or as
    // a toast when it is no longer the one on screen.
    refuseInDialog(deleteReq, ticket, err, { op: 'delete' });
  } finally {
    deleteReq.end(ticket);
  }
}


// ------- Upload -------

function triggerUpload() {
  if (offlineShown.value) {
    if (!offlineMayChange()) return;
  } else if (!canUploadHere.value) {
    flashToast(t('toast.read_only_here'));
    return;
  }
  // #555 - a host with a picker of its own takes the upload before anything
  // is picked. Declined, the browser's picker opens inside this same click.
  // Not over search results: they do not say what kind of folder this is, and
  // asking first would lose the click. What is picked asks (onFilePicked).
  if (!offlineShown.value && folderKindKnown && hostTakesUpload({ path: qualify(currentPath.value), files: null, folders: [] })) return;
  fileInputEl.value?.click();
}

/**
 * #555 - does the host upload this itself (`config.startUpload`,
 * lib/hostUpload)? Every upload a person starts in the explorer asks here
 * first: Upload wherever it is pressed (triggerUpload), the files picked in
 * the browser's picker, and a drop, folders included. A new way to start one
 * asks here too.
 *
 * ⚠ Not for a folder in an encrypted folder or a vault, open or locked, nor
 * for a tree one of whose folders lands in one: the host would send plaintext
 * (hostUploads asks about every folder of the upload). Files the host hands
 * the explorer (uploadFilesFromHost, sendFilesFromHost) do not ask either: it
 * chose the explorer's upload.
 *
 * ⚠ `place`: a drop is read for a while before it can ask, and the person goes
 * on browsing. What is true of the folder is what was true when it was
 * dropped, the moment `upload.path` is of.
 */
function hostTakesUpload(upload: ExplorerUpload, place = hostUploadPlace()): boolean {
  if (!place.open) return false;
  return hostUploads.offer(props.config.startUpload, upload, place.encrypted);
}

/**
 * Whether what a person dropped or picked may go into `target`, by the host
 * (`config.confirmUpload`). Asked only when it is not encrypted on the way:
 * the desktop app knows files of an encrypted folder by where they lie, and
 * asks the person before they are stored for everybody to read.
 *
 * ⚠ A host that fails to answer has not said yes.
 */
async function hostConfirmsUpload(files: File[], target: string, known: UploadDestination | null): Promise<boolean> {
  const hook = props.config.confirmUpload;
  if (!hook || files.length === 0 || known?.root || vault.rootOf(target)) return true;
  // Nobody could say where it lies: asked, as for an ordinary folder.
  const into = await uploadDestinationOf(target).catch(() => null);
  if (into?.root) return true;
  try {
    return (await hook(files)) !== false;
  } catch (err) {
    flashToast(t('upload.failed', { name: files[0]!.name }));
    reportHookFailure('upload')(err);
    return false;
  }
}

/** Whether the listing on screen says what kind of folder this is: search
 *  results do not (they carry no encrypted root), nor does a listing whose
 *  server could not tell. */
let folderKindKnown = false;
const seenEncrypted = createSeenEncrypted();

/** The folder on screen, as `hostTakesUpload` needs to know it. */
function hostUploadPlace() {
  const marked = files.value.filter((n) => n.e2e === true).map((n) => n.path);
  return {
    /** It takes uploads (not the drives root, the trash, or a folder the
     *  person may not write in) and is not encrypted. */
    open: emptyCanUpload.value && !e2eActive.value,
    /** Whether `wire` is an encrypted folder or a vault or lies in one, by
     *  what this tab knows: the vaults and encrypted folders it has seen,
     *  locked ones too, the ones it has open, and the ones this listing
     *  marks. */
    encrypted: (wire: string) =>
      !!vault.rootOf(wire) || seenEncrypted.holds(wire) || e2eRing.has(wire) || !!e2eNames.rootOf(wire) || marked.some((root) => wire === root || wire.startsWith(`${root}/`)),
  };
}

async function onFilePicked(ev: Event) {
  const input = ev.target as HTMLInputElement;
  const list = input.files ? Array.from(input.files) : [];
  input.value = '';
  if (list.length === 0) return;
  const target = qualify(currentPath.value);
  if (offlineShown.value) return offlineAdd(list, target);
  const hostPlace = hostUploadPlace();
  if (!(await hostConfirmsUpload(list, target, destinationOnScreen(target)))) return;
  if (hostPlace.open && props.config.startUpload && !(await treeReachesEncrypted(target, [], api.index))) {
    if (hostTakesUpload({ path: target, files: list.map((file) => ({ file, folder: '' })), folders: [] }, hostPlace)) return;
  }
  void uploadFiles(list, target);
}

/**
 * The folder on screen as a destination when it is KNOWN to be encrypted;
 * null for everything else, which is asked about (uploadDestinationOf).
 * ⚠ The screen never says "plain": search results, a view and a listing still
 * on its way all show no encrypted root while the folder is one.
 * ⚠ Read together with `target`, before anything is awaited: the person goes
 * on browsing while a dropped tree is read or a batch is on its way.
 */
function destinationOnScreen(target: string): UploadDestination | null {
  const root = bareWire(e2eRoot.value);
  if (!root || trashMode.value || navView.value || bareWire(target) !== bareWire(qualify(currentPath.value))) return null;
  return { root, vault: vault.rootOf(target) === root, folders: null };
}

/** Where `target` lies, asked of the server unless the screen knows it is
 *  encrypted. Throws when nobody could say; nothing is sent then. */
async function uploadDestinationOf(target: string): Promise<UploadDestination> {
  return destinationOnScreen(target) ?? destinationOf(await api.index(target));
}

async function uploadFiles(
  list: File[],
  dest?: string,
  opts: { reload?: boolean; batch?: UploadBatch; into?: UploadDestination } = {},
) {
  if (list.length === 0) return;
  // The files as handed: a batch that is larger than this call (a dropped
  // tree, #144) holds these, not the encrypted copies made below.
  const handed = [...list];
  // ⚠ The folder the files were dropped into or picked for, read ONCE. The
  // files go one after another, and each used to read the open folder again
  // when its turn came — so browsing while the first file was on its way sent
  // the rest of the batch into whatever folder was open by then. A dropped
  // folder (#94) names each of its folders as `dest`.
  const target = dest ?? qualify(currentPath.value);
  /* wiring:e2 vault — into the vault: encrypted here, file by file, into its
     packs, and committed as one change. No 200 MB limit: the contents are
     read and encrypted a chunk at a time. */
  if (vault.rootOf(target)) {
    if (!vault.isOpen(vault.rootOf(target))) {
      flashToast(t('e2e.upload.locked'));
      return;
    }
    await vault.upload(target, list);
    return;
  }
  /* wiring:e2 - uploads into an encrypted folder are encrypted transparently.
     No upload while locked (that would be a plaintext-leak door); a file over
     200 MB is encrypted as a STREAM (0x02) while it is sent.
     ⚠ By the folder the files go INTO (lib/uploadDestination), never by the
     one on screen: they are often two folders. */
  let into = opts.into ?? destinationOnScreen(target);
  if (!into) {
    try {
      into = await uploadDestinationOf(target);
    } catch (err) {
      flashToast(t('upload.failed', { name: list[0]!.name }));
      emit('error', { message: (err as Error).message, context: { op: 'upload', file: list[0]!.name } });
      return;
    }
  }
  if (into.readOnly) {
    flashToast(t('toast.read_only_here'));
    return;
  }
  if (into.root && (into.vault || !e2eRing.has(into.root))) {
    flashToast(t('e2e.upload.locked'));
    return;
  }
  if (into.root) {
    const prepared = await e2eEncryptUploads(list, target, into.root);
    list = prepared.files;
    if (list.length === 0) return;
    /* wiring:e2 names — a long name's sidecar goes up BEFORE its item, so
       the item is never listed without the file that names it. */
    if (prepared.sidecars.length > 0) {
      try {
        await api.uploadMultipart(target, prepared.sidecars);
      } catch (err) {
        emit('error', { message: (err as Error).message, context: { op: 'e2e-name-sidecar' } });
        flashToast(t('e2e.names.write_failed'));
        return;
      }
    }
  }
  /* /wiring:e2 */
  // #144 - the files go one after another, and a row only appears when its
  // file starts: the ones still waiting are told to the operations center, so
  // its total time left counts them too, and it can say "File 3 of 5". A
  // dropped tree hands its own batch (lib/uploadBatch): one count for the
  // whole tree, not one per folder.
  const own = opts.batch === undefined;
  const waiting = opts.batch ?? createUploadBatch(list);
  if (own) uploadsWaiting.add(waiting);
  try {
    for (const f of list) {
      takeFromBatch(waiting, own ? f : handed.shift());
      publishUploadsWaiting();
      /* wiring:e2 stream — a file encrypted as it is sent only goes staged. */
      const source = e2eUploadSources.get(f);
      if (source) {
        if (!(await chunkedUpload(f, target, source))) flashToast(t('e2e.upload.streaming_unsupported'));
        else if (into.root) void e2eNews.say(into.root, 'saved', wireJoin(target, f.name));
        continue;
      }
      // Anything above the chunk size goes on the STAGED path: chunked into
      // filex's own staging area, resumable across a dropped connection and — via
      // the bookmark in lib/uploadResume — across a reloaded tab. It works on
      // every driver, unlike the S3-presigned path it replaced. Small files keep
      // the single-POST fast path, and a server that has no staged path at all
      // falls back to it too.
      if (chunked.shouldChunk(f)) {
        const pending = chunked.resumableFor(target, f);
        if (pending) {
          // Say so. An upload that silently starts over looks identical to one
          // that never happened, which is precisely the complaint.
          flashToast(
            t('upload.resuming', {
              name: e2eUploadNames.get(f) ?? f.name,
              percent: f.size > 0 ? Math.round((pending.offset / f.size) * 100) : 0,
            }),
          );
        }
        if (await chunkedUpload(f, target)) {
          if (into.root) void e2eNews.say(into.root, 'saved', wireJoin(target, f.name));
          continue;
        }
      }
      await legacyUpload(f, target);
      if (into.root) void e2eNews.say(into.root, 'saved', wireJoin(target, f.name));
    }
  } finally {
    if (own) uploadsWaiting.delete(waiting);
    publishUploadsWaiting();
  }
  if (opts.reload !== false) await load();
}

/**
 * #455 — files a host hands the explorer to upload: the phone app's share
 * target, the desktop app's planned "Send to filex" (task #241). Before 0.70
 * there was no such door, and the phone app's proof of concept faked a drop
 * onto the explorer to reach this upload.
 *
 * `path` is the folder, qualified (`docs://reports`) or as the explorer
 * speaks it (`docs/reports`); left out, the folder on screen. A folder that
 * is not on screen is opened as well, so the person sees where the files go;
 * the upload does not depend on it (placeForUpload): it goes to `path`
 * wherever they browse meanwhile. The rules of the folder the files go INTO
 * apply, not those of the one that happened to be open: write permission and
 * read-only storages, and an encrypted folder encrypts them, or refuses them
 * while it is locked.
 *
 * The explorer's own upload: one file after another, chunked and resumable
 * above the chunk size, progress and "File 3 of 5" in the operations center,
 * the server's quota and name answers said as they are for a picked file.
 * Resolves `true` once every file has had its turn (one that failed is said
 * on screen like any other), `false` when nothing was sent: no files, a
 * folder that could not be opened, one that cannot take files here (the
 * drives root, a view, Trash, read-only), or a locked encrypted folder.
 */
async function uploadFilesFromHost(files: Iterable<File> | ArrayLike<File>, path?: string): Promise<boolean> {
  const list = Array.from(files as ArrayLike<File>).filter((f): f is File => f instanceof File);
  if (list.length === 0) return false;
  await firstLoad;
  const asked = typeof path === 'string' ? path.trim() : '';
  if (!asked && (atVirtualRoot.value || trashMode.value)) {
    flashToast(t('upload.no_folder'));
    return false;
  }
  const place = await placeForUpload(asked || currentPath.value);
  if ('refused' in place) {
    flashToast(place.refused);
    return false;
  }
  if (asked) showUploadPlace(place.path);
  await uploadFiles(list, place.path, { into: place.into });
  return true;
}

/** Where files go, settled once: the folder's address, and what it is
 *  (lib/uploadDestination; left out for a vault, which has an upload of its
 *  own). */
interface UploadPlace {
  path: string;
  into?: UploadDestination;
}

/**
 * Whether a host's files may go into `folder`, asked about THAT folder and
 * answered in full before anything is sent: its listing says the level, the
 * read-only storage and the encrypted folder it is in, and the server is
 * waited for where the role is held per folder.
 *
 * ⚠ Nothing here is read from the folder on screen. A per-folder permission
 * is not known yet when a listing lands (permHeldAt starts the question and
 * says no meanwhile), and the person may click into another folder while this
 * one is being read.
 */
async function placeForUpload(folder: string): Promise<UploadPlace | { refused: string }> {
  let wire = qualify(folder);
  if (rootFloor) {
    // Confined to a folder: what is above it is that folder, as load() has it.
    const p = paneToUser(wire).replace(/^\/+|\/+$/g, '');
    if (p !== rootFloor && !p.startsWith(rootFloor + '/')) wire = qualify(rootFloor);
  }
  if (!wire.includes('://')) return { refused: t('upload.no_folder') };
  await ownPermissionsAsked;
  const mayCreate = async (at: string) => {
    if (!heldPermissions.value || !heldByFolder.value?.includes('files.create')) return permHeld('files.create');
    // A question that fails is the server's to answer at the upload.
    return api.allowedAt([at], ['files.create']).then((a) => a[0]?.includes('files.create') ?? false, () => true);
  };
  const readOnly = { refused: t('toast.read_only_here') };
  const locked = { refused: t('e2e.upload.locked') };
  const vaultRoot = vault.rootOf(wire);
  if (vaultRoot) {
    if (!vault.isOpen(vaultRoot)) return locked;
    if (vault.strips[vaultRoot]?.readOnly || !permCanEdit(vault.permOf(vaultRoot) || '')) return readOnly;
    return (await mayCreate(vaultRoot)) ? { path: wire } : readOnly;
  }
  let resp: ManagerResponse;
  try {
    resp = await api.index(wire);
  } catch (err) {
    emit('error', { message: (err as Error).message, context: { op: 'upload', path: wire } });
    const status = (err as { status?: number }).status;
    return { refused: status === 404 || status === 403 ? t('upload.folder_gone') : (err as Error).message };
  }
  let into: UploadDestination;
  try {
    into = destinationOf(resp);
  } catch (err) {
    // The server could not tell whether it is encrypted: nothing goes there.
    emit('error', { message: (err as Error).message, context: { op: 'upload', path: wire } });
    return { refused: t('upload.failed', { name: folderLabelOf(paneToUser(wire)) }) };
  }
  if (into.vault) return locked;
  if (into.readOnly || !permCanEdit((resp.perm as string) || '') || !(await mayCreate(wire))) return readOnly;
  if (into.root && !e2eRing.has(into.root)) return locked;
  return { path: wire, into };
}

/** Opens the folder a host's files go to, unless it is the one on screen. */
function showUploadPlace(wire: string): void {
  const folder = paneToUser(wire);
  if (folder !== currentPath.value || atVirtualRoot.value || trashMode.value) void load(folder);
}

/* The desktop app's "Send to filex": files a host hands over without knowing
 * where they go. The folder chooser is the one Move and Copy use. */
const sendAsk = ref<HostSend | null>(null);
const sendAskBusy = ref(false);
/** The chosen folder cannot take them: said in the question, which stays. */
const sendRefused = ref<{ path: string; text: string } | null>(null);
let sendAnswer: ((dest: string | null | undefined) => void) | null = null;

/**
 * Asks where a host's files go, then uploads them there: the chosen folder is
 * opened, so the person sees them arrive, and its rules apply
 * (placeForUpload) - a folder that cannot take them is said in the question,
 * and nothing of the selection is lost. Files and whole folders, through the
 * upload a drop takes. A call while a question is open takes its place: the
 * same selection, with more of it.
 */
async function sendFilesFromHost(send: HostSend): Promise<HostSendOutcome> {
  await firstLoad;
  while (sendAskBusy.value) {
    await new Promise<void>((resolve) => {
      const stop = watch(sendAskBusy, (busy) => {
        if (busy) return;
        stop();
        resolve();
      });
    });
    // What was picked may have gone with the send that was in the way.
    const names = send.current ? await send.current() : send.names;
    if (!names) return 'replaced';
    send = { ...send, names };
  }
  if (send.signal?.aborted) return 'cancelled';
  sendAnswer?.(undefined);
  sendAsk.value = markRaw(send);
  sendRefused.value = null;
  // The host takes the question back (its window was closed on it).
  const withdraw = () => {
    if (sendAsk.value === send && !sendAskBusy.value) sendAnswer?.(null);
  };
  send.signal?.addEventListener('abort', withdraw);
  try {
    let place: UploadPlace;
    for (;;) {
      const dest = await new Promise<string | null | undefined>((resolve) => {
        sendAnswer = resolve;
      });
      if (dest === undefined) return 'replaced';
      if (dest === null) {
        sendAnswer = null;
        sendAsk.value = null;
        return 'cancelled';
      }
      sendRefused.value = null;
      sendAskBusy.value = true;
      const at = await placeForUpload(dest);
      if (!('refused' in at)) {
        place = at;
        break;
      }
      sendRefused.value = { path: dest, text: at.refused };
      sendAskBusy.value = false;
      if (send.signal?.aborted) {
        sendAnswer = null;
        sendAsk.value = null;
        return 'cancelled';
      }
    }
    sendAnswer = null;
    let tree: DroppedTree | null;
    try {
      // Without `into` it is an open vault (placeForUpload).
      tree = await send.load({ encrypted: !place.into || !!place.into.root });
    } catch (err) {
      sayUnsent(send.names);
      emit('error', { message: (err as Error).message, context: { op: 'upload' } });
      return 'refused';
    } finally {
      sendAsk.value = null;
      sendAskBusy.value = false;
    }
    if (!tree) return 'cancelled';
    showUploadPlace(place.path);
    await uploadTree(await settleTwins(tree, place.path), place.path, place.into ?? null);
    return 'sent';
  } finally {
    send.signal?.removeEventListener('abort', withdraw);
  }
}

/**
 * Two files of one name picked in different folders (a search result) would
 * go to one place, the second on top of the first: each further one is asked
 * about, with the free name it would go up as.
 */
async function settleTwins(tree: DroppedTree, target: string): Promise<DroppedTree> {
  const key = (dir: string, name: string) => `${dir}/${name}`.normalize('NFC').toLowerCase();
  const taken = new Set(tree.files.map((f) => key(f.dir, f.file.name)));
  const seen = new Set<string>();
  const files: DroppedTree['files'] = [];
  const unreadable = [...tree.unreadable];
  for (const f of tree.files) {
    if (!seen.has(key(f.dir, f.file.name))) {
      seen.add(key(f.dir, f.file.name));
      files.push(f);
      continue;
    }
    let n = 2;
    while (taken.has(key(f.dir, numberedName(f.file.name, n)))) n++;
    const suggested = numberedName(f.file.name, n);
    const folder = folderLabelOf(paneToUser(f.dir ? wireJoin(target, f.dir) : target));
    if (await askTakenName({ name: f.file.name, folder, suggested, twin: true })) {
      taken.add(key(f.dir, suggested));
      seen.add(key(f.dir, suggested));
      files.push({ dir: f.dir, file: new File([f.file], suggested, { type: f.file.type, lastModified: f.file.lastModified }) });
    } else unreadable.push(f.dir ? `${f.dir}/${f.file.name}` : f.file.name);
  }
  return { dirs: tree.dirs, files, unreadable };
}

/** What a send or a drop left out, by name: one row of the operations center
 *  that stays until it is dismissed, not one passing toast each. `why` is
 *  what the toast says of a single one whose reason is known: a count alone
 *  leaves the person to open the row for it. */
let unsentRows = 0;
function sayUnsent(names: string[], why = ''): void {
  if (names.length === 0) return;
  const shown = names.slice(0, UNSENT_SHOWN);
  if (names.length > shown.length) shown.push(t('upload.unsent_more', { count: names.length - shown.length }));
  const summary = t('upload.unsent', { count: names.length });
  opsCenter.sync('unsent', [
    {
      input: { id: ++unsentRows, kind: 'upload', name: summary, percent: null, status: 'error', error: t('upload.unsent_why'), errorDetail: shown.join('\n') },
    },
  ]);
  flashToast((names.length === 1 && why) || summary);
}
const UNSENT_SHOWN = 200;

const sendTitle = computed(() => {
  const names = sendAsk.value?.names ?? [];
  return names.length === 1 ? t('destpicker.title.send_named', { name: names[0]! }) : t('destpicker.title.send', { count: names.length });
});

function onSendAccount(id: string) {
  if (id !== sendAsk.value?.account) sendAsk.value?.onAccount?.(id);
}

/** Each running upload batch - an `uploadFiles` call, or a whole dropped
 *  tree: its files not started yet, and how many it was made of (#144). */
const uploadsWaiting = new Set<UploadBatch>();

function publishUploadsWaiting() {
  opsCenter.setBacklog('upload', backlogOf(uploadsWaiting));
}

/**
 * #94 — what was dropped from the operating system, uploaded into `target`
 * (the folder on screen when it was dropped). Files alone take the ordinary
 * upload, exactly as before. A folder is walked and made again here, empty
 * folders included (lib/dropUpload): in a vault through the vault's own folder
 * upload (`webkitRelativePath`, one change), everywhere else folder by folder
 * through createFolderAt and uploadFiles, so an encrypted folder encrypts what
 * lands below it the way it encrypts a picked file. That is asked for every
 * folder of the tree, not for the one it was dropped on.
 */
async function uploadDrop(sources: DropSource[], target: string, dropped: File[] = []) {
  // Read with the target, in the drop handler's own turn (nothing awaited yet).
  const onScreen = destinationOnScreen(target);
  const hostPlace = hostUploadPlace();
  const tree = await readDrop(sources);
  // The files as they were dropped, a folder as one: a file read out of a
  // dropped folder does not say where it lies.
  if (!(await hostConfirmsUpload(dropped, target, onScreen))) return;
  // #555 - the host may take it, folders and all: when nothing of it lands in
  // an encrypted folder, one below the screen that was never opened included.
  // ⚠ Asked here and not in uploadTree: what the host itself hands over
  // (sendFilesFromHost) goes through that one, and would come back to it.
  if (tree.files.length + tree.dirs.length > 0 && !onScreen?.root && hostPlace.open && props.config.startUpload) {
    const upload = uploadOfTree(target, tree);
    if (!(await treeReachesEncrypted(target, tree.dirs, api.index)) && hostTakesUpload(upload, hostPlace)) {
      sayUnsent(tree.unreadable);
      return;
    }
  }
  await uploadTree(tree, target, onScreen);
}

/**
 * Folders and files into `target`: a drop (uploadDrop), or what a host sends
 * (sendFilesFromHost). `into` is what is known of `target` already, settled
 * with it; the tree is many uploads over time, and each is encrypted for the
 * folder IT lands in, whatever is on screen by then.
 */
async function uploadTree(tree: DroppedTree, target: string, into: UploadDestination | null) {
  const unsent = [...tree.unreadable];
  if (tree.dirs.length === 0) {
    sayUnsent(unsent);
    await uploadFiles(tree.files.map((f) => f.file), target, { into: into ?? undefined });
    return;
  }
  const vaultRoot = vault.rootOf(target);
  if (vaultRoot) {
    if (!vault.isOpen(vaultRoot)) {
      flashToast(t('e2e.upload.locked'));
      return;
    }
    const files = tree.files.map(({ file, dir }) => (dir ? withRelativePath(file, `${dir}/${file.name}`) : file));
    if (files.length > 0) await vault.upload(target, files);
    for (const dir of emptyDirs(tree)) {
      const cut = dir.lastIndexOf('/');
      await vault.mkdir(cut === -1 ? target : wireJoin(target, dir.slice(0, cut)), dir.slice(cut + 1));
    }
    sayUnsent(unsent);
    return;
  }
  // Where each folder of the tree lands (lib/uploadDestination). A folder of
  // that name may be there already, and be encrypted: what goes below it is
  // encrypted with ITS key, or not sent at all. No folder is made in one that
  // is locked either: its name would go to the server in plaintext.
  const stop = (why: string) => {
    sayUnsent(unsent);
    flashToast(why);
  };
  const places = new Map<string, UploadDestination>();
  try {
    places.set(target, into?.root ? into : destinationOf(await api.index(target)));
  } catch (err) {
    stop(t('upload.failed', { name: tree.dirs[0]! }));
    emit('error', { message: (err as Error).message, context: { op: 'upload', file: tree.dirs[0]! } });
    return;
  }
  if (places.get(target)!.readOnly) {
    stop(t('toast.read_only_here'));
    return;
  }
  /** Nothing is sent into an encrypted folder or a vault that is not open. */
  const open = (place: UploadDestination): UploadDestination => {
    if (place.root && !(place.vault ? vault.isOpen(place.root) : e2eRing.has(place.root))) throw new DestinationLocked(place.root);
    return place;
  };
  try {
    open(places.get(target)!);
  } catch {
    stop(t('e2e.upload.locked'));
    return;
  }
  const mkdir = async (at: string, name: string): Promise<string> => {
    const parent = open(places.get(at)!);
    const there = wireJoin(at, trimName(name));
    const place = open(await destinationIn(parent, trimName(name), () => api.index(there)));
    let made = there;
    if (parent.vault) {
      if (!vault.rows(there) && !(await vault.mkdir(at, name))) throw new Error('the vault did not make the folder');
    } else if (!place.vault && !parent.names?.has(trimName(name))) {
      // One that is there needs no making: its listing was the request.
      made = await createFolderAt(at, name, parent.root ?? '');
    }
    places.set(made, place);
    return made;
  };
  // #144 - the whole tree is one batch: "File 7 of 40" across its folders,
  // and its time left counts the folders still to come. A folder's files
  // leave the batch as each starts, and every one of them once its call ends
  // (sent, refused or stopped), so nothing is counted as still to come for
  // ever; files under a folder that could not be made leave it at once.
  const batch = createUploadBatch(tree.files.map((f) => f.file));
  const settle = (files: File[]) => {
    for (const f of files) takeFromBatch(batch, f);
    publishUploadsWaiting();
  };
  uploadsWaiting.add(batch);
  publishUploadsWaiting();
  let why = '';
  try {
    await uploadDroppedTree(tree, target, {
      mkdir,
      upload: async (files, at) => {
        try {
          // Locked since its folder was made: said with what was not sent.
          const place = open(places.get(at)!);
          await uploadFiles(files, at, { reload: false, batch, into: place });
        } finally {
          settle(files);
        }
      },
      failed: (rel, err) => {
        const locked = err instanceof DestinationLocked ? t('e2e.upload.locked_part', { name: rel }) : '';
        unsent.push(locked || rel);
        why = locked || t('upload.failed', { name: rel });
        emit('error', { message: (err as Error).message, context: { op: 'upload', file: rel } });
      },
      skipped: settle,
    });
  } finally {
    uploadsWaiting.delete(batch);
    publishUploadsWaiting();
  }
  sayUnsent(unsent, why);
  await load();
}

async function legacyUpload(file: File, dest?: string) {
  // Register a progress row so the corner badge tracks the upload — large files
  // fall back here from the chunked path, and previously showed no progress at
  // all (the chunked placeholder was removed on init failure and the legacy
  // POST tracked nothing, so the badge vanished mid-upload).
  const id = newId();
  const target = dest ?? qualify(currentPath.value);
  uploadJobs.value = [
    ...uploadJobs.value,
    { id, file, displayName: e2eUploadNames.get(file), path: target, totalBytes: file.size, uploadedBytes: 0, percent: 0, status: 'uploading', cancel() {} },
  ];
  const patch = (p: Partial<UploadJob>) => {
    const idx = uploadJobs.value.findIndex((j) => j.id === id);
    if (idx === -1) return;
    const next = [...uploadJobs.value];
    next[idx] = { ...next[idx], ...p };
    uploadJobs.value = next;
  };
  try {
    await api.uploadMultipart(target, [file], (percent) => {
      patch({ percent, uploadedBytes: Math.round((percent / 100) * file.size) });
      emit('upload-progress', { uploadId: id, percent, done: percent >= 100 });
    });
    patch({ percent: 100, uploadedBytes: file.size, status: 'done' });
    emit('upload-progress', { uploadId: id, percent: 100, done: true });
  } catch (err) {
    // Tell the USER, not just the embedding app. `emit('error')` alone left a
    // standalone deployment silent: the progress bar ran to 100% (the bytes
    // do go out — the server rejects them afterwards), the row flipped to an
    // error state carrying no message, and nothing else appeared. A multi-tenant deployment lost
    // ten days of uploads to that silence (H2, 2026-08-05).
    const message = (err as Error).message;
    patch({ status: 'error', error: message });
    flashToast(t('upload.failed', { name: file.name }));
    emit('error', {
      message,
      context: { op: 'upload', file: file.name },
    });
  }
}

/**
 * Attempt a staged (chunked, resumable) upload. Returns `true` when it was
 * handled — including when it failed — and `false` ONLY when this server has no
 * staged path at all, so the caller may fall back to the single-POST upload.
 *
 * ⚠ The old version fell back on ANY error, which was harmless while the
 * chunked path was S3-only and failed at init. It is not harmless now: a staged
 * upload that dies at 90 % has bytes on the server and a bookmark to resume
 * from, and quietly re-POSTing the whole file would throw both away — the
 * "starts from zero" behaviour this change exists to remove. A real failure is
 * shown to the user instead, and picking the same file again continues it.
 */
async function chunkedUpload(file: File, dest?: string, source?: UploadSource /* wiring:e2 stream */): Promise<boolean> {
  // Register the progress row LAZILY — only once `begin` succeeded and bytes are
  // actually moving. A server with no staged path then shows no badge at all,
  // so the fallback's own badge is the only one the user sees (no
  // appear-then-vanish flicker).
  const id = newId();
  let registered = false;
  const patch = (job: UploadJob) => {
    if (!registered) {
      uploadJobs.value = [...uploadJobs.value, { ...job, id, displayName: e2eUploadNames.get(file) } as UploadJob];
      registered = true;
      return;
    }
    const idx = uploadJobs.value.findIndex((j) => j.id === id);
    if (idx !== -1) {
      const next = [...uploadJobs.value];
      next[idx] = { ...job, id, displayName: e2eUploadNames.get(file) } as UploadJob;
      uploadJobs.value = next;
    }
  };
  const target = dest ?? qualify(currentPath.value);
  try {
    await chunked.uploadFile({
      path: target,
      file,
      source /* wiring:e2 stream */,
      onProgress: (job) => {
        if (!registered && job.status !== 'uploading' && job.uploadedBytes <= 0) return;
        patch(job);
        emit('upload-progress', {
          uploadId: job.uploadId ?? id,
          percent: job.percent,
          done: job.status === 'done',
        });
      },
    });
    return true;
  } catch (err) {
    if (isStagedUnsupported(err)) {
      if (registered) uploadJobs.value = uploadJobs.value.filter((j) => j.id !== id);
      return false;
    }
    const message = (err as Error).message;
    if (!registered) {
      uploadJobs.value = [
        ...uploadJobs.value,
        {
          id,
          file,
          displayName: e2eUploadNames.get(file),
          path: target,
          totalBytes: file.size,
          uploadedBytes: 0,
          percent: 0,
          status: 'error',
          error: message,
          cancel() {},
        } as UploadJob,
      ];
      registered = true;
    }
    flashToast(t('upload.failed', { name: e2eUploadNames.get(file) ?? file.name }));
    emit('error', { message, context: { op: 'upload', file: file.name } });
    return true;
  }
}

const dragCounter = ref(0);
const dragOver = ref(false);

/* isExternalFileDrag (lib/dragOut) — files dragged in from the operating
   system, not a row of ours, not the desktop app's own OS drag, not a
   browser image drag. Moved there for #230, which asks it too. */

function onDragEnter(ev: DragEvent) {
  if (!isExternalFileDrag(ev)) return;
  ev.preventDefault();
  dragCounter.value++;
  dragOver.value = true;
}
function onDragLeave() {
  dragCounter.value = Math.max(0, dragCounter.value - 1);
  if (dragCounter.value === 0) dragOver.value = false;
}
function onDragOver(ev: DragEvent) {
  /* wiring:d1 — internal drags must be droppable on the root body too, so that
     dropping from the split pane onto the main pane's EMPTY SPACE works (the
     origin can't be read during dragover — the decision is made at drop time;
     a same-folder drop stays a no-op). */
  if (hasInternalDrag(ev)) {
    ev.preventDefault();
    return;
  }
  /* /wiring:d1 */
  if (isExternalFileDrag(ev)) {
    ev.preventDefault();
  }
}
function onDropUpload(ev: DragEvent) {
  /* wiring:d1 — dropping from the split pane onto the main pane's empty space
     = transfer into the current folder (items from the same folder stay a
     no-op, so the old behaviour is preserved). */
  if (hasInternalDrag(ev)) {
    const d1Origin = internalDragOrigin(ev) || '';
    const d1Here = qualify(currentPath.value);
    const d1Items = internalDragItems(ev);
    if (d1Items && d1Origin && d1Here && d1Origin !== d1Here && !trashMode.value && canWriteHere.value) {
      ev.preventDefault();
      dragCounter.value = 0;
      dragOver.value = false;
      endNativeDrag();
      cancelShellDrag();
      void transferItems(d1Items.map((i) => i.path), d1Here, d1Origin);
      return;
    }
  }
  /* /wiring:d1 */
  // Internal row drag — nothing to do here, the row drop handler
  // in GridView/ListView already resolved the move.
  if (hasInternalDrag(ev)) {
    dragCounter.value = 0;
    dragOver.value = false;
    endNativeDrag();
    cancelShellDrag();
    return;
  }
  // Browser-internal image drag without real files — bail before
  // we accidentally synthesise an upload from a 0-length file list
  // (some browsers populate `files` with zero-byte placeholders).
  if (!isExternalFileDrag(ev)) {
    dragCounter.value = 0;
    dragOver.value = false;
    return;
  }
  ev.preventDefault();
  dragCounter.value = 0;
  dragOver.value = false;
  // Without the server: copied into the kept folder, a dropped folder whole.
  if (offlineShown.value) {
    void offlineAdd(droppedAsOne(ev.dataTransfer), qualify(currentPath.value));
    return;
  }
  // RBAC: block drag-drop upload where the user can't write.
  if (!canUploadHere.value) {
    flashToast(t('toast.read_only_here'));
    return;
  }
  // #94 — taken NOW, before anything awaits: once the event is over the
  // DataTransfer is empty. A dropped folder is its entry (walked later), never
  // the File `files` holds for it (Safari's zip of it, Firefox's empty file,
  // Chromium's placeholder that does not upload).
  const sources = takeDrop(ev.dataTransfer);
  if (sources.length === 0) return;
  void uploadDrop(sources, qualify(currentPath.value), droppedAsOne(ev.dataTransfer));
}

function onWindowDragOver(ev: DragEvent) {
  if (ev.dataTransfer?.types.includes('Files')) ev.preventDefault();
}
function onWindowDrop(ev: DragEvent) {
  const root = rootEl.value;
  const target = ev.target as Node | null;
  if (root && target && !root.contains(target)) {
    ev.preventDefault();
  }
}
onMounted(() => {
  window.addEventListener('dragover', onWindowDragOver);
  window.addEventListener('drop', onWindowDrop);
  window.addEventListener('pointerup', onGlobalPointerUp);
  window.addEventListener('blur', onGlobalPointerUp);
  /* wiring:f1 — while the shell prepares, say "preparing" exactly once; a
     toast per file would show noise rather than progress. The finish is
     announced by the 'ready' toast (prepareDragOut). */
  dragOut.value?.onProgress?.((p) => {
    // Work that happens AFTER the drop (the placeholder path) is always
    // announced — the user dropped a file into a folder and has a right to
    // know what happened there. Silence only applies to the pre-preparation
    // nobody asked for. What is said is lib/dragOut's sayDragProgress.
    if (!p) return;
    // A preparation the panel shows ends there too, whoever took its place.
    if (p.dropped || !dragOutQuiet || p.error === 'drop_not_found' || (p.finished && transfers.dragging())) {
      transfers.drag(p.error && p.error !== 'cancelled' ? { ...p, error: dragErrorText(p.error, t) } : p, { cancel: dragOut.value?.stop, retry: dragOut.value?.retry });
    }
    const say = sayDragProgress(p, { quiet: dragOutQuiet, stoppable: !!dragOut.value?.stop, t });
    if (!say) return;
    if (say.kind === 'clear') {
      if (toast.value?.source === 'drag-out') dismissToast();
      return;
    }
    /* ⚠ The drag's line, and only when the slot is empty or holds that line
     * (lib/toastSlot): the shell reports once per file written, and each
     * report used to replace whatever was on screen — an 8 s Undo, a refusal
     * — within milliseconds. Progress that finds the slot taken is dropped
     * (the next report repaints it once the slot is free); the last word waits
     * for the slot instead. */
    if (say.kind === 'flash') {
      // A failure stays up long enough to be read; "Stopped" is an answer.
      const ms = (p.error && p.error !== 'cancelled') || p.incomplete || p.locked || p.offline ? ERROR_TOAST_MS : FLASH_TOAST_MS;
      if (slotTakenBy(toast.value, 'drag-out', 'end')) {
        dragEndWaiting = null;
        showToast({ message: say.message, source: 'drag-out' }, ms);
      } else {
        dragEndWaiting = { message: say.message, ms };
      }
      return;
    }
    if (!slotTakenBy(toast.value, 'drag-out', 'hold')) return;
    dragEndWaiting = null;
    // Held until the next report replaces it — the filling-in is still going.
    // Stop is a plain action: "Stopping…", then "Stopped", nothing read again.
    showToast(
      say.stoppable
        ? {
            message: say.message,
            actionLabel: t('dragout.stop'),
            action: () => dragOut.value?.stop?.(),
            after: { kind: 'plain', running: t('dragout.stopping'), done: t('dragout.stopped') },
            source: 'drag-out',
          }
        : { message: say.message, source: 'drag-out' },
      STICKY_TOAST_MS,
    );
  });
});
/* wiring:f1 — an OS drag never fires 'dragend' for us (the HTML5 drag never
   started). We drop the record when the mouse is released; otherwise the next
   ordinary drag would think it was carrying the previous selection. */
function onGlobalPointerUp(ev: Event) {
  if (dragOutStarting && ev.type === 'pointerup') {
    // Let go while the shell was still waiting for the files: the OS never
    // took the drag, so no drop event follows. Over one of our own folders it
    // is the drop it looked like; anywhere else the shell is told that there
    // is nothing left to drag.
    dragOutStarting = false;
    const at = ev.composedPath()[0];
    if (at instanceof Element && activeNativeDrag()) {
      const { clientX, clientY } = ev as PointerEvent;
      at.dispatchEvent(new DragEvent('drop', {
        bubbles: true, cancelable: true, composed: true, clientX, clientY, dataTransfer: new DataTransfer(),
      }));
    }
    void Promise.resolve(dragOut.value?.release?.()).catch(() => undefined);
  }
  if (activeNativeDrag()) {
    endNativeDrag();
    // The drop MAY NOT have landed in our own window; only our own drop paths
    // cancel the shell's watch (onDropUpload / onItemDropInto).
  }
}

/** The drag ended inside the app: the shell should stop waiting for a drop. */
function cancelShellDrag() {
  if (dragOut.value?.cancel) void Promise.resolve(dragOut.value.cancel()).catch(() => undefined);
}

onBeforeUnmount(() => {
  window.removeEventListener('dragover', onWindowDragOver);
  window.removeEventListener('drop', onWindowDrop);
  window.removeEventListener('hashchange', onHashChange);
  window.removeEventListener('pointerup', onGlobalPointerUp);
  window.removeEventListener('blur', onGlobalPointerUp);
});

/** Rows drawn dimmed, as not-there-for-long: a cut waiting for its paste,
 *  and a Trash entry a permanent delete is on its way for. By row key
 *  (lib/rowKey), as the selection is: in the Trash a path is not one row. */
const clippedPaths = computed<Set<string>>(() => {
  const out = new Set<string>(clipboard.value.mode === 'cut' ? clipboard.value.items.map((n) => rowKeyOf(n)) : []);
  if (trashMode.value && trashPurging.value.size) {
    for (const n of files.value) {
      const id = (n as { id?: number }).id;
      if (typeof id === 'number' && trashPurging.value.has(id)) out.add(rowKeyOf(n));
    }
  }
  return out;
});

// --------------------------------------------------------------------
// Item drag&drop move
// --------------------------------------------------------------------

/**
 * pane:p1 — a drag started in one of the panes.
 *
 * `FilePane` has already written the payload both panes must agree on: the
 * internal MIME, the ORIGIN directory (which is what lets a cross-pane move be
 * undone) and the plain-text fallback. This is the part only the host knows —
 * the desktop shell's OS drag and the browser's own `DownloadURL` hand-off —
 * and wiring it for BOTH panes rather than only the left one is a capability
 * the right-hand pane gains simply by being the same pane.
 *
 * ⚠ `pane` decides two things and nothing else: whose selection is being
 * dragged, and which directory the drag says it came from. Everything below
 * that point is identical, which is the reason there is one function.
 */
/**
 * pane:p1 — a row was clicked in one of the panes. Both panes reach the SAME
 * Ctrl/Shift semantics (`useSelection.click`), which is the point: the
 * right-hand pane used to keep a plain Set in which Shift behaved as Ctrl, so
 * a range-select worked on one side of the split and not the other.
 */
function onPaneClickRow(
  pane: 'main' | 'split',
  n: FileNode,
  mod: { ctrl: boolean; shift: boolean },
) {
  (pane === 'split' ? splitSelection : selection).click(rowKeyOf(n), mod);
}

function onPaneItemDragStart(pane: 'main' | 'split', node: FileNode, ev: DragEvent) {
  if (!ev.dataTransfer) return;
  if (node.basename === '.trash') {
    ev.preventDefault();
    return;
  }
  const sel = pane === 'split' ? splitSelection.nodes.value : selection.nodes.value;
  const dirWire =
    pane === 'split' ? qualify(splitPaneRef.value?.getPath() ?? '') : qualify(currentPath.value);
  const chosen = sel.some((n) => rowKeyOf(n) === rowKeyOf(node)) ? sel : [node];
  // The rows themselves (paths qualified): each says whether it may leave the
  // window (`encrypted` / `e2e_root` / `vault_root`, #243).
  const rows = chosen.filter((n) => !clippedPaths.value.has(rowKeyOf(n))).filter((n) => n.basename !== '.trash');
  if (rows.length === 0) return;
  // The pane's own folder: a row listed inside an encrypted folder or a vault
  // does not always say so itself (a subfolder's row), the listing does.
  handDragOut(ev, rows, dirWire, node.mime_type, paneInEncrypted(pane));
}

/**
 * Hand a drag to whatever can carry it out of this window.
 *
 * #47 — ONE function for a listing row and a ⌘K search hit, so a hit drags
 * out exactly the way the same file's row does. `origin` is the folder the
 * rows came from: set, the drag is ALSO an internal one (dropped on a folder
 * inside filex it is a move); null, it only goes out (a palette hit — the
 * palette covers the listing, so there is nowhere inside to drop it).
 * `paneEncrypted`: the rows were listed inside an encrypted folder or a vault
 * (the pane's own listing says it; a hit has none and says false).
 */
function handDragOut(
  ev: DragEvent,
  rows: DragOutRow[],
  origin: string | null,
  mime: string | undefined,
  paneEncrypted: boolean,
): void {
  /* wiring:f1 — drag-out (to the desktop / another application).
     When a shell is present the drag is ALWAYS an OS drag: folders and
     multi-selections land as REAL files, one by one, with NO SIZE LIMIT.
     If the bytes are ready, real files are handed over; if not, the shell
     hands over an empty "placeholder", finds out where it was dropped and
     downloads THERE (see desktop/src/dropwatch.ts). If the drop lands INSIDE
     the app the drag is still a server-side move — the payload stays with us —
     and the shell is told to "give up" so it doesn't watch the drives for
     nothing. */
  /* wiring:e2, #243 — a row inside an encrypted folder or a vault is never
     handed to the OS: the bytes behind its URL are ciphertext, and the OS
     would save them under the plaintext name as if they were the document (a
     vault row's path IS its plaintext name). The ROW says it, wherever it is
     listed - a ⌘K hit or a row on Recent sits in an encrypted folder while a
     plain one is open (lib/dragOut dragOutItems). The in-app move still works
     (the payload is ours). */
  const items = dragOutItems(rows, { inEncryptedFolder: paneEncrypted });
  if (!items) return;
  if (dragOut.value) {
    ev.preventDefault();
    if (origin !== null) beginNativeDrag(items, origin);
    dragOutStarting = true;
    dragOutQuiet = false;
    void Promise.resolve(dragOut.value.start(items))
      .then((mode) => {
        // A shell that says how the drag went prepares what it lacked itself.
        if (mode === undefined) void prepareDragOut(items);
      })
      .catch((err) => {
        endNativeDrag();
        cancelShellDrag();
        emit('error', { message: (err as Error).message, context: { op: 'drag-out' } });
      })
      .finally(() => {
        dragOutStarting = false;
      });
    return;
  }

  if (items.length > 1 || items[0]?.type === 'dir') {
    archiveDragLinks.attach(ev, items);
    return;
  }

  /* Single file, no shell: the browser's own download path (DownloadURL)
     fetches the file onto the desktop at drop time. Which URL depends on the
     credential. A cookie session hands over the plain download URL — the
     cookie travels with it, and it rides whatever route the embed already
     proxies. A bearer session (the admin SPA) cannot: the download stack
     sends no Authorization header, so it hands over the short-lived link
     minted while the pointer rested on the row (#71). None ready yet — the
     drag simply carries no download; it never waits (see lib/dragOut). */
  if (items.length === 1 && items[0] && ev.dataTransfer) {
    const one = items[0];
    const url = canDownloadUrlDrag(props.config.auth) ? api.downloadUrl(one.path) : dragLinks.take(one.path);
    const payload = url ? downloadUrlPayload(one, url, mime) : null;
    if (payload) ev.dataTransfer.setData('DownloadURL', payload);
  }
}

/* === #71 — a drag-out link for a session the browser cannot sign ========
 *
 * `dragstart` fills the dataTransfer synchronously, and the link is a server
 * round trip, so it is asked for BEFORE the drag: when the pointer comes to
 * rest on a file row and again on the press (lib/dragOut createDragLinks has
 * the rules). One delegated listener pair on the root, the way the middle-
 * click delegation below reads `[data-fe-path]` — every view (list, grid,
 * gallery) and both panes, with nothing added to any of them; the palette's
 * hits say so themselves (`warm-hit`), because they are not listing rows.
 *
 * Only where it is needed: no shell (the desktop app drags through the OS)
 * and a credential the browser cannot carry (a cookie session has the plain
 * URL). A file row's hover is the ONE hover that costs a request. And never
 * for a row in an encrypted folder or a vault (lib/dragOut mayMintDragLink):
 * the drag does not hand one out, and a vault row's path names the file in
 * plaintext.
 *
 * #235 — a folder, or several rows, leave a browser as ONE ZIP behind a link
 * the server mints (lib/dragOut createArchiveDragLinks). That link is asked
 * for only on the PRESS that may start a drag (`onRowPointerPress`, and the
 * palette's press on a hit): never on a hover, never when the selection
 * changes, never on a key. Any session needs it, a cookie one too: there is
 * no plain URL for a folder. Only when the server says it mints one
 * (`capabilities.drag_zip`) and for a selection under its `max_paths`.
 */
const archiveDragSupported = ref(true);
const archiveDragLinks = createArchiveDragLinks((paths) => requestArchiveDragLink(api, paths), {
  maxPaths: () => capabilitiesData.value?.drag_zip?.max_paths,
  onUnsupported: () => {
    archiveDragSupported.value = false;
  },
});
/** Can a folder (or several rows) leave this browser as one ZIP? */
const archiveDragAvailable = computed(
  () => archiveDragSupported.value && !!capabilitiesData.value?.drag_zip?.max_paths,
);
const dragLinksSupported = ref(true);
const dragLinks = createDragLinks((p) => requestFileLink(api, p), {
  onUnsupported: () => {
    dragLinksSupported.value = false;
  },
});
const dragNeedsLink = computed(() => !dragOut.value && !canDownloadUrlDrag(props.config.auth));

function warmDragLink(path: string | null | undefined) {
  if (!path || !dragNeedsLink.value || trashActive.value) return;
  dragLinks.warm(path);
}

function onRowPointerWarm(ev: PointerEvent) {
  if (ev.pointerType === 'touch' || !dragNeedsLink.value) return;
  const host = ev.target as Element | null;
  const el = host && typeof host.closest === 'function' ? host.closest('[data-fe-path]') : null;
  const p = el?.getAttribute('data-fe-path');
  if (!el || !p) return;
  const pane = el.closest('[data-pane]')?.getAttribute('data-pane') === 'split' ? 'split' : 'main';
  const node = (pane === 'split' ? splitDisplayOrder.value : files.value).find((f) => f.path === p);
  if (!node) return;
  // A row inside a selection of several drags them all, as one ZIP (#235):
  // a link to the row alone would go unused.
  const sel = pane === 'split' ? splitSelection : selection;
  if (sel.has(p) && sel.nodes.value.length > 1) return;
  if (mayMintDragLink(node)) warmDragLink(node.path);
}

/** A control inside a row: pressing it is not the start of a drag. */
const ROW_CONTROLS = 'button, input, select, textarea, a[href], [role="checkbox"], [role="menuitem"]';

/**
 * #235 — the press that may start a drag: the rows that drag would carry (the
 * selection when the pressed row is in it, else the row alone, as
 * `onPaneItemDragStart` decides) get their ZIP link asked for. Not a press
 * with a modifier (a selection gesture: the drag would carry other rows), not
 * the other buttons, not a press on a control inside the row (its checkbox,
 * its ⋮). One file asks for nothing here; its own link is `onRowPointerWarm`'s.
 */
function onRowPointerPress(ev: PointerEvent) {
  if (ev.pointerType === 'touch' || ev.button !== 0) return;
  if (ev.ctrlKey || ev.metaKey || ev.shiftKey || ev.altKey) return;
  if (dragOut.value || trashActive.value || !archiveDragAvailable.value) return;
  const host = ev.target as Element | null;
  const el = host && typeof host.closest === 'function' ? host.closest('[data-fe-path]') : null;
  const p = el?.getAttribute('data-fe-path');
  if (!el || !p) return;
  const control = host?.closest(ROW_CONTROLS);
  if (control && control !== el && el.contains(control)) return;
  const pane = el.closest('[data-pane]')?.getAttribute('data-pane') === 'split' ? 'split' : 'main';
  if (paneInEncrypted(pane)) return;
  const node = (pane === 'split' ? splitDisplayOrder.value : files.value).find((f) => f.path === p);
  if (!node) return;
  const sel = pane === 'split' ? splitSelection : selection;
  const chosen = sel.has(rowKeyOf(node)) ? sel.nodes.value : [node];
  const rows = chosen.filter((n) => !clippedPaths.value.has(rowKeyOf(n))).filter((n) => n.basename !== '.trash');
  archiveDragLinks.warm(rows, paneInEncrypted(pane));
}
onMounted(() => {
  rootEl.value?.addEventListener('pointerover', onRowPointerWarm, { passive: true });
  rootEl.value?.addEventListener('pointerdown', onRowPointerWarm, { capture: true, passive: true });
  rootEl.value?.addEventListener('pointerdown', onRowPointerPress, { capture: true, passive: true });
});
onBeforeUnmount(() => {
  rootEl.value?.removeEventListener('pointerover', onRowPointerWarm);
  rootEl.value?.removeEventListener('pointerdown', onRowPointerWarm, { capture: true });
  rootEl.value?.removeEventListener('pointerdown', onRowPointerPress, { capture: true });
});

/* === wiring:f1 — drag-out preparation ===
 *
 * The bytes have to be on disk BEFORE the drag starts (the OS copies from the
 * path at drop time), so preparation is a separate step. When it finishes the
 * user is told "ready"; the second drag is now an OS drag and starts
 * instantly. For files kept on this computer (synced) preparation finishes
 * instantly on the first go too — the copy is already local.
 */
const dragOut = computed(() => props.config.dragOut ?? null);
const dragOutReadyKey = ref('');
const dragOutBusy = ref(false);
/** True while a preparation nobody asked for is running. */
let dragOutQuiet = false;
/** The shell was asked for a drag and the OS does not have it yet. */
let dragOutStarting = false;

/* Small selections are prepared the moment they are SELECTED, because once
   preparation is done the next drag is an OS drag: picking a document and
   dragging it to the desktop therefore works on the FIRST try. The ceiling is
   deliberately low — someone click-browsing shouldn't download a movie on
   every row; anything above the limit is prepared on the first drag and the
   second drag starts instantly. */
const DRAGOUT_PREFETCH_MAX_BYTES = 8 * 1024 * 1024;
const DRAGOUT_PREFETCH_MAX_ITEMS = 10;
let dragOutPrefetchTimer: ReturnType<typeof setTimeout> | undefined;

watch(
  () => selection.selected.value,
  () => {
    if (!dragOut.value) return;
    clearTimeout(dragOutPrefetchTimer);
    const nodes = selection.nodes.value;
    if (nodes.length === 0 || nodes.length > DRAGOUT_PREFETCH_MAX_ITEMS) return;
    // A folder's size isn't known from the listing; rather than guess it, we
    // leave it to the first drag.
    if (nodes.some((n) => n.type !== 'file')) return;
    // wiring:e2 — what the drag would not hand out is not fetched for it
    // either: nothing in a vault is handed to the shell by path (its path is
    // the plaintext name), nothing of an encrypted folder (ciphertext) - the
    // drag's own rule (lib/dragOut dragOutItems, #243).
    const items = dragOutItems(nodes, { inEncryptedFolder: e2eActive.value });
    if (!items) return;
    const total = nodes.reduce((sum, n) => sum + (n.size ?? 0), 0);
    if (total > DRAGOUT_PREFETCH_MAX_BYTES) return;
    dragOutPrefetchTimer = setTimeout(() => void prepareDragOut(items, true), 400);
  },
  { deep: true },
);

async function prepareDragOut(items: DragItem[], quiet = false): Promise<void> {
  const hook = dragOut.value;
  if (!hook || dragOutBusy.value) return;
  const key = dragKey(items);
  if (key === dragOutReadyKey.value) return;
  dragOutBusy.value = true;
  dragOutQuiet = quiet;
  try {
    const res = await hook.prepare(items);
    if (res?.ready) {
      dragOutReadyKey.value = key;
      // The quiet round is triggered by a selection; the user ASKED for
      // nothing, so there's nothing to tell them either. A round that starts
      // from an actual drag does speak up.
      if (!quiet) flashToast(t('dragout.ready'));
    } else if (res?.error && !quiet) {
      flashToast(dragErrorText(res.error, t));
    }
  } catch (err) {
    emit('error', { message: (err as Error).message, context: { op: 'drag-out-prepare' } });
  } finally {
    dragOutBusy.value = false;
    dragOutQuiet = false;
  }
}

/** Moves `sources` into `targetDir`: `queued` (a job of the queue), `done`
 *  (inside the request, without the async endpoint — its Undo toast is up) or
 *  `refused` — the refusal is already said (reportMutationError). */
async function moveSourcesAsync(
  sources: string[],
  targetDir: string,
  opLabel: string,
  originOverride?: string,
): Promise<'queued' | 'done' | 'refused'> {
  try {
    const originWire = originOverride ?? qualify(currentPath.value); /* wiring:d1 — the real source folder for a drag coming from the split pane */
    /* wiring:e2 names — see e2eTransferNamed. */
    const named = await e2eTransferNamed('move', sources, targetDir, originWire);
    if (named) {
      if (named.undo && named.ops.length) {
        opUndo.set(named.ops[named.ops.length - 1].id, { message: t('toast.moved'), fn: named.undo });
      }
      if (named.ops.length) flashToast(t('split.move_queued'));
      selection.clear();
      return 'queued';
    }
    const collides = await movedNamesCollide(sources, targetDir);
    if (api.endpoints.moveAsync) {
      const { op } = await api.moveAsync(sources, targetDir, originWire);
      registerMoveUndo(op.id, sources, targetDir, originWire, collides);
      pendingOps.register(op);
      flashToast(collides ? t('toast.move_kept_both') : t('split.move_queued'));
    } else {
      await api.move(originWire, sources, targetDir);
      await load();
      if (collides) {
        flashToast(t('toast.move_kept_both'));
      } else {
        // Sync move (no async endpoint): offer the reverse move right away.
        const movedPaths = sources.map((p) => wireJoin(targetDir, wireBasename(p)));
        undoToast(t('toast.moved'), async () => {
          await api.move(targetDir, movedPaths, originWire);
        });
      }
    }
    selection.clear();
    return api.endpoints.moveAsync ? 'queued' : 'done';
  } catch (err) {
    reportMutationError(err, { op: opLabel, targetDir });
    return 'refused';
  }
}

async function onItemDropInto(target: FileNode, ev: DragEvent) {
  if (target.type !== 'dir') return;
  const items = internalDragItems(ev);
  if (!items || items.length === 0) return;
  endNativeDrag();
  cancelShellDrag();

  const targetDir = target.path; // qualified
  const sources = items
    .map((i) => i.path)
    // ui-fix — skip items already inside targetDir (parent===target): an
    // in-place drop is a no-op and must not trigger the backend's "copy onto
    // itself" 400.
    .filter((p) => p && p !== targetDir && !targetDir.startsWith(p + '/') && !sameDir(wireParent(p), targetDir));
  if (sources.length === 0) return; // silent no-op (in-place drop)
  await transferItems(sources, targetDir, dndOrigin(ev)); /* wiring:d1 — storage-aware transfer */
}

async function onCrumbDropInto(adapterPath: string, ev: DragEvent) {
  const items = internalDragItems(ev);
  if (!items || items.length === 0) return;
  endNativeDrag();
  cancelShellDrag();

  const targetDir = adapterPath; // already qualified by breadcrumb
  const sources = items
    .map((i) => i.path)
    // ui-fix — an in-place drop onto the breadcrumb (the same folder) is a no-op.
    .filter((p) => p && p !== targetDir && !targetDir.startsWith(p + '/') && !sameDir(wireParent(p), targetDir));
  if (sources.length === 0) return;
  await transferItems(sources, targetDir, dndOrigin(ev)); /* wiring:d1 — storage-aware transfer */
}

function onCancelUpload(job: UploadJob) {
  job.cancel();
}

function onDismissUpload(job: UploadJob) {
  uploadJobs.value = uploadJobs.value.filter((j) => j.id !== job.id);
}

// ------- Breadcrumb -------

function onNavigate(adapterPath: string) {
  // Multi-storage emits empty string for the global "/" crumb. The
  // load() function recognises that as the storage-list virtual root.
  if (multiStorageRoot.value && !adapterPath) {
    void load('');
    return;
  }
  if (multiStorageRoot.value) {
    void load(wireToVirtual(adapterPath));
    return;
  }
  void load(stripAdapter(adapterPath));
}

async function onCopyPath(adapterPath: string) {
  try {
    await navigator.clipboard.writeText(adapterPath);
    flashToast(t('breadcrumb.copy_path'));
  } catch {
    /* no-op */
  }
}

// Auth-headers builder handed to PreviewModal, QuickLook and every viewer.
//
// ⚠⚠ ASYNC on purpose. This used to call `authHeadersSync`, which drops the
// bearer entirely when the embedder supplies a token FUNCTION rather than a
// string — the shape the desktop app uses so the credential is fetched per
// call instead of sitting in the page. The result was an Authorization-less
// request and a 401 on the OnlyOffice config endpoint, the starred list, the
// recently-opened POST and every viewer that fetches its own bytes. Consumers
// must `await` this; the guard test in web/tests/api/authHeaders.test.ts fails
// the build if one forgets.
function buildAuthHeaders(extra: Record<string, string> = {}) {
  return api.authHeaders({ ...extra });
}

/**
 * #494 - the viewer fetches a picture, a PDF, a sound or a film itself when
 * the sign-in is a header the page holds (bearer, basic) and the host does not
 * put it on the elements' requests (`config.mediaRequestsSigned`, the desktop
 * app). An `<img>` cannot carry a header: on the phone app the viewer showed a
 * broken picture. lib/mediaSource.
 */
const viewerFetchesMedia = computed(() => mediaNeedsFetch(props.config.auth, props.config.mediaRequestsSigned));

/** The standalone viewer/editor route the backend serves next to the API. */
const STANDALONE_ROUTE = '/files/edit';

/**
 * Makes a page route absolute against the API host.
 *
 * ⚠ A root-relative route like `/files/edit` is resolved by the browser
 * against the PAGE, not the API — which is right when the explorer is embedded
 * in the same app that serves the route, and wrong for every embed served from
 * a different origin. In the desktop app the page origin is `app://filex`, so
 * "Open in new tab" asked the OS to open `app://filex/files/edit?…`: no handler
 * for that scheme exists, so the click did nothing at all, silently. Measured
 * 2026-08-10.
 */
function absolutePageUrl(base: string): string {
  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(base)) return base; // already absolute
  const api = props.config.apiBase;
  if (!api) return base; // same-origin embed — the browser resolves it correctly
  try {
    return new URL(base, api.endsWith('/') ? api : `${api}/`).toString();
  } catch {
    return base;
  }
}

/**
 * Where the modal's "Open in new tab" / "Edit" buttons should land.
 *
 * ⚠ The DEFAULT route is relative to the server root, so it goes under the API
 * base with the base's path kept (lib/appBase `underApiBase`): the desktop app
 * pointed at `https://example.com/filex` and the admin app under a sub-path
 * (`apiBase: '/filex'`) both used to open `/files/edit` on the host's root.
 * A route the host configured is an address on the host's own terms and keeps
 * the rule above.
 */
const effectiveViewerBaseUrl = computed(() =>
  props.config.viewerBaseUrl
    ? absolutePageUrl(props.config.viewerBaseUrl)
    : underApiBase(props.config.apiBase, STANDALONE_ROUTE),
);

/* === wiring:c1 — tema galerisi ===
 * Selected theme (shared module state, localStorage `filex.theme`) is applied
 * as inline `--fe-*` variables on the explorer root, resolved to the active
 * light/dark variant — plus a mirrored injected stylesheet for the surfaces
 * that re-declare tokens (teleported context menu, modal backdrops). Theme
 * selection is independent from the light/dark mode: the mode only picks
 * WHICH variant of the theme paints. */
const showThemeGallery = ref(false);
const { themeId: activeThemeId, setTheme: setActiveTheme } = useThemeState();
// The light/dark MODE the person looking at it picked in the gallery. 'host'
// (the default) defers to whatever the embedder passed, so no existing embed
// changes appearance until someone actually chooses.
//
// ⚠ Everything that used to read `config.theme` reads `themeMode` instead — a
// choice that only reached the token resolution would leave the root class, the
// modals and the teleported menus painting the OLD mode, which is exactly the
// half-dark UI that bug looks like.
const { themeMode: themeModePref, setThemeMode: setThemeModePref } = useThemeModeState();
const themeMode = computed<ThemeMode>(() =>
  themeModePref.value === 'host' ? props.config.theme || 'auto' : themeModePref.value,
);
/* tablo:t3 — every table under the explorer (its own listing, the connection
 * panels, an archive's or a spreadsheet's preview, an app's list) is the one
 * DataTable, and its column menu and Actions menu teleport to <body>: they
 * learn the language and the mode here, once, instead of from a prop each
 * surface would have to remember to pass (lib/tableEnv). */
provideTableEnv({ locale, theme: themeMode });
// Resolved mode: an explicit choice wins, otherwise the OS preference — the
// same logic variables.css encodes in CSS. The inline root variables beat every
// stylesheet rule, so they must track this resolution at runtime.
const themeOsDark = useSystemDark();
const themeResolvedDark = computed(
  () => themeMode.value === 'dark' || (themeMode.value !== 'light' && themeOsDark.value),
);
watch(
  [activeThemeId, themeResolvedDark, rootEl],
  () => {
    syncThemeStyle(activeThemeId.value);
    if (rootEl.value) applyThemeToEl(rootEl.value, activeThemeId.value, themeResolvedDark.value);
  },
  { immediate: true },
);
onMounted(() => {
  watch(
    [themeMode, themeResolvedDark],
    ([mode, dark]) => emit('theme-change', { mode, dark }),
    { immediate: true },
  );
});
/* === /wiring:c1 === */
/* === wiring:c2 — shortcut settings modal + Space quick-look ===
 * quickLookTarget follows the selection while the peek is open: arrow
 * keys emitted by QuickLook move the selection here, and the watcher
 * below syncs the previewed file. Space toggles (registry action
 * `quicklook`); Enter promotes the peek into the normal open flow. */
const showShortcutSettings = ref(false);
const quickLookOpen = ref(false);
const quickLookTarget = ref<FileNode | null>(null);
/** #145 - the viewer's "Open with <app>" in the Space peek too (QuickLook is
 *  the same viewer): the handlers of the file it shows, and the peek gives
 *  way to the app. */
const quickLookOpenHandlers = computed<OpenHandler[]>(() => openHandlersOf(quickLookTarget.value).on);
function quickLookOpenWith(id: string): void {
  const n = quickLookTarget.value;
  if (!n) return;
  quickLookOpen.value = false;
  openWithTarget.value = n;
  openWithChosen(id, false);
}

function quickLookToggle() {
  if (quickLookOpen.value) {
    quickLookOpen.value = false;
    return;
  }
  const sel = selection.nodes.value;
  const n = sel.length === 1 ? sel[0] : null;
  if (!n || n.type !== 'file' || n.basename === '.trash') return;
  /* wiring:e2 fxe — a peek at a single encrypted file asks for its password. */
  if (isFxeRow(n) && !e2eActive.value && !n.e2e_root) {
    void e2eFiles.open(n);
    return;
  }
  /* wiring:e2 — in an encrypted folder the Space peek decrypts first, then opens */
  if (e2eActive.value) {
    if (!e2eUnlocked.value) return;
    void (async () => {
      try {
        await e2eFetchDecrypted(n);
      } catch {
        flashToast(t('e2e.decrypt_failed'));
        return;
      }
      quickLookTarget.value = n;
      quickLookOpen.value = true;
      void markRecent(n);
    })();
    return;
  }
  /* /wiring:e2 */
  quickLookTarget.value = n;
  quickLookOpen.value = true;
  void markRecent(n);
}

function quickLookNav(delta: number) {
  const onlyFiles = files.value.filter((f) => f.type === 'file');
  if (onlyFiles.length === 0) return;
  const cur = quickLookTarget.value;
  let idx = cur ? onlyFiles.findIndex((f) => f.path === cur.path) : -1;
  idx = idx === -1 ? (delta > 0 ? 0 : onlyFiles.length - 1) : (idx + delta + onlyFiles.length) % onlyFiles.length;
  const next = onlyFiles[idx];
  if (!next || next.path === cur?.path) return;
  selection.click(rowKeyOf(next));
}

function quickLookOpenFull() {
  const n = quickLookTarget.value;
  quickLookOpen.value = false;
  if (n) openNode(n);
}

watch(
  () => selection.nodes.value,
  (nodes) => {
    if (!quickLookOpen.value) return;
    const n = nodes.length === 1 && nodes[0].type === 'file' ? nodes[0] : null;
    /* wiring:e2 — when arrowing through files, decrypt BEFORE assigning the
       target as well, otherwise the viewer briefly gets the raw ciphertext URL. */
    if (n && n.path !== quickLookTarget.value?.path && e2eUnlocked.value) {
      void (async () => {
        try {
          await e2eFetchDecrypted(n);
        } catch {
          /* decryption failed — switch the target anyway, the viewer shows the error */
        }
        quickLookTarget.value = n;
        void markRecent(n);
      })();
      return;
    }
    /* /wiring:e2 */
    if (n && n.path !== quickLookTarget.value?.path) {
      quickLookTarget.value = n;
      void markRecent(n);
    }
  },
);
/* === /wiring:c2 === */
/* wiring:c3 — operations center store + failed-upload retry */
const opsCenter = useOperations();
const transfers = createTransferPublisher(opsCenter);
/* #555 - the uploads a host took (config.startUpload): their rows, and the
   folder on screen read again as their files arrive. */
const hostUploads = createHostUploads({
  center: opsCenter,
  refresh: (into) => {
    const here = qualify(currentPath.value);
    if (here === into || here.startsWith(into.endsWith('/') ? into : `${into}/`)) void load();
  },
  onHookError: reportHookFailure('upload'),
});
onBeforeUnmount(() => hostUploads.dispose());

/**
 * Retry a failed upload from the operations center. The failed row is already
 * retired by the store; re-run the upload against the job's ORIGINAL target
 * folder (the user may have navigated away since).
 *
 * ⚠ It goes back through the SAME decision a fresh upload makes, rather than
 * straight to the single-POST path as it used to. A retry is the moment resume
 * matters most: the staged session and its bookmark are still there, so this
 * continues from filex's offset instead of pushing the whole file again.
 *
 * ⚠ And where the folder lies is asked again: it may have been encrypted (or
 * decrypted) since. A file encrypted for that folder is sent as it is, one
 * that was not goes through uploadFiles.
 */
function retryUploadJob(job: UploadJob) {
  uploadJobs.value = uploadJobs.value.filter((j) => j.id !== job.id);
  const file = job.file;
  const target = job.path || qualify(currentPath.value);
  const sealedFor = e2eUploadRoots.get(file);
  void (async () => {
    if (sealedFor === undefined) {
      await uploadFiles([file], target);
      return;
    }
    try {
      if ((await uploadDestinationOf(target)).root !== sealedFor) throw new Error('the folder this file was encrypted for has changed');
    } catch (err) {
      flashToast(t('upload.failed', { name: e2eUploadNames.get(file) ?? file.name }));
      emit('error', { message: (err as Error).message, context: { op: 'upload', file: file.name } });
      return;
    }
    const source = e2eUploadSources.get(file);
    if (source) {
      if (!(await chunkedUpload(file, target, source))) flashToast(t('e2e.upload.streaming_unsupported'));
      await load();
      return;
    }
    if (chunked.shouldChunk(file)) {
      if (await chunkedUpload(file, target)) {
        await load();
        return;
      }
    }
    await legacyUpload(file, target);
    await load();
  })();
}
/* /wiring:c3 */
/* === wiring:c4 — onboarding coach-mark tour ===
 * Offered to a PERSON once, never once per mount (lib/tour): the first mount
 * that finds neither this browser's flag nor the account's opens it a moment
 * later and records it right away, so a second tab, a remount or another
 * device does not open it again. "Turu tekrar başlat" re-opens it any time.
 * Restart arrives as a bubbled `fe:tour-restart` CustomEvent from the
 * Toolbar overflow menu, so no extra prop/emit threading through the
 * shared component tags is needed. */
const showTour = ref(false);
let cancelTourOffer: (() => void) | undefined;

function startTour() {
  showTour.value = true;
}

function onTourClose() {
  showTour.value = false;
  // Already recorded when it was offered; recorded again for a restart that
  // somebody opened on a browser where it had never been offered.
  markTourSeen();
  rootEl.value?.focus();
}

function onTourRestartEvent() {
  startTour();
}

onMounted(() => {
  rootEl.value?.addEventListener('fe:tour-restart', onTourRestartEvent);
  cancelTourOffer = offerTourOnce(() => {
    if (!showTour.value) startTour();
  }, { ready: languageSettled });
});
onBeforeUnmount(() => {
  cancelTourOffer?.();
  rootEl.value?.removeEventListener('fe:tour-restart', onTourRestartEvent);
});
/* === /wiring:c4 === */

/* === wiring:d1 — tabs (tab strip) + per-tab split ===
 *
 * useTabs is a layer ON TOP of the existing location state
 * (currentPath/viewMode): the active tab watches navigations and updates its
 * snapshot; switching tabs calls the existing load(path) path — no new fetch
 * logic. The strip is not rendered at all on a single tab (embeds stay
 * pixel-identical).
 *
 * Persist: `filex.tabs` — it follows the pathPersist scope logic: with mode
 * 'none' persistence is off; the rootPath confine is added to the key so that
 * embeds with different confines don't overwrite each other's tabs.
 */
const FE_DND_SRC_MIME = 'application/x-brf-files-src';

const TABS_LS_BASE = 'filex.tabs';
function tabsStorageKey(): string | null {
  if (persistMode() === 'none') return null;
  return rootPathProp ? `${TABS_LS_BASE}:${rootPathProp}` : TABS_LS_BASE;
}
const tabsApi = useTabs({ storageKey: tabsStorageKey() });
const tabsRestored = tabsApi.restore();
const tabsActiveId = tabsApi.activeId;

const activeSplit = computed(() => tabsApi.activeTab.value?.split ?? null);

// Tab name is AUTOMATIC = the current folder name (root = storage name / root label).
function tabLabel(path: string): string {
  const p = (path || '').replace(/^\/+|\/+$/g, '');
  // gezinti:g1 — the virtual views park a sentinel in the path. Translate via
  // the SHARED map: this special-cased only '.trash' when recent/starred/shared
  // arrived, so the strip read ".shared" at users (reported 2026-09-04).
  const virtualLabel = virtualSegmentLabel(p.split('/').pop() || p, t, savedSearchName);
  if (virtualLabel) return virtualLabel;
  if (!p) return multiStorageRoot.value ? t('breadcrumb.root') : adapter.value || t('breadcrumb.root');
  /* wiring:e2 names — a tab open inside an encrypted folder is named by the
     plaintext (or the locked placeholder), never by the ciphertext. */
  const e2eLabel = e2eNames.segmentLabel(qualify(p));
  if (e2eLabel !== null) return e2eLabel;
  return p.split('/').pop() || p;
}
const tabItems = computed(() =>
  tabsApi.tabs.value.map((tb) => ({ id: tb.id, label: tabLabel(tb.path), split: !!tb.split })),
);

// The strip is visible by DEFAULT, on every surface (see ExplorerConfig — the
// default used to differ between the desktop app and the web, which is the one
// thing a shared package must never do). `tabStrip: 'auto'` is the opt-out.
// ⚠ Gated on there being a tab at all, not on the flag alone: tabs are seeded
// in onMounted, so the strip would otherwise paint one frame empty — a lone
// `+` floating above the toolbar.
const tabsVisible = computed(
  () =>
    /* gezinti:g1 — the simple profile has no tab strip at all, not even once a
       second tab exists: tabs were the first thing #14 named as power-user
       chrome. The tab STATE is untouched, so switching the profile back brings
       the strip and its tabs straight back. */
    !simpleUi.value &&
    (tabsApi.hasMultiple.value ||
      (props.config.tabStrip !== 'auto' && tabItems.value.length > 0)),
);

// The active tab follows the user: navigation + view changes go into the snapshot.
watch(currentPath, (p) => tabsApi.syncActive({ path: p }));
watch(viewMode, (v) => tabsApi.syncActive({ viewMode: v }));

// The first tab is seeded as soon as the first location is known (don't touch
// it if a restore happened — the active snapshot is already synced by the
// currentPath watcher after the first load).
onMounted(() => {
  if (!tabsRestored) tabsApi.seed(currentPath.value ?? '', viewMode.value);
});

function applyTabLocation(tb: TabState) {
  /* tablo:t1 — the tab's own remembered view mode is applied only while
   * per-folder memory is OFF.
   *
   * ⚠⚠ Two things remembering the same fact is two things that disagree, and
   * this pair disagreed in a way nothing would have caught: open one folder in
   * two tabs, set it to grid in the first, switch to the second, and the second
   * restores the LIST it happened to be showing — for the same folder, whose
   * remembered view is grid. Measured, 2026-09-13. The applier below could not
   * correct it either, because it fires on a change of FOLDER and the folder
   * did not change; only the tab did.
   *
   * With the memory on, the folder is the authority and a tab is just a window
   * onto one, so the tab's copy is redundant and is ignored. With it off,
   * nothing here changes at all and tabs keep exactly the behaviour they had.
   */
  if (!folderMemoryOn.value && tb.viewMode && tb.viewMode !== viewMode.value) {
    viewMode.value = tb.viewMode;
  }
  /* ⚠ AFTER the load, not before. `load()` is async, so `currentPath` — and
   * with it `currentFolderKey` — only moves once it settles; re-asserting here
   * is also what covers the case above, where the key never changes and the
   * watcher therefore never runs. */
  const settle = () => applyFolderView(currentFolderKey.value);
  // A tab switch re-points this pane at an address that already exists in
  // another tab; it is not a new step in THIS pane's folder trail. Replace the
  // current entry, or Back would replay the tab strip rather than the folders.
  if (tb.path === '.trash') {
    void loadTrash({ history: 'replace' }).then(settle, settle);
    return;
  }
  void load(tb.path, { history: 'replace' }).then(settle, settle);
}
function activateTab(id: string) {
  const tb = tabsApi.activate(id);
  if (tb) applyTabLocation(tb);
}
function newTabHere() {
  // Clones the current location; the view is already there, so no load needed.
  tabsApi.openTab(currentPath.value ?? '', { viewMode: viewMode.value, background: false });
}
function closeTabById(id: string) {
  const next = tabsApi.closeTab(id);
  if (next) applyTabLocation(next);
}
function nextTab() {
  const tb = tabsApi.step(1);
  if (tb) applyTabLocation(tb);
}
function prevTab() {
  const tb = tabsApi.step(-1);
  if (tb) applyTabLocation(tb);
}

/** Open a folder in a new tab IN THE BACKGROUND (middle-click / right-click / palette). */
function openNodeInTab(n: FileNode) {
  if (n.type !== 'dir' || n.basename === '.trash') return;
  const target = multiStorageRoot.value ? wireToVirtual(n.path) : stripAdapter(n.path);
  tabsApi.openTab(target, { viewMode: viewMode.value, background: true });
}

// Middle-click delegation: ListView/GridView rows carry data-fe-path, so a
// single auxclick listener at the root is enough instead of adding a
// keydown/emit chain of our own. (SecondaryPane handles its own rows via
// stopPropagation.)
function onListAuxClick(ev: MouseEvent) {
  if (ev.button !== 1) return;
  const host = ev.target as HTMLElement | null;
  const el = host && typeof host.closest === 'function' ? host.closest('[data-fe-path]') : null;
  const p = el?.getAttribute('data-fe-path');
  if (!p) return;
  const node = files.value.find((f) => f.path === p);
  if (!node || node.type !== 'dir' || node.basename === '.trash') return;
  ev.preventDefault();
  openNodeInTab(node);
}
// Cancel the middle-button mousedown over rows: in a scrollable body Chromium's
// autoscroll kicks in and auxclick is NEVER produced (diagnosed live) —
// preventDefault suppresses autoscroll and auxclick flows again.
function onListMiddleDown(ev: MouseEvent) {
  if (ev.button !== 1) return;
  const host = ev.target as HTMLElement | null;
  if (host && typeof host.closest === 'function' && host.closest('[data-fe-path]')) {
    ev.preventDefault();
  }
}
onMounted(() => {
  rootEl.value?.addEventListener('auxclick', onListAuxClick);
  rootEl.value?.addEventListener('mousedown', onListMiddleDown);
});
onBeforeUnmount(() => {
  rootEl.value?.removeEventListener('auxclick', onListAuxClick);
  rootEl.value?.removeEventListener('mousedown', onListMiddleDown);
});

// ---- split (per-tab secondary pane) --------------------------------

const mainPaneRef = ref<InstanceType<typeof FilePane> | null>(null);
const splitPaneRef = ref<InstanceType<typeof FilePane> | null>(null);

/* pane:p1 — the split pane's half of the state the HOST has to hold.
 *
 * ⚠⚠ Two instances of ONE composable, not two implementations. The explorer
 * routes cut/copy/paste, the context menu, the inspector, the toolbar's count
 * and every keyboard shortcut through "the active pane's selection", so it has
 * to hold both — but `useSelection` is written once and this is the second
 * call to it, exactly as `lib/fileFilters` is written once and this is the
 * second filter object. What used to be here instead was a SECOND selection
 * model living inside `SecondaryPane`, in which Shift behaved as Ctrl because
 * it kept a plain Set with no range anchor. */
const splitDisplayOrder = ref<FileNode[]>([]);
const splitSelection = useSelection(() =>
  splitDisplayOrder.value.length ? splitDisplayOrder.value : (splitPaneRef.value?.visibleNodes() ?? []),
);
const splitFilters = ref<DriveFilters>({ ...EMPTY_FILTERS });

/** The split pane's folder, in the key `lib/viewPrefs` remembers folders under
 *  — so the column menu's two per-folder rows tell the truth on the right as
 *  well as on the left.
 *
 * ⚠⚠ READ-ONLY on this side, and that is a decision. The memory answers "how
 * did I leave this folder", and a folder is left in ONE state; two panes both
 * writing it would be the stale-snapshot race that already bit the tab strip
 * once today, with a second racer. So: BOTH panes read a folder's arrangement
 * when they arrive in it (the split pane's sort store is seeded from the
 * global default and this key is what its column menu operates on), and only
 * the main pane — the one the window's tab is about, the one whose view mode
 * the tab records — writes it back. Nothing re-applies memory to a pane that
 * is sitting still, so a choice made in one pane can never yank the other
 * pane's view out from under it. */
const splitFolderKey = computed(() => {
  if (!folderMemoryOn.value) return '';
  const path = String(splitPaneRef.value?.getPath() ?? '').replace(/^\/+|\/+$/g, '');
  if (!path) return '';
  const [first, ...rest] = path.split('/');
  const st = configStorages.value.find((sto) => sto.name === first);
  return makeFolderKey(st?.uid || first, rest.join('/'));
});

/* pane:p1 — the row above BOTH panes. It survives the tabs being switched off
 * (the `simple` profile) because the split and details toggles live in it too;
 * `hideTabs` empties it without removing it. */
const paneRowVisible = computed(
  () => tabsVisible.value || infoPanelToggle.value || splitOffered.value,
);

/**
 * pane:p1 — the states the WINDOW draws INSTEAD of a listing.
 *
 * Home, a dead deep link and the encrypted lock screen are not things that can
 * happen to a pane — they are things that have happened to the explorer — so
 * they arrive in `FilePane`'s `body` slot and this says which. Everything else
 * in the old chain (the skeleton, the failed listing, the filtered-empty
 * state, the listing itself) IS pane state and now lives in the pane, once,
 * for both halves.
 *
 * ⚠ The two `return ''`s are load-bearing: they hand the turn back to the
 * pane's own skeleton and error states in exactly the order the chain had, so
 * a folder that is still loading does not flash its lock screen and a failed
 * listing still gets the retry state rather than "not found".
 */
const hostBodyState = computed<'' | 'home' | 'drafts' | 'notfound' | 'locked'>(() => {
  if (navView.value === 'home') return 'home';
  if (navView.value === 'drafts') return 'drafts';
  if (loading.value && files.value.length === 0) return '';
  if (notFoundPath.value) return 'notfound';
  if (loadError.value && files.value.length === 0) return '';
  if (e2eLocked.value) return 'locked';
  return '';
});
/**
 * Can a second pane be OPENED here at all?
 *
 * ⚠⚠ One answer for every door to the split, and it is not `!isNarrow`. The
 * tab strip's toggle and the command palette's row were both handed
 * `!isNarrow` and nothing else, while the pane below was gated on the
 * `simple` profile as well — so under `ui-profile="simple"` the button was
 * drawn, a click recorded a split on the tab and turned the button PRESSED,
 * and no pane ever appeared (measured 2026-09-14 at 1440: one pane before the
 * click, one after, `aria-pressed="true"`). A control that lies about its own
 * state is worse than a missing one. The state it wrote is kept, so switching
 * the profile back would suddenly split a tab nobody remembers splitting —
 * which is why `toggleSplit` refuses to open one here too, not only the
 * button.
 *
 * Narrow mode keeps the state and brings it back on widen; the simple profile
 * offers no split at all (`lib/uiProfile`).
 */
const splitOffered = computed(() => !isNarrow.value && !simpleUi.value);
const splitVisible = computed(() => !!activeSplit.value && splitOffered.value /* gezinti:g1 */);

function toggleSplit() {
  if (activeSplit.value) {
    tabsApi.setSplit(null);
    activePane.value = 'main';
    return;
  }
  if (!splitOffered.value) return;
  tabsApi.setSplit({ path: currentPath.value ?? '', viewMode: viewMode.value });
}
function closeSplit() {
  tabsApi.setSplit(null);
  activePane.value = 'main';
}
function onPaneNavigate(p: string) {
  tabsApi.setSplit({ ...(activeSplit.value ?? {}), path: p });
  /* A navigation is a new folder: the chips the person set for the folder they
     just left must not silently keep narrowing the one they arrived in. Same
     rule the main pane's own watcher applies. */
  if (filtersActive(splitFilters.value)) splitFilters.value = { ...EMPTY_FILTERS };
  splitSelection.clear();
  splitDisplayOrder.value = [];
}

/**
 * pane:p1 — a row was opened (double-click, Enter) in one of the panes.
 *
 * A FOLDER opens in the pane it was opened from — that is the whole point of a
 * second pane. Everything else is the window's business (the preview modal,
 * the encrypted-blob path, `markRecent`) and goes to the one `openNode` both
 * panes have always been entitled to. The right-hand pane used to have no path
 * to it at all, so double-clicking a file there did nothing.
 */
function onPaneOpen(pane: 'main' | 'split', n: FileNode) {
  if (pane === 'split' && n.type === 'dir' && n.basename !== '.trash') {
    void splitPaneRef.value?.loadFolder(
      /* A multi-storage drive row's path is already the wire form for that
         storage's root; a real row needs converting. The predicate comes from
         `lib/fileIcons`, which is that concept's one home. */
      iconFamilyFor(n) === 'storage' ? n.path : paneToUser(n.path),
    );
    return;
  }
  openNode(n);
}

/* ui-fix — when the trash row is opened from the side pane: the trash view
 * (with its restore actions) belongs to the main pane → activate the main
 * pane and open it there. */
function onPaneOpenTrash() {
  activePane.value = 'main';
  void loadTrash();
}
/* ui-fix — the pane's OWN view mode: it inherits the main pane's when the
 * split opens, and is independent afterwards. The toolbar's view switcher and
 * the palette toggle write to the ACTIVE pane (Ada, translated from Turkish:
 * "if I say change the icon while B is focused, B is the one that has to
 * change"). */
const paneViewMode = computed<ViewMode>(() => activeSplit.value?.viewMode ?? viewMode.value);
function setPaneViewMode(v: ViewMode) {
  if (!activeSplit.value) return;
  tabsApi.setSplit({ ...activeSplit.value, viewMode: v });
}
const displayedViewMode = computed<ViewMode>(() =>
  paneIsActive.value ? paneViewMode.value : viewMode.value,
);
function setDisplayedViewMode(v: ViewMode) {
  if (paneIsActive.value) setPaneViewMode(v);
  else viewMode.value = v;
}

// Active pane: shortcuts go to the active pane; a pane is activated by clicking it.
const activePane = ref<'main' | 'split'>('main');
function setPaneMain() {
  activePane.value = 'main';
}
watch(splitVisible, (v) => {
  if (!v) activePane.value = 'main';
});
const paneIsActive = computed(() => activePane.value === 'split' && splitVisible.value);
const mainPaneFocus = computed(() => splitVisible.value && activePane.value === 'main');
/** The `data-pane` of the half that owns `activeTargets()`. The selection bar
 *  is teleported into THAT pane, so this is what tells the toolbar where. */
const activePaneId = computed(() => (paneIsActive.value ? 'split' : 'main'));

/* === koru:k1 + pane:p1 — THE DETAILS PANEL FOLLOWS THE FOCUSED PANE =======
 *
 * ⚠⚠ It did not, and the owner reported it, 2026-09-13: "Yanda açılan info
 * panele sadece ana pane üzerinde tıklanmış ya da bulunduğumuz yerin infosu
 * geliyor. Onun dışında öteki pane'de tıkladığımız yerlerin infosu hiç
 * gelmiyor." The panel read `selection.nodes` — the MAIN pane's selection —
 * so clicking a row in the right-hand half changed the highlight, changed the
 * selection bar (which had just been taught this rule) and left the panel
 * describing something in the other half entirely.
 *
 * ⚠ The same source as the selection bar, deliberately: `activeTargets()`.
 * That function is already the one answer to "what is selected right now", and
 * the whole reason it exists is that the toolbar used to have a second one.
 * A third, here, would be the same bug a month later.
 *
 * ⚠ WITH NO SELECTION the panel describes the focused pane's FOLDER, which is
 * the behaviour it already had for the main pane and the only honest one: the
 * head then reads the place you are standing in. So clicking into the split
 * pane's empty background moves the panel to that pane's folder rather than
 * leaving it on the other half's — which is the complaint, one level up.
 */
/**
 * ⚠⚠ IT HOLDS THE LAST SELECTED THING. Owner's ruling, 2026-09-13, asked and
 * answered: "son seçilen şeyi tutsun."
 *
 * So moving the keyboard to a pane with nothing ticked does NOT empty the panel
 * and does NOT fall back to that pane's folder — it goes on describing whatever
 * was selected last, until something else is selected. That is the difference
 * between a panel you can read while you work in the other half and a panel
 * that blanks the moment you click away from what you were reading about.
 *
 * ⚠ The two consequences of holding, handled below rather than left implicit:
 *   1. the held item can live in the pane you are NOT looking at, so the panel
 *      is TOLD it is holding and where the item is (`heldIn`), and says so;
 *   2. a held item can stop existing — deleted, moved, or its pane closed — and
 *      a panel describing a file that is gone is worse than an empty one, so
 *      `heldValid` drops it the moment its own pane's listing no longer has it.
 */
const heldSelection = ref<{ nodes: FileNode[]; pane: 'main' | 'split'; path: string; inEncrypted: boolean } | null>(null);

/** wiring:e2 - is a pane's folder an end-to-end encrypted one (or inside one)?
 *  The main pane's answer is the explorer's own e2eActive; the split pane
 *  reads the `e2e_root` of its own listing. */
function paneInEncrypted(pane: 'main' | 'split'): boolean {
  return pane === 'split' ? !!splitPaneRef.value?.e2eRoot() : e2eActive.value;
}

/** The focused pane's location, user-path form. */
const activePanePath = computed(() =>
  paneIsActive.value ? (splitPaneRef.value?.getPath() ?? '') : (currentPath.value ?? ''),
);
function panePathOf(pane: 'main' | 'split'): string {
  return pane === 'split' ? (splitPaneRef.value?.getPath() ?? '') : (currentPath.value ?? '');
}
/** The paths a pane's folder HOLDS — before the filter row narrows them. ⚠ The
 *  unfiltered set on both sides: "is this row still there" and "is this row
 *  currently drawn" are different questions, and answering the first with the
 *  second would make typing in the filter box drop the held item as if the file
 *  had been deleted. */
function panePathsOf(pane: 'main' | 'split'): string[] {
  return pane === 'split'
    ? (splitPaneRef.value?.rowPaths() ?? [])
    : files.value.map((n) => n.path);
}

/* Capture: any non-empty selection, in either pane, becomes the held one. */
watch(
  () => activeTargets(),
  (nodes) => {
    if (nodes.length) {
      heldSelection.value = {
        nodes,
        pane: activePaneId.value as 'main' | 'split',
        path: activePanePath.value,
        // Where the item was when it was selected: a held item keeps the
        // folder it came from, whatever folder the pane shows now.
        inEncrypted: paneInEncrypted(activePaneId.value as 'main' | 'split'),
      };
    }
  },
  { deep: false },
);

/**
 * Is the held item still a real thing?
 *
 * ⚠ Only checked while its own pane is still showing the folder it was held
 * from. Walking away from a folder is not a deletion — "last selected" has to
 * survive a navigation or it is not a hold at all — but standing in the same
 * folder with the row gone IS one, and that is the case that must not be
 * described. A closed split pane takes its held item with it.
 */
const heldValid = computed<boolean>(() => {
  const h = heldSelection.value;
  if (!h || !h.nodes.length) return false;
  if (h.pane === 'split' && !splitVisible.value) return false;
  if (panePathOf(h.pane) !== h.path) return true; // navigated away — still held
  const here = new Set(panePathsOf(h.pane));
  return h.nodes.some((n) => here.has(n.path));
});
watch(heldValid, (ok) => {
  if (!ok) heldSelection.value = null;
});

/** True while the panel is describing the HELD item rather than a live
 *  selection — i.e. the focused pane has nothing ticked. */
const inspectorHeld = computed(() => activeTargets().length === 0 && heldValid.value);
const inspectorNodes = computed<FileNode[]>(() => {
  const live = activeTargets();
  if (live.length) return live;
  return heldValid.value ? (heldSelection.value?.nodes ?? []) : [];
});
/** The sharing kinds held on the panel's one item — its "Create link" is a
 *  door that makes links like any other (lib/sharingHeld). */
const inspectorSharing = computed<SharingHeld | undefined>(() => {
  const nodes = inspectorNodes.value;
  return nodes.length === 1 && heldPermissions.value ? sharingAt([nodes[0].path]) : undefined;
});
/** wiring:e2 - is the panel's item inside an end-to-end encrypted folder? Its
 *  "Create link" asks the rule the Share row asks (lib/e2eLinks
 *  publicLinksOff): a live selection by its pane's folder, a held one by the
 *  folder it was selected in. */
const inspectorInEncrypted = computed(() =>
  activeTargets().length
    ? paneInEncrypted(activePaneId.value as 'main' | 'split')
    : heldValid.value && heldSelection.value?.inEncrypted === true,
);
/** Where the held item lives — named, so "this is not what is selected in front
 *  of you" is never a guess. Empty while a live selection is shown. */
const inspectorHeldIn = computed(() =>
  inspectorHeld.value ? folderLabelOf(heldSelection.value?.path ?? '') : '',
);

/** Folder summary label for the truly-empty state — of the FOCUSED pane. */
const inspectorDirLabel = computed(() => folderLabelOf(activePanePath.value));
/** How many rows that folder holds. `files` IS the main pane's row array, so
 *  the two branches are the same quantity measured on the two panes. */
const inspectorDirCount = computed(() =>
  paneIsActive.value ? (splitPaneRef.value?.rowCount() ?? 0) : files.value.length,
);
/** RBAC level of that folder. The main pane's comes off the host's own load;
 *  the split pane reads it from the response to its own `index`. */
const inspectorDirPerm = computed(() =>
  paneIsActive.value ? (splitPaneRef.value?.dirPerm() ?? '') : dirPerm.value,
);

// Pane helpers — always wrap the main pane's existing converters.
function paneToUser(wire: string): string {
  return multiStorageRoot.value ? wireToVirtual(wire) : stripAdapter(wire);
}
function paneClamp(p: string): string {
  const clean = String(p ?? '').replace(/^\/+|\/+$/g, '');
  if (!rootFloor) return clean;
  if (!clean || !(clean === rootFloor || clean.startsWith(rootFloor + '/'))) return rootFloor;
  return clean;
}

// The clipboard follows the active pane: cut/copy is fed from the pane
// selection and paste lands in the pane's folder. The state is SHARED with the
// main pane's — so cut-and-paste between panes works for free.
function paneCut() {
  const nodes = splitSelection.nodes.value;
  if (nodes.length === 0) return;
  clipboard.value = { mode: 'cut', items: nodes, sourcePath: splitPaneRef.value?.getPath() ?? '' };
  flashToast(t('toast.cut'));
}
function paneCopy() {
  const nodes = splitSelection.nodes.value;
  if (nodes.length === 0) return;
  clipboard.value = { mode: 'copy', items: nodes, sourcePath: splitPaneRef.value?.getPath() ?? '' };
  flashToast(t('toast.copied'));
}
async function panePaste() {
  const cb = clipboard.value;
  const pane = splitPaneRef.value;
  if (!cb.mode || cb.items.length === 0 || !pane) return;
  const targetWire = qualify(pane.getPath() ?? '');
  const originWire = qualify(cb.sourcePath || '') || undefined;
  if (cb.mode === 'cut' && originWire === targetWire) {
    flashToast(t('toast.same_folder_cut'));
    return;
  }
  await transferItems(cb.items.map((n) => n.path), targetWire, originWire, cb.mode === 'copy' ? 'copy' : 'move');
  clipboard.value = { mode: null, items: [], sourcePath: null };
}

// ---- cross-pane transfer -------------------------------------------
function dndOrigin(ev: DragEvent): string | undefined {
  return internalDragOrigin(ev);
}

/**
 * transferItems — the single gate for cross-pane / clipboard transfers.
 *
 * `resolveTransfer` decides what to do (lib/transfer.ts): a drag MOVES within
 * the same storage and COPIES across storages; a cut/copy coming from
 * the clipboard does exactly what it says — cut MOVES even when the target is
 * another storage (the server transfers the bytes and deletes the source).
 * ⚠ Cross-storage transfers used to silently fall back to a copy: the user
 * said "cut" and found the file in two places. When it's done the secondary
 * pane is refreshed too (the main pane is already refreshed via
 * moveSourcesAsync / pendingOps onSettled).
 */
/**
 * What became of a transfer: `queued` (a job of the queue), `done` (moved
 * inside the request — a host with no async move endpoint; its Undo toast is
 * up), `refused` (said already, by reportMutationError) or `nothing` (every
 * item is already where it was sent).
 */
type TransferOutcome = 'queued' | 'done' | 'refused' | 'nothing';

async function transferItems(
  sources: string[],
  targetWire: string,
  originWire?: string,
  intent: TransferIntent = 'auto',
): Promise<TransferOutcome> {
  // ui-fix — an in-place drop (source parent === target) is a no-op: this
  // avoids the backend's "copy onto itself" 400 (cross-pane + clipboard paths).
  const list = sources.filter(
    (p) => p && p !== targetWire && !targetWire.startsWith(p + '/') && !sameDir(wireParent(p), targetWire),
  );
  // Nothing to send is not a success: "Move to…" must not report one.
  if (list.length === 0 || !targetWire) return 'nothing';
  if (offlineShown.value) return offlineMove(list, targetWire, intent);
  /* wiring:e2 vault — inside a vault, the vault moves and copies (a drop on a
     folder, the other pane, a crumb); in or out of one, nothing is moved on
     the server: that is an upload or a download. */
  const vk = vaultTransferKind(list, targetWire);
  if (vk === 'cross') {
    flashToast(t('e2e.vault.cross'));
    return 'refused';
  }
  if (vk === 'inside') {
    const ok = intent === 'copy' ? await vault.copy(list, targetWire) : await vault.move(list, targetWire);
    void splitPaneRef.value?.reload();
    return ok ? 'done' : 'refused';
  }
  const plan = resolveTransfer(list, targetWire, intent);
  let outcome: TransferOutcome;
  if (plan.kind === 'copy') {
    try {
      /* wiring:e2 names — see e2eTransferNamed. */
      const named = await e2eTransferNamed('copy', list, targetWire);
      if (named) {
        flashToast(t('split.copy_queued'));
        void splitPaneRef.value?.reload();
        return 'queued';
      }
      const { op } = await api.copy(list, targetWire);
      pendingOps.register(op);
      flashToast(plan.cross ? t('split.cross_copy') : t('split.copy_queued'));
      outcome = 'queued';
    } catch (err) {
      // ⚠ Said in the reader's words by reportMutationError (the server's own
      // sentence when it wrote one for a person — permissions, a read-only
      // storage, a full quota — and the lock sentence for a 423). There used
      // to be a hard-coded "cross-storage is not supported" here, and then the
      // raw message.
      reportMutationError(err, { op: 'transfer', targetWire });
      return 'refused';
    }
  } else {
    if (plan.cross) flashToast(t('split.cross_move'));
    outcome = await moveSourcesAsync(list, targetWire, 'move-transfer', originWire);
  }
  void splitPaneRef.value?.reload();
  return outcome;
}

function onPaneTransfer(p: { sources: string[]; targetWire: string; originWire?: string }) {
  void transferItems(p.sources, p.targetWire, p.originWire);
}
/* === /wiring:d1 === */

/* === wiring:e2 — end-to-end encrypted folders ===
 *
 * Crypto scheme + threat model: docs/E2E-ENCRYPTION.md and lib/e2ecrypto.ts.
 * Only the orchestration lives here: `e2e_root` in the backend listing
 * response drives the lock screen; the password is verified against the
 * marker IN THE BROWSER (nothing goes to the server); the derived folder key
 * (KEK) lives ONLY in memory (`e2eRing`) — it is never written to
 * localStorage/sessionStorage. Uploads are encrypted transparently and
 * previews/downloads decrypted transparently (a blob URL to the existing
 * viewers).
 */
const e2eRing = createKeyRing();
// Maps aren't reactive — a version counter drives the computeds.
const e2eRingVer = ref(0);
/* wiring:e2 fxe — single encrypted files (`.fxe`) and the streamed paths of
 * encrypted folders (composables/useE2eFiles; the rest of this block is near
 * the end of the script, `=== wiring:e2 fxe ===`). Made BEFORE the name view,
 * which asks it for the real names of the `.fxe` files opened in this tab. */
/** Files made as they are uploaded (a STREAM file over the one-shot limit). */
const e2eUploadSources = new WeakMap<File, UploadSource>();
/** The encrypted folder an upload's File was encrypted for: a retry sends it there only. */
const e2eUploadRoots = new WeakMap<File, string>();

const e2eFiles = useE2eFiles({
  api,
  chunked,
  locale: () => locale.value,
  t: (key, vars) => t(key, vars),
  toast: (message, error) => showToast({ message }, error ? ERROR_TOAST_MS : FLASH_TOAST_MS),
  emitError: (message, op) => emit('error', { message, context: { op } }),
  escrowPublicKey: () => e2eEscrowPub.value,
  escrowKid: () => e2eEscrowKid.value,
  registerOp: (op) => pendingOps.register(op),
  reload: () => load(),
  openPreview: (node, url) => {
    e2eUrls.set(node.path, url);
    previewMode.value = 'view';
    previewTarget.value = node;
    showPreview.value = true;
    openedHere(node);
    // The row on screen is named for what it is, now that this tab knows.
    if (node.fxe_name) {
      files.value = files.value.map((r) => (r.path === node.path ? { ...r, fxe_name: node.fxe_name } : r));
    }
  },
  showRecoveryKey: (key, name) => {
    recoveryKeyValue.value = key;
    recoveryKeyFolder.value = name;
    recoveryKeyVariant.value = 'file';
    showRecoveryKey.value = true;
  },
  /* wiring:e2 policy — "Request encryption…" on a plain file. */
  requestEncrypt: (n) => openE2eRequest(n.path, 'file', n.basename),
});

/** The preview on screen is a decrypted `.fxe`: nothing that would send its
 *  plaintext to the server (save, OnlyOffice, a new tab, share) is offered. */
const fxePreviewing = computed(() => !!previewTarget.value?.fxe_name);

/* wiring:e2 names — the one place stored (ciphertext) names become the names
 * people see, shared with every pane, picker and tray this explorer hosts
 * (provide/inject), so they all decrypt the same way. See useE2eNames. */
/* Task #400 — people's own folders (lib/homeFolder, capabilities
 * `home_folder` + `home_folders`): every row, Location line, path segment and
 * search hit that is one reads "My folder" (the caller's) or its owner's name,
 * in every view of this explorer (useLocale for what the children draw, the
 * name view for path segments). */
const homeFolders = computed(() => homeFoldersOf(capabilitiesData.value));
provide(EXPLORER_HOME_FOLDER, homeFolders);
/** The name a person's own folder is read by here, or null (lib/homeFolder). */
function homeFolderName(wire: string | null | undefined): string | null {
  return homeFolderLabel(wire, homeFolders.value, () => t('node.home_folder'));
}
const e2eNames = createE2eNameView({
  api,
  ring: e2eRing,
  lockedLabel: () => t('e2e.names.locked_item'),
  unreadableLabel: () => t('e2e.names.unreadable_item'),
  fileName: (path) => e2eFiles.realName(path) /* wiring:e2 fxe */,
  homeName: homeFolderName,
});
provide(E2E_NAME_VIEW, e2eNames);
/* wiring:e2 names — the notification bell and panel live outside this
 * component; they name an item inside a folder this explorer has unlocked
 * through the registry, and read "🔒 Encrypted item" otherwise. Read-only:
 * nothing leaves the name view, and a lock (or unmount) ends it. */
const e2eUnregisterNames = registerE2eNameResolver((wire, rootHint) => {
  void e2eNames.version.value;
  const root = e2eNames.rootOf(wire, rootHint);
  if (!root || !e2eRing.names(root)) return null;
  const name = e2eNames.segmentLabel(wire);
  if (!name || name === '…') return null;
  return { name, path: e2eNames.displayPath(wire) };
});
onBeforeUnmount(e2eUnregisterNames);

/* === #630 - what the computers of an encrypted folder tell each other ===
 * composables/useE2eFolderNews says what is told and heard, and what happens
 * without it; here it becomes this explorer's locks, toasts and previews. */

/** Folders whose key was changed elsewhere, with the key this tab had. They
 *  are locked - nothing new is written with it - but a text that is open goes
 *  on holding what was typed, sealed with it, until the new password is given. */
const e2eOldKeys = shallowReactive(new Map<string, PlaintextKeys>());

/** The encrypted folders open in this tab, with their keys. Not a vault: it is
 *  one person's at a time, under its own lock. */
function e2eOpenFolders(): Map<string, CryptoKey> {
  const roots = e2eRing.roots().filter((root) => !vault.isOpen(root) && !markerIsVault(e2eNames.markerCached(root)));
  return new Map(roots.map((root) => [root, e2eRing.get(root)!]));
}

const e2eNews = createE2eFolderNews({
  api,
  live: () => realtime.e2e,
  names: e2eNames,
  open: e2eOpenFolders,
  marker: (root) => e2eNames.markerCached(root) ?? null,
  changing: (root) => root === e2eRoot.value && (pwBusy.value || e2eRekeyBusy.value || e2eNamesBusy.value || e2eConvRunning.value),
  adopt: (root, marker) => {
    e2eNames.setMarker(root, marker);
    if (root === e2eRoot.value) e2eMarker.value = marker;
  },
  keyChanged: e2eKeyChanged,
  saved: (root, inner, by) => {
    const n = previewTarget.value;
    if (!showPreview.value || !n || !isBelowRoot(n.path, root)) return;
    void e2eNews.innerOf(root, n.path).then((open) => {
      if (open === inner) previewModal.value?.lookAgain(by);
    });
  },
  missed: () => previewModal.value?.lookAgain(),
  invited: e2eInvited,
});
/** An invitation stays up long enough to be walked back to. */
const INVITED_TOAST_MS = 60_000;
function e2eInvited(wire: string, name: string, by: string): void {
  showToast(
    {
      message: t('locked.invited', { name: by, file: name }),
      actionLabel: t('locked.invited_open'),
      action: async () => {
        const at = wire.indexOf('://');
        const dest = resolveNotificationTarget({ kind: 'file', storage: wire.slice(0, at), path: wire.slice(at + 3) });
        await revealNotification(dest);
      },
      after: { kind: 'plain', running: t('locked.invited_open'), done: t('locked.invited_open') },
    },
    INVITED_TOAST_MS,
  );
}

watch(e2eRingVer, () => realtime.e2e.sync(e2eOpenFolders()));
onMounted(e2eNews.start);
onBeforeUnmount(e2eNews.stop);

/** Somebody gave the folder another key: it is locked here, and the lock
 *  screen (a text that is open: its own form) asks for the new password. */
function e2eKeyChanged(root: string, marker: E2eMarker): void {
  const fmk = e2eRing.get(root);
  if (!fmk) return;
  e2eOldKeys.set(root, { fmk, previous: e2eRing.previous(root) ?? null });
  e2eRing.lock(root);
  e2eNames.forget(root);
  e2eNames.setMarker(root, marker);
  e2eRingVer.value++;
  if (root === e2eRoot.value) {
    e2eMarker.value = marker;
    e2eUnlockErr.value = t('e2e.unlock.key_changed');
    showE2eSettings.value = false;
    showPwChange.value = false;
    void load();
  }
  void splitPaneRef.value?.reload();
  showToast({ message: t('e2e.key_changed_toast', { name: e2eNames.displayPath(root).split('/').pop() || wireBasename(root) }) }, ERROR_TOAST_MS);
}

/** An encrypted folder's file the preview shows is another one now: decrypted
 *  again. false: it cannot be (a new key), and what is on screen stays. */
async function e2eRefreshCopy(path: string): Promise<boolean> {
  const n = [previewTarget.value, quickLookTarget.value].find((row) => row?.path === path);
  if (!n || n.fxe_name || vault.isVaultRow(n)) return false;
  const root = e2eNames.rootOf(path);
  const fmk = root ? e2eRing.get(root) : undefined;
  if (!root || !fmk) return !root;
  const url = await decryptedCopyUrl(api, { fmk, previous: e2eRing.previous(root) ?? null }, path, e2eMimeFor(n));
  const was = e2eUrls.get(path);
  if (url) e2eUrls.set(path, url);
  else e2eUrls.delete(path);
  if (was) setTimeout(() => URL.revokeObjectURL(was), 10_000);
  return true;
}

/** Ask whoever has the file open elsewhere to edit it together. Only where the
 *  request can be sealed: an ordinary folder's file has no channel. */
const previewInvite = computed(() => {
  const n = previewTarget.value;
  const root = e2eTextRootOf(n);
  return n && root ? (shown: (name: string) => void) => e2eNews.invite(root, n.path, shown) : null;
});
const previewModal = ref<InstanceType<typeof PreviewModal> | null>(null);

/** Plaintext name of an encrypted upload, for its progress row and toasts. */
const e2eUploadNames = new WeakMap<File, string>();
/** Features a newer filex put in this folder's marker that this build lacks. */
const e2eUnsupported = ref<string[]>([]);
// Wire path of the encrypted root we are inside ('' = no encrypted context).
const e2eRoot = ref('');
// path → decrypted blob objectURL (preview). Revoked on lock/unmount.
const e2eUrls = new Map<string, string>();

const e2eActive = computed(() => !!e2eRoot.value && !trashMode.value);
const e2eUnlocked = computed(() => {
  void e2eRingVer.value;
  return e2eActive.value && e2eRing.has(e2eRoot.value);
});
const e2eLocked = computed(() => {
  void e2eRingVer.value;
  return e2eActive.value && !e2eRing.has(e2eRoot.value);
});

// Lock screen form.
const e2eUnlockBusy = ref(false);
const e2eUnlockErr = ref('');
// Encrypted-folder creation modal.
const showEncFolder = ref(false);
const e2eCreateBusy = ref(false);
/* wiring:e2 policy — what the New folder dialog offers for an encrypted
 * folder. It is created in the folder the main pane shows
 * (submitEncryptedFolder), so that folder is asked about — and only while the
 * dialog is open. Inside an encrypted folder nothing is offered: they do not
 * nest. And nothing where this account may not create a folder anyway
 * (`canWriteHere`: a read-only storage, `files.create`) — the dialog also
 * opens from a key, which the toolbar's buttons do not. */
const newFolderE2e = computed<E2eAnswer>(() =>
  showNewFolder.value && !e2eActive.value && canWriteHere.value ? e2eAnswerAt(qualify(currentPath.value), 'new_folder') : 'denied',
);
/* wiring:e2 policy — "Request encryption…": what it is for, while its dialog
 * is open (E2eRequestModal). */
const e2eRequestFor = ref<{ path: string; kind: E2eRequestKind; name: string } | null>(null);
function openE2eRequest(path: string, kind: E2eRequestKind, name: string): void {
  e2eRequestFor.value = { path, kind, name };
}
/** The New folder dialog's "Request an encrypted folder…": the request is for
 *  the folder the encrypted one would be created in. */
function requestEncryptedFolder(): void {
  showNewFolder.value = false;
  openE2eRequest(qualify(currentPath.value), 'new_folder', folderLabelOf(currentPath.value));
}
function onE2eRequestSent(answer: { created: boolean }): void {
  e2eRequestFor.value = null;
  flashToast(answer.created ? t('e2e.request.sent') : t('e2e.request.already'));
}

/* wiring:e2 recovery — recovery key + escrow.
 *
 * The marker of the folder we are looking at is cached here while the lock
 * screen is up: the recovery dialog needs to know which doors this folder
 * actually has (a pre-0.31 folder has none) before offering them. */
const e2eMarker = ref<E2eMarker | null>(null);
const showRecoveryUnlock = ref(false);
const e2eRecoverBusy = ref(false);
const e2eRecoverErr = ref<string | null>(null);
// The shown-once key. Held only while its dialog is open.
const showRecoveryKey = ref(false);
const recoveryKeyValue = ref('');
const recoveryKeyVariant = ref<'created' | 'upgraded' | 'replaced' | 'file' /* wiring:e2 fxe */>('created');
const recoveryKeyFolder = ref('');
// A v1 folder that just opened by password: offer to give it recovery now,
// because this is the only moment filex holds the password.
const e2eUpgradeOffer = ref(false);
const e2eUpgradePw = ref('');
const e2eUpgradeBusy = ref(false);

/* wiring:e2 escrow-offer — offering an EXISTING folder an escrow slot.
 *
 * Adoption covers folders created after it, which on an installation that
 * has been running for a while is nobody's folders: the ones that matter
 * already exist. The server cannot reach them — adding a slot needs the
 * folder master key. Its owner can, from inside, with the password, and the
 * one moment that password exists in the browser is an unlock. So this
 * lives exactly where the v1 recovery offer lives, in the same strip, with
 * the same shape.
 *
 * mode distinguishes the two ways in:
 *   'unlock'  right after a successful password unlock — we still hold the
 *             password, so Accept needs no typing, and Not now RECORDS a
 *             refusal so the question is not asked again.
 *   'manual'  the way back, from the unlocked strip, for somebody who said
 *             no earlier. The password is gone by then, so it is typed, and
 *             Cancel records nothing — they already answered once. */
const e2eEscrowOffer = ref(false);
const e2eEscrowOfferMode = ref<'unlock' | 'manual'>('unlock');
const e2eEscrowPw = ref('');
const e2eEscrowBusy = ref(false);
const e2eEscrowErr = ref('');

/** The installation's escrow public key, or null when escrow is off.
 *  Published in /api/capabilities on purpose — see docs/E2E-ENCRYPTION.md. */
const e2eEscrowPub = computed<string | null>(
  () => capabilitiesData.value?.e2e_escrow?.public_key || null,
);
/** Where the honest version of "what escrow can and cannot do" lives.
 *  ⚠ Linked from the offer on purpose: the notice says what accepting means,
 *  and the page says what the use-notification can and cannot promise — that
 *  an operator holding the private key can decrypt offline with no request,
 *  no notification and no audit row. Somebody being asked to hand over a key
 *  is entitled to read that before answering, not after. */
const e2eEscrowDocsUrl = 'https://docs.filex.sh/E2E-ENCRYPTION#what-escrow-can-and-cannot-do';

const e2eEscrowKid = computed<string | null>(
  () => capabilitiesData.value?.e2e_escrow?.kid || null,
);

function e2eKek(): CryptoKey | null {
  return e2eRing.get(e2eRoot.value) ?? null;
}

function e2eRevokeAll() {
  for (const url of e2eUrls.values()) URL.revokeObjectURL(url);
  e2eUrls.clear();
}
onBeforeUnmount(e2eRevokeAll);

/**
 * Unlock the encrypted folder at `root` with its password — for the main
 * pane's lock screen and the split pane's (E2E_LOCK) alike: the ring is one
 * per tab, so a folder opened in one pane is open in the other. Returns null
 * when it opened, else the message to show.
 *
 * The offers that ride on an unlock — a pre-v0.31 folder's recovery upgrade,
 * an escrow slot — need the password in hand and the strip to show them in,
 * so they are made only when `root` is the folder the MAIN pane is in.
 */
async function e2eUnlockRoot(root: string, password: string): Promise<string | null> {
  const read = await readFolderMarker(api, root);
  const here = root === e2eRoot.value;
  if ('problem' in read) {
    if (here && read.features) e2eUnsupported.value = read.features;
    return folderKeyProblemText(t, read);
  }
  const { marker } = read;
  if (here) e2eMarker.value = marker;
  const opened = await folderKeyByPassword(marker, password);
  if ('problem' in opened) return folderKeyProblemText(t, opened);
  if (!(await e2eAdoptKeys(root, marker, opened.fmk))) {
    return markerIsVault(marker) ? t('e2e.vault.open_failed') : t('e2e.names.key_failed');
  }
  if (here) {
    /* wiring:e2 recovery — a folder from before recovery existed has no way
     * back in but its password. This is the ONE moment we hold that password,
     * so ask now. Asking is all we do: the folder keeps working untouched if
     * the user says no, and saying yes is the only path that also hands the
     * operator an escrow key (when the install has one), which is why the
     * prompt says so rather than doing it quietly. */
    if (marker.v === 1) {
      e2eUpgradePw.value = password;
      e2eUpgradeOffer.value = true;
    } else if (escrowOfferState(marker, e2eEscrowKid.value) === 'offer') {
      /* wiring:e2 escrow-offer — a v2 folder that predates escrow here.
       * ⚠ Only after the unlock SUCCEEDED, and only by password: accepting
       * gives the operator a key to this folder, so the person asked has to
       * be the person who can already open it. A v1 folder is handled by the
       * branch above, which seals an escrow slot as part of the upgrade and
       * already discloses that — two offers on one unlock would be two
       * chances to get the disclosure wrong. */
      e2eEscrowPw.value = password;
      e2eEscrowOfferMode.value = 'unlock';
      e2eEscrowErr.value = '';
      e2eEscrowOffer.value = true;
    }
  }
  /* wiring:e2 names — the rows on screen still carry stored names; read the
   * folder again so they come back decrypted, in both panes. */
  if (here) await load();
  void splitPaneRef.value?.reload();
  return null;
}

/** The main pane's lock screen. */
async function e2eUnlock(password: string) {
  if (!password || e2eUnlockBusy.value || !e2eRoot.value) return;
  e2eUnlockBusy.value = true;
  e2eUnlockErr.value = '';
  try {
    const err = await e2eUnlockRoot(e2eRoot.value, password);
    if (err) e2eUnlockErr.value = err;
  } finally {
    e2eUnlockBusy.value = false;
  }
}

/* The split pane's lock screen reaches the same unlock (composables/useE2eLock). */
provide(E2E_LOCK, {
  locked: (root: string) => {
    void e2eRingVer.value;
    return !e2eRing.has(root);
  },
  unlock: e2eUnlockRoot,
  recovery: (root: string) => {
    // The recovery and escrow dialogs belong to the main pane: go there.
    activePane.value = 'main';
    void load(paneToUser(root)).then(() => {
      if (e2eRoot.value === root) void openRecoveryUnlock();
    });
  },
});

/**
 * Put an unlocked folder's keys in the ring: the FMK, and — when its names
 * are encrypted — the name key sealed under it. False when the marker says
 * names are encrypted and the slot does not open under this FMK: the folder
 * would then show and write garbage names, so it is not opened at all.
 */
async function e2eAdoptKeys(root: string, marker: E2eMarker, fmk: CryptoKey): Promise<boolean> {
  /* wiring:e2 vault — a vault's FMK is an HKDF key (it opens nothing itself);
     the vault opens here: its state, its latest generation, its clocks. The
     key stays in the ring only while the vault is open. */
  if (markerIsVault(marker)) {
    e2eRing.set(root, fmk, null, null);
    e2eNames.setMarker(root, marker);
    e2eRingVer.value++;
    // The strip's code alongside the vault's (both loaded on first use).
    void loadVaultStrip().catch(() => undefined);
    try {
      await vault.open(root, marker, fmk, { perm: root === e2eRoot.value ? dirPerm.value || undefined : undefined });
    } catch (err) {
      e2eRing.lock(root);
      e2eRingVer.value++;
      emit('error', { message: (err as Error)?.message ?? String(err), context: { op: 'e2e-vault-open' } });
      return false;
    }
    return true;
  }
  const keys = await folderKeysOf(marker, fmk);
  if (!keys) return false;
  e2eRing.set(root, fmk, keys.names, keys.previous);
  e2eOldKeys.delete(root);
  e2eNames.setMarker(root, marker);
  e2eRingVer.value++;
  return true;
}

/** "Kilitle" (Lock): drop the in-memory key and the decrypted blobs. */
function e2eLock() {
  if (!e2eRoot.value) return;
  const root = e2eRoot.value;
  /* wiring:e2 vault — the write lock goes back, the clocks stop. */
  if (vault.isOpen(root)) vault.close(root, 'manual');
  e2eRing.lock(root);
  e2eOldKeys.delete(root);
  // Plaintext names leave memory with the key.
  e2eNames.forget(root);
  e2eRingVer.value++;
  e2eRevokeAll();
  /* filex 0.56 - the preview of a file of this folder closes with the lock:
     an app's frame holding its plaintext goes with it (unsaved changes too -
     the lock is the person's "forget it now"; closePreviewOnLock says so). */
  const unsaved = closePreviewOnLock(root);
  showE2eSettings.value = false;
  e2eRecoveryInHand = null;
  showPwChange.value = false;
  if (unsaved) showToast({ message: unsaved }, ERROR_TOAST_MS);
  else flashToast(t('e2e.locked_toast'));
  void load();
}

// Extension → preview MIME: so the decrypted blob renders correctly in
// <img>/<video>/<object> tags (the server knows the encrypted file as
// octet-stream, so the type coming from there is useless). One table for
// folder files and single encrypted files: lib/e2emime.
function e2eMimeFor(n: FileNode): string {
  return e2eMimeForExt(n.extension);
}

/**
 * Fetch the file + decrypt it + cache its objectURL. Returns null for a file
 * with no magic (e.g. written in the clear over DAV) — the caller then falls
 * back to the normal raw flow. A wrong key / corrupt data throws
 * E2eDecryptError (the caller toasts it).
 */
async function e2eFetchDecrypted(n: FileNode): Promise<string | null> {
  const cached = e2eUrls.get(n.path);
  if (cached) return cached;
  /* wiring:e2 vault — from the vault's packs, by byte ranges. */
  if (vault.isVaultRow(n)) {
    const url = await vault.readUrl(n.path, e2eMimeFor(n));
    e2eUrls.set(n.path, url);
    return url;
  }
  const kek = e2eKek();
  if (!kek) return null;
  const url = await decryptedCopyUrl(api, { fmk: kek, previous: e2eRing.previous(e2eRoot.value) ?? null }, n.path, e2eMimeFor(n));
  if (!url) return null;
  e2eUrls.set(n.path, url);
  return url;
}

/** URL provider handed to PreviewModal/QuickLook: decrypted blob > raw URL. */
function e2ePreviewSrc(p: string): string {
  return e2eUrls.get(p) ?? api.previewUrl(p);
}

/**
 * #630 - the encrypted folder (unlocked here, not a vault) whose text file
 * filex's own editor may change: the page reads, seals and saves it, nobody
 * has to be granted anything. null: it is only shown.
 */
function e2eTextRootOf(n: FileNode | null | undefined): string | null {
  void e2eRingVer.value;
  if (!n || n.type !== 'file' || isFxeRow(n) || vault.isVaultRow(n) || !api.textTogether) return null;
  const root = e2eNames.rootOf(n.path, (typeof n.e2e_root === 'string' && n.e2e_root) || (e2eActive.value ? e2eRoot.value : null));
  return root && (e2eRing.has(root) || e2eOldKeys.has(root)) ? root : null;
}
const previewTextE2e = computed(() => {
  const root = e2eTextRootOf(previewTarget.value);
  return root ? { door: appE2eDoor, unlock: (_path: string, password: string) => e2eUnlockRoot(root, password) } : null;
});
/** A text saved from the preview: the decrypted copy made at its opening is older. */
let previewCopyOld: string | null = null;
watch(showPreview, (open) => {
  if (open || !previewCopyOld) return;
  const url = e2eUrls.get(previewCopyOld);
  if (url) URL.revokeObjectURL(url);
  e2eUrls.delete(previewCopyOld);
  previewCopyOld = null;
});

/** Decrypt + in-page preview (openNode/previewNode land here); a text opens in the editor. */
async function e2eOpenPreview(n: FileNode, mode: 'view' | 'edit' = 'edit') {
  try {
    await e2eFetchDecrypted(n);
  } catch {
    flashToast(t('e2e.decrypt_failed'));
    return;
  }
  const text = previewModeForExt((n.extension || '').toLowerCase()) === 'edit' && editsAsText(n);
  previewMode.value = mode === 'edit' && text && e2eTextRootOf(n) && nodeCanEdit(n) ? 'edit' : 'view';
  // filex's own viewer shows the decrypted copy: never an app on top of it
  // (filex 0.56 - an app is offered an encrypted file and handed it itself,
  // openEncryptedInApp).
  previewAppChoice.value = BUILTIN_VIEWER;
  previewTarget.value = n;
  showPreview.value = true;
  openedHere(n);
  void markRecent(n);
}

/**
 * filex 0.56 (task #189) - the door an app's frame decrypts and encrypts a
 * file of an encrypted folder through (lib/appPlaintext): it asks the ring
 * for the folder's key at each call, so a folder locked meanwhile hands over
 * nothing more.
 */
const appE2eDoor = createAppPlaintextDoor(
  (path) => {
    const root = e2eNames.rootOf(path, e2eActive.value ? e2eRoot.value : null);
    const fmk = root ? e2eRing.get(root) : undefined;
    return root && fmk ? { fmk, previous: e2eRing.previous(root) ?? null } : null;
  },
  /* a vault's file: the vault engine reads and writes it (useE2eVault). */
  createAppVaultDoor(vault),
);
/* #630 - an editing session goes on with the key it began with until the new
 * password is given: what is typed meanwhile is kept, sealed with it. Files are
 * not: `seal` asks for the folder's key of now. */
const e2eKeysNow = appE2eDoor.folderKeys!;
appE2eDoor.folderKeys = (path) => {
  const root = e2eNames.rootOf(path, e2eActive.value ? e2eRoot.value : null);
  return e2eKeysNow(path) ?? (root ? (e2eOldKeys.get(root) ?? null) : null);
};
appE2eDoor.aside = async (path, name, ciphertext) => {
  const dir = wireParentPath(path);
  await e2eKnowRootOf(dir, e2eNames.rootOf(path, e2eActive.value ? e2eRoot.value : null) ?? undefined);
  for (let n = 1; ; n++) {
    const copy = conflictCopyName(name, Date.now(), n);
    const enc = await e2eNames.nameForWrite(dir, copy);
    const stored = enc?.stored ?? copy;
    try {
      if (enc?.sidecar) await api.uploadMultipart(dir, [new File([enc.sidecar.content], enc.sidecar.name, { type: 'text/plain' })]);
      await e2eWriteBack(dir, stored, ciphertext, 'none');
    } catch (e) {
      // Taken: somebody else's copy of this second.
      if (n < 20 && (e as { status?: unknown }).status === 412) continue;
      throw e;
    }
    const row = ((await api.index(dir).catch(() => null))?.files ?? []).find((f) => f.path.endsWith(`/${stored}`));
    return {
      path: row?.path ?? `${path.slice(0, path.lastIndexOf('/') + 1)}${stored}`,
      name: copy,
      size: row?.size ?? ciphertext.byteLength,
      modified: row?.last_modified,
    };
  }
};

/**
 * filex 0.56 - the app in the preview holds changes it has not saved (its
 * `ui.dirty`, PreviewModal `app-dirty`). A lock that closes it says they
 * are gone (closePreviewOnLock); on a vault's file, the app saying so is the
 * person working in the vault - activity, so the vault's own 15-minute lock
 * waits for it like it waits for a listing.
 */
const previewAppDirty = ref(false);
function onPreviewAppDirty(dirty: boolean): void {
  previewAppDirty.value = dirty;
  const n = previewTarget.value;
  if (dirty && n && vault.isVaultRow(n)) vault.touch(n.path);
  if (!dirty) dropLockSoon();
}
watch(showPreview, (open) => {
  if (!open) {
    previewAppDirty.value = false;
    dropLockSoon();
  }
});

/** The "locks in a minute" warning on screen (vaultLockSoon), until it is
 *  answered, the changes are saved, or the app closes. */
let lockSoonToast: ToastState | null = null;
/** The warning stays up for the minute it speaks of. */
const VAULT_LOCK_SOON_MS = 60_000;

/**
 * filex 0.56 (task #189) - the vault locks itself in a minute
 * (VAULT_IDLE_WARN_MS) and an app in the preview holds changes to one of
 * its files that are not saved: once it locks they cannot be saved. Said in
 * the SERVER's words (the vault's `state` answer, `words`: only this tab
 * knows the moment, the server says the sentence), with an action that keeps
 * the vault open - activity, like any listing - and its own word once done.
 * A server that says nothing (older) gets nothing said here.
 */
function vaultLockSoon(root: string, words: { app_lock_soon?: string; app_lock_soon_keep?: string; app_lock_kept?: string }): void {
  const n = previewTarget.value;
  if (!showPreview.value || !n || !isBelowRoot(n.path, root) || !previewAppDirty.value) return;
  if (!words.app_lock_soon || !words.app_lock_soon_keep) return;
  const kept = words.app_lock_kept || words.app_lock_soon_keep;
  lockSoonToast = {
    message: words.app_lock_soon,
    actionLabel: words.app_lock_soon_keep,
    action: () => vault.touch(root),
    after: { kind: 'plain', running: kept, done: kept },
  };
  showToast(lockSoonToast, VAULT_LOCK_SOON_MS);
}

/** The warning is no longer true (saved, closed): it goes. */
function dropLockSoon(): void {
  // The slot holds a copy (a ref's proxy): the same words are the same toast.
  if (lockSoonToast && toast.value?.message === lockSoonToast.message) dismissToast();
  lockSoonToast = null;
}

/** The door, for the app the preview opens - only where lib/appViewer
 *  offered that app the file in the clear. */
const previewAppE2e = computed(() => (previewAppViewer.value && e2ePlainRootOf(previewTarget.value) ? appE2eDoor : null));
const previewAppUnlock = computed(() => {
  const n = previewTarget.value;
  const root = previewAppE2e.value && n && !vault.isVaultRow(n) ? e2ePlainRootOf(n) : null;
  return root ? (password: string) => e2eUnlockRoot(root, password) : null;
});

/** Decrypt + download under the original name. A file with no magic comes down as-is.
 *  wiring:e2 stream — decrypted AS IT ARRIVES, into the save sink this
 *  browser has (lib/e2esave): either header version, any size where the
 *  browser can write a stream to disk. */
async function e2eDownload(n: FileNode) {
  /* wiring:e2 vault */
  if (vault.isVaultRow(n)) {
    await vault.download([n]);
    return;
  }
  const kek = e2eKek();
  if (!kek) {
    flashToast(t('e2e.download.failed'));
    return;
  }
  await e2eFiles.downloadFolderFile(n, kek, e2eRing.previous(e2eRoot.value), e2eRoot.value);
}

/** Upload list → encrypted File list (anything over 200MB + the marker name is skipped).
 *
 *  wiring:e2 names — in a folder whose names are encrypted the File is also
 *  RENAMED to its stored (ciphertext) name here, the one place every upload
 *  path goes through, so neither the single POST nor the staged/chunked path
 *  can carry the plaintext name to the server. The plaintext stays in the
 *  browser for the progress row (`e2eUploadNames`). A long name comes back
 *  with a sidecar the caller uploads first. A name a disk could not hold is
 *  refused here rather than uploaded under a name `filex decrypt` could not
 *  write back. */
async function e2eEncryptUploads(
  list: File[],
  target: string,
  root: string,
): Promise<{ files: File[]; sidecars: File[] }> {
  const kek = e2eRing.get(root);
  if (!kek) return { files: [], sidecars: [] };
  const out: File[] = [];
  const sidecars: File[] = [];
  await e2eKnowRootOf(target, root);
  const encNames = !!e2eNames.writesEncrypted(target);
  for (const f of list) {
    if (f.name === E2E_MARKER_NAME) continue;
    if (encNames && namePlainProblem(f.name)) {
      flashToast(t('e2e.names.bad_name', { name: f.name }));
      continue;
    }
    try {
      /* wiring:e2 stream — over the one-shot limit: a STREAM (0x02) file,
         encrypted as it is uploaded (nothing held but the chunk in flight). */
      const source = f.size > E2E_MAX_FILE_BYTES ? await e2eFiles.folderUploadSource(f, kek) : null;
      const ct = source ? null : await encryptFile(kek, await f.arrayBuffer());
      let name = f.name;
      if (encNames) {
        const enc = await e2eNames.nameForWrite(target, f.name);
        if (!enc) throw new Error('e2e: the folder name key is missing');
        name = enc.stored;
        if (enc.sidecar) {
          sidecars.push(new File([enc.sidecar.content], enc.sidecar.name, { type: 'text/plain' }));
        }
      }
      const file = new File(ct ? [ct] : [], name, { type: 'application/octet-stream' });
      e2eUploadRoots.set(file, root);
      if (source) e2eUploadSources.set(file, source);
      if (encNames) e2eUploadNames.set(file, f.name);
      out.push(file);
    } catch (err) {
      emit('error', { message: (err as Error).message, context: { op: 'e2e-encrypt' } });
    }
  }
  return { files: out, sidecars };
}

/** EncryptedFolderModal submit: create the folder + upload the marker + leave it unlocked. */
async function submitEncryptedFolder(payload: { name: string; password: string; level?: ChoosableLevel; packLog2?: number }) {
  if (e2eActive.value) {
    // Nested encrypted folders blur root detection — not in the MVP.
    flashToast(t('e2e.create.nested'));
    return;
  }
  /* wiring:e2 vault — a vault is made whole by the server (`POST
     .../vault/create`): the folder, its key file and generation 1, or
     nothing. Offered only where the server has vaults. */
  if (payload.level === 'vault') {
    await submitVault(payload);
    return;
  }
  e2eCreateBusy.value = true;
  // The folder is made first and the key file goes into it, so a refusal at the
  // second step (the policy switched, an approval spent or expired after the
  // listing) leaves the plain folder behind.
  let folderMade = false;
  try {
    const dirWire = qualify(currentPath.value);
    await api.newFolder(dirWire, payload.name);
    folderMade = true;
    /* wiring:e2 recovery — the folder gets a recovery key at birth, and an
     * escrow slot when the installation has one. Both are decided HERE and
     * never again: the wrapped copies are written into the marker now, so a
     * folder created without escrow can never be opened by an escrow key. */
    /* wiring:e2 — the level chosen in the dialog. Level 1 (contents only,
     * a v2 marker every filex since 0.31 opens) is the default; level 2 also
     * encrypts the names (v3). */
    const { marker, fmk, recoveryKey, names } = await createEncryptedFolder(payload.password, {
      escrowPublicKey: e2eEscrowPub.value,
      encryptNames: payload.level === 'names',
    });
    const markerFile = new File([JSON.stringify(marker)], E2E_MARKER_NAME, {
      type: 'application/json',
    });
    const newDirWire = wireJoin(dirWire, payload.name);
    await api.uploadMultipart(newDirWire, [markerFile]);
    // It starts unlocked in the creating session (they just typed the password).
    e2eRing.set(newDirWire, fmk, names ?? null);
    e2eNames.setMarker(newDirWire, marker);
    e2eRingVer.value++;
    showEncFolder.value = false;
    // ⚠ Show the key only after the marker is safely uploaded. Showing it
    // first would promise recovery for a folder that failed to be created.
    recoveryKeyValue.value = recoveryKey;
    recoveryKeyFolder.value = payload.name;
    recoveryKeyVariant.value = 'created';
    showRecoveryKey.value = true;
    await load();
  } catch (err) {
    emit('error', { message: (err as Error).message, context: { op: 'e2e-create' } });
    // wiring:e2 policy — the server's refusal in words ("your role does not
    // allow encrypting here"), not a bare "could not create".
    showToast({ message: failureText(err, t('e2e.create.failed')) }, ERROR_TOAST_MS);
    // The plain folder the first step made is there now, and stays — deleting
    // it is not this dialog's to decide. Show what the folder holds instead of
    // a listing that predates it.
    if (folderMade) await load();
  } finally {
    e2eCreateBusy.value = false;
  }
}

/* --- wiring:e2 vault ---------------------------------------------------- */

/** EncryptedFolderModal submit at level 3: make the vault, leave it open. */
async function submitVault(payload: { name: string; password: string; packLog2?: number }) {
  if (capabilitiesData.value?.e2e_vault !== true) {
    showToast({ message: t('e2e.create.failed') }, ERROR_TOAST_MS);
    return;
  }
  e2eCreateBusy.value = true;
  try {
    const dirWire = qualify(currentPath.value);
    const vaultPath = wireJoin(dirWire, payload.name);
    const made = await createVault(payload.password, {
      escrowPublicKey: e2eEscrowPub.value,
      packLog2: payload.packLog2,
    });
    await vault.create(vaultPath, made.marker, made.index);
    // It starts unlocked in the creating session (they just typed the password).
    e2eRing.set(vaultPath, made.fmk, null, null);
    e2eNames.setMarker(vaultPath, made.marker);
    e2eRingVer.value++;
    void loadVaultStrip().catch(() => undefined);
    await vault.open(vaultPath, made.marker, made.fmk, { justMade: true, perm: dirPerm.value || undefined });
    showEncFolder.value = false;
    // ⚠ The key only after the vault exists on the server (as for a folder).
    recoveryKeyValue.value = made.recoveryKey;
    recoveryKeyFolder.value = payload.name;
    recoveryKeyVariant.value = 'created';
    showRecoveryKey.value = true;
    await load();
  } catch (err) {
    emit('error', { message: (err as Error).message, context: { op: 'e2e-vault-create' } });
    showToast({ message: failureText(err, t('e2e.create.failed')) }, ERROR_TOAST_MS);
  } finally {
    e2eCreateBusy.value = false;
  }
}

/** Where a transfer goes, as far as vaults are concerned. */
function vaultTransferKind(sources: string[], targetWire: string): 'none' | 'inside' | 'cross' {
  const to = vault.rootOf(targetWire);
  const from = sources.map((p) => vault.rootOf(p));
  if (!to && from.every((r) => !r)) return 'none';
  if (to && vault.isOpen(to) && from.every((r) => r === to)) return 'inside';
  return 'cross';
}

/** The strip of the vault the main pane is in, or null. */
const vaultStrip = computed(() => {
  void vault.version.value;
  const root = e2eRoot.value;
  return root ? (vault.strips[root] ?? null) : null;
});

/** The preview shows a file of a vault: nothing goes back to the server. */
const vaultPreviewing = computed(() => !!previewTarget.value && vault.isVaultRow(previewTarget.value));

/** The Delete dialog is about rows of a vault: deleted for good, no trash. */
const vaultDeleting = computed(() =>
  (oneRow.value ? [oneRow.value] : [...selection.nodes.value, ...paneCtxTargets.value]).some((n) => vault.isVaultRow(n)),
);

function vaultUnder(path: string | undefined | null, root: string): boolean {
  return !!path && (path === root || path.startsWith(root + '/'));
}

/** Decrypted blobs of a vault leave memory (all of them, or all but the one
 *  on screen, which a newer generation does not take away). */
function vaultForgetUrls(root: string, all: boolean): void {
  for (const [p, url] of [...e2eUrls]) {
    if (!vaultUnder(p, root)) continue;
    if (all || p !== previewTarget.value?.path) URL.revokeObjectURL(url);
    e2eUrls.delete(p);
  }
}

/** What an app on a file of a vault had not saved when the vault locked:
 *  closePreviewOnLock's sentence, said by vaultLocked right after. */
let vaultLockUnsaved = '';

/**
 * filex 0.56 (task #189) - the encrypted folder or vault at `root` locked:
 * the preview of a file in it closes, and an app's frame on it - with the
 * plaintext it holds - goes too. Changes the app had not saved cannot be
 * encrypted any more: they are gone, and the person is told which file
 * (the sentence, '' when nothing was lost). Every lock goes through here:
 * Lock, a vault's own lock after 15 idle minutes.
 */
function closePreviewOnLock(root: string): string {
  const n = previewTarget.value;
  if (!showPreview.value || !n || !isBelowRoot(n.path, root)) return '';
  // Only an app's frame says it (PreviewModal `app-dirty`). Not asked of
  // previewAppViewer: the keys are gone by now, and with them the offer.
  const lost = previewAppDirty.value;
  showPreview.value = false;
  previewAppDirty.value = false;
  return lost ? t('e2e.app_closed_unsaved', { name: n.basename }) : '';
}

/** The vault locked (or was locked): its keys leave the ring, and what this
 *  explorer shows of it closes. */
function vaultDropKeys(root: string): void {
  e2eRing.lock(root);
  e2eNames.forget(root);
  e2eRingVer.value++;
  // An app's frame on a file of the vault goes with its keys (filex 0.56);
  // what it had not saved is said with the lock (vaultLocked).
  vaultLockUnsaved = closePreviewOnLock(root);
  if (vaultUnder(quickLookTarget.value?.path, root)) quickLookOpen.value = false;
  vaultForgetUrls(root, true);
}

function vaultLocked(root: string, why: 'idle' | 'manual'): void {
  const unsaved = vaultLockUnsaved;
  vaultLockUnsaved = '';
  if (why === 'idle') {
    const said = t('e2e.vault.locked_idle_toast', { name: wireBasename(root) });
    showToast({ message: unsaved ? `${said} ${unsaved}` : said }, unsaved ? 12000 : 8000);
  } else if (unsaved) {
    showToast({ message: unsaved }, ERROR_TOAST_MS);
  }
  if (e2eRoot.value === root || vaultUnder(qualify(currentPath.value), root)) {
    showE2eSettings.value = false;
    void load(paneToUser(root));
  }
  void splitPaneRef.value?.reload();
}

function vaultChanged(root: string): void {
  vaultForgetUrls(root, false);
  if (e2eRoot.value === root) void load();
  void splitPaneRef.value?.reload();
}

/* --- wiring:e2 recovery ------------------------------------------------
 *
 * Two more ways into a locked folder, and one way to give an old folder
 * those ways. The password path above is untouched, and nothing here runs
 * without an explicit user action.
 */

/** Unlock without the password: user recovery key, or the operator's escrow
 *  key. The escrow branch announces itself to the server first. */
async function e2eRecoverUnlock(payload: { mode: 'recovery' | 'escrow'; value: string }) {
  if (!e2eMarker.value || !e2eRoot.value) return;
  e2eRecoverBusy.value = true;
  e2eRecoverErr.value = null;
  try {
    let fmk: CryptoKey | null = null;
    if (payload.mode === 'recovery') {
      fmk = await unlockWithRecoveryKey(e2eMarker.value, payload.value);
      if (!fmk) {
        e2eRecoverErr.value = t('e2e.recover.wrong_recovery');
        return;
      }
    } else {
      let priv: CryptoKey;
      try {
        priv = await importEscrowPrivateKey(payload.value);
      } catch {
        e2eRecoverErr.value = t('e2e.recover.bad_escrow_key');
        return;
      }
      fmk = await unlockWithEscrowKey(e2eMarker.value, priv);
      if (!fmk) {
        e2eRecoverErr.value = t('e2e.recover.wrong_escrow');
        return;
      }
      /* ⚠ Announce BEFORE unlocking, and treat a failure to announce as a
       * failure to unlock. The server hands out a nonce sealed to the escrow
       * public key; returning it proves the key was really here, and that is
       * what earns the owner their notification.
       *
       * ⚠⚠ This is not enforcement and must never be described as such. An
       * operator holding the escrow private key can decrypt the same folder
       * offline, with a script, and this code will never run. Refusing to
       * unlock on a failed announcement only keeps the honest path honest. */
      try {
        const ch = await api.e2eEscrowChallenge(e2eRoot.value);
        const nonce = new Uint8Array(
          await crypto.subtle.decrypt(
            { name: 'RSA-OAEP' },
            priv,
            b64ToBytes(ch.challenge).buffer as ArrayBuffer,
          ),
        );
        await api.e2eEscrowUsed({
          path: e2eRoot.value,
          id: ch.id,
          nonce: bytesToB64(nonce),
        });
      } catch (err) {
        e2eRecoverErr.value = t('e2e.recover.notify_failed');
        emit('error', {
          message: (err as Error).message,
          context: { op: 'e2e-escrow-notify' },
        });
        return;
      }
    }
    if (!(await e2eAdoptKeys(e2eRoot.value, e2eMarker.value, fmk))) {
      e2eRecoverErr.value = t('e2e.names.key_failed');
      return;
    }
    showRecoveryUnlock.value = false;
    flashToast(
      payload.mode === 'escrow' ? t('e2e.recover.escrow_done') : t('e2e.recover.recovery_done'),
    );
    await load();
    /* wiring:e2 password — a recovery key that was used is a password that
       was lost (or leaked): a new one is set before the folder is used. The
       key stays in this tab's memory only for that, and closing the dialog
       locks the folder. Escrow is the operator's door and resets nothing. */
    if (payload.mode === 'recovery') {
      e2eRecoveryInHand = payload.value;
      e2eOpenPasswordChange('reset');
    }
  } catch (err) {
    e2eRecoverErr.value = (err as Error).message;
  } finally {
    e2eRecoverBusy.value = false;
  }
}

/** Open the recovery dialog from the lock screen. The marker was cached by
 *  the last unlock attempt; fetch it if the user came straight here. */
async function openRecoveryUnlock() {
  if (!e2eMarker.value && e2eRoot.value) {
    const read = await readFolderMarker(api, e2eRoot.value);
    e2eMarker.value = 'marker' in read ? read.marker : null;
  }
  e2eRecoverErr.value = null;
  showRecoveryUnlock.value = true;
}

/** Give a pre-0.31 folder a recovery key, in place, using the password the
 *  user just typed. The files are NOT rewritten — only the marker is. */
async function e2eDoUpgrade() {
  if (!e2eMarker.value || !e2eRoot.value || !e2eUpgradePw.value) return;
  e2eUpgradeBusy.value = true;
  try {
    const up = await upgradeMarkerV1(e2eMarker.value, e2eUpgradePw.value, {
      escrowPublicKey: e2eEscrowPub.value,
    });
    const markerFile = new File([JSON.stringify(up.marker)], E2E_MARKER_NAME, {
      type: 'application/json',
    });
    await api.uploadMultipart(e2eRoot.value, [markerFile]);
    e2eMarker.value = up.marker;
    e2eNames.setMarker(e2eRoot.value, up.marker);
    e2eUpgradeOffer.value = false;
    e2eUpgradePw.value = '';
    recoveryKeyValue.value = up.recoveryKey;
    recoveryKeyFolder.value = wireBasename(e2eRoot.value);
    recoveryKeyVariant.value = 'upgraded';
    showRecoveryKey.value = true;
  } catch (err) {
    emit('error', { message: (err as Error).message, context: { op: 'e2e-upgrade' } });
    flashToast(t('e2e.upgrade.failed'));
  } finally {
    e2eUpgradeBusy.value = false;
  }
}

/* wiring:e2 escrow-offer ------------------------------------------- */

/** Whether this folder could be given an escrow slot, and whether its owner
 *  has already answered. Drives the way-back button in the unlocked strip. */
const e2eEscrowOfferState = computed(() => escrowOfferState(e2eMarker.value, e2eEscrowKid.value));

/** The way back. Somebody who said no last month can say yes today without
 *  deleting and re-creating the folder — but the password is long gone from
 *  memory, so they type it. That is not friction to be smoothed away: it is
 *  the same proof of ownership the offer at unlock had, and handing the
 *  operator a key deserves it. */
function e2eOpenEscrowOffer() {
  e2eEscrowOfferMode.value = 'manual';
  e2eEscrowPw.value = '';
  e2eEscrowErr.value = '';
  e2eEscrowOffer.value = true;
}

/** Write a marker back to the folder and adopt it as the one we are holding.
 *  Both escrow-offer answers change only `.filex-e2e.json`. */
async function e2eWriteMarker(next: E2eMarker) {
  const file = new File([JSON.stringify(next)], E2E_MARKER_NAME, { type: 'application/json' });
  await api.uploadMultipart(e2eRoot.value, [file]);
  e2eMarker.value = next;
  e2eNames.setMarker(e2eRoot.value, next);
}

/** Accept: seal this folder's master key to the installation's escrow key.
 *  No file is re-encrypted or moved — only the marker gains a slot. */
async function e2eAcceptEscrow() {
  const marker = e2eMarker.value;
  const pub = e2eEscrowPub.value;
  if (!marker || !pub || !e2eRoot.value || e2eEscrowBusy.value) return;
  if (!e2eEscrowPw.value) {
    e2eEscrowErr.value = t('e2e.escrowoffer.password_required');
    return;
  }
  e2eEscrowBusy.value = true;
  e2eEscrowErr.value = '';
  try {
    // ⚠ The kid comes from the installation's CURRENT key, via the marker
    // addEscrowSlot writes — never from anything the UI is displaying. The
    // sibling bug went the other way (the dialog labelled a folder's slot
    // with the installation's kid); writing the installation's kid into a
    // slot sealed to some other key would be the same lie in reverse.
    const next = await addEscrowSlot(marker, e2eEscrowPw.value, pub);
    await e2eWriteMarker(next);
    e2eEscrowOffer.value = false;
    e2eEscrowPw.value = '';
    flashToast(t('e2e.escrowoffer.done'));
  } catch (err) {
    // A wrong password is the ordinary case here and reads as a typo, not
    // as a broken folder; anything else is worth reporting.
    if ((err as Error)?.name === 'E2eDecryptError') {
      e2eEscrowErr.value = t('e2e.escrowoffer.wrong_password');
    } else {
      e2eEscrowErr.value = t('e2e.escrowoffer.failed');
      emit('error', { message: (err as Error).message, context: { op: 'e2e-escrow-offer' } });
    }
  } finally {
    e2eEscrowBusy.value = false;
  }
}

/** Not now. Recorded IN THE FOLDER, so the same person on another device is
 *  not asked again and the answer survives a cleared browser. A question
 *  that returns every single unlock is how people learn to click past
 *  security dialogs without reading them. */
async function e2eDeclineEscrow() {
  const marker = e2eMarker.value;
  if (!marker || !e2eRoot.value || e2eEscrowBusy.value) return;
  e2eEscrowBusy.value = true;
  try {
    await e2eWriteMarker(declineEscrowSlot(marker, new Date().toISOString()));
    e2eEscrowOffer.value = false;
    e2eEscrowPw.value = '';
    flashToast(t('e2e.escrowoffer.declined_toast'));
  } catch (err) {
    // ⚠ Fail towards asking again rather than towards silence: if the
    // refusal could not be written, the honest state is "not answered yet".
    e2eEscrowErr.value = t('e2e.escrowoffer.decline_failed');
    emit('error', { message: (err as Error).message, context: { op: 'e2e-escrow-decline' } });
  } finally {
    e2eEscrowBusy.value = false;
  }
}

/** Close the way-back panel without answering anything. Distinct from
 *  declining: they answered once already, and re-recording the same refusal
 *  would overwrite the date it was actually made. */
function e2eCloseEscrowOffer() {
  e2eEscrowOffer.value = false;
  e2eEscrowPw.value = '';
  e2eEscrowErr.value = '';
}

/** Decline the offer. The folder keeps working exactly as it did, and the
 *  prompt returns on the next unlock because the risk has not changed. */
function e2eDeclineUpgrade() {
  e2eUpgradeOffer.value = false;
  e2eUpgradePw.value = '';
}


/* --- wiring:e2 names ----------------------------------------------------
 *
 * Encrypted file and folder names (docs/E2E-ENCRYPTION.md → "Encrypted
 * names"). The crypto is lib/e2enames.ts, the display side is the name view
 * (composables/useE2eNames). What lives here is the writing side and the
 * switch of an existing folder:
 *
 *   - every name this explorer SENDS into an encrypted-names folder goes
 *     through `e2eWireName` (new folder, rename) or `e2eEncryptUploads`
 *     (upload) — there is no other door, and none falls back to plaintext;
 *   - a name is sealed for the folder it is in (its folder id, lib/e2enames),
 *     so a move or copy between folders re-seals it: one queue step per item,
 *     move and rename together (`e2eTransferNamed`); a folder keeps its id,
 *     so nothing inside it is touched;
 *   - a long name's sidecar is written before the item; it is never deleted
 *     with the item, because it is a pure function of the name and a restore
 *     needs it;
 *   - searching inside such a folder is done here, in the browser
 *     (`e2eSearchInside`), because the server can no longer read the names;
 *   - raising a folder from level 1 to level 2 (its settings, never an offer)
 *     renames what is there, resumably (lib/e2enamepass, `e2eRaiseLevel`).
 */

/** A name the folder cannot hold (see lib/e2enames `namePlainProblem`). */
class E2eNameRefused extends Error {
  constructor(public problem: string) {
    super(`e2e: invalid name (${problem})`);
    this.name = 'E2eNameRefused';
  }
}

/**
 * The name to SEND for a plaintext name written into `dirWire`: the stored
 * (ciphertext) name inside an encrypted-names folder, the name itself
 * anywhere else. A long name's sidecar is uploaded first. Throws when the
 * folder's names are encrypted but it is locked — never falls back to the
 * plaintext.
 */
async function e2eWireName(
  dirWire: string,
  plainName: string,
  opts: { isDir?: boolean; keepIdOf?: string; root?: string } = {},
): Promise<string> {
  await e2eKnowRootOf(dirWire, opts.root);
  if (!e2eNames.writesEncrypted(dirWire)) return plainName;
  const problem = namePlainProblem(plainName);
  if (problem) throw new E2eNameRefused(problem);
  const enc = await e2eNames.nameForWrite(dirWire, plainName, opts);
  if (!enc) return plainName;
  if (enc.sidecar) {
    await api.uploadMultipart(dirWire, [
      new File([enc.sidecar.content], enc.sidecar.name, { type: 'text/plain' }),
    ]);
  }
  return enc.stored;
}

/**
 * Make sure the name view knows whether `dirWire` sits in an encrypted-names
 * folder BEFORE a name is sent there. The listing on screen normally taught
 * it already; this closes the gap where it did not (a write racing the first
 * listing), because the fallback of a gap is sending a plaintext name.
 * `root`: the encrypted folder it is in, when the caller knows it.
 */
async function e2eKnowRootOf(dirWire: string, root = e2eRoot.value): Promise<void> {
  if (!root) return;
  const d = dirWire.replace(/\/+$/, '');
  const r = root.replace(/\/+$/, '');
  if (d === r || d.startsWith(r.endsWith('://') ? r : `${r}/`)) await e2eNames.markerFor(root);
}

/**
 * wiring:e2 names — a move or copy that crosses folders inside an
 * encrypted-names folder. A name is sealed for the folder it is in
 * (lib/e2enames → folder ids), so each item arrives under a name sealed for
 * its NEW folder: one queue step per item, the move and the rename together
 * (api.transferNamed — the server moves onto the literal new name, so nothing
 * stops half-way). A folder keeps its id, so nothing inside it is touched. A
 * long name's sidecar is written into the target first.
 *
 * Null when this is not such a transfer (the ordinary path applies): the
 * target is not inside an encrypted-names folder, or the sources are not all
 * inside the same one (the server's boundary guard refuses those anyway).
 */
async function e2eTransferNamed(
  kind: 'copy' | 'move',
  sources: string[],
  targetWire: string,
  originWire?: string,
): Promise<{ ops: PendingOpDto[]; undo: (() => Promise<{ queued: boolean }>) | null } | null> {
  await e2eKnowRootOf(targetWire);
  const root = e2eNames.writesEncrypted(targetWire);
  if (!root || !e2eRing.names(root)) return null;
  if (!sources.every((src) => e2eNames.rootOf(src) === root)) return null;
  const ops: PendingOpDto[] = [];
  const back: Array<{ moved: string; origin: string; name: string }> = [];
  const same = (a: string, b: string) => a.replace(/\/+$/, '') === b.replace(/\/+$/, '');
  // The names already in the target: a copy next to its original (or onto a
  // taken name) is numbered the way an upload conflict is — the server cannot
  // invent a name there, only the browser can.
  let taken = new Set<string>();
  try {
    taken = new Set(((await api.index(targetWire)).files ?? []).map((f) => f.basename));
  } catch {
    /* the server refuses a taken name anyway */
  }
  for (const src of sources) {
    const origin = wireParent(src);
    if (kind === 'move' && same(origin, targetWire)) continue;
    const stored = wireBasename(src);
    const dec = await e2eNames.plainNameOf(src);
    if (!dec || dec.state === 'unreadable' || dec.name === null) {
      throw new Error(t('e2e.names.move_unreadable'));
    }
    const isDir = await e2eIsDir(src);
    const opts = isDir ? { keepIdOf: src } : {};
    let enc = await e2eNames.nameForWrite(targetWire, dec.name, opts);
    if (!enc) return null;
    for (let i = 2; kind === 'copy' && taken.has(enc.stored) && i < 100; i++) {
      enc = (await e2eNames.nameForWrite(targetWire, numberedName(dec.name, i), opts))!;
    }
    if (taken.has(enc.stored)) throw new Error(t('e2e.names.move_taken', { name: dec.name }));
    taken.add(enc.stored);
    if (enc.sidecar) {
      await api.uploadMultipart(targetWire, [
        new File([enc.sidecar.content], enc.sidecar.name, { type: 'text/plain' }),
      ]);
    }
    const { op } = await api.transferNamed(kind, src, targetWire, enc.stored, originWire);
    pendingOps.register(op);
    ops.push(op);
    back.push({ moved: wireJoin(targetWire, enc.stored), origin, name: stored });
  }
  const undo =
    kind === 'move'
      ? async () => {
          for (const b of back) {
            const { op } = await api.transferNamed('move', b.moved, b.origin, b.name);
            pendingOps.register(op);
          }
          return { queued: true };
        }
      : null;
  return { ops, undo };
}

/** Is the item at `wire` a folder? From a row on screen, else from its
 *  parent's listing (a stored name alone cannot say for a plaintext one). */
async function e2eIsDir(wire: string): Promise<boolean> {
  const known =
    files.value.find((f) => f.path === wire) ??
    (splitPaneRef.value?.visibleNodes() ?? []).find((f: FileNode) => f.path === wire);
  if (known) return known.type === 'dir';
  const c = classifyStoredName(wireBasename(wire)).kind;
  if (c === 'dir' || c === 'longdir') return true;
  if (c === 'file' || c === 'long') return false;
  try {
    const res = await api.index(wireParent(wire));
    return (res.files ?? []).some((f) => f.path === wire && f.type === 'dir');
  } catch {
    return false;
  }
}

/** Folders visited, at most, by one in-browser search. */
const E2E_SEARCH_MAX_DIRS = 2000;

/**
 * Search inside an encrypted-names folder, in the browser: the server stores
 * ciphertext names, so its index cannot match anything a person types. Walks
 * the folder breadth-first from `target`, decrypting each listing, and
 * matches with the same fold the name filter uses. Null when `target` is not
 * inside such a folder (the server search applies). A locked folder answers
 * with no rows and its root, so the lock screen shows.
 */
async function e2eSearchInside(target: string, q: string): Promise<ManagerResponse | null> {
  const root = e2eNames.writesEncrypted(target);
  if (!root) return null;
  const idx = target.indexOf('://');
  const adapterName = idx === -1 ? adapter.value : target.slice(0, idx);
  const base: ManagerResponse = {
    adapter: adapterName,
    storages: configStorages.value.map((st) => st.name),
    dirname: target,
    read_only: false,
    files: [],
    e2e_root: root,
  };
  if (!e2eRing.names(root)) return base;
  const hits: FileNode[] = [];
  const queue = [target];
  let dirs = 0;
  while (queue.length > 0 && hits.length < MANAGER_SEARCH_PAGE && dirs < E2E_SEARCH_MAX_DIRS) {
    const dir = queue.shift()!;
    dirs++;
    let res: ManagerResponse;
    try {
      res = await api.index(dir);
    } catch {
      continue;
    }
    const rows = filterListing(await e2eNames.decorate(res.files ?? [], { root }));
    for (const r of rows) {
      if (r.type === 'dir') queue.push(r.path);
      if (nameMatches(r.basename, q)) hits.push(r);
      if (hits.length >= MANAGER_SEARCH_PAGE) break;
    }
  }
  return { ...base, files: hits, truncated: queue.length > 0 } as ManagerResponse;
}

/* Encryption level (docs/E2E-ENCRYPTION.md → "Encryption levels"): a
 * property of the folder, shown in the strip and changed only in the
 * folder's encryption settings — never offered after an unlock. */
const showE2eSettings = ref(false);

/* wiring:e2 names — the marker in hand is the marker of the folder we are IN.
 * It used to be whichever folder was unlocked last, so stepping from one
 * unlocked encrypted folder into another kept the first one's answers (and
 * its offers, and the password held for them) on screen over the second.
 * A different root drops every open offer and the password held for it. */
watch(e2eRoot, async (root, prev) => {
  if (root === prev) return;
  e2eUnlockErr.value = '';
  e2eUpgradeOffer.value = false;
  e2eUpgradePw.value = '';
  e2eEscrowOffer.value = false;
  e2eEscrowPw.value = '';
  showE2eSettings.value = false;
  e2eNamesErr.value = '';
  e2eNamesProgress.value = null;
  e2eUnsupported.value = [];
  if (!root) {
    e2eMarker.value = null;
    return;
  }
  const m = e2eNames.markerCached(root);
  e2eMarker.value = m === undefined ? null : m;
  if (m === undefined) {
    const fetched = await e2eNames.markerFor(root);
    if (e2eRoot.value === root) e2eMarker.value = fetched;
  }
});
const e2eNamesBusy = ref(false);
const e2eNamesErr = ref('');
const e2eNamesProgress = ref<NamePassProgress | null>(null);
let e2eNamesStop = false;

const e2eLevel = computed(() => {
  void e2eRingVer.value;
  return encryptionLevel(e2eMarker.value);
});
const e2eNamesOn = computed(() => e2eLevel.value !== 'content');
const e2eCanRaise = computed(() => {
  void e2eRingVer.value;
  return canRaiseToNames(e2eMarker.value);
});
/** Rows in view whose names need the pass: never encrypted (a WebDAV
 *  write), or moved in over WebDAV and so sealed for another folder. Shown,
 *  flagged, and fixed from the settings by the same pass (lib/e2enamepass). */
const e2ePlainNamed = computed(() =>
  e2eNamesOn.value
    ? files.value.filter((f) => f.e2e_name_state === 'plain' || f.e2e_name_state === 'unreadable').length
    : 0,
);

/**
 * Raise the folder from level 1 to level 2 (or resume that, or encrypt names
 * that arrived in the clear later). The marker is written FIRST — v3, a fresh
 * name key and root id, `pending` — and only then is a single entry renamed;
 * `pending` is cleared when the pass finishes with nothing left over. Contents
 * are not touched: this is renames only.
 */
async function e2eRaiseLevel(): Promise<boolean> {
  const root = e2eRoot.value;
  const fmk = root ? e2eRing.get(root) : undefined;
  let marker = e2eMarker.value;
  if (!root || !fmk || !marker || e2eNamesBusy.value) return false;
  showE2eSettings.value = false;
  e2eNamesBusy.value = true;
  e2eNamesErr.value = '';
  e2eNamesStop = false;
  try {
    if (!markerHasNames(marker)) {
      const started = await enableNames(marker, fmk);
      await e2eWriteMarker(started.marker);
      e2eRing.setNames(root, started.names);
      e2eRingVer.value++;
      marker = started.marker;
    }
    const nk = e2eRing.names(root);
    if (!nk) throw new Error('e2e: the folder name key is missing');
    e2eNamesProgress.value = { renamed: 0, failed: 0, seen: 0 };
    const prog = e2eNamesProgress.value;
    await runNamePass(nk, root, {
      list: async (dir) => (await api.index(dir)).files ?? [],
      readSidecar: async (dir, name) => {
        try {
          return new TextDecoder().decode(await api.fetchArrayBuffer(wireJoinPath(dir, name)));
        } catch {
          return null;
        }
      },
      writeSidecar: async (dir, name, content) => {
        await api.uploadMultipart(dir, [new File([content], name, { type: 'text/plain' })]);
      },
      // A folder rename is a job of the queue where the server has one: the
      // queue keeps order, so a folder is renamed after its contents.
      rename: async (dir, row, to) => {
        if (row.type === 'dir' && serverQueues('rename')) {
          const job = (await api.renameQueued(dir, row.path, to)).op;
          if (job) pendingOps.register(job);
        } else {
          await api.rename(dir, row.path, to);
        }
      },
      stopped: () => e2eNamesStop,
    }, prog);
    if (e2eNamesStop) {
      flashToast(t('e2e.names.stopped', { n: prog.renamed }));
      return false;
    }
    if (prog.failed > 0) {
      e2eNamesErr.value = t('e2e.names.partial', { n: prog.failed });
      return false;
    }
    // The marker as it is NOW (a conversion may have written it meanwhile).
    const current = e2eMarker.value ?? marker;
    if (current.names?.pending) await e2eWriteMarker(finishNames(current));
    e2eNamesProgress.value = null;
    flashToast(t('e2e.names.done', { n: prog.renamed }));
    return true;
  } catch (err) {
    e2eNamesErr.value = t('e2e.names.failed');
    emit('error', { message: (err as Error).message, context: { op: 'e2e-names' } });
    return false;
  } finally {
    e2eNamesBusy.value = false;
    await load();
  }
}

/* --- wiring:e2 convert --------------------------------------------------
 *
 * Encrypting a folder that already exists, in place (docs/E2E-ENCRYPTION.md →
 * "Encrypting a folder you already have"). The same dialog as creating one
 * (EncryptedFolderModal, `existing`), then:
 *
 *   1. the key file is written FIRST, conversion pending (`conv`, and at level
 *      2 the names pending too) — from then on the server treats the folder
 *      as encrypted, and the password opens it;
 *   2. every file is encrypted over itself (lib/e2econvert), each write one
 *      the server keeps no plaintext version of; resumable by the magic;
 *   3. at level 2 the names pass (e2eRaiseLevel) renames what is there;
 *   4. the key file drops `conv`, and what filex holds from before goes:
 *      thumbnails and extracted content always, versions and trash entries
 *      as chosen in the dialog (recorded in the key file, so a resumed run
 *      honours the same choice).
 */
const e2eConvTarget = ref<FileNode | null>(null);
const e2eConvRunning = ref(false);
const e2eConvErr = ref('');
const e2eConvProgress = ref<ConvertProgress | null>(null);
let e2eConvStop = false;
let e2eConvAbort: AbortController | null = null;
/** The large file being converted right now, and how far its upload is. */
const e2eConvLarge = ref<{ name: string; percent: number } | null>(null);
const e2eConvPending = computed(() => {
  void e2eRingVer.value;
  return conversionPending(e2eMarker.value);
});

/** A plain folder this person can write, not inside or itself an encrypted one. */
function e2eCanConvert(sel: FileNode[], writable: boolean): boolean {
  const n = sel.length === 1 ? sel[0] : null;
  return (
    !!n &&
    n.type === 'dir' &&
    writable &&
    !e2eActive.value &&
    !n.e2e &&
    !n.e2e_root &&
    !trashActive.value &&
    typeof crypto !== 'undefined' &&
    !!crypto.subtle
  );
}

/** wiring:e2 policy — a folder `e2eCanConvert` accepts, whose answer is `want`. */
function e2eConvertAnswerIs(sel: FileNode[], writable: boolean, want: E2eAnswer): boolean {
  return e2eCanConvert(sel, writable) && e2eAnswerAt(sel[0].path, 'folder') === want;
}

function e2eOpenConvert(n: FileNode) {
  e2eConvTarget.value = n;
  showEncFolder.value = true;
}

/** Any encrypted folder inside `root`? Encrypted folders do not nest. */
async function e2eConvFindNested(root: string): Promise<boolean> {
  const queue = [root];
  while (queue.length) {
    const dir = queue.shift()!;
    const res = await api.index(dir);
    if (dir !== root && typeof res.e2e_root === 'string' && res.e2e_root) return true;
    for (const f of res.files ?? []) {
      if (f.type !== 'dir') continue;
      if (f.e2e) return true;
      queue.push(f.path);
    }
  }
  return false;
}

async function submitConvertFolder(payload: {
  name: string;
  password: string;
  level?: ChoosableLevel;
  cleanup?: { versions: boolean; trash: boolean };
}) {
  const target = e2eConvTarget.value;
  if (!target) return;
  const root = target.path;
  e2eCreateBusy.value = true;
  try {
    if (await e2eConvFindNested(root)) {
      flashToast(t('e2e.convert.nested'));
      return;
    }
    const made = await createEncryptedFolder(payload.password, { escrowPublicKey: e2eEscrowPub.value });
    let marker = made.marker;
    let names = null;
    if (payload.level === 'names') {
      const started = await enableNames(marker, made.fmk);
      marker = started.marker;
      names = started.names;
    }
    marker = startConversion(marker, undefined, payload.cleanup ?? { versions: false, trash: false });
    await api.uploadMultipart(root, [
      new File([JSON.stringify(marker)], E2E_MARKER_NAME, { type: 'application/json' }),
    ]);
    // Unlocked in this tab from the start: they just typed the password.
    e2eRing.set(root, made.fmk, names);
    e2eNames.setMarker(root, marker);
    e2eRingVer.value++;
    showEncFolder.value = false;
    e2eConvTarget.value = null;
    // ⚠ The key after the key file is safely written, as when creating.
    recoveryKeyValue.value = made.recoveryKey;
    recoveryKeyFolder.value = payload.name;
    recoveryKeyVariant.value = 'created';
    showRecoveryKey.value = true;
    await load(paneToUser(root));
    await nextTick();
    // The watch on e2eRoot fills the marker in its own tick; this run must not
    // depend on which came first.
    if (e2eRoot.value === root) {
      e2eMarker.value = marker;
      void e2eRunConversion();
    }
  } catch (err) {
    emit('error', { message: (err as Error).message, context: { op: 'e2e-convert' } });
    showToast({ message: failureText(err, t('e2e.convert.failed')) }, ERROR_TOAST_MS);
  } finally {
    e2eCreateBusy.value = false;
  }
}

/** Steps 2–4, for the folder the main pane is in. Resumes where it stopped. */
async function e2eRunConversion() {
  const root = e2eRoot.value;
  const fmk = root ? e2eRing.get(root) : undefined;
  const marker = e2eMarker.value;
  if (!root || !fmk || !marker || !conversionPending(marker) || e2eConvRunning.value) return;
  e2eConvRunning.value = true;
  e2eConvErr.value = '';
  e2eConvStop = false;
  /* wiring:e2 convert - Stop also ends a large file's upload in flight; its
     plaintext stays whole on the server until a write commits. */
  const abort = new AbortController();
  e2eConvAbort = abort;
  e2eConvProgress.value = { total: 0, done: 0, skipped: 0, tooBig: 0, failed: 0 };
  const prog = e2eConvProgress.value;
  try {
    await runConversion(
      root,
      {
        list: async (dir) => (await api.index(dir)).files ?? [],
        head: (wire) => api.fetchHead(wire, 16),
        read: (wire) => api.fetchArrayBuffer(wire),
        write: async (dir, row, data, expect) => {
          await api.uploadMultipart(
            dir,
            [new File([data], row.basename, { type: 'application/octet-stream' })],
            undefined,
            { e2e_convert: '1', ...(expect ? { expect } : {}) },
          );
        },
        encrypt: (data) => encryptFile(fmk, data),
        /* wiring:e2 convert - over 200 MB: STREAM (0x02), streamed both ways. */
        writeLarge: async (_dir, row, expect) => {
          e2eConvLarge.value = { name: row.basename, percent: 0 };
          try {
            return await e2eFiles.convertLarge(row, fmk, expect, {
              signal: abort.signal,
              onProgress: (f) => {
                e2eConvLarge.value = { name: row.basename, percent: Math.floor(f * 100) };
              },
            });
          } finally {
            e2eConvLarge.value = null;
          }
        },
        stopped: () => e2eConvStop,
      },
      prog,
      { maxBytes: E2E_MAX_FILE_BYTES },
    );
    if (e2eConvStop) {
      flashToast(t('e2e.convert.stopped', { n: prog.done }));
      return;
    }
    if (prog.tooBig > 0 && prog.failed === 0) {
      e2eConvErr.value = t('e2e.convert.too_large_here', { n: prog.tooBig });
      return;
    }
    if (prog.failed + prog.tooBig > 0) {
      e2eConvErr.value = t('e2e.convert.partial', { n: prog.failed + prog.tooBig });
      return;
    }
    // Level 2: the names, now that every file is ciphertext.
    if (e2eMarker.value?.names?.pending && !(await e2eRaiseLevel())) return;
    const current = e2eMarker.value ?? marker;
    const cleanup = current.conv?.cleanup;
    await e2eWriteMarker(finishConversion(current));
    e2eConvProgress.value = null;
    try {
      const out = await api.e2eCleanup({ path: root, versions: !!cleanup?.versions, trash: !!cleanup?.trash });
      flashToast(
        t('e2e.convert.done', {
          n: prog.done + prog.skipped,
          versions: out.versions_deleted,
          trash: out.trash_purged,
        }),
      );
    } catch (err) {
      flashToast(t('e2e.convert.cleanup_failed'));
      emit('error', { message: (err as Error).message, context: { op: 'e2e-convert-cleanup' } });
    }
  } catch (err) {
    e2eConvErr.value = failureText(err, t('e2e.convert.failed'));
    emit('error', { message: (err as Error).message, context: { op: 'e2e-convert' } });
  } finally {
    e2eConvRunning.value = false;
    e2eConvAbort = null;
    await load();
  }
}

/** The strip's Stop: between files, and a large file's upload in flight. */
function e2eStopConversion() {
  e2eConvStop = true;
  e2eConvAbort?.abort();
}

/** From the settings: the password dialog, or the escrow way back. */
function e2eSettingsPassword() {
  showE2eSettings.value = false;
  e2eOpenPasswordChange('change');
}
function e2eSettingsEscrow() {
  showE2eSettings.value = false;
  e2eOpenEscrowOffer();
}

/* --- wiring:e2 password -------------------------------------------------
 *
 * Changing an encrypted folder's password (docs/E2E-ENCRYPTION.md →
 * "Changing the password"). The crypto is lib/e2ecrypto (`changePassword`,
 * `startRekey`, `rewrapFileKey`, `finishRekey`); the dialog is
 * E2eChangePasswordModal. What lives here:
 *
 *   - the order of writes: the key file first, THEN the announcement (the
 *     server records it and tells the owner), THEN — for a re-key — the
 *     re-wrap of every file, which is resumable because the marker already
 *     holds the previous folder key;
 *   - the reset after a recovery-key unlock: the key used is kept in memory
 *     only for this, and closing the dialog locks the folder.
 */
const showPwChange = ref(false);
const pwMode = ref<'change' | 'reset'>('change');
const pwBusy = ref(false);
const pwErr = ref<string | null>(null);
/** The recovery key that just unlocked the folder, for the forced reset. */
let e2eRecoveryInHand: string | null = null;
/** Re-wrap in progress (a re-key), and what it has done so far. */
const e2eRekeyBusy = ref(false);
const e2eRekeyErr = ref('');
const e2eRekeyProgress = ref<{ done: number; failed: number } | null>(null);

const e2eRekeyPending = computed(() => {
  void e2eRingVer.value;
  return rekeyPending(e2eMarker.value);
});
const e2ePwNeedsRekey = computed(() => !!e2eMarker.value && passwordChangeNeedsRekey(e2eMarker.value));

/* #630 - somebody's access was taken away. They may still know the password:
 * the folder is only closed to them with a new key, so the dialog that took the
 * access away offers this one too. */
const pwSuggestKey = ref(false);
/** The folder to be opened with its password first. */
let e2eKeyChangeWanted = '';
/** The encrypted folder (never a vault: its key is not changed) that the
 *  access dialog is about, itself or something in it. */
const permE2eRoot = computed(() => {
  const n = permTarget.value;
  if (!n || vault.rootOf(n.path) || n.e2e_vault) return '';
  if (n.type === 'dir' && n.e2e) return n.path;
  const root = e2eNames.rootOf(n.path, (typeof n.e2e_root === 'string' && n.e2e_root) || (e2eActive.value ? e2eRoot.value : null));
  return root ?? (e2eActive.value && qualify(currentPath.value) === n.path ? e2eRoot.value : '');
});
async function e2eChangeKeyOf(root: string): Promise<void> {
  if (!root) return;
  showPerm.value = false;
  e2eKeyChangeWanted = root;
  if (e2eRoot.value !== root) {
    activePane.value = 'main';
    await load(paneToUser(root));
  }
  if (e2eLocked.value) flashToast(t('e2e.password.unlock_first'));
  e2eKeyChangeNow();
}
/** Opens the change once the folder it was asked for is open here. */
function e2eKeyChangeNow(): void {
  if (!e2eKeyChangeWanted || e2eRoot.value !== e2eKeyChangeWanted || !e2eUnlocked.value || !e2eMarker.value) return;
  e2eKeyChangeWanted = '';
  e2eOpenPasswordChange('change');
  pwSuggestKey.value = true;
}
watch([e2eUnlocked, e2eMarker], e2eKeyChangeNow);
// Gone elsewhere instead of typing the password: not asked for any more.
watch(e2eRoot, (root) => {
  if (root !== e2eKeyChangeWanted) e2eKeyChangeWanted = '';
});

function e2eOpenPasswordChange(mode: 'change' | 'reset') {
  pwSuggestKey.value = false;
  pwMode.value = mode;
  pwErr.value = null;
  showPwChange.value = true;
}

/** × on the dialog. In 'reset' mode that is "lock the folder instead". */
function e2eClosePasswordChange() {
  if (pwBusy.value) return;
  if (pwMode.value === 'reset') {
    e2eLock();
    return;
  }
  showPwChange.value = false;
}

async function e2eSubmitPassword(payload: E2eChangePasswordPayload) {
  const root = e2eRoot.value;
  const marker = e2eMarker.value;
  if (!root || !marker || pwBusy.value) return;
  const cred: E2eCredential | null =
    payload.proof ?? (e2eRecoveryInHand ? { recoveryKey: e2eRecoveryInHand } : null);
  if (!cred) {
    pwErr.value = t('e2e.password.current_required');
    return;
  }
  const via: 'password' | 'recovery_key' = 'recoveryKey' in cred ? 'recovery_key' : 'password';
  pwBusy.value = true;
  pwErr.value = null;
  try {
    if (!payload.rotate) {
      const next = await changePassword(marker, cred, payload.newPassword);
      await e2eWriteMarker(next);
      e2eRecoveryInHand = null;
      showPwChange.value = false;
      /* Nothing to announce: the server sees the key file rewritten, records
         the change and tells the folder's owner itself (e2e/slotchange). */
      flashToast(t('e2e.password.done'));
      return;
    }
    // A re-key: the key file first (new folder key, previous one sealed
    // inside it), then the keys in memory, then the recovery key if a new
    // one was issued, then the file keys.
    const start = await startRekey(marker, cred, payload.newPassword, {
      escrowPublicKey: e2eEscrowPub.value,
    });
    await e2eWriteMarker(start.marker);
    // A pre-0.31 folder's "add a recovery key" offer is moot now: the re-key
    // gave it a recovery key (and a folder key of its own).
    e2eUpgradeOffer.value = false;
    e2eUpgradePw.value = '';
    e2eRing.set(root, start.fmk, start.names ?? e2eRing.names(root) ?? null, start.previous);
    e2eRingVer.value++;
    e2eRevokeAll();
    e2eRecoveryInHand = null;
    showPwChange.value = false;
    if (start.recoveryKeyIsNew) {
      recoveryKeyValue.value = start.recoveryKey;
      recoveryKeyFolder.value = wireBasename(root);
      recoveryKeyVariant.value = 'replaced';
      showRecoveryKey.value = true;
    }
    await e2eRunRekey();
  } catch (err) {
    if (err instanceof E2eDecryptError) {
      pwErr.value = via === 'recovery_key' ? t('e2e.password.wrong_recovery') : t('e2e.password.wrong_current');
    } else if (err instanceof E2eRekeyEscrowError) {
      pwErr.value = t('e2e.password.escrow_blocked');
    } else {
      pwErr.value = t('e2e.password.failed');
      emit('error', { message: (err as Error).message, context: { op: 'e2e-password' } });
    }
  } finally {
    pwBusy.value = false;
  }
}

/** One file, back where it was, under the same stored name. */
async function e2eWriteBack(dir: string, name: string, bytes: ArrayBuffer, expect?: string): Promise<void> {
  const file = new File([bytes], name, { type: 'application/octet-stream' });
  const only = expect ? { expect } : undefined;
  if (chunked.shouldChunk(file)) {
    await chunked.uploadFile({ path: dir, file, commitQuery: only });
    return;
  }
  await api.uploadMultipart(dir, [file], undefined, only);
}

/** One file's key under the folder's new key; whether it is an encrypted file. */
async function e2eRewrapRow(dir: string, row: FileNode, previous: CryptoKey, fmk: CryptoKey): Promise<{ encrypted: boolean; written: boolean }> {
  /* wiring:e2 stream — a large file is re-wrapped from its header; its
     body is re-sent unread instead of being held in memory. */
  if ((row.size ?? 0) > E2E_MAX_FILE_BYTES) {
    const done = await e2eFiles.rewrapLarge(row, previous, fmk);
    return { encrypted: done, written: done };
  }
  const data = await api.fetchArrayBuffer(row.path, { fresh: true });
  if (!hasMagic(data)) return { encrypted: false, written: false }; // never encrypted (a DAV write, a sidecar)
  const out = await rewrapFileKey(data, previous, fmk);
  if (out) await e2eWriteBack(dir, row.basename, out);
  return { encrypted: true, written: !!out };
}

/** #630 - the files open for editing get the new key first, each with its
 *  session (lib/coeditRekey). Answers how many could not be moved. */
function e2eMoveSessions(root: string, previous: CryptoKey, fmk: CryptoKey, log: HeaderLog): Promise<number> {
  const rowOf = async (path: string) => {
    const dir = wireParentPath(path);
    const row = ((await api.index(dir)).files ?? []).find((f) => f.path === path);
    return { dir, row, sig: row ? `${row.size ?? 0}:${row.last_modified ?? 0}` : '' };
  };
  return moveSessions(api.coeditRekey, {
    root,
    previous,
    fmk,
    rewrap: async (path) => {
      const was = await rowOf(path);
      if (!was.row) return null;
      if ((await e2eRewrapRow(was.dir, was.row, previous, fmk)).written) log.wrote(path, was.sig);
      return log.of(path, (await rowOf(path)).sig);
    },
  });
}

/** The re-wrap pass: every encrypted file under `dir`, children first. A file
 *  already under the new key is skipped (rewrapFileKey answers null), so
 *  running it again after an interruption finishes the job. */
async function e2eRekeyPass(dir: string, previous: CryptoKey, fmk: CryptoKey, log: HeaderLog): Promise<void> {
  const prog = e2eRekeyProgress.value!;
  let res: ManagerResponse;
  try {
    res = await api.index(dir);
  } catch {
    prog.failed++;
    return;
  }
  for (const row of res.files ?? []) {
    if (row.basename === E2E_MARKER_NAME) continue;
    if (row.type === 'dir') {
      await e2eRekeyPass(row.path, previous, fmk, log);
      continue;
    }
    try {
      const r = await e2eRewrapRow(dir, row, previous, fmk);
      if (r.written) log.wrote(row.path, `${row.size ?? 0}:${row.last_modified ?? 0}`);
      if (r.encrypted) prog.done++;
    } catch {
      prog.failed++;
    }
  }
}

/** Run (or resume) the re-wrap; on success drop the previous key from the
 *  key file and from memory. */
async function e2eRunRekey() {
  const root = e2eRoot.value;
  const fmk = root ? e2eRing.get(root) : undefined;
  const previous = root ? e2eRing.previous(root) : undefined;
  if (!root || !fmk || !previous || e2eRekeyBusy.value) return;
  e2eRekeyBusy.value = true;
  e2eRekeyErr.value = '';
  e2eRekeyProgress.value = { done: 0, failed: 0 };
  try {
    // Who has a file open saves it and joins again with the new key, before
    // the files are gone through - and once more after, for a page that still
    // had the old key and opened one meanwhile. In between the others are told:
    // not earlier, or they could not save, and not later, or what they write
    // with the old key could miss its turn.
    const log = new HeaderLog();
    await e2eMoveSessions(root, previous, fmk, log);
    await realtime.e2e.rekeyed(root, previous);
    await e2eRekeyPass(root, previous, fmk, log);
    const prog = e2eRekeyProgress.value;
    prog.failed += await e2eMoveSessions(root, previous, fmk, log);
    if (prog.failed > 0) {
      e2eRekeyErr.value = t('e2e.password.rekey_partial', { n: prog.failed });
      return;
    }
    const marker = e2eMarker.value;
    if (marker && rekeyPending(marker)) await e2eWriteMarker(finishRekey(marker));
    e2eRing.dropPrevious(root);
    e2eRingVer.value++;
    flashToast(t('e2e.password.rekey_done', { n: prog.done }));
  } catch (err) {
    e2eRekeyErr.value = t('e2e.password.failed');
    emit('error', { message: (err as Error).message, context: { op: 'e2e-rekey' } });
  } finally {
    e2eRekeyBusy.value = false;
    await load();
  }
}

/* --- wiring:e2 fxe ------------------------------------------------------
 *
 * Single encrypted files (`.fxe`) and the streamed paths of encrypted
 * folders — docs/E2E-ENCRYPTION.md → "Single encrypted files", "Streaming
 * content", "Downloading a decrypted copy". The work is in
 * composables/useE2eFiles; this block lends it the explorer.
 */


/** `path` without trailing slashes, for comparing wire paths. */
function e2eTrimWire(path: string): string {
  return path.replace(/\/+$/, '');
}

/** The ring's root for a row that IS an unlocked encrypted folder, or null. */
function e2eUnlockedRootRow(n: FileNode | undefined): string | null {
  if (!n || n.type !== 'dir' || n.e2e !== true) return null;
  const want = e2eTrimWire(n.path);
  return e2eRing.roots().find((r) => e2eTrimWire(r) === want) ?? null;
}

/**
 * "Download", when this tab holds the key: a `.fxe` decrypts, a file of an
 * unlocked encrypted folder streams decrypted, and folders or several items
 * become a zip of plaintext made here. False: not ours, the server's
 * download applies.
 */
async function e2eDownloadDecrypted(targets: FileNode[]): Promise<boolean> {
  const single = targets.length === 1 ? targets[0] : null;
  if (single && isFxeRow(single) && !e2eActive.value && !single.e2e_root) {
    await e2eFiles.download(single);
    return true;
  }
  let root: string | null = null;
  if (e2eUnlocked.value) root = e2eRoot.value;
  else if (single) root = e2eUnlockedRootRow(single);
  if (!root && targets.length > 0) {
    // Rows from the split pane, Recent or Starred: their own encrypted root,
    // when every one of them sits in the same unlocked folder.
    const roots = targets.map((n) => e2eNames.rootOf(n.path, n.e2e_root ?? null));
    const first = roots[0];
    if (first && roots.every((r) => r === first)) {
      root = e2eRing.roots().find((r) => e2eTrimWire(r) === e2eTrimWire(first)) ?? null;
    }
  }
  if (!root) return false;
  const fmk = e2eRing.get(root);
  if (!fmk) return false;
  if (single && single.type === 'file') {
    await e2eFiles.downloadFolderFile(single, fmk, e2eRing.previous(root), root);
    return true;
  }
  const here = e2eNames.segmentLabel(qualify(currentPath.value)) ?? wireBasename(qualify(currentPath.value));
  const zipName = `${single ? single.basename : here || 'filex'}.zip`;
  await e2eFiles.downloadDecryptedZip(targets, {
    root,
    fmk,
    previous: e2eRing.previous(root),
    decorate: (rows, o) => e2eNames.decorate(rows, o),
    zipName,
  });
  return true;
}

/** The too-big dialog's way out (E2eTooBigModal): the encrypted bytes as the
 *  server has them — the `.fxe` itself, or the encrypted folder as a zip,
 *  which carries its key file — for `filex decrypt` on the person's computer. */
function e2eDownloadEncryptedInstead() {
  const info = e2eFiles.tooBig.value;
  e2eFiles.closeTooBig();
  if (!info) return;
  if (info.encrypted.kind === 'file') {
    openFileDownload({ path: info.encrypted.path }, { encrypted: true });
    return;
  }
  const folder: FileNode = { path: info.encrypted.path, basename: wireBasename(info.encrypted.path), type: 'dir' };
  void downloadSelection([folder], { encrypted: true });
}
/* === /wiring:e2 fxe === */

/** Drop the shown-once key from memory the moment its dialog closes. */
function closeRecoveryKey() {
  showRecoveryKey.value = false;
  recoveryKeyValue.value = '';
  recoveryKeyFolder.value = '';
}
/* === /wiring:e2 === */
</script>

<template>
  <div
    ref="rootEl"
    class="fe"
    :dir="dir"
    :class="{
      'fe--theme-light': themeMode === 'light',
      'fe--theme-dark': themeMode === 'dark',
      'fe--fill': !!config.fill,
      'fe--is-dragover': dragOver,
      'fe--density-compact': density === 'compact' /* cila:a density */,
      'fe--narrow': isNarrow /* bag:b4 */,
      'fe--beside-details': showInspector && !isNarrow,
      'fe--beside-assistant': showAssistant && assistantButton && !isNarrow,
    }"
    tabindex="-1"
    @dragenter="onDragEnter"
    @dragover="onDragOver"
    @dragleave="onDragLeave"
    @drop="onDropUpload"
    @contextmenu="onContextCanvas"
  >
    <!-- wiring:d1 — the tab strip used to be the explorer's first row, above
         the header and spanning the sidebar too.
         gorunum:v2-topbar — it then moved under the breadcrumb, INSIDE the
         left pane.
         gorunum:v5-panestack — and it is out again, one level up: a tab is a
         location the WINDOW is showing and the split happens within it, so the
         strip spans both panes and each pane carries only its own address.
         See `.fe__stack` below. -->
    <Toolbar
      ref="toolbarRef"
      :view-mode="displayedViewMode /* ui-fix — the active pane's mode */"
      :search-query="searchQuery"
      :trash-active="trashActive"
      :actions="toolbarActions"
      :selection-mode="selectionMode"
      :selection-count="activeTargets().length /* gorunum:v1 — the count the
           selection bar prints. Without it the toolbar counted the ticked rows by
           watching the DOM, which is a second source of truth for something the
           parent already knows.
           pane:p1 — and it is the ACTIVE pane's count, so the number and the
           bar's position can never describe two different panes. */"
      :selection-pane="activePaneId /* pane:p1 — which half the bar mounts into */"
      :paste-enabled="!!clipboard.mode"
      :can-go-up="canGoUp"
      :at-virtual-root="atVirtualRoot"
      :can-write="canWriteHere || offlineWritable"
      :locale="locale"
      :language-row="embedded && !accountSettingsHooks()?.language /* #275 - an embed's own Language row */"
      :narrow="isNarrow /* bag:b4 */"
      :theme="themeMode /* bag:b4 */"
      :inspector-open="showInspector /* koru:k1 */"
      :assistant-button="assistantButton"
      :assistant-open="showAssistant"
      :nav-open="navToggleOn /* gezinti:g1 */"
      :nav-enabled="sideNavEnabled /* gezinti:g1 */"
      :view-modes="allowedViewModes /* gezinti:g1 */"
      :scope-label="driveScopeLabel /* surucu:d1 */"
      :brand-name="config.brand?.name /* gorunum:v3-shell */"
      :brand-mark-url="config.brand?.markUrl /* gorunum:v3-shell */"
      :search-escalates="navView === 'home' /* gorunum:v3-shell */"
      @open-palette="openPaletteWith /* surucu:d1 */"
      @toggle-inspector="toggleInspector /* koru:k1 */"
      @toggle-assistant="toggleAssistant"
      @toggle-nav="toggleSideNav /* gezinti:g1 */"
      @open-theme="showThemeGallery = true /* wiring:c1 */"
      @update:view-mode="setDisplayedViewMode($event) /* ui-fix — to the active pane */"
      @update:search-query="onToolbarSearch /* gorunum:v1-advsearch */"
      @open-advanced-search="openAdvancedSearch /* gorunum:v1-advsearch */"
      @update:density="density = $event"
      @open-shortcut-settings="showShortcutSettings = true /* wiring:c2 */"
      @open-timezone="showTimeZone = true /* zaman:z3 */"
      @open-language="showLanguage = true /* #275 */"
      @new-folder="showNewFolder = true"
      @upload="triggerUpload"
      @refresh="refreshAll /* gorunum:v2-topbar */"
      @go-up="goUp"
      @action="onToolbarAction"
      @open-recents="showRecents = true"
    >
      <!-- gorunum:v3-shell — the host's product mark, at the far left of the
           top bar beside the panel's collapse control. Passed straight
           through: this package has no branding of its own and must not grow
           any.
           ⚠⚠ `v-if="$slots.brand"` is load-bearing, not tidiness. Declaring
           this template unconditionally would hand Toolbar a `brand` slot on
           every mount — an EMPTY one for a host that filled nothing — and a
           slot that exists always is a slot whose fallback content never
           renders. That fallback is `config.brand`, and it is the only door a
           `<filex-explorer>` host has (slots do not reach a Vue custom
           element at all; see ExplorerConfig.brand for the measurement). So:
           slot when there is one, config otherwise. -->
      <template v-if="$slots.brand" #brand><slot name="brand"></slot></template>
      <!-- gorunum:v2-topbar — the host's account-level doors (admin panel,
           settings, sign out), passed straight through. The explorer knows
           nothing about them and must not: they are the EMBEDDER's chrome,
           and an embed with none renders an empty cluster. -->
      <template #header-actions>
        <!-- The bell and the avatar, for a host that cannot fill this slot
             (config.notifications / config.account — the desktop app). The
             web's components, not a copy; the bell sits to the LEFT of the
             avatar, where the web page puts it. -->
        <NotificationBell
          v-if="notifFeed"
          :feed="notifFeed"
          :locale="locale"
          :manage-href="notifManageHref"
          @open="onNotificationOpen"
          @manage="onNotifManage"
        />
        <AccountMenu
          v-if="config.account"
          :actions="accountRows"
          :user="accountPerson"
          :version="capabilitiesData?.release"
          :locale="locale"
          :fallback-label="t('explore.account')"
          @select="onAccountSelect"
        />
        <slot name="header-actions"></slot>
      </template>
    </Toolbar>

    <!-- koru:k1 — fe__main lays the listing body and the inspector panel out
         as flex siblings (row). Without the inspector open it is visually
         identical to the previous direct-child fe__body. -->
    <div class="fe__main" :class="{ 'fe__main--split': splitVisible } /* wiring:d1 */">
    <!-- gezinti:g1 — navigation panel. First child of fe__main, the mirror of
         InspectorPanel on the right; .fe__primary already carries
         `flex: 1 1 auto; min-width: 0` so it absorbs the width with no rule of
         its own. Wide: a docked column (or a 56px icon rail when collapsed).
         Narrow: a drawer over the listing, because a column at 390px leaves
         the files 158px. -->
    <SideNav
      v-if="navVisible"
      :expanded="sideNavExpanded"
      :narrow="isNarrow"
      :active-view="navView"
      :active-tag="navTag"
      :active-tag-kind="navTagKind"
      :tags="navTags"
      :tags-loaded="navTagsLoaded"
      :active-storage="adapter"
      :storages="navStorages /* #57 — in the person's order */"
      :storage-order-custom="storageOrder.custom.value"
      @reorder-storages="onReorderStorages"
      :shared-storages="sharedStorageNames"
      :trash-visible="config.trashVisible !== false"
      :drafts-visible="draftsEnabled && identitySurfaces /* Drafts, issue #71 */"
      :draft-count="draftCount"
      :show-connections="connectionsEnabled"
      :show-my-shares="mySharesEnabled /* paylas:m1 — off unless the host has the page */"
      :show-identity-surfaces="identitySurfaces"
      :hide-recent="recentHidden()"
      :can-write="(canWriteHere || offlineWritable) && !atVirtualRoot && !trashActive"
      :locale="locale"
      :can-request-files="canWriteHere && !atVirtualRoot && !trashActive && !navView && !e2eActive /* surucu:d1; wiring:e2 — a visitor's upload would land in the clear */"
      :request-files-allowed="requestFilesHeld /* share.upload_links — not offered at all without it */"
      :can-new-document="canNewDocument && !trashActive && !navView && !e2eActive /* belge:n1; wiring:e2 — the server writes the template in the clear */"
      @new-document="showNewDocument = true"
      :can-import="importOffered"
      @import-cloud="showImport = true"
      :quota="quotaSnapshot /* surucu:d1 */"
      :theme="themeMode /* surucu:d1 — the teleported New menu leaves .fe */"
      @request-files="openFileRequest /* surucu:d1 */"
      @toggle="toggleSideNav"
      @close="closeNavDrawer"
      @open-view="openNavDest /* gorunum:v3-shell */"
      @open-tag="loadTagView"
      @open-storage="openNavStorage"
      @upload="triggerUpload"
      @new-folder="showNewFolder = true"
      @open-connections="openConnections"
      @open-tokens="openTokens"
      @open-my-shares="emit('open-my-shares') /* paylas:m1 — the host owns the page */"
      :show-app-store="appStoreEnabled /* #162 - off unless the host has the store screen */"
      @open-app-store="emit('open-app-store')"
      :apps="pluginHomeApps /* App plugins — the home views */"
      @open-app="openPluginHome"
    />
    <!-- The drawer's scrim. A button, not a div: dismissing an overlay by
         clicking beside it has to be reachable from the keyboard too. -->
    <button
      v-if="isNarrow && navDrawerOpen"
      type="button"
      class="fe-sidenav__scrim"
      :title="t('sidenav.close')"
      :aria-label="t('sidenav.close')"
      @click="closeNavDrawer"
    ></button>
    <!-- gorunum:v5-panestack / pane:p1 — THE TAB STRIP BELONGS TO THE WINDOW,
         and BOTH halves below it are the SAME component.

         Owner's decision, 2026-09-13: *"tab içinde split yapman lazım, dışında
         yapıyorsun"* — a tab is a location the window is showing, and the split
         happens WITHIN that location. So: top bar, then the strip full width,
         then the panes. The strip used to render inside the left half, which
         made the left pane carry the window's chrome and the right one read as
         an afterthought.

         And the second half of the same ruling: *"split pane ile gelen yeni
         pane aslında yandaki pane ile birebir olması lazım"*. There is now ONE
         `FilePane`, rendered twice. Everything a listing has — the crumbs, the
         filter row, the sort control, the view switcher, the selection-bar
         slot, the states, the column menu — is defined once, in that file, so
         a feature added to a pane cannot miss the other pane. -->
    <div class="fe__stack">
    <TabBar
      v-if="paneRowVisible"
      :tabs="tabItems"
      :active-id="tabsActiveId"
      :locale="locale"
      :hide-tabs="!tabsVisible /* gorunum:v5-panerow — the row stays for the
             split and details toggles even where tabs are not offered */"
      :split-enabled="splitOffered /* the pane's own gate — see splitOffered */"
      :split-active="!!activeSplit"
      :inspector-enabled="infoPanelToggle"
      :inspector-open="showInspector"
      @select="activateTab"
      @close="closeTabById"
      @new="newTabHere"
      @reorder="(from: number, to: number) => tabsApi.move(from, to)"
      @toggle-split="toggleSplit"
      @toggle-inspector="toggleInspector"
    />
    <div class="fe__panes">

    <!-- pane:p1 — the main pane. HOST-DRIVEN (`self-driven` absent): its rows
         come from `load()`, which also answers a search, the trash, the
         panel's virtual views and an encrypted folder. Those are states the
         WINDOW is in, so the three of them that have no listing behind them
         arrive through the `body` slot and the rest through `empty`. -->
    <FilePane
      pane-id="main"
      ref="mainPaneRef"
      :api="paneApi /* wiring:e2 vault — folder previews inside a vault come from its index */"
      :locale="locale"
      :theme="themeMode"
      :focused="mainPaneFocus"
      :path="currentPath"
      :qualify="qualify"
      :to-user="paneToUser"
      :clamp="paneClamp"
      :root-path="rootPathProp"
      :floor="rootFloor"
      :multi-root="multiStorageRoot"
      :rows="files"
      :loading="loading"
      :error="loadError"
      :order="listingOrder"
      :view-mode="viewMode"
      :view-modes="allowedViewModes"
      :open-trigger="openTriggerInForce"
      :show-crumbs="navView !== 'home' /* Home has no address: its cards come
             from every folder in every storage, so a trail would have to name
             one */"
      :filter-mode="filterRowMode /* `show-filter-bar` is NOT passed: the row is
             drawn in every view now, so the default (true) is the answer and a
             prop repeating it would be a second place to forget. */"
      :find-label="navView === 'home' ? t('filter.find.home') : ''"
      :show-view-switcher="navView !== 'home'"
      :folder-key="currentFolderKey"
      :show-parent-path="!!searchQuery || crossFolderView"
      :trash="trashActive"
      :clipped="clippedPaths"
      :extra-filters="advFilters"
      :extra-filters-on-server="!searchRanLocally"
      :can-write="(canWriteHere || offlineWritable) && !trashActive"
      :can-paste="!!clipboard.mode"
      receives-uploads
      :selected="selection.selected.value"
      :filters="driveFilters"
      :thumb-src="thumbs.src"
      :folder-previews="capabilitiesData?.folder_previews !== false"
      :keep-badge-for="desktopSync ? keepBadgeFor : undefined"
      :starred-ids="starredIds"
      :star-overrides="starOverrides"
      :star-enabled="identitySurfaces"
      :api-base="props.config.apiBase ?? ''"
      :auth-headers="() => buildAuthHeaders()"
      :auth-credentials="api.credentialsMode()"
      :e2e-active="e2eActive"
      :body-override="hostBodyState !== ''"
      @activate="setPaneMain"
      @navigate="onNavigate"
      @open="openNode"
      @open-trash="() => loadTrash()"
      @click-row="(n, m) => onPaneClickRow('main', n, m)"
      :swipe-actions="(n: FileNode) => rowSwipeActions('main', n)"
      @swipe-action="(n: FileNode, key: string) => onRowSwipeAction('main', n, key)"
      @context="(n: FileNode | null, ev: MouseEvent) => onPaneMenu('main', n, ev)"
      @clear-selection="selection.clear()"
      @display-order="(nodes: FileNode[]) => (displayOrder = nodes)"
      @item-drag-start="(n: FileNode, ev: DragEvent) => onPaneItemDragStart('main', n, ev)"
      @item-drop-into="onItemDropInto"
      @transfer="onPaneTransfer"
      @update:view-mode="(v: ViewMode) => (viewMode = v)"
      @update:filters="setDriveFilters"
      @crumb-context="onCrumbContext"
      @copy-path="onCopyPath"
      @crumb-drop="onCrumbDropInto"
      @new-folder="showNewFolder = true"
      @upload="triggerUpload"
      @paste="onToolbarAction('paste') /* surucu:d1-actions — through the SAME
             handler the right-click menu and the toolbar use */"
      @select-all="selection.selectAll()"
      @clear-filters="clearDriveFilters"
      @star-change="onStarChange"
      @retry="retryLoad"
    >
      <!-- ⚠ NO `#heading` for Home, and the empty address row it used to live
           on is not drawn either (FilePane's own guard). Owner, 2026-09-13:
           "ver sayfa içinde salak bir Home yazısı var, onu kaldıralım."
           He is right and it is the same rule the tab strip already follows:
           the panel's Home row is highlighted, the tab says Home and the
           address bar says `#.home` — a fourth "Home", in 18px type, over
           three sections that name themselves, was the page introducing itself
           to somebody who had just clicked its name. The SECTION headings
           (Storages / Recent / Starred) stay: those name the blocks, not the
           page. `home.title` is still the tab's and the panel row's word. -->

      <!-- Strips that describe the WINDOW's state rather than the listing. -->
      <template #banners>
    <!-- A search that matched more than it returned: the index filled its page,
         or the index-less fallback filled its window of names. Without this a
         cut list reads as the whole answer. No count — the number that came
         back is the window's, not the matches'. -->
    <div
      v-if="searchTruncated && ((searchQuery && !navView) || navView === 'search') && !trashActive"
      class="fe-search-cut"
      role="status"
    >{{ t('search.truncated') }}</div>
    <!-- #224 — an address naming a saved search this explorer cannot show
         (deleted, another account's, or the list could not be read). -->
    <div
      v-if="navView === 'search' && savedSearchProblem"
      class="fe-search-cut"
      role="status"
      data-testid="saved-search-problem"
    >{{ t(savedSearchProblem === 'failed' ? 'palette.saved.failed' : 'palette.saved.missing') }}</div>
    <!-- #207 — a per-person view (Recent, Starred, Shared, a tag) holds more
         rows than the page loaded: said, with the server's total, and the
         rest one press away instead of silently out of reach. -->
    <div
      v-if="navMore && navMore.truncated && serverOrderedView && !searchQuery"
      class="fe-search-cut fe-nav-more"
      role="status"
      data-testid="nav-more"
    >
      <span>{{ t('nav.more_shown', { shown: files.length, total: navMore.total }) }}</span>
      <button
        type="button"
        class="fe-coverage__action"
        data-testid="nav-more-load"
        :disabled="navMoreBusy"
        :aria-busy="navMoreBusy ? 'true' : undefined"
        @click="loadMoreNav"
      >{{ t('nav.load_more') }}</button>
    </div>

    <!-- #486 - no server: the rows are this computer's. -->
    <div v-if="offlineBanner" class="fe-coverage" role="status" data-testid="offline-banner">
      <span class="fe-coverage__text">{{ offlineBannerText }}</span>
      <button
        v-if="offlineWork.pending.value.total > 0"
        type="button"
        class="fe-coverage__action"
        data-testid="offline-waiting-open"
        @click="showWaiting = true"
      >{{ offlineWork.waiting.value > 0 ? t('offline.waiting', { count: offlineWork.waiting.value }) : t('offline.attention', { count: offlineWork.pending.value.total }) }}</button>
      <button
        type="button"
        class="fe-coverage__action"
        data-testid="offline-retry"
        :disabled="offlineAsking"
        :aria-busy="offlineAsking ? 'true' : undefined"
        @click="askServer"
      >{{ t('offline.retry') }}</button>
    </div>
    <!-- The server is back, and something came of it that has to be read. -->
    <div v-else-if="offlineWork.problems.value.length > 0" class="fe-coverage" role="status" data-testid="offline-attention">
      <span class="fe-coverage__text">{{ t('offline.attention', { count: offlineWork.problems.value.length }) }}</span>
      <button type="button" class="fe-coverage__action" data-testid="offline-attention-open" @click="showWaiting = true">{{ t('offline.attention_show') }}</button>
    </div>

    <!-- The catalog does not cover all of this storage yet (a first sync, a
         lazily cataloged storage): search, folder sizes and usage leave part
         of it out, and this says so and why (lib/catalogCoverage). -->
    <div
      v-if="coverageShown"
      class="fe-coverage"
      role="status"
      data-testid="catalog-coverage"
    >
      <!-- While "Catalog everything" runs, the banner says so and the button
           waits for it. -->
      <span class="fe-coverage__text">{{
        catalogBusy(coverageShown.storage)
          ? t('coverage.cataloging', { storage: coverageShown.storage ?? '' })
          : t(coverageShown.key, coverageShown.vars)
      }}</span>
      <button
        v-if="coverageShown.offerCatalogAll"
        type="button"
        class="fe-coverage__action"
        data-testid="catalog-coverage-all"
        :disabled="catalogBusy(coverageShown.storage)"
        :aria-busy="catalogBusy(coverageShown.storage) ? 'true' : undefined"
        @click="catalogAll(coverageShown.storage)"
      >{{ catalogBusy(coverageShown.storage) ? t('coverage.catalog_running') : t('coverage.catalog_all') }}</button>
    </div>

    <!-- Live presence: who else is viewing this folder (empty → nothing shown).
         When the live socket is unavailable the same strip carries a small
         degraded-connection badge instead (presence is empty in fallback);
         a healthy connection shows nothing extra. -->
    <div v-if="presenceUsers.length || realtimeDegraded" class="fe__presence">
      <PresenceBar v-if="presenceUsers.length" :users="presenceUsers" :locale="locale" />
      <span
        v-if="realtimeDegraded"
        class="fe-connbadge"
        role="status"
        :title="t('conn.tooltip')"
      >
        <span class="fe-connbadge__dot" aria-hidden="true"></span>
        {{ t('conn.offline') }}
      </span>
    </div>

    <!-- wiring:e2 — unlocked strip: visible in an encrypted folder while the
         key is in memory; "Kilitle" (Lock) drops the key and the decrypted
         blobs. -->
    <!-- wiring:e2 recovery — a v1 folder just opened by password. Offer it
         recovery HERE, visibly, rather than doing anything silently: this is
         the only moment filex holds the password, and (when the install has
         escrow) accepting also gives the operator a key. -->
    <div v-if="e2eUpgradeOffer" class="fe-e2e-upgrade" role="alert">
      <div class="fe-e2e-upgrade__text">
        <strong>{{ t('e2e.upgrade.title') }}</strong>
        <p>{{ t('e2e.upgrade.body') }}</p>
        <p v-if="e2eEscrowKid" class="fe-e2e-upgrade__escrow">
          {{ t('e2e.upgrade.escrow_note') }}
        </p>
      </div>
      <div class="fe-e2e-upgrade__actions">
        <button type="button" class="fe-btn" :disabled="e2eUpgradeBusy" @click="e2eDeclineUpgrade">
          {{ t('e2e.upgrade.decline') }}
        </button>
        <button
          type="button"
          class="fe-btn fe-btn--primary"
          :disabled="e2eUpgradeBusy"
          @click="e2eDoUpgrade"
        >
          {{ e2eUpgradeBusy ? t('e2e.upgrade.busy') : t('e2e.upgrade.accept') }}
        </button>
      </div>
    </div>
<!-- wiring:e2 escrow-offer — an existing folder that predates escrow on
         this installation. Shown only after an unlock SUCCEEDED, because
         accepting hands the operator a permanent second key to this folder
         and the only person entitled to do that is the one who can already
         open it. Doing nothing leaves the folder exactly as it is. -->
    <div v-if="e2eEscrowOffer" class="fe-e2e-upgrade fe-e2e-upgrade--escrow" role="alert">
      <div class="fe-e2e-upgrade__text">
        <strong>{{ t('e2e.escrowoffer.title') }}</strong>
        <p>{{ t('e2e.escrowoffer.body') }}</p>
        <p class="fe-e2e-upgrade__escrow">
          {{ t('e2e.escrowoffer.consequence') }}
          <a :href="e2eEscrowDocsUrl" target="_blank" rel="noopener noreferrer">
            {{ t('e2e.escrowoffer.learn_more') }}
          </a>
        </p>
        <p v-if="e2eEscrowKid" class="fe-e2e-upgrade__escrow">
          {{ t('e2e.recover.escrow_kid') }}: <code>{{ e2eEscrowKid }}</code>
        </p>
        <!-- The way-back path has no password in memory any more, so it is
             typed. The same proof of ownership the unlock path already had. -->
        <label v-if="e2eEscrowOfferMode === 'manual'" class="fe-e2e-upgrade__pw">
          <span>{{ t('e2e.escrowoffer.password_label') }}</span>
          <input
            v-model="e2eEscrowPw"
            type="password"
            class="fe-input"
            autocomplete="current-password"
            :disabled="e2eEscrowBusy"
            @keyup.enter="e2eAcceptEscrow"
          />
        </label>
        <p v-if="e2eEscrowErr" class="fe-form__error" role="alert">{{ e2eEscrowErr }}</p>
      </div>
      <div class="fe-e2e-upgrade__actions">
        <button
          type="button"
          class="fe-btn"
          :disabled="e2eEscrowBusy"
          @click="e2eEscrowOfferMode === 'manual' ? e2eCloseEscrowOffer() : e2eDeclineEscrow()"
        >
          {{
            e2eEscrowOfferMode === 'manual'
              ? t('e2e.escrowoffer.cancel')
              : t('e2e.escrowoffer.decline')
          }}
        </button>
        <button
          type="button"
          class="fe-btn fe-btn--primary"
          :disabled="e2eEscrowBusy"
          @click="e2eAcceptEscrow"
        >
          {{ e2eEscrowBusy ? t('e2e.escrowoffer.busy') : t('e2e.escrowoffer.accept') }}
        </button>
      </div>
    </div>
    <!-- wiring:e2 convert — the folder is being encrypted in place, or that
         stopped before every file was done. Files that are done open. -->
    <div
      v-if="e2eUnlocked && (e2eConvPending || e2eConvRunning || e2eConvErr)"
      class="fe-e2e-upgrade fe-e2e-upgrade--names"
      role="status"
      data-testid="e2e-convert-strip"
    >
      <div class="fe-e2e-upgrade__text">
        <strong>{{ e2eConvRunning ? t('e2e.convert.busy') : t('e2e.convert.resume_title') }}</strong>
        <p v-if="!e2eConvRunning">{{ t('e2e.convert.resume_body') }}</p>
        <p v-if="e2eConvProgress" class="fe-e2e-upgrade__progress" data-testid="e2e-convert-progress">
          {{
            t('e2e.convert.progress', {
              n: e2eConvProgress.done + e2eConvProgress.skipped,
              total: e2eConvProgress.total,
              failed: e2eConvProgress.failed + e2eConvProgress.tooBig,
            })
          }}
        </p>
        <p v-if="e2eConvLarge" class="fe-e2e-upgrade__progress" data-testid="e2e-convert-large">
          {{ t('e2e.convert.large_progress', { name: e2eConvLarge.name, percent: e2eConvLarge.percent }) }}
        </p>
        <p v-if="e2eConvErr" class="fe-form__error" role="alert">{{ e2eConvErr }}</p>
      </div>
      <div class="fe-e2e-upgrade__actions">
        <button v-if="e2eConvRunning" type="button" class="fe-btn" data-testid="e2e-convert-stop" @click="e2eStopConversion">
          {{ t('e2e.names.stop') }}
        </button>
        <button
          v-else
          type="button"
          class="fe-btn fe-btn--primary"
          data-testid="e2e-convert-resume"
          @click="e2eRunConversion"
        >
          {{ t('e2e.names.resume') }}
        </button>
      </div>
    </div>
    <!-- wiring:e2 names — a change from level 1 to level 2 that is under way
         or did not finish (it was started in the folder's encryption
         settings; nothing here is offered unasked). Files open throughout. -->
    <div
      v-if="e2eUnlocked && !e2eConvPending && !e2eConvRunning && (e2eLevel === 'pending' || e2eNamesBusy || e2eNamesErr)"
      class="fe-e2e-upgrade fe-e2e-upgrade--names"
      role="status"
      data-testid="e2e-names-progress-strip"
    >
      <div class="fe-e2e-upgrade__text">
        <strong>{{ e2eNamesBusy ? t('e2e.names.busy') : t('e2e.names.resume_title') }}</strong>
        <p v-if="!e2eNamesBusy">{{ t('e2e.names.resume_body') }}</p>
        <p v-if="e2eNamesProgress" class="fe-e2e-upgrade__progress" data-testid="e2e-names-progress">
          {{ t('e2e.names.progress', { n: e2eNamesProgress.renamed, failed: e2eNamesProgress.failed }) }}
        </p>
        <p v-if="e2eNamesErr" class="fe-form__error" role="alert">{{ e2eNamesErr }}</p>
      </div>
      <div class="fe-e2e-upgrade__actions">
        <button
          v-if="e2eNamesBusy"
          type="button"
          class="fe-btn"
          data-testid="e2e-names-stop"
          @click="e2eNamesStop = true"
        >
          {{ t('e2e.names.stop') }}
        </button>
        <button
          v-else
          type="button"
          class="fe-btn fe-btn--primary"
          data-testid="e2e-names-resume"
          @click="e2eRaiseLevel"
        >
          {{ t('e2e.names.resume') }}
        </button>
      </div>
    </div>
    <!-- wiring:e2 password — a re-key that has not finished: files open
         either way (the previous key is sealed in the key file), and this
         finishes re-wrapping them. -->
    <div
      v-if="e2eUnlocked && (e2eRekeyPending || e2eRekeyBusy)"
      class="fe-e2e-upgrade fe-e2e-upgrade--rekey"
      role="status"
      data-testid="e2e-rekey-offer"
    >
      <div class="fe-e2e-upgrade__text">
        <strong>{{ t('e2e.password.resume_title') }}</strong>
        <p>{{ t('e2e.password.resume_body') }}</p>
        <p v-if="e2eRekeyProgress" class="fe-e2e-upgrade__progress" data-testid="e2e-rekey-progress">
          {{ t('e2e.password.progress', { n: e2eRekeyProgress.done, failed: e2eRekeyProgress.failed }) }}
        </p>
        <p v-if="e2eRekeyErr" class="fe-form__error" role="alert">{{ e2eRekeyErr }}</p>
      </div>
      <div class="fe-e2e-upgrade__actions">
        <button
          type="button"
          class="fe-btn fe-btn--primary"
          data-testid="e2e-rekey-resume"
          :disabled="e2eRekeyBusy"
          @click="e2eRunRekey"
        >
          {{ e2eRekeyBusy ? t('e2e.password.busy') : t('e2e.names.resume') }}
        </button>
      </div>
    </div>
    <!-- wiring:e2 vault — an unlocked vault: who writes, and the two clocks
         (the write lock's idle time, then the vault lock). -->
    <E2eVaultStrip
      v-if="e2eUnlocked && vaultStrip"
      :locale="locale"
      :state="vaultStrip"
      @settings="showE2eSettings = true"
      @lock="e2eLock"
      @take-over="vault.takeOver(e2eRoot)"
      @continue="vault.continueFromShown(e2eRoot)"
      @dismiss="vault.dismiss(e2eRoot)"
    />
    <div v-if="e2eUnlocked && !vaultStrip" class="fe-e2e-strip" role="status">
      <!-- eslint-disable-next-line vue/no-v-html — static markup from lib/actionIcons -->
      <span class="fe-e2e-strip__icon" aria-hidden="true" v-html="actionIconSvg('lock')"></span>
      <span class="fe-e2e-strip__label">{{ t('e2e.strip.label') }}</span>
      <!-- wiring:e2 names — say which kind of folder this is: whether the
           server can read the names is exactly what people ask. -->
      <span class="fe-e2e-strip__names" data-testid="e2e-names-status">
        {{ e2eNamesOn ? t('e2e.level.names') : t('e2e.level.content') }}
      </span>
      <!-- The folder's keys and its level live in one place. The escrow way
           back (for somebody who declined) is in there too: quiet, but
           present — a refusal that could not be reversed would be a trap. -->
      <button
        type="button"
        class="fe-btn fe-e2e-strip__btn"
        data-testid="e2e-settings-open"
        :disabled="e2eRekeyBusy || e2eNamesBusy"
        @click="showE2eSettings = true"
      >
        {{ t('e2e.settings.open') }}
      </button>
      <button type="button" class="fe-btn fe-e2e-strip__btn" @click="e2eLock">
        {{ t('e2e.strip.lock') }}
      </button>
    </div>
    <!-- /wiring:e2 -->

    <!-- tablo:t1 — the trash banner: what the trash IS on the left, the one
         irreversible action on the right. OUTSIDE `fe__body` so it sits above
         the listing AND above the centred empty state, which is where the
         reference draws it and the only place it reads as a property of the
         view rather than of the rows. -->
    <div v-if="trashMode && !loading" class="fe-trashbar">
      <p class="fe-trashbar__text">{{ trashBannerText }}</p>
      <!-- The server's count and size of the WHOLE trash, and how much of it
           is on screen (finding D1): the list is paged. -->
      <p v-if="trashSummary" class="fe-trashbar__count" data-testid="trash-summary">
        {{ trashSummary }}<span v-if="trashLoaded < trashTotal" class="fe-trashbar__shown"> · {{ trashShownText }}</span>
      </p>
      <button
        v-if="trashLoaded < trashTotal"
        type="button"
        class="fe-btn fe-trashbar__more"
        data-testid="trash-more"
        :disabled="trashMoreBusy"
        @click="loadMoreTrash"
      >
        {{ t('trash.show_more') }}
      </button>
      <p v-if="trashEmptyProgress" class="fe-trashbar__progress" role="status" aria-live="polite">
        {{ trashEmptyProgress }}
      </p>
      <!-- Offered only when the SERVER has said this caller may purge. The
           backend refuses regardless of what we draw; this is so nobody is
           handed a button that always fails. -->
      <button
        v-if="trashCanEmpty"
        type="button"
        class="fe-btn fe-btn--danger fe-trashbar__action"
        :disabled="files.length === 0 || trashEmptying"
        data-testid="trash-empty"
        @click="openTrashConfirm"
      >
        {{ t('trash.empty_action') }}
      </button>
    </div>
      </template>

      <!-- The three states with no listing behind them. `hostBodyState` keeps
           them in the order the old chain had — and, crucially, behind the
           skeleton, so a folder that is still loading does not flash its lock
           screen. -->
      <template #body>
      <!-- gorunum:v3-shell — Home. FIRST in the chain, and it short-circuits
           every state below it on purpose: those all describe a LISTING (a
           dead deep link, a failed fetch, a locked folder, an empty folder)
           and Home has no listing behind it — `files` is deliberately empty
           while it is open, which every one of them would read as "nothing
           here". Its own three blocks each carry their own empty state. -->
      <HomeView
        v-if="hostBodyState === 'home'"
        :storages="homeStorages"
        :recent="homeRecent"
        :hide-recent="recentHidden()"
        :starred="homeStarred"
        :loading="homeLoading"
        :locale="locale"
        :match-names="api.matchNames"
        :name-filter="driveFilters.name ?? '' /* surucu:d1-scope — Home's filter
               row is the name box alone, and this is what it narrows. The same
               `DriveFilters.name` the listing's own box writes, so the value is
               reset on navigation by the one watcher that already does that and
               there is no second piece of filter state to keep in step. */"
        :thumb-src="thumbs.src"
        :api-base="props.config.apiBase ?? ''"
        :auth-headers="() => buildAuthHeaders()"
        :auth-credentials="api.credentialsMode()"
        :ordinary-account="!!capabilitiesData && !callerAdmin /* task #400: the empty block says the account was given none */"
        @open-storage="openNavStorage"
        @open-node="openNode"
        @context-node="onContextTarget"
      />
      <!-- Drafts (issue #71): the person's drafts, across every storage — THE
           table (DataTable), with Open / Save to disk / Delete per row. Like
           Home it has no listing behind it, so it short-circuits the states
           below. -->
      <DraftsView
        v-else-if="hostBodyState === 'drafts'"
        :drafts="draftRows"
        :loading="draftsLoading"
        :limit="draftLimit"
        :locale="locale"
        :name-filter="driveFilters.name ?? ''"
        :match-names="api.matchNames"
        :busy-key="draftBusyKey"
        @open="(d: DraftDto) => openDraft(d)"
        @save="saveDraftFromList"
        @delete="discardDraftFromList"
      />
      <!-- Dead deep link (404) or RBAC-hidden dir (403, shown identically):
           a dedicated state instead of a misleading "this folder is empty". -->
      <div v-else-if="hostBodyState === 'notfound'" class="fe-state">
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
          <path d="M52 55c0-4.6 3.6-8 8-8s8 3.4 8 8c0 5.5-8 4.8-8 11" />
          <circle cx="60" cy="73" r="1.6" fill="currentColor" stroke="none" />
        </svg>
        <p class="fe-state__title">{{ t('notFound.title') }}</p>
        <p class="fe-state__path">{{ notFoundPath }}</p>
        <p class="fe-state__hint">{{ t('notFound.desc') }}</p>
        <div class="fe-state__actions">
          <button type="button" class="fe-btn" @click="leaveNotFound">
            {{ t('notFound.goRoot') }}
          </button>
        </div>
      </div>
      <!-- wiring:e2 — encrypted-folder lock screen: the listing is not
           rendered until the correct password is entered. The password is
           verified against the marker in the browser; it never reaches the
           server. -->
      <E2eLockScreen
        v-else
        :locale="locale"
        :busy="e2eUnlockBusy"
        :error="e2eUnlockErr"
        @unlock="e2eUnlock"
        @recovery="openRecoveryUnlock"
      />
      <!-- /wiring:e2 -->
      </template>

      <!-- Loaded and empty: WHICH empty. The pane's own fallback ("this folder
           is empty") is the last branch here, and it is the one the split pane
           falls back to. -->
      <template #empty>
      <!-- Search with zero hits — its own message, not "folder is empty". -->
      <div v-if="searchQuery" class="fe-state">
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
          <circle cx="52" cy="44" r="22" />
          <path d="M68 61l20 20" />
          <path d="M46 38l12 12M58 38l-12 12" />
        </svg>
        <p class="fe-state__title">{{ t('empty.search.title') }}</p>
        <p class="fe-state__hint">{{ t('empty.search.hint') }}</p>
      </div>
      <!-- gezinti:g1 — empty panel views. Each says which list is empty and
           how it fills up; "This folder is empty" would be wrong twice over,
           because there is no folder and nothing to drop into it. -->
      <div
        v-else-if="navView && navView !== 'trash'"
        class="fe-state"
        :data-testid="`empty-${navView}`"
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
          <template v-if="navView === 'recent'">
            <circle cx="60" cy="50" r="28" />
            <path d="M60 32v18l12 8" />
          </template>
          <template v-else-if="navView === 'starred'">
            <path d="M60 26l9 18.6 20.4 3-14.8 14.4 3.5 20.4L60 72.8 41.9 82.4l3.5-20.4L30.6 47.6l20.4-3z" />
          </template>
          <template v-else-if="navView === 'tag'">
            <path d="M30 30h24l32 32-24 24-32-32z" />
            <circle cx="43" cy="43" r="4.5" />
          </template>
          <template v-else>
            <circle cx="84" cy="34" r="9" />
            <circle cx="36" cy="52" r="9" />
            <circle cx="84" cy="70" r="9" />
            <path d="M44.5 47.5l31-9M44.5 56.5l31 9" />
          </template>
        </svg>
        <!-- etiket:t1 — the tag view's empty state names the TAG. "Nothing
             here" would be the fourth identical sentence and would not say
             which of the user's tags is the empty one. -->
        <p class="fe-state__title">
          {{ navView === 'tag' ? t('empty.tag.title', { tag: navTag }) : t(`empty.${navView}.title`) }}
        </p>
        <p class="fe-state__hint">
          {{ navView === 'tag' ? t('empty.tag.hint') : t(`empty.${navView}.hint`) }}
        </p>
      </div>
      <!-- Empty trash view. -->
      <div v-else-if="trashMode" class="fe-state">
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
          <path d="M38 34l4 48a6 6 0 0 0 6 5.6h24a6 6 0 0 0 6-5.6l4-48" />
          <path d="M32 34h56" />
          <path d="M50 34v-6a6 6 0 0 1 6-6h8a6 6 0 0 1 6 6v6" />
          <path d="M52 44v32M60 44v32M68 44v32" opacity="0.5" />
        </svg>
        <p class="fe-state__title">{{ t('empty.trash.title') }}</p>
        <!-- tablo:t1 — the second line the reference has and we did not. The
             key did not exist in EITHER catalogue, so there was nothing to
             show even if something had asked for it. -->
        <p class="fe-state__hint">{{ t('empty.trash.hint') }}</p>
      </div>
      <!-- Loaded, zero files, no search: the real empty-folder state. The
           upload affordances follow write permission (RBAC viewers only get
           the title). -->
      <div v-else class="fe-state">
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
          <g v-if="emptyCanUpload">
            <path d="M60 50v14" stroke-dasharray="3 4" />
            <path d="M53 59l7 8 7-8" />
          </g>
        </svg>
        <p class="fe-state__title">{{ t('empty.folder') }}</p>
        <p v-if="emptyCanUpload" class="fe-state__hint">{{ t('empty.hint') }}</p>
        <div v-if="emptyCanUpload" class="fe-state__actions">
          <button type="button" class="fe-btn fe-btn--primary" @click="triggerUpload">
            {{ t('empty.upload') }}
          </button>
        </div>
      </div>
      </template>
    </FilePane>

    <!-- pane:p1 — the split pane. The SAME component, SELF-DRIVEN: it asks the
         backend for one folder through the same `api.index` + `lib/listing`
         helpers. `:key` is bound to the tab id, so a tab switch remounts it
         with its own location. -->
    <FilePane
      v-if="splitVisible && activeSplit"
      ref="splitPaneRef"
      :key="'split-' + tabsActiveId"
      pane-id="split"
      self-driven
      closable
      :api="paneApi /* wiring:e2 vault — a vault lists from its index in this pane too */"
      :locale="locale"
      :theme="themeMode"
      :focused="paneIsActive"
      :path="activeSplit.path"
      :qualify="qualify"
      :to-user="paneToUser"
      :clamp="paneClamp"
      :root-path="rootPathProp"
      :floor="rootFloor"
      :multi-root="multiStorageRoot"
      :virtual-rows="virtualStorageRows"
      :trash-visible="config.trashVisible !== false"
      :nav-offers-trash="navOffersTrash"
      :view-mode="paneViewMode"
      :view-modes="allowedViewModes"
      :open-trigger="openTriggerInForce"
      :clipped="clippedPaths"
      :can-write="canWriteHere"
      :can-paste="!!clipboard.mode"
      :selected="splitSelection.selected.value"
      :filters="splitFilters"
      :folder-key="splitFolderKey"
      :thumb-src="thumbs.src"
      :folder-previews="capabilitiesData?.folder_previews !== false"
      :keep-badge-for="desktopSync ? keepBadgeFor : undefined"
      :starred-ids="starredIds"
      :star-overrides="starOverrides"
      :star-enabled="identitySurfaces"
      :api-base="props.config.apiBase ?? ''"
      :auth-headers="() => buildAuthHeaders()"
      :auth-credentials="api.credentialsMode()"
      @activate="activePane = 'split'"
      @close="closeSplit"
      @navigate="onPaneNavigate"
      @open="openNode"
      @open-trash="onPaneOpenTrash"
      @click-row="(n, m) => onPaneClickRow('split', n, m)"
      :swipe-actions="(n: FileNode) => rowSwipeActions('split', n)"
      @swipe-action="(n: FileNode, key: string) => onRowSwipeAction('split', n, key)"
      @context="(n: FileNode | null, ev: MouseEvent) => onPaneMenu('split', n, ev)"
      @clear-selection="splitSelection.clear()"
      @display-order="(nodes: FileNode[]) => (splitDisplayOrder = nodes)"
      @item-drag-start="(n: FileNode, ev: DragEvent) => onPaneItemDragStart('split', n, ev)"
      @item-drop-into="onItemDropInto"
      @transfer="onPaneTransfer"
      @update:view-mode="setPaneViewMode"
      @update:filters="(v: DriveFilters) => (splitFilters = v)"
      @copy-path="onCopyPath"
      @crumb-drop="onCrumbDropInto"
      @new-folder="showNewFolder = true"
      @upload="triggerUpload"
      @paste="onToolbarAction('paste')"
      @select-all="splitSelection.selectAll()"
      @clear-filters="splitFilters = { ...EMPTY_FILTERS }"
      @star-change="onStarChange"
    />

    </div><!-- /fe__panes -->
    </div><!-- /fe__stack pane:p1 -->


    <!-- koru:k1 — inspector (details) panel; v-if keeps the closed state
         free of any DOM. Narrow mode renders it as a full-size overlay. -->
    <InspectorPanel
      v-if="showInspector"
      :api="inspectorApi /* wiring:e2 vault — asks nothing about an item in a vault */"
      :nodes="inspectorNodes /* pane:p1 — the FOCUSED pane's selection, through
             the same `activeTargets()` the selection bar reads. It was
             `selection.nodes` (the main pane's, always), which is why clicking
             in the split pane changed nothing here. */"
      :dir-label="inspectorDirLabel"
      :dir-count="inspectorDirCount"
      :dir-perm="inspectorDirPerm"
      :held-in="inspectorHeldIn /* non-empty ⇒ this is the LAST selected thing,
             not what is ticked in front of you, and it lives here. */"
      :locale="locale"
      :narrow="isNarrow"
      :caller-admin="callerAdmin /* the Node ID row is an administrator's (InspectorPanel) */"
      :sharing="inspectorSharing /* its Create link / Manage buttons (lib/sharingHeld) */"
      :in-encrypted="inspectorInEncrypted /* wiring:e2 - no Create link in an encrypted folder (lib/e2eLinks) */"
      :thumb-src="thumbs.src"
      :api-base="props.config.apiBase ?? '' /* etiket:t1 — the details panel's
             Tags section mounts the same TagPicker the context menu opens, and
             that component talks to `/api/files/tags/*` itself. These three are
             the trio every self-fetching child in this package already takes
             (StarButton, TagPicker, GridView's star column): the base, the
             headers, and the credentials mode. ⚠ `authCredentials` is not
             decoration — a credentialed cross-origin request cannot be answered
             with `ACAO: *`, so an embed served from a different origin to the
             API breaks without it. */"
      :auth-headers="() => buildAuthHeaders()"
      :auth-credentials="api.credentialsMode()"
      :plugin-views="pluginInspectorViews /* App plugins — inspector sections */"
      :theme="themeMode"
      :storages="configStorages.map((st) => st.name)"
      :user-name="props.config.userName || ''"
      @plugin-op="(op) => onPluginOpQueued(op)"
      @plugin-open="(p) => onSurfaceOpen(p.plugin, p.req)"
      @open-tag="openTagView /* etiket:t1 — a tag chip in this panel is a door to
             that tag's view, the same door the navigation panel's Tags section
             opens. */"
      @close="closeInspector"
      @share-created="onInspectorShareCreated /* surucu:d1 */"
      @manage-permissions="onInspectorManage"
      @toast="flashToast"
      @changed="() => (paneIsActive ? void splitPaneRef?.reload() : void load()) /* pane:p1 —
             the panel now acts on the FOCUSED pane's selection, so the listing
             it refreshes afterwards has to be that pane's. Reloading the main
             one would leave a restored version, a deleted comment or a renamed
             file on screen unchanged in the half it happened in. */"
    />
    <!-- The AI assistant (task #269), docked where the details panel docks;
         drawn only while open, and only where the server offers it. -->
    <AssistantPanel
      v-if="showAssistant && assistantButton"
      :client="assistantApi"
      :locale="locale"
      :selection="assistantSelection"
      :narrow="isNarrow"
      @close="showAssistant = false"
      @changed="() => (paneIsActive ? void splitPaneRef?.reload() : void load())"
    />
    </div>
    <!-- /koru:k1 fe__main -->

    <!-- gezinti:g1 — the Connections / API-keys overlays, opened from the
         navigation panel. ⚠ z-index 130, measured, not guessed: the explorer's
         onboarding tour and its context menus are appended to <body> at 96 and
         90 and are `fixed`, so anything in the normal stacking order is painted
         over by them — the tour card landed on top of the same panel in the web
         app and swallowed its clicks, which is why that page uses z-[120]. This
         one has to clear the host's wrapper too, so it goes above it. -->
    <div
      v-if="showConnections || showTokens"
      class="fe-overlay"
      data-testid="explorer-overlay"
      @click.self="closeOverlays"
    >
      <div class="fe-overlay__card" @click.stop>
        <ConnectionsPanel
          v-if="showConnections"
          :config="screenConfig"
          closable
          @close="closeOverlays"
          @error="onConnectionsError"
        />
        <template v-else>
          <header class="fe-overlay__head">
            <h2 class="fe-overlay__title">{{ t('sidenav.apikeys') }}</h2>
            <button
              type="button"
              class="fe-overlay__close"
              :title="t('overlay.close')"
              :aria-label="t('overlay.close')"
              @click="closeOverlays"
            >
              ×
            </button>
          </header>
          <TokensPanel :config="screenConfig" full />
        </template>
      </div>
    </div>


    <div v-if="dragOver" class="fe__dragover">
      <div class="fe__dragover-card">
        <!-- ⚠ Was the `⬆` emoji: rendered by whatever emoji font the machine
             has, so the one mark on the drop overlay came out as a blue arrow
             on Windows, a grey one on Linux and nothing at all on a headless
             Chromium with no emoji font — on the single screen whose whole job
             is one glyph and one line. Same `upload` key the "+ New" menu and
             the toolbar draw, so the three now agree. -->
        <!-- eslint-disable-next-line vue/no-v-html — static markup from lib/actionIcons -->
        <span class="fe-icon" aria-hidden="true" v-html="actionIconSvg('upload')"></span>
        <p>{{ t('dropzone.hint') }}</p>
      </div>
    </div>

    <!-- wiring:c3 — unified operations center. UploadProgress + PendingOpsTray
         no longer draw their own corner UIs: they are renderless publishers
         feeding the opsCenter store; the single visible surface is the
         OperationsCenter badge + panel below. -->
    <UploadProgress
      :jobs="uploadJobs"
      :locale="locale"
      :center="opsCenter"
      @cancel="onCancelUpload"
      @dismiss="onDismissUpload"
      @retry="retryUploadJob"
    />

    <PendingOpsTray
      :ops="pendingOps.ops.value"
      :locale="locale"
      :center="opsCenter"
      :output-mode-of="pluginOutputModeOf"
      :caller-admin="callerAdmin"
      :recent="pendingOps.recent.value"
      @control="controlPendingOp"
      @cancel="cancelPendingOp"
      @dismiss="(id) => pendingOps.dismiss(id)"
      @open="onOpenOpOutput"
    />

    <OperationsCenter
      :center="opsCenter"
      :locale="locale"
      :narrow="isNarrow"
    />
    <!-- /wiring:c3 -->

    <!-- bag:b4 — narrow-mode upload FAB (hidden in trash / read-only /
         virtual root; PendingOpsTray+UploadProgress shift up via CSS). -->
    <button
      v-if="isNarrow && emptyCanUpload"
      type="button"
      class="fe-fab"
      :title="t('toolbar.upload')"
      :aria-label="t('toolbar.upload')"
      @click="triggerUpload"
    >
      <svg
        class="fe-ficon"
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        stroke-width="2.2"
        stroke-linecap="round"
        aria-hidden="true"
        focusable="false"
      >
        <path d="M12 5v14M5 12h14" />
      </svg>
    </button>

    <!-- selective-sync progress: the folder the engine is moving RIGHT NOW.
         Overlay, pointer-events none — status is never in the way of work. -->
    <div v-if="keepActive" class="fe-keep-strip" role="status" aria-live="polite">
      <span class="fe-keep-strip__icon" aria-hidden="true">⟳</span>
      <span class="fe-keep-strip__label">{{ keepStripLabel }}</span>
      <div v-if="keepStripPercent !== null" class="fe-keep-strip__bar" aria-hidden="true">
        <div class="fe-keep-strip__fill" :style="{ width: keepStripPercent + '%' }"></div>
      </div>
    </div>

    <ContextMenu
      ref="ctxRef"
      :locale="locale"
      :theme="themeMode"
      :sheet="isCoarse /* bag:b4 */"
      :actions="contextActions"
      @select="onContextAction"
    />

    <!-- belge:n1 — New document: the types this deployment can actually create
         AND open, then a name, then where it goes. -->
    <NewDocumentModal
      :open="showNewDocument"
      :locale="locale"
      :theme="themeMode"
      :api="api"
      :types="newDocTypes"
      :current-path="qualify(currentPath)"
      :storages="configStorages.map((st) => st.name) /* ⚠ the dialog
                 takes NAMES; `config.storages` is objects, and passing them
                 straight through (as the wiring note had it) does not
                 typecheck. */"
      :only-office-ready="!!effectiveOnlyOfficeBase"
      :drawio-ready="!!effectiveDrawioUrl"
      :can-configure="callerAdmin"
      :withheld-words="capabilitiesData?.newdoc_withheld ?? null"
      :drafts="draftsEnabled /* issue #71 — a new document is a draft until saved */"
      @close="showNewDocument = false"
      @open-drafts="openDraftsFromNewDocument"
      @created="onDocumentCreated"
      @error="emit('error', { message: $event.message, context: { op: 'newdoc' } })"
    />
    <RulesModal
      v-if="rulesFor !== null"
      :open="rulesFor !== null"
      :client="rulesApi"
      :locale="locale"
      :theme="themeMode"
      :error-text="importError"
      :start-at="rulesFor"
      :lister="api"
      @close="rulesFor = null"
    />
    <ImportModal
      v-if="showImport"
      :open="showImport"
      :client="importsApi"
      :locale="locale"
      :theme="themeMode"
      :error-text="importError"
      :start-at="atVirtualRoot || navView || trashActive || e2eActive ? '' : qualify(currentPath)"
      :lister="api"
      @close="showImport = false"
      @started="(op: Record<string, unknown>) => pendingOps.register(op)"
    />
    <NewFolderModal
      :open="showNewFolder"
      :locale="locale"
      :encrypted-option="newFolderE2e === 'allowed' /* wiring:e2 policy - never nested, and only where this account may encrypt */"
      :encrypted-request="newFolderE2e === 'request' /* wiring:e2 policy - an approval first */"
      :busy="newFolderBusy"
      :error="newFolderError"
      @close="showNewFolder = false"
      @submit="submitNewFolder"
      @encrypted="showNewFolder = false; showEncFolder = true /* wiring:e2 */"
      @request-encrypted="requestEncryptedFolder"
    />
    <ArchiveCreateModal
      :open="showArchiveCreate"
      :locale="locale"
      :count="archiveTargets.length"
      :suggested-name="archiveSuggestedName"
      :default-format="archiveDefaultFormat"
      :allowed-formats="archiveAllowedFormats"
      :encryption="archiveEncryption"
      :busy="archiveCreateBusy"
      :request-error="archiveError"
      @close="showArchiveCreate = false"
      @submit="submitArchiveCreate"
    />
    <ArchiveExtractModal
      :open="showArchiveExtract"
      :locale="locale"
      :archive-name="archiveTarget?.basename || ''"
      :suggested-folder="archiveSuggestedFolder"
      :busy="!!archiveTarget && archiveExtracting.has(archiveTarget.path)"
      :error="archiveError"
      @close="showArchiveExtract = false"
      @submit="submitArchiveExtract"
    />
    <ArchivePasswordModal
      :open="showArchivePassword"
      :locale="locale"
      :archive-name="archivePasswordAction?.target.basename || archiveTarget?.basename || ''"
      :busy="!!archivePasswordAction && archiveExtracting.has(archivePasswordAction.target.path)"
      :error="archivePasswordError"
      @close="closeArchivePassword"
      @submit="submitArchivePassword"
    />

    <!-- tasi:m1 — "Şuraya taşı…" / "Şuraya kopyala…". ONE dialog for both, and
         the same one anything else that has to ask for a folder mounts (the
         new-document flow does): a second private folder browser is how two
         choosers start disagreeing about what a writable folder is. -->
    <DestinationPickerModal
      :open="showDestPicker"
      :api="offlineShown ? offlineApi : paneApi /* wiring:e2 vault — an open vault lists from its index */"
      :vault-roots="destPickerVaultRoots /* wiring:e2 vault */"
      :vault-from="destPickerVaultFrom /* wiring:e2 vault */"
      :locale="locale"
      :mode="destPickerMode"
      :busy="destPickerBusy"
      :storages="configStorages.map((st) => st.name) /* NAMES, not
                 the objects — same shape NewDocumentModal takes */"
      :start-at="qualify(paneIsActive ? (splitPaneRef?.getPath() ?? '') : currentPath) /* open
                 where the selection lives, not at the drive list */"
      :moving="destPickerMode === 'move'
        ? destPickerTargets.filter((n) => n.type === 'dir').map((n) => n.path)
        : [] /* only a MOVE can eat itself; a copy into your own subfolder is legal */"
      @close="showDestPicker = false"
      @pick="onDestinationPicked"
    />
    <!-- "Send to filex": the same chooser asks where a host's files go. -->
    <DestinationPickerModal
      :open="!!sendAsk"
      :api="paneApi"
      :vault-roots="destPickerVaultRoots"
      :locale="locale"
      mode="send"
      :title="sendTitle"
      :busy="sendAskBusy"
      :refused="sendRefused"
      :storages="configStorages.map((st) => st.name)"
      :start-at="qualify(currentPath)"
      :accounts="sendAsk?.accounts"
      :account="sendAsk?.account"
      @account="onSendAccount"
      @close="sendAnswer?.(null)"
      @pick="(dest) => sendAnswer?.(dest)"
    />
    <!-- wiring:e2 — encrypted-folder creation modal -->
    <EncryptedFolderModal
      :open="showEncFolder"
      :locale="locale"
      :busy="e2eCreateBusy"
      :escrow-kid="e2eEscrowKid"
      :existing="e2eConvTarget ? e2eConvTarget.basename : null"
      :vault-available="capabilitiesData?.e2e_vault === true /* wiring:e2 vault — a new folder only (the modal checks) */"
      @close="showEncFolder = false; e2eConvTarget = null"
      @submit="(p) => (e2eConvTarget ? submitConvertFolder(p) : submitEncryptedFolder(p))"
    />
    <!-- wiring:e2 policy — "Request encryption…": asking an administrator to
         allow one encryption, where the tenant's policy wants that. -->
    <E2eRequestModal
      :open="!!e2eRequestFor"
      :locale="locale"
      :api="api"
      :path="e2eRequestFor?.path ?? ''"
      :kind="e2eRequestFor?.kind ?? 'folder'"
      :name="e2eRequestFor?.name ?? ''"
      @close="e2eRequestFor = null"
      @sent="onE2eRequestSent"
    />
    <!-- wiring:e2 recovery — the key, shown exactly once. -->
    <RecoveryKeyModal
      :open="showRecoveryKey"
      :locale="locale"
      :recovery-key="recoveryKeyValue"
      :folder-name="recoveryKeyFolder"
      :escrow-kid="e2eEscrowKid"
      :variant="recoveryKeyVariant"
      @close="closeRecoveryKey"
    />
    <!-- wiring:e2 — the folder's encryption settings: its level, its
         password, the escrow way back. -->
    <E2eSettingsModal
      :open="showE2eSettings"
      :locale="locale"
      :level="e2eLevel"
      :can-raise="e2eCanRaise"
      :plain-named="e2ePlainNamed"
      :escrow-state="e2eEscrowOfferState === 'n/a' || e2eEscrowOffer ? 'n/a' : e2eEscrowOfferState"
      :busy="e2eNamesBusy"
      @close="showE2eSettings = false"
      @raise-level="e2eRaiseLevel"
      @fix-names="e2eRaiseLevel"
      @change-password="e2eSettingsPassword"
      @escrow="e2eSettingsEscrow"
    />
    <!-- wiring:e2 password — change the folder password, or set a new one
         after a recovery-key unlock ('reset': closing it locks the folder). -->
    <E2eChangePasswordModal
      :open="showPwChange"
      :locale="locale"
      :mode="pwMode"
      :suggest-key="pwSuggestKey /* #630 - asked for because access was taken away */"
      :needs-rekey="e2ePwNeedsRekey"
      :vault="e2eLevel === 'vault' /* wiring:e2 vault — never re-keyed */"
      :has-recovery="markerHasRecovery(e2eMarker)"
      :has-escrow="markerHasEscrow(e2eMarker)"
      :busy="pwBusy"
      :error="pwErr"
      @close="e2eClosePasswordChange"
      @submit="e2eSubmitPassword"
    />
    <!-- wiring:e2 recovery — the way back in without the password. -->
    <E2eRecoveryUnlockModal
      :open="showRecoveryUnlock"
      :locale="locale"
      :has-recovery="markerHasRecovery(e2eMarker)"
      :escrow-state="escrowAvailability(e2eMarker, e2eEscrowKid)"
      :escrow-kid="e2eMarker?.esc?.kid || e2eEscrowKid"
      :busy="e2eRecoverBusy"
      :error="e2eRecoverErr"
      @close="showRecoveryUnlock = false"
      @submit="e2eRecoverUnlock"
    />
    <!-- wiring:e2 fxe — single encrypted files: encrypt, open/download/remove,
         and a new password (the folder dialog, told it is a file). -->
    <E2eFileEncryptModal
      :open="!!e2eFiles.encryptTarget.value"
      :locale="locale"
      :file-name="e2eFiles.encryptTarget.value?.basename ?? ''"
      :busy="e2eFiles.encryptBusy.value"
      :error="e2eFiles.encryptError.value"
      :progress="e2eFiles.encryptProgress.value"
      :escrow-kid="e2eEscrowKid"
      :can-purge="mayPurgeOriginal"
      :not-owner="!!e2eFiles.encryptTarget.value && !ownedByViewer(e2eFiles.encryptTarget.value)"
      :owner-name="e2eFiles.encryptTarget.value ? ownerNameOf(e2eFiles.encryptTarget.value) : ''"
      @close="e2eFiles.closeEncrypt()"
      @submit="(p) => e2eFiles.submitEncrypt(p)"
    />
    <E2eFileUnlockModal
      :open="!!e2eFiles.unlockTarget.value"
      :locale="locale"
      :intent="e2eFiles.unlockIntent.value"
      :file-name="e2eFiles.unlockTarget.value ? (e2eFiles.realName(e2eFiles.unlockTarget.value.path) ?? e2eFiles.unlockTarget.value.basename) : ''"
      :known="!!e2eFiles.unlockTarget.value && !!e2eFiles.realName(e2eFiles.unlockTarget.value.path)"
      :has-recovery="e2eFiles.unlockHasRecovery.value"
      :busy="e2eFiles.unlockBusy.value"
      :error="e2eFiles.unlockError.value"
      :progress="e2eFiles.unlockProgress.value"
      :needs-save="e2eFiles.unlockNeedsSave.value"
      :escrow-state="e2eFiles.unlockEscrow.value"
      :escrow-kid="e2eFiles.unlockEscrowKid.value || e2eEscrowKid"
      @close="e2eFiles.closeUnlock()"
      @submit="(p) => e2eFiles.submitUnlock(p)"
    />
    <E2eTooBigModal
      :open="!!e2eFiles.tooBig.value"
      :locale="locale"
      :info="e2eFiles.tooBig.value"
      @close="e2eFiles.closeTooBig()"
      @download="e2eDownloadEncryptedInstead"
    />
    <E2eChangePasswordModal
      :open="!!e2eFiles.pwTarget.value"
      :locale="locale"
      mode="change"
      subject="file"
      :needs-rekey="false"
      :has-recovery="true"
      :has-escrow="false"
      :busy="e2eFiles.pwBusy.value"
      :error="e2eFiles.pwError.value"
      @close="e2eFiles.closePassword()"
      @submit="(p) => e2eFiles.submitPassword(p)"
    />
    <!-- /wiring:e2 fxe -->
    <!-- /wiring:e2 -->
    <RenameModal
      :open="showRename"
      :locale="locale"
      :current-name="renameTarget?.basename || ''"
      :error="renameError"
      :busy="renameBusy"
      @close="showRename = false"
      @submit="submitRename"
    />
    <BulkRenameModal
      :open="showBulkRename"
      :locale="locale"
      :theme="themeMode"
      :count="bulkRenameTargets.length"
      :preview="previewBulkRename"
      :failure="failureText"
      :busy="bulkRenameBusy"
      :error="bulkRenameError"
      @close="showBulkRename = false"
      @submit="submitBulkRename"
    />
    <!-- tablo:t1 — emptying the trash is irreversible and it is a BULK
         delete, so the question names what is about to go: how many things and
         how much space. "Empty the trash?" with no quantity is a question
         nobody can actually answer, and this is the last screen before the
         bytes are gone for good. -->
    <Modal
      :open="showTrashConfirm"
      :title="t('trash.empty_confirm_title')"
      size="sm"
      @close="showTrashConfirm = false"
    >
      <!-- ⚠⚠ The last screen before an irreversible bulk delete names the
           SERVER's count of what the purge takes (its dry run), never the
           rows this view has loaded (finding D1). The button waits for it. -->
      <p v-if="trashPreview" data-testid="trash-empty-count">{{ trashPreview.summary }}</p>
      <p v-else-if="trashPreviewError" class="fe-form__error" role="alert">{{ trashPreviewError }}</p>
      <p v-else role="status">{{ t('trash.empty_counting') }}</p>
      <template #actions>
        <button type="button" class="fe-btn" @click="showTrashConfirm = false">
          {{ t('modal.delete.cancel') }}
        </button>
        <button
          type="button"
          class="fe-btn fe-btn--danger"
          data-testid="trash-empty-confirm"
          :disabled="!trashPreview || trashPreview.count === 0"
          @click="emptyTrash"
        >
          {{ t('trash.empty_action') }}
        </button>
      </template>
    </Modal>
    <OfflinePendingModal
      :open="showWaiting"
      :locale="locale"
      :theme="themeMode"
      :pending="offlineWork.pending.value"
      @close="showWaiting = false"
      @reveal="(i: OfflineWaiting) => void desktopSync?.reveal(i.path)"
      @dismiss="dismissWaiting"
    />
    <DeleteConfirmModal
      :open="showDelete"
      :locale="locale"
      :count="deleteCount"
      :permanent="trashMode || vaultDeleting /* wiring:e2 vault — a vault keeps no trash */"
      :note="offlineShown ? t('offline.delete_note') : undefined"
      :busy="deleteBusy"
      :error="deleteError"
      @close="showDelete = false"
      @confirm="confirmDelete"
    />
    <PreviewModal
      ref="previewModal"
      :open="showPreview"
      :locale="locale"
      :file="previewTarget"
      :theme="themeMode"
      :preview-url="(p) => e2ePreviewSrc(p) /* wiring:e2 — decrypted blob > raw URL */"
      :download-url="(p) => (e2eUnlocked || fxePreviewing || !!vault.rootOf(p) ? e2ePreviewSrc(p) : api.downloadUrl(p)) /* wiring:e2 (+ fxe, vault) */"
      :take-download="props.config.downloadFile ? previewTakesDownload : null /* #491 — the host's downloadFile */"
      :only-office-base="e2eActive || fxePreviewing || vaultPreviewing ? null : effectiveOnlyOfficeBase /* wiring:e2 — OO cannot open ciphertext */"
      :only-office-config-endpoint="effectiveOnlyOfficeConfigEndpoint"
      :can-configure="callerAdmin"
      :new-tab-enabled="!fxePreviewing && !vaultPreviewing /* wiring:e2 — a vault's file and a `.fxe` have no page of their own; a folder's file has, and its page asks for the password */"
      :save-text-endpoint="e2eActive || fxePreviewing || vaultPreviewing ? null : api.endpoints.saveText || null /* wiring:e2 — a plaintext save would be a leak */"
      :archive-list-endpoint="vaultPreviewing ? null : api.endpoints.archiveList || null /* wiring:e2 vault — the server cannot list a zip it cannot read */"
      :open-mode="previewMode"
      :open-as="previewOpenAsExt /* #56 — a New document opens as its type */"
      :auth-headers="() => buildAuthHeaders({ 'Content-Type': 'application/json' })"
      :auth-credentials="api.credentialsMode()"
      :fetch-media="viewerFetchesMedia /* #494 - a header sign-in the elements cannot carry */"
      :drawio-url="effectiveDrawioUrl"
      :pdf-worker-url="props.config.pdfWorkerUrl || null"
      :pdf-save-url="props.config.pdfSaveUrl || null"
      :viewer-base-url="effectiveViewerBaseUrl"
      :index="previewPosition.index /* gorunum:v1 — the 3-of-9 counter */"
      :total="previewPosition.total"
      :nav-enabled="previewPosition.total > 1"
      :share-enabled="!e2eActive && !fxePreviewing && !vaultPreviewing /* gorunum:v2 — the viewer's share icon opens the
           SAME dialog the menu opens. It shipped disabled because nothing was
           listening; an icon that does nothing is worse than no icon. Off inside
           an encrypted folder, where a link would serve ciphertext. */"
      :share-link-enabled="!!props.config.shareFile /* #493 - the dialog's own button, beside a Share the host takes */"
      @share="onViewerShare"
      @share-link="onViewerShareLink"
      :api-base="props.config.apiBase ?? ''"
      :drafts-endpoint="draftsEnabled ? api.draftsBase : null /* Drafts, issue #71 */"
      :app-viewer="previewAppViewer /* v4 — an app's own interface for this type */"
      :text-e2e="previewTextE2e /* #630 - a text of an encrypted folder, edited here */"
      :app-unlock="previewAppUnlock"
      :refresh-copy="e2eRefreshCopy /* #630 - an encrypted file on screen has a new version */"
      :invite="previewInvite /* #630 - ask who has it open elsewhere to edit it together */"
      :app-e2e="previewAppE2e /* 0.56 — an encrypted file handed to that app in the clear */"
      :in-office="previewInOffice /* 0.51 - a .csv in ONLYOFFICE */"
      :open-handlers="previewOpenHandlers /* #145 - what a video it cannot play may be opened with */"
      :api="api"
      :user-name="props.config.userName || ''"
      :storages="configStorages.map((st) => st.name) /* #149 — an app's save-as
                 offers the storages Move to… offers */"
      @toast="flashToast"
      @op="(op) => onPluginOpQueued(op)"
      @nav="onPreviewNav"
      @draft-saved="onPreviewDraftSaved"
      @draft-discarded="onPreviewDraftDiscarded"
      @saved="onPreviewSaved"
      @app-dirty="onPreviewAppDirty /* 0.56 - a lock that closes it says what was lost */"
      @open-with="previewOpenWith"
      @close="showPreview = false"
    />
    <!-- 0.50 - "Choose an app…": the handlers the administrator left on, and
         "always use this one for the kind" (lib/openWith). -->
    <OpenWithDialog
      :open="!!openWithTarget"
      :locale="locale"
      :theme="themeMode"
      :name="openWithTarget?.basename ?? ''"
      :kind="openWithKind"
      :handlers="openWithHandlers"
      :current="openWithCurrent"
      :remembered="openWithTarget ? personalOpenChoice(openWithTarget) : null"
      @cancel="openWithTarget = null"
      @open="openWithChosen"
    />
    <!-- wiring:e2 vault — an upload into a vault whose name is taken: the same
         "already there" dialog, asked before anything is written. -->
    <DraftConflictModal
      :open="!!vaultNameQuestion"
      :kind="vaultNameQuestion?.twin ? 'twin' : 'upload'"
      :locale="locale"
      :theme="themeMode"
      :name="vaultNameQuestion?.name ?? ''"
      :suggested="vaultNameQuestion?.suggested ?? ''"
      :folder="vaultNameQuestion?.folder ?? ''"
      @cancel="answerVaultName(false)"
      @confirm="answerVaultName(true)"
    />
    <!-- Drafts (issue #71): the Drafts view's Save, when the name is taken. -->
    <DraftConflictModal
      :open="!!draftListSave.question.value"
      :locale="locale"
      :theme="themeMode"
      :name="draftListSave.question.value?.name ?? ''"
      :suggested="draftListSave.question.value?.suggested ?? ''"
      :folder="draftListSave.question.value?.folder ?? ''"
      :busy="draftListSave.busy.value"
      :error="draftListSave.error.value"
      @cancel="draftListSave.cancel"
      @confirm="draftListSave.confirm"
    />
    <!-- App plugins — a `modal` view, and the manifest's confirm question. -->
    <!-- v4 — an app's own interface, as a dialog or its home screen. -->
    <AppFrameModal
      v-if="appFrameView"
      :key="`${appFrameView.plugin}/${appFrameView.view}`"
      :api="api"
      :locale="locale"
      :theme="themeMode"
      :plugin="appFrameView.plugin"
      :view="appFrameView.view"
      :placement="appFrameView.placement"
      :ui="appFrameView.ui"
      :label="appFrameView.label"
      :files="appFrameView.files"
      :user-name="props.config.userName || ''"
      :storages="configStorages.map((st) => st.name)"
      :start-at="qualify(paneIsActive ? (splitPaneRef?.getPath() ?? '') : currentPath) /* #149 — a home
                 screen's save-as opens where the person is */"
      @close="appFrameView = null"
      @toast="flashToast"
      @op="(op) => onPluginOpQueued(op)"
    />
    <PluginViewModal
      v-if="pluginView"
      :open="pluginViewShown"
      :api="api"
      :locale="locale"
      :theme="themeMode"
      :plugin="pluginView.plugin"
      :view="pluginView.view"
      :surface="pluginView.surface"
      :path="pluginView.path"
      :paths="pluginView.paths"
      :size="pluginView.size"
      :label="pluginView.label"
      :storages="configStorages.map((st) => st.name)"
      :start-at="qualify(paneIsActive ? (splitPaneRef?.getPath() ?? '') : currentPath)"
      @close="pluginView = null"
      @op="(op) => onPluginOpQueued(op)"
      @toast="flashToast"
      @open="(req) => onSurfaceOpen(pluginView?.plugin ?? '', req)"
    />
    <PluginConfirmModal
      :open="!!pluginConfirm"
      :locale="locale"
      :theme="themeMode"
      :title="pluginConfirm ? pluginLabelOf(pluginConfirm.action.label, locale) : ''"
      :message="pluginConfirm ? pluginLabelOf(pluginConfirm.action.confirm, locale) : ''"
      :danger="pluginConfirm?.action.danger === true"
      @close="pluginConfirm = null"
      @confirm="onPluginConfirmed"
    />
    <PermissionsModal
      v-if="showPerm && permTarget"
      :api="api"
      :path="permTarget.path"
      :is-dir="permTarget.type === 'dir'"
      :locale="locale"
      :share-max-ttl-days="shareMaxTtlDays"
      :initial-tab="permInitialTab /* surucu:d1 */"
      :mail-ready="capabilitiesData?.mail?.ready"
      :short-links="capabilitiesData?.short_links?.available === true"
      :can-configure="callerAdmin"
      :perm="permTarget.perm || dirPerm"
      :sharing="permTargetSharing /* which of its sections the account may use (lib/sharingHeld) */"
      :encrypted-folder="permE2eRoot ? wireBasename(permE2eRoot) : undefined"
      @change-key="e2eChangeKeyOf(permE2eRoot)"
      @close="showPerm = false; permInitialTab = undefined"
    />

    <!-- Recently-opened tray. Anchored to the toolbar trigger via fixed
         position; click the backdrop or any entry to dismiss.
         `.fe` + theme class keeps the dark/light cascade matching the
         host shell — without them the popup floats outside the
         FileExplorer root and falls back to :root light defaults. -->
    <transition name="fe-modal">
      <div
        v-if="showRecents"
        class="fe fe-modal__backdrop fe-recents__backdrop"
        :class="{
          'fe--theme-light': themeMode === 'light',
          'fe--theme-dark': themeMode === 'dark',
        }"
        @click="showRecents = false"
      >
        <div class="fe-recents__panel" @click.stop>
          <div class="fe-recents__header">
            <strong>{{ t('recents.title') }}</strong>
            <button class="fe-recents__close" :aria-label="t('recents.close')" @click="showRecents = false">×</button>
          </div>
          <RecentlyOpened
            :locale="locale"
            :api-base="props.config.apiBase ?? ''"
            :auth-headers="() => buildAuthHeaders()"
            :auth-credentials="api.credentialsMode()"
            :limit="20"
            :refresh-key="recentRefreshKey"
            @open="onRecentOpen"
            @context="onRecentContext"
            @error="(msg: string) => emit('error', { message: msg, context: { op: 'recents' } })"
          />
        </div>
      </div>
    </transition>

    <!-- Tag editor — opened from the context menu via Etiketler. -->
    <transition name="fe-modal">
      <div
        v-if="showTagPicker && tagPickerNode && typeof tagPickerNode.id === 'number'"
        class="fe-modal__backdrop"
        @click="showTagPicker = false"
      >
        <div class="fe-modal__card fe-modal__card--md" @click.stop>
          <header class="fe-modal__head">
            <h2 class="fe-modal__title">
              {{ t('tags.title') }} - {{ tagPickerNode.basename }}
            </h2>
            <button class="fe-modal__close" :aria-label="t('tags.close')" @click="showTagPicker = false">×</button>
          </header>
          <div class="fe-modal__body">
            <TagPicker
              :node-id="tagPickerNode.id"
              :locale="locale"
              :api-base="props.config.apiBase ?? ''"
              :auth-headers="() => buildAuthHeaders()"
              :auth-credentials="api.credentialsMode()"
              @open="openTagView /* etiket:t1 — the SAME door as in the details
                     panel; `openTagView` closes this dialog on the way, because
                     leaving a modal open over the view it just navigated to is
                     a dialog nobody asked to keep. */"
              @error="(msg: string) => emit('error', { message: msg, context: { op: 'tags' } })"
            />
          </div>
        </div>
      </div>
    </transition>

    <!-- gorunum:v1-advsearch — the advanced search dialog. Its result lands in
         `files` through the same load() a toolbar search lands in, so there is
         exactly one results surface and one empty state. -->
    <AdvancedSearch
      :open="showAdvSearch"
      :locale="locale"
      :theme="themeMode"
      :initial-query="advSearchSeed"
      :folder-label="driveScopeLabel"
      :path-base="advPathBase"
      :content-search="advContentAvailable"
      :meaning-search="meaningOffered()"
      :count="advSearchCount"
      :known-tags="advKnownTags"
      @close="showAdvSearch = false"
      @submit="applyAdvancedSearch"
    />

    <!-- cila:c wiring — command palette (Ctrl/Cmd+K) + shortcuts help (?) -->
    <CommandPalette
      :initial-query="paletteSeed /* surucu:d1 */"
      :open="showPalette"
      :locale="locale"
      :files="files"
      :view-mode="viewMode"
      :can-write="(canWriteHere || offlineWritable) && !atVirtualRoot && !trashActive"
      :can-go-up="canGoUp"
      :global-search="paletteGlobalSearch"
      :hit-can="paletteHitCan /* #47 */"
      @close="showPalette = false"
      @open-hit="onPaletteOpenHit /* #47 — another account's hit goes to the host */"
      @download-hit="downloadSearchHit /* #47 */"
      @drag-hit="onPaletteDragHit /* #47 */"
      @warm-hit="onPaletteWarmHit /* #71 */"
      @drop-inside="onPaletteDropInside /* #47 */"
      @open-node="openNode"
      @navigate="(p: string) => load(p)"
      @new-folder="showNewFolder = true"
      @upload="triggerUpload"
      @toggle-view="setDisplayedViewMode(displayedViewMode === 'list' ? 'grid' : displayedViewMode === 'grid' ? 'gallery' : 'list') /* wiring:d2 + ui-fix — 3-mode cycle, to the active pane */"
      @open-trash="loadTrash"
      @refresh="refreshAll /* gorunum:v2-topbar */"
      @go-up="goUp"
      @open-theme="showThemeGallery = true /* wiring:int */"
      @open-shortcut-settings="showShortcutSettings = true /* wiring:int */"
      @start-tour="startTour() /* wiring:int */"
      :split-enabled="splitOffered /* wiring:d1 — see splitOffered */"
      @tab-new="newTabHere() /* wiring:d1 */"
      @split-toggle="toggleSplit() /* wiring:d1 */"
      @open-operations="opsCenter.reveal() /* #236 */"
      :can-import="importOffered"
      @import-cloud="showImport = true"
    />
    <ShortcutsHelp
      :open="showShortcutsHelp"
      :locale="locale"
      @close="showShortcutsHelp = false"
      @customize="showShortcutsHelp = false; showShortcutSettings = true /* wiring:c2 */"
    />
    <!-- /cila:c wiring -->

    <!-- The person's own settings — the admin app's dialog, for a host that
         asked (`config.account.settings`, the desktop app). -->
    <UserSettingsDialog
      v-if="settingsOpen"
      v-model="settingsOpen"
      :host="settingsHost"
      :initial-section="settingsStart"
    />

    <!-- The full list "See all" opens — teleported to <body>, like the web's. -->
    <NotificationsPanel
      v-if="notifFeed"
      :feed="notifFeed"
      :locale="locale"
      @open="onNotificationOpen"
    />

    <!-- wiring:c1 — tema galerisi -->
    <ThemeGallery
      :open="showThemeGallery"
      :locale="locale"
      :theme="themeMode"
      :dark="themeResolvedDark"
      :current="activeThemeId"
      :mode="themeModePref"
      :host-mode="config.theme || 'auto'"
      @close="showThemeGallery = false"
      @select="setActiveTheme"
      @mode="(m: ThemeModePref) => pickThemeMode(m)"
    />
    <!-- /wiring:c1 -->

    <input
      ref="fileInputEl"
      type="file"
      multiple
      class="fe__file-input"
      @change="onFilePicked"
    />

    <transition name="fe-toast">
      <div
        v-if="toast"
        class="fe-toast"
        :class="{ 'fe-toast--action': !!toast.actionLabel }"
        role="status"
        @click="dismissToast"
      >
        <span class="fe-toast__msg">{{ toast.message }}</span>
        <button
          v-if="toast.actionLabel && toast.action"
          type="button"
          class="fe-toast__action"
          @click.stop="runToastAction"
        >{{ toast.actionLabel }}</button>
      </div>
    </transition>

    <!-- zaman:z3 — the embed's own time-zone setting (kept in this browser) -->
    <TimeZoneDialog
      :open="showTimeZone"
      :locale="locale"
      :theme="themeMode"
      @close="showTimeZone = false"
    />

    <!-- #275 — the embed's own language setting (kept in this browser) -->
    <LanguageDialog
      v-if="embedded"
      :open="showLanguage"
      :locale="locale"
      :theme="themeMode"
      :chosen="embedLocaleChoice()"
      :fallback="embedLocaleFallback"
      :personal="personCaller"
      @pick="pickEmbedLocale"
      @close="showLanguage = false"
    />

    <!-- wiring:c2 — shortcut settings modal + Space quick-look overlay -->
    <ShortcutSettings
      :open="showShortcutSettings"
      :locale="locale"
      :theme="themeMode"
      @close="showShortcutSettings = false"
    />
    <QuickLook
      :open="quickLookOpen"
      :locale="locale"
      :file="quickLookTarget"
      :theme="themeMode"
      :preview-url="(p: string) => e2ePreviewSrc(p) /* wiring:e2 */"
      :download-url="(p: string) => (e2eUnlocked || !!vault.rootOf(p) ? e2ePreviewSrc(p) : api.downloadUrl(p)) /* wiring:e2 (+ vault) */"
      :only-office-base="e2eActive ? null : effectiveOnlyOfficeBase /* wiring:e2 */"
      :only-office-config-endpoint="effectiveOnlyOfficeConfigEndpoint"
      :can-configure="callerAdmin"
      :auth-headers="() => buildAuthHeaders({ 'Content-Type': 'application/json' })"
      :auth-credentials="api.credentialsMode()"
      :fetch-media="viewerFetchesMedia /* #494 - a header sign-in the elements cannot carry */"
      :drawio-url="effectiveDrawioUrl"
      :pdf-worker-url="props.config.pdfWorkerUrl || null"
      :viewer-base-url="effectiveViewerBaseUrl"
      :api="api /* #630 - it follows the file's new versions */"
      :refresh-copy="e2eRefreshCopy"
      :open-handlers="quickLookOpenHandlers /* #145 - a video it cannot play offers these too */"
      @close="quickLookOpen = false"
      @nav="quickLookNav"
      @open-full="quickLookOpenFull"
      @open-with="quickLookOpenWith"
    />
    <!-- /wiring:c2 -->
    <!-- wiring:c4 — onboarding coach-mark tour (teleports itself to body) -->
    <OnboardingTour
      :open="showTour"
      :locale="locale"
      :root="rootEl"
      :theme="themeMode"
      @close="onTourClose"
    />
    <!-- /wiring:c4 -->
  </div>
</template>

<style src="./styles/variables.css"></style>
<style src="./styles/base.css"></style>
<!-- The five signing faces, self-hosted. Declared here so the ONE rolled-up
     `style.css` every host already imports carries them; a browser fetches a
     `.woff2` only when text is actually drawn in that family, so a host that
     never opens a signing screen pays nothing. -->
<style src="./styles/sign-fonts.css"></style>
