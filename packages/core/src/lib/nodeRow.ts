/**
 * nodeRow — the starred / recently-opened / tag endpoints answer with raw node
 * rows (relative `path`, numeric `storage_id`, RFC3339 stamps), not the
 * listing shape. This turns one row into the `FileNode` every view renders.
 *
 * Pure on purpose: the explorer wraps it with its own config, and the unit
 * test pins the two facts the context menu depends on — `perm` and
 * `read_only` — without mounting the component.
 */
import type { FileNode } from '../types';
import { isEncryptedKind } from './encryptedRow';

/** What the explorer knows about the install, as far as a row needs it. */
export interface NodeRowContext {
  /** `config.storages` — names, and the host's read-only flag per storage. */
  storages: ReadonlyArray<{ name: string; readOnly?: boolean }>;
  /** Multi-storage root mode: a row that cannot be addressed by storage name
   *  is dropped rather than guessed into somebody else's drive. */
  multiStorageRoot: boolean;
}

const PERM_LEVELS = new Set(['none', 'viewer', 'editor', 'owner']);

/** tablo:t1 — an RFC3339 stamp from a node row as unix ms, or undefined. A
 *  string we cannot parse is left undefined rather than turned into `NaN`,
 *  which would print as "Invalid Date" and sort unpredictably. */
export function rowMillis(v: unknown): number | undefined {
  if (typeof v !== 'string' || !v) return undefined;
  const ms = Date.parse(v);
  return Number.isFinite(ms) ? ms : undefined;
}

/**
 * The storage NAME is what a qualified path needs, and a node row does not
 * carry the id-to-name mapping. The backend fills `storage` for exactly this
 * (handlers/meta.go, `(*Meta).rows`); against an older server the only safe
 * fallback is the single-storage case — guessing in a multi-storage install
 * sends the user to a path in somebody else's drive.
 */
export function nodeRowToFileNode(
  row: Record<string, unknown>,
  ctx: NodeRowContext,
): FileNode | null {
  const rel = String(row?.path ?? '').replace(/^\/+/, '');
  if (!rel) return null;
  const configured = ctx.storages ?? [];
  const storageName =
    typeof row.storage === 'string' && row.storage
      ? row.storage
      : configured.length === 1
        ? configured[0].name
        : '';
  if (ctx.multiStorageRoot && !storageName) return null;
  const name = String(row.name ?? rel.split('/').pop() ?? '');
  const isDir = row.type === 'dir';
  /* issue #34 — these endpoints answer with the raw node row, so `type` here
     is `model.NodeType`: 'file', 'dir' OR 'symlink'. The listing projector
     collapses that third value to 'file' and sets a `symlink` flag beside it;
     `handlers/meta.go` does not, because it ships the node struct as it is.
     Without this line a link the server will not follow appears on Recent,
     Starred, a tag view or the Home tray as a plain file with no badge and no
     explanation — the same fix reaching the folder listing and stopping at
     the view beside it, which is the split lesson #174 was written about. */
  const isSymlink = row.type === 'symlink';
  /* A row with no `size` is one the server will not size for this person
     (GitHub #149: nothing in it is theirs any more, or their part could not be
     counted). It stays undefined, so formatNodeSize draws "-", not "0 B". */
  const size = typeof row.size === 'number' ? row.size : undefined;
  const id = typeof row.id === 'number' ? row.id : undefined;
  /* ⚠⚠ THE CONTEXT MENU MUST BE THE SAME EVERYWHERE (owner, 2026-09-19). The
     menu gates Rename / Delete / Move to / Share on the row's own `perm` and
     on the storage's `read_only` — a folder listing carries both, and until
     these two lines a Recent / Starred / tag / Home row carried neither, so
     the menu fell back to the folder opened LAST: nothing on the landing page
     (every write verb gone), or a stale writable folder (every write verb
     offered on a read-only mount). The row says for itself what may be done
     to it, because in these views there is no folder to ask.
     `read_only` prefers the server's word and falls back to the host's own
     storage list for a server that predates the field. */
  const perm =
    typeof row.perm === 'string' && PERM_LEVELS.has(row.perm)
      ? (row.perm as FileNode['perm'])
      : undefined;
  const hostReadOnly = configured.find((s) => s.name === storageName)?.readOnly === true;
  const readOnly = typeof row.read_only === 'boolean' ? row.read_only : hostReadOnly;
  return {
    type: isDir ? 'dir' : 'file',
    sha256: typeof row.sha256 === 'string' ? row.sha256 : undefined,
    sha256_state: row.sha256_state === 'none' || row.sha256_state === 'outdated' ? row.sha256_state : undefined,
    id,
    /* tablo:t1 — ⚠⚠ THE DATE. A node row carries `backend_mtime` (what the
       storage says) and `db_mtime` (what our last scan recorded) as RFC3339
       strings; `FileNode.last_modified` is unix MILLISECONDS. Nothing mapped
       between the two, so every row from Recent, Starred and a tag view
       arrived with no date at all — measured on Recent: eleven rows, eleven em
       dashes in the Modified column, and a Modified column header you could
       click that then sorted nothing. It also made the date grouping this view
       is supposed to show impossible, because every row fell in the "No date"
       bucket. Storage first: `backend_mtime` is the file's own truth and
       `db_mtime` only says when we last looked at it. */
    last_modified: rowMillis(row.backend_mtime) ?? rowMillis(row.db_mtime),
    path: storageName ? `${storageName}://${rel}` : rel,
    basename: name,
    extension: isDir
      ? ''
      : name.includes('.')
        ? (name.split('.').pop() || '').toLowerCase()
        : '',
    storage: storageName,
    visibility: 'private',
    size,
    file_size: size,
    mime_type: typeof row.mime === 'string' ? row.mime : '',
    ...(perm ? { perm } : {}),
    read_only: readOnly,
    /* #207 (0.54) — whether the row is starred is the row's own fact: the
       server puts `starred: true` on every listing and view row it answers
       (handlers/meta.go), and the explorer no longer fetches a star list of
       its own to match ids against. Dropped here, every Starred / Recent /
       tag / Home row read as unstarred, so the menu offered "Star" on a file
       in Starred and the inline star was hollow. */
    ...(row.starred === true ? { starred: true } : {}),
    /* ...and WHY it will not open, under the folder listing's own name: the
       node row carries the reason the sync recorded (`link_state`, migration
       00098), so the badge here says "Outside storage" exactly where the
       folder says it. A row without one reads as the general "Link". */
    ...(isSymlink
      ? {
          symlink: true,
          ...(typeof row.link_state === 'string' && row.link_state ? { link_state: row.link_state } : {}),
        }
      : {}),
    /* issue #104 - an entry the storage could not answer for. The raw node
       row carries the flag and the storage's answer under the same names the
       folder listing uses, so Recent, Starred, a tag view and Home badge it
       and refuse it exactly as the folder does (lib/unavailable). */
    ...(row.unavailable === true
      ? {
          unavailable: true,
          ...(typeof row.unavailable_reason === 'string' ? { unavailable_reason: row.unavailable_reason } : {}),
        }
      : {}),
    // ⚠⚠ The SERVER's `thumb_url`, never one built here. It used to be
    // `/api/files/thumb/<id>` for every file, and the endpoint answers
    // `404 "not ready"` for everything it has not rendered — a docx, a
    // markdown note, a diagram: opening Recent with ten such files fired ten
    // requests and all ten 404'd (2026-09-21). The rows now carry the URL
    // exactly when there is an image behind it (handlers/meta.go, the folder
    // listing's rule), so a file with none is never asked about.
    thumb_url: !isDir && typeof row.thumb_url === 'string' && row.thumb_url ? row.thumb_url : undefined,
    /* wiring:e2 names — the encrypted folder the row sits in (the server
       answers it for rows outside a folder listing). The explorer's name view
       reads it to name the row, and openNode to open it in its folder. */
    ...(typeof row.e2e_root === 'string' && row.e2e_root ? { e2e_root: row.e2e_root } : {}),
    /* #189 - how the file is end-to-end encrypted, as the SERVER stamps the
       row (`folder` / `vault` / `file`, handlers/meta.go, the folder
       listing's rule). An app's interface opened from Recent, Starred, a tag
       view or Home is handed it as is (FileInfo.encrypted); dropped here, it
       was told an encrypted file is not. */
    ...(isEncryptedKind(row.encrypted) ? { encrypted: row.encrypted } : {}),
    /* #630 - in an encrypted folder, and not encrypted (lib/plaintextRow). */
    ...(row.plaintext === true ? { plaintext: true } : {}),
    /* An upload that did not reach the storage (lib/notSaved). */
    ...(row.transfer_state === 'failed' ? { transfer_state: 'failed' } : {}),
    extra_metadata: {},
  } as unknown as FileNode;
}
