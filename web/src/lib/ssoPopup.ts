/**
 * Single sign-on from a sign-in page shown inside a frame (#371).
 *
 * In a frame - another application's sidebar app, a dashboard tile - the
 * identity provider's page cannot be shown: the host page's `frame-src` and
 * the provider's own `frame-ancestors` both refuse it, and the frame lands on
 * a browser error page. So there the SSO button opens a window of its own, at
 * the top level, and the frame waits:
 *
 *   frame  -> window.open(<oidc start>?return_to=<base>/api/auth/oidc/done)
 *   window -> the identity provider -> filex's callback (the session cookie)
 *          -> the done page, which says so and closes itself
 *   frame  <- the done page's signal, or its own look at /api/auth/me
 *
 * ⚠ The signal carries no credential, ever: the session is the cookie the
 * window's own sign-in set, and the frame only learns that it is there. It is
 * heard on two channels (a message to `window.opener`, a BroadcastChannel)
 * and believed only from filex's own origin; and the frame asks /api/auth/me
 * every few seconds besides, because either channel can be cut: a host page's
 * Cross-Origin-Opener-Policy severs `opener` (and makes `popup.closed` read
 * true while the window is still open, so it is never read as "cancelled"),
 * and storage partitioning keeps a BroadcastChannel apart.
 *
 * ⚠ Across sites (a host on another registrable domain) the browser may keep
 * the frame's cookies apart from the window's: the window signs in and the
 * frame still has no session. That is a limit of third-party cookies, not of
 * the sign-in; the page says so and offers filex in a tab of its own.
 */

/** The done page the window's sign-in returns to (handlers/auth.go). */
export const SSO_DONE_PATH = '/api/auth/oidc/done';
/** What the done page posts, and on which channel name. */
export const SSO_SIGNAL_TYPE = 'filex-sso';
export const SSO_CHANNEL = 'filex-sso';
/** The window's name (a second click reuses it) and its shape. */
export const SSO_POPUP_NAME = 'filex-sso';
export const SSO_POPUP_FEATURES = 'popup,width=520,height=720';
/** How often the frame asks whether the session is there. */
export const SSO_POLL_MS = 2000;
/** How long the frame waits for the window before it says so. */
export const SSO_WAIT_MS = 10 * 60 * 1000;
/** After the window said it signed in: this many more looks before the page
 *  says the browser keeps the frame's sign-in apart. */
export const SSO_APART_CHECKS = 3;
export const SSO_APART_GAP_MS = 1000;

/** The done page's address under the base path the server published. */
export function ssoDonePath(base: string): string {
  return `${base}${SSO_DONE_PATH}`;
}

/**
 * Whether a message is the done page's signal: from this document's own
 * origin, of the done page's type. Anything else - another origin, another
 * shape - is not heard at all.
 */
export function isSsoSignal(ev: { origin?: unknown; data?: unknown }, ownOrigin: string): boolean {
  if (typeof ev.origin !== 'string' || ev.origin !== ownOrigin || !ownOrigin || ownOrigin === 'null') return false;
  const d = ev.data as { type?: unknown } | null;
  return !!d && typeof d === 'object' && d.type === SSO_SIGNAL_TYPE;
}

/** What the signal says: signed in (`ok: true`) or not. */
function signalOk(data: unknown): boolean {
  return (data as { ok?: unknown } | null)?.ok === true;
}

/** Opens the sign-in window; null when the browser blocked it. */
export function openSsoPopup(url: string, win: Window = window): Window | null {
  try {
    return win.open(url, SSO_POPUP_NAME, SSO_POPUP_FEATURES);
  } catch {
    return null;
  }
}

/**
 * Hears the done page on both channels; `onSignal` gets whether it signed in.
 * Returns what stops listening.
 */
export function listenForSsoSignal(onSignal: (ok: boolean) => void, win: Window = window): () => void {
  const own = win.location.origin;
  const onMessage = (ev: MessageEvent) => {
    if (isSsoSignal(ev, own)) onSignal(signalOk(ev.data));
  };
  win.addEventListener('message', onMessage);
  let channel: BroadcastChannel | null = null;
  const Channel = (win as unknown as { BroadcastChannel?: typeof BroadcastChannel }).BroadcastChannel;
  if (typeof Channel === 'function') {
    try {
      channel = new Channel(SSO_CHANNEL);
      // A BroadcastChannel only ever carries this origin's messages; the type
      // is still checked.
      channel.onmessage = (ev: MessageEvent) => {
        if (isSsoSignal({ origin: own, data: ev.data }, own)) onSignal(signalOk(ev.data));
      };
    } catch {
      channel = null;
    }
  }
  return () => {
    win.removeEventListener('message', onMessage);
    channel?.close();
  };
}

export type SsoPopupPhase =
  /** Nothing started. */
  | 'idle'
  /** The window is open; waiting for it. */
  | 'waiting'
  /** The browser refused to open the window: a link to the same sign-in. */
  | 'blocked'
  /** The window signed in, and this frame still sees no session. */
  | 'apart'
  /** Waited SSO_WAIT_MS without a session. */
  | 'expired';

export interface SsoPopupDeps {
  /** Whether a session is there now (a GET /api/auth/me; false on any error). */
  hasSession: () => Promise<boolean>;
  /** Called once, when it is. */
  onSession: () => void | Promise<void>;
  /** The phase changed. */
  onPhase: (phase: SsoPopupPhase) => void;
  win?: Window;
  pollMs?: number;
  waitMs?: number;
  apartChecks?: number;
  apartGapMs?: number;
}

/**
 * One wait for a sign-in window: open it (or say it was blocked), hear its
 * signal, look for the session every `pollMs`, give up after `waitMs`.
 * `start` again (a click on "Try again") begins a new wait; `stop` ends it
 * (the page is left).
 */
export function createSsoPopup(deps: SsoPopupDeps) {
  const win = deps.win ?? window;
  const pollMs = deps.pollMs ?? SSO_POLL_MS;
  const waitMs = deps.waitMs ?? SSO_WAIT_MS;
  const apartChecks = deps.apartChecks ?? SSO_APART_CHECKS;
  const apartGapMs = deps.apartGapMs ?? SSO_APART_GAP_MS;

  let round = 0;
  let phase: SsoPopupPhase = 'idle';
  let unlisten: (() => void) | null = null;
  let poll: ReturnType<typeof setInterval> | null = null;
  let deadline: ReturnType<typeof setTimeout> | null = null;
  let done = false;

  const setPhase = (p: SsoPopupPhase) => {
    phase = p;
    deps.onPhase(p);
  };

  function clear() {
    unlisten?.();
    unlisten = null;
    if (poll) clearInterval(poll);
    poll = null;
    if (deadline) clearTimeout(deadline);
    deadline = null;
  }

  async function look(r: number): Promise<boolean> {
    if (done || r !== round) return false;
    let there = false;
    try {
      there = await deps.hasSession();
    } catch {
      there = false;
    }
    if (!there || done || r !== round) return false;
    done = true;
    clear();
    await deps.onSession();
    return true;
  }

  /** The window said it signed in: look now, then a few more times. */
  async function signalled(r: number, ok: boolean) {
    if (!ok || done || r !== round) return;
    for (let i = 0; i <= apartChecks; i++) {
      if (await look(r)) return;
      if (done || r !== round) return;
      if (i < apartChecks) await new Promise((res) => setTimeout(res, apartGapMs));
    }
    if (!done && r === round) setPhase('apart');
  }

  /** Starts a wait for a window at `url`. Must run from a click. */
  function start(url: string): Window | null {
    clear();
    done = false;
    const r = ++round;
    const w = openSsoPopup(url, win);
    setPhase(w ? 'waiting' : 'blocked');
    unlisten = listenForSsoSignal((ok) => void signalled(r, ok), win);
    poll = setInterval(() => void look(r), pollMs);
    deadline = setTimeout(() => {
      if (done || r !== round) return;
      clear();
      setPhase('expired');
    }, waitMs);
    return w;
  }

  function stop() {
    round++;
    clear();
  }

  return {
    start,
    stop,
    phase: () => phase,
  };
}
