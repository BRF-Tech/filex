/**
 * prefs — the look-and-language preferences, kept on the ACCOUNT.
 *
 * ⚠⚠ Why this module exists: a palette picked in one browser was not there
 * in the next one. Theme, palette, density and language were each stored in
 * `localStorage` and nowhere else, so every device — and every private
 * window, and every cleared cache — started the product over with somebody
 * else's defaults. They are a PERSON's preferences, not a machine's.
 *
 * So the answer lives on the account: `GET /api/me/prefs?surface=web` on
 * boot, `PUT /api/me/prefs?surface=web` on every change, debounced.
 *
 * ⚠ `localStorage` stays, and stays for exactly ONE job: the first paint.
 * The fetch cannot beat the first frame, so the mirror is what stops the
 * window flashing the stock palette on the way to the chosen one. It is a
 * CACHE of the account's answer, never the answer — when the server's
 * values land they overwrite it.
 *
 * ⚠⚠ ONE module, several surfaces. The web app asks for `surface=web` and
 * the desktop app for `surface=desktop` — same code, same keys, same
 * debounce; only the query differs, because a person may legitimately want
 * a dense list on a laptop and a roomy one on a wall screen. There is no
 * per-surface BRANCH anywhere in here, and there must not be one: a
 * behaviour that exists on one surface only is the bug this product keeps
 * having to un-write.
 */

import { apiRootOr } from './appBase';

/** The preferences an account carries for one surface. */
export interface UiPrefs {
  /** `light` | `dark` | `auto`. */
  theme?: string;
  /** A palette id from `lib/themes` (`default`, `night-blue`, …). */
  palette?: string;
  /** `comfortable` | `compact`. */
  density?: string;
  /** A language tag the interface offers (`lib/uiLocales`). */
  locale?: string;
  /**
   * The order this person put their storages in, in the navigation panel
   * (GitHub #57) — a JSON list of storage keys (`lib/storageOrder`). Absent or
   * empty = the host's own order, which is what everybody who never reordered
   * keeps seeing.
   *
   * ⚠ A string, like every other value here: `sanitize` keeps strings only, so
   * a raw array would be dropped on the way in and erased on the next write.
   */
  storageOrder?: string;
  /**
   * Set (to `done`) once the first-use tour has been OFFERED to this person
   * (`lib/tour`). Not a look: it has no first-paint mirror of its own, and it
   * only ever goes one way — nothing in the product clears it.
   */
  tour?: string;
  /**
   * v4 — what apps' own interfaces keep for this person (`state.set` over the
   * bridge; lib/appState): a JSON object `{app: {key: value}}`. An interface
   * runs on an opaque origin with no storage of its own, so this is its only
   * way to remember anything, and it follows the person like the rest.
   */
  appState?: string;
  /**
   * filex 0.56 (task #189) — what apps' interfaces keep while they hold a
   * file of an encrypted folder in the clear (lib/appStateE2e): a JSON object
   * `{app: {ledger id: sealed}}`, each ledger sealed in the browser with a key
   * derived from that folder's key. The server stores it and cannot read it;
   * apart from `appState`, never mixed with it.
   */
  appStateE2e?: string;
  /**
   * v4 — the app versions this person has been told about (lib/appState): a
   * JSON object `{app: version}`. An administrator approved a new version →
   * the next time the person opens that app, the "updated" note shows once.
   */
  appsSeen?: string;
  /**
   * 0.50 - "always open this kind with this app" (lib/openWith): a JSON object
   * `{ext: handlerId}`, the handler `builtin` or `app:<plugin>/<view>`. A
   * choice the administrator has since switched off is kept, and not used,
   * until the person picks another (Settings → Preferences → Default apps
   * says so).
   *
   * ⚠⚠ ONE record per ACCOUNT, not per surface (ACCOUNT_KEYS): the server
   * hands it in with every surface's document and drops it from every PUT;
   * it changes one kind at a time through `/api/me/open-with`
   * (`accountFetch`), so a copy this page read at boot cannot undo a choice
   * made since on another surface.
   */
  openWith?: string;
  /**
   * 0.57 - "Load remote images in previews" (lib/remoteImages): `on`, or
   * absent. Off, a picture from another server in a file's preview waits
   * behind a placeholder until the person asks for it; on, previews draw it
   * without asking. Not a look: no first-paint mirror.
   */
  remoteImages?: string;
  /**
   * 0.67 (task #230) - "Open folders while dragging"
   * (composables/useSpringLoad): `off`, `short`, `long`, or absent for the
   * default (`normal`, 0.8 s). How long a drag rests on a folder before the
   * folder opens. Not a look: no first-paint mirror.
   */
  springLoad?: string;
  /**
   * "Show recent files" turned off (lib/recentShown, GitHub #227): `on`, or absent.
   * One answer per ACCOUNT (ACCOUNT_KEYS), changed through `/api/me/recent`.
   */
  hideRecent?: string;
}

export type PrefKey = keyof UiPrefs;

/** The keys that paint the window — each has a first-paint mirror (below). */
export type LookKey = Exclude<PrefKey, 'tour' | 'appState' | 'appStateE2e' | 'appsSeen' | 'openWith' | 'remoteImages' | 'springLoad' | 'hideRecent'>;

/**
 * Every key the account document carries.
 *
 * ⚠⚠ A key the client does not list here is DROPPED on the next write:
 * `sanitize` keeps only these, and `PUT` replaces the whole document. So a
 * preference that is not a look (the tour) still has to be named here, or the
 * first palette change after it was stored would erase it.
 */
export const PREF_KEYS: readonly PrefKey[] = [
  'theme',
  'palette',
  'density',
  'locale',
  'storageOrder',
  'tour',
  'appState',
  'appStateE2e',
  'appsSeen',
  'openWith',
  'remoteImages',
  'springLoad',
  'hideRecent',
];

/**
 * The keys that belong to the ACCOUNT, not to this surface: read with the
 * surface's document (the server puts them in), never written with it - each
 * has its own route (`accountFetch`) and is set here with `setAccountPref`.
 */
export const ACCOUNT_KEYS: readonly PrefKey[] = ['openWith', 'hideRecent'];

/**
 * The keys with a first-paint mirror in `localStorage` — what the window is
 * painted with, nothing else.
 *
 * ⚠ `storageOrder` is one: the navigation panel draws the storages on the very
 * first frame, and without a mirror a person who reordered them would watch
 * the list jump from the host's order to theirs once the account answered. It
 * is also the ONLY place the order lives for an embed that never wires the
 * account document (`prefsConfigured()` false). The tour is not: it is a
 * one-way flag with a browser key of its own (`lib/tour`).
 */
export const LOOK_KEYS: readonly LookKey[] = ['theme', 'palette', 'density', 'locale', 'storageOrder'];

/**
 * The localStorage mirror's key per preference.
 *
 * ⚠⚠ These are the names the surfaces ALREADY read at first paint
 * (`web/src/lib/theme`, `lib/themes.THEME_LS_KEY`, `lib/density`,
 * `web/src/i18n`). Inventing new ones here would have left four first-paint
 * readers looking at keys nobody writes — the preference would work, and
 * the window would flash on every load, which is the failure this module is
 * supposed to remove.
 */
export const PREF_LS_KEYS: Record<LookKey, string> = {
  theme: 'filex.theme',
  palette: 'filex.palette',
  density: 'filex.density',
  locale: 'filex.locale',
  // New in 0.45.2 (#57); no earlier reader to stay compatible with.
  storageOrder: 'filex.storageOrder',
};

/** How long a change waits for the next one before it is sent. */
export const PREFS_PUT_DEBOUNCE_MS = 400;

/* ── is anybody signed in? ────────────────────────────────────────────── */

/**
 * ⚠⚠ WITH NO SESSION, NOTHING PERSONAL PAINTS. The owner's rule, verbatim:
 * "logoutluyken zaten seçtiğim tema değil, şirketin default, yoksa filex'in
 * default teması gelecek; tarayıcı gece modundaysa gece modunda olacak ya da
 * light mode."
 *
 * So a signed-out window wears the INSTANCE's look (`ui.default_theme`, or
 * filex's own stock palette when the operator has not set one) and follows the
 * BROWSER's `prefers-color-scheme`. The palette and the light/dark mode became
 * per-PERSON settings in v3 (migration 00047, `GET/PUT /api/me/prefs`), and a
 * person is exactly what a signed-out window does not have.
 *
 * ⚠ Measured before it was changed (2026-09-21, vitest against the shipped
 * `packages/core/dist`): with `filex.palette` = `night` and no session at all,
 * `useThemeState().themeId` came back `"night"` and `filex.thememode` = `dark`
 * came back `"dark"` — both read at MODULE LOAD, long before anything could
 * know whether a session existed. Worse, `instanceThemes.hasOwnChoice()` saw
 * the same key and suppressed the operator's own default entirely, so an
 * instance with a brand theme showed the LAST PERSON WHO SIGNED IN HERE their
 * colours on its sign-in page — and showed the next person at that shared
 * machine the previous one's taste.
 *
 * ⚠⚠ WHY A STORED HINT AND NOT THE REAL ANSWER. The real answer is
 * `/api/auth/me`, and it cannot be had at the first paint: the session cookie
 * is HttpOnly (handlers/auth.go) so JavaScript cannot see it, and the fetch
 * resolves long after the window has painted. A wrong answer is a visible bug
 * in BOTH directions — read the personal palette with no session and the leak
 * above is back; ignore it WITH a session and every single load flashes the
 * instance default on the way to the person's own palette. So this is a guess
 * that is right in the overwhelming case (this browser's last load answered
 * the same question) and is corrected within one round trip by
 * `rememberSession`, which every entry path reaches through `/api/auth/me`.
 */
export const SESSION_LS_KEY = 'filex.session';

/**
 * Set for THIS DOCUMENT only, never persisted: a public link (`/s/`, `/d/`)
 * cannot carry a session whatever the browser remembers.
 *
 * ⚠ Persisting it would be the bug. The same browser's admin tab reads the
 * same localStorage, so writing "no session" from a share link would make that
 * tab flash the instance default on its next load — the very flash the mirror
 * exists to prevent.
 */
let sealed = false;

function readSessionHint(): boolean {
  try {
    return localStorage.getItem(SESSION_LS_KEY) === '1';
  } catch {
    // Private window / blocked site data. "No session" is the safe answer: it
    // shows the instance's look, never somebody else's.
    return false;
  }
}

/**
 * Is a person signed in here? The synchronous, first-paint answer.
 *
 * ⚠ `true` for a host that has not declared `sessionAware` — see that
 * option. "Nobody told us about sessions" means "this explorer is inside
 * something that already dealt with it", not "nobody is here".
 */
export function hasSession(): boolean {
  if (sealed) return false;
  if (!cfg.sessionAware) return true;
  return readSessionHint();
}

/**
 * `/api/auth/me` has answered. Remember it for this browser's next first paint.
 *
 * ⚠ A hint and nothing more — it is not a credential, it grants nothing, and
 * every authenticated request still carries the HttpOnly cookie. Forging it
 * buys an attacker the wrong palette.
 */
export function rememberSession(present: boolean): void {
  try {
    if (present) localStorage.setItem(SESSION_LS_KEY, '1');
    else localStorage.removeItem(SESSION_LS_KEY);
  } catch {
    /* quota / private mode — `hasSession()` then answers false, which is the
       safe direction */
  }
  if (present) sealed = false;
}

/** This document is a public link: the answer is no, and it is not remembered. */
export function sealSessionless(): void {
  sealed = true;
}

/**
 * Every localStorage key that mirrors a PERSON and must not outlive their
 * session.
 *
 * ⚠⚠ An allow-list, never `localStorage.clear()`. Most of what this product
 * keeps in a browser is a fact about the MACHINE or the INSTALL and survives a
 * sign-out on purpose:
 *   • `filex.instancetheme` — the operator's default, a PUBLIC fact identical
 *     for everybody. Clearing it would put back the very flash it was added to
 *     remove, on the sign-in page, for nothing.
 *   • `filex.installPrompt.dismissed`, `filex.notify.browserAsked`,
 *     `filex.tourDone` — "this browser has already been asked". Clearing them
 *     re-nags whoever sits down next, which is worse than useless. (The tour
 *     is ALSO recorded on the account now — `lib/tour` — and the two are read
 *     as one answer: seen here OR seen by this person anywhere.)
 *   • `filex.sidenav`, `filex.inspector`, `filex.tabs`, `filex.showHidden`,
 *     `filex.startpage`, `filex.shortcuts`, `filex.presence.expanded` — window
 *     furniture and this machine's ergonomics, not a look somebody wears.
 *   • `filex.openTrigger`, `filex.desktopHandoff` — in-flight machinery for a
 *     hand-off that may be mid-sign-in right now.
 * `filex.bearer` is already dropped by the auth store, and it lives in
 * sessionStorage besides.
 */
const personalMirrors = new Set<string>(Object.values(PREF_LS_KEYS));

/**
 * A module with a per-person key of its own adds it here.
 *
 * ⚠ `lib/themes` registers `filex.thememode` this way rather than having its
 * name repeated in the list above — a second copy of a storage key is exactly
 * the drift `lib/density`' header warns about, where a rename on one side
 * leaves the other writing to a key nobody reads.
 */
export function registerPersonalMirror(key: string): void {
  personalMirrors.add(key);
}

/**
 * A module whose per-person keys are not one fixed name (lib/menuAnswers keeps
 * one key per person and storage, #196) registers how it forgets them; a
 * sign-out runs it with the rest. It must not throw; if it does, the others
 * still run.
 */
const personalForgets = new Set<() => void>();
export function registerPersonalForget(forget: () => void): void {
  personalForgets.add(forget);
}

/**
 * The session ended: this browser forgets everything it cached ABOUT THE
 * PERSON.
 *
 * Owner, 2026-09-21: *"oturum kapanınca temizlersek localstorage'ı tamamız ya
 * o kısımda"* — once somebody has left, their preferences are not something
 * this machine should go on holding.
 *
 * ⚠⚠ It is an "and", not an "instead of". Clearing only covers the moments
 * the app KNOWS about; it cannot cover a cookie that quietly expired, a tab
 * closed without signing out, or a browser whose owner never signs out at all.
 * `hasSession()` is what covers those, by making the keys unreadable rather
 * than absent. Drop either one and the sign-in page goes back to wearing the
 * last person who used this browser.
 *
 * ⚠ The in-memory document goes too, and the queued PUT with it. Leaving
 * `remote` behind would keep `hasOwnChoice()` answering for somebody who has
 * gone; leaving `pending` behind would fire a write with their values a moment
 * after their cookie stopped existing.
 */
export function forgetPersonalPrefs(): void {
  rememberSession(false);
  for (const key of personalMirrors) {
    try {
      localStorage.removeItem(key);
    } catch {
      /* blocked site data — `hasSession()` already makes the key unreadable */
    }
  }
  for (const forget of personalForgets) {
    try {
      forget();
    } catch {
      /* one module's failure does not keep the others' data */
    }
  }
  remote = {};
  hydrated = false;
  pending = {};
  if (timer !== null) clearTimeout(timer);
  timer = null;
  // The answer to "whose preferences?" is "nobody's": nothing more is coming
  // for this document until somebody signs in (and `hydratePrefs` runs again).
  settle();
}

export interface PrefsConfig {
  /** `web`, `desktop`, or whatever a new surface calls itself. */
  surface: string;
  /** API origin; empty = same origin. Unset: the base path this document was
   *  served under (lib/appBase) — `''` at the root. */
  base?: string;
  /** Per-call auth, for a host that does not ride on cookies (the desktop app). */
  headers?: () => Promise<Record<string, string>> | Record<string, string>;
  fetchImpl?: typeof fetch;
  /**
   * ⚠⚠ Does this host have a SIGNED-OUT state at all?
   *
   * The filex SPA does: it draws a sign-in page, and the rule this flag turns
   * on is the owner's (`SESSION_LS_KEY` above) — with nobody signed in, the
   * palette and the light/dark mode in this browser belong to somebody else
   * and are not read.
   *
   * Most hosts do NOT. An explorer embedded in work.example.com or in the fishapp
   * is mounted inside a page the host already authenticated; the desktop app
   * is past its pairing screen. They never call `rememberSession`, they have
   * no `/api/auth/me` to call, and gating them would mean the palette a person
   * picked inside the embed silently stopped applying on the next load — a
   * regression, not a fix.
   *
   * ⚠ This is a fact about the HOST, declared once beside `surface` and
   * `base`, not a branch on which surface is running: there is exactly one
   * mechanism and every caller goes through it. Default OFF, so a host that
   * says nothing keeps the behaviour it has always had.
   */
  sessionAware?: boolean;
}

let cfg: PrefsConfig = { surface: 'web' };
let remote: UiPrefs = {};
/** The server has answered at least once. */
let hydrated = false;
/** A host said where the account's document lives (`configurePrefs`). */
let configured = false;
/**
 * The question "whose preferences are these?" has been answered for this
 * document: the server's copy arrived, or the fetch gave up, or the session
 * turned out to be nobody's (`forgetPersonalPrefs`). Something that must not
 * decide before the account has spoken (the first-use tour) waits for this,
 * not for `hydrated` — a fetch that failed never hydrates.
 */
let settled = false;

const listeners = new Set<(p: UiPrefs) => void>();
const settleWaiters = new Set<() => void>();

export function configurePrefs(next: PrefsConfig): void {
  cfg = { ...next };
  configured = true;
}

/**
 * Did the host wire the account's document at all? An explorer embedded in
 * another product never calls `configurePrefs`, and for it there is no account
 * copy to wait for — only this browser's.
 *
 * ⚠ Nor one to WRITE to. Unconfigured, the address would be the host page's
 * own origin (`appBase()`), not filex: an embed sent `PUT /api/me/prefs` to
 * the product it sits in (portal.example.com, a 404 on every app opening, 0.57).
 * Pointing it at the explorer's `apiBase` would be worse: behind a host proxy
 * with one shared token every person of that product is one filex account,
 * and an unread document PUT replaces the whole record. So without
 * `configurePrefs` nothing is sent - `flush`, `accountFetch` and
 * `hydratePrefs` keep to this page and this browser.
 */
export function prefsConfigured(): boolean {
  return configured;
}

/** See `settled`. */
export function prefsSettled(): boolean {
  return settled;
}

/** Be told once the account's answer is in (or known not to be coming). Returns the unsubscribe. */
export function onPrefsSettled(fn: () => void): () => void {
  if (settled) {
    fn();
    return () => {};
  }
  settleWaiters.add(fn);
  return () => settleWaiters.delete(fn);
}

function settle(): void {
  settled = true;
  const waiting = [...settleWaiters];
  settleWaiters.clear();
  for (const fn of waiting) {
    try {
      fn();
    } catch {
      /* one waiter's mistake is not another's */
    }
  }
}

/** The preferences as they stand — the server's answer once it has landed. */
export function currentPrefs(): UiPrefs {
  return { ...remote };
}

export function prefsHydrated(): boolean {
  return hydrated;
}

/** Be told when the account's answer arrives or changes. Returns the unsubscribe. */
export function onPrefs(fn: (p: UiPrefs) => void): () => void {
  listeners.add(fn);
  return () => listeners.delete(fn);
}

function announce(): void {
  const snapshot = currentPrefs();
  for (const fn of listeners) {
    try {
      fn(snapshot);
    } catch {
      /* one listener's mistake is not another's */
    }
  }
}

/* ── the first-paint mirror ───────────────────────────────────────────── */

/** What this DEVICE last saw — read before the network, never trusted after it. */
export function localPref(key: LookKey): string {
  try {
    return localStorage.getItem(PREF_LS_KEYS[key]) ?? '';
  } catch {
    // Private window, blocked site data: the caller's own default is the
    // answer, and a preference is never worth an exception.
    return '';
  }
}

export function setLocalPref(key: LookKey, value: string): void {
  try {
    if (value) localStorage.setItem(PREF_LS_KEYS[key], value);
    else localStorage.removeItem(PREF_LS_KEYS[key]);
  } catch {
    /* see above */
  }
}

/** Everything the mirror holds, for the boot that has no server answer yet. */
export function localPrefs(): UiPrefs {
  const out: UiPrefs = {};
  for (const k of LOOK_KEYS) {
    const v = localPref(k);
    if (v) out[k] = v;
  }
  return out;
}

/* ── the account's copy ───────────────────────────────────────────────── */

function url(): string {
  const base = apiRootOr(cfg.base);
  return `${base}/api/me/prefs?surface=${encodeURIComponent(cfg.surface)}`;
}

async function headers(withBody: boolean): Promise<Record<string, string>> {
  const h: Record<string, string> = { Accept: 'application/json' };
  if (withBody) h['Content-Type'] = 'application/json';
  // ⚠ awaited — the desktop app's token is a FUNCTION that resolves
  // asynchronously, and spreading the promise sends no Authorization at all.
  const extra = cfg.headers ? await cfg.headers() : {};
  return { ...h, ...extra };
}

/**
 * `headers`, without waiting: the page is closing and there is no later turn
 * to resolve a promise in. A host whose token is a function that answers
 * asynchronously (the desktop app) gets cookies-only here; its window is not
 * a browser tab that closes under a pending write.
 */
function headersNow(withBody: boolean): Record<string, string> {
  const h: Record<string, string> = { Accept: 'application/json' };
  if (withBody) h['Content-Type'] = 'application/json';
  const extra = cfg.headers ? cfg.headers() : {};
  return extra && typeof (extra as Promise<unknown>).then !== 'function' ? { ...h, ...(extra as Record<string, string>) } : h;
}

/** Only the keys this client knows, only as strings — a server that grows another is ignored, not obeyed. */
function sanitize(raw: unknown): UiPrefs {
  const src = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>;
  const body = (src.prefs && typeof src.prefs === 'object' ? src.prefs : src) as Record<string, unknown>;
  const out: UiPrefs = {};
  for (const k of PREF_KEYS) {
    const v = body[k];
    if (typeof v === 'string' && v) out[k] = v;
  }
  return out;
}

/**
 * Read the account's preferences.
 *
 * Answers `null` when there is nothing to apply — no session, an older
 * server with no such route, a network that is not there. ⚠ `null` is not an
 * error: the mirror has already painted the window, and a preference is the
 * last thing that should put an error in front of a person.
 */
export async function hydratePrefs(): Promise<UiPrefs | null> {
  // No account document wired (an embed): nothing to read, and the address
  // would be the host page's own (`prefsConfigured`).
  if (!configured) {
    settle();
    return null;
  }
  const doFetch = cfg.fetchImpl ?? (typeof fetch === 'function' ? fetch : null);
  if (!doFetch) {
    settle();
    return null;
  }
  // ⚠ A new question is being asked. A sign-out settled the last one with
  // "nobody's" (`forgetPersonalPrefs`), and a person who then signs in on the
  // sign-in page — no reload — must not be decided for on that stale answer
  // while their own document is still on its way.
  settled = false;
  try {
    const res = await doFetch(url(), {
      method: 'GET',
      headers: await headers(false),
      credentials: 'same-origin',
      cache: 'no-store',
    });
    if (!res.ok) return null;
    remote = sanitize(await res.json());
    hydrated = true;
    // ⚠⚠ An account that has NEVER stored anything adopts what this browser
    // already had, instead of wiping it. Every one of these preferences lived
    // in localStorage alone until v3, so the first load after the upgrade
    // would otherwise meet an empty document, clear the mirror and hand the
    // person back the stock palette they had chosen their way out of — a
    // silent reset that looks exactly like the bug this module was written to
    // fix. One key already stored is enough to make the ACCOUNT the answer:
    // somebody who cleared a palette on another device has a document, and
    // nothing here resurrects what they cleared.
    if (!Object.keys(remote).length) {
      const mine = localPrefs();
      // ⚠⚠ …except the language. The account's language is the SERVER's
      // (users.locale; one for every surface, #191), and since 0.54 this
      // browser's copy of it IS the account's: the sign-in writes it into the
      // first-paint mirror (web i18n applyAccountLocale). Adopting it wrote
      // the account's own language back to it on every new account's first
      // page - a PUT the sign-in's navigation (/admin/login -> /drive/) cut
      // off or sent from pagehide, which hung the browser suites (0.54 full
      // run 001b652e: Chromium networkidle, a WebKit navigation error). An
      // account that holds no language is given one by the server at the
      // sign-in (handlers/auth.go adoptSignInLanguage).
      delete mine.locale;
      if (Object.keys(mine).length) {
        remote = mine;
        for (const k of LOOK_KEYS) if (mine[k]) pending[k] = mine[k];
        if (timer !== null) clearTimeout(timer);
        timer = setTimeout(() => {
          inFlight = flush();
        }, PREFS_PUT_DEBOUNCE_MS);
      }
    }
    // The mirror is a cache of THIS answer from here on. ⚠ A document with no
    // language leaves the language's mirror alone: it then caches the
    // account's users.locale, written at sign-in (web i18n
    // applyAccountLocale), and clearing it would paint the next cold load in
    // the browser's language until the account answers.
    for (const k of LOOK_KEYS) {
      if (k === 'locale' && !remote[k]) continue;
      setLocalPref(k, remote[k] ?? '');
    }
    announce();
    return currentPrefs();
  } catch {
    return null;
  } finally {
    settle();
  }
}

let pending: UiPrefs = {};
let timer: ReturnType<typeof setTimeout> | null = null;
let inFlight: Promise<void> | null = null;

async function flush(leaving = false): Promise<void> {
  timer = null;
  const changed = pending;
  pending = {};
  if (!Object.keys(changed).length) return;
  // An embed keeps its preferences on this page and in the mirror; the
  // account copy is the configured host's (`prefsConfigured`).
  if (!configured) return;
  // ⚠⚠ The WHOLE document, wrapped in `{prefs: …}`. `PUT /api/me/prefs`
  // REPLACES the stored document (handlers/userprefs.go: "Put replaces the
  // caller's document for one surface") — sending only what changed would
  // drop every other preference the account holds, which is a data loss that
  // looks like "my palette reset itself".
  const doc = currentPrefs();
  for (const k of ACCOUNT_KEYS) delete doc[k];
  const body = { prefs: doc };
  const doFetch = cfg.fetchImpl ?? (typeof fetch === 'function' ? fetch : null);
  if (!doFetch) return;
  const payload = JSON.stringify(body);
  try {
    await doFetch(url(), {
      method: 'PUT',
      headers: leaving ? headersNow(true) : await headers(true),
      credentials: 'same-origin',
      body: payload,
      // ⚠ Sent while the page is going away: `keepalive` is what lets the
      // request outlive it. Browsers reject a keepalive body over 64 KB
      // outright, so the flag goes only on documents that fit.
      ...(leaving && payload.length < 60000 ? { keepalive: true } : {}),
    });
  } catch {
    /* the change is already on screen and in the mirror; a failed write
       means the next device does not see it, not that this one breaks */
  }
}

/**
 * A preference changed: mirror it now, tell the account shortly.
 *
 * ⚠ The mirror is written FIRST and unconditionally. If the PUT fails, this
 * device still opens the way the person left it — which is exactly the
 * behaviour the product had before the account copy existed.
 */
export function savePref(key: PrefKey, value: string): void {
  remote = { ...remote, [key]: value };
  // Only a LOOK has a first-paint mirror (PREF_LS_KEYS).
  if ((LOOK_KEYS as readonly string[]).includes(key)) setLocalPref(key as LookKey, value);
  pending = { ...pending, [key]: value };
  if (timer !== null) clearTimeout(timer);
  timer = setTimeout(() => {
    inFlight = flush();
  }, PREFS_PUT_DEBOUNCE_MS);
}

/**
 * An account key changed (ACCOUNT_KEYS): this page's copy, and whoever
 * listens, now. Nothing is sent - the caller already asked the key's own
 * route (`accountFetch`), and the surface document does not carry it.
 */
export function setAccountPref(key: PrefKey, value: string): void {
  remote = { ...remote, [key]: value };
  announce();
}

/**
 * Ask the account's API with this host's address, credentials and fetch -
 * the transport the preferences use, so every surface (the browser, the
 * desktop app, an embed) reaches the same record. `null` when the host has
 * no fetch or the network is not there: an account preference is never
 * worth an exception.
 */
export async function accountFetch(path: string, init: { method: string; body?: string }): Promise<Response | null> {
  if (!configured) return null;
  const doFetch = cfg.fetchImpl ?? (typeof fetch === 'function' ? fetch : null);
  if (!doFetch) return null;
  try {
    return await doFetch(`${apiRootOr(cfg.base)}${path}`, {
      method: init.method,
      headers: await headers(init.body !== undefined),
      credentials: 'same-origin',
      body: init.body,
    });
  } catch {
    return null;
  }
}

/** Send anything still waiting, now (a window closing, a test). */
export async function flushPrefs(): Promise<void> {
  if (timer !== null) {
    clearTimeout(timer);
    inFlight = flush();
  }
  await inFlight;
}

/**
 * The page is being hidden or closed: send what is still inside the debounce
 * window NOW, with `keepalive`. Without this a choice made in the last 400 ms
 * (an app's `state.set`, a palette) never left the browser, and the next
 * open read the account's older answer.
 *
 * ⚠ The timer is cleared by `flush` itself, so the debounce cannot send the
 * same document a second time; with nothing pending this sends nothing.
 */
export function flushPrefsOnHide(): void {
  if (timer === null) return;
  clearTimeout(timer);
  inFlight = flush(true);
}

if (typeof window !== 'undefined') {
  window.addEventListener('pagehide', flushPrefsOnHide);
  // The event is fired AT the document.
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'hidden') flushPrefsOnHide();
  });
}

/** Testing seam: forget the session's state. */
export function resetPrefs(): void {
  remote = {};
  hydrated = false;
  // ⚠ The document seal too. It is per-DOCUMENT state and a test file is one
  // document: a spec that opened a public link would otherwise leave every
  // later spec in this file believing it was on one.
  sealed = false;
  pending = {};
  if (timer !== null) clearTimeout(timer);
  timer = null;
  inFlight = null;
  listeners.clear();
  settled = false;
  settleWaiters.clear();
  configured = false;
}
