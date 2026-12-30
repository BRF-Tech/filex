// Shared rig for the desktop end-to-end scripts.
//
// Every one of these scripts has to do the same four things before it can
// measure anything: find Playwright inside the workspace, launch the app
// against a throwaway profile, play the browser's half of the sign-in, and
// report pass/fail. That preamble was copied into each script, so a fix to it
// (the locale pin below is one) landed in whichever copy happened to be open.
//
// ⚠ No OS-level input anywhere. Playwright talks to the renderer; the operator
// keeps their mouse and keyboard.

import fs, { readdirSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
export const DESKTOP = path.resolve(__dirname, '..', '..');
export const REPO = path.resolve(DESKTOP, '..');
export const SHOTS = path.join(REPO, 'shots');

export const SERVER = process.env.FILEX_SERVER ?? 'https://fm.example.com';
export const EMAIL = process.env.FILEX_EMAIL ?? '';
export const PASSWORD = process.env.FILEX_PASSWORD ?? '';
export const STORAGE = process.env.FILEX_STORAGE ?? 'docs';

// FILEX_E2E_PLAYWRIGHT_CORE: a copy of the playwright-core package to drive
// the app with instead of the workspace's. On Linux the runner
// (scripts/chain/job/desktop.sh) hands one whose Electron loader leaves out
// the two switches that make safeStorage plain text (lesson #2266), so the
// workspace's own package is never edited. The copy must find the app's
// Electron from where it lies (desktop.sh links it beside the copy): an
// executablePath would launch the app without Playwright's loader, and the
// app would read its own directory as a file to open.
const PNPM = path.join(REPO, 'node_modules/.pnpm');
const pwDir = readdirSync(PNPM).find((d) => d.startsWith('playwright-core@'));
if (!pwDir && !process.env.FILEX_E2E_PLAYWRIGHT_CORE) throw new Error('playwright-core is not installed — run pnpm install at the repo root');
export const { _electron } = await import(
  pathToFileURL(
    process.env.FILEX_E2E_PLAYWRIGHT_CORE
      ? path.join(process.env.FILEX_E2E_PLAYWRIGHT_CORE, 'index.mjs')
      : path.join(PNPM, pwDir, 'node_modules/playwright-core/index.mjs'),
  ).href
);

export const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

/**
 * The account's language, set the way the window's own control does it
 * (task #258: User settings → Preferences → Language, ui/app.html
 * pickLanguage): the main process writes it to the account and tells every
 * window, which redraws. For a script whose subject is something ELSE seen in
 * another language; lang-e2e.mjs drives the control itself.
 */
export const setAccountLanguage = (win, code) =>
  win.evaluate((c) => window.filexApp.setSettings({ locale: c }), code);

let failed = 0;
export function check(name, ok, detail = '') {
  if (!ok) failed++;
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? `  — ${detail}` : ''}`);
  return ok;
}
export function failures() {
  return failed;
}
/** Prints the tally and exits with a shell-meaningful status. */
export function finish() {
  console.log(`\n==== ${failed === 0 ? 'ALL PASSED' : `${failed} FAILED`} ====`);
  process.exit(failed === 0 ? 0 : 1);
}

export async function api(pathname, init = {}, token) {
  return fetch(`${SERVER}${pathname}`, {
    ...init,
    headers: { ...(token ? { Authorization: `Bearer ${token}` } : {}), ...(init.headers ?? {}) },
  });
}

/**
 * An empty home folder. On a Mac the packaged app keeps its key in the login
 * keychain, which the system looks for under HOME: without one it asks the
 * person where to keep it, in a dialog no suite can answer, and the app never
 * comes up.
 */
export function emptyHome(prefix) {
  const home = fs.mkdtempSync(path.join(os.tmpdir(), prefix));
  if (process.platform === 'darwin') {
    fs.mkdirSync(path.join(home, 'Library'));
    fs.symlinkSync(path.join(os.userInfo().homedir, 'Library', 'Keychains'), path.join(home, 'Library', 'Keychains'));
  }
  return home;
}

/**
 * Launches the app against a throwaway Electron profile and a throwaway HOME.
 *
 * ⚠ Both are mandatory, for two different reasons. The profile keeps the
 * single-instance lock separate, so a run never hijacks or kills the app the
 * operator has open; the HOME keeps the sync engine's `~/.filex/sync` away from
 * their real pairings — the engine deletes files.
 *
 * ⚠ FILEX_CLI is deliberately NOT set: handing the app the path to its own
 * engine is how the suite stayed green while the app said "the sync engine is
 * missing" when launched normally.
 *
 * ⚠ The locale is PINNED. The app follows the OS language now, so on a Turkish
 * machine every text assertion in these scripts would compare English strings
 * against a Turkish UI and fail for the wrong reason. Pass `lang` to test the
 * other side of that on purpose.
 */
export async function launchApp({ env = {}, lang = 'en-US', args = [], packagedOverride, profile = '', home = '' } = {}) {
  // Given: the same installation, started again.
  profile ||= fs.mkdtempSync(path.join(os.tmpdir(), 'filex-e2e-'));
  home ||= emptyHome('filex-home-');
  // packagedOverride drives a COPY of an install (the update suite rewrites
  // that copy's feed URL and must not touch the operator's own app).
  const packaged = packagedOverride ?? process.env.FILEX_APP_BINARY;
  const common = [`--user-data-dir=${profile}`, `--lang=${lang}`, ...args];
  const app = await _electron.launch({
    ...(packaged
      ? { executablePath: packaged, args: common }
      : { args: [DESKTOP, ...common], cwd: DESKTOP }),
    // ⚠ FILEX_NO_UPDATE: a suite run must not race a real update download —
    // and a packaged run driven by FILEX_APP_BINARY would otherwise fetch and
    // stage an installer in the middle of the assertions.
    // ⚠ FILEX_SYNC_DIR: on a Mac the app asks the system for the home folder,
    // which takes no notice of HOME, and the engine goes by HOME.
    env: { ...process.env, FILEX_NO_BROWSER: '1', FILEX_NO_UPDATE: '1', HOME: home, USERPROFILE: home, FILEX_SYNC_DIR: path.join(home, '.filex', 'sync'), ...env },
  });
  if (packaged) console.log(`(driving the PACKAGED app: ${packaged})`);
  return { app, profile, home };
}

/**
 * The first window, and whether it came up on the connect screen.
 *
 * ⚠ WAITS for the server field instead of sampling it. ui/index.html draws its
 * form only after `await filexShell.getState()` — an IPC round trip — so at
 * DOMContentLoaded the field may not exist yet, and `isVisible()` (which never
 * waits) answers false for a screen that appears a moment later. Electron 31
 * happened to win that race; on Electron 44 `starts on the connect screen`
 * went red in two suites while every later check on the same form passed.
 */
export async function connectScreen(app) {
  const connect = await app.firstWindow();
  await connect.waitForLoadState('domcontentloaded');
  const shown = await connect.locator('#server')
    .waitFor({ state: 'visible', timeout: 15_000 }).then(() => true, () => false);
  return { connect, shown };
}

/**
 * A window from `app.waitForEvent('window')`, once it has navigated to `url`.
 *
 * ⚠ The window event fires at CREATION, while the document is still Electron's
 * blank one (url "" / origin "null"), and `waitForLoadState` on that blank
 * page returns at once — so `win.url()` sampled right after is "". Electron 31
 * usually had the first navigation committed by then; Electron 44 does not,
 * and openwith-e2e reported "no editor window" for an editor that opened a
 * moment later. Wait for the real URL before sampling anything. Does not
 * throw on a timeout: the caller's own check reports what was there.
 */
export async function arrived(win, url, timeout = 30_000) {
  await win.waitForURL(url, { timeout }).catch(() => {});
  await win.waitForLoadState('domcontentloaded').catch(() => {});
  return win;
}

/**
 * Plays the browser's half of ONE sign-in over HTTP, on a connect window that
 * is already open, and feeds the code back through the app's own manual-entry
 * box. `signIn` below is the first account; a suite that needs a second one
 * (search-e2e: two accounts on the rail) opens the connect window with
 * `filexApp.addAccount()` and calls this with the second person's password.
 *
 * The manual path is used deliberately: it exercises the same PKCE exchange as
 * the deep link AND proves the escape hatch a user falls back to when the deep
 * link silently does nothing.
 *
 * Returns that person's bearer (for seeding fixtures) and the auth URL.
 */
export async function completeSignIn(connect, { email = EMAIL, password = PASSWORD, label = 'filex desktop — e2e' } = {}) {
  if (!email || !password) throw new Error('set FILEX_EMAIL and FILEX_PASSWORD');
  await connect.waitForLoadState('domcontentloaded');
  await connect.locator('#server').fill(SERVER);
  await connect.locator('#go').click();
  await connect.locator('#authurl').waitFor({ timeout: 15_000 });
  const authUrl = await connect.locator('#authurl').inputValue();

  const u = new URL(authUrl);
  const state = u.searchParams.get('desktop_state');
  const challenge = u.searchParams.get('desktop_challenge');
  if (!state || !challenge) throw new Error('auth URL carried no desktop parameters');

  const login = await fetch(`${SERVER}/api/auth/login`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ email, password, remember: true }),
  });
  if (!login.ok) throw new Error(`browser login failed (${login.status})`);
  const cookie = (login.headers.getSetCookie?.() ?? []).map((c) => c.split(';')[0]).join('; ');
  const token = (await login.clone().json().catch(() => ({}))).token ?? null;

  const done = await fetch(`${SERVER}/api/auth/desktop/complete`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Cookie: cookie },
    body: JSON.stringify({ state, challenge, label }),
  });
  if (!done.ok) throw new Error(`complete failed (${done.status}): ${(await done.text()).slice(0, 160)}`);
  const { code } = await done.json();

  // A successful exchange CLOSES the connect window, so this click never
  // resolves. That is the success path, not a failure.
  await connect.locator('#code').fill(code);
  await connect.locator('#usecode').click().catch(() => {});
  return { token, authUrl };
}

/**
 * The first sign-in: the connect window the app opens with, then the explorer
 * window it opens after.
 *
 * Returns the app window plus an admin bearer for seeding fixtures.
 */
export async function signIn(app, { label = 'filex desktop — e2e' } = {}) {
  if (!EMAIL || !PASSWORD) throw new Error('set FILEX_EMAIL and FILEX_PASSWORD');
  const connect = await app.firstWindow();
  const { token: adminToken, authUrl } = await completeSignIn(connect, { label });

  const win = await arrived(await app.waitForEvent('window', { timeout: 60_000 }), /^app:\/\/filex/);

  // ⚠⚠ Stop here if the window did not load. The preload runs on Chromium's
  // error page too, so `window.filexApp` exists there and no password field is
  // visible — every check after this would report PASS against a window showing
  // nothing at all. Measured: a missing web bundle produced 6 green checks on
  // chrome-error://chromewebdata/.
  const origin = await win.evaluate(() => location.origin);
  if (origin !== 'app://filex') {
    throw new Error(`the explorer never loaded (${win.url()}) — run \`pnpm run build\` first`);
  }
  return { win, adminToken, authUrl };
}

/** Dismisses the explorer's first-run tour, which otherwise swallows clicks. */
export async function skipTour(win) {
  await win.evaluate(() => {
    const b = [...document.querySelectorAll('button')].find((x) =>
      /Turu atla|Skip the tour|Skip/i.test(x.textContent ?? ''));
    b?.click();
  });
  await win.waitForTimeout(300);
}

/**
 * Fires mouse events at the row (or grid tile) for `name`.
 *
 * ⚠ Match on the name element's `title`, never on `textContent === name`.
 * A row's name span also holds its badges — the search "in content" one, and
 * since selective sync an availability glyph (✓ ◐ ⟳ ☁) — so the text reads
 * "report.pdf ☁" and an exact-text match finds NOTHING while looking exactly
 * like a UI that lost the row. Measured: the whole keep suite went red the day
 * badges landed, none of it a product fault.
 *
 * types: any of 'click' | 'dblclick' | 'contextmenu' (in order). Returns
 * whether a row was found.
 *
 * ⚠ A click OPENS the item (issue #26: only the checkbox selects). To select
 * a row, use `tickRow` — a 'click' here walks into the folder or opens the
 * file, and whatever the script does next happens somewhere else.
 */
export async function rowEvent(win, name, types = ['click']) {
  const found = await win.evaluate(({ n, ts }) => {
    const byTitle = [...document.querySelectorAll('.fe-list__name, .fe-grid__label')]
      .find((e) => e.getAttribute('title') === n);
    const row = byTitle
      ?? [...document.querySelectorAll('*')].find(
        (e) => e.children.length === 0 && (e.textContent ?? '').trim() === n);
    if (!row) return false;
    for (const t of ts) {
      row.dispatchEvent(new MouseEvent(t, { bubbles: true, clientX: 320, clientY: 260 }));
    }
    return true;
  }, { n: name, ts: types });
  await win.waitForTimeout(types.includes('contextmenu') ? 700 : 400);
  return found;
}

/**
 * Selects the row (or grid card) for `name` the way a person does since
 * issue #26: by ticking its checkbox, the one click that selects. Same `title`
 * match as `rowEvent`. Returns whether the checkbox was found.
 */
export async function tickRow(win, name) {
  const found = await win.evaluate((n) => {
    const byTitle = [...document.querySelectorAll('.fe-list__name, .fe-grid__label')]
      .find((e) => e.getAttribute('title') === n);
    const item = byTitle?.closest('[data-fe-path]')
      ?? [...document.querySelectorAll('[data-fe-path]')].find((r) => (r.textContent ?? '').includes(n));
    const box = item?.querySelector('.fe-list__check');
    if (!box) return false;
    box.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    return true;
  }, name);
  await win.waitForTimeout(400);
  return found;
}
