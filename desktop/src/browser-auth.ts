import { net, shell } from 'electron';
import crypto from 'node:crypto';
import os from 'node:os';
import { desktopClientName } from './client-name.js';
import { normalizeServerUrl } from './server-url.js';

// Desktop half of the browser authorization flow.
//
// The app never asks for a password. It sends the user to their own server in
// the SYSTEM browser and waits to be handed a credential over a `filex://`
// deep link. That is the only way an install behind Keycloak/OIDC — passkeys,
// MFA, corporate SSO — can be signed into at all, and it also means the user
// types their password into their IdP's real page rather than into our window.

export interface PendingAuth {
  state: string;
  verifier: string;
  serverUrl: string;
  /** The URL the browser was sent to. Kept so an automated run can drive the
   *  browser half itself instead of opening a real window on someone's
   *  desktop (see FILEX_NO_BROWSER). */
  authUrl: string;
  /** This sign-in's answer to the certificate switch (src/tls-trust.ts): it
   *  counts from the start, and the account takes it when the sign-in ends. */
  insecureSkipTLSVerify?: boolean;
}

function b64url(buf: Buffer): string {
  return buf.toString('base64url');
}

// What a human types, normalized — server-url.ts, where node:test can reach it.
export { normalizeServerUrl };

/** Opens the server's own login page in the system browser and returns the
 *  material needed to finish. */
export function beginBrowserAuth(serverInput: string, confirmHttp?: (server: string) => boolean): PendingAuth {
  const serverUrl = normalizeServerUrl(serverInput, confirmHttp);
  const state = b64url(crypto.randomBytes(24));
  const verifier = b64url(crypto.randomBytes(32));
  const challenge = b64url(crypto.createHash('sha256').update(verifier).digest());

  const url = new URL(`${serverUrl}/admin/login`);
  url.searchParams.set('desktop_state', state);
  url.searchParams.set('desktop_challenge', challenge);
  // The name the key is listed under on the server (task #454): a server
  // from before 0.70 ignores it and names the pairing itself.
  url.searchParams.set('client', desktopClientName(process.platform, os.hostname()));
  const authUrl = url.toString();
  // FILEX_NO_BROWSER exists so an automated run can exercise this flow without
  // throwing a browser window onto the operator's desktop. It only suppresses
  // the launch — state, verifier and challenge are produced exactly as in a
  // real run, so the test still proves the real thing.
  if (process.env.FILEX_NO_BROWSER !== '1') {
    // The SYSTEM browser, not an embedded window: that is where the user's
    // existing SSO session and passkeys live, and where they can see the real
    // address bar before typing a password.
    void shell.openExternal(authUrl);
  }

  return { state, verifier, serverUrl, authUrl };
}

export interface ExchangeResult {
  token: string;
  email: string;
}

/** Trades the one-time code from the deep link for the durable token.
 *
 * The server's certificate is judged where every request of this process is
 * (src/tls-trust.ts): `pending.insecureSkipTLSVerify` counts from the moment the
 * attempt starts, because this is the first request that needs it. */
export async function exchangeCode(
  pending: PendingAuth,
  state: string,
  code: string,
): Promise<ExchangeResult> {
  if (state !== pending.state) {
    // A deep link whose state does not match the attempt we started is either
    // stale or someone else's; completing it would bind the wrong account.
    throw new Error('authorization does not match the pending request');
  }
  // ⚠⚠ `net.fetch`, never the global `fetch`. The global one is Node's own
  // HTTP client: it ignores the system's certificate store and proxy, so a
  // server behind a company or home CA — trusted by the browser that just
  // signed in — failed here with a bare "fetch failed", and the one-time code
  // was spent (issue #36, v0.43.0). `net.fetch` is Chromium's stack, the same
  // one every other request in this process already uses.
  const res = await net.fetch(`${pending.serverUrl}/api/auth/desktop/exchange`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ state, code, verifier: pending.verifier }),
  });
  if (!res.ok) {
    const body = (await res.text().catch(() => '')).trim();
    // The server answers `{"error": <code>, "message": <its sentence>}`; the
    // person reads the sentence, not the JSON around it (it is shown on the
    // sign-in window, issue #36) - the server's `message` first, in the
    // reader's language (0.54, docs/API-ERRORS.md), else an older `error`.
    let reason = body;
    try {
      const parsed = JSON.parse(body) as { error?: unknown; message?: unknown };
      if (typeof parsed?.message === 'string' && parsed.message.trim()) reason = parsed.message.trim();
      else if (typeof parsed?.error === 'string' && parsed.error) reason = parsed.error;
    } catch {
      /* not JSON — keep the text */
    }
    throw new Error(`exchange failed (${res.status})${reason ? `: ${reason.slice(0, 200)}` : ''}`);
  }
  return (await res.json()) as ExchangeResult;
}

/**
 * Ends this account's key on the server: "Sign out" (task #454). Before 0.70
 * signing out only forgot the key here, and it stayed live and listed on the
 * server until somebody deleted it by hand.
 *
 * Best effort and short: the account is forgotten here whatever the answer.
 * 200 (ended) and 401 (already ended or expired) both mean the key is gone;
 * a server from before 0.70 has no such route (`token_self_revoke` absent
 * from its capabilities) and answers 404, and an unreachable one does not
 * answer at all - for those the key stays listed on the server's API keys
 * page, where its owner can delete it.
 */
export async function revokeToken(serverUrl: string, token: string): Promise<'revoked' | 'kept'> {
  try {
    const res = await net.fetch(`${serverUrl}/api/auth/token`, {
      method: 'DELETE',
      headers: { Authorization: `Bearer ${token}` },
      signal: AbortSignal.timeout(5000),
    });
    return res.ok || res.status === 401 ? 'revoked' : 'kept';
  } catch {
    return 'kept';
  }
}

/** Parses `filex://auth?state=…&code=…`. Returns null for anything else so a
 *  stray deep link cannot drive the flow. */
export function parseAuthDeepLink(raw: string): { state: string; code: string } | null {
  try {
    const u = new URL(raw);
    if (u.protocol !== 'filex:') return null;
    if (u.host !== 'auth' && u.pathname.replace(/\//g, '') !== 'auth') return null;
    const state = u.searchParams.get('state');
    const code = u.searchParams.get('code');
    return state && code ? { state, code } : null;
  } catch {
    return null;
  }
}
