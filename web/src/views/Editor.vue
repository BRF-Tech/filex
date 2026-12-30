<script setup lang="ts">
/**
 * Editor.vue — standalone fullscreen viewer/editor route.
 *
 * The FileExplorer SFC's "Open" / double-click contract opens
 *
 *   /files/edit?path=<adapter>://<rel>&type=<ext>&mode=edit
 *
 * in a new tab. We mount the SFC's PreviewModal fullscreen against the
 * supplied target so OnlyOffice / Monaco / drawio / image / pdf viewers
 * each pick the right backend (capabilities probe + onlyOfficeBase +
 * drawioUrl all flow from ExplorerConfig). Save-on-change is wired via
 * `saveText: '/api/files/save-text'`.
 */

import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { useI18n } from 'vue-i18n';

import {
  E2eDocumentGate,
  PreviewModal,
  classifyStoredName,
  editsAsText,
  followOpenWithChoices,
  isExternalUsable,
  isOfficeHandler,
  notificationRoute,
  openHandlersFor,
  openKindOf,
  openWithChoice,
  pickOpenHandler,
  takeServerRules,
  useE2eDocument,
  useFileApi,
  useLocale as useCoreLocale,
  visibleName,
  type EditKinds,
  type ExplorerConfig,
  type FileNode,
  type LocaleCode,
  type ExternalServiceStatus,
  type OpenRule,
  type OutsideAnswer,
  type OutsideChange,
  type PluginViewRow,
  type ServerLimits,
} from '@brftech/filex-core';
import '@brftech/filex-core/style.css';
import { liveTheme } from '@/lib/theme';
import { getServerRoot } from '@/api/runtimeConfig';
import { appUserName, explorerAuth } from '@/lib/explorerConfig';
import { useAuthStore } from '@/stores/auth';

const { locale } = useI18n();
const route = useRoute();
const router = useRouter();

function readBearerToken(): string | null {
  return sessionStorage.getItem('filex.bearer');
}

// Every address below is under the server root — '' at the root, `/filex`
// under a sub-path (FILEX_BASE_PATH; runtimeConfig.getServerRoot).
const api = (path: string) => `${getServerRoot()}${path}`;
const downloadUrl = (p: string) =>
  api(`/api/files/manager?action=download&path=${encodeURIComponent(p)}`);

function authHeaders(): Record<string, string> {
  const token = readBearerToken();
  if (token) return { Authorization: `Bearer ${token}` };
  return {};
}

// Capability probe — drives drawio + onlyoffice prop wiring. Without
// this fetch the standalone editor route would mount PreviewModal with
// drawioUrl=undefined and the "viewer.drawio.disabled" fallback would
// fire on every diagram open even when the operator has configured
// FILEX_DRAWIO_URL. The FileExplorer SFC already does this dance; the
// standalone editor route needs its own copy because it doesn't host
// the explorer's capability store.
const onlyOfficeBase = ref<string | null>(null);
const drawioUrl = ref<string | null>(null);
/* Could this person set up a missing service? Only picks which sentence a
 * missing document server gets (PreviewModal `canConfigure`). */
const callerAdmin = ref(false);
/* The server hands an app the ciphertext of an encrypted folder's file, and
 * this page the plaintext (the administrator's switch, docs/E2E-ENCRYPTION.md). */
const appsTakePlaintext = ref(false);
// Who is looking, for an app's own interface (`session.user.name`).
const auth = useAuthStore();
const userName = computed(() => appUserName(auth.user));
/**
 * ⚠ The viewer waits for the probe. PreviewModal decides "no document server"
 * from `onlyOfficeBase`, and it decides at mount — so mounting it before the
 * capabilities answer arrived would tell every person opening a .docx that
 * ONLYOFFICE is missing, on the install where it is not. (It used to decide
 * from the config ENDPOINT alone, which this route always passes, and that is
 * how the raw 503 reached the screen on an install where it really was.)
 */
const capsLoaded = ref(false);
async function loadCapabilities(): Promise<void> {
  try {
    const res = await fetch(api('/api/files/capabilities'), {
      credentials: 'same-origin',
      headers: authHeaders(),
    });
    if (!res.ok) return;
    const caps = (await res.json()) as {
      onlyoffice_url?: string;
      drawio_url?: string;
      caller_admin?: boolean;
      edit_kinds?: EditKinds;
      apps_e2e_plaintext?: boolean;
      limits?: ServerLimits;
      external?: {
        onlyoffice?: ExternalServiceStatus;
        drawio?: ExternalServiceStatus;
      };
    };
    callerAdmin.value = caps.caller_admin === true;
    appsTakePlaintext.value = caps.apps_e2e_plaintext === true;
    // How a file is edited is the server's answer (lib/serverRules, #211):
    // the viewer this route mounts reads it.
    takeServerRules(caps);
    if (caps.external?.onlyoffice && isExternalUsable(caps.external.onlyoffice)) {
      onlyOfficeBase.value = caps.onlyoffice_url || null;
    }
    if (caps.external?.drawio && isExternalUsable(caps.external.drawio)) {
      drawioUrl.value = caps.drawio_url || null;
    }
  } catch {
    /* keep both null — viewers will surface a "not configured" fallback */
  } finally {
    capsLoaded.value = true;
  }
}

/**
 * An app's own interface for this file (the maintainer, 2026-09-27 — one surface):
 * the explorer's rule (lib/appViewer `pickAppViewer`) over the server's list
 * of views, and "Open with"'s choice when the tab was opened from one
 * (`app=plugin/view`, or `builtin`). The same default plugin endpoints the
 * explorer derives its own from.
 */
const fileApi = useFileApi({ apiBase: getServerRoot(), pdfPreview: api('/api/files/pdf'), auth: explorerAuth() } as ExplorerConfig);
// The package's rule, so a PDF previews from its own path - the one API path
// this page may frame (GitHub #124) - like it does in the explorer.
const previewUrl = (p: string) => fileApi.previewUrl(p);
const appViews = ref<PluginViewRow[]>([]);
/** 0.50 - the administrator's open rules (Default apps), by kind. */
const appRules = ref<Record<string, OpenRule>>({});
/** The viewer waits for the list too: an app's file must not flash in
 *  filex's own viewer first. */
const appsLoaded = ref(false);
async function loadAppViews(): Promise<void> {
  try {
    const list = await fileApi.pluginActions();
    appViews.value = list.views ?? [];
    appRules.value = list.open_rules ?? {};
  } catch {
    /* apps off, or not reachable: filex's own viewer */
  } finally {
    appsLoaded.value = true;
  }
}
const appChoice = computed(
  () => chosenHere.value ?? (typeof route.query.app === 'string' && route.query.app ? route.query.app : null),
);
/** The viewer's "Open with" for a document whose name the server cannot read:
 *  kept here, as the app in the address would say what kind it is. */
const chosenHere = ref<string | null>(null);

/**
 * A file of an end-to-end encrypted folder (composables/useE2eDocument): the
 * server has only its ciphertext, so the page asks for the folder's password
 * and opens it as the explorer does. Any other file: `plain`, and nothing
 * below changes.
 */
const { t: coreText } = useCoreLocale(() => locale.value as LocaleCode);
const secret = useE2eDocument({
  api: fileApi,
  path: () => (typeof route.query.path === 'string' && route.query.path ? route.query.path : null),
  t: coreText,
  // An editor that is open asks for the folder's new password itself, and
  // keeps what was typed until it has it.
  keepOpen: () => !!viewer.value && (!!appViewer.value || viewer.value.inSession()),
  onSaved: (by) => viewer.value?.lookAgain(by),
});
const viewer = ref<InstanceType<typeof PreviewModal> | null>(null);
const { state: secretState, node: secretNode, copyReady, error: secretError, nameHidden } = secret;
/** The document on screen is an encrypted folder's, decrypted in this page. */
const decrypted = computed(() => secretState.value === 'open');

/** What filex's text editor reads and writes that document with. */
const textE2e = computed(() =>
  decrypted.value ? { door: secret.door, unlock: (_path: string, password: string) => secret.unlockAgain(password) } : null,
);

const secretPreviewUrl = (p: string) => secret.viewUrl(p, previewUrl(p));
const secretDownloadUrl = (p: string) => secret.viewUrl(p, downloadUrl(p));

function openFolder(wire: string): void {
  const at = wire.indexOf('://');
  const to = notificationRoute({ kind: 'folder', storage: wire.slice(0, at), folder: wire.slice(at + 3) });
  if (to) void router.push(to);
}
const openOpts = computed(() => ({
  onlyOffice: !!onlyOfficeBase.value,
  ...(decrypted.value ? { inEncrypted: true, e2ePlaintext: appsTakePlaintext.value } : {}),
}));
// The explorer's rule (lib/appViewer): the tab's `app=` when that handler is
// on for the kind, else the person's "always open with" choice, else the
// first the administrator left on. 0.51 - ONLYOFFICE is one of them for a
// .csv while the capabilities say it is there (`app=onlyoffice` from a tab
// opened out of it).
const openHandler = computed(() =>
  pickOpenHandler(appViews.value, node.value, appChoice.value, appRules.value, openWithChoice(openKindOf(node.value)), openOpts.value),
);
const appViewer = computed(() => openHandler.value?.view ?? null);
/** #145 - the handlers that open this file, for the viewer's own offer when it
 *  cannot show it (a video this browser cannot play): the explorer's list. */
const openHandlers = computed(() =>
  openHandlersFor(appViews.value, node.value, appRules.value, openOpts.value).on,
);
/** The viewer's "Open with <app>": this tab opens the file with it (`app=`),
 *  the way a tab opened from the explorer's Open with does. */
function openWith(id: string): void {
  if (nameHidden.value) {
    chosenHere.value = id;
    return;
  }
  void router.replace({ query: { ...route.query, app: id } });
}
const inOffice = computed(() => isOfficeHandler(openHandler.value));
const stopFollowingOpenWith = followOpenWithChoices();
onBeforeUnmount(stopFollowingOpenWith);

const node = computed<FileNode | null>(() => {
  if (decrypted.value) return secretNode.value;
  const rawPath = route.query.path;
  if (typeof rawPath !== 'string' || !rawPath) return null;
  const idx = rawPath.indexOf('://');
  const adapter = idx >= 0 ? rawPath.slice(0, idx) : '';
  const rel = idx >= 0 ? rawPath.slice(idx + 3) : rawPath;
  const basename = rel.split('/').filter(Boolean).pop() || rel;
  const dot = basename.lastIndexOf('.');
  const ext = dot > 0 ? basename.slice(dot + 1).toLowerCase() : '';
  return {
    type: 'file',
    path: rawPath,
    basename,
    extension: ext,
    storage: adapter,
    visibility: 'private',
    file_size: 0,
    mime_type: '',
    extra_metadata: {},
  } as unknown as FileNode;
});

/* An encrypted folder's file is edited by an app or, a text, by filex's own
 * editor, which seals it here (`textE2e`). filex's own viewer shows anything
 * else as the copy decrypted in this page, and has nowhere to save it. */
const mode = computed<'edit' | 'view'>(() =>
  route.query.mode === 'view' || (decrypted.value && !appViewer.value && !(editsAsText(node.value) && mayWrite(node.value))) ? 'view' : 'edit',
);
function mayWrite(n: FileNode | null): boolean {
  return !!n && !n.read_only && n.perm !== 'viewer' && n.perm !== 'none';
}

/** The viewer may be mounted: the document is known, and - where it is
 *  encrypted - in the clear here, for the app or for filex's own viewer. */
const ready = computed(
  () =>
    !!node.value &&
    capsLoaded.value &&
    appsLoaded.value &&
    (secretState.value === 'plain' || (decrypted.value && (!!appViewer.value || copyReady.value))),
);
const gated = computed(
  () => secretState.value === 'locked' || secretState.value === 'elsewhere' || (decrypted.value && !ready.value && !!secretError.value),
);
watch(
  () => decrypted.value && capsLoaded.value && appsLoaded.value && !appViewer.value,
  (own) => {
    if (own) void secret.openCopy();
  },
);

/**
 * `type=` when it says something the name does not (#56). The viewer builds
 * this link with the type it OPENED the file as, so `LICENSE` created as Plain
 * text arrives as `type=txt` and opens in the text editor here too; a link
 * whose type is just the name's own extension (every other caller) changes
 * nothing.
 */
const openAs = computed<string | null>(() => {
  const ty = route.query.type;
  if (typeof ty !== 'string' || !ty || !node.value || decrypted.value) return null;
  const want = ty.toLowerCase();
  return want === node.value.extension ? null : want;
});

const open = ref(true);

/** The tab is named after its document, marked while the text in it holds
 *  something the file does not have yet. */
let title = '';
const textUnsaved = ref(false);
function titled(name: string): void {
  title = name;
  document.title = (textUnsaved.value ? '\u25CF ' : '') + name;
}
function onTextUnsaved(yes: boolean): void {
  textUnsaved.value = yes;
  if (title) titled(title);
}

/**
 * Drafts (issue #71): the draft this tab was editing was saved — it is a file
 * where it belongs now. The address and the tab's name follow it, so a reload
 * opens the saved document rather than a draft that is gone. `replaceState`,
 * not the router: a route change would remount the viewer and close the
 * editor that is still open on the document.
 */
function onDraftSaved(saved: { path: string; name: string }) {
  try {
    const url = new URL(window.location.href);
    url.searchParams.set('path', saved.path);
    window.history.replaceState(window.history.state, '', url.toString());
  } catch {
    /* an address the browser would not take — the reload is the only loss */
  }
  titled(visibleName(saved.name));
}

/* === #184 — the desktop app's "Open with filex" window ====================
 *
 * The page in that window is THIS route, served by the server. The app watches
 * the document on the person's computer and, when something else rewrites it,
 * says so through its editor preload (`window.filexOutside`, desktop/src/
 * preload-editor.cts). The viewer (PreviewModal `outsideChange`) decides -
 * reload, or the three-way question - and its answer goes back the same way.
 * In a browser there is no bridge and nothing here runs: the viewer hears the
 * server's own changes itself.
 */
interface OutsideBridge {
  hello(version: number): void;
  report(state: { edited: boolean }): void;
  answer(a: { seq: number; choice: string; path: string }): void;
  on(cb: (c: OutsideChange) => void): void;
}
const outsideBridge = (window as unknown as { filexOutside?: OutsideBridge }).filexOutside ?? null;
const outsideChange = ref<OutsideChange | null>(null);
if (outsideBridge) {
  outsideBridge.on((c) => {
    outsideChange.value = { seq: c.seq, path: c.path ?? null, pending: c.pending === true };
  });
}
/* Hello once the viewer is on the page: a change that arrived before it would
 * be a prop it was mounted with, not a change it saw happen.
 *
 * ⚠ Only from a page whose viewer takes the change: filex's own (ONLYOFFICE's
 * editor reloads or asks, PreviewModal takeChange). An app's interface owns
 * its document and follows no outside change - a page that said hello with
 * one on it would leave the change unanswered and every save held. Without
 * the hello the desktop asks the person itself and loads the version they
 * chose into the same app (desktop/src/main.ts askNatively). */
let saidHello = false;
watch(
  ready,
  (up) => {
    if (!up || saidHello || !outsideBridge) return;
    if (appViewer.value || decrypted.value) return;
    saidHello = true;
    void nextTick(() => outsideBridge?.hello(1));
  },
  { immediate: true },
);

function onOfficeEdited(edited: boolean) {
  outsideBridge?.report({ edited });
}

function onOutsideResolved(a: OutsideAnswer) {
  // The document is at a new working copy now: a reload of this page opens
  // that one, like a draft's Save (onDraftSaved).
  if (a.path && a.path !== node.value?.path) {
    try {
      const url = new URL(window.location.href);
      url.searchParams.set('path', a.path);
      window.history.replaceState(window.history.state, '', url.toString());
    } catch {
      /* an address the browser would not take — the reload is the only loss */
    }
  }
  // Only a change the app announced is the app's to act on.
  if (a.origin === 'host') outsideBridge?.answer({ seq: a.seq, choice: a.choice, path: a.path });
}

function onSaved(r: { path: string }) {
  if (decrypted.value) secret.saved(r.path);
}

function closeWindow() {
  try {
    window.close();
  } catch {
    open.value = false;
  }
}

// Reactive theme passthrough — feeds the PreviewModal so the
// embedded viewer follows the host admin's dark/light state. Without
// this the SFC's `prefers-color-scheme` media-query fallback locks
// the standalone editor to OS-dark when the admin shell is light.
// ⚠ `liveTheme` (lib/theme): the settings switch, the OS in auto and another
// tab's choice all reach it there - this view no longer keeps a copy of its
// own with a MutationObserver and a `storage` listener (#74).
const currentTheme = liveTheme;

/* An encrypted folder's document names its tab, but not one whose name the
 * server cannot read: a tab's title is kept in the browser's history, after
 * the key is gone. */
watch([secretState, secretNode], () => {
  const name = secretNode.value?.basename ?? '';
  if (secretState.value === 'locked' || decrypted.value) {
    const hidden = nameHidden.value || classifyStoredName(name).kind !== 'plain';
    titled(hidden ? coreText('e2e.names.locked_item') : visibleName(name));
  }
});

onMounted(() => {
  const n = node.value;
  // The tab is named after the document (same as the router's afterEach in
  // lib/documentTitle and the desktop's document windows) — just the file name,
  // no " — filex" suffix, so all three surfaces read the same.
  // Through `visibleName` (task #238): a bidi control in the name cannot
  // hide the true extension in the tab either.
  if (n) titled(visibleName(n.basename));
  void loadCapabilities();
  void loadAppViews();
});
</script>

<template>
  <div class="editor-host">
    <PreviewModal
      v-if="ready"
      ref="viewer"
      :open="open"
      :file="node"
      :open-mode="mode"
      :open-as="openAs"
      :theme="currentTheme"
      :preview-url="decrypted ? secretPreviewUrl : previewUrl"
      :download-url="decrypted ? secretDownloadUrl : downloadUrl"
      :only-office-base="decrypted ? null : onlyOfficeBase /* never handed an encrypted folder's file */"
      :only-office-config-endpoint="api('/api/files/onlyoffice/config')"
      :can-configure="callerAdmin"
      :user-name="userName"
      :drawio-url="drawioUrl"
      :save-text-endpoint="decrypted ? null : api('/api/files/save-text')"
      :drafts-endpoint="decrypted ? null : api('/api/files/drafts')"
      :app-viewer="appViewer"
      :text-e2e="textE2e"
      :refresh-copy="decrypted ? secret.refreshCopy : null"
      :invite="decrypted ? secret.invite : null"
      :app-e2e="decrypted && appViewer ? secret.door : null"
      :in-office="inOffice"
      :open-handlers="openHandlers"
      :api="fileApi"
      :auth-headers="authHeaders"
      :auth-credentials="'same-origin'"
      :locale="locale"
      :outside-change="outsideChange"
      chromeless
      @draft-saved="onDraftSaved"
      @saved="onSaved"
      @office-edited="onOfficeEdited"
      @text-unsaved="onTextUnsaved"
      @outside-resolved="onOutsideResolved"
      @open-with="openWith"
      @close="closeWindow"
    />
    <E2eDocumentGate v-else-if="gated" :document="secret" :locale="(locale as LocaleCode)" @open-folder="openFolder" />
    <div v-else-if="!node" class="empty">
      <i18n-t keypath="editor.missingPath" tag="p"><template #param><code>?path=</code></template></i18n-t>
    </div>
  </div>
</template>

<style scoped>
.editor-host {
  position: fixed;
  inset: 0;
  /* Use filex-core's CSS variables (`--fe-bg` + `--fe-text`) so the
   * surface follows the host shell's dark/light state. The previous
   * fallback referenced `--fe-fg` (which doesn't exist) and hard-
   * coded a dark colour — leaving every standalone editor tab dark
   * for a brief flash before the SFC stylesheet finished loading,
   * and permanently dark on the light theme because of a typo. */
  background: var(--fe-bg, #ffffff);
  color: var(--fe-text, #1a1e27);
}
:global(html.dark) .editor-host {
  background: var(--fe-bg, #0f1419);
  color: var(--fe-text, #e5e9f0);
}
.empty {
  display: grid;
  place-items: center;
  height: 100%;
  font-family: system-ui;
  font-size: 0.9rem;
}
</style>
