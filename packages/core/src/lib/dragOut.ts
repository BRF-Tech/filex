/**
 * Dragging files OUT of filex — onto the desktop, into another app.
 *
 * There are exactly two ways a page can hand real files to the operating
 * system, and filex uses both because neither one alone covers the ask:
 *
 * 1. **`DownloadURL`** (any Chromium browser, so the web explorer AND the
 *    desktop app get it for free). One `dataTransfer.setData('DownloadURL',
 *    'mime:name:url')` and the browser downloads that URL into wherever the
 *    drop landed. Costs nothing until the drop happens — but Chromium carries
 *    exactly ONE such entry, so a folder or selection travels as one ZIP, and the URL is
 *    fetched by the browser's own download stack, which sends cookies but no
 *    Authorization header (see `canDownloadUrlDrag`).
 *
 * 2. **A native OS drag** (`webContents.startDrag`, desktop app only). Takes a
 *    list of real paths, so folders and multi-selections drop as separate real
 *    files — the WinRAR gesture. The catch is in the word *real*: the shell
 *    copies the bytes at DROP time, from a path, so the file has to be on this
 *    computer BEFORE the drag starts. There is no lazy/virtual-file API to
 *    borrow (that is a Win32 `IDataObject` affair Chromium does not expose).
 *
 * ⚠ The native drag REPLACES the HTML5 drag — `startDrag` requires
 * `preventDefault()` on `dragstart`, and after that the app's own drop targets
 * see an OS file drag instead of `application/x-brf-files`. Dropping a row on a
 * folder inside filex would then UPLOAD the temp copy back to the server: a
 * round trip of the same bytes, a copy instead of a move, and the original left
 * behind. That is what `beginNativeDrag` is for — the payload is remembered on
 * this side, and every drop target asks `internalDragItems(ev)` rather than
 * reading the dataTransfer directly. An OS drag we started is still an internal
 * drag when it lands inside our own window.
 *
 * Because the bytes must exist first, the shell prepares a small selection
 * when it is ticked, and waits a moment for one that was not. What takes
 * longer leaves as an empty stand-in the shell fills in where it was dropped,
 * and can be dragged again, whole, once it is ready.
 */

import { rowInEncryptedFolder, type EncryptedRowLike } from './encryptedRow';

export interface DragItem {
  path: string;
  basename: string;
  type: 'file' | 'dir';
  /** Bytes and last-modified time as listed: the desktop shell waits for a
   *  small file, and never hands over a copy of an older version. */
  size?: number;
  modified?: number;
}

export const FE_DND_MIME = 'application/x-brf-files';
export const FE_DND_SRC_MIME = 'application/x-brf-files-src';

/** An OS drag this window started, and where it came from. */
interface NativeDrag {
  items: DragItem[];
  origin: string;
  startedAt: number;
}

let native: NativeDrag | null = null;

/**
 * A native drag has no `dragend` on our side (the HTML5 one never started), so
 * the record is dropped by whoever notices the gesture is over — a drop we
 * handled, a pointerup, or this ceiling. Five minutes is far longer than any
 * drag and short enough that a stale record cannot outlive the user's memory
 * of it.
 */
const NATIVE_DRAG_TTL_MS = 5 * 60_000;

export function beginNativeDrag(items: DragItem[], origin: string): void {
  native = { items: items.slice(), origin, startedAt: Date.now() };
}

export function endNativeDrag(): void {
  native = null;
}

export function activeNativeDrag(): NativeDrag | null {
  if (!native) return null;
  if (Date.now() - native.startedAt > NATIVE_DRAG_TTL_MS) {
    native = null;
    return null;
  }
  return native;
}

/**
 * True when this drag is filex's own — either the HTML5 payload is on the
 * dataTransfer, or we are mid-native-drag. Safe to call from `dragover`, where
 * `getData` is blocked and only `types` may be read.
 */
export function hasInternalDrag(ev: DragEvent): boolean {
  if (ev.dataTransfer?.types.includes(FE_DND_MIME)) return true;
  return activeNativeDrag() !== null;
}

/**
 * True only when files are being dragged INTO the page from the operating
 * system (a file manager, the desktop). Filters out:
 *   - internal row drags (FE_DND_MIME present), and an OS drag this window
 *     started itself (the desktop app's native drag also carries 'Files',
 *     but dropping it back is a move, not an upload of the same bytes);
 *   - browser image drags (`<img draggable=true>` on this page or across
 *     pages): the HTML5 `Files` type is leaky and appears when dragging any
 *     image element even though no real file is moving, so
 *     `dataTransfer.items[*].kind === 'file'` is the signal for an actual OS
 *     file. Some browsers expose `items` early in the drag, others only on
 *     drop; Firefox during dragover sometimes reports 0 items, and then the
 *     `Files` type is all there is.
 *
 * Safe in `dragover` (reads `types` and `items` kinds, never data). One copy
 * for the explorer's upload drop and the folders that open under a drag
 * (task #230).
 */
export function isExternalFileDrag(ev: DragEvent): boolean {
  const dt = ev.dataTransfer;
  if (!dt) return false;
  if (dt.types && Array.from(dt.types).includes(FE_DND_MIME)) return false;
  if (activeNativeDrag()) return false; /* wiring:f1 */
  if (dt.items && dt.items.length > 0) {
    for (const it of Array.from(dt.items)) {
      if (it.kind === 'file') return true;
    }
    return false;
  }
  return dt.types ? Array.from(dt.types).includes('Files') : false;
}

/** The dragged rows, from whichever of the two drag mechanisms is in play. */
export function internalDragItems(ev: DragEvent): DragItem[] | null {
  const raw = ev.dataTransfer?.getData(FE_DND_MIME);
  if (raw) {
    try {
      const parsed = JSON.parse(raw) as DragItem[];
      return Array.isArray(parsed) && parsed.length > 0 ? parsed : null;
    } catch {
      return null;
    }
  }
  const n = activeNativeDrag();
  return n && n.items.length > 0 ? n.items : null;
}

/** The folder a drag started from — the origin stamp used by move ops. */
export function internalDragOrigin(ev: DragEvent): string | undefined {
  const v = ev.dataTransfer?.getData(FE_DND_SRC_MIME);
  if (v) return v;
  return activeNativeDrag()?.origin || undefined;
}

/**
 * Can this install hand a plain URL to the browser's download stack?
 *
 * Only when the credential travels on its own: a cookie session (the web
 * explorer) or no auth at all. With a bearer token the page holds the
 * credential and the download would arrive unauthenticated — a drop that
 * silently produces a 401 page named like the file is worse than a drop that
 * does nothing. The desktop app (bearer) uses the native path instead, and a
 * bearer page in a browser (the admin SPA) hands over a minted link — see
 * `createDragLinks`.
 */
export function canDownloadUrlDrag(auth: unknown): boolean {
  const kind = authKindOf(auth);
  return kind === undefined || kind === 'none' || kind === 'csrf';
}

/** `AuthConfig` carries the strategy as `kind`, or as `type` in the 0.1.0
 *  shape embedders still pass. Both mean the same thing here. */
export function authKindOf(auth: unknown): string | undefined {
  if (!auth || typeof auth !== 'object') return undefined;
  const a = auth as { kind?: unknown; type?: unknown };
  const raw = typeof a.kind === 'string' ? a.kind : typeof a.type === 'string' ? a.type : undefined;
  return raw;
}

/**
 * The `DownloadURL` value Chromium wants: `<mime>:<filename>:<absolute url>`.
 *
 * ⚠ Absolute. A relative URL is accepted by `setData` and then fails to
 * resolve in the browser process, which is a drop that quietly does nothing.
 *
 * ⚠ The type is its essence only (`text/plain`, not `text/plain;
 * charset=utf-8`, which is what a share link's file and many rows carry):
 * Chromium cuts the value at its first two colons, and a parameter may hold
 * one (`boundary="a:b"`), which would move the cut into the type and make the
 * address a piece of the name. Anything that is not a plain `type/subtype` is
 * sent as `application/octet-stream`.
 */
export function downloadUrlPayload(item: DragItem, url: string, mime?: string): string | null {
  if (item.type !== 'file') return null;
  let abs = url;
  try {
    abs = new URL(url, typeof location !== 'undefined' ? location.href : undefined).toString();
  } catch {
    return null;
  }
  if (!/^https?:/i.test(abs)) return null;
  const name = item.basename.replace(/[:\r\n]/g, '_');
  const type = (mime ?? '').split(';')[0]!.trim();
  return `${/^[\w.+-]+\/[\w.+-]+$/.test(type) ? type : 'application/octet-stream'}:${name}:${abs}`;
}

/**
 * #240 - one file, or a folder's archive, dragged out of a page onto the
 * desktop: its `DownloadURL`, set on the drag as it starts.
 *
 * Chromium fetches the address at the drop and saves the answer under `name`
 * (lib/dragOut `downloadUrlPayload`); Firefox and Safari ignore the type, and
 * their drop carries the link the element already offers (a shortcut on the
 * desktop, or nothing), as it did before. `url` must be an address that
 * serves the file or fails - never a page, which would be saved under the
 * file's name (usePublicLink `shareDragUrl` says how a share link's does).
 * Reports whether the drag now carries the file.
 */
export function dragOutDownload(ev: DragEvent, name: string, url: string, mime?: string): boolean {
  const dt = ev.dataTransfer;
  if (!dt || !name) return false;
  const payload = downloadUrlPayload({ path: '', basename: name, type: 'file' }, url, mime);
  if (!payload) return false;
  try {
    dt.setData('DownloadURL', payload);
  } catch {
    return false;
  }
  return true;
}

/** Stable key for "is the shell's prepared set still the one being dragged?" */
export function dragKey(items: Array<{ path: string }>): string {
  return items
    .map((i) => i.path)
    .sort()
    .join(String.fromCharCode(0));
}

/* === #71 — a minted link for a session the browser cannot sign ===========
 *
 * A bearer page (the admin SPA) cannot give `DownloadURL` its plain download
 * URL: the browser's download stack sends no Authorization header. The server
 * mints a short-lived, single-use, credential-free link to one file instead
 * (`requestFileLink`). The catch is WHEN: `dragstart` must fill the
 * dataTransfer synchronously — it is writable during that event and never
 * after — so a link asked for at dragstart arrives too late, every time. It
 * has to exist before the drag begins.
 *
 * So the explorer asks while the pointer rests on a row and again on the press
 * (`warm`), and `dragstart` only reads what is already here (`take`). A person
 * hovers before pressing and presses before moving the few pixels that start
 * a drag; a mint is one small POST answered from the catalogue, not the
 * storage. When it has still not answered, the drag goes without a
 * `DownloadURL` — it never waits and never guesses.
 *
 * Three rules keep that cheap and honest:
 *   - one mint in flight at a time, and the rows a pointer crossed meanwhile
 *     collapse to the LAST one — sweeping across forty rows is two requests,
 *     not forty;
 *   - a link is handed out once: the server consumes it with the download it
 *     starts, so a second drag of the same row needs a new one;
 *   - a link close to its end is refreshed on the next hover/press, and is not
 *     handed out at all in its last seconds — a drop on a lapsed link is a 410
 *     the person only sees as a failed download.
 */

/** A minted link, and how long the server said it lives. */
export interface MintedLink {
  url: string;
  ttlMs: number;
}

export interface DragLinks {
  /** Get a link for this file ready (hover / press). Cheap to call often. */
  warm(path: string): void;
  /** The live link for this file, handed out ONCE; null when there is none. */
  take(path: string): string | null;
  /** False once the server has shown it cannot mint file links. */
  readonly supported: boolean;
}

export interface DragLinkOptions {
  now?: () => number;
  /** Below this much life left, the next warm mints a fresh link. */
  refreshBelowMs?: number;
  /** Below this much life left, a link is no longer handed to a drag. */
  usableAboveMs?: number;
  /** How long a refused mint is not asked again for the same file. */
  failPauseMs?: number;
  /** How many links are kept at once. */
  max?: number;
  /** Called once when the server turns out not to mint file links. */
  onUnsupported?: () => void;
}

export function createDragLinks(
  mint: (path: string) => Promise<MintedLink | null>,
  opts: DragLinkOptions = {},
): DragLinks {
  const cache = createLinkCache(mint, opts);
  return {
    warm: (path) => cache.warm(path, path),
    take: (path) => cache.take(path)?.url ?? null,
    get supported() {
      return cache.supported;
    },
  };
}

/** A drag ZIP link: the server's file name travels with its URL. */
export type ArchiveDragLink = MintedLink & { name: string };

export interface ArchiveDragLinkOptions extends DragLinkOptions {
  /**
   * The most rows one link may name (`capabilities.drag_zip.max_paths`); the
   * server answers 413 above it. Undefined: the server mints no drag ZIP (an
   * older one, or nobody signed in), and nothing is asked.
   */
  maxPaths?: () => number | undefined;
}

/**
 * #235 — a folder or several rows take Chromium's single `DownloadURL` slot as
 * ONE streaming ZIP, behind a link the server mints for 60 seconds and one use.
 *
 * ⚠⚠ Asked for ONLY on the press that may start a drag (FileExplorer
 * `onRowPointerPress`, the palette's press on a hit): never on a hover, never
 * when the selection changes, never on a key. 0.69's first cut minted on all
 * three, so walking a folder with the arrow keys cost a request per row. A
 * file's own link (`createDragLinks`) is still warmed on hover too - that is
 * one small mint per file, where a ZIP link names whole folders.
 *
 * The cache key is a short fingerprint of the selection (`selectionKey`), not
 * its paths: a selection of thousands of rows is held as one short string per
 * entry, and its paths only while its one request is being made. A selection
 * past `maxPaths` asks for nothing at all, instead of a 413 every 30 seconds.
 */
export function createArchiveDragLinks(
  mint: (paths: string[]) => Promise<ArchiveDragLink | null>,
  opts: ArchiveDragLinkOptions = {},
) {
  const cache = createLinkCache<ArchiveDragLink, string[]>(mint, opts);
  return {
    warm(rows: readonly DragOutRow[], inEncryptedFolder = false) {
      if (rows.length === 1 && rows[0]?.type !== 'dir') return;
      const max = opts.maxPaths?.();
      if (!max || rows.length > max) return;
      const items = dragOutItems(rows, { inEncryptedFolder });
      if (!items || items.length > max) return;
      cache.warm(selectionKey(items), items.map((item) => item.path));
    },
    attach(ev: DragEvent, items: readonly DragItem[]): boolean {
      const link = cache.take(selectionKey(items));
      return !!link && dragOutDownload(ev, link.name, link.url, 'application/zip');
    },
    /** False once the server has shown it mints no drag ZIP (no `mode` echo). */
    get supported() {
      return cache.supported;
    },
  };
}

/* Two 32-bit multiplicative hashes run side by side over the paths (the
 * cyrb53 construction): 53 bits, so two selections a person makes in one
 * minute never share a key. */
const KEY_SEED_A = 0xdeadbeef;
const KEY_SEED_B = 0x41c6ce57;
const KEY_MUL_A = 2654435761;
const KEY_MUL_B = 1597334677;
const KEY_MIX_A = 2246822507;
const KEY_MIX_B = 3266489909;
/** Between two paths, so ['ab', 'c'] and ['a', 'bc'] differ. */
const KEY_SEPARATOR = 0x1f;
const KEY_HIGH_BITS = 2097151;
const KEY_WORD = 4294967296;

/**
 * A short fingerprint of a selection: how many rows, and a 53-bit hash of
 * their paths in order. Never the paths themselves - a cache of 32 selections
 * of thousands of rows each was megabytes of strings.
 */
export function selectionKey(items: readonly { path: string }[]): string {
  let a = KEY_SEED_A;
  let b = KEY_SEED_B;
  for (const item of items) {
    const p = item.path;
    for (let i = 0; i < p.length; i++) {
      const c = p.charCodeAt(i);
      a = Math.imul(a ^ c, KEY_MUL_A);
      b = Math.imul(b ^ c, KEY_MUL_B);
    }
    a = Math.imul(a ^ KEY_SEPARATOR, KEY_MUL_A);
    b = Math.imul(b ^ KEY_SEPARATOR, KEY_MUL_B);
  }
  a = Math.imul(a ^ (a >>> 16), KEY_MIX_A) ^ Math.imul(b ^ (b >>> 13), KEY_MIX_B);
  b = Math.imul(b ^ (b >>> 16), KEY_MIX_A) ^ Math.imul(a ^ (a >>> 13), KEY_MIX_B);
  return `${items.length}:${(KEY_WORD * (KEY_HIGH_BITS & b) + (a >>> 0)).toString(36)}`;
}

/**
 * The cache both kinds of link share: one mint in flight, the last request
 * queued, a link handed out once, a refusal paused. `key` names an entry;
 * `arg` is what the mint is asked with (the path for a file, the selection's
 * paths for a ZIP) and is held only until its request starts.
 */
function createLinkCache<T extends MintedLink, A>(mint: (arg: A) => Promise<T | null>, opts: DragLinkOptions) {
  const now = opts.now ?? (() => Date.now());
  const refreshBelow = opts.refreshBelowMs ?? 30_000;
  const usableAbove = opts.usableAboveMs ?? 5_000;
  const failPause = opts.failPauseMs ?? 30_000;
  const max = opts.max ?? 32;
  const links = new Map<string, { link: T; expiresAt: number }>();
  const pausedUntil = new Map<string, number>();
  let inflight: string | null = null;
  let queued: { key: string; arg: A } | null = null;
  let supported = true;

  function remaining(key: string): number {
    const e = links.get(key);
    return e ? e.expiresAt - now() : -Infinity;
  }

  function start(key: string, arg: A) {
    inflight = key;
    // A throw from `mint` itself is a refusal like any other, not a crash of
    // the hover that asked.
    const started = now();
    let pending: Promise<T | null>;
    try {
      pending = mint(arg);
    } catch (err) {
      pending = Promise.reject(err);
    }
    pending
      .then((got) => {
        if (got === null) {
          if (supported) {
            supported = false;
            links.clear();
            opts.onUnsupported?.();
          }
          return;
        }
        links.delete(key);
        links.set(key, { link: got, expiresAt: started + got.ttlMs });
        while (links.size > max) {
          const oldest = links.keys().next().value;
          if (oldest === undefined) break;
          links.delete(oldest);
        }
      })
      .catch(() => {
        pausedUntil.set(key, now() + failPause);
        if (pausedUntil.size > max) pausedUntil.delete(pausedUntil.keys().next().value!);
      })
      .finally(() => {
        inflight = null;
        const next = queued;
        queued = null;
        if (next) warm(next.key, next.arg);
      });
  }

  function warm(key: string, arg: A) {
    if (!supported || !key) return;
    if (remaining(key) > refreshBelow) return;
    const paused = pausedUntil.get(key);
    if (paused !== undefined) {
      if (paused > now()) return;
      pausedUntil.delete(key);
    }
    if (inflight === key) return;
    if (inflight !== null) {
      queued = { key, arg };
      return;
    }
    start(key, arg);
  }

  function take(key: string): T | null {
    const e = links.get(key);
    if (!e) return null;
    links.delete(key);
    return e.expiresAt - now() > usableAbove ? e.link : null;
  }

  return {
    warm,
    take,
    get supported() {
      return supported;
    },
  };
}

/** What `mayDragOut` / `mayMintDragLink` read of a row or a search hit. */
export type DragLinkRow = EncryptedRowLike & { type?: string; basename?: string; vault_root?: string | null };

/**
 * A row as a drag hands it on: the item itself (path, name, kind) and what
 * says whether it may leave the window - a listing row (`FileNode`) and a
 * ⌘K hit (lib/searchHit `hitItem`) both carry it, as the server stamped it.
 */
export type DragOutRow = DragItem & EncryptedRowLike & { vault_root?: string | null };

/**
 * wiring:e2, #243 — may this row be handed OUT of the window: to the OS as a
 * file or a folder (the desktop shell's drag), or to the browser's download
 * stack (`DownloadURL`)? Not when it is inside an encrypted folder or a vault,
 * or is one (lib/encryptedRow rowInEncryptedFolder; `vault_root` on a vault's
 * own rows), and never the trash.
 *
 * The bytes behind such a row's URL are ciphertext, and the OS would save them
 * under the file's name as if they were the document. A vault's row is worse:
 * it exists only in this tab and its path names the file in plaintext, so
 * handing it to the download stack or the shell sends that name to the server.
 * A single encrypted file (`.fxe`, `encrypted: 'file'`) is the exception: it
 * IS the file, carrying its own key slots.
 *
 * ⚠ The ROW says it (the server's `encrypted` / `e2e_root`), not the folder
 * on screen: a ⌘K hit, a row on Recent, Starred, a tag view or a search sits
 * in an encrypted folder while a plain one is open. Before task #243 the
 * explorer read only the open folder, and the hit and the listing's drag kept
 * path, name and kind - so such a row went out.
 */
export function mayDragOut(row: DragLinkRow | null | undefined): boolean {
  return (
    !!row &&
    row.basename !== '.trash' &&
    !rowInEncryptedFolder(row) &&
    !(typeof row.vault_root === 'string' && row.vault_root !== '')
  );
}

/** The item a drag hands on - path, name, kind, size and time, and nothing
 *  else - for the shell's hook and the in-app payload. */
export function dragItemOf(row: DragItem & { last_modified?: number }): DragItem {
  const item: DragItem = { path: row.path, basename: row.basename, type: row.type };
  if (typeof row.size === 'number') item.size = row.size;
  const modified = row.modified ?? row.last_modified;
  if (typeof modified === 'number') item.modified = modified;
  return item;
}

/**
 * The rows a drag may hand out of the window, as plain items - or null when
 * it may hand out none: the drag started in an encrypted folder or a vault
 * (`inEncryptedFolder`, the pane's own listing: a folder row inside one says
 * nothing of it itself), or one of the rows may not leave (`mayDragOut`).
 * All or nothing, like the drag: a selection is one gesture.
 *
 * Refused, the drag stays filex's own - a move onto a folder in this window
 * still works; nothing is handed to the OS or the download stack.
 */
export function dragOutItems(
  rows: ReadonlyArray<DragOutRow>,
  opts: { inEncryptedFolder?: boolean } = {},
): DragItem[] | null {
  if (opts.inEncryptedFolder || rows.length === 0) return null;
  if (!rows.every((r) => mayDragOut(r))) return null;
  return rows.map(dragItemOf);
}

/**
 * #71, wiring:e2 — may the explorer ask the server for a drag-out link to this
 * row (`createDragLinks().warm`)? Only for a file the drag may hand out
 * (`mayDragOut`): a link minted for any other row is never used. In a vault
 * the mint is worse than useless: a vault's row exists only in this tab and
 * its path names the file in plaintext, and the mint posts that path to the
 * server - the name the vault keeps from it (e2e 236).
 */
export function mayMintDragLink(row: DragLinkRow | null | undefined): boolean {
  return !!row && row.type === 'file' && mayDragOut(row);
}

/** One report of a drop being filled in (ExplorerConfig.dragOut.onProgress). */
export interface DragProgressLike {
  done: number;
  total: number;
  name?: string;
  /** Where it was dropped: set once the drop has landed. */
  dropped?: string;
  finished?: boolean;
  error?: string;
  /** Files written into the drop so far (inside folders too). */
  files?: number;
  /** Bytes that have arrived, and how many there will be when that is known. */
  bytes?: number;
  size?: number;
  /** All of it is on this computer: the next drag hands over whole files. */
  ready?: boolean;
  /** Something of a dragged folder is not in its ZIP. */
  incomplete?: boolean;
  /** A folder inside it is encrypted, and left as it is. */
  locked?: boolean;
  /** The server gave no answer: the copy kept on this computer went out. */
  offline?: boolean;
}

/** The reasons a shell gives by code (`error`), each with words of its own
 *  (`dragout.error.<code>`). Anything else it says is shown as it is. */
export const DRAG_ERRORS = [
  'too_large',
  'too_many_files',
  'unreachable',
  'no_access',
  'gone',
  'busy',
  'disk_full',
  'not_written',
  'failed',
] as const;

type Words = (key: string, vars?: Record<string, string | number>) => string;

/** What went wrong, in the reader's language. */
export function dragErrorText(error: string, t: Words): string {
  if (error === 'drop_not_found') return t('dragout.not_found');
  // Not only too large to be kept ready: this shell has no other way either.
  if (error === 'too_large_to_drag') return t('dragout.error.too_large');
  return (DRAG_ERRORS as readonly string[]).includes(error) ? t(`dragout.error.${error}`) : error;
}

export type DragProgressSay =
  | { kind: 'flash'; message: string }
  /** A line held on screen until the next report: the work is still going. */
  | { kind: 'hold'; message: string; stoppable: boolean }
  /** The work the held line was about is over, with nothing to say. */
  | { kind: 'clear' }
  | null;

/**
 * What the explorer says about a drop being filled in.
 *
 * ⚠ After the drop the desktop app downloads what was dragged into the place
 * it was dropped. The explorer said "Downloading…" for 2.5 s once per dragged
 * item — one folder, one toast — and then nothing until the end, however many
 * minutes and files that was, with no way to stop it. While it runs the line
 * now stays, counts the files written so far, and offers Stop when the shell
 * can stop it; the end is said once.
 */
export function sayDragProgress(
  p: DragProgressLike,
  opts: { quiet: boolean; stoppable: boolean; t: Words },
): DragProgressSay {
  const { t } = opts;
  const afterDrop = !!p.dropped;
  if (p.error === 'drop_not_found') return { kind: 'flash', message: t('dragout.not_found') };
  if (p.error === 'cancelled') return { kind: 'flash', message: t(afterDrop ? 'dragout.stopped' : 'dragout.prepare_stopped') };
  // What went out and is not all the person may take it for: never "finished".
  const remarks = [
    p.incomplete ? t('dragout.incomplete') : '',
    p.locked ? t('dragout.locked') : '',
    p.offline ? t('dragout.offline') : '',
  ].filter(Boolean);
  if (p.ready) return { kind: 'flash', message: [t('dragout.ready'), ...remarks].join(' ') };
  // Too large to be kept ready here. A drop into a folder is filled in all the
  // same, and one that was not found says so itself.
  if (p.error === 'too_large' && !afterDrop) return { kind: 'clear' };
  // A line of an earlier drag may be on screen, whoever ended it.
  if (p.error) return afterDrop || !opts.quiet ? { kind: 'flash', message: dragErrorText(p.error, t) } : p.finished ? { kind: 'clear' } : null;
  if (p.finished && remarks.length > 0 && !(opts.quiet && !afterDrop)) return { kind: 'flash', message: remarks.join(' ') };
  if (afterDrop) {
    if (p.finished) return { kind: 'flash', message: t('dragout.done') };
    return {
      kind: 'hold',
      message: p.files ? t('dragout.downloading_n', { n: p.files }) : t('dragout.downloading'),
      stoppable: opts.stoppable,
    };
  }
  if (p.finished) return { kind: 'clear' };
  if (opts.quiet) return null;
  const pct = p.size && p.bytes ? Math.min(99, Math.floor((p.bytes / p.size) * 100)) : 0;
  return {
    kind: 'hold',
    message: pct ? t('dragout.preparing_pct', { pct }) : t('dragout.preparing'),
    stoppable: opts.stoppable,
  };
}
