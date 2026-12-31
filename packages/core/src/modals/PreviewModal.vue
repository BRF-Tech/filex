<script setup lang="ts">
/**
 * PreviewModal — inline file preview.
 *
 * Strategy by extension:
 *   image / video / audio / pdf  → native browser elements
 *   md / markdown                 → markdown-it (lazy) → rendered HTML
 *   code (js/ts/php/py/json/...)  → Monaco when ready, highlight.js
 *                                    fallback while it's still loading,
 *                                    plain `<pre>` when neither is
 *                                    installed
 *   office (docx/xlsx/pptx)       → OnlyOffice iframe (config.onlyOfficeBase)
 *   plain text (txt/log/conf)     → CodeMirror when saveText is set,
 *                                    `<pre>` otherwise
 *   mermaid (mmd/mermaid)         → MermaidViewer to look at; Edit opens
 *                                    the source in the text editor (#216)
 *   no telling extension          → as `openAs` says (a New document's
 *     (LICENSE, notes.custom)       type), else as plain text when the
 *                                    server's mime says text (#56)
 *   anything else                 → "Download" fallback
 *
 * Monaco is dynamic-imported at FileExplorer onMounted; by the time the
 * user clicks an editable code file the chunk is usually already cached.
 * We probe `getMonaco()` synchronously when the modal opens — if it's
 * not yet loaded we render the highlight.js read-only view immediately,
 * then upgrade to Monaco once the import resolves.
 */
import { sanitizeHtml } from '../lib/sanitizeHtml';
import { markdownToSafeHtml } from '../lib/markdownHtml';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue';
import type { Component } from 'vue';
import type { FileNode } from '../types/FileNode';
import type { LocaleCode } from '../types/ExplorerConfig';
import Modal from './Modal.vue';
import StarButton from '../components/StarButton.vue';
import { ensureMonaco, getMonaco, ensureHighlight, monacoEditorOptions } from '../composables/useMonacoLoader';
import { localeTag, useLocale } from '../composables/useLocale';
import { resolveLocale } from '../locales/resolve';
import { browserProbeURL } from '../lib/externalReach';
import {
  OFFICE_DOWNLOAD_ERROR,
  fetchOfficeDiagnosis,
  officeDiagnoseEndpoint,
  officeDiagnosisText,
  officeErrorCode,
  officeErrorText,
  officeEventEndsTheEditor,
  type OfficeEventChannel,
} from '../lib/officeDiagnosis';
import { fileIconTile } from '../lib/fileIcons';
import { visibleName } from '../lib/nameRule';
import { actionIconSvg } from '../lib/actionIcons';
import { requestFailure, sayFailure } from '../lib/errorWords';
import { probeSource } from '../lib/mediaTracks';
import { inlinePdfViewer, mediaBlobType, mediaFetchWanted } from '../lib/mediaSource';
import { createArchivePreviewCache } from '../lib/archivePreviewCache';
import { isOfficeExt, isTextEditable, isTextualMime } from '../lib/serverRules';
import { withAppBase } from '../lib/appBase';
import { draftKeyOf } from '../lib/internalPaths';
import { draftFolderLabel, draftsClient, type DraftDto } from '../lib/drafts';
import { useDraftSave, type SavedDraft } from '../composables/useDraftSave';
import DraftCloseModal from './DraftCloseModal.vue';
import AppFrame from '../components/plugin/AppFrame.vue';
import TextTogether from '../components/TextTogether.vue';
import { MAX_TOGETHER_BYTES } from '../lib/textSession';
import type { PluginViewRow } from '../types/Plugins';
import type { AppPlaintextDoor } from '../lib/appPlaintext';
import type { FileApi, FileLockInfo } from '../composables/useFileApi';
import { keepPlace } from '../lib/keepPlace';
import { E2eDecryptError } from '../lib/e2ecrypto';
import { labelOf as pluginLabelOf } from '../lib/pluginLabel';
import { BUILTIN_VIEWER, openHandlerLabel, type OpenHandler } from '../lib/appViewer';
import { documentPageUrl } from '../lib/documentPage';
import { rowIsEncrypted } from '../lib/encryptedRow';
import { editsAsText } from '../lib/textKinds';
import { saveBytesFile } from '../lib/textOut';
import VideoPreview, { type VideoOpener } from '../components/VideoPreview.vue';
import DraftConflictModal from './DraftConflictModal.vue';
import OutsideChangeModal from './OutsideChangeModal.vue';
import RemoteImageDialog from './RemoteImageDialog.vue';
import { provideRemoteImages, useRemoteImages } from '../composables/useRemoteImages';
import { renderMermaid } from '../lib/mermaidRender';
import { createSaveQueue } from '../lib/textSaveQueue';
import { VERSION_HEADER, versionOf } from '../lib/appSaveAside';
import {
  officeSession,
  officeSessionEndpoint,
  outsideAction,
  outsideDocumentName,
  type OutsideAnswer,
  type OutsideChange,
  type OutsideChoice,
} from '../lib/outsideChange';
import { useDocumentWatch } from '../composables/useDocumentWatch';
import {
  buildOfficeFrame,
  frameOriginOf,
  frameSetting,
  linkOfficeFrame,
  newFrameSession,
  warnEditorInPage,
  type OfficeFrameEvent,
  type OfficeFrameLink,
} from '../lib/officeFrame';

const props = defineProps<{
  open: boolean;
  locale: LocaleCode;
  file: FileNode | null;
  previewUrl: (path: string) => string;
  downloadUrl: (path: string) => string;
  /**
   * The host's say on a Download link of this viewer (task #491,
   * `config.downloadFile`): `true` means the host took the download and the
   * link is not followed. Absent, or anything else: the link as it was.
   */
  takeDownload?: ((path: string) => boolean) | null;
  onlyOfficeBase?: string | null;
  onlyOfficeConfigEndpoint?: string | null;
  /**
   * Could this person set up a missing service (`capabilities.caller_admin`)?
   * Only changes WHICH sentence a missing document server gets: an
   * administrator is told where to set it up, everybody else that it is not
   * available here and how to get the file anyway.
   */
  canConfigure?: boolean;
  saveTextEndpoint?: string | null;
  /** Endpoint for the archive (zip/rar/7z/tar) member list. Forwarded to
   *  ArchiveViewer, which otherwise assumes a same-origin path. */
  archiveListEndpoint?: string | null;
  openMode?: 'edit' | 'view';
  authHeaders?: () => Record<string, string> | Promise<Record<string, string>>;
  authCredentials?: RequestCredentials;
  /**
   * #494 - the sign-in is a header the page holds and nothing puts it on an
   * element's request (lib/mediaSource `mediaNeedsFetch`): a picture, a PDF
   * and a sound or film up to 200 MB are fetched with `authHeaders` and shown
   * from memory. Unset: the elements load the preview address, as before.
   */
  fetchMedia?: boolean;
  /** New rich-viewer config (forwarded by FileExplorer from ExplorerConfig). */
  drawioUrl?: string | null;
  pdfWorkerUrl?: string | null;
  pdfSaveUrl?: string | null;
  /** Standalone full-screen viewer route — `?path=…&storage=…&type=…`. */
  viewerBaseUrl?: string | null;
  /* wiring:e2 — false hides the "Edit" / "Open in New Tab" buttons.
   * The standalone route fetches RAW server bytes, which inside an
   * E2E-encrypted folder is ciphertext (and its save path could clobber
   * the encrypted blob) — the host disables the escape hatches there. */
  newTabEnabled?: boolean;
  /** Drop the dialog chrome (backdrop tint, header bar, footer actions)
   *  so the viewer fills the full viewport. Used by the standalone
   *  /files/edit route where the browser tab IS the container — a
   *  modal frame on top of the editor just steals real estate. */
  chromeless?: boolean;
  /** When the dynamic-viewer chunk fails to load, fall back to the
   *  legacy native renderer (e.g. native `<object>` for PDFs). */
  /** Explicit theme. Forwarded to the underlying Modal (which tags
   *  its backdrop with `.fe--theme-{light,dark}` so the CSS variable
   *  override matches the host admin shell) and to Monaco (vs vs
   *  vs-dark). When unset Monaco falls back to `prefers-color-scheme`
   *  and the modal cascade follows whatever `.fe` parent it gets. */
  theme?: 'light' | 'dark' | 'auto';
  /* === gorunum:v1-viewer — the full-bleed overlay's own contract ===
   * Everything below is OPTIONAL and answered by the host, because the
   * modal cannot invent any of it: it is handed ONE file and has no idea
   * what list that file came out of, nor where the API lives. */
  /** 1-based position of `file` in the host's current file list. */
  index?: number;
  /** How many files that list holds. `index` + `total` draw "1 of 9";
   *  with either missing the counter is simply absent — a counter that
   *  guesses is worse than no counter. */
  total?: number;
  /** Draw the prev/next chevrons even when index/total are unknown.
   *  QuickLook sets it because its host already answers `nav`. */
  navEnabled?: boolean;
  /** API origin for the star toggle — same meaning as ExplorerConfig.apiBase.
   *  Omitted = same origin, which is what the admin UI wants. */
  apiBase?: string;
  /** Draw the share action. Off by default on purpose: a share button with
   *  no host listening to `@share` is a control that lies. */
  shareEnabled?: boolean;
  /** #493 - also draw "Share by link…" beside Share: the host takes Share
   *  itself (`config.shareFile`, a phone's share sheet) and `@share-link`
   *  opens its link dialog. Only with `shareEnabled`. */
  shareLinkEnabled?: boolean;
  /**
   * Open `file` AS this type — an extension, no dot — instead of by its name
   * (#56). The New document dialog made `LICENSE` as Plain text, so it opens
   * in the text editor although its name picks no viewer at all; `README`
   * made as Markdown opens in the markdown editor. Unset: the name decides,
   * as it always has. The host passes it for the one file it applies to.
   */
  openAs?: string | null;
  /**
   * Drafts (issue #71): the drafts API, `<api>/api/files/drafts`. With it, a
   * file whose path is a draft's (`<storage>://.filex-drafts/…`, lib/
   * internalPaths `draftKeyOf`) is edited AS a draft: the bar across the top
   * says where it will be saved and carries the Save that puts it there,
   * closing asks what should become of it (DraftCloseModal), and leaving the
   * page with edits in it asks the browser's own question. Every host passes
   * it — the explorer, the standalone editor tab, the desktop's document
   * windows (which load that tab) — so a draft behaves the same wherever it
   * is opened. Absent: nothing here changes.
   */
  draftsEndpoint?: string | null;
  /**
   * v4 — an app's own interface that opens this file (a `viewer` view the
   * host matched to it, docs/APP-PLUGINS-API.md → An app's own interface).
   * It takes the built-in viewer's place: the same bar, the same draft
   * behaviour, the same close question. Needs `api`.
   */
  appViewer?: PluginViewRow | null;
  /**
   * 0.51 - the host opens this file in ONLYOFFICE although its extension picks
   * another viewer: a .csv, whose handler (lib/appViewer) is ONLYOFFICE by
   * default while it is configured, or "Open with" chose it. The office editor
   * takes the built-in viewer's place, with an office document's Edit button.
   */
  inOffice?: boolean;
  /** The explorer's API — what an app's interface reads and saves through. */
  api?: FileApi | null;
  /** The person's display name, for an app's interface. */
  userName?: string;
  /** Storage names an app's save-as may span (AppFrame `storages`); absent,
   *  the frame asks the server's listing. */
  storages?: string[];
  /**
   * #184 - the document open in the office editor changed OUTSIDE it. The
   * host says so (the desktop app watches the file on the computer, the web
   * hears the server's realtime feed); the viewer decides: nothing of this
   * editor's unsaved, the new version is loaded with a note; otherwise the
   * person is asked which version stays (OutsideChangeModal), and the answer
   * goes back as `outside-resolved`. lib/outsideChange has the rule.
   */
  outsideChange?: OutsideChange | null;
  /**
   * filex 0.56 (task #189): the file is in an encrypted folder this tab
   * holds the key of, and `appViewer` may be handed it in the clear - the
   * door that decrypts and encrypts it here (lib/appPlaintext, AppFrame
   * `e2e`). The host gives it only where lib/appViewer offered the app
   * (`e2ePlaintext`).
   */
  appE2e?: AppPlaintextDoor | null;
  /** Opens that folder with its new password, when its key was changed meanwhile. */
  appUnlock?: ((password: string) => Promise<string | null>) | null;
  /**
   * #630 - the file is in an encrypted folder this tab holds the key of, and
   * filex's own text editor may read and write it here: the door that does
   * it, and what takes the folder's new password when its key is changed
   * while the file is open (null when it opened, else what to say).
   */
  textE2e?: { door: AppPlaintextDoor; unlock: (path: string, password: string) => Promise<string | null> } | null;
  /**
   * #145 - the handlers that open this file (lib/appViewer `openHandlersFor`
   * `.on`, what the file menu's Open with lists). A video this browser cannot
   * play offers "Open with <app>" for each app among them, as `open-with`;
   * absent, or no app, it offers the download alone.
   */
  openHandlers?: OpenHandler[] | null;
  /**
   * #630 - `previewUrl` answers a copy the host decrypted, and the file has a
   * new version: make the copy again. false: it cannot be made, and what is on
   * screen stays. Absent: `previewUrl` is the server's own address.
   */
  refreshCopy?: ((path: string) => Promise<boolean>) | null;
  /**
   * #630 - somebody has this file open in another program: ask them to edit it
   * together instead. `shown` is called with the name of the person who was
   * shown it; false: it could not be sent. Absent: not offered.
   */
  invite?: ((shown: (name: string) => void) => Promise<boolean>) | null;
}>();

const emit = defineEmits<{
  (e: 'close'): void;
  /** Previous / next file. −1 and +1, the SAME contract QuickLook already
   *  emits upward — the chevrons are a second trigger for it, not a second
   *  navigation mechanism. The host keeps the `file` prop in sync. */
  (e: 'nav', delta: number): void;
  /** The host opens its own share dialog for `file`: the one in view, which
   *  after a draft's Save is the saved file, not the draft the viewer was
   *  opened on (#85). Only reachable when `shareEnabled`. */
  (e: 'share', file: FileNode): void;
  /** #493 - the host's link dialog for `file`, when Share goes elsewhere.
   *  Only reachable when `shareEnabled` and `shareLinkEnabled`. */
  (e: 'share-link', file: FileNode): void;
  /** The star toggle succeeded — so the host can update its listing row. */
  (e: 'starred', value: boolean): void;
  /** Drafts (issue #71): the draft was saved — it is a file at `path` now.
   *  The viewer keeps editing it there; the host refreshes what it shows. */
  (e: 'draft-saved', saved: SavedDraft): void;
  /** Drafts: the draft was discarded (it is in the trash). Followed by `close`. */
  (e: 'draft-discarded'): void;
  /** v4 — an app's interface asked for a line to be said (`ui.toast`). */
  (e: 'toast', message: string): void;
  /** v4 — an app's interface queued a job (`job.submit`); the raw ops row. */
  (e: 'op', op: Record<string, unknown>): void;
  /** #110: the file in view was saved from here (an app's interface, the
   *  code or Markdown editor): its new size, so the host's row catches up. */
  (e: 'saved', saved: { path: string; size?: number }): void;
  /** filex 0.56: the app's interface says it holds changes it has not saved
   *  (`ui.dirty`), each time it says it - a lock that closes the viewer
   *  tells the person what was lost, and a vault counts it as activity. */
  (e: 'app-dirty', dirty: boolean): void;
  /** #630: the text in the editor holds something its file does not have yet:
   *  a page that shows the document in its title marks it there. */
  (e: 'text-unsaved', yes: boolean): void;
  /** #184: whether the office editor holds an edit of this session's (sticky
   *  from the first keystroke until the editor is reloaded). The desktop app
   *  reads it; nothing else has to. */
  (e: 'office-edited', edited: boolean): void;
  /** #184: what became of an `outsideChange` - taken in without a question
   *  ('reloaded'), or the person's answer. */
  (e: 'outside-resolved', answer: OutsideAnswer): void;
  /** #145: "Open with <app>" from a file the viewer cannot show - the host
   *  opens it with that handler (an `openHandlers` id). */
  (e: 'open-with', id: string): void;
}>();

const { t, formatSize, formatDate, nodeDisplayName } = useLocale(() => props.locale);
const archivePreviewCache = createArchivePreviewCache();

/* === #630 - a file another program holds ===
 * It is shown here, not edited, until that program closes it (`onNotTogether`,
 * `checkHeld`). `path`: whose lock it is about - another file in view is not. */
interface Held {
  path: string;
  free: boolean;
  mine: boolean;
  /** Asked to edit it together: no answer yet, none in time, or shown. */
  asked: '' | 'waiting' | 'away' | 'shown';
  shownTo: string;
}
const held = ref<Held | null>(null);
const heldHere = computed(() => (props.open && held.value && held.value.path === props.file?.path ? held.value : null));
/** How the file is open now: as the host asked, or to look at while it is held. */
const modeNow = computed(() => (heldHere.value ? 'view' : props.openMode));
/** Counts the versions of the file in view that were loaded in its place. */
const srcRev = ref(0);

/**
 * The extension that picks the viewer.
 *
 * Normally the file's own. Two exceptions, both for a file whose name does not
 * say what it is (#56): the host's `openAs` (the type a New document was made
 * as), and — for a name that picks NO viewer, like `LICENSE` or
 * `example.custom` — the server's mime: bytes it calls text open as the plain
 * text they are, instead of the "Download" fallback. A name that does pick a
 * viewer keeps it whatever the mime says.
 */
function ext(f: FileNode | null): string {
  if (!f) return '';
  if (props.openAs && f === props.file) return props.openAs.toLowerCase();
  const own = (f.extension || '').toLowerCase();
  if (!picksViewer(own) && isTextualMime(f.mime_type)) return 'txt';
  return own;
}

const IMAGE = ['jpg', 'jpeg', 'png', 'webp', 'gif', 'bmp', 'avif', 'svg', 'heic'];
const VIDEO = ['mp4', 'webm', 'mov', 'mkv', 'm4v', 'ogv'];
const AUDIO = ['mp3', 'wav', 'ogg', 'flac', 'm4a', 'aac', 'opus'];

const CODE_LANGS: Record<string, string> = {
  md: 'markdown', markdown: 'markdown',
  txt: 'plaintext', log: 'plaintext',
  js: 'javascript', mjs: 'javascript', cjs: 'javascript',
  ts: 'typescript', tsx: 'typescript', jsx: 'javascript',
  vue: 'xml', svelte: 'xml', html: 'xml', htm: 'xml', xml: 'xml', svg: 'xml',
  css: 'css', scss: 'scss', sass: 'scss', less: 'less',
  json: 'json', jsonc: 'json',
  yml: 'yaml', yaml: 'yaml',
  php: 'php', py: 'python', rb: 'ruby', go: 'go', rs: 'rust',
  java: 'java', kt: 'kotlin', swift: 'swift', cpp: 'cpp', c: 'c',
  h: 'cpp', hpp: 'cpp', cs: 'csharp', dart: 'dart',
  sh: 'bash', bash: 'bash', zsh: 'bash', fish: 'bash',
  sql: 'sql',
  toml: 'ini', ini: 'ini', conf: 'ini', env: 'bash', cfg: 'ini',
  dockerfile: 'dockerfile',
  graphql: 'graphql', gql: 'graphql',
  diff: 'diff', patch: 'diff',
};
// CSV/TSV land in the rich viewer (`csv` kind below) instead of the
// legacy plain-text path so the user gets a proper table preview.
const TEXT_PLAIN = ['txt', 'log'];
/* The document server's formats are the SERVER's answer (lib/serverRules
 * `isOfficeExt`, `capabilities.edit_kinds`, #211) - the one the explorer's
 * menu reads too, so a type previewed as "office" is exactly a type whose
 * Open needs ONLYOFFICE. */

/** What Viewer3D opens. */
const MODEL_3D = ['glb', 'gltf', 'obj', 'stl', 'fbx', '3ds'];

/**
 * Lazy viewer map — extension → component loader. Each loader is a
 * dynamic import so the viewer chunk only ships when the file type
 * is actually opened. The PreviewModal mounts the resolved component
 * via `<component :is="ViewerCmp" />` once the dynamic import settles.
 */
const VIEWER_MAP: Record<string, () => Promise<Component>> = {
  glb: () => import('../viewers/Viewer3D.vue'),
  gltf: () => import('../viewers/Viewer3D.vue'),
  obj: () => import('../viewers/Viewer3D.vue'),
  stl: () => import('../viewers/Viewer3D.vue'),
  fbx: () => import('../viewers/Viewer3D.vue'),
  '3ds': () => import('../viewers/Viewer3D.vue'),

  epub: () => import('../viewers/EpubViewer.vue'),

  mmd: () => import('../viewers/MermaidViewer.vue'),
  mermaid: () => import('../viewers/MermaidViewer.vue'),

  drawio: () => import('../viewers/DrawioViewer.vue'),
  dio: () => import('../viewers/DrawioViewer.vue'),

  tif: () => import('../viewers/TiffViewer.vue'),
  tiff: () => import('../viewers/TiffViewer.vue'),

  psd: () => import('../viewers/PsdViewer.vue'),

  // Only where the browser has no PDF viewer of its own (`kind`).
  pdf: () => import('../viewers/PdfViewer.vue'),

  ipynb: () => import('../viewers/IpynbViewer.vue'),

  csv: () => import('../viewers/CsvViewer.vue'),
  tsv: () => import('../viewers/CsvViewer.vue'),

  zip: () => import('../viewers/ArchiveViewer.vue'),
  '7z': () => import('../viewers/ArchiveViewer.vue'),
  rar: () => import('../viewers/ArchiveViewer.vue'),
  tar: () => import('../viewers/ArchiveViewer.vue'),
  gz: () => import('../viewers/ArchiveViewer.vue'),
  tgz: () => import('../viewers/ArchiveViewer.vue'),
  bz2: () => import('../viewers/ArchiveViewer.vue'),
  tbz2: () => import('../viewers/ArchiveViewer.vue'),
  xz: () => import('../viewers/ArchiveViewer.vue'),
  txz: () => import('../viewers/ArchiveViewer.vue'),
};

/* The viewers that draw a diagram from its TEXT and do not edit it: Edit opens
 * that text in the built-in text editor, which save-text saves (`kind` is
 * 'code' in edit mode). ⚠ #216: Edit used to open the Mermaid viewer again,
 * which has no save - the person changed nothing they could keep. */
const SOURCE_VIEWERS = new Set(['mmd', 'mermaid']);

type PreviewKind =
  | 'image' | 'video' | 'audio' | 'pdf' | 'markdown' | 'code'
  | 'office' | 'text' | 'viewer' | 'app' | 'other';

/** Does this extension, on its own, pick a surface? The same lists `kind`
 *  reads below — an extension that falls through all of them is 'other'. */
function picksViewer(e: string): boolean {
  if (!e) return false;
  return (
    IMAGE.includes(e) || VIDEO.includes(e) || AUDIO.includes(e) || e === 'pdf' ||
    e === 'md' || e === 'markdown' || e in CODE_LANGS || e in VIEWER_MAP ||
    isOfficeExt(e) || TEXT_PLAIN.includes(e) || isTextEditable({ extension: e })
  );
}

/** The app interface this file opens in, when the host matched one. */
const appView = computed(() => (props.appViewer?.ui && props.api ? props.appViewer : null));
const appFrameRef = ref<InstanceType<typeof AppFrame> | null>(null);
/** The app's interface holds changes it has not saved (`ui.dirty`). */
const appDirty = ref(false);
const appLabel = computed(() => (appView.value ? pluginLabelOf(appView.value.label, props.locale) || appView.value.plugin : ''));
/** The file as the app's interface is handed it: its name, never storage paths beyond the one it may save. */
const appFiles = computed(() =>
  props.file
    ? [{
        path: props.file.path,
        name: props.file.basename,
        size: props.file.size ?? undefined,
        mime: props.file.mime_type ?? undefined,
        // The storage takes no writes, or this person may only look: the
        // interface is told it cannot save, and a save is refused here too.
        readOnly: !!props.file.read_only || props.file.perm === 'viewer' || props.file.perm === 'none',
        // As the server stamped it (#189): the interface is told, never guesses.
        ...(props.file.encrypted ? { encrypted: props.file.encrypted } : {}),
        // Its listing's date: with the size, the `expect` of an encrypted
        // file's save (filex 0.56).
        ...(typeof props.file.last_modified === 'number' ? { modified: props.file.last_modified } : {}),
      }]
    : [],
);
/** An app's interface saved: the file in view when it saved the first of its
 *  files (`index` 0), and the header and the host learn its new size. */
function onAppSaved(r: { path: string; size: number; index: number }): void {
  draftTouched.value = true;
  if (r.index === 0) noteSaved(livePath.value, r.size);
}
function onAppDirty(v: boolean): void {
  appDirty.value = v;
  emit('app-dirty', v);
  if (v) draftTouched.value = true;
}

/** The address filex's own PDF viewer gave up on. */
const pdfGaveUpOn = ref('');
const kind = computed<PreviewKind>(() => {
  // An app the administrator installed for this type takes the built-in
  // viewer's place (the host decided it matches: its `applies` rule).
  if (appView.value) return 'app';
  const e = ext(props.file);
  // A name that is text on its own (`Makefile`, `Dockerfile`) - the server's
  // list (#211) - opens in the text editor; anything else nameless is 'other'.
  if (!e) {
    if (!isTextEditable({ basename: props.file?.basename, extension: '' })) return 'other';
    return modeNow.value !== 'view' ? 'code' : 'text';
  }
  // 0.51 - ONLYOFFICE, when the host opens the file there (a .csv).
  if (props.inOffice) return 'office';
  if (IMAGE.includes(e)) return 'image';
  if (VIDEO.includes(e)) return 'video';
  if (AUDIO.includes(e)) return 'audio';
  // The browser's own viewer in an <object>, with its search, zoom and pages.
  // One that says it has none (a phone's WebView) gets filex's, on pdf.js;
  // where that cannot draw it either, the <object>'s words and its link.
  if (e === 'pdf') return inlinePdfViewer() || pdfGaveUpOn.value === src.value ? 'pdf' : 'viewer';
  // Markdown stays in its own branch (gets the split view in edit mode);
  // plain text → code editor in edit mode, raw <pre> in view mode.
  const wantEdit = modeNow.value !== 'view';
  if (e === 'md' || e === 'markdown') return 'markdown';
  if (e in CODE_LANGS) return 'code';
  // A diagram drawn from its text (Mermaid): Edit opens that text in the text
  // editor, which save-text saves (#216) - the viewer itself only draws it.
  if (e in VIEWER_MAP) {
    if (wantEdit && SOURCE_VIEWERS.has(e) && isTextEditable({ basename: props.file?.basename, extension: e })) return 'code';
    return 'viewer';
  }
  if (isOfficeExt(e)) return 'office';
  if (TEXT_PLAIN.includes(e)) return wantEdit ? 'code' : 'text';
  // Text the server saves (`.properties`, `.lua`, a `Makefile`) that has no
  // highlighter of its own here: the plain editor, not "Download".
  if (isTextEditable({ basename: props.file?.basename, extension: e })) return wantEdit ? 'code' : 'text';
  return 'other';
});

// --- Rich viewer plumbing ---
//
// `viewerCmp` holds the dynamically-imported component once the load
// resolves. Stored in a `shallowRef` because the component itself
// shouldn't be deep-watched.
const viewerCmp = shallowRef<Component | null>(null);
const viewerLoadError = ref<string | null>(null);

async function loadViewerFor(extension: string): Promise<void> {
  viewerCmp.value = null;
  viewerLoadError.value = null;
  const loader = VIEWER_MAP[extension];
  if (!loader) return;
  try {
    const mod = (await loader()) as { default?: Component };
    viewerCmp.value = mod.default ?? (mod as unknown as Component);
  } catch (err) {
    viewerLoadError.value = said(err, 'err.viewer_failed').text;
    if (extension === 'pdf') onPdfFallback();
  }
}

function onPdfFallback(): void {
  pdfGaveUpOn.value = src.value;
}

/** Build the props bundle pushed into the active viewer component. */
const viewerProps = computed(() => {
  const e = ext(props.file);
  const base: Record<string, unknown> = {
    url: src.value,
    ext: e,
    mime: props.file?.mime_type,
    t,
    /* The viewer's language as a code, for the one thing `t` cannot give it:
       how a NUMBER is written (a size in the archive list). */
    locale: props.locale,
    authHeaders: props.authHeaders,
    authCredentials: props.authCredentials,
  };
  if (props.file) {
    base.filePath = stripAdapter(props.file.path);
    // Archive viewer needs the adapter-qualified path because the
    // /api/files/archive/list handler falls back to storages[0] when
    // no adapter prefix is present — on multi-storage instances that
    // 500s for every non-default storage (sample.zip on fm s3-test).
    if (['zip', 'rar', '7z', 'tar', 'gz', 'tgz', 'bz2', 'tbz2', 'xz', 'txz'].includes(e)) {
      base.filePath = props.file.path;
      if (props.archiveListEndpoint) base.archiveListUrl = props.archiveListEndpoint;
      base.archivePreviewCache = archivePreviewCache;
    }
  }
  if (e === 'drawio' || e === 'dio') {
    // ⚠ The adapter-qualified path: the diagram is saved through save-text,
    // which resolves a bare path against the first storage (see saveMarkdown).
    base.filePath = livePath.value;
    base.drawioUrl = props.drawioUrl ?? undefined;
    base.canConfigure = props.canConfigure === true;
    base.saveUrl = props.saveTextEndpoint ?? undefined;
    base.readOnly = modeNow.value === 'view';
  }
  // The model's own element cannot carry the sign-in either (#494).
  if (MODEL_3D.includes(e)) base.fetchMedia = props.fetchMedia === true;
  if (e === 'pdf') {
    base.pdfWorkerUrl = props.pdfWorkerUrl ?? undefined;
    base.pdfSaveUrl = (modeNow.value !== 'view' && props.pdfSaveUrl) || undefined;
  }
  return base;
});

function openInNewTab(): void {
  buildAndOpenStandalone(props.openMode || 'edit');
}

function openEditInNewTab(): void {
  buildAndOpenStandalone('edit');
}

function buildAndOpenStandalone(mode: 'view' | 'edit'): void {
  if (!props.file) return;
  const e = ext(props.file);
  // Keep the adapter-qualified path intact so the editor route
  // resolves the storage from the URL (stripping it falls back to
  // storages[0] and 404s for any non-default adapter). Default base
  // is the SFC's standalone /files/edit route — under the base path this
  // document was served from (lib/appBase), '' everywhere but the admin app
  // under a sub-path; embedders override via viewerBaseUrl when they mount us
  // elsewhere.
  const base = props.viewerBaseUrl || withAppBase('/files/edit');
  // The app's interface it is open in goes along (`app=plugin/view`): the
  // tab opens it in the same app, whatever else opens the type. So does
  // ONLYOFFICE (0.51, `app=onlyoffice`).
  const app = appView.value ? `${appView.value.plugin}/${appView.value.id}` : props.inOffice ? 'onlyoffice' : null;
  const url = documentPageUrl(base, props.file, { mode, type: e, app });
  window.open(url, '_blank', 'noopener');
}

/**
 * Whether this file has an "edit" surface here: an office document (the
 * document server), or text the built-in editor opens and save-text saves -
 * a draw.io or Mermaid diagram included, which their viewers save as text.
 * Both are the server's answer (lib/serverRules, #211): the list that stood
 * here offered Edit on `.graphql` and `.mmd`, which save-text then refused
 * with a 415, and none on `.properties`, `.lua` or a `Makefile`, which it
 * saves. Read-only kinds (image, video, audio, 3D, archive) have none.
 */
/* The viewers here that EDIT what they show (and save it as text): draw.io's.
 * Any other viewer only shows its file (the table a .csv is drawn as), so text
 * the server saves but this client has no editor for in that viewer is not
 * offered Edit. Which components exist is this client's own knowledge, not a
 * rule of the server's - whether the file is saved as text at all stays the
 * server's (isTextEditable). */
const EDITING_VIEWERS = new Set(['drawio', 'dio']);

const canEditKind = computed<boolean>(() => {
  const f = props.file;
  if (!f) return false;
  // An encrypted file is edited by an app or, a text of a folder that is open
  // here, by filex's text editor, which seals it (`textE2e`). Anything else
  // would save through the server, in the clear.
  if (rowIsEncrypted(f) && !appView.value) return !!props.textE2e && editsAsText(f);
  if (props.inOffice === true) return true;
  const e = ext(f);
  if (isOfficeExt(e)) return true;
  if (!isTextEditable({ basename: f.basename, extension: e, mime_type: f.mime_type })) return false;
  return kind.value !== 'viewer' || EDITING_VIEWERS.has(e) || SOURCE_VIEWERS.has(e);
});

/**
 * 0.51 - a .csv being edited in ONLYOFFICE is saved as a CSV: what that keeps
 * and what it does not, before anything is saved. ONLYOFFICE says it too, in
 * English only and under its own tips (measured on Docs 9.4).
 */
const csvOfficeNote = computed(() => kind.value === 'office' && ext(props.file) === 'csv' && modeNow.value !== 'view');

/**
 * The Edit button of a document whose editor is an optional service that is
 * not there — ONLYOFFICE for office files, draw.io for diagrams. It led to a
 * tab that could only say so. The owner's rule (lib/serviceGate): greyed with
 * where to set it up for someone who can, not offered to anybody else.
 */
const editNeeds = computed<'' | 'onlyoffice' | 'drawio'>(() => {
  const e = ext(props.file);
  if ((isOfficeExt(e) || props.inOffice) && !props.onlyOfficeBase) return 'onlyoffice';
  if ((e === 'drawio' || e === 'dio') && !props.drawioUrl) return 'drawio';
  return '';
});
const editTitle = computed(() =>
  editNeeds.value === 'onlyoffice'
    ? t('ctx.needs_onlyoffice')
    : editNeeds.value === 'drawio'
      ? t('ctx.needs_drawio')
      : t('viewer.edit'),
);

// Keep adapter prefix so backend resolves the right storage — stripping
// it defaults to storages[0] and 404s on any non-default adapter.
const src = computed(() => {
  if (!props.file) return '';
  const rev = srcRev.value;
  const url = props.previewUrl(props.file.path);
  // A new version of the file in view: an address the browser has no copy of.
  if (!rev || /^(blob|data):/.test(url)) return url;
  return `${url}${url.includes('?') ? '&' : '?'}_rev=${rev}`;
});
/* Drafts: after its Save the draft is a file somewhere else — the download
   is of THAT file (livePath); the preview source is left alone, because
   changing it would reload the editor that is still open on the document. */
const download = computed(() => (props.file ? props.downloadUrl(livePath.value) : ''));

/* #491 — every Download link in the viewer (the bar's, and the ones a file it
   cannot show offers) is `<a :href="download">`. One listener on the viewer
   asks the host first; a host that signs in with a key in a header cannot
   have the link followed (lib/hostDownload). */
function onViewerClick(e: MouseEvent) {
  if (!download.value || e.defaultPrevented) return;
  const a = (e.target as Element | null)?.closest?.('a[href]');
  if (!a || a.getAttribute('href') !== download.value) return;
  // A text of an encrypted folder: `download` is the copy decrypted when it
  // was opened, and the text on screen has gone on since.
  const now = props.textE2e ? togetherRef.value?.bytes() : null;
  if (now) {
    e.preventDefault();
    saveBytesFile(props.file?.basename ?? '', now);
    return;
  }
  if (!props.takeDownload) return;
  if (props.takeDownload(livePath.value)) e.preventDefault();
}

function stripAdapter(p: string): string {
  const idx = p.indexOf('://');
  return idx === -1 ? p : p.slice(idx + 3);
}

/* === gorunum:v1-viewer — full-bleed overlay chrome ===
 *
 * The card modal (title bar + Download/Close footer) is gone; what replaces
 * it is one bar across the top, a chevron on each screen edge and a floating
 * zoom pill. `chromeless` is untouched: the standalone /files/edit route still
 * gets the bare viewer with no chrome at all, which is the whole point of that
 * flag — the browser tab is its container.
 */

/** Chrome is drawn for the in-page overlay only. */
const showChrome = computed(() => !props.chromeless);

const viewerEl = ref<HTMLElement | null>(null);

const tileHtml = computed(() => (props.file ? fileIconTile(props.file) : ''));
/** #145 - the apps an unplayable video can be opened with: every handler but
 *  filex's own viewer, which is the one that could not play it. */
const videoOpeners = computed<VideoOpener[]>(() =>
  (props.openHandlers ?? [])
    .filter((h) => h.id !== BUILTIN_VIEWER)
    .map((h) => ({ id: h.id, label: openHandlerLabel(h, t, props.locale) })),
);
const displayName = computed(() => (props.file ? nodeDisplayName(props.file) : ''));

/** "1 of 9" — only when the host answered BOTH halves. */
const counterText = computed(() => {
  const i = props.index;
  const n = props.total;
  if (!i || !n || n < 1 || i < 1) return '';
  return t('viewer.counter', { i, n });
});

/**
 * #110: what a save made in this viewer changed, until the host's row says
 * it too. The header read the size and date the file had when it was opened,
 * after any number of saves: filextext re-keyed its workspace after a password
 * reset (a new version on the storage) and the header still said 1.92 KB.
 * Only the file in view (`livePath`); another file shown resets it.
 */
const savedMeta = ref<{ path: string; size?: number; at: number } | null>(null);
watch(
  () => props.file?.path,
  () => {
    savedMeta.value = null;
  },
);
function noteSaved(path: string, size?: number): void {
  savedMeta.value = { path, size, at: Date.now() };
  emit('saved', { path, size });
}
/** The bytes a text save puts on the storage. */
function utf8Size(text: string): number {
  return new TextEncoder().encode(text).length;
}

/** `246.3 KB • Sep 9, 2026 • 1 of 9`, with any unknown part left out
 *  rather than printed as a placeholder.
 *  ⚠ A draft's size is unknown here, so it is left out: the draft is being
 *  written while it is open (the editors and an app save into it, and its
 *  Save moves it), and the row it was opened with carries the size it had
 *  when it was made - "0 B" for every New document, kept on screen through
 *  every save (measured with filextext, 0.48.0: "0 B" after the app had
 *  written 4.47 KB). `draftKey` is the path's answer, so it holds from the
 *  first frame, before the server has said whose draft it is. */
const metaLine = computed(() => {
  const f = props.file;
  if (!f) return '';
  const parts: string[] = [];
  const saved = savedMeta.value && savedMeta.value.path === livePath.value ? savedMeta.value : null;
  // A save made in this viewer reports what it wrote (noteSaved): that figure
  // is shown, a draft's included. The row's own size never is for a draft.
  const size = typeof saved?.size === 'number' ? saved.size : draftKey.value ? undefined : f.size;
  if (typeof size === 'number' && f.type === 'file') parts.push(formatSize(size));
  const when = formatDate(saved ? saved.at : f.last_modified);
  if (when) parts.push(when);
  if (counterText.value) parts.push(counterText.value);
  return parts.join(' • ');
});

/** The chevrons appear only where prev/next actually goes somewhere. */
const canNav = computed(
  () => showChrome.value && (props.navEnabled === true || (props.total ?? 0) > 1),
);

/**
 * #110: the chevrons stand BESIDE a surface that fills the stage, never on it.
 * They are drawn at the screen's edges, over the stage. A photo has ground
 * around it there; an app's own interface, an editor or a document viewer
 * reaches the edge, and the chevrons covered it: filextext's page list and its
 * scroll bar, measured in Firefox and WebKit with two files in the folder.
 * Such a stage keeps a gutter on each side for them (`fe-viewer__stage--gutter`).
 * Which surfaces fill the stage is FILL_KINDS alone: a kind added there gets
 * its gutter with nothing else to remember.
 */
const chevGutter = computed(() => canNav.value && FILL_KINDS.has(kind.value));

/** Starring is the real thing, not a second implementation: StarButton +
 *  lib/star.ts, the same pair the listing rows use. It needs the DB node id,
 *  which client-synthesized rows do not carry — no id, no button. */
const starNodeId = computed(() =>
  typeof props.file?.id === 'number' ? (props.file.id as number) : null,
);

/**
 * Which kinds get the stage stretched instead of centred. Editors and
 * document surfaces want every pixel; a photo wants to sit in the middle
 * of the ground with room around it. An app's own interface (`app`) is an
 * editor too. The ONE list: the chevrons' gutter (chevGutter) reads it.
 */
const FILL_KINDS = new Set(['pdf', 'markdown', 'code', 'text', 'office', 'viewer', 'app']);
const stageModifier = computed(() =>
  FILL_KINDS.has(kind.value) || togetherOn.value ? 'fe-preview--fill' : 'fe-preview--center',
);

/* --- Zoom (image only) ----------------------------------------------
 *
 * ⚠ The pill is hidden for pdf / office / drawio. Those three paint their
 * OWN zoom control inside their surface, and a second one wired to nothing
 * is a control that lies — worse than no control, because the user reads a
 * percentage that the thing on screen does not obey.
 */
const ZOOM_STEPS = [0.25, 0.5, 0.75, 1, 1.25, 1.5, 2, 3, 4];
const zoom = ref(1);
const imgEl = ref<HTMLImageElement | null>(null);
/** The width the image settles at when it is fit to the stage (zoom = 1).
 *  Everything else is a multiple of it, which is what makes "100%" mean
 *  "the size you first saw" rather than "the pixel size of the file". */
const fitWidth = ref(0);
const imageMode = ref<'fit' | 'width' | 'original'>('fit');
const naturalWidth = ref(0);

function selectImageMode(mode: 'width' | 'original'): void {
  imageMode.value = mode;
  zoom.value = 1;
  void nextTick(() => imgEl.value?.parentElement?.scrollTo({ top: 0, left: 0 }));
}

const canZoom = computed(() => showChrome.value && kind.value === 'image' && !mediaError.value);

function measureFit(): void {
  if (!imgEl.value) return;
  naturalWidth.value = imgEl.value.naturalWidth;
  if (imageMode.value !== 'fit' || zoom.value !== 1) return;
  const w = imgEl.value.getBoundingClientRect().width;
  if (w > 0) fitWidth.value = w;
}

const imageStyle = computed(() => {
  if (imageMode.value === 'fit' && (zoom.value === 1 || !fitWidth.value)) return undefined;
  if (imageMode.value === 'original' && !naturalWidth.value) return undefined;
  const width = imageMode.value === 'width'
    ? `${zoom.value * 100}%`
    : `${Math.round((imageMode.value === 'original' ? naturalWidth.value : fitWidth.value) * zoom.value)}px`;
  return {
    width,
    height: 'auto',
    maxWidth: 'none',
    maxHeight: 'none',
  } as Record<string, string>;
});

function stepZoom(dir: 1 | -1): void {
  const cur = zoom.value;
  if (dir > 0) {
    zoom.value = ZOOM_STEPS.find((s) => s > cur + 1e-6) ?? ZOOM_STEPS[ZOOM_STEPS.length - 1];
  } else {
    const lower = ZOOM_STEPS.filter((s) => s < cur - 1e-6);
    zoom.value = lower.length ? lower[lower.length - 1] : ZOOM_STEPS[0];
  }
}

function resetZoom(): void {
  imageMode.value = 'fit';
  zoom.value = 1;
  void nextTick(measureFit);
}

const zoomLabel = computed(() => `${Math.round(zoom.value * 100)}%`);
const canZoomIn = computed(() => zoom.value < ZOOM_STEPS[ZOOM_STEPS.length - 1] - 1e-6);
const canZoomOut = computed(() => zoom.value > ZOOM_STEPS[0] + 1e-6);

/* --- Fullscreen ------------------------------------------------------ */
const isFullscreen = ref(false);

function onFullscreenChange(): void {
  isFullscreen.value = !!document.fullscreenElement;
}

function toggleFullscreen(): void {
  try {
    if (document.fullscreenElement) {
      void document.exitFullscreen?.();
    } else {
      void viewerEl.value?.requestFullscreen?.();
    }
  } catch {
    /* a browser that refuses fullscreen just leaves the overlay as it is */
  }
}

/**
 * The overlay has no backdrop ring to click — the card IS the viewport — so
 * the ground around the content takes that job. `.self` is what keeps it
 * honest: it only fires when the click landed on the ground itself, never on
 * an editor, an iframe or the image.
 */
function onGroundClick(): void {
  if (!showChrome.value) return;
  requestClose();
}

const loading = ref(false);
const fetchError = ref<string | null>(null);
/** An administrator's second line under `fetchError` (lib/errorWords). */
const fetchErrorDetail = ref<string | null>(null);

/**
 * A failure, said (lib/errorWords): the sentence for everybody, the raw words
 * as a second line only for a caller who can administer the instance.
 *
 * ⚠⚠ This modal used to print what it caught: "save failed: 500 {…}",
 * "404 Not Found", "Monaco mount fail: …" — a status code, a JSON body and a
 * library's message, to whoever was editing (QA, 2026-09-21).
 */
function said(err: unknown, fallbackKey: string) {
  return sayFailure(err, t(fallbackKey), { callerAdmin: props.canConfigure === true });
}
function showFetchError(f: { text: string; detail?: string }): void {
  fetchError.value = f.text;
  fetchErrorDetail.value = f.detail ?? null;
}

/* #494 - a picture, a PDF, a sound or a film under a sign-in the elements
   cannot carry: fetched here and shown from memory (lib/mediaSource). */
const mediaUrl = ref<string | null>(null);
const mediaError = ref<string | null>(null);
const mediaErrorDetail = ref<string | null>(null);
/** Bumped per file, so a late answer never lands on the next one. */
let mediaGen = 0;

const mediaFetched = computed(
  () =>
    props.open &&
    !!props.file &&
    mediaFetchWanted({
      fetchMedia: props.fetchMedia === true,
      kind: kind.value,
      url: src.value,
      size: props.file.size,
      inlinePdf: inlinePdfViewer(),
    }),
);
/** What the `<img>`, `<audio>`, video player and PDF `<object>` load. */
const mediaSrc = computed(() => (mediaFetched.value ? (mediaUrl.value ?? '') : src.value));

function dropMedia(): void {
  mediaGen++;
  if (mediaUrl.value) URL.revokeObjectURL(mediaUrl.value);
  mediaUrl.value = null;
  mediaError.value = null;
  mediaErrorDetail.value = null;
}

async function loadMedia(url: string): Promise<void> {
  dropMedia();
  const gen = mediaGen;
  try {
    const headers: Record<string, string> = {};
    if (props.authHeaders) Object.assign(headers, await props.authHeaders());
    // The viewer's headers are built for its JSON calls; a GET has no body.
    delete headers['Content-Type'];
    const res = await fetch(url, { headers, credentials: props.authCredentials || 'same-origin' });
    if (!res.ok) throw requestFailure(res.status, await res.text().catch(() => ''), props.locale);
    // A sign-in that lapsed in front of filex (a token proxy) is answered with
    // its login page, followed here to a 200: a page is never the file.
    if (/^text\/html\b/i.test(res.headers.get('content-type') || '')) {
      throw new Error(`the preview answered a page, not the file (${res.url || url})`);
    }
    const blob = await res.blob();
    if (gen !== mediaGen) return;
    const type = mediaBlobType(blob.type || res.headers.get('content-type'), props.file?.mime_type, ext(props.file));
    mediaUrl.value = URL.createObjectURL(type === blob.type ? blob : new Blob([blob], { type }));
  } catch (err) {
    if (gen !== mediaGen) return;
    const f = said(err, 'err.load_failed');
    mediaError.value = f.text;
    mediaErrorDetail.value = f.detail ?? null;
  }
}

/**
 * A picture, a sound or a PDF its element could not load. An `<img>` shows a
 * broken picture whatever the server said, so the address is asked once more
 * and a refusal is said in its place; a file the browser cannot decode is left
 * to the element, as before. (A film asks for itself: VideoPreview.)
 */
async function onMediaError(): Promise<void> {
  if (mediaFetched.value || !src.value) return;
  const gen = mediaGen;
  const probe = await probeSource(src.value, { credentials: props.authCredentials || 'same-origin' });
  if (gen !== mediaGen || probe.kind !== 'server') return;
  const f = said(requestFailure(probe.status, probe.body ?? '', props.locale), 'err.load_failed');
  mediaError.value = f.text;
  mediaErrorDetail.value = f.detail ?? null;
}

watch(
  () => [mediaFetched.value, src.value] as const,
  ([wanted, url]) => {
    if (wanted) void loadMedia(url);
    else dropMedia();
  },
  { immediate: true },
);
onBeforeUnmount(dropMedia);

const rawText = ref<string>('');
const MAX_TEXT_BYTES = 1_000_000;
const tooLarge = ref(false);

// Markdown split-edit state — drives the side-by-side textarea+preview
// layout inside the `kind === 'markdown'` template when openMode='edit'.
const mdDirty = ref(false);
const mdSaving = ref(false);
let mdReRenderTimer: ReturnType<typeof setTimeout> | undefined;
let mdAutosaveTimer: ReturnType<typeof setTimeout> | undefined;
function onMdInput() {
  mdDirty.value = true;
  draftTouched.value = true;
  if (mdReRenderTimer) clearTimeout(mdReRenderTimer);
  mdReRenderTimer = setTimeout(() => {
    renderMarkdown(rawText.value);
  }, 250);
  // Autosave 1.5s after last keystroke — the manual Save button + Ctrl+S
  // still work, and all three go through the one line (textQueue).
  if (mdAutosaveTimer) clearTimeout(mdAutosaveTimer);
  mdAutosaveTimer = setTimeout(() => {
    mdAutosaveTimer = undefined;
    void mdSave(false);
  }, 1500);
}
/** The split editor's Save and Ctrl+S. */
function saveMarkdown(): Promise<void> {
  return mdSave(true);
}
async function mdSave(manual: boolean): Promise<void> {
  const s = textSession;
  if (!props.saveTextEndpoint || !props.file) return;
  // A file whose text was never read is not saved over (codeSave).
  if (!s) {
    if (manual) showFetchError({ text: t('err.load_failed') });
    return;
  }
  if (mdAutosaveTimer) {
    clearTimeout(mdAutosaveTimer);
    mdAutosaveTimer = undefined;
  }
  // A file that changed elsewhere is not autosaved over; Save says "mine".
  if (!manual && s.conflict) return;
  await textQueue.push({ session: s, text: rawText.value, force: manual && s.conflict, which: 'md' });
}

/**
 * GitHub #190 - the document a text editor holds, from the read that filled
 * it to the moment the editor goes away (another file, closed, another mode).
 *
 * Every save names the session it is for and carries the text taken when it
 * was asked for. The bug this exists for: the autosave a keystroke started
 * was still counting down when the editor was closed, went off after
 * disposeMonaco() and read `monacoEditor ? getValue() : ''` - and saved an
 * empty file, which the server answered 200. A save now has no editor to
 * read later: leaving sends what the editor held, to the file it came from,
 * and cancels what was counting down.
 */
interface TextSession {
  /** Where its saves go: the file it was read from, or where a draft's Save
   *  moved it (afterSave). */
  path: string;
  /** The file as the server last named it (the read's X-Filex-Version, then
   *  each save's `expect`), sent back as the save's precondition. null: not
   *  known (an older server, a draft just moved) - saves go unconditioned. */
  version: string | null;
  /** The text the server holds as far as this session knows. A save of
   *  exactly that is not sent (the click after a Ctrl+S). */
  saved: string;
  /** The last save was refused: the file changed elsewhere since it was
   *  read (412). Autosave stops; the next Save replaces it. */
  conflict: boolean;
}
let textSession: TextSession | null = null;
/** The editor on screen says the file changed elsewhere (TextSession.conflict). */
const saveConflict = ref(false);

interface TextJob {
  session: TextSession;
  text: string;
  /** Save over a file that changed elsewhere (a Save after a conflict). */
  force: boolean;
  which: 'code' | 'md';
}

/** The one line every text save goes through (lib/textSaveQueue): one
 *  request at a time, the newest text of a document once. */
const textQueue = createSaveQueue<TextJob>(
  (j) => j.session,
  (j) => sendText(j),
  (waiting, next) => ({ ...next, force: waiting.force || next.force }),
);

/** The version a read or a save's answer names, as sent back; null if none. */
function versionSaid(v: unknown): string | null {
  return typeof v === 'string' && versionOf(v) ? v.trim() : null;
}

async function sendText(job: TextJob): Promise<void> {
  const s = job.session;
  const endpoint = props.saveTextEndpoint;
  if (!endpoint) return;
  // Whether this is still the editor on screen: a save of the one that was
  // left (leaveText) says nothing on the next one's bar.
  const here = () => s === textSession;
  const busy = job.which === 'md' ? mdSaving : saving;
  if (!job.force && !s.conflict && job.text === s.saved) {
    if (here()) settleSaved(job);
    return;
  }
  const marked = here();
  if (marked) {
    busy.value = true;
    if (job.which === 'code') {
      saveOk.value = false;
      saveError.value = null;
    } else {
      fetchError.value = null;
      fetchErrorDetail.value = null;
    }
  }
  try {
    const headers: Record<string, string> = { 'Content-Type': 'application/json' };
    if (props.authHeaders) Object.assign(headers, await props.authHeaders());
    const body: Record<string, unknown> = { path: s.path, content: job.text };
    if (s.version && !job.force) body.expect = s.version;
    const res = await fetch(endpoint, {
      method: 'POST',
      headers,
      credentials: props.authCredentials || 'same-origin',
      // ⚠ The adapter-qualified path. It was sent stripped since v0.1, and
      // save-text then resolved the bare path against the FIRST storage — an
      // edit to a file on any other storage was written to the first one
      // (found with drafts, issue #71, which live on every storage).
      body: JSON.stringify(body),
    });
    const raw = await res.text().catch(() => '');
    if (res.status === 412 && body.expect) s.conflict = true;
    if (!res.ok) throw requestFailure(res.status, raw, props.locale);
    let answer: { expect?: unknown } | null = null;
    try {
      answer = JSON.parse(raw);
    } catch {
      answer = null;
    }
    s.version = versionSaid(answer?.expect);
    if (!s.version) shownVersion = null; // asked for again (checkShown)
    s.saved = job.text;
    s.conflict = false;
    noteSaved(s.path, utf8Size(job.text));
    if (here()) settleSaved(job);
  } catch (err) {
    if (here()) {
      saveConflict.value = s.conflict;
      const f: { text: string; detail?: string } = s.conflict ? { text: t('viewer.save_conflict') } : said(err, 'err.save_failed');
      if (job.which === 'code') saveError.value = f.detail ? `${f.text}\n${f.detail}` : f.text;
      else showFetchError(f);
    } else {
      // The editor it came from is gone: say it where the person is.
      emit('toast', t('viewer.save_lost', { name: s.path.slice(s.path.lastIndexOf('/') + 1) }));
    }
  } finally {
    if (marked) busy.value = false;
  }
}

/** A save of `job` landed (or had nothing to write): the editor is clean if
 *  it still holds that text. */
function settleSaved(job: TextJob): void {
  saveConflict.value = false;
  if (job.which === 'md') {
    if (rawText.value === job.text) mdDirty.value = false;
    return;
  }
  if (!monacoEditor || monacoEditor.getValue() === job.text) codeDirty.value = false;
  saveError.value = null;
  saveOk.value = true;
  setTimeout(() => {
    saveOk.value = false;
  }, 2500);
}

/** Nothing counts down towards a save any more. */
function clearTextTimers(): void {
  if (mdAutosaveTimer) {
    clearTimeout(mdAutosaveTimer);
    mdAutosaveTimer = undefined;
  }
  if (codeAutosaveTimer) {
    clearTimeout(codeAutosaveTimer);
    codeAutosaveTimer = undefined;
  }
}

/**
 * The editor is going away. What it holds that is not saved yet is lined up
 * now, taken from it here, for the file it came from - before the next file's
 * path, or an empty editor, can stand in for either (#190).
 */
function leaveText(): void {
  clearTextTimers();
  const s = textSession;
  textSession = null;
  saveConflict.value = false;
  let text: string | null = null;
  let which: TextJob['which'] = 'code';
  if (codeDirty.value && monacoEditor) text = monacoEditor.getValue();
  else if (mdDirty.value) {
    text = rawText.value;
    which = 'md';
  }
  codeDirty.value = false;
  mdDirty.value = false;
  if (s && text !== null && props.saveTextEndpoint) {
    void textQueue.push({ session: s, text, force: false, which });
  }
}

/** The editor's text is thrown away (a draft discarded): nothing is saved. */
function dropText(): void {
  clearTextTimers();
  textSession = null;
  saveConflict.value = false;
  codeDirty.value = false;
  mdDirty.value = false;
}

/** Each read of a text file; an answer for an older one is not shown. */
let textGen = 0;

async function fetchText(url: string): Promise<void> {
  const gen = ++textGen;
  // The file this read is of (livePath now: a draft's own path, before any
  // Save moves it).
  const path = livePath.value;
  loading.value = true;
  fetchError.value = null;
  fetchErrorDetail.value = null;
  rawText.value = '';
  tooLarge.value = false;
  try {
    const headers: Record<string, string> = {};
    if (props.authHeaders) Object.assign(headers, await props.authHeaders());
    const res = await fetch(url, {
      credentials: props.authCredentials || 'same-origin',
      headers,
      // ⚠ #190: never the browser's copy. The preview is answered `private,
      // max-age=60`, right for a picture and wrong for the text an editor
      // will save back: a file closed and opened again within the minute
      // showed the text from before its saves, and the next save wrote that
      // older text over them. (A draft was answered no-store for the same
      // reason, #71; every file is now read this way.)
      cache: 'no-store',
    });
    if (gen !== textGen) return;
    if (!res.ok) {
      throw requestFailure(res.status, await res.text().catch(() => ''), props.locale);
    }
    const len = Number(res.headers.get('content-length') || '0');
    if (len > MAX_TEXT_BYTES) {
      tooLarge.value = true;
      return;
    }
    const text = await res.text();
    if (gen !== textGen) return;
    if (text.length > MAX_TEXT_BYTES) {
      tooLarge.value = true;
      rawText.value = text.slice(0, MAX_TEXT_BYTES);
    } else {
      rawText.value = text;
      textSession = { path, version: versionSaid(res.headers.get(VERSION_HEADER)), saved: text, conflict: false };
    }
  } catch (err) {
    if (gen !== textGen) return;
    showFetchError(said(err, 'err.load_failed'));
  } finally {
    if (gen === textGen) loading.value = false;
  }
}

// --- Markdown rendering (lazy markdown-it) ---
//
// Beyond the base markdown render we walk the resulting DOM for two
// enrichments:
//   - ```mermaid``` fences → swap the `<pre>` for a rendered SVG via
//     the `mermaid` peer (when installed).
//   - ```math``` / `$$ … $$` blocks → render with `katex` (peer).
// Both enrichments degrade gracefully when the peer isn't available
// (the original `<pre>` stays in place).

const markdownHtml = ref<string>('');
const markdownEl = ref<HTMLDivElement | null>(null);
/**
 * Pictures from other servers in the file (lib/sanitizeHtml, RemoteImages):
 * held behind a placeholder until the person asks, or turned on in their
 * settings. One gate per opening, shared with the viewers drawn inside this
 * preview (a notebook), so the question is asked once, by this dialog.
 */
const remoteImages = useRemoteImages(() => props.locale);
provideRemoteImages(remoteImages);
remoteImages.watchRoot(markdownEl);
/**
 * The renderer could not be loaded at all.
 *
 * ⚠ Tracked separately from "nothing to render". In view mode a missing
 * renderer falls through to the raw source, which is honest; in the split
 * editor the preview pane simply stayed BLANK — a white half-window with no
 * explanation, measured in the desktop app on 2026-08-10.
 */
const markdownUnavailable = ref(false);

async function renderMarkdown(text: string): Promise<void> {
  try {
    // Inline HTML renders (the GitHub / GitLab contract: operators expect
    // `<img>`, tables, `<details>`, etc. to work), and the output goes through
    // the one preview sanitizer before it reaches v-html: lib/markdownHtml.ts,
    // the pipeline the update review's release notes use too.
    const html = await markdownToSafeHtml(text, 'document', { remoteImages: remoteImages.policy() });
    if (html === null) {
      markdownHtml.value = '';
      markdownUnavailable.value = true;
      return;
    }
    markdownUnavailable.value = false;
    markdownHtml.value = html;
    // Wait for Vue to flush the v-html into the DOM before walking it.
    await new Promise<void>((r) => setTimeout(r, 0));
    await enrichMarkdown();
  } catch (err) {
    markdownHtml.value = '';
    showFetchError(said(err, 'err.load_failed'));
  }
}

async function enrichMarkdown(): Promise<void> {
  if (!markdownEl.value) return;
  const root = markdownEl.value;
  const blocks = Array.from(root.querySelectorAll('pre > code')) as HTMLElement[];
  if (blocks.length === 0) return;

  let mermaid: any = undefined;
  let katex: any = undefined;

  for (const block of blocks) {
    const cls = block.className || '';
    const isMermaid =
      /\blanguage-mermaid\b/.test(cls) || /\blanguage-mmd\b/.test(cls);
    const isMath =
      /\blanguage-math\b/.test(cls) ||
      /\blanguage-latex\b/.test(cls) ||
      /\blanguage-tex\b/.test(cls);

    if (isMermaid) {
      if (mermaid === undefined) {
        try {
          const m = await import(/* @vite-ignore */ 'mermaid');
          mermaid = m.default ?? m;
        } catch {
          mermaid = null;
        }
      }
      if (!mermaid) continue;
      try {
        // lib/mermaidRender: the one way a diagram is drawn, asking no other
        // server for anything; its pictures from elsewhere wait as the
        // Markdown's own do.
        const id = `filex-md-mermaid-${Math.random().toString(36).slice(2)}`;
        const svg = await renderMermaid(mermaid, id, block.textContent || '', remoteImages.policy());
        const wrap = document.createElement('div');
        wrap.className = 'fe-preview__md-mermaid';
        wrap.innerHTML = sanitizeHtml(svg, 'diagram', { remoteImages: remoteImages.policy() });
        block.parentElement?.replaceWith(wrap);
      } catch {
        /* leave fenced block */
      }
    } else if (isMath) {
      if (katex === undefined) {
        try {
          const m = await import(/* @vite-ignore */ 'katex');
          katex = m.default ?? m;
        } catch {
          katex = null;
        }
      }
      if (!katex) continue;
      try {
        const html = katex.renderToString(block.textContent || '', {
          displayMode: true,
          throwOnError: false,
        });
        const wrap = document.createElement('div');
        wrap.className = 'fe-preview__md-math';
        wrap.innerHTML = sanitizeHtml(html, 'math');
        block.parentElement?.replaceWith(wrap);
      } catch {
        /* leave fenced block */
      }
    }
  }
}

// --- Code highlight (highlight.js fallback) ---
//
// Used as the placeholder render until Monaco resolves, AND as the
// permanent renderer when Monaco isn't installed at all (peer missing).

const codeHtml = ref<string>('');

async function highlightCode(text: string, language: string): Promise<void> {
  try {
    const mod = (await ensureHighlight()) as any;
    if (!mod) {
      codeHtml.value = '';
      return;
    }
    const hljs = mod.default ?? mod;
    if (hljs.getLanguage(language)) {
      const result = hljs.highlight(text, { language, ignoreIllegals: true });
      codeHtml.value = sanitizeHtml(result.value, 'code');
    } else {
      const result = hljs.highlightAuto(text);
      codeHtml.value = sanitizeHtml(result.value, 'code');
    }
  } catch (err) {
    codeHtml.value = '';
    showFetchError(said(err, 'err.load_failed'));
  }
}

// --- Monaco editor (lazy) ---
//
// We attempt to instantiate Monaco when the modal opens for a code/text
// file. If the module isn't loaded yet, the highlight.js placeholder
// renders first, and the editor mounts in-place once Monaco resolves.
// Save endpoint required for editing — read-only Monaco still loads if
// the user just wants the IDE-grade syntax/colour view.

const monacoEl = ref<HTMLDivElement | null>(null);
let monacoEditor: any = null;
let codeAutosaveTimer: ReturnType<typeof setTimeout> | undefined;
const monacoReady = ref(false);
/** Monaco resolved to nothing — the peer is not in this build at all. */
const monacoUnavailable = ref(false);
const saving = ref(false);
const saveOk = ref(false);
const saveError = ref<string | null>(null);
/** Typed into the editor and not yet written (a draft's leave-page question). */
const codeDirty = ref(false);

function disposeMonaco(): void {
  if (monacoEditor) {
    try {
      monacoEditor.dispose();
    } catch {
      /* ignore */
    }
    monacoEditor = null;
  }
  monacoReady.value = false;
  saveOk.value = false;
  saveError.value = null;
}

/**
 * Map an extension to a Monaco language id. Anything not in the map
 * just becomes 'plaintext' — Monaco still gives line numbers + Ctrl+S.
 */
function monacoLanguageFor(extension: string): string {
  const map: Record<string, string> = {
    js: 'javascript', mjs: 'javascript', cjs: 'javascript',
    ts: 'typescript', tsx: 'typescript', jsx: 'javascript',
    json: 'json', jsonc: 'json',
    css: 'css', scss: 'scss', sass: 'scss', less: 'less',
    html: 'html', htm: 'html', vue: 'html', svelte: 'html',
    xml: 'xml', svg: 'xml',
    md: 'markdown', markdown: 'markdown',
    php: 'php', py: 'python',
    yml: 'yaml', yaml: 'yaml',
    go: 'go', rs: 'rust', sql: 'sql',
    cpp: 'cpp', c: 'c', h: 'cpp', hpp: 'cpp',
    sh: 'shell', bash: 'shell',
    dockerfile: 'dockerfile',
    toml: 'ini', ini: 'ini', conf: 'ini', cfg: 'ini',
  };
  return map[extension] ?? 'plaintext';
}

async function tryMountMonaco(text: string, extension: string): Promise<boolean> {
  const monaco = (await ensureMonaco()) as any;
  // ⚠ "Not installed" is not "still loading". Monaco is an optional peer that
  // most embeds do not ship, and the toolbar label was gated only on "not ready
  // yet" — so a bundle without it showed "Editor loading…" forever, over a
  // perfectly good read-only view. Measured in the desktop app once syntax
  // highlighting started working and that label finally had something to sit on.
  if (!monaco) monacoUnavailable.value = true;
  if (!monaco || !monacoEl.value) return false;
  try {
    disposeMonaco();
    const editable = !!props.saveTextEndpoint && modeNow.value !== 'view';
    // Honour the explicit theme prop when set; fall back to the OS
    // preference otherwise. Without this the Monaco editor stays on
    // vs-dark on OS-dark systems even when the host admin shell is
    // light, producing a jarring light-card + dark-code combo inside
    // the in-page preview modal.
    const dark = props.theme === 'dark'
      ? true
      : props.theme === 'light'
        ? false
        : window.matchMedia?.('(prefers-color-scheme: dark)').matches;
    monacoEditor = monaco.editor.create(
      monacoEl.value,
      monacoEditorOptions({ value: text, language: monacoLanguageFor(extension), readOnly: !editable, dark: !!dark }),
    );
    if (keptView) monacoEditor.restoreViewState?.(keptView);
    keptView = null;
    if (editable) {
      monacoEditor.addCommand(
        monaco.KeyMod.CtrlCmd | monaco.KeyCode.KeyS,
        () => void saveCode(),
      );
      // Autosave: 1.5s after the last keystroke we POST the buffer.
      // Ctrl+S still works for the impatient: it cancels the countdown and
      // saves now, and every save goes through the one line (textQueue) -
      // a burst of Ctrl+S, a click and an autosave sends the newest text
      // once, after whatever is already on its way (#190).
      monacoEditor.onDidChangeModelContent(() => {
        codeDirty.value = true;
        draftTouched.value = true;
        if (codeAutosaveTimer) clearTimeout(codeAutosaveTimer);
        codeAutosaveTimer = setTimeout(() => {
          codeAutosaveTimer = undefined;
          void codeSave(false);
        }, 1500);
      });
    }
    monacoReady.value = true;
    return true;
  } catch (err) {
    showFetchError(said(err, 'err.viewer_failed'));
    return false;
  }
}

/** The code editor's Save and Ctrl+S. */
function saveCode(): Promise<void> {
  return codeSave(true);
}
async function codeSave(manual: boolean): Promise<void> {
  if (!props.saveTextEndpoint || !props.file) return;
  if (modeNow.value === 'view') return;
  const s = textSession;
  // ⚠⚠ #190: no editor, no save. This read `monacoEditor ? getValue() : ''`,
  // and an autosave that went off after the editor was disposed saved an
  // empty file - answered 200, the person's text gone.
  if (!monacoEditor) return;
  // Nor over a file whose text was never read (the read failed): what is in
  // the editor is not the file, and saving it would replace the file.
  if (!s) {
    if (manual) saveError.value = t('err.load_failed');
    return;
  }
  if (codeAutosaveTimer) {
    clearTimeout(codeAutosaveTimer);
    codeAutosaveTimer = undefined;
  }
  // A file that changed elsewhere is not autosaved over; Save says "mine".
  if (!manual && s.conflict) return;
  await textQueue.push({ session: s, text: monacoEditor.getValue(), force: manual && s.conflict, which: 'code' });
}

// --- Orchestration: fetch + render when modal opens ---

/** Each orchestration; one that a newer one overtook stops where it is. */
let orchGen = 0;

/* === #630 - a text edited together (components/TextTogether) ===
 *
 * Every text the editor opens for editing goes through its session: alone or
 * with others, in an ordinary folder and in an encrypted one. A look (`view`)
 * joins one only while somebody is in it. What the session does not take - a
 * draft, a host without the address, an older server, a file over the limit
 * or not in UTF-8 - is read and edited here as before. */
const togetherOn = ref(false);
/** `fallback` said no for this opening. */
let togetherRefused = '';
const togetherMessage = ref('');
const togetherRef = ref<InstanceType<typeof TextTogether> | null>(null);
/** One opening, one session: the editor is not carried over to another. */
const togetherKey = ref(0);

async function mayBeTogether(k: string): Promise<boolean> {
  const f = props.file;
  const api = props.api;
  if (!f || !api?.textTogether || f.type === 'dir' || togetherRefused === f.path) return false;
  if (k !== 'markdown' && k !== 'code' && k !== 'text') return false;
  if ((f.size ?? 0) > MAX_TOGETHER_BYTES || draftKeyOf(f.path)) return false;
  // An encrypted file without its key here is ciphertext; a stored name that
  // is not the server's to read goes the same way.
  if (f.encrypted && f.encrypted !== 'folder') return false;
  if (!props.textE2e && (!props.saveTextEndpoint || f.encrypted)) return false;
  if (modeNow.value !== 'view') return !f.read_only && f.perm !== 'viewer' && f.perm !== 'none' ? true : somebodyIn(f.path);
  return somebodyIn(f.path);
}
async function somebodyIn(path: string): Promise<boolean> {
  try {
    const s = await props.api!.textTogether!.status(path);
    return s.active && s.app === 'filex-text';
  } catch {
    return false;
  }
}
async function loadOriginal(path: string): Promise<Blob> {
  const { blob, url } = await props.api!.fetchBlob(path, { fresh: true });
  URL.revokeObjectURL(url);
  return blob;
}
function onNotTogether(why: string, message: string): void {
  togetherRefused = props.file?.path ?? '';
  // Who has the file, or why an encrypted one is only shown. An older server,
  // or one without the relay, is nothing to tell a person.
  togetherMessage.value = why === 'coedit_locked' || props.textE2e ? message : '';
  const was = [kind.value, modeNow.value].join();
  if (why === 'coedit_locked' && props.file && modeNow.value !== 'view') {
    held.value = { path: props.file.path, free: false, mine: false, asked: '', shownTo: '' };
    void checkHeld();
  }
  // Shown instead of edited: the watch below starts it.
  if ([kind.value, modeNow.value].join() === was) void runOrchestration(props.open, src.value, kind.value);
}

/** Is the file still held? Once it is not, editing starts here: by itself for
 *  somebody who asked for it, else with a button - a person who is reading is
 *  not put into an editor. */
async function checkHeld(): Promise<void> {
  const h = heldHere.value;
  if (!h || h.free || !props.api?.fileLock) return;
  let lock: FileLockInfo | null;
  try {
    lock = await props.api.fileLock(h.path);
  } catch {
    return; // no answer: asked again in a while
  }
  if (heldHere.value?.path !== h.path || held.value?.free) return;
  const now = held.value!;
  if (lock) {
    held.value = { ...now, mine: lock.mine };
    if (lock.message) togetherMessage.value = lock.message;
    return;
  }
  if (now.asked) {
    editFreed();
    return;
  }
  held.value = { ...now, free: true };
  togetherMessage.value = t('locked.free');
}
function editFreed(): void {
  togetherRefused = '';
  togetherMessage.value = '';
  held.value = null;
}
/** How long an answer may take before it reads as nobody being there. */
const INVITE_ANSWER_MS = 10_000;
let inviteTimer: ReturnType<typeof setTimeout> | undefined;
onBeforeUnmount(() => clearTimeout(inviteTimer));
/** Who holds it is asked to edit it together; not oneself. */
const mayInvite = computed(() => !!props.invite && !!heldHere.value && !heldHere.value.free && !heldHere.value.mine);
async function askTogether(): Promise<void> {
  const h = heldHere.value;
  if (!h || !props.invite || h.asked === 'waiting') return;
  const now = (more: Pick<Held, 'asked'> & Partial<Held>) => {
    if (heldHere.value?.path === h.path && !heldHere.value.free) held.value = { ...heldHere.value, ...more };
  };
  const nobody = () => {
    if (heldHere.value?.asked === 'waiting') now({ asked: 'away' });
  };
  now({ asked: 'waiting' });
  clearTimeout(inviteTimer);
  inviteTimer = setTimeout(nobody, INVITE_ANSWER_MS);
  // An answer that comes later still counts: they may have been away.
  const sent = await props.invite((name) => now({ asked: 'shown', shownTo: name })).catch(() => false);
  if (!sent) nobody();
}
const askedText = computed(() => {
  switch (heldHere.value?.asked) {
    case 'waiting':
      return t('locked.asking');
    case 'away':
      return t('locked.away');
    case 'shown':
      return t('locked.shown', { name: heldHere.value.shownTo });
    default:
      return '';
  }
});
function onTogetherSaved(r: { path: string; size?: number }): void {
  if (props.file && typeof r.size === 'number') noteSaved(props.file.path, r.size);
}
const textUnsaved = ref(false);
function onTogetherUnsaved(yes: boolean): void {
  if (textUnsaved.value === yes) return;
  textUnsaved.value = yes;
  emit('text-unsaved', yes);
}
function onTogetherText(text: string): void {
  rawText.value = text;
  if (kind.value === 'markdown') void renderMarkdown(text);
}

async function runOrchestration(open: boolean, url: string, k: string): Promise<void> {
  // ⚠ First: what the editor holds goes to the file it came from, before
  // anything below empties it (#190).
  leaveText();
  const og = ++orchGen;
  // The same file's new version, in place (`takeShown`).
  const again = keepingPlace;
  keepingPlace = false;
  // Another opening: a picture allowed for the last file is asked about again.
  if (!again) {
    remoteImages.reset();
    keptView = null;
    shownVersion = null;
    changedNote.value = '';
  }
  rawText.value = '';
  markdownHtml.value = '';
  codeHtml.value = '';
  fetchError.value = null;
  fetchErrorDetail.value = null;
  officeError.value = null;
  officeDiagnosis.value = null;
  // A diagnosis still on its way belongs to the file that was open.
  officeGen++;
  viewerCmp.value = null;
  viewerLoadError.value = null;
  /* gorunum:v1-viewer — a new file starts at 100%. Carrying 400% over from
   * the previous photo means the next one opens mid-crop with no hint why. */
  if (!again) {
    zoom.value = 1;
    fitWidth.value = 0;
    naturalWidth.value = 0;
    imageMode.value = 'fit';
  }
  disposeOnlyOfficeEditor();
  disposeMonaco();
  togetherOn.value = false;
  if (!open || togetherRefused !== props.file?.path) {
    togetherRefused = '';
    togetherMessage.value = '';
    held.value = null;
  }
  if (!open) pdfGaveUpOn.value = '';
  if (!open || !url) return;
  // (Asked only where there is one: the other viewers start at once.)
  if (props.api?.textTogether && (await mayBeTogether(k))) {
    if (og !== orchGen) return;
    togetherKey.value++;
    togetherOn.value = true;
    return;
  }
  if (og !== orchGen) return;
  if (k === 'viewer') {
    await loadViewerFor(ext(props.file));
    return;
  }
  if (k === 'markdown' || k === 'code' || k === 'text') {
    await fetchText(url);
    if (og !== orchGen || tooLarge.value) return;
    if (k === 'markdown') {
      await renderMarkdown(rawText.value);
      return;
    }
    // For code/text — try Monaco first when the cached module is
    // already in memory. If not, render the highlight.js placeholder
    // immediately, then attempt to upgrade to Monaco when the import
    // settles.
    const lang = CODE_LANGS[ext(props.file)] || '';
    const monacoCached = getMonaco();
    if (monacoCached) {
      await new Promise<void>((r) => setTimeout(r, 0));
      if (og !== orchGen) return;
      const ok = await tryMountMonaco(rawText.value, ext(props.file));
      if (!ok) await highlightCode(rawText.value, lang);
    } else {
      // Render highlight.js immediately for read-only colour. Then
      // kick off the Monaco load and swap it in once ready.
      if (k === 'code') await highlightCode(rawText.value, lang);
      ensureMonaco().then(async (m) => {
        // ⚠ Record the "never coming" case here too. This branch returns early
        // without ever reaching tryMountMonaco, so a build with no Monaco left
        // the toolbar saying "Editor loading…" indefinitely.
        if (!m) { monacoUnavailable.value = true; return; }
        if (!props.open || og !== orchGen) return;
        // Wait one tick so the placeholder DOM exists before swapping.
        await new Promise<void>((r) => setTimeout(r, 0));
        if (og !== orchGen) return;
        await tryMountMonaco(rawText.value, ext(props.file));
      });
    }
  } else if (k === 'office') {
    await new Promise<void>((r) => setTimeout(r, 0));
    await mountOnlyOfficeEditor();
  }
}

watch(
  () => [props.open, src.value, kind.value, modeNow.value] as const,
  ([open, url, k]) => {
    void runOrchestration(open, url, k);
  },
);

// Hand-fire on mount so the standalone Editor.vue route (which mounts
// us with `open` already true) actually runs the orchestration. The
// watcher itself is non-immediate because `immediate: true` would fire
// before the rest of <script setup> finishes, hitting the TDZ on
// `officeEditor`/Monaco state below. Doing this in onMounted+nextTick
// guarantees every `let`/`function` in the file has been hoisted.
onMounted(() => {
  document.addEventListener('fullscreenchange', onFullscreenChange);
  void nextTick(() => {
    if (!props.open) return;
    void runOrchestration(props.open, src.value, kind.value);
  });
});

const codeLanguage = computed(() => CODE_LANGS[ext(props.file)] || 'plaintext');
// The toolbar badge names what the file IS. highlight.js has no mermaid
// grammar, so Mermaid's source is highlighted as plain text, but its badge
// said "PLAINTEXT" over a diagram's source (#216's Edit, 0.56 shots).
const CODE_LANG_LABELS: Record<string, string> = { mmd: 'mermaid', mermaid: 'mermaid' };
const codeLanguageLabel = computed(() => CODE_LANG_LABELS[ext(props.file)] || codeLanguage.value);

// --- OnlyOffice DocEditor (real, JWT-signed) ---

const officeEl = ref<HTMLDivElement | null>(null);
const officeError = ref<string | null>(null);
/**
 * After "Download failed" (-4): which of its two failures it was, as filex saw
 * it - the document server downloaded the file and the browser could not load
 * the converted copy, it never asked, or filex refused it (lib/officeDiagnosis,
 * issue #80). Shown under the document server's own sentence.
 */
const officeDiagnosis = ref<string | null>(null);
/** Bumped per opened file, so a late diagnosis never lands on the next one. */
let officeGen = 0;
let officeEditor: any = null;

/** Ask filex what it saw of the document server's download of this file. */
async function diagnoseOfficeDownload(gen: number): Promise<void> {
  const file = props.file;
  const endpoint = officeDiagnoseEndpoint(props.onlyOfficeConfigEndpoint);
  if (!file || !endpoint) return;
  const headers: Record<string, string> = {};
  try {
    if (props.authHeaders) Object.assign(headers, await props.authHeaders());
  } catch {
    return;
  }
  const d = await fetchOfficeDiagnosis(endpoint, livePath.value || file.path, {
    headers,
    credentials: props.authCredentials || 'same-origin',
  });
  if (gen !== officeGen) return;
  officeDiagnosis.value = officeDiagnosisText(d, t);
}

/** "No document server here", in the sentence this person can act on. */
function officeUnconfigured(): string {
  return t(props.canConfigure ? 'viewer.office_unconfigured_admin' : 'viewer.office_unconfigured');
}

/**
 * ⚠⚠ Every failure below becomes a SENTENCE, never the HTTP layer. This
 * function used to throw `Config fetch ${status}: ${body}` and put it on
 * screen, which is how a person clicking "Open" on a .docx read
 * `Config fetch 503: {"error":"onlyoffice not configured"}` (owner,
 * 2026-09-21: "böyle hata vermek yerine … düzgün hata mesajı vermemiz
 * lazım"). The status still reaches the console for whoever is debugging it.
 */
async function officeConfigError(res: Response): Promise<string> {
  let body = '';
  try {
    body = await res.text();
  } catch {
    /* nothing to read */
  }
  console.warn('[filex] ONLYOFFICE config request failed', res.status, body.slice(0, 200));
  if (res.status === 503 && /not configured/i.test(body)) return officeUnconfigured();
  if (res.status === 403) return t('viewer.office_forbidden');
  // The server's own sentence says why it was this file (lib/errorWords).
  const failure = requestFailure(res.status, body, props.locale);
  if (failure.server) return failure.message;
  return t('viewer.office_failed');
}

async function mountOnlyOfficeEditor(): Promise<void> {
  officeError.value = null;
  officeDiagnosis.value = null;
  const gen = officeGen;
  // A new editor has no edits of its own (#184).
  setOfficeEdited(false);
  officeKey = null;
  officeToken = null;
  if (!props.file || kind.value !== 'office') return;
  /* ⚠ BOTH halves. The standalone /files/edit route always handed over the
   * config ENDPOINT and left the base null when the capabilities probe said
   * the service was off — so this check, reading the endpoint alone, let the
   * request go out and put the server's 503 on screen. No base means no
   * document server, whatever else is configured. */
  if (!props.onlyOfficeConfigEndpoint || !props.onlyOfficeBase) {
    // Set up or not, it never gets an encrypted document: setting it up is
    // no way to open this one.
    officeError.value = rowIsEncrypted(props.file) ? t('viewer.office_encrypted') : officeUnconfigured();
    return;
  }
  if (!officeEl.value) return;

  try {
    const headers: Record<string, string> = {
      'Content-Type': 'application/json',
      // ⚠ The language on SCREEN (useFileApi rawRequest says why the
      // browser's own is not it). The server chooses the editor's language
      // with it, after the administrator's fixed one (backend
      // onlyoffice/lang.go, GitHub Discussion #93): ONLYOFFICE was English
      // whatever this screen spoke.
      'Accept-Language': localeTag(resolveLocale(props.locale)),
    };
    if (props.authHeaders) Object.assign(headers, await props.authHeaders());
    const res = await fetch(props.onlyOfficeConfigEndpoint, {
      method: 'POST',
      headers,
      credentials: props.authCredentials || 'same-origin',
      body: JSON.stringify({
        // Send the FULL adapter-qualified path. The backend resolves
        // `<adapter>://<rel>` against ListEnabledStorages; passing the
        // bare relative path falls back to storages[0] which 404s for
        // anything sitting on a non-primary storage (e.g. s3-test).
        // ⚠ The LIVE path: after a draft's Save, or after an outside change
        // the desktop app put on a new working copy (#184), the document is
        // there and no longer where the viewer was opened.
        path: livePath.value || props.file.path,
        mode: modeNow.value || 'edit',
      }),
    });
    if (!res.ok) {
      officeError.value = await officeConfigError(res);
      return;
    }
    const { config, documentServerUrl, frame } = (await res.json()) as {
      config: any;
      documentServerUrl: string;
      /** Task #92: the editor's frame on another origin, when the server
       *  has one (FILEX_ONLYOFFICE_FRAME_ORIGIN, else FILEX_APP_UI_ORIGIN). */
      frame?: string;
    };

    // Task #92: the server named a frame on another origin - api.js runs
    // there, never in this page. Every host (the explorer, the editor tab,
    // the desktop's document windows, the embeds) takes this one path.
    if (frame) {
      if (gen === officeGen) mountOfficeFrame(frame, config, gen);
      return;
    }
    warnEditorInPage();

    await loadOnlyOfficeScript(documentServerUrl);
    // Another opening started while this one waited (an outside change came
    // in twice): the newer one mounts, not this.
    if (gen !== officeGen) return;
    disposeOnlyOfficeEditor();

    const mountId = OFFICE_MOUNT_ID;
    officeEl.value.id = mountId;
    // ⚠ After a reload in place (#184) the element this component rendered
    // is no longer in the page: api.js replaced it with its frame, and
    // destroyEditor() put a placeholder of its own there, with the same id.
    // That placeholder is where the next editor goes, and its parent is the
    // host the dead-editor cleanup looks in.
    officeHostEl = (document.getElementById(mountId) ?? officeEl.value).parentElement;
    officeKey = typeof config?.document?.key === 'string' ? config.document.key : null;
    officeToken = typeof config?.token === 'string' ? config.token : null;

    config.events = {
      onError: (err: any) => onOfficeEvent('onError', err, gen),
      onWarning: (err: any) => onOfficeEvent('onWarning', err, gen),
      // Drafts: the document server keeps the edits until the session ends
      // and then saves them into the draft itself; this only tells the page
      // there ARE edits (the leave-page question).
      //
      // #184: the same event says this editor holds an edit, for the
      // outside-change rule. ⚠ Sticky: `data: false` means the edits reached
      // the DOCUMENT SERVER, not the file (lib/outsideChange outsideAction).
      onDocumentStateChange: (ev: any) => onOfficeEdited(!!ev?.data, gen),
    };

    const W = window as any;
    if (!W.DocsAPI || !W.DocsAPI.DocEditor) {
      throw new Error('DocsAPI not available after script load');
    }
    officeEditor = new W.DocsAPI.DocEditor(mountId, config);
    // #184: from here on a change to the document outside this editor is
    // heard (the server's realtime feed; the desktop app's own working
    // copies excepted - it watches the person's file itself).
    docWatch.watch(props.open && props.api?.wsTicket ? livePath.value : null);
  } catch (err) {
    /* The document server's script did not load, or did not define its API:
       the server is configured but not answering. The detail is for the
       console, the sentence for the person. */
    console.warn('[filex] ONLYOFFICE did not start', err);
    officeError.value = t(props.canConfigure ? 'viewer.office_unreachable_admin' : 'viewer.office_unreachable');
  }
}

/* ⚠⚠ The screen is never split. A trouble the editor cannot go on from
   (lib/officeDiagnosis officeEventEndsTheEditor) closes the editor BEFORE the
   fallback is drawn: api.js put its iframe where the mount was, so the
   fallback replacing the mount left the dead editor, its own "Download
   failed" dialog and all, standing beside it (measured against ONLYOFFICE
   Docs 9.4 in the 0.50 final run). Anything else is the document server's to
   show, in its own closable dialog, over an editor that goes on - no
   fallback. The same for an editor in its own frame (task #92), whose events
   arrive over the frame's port. */
function onOfficeEvent(channel: OfficeEventChannel, err: any, gen: number): void {
  if (!officeEventEndsTheEditor(channel)) {
    console.info('[filex] ONLYOFFICE warning', officeErrorCode(err), formatOnlyOfficeError(err));
    return;
  }
  closeDeadOfficeEditor();
  officeError.value = formatOnlyOfficeError(err);
  // "Download failed" is two failures in one sentence; filex knows which
  // (issue #80). The code, not the localised description, says it is that one.
  if (officeErrorCode(err) === OFFICE_DOWNLOAD_ERROR) void diagnoseOfficeDownload(gen);
}

/** ONLYOFFICE's onDocumentStateChange, in the page or from the frame. */
function onOfficeEdited(dirty: boolean, gen: number): void {
  if (!dirty || gen !== officeGen) return;
  draftTouched.value = true;
  setOfficeEdited(true);
}

/* === Task #92: the editor in a frame of its own ===========================
 *
 * The server named a page on another origin (the document server's own,
 * FILEX_ONLYOFFICE_FRAME_ORIGIN, or the interface origin); the
 * frame goes INSIDE the mount (api.js, which used to replace the mount, now
 * runs in the frame), and the config goes to it as the server signed it
 * (lib/officeFrame has the protocol and its checks). Everything else is the
 * same as in the page: the events say "edited" and "the editor cannot go on",
 * a reload (#184) is this frame taken away and a new one on a new config,
 * and saving is the document server's, server to server.
 */
let officeFrameEl: HTMLIFrameElement | null = null;
let officeFrameLink: OfficeFrameLink | null = null;

function mountOfficeFrame(address: string, config: unknown, gen: number): void {
  const origin = frameOriginOf(address);
  const host = officeEl.value;
  if (!origin || !host) {
    console.warn('[filex] ONLYOFFICE frame address is not an http(s) address', address);
    officeError.value = t(props.canConfigure ? 'viewer.office_unreachable_admin' : 'viewer.office_unreachable');
    return;
  }
  disposeOnlyOfficeEditor();
  const key = (config as { document?: { key?: unknown } } | null)?.document?.key;
  officeKey = typeof key === 'string' ? key : null;
  const token = (config as { token?: unknown } | null)?.token;
  officeToken = typeof token === 'string' ? token : null;
  const session = newFrameSession();
  const el = buildOfficeFrame(address, session, props.file?.basename || 'ONLYOFFICE');
  const link = linkOfficeFrame({
    frame: () => el,
    origin,
    session,
    config,
    onEvent: (e) => onFrameEvent(e, gen, el),
    onSilent: () => {
      if (gen !== officeGen || officeFrameEl !== el) return;
      // The page on the interface origin never answered: that host does not
      // reach this filex (DNS, the proxy, TLS), or it served something else.
      console.warn('[filex] the ONLYOFFICE frame did not answer', origin);
      closeDeadOfficeEditor();
      officeError.value = props.canConfigure
        ? t('viewer.office_frame_unreachable_admin', { origin, env: frameSetting(address) })
        : t('viewer.office_unreachable');
    },
  });
  el.addEventListener('load', () => link.frameLoaded());
  officeFrameEl = el;
  officeFrameLink = link;
  host.appendChild(el);
  // #184: from here on a change to the document outside this editor is heard.
  docWatch.watch(props.open && props.api?.wsTicket ? livePath.value : null);
}

function onFrameEvent(e: OfficeFrameEvent, gen: number, el: HTMLIFrameElement): void {
  if (gen !== officeGen || officeFrameEl !== el) return;
  switch (e.type) {
    case 'started':
    case 'ready':
      // For a person measuring it (and an end-to-end test): how far it got.
      el.dataset.state = e.type;
      return;
    case 'state':
      onOfficeEdited(e.dirty, gen);
      return;
    case 'error':
      // ONLYOFFICE's own event shape, so the one function reads both.
      onOfficeEvent(
        e.channel,
        { data: { errorCode: e.code ?? undefined, errorDescription: e.description || undefined } },
        gen,
      );
      return;
    case 'failed':
      // api.js did not load in the frame, or did not define its API: the
      // document server is configured but not answering.
      console.warn('[filex] ONLYOFFICE did not start in its frame', e.reason);
      closeDeadOfficeEditor();
      officeError.value = t(props.canConfigure ? 'viewer.office_unreachable_admin' : 'viewer.office_unreachable');
      return;
  }
}

function disposeOnlyOfficeEditor(): void {
  try {
    officeEditor?.destroyEditor?.();
  } catch {
    /* ignore */
  }
  officeEditor = null;
  officeFrameLink?.close();
  officeFrameLink = null;
  officeFrameEl?.remove();
  officeFrameEl = null;
}

/** Where api.js is told to put its editor (it REPLACES this element). */
const OFFICE_MOUNT_ID = 'fe-onlyoffice-mount';
/** The element the editor's frame went into (the mount's parent). */
let officeHostEl: HTMLElement | null = null;

/**
 * Close an editor the document server has given up on, and take away what it
 * leaves: destroyEditor() swaps the iframe for a fresh placeholder of its
 * own, which is not the element this component renders and would stand
 * beside the fallback.
 */
function closeDeadOfficeEditor(): void {
  disposeOnlyOfficeEditor();
  const left = typeof document === 'undefined' ? null : document.getElementById(OFFICE_MOUNT_ID);
  if (left && left !== officeEl.value) left.remove();
  // A destroyEditor that threw leaves the frame itself: it goes too, from
  // where this editor was put and nowhere else.
  for (const frame of Array.from(officeHostEl?.querySelectorAll('iframe[name^="frameEditor"]') ?? [])) frame.remove();
  officeHostEl = null;
}

/* === #184: the document changed OUTSIDE this editor =========================
 *
 * The host says so (`outsideChange`); this decides, on every surface alike
 * (lib/outsideChange): nothing of this editor's unsaved, the new version is
 * loaded in place and a note says so; otherwise the person is asked which
 * version stays (OutsideChangeModal). The answer goes back to the host
 * (`outside-resolved`), which writes nothing over anything until it has one.
 *
 * ⚠ The reload is destroyEditor() and a new editor on a fresh config, not
 * ONLYOFFICE's refreshFile(): that method is for the document server's own
 * onRequestRefreshFile (Docs 8.3+, a key already saved, or a reconnect) and
 * only with no unsaved changes - it is not an integrator's "reload now". A
 * fresh config carries a new key, because the file it names has changed (the
 * server's key covers its mtime and size; the desktop's new working copy is a
 * new file altogether).
 */

/** This editor holds an edit of its session's (sticky, see outsideAction). */
const officeEdited = ref(false);
/** The ONLYOFFICE `document.key` the editor on screen was opened with. */
let officeKey: string | null = null;
/** That editor configuration's signed `token`: sent with an answer, it shows
 *  the server this person was handed the editing session (0.54). */
let officeToken: string | null = null;
/** The change waiting for an answer, and whether its question is on screen
 *  (Escape puts it away; the line under the bar brings it back). */
const outsideAsk = ref<OutsideChange | null>(null);
const outsideAskOpen = ref(false);
/** What the last change came to, said for a moment under the bar. */
const outsideNote = ref<OutsideChoice | null>(null);
let outsideNoteTimer: ReturnType<typeof setTimeout> | undefined;
/** The highest change already handled: one change is handled once. */
let outsideSeen = 0;
/** Who noticed the change waiting for an answer (OutsideAnswer.origin). */
let outsideOrigin: 'host' | 'server' = 'host';
/** The viewer's own count of the changes it heard from the server. */
let serverSeq = 0;

/** POST /api/files/onlyoffice/session, next to the config endpoint. */
const sessionEndpoint = computed(() =>
  officeSessionEndpoint(officeDiagnoseEndpoint(props.onlyOfficeConfigEndpoint)),
);

/**
 * The document's folder on the realtime feed (composables/useDocumentWatch).
 * A frame naming the document is only "something happened to it": the
 * server says whether this editor's session is still on the current version,
 * because the editor's own save announces itself the same way.
 */
const docWatch = useDocumentWatch({
  ticket: async () => (props.api?.wsTicket ? props.api.wsTicket() : null),
  onMaybeChanged: () => {
    if (kind.value === 'office') void checkOutsideOnServer();
    else lookAgain();
  },
  every: { ms: 30_000, ask: () => lookAgain() },
});

/* === #630 - a file that is only shown follows its new versions ===
 *
 * A picture, a PDF, a text somebody reads: when the file changes, the new
 * version takes the place of the old, where the reader was. What is not saved
 * is never replaced: an editor for one person says that the file changed, and
 * its next save asks. Editors that keep their own document (ONLYOFFICE, an app,
 * a text edited together, a diagram, a PDF being annotated) are not touched. */

/** The version on screen, as the server names it ("<size>:<ms>"); null: not
 *  known yet, and the next answer is taken to be it. */
let shownVersion: string | null = null;
let checkingShown = false;
/** `runOrchestration` is loading a new version of the same file. */
let keepingPlace = false;
/** Where the reader was in the code editor. */
let keptView: unknown = null;
const changedNote = ref('');
let changedNoteTimer: ReturnType<typeof setTimeout> | undefined;
let followTimer: ReturnType<typeof setTimeout> | undefined;

/** Where the draft went when it was saved — it is a file there now. */
const draftSaved = ref<SavedDraft | null>(null);
/**
 * #184: where the desktop app put the version of the document the office
 * editor now shows, after an outside change it took in (a new working copy
 * each time). null: where it was opened.
 */
const outsidePath = ref<string | null>(null);
/** The path the file is at NOW: the draft's, where its Save put it, or the
 *  working copy an outside change moved the editor to (#184). */
const livePath = computed(() => draftSaved.value?.path ?? outsidePath.value ?? props.file?.path ?? '');

const follows = computed(() => {
  const f = props.file;
  if (!props.open || !f || !props.api?.fileRow || f.type === 'dir' || togetherOn.value) return false;
  if (kind.value === 'office' || kind.value === 'app' || draftKeyOf(f.path)) return false;
  // Opened with a password of its own, or a vault's: not the server's to say.
  if (f.fxe_name || f.vault_root) return false;
  if (kind.value !== 'viewer' || modeNow.value === 'view') return true;
  const e = ext(f);
  return !(e === 'drawio' || e === 'dio' || (e === 'pdf' && props.pdfSaveUrl));
});
watch(
  () => (follows.value ? livePath.value : ''),
  (path) => {
    clearTimeout(followTimer);
    if (!path) {
      if (kind.value !== 'office') docWatch.stop();
      return;
    }
    // Not for one that is only passed by with the arrows.
    followTimer = setTimeout(() => {
      docWatch.watch(path);
      void checkShown();
    }, 1500);
  },
  { immediate: true, flush: 'post' },
);
onBeforeUnmount(() => {
  clearTimeout(followTimer);
  clearTimeout(changedNoteTimer);
  docWatch.stop();
});

function sayChanged(text: string, stays = false): void {
  changedNote.value = text;
  clearTimeout(changedNoteTimer);
  if (!stays) changedNoteTimer = setTimeout(() => (changedNote.value = ''), 8000);
}

/** Is what is on screen still the file? `by`: somebody said they saved it. */
async function checkShown(by?: string): Promise<void> {
  if (!follows.value || checkingShown || textQueue.busy()) return;
  const path = livePath.value;
  const gen = orchGen;
  const known = () => textSession?.version ?? shownVersion;
  const before = known();
  checkingShown = true;
  let now: string;
  try {
    const row = (await props.api!.fileRow(path)).files?.[0];
    now = row ? `${row.size ?? 0}:${row.last_modified ?? 0}` : 'gone';
  } catch {
    return; // no answer: asked again in a while
  } finally {
    checkingShown = false;
  }
  if (gen !== orchGen || !follows.value || path !== livePath.value || textQueue.busy() || before !== known()) return;
  if (now === before || (before === null && !by && now !== 'gone')) {
    if (shownVersion === 'gone') changedNote.value = '';
    shownVersion = now;
    return;
  }
  if (now === 'gone') {
    if (shownVersion !== now) sayChanged(t('viewer.gone'), true);
    shownVersion = now;
    return;
  }
  if (codeDirty.value || mdDirty.value) {
    const s = textSession;
    if (!s || s.conflict) return;
    clearTextTimers();
    s.conflict = true;
    saveConflict.value = true;
    if (codeDirty.value) saveError.value = t('viewer.save_conflict');
    else showFetchError({ text: t('viewer.save_conflict') });
    return;
  }
  await takeShown(now, by);
}

async function takeShown(version: string, by?: string): Promise<void> {
  const path = livePath.value;
  const gen = orchGen;
  const back = keepPlace(viewerEl.value);
  const view = monacoEditor?.saveViewState?.() ?? null;
  if (props.refreshCopy) {
    const made = await props.refreshCopy(path).catch((err: unknown) => {
      // It does not open with this key: the same version is not read again.
      if (err instanceof E2eDecryptError) shownVersion = version;
      return false;
    });
    if (!made || gen !== orchGen || path !== livePath.value || codeDirty.value || mdDirty.value) return;
  }
  keptView = view;
  keepingPlace = true;
  shownVersion = version;
  archivePreviewCache.clear();
  const gaveUp = !!pdfGaveUpOn.value && pdfGaveUpOn.value === src.value;
  srcRev.value++;
  if (gaveUp) pdfGaveUpOn.value = src.value;
  sayChanged(by ? t('viewer.changed_by', { name: by }) : t('viewer.changed'));
  await nextTick();
  const mine = orchGen;
  await back(() => mine !== orchGen || !props.open);
}

/** The host heard that the file may have changed. */
function lookAgain(by?: string): void {
  void checkHeld();
  void checkShown(by);
}
/** A text session is open: it holds what was typed, and asks for a new folder
 *  password by itself. */
const inSession = () => togetherOn.value;
defineExpose({ lookAgain, inSession });

async function checkOutsideOnServer(): Promise<void> {
  const key = officeKey;
  const path = livePath.value;
  const endpoint = sessionEndpoint.value;
  if (!key || !path || !endpoint || !props.open || kind.value !== 'office') return;
  const state = await officeSession(authedFetch, endpoint, { path, key, action: 'state' });
  // Another editor on screen by now (a reload, another file): not its news.
  if (!state?.stale || key !== officeKey) return;
  // The same version heard twice is one question.
  if (outsideAsk.value && outsideOrigin === 'server') return;
  takeChange({ seq: ++serverSeq }, 'server');
}

/** The person's answer to a change the viewer heard itself: the server keeps
 *  or drops the session's save accordingly ('both' is its default). */
function tellServer(choice: OutsideChoice, key: string | null, path: string): void {
  const endpoint = sessionEndpoint.value;
  if (!endpoint || !key || (choice !== 'mine' && choice !== 'theirs')) return;
  const token = key === officeKey && officeToken ? officeToken : undefined;
  void officeSession(authedFetch, endpoint, { path, key, action: choice, token });
}

function setOfficeEdited(v: boolean): void {
  if (officeEdited.value === v) return;
  officeEdited.value = v;
  emit('office-edited', v);
}

const outsideName = computed(() =>
  props.file ? outsideDocumentName(livePath.value || props.file.path, props.file.basename) : '',
);

const outsideNoteText = computed(() => {
  switch (outsideNote.value) {
    case 'reloaded':
      return t('outside.note.reloaded');
    case 'theirs':
      return t('outside.note.theirs');
    case 'mine':
      return t('outside.note.mine');
    case 'both':
      return t('outside.note.both');
    default:
      return changedNote.value;
  }
});

function sayOutside(choice: OutsideChoice): void {
  outsideNote.value = choice;
  if (outsideNoteTimer) clearTimeout(outsideNoteTimer);
  outsideNoteTimer = setTimeout(() => {
    outsideNote.value = null;
  }, 8000);
}

/** The new version, in place: the editor on screen goes (its session's edits
 *  with it - the host keeps or drops those as the answer says) and a new one
 *  opens on the version the change names. */
async function takeOutside(c: OutsideChange, choice: 'reloaded' | 'theirs', origin: 'host' | 'server'): Promise<void> {
  const key = officeKey;
  const before = livePath.value;
  outsideAsk.value = null;
  outsideAskOpen.value = false;
  if (origin === 'server') tellServer(choice, key, before);
  if (c.path) outsidePath.value = c.path;
  officeGen++;
  // ⚠ disposeOnlyOfficeEditor, not closeDeadOfficeEditor: destroyEditor()
  // leaves api.js's own placeholder where the frame was, and that is where
  // the next editor goes. Taking it away would leave the new editor nowhere
  // to mount.
  disposeOnlyOfficeEditor();
  officeError.value = null;
  officeDiagnosis.value = null;
  emit('outside-resolved', { seq: c.seq, choice, path: livePath.value, key, origin });
  sayOutside(choice);
  await nextTick();
  if (!props.open || kind.value !== 'office') return;
  await mountOnlyOfficeEditor();
}

function onOutsideChoose(choice: Exclude<OutsideChoice, 'reloaded'>): void {
  const c = outsideAsk.value;
  if (!c) return;
  const origin = outsideOrigin;
  if (choice === 'theirs') {
    void takeOutside(c, 'theirs', origin);
    return;
  }
  outsideAsk.value = null;
  outsideAskOpen.value = false;
  if (origin === 'server') tellServer(choice, officeKey, livePath.value);
  sayOutside(choice);
  emit('outside-resolved', { seq: c.seq, choice, path: livePath.value, key: officeKey, origin });
}

/** One change, from either side: reloaded without a question when nothing of
 *  this editor's would be lost, else asked. */
function takeChange(c: OutsideChange, origin: 'host' | 'server'): void {
  // Only the office editor follows a change (the case #184 is about: the
  // text editors save on every pause, and an app's interface owns its
  // document). Anything else keeps what it shows.
  if (kind.value !== 'office') return;
  // A question still open is not answered by the next change: it is asked
  // again, about the newest version.
  if (!outsideAsk.value && outsideAction(officeEdited.value, c) === 'reload') {
    void takeOutside(c, 'reloaded', origin);
    return;
  }
  outsideAsk.value = c;
  outsideOrigin = origin;
  outsideAskOpen.value = true;
}

watch(
  () => props.outsideChange,
  (c) => {
    if (!c || !props.open || !props.file) return;
    if (!(c.seq > outsideSeen)) return;
    outsideSeen = c.seq;
    takeChange(c, 'host');
  },
);

watch(
  () => props.open,
  (open) => {
    if (!open) docWatch.stop();
  },
);

// Another file in view: what was asked about the last one is not about it.
watch(
  () => props.file?.path,
  () => {
    docWatch.stop();
    outsidePath.value = null;
    outsideAsk.value = null;
    outsideAskOpen.value = false;
    outsideNote.value = null;
  },
);

onBeforeUnmount(() => {
  document.removeEventListener('fullscreenchange', onFullscreenChange);
  disposeOnlyOfficeEditor();
  disposeMonaco();
  archivePreviewCache.clear();
});

/**
 * OnlyOffice fires onError with an event-like object:
 *   { type:'error', data:{ errorCode, errorDescription, ... } }
 * The legacy stringification produced "[object Object]" for objects
 * whose `data` was itself an object. Walk one level deeper so the
 * user sees the actual error description instead of a useless cast.
 */
function formatOnlyOfficeError(err: unknown): string {
  if (typeof err === 'string') return err;
  const e = err as { data?: unknown; message?: unknown; errorDescription?: unknown };
  if (e?.data && typeof e.data === 'object') {
    const d = e.data as { errorDescription?: unknown; errorCode?: unknown; message?: unknown };
    if (typeof d.errorDescription === 'string') return officeErrorText(d.errorDescription);
    if (typeof d.message === 'string') return d.message;
    if (d.errorCode !== undefined) return `OnlyOffice error ${d.errorCode}`;
  }
  if (typeof e?.data === 'string') return e.data;
  if (typeof e?.errorDescription === 'string') return officeErrorText(e.errorDescription);
  if (typeof e?.message === 'string') return e.message;
  try {
    return JSON.stringify(err);
  } catch {
    return 'OnlyOffice error';
  }
}

const ONLYOFFICE_SCRIPT_ID = 'fe-onlyoffice-api-js';
function loadOnlyOfficeScript(base: string): Promise<void> {
  return new Promise((resolve, reject) => {
    if ((window as any).DocsAPI?.DocEditor) {
      resolve();
      return;
    }
    const existing = document.getElementById(ONLYOFFICE_SCRIPT_ID) as HTMLScriptElement | null;
    if (existing) {
      existing.addEventListener('load', () => resolve());
      existing.addEventListener('error', () => reject(new Error('OnlyOffice api.js load failed')));
      return;
    }
    const script = document.createElement('script');
    script.id = ONLYOFFICE_SCRIPT_ID;
    // Same URL the admin page's browser probe attempts, from the same
    // helper — a probe that tested a different address than the editor loads
    // would be the old lie wearing a new badge.
    script.src = browserProbeURL('onlyoffice', base);
    script.async = true;
    script.onload = () => resolve();
    script.onerror = () => reject(new Error('OnlyOffice api.js load failed'));
    document.head.appendChild(script);
  });
}

/* === Drafts (issue #71) ===================================================
 *
 * A new document is a DRAFT until its first save: a real file in the
 * person's own drafts area, which this viewer opens and saves like any other
 * file (the text editor, draw.io, ONLYOFFICE). What a draft adds is here, and
 * nowhere in the editors themselves:
 *
 *   · the bar across the top — where it will be saved, and the Save that
 *     puts it there (the "name (2).ext?" question when that name is taken);
 *   · closing asks what should become of it — Save to disk, Keep in Drafts
 *     (the default), Discard (to the trash);
 *   · leaving the PAGE with edits in it asks the browser's own question, and
 *     whatever the text editors still hold is sent on the way out.
 *
 * ⚠ The draft is found by its PATH (`draftKeyOf`), not handed over by the
 * host: the explorer, the standalone editor tab and the desktop's document
 * windows all open a viewer on a path and nothing else, so the path is the
 * one thing they agree on.
 */

/** The request every draft call goes out on: this viewer's credentials. */
async function authedFetch(url: string, init: RequestInit = {}): Promise<Response> {
  const headers: Record<string, string> = { ...((init.headers as Record<string, string>) ?? {}) };
  if (props.authHeaders) Object.assign(headers, await props.authHeaders());
  return fetch(url, { ...init, headers, credentials: props.authCredentials || 'same-origin' });
}

const draftsApi = computed(() =>
  props.draftsEndpoint
    ? draftsClient(props.draftsEndpoint, { request: authedFetch, locale: props.locale })
    : null,
);
const draftKey = computed(() => (props.draftsEndpoint && props.file ? draftKeyOf(props.file.path) : ''));
const draft = ref<DraftDto | null>(null);
/** Edits were made to the draft in this editor (the leave-page question). */
const draftTouched = ref(false);
const draftActive = computed(() => !!draft.value && !draftSaved.value);
const draftFolder = computed(() => (draft.value ? draftFolderLabel(draft.value.target_dir) : ''));
const savedFolder = computed(() => (draftSaved.value ? draftFolderLabel(draftSaved.value.targetDir) : ''));
/** "Saved to …" stays on the bar for a moment after the Save. */
const draftSavedNote = ref(false);
let draftNoteTimer: ReturnType<typeof setTimeout> | undefined;
const draftBusy = ref(false);
const draftError = ref<string | null>(null);
const showDraftClose = ref(false);

/** Still a draft: opened on a draft's path and not saved yet. Share and the
 *  star are a file's, not a draft's - and after the Save it IS a file, at
 *  `livePath`, the same row (the Save moves it), so they come back (#85).
 *  ⚠ Not `draftKey`, which stays the opening path's answer after the Save. */
const onDraft = computed(() => !!draftKey.value && !draftSaved.value);
/** The file in view as a row: the host's, moved to where a draft's Save put it. */
const liveFile = computed<FileNode | null>(() => {
  const f = props.file;
  const saved = draftSaved.value;
  if (!f || !saved) return f;
  return { ...f, path: saved.path, basename: saved.name || f.basename };
});

function sayDraft(err: unknown): string {
  return said(err, 'err.save_failed').text;
}
const draftSave = useDraftSave(() => draftsApi.value, sayDraft);

watch(
  () => [props.open, draftKey.value] as const,
  async ([open, key]) => {
    draft.value = null;
    draftSaved.value = null;
    draftTouched.value = false;
    draftSavedNote.value = false;
    draftError.value = null;
    showDraftClose.value = false;
    if (!open || !key || !draftsApi.value) return;
    try {
      const d = await draftsApi.value.get(key);
      // Still the same draft on screen when the answer came back.
      if (draftKey.value === key && props.open) draft.value = d;
    } catch {
      // Not a draft of this person's (or a server without drafts): the file
      // is edited as the file it is, which is all anybody else could do.
      draft.value = null;
    }
  },
  { immediate: true },
);

/**
 * Write whatever the built-in editors still hold into the draft, and wait for
 * a save already on its way — before the draft is saved elsewhere or its tab
 * goes away. (ONLYOFFICE saves on its own once its session ends; draw.io
 * saves on every change.)
 */
async function flushEditors(): Promise<void> {
  clearTextTimers();
  const s = textSession;
  if (s && props.saveTextEndpoint) {
    if (mdDirty.value && kind.value === 'markdown') void textQueue.push({ session: s, text: rawText.value, force: false, which: 'md' });
    if (codeDirty.value && monacoEditor) void textQueue.push({ session: s, text: monacoEditor.getValue(), force: false, which: 'code' });
  }
  // Every save already on its way, and these, have landed.
  await textQueue.idle();
  // An app's interface keeps its document to itself until it saves: ask it
  // to save into the draft (it does not know it is one) before the draft is
  // saved where it belongs or kept.
  if (appDirty.value && appFrameRef.value) await appFrameRef.value.requestSave();
}

/** Every close goes through here: a draft asks first (DraftCloseModal); an
 *  app's interface with unsaved changes asks its own question (AppFrame). */
async function requestClose(): Promise<void> {
  if (draftActive.value) {
    draftError.value = null;
    showDraftClose.value = true;
    return;
  }
  if (kind.value === 'app' && appFrameRef.value && !(await appFrameRef.value.confirmClose())) return;
  if (togetherRef.value && !(await togetherRef.value.confirmClose())) return;
  emit('close');
}

function afterSave(saved: SavedDraft): void {
  draftSaved.value = saved;
  // The editor goes on with the document where the Save put it. Its version
  // is the old place's: a move can give it a new date, so the next save goes
  // unconditioned rather than refused (#190).
  if (textSession) {
    textSession.path = saved.path;
    textSession.version = null;
  }
  draftSavedNote.value = true;
  if (draftNoteTimer) clearTimeout(draftNoteTimer);
  draftNoteTimer = setTimeout(() => {
    draftSavedNote.value = false;
  }, 5000);
  emit('draft-saved', saved);
}

/** The bar's Save (and the close question's "Save to disk"). */
async function saveDraftToDisk(): Promise<boolean> {
  const d = draft.value;
  if (!d || draftBusy.value) return false;
  draftBusy.value = true;
  draftError.value = null;
  try {
    await flushEditors();
    const saved = await draftSave.save(d);
    if (!saved) return false;
    afterSave(saved);
    return true;
  } catch (err) {
    draftError.value = sayDraft(err);
    return false;
  } finally {
    draftBusy.value = false;
  }
}

async function onCloseSave(): Promise<void> {
  if (await saveDraftToDisk()) {
    showDraftClose.value = false;
    emit('close');
  }
}

async function onCloseKeep(): Promise<void> {
  draftBusy.value = true;
  try {
    await flushEditors();
  } finally {
    draftBusy.value = false;
  }
  showDraftClose.value = false;
  emit('close');
}

async function onCloseDiscard(): Promise<void> {
  const d = draft.value;
  const api = draftsApi.value;
  if (!d || !api || draftBusy.value) return;
  draftBusy.value = true;
  draftError.value = null;
  // Nothing more goes into a draft that is on its way to the trash, and a
  // save already on its way lands before it goes (not after, into the trash).
  clearTextTimers();
  try {
    await textQueue.idle();
    await api.discard(d.key);
    // What the editor held went with the draft: nothing is saved on the
    // way out (leaveText would write it back into the trashed draft).
    dropText();
    showDraftClose.value = false;
    draft.value = null;
    emit('draft-discarded');
    emit('close');
  } catch (err) {
    draftError.value = sayDraft(err);
  } finally {
    draftBusy.value = false;
  }
}

/**
 * The browser's own "leave this page?" — while a draft has edits in it that
 * were not saved where it belongs. (Its content is kept either way: the text
 * editors send what they hold on the way out, below, and the document server
 * saves its session when it ends.)
 */
function onBeforeUnload(e: BeforeUnloadEvent): void {
  if (!props.open) return;
  // An app's interface with unsaved changes asks too, draft or not: its
  // document is nowhere but in the frame.
  if (appDirty.value && kind.value === 'app') {
    e.preventDefault();
    e.returnValue = '';
    return;
  }
  // A text that is not in its file yet, with nobody left in it to save it.
  if (togetherRef.value?.asks()) {
    e.preventDefault();
    e.returnValue = '';
    return;
  }
  if (!draftActive.value) return;
  const edited = draftTouched.value || mdDirty.value || codeDirty.value || textQueue.busy() || appDirty.value;
  if (!edited) return;
  e.preventDefault();
  // Chrome and Edge still want the legacy field set to show the question.
  e.returnValue = '';
}

/** On the way out: what the text editors hold, sent with `keepalive` so the
 *  request outlives the page. */
function onPageHide(e?: PageTransitionEvent): void {
  // A page kept for the back button comes back as it was; its session goes on
  // or is joined again.
  if (!e?.persisted) togetherRef.value?.leaveNow();
  const s = textSession;
  if (!props.open || !props.saveTextEndpoint || !props.file || !s) return;
  let content: string | null = null;
  if (codeDirty.value && monacoEditor) content = monacoEditor.getValue();
  else if (mdDirty.value && kind.value === 'markdown') content = rawText.value;
  if (content === null) return;
  const endpoint = props.saveTextEndpoint;
  // With the precondition the editor holds (#190): a page left behind on a
  // file that changed since does not write its older text over it. Not while
  // a save of its own is still on its way: that one is about to change the
  // version, and this text is newer than the one it carries.
  const sure = s.version && !s.conflict && !textQueue.busy();
  const body = JSON.stringify({ path: s.path, content, ...(sure ? { expect: s.version } : {}) });
  const send = (h: Record<string, string>) => {
    try {
      void fetch(endpoint, {
        method: 'POST',
        keepalive: true,
        credentials: props.authCredentials || 'same-origin',
        headers: { 'Content-Type': 'application/json', ...h },
        body,
      });
    } catch {
      /* the page is going away; nothing is left to tell */
    }
  };
  // Awaited like every other call of it (a function token resolves
  // asynchronously); the send still happens in the microtask right after this
  // handler, while the page is still here to send it.
  void (async () => send(props.authHeaders ? await props.authHeaders() : {}))();
}

onMounted(() => {
  window.addEventListener('beforeunload', onBeforeUnload);
  window.addEventListener('pagehide', onPageHide);
});
onBeforeUnmount(() => {
  // The host took the viewer away with the editor in it: what it holds goes
  // to its file, as on any other way out (#190).
  leaveText();
  window.removeEventListener('beforeunload', onBeforeUnload);
  window.removeEventListener('pagehide', onPageHide);
  if (draftNoteTimer) clearTimeout(draftNoteTimer);
  if (outsideNoteTimer) clearTimeout(outsideNoteTimer);
  docWatch.stop();
});

</script>

<template>
  <Modal
    :open="open"
    size="xl"
    :title="file?.basename || ''"
    :chromeless="chromeless"
    :fullbleed="!chromeless"
    :theme="theme"
    @close="requestClose"
  >
    <!-- === gorunum:v1-viewer ===
         A full-bleed overlay, not a card: one bar across the top, a chevron on
         each screen edge, a floating zoom pill at the bottom. `chromeless`
         renders the viewer BARE (no bar, no chevrons, no pill) because the
         standalone /files/edit route's container is the browser tab itself. -->
    <div ref="viewerEl" class="fe-viewer" :class="{ 'fe-viewer--bare': chromeless }" @click="onViewerClick">
      <header v-if="showChrome && file" class="fe-viewer__bar">
        <div class="fe-viewer__ident">
          <span class="fe-viewer__tile" aria-hidden="true" v-html="tileHtml"></span>
          <span class="fe-viewer__idcol">
            <span
              class="fe-viewer__name"
              :class="{ 'fe-viewer__name--unsaved': textUnsaved }"
              :title="visibleName(file.path)"
              :aria-label="textUnsaved ? t('together.unsaved_name', { name: displayName }) : undefined"
            >{{ displayName }}</span>
            <span v-if="metaLine" class="fe-viewer__meta">{{ metaLine }}</span>
          </span>
        </div>

        <div class="fe-viewer__acts">
          <a
            :href="download"
            class="fe-viewer__act"
            :title="t('viewer.download')"
            :aria-label="t('viewer.download')"
          ><span class="fe-icon" aria-hidden="true" v-html="actionIconSvg('download')"></span></a>
          <button
            v-if="shareEnabled && !onDraft"
            type="button"
            class="fe-viewer__act"
            :title="t('viewer.share')"
            :aria-label="t('viewer.share')"
            data-testid="viewer-share"
            @click="liveFile && emit('share', liveFile)"
          ><span class="fe-icon" aria-hidden="true" v-html="actionIconSvg('access')"></span></button>
          <button
            v-if="shareEnabled && shareLinkEnabled && !onDraft"
            type="button"
            class="fe-viewer__act"
            :title="t('ctx.share_link')"
            :aria-label="t('ctx.share_link')"
            data-testid="viewer-share-link"
            @click="liveFile && emit('share-link', liveFile)"
          ><span class="fe-icon" aria-hidden="true" v-html="actionIconSvg('link')"></span></button>
          <!-- The listing's StarButton, not a copy of it: same component, same
               lib/star.ts request, same optimistic rollback. -->
          <StarButton
            v-if="starNodeId !== null && !onDraft"
            class="fe-viewer__act fe-viewer__act--star"
            :starred="file.starred === true"
            :node-id="starNodeId"
            :api-base="apiBase"
            :auth-headers="authHeaders"
            :auth-credentials="authCredentials"
            :locale="locale"
            compact
            @change="(v: boolean) => emit('starred', v)"
          />
          <button
            v-if="modeNow === 'view' && canEditKind && newTabEnabled !== false /* wiring:e2 */ && (!editNeeds || canConfigure)"
            type="button"
            class="fe-viewer__act"
            :disabled="!!editNeeds"
            :title="editTitle"
            :aria-label="editTitle"
            data-testid="viewer-edit"
            @click="openEditInNewTab"
          ><span class="fe-icon" aria-hidden="true" v-html="actionIconSvg('rename')"></span></button>
          <button
            v-if="newTabEnabled !== false /* wiring:e2 */"
            type="button"
            class="fe-viewer__act"
            :title="t('viewer.open_in_new_tab')"
            :aria-label="t('viewer.open_in_new_tab')"
            @click="openInNewTab"
          ><span class="fe-icon" aria-hidden="true" v-html="actionIconSvg('open-tab')"></span></button>
        </div>

        <div class="fe-viewer__tail">
          <button
            type="button"
            class="fe-viewer__act fe-viewer__close"
            :title="t('viewer.close')"
            :aria-label="t('viewer.close')"
            data-testid="viewer-close"
            @click="requestClose"
          ><span class="fe-icon" aria-hidden="true" v-html="actionIconSvg('close')"></span></button>
        </div>
      </header>

      <!-- Drafts (issue #71): the bar a draft's editor carries — what it is,
           where it will be saved, and the Save that puts it there. The same
           bar with or without the overlay's chrome: on the standalone tab
           (chromeless) it is the only bar, so it carries Close too. -->
      <div
        v-if="file && (draftActive || draftSavedNote)"
        class="fe-draftbar"
        :class="{ 'fe-draftbar--saved': !draftActive }"
        role="region"
        :aria-label="t('draft.badge')"
        data-testid="draft-bar"
      >
        <template v-if="draftActive && draft">
          <span class="fe-draftbar__pill">{{ t('draft.badge') }}</span>
          <span class="fe-draftbar__text">
            <bdi>{{ visibleName(draft.name) }}</bdi>
            <span class="fe-draftbar__target" data-testid="draft-bar-target">{{ t('draft.bar.target', { folder: draftFolder }) }}</span>
          </span>
          <span v-if="draftError" class="fe-draftbar__error" role="alert" data-testid="draft-bar-error">{{ draftError }}</span>
          <span class="fe-draftbar__gap" aria-hidden="true"></span>
          <button
            type="button"
            class="fe-btn fe-btn--primary fe-btn--sm"
            :disabled="draftBusy"
            :aria-busy="draftBusy ? 'true' : undefined"
            data-testid="draft-save"
            @click="saveDraftToDisk"
          >{{ t('draft.save') }}</button>
          <button
            v-if="chromeless"
            type="button"
            class="fe-btn fe-btn--sm"
            :disabled="draftBusy"
            data-testid="draft-close"
            @click="requestClose"
          >{{ t('viewer.close') }}</button>
        </template>
        <span v-else class="fe-draftbar__done" role="status" data-testid="draft-saved-note">
          <span class="fe-icon" aria-hidden="true" v-html="actionIconSvg('check')"></span>
          {{ t('draft.saved_to', { name: draftSaved?.name ?? '', folder: savedFolder }) }}
        </span>
      </div>
      <p v-if="file && csvOfficeNote" class="fe-officenote" role="note" data-testid="office-csv-note">
        {{ t('viewer.csv_office_note') }}
      </p>
      <!-- #184: the document changed outside the editor - a question put
           away and still open, or what the last change came to. -->
      <p
        v-if="file && outsideAsk && !outsideAskOpen"
        class="fe-officenote fe-officenote--outside"
        role="status"
        data-testid="outside-pending"
      >
        <span>{{ t('outside.pending') }}</span>
        <button type="button" class="fe-btn fe-btn--sm" data-testid="outside-choose" @click="outsideAskOpen = true">
          {{ t('outside.choose') }}
        </button>
      </p>
      <p v-else-if="file && togetherMessage" class="fe-officenote" role="status" :class="{ 'fe-officenote--outside': heldHere }" data-testid="together-refused">
        <span>{{ togetherMessage }}</span>
        <button v-if="heldHere?.free" type="button" class="fe-btn fe-btn--sm" data-testid="held-edit" @click="editFreed">
          {{ t('locked.start') }}
        </button>
        <span v-if="askedText && !heldHere?.free" data-testid="held-asked">{{ askedText }}</span>
        <button
          v-if="mayInvite && (!heldHere?.asked || heldHere.asked === 'away')"
          type="button"
          class="fe-btn fe-btn--sm"
          data-testid="held-ask"
          @click="askTogether"
        >{{ t('locked.ask') }}</button>
      </p>
      <p v-else-if="file && outsideNoteText" class="fe-officenote" role="status" data-testid="outside-note">
        {{ outsideNoteText }}
      </p>

      <div
        class="fe-viewer__stage"
        :class="{ 'fe-viewer__stage--gutter': chevGutter }"
        data-testid="viewer-stage"
        @click.self="onGroundClick"
      >
        <div v-if="file" class="fe-preview" :class="[stageModifier, { 'fe-preview--image-expanded': canZoom && imageMode !== 'fit' }]" @click.self="onGroundClick">
          <!-- #494 - a medium being fetched (lib/mediaSource): the element
               waits for its bytes; an element with no source would paint a
               broken picture or a dead player first. -->
          <template v-if="mediaError || (mediaFetched && !mediaUrl)">
            <div v-if="mediaError" class="fe-preview__fallback" data-testid="preview-media-error">
              <p>{{ mediaError }}</p>
              <p v-if="mediaErrorDetail" class="fe-preview__error-detail" data-testid="preview-error-detail">{{ mediaErrorDetail }}</p>
              <a :href="download" class="fe-btn fe-btn--primary">{{ t('viewer.download') }}</a>
            </div>
            <div v-else class="fe-preview__fallback" data-testid="preview-media-loading">{{ t('viewer.loading') }}</div>
          </template>
          <template v-else-if="kind === 'image'">
            <img
              ref="imgEl"
              :src="mediaSrc"
              :alt="displayName"
              class="fe-preview__image"
              :style="imageStyle"
              @load="measureFit"
              @error="onMediaError"
            />
          </template>
          <template v-else-if="kind === 'video'">
            <!-- #145: played by the browser; when it cannot, says so, why,
                 and offers the download and the apps that open it. -->
            <VideoPreview
              :src="mediaSrc"
              :locale="locale"
              :download-url="download"
              :openers="videoOpeners"
              :credentials="authCredentials || 'same-origin'"
              video-class="fe-preview__video"
              @open-with="(id: string) => emit('open-with', id)"
            />
          </template>
          <template v-else-if="kind === 'audio'">
            <audio :src="mediaSrc" controls class="fe-preview__audio" @error="onMediaError" />
          </template>
          <template v-else-if="kind === 'pdf'">
            <object :data="mediaSrc" type="application/pdf" class="fe-preview__iframe" @error="onMediaError">
              <div class="fe-preview__fallback">
                <!-- ikon:emoji — the file's own tile, the one the row behind
                     this overlay is wearing. -->
                <!-- eslint-disable-next-line vue/no-v-html -- static markup from lib/fileIcons -->
                <span class="fe-preview__fallback-icon" aria-hidden="true" v-html="tileHtml"></span>
                <p>{{ t('viewer.pdf_inline_failed') }}</p>
                <!-- The preview, as it says - not the download (GitHub #124):
                     a new tab shows the PDF in the browser's own viewer. The
                     Download control downloads. -->
                <a :href="mediaSrc" class="fe-btn fe-btn--primary" target="_blank" rel="noopener">{{ t('viewer.open_in_new_tab') }}</a>
              </div>
            </object>
          </template>

          <template v-else-if="togetherOn && api?.textTogether">
            <TextTogether
              ref="togetherRef"
              :key="togetherKey"
              :path="file.path"
              :transport="api.textTogether"
              :load="loadOriginal"
              :e2e="textE2e?.door ?? null"
              :unlock="textE2e ? (pw: string) => textE2e!.unlock(file!.path, pw) : null"
              :read-only="modeNow === 'view'"
              :language="monacoLanguageFor(ext(file))"
              :label="kind === 'markdown' ? 'markdown' : codeLanguageLabel"
              :name="displayName"
              :locale="locale"
              :theme="theme"
              @fallback="onNotTogether"
              @text="onTogetherText"
              @saved="onTogetherSaved"
              @unsaved="onTogetherUnsaved"
            >
              <template v-if="kind === 'markdown'" #default>
                <div v-if="markdownUnavailable" class="fe-preview__md-split-output fe-preview__md">{{ t('viewer.peer_not_installed') }}</div>
                <div
                  v-else
                  ref="markdownEl"
                  class="fe-preview__md-split-output fe-preview__md"
                  dir="auto"
                  data-testid="together-preview"
                  @click="remoteImages.onClick"
                  @keydown="remoteImages.onKeydown"
                  v-html="markdownHtml"
                ></div>
              </template>
            </TextTogether>
          </template>

          <template v-else-if="kind === 'markdown'">
            <div v-if="loading" class="fe-preview__fallback">{{ t('viewer.loading') }}</div>
            <div v-else-if="tooLarge" class="fe-preview__fallback">
              {{ t('viewer.too_large') }} <a :href="download" class="fe-btn">{{ t('viewer.download') }}</a>
            </div>
            <div
              v-else-if="modeNow === 'edit' && saveTextEndpoint"
              class="fe-preview__md-split"
            >
              <div class="fe-preview__md-split-bar">
                <span class="fe-preview__md-split-label">MARKDOWN</span>
                <span
                  v-if="fetchError"
                  class="fe-preview__md-split-error"
                  :role="saveConflict ? 'alert' : undefined"
                  :data-testid="saveConflict ? 'save-conflict' : undefined"
                >{{ fetchError }}</span>
                <!-- A draft is written as it is typed; its one Save is the
                     bar's, which puts it where it belongs. Two "Save" buttons
                     meaning two different things is one too many. -->
                <span v-if="draftActive" class="fe-preview__code-status" data-testid="draft-autosave">
                  {{ mdSaving ? t('viewer.saving') : (mdDirty ? t('draft.editing') : t('draft.kept')) }}
                </span>
                <button
                  v-else
                  type="button"
                  class="fe-btn fe-btn--primary"
                  :disabled="!mdDirty || mdSaving"
                  @click="saveMarkdown"
                >
                  {{ mdSaving ? t('viewer.saving') : (mdDirty ? t('viewer.save') : t('viewer.saved')) }}
                </button>
              </div>
              <div class="fe-preview__md-split-body">
                <textarea
                  class="fe-preview__md-split-input"
                  v-model="rawText"
                  @input="onMdInput"
                  @keydown.ctrl.s.prevent="saveMarkdown"
                  @keydown.meta.s.prevent="saveMarkdown"
                  spellcheck="false"
                  :placeholder="t('viewer.md_placeholder')"
                />
                <div
                  v-if="markdownUnavailable"
                  class="fe-preview__md-split-output fe-preview__md"
                >{{ t('viewer.peer_not_installed') }}</div>
                <div
                  v-else
                  ref="markdownEl"
                  class="fe-preview__md-split-output fe-preview__md"
                  dir="auto"
                  @click="remoteImages.onClick"
                  @keydown="remoteImages.onKeydown"
                  v-html="markdownHtml"
                ></div>
              </div>
            </div>
            <div v-else-if="fetchError" class="fe-preview__fallback">
              <p>{{ fetchError }}</p>
              <p v-if="fetchErrorDetail" class="fe-preview__error-detail" data-testid="preview-error-detail">{{ fetchErrorDetail }}</p>
              <a :href="download" class="fe-btn fe-btn--primary">{{ t('viewer.download') }}</a>
            </div>
            <!-- ⚠ RTL: a document reads in ITS direction, not the interface's —
                 `auto` lets an English README stay left to right in Arabic. -->
            <div
              v-else-if="markdownHtml"
              ref="markdownEl"
              class="fe-preview__md"
              dir="auto"
              @click="remoteImages.onClick"
              @keydown="remoteImages.onKeydown"
              v-html="markdownHtml"
            ></div>
            <pre v-else class="fe-preview__pre">{{ rawText }}</pre>
          </template>

          <template v-else-if="kind === 'app' && appView && appView.ui && api">
            <AppFrame
              ref="appFrameRef"
              :key="`${appView.plugin}/${appView.id}/${file.path}`"
              class="fe-preview__viewer"
              :api="api"
              :app="appView.plugin"
              :version="appView.ui.version"
              :view="appView.id"
              placement="viewer"
              :ui="appView.ui"
              :files="appFiles"
              :storages="storages"
              :start-at="draft?.target_dir || undefined /* a draft's save-as opens where it will go */"
              :save-path="livePath"
              :read-only="modeNow === 'view'"
              :locale="locale"
              :theme="theme"
              :user-name="userName"
              :title="appLabel"
              :e2e="appE2e"
              :unlock="appUnlock"
              @dirty="onAppDirty"
              @saved="onAppSaved"
              @toast="(m) => emit('toast', m.text)"
              @op="(op) => emit('op', op)"
              @close="requestClose"
            />
          </template>

          <template v-else-if="kind === 'viewer'">
            <div v-if="viewerLoadError" class="fe-preview__fallback">
              <!-- eslint-disable-next-line vue/no-v-html -- static markup from lib/actionIcons -->
              <span
                class="fe-preview__fallback-icon fe-preview__fallback-icon--alert"
                aria-hidden="true"
                v-html="actionIconSvg('alert')"
              ></span>
              <p>{{ viewerLoadError }}</p>
              <a :href="download" class="fe-btn fe-btn--primary">{{ t('viewer.download') }}</a>
            </div>
            <div v-else-if="!viewerCmp" class="fe-preview__fallback">
              <!-- eslint-disable-next-line vue/no-v-html -- static markup from lib/actionIcons -->
              <span
                class="fe-preview__fallback-icon fe-preview__fallback-icon--spin"
                aria-hidden="true"
                v-html="actionIconSvg('progress')"
              ></span>
              <p>{{ t('viewer.loading') }}</p>
            </div>
            <component
              v-else
              :is="viewerCmp"
              v-bind="viewerProps"
              class="fe-preview__viewer"
              @fallback="onPdfFallback"
              @change="draftTouched = true"
              @close="requestClose"
            />
          </template>

          <template v-else-if="kind === 'code' || kind === 'text'">
            <div v-if="loading" class="fe-preview__fallback">{{ t('viewer.loading') }}</div>
            <div v-else-if="tooLarge" class="fe-preview__fallback">
              {{ t('viewer.too_large') }} <a :href="download" class="fe-btn">{{ t('viewer.download') }}</a>
            </div>
            <div v-else-if="fetchError" class="fe-preview__fallback">
              <p>{{ fetchError }}</p>
              <p v-if="fetchErrorDetail" class="fe-preview__error-detail" data-testid="preview-error-detail">{{ fetchErrorDetail }}</p>
              <a :href="download" class="fe-btn fe-btn--primary">{{ t('viewer.download') }}</a>
            </div>
            <div v-else class="fe-preview__code-wrap">
              <div class="fe-preview__code-toolbar">
                <!-- ⚠ lang="en". This badge holds a highlight.js language ID
                     ("typescript", "ini", "nginx") — a technical token, never
                     translated prose — and the CSS uppercases it. CSS
                     text-transform is LOCALE-AWARE: under the Turkish UI the
                     document is lang="tr", so "typescript" uppercased to
                     "TYPESCRİPT" with a dotted İ (measured 2026-09-13). The
                     sibling uppercase labels (.fe-sidenav__heading and friends)
                     hold real Turkish words where "ETİKETLER" is exactly right,
                     so the transform stays and only this one token opts out. -->
                <span class="fe-preview__code-lang" lang="en" data-testid="code-lang">{{ codeLanguageLabel }}</span>
                <span v-if="!monacoReady && codeHtml" class="fe-preview__code-status">
                  {{ saveTextEndpoint && !monacoUnavailable ? t('viewer.editor_loading') : t('viewer.read_only') }}
                </span>
                <span v-if="saveOk" class="fe-preview__code-status fe-preview__code-status--ok">
                  <!-- eslint-disable-next-line vue/no-v-html -- static markup from lib/actionIcons -->
                  <span class="fe-icon" aria-hidden="true" v-html="actionIconSvg('check')"></span>
                  {{ draftActive ? t('draft.kept') : t('viewer.saved') }}
                </span>
                <!-- #190: the file changed elsewhere since it was read. Said in
                     words, not "Error": the next Save replaces it. -->
                <span
                  v-if="saveConflict"
                  class="fe-preview__code-status fe-preview__code-status--conflict"
                  role="alert"
                  data-testid="save-conflict"
                >
                  <!-- eslint-disable-next-line vue/no-v-html -- static markup from lib/actionIcons -->
                  <span class="fe-icon" aria-hidden="true" v-html="actionIconSvg('close')"></span>
                  {{ t('viewer.save_conflict') }}
                </span>
                <span v-else-if="saveError" class="fe-preview__code-status fe-preview__code-status--err" :title="saveError">
                  <!-- eslint-disable-next-line vue/no-v-html -- static markup from lib/actionIcons -->
                  <span class="fe-icon" aria-hidden="true" v-html="actionIconSvg('close')"></span>
                  {{ t('viewer.save_error') }}
                </span>
                <span v-if="modeNow === 'view'" class="fe-preview__code-status">{{ t('viewer.read_only') }}</span>
                <button
                  v-else-if="saveTextEndpoint && monacoReady && !draftActive"
                  type="button"
                  class="fe-btn fe-btn--primary"
                  :disabled="saving"
                  @click="saveCode"
                >{{ saving ? t('viewer.saving') : t('viewer.save') }}</button>
              </div>
              <!-- Monaco target — hidden until ready, then occupies the slot. -->
              <div ref="monacoEl" class="fe-preview__code-editor" :class="{ 'is-hidden': !monacoReady }" />
              <!-- Highlight.js read-only fallback — visible until Monaco mounts. -->
              <pre
                v-if="!monacoReady && codeHtml"
                class="fe-preview__pre fe-preview__code hljs"
              ><code :class="`language-${codeLanguage}`" v-html="codeHtml"></code></pre>
              <pre
                v-else-if="!monacoReady && !codeHtml"
                class="fe-preview__pre"
                :data-lang="codeLanguage"
              >{{ rawText }}</pre>
            </div>
          </template>

          <template v-else-if="kind === 'office'">
            <div v-if="officeError" class="fe-preview__fallback" data-testid="office-fallback">
              <!-- eslint-disable-next-line vue/no-v-html -- static markup from lib/fileIcons -->
              <span class="fe-preview__fallback-icon" aria-hidden="true" v-html="tileHtml"></span>
              <p>{{ officeError }}</p>
              <p v-if="officeDiagnosis" data-testid="office-diagnosis">{{ officeDiagnosis }}</p>
              <a :href="download" class="fe-btn fe-btn--primary">{{ t('viewer.download') }}</a>
            </div>
            <div v-else ref="officeEl" class="fe-preview__office" />
          </template>

          <template v-else>
            <div class="fe-preview__fallback">
              <!-- eslint-disable-next-line vue/no-v-html -- static markup from lib/fileIcons -->
              <span class="fe-preview__fallback-icon" aria-hidden="true" v-html="tileHtml"></span>
              <p>{{ t('viewer.no_preview') }}</p>
              <a :href="download" class="fe-btn fe-btn--primary">{{ t('viewer.download') }}</a>
            </div>
          </template>
        </div>
      </div>

      <button
        v-if="canNav"
        type="button"
        class="fe-viewer__chev fe-viewer__chev--prev"
        :title="t('viewer.nav_prev')"
        :aria-label="t('viewer.nav_prev')"
        @click="emit('nav', -1)"
      >
        <svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor"
             stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"
             aria-hidden="true" focusable="false"><path d="M15 4.5L7.5 12 15 19.5" /></svg>
      </button>
      <button
        v-if="canNav"
        type="button"
        class="fe-viewer__chev fe-viewer__chev--next"
        :title="t('viewer.nav_next')"
        :aria-label="t('viewer.nav_next')"
        @click="emit('nav', 1)"
      >
        <svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor"
             stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"
             aria-hidden="true" focusable="false"><path d="M9 4.5L16.5 12 9 19.5" /></svg>
      </button>

      <!-- Zoom pill. Shown for the image viewer only - pdf, office and drawio
           paint their own zoom inside their surface, and a second percentage
           that the content does not obey is a control that lies. -->
      <div v-if="canZoom" class="fe-viewer__zoom">
        <button
          type="button"
          class="fe-viewer__zoom-level"
          :aria-pressed="imageMode === 'width'"
          @click="selectImageMode('width')"
        >{{ t('viewer.fit_width') }}</button>
        <button
          type="button"
          class="fe-viewer__zoom-level"
          :aria-pressed="imageMode === 'original'"
          @click="selectImageMode('original')"
        >{{ t('viewer.original_size') }}</button>
        <span class="fe-viewer__zoom-sep" aria-hidden="true"></span>
        <button
          type="button"
          class="fe-viewer__zoom-btn"
          :disabled="!canZoomOut"
          :title="t('viewer.zoom_out')"
          :aria-label="t('viewer.zoom_out')"
          @click="stepZoom(-1)"
        >&#8722;</button>
        <button
          type="button"
          class="fe-viewer__zoom-level"
          :title="t('viewer.zoom_reset')"
          :aria-label="t('viewer.zoom_reset')"
          @click="resetZoom"
        >{{ zoomLabel }}</button>
        <button
          type="button"
          class="fe-viewer__zoom-btn"
          :disabled="!canZoomIn"
          :title="t('viewer.zoom_in')"
          :aria-label="t('viewer.zoom_in')"
          @click="stepZoom(1)"
        >+</button>
        <span class="fe-viewer__zoom-sep" aria-hidden="true"></span>
        <button
          type="button"
          class="fe-viewer__zoom-btn"
          :title="isFullscreen ? t('viewer.exit_fullscreen') : t('viewer.fullscreen')"
          :aria-label="isFullscreen ? t('viewer.exit_fullscreen') : t('viewer.fullscreen')"
          @click="toggleFullscreen"
        >
          <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor"
               stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"
               aria-hidden="true" focusable="false">
            <template v-if="isFullscreen">
              <path d="M9.5 4.5v5h-5" /><path d="M14.5 4.5v5h5" />
              <path d="M9.5 19.5v-5h-5" /><path d="M14.5 19.5v-5h5" />
            </template>
            <template v-else>
              <path d="M4.5 9.5v-5h5" /><path d="M19.5 9.5v-5h-5" />
              <path d="M4.5 14.5v5h5" /><path d="M19.5 14.5v5h-5" />
            </template>
          </svg>
        </button>
      </div>

    </div>
  </Modal>

  <!-- Drafts (issue #71): what closing a draft's editor asks, and the
       question a Save beside a taken name asks. SIBLINGS of the viewer's
       dialog, not children: Modal is not teleported, and a fixed overlay
       inside the viewer's card would sit in its box (NewDocumentModal
       keeps its folder picker beside it for the same reason). -->
  <DraftCloseModal
    :open="showDraftClose"
    :locale="locale"
    :theme="theme"
    :name="draft?.name ?? ''"
    :folder="draftFolder"
    :busy="draftBusy && !draftSave.question.value"
    :error="draftError"
    @cancel="showDraftClose = false"
    @save="onCloseSave"
    @keep="onCloseKeep"
    @discard="onCloseDiscard"
  />
  <OutsideChangeModal
    :open="!!outsideAsk && outsideAskOpen"
    :locale="locale"
    :theme="theme"
    :name="outsideName"
    @dismiss="outsideAskOpen = false"
    @choose="onOutsideChoose"
  />
  <DraftConflictModal
    :open="!!draftSave.question.value"
    :locale="locale"
    :theme="theme"
    :name="draftSave.question.value?.name ?? ''"
    :suggested="draftSave.question.value?.suggested ?? ''"
    :folder="draftSave.question.value?.folder ?? ''"
    :busy="draftSave.busy.value"
    :error="draftSave.error.value"
    @cancel="draftSave.cancel"
    @confirm="draftSave.confirm"
  />
  <!-- A picture from another server asks before it is loaded; a sibling of
       the viewer's dialog for the reason the drafts' questions are. -->
  <RemoteImageDialog :gate="remoteImages" :locale="locale" :theme="theme" />
</template>

<style>
.fe-preview__code-editor.is-hidden {
  display: none;
}
/* Wrapper for the dynamic viewers — they render their own toolbars
 * inside the wrapper, so we just give them the full pane height. */
.fe-preview__viewer {
  width: 100%;
  height: 100%;
  min-height: 70vh;
  display: flex;
  flex-direction: column;
}
.fe-preview .fe-preview__viewer {
  align-self: stretch;
}
.fe-preview__md-mermaid {
  display: flex;
  justify-content: center;
  margin: 16px 0;
}
.fe-preview__md-mermaid svg {
  max-width: 100%;
  height: auto;
}
.fe-preview__md-math {
  margin: 16px 0;
  text-align: center;
  overflow-x: auto;
}
</style>
