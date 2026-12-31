// filex desktop shell — Electron main process.
//
// Shape of the app:
//   • The window IS the filex explorer. Everything the user does with files
//     happens in the embedded web bundle, served over a custom `app://` scheme
//     (mandatory: the SPA uses createWebHistory('/admin/'), which collapses
//     under file:// — a standard secure scheme restores a real origin).
//   • Sign-in happens in the SYSTEM BROWSER, never here. A native form can only
//     do username+password, which locks out every install behind Keycloak/OIDC
//     — passkeys, MFA, corporate SSO. The browser already has that session. We
//     get handed a credential back over a `filex://` deep link.
//   • It is a PC app, so it keeps running in the tray and holds MULTIPLE
//     accounts; the two things it adds on top of the web app are Settings
//     (accounts) and Sync folders.
import {
  app,
  BrowserWindow,
  Menu,
  Tray,
  clipboard,
  dialog,
  ipcMain,
  nativeImage,
  Notification,
  nativeTheme,
  net,
  powerMonitor,
  powerSaveBlocker,
  protocol,
  session,
  shell,
  systemPreferences,
} from 'electron';
import electronUpdater from 'electron-updater';
import { execFile, spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import {
  EMPTY_STATE,
  activeAccount,
  keychain,
  keychainRefusal,
  loadState,
  removeAccount,
  saveState,
  signIn,
  type Account,
  type DesktopState,
} from './accounts.js';
import { beginBrowserAuth, exchangeCode, parseAuthDeepLink, revokeToken, type PendingAuth } from './browser-auth.js';
import { failureOf, signInView, type SignInFailure } from './signin-flow.js';
import { keychainAdvice, keychainCommand } from './keychain.js';
import { hiddenInSnapHome, snapPlugState, syncFolderAdvice, type PlugAdvice, type PlugState } from './snap-plugs.js';
import {
  APPIMAGE_DESKTOP_ENTRY,
  CURRENT_CHANNEL,
  LEGACY_LINUX_DESKTOP_ENTRY,
  LINUX_APP_NAME,
  OPENWITH_DESKTOP_ENTRY,
  appImageDesktopEntry,
  hiddenDesktopEntry,
  defaultHandlerRoute as handlerRouteFor,
  otherCopyOf,
  engineStateDir,
  explorerVisibleRoot,
  linuxDesktopEntry,
  linuxSandbox,
  masSandbox,
  retargetMimeapps,
  storePageUrl,
  userHome,
  type DefaultHandlerRoute,
} from './channel.js';
import { FolderAccess, foldersInUse, unusedBookmarks } from './mas-folders.js';
import { Drives, driveId, driveRefusal, freeLetters, type DriveView } from './drive.js';
import { DriveControlError, RECOVER_ACTIONS, type DriveNotice, type RecoverAction } from './drive-control.js';
import { openWithProgram, programName } from './other-program.js';
import { UNLOCK_WORDS } from './unlock-words.js';
import { HeldDocument, encryptedSource, placeOf, type HeldWhy, type Place, type PlaceDeps, type SendSource } from './filex-place.js';
import { DragOutCache, createPlaceholders, fulfilDrop, type DragItem, type DragProgress, type PrepareContext, type Prepared } from './drag-cache.js';
import { dragRemote } from './dragout.js';
import { startDrag, type Gesture, type Preparation } from './drag-start.js';
import { exactLocalPath, reallyInside, safeLocalName, serverRelFor } from './local-name.js';
import { DragFills, throttleReports } from './dragfill.js';
import { dragKeyOf } from './drag-policy.js';
import { nobodyBehind, offlineFile, offlineListing, offlinePlan, opensAsDocument, pendingFrom, type OfflineAccess, type OfflineOp, type OfflinePair, type OfflinePending } from './offline.js';
import { dropRoots, watchForDrop } from './dropwatch.js';
import { remoteDownloadUrl, remoteSearchUrl, searchResults } from './remote-search.js';
import { log, logPath } from './log.js';
import { withOwnTexts } from './own-texts.js';
import {
  asExplorerLanguage, forgetExplorerLanguage, forgetOtherLanguages, keepExplorerLanguage, keptExplorerLanguage,
} from './explorer-language.js';
import { asLanguage, readPackLanguage, type PackLanguage } from './pack-language.js';
import { DRAG_ERROR_WORDS, bilingual, type Bilingual } from './strings.js';
import {
  LEGACY_LINUX_AUTOSTART_NAME,
  LINUX_AUTOSTART_NAME,
  legacyAutostartAction,
  loginItemExecutable,
  loginItemWrite,
  osWillLaunch,
  preferenceAfterStartup,
  type LoginItemReport,
} from './login-item.js';
import {
  DesktopNotifier,
  KNOWN_TARGETS,
  driveActions,
  notificationHref,
  opensInWindow,
  resolveNotificationTarget,
  type DriveAction,
  type NotificationRow,
} from './notifications.js';
// ⚠⚠ The badge's rule comes from the WEB package, exactly as the click
// destination (notificationTarget) does (the sentence is the server's):
// "exact to 99, `99+` above" is a product rule, and a counter written twice is
// a counter that disagrees with itself. Same boundary, same reason.
import { unreadBadgeCount, unreadBadgeLabel } from '../../packages/core/src/lib/unreadBadge.ts';
import { SEND_CHUNK, SendTray, describeSend, mayBeCut, planSend, sendPathsFrom, stillInside, type SendPlan } from './send.js';
import {
  FILE_MANAGERS,
  MAC_SERVICE,
  linuxMenuFiles,
  linuxMenuPaths,
  macAppBundle,
  macServiceFiles,
  sendMenuRouteFor,
  type FileManager,
  type SendMenuRoute,
} from './send-menu.js';
import {
  LocalChangedError,
  LocalDocMonitor,
  OFFICE_EXTENSIONS,
  SourceChangedError,
  OpeningDocs,
  OFFICE_MIME_TYPES,
  SessionStore,
  WriteBackError,
  classifyArgv,
  documentRouteUrl,
  extensionOf,
  fingerprint,
  hasChanged,
  leaveQuestionFor,
  needsRecovery,
  newSessionId,
  orphanScratchEntries,
  recoveryPathFor,
  resolveSyncTwin,
  sameLocalPath,
  scratchBasename,
  scratchRemoteDir,
  scratchRemotePath,
  hashLocalVersion,
  staleSessions,
  writeBackAtomic,
  writeConflictCopy,
  writtenVersion,
  besidePathFor,
  besideSaves,
  savedFormatOfContent,
  statIn,
  unseenBesideSaves,
  writeBesideSave,
  type BesideCopy,
  type BesideTarget,
  type LocalVersion,
  type OpenWithSession,
  type RemoteStat,
  type ScratchEntry,
} from './openwith.js';
import {
  AppKindsStore,
  candidatesFor,
  choiceKey,
  emptyAppKinds,
  kindRows,
  labelIn,
  mergeRecords,
  pickCandidate,
  registrableKinds,
  registrableMediaTypes,
  type AppKindsFile,
  type Candidate,
  type RegisteredKinds,
  type ServerRecord,
} from './app-kinds.js';
import {
  assocRouteFor,
  globs2Files,
  linuxMimePackage,
  linuxTypesFor,
  mergeGlobs,
  packageKinds,
  parseGlobs2,
  regQueryValueNames,
  registeredWindowsKinds,
  typeHintsOf,
  windowsAssocChangedArgs,
  windowsAssocReg,
  windowsKinds,
  windowsRegBytes,
  type AssocRoute,
} from './os-assoc.js';
// The kinds the app store's apps open, as THIS package declares them at build
// time (macOS, the Store, the snap: os-assoc.ts) - for Settings to count.
import catalogKinds from '../build/app-kinds.json';
import {
  deleteRemote,
  downloadToSpool,
  ensureScratchDir,
  listDir,
  listStorages,
  readServerApps,
  sendWorkingCopy,
  statRemote,
  type RemoteContext,
} from './openwith-io.js';
import { clearSpools, contentSize, disposeSpool, writeContent, type Content, type Spooled } from './spool.js';
import {
  SyncSupervisor,
  addOnDemandPair,
  addPair,
  allowPair,
  checkFolder,
  checkWindow,
  cliPath,
  confirmHeld,
  discardHeld,
  doInPair,
  engineOpensFolders,
  keepMirror,
  readPairs,
  movePair,
  pendingOfAccount,
  removePair,
  startEngine,
  drivesOnThisComputer,
  type Pair,
} from './sync.js';
import {
  LIMIT_PRESETS_KIB,
  WINDOW_PRESETS,
  answerHold,
  discardDetail,
  discardOutcome,
  engineCopy,
  heldItems,
  normLimit,
  storedWindow,
  folderView,
  removeFolder,
  trayTooltip,
  watchPrefsKey,
  watcherAccounts,
  type WatchPrefs,
} from './sync-policy.js';
import { SleepGuard, quietMomentForUpdate, syncBusy } from './power.js';
import { CANCELLED, DownloadTally, downloadEnding } from './download-guard.js';
import { DocDiagnostics, SLOW_MS, type DocKind } from './doc-diag.js';
import { anyError } from './syncstatus.js';
import { HTTP_NOT_APPROVED, isServerApiUrl, serverAddress, serverUrl } from './server-url.js';
import { mayUseCamera } from './permissions.js';
import { CERT_ACCEPT, CertAnswers, TLS_WORDS, certVerdict, hostOf, skippedHosts } from './tls-trust.js';
import { accountLocaleOf, pinToAdopt, prefsWithLocale, uiLocaleFor } from './account-locale.js';
import { PORTABLE_DATA_DIRNAME, portableMode } from './portable.js';

// ─────────────────────────── portable build ───────────────────────────
//
// ⚠⚠ FIRST, before anything else in this file runs. Every path the app uses is
// derived from `app.getPath('userData')` — the account store, the log, the
// drag-out cache, the open-with session records — and each of them resolves it
// the first time it is asked. Moving it after any of that has happened would
// leave half the app writing to one place and half to another; moving it after
// `requestSingleInstanceLock()` would key the lock on the wrong directory, so
// a portable copy and an installed one could not tell each other apart.
//
// Off a portable build this is a no-op: portableMode() returns
// `portable: false` unless the portable stub's PORTABLE_EXECUTABLE_DIR is
// there, and then nothing is overridden at all.
const portable = portableMode();
if (portable.portable) {
  // ⚠⚠ When the .exe sits somewhere unwritable the fallback is NOT the ordinary
  // userData directory. Measured on this machine: running the portable copy
  // from a folder with write access denied put it straight into
  // `%APPDATA%\@brftech\filex-desktop` — the INSTALLED app's profile, the one
  // holding its accounts. Two consequences, both bad. A copy carried in on a
  // stick would have been reading and writing the accounts of whoever owns the
  // machine; and because the single-instance lock is keyed on this directory,
  // launching it while the installed app was running would have exited
  // silently and raised the installed app's window instead — an .exe that
  // "does nothing".
  //
  // So the fallback is a sibling directory of its own. The promise ("delete
  // one folder and nothing of mine is left") is already broken in this branch
  // and Settings says so with the path on screen — but the portable copy stays
  // a separate app with a separate lock, and there is still exactly one folder
  // to delete.
  const dir = portable.dataDir ?? `${app.getPath('userData')}-portable`;
  app.setPath('userData', dir);
  // sessionData defaults to userData, but only when nobody has overridden
  // either — writing it out keeps the Chromium profile (cookies, cache, the
  // service worker registry) inside the same folder instead of leaving it in
  // %APPDATA% for the user to find later.
  app.setPath('sessionData', dir);
}

// ─────────────────────────── Linux package identity ───────────────────────────
//
// Before anything asks the OS about us. Both are decided in src/channel.ts.
if (process.platform === 'linux') {
  // The desktop entry the package installed — what `xdg-settings` registers
  // `filex://` against and what Wayland matches the window to. package.json's
  // `desktopName` covers .deb/.rpm; a snap, a Flatpak and a bare AppImage go
  // by other names.
  process.env.CHROME_DESKTOP = linuxDesktopEntry(CURRENT_CHANNEL, process.env.APPIMAGE);
  // The sync engine's state, where the channel needs it moved (a snap's
  // revision-proof directory). Every engine invocation inherits process.env
  // (src/sync.ts engineEnv). An explicit FILEX_SYNC_DIR still wins.
  const stateDir = engineStateDir(CURRENT_CHANNEL, process.env);
  if (stateDir && !process.env.FILEX_SYNC_DIR) process.env.FILEX_SYNC_DIR = stateDir;
}

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const WEB_ROOT = path.join(__dirname, '..', 'app');
const UI_ROOT = path.join(__dirname, '..', 'ui');
const APP_SCHEME = 'app';
const APP_ORIGIN = `${APP_SCHEME}://filex`;
// The main window is OUR page (rail + explorer + app settings), not the admin
// SPA. app.html lives in ui/, the explorer bundle in app/ — both served from
// this one origin so the page can `import './filex.js'` as a same-origin module.
const START_URL = `${APP_ORIGIN}/`;
const DEEP_LINK_SCHEME = 'filex';
// Packaged, build/ is not copied — electron-builder bakes the icon into the
// executable — so fall back to the source path for `electron .` runs.
const ICON_PATH = app.isPackaged
  ? path.join(process.resourcesPath, 'icon.png')
  : path.join(__dirname, '..', 'build', 'icon.png');
// Passed to ourselves by the login item, so a launch the USER did not ask for
// stays in the tray instead of throwing a window at a desktop that is still
// loading. See setLoginItem().
const HIDDEN_FLAG = '--hidden';
// electron-updater's NSIS installer relaunches us with this after a silent
// update (NsisUpdater passes `--updated`). Treated exactly like HIDDEN_FLAG: an
// update the user never asked for must not end with a window appearing in front
// of whatever they were doing. See applyUpdateQuietly().
const UPDATED_FLAG = '--updated';
// A TEST switch, and nothing but this switch on the command line turns it on:
// every window the app opens is created and loads its page as usual — a test
// drives that page over the DevTools protocol — but is never put on screen.
// scripts/store-e2e.mjs starts the Store copy with it, on the desktop of
// whoever cuts the release; without it a filex window sat in front of them for
// the length of the run (2026-09-28, three times in one night). Unlike
// HIDDEN_FLAG (the login item: no window at all) the windows exist. Every
// show and focus in this file goes through showWindow/focusWindow, and
// test/hidden-windows.test.ts fails on one that does not.
const KEEP_WINDOWS_HIDDEN_FLAG = '--keep-windows-hidden';
const keepWindowsHidden = process.argv.includes(KEEP_WINDOWS_HIDDEN_FLAG);

let state: DesktopState = structuredClone(EMPTY_STATE);
/** Watches the active account's bell and raises native notifications. */
let notifier: DesktopNotifier | null = null;
let mainWindow: BrowserWindow | null = null;
let shellWindow: BrowserWindow | null = null;
let tray: Tray | null = null;
let pendingAuth: PendingAuth | null = null;
/** Why the last sign-in hand-back failed, shown on the sign-in window until a
 *  new attempt starts, one succeeds, or the person cancels (issue #36). */
let signInFailure: SignInFailure | null = null;
let quitting = false;
let supervisor: SyncSupervisor | null = null;
/** Keeps the computer out of idle sleep while sync is moving files. */
let sleepGuard: SleepGuard | null = null;
/** Local copies for dragging files OUT onto the desktop. See drag-cache.ts. */
let dragCache: DragOutCache | null = null;
/** The Mac App Store copy's hold on the folders the person picked; null in
 *  every other copy (src/mas-folders.ts). */
const folderAccess = masSandbox(CURRENT_CHANNEL)
  ? new FolderAccess((bookmark) => app.startAccessingSecurityScopedResource(bookmark) as () => void)
  : null;
let dragPrepare: ({ key: string; accountId: string; name: string; ctrl: AbortController } & Preparation) | null = null;
/** The drag that has begun in the window and is not the OS's yet: from
 *  `drag:start`'s first line to its last (drag-start.ts). */
let dragGesture: Gesture | null = null;
/** The placeholder drag waiting to learn where it landed: its watcher. */
let dragDrop: { cancel: () => void; dir: string } | null = null;
/** The drops being filled in, each with its own Stop, and what they tell the
 *  window. `mainWindow` is read when a report is sent, not now. */
const dragFills = new DragFills((p) => mainWindow?.webContents.send('drag:progress', p));
/** What the updater is doing, as far as the UI is concerned. */
// 'store': a store copy (src/channel.ts) — the store updates it, `url` is its page.
// ⚠ 'idle' is "not checked yet" and 'current' is "checked, nothing newer": the
// card said "Up to date" before any check had been made.
let updateState: { status: 'idle' | 'checking' | 'current' | 'available' | 'downloading' | 'ready' | 'error' | 'manual' | 'store'; version?: string; percent?: number; error?: string; url?: string } = { status: 'idle' };

protocol.registerSchemesAsPrivileged([
  { scheme: APP_SCHEME, privileges: { standard: true, secure: true, supportFetchAPI: true, corsEnabled: true } },
]);

// ─────────────────────────── embedded bundle ───────────────────────────

function safeJoin(root: string, rel: string): string | null {
  const resolved = path.normalize(path.join(root, rel.replace(/^\/+/, '')));
  return resolved.startsWith(root) ? resolved : null;
}

function registerAppProtocol(): void {
  protocol.handle(APP_SCHEME, async (request) => {
    const { host, pathname } = new URL(request.url);
    const rel = decodeURIComponent(pathname);

    // app://shell/  — the pre-login chrome (connect + waiting screens).
    if (host === 'shell') {
      const file = rel === '/' || !path.extname(rel)
        ? path.join(UI_ROOT, 'index.html')
        : safeJoin(UI_ROOT, rel) ?? path.join(UI_ROOT, 'index.html');
      return net.fetch(pathToFileURL(file).toString());
    }

    // app://filex/ — the app itself. The root is our page; every other path is
    // an asset of the explorer bundle. Serving both from one origin is what
    // lets app.html import the component as a module without CORS games.
    if (rel === '/' || rel === '/index.html') {
      return net.fetch(pathToFileURL(path.join(UI_ROOT, 'app.html')).toString());
    }
    const asset = safeJoin(WEB_ROOT, rel);
    if (asset) {
      const res = await net.fetch(pathToFileURL(asset).toString());
      if (res.ok) return res;
    }
    return new Response('not found', { status: 404 });
  });
}

// ─────────────────────────── certificates ───────────────────────────

/**
 * Asked for every certificate Chromium's stack meets: `net.fetch`, `net.request`,
 * the renderers, the downloads. A host a saved connection or the sign-in under
 * way says not to check is accepted; everything else keeps the answer Chromium
 * came to (src/tls-trust.ts).
 */
function installCertificateCheck(): void {
  session.defaultSession.setCertificateVerifyProc((request, answer) => {
    const verdict = certVerdict(request.hostname, skippedHosts(state, pendingAuth));
    certAnswers.note(request.hostname, request.errorCode, verdict === CERT_ACCEPT);
    answer(verdict);
  });
}

/**
 * The camera, for filex's own page and never for a frame in it
 * (src/permissions.ts). The check decides what a page learns of the cameras,
 * the request whether one opens. On macOS the system asks the person too, once.
 */
function installPermissions(): void {
  const camera = (url: string | undefined, mainFrame: boolean, media: readonly string[]) =>
    mayUseCamera({ url, mainFrame, media }, APP_ORIGIN, state.accounts.map((a) => a.serverUrl));
  session.defaultSession.setPermissionCheckHandler((_wc, permission, origin, details) =>
    permission !== 'media' || camera(details.requestingUrl ?? origin, details.isMainFrame, [details.mediaType ?? 'unknown']));
  session.defaultSession.setPermissionRequestHandler((_wc, permission, answer, details) => {
    if (permission !== 'media') return answer(true);
    const asked = 'mediaTypes' in details ? details.mediaTypes ?? [] : [];
    if (!camera(details.requestingUrl, details.isMainFrame, asked)) return answer(false);
    if (process.platform !== 'darwin') return answer(true);
    systemPreferences.askForMediaAccess('camera').then(answer, () => answer(false));
  });
}

/** What Chromium was told, and keeps saying until this process ends. */
const certAnswers = new CertAnswers();

// ─────────────────────────── credentials on the wire ───────────────────────────

function originOf(url: string): string | null {
  try {
    return new URL(url).origin;
  } catch {
    return null;
  }
}

/** The credential for whoever owns this origin — the ACTIVE account first, so
 *  two accounts on one server resolve to the one the window is showing. */
function tokenForOrigin(origin: string | null): string | null {
  if (!origin) return null;
  const active = activeAccount(state);
  if (active && originOf(active.serverUrl) === origin) return active.token;
  return state.accounts.find((a) => originOf(a.serverUrl) === origin)?.token ?? null;
}

/** A request with no answer after this long is written as waiting
 *  (src/doc-diag.ts). FILEX_DIAG_SLOW_MS shortens it for the e2e run. */
function docSlowMs(): number {
  const shortest = 1_000;
  const v = Number(process.env.FILEX_DIAG_SLOW_MS);
  return Number.isFinite(v) && v >= shortest ? v : SLOW_MS;
}

/** What the document windows go through, in the log (#366): hangs, crashes,
 *  console errors, failed and stalled requests. See src/doc-diag.ts. */
const docDiag = new DocDiagnostics({
  log,
  slowMs: docSlowMs(),
  liveProcesses: () => new Set(app.getAppMetrics().map((m) => m.pid)),
});

/**
 * Every webRequest listener of the default session, in ONE place.
 *
 * ⚠⚠ Electron keeps ONE listener per webRequest event: a second
 * `onBeforeSendHeaders` (or `onBeforeRequest`, `onCompleted`…) registered
 * anywhere else REPLACES the one here without a word - the explorer's
 * previews would go back to 401, or the document windows would stop leaving
 * their trail in the log. Add to these instead; test/webrequest-once.test.ts
 * fails on a second registration. Run again on every change to the account
 * set (accountsChanged): registering an event again replaces its listener,
 * which is what moves the filter to the new origins.
 *
 * The header: attaches the account's bearer to requests the PAGE cannot put
 * a header on. `<img>`, `<video>`, `<audio>` and a download link carry no
 * headers by construction — the explorer hands those elements a plain URL. On
 * the web that is fine because the browser has a session cookie for the same
 * origin; in this app the page lives on `app://filex` and the only credential
 * is a bearer token, so every image preview, media player and download came
 * back 401. Scoped to the signed-in servers' origins only — never a wildcard —
 * and it never overwrites an Authorization header the page set itself.
 *
 * The rest only watch (src/doc-diag.ts): a document window's request that
 * fails or waits too long is written to the log, path and query redacted,
 * never a header.
 */
function wireWebRequest(): void {
  const origins = [...new Set(state.accounts.map((a) => originOf(a.serverUrl)).filter(Boolean))] as string[];
  // ⚠ An EMPTY url list means "every request" to Electron, which would be the
  // opposite of what this is for. With no accounts, match nothing instead.
  const urls = origins.length ? origins.map((o) => `${o}/*`) : ['https://filex.invalid/*'];
  const wr = session.defaultSession.webRequest;
  wr.onBeforeSendHeaders({ urls }, (details, done) => {
    const headers = details.requestHeaders;
    // Which program it was, for the server's file activity. ⚠ Added here,
    // after the page's request was made: a page that set it itself would have
    // every request asked about first (CORS preflight).
    headers['X-Filex-Client'] = 'desktop';
    if (headers.Authorization || headers.authorization) {
      done({ requestHeaders: headers });
      return;
    }
    const token = tokenForOrigin(originOf(details.url));
    if (token) headers.Authorization = `Bearer ${token}`;
    done({ requestHeaders: headers });
  });
  // ⚠ onBeforeRequest holds the request until `done` is called: it is called
  // whatever the watcher does.
  wr.onBeforeRequest({ urls }, (details, done) => {
    try {
      docDiag.requestStart(details);
    } finally {
      done({});
    }
  });
  wr.onResponseStarted({ urls }, (details) => docDiag.requestResponse(details));
  wr.onCompleted({ urls }, (details) => docDiag.requestDone(details));
  wr.onErrorOccurred({ urls }, (details) => docDiag.requestError(details));
}

/** True for the account's API surface — bytes, not pages. ⚠ Under the server's
 *  own path (a sub-path install): see server-url.ts. */
function isApiUrl(url: string, server: string): boolean {
  return isServerApiUrl(url, server);
}

/** What a finished download's notification says (watchDownloads). */
const DOWNLOAD_STRINGS: Bilingual = {
  done: ['Downloaded', 'İndirildi'],
  failed: ['Download failed', 'İndirilemedi'],
};

function downloadText(key: string): string {
  return bilingual('download', DOWNLOAD_STRINGS, key, spoken());
}

/** Every download of the app's windows, for the dock / taskbar bar. */
const downloads = new DownloadTally();
let downloadSeq = 0;

/**
 * A download to disk says how far it has got and how it ended.
 *
 * ⚠ The explorer's Download and ⌘K save through the window's own download
 * (openOutward, remote:download), and nothing listened to it: no progress, no
 * end, and a failure said nothing at all. The window's bar moves with the
 * bytes of every download at once; the end is a notification, and clicking a
 * finished one shows the file in its folder.
 */
function watchDownloads(): void {
  session.defaultSession.on('will-download', (_e, item) => {
    const id = String(++downloadSeq);
    const paint = () => {
      const f = downloads.fraction();
      for (const w of BrowserWindow.getAllWindows()) w.setProgressBar(f);
    };
    downloads.update(id, item.getReceivedBytes(), item.getTotalBytes());
    paint();
    item.on('updated', () => {
      downloads.update(id, item.getReceivedBytes(), item.getTotalBytes());
      paint();
    });
    item.once('done', (_ev, state_) => {
      downloads.finish(id);
      paint();
      const ending = downloadEnding(state_);
      if (!ending) return;
      const name = item.getFilename();
      log('download', ending, { name });
      try {
        if (!Notification.isSupported()) return;
        const n = new Notification({ title: downloadText(ending), body: name });
        const saved = item.getSavePath();
        if (ending === 'done' && saved) n.on('click', () => shell.showItemInFolder(saved));
        n.show();
      } catch {
        /* a courtesy, never a failure path */
      }
    });
  });
}

/**
 * Where a URL the app wants to "open" should actually go.
 *
 * ⚠ Not everything belongs in the browser. The API serves FILES: handing
 * `…/api/files/manager?action=download` to the browser asks a browser that may
 * not be signed in to fetch them, while this app holds the credential — so
 * those download in place, through the session that carries the token. Pages
 * (`/files/edit`, `/admin/`) do belong in the browser, where the user's real
 * session and their extensions live.
 */
function openOutward(url: string, from?: BrowserWindow | null): void {
  const acc = activeAccount(state);
  if (acc && isApiUrl(url, acc.serverUrl)) {
    (from ?? mainWindow)?.webContents.downloadURL(url);
    return;
  }
  if (/^(https?|mailto):/i.test(url)) {
    void shell.openExternal(url);
    return;
  }
  // ⚠ `app://`, `blob:` and `data:` have no OS handler. Passing them to
  // shell.openExternal returns without error and does NOTHING — which is
  // exactly how "Open in new tab" managed to be a dead button for a whole
  // release. Say it out loud instead of failing silently.
  console.warn(`[filex] refusing to open a URL the OS cannot handle: ${url}`);
}

// ─────────────────────────── windows ───────────────────────────

function preload(name: string): string {
  return path.join(__dirname, name);
}

/** Puts a window on screen. The one way this file shows a window, so that
 *  KEEP_WINDOWS_HIDDEN_FLAG holds for every one of them. */
function showWindow(win: BrowserWindow | null | undefined): void {
  if (!win || keepWindowsHidden) return;
  win.show();
}

/** Brings a window forward. Held back by the same switch: under it nothing is
 *  put in front of anybody, shown or not. */
function focusWindow(win: BrowserWindow | null | undefined): void {
  if (!win || keepWindowsHidden) return;
  win.focus();
}

/**
 * The colour Electron paints the window with before the document has rendered
 * a single pixel.
 *
 * ⚠ It has to be a literal, and it must not be a colour of our own choosing.
 * Both are satisfied by remembering what the RENDERER last resolved
 * `--fe-bg` to (state.themeBg): that is the active palette's own ground in the
 * active variant, so a person on Forest Dark opens onto Forest Dark rather
 * than onto a white rectangle that repaints a beat later.
 *
 * The fallback is the stock palette's two grounds, straight out of
 * packages/core/src/styles/variables.css, and it is reached exactly once — on
 * a first-ever launch, before any page has had a chance to report.
 */
function windowGround(): string {
  const remembered = state.themeBg;
  // A CSS colour, from our own renderer, but validated anyway: this string is
  // handed to a native API, and an unparseable value makes Electron throw at
  // window construction — an app that will not open.
  if (remembered && /^#[0-9a-fA-F]{3,8}$/.test(remembered)) return remembered;
  return nativeTheme.shouldUseDarkColors ? '#15171c' : '#ffffff';
}

function openShell(route: string, title: string, width = 720, height = 620): void {
  if (shellWindow && !shellWindow.isDestroyed()) {
    // ⚠⚠ RELOAD when the window is already on this route — loading the same
    // URL again no longer does. Up to Electron 31 (Chromium 126) `loadURL`
    // of the page's own `#fragment` URL was a full reload; Electron 44 makes
    // it a same-document navigation (measured: no did-finish-load, one
    // did-navigate-in-page, page state intact), and with the hash unchanged
    // no `hashchange` fires either. That is exactly the failed-sign-in path:
    // handleDeepLink() records the failure and calls openShell('/connect') on
    // a window that IS on /connect, so the page kept its old text and "that
    // link was from an earlier attempt" / "this code cannot be used again"
    // never appeared. signin-retry-e2e.mjs caught it (red on 44, green on 31).
    const target = `app://shell/#${route}`;
    if (shellWindow.webContents.getURL() === target) shellWindow.webContents.reload();
    else void shellWindow.loadURL(target);
    shellWindow.setTitle(title);
    focusWindow(shellWindow);
    return;
  }
  shellWindow = new BrowserWindow({
    width,
    height,
    title,
    icon: ICON_PATH,
    autoHideMenuBar: true,
    // The sign-in window had no ground at all, so it opened as Electron's
    // default white and then repainted — on the product's FIRST screen.
    show: false,
    backgroundColor: windowGround(),
    webPreferences: { preload: preload('preload-shell.cjs'), contextIsolation: true, sandbox: true },
  });
  shellWindow.once('ready-to-show', () => showWindow(shellWindow));
  shellWindow.on('closed', () => {
    shellWindow = null;
  });
  void shellWindow.loadURL(`app://shell/#${route}`);
}

function openMainWindow(): void {
  if (mainWindow && !mainWindow.isDestroyed()) {
    showWindow(mainWindow);
    focusWindow(mainWindow);
    return;
  }
  mainWindow = new BrowserWindow({
    width: 1280,
    height: 820,
    minWidth: 720,
    minHeight: 520,
    title: 'filex',
    icon: ICON_PATH,
    autoHideMenuBar: true,
    // ⚠ Both of these are about the first second of the app's life. Electron
    // paints a window WHITE before the document has rendered, so on a dark
    // desktop the app opened as a white rectangle and then repainted — and the
    // window appeared before the explorer had drawn a single row, which is what
    // made "Connecting…" the first thing anyone saw. Show it once it has
    // something to show, on a ground that matches the app.
    show: false,
    // ⚠ Was `nativeTheme.shouldUseDarkColors ? '#14181d' : '#ffffff'` — which
    // asked the OS a question the PRODUCT answers (somebody on a light desktop
    // who picked Dark opened onto a white flash), and whose dark value was not
    // a background in this product at all: #14181d was the old shell's text
    // colour. See windowGround().
    backgroundColor: windowGround(),
    // yeni-pencere:v1 — frameless: the native OS caption is gone; the app page
    // draws its own slim title bar with our minimize/maximize/close (Win/Linux),
    // or leaves room for the native traffic lights (macOS). See app.html.
    ...docWindowChrome(),
    webPreferences: { preload: preload('preload-app.cjs'), contextIsolation: true, sandbox: true },
  });
  mainWindow.once('ready-to-show', () => showWindow(mainWindow));
  // The account's language may have been changed on another surface (the web
  // panel, another computer): read it again when the window comes forward, at
  // most once a minute.
  mainWindow.on('focus', () => {
    void syncAccountLocale({ throttleMs: 60_000 });
    // An app installed on a server while the window was behind others.
    void refreshAppKinds({ maxAgeMs: APP_KINDS_FOCUS_MS });
  });

  // Closing the window parks the app in the tray instead of killing it. A sync
  // client that stops syncing the moment its window is shut is not a sync
  // client — this is the behaviour every file-sync app has.
  mainWindow.on('close', (e) => {
    if (!quitting && state.runInBackground) {
      e.preventDefault();
      mainWindow?.hide();
      // A "Send to filex" question nobody can see any more is not waiting for
      // an answer: the next one starts with its own files only.
      mainWindow?.webContents.send('send:withdraw');
    }
  });
  mainWindow.on('closed', () => {
    mainWindow = null;
    // Without the background the window goes and, on a Mac, the app stays: a
    // question closed with it is a Cancel here too, not one for the next window.
    sendTray.clear();
    sendPlans.clear();
  });
  // External links belong in the browser, not in a window with a token in it.
  mainWindow.webContents.setWindowOpenHandler(({ url }) => {
    openOutward(url, mainWindow);
    return { action: 'deny' };
  });

  // ⚠ A plain <a href> — the preview modal's download button is one — navigates
  // this window. Without this guard the whole app is replaced by whatever that
  // URL returns, and there is no back button to come home with: the file
  // manager simply becomes a JSON error page.
  mainWindow.webContents.on('will-navigate', (e, url) => {
    if (url.startsWith(APP_ORIGIN)) return;
    e.preventDefault();
    openOutward(url, mainWindow);
  });

  void mainWindow.loadURL(START_URL);
}

/** Shows whichever surface matches the current state. */
function route(): void {
  if (activeAccount(state)) openMainWindow();
  else openShell('/connect', 'filex - Connect');
}

// ─────────────────────── native notifications ───────────────────────
//
// ⚠ The DESTINATION of a click is not decided here. It is resolved by
// packages/core/src/lib/notificationTarget.ts — the same module the browser bell uses —
// and handed to the page as a structured destination. That is what stops the
// desktop notification from opening one place while the bell opens another.

// ────────────── the count, on the icon ──────────────
//
// Rule 3, docs/NOTIFICATIONS.md → "The bell, and who can reach it": *the count
// lives ON the icon* — in the explorer, in the desktop app, and on mobile when
// it comes; exact to 99 and `99+` above that; the SAME rule on every surface.
//
// ⚠⚠ The number goes on the app's own icons — the dock / taskbar and the
// tray — AND, since 2026-09-27, into the window: the explorer draws the web's
// bell in its header (`config.notifications`), and this poll hands it the
// same count (`notify:unread`) instead of the window asking the server a
// second time every 15 s. Before either, the app polled the bell, raised a
// toast, and then showed no trace that anything was waiting — a person who
// missed the toast had no way to learn they had 40 unread rows.
//
// ⚠ The `99+` ceiling is the WEB badge's, not this one's: it is about how
// much room a 16px circle has. macOS draws the number itself and is
// perfectly happy with 137, so `setBadgeCount` gets the real count
// (`unreadBadgeCount`) while the tray tooltip — which is text we lay out
// ourselves — gets the clamped label. One module decides both.

/** The last count we were told, per account id — so a rail switch shows the
 *  account in front of you rather than the one you left. */
let unreadByAccount: Record<string, number> = {};

function applyUnreadBadge(accountId: string, count: number): void {
  unreadByAccount = { ...unreadByAccount, [accountId]: count };
  paintUnread();
  // The window's bell (the explorer's header). The page keeps ONE subscriber
  // and ignores a count for an account it is not showing.
  mainWindow?.webContents.send('notify:unread', { accountId, count });
}

function paintUnread(): void {
  const acc = activeAccount(state);
  const count = acc ? (unreadByAccount[acc.id] ?? 0) : 0;
  try {
    // ⚠ Windows has no dock badge: `setBadgeCount` is a no-op there rather
    // than an error, and the tray tooltip below is what that platform reads.
    // Since Electron 44 the same holds on Linux: the one desktop that drew a
    // launcher badge was Unity, Electron dropped Unity support and the call
    // is macOS-only now — so Linux reads the tooltip too.
    app.setBadgeCount?.(unreadBadgeCount(count));
  } catch {
    /* a platform that will not take a badge still gets the tooltip */
  }
  paintTrayTip();
}

let lastTrayTip = '';

/**
 * The tray's tooltip: the pause, sync's state and the unread count, in ONE
 * sentence (sync-policy.ts trayTooltip). The pause used to be written by
 * refreshTray and overwritten the same moment by the unread count's own
 * tooltip, and sync was not in it at all.
 */
function paintTrayTip(): void {
  if (!tray) return;
  const acc = activeAccount(state);
  const count = acc ? (unreadByAccount[acc.id] ?? 0) : 0;
  const statuses = supervisor?.statuses() ?? [];
  const tip = trayTooltip(
    {
      paused: state.syncPaused === true,
      unreadLabel: unreadBadgeLabel(count),
      syncing: syncBusy(statuses),
      failing: statuses.some((st) => st.signedOut !== true && anyError(st)),
      drive: driveSays(),
    },
    { paused: trayText('pausedState'), syncing: trayText('syncingState'), failing: trayText('failingState') },
  );
  if (tip === lastTrayTip) return;
  lastTrayTip = tip;
  tray.setToolTip(tip);
}

function startNotifier(): void {
  if (notifier) return;
  notifier = new DesktopNotifier({
    account: () => {
      const acc = activeAccount(state);
      // A token the server refused is not asked again every 15 seconds —
      // until Reconnect clears the mark.
      return acc && !acc.signedOut ? { id: acc.id, serverUrl: acc.serverUrl, token: acc.token } : null;
    },
    enabled: () => state.notifications !== false,
    fetchRows: async (acc, limit) => {
      const url = serverUrl(acc.serverUrl, '/api/notifications');
      url.searchParams.set('unread', 'true');
      url.searchParams.set('limit', String(limit));
      // Panel pages too: onOpen below shows them in the browser.
      url.searchParams.set('targets', KNOWN_TARGETS);
      // ⚠ No language is named: the server says every row in the language
      // of the ACCOUNT (backend notify PersonLang) - the app's language is
      // the account's (src/account-locale.ts), and the toast says what the
      // phone and the web bell of the same person say. It may be a language
      // pack's, also one that has no `desktop.*` texts: the app's own windows
      // are English or Turkish then, its notifications are not.
      const res = await net.fetch(url.toString(), { headers: { Authorization: `Bearer ${acc.token}` } });
      // The status travels as a property: isUnauthorized() reads that, not
      // the wording.
      if (!res.ok) throw Object.assign(new Error(`server said ${res.status}`), { status: res.status });
      const body = (await res.json()) as { items?: NotificationRow[]; total?: number };
      const items = body.items ?? [];
      // ⚠ `total` is the count for `unread=true` — the unread count, which
      // the badge below needs and which this one request already carries.
      return { items, total: typeof body.total === 'number' ? body.total : items.length };
    },
    onUnread: (accountId, count) => applyUnreadBadge(accountId, count),
    // A clicked toast that goes somewhere marks its row read (DesktopNotifier
    // .clicked) — the same rule as the web's browser toast.
    markRead: async (acc, id) => {
      const url = serverUrl(acc.serverUrl, `/api/notifications/${encodeURIComponent(String(id))}/read`);
      const res = await net.fetch(url.toString(), {
        method: 'POST',
        headers: { Authorization: `Bearer ${acc.token}` },
      });
      if (!res.ok) throw Object.assign(new Error(`server said ${res.status}`), { status: res.status });
    },
    onUnauthorized: (accountId) => markSignedOut(accountId, 'the bell was refused twice in a row (HTTP 401)'),
    show: (row, text, onClick) => {
      if (!Notification.isSupported()) return;
      const n = new Notification({
        // ⚠ The server's words for the row (backend notify say.go), in the
        // account's language - the same the window's bell and a push
        // to the person's phone say. Nothing is composed here.
        title: text.title,
        // ⚠ A notification carries a name, a count and a target - never file
        // content, never a credential, never an encrypted item's name.
        body: text.body,
      });
      n.on('click', onClick);
      n.show();
    },
    onOpen: (accountId, dest) => {
      // ⚠ A share opens in the SYSTEM BROWSER. The app window is a file
      // manager pointed at one account with a bearer token; a public share
      // page is an anonymous web page, and loading it in here would replace
      // the app with a page it has no way back from.
      if (dest.kind === 'share') {
        const acc = state.accounts.find((a) => a.id === accountId);
        if (acc) void shell.openExternal(serverUrl(acc.serverUrl, `/s/${encodeURIComponent(dest.token)}`).toString());
        return;
      }
      // So does a page of the administrators' panel, a web console.
      if (dest.kind === 'admin') {
        const acc = state.accounts.find((a) => a.id === accountId);
        if (acc) void shell.openExternal(serverUrl(acc.serverUrl, notificationHref(dest, '/admin/')).toString());
        return;
      }
      // The window may be closed (running in the tray) — a notification the
      // user clicks has to be able to bring the app back, not silently do
      // nothing. openMainWindow() shows and focuses an existing one.
      openMainWindow();
      // A folder, the Trash view, an app's home view or a settings pane
      // (opensInWindow) — the
      // explorer carries it out in place (revealNotification); anything else
      // has nothing to open beyond the window.
      if (!opensInWindow(dest)) return;
      const send = () => mainWindow?.webContents.send('notify:open', { accountId, dest });
      if (mainWindow && mainWindow.webContents.isLoading()) {
        mainWindow.webContents.once('did-finish-load', send);
      } else {
        send();
      }
    },
    log: (msg, extra) => log('notify', msg, extra),
  });
  notifier.start();
}

// ─────────────────────────── tray ───────────────────────────

function buildTray(): void {
  if (tray) return;
  // Real artwork, downscaled for the tray. Falls back to an empty image rather
  // than crashing if the file is missing in some packaging layout.
  let img = nativeImage.createFromPath(ICON_PATH);
  img = img.isEmpty() ? nativeImage.createEmpty() : img.resize({ width: 16, height: 16 });
  tray = new Tray(img);
  refreshTray();
  tray.on('click', () => route());
}

/** Everything that has to follow a change to the account set: the tray label,
 *  and the credential injector — which is filtered on the signed-in origins and
 *  would otherwise keep serving the previous account's token. */
function accountsChanged(): void {
  refreshTray();
  wireWebRequest();
  // Another account on screen is another person's language (#191).
  void syncAccountLocale();
  // A new server's apps open their kinds from now on; a removed one's go
  // (refreshAppKinds reads only the accounts it has no fresh answer for).
  void refreshAppKinds({ maxAgeMs: APP_KINDS_REFRESH_MS });
}

/** The language the app draws: the ACTIVE ACCOUNT's (#191 - the app's
 *  language is the account's, src/account-locale.ts), the system's with
 *  nobody signed in or in a language the window does not draw. One resolver
 *  for the tray, the window and the explorer — three places deciding this for
 *  themselves is how a Turkish menu ends up on an English window. */
function spoken(): { own: 'en' | 'tr'; pack: PackLanguage | null } {
  const acc = activeAccount(state);
  const pack = acc ? packLanguages.get(acc.id) : undefined;
  // A pack without a word of the app's own changes nothing: a language those
  // from before 'desktop.*' add still draws the window as it did.
  if (pack && Object.keys(pack.strings).length) return { own: 'en', pack: withOwnTexts(pack) };
  return { own: uiLocaleFor(acc?.locale, app.getLocale()), pack: null };
}

/** The tag of `spoken()`: 'en', 'tr', or the pack's. */
function effectiveLocale(): string {
  const { own, pack } = spoken();
  return pack?.code ?? own;
}

/** The app's own texts from each account's server (src/pack-language.ts), kept
 *  in a file of their own for a start without the server. */
const packLanguages = new Map<string, PackLanguage>();
const packLanguagesFile = (): string => path.join(app.getPath('userData'), 'languages.json');
/** And the explorer's whole table, a file per account (src/explorer-language.ts). */
const explorerLanguagesDir = (): string => path.join(app.getPath('userData'), 'explorer-languages');

/** A disk that refuses costs the language of a start without the server, nothing else. */
function onExplorerLanguages(what: () => void): void {
  try {
    what();
  } catch (e) {
    log('app', 'the explorer\'s language could not be kept', String((e as Error)?.message ?? e));
  }
}

function loadPackLanguages(): void {
  try {
    const kept = JSON.parse(fs.readFileSync(packLanguagesFile(), 'utf8')) as Record<string, unknown>;
    for (const acc of state.accounts) {
      const lang = asLanguage(kept[acc.id]);
      if (lang) packLanguages.set(acc.id, lang);
    }
  } catch {
    /* none kept yet, or not readable: the next answer of the server writes it */
  }
  onExplorerLanguages(() => forgetOtherLanguages(explorerLanguagesDir(), state.accounts.map((a) => a.id)));
}

/** Read the language the app speaks with this account, and draw it if it moved. */
async function syncPackLanguage(acc: Account): Promise<void> {
  const read = async (where: string): Promise<unknown> => {
    try {
      const res = await net.fetch(serverUrl(acc.serverUrl, where).toString(), {
        headers: { Accept: 'application/json' },
        signal: AbortSignal.timeout(10_000),
      });
      // A server older than what is asked has none of it.
      if (res.status === 404) return {};
      return res.ok ? await res.json() : null;
    } catch {
      return null;
    }
  };
  const asked = acc.locale ?? '';
  const answer = await readPackLanguage(read, asked, app.getPreferredSystemLanguages());
  // Removed, or its language changed, while the server was asked.
  if (!answer || !state.accounts.includes(acc) || (acc.locale ?? '') !== asked) return;
  onExplorerLanguages(() => keepExplorerLanguage(explorerLanguagesDir(), acc, asExplorerLanguage(answer.pack)));
  const lang = answer.app;
  if (JSON.stringify(packLanguages.get(acc.id)) === JSON.stringify(lang)) return;
  packLanguages.set(acc.id, lang);
  keepPackLanguages();
  languageChanged();
}

function keepPackLanguages(): void {
  fs.promises.writeFile(packLanguagesFile(), JSON.stringify(Object.fromEntries(packLanguages))).catch((e: unknown) => {
    log('app', 'the language could not be kept', String((e as Error)?.message ?? e));
  });
}

/** The app's words moved: the tray, and every window (it reads its state again). */
function languageChanged(): void {
  refreshTray();
  for (const w of BrowserWindow.getAllWindows()) w.webContents.send('sync:changed');
}

/** users.locale of an account, from the server; null when it could not be read. */
async function readAccountLocale(acc: Account): Promise<string | null> {
  try {
    const res = await net.fetch(serverUrl(acc.serverUrl, '/api/auth/me').toString(), {
      headers: { Authorization: `Bearer ${acc.token}`, Accept: 'application/json' },
    });
    if (!res.ok) return null;
    return accountLocaleOf(await res.json());
  } catch {
    return null;
  }
}

/**
 * Sets an account's language ON THE SERVER: the desktop surface's preference
 * document with `locale` (the server mirrors it into users.locale, which the
 * web panel, every notification and the sync engine read). GET first - the
 * PUT replaces the whole document. true when the server took it.
 */
async function writeAccountLocale(acc: Account, code: string): Promise<boolean> {
  const url = serverUrl(acc.serverUrl, '/api/me/prefs');
  url.searchParams.set('surface', 'desktop');
  const auth = { Authorization: `Bearer ${acc.token}`, Accept: 'application/json' };
  try {
    const got = await net.fetch(url.toString(), { headers: auth });
    if (!got.ok) return false;
    const body = JSON.stringify(prefsWithLocale(await got.json(), code));
    const put = await net.fetch(url.toString(), {
      method: 'PUT',
      headers: { ...auth, 'Content-Type': 'application/json' },
      body,
    });
    return put.ok;
  } catch {
    return false;
  }
}

/**
 * The account's language arrived (or changed): remember it, relabel the tray
 * and every window, and restart that account's watchers - the sync engine,
 * started without `--lang`, says its messages in the account's language as
 * it read it at start (backend cmd/filex syncevents.go).
 */
function applyAccountLocale(acc: Account, lang: string): void {
  const was = acc.locale;
  if (was === lang) return;
  const uiBefore = effectiveLocale();
  acc.locale = lang;
  saveState(state);
  // The pack of the language before is not this one's.
  packLanguages.delete(acc.id);
  onExplorerLanguages(() => forgetExplorerLanguage(explorerLanguagesDir(), acc.id));
  void syncPackLanguage(acc);
  if (effectiveLocale() !== uiBefore) {
    refreshTray();
    assertSendMenu();
  }
  for (const w of BrowserWindow.getAllWindows()) w.webContents.send('sync:changed');
  // A first read (nothing cached yet) changes nothing the engine said: it
  // read the same account language itself when it started.
  if (was !== undefined) {
    log('sync', 'account language changed; restarting its watchers', { account: acc.id, lang });
    supervisor?.stop(acc.id);
    void refreshPairs();
  }
}

let accountLocaleReadAt = 0;

/** Read the active account's language again (start, a switch, a focus). */
async function syncAccountLocale(opts: { throttleMs?: number } = {}): Promise<void> {
  const acc = activeAccount(state);
  if (!acc || acc.signedOut) return;
  if (opts.throttleMs && Date.now() - accountLocaleReadAt < opts.throttleMs) return;
  accountLocaleReadAt = Date.now();
  let lang = await readAccountLocale(acc);
  if (lang === null) return;
  // An older install's pinned language goes to its account once (pinToAdopt).
  const adopt = pinToAdopt(state.locale, lang);
  if (adopt && (await writeAccountLocale(acc, adopt))) lang = adopt;
  if (state.locale !== 'system') {
    state.locale = 'system';
    saveState(state);
  }
  if (acc.locale === lang) void syncPackLanguage(acc);
  else applyAccountLocale(acc, lang);
}

/** What the drives are doing, in words for the tray; null for nothing. */
function driveSays(): string | null {
  const s = drives?.summary();
  if (s?.stuck) return trayText('driveStuck', { n: String(s.stuck) });
  if (s?.uploading) return trayText('driveUploading', { n: String(s.uploading) });
  return null;
}

let lastDriveSays: string | null = null;

/** A drive changed: the window, the tray, and whether the computer may sleep. */
function drivesChanged(): void {
  mainWindow?.webContents.send('drive:changed');
  keepAwake();
  const says = driveSays();
  if (says === lastDriveSays) return;
  lastDriveSays = says;
  refreshTray();
}

/** While files are being moved the machine does not idle-sleep; the moment none
 *  is, it may again. See src/power.ts. */
function keepAwake(): void {
  sleepGuard?.update(syncBusy(supervisor?.statuses() ?? []) || (drives?.summary().uploading ?? 0) > 0);
}

/** Opens the window on App settings. */
function openSettings(): void {
  route();
  // ⚠ A window the app started hidden (the login item) is only now loading,
  // and a message sent before its page listens is lost: the explorer opened
  // instead of Settings. Sent once it has loaded.
  const wc = mainWindow?.webContents;
  if (!wc) return;
  if (wc.isLoading()) wc.once('did-finish-load', () => wc.send('app:open-settings'));
  else wc.send('app:open-settings');
}

/** The tray's own strings. Tiny on purpose: the window has the real catalogue,
 *  and duplicating it into the main process would be two tables to keep in
 *  step. Anything not listed here has no business being in a tray menu. */
const TRAY_STRINGS: Bilingual = {
  signedOut: ['Not signed in', 'Giriş yapılmadı'],
  open: ['Open filex', "filex'i aç"],
  signedOutSuffix: ['signed out', 'oturum kapalı'],
  pause: ['Pause sync', 'Eşitlemeyi duraklat'],
  resume: ['Resume sync', 'Eşitlemeyi sürdür'],
  pausedState: ['sync paused', 'eşitleme duraklatıldı'],
  syncingState: ['syncing…', 'eşitleniyor…'],
  failingState: ['a folder could not be synced - see App settings', 'bir klasör eşitlenemedi - Uygulama ayarları’na bak'],
  driveUploading: ['uploading from the drive: {n}', 'sürücüden yükleniyor: {n}'],
  driveStuck: ['not on the server yet: {n} - see App settings', 'henüz sunucuda değil: {n} - Uygulama ayarları’na bak'],
  updateReady: ['Update {v} ready - installs itself (or now)', '{v} güncellemesi hazır - kendiliğinden kurulur (ya da şimdi)'],
  settings: ['App settings…', 'Uygulama ayarları…'],
  quit: ['Quit filex', "filex'ten çık"],
};

function trayText(key: string, vars: Record<string, string> = {}): string {
  return bilingual('tray', TRAY_STRINGS, key, spoken(), vars);
}

function refreshTray(): void {
  if (!tray) return;
  const acc = activeAccount(state);
  const paused = state.syncPaused === true;
  // The tray icon is often all there is on screen: a paused client has to be
  // recognisable from it without opening anything (paintTrayTip, below via
  // paintUnread).
  // ⚠ The badge follows the ACTIVE account, and every caller of this function
  // is a moment the active one may just have changed (boot, a rail switch, a
  // sign-out). Repainting here keeps the number on the icon the number for the
  // server in front of you rather than for the one you left.
  paintUnread();
  tray.setContextMenu(
    Menu.buildFromTemplate([
      {
        label: acc
          ? `${acc.email} - ${new URL(acc.serverUrl).host}${acc.signedOut ? ` (${trayText('signedOutSuffix')})` : ''}`
          : trayText('signedOut'),
        enabled: false,
      },
      { type: 'separator' },
      { label: trayText('open'), click: () => route() },
      ...(lastDriveSays ? [{ label: lastDriveSays, click: openSettings }] : []),
      {
        label: trayText(paused ? 'resume' : 'pause'),
        click: () => void setSyncPaused(!paused).catch((e) => log('sync', 'pause failed', String(e))),
      },
      // The update installs itself — while you are away, or when you quit. This
      // line is for the person who would rather have it now than later, so it
      // says what will happen either way; it is not a prompt to act on.
      ...(updateState.status === 'ready'
        ? [{
            label: trayText('updateReady', { v: updateState.version ?? '' }),
            click: () => void applyUpdateQuietly({ ask: true }),
          }]
        : []),
      {
        label: trayText('settings'),
        click: openSettings,
      },
      { type: 'separator' },
      {
        label: trayText('quit'),
        click: () => {
          quitting = true;
          app.quit();
        },
      },
    ]),
  );
}

// ─────────────────────────── deep link ───────────────────────────

/** Finishes an authorization. THROWS on failure so a caller that has a UI (the
 *  manual code box) can show the reason inline instead of behind a modal. */
async function completeAuth(state_: string, code: string): Promise<void> {
  if (!pendingAuth) throw new Error('no sign-in is waiting - start again');
  // ⚠ Before the exchange, not at saveState: the exchange spends the one-time
  // code, and a token fetched only to be refused storage would also sit in
  // this process's state as a signed-in account until the app quits.
  const k = keychain();
  if (k !== 'ok') throw keychainRefusal(k);
  const attempt = pendingAuth;
  const { token, email } = await exchangeCode(attempt, state_, code);
  // Only clear the attempt once it actually worked: a mistyped code must leave
  // the user able to try again rather than sending them back to the start.
  pendingAuth = null;
  signInFailure = null;
  const { account, existed } = signIn(state, {
    serverUrl: attempt.serverUrl,
    email,
    token,
    ...(attempt.insecureSkipTLSVerify ? { insecureSkipTLSVerify: true } : {}),
  });
  saveState(state);
  accountsChanged();
  // ⚠ Signing in again to an account this computer already has keeps its id,
  // pairs and filex folder and replaces only the token — and its watcher was
  // started with the OLD token in its environment. reconcile() only starts
  // watchers that are missing, so without this the replaced (often revoked)
  // token kept being used until the app restarted.
  if (existed) supervisor?.stop(account.id);
  // So do its drives, and those that went for want of a sign-in come back.
  if (existed) void drives?.signedIn(account.id);
  shellWindow?.close();
  const hadWindow = !!mainWindow && !mainWindow.isDestroyed();
  openMainWindow();
  if (existed && hadWindow) {
    // A reconnect: the window is showing the signed-out screen, or an explorer
    // built around the refused token. Start it over rather than patch it.
    mainWindow?.reload();
  } else {
    // ⚠ Tell the window. Adding a SECOND account happens in a different
    // window, and openMainWindow() only shows the existing one — it does not
    // reload it. Without this the new account was stored but the rail kept
    // showing one avatar until the app was restarted. Measured, not theorised.
    mainWindow?.webContents.send('sync:changed');
  }
  refreshTray();
  void refreshPairs();
}

/**
 * The server no longer accepts this account's token — it was revoked, or it
 * expired. Mark the account (stored, so a reboot does not retry it), stop
 * everything that uses the token, and say so ONCE.
 *
 * ⚠ What happened before: a watcher printing `HTTP 401` every 30 seconds, a
 * bell poll logging it every 15, a file view with only "Try again" on it — and
 * after a reboot, all of it again. While the mark is set the account has no
 * watcher (watcherAccounts) and no bell poll; the window offers Reconnect,
 * which signs in again in the browser and keeps the account's id, pairs and
 * filex folder (signIn clears the mark).
 */
function markSignedOut(accountId: string, why: string): void {
  const acc = state.accounts.find((a) => a.id === accountId);
  if (!acc || acc.signedOut) return;
  acc.signedOut = new Date().toISOString();
  log('auth', "the server no longer accepts this account's token; sync and the bell stop until Reconnect", {
    accountId,
    why,
  });
  try {
    saveState(state);
  } catch (e) {
    log('auth', 'could not store the signed-out mark', String((e as Error)?.message ?? e));
  }
  supervisor?.stop(accountId);
  refreshTray();
  // Its server's apps no longer open anything from this computer.
  settleAppKinds();
  for (const w of BrowserWindow.getAllWindows()) w.webContents.send('sync:changed');
  try {
    if (Notification.isSupported()) {
      const n = new Notification({
        title: syncText('signedOutTitle', { email: acc.email, host: new URL(acc.serverUrl).host }),
        body: syncText('signedOutBody'),
      });
      n.on('click', () => openMainWindow());
      n.show();
    }
  } catch {
    /* the notification is a courtesy; the window and Settings say it too */
  }
}

/**
 * OS-delivered deep link.
 *
 * ⚠⚠ A failure must NOT drop the person back on the server-address form
 * (issue #36). It used to — a modal, then `openShell('/connect')`, which
 * reloaded the sign-in page and threw away its waiting screen: no address to
 * copy, no code box, while the attempt was still pending here. The window now
 * comes back on the waiting screen of that same attempt with the reason on it
 * (src/signin-flow.ts decides what it shows); only when nothing is pending does
 * it show the server form.
 */
async function handleDeepLink(raw: string): Promise<void> {
  const parsed = parseAuthDeepLink(raw);
  if (!parsed) return;
  const pendingState = pendingAuth?.state ?? null;
  try {
    await completeAuth(parsed.state, parsed.code);
  } catch (err) {
    signInFailure = failureOf(pendingState, parsed.state, err);
    log('auth', 'a sign-in link did not finish', { kind: signInFailure.kind, detail: signInFailure.detail });
    openShell('/connect', 'filex - Connect');
  }
}

// ─────────────────────────── ipc ───────────────────────────

// ─────────────────────────── auto-update ───────────────────────────
//
// The app keeps itself current. A file manager that syncs folders in the
// background is exactly the kind of program nobody thinks to go and re-download
// — the desktop packages were being installed by hand, so every fix shipped
// only to whoever remembered to fetch it.
//
// The feed is a plain static directory on filex.sh, NOT the GitHub provider:
// the GitHub mirror of this repo is private, and that provider would need a
// token shipped inside the app to read its releases. The CLI's update manifest
// already lives on the same static site.
//
// Policy: the update happens BY ITSELF and the user never sees it — download
// quietly, install silently, come back in the tray. Nobody is asked to restart,
// and nobody is ever handed an installer window.
//
// ⚠⚠ The installer is only silent if we SAY so. `quitAndInstall()` defaults to
// `isSilent = false`, which runs the NSIS installer with its full wizard — that
// is what turned "your app updated itself" into "your app threw a setup screen
// at you", and it is why every call here passes (true, true): silent, then
// relaunch. The relaunch carries `--updated`, which starts us in the tray.
//
// When it happens: on quit (electron-updater does that for us), or — because
// this app lives in the tray for days at a time — once the machine has been
// idle for a while and no window is open. That is the Discord shape: it swaps
// itself out while you are away from the keyboard, not while you are typing.
//
// `FILEX_NO_UPDATE=1` turns the whole thing off (used by the E2E rig, which
// must not race a download).

const { autoUpdater } = electronUpdater;

/** Every window that is showing state gets the new state. */
function pushUpdateState(next: typeof updateState): void {
  updateState = next;
  for (const w of BrowserWindow.getAllWindows()) w.webContents.send('sync:changed');
}

// ─── builds that cannot swap themselves: honesty instead of a broken swap ───
//
// Two builds can never apply an update in place, for unrelated reasons:
//
//   • macOS without a Developer ID. Squirrel.Mac refuses to replace an app
//     that is not Developer-ID signed, and electron-updater only finds that
//     out AFTER the download: the check announced "version X installs itself
//     shortly", the download completed, the swap was refused — and the user
//     was left with a generic "could not check for updates". A permanent,
//     known limitation of the ad-hoc sealed build was being dressed up as a
//     transient error, on every check, forever.
//   • The Windows PORTABLE build. It is one self-extracting .exe, not an
//     installation: there is no NSIS install directory to differential-patch
//     and no Squirrel to hand the running copy over to. electron-updater would
//     download a whole installer and then have nowhere to put it — and running
//     that installer is precisely what somebody who chose the portable copy
//     said no to.
//
// Both take the same route, and it is the one the mac case established: the
// updater is never wired at all — nothing is downloaded that can never be
// applied — and the same check cadence (and the Settings button) instead reads
// the static feed directly and says the honest thing: a newer version exists,
// here is the download. Settings swaps its copy for the matching explanation
// rather than sitting in `status: 'checking'` forever.

const FEED_DIR_URL = 'https://filex.sh/desktop/';
// Per platform, because the feeds are separate files. Only the macOS and
// Windows names are reachable today (they are the two builds that cannot swap
// themselves); latest-linux.yml is named anyway rather than letting a future
// third case silently inherit the wrong filename.
const FEED_FILE =
  process.platform === 'darwin'
    ? 'latest-mac.yml'
    : process.platform === 'linux'
      ? 'latest-linux.yml'
      : 'latest.yml';
const FEED_URL = FEED_DIR_URL + FEED_FILE;

/** Why this build cannot update itself, or null when it can. Drives both the
 *  updater wiring and the words Settings uses. */
type ManualUpdateReason = 'macos-unsigned' | 'windows-portable';
let manualUpdates: ManualUpdateReason | null = null;

async function detectManualUpdates(): Promise<void> {
  if (!app.isPackaged) return;
  // ⚠ Checked before the mac branch and without touching the disk: a portable
  // copy is portable whether or not the folder beside it turned out to be
  // writable. Falling back to %APPDATA% for storage does not turn a
  // self-extracting .exe into something an installer can replace.
  if (portable.portable) {
    manualUpdates = 'windows-portable';
    return;
  }
  if (process.platform !== 'darwin') return;
  const out = await new Promise<string>((resolve) => {
    execFile('/usr/bin/codesign', ['-dv', app.getPath('exe')], (err, stdout, stderr) => {
      // codesign prints the signature details on stderr; an error still
      // carries them (or means no signature at all, which is also "manual").
      resolve(String(stderr || stdout || err?.message || ''));
    });
  });
  if (!/Developer ID Application/.test(out)) manualUpdates = 'macos-unsigned';
}

/** Numeric, segment-wise. Good for x.y.z; anything odd compares equal. */
function isNewerVersion(candidate: string, current: string): boolean {
  const a = candidate.split('.').map((n) => parseInt(n, 10) || 0);
  const b = current.split('.').map((n) => parseInt(n, 10) || 0);
  for (let i = 0; i < Math.max(a.length, b.length); i++) {
    if ((a[i] ?? 0) !== (b[i] ?? 0)) return (a[i] ?? 0) > (b[i] ?? 0);
  }
  return false;
}

/** The artifact THIS build's user should be handed: the disk image on macOS,
 *  the portable executable for a portable copy. Matched against the feed's own
 *  file list so a rename in electron-builder.yml cannot leave a dead link. */
function manualDownloadPattern(): RegExp {
  return manualUpdates === 'windows-portable'
    ? /^\s*-?\s*(?:url|path):\s*(\S*portable\S*\.exe)\s*$/im
    : /^\s*-?\s*(?:url|path):\s*(\S+\.dmg)\s*$/im;
}

/**
 * The portable artifact's filename, rebuilt from the same pieces
 * electron-builder.yml assembles it from (`${productName}-desktop-portable-
 * ${arch}.${ext}`).
 *
 * ⚠ Needed because the Windows feed does NOT list this file — measured:
 * electron-builder writes only the nsis installer into latest.yml, since that
 * is the artifact the updater would apply. Sending a portable user to the
 * installer is the one thing this build exists to avoid, so when the feed
 * names nothing usable the link is built here instead. scripts/portable-e2e
 * .mjs asserts this string against what the build actually produced, so a
 * rename breaks a test rather than somebody's download.
 */
const PORTABLE_ARTIFACT = `filex-desktop-portable-${process.arch}.exe`;

async function checkFeedForManualUpdate(): Promise<void> {
  pushUpdateState({ status: 'checking' });
  try {
    const res = await net.fetch(FEED_URL, { signal: AbortSignal.timeout(15_000) });
    if (!res.ok) throw new Error(`feed answered ${res.status}`);
    const yml = await res.text();
    const version = /^version:\s*(\S+)/m.exec(yml)?.[1];
    if (!version) throw new Error('feed carries no version');
    if (!isNewerVersion(version, app.getVersion())) {
      pushUpdateState({ status: 'current' });
      return;
    }
    // Hand the browser the artifact itself when the feed names one; the plain
    // downloads directory otherwise.
    // ⚠ The Windows feed lists the INSTALLER, and a portable user must not be
    // sent one — so a name that does not match is not used at all, and the
    // directory listing is the honest fallback.
    const named = manualDownloadPattern().exec(yml)?.[1]
      ?? (manualUpdates === 'windows-portable' ? PORTABLE_ARTIFACT : null);
    const url = named ? new URL(named, FEED_DIR_URL).toString() : FEED_DIR_URL;
    pushUpdateState({ status: 'manual', version, url });
  } catch (e) {
    pushUpdateState({ status: 'error', error: String((e as Error)?.message ?? e).slice(0, 200) });
  }
}

function wireAutoUpdate(): void {
  // Unpackaged runs have no updater metadata and would log an error on every
  // check; a machine told not to update must not phone home at all.
  if (!app.isPackaged || process.env.FILEX_NO_UPDATE === '1') return;

  // ⚠⚠ A store copy is the store's to update, and this file must not even
  // LOOK at the feed for one. electron-updater has no idea it is inside an
  // MSIX package or a Flatpak: it would download the NSIS installer (or a
  // .deb) and run it from inside the package — on Windows that installs a
  // second copy into the package's private AppData, invisible to Settings and
  // to the Store's own uninstall. See src/channel.ts.
  if (CURRENT_CHANNEL) {
    pushUpdateState({ status: 'store', url: storePageUrl(CURRENT_CHANNEL) });
    return;
  }

  if (manualUpdates) {
    // Same cadence as the real updater — but only ever LOOKING. No download
    // starts on a machine that cannot apply it.
    setTimeout(() => void checkFeedForManualUpdate(), 30_000);
    setInterval(() => void checkFeedForManualUpdate(), 6 * 60 * 60 * 1000);
    return;
  }

  autoUpdater.autoDownload = true;
  // ⚠ The install must happen on quit, not mid-session: the sync engine is a
  // child process moving files, and replacing the app under it is how a
  // half-copied file becomes somebody's only copy.
  autoUpdater.autoInstallOnAppQuit = true;
  autoUpdater.logger = null;

  autoUpdater.on('checking-for-update', () => pushUpdateState({ status: 'checking' }));
  autoUpdater.on('update-available', (i) => pushUpdateState({ status: 'available', version: i?.version }));
  autoUpdater.on('update-not-available', () => pushUpdateState({ status: 'current' }));
  autoUpdater.on('download-progress', (p) =>
    pushUpdateState({ status: 'downloading', percent: Math.round(p?.percent ?? 0), version: updateState.version }));
  autoUpdater.on('update-downloaded', (i) => {
    pushUpdateState({ status: 'ready', version: i?.version });
    refreshTray();
    watchForAQuietMoment();
  });
  // ⚠ Silent by design. No network, a feed that 404s, a machine behind a proxy
  // — none of that is the user's problem while the app itself works. The state
  // is recorded so Settings can say so if anyone looks.
  autoUpdater.on('error', (e) => pushUpdateState({ status: 'error', error: String(e?.message ?? e).slice(0, 200) }));

  const check = () => {
    autoUpdater.checkForUpdates().catch(() => {
      /* handled by the error event above */
    });
  };
  // Not at t=0: the first seconds after launch belong to the window and the
  // sync engine, and a machine that just woke up may not have a route yet.
  setTimeout(check, 30_000);
  setInterval(check, 6 * 60 * 60 * 1000);
}

/** How long the machine must be untouched before we swap the app underneath it.
 *  Ten minutes is "gone to a meeting", not "paused to read something". */
const IDLE_SECONDS_BEFORE_APPLY = 10 * 60;

let quietMomentTimer: ReturnType<typeof setInterval> | null = null;
let applying = false;

/**
 * Waits for a moment when applying the update costs the user nothing, then does
 * it — no prompt, no restart button, no installer window.
 *
 * Two conditions, and both matter:
 *   - the human is away (`powerMonitor.getSystemIdleTime()`), because the app
 *     disappears and comes back during the swap;
 *   - no window is open, because a window vanishing mid-look is the disruption
 *     this whole design exists to avoid.
 *
 * If neither ever happens, nothing is lost: electron-updater still installs
 * silently on quit. This only shortens the wait for an app that is never quit.
 */
function watchForAQuietMoment(): void {
  if (quietMomentTimer) return;
  quietMomentTimer = setInterval(() => {
    // ⚠ The engine counts as "someone": the swap stops every watcher, and an
    // idle machine with no window open is exactly what an overnight first sync
    // looks like. See quietMomentForUpdate (src/power.ts).
    const now = quietMomentForUpdate({
      ready: updateState.status === 'ready',
      applying,
      windowOpen: BrowserWindow.getAllWindows().some((w) => !w.isDestroyed() && w.isVisible()),
      idleSeconds: powerMonitor.getSystemIdleTime(),
      idleThreshold: IDLE_SECONDS_BEFORE_APPLY,
      syncBusy: syncBusy(supervisor?.statuses() ?? []),
      driveInUse: drives?.inUse() === true || Date.now() < driveBusyUntil,
    });
    if (now) void applyUpdateQuietly({ ask: false });
  }, 60_000);
}

/**
 * Installs the downloaded update and comes back in the tray.
 *
 * ⚠ The sync watchers are stopped first. They are child processes moving files;
 * replacing the binary under one mid-copy is how a half-written file becomes
 * somebody's only copy. They start again by themselves on the next launch.
 */
async function applyUpdateQuietly(o: { ask: boolean }): Promise<void> {
  if (applying) return;
  applying = true;
  // The drives' processes are the same binary, and hold what is written on them.
  if (!(await leaveDrives({ ask: o.ask, wait: true }))) {
    applying = false;
    driveBusyUntil = Date.now() + 30 * 60_000;
    return;
  }
  if (quietMomentTimer) {
    clearInterval(quietMomentTimer);
    quietMomentTimer = null;
  }
  supervisor?.stopAll();
  sleepGuard?.release();
  quitting = true;
  // (silent, relaunch) — see the ⚠⚠ note above: the defaults are (false, false),
  // which shows the installer and then leaves the app closed.
  autoUpdater.quitAndInstall(true, true);
}

// ─────────────────────────── start at login ───────────────────────────
//
// ⚠⚠ `app.setLoginItemSettings({ openAtLogin })` with nothing else registers
// `process.execPath`. In a PACKAGED app that is the installed executable and is
// correct; in a DEV run (`electron .`) it is
// node_modules/electron/dist/electron.exe — and a bare electron.exe with no
// project path opens Electron's own welcome window. Windows then keeps that
// command in HKCU\…\Run forever, long after the checkout it pointed at is gone.
// Measured on a real machine: `electron.app.Electron` →
// `C:\src\filex\node_modules\.pnpm\electron@31.7.7\…\electron.exe`, which is exactly
// what the user saw open at every sign-in.
//
// So: the login item is a packaged-only feature, the command is written out
// explicitly rather than implied, and it carries HIDDEN_FLAG — which is what
// makes the promise in the settings copy ("launches minimised to the tray")
// true instead of decorative.

/** The exact command the OS is asked to run — also the query key, because
 *  Windows' getLoginItemSettings only recognises an entry it is asked about
 *  with the SAME path and args it was created with. */
function loginItemSpec(): { path: string; args: string[] } {
  return { path: loginItemExecutable(process.env, process.execPath), args: [HIDDEN_FLAG] };
}

/** Linux has no login-item API in Electron; XDG autostart is the equivalent.
 *  Without this the toggle is dead on every Linux build — silently. */
function linuxAutostartFile(name = LINUX_AUTOSTART_NAME): string {
  return path.join(app.getPath('home'), '.config', 'autostart', name);
}

function setLinuxAutostart(on: boolean): void {
  const file = linuxAutostartFile();
  if (!on) {
    try {
      fs.rmSync(file, { force: true });
    } catch {
      /* nothing to remove */
    }
    return;
  }
  const { path: exe, args } = loginItemSpec();
  const body = [
    '[Desktop Entry]',
    'Type=Application',
    'Name=filex',
    'Comment=Keep your folders in sync',
    `Exec="${exe}" ${args.join(' ')}`,
    'Terminal=false',
    'X-GNOME-Autostart-enabled=true',
    '',
  ].join('\n');
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, body, 'utf8');
}

/** Whether this run can have a login item at all: a dev run refuses to write
 *  one (it could only register the bare electron binary — see above). */
function loginItemSupported(): boolean {
  return app.isPackaged || process.platform === 'linux';
}

/** What the OS says about our login item right now. */
function loginItemReport(): LoginItemReport {
  if (process.platform === 'linux') {
    return { platform: 'linux', autostartFile: fs.existsSync(linuxAutostartFile()) };
  }
  if (!app.isPackaged) return { platform: process.platform };
  const s = app.getLoginItemSettings(loginItemSpec());
  return {
    platform: process.platform,
    openAtLogin: s.openAtLogin,
    executableWillLaunchAtLogin: s.executableWillLaunchAtLogin,
    launchItems: s.launchItems,
    status: s.status,
  };
}

/** True when the OS will actually launch this app at the next sign-in — read
 *  back from the OS, never from our own intent. See src/login-item.ts for why
 *  that is not `openAtLogin` on Windows. */
function loginItemActive(): boolean {
  return osWillLaunch(loginItemReport());
}

/** ⚠ Called from the Settings switch ONLY. Startup never writes the login
 *  item — see reconcileLoginItem(). */
function setLoginItem(on: boolean): void {
  // ⚠ The Store package has nowhere to write one: a Run value set from inside
  // an MSIX package lands in the package's private registry hive, where the
  // shell never looks (electron/electron#42016). Its login item is the
  // startup task declared in build/appx-extensions.xml, switched on and off in
  // Windows Settings — which is where Settings sends the user instead.
  if (CURRENT_CHANNEL === 'msstore') return;
  if (process.platform === 'linux') {
    setLinuxAutostart(on);
    return;
  }
  // A dev run must not write a login item at all: the only command it could
  // write is the one described above.
  if (!app.isPackaged) return;
  app.setLoginItemSettings(loginItemWrite(on, process.platform, loginItemSpec()));
}

/**
 * At startup the PREFERENCE follows the OS — never the other way round.
 *
 * ⚠ This used to be "re-assert the login item whenever the preference is on",
 * so an install that had moved kept working — and so did a client the user had
 * disabled in Task Manager or removed from the OS list: it came back, with its
 * sync, at the next sign-in. Whoever switched it off out there meant it. If the
 * OS will no longer launch us, the switch in Settings goes off to match, and
 * nothing is written; turning it back on is one click, and that click is the
 * only thing that writes a login item.
 */
function reconcileLoginItem(): void {
  // The Store copy's login item belongs to Windows alone (see setLoginItem);
  // there is no preference of ours to reconcile with it.
  if (CURRENT_CHANNEL === 'msstore') return;
  const report = loginItemReport();
  const keep = preferenceAfterStartup(state.launchAtLogin, loginItemSupported(), report);
  if (keep === state.launchAtLogin) return;
  log('login', 'the OS will not start filex at sign-in any more; the preference follows it', report);
  state.launchAtLogin = keep;
  try {
    saveState(state);
  } catch (e) {
    log('login', 'could not store the preference', String((e as Error)?.message ?? e));
  }
}

/**
 * The desktop app was the package `filex` until 0.43.x and is `filex-app`
 * since (src/channel.ts → LINUX_APP_NAME). Two things the user set up under
 * the old name would otherwise be lost without a word, at the first start of
 * the renamed app:
 *
 *   - "Start when I sign in": `~/.config/autostart/filex.desktop` pointed at
 *     the old binary and is not the file the app looks for any more — the
 *     switch would read off and turn itself off (reconcileLoginItem). Moved
 *     when it is ours (login-item.ts → legacyAutostartAction), left alone
 *     when it is not.
 *   - "Make filex the default": `mimeapps.list` names `filex.desktop`, which
 *     left with the old package; a desktop skips a default whose entry is
 *     gone. Retargeted to the new entry — only once no `filex.desktop` exists
 *     anywhere a desktop looks, so an entry that is still installed (a
 *     different program's) keeps what the user gave it.
 *
 * ⚠ Linux packages only (not a dev run, which would point the entry at the
 * Electron binary; not a snap or Flatpak, which never had the old name and
 * cannot reach the host's files), and never in a test run (ders #274).
 */
function migrateLegacyLinuxNames(): void {
  if (process.platform !== 'linux' || !app.isPackaged || process.env.FILEX_NO_BROWSER === '1') return;
  if (linuxSandbox(CURRENT_CHANNEL)) return;
  const legacy = linuxAutostartFile(LEGACY_LINUX_AUTOSTART_NAME);
  if (!process.env.APPIMAGE) {
    const home = app.getPath('home');
    const dataDirs = [
      process.env.XDG_DATA_HOME || path.join(home, '.local', 'share'),
      ...(process.env.XDG_DATA_DIRS || '/usr/local/share:/usr/share').split(':'),
    ].filter(Boolean);
    const stillInstalled = dataDirs.some((d) => fs.existsSync(path.join(d, 'applications', LEGACY_LINUX_DESKTOP_ENTRY)));
    const list = path.join(process.env.XDG_CONFIG_HOME || path.join(home, '.config'), 'mimeapps.list');
    try {
      const next = stillInstalled ? null : retargetMimeapps(fs.readFileSync(list, 'utf8'), LEGACY_LINUX_DESKTOP_ENTRY, LINUX_DESKTOP_ENTRY);
      if (next != null) {
        fs.writeFileSync(`${list}.filex-tmp`, next, 'utf8');
        fs.renameSync(`${list}.filex-tmp`, list);
        log('login', 'mimeapps.list: defaults that named the pre-rename entry now name the new one', { from: LEGACY_LINUX_DESKTOP_ENTRY, to: LINUX_DESKTOP_ENTRY });
      }
    } catch {
      /* no mimeapps.list, or unreadable: nothing of ours to carry over */
    }
  }
  let content: string | null = null;
  try {
    content = fs.readFileSync(legacy, 'utf8');
  } catch {
    return;
  }
  const action = legacyAutostartAction(content);
  if (action === 'leave') return;
  try {
    if (action === 'move' && !fs.existsSync(linuxAutostartFile())) setLinuxAutostart(true);
    fs.rmSync(legacy, { force: true });
    log('login', `the pre-rename autostart entry was ${action === 'move' ? 'moved' : 'removed (it was switched off)'}`, { from: legacy });
  } catch (e) {
    log('login', 'could not carry over the pre-rename autostart entry', String((e as Error)?.message ?? e));
  }
}

/**
 * Accounts whose local filex folder is being moved (sync:setRoot). Their
 * watcher is stopped for the move and none is started until it ends — see
 * WatchGate.moving — and their folders say "moving".
 */
const rootMoves = new Set<string>();

/** Accounts whose watcher is stopped while one of their folders is taken out
 *  of sync (removeSyncedFolder): none is started until that has ended. */
const folderRemovals = new Set<string>();

/** The engine's reason for refusing the last window Settings asked for (its
 *  sentence, `filex sync window --json`), until a window is accepted. */
let syncWindowProblem: string | null = null;

/**
 * In the snap, with no usable keychain: whether snapd says the keyring plug
 * (`password-manager-service`) is connected (src/snap-plugs.ts). Asked once
 * at start - the keychain is chosen at start too, so connecting the plug
 * means a restart either way - and `state:get` waits for the answer, so the
 * sign-in window's first drawing already has it.
 */
let keyringPlug: PlugState = 'unknown';
let keyringPlugAsked: Promise<void> = Promise.resolve();

function publicState() {
  const keychainNow = keychain();
  const keychainAdviceNow = keychainAdvice(keychainNow, process.platform, CURRENT_CHANNEL, keyringPlug);
  return {
    rootMoving: [...rootMoves],
    accounts: state.accounts.map(({ token, ...rest }) => rest), // never hand the token to a renderer
    activeId: state.activeId,
    // Pairings come from the CLI's own state file, not from a copy kept here.
    // Two records of what is paired is two records that can disagree, and the
    // one the engine reads would win silently.
    syncFolders: knownPairs.map((p) => ({
      id: p.id,
      accountId: p.account ?? '',
      remotePath: p.remote,
      localPath: p.local,
      enabled: !p.paused,
      // A Files On-Demand folder (Windows): the account's filex folder shown
      // in File Explorer. Another copy of filex on this computer may own it
      // (engineCopy): then this one only shows it.
      onDemand: p.on_demand === true,
      onDemandOther: p.on_demand === true && !!p.on_demand_by && p.on_demand_by !== engineCopy(process.platform, CURRENT_CHANNEL, portableMode().portable),
      // Items the engine is holding for a decision (0 = nothing to decide).
      held: heldItems(p),
      // What to say under this folder — decided in src/sync-policy.ts, so
      // the page only turns it into words.
      view: folderView({
        pairId: p.id,
        paused: state.syncPaused === true,
        signedOut: !!state.accounts.find((a) => a.id === p.account)?.signedOut,
        moving: rootMoves.has(p.account ?? ''),
        status: supervisor?.statuses().find((st) => st.accountId === p.account) ?? null,
        now: Date.now(),
      }),
    })),
    syncStatuses: supervisor?.statuses() ?? [],
    // Files On-Demand (Windows only; null elsewhere): offered, or why not.
    onDemand: onDemandOffer(),
    // Bandwidth limits and the sync window, with the presets Settings offers
    // (one list, here, rather than a copy in the page).
    limitDownKiB: normLimit(state.limitDownKiB),
    limitUpKiB: normLimit(state.limitUpKiB),
    syncWindow: storedWindow(state.syncWindow),
    // The engine's words when it refused the window asked for (null: none).
    syncWindowProblem,
    limitPresets: LIMIT_PRESETS_KIB,
    windowPresets: WINDOW_PRESETS,
    syncEngine: cliPath() ? 'bundled' : 'missing',
    runInBackground: state.runInBackground,
    launchAtLogin: state.launchAtLogin,
    locale: state.locale,
    // The active account's language as the server said it ('' = none, or not
    // read yet) - the app's language (#191); effectiveLocale is how this
    // window draws it.
    accountLocale: activeAccount(state)?.locale ?? '',
    notifications: state.notifications !== false,
    syncPaused: state.syncPaused === true,
    // The sign-in waiting in the browser. The URL carries the state and the
    // challenge HASH only — no secret (see auth:begin).
    pendingAuth: pendingAuth ? { serverUrl: pendingAuth.serverUrl, authUrl: pendingAuth.authUrl } : null,
    // ⚠ What the sign-in window DRAWS. The page keeps nothing of its own, so a
    // reload (the tray, the Dock, a second launch, a failed link) comes back on
    // the same screen (issue #36, src/signin-flow.ts).
    signIn: signInView(
      pendingAuth ? { serverUrl: pendingAuth.serverUrl, authUrl: pendingAuth.authUrl } : null,
      signInFailure,
    ),
    // The language the window draws (the account's, else the system's), so
    // the window does not re-derive it and disagree with the tray.
    effectiveLocale: effectiveLocale(),
    // A language pack's texts for the windows and its direction; none in the
    // two languages the pages draw themselves.
    packStrings: spoken().pack?.strings ?? {},
    rtl: spoken().pack?.rtl === true,
    // Chromium keeps its answer for the life of the process (src/tls-trust.ts):
    // Settings says so while it is not what the switches say.
    tlsRestartNeeded: certAnswers.stale(skippedHosts(state, null)).length > 0,
    // The certificate switch's words, one table for both pages.
    tlsWords: Object.fromEntries(
      Object.keys(TLS_WORDS).map((k) => [k, bilingual('certificate', TLS_WORDS, k, spoken())]),
    ),
    // What the OS actually did with the request, not what we asked for. Login
    // items are refused often enough (policy, sandboxing, a user unticking it
    // elsewhere) that reporting our own intent back would be a lie.
    launchAtLoginEffective: loginItemActive(),
    // A dev run deliberately refuses to write one (see setLoginItem), and the
    // settings panel has to say WHY rather than show a switch that does nothing.
    launchAtLoginSupported: loginItemSupported(),
    // The Store copy's login item is a startup task Windows switches, not a
    // switch of ours — Settings shows a way there instead (see setLoginItem).
    launchAtLoginInOsSettings: CURRENT_CHANNEL === 'msstore',
    // Which store updates this copy, if any: Settings names it.
    updateChannel: CURRENT_CHANNEL,
    // Whether an account may be stored at all, and if not what to do about it
    // (src/keychain.ts). Anything but 'ok' and the sign-in window explains it
    // instead of starting a sign-in it would have to throw away.
    keychain: keychainNow,
    keychainAdvice: keychainAdviceNow,
    // The exact command for a snap whose keyring plug is not connected (its
    // name comes from snapd, not from us); null for every other advice.
    keychainCommand: keychainCommand(keychainAdviceNow, process.env),
    // Another copy of filex on this computer: the Store copy found the
    // filex.sh copy ('direct'), or a .deb/.rpm/AppImage copy found the snap
    // ('snap'). Settings says so and how to remove one (src/channel.ts →
    // otherCopyOf).
    otherCopy: otherCopyOf(CURRENT_CHANNEL, process.platform, process.env, (p) => fs.existsSync(p)),
    appVersion: app.getVersion(),
    update: updateState,
    // Set on a build that can never apply an update in place — an ad-hoc
    // sealed macOS app, or the Windows portable .exe. Settings swaps its
    // "updates itself" copy for the honest download story when this is set,
    // and `updateManualReason` picks WHICH honest story.
    updateManualOnly: manualUpdates !== null,
    updateManualReason: manualUpdates,
    // Where this copy keeps its files, and whether it managed to keep them
    // next to itself. Only a portable build has anything to say here.
    portable: portable.portable
      // ⚠ Asked of Electron, not of our own intent: this is where files are
      // ACTUALLY going, which is the only version of it worth showing.
      ? { dataDir: app.getPath('userData'), besideExe: portable.dataDir !== null }
      : null,
  };
}

/** Cache of the CLI's pairs, refreshed whenever they change. Reading the file
 *  through the CLI on every IPC call would fork a process per keystroke. */
let knownPairs: Pair[] = [];
/** The list was read at least once: until then an empty one says nothing. */
let pairsRead = false;

async function refreshPairs(): Promise<void> {
  // A watcher that was already running cannot reach a folder opened since.
  if (folderAccess?.takeNews()) for (const acc of state.accounts) supervisor?.stop(acc.id);
  // A list that could not be read is not an empty one: the folders stay on
  // screen as they were (sync-policy.ts watchersWanted says the same to the
  // supervisor).
  knownPairs = await readPairs().then((p) => {
    pairsRead = true;
    return p;
  }, () => knownPairs);
  // Paused hands the supervisor no accounts: every watcher stops and none
  // starts — at launch too. See watcherAccounts().
  await supervisor?.reconcile(
    watcherAccounts(state.accounts, {
      paused: state.syncPaused === true,
      moving: new Set([...rootMoves, ...folderRemovals]),
      onDemand: new Set(knownPairs.filter((p) => p.on_demand).map((p) => p.account ?? '')),
    }),
    (id) => state.accounts.find((a) => a.id === id)?.token ?? null,
  );
}

/**
 * The limits and window every watcher is started with.
 *
 * ⚠ No language (#191): the engine is started without `--lang` and says its
 * messages in the language of the ACCOUNT it syncs, which it asks the server
 * for itself (backend cmd/filex syncevents.go: --lang, then $FILEX_LANG, then
 * the account's language on the server, then English). One copy of the rule,
 * the engine's - and each account's watcher speaks that account's language.
 * An account language that changes restarts that account's watchers
 * (applyAccountLocale).
 */
function currentWatchPrefs(): WatchPrefs {
  return {
    limitDownKiB: state.limitDownKiB,
    limitUpKiB: state.limitUpKiB,
    syncWindow: state.syncWindow,
    paused: state.syncPaused === true,
  };
}

/**
 * The stored sync window as the engine reads it. Checked once at start: a
 * state file from an older app, or one edited by hand, may hold a window the
 * engine refuses — and a watcher that will not start is worse than one with
 * no window. Settings checks every new value the same way (settings:set).
 */
async function checkStoredWindow(): Promise<void> {
  const stored = storedWindow(state.syncWindow);
  if (!stored) return;
  const ans = await checkWindow(stored, effectiveLocale()).catch((e: unknown) => {
    log('sync', 'could not ask the engine about the sync window', String((e as Error)?.message ?? e));
    return null;
  });
  if (!ans) return;
  const next = ans.ok ? ans.window : '';
  if (next === stored) return;
  log('sync', ans.ok ? 'the stored sync window is rewritten as the engine reads it' : 'the engine refuses the stored sync window; it is cleared', { stored, next, code: ans.code });
  state.syncWindow = next;
  syncWindowProblem = ans.ok ? null : ans.message;
  saveState(state);
  await restartWatchers();
}

/** Restarts every watcher, so a changed limit or window takes effect now. A
 *  stopped engine flushes its checkpoint (SIGTERM; on Windows the kill is
 *  abrupt, and the checkpoint and resumable uploads bound what repeats). */
async function restartWatchers(): Promise<void> {
  for (const acc of state.accounts) supervisor?.stop(acc.id);
  await refreshPairs();
}

/**
 * Pause sync / Resume sync — the tray item and the Settings switch.
 *
 * ⚠ Stored, not just applied. "Quit it" was the only way to stop a client in a
 * bad state, and it lasted until the next sign-in started it again, hidden,
 * syncing. A pause survives the restart; resuming starts the watchers again.
 */
async function setSyncPaused(paused: boolean): Promise<void> {
  if ((state.syncPaused === true) === paused) return;
  state.syncPaused = paused;
  saveState(state);
  log('sync', paused ? 'paused by the user' : 'resumed by the user');
  refreshTray();
  // A restart, not a reconcile: an account with a Files On-Demand folder
  // keeps its watcher while paused, and that watcher must start again with
  // (or without) `--paused` (sync-policy.ts watcherAccounts).
  await restartWatchers();
}

// ─────────────────────────── selective sync ───────────────────────────
//
// "Keep on this computer" — the explorer's folder menu drives these (the
// shared component takes the hooks via config.desktopSync). One ROOT folder
// per account, chosen the first time something is kept; every kept folder
// mirrors under it as `<root>/<storage>/<path…>`, so the disk reads like the
// server does. Everything else stays online-only in the window: the explorer
// is the view, the root folder is the subset that also lives here.

/** Native-dialog strings for the keep flow. The window carries the real
 *  catalogue; these render in OS dialogs, which the renderer cannot draw. */
const SYNC_STRINGS: Bilingual = {
  httpTitle: ['Allow unencrypted HTTP for {server}?', '{server} için şifresiz HTTP bağlantısına izin verilsin mi?'],
  httpDetail: [
    'Anyone on the network could read or change your password, sign-in token and synced files. Use HTTPS unless you trust this network. This choice applies only to this connection, including future syncs.',
    'Ağdaki kişiler parolanızı, oturum anahtarınızı ve eşitlenen dosyalarınızı okuyabilir veya değiştirebilir. Ağa güvenmiyorsanız HTTPS kullanın. Bu seçim gelecek eşitlemeler dahil yalnızca bu bağlantı için geçerlidir.',
  ],
  httpAllow: ['Allow HTTP', 'HTTP’ye izin ver'],
  keepRaced: [
    'The folder was not kept: while filex looked up its name, the account, its filex folder or a folder kept inside it changed. Try again.',
    'Klasör tutulmadı: filex adını ararken hesap, filex klasörü ya da içinde tutulan bir klasör değişti. Yeniden deneyin.',
  ],
  rootTitle: ['Choose where filex keeps folders on this computer', 'filex klasörlerinin bu bilgisayarda tutulacağı yeri seç'],
  rootButton: ['Use this folder', 'Bu klasörü kullan'],
  unkeepTitle: ['Keep online only', 'Yalnızca çevrimiçi tut'],
  unkeepMessage: ['Stop keeping “{name}” on this computer?', '“{name}” bilgisayarda tutulmayı bıraksın mı?'],
  unkeepDetail: [
    'The folder stays on the server and in this window. What should happen to the local copy?',
    'Klasör sunucuda ve bu penceredeki görünümde durur. Yerel kopyaya ne olsun?',
  ],
  unkeepTrash: ['Move local copy to Trash', 'Yerel kopyayı Çöp Kutusuna taşı'],
  unkeepLeave: ['Leave the local copy', 'Yerel kopya yerinde kalsın'],
  cancel: ['Cancel', 'Vazgeç'],
  trashFailed: [
    'The folder is no longer kept, but its local copy could not be moved to the Trash: {err}',
    'Klasör artık tutulmuyor ama yerel kopya Çöp Kutusuna taşınamadı: {err}',
  ],
  moveFailed: [
    'Could not move {name} to the new folder: {err}',
    '{name} yeni klasöre taşınamadı: {err}',
  ],
  rootNested: [
    'Pick a folder that is not inside the current one (and does not contain it).',
    'Şu ankinin içinde olmayan (ve onu içermeyen) bir klasör seç.',
  ],
  // A folder under /media, /run/media or /mnt, chosen in the snap while its
  // removable-media plug is not connected (src/snap-plugs.ts): nothing is
  // paired, and this says what connecting allows before the command.
  mediaTitle: ['filex cannot reach this folder yet', 'filex bu klasöre henüz erişemiyor'],
  mediaMessage: [
    '{dir} is on a removable drive or a mounted disk, and this snap is not connected to them yet.',
    '{dir} çıkarılabilir bir sürücüde ya da bağlanmış bir diskte; bu snap henüz onlara bağlı değil.',
  ],
  mediaDetail: [
    'Connecting lets filex read and write every folder under /media, /run/media and /mnt - all of them, not only this one. If that is fine with you, run this once in a terminal, then choose the folder again:\n\n{command}',
    'Bağlandığında filex /media, /run/media ve /mnt altındaki her klasörü okuyup yazabilir - yalnızca bunu değil, hepsini. Buna razıysan bir terminalde bunu bir kez çalıştır, sonra klasörü yeniden seç:\n\n{command}',
  ],
  mediaCopy: ['Copy the command', 'Komutu kopyala'],
  // A place hidden at the top of the home folder (`~/.bashrc`, `~/.config/…`),
  // chosen in the snap: its `home` interface never reaches those, and there is
  // no plug to connect for them (src/snap-plugs.ts → hiddenInSnapHome).
  snapHiddenTitle: ['filex cannot sync this here', 'filex bunu burada eşitleyemez'],
  snapHiddenMessage: [
    '{target} is hidden at the top of your home folder, and the filex snap cannot read or write hidden files and folders there.',
    '{target} ev klasörünün en üstünde gizli; filex snap paketi oradaki gizli dosya ve klasörleri okuyup yazamaz.',
  ],
  snapHiddenDetail: [
    'Snap packages are kept away from them, and no setting of this snap opens them. Choose a place that is not hidden, or install filex from the .deb, .rpm or AppImage package, which can sync it.',
    'Snap paketleri onlardan uzak tutulur ve bu snap\'in hiçbir ayarı onları açmaz. Gizli olmayan bir yer seç ya da filex\'i bunu eşitleyebilen .deb, .rpm veya AppImage paketinden kur.',
  ],
  syncFileTitle: ['Choose the folder to keep “{name}” in', '“{name}” dosyasının tutulacağı klasörü seç'],
  syncFileButton: ['Keep it here', 'Burada tut'],
  syncFileStorageRoot: [
    'Choose a file on the server, not a storage.',
    'Bir depolama değil, sunucudaki bir dosya seç.',
  ],
  unexpectedTitle: ['filex hit an unexpected error', 'filex beklenmedik bir hatayla karşılaştı'],
  discardTitle: ['Delete held items from this computer', 'Bekleyen öğeleri bu bilgisayardan sil'],
  discardMessageOne: ['Delete the 1 held item from this computer?', 'Bekleyen 1 öğe bu bilgisayardan silinsin mi?'],
  discardMessage: ['Delete the {n} held items from this computer?', 'Bekleyen {n} öğe bu bilgisayardan silinsin mi?'],
  discardDetail: [
    'Only the files the server still has an identical copy of - in your trash there, or in another folder - are deleted from this computer, so nothing is lost. The others stay here and keep waiting, and filex says why. Nothing on the server changes.\n\n{local}',
    'Yalnızca sunucuda birebir aynı kopyası duran dosyalar (oradaki Çöp kutunuzda ya da başka bir klasörde) bu bilgisayardan silinir; böylece hiçbir şey kaybolmaz. Diğerleri burada kalır ve beklemeye devam eder; filex nedenini söyler. Sunucuda hiçbir şey değişmez.\n\n{local}',
  ],
  discardMore: ['…and {n} more', '…ve {n} tane daha'],
  discardNoAccount: [
    'This folder belongs to an account that is not signed in here, so the server cannot be asked which of these files it still has.',
    'Bu klasör burada oturumu açık olmayan bir hesaba ait; sunucuya bu dosyalardan hangilerinin kopyasını tuttuğu sorulamıyor.',
  ],
  discardButton: ['Delete from this computer', 'Bu bilgisayardan sil'],
  holdTitle: ['Items held for a decision', 'Karar bekleyen öğeler'],
  holdFailed: ['filex could not do that: {err}', 'filex bunu yapamadı: {err}'],
  signedOutTitle: ['{email} is signed out of {host}', '{email}, {host} oturumundan çıkarıldı'],
  signedOutBody: [
    "The server no longer accepts this computer's sign-in, so sync for this account has stopped. Open filex and choose Reconnect.",
    "Sunucu bu bilgisayarın oturumunu artık kabul etmiyor; bu hesabın eşitlemesi durdu. filex'i açıp Yeniden bağlan'ı seç.",
  ],
  odTitle: ['Files On-Demand', 'İsteğe bağlı dosyalar'],
  odUnavailable: [
    'Files On-Demand is not available in this copy of filex.',
    'İsteğe bağlı dosyalar filex\'in bu kopyasında kullanılamıyor.',
  ],
  odNoStorage: ['This account sees no storage on the server.', 'Bu hesap sunucuda hiçbir depolama görmüyor.'],
  odWhich: ['Which storage should File Explorer show?', 'Dosya Gezgini hangi depolamayı göstersin?'],
  odWhichDetail: [
    'It appears as a folder in your filex folder; its files download when you open them.',
    'filex klasöründe bir klasör olarak görünür; dosyaları açtığında iner.',
  ],
  odOffMessage: ['Remove filex from File Explorer?', 'filex Dosya Gezgini\'nden kaldırılsın mı?'],
  odOffDetail: [
    'Files you opened or kept stay in {local} as ordinary files. Files that are only on the server go from this computer; the server keeps them.',
    'Açtığın ya da tuttuğun dosyalar {local} içinde sıradan dosyalar olarak kalır. Yalnızca sunucuda olan dosyalar bu bilgisayardan gider; sunucu onları tutar.',
  ],
  odOffButton: ['Remove from File Explorer', 'Dosya Gezgini\'nden kaldır'],
  dragFailedTitle: ['Drag out failed', 'Dışarı sürükleme başarısız'],
  dragFailedBody: [
    'The files were dropped in {dir} but could not be downloaded there: {err}',
    'Dosyalar {dir} klasörüne bırakıldı ama oraya indirilemedi: {err}',
  ],
};

function syncText(key: string, vars: Record<string, string> = {}): string {
  return bilingual('dialog', SYNC_STRINGS, key, spoken(), vars);
}

/** `docs://reports/` → `docs://reports`; the bare storage form `docs://`
 *  keeps its slashes — that is the whole-storage pair the engine takes. */
function normRemote(remote: string): string {
  const r = String(remote ?? '').trim();
  return r.endsWith('://') ? r : r.replace(/\/+$/, '');
}

/** True when `child` lives strictly inside `parent` (both wire-form). */
function remoteInside(child: string, parent: string): boolean {
  if (parent.endsWith('://')) return child.startsWith(parent) && child !== parent;
  return child.startsWith(parent + '/');
}

/** A path segment as Windows can hold it (local-name.ts, the one rule: its
 *  forbidden characters, trailing dots and spaces, device names); everywhere
 *  else only the separator matters.
 *
 *  ⚠ `..` is dropped on EVERY platform, and that is a security guard, not
 *  tidiness: the wire path comes from the SERVER's listing, so a hostile or
 *  compromised server could answer with `docs://../../Documents`. Joined
 *  naively that escapes the account's mirror root, and the engine's first run
 *  merges both sides — it would upload whatever it found there. Segments are
 *  therefore filtered before they ever reach path.join. */
function fsSegment(seg: string): string {
  return process.platform === 'win32' ? safeLocalName(seg) : seg;
}

/** Path segments of a wire remote, with anything that could climb out of the
 *  root removed. Exported shape kept tiny on purpose — see fsSegment. */
function safeSegments(rel: string): string[] {
  return rel
    .split('/')
    .filter((s) => s && s !== '.' && s !== '..')
    .map(fsSegment);
}

/** True when `child` sits under `parent`. A different drive on Windows makes
 *  path.relative return an absolute path, which is NOT "inside". */
function isInsideDir(parent: string, child: string): boolean {
  const rel = path.relative(parent, child);
  return rel === '' || (!rel.startsWith('..') && !path.isAbsolute(rel));
}

/** `<root>/<storage>/<path…>` for a wire remote. */
function localMirrorPath(root: string, remote: string): string {
  const idx = remote.indexOf('://');
  const storage = remote.slice(0, idx);
  const rel = remote.slice(idx + 3).replace(/^\/+|\/+$/g, '');
  const segs = [...safeSegments(storage), ...safeSegments(rel)];
  return path.join(root, ...segs);
}

/**
 * One line per step of a drag-out, on stdout.
 *
 * ⚠ Not debug scaffolding to be removed later: the whole route runs AFTER the
 * gesture is over, with no window of its own, so when it goes wrong the only
 * thing the user sees is a folder that stays empty. Without a trail there is
 * nothing to look at — which is exactly the position this feature put us in the
 * first time a real folder failed to fill (2026-08-29).
 */
function dragLog(step: string, detail?: unknown): void {
  log('drag', step, detail);
}

/** What a drag of this account's files needs (drag-cache.ts). */
function dragContext(acc: Account): PrepareContext {
  return {
    accountId: acc.id,
    remote: dragRemote({ serverUrl: acc.serverUrl, token: acc.token }),
    mirrorFor: (remote) => mirrorPathFor(acc.id, remote),
    log: (step, detail) => log('xfer', step, detail),
  };
}

/**
 * Puts `items` into the drag cache, reporting to the window. One selection
 * is prepared once however many ask (its ticking, its drag); another one takes
 * its place: the person has moved on, and two would compete for the network.
 *
 * ⚠ What was prepared before is not remembered here: every call asks the
 * server again whether the copies may still go out (drag-cache.ts source).
 */
function prepareDrag(acc: Account, items: DragItem[]): Preparation {
  const key = readyKeyOf(acc.id, items);
  if (dragPrepare?.key === key) return dragPrepare;
  stopPreparing();
  const ctrl = new AbortController();
  // At most four reports a second reach the window (dragfill.ts).
  const reports = throttleReports<DragProgress>((pr) => mainWindow?.webContents.send('drag:progress', pr));
  ctrl.signal.addEventListener('abort', () => reports.close(), { once: true });
  let onAsked: (here: boolean) => void = () => undefined;
  const asked = new Promise<boolean>((resolve) => {
    onAsked = resolve;
  });
  const done = dragCache!
    .prepare(items, { ...dragContext(acc), onAsked, onProgress: (pr) => reports.push(pr, pr.finished === true) }, ctrl.signal)
    .finally(() => {
      reports.close();
      if (dragPrepare?.ctrl === ctrl) dragPrepare = null;
    });
  dragPrepare = { key, accountId: acc.id, name: items[0]?.basename ?? '', ctrl, asked, done };
  return dragPrepare;
}

/** Ends a preparation that is no longer wanted; `error` is what the window is told. */
function stopPreparing(error?: string): boolean {
  if (!dragPrepare) return false;
  const { ctrl, name } = dragPrepare;
  ctrl.abort();
  dragPrepare = null;
  mainWindow?.webContents.send('drag:progress', { done: 0, total: 0, name, finished: true, error });
  return true;
}

/** Ends a placeholder drag that is still waiting to learn where it landed. */
function dragDropCancel(): void {
  if (!dragDrop) return;
  const { cancel, dir } = dragDrop;
  dragDrop = null;
  cancel();
  void fs.promises.rm(dir, { recursive: true, force: true }).catch(() => undefined);
}

/**
 * What makes two preparations one: the selection AND whose it is.
 *
 * ⚠ #47 — paths alone are not an identity. Two accounts can hold the same
 * `name://rel` (two people on one server, or two servers with a drive of the
 * same name), and since ⌘K drags another account's hit through this same
 * shell, a copy prepared for one account was handed to the other's drag.
 * Measured (search-e2e.mjs): the outsider's own ortak-47.txt dragged out as the
 * administrator's cached copy, from the administrator's cache folder.
 */
function readyKeyOf(accountId: string, items: readonly DragItem[]): string {
  return `${accountId}|${dragKeyOf(items)}`;
}

function syncStateDir(): string {
  return process.env.FILEX_SYNC_DIR || path.join(app.getPath('home'), '.filex', 'sync');
}

/**
 * The sync engine's name pairings for a pair: server path → path here, for
 * the items it keeps on this computer under another name (a server file this
 * computer cannot name, the second of two names that are one name here).
 * Read from the engine's own state (names/<pair-id>.json under
 * FILEX_SYNC_DIR, which this app sets for every engine it runs, else the
 * engine's default ~/.filex/sync). Nothing there - or nothing readable - is no
 * pairings.
 */
function engineNamePairings(pairId: string): Record<string, string> {
  try {
    const raw = JSON.parse(fs.readFileSync(path.join(syncStateDir(), 'names', `${pairId}.json`), 'utf8')) as {
      names?: Record<string, string>;
    };
    return raw.names && typeof raw.names === 'object' ? raw.names : {};
  } catch {
    return {};
  }
}

function engineState<T>(dir: string, pairId: string): T | null {
  try {
    return JSON.parse(fs.readFileSync(path.join(syncStateDir(), dir, `${pairId}.json`), 'utf8')) as T;
  } catch {
    return null;
  }
}

/** The account's folders on this computer that can stand in for the server:
 *  those whose first sync has ended (the engine writes its baseline then). A
 *  Files On-Demand folder has no such end: it shows a storage in a folder of
 *  its name, and what is not here says so itself.
 *  ⚠ Not one the server refused last time: access that was withdrawn is not
 *  given back by the server being away. The files stay where they are. */
function offlinePairs(accountId: string): OfflinePair[] {
  const acc = state.accounts.find((a) => a.id === accountId);
  if (!acc || acc.signedOut) return [];
  return accountPairs(accountId)
    .filter((p) => p.on_demand || fs.existsSync(path.join(syncStateDir(), 'baseline', `${p.id}.json`)))
    .map((p) => ({
      id: p.id,
      local: p.on_demand ? path.join(p.local, fsSegment(p.remote.slice(0, p.remote.indexOf('://')))) : p.local,
      remote: p.remote,
      file: p.file,
      onDemand: p.on_demand,
      names: engineNamePairings(p.id),
      access: engineState<OfflineAccess>('access', p.id) ?? undefined,
    }))
    .filter((p) => !p.access?.refused);
}

/** The sync engine's local copy of a wire path, when it keeps one. Used only
 *  to fill the drag cache without going over the network — the mirror itself
 *  is never handed to the OS drag (a drop completed as a move would take the
 *  user's synced file with it).
 *
 *  ⚠ Only a path that IS that item (local-name.ts exactLocalPath): every
 *  segment spelled exactly so on disk. `rapor.docx` beside its twin
 *  `Rapor.docx` resolves to the twin on Windows and macOS, and `a:b.txt` made
 *  safe is some other `a_b.txt`: the bytes handed over were another file's
 *  (task #238). null sends the drag to the server instead.
 *
 *  ⚠ And only of a pair whose first sync has ended (the engine writes its
 *  baseline then): without the server nothing else would say that half a
 *  folder is half. A Files On-Demand folder is left out: what looks like its
 *  files is not on this computer until it is opened. */
function mirrorPathFor(accountId: string, remote: string): string | null {
  const wire = normRemote(remote);
  const pairs = accountPairs(accountId).filter(
    (p) => !p.on_demand && fs.existsSync(path.join(syncStateDir(), 'baseline', `${p.id}.json`)),
  );
  const exact = pairs.find((p) => p.remote === wire);
  if (exact) return exact.local;
  const anc = pairs.find((p) => remoteInside(wire, p.remote));
  if (!anc) return null;
  const rest = anc.remote.endsWith('://')
    ? wire.slice(anc.remote.length)
    : wire.slice(anc.remote.length + 1);
  const readdir = (dir: string): string[] | null => {
    try {
      return fs.readdirSync(dir);
    } catch {
      return null;
    }
  };
  const at = exactLocalPath(anc.local, rest.split('/').filter(Boolean), readdir, path.join);
  return at && reallyInside(anc.local, at) ? at : null;
}

/**
 * Starts the OS drag — or, under the test hook, does everything except that.
 *
 * ⚠ `startDrag` opens the operating system's modal drag loop, attached to the
 * real mouse. An unattended run cannot let go of it, so a suite that called it
 * would hang the machine it runs on. FILEX_TEST_NO_OS_DRAG lets the rest of the
 * route — placeholders, the drop watcher, the transfer — be measured for real;
 * the hand-over to the OS is the one step a human has to do. Same convention as
 * FILEX_TEST_PICK_DIR for the native folder picker.
 */
function beginOsDrag(sender: Electron.WebContents, paths: string[]): void {
  if (process.env.FILEX_TEST_NO_OS_DRAG === '1') {
    // ⚠ The hook does not just skip the call — it BLOCKS the way the real one
    // does. A hook that returned immediately is what let the "watcher armed
    // too late" bug through a green suite: with no block, everything after
    // this line ran before the simulated drop, which is the opposite of what
    // Windows does.
    const until = Date.now() + Number(process.env.FILEX_TEST_DRAG_BLOCK_MS ?? 1500);
    const buf = new SharedArrayBuffer(4);
    const arr = new Int32Array(buf);
    while (Date.now() < until) Atomics.wait(arr, 0, 0, 50);
    return;
  }
  sender.startDrag({ file: paths[0]!, files: paths, icon: dragIcon() });
}

/** The image under the cursor while an OS drag is in flight. Electron requires
 *  one; an empty NativeImage makes the drag invisible on Windows. */
function dragIcon(): Electron.NativeImage {
  const img = nativeImage.createFromPath(ICON_PATH);
  return img.isEmpty() ? img : img.resize({ width: 48, height: 48 });
}

function accountPairs(accountId: string): Pair[] {
  return knownPairs.filter((p) => p.account === accountId);
}

/**
 * Takes a folder out of sync — Settings' "Stop syncing" (sync:remove) and the
 * explorer's "Keep online only" (sync:unkeep) both, through ONE rule
 * (sync-policy.ts removeFolder): a pass of it under way is stopped first, and
 * the pair list is read again even if the remove threw.
 *
 * ⚠ The re-read is not optional: the watcher only re-reads its pair list
 * when the supervisor restarts it, and skipping it on error left a process
 * syncing a pair that was already gone from pairs.json — visibly listing the
 * server every 30 s until someone killed it by hand. Measured, not theorised.
 */
// ─────────────────────────── Files On-Demand (Windows) ───────────────────────────
//
// The account's filex folder shown in File Explorer as a cloud folder: files
// download when opened, "Always keep on this device" and "Free up space" are
// Explorer's own (docs/handovers/2026-12-09-files-on-demand-design.md). The
// engine does the work (`filex sync add --on-demand`, hosted by the account's
// watcher); this is the switch. A Windows exception by nature (the platform
// feature exists nowhere else); every string and rule beyond the switch is
// the engine's.

/** What Settings offers: null off Windows, else whether it can be turned on. */
function onDemandOffer(): { available: boolean; reason: '' | 'portable' | 'engine' } | null {
  if (process.platform !== 'win32') return null;
  // The portable copy promises nothing is installed and nothing written to
  // the registry; a sync root is a registry entry that outlives the stick.
  if (portableMode().portable) return { available: false, reason: 'portable' };
  if (!cliPath()) return { available: false, reason: 'engine' };
  return { available: true, reason: '' };
}

/** Turns Files On-Demand on for the active account: its filex folder (asked
 *  the first time, as for "Keep on this computer") shows one storage. */
async function turnOnDemandOn(): Promise<void> {
  const offer = onDemandOffer();
  if (!offer?.available) throw new Error(syncText('odUnavailable'));
  const acc = activeAccount(state);
  if (!acc || acc.signedOut) throw new Error('no active account');
  if (knownPairs.some((p) => p.on_demand && p.account === acc.id)) return;
  const storages = await listStorages(remoteCtx(acc));
  if (!storages.length) throw new Error(syncText('odNoStorage'));
  let storage = storages[0];
  if (storages.length > 1) {
    const win = BrowserWindow.getFocusedWindow();
    const opts = {
      type: 'question' as const,
      title: syncText('odTitle'),
      message: syncText('odWhich'),
      detail: syncText('odWhichDetail'),
      buttons: [...storages, syncText('cancel')],
      cancelId: storages.length,
      noLink: true,
    };
    const { response } = win ? await dialog.showMessageBox(win, opts) : await dialog.showMessageBox(opts);
    if (response >= storages.length) return;
    storage = storages[response];
  }
  const root = await ensureSyncRoot(acc);
  if (!root) return;
  await addOnDemandPair(root, storage, acc.id);
  log('sync', 'files on demand turned on', { account: acc.id, storage });
  await refreshPairs();
}

/** Asks before a Files On-Demand folder leaves File Explorer: what was
 *  downloaded stays as ordinary files, what was only on the server goes from
 *  this computer (the server keeps it). True = go ahead. */
async function confirmOnDemandOff(p: Pair): Promise<boolean> {
  const win = BrowserWindow.getFocusedWindow();
  const opts = {
    type: 'warning' as const,
    title: syncText('odTitle'),
    message: syncText('odOffMessage'),
    detail: syncText('odOffDetail', { local: p.local }),
    buttons: [syncText('odOffButton'), syncText('cancel')],
    defaultId: 1,
    cancelId: 1,
    noLink: true,
  };
  const { response } = win ? await dialog.showMessageBox(win, opts) : await dialog.showMessageBox(opts);
  return response === 0;
}

async function removeSyncedFolder(pairId: string): Promise<void> {
  const pair = knownPairs.find((p) => p.id === pairId);
  const account = pair?.account;
  await removeFolder({
    pairId,
    onDemand: pair?.on_demand === true,
    status: account ? supervisor?.statuses().find((s) => s.accountId === account) : undefined,
    stop: async () => {
      if (!account) return;
      folderRemovals.add(account);
      await supervisor?.stop(account);
    },
    remove: () => removePair(pairId),
    refresh: () => {
      if (account) folderRemovals.delete(account);
      return refreshPairs();
    },
  });
  forgetUnusedFolders();
}

/** Mac App Store copy: a folder nothing syncs any more is not kept reachable.
 *  ⚠ Never from a pair list that could not be read (refreshPairs keeps the
 *  last one, which still names what it named). */
function forgetUnusedFolders(): void {
  if (!folderAccess || !state.folderBookmarks || !pairsRead) return;
  const gone = unusedBookmarks(state.folderBookmarks, foldersInUse(knownPairs, state.accounts));
  if (!gone.length) return;
  state.folderBookmarks = folderAccess.drop(state.folderBookmarks, gone);
  saveState(state);
}

/** Names the OS drops into folders it merely LOOKED at. A folder holding
 *  nothing else is empty in every sense the user means — measured: Finder
 *  planted .DS_Store in the mirror's parents and the plain-rmdir sweep
 *  stopped dead on it, leaving the "empty" skeleton the sweep exists to
 *  remove. Mirrors the engine's own skip list. */
const OS_LITTER = new Set(['.DS_Store', 'Thumbs.db', 'desktop.ini']);

/** Removes a dir that is empty apart from OS litter (the litter goes too).
 *  Anything with real content — including a `._*`-only AppleDouble we cannot
 *  be sure about — is left alone. */
async function removeIfEffectivelyEmpty(dir: string): Promise<boolean> {
  let entries: string[];
  try {
    entries = await fs.promises.readdir(dir);
  } catch {
    return false;
  }
  if (entries.some((e) => !OS_LITTER.has(e))) return false;
  for (const e of entries) {
    try {
      await fs.promises.unlink(path.join(dir, e));
    } catch {
      return false;
    }
  }
  try {
    await fs.promises.rmdir(dir);
  } catch {
    return false;
  }
  return true;
}

/** Sweep of effectively-empty dirs from `from` up to (never including)
 *  `stopAt`. The mirror layout mkdirs intermediate folders on keep; after an
 *  unkeep moves the mirror to the Trash, this takes the empty skeleton with
 *  it. Stops at the first dir with real content. */
async function pruneEmptyDirsUpTo(from: string, stopAt: string): Promise<void> {
  let dir = from;
  while (dir !== stopAt && dir.startsWith(stopAt + path.sep)) {
    if (!(await removeIfEffectivelyEmpty(dir))) return;
    dir = path.dirname(dir);
  }
}

/**
 * The folder picker, in ONE place.
 *
 * ⚠ The env hook is why this is shared rather than called inline: a native
 * dialog is OS chrome an automated run cannot reach, so the same flag that
 * suppresses the browser supplies the answer instead — and the test then
 * drives the REAL handler. A second call site with its own showOpenDialog is
 * a flow the suite cannot reach at all.
 */
let pickQueue: string[] | null = null;

/**
 * Where the last pick was made — the folder the user was looking AT, i.e. the
 * parent of the one they chose.
 *
 * ⚠ Electron 43 changed what a dialog with no `defaultPath` does: it used to
 * leave the start folder to the OS, which remembered where the user last was;
 * it now opens in Downloads every time and the OS no longer tracks anything
 * ("Dialog methods default to Downloads directory", breaking changes 43.0).
 * The keep flow always passes a start folder; "add a synced folder" in
 * Settings passes none, so without this every pick after the first would
 * begin in Downloads again. Per session, like the OS memory it replaces for
 * the common case of adding several folders in a row.
 */
let lastPickParent: string | undefined;

async function pickDirectory(opts: { title?: string; buttonLabel?: string; defaultPath?: string } = {}): Promise<string | null> {
  const preset = process.env.FILEX_NO_BROWSER === '1' ? process.env.FILEX_TEST_PICK_DIR : undefined;
  if (preset) {
    // One flow can open the picker TWICE with different answers — the first
    // keep chooses the root, Settings later moves it — so the hook takes a
    // queue (path.delimiter separated) and hands out one answer per call. A
    // single path (the common case) simply repeats.
    pickQueue ??= preset.split(path.delimiter).filter(Boolean);
    return pickQueue.length > 1 ? pickQueue.shift()! : (pickQueue[0] ?? null);
  }
  const dialogOpts = {
    ...opts,
    defaultPath: opts.defaultPath ?? lastPickParent,
    properties: ['openDirectory', 'createDirectory'] as const,
    ...(folderAccess ? { securityScopedBookmarks: true } : {}),
  };
  const picked = mainWindow
    ? await dialog.showOpenDialog(mainWindow, { ...dialogOpts, properties: [...dialogOpts.properties] })
    : await dialog.showOpenDialog({ ...dialogOpts, properties: [...dialogOpts.properties] });
  const dir = picked.canceled ? null : (picked.filePaths[0] ?? null);
  if (dir) lastPickParent = path.dirname(dir);
  const bookmark = picked.canceled ? undefined : picked.bookmarks?.[0];
  if (folderAccess && dir && bookmark) {
    state.folderBookmarks = folderAccess.add(state.folderBookmarks ?? {}, dir, bookmark);
    saveState(state);
  }
  return dir;
}

/** A native question, with the same test hook as the picker above: the index
 *  of the button the run would have clicked. `hook` names the variable a run
 *  answers this question with (one question, one variable: the unkeep
 *  question's answer must never approve something else), `parent` the window
 *  that asked (the main window when none is given).
 *
 *  ⚠ Always the async dialog, never showMessageBoxSync: the sync one blocks
 *  the main process, every IPC reply with it, and a run cannot answer it. */
async function askChoice(
  opts: Electron.MessageBoxOptions,
  how: { hook?: string; parent?: BrowserWindow | null } = {},
): Promise<number> {
  const preset = process.env.FILEX_NO_BROWSER === '1' ? process.env[how.hook ?? 'FILEX_TEST_DIALOG_CHOICE'] : undefined;
  if (preset !== undefined && preset !== '') return Number(preset);
  const parent = how.parent ?? mainWindow;
  const { response } = parent && !parent.isDestroyed()
    ? await dialog.showMessageBox(parent, opts)
    : await dialog.showMessageBox(opts);
  return response;
}

/** The person's yes to plain HTTP for this one server (#173), asked over the
 *  window that asked (the sign-in window has no main window behind it). */
async function askHttpConsent(server: string, parent: BrowserWindow | null): Promise<boolean> {
  const answer = await askChoice({
    type: 'warning', message: syncText('httpTitle', { server }), detail: syncText('httpDetail'),
    buttons: [syncText('cancel'), syncText('httpAllow')], defaultId: 0, cancelId: 0, noLink: true,
  }, { hook: 'FILEX_TEST_HTTP_CHOICE', parent });
  return answer === 1;
}

/**
 * The picker for a folder to sync into: every place a sync folder is chosen
 * (a pair in Settings, the keep flow's root, a moved root) comes through here.
 *
 * ⚠ The snap reaches /media, /run/media and /mnt only once its
 * `removable-media` plug is connected, which the person does by hand (the
 * Snap Store declined to auto-connect it). A folder there, chosen while
 * snapd says the plug is not connected, is refused here with the reason and
 * the command, instead of being handed on to end in a permission error that
 * does not say why (EACCES from AppArmor). An answer snapd did not give goes
 * ahead as chosen (src/snap-plugs.ts → syncFolderAdvice).
 */
async function pickSyncFolder(opts: { title?: string; buttonLabel?: string; defaultPath?: string } = {}): Promise<{ dir: string; notFilex: boolean } | null> {
  const dir = await pickDirectory(opts);
  if (!dir) return null;
  if (!(await snapReaches(dir))) return null;
  // ⚠ Before it is added: a moved sync folder is copied there first.
  const may = await maySync(dir);
  if (!may) return null;
  const advice = await syncFolderAdvice(dir, CURRENT_CHANNEL, process.env);
  if (!advice) return { dir, notFilex: may === 'said' };
  await explainRemovableMedia(dir, advice);
  return null;
}

/**
 * Whether a folder (or a file) may be synced: not from a filex drive nor an
 * open vault, where an encrypted folder reads as plain text. What is known to
 * be filex's never may. Of any other place that may be one (a Samba share of
 * this computer, one the system does not describe) the person is asked, and
 * `said` is their word that it is not: the engine keeps it with the pair.
 */
async function maySync(target: string, isFile = false): Promise<'yes' | 'said' | null> {
  const name = path.basename(target) || target;
  const place = await placeOnThisComputer(target);
  if (place.at === 'server' || (place.at === 'held' && place.why !== 'loopback' && place.why !== 'unknown')) {
    await tellUser('error', driveText('syncHereTitle', { name }), driveText('syncHere'));
    return null;
  }
  // The engine has the last word: it is the one that syncs.
  const check = await checkFolder(target, effectiveLocale(), isFile);
  if (check.ok) return 'yes';
  if (!check.canAllow) {
    await tellUser('error', driveText('syncHereTitle', { name }), check.message);
    return null;
  }
  const answer = await askChoice(
    {
      type: 'warning',
      message: driveText('syncAsk', { name }),
      detail: driveText('syncAskDetail', { path: target }),
      buttons: [driveText('syncAskCancel'), driveText('syncAskAllow')],
      defaultId: 0,
      cancelId: 0,
      noLink: true,
    },
    { hook: 'FILEX_TEST_PLACE_CHOICE' },
  );
  log('sync', 'a folder that may be on a filex drive', { allowed: answer === 1 });
  return answer === 1 ? 'said' : null;
}

/** What connecting `removable-media` allows, then the command, with a button
 *  that copies it. Logged, and no dialog under the automated-run flag (the
 *  same convention as tellUser). */
async function explainRemovableMedia(dir: string, advice: PlugAdvice): Promise<void> {
  log('sync', 'a folder under the removable-media roots was chosen while the snap plug is not connected; nothing paired', {
    dir,
    command: advice.command,
  });
  if (process.env.FILEX_NO_BROWSER === '1') return;
  const command = advice.command;
  const buttons = command ? [syncText('mediaCopy'), openText('ok')] : [openText('ok')];
  const opts: Electron.MessageBoxOptions = {
    type: 'warning',
    title: syncText('mediaTitle'),
    message: syncText('mediaMessage', { dir }),
    // ⚠ No snap name is typed out: snapd names it (snapConnectCommand), and in
    // the snap channel it always does - SNAP_NAME is half of how the channel
    // is recognised. The placeholder is only a type's fallback.
    detail: syncText('mediaDetail', { command: command ?? `sudo snap connect <snap>:${advice.plug}` }),
    buttons,
    defaultId: 0,
    cancelId: buttons.length - 1,
    noLink: true,
  };
  const { response } = await (mainWindow ? dialog.showMessageBox(mainWindow, opts) : dialog.showMessageBox(opts)).catch(
    () => ({ response: -1 }),
  );
  if (command && response === 0) clipboard.writeText(command);
}

/**
 * False — after saying why — when `target` is a place the snap's `home`
 * interface cannot reach: hidden at the top of the home folder (#510,
 * src/snap-plugs.ts → hiddenInSnapHome). Every other copy of the app, and
 * every other place, is true. Logged, and no dialog under the automated-run
 * flag (the same convention as explainRemovableMedia).
 */
async function snapReaches(target: string): Promise<boolean> {
  const home = userHome(CURRENT_CHANNEL, process.env, app.getPath('home'), os.userInfo().homedir);
  if (!hiddenInSnapHome(target, CURRENT_CHANNEL, home)) return true;
  log('sync', 'a place hidden at the top of the home folder was chosen in the snap, which cannot reach it; nothing paired', {
    target,
  });
  if (process.env.FILEX_NO_BROWSER === '1') return false;
  const opts: Electron.MessageBoxOptions = {
    type: 'warning',
    title: syncText('snapHiddenTitle'),
    message: syncText('snapHiddenMessage', { target }),
    detail: syncText('snapHiddenDetail'),
    buttons: [openText('ok')],
    defaultId: 0,
    cancelId: 0,
    noLink: true,
  };
  await (mainWindow ? dialog.showMessageBox(mainWindow, opts) : dialog.showMessageBox(opts)).catch(() => undefined);
  return false;
}

/** `~/filex/<host>`, in the home the user's file manager opens — not a
 *  snap's private `HOME` (src/channel.ts → userHome). */
function defaultSyncRoot(acc: Account): string {
  const base = path.join(userHome(CURRENT_CHANNEL, process.env, app.getPath('home'), os.userInfo().homedir), 'filex');
  try {
    return path.join(base, new URL(acc.serverUrl).hostname);
  } catch {
    return base;
  }
}

/**
 * Where the dialog that asks for an account's filex folder opens: the folder it
 * has, or the default one, made so that the dialog opens inside it. The Mac App
 * Store copy may not make a folder nobody picked: there it opens in the home
 * folder, where the person makes or picks one.
 */
async function syncRootStart(acc: Account): Promise<string> {
  if (folderAccess) return acc.syncRoot ?? userHome(CURRENT_CHANNEL, process.env, app.getPath('home'), os.userInfo().homedir);
  const dir = acc.syncRoot ?? defaultSyncRoot(acc);
  await fs.promises.mkdir(dir, { recursive: true });
  return dir;
}

/**
 * The account's mirror root, prompting on first use. The default —
 * `~/filex/<host>` — is pre-created so the dialog opens INSIDE it and a plain
 * "Use this folder" does the obvious thing; picking anywhere else works too.
 * Cancelling the dialog cancels the keep: null, nothing recorded.
 */
async function ensureSyncRoot(acc: Account): Promise<string | null> {
  if (acc.syncRoot) return acc.syncRoot;
  const picked = await pickSyncFolder({
    title: syncText('rootTitle'),
    buttonLabel: syncText('rootButton'),
    defaultPath: await syncRootStart(acc),
  });
  if (!picked) return null;
  const { dir } = picked;
  acc.syncRoot = dir;
  saveState(state);
  return dir;
}

// ─────────────────────────── open with filex ───────────────────────────
//
// A .docx on the desktop opens in filex, which puts it in front of the
// OnlyOffice editor the server already runs. The reason is not novelty: most
// Linux desktops have no Microsoft Office, many Macs have none, and plenty of
// Windows machines have none either — and until now filex could only edit
// documents that already lived on a filex server.
//
// Two routes, chosen per document:
//
//   • **The file is already inside a synced folder.** Its remote twin is opened
//     directly. No copy, no write-back, no cleanup — saving reaches the server
//     and the sync engine brings the bytes down to that same local file. This
//     is checked FIRST because the alternative would create a second, diverging
//     copy of a file the user is watching sync.
//   • **Anywhere else.** The bytes are uploaded to a scratch folder on the
//     account, the editor opens against the copy, and every save the server
//     records is written back over the ORIGINAL local path. A banner in the
//     editor window names that path the whole time.
//
// ⚠⚠ Write-back is where documents get destroyed, so all of it is deliberate:
// the replace is atomic (openwith.ts), it may only ever touch the path the
// session was opened with, a failure is shouted rather than logged, and a
// session that outlives the app is recovered on the next start instead of being
// silently swept away.

/** A scratch session with a window attached — the in-memory half of the record
 *  on disk. */
interface LiveOpenWith {
  record: OpenWithSession;
  window: BrowserWindow;
  timer: ReturnType<typeof setInterval> | null;
  /** A poll is in flight; the next tick must not overlap it. */
  busy: boolean;
  /** The editor window is gone and we are in the grace period. */
  closing: boolean;
  /** When to stop waiting for a last save, and the ceiling on that. */
  until: number;
  hardUntil: number;
  /** At least one edit reached the local file. */
  wroteBack: boolean;
  /** #184 — the person's file, watched for changes made outside filex. Its
   *  baseline is the version filex last read or wrote: what a save may
   *  replace. */
  monitor: LocalDocMonitor;
  /** Working copies the editor moved on from, watched for a late save. */
  retired: RetiredCopy[];
  /** An outside change waiting for the editor's (or the person's) answer. */
  outside: OutsidePending | null;
  /** After "Keep both" (or a question the closed window can no longer
   *  answer): saves go to a conflict copy beside the document, never over
   *  it. `path` is null until the first one is written. */
  fork: { path: string | null; version: LocalVersion | null } | null;
  /** #151 — where this session's saves in another format go: `rapor.docx`
   *  beside `rapor.doc`, made by the first one (openwith.ts writeBesideSave),
   *  and the version filex wrote there. null until then. */
  beside: BesideTarget | null;
  /** The page in the window: whether it takes outside changes (it said
   *  hello), and whether its editor holds an edit. */
  page: { speaks: boolean; edited: boolean };
  /** The `app=` the window opened the document with (openwith.ts
   *  officeEditorChoice), kept for every later load of the window - a new
   *  working copy after an outside change opens in the same editor. */
  app: string | null;
  /** Rising number of outside changes (the page's OutsideChange.seq). */
  seq: number;
  /** Outside changes and answers are taken one at a time. */
  outsideBusy: Promise<void>;
}

/** A working copy the editor moved on from (#184), and what a save that still
 *  lands on it becomes: kept beside the document, or dropped (the person
 *  chose the outside version). */
interface RetiredCopy {
  remote: string;
  seen: RemoteStat | null;
  fate: 'beside' | 'drop';
  until: number;
}

/** The document changed outside filex while it was open (#184). */
interface OutsidePending {
  seq: number;
  /** The outside version on the computer. */
  version: LocalVersion;
  /** That version, uploaded as the next working copy (the editor moves to it
   *  if the answer is to take it). */
  next: { remote: string; seen: RemoteStat | null } | null;
  /** A save of filex's that came in meanwhile: held, written nowhere yet -
   *  a spool of the session's (openWithSpool), this record's to dispose of. */
  held: Spooled | null;
  heldSeen: RemoteStat | null;
  /** The app's own question is up (a page that does not take changes). */
  asking: boolean;
}

let sessionStore: SessionStore | null = null;
const liveOpenWith = new Map<string, LiveOpenWith>();
/** Documents handed over before the app was ready. macOS fires `open-file`
 *  BEFORE `ready` on a cold start, so without a queue the very first
 *  double-click of an install is the one that does nothing. */
let openWithQueue: string[] = [];
let openWithFlush: ReturnType<typeof setTimeout> | null = null;
let openWithArmed = false;
/** The last thing that went wrong, for Settings and for the E2E rig. */
let openWithError: string | null = null;

/** Batch window. Selecting five documents and hitting Enter delivers them as
 *  one argv on Windows and as five separate `open-file` events on macOS; both
 *  land here and are handled as one batch, so the account and the storage are
 *  resolved once. */
const OPEN_WITH_BATCH_MS = 150;

function openWithPollMs(): number {
  return Math.max(250, Number(process.env.FILEX_OPENWITH_POLL_MS ?? 2500));
}
/**
 * How long to keep watching after the editor window closes.
 *
 * ⚠ Not optional and not decoration. OnlyOffice does not write on every
 * keystroke — the document server posts its save callback about ten seconds
 * AFTER the last editor disconnects. Deleting the scratch copy the moment the
 * window closed would throw away the last edit of every session, which is the
 * single most likely way this feature could quietly lose work.
 */
function openWithGraceMs(): number {
  return Math.max(0, Number(process.env.FILEX_OPENWITH_GRACE_MS ?? 120_000));
}
/** Once a save HAS landed after the close, this much quiet is enough. */
function openWithQuietMs(): number {
  return Math.max(0, Number(process.env.FILEX_OPENWITH_QUIET_MS ?? 20_000));
}

const OPEN_WITH_STRINGS: Bilingual = {
  ok: ['OK', 'Tamam'],
  cancel: ['Cancel', 'Vazgeç'],
  sendNothingTitle: ['There is nothing here filex can send', 'Burada filex’in gönderebileceği bir şey yok'],
  sendNothingDetail: [
    'filex sends files and folders that are on this computer.',
    'filex bu bilgisayardaki dosyaları ve klasörleri gönderir.',
  ],
  sendCutTitle: ['Windows may have left some files out', 'Windows bazı dosyaları atlamış olabilir'],
  sendCutDetail: [
    'Windows hands a program a few hundred files at most. To send more at once, put them in a folder and send the folder, or drag them into the filex window.',
    'Windows bir programa en çok birkaç yüz dosya verir. Daha fazlasını tek seferde göndermek için onları bir klasöre koyup klasörü gönder ya da filex penceresine sürükle.',
  ],
  sendSignIn: [
    'There is no filex account on this computer yet. Add your server in the window that just opened; filex then asks where {name} should go.',
    'Bu bilgisayarda henüz filex hesabı yok. Az önce açılan pencereden sunucunu ekle; filex sonra {name} için yer sorar.',
  ],
  sendSignedOut: [
    'Reconnect in the filex window; it then asks where the files should go.',
    'filex penceresinden yeniden bağlan; ardından dosyaların nereye gideceği sorulur.',
  ],
  notFileTitle: ['filex opens files, not folders', 'filex klasörleri değil dosyaları açar'],
  notFileDetail: [
    'Open a folder from the filex window, or keep it on this computer from there.',
    'Bir klasörü filex penceresinden aç ya da oradan bu bilgisayarda tut.',
  ],
  // The kinds of file filex opens come from the person's servers (src/app-kinds.ts).
  nobodyOpensTitle: ['None of your filex servers opens .{kind} files', 'filex sunucularının hiçbiri .{kind} dosyalarını açmıyor'],
  nobodyOpensDetail: [
    'filex opens a file from this computer when an app on one of your filex servers opens its kind - an office document also when the server has a Document Server. An administrator adds apps from the app store.',
    'filex bu bilgisayardaki bir dosyayı, filex sunucularından birindeki bir uygulama o türü açıyorsa açar; bir ofis belgesini sunucuda Document Server varsa da açar. Uygulamaları yönetici uygulama mağazasından ekler.',
  ],
  nobodyOpensKinds: ['Your servers open: {kinds}', 'Sunucularının açtıkları: {kinds}'],
  nobodyOpensNone: ['Your servers open no kind of file from this computer yet.', 'Sunucuların bu bilgisayardan henüz hiçbir dosya türünü açmıyor.'],
  nobodyOpensUnasked: ['{servers} could not be asked; try again once there is an answer.', '{servers} sunucusuna sorulamadı; yanıt verdiğinde yeniden dene.'],
  signedOutTitle: ['Your filex accounts on this computer are signed out', 'Bu bilgisayardaki filex hesaplarının oturumu kapalı'],
  signedOutDetail: [
    'Reconnect in the filex window, then open {name} again.',
    'filex penceresinden yeniden bağlan, sonra {name} dosyasını yeniden aç.',
  ],
  chooseTitle: ['Open {name}', '{name} dosyasını aç'],
  chooseMessage: [
    'More than one of your servers opens .{kind} files. Where should {name} open?',
    'Birden fazla sunucun .{kind} dosyalarını açıyor. {name} nerede açılsın?',
  ],
  chooseRemember: ['Always open .{kind} files there', '.{kind} dosyalarını hep orada aç'],
  openerApp: ['{app} on {server}', '{server} üzerinde {app}'],
  openerDocumentServer: ['Document Server on {server}', '{server} üzerinde Document Server'],
  // The name Explorer gives a file the servers' apps open, once filex is its
  // default (the ProgId, os-assoc.ts WIN_APP_PROGID).
  appDocumentType: ['filex document', 'filex belgesi'],
  appEntryComment: [
    'filex: opens the kinds of file the apps on your filex servers open',
    'filex: filex sunucularındaki uygulamaların açtığı dosya türlerini açar',
  ],
  signInTitle: ['Sign in to filex first', "Önce filex'e giriş yap"],
  signInBody: [
    'There is no filex account on this computer yet, so there is nowhere to open {name}.',
    'Bu bilgisayarda henüz filex hesabı yok, bu yüzden {name} açılacak bir yer yok.',
  ],
  signInDetail: [
    'Add your server in the window that just opened, then open the document again.',
    'Az önce açılan pencereden sunucunu ekle, sonra belgeyi yeniden aç.',
  ],
  openFailedTitle: ['filex could not open {name}', 'filex {name} dosyasını açamadı'],
  openingTitle: ['Opening {name}…', '{name} açılıyor…'],
  openingBody: [
    'filex is putting a working copy on your server; the editor opens when it is there.',
    'filex sunucuna bir çalışma kopyası koyuyor; kopya oraya varınca düzenleyici açılır.',
  ],
  openFailedDetail: [
    'The document on this computer has not been touched.',
    'Bu bilgisayardaki belgeye dokunulmadı.',
  ],
  bannerScratch: [
    'filex is editing a copy - every save is written back to {file}',
    'filex bir kopya üzerinde çalışıyor - her kayıt {file} dosyasına geri yazılır',
  ],
  bannerTwin: [
    'Synced folder - saving goes to the server, and sync brings it back to {file}',
    'Eşitlenen klasör - kayıt sunucuya gider, eşitleme {file} dosyasına geri getirir',
  ],
  // #184 — the document changed outside filex while it was open.
  bannerFork: [
    'Keeping both versions - your saves go to {file}',
    'İki sürüm de tutuluyor - kayıtların {file} dosyasına gidiyor',
  ],
  bannerForkPending: [
    'Keeping both versions - your next save goes beside {file} as a separate copy',
    'İki sürüm de tutuluyor - bir sonraki kaydın {file} dosyasının yanına ayrı bir kopya olarak gider',
  ],
  outsideTitle: ['{name} changed outside filex', '{name} filex dışında değişti'],
  outsideMessage: [
    '{name} was changed by another program while it was open in filex. Which version should stay?',
    '{name}, filex’te açıkken başka bir program tarafından değiştirildi. Hangi sürüm kalsın?',
  ],
  outsideDetail: [
    'Keep the outside version: the changes made in filex are dropped and the new version is loaded.\nWrite mine: your version replaces the outside one when it is saved.\nKeep both: the outside version stays, and yours is saved beside it as a separate copy.\n\nUntil you choose, nothing is written over either version.',
    'Dışarıdakini koru: filex’te yapılan değişiklikler atılır, yeni sürüm yüklenir.\nBenimkini yaz: kaydedildiğinde senin sürümün dışarıdakinin üstüne yazılır.\nİkisini de tut: dışarıdaki yerinde kalır, seninki yanına ayrı bir kopya olarak kaydedilir.\n\nSen seçene kadar hiçbir sürümün üstüne yazılmaz.',
  ],
  outsideTheirs: ['Keep the outside version', 'Dışarıdakini koru'],
  outsideMine: ['Write mine', 'Benimkini yaz'],
  outsideBoth: ['Keep both', 'İkisini de tut'],
  // #151 — a save that came back in another format (a .doc as DOCX): beside
  // the document, never over it.
  bannerBeside: [
    'Saved as {format} beside the document - every save goes to {file}',
    '{format} olarak belgenin yanına kaydediliyor - her kayıt {file} dosyasına gider',
  ],
  savedBesideTitle: ['Your edit was saved as {saved}', 'Düzenlemen {saved} olarak yanına kaydedildi'],
  savedBesideBody: [
    'The editor saved {name} as {format}, which a .{ext} file cannot hold, so your edit is in {saved}, in the same folder. {name} did not change.',
    'Düzenleyici {name} dosyasını {format} biçiminde kaydetti; bir .{ext} dosyası bunu tutamadığı için düzenlemen aynı klasörde {saved} adıyla duruyor. {name} değişmedi.',
  ],
  keptBesideTitle: ['filex kept your version beside {name}', 'filex senin sürümünü {name} dosyasının yanına koydu'],
  keptBesideBody: [
    '{name} changed outside filex, so your edit was not written over it. It is in {kept}.',
    '{name} filex dışında değiştiği için düzenlemen onun üstüne yazılmadı. {kept} dosyasında duruyor.',
  ],
  savedBackTitle: ['filex saved your changes', 'filex değişikliklerini kaydetti'],
  savedBackBody: ['{name} on this computer is up to date.', 'Bu bilgisayardaki {name} güncel.'],
  writeFailedTitle: ['filex could not save {name}', 'filex {name} dosyasını kaydedemedi'],
  writeFailedKept: ['Your edit is safe here: {kept}', 'Düzenlemen şurada duruyor: {kept}'],
  writeFailedLost: [
    'The edit could not be written anywhere on this computer. Open the document in filex and download it before you quit the app.',
    'Düzenleme bu bilgisayarda hiçbir yere yazılamadı. Uygulamadan çıkmadan önce belgeyi filex’te açıp indir.',
  ],
  recoveredTitle: ['filex recovered an unsaved edit', 'filex kaydedilmemiş bir düzenlemeyi kurtardı'],
  recoveredBody: [
    '{name} was still open when filex last closed. The newer version is next to it, as {kept}.',
    '{name} filex en son kapandığında hâlâ açıktı. Yeni sürümü yanında {kept} olarak duruyor.',
  ],
  otherTitle: ['The program for documents outside filex', 'filex dışındaki belgelerin programı'],
  otherChoose: ['Choose', 'Seç'],
  otherPrograms: ['Programs', 'Programlar'],
  otherSelfMessage: ['That is filex itself. Choose the program you used before, such as Word or LibreOffice.',
    'Bu filex\'in kendisi. Daha önce kullandığın programı seç, örneğin Word ya da LibreOffice.'],
  macDefaultTitle: ['Making filex the default', "filex’i varsayılan yapmak"],
  macDefaultBody: [
    'macOS has no way for an app to set itself as the default handler, so this is done in Finder.',
    "macOS bir uygulamanın kendini varsayılan yapmasına izin vermez, bu yüzden bu iş Finder’dan yapılır.",
  ],
  macDefaultDetail: [
    'Right-click any .docx → Get Info → "Open with" → filex → Change All…',
    'Herhangi bir .docx dosyasına sağ tıkla → Bilgi Al → “Şununla aç” → filex → Tümünü Değiştir…',
  ],
  // Drafts (issue #71) — a draft's document window closing with edits in it.
  draftLeaveMessage: ['Close this draft?', 'Bu taslak kapatılsın mı?'],
  draftLeaveDetail: [
    'What was typed stays in Drafts, where it can be opened or saved later.',
    'Yazılanlar Taslaklar’da kalır; daha sonra açılabilir ya da kaydedilebilir.',
  ],
  draftLeave: ['Close', 'Kapat'],
  draftStay: ['Keep editing', 'Düzenlemeye devam et'],
  // A document window closing while its editor (an app's interface: the
  // office editor app) holds changes it has not saved: they are lost.
  unsavedLeaveMessage: ['Close {name} without saving?', '{name} kaydedilmeden kapatılsın mı?'],
  unsavedLeaveDetail: [
    'The changes made since the last save are not in the document yet. Keep editing and save to keep them.',
    'Son kayıttan sonraki değişiklikler henüz belgede değil. Saklamak için düzenlemeye devam edip kaydedin.',
  ],
  unsavedLeave: ['Close without saving', 'Kaydetmeden kapat'],
};

function openText(key: string, vars: Record<string, string> = {}): string {
  return bilingual('open', OPEN_WITH_STRINGS, key, spoken(), vars);
}

/**
 * Something the user has to be told.
 *
 * ⚠ Suppressed under the same flag that suppresses the browser: an unattended
 * run cannot dismiss a native dialog, and one left open blocks the rest of the
 * flow forever. The message still goes to the log, which is what the E2E rig
 * reads. Same convention as pickDirectory() and askChoice().
 */
async function tellUser(
  type: 'info' | 'warning' | 'error',
  title: string,
  message: string,
  detail?: string,
): Promise<void> {
  log('openwith', `${type}: ${title}`, { message, detail });
  if (process.env.FILEX_NO_BROWSER === '1') return;
  await dialog
    .showMessageBox({ type, title, message, detail, buttons: [openText('ok')] })
    .catch(() => undefined);
}

function openWithNotify(title: string, body: string): void {
  try {
    if (Notification.isSupported()) new Notification({ title, body }).show();
  } catch {
    /* a courtesy, never a failure path */
  }
}

function remoteCtx(acc: Account): RemoteContext {
  return { serverUrl: acc.serverUrl, token: acc.token };
}

/** Where an edit goes when it cannot go home. Under userData, not the OS temp
 *  dir: a folder the system may empty is not a place to keep the only copy of
 *  someone's work. The message names this path for the user to open, so on
 *  the Store build it is where Explorer can see it (src/channel.ts). */
function openWithRecoveryDir(): string {
  return path.join(explorerVisibleRoot(CURRENT_CHANNEL, app.getPath('userData'), app.getPath('home')), 'openwith-recovered');
}

/**
 * Where saves brought home from the server are spooled before they go
 * anywhere (openwith-io.ts downloadToSpool): a folder of the app's own under
 * userData, so a save of several GB is never held in memory and never sits
 * half-written beside the person's document. Emptied at every start; a
 * session's own go when it ends.
 */
function openWithSpoolDir(): string {
  return path.join(app.getPath('userData'), 'openwith-spool');
}

/** The spool a session's downloads go to: its own tag, so its leftovers can be found. */
function spoolFor(live: LiveOpenWith): { dir: string; tag: string } {
  return { dir: openWithSpoolDir(), tag: live.record.id };
}

/** How many times a document saved again while it goes up at opening is
 *  read and sent again before the opening gives up. */
const SEND_ATTEMPTS = 4;

/**
 * The document, sent as a version of itself (openwith-io.ts sendWorkingCopy:
 * read a part at a time and held to that version). Saved again while it goes
 * up, it is read again and sent again from the start - a few times, then the
 * opening says so. The version sent.
 */
async function sendHeldToVersion(
  acc: Account,
  ctx: RemoteContext,
  dir: string,
  basename: string,
  localPath: string,
  first: LocalVersion,
): Promise<LocalVersion> {
  let version = first;
  for (let attempt = 1; ; attempt++) {
    try {
      await sendWorkingCopy(ctx, dir, basename, { path: localPath, version }, { limitBytes: serverUploadLimit(acc.id), placeOf: placeOnThisComputer });
      return version;
    } catch (err) {
      if (!(err instanceof SourceChangedError) || attempt >= SEND_ATTEMPTS) throw err;
      log('openwith', 'the document changed while it went up - reading it again', { localPath, attempt });
      await new Promise((r) => setTimeout(r, 1000 * attempt));
      const again = await hashLocalVersion(localPath);
      if (!again) throw new Error('the document is not there any more');
      version = again;
    }
  }
}

/** Documents arriving from any of the three OS routes land here. */
function queueOpenWith(paths: string[]): void {
  if (masSandbox(CURRENT_CHANNEL)) {
    if (paths.length) log('openwith', 'this copy opens no documents from Finder (App Sandbox); ignored', { count: paths.length });
    return;
  }
  for (const p of paths) {
    if (p && !openWithQueue.includes(p)) openWithQueue.push(p);
  }
  if (!openWithArmed || !openWithQueue.length) return;
  if (openWithFlush) clearTimeout(openWithFlush);
  openWithFlush = setTimeout(() => {
    openWithFlush = null;
    const batch = openWithQueue;
    openWithQueue = [];
    void openDocuments(batch);
  }, OPEN_WITH_BATCH_MS);
}

/** Called once the app is ready, to release anything the OS delivered early. */
function armOpenWith(): void {
  openWithArmed = true;
  if (openWithQueue.length) queueOpenWith([]);
  if (sendTray.pending()) queueSend([]);
}

// ─────────────────────────── "Send to filex" ───────────────────────────
//
// src/send.ts says how the pieces fit. This half gathers what the menu
// entries hand over, brings the window up with the question "where?", and
// hands the page the files once it is answered.

const sendTray = new SendTray();
/** The plans being uploaded, by batch id: the page asks for their files a
 *  part at a time, by number - it is never given a path, and cannot name one. */
const sendPlans = new Map<string, SendPlan>();
let sendFlush: ReturnType<typeof setTimeout> | null = null;

/** Explorer starts the app once per selected file: wait for this much quiet
 *  before the window is brought up. What comes later still joins (SendTray). */
const SEND_BATCH_MS = 500;

/** The batch whose "sign in first" was said: once for each, however many
 *  times the menu entry was used meanwhile. */
let sendSaid = '';

function queueSend(paths: string[], cut = false): void {
  sendTray.add(paths);
  if (cut) void tellUser('warning', openText('sendCutTitle'), openText('sendCutDetail'));
  if (!openWithArmed || !sendTray.pending()) return;
  if (sendFlush) clearTimeout(sendFlush);
  sendFlush = setTimeout(() => {
    sendFlush = null;
    void offerSend();
  }, SEND_BATCH_MS);
}

async function offerSend(): Promise<void> {
  const batch = sendTray.pending();
  if (!batch) return;
  const { items, missing } = await describeSend(batch.paths);
  log('send', 'files handed over by the system', { items: items.length, missing: missing.length });
  if (!items.length) {
    sendTray.drop(batch.id);
    await tellUser('warning', openText('sendNothingTitle'), missing.map((p) => path.basename(p) || p).join('\n'), openText('sendNothingDetail'));
    return;
  }
  const name = items[0]!.name;
  const said = sendSaid === batch.id;
  sendSaid = batch.id;
  if (!state.accounts.length) {
    // The batch waits: the window that opens after the sign-in asks for it.
    openShell('/connect', 'filex - Connect');
    if (said) return;
    await tellUser('info', openText('signInTitle'), openText('sendSignIn', { name }));
    return;
  }
  openMainWindow();
  mainWindow?.webContents.send('send:offer');
  if (!said && !liveAccounts().length) {
    await tellUser('info', openText('signedOutTitle'), name, openText('sendSignedOut'));
  }
}

/** The batch the window has to ask about, named for its title. */
async function pendingSend(): Promise<{ id: string; names: string[] } | null> {
  const batch = sendTray.pending();
  if (!batch) return null;
  const { items } = await describeSend(batch.paths);
  return items.length ? { id: batch.id, names: items.map((i) => i.name) } : null;
}

/** A folder was chosen: walk what was picked. The page gets the shape of it,
 *  without paths; null when it was taken already, or is gone.
 *
 *  ⚠⚠ `encrypted`: the chosen folder encrypts what goes into it. Into any
 *  other, files that an encrypted folder or a vault holds go only on the
 *  person's word, and so do files nothing is known of (filex-place.ts).
 *  `refused` when they said no, or there was no window to ask in. */
async function takeSend(id: string, encrypted: boolean): Promise<{ dirs: string[]; count: number; unreadable: string[] } | { refused: true } | null> {
  const batch = sendTray.take(id);
  if (!batch) return null;
  const { items, missing } = await describeSend(batch.paths);
  const plan = await planSend(items);
  plan.unreadable.push(...missing.map((p) => path.basename(p)).filter(Boolean));
  if (!encrypted && !(await mayBeReadable(plan.files.map((f) => f.path)))) return { refused: true };
  sendPlans.set(id, plan);
  log('send', 'sending', { files: plan.files.length, folders: plan.dirs.length, unreadable: plan.unreadable.length });
  return { dirs: plan.dirs, count: plan.files.length, unreadable: plan.unreadable };
}

/** Whether these files may go where they are not encrypted: the person is
 *  asked when one comes from an encrypted folder, or may. */
async function mayBeReadable(files: string[]): Promise<boolean> {
  const from = await encryptedSource(files, thisComputer());
  if (!from || (await askSendReadable(path.basename(from.file), from.why))) return true;
  log('send', 'not sent: it comes from an encrypted folder, or may', { why: from.why });
  return false;
}

/** Files of an encrypted folder are about to go where anybody may read them. */
async function askSendReadable(name: string, why: SendSource): Promise<boolean> {
  if (!mainWindow || mainWindow.isDestroyed()) return false;
  const answer = await askChoice(
    {
      type: 'warning',
      message: driveText(`send_${why}`, { name }),
      detail: driveText('sendDetail'),
      buttons: [driveText('sendCancel'), driveText('sendAnyway')],
      defaultId: 0,
      cancelId: 0,
      noLink: true,
    },
    { hook: 'FILEX_TEST_SEND_CHOICE', parent: mainWindow },
  );
  return answer === 1;
}

/**
 * Puts the next part of a plan's files into the page's own hidden file input,
 * as the system's file dialog would, and says which they are: real File objects,
 * read from the disk as they are sent, with nothing held in memory and
 * everything the explorer's upload can do with a picked file (a resume after
 * a restart, encryption).
 *
 * ⚠ Through the DevTools protocol, the one way Chromium has to fill a file
 * input from outside the page. The page is given files, never the means to
 * name one: the paths come from the system's menu alone (sendPathsFrom).
 */
async function fillSendInput(
  wc: Electron.WebContents,
  id: string,
  from: number,
): Promise<{ next: number; files: Array<{ name: string; dir: string }>; unreadable: string[] }> {
  const plan = sendPlans.get(id);
  if (!plan) throw new Error('there is nothing to send any more');
  const part = plan.files.slice(from, from + SEND_CHUNK);
  const there = await Promise.all(part.map((f) => stillInside(f)));
  const files = part.filter((_, i) => there[i]);
  const answer = {
    next: from + part.length,
    files: files.map((f) => ({ name: f.name, dir: f.dir })),
    unreadable: part.filter((_, i) => !there[i]).map((f) => (f.dir ? f.dir + '/' : '') + f.name),
  };
  if (!files.length) return answer;
  const mine = !wc.debugger.isAttached();
  if (mine) wc.debugger.attach('1.3');
  try {
    const found = (await wc.debugger.sendCommand('Runtime.evaluate', {
      expression: "document.getElementById('send-files')",
    })) as { result?: { objectId?: string } };
    const objectId = found.result?.objectId;
    if (!objectId) throw new Error('the window has no place for the files');
    await wc.debugger.sendCommand('DOM.setFileInputFiles', { files: files.map((f) => f.path), objectId });
  } finally {
    if (mine) wc.debugger.detach();
  }
  return answer;
}

/** Sent, refused or cancelled: nothing of the batch is kept. */
function endSend(id: string): void {
  sendTray.drop(id);
  sendPlans.delete(id);
}

function sendMenuRoute(): SendMenuRoute {
  return sendMenuRouteFor({
    platform: process.platform,
    channel: CURRENT_CHANNEL,
    packaged: app.isPackaged,
    portable: portable.portable,
    testRun: process.env.FILEX_NO_BROWSER === '1',
  });
}

/** What the package's own desktop entry starts: the launcher beside the
 *  Electron binary (build/linux/launcher.sh), or the AppImage. */
function linuxProgram(): string {
  if (process.env.APPIMAGE) return process.env.APPIMAGE;
  const launcher = process.execPath.replace(/-bin$/, '');
  return fs.existsSync(launcher) ? launcher : process.execPath;
}

/** Is one of these programs on the PATH? */
function onPath(names: readonly string[]): boolean {
  const dirs = (process.env.PATH || '/usr/local/bin:/usr/bin:/bin').split(path.delimiter).filter(Boolean);
  return dirs.some((d) => names.some((n) => fs.existsSync(path.join(d, n))));
}

/**
 * Linux: the entry of every file manager that is installed, written at each
 * start (only what differs) and again when the language changes; the ones of
 * another language or of a file manager that is gone are removed.
 */
async function registerLinuxSendMenu(): Promise<void> {
  if (sendMenuRoute() !== 'linux') return;
  const managers = (Object.keys(FILE_MANAGERS) as FileManager[]).filter((m) => onPath(FILE_MANAGERS[m]));
  const want = state.sendMenuOff ? [] : linuxMenuFiles(linuxProgram(), managers, spoken().own);
  try {
    for (const f of want) {
      const file = path.join(userDataHome(), f.rel);
      await writeOrRemove(file, f.body);
      await fs.promises.chmod(file, f.mode);
    }
    for (const rel of linuxMenuPaths()) {
      if (!want.some((f) => f.rel === rel)) await writeOrRemove(path.join(userDataHome(), rel), null);
    }
  } catch (err) {
    log('send', 'could not write the file manager entry', String((err as Error)?.message ?? err));
  }
}

function macServiceDir(): string {
  return path.join(app.getPath('home'), 'Library', 'Services', MAC_SERVICE);
}

function sendMenuState(): { route: SendMenuRoute; on: boolean } {
  const route = sendMenuRoute();
  return { route, on: route === 'mac' ? fs.existsSync(macServiceDir()) : route === 'linux' ? !state.sendMenuOff : route !== 'none' };
}

/** macOS: the Quick Action in Finder's menu, on or off (src/send-menu.ts). */
async function setMacSendMenu(on: boolean): Promise<void> {
  if (sendMenuRoute() !== 'mac') return;
  const dir = macServiceDir();
  const bundle = macAppBundle(process.execPath);
  if (on && bundle) {
    for (const f of macServiceFiles(bundle, spoken().own)) await writeOrRemove(path.join(dir, f.rel), f.body);
  } else {
    await fs.promises.rm(dir, { recursive: true, force: true });
  }
  // The services menu is read again; without it the entry shows at the next sign-in.
  const r = await runQuiet('/System/Library/CoreServices/pbs', ['-update']);
  if (r.code !== 0) log('send', 'could not have the services read again', r.out);
}

/** An entry that is there says the language and the place of the app as they are now. */
function assertSendMenu(): void {
  if (sendMenuRoute() === 'linux') void registerLinuxSendMenu();
  else if (sendMenuRoute() === 'mac' && sendMenuState().on) {
    void setMacSendMenu(true).catch((err) => log('send', 'could not renew the Finder entry', String((err as Error)?.message ?? err)));
  }
}

async function openDocuments(paths: string[]): Promise<void> {
  const docs: string[] = [];
  const refused: string[] = [];
  for (const raw of paths) {
    const p = path.resolve(String(raw));
    const st = await fs.promises.stat(p).catch(() => null);
    if (!st?.isFile()) {
      refused.push(p);
      continue;
    }
    docs.push(p);
  }
  if (refused.length) {
    await tellUser(
      'warning',
      openText('notFileTitle'),
      refused.map((p) => path.basename(p)).join('\n'),
      openText('notFileDetail'),
    );
  }
  // Which of them filex holds already. A synced one opens its server's file.
  const places = new Map<string, Place>();
  for (const doc of [...docs]) {
    const synced = state.accounts.some((a) => resolveSyncTwin(doc, accountPairs(a.id)));
    const place: Place = synced ? { at: 'here' } : await placeOnThisComputer(doc);
    places.set(doc, place);
    // A document filex has no file for on a server goes to the program chosen
    // for those.
    if (state.otherProgram?.on && !synced && place.at !== 'server' && handToOtherProgram(doc)) docs.splice(docs.indexOf(doc), 1);
  }
  if (!docs.length) return;

  if (!state.accounts.length) {
    openShell('/connect', 'filex - Connect');
    await tellUser(
      'info',
      openText('signInTitle'),
      openText('signInBody', { name: path.basename(docs[0]!) }),
      openText('signInDetail'),
    );
    return;
  }
  if (!liveAccounts().length) {
    openMainWindow();
    await tellUser('info', openText('signedOutTitle'), path.basename(docs[0]!), openText('signedOutDetail', { name: path.basename(docs[0]!) }));
    return;
  }

  // Which server opens what (app-kinds.ts): read again unless it was just
  // read - an app installed a minute ago opens its kind on the next
  // double-click. A server that cannot be asked keeps what it last said.
  await refreshAppKinds({ maxAgeMs: OPEN_FRESH_MS });

  /** Documents no server opens, by kind: said once per kind, after the rest opened. */
  const nobody = new Map<string, string[]>();
  for (const doc of docs) {
    // Already open, or being opened: brought forward (openOneDocument), not
    // a second question about which server opens it.
    if (focusIfOpen(doc)) continue;
    // On a filex drive it is the server's own file: no working copy, and the
    // person joins whoever is editing it.
    const place = places.get(doc)!;
    if (place.at === 'held') {
      openWithError = await tellHeld(doc, place);
      continue;
    }
    const candidates = place.at === 'server'
      ? candidatesFor(doc, appKinds.servers.filter((s) => place.accountIds.includes(s.accountId)), accountOrder().filter((id) => place.accountIds.includes(id)))
      : candidatesFor(doc, appKinds.servers, accountOrder());
    if (!candidates.length) {
      const kind = choiceKey(doc);
      nobody.set(kind, [...(nobody.get(kind) ?? []), path.basename(doc)]);
      log('openwith', 'no server opens this kind', { doc, kind });
      continue;
    }
    const chosen = await chooseServer(doc, candidates);
    const acc = chosen ? state.accounts.find((a) => a.id === chosen.accountId) : null;
    if (!chosen || !acc) continue;
    if (place.at === 'server') {
      openDriveDocument(acc, place.remote, doc, chosen.app);
      openWithError = null;
      continue;
    }
    try {
      await openOneDocument(acc, doc, chosen.app);
      openWithError = null;
    } catch (err) {
      // A drive that came after the first look.
      if (err instanceof HeldDocument) {
        openWithError = await tellHeld(doc, err.place);
        continue;
      }
      const msg = String((err as Error)?.message ?? err);
      openWithError = msg;
      log('openwith', 'open failed', { doc, error: msg });
      await tellUser(
        'error',
        openText('openFailedTitle', { name: path.basename(doc) }),
        msg,
        openText('openFailedDetail'),
      );
    }
  }
  for (const [kind, names] of nobody) await tellNobodyOpens(kind, names);
}

/** The windows of documents opened from a drive, by account and server path. */
const driveDocuments = new Map<string, BrowserWindow>();

function openDriveDocument(acc: Account, remote: string, localPath: string, app: string | null): void {
  const key = `${acc.id}\u0000${remote}`;
  const open = driveDocuments.get(key);
  if (open && !open.isDestroyed()) {
    showWindow(open);
    focusWindow(open);
    return;
  }
  log('openwith', 'on a filex drive: opens on the server, no copy', { remote });
  const win = makeDocumentWindow(acc, editRouteUrl(acc, remote, app), path.basename(localPath), 'editor');
  driveDocuments.set(key, win);
  win.on('closed', () => {
    if (driveDocuments.get(key) === win) driveDocuments.delete(key);
  });
}

/** What a document of this computer lies on (src/filex-place.ts). */
function placeOnThisComputer(doc: string): Promise<Place> {
  return placeOf(doc, thisComputer());
}

function thisComputer(): PlaceDeps {
  const said = (file: string, args: string[]) => new Promise<string>((resolve, reject) => {
    execFile(file, args, { windowsHide: true, timeout: 10_000, maxBuffer: 4 * 1024 * 1024 }, (err, out) => (err ? reject(err) : resolve(String(out))));
  });
  const system = (exe: string) => path.join(process.env.SystemRoot ?? 'C:\\Windows', 'System32', exe);
  return {
    platform: process.platform,
    accounts: () => state.accounts,
    ownDrive: async (file) => (await drives?.resolve(file)) ?? null,
    status: drivesOnThisComputer,
    storages: async (id) => {
      const acc = state.accounts.find((a) => a.id === id && !a.signedOut);
      return acc ? listStorages(remoteCtx(acc)) : [];
    },
    realpath: (file) => fs.promises.realpath(file),
    mounts: () => (process.platform === 'linux' ? fs.promises.readFile('/proc/self/mountinfo', 'utf8') : said('/sbin/mount', [])),
    fsType: async (file) => (await fs.promises.statfs(file)).type,
    volume: (root) => said(system('fsutil.exe'), ['fsinfo', 'volumeinfo', root]),
    mapping: (letter) => said(system('net.exe'), ['use', letter]),
    log: (step, detail) => log('openwith', step, detail),
  };
}

/** Says why a document was not opened, and what to do. Answers it. */
async function tellHeld(doc: string, place: Exclude<Place, { at: 'here' }>): Promise<string> {
  const why: HeldWhy = place.at === 'held' ? place.why : 'silent';
  const name = path.basename(doc);
  const said = driveText(`held_${why}`, { name, server: place.at === 'held' ? place.where : '' });
  await tellUser('error', driveText('heldTitle', { name }), said, driveText('heldDetail'));
  return said;
}

/** Hands a document to the program chosen for those outside filex
 *  (src/other-program.ts). False: it did not start, and filex opens it. */
function handToOtherProgram(doc: string): boolean {
  const cmd = openWithProgram(state.otherProgram?.program ?? '', doc, {
    platform: process.platform,
    exe: process.execPath,
    desktopEntry: LINUX_DESKTOP_ENTRY,
  });
  if (!cmd || (path.isAbsolute(cmd.file) && !fs.existsSync(cmd.file))) return false;
  try {
    const child = spawn(cmd.file, cmd.args, { detached: true, stdio: 'ignore' });
    child.on('error', (err) => {
      log('openwith', 'the other program did not start', { error: err.message });
      void tellUser('error', openText('openFailedTitle', { name: path.basename(doc) }), err.message, openText('openFailedDetail'));
    });
    child.unref();
    return true;
  } catch (err) {
    log('openwith', 'the other program did not start', { error: String((err as Error)?.message ?? err) });
    return false;
  }
}

/** Settings → the program for documents outside filex. */
async function pickOtherProgram(parent: BrowserWindow | null): Promise<string | null> {
  const preset = process.env.FILEX_NO_BROWSER === '1' ? process.env.FILEX_TEST_PICK_PROGRAM : undefined;
  if (preset !== undefined) return preset || null;
  const opts: Electron.OpenDialogOptions = {
    title: openText('otherTitle'),
    buttonLabel: openText('otherChoose'),
    properties: ['openFile'],
    ...(process.platform === 'win32'
      ? { defaultPath: process.env.ProgramFiles, filters: [{ name: openText('otherPrograms'), extensions: ['exe'] }] }
      : { defaultPath: IS_MAC ? '/Applications' : '/usr/bin' }),
  };
  const r = parent ? await dialog.showOpenDialog(parent, opts) : await dialog.showOpenDialog(opts);
  return r.canceled ? null : (r.filePaths[0] ?? null);
}

/** How fresh what the servers open must be at a double-click. */
const OPEN_FRESH_MS = 60_000;

/** The largest file an account's server takes (its capabilities'
 *  `upload_limit_mb`, read with what it opens); 0 is no limit, or not known. */
function serverUploadLimit(accountId: string): number {
  return appKinds.servers.find((s) => s.accountId === accountId)?.uploadLimit ?? 0;
}

/** The accounts whose servers are asked: signed in, the active one first. */
function liveAccounts(): Account[] {
  const active = activeAccount(state);
  const live = state.accounts.filter((a) => !a.signedOut);
  return active && !active.signedOut ? [active, ...live.filter((a) => a.id !== active.id)] : live;
}

function accountOrder(): string[] {
  return liveAccounts().map((a) => a.id);
}

/** How a server is named to the person: its host, and the account where two share it. */
function serverName(accountId: string): string {
  const acc = state.accounts.find((a) => a.id === accountId);
  if (!acc) return '';
  let host = acc.serverUrl;
  try {
    host = new URL(acc.serverUrl).host;
  } catch {
    /* the address as stored */
  }
  const twins = state.accounts.filter((a) => a.id !== acc.id && a.serverUrl === acc.serverUrl).length;
  return twins ? `${acc.email} @ ${host}` : host;
}

function candidateLabel(c: Candidate): string {
  const server = serverName(c.accountId);
  if (c.via === 'document-server') return openText('openerDocumentServer', { server });
  return openText('openerApp', { app: labelIn(c.label, effectiveLocale()) || c.plugin || '', server });
}

/**
 * Which server opens `doc`: the one whose sync folder holds it (the twin is
 * the server's own file, no copy is made), else the one there is or the one
 * the person chose for the kind before, else asked - the servers that open
 * it, a button each, with "always open .<kind> files there". null: cancelled.
 */
async function chooseServer(doc: string, candidates: Candidate[]): Promise<Candidate | null> {
  const twin = candidates.find((c) => resolveSyncTwin(doc, accountPairs(c.accountId)));
  if (twin) return twin;
  const kind = choiceKey(doc);
  const pick = pickCandidate(candidates, appKinds.choices[kind] ?? null);
  if (pick.kind === 'one') return pick.candidate;
  if (pick.kind === 'none') return null;
  if (appKinds.choices[kind]) {
    // A remembered choice that no longer holds is not kept to be followed later.
    delete appKinds.choices[kind];
    saveAppKinds();
  }
  log('openwith', 'more than one server opens this kind', { doc, kind, servers: pick.candidates.map((c) => c.accountId) });
  // An unattended run cannot answer a dialog (tellUser): the first, as listed.
  if (process.env.FILEX_NO_BROWSER === '1') return pick.candidates[0]!;
  const name = path.basename(doc);
  const answer = await dialog
    .showMessageBox({
      type: 'question',
      title: openText('chooseTitle', { name }),
      message: openText('chooseMessage', { name, kind }),
      buttons: [...pick.candidates.map(candidateLabel), openText('cancel')],
      cancelId: pick.candidates.length,
      defaultId: 0,
      checkboxLabel: openText('chooseRemember', { kind }),
      checkboxChecked: false,
    })
    .catch(() => null);
  const chosen = answer ? pick.candidates[answer.response] : undefined;
  if (!chosen) return null;
  if (answer?.checkboxChecked) {
    appKinds.choices[kind] = { accountId: chosen.accountId, app: chosen.app };
    saveAppKinds();
  }
  return chosen;
}

/** No server opens these documents: said so, with what the servers do open. */
async function tellNobodyOpens(kind: string, names: string[]): Promise<void> {
  const kinds = kindRows(appKinds.servers).map((r) => '.' + r.ext);
  const office = appKinds.servers.some((s) => s.documentServer) ? OFFICE_EXTENSIONS.map((e) => '.' + e) : [];
  const all = [...new Set([...office, ...kinds])].sort();
  const unasked = liveAccounts().filter((a) => !appKinds.servers.some((s) => s.accountId === a.id)).map((a) => serverName(a.id));
  const detail = [
    openText('nobodyOpensDetail'),
    all.length ? openText('nobodyOpensKinds', { kinds: all.join('  ') }) : openText('nobodyOpensNone'),
    ...(unasked.length ? [openText('nobodyOpensUnasked', { servers: unasked.join(', ') })] : []),
  ].join('\n\n');
  await tellUser('info', openText('nobodyOpensTitle', { kind: kind || '?' }), names.join('\n'), detail);
}

/** Documents between the double-click and their editor (OpeningDocs). */
const openingDocs = new OpeningDocs(process.platform);

/**
 * ⚠ One document, one editor. Double-clicking a file that is already open —
 * easy to do, since the app does not put itself in front of you — would
 * otherwise make a SECOND working copy of the same document, with two
 * sessions writing back to one path: whichever saved last would win, and the
 * other person's edit would vanish without a word. True: it is open (brought
 * forward) or being opened.
 */
function focusIfOpen(localPath: string): boolean {
  const already = [...liveOpenWith.values()].find(
    (l) => !l.closing && sameLocalPath(l.record.localPath, localPath),
  );
  if (already && !already.window.isDestroyed()) {
    showWindow(already.window);
    focusWindow(already.window);
    log('openwith', 'already open - focusing it', { localPath });
    return true;
  }
  return false;
}

/** `app`: the window's `app=` - how the chosen server opens it (app-kinds.ts candidatesFor). */
async function openOneDocument(acc: Account, localPath: string, app: string | null): Promise<void> {
  if (focusIfOpen(localPath)) return;

  // ⚠ …and one that is still being opened. The check above only knows
  // documents whose editor is up, which is after the working copy has gone
  // up: a second double-click in that time opened a second session.
  if (!openingDocs.begin(localPath)) {
    log('openwith', 'already being opened', { localPath });
    return;
  }
  try {
    if (app) log('openwith', 'opens in an app', { localPath, app, account: acc.id });
    const twin = resolveSyncTwin(localPath, accountPairs(acc.id), {
      serverRel: (pairId, rel) => serverRelFor(rel, engineNamePairings(pairId)),
    });
    if (twin) {
      log('openwith', 'synced twin', { localPath, remote: twin.remote, pair: twin.pairId });
      openEditorWindow(acc, twin.remote, localPath, 'twin', app);
      return;
    }
    // The upload is the slow part (up to the server's limit), and nothing was on screen
    // until the editor came up: said once it takes a moment.
    const slow = setTimeout(
      () => openWithNotify(openText('openingTitle', { name: path.basename(localPath) }), openText('openingBody')),
      1500,
    );
    try {
      await openViaScratch(acc, localPath, app);
    } finally {
      clearTimeout(slow);
    }
  } finally {
    openingDocs.end(localPath);
  }
}

/**
 * The account's scratch storage, discovered once and remembered.
 *
 * ⚠ Tries every storage rather than trusting the first. A read-only storage
 * (an archive mount, someone else's share) is a perfectly ordinary first entry
 * in the list, and picking it would make the feature fail for that account with
 * a permissions error every single time.
 */
async function scratchStorageFor(acc: Account, ctx: RemoteContext): Promise<string> {
  const all = await listStorages(ctx);
  if (!all.length) throw new Error('this account has no storage to work in');
  const ordered = acc.openWithStorage
    ? [acc.openWithStorage, ...all.filter((s) => s !== acc.openWithStorage)]
    : all;
  let last: Error | null = null;
  for (const storage of ordered) {
    try {
      await ensureScratchDir(ctx, storage);
      if (acc.openWithStorage !== storage) {
        acc.openWithStorage = storage;
        saveState(state);
      }
      return storage;
    } catch (err) {
      last = err as Error;
    }
  }
  throw last ?? new Error('no writable storage on this account');
}

async function openViaScratch(acc: Account, localPath: string, app: string | null): Promise<void> {
  const ctx = remoteCtx(acc);
  // The version the document is (#184): what every later save is held to -
  // a save goes over the document only while it is still what filex read
  // here, or what filex itself wrote last. Hashed, not read into memory.
  const read = await hashLocalVersion(localPath);
  if (!read) throw new Error('the document is not there any more');
  const storage = await scratchStorageFor(acc, ctx);
  const dir = scratchRemoteDir(storage);
  const id = newSessionId();
  const basename = scratchBasename(localPath, id);
  // In parts from 8 MiB up, resumable, up to the server's own limit, read
  // from the file a part at a time and held to that version
  // (openwith-io.ts sendWorkingCopy); the server checks the hash.
  const version = await sendHeldToVersion(acc, ctx, dir, basename, localPath, read);
  const seen = await statRemote(ctx, dir, basename);
  const now = new Date().toISOString();
  const record: OpenWithSession = {
    id,
    accountId: acc.id,
    serverUrl: acc.serverUrl,
    storage,
    localPath,
    remote: scratchRemotePath(storage, basename),
    createdAt: now,
    updatedAt: now,
    seen,
    ownerPid: process.pid,
    retired: [],
    beside: [],
  };
  // ⚠ On disk BEFORE the window opens. A crash between the upload and the first
  // save must still leave something the next start can find, clean up and — if
  // the copy moved on — recover an edit from.
  await sessionStore?.put(record);
  log('openwith', 'scratch copy', { localPath, remote: record.remote });

  const win = openEditorWindow(acc, record.remote, localPath, 'scratch', app);
  const live: LiveOpenWith = {
    record,
    window: win,
    timer: null,
    busy: false,
    closing: false,
    until: 0,
    hardUntil: 0,
    wroteBack: false,
    monitor: new LocalDocMonitor({
      path: localPath,
      baseline: version,
      onChange: (outside) => {
        const l = liveOpenWith.get(id);
        if (l) void queueOutside(l, () => takeOutsideChange(l, { version: outside }));
      },
      onError: (err) => log('openwith', 'watching the document', String((err as Error)?.message ?? err)),
    }),
    retired: [],
    outside: null,
    fork: null,
    beside: null,
    page: { speaks: false, edited: false },
    app,
    seq: 0,
    outsideBusy: Promise.resolve(),
  };
  liveOpenWith.set(id, live);
  live.monitor.start();
  win.on('closed', () => void beginOpenWithGrace(id));
  live.timer = setInterval(() => void pollOpenWith(id), openWithPollMs());
}

/* === yeni-pencere:v1 — document windows open frameless (the maintainer, 2026-09-16) ===
 *
 * The OS title bar goes; the native window controls sit as an overlay in the
 * top-right OVER the document, and a thin strip along the very top edge drags
 * the window. OnlyOffice runs in a CROSS-ORIGIN iframe (docs.example.com), so its
 * own top bar cannot be made draggable from here — the top-edge strip is the
 * closest achievable to "grab OnlyOffice's top bar to move the window", and it
 * is kept thin on purpose so OnlyOffice's own menu row stays clickable.
 */
const DOC_CTL_H = 36; // the reserved top bar's height (our controls live in it)
const IS_MAC = process.platform === 'darwin';

/**
 * Frameless document-window chrome, cross-platform:
 *  - macOS: `hiddenInset` HIDES the bar but KEEPS the native traffic-light
 *    buttons (top-left, the Mac convention). We add only a drag strip.
 *  - Windows / Linux: no OS caption at all (`frame:false`); we draw our OWN
 *    minimize / maximize / close in the top-right (docChromeScript). OS window
 *    chrome is the one place surface-specific code is the right answer.
 */
function docWindowChrome() {
  return IS_MAC
    ? { titleBarStyle: 'hiddenInset' as const, trafficLightPosition: { x: 12, y: 11 } }
    : { frame: false };
}

/** Injected into a document window's page: a slim top BAR that RESERVES its own
 *  height (the page content is pushed down by it) so it never sits on top of the
 *  viewer's own top row — OnlyOffice's profile/share is in the top-right and our
 *  close button was landing on it. The bar is the drag handle; on Windows/Linux
 *  it carries OUR minimize/maximize/close on the right, on macOS it stays empty
 *  on the right and the native traffic lights float over its left (hiddenInset).
 *  Idempotent, re-applied on every load (the editor page navigates within itself
 *  — a sign-in bounce, a reload after save). Buttons call `window.filexWin.*`
 *  (preload-editor); they opt out of the drag region or it swallows their click.
 *
 *  ⚠ The reserve is core's own contract, `--fe-overlay-top` (packages/core
 *  styles/variables.css, base.css `.fe-modal__backdrop`): the bar's height on
 *  `:root`, and every window-sized layer core draws starts below it - the
 *  chromeless viewer (its card is `100vh - --fe-overlay-top`) and any dialog
 *  opened over it, as in the main window (ui/app.html sets it to its title
 *  bar). It used to be an `!important` patch on the chromeless backdrop's
 *  padding, which moved the viewer and nothing else: a dialog opened in a
 *  document window still started under the bar. `:root` beats core's
 *  `:where(:root)` default whichever stylesheet loads last, so nothing here
 *  needs `!important`. The web keeps the default, 0. */
function docChromeScript(): string {
  const H = DOC_CTL_H;
  const controls = IS_MAC
    ? ''
    : `
      const ctl = document.createElement('div');
      ctl.style.cssText = 'margin-left:auto;display:flex;height:100%;-webkit-app-region:no-drag;';
      const mk = (label, svg, fn, danger) => {
        const b = document.createElement('button');
        b.type = 'button'; b.setAttribute('aria-label', label); b.title = label;
        b.innerHTML = svg;
        b.style.cssText = 'width:46px;height:100%;display:flex;align-items:center;justify-content:center;border:0;background:transparent;color:var(--fe-text-muted,#8a94a6);cursor:pointer;-webkit-app-region:no-drag;transition:background .12s,color .12s;';
        // The same danger pair as the main window's close button (ui/app.html
        // #winctl): one red for every window of the app, and the theme's own.
        b.onmouseenter = () => { b.style.background = danger ? 'var(--fe-danger,#dc2626)' : 'var(--fe-bg-hover,rgba(128,128,128,.16))'; b.style.color = danger ? 'var(--fe-text-on-primary,#ffffff)' : 'var(--fe-text,#e6eaf0)'; };
        b.onmouseleave = () => { b.style.background = 'transparent'; b.style.color = 'var(--fe-text-muted,#8a94a6)'; };
        b.onclick = fn;
        return b;
      };
      const S = 'width="11" height="11" viewBox="0 0 11 11" fill="none" stroke="currentColor" stroke-width="1.1"';
      ctl.appendChild(mk('Minimize', '<svg '+S+'><line x1="1" y1="6" x2="10" y2="6"/></svg>', () => window.filexWin && window.filexWin.minimize()));
      ctl.appendChild(mk('Maximize', '<svg '+S+'><rect x="1.2" y="1.2" width="8.6" height="8.6" rx="1"/></svg>', () => window.filexWin && window.filexWin.toggleMaximize()));
      ctl.appendChild(mk('Close', '<svg '+S+'><line x1="1.5" y1="1.5" x2="9.5" y2="9.5"/><line x1="9.5" y1="1.5" x2="1.5" y2="9.5"/></svg>', () => window.filexWin && window.filexWin.close(), true));
      bar.appendChild(ctl);`;
  return `(() => {
    if (!document.getElementById('filex-winbar-style')) {
      const st = document.createElement('style');
      st.id = 'filex-winbar-style';
      st.textContent = ':root{--fe-overlay-top:${H}px}';
      document.head.appendChild(st);
    }
    if (!document.getElementById('filex-winbar')) {
      const bar = document.createElement('div');
      bar.id = 'filex-winbar';
      bar.style.cssText = 'position:fixed;top:0;left:0;right:0;height:${H}px;z-index:2147483647;-webkit-app-region:drag;display:flex;align-items:stretch;background:var(--fe-bg-elev,#1a1d23);border-bottom:1px solid var(--fe-border,rgba(128,128,128,.18));';${controls}
      (document.body || document.documentElement).appendChild(bar);
    }
  })();`;
}

/** The `/files/edit` URL for a remote path, in edit mode, with the window's
 *  `app=` choice when it has one (openwith.ts documentRouteUrl). */
function editRouteUrl(acc: Account, remote: string, app?: string | null): string {
  return documentRouteUrl(acc.serverUrl, remote, app);
}

/** Windows the app itself is moving to another page (an outside change's
 *  new working copy, after the person chose it): the page's "leave?" is not
 *  asked again - the person has just answered it. Cleared at the next load. */
const quietUnload = new WeakSet<BrowserWindow>();

/**
 * The shared shell for BOTH document windows — the in-app viewer
 * (openViewerWindow) and the OS open-with editor (openEditorWindow). Frameless,
 * our own controls (docWindowChrome + docChromeScript), the title pinned so the
 * admin SPA cannot overwrite it with the Branding name, and external links
 * pushed to the browser. `extraInject` adds to the page on every load — the
 * open-with flow uses it for its "editing a copy" banner. `kind` names the
 * window in the log: every document window is watched (src/doc-diag.ts) and
 * leaves [docwin] / [docreq] lines when it hangs, crashes or its requests
 * fail or stall.
 *
 * ⚠ NOT the app's preload. The page is remote content; handing it `filexApp`
 * would put account tokens and the sync engine one `window.filexApp` away from
 * whatever that origin serves. The credential arrives through the header
 * injector (wireWebRequest); the editor preload carries only the
 * `filexDesktop` flag and the controls-only `filexWin` bridge.
 */
function makeDocumentWindow(
  acc: Account,
  url: string,
  title: string,
  kind: DocKind,
  extraInject?: () => string,
): BrowserWindow {
  const win = new BrowserWindow({
    width: 1280,
    height: 860,
    minWidth: 720,
    minHeight: 520,
    // The page retitles itself; this is the pre-load title so the taskbar entry
    // is never a blank "filex" (and page-title-updated below keeps it).
    title,
    icon: ICON_PATH,
    autoHideMenuBar: true,
    show: false,
    backgroundColor: windowGround(),
    // yeni-pencere:v1 — frameless: our controls (Win/Linux) / native traffic
    // lights (macOS); the reserved top bar + drag come from docChromeScript.
    ...docWindowChrome(),
    webPreferences: { preload: preload('preload-editor.cjs'), contextIsolation: true, sandbox: true },
  });
  win.once('ready-to-show', () => showWindow(win));
  // Before the first load, so a renderer that dies loading the page is seen.
  docDiag.track(win.webContents, { kind, name: title, home: originOf(acc.serverUrl) });
  // ⚠ Keep the WINDOW title = the file name. /files/edit lives under the admin
  // SPA, which sets document.title to the Branding name ("BRF Teknoloji"); this
  // locks the taskbar entry to the `title` we set above.
  win.on('page-title-updated', (e) => e.preventDefault());
  win.webContents.setWindowOpenHandler(({ url: target }) => {
    openOutward(target, win);
    return { action: 'deny' };
  });
  // ⚠ The editor page carries plain <a href> links (a download among them); a
  // navigation would replace the document with no way back. Its own routes stay;
  // everything else goes to the browser.
  win.webContents.on('will-navigate', (e, target) => {
    if (originOf(target) === originOf(acc.serverUrl)) return;
    e.preventDefault();
    openOutward(target, win);
  });
  // ⚠ Re-applied on EVERY load, not once — the editor route navigates within
  // itself (a sign-in bounce, a reload after a save). The window chrome (drag +
  // controls) and any caller's `extraInject` (the open-with banner) ride along.
  win.webContents.on('did-finish-load', () => {
    quietUnload.delete(win);
    const extra = extraInject ? extraInject() : '';
    void win.webContents
      .executeJavaScript(extra + docChromeScript(), true)
      .catch(() => undefined);
  });
  // Drafts (issue #71): a draft's editor asks before its page goes away while
  // it holds edits not yet saved where they belong (PreviewModal's
  // `beforeunload`). A browser draws that question itself; Electron does not —
  // it only reports it here, and without an answer the window would simply
  // refuse to close. The same question, as the OS's own dialog. Leaving loses
  // nothing: the draft keeps what was typed, and stays in Drafts.
  //
  // The page asks it for an app's interface holding unsaved changes too (the
  // office editor app, in an "Open with filex" window above all), and there
  // the edit is NOT kept anywhere: the words are the ones true for the page in
  // the window (openwith.ts leaveQuestionFor), never the draft's promise.
  win.webContents.on('will-prevent-unload', (e) => {
    if (quietUnload.has(win)) {
      quietUnload.delete(win);
      e.preventDefault();
      return;
    }
    const draft = leaveQuestionFor(win.webContents.getURL()) === 'draft';
    const leave = dialog.showMessageBoxSync(win, {
      type: 'question',
      buttons: [openText(draft ? 'draftLeave' : 'unsavedLeave'), openText('draftStay')],
      defaultId: 1,
      cancelId: 1,
      message: draft ? openText('draftLeaveMessage') : openText('unsavedLeaveMessage', { name: title }),
      detail: openText(draft ? 'draftLeaveDetail' : 'unsavedLeaveDetail'),
    });
    if (leave === 0) e.preventDefault();
  });
  void win.loadURL(url);
  return win;
}

/** The store window's own words (#162). */
const STORE_STRINGS: Bilingual = {
  title: ['App store', 'Uygulama mağazası'],
};

/** #162 - the store screen's address: the people's door of the SPA, its
 *  `app-store` route (web/src/router, views/AppStoreScreen.vue). */
function storeRouteUrl(acc: Account): string {
  return serverUrl(acc.serverUrl, '/drive/app-store').toString();
}

/** One store window per account: a second press brings it forward. */
const storeWindows = new Map<string, BrowserWindow>();

/**
 * #162 - the store screen in a window of its own: the server's `app-store`
 * page in the document window's shell (makeDocumentWindow: our window bar,
 * the credential from the header injector, no `filexApp` bridge, links to the
 * browser) - the same page the web app opens, so the catalog, the request and
 * "My requests" are one screen on both. The server answers this app's pairing
 * as the person it is (handlers/app_store_view.go personCaller).
 */
function openStoreWindow(acc: Account): BrowserWindow {
  const open = storeWindows.get(acc.id);
  if (open && !open.isDestroyed()) {
    focusWindow(open);
    return open;
  }
  const win = makeDocumentWindow(acc, storeRouteUrl(acc), bilingual('store', STORE_STRINGS, 'title', spoken()), 'store');
  storeWindows.set(acc.id, win);
  win.on('closed', () => {
    if (storeWindows.get(acc.id) === win) storeWindows.delete(acc.id);
  });
  return win;
}

/**
 * A document window — every in-app "open" lands here (host-owned open: the
 * explorer's `config.openInHost` + the app page's `file-opened` listener). It
 * opens the REMOTE bytes directly, with no scratch copy and no write-back
 * banner — that belongs only to openEditorWindow's OS open-with flow.
 */
function openViewerWindow(acc: Account, remote: string): BrowserWindow {
  const title = remote.slice(remote.lastIndexOf('/') + 1) || remote;
  return makeDocumentWindow(acc, editRouteUrl(acc, remote), title, 'viewer');
}

/**
 * The OS "open with filex" editor window: edits a LOCAL file through a scratch/
 * twin copy on the server (openViaScratch), and injects the "you are editing a
 * copy" banner on every load (openText bannerScratch/bannerTwin). All the window
 * plumbing — frameless chrome, title pinning, external-link handling — lives in
 * makeDocumentWindow; only the banner is specific to this flow.
 */
function openEditorWindow(
  acc: Account,
  remote: string,
  localPath: string,
  mode: 'scratch' | 'twin',
  app: string | null = null,
): BrowserWindow {
  return makeDocumentWindow(acc, editRouteUrl(acc, remote, app), path.basename(localPath), 'editor', () =>
    bannerScript(openWithBanner(localPath, mode)),
  );
}

/** What the strip says: where a save goes. After "Keep both" (#184) that is
 *  the conflict copy, not the document; after a save in another format
 *  (#151), the file beside it that the saves go to. */
function openWithBanner(localPath: string, mode: 'scratch' | 'twin'): string {
  if (mode === 'twin') return openText('bannerTwin', { file: localPath });
  const live = [...liveOpenWith.values()].find((l) => !l.closing && l.record.localPath === localPath);
  if (live?.beside) {
    return openText('bannerBeside', { format: live.beside.ext.toUpperCase(), file: live.beside.path });
  }
  if (live?.fork) {
    return live.fork.path
      ? openText('bannerFork', { file: live.fork.path })
      : openText('bannerForkPending', { file: localPath });
  }
  return openText('bannerScratch', { file: localPath });
}

/** The strip again, now: what it says changed under an open page. */
function refreshBanner(live: LiveOpenWith): void {
  if (live.window.isDestroyed()) return;
  void live.window.webContents
    .executeJavaScript(bannerScript(openWithBanner(live.record.localPath, 'scratch')), true)
    .catch(() => undefined);
}

/** The persistent strip along the bottom of the editor window. Self-contained
 *  and idempotent: the page is not ours, so it gets one element with one id and
 *  no stylesheet of its own.
 *
 *  ⚠ Drawn from the PAGE's own tokens, with a literal only as a floor. The
 *  page this lands on is the filex editor route, which loads
 *  packages/core's stylesheet and therefore publishes `--fe-*` on :root — so
 *  the strip is the palette's elevated surface in the variant the page is
 *  already in. It used to be a fixed near-black (#14181d / #e8ecf1 / #2a313a),
 *  which is the desktop shell's OLD palette: a dark bar pinned across the
 *  bottom of a white document, in three colours the product no longer uses
 *  anywhere.
 *
 *  The fallbacks are CSS SYSTEM COLOURS rather than hexes, so a page that
 *  somehow has no tokens still gets a strip that follows the OS's own light or
 *  dark setting instead of a guess. */
function bannerScript(text: string): string {
  return `(() => {
    const id = 'filex-openwith-banner';
    let el = document.getElementById(id);
    if (!el) {
      el = document.createElement('div');
      el.id = id;
      el.style.cssText = [
        'position:fixed','left:0','right:0','bottom:0','z-index:2147483647',
        'padding:6px 12px',
        'font:var(--fe-text-xs, 12px)/1.4 var(--fe-font, system-ui), sans-serif',
        'background:var(--fe-bg-elev, Canvas)',
        'color:var(--fe-text-muted, GrayText)',
        'border-top:1px solid var(--fe-border, GrayText)',
        'white-space:nowrap','overflow:hidden','text-overflow:ellipsis',
        'pointer-events:none',
      ].join(';');
      document.body.appendChild(el);
    }
    el.textContent = ${JSON.stringify(text)};
    // ⚠ Reserve the strip's height so it sits BELOW the editor, not on top of
    // it. /files/edit fills the viewport with a chromeless modal whose card is
    // 100vh, and the viewers fill that card - so a fixed strip pinned at
    // bottom:0 lands squarely on the viewer's OWN bottom bar (for a spreadsheet
    // that is OnlyOffice's sheet-tab + zoom strip, which is exactly what the
    // user needs to switch sheets). The measured strip height goes to core's
    // --fe-overlay-bottom, which the chromeless viewer keeps clear of, the way
    // the window bar uses --fe-overlay-top (docChromeScript) - no !important
    // patch over core's rules. Measured after the text is set - the strip is
    // one nowrap line, so its height is stable.
    const sid = 'filex-openwith-banner-style';
    let style = document.getElementById(sid);
    if (!style) {
      style = document.createElement('style');
      style.id = sid;
      document.head.appendChild(style);
    }
    const h = el.offsetHeight || 30;
    style.textContent = ':root{--fe-overlay-bottom:' + h + 'px}';
  })();`;
}

/** The last segment of a wire path: a working copy's name in its folder. */
function remoteBase(remote: string): string {
  return remote.slice(remote.lastIndexOf('/') + 1);
}

/** The session record on disk, brought up to date. */
async function persistOpenWith(live: LiveOpenWith): Promise<void> {
  live.record.updatedAt = new Date().toISOString();
  await sessionStore?.put(live.record).catch((err) =>
    log('openwith', 'could not write the session record', String((err as Error)?.message ?? err)),
  );
}

/** One look at the scratch copy: newer than what we hold means an edit to bring
 *  home. */
async function pollOpenWith(id: string): Promise<void> {
  const live = liveOpenWith.get(id);
  if (!live || live.busy) return;
  live.busy = true;
  try {
    const acc = state.accounts.find((a) => a.id === live.record.accountId);
    if (!acc) return;
    const ctx = remoteCtx(acc);
    // #184 — the person's file, changed outside filex: the folder watch's
    // safety net, for file systems that send it no events.
    if (!live.closing && !live.fork) await live.monitor.check();
    // One listing of the working folder per tick: the copy in use, the ones
    // the editor moved on from, and (#151) the saves written beside them in
    // another format are all read off it.
    const dir = scratchRemoteDir(live.record.storage);
    const entries = await listDir(ctx, dir);
    await pollRetired(live, acc, entries);
    const besideLanded = await pollBeside(live, acc, entries);
    const current = statIn(entries, remoteBase(live.record.remote));
    if (!hasChanged(live.record.seen, current)) {
      if (!besideLanded && live.closing && Date.now() >= live.until && !live.retired.length) await finishOpenWith(id);
      return;
    }
    // A save already held for the open question is not fetched again.
    const held = live.outside?.heldSeen;
    if (held && fingerprint(held) === fingerprint(current)) return;
    // Into a spool, never into memory (openwith-io.ts downloadToSpool);
    // landSave owns it from here.
    const save = await downloadToSpool(ctx, live.record.remote, spoolFor(live));
    await landSave(live, save, current);
  } catch (err) {
    // Network hiccup, server restart, expired token. Keep watching — the
    // document is still on the server and the next tick may well succeed.
    log('openwith', 'poll failed', String((err as Error)?.message ?? err));
  } finally {
    live.busy = false;
  }
}

/**
 * A save the editor made, brought home.
 *
 * ⚠⚠ #184: never over a version filex did not see. The write-back is held to
 * the version filex last read from the document or wrote to it (the
 * monitor's baseline); something else rewrote it since (an agent, another
 * editor, a sync client) and the save is NOT written: with the window open
 * the editor is told and the person asked, with it closed the save is kept
 * beside the document as a conflict copy. While a question is open the save
 * is held, written nowhere.
 */
async function landSave(live: LiveOpenWith, save: Spooled, current: RemoteStat | null): Promise<void> {
  // ⚠ The spool is this call's: it goes when the call is done with it,
  // unless it is handed on (held for an open question, or queued with one).
  let handedOn = false;
  try {
    if (live.outside) {
      // ⚠ `seen` does not move: a crash now finds the copy ahead of the
      // record and recovers the held save beside the document. Replaced in
      // one step (nothing awaited before it): the save held before is no
      // one's from here.
      const before = live.outside.held;
      live.outside.held = save;
      live.outside.heldSeen = current;
      handedOn = true;
      if (before && before !== save) void disposeSpool(before);
      log('openwith', 'save held - the document changed outside filex and the question is open', {
        localPath: live.record.localPath,
      });
      sendOutside(live);
      return;
    }
    // #151 — the bytes are not the document's format (a server before 0.51
    // wrote ONLYOFFICE's DOCX over the working copy of a .doc): beside the
    // document, never over it.
    const other = await savedFormatOfContent(live.record.localPath, save);
    if (other) {
      await landBeside(live, other, save);
    } else if (live.fork) {
      await writeFork(live, save);
    } else {
      try {
        await live.monitor.ownWrite(() =>
          writeBackAtomic(live.record.localPath, save, {
            fallbackDir: openWithRecoveryDir(),
            expect: live.monitor.baseline,
          }),
        );
        live.wroteBack = true;
        log('openwith', 'wrote back', { localPath: live.record.localPath, bytes: save.size });
      } catch (err) {
        if (err instanceof LocalChangedError) {
          live.monitor.markSeen(err.current);
          if (!live.closing) {
            // Found by the write-back before the watch said so: the same
            // question, with this save held. ⚠ Queued, not awaited: this can
            // run inside a queued step (an answer's held save), and waiting on
            // the queue from inside it would wait forever.
            handedOn = true;
            void queueOutside(live, () => takeOutsideChange(live, { held: { save, seen: current } }));
            return;
          }
          // Nobody left to ask: beside the document, never over it.
          await keepBeside(live, save);
        } else if (err instanceof WriteBackError) {
          await shoutWriteFailed(err, path.basename(live.record.localPath));
        } else {
          throw err;
        }
      }
    }
    // A save that lands after the window is gone shortens the wait: the thing
    // the grace period exists for has happened.
    if (live.closing) live.until = Math.min(live.hardUntil, Date.now() + openWithQuietMs());
    // Recorded either way. Retrying the same failing write every two seconds
    // would bury the machine in notifications and never succeed; the next
    // genuine save produces a new fingerprint and gets its own attempt.
    live.record.seen = current;
    await persistOpenWith(live);
  } finally {
    if (!handedOn) await disposeSpool(save);
  }
}

/**
 * filex's version beside the document, as a conflict copy
 * (`<name>.filex-conflict-<time>.<ext>`, openwith.ts writeConflictCopy), and
 * the person told where. The app's own recovery folder when the document's
 * folder takes no new file; said out loud when neither does.
 *
 * #151 — a save in another format (`ext`, or what the bytes are) is named for
 * its own format: `rapor.filex-conflict-<time>.docx` beside `rapor.doc`.
 */
async function keepBeside(live: LiveOpenWith, bytes: Content, ext?: string): Promise<string | null> {
  const name = path.basename(live.record.localPath);
  const other = ext ?? (await savedFormatOfContent(live.record.localPath, bytes));
  const doc = other ? besidePathFor(live.record.localPath, other) : live.record.localPath;
  for (const target of [doc, path.join(openWithRecoveryDir(), path.basename(doc))]) {
    try {
      if (target !== doc) await fs.promises.mkdir(path.dirname(target), { recursive: true });
      const kept = await writeConflictCopy(target, bytes);
      log('openwith', 'kept beside the document - it changed outside filex', { localPath: live.record.localPath, kept });
      openWithNotify(openText('keptBesideTitle', { name }), openText('keptBesideBody', { name, kept }));
      return kept;
    } catch (err) {
      log('openwith', 'could not keep a conflict copy', { target, error: String((err as Error)?.message ?? err) });
    }
  }
  openWithError = 'could not keep the edit to ' + live.record.localPath + ' anywhere';
  const title = openText('writeFailedTitle', { name });
  openWithNotify(title, openText('writeFailedLost'));
  await tellUser('error', title, openWithError, openText('writeFailedLost'));
  return null;
}

/** A save after "Keep both": to the conflict copy (the same one each time,
 *  held to the version filex wrote there), or a new one the first time. */
async function writeFork(live: LiveOpenWith, bytes: Content): Promise<void> {
  const fork = live.fork;
  if (!fork) return;
  // #151 — a save in another format is already a separate file: beside the
  // document, where the session's other saves in that format go.
  const other = await savedFormatOfContent(live.record.localPath, bytes);
  if (other) {
    await landBeside(live, other, bytes);
    return;
  }
  if (fork.path && fork.version) {
    try {
      fork.version = await writeBackAtomic(fork.path, bytes, {
        fallbackDir: openWithRecoveryDir(),
        expect: fork.version,
      });
      log('openwith', 'wrote the conflict copy', { kept: fork.path, bytes: contentSize(bytes) });
      return;
    } catch (err) {
      if (!(err instanceof LocalChangedError) && !(err instanceof WriteBackError)) throw err;
      log('openwith', 'the conflict copy changed or went away - a new one beside the document', { kept: fork.path });
    }
  }
  const kept = await keepBeside(live, bytes);
  if (!kept) return;
  fork.path = kept;
  // What filex wrote there, not a re-read (writeBackAtomic's rule): a re-read
  // could already be somebody else's write, which would then pass for ours.
  fork.version = await writtenVersion(kept, bytes);
  refreshBanner(live);
}

/** Working copies the editor moved on from: a late save on one is kept beside
 *  the document (or dropped, if the person chose the outside version), and
 *  the copy goes once its grace is over. Read off the tick's one listing of
 *  the working folder (`entries`). */
async function pollRetired(live: LiveOpenWith, acc: Account, entries: readonly ScratchEntry[]): Promise<void> {
  if (!live.retired.length) return;
  const ctx = remoteCtx(acc);
  const dir = scratchRemoteDir(live.record.storage);
  const done = new Set<RetiredCopy>();
  let noted = false;
  for (const r of [...live.retired]) {
    const current = statIn(entries, remoteBase(r.remote));
    if (hasChanged(r.seen, current)) {
      if (r.fate === 'beside') {
        // An editor that was thought to hold nothing saved after all: an
        // edit nobody chose to drop.
        const save = await downloadToSpool(ctx, r.remote, spoolFor(live));
        try {
          await keepBeside(live, save);
        } finally {
          await disposeSpool(save);
        }
      } else {
        log('openwith', 'a late save of an editor whose edits were dropped - not kept', { remote: r.remote });
      }
      r.seen = current;
      for (const rec of live.record.retired ?? []) if (rec.remote === r.remote) rec.seen = current;
    }
    // #151 — that editor's late save in another format, which the server
    // wrote beside the copy (a .doc's DOCX): the same fate, under its own
    // format's name.
    const late = unseenBesideSaves(r.remote, entries, live.record.beside);
    if (late.length) {
      const newest = late[late.length - 1]!;
      if (r.fate === 'beside') {
        const save = await downloadToSpool(ctx, scratchFile(live, newest.basename), spoolFor(live));
        try {
          await keepBeside(live, save, newest.ext);
        } finally {
          await disposeSpool(save);
        }
      } else {
        log('openwith', 'a late save of an editor whose edits were dropped - not kept', { remote: newest.basename });
      }
      noteBeside(live, late);
      noted = true;
    }
    if (Date.now() < r.until) continue;
    await deleteRemote(ctx, dir, [r.remote]).catch((err) =>
      log('openwith', 'could not remove an earlier working copy', String((err as Error)?.message ?? err)),
    );
    await dropBesideCopies(acc, live, besideSaves(remoteBase(r.remote), entries).map((b) => scratchFile(live, b.basename)));
    done.add(r);
  }
  if (!done.size) {
    if (noted) await persistOpenWith(live);
    return;
  }
  live.retired = live.retired.filter((r) => !done.has(r));
  const gone = new Set([...done].map((r) => r.remote));
  live.record.retired = (live.record.retired ?? []).filter((r) => !gone.has(r.remote));
  await persistOpenWith(live);
}

/** A file in the session's working folder, by its name there. */
function scratchFile(live: LiveOpenWith, basename: string): string {
  return scratchRemotePath(live.record.storage, basename);
}

/** #151 — these beside saves are dealt with: the session brings none of them
 *  home again unless the server writes it anew. */
function noteBeside(live: LiveOpenWith, saves: readonly BesideCopy[]): void {
  if (!live.record.beside) live.record.beside = [];
  const list = live.record.beside;
  for (const b of saves) {
    const remote = scratchFile(live, b.basename);
    const rec = list.find((x) => x.remote === remote);
    if (rec) rec.seen = b.stat;
    else list.push({ remote, seen: b.stat });
  }
}

/** #151 — removes beside saves from the working folder, one by one (one
 *  already gone must not keep the others), and forgets the ones removed. */
async function dropBesideCopies(acc: Account, live: LiveOpenWith, remotes: readonly string[]): Promise<void> {
  const gone = new Set<string>();
  for (const remote of remotes) {
    try {
      await deleteRemote(remoteCtx(acc), scratchRemoteDir(live.record.storage), [remote]);
      gone.add(remote);
    } catch (err) {
      log('openwith', 'could not remove a save beside a working copy', String((err as Error)?.message ?? err));
    }
  }
  if (gone.size) live.record.beside = (live.record.beside ?? []).filter((b) => !gone.has(b.remote));
}

/**
 * #151 — the saves the server wrote beside the working copy in another format
 * (`<session>-rapor.docx` beside `<session>-rapor.doc`, callback_format.go
 * saveBeside), brought home beside the person's document. True when one was.
 *
 * The newest is the one taken: they are saves of one document, one after
 * another. While an outside change's question is open (#184) nothing is
 * written - they stay unseen on the server until it is answered, and are then
 * taken as this copy's (the editor stayed on it) or as the copy the editor
 * left (kept beside the document, or dropped: pollRetired).
 */
async function pollBeside(live: LiveOpenWith, acc: Account, entries: readonly ScratchEntry[]): Promise<boolean> {
  if (live.outside) return false;
  const fresh = unseenBesideSaves(live.record.remote, entries, live.record.beside);
  if (!fresh.length) return false;
  const newest = fresh[fresh.length - 1]!;
  const save = await downloadToSpool(remoteCtx(acc), scratchFile(live, newest.basename), spoolFor(live));
  try {
    await landBeside(live, newest.ext, save);
  } finally {
    await disposeSpool(save);
  }
  // Recorded either way, as a save of the copy itself is (landSave): a write
  // that failed was said out loud, and is not retried every tick.
  noteBeside(live, fresh);
  // The save the grace period waits for has come.
  if (live.closing) live.until = Math.min(live.hardUntil, Date.now() + openWithQuietMs());
  await persistOpenWith(live);
  return true;
}

/**
 * #151 — a save in another format (`ext`), beside the person's document and
 * never over it (openwith.ts writeBesideSave). The session's first one makes
 * `rapor.docx` beside `rapor.doc` (`rapor (2).docx` when that name is taken),
 * the person is told, and the strip says where saves go now; the next ones go
 * to the same file, held to the version filex wrote there - rewritten outside
 * filex since, to a conflict copy beside it, and the person is told.
 */
async function landBeside(live: LiveOpenWith, ext: string, bytes: Content): Promise<void> {
  const name = path.basename(live.record.localPath);
  const before = live.beside;
  try {
    const { target, outcome } = await writeBesideSave(live.record.localPath, ext, bytes, before, {
      fallbackDir: openWithRecoveryDir(),
    });
    live.beside = target;
    live.wroteBack = true;
    log('openwith', 'saved beside the document, in another format', {
      localPath: live.record.localPath,
      saved: target.path,
      outcome,
      bytes: contentSize(bytes),
    });
    if (outcome === 'created') {
      const vars = {
        name,
        saved: path.basename(target.path),
        format: target.ext.toUpperCase(),
        ext: extensionOf(live.record.localPath),
      };
      openWithNotify(openText('savedBesideTitle', vars), openText('savedBesideBody', vars));
    } else if (outcome === 'conflict') {
      const was = path.basename(before?.path ?? target.path);
      openWithNotify(openText('keptBesideTitle', { name: was }), openText('keptBesideBody', { name: was, kept: target.path }));
    }
    refreshBanner(live);
  } catch (err) {
    if (!(err instanceof WriteBackError)) throw err;
    await shoutWriteFailed(err, path.basename(besidePathFor(live.record.localPath, ext)));
  }
}

/**
 * A save that did not land where it was going (`name`), said out loud.
 *
 * ⚠ Loud, not logged. The user pressed save, saw no error, and their
 * document did not change — the one outcome this feature must never deliver
 * quietly. The message names where the edit was kept instead.
 */
async function shoutWriteFailed(err: WriteBackError, name: string): Promise<void> {
  openWithError = err.message;
  log('openwith', 'write-back FAILED', { name, error: err.message, keptAt: err.keptAt });
  const title = openText('writeFailedTitle', { name });
  const where = err.keptAt ? openText('writeFailedKept', { kept: err.keptAt }) : openText('writeFailedLost');
  openWithNotify(title, where);
  await tellUser('error', title, err.message, where);
}

/** Outside changes and their answers, one at a time per session. */
function queueOutside(live: LiveOpenWith, step: () => Promise<void>): Promise<void> {
  const run = live.outsideBusy.then(step).catch((err) =>
    log('openwith', 'outside change failed', String((err as Error)?.message ?? err)),
  );
  live.outsideBusy = run;
  return run;
}

/**
 * The outside version, put on the server as a working copy of its own - read
 * from the document and held to `version` (openwith-io.ts sendWorkingCopy).
 * Saved again meanwhile, it is SourceChangedError and nothing was kept: the
 * monitor reports the version that came after it, and that one goes up.
 */
async function uploadWorkingCopy(
  acc: Account,
  live: LiveOpenWith,
  version: LocalVersion,
): Promise<{ remote: string; seen: RemoteStat | null }> {
  const ctx = remoteCtx(acc);
  const storage = live.record.storage;
  const dir = scratchRemoteDir(storage);
  const basename = scratchBasename(live.record.localPath, newSessionId());
  await sendWorkingCopy(ctx, dir, basename, { path: live.record.localPath, version }, { limitBytes: serverUploadLimit(acc.id), placeOf: placeOnThisComputer });
  const seen = await statRemote(ctx, dir, basename);
  const remote = scratchRemotePath(storage, basename);
  // On the record at once: a crash now must not leave a copy nothing knows of.
  live.record.retired = [...(live.record.retired ?? []), { remote, seen }];
  return { remote, seen };
}

async function dropCopy(acc: Account, live: LiveOpenWith, remote: string): Promise<void> {
  await deleteRemote(remoteCtx(acc), scratchRemoteDir(live.record.storage), [remote]).catch((err) =>
    log('openwith', 'could not remove a working copy', String((err as Error)?.message ?? err)),
  );
  live.record.retired = (live.record.retired ?? []).filter((r) => r.remote !== remote);
}

/**
 * The document changed outside filex while it was open (#184): the monitor
 * saw it, or the write-back found it (then with the save it held back).
 *
 * The new bytes go to the server as a NEW working copy - never over the one
 * the editor has open, so a late save of that editor can never land on them -
 * and the page is told (sendOutside): its editor loads them when it holds
 * nothing unsaved, or asks the person which version stays.
 */
async function takeOutsideChange(
  live: LiveOpenWith,
  what: { version?: LocalVersion; held?: { save: Spooled; seen: RemoteStat | null } },
): Promise<void> {
  // ⚠ The held save's spool is this step's until it is handed on (to the
  // open question, or to landSave); otherwise it goes when the step ends.
  let held = what.held ?? null;
  const handOn = (): { save: Spooled; seen: RemoteStat | null } => {
    const h = held!;
    held = null;
    return h;
  };
  try {
    if (liveOpenWith.get(live.record.id) !== live || live.fork) return;
    if (live.closing) {
      // Nobody to ask any more: beside the document, never over it.
      if (held) {
        await keepBeside(live, held.save);
        live.record.seen = held.seen;
        await persistOpenWith(live);
      }
      return;
    }
    let version = what.version;
    if (!version) {
      const now = await hashLocalVersion(live.record.localPath);
      if (!now) {
        // Gone: the write-back's own "the document is not there" path speaks.
        if (held) {
          const h = handOn();
          await landSave(live, h.save, h.seen);
        }
        return;
      }
      version = now;
    }
    const o = live.outside;
    if (o && o.version.sha256 === version.sha256) {
      // The same outside version, found twice (the watch and the write-back).
      if (held) {
        const h = handOn();
        const before = o.held;
        o.held = h.save;
        o.heldSeen = h.seen;
        if (before && before !== h.save) void disposeSpool(before);
        sendOutside(live);
      }
      return;
    }
    if (!o && version.sha256 === live.monitor.baseline.sha256) {
      // Back to what filex has (an outside undo): nothing to ask.
      if (held) {
        const h = handOn();
        await landSave(live, h.save, h.seen);
      }
      return;
    }
    const acc = state.accounts.find((a) => a.id === live.record.accountId);
    if (!acc) return;
    const next = await uploadWorkingCopy(acc, live, version);
    // The copy offered for the previous change: the page may already be on it
    // (its answer still on the way), so it is watched like any copy the editor
    // left - a save on it is kept beside the document - not deleted under it.
    if (o?.next) {
      live.retired.push({ remote: o.next.remote, seen: o.next.seen, fate: 'beside', until: Date.now() + openWithGraceMs() });
    }
    live.seq += 1;
    // ⚠ `o.held` read now, not before the upload: a save held meanwhile
    // (landSave) replaced it there. One this step's held save replaces is
    // no one's from here.
    const carried = held ? handOn() : null;
    const dropped = carried && o?.held && o.held !== carried.save ? o.held : null;
    live.outside = {
      seq: live.seq,
      version,
      next,
      held: carried ? carried.save : (o?.held ?? null),
      heldSeen: carried ? carried.seen : (o?.heldSeen ?? null),
      asking: false,
    };
    if (dropped) void disposeSpool(dropped);
    live.monitor.markSeen(version);
    log('openwith', 'the document changed outside filex', {
      localPath: live.record.localPath,
      next: next.remote,
      held: !!live.outside.held,
    });
    await persistOpenWith(live);
    sendOutside(live);
  } finally {
    if (held) await disposeSpool(held.save);
  }
}

/** How long a page that has not said hello yet gets before the app asks the
 *  question itself (a server whose editor page is older than this app, or an
 *  app's interface in the window). */
const OUTSIDE_HELLO_WAIT_MS = 4000;

/** Tells the page about the open outside change; a page that does not take
 *  changes gets the app's own question instead. */
function sendOutside(live: LiveOpenWith): void {
  const o = live.outside;
  if (!o?.next || live.window.isDestroyed()) return;
  if (live.page.speaks) {
    live.window.webContents.send('outside:change', { seq: o.seq, path: o.next.remote, pending: !!o.held });
    return;
  }
  if (o.asking) return;
  o.asking = true;
  setTimeout(() => void askNatively(live, o), OUTSIDE_HELLO_WAIT_MS);
}

/**
 * The question, asked by the app: the page in the window takes no outside
 * changes - it is from a server older than this app, or the editor on it is
 * an app's interface (the office editor app), which owns its document and
 * follows none (web/src/views/Editor.vue says no hello then). It cannot say
 * whether its editor holds an edit, so the app asks every time rather than
 * reload over what might be one. Escape is "Keep both", the answer that loses
 * nothing; "Keep the outside version" loads it into the same editor
 * (LiveOpenWith.app).
 */
async function askNatively(live: LiveOpenWith, o: OutsidePending): Promise<void> {
  if (live.outside !== o || live.window.isDestroyed() || live.page.speaks) {
    o.asking = false;
    if (live.page.speaks) sendOutside(live);
    return;
  }
  // An unattended run cannot answer a dialog: unless it brought its answer
  // (askChoice), the question stays open and nothing is written over anything
  // (the log says so).
  if (process.env.FILEX_NO_BROWSER === '1' && !process.env.FILEX_TEST_OUTSIDE_CHOICE) {
    log('openwith', 'outside change: question left open (no dialogs in this run)', { seq: o.seq });
    return;
  }
  const name = path.basename(live.record.localPath);
  const res = await askChoice(
    {
      type: 'question',
      title: openText('outsideTitle', { name }),
      message: openText('outsideMessage', { name }),
      detail: openText('outsideDetail'),
      buttons: [openText('outsideTheirs'), openText('outsideMine'), openText('outsideBoth')],
      defaultId: 2,
      cancelId: 2,
      noLink: true,
    },
    { hook: 'FILEX_TEST_OUTSIDE_CHOICE', parent: live.window },
  ).catch(() => null);
  o.asking = false;
  if (res === null) return;
  const choice = (['theirs', 'mine', 'both'] as const)[res] ?? 'both';
  await queueOutside(live, () => applyOutsideAnswer(live, o.seq, choice, { reloadWindow: true }));
}

/**
 * What became of an outside change: the page's answer (or the app's own
 * question's).
 *
 *   reloaded / theirs — the editor is on the new working copy; the old one is
 *     watched a while longer for a late save (kept beside the document after
 *     'reloaded', dropped after 'theirs': the person chose to drop it);
 *   mine — the outside version is acknowledged: the next save goes over it
 *     (only over it - a change after this answer is a new question);
 *   both — the outside version stays; this session's saves go to a conflict
 *     copy beside it from now on.
 */
async function applyOutsideAnswer(
  live: LiveOpenWith,
  seq: number,
  choice: string,
  opts: { reloadWindow?: boolean } = {},
): Promise<void> {
  const o = live.outside;
  if (!o || o.seq !== seq) return;
  if (choice !== 'reloaded' && choice !== 'theirs' && choice !== 'mine' && choice !== 'both') return;
  const acc = state.accounts.find((a) => a.id === live.record.accountId);
  if (!acc) return;
  live.outside = null;
  log('openwith', 'outside change answered', { localPath: live.record.localPath, choice, held: !!o.held });
  // ⚠ The held save's spool is this answer's now: it goes when the answer is
  // dealt with, unless landSave takes it (and disposes of it itself).
  let held = o.held;
  try {
    if ((choice === 'reloaded' || choice === 'theirs') && o.next) {
      // The held save (if any) is of the old copy: it is dealt with here, so
      // the old copy's watch starts past it.
      live.retired.push({
        remote: live.record.remote,
        seen: o.heldSeen ?? live.record.seen,
        fate: choice === 'theirs' ? 'drop' : 'beside',
        until: Date.now() + openWithGraceMs(),
      });
      live.record.retired = [
        ...(live.record.retired ?? []).filter((r) => r.remote !== o.next!.remote),
        { remote: live.record.remote, seen: o.heldSeen ?? live.record.seen },
      ];
      live.record.remote = o.next.remote;
      live.record.seen = o.next.seen;
      live.monitor.adopt(o.version);
      // #151 — the editor is on the outside version now. Its saves in another
      // format are not the ones the earlier file beside the document holds, so
      // they go to a new one (`rapor (2).docx`) rather than over those edits.
      live.beside = null;
      if (held && choice === 'reloaded') await keepBeside(live, held);
      if (opts.reloadWindow && !live.window.isDestroyed()) {
        // The person chose the outside version: the editor's own "leave with
        // unsaved changes?" (an app's interface asks it) is already answered.
        quietUnload.add(live.window);
        void live.window.loadURL(editRouteUrl(acc, o.next.remote, live.app)).catch(() => undefined);
      }
    } else if (choice === 'mine') {
      if (o.next) await dropCopy(acc, live, o.next.remote);
      live.monitor.adopt(o.version);
      if (held) {
        const save = held;
        held = null;
        await landSave(live, save, o.heldSeen);
      }
    } else {
      if (o.next) await dropCopy(acc, live, o.next.remote);
      live.monitor.stop();
      live.fork = { path: null, version: null };
      if (held) {
        await writeFork(live, held);
        live.record.seen = o.heldSeen;
      }
      refreshBanner(live);
    }
    await persistOpenWith(live);
  } finally {
    if (held) await disposeSpool(held);
  }
}

/** The open-with session whose window sent an IPC message, or null. */
function liveForSender(sender: Electron.WebContents): LiveOpenWith | null {
  for (const l of liveOpenWith.values()) {
    if (!l.window.isDestroyed() && l.window.webContents.id === sender.id) return l;
  }
  return null;
}

/** The editor window closed. Keep watching — see openWithGraceMs(). */
async function beginOpenWithGrace(id: string): Promise<void> {
  const live = liveOpenWith.get(id);
  if (!live || live.closing) return;
  live.closing = true;
  live.monitor.stop();
  // #184 — a question the closed window can no longer answer: nothing is
  // written over the document, and filex's version goes beside it (a save
  // held now, and the session's last save, which comes after the close).
  await queueOutside(live, async () => {
    const o = live.outside;
    if (!o) return;
    live.outside = null;
    live.fork = { path: null, version: null };
    try {
      const acc = state.accounts.find((a) => a.id === live.record.accountId);
      if (acc && o.next) await dropCopy(acc, live, o.next.remote);
      if (o.held) {
        await writeFork(live, o.held);
        live.record.seen = o.heldSeen;
      }
    } finally {
      await disposeSpool(o.held);
    }
    await persistOpenWith(live);
    log('openwith', 'window closed with the outside-change question open - keeping both', { id });
  });
  const grace = openWithGraceMs();
  live.hardUntil = Date.now() + grace;
  live.until = live.hardUntil;
  log('openwith', 'window closed - waiting for a final save', { id, graceMs: grace });
  if (grace === 0) await finishOpenWith(id);
}

/** Deletes the scratch copy and forgets the session. */
async function finishOpenWith(id: string): Promise<void> {
  const live = liveOpenWith.get(id);
  if (!live) return;
  // Off the map FIRST: this can be reached from inside a poll, and a second
  // entry into the cleanup would delete the copy twice and fire two
  // notifications.
  liveOpenWith.delete(id);
  if (live.timer) clearInterval(live.timer);
  live.monitor.stop();
  const acc = state.accounts.find((a) => a.id === live.record.accountId);
  if (acc) {
    // The copy in use, any earlier one still on the server (#184), and the
    // saves the server wrote beside them in another format (#151). One by
    // one: a copy already gone must not keep the others.
    const copies = [
      live.record.remote,
      ...(live.record.retired ?? []).map((r) => r.remote),
      ...(live.record.beside ?? []).map((b) => b.remote),
    ];
    for (const remote of new Set(copies)) {
      try {
        await deleteRemote(remoteCtx(acc), scratchRemoteDir(live.record.storage), [remote]);
      } catch (err) {
        log('openwith', 'could not remove the scratch copy', String((err as Error)?.message ?? err));
      }
    }
  }
  await sessionStore?.remove(id);
  // A save still held (a question nobody answered) and any spool of the
  // session's a failed step left behind - but not one still being written.
  await disposeSpool(live.outside?.held);
  await clearSpools(openWithSpoolDir(), { tag: id, parts: false });
  log('openwith', 'session done', { id, wroteBack: live.wroteBack, beside: live.beside?.path ?? null });
  if (live.wroteBack) {
    // #151 — the file the edit is in: rapor.docx, when the saves went beside
    // rapor.doc.
    openWithNotify(
      openText('savedBackTitle'),
      openText('savedBackBody', { name: path.basename(live.beside?.path ?? live.record.localPath) }),
    );
  }
}

/** An edit recovered from a previous run, beside `target` as
 *  `<name>.filex-recovered-<time>.<ext>` (a second one in the same second
 *  `…-<time>-2.<ext>`): never over a file. */
async function keepRecovered(target: string, bytes: Content): Promise<string> {
  const stamp = new Date().toISOString().replace(/[-:]/g, '').replace(/\..+$/, '');
  for (let n = 1; n < 100; n++) {
    const p = recoveryPathFor(target, n > 1 ? stamp + '-' + n : stamp);
    try {
      await writeContent(p, bytes, { exclusive: true });
      return p;
    } catch (err) {
      if ((err as NodeJS.ErrnoException)?.code === 'EEXIST') continue;
      throw err;
    }
  }
  throw new Error('no free name for a recovered edit beside ' + target);
}

/** An edit a previous run left on the server, put beside `target` (the
 *  document, or the file its format is named for) and the person told. */
async function recoverEdit(s: OpenWithSession, target: string, bytes: Content): Promise<void> {
  const kept = await keepRecovered(target, bytes);
  log('openwith', 'recovered an edit from a previous run', { localPath: s.localPath, kept });
  openWithNotify(
    openText('recoveredTitle'),
    openText('recoveredBody', { name: path.basename(s.localPath), kept: path.basename(kept) }),
  );
}

/**
 * What a previous run left behind.
 *
 * Two sweeps, because there are two ways a copy is orphaned. A session record
 * from another pid means the app died with a document open — its copy may hold
 * an edit that never came home, so that is recovered BESIDE the original (never
 * over it: the app was not running, and the local file may have moved on while
 * it was gone) before the copy is removed. A copy with no record at all comes
 * from a reinstall or a cleared profile, and is removed once it is old enough
 * that it cannot be anybody's working copy.
 */
async function sweepOpenWith(): Promise<void> {
  if (!sessionStore) return;
  // Spools a previous run left (it ended in the middle of a save): the
  // server still holds what they held - the recovery below reads it from
  // there. Not one of a session this run has open already.
  await clearSpools(openWithSpoolDir(), { keep: (tag) => liveOpenWith.has(tag) });
  const all = await sessionStore.list();
  const copyBases = all.flatMap((s) => [s.remote, ...(s.retired ?? []).map((r) => r.remote)]).map(remoteBase);
  const known = new Set([...copyBases, ...all.flatMap((s) => (s.beside ?? []).map((b) => remoteBase(b.remote)))]);

  for (const s of staleSessions(all, { currentPid: process.pid })) {
    const acc = state.accounts.find((a) => a.id === s.accountId);
    if (!acc) {
      await sessionStore.remove(s.id);
      continue;
    }
    const ctx = remoteCtx(acc);
    const dir = scratchRemoteDir(s.storage);
    try {
      const entries = await listDir(ctx, dir);
      // The copy in use and the earlier ones of the session (#184): an edit
      // on any of them is recovered BESIDE the document, never over it.
      const copies = [{ remote: s.remote, seen: s.seen }, ...(s.retired ?? [])];
      for (const c of copies) {
        const current = statIn(entries, remoteBase(c.remote));
        if (needsRecovery({ ...s, remote: c.remote, seen: c.seen }, current)) {
          const save = await downloadToSpool(ctx, c.remote, { dir: openWithSpoolDir(), tag: 'sweep' });
          try {
            // #151 — bytes in another format are named for it.
            const other = await savedFormatOfContent(s.localPath, save);
            await recoverEdit(s, other ? besidePathFor(s.localPath, other) : s.localPath, save);
          } finally {
            await disposeSpool(save);
          }
        }
        if (current) await deleteRemote(ctx, dir, [c.remote]);
        // #151 — the newest save the server wrote beside that copy in another
        // format, when the session never brought it home: recovered beside
        // the document under its own format's name (rapor.filex-recovered-
        // <time>.docx), never over anything. Then those saves go too.
        const late = unseenBesideSaves(c.remote, entries, s.beside);
        if (late.length) {
          const newest = late[late.length - 1]!;
          const save = await downloadToSpool(ctx, scratchRemotePath(s.storage, newest.basename), { dir: openWithSpoolDir(), tag: 'sweep' });
          try {
            await recoverEdit(s, besidePathFor(s.localPath, newest.ext), save);
          } finally {
            await disposeSpool(save);
          }
          // On the record before the copies go: a sweep deferred after this
          // (the server went away mid-way) must not recover it a second time.
          s.beside = [
            ...(s.beside ?? []),
            ...late.map((b) => ({ remote: scratchRemotePath(s.storage, b.basename), seen: b.stat })),
          ];
          await sessionStore.put(s);
        }
        for (const b of besideSaves(remoteBase(c.remote), entries)) {
          await deleteRemote(ctx, dir, [scratchRemotePath(s.storage, b.basename)]);
        }
      }
    } catch (err) {
      // Server unreachable at boot is normal. Keep the record — the next start
      // will try again rather than leaking the copy forever.
      log('openwith', 'sweep deferred', { id: s.id, error: String((err as Error)?.message ?? err) });
      continue;
    }
    await sessionStore.remove(s.id);
  }

  for (const acc of state.accounts) {
    const storage = acc.openWithStorage;
    if (!storage) continue;
    try {
      const dir = scratchRemoteDir(storage);
      const entries = (await listDir(remoteCtx(acc), dir)).filter((e) => e.type === 'file');
      // #151 — a save written beside a copy a record names belongs to that
      // session, recorded yet or not.
      const keep = new Set(known);
      for (const base of copyBases) for (const b of besideSaves(base, entries)) keep.add(b.basename);
      const dead = orphanScratchEntries(entries, keep);
      if (!dead.length) continue;
      await deleteRemote(remoteCtx(acc), dir, dead.map((n) => scratchRemotePath(storage, n)));
      log('openwith', 'removed orphaned scratch copies', { account: acc.id, count: dead.length });
    } catch (err) {
      log('openwith', 'orphan sweep deferred', String((err as Error)?.message ?? err));
    }
  }
}

// ── becoming the default handler ─────────────────────────────────────
//
// ⚠⚠ Registration and DEFAULT are two different things, and only one of them is
// ours to do.
//
// The installer makes filex AVAILABLE for these types — a ProgId plus an
// `OpenWithProgids` entry on Windows (build/installer.nsh), `MimeType=` in the
// .desktop file on Linux, `CFBundleDocumentTypes` with rank `Alternate` on
// macOS. None of those take a file type away from whatever handles it today.
//
// Becoming the DEFAULT is always the user's explicit act:
//
//   Windows — impossible programmatically, by design. Since Windows 10 the
//     `…\FileExts\.docx\UserChoice` key is protected by a hash over the
//     extension, the user's SID and a salt; writing it without the hash is
//     ignored, and forging the hash is exactly the thing Microsoft built the
//     protection to stop. So the honest move is one click away from the finish:
//     open the OS's own Default apps page.
//   Linux — `xdg-mime default` genuinely sets it, so the button does it.
//     Except from inside a snap or a Flatpak, where it writes a mimeapps.list
//     no desktop reads: there Settings explains the file manager's own "Open
//     with" instead (src/channel.ts → defaultHandlerRoute).
//   macOS — `LSSetDefaultRoleHandlerForContentType` would do it, but Electron
//     exposes no binding for it and this app ships no native module. Finder's
//     "Change All…" is the real answer, so the button says so.

/** The desktop entry name the .deb/.rpm install (or the AppImage writes), and
 *  therefore xdg-mime, knows this app by (src/channel.ts → linuxDesktopEntry). */
const LINUX_DESKTOP_ENTRY = linuxDesktopEntry(CURRENT_CHANNEL, process.env.APPIMAGE);

/**
 * The AppImage's `filex://` registration: its own desktop entry
 * (`$XDG_DATA_HOME/applications/filex-appimage.desktop`, pointing at the
 * running image, with the link and the document types the packages declare),
 * then `xdg-mime default` for the scheme.
 *
 * ⚠ Not `app.setAsDefaultProtocolClient`: that runs `xdg-settings`, which
 * refuses an entry whose Exec path is quoted (see appImageDesktopEntry) — an
 * image in "~/My Apps" would register nothing. `xdg-mime default` writes the
 * same mimeapps.list line and never reads Exec. (Measured on the bare
 * AppImage before this: no entry, no default — `gio mime
 * x-scheme-handler/filex` answered "No default applications".)
 * ⚠ Only from the real registration path: a test run (FILEX_NO_BROWSER)
 * never reaches it, like every other OS registration here.
 *
 * `extra`: the media types of the kinds the apps on the person's servers
 * open (registerAppKinds), in the same one entry - an AppImage has no
 * package entry beside it to say the office documents.
 */
function registerAppImage(appImage: string, extra: readonly string[] = []): boolean {
  const file = path.join(userDataHome(), 'applications', APPIMAGE_DESKTOP_ENTRY);
  const scheme = `x-scheme-handler/${DEEP_LINK_SCHEME}`;
  const types = [...new Set([...OFFICE_EXTENSIONS.map((e) => OFFICE_MIME_TYPES[e]).filter(Boolean), ...extra, scheme])] as string[];
  const body = appImageDesktopEntry(appImage, types);
  let changed = false;
  try {
    changed = (fs.existsSync(file) ? fs.readFileSync(file, 'utf8') : null) !== body;
    if (changed) {
      fs.mkdirSync(path.dirname(file), { recursive: true });
      fs.writeFileSync(file, body, 'utf8');
    }
  } catch (e) {
    log('link', 'could not write the AppImage desktop entry; filex:// links will not reach this copy', String((e as Error)?.message ?? e));
    return false;
  }
  execFile('xdg-mime', ['default', APPIMAGE_DESKTOP_ENTRY, scheme], (err, _out, stderr) => {
    if (err) log('link', 'xdg-mime could not make this AppImage the filex:// handler', (stderr || err.message).trim());
  });
  return changed;
}

/** $XDG_DATA_HOME, or ~/.local/share. */
function userDataHome(): string {
  return process.env.XDG_DATA_HOME || path.join(app.getPath('home'), '.local', 'share');
}

// ── the kinds the servers' apps open ─────────────────────────────────
//
// "Open with filex" takes every kind of file an app on one of the person's
// servers opens, beside the office documents (src/app-kinds.ts). What each
// server opens is read when the app starts, when an account is added,
// removed or signed out, when the window comes back to the front (at most
// every few minutes), every half hour, before a double-click of a kind not
// read in the last minute, and from Settings. The OS is told it right after
// (src/os-assoc.ts), where the OS lets a running app do that.

let appKindsStore: AppKindsStore | null = null;
let appKinds: AppKindsFile = emptyAppKinds();
let appKindsReading: Promise<void> | null = null;
/** A round asked for while one ran (an account added meanwhile): the freshness it asked for. */
let appKindsAgain: number | null = null;
/** The OS registration was written once this run (an update's uninstaller
 *  clears part of it on Windows: the first one after a start always writes). */
let appKindsAsserted = false;
let appKindsError: string | null = null;

/** How long one server may take to say what it opens. */
const APP_KINDS_TIMEOUT_MS = 15_000;
const APP_KINDS_REFRESH_MS = 30 * 60_000;
const APP_KINDS_FOCUS_MS = 5 * 60_000;

function saveAppKinds(): void {
  try {
    appKindsStore?.save(appKinds);
  } catch (err) {
    log('openwith', 'could not store what the servers open', String((err as Error)?.message ?? err));
  }
}

function appKindsRoute(): AssocRoute {
  return assocRouteFor({
    platform: process.platform,
    channel: CURRENT_CHANNEL,
    packaged: app.isPackaged,
    portable: portable.portable,
    testRun: process.env.FILEX_NO_BROWSER === '1',
    appImage: process.env.APPIMAGE ?? null,
  });
}

/**
 * Reads again what the servers open - every signed-in account whose answer
 * is older than `maxAgeMs` - keeps the last answer of a server that could not
 * be asked, drops the accounts that are gone or signed out, then tells the OS.
 * One round at a time: a call while one runs waits for it.
 */
function refreshAppKinds(opts: { maxAgeMs?: number } = {}): Promise<void> {
  const maxAge = opts.maxAgeMs ?? 0;
  if (appKindsReading) {
    appKindsAgain = Math.min(appKindsAgain ?? maxAge, maxAge);
    return appKindsReading;
  }
  const now = Date.now();
  const due = liveAccounts().filter((a) => {
    const r = appKinds.servers.find((s) => s.accountId === a.id);
    return !r || r.serverUrl !== a.serverUrl || now - r.readAt > maxAge;
  });
  appKindsReading = (async () => {
    const fresh: ServerRecord[] = [];
    await Promise.all(
      due.map(async (acc) => {
        const answer = await Promise.race([
          readServerApps(remoteCtx(acc)),
          new Promise<{ status: 'unreachable'; reason: string }>((resolve) =>
            setTimeout(() => resolve({ status: 'unreachable', reason: 'no answer in time' }), APP_KINDS_TIMEOUT_MS),
          ),
        ]);
        if (answer.status === 'ok') {
          fresh.push({ accountId: acc.id, serverUrl: acc.serverUrl, readAt: Date.now(), ...answer.apps });
        } else if (answer.status === 'signed-out') {
          markSignedOut(acc.id, 'the server refused the list of its apps (HTTP 401)');
        } else {
          log('openwith', 'could not ask a server what it opens; keeping what it said last', { account: acc.id, reason: answer.reason });
        }
      }),
    );
    const live = new Set(accountOrder());
    appKinds.servers = mergeRecords(appKinds.servers, fresh, live);
    for (const [kind, c] of Object.entries(appKinds.choices)) if (!live.has(c.accountId)) delete appKinds.choices[kind];
    saveAppKinds();
    await registerAppKinds();
  })()
    .catch((err) => {
      appKindsError = String((err as Error)?.message ?? err);
      log('openwith', 'reading what the servers open failed', appKindsError);
    })
    .finally(() => {
      appKindsReading = null;
      if (appKindsAgain !== null) {
        const again = appKindsAgain;
        appKindsAgain = null;
        void refreshAppKinds({ maxAgeMs: again });
      }
    });
  return appKindsReading;
}

/** An account signed out or removed while no round is running: its kinds go now. */
function settleAppKinds(): void {
  if (appKindsReading) return; // the running round drops it (refreshAppKinds)
  const live = new Set(accountOrder());
  const before = appKinds.servers.length;
  appKinds.servers = appKinds.servers.filter((s) => live.has(s.accountId));
  if (appKinds.servers.length !== before) {
    saveAppKinds();
    void registerAppKinds();
  }
}

function sameList(a: readonly string[] | undefined, b: readonly string[]): boolean {
  return !!a && a.length === b.length && a.every((x, i) => x === b[i]);
}

/**
 * Tells the OS what the servers' apps open, by this copy's route
 * (os-assoc.ts assocRouteFor). Written only when it changed - and once per
 * start whatever the record says, so what an update, a reinstall or a
 * registry cleaner took away comes back.
 */
async function registerAppKinds(): Promise<void> {
  const route = appKindsRoute();
  const kinds = registrableKinds(appKinds.servers);
  const media = registrableMediaTypes(appKinds.servers);
  const prev = appKinds.registered;
  if (route !== 'windows' && route !== 'linux' && route !== 'linux-appimage') {
    // Nothing is registered at run time here: the package says it (build) or
    // nothing does (a run from source, the portable copy, a test run).
    if (appKinds.registered?.route !== route) {
      appKinds.registered = { route, kinds: [], types: [], own: [] };
      saveAppKinds();
    }
    return;
  }
  const want = route === 'windows' ? windowsKinds(kinds) : kinds;
  if (appKindsAsserted && prev?.route === route && sameList(prev.kinds, want) && (route === 'windows' || sameList(prev.media, media))) return;
  try {
    appKinds.registered = route === 'windows' ? await registerWindowsKinds(want, prev) : await registerLinuxKinds(route, kinds, media);
    appKindsAsserted = true;
    appKindsError = null;
    log('openwith', 'told the system what the servers open', { route, kinds: appKinds.registered.kinds.length });
  } catch (err) {
    appKindsError = String((err as Error)?.message ?? err);
    log('openwith', 'could not tell the system what the servers open', appKindsError);
  }
  saveAppKinds();
}

/** Runs a command, never throwing: its exit code and what it said. */
async function runQuiet(file: string, args: string[]): Promise<{ code: number; out: string }> {
  const r = await runSystemHelper(file, args, '');
  return { code: r.code, out: (r.stderr || r.stdout).trim() };
}

/**
 * Windows (the NSIS install): one `reg import` of the document
 * os-assoc.ts windowsAssocReg writes - the kinds added, the ones no server
 * opens any more taken back (what the record says filex wrote, and what the
 * registry says is there) - then SHChangeNotify.
 */
async function registerWindowsKinds(kinds: string[], prev: RegisteredKinds | null): Promise<RegisteredKinds> {
  const exeName = path.basename(process.execPath);
  const q = await runSystemHelper('reg.exe', ['query', `HKCU\\Software\\Classes\\Applications\\${exeName}\\SupportedTypes`], '');
  const there = q.code === 0 ? registeredWindowsKinds(regQueryValueNames(q.stdout), OFFICE_EXTENSIONS) : [];
  const drop = [...new Set([...(prev?.route === 'windows' ? prev.kinds : []), ...there])].filter((k) => !kinds.includes(k));
  // Already what the registry holds (the start's re-assert, most of the
  // time): one `reg query`, nothing written, Explorer not disturbed.
  if (!drop.length && sameList([...there].sort(), kinds)) return { route: 'windows', kinds, types: [], own: [], media: [] };
  const doc = windowsAssocReg({ exe: process.execPath, exeName, add: kinds, drop, typeName: openText('appDocumentType') });
  const file = path.join(app.getPath('userData'), 'openwith-kinds.reg');
  await fs.promises.writeFile(file, windowsRegBytes(doc));
  try {
    const r = await runQuiet('reg.exe', ['import', file]);
    if (r.code !== 0) throw new Error(`reg import exited ${r.code}: ${r.out}`);
  } finally {
    await fs.promises.rm(file, { force: true }).catch(() => undefined);
  }
  const n = await runQuiet('powershell.exe', windowsAssocChangedArgs());
  if (n.code !== 0) log('openwith', 'could not tell Explorer the associations changed', n.out);
  return { route: 'windows', kinds, types: [], own: [], media: [] };
}

/**
 * Linux (a .deb, .rpm or AUR install, or the AppImage): the media types for
 * the kinds (os-assoc.ts linuxTypesFor, by the system's own globs2), filex's
 * own types for the extensions the system has none for (a package in
 * $XDG_DATA_HOME/mime/packages, then update-mime-database), and the hidden
 * entry that names them (the AppImage's own, or filex-app-openwith.desktop,
 * then update-desktop-database). Nothing left: both files go.
 */
async function registerLinuxKinds(route: AssocRoute, kinds: string[], media: string[]): Promise<RegisteredKinds> {
  const dataHome = userDataHome();
  const appImage = route === 'linux-appimage' ? (process.env.APPIMAGE ?? null) : null;
  const entryName = appImage ? APPIMAGE_DESKTOP_ENTRY : OPENWITH_DESKTOP_ENTRY;
  const globs = mergeGlobs(
    await Promise.all(globs2Files(process.env, app.getPath('home')).map((f) => fs.promises.readFile(f, 'utf8').then(parseGlobs2, () => new Map()))),
  );
  // The package's own entry already says these (electron-builder.yml
  // linux.mimeTypes): said again, "Open with" would list filex twice.
  const declared = appImage ? new Set<string>() : new Set<string>([...Object.values(OFFICE_MIME_TYPES), `x-scheme-handler/${DEEP_LINK_SCHEME}`]);
  // `.otf` is two types to the system: an app that says which it opens is
  // registered for that one alone (os-assoc.ts typesOfKind).
  const t = linuxTypesFor(kinds, media, globs, declared, typeHintsOf(appKinds.servers.flatMap((s) => s.apps)));

  const pkg = path.join(dataHome, 'mime', 'packages', entryName.replace(/\.desktop$/, '.xml'));
  if (await writeOrRemove(pkg, linuxMimePackage(t.own))) {
    const r = await runQuiet('update-mime-database', [path.join(dataHome, 'mime')]);
    if (r.code !== 0) log('openwith', 'update-mime-database failed', r.out);
  }
  let entryChanged: boolean;
  if (appImage) {
    entryChanged = registerAppImage(appImage, t.types);
  } else {
    const program = linuxProgram();
    const entry = path.join(dataHome, 'applications', entryName);
    entryChanged = await writeOrRemove(entry, t.types.length ? hiddenDesktopEntry(program, t.types, openText('appEntryComment'), LINUX_APP_NAME) : null);
  }
  if (entryChanged) {
    const r = await runQuiet('update-desktop-database', [path.join(dataHome, 'applications')]);
    if (r.code !== 0) log('openwith', 'update-desktop-database failed', r.out);
  }
  return { route, kinds, types: t.types, own: t.own.map((o) => o.type), media };
}

/** Writes `body` to `file` (null removes it); true when that changed anything. */
async function writeOrRemove(file: string, body: string | null): Promise<boolean> {
  const now = await fs.promises.readFile(file, 'utf8').catch(() => null);
  if (now === body) return false;
  if (body === null) {
    await fs.promises.rm(file, { force: true });
    return true;
  }
  await fs.promises.mkdir(path.dirname(file), { recursive: true });
  const tmp = file + '.part';
  await fs.promises.writeFile(tmp, body, 'utf8');
  await fs.promises.rename(tmp, file);
  return true;
}

/** What Settings shows of the kinds the servers' apps open. */
function appKindsPublicState() {
  const route = appKindsRoute();
  const office = new Set<string>(OFFICE_EXTENSIONS);
  const rows = kindRows(appKinds.servers).map((r) => ({
    ext: r.ext,
    office: office.has(r.ext),
    openers: r.openers.map((o) => ({ server: serverName(o.accountId), label: o.label, plugin: o.plugin })),
  }));
  const documentServers = appKinds.servers.filter((s) => s.documentServer).map((s) => serverName(s.accountId));
  const readAt = appKinds.servers.reduce((m, s) => Math.max(m, s.readAt), 0);
  return {
    route,
    rows,
    documentServers,
    // The kinds THIS package declares at build time (the store's catalog):
    // what a macOS, Store or snap copy lists under "Open with".
    packageKinds: route === 'build' ? packageKinds((catalogKinds as { kinds?: Array<{ ext: string }> }).kinds?.map((k) => k.ext) ?? []).length : 0,
    registered: appKinds.registered?.route === route ? appKinds.registered.kinds.length : 0,
    readAt: readAt || null,
    reading: !!appKindsReading,
    choices: Object.keys(appKinds.choices).length,
    unasked: liveAccounts().filter((a) => !appKinds.servers.some((s) => s.accountId === a.id)).map((a) => serverName(a.id)),
    error: appKindsError,
  };
}

function defaultHandlerRoute(): DefaultHandlerRoute {
  return handlerRouteFor(process.platform, CURRENT_CHANNEL);
}

async function makeFilexTheDefault(): Promise<{ route: string; ok: boolean; detail?: string }> {
  const route = defaultHandlerRoute();
  // Settings shows no button on this route; a call is a stale window.
  if (route === 'linux-manual') return { route, ok: false };
  if (route === 'settings') {
    // ms-settings: is a real OS handler, so this one does open — unlike the
    // app:// and blob: URLs openOutward() refuses.
    await shell.openExternal('ms-settings:defaultapps').catch(() => undefined);
    return { route, ok: true };
  }
  if (route === 'xdg') {
    const types = OFFICE_EXTENSIONS.map((e) => OFFICE_MIME_TYPES[e]).filter(Boolean) as string[];
    // Who opened them until now: offered for the documents outside filex.
    const before = await new Promise<string>((resolve) => {
      execFile('xdg-mime', ['query', 'default', types[0]!], (err, out) => resolve(err ? '' : String(out).trim()));
    });
    if (before && before !== LINUX_DESKTOP_ENTRY && !state.otherProgram) {
      state.otherProgram = { program: before, on: false };
      saveState(state);
    }
    const detail = await new Promise<string>((resolve) => {
      execFile('xdg-mime', ['default', LINUX_DESKTOP_ENTRY, ...types], (err, _out, stderr) => {
        resolve(err ? (stderr || err.message).trim() : '');
      });
    });
    if (detail) return { route, ok: false, detail };
    return { route, ok: true };
  }
  await tellUser('info', openText('macDefaultTitle'), openText('macDefaultBody'), openText('macDefaultDetail'));
  return { route, ok: false, detail: openText('macDefaultDetail') };
}

/** What Settings needs to draw the panel honestly. */
function openWithPublicState() {
  return {
    extensions: [...OFFICE_EXTENSIONS],
    platform: process.platform,
    defaultRoute: defaultHandlerRoute(),
    // Associations are written by the INSTALLER. A run from source has none,
    // and a settings panel that offered to "make it the default" there would be
    // offering to make the OS point at a copy of Electron.
    registered: app.isPackaged,
    sessions: [...liveOpenWith.values()].map((l) => ({
      id: l.record.id,
      localPath: l.record.localPath,
      remote: l.record.remote,
      closing: l.closing,
      wroteBack: l.wroteBack,
      // #184
      outside: l.outside ? { seq: l.outside.seq, path: l.outside.next?.remote ?? null, held: !!l.outside.held } : null,
      fork: l.fork ? (l.fork.path ?? '') : null,
      // #151 — where saves in another format go (`rapor.docx` beside
      // `rapor.doc`), once one has.
      beside: l.beside?.path ?? null,
      retired: l.retired.length,
      page: { ...l.page },
    })),
    lastError: openWithError,
    // The program documents outside filex are handed to, named. A Linux
    // sandbox starts no program of the system's.
    other: CURRENT_CHANNEL === 'snap' || CURRENT_CHANNEL === 'flatpak' ? null : { on: state.otherProgram?.on === true, name: programName(state.otherProgram?.program ?? '', process.platform) },
    // The kinds the apps on the servers open (app-kinds.ts).
    apps: appKindsPublicState(),
  };
}

/**
 * Runs one of the system's own programs, with `input` on its stdin, and
 * captures both streams.
 *
 * ⚠ `windowsHide` so no console window flashes. On Windows each helper is resolved to its
 * real system path rather than trusting PATH — but note powershell.exe does NOT
 * live in System32 itself (it is under System32\WindowsPowerShell\v1.0), so a
 * blanket "join System32" resolves it to a path that does not exist (ENOENT).
 */
function windowsHelperPath(file: string): string {
  const root = process.env.SystemRoot || 'C:\\Windows';
  if (file === 'powershell.exe') return path.join(root, 'System32', 'WindowsPowerShell', 'v1.0', 'powershell.exe');
  if (file === 'net.exe') return path.join(root, 'System32', 'net.exe');
  // "Open with filex" for the kinds the servers' apps open (registerWindowsKinds).
  if (file === 'reg.exe') return path.join(root, 'System32', 'reg.exe');
  return file;
}

function runSystemHelper(
  file: string,
  args: string[],
  input: string,
): Promise<{ code: number; stdout: string; stderr: string }> {
  const resolved =
    process.platform === 'win32' && !file.includes('\\') && !file.includes('/')
      ? windowsHelperPath(file)
      : file;
  return new Promise((resolve) => {
    let child;
    try {
      child = spawn(resolved, args, { windowsHide: true });
    } catch (err) {
      resolve({ code: -1, stdout: '', stderr: String(err) });
      return;
    }
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (d) => (stdout += d.toString()));
    child.stderr.on('data', (d) => (stderr += d.toString()));
    child.on('error', (err) => resolve({ code: -1, stdout, stderr: `${stderr}${err}` }));
    child.on('close', (code) => resolve({ code: code ?? -1, stdout, stderr }));
    if (input) child.stdin.write(input);
    child.stdin.end();
  });
}

// ─────────────────────────── drives ───────────────────────────
//
// "Mount as a drive": the processes are src/drive.ts, what they say arrives
// here and becomes a notification, a line in Settings, or the window that asks
// for a password.
//
// ⚠⚠ A program that opens a file in a locked folder is refused at once: a file
// system call that waited for a password would freeze Explorer and the program.
// The question comes beside it, as a notification.

let drives: Drives | null = null;
/** After an update found a document open on a drive: not again before this. */
let driveBusyUntil = 0;
/** A quit is on its way, and waits for the drives. */
let quitWaits = false;

const DRIVE_STRINGS: Bilingual = {
  title: ['filex drive', 'filex sürücüsü'],
  locked: ['Encrypted folder', 'Şifreli klasör'],
  unlock: ['Enter the password', 'Parolayı gir'],
  edit_together: ['Edit together', 'Birlikte düzenle'],
  open_new: ['Open the new version', 'Yeni sürümü aç'],
  open_in_filex: ['Open in filex', 'filex\'te aç'],
  recover: ['Decide in App settings', 'Uygulama ayarlarında karar ver'],
  discardAsk: ['Delete what was written in {name}?', '{name} dosyasına yazılanlar silinsin mi?'],
  discardDetail: ['It is on this computer and not on the server. It cannot be brought back.', 'Bu bilgisayarda duruyor, sunucuda değil. Geri getirilemez.'],
  discardGo: ['Delete', 'Sil'],
  readableAsk: ['{name} will be readable on this computer', '{name} bu bilgisayarda okunabilir olacak'],
  readableDetail: ['It belongs to an end-to-end encrypted folder. The saved copy is not encrypted.', 'Uçtan uca şifreli bir klasöre ait. Kaydedilen kopya şifreli olmaz.'],
  readableGo: ['Save it readable', 'Okunabilir kaydet'],
  recoverFailed: ['Nothing was done with {name}', '{name} ile ilgili bir şey yapılmadı'],
  recover_changed: ['The server has another version of the file by now, and it was not replaced. Upload this one as a copy, or save it on this computer.',
    'Sunucuda dosyanın artık başka bir sürümü var ve üzerine yazılmadı. Bunu kopya olarak yükle ya da bu bilgisayara kaydet.'],
  recover_editing: ['Somebody is editing the file. Try again when they are done, or upload this one as a copy.',
    'Dosyayı şu anda biri düzenliyor. İşi bitince yeniden dene ya da bunu kopya olarak yükle.'],
  recover_exists: ['There is a file of that name in the folder already, and it was not replaced. Choose another folder.',
    'Klasörde bu adda bir dosya zaten var ve üzerine yazılmadı. Başka bir klasör seç.'],
  recoverNothing: ['Nothing was done', 'Bir şey yapılmadı'],
  recover_none: ['The file is not waiting any more. It has reached the server, or somebody has decided about it already.',
    'Dosya artık beklemiyor. Sunucuya ulaştı ya da hakkında zaten karar verildi.'],
  recover_unfinished: ['The program had not saved it: it may be incomplete. Upload it as a copy, or save it on this computer.',
    'Program kaydetmemişti: eksik olabilir. Kopya olarak yükle ya da bu bilgisayara kaydet.'],
  recover_account: ['It belongs to another account or server.', 'Başka bir hesaba ya da sunucuya ait.'],
  recover_unreadable: ['It was not saved yet when filex stopped, and cannot be read again.', 'filex durduğunda henüz kaydedilmemişti, yeniden okunamıyor.'],
  recover_busy: ['Another window is doing something with the file.', 'Başka bir pencere bu dosyayla ilgileniyor.'],
  stoppedTitle: ['A filex drive was detached', 'Bir filex sürücüsü ayrıldı'],
  stoppedBody: ['{where} stopped working. Attach it again in App settings.', '{where} çalışmayı bıraktı. Uygulama ayarlarından yeniden bağla.'],
  ok: ['OK', 'Tamam'],
  lockBusy: ['{folder} is not locked: a document in it is open for writing. Close it and try again.',
    '{folder} kilitlenmedi: içindeki bir belge yazmak için açık. Belgeyi kapatıp yeniden dene.'],
  lockFailed: ['{folder} could not be locked.', '{folder} kilitlenemedi.'],
  heldTitle: ['{name} was not opened', '{name} açılmadı'],
  held_silent: ['It is on a filex drive, and the drive did not say which file on the server it is.',
    'Bu belge bir filex sürücüsünde ve sürücü, bunun sunucudaki hangi dosya olduğunu söylemedi.'],
  held_account: ['It is on a drive of {server}, and this app is not connected to that server. Add the account here, then open it again.',
    'Bu belge {server} sunucusunun sürücüsünde ve bu uygulama o sunucuya bağlı değil. Hesabı buraya ekle, sonra yeniden aç.'],
  held_older: ['It is on a drive that an older version of filex attached. Detach that drive, attach it again with this version, and open the document from there.',
    'Bu belge, filex\'in eski bir sürümünün bağladığı bir sürücüde. O sürücüyü ayır, bu sürümle yeniden bağla ve belgeyi oradan aç.'],
  held_vault: ['It is in a vault that filex opened on this computer. Open it in the filex window, or with another program of this computer.',
    'Bu belge, filex\'in bu bilgisayarda açtığı bir kasada. Belgeyi filex penceresinde ya da bu bilgisayardaki başka bir programla aç.'],
  held_loopback: ['It is on a drive that a program of this computer serves, as filex does with an open vault. Open it in the filex window, or with another program of this computer.',
    'Bu belge, bu bilgisayardaki bir programın sunduğu bir sürücüde; filex açık bir kasayı böyle gösterir. Belgeyi filex penceresinde ya da bu bilgisayardaki başka bir programla aç.'],
  held_unknown: ['The system does not say what kind of drive it is on, so it may be a filex drive. Copy it to a folder of this computer if it is not from filex.',
    'Sistem, belgenin nasıl bir sürücüde olduğunu söylemiyor; bir filex sürücüsü olabilir. filex\'ten gelmiyorsa onu bu bilgisayardaki bir klasöre kopyala.'],
  send_encrypted: ['{name} comes from an encrypted folder. Where you are sending it, it will be stored so that everybody who can open that folder can read it.',
    '{name} şifreli bir klasörden geliyor, gönderdiğin yerde o klasörü açabilen herkesin okuyabileceği şekilde duracak.'],
  send_served: ['{name} is on a drive that a program of this computer serves, as filex does with an open vault. Where you are sending it, it will be stored so that everybody who can open that folder can read it.',
    '{name}, bu bilgisayardaki bir programın sunduğu bir sürücüde; filex açık bir kasayı böyle gösterir. Gönderdiğin yerde o klasörü açabilen herkesin okuyabileceği şekilde duracak.'],
  send_unknown: ['filex could not find out whether {name} comes from an encrypted folder. Where you are sending it, it will be stored so that everybody who can open that folder can read it.',
    'filex, {name} dosyasının şifreli bir klasörden gelip gelmediğini öğrenemedi. Gönderdiğin yerde o klasörü açabilen herkesin okuyabileceği şekilde duracak.'],
  sendDetail: ['To keep it encrypted, cancel and choose an encrypted folder you have opened.',
    'Şifreli kalması için vazgeç ve açtığın şifreli bir klasörü seç.'],
  sendCancel: ['Cancel', 'Vazgeç'],
  sendAnyway: ['Send anyway', 'Yine de gönder'],
  syncHereTitle: ['{name} cannot be synced', '{name} eşitlenemez'],
  syncHere: ['It is on a filex drive or in an open vault. An encrypted folder reads as plain text there, and syncing would put that on the server. Choose a folder of this computer.',
    'Bu klasör bir filex sürücüsünde ya da açık bir kasada. Şifreli klasörler orada düz okunur ve eşitleme bunu sunucuya koyardı. Bu bilgisayardaki bir klasörü seç.'],
  syncAsk: ['Is {name} on a filex drive or in an open vault?', '{name} bir filex sürücüsünde ya da açık bir kasada mı?'],
  syncAskDetail: ['{path} is served by a program of this computer, or the system does not say what it is. filex shows an open vault this way too. An encrypted folder reads as plain text there, and syncing would put that on the server.\n\nSync it only if you know that it is neither, for example a Samba share of your own. You are asked again if the folder or the drive changes.',
    '{path} bu bilgisayardaki bir programca sunuluyor ya da sistem onun ne olduğunu söylemiyor. filex açık bir kasayı da böyle gösterir. Şifreli klasörler orada düz okunur ve eşitleme bunu sunucuya koyardı.\n\nYalnız ikisi de olmadığını biliyorsan eşitle, örneğin kendi Samba paylaşımınsa. Klasör ya da sürücü değişirse yeniden sorulur.'],
  syncAskCancel: ['Cancel', 'Vazgeç'],
  syncAskAllow: ['It is neither, sync it', 'İkisi de değil, eşitle'],
  heldDetail: ['No copy of it was sent to a server: what an encrypted folder holds would be readable there.',
    'Hiçbir sunucuya kopyası gönderilmedi: şifreli bir klasörün içeriği orada okunabilir olurdu.'],
  quitBusy: ['A document on the filex drive is still open for writing.', 'filex sürücüsündeki bir belge hâlâ yazmak için açık.'],
  quitDetail: ['What a program has not saved yet cannot be saved on the drive once it is detached:\n\n{files}',
    'Bir programın henüz kaydetmediği değişiklikler, sürücü ayrıldıktan sonra oraya kaydedilemez:\n\n{files}'],
  quitStay: ['Keep the drive', 'Sürücü kalsın'],
  quitDetach: ['Detach anyway', 'Yine de ayır'],
  quitLeave: ['Quit anyway', 'Yine de çık'],
};

function driveText(key: string, vars: Record<string, string> = {}): string {
  return bilingual('drivenote', DRIVE_STRINGS, key, spoken(), vars);
}

function startDrives(): void {
  drives = new Drives({
    start: (accountId, args) => {
      const acc = state.accounts.find((a) => a.id === accountId);
      return acc ? startEngine(acc, args) : null;
    },
    onWanted: (wanted) => {
      state.drives = wanted;
      saveState(state);
    },
    onChange: drivesChanged,
    signedIn: (accountId) => state.accounts.some((a) => a.id === accountId && !a.signedOut),
    onSignedOut: (accountId) => markSignedOut(accountId, 'the drive was refused (HTTP 401)'),
    onNotice: (drive, n) => showDriveNotice(drive, n),
    onStopped: (drive) => {
      if (state.notifications !== false) openWithNotify(driveText('stoppedTitle'), driveText('stoppedBody', { where: drive.where }));
    },
    log: (step, detail) => log('drive', step, detail),
  });
  if (driveRefusal(CURRENT_CHANNEL)) return;
  drives.restore((state.drives ?? []).filter((d) => state.accounts.some((a) => a.id === d.accountId)));
}

/** A drive has no window to say that its account was signed out: every program
 *  would only find its files refused. The bell asks for the account on screen
 *  and sync for those with folders; this is for the rest. */
async function checkDriveSignIns(): Promise<void> {
  const ids = new Set((drives?.list() ?? []).filter((d) => d.phase === 'attached').map((d) => d.accountId));
  for (const acc of state.accounts.filter((a) => ids.has(a.id) && !a.signedOut)) {
    const token = acc.token;
    try {
      const res = await net.fetch(serverUrl(acc.serverUrl, '/api/auth/me').toString(), {
        headers: { Authorization: `Bearer ${token}`, Accept: 'application/json' },
        signal: AbortSignal.timeout(15_000),
      });
      // ⚠ Of this token, and not of the one a sign-in brought meanwhile.
      if (res.status === 401 && acc.token === token) markSignedOut(acc.id, 'its drive is refused (HTTP 401)');
    } catch {
      /* no network: nothing was refused */
    }
  }
}

/** The letters a drive can take (Windows). ⚠ A letter whose drive does not
 *  answer is somebody's: a network drive that is away takes its time. */
async function driveLetters(): Promise<string[]> {
  if (process.platform !== 'win32') return [];
  const taken = new Set<string>();
  await Promise.all(
    freeLetters(() => false).map(async (l) => {
      const root = `${l}\\`;
      const there = fs.promises.stat(root).then(() => true, (e: NodeJS.ErrnoException) => e.code !== 'ENOENT');
      if (await Promise.race([there, new Promise<boolean>((r) => setTimeout(() => r(true), 1500))])) taken.add(root);
    }),
  );
  return freeLetters((root) => taken.has(root));
}

/** What the person chose for a file that is not on the server. Every refusal is
 *  said, and leaves the file where it is. */
async function recoverFromDrive(id: string, item: string, action: RecoverAction, parent: BrowserWindow | null): Promise<void> {
  if (!drives) return;
  const shown = drives.get(id)?.left.find((l) => l.id === item);
  const refused = (name: string, code: string, message = '') => {
    const key = `recover_${code}`;
    return askChoice(
      { type: 'info', message: name ? driveText('recoverFailed', { name }) : driveText('recoverNothing'),
        detail: key in DRIVE_STRINGS ? driveText(key) : message, buttons: [driveText('ok')] },
      { hook: 'FILEX_TEST_DRIVE_CHOICE', parent },
    );
  };
  // ⚠ The window may show a moment ago. Whoever pressed a button is told.
  const left = await drives.leftFile(id, item);
  const name = left?.name || left?.folder || shown?.name || shown?.folder || '';
  if (!left || !left.actions.includes(action)) {
    await refused(name, left?.problem || 'none');
    return;
  }
  let to: { file: string; readable: boolean } | null = null;
  if (action === 'discard') {
    const go = await askChoice(
      { type: 'warning', message: driveText('discardAsk', { name }), detail: driveText('discardDetail'),
        buttons: [driveText('sendCancel'), driveText('discardGo')], defaultId: 0, cancelId: 0, noLink: true },
      { hook: 'FILEX_TEST_DRIVE_CHOICE', parent },
    );
    if (go !== 1) return;
  }
  if (action === 'save') {
    if (left.folder) {
      const go = await askChoice(
        { type: 'warning', message: driveText('readableAsk', { name }), detail: driveText('readableDetail'),
          buttons: [driveText('sendCancel'), driveText('readableGo')], defaultId: 0, cancelId: 0, noLink: true },
        { hook: 'FILEX_TEST_DRIVE_CHOICE', parent },
      );
      if (go !== 1) return;
    }
    const dir = await pickDirectory();
    if (!dir) return;
    to = { file: dir, readable: left.folder !== '' };
  }
  try {
    await drives.recover(id, item, action, to);
  } catch (err) {
    const code = err instanceof DriveControlError ? err.code : 'failed';
    if (code === 'locked' && left.folder) {
      openUnlockWindow(id, left.folder);
      return;
    }
    await refused(name, code, String((err as Error)?.message ?? err));
  }
}

/** A drive's sentence as a notification. Settings shows it either way, for a
 *  system that draws none and for a person who switched them off. */
function showDriveNotice(drive: DriveView, n: DriveNotice): void {
  if (state.notifications === false || !Notification.isSupported()) return;
  const actions = driveActions(n);
  try {
    const toast = new Notification({
      title: driveText(actions[0] === 'unlock' ? 'locked' : 'title'),
      body: n.text,
      // Where the system draws no buttons, the press on the text is the first.
      actions: actions.map((a) => ({ type: 'button' as const, text: driveText(a) })),
    });
    const run = (a: DriveAction | undefined) => (a ? runDriveAction(drive, n, a) : openMainWindow());
    toast.on('click', () => run(actions[0]));
    toast.on('action', (e) => run(actions[e.actionIndex]));
    toast.show();
  } catch (err) {
    log('drive', 'no notification', String((err as Error)?.message ?? err));
  }
}

function runDriveAction(drive: DriveView, n: DriveNotice, action: DriveAction): void {
  if (action === 'unlock') {
    openUnlockWindow(drive.id, n.folder);
    return;
  }
  if (action === 'recover') {
    openSettings();
    return;
  }
  void openFromDrive(n.file);
}

/** A notice's file, in its window on the server. */
async function openFromDrive(file: string): Promise<void> {
  try {
    const at = await drives?.resolve(file);
    const acc = at && state.accounts.find((a) => a.id === at.accountId);
    if (acc) openDriveDocument(acc, at.remote, file, null);
  } catch (err) {
    log('drive', 'not opened', String((err as Error)?.message ?? err));
    openMainWindow();
  }
}

/** The windows that ask for a password, one per folder of a drive. */
const unlockWindows: { window: BrowserWindow; drive: string; folder: string }[] = [];

function openUnlockWindow(drive: string, folder: string): void {
  const open = unlockWindows.find((w) => w.drive === drive && w.folder === folder);
  if (open) {
    showWindow(open.window);
    focusWindow(open.window);
    return;
  }
  const win = new BrowserWindow({
    width: 460,
    height: 440,
    title: bilingual('unlock', UNLOCK_WORDS, 'title', spoken()),
    icon: ICON_PATH,
    autoHideMenuBar: true,
    show: false,
    minimizable: false,
    maximizable: false,
    fullscreenable: false,
    backgroundColor: windowGround(),
    webPreferences: { preload: preload('preload-unlock.cjs'), contextIsolation: true, sandbox: true },
  });
  const one = { window: win, drive, folder };
  unlockWindows.push(one);
  win.on('closed', () => unlockWindows.splice(unlockWindows.indexOf(one), 1));
  win.on('page-title-updated', (e) => e.preventDefault());
  // One page and nowhere to go from it.
  win.webContents.setWindowOpenHandler(() => ({ action: 'deny' }));
  win.webContents.on('will-navigate', (e) => e.preventDefault());
  win.once('ready-to-show', () => {
    showWindow(win);
    focusWindow(win);
  });
  void win.loadURL('app://shell/unlock.html');
}

/** Documents are open for writing on a drive that is to go: go anyway? */
async function askDriveBusy(paths: string[], why: 'detach' | 'quit', parent?: BrowserWindow | null): Promise<boolean> {
  const answer = await askChoice(
    {
      type: 'warning',
      message: driveText('quitBusy'),
      detail: driveText('quitDetail', { files: paths.join('\n') }),
      buttons: [driveText('quitStay'), driveText(why === 'quit' ? 'quitLeave' : 'quitDetach')],
      defaultId: 0,
      cancelId: 0,
      noLink: true,
    },
    { hook: 'FILEX_TEST_DRIVE_CHOICE', parent },
  );
  return answer === 1;
}

/** How long quitting waits for the drives to upload. A drive whose input
 *  closed goes on uploading by itself and takes itself off after that. */
const DRIVES_QUIT_MS = 20_000;

/** Takes the drives off before the app ends; they come back with it. False:
 *  a document is open on one, and the app is to stay. */
async function leaveDrives(o: { ask: boolean; wait?: boolean }): Promise<boolean> {
  if (!drives?.up()) return true;
  const all = drives;
  const off = (force: boolean): Promise<string[]> => {
    const closing = all.closeAll({ force });
    return o.wait ? closing : Promise.race([closing, new Promise<string[]>((r) => setTimeout(() => r([]), DRIVES_QUIT_MS))]);
  };
  const busy = await off(false);
  if (busy.length) {
    if (!o.ask || !(await askDriveBusy(busy, 'quit'))) return false;
    await off(true);
  }
  drives = null;
  return true;
}

function wireIpc(): void {
  // Waits for snapd's answer about the keyring plug (asked once, at start), so
  // the sign-in window's first drawing gives the right advice.
  ipcMain.handle('state:get', async () => {
    await keyringPlugAsked;
    return publicState();
  });

  ipcMain.handle('auth:begin', async (e, serverUrl: string, opts?: { insecureSkipTLSVerify?: boolean }) => {
    // ⚠ Refused before the browser opens: a sign-in whose token could not be
    // stored is a round trip through the browser that ends in an error. The
    // window already says why (publicState().keychain); this is the guard.
    const k = keychain();
    if (k !== 'ok') throw keychainRefusal(k);
    // Plain HTTP to a private address only with the person's yes (#173),
    // asked over the window that asked, with the async dialog (askChoice):
    // the main process and every other IPC reply go on meanwhile, and a run
    // answers it with FILEX_TEST_HTTP_CHOICE.
    const { server, askHttp } = serverAddress(serverUrl);
    if (askHttp && !(await askHttpConsent(server, BrowserWindow.fromWebContents(e.sender)))) {
      throw new Error(HTTP_NOT_APPROVED);
    }
    // ⚠ Before the browser opens: the exchange at the end of this sign-in would
    // meet the refusal Chromium keeps, and the one-time code would be spent.
    const skipTLS = server.startsWith('https:') && opts?.insecureSkipTLSVerify === true;
    if (skipTLS && certAnswers.refused(hostOf(server) ?? '')) {
      throw new Error(bilingual('certificate', TLS_WORDS, 'restartFirst', spoken()));
    }
    pendingAuth = { ...beginBrowserAuth(server, (url) => url === server), insecureSkipTLSVerify: skipTLS };
    signInFailure = null;
    // The URL is always handed back: the waiting screen shows it so a user
    // whose browser did not open (none installed, portable browser with no OS
    // handler, locked-down machine) can copy it and go there themselves. It
    // carries only the state and the challenge HASH — no secret.
    return { serverUrl: pendingAuth.serverUrl, authUrl: pendingAuth.authUrl };
  });

  // Manual fallback. The deep link is the happy path, but it does not always
  // arrive: no browser installed, a portable browser the OS has no handler
  // registration for, a locked-down machine, or the user finishing sign-in on
  // ANOTHER device. In all of those the browser still shows the code, and the
  // waiting screen accepts it typed in. state + verifier are already held here,
  // so the user only ever copies the short code — never a token.
  ipcMain.handle('auth:completeManual', async (_e, code: string) => {
    if (!pendingAuth) throw new Error('no sign-in is waiting - start again');
    const trimmed = String(code || '').trim();
    if (!trimmed) throw new Error('paste the code shown in your browser');
    try {
      await completeAuth(pendingAuth.state, trimmed);
    } catch (err) {
      // The server refused it, and a refused exchange uses the attempt up —
      // the window says so and offers a new one rather than a box that can
      // only fail again.
      if (pendingAuth) signInFailure = failureOf(pendingAuth.state, pendingAuth.state, err);
      throw err;
    }
    return publicState();
  });

  // Cancel on the waiting screen: the person chose the server form, so the
  // attempt ends here as well — otherwise the next reload would bring the
  // waiting screen back (issue #36 made the window follow the attempt).
  ipcMain.handle('auth:cancel', () => {
    pendingAuth = null;
    signInFailure = null;
    return publicState();
  });

  ipcMain.handle('auth:signOut', async (_e, id: string) => {
    // The key ends on the server too (task #454), before the account is
    // forgotten here: a few seconds at most, and the account goes whatever
    // the server answers (browser-auth.ts revokeToken).
    const acc = state.accounts.find((a) => a.id === id);
    // Its drives first: what is still on its way up needs the key.
    await drives?.forget(id);
    if (acc?.token) await revokeToken(acc.serverUrl, acc.token);
    removeAccount(state, id);
    saveState(state);
    // Its server's words go with it.
    if (packLanguages.delete(id)) keepPackLanguages();
    onExplorerLanguages(() => forgetExplorerLanguage(explorerLanguagesDir(), id));
    accountsChanged();
    // The copies of its files made for dragging go with it (drag-cache.ts).
    if (dragPrepare?.accountId === id) stopPreparing();
    await dragCache?.forget(id);
    // ⚠ The account's watcher goes with it. Nothing reconciled here before:
    // the process kept syncing with the signed-out account's token — the one
    // credential the user had just asked this computer to forget — until the
    // app restarted. Its pairs stay in pairs.json, inert (no account, no
    // watcher); see docs/DESKTOP.md on signing out vs Reconnect.
    await refreshPairs();
    forgetUnusedFolders();
    if (!activeAccount(state)) {
      mainWindow?.destroy();
      mainWindow = null;
      openShell('/connect', 'filex - Connect');
    } else mainWindow?.reload();
    return publicState();
  });

  ipcMain.handle('auth:switch', (_e, id: string) => {
    if (state.accounts.some((a) => a.id === id)) {
      state.activeId = id;
      saveState(state);
      accountsChanged();
      // ⚠ Forget the bell baseline. Without this, switching to a server whose
      // bell has older ids than the last one would announce its whole backlog
      // — or, the other way round, stay silent about everything new.
      notifier?.reset();
      // No window reload: the page re-mounts the explorer against the new
      // account itself. Tearing the window down would throw away the whole
      // explorer state on every click of the rail.
    }
    return publicState();
  });

  // The explorer talks to the server directly, so it needs a credential. It is
  // handed over one call at a time, for one account, rather than being pushed
  // into the page's state up front — `auth.token` accepts a function precisely
  // so the value does not have to sit in the renderer between requests.
  ipcMain.handle('account:token', (_e, id: string) => {
    const acc = state.accounts.find((a) => a.id === id);
    if (!acc) throw new Error('unknown account');
    return acc.token;
  });

  // The server's own admin panel opens in the BROWSER. It is a web console, it
  // wants the user's real session, and burying it inside a desktop file manager
  // is how the file manager stops looking like a file manager.
  ipcMain.handle('account:openAdmin', (_e, id: string, page?: string, record?: string) => {
    const acc = state.accounts.find((a) => a.id === id);
    if (!acc) throw new Error('unknown account');
    // ⚠ A named page (the bell's "Manage notifications" door, a bell row about
    // the panel), read by the one resolver, never a path the page hands over:
    // this opens the system browser.
    const dest = resolveNotificationTarget({ kind: 'admin', id: page, record });
    void shell.openExternal(serverUrl(acc.serverUrl, notificationHref(dest, '/admin/') || '/admin/').toString());
  });

  // #162 - the navigation panel's "App store" row (the explorer decides it:
  // core lib/appStoreRow, the same rule as the web app). The screen is the
  // server's own page, opened the way a document is: a window of the app,
  // the credential from the header injector, no bridge into the page.
  ipcMain.handle('account:openStore', (_e, id: string) => {
    const acc = state.accounts.find((a) => a.id === id);
    if (!acc) throw new Error('unknown account');
    openStoreWindow(acc);
  });

  // The window's bell marked something read: ask the bell again now, so the
  // dock / tray badge moves with it instead of on the next 15 s tick.
  ipcMain.handle('notify:refresh', () => {
    void notifier?.poll();
  });

  ipcMain.handle('auth:add', () => {
    openShell('/connect', 'filex - Add an account');
  });

  // Reconnect: the same browser sign-in, for the SAME server — so a user
  // whose token was revoked gets it back without retyping the address, and
  // without signing out (which would forget the account's synced folders).
  // Signing in as the same person replaces the token and keeps everything
  // else; see completeAuth().
  ipcMain.handle('auth:reconnect', (_e, id: string) => {
    const acc = state.accounts.find((a) => a.id === id);
    if (!acc) throw new Error('unknown account');
    pendingAuth = { ...beginBrowserAuth(acc.serverUrl, (url) => url === acc.serverUrl), insecureSkipTLSVerify: acc.insecureSkipTLSVerify === true };
    openShell('/reconnect', 'filex - Reconnect');
    return publicState();
  });

  // Settings → an account's certificate switch. The watchers start again with
  // what the account says now; this process's own requests follow at the next
  // start when Chromium has already answered for the host (src/tls-trust.ts),
  // which publicState says.
  ipcMain.handle('account:setSkipTLSVerify', async (_e, id: string, skip: boolean) => {
    const acc = state.accounts.find((a) => a.id === id);
    if (!acc) throw new Error('unknown account');
    if (skip === true) acc.insecureSkipTLSVerify = true;
    else delete acc.insecureSkipTLSVerify;
    saveState(state);
    await restartWatchers();
    return publicState();
  });

  // Settings → "Restart now", the one thing that empties Chromium's answers.
  ipcMain.handle('app:restart', async () => {
    if (!(await leaveDrives({ ask: true }))) return;
    quitting = true;
    app.relaunch();
    app.quit();
  });

  // Host-owned open: a file opens in its OWN frameless document window. The
  // explorer emits `file-opened` (config.openInHost) and the app page calls this.
  ipcMain.handle('doc:open', (_e, accountId: string, remote: string) => {
    const acc = state.accounts.find((a) => a.id === accountId);
    if (!acc) throw new Error('unknown account');
    openViewerWindow(acc, remote);
  });

  // Our OWN window controls — frameless windows have no native caption on
  // Windows/Linux (macOS keeps its traffic lights). Each acts on the window that
  // SENT the call, so these three serve the main window and every document
  // window alike.
  ipcMain.handle('win:minimize', (e) => {
    BrowserWindow.fromWebContents(e.sender)?.minimize();
  });
  ipcMain.handle('win:toggleMaximize', (e) => {
    const w = BrowserWindow.fromWebContents(e.sender);
    if (!w) return;
    if (w.isMaximized()) w.unmaximize();
    else w.maximize();
  });
  ipcMain.handle('win:close', (e) => {
    BrowserWindow.fromWebContents(e.sender)?.close();
  });

  // The window's connection check before it mounts an explorer: a 401 marks
  // the account (Reconnect), a failure is "Can't reach" with Try again. The
  // list is handed to the explorer, which saves it asking again. (Before 0.70
  // the explorer did not find the storages itself: without this list the
  // window opened on an empty "/" and never issued a listing request.)
  /** Accounts whose server did not answer when it was last asked for its storages. */
  const unreachable = new Set<string>();
  ipcMain.handle('remote:storages', async (_e, accountId: string) => {
    const acc = state.accounts.find((a) => a.id === accountId);
    if (!acc) throw new Error('unknown account');
    const url = serverUrl(acc.serverUrl, '/api/files/manager');
    url.searchParams.set('action', 'index');
    const wasAway = unreachable.has(acc.id);
    // A server that takes the connection and never answers is away too.
    unreachable.add(acc.id);
    const res = await net.fetch(url.toString(), {
      headers: { Authorization: `Bearer ${acc.token}` },
      signal: AbortSignal.timeout(10_000),
    });
    if (!nobodyBehind(res.status)) unreachable.delete(acc.id);
    // ⚠ A 401 here is the server saying the token is dead, not "try again":
    // the window used to show "Can't reach" with a Try again that could never
    // work. Mark the account; the window asks the main process and offers
    // Reconnect instead.
    if (res.status === 401) markSignedOut(acc.id, 'the file listing was refused (HTTP 401)');
    if (!res.ok) throw new Error(`server said ${res.status}`);
    // Back: the language, and the words kept for the next time it is away.
    if (wasAway) void syncAccountLocale();
    const body = (await res.json()) as { storages?: string[] };
    const names = body.storages ?? [];
    if (names.join('\n') !== (acc.storages ?? []).join('\n')) {
      acc.storages = names;
      saveState(state);
    }
    return names.map((name) => ({ name }));
  });

  // ── without a server (src/offline.ts) ──
  //
  // What the window opens on: the storages as last listed, when there is
  // something of this account on this computer; null when there is nothing.
  // The explorer's own words for a start without the server.
  ipcMain.handle('account:keptLanguage', (_e, accountId: string) => {
    const acc = state.accounts.find((a) => a.id === accountId);
    return acc ? keptExplorerLanguage(explorerLanguagesDir(), acc) : null;
  });
  ipcMain.handle('offline:storages', async (_e, accountId: string) => {
    const acc = state.accounts.find((a) => a.id === accountId);
    // A refusal, or an error of the server itself, is said as it is.
    if (!acc || acc.signedOut || !unreachable.has(acc.id)) return null;
    // At start the window can ask before the pair list was read.
    if (knownPairs.length === 0) await refreshPairs();
    const kept = offlinePairs(acc.id).map((p) => p.remote.slice(0, p.remote.indexOf('://')));
    if (kept.length === 0) return null;
    return [...new Set([...(acc.storages ?? []), ...kept])].map((name) => ({ name }));
  });

  ipcMain.handle('offline:list', (_e, accountId: string, remote: string) =>
    offlineListing(offlinePairs(String(accountId)), normRemote(remote)));

  ipcMain.handle('offline:open', async (_e, accountId: string, remote: string) => {
    const found = await offlineFile(offlinePairs(String(accountId)), normRemote(remote));
    if (found.kind !== 'file') return found.kind;
    if (!opensAsDocument(found.local)) {
      shell.showItemInFolder(found.local);
      return 'shown';
    }
    const why = process.env.FILEX_TEST_NO_OPEN ? '' : await shell.openPath(found.local);
    log('offline', why ? 'no program opened the file' : 'opened with the system\'s program', { path: found.local, why });
    return why ? 'failed' : 'opened';
  });

  // One change in a kept folder, carried out by the engine and sent by it when
  // the server is back. `local`: what is added, a path the preload read from
  // the dropped file itself.
  ipcMain.handle('offline:do', async (e, accountId: string, asked: OfflineOp, local?: string) => {
    fromMain(e);
    const acc = state.accounts.find((a) => a.id === String(accountId));
    if (!acc || acc.signedOut) return { ok: false, code: 'signed_out' };
    const op = { ...asked } as OfflineOp;
    if ('path' in op) op.path = normRemote(String(op.path));
    if ('to' in op) op.to = normRemote(String(op.to));
    const plan = offlinePlan(offlinePairs(acc.id), op, typeof local === 'string' ? local : undefined);
    if ('code' in plan) return { ok: false, code: plan.code };
    const done = await doInPair(plan.pair.id, plan.op).catch((err) => ({ ok: false, code: 'failed', error: String(err), local: undefined }));
    let code = done.ok ? '' : done.code || 'failed';
    if (done.ok && op.op === 'remove') {
      // Into this computer's trash. The engine then finds it gone, and the
      // server's trash gets it too.
      await shell.trashItem(done.local!).catch((err) => {
        code = 'in_use';
        log('offline', 'not put into the trash', { path: done.local, why: String(err) });
      });
    }
    if (code && !done.ok) log('offline', 'a change was refused', { op: op.op, code, why: done.error });
    for (const w of BrowserWindow.getAllWindows()) w.webContents.send('sync:changed');
    return code ? { ok: false, code } : { ok: true };
  });

  // What waits to be sent, and what came of it. `everything` reads the folders
  // on the disk; else only a pair with something written down is asked about.
  ipcMain.handle('offline:pending', async (e, accountId: string, everything: boolean): Promise<OfflinePending> => {
    fromMain(e);
    const paused = state.syncPaused === true;
    const acc = state.accounts.find((a) => a.id === String(accountId));
    const none = { items: [], total: 0, paused };
    if (!acc || acc.signedOut) return none;
    if (knownPairs.length === 0) await refreshPairs();
    const pairs = offlinePairs(acc.id);
    const status = supervisor?.statuses().find((s) => s.accountId === acc.id);
    const failing = !!status && anyError(status);
    // Asking looks through the folders, so it is asked when there is a reason:
    // something written down, sync paused, or (Files On-Demand, whose failed
    // uploads are written nowhere) an error that stands.
    const noted = ({ id, onDemand }: OfflinePair): boolean => {
      if (paused || (onDemand && failing)) return true;
      const s = engineState<{ intents?: unknown[]; problems?: unknown[]; away?: boolean }>('intents', id);
      return !!s && (!!s.intents?.length || !!s.problems?.length || s.away === true);
    };
    if (everything ? pairs.length === 0 : !pairs.some(noted)) return none;
    try {
      return { ...pendingFrom(await pendingOfAccount(acc.id), pairs), paused };
    } catch (err) {
      log('offline', 'the waiting changes could not be read', String(err));
      return none;
    }
  });

  // #47 — ⌘K across every account on the rail. The mounted explorer holds a
  // credential for ONE account (its own, fetched per call); it reaches the
  // others only through `config.accountSearch`, and these two answer with the
  // token kept here, which never crosses into the page. Addresses:
  // src/remote-search.ts.
  ipcMain.handle(
    'remote:search',
    async (_e, accountId: string, query: string, opts?: { limit?: number; scope?: string }) => {
      const acc = state.accounts.find((a) => a.id === accountId);
      // A signed-out account has nothing to say; it is not an error to report
      // in the middle of somebody else's search.
      if (!acc || acc.signedOut) return [];
      const res = await net.fetch(remoteSearchUrl(acc.serverUrl, query, opts), {
        headers: { Authorization: `Bearer ${acc.token}` },
      });
      if (res.status === 401) {
        markSignedOut(acc.id, 'a search was refused (HTTP 401)');
        return [];
      }
      if (!res.ok) throw new Error(`server said ${res.status}`);
      return searchResults(await res.json());
    },
  );

  ipcMain.handle('remote:download', (e, accountId: string, remote: string) => {
    const acc = state.accounts.find((a) => a.id === accountId);
    if (!acc) throw new Error('unknown account');
    // ⚠ The credential is put on the request HERE rather than left to
    // wireWebRequest: that one picks a token by ORIGIN, the active
    // account first, and two accounts on one server share an origin — the
    // download would go out as whoever the window is showing, and come back as
    // that person's 403 (or, worse, as that person's file of the same name).
    // Same save path as every other download in this window (openOutward).
    const win = BrowserWindow.fromWebContents(e.sender) ?? mainWindow;
    win?.webContents.downloadURL(remoteDownloadUrl(acc.serverUrl, remote), {
      headers: { Authorization: `Bearer ${acc.token}` },
    });
  });

  // The server's own identity — the logo and name an admin set under Branding.
  // A desktop client that shows the vendor's mark while the server it is looking
  // at has its own is a client that looks like it belongs to someone else.
  //
  // ⚠ Public endpoint, deliberately called WITHOUT the token: /api/branding is
  // what the login page reads before there is a session, and sending a bearer
  // to it would make the one screen that must work before sign-in depend on one.
  // A site-relative logo is absolutised here — the page lives on app://filex, so
  // a bare "/uploads/logo.png" would resolve against the app, not the server.
  ipcMain.handle('remote:branding', async (_e, accountId: string) => {
    const acc = state.accounts.find((a) => a.id === accountId);
    if (!acc) throw new Error('unknown account');
    const res = await net.fetch(serverUrl(acc.serverUrl, '/api/branding').toString());
    if (!res.ok) throw new Error(`server said ${res.status}`);
    const body = (await res.json()) as { name?: string; logo_url?: string; accent?: string };
    let logo = String(body.logo_url ?? '').trim();
    if (logo && !/^(https?:|data:)/i.test(logo)) {
      try {
        logo = new URL(logo, acc.serverUrl).toString();
      } catch {
        logo = '';
      }
    }
    return { name: String(body.name ?? '').trim(), logoUrl: logo, accent: String(body.accent ?? '').trim() };
  });

  // Walks the server's real folder tree for the sync picker. Typing
  // `storage://some/path` by hand is a guess about someone else's server.
  ipcMain.handle('remote:browse', async (_e, accountId: string, remotePath: string) => {
    const acc = state.accounts.find((a) => a.id === accountId);
    if (!acc) throw new Error('unknown account');
    const url = serverUrl(acc.serverUrl, '/api/files/manager');
    url.searchParams.set('action', 'index');
    if (remotePath) url.searchParams.set('path', remotePath);
    const res = await net.fetch(url.toString(), {
      headers: { Authorization: `Bearer ${acc.token}` },
    });
    if (res.status === 401) markSignedOut(acc.id, 'the folder picker was refused (HTTP 401)');
    if (!res.ok) throw new Error(`server said ${res.status}`);
    const body = (await res.json()) as {
      storages?: string[];
      files?: { basename: string; type: string }[];
    };
    // At the root the server lists storages, not files; inside one it lists
    // entries. A storage is a folder as far as this picker is concerned.
    // #510: files are listed too (`dir: false`, after the folders): one can
    // be synced by itself (sync:add with kind 'file').
    if (!remotePath) {
      return (body.storages ?? []).map((s) => ({ name: s, path: `${s}://`, dir: true }));
    }
    const base = remotePath.endsWith('://') || remotePath.endsWith('/') ? remotePath : `${remotePath}/`;
    const entries = (body.files ?? [])
      .filter((f) => f.type === 'dir' || f.type === 'file')
      .map((f) => ({ name: f.basename, path: `${base}${f.basename}`, dir: f.type === 'dir' }));
    return [...entries.filter((e) => e.dir), ...entries.filter((e) => !e.dir)];
  });

  // ── "Mount as a drive" (src/drive.ts) ───────────────────────────────────

  const drivePublicState = async () => ({
    // Why this copy attaches no drive ('' when it does).
    refusal: driveRefusal(CURRENT_CHANNEL),
    platform: process.platform,
    letters: await driveLetters(),
    drives: (drives?.list() ?? []).map((d) => ({ ...d, notices: d.notices.map((n) => ({ ...n, actions: driveActions(n) })) })),
  });

  ipcMain.handle('drive:state', async () => {
    await Promise.all((drives?.list() ?? []).map((d) => drives!.refresh(d.id)));
    return drivePublicState();
  });

  ipcMain.handle('drive:mount', async (_e, accountId: string, storage?: string, letter?: string) => {
    if (driveRefusal(CURRENT_CHANNEL) || !state.accounts.some((a) => a.id === accountId)) return drivePublicState();
    await drives?.attach(accountId, storage || undefined, /^[D-Z]:$/.test(letter ?? '') ? letter : undefined);
    return drivePublicState();
  });

  ipcMain.handle('drive:unmount', async (e, accountId: string, storage?: string) => {
    const id = driveId(accountId, storage);
    try {
      await drives?.detach(id);
    } catch (err) {
      if (!(err instanceof DriveControlError) || err.code !== 'busy') throw err;
      if (await askDriveBusy(err.paths, 'detach', BrowserWindow.fromWebContents(e.sender))) await drives?.detach(id, { force: true });
    }
    return drivePublicState();
  });

  ipcMain.handle('drive:unlock', (_e, id: string, folder: string) => openUnlockWindow(id, folder));

  ipcMain.handle('drive:lock', async (e, id: string, folder: string) => {
    try {
      await drives?.lock(id, folder);
    } catch (err) {
      const busy = err instanceof DriveControlError && err.code === 'busy' ? err.paths : null;
      await askChoice(
        {
          type: 'info',
          message: driveText(busy ? 'lockBusy' : 'lockFailed', { folder }),
          detail: busy ? busy.join('\n') : String((err as Error)?.message ?? err),
          buttons: [driveText('ok')],
        },
        { hook: 'FILEX_TEST_DRIVE_CHOICE', parent: BrowserWindow.fromWebContents(e.sender) },
      );
    }
    return drivePublicState();
  });

  ipcMain.handle('drive:recover', async (e, id: string, item: string, action: string) => {
    const what = RECOVER_ACTIONS.find((a) => a === action);
    if (what) await recoverFromDrive(id, item, what, BrowserWindow.fromWebContents(e.sender));
    return drivePublicState();
  });

  ipcMain.handle('drive:notice', (_e, id: string, notice: number, action: string) => {
    const drive = drives?.get(id);
    const n = drive?.notices.find((one) => one.id === notice);
    const what = n && driveActions(n).find((one) => one === action);
    if (drive && n && what) runDriveAction(drive, n, what);
  });

  // The password window. ⚠ Which folder it is about is known by the window
  // that asks, never taken from the page.
  ipcMain.handle('unlock:get', (e) => {
    const one = unlockWindows.find((w) => !w.window.isDestroyed() && w.window.webContents === e.sender);
    const drive = one && drives?.get(one.drive);
    if (!one || !drive) return null;
    return {
      folder: one.folder,
      drive: drive.where || driveText('title'),
      changed: drive.folders.some((f) => f.root === one.folder && f.state === 'key_changed'),
      leavesCopies: drive.leavesCopies,
      words: Object.fromEntries(Object.keys(UNLOCK_WORDS).map((k) => [k, bilingual('unlock', UNLOCK_WORDS, k, spoken())])),
      lang: effectiveLocale(),
      rtl: spoken().pack?.rtl === true,
    };
  });

  ipcMain.handle('unlock:submit', async (e, secret: string, recovery: boolean) => {
    const one = unlockWindows.find((w) => !w.window.isDestroyed() && w.window.webContents === e.sender);
    if (!one || !drives) return { ok: false, code: 'gone', detail: '' };
    try {
      const { unsaved } = await drives.unlock(one.drive, one.folder, recovery === true ? { recoveryKey: String(secret) } : { password: String(secret) });
      return { ok: true, unsaved };
    } catch (err) {
      const code = err instanceof DriveControlError ? err.code : 'failed';
      return { ok: false, code: code in UNLOCK_WORDS ? code : 'failed', detail: String((err as Error)?.message ?? '') };
    }
  });

  ipcMain.handle('unlock:close', (e) => {
    unlockWindows.find((w) => !w.window.isDestroyed() && w.window.webContents === e.sender)?.window.close();
  });

  // Where the log lives, so a report can name it and Settings can open it.
  ipcMain.handle('app:logPath', () => logPath());

  ipcMain.handle('shell:openPath', (_e, target: string) => {
    void shell.openPath(target);
  });

  // ⚠ Electron has NO Web Share API — measured: navigator.share is undefined in
  // this shell. The explorer already has a share button, gated on exactly that,
  // so in the desktop app it simply never appeared. Rather than bolt a second
  // share UI next to the product's own one, the page polyfills navigator.share
  // onto this handler, and the existing button lights up.
  //
  // What "native" can honestly mean per platform:
  //   macOS   — the real system share sheet (Electron's ShareMenu).
  //   Windows — the OS share sheet needs WinRT, which Electron does not expose
  //             and which no amount of wishing will summon. A native context
  //             menu with the two things people actually do with a link is the
  //             honest substitute; it is a real OS menu, not a drawn imitation.
  //   Linux   — same.
  ipcMain.handle('app:share', async (e, data: { title?: string; text?: string; url?: string }) => {
    const url = data?.url ?? '';
    const text = data?.text ?? '';
    const body = [text, url].filter(Boolean).join('\n');
    if (!body) throw new Error('nothing to share');

    const win = BrowserWindow.fromWebContents(e.sender) ?? mainWindow ?? undefined;

    if (process.platform === 'darwin') {
      const { ShareMenu } = await import('electron');
      const menu = new ShareMenu({
        texts: text ? [text] : undefined,
        urls: url ? [url] : undefined,
      });
      menu.popup({ window: win });
      return { via: 'system-share-sheet' };
    }

    return await new Promise<{ via: string }>((resolve, reject) => {
      let settled = false;
      const finish = (via: string) => {
        if (!settled) { settled = true; resolve({ via }); }
      };
      // ⚠ Electron 44 rebuilt `clipboard` on the W3C Clipboard API: writeText
      // returns a Promise now. Resolving the share before it settles would
      // report "copied" for a write that may have failed, and a rejection
      // nobody awaits surfaces in the process-wide unhandledRejection handler
      // instead of at the caller. The choice is claimed SYNCHRONOUSLY (so the
      // menu-close callback below cannot turn a completed pick into an
      // AbortError while the write is in flight); the answer waits for the write.
      const copy = (textToCopy: string, via: string) => {
        if (settled) return;
        settled = true;
        clipboard.writeText(textToCopy).then(() => resolve({ via }), reject);
      };
      const menu = Menu.buildFromTemplate([
        {
          label: data?.title ? `Share “${data.title}”` : 'Share link',
          enabled: false,
        },
        { type: 'separator' },
        {
          label: 'Copy link',
          click: () => copy(url || body, 'clipboard'),
        },
        {
          label: 'Copy message with link',
          click: () => copy(body, 'clipboard-full'),
        },
        { type: 'separator' },
        {
          label: 'Send by email…',
          click: () => {
            const subject = encodeURIComponent(data?.title ?? 'filex');
            void shell.openExternal(`mailto:?subject=${subject}&body=${encodeURIComponent(body)}`);
            finish('mail');
          },
        },
        {
          label: 'Open in browser',
          enabled: !!url,
          click: () => { void shell.openExternal(url); finish('browser'); },
        },
      ]);
      menu.popup({
        window: win,
        // Dismissing the menu is a completed interaction in the Web Share
        // contract too — it rejects with AbortError, which the caller ignores.
        callback: () => {
          if (!settled) { settled = true; reject(new Error('AbortError')); }
        },
      });
    });
  });

  // "Check now" from Settings — the same check the timer runs.
  ipcMain.handle('update:check', () => {
    if (!app.isPackaged || process.env.FILEX_NO_UPDATE === '1') return publicState();
    // A store copy has no check of its own to run; Settings offers the store page.
    if (CURRENT_CHANNEL) return publicState();
    if (manualUpdates) {
      void checkFeedForManualUpdate();
      return publicState();
    }
    pushUpdateState({ status: 'checking' });
    autoUpdater.checkForUpdates().catch(() => {});
    return publicState();
  });

  // Opens the manual download in the browser. Only meaningful on a build that
  // cannot swap itself; the URL comes from the feed, never the renderer.
  // On a store copy the same button opens the store's page for filex.
  ipcMain.handle('update:download', () => {
    if ((updateState.status === 'manual' || updateState.status === 'store') && updateState.url) {
      void shell.openExternal(updateState.url);
    }
    return publicState();
  });

  // The Store copy's "Start when I sign in" lives in Windows Settings → Apps →
  // Startup (the startup task in build/appx-extensions.xml). A fixed URL from
  // here, never one from the renderer.
  ipcMain.handle('login:osSettings', () => {
    if (CURRENT_CHANNEL === 'msstore') void shell.openExternal('ms-settings:startupapps');
    return publicState();
  });

  // Windows' installed-apps list, where the filex.sh copy is removed. The app
  // does not run that copy's uninstaller itself: launched from inside the
  // package, its registry clean-up would land in the package's private hive
  // and leave the real uninstall entry behind.
  ipcMain.handle('app:osAppsSettings', () => {
    if (CURRENT_CHANNEL === 'msstore') void shell.openExternal('ms-settings:appsfeatures');
    return publicState();
  });

  // "Install it now" from Settings — the same silent swap the idle watcher does
  // on its own, just earlier. Never the wizard.
  ipcMain.handle('update:install', () => {
    if (updateState.status !== 'ready') return publicState();
    void applyUpdateQuietly({ ask: true });
    return publicState();
  });

  ipcMain.handle('settings:set', async (_e, patch: Partial<DesktopState>) => {
    if (typeof patch.syncPaused === 'boolean') await setSyncPaused(patch.syncPaused);
    // Limits, the window and the language are engine flags: a change
    // restarts the watchers (watchChanged, below).
    const watchBefore = watchPrefsKey(currentWatchPrefs());
    if ('limitDownKiB' in patch) state.limitDownKiB = normLimit(patch.limitDownKiB);
    if ('limitUpKiB' in patch) state.limitUpKiB = normLimit(patch.limitUpKiB);
    if ('syncWindow' in patch) {
      // ⚠ The engine judges the window and this stores its answer (B17): a
      // parser of the app's own disagreed with it. A refused window leaves
      // the stored one as it was, and the page shows the engine's reason.
      const ans = await checkWindow(typeof patch.syncWindow === 'string' ? patch.syncWindow : '', effectiveLocale()).catch(
        (e: unknown) => ({ ok: false, window: '', code: 'engine', message: String((e as Error)?.message ?? e) }),
      );
      if (ans.ok) {
        state.syncWindow = ans.window;
        syncWindowProblem = null;
      } else {
        syncWindowProblem = ans.message;
      }
    }
    if (typeof patch.runInBackground === 'boolean') state.runInBackground = patch.runInBackground;
    if (typeof patch.notifications === 'boolean') state.notifications = patch.notifications;
    if (typeof patch.launchAtLogin === 'boolean') {
      state.launchAtLogin = patch.launchAtLogin;
      setLoginItem(patch.launchAtLogin);
    }
    // Not a preference — the ground the window is painting right now, so the
    // NEXT launch can open on it instead of flashing. See windowGround().
    if (typeof patch.themeBg === 'string' && /^#[0-9a-fA-F]{3,8}$/.test(patch.themeBg)) {
      state.themeBg = patch.themeBg;
    }
    // ⚠⚠ The language is the ACCOUNT's (#191): a pick here is written to the
    // account on the server - the web panel, every notification and the sync
    // engine follow it - and only then drawn here (applyAccountLocale relabels
    // the tray and the window and restarts that account's watchers). With
    // nobody signed in there is no account to write to: the app speaks the
    // system's language and the choice is not offered (app.html).
    if (typeof patch.locale === 'string' && /^[a-z]{2,3}(-[a-z0-9]{2,8})*$/i.test(patch.locale)) {
      const acc = activeAccount(state);
      if (acc && !acc.signedOut && (await writeAccountLocale(acc, patch.locale))) {
        applyAccountLocale(acc, patch.locale);
      } else {
        log('app', 'the account language could not be written', { account: acc?.id ?? null, lang: patch.locale });
      }
    }
    const watchChanged = watchPrefsKey(currentWatchPrefs()) !== watchBefore;
    saveState(state);
    if (watchChanged) {
      log('sync', 'limits, window or language changed; restarting the watchers', currentWatchPrefs());
      await restartWatchers();
    }
    return publicState();
  });

  // App settings' "Sync a folder…" (the active account) and the explorer's
  // "Sync this folder…" (#481: the account its window was mounted for, as
  // the keep hooks do, so a rail switch cannot pair it with another one).
  //
  // #510 (GitHub #188), kind 'file': the explorer's "Sync this file…" or a
  // file picked in App settings. The person picks the FOLDER here and the file
  // is kept in it under its own name: a file pair keeps its name on both sides
  // (the engine refuses anything else, filesync Store.AddPair). A file of that
  // name already there is never overwritten blindly: the first pass adopts an
  // identical copy and keeps both of two different ones (the server's beside
  // it under a conflict name, this one uploaded; filesync plan.go).
  ipcMain.handle('sync:add', async (_e, remotePath: string, accountId?: string, kind?: string) => {
    const acc = accountId ? state.accounts.find((a) => a.id === String(accountId)) : activeAccount(state);
    if (!acc) throw new Error(accountId ? 'unknown account' : 'no active account');
    const remote = String(remotePath || '').trim();
    // The remote side must name a storage. A bare path is ambiguous the moment
    // a server hosts more than one, and guessing would pair the wrong folder.
    if (!remote.includes('://')) {
      throw new Error('Enter the server folder as storage://path, for example docs://reports');
    }
    if (kind === 'file') {
      const file = normRemote(remote);
      const rel = file.slice(file.indexOf('://') + 3);
      // Refused here as well as in the engine, and before any dialog: the wire
      // path comes from the server's listing (see sync:keep).
      if (rel.split('/').includes('..')) throw new Error(`not a server file: ${file}`);
      const name = rel.slice(rel.lastIndexOf('/') + 1);
      if (!name) throw new Error(syncText('syncFileStorageRoot'));
      const picked = await pickSyncFolder({ title: syncText('syncFileTitle', { name }), buttonLabel: syncText('syncFileButton') });
      if (!picked) return publicState();
      const { dir } = picked;
      const local = path.join(dir, fsSegment(name));
      // The folder may be reachable while the file is not: `~/.bashrc` in the
      // snap (src/snap-plugs.ts → hiddenInSnapHome).
      if (!(await snapReaches(local))) return publicState();
      await addPair(local, file, acc.id, true, effectiveLocale(), picked.notFilex);
      await refreshPairs();
      return publicState();
    }
    const picked = await pickSyncFolder();
    if (!picked) return publicState();
    await addPair(picked.dir, remote, acc.id, false, effectiveLocale(), picked.notFilex);
    await refreshPairs();
    return publicState();
  });

  ipcMain.handle('sync:remove', async (_e, id: string) => {
    const p = knownPairs.find((x) => x.id === String(id));
    if (p?.on_demand && !(await confirmOnDemandOff(p))) return publicState();
    await removeSyncedFolder(String(id));
    return publicState();
  });

  ipcMain.handle('sync:onDemandOn', async () => {
    await turnOnDemandOn();
    return publicState();
  });

  ipcMain.handle('sync:refresh', async () => {
    await refreshPairs();
    return publicState();
  });

  // ── items the engine holds for a decision (`hold_new` / `held`) ──
  //
  // A first sync that would push a stale mirror's worth of files into a
  // server folder with content holds them instead. The two answers are the
  // engine's own commands; afterwards the pair's watcher is restarted so the
  // decision is acted on now rather than at the next tick.

  const holdAnswer = async (pairId: string, act: (id: string) => Promise<string>): Promise<void> => {
    const pair = knownPairs.find((p) => p.id === pairId);
    if (!pair) return; // the list was stale; the next refresh says so
    // The order — watcher stopped first — is answerHold's (sync-policy.ts).
    const said = await answerHold({
      stop: () => {
        if (pair.account) supervisor?.stop(pair.account);
      },
      act: () => act(pair.id),
      refresh: () => refreshPairs(),
      onError: (e) =>
        tellUser('error', syncText('holdTitle'), syncText('holdFailed', { err: String((e as Error)?.message ?? e) })),
    });
    if (said !== null) log('sync', 'hold answered', { pairId, said });
  };

  ipcMain.handle('sync:holdUpload', async (_e, pairId: string) => {
    await holdAnswer(String(pairId), confirmHeld);
    return publicState();
  });

  // A pair the engine does not sync because its folder may be on a filex
  // drive. ⚠ The button is in the page, the word is given here.
  ipcMain.handle('sync:allow', async (_e, pairId: string) => {
    const pair = knownPairs.find((p) => p.id === String(pairId));
    if (!pair || !(await maySync(pair.local, pair.file === true))) return publicState();
    const said = await answerHold({
      stop: () => {
        if (pair.account) supervisor?.stop(pair.account);
      },
      act: () => allowPair(pair.id, effectiveLocale()),
      refresh: () => refreshPairs(),
      onError: (e) => tellUser('error', driveText('syncHereTitle', { name: path.basename(pair.local) }), String((e as Error)?.message ?? e)),
    });
    if (said !== null) log('sync', 'the folder was allowed', { pairId: pair.id });
    return publicState();
  });

  ipcMain.handle('sync:holdDiscard', async (_e, pairId: string) => {
    const pair = knownPairs.find((p) => p.id === String(pairId));
    if (!pair) return publicState();
    const n = heldItems(pair);
    // ⚠ Asked natively, defaulting to Cancel: these are files on this
    // computer, and one misplaced click next to "Upload them" must not be
    // what deletes them. They are deleted, not moved into a local trash
    // (task #259), and the dialog says so.
    const response = await askChoice({
      type: 'question',
      title: syncText('discardTitle'),
      message: n === 1 ? syncText('discardMessageOne') : syncText('discardMessage', { n: String(n) }),
      detail: syncText('discardDetail', { local: pair.local }),
      buttons: [syncText('discardButton'), syncText('cancel')],
      defaultId: 1,
      cancelId: 1,
      noLink: true,
    });
    if (response !== 0) return publicState();
    // The engine asks the pair's server which files it still has a copy of
    // (task #259), so it runs with that account's sign-in.
    const acc =
      state.accounts.find((a) => a.id === pair.account) ?? (state.accounts.length === 1 ? state.accounts[0] : undefined);
    const box: { outcome: ReturnType<typeof discardOutcome> | null } = { outcome: null };
    await holdAnswer(pair.id, async (id) => {
      if (!acc?.token) throw new Error(syncText('discardNoAccount'));
      box.outcome = discardOutcome(await discardHeld(id, { serverUrl: acc.serverUrl, token: acc.token }, effectiveLocale()));
      return box.outcome.message;
    });
    const o = box.outcome;
    if (o) {
      // The files left here are the ones the person has to look at: each with
      // the engine's own sentence for why.
      await tellUser(
        o.kept.length > 0 ? 'warning' : 'info',
        syncText('holdTitle'),
        o.message,
        o.kept.length > 0 ? discardDetail(o, 12, (n) => syncText('discardMore', { n: String(n) })) : undefined,
      );
    }
    return publicState();
  });

  // ── dragging files OUT onto the desktop ──────────────────────────
  //
  // Two calls, because the bytes have to be on this computer before an OS drag
  // can start (the shell copies from a path at DROP time — there is no
  // virtual-file API to borrow). `drag:prepare` materialises the selection and
  // `drag:start` hands the paths to the OS. The explorer only calls the second
  // one after the first said ready, so an internal move never waits on a
  // download it does not need.

  ipcMain.handle('drag:prepare', async (_e, accountId: string, items: DragItem[]) => {
    const acc = state.accounts.find((a) => a.id === accountId);
    if (!acc) throw new Error('unknown account');
    if (!dragCache || !Array.isArray(items) || items.length === 0) return { ready: false };
    const res = await prepareDrag(acc, items).done;
    // The paths travel back with the answer: the page is ours, a local path is
    // not a secret (Settings shows the mirror roots), and a contract whose
    // result can be looked at is one that can be MEASURED — the OS drag loop
    // itself cannot be driven from a script.
    return res;
  });

  // The mouse button came up while drag:start was still at work: there is no
  // gesture left to hand to the OS (drag-start.ts).
  ipcMain.handle('drag:release', () => {
    if (dragGesture) dragGesture.released = true;
  });

  ipcMain.handle('drag:start', async (e, accountId: string, items: DragItem[]) => {
    const acc = state.accounts.find((a) => a.id === accountId);
    if (!acc || !dragCache || !Array.isArray(items) || items.length === 0) return false;
    if (dragGesture) dragGesture.released = true;
    const gesture: Gesture = { released: false };
    dragGesture = gesture;
    // The preparation of THIS drag, once it has ended.
    let prepared: Prepared | null = null;
    try {
      return await startDrag(items, gesture, {
        prepare: () => {
          const run = prepareDrag(acc, items);
          void run.done.then((res) => {
            prepared = res;
          });
          return run;
        },
        // The App Sandbox: nobody can see where a stand-in lands (channel.ts → masSandbox).
        standIns: masSandbox(CURRENT_CHANNEL) ? null : () => layStandIns(acc, items, () => prepared),
        hand: (paths, kind) => {
          // Logged either way, so which copies went to which account's drag can
          // be read back (search-e2e.mjs does).
          dragLog(kind === 'files' ? 'prepared copies' : 'handing over stand-ins', { account: acc.id, paths });
          beginOsDrag(e.sender, paths);
          dragLog('os drag returned', { note: 'on Windows this means the user has let go' });
        },
        say: (pr) => mainWindow?.webContents.send('drag:progress', pr),
      });
    } finally {
      if (dragGesture === gesture) dragGesture = null;
    }
  });

  /**
   * Stand-ins, for files that are not here yet: empty ones copy in
   * microseconds, so the drag starts NOW whatever the size; we then find where
   * they landed and put the real bytes there. See dropwatch.ts for what this
   * can and cannot see. `prepared`: how this drag's preparation ended, if it has.
   *
   * ⚠⚠ THE WATCHER GOES UP FIRST, AND IT IS NOT A STYLE CHOICE.
   * `startDrag` hands control to the operating system's own drag loop, and on
   * Windows that loop is MODAL: the call does not return until the user lets
   * go. Arming the watcher after it therefore arms it after the drop has
   * already happened — the creation event is long gone, nothing is ever
   * found, and what the user dropped stays exactly as the shell left it: EMPTY.
   * (Measured 2026-08-29, the maintainer, translated from Turkish: "I drag a
   * folder onto the desktop and its insides still come over empty".)
   */
  const layStandIns = async (
    acc: Account,
    items: DragItem[],
    prepared: () => Prepared | null,
  ): Promise<{ paths: string[]; ready: Promise<unknown>; discard: () => void }> => {
    dragDropCancel();
    const cache = dragCache!;
    const session = await createPlaceholders(cache.rootDir, acc.id, items);
    dragLog('stand-ins', { dir: session.dir, names: session.paths.map((p) => path.basename(p)) });
    const watch = watchForDrop({
      names: session.paths.map((p) => path.basename(p)),
      ignoreDirs: [cache.rootDir],
      timeoutMs: 60_000,
    });
    dragDrop = { cancel: watch.cancel, dir: session.dir };
    const ready = watch.ready.then(() => dragLog('watching', { roots: dropRoots(), ignore: cache.rootDir }));
    void watch.promise
      .then(async (loc) => {
        dragLog('watch result', loc ?? 'not found');
        // The watch is over, so this drag is no longer the one dragDropCancel
        // would end. ⚠ Only if it still IS this drag: a newer drag started
        // meanwhile owns `dragDrop` now, and clearing it (as the end of a fill
        // did) left that one's in-app drop unable to cancel its watcher.
        const cancelled = dragDrop?.dir !== session.dir;
        if (!cancelled) dragDrop = null;
        await fs.promises.rm(session.dir, { recursive: true, force: true }).catch(() => undefined);
        if (!loc) {
          // Nothing landed anywhere we can see: either the drag was let go over
          // this window (an internal move — normal, and dragDropCancel already
          // ran) or it went into an application, which never writes a file.
          // Saying so is the honest end; pretending it worked is not.
          // Not when the files are ready by now, or on their way, or could not
          // be had: the window has said so. Stopped, or too large to be kept
          // ready, it has not.
          const res = prepared();
          if (!cancelled && res && !res.ready && (res.error === CANCELLED || res.error === 'too_large')) mainWindow?.webContents.send('drag:progress', { done: 0, total: items.length, finished: true, error: 'drop_not_found' });
          return;
        }
        // Its own Stop, whatever other drop is being filled in (dragfill.ts
        // DragFills), and its reports to the window at most four a second.
        const whole = prepared();
        stopPreparing();
        const fill = dragFills.begin();
        fill.report({ done: 0, total: items.length, name: loc.name, dropped: loc.dir });
        dragLog('filling in', { dir: loc.dir, items: items.length, fill: fill.id });
        const res = await fulfilDrop(
          cache,
          loc.dir,
          items,
          {
            ...dragContext(acc),
            // A failure is said below, with the folder it was dropped in.
            onProgress: (pr) => {
              if (!pr.error) fill.report({ ...pr, dropped: loc.dir });
            },
          },
          fill.signal,
          whole?.ready ? whole : undefined,
        ).finally(() => fill.end());
        // Stopped by the person: the explorer has already said so (DragFills.stop).
        if (!res.ok && res.error === CANCELLED) {
          dragLog('fill stopped', { dir: loc.dir, fill: fill.id, written: res.written });
          return;
        }
        dragLog('fill result', res.ok ? { ok: true, written: res.written } : { ok: false, error: res.error });
        if (!res.ok) {
          // ⚠⚠ NOT dialog.showErrorBox. This runs long after the gesture, on
          // the main process, and showErrorBox is MODAL: the box freezes the
          // whole app until somebody clicks it — which is what a user gets for
          // having dragged a folder (measured 2026-08-29, the maintainer, translated from
          // Turkish: "the filex you opened is throwing an error"). The failure is
          // reported where the user is looking (the explorer's toast) and, if the
          // window is not in front, as an OS notification they can ignore.
          const body = syncText('dragFailedBody', { dir: loc.dir, err: bilingual('drag', DRAG_ERROR_WORDS, res.error ?? 'failed', spoken()) });
          mainWindow?.webContents.send('drag:progress', {
            done: 0,
            total: items.length,
            dropped: loc.dir,
            finished: true,
            error: body,
          });
          if (Notification.isSupported() && !mainWindow?.isFocused()) {
            new Notification({ title: syncText('dragFailedTitle'), body }).show();
          }
        }
      })
      .catch((e) => {
        dragLog('fill threw', String((e as Error)?.stack ?? e));
        if (dragDrop?.dir === session.dir) dragDrop = null;
      });

    return {
      paths: session.paths,
      ready,
      discard: () => {
        if (dragDrop?.dir === session.dir) dragDropCancel();
      },
    };
  };

  // The drag ended inside our own window (an internal move): stop watching the
  // drives and take the stand-ins away. Without this the watcher would sit
  // there for its whole timeout after every in-app drag.
  ipcMain.handle('drag:cancel', () => {
    dragDropCancel();
    if (dragGesture) dragGesture.released = true;
    stopPreparing();
    return true;
  });

  // The explorer's Stop on a drop being filled in: the file in flight is
  // dropped, what had arrived stays, the rest is not fetched. It names no
  // drop, and takes no argument from the page: it stops the one the explorer's
  // line is about (dragfill.ts DragFills.stop).
  ipcMain.handle('drag:stop', () => {
    const stopped = dragFills.stop();
    dragLog('stop pressed', stopped ?? 'no drop is being filled in');
    return stopped !== null || stopPreparing(CANCELLED);
  });

  // ── selective sync — the explorer's "keep on this computer" menu ──

  ipcMain.handle('sync:kept', (_e, accountId: string) =>
    accountPairs(String(accountId)).map((p) => ({ remote: p.remote, local: p.local })));

  ipcMain.handle('sync:keep', async (_e, accountId: string, remotePath: string, isFile?: boolean) => {
    const acc = state.accounts.find((a) => a.id === accountId);
    if (!acc) throw new Error('unknown account');
    const remote = normRemote(remotePath);
    if (!remote.includes('://')) throw new Error(`not a server folder: ${remote}`);
    // Refused here as well as in the engine, and BEFORE any mkdir: the wire
    // path comes from the server's listing, and a rejected keep should not
    // leave a directory behind for a folder it never paired.
    if (remote.split('/').includes('..')) throw new Error(`not a server folder: ${remote}`);
    const pairs = accountPairs(acc.id);
    // Covered already — by itself or an ancestor pair — is a no-op, not an error.
    if (pairs.some((p) => p.remote === remote || remoteInside(remote, p.remote))) return publicState();
    const root = await ensureSyncRoot(acc);
    if (!root) return publicState(); // the root prompt was cancelled — so is the keep
    // Keeping a parent absorbs kept children: their mirrors already sit at
    // exactly the paths the parent pair walks (same root, same mapping), so
    // dropping the child pairs first avoids the engine's overlap refusal and
    // loses nothing. An account's own folder kept by itself sits under its
    // owner's name (`Ada`, not its uid): the parent's first pass gives the
    // folder that name again and takes the folder over (internal/homename,
    // the engine's own rule for "a kept folder taken in by its parent"), so
    // it is compared, not downloaded again. A hand-made pair with a custom
    // local path is the one case that re-downloads — visible in the sync
    // panel, and acceptable.
    const children = pairs.filter((p) => remoteInside(p.remote, remote));
    const mirror = localMirrorPath(root, remote);
    const may = await maySync(mirror, isFile === true);
    if (!may) return publicState();
    for (const child of children) {
      await removePair(child.id);
    }
    // The leaf is the engine's to choose (`filex sync keep-name`, one rule in
    // Go): an own folder gets its owner's name, or the folder an earlier
    // pairing of it left there.
    const local = isFile || children.length ? mirror : await keepMirror(mirror, remote, acc);
    // The lookup can wait on the network. A move, sign-out or another Keep
    // in the meantime must not recreate an old root or a second mirror.
    if (!isFile && !children.length) {
      const now = accountPairs(acc.id);
      // Kept meanwhile, by itself or a parent: what was asked is done.
      if (now.some((p) => p.remote === remote || remoteInside(remote, p.remote))) return publicState();
      if (!state.accounts.includes(acc) || acc.syncRoot !== root || rootMoves.has(acc.id) ||
        now.some((p) => remoteInside(p.remote, remote))) {
        // Said, not swallowed: the explorer shows it as the Keep's failure,
        // and nothing was made on the disk.
        throw new Error(syncText('keepRaced'));
      }
    }
    // A folder mirror IS a folder; a file mirror needs only its parents. A
    // folder already at the chosen name is the one the engine said to take
    // over: the pair's first pass compares it.
    await fs.promises.mkdir(isFile ? path.dirname(local) : local, { recursive: true });
    try {
      await addPair(local, remote, acc.id, isFile === true, effectiveLocale(), may === 'said');
    } finally {
      await refreshPairs(); // reconcile even on failure — the children are already gone
    }
    return publicState();
  });

  ipcMain.handle('sync:unkeep', async (_e, accountId: string, remotePath: string) => {
    const remote = normRemote(remotePath);
    const pair = accountPairs(String(accountId)).find((p) => p.remote === remote);
    if (!pair) return publicState(); // already gone — the menu was stale
    const name = remote.endsWith('://')
      ? remote.slice(0, -'://'.length)
      : remote.slice(remote.lastIndexOf('/') + 1);
    // ⚠ Which button is the default depends on WHOSE folder it is. A mirror
    // this app created under the account's root is the app's to bin. A pair
    // made by hand in Settings points at a folder the user already had —
    // their Documents, a photo library — and "Move to Trash" pre-selected
    // there is one Enter away from binning it. Say the path out loud, and
    // default to leaving anything we did not create.
    const acc = state.accounts.find((a) => a.id === accountId);
    const ours = !!acc?.syncRoot && isInsideDir(acc.syncRoot, pair.local);
    const response = await askChoice({
      type: 'question',
      title: syncText('unkeepTitle'),
      message: syncText('unkeepMessage', { name }),
      detail: `${syncText('unkeepDetail')}\n\n${pair.local}`,
      buttons: [syncText('unkeepTrash'), syncText('unkeepLeave'), syncText('cancel')],
      defaultId: ours ? 0 : 1,
      cancelId: 2,
      noLink: true,
    });
    if (response === 2) return publicState();
    // ⚠ The same way out as "Stop syncing": a pass of this folder under way
    // is stopped BEFORE the pair goes — and before its folder may go to the
    // Trash below, which that pass would otherwise be walking.
    await removeSyncedFolder(pair.id);
    if (response === 0) {
      // To the OS trash, not deletion — same restore story every user knows.
      try {
        await shell.trashItem(pair.local);
        // The mirror's empty ancestor skeleton (mkdir'ed at keep time) goes
        // too — bare folders left behind read as "it deleted my files but
        // kept the folders". Only under the account's own root: `ours` is
        // the same judgement the dialog default was based on.
        if (ours && acc?.syncRoot) {
          await pruneEmptyDirsUpTo(path.dirname(pair.local), acc.syncRoot);
        }
      } catch (e) {
        // Same rule as the nested-root refusal above: a modal box here freezes
        // the reply the settings panel is waiting on.
        await tellUser(
          'error',
          syncText('unkeepTitle'),
          syncText('trashFailed', { err: String((e as Error)?.message ?? e) }),
        );
      }
    }
    return publicState();
  });

  ipcMain.handle('sync:reveal', async (_e, accountId: string, remotePath: string) => {
    const remote = normRemote(remotePath);
    const pairs = accountPairs(String(accountId));
    const exact = pairs.find((p) => p.remote === remote);
    let local = exact?.local ?? null;
    if (!local) {
      // Kept via a parent: the mirror sits at the parent's local path plus
      // the remainder of the wire path, mapped exactly like localMirrorPath.
      const anc = pairs.find((p) => remoteInside(remote, p.remote));
      if (anc) {
        const rest = anc.remote.endsWith('://')
          ? remote.slice(anc.remote.length)
          : remote.slice(anc.remote.length + 1);
        local = path.join(anc.local, ...safeSegments(rest));
      }
    }
    // A file mirror is revealed beside its neighbours — openPath would
    // LAUNCH it instead.
    if (local) {
      const st = await fs.promises.stat(local).catch(() => null);
      if (st?.isFile()) {
        shell.showItemInFolder(local);
        return publicState();
      }
    }
    // A folder kept a moment ago — or one inside a parent whose first run has
    // not reached it yet — has no directory on disk, and openPath on a missing
    // path fails silently. Climb to the nearest ancestor that does exist so
    // the menu entry always opens SOMETHING the user can see, rather than
    // looking broken.
    while (local && !fs.existsSync(local)) {
      const up = path.dirname(local);
      local = up === local ? null : up;
    }
    if (local) await shell.openPath(local);
    return publicState();
  });

  // Settings: view or change the account's mirror root. Kept folders MOVE
  // with it — each pair is removed, its mirror renamed under the new root,
  // and the pair re-added there. The re-added pair's first run walks two
  // identical trees, so it settles without transferring a byte; the removed
  // baseline only costs that one settling pass.
  ipcMain.handle('sync:setRoot', async (_e, accountId: string) => {
    const acc = state.accounts.find((a) => a.id === accountId);
    if (!acc) throw new Error('unknown account');
    // ⚠ One move at a time. A move to another drive copies for hours, and a
    // second press of "Change…" meanwhile started a second move of the same
    // mirrors.
    if (rootMoves.has(acc.id)) return publicState();
    const picked = await pickSyncFolder({
      title: syncText('rootTitle'),
      buttonLabel: syncText('rootButton'),
      defaultPath: await syncRootStart(acc),
    });
    if (!picked || picked.dir === acc.syncRoot) return publicState();
    const { dir: newRoot, notFilex } = picked;
    const oldRoot = acc.syncRoot ?? null;
    // ⚠ One root inside the other cannot be moved: renaming a folder into its
    // own child fails, and the sweep afterwards would be walking the tree it
    // just filled. Say so instead of half-moving.
    if (oldRoot && (isInsideDir(oldRoot, newRoot) || isInsideDir(newRoot, oldRoot))) {
      // ⚠⚠ tellUser, NOT dialog.showErrorBox — the rule this file already
      // states 200 lines up and this call site broke. showErrorBox is
      // SYNCHRONOUS and modal on the main process: it blocks the IPC reply the
      // renderer is awaiting until a human clicks OK. Measured 2026-09-12 — the
      // keep suite drives exactly this refusal, and the run stopped dead with an
      // "Error" window on the operator's desktop that nothing could dismiss.
      // tellUser logs, honours the FILEX_NO_BROWSER hook the rest of this file
      // uses, and does not freeze anything.
      await tellUser('error', syncText('rootTitle'), syncText('rootNested'));
      forgetUnusedFolders();
      return publicState();
    }
    if (oldRoot) {
      // The watcher stops FIRST. It holds the pair list in memory for the
      // round it is in, and a mirror renamed under it mid-run reads as a
      // mass local delete — which, now that baselines survive migration,
      // would become a mass REMOTE delete. refreshPairs() restarts it.
      //
      // ⚠ And it stays stopped until the move ends: rootMoves keeps every
      // other refreshPairs() — a hold, a folder added, a crashed engine's
      // restart — from starting it in the middle (WatchGate.moving).
      rootMoves.add(acc.id);
      for (const w of BrowserWindow.getAllWindows()) w.webContents.send('sync:changed');
      supervisor?.stop(acc.id);
      try {
        // Only mirrors under the old root move; a hand-picked pair living
        // elsewhere was placed there on purpose and stays put.
        const mine = accountPairs(acc.id).filter((p) => isInsideDir(oldRoot, p.local) && p.local !== oldRoot);
        // Remember which top-level dirs (the storage names) we emptied, so the
        // sweep below touches only those — the root may be a folder the user
        // already had things in, and their empty folders are not ours to bin.
        const touched = new Set<string>();
        for (const p of mine) {
          const rel = path.relative(oldRoot, p.local);
          touched.add(rel.split(path.sep)[0]!);
          const dest = path.join(newRoot, rel);
          // `arrived` says the content is COMPLETE at dest: the rename went
          // through, or the cross-device copy finished (whatever the rm of the
          // source did afterwards). A rollback flips it back. It decides which
          // side the pair follows if something fails halfway — see the catch.
          let arrived = false;
          try {
            await fs.promises.mkdir(path.dirname(dest), { recursive: true });
            // ⚠ A move to another DRIVE is the usual reason to change the
            // root at all, and rename cannot cross devices (EXDEV). Copy and
            // remove instead — slower, but it is what the user asked for.
            const relocate = async (from: string, to: string) => {
              try {
                await fs.promises.rename(from, to);
                arrived = to === dest;
                return;
              } catch (e) {
                if ((e as NodeJS.ErrnoException)?.code !== 'EXDEV') throw e;
              }
              // ⚠ preserveTimestamps is not optional: the engine detects
              // change by (size, mtime), so a copy stamped "now" reads as every
              // file edited here and re-uploads the whole tree — the history
              // `sync move` keeps below would be worth nothing across drives.
              await fs.promises.cp(from, to, {
                recursive: true,
                force: true,
                errorOnExist: false,
                preserveTimestamps: true,
              });
              arrived = to === dest;
              await fs.promises.rm(from, { recursive: true, force: true });
            };
            await relocate(p.local, dest);
            try {
              // `sync move` keeps the pair's BASELINE, so the next run is an
              // ordinary incremental pass. The old remove + re-add threw it
              // away, and the first-run merge that followed conflicted every
              // file this machine had ever uploaded.
              await movePair(p.id, dest, effectiveLocale(), notFilex);
            } catch (e) {
              await relocate(dest, p.local); // pointer unmoved — put the folder back
              throw e;
            }
            await pruneEmptyDirsUpTo(path.dirname(p.local), oldRoot);
          } catch (e) {
            // Whatever failed, make the POINTER agree with where the content
            // is COMPLETE: with `sync move` the pair was never removed, but a
            // pair aimed at a partial tree plus a SURVIVING baseline reads as
            // a mass local delete on the next round — and becomes a mass
            // remote one. Two half-states exist: the copy finished and only
            // the rm of the old tree failed partway (dest complete, old path
            // a partial leftover → follow dest, even though the old path still
            // exists), or the copy itself failed (old path intact, dest is our
            // partial litter → leave the pair alone and discard the litter).
            if (arrived && fs.existsSync(dest)) {
              try {
                await movePair(p.id, dest, effectiveLocale(), notFilex);
              } catch {
                // The pointer cannot be made to agree with the content. An
                // unpaired folder syncs nothing — and deletes nothing; a pair
                // left on the partial side would. The dialog says the move
                // failed; the user re-keeps the folder from the explorer.
                await removePair(p.id).catch(() => {});
              }
            } else if (!arrived && fs.existsSync(dest) && fs.existsSync(p.local)) {
              await fs.promises.rm(dest, { recursive: true, force: true }).catch(() => {});
            }
            await tellUser(
              'error',
              syncText('rootTitle'),
              syncText('moveFailed', { name: p.remote, err: String((e as Error)?.message ?? e) }),
            );
          }
        }
        // Sweep what the mirrors left behind — litter-aware rmdir only, and
        // ONLY the storage dirs we just emptied. The old root itself stays: the
        // user chose that folder, and it may be one they already had.
        for (const entry of touched) {
          await removeIfEffectivelyEmpty(path.join(oldRoot, entry)).catch(() => false);
        }
      } finally {
        rootMoves.delete(acc.id);
      }
    }
    acc.syncRoot = newRoot;
    saveState(state);
    await refreshPairs();
    forgetUnusedFolders();
    return publicState();
  });

  // Live sync state for the explorer's badges and its bottom progress strip.
  // The pair id from the supervisor is resolved to its remote here, so the
  // component never learns about pair ids at all.
  ipcMain.handle('sync:status', (_e, accountId: string) => {
    const st = supervisor?.statuses().find((s) => s.accountId === accountId);
    if (!st) return { running: false, lastError: null, active: null, live: null };
    const remote = st.active
      ? (knownPairs.find((p) => p.id === st.active?.pairId)?.remote ?? null)
      : null;
    return {
      running: st.running,
      // The explorer's contract has one error per account: the account's own,
      // else any pair's (each pair's card shows its own — see syncstatus.ts).
      lastError: st.lastError ?? Object.values(st.pairs).find((h) => h.error)?.error ?? null,
      live: st.live,
      active: st.active && remote
        ? { remote, phase: st.active.phase, done: st.active.done, total: st.active.total }
        : null,
    };
  });

  // "Open with filex" — what Settings shows, and the one button that can move
  // the OS's own default.
  ipcMain.handle('openwith:state', () => openWithPublicState());
  ipcMain.handle('openwith:setDefault', () => makeFilexTheDefault());
  // Settings: ask the servers again now, and forget the remembered choices.
  ipcMain.handle('openwith:other', (_e, on: boolean) => {
    if (state.otherProgram) {
      state.otherProgram = { ...state.otherProgram, on: on === true };
      saveState(state);
    }
    return openWithPublicState();
  });
  ipcMain.handle('openwith:pickOther', async (e) => {
    const parent = BrowserWindow.fromWebContents(e.sender);
    const program = await pickOtherProgram(parent);
    if (program) {
      const me = { platform: process.platform, exe: process.execPath, desktopEntry: LINUX_DESKTOP_ENTRY };
      if (openWithProgram(program, '', me)) {
        state.otherProgram = { program, on: true };
        saveState(state);
      } else {
        await askChoice({ type: 'info', message: openText('otherSelfMessage'), buttons: [openText('ok')] }, { hook: 'FILEX_TEST_DRIVE_CHOICE', parent });
      }
    }
    return openWithPublicState();
  });
  ipcMain.handle('openwith:refresh', async () => {
    await refreshAppKinds({ maxAgeMs: 0 });
    return openWithPublicState();
  });
  ipcMain.handle('openwith:forgetChoices', () => {
    appKinds.choices = {};
    saveAppKinds();
    return openWithPublicState();
  });

  // "Send to filex" (src/send.ts). Only the main window's page asks: what a
  // batch holds came from the system's menu, and these hand it over by id.
  const fromMain = (e: Electron.IpcMainInvokeEvent) => {
    if (e.sender !== mainWindow?.webContents) throw new Error('not available');
  };
  ipcMain.handle('send:pending', (e) => {
    fromMain(e);
    return pendingSend();
  });
  ipcMain.handle('send:take', (e, id: string, encrypted: unknown) => {
    fromMain(e);
    return takeSend(String(id), encrypted === true);
  });
  // Dropped into the explorer, or picked with its Upload button.
  ipcMain.handle('upload:allowed', async (e, paths: unknown) => {
    fromMain(e);
    const dropped = Array.isArray(paths) ? paths.filter((p): p is string => typeof p === 'string' && path.isAbsolute(p)) : [];
    if (!dropped.length) return true;
    const { items } = await describeSend(dropped);
    return mayBeReadable((await planSend(items)).files.map((f) => f.path));
  });
  ipcMain.handle('send:files', (e, id: string, from: number) => {
    fromMain(e);
    return fillSendInput(e.sender, String(id), Math.max(0, Math.trunc(Number(from) || 0)));
  });
  ipcMain.handle('send:end', (e, id: string) => {
    fromMain(e);
    endSend(String(id));
  });
  ipcMain.handle('send:menu', () => sendMenuState());
  ipcMain.handle('send:setMenu', async (_e, on: boolean) => {
    if (sendMenuRoute() === 'linux') {
      state.sendMenuOff = on !== true;
      saveState(state);
      await registerLinuxSendMenu();
    } else await setMacSendMenu(on === true);
    return sendMenuState();
  });

  // #184 — an "Open with filex" window's page (preload-editor `filexOutside`).
  // Each message acts on the session of the window that sent it; from any
  // other window it is ignored.
  ipcMain.on('outside:hello', (e, version: unknown) => {
    const live = liveForSender(e.sender);
    if (!live) return;
    live.page = { speaks: Number(version) >= 1, edited: false };
    if (live.outside) sendOutside(live);
  });
  ipcMain.on('outside:state', (e, st: { edited?: unknown } | null) => {
    const live = liveForSender(e.sender);
    if (live) live.page.edited = st?.edited === true;
  });
  ipcMain.on('outside:answer', (e, a: { seq?: unknown; choice?: unknown } | null) => {
    const live = liveForSender(e.sender);
    if (!live) return;
    const seq = Number(a?.seq);
    const choice = String(a?.choice ?? '');
    void queueOutside(live, () => applyOutsideAnswer(live, seq, choice));
  });

  // Test-only: feed a deep link straight in. Guarded by the same env flag that
  // suppresses the browser, so it cannot be reached in a normal run.
  ipcMain.handle('test:deepLink', async (_e, url: string) => {
    if (process.env.FILEX_NO_BROWSER !== '1') throw new Error('not available');
    await handleDeepLink(url);
    return publicState();
  });

  // Test-only: the same entry point the OS uses, without the OS. Lets a run
  // measure the document round trip without needing a registered file type on
  // the machine it runs on.
  ipcMain.handle('test:openWith', async (_e, paths: string[]) => {
    if (process.env.FILEX_NO_BROWSER !== '1') throw new Error('not available');
    await openDocuments(paths);
    return openWithPublicState();
  });

}

// ─────────────────────────── lifecycle ───────────────────────────

// One instance only: a second launch (or a deep link opening the app) must feed
// the running process, not start a rival one holding the same account store.
if (!app.requestSingleInstanceLock()) {
  app.exit(0);
} else {
  app.on('second-instance', (_e, argv, cwd) => {
    // ⚠ A second launch carries EITHER a sign-in deep link OR documents to
    // open, and until "Open with filex" existed the else-branch here was
    // "someone ran the app again, show them the window". Double-clicking a
    // .docx while filex was already running would have done exactly that:
    // raise the file manager and forget the document.
    const { deepLinks, files } = classifyArgv(argv, { defaultApp: process.defaultApp });
    for (const link of deepLinks) void handleDeepLink(link);
    // "Send to filex": the files on this line are to be sent, not opened.
    const sends = sendPathsFrom(argv, { defaultApp: process.defaultApp, cwd });
    if (sends?.length) queueSend(sends, mayBeCut(argv));
    else if (sends) route();
    else if (files.length) queueOpenWith(files);
    else if (!deepLinks.length) route();
  });
  app.on('open-url', (e, url) => {
    e.preventDefault();
    void handleDeepLink(url);
  });
  // macOS hands documents over here, not in argv — and on a COLD start it fires
  // BEFORE `ready`, which is why queueOpenWith holds them until armOpenWith().
  // Without the queue the very first double-click after an install is the one
  // that silently does nothing.
  app.on('open-file', (e, filePath) => {
    e.preventDefault();
    queueOpenWith([filePath]);
  });

  // ⚠⚠ A file manager must not die of a background error. Electron's default
  // for an uncaught exception in the main process is a raw JavaScript error
  // box — modal, in the user's face, with a stack trace in it — and the app
  // sits frozen behind it. The maintainer got exactly that (2026-08-29) because a
  // response header made a transfer throw from inside an event handler, where
  // no try/catch could reach it. Anything that escapes is logged and shown as
  // an ordinary notification; the app keeps running, and the trail says what
  // happened.
  process.on('uncaughtException', (err) => {
    log('error', 'uncaught exception in the main process', String(err?.stack ?? err));
    try {
      if (Notification.isSupported()) {
        new Notification({
          title: syncText('unexpectedTitle'),
          body: String(err?.message ?? err).slice(0, 300),
        }).show();
      }
    } catch {
      /* the notification is a courtesy; never let it throw here */
    }
  });
  process.on('unhandledRejection', (reason) => {
    log('error', 'unhandled rejection in the main process', String(reason));
  });

  app.whenReady().then(() => {
    // No application menu. It is a file manager window, not an editor: the
    // default Edit/View/Window scaffolding only offers devtools and reload.
    Menu.setApplicationMenu(null);
    watchDownloads();
    // What the servers opened when the app last ran, and what the OS was told
    // (app-kinds.ts): read first, so the AppImage's entry below keeps those
    // kinds and a double-click at a cold start is answered before any server.
    appKindsStore = new AppKindsStore(path.join(app.getPath('userData'), 'openwith-apps.json'));
    appKinds = appKindsStore.load();

    if (process.env.FILEX_NO_BROWSER === '1') {
      // ⚠⚠ A test run registers NOTHING with the operating system. The scheme
      // lives in the user's registry (HKCU\Software\Classes\filex on
      // Windows), and a suite run from a checkout used to point it at
      // `electron.exe <checkout>` — so the next browser sign-in of the app the
      // person actually uses opened a dev build instead, until that app
      // happened to restart and re-register itself. The suites sign in through
      // the manual-code path (harness.mjs signIn) and never need the link.
    } else if (process.defaultApp) {
      // Dev runs are `electron .`, so the scheme has to point at the binary
      // plus the project path or Windows hands the link to a bare electron.
      if (process.argv.length >= 2) {
        app.setAsDefaultProtocolClient(DEEP_LINK_SCHEME, process.execPath, [path.resolve(process.argv[1])]);
      }
    } else if (CURRENT_CHANNEL === 'msstore') {
      // Declared in the package manifest (build/appx-extensions.xml). A
      // runtime registration from inside the package "will return true for all
      // calls but the registry key it sets won't be accessible by other
      // applications" (Electron's own documentation) — a success that did
      // nothing, so it is not made.
    } else if (linuxSandbox(CURRENT_CHANNEL)) {
      // Declared by the desktop entry the store installs (electron-builder.yml
      // `linux.mimeTypes` → `MimeType=…x-scheme-handler/filex;`), which the
      // host indexes like any other. A registration from inside the sandbox
      // cannot change the host's default (src/channel.ts → linuxSandbox).
    } else if (process.platform === 'linux' && process.env.APPIMAGE) {
      // A bare AppImage has no desktop entry on the system for the link to
      // name; it writes its own (src/channel.ts → appImageDesktopEntry).
      registerAppImage(process.env.APPIMAGE, appKinds.registered?.route === 'linux-appimage' ? appKinds.registered.types : []);
    } else {
      app.setAsDefaultProtocolClient(DEEP_LINK_SCHEME);
    }

    registerAppProtocol();
    installCertificateCheck();
    installPermissions();
    state = loadState();
    if (folderAccess) {
      // Before any engine starts: it reaches what this process has open.
      const refused = folderAccess.openAll(state.folderBookmarks ?? {});
      engineOpensFolders(() => Object.values(state.folderBookmarks ?? {}));
      if (refused.length) log('sync', 'the system no longer opens a picked folder', { refused });
    }
    {
      // Said once, at start: the sign-in window explains it to the user, and
      // this is what a bug report carries (src/keychain.ts).
      const k = keychain();
      if (k !== 'ok') log('keychain', 'no usable OS keychain - accounts are neither read nor stored', { state: k });
      // In the snap, whether the keyring plug is connected decides the advice
      // (src/keychain.ts → keychainAdvice); snapd is asked only when there is
      // advice to give.
      if (k !== 'ok' && CURRENT_CHANNEL === 'snap') {
        keyringPlugAsked = snapPlugState('password-manager-service').then((plug) => {
          keyringPlug = plug;
          log('keychain', 'snapctl is-connected password-manager-service', { plug });
        });
      }
    }
    wireWebRequest();
    // The supervisor keeps a `filex sync run --watch` alive per account. It is
    // started here, not when the Sync folders window opens: syncing that only
    // happens while a panel is on screen is not syncing.
    sleepGuard = new SleepGuard(powerSaveBlocker, (msg) => log('power', msg));
    supervisor = new SyncSupervisor({
      onChange: () => {
        keepAwake();
        paintTrayTip();
        for (const w of BrowserWindow.getAllWindows()) w.webContents.send('sync:changed');
      },
      onSignedOut: (accountId) => markSignedOut(accountId, 'the sync engine was refused (HTTP 401)'),
      // A run held items: re-read the pair list (it carries the count the
      // notice shows) unless it already says exactly this.
      onHold: (_accountId, pairId, count) => {
        const known = knownPairs.find((p) => p.id === pairId);
        if (known && heldItems(known) === count && known.hold_new === true) return;
        void refreshPairs();
      },
      watchPrefs: () => currentWatchPrefs(),
      // An engine that stopped on its own is started again from here, after
      // the supervisor's backoff (sync-policy.ts restartDelay).
      restart: () => refreshPairs().catch((e) => log('sync', 'restart failed', String(e))),
    });
    // Local copies for dragging files out. Under userData rather than the OS
    // temp dir: the point of keeping them is that the SECOND drag of the same
    // file is instant, and a folder the OS may empty at any moment cannot
    // promise that. Entries older than a week are swept here.
    // ⚠ Explorer reads these copies on the drop, so they sit where Explorer
    // sees the same path — not in userData on the Store build (src/channel.ts).
    dragCache = new DragOutCache(path.join(explorerVisibleRoot(CURRENT_CHANNEL, app.getPath('userData'), app.getPath('home')), 'drag-cache'));
    void dragCache.sweep(state.accounts.map((a) => a.id));
    // "Open with filex" session records. Under userData for the same reason the
    // drag cache is: a folder the OS may empty at any moment is not a place to
    // keep the only note of where an unfinished edit has to go home to.
    sessionStore = new SessionStore(path.join(app.getPath('userData'), 'openwith'));
    loadPackLanguages();
    startDrives();
    // ⚠ A drive's process gets through a sleep and a change of network by
    // itself. This is for one that did not, and for one that never came up.
    powerMonitor.on('resume', () => drives?.wake());
    let online = net.isOnline();
    setInterval(() => {
      const now = net.isOnline();
      if (now && !online) drives?.wake();
      online = now;
    }, 10_000).unref?.();
    setInterval(() => void checkDriveSignIns(), 5 * 60_000).unref?.();
    // The computer is shutting down (macOS, Linux): not held up by a question.
    powerMonitor.on('shutdown', () => {
      void drives?.closeAll({ force: true });
      drives = null;
    });
    wireIpc();
    buildTray();
    // The bell, read by a process that can put something on screen. Started
    // with the app rather than with the window: the point is to reach somebody
    // who is NOT looking at filex.
    startNotifier();
    // The app's language is the account's (#191): read it from the server.
    void syncAccountLocale();
    // What the servers' apps open, and the OS told it (app-kinds.ts) - again
    // every half hour, for an app installed or removed on a server meanwhile.
    void refreshAppKinds({ maxAgeMs: 0 });
    assertSendMenu();
    setInterval(() => void refreshAppKinds({ maxAgeMs: APP_KINDS_REFRESH_MS }), APP_KINDS_REFRESH_MS).unref?.();
    // Whether this build can swap itself decides WHICH updater to wire, so it
    // runs first.
    void detectManualUpdates().then(wireAutoUpdate);
    // The login item is NOT re-asserted here. It used to be, whenever the
    // preference was on — which brought back a client the user had disabled
    // in Task Manager (setLoginItemSettings also clears that flag). Now the
    // preference follows the OS; see reconcileLoginItem(). The cost: after an
    // install that MOVED (per-machine → per-user), the old entry points
    // elsewhere, the switch reads off, and one click in Settings writes the
    // new one.
    // Before the preference is compared with the OS: an autostart entry
    // still under the pre-rename name would read as "no login item" and
    // switch the preference off (see migrateLegacyLinuxNames).
    migrateLegacyLinuxNames();
    reconcileLoginItem();
    // A launch the user did not initiate stays in the tray. Opening a window at
    // sign-in — on top of whatever else the desktop is still restoring — is the
    // behaviour that makes people turn the setting off again.
    // Windows/Linux deliver BOTH the launch deep link and the documents to open
    // as argv entries.
    const launch = classifyArgv(process.argv, { defaultApp: process.defaultApp });
    const sends = sendPathsFrom(process.argv, { defaultApp: process.defaultApp });
    // Files to send are not files to open. (No path at all: an ordinary start.)
    if (sends) launch.files = [];
    // ⚠ A launch that came from double-clicking a document must not also throw
    // the file manager at the user: they asked for one window, and it is the
    // editor. Measured against the old unconditional route(): opening a .docx
    // put the explorer in front of it every time.
    // ⚠ `openWithQueue` is checked too, not just argv: on macOS the documents
    // arrived as `open-file` events that fired before this callback ran.
    if (
      !launch.files.length &&
      !openWithQueue.length &&
      !sends?.length &&
      !process.argv.includes(HIDDEN_FLAG) &&
      !process.argv.includes(UPDATED_FLAG)
    ) {
      route();
    }

    for (const link of launch.deepLinks) void handleDeepLink(link);

    // ⚠ Documents are released only AFTER the pairs are loaded. Whether a file
    // has a synced twin is the first question openDocuments asks, and
    // `knownPairs` is empty until refreshPairs() returns — so a cold start on a
    // document inside a synced folder would have taken the copy-and-write-back
    // route for a file that needed neither.
    void refreshPairs().finally(() => {
      // The stored window as the engine reads it (B17); restarts the
      // watchers only when it had to change it.
      void checkStoredWindow();
      queueOpenWith(launch.files);
      if (sends?.length) queueSend(sends, mayBeCut(process.argv));
      armOpenWith();
      // What a previous run left on the server: copies to remove, and edits
      // that never made it home.
      void sweepOpenWith();
    });

    app.on('activate', () => route());
  });

  app.on('before-quit', (e) => {
    if (drives?.up()) {
      // Their processes upload what was written and take the drives off; the
      // app ends when they have, or stays when the person says so.
      e.preventDefault();
      quitting = false;
      if (quitWaits) return;
      quitWaits = true;
      void leaveDrives({ ask: true }).then((left) => {
        quitWaits = false;
        if (left) app.quit();
      });
      return;
    }
    quitting = true;
    // Kill the watchers explicitly. Orphaned CLI processes would keep syncing
    // after the app is gone, which is both surprising and impossible to stop
    // from the UI that no longer exists.
    supervisor?.stopAll();
    folderAccess?.closeAll();
    sleepGuard?.release();
  });

  app.on('window-all-closed', () => {
    // Deliberately does NOT quit while background mode is on — that is the
    // whole point of the tray.
    if (!state.runInBackground && process.platform !== 'darwin') app.quit();
  });
}
