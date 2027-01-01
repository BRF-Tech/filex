/**
 * recentShown - the person's "Show recent files" setting (GitHub #227).
 *
 * Off, Home draws no Recent block and the side menu no Recent row. Only what is
 * shown changes: filex remembers what was opened as before.
 *
 * ⚠ ONE answer per ACCOUNT (lib/prefs ACCOUNT_KEYS `hideRecent`), so the
 * browser, the desktop app and an embed that names its surface agree. It has
 * its own route, and this browser keeps a copy for the first paint: without it
 * the row would be drawn on every load and taken away when the account answers.
 */
import { ref } from 'vue';
import {
  accountFetch,
  currentPrefs,
  hasSession,
  onPrefs,
  prefsConfigured,
  prefsHydrated,
  registerPersonalForget,
  registerPersonalMirror,
  setAccountPref,
} from './prefs';

/** The first-paint copy; a sign-out removes it. */
export const HIDE_RECENT_LS_KEY = 'filex.hideRecent';
registerPersonalMirror(HIDE_RECENT_LS_KEY);

/** Bumped when the answer may have changed, so computed readers re-run. */
const version = ref(0);

function mirrored(): boolean {
  try {
    return localStorage.getItem(HIDE_RECENT_LS_KEY) === 'on';
  } catch {
    return false;
  }
}

onPrefs((p) => {
  try {
    if (p.hideRecent === 'on') localStorage.setItem(HIDE_RECENT_LS_KEY, 'on');
    else localStorage.removeItem(HIDE_RECENT_LS_KEY);
  } catch {
    /* blocked site data: the account's answer is used all the same */
  }
  version.value++;
});
registerPersonalForget(() => {
  version.value++;
});

/** Home and the side menu leave Recent out. Reactive. */
export function recentHidden(): boolean {
  void version.value;
  if (!hasSession()) return false;
  return currentPrefs().hideRecent === 'on' || (!prefsHydrated() && mirrored());
}

/** There is an account here to keep the answer on. */
export function recentSettable(): boolean {
  return prefsConfigured() && hasSession();
}

/**
 * The person turned it on or off: on screen now, and back to what it was when
 * the account did not take it (`false`).
 */
export async function setRecentHidden(hidden: boolean): Promise<boolean> {
  const was = recentHidden();
  setAccountPref('hideRecent', hidden ? 'on' : '');
  const res = await accountFetch('/api/me/recent', { method: 'PUT', body: JSON.stringify({ hidden }) });
  if (res?.ok) return true;
  setAccountPref('hideRecent', was ? 'on' : '');
  return false;
}
