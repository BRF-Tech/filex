// Browser half of the desktop authorization hand-off, and of its redirect
// delivery mode: an application connecting to filex the same way (#370).
//
// The desktop app cannot show a login form of its own without cutting off every
// install that authenticates through an IdP. So it opens THIS app in the
// browser with two parameters and waits. Once the user is signed in — by
// whatever means this server supports — we mint the desktop's token and hand
// back a one-time code over a `filex://` deep link.
//
// An application on another server (a webmail, a dashboard) uses the SAME sign-in
// screen and the same two parameters, under neutral names if it likes
// (`connect_state` / `connect_challenge`), plus `redirect_uri` (where its code
// goes), `name` (what it calls itself) and optionally `scope` (`read,write`).
// That is redirect mode, and it differs from the desktop's in one step: the
// person is ASKED first, on this screen, "Connect <name> to filex?" - with
// the name, the address it goes back to and the account the server answers
// (POST /api/auth/connect/check), never what the link said. Without the
// question a link to this page, sent to anybody signed in, would hand their
// account to whoever wrote the link. The desktop mode keeps its automatic
// completion: its deep link lands on the person's own machine.
//
// ⚠ The parameters are stashed in sessionStorage rather than read straight off
// the URL at completion time, because the OIDC round-trip DESTROYS the query:
// the SPA bounces to the IdP and the backend callback lands the browser on
// /admin/ with a clean URL. Stashing on arrival is what makes the SSO path work
// at all — which is the entire reason this flow exists.

import { api } from '../api/client';

const KEY = 'filex.desktopHandoff';

/** Generous bounds on what a link may stash; the server checks the values. */
const MAX = { state: 512, challenge: 256, redirect: 2048, name: 200, scope: 200, client: 200 } as const;

/** What sessionStorage holds. A stash from before redirect mode has only the
 *  first two, and reads as the desktop's. */
interface Stash {
  state: string;
  challenge: string;
  /** The deep-link pairing's own name for itself (`client`, task #454). */
  client?: string;
  redirect_uri?: string;
  name?: string;
  scope?: string;
}

export type PendingHandoff =
  | { mode: 'desktop'; state: string; challenge: string; client?: string }
  | { mode: 'connect'; state: string; challenge: string; redirectUri: string; name: string; scope: string };

function text(v: unknown, max: number): string {
  const s = Array.isArray(v) ? v[0] : v;
  if (typeof s !== 'string') return '';
  const t = s.trim();
  return t && t.length <= max ? t : '';
}

/** Called on the login screen: remember a desktop authorization if one is in
 *  flight. No-op for ordinary web visitors. */
export function stashDesktopHandoff(state?: unknown, challenge?: unknown): void {
  stashHandoffFromQuery({ desktop_state: state, desktop_challenge: challenge });
}

/**
 * Called on the login screen (and by the router, before a session that is
 * already there sends the browser on): remember a desktop authorization, or
 * an application's connect request, when the address carries one. No-op for
 * ordinary web visitors.
 */
export function stashHandoffFromQuery(query: Record<string, unknown>): void {
  const state = text(query.connect_state, MAX.state) || text(query.desktop_state, MAX.state);
  const challenge = text(query.connect_challenge, MAX.challenge) || text(query.desktop_challenge, MAX.challenge);
  if (!state || !challenge) return;
  const stash: Stash = { state, challenge };
  const redirect = text(query.redirect_uri, MAX.redirect);
  // The deep-link pairing names itself (task #454): the phone app sends
  // `client=filex Android - <model>`, the desktop `filex desktop - <OS>`,
  // and the key is listed under it. The server cleans and cuts it.
  const client = text(query.client, MAX.client);
  if (client && !redirect) stash.client = client;
  if (redirect) {
    stash.redirect_uri = redirect;
    stash.name = text(query.name, MAX.name);
    stash.scope = text(query.scope, MAX.scope);
  } else if (query.redirect_uri !== undefined) {
    // A redirect address that is not a usable string is not a desktop
    // pairing either: nothing is stashed.
    return;
  }
  try {
    sessionStorage.setItem(KEY, JSON.stringify(stash));
  } catch {
    /* private mode — the hand-off simply won't complete, and the app says so */
  }
}

function read(): PendingHandoff | null {
  let raw: string | null = null;
  try {
    raw = sessionStorage.getItem(KEY);
  } catch {
    return null;
  }
  if (!raw) return null;
  let s: Partial<Stash>;
  try {
    s = JSON.parse(raw) as Partial<Stash>;
  } catch {
    return null;
  }
  const state = text(s?.state, MAX.state);
  const challenge = text(s?.challenge, MAX.challenge);
  if (!state || !challenge) return null;
  const redirectUri = text(s.redirect_uri, MAX.redirect);
  if (!redirectUri) {
    const client = text(s.client, MAX.client);
    return client ? { mode: 'desktop', state, challenge, client } : { mode: 'desktop', state, challenge };
  }
  return { mode: 'connect', state, challenge, redirectUri, name: text(s.name, MAX.name), scope: text(s.scope, MAX.scope) };
}

/** Forgets the stash: before any navigation the hand-off makes, so a failed
 *  attempt does not re-fire on every later page. */
export function clearHandoff(): void {
  try {
    sessionStorage.removeItem(KEY);
  } catch {
    /* ignore */
  }
}

/** The hand-off waiting in this tab, without spending it. */
export function pendingHandoff(): PendingHandoff | null {
  return read();
}

export function hasPendingHandoff(): boolean {
  return read() !== null;
}

/**
 * Called once the browser session is authenticated. Mints the token server-side
 * and navigates to the deep link.
 *
 * Returns the one-time code when a hand-off was completed (null when there was
 * none). The caller SHOWS that code: the deep link may silently do nothing, and
 * the code is the manual way back into the app.
 *
 * ⚠ The desktop's only: a connect request waiting in this tab is never
 * completed here (it is asked, below), and is left in place.
 */
export async function completeDesktopHandoff(): Promise<string | null> {
  const pending = read();
  if (!pending || pending.mode !== 'desktop') return null;
  // Clear FIRST: a failed attempt must not leave a stash that re-fires on every
  // later navigation.
  clearHandoff();

  const { state, challenge } = pending;
  const { data } = await api.post('/auth/desktop/complete', {
    state,
    challenge,
    // The app's own name when it sent one; an app from before 0.70 sends
    // none and is listed as it always was.
    label: pending.client || `filex desktop - ${navigator.platform || 'unknown'}`,
  });
  // Only the code travels in the URL; the token stays on the wire. The desktop
  // exchanges it using a verifier that never left that process.
  const code = data.code as string;
  // Try the deep link. There is no reliable way to detect that it failed — the
  // browser simply does nothing when no handler is registered — so the caller
  // ALSO shows the code. A user whose OS never registered the filex:// scheme
  // (portable browser, locked-down machine, or they finished sign-in on a
  // phone) can then type it into the app's waiting screen by hand.
  window.location.href = `filex://auth?state=${encodeURIComponent(state)}&code=${encodeURIComponent(code)}`;
  return code;
}

/** The server's answer about a connect request (POST /api/auth/connect/check). */
export interface ConnectCheck {
  /** The address's host, and its origin: where the person goes back to. */
  host: string;
  origin: string;
  /** The application's name, as the server cleaned it. */
  name: string;
  /** What the key will hold, trimmed to the account (a viewer reads only). */
  scope: string;
  verbs: string[];
  comments: boolean;
  /** The signed-in account. */
  email: string;
  /** Where "Cancel" goes: the application's address with error=access_denied. */
  deny_url: string;
}

type Connect = Extract<PendingHandoff, { mode: 'connect' }>;

/** Asks the server whether the request may be put to the person, and how. */
export async function checkConnect(p: Connect): Promise<ConnectCheck> {
  const { data } = await api.post<ConnectCheck>('/auth/connect/check', {
    state: p.state,
    redirect_uri: p.redirectUri,
    scope: p.scope,
    name: p.name,
  });
  return {
    host: String(data?.host ?? ''),
    origin: String(data?.origin ?? ''),
    name: String(data?.name ?? ''),
    scope: String(data?.scope ?? ''),
    verbs: Array.isArray(data?.verbs) ? data.verbs.map(String) : [],
    comments: data?.comments === true,
    email: String(data?.email ?? ''),
    deny_url: String(data?.deny_url ?? ''),
  };
}

/** The person said "Allow": the server parks a one-time code for the
 *  application and answers the address to go to, carrying it. */
export async function allowConnect(p: Connect): Promise<{ code: string; email: string; redirect: string }> {
  const { data } = await api.post('/auth/connect/complete', {
    state: p.state,
    challenge: p.challenge,
    redirect_uri: p.redirectUri,
    name: p.name,
    scope: p.scope,
    allow: true,
  });
  return { code: String(data?.code ?? ''), email: String(data?.email ?? ''), redirect: String(data?.redirect ?? '') };
}

/** Which body the question uses: the token's verbs, no more and no less. */
export function connectBodyKey(verbs: readonly string[]): 'bodyRead' | 'bodyWrite' | 'bodyDelete' {
  if (verbs.includes('delete')) return 'bodyDelete';
  if (verbs.includes('write')) return 'bodyWrite';
  return 'bodyRead';
}

/** An address the browser may be sent to: absolute http(s), nothing else. */
export function navigableUrl(raw: string): string | null {
  try {
    const u = new URL(raw);
    return u.protocol === 'https:' || u.protocol === 'http:' ? u.href : null;
  } catch {
    return null;
  }
}
