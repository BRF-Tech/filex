/**
 * ExplorerConfig — props passed to the FileExplorer component.
 *
 * Two equivalent ways to wire it up:
 *
 *   1. New clean API (preferred — RESTful, server-agnostic):
 *      { apiBase: 'https://files.example.com', auth: { kind: 'bearer', token } }
 *      → URLs like `${apiBase}/api/files/manager`, `${apiBase}/api/files/upload/begin`.
 *
 *   2. Legacy API (Vuefinder-compat — for embedders that mounted the
 *      old `@brftech/file-explorer` package against their own routes):
 *      { endpoint: '/api/files/manager', uploadBegin: '/api/files/upload/begin', … }
 *      → caller fully controls every URL.
 *
 * If both `apiBase` AND any explicit `endpoint`/`uploadBegin`/etc. are
 * present, the explicit field wins (lets you override one route while
 * keeping the auto-derived rest).
 */

import type { UiProfile } from '../lib/uiProfile';
import type { GlobalSearchHit, GlobalSearchScope } from '../composables/useFileApi';
import type { AccountAction, AccountPerson } from '../lib/accountMenu';
import type { DownloadFileHook } from '../lib/hostDownload';
import type { ShareFileHook } from '../lib/hostShare';
import type { StartUploadHook } from '../lib/hostUpload';
import type { OfflineDone, OfflineListing, OfflineOp, OfflineOpened, OfflinePending } from '../lib/offlineListing';

export type { UiProfile };

/**
 * Auth strategy. Discriminated union so request building is type-safe.
 *
 * - `bearer`  — `Authorization: Bearer <token>`. Token may be a string
 *               OR a sync/async function (auto-refresh).
 * - `csrf`    — `X-CSRF-TOKEN` + `credentials: include` (Laravel/Filament).
 * - `basic`   — `Authorization: Basic <base64(user:pass)>`.
 * - `none`    — no auth (development / public sandbox).
 */
export type AuthConfig =
  | { kind: 'bearer'; token: string | (() => string | Promise<string>) }
  | { kind: 'csrf'; csrf: string }
  | { kind: 'basic'; user: string; pass: string }
  | { kind: 'none' }
  /**
   * Legacy `type` field (back-compat with @brftech/file-explorer 0.1.0).
   * Internally normalized to the `kind`-tagged shape.
   */
  | { type: 'bearer'; token: string }
  | { type: 'csrf'; csrf: string };

export type ThemeMode = 'light' | 'dark' | 'auto';
/**
 * A language code. `tr` and `en` are the two this package ships a catalogue
 * for; ANY other tag may arrive too — a language pack (an app whose manifest
 * carries `ui_locales`) adds languages at run time, see `lib/uiLocales`.
 * `(string & {})` keeps the two named ones in autocompletion without
 * pretending they are the only ones.
 */
export type LocaleCode = 'tr' | 'en' | (string & {});

/**
 * Resolved endpoint map. `useFileApi` derives this once on construction
 * — components never need to think about config/apiBase precedence.
 */
export interface EndpointMap {
  manager: string;
  /**
   * Staged upload — the chunked, resumable, driver-agnostic path every client
   * speaks (docs/UPLOADS.md). The per-upload routes (`PUT/GET/DELETE {id}`,
   * `POST {id}/commit`) are derived from it by stripping `/begin`, so one
   * override moves the whole protocol.
   */
  uploadBegin: string | null;
  shareCreate: string | null;
  shareList: string | null;
  shareDelete: string | null;
  /** A link's short address (filex 0.60): `/api/files/short-links`. */
  shortLinks: string | null;
  limits: string | null;
  capabilities: string | null;
  /** A PDF's preview on a path of its own (`/api/files/pdf`, GitHub #124);
   *  used only when the server's capabilities say `pdf_preview`. */
  pdfPreview: string | null;
  /** The signed-in account (`/api/auth/me`): its role and permissions. */
  me: string | null;
  archiveList: string | null;
  archiveExtract: string | null;
  archiveCreate: string | null;
  archiveAdd: string | null;
  copy: string | null;
  moveAsync: string | null;
  deleteAsync: string | null;
  opsList: string | null;
  opsShow: string | null;
  onlyOfficeConfig: string | null;
  saveText: string | null;
  restore: string | null;
  trashList: string | null;
  trashRestore: string | null;
  trashPurge: string | null;
  /* An operator's permanent delete of several trash entries in one request. */
  trashPurgeBatch: string | null;
  /* An operator's "Empty trash" (POST), its progress (GET) and, under
   * `/preview`, what it would delete. */
  trashEmpty: string | null;
  /* An operator's hard delete of one version (`{id}`). */
  versionPurge: string | null;
  /* wiring:e2 */
  e2eEscrowChallenge: string | null;
  e2eEscrowUsed: string | null;
  e2eCleanup: string | null;
  e2ePurgeOriginal: string | null;
  /* wiring:e2 policy — may this account encrypt here, and asking for it. */
  e2eAllowed: string | null;
  e2eRequests: string | null;
  /* App plugins (docs/APP-PLUGINS-API.md). Templates carry `{plugin}`,
   * `{action}`, `{view}` and `{id}` placeholders, filled at call time. */
  pluginActions: string | null;
  pluginActionRun: string | null;
  pluginView: string | null;
  pluginViewEvent: string | null;
  /** `?plugin=<name>&q=` — the people-picker's user lookup (M2). */
  pluginUsers: string | null;
  /** v4 — an app's own interface: its module and its saves. */
  pluginUICall: string | null;
  pluginUISave: string | null;
  /** 0.54 - what an interface reads of the file it was opened with (`{plugin}`/`{view}`). */
  pluginUIRead: string | null;
  /** Editing together's routes under an interface (0.56, files:co-edit). */
  pluginUICoEdit: string | null;
  /** Editing a text together (#630): filex's own editor, without an app. */
  coedit: string | null;
  /** 0.52.0 - what an app reads about its own license (`{plugin}`), fx.license.get(). */
  pluginLicense: string | null;
  /** `POST` cancel of a queued/running ops row — `{id}` placeholder. */
  opsCancel: string | null;
}

export interface ExplorerConfig {
  /**
   * Modern shorthand: URL prefix for the standard /api/files/* layout.
   * Example: `https://files.example.com` → `${apiBase}/api/files/manager`,
   * `${apiBase}/api/files/upload/begin`, etc. Any explicit endpoint*
   * field below overrides the derived URL.
   */
  apiBase?: string;

  /** Legacy main endpoint (Vuefinder-compat: GET/POST `?q=…`). */
  endpoint?: string;

  // ——— Per-route overrides (optional; auto-derived from apiBase if absent) ———
  /** Staged upload entry point; the `{id}` routes hang off it. */
  uploadBegin?: string;
  /** @deprecated Ignored. The presigned S3 upload these named was removed
   *  from the server in 0.54.0; every upload goes through `uploadBegin`. */
  uploadInit?: string;
  /** @deprecated Ignored, as `uploadInit`. */
  uploadFinalize?: string;
  /** @deprecated Ignored, as `uploadInit`. */
  uploadAbort?: string;

  shareCreate?: string;
  shareList?: string;
  /** A link's short address (filex 0.60): GET `?share=<token>` reads the one
   *  it has, POST `{share}` asks the link-shortener app for one. */
  shortLinks?: string;
  /** DELETE template; `{uuid}` placeholder is replaced at call time. */
  shareDelete?: string;

  limits?: string;
  capabilities?: string;
  /**
   * `/api/files/pdf` - where the built-in viewer reads a PDF (GitHub #124):
   * the one API path filex's own pages may frame, so Chrome does not refuse
   * the viewer's `<object>`. Used only when the server's capabilities say
   * `pdf_preview`; otherwise PDFs preview from the manager like every file.
   */
  pdfPreview?: string;
  /**
   * `/api/auth/me` — the explorer reads the account's permissions from it
   * when the host passes none (`permissions` below), so every surface
   * (the web app, the desktop app, work and fishapp embeds) hides the same
   * actions without each host wiring it.
   */
  me?: string;

  archiveList?: string;
  archiveExtract?: string;
  archiveCreate?: string;
  archiveAdd?: string;

  /** Recursive S3-side copy with "-copy" collision suffix (async). */
  copy?: string;

  /** Async move endpoint — returns {op}, client polls /opsList. */
  moveAsync?: string;

  /** Async delete endpoint — returns {op}, client polls /opsList. */
  deleteAsync?: string;

  /** Pending ops list endpoint (poll target). */
  opsList?: string;

  /** Single op show endpoint — `{id}` placeholder. */
  opsShow?: string;

  /** Cancel a queued/running op — `{id}` placeholder (plugin jobs). */
  opsCancel?: string;

  /** App plugins: the actions list, the run template (`{plugin}`/`{action}`),
   *  the view template (`{plugin}`/`{view}`) and its `/event` sibling. */
  pluginActions?: string;
  pluginActionRun?: string;
  pluginView?: string;
  pluginViewEvent?: string;
  pluginUsers?: string;
  /** An app's own interface: its module (`{plugin}`/`{view}`) and its saves. */
  pluginUICall?: string;
  pluginUISave?: string;
  /** What an interface reads of its file, checked by the server (0.54). */
  pluginUIRead?: string;
  /** Editing together (0.56, files:co-edit): the relay's routes under an
   *  interface (`{plugin}`/`{view}`): `/join`, `/{sid}/append`… */
  pluginUICoEdit?: string;
  /** Editing a text together (#630): `/join`, `/{sid}/append`, `/{sid}/save`… */
  coedit?: string;
  /** What an app reads about its own license (`{plugin}`), fx.license.get(). */
  pluginLicense?: string;

  /**
   * App plugins (file-menu rows drawn from WebAssembly plugins).
   *
   * Absent: follow the server — `capabilities.app_plugins.enabled`. `false`
   * switches the feature off for this instance whatever the server says, and
   * the explorer then makes no plugin request at all. `true` asks even when
   * the capabilities answer is missing (a host that knows its backend).
   */
  plugins?: boolean;

  /**
   * v4 — the signed-in person's display name, as an app's own interface may
   * know it (`session.user.name`; never an e-mail or a token). Absent: the
   * interface is told nothing about who is looking.
   */
  userName?: string;

  /**
   * Where this host serves the SPA, for an app plugin's `page` view
   * (`${pluginPageBase}apps/{plugin}/{view}?path=…`, lib/pluginPage).
   *
   * ⚠ A mount BASE, not the site root: the same bundle is served from
   * `/admin/` and `/drive/`, and only those prefixes fall back to index.html
   * for an `apps/…` address, so a bare `/apps/…` is a 404 on the server. The
   * host passes the prefix it was itself served from.
   *
   * Absent: a `page` action falls back to the modal — the same conversation
   * in a dialog. A degraded frame, never a missing feature.
   */
  pluginPageBase?: string;

  /**
   * How this host opens a plugin page. Return `true` when the host handled
   * it; anything else lets the explorer open a browser tab itself.
   *
   * ⚠ The hook exists for shells that have no tabs to open: the desktop app
   * wants its own window (and a `window.open` there lands in the system
   * browser with no session), an embed inside another product may want a
   * panel. The RULE — which actions open a page, and what the address is —
   * stays in the package for all of them (lib/pluginPage).
   */
  openPluginPage?: (target: {
    plugin: string;
    view: string;
    path?: string;
    /** The address the explorer would open, already built from `pluginPageBase`. */
    url: string;
  }) => boolean | void;

  /**
   * The requests the page's media elements make (`<img>`, `<audio>`,
   * `<video>`, the PDF `<object>`) are signed without the header: the host
   * puts the key on them (the desktop app's main process), or the browser
   * holds a session cookie for the API beside it (the filex web app). Task
   * #494.
   *
   * Matters only for a sign-in in a header (`auth.kind: 'bearer'` or
   * `'basic'`). An element's request carries cookies and no header, so by
   * default the viewer fetches a picture, a PDF and a sound or film up to
   * 200 MB itself and shows it from memory (a film past that, or of unknown
   * size, is left to the player's "could not load" with the Download and the
   * apps that open it). `true`: the elements get the preview address and a
   * film streams from it. Unset (the default): the viewer fetches.
   * lib/mediaSource.
   */
  mediaRequestsSigned?: boolean;

  /**
   * How this host downloads ONE file (task #491): the Download of a file, its
   * "Download encrypted copy", a search hit's Download, the viewer's Download.
   * Return `true` when the host took it; anything else lets the explorer open
   * the download link, as it does without the hook.
   *
   * ⚠ For a host that signs in with a key in a header (`auth.kind: 'bearer'`
   * or `'basic'`): a new window does not carry the header, so the link
   * answers 401, or a phone's WebView hands it to the system browser, which
   * has no session. The host downloads `path` (or `url`) with its own key:
   * a native download, a fetch into its own save dialog.
   *
   * ⚠ Synchronous on purpose: the fallback is a `window.open`, which the
   * browser allows only inside the click. Start your async work and return
   * `true` at once.
   *
   * A selection of several files, or a folder, still goes to the explorer's
   * archive download; a file in an encrypted folder or vault is still
   * decrypted in the page. Unset (the default, the web and desktop apps):
   * nothing changes. lib/hostDownload.
   */
  downloadFile?: DownloadFileHook;

  /**
   * How this host shares ONE file (task #493): the Share of a file in the
   * listing's menu, the selection bar and the viewer. Return `true` when the
   * host took it (a phone's share sheet, `ACTION_SEND`); anything else opens
   * the explorer's share dialog, as it does without the hook.
   *
   * With the hook set, the dialog (a link, the people with access) stays on
   * the menu as its own row, "Share by link…", and in the viewer as a link
   * button. A file's Share then needs what its Download needs: a person who
   * may download it may send it, and "Share by link…" keeps the dialog's own
   * rules (who may make links).
   *
   * ⚠ Synchronous, like `downloadFile`: return `true` at once and do the work
   * after. One file only: a folder, a selection of several rows, and a file in
   * an encrypted folder or a vault keep the explorer's own Share. Unset (the
   * default, the web and desktop apps): nothing changes, no new row.
   * lib/hostShare.
   */
  shareFile?: ShareFileHook;

  /**
   * How this host uploads (task #555): asked before every upload a person
   * starts in the explorer - Upload in any menu, the U shortcut, a drop of
   * files or folders. Return `true` when the host took it; anything else lets
   * the explorer upload, as it does without the hook.
   *
   * Asked with `files: null` when Upload is pressed, before anything is
   * picked, so a phone app can open the system's picker and upload in the
   * background, with the app closed. Declined, the browser's picker opens and
   * the hook is asked again with the files. The second argument, `report`,
   * draws the host's progress in the operations center and has the folder
   * read again as files arrive.
   *
   * ⚠ Synchronous, like `downloadFile`: return `true` at once and do the work
   * after. Not asked for a folder inside an encrypted folder or a vault,
   * whose files the explorer encrypts itself, nor for files the host hands to
   * `uploadFiles`. Unset (the default, the web and desktop apps): nothing
   * changes. lib/hostUpload.
   */
  startUpload?: StartUploadHook;

  /**
   * Asked before files a person dropped or picked in the explorer go into a
   * folder that is not encrypted; `false` (or a rejection) and nothing is
   * sent. `files` are what was picked, or what was dropped: a folder is one
   * `File`, without its content. For a host that knows where they come from:
   * the desktop app asks the person when that is an encrypted folder it shows
   * as a drive. Not asked for files the host hands over itself (`uploadFiles`,
   * `sendFiles`). Unset (the default, the web app): nothing changes.
   */
  confirmUpload?: (files: File[]) => boolean | Promise<boolean>;

  /**
   * OnlyOffice config endpoint. Backend POST returns
   * `{ config, documentServerUrl }` where `config` is a JWT-signed
   * DocEditor config. PreviewModal mounts the editor against this
   * when the user opens an office file with mode=edit.
   */
  onlyOfficeConfig?: string;

  /**
   * Standalone editor page base — when set, "Open" on an office file
   * opens `${openPageBase}?path=...&mode=edit` in a new tab instead
   * of the modal preview.
   */
  openPageBase?: string;

  /**
   * Plain-text save endpoint — POST `{path, content}`. When set, code
   * preview gains an editable mode + save button. Falsy = read-only.
   */
  saveText?: string;

  /**
   * Trash restore endpoint — `POST {source: string[]}`. When set, a
   * "Geri Getir" action shows up in `.trash/` listings.
   */
  restore?: string;

  /** filex trash listing endpoint — `GET → { entries: TrashEntry[] }`. */
  trashList?: string;
  /** filex trash restore endpoint — `POST { node_id }`. */
  trashRestore?: string;
  /** Delete one trash entry for good — `DELETE`, `{id}` in the template
   *  (default `/api/admin/trash/{id}`); `?queued=1` makes it a job of the
   *  operations queue. Only an operator is let through. */
  trashPurge?: string;
  /** Delete several trash entries for good in one request — `POST
   *  {node_ids}` (default `/api/admin/trash/purge`), answered
   *  `{done, failed, reason_code, summary}`; `?queued=1` makes it jobs of the
   *  operations queue. Only an operator is let through. */
  trashPurgeBatch?: string;
  /** "Empty trash" (default `/api/admin/trash/empty`): POST starts it, GET
   *  reports it, and `<this>/preview` is the dry run whose count the
   *  confirmation names. Only an operator is let through. */
  trashEmpty?: string;
  /** Delete one version for good — `DELETE`, `{id}` in the template (default
   *  `/api/admin/versions/{id}`): its row and its stored bytes. Only an
   *  operator is let through. */
  versionPurge?: string;

  /* wiring:e2 */
  /** E2E escrow proof-of-possession — `POST { path } → { id, challenge }`. */
  e2eEscrowChallenge?: string;
  /** E2E escrow use report — `POST { path, id, nonce }`. */
  e2eEscrowUsed?: string;
  /**
   * @deprecated Ignored since 0.54: the server records an encrypted folder's
   * (or file's) password change itself, from the key file it sees rewritten,
   * and the explorer no longer announces it.
   */
  e2ePasswordChanged?: string;
  /** wiring:e2 convert — drop the plaintext filex holds after a folder is encrypted in place. */
  e2eCleanup?: string;
  /** wiring:e2 fxe — `POST { path, node_id, encrypted }`: delete for good what is left of a file
   *  that was encrypted on its own (default `/api/files/e2e/purge-original`). */
  e2ePurgeOriginal?: string;
  /** wiring:e2 policy — `POST { items: [{ path }] } → { encrypt: ['allowed' | 'request' | 'denied', …] }`:
   *  may this account start encrypting at each path (default `/api/files/e2e/allowed`). */
  e2eAllowed?: string;
  /** wiring:e2 policy — `POST { path, kind, reason }`: ask an administrator to
   *  allow one encryption (default `/api/files/e2e/requests`). */
  e2eRequests?: string;

  /**
   * Public share base URL.
   *
   * @deprecated IGNORED — declared, never read. Share URLs are used exactly as
   * the server returns them (`share.url`), which is what makes a link work
   * behind a reverse proxy; a client-side base could only disagree with it.
   * Set `FILEX_PUBLIC_URL` on the server instead.
   */
  shareBase?: string;

  /** Auth strategy (see AuthConfig). */
  auth?: AuthConfig;

  /** Show the virtual `.trash/` entry in the root listing. */
  trashVisible?: boolean;

  /**
   * Say a refused change as a toast inside the explorer. Default `true`.
   *
   * A change the server refuses — a rename, a move or a copy (drag, paste,
   * "Move to…"), a duplicate, a delete, a new folder, a permanent delete — is
   * said in a toast AND emitted as `error` (`{ message, context: { op } }`).
   * A host that already answers `error` with its own message sets `false`, and
   * the explorer leaves the saying to it: no toast (the lock sentence of a 423
   * included), the event still fires. A refusal whose dialog is still open is
   * shown in that dialog either way. Honoured the same in every surface.
   */
  refusalToasts?: boolean;

  /**
   * paylas:m1 — show the navigation panel's **My shares** row: the public
   * links THIS person handed out, directly under its mirror "Shared with me".
   *
   * Default: OFF, and it is the only row in that group whose default is off
   * for a reason that has nothing to do with taste. Every other entry either
   * opens a listing this component owns (Home, Recent, Starred, Trash, a tag,
   * a storage) or a panel it draws itself ("Connections", "API keys") —
   * this one opens a page of the HOST. The explorer can announce the intent
   * (`open-my-shares`) and nothing more; a host that does not listen is left
   * with a row that draws, takes a click and does nothing at all. Off by
   * default is therefore the honest default: `<filex-explorer>` on
   * work.example.com, in the fishapp and on fm.example.com has no such page, and a dead
   * row is worse than a missing one.
   *
   * ⚠ Opting in is a promise, not a preference: set it to `true` only if you
   * handle `@open-my-shares`. The SPA does (`web/src/views/Explore.vue` pushes
   * its `my-shares` route), which is why it is the one host that asks for it.
   * Only the Vue component emits it: `<filex-explorer>` and the React
   * `<FileManager>` do not forward `open-my-shares`, so there it cannot be
   * handled and the flag must stay off.
   *
   * ⚠ ANDed with `callerKind`, never ORed: an app token is not a person and
   * has shared nothing, so the row goes with its mirror even for a host that
   * asked for it. See `callerKind`.
   */
  mySharesVisible?: boolean;

  /**
   * #162 - the host draws the **store screen** (the catalog of the trusted
   * stores an administrator turned on, where a person asks for an app) as a
   * page of its own, and handles `@open-app-store`: the SPA's `app-store`
   * route, the desktop app's store window.
   *
   * ⚠ Saying yes does not draw the row. The navigation panel's "Apps → App
   * store" row is drawn when the host can open the screen AND the server shows
   * it to this person (`GET /api/app-store` answers `visible`: the
   * administrator's setting for their tenant, their role and groups) AND the
   * caller is a person, not an app token - one rule, here in the explorer, for
   * every host (lib/appStoreRow). A host decides only whether it has the page.
   *
   * Default: OFF, for the reason `mySharesVisible` is off: a host that does not
   * listen would be left with a row that leads nowhere. `<filex-explorer>`
   * forwards `open-app-store` (the desktop app listens to it).
   */
  appStorePage?: boolean;

  /**
   * The host draws an app plugin's `home` view as a page of ITS OWN, in the
   * same tab (the SPA's `app-home` route), and handles `@open-app-home`.
   *
   * ⚠⚠ The owner, 2026-09-21: the Signatures screen opened as a dialog over
   * the file list, and it should be "its own page" — the way My shares is,
   * with its sections in a menu, the Back button working, and a
   * notification landing on the right section. The explorer cannot give a
   * host a page; it can only say which one was asked for, so the navigation
   * panel's "Apps" row emits `open-app-home` when this is on.
   *
   * Default: OFF, for the reason `mySharesVisible` is off — only the Vue
   * component emits the event, and a host that does not listen would be
   * left with a row that does nothing. Off, an "Apps" row keeps opening the
   * view in a dialog, which is a smaller frame but a working one.
   */
  appHomePage?: boolean;

  /**
   * The interface language: `en`, `tr`, or any language a language pack on the
   * server adds (`es`, `de`, `pt-br`, ...).
   *
   * ⚠ What it decides depends on the host (lib/explorerLocale):
   *
   *   - the filex web app and desktop app bind the language to the ACCOUNT:
   *     the account's language wins, this value is what is drawn until the
   *     account answers and what an account with no language takes as its own;
   *   - an EMBED (no host wired `accountPrefs` / core's `configurePrefs`) ranks
   *     it LAST but one: the language the person picked in this browser (the
   *     explorer's "⋯" → Language), then the account's language when a person
   *     is behind the credential (`callerKind` `user`), then the browser's
   *     languages that this server offers, then this value, then English. It
   *     is a default for visitors whose browser asks for nothing the server
   *     offers, and it is never written to the account.
   */
  locale?: LocaleCode;

  /**
   * The clock this embed's visitors read dates on by default — an IANA id,
   * `'Asia/Tokyo'`, `'Europe/Istanbul'`, `'UTC'`.
   *
   * Only which clock an instant is READ on changes; the instant itself does
   * not. Unset, a visitor sees the zone of the account behind the credential
   * when that credential is a person's, and otherwise their browser's own.
   *
   * ⚠ A default, not a lock. A visitor who picks a zone in the explorer's own
   * "⋯" → Time zone keeps their pick, in their browser. The whole order, and
   * why it is that order, is `TIME_ZONE_TIERS` in `lib/timezone`. An id the
   * browser does not accept is ignored rather than guessed at.
   */
  timeZone?: string;

  /** OnlyOffice iframe base (e.g. `https://docs.example.com`). */
  onlyOfficeBase?: string;

  /** Drawio iframe base. */
  drawioBase?: string;

  /**
   * Drawio embed URL (full URL to the embed endpoint). Defaults to
   * `https://embed.diagrams.net`. The DrawioViewer iframes this with
   * `?embed=1&proto=json` postMessage handshake to load + save XML.
   */
  drawioUrl?: string;

  /**
   * Optional URL where serialized PDF annotations / form data is
   * persisted. POST `{ path, base64 }` — the rich PdfViewer uses
   * `pdf.saveDocument()` and forwards the saved bytes here when the
   * user clicks the save annotation button.
   */
  pdfSaveUrl?: string;

  /**
   * Override the pdf.js worker URL. Left out, it is the copy this package
   * ships next to its own files (`pdfWorker-<version>.js`), so a PDF opens
   * without the internet. Yours has to be of the same pdf.js version.
   */
  pdfWorkerUrl?: string;

  /**
   * The folder of pdf.js's character maps (`cmaps/` of `pdfjs-dist`, the same
   * version as the worker). Older Chinese, Japanese and Korean PDFs name
   * their letters by them and are drawn without those letters otherwise.
   * They are not shipped with this package.
   */
  pdfCMapUrl?: string;

  /**
   * The folder of pdf.js's decoders (`wasm/` of `pdfjs-dist`, the same
   * version as the worker): JPEG 2000 and JBIG2 pictures, the way many
   * scanners save a page. They are not shipped with this package.
   */
  pdfWasmUrl?: string;

  /**
   * Standalone full-screen viewer route. The PreviewModal toolbar's
   * "Open in new tab" button navigates to
   * `${viewerBaseUrl}?path=…&storage=…&type=…`. The consumer wires
   * that route to mount the same viewer fullscreen (admin UI / fishapp
   * embed). Defaults to `/files/viewer`.
   */
  viewerBaseUrl?: string;

  /**
   * Upload chunk size (bytes). Default 8 MB — the server's default too, so
   * "large enough to chunk" means the same thing on both ends. The value the
   * server returns from `begin` is binding; this is what the client asks for
   * and the threshold above which a file goes on the staged path at all.
   */
  chunkSize?: number;

  /**
   * @deprecated Ignored since the move to the staged protocol. Chunks are sent
   * sequentially because `offset` — the resume point — is the contiguous run
   * from part 1; parallel parts would leave holes that a resumed upload has to
   * re-send anyway.
   */
  parallelChunks?: number;

  /**
   * Light or dark, as the host wants it; `auto` (the default) follows the
   * device, also when that changes while the explorer is open. A person's own
   * pick in the explorer outranks it. What the explorer resolved is told to
   * the host with `theme-change`.
   */
  theme?: ThemeMode;

  /**
   * Fill the box the host gives, edge to edge: no border, no rounded corners
   * and no minimum height. For an explorer that IS the page - a phone app, a
   * full-window embed. Default false: a framed box, at least 420 px tall (or
   * the window's height, where that is less).
   */
  fill?: boolean;

  /**
   * When the tab strip is on screen. Default `'always'`.
   *
   * ⚠⚠ The default is the SAME on every surface on purpose. This package is
   * the reason the desktop app, the web explorer and the embeds are one
   * product; shipping a strip that appears in one of them and not the others
   * turns it back into three. 0.16.0 defaulted this to `'auto'` and opted the
   * desktop app in — so tabs were permanent in the app and came and went on
   * the web, which is exactly the split the shared package exists to prevent.
   *
   * `'auto'` remains as a deliberate opt-OUT for an embed too short to spend
   * a row on: it shows the strip only once a second tab exists.
   */
  tabStrip?: 'auto' | 'always';

  /**
   * Initial path (storage-prefix included: `local://`). Default: root.
   *
   * gorunum:v3-shell — a VIEW is addressable here too, by its sentinel:
   * `'.home'` opens the overview (storages · recent · starred), and
   * `'.recent'` / `'.starred'` / `'.shared'` / `'.trash'` / `'.tag~invoices'`
   * open theirs. That is how our own `/home` route opens Home without a second
   * mechanism — the sentinels are the same strings the address-bar hash, the
   * tab strip and a restored session already speak (lib/listing
   * VIRTUAL_SEGMENTS), so there is one answer to "where does this explorer
   * start" rather than a path answer and a view answer that can disagree.
   *
   * ⚠ A sentinel this build does not know keeps going to the backend as a
   * folder name, so a host cannot invent views by passing strings.
   */
  initialPath?: string;

  /**
   * Confine the explorer to this folder (qualified: `main://projeler/acme`).
   * The UI opens here, hides the multi-storage drives root, and blocks
   * navigation above it. SECURITY IS NOT THIS — enforce it server-side with an
   * X-Filex-Root header / root-scoped API token; this is the clean-embed UX.
   */
  rootPath?: string;

  /**
   * gorunum:v3-shell — the product mark at the far left of the top bar: the
   * wordmark beside it, and an image for the mark itself.
   *
   * ⚠⚠ This exists because a `<slot>` IS NOT REACHABLE from a host that mounts
   * `<filex-explorer>`, and that is not a bug anybody can fix in a line.
   * Measured, 2026-09-13, in a real browser with Vue's own
   * `defineCustomElement`: a `<span slot="brand">` placed inside the element
   * leaves `Object.keys(slots)` EMPTY in the element's `setup` — with the
   * wrapper forwarding slots, without it, when the node is added after mount,
   * and with `shadowRoot: true` as well. Vue projects light DOM into a custom
   * element only through a NATIVE `<slot>` element inside a shadow root, which
   * this package cannot have: its entire look is one global stylesheet
   * (`styles/base.css`), and a shadow root would leave every embed unstyled.
   *
   * So the slot is for hosts that mount the Vue SFC (our admin app does, and
   * its `#brand` still wins when it is filled); this is for everybody else —
   * and "everybody else" includes OUR OWN DESKTOP APP, which mounts the web
   * component. A logo the web app has and the desktop app silently lacks is
   * exactly the one-surface split this package exists to prevent.
   *
   * ⚠ An `<img src>`, not markup. The mark is drawn from a URL — a file, or a
   * `data:image/svg+xml;base64,…` URI for an inline logo — so a host never
   * hands this package a string to inject. There is no `v-html` on the path.
   *
   * ⚠ Both halves are optional and independent: a name with no mark renders
   * the wordmark alone, a mark with no name renders the glyph alone, and
   * neither renders nothing at all (the collapse control still sits there).
   */
  brand?: {
    /** Wordmark text, e.g. `'filex'`. Printed verbatim, never translated. */
    name?: string;
    /** URL of the mark: a path, an absolute URL, or a `data:` URI. */
    markUrl?: string;
  };

  /**
   * Whether the info-panel (inspector) toggle is shown in the toolbar.
   * Default true. The inspector itself stays reachable from the context menu.
   */
  showInfoPanel?: boolean;

  /**
   * How much of the explorer to put on screen. A REDUCTION, and only that.
   *
   *   'standard' (default) — everything: the tab strip, the split pane and all
   *                          three view modes, on top of the shell below.
   *   'simple'             — one pane, one folder, list and grid only. The tab
   *                          strip and the split pane are off, the gallery view
   *                          mode is hidden, and the "Connections" /
   *                          "API keys" entries default to off.
   *
   * There is no third value and no alias. ⚠ Anything else that arrives here —
   * a typo, or the `'drive'` profile that was REMOVED after v0.40.0 —
   * resolves to `'standard'` and logs one console line naming it
   * (`lib/uiProfile.resolveUiProfile`, which explains why that direction and
   * not the other). **If you passed `'drive'`, pass `'simple'`.**
   *
   * ⚠⚠ IT DOES NOT DECIDE THE LOOK, and that is the whole of this option.
   * The header with its one wide search field, the "+ New" menu, the filter
   * row, the Folders/Files sections, the Details/Activity tabs and the storage
   * line USED to be gated behind a profile. They are what filex is now — the
   * admin panel, the desktop app and every `<filex-explorer>` embed draw them,
   * with no string passed. Owner's decision, 2026-09-12, verbatim (translated
   * from Turkish): "their app and our app will be one to one. The admin gets
   * one extra button, nothing else. The things we have over them — tabs, split
   * pane, theme choice, icon choice — stay."
   *
   * Why the reduction exists at all (GitHub #14): the reporter's users are not
   * in IT and read split panes, tabs and mount instructions as a file manager
   * they would have to relearn. The answer was NOT a second UI — one explorer,
   * configured, so a fix lands in one place for every surface that mounts this
   * package.
   *
   * ⚠ It does not gate the navigation panel. The panel ships in every profile,
   * for administrators too; only a viewer's own collapse choice moves it, and
   * that is a per-viewer preference, not a policy.
   */
  uiProfile?: UiProfile;

  /**
   * Render the navigation panel (Upload · Recent / Starred / Shared with me /
   * Trash · the storage list). Collapsible to an icon rail by the viewer, whose
   * choice is remembered per browser.
   *
   * Default: ON — everywhere, including the desktop app and every embed. This
   * package is the reason those are one product; a panel that appeared in the
   * web app and nowhere else would turn it back into three (0.16.0 did exactly
   * that with `tabStrip` and it had to be undone).
   *
   * ⚠ ONE exception, and it is about `rootPath`, not about who is embedding: a
   * confined embed has no storage list to show, and its views would list files
   * from OUTSIDE the folder the embed was confined to. So `rootPath` flips the
   * default to off. Setting `sideNav: true` alongside `rootPath` still wins —
   * the panel is then yours, along with what its views will show.
   */
  sideNav?: boolean;

  /**
   * Show the navigation panel's **Connections** section — "Connections"
   * (the storage list and the per-protocol guides: WebDAV · SFTP · FTPS · S3 ·
   * NFS · `filex mount`) and **API keys** (mint and revoke the tokens three of
   * those protocols sign in with).
   *
   * Default: on, EXCEPT under `uiProfile: 'simple'`, where it is off. Those two
   * defaults answer two different people: #14's reporter called mount
   * instructions power-user noise in front of users who are not in IT, and an
   * embedder's own tenant may still legitimately need an S3 key. Whichever one
   * you are, say so explicitly and the default stops mattering.
   *
   * ⚠ Not gated on role, ever. The backend decides what a caller may see —
   * ConnectionsPanel renders what the API returns, and `/api/tokens` caps every
   * scope against the caller's own role and grants. A UI-side role check here
   * would only hide the surface from the accounts that need it most; that is
   * the bug this became: for a year the sole place to mint the token the FTPS
   * guide told you to use was the admin panel.
   *
   * ⚠ Role is not the same question as `callerKind`. "API keys" IS hidden for
   * an app token — not because of what that caller may do, but because there is
   * no single person behind it whose keys they would be. See `callerKind`.
   *
   * ⚠ The entries live in the panel, so `sideNav: false` takes them with it.
   * Hosts that want the surface without the panel mount `<filex-connections>`
   * (or `ConnectionsPanel`) on a page of their own.
   */
  connections?: boolean;

  /**
   * Who is behind this explorer — a person, or an integration?
   *
   * `'user'` (a signed-in human, or their own API token) draws everything.
   * `'app'` suppresses the surfaces that only mean something for ONE person:
   * **API keys**, **Recent**, **Starred** and **Shared with me**. Upload, the
   * storage list, Trash and "Connections" stay — an embed's users still
   * upload files and still need mount instructions.
   *
   * Why it exists: a filex API token authenticates AS its owner, and the embeds
   * we run authenticate every visitor with ONE shared token injected by the
   * host's proxy. v0.30.0 put "API keys" in the panel, so under that token an
   * embed visitor could list and revoke the credential the embed itself runs
   * on — and "your Recent" meant the token owner's history shown to a stranger.
   *
   * Default: read from `GET /api/files/capabilities` (`caller_kind`), which is
   * authoritative because only the server knows the token's kind (migration
   * 00030). Set this only to answer BEFORE that request lands — a host that
   * already knows it proxies with an app token spares its users the flash of a
   * Starred row that then disappears. A value here wins over the server's.
   */
  callerKind?: 'user' | 'app';


  /**
   * How a mouse opens an item.
   *
   *   'double' (default) — a single click SELECTS, a double click OPENS
   *                        (classic desktop file-manager). This is a
   *                        per-viewer preference the host may expose as a
   *                        setting.
   *   'single'           — a single click OPENS (the item is opened on the
   *                        first click; the checkbox is still the one click
   *                        that selects).
   *
   * Absent: the server's default (`default_open_trigger`), else 'double'.
   *
   * ⚠ TOUCH is not governed by this: a finger tap always opens (the mobile
   * convention, and there is no hover-to-select on a touchscreen). The
   * checkbox always selects, on every device and in either mode. See
   * FilePane.onViewClick + composables/useRowTouch.
   */
  openTrigger?: 'single' | 'double';

  /**
   * Keep this person's LOOK - light or dark, palette, density - on their
   * account, for this surface, as the web app does for `web` (task #258: the
   * desktop app, `{ surface: 'desktop' }`). The explorer points core's
   * preferences store (lib/prefs) at `GET/PUT /api/me/prefs?surface=<surface>`
   * on its server with its own credential, paints what the account says once
   * mounted, and writes a change made in the settings dialog or the "⋯" back.
   *
   * The server keeps one document per surface, `web` or `desktop`. Absent (an
   * embed): the look stays this browser's, as it always was. ⚠ One explorer
   * per window may set it: the store is the window's.
   *
   * ⚠ It is also what tells an app surface from an embed for the LANGUAGE
   * (`locale`, lib/explorerLocale): set here, or wired by the host with core's
   * `configurePrefs` (the web app), the language follows the account; neither,
   * and the explorer is an embed with its own "⋯" → Language.
   */
  accountPrefs?: { surface: 'web' | 'desktop' };

  /**
   * Hand the OPEN of a file to the host instead of opening the in-page
   * preview/editor overlay. When true, opening a file emits `file-opened`
   * (path + basename) and the explorer does NOT mount its own PreviewModal —
   * the host decides what to do (the desktop app opens the file in its own
   * window per document). Directories still navigate inline, and Space
   * quick-look still peeks in-page. Default false (web/embeds preview inline).
   *
   * ⚠ Ignored inside an unlocked E2E-encrypted folder: this page holds the
   * key, so a file opens in it and `file-opened` is not emitted. "Open" of a
   * file an app edits does emit it: the host's window is the server's
   * `/files/edit`, which asks for the folder's password itself.
   */
  openInHost?: boolean;

  /** Default view. */
  viewMode?: 'list' | 'grid';

  /**
   * Max upload size in MB.
   *
   * @deprecated IGNORED — declared, never read. There is no client-side size
   * check in the explorer at all (and the `/limits` fallback this comment used
   * to promise is not called either), so an embedder who set it watched
   * oversized uploads start anyway and fail at the server, which is the only
   * place the limit is enforced (FILEX_UPLOAD_* / the storage's own limits).
   * Left in place rather than removed so existing embeds keep compiling; do
   * not add a reader without also adding the pre-flight rejection the name
   * implies.
   */
  maxFileSizeMb?: number;

  /**
   * Accept patterns (MIME or extension).
   *
   * @deprecated IGNORED — declared, never read. No `accept` attribute is
   * rendered on any file input in the package and nothing filters a drop, so
   * setting it restricts nothing. Same note as `maxFileSizeMb`.
   */
  acceptTypes?: string[];

  /** Storage adapter to default to (avoids the initial flash). */
  defaultAdapter?: string;

  /**
   * Where to persist the current path so reload lands the user back
   * in the same folder.
   *   'hash'              — URL hash. Default — works on plain web pages.
   *   'localStorage'      — `brf-file-explorer:path` key. Best for SPAs that
   *                         already own the URL (Ionic / Vue Router / Next).
   *   'hash+localStorage' — both: the address bar always mirrors the
   *                         current folder (copy-paste deep links), and
   *                         localStorage remembers it for hash-less visits.
   *                         Read priority: hash → `initialPath` → localStorage.
   *   'none'              — don't persist. Embedder controls path externally.
   *
   * In the hash modes a folder the person opens is a browser history entry,
   * so Back/Forward walk the folder trail inside the explorer. The first
   * restore and the explorer's own corrections replace the entry they land on
   * instead of adding noise to that trail. The root is written as `#/`, so it
   * stays distinct from a hashless URL, where `initialPath` or localStorage
   * still chooses the opening folder.
   */
  pathPersist?: 'hash' | 'localStorage' | 'hash+localStorage' | 'none';

  /**
   * Multi-storage root mode. When true, the explorer's "/" virtual
   * folder lists every entry in `storages` as a clickable directory.
   * Clicking one drills into that storage's root; the breadcrumb
   * walks `/ › <storage> › <sub> › …`. With one storage it opens that
   * storage instead of a one-row list.
   *
   * When false the SFC works against a single storage — `defaultAdapter`
   * / `initialPath` decide which one.
   *
   * Left out: on when nothing names a storage (no `defaultAdapter`, no
   * `rootPath`), off otherwise (task #453, 0.70). Before 0.70 the default
   * was off, and an explorer with nothing naming a storage opened one
   * called `brf`.
   */
  multiStorageRoot?: boolean;

  /**
   * Storage list for `multiStorageRoot` mode. Provide name + driver
   * + (optional) display label / read-only flag. The SFC mirrors
   * each entry as a virtual `dir` row at "/".
   */
  /**
   * tablo:t1 — remember how each folder was last viewed (view mode + sort),
   * Windows Explorer style. Default ON.
   *
   * ⚠ The opt-out exists for embeds. A product mounting filex in a two-inch
   * panel has one shape it wants and no room to argue with a gallery view
   * arriving from the person's main window; setting this false makes every
   * folder open in the host's chosen default and writes nothing. The columns
   * are NOT covered by this flag — their widths are a global preference about
   * the reader's screen, and a panel that narrow sheds them for want of room
   * before any preference is consulted.
   */
  rememberFolderView?: boolean;
  /**
   * The signed-in account's effective permissions (filex backend
   * `internal/perm` — "files.delete", "share.links", …), as the host read
   * them from `/api/auth/me`. The explorer hides the actions the account may
   * not take — the same ones the server would refuse with 403
   * `permission_denied` — whether the host passes the list or not.
   *
   * Absent: the explorer reads `/api/auth/me` itself, through the same
   * `apiBase` as every other call, so every host hides the same actions
   * (0.49.0). Only when that answer is unusable too — the endpoint is off, the
   * request fails, or it carries no permissions — does every action stay and
   * the server decide. The fetched answer never narrows an administrator.
   *
   * Passed: this list wins and nothing is fetched. A rule that differs from
   * folder to folder is `permissionsByFolder`'s, asked of the server per path.
   */
  permissions?: string[];
  /**
   * The permissions whose answer differs from folder to folder (filex
   * `/api/auth/me` → `permissions_by_folder`): a role that allows Delete only
   * in Scratch, or denies it only in Finance. The explorer asks the server
   * about the selected paths (`?action=allowed`) before offering these, so
   * Delete shows in Scratch and not elsewhere. Ignored without `permissions`
   * (the explorer then uses the list it read from `/api/auth/me` itself).
   */
  permissionsByFolder?: string[];
  /**
   * The storages (see `multiStorageRoot`). Left out, with no
   * `defaultAdapter` and no `rootPath` either, the explorer asks the server
   * itself before its first listing (`GET /api/files/manager?action=index&path=`
   * → `storages` and `storage_info`: the storages this caller may see,
   * read-only flags, the administrator's order, the caller's level at each
   * root), and asks again on Refresh (task #453, 0.70). An empty array is an
   * answer ("no storage") and is kept. Pass the list when you have one with
   * more in it (`usedBytes`, `uid`, labels) or when you already asked.
   */
  storages?: Array<{
    name: string;
    /**
     * tablo:t1 — the storage's immutable uid, when the host knows it.
     *
     * ⚠ A storage's NAME is editable — that is the point of a name — so it is
     * not a stable address, which is why every protocol also accepts the uid
     * as a path's first segment (`backend/internal/storageref`, filex issue
     * #21). Anything keyed on a storage for the long term should prefer this:
     * per-folder view memory does (`lib/viewPrefs.folderKey`), and folders
     * under a renamed storage keep their remembered view the moment a host
     * starts filling it in. Absent = the name is used and a rename loses the
     * memory, which is a mild, self-healing loss.
     */
    uid?: string;
    label?: string;
    driver?: string;
    readOnly?: boolean;
    /**
     * #117 — the caller's level at the storage's ROOT, as the server says it
     * (`storage_info[].perm` on the manager's listings). Whoever owns the root
     * is offered "Access…" on the storage's row (the whole storage given to
     * people and groups). Absent = what the explorer's own listings said, and
     * without either only an administrator is offered it.
     */
    perm?: 'none' | 'viewer' | 'editor' | 'owner';
    /**
     * #57 — the administrator's position for this storage (the server's
     * `sort_order`, set on the admin Storages page; 1 = first). Null or absent
     * = not placed: listed after the placed ones, in the order given here. The
     * navigation panel and Home draw the storages in the person's own order
     * when they have one, else in this one (`lib/storageOrder`).
     */
    sortOrder?: number | null;
    /**
     * gorunum:v3-shell — bytes this storage holds, when the host knows. Drawn
     * as the caption on the Home view's storage card; absent means the card
     * names the kind of thing instead. For a person without a quota the
     * storage line under the navigation sums these (lib/storageLine), and a
     * storage left without one is measured by the explorer itself.
     *
     * ⚠ It must be a figure about the drive as THIS caller can open it (in our
     * own app: `/api/admin/storages` for an operator, the RBAC-filtered
     * `/api/files/quota/storages` for everybody else, which counts the whole
     * drive for whoever can open its root and only the folders granted to
     * anybody else, GitHub #149). The per-USER quota is a sum across every
     * storage, so passing that here would print a number about the person
     * under a label about the drive; the drive's total, to somebody who holds
     * a few folders of it, would be a number about folders they were never
     * shown.
     */
    usedBytes?: number;
    /**
     * `usedBytes` counts only part of the storage: its catalog does not cover
     * all of it yet (the server's `coverage` beside the figure —
     * lib/catalogCoverage). The card then draws it as a lower bound. Absent:
     * the explorer uses what the last listing said about the storage.
     */
    usedPartial?: boolean;
  }>;

  /**
   * Desktop-shell hook — dragging rows OUT of the window onto the OS.
   *
   * Present only in the filex desktop app. A web page cannot hand the OS a
   * list of files: Chromium carries one `DownloadURL` per drag, so the browser
   * gets a single-file drag-out for free (the explorer sets it itself) and
   * folders/multi-selections need real local paths — which is what the shell
   * provides here.
   *
   * The bytes have to exist BEFORE the drag starts — the OS copies from a path
   * at drop time — and the shell has two ways to satisfy that, which is why
   * this is more than one call:
   *
   *   `prepare` — fetch local copies up front. The explorer calls it for small
   *     selections as soon as they are selected, so the common drag hands over
   *     real, complete files (correct even when the drop target is an
   *     application that reads the file immediately).
   *   `start` — begin the OS drag, whatever the size. The shell may hand the
   *     OS empty placeholders and download into wherever they land afterwards,
   *     so this is never gated on `prepare` having finished.
   *   `cancel` — the drag ended INSIDE the explorer (an internal move). The
   *     shell stops waiting for a drop it will never see.
   *
   * `onProgress` drives the explorer's toast; `error: 'drop_not_found'` means
   * the drop went somewhere the shell cannot write to (an application rather
   * than a folder) and nothing was transferred.
   */
  dragOut?: {
    prepare: (
      items: Array<{ path: string; basename: string; type: 'file' | 'dir'; size?: number; modified?: number }>,
    ) => Promise<{ ready: boolean; error?: string }>;
    start: (
      items: Array<{ path: string; basename: string; type: 'file' | 'dir'; size?: number; modified?: number }>,
    ) => void | Promise<unknown>;
    cancel?: () => void | Promise<void>;
    /** The button came up before the OS had the drag: there is nothing left to
     *  start. */
    release?: () => void | Promise<void>;
    onProgress?: (
      cb: (p: {
        done: number;
        total: number;
        name?: string;
        dropped?: string;
        finished?: boolean;
        error?: string;
        /** Files written into the drop so far, inside folders too. */
        files?: number;
        /** Bytes that have arrived, and how many there will be when known. */
        bytes?: number;
        size?: number;
        /** What could not be handed over whole is ready: drag it again. */
        ready?: boolean;
        /** Something of a dragged folder is not in its ZIP. */
        incomplete?: boolean;
        /** A folder inside it is encrypted, and left as it is. */
        locked?: boolean;
        /** The server gave no answer: a copy kept on this computer went out. */
        offline?: boolean;
      }) => void,
    ) => void;
    /** Stops filling in a drop that has landed (the explorer offers "Stop"
     *  while it runs); the shell reports it as `error: 'cancelled'`. */
    stop?: () => void | Promise<void>;
    retry?: () => void;
  };

  /**
   * Desktop-shell hook — selective sync ("keep on this computer").
   *
   * Present only when the explorer runs inside the filex desktop app; the
   * shell passes functions that talk to its sync engine, and the explorer
   * grows "Keep on this computer" / "Sync this folder…" / "Online only"
   * entries on folder and file menus.
   * Absent (web admin, embeds): nothing about it renders.
   *
   * A file is kept or synced as a single-file pair: the engine pairs it by
   * itself, under the same name on both sides.
   */
  desktopSync?: {
    cancel?: () => void;
    retry?: () => void;
    /** Kept folders for the mounted account, adapter-qualified remotes. */
    kept: () => Promise<Array<{ remote: string; local: string }>>;
    /** Start keeping a folder — or, with kind 'file', a single file.
     *  Resolves once the pair is registered (or the user cancelled the
     *  shell's root-folder prompt — re-read `kept`). */
    keep: (remote: string, kind: 'dir' | 'file') => Promise<void>;
    /** Stop keeping. The SHELL owns the "what happens to the local copy"
     *  question — it asks natively and may cancel; re-read `kept` after. */
    unkeep: (remote: string) => Promise<void>;
    /** Open the folder's local mirror in the OS file manager. */
    reveal: (remote: string) => Promise<void>;
    /**
     * #481 — sync a folder with a folder the PERSON picks on this computer:
     * the host's own "Sync a folder…" flow, with the server folder already
     * chosen. Given: folder menus offer "Sync this folder…" beside "Keep on
     * this computer" (lib/keepMenu). Resolves once the pair is registered or
     * the person cancelled the host's folder dialog — re-read `kept`.
     * Optional: a host without it offers Keep only.
     *
     * `kind` is 'file' only where the host sets `syncToFiles` (#510): the
     * host then asks for the folder the file goes in, and keeps the file there
     * under its own name.
     */
    syncTo?: (remote: string, kind?: 'dir' | 'file') => Promise<void>;
    /**
     * #510 — `syncTo` takes a single file too (`kind` 'file'): file menus
     * offer "Sync this file…". Without it the row is on folders only, so a
     * host written for folders is never handed a file.
     */
    syncToFiles?: boolean;
    /** Live engine state, for the row badges and the bottom progress strip.
     *  `active` is the folder being worked on right now — the engine walks
     *  its pairs one at a time — or null between runs. */
    status?: () => Promise<{
      running: boolean;
      lastError?: string | null;
      active: {
        remote: string;
        phase: 'inventory' | 'plan' | 'transfer' | 'settling';
        done: number;
        total: number;
      } | null;
    }>;
    /** Subscribe to "something about sync changed" pokes from the shell —
     *  the explorer re-reads `kept` and `status` when poked. The shell keeps
     *  ONE subscriber (the mounted explorer) and overwrites it on remount. */
    onChange?: (cb: () => void) => void;
    /**
     * What this computer has of a folder (wire form), asked for when the
     * server does not answer. The explorer then lists it read only, says that
     * it is offline, and asks the server again at its own pace. Give only what
     * is really here: `here: false` for an item whose content is not, and
     * `encrypted` for anything inside an end-to-end encrypted folder.
     */
    offline?: (remote: string) => Promise<OfflineListing>;
    /** Opens a file of `offline` with this computer's own program for it; what
     *  is saved there is the host's to send. */
    openOffline?: (remote: string) => Promise<OfflineOpened>;
    /**
     * Carries out one change in a folder of `offline` on this computer and
     * sends it when the server is back. With it, a listing whose `can_write`
     * is true offers New folder, adding files, Rename, Move and Delete while
     * the server is away; without it, nothing is offered there. `file` is what
     * `add` adds: a file, or a dropped folder's own entry.
     */
    offlineDo?: (op: OfflineOp, file?: File) => Promise<OfflineDone>;
    /**
     * What waits to be sent, and what came of what was sent. Asked for with
     * `everything` while the server is away; without it, only what the host
     * knows without reading the folders. Poke `onChange` when it may differ.
     */
    offlinePending?: (everything: boolean) => Promise<OfflinePending>;
    /**
     * The server answers again after a listing of `offline`, or after
     * `askServer()`. A host that mounted this explorer without a server mounts
     * it anew here. Called once a folder is on screen and nothing runs or is
     * open in the explorer; `at` is that folder (wire form), '' for the list
     * of storages, '.home' for Home (`initialPath` takes it).
     */
    online?: (at: string) => void;
  };

  /**
   * #47 — the host holds several accounts at once (the desktop app's rail),
   * and ⌘K's "Everywhere" group should search all of them.
   *
   * The explorer never talks to another account's server itself: it has no
   * credential for one, and it must not be handed any. Every call that reaches
   * another account goes through this hook, and the host answers it with the
   * credential it already keeps for that account. Hits come back tagged with
   * the account they belong to (`GlobalSearchHit.account`) and the palette
   * draws one group per account under a badge, this mount's own first.
   *
   * Absent — the web admin, every embed, a desktop with one account — and the
   * palette is exactly what it was: this account's hits, no badges.
   */
  accountSearch?: AccountSearchHook;

  /**
   * The notification bell in the explorer's OWN header — the web app's bell,
   * drawn by the explorer for a host that cannot fill the `header-actions`
   * slot (2026-09-27, the desktop app: it raised an OS notification for every
   * row and had nowhere inside the window to read one, mark it read or follow
   * it to what it was about).
   *
   * ⚠⚠ The SAME components the web draws (NotificationBell, NotificationRow,
   * NotificationsPanel, UnreadBadge) over the SAME feed logic
   * (useNotificationFeed) — the explorer only supplies the transport (its own
   * credential against `/api/notifications`) and the landing: a click opens
   * the folder in THIS explorer with the row selected, the Trash view, an
   * app's home view, or a share page in a new window.
   *
   * ⚠ Why a config field and not the slot: a `<filex-explorer>` host cannot
   * fill any slot (see `brand`). A Vue host that fills `header-actions` with
   * its own bell (the web app) must NOT set this as well — it would draw two.
   *
   * Absent (the web app, every embed): nothing new renders and nothing is
   * fetched.
   */
  notifications?: {
    /**
     * Ask the server every 15 s (NOTIFY_POLL_MS). Default true. `false` for a
     * host that already polls the bell and hands the count over through
     * `onUnread` — the desktop app's main process does, for its OS
     * notifications and dock badge, and a second loop would be a second
     * request every 15 s for a number it already has. Either way the bell asks
     * when the live socket says there is something new, and when the page comes
     * back on screen.
     */
    poll?: boolean;
    /** Register for counts the host learned itself. Called once, at mount;
     *  the host keeps ONE subscriber and overwrites it on remount. */
    onUnread?: (cb: (count: number) => void) => void;
    /** Told after this explorer marked a row (or all rows) read — so a host
     *  badge (the dock, the tray) does not wait for its next poll. */
    onRead?: () => void;
    /** The administrators' console for notifications — drawn as the bell's
     *  smaller second door only when given (so only to an administrator). */
    manage?: { href: string; open: () => void };
    /**
     * Opens a page of the administrators' panel: `page` is an id of
     * lib/notificationTarget's ADMIN_PAGES, `record` what to open on it. Given,
     * a notice about the panel (an app update, a request to install) leads
     * there, for a reader the server says can open the page; without it such a
     * row opens nothing.
     */
    openPanel?: (page: string, record?: string) => void;
  };

  /**
   * The account menu (the avatar) in the explorer's OWN header, for the same
   * kind of host as `notifications` — the same component the web draws
   * (AccountMenu), with the host's rows.
   *
   * ⚠ The explorer's "⋯" settings rows FOLD INTO it, exactly as they do on
   * the web (owner, 2026-09-13: *"`...` bölgesini admin dropdown'ının içine
   * alacağız"* — one menu in that corner, not two). The order is
   * lib/accountMenu's: `actions`, then the explorer's rows minus `omit`, then
   * `tail`. A row of the explorer's runs through the explorer's own handler.
   */
  account?: {
    /**
     * The person's own settings — the admin app's user settings dialog
     * (UserSettingsDialog), opened IN this explorer from a "User settings" row
     * the explorer puts first. It talks to the account's own endpoints with
     * this explorer's credential. With it, the "⋯" rows whose control it
     * carries (theme, compact view, time zone, keyboard shortcuts —
     * lib/accountMenu SETTINGS_DIALOG_ROWS) leave the menu, as they do on the
     * web.
     *
     * `true`: the dialog with the rows every surface has. An OBJECT: the same
     * dialog, plus the rows only this host can carry out
     * (ExplorerAccountSettings) - the desktop app gives its language, its
     * click setting and its own notifications this way (task #258), so they
     * sit in the one dialog instead of a second settings screen. Rows a host
     * does not give are not drawn (the start page, the desktop-app downloads,
     * the browser's own notifications are the admin app's).
     */
    settings?: boolean | ExplorerAccountSettings;
    /** Rows above the explorer's — this account's own doors (the admin
     *  console). A function so the host can decide per person (an
     *  administrator gets one more). */
    actions: AccountAction[] | ((person: AccountPerson | null) => AccountAction[]);
    /**
     * Rows below the explorer's — where the web page puts Sign out.
     *
     * ⚠ The desktop app gives NONE, and that is a decision, not an omission
     * (owner, 2026-09-27): the avatar holds the person's INTERFACE settings,
     * and signing an account out of the app is an APP setting, done in the
     * app's own Settings → Accounts. There is deliberately no separate
     * `signOut` switch: the row exists only if a host puts it here, so
     * "no sign out" is simply no tail.
     */
    tail?: AccountAction[] | ((person: AccountPerson | null) => AccountAction[]);
    /** The explorer's "⋯" rows this host already has another door for. */
    omit?: string[];
    /** One of the HOST's rows was chosen. */
    select: (key: string, person: AccountPerson | null) => void;
    /** Who is signed in. Absent → the explorer asks `/api/auth/me` with its
     *  own credential (the one request it already makes for the account's
     *  time zone). */
    person?: AccountPerson | null;
  };
}

/**
 * The user settings dialog's rows that only the host can carry out
 * (`account.settings` as an object, task #258). Each one given is drawn; each
 * one left out is not. The dialog writes what is the ACCOUNT's (the language
 * goes to the profile too); the hook applies it on this device.
 */
export interface ExplorerAccountSettings {
  /**
   * The interface language (Preferences → Account → Language). `pick` applies
   * it on this host - the desktop app's window, its tray menu, its sync
   * engine's messages; the dialog also writes it to the account, so every
   * device opens in it (uygulama dili = hesap dili).
   */
  language?: { pick(code: string): void };
  /** One click or two to open a file, on this device (Preferences → This
   *  device). `set` must take effect on this explorer (a new `config` with
   *  `openTrigger`), not remount it: the dialog is open inside it. `get`
   *  answers undefined when nothing was chosen: the server's default shows. */
  openTrigger?: { get(): 'single' | 'double' | undefined; set(v: 'single' | 'double'): void };
  /** The operating system's own notifications while the app runs - the
   *  desktop app's toasts (Notifications → This device). */
  deviceNotifications?: { enabled(): boolean; setEnabled(on: boolean): void | Promise<void> };
}

/** One signed-in account, as the palette's group badge draws it. */
export interface SearchAccount {
  /** The host's own id for the account; passed back on every hook call. */
  id: string;
  /** Short name on the badge — the server's brand name or its host. */
  label: string;
  /** Second line, quieter — typically the email signed in there. */
  detail?: string;
  /** The account's colour on the host (the rail avatar's), for the badge dot. */
  color?: string;
}

/**
 * Files a host wants to send without knowing where (the desktop app's "Send to
 * filex"): what the explorer's `sendFiles(send)` takes. The explorer asks for
 * the folder with its own chooser; only then is `load` called.
 */
export interface HostSend {
  /** What is sent, by name - the question names it. */
  names: string[];
  /**
   * The files, once a folder is chosen: `dirs` are the folders to make
   * (relative, parents first), each file names the one it goes in ('' for a
   * file on its own), `unreadable` is what is not sent, by name.
   *
   * `to.encrypted` says whether the chosen folder is an encrypted one, where
   * the files are encrypted before they leave this computer. A host whose
   * files come from an encrypted folder asks the person before they go
   * anywhere else; null when the answer was no, and nothing is sent.
   */
  load: (to: { encrypted: boolean }) => Promise<{ dirs: string[]; files: Array<{ file: File; dir: string }>; unreadable: string[] } | null>;
  /**
   * Asked when the question had to wait for another send to be read: what is
   * to be sent NOW, by name (`load` must answer for the same), or null when
   * nothing is any more - then `sendFiles` answers 'replaced'. Without it the
   * question opens with `names`.
   */
  current?: () => Promise<string[] | null>;
  /** The accounts to choose from, this explorer's among them. With one, or
   *  none given, nothing is asked. */
  accounts?: SearchAccount[];
  /** The account this explorer is mounted for. */
  account?: string;
  /** Another account was chosen: the host mounts its explorer and asks again there. */
  onAccount?: (accountId: string) => void;
  /** Aborted, the question is closed as if the person had closed it. Once a
   *  folder is chosen it changes nothing. */
  signal?: AbortSignal;
}

/** How a `sendFiles` ended: every file had its turn; the person closed the
 *  question; another `sendFiles` took its place before it was answered; or
 *  the files could not be read, which was said on screen. A folder that
 *  cannot take them does not end it: the question says so and stays. */
export type HostSendOutcome = 'sent' | 'cancelled' | 'replaced' | 'refused';

/** See `ExplorerConfig.accountSearch`. */
export interface AccountSearchHook {
  /** The account THIS explorer is mounted for — heads its own group. */
  self: SearchAccount;
  /** Every OTHER account signed in right now. Read on each query, so an
   *  account added or signed out while the explorer is mounted counts. */
  others: () => SearchAccount[] | Promise<SearchAccount[]>;
  /** `/api/files/search` on that account's server, with its credential. */
  search: (
    accountId: string,
    query: string,
    opts: { limit: number; scope: GlobalSearchScope },
  ) => Promise<GlobalSearchHit[]>;
  /**
   * Open another account's hit — the host switches to that account. The hit
   * arrives ADDRESSED (`name://rel`, as a listing row carries it): the host
   * never re-derives where a file is.
   */
  open: (accountId: string, item: SearchHitItem) => void | Promise<void>;
  /** Download another account's hit. Absent: its rows offer no Download. */
  download?: (accountId: string, item: SearchHitItem) => void | Promise<void>;
  /** Drag another account's hit out to the OS. Absent: its rows do not drag. */
  dragStart?: (accountId: string, items: SearchHitItem[]) => void | Promise<unknown>;
}

/** A search hit, addressed — the `{path, basename, type}` a listing row hands
 *  the drag-out hook, with `path` = `name://rel`. */
export interface SearchHitItem {
  path: string;
  basename: string;
  type: 'file' | 'dir';
}

/** Component emits — the parent listens for these events. */
export interface ExplorerEmits {
  'share-created': (payload: { path: string; url: string; pin: string | null }) => void;
  'file-opened': (file: { path: string; basename: string }) => void;
  error: (err: { message: string; context?: unknown }) => void;
  'upload-progress': (p: { uploadId: string; percent: number; done: boolean }) => void;
  'selection-change': (
    items: Array<{ path: string; basename: string; type: 'file' | 'dir' }>,
  ) => void;
}
