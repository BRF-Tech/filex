/**
 * FileNode — node shape returned by the manager endpoint.
 *
 * Backend `?q=index` (or `GET /api/files/manager?action=index`) returns:
 *   { adapter, storages, dirname, files: FileNode[] }
 */
import type { EncryptedKind } from '../lib/encryptedRow';
import type { EditKinds, EventOff, ServerLimits } from '../lib/serverRules';
import type { AppLock } from './Plugins';
import type { FolderLook } from '../lib/folderLook';

/** Why a file has no thumbnail, when the reason is the file's own (`thumb_note`). */
export type ThumbNote = 'corrupt' | 'encrypted' | 'too_large';

/** Who has a file open for editing (`FileNode.editing`). `name` is empty
 *  when the server does not know. */
export interface FileEditing {
  name: string;
  since: string;
  mine: boolean;
}

export interface FileNode {
  /** DB node ID — needed by the per-user meta routes (starred, tags,
   *  recently-opened). Backend's projectFileNodes() emits it for every
   *  row; only client-synthesized rows (e.g. multi-storage virtual
   *  folders) lack one. */
  id?: number;
  /** Full adapter-qualified path: `local://receipts/2024/invoice.pdf` */
  path: string;
  /**
   * Which row this is, where its path does not say it alone (lib/rowKey,
   * GitHub #198): the Trash sets `trash:<entry id>`, because one path is in
   * the Trash as often as it was deleted. Absent everywhere a path names one
   * row. Read it through `rowKeyOf`, never directly.
   */
  row_key?: string;
  /** Relative basename: `invoice.pdf` */
  basename: string;
  /** Adapter-stripped relative path: `receipts/2024/invoice.pdf` */
  relativePath?: string;
  /** `file` or `dir` */
  type: 'file' | 'dir';
  /** Extension (lowercased, no dot). Empty string = no extension. */
  extension?: string;
  /** Bytes. 0 = directory. */
  size?: number;
  /** Verified digest, only for the current content fingerprint. */
  sha256?: string;
  /** Why a file has no `sha256`: none was ever recorded, or the file changed
   *  outside filex after it was. Unset on an older server. */
  sha256_state?: 'none' | 'outdated';
  /**
   * The folder's size leaves something out: the catalog does not cover all of
   * it yet (a lazily cataloged folder, or any folder while its storage's first
   * sync runs). `size` is then a lower bound, or unknown when 0. Draw it with
   * useLocale `formatNodeSize`, never `formatSize` (docs/LAZY-CATALOGUE.md).
   */
  size_partial?: boolean;
  /** Unix ms (backend "last_modified"). */
  last_modified?: number;
  /** Set while the server cannot be reached: its content is not on this
   *  computer (lib/offlineListing). */
  online_only?: boolean;
  /** MIME. */
  mime_type?: string;
  /** Optional thumbnail URL (backend may inline). */
  thumb_url?: string | null;
  /**
   * Why the file has no thumbnail, when the reason is the file's own (0.50):
   * damaged, encrypted (an office password, a zip's, or filex's end-to-end
   * encryption) or over a size limit. The views mark the type icon with it
   * (lib/thumbNote, ThumbTile). Absent when there is a picture, while one is
   * being drawn, and for a failure that may pass (it is drawn again).
   */
  thumb_note?: ThumbNote | null;
  /**
   * A folder's newest files (0.50): up to three of the files directly in it,
   * newest first by the later of when each came in and when it last changed,
   * each with its stamped thumbnail URL when one is ready (else the views
   * draw its type icon). Absent for a folder with no files of its own, and
   * while folder previews are off (docs/thumbnails.md → Folder previews).
   */
  preview?: { name: string; thumb_url?: string }[] | null;
  /**
   * How the folder is drawn (GitHub #157): the colour and icon an app set,
   * the reader's own over the team's (lib/folderLook). Absent for a file and
   * for a folder drawn as filex draws every folder.
   */
  look?: FolderLook | null;
  /** Visibility: private | public. */
  visibility?: 'private' | 'public';
  /** File count for directories. */
  count?: number;
  /** Client-side tag (localStorage or backend). */
  starred?: boolean;
  /** Hex color tag. */
  color?: string | null;
  /** Server-side trash marker. */
  trashed?: boolean;
  /** RBAC effective level for the current user on this entry (backend
   *  projectFileNodes emits it when a storage has RBAC on). '' / undefined =
   *  ACL not enforced. Used to gate edit/manage affordances client-side. */
  perm?: 'none' | 'viewer' | 'editor' | 'owner';
  /** The row sits on a read-only storage. Carried by the rows that come from
   *  OUTSIDE a folder listing — Recent, Starred, a tag view, the Home cards,
   *  the Recently-opened tray (`handlers/meta.go`) — because there the
   *  listing-level `read_only` has no folder to describe. A folder listing's
   *  rows leave it unset; `dirReadOnly` answers for the whole folder. Folded
   *  into the write gate with `perm`, so the context menu is the same in
   *  every view. */
  read_only?: boolean;
  /* wiring:e2 — dir rows: true when the folder is E2E-encrypted (carries a
   * `.filex-e2e.json` marker). Drives the 🔒 badge in the listings. */
  e2e?: boolean;
  /* wiring:e2 vault — dir rows: true when the folder IS a vault (level 3,
   * docs/E2E-VAULT-FORMAT.md); the server says so from its key file. */
  e2e_vault?: boolean;
  /* #189 — file rows: how the file is encrypted, as the SERVER says it on
   * every row (handlers/e2e_rows.go encryptedKind): `vault` inside a vault,
   * `folder` inside any other end-to-end encrypted folder, `file` for a
   * single encrypted file (`.fxe`) outside both; a vault's own rows carry
   * `vault`. Absent everywhere else. Handed to an app's interface as is
   * (app SDK FileInfo.encrypted); lib/encryptedRow reads it. */
  encrypted?: EncryptedKind;
  /* #630 - file rows: the file lies in an encrypted folder and is NOT
   * encrypted (see lib/plaintextRow for how it got there). Only ever
   * `true`; absent while the server has not looked. lib/plaintextRow. */
  plaintext?: boolean;
  /* wiring:e2 names — set by the name view (composables/useE2eNames) on a
   * row inside an encrypted folder whose NAMES are encrypted. `basename` is
   * then the plaintext; `e2e_stored` is what the server stores and the only
   * form that may be sent back to it. `e2e_root` also arrives from the server
   * on rows outside a folder listing (Recent, Starred, tags, search, trash). */
  e2e_root?: string;
  e2e_stored?: string;
  e2e_name_state?: 'enc' | 'plain' | 'unreadable' | 'locked';
  e2e_display_dir?: string;
  /* wiring:e2 vault — a row of a vault's tree (composables/useE2eVault): the
   * vault folder's wire path. Such a row exists only in this tab; its path is
   * never sent to the server. */
  vault_root?: string;
  /* wiring:e2 fxe — a single encrypted file (`.fxe`) opened in this tab: its
   * ORIGINAL name, which the header carries sealed. Shown instead of the
   * stored name (useLocale `nodeDisplayName`); `basename` stays the stored
   * name, and it is the only one ever sent to the server. */
  fxe_name?: string;
  /** An app plugin holds this file read-only (docs/APP-PLUGINS-API.md →
   *  "File locks"). `perm` already arrives capped at `viewer` for everyone,
   *  administrators included — the flag is what the badge and the details
   *  panel say out loud, and what turns the server's 423 into words. */
  locked?: boolean;
  lock?: AppLock;
  /** Somebody has this file open for editing (docs/API.md, "File locks"): who,
   *  since when, and whether it is the reader. It warns and stops nothing;
   *  `perm` is not capped by it. Read it through `lib/appLock.rowMark`. */
  editing?: FileEditing;
  /** The state keys apps keep on this file, `<plugin>:<key>`. Read by the
   *  menu's state-aware rows (`applies.state` / `no_state`). */
  app_state?: string[];
  /** Issue #34 — this row is a symlink the SERVER WILL NOT FOLLOW. A link
   *  whose target is inside the storage root IS followed and arrives as that
   *  target (a linked directory is a `dir` and opens normally), so this flag
   *  always means "cannot be opened", never merely "is a link".
   *
   *  ⚠ Additive, and `type` stays the closed `'file' | 'dir'` union it has
   *  always been: widening it would be a breaking change for every embedder
   *  of `@brftech/filex`, so the backend reports such a row as a file and
   *  flags it here (`handlers/manager.go`). A client that does not know the
   *  flag renders exactly the row it rendered before — which is precisely the
   *  0-byte-file-that-will-not-open the issue was filed about, and why
   *  `lib/symlink` exists. */
  symlink?: boolean;
  /** Why it will not open — `outside_root` | `broken` | `unresolved`.
   *
   *  Every listing carries it when the reason is known: one read from the
   *  driver says what the driver says now, one answered by the catalogue says
   *  what the sync recorded (migration 00098, filex 0.54). ⚠ It can still be
   *  absent - a row catalogued before 0.54 until the next sync of its folder,
   *  a driver that gives no reason - so read it through
   *  `lib/symlink.linkStateOf`, which answers `'unknown'` for that case (and
   *  for a state a newer server invents) instead of dropping the row back into
   *  silence. */
  link_state?: string;
  /** Issue #104 - an entry the STORAGE COULD NOT ANSWER FOR: the sync asked
   *  whether it still exists and got neither "yes" nor "not found". It is
   *  listed so it does not just vanish, and nothing can be done with it, or
   *  with anything inside it: the server refuses every operation with 409
   *  `ENTRY_UNAVAILABLE`. Read through `lib/unavailable`. */
  unavailable?: boolean;
  /** What the storage answered (its own words, usually English). */
  unavailable_reason?: string;
  /** Where an upload's bytes are when they are NOT on the storage: `'staged'`
   *  on their way there, `'failed'` when they did not arrive. The file opens
   *  from the server's staging area meanwhile. A folder listing leaves it out
   *  for a stored file; a raw node row says `'stored'`. Read through
   *  `lib/notSaved`. */
  transfer_state?: string;
  /** Generic — any additional fields the backend wants to inline. */
  [k: string]: unknown;
}

/** The one line that fetches a download link's file from a terminal, as the
 *  SERVER writes it (handlers/share_command.go): it knows a folder's archive,
 *  the PIN and an S3 redirect. Shown as it is; never assembled here. */
export interface ShareDownloadCommand {
  /** For a POSIX shell. */
  curl: string;
  /** For Windows PowerShell 5.1 and PowerShell 7. */
  powershell: string;
}

export interface ShareInfo {
  uuid: string;
  url: string;
  password_pin?: string | null;
  expires_at?: string | null;
  /** True when the server shortened (or set) the expiry to honour its
   *  max-TTL setting — the UI then shows the real date, not the request. */
  expiry_clamped?: boolean;
  max_downloads?: number | null;
  /** The link's creator is told of its first download. */
  notify_download?: boolean;
  downloads?: number;
  created_at?: string;
  /** On the creation answer of a DOWNLOAD link only (absent for a file
   *  request, and never in a listing - it may carry the PIN). */
  download_command?: ShareDownloadCommand | null;
}

export interface UploadLimits {
  max_upload_mb: number;
}

export type ExternalServiceState = 'ok' | 'error' | 'disabled' | 'unknown';

export interface ExternalServiceStatus {
  enabled: boolean;
  state: ExternalServiceState;
  url?: string;
  last_check?: string;
  detail?: string;
}

/**
 * One document type the SERVER can create, from `capabilities.newdoc_types`.
 *
 * ⚠ `requires` is the whole point of shipping this list instead of hardcoding
 * one in the client. The server knows it holds template bytes for `.docx`; it
 * does NOT know whether this deployment has a document server that can open
 * one. So it names the dependency and the client — which already resolves
 * OnlyOffice/drawio, config override included — answers it. A client that
 * re-derived "docx needs OnlyOffice" from a list of its own would be a second
 * source of truth, and the one that rots first.
 */
export interface NewDocType {
  /** Extension without the dot, lowercase. The key the create call sends,
   *  unless `key` says otherwise. */
  ext: string;
  /** What the create call names when it is not `ext`: an app's row
   *  (`app:<plugin>:<ext>`), whose extension a built-in kind may share. */
  key?: string;
  /** Coarse family, used for the picker's section headings (`app`: a row an
   *  installed app adds, `new_documents`). */
  group: 'document' | 'text' | 'diagram' | 'app';
  mime: string;
  /** External service the editor for this type needs; absent = built-in;
   *  `app` = an app's interface (listed only while it runs). */
  requires?: 'onlyoffice' | 'drawio' | 'app';
  /** An app's row: the app, the `viewer` view that opens the new file, and
   *  the app's own words for it. */
  app?: { plugin: string; view: string; label: Record<string, string> };
  /**
   * Must the file carry this extension? (#56) `true` for the containers — an
   * office document or a diagram, which its editor finds by extension; `false`
   * for text, which may be named anything (`LICENSE`, `test.conf`). ABSENT on
   * a server from before #56, which appends the extension to every type —
   * lib/newDocName `extLocked` reads that as `true`.
   */
  ext_required?: boolean;
}

export type ArchiveCreateFormat = 'zip' | '7z' | 'tar' | 'tar.gz' | 'tar.bz2' | 'tar.xz';

export interface Capabilities {
  /** The server's open gesture for people who chose none: 'single' when the
   *  administrator set it. Absent: 'double'. */
  default_open_trigger?: 'single' | 'double';
  /** The AI assistant (task #269): its state for this caller and whether the
   *  explorer draws its button. Absent (an older server, an anonymous
   *  caller): no button. */
  assistant?: { state: 'on' | 'off' | 'not_configured'; permitted: boolean; button: boolean };
  /** This caller may import from another cloud: the server offers it and can
   *  keep the credential. Absent: the entry is not drawn. */
  imports?: boolean;
  /** This caller may have rules: the server runs them and the credential is a
   *  person's own (lib/rules). Absent: the entry is not drawn. */
  rules?: boolean;
  /** The AI search: whether files can be searched by meaning and whether tags
   *  are suggested (lib/aiSearch). Absent (an older server, an anonymous
   *  caller): neither is offered. */
  ai_search?: { meaning: boolean; tags: boolean };
  /** Folder previews are on (Settings; default on): pictures on folder
   *  cards and the list of what a folder holds when the pointer rests on it.
   *  Absent (an older server): on. */
  folder_previews?: boolean;
  /** Which filex answered, in one line (`v0.47.0 (<commit>, <built>)`). */
  version?: string;
  /** 0.54 (#211, audit A11): the release alone (`v0.54.0`) — the line the
   *  account menu ends with — and the commit and build time beside it. A
   *  part the build did not stamp is absent; nothing parses `version`. */
  release?: string;
  commit?: string;
  built?: string;
  /** 0.54 (#211): how each kind of file is edited and the numbers an input is
   *  held to — the server's rules, held by lib/serverRules. */
  edit_kinds?: EditKinds;
  limits?: ServerLimits;
  /** 0.54 (#211, audit B16): the notification events that cannot happen
   *  here, by event (lib/serverRules `EventOff`). */
  event_off?: Record<string, EventOff>;
  /** The public demo: nothing a visitor changes may be saved (the settings
   *  dialog greys its saves). */
  demo_mode?: boolean;
  /** Virus scanning is on. (Whether the "virus found" notification can
   *  happen is the server's own answer, `event_off`.) */
  antivirus?: boolean;
  /** Document types this build can create. Absent on a server older than the
   *  "New document" feature — hosts must treat that as "offer nothing". */
  newdoc_types?: NewDocType[];
  /** What New document says when a whole family of `newdoc_types` is held
   *  back (#217): one sentence per service (`onlyoffice`, `drawio`) and,
   *  for a caller who can set one up, `admin`. The server's words, in the
   *  reader's language; which family is missing the dialog decides. */
  newdoc_withheld?: Record<string, string>;
  /** Drafts (issue #71): present when the server keeps drafts for THIS caller
   *  (a person acting for themselves — not an app token, not a caller
   *  confined to one folder). New document then makes a draft; absent, it
   *  creates the file directly. `limit` is how many one person may keep. */
  drafts?: { limit: number };
  /** Saved searches (#224): true when the server keeps them on THIS caller's
   *  account (a person acting for themselves, the drafts rule). False or
   *  absent (an app token, a caller confined to a folder, an older server):
   *  the explorer never asks for them and keeps the browser's own list. */
  saved_searches?: boolean;
  /** #235: a folder or several rows can leave a browser as one ZIP link,
   *  naming at most `max_paths` rows. Absent: the server mints no such link. */
  drag_zip?: { max_paths: number };
  ffmpeg?: boolean;
  ghostscript?: boolean;
  onlyoffice_url?: string | null;
  drawio_url?: string | null;
  max_chunk_mb?: number;
  upload_limit_mb?: number;
  /** Longest life a new share link may be given on this install, in days
   *  (0 = no ceiling) - the administrator's setting. */
  share_max_ttl_days?: number;
  /** Longest life a new link made by THIS caller may be given, in days (0 =
   *  no ceiling): the install's ceiling or the permission rules binding them
   *  (ShareLinkMaxDays), whichever is shorter. Read by the share dialog so it
   *  offers only expiries the server keeps for this person. */
  share_link_max_days?: number;
  /** Archive creation policy. Absent on servers older than archive providers.
   *  `allowed_formats` is what this server can actually make (every format
   *  but a plain ZIP needs 7-Zip there); empty means it can make none, and
   *  `encryption` says whether a password can be set. */
  archive?: {
    enabled: boolean;
    default_format: ArchiveCreateFormat | '';
    allowed_formats: ArchiveCreateFormat[];
    encryption?: boolean;
  };
  /** Is the caller a person (`'user'` — a session OR their own API token) or an
   *  integration (`'app'` — a host proxy, a bot, an MCP client)? The explorer
   *  reads it to decide whether to draw the identity-bearing surfaces; see
   *  ExplorerConfig.callerKind. Absent on a server older than the app/user
   *  token split, which is why every reader treats "missing" as a person. */
  caller_kind?: 'user' | 'app';
  /** Could this caller set up a missing optional service (ONLYOFFICE,
   *  draw.io…)? An administrator who can reach the instance
   *  settings — not a tenant admin, not an API token. Decides between "greyed
   *  with where to fix it" and "not offered" (lib/serviceGate). Absent on an
   *  older server, which reads as "no". */
  caller_admin?: boolean;
  /** The caller's own folder (task #400, the New accounts setting), as
   *  `<storage>://<rel>`: the explorer shows it as "My folder" (lib/homeFolder).
   *  Absent: none, or an older server. */
  home_folder?: string;
  /** Other people's own folders the caller can see (task #400): wire path ->
   *  the owner's name, which the explorer shows instead of the stored uid
   *  (lib/homeFolder). Absent: none, or an older server. */
  home_folders?: Record<string, string>;
  /** App plugins (docs/APP-PLUGINS-API.md). Absent or `enabled: false` → the
   *  explorer makes no plugin request at all. */
  app_plugins?: { enabled: boolean };
  /** The address this deployment is reached at — only when it is real (the
   *  operator configured it, or the request came in on a tenant's host).
   *  Read by the connection guides; see `connectionsOrigin`. */
  public_url?: string;
  external?: {
    onlyoffice?: ExternalServiceStatus;
    drawio?: ExternalServiceStatus;
    mermaid?: ExternalServiceStatus;
  };
  /** Can outgoing mail be sent right now (SMTP configured AND verified)?
   *  Absent on an older server or one with no mailer wired — read as "yes",
   *  i.e. keep offering mail the way it always was. */
  mail?: { ready: boolean };
  /** "Get short link" beside a link (filex 0.60): an app holding the
   *  link-shortener role is running and THIS person may use it. Absent on an
   *  older server, read as "no". */
  short_links?: { available: boolean };
  /** The changes this server runs as jobs of its operations queue: `rename`
   *  (POST /api/files/manager?action=rename) and `restore` (POST
   *  /api/files/manager/restore, a `node_ids` batch) when asked with
   *  `queued=1`, and `rename-batch`, the bulk rename, always. Absent on
   *  an older server, which changes inside the request. */
  queued?: Array<'rename' | 'rename-batch' | 'restore' | (string & {})>;
  /* wiring:e2 */
  /** Whether this installation holds an escrow key for E2E-encrypted folders,
   *  and the public half the browser wraps new folders' master keys to.
   *
   *  Published on purpose. Escrow means the operator can open the folders you
   *  create here without your password, and someone about to create one is
   *  entitled to know that BEFORE they create it. Fixed at install time
   *  (FILEX_INSTALLATION_E2E_ESCROW_KEY), so this answer never changes for a
   *  running installation. */
  e2e_escrow?: {
    enabled: boolean;
    /** Short id of the escrow key (SHA-256(SPKI)[:8], hex). */
    kid?: string;
    alg?: string;
    /** Base64 SPKI. Public material — it can only seal, never open. */
    public_key?: string;
  };
  /** wiring:e2 policy — who may START encrypting here (backend
   *  internal/e2epolicy): `available` is the platform operator's switch for
   *  the caller's tenant, `policy` the tenant's choice — `off` | `admins` |
   *  `permitted` | `approval`. Absent for an anonymous caller and on a server
   *  older than the policy, which reads as before: the explorer offers
   *  encryption and the server decides.
   *
   *  ⚠ The CALLER'S OWN tenant's row. The platform operator, looking at
   *  another tenant's storage, is answered by THAT tenant's policy and ceiling
   *  (`POST /api/files/e2e/allowed`), which can differ either way — so nothing
   *  is hidden from this field; only the per-path answer hides a door. */
  e2e_policy?: { available: boolean; policy: string };
  /** wiring:e2 vault — the server has the vault API (`/api/files/e2e/vault/*`,
   *  docs/E2E-VAULT-FORMAT.md): level 3 is offered for a new folder only
   *  here. Absent or false: the level is not drawn at all. */
  e2e_vault?: boolean;
  /** filex 0.56 (task #189) — an app granted `files:e2e-plaintext` may be
   *  handed a file of an unlocked encrypted folder in the clear (decrypted in
   *  this tab, lib/appPlaintext): the administrator's switch for every app
   *  (`apps.e2e_plaintext`). Absent (an older server, which has no such door)
   *  or false: no app is offered an encrypted file. */
  apps_e2e_plaintext?: boolean;
  /** filex 0.57.4 (GitHub #124) — the server answers a PDF's preview on a
   *  path of its own (`GET /api/files/pdf/{name}?path=`), the one API path
   *  filex's pages may frame, so the built-in viewer's `<object>` is not
   *  refused by their frame-src in Chrome. Absent (an older server): the
   *  manager's preview URL, as before (lib/pdfPreview). */
  pdf_preview?: boolean;
}

/**
 * wiring:e2 policy — may this account start encrypting at a path
 * (`POST /api/files/e2e/allowed`): `allowed`; `request` — the tenant's policy
 * wants an administrator's approval first; `denied`.
 */
export type E2eAnswer = 'allowed' | 'request' | 'denied';

/** An encryption request as the server answers it (backend E2ERequestWire). */
/** wiring:e2 policy - what an encryption request (and the question
 *  `POST /api/files/e2e/allowed`) is about (backend internal/e2epolicy, operator
 *  decision 2026-10-03: separate kinds, an approval opens only what was asked):
 *  `folder` - encrypt this folder where it is; `new_folder` - make one new
 *  encrypted folder directly inside this folder; `file` - encrypt this file. */
export type E2eRequestKind = 'folder' | 'new_folder' | 'file';

export interface E2eRequestDto {
  id: number;
  /** `<storage>://<rel>` - the folder the approval is for: to encrypt where it
   *  is (`folder`), or to make a new encrypted folder in (`new_folder`). A single
   *  file's request is kept under the folder its `.fxe` lands in (a file
   *  approval is that folder's). */
  path: string;
  storage: string;
  kind: E2eRequestKind;
  /** The requester's own words. */
  reason: string;
  status: 'pending' | 'approved' | 'rejected' | 'expired' | 'used';
  /** Who asked, named as the account was when it asked. */
  requester: string;
  requester_id: number;
  decider?: string;
  decided_at?: string | null;
  /** The approver's note, or why it was rejected. */
  decision_note?: string;
  expires_at: string;
  used_at?: string | null;
  created_at: string;
  tenant_id?: number | null;
}

/** Single source of truth for "is the IdP/editor/diagram service ready?".
 *  A capability is usable only when both flags say so — `enabled=true` but
 *  `state='error'` means an operator turned it on but a probe just failed,
 *  and we'd rather hide the entry than offer a button that 500s on click.
 */
export function isExternalUsable(s: ExternalServiceStatus | undefined): boolean {
  return !!s && s.enabled && s.state === 'ok';
}

export interface UploadInitResponse {
  uploadId: string;
  parts: Array<{ partNumber: number; presignedUrl: string }>;
  expiresAt: string;
  s3Key?: string;
}

export interface UploadFinalizeResponse {
  s3Key: string;
  url?: string;
}

export interface ArchiveEntry {
  name: string;
  size: number;
  isDir: boolean;
  lastModified?: number;
}

export type ViewMode = 'list' | 'grid' | 'gallery'; /* wiring:d2 — the third view: gallery */

export interface ClipboardState {
  mode: 'cut' | 'copy' | null;
  items: FileNode[];
  sourcePath: string | null;
}

/** A soft-deleted node as returned by the filex trash listing endpoint. */
export interface TrashEntry {
  id: number;
  storage_id: number;
  storage_name?: string;
  path: string;
  name: string;
  size: number;
  mime?: string;
  deleted_at: string;
  ttl_days?: number | null;
  /** Who put it in the Trash; every key absent when nobody is named. */
  deleted_by_id?: number;
  deleted_by_name?: string;
  /** The asker's own delete ("You"). */
  deleted_by_self?: boolean;
  /** One of the asker's own drafts (#71), discarded: it came from Drafts,
   *  and Restore puts it back there. `path` is then just its name. */
  draft?: boolean;
}

/** One storage's part of the caller's trash, as the server counts it: what
 *  that storage's virtual `.trash` row shows. */
export interface TrashStorageSummary {
  storage_id: number;
  storage_name?: string;
  count: number;
  bytes: number;
  newest_deleted_at: string | null;
}

/** One page of the trash listing, and the server's totals for ALL of it.
 *  ⚠ `total`, `total_bytes` and `storages` count every entry the caller may
 *  see, not the page: the size and the count a screen shows come from here,
 *  never from summing the rows it has loaded (0.54, finding D1). */
export interface TrashPage {
  entries: TrashEntry[];
  total: number;
  total_bytes?: number;
  newest_deleted_at?: string | null;
  storages?: TrashStorageSummary[];
  /** How much the trash holds, said by the server in the screen's language. */
  summary?: string;
  limit?: number;
  offset?: number;
}
