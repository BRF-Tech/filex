// Realtime (WebSocket) client for filex live collaboration, bundled into the
// core explorer so EVERY consumer — the native panel AND the vendored
// webcomponent embedded in host apps — gets live folder updates + presence.
//
// Auth: the browser's native WebSocket can't set an Authorization header and,
// when embedded, connects cross-origin to fm.example.com. So instead of a header we
// fetch a short-lived, single-use TICKET through the host's normal API (which
// injects the real token server-side) and open `wss://…/api/ws?ticket=<t>`.
// The durable token never reaches the browser.
//
// Degradation: if the ticket or the socket is unavailable (old backend, blocked
// upgrade, unsupported env), `onFallback(true)` fires so the consumer can fall
// back to plain API polling. The page always keeps working — every send is
// guarded, connect() is wrapped, and a socket given up is still asked for now
// and then.
//
// Signed out: the server closes a socket whose sign-in ended, and answers the
// next ticket 401. The client stops there - no more attempts and no polling,
// which would be refused as well - until the person opens another folder.

import type { SealedE2eNote } from './e2enote';

export interface PresenceUser {
  id: number;
  /** Stable identity key from the server (user id + optional per-end-user
   *  presence key). Distinguishes end users sharing one proxy token — use it
   *  for list keys and colours instead of `id`. */
  uid?: string;
  name: string;
  file?: string;
  /** Profile picture (a small data: URI, or a URL) for this person, when their
   *  filex account has one. Absent → the strip draws initials, as it always
   *  did. Set from the ACCOUNT, so a session, the desktop app and any API key
   *  minted under the same user all show the same face. */
  avatar?: string;
}

export interface ChangeMessage {
  type: 'change';
  path: string;
  action: string; // create | delete | rename | move | upload | modify
  name?: string;
  new_name?: string;
}

export interface PresenceMessage {
  type: 'presence';
  path: string;
  users: PresenceUser[];
}

/**
 * wiring:e2 vault - a vault committed a generation, or its write lock changed
 * hands (docs/E2E-VAULT-FORMAT.md → "Audit and events"). `path` is the vault
 * folder's wire path; nothing below it is ever named.
 */
export interface VaultMessage {
  type: 'vault.generation' | 'vault.lock';
  path: string;
  generation?: number;
  held?: boolean;
  holder?: { name?: string; client?: string; label?: string } | null;
}

/** An app's approved version changed (instance-wide, not about any folder). */
export interface AppUpdatedMessage {
  type: 'app.updated';
  app: string;
  version: string;
}

/**
 * #196 - what this person may do may have changed: a grant, a role, a group, a
 * permission rule, the tenant's encryption policy or an approval. The explorer
 * asks the answers its menus depend on again (lib/menuAnswers). It names no
 * path, no person and no reason; `scope: 'all'` says everybody connected was
 * told (a change whose people the server did not look up), so the explorers
 * spread their questions over a moment.
 */
export interface AccessChangedMessage {
  type: 'access.changed';
  scope?: 'all';
}

/**
 * This person's bell has something new: ask for it now rather than at the next
 * poll. It names no event and no count; `scope: 'all'` says everybody connected
 * was told, so the bells spread their questions over a moment.
 */
export interface BellChangedMessage {
  type: 'bell.changed';
  scope?: 'all';
}

/**
 * What the installed apps offer may have changed (one was installed, updated,
 * switched or removed, its actions or which app opens a kind of file were
 * changed). It names no app and no version; `scope: 'all'` says everybody
 * connected was told, so the pages spread their questions over a moment.
 */
export interface AppsChangedMessage {
  type: 'apps.changed';
  scope?: 'all';
}

/** One connection in an encrypted folder, as the SERVER knows it. */
export interface E2eMember {
  conn: number;
  user: number;
  uid: string;
  name: string;
  avatar?: string;
}

/**
 * #630 - this connection is a member of an encrypted folder's channel. `now`
 * is the server's clock (E2eNoteChannel.joined). It comes again after every
 * reconnect.
 */
export interface E2eJoinedMessage {
  type: 'e2e.joined';
  path: string;
  conn: number;
  now: number;
  members: E2eMember[];
}

/** #630 - it is not one, or not any more: `forbidden`, `not_found`,
 *  `not_encrypted`, `unavailable` or `too_many`. */
export interface E2eLeftMessage {
  type: 'e2e.left';
  path: string;
  error: string;
}

/** #630 - a sealed note of another member (lib/e2enote opens it). */
export interface E2eNoteMessage extends SealedE2eNote {
  type: 'e2e.note';
  path: string;
  from: E2eMember;
}

export interface WsTicket {
  ticket: string;
  ws_url: string;
}

export interface RealtimeHandlers {
  onChange?: (msg: ChangeMessage) => void;
  onPresence?: (msg: PresenceMessage) => void;
  onAppUpdated?: (msg: AppUpdatedMessage) => void;
  /** wiring:e2 vault */
  onVault?: (msg: VaultMessage) => void;
  /** #196 - `all`: everybody connected heard it, not only this person. */
  onAccessChanged?: (ev: { all: boolean }) => void;
  /** `all` as in onAccessChanged. */
  onBellChanged?: (ev: { all: boolean }) => void;
  /** What the installed apps offer may have changed. `all` as above. */
  onAppsChanged?: (ev: { all: boolean }) => void;
  onE2eJoined?: (msg: E2eJoinedMessage) => void;
  onE2eLeft?: (msg: E2eLeftMessage) => void;
  onE2eNote?: (msg: E2eNoteMessage) => void;
  onStatus?: (connected: boolean) => void;
  /** Fires true when the live socket is unavailable (consumer should poll),
   *  false when a live socket is (re)established. */
  onFallback?: (active: boolean) => void;
}

export interface RealtimeOptions {
  /** Fetch a fresh ticket (single-use) via the host API. null → no live socket
   *  for now; an error with `status` 401 → signed out, not asked again. */
  getTicket: () => Promise<WsTicket | null>;
  handlers: RealtimeHandlers;
}

const PING_INTERVAL_MS = 25_000;
const MAX_BACKOFF_MS = 15_000;
const MAX_RETRIES = 6;
/** How often a socket that was given up is still asked for, while the consumer
 *  polls. */
const FALLBACK_RETRY_MS = 30_000;

export class RealtimeClient {
  private ws: WebSocket | null = null;
  private opts: RealtimeOptions;
  private closed = false;
  private connecting = false;
  private retries = 0;
  private fallback = false;
  private signedOut = false;
  private pingTimer: ReturnType<typeof setInterval> | null = null;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;

  // Last-known intent, replayed on (re)connect.
  private currentPath: string | null = null;
  private currentFocus: string | null = null;
  private readonly e2eFolders = new Set<string>();

  constructor(opts: RealtimeOptions) {
    this.opts = opts;
    if (typeof window !== 'undefined') window.addEventListener('online', this.onOnline);
    void this.connect();
  }

  /** Subscribe to a folder ("<adapter>://<dir>"). Swaps the active room and
   *  resets focus. Passing null unsubscribes (drive list / trash have no room). */
  subscribe(path: string | null): void {
    this.currentPath = path;
    this.currentFocus = null;
    if (this.signedOut) {
      // The person went on, so they may have signed in again.
      this.signedOut = false;
      this.retries = 0;
      void this.connect(); // subscribes once open
      return;
    }
    if (path) this.send({ type: 'subscribe', path });
  }

  /** Report the file the user is focused on (or null to clear). */
  setFocus(file: string | null): void {
    this.currentFocus = file;
    this.send({ type: 'focus', file });
  }

  /**
   * #630 - be a member of an encrypted folder's channel, whatever folder is on
   * screen, until `leaveE2e`; joined again after a reconnect. The answer is
   * `onE2eJoined` or `onE2eLeft`; a server older than the channel gives none.
   */
  joinE2e(root: string): void {
    this.e2eFolders.add(root);
    this.send({ type: 'e2e.join', path: root });
  }

  leaveE2e(root: string): void {
    if (this.e2eFolders.delete(root)) this.send({ type: 'e2e.leave', path: root });
  }

  /** Send a sealed note to the folder's other members. false: not sent (no
   *  live socket, or not a member); the others find out from the server. */
  sendE2eNote(root: string, note: SealedE2eNote): boolean {
    if (!this.e2eFolders.has(root)) return false;
    return this.send({ type: 'e2e.note', path: root, key: note.key, sn: note.sn, ctr: note.ctr, ct: note.ct });
  }

  /** Tear down permanently — call on unmount. */
  close(): void {
    this.closed = true;
    if (typeof window !== 'undefined') window.removeEventListener('online', this.onOnline);
    this.clearTimers();
    this.dropSocket();
  }

  private async connect(): Promise<void> {
    if (this.closed || this.connecting || this.ws) return;
    this.connecting = true;
    let ticket: WsTicket | null = null;
    try {
      ticket = await this.opts.getTicket();
    } catch (e) {
      this.signedOut = (e as { status?: number } | null)?.status === 401;
    }
    this.connecting = false;
    if (this.closed) return;
    if (this.signedOut) {
      this.setFallback(false);
      return;
    }
    if (!ticket || !ticket.ticket || !ticket.ws_url) {
      this.fail();
      return;
    }

    const sep = ticket.ws_url.includes('?') ? '&' : '?';
    let ws: WebSocket;
    try {
      ws = new WebSocket(`${ticket.ws_url}${sep}ticket=${encodeURIComponent(ticket.ticket)}`);
    } catch {
      this.fail();
      return;
    }
    this.ws = ws;

    ws.onopen = () => {
      this.retries = 0;
      this.setFallback(false);
      this.opts.handlers.onStatus?.(true);
      if (this.currentPath) this.send({ type: 'subscribe', path: this.currentPath });
      if (this.currentFocus !== null) this.send({ type: 'focus', file: this.currentFocus });
      for (const root of this.e2eFolders) this.send({ type: 'e2e.join', path: root });
      this.startPing();
    };

    ws.onmessage = (ev: MessageEvent) => {
      let msg: unknown;
      try {
        msg = JSON.parse(typeof ev.data === 'string' ? ev.data : '');
      } catch {
        return;
      }
      const m = msg as { type?: string };
      if (m?.type === 'change') this.opts.handlers.onChange?.(msg as ChangeMessage);
      else if (m?.type === 'presence') this.opts.handlers.onPresence?.(msg as PresenceMessage);
      else if (m?.type === 'app.updated') {
        const a = msg as Partial<AppUpdatedMessage>;
        if (typeof a.app === 'string' && typeof a.version === 'string') this.opts.handlers.onAppUpdated?.(a as AppUpdatedMessage);
      } else if (m?.type === 'vault.generation' || m?.type === 'vault.lock') {
        const v = msg as Partial<VaultMessage>;
        if (typeof v.path === 'string') this.opts.handlers.onVault?.(v as VaultMessage);
      } else if (m?.type === 'access.changed') {
        this.opts.handlers.onAccessChanged?.({ all: (msg as Partial<AccessChangedMessage>).scope === 'all' });
      } else if (m?.type === 'bell.changed') {
        this.opts.handlers.onBellChanged?.({ all: (msg as Partial<BellChangedMessage>).scope === 'all' });
      } else if (m?.type === 'apps.changed') {
        this.opts.handlers.onAppsChanged?.({ all: (msg as Partial<AppsChangedMessage>).scope === 'all' });
      } else if (m?.type === 'e2e.joined') {
        const j = msg as E2eJoinedMessage;
        if (this.e2eFolders.has(j.path)) this.opts.handlers.onE2eJoined?.(j);
      } else if (m?.type === 'e2e.left') {
        const l = msg as E2eLeftMessage;
        // Not asked for again by itself: the server just said no.
        if (this.e2eFolders.delete(l.path)) this.opts.handlers.onE2eLeft?.(l);
      } else if (m?.type === 'e2e.note') {
        const n = msg as E2eNoteMessage;
        if (this.e2eFolders.has(n.path) && typeof n.from?.conn === 'number') this.opts.handlers.onE2eNote?.(n);
      }
      // pong / error frames are intentionally ignored by the UI.
    };

    ws.onerror = () => {
      // onclose fires next; reconnect is handled there.
    };

    ws.onclose = () => {
      this.stopPing();
      this.ws = null;
      this.opts.handlers.onStatus?.(false);
      this.fail();
    };
  }

  // fail schedules a capped reconnect; after MAX_RETRIES the consumer is told
  // to poll, and the socket is still asked for, less often: a network that was
  // away for a minute used to leave the page without it until it was opened
  // again (#211).
  private fail(): void {
    if (this.closed || this.reconnectTimer) return;
    const givenUp = this.retries >= MAX_RETRIES;
    if (givenUp) this.setFallback(true);
    else this.retries += 1;
    const delay = givenUp ? FALLBACK_RETRY_MS : Math.min(1000 * 2 ** (this.retries - 1), MAX_BACKOFF_MS);
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      void this.connect();
    }, delay);
  }

  /** The network is back: ask now, not when the wait is over. */
  private onOnline = (): void => {
    if (this.closed || this.signedOut || this.ws || !this.reconnectTimer) return;
    clearTimeout(this.reconnectTimer);
    this.reconnectTimer = null;
    void this.connect();
  };

  private setFallback(active: boolean): void {
    if (this.fallback === active) return;
    this.fallback = active;
    this.opts.handlers.onFallback?.(active);
  }

  private send(obj: unknown): boolean {
    const ws = this.ws;
    if (!ws || ws.readyState !== WebSocket.OPEN) return false;
    try {
      ws.send(JSON.stringify(obj));
      return true;
    } catch {
      /* a failed send just means a missed live update */
      return false;
    }
  }

  private startPing(): void {
    this.stopPing();
    this.pingTimer = setInterval(() => this.send({ type: 'ping' }), PING_INTERVAL_MS);
  }

  private stopPing(): void {
    if (this.pingTimer) {
      clearInterval(this.pingTimer);
      this.pingTimer = null;
    }
  }

  private dropSocket(): void {
    if (this.ws) {
      try {
        this.ws.onclose = null; // suppress reconnect
        this.ws.close();
      } catch {
        /* ignore */
      }
      this.ws = null;
    }
  }

  private clearTimers(): void {
    this.stopPing();
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
  }
}
