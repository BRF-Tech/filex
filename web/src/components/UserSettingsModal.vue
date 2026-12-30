<script setup lang="ts">
/**
 * The admin app's user settings — core's UserSettingsDialog, bound to THIS app.
 *
 * ⚠⚠ Not a second dialog. The dialog is `@brftech/filex-core`'s since
 * 2026-09-27 (it moved there so the desktop app opens the very same one inside
 * its window). This file hands it what only this app has — its `host`
 * (core lib/userSettingsHost):
 *
 *   · who is signed in and what the server can do: the auth and capabilities
 *     stores;
 *   · the account endpoints through this app's axios client (its CSRF header,
 *     its 401 redirect), and its toast;
 *   · the rows only this app has: the language (i18n), the start page (the
 *     router's front door), one click or two, the desktop-app downloads, the
 *     web app's own install on a phone or a tablet, and the browser's own
 *     notifications.
 *
 * Mounted from the admin panel's top nav, the explorer page's avatar and the
 * admin Notifications page, exactly as before.
 */
import { computed } from 'vue';
import { useI18n } from 'vue-i18n';
import {
  UserSettingsDialog,
  setThemeMode as setCoreThemeMode,
  connectedApps,
  type ApiToken,
  type AssistantMe,
  type AssistantPrefs,
  type DevicePairing,
  type DevicePairingStart,
  type PluginActionsResponse,
  type SettingsPane,
  type SettingsUser,
  type UploaderMade,
  type UploaderSaved,
  type UploadersList,
  type UserSettingsHost,
} from '@brftech/filex-core';

// ⚠ The `--fe-*` tokens the dialog is drawn with live in core's stylesheet,
// and the admin panel does not load it: only the views that embed the
// explorer do. Without this import the dialog opened from TopNav would resolve
// every token to nothing — a white box with unstyled text — while looking
// correct on Home. The sheet is namespaced (`.fe`, `.fx-*`, `filex-explorer`)
// apart from the `:root` custom properties, so pulling it in cannot restyle
// the panel around it.
import '@brftech/filex-core/style.css';

import { AuthApi } from '@/api/auth';
import { quotaApi } from '@/api/quota';
import { NotificationsApi } from '@/api/notifications';
import { api, extractError } from '@/api/client';
import type { User } from '@/api/types';
import { useAuthStore } from '@/stores/auth';
import { useCapabilitiesStore } from '@/stores/capabilities';
import { useNotificationsStore } from '@/stores/notifications';
import { useToastStore } from '@/stores/toast';
import { setStoredLocale } from '@/i18n';
import { getStoredTheme, setStoredTheme } from '@/lib/theme';
import { openTriggerPref, setOpenTriggerPref } from '@/lib/explorerConfig';
import { getStoredTimeZone, setStoredTimeZone } from '@/lib/timezone';
import { getStartPage, setStartPage, type StartPage } from '@/lib/startPage';
import { brandName } from '@/lib/brand';
// ⚠⚠ THE SAME LIST THE REMINDER SHOWS, not a second copy of it. The corner
// reminder (`InstallPrompt.vue`) can be closed for good, so the downloads need
// a home that is always there; the platform detection and the per-platform
// entries live in the composable and are RENDERED twice.
import { useAppInstall, useDesktopDownloads } from '@/composables/useInstallPrompt';
import {
  browserNotifyEnabled,
  browserNotifyPermission,
  isDesktopShell,
  requestBrowserNotifyPermission,
  setBrowserNotifyEnabled,
} from '@/lib/browserNotify';
// #191 - push notifications on this device: core's one flow, given this app's
// service worker and client (lib/webPush). Absent inside the desktop app.
import { webPushFor } from '@/lib/webPush';
import type { WebPushController } from '@brftech/filex-core';

const props = defineProps<{
  modelValue: boolean;
  /** The pane to open on (the admin Notifications page opens `notifications`). */
  initialSection?: SettingsPane;
}>();
const emit = defineEmits<{ (e: 'update:modelValue', v: boolean): void }>();

const { locale } = useI18n();
const auth = useAuthStore();
const caps = useCapabilitiesStore();
const notif = useNotificationsStore();
const toast = useToastStore();
const desktop = useDesktopDownloads();
// #190 - the web app's own install, for a phone or a tablet: the same saved
// browser event the reminder on the file list reads (useInstallPrompt), so
// the row here keeps working after that reminder is closed for good.
const appInstall = useAppInstall();

/** One flow per person signed in (the "on here" note is kept per person). */
let push: { userId: number | null; ctl: WebPushController | null } | null = null;
function pushControl(): WebPushController | undefined {
  const userId = auth.user?.id ?? null;
  if (!push || push.userId !== userId) push = { userId, ctl: webPushFor(userId) };
  return push.ctl ?? undefined;
}

const host: UserSettingsHost = {
  get locale() {
    return String(locale.value);
  },
  get user() {
    return auth.user;
  },
  get isAdmin() {
    return auth.isAdmin;
  },
  get demoReadOnly() {
    return caps.demoReadOnly;
  },
  get capabilities() {
    return caps.data;
  },
  api: {
    updateProfile: (patch) => AuthApi.updateProfile(patch as Partial<User> & { current_password?: string }),
    verifyEmail: () => AuthApi.verifyEmail(),
    cancelEmail: () => AuthApi.cancelEmail(),
    checkAccount: (q) => AuthApi.checkAccount(q),
    changePassword: (current, next, signOutDevices, endAllAccess) =>
      AuthApi.changePassword(current, next, signOutDevices, endAllAccess),
    enrollTotp: () => AuthApi.enrollTotp(),
    verifyTotp: (code) => AuthApi.verifyTotp(code),
    disableTotp: (password, code) => AuthApi.disableTotp(password, code),
    quota: () => quotaApi.me(),
    // Through the store, so the admin Notifications page reads the same
    // switches this dialog just wrote.
    notificationSettings: async () => {
      await notif.fetchSettings();
      return notif.settings;
    },
    updateNotificationSettings: async (prefs) => {
      await notif.updateSettings(prefs);
      return notif.settings;
    },
    // 0.50 - Default apps: which of the person's choices are still on.
    pluginActions: async () => (await api.get<PluginActionsResponse>('/files/plugins/actions')).data,
    // wiring:e2 vault - the person's idle time for a vault's write lock.
    vaultIdle: async () => (await api.get<{ idle_minutes: number }>('/files/e2e/vault/prefs')).data.idle_minutes,
    setVaultIdle: async (minutes) =>
      (await api.put<{ idle_minutes: number }>('/files/e2e/vault/prefs', { idle_minutes: minutes })).data.idle_minutes,
    // The AI assistant (task #269): the person's state, choice and history.
    assistant: async () => (await api.get<AssistantMe>('/files/assistant')).data,
    setAssistantPrefs: async (prefs) => (await api.put<AssistantPrefs>('/files/assistant/prefs', prefs)).data,
    clearAssistantHistory: async () => {
      await api.delete('/files/assistant/conversations');
    },
    // 0.60 - the person's uploaders (core UploadersPanel).
    uploaders: async () => (await api.get<UploadersList>('/auth/uploaders')).data,
    createUploader: async (req) => (await api.post<UploaderMade>('/auth/uploaders', req)).data,
    updateUploader: async (id, req) => (await api.patch<UploaderSaved>(`/auth/uploaders/${id}`, req)).data,
    rotateUploaderKey: async (id) => (await api.post<UploaderMade>(`/auth/uploaders/${id}/key`)).data,
    deleteUploader: async (id) => {
      await api.delete(`/auth/uploaders/${id}`);
    },
    // Import from another cloud (core ImportPanel).
    importsCall: async (method, path, body) => (await api.request({ method, url: `/files${path}`, data: body })).data,
    // Rules (core RulesPanel).
    rulesCall: async (method, path, body) => (await api.request({ method, url: `/files${path}`, data: body })).data,
    // The person's connected apps, and "Connect a phone" (core DevicesPanel):
    // this app holds the person's session, the one credential that may.
    devices: async () => connectedApps((await api.get<{ tokens: ApiToken[] }>('/tokens')).data.tokens),
    disconnectDevice: async (id) => {
      await api.delete(`/tokens/${id}`);
    },
    startDevice: async () => (await api.post<DevicePairingStart>('/auth/device/start')).data,
    deviceState: async (id) => (await api.get<DevicePairing>(`/auth/device/${id}`)).data,
    allowDevice: async (id, check) => (await api.post<DevicePairing>(`/auth/device/${id}/allow`, { check })).data,
    cancelDevice: async (id) => {
      await api.delete(`/auth/device/${id}`);
    },
  },
  setUser(u: SettingsUser) {
    auth.user = u as User;
  },
  toast(kind, message) {
    if (kind === 'success') toast.success(message);
    else if (kind === 'warn') toast.warn(message);
    else toast.error(message);
  },
  errorText: (err, fallback) => extractError(err, fallback),
  zone: { get: getStoredTimeZone, set: setStoredTimeZone },
  mode: {
    get: getStoredTheme,
    set(v) {
      setStoredTheme(v);
      // ⚠ And core's own pin. The explorer ranks an explicit `filex.thememode`
      // ABOVE the mode its host passes in `config.theme` (lib/themes: 'host' is
      // only the default). Anyone who ever used the explorer's old mode strip
      // has that pin set — so without this line the switch would move the
      // admin chrome and leave the file listing on the old mode.
      setCoreThemeMode(v);
    },
  },
  // #219 - the name the installed web app wears (lib/brand: /api/branding, the
  // same answer the server writes into the manifest), for the install and
  // push rows. A ref underneath, so the rows repaint when it lands; the
  // router asks for it on every navigation (lib/documentTitle).
  get brandName() {
    return brandName();
  },
  language: {
    // i18n settle decides and applies — including a pack's language.
    pick: (code) => setStoredLocale(code),
  },
  startPage: {
    // "Admin panel" is not offered to a non-admin AT ALL: a disabled row would
    // advertise a door, an enabled one would hand out a choice the router has
    // to refuse on every launch.
    get options() {
      return auth.isAdmin ? ['home', 'files', 'admin'] : ['home', 'files'];
    },
    get: () => getStartPage(),
    set: (page) => setStartPage(page as StartPage),
  },
  openTrigger: { get: openTriggerPref, set: setOpenTriggerPref },
  desktopApp: {
    // Null on a phone and inside the Electron shell itself — the dialog then
    // draws no downloads group at all.
    get platform() {
      return desktop.platform;
    },
    get platformLabel() {
      return desktop.platformLabel.value;
    },
    get downloads() {
      return desktop.downloads.value;
    },
    releasesUrl: desktop.releasesUrl,
  },
  installApp: {
    // Null on a PC (the desktop app above is its answer), inside the desktop
    // shell and in the installed app itself - the dialog then draws no row.
    get state() {
      return appInstall.state.value;
    },
    install: () => appInstall.promptInstall(),
  },
  browserNotifications: {
    get desktopShell() {
      return isDesktopShell();
    },
    permission: () => browserNotifyPermission(),
    enabled: () => browserNotifyEnabled(auth.user?.id),
    setEnabled: (on) => setBrowserNotifyEnabled(on, auth.user?.id),
    ask: () => requestBrowserNotifyPermission(auth.user?.id),
  },
  get webPush() {
    return pushControl();
  },
};

const open = computed({
  get: () => props.modelValue,
  set: (v: boolean) => emit('update:modelValue', v),
});
</script>

<template>
  <!-- ⚠ To <body>. The dialog is core's Modal — a fixed layer in the page, no
       longer the browser's top layer — and TopNav mounts it inside its
       sticky header, whose backdrop-filter makes that header the containing
       block of anything fixed in it: left in place, the dialog would be laid
       out inside a 56px bar. -->
  <Teleport to="body">
    <UserSettingsDialog v-model="open" :host="host" :initial-section="initialSection" />
  </Teleport>
</template>
