<script setup lang="ts">
/**
 * User settings — one dialog for the things that belong to the PERSON, opened
 * from the account menu on every front door: the admin panel's top nav, the
 * web explorer's avatar, and (since 2026-09-27) the desktop app's avatar.
 *
 * Why it exists at all: a user's own settings were scattered across pages of
 * the admin panel, and the whole panel is admin-only (`router/index.ts` →
 * `meta: { requiresAdmin: true }`). The notification switches were the sharp
 * edge — `GET/PATCH /api/notifications/settings` is a per-USER endpoint open
 * to every account, and its only screen sat behind the admin gate, so the
 * people who receive notifications were the exact people who could not turn
 * them off.
 *
 * ⚠⚠ ONE dialog. It lived in web/src/components/UserSettingsModal.vue until
 * 2026-09-27, when it moved into this package so the desktop app could open it
 * inside its own window instead of in a browser (owner: *"Kullanıcı ayarları
 * uygulamanın İÇİNDE açılsın"*). Everything it cannot know by itself comes in
 * through `host` (lib/userSettingsHost.ts): who is signed in, the account's
 * endpoints, how to say "saved" — and the rows only some surfaces have, which a
 * host leaves out to leave the row out. The admin app's file is now a thin
 * binding to its stores, its axios client and vue-i18n; the explorer builds a
 * host from its own credential when its host asks (`config.account.settings`).
 *
 * ⚠⚠ EVERY CONTROL HERE HAS A READER. A switch that saves, reads back and
 * changes nothing is worse than a missing one: it answers a question the
 * product never asks again. Each field below names the endpoint or the store
 * that reads it.
 *
 * zaman:z1 — the time zone used to be listed BELOW as a control we refused to
 * draw, because `users.timezone` was written by the profile endpoint and read
 * by nothing at all: every date in the product came out in the browser's own
 * zone. It has a reader now — `lib/timezone`, which `useLocale.formatDate`
 * (the explorer) and the admin app's `lib/format.ts` both format against — so
 * the control is here, and it is the whole point of the feature rather than a
 * decoration: an instant is stored once and every person reads it on their own
 * clock.
 *
 * What the reference shell has and we do NOT draw, and why:
 *
 *   • Default upload folder, auto-open preview, upload conflict behaviour,
 *     job title — no column, no endpoint, no reader anywhere.
 *   • Active sessions — there is no session list endpoint. `/api/auth/*`
 *     offers me / profile / password / totp and nothing else; sessions are
 *     cookies the server does not enumerate.
 *
 * The AI assistant's pane (task #269) is real since 0.57: the assistant's
 * state as the server says it (on, off, not set up by the administrator, not
 * in the person's role), who reads what they write, how long a conversation
 * is kept, their one choice (approve every change) and the button that
 * deletes their history.
 */

import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import type { AssistantMe } from '../lib/assistant';
import { Bell, CloudDownload, ShieldCheck, SlidersHorizontal, Smartphone, Sparkles, UploadCloud, User as UserIcon, Workflow, X } from 'lucide-vue-next';
import ChoiceButtons, { type ChoiceOption } from './ChoiceButtons.vue';
import ChoiceSelect, { type SelectOption } from './ChoiceSelect.vue';
import { ONLYOFFICE_VIEWER, openHandlersFor, type OpenHandler } from '../lib/appViewer';
import { onlyOfficeUsable } from '../lib/serviceGate';
import { onAppsNews } from '../lib/appsNews';
import { clearOpenWithChoices, followOpenWithChoices, openWithChoices, setOpenWithChoice } from '../lib/openWith';
import { labelOf as pluginLabelOf } from '../lib/pluginLabel';
import type { OpenRule, PluginViewRow } from '../types/Plugins';

import Modal from '../modals/Modal.vue';
import ProductVersion from './ProductVersion.vue';
import ThemePalette from './ThemePalette.vue';
import TimeZonePicker from './TimeZonePicker.vue';
import ShortcutSettings from './ShortcutSettings.vue';
import DevicesPanel from './DevicesPanel.vue';
import UploadersPanel from './UploadersPanel.vue';
import ImportPanel from './ImportPanel.vue';
import { importsClient } from '../lib/imports';
import RulesPanel from './RulesPanel.vue';
import { rulesClient } from '../lib/rules';
import { formatInstant, localeTag, useLocale } from '../composables/useLocale';
import { useSystemDark } from '../composables/useSystemDark';
import { DEFAULT_BRAND_NAME } from '../composables/usePublicBranding';
import { accountChecker, refusalFor, refusalOf, type AccountCheckResult } from '../lib/accountRules';
import { foreignText } from '../lib/direction';
import { availableLocales } from '../lib/uiLocales';
import { gateOnService } from '../lib/serviceGate';
// tablo:t3 — the DEFAULT FOLDER VIEW: what a folder the person has never
// changed opens as. ⚠ It replaced the "remember each folder's view" switch,
// which was off by default — and off, every change in any folder became the
// view of every folder (owner, 2026-09-21: "tüm klasörlerde görünüm
// değişikliği geçerli oluyor"). A change now always belongs to its folder, and
// this is where the person says what an untouched one opens as. The state
// lives in the server-side document core keeps, so it follows the person
// between browsers and machines; an unset field follows the operator's
// instance default, and filex's own after that.
import {
  forgetAllFolders,
  instanceFolderDefault,
  personFolderDefault,
  rememberedCount,
  setPersonFolderDefault,
  type ViewMode,
} from '../lib/viewPrefs';
// gorunum — the palette grid is this package's component. Not a copy: see
// ThemePalette.vue's header for why it had to be split out of the explorer's
// own gallery modal (a modal cannot be a settings pane).
import { useThemeState, setTheme as setCorePalette } from '../lib/themes';
// zaman:z3 — the zone picker is this package's component; the embed's own
// "⋯ → Time zone" dialog mounts the very same one.
import { deviceTimeZone, resolvedTimeZone } from '../lib/timezone';
import { personInitial, personName } from '../lib/personName';
import { getDensity, setDensity, type Density } from '../lib/density';
import { remoteImagesOn, setRemoteImages } from '../lib/remoteImages';
import { recentHidden, recentSettable, setRecentHidden } from '../lib/recentShown';
import { currentPrefs, savePref } from '../lib/prefs';
import { SPRING_SETTINGS, springSettingOf, type SpringSetting } from '../composables/useSpringLoad';
import { downscaleImageToDataURL } from '../lib/imageDownscale';
import type { PasswordChanged } from '../types/Devices';
import { DIGEST_EVENT, WEBHOOK_EVENTS, userEventKey } from '../lib/webhookEvents';
import type {
  BrowserNotifyPermission,
  SettingsNotificationPrefs,
  SettingsQuota,
  SettingsThemeMode,
  UserSettingsHost,
} from '../lib/userSettingsHost';
import type { SettingsPane } from '../lib/notificationTarget';
import type { WebPushDevice, WebPushState } from '../lib/webPush';

const props = defineProps<{
  modelValue: boolean;
  /** Everything this dialog cannot know by itself (lib/userSettingsHost). */
  host: UserSettingsHost;
  /** The pane to open on (the admin Notifications page opens `notifications`). */
  initialSection?: SettingsPane;
}>();
const emit = defineEmits<{ (e: 'update:modelValue', v: boolean): void }>();

const currentLocale = computed(() => props.host.locale);
const { t, formatSize } = useLocale(() => props.host.locale);
/** What the installed web app is called: the installation's name, "filex" where
 *  nobody set one (#219). The install row and the push rows say it. */
const appName = computed(() => props.host.brandName?.trim() || DEFAULT_BRAND_NAME);

type Section = SettingsPane;

const section = ref<Section>(props.initialSection ?? 'profile');
/**
 * The AI assistant's row is always there: its pane says the state as the
 * server gives it (on, off, not set up by the administrator, not in the
 * person's role), so an installation where it is off still tells the person
 * why there is no button - and a server that says nothing about it reads as
 * off.
 */
const sections = computed<{ key: Section; icon: typeof UserIcon }[]>(() => [
  { key: 'profile', icon: UserIcon },
  { key: 'preferences', icon: SlidersHorizontal },
  { key: 'notifications', icon: Bell },
  { key: 'security', icon: ShieldCheck },
  // The apps signed in on the person's computers and phones, and "Connect a
  // phone" (DevicesPanel).
  ...(props.host.api.devices ? [{ key: 'devices' as Section, icon: Smartphone }] : []),
  // 0.60 - the person's uploaders (UploadersPanel): drawn where the host
  // gives their endpoints, which every front door does.
  ...(props.host.api.uploaders ? [{ key: 'uploaders' as Section, icon: UploadCloud }] : []),
  // Import from another cloud (ImportPanel), while the server offers it.
  ...(props.host.api.importsCall && props.host.capabilities?.imports ? [{ key: 'import' as Section, icon: CloudDownload }] : []),
  // What happens to files by itself (RulesPanel).
  ...(props.host.api.rulesCall && props.host.capabilities?.rules ? [{ key: 'rules' as Section, icon: Workflow }] : []),
  { key: 'ai', icon: Sparkles },
]);
const importsApi = props.host.api.importsCall ? importsClient(props.host.api.importsCall) : null;
const rulesApi = props.host.api.rulesCall ? rulesClient(props.host.api.rulesCall) : null;

/* ── the AI assistant (task #269) ───────────────────────────────────── */
const assistantMe = ref<AssistantMe | null>(null);
const assistantBusy = ref(false);
const assistantConfirmClear = ref(false);
/** The pane's one sentence about the state - "not in your role" when the
 *  assistant is on and the person may not use it. */
const assistantStateKey = computed(() => {
  const st = assistantMe.value?.state ?? props.host.capabilities?.assistant?.state ?? 'off';
  const permitted = assistantMe.value?.permitted ?? props.host.capabilities?.assistant?.permitted ?? false;
  if (st === 'on' && !permitted) return 'userSettings.ai.state.not_permitted';
  return `userSettings.ai.state.${st}`;
});
const assistantProvider = computed(() => {
  const m = assistantMe.value;
  if (!m?.provider || !m.model) return '';
  const names: Record<string, string> = { anthropic: 'Anthropic', openai: 'OpenAI', ollama: 'Ollama' };
  return `${names[m.provider] ?? m.provider} · ${m.model}`;
});
function loadAssistant() {
  const api = props.host.api;
  if (!api.assistant || !props.host.capabilities?.assistant) return;
  api
    .assistant()
    .then((m) => (assistantMe.value = m))
    .catch(() => (assistantMe.value = null));
}
async function setConfirmAll(on: boolean) {
  const api = props.host.api;
  if (!api.setAssistantPrefs || !assistantMe.value) return;
  assistantBusy.value = true;
  try {
    const prefs = await api.setAssistantPrefs({ confirm_all: on });
    assistantMe.value = { ...assistantMe.value, prefs };
  } catch (e) {
    props.host.toast('error', props.host.errorText(e, t('userSettings.ai.saveFailed')));
  } finally {
    assistantBusy.value = false;
  }
}
async function clearAssistantHistory() {
  const api = props.host.api;
  if (!api.clearAssistantHistory) return;
  if (!assistantConfirmClear.value) {
    assistantConfirmClear.value = true;
    return;
  }
  assistantBusy.value = true;
  try {
    await api.clearAssistantHistory();
    props.host.toast('success', t('userSettings.ai.cleared'));
  } catch (e) {
    props.host.toast('error', props.host.errorText(e, t('userSettings.ai.saveFailed')));
  } finally {
    assistantBusy.value = false;
    assistantConfirmClear.value = false;
  }
}

/** The heading that names the dialog (Modal `labelledby`). */
const headingId = `fx-us-title-${Math.random().toString(36).slice(2, 9)}`;

/* ── Default apps (0.50, lib/openWith) ─────────────────────────────────
 * A part of Preferences, not a rail entry of its own (the maintainer, 2026-10-01: the
 * rail stays at five). The kinds this person chose an app for, with "Open
 * with → Choose an app… → Always use this app" - one record for the whole
 * account, the same on every surface. Each choice is judged against what the
 * administrator left on for the kind (the server's own list and rules,
 * lib/appViewer): one switched off since, or whose app was removed, is kept
 * and NOT used, and the row says so and what the kind opens with instead. */
const appViews = ref<PluginViewRow[]>([]);
const appRules = ref<Record<string, OpenRule>>({});
const appsKnown = ref(false);
const appsLoading = ref(false);

async function loadAppHandlers(): Promise<void> {
  const fetchIt = props.host.api.pluginActions;
  if (!fetchIt || appsLoading.value) return;
  appsLoading.value = true;
  try {
    const ans = await fetchIt();
    appViews.value = ans.views ?? [];
    appRules.value = ans.open_rules ?? {};
    appsKnown.value = true;
  } catch {
    // Apps are off, or the list is out of reach: the rows still show what
    // the person chose, without judging it.
    appsKnown.value = false;
  } finally {
    appsLoading.value = false;
  }
}

watch(
  () => [props.modelValue, section.value] as const,
  ([open, s]) => {
    if (open && s === 'preferences') void loadAppHandlers();
  },
  { immediate: true },
);
const stopFollowingChoices = followOpenWithChoices();
onBeforeUnmount(stopFollowingChoices);
// The apps changed while the section is on screen.
onBeforeUnmount(
  onAppsNews(() => {
    if (props.modelValue && section.value === 'preferences') void loadAppHandlers();
  }),
);

/** A handler as the person reads it. */
function handlerName(h: OpenHandler | null, id: string): string {
  if (id === 'builtin') return t('openWith.builtin');
  if (id === ONLYOFFICE_VIEWER) return t('openWith.onlyoffice');
  if (h?.view) return pluginLabelOf(h.view.label, props.host.locale) || h.view.plugin;
  // Gone (the app was removed): its name from the id.
  return id.replace(/^app:/, '').split('/')[0] || id;
}

interface AppChoiceRow {
  ext: string;
  id: string;
  name: string;
  /** The choice is among the handlers that are on. */
  available: boolean;
  /** What the kind opens with instead, when it is not. */
  instead: string;
  options: ChoiceOption[];
}

const appChoiceRows = computed<AppChoiceRow[]>(() =>
  Object.entries(openWithChoices())
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([ext, id]) => {
      const node = { type: 'file', basename: `file.${ext}`, extension: ext, mime_type: '' };
      const { on, off } = openHandlersFor(appViews.value, node, appRules.value, {
        onlyOffice: onlyOfficeUsable(props.host.capabilities),
      });
      const all = [...on, ...off];
      const mine = all.find((h) => h.id === id) ?? null;
      const available = !appsKnown.value || on.some((h) => h.id === id);
      return {
        ext,
        id,
        name: handlerName(mine, id),
        available,
        instead: on[0] ? handlerName(on[0], on[0].id) : t('openWith.builtin'),
        options: on.map((h) => ({ value: h.id, label: handlerName(h, h.id) })),
      };
    }),
);

function changeAppChoice(ext: string, v: string | string[]): void {
  if (typeof v === 'string' && v) setOpenWithChoice(ext, v);
}

function close() {
  emit('update:modelValue', false);
}

/* ── profile ─────────────────────────────────────────────────────────────
 * Reader: PATCH /api/auth/profile (backend auth_self.go → profileReq), whose
 * response replaces the host's person; GET /api/auth/me reads the same row
 * back on every cold load.
 *
 * ⚠ This pane sends the four identity fields and nothing else. The other two
 * the endpoint accepts, `locale` and `timezone`, are written from Preferences
 * — by the control that changes them, the moment it is used, because both take
 * effect on screen immediately and a person who has watched the UI switch
 * language does not then go looking for a Save button. */

const email = ref('');
const username = ref('');
const displayName = ref('');
const avatarUrl = ref('');
const avatarError = ref('');
const avatarInput = ref<HTMLInputElement | null>(null);
const savingProfile = ref(false);

/*
 * ⚠⚠ The e-mail and the username are checked WHILE they are typed - by the
 * SERVER (POST /api/auth/account/check, lib/accountRules `accountChecker`),
 * which says what it would refuse in the reader's language, the save's own
 * rules and words (0.54 audit B15/A12: this dialog used to judge with a
 * mirror of the rules and its own copy of the sentences). A refusal the save
 * still makes lands under the box it is about too. Before (release-candidate
 * sweep, 2026-09-21): "bu-bir-eposta-degil" saved with "Profil kaydedildi",
 * another account's address answered "saved" and changed nothing, and
 * "Ayşe Yılmaz!" as a username came back as raw English in a toast.
 */
/** The account's password, asked for beside another address. */
const emailPassword = ref('');
const serverRefusal = ref<{ field: string; message: string } | null>(null);
// The answer is kept with what it was asked about: a box typed since says
// nothing until its own answer comes (lib/accountRules `refusalFor`, #311).
const checked = ref<AccountCheckResult | null>(null);
const checkAccount = accountChecker((q) => props.host.api.checkAccount?.(q) ?? Promise.resolve({}));
watch(
  () => emailPassword.value,
  () => {
    if (serverRefusal.value?.field === 'current_password') serverRefusal.value = null;
  },
);
watch([email, username], ([e, u]) => {
  serverRefusal.value = null;
  const asked = { email: e, username: u };
  void checkAccount(asked).then((answer) => {
    if (answer) checked.value = { asked, answer };
  });
});
/** The server's sentence, isolated for the reader's direction. */
const said = (text: string | undefined): string => (text ? foreignText(currentLocale.value, text) : '');
const emailError = computed(() => {
  if (serverRefusal.value?.field === 'email') return said(serverRefusal.value.message);
  return said(refusalFor(checked.value, 'email', email.value));
});
const usernameError = computed(() => {
  if (serverRefusal.value?.field === 'username') return said(serverRefusal.value.message);
  return said(refusalFor(checked.value, 'username', username.value));
});
const profileInvalid = computed(() => !!emailError.value || !!usernameError.value);

// Mirrors the server's cap (handlers.avatarMaxBytes) so a picture is resized
// to fit rather than 400-ing after the fact.
const AVATAR_MAX_BYTES = 48 * 1024;
const AVATAR_MAX_PX = 160;

const avatarInitial = computed(
  () =>
    personInitial(
      { display_name: displayName.value, username: username.value, email: email.value },
      localeTag(currentLocale.value),
    ) || '?',
);

function hydrateProfile() {
  const u = props.host.user;
  if (!u) return;
  email.value = u.email ?? '';
  username.value = u.username ?? '';
  displayName.value = u.display_name ?? '';
  avatarUrl.value = u.avatar_url ?? '';
  emailPassword.value = '';
  emailPasswordWanted.value = false;
}

async function onAvatarFile(e: Event) {
  const file = (e.target as HTMLInputElement).files?.[0];
  if (!file) return;
  avatarError.value = '';
  if (!file.type.startsWith('image/')) {
    avatarError.value = t('profile.avatar.notImage');
    return;
  }
  try {
    avatarUrl.value = await downscaleImageToDataURL(file, {
      maxPx: AVATAR_MAX_PX,
      maxBytes: AVATAR_MAX_BYTES,
    });
  } catch {
    avatarError.value = t('profile.avatar.failed');
  } finally {
    if (avatarInput.value) avatarInput.value.value = '';
  }
}

/*
 * Another address is only ASKED for here (backend email_changes.go): the
 * account keeps the one it has until the link mailed to the new one is opened
 * by somebody signed in to this account, or an administrator confirms it. The
 * account's password goes with the request, also with an administrator's, whose
 * change is written at once.
 */
const emailBusy = ref(false);
const emailPasswordError = computed(() =>
  serverRefusal.value?.field === 'current_password' ? said(serverRefusal.value.message) : '',
);
const emailChanged = computed(() => {
  const now = (props.host.user?.email ?? '').trim().toLowerCase();
  const typed = email.value.trim().toLowerCase();
  return typed !== '' && typed !== now;
});
/** The server asked although this side would not have. */
const emailPasswordWanted = ref(false);
const askEmailPassword = computed(() => emailChanged.value || emailPasswordWanted.value);
/** The address waiting to be confirmed: another one, or the account's own. */
const emailWaiting = computed(() => {
  const u = props.host.user;
  const c = u?.email_change;
  if (c?.email && c.email !== u?.email) {
    return { own: false, text: t(c.mailed ? 'profile.email.waitsForLink' : 'profile.email.waitsForAdmin', { email: c.email }) };
  }
  if (u?.email_unconfirmed && u.email) {
    return { own: true, text: t(c?.mailed ? 'profile.email.ownLinkSent' : 'profile.email.ownUnconfirmed', { email: u.email }) };
  }
  return null;
});
/** The server mails and confirms only for a person signed in to it, not for
 *  the key of a paired app: there the way on is the browser. */
const confirmsInBrowser = computed(() => props.host.capabilities?.caller_session === false);
/** A link can be mailed: not to a change an administrator decides about. */
const canMailLink = computed(() => !!props.host.api.verifyEmail && (emailWaiting.value?.own || !!props.host.user?.email_change?.mailed));

/** The server's own sentence when it refused, else what the host makes of it. */
function sayFailure(e: unknown) {
  const refusal = refusalOf(e);
  props.host.toast('error', refusal ? said(refusal.message) : props.host.errorText(e, t('errors.generic')));
}

async function mailEmailLink() {
  const send = props.host.api.verifyEmail;
  const u = props.host.user;
  if (!send || !u || emailBusy.value) return;
  emailBusy.value = true;
  try {
    const { email_change } = await send();
    props.host.setUser({ ...u, email_change });
    props.host.toast('success', t('profile.email.linkSent', { email: email_change.email }));
  } catch (e: unknown) {
    sayFailure(e);
  } finally {
    emailBusy.value = false;
  }
}

async function cancelEmailChange() {
  const cancel = props.host.api.cancelEmail;
  const u = props.host.user;
  if (!cancel || !u || emailBusy.value) return;
  emailBusy.value = true;
  try {
    await cancel();
    props.host.setUser({ ...u, email_change: null });
    props.host.toast('success', t('profile.email.cancelled'));
  } catch (e: unknown) {
    sayFailure(e);
  } finally {
    emailBusy.value = false;
  }
}

async function saveProfile() {
  // Nothing goes to the server while a box says what is wrong with it.
  if (profileInvalid.value) return;
  savingProfile.value = true;
  try {
    const u = await props.host.api.updateProfile({
      email: email.value.trim(),
      username: username.value.trim().toLowerCase(),
      display_name: displayName.value.trim(),
      avatar_url: avatarUrl.value,
      ...(askEmailPassword.value && emailPassword.value ? { current_password: emailPassword.value } : {}),
    });
    const asked = emailChanged.value && !!u.email_change;
    // What the answer leaves out is over: some hosts merge it into what they hold.
    props.host.setUser({ email_change: null, email_unconfirmed: false, ...u });
    emailPassword.value = '';
    emailPasswordWanted.value = false;
    // The box goes back to the address the account has: the one asked for
    // stands below it until it is confirmed.
    email.value = u.email ?? '';
    props.host.toast(
      'success',
      asked && u.email_change
        ? t(u.email_change.mailed ? 'profile.email.askedLink' : 'profile.email.askedAdmin', { email: u.email_change.email })
        : t('profile.saved'),
    );
  } catch (e: unknown) {
    const refusal = refusalOf(e);
    // By the reason: the server names no field for it (email_changes.go).
    const field = refusal?.reason === 'password_required' ? 'current_password' : refusal?.field;
    if (field === 'current_password') emailPasswordWanted.value = true;
    // ⚠ A field without a box here is said aloud, never kept: a newer server
    // may refuse for one this version does not know.
    if (refusal && (field === 'email' || field === 'username' || field === 'current_password')) {
      serverRefusal.value = { field, message: refusal.message };
    } else {
      sayFailure(e);
    }
  } finally {
    savingProfile.value = false;
  }
}

/* ── preferences ─────────────────────────────────────────────────────────
 * Language  → the host (the admin app: localStorage `filex.locale`, read by
 *             i18n/applyStoredLocale on every boot) AND `users.locale` via
 *             PATCH /api/auth/profile, which the next device reads when it
 *             has not chosen for itself.
 * Time zone → the host's account tier (lib/timezone accountZoneControl) AND
 *             `users.timezone` via PATCH /api/auth/profile.
 * Mode      → the host's own store (the admin app: `filex.theme` + core's
 *             `filex.thememode` pin; the explorer: `filex.thememode`).
 * Palette   → localStorage `filex.palette`, read by lib/themes.
 * Density   → localStorage `filex.density`, read by the explorer's Toolbar.
 * Storage   → GET /api/files/quota/me, read-only. */

/*
 * ⚠⚠ The OFFERED languages (lib/uiLocales `availableLocales`), not a pair
 * written here. This used to be `[en, tr]`, so a language pack's language could
 * not be chosen, and once chosen elsewhere this dialog claimed the person was
 * reading English. Reactive: a pack installed while the dialog is open adds its
 * button.
 */
const localeOptions = computed<{ value: string; label: string }[]>(() =>
  availableLocales().map((o) => ({ value: o.code, label: o.label || o.code })),
);

async function pickLocale(v: string) {
  const lang = props.host.language;
  if (!lang) return;
  // The host decides and applies (the admin app's i18n settle) — including a
  // pack's language, whose strings it fetches.
  lang.pick(v);
  // Also on the account, so the next browser this person signs in from opens
  // in the language they chose here instead of the instance default.
  if (props.host.demoReadOnly) return;
  try {
    props.host.setUser(await props.host.api.updateProfile({ locale: v }));
  } catch {
    /* the device-local choice above already took effect; a failed account
       write is not worth a toast over a language the user can see changed */
  }
}

/* ── appearance: two axes, one pane ──────────────────────────────────────
 *
 * MODE is whether the light or the dark variant paints. PALETTE is which set
 * of colours that variant is made of. They are drawn as two clearly separate
 * rows under one heading because they compose — Night Blue has a light variant
 * and a dark one — and a reader who thinks the second control replaces the
 * first will "turn on dark mode" by clicking a palette and get the light
 * variant of a bluer theme. */

const theme = ref<SettingsThemeMode>('auto');
const themeOptions: { value: SettingsThemeMode; label: string }[] = [
  { value: 'light', label: 'nav.themeLight' },
  { value: 'auto', label: 'nav.themeAuto' },
  { value: 'dark', label: 'nav.themeDark' },
];

const openTriggerOptions: { value: 'single' | 'double'; label: string }[] = [
  { value: 'double', label: 'userSettings.prefs.openTriggerDouble' },
  { value: 'single', label: 'userSettings.prefs.openTriggerSingle' },
];

// System-dark, watched — so the palette previews repaint when the OS flips
// while the dialog is open on 'auto'. composables/useSystemDark, the one
// listener every core surface shares (#74).
const systemDark = useSystemDark();

/** Which variant the previews should paint. */
const resolvedDark = computed(() =>
  theme.value === 'auto' ? systemDark.value : theme.value === 'dark',
);

function pickTheme(v: SettingsThemeMode) {
  theme.value = v;
  props.host.mode.set(v);
}

/* Palette — this package owns the list, the selection and the persistence
 * (lib/themes.ts). This reads its reactive handle; it does not keep a copy. */
const { themeId: paletteId } = useThemeState();

function pickPalette(id: string) {
  setCorePalette(id);
}

/* ── time zone ───────────────────────────────────────────────────────────
 *
 * The owner's requirement, verbatim (translated from Turkish): "the time zone
 * is a very important thing. I uploaded a video at 03:00; the person on GMT+0
 * will see that video's upload time in their OWN time zone."
 *
 * So the stored instant never moves and the READER picks the clock. The select
 * writes both halves in one handler: the host's local tier (so the very first
 * paint after a reload is already right, before /api/auth/me lands) and
 * `users.timezone` on the account (so the next device agrees). */

const timeZone = ref<string>('');
const savingTz = ref(false);

const deviceZone = computed(() => deviceTimeZone());

/* Stable per-instance id, so the field's own `<label for>` names the
 * combobox (two settings dialogs can be mounted on one page). */
const tzInputId = `fx-us-tz-${Math.random().toString(36).slice(2, 9)}`;

/* ⚠ The picker's first row is "use this device's zone": what an EMPTY account
 * zone resolves to for this person. */
const tzFallback = { zone: undefined, tier: 'device' } as const;

/** The zone every date on this page is drawn in right now — from the ONE
 *  resolver, not from this dialog's copy of the account's value. */
const tzInForce = computed(() => resolvedTimeZone().zone ?? deviceZone.value);

/** "Right now it is 03:14 there" — the one readout that makes a zone name
 *  concrete, and the fastest way for a person to tell they picked wrong. */
const tzNow = ref('');
let tzTimer: ReturnType<typeof setInterval> | undefined;

function refreshTzNow() {
  // Through the formatter that reads the RESOLVED zone — the readout says
  // what the page is actually drawn in.
  tzNow.value = formatInstant(new Date(), currentLocale.value, {
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  });
}

async function pickTimeZone(v: string) {
  timeZone.value = v;
  // Local first: the dates on screen repaint on this line, and they must do so
  // whether or not the network is there.
  props.host.zone.set(v);
  refreshTzNow();
  if (props.host.demoReadOnly) return;
  savingTz.value = true;
  try {
    props.host.setUser(await props.host.api.updateProfile({ timezone: v }));
  } catch (e: unknown) {
    // ⚠ Surfaced, unlike the language above. A language you can SEE is wrong;
    // a zone that failed to reach the account looks perfect on this device and
    // is simply absent on the next one.
    props.host.toast('error', props.host.errorText(e, t('errors.generic')));
  } finally {
    savingTz.value = false;
  }
}

const density = ref<Density>('comfortable');

/* ── the default folder view ─────────────────────────────────────────── */

type FvSort = 'name' | 'type' | 'modified' | 'size';
const FV_VIEWS: ViewMode[] = ['list', 'grid', 'gallery'];
const FV_SORTS: FvSort[] = ['name', 'type', 'modified', 'size'];

/* Read straight from the reactive state — the dialog holds no copy, so it
   cannot show a default the explorer is not using. */
const fvPerson = computed(() => personFolderDefault());
const fvInstance = computed(() => instanceFolderDefault());
const fvFoldersKept = computed(() => rememberedCount());

/** What "follow the server" resolves to right now, so the choice that says
 *  "inherit" also says WHAT it inherits — a default nobody can read is a
 *  default nobody can predict. */
const fvInheritView = computed<ViewMode>(() => fvInstance.value.v ?? 'list');
const fvInheritSort = computed(() => {
  const k: FvSort = fvInstance.value.k ?? 'name';
  const d = fvInstance.value.d ?? (k === 'modified' ? 'desc' : 'asc');
  return `${t(`userSettings.prefs.fvSort_${k}`)} ${d === 'asc' ? '↑' : '↓'}`;
});

function pickFolderView(v: ViewMode | '') {
  setPersonFolderDefault({ v: v || undefined });
}
function pickFolderSort(k: FvSort | '') {
  /* A new key arrives in its own natural direction (dates newest first), the
     same rule a column header follows. */
  setPersonFolderDefault({ k: k || undefined, d: k ? (k === 'modified' ? 'desc' : 'asc') : undefined });
}
function pickFolderDir(d: 'asc' | 'desc') {
  if (!fvPerson.value.k) return;
  setPersonFolderDefault({ d });
}
function resetDefaultColumns() {
  setPersonFolderDefault({ c: undefined });
}

function pickDensity(compact: boolean) {
  density.value = compact ? 'compact' : 'comfortable';
  setDensity(density.value);
}

/* 0.57 - pictures from other servers in a file's preview (lib/remoteImages).
 * Off by default: each one waits behind a placeholder and asks first, because
 * loading it tells that server the file was opened. Kept on the account. */
const remoteImages = ref(false);
function pickRemoteImages(on: boolean) {
  remoteImages.value = on;
  setRemoteImages(on);
}

/* "Show recent files" (lib/recentShown, GitHub #227): one answer for the account, so
 * the row is drawn only where there is an account to keep it on. */
const recentRow = ref(false);
const recentShown = computed(() => !recentHidden());
async function toggleRecent() {
  if (!(await setRecentHidden(recentShown.value))) props.host.toast('error', t('userSettings.prefs.showRecentFailed'));
}

/* 0.67 (task #230) - folders that open while a drag rests on them
 * (composables/useSpringLoad): how long the rest is, or off. Kept on the
 * account with the other preferences; `normal` is stored as nothing. */
const springLoad = ref<SpringSetting>('normal');
function pickSpringLoad(v: SpringSetting) {
  springLoad.value = v;
  savePref('springLoad', v === 'normal' ? '' : v);
}

// How a mouse opens a file: 'double' (single click selects, double opens) or
// 'single' (first click opens). Touch always taps-to-open regardless. The HOST
// owns where that lives — absent (the desktop app, whose own Settings carries
// the same switch), and the row is not drawn.
const openTrigger = ref<'single' | 'double'>('double');
function pickOpenTrigger(value: 'single' | 'double') {
  openTrigger.value = value;
  props.host.openTrigger?.set(value);
}

/* wiring:e2 vault - how long a vault this person writes to stays theirs
 * while they do nothing (1-10 minutes, kept on the server for the person;
 * docs/E2E-VAULT-FORMAT.md → "The idle lock"). Drawn only where the server
 * has vaults and the host can reach the setting. Fifteen minutes after it
 * the vault locks itself; that clock is fixed and not offered here. */
const vaultIdle = ref<number | null>(null);
const vaultIdleBusy = ref(false);
const vaultIdleShown = computed(
  () => props.host.capabilities?.e2e_vault === true && !!props.host.api.vaultIdle && !!props.host.api.setVaultIdle,
);
const vaultIdleOptions = computed<SelectOption[]>(() =>
  Array.from({ length: 10 }, (_, i) => ({ value: i + 1, label: t('userSettings.vault.minutes', { n: i + 1 }) })),
);
function loadVaultIdle(): void {
  const get = props.host.api.vaultIdle;
  if (!vaultIdleShown.value || !get) return;
  get()
    .then((m) => (vaultIdle.value = m))
    .catch(() => (vaultIdle.value = null));
}
async function pickVaultIdle(minutes: number): Promise<void> {
  const set = props.host.api.setVaultIdle;
  if (!set || vaultIdleBusy.value || !Number.isInteger(minutes) || minutes < 1 || minutes > 10) return;
  const was = vaultIdle.value;
  vaultIdle.value = minutes;
  vaultIdleBusy.value = true;
  try {
    vaultIdle.value = await set(minutes);
    props.host.toast('success', t('userSettings.vault.saved'));
  } catch (err) {
    vaultIdle.value = was;
    props.host.toast('error', props.host.errorText(err, t('userSettings.vault.failed')));
  } finally {
    vaultIdleBusy.value = false;
  }
}

const quota = ref<SettingsQuota | null>(null);

const quotaLine = computed(() => {
  const q = quota.value;
  if (!q) return '';
  const used = formatSize(q.used_bytes);
  if (q.unlimited || !q.quota_bytes) {
    return t('quota.unlimitedTooltip', { used });
  }
  return t('quota.tooltip', {
    used,
    limit: formatSize(q.quota_bytes),
    percent: `${Math.round(q.percent_used)}%`,
  });
});

/* ── start page ──────────────────────────────────────────────────────────
 * Reader: the admin app's router — the `/` front door and the already-signed-in
 * /login bounce both ask its lib/startPage which route to open. Owner's
 * decision, 2026-09-12: selectable rather than one landing forced on everyone.
 * A surface with no front door (the desktop app) passes no `startPage`. */

const startPage = ref<string | null>(null);

function pickStartPage(v: string) {
  startPage.value = v;
  props.host.startPage?.set(v);
}

/* ── notifications ───────────────────────────────────────────────────────
 * In-app + per-event mutes → GET/PATCH /api/notifications/settings, a
 * per-user endpoint every account may call (routes.go, outside the admin
 * block). The mutes gate the READ: notify/service.go bellPrefs feeds them to
 * ListNotifications and UnreadNotificationCount.
 * Browser notifications → the host (the admin app's lib/browserNotify, the
 * same module the bell's watcher calls before it raises a toast). */

const permission = ref<BrowserNotifyPermission>('unsupported');
const browserOn = ref(true);
/** The operating system's own notifications on this device (the desktop
 *  app's, `host.deviceNotifications`), task #258. */
const deviceNotifyOn = ref(true);
/** The Notifications pane's "This device" part has a row to show. */
const deviceNotifyRows = computed(
  () => !!(props.host.browserNotifications || props.host.webPush || props.host.deviceNotifications),
);
/** The keyboard shortcuts' editor is open over this dialog. */
const shortcutsOpen = ref(false);
const savingNotif = ref(false);
const notifPrefs = ref<SettingsNotificationPrefs | null>(null);

const inAppOn = computed(() => notifPrefs.value?.in_app_enabled !== false);
const mutedEvents = computed<string[]>(() => notifPrefs.value?.muted_events ?? []);
// The events that can happen on this instance: the SERVER's answer
// (`capabilities.event_off`, #211 audit B16) - a switch for virus hits with
// scanning off, for the escrow key where there is none, or for encryption
// requests where the policy asks for no approval, is a promise the product
// cannot keep. ⚠ The same split as every "needs a service" entry
// (lib/serviceGate): whoever could switch it on (`fixable`, the server's
// verdict on THIS caller - the instance's administrator for a service, the
// tenant's own for the encryption policy) sees it greyed with the server's
// sentence (QA #39); everybody else is not offered it at all.
const offeredEvents = computed(() => {
  const offs = props.host.capabilities?.event_off ?? {};
  return WEBHOOK_EVENTS.map((ev) => {
    const off = offs[ev] ?? null;
    const gate = gateOnService(off === null, off?.fixable === true, off?.text ?? '');
    return { ev, off, gate };
  }).filter((row) => !row.gate.hidden);
});

async function patchSettings(inApp: boolean, muted: string[], urgent?: Record<string, boolean>) {
  savingNotif.value = true;
  try {
    // ⚠ PATCH replaces the WHOLE preference — sending one half clears the
    // other (docs/NOTIFICATIONS.md → Per-user settings). The urgent choices
    // are the exception: left out, they are kept, and they are sent only when
    // one of them changes (lib/userSettingsHost SettingsNotificationPrefs).
    const prefs = urgent
      ? { in_app_enabled: inApp, muted_events: muted, urgent_overrides: urgent }
      : { in_app_enabled: inApp, muted_events: muted };
    const next = await props.host.api.updateNotificationSettings(prefs);
    notifPrefs.value = next ?? { ...(notifPrefs.value ?? {}), ...prefs };
    props.host.toast('success', t('notifications.prefs.saved'));
  } catch (e: unknown) {
    props.host.toast('error', props.host.errorText(e, t('errors.generic')));
  } finally {
    savingNotif.value = false;
  }
}

/* ── the digest (backend notify/digest.go) ─────────────────────────────
 * A kind marked URGENT reaches the person at once; every other kind is held
 * for the window an administrator set and arrives in one summary, folder by
 * folder. The server says which kinds are urgent for this person (their own
 * choices over the administrator's defaults); a switch moved back to the
 * default drops the person's own choice, so a later change of the default
 * reaches them. No digest (an older server, or the digest off): no switches. */
const digest = computed(() => notifPrefs.value?.digest ?? null);
const urgentSet = computed(() => new Set(digest.value?.urgent_events ?? []));
const adminEvents = computed(() => digest.value?.admin_events ?? []);
const adminUrgent = computed(
  () => adminEvents.value.length > 0 && adminEvents.value.every((e) => urgentSet.value.has(e)),
);
/** Is any kind held for this person? Out of the box none is - every kind is
 *  urgent - and then the pane says how to hold one rather than how long a
 *  held one waits. */
const anyHeld = computed(() => {
  const d = digest.value;
  return !!d && d.events.some((e) => !urgentSet.value.has(e));
});

/** Does this kind get an urgent switch? Not the digest itself: it is what
 *  tells the held ones. */
function hasUrgentSwitch(event: string): boolean {
  return !!digest.value && event !== DIGEST_EVENT && digest.value.events.includes(event);
}

function setUrgent(events: string[], on: boolean) {
  const d = digest.value;
  if (!d) return;
  const defaults = new Set(d.default_urgent);
  const next: Record<string, boolean> = { ...(notifPrefs.value?.urgent_overrides ?? {}) };
  for (const ev of events) {
    if (defaults.has(ev) === on) delete next[ev];
    else next[ev] = on;
  }
  void patchSettings(inAppOn.value, mutedEvents.value, next);
}

function setInApp(v: boolean) {
  void patchSettings(v, mutedEvents.value);
}

/** A switch per event, ON meaning "tell me". Muting is the stored half. */
function setEventOn(event: string, on: boolean) {
  const next = new Set(mutedEvents.value);
  if (on) next.delete(event);
  else next.add(event);
  void patchSettings(inAppOn.value, [...next]);
}

function setBrowser(v: boolean) {
  browserOn.value = v;
  props.host.browserNotifications?.setEnabled(v);
}

async function setDeviceNotify(v: boolean) {
  const d = props.host.deviceNotifications;
  if (!d) return;
  deviceNotifyOn.value = v;
  try {
    await d.setEnabled(v);
  } catch {
    // The host could not store it: show what is in force.
    deviceNotifyOn.value = d.enabled();
  }
}

/** ⚠ From a click and from nowhere else — see the admin app's lib/browserNotify. */
async function askPermission() {
  const b = props.host.browserNotifications;
  if (!b) return;
  permission.value = await b.ask();
  if (permission.value === 'granted') setBrowser(true);
}

/* ── push notifications on this device (#191, lib/webPush) ─────────────
 * The host's row: the web app, which runs filex's own service worker. What a
 * push says and when is the server's (it reads the person's bell); this row
 * only turns THIS browser on or off, lists the person's devices and sends a
 * test. ⚠ `togglePush` is the click handler and calls `enable()` with nothing
 * awaited before it: iOS asks for the permission only from the tap itself. */
const pushState = ref<WebPushState | null>(null);
const pushBusy = ref(false);
const pushOn = computed(() => pushState.value?.on === true);
const pushDevices = computed<WebPushDevice[]>(() => pushState.value?.status?.devices ?? []);
/** The switch moves only where this browser can be turned on or off here. */
const pushCanSwitch = computed(() => {
  const st = pushState.value;
  if (!st || !st.supported || !st.status?.available) return false;
  return st.permission !== 'denied' || pushOn.value;
});
/** The chip beside the switch: why it cannot move, or that it is on. */
const pushChip = computed<{ text: string; tone: '' | 'ok' | 'bad' } | null>(() => {
  const st = pushState.value;
  if (!st) return null;
  if (!st.supported) return { text: t('notifications.prefs.pushUnsupported'), tone: '' };
  if (!st.status?.available) return { text: t('notifications.prefs.pushUnavailable'), tone: '' };
  if (st.on) return { text: t('notifications.prefs.pushOn'), tone: 'ok' };
  if (st.permission === 'denied') return { text: t('notifications.prefs.permDenied'), tone: 'bad' };
  return null;
});
/** The line under it: what to do about it, for the one who can. */
const pushWhy = computed(() => {
  const st = pushState.value;
  if (!st) return '';
  if (!st.supported) {
    return props.host.installApp?.state === 'ios' ? t('notifications.prefs.iosHomeScreen', { name: appName.value }) : '';
  }
  if (!st.status?.available) {
    if (!props.host.isAdmin) return '';
    if (st.status?.reason === 'no_secret_key') return t('notifications.prefs.pushNoSecretKey');
    if (st.status?.reason === 'key_unreadable') return t('notifications.prefs.pushKeyUnreadable');
    if (st.status?.reason === 'disabled') return t('notifications.prefs.pushDisabled');
    return '';
  }
  if (st.permission === 'denied' && !st.on) return t('notifications.prefs.permDeniedHint');
  return '';
});

async function loadPush() {
  const p = props.host.webPush;
  if (!p) return;
  try {
    pushState.value = await p.state();
  } catch {
    pushState.value = null;
  }
}

/** ⚠ From the click and from nowhere else (see the note above). */
async function togglePush() {
  const p = props.host.webPush;
  if (!p || pushBusy.value) return;
  const want = !pushOn.value;
  pushBusy.value = true;
  try {
    pushState.value = want ? await p.enable() : await p.disable();
    if (want && !pushState.value.on && pushState.value.permission === 'granted') {
      props.host.toast('error', t('notifications.prefs.pushFailed'));
    }
  } catch {
    props.host.toast('error', t('notifications.prefs.pushFailed'));
    await loadPush();
  } finally {
    pushBusy.value = false;
  }
}

async function testPush() {
  const p = props.host.webPush;
  if (!p || pushBusy.value) return;
  pushBusy.value = true;
  try {
    const res = await p.test();
    if (res.sent > 0) props.host.toast('success', t('notifications.prefs.pushTestSent', { count: res.sent }));
    else props.host.toast('warn', t('notifications.prefs.pushTestNone'));
  } catch (e: unknown) {
    props.host.toast('error', props.host.errorText(e, t('errors.generic')));
  } finally {
    pushBusy.value = false;
  }
}

async function removePushDevice(id: number) {
  const p = props.host.webPush;
  if (!p || pushBusy.value) return;
  pushBusy.value = true;
  try {
    pushState.value = await p.remove(id);
  } catch (e: unknown) {
    props.host.toast('error', props.host.errorText(e, t('errors.generic')));
  } finally {
    pushBusy.value = false;
  }
}

/** When a device subscribed, in the reader's language. */
function pushAdded(d: WebPushDevice): string {
  const at = new Date(d.created_at);
  if (Number.isNaN(at.getTime())) return '';
  return t('notifications.prefs.pushAdded', { date: formatInstant(at, currentLocale.value, { dateStyle: 'medium' }) });
}

/* ── installing the web app (task #190) ─────────────────────────────────
 * The host's row: a phone or a tablet in a browser (lib/userSettingsHost
 * `installApp`). The reminder on the file list says it once; this is where it
 * stays after that reminder is closed for good. */
const installingApp = ref(false);

/** The browser's own install dialog. ⚠ From the click and from nowhere else:
 *  a browser opens it only in answer to a gesture. */
async function installApp() {
  const a = props.host.installApp;
  if (!a || installingApp.value) return;
  installingApp.value = true;
  try {
    await a.install();
  } finally {
    installingApp.value = false;
  }
}

/* ── security ────────────────────────────────────────────────────────────
 * Password → POST /api/auth/password. TOTP → POST /api/auth/totp/{enroll,
 * verify,disable}. Nothing else on this pane, because nothing else has an
 * endpoint (see the header note on active sessions). */

const currentPassword = ref('');
const newPassword = ref('');
const newPasswordConfirm = ref('');
const savingPassword = ref(false);
/** Ticked until the person unticks it: a password is changed because somebody
 *  may know the old one, and an app signed in with it would stay in. */
const signOutDevices = ref(true);
/** Everything else that opens the account as well: never ticked for them. */
const endAllAccess = ref(false);

/** What the change did, in a few sentences: the devices that are out,
 *  and the keys that are not. */
function passwordChangedText(done: PasswordChanged | undefined): string {
  const said = [t('profile.passwordChanged')];
  if (done?.devices_signed_out) {
    said.push(t('userSettings.security.devicesSignedOut', { count: done.devices_signed_out }));
  }
  if (done?.keys_left) said.push(t('userSettings.security.keysLeft', { count: done.keys_left }));
  if (done?.ssh_keys_left) said.push(t('userSettings.security.sshKeysLeft', { count: done.ssh_keys_left }));
  if (done?.s3_keys_left) said.push(t('userSettings.security.s3KeysLeft', { count: done.s3_keys_left }));
  if (done?.nfs_exports_left) said.push(t('userSettings.security.nfsExportsLeft', { count: done.nfs_exports_left }));
  if (done?.access_ended) said.push(t('userSettings.security.accessEnded'));
  return said.join(' ');
}

async function changePassword() {
  if (newPassword.value !== newPasswordConfirm.value) {
    props.host.toast('warn', t('errors.validationFailed'));
    return;
  }
  savingPassword.value = true;
  try {
    const all = endAllAccess.value;
    const asked = signOutDevices.value || all;
    const done = (await props.host.api.changePassword(currentPassword.value, newPassword.value, asked, all)) as
      | PasswordChanged
      | undefined;
    currentPassword.value = '';
    newPassword.value = '';
    newPasswordConfirm.value = '';
    signOutDevices.value = true;
    endAllAccess.value = false;
    // The change ended the notifications pushed to every browser of the
    // account (the server cannot tell this one from the others): this one,
    // still signed in, gets its own back.
    void props.host.webPush?.reconcile().then(loadPush, () => undefined);
    if (asked && done?.devices_signed_out === undefined) {
      // A server from before this was asked for: it said yes and did half.
      props.host.toast('warn', t('userSettings.security.devicesOldServer'));
    } else if (all && !done?.access_ended) {
      props.host.toast('warn', t('userSettings.security.accessOldServer'));
    } else {
      props.host.toast('success', passwordChangedText(done));
    }
  } catch (e: unknown) {
    props.host.toast('error', props.host.errorText(e, t('errors.generic')));
  } finally {
    savingPassword.value = false;
  }
}

const totpEnabled = computed(() => props.host.user?.totp_enabled ?? false);
const totpStage = ref<'idle' | 'enroll' | 'disable'>('idle');
const totpQr = ref('');
const totpSecret = ref('');
// The server generates ten codes, stores them against the pending secret and
// returns them ONCE. Not rendering them means the user has ten valid codes
// nobody ever showed them.
const totpRecoveryCodes = ref<string[]>([]);
const totpCode = ref('');
/** Turning it off takes the account's password too, unless it has none here. */
const totpPassword = ref('');
const totpAsksPassword = computed(() => props.host.user?.has_password !== false);
const totpBusy = ref(false);

function setTotpEnabled(on: boolean) {
  const u = props.host.user;
  if (u) props.host.setUser({ ...u, totp_enabled: on });
}

async function startTotp() {
  totpBusy.value = true;
  try {
    const res = await props.host.api.enrollTotp();
    totpSecret.value = res.secret;
    totpQr.value = res.qr_svg;
    totpRecoveryCodes.value = res.recovery_codes ?? [];
    totpStage.value = 'enroll';
  } catch (e: unknown) {
    props.host.toast('error', props.host.errorText(e, t('errors.generic')));
  } finally {
    totpBusy.value = false;
  }
}

async function verifyTotp() {
  totpBusy.value = true;
  try {
    await props.host.api.verifyTotp(totpCode.value);
    setTotpEnabled(true);
    resetTotp();
    props.host.toast('success', t('userSettings.security.totpEnabled'));
  } catch (e: unknown) {
    props.host.toast('error', props.host.errorText(e, t('errors.generic')));
  } finally {
    totpBusy.value = false;
  }
}

async function disableTotp() {
  totpBusy.value = true;
  try {
    await props.host.api.disableTotp(totpPassword.value, totpCode.value);
    setTotpEnabled(false);
    resetTotp();
    props.host.toast('success', t('userSettings.security.totpDisabled'));
  } catch (e: unknown) {
    sayFailure(e);
  } finally {
    totpBusy.value = false;
  }
}

function resetTotp() {
  totpStage.value = 'idle';
  totpQr.value = '';
  totpSecret.value = '';
  totpRecoveryCodes.value = [];
  totpCode.value = '';
  totpPassword.value = '';
}

/* ── open / close ────────────────────────────────────────────────────── */

function sync(open: boolean) {
  if (open) {
    const h = props.host;
    hydrateProfile();
    theme.value = h.mode.get();
    density.value = getDensity();
    remoteImages.value = remoteImagesOn();
    recentRow.value = recentSettable();
    springLoad.value = springSettingOf(currentPrefs().springLoad);
    openTrigger.value = h.openTrigger?.get() ?? 'double';
    timeZone.value = h.zone.get();
    startPage.value = h.startPage?.get() ?? null;
    refreshTzNow();
    permission.value = h.browserNotifications?.permission() ?? 'unsupported';
    browserOn.value = h.browserNotifications?.enabled() ?? false;
    deviceNotifyOn.value = h.deviceNotifications?.enabled() ?? false;
    void loadPush();
    resetTotp();
    // Both are best-effort: a dialog that will not open because one GET
    // failed is worse than a pane that says nothing.
    h.api
      .notificationSettings()
      .then((p) => (notifPrefs.value = p))
      .catch(() => {});
    h.api
      .quota()
      .then((q) => (quota.value = q))
      .catch(() => (quota.value = null));
    loadVaultIdle();
    loadAssistant();
  } else {
    // The editor over this dialog goes with it.
    shortcutsOpen.value = false;
  }
}

// `onMounted` AND the watch: the hosts mount this lazily (`v-if`), so the very
// first value the component ever sees is already `true`, and it has to load
// then as it does on every later opening.
onMounted(() => {
  sync(props.modelValue);
  // The zone readout is a clock; a clock that does not move is a screenshot.
  // One second is the unit it prints, so one second is what it ticks on.
  refreshTzNow();
  tzTimer = setInterval(refreshTzNow, 1000);
});
watch(() => props.modelValue, sync, { flush: 'post' });

onBeforeUnmount(() => {
  if (tzTimer) clearInterval(tzTimer);
});

/** Whether the footer shows Cancel + Save rather than a single way out.
 *  Profile is the only tab that stages anything, and the demo account cannot
 *  save at all — on both of those "Cancel" would name a discard that is not
 *  happening. */
const profileSaveVisible = computed(() => section.value === 'profile' && !props.host.demoReadOnly);

</script>

<template>
  <!-- ⚠⚠ Core's Modal (bare), NOT a native <dialog>. showModal() put this
       dialog in the browser's top layer, above every z-index, and made the
       rest of the page inert: in the desktop app — a frameless window whose
       title bar is page content — minimise, maximise and close lay under the
       backdrop, and their first click closed the dialog (owner, 2026-09-27:
       the title bar works ALWAYS). Modal draws its backdrop from
       `--fe-overlay-top` down, and brings Escape, a click outside, the focus
       trap, the focus going home and `aria-modal` — the same frame every
       other dialog of the explorer has. -->
  <Modal
    :open="modelValue"
    bare
    :labelledby="headingId"
    :locale="host.locale"
    @close="close"
  >
    <div class="fe fx-us" role="document" data-testid="user-settings-dialog">
      <!-- ── the modal's own head ─────────────────────────────────────
           One bar across the FULL width — who you are, what this dialog is,
           and the way out — with the rail starting underneath it. The rail
           used to carry a "SETTINGS" caption of its own and the close button
           sat inside the right-hand pane, which read as two dialogs side by
           side rather than one. -->
      <header class="fx-us__head">
        <img v-if="avatarUrl" :src="avatarUrl" alt="" class="fx-us__head-avatar" />
        <span v-else class="fx-us__head-avatar fx-us__head-avatar--initial" aria-hidden="true">
          {{ avatarInitial }}
        </span>
        <div class="fx-us__head-text">
          <h2 :id="headingId" class="fx-us__title">{{ t('userSettings.heading') }}</h2>
          <p class="fx-us__subtitle">{{ t('userSettings.headingSub') }}</p>
        </div>
        <!-- Which filex this is — at the end of the head, before the way out,
             quiet: the same piece the account menus draw (the maintainer, 2026-09-24).
             Nothing is drawn while the server's answer is not in. -->
        <ProductVersion :version="host.capabilities?.release" class="fx-us__version" />
        <button
          type="button"
          class="fx-us__icon-btn"
          :aria-label="t('common.close')"
          data-testid="user-settings-close"
          @click="close"
        >
          <X class="fx-us__rail-icon" aria-hidden="true" />
        </button>
      </header>

      <!-- ── rail ─────────────────────────────────────────────────── -->
      <nav class="fx-us__rail" :aria-label="t('userSettings.title')">
        <button
          v-for="s in sections"
          :key="s.key"
          type="button"
          class="fx-us__rail-item"
          :class="{ 'is-active': section === s.key }"
          :aria-current="section === s.key ? 'page' : undefined"
          :data-testid="`user-settings-tab-${s.key}`"
          @click="section = s.key"
        >
          <component :is="s.icon" class="fx-us__rail-icon" aria-hidden="true" />
          <span class="fx-us__rail-label">{{ t(`userSettings.tabs.${s.key}`) }}</span>
        </button>
      </nav>

      <!-- ── pane ─────────────────────────────────────────────────── -->
      <div class="fx-us__main">
        <div class="fx-us__body">
          <div class="fx-us__panehead">
            <h3 class="fx-us__panetitle">{{ t(`userSettings.tabs.${section}`) }}</h3>
            <p class="fx-us__subtitle">{{ t(`userSettings.subtitle.${section}`) }}</p>
          </div>
          <!-- ── Profile ────────────────────────────────────────── -->
          <section v-if="section === 'profile'" class="fx-us__pane" data-testid="user-settings-profile">
            <!-- Who this account IS, in one row: the picture, the identity
                 the rest of the product shows you by, whether you are an
                 admin, and the one button that changes the picture. The
                 badge is read off `host.isAdmin` (the account's real role),
                 not decoration. -->
            <div class="fx-us__identity">
              <img v-if="avatarUrl" :src="avatarUrl" :alt="t('profile.avatar.label')" class="fx-us__avatar" />
              <span v-else class="fx-us__avatar fx-us__avatar--initial" aria-hidden="true">
                {{ avatarInitial }}
              </span>
              <div class="fx-us__identity-text">
                <p class="fx-us__identity-name">
                  <span class="fx-us__identity-who">{{ personName({ display_name: displayName, username, email }) }}</span>
                  <span v-if="host.isAdmin" class="fx-us__badge">{{ t('userSettings.adminBadge') }}</span>
                </p>
                <p class="fx-us__identity-sub">{{ email }}</p>
              </div>
              <button
                type="button"
                class="fx-us__btn fx-us__identity-change"
                :disabled="host.demoReadOnly"
                @click="avatarInput?.click()"
              >
                {{ t('profile.avatar.change') }}
              </button>
              <button
                v-if="avatarUrl"
                type="button"
                class="fx-us__btn fx-us__btn--quiet"
                :disabled="host.demoReadOnly"
                @click="avatarUrl = ''"
              >
                {{ t('common.remove') }}
              </button>
              <input
                ref="avatarInput"
                type="file"
                accept="image/*"
                class="fx-us__file"
                @change="onAvatarFile"
              />
            </div>
            <p class="fx-us__hint">{{ t('profile.avatar.help') }}</p>
            <p v-if="avatarError" class="fx-us__hint fx-us__hint--bad">{{ avatarError }}</p>

            <div class="fx-us__grid">
              <label class="fx-us__field">
                <span class="fx-us__label">{{ t('users.fields.displayName') }}</span>
                <input v-model="displayName" class="fx-us__input" :disabled="host.demoReadOnly" />
              </label>
              <label class="fx-us__field">
                <span class="fx-us__label">
                  {{ t('common.email') }}
                  <span class="fx-us__required" aria-hidden="true">*</span>
                </span>
                <input
                  v-model="email"
                  type="email"
                  class="fx-us__input"
                  :class="{ 'is-invalid': emailError }"
                  autocomplete="email"
                  required
                  :aria-invalid="emailError ? 'true' : undefined"
                  :disabled="host.demoReadOnly"
                  data-testid="profile-email"
                />
                <span v-if="emailError" class="fx-us__hint fx-us__hint--bad" role="alert" data-testid="profile-email-error">
                  {{ emailError }}
                </span>
              </label>
            </div>

            <label v-if="askEmailPassword" class="fx-us__field">
              <span class="fx-us__label">{{ t('common.currentPassword') }}</span>
              <input
                v-model="emailPassword"
                type="password"
                class="fx-us__input"
                :class="{ 'is-invalid': emailPasswordError }"
                autocomplete="current-password"
                :aria-invalid="emailPasswordError ? 'true' : undefined"
                :disabled="host.demoReadOnly"
                data-testid="profile-email-password"
              />
              <span
                v-if="emailPasswordError"
                class="fx-us__hint fx-us__hint--bad"
                role="alert"
                data-testid="profile-email-password-error"
              >
                {{ emailPasswordError }}
              </span>
              <span v-else class="fx-us__hint">{{ t('profile.email.passwordHint') }}</span>
            </label>

            <div v-if="emailWaiting" class="fx-us__note" role="status" data-testid="profile-email-waiting">
              <p class="fx-us__note-text">{{ emailWaiting.text }}</p>
              <p v-if="canMailLink && confirmsInBrowser" class="fx-us__note-text" data-testid="profile-email-in-browser">
                {{ t('profile.email.inBrowser') }}
              </p>
              <div v-if="!host.demoReadOnly && ((canMailLink && !confirmsInBrowser) || (host.api.cancelEmail && !emailWaiting.own))" class="fx-us__actions">
                <button
                  v-if="host.api.cancelEmail && !emailWaiting.own"
                  type="button"
                  class="fx-us__btn fx-us__btn--sm fx-us__btn--quiet"
                  :disabled="emailBusy"
                  data-testid="profile-email-cancel"
                  @click="cancelEmailChange"
                >
                  {{ t('profile.email.cancel') }}
                </button>
                <button
                  v-if="canMailLink && !confirmsInBrowser"
                  type="button"
                  class="fx-us__btn fx-us__btn--sm"
                  :disabled="emailBusy"
                  data-testid="profile-email-resend"
                  @click="mailEmailLink"
                >
                  {{ t(emailWaiting.own && !host.user?.email_change ? 'profile.email.verify' : 'profile.email.resend') }}
                </button>
              </div>
            </div>

            <label class="fx-us__field">
              <span class="fx-us__label">
                {{ t('profile.username.label') }}
                <span class="fx-us__required" aria-hidden="true">*</span>
              </span>
              <input
                v-model="username"
                class="fx-us__input"
                :class="{ 'is-invalid': usernameError }"
                autocomplete="username"
                required
                :aria-invalid="usernameError ? 'true' : undefined"
                :disabled="host.demoReadOnly"
                data-testid="profile-username"
              />
              <span v-if="usernameError" class="fx-us__hint fx-us__hint--bad" role="alert" data-testid="profile-username-error">
                {{ usernameError }}
              </span>
              <span v-else class="fx-us__hint">{{ t('profile.username.helpText') }}</span>
            </label>

            <p v-if="host.demoReadOnly" class="fx-us__note">{{ t('userSettings.demoReadOnly') }}</p>
          </section>

          <!-- ── Preferences ────────────────────────────────────── -->
          <section
            v-else-if="section === 'preferences'"
            class="fx-us__pane"
            data-testid="user-settings-preferences"
          >
            <!-- ⚠ A segmented strip, not a select — the owner's call, and the
                 shape already used by Start page and Appearance below. Two
                 options do not earn a dropdown: a select hides half the answer
                 behind a click and then asks for a second one. ⚠ If a third
                 language ever ships, measure the strip before adding a fourth
                 button — a segmented control stops being readable somewhere
                 around four, and that is the point to go back to a select. -->
            <!-- ⚠ Two parts, said out loud (task #258, the owner's grouping of
                 2026-10-15): what the ACCOUNT keeps, the same wherever the
                 person signs in, and what THIS DEVICE keeps. A row belongs to
                 the part that says the truth about where it is saved; a row
                 that moves from one store to the other moves part with it. -->
            <div class="fx-us__part" data-testid="user-settings-prefs-account">
              <div class="fx-us__part-head">
                <h4 class="fx-us__part-title">{{ t('userSettings.scope.account') }}</h4>
                <p class="fx-us__hint">{{ t('userSettings.scope.accountHint') }}</p>
              </div>
              <div v-if="host.language" class="fx-us__field">
                <span class="fx-us__label">{{ t('profile.locale') }}</span>
                <div
                  class="fx-us__segmented"
                  role="group"
                  :aria-label="t('profile.locale')"
                  data-testid="user-settings-locale"
                >
                  <button
                    v-for="o in localeOptions"
                    :key="o.value"
                    type="button"
                    class="fx-us__seg"
                    :class="{ 'is-active': currentLocale === o.value }"
                    :aria-pressed="currentLocale === o.value"
                    :data-testid="`user-settings-locale-${o.value}`"
                    @click="pickLocale(o.value)"
                  >
                    {{ o.label }}
                  </button>
                </div>
                <span class="fx-us__hint">{{ t('userSettings.prefs.languageHint') }}</span>
              </div>

              <!-- ── time zone ─────────────────────────────
                   core's TimeZonePicker — the same combobox the embed's own
                   "⋯ → Time zone" dialog mounts. What a pick WRITES is this
                   modal's business (`pickTimeZone`: the account, and this
                   browser's copy of it); the control is shared. -->
              <div class="fx-us__field">
                <label class="fx-us__label" :for="tzInputId">
                  {{ t('userSettings.prefs.timezone') }}
                </label>
                <TimeZonePicker
                  data-testid="user-settings-timezone"
                  testid="user-settings-tz"
                  :input-id="tzInputId"
                  :locale="currentLocale"
                  :model-value="timeZone"
                  :fallback="tzFallback"
                  :label="t('userSettings.prefs.timezone')"
                  :disabled="savingTz"
                  @update:model-value="pickTimeZone"
                />
                <span class="fx-us__hint">
                  {{ t('userSettings.prefs.timezoneHint') }}
                </span>
                <span class="fx-us__readout" data-testid="user-settings-tz-now">
                  {{ t('userSettings.prefs.timezoneNow', { zone: tzInForce, time: tzNow }) }}
                </span>
              </div>

              <!-- Appearance: two axes, one heading. The strip answers WHICH
                   VARIANT paints, the grid answers WHICH COLOURS it is made of,
                   and they compose — so they are drawn as two labelled rows of
                   one group rather than as two controls that look alike. -->
              <div class="fx-us__group" data-testid="user-settings-appearance">
                <span class="fx-us__group-title">{{ t('userSettings.prefs.appearance') }}</span>

                <div class="fx-us__field">
                  <span class="fx-us__label">{{ t('userSettings.prefs.mode') }}</span>
                  <div class="fx-us__segmented" role="group" :aria-label="t('userSettings.prefs.mode')">
                    <button
                      v-for="o in themeOptions"
                      :key="o.value"
                      type="button"
                      class="fx-us__seg"
                      :class="{ 'is-active': theme === o.value }"
                      :aria-pressed="theme === o.value"
                      :data-testid="`user-settings-theme-${o.value}`"
                      @click="pickTheme(o.value)"
                    >
                      {{ t(o.label) }}
                    </button>
                  </div>
                  <span class="fx-us__hint">{{ t('userSettings.prefs.modeHint') }}</span>
                </div>

                <div class="fx-us__field">
                  <span class="fx-us__label">{{ t('userSettings.prefs.palette') }}</span>
                  <ThemePalette
                    :locale="currentLocale"
                    :dark="resolvedDark"
                    :current="paletteId"
                    :hint="false"
                    @select="pickPalette"
                  />
                  <span class="fx-us__hint">{{ t('userSettings.prefs.paletteHint') }}</span>
                </div>
              </div>

              <div class="fx-us__switch-row">
                <button
                  type="button"
                  role="switch"
                  class="fx-us__switch"
                  :class="{ 'is-on': density === 'compact' }"
                  :aria-checked="density === 'compact'"
                  data-testid="user-settings-density"
                  @click="pickDensity(density !== 'compact')"
                >
                  <span class="fx-us__switch-knob" />
                </button>
                <div class="fx-us__switch-text">
                  <span class="fx-us__label">{{ t('userSettings.prefs.compact') }}</span>
                  <span class="fx-us__hint">{{ t('userSettings.prefs.compactHint') }}</span>
                </div>
              </div>

              <!-- tablo:t3 — the default folder view. Every choice has an
                   "inherit" option that NAMES what it inherits, because the
                   operator's default can change underneath a person who never
                   picked one, and they should be able to see that it did. -->
              <div class="fx-us__field" data-testid="user-settings-folder-view">
                <span class="fx-us__label">{{ t('userSettings.prefs.folderView') }}</span>
                <span class="fx-us__hint">{{ t('userSettings.prefs.folderViewHint') }}</span>

                <span class="fx-us__label fx-us__label--sub">{{ t('userSettings.prefs.fvMode') }}</span>
                <div class="fx-us__segmented" role="group" :aria-label="t('userSettings.prefs.fvMode')">
                  <button
                    type="button"
                    class="fx-us__seg"
                    :class="{ 'is-active': !fvPerson.v }"
                    :aria-pressed="!fvPerson.v"
                    data-testid="user-settings-fv-view-inherit"
                    @click="pickFolderView('')"
                  >
                    {{ t('userSettings.prefs.fvInherit', { value: t(`userSettings.prefs.fvView_${fvInheritView}`) }) }}
                  </button>
                  <button
                    v-for="v in FV_VIEWS"
                    :key="v"
                    type="button"
                    class="fx-us__seg"
                    :class="{ 'is-active': fvPerson.v === v }"
                    :aria-pressed="fvPerson.v === v"
                    :data-testid="`user-settings-fv-view-${v}`"
                    @click="pickFolderView(v)"
                  >
                    {{ t(`userSettings.prefs.fvView_${v}`) }}
                  </button>
                </div>

                <span class="fx-us__label fx-us__label--sub">{{ t('userSettings.prefs.fvSort') }}</span>
                <div class="fx-us__segmented" role="group" :aria-label="t('userSettings.prefs.fvSort')">
                  <button
                    type="button"
                    class="fx-us__seg"
                    :class="{ 'is-active': !fvPerson.k }"
                    :aria-pressed="!fvPerson.k"
                    data-testid="user-settings-fv-sort-inherit"
                    @click="pickFolderSort('')"
                  >
                    {{ t('userSettings.prefs.fvInherit', { value: fvInheritSort }) }}
                  </button>
                  <button
                    v-for="k in FV_SORTS"
                    :key="k"
                    type="button"
                    class="fx-us__seg"
                    :class="{ 'is-active': fvPerson.k === k }"
                    :aria-pressed="fvPerson.k === k"
                    :data-testid="`user-settings-fv-sort-${k}`"
                    @click="pickFolderSort(k)"
                  >
                    {{ t(`userSettings.prefs.fvSort_${k}`) }}
                  </button>
                </div>
                <div
                  v-if="fvPerson.k"
                  class="fx-us__segmented"
                  role="group"
                  :aria-label="t('userSettings.prefs.fvDir')"
                >
                  <button
                    v-for="d in (['asc', 'desc'] as const)"
                    :key="d"
                    type="button"
                    class="fx-us__seg"
                    :class="{ 'is-active': (fvPerson.d ?? (fvPerson.k === 'modified' ? 'desc' : 'asc')) === d }"
                    :aria-pressed="(fvPerson.d ?? (fvPerson.k === 'modified' ? 'desc' : 'asc')) === d"
                    :data-testid="`user-settings-fv-dir-${d}`"
                    @click="pickFolderDir(d)"
                  >
                    {{ t(`userSettings.prefs.fvDir_${d}`) }}
                  </button>
                </div>

                <span v-if="fvPerson.c" class="fx-us__hint">
                  {{ t('userSettings.prefs.fvColumns') }}
                  <button type="button" class="fx-us__link" data-testid="user-settings-fv-columns-reset" @click="resetDefaultColumns">
                    {{ t('userSettings.prefs.fvColumnsReset') }}
                  </button>
                </span>
                <span v-if="fvFoldersKept > 0" class="fx-us__hint">
                  {{ t('userSettings.prefs.fvKeptCount', { count: fvFoldersKept }) }}
                  <button type="button" class="fx-us__link" data-testid="user-settings-fv-forget" @click="forgetAllFolders()">
                    {{ t('userSettings.prefs.fvForget') }}
                  </button>
                </span>
              </div>

              <!-- 0.57: pictures from other servers in a file's preview. A
                   switch, off by default (lib/remoteImages); thumbnails never
                   load them, whatever it says. -->
              <div class="fx-us__switch-row" data-testid="user-settings-remote-images-row">
                <button
                  type="button"
                  role="switch"
                  class="fx-us__switch"
                  :class="{ 'is-on': remoteImages }"
                  :aria-checked="remoteImages"
                  :aria-label="t('userSettings.prefs.remoteImages')"
                  data-testid="user-settings-remote-images"
                  @click="pickRemoteImages(!remoteImages)"
                >
                  <span class="fx-us__switch-knob" />
                </button>
                <div class="fx-us__switch-text">
                  <span class="fx-us__label">{{ t('userSettings.prefs.remoteImages') }}</span>
                  <span class="fx-us__hint">{{ t('userSettings.prefs.remoteImagesHint') }}</span>
                </div>
              </div>

              <!-- Recent on Home and in the side menu (lib/recentShown). -->
              <div v-if="recentRow" class="fx-us__switch-row" data-testid="user-settings-recent-row">
                <button
                  type="button"
                  role="switch"
                  class="fx-us__switch"
                  :class="{ 'is-on': recentShown }"
                  :aria-checked="recentShown"
                  :aria-label="t('userSettings.prefs.showRecent')"
                  data-testid="user-settings-recent"
                  @click="toggleRecent"
                >
                  <span class="fx-us__switch-knob" />
                </button>
                <div class="fx-us__switch-text">
                  <span class="fx-us__label">{{ t('userSettings.prefs.showRecent') }}</span>
                  <span class="fx-us__hint">{{ t('userSettings.prefs.showRecentHint') }}</span>
                </div>
              </div>

              <!-- 0.67 (task #230): folders that open while a drag rests on
                   them, and how soon (composables/useSpringLoad). -->
              <div class="fx-us__field" data-testid="user-settings-springload">
                <span class="fx-us__label">{{ t('userSettings.prefs.springLoad') }}</span>
                <div class="fx-us__segmented" role="group" :aria-label="t('userSettings.prefs.springLoad')">
                  <button
                    v-for="o in SPRING_SETTINGS"
                    :key="o"
                    type="button"
                    class="fx-us__seg"
                    :class="{ 'is-active': springLoad === o }"
                    :aria-pressed="springLoad === o"
                    :data-testid="`user-settings-springload-${o}`"
                    @click="pickSpringLoad(o)"
                  >
                    {{ t(`userSettings.prefs.springLoad_${o}`) }}
                  </button>
                </div>
                <span class="fx-us__hint">{{ t('userSettings.prefs.springLoadHint') }}</span>
              </div>

              <!-- wiring:e2 vault - the person's idle time for a vault's write
                   lock (1-10 minutes): ten answers, so a list, not a strip. -->
              <div v-if="vaultIdleShown" class="fx-us__field" data-testid="user-settings-vault-idle">
                <span id="fx-us-vault-idle-label" class="fx-us__label">{{ t('userSettings.vault.idle') }}</span>
                <ChoiceSelect
                  :model-value="vaultIdle"
                  :options="vaultIdleOptions"
                  :disabled="vaultIdleBusy || host.demoReadOnly"
                  aria-labelledby="fx-us-vault-idle-label"
                  testid="user-settings-vault-idle-select"
                  @update:model-value="(v) => pickVaultIdle(Number(v))"
                />
                <span class="fx-us__hint">{{ t('userSettings.vault.idle_help') }}</span>
              </div>

              <!-- ── Default apps (0.50): a part of Preferences ── -->
              <div class="fx-us__field fx-us__apps-part" data-testid="user-settings-apps">
                <span class="fx-us__label">{{ t('userSettings.apps.title') }}</span>
                <p class="fx-us__hint">{{ t('userSettings.apps.lead') }}</p>
                <p v-if="!appChoiceRows.length" class="fx-us__apps-empty" data-testid="user-settings-apps-empty">
                  {{ t('userSettings.apps.empty') }}
                </p>
                <ul v-else class="fx-us__apps" data-testid="user-settings-apps-list">
                  <li
                    v-for="row in appChoiceRows"
                    :key="row.ext"
                    class="fx-us__app"
                    :class="{ 'is-gone': !row.available }"
                    :data-testid="`user-settings-app-${row.ext}`"
                  >
                    <div class="fx-us__app-head">
                      <span class="fx-us__app-kind" dir="ltr">.{{ row.ext }}</span>
                      <span class="fx-us__app-name">{{ row.name }}</span>
                      <button
                        type="button"
                        class="fx-us__btn fx-us__btn--quiet"
                        :data-testid="`user-settings-app-reset-${row.ext}`"
                        @click="setOpenWithChoice(row.ext, null)"
                      >
                        {{ t('userSettings.apps.reset') }}
                      </button>
                    </div>
                    <p
                      v-if="!row.available"
                      class="fx-us__app-gone"
                      role="status"
                      :data-testid="`user-settings-app-gone-${row.ext}`"
                    >
                      {{ t('userSettings.apps.unavailable', { app: row.instead }) }}
                    </p>
                    <ChoiceButtons
                      v-if="appsKnown && row.options.length > 1"
                      :model-value="row.available ? row.id : null"
                      :options="row.options"
                      :aria-label="t('userSettings.apps.change', { ext: '.' + row.ext })"
                      :testid-prefix="`user-settings-app-choice-${row.ext}`"
                      @update:model-value="(v: string | string[]) => changeAppChoice(row.ext, v)"
                    />
                  </li>
                </ul>
                <div v-if="appChoiceRows.length > 1" class="fx-us__apps-foot">
                  <button
                    type="button"
                    class="fx-us__btn fx-us__btn--quiet"
                    data-testid="user-settings-apps-reset-all"
                    @click="clearOpenWithChoices()"
                  >
                    {{ t('userSettings.apps.resetAll') }}
                  </button>
                </div>
              </div>
              <div class="fx-us__field">
                <span class="fx-us__label">{{ t('quota.title') }}</span>
                <p class="fx-us__readout" data-testid="user-settings-quota">
                  {{ quotaLine || t('common.loading') }}
                </p>
              </div>

            </div>

            <div class="fx-us__part" data-testid="user-settings-prefs-device">
              <div class="fx-us__part-head">
                <h4 class="fx-us__part-title">{{ t('userSettings.scope.device') }}</h4>
                <p class="fx-us__hint">{{ t('userSettings.scope.deviceHint') }}</p>
              </div>
              <div v-if="host.startPage" class="fx-us__field">
                <span class="fx-us__label">{{ t('userSettings.prefs.startPage') }}</span>
                <div
                  class="fx-us__segmented"
                  role="group"
                  :aria-label="t('userSettings.prefs.startPage')"
                >
                  <button
                    v-for="o in host.startPage.options"
                    :key="o"
                    type="button"
                    class="fx-us__seg"
                    :class="{ 'is-active': startPage === o }"
                    :aria-pressed="startPage === o"
                    :data-testid="`user-settings-start-${o}`"
                    @click="pickStartPage(o)"
                  >
                    {{ t(`userSettings.prefs.startPage_${o}`) }}
                  </button>
                </div>
                <span class="fx-us__hint">{{ t('userSettings.prefs.startPageHint') }}</span>
              </div>

              <div v-if="host.openTrigger" class="fx-us__field">
                <span class="fx-us__label">{{ t('userSettings.prefs.openTrigger') }}</span>
                <div class="fx-us__segmented" role="group" :aria-label="t('userSettings.prefs.openTrigger')">
                  <button
                    v-for="o in openTriggerOptions"
                    :key="o.value"
                    type="button"
                    class="fx-us__seg"
                    :class="{ 'is-active': openTrigger === o.value }"
                    :aria-pressed="openTrigger === o.value"
                    :data-testid="`user-settings-opentrigger-${o.value}`"
                    @click="pickOpenTrigger(o.value)"
                  >
                    {{ t(o.label) }}
                  </button>
                </div>
                <span class="fx-us__hint">{{ t('userSettings.prefs.openTriggerHint') }}</span>
              </div>

              <!-- Keyboard shortcuts (task #258): the explorer's own editor
                   (components/ShortcutSettings), opened over this dialog - the
                   modal stack (lib/modalStack) gives Escape and the focus trap to
                   the one on top. Its keys are kept in this browser or app
                   (composables/useKeyboardShortcuts), so the row is a device's. -->
              <div class="fx-us__field" data-testid="user-settings-shortcuts">
                <span class="fx-us__label">{{ t('userSettings.prefs.shortcuts') }}</span>
                <div class="fx-us__inline">
                  <span class="fx-us__hint">{{ t('userSettings.prefs.shortcutsHint') }}</span>
                  <button
                    type="button"
                    class="fx-us__btn fx-us__btn--sm"
                    data-testid="user-settings-shortcuts-edit"
                    @click="shortcutsOpen = true"
                  >
                    {{ t('userSettings.prefs.shortcutsEdit') }}
                  </button>
                </div>
              </div>

              <!-- The downloads, permanently. The corner reminder is dismissible
                   for good; this is where it goes on living. -->
              <div
                v-if="host.desktopApp?.platform"
                class="fx-us__group"
                data-testid="user-settings-desktop-app"
              >
                <span class="fx-us__group-title">{{ t('userSettings.prefs.desktopApp') }}</span>
                <p class="fx-us__readout">
                  {{ t('install.desktopSubtitle', { platform: host.desktopApp.platformLabel }) }}
                </p>
                <div class="fx-us__dl-list">
                  <!-- The file for this machine's processor, and under it the
                       same file for the other one: two links, so the row is a
                       box holding both (a link inside a link is not HTML). -->
                  <div
                    v-for="d in host.desktopApp.downloads"
                    :key="d.href"
                    class="fx-us__dl"
                    :data-arch="d.arch"
                  >
                    <a
                      :href="d.href"
                      class="fx-us__dl-main"
                      data-testid="user-settings-desktop-download"
                    >
                      <span class="fx-us__dl-text">
                        <span class="fx-us__label">{{ d.label }}</span>
                        <span class="fx-us__hint">{{ d.hint }}</span>
                      </span>
                      <span aria-hidden="true" class="fx-us__dl-arrow">↓</span>
                    </a>
                    <a
                      v-if="d.other"
                      :href="d.other.href"
                      class="fx-us__dl-other"
                      :data-arch="d.other.arch"
                      data-testid="user-settings-desktop-download-other"
                    >
                      {{ d.other.label }}
                    </a>
                  </div>
                </div>
                <a
                  :href="host.desktopApp.releasesUrl"
                  target="_blank"
                  rel="noopener noreferrer"
                  class="fx-us__dl-all"
                >
                  {{ t('install.desktopAllDownloads') }}
                </a>
                <span class="fx-us__hint">{{ t('userSettings.prefs.desktopAppHint') }}</span>
              </div>

              <!-- The web app itself, installed on a phone or a tablet (#190) -
                   the same permanent home the desktop downloads have above. -->
              <div
                v-if="host.installApp?.state"
                class="fx-us__group"
                data-testid="user-settings-install-app"
                :data-state="host.installApp.state"
              >
                <span class="fx-us__group-title">{{ t('userSettings.prefs.installApp') }}</span>
                <p class="fx-us__readout">{{ t('userSettings.prefs.installAppLead', { name: appName }) }}</p>
                <div v-if="host.installApp.state === 'prompt'" class="fx-us__install-foot">
                  <button
                    type="button"
                    class="fx-us__btn fx-us__btn--primary"
                    data-testid="user-settings-install-app-button"
                    :disabled="installingApp"
                    @click="installApp"
                  >
                    {{ t('install.install') }}
                  </button>
                </div>
                <p
                  v-else-if="host.installApp.state === 'ios'"
                  class="fx-us__hint"
                  data-testid="user-settings-install-app-ios"
                >
                  {{ t('install.iosInstructions') }}
                </p>
                <p v-else class="fx-us__hint" data-testid="user-settings-install-app-menu">
                  {{ t('install.menuInstructions') }}
                </p>
              </div>

            </div>
          </section>

          <!-- ── Notifications ──────────────────────────────────── -->
          <section
            v-else-if="section === 'notifications'"
            class="fx-us__pane"
            data-testid="user-settings-notifications"
          >
            <div class="fx-us__part" data-testid="user-settings-notify-account">
              <div class="fx-us__part-head">
                <h4 class="fx-us__part-title">{{ t('userSettings.scope.myAccount') }}</h4>
                <p class="fx-us__hint">{{ t('userSettings.scope.myAccountHint') }}</p>
              </div>
              <div class="fx-us__switch-row">
                <button
                  type="button"
                  role="switch"
                  class="fx-us__switch"
                  :class="{ 'is-on': inAppOn }"
                  :aria-checked="inAppOn"
                  :disabled="savingNotif"
                  data-testid="user-settings-inapp"
                  @click="setInApp(!inAppOn)"
                >
                  <span class="fx-us__switch-knob" />
                </button>
                <div class="fx-us__switch-text">
                  <span class="fx-us__label">{{ t('notifications.prefs.inApp') }}</span>
                  <span class="fx-us__hint">{{ t('notifications.prefs.inAppHint') }}</span>
                </div>
              </div>

              <div class="fx-us__field">
                <span class="fx-us__label">{{ t('userSettings.notifications.eventsTitle') }}</span>
                <span class="fx-us__hint">{{ t('userSettings.notifications.eventsHint') }}</span>
                <span v-if="digest && anyHeld" class="fx-us__hint" data-testid="user-settings-digest-hint">{{
                  t('userSettings.notifications.digestHint', { minutes: digest.window_minutes })
                }}</span>
                <span v-else-if="digest" class="fx-us__hint" data-testid="user-settings-digest-off-hint">{{
                  t('userSettings.notifications.digestOffHint')
                }}</span>
                <div class="fx-us__events">
                  <div
                    v-for="row in offeredEvents"
                    :key="row.ev"
                    class="fx-us__switch-row"
                    :class="{ 'is-off': row.gate.disabled }"
                    :title="row.gate.title"
                  >
                    <button
                      type="button"
                      role="switch"
                      class="fx-us__switch"
                      :class="{ 'is-on': !row.gate.disabled && !mutedEvents.includes(row.ev) }"
                      :aria-checked="!row.gate.disabled && !mutedEvents.includes(row.ev)"
                      :disabled="savingNotif || row.gate.disabled"
                      :data-testid="`user-settings-event-${row.ev}`"
                      @click="setEventOn(row.ev, mutedEvents.includes(row.ev))"
                    >
                      <span class="fx-us__switch-knob" />
                    </button>
                    <span class="fx-us__event-label">
                      {{ t(userEventKey(row.ev)) }}
                      <span
                        v-if="row.gate.disabled"
                        class="fx-us__event-off"
                        :data-testid="`user-settings-event-off-${row.ev}`"
                      >{{ row.gate.title }}</span>
                    </span>
                    <!-- The digest: told at once, or held for the summary. A
                         muted kind is told never, so it has nothing to choose. -->
                    <span v-if="hasUrgentSwitch(row.ev)" class="fx-us__urgent">
                      <button
                        type="button"
                        role="switch"
                        class="fx-us__switch"
                        :class="{ 'is-on': urgentSet.has(row.ev) }"
                        :aria-checked="urgentSet.has(row.ev)"
                        :aria-label="t('userSettings.notifications.urgentFor', { event: t(userEventKey(row.ev)) })"
                        :title="t('userSettings.notifications.urgentFor', { event: t(userEventKey(row.ev)) })"
                        :disabled="savingNotif || row.gate.disabled || mutedEvents.includes(row.ev)"
                        :data-testid="`user-settings-urgent-${row.ev}`"
                        @click="setUrgent([row.ev], !urgentSet.has(row.ev))"
                      >
                        <span class="fx-us__switch-knob" />
                      </button>
                      <span class="fx-us__urgent-label" aria-hidden="true">{{ t('userSettings.notifications.urgent') }}</span>
                    </span>
                  </div>
                  <!-- The administrator alerts, one switch: an administrator's
                       bell is the only one they reach. -->
                  <div
                    v-if="digest && host.isAdmin && adminEvents.length"
                    class="fx-us__switch-row"
                    data-testid="user-settings-urgent-admin-row"
                  >
                    <span class="fx-us__switch-spacer" aria-hidden="true" />
                    <span class="fx-us__event-label">
                      {{ t('userSettings.notifications.adminAlerts') }}
                      <span class="fx-us__event-off">{{ t('userSettings.notifications.adminAlertsHint') }}</span>
                    </span>
                    <span class="fx-us__urgent">
                      <button
                        type="button"
                        role="switch"
                        class="fx-us__switch"
                        :class="{ 'is-on': adminUrgent }"
                        :aria-checked="adminUrgent"
                        :aria-label="t('userSettings.notifications.urgentFor', { event: t('userSettings.notifications.adminAlerts') })"
                        :title="t('userSettings.notifications.urgentFor', { event: t('userSettings.notifications.adminAlerts') })"
                        :disabled="savingNotif"
                        data-testid="user-settings-urgent-admin"
                        @click="setUrgent(adminEvents, !adminUrgent)"
                      >
                        <span class="fx-us__switch-knob" />
                      </button>
                      <span class="fx-us__urgent-label" aria-hidden="true">{{ t('userSettings.notifications.urgent') }}</span>
                    </span>
                  </div>
                </div>
              </div>
            </div>

            <div v-if="deviceNotifyRows" class="fx-us__part" data-testid="user-settings-notify-device">
              <div class="fx-us__part-head">
                <h4 class="fx-us__part-title">{{ t('userSettings.scope.device') }}</h4>
                <p class="fx-us__hint">{{ t('userSettings.scope.deviceNotifyHint') }}</p>
              </div>
              <div v-if="host.browserNotifications" class="fx-us__switch-row">
                <button
                  type="button"
                  role="switch"
                  class="fx-us__switch"
                  :class="{ 'is-on': browserOn }"
                  :aria-checked="browserOn"
                  :disabled="host.browserNotifications.desktopShell || permission === 'unsupported'"
                  data-testid="user-settings-browser"
                  @click="setBrowser(!browserOn)"
                >
                  <span class="fx-us__switch-knob" />
                </button>
                <div class="fx-us__switch-text">
                  <span class="fx-us__label">{{ t('notifications.prefs.browser') }}</span>
                  <span class="fx-us__hint">{{ t('notifications.prefs.browserHint') }}</span>
                  <div class="fx-us__chips">
                    <span v-if="host.browserNotifications.desktopShell" class="fx-us__chip">
                      {{ t('notifications.prefs.desktopHandled') }}
                    </span>
                    <template v-else>
                      <span v-if="permission === 'granted'" class="fx-us__chip fx-us__chip--ok">
                        {{ t('notifications.prefs.permGranted') }}
                      </span>
                      <span v-else-if="permission === 'denied'" class="fx-us__chip fx-us__chip--bad">
                        {{ t('notifications.prefs.permDenied') }}
                      </span>
                      <span v-else-if="permission === 'unsupported'" class="fx-us__chip">
                        {{ t('notifications.prefs.permUnsupported') }}
                      </span>
                      <span v-else class="fx-us__chip">{{ t('notifications.prefs.permDefault') }}</span>
                      <button
                        v-if="permission === 'default'"
                        type="button"
                        class="fx-us__btn fx-us__btn--sm"
                        data-testid="user-settings-browser-ask"
                        @click="askPermission"
                      >
                        {{ t('notifications.prefs.enableBrowser') }}
                      </button>
                      <span v-if="permission === 'denied'" class="fx-us__hint">
                        {{ t('notifications.prefs.permDeniedHint') }}
                      </span>
                      <!-- #190 - an iPhone's browser tab has no notifications at
                           all; the app added to the Home Screen has them (iOS
                           16.4+). Said here, because "this browser cannot" reads
                           as "never" otherwise. -->
                      <span
                        v-if="permission === 'unsupported' && host.installApp?.state === 'ios'"
                        class="fx-us__hint"
                        data-testid="user-settings-browser-ios"
                      >
                        {{ t('notifications.prefs.iosHomeScreen', { name: appName }) }}
                      </span>
                    </template>
                  </div>
                </div>
              </div>

              <!-- #191 - push notifications on THIS device: what the bell tells
                   the person reaches this phone or browser while filex is
                   closed. The host's row (lib/webPush); the server decides what
                   is pushed, by the person's bell. -->
              <div v-if="host.webPush" class="fx-us__switch-row" data-testid="user-settings-push-row">
                <button
                  type="button"
                  role="switch"
                  class="fx-us__switch"
                  :class="{ 'is-on': pushOn }"
                  :aria-checked="pushOn"
                  :disabled="pushBusy || !pushCanSwitch"
                  data-testid="user-settings-push"
                  @click="togglePush"
                >
                  <span class="fx-us__switch-knob" />
                </button>
                <div class="fx-us__switch-text">
                  <span class="fx-us__label">{{ t('notifications.prefs.push') }}</span>
                  <span class="fx-us__hint">{{ t('notifications.prefs.pushHint', { name: appName }) }}</span>
                  <div v-if="pushChip || pushOn" class="fx-us__chips">
                    <span
                      v-if="pushChip"
                      class="fx-us__chip"
                      :class="{ 'fx-us__chip--ok': pushChip.tone === 'ok', 'fx-us__chip--bad': pushChip.tone === 'bad' }"
                      data-testid="user-settings-push-state"
                    >
                      {{ pushChip.text }}
                    </span>
                    <button
                      v-if="pushOn"
                      type="button"
                      class="fx-us__btn fx-us__btn--sm"
                      :disabled="pushBusy"
                      data-testid="user-settings-push-test"
                      @click="testPush"
                    >
                      {{ t('notifications.prefs.pushTest') }}
                    </button>
                  </div>
                  <span v-if="pushWhy" class="fx-us__hint" data-testid="user-settings-push-why">{{ pushWhy }}</span>
                  <div v-if="pushDevices.length" class="fx-us__devices" data-testid="user-settings-push-devices">
                    <span class="fx-us__hint">{{ t('notifications.prefs.pushDevices') }}</span>
                    <ul class="fx-us__device-list">
                      <li
                        v-for="d in pushDevices"
                        :key="d.id"
                        class="fx-us__device"
                        :data-testid="`user-settings-push-device-${d.id}`"
                      >
                        <span class="fx-us__device-text">
                          <span class="fx-us__device-name">{{ d.label || d.service || t('notifications.prefs.pushUnnamed') }}</span>
                          <span class="fx-us__hint">{{ pushAdded(d) }}</span>
                        </span>
                        <span v-if="d.id === pushState?.thisDevice" class="fx-us__chip fx-us__chip--ok">
                          {{ t('notifications.prefs.pushThisDevice') }}
                        </span>
                        <button
                          type="button"
                          class="fx-us__btn fx-us__btn--sm"
                          :disabled="pushBusy"
                          :aria-label="t('notifications.prefs.pushRemoveLabel', { device: d.label || d.service || '' })"
                          :data-testid="`user-settings-push-remove-${d.id}`"
                          @click="removePushDevice(d.id)"
                        >
                          {{ t('notifications.prefs.pushRemove') }}
                        </button>
                      </li>
                    </ul>
                  </div>
                </div>
              </div>

              <!-- The operating system's own notifications while the app runs
                   (the desktop app's toasts, task #258): given by a host that
                   has them (ExplorerConfig.account.settings.deviceNotifications),
                   not drawn anywhere else. -->
              <div v-if="host.deviceNotifications" class="fx-us__switch-row" data-testid="user-settings-device-notify-row">
                <button
                  type="button"
                  role="switch"
                  class="fx-us__switch"
                  :class="{ 'is-on': deviceNotifyOn }"
                  :aria-checked="deviceNotifyOn"
                  data-testid="user-settings-device-notify"
                  @click="setDeviceNotify(!deviceNotifyOn)"
                >
                  <span class="fx-us__switch-knob" />
                </button>
                <div class="fx-us__switch-text">
                  <span class="fx-us__label">{{ t('userSettings.notifications.device') }}</span>
                  <span class="fx-us__hint">{{ t('userSettings.notifications.deviceHint') }}</span>
                </div>
              </div>
            </div>
          </section>

          <!-- ── Security ───────────────────────────────────────── -->
          <!-- ⚠ Named, not `v-else`. This used to be the chain's fallback,
               which is why adding a pane after it would not compile at all
               ("v-else-if has no adjacent v-if"): nothing may follow a
               `v-else`. The last branch is now the one that genuinely has
               nothing left to test for. -->
          <section
            v-else-if="section === 'security'"
            class="fx-us__pane"
            data-testid="user-settings-security"
          >
            <p v-if="host.demoReadOnly" class="fx-us__note">{{ t('userSettings.demoReadOnly') }}</p>

            <form v-else class="fx-us__pane" @submit.prevent="changePassword">
              <span class="fx-us__label">{{ t('userSettings.security.passwordTitle') }}</span>
              <label class="fx-us__field">
                <span class="fx-us__label">{{ t('common.currentPassword') }}</span>
                <input
                  v-model="currentPassword"
                  type="password"
                  class="fx-us__input"
                  autocomplete="current-password"
                  required
                />
              </label>
              <div class="fx-us__grid">
                <label class="fx-us__field">
                  <span class="fx-us__label">{{ t('common.newPassword') }}</span>
                  <input
                    v-model="newPassword"
                    type="password"
                    class="fx-us__input"
                    autocomplete="new-password"
                    required
                  />
                </label>
                <label class="fx-us__field">
                  <span class="fx-us__label">{{ t('common.confirm') }}</span>
                  <input
                    v-model="newPasswordConfirm"
                    type="password"
                    class="fx-us__input"
                    autocomplete="new-password"
                    required
                  />
                </label>
              </div>
              <div class="fx-us__field">
                <label class="fe-checkbox">
                  <input
                    v-model="signOutDevices"
                    type="checkbox"
                    aria-describedby="fx-us-signout-hint"
                    data-testid="user-settings-signout-devices"
                  />
                  <span class="fx-us__label">{{ t('userSettings.security.signOutDevices') }}</span>
                </label>
                <span id="fx-us-signout-hint" class="fx-us__hint">{{ t('userSettings.security.signOutDevicesHint') }}</span>
              </div>
              <div class="fx-us__field">
                <label class="fe-checkbox">
                  <input
                    v-model="endAllAccess"
                    type="checkbox"
                    aria-describedby="fx-us-endall-hint"
                    data-testid="user-settings-end-all-access"
                  />
                  <span class="fx-us__label">{{ t('userSettings.security.endAllAccess') }}</span>
                </label>
                <span id="fx-us-endall-hint" class="fx-us__hint">{{ t('userSettings.security.endAllAccessHint') }}</span>
              </div>
              <div class="fx-us__actions">
                <button type="submit" class="fx-us__btn fx-us__btn--primary" :disabled="savingPassword">
                  {{ savingPassword ? t('common.saving') : t('common.save') }}
                </button>
              </div>
            </form>

            <div v-if="!host.demoReadOnly" class="fx-us__field">
              <span class="fx-us__label">{{ t('profile.totp.title') }}</span>
              <div v-if="totpStage === 'idle'" class="fx-us__switch-row">
                <span class="fx-us__chip" :class="totpEnabled ? 'fx-us__chip--ok' : ''">
                  {{ totpEnabled ? t('profile.totp.enabled') : t('profile.totp.disabled') }}
                </span>
                <button
                  v-if="!totpEnabled"
                  type="button"
                  class="fx-us__btn"
                  :disabled="totpBusy"
                  data-testid="user-settings-totp-enable"
                  @click="startTotp"
                >
                  {{ t('profile.totp.enable') }}
                </button>
                <button
                  v-else
                  type="button"
                  class="fx-us__btn"
                  data-testid="user-settings-totp-disable"
                  @click="totpStage = 'disable'"
                >
                  {{ t('profile.totp.disable') }}
                </button>
              </div>

              <div v-else-if="totpStage === 'enroll'" class="fx-us__pane">
                <p class="fx-us__hint">{{ t('profile.totp.scanHint') }}</p>
                <div v-if="totpQr" class="fx-us__qr" data-testid="user-settings-totp-qr" v-html="totpQr" />
                <code v-if="totpSecret" class="fx-us__code">{{ totpSecret }}</code>
                <div v-if="totpRecoveryCodes.length" class="fx-us__recovery">
                  <p class="fx-us__label">{{ t('profile.totp.recoveryTitle') }}</p>
                  <p class="fx-us__hint">{{ t('profile.totp.recoveryHint') }}</p>
                  <ul class="fx-us__recovery-list">
                    <li v-for="c in totpRecoveryCodes" :key="c">{{ c }}</li>
                  </ul>
                </div>
                <label class="fx-us__field">
                  <span class="fx-us__label">{{ t('profile.totp.code') }}</span>
                  <input
                    v-model="totpCode"
                    class="fx-us__input"
                    inputmode="numeric"
                    autocomplete="one-time-code"
                  />
                </label>
                <div class="fx-us__actions">
                  <button type="button" class="fx-us__btn fx-us__btn--quiet" @click="resetTotp">
                    {{ t('common.cancel') }}
                  </button>
                  <button
                    type="button"
                    class="fx-us__btn fx-us__btn--primary"
                    :disabled="totpBusy"
                    @click="verifyTotp"
                  >
                    {{ t('common.confirm') }}
                  </button>
                </div>
              </div>

              <div v-else class="fx-us__pane">
                <label v-if="totpAsksPassword" class="fx-us__field">
                  <span class="fx-us__label">{{ t('common.currentPassword') }}</span>
                  <input
                    v-model="totpPassword"
                    type="password"
                    class="fx-us__input"
                    autocomplete="current-password"
                    data-testid="user-settings-totp-password"
                  />
                </label>
                <label class="fx-us__field">
                  <span class="fx-us__label">{{ t('profile.totp.code') }}</span>
                  <input
                    v-model="totpCode"
                    class="fx-us__input"
                    autocapitalize="characters"
                    spellcheck="false"
                    autocomplete="one-time-code"
                    aria-describedby="user-settings-totp-code-hint"
                    data-testid="user-settings-totp-code"
                  />
                  <span id="user-settings-totp-code-hint" class="fx-us__hint">{{ t('profile.totp.codeOrRecovery') }}</span>
                </label>
                <div class="fx-us__actions">
                  <button type="button" class="fx-us__btn fx-us__btn--quiet" @click="resetTotp">
                    {{ t('common.cancel') }}
                  </button>
                  <button
                    type="button"
                    class="fx-us__btn fx-us__btn--danger"
                    :disabled="totpBusy"
                    data-testid="user-settings-totp-disable-confirm"
                    @click="disableTotp"
                  >
                    {{ t('common.confirm') }}
                  </button>
                </div>
              </div>
            </div>

            <!-- ⚠ No "Active sessions" block. There is no endpoint that lists
                 or revokes a session; drawing "2 sessions" would be a number
                 with nothing behind it. -->
          </section>
          <!-- ── AI assistant (task #269) ─────────────── -->
          <!-- The state as the server says it, who reads what the person
               writes, how long it is kept, their one choice, and their
               history - gone with one confirmed click. -->
          <section
            v-else-if="section === 'uploaders'"
            class="fx-us__pane"
            data-testid="user-settings-uploaders"
          >
            <UploadersPanel :host="host" />
          </section>
          <section v-else-if="section === 'devices'" class="fx-us__pane" data-testid="user-settings-devices">
            <DevicesPanel :host="host" />
          </section>

          <section v-else-if="section === 'import' && importsApi" class="fx-us__pane" data-testid="user-settings-import">
            <ImportPanel
              :client="importsApi"
              :locale="host.locale"
              :theme="host.mode.get()"
              :error-text="(err: unknown, fallback: string) => host.errorText(err, fallback)"
            />
          </section>

          <section v-else-if="section === 'rules' && rulesApi" class="fx-us__pane" data-testid="user-settings-rules">
            <RulesPanel
              :client="rulesApi"
              :locale="host.locale"
              :theme="host.mode.get()"
              :error-text="(err: unknown, fallback: string) => host.errorText(err, fallback)"
            />
          </section>

          <section v-else class="fx-us__pane" data-testid="user-settings-ai">
            <p class="fx-us__ai-state" data-testid="user-settings-ai-state">{{ t(assistantStateKey) }}</p>
            <div v-if="assistantProvider" class="fx-us__field">
              <span class="fx-us__label">{{ t('userSettings.ai.provider') }}</span>
              <span class="fx-us__hint" data-testid="user-settings-ai-provider">{{ assistantProvider }}</span>
              <span class="fx-us__hint">{{ t('userSettings.ai.providerHint') }}</span>
            </div>
            <div v-if="assistantMe" class="fx-us__switch-row">
              <button
                type="button"
                role="switch"
                class="fx-us__switch"
                :class="{ 'is-on': assistantMe.prefs.confirm_all }"
                :aria-checked="assistantMe.prefs.confirm_all"
                :disabled="assistantBusy || host.demoReadOnly"
                data-testid="user-settings-ai-confirm-all"
                @click="setConfirmAll(!assistantMe.prefs.confirm_all)"
              >
                <span class="fx-us__switch-knob" />
              </button>
              <div class="fx-us__switch-text">
                <span class="fx-us__label">{{ t('userSettings.ai.confirmAll') }}</span>
                <span class="fx-us__hint">{{ t('userSettings.ai.confirmAllHint') }}</span>
              </div>
            </div>
            <div v-if="host.api.clearAssistantHistory" class="fx-us__field">
              <span class="fx-us__label">{{ t('userSettings.ai.history') }}</span>
              <span v-if="assistantMe" class="fx-us__hint">{{ t('userSettings.ai.retention', { count: assistantMe.retention_days }) }}</span>
              <div>
                <button
                  type="button"
                  class="fe-btn"
                  :class="{ 'fe-btn--danger': assistantConfirmClear }"
                  :disabled="assistantBusy || host.demoReadOnly"
                  data-testid="user-settings-ai-clear"
                  @click="clearAssistantHistory"
                >
                  {{ assistantConfirmClear ? t('userSettings.ai.clearConfirm') : t('userSettings.ai.clear') }}
                </button>
              </div>
            </div>
          </section>
        </div>

        <footer class="fx-us__foot">
          <!-- ⚠ Only Profile carries a Save, so only Profile carries a
               Cancel: on that tab, closing really does drop what you typed.
               Preferences and Notifications apply on the click that made
               them — a staged "Save changes" over controls that have visibly
               already taken effect is a lie about what the button does — so
               those tabs get the sentence that says so, and one way out. -->
          <span v-if="!profileSaveVisible" class="fx-us__foot-note">
            {{ t(`userSettings.footNote.${section}`) }}
          </span>
          <button type="button" class="fx-us__btn fx-us__btn--quiet" @click="close">
            {{ profileSaveVisible ? t('common.cancel') : t('common.close') }}
          </button>
          <button
            v-if="profileSaveVisible"
            type="button"
            class="fx-us__btn fx-us__btn--primary"
            :disabled="savingProfile || profileInvalid"
            data-testid="user-settings-save-profile"
            @click="saveProfile"
          >
            {{ savingProfile ? t('common.saving') : t('userSettings.saveChanges') }}
          </button>
        </footer>
      </div>
    </div>
  </Modal>
  <!-- The keyboard shortcuts' editor, over this dialog (Preferences → This
       device → Keyboard shortcuts). A sibling of the Modal above, not inside
       its card: the two backdrops are the same layer, so the later one in the
       document is in front, and the modal stack hands it Escape and the focus
       trap until it closes. -->
  <ShortcutSettings
    :open="shortcutsOpen"
    :locale="currentLocale"
    :theme="theme"
    @close="shortcutsOpen = false"
  />
</template>

<style>
/* ⚠ NOT scoped — no scoped style block anywhere in this package (the
   web-component build compiles the markup from source and its CSS from the
   prebuilt bundle, so the two hashes never meet: web/tests/api/
   scopedStyles.test.ts). Every class here is `fx-us`-prefixed. */
/* Only declared --fe-* tokens (packages/core/src/styles/variables.css): a raw
   value here cannot be reached by a theme, and the heights and the type scale
   are the shell's measured ones — 28/34/40px controls, 12/12.5/13px text. */

/* The frame is core's Modal (bare) — see the template. The tint is this
   dialog's own, as it was on the native <dialog>'s ::backdrop. `:has`, the
   way base.css already tunes the search dialog's frame (a class handed to
   Modal does not reach its backdrop: Modal's root is a <transition>). */
.fe-modal__backdrop:has(> .fe-modal__card--bare > .fe-modal__body > .fx-us) {
  background: rgba(17, 24, 39, 0.55);
}

/* `.fe` brings the palette, the font and the 13px base; the sizing is this
   dialog's own.

   A GRID, not a row of two columns: the head spans the whole width and the
   rail starts under it. The rail used to begin at the very top with a
   "SETTINGS" caption of its own while the title and the close button sat
   inside the right-hand pane — two dialogs standing side by side rather than
   one dialog with a rail.

   ⚠ `.fe.fx-us`, not `.fx-us`: the root also carries `.fe` for the palette,
   and base.css's `.fe` (display:flex, height:100%, min-height:420px, a
   border) comes AFTER this block in the package's one stylesheet. At equal
   weight the later rule won — the rail stretched across the top and the pane
   fell under it, on the web page as well as in the desktop app (measured
   2026-09-27, the day the dialog moved here from web/src, whose own
   stylesheet used to load after core's). */
.fe.fx-us {
  display: grid;
  /* 224, not 208: at 208 the assistant row's label truncated to
     "AI assist…" - a rail item whose own name is cut is worse than the extra
     16px. */
  grid-template-columns: 224px minmax(0, 1fr);
  grid-template-rows: auto minmax(0, 1fr);
  width: min(800px, calc(100vw - 32px));
  height: min(620px, calc(100vh - 32px - var(--fe-overlay-top, 0px)));
  min-height: 0;
  border-radius: var(--fe-radius-lg);
  box-shadow: var(--fe-shadow);
  overflow: hidden;
}

/* ── rail ─────────────────────────────────────────────────────────── */
.fx-us__rail {
  grid-column: 1;
  grid-row: 2;
  display: flex;
  flex-direction: column;
  gap: var(--fe-gap-xs);
  padding: var(--fe-gap) var(--fe-gap-sm);
  background: var(--fe-bg-elev);
  border-inline-end: 1px solid var(--fe-border);
  overflow-y: auto;
}
.fx-us__rail-item {
  display: flex;
  align-items: center;
  gap: var(--fe-gap-sm);
  height: var(--fe-h-md);
  padding: 0 var(--fe-gap);
  border: 0;
  border-radius: var(--fe-radius-md);
  background: transparent;
  color: var(--fe-text);
  font: inherit;
  font-size: var(--fe-text-md);
  font-weight: 500;
  text-align: start;
  /* The host's own rules reach this dialog (it lives in the host's document):
     the desktop window centres every <button>'s content. */
  justify-content: flex-start;
  cursor: pointer;
}
.fx-us__rail-item:hover {
  background: var(--fe-bg-hover);
}
.fx-us__rail-item.is-active {
  background: var(--fe-primary-soft);
  color: var(--fe-primary);
}
.fx-us__rail-icon {
  width: 16px;
  height: 16px;
  flex: 0 0 auto;
}
.fx-us__rail-label {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* ── pane ─────────────────────────────────────────────────────────── */
.fx-us__main {
  grid-column: 2;
  grid-row: 2;
  display: flex;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
}
.fx-us__head {
  grid-column: 1 / -1;
  grid-row: 1;
  display: flex;
  align-items: center;
  gap: var(--fe-gap);
  padding: var(--fe-gap-lg);
  border-bottom: 1px solid var(--fe-border);
  background: var(--fe-bg);
}
.fx-us__head-avatar {
  flex: 0 0 auto;
  width: 40px;
  height: 40px;
  border-radius: 999px;
  object-fit: cover;
}
.fx-us__head-avatar--initial {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--fe-primary-soft);
  color: var(--fe-primary);
  font-size: var(--fe-text-md);
  font-weight: 600;
  text-transform: uppercase;
}
.fx-us__head-text {
  min-width: 0;
  flex: 1 1 auto;
}
/* The version sits between the heading and the close button and never pushes
   either: it keeps its own width, and the heading is what gives way. */
.fx-us__version {
  flex: 0 0 auto;
}
.fx-us__title {
  margin: 0;
  font-size: 16px;
  font-weight: 600;
  line-height: 1.25;
  color: var(--fe-text);
  /* ⚠ The desktop window's own `h2` is an upper-case caption; a host's
     heading rule must not turn this dialog's title into one. */
  text-transform: none;
  letter-spacing: normal;
}
/* The pane's own heading — which section you are in, under the dialog's. */
.fx-us__panehead {
  margin-bottom: var(--fe-gap-lg);
}
.fx-us__panetitle {
  margin: 0;
  font-size: var(--fe-text-md);
  font-weight: 600;
  color: var(--fe-text);
}
.fx-us__subtitle {
  margin: 2px 0 0;
  font-size: var(--fe-text-xs);
  color: var(--fe-text-muted);
}
.fx-us__icon-btn {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: var(--fe-h-sm);
  height: var(--fe-h-sm);
  border: 0;
  border-radius: var(--fe-radius-md);
  background: transparent;
  color: var(--fe-text-muted);
  cursor: pointer;
}
.fx-us__icon-btn:hover {
  background: var(--fe-bg-hover);
}
.fx-us__body {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  padding: var(--fe-gap-lg);
}
.fx-us__pane {
  display: flex;
  flex-direction: column;
  gap: var(--fe-gap-lg);
}
.fx-us__grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--fe-gap);
}
/* On a phone the rail stops being a rail and becomes a scrolling row of
   chips under the head; the pane takes the rest. Measured at 390: five items
   do not fit across, so the row scrolls sideways rather than wrapping into
   three lines of buttons above a two-line pane. */
@media (max-width: 640px) {
  .fe.fx-us {
    grid-template-columns: minmax(0, 1fr);
    grid-template-rows: auto auto minmax(0, 1fr);
  }
  .fx-us__head {
    grid-column: 1;
    grid-row: 1;
    padding: var(--fe-gap);
  }
  .fx-us__rail {
    grid-column: 1;
    grid-row: 2;
    flex-direction: row;
    gap: var(--fe-gap-xs);
    padding: var(--fe-gap-sm);
    border-inline-end: 0;
    border-bottom: 1px solid var(--fe-border);
    overflow-x: auto;
    overflow-y: hidden;
  }
  .fx-us__rail-item {
    flex: 0 0 auto;
  }
  .fx-us__main {
    grid-column: 1;
    grid-row: 3;
  }
  .fx-us__body {
    padding: var(--fe-gap);
  }
  .fx-us__grid {
    grid-template-columns: minmax(0, 1fr);
  }
  /* The identity row wraps instead of squeezing the e-mail to three letters:
     picture and name on one line, the button under them. */
  .fx-us__identity {
    flex-wrap: wrap;
  }
  .fx-us__identity-text {
    flex: 1 1 60%;
  }
  .fx-us__identity-change {
    margin-inline-start: 0;
  }
  .fx-us__foot {
    padding: var(--fe-gap-sm) var(--fe-gap);
  }
}

/* ── controls ─────────────────────────────────────────────────────── */

/* A titled cluster of related fields. Appearance uses it to say out loud that
   the mode strip and the palette grid are two answers to ONE question
   ("how should this look") rather than two unrelated switches that happen to
   sit together. */
.fx-us__group {
  display: flex;
  flex-direction: column;
  gap: var(--fe-gap);
  padding: var(--fe-gap);
  border: 1px solid var(--fe-border);
  border-radius: var(--fe-radius);
  background: var(--fe-bg-elev);
  min-width: 0;
}
/* The two parts of Preferences and of Notifications (task #258): what the
   account keeps and what this device keeps. A heading and a line that says
   where the rows under it are saved; a rule between the two parts. */
.fx-us__part {
  display: flex;
  flex-direction: column;
  gap: var(--fe-gap-lg);
  min-width: 0;
}
.fx-us__part + .fx-us__part {
  padding-block-start: var(--fe-gap-lg);
  border-block-start: 1px solid var(--fe-border);
}
.fx-us__part-head {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.fx-us__part-title {
  margin: 0;
  font-size: var(--fe-text-sm);
  font-weight: 700;
  color: var(--fe-text);
}
.fx-us__inline {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--fe-gap);
}
.fx-us__group-title {
  font-size: var(--fe-text-xs);
  font-weight: 700;
  letter-spacing: 0.04em;
  text-transform: uppercase;
  color: var(--fe-text-muted);
}


.fx-us__field {
  display: flex;
  flex-direction: column;
  gap: var(--fe-gap-xs);
  min-width: 0;
}
.fx-us__label {
  font-size: var(--fe-text-sm);
  font-weight: 500;
  color: var(--fe-text);
}
.fx-us__hint {
  font-size: var(--fe-text-xs);
  font-weight: 400;
  color: var(--fe-text-muted);
}
.fx-us__hint--bad {
  color: var(--fe-danger);
}
/* The default folder view's three rows sit under ONE heading, so their own
   labels step down a size rather than reading as three separate settings. */
.fx-us__label--sub {
  margin-top: var(--fe-gap-xs);
  font-size: var(--fe-text-xs);
  color: var(--fe-text-muted);
}
/* An inline action inside a hint ("Reset them", "Forget them all"): a link,
   not a button — the hint is the sentence and this is its verb. */
.fx-us__link {
  padding: 0;
  border: 0;
  background: none;
  color: var(--fe-primary);
  font: inherit;
  text-decoration: underline;
  cursor: pointer;
}
.fx-us__required {
  color: var(--fe-danger);
}
.fx-us__input.is-invalid {
  border-color: var(--fe-danger);
}
.fx-us__note-text {
  margin: 0;
}
.fx-us__note-text + .fx-us__actions {
  margin-top: var(--fe-gap-sm);
}
.fx-us__note {
  margin: 0;
  padding: var(--fe-gap-sm) var(--fe-gap);
  border: 1px solid var(--fe-border);
  border-radius: var(--fe-radius);
  background: var(--fe-bg-elev);
  font-size: var(--fe-text-xs);
  color: var(--fe-text-muted);
}
/* Default apps (0.50): one card per kind the person chose an app for. */
.fx-us__apps {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 0.625rem;
}
.fx-us__app {
  border: 1px solid var(--fe-border);
  border-radius: 0.5rem;
  padding: 0.625rem 0.75rem;
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
}
.fx-us__app.is-gone {
  border-color: var(--fe-warning, #d97706);
}
.fx-us__app-head {
  display: flex;
  align-items: center;
  gap: 0.625rem;
  min-width: 0;
}
.fx-us__app-kind {
  font-family: var(--fe-font-mono, ui-monospace, monospace);
  font-weight: 600;
  color: var(--fe-text);
}
.fx-us__app-name {
  flex: 1 1 auto;
  min-width: 0;
  overflow-wrap: anywhere;
  color: var(--fe-text);
}
.fx-us__app.is-gone .fx-us__app-name {
  text-decoration: line-through;
  color: var(--fe-text-muted);
}
.fx-us__app-gone {
  margin: 0;
  font-size: 0.8125rem;
  color: var(--fe-text);
}
.fx-us__apps-empty {
  margin: 0;
  color: var(--fe-text-muted);
}
.fx-us__apps-foot {
  display: flex;
  justify-content: flex-end;
}
.fx-us__readout {
  margin: 0;
  font-size: var(--fe-text-sm);
  color: var(--fe-text-muted);
}
/* The install row's one button, at its own width rather than the group's. */
.fx-us__install-foot {
  display: flex;
}

/* Desktop-app downloads. The ROWS are drawn in this pane's own idiom rather
   than borrowed from the reminder's stylesheet — a scoped style cannot cross
   components anyway, and the two live in different furniture. What is shared
   is the thing that would actually rot if it were copied: which file, what it
   does, how big it is (`useDesktopDownloads`). */
.fx-us__dl-list {
  display: flex;
  flex-direction: column;
  gap: var(--fe-gap-xs);
  min-width: 0;
}
.fx-us__dl {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: var(--fe-gap-sm) var(--fe-gap);
  border: 1px solid var(--fe-border);
  border-radius: var(--fe-radius);
  background: var(--fe-bg);
  min-width: 0;
}
.fx-us__dl:hover {
  border-color: var(--fe-primary);
}
.fx-us__dl-main {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--fe-gap-sm);
  text-decoration: none;
  min-width: 0;
}
/* The other processor's file: small, under the row's hint, plainly a link. */
.fx-us__dl-other {
  align-self: flex-start;
  font-size: var(--fe-text-xs);
  color: var(--fe-text-muted);
  text-decoration: underline;
}
.fx-us__dl-other:hover {
  color: var(--fe-text);
}
.fx-us__dl-text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.fx-us__dl-arrow {
  flex: 0 0 auto;
  color: var(--fe-primary);
}
.fx-us__dl-all {
  font-size: var(--fe-text-xs);
  color: var(--fe-text-muted);
  text-decoration: underline;
}
.fx-us__dl-all:hover {
  color: var(--fe-text);
}
.fx-us__input {
  height: var(--fe-h-md);
  padding: 0 10px;
  border: 1px solid var(--fe-border);
  border-radius: var(--fe-radius);
  background: var(--fe-bg);
  color: var(--fe-text);
  font: inherit;
  font-size: var(--fe-text-sm);
  width: 100%;
}


.fx-us__input:focus {
  outline: none;
  border-color: var(--fe-primary);
}
/* The time-zone combobox is core's TimeZonePicker and carries its own
   stylesheet (.fe-tzpick*), shared with the embed's dialog. */

.fx-us__input:disabled {
  background: var(--fe-bg-elev);
  color: var(--fe-text-muted);
}
select.fx-us__input {
  padding-inline-end: 6px;
}
.fx-us__btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: var(--fe-gap-xs);
  height: var(--fe-h-md);
  padding: 0 var(--fe-gap);
  border: 1px solid var(--fe-border-strong);
  border-radius: var(--fe-radius);
  background: var(--fe-bg);
  color: var(--fe-text);
  font: inherit;
  font-size: var(--fe-text-sm);
  font-weight: 500;
  cursor: pointer;
  white-space: nowrap;
}
.fx-us__btn:hover:not(:disabled) {
  background: var(--fe-bg-hover);
}
.fx-us__btn:disabled {
  opacity: 0.55;
  cursor: not-allowed;
}
.fx-us__btn--sm {
  height: var(--fe-h-sm);
  padding: 0 var(--fe-gap-sm);
  font-size: var(--fe-text-xs);
}
.fx-us__btn--quiet {
  border-color: transparent;
  background: transparent;
  color: var(--fe-text-muted);
}
.fx-us__btn--primary {
  border-color: var(--fe-primary);
  background: var(--fe-primary);
  color: var(--fe-text-on-primary);
}
.fx-us__btn--primary:hover:not(:disabled) {
  background: var(--fe-primary-hover);
}
.fx-us__btn--danger {
  border-color: var(--fe-danger);
  background: var(--fe-danger);
  color: var(--fe-text-on-primary);
}
.fx-us__actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--fe-gap-sm);
}
.fx-us__file {
  display: none;
}

/* ── segmented (theme) ────────────────────────────────────────────── */
.fx-us__segmented {
  display: inline-flex;
  align-self: flex-start;
  border: 1px solid var(--fe-border);
  border-radius: var(--fe-radius);
  overflow: hidden;
}
.fx-us__seg {
  height: var(--fe-h-md);
  padding: 0 var(--fe-gap);
  border: 0;
  border-inline-end: 1px solid var(--fe-border);
  background: var(--fe-bg);
  color: var(--fe-text-muted);
  font: inherit;
  font-size: var(--fe-text-sm);
  font-weight: 500;
  cursor: pointer;
}
.fx-us__seg:last-child {
  border-inline-end: 0;
}
.fx-us__seg:hover {
  background: var(--fe-bg-hover);
}
.fx-us__seg.is-active {
  background: var(--fe-primary-soft);
  color: var(--fe-primary);
}

/* ── switch ───────────────────────────────────────────────────────── */
.fx-us__switch-row {
  display: flex;
  align-items: flex-start;
  gap: var(--fe-gap);
}
.fx-us__switch {
  flex: 0 0 auto;
  position: relative;
  width: 34px;
  height: 20px;
  margin-top: 1px;
  padding: 0;
  border: 0;
  border-radius: 999px;
  background: var(--fe-border-strong);
  cursor: pointer;
  transition: background 120ms ease;
}
.fx-us__switch.is-on {
  background: var(--fe-primary);
}
.fx-us__switch:disabled {
  opacity: 0.55;
  cursor: not-allowed;
}
.fx-us__switch-knob {
  position: absolute;
  top: 2px;
  inset-inline-start: 2px;
  width: 16px;
  height: 16px;
  border-radius: 999px;
  background: var(--fe-bg);
  transition: transform 120ms ease;
}
.fx-us__switch.is-on .fx-us__switch-knob {
  /* ⚠ RTL: toward "on" = toward the inline end (--filex-dir-x, core base.css). */
  transform: translateX(calc(14px * var(--filex-dir-x, 1)));
}
.fx-us__switch-text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.fx-us__event-label {
  font-size: var(--fe-text-sm);
  color: var(--fe-text);
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
/* An event whose service is off: greyed, with the reason under it (the
   administrator's view — everybody else is not offered it). */
.fx-us__switch-row.is-off .fx-us__event-label {
  color: var(--fe-text-muted);
}
.fx-us__event-off {
  font-size: var(--fe-text-xs);
  color: var(--fe-text-muted);
}
.fx-us__events {
  display: flex;
  flex-direction: column;
  gap: var(--fe-gap-sm);
  margin-top: var(--fe-gap-xs);
}
/* The digest's urgent switch, at the inline end of an event's row. */
.fx-us__urgent {
  display: inline-flex;
  align-items: center;
  gap: var(--fe-gap-xs);
  margin-inline-start: auto;
  flex: 0 0 auto;
}
.fx-us__urgent-label {
  font-size: var(--fe-text-xs);
  color: var(--fe-text-muted);
}
/* Where a row has no mute switch (the administrator alerts), the space of one,
   so the labels line up. */
.fx-us__switch-spacer {
  flex: 0 0 auto;
  width: 34px;
}

/* ── push devices (#191) ──────────────────────────────────────────── */
/* A list, not a table: a name, when it was added and one action per row. */
.fx-us__devices {
  display: flex;
  flex-direction: column;
  gap: var(--fe-gap-xs);
  margin-top: var(--fe-gap-sm);
}
.fx-us__device-list {
  display: flex;
  flex-direction: column;
  gap: var(--fe-gap-xs);
  margin: 0;
  padding: 0;
  list-style: none;
}
.fx-us__device {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--fe-gap-sm);
  padding: var(--fe-gap-xs) var(--fe-gap-sm);
  border: 1px solid var(--fe-border);
  border-radius: var(--fe-radius-sm);
}
.fx-us__device-text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  flex: 1 1 10rem;
  min-width: 0;
}
.fx-us__device-name {
  font-size: var(--fe-text-sm);
  color: var(--fe-text);
  overflow-wrap: anywhere;
}

/* ── chips ────────────────────────────────────────────────────────── */
.fx-us__chips {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--fe-gap-sm);
  margin-top: var(--fe-gap-xs);
}
.fx-us__chip {
  display: inline-flex;
  align-items: center;
  height: 22px;
  padding: 0 var(--fe-gap-sm);
  border: 1px solid var(--fe-border);
  border-radius: var(--fe-radius-sm);
  background: var(--fe-bg-elev);
  color: var(--fe-text-muted);
  font-size: var(--fe-text-xs);
  white-space: nowrap;
}
.fx-us__chip--ok {
  border-color: var(--fe-keep-ok);
  color: var(--fe-keep-ok);
}
.fx-us__chip--bad {
  border-color: var(--fe-danger);
  color: var(--fe-danger);
}

/* ── identity row ─────────────────────────────────────────────────── */
/* Picture, who you are, whether you are an admin — and the one button that
   changes the picture, pushed to the far edge so the row reads left-to-right
   as a statement with an action at the end of it. */
.fx-us__identity {
  display: flex;
  align-items: center;
  gap: var(--fe-gap);
}
.fx-us__identity-text {
  flex: 1 1 auto;
  min-width: 0;
}
.fx-us__identity-name {
  display: flex;
  align-items: center;
  gap: var(--fe-gap-sm);
  margin: 0;
  font-size: var(--fe-text-md);
  font-weight: 600;
  color: var(--fe-text);
}
.fx-us__identity-who {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.fx-us__identity-sub {
  margin: 3px 0 0;
  font-size: var(--fe-text-xs);
  color: var(--fe-text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.fx-us__badge {
  flex: 0 0 auto;
  padding: 0 8px;
  border-radius: 999px;
  background: var(--fe-primary-soft);
  color: var(--fe-primary);
  font-size: var(--fe-text-xs);
  font-weight: 600;
  line-height: 20px;
}
.fx-us__identity-change {
  margin-inline-start: auto;
}

/* ── the assistant pane ───────────────────────────────────────────── */
.fx-us__ai-state {
  margin: 0;
  padding: var(--fe-gap-sm) var(--fe-gap);
  border: 1px solid var(--fe-border);
  border-radius: var(--fe-radius-md);
  background: var(--fe-bg-elev);
  font-size: var(--fe-text-sm);
  color: var(--fe-text);
}

/* ── avatar ───────────────────────────────────────────────────────── */
.fx-us__avatar-row {
  display: flex;
  align-items: center;
  gap: var(--fe-gap-sm);
}
.fx-us__avatar {
  width: 48px;
  height: 48px;
  border-radius: 999px;
  border: 1px solid var(--fe-border);
  object-fit: cover;
}
.fx-us__avatar--initial {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--fe-bg-elev);
  color: var(--fe-text-muted);
  font-size: 18px;
  font-weight: 600;
}

/* ── TOTP ─────────────────────────────────────────────────────────── */
.fx-us__qr {
  align-self: flex-start;
  padding: var(--fe-gap-sm);
  border: 1px solid var(--fe-border);
  border-radius: var(--fe-radius);
  background: #ffffff;
}
.fx-us__qr svg {
  width: 148px;
  height: 148px;
  display: block;
}
.fx-us__code {
  align-self: flex-start;
  padding: 6px var(--fe-gap-sm);
  border: 1px solid var(--fe-border);
  border-radius: var(--fe-radius-sm);
  background: var(--fe-bg-elev);
  font-family: var(--fe-font-mono);
  font-size: var(--fe-text-xs);
  user-select: all;
}
.fx-us__recovery {
  display: flex;
  flex-direction: column;
  gap: var(--fe-gap-xs);
  padding: var(--fe-gap);
  border: 1px solid var(--fe-border-strong);
  border-radius: var(--fe-radius);
  background: var(--fe-bg-elev);
}
.fx-us__recovery-list {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 2px var(--fe-gap);
  margin: 0;
  padding: 0;
  list-style: none;
  font-family: var(--fe-font-mono);
  font-size: var(--fe-text-xs);
  user-select: all;
}

/* ── footer ───────────────────────────────────────────────────────── */
.fx-us__foot {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: var(--fe-gap-sm);
  padding: var(--fe-gap) var(--fe-gap-lg);
  border-top: 1px solid var(--fe-border);
  background: var(--fe-bg);
}
.fx-us__foot-note {
  flex: 1 1 auto;
  min-width: 0;
  font-size: var(--fe-text-xs);
  color: var(--fe-text-muted);
}
</style>
