/**
 * The link mailed to an address an account asks for (docs/SSO.md, "Changing an
 * email address"): `<base>/drive/confirm-email#confirm=<token>`.
 *
 * The token rides in the fragment, which no server log and no Referer sees,
 * and leaves the address bar as soon as the page has read it. It works only in
 * a session of the account that asked, so the page may have to send the reader
 * to the sign-in page and back: this tab keeps it meanwhile, and nothing else
 * does.
 */
const KEY = 'filex.confirmEmail';

/** The token in a `#confirm=<token>` fragment, or null. */
export function readConfirmFragment(hash: string | null | undefined): string | null {
  const m = /^#confirm=([^&]+)/.exec(hash ?? '');
  if (!m) return null;
  try {
    return decodeURIComponent(m[1]).trim() || null;
  } catch {
    return null;
  }
}

/** Remembers the link for this tab. */
export function keepConfirmToken(token: string): void {
  try {
    sessionStorage.setItem(KEY, token);
  } catch {
    /* no storage: the link works while the page is open */
  }
}

/** The link this tab holds, or null. */
export function keptConfirmToken(): string | null {
  try {
    return sessionStorage.getItem(KEY) || null;
  } catch {
    return null;
  }
}

/** Forgets it: used, or no good. */
export function dropConfirmToken(): void {
  try {
    sessionStorage.removeItem(KEY);
  } catch {
    /* nothing was kept */
  }
}
