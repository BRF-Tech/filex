/**
 * useFileApi — backend wrapper for the manager + ancillary endpoints.
 *
 * Two URL strategies, picked at construction time:
 *
 *   1. NEW (RESTful): caller passes `apiBase: 'https://files.example.com'`.
 *      The manager endpoint becomes `${apiBase}/api/files/manager` and
 *      every action uses `?action=…&path=…` as a query parameter (still
 *      Vuefinder-compatible — the same `?q=…` convention is accepted by
 *      the new Go backend, but `action` is the canonical name in v0.1+).
 *
 *   2. LEGACY (Vuefinder-compat): caller passes `endpoint:
 *      '/api/files/manager'` (and the rest of the per-route fields).
 *      Used by `@brftech/file-explorer` 0.1.0 embedders that have a
 *      Laravel/Filament backend already.
 *
 * Per-route fields (`uploadBegin`, `shareCreate`, …) ALWAYS win over
 * the auto-derived `apiBase` URL — lets the caller mix and match.
 *
 * Auth normalisation is centralised here. The component code never
 * thinks about CSRF vs Bearer vs Basic — it just calls `index(path)`.
 */

import type { RekeyTransport } from '../lib/coeditRekey';
import type { StorageInfo } from '../lib/catalogCoverage';
import type { EncryptedKind } from '../lib/encryptedRow';
import type { MeasuredDrive } from '../lib/storageLine';
import type { ExplorerConfig, AuthConfig, EndpointMap, LocaleCode, SearchAccount } from '../types/ExplorerConfig';
import type { CsvDeclaration, LicenseInfo } from '@brftech/filex-app-ui/protocol';
import { resolveLocale } from '../locales/resolve';
import { listingAddress } from '../lib/internalPaths';
import { serverLimit, takeServerRules } from '../lib/serverRules';
import { takeAiSearch } from '../lib/aiSearch';
import { draftsClient, type DraftDto } from '../lib/drafts';
import { csvDeclarationQuery } from '../lib/textDialect';
import { isPdfPath, pdfPreviewAddress, PDF_PREVIEW_ROUTE } from '../lib/pdfPreview';
import { localeTag } from './useLocale';
import { networkFailure, requestFailure } from '../lib/errorWords';
import { declaredDigest, HASHED_FILE_MAX } from '../lib/partDigest';
// ⚠ The same folding rule the web app's axios layer applies, applied by the
// request layer an EMBED uses — one notice for a connection that is down, and
// no surface-specific copy of the decision (lib/connection).
import { kindOfMethod, noteRequestFailed, noteRequestSucceeded } from '../lib/connection';
import { noteServerBuild } from '../lib/serverBuild';
import type {
  FileNode,
  ShareInfo,
  UploadLimits,
  Capabilities,
  ArchiveEntry,
  ArchiveCreateFormat,
  TrashPage,
  E2eAnswer,
  E2eRequestKind,
  E2eRequestDto,
} from '../types/FileNode';
import type {
  PluginActionsResponse,
  PluginRunResult,
  PluginSurface,
  PluginUsersResponse,
  PluginViewEventBody,
} from '../types/Plugins';

/** Server-side PendingOp DTO (mirror of Modules\FishApp\Models\PendingOp::toApiArray). */
export interface PendingOpDto {
  id: number;
  op_type: 'copy' | 'move' | 'delete' | 'rename' | 'rename-batch' | 'restore' | 'archive-create' | 'archive-extract';
  status: 'pending' | 'running' | 'cancelling' | 'done' | 'error' | 'cancelled';
  progress_total: number;
  progress_done: number;
  target_path: string | null;
  source_dir: string | null;
  source_count: number;
  error_message: string | null;
  cancellable: boolean;
  started_at: string | null;
  finished_at: string | null;
  created_at: string | null;
}

/**
 * A batch restore or permanent delete of trash entries, as the server answers
 * it: how many went (or, `queued`, are on their way as `ops`), how many did
 * not, why the first of those did not, and `summary`, the server's sentence
 * for all of it in the screen's language — what the explorer shows.
 */
export interface TrashBatchAnswer {
  done: number;
  failed: number;
  reason_code?: 'exists' | 'not_found' | 'forbidden' | 'protected' | 'key_replaced' | 'failed';
  /** The entries a restore found their place taken for. */
  taken?: string[];
  queued?: boolean;
  ops?: PendingOpDto[];
  summary: string;
}

/** How a bulk rename makes its names. The server makes them, for the preview
 *  and for the rename (docs/API.md, "Bulk rename"). */
export interface RenameRule {
  mode: 'number' | 'replace' | 'date';
  name?: string;
  start?: number;
  digits?: number;
  find?: string;
  replace?: string;
  match_case?: boolean;
  extension?: boolean;
  date?: 'modified' | 'today';
  position?: 'before' | 'after';
  format?: 'iso' | 'compact' | 'dmy';
}

export interface RenamePreviewItem {
  path: string;
  name: string;
  new_name: string;
  dir?: boolean;
  /** False: the rule leaves this item as it is. */
  changed: boolean;
  /** Why it cannot have the new name: a code, and the server's sentence. */
  problem?: string;
  problem_text?: string;
}

export interface RenamePreview {
  items: RenamePreviewItem[];
  changed: number;
  problems: number;
  /** Names this preview; the rename sends it back. */
  plan: string;
}

/** "Empty trash" asked as a dry run: what it would delete, and the
 *  confirmation's sentence. */
export interface TrashEmptyPreview {
  dry_run: true;
  count: number;
  bytes: number;
  summary: string;
}

/** Answer to `?action=newfile` — where the new document actually landed. */
/**
 * A New document name, checked by the server without anything being written
 * (`?action=newfile` with `dry_run`, #211 audit B18): the name the create
 * would write, whether something already holds it, and the first free
 * `name (n).ext` beside it - the server's own existence check and numbering,
 * not a lower-cased copy in the browser.
 */
export interface NewFileCheck {
  dry_run: boolean;
  path: string;
  name: string;
  taken: boolean;
  /** `NAME_TAKEN` when taken. */
  code?: string;
  /** The first free name beside a taken one; absent when there is none. */
  suggested?: string;
}

export interface NewFileResponse {
  /** Adapter-qualified path, ready to hand to the viewer. */
  path: string;
  /** Made from an app's row (`new_documents`): the view that opens it. Set
   *  by the New document dialog, not by the server. */
  app?: { plugin: string; view: string };
  /** Final basename, which may have gained the extension server-side. */
  name: string;
  /** The TYPE the bytes were made from (a `newdoc_types` key) — not the
   *  extension of `name`, which since #56 may have none (`LICENSE`). The
   *  explorer opens the new file as this type. */
  ext: string;
  size: number;
  mime: string;
  /** Drafts (issue #71): set when the document was made as a DRAFT — then
   *  `path` is the draft's, in the person's drafts area, and nothing is at
   *  the destination yet (lib/drafts). */
  draft?: DraftDto;
}

export interface ManagerResponse {
  adapter: string;
  storages: string[];
  dirname: string;
  read_only: boolean;
  /** RBAC effective level for the current user on this directory ('' when ACL
   *  is not enforced on the storage). Gates the folder-level write actions. */
  perm?: 'none' | 'viewer' | 'editor' | 'owner';
  /* wiring:e2 — E2E-encrypted folder awareness: `e2e` is true when the listed
   * dir IS an encrypted root; `e2e_root` is the adapter-qualified path of the
   * nearest encrypted root covering this dir (set for the root itself AND for
   * every subfolder inside the subtree). Absent on plain folders / old
   * backends — consumers must stay undefined-safe. */
  e2e?: boolean;
  e2e_root?: string;
  /** The server could not tell whether this folder is in an encrypted one. */
  e2e_unknown?: boolean;
  /* wiring:e2 vault — the vault folder the listed dir is in or is
   * (docs/E2E-VAULT-FORMAT.md). Its listing on the server is the vault's
   * layout (`v/`, packs, index files), never rows to show. */
  e2e_vault_root?: string;
  files: FileNode[];
  /** `action=search` only: more rows matched than came back — the index
   *  filled its page, or the index-less fallback filled its window — so the
   *  list is not the whole answer. Absent on other actions and on servers
   *  older than the flag. */
  truncated?: boolean;
  /** Every storage the caller can open, with how much of it the catalog
   *  covers (`coverage`, absent when all of it — lib/catalogCoverage). Absent
   *  on servers older than the lazy catalog. */
  storage_info?: StorageInfo[];
}

/** A single ACL grant row (RBAC permissions panel): to one person, or — with
 *  `kind: 'group'` — to a group, every member of which holds it. A group's
 *  grant has its own id space (change it with the *GroupPermission calls). */
export interface Grant {
  id: number;
  storage_id: number;
  path_prefix: string;
  /** "user" or "group"; absent from servers older than groups (a person). */
  kind?: 'user' | 'group';
  user_id?: number;
  group_id?: number;
  group_name?: string;
  level: 'viewer' | 'editor' | 'owner';
  user_email?: string;
  user_display_name?: string;
  /** The person as every screen names them (server model.PersonLabel). */
  user_name?: string;
  inherited?: boolean;
}

/** surucu:d1 — `GET /api/files/quota/me` (quota.Snapshot). */
export interface QuotaSnapshot {
  used_bytes: number;
  quota_bytes: number;
  tenant?: { used_bytes: number; pending_bytes: number; quota_bytes: number };
  percent_used: number;
  unlimited: boolean;
}

export interface PermissionsResponse {
  path: string;
  storage_rbac: boolean;
  direct: Grant[];
  inherited: Grant[];
  effective: string;
}

export interface ResolveEmailResponse {
  found: boolean;
  user?: { id: number; email: string; display_name: string; username?: string; role: string };
}

export interface UserSuggestion {
  id: number;
  email: string;
  display_name: string;
  username?: string;
  role: string;
}

/* === koru:k1 — version history (inspector panel) === */

/** Mirrors backend `model.NodeVersion` (GET /api/files/versions?node_id=…). */
/** A lock on a file, as `GET /api/files/locks` says it. */
export interface FileLockInfo {
  name: string;
  since: string;
  mine: boolean;
  /** The caller may end it: the holder, the file's owner, an administrator. */
  may_break?: boolean;
  /** The server's sentence, in the reader's language. */
  message?: string;
}

export interface NodeVersion {
  id: number;
  node_id: number;
  version_n: number;
  storage_key?: string;
  size: number;
  etag?: string;
  sha256?: string;
  created_at: string;
}
/** A file's versions, newest first, and what a restore does with the content
 *  it replaces: `restoreSavesCurrent` is true when the server keeps it by
 *  itself, so there is nothing to ask. Unset on an older server. */
export type VersionList = NodeVersion[] & { restoreSavesCurrent?: boolean };
export interface UserSearchResponse {
  users: UserSuggestion[];
}

/** A group the caller could share with (GET /api/files/permissions/groups). */
export interface GroupSuggestion {
  id: number;
  name: string;
  description?: string;
}

/* === calisma:d3 — node comments (inspector panel) === */

/** Mirrors backend `model.NodeComment` (GET /api/files/comments?node_id=…). */
export interface NodeComment {
  id: number;
  node_id: number;
  user_id: number;
  body: string;
  created_at: string;
  updated_at?: string;
  /** Joined author display name (email fallback), filled by the backend. */
  author_name?: string;
  /** Whether the CURRENT caller may delete this row (author or admin). */
  can_delete?: boolean;
}
/* === /calisma:d3 === */

export interface InviteResponse {
  mode: 'granted' | 'user_created' | 'shared';
  user_id?: number;
  url?: string;
  temp_password?: string;
  emailed: boolean;
}

/** POST /api/files/permissions/share-mail's answer. */
export interface ShareMailResult {
  emailed: boolean;
  sent?: string[];
  failed?: string[];
  /** The link has a PIN the mail leaves out: the sender gives it separately. */
  pin_withheld?: boolean;
  /** The server's sentence for the composer, in their language. */
  message?: string;
}

/* === bul:s3 — global search (GET /api/files/search) === */

/** `meaning` is the AI search, offered only where the server says so
 *  (`capabilities.ai_search`, lib/aiSearch). */
export type GlobalSearchScope = 'name' | 'content' | 'all' | 'meaning';

/**
 * One hit from the dedicated files-search endpoint. The backend returns raw
 * node rows (`{results: [...]}`), so `path` is the IN-STORAGE relative path
 * (no `adapter://` prefix) and the storage comes back as a numeric
 * `storage_id`. `snippet`/`matched` are the v0.2 "Bul" contract additions —
 * older backends simply omit them, so every consumer must stay
 * undefined-safe.
 */
export interface GlobalSearchHit {
  id?: number;
  storage_id?: number;
  name?: string;
  path?: string;
  /** `file` | `dir` (backend NodeType). */
  type?: string;
  size?: number;
  mime?: string;
  /** Plain-text content snippet; matches wrapped in «» (never HTML). */
  snippet?: string;
  /** Where the hit matched: name | content | both, or meaning. */
  matched?: 'name' | 'content' | 'both' | 'meaning';
  /** Drive NAME the hit lives on (the server fills it; older ones did not). */
  storage?: string;
  /** #189 (0.55) - a file hit inside a vault (`vault`) or another end-to-end
   *  encrypted folder (`folder`), or a single encrypted file (`file`, a
   *  `.fxe`), as the server stamps it; absent otherwise. */
  encrypted?: EncryptedKind;
  /**
   * #47 — which signed-in account the hit came from. Never on the wire: the
   * explorer stamps it when the host searches several accounts
   * (`ExplorerConfig.accountSearch`). Absent = this mount's own account, with
   * no other account in play.
   */
  account?: SearchAccount;
  [k: string]: unknown;
}

/**
 * Resolve a Vuefinder-compatible endpoint map from the user's config.
 * Either `apiBase` is set (auto-derive everything) or each route is
 * supplied explicitly (legacy). Mixed mode works too — explicit fields
 * trump the derived URL.
 */
export function resolveEndpoints(config: ExplorerConfig): EndpointMap {
  // `apiBase: ''` (empty string) is a *valid* relative-root prefix —
  // it produces URLs like `/api/files/copy`. Treat only `undefined`
  // as "no apiBase, legacy explicit-only mode". Falsy boolean checks
  // would silently drop relative-root callers and leave every derived
  // endpoint null → "endpoint not configured" UI dead-ends.
  const base =
    config.apiBase != null ? config.apiBase.replace(/\/+$/, '') : null;

  function derive(path: string | undefined, autoSegment: string): string | null {
    if (path) return path;
    if (base === null) return null;
    return `${base}${autoSegment}`;
  }

  // Manager URL is mandatory — pick the explicit `endpoint` first, then
  // fall back to `${apiBase}/api/files/manager`.
  const manager =
    config.endpoint ??
    (base !== null ? `${base}/api/files/manager` : null);

  if (!manager) {
    throw new Error(
      "[@brftech/filex-core] config requires either `apiBase` or `endpoint`",
    );
  }

  return {
    manager,
    // Staged (chunked + resumable) uploads — what useUploadChunked speaks on
    // every driver. The {id} routes are derived from this one.
    uploadBegin: derive(config.uploadBegin, '/api/files/upload/begin'),
    shareCreate: derive(config.shareCreate, '/api/files/share'),
    shareList: derive(config.shareList, '/api/files/share'),
    shareDelete: derive(config.shareDelete, '/api/files/share/{uuid}'),
    shortLinks: derive(config.shortLinks, '/api/files/short-links'),
    limits: derive(config.limits, '/api/files/limits'),
    capabilities: derive(config.capabilities, '/api/files/capabilities'),
    pdfPreview: derive(config.pdfPreview, PDF_PREVIEW_ROUTE),
    me: derive(config.me, '/api/auth/me'),
    archiveList: derive(config.archiveList, '/api/files/archive/list'),
    archiveExtract: derive(config.archiveExtract, '/api/files/archive/extract'),
    archiveCreate: derive(config.archiveCreate, '/api/files/archive/create'),
    archiveAdd: derive(config.archiveAdd, '/api/files/archive/add'),
    copy: derive(config.copy, '/api/files/copy'),
    moveAsync: derive(config.moveAsync, '/api/files/move'),
    deleteAsync: derive(config.deleteAsync, '/api/files/delete'),
    opsList: derive(config.opsList, '/api/files/ops'),
    opsShow: derive(config.opsShow, '/api/files/ops/{id}'),
    onlyOfficeConfig: derive(config.onlyOfficeConfig, '/api/files/onlyoffice/config'),
    saveText: derive(config.saveText, '/api/files/save-text'),
    restore: derive(config.restore, '/api/files/restore'),
    // filex trash: list soft-deleted nodes + restore one by node id.
    trashList: derive(config.trashList, '/api/files/manager/trash'),
    trashRestore: derive(config.trashRestore, '/api/files/manager/restore'),
    /* An operator's "Delete permanently" of one trash entry (`{id}`). */
    trashPurge: derive(config.trashPurge, '/api/admin/trash/{id}'),
    /* An operator's permanent delete of a selection, in one request. */
    trashPurgeBatch: derive(config.trashPurgeBatch, '/api/admin/trash/purge'),
    /* An operator's "Empty trash": POST starts it, GET follows it,
       `/preview` counts what it would delete. */
    trashEmpty: derive(config.trashEmpty, '/api/admin/trash/empty'),
    /* An operator's hard delete of one version (`{id}`). */
    versionPurge: derive(config.versionPurge, '/api/admin/versions/{id}'),
    /* wiring:e2 — escrow proof-of-possession, then the owner is told. */
    e2eEscrowChallenge: derive(config.e2eEscrowChallenge, '/api/files/e2e/escrow/challenge'),
    e2eEscrowUsed: derive(config.e2eEscrowUsed, '/api/files/e2e/escrow/used'),
    /* wiring:e2 convert — after a folder is encrypted in place. */
    e2eCleanup: derive(config.e2eCleanup, '/api/files/e2e/cleanup'),
    e2ePurgeOriginal: derive(config.e2ePurgeOriginal, '/api/files/e2e/purge-original'),
    /* wiring:e2 policy — may this account encrypt here, and asking for it. */
    e2eAllowed: derive(config.e2eAllowed, '/api/files/e2e/allowed'),
    e2eRequests: derive(config.e2eRequests, '/api/files/e2e/requests'),
    /* App plugins — docs/APP-PLUGINS-API.md. */
    pluginActions: derive(config.pluginActions, '/api/files/plugins/actions'),
    pluginActionRun: derive(config.pluginActionRun, '/api/files/plugins/actions/{plugin}/{action}/run'),
    pluginView: derive(config.pluginView, '/api/files/plugins/views/{plugin}/{view}'),
    pluginViewEvent: derive(config.pluginViewEvent, '/api/files/plugins/views/{plugin}/{view}/event'),
    pluginUsers: derive(config.pluginUsers, '/api/files/plugins/users'),
    opsCancel: derive(config.opsCancel, '/api/files/ops/{id}/cancel'),
    /* v4 — an app's own interface (AppFrame): its module, and its saves. */
    pluginUICall: derive(config.pluginUICall, '/api/files/plugins/ui/{plugin}/{view}/call'),
    pluginUISave: derive(config.pluginUISave, '/api/files/plugins/ui/{plugin}/{view}/save'),
    /* 0.54 - what an interface reads of its file, checked by the server (#211). */
    pluginUIRead: derive(config.pluginUIRead, '/api/files/plugins/ui/{plugin}/{view}/read'),
    /* 0.56 - editing together (files:co-edit): the relay's routes (#189). */
    pluginUICoEdit: derive(config.pluginUICoEdit, '/api/files/plugins/ui/{plugin}/{view}/coedit'),
    /* #630 - editing a text together, without an app. */
    coedit: derive(config.coedit, '/api/files/coedit'),
    /* 0.52.0 - a paid app's license, as the app itself reads it (fx.license.get()). */
    pluginLicense: derive(config.pluginLicense, '/api/files/plugins/license/{plugin}'),
  };
}

/** wiring:e2 policy — the answers the server gives; any other word (a newer
 *  server's) reads as `allowed`, and the server still decides. */
const E2E_ANSWERS: readonly E2eAnswer[] = ['allowed', 'request', 'denied'];

function asE2eAnswer(v: unknown): E2eAnswer {
  return typeof v === 'string' && (E2E_ANSWERS as readonly string[]).includes(v) ? (v as E2eAnswer) : 'allowed';
}

/**
 * Resolve a possibly-async bearer token to a string. Caller passes
 * `auth.token` here so the auth header is fresh on every request.
 */
async function resolveToken(t: string | (() => string | Promise<string>)): Promise<string> {
  if (typeof t === 'function') {
    const out = t();
    return out instanceof Promise ? await out : out;
  }
  return t;
}

/**
 * Normalise the legacy `{type: 'bearer'}` shape to the modern
 * `{kind: 'bearer'}` discriminator. Lets us write a single auth-header
 * builder downstream.
 */
function normalizeAuth(auth: AuthConfig | undefined): { kind: 'bearer'; token: string | (() => string | Promise<string>) }
  | { kind: 'csrf'; csrf: string }
  | { kind: 'basic'; user: string; pass: string }
  | { kind: 'none' } {
  if (!auth) return { kind: 'none' };
  if ('kind' in auth) return auth;
  // Legacy shape — translate.
  if (auth.type === 'bearer') return { kind: 'bearer', token: auth.token };
  if (auth.type === 'csrf') return { kind: 'csrf', csrf: auth.csrf };
  return { kind: 'none' };
}

/** One chunk of an app interface's save, for a server that publishes no
 *  `limits.app_ui_save_chunk_bytes` (older than 0.54). The server's own number
 *  wins when it says one (handlers/app_ui_chunks.go `uiChunkMax`); this one is
 *  held to it by a drift test (web/tests/lib/serverRuleVectors.test.ts). */
export const UI_SAVE_CHUNK = 8 << 20;

export interface FileApiOptions {
  /**
   * The language on SCREEN, when the host of this client knows it better than
   * `config.locale` - the explorer, whose language may come from the account,
   * an embed's own Language pick or the browser (lib/explorerLocale). Every
   * request's `Accept-Language`, the `lang=` of an app call and the words of a
   * refusal follow it. Absent: `config.locale`, as before.
   */
  screenLocale?: () => LocaleCode;
}

export function useFileApi(config: ExplorerConfig, options: FileApiOptions = {}) {
  const endpoints = resolveEndpoints(config);
  const authConf = normalizeAuth(config.auth);

  /**
   * Last bearer value a function-token actually produced.
   *
   * ⚠ Exists for `authHeadersSync` only. A function token is resolved
   * asynchronously (the desktop app fetches it from the main process per
   * call), and a synchronous caller cannot wait for that — before this cache
   * it simply emitted NO Authorization header, so the request went out
   * anonymous and came back 401. Remembering the last value turns "no
   * credential at all" into "the credential we last held", which is the
   * difference between a dead feature and a stale-token retry.
   */
  let lastBearer: string | null = null;

  async function authHeaders(extra: Record<string, string> = {}): Promise<Record<string, string>> {
    const h: Record<string, string> = { Accept: 'application/json', ...extra };
    if (authConf.kind === 'bearer') {
      const token = await resolveToken(authConf.token);
      if (token) {
        h.Authorization = `Bearer ${token}`;
        lastBearer = token;
      }
    } else if (authConf.kind === 'csrf') {
      h['X-CSRF-TOKEN'] = authConf.csrf;
      h['X-Requested-With'] = 'XMLHttpRequest';
    } else if (authConf.kind === 'basic') {
      const creds = btoa(`${authConf.user}:${authConf.pass}`);
      h.Authorization = `Basic ${creds}`;
    }
    return h;
  }

  /**
   * Sync auth-header builder for the few callers that genuinely cannot await
   * (XMLHttpRequest's `setRequestHeader` loop).
   *
   * ⚠ Prefer `authHeaders()`. A function token can only be *resolved*
   * asynchronously, so this returns the last value one produced — which is
   * nothing at all until the first async call has run. Measured on 2026-08-10
   * in the desktop app: the OnlyOffice config POST, the starred list and the
   * recently-opened POST all went out with no Authorization header and came
   * back 401, because every one of them reached the API through this function.
   */
  function authHeadersSync(extra: Record<string, string> = {}): Record<string, string> {
    const h: Record<string, string> = { Accept: 'application/json', ...extra };
    if (authConf.kind === 'bearer') {
      const token = typeof authConf.token === 'string' ? authConf.token : lastBearer;
      if (token) h.Authorization = `Bearer ${token}`;
    } else if (authConf.kind === 'csrf') {
      h['X-CSRF-TOKEN'] = authConf.csrf;
      h['X-Requested-With'] = 'XMLHttpRequest';
    } else if (authConf.kind === 'basic') {
      const creds = btoa(`${authConf.user}:${authConf.pass}`);
      h.Authorization = `Basic ${creds}`;
    }
    return h;
  }

  function credentialsMode(): RequestCredentials {
    return authConf.kind === 'csrf' ? 'include' : 'same-origin';
  }

  /* ⚠⚠ Every refusal this client meets is said by lib/errorWords — ONE table
     of status words and refusal codes for every screen (a read-only drive,
     a missing encryption key, a quota, the statuses). It used to live here
     as an inline table and was copied, differently, into each component that
     called `fetch` itself; those printed "save failed: 500 {…}" and
     "Config fetch 503: {…}". The raw body rides along as `.detail`, for an
     administrator's second line and for `lockedRefusal`, never the sentence. */
  const lang = (): LocaleCode => options.screenLocale?.() ?? resolveLocale(config.locale);

  async function jsonFetch<T>(url: string, init: RequestInit = {}): Promise<T> {
    const res = await rawRequest(url, init);
    if (!res.ok) {
      const text = await res.text().catch(() => '');
      throw requestFailure(res.status, text, lang());
    }
    // ⚠⚠ A 204 carries NO BODY, and several endpoints answer with one (every
    // delete does). Parsing it throws "Unexpected end of JSON input" AFTER the
    // server has already done the work, so the caller reports a failure for an
    // operation that succeeded — measured 2026-08-16 in a browser: revoking an
    // S3 access key deleted it on the server and left it on screen with an
    // error under it, which invites the user to trust a credential that is
    // gone. An empty success is a success.
    if (res.status === 204 || res.status === 205) return undefined as T;
    const body = await res.text();
    if (!body) return undefined as T;
    return JSON.parse(body) as T;
  }

  /**
   * One request with this client's credentials and language, answered as the
   * Response itself — for a caller that reads a refusal's body as an ANSWER
   * (a draft saved beside a taken name is a question, not a failure:
   * lib/drafts). Every other caller wants jsonFetch.
   */
  async function rawRequest(url: string, init: RequestInit = {}): Promise<Response> {
    const headers = {
      // ⚠⚠ The language on SCREEN, not the one the browser was installed in.
      // Everything the server writes for a person — a plugin's surface, the
      // labels inside it, the message on a queued job — is rendered with the
      // request's `Accept-Language`. Chrome sends `en-US` whatever filex is
      // set to, so a Turkish window asked a signing wizard for its screens
      // and got "Identity" and an English help line in the middle of Turkish
      // ones. The window's own language is the only right answer here.
      'Accept-Language': localeTag(lang()),
      ...(await authHeaders()),
      ...((init.headers as Record<string, string> | undefined) ?? {}),
    };
    let res: Response;
    try {
      res = await fetch(url, {
        ...init,
        headers,
        credentials: credentialsMode(),
      });
    } catch (e) {
      // An abort is the caller's own decision — handed back untouched, callers
      // branch on `name === 'AbortError'`.
      if ((e as Error)?.name === 'AbortError') throw e;
      // No answer at all: said as a network failure, not as the browser's
      // "TypeError: Failed to fetch".
      // ⚠ Told to the shared notice as well, so an embedded explorer folds a
      // storm of failed listings and thumbnails the same way the panel does
      // - with the error, so a request dropped because the page is being
      // left raises nothing (lib/connection, task #260).
      noteRequestFailed(kindOfMethod(init.method), Date.now(), e);
      throw networkFailure(lang(), e);
    }
    // Any answer — a 404 and a 500 included — means the connection is not
    // what is wrong, and the shared notice must not keep saying it is.
    noteRequestSucceeded();
    // …and it says which filex the server is now (lib/serverBuild).
    noteServerBuild((name) => res.headers?.get?.(name));
    return res;
  }

  // --------------------------------------------------------------------
  // Drafts (issue #71) — a new document until its first save. Derived from
  // the manager endpoint like permissions/versions, so an embed's proxy that
  // forwards /api/files/* reaches it. The calls are lib/drafts', which the
  // viewer uses too; this only hands it this client's credentials.
  // --------------------------------------------------------------------
  const draftsBase = endpoints.manager.replace(/\/manager(\?.*)?$/, '/drafts');
  const drafts = draftsClient(draftsBase, {
    request: rawRequest,
    get locale() {
      return lang();
    },
  });

  // --------------------------------------------------------------------
  // Permissions (RBAC) — derived from the manager endpoint by swapping the
  // trailing `/manager` for `/permissions`. Owner/admin only (backend gated).
  // --------------------------------------------------------------------
  function permissionsUrl(sub = ''): string {
    const base = endpoints.manager.replace(/\/manager(\?.*)?$/, '/permissions');
    return base + sub;
  }
  async function listPermissions(path: string): Promise<PermissionsResponse> {
    return jsonFetch<PermissionsResponse>(permissionsUrl() + '?path=' + encodeURIComponent(path));
  }
  async function resolveEmail(email: string): Promise<ResolveEmailResponse> {
    return jsonFetch<ResolveEmailResponse>(permissionsUrl('/resolve') + '?email=' + encodeURIComponent(email));
  }
  async function searchUsers(q: string): Promise<UserSearchResponse> {
    return jsonFetch<UserSearchResponse>(permissionsUrl('/users') + '?q=' + encodeURIComponent(q));
  }
  /** Groups matching q; an empty list from a server without groups. */
  async function searchGroups(q: string): Promise<{ groups: GroupSuggestion[] }> {
    try {
      return await jsonFetch<{ groups: GroupSuggestion[] }>(permissionsUrl('/groups') + '?q=' + encodeURIComponent(q));
    } catch {
      return { groups: [] };
    }
  }
  async function updateGroupPermission(id: number, level: string): Promise<unknown> {
    return jsonFetch(permissionsUrl('/groups/' + id), { method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ level }) });
  }
  async function deleteGroupPermission(id: number): Promise<unknown> {
    return jsonFetch(permissionsUrl('/groups/' + id), { method: 'DELETE' });
  }
  // ⚠ No `is_dir`: whether a grant is a folder's is the item's fact, and the
  // server reads it from its catalogue (C11a, 0.54).
  async function addPermission(body: { path: string; user_id?: number; group_id?: number; level: string }): Promise<unknown> {
    return jsonFetch(permissionsUrl(), { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  }
  async function updatePermission(id: number, level: string): Promise<unknown> {
    return jsonFetch(permissionsUrl('/' + id), { method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ level }) });
  }
  async function deletePermission(id: number): Promise<unknown> {
    return jsonFetch(permissionsUrl('/' + id), { method: 'DELETE' });
  }
  async function invitePermission(body: { path: string; email: string; level: string; create_user?: boolean; role?: string; locale?: string }): Promise<InviteResponse> {
    return jsonFetch<InviteResponse>(permissionsUrl('/invite'), { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  }
  /**
   * E-mail a link this person made. ⚠ Only the link's TOKEN, the addresses
   * and the language travel: the server writes the whole message from the
   * link itself (its address, expiry, the item's name, kind and size, a file
   * request's limits) and never mails a PIN (C2, 0.54). `message` is the
   * server's sentence for the composer, in their language.
   */
  async function shareMail(body: { share: string; emails: string[]; locale?: string }): Promise<ShareMailResult> {
    return jsonFetch<ShareMailResult>(permissionsUrl('/share-mail'), { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  }
  /**
   * The short address a link already has (filex 0.60), "" for none. `share`
   * is the link's token. Asked when the dialog shows a live link, so a short
   * address got earlier is the one shown again.
   */
  async function shortLinkOf(share: string): Promise<string> {
    return (await shortLinkState(share)).url;
  }
  /**
   * shortLinkOf, and the app's word on whether this person may give a new
   * short address of the link a code of their own (`own_code`, 0.64.0;
   * false from an older server or an app that does not take codes).
   */
  async function shortLinkState(share: string): Promise<{ url: string; ownCode: boolean }> {
    if (!endpoints.shortLinks) return { url: '', ownCode: false };
    const r = await jsonFetch<{ url?: string; own_code?: boolean } | undefined>(endpoints.shortLinks + '?' + new URLSearchParams({ share }).toString());
    return { url: r?.url ?? '', ownCode: r?.own_code === true };
  }
  /**
   * Ask the link-shortener app for a short address of one of this person's
   * links; `code` is the person's own for it (0.64.0), sent only when given.
   * ⚠ The answer is the URL as the server built it (percent-encoded): that
   * is what is copied and mailed; a screen shows it decoded
   * (lib/shortLink displayLink).
   */
  async function shortenLink(share: string, code?: string): Promise<string> {
    if (!endpoints.shortLinks) throw new Error('shortLinks endpoint not configured');
    const r = await jsonFetch<{ url?: string }>(endpoints.shortLinks, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(code ? { share, code } : { share }),
    });
    return r?.url ?? '';
  }
  /** The share mail's subject and body for a link, without sending it — what
   *  the OS share sheet is handed, so both say the same thing. */
  async function shareMessage(share: string, locale?: string): Promise<{ subject: string; body: string; pin_withheld?: boolean }> {
    const q = new URLSearchParams({ share });
    if (locale) q.set('lang', locale);
    return jsonFetch(permissionsUrl('/share-message') + '?' + q.toString());
  }

  // --------------------------------------------------------------------
  // Manager contract — supports both `?q=action` (legacy) and
  // `?action=action` (new) by emitting BOTH. Backends recognising one
  // ignore the other; new backends prefer `action`.
  // --------------------------------------------------------------------

  function qs(params: Record<string, string | number | boolean | undefined>): string {
    const sp = new URLSearchParams();
    for (const [k, v] of Object.entries(params)) {
      if (v === undefined || v === null) continue;
      sp.set(k, String(v));
    }
    return sp.toString();
  }

  function managerUrl(action: string, params: Record<string, string | number | boolean | undefined> = {}): string {
    const sep = endpoints.manager.includes('?') ? '&' : '?';
    return `${endpoints.manager}${sep}${qs({ q: action, action, ...params })}`;
  }

  // ⚠⚠ A listing of one of filex's own directories is answered with the
  // storage's root instead (lib/internalPaths → listingAddress). The server
  // refuses the trash/versions/thumbs trees outright, but it has to keep
  // serving `.filex-open` by exact path — every desktop release since 0.29.0
  // reads its working copies that way — so the explorer is the only place
  // that can tell "a person navigated here" from "the desktop is checking
  // its copy". The explorer arrives wherever the response's `dirname` says,
  // so a stale hash, an old tab or a notification from before this release
  // lands in the storage instead of in the machinery (measured 2026-09-21:
  // `#docs/.filex-open` opened a folder of working copies).
  async function index(path: string): Promise<ManagerResponse> {
    return jsonFetch<ManagerResponse>(managerUrl('index', { path: listingAddress(path) }));
  }

  /**
   * One file's row and what its folder's listing says of the folder
   * (`e2e_root`, `e2e_vault_root`, `perm`), without listing it. `files` is
   * empty when nothing is there.
   */
  async function fileRow(path: string): Promise<ManagerResponse> {
    return jsonFetch<ManagerResponse>(managerUrl('file', { path }));
  }

  /**
   * The manager's name search. `narrow` is the search's narrowing as the
   * server reads it (`type`, `modified_after`, `min_size`, `under`, `owner`,
   * `hidden`... - lib/advSearch `advFilterParams`), applied on the server
   * BEFORE its page is cut (task #207). Absent: the plain search.
   */
  async function search(path: string, filter: string, narrow?: Record<string, string>): Promise<ManagerResponse> {
    return jsonFetch<ManagerResponse>(managerUrl('search', { ...(narrow ?? {}), path: listingAddress(path), filter }));
  }

  /* === bul:s3 — global "search everywhere" ===
   * Derived from the manager endpoint by swapping `/manager` for `/search`
   * (same trick permissionsUrl uses), so embedded proxies that forward the
   * whole /api/files/* subtree keep working. Errors and legacy backends
   * degrade to an empty result list — the palette just shows nothing. */
  async function globalSearch(
    query: string,
    opts: { limit?: number; scope?: GlobalSearchScope; narrow?: Record<string, string> } = {},
  ): Promise<GlobalSearchHit[]> {
    return (await globalSearchPage(query, opts)).hits;
  }

  /**
   * `globalSearch` with what the server says about the answer: `truncated`
   * (more matched than came back) and `total` (how many matched - exact unless
   * truncated). The advanced dialog's count and the results strip read these
   * rather than guessing from the page length (task #207).
   */
  async function globalSearchPage(
    query: string,
    opts: { limit?: number; scope?: GlobalSearchScope; narrow?: Record<string, string> } = {},
  ): Promise<{ hits: GlobalSearchHit[]; truncated?: boolean; total?: number }> {
    const base = endpoints.manager.replace(/\/manager(\?.*)?$/, '/search');
    const sep = base.includes('?') ? '&' : '?';
    const url = `${base}${sep}${qs({ ...(opts.narrow ?? {}), q: query, limit: opts.limit, scope: opts.scope })}`;
    const data = await jsonFetch<{ results?: GlobalSearchHit[] | null; truncated?: boolean; total?: number }>(url);
    return {
      hits: Array.isArray(data?.results) ? data.results : [],
      truncated: typeof data?.truncated === 'boolean' ? data.truncated : undefined,
      total: typeof data?.total === 'number' ? data.total : undefined,
    };
  }

  /**
   * Which of `names` answer `q` by the SEARCH's own name rule - asked of the
   * server (`POST /api/files/search/match`), so "Filter in this folder" and
   * the search can never disagree about a name (task #207, audit D5). Answers
   * the matching indexes. `signal` lets the caller drop a question the person
   * has already typed past. Throws on failure (an abort included).
   */
  async function matchNames(q: string, names: string[], signal?: AbortSignal): Promise<number[]> {
    const url = endpoints.manager.replace(/\/manager(\?.*)?$/, '/search/match');
    const data = await jsonFetch<{ matches?: number[] | null }>(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ q, names }),
      signal,
    });
    return Array.isArray(data?.matches) ? data.matches : [];
  }

  /* === surucu:d1 — the signed-in person's storage line ==================
   * `GET /api/files/quota/me` → `{used_bytes, quota_bytes, percent_used,
   * unlimited}` (internal/quota/service.go `Snapshot`). Derived from the
   * manager endpoint the same way permissions and search are, so a proxy that
   * forwards /api/files/* keeps working.
   *
   * ⚠ PER-USER, never per-storage: usage is `SUM(nodes.size) WHERE owner_id=me`
   * and there is no per-provider quota. Anything labelling this figure with a
   * drive's name is describing a number the server did not send.
   *
   * ⚠ Returns null rather than throwing on ANY failure — a server without the
   * route (404), an app token with no person behind it (403) or an older build
   * must leave the panel exactly as it was, not put an error where a status
   * line goes.
   */
  async function quotaMe(): Promise<QuotaSnapshot | null> {
    const base = endpoints.manager.replace(/\/manager(\?.*)?$/, '/quota/me');
    try {
      const q = await jsonFetch<QuotaSnapshot>(base);
      return q && typeof q.used_bytes === 'number' ? q : null;
    } catch {
      return null;
    }
  }

  /**
   * `GET /api/files/quota/storages` → `{storages: [{name, used_bytes,
   * file_count, coverage?}]}` — how much of each drive the caller can open
   * (handlers/quota_storages.go, RBAC-filtered server-side: the folders they
   * were granted, or the whole drive when they can open its root). The storage line
   * asks for it when the host handed over no size for some drive — the
   * desktop app hands over names only (lib/storageLine).
   *
   * ⚠ Null on ANY failure, for the reason `quotaMe()` is: a server without the
   * route must leave the panel as it was.
   */
  async function storageUsage(): Promise<MeasuredDrive[] | null> {
    const base = endpoints.manager.replace(/\/manager(\?.*)?$/, '/quota/storages');
    try {
      const body = await jsonFetch<{ storages?: unknown }>(base);
      return Array.isArray(body?.storages) ? (body.storages as MeasuredDrive[]) : null;
    } catch {
      return null;
    }
  }

  /**
   * #162 - `GET /api/app-store` → `{visible, stores}`: whether the server shows
   * this person the store screen (handlers/app_store_view.go: the tenant's
   * setting, the person's role and groups; a browser session or the desktop
   * app's pairing, never another API key). The navigation panel's "App store"
   * row asks it (lib/appStoreRow).
   *
   * ⚠ Null on ANY failure, for the reason `quotaMe()` is: a server without the
   * route (older than 0.53) or a refusal leaves the panel as it was - no row.
   */
  async function appStoreStatus(): Promise<{ visible: boolean; stores: string[] } | null> {
    const root = endpoints.manager.replace(/\/api\/files\/manager(\?.*)?$/, '').replace(/\/$/, '');
    try {
      const body = await jsonFetch<{ visible?: unknown; stores?: unknown }>(`${root}/api/app-store`);
      return {
        visible: body?.visible === true,
        stores: Array.isArray(body?.stores) ? (body.stores as unknown[]).filter((x): x is string => typeof x === 'string') : [],
      };
    } catch {
      return null;
    }
  }

  async function subfolders(path: string): Promise<{ folders: FileNode[] }> {
    return jsonFetch<{ folders: FileNode[] }>(managerUrl('subfolders', { path }));
  }

  async function newFolder(path: string, name: string): Promise<ManagerResponse> {
    return jsonFetch<ManagerResponse>(managerUrl('newfolder'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path, name }),
    });
  }

  /**
   * Create an empty document of a known type in `path`.
   *
   * `type` is an extension from `capabilities.newdoc_types` — the registry the
   * SERVER compiled in, not a list the client keeps. That matters for the
   * office formats: a .docx is a ZIP of XML parts, so "create an empty file"
   * has to be answered by whoever holds the template bytes, and the client
   * cannot manufacture one.
   *
   * `name` may or may not already carry the extension; the server appends it
   * when it is missing. Throws on a name collision (409 NAME_TAKEN) — the
   * dialog warns first, but this is the check.
   *
   * `exactName` (#56): `name` is the WHOLE file name. A text type is then
   * created under exactly it — `LICENSE`, `Makefile`, `test.conf` — and only
   * a type whose editor needs its extension (`ext_required`: office,
   * diagrams) still gains it. A text type may not borrow such a type's
   * extension (`x.docx` as Plain text): 400 `EXT_NEEDS_TYPE`.
   */
  async function newFile(
    path: string,
    name: string,
    type: string,
    opts: { exactName?: boolean } = {},
  ): Promise<NewFileResponse> {
    return jsonFetch<NewFileResponse>(managerUrl('newfile'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(opts.exactName ? { path, name, type, exact_name: true } : { path, name, type }),
    });
  }

  /** Ask whether `name` is free in `path` for a new document of `type`,
   *  writing nothing (NewFileCheck). The name is the whole name, as the dialog
   *  sends it to `newFile` (`exactName`). */
  async function newFileCheck(path: string, name: string, type: string): Promise<NewFileCheck> {
    return jsonFetch<NewFileCheck>(managerUrl('newfile'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path, name, type, exact_name: true, dry_run: true }),
    });
  }

  async function rename(path: string, item: string, name: string): Promise<ManagerResponse> {
    return jsonFetch<ManagerResponse>(managerUrl('rename'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path, item, name }),
    });
  }

  /**
   * Rename as a job of the operations queue (`queued=1`), for a folder: on an
   * object store that is one request per object, longer than any proxy waits.
   * `op` is the job when the server queued it. An older server ignores
   * `queued` and renames inside the request, and answers the listing instead.
   * A refusal throws, as `rename` does.
   */
  async function renameQueued(path: string, item: string, name: string): Promise<{ op?: PendingOpDto }> {
    return jsonFetch<{ op?: PendingOpDto }>(managerUrl('rename', { queued: 1 }), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path, item, name }),
    });
  }

  function renamePost<T>(action: string, body: unknown): Promise<T> {
    return jsonFetch<T>(managerUrl(action), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
  }

  /** What `paths` would be called under `rule`, in the zone `tz`. */
  function renamePreview(paths: string[], rule: RenameRule, tz: string): Promise<RenamePreview> {
    return renamePost('rename-preview', { items: paths.map((path) => ({ path })), rule, tz });
  }

  /** The rename of a preview (`plan`), as one job of the operations queue. */
  function renameBatch(paths: string[], rule: RenameRule, tz: string, plan: string): Promise<{ op: PendingOpDto }> {
    return renamePost('rename-batch', { items: paths.map((path) => ({ path })), rule, tz, plan });
  }

  /** The names of a finished bulk rename put back, as another job. */
  function renameUndo(op: number): Promise<{ op: PendingOpDto }> {
    return renamePost('rename-undo', { op });
  }

  async function move(path: string, items: string[], target: string): Promise<ManagerResponse> {
    return jsonFetch<ManagerResponse>(managerUrl('move'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path, item: target, items: items.map((p) => ({ path: p })) }),
    });
  }

  async function deleteItems(path: string, items: string[]): Promise<ManagerResponse> {
    return jsonFetch<ManagerResponse>(managerUrl('delete'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path, items: items.map((p) => ({ path: p })) }),
    });
  }

  /**
   * Which of `permissions` the account holds on each of `items` — the
   * server's per-path answer for actions a role allows or denies only in some
   * folders. One list per item, in the order asked. Changes nothing.
   */
  async function allowedAt(items: string[], permissions: string[]): Promise<string[][]> {
    const out: string[][] = [];
    // The server takes at most 1000 paths per question.
    for (let i = 0; i < items.length; i += 1000) {
      const part = items.slice(i, i + 1000);
      const data = await jsonFetch<{ allowed?: string[][] }>(managerUrl('allowed'), {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ permissions, items: part.map((p) => ({ path: p })) }),
      });
      part.forEach((_, j) => out.push(data.allowed?.[j] ?? []));
    }
    return out;
  }

  /** Server-side recursive copy (async — returns a PendingOp). */
  async function copy(source: string[], target: string): Promise<{ op: PendingOpDto }> {
    if (!endpoints.copy) throw new Error('copy endpoint not configured');
    return jsonFetch(endpoints.copy, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ source, target }),
    });
  }

  /**
   * wiring:e2 names — copy or move ONE item into `target` under `name`, as one
   * step of the queue (the server makes the literal destination; a taken name
   * is refused, never suffixed). An encrypted-names folder needs it: a name is
   * sealed for the folder it is in, so an item crossing folders arrives under
   * a name sealed for its new folder, and nothing can stop between the move
   * and the rename.
   */
  async function transferNamed(
    kind: 'copy' | 'move',
    source: string,
    target: string,
    name: string,
    sourceDir?: string,
  ): Promise<{ op: PendingOpDto }> {
    const url = kind === 'copy' ? endpoints.copy : endpoints.moveAsync;
    if (!url) throw new Error(`${kind} endpoint not configured`);
    return jsonFetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ source: [source], target, name, ...(sourceDir ? { sourceDir } : {}) }),
    });
  }
  async function moveAsync(source: string[], target: string, sourceDir?: string): Promise<{ op: PendingOpDto }> {
    if (!endpoints.moveAsync) throw new Error('moveAsync endpoint not configured');
    return jsonFetch(endpoints.moveAsync, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ source, target, sourceDir }),
    });
  }

  async function deleteAsync(source: string[], sourceDir?: string): Promise<{ op: PendingOpDto }> {
    if (!endpoints.deleteAsync) throw new Error('deleteAsync endpoint not configured');
    return jsonFetch(endpoints.deleteAsync, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ source, sourceDir }),
    });
  }

  async function restore(source: string[]): Promise<{ ok: boolean; restored: number }> {
    if (!endpoints.restore) throw new Error('restore endpoint not configured');
    return jsonFetch(endpoints.restore, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ source }),
    });
  }

  /**
   * Restore trash entries by node id as jobs of the operations queue
   * (`queued=1`): one request for the whole selection, one job per storage.
   * Only for a server whose capabilities list `restore` under `queued`;
   * anything else restores the batch inside the request (restoreBatch).
   * `summary` is the server's sentence for what is on its way.
   */
  async function restoreQueued(ids: number[]): Promise<{ ops: PendingOpDto[]; summary: string }> {
    if (!endpoints.trashRestore) throw new Error('trashRestore endpoint not configured');
    const sep = endpoints.trashRestore.includes('?') ? '&' : '?';
    const res = await jsonFetch<{ ops?: PendingOpDto[]; summary?: string }>(
      withScreenLang(`${endpoints.trashRestore}${sep}queued=1`),
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ node_ids: ids }),
      },
    );
    return { ops: res.ops ?? [], summary: res.summary ?? '' };
  }

  /**
   * One page of the filex trash listing — soft-deleted nodes across (or, with
   * `storageName`, within) storages — and the server's totals for all of it
   * (`total`, `total_bytes`, `storages`, `summary`; see TrashPage).
   *
   * ⚠ The storage is named `storage=<adapter name>`, which the server reads
   * since 0.54: it read only `storage_id`, so a storage's `.trash` row summed
   * the newest 50 entries of every storage (finding D2).
   */
  async function listTrash(
    storageName?: string,
    page: { limit?: number; offset?: number } = {},
  ): Promise<TrashPage> {
    if (!endpoints.trashList) throw new Error('trashList endpoint not configured');
    const q: string[] = [];
    if (storageName) q.push(`storage=${encodeURIComponent(storageName)}`);
    if (page.limit) q.push(`limit=${page.limit}`);
    if (page.offset) q.push(`offset=${page.offset}`);
    const base = endpoints.trashList;
    const url = q.length ? `${base}${base.includes('?') ? '&' : '?'}${q.join('&')}` : base;
    return jsonFetch<TrashPage>(withScreenLang(url));
  }

  /**
   * Restores trash entries by node id in ONE request (`POST {node_ids}`): the
   * server restores each, inside the request, and answers how many came back,
   * how many did not and why — `{done, failed, reason_code, taken, summary}`,
   * `summary` being its sentence for all of it in the screen's language.
   *
   * ⚠ This was one request per entry, tallied and worded here (finding A15):
   * the server knows what happened and says it.
   */
  async function restoreBatch(ids: number[]): Promise<TrashBatchAnswer> {
    const url = endpoints.trashRestore;
    if (!url) throw new Error('trashRestore endpoint not configured');
    return jsonFetch<TrashBatchAnswer>(withScreenLang(url), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ node_ids: ids }),
    });
  }

  /**
   * Deletes several trash entries for good in ONE request (`POST
   * /api/admin/trash/purge {node_ids}`) — an operator's "Delete permanently"
   * of a selection. With `queued` (a server whose capabilities list `purge`
   * under `queued`) the server queues one job per storage and hands them back
   * as `ops`. The answer's `summary` says what was deleted (or is on its way)
   * and what was not and why; a refusal of the whole request throws, said in
   * the server's words (requestFailure).
   */
  async function purgeBatch(ids: number[], opts: { queued?: boolean } = {}): Promise<TrashBatchAnswer> {
    const base = endpoints.trashPurgeBatch;
    if (!base) throw new Error('trashPurgeBatch endpoint not configured');
    const url = opts.queued ? `${base}${base.includes('?') ? '&' : '?'}queued=1` : base;
    return jsonFetch<TrashBatchAnswer>(withScreenLang(url), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ node_ids: ids }),
    });
  }

  /**
   * What "Empty trash" would delete, nothing deleted (`GET <trashEmpty>/preview`):
   * the server's count over everything the purge reaches — other people's
   * deletes included — and its sentence for the confirmation.
   *
   * ⚠⚠ The confirmation counted the rows this explorer had loaded (the first
   * 50) while the purge took the whole trash (finding D1). It names this.
   */
  async function trashEmptyPreview(): Promise<TrashEmptyPreview> {
    const base = endpoints.trashEmpty;
    if (!base) throw new Error('trashEmpty endpoint not configured');
    return jsonFetch<TrashEmptyPreview>(withScreenLang(`${base.replace(/\/+$/, '')}/preview`));
  }

  /**
   * Deletes one trash entry for good (`DELETE /api/admin/trash/{id}`) — an
   * operator's "Delete permanently". With `queued` (a server whose
   * capabilities list `purge` under `queued`) it is a job of the operations
   * queue, handed back as `op`: a folder is purged one object and one row at a
   * time, which outlasts a request. A refusal throws, said in the server's
   * words (requestFailure).
   *
   * ⚠ Through jsonFetch like every other request: it was a raw `fetch` in the
   * explorer, and a refusal lost the server's reason there.
   */
  async function purgeTrash(id: number, opts: { queued?: boolean } = {}): Promise<{ op?: PendingOpDto }> {
    const tpl = endpoints.trashPurge;
    if (!tpl) throw new Error('trashPurge endpoint not configured');
    let url = tpl.replace('{id}', encodeURIComponent(String(id)));
    if (opts.queued) url += `${url.includes('?') ? '&' : '?'}queued=1`;
    const res = await jsonFetch<{ op?: PendingOpDto } | undefined>(url, { method: 'DELETE' });
    return res?.op ? { op: res.op } : {};
  }

  /**
   * Deletes one version for good (`DELETE /api/admin/versions/{id}`): the
   * row and the bytes it kept. An operator's action, like purgeTrash.
   */
  async function purgeVersion(id: number): Promise<void> {
    const tpl = endpoints.versionPurge;
    if (!tpl) throw new Error('versionPurge endpoint not configured');
    await jsonFetch(tpl.replace('{id}', encodeURIComponent(String(id))), { method: 'DELETE' });
  }

  /**
   * Legacy in-band multipart upload (small files / chunked endpoint
   * absent). XMLHttpRequest because fetch doesn't expose upload
   * progress on most browsers.
   */
  async function uploadMultipart(
    path: string,
    files: File[],
    onProgress?: (p: number) => void,
    /** Extra form fields: `expect` (the precondition "<size>:<ms>" or
     *  "none"), `e2e_convert` (an in-place E2E conversion write). */
    fields?: Record<string, string>,
  ): Promise<ManagerResponse> {
    const fd = new FormData();
    fd.append('path', path);
    for (const [k, v] of Object.entries(fields ?? {})) fd.append(k, v);
    for (const f of files) {
      fd.append('file[]', f, f.name);
    }
    // ⚠ The name again, as a plain field, one per file in the same order
    // (task #238). A browser escapes a multipart FILENAME: `"` becomes `%22`,
    // a line break `%0A` (the HTML form-data rules), and the server cannot
    // undo that - a file really named `100%22.txt` exists too. So
    // `say "hi".txt` was stored as `say %22hi%22.txt`, while the same file
    // over 8 MiB (the chunked path, its name in JSON) kept its quotes. The
    // server takes `name[]` when it is there and the counts match.
    for (const f of files) {
      fd.append('name[]', f.name);
    }
    // One digest per file, in the same order ('' declares nothing): bytes that
    // are damaged on the way are refused before they replace anything.
    for (const f of files) {
      fd.append('hash[]', f.size <= HASHED_FILE_MAX ? await declaredDigest(f) : '');
    }
    const headers = await authHeaders();
    return new Promise<ManagerResponse>((resolve, reject) => {
      const xhr = new XMLHttpRequest();
      xhr.open('POST', managerUrl('upload'));
      for (const [k, v] of Object.entries(headers)) {
        if (k === 'Content-Type') continue;
        xhr.setRequestHeader(k, v);
      }
      xhr.withCredentials = credentialsMode() === 'include';
      xhr.upload.onprogress = (ev) => {
        if (onProgress && ev.lengthComputable) {
          onProgress(Math.round((ev.loaded / ev.total) * 100));
        }
      };
      xhr.onload = () => {
        noteRequestSucceeded();
        if (xhr.status >= 200 && xhr.status < 300) {
          try {
            resolve(JSON.parse(xhr.responseText));
          } catch (e) {
            reject(e);
          }
        } else {
          reject(requestFailure(xhr.status, xhr.responseText || '', lang()));
        }
      };
      // ⚠ `action`, not `background`: an upload is something the person
      // started and is waiting on, so it is NEVER folded into the shared
      // notice — it says for itself that it did not go.
      xhr.onerror = () => {
        noteRequestFailed('action');
        reject(networkFailure(lang()));
      };
      xhr.send(fd);
    });
  }

  function downloadUrl(path: string): string {
    return managerUrl('download', { path });
  }

  // GitHub #124: a PDF's preview on a path of its own, the one API path
  // filex's pages may frame (lib/pdfPreview). A host that names the path
  // (`pdfPreview`, as the web app does for its own server) has it from the
  // start; one derived from `apiBase` is used once the server's capabilities
  // say `pdf_preview` - until then, and on an older server, a PDF previews
  // from the manager like every other file.
  let serverPdfPreview = !!config.pdfPreview;

  function previewUrl(path: string): string {
    if (serverPdfPreview && endpoints.pdfPreview && isPdfPath(path)) {
      return pdfPreviewAddress(endpoints.pdfPreview, path);
    }
    return managerUrl('preview', { path });
  }

  /**
   * Fetch a file body with the configured auth headers + credentials,
   * returning the raw blob plus a normalized object URL viewers can mount
   * directly. Used by the rich viewers (3D, EPUB, PDF, PSD, TIFF, …) which
   * need an `ArrayBuffer` or a `Blob`-backed `objectURL` rather than the
   * relative preview URL.
   *
   * Caller is responsible for revoking `url` (`URL.revokeObjectURL(url)`)
   * once the viewer unmounts to avoid leaking the blob.
   */
  async function fetchBlob(
    path: string,
    opts: { fresh?: boolean } = {},
  ): Promise<{ url: string; blob: Blob; mime: string }> {
    const headers = await authHeaders();
    const res = await fetch(previewUrl(path), {
      headers,
      credentials: credentialsMode(),
      // ⚠ The preview endpoint answers `Cache-Control: private, max-age=60`,
      // which is right for the thing it was built for — a viewer re-opening
      // an image — and wrong for anything the client treats as CONTROL data.
      // `.filex-e2e.json` is control data: after the client rewrites it
      // (recovery upgrade, escrow slot, escrow refusal) the next read inside
      // that minute came back PRE-write, so the folder looked un-upgraded
      // and the question filex had just been answered was asked again.
      // Measured 2026-09-05 in a real browser: decline the escrow offer,
      // reopen the folder, and the offer was back.
      cache: opts.fresh ? 'no-store' : 'default',
    });
    if (!res.ok) {
      const text = await res.text().catch(() => '');
      throw requestFailure(res.status, text, lang());
    }
    const blob = await res.blob();
    const mime = blob.type || res.headers.get('content-type') || '';
    const url = URL.createObjectURL(blob);
    return { url, blob, mime };
  }

  /**
   * Like `fetchBlob` but returns the raw bytes — viewers that need
   * binary parsing (utif, ag-psd, pdfjs-dist) get the buffer directly
   * without the extra `Blob → arrayBuffer` round trip.
   */
  /** `fresh`: from the server, never the browser's copy of a minute ago. */
  async function fetchArrayBuffer(path: string, opts: { fresh?: boolean } = {}): Promise<ArrayBuffer> {
    const headers = await authHeaders();
    const res = await fetch(previewUrl(path), {
      ...(opts.fresh ? { cache: 'no-store' as const } : {}),
      headers,
      credentials: credentialsMode(),
    });
    if (!res.ok) {
      const text = await res.text().catch(() => '');
      throw requestFailure(res.status, text, lang());
    }
    return res.arrayBuffer();
  }

  // --------------------------------------------------------------------
  // Peripheral endpoints
  // --------------------------------------------------------------------

  async function limits(): Promise<UploadLimits> {
    if (!endpoints.limits) return { max_upload_mb: 1024 };
    return jsonFetch<UploadLimits>(endpoints.limits);
  }

  async function capabilities(): Promise<Capabilities> {
    if (!endpoints.capabilities) {
      return {
        ffmpeg: false,
        ghostscript: false,
        max_chunk_mb: 5,
        upload_limit_mb: 1024,
        onlyoffice_url: config.onlyOfficeBase ?? null,
        drawio_url: config.drawioBase ?? null,
      };
    }
    const caps = await jsonFetch<Capabilities>(endpoints.capabilities);
    // The server's rules (edit kinds, input limits) for every component on
    // the page - lib/serverRules (#211).
    takeServerRules(caps);
    takeAiSearch(caps);
    if (caps.pdf_preview === true) serverPdfPreview = true;
    return caps;
  }

  /** What the signed-in account may do (`/api/auth/me`, filex internal/perm):
   *  null when the endpoint is off or the answer carries no permissions. */
  async function myPermissions(): Promise<{
    admin: boolean;
    permissions: string[];
    byFolder: string[];
  } | null> {
    if (!endpoints.me) return null;
    const me = await jsonFetch<{
      user?: { role?: string };
      permissions?: string[];
      permissions_in_folders?: string[];
      permissions_by_folder?: string[];
    }>(endpoints.me);
    if (!me || !Array.isArray(me.permissions)) return null;
    return {
      admin: me.user?.role === 'admin',
      permissions: [...me.permissions, ...(me.permissions_in_folders ?? [])],
      byFolder: me.permissions_by_folder ?? [],
    };
  }

  /* ── App plugins (docs/APP-PLUGINS-API.md) ─────────────────────────── */

  /** Fill `{name}` placeholders of an endpoint template. */
  function fillTemplate(tpl: string, vars: Record<string, string | number>): string {
    return Object.entries(vars).reduce(
      (acc, [k, v]) => acc.replaceAll(`{${k}}`, encodeURIComponent(String(v))),
      tpl,
    );
  }

  /**
   * An app call's URL with the language on SCREEN named (`lang=`).
   *
   * ⚠⚠ Accept-Language already carries it (jsonFetch), but the server ranks
   * that header below the ACCOUNT's language on purpose — for any other
   * client it is only the language the browser was installed in. An embed
   * draws the language its host chose (`config.locale`), whatever the
   * account says, and an app picks its plain strings (a field's label and
   * help, a select's options) by the language it is told: a Turkish popup
   * over an English account asked "Identity" with an English help line
   * (the signing app, 2026-09-26). Named here, it is an explicit choice the
   * server puts first (backend pluginLang). A host's own endpoint template
   * may already carry a query, so the separator is chosen, not assumed.
   */
  function withScreenLang(url: string): string {
    return `${url}${url.includes('?') ? '&' : '?'}lang=${encodeURIComponent(lang())}`;
  }

  /**
   * The address an app's interface is loaded from (docs/APP-PLUGINS-API.md →
   * An app's own interface): the row's `ui.url` joined with this server's
   * root, like every other relative address filex answers — unless the server
   * named an absolute one (interfaces on an origin of their own).
   */
  function appUIUrl(url: string): string {
    if (/^https?:\/\//i.test(url)) return url;
    const root = endpoints.manager.replace(/\/api\/files\/manager(\?.*)?$/, '');
    return root.replace(/\/$/, '') + (url.startsWith('/') ? url : `/${url}`);
  }

  /**
   * The page filex prints an app's PDF from (`ui.print`, task #189; backend
   * internal/printframe): `<root>/_print/` on this server, joined like
   * appUIUrl. filex's pages may frame it; it frames only the `blob:` PDF it
   * makes itself (lib/printPdf).
   */
  function printFrameUrl(): string {
    const root = endpoints.manager.replace(/\/api\/files\/manager(\?.*)?$/, '');
    return root.replace(/\/$/, '') + '/_print/';
  }

  /**
   * `GET …/plugins/license/{plugin}` - what an app reads about its own license
   * (fx.license.get()): `{status, valid_until?, updates_until?}`,
   * `{status: "free"}` for a free app. Never the key, the licensee or the store.
   */
  async function pluginLicense(plugin: string): Promise<LicenseInfo> {
    if (!endpoints.pluginLicense) throw new Error('pluginLicense endpoint not configured');
    return jsonFetch<LicenseInfo>(fillTemplate(endpoints.pluginLicense, { plugin }));
  }

  /** `POST …/plugins/ui/{plugin}/{view}/call` — the app's module (`ui_call`). */
  async function pluginUICall(
    plugin: string,
    view: string,
    body: { method: string; params?: unknown; paths: string[] },
  ): Promise<{ result: unknown }> {
    if (!endpoints.pluginUICall) throw new Error('pluginUICall endpoint not configured');
    return jsonFetch<{ result: unknown }>(withScreenLang(fillTemplate(endpoints.pluginUICall, { plugin, view })), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
  }

  /**
   * `PUT …/plugins/ui/{plugin}/{view}/save?path=` — an interface's save: the
   * new content of a file it was opened with (a new version, or the draft it
   * is), or with `dir` + `name` a NEW file there.
   *
   * ⚠ Anything over one chunk (8 MiB) goes as a CHUNKED save — `chunk=start`,
   * then `session=&offset=`, the last with `final=1` — so every request stays
   * under a reverse proxy's body limit, and a stream the interface hands over
   * is sent as it is read, never held whole in this page. The server writes
   * the file once, when the last chunk arrives (handlers/app_ui_chunks.go).
   */
  async function pluginUISave(
    plugin: string,
    view: string,
    target: { path: string } | { dir: string; name: string },
    body: Blob | ReadableStream<Uint8Array>,
    /**
     * filex 0.56 (task #189, backend app_ui_e2e.go): `e2e` - the body is a
     * file of an encrypted folder, encrypted in this tab with the folder's
     * key (the door refuses anything else); `expect` - write only over the
     * file as it was opened, "<size>:<ms>" as its listing said it; `extra` -
     * more of the query: editing together's `coedit`, `client`, `token`,
     * `through` (which part of the session's log the save holds), and filex
     * 0.57's `beside` / `conflict` (backend app_ui_beside.go); `csv` -
     * filex 0.57, what the app says about the CSV it saves over a `.csv`
     * (`csv_delimiter`, `csv_encoding`, `csv_bom`, `csv_eol`: the server
     * checks it against the bytes, backend app_ui_csv.go).
     *
     * The answer's `path` and `name` are where the save went: the file, or -
     * `beside: true`, `conflict: <name>` - a file beside it (filex 0.57).
     */
    opts?: { e2e?: boolean; expect?: string; extra?: Record<string, string>; csv?: CsvDeclaration },
  ): Promise<{ saved: boolean; path: string; name: string; size: number; modified?: number; beside?: boolean; conflict?: string }> {
    if (!endpoints.pluginUISave) throw new Error('pluginUISave endpoint not configured');
    const params = { ...(opts?.extra ?? {}), ...(csvDeclarationQuery(opts?.csv) ?? {}) };
    const more = Object.entries(params)
      .map(([k, v]) => `&${encodeURIComponent(k)}=${encodeURIComponent(v)}`)
      .join('');
    const q = ('path' in target
      ? `path=${encodeURIComponent(target.path)}`
      : `dir=${encodeURIComponent(target.dir)}&name=${encodeURIComponent(target.name)}`) + more;
    const door = `${opts?.e2e ? '&e2e=1' : ''}${opts?.expect ? `&expect=${encodeURIComponent(opts.expect)}` : ''}`;
    const url = fillTemplate(endpoints.pluginUISave, { plugin, view });
    const base = `${url}${url.includes('?') ? '&' : '?'}${q}${door}`;
    // The server's chunk size when it says one (`limits`, #211).
    const CHUNK = serverLimit('app_ui_save_chunk_bytes') ?? UI_SAVE_CHUNK;
    const put = <T>(u: string, part: Blob) =>
      jsonFetch<T>(u, { method: 'PUT', headers: { 'Content-Type': 'application/octet-stream' }, body: part });
    if (body instanceof Blob && body.size <= CHUNK) {
      return jsonFetch(base, {
        method: 'PUT',
        headers: { 'Content-Type': body.type || 'application/octet-stream' },
        body,
      });
    }
    let session = '';
    let offset = 0;
    const next = async (part: Blob, final: boolean) => {
      const u = session
        ? `${base}&session=${encodeURIComponent(session)}&offset=${offset}${final ? '&final=1' : ''}`
        : `${base}&chunk=start${final ? '&final=1' : ''}`;
      const r = await put<{ session?: string; received?: number; saved?: boolean; path: string; name: string; size: number }>(u, part);
      if (!final) {
        session = r.session ?? session;
        offset = r.received ?? offset + part.size;
      }
      return r;
    };
    if (body instanceof Blob) {
      for (let at = 0; ; at += CHUNK) {
        const end = Math.min(at + CHUNK, body.size);
        const part = body.slice(at, end);
        if (end >= body.size) return (await next(part, true)) as { saved: boolean; path: string; name: string; size: number };
        await next(part, false);
      }
    }
    const reader = body.getReader();
    let held: Uint8Array[] = [];
    let heldBytes = 0;
    for (;;) {
      const { done, value } = await reader.read();
      if (value && value.byteLength) {
        held.push(value);
        heldBytes += value.byteLength;
      }
      while (heldBytes >= CHUNK && !done) {
        const all = new Blob(held as BlobPart[]);
        await next(all.slice(0, CHUNK), false);
        const rest = new Uint8Array(await all.slice(CHUNK).arrayBuffer());
        held = rest.byteLength ? [rest] : [];
        heldBytes = rest.byteLength;
      }
      if (done) {
        const last = new Blob(held as BlobPart[]);
        if (!session && last.size <= CHUNK) {
          return jsonFetch(base, { method: 'PUT', headers: { 'Content-Type': 'application/octet-stream' }, body: last });
        }
        return (await next(last, true)) as { saved: boolean; path: string; name: string; size: number };
      }
    }
  }

  /**
   * The file's bytes as a response to stream from — `file.read` of an app's
   * interface. The same preview address the viewers read, with this viewer's
   * credentials, never cached (a save a moment ago must be what is read).
   */
  async function fetchResponse(path: string): Promise<Response> {
    const headers = await authHeaders();
    const res = await fetch(previewUrl(path), { headers, credentials: credentialsMode(), cache: 'no-store' });
    if (!res.ok) {
      const text = await res.text().catch(() => '');
      throw requestFailure(res.status, text, lang());
    }
    return res;
  }

  /**
   * `file.read` of an app's interface, through the server (#211, audit B19):
   * `GET /api/files/plugins/ui/{plugin}/{view}/read?path=` checks that the app
   * runs, was granted files:read and is not switched off for this kind, then
   * answers the same bytes the preview does. The frame's own check of the
   * grant is no longer the only one.
   */
  async function pluginUIRead(
    plugin: string,
    view: string,
    path: string,
    /** filex 0.56: `e2e` - a file of an encrypted folder, which the server
     *  answers as the ciphertext it holds, for this tab to decrypt
     *  (backend app_ui_e2e.go). Only through the door: never the preview. */
    opts?: { e2e?: boolean },
  ): Promise<Response> {
    if (!endpoints.pluginUIRead) {
      if (opts?.e2e) throw new Error('pluginUIRead endpoint not configured');
      return fetchResponse(path);
    }
    const url = fillTemplate(endpoints.pluginUIRead, { plugin, view });
    const headers = await authHeaders();
    const door = opts?.e2e ? '&e2e=1' : '';
    const res = await fetch(`${url}${url.includes('?') ? '&' : '?'}path=${encodeURIComponent(path)}${door}`, {
      headers,
      credentials: credentialsMode(),
      cache: 'no-store',
    });
    if (!res.ok) {
      const text = await res.text().catch(() => '');
      throw requestFailure(res.status, text, lang());
    }
    return res;
  }

  /**
   * Editing together (0.56, task #189): the relay's routes under an
   * interface. The session's entries come over its own socket
   * (lib/coeditSession); these are the requests around it.
   *
   *   coeditJoin  POST …/coedit/join {path}
   *   coeditCall  POST …/coedit/{sid}/{append|lease|ticket|leave}
   *   coeditBlob* PUT/GET …/coedit/{sid}/blob/{name}?client=&token=
   */
  function coeditBase(plugin: string, view: string): string {
    // No app: filex's own text editor (#630).
    if (!plugin) {
      if (!endpoints.coedit) throw new Error('coedit endpoint not configured');
      return endpoints.coedit;
    }
    if (!endpoints.pluginUICoEdit) throw new Error('pluginUICoEdit endpoint not configured');
    return fillTemplate(endpoints.pluginUICoEdit, { plugin, view });
  }

  async function coeditJoin(
    plugin: string,
    view: string,
    path: string,
    /** `e2e`: this page holds the encrypted folder's key; `unsent`: what this
     *  browser kept of an earlier opening (the answer carries the words);
     *  `lock`: not in while another program has the file open; `watch`: only
     *  to follow. */
    extra: { e2e?: boolean; lock?: boolean; watch?: boolean; unsent?: { count: number } } = {},
  ): Promise<Record<string, unknown>> {
    return jsonFetch(`${coeditBase(plugin, view)}/join`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path, ...extra }),
    });
  }

  async function coeditCall(
    plugin: string,
    view: string,
    sid: string,
    op: 'append' | 'lease' | 'ticket' | 'leave' | 'key',
    body: Record<string, unknown>,
    opts: { keepalive?: boolean } = {},
  ): Promise<Record<string, unknown>> {
    const url = `${coeditBase(plugin, view)}/${encodeURIComponent(sid)}/${op}`;
    // ⚠ A call for a page that is going away (a member leaving on
    // `pagehide`) goes as a beacon when it can: a `keepalive` fetch sent
    // there left Firefox only now and then and WebKit never (measured
    // 2026-10-10), and the member stayed listed as editing until the relay
    // timed it out (~45-60 s). The answer is not read, so none is returned.
    if (opts.keepalive === true && sendBeacon(url, JSON.stringify(body))) return {};
    return jsonFetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
      keepalive: opts.keepalive === true,
    });
  }

  /**
   * Send `body` to `url` with `navigator.sendBeacon` - the one request a
   * browser promises to deliver after the page is gone - and answer whether
   * it was queued. Only when the session cookie alone authenticates the
   * request (`auth: none`, filex's own pages): a beacon carries no header,
   * so a bearer token or a host's CSRF header cannot ride along, and those
   * callers keep their `keepalive` fetch. The body travels as text/plain,
   * the type a beacon may send anywhere without a preflight; the server
   * reads it as JSON whatever its type.
   */
  function sendBeacon(url: string, body: string): boolean {
    if (authConf.kind !== 'none') return false;
    const nav = typeof navigator === 'undefined' ? undefined : navigator;
    if (typeof nav?.sendBeacon !== 'function') return false;
    try {
      return nav.sendBeacon(url, body);
    } catch {
      return false;
    }
  }

  function coeditBlobUrl(plugin: string, view: string, sid: string, name: string, member: { client: string; token: string }): string {
    return `${coeditBase(plugin, view)}/${encodeURIComponent(sid)}/blob/${encodeURIComponent(name)}` +
      `?client=${encodeURIComponent(member.client)}&token=${encodeURIComponent(member.token)}`;
  }

  async function coeditBlobPut(plugin: string, view: string, sid: string, name: string, member: { client: string; token: string }, bytes: Uint8Array): Promise<void> {
    await jsonFetch(coeditBlobUrl(plugin, view, sid, name, member), {
      method: 'PUT',
      headers: { 'Content-Type': 'application/octet-stream' },
      body: new Blob([bytes as BlobPart]),
    });
  }

  async function coeditBlobGet(plugin: string, view: string, sid: string, name: string, member: { client: string; token: string }): Promise<ArrayBuffer> {
    const res = await rawRequest(coeditBlobUrl(plugin, view, sid, name, member), { cache: 'no-store' });
    if (!res.ok) {
      const text = await res.text().catch(() => '');
      throw requestFailure(res.status, text, lang());
    }
    return res.arrayBuffer();
  }

  /**
   * filex's own text editor (#630, lib/textSession; docs/BACKEND.md): the
   * relay's routes without an app, and who has a file open. null where the
   * host has no such address.
   */
  const textTogether = endpoints.coedit
    ? {
        join: (path: string, extra?: { e2e?: boolean; unsent?: { count: number } }) => coeditJoin('', '', path, extra),
        call: (sid: string, op: 'append' | 'lease' | 'ticket' | 'leave' | 'key', body: Record<string, unknown>, opts?: { keepalive?: boolean }) =>
          coeditCall('', '', sid, op, body, opts),
        putBlob: (sid: string, name: string, member: { client: string; token: string }, bytes: Uint8Array) => coeditBlobPut('', '', sid, name, member, bytes),
        getBlob: (sid: string, name: string, member: { client: string; token: string }) => coeditBlobGet('', '', sid, name, member),
        save: (sid: string, member: { client: string; token: string }, through: number, bytes: Uint8Array, e2e: boolean) =>
          jsonFetch<Record<string, unknown>>(
            `${endpoints.coedit}/${encodeURIComponent(sid)}/save?client=${encodeURIComponent(member.client)}&token=${encodeURIComponent(member.token)}` +
              `&through=${through}${e2e ? '&e2e=1' : ''}`,
            { method: 'PUT', headers: { 'Content-Type': 'application/octet-stream' }, body: new Blob([bytes as BlobPart]) },
          ),
        status: (path: string) => jsonFetch<{ active: boolean; app?: string }>(`${endpoints.coedit}/status?path=${encodeURIComponent(path)}`),
      }
    : null;

  /** What a change of an encrypted folder's key asks of its files' editing sessions (lib/coeditRekey). */
  const coeditRekey: RekeyTransport | null = endpoints.coedit
    ? {
        state: (path) => jsonFetch(`${endpoints.coedit}/rekey?path=${encodeURIComponent(path)}`),
        folder: (op, path) =>
          jsonFetch(`${endpoints.coedit}/rekey/${op}`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ path }),
          }),
        reseal: (sid, body) =>
          jsonFetch(`${endpoints.coedit}/rekey/${encodeURIComponent(sid)}/reseal`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(body),
          }),
      }
    : null;

  /** `GET /api/files/plugins/actions` — what applies to the caller, and the
   *  administrator's open rules by kind (Default apps, 0.50).
   *
   *  ⚠ Every field the answer carries is passed on: this used to rebuild the
   *  answer from `actions` and `views` only, so `open_rules` never reached the
   *  explorer - a handler switched off for a kind was still offered in "Open
   *  with" and the administrator's order was not followed (e2e 185). */
  async function pluginActions(): Promise<PluginActionsResponse> {
    if (!endpoints.pluginActions) return { actions: [], views: [] };
    const res = await jsonFetch<Partial<PluginActionsResponse>>(endpoints.pluginActions);
    return {
      actions: res?.actions ?? [],
      views: res?.views ?? [],
      ...(res?.open_rules ? { open_rules: res.open_rules } : {}),
    };
  }

  /**
   * `POST …/actions/{plugin}/{action}/run`. `paths` are adapter-qualified
   * wire paths (`docs://reports/nda.pdf`) — the same form copy/move send.
   * Answers `{op}` (queued) or `{surface}` (the action opens a view first).
   */
  async function pluginActionRun(
    plugin: string,
    action: string,
    body: { paths: string[]; params?: Record<string, unknown> },
  ): Promise<PluginRunResult> {
    if (!endpoints.pluginActionRun) throw new Error('pluginActionRun endpoint not configured');
    return jsonFetch<PluginRunResult>(withScreenLang(fillTemplate(endpoints.pluginActionRun, { plugin, action })), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
  }

  /** `GET …/views/{plugin}/{view}?path=` — the initial surface (event `open`). */
  /**
   * `GET …/views/{plugin}/{view}` — a view's opening surface. `section` opens
   * a home page at one of its sections (`surface.sections`): the frame keeps
   * it in its own address, so Back and a link land where they were.
   */
  async function pluginView(
    plugin: string,
    view: string,
    path?: string,
    section?: string,
  ): Promise<{ surface: PluginSurface }> {
    if (!endpoints.pluginView) throw new Error('pluginView endpoint not configured');
    const url = fillTemplate(endpoints.pluginView, { plugin, view });
    const q = [
      path ? `path=${encodeURIComponent(path)}` : '',
      section ? `section=${encodeURIComponent(section)}` : '',
    ].filter(Boolean);
    return jsonFetch<{ surface: PluginSurface }>(withScreenLang(url + (q.length ? `?${q.join('&')}` : '')));
  }

  /** `POST …/views/{plugin}/{view}/event` — answers a surface, or `{op}` when it enqueued a job. */
  async function pluginViewEvent(plugin: string, view: string, body: PluginViewEventBody): Promise<PluginRunResult> {
    if (!endpoints.pluginViewEvent) throw new Error('pluginViewEvent endpoint not configured');
    return jsonFetch<PluginRunResult>(withScreenLang(fillTemplate(endpoints.pluginViewEvent, { plugin, view })), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
  }

  /**
   * `GET …/plugins/users?plugin=<name>&q=` — the people-picker's lookup of
   * internal users. Answers only for a plugin that holds `users:lookup`;
   * 403 (and 404 on an older server) mean "free e-mail entry only" and the
   * caller reads the status off the thrown error.
   */
  async function pluginUsers(plugin: string, q: string): Promise<PluginUsersResponse> {
    if (!endpoints.pluginUsers) throw Object.assign(new Error('pluginUsers endpoint not configured'), { status: 404 });
    const url = `${endpoints.pluginUsers}?plugin=${encodeURIComponent(plugin)}&q=${encodeURIComponent(q)}`;
    const res = await jsonFetch<Partial<PluginUsersResponse>>(url);
    return { users: res?.users ?? [] };
  }

  /** `POST /api/files/ops/{id}/cancel`. */
  async function opsCancel(id: number): Promise<void> {
    if (!endpoints.opsCancel) throw new Error('opsCancel endpoint not configured');
    await jsonFetch<unknown>(fillTemplate(endpoints.opsCancel, { id }), { method: 'POST' });
  }

  /* wiring:e2 — escrow use is announced, not merely performed.
   *
   * Ask the server for a nonce sealed to the escrow public key; only the
   * holder of the private half can read it back. Returning it is what earns
   * the notification to the folder's owner — a bare "I used escrow" POST
   * would be a string anyone could send.
   *
   * ⚠ This is an announcement, not a gate. An operator holding the private
   * key can decrypt the folder offline with a script and never come here.
   * docs/E2E-ENCRYPTION.md says so plainly and must keep saying so. */
  async function e2eEscrowChallenge(
    path: string,
  ): Promise<{ id: string; challenge: string; kid: string }> {
    if (!endpoints.e2eEscrowChallenge) throw new Error('e2e escrow endpoint not configured');
    return jsonFetch(endpoints.e2eEscrowChallenge, {
      method: 'POST',
      body: JSON.stringify({ path }),
    });
  }

  async function e2eEscrowUsed(payload: {
    path: string;
    id: string;
    nonce: string;
  }): Promise<{ ok: boolean; notified: boolean }> {
    if (!endpoints.e2eEscrowUsed) throw new Error('e2e escrow endpoint not configured');
    return jsonFetch(endpoints.e2eEscrowUsed, {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  }

  /**
   * wiring:e2 password — announce that an encrypted folder's password was
   * changed (or reset with its recovery key), AFTER the new key file is
   * written. The server records it in the audit log and tells the folder's
   * owner (`e2e.password_changed`). It carries no key material: the change
   * itself happened in this browser.
   */
  /**
   * wiring:e2 convert — the first `n` bytes of a file, without downloading
   * the rest: a range request, and the body cancelled after the first chunk
   * even where the range is not honoured. For the conversion's "is this one
   * already encrypted?" (the magic), on files that may be gigabytes.
   */
  async function fetchHead(path: string, n = 16): Promise<Uint8Array> {
    const headers = { ...(await authHeaders()), Range: `bytes=0-${n - 1}` };
    const res = await fetch(previewUrl(path), { headers, credentials: credentialsMode(), cache: 'no-store' });
    if (!res.ok) {
      const text = await res.text().catch(() => '');
      throw requestFailure(res.status, text, lang());
    }
    if (!res.body) return new Uint8Array(await res.arrayBuffer()).slice(0, n);
    const reader = res.body.getReader();
    const out = new Uint8Array(n);
    let got = 0;
    try {
      while (got < n) {
        const { done, value } = await reader.read();
        if (done || !value) break;
        const take = Math.min(value.length, n - got);
        out.set(value.subarray(0, take), got);
        got += take;
      }
    } finally {
      void reader.cancel().catch(() => undefined);
    }
    return out.slice(0, got);
  }

  /**
   * wiring:e2 convert — after a folder was encrypted in place: the server
   * drops the thumbnails and extracted search content it holds for it and,
   * when asked (owner or administrator), every version and every trash entry
   * that came from it.
   */
  async function e2eCleanup(payload: { path: string; versions: boolean; trash: boolean }): Promise<{
    versions_deleted: number;
    /** Of files that are still readable, while the protection period is on. */
    versions_held?: number;
    trash_purged: number;
    thumbnails_dropped: number;
    index_cleared: number;
  }> {
    if (!endpoints.e2eCleanup) throw new Error('e2e cleanup endpoint not configured');
    return jsonFetch(endpoints.e2eCleanup, { method: 'POST', body: JSON.stringify(payload) });
  }

  /**
   * wiring:e2 fxe — "Delete the original for good": what the server holds of a
   * file that was encrypted on its own (its trash entry, its versions), once
   * the original is in the trash. 409 `E2E_COPY_NOT_VERIFIED` when the server
   * does not find the encrypted copy stored whole.
   */
  async function e2ePurgeOriginal(payload: { path: string; node_id: number; encrypted: string }): Promise<{
    versions_deleted: number;
    trash_purged: number;
  }> {
    if (!endpoints.e2ePurgeOriginal) throw new Error('e2e purge-original endpoint not configured');
    return jsonFetch(endpoints.e2ePurgeOriginal, { method: 'POST', body: JSON.stringify(payload) });
  }

  /**
   * wiring:e2 policy - may this account START encrypting at each of `asks`:
   * a folder a new encrypted folder would be created in (`new_folder`), a
   * folder to encrypt where it is (`folder`), a file to encrypt (`file`); a
   * bare path asks for the kind the server's catalogue says (backend
   * internal/e2epolicy AnswerForKind - the approvals a create door would
   * spend, so the menu offers what the server accepts). One answer per
   * question, in the order asked. Changes nothing.
   *
   * ⚠ Never throws. A question that fails — or a server older than the
   * policy, which has no such endpoint — answers `allowed` for every path: the
   * menu then offers what it always did, and the server decides, as it does
   * for every write that creates a key file or a `.fxe`. A failure is said in
   * the console; it is never shown to the person. `onFailed` hears that the
   * answers are that fallback (#196: the explorer then does not remember them).
   */
  async function e2eAllowedAt(
    asks: Array<string | { path: string; kind?: E2eRequestKind }>,
    opts: { onFailed?: () => void } = {},
  ): Promise<E2eAnswer[]> {
    const url = endpoints.e2eAllowed;
    if (!url || !asks.length) return asks.map((): E2eAnswer => 'allowed');
    const out: E2eAnswer[] = [];
    try {
      // The server takes at most 1000 paths per question, as for `allowed`.
      for (let i = 0; i < asks.length; i += 1000) {
        const part = asks.slice(i, i + 1000);
        const data = await jsonFetch<{ encrypt?: unknown[] }>(url, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            items: part.map((a) => (typeof a === 'string' ? { path: a } : a.kind ? { path: a.path, kind: a.kind } : { path: a.path })),
          }),
        });
        part.forEach((_, j) => out.push(asE2eAnswer(data?.encrypt?.[j])));
      }
    } catch (err) {
      // Fail-open on purpose, but not silent: a question that keeps failing is
      // how a menu goes on offering what the server then refuses, and the
      // console is where somebody looks (the `[filex]` prefix of the other warnings).
      console.warn('[filex] could not ask who may encrypt here; offering encryption as before', err);
      opts.onFailed?.();
      return asks.map((): E2eAnswer => 'allowed');
    }
    return out;
  }

  /**
   * wiring:e2 policy — ask an administrator to allow one encryption (the
   * tenant's policy is `approval` and the answer here was `request`). The
   * server keeps one waiting request per person and folder or file: asking
   * again answers the one already there, `created: false`.
   */
  async function e2eRequest(body: {
    path: string;
    kind: E2eRequestKind;
    reason: string;
  }): Promise<{ request: E2eRequestDto; created: boolean }> {
    if (!endpoints.e2eRequests) throw new Error('e2e requests endpoint not configured');
    return jsonFetch(endpoints.e2eRequests, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
  }

  async function createShare(payload: {
    path: string;
    password?: boolean;
    /** The link's life in SECONDS, counted on the server's clock (preferred:
     *  a moment worked out on this device's clock drifts with it). */
    expires_in?: number | null;
    /** RFC 3339; wins over `expires_in` when both are sent. */
    expires_at?: string | null;
    max_downloads?: number | null;
    /** One notification to the creator when the link is first downloaded. */
    notify_download?: boolean;
    // File-drop (public upload link) — kind:'drop' mints an upload link into a
    // folder instead of a download link; drop_settings carries the caps.
    kind?: string;
    max_uploads?: number | null;
    drop_settings?: Record<string, unknown> | null;
  }): Promise<{ share: ShareInfo & { url: string; path: string; filename: string; kind?: string; token?: string } }> {
    if (!endpoints.shareCreate) throw new Error('shareCreate endpoint not configured');
    return jsonFetch(endpoints.shareCreate, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
  }

  async function listShares(path: string): Promise<{ shares: ShareInfo[] }> {
    if (!endpoints.shareList) return { shares: [] };
    const sep = endpoints.shareList.includes('?') ? '&' : '?';
    return jsonFetch(`${endpoints.shareList}${sep}path=${encodeURIComponent(path)}`);
  }

  async function revokeShare(uuid: string): Promise<{ success: boolean }> {
    if (!endpoints.shareDelete) throw new Error('shareDelete endpoint not configured');
    const url = endpoints.shareDelete.replace('{uuid}', encodeURIComponent(uuid));
    return jsonFetch(url, { method: 'DELETE' });
  }

  async function archiveList(path: string, password?: string): Promise<{ entries: ArchiveEntry[] }> {
    if (!endpoints.archiveList) throw new Error('archiveList endpoint not configured');
    const raw = await jsonFetch<{ entries: Array<{ name: string; size: number; is_dir: boolean; mtime?: number }> }>(
      endpoints.archiveList,
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ path, password }),
      },
    );
    return {
      entries: raw.entries.map((e) => ({
        name: e.name,
        size: e.size,
        isDir: e.is_dir,
        lastModified: e.mtime,
      })),
    };
  }

  async function archiveExtract(
    path: string,
    options: { members?: string[]; password?: string; dest?: string } = {},
  ): Promise<{ op?: PendingOpDto; keys?: string[]; count?: number }> {
    if (!endpoints.archiveExtract) throw new Error('archiveExtract endpoint not configured');
    return jsonFetch(endpoints.archiveExtract, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path, ...options }),
    });
  }

  async function archiveCreate(payload: {
    dest: string;
    sources: string[];
    format: ArchiveCreateFormat;
    password?: string;
    encrypt_filenames?: boolean;
    compression?: number;
    solid?: boolean;
    dictionary_size_mb?: number;
  }): Promise<{ op: PendingOpDto }> {
    if (!endpoints.archiveCreate) throw new Error('archiveCreate endpoint not configured');
    return jsonFetch(endpoints.archiveCreate, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
  }

  async function archiveAdd(path: string, files: Array<{ name: string; source: string }>): Promise<{ path: string }> {
    if (!endpoints.archiveAdd) throw new Error('archiveAdd endpoint not configured');
    return jsonFetch(endpoints.archiveAdd, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path, files }),
    });
  }

  /* === koru:k1 — version history (inspector panel) ===
   * Derived from the manager endpoint by swapping `/manager` for `/versions`
   * (same trick permissionsUrl/globalSearch use) so embedded proxies that
   * forward the whole /api/files/* subtree keep working.
   *   GET  /api/files/versions?node_id=N       → {versions, node_id, restore_saves_current}
   *   POST /api/files/versions/restore         → {node_id, version_id, snapshot_current}
   *   POST /api/files/versions/snapshot        → {node_id}   (may not exist on older backends)
   */
  function versionsUrl(sub = ''): string {
    const base = endpoints.manager.replace(/\/manager(\?.*)?$/, '/versions');
    return base + sub;
  }
  async function listVersions(nodeId: number): Promise<VersionList> {
    const data = await jsonFetch<{ versions?: NodeVersion[] | null; restore_saves_current?: boolean }>(
      versionsUrl() + '?node_id=' + encodeURIComponent(String(nodeId)),
    );
    const list: VersionList = Array.isArray(data?.versions) ? data.versions : [];
    list.restoreSavesCurrent = data?.restore_saves_current === true;
    return list;
  }
  async function restoreVersion(
    nodeId: number,
    versionId: number,
    snapshotCurrent = true,
  ): Promise<void> {
    await jsonFetch(versionsUrl('/restore'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        node_id: nodeId,
        version_id: versionId,
        snapshot_current: snapshotCurrent,
      }),
    });
  }
  async function snapshotVersion(nodeId: number): Promise<void> {
    await jsonFetch(versionsUrl('/snapshot'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ node_id: nodeId }),
    });
  }
  /* === /koru:k1 === */

  /* Who has a file open for editing (docs/API.md, "File locks"). */
  function fileLocksUrl(sub = ''): string {
    return endpoints.manager.replace(/\/manager(\?.*)?$/, '/locks') + sub;
  }
  async function fileLock(path: string): Promise<FileLockInfo | null> {
    const body = await jsonFetch<{ lock?: FileLockInfo | null }>(`${fileLocksUrl()}?path=${encodeURIComponent(path)}`);
    return body?.lock ?? null;
  }
  async function breakFileLock(path: string): Promise<void> {
    await jsonFetch(fileLocksUrl('/break'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path }),
    });
  }

  /* === calisma:d3 — node comments (inspector panel) ===
   * Same manager-URL derivation trick as versions/permissions so embedded
   * proxies forwarding the whole /api/files/* subtree keep working.
   *   GET    /api/files/comments?node_id=N → {comments, node_id}
   *   POST   /api/files/comments           → {node_id, body}
   *   DELETE /api/files/comments/{id}      → {ok}
   */
  function commentsUrl(sub = ''): string {
    const base = endpoints.manager.replace(/\/manager(\?.*)?$/, '/comments');
    return base + sub;
  }
  async function listComments(nodeId: number): Promise<NodeComment[]> {
    const data = await jsonFetch<{ comments?: NodeComment[] | null }>(
      commentsUrl() + '?node_id=' + encodeURIComponent(String(nodeId)),
    );
    return Array.isArray(data?.comments) ? data.comments : [];
  }
  async function addComment(nodeId: number, body: string): Promise<NodeComment> {
    const data = await jsonFetch<{ comment: NodeComment }>(commentsUrl(), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ node_id: nodeId, body }),
    });
    return data.comment;
  }
  async function deleteComment(id: number): Promise<void> {
    await jsonFetch(commentsUrl('/' + encodeURIComponent(String(id))), {
      method: 'DELETE',
    });
  }
  /* === /calisma:d3 === */

  // Mint a short-lived WebSocket auth ticket for the realtime layer. Derived
  // from the manager URL (so it flows through the same host proxy) and uses the
  // same auth/creds as every other call. Returns null on any failure (a backend
  // without the endpoint, a network error) so the caller falls back to polling;
  // a 401 is thrown, because then there is nothing to poll with either.
  async function wsTicket(): Promise<{ ticket: string; ws_url: string } | null> {
    const url = endpoints.manager.replace(/\/manager(\?.*)?$/, '/ws-ticket');
    try {
      return await jsonFetch<{ ticket: string; ws_url: string }>(url, { method: 'POST' });
    } catch (e) {
      if ((e as { status?: number })?.status === 401) throw e;
      return null;
    }
  }

  return {
    /** The language this client says things in (`FileApiOptions.screenLocale`). */
    screenLocale: lang,
    // Realtime
    wsTicket,
    // Manager
    index,
    fileRow,
    search,
    globalSearch /* bul:s3 */,
    globalSearchPage /* #207 */,
    matchNames /* #207 */,
    quotaMe /* surucu:d1 */,
    storageUsage /* surucu:d1 */,
    appStoreStatus /* #162 */,
    subfolders,
    newFolder,
    newFile,
    newFileCheck,
    drafts,
    draftsBase,
    rename,
    renameQueued,
    renamePreview,
    renameBatch,
    renameUndo,
    move,
    copy,
    moveAsync,
    deleteAsync,
    deleteItems,
    allowedAt,
    myPermissions,
    restore,
    listTrash,
    restoreBatch,
    restoreQueued,
    purgeTrash,
    purgeBatch,
    trashEmptyPreview,
    purgeVersion,
    uploadMultipart,
    downloadUrl,
    previewUrl,
    fetchBlob,
    fetchArrayBuffer,
    // Peripheral
    limits,
    capabilities,
    /* wiring:e2 */
    e2eEscrowChallenge,
    e2eEscrowUsed,
    e2eCleanup,
    e2ePurgeOriginal,
    /* wiring:e2 policy */
    e2eAllowedAt,
    e2eRequest,
    fetchHead,
    transferNamed,
    /* App plugins */
    pluginActions,
    pluginActionRun,
    pluginView,
    pluginViewEvent,
    pluginUsers,
    opsCancel,
    appUIUrl,
    printFrameUrl,
    pluginUICall,
    pluginUISave,
    pluginUIRead,
    pluginLicense,
    coeditJoin,
    textTogether,
    coeditRekey,
    coeditCall,
    coeditBlobPut,
    coeditBlobGet,
    fetchResponse,
    createShare,
    listShares,
    revokeShare,
    archiveList,
    archiveExtract,
    archiveCreate,
    archiveAdd,
    // Version history (koru:k1 inspector)
    listVersions,
    restoreVersion,
    snapshotVersion,
    fileLock,
    breakFileLock,
    // Node comments (calisma:d3 inspector)
    listComments,
    addComment,
    deleteComment,
    // Permissions (RBAC panel)
    listPermissions,
    resolveEmail,
    searchUsers,
    searchGroups,
    addPermission,
    updatePermission,
    deletePermission,
    updateGroupPermission,
    deleteGroupPermission,
    invitePermission,
    shareMail,
    shareMessage,
    shortLinkOf,
    shortLinkState,
    shortenLink,
    // Internals (exposed for useUploadChunked + PreviewModal)
    endpoints,
    authHeaders,
    authHeadersSync,
    credentialsMode,
    jsonFetch,
    // One request with this client's credential and language, answered as
    // the Response (a stream's reader: the AI assistant, lib/assistant).
    rawRequest,
    withScreenLang,
  };
}

export type FileApi = ReturnType<typeof useFileApi>;
