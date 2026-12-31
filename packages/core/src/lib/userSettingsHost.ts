/**
 * The user settings dialog's contract with whoever opens it.
 *
 * ⚠⚠ ONE dialog (components/UserSettingsDialog.vue) for every surface. It lived
 * in web/src until 2026-09-27, bound to the admin app's pinia stores, its axios
 * client and vue-i18n; the desktop app opened it in the browser because nothing
 * else could draw it (owner, the same day: *"Kullanıcı ayarları uygulamanın
 * İÇİNDE açılsın"*). It moved into this package, and what it needs from a host
 * is written down here instead of being imported from one.
 *
 * Two kinds of thing a host hands over:
 *
 *   1. What the dialog cannot know by itself — who is signed in, what the
 *      server can do, how to reach the account's endpoints, how to say "saved".
 *      Every host gives these.
 *   2. Rows that only make sense on SOME surfaces: the admin app's language
 *      switch and start page, the "open files with one click" preference, the
 *      desktop-app downloads, the browser-notification switch. A host that
 *      leaves one out gets no row for it — which is how the desktop app avoids
 *      drawing a second door to what its own Settings already carries
 *      (language, single/double click) or to what does not exist there (a
 *      start page, a download of itself, the browser's notification API).
 *
 * Pure types plus one transport; no Vue.
 */
import type { EventOff } from './serverRules';
import type { ExternalServiceStatus } from '../types/FileNode';
import type { PluginActionsResponse } from '../types/Plugins';
import type { WebPushController } from './webPush';
import type { AccountCheckAnswer, AccountCheckQuery } from './accountRules';
import type { AssistantCapability, AssistantMe, AssistantPrefs } from './assistant';
import { importsCall, type ImportsCall } from './imports';
import type { ApiToken } from '../types/Tokens';
import type { DevicePairing, DevicePairingStart, PasswordChanged } from '../types/Devices';
import type { UploaderMade, UploaderRequest, UploaderSaved, UploadersList } from '../types/Uploaders';

/** The signed-in person, as the dialog reads and writes it. */
export interface SettingsUser {
  id?: number;
  email?: string | null;
  username?: string | null;
  display_name?: string | null;
  avatar_url?: string | null;
  totp_enabled?: boolean;
  /** false: the account signs in elsewhere (SSO) and no dialog asks for its
   *  password. Absent from a server before 0.75: asked for. */
  has_password?: boolean;
  role?: string | null;
  locale?: string | null;
  timezone?: string | null;
  /** The address the person asked to change to: not theirs until confirmed. */
  email_change?: SettingsEmailChange | null;
  /** Nobody confirmed the address the account has. */
  email_unconfirmed?: boolean;
}

/** An address waiting to be confirmed (backend model.EmailChange). */
export interface SettingsEmailChange {
  email: string;
  /** A link went to the address; false: an administrator decides. */
  mailed: boolean;
  created_at?: string;
  expires_at?: string | null;
}

/** `GET /api/files/quota/me`. */
export interface SettingsQuota {
  used_bytes: number;
  quota_bytes: number;
  percent_used: number;
  unlimited: boolean;
}

/** `GET/PATCH /api/notifications/settings` — the person's own switches. */
export interface SettingsNotificationPrefs {
  in_app_enabled: boolean;
  muted_events: string[];
  /**
   * The digest's urgent choices: kind -> told at once? A kind it does not name
   * follows the administrator's default (`digest.default_urgent`). ⚠ Sent only
   * when an urgent switch changes: a save without it keeps what is stored, and
   * a save WITH it first tells what is held under the old choice (backend
   * handlers/notifications.go UpdateSettings).
   */
  urgent_overrides?: Record<string, boolean>;
  /** What the server says of the digest - read only; null when it is off. */
  digest?: SettingsNotificationDigest | null;
}

/** The notification digest as the settings pane draws it (backend notify
 *  digest.go PersonDigestView). */
export interface SettingsNotificationDigest {
  /** How long the kinds that are not urgent are held, in minutes. */
  window_minutes: number;
  /** The kinds told at once: the person's choices over the defaults. */
  urgent_events: string[];
  /** The administrator's urgent list. */
  default_urgent: string[];
  /** Every kind a choice can be made about. */
  events: string[];
  /** The administrator alerts among them - one switch in the pane. */
  admin_events: string[];
}

/** What the server says it can do — the fields the dialog reads. */
export interface SettingsCapabilities {
  version?: string;
  /** The release alone (`v0.54.0`), for the version line (#211). */
  release?: string;
  /** The notification events that cannot happen here, by event: why, whether
   *  this caller could change it, and the server's sentence (#211, audit B16). */
  event_off?: Record<string, EventOff>;
  caller_admin?: boolean;
  /** Whether this caller is signed in (true) or goes through an API key, as a
   *  paired app does (false). The server confirms an address only for the
   *  first. Absent: nobody was signed in, or an older server. */
  caller_session?: boolean;
  /** A phone connects from a QR code (`/api/auth/device/*`). */
  device_qr?: boolean;
  demo_mode?: boolean;
  /** 0.51 - the document server (Default apps: whether a choice of ONLYOFFICE
   *  for a .csv is available, lib/serviceGate onlyOfficeUsable). */
  onlyoffice_url?: string | null;
  external?: { onlyoffice?: ExternalServiceStatus };
  /** wiring:e2 vault - the server has the vault API (the idle-time row). */
  e2e_vault?: boolean;
  /** The AI assistant's state for this caller (task #269). */
  assistant?: AssistantCapability;
  /** This person may import from another cloud (the Import tab). */
  imports?: boolean;
  /** Rules run on this server and this person may have some (the Rules tab). */
  rules?: boolean;
}

/** The account's own endpoints — every one of them open to every signed-in
 *  account (backend routes.go, "authenticated user routes"). */
export interface UserSettingsApi {
  /** ⚠ A new `email` is only asked for: the answer keeps the old one and names
   *  the new one in `email_change`. `current_password` goes with it. */
  updateProfile(patch: Partial<SettingsUser> & { current_password?: string }): Promise<SettingsUser>;
  /** `POST /api/auth/profile/email/verify`: mails the link that confirms the
   *  address again. Optional, as `cancelEmail`: a host without them draws no
   *  buttons. */
  verifyEmail?(): Promise<{ email_change: SettingsEmailChange }>;
  /** `DELETE /api/auth/profile/email`: the account keeps its address. */
  cancelEmail?(): Promise<void>;
  /** `POST /api/auth/account/check`: whether an address / a username would
   *  be accepted, in the server's words (lib/accountRules). Optional: a host
   *  without it checks on Save only. */
  checkAccount?(q: AccountCheckQuery): Promise<AccountCheckAnswer>;
  /** `POST /api/auth/password`. `signOutDevices`: the connected phones and
   *  computers are signed out too, except the one asking. `endAllAccess`: and
   *  every API key, connected app, SSH key, S3 key and NFS export ends. */
  changePassword(current: string, next: string, signOutDevices: boolean, endAllAccess?: boolean): Promise<PasswordChanged | void>;
  enrollTotp(): Promise<{ secret: string; qr_svg: string; recovery_codes?: string[] }>;
  verifyTotp(code: string): Promise<void>;
  /** `POST /api/auth/totp/disable`: the account's password and a code. */
  disableTotp(password: string, code: string): Promise<void>;
  quota(): Promise<SettingsQuota>;
  notificationSettings(): Promise<SettingsNotificationPrefs | null>;
  updateNotificationSettings(prefs: SettingsNotificationPrefs): Promise<SettingsNotificationPrefs | null>;
  /**
   * 0.50 - `GET /api/files/plugins/actions`: the app interfaces that open
   * files and the administrator's open rules, so Default apps can say which
   * of the person's choices are still available. Absent: the pane lists the
   * choices without judging them.
   */
  pluginActions?(): Promise<PluginActionsResponse>;
  /**
   * wiring:e2 vault - `GET / PUT /api/files/e2e/vault/prefs`: how long a
   * vault this person writes to stays theirs while they do nothing, in
   * minutes (1-10, 3 until set). Kept on the server for the person, not per
   * browser. Absent: the row is not drawn.
   */
  vaultIdle?(): Promise<number>;
  setVaultIdle?(minutes: number): Promise<number>;
  /**
   * The AI assistant (task #269) - `GET /api/files/assistant`: its state for
   * the person, who reads what they write (provider and model), how long a
   * conversation is kept, and their own choice. Absent: the pane says only
   * what `capabilities.assistant` says.
   */
  assistant?(): Promise<AssistantMe>;
  /** `PUT /api/files/assistant/prefs`: the person's own choice. */
  setAssistantPrefs?(prefs: AssistantPrefs): Promise<AssistantPrefs>;
  /** `DELETE /api/files/assistant/conversations`: every conversation, gone. */
  clearAssistantHistory?(): Promise<void>;
  /**
   * Uploaders (0.60) - `/api/auth/uploaders`: the person's upload
   * destinations, each a key for one program (UploadersPanel). Absent: the
   * Uploaders tab is not drawn.
   */
  uploaders?(): Promise<UploadersList>;
  createUploader?(req: UploaderRequest): Promise<UploaderMade>;
  updateUploader?(id: number, req: UploaderRequest): Promise<UploaderSaved>;
  /** A new key; the old one stops working at once. */
  rotateUploaderKey?(id: number): Promise<UploaderMade>;
  deleteUploader?(id: number): Promise<void>;
  /**
   * Import from another cloud: one request under `/api/files` (lib/imports
   * importsClient does the rest). Absent: the Import tab is not drawn.
   */
  importsCall?: ImportsCall;
  /** Rules, the same way (lib/rules rulesClient). Absent: no Rules tab. */
  rulesCall?: ImportsCall;
  /**
   * The person's connected apps (DevicesPanel): the keys the desktop and phone
   * apps hold (`GET /api/tokens`, source `desktop`). Absent: the Devices tab is
   * not drawn.
   */
  devices?(): Promise<ApiToken[]>;
  /** `DELETE /api/tokens/{id}`: that app is signed out at once. */
  disconnectDevice?(id: number): Promise<void>;
  /**
   * Connect a phone from a QR code (`/api/auth/device/*`). Only for a host
   * whose credential is the person's own SESSION: the server lets no key make
   * another one (`session_required`). Absent: the panel says to do it in the
   * browser.
   */
  startDevice?(): Promise<DevicePairingStart>;
  deviceState?(id: string): Promise<DevicePairing>;
  allowDevice?(id: string, check: string): Promise<DevicePairing>;
  cancelDevice?(id: string): Promise<void>;
}

export type SettingsThemeMode = 'light' | 'auto' | 'dark';
export type BrowserNotifyPermission = 'granted' | 'denied' | 'default' | 'unsupported';

export interface UserSettingsHost {
  /** The language on screen — any offered code, a language pack's included. */
  readonly locale: string;
  readonly user: SettingsUser | null;
  /** The account's role is administrator — of its tenant, of the supertenant or
   *  of a single-tenant install. ⚠ Not `capabilities.caller_admin`, which is
   *  the narrower "may set the INSTANCE up" (the supertenant's alone on a
   *  multi-tenant install). It draws the account's badge, and decides who is
   *  offered the switch for a new encryption request (lib/webhookEvents). */
  readonly isAdmin: boolean;
  /** The demo account: nothing it changes may be saved. */
  readonly demoReadOnly: boolean;
  readonly capabilities: SettingsCapabilities | null;
  readonly api: UserSettingsApi;
  /** The server's answer after a profile write replaces the person. */
  setUser(user: SettingsUser): void;
  toast(kind: 'success' | 'error' | 'warn', message: string): void;
  /** A failed request, said for a person. */
  errorText(err: unknown, fallback: string): string;
  /** This person's time zone on this surface (lib/timezone accountZoneControl). */
  readonly zone: { get(): string; set(tz: string): void };
  /** Light / automatic / dark — whichever store this surface paints from. */
  readonly mode: { get(): SettingsThemeMode; set(mode: SettingsThemeMode): void };
  /**
   * What this installation is called: the Branding page's name (`GET
   * /api/branding`), the same answer the server writes into the installed
   * web app's manifest (spa_brand.go). The rows about putting the web app on
   * a home screen and about its notifications name it, so they say the name
   * the home screen will show (#219). Absent or empty: "filex".
   */
  readonly brandName?: string;

  /* ── rows only some surfaces have (absent → not drawn) ─────────────────── */

  /** The interface language (the admin app). The dialog also writes it to the
   *  account, so the next device opens in it. */
  readonly language?: { pick(code: string): void };
  /** Where the app lands after sign-in (the admin app's router). */
  readonly startPage?: { readonly options: string[]; get(): string | null; set(page: string): void };
  /** Whether one click or two opens a file. `get` answers undefined when
   *  nothing was chosen here; the explorer fills in the gesture in force. */
  readonly openTrigger?: { get(): 'single' | 'double' | undefined; set(v: 'single' | 'double'): void };
  /** Where to download the desktop app for this machine. */
  readonly desktopApp?: {
    readonly platform: string | null;
    readonly platformLabel: string;
    /** `other`: the same file for the other processor (x64 / arm64), drawn
     *  beside the row. The host writes every word, this dialog none. */
    readonly downloads: Array<{
      href: string;
      label: string;
      hint: string;
      arch?: string;
      other?: { arch: string; label: string; href: string };
    }>;
    readonly releasesUrl: string;
  };
  /**
   * Installing the web app itself on this device - a phone or a tablet in a
   * browser (task #190). The permanent home of the offer the app's reminder
   * makes once, as `desktopApp` is the desktop app's.
   *
   * `state`: `prompt` - the browser offers an install, `install()` opens its
   * dialog; `ios` - Safari's Share → Add to Home Screen; `menu` - the
   * browser's own menu; `null` - nothing to offer (already installed, or a PC,
   * which is offered the desktop app). Absent or `null` → not drawn.
   */
  readonly installApp?: {
    readonly state: 'prompt' | 'ios' | 'menu' | null;
    install(): Promise<'accepted' | 'dismissed' | 'unavailable'>;
  };
  /** The browser's own notifications (the admin app in a browser tab). */
  readonly browserNotifications?: {
    readonly desktopShell: boolean;
    permission(): BrowserNotifyPermission;
    enabled(): boolean;
    setEnabled(on: boolean): void;
    ask(): Promise<BrowserNotifyPermission>;
  };
  /**
   * The operating system's own notifications on this device while the app
   * runs - the desktop app's (task #258: its switch moved from the app's own
   * Settings into this dialog, under Notifications → This device). Absent →
   * not drawn.
   */
  readonly deviceNotifications?: {
    enabled(): boolean;
    setEnabled(on: boolean): void | Promise<void>;
  };
  /**
   * Push notifications on this device (#191, lib/webPush): what the bell
   * tells the person reaches this phone or browser while filex is closed.
   * Given by a host that runs filex's own service worker (the web app, in a
   * tab or installed); not by the desktop app, whose native notifications
   * already reach a closed window, nor by an explorer embedded in another
   * site, whose workers are that site's.
   */
  readonly webPush?: WebPushController;
}

/**
 * The account endpoints over the explorer's own client (`useFileApi(config)
 * .jsonFetch`): its credential, its language, its credentials mode — for a
 * host that hands the explorer a token rather than a session (the desktop app).
 * `base` is the server root (`connectionsBase(config)`).
 *
 * ⚠ The admin app does NOT use this: it passes its own axios client (the one
 * with its CSRF header and its 401 redirect), so a settings save there fails and
 * recovers exactly like every other request it makes.
 */
export function userSettingsApi(
  jsonFetch: <R>(url: string, init?: RequestInit) => Promise<R>,
  base: string,
): UserSettingsApi {
  const root = base.replace(/\/+$/, '');
  const json = (method: string, body?: unknown): RequestInit => ({
    method,
    headers: { 'Content-Type': 'application/json' },
    ...(body === undefined ? {} : { body: JSON.stringify(body) }),
  });
  return {
    updateProfile: (patch) => jsonFetch<SettingsUser>(`${root}/api/auth/profile`, json('PATCH', patch)),
    verifyEmail: () => jsonFetch<{ email_change: SettingsEmailChange }>(`${root}/api/auth/profile/email/verify`, json('POST', {})),
    cancelEmail: async () => {
      await jsonFetch(`${root}/api/auth/profile/email`, json('DELETE'));
    },
    checkAccount: (q) => jsonFetch<AccountCheckAnswer>(`${root}/api/auth/account/check`, json('POST', q)),
    changePassword: (current, next, signOutDevices, endAllAccess = false) =>
      jsonFetch<PasswordChanged>(
        `${root}/api/auth/password`,
        json('POST', {
          current_password: current,
          new_password: next,
          sign_out_devices: signOutDevices,
          ...(endAllAccess ? { end_all_access: true } : {}),
        }),
      ),
    enrollTotp: () => jsonFetch(`${root}/api/auth/totp/enroll`, json('POST')),
    verifyTotp: async (code) => {
      await jsonFetch(`${root}/api/auth/totp/verify`, json('POST', { code }));
    },
    disableTotp: async (password, code) => {
      await jsonFetch(`${root}/api/auth/totp/disable`, json('POST', { password, code }));
    },
    quota: () => jsonFetch<SettingsQuota>(`${root}/api/files/quota/me`),
    notificationSettings: () => jsonFetch<SettingsNotificationPrefs>(`${root}/api/notifications/settings`),
    updateNotificationSettings: (prefs) =>
      jsonFetch<SettingsNotificationPrefs>(`${root}/api/notifications/settings`, json('PATCH', prefs)),
    pluginActions: () => jsonFetch<PluginActionsResponse>(`${root}/api/files/plugins/actions`),
    vaultIdle: async () => (await jsonFetch<{ idle_minutes: number }>(`${root}/api/files/e2e/vault/prefs`)).idle_minutes,
    setVaultIdle: async (minutes) =>
      (await jsonFetch<{ idle_minutes: number }>(`${root}/api/files/e2e/vault/prefs`, json('PUT', { idle_minutes: minutes }))).idle_minutes,
    assistant: () => jsonFetch<AssistantMe>(`${root}/api/files/assistant`),
    setAssistantPrefs: (prefs) => jsonFetch<AssistantPrefs>(`${root}/api/files/assistant/prefs`, json('PUT', prefs)),
    clearAssistantHistory: async () => {
      await jsonFetch(`${root}/api/files/assistant/conversations`, json('DELETE'));
    },
    uploaders: () => jsonFetch<UploadersList>(`${root}/api/auth/uploaders`),
    createUploader: (req) => jsonFetch<UploaderMade>(`${root}/api/auth/uploaders`, json('POST', req)),
    updateUploader: (id, req) => jsonFetch<UploaderSaved>(`${root}/api/auth/uploaders/${id}`, json('PATCH', req)),
    rotateUploaderKey: (id) => jsonFetch<UploaderMade>(`${root}/api/auth/uploaders/${id}/key`, json('POST')),
    deleteUploader: async (id) => {
      await jsonFetch(`${root}/api/auth/uploaders/${id}`, json('DELETE'));
    },
    importsCall: importsCall(jsonFetch, `${root}/api/files/manager`),
    rulesCall: importsCall(jsonFetch, `${root}/api/files/manager`),
    devices: async () => connectedApps((await jsonFetch<{ tokens: ApiToken[] }>(`${root}/api/tokens`)).tokens),
    disconnectDevice: async (id) => {
      await jsonFetch(`${root}/api/tokens/${id}`, json('DELETE'));
    },
  };
}

/** The keys that are an app's sign-in on a computer or a phone, among a
 *  person's keys: the server says which door minted each. */
export function connectedApps(tokens: ApiToken[] | null | undefined): ApiToken[] {
  return (tokens ?? []).filter((k) => k.source === 'desktop');
}
