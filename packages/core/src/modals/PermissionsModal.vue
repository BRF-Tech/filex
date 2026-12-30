<script setup lang="ts">
/**
 * Access modal — "Share / Permissions", the popup behind the explorer's
 * `access` action.
 *
 * gorunum:v2-share — the LOOK changed, the capabilities did not.
 *
 * It used to open as three peer tabs (People · Link · Request files), each a
 * grid of controls competing for the first glance. Nine times in ten the
 * person who opened it wants one thing: turn the link on and copy it. So the
 * dialog now leads with exactly that — one switch, one plain sentence saying
 * who can open the item right now, and the link with its Copy button — and
 * everything else sits underneath in a **named** second tier:
 *
 *   · "Bağlantı seçenekleri" — PIN, expiry, download cap, the one-line curl,
 *     e-mail delivery, the OS share sheet, and every existing download link.
 *   · "Erişimi olanlar"      — the per-user/per-group grants (owner only).
 *   · "Dosya İste"           — the inbound drop link (folders only).
 *
 * ⚠ Second tier, not "Advanced": each section says what is in it and carries a
 * one-glance summary of its own state ("PIN · 7 gün · 3 indirme"), because a
 * control nobody can find is a control that does not exist. `initialTab` still
 * decides which section opens with the dialog, so "Request files" still lands
 * on the drop link.
 *
 * ⚠ No `<style>` block: the CSS lives in `styles/base.css`
 * (`gorunum:v2-share`). A scoped style block here is silently dropped in the
 * web-component build — see web/tests/api/scopedStyles.test.ts.
 */
import { ref, onMounted, onBeforeUnmount, computed, inject, watch } from 'vue';
import type { FileApi, Grant, GroupSuggestion, UserSuggestion } from '../composables/useFileApi';
import type { ShareDownloadCommand, ShareInfo } from '../types/FileNode';
import {
  STOCK_EXPIRY_DAYS,
  clampExpiryOptions,
  defaultExpiryDays,
  shareDetailLine,
  ttlCeilingHint,
  validUntilLine,
} from '../lib/shareTtl';
import { EXPLORER_CLOCK } from '../lib/timezone';
import { resolveLocale } from '../locales/resolve';
import { localeTag, useLocale } from '../composables/useLocale';
import { personInitial, personName } from '../lib/personName';
import { splitList } from '../lib/listInput';
import { serverWords } from '../lib/errorWords';
import { actionIconSvg } from '../lib/actionIcons';
import { fileIconTile } from '../lib/fileIcons';
import { gateOnService } from '../lib/serviceGate';
import { ALL_SHARING, type SharingHeld } from '../lib/sharingHeld';
import { isStorageRootPath, sharingAtTarget } from '../lib/storageRoot';
import { displayLink, linkTokenOf } from '../lib/shortLink';
import { useShortLinks } from '../composables/useShortLinks';
import ShortLinkCode from '../components/ShortLinkCode.vue';
import ChoiceSelect, { type SelectOption } from '../components/ChoiceSelect.vue';
import { availableLocales } from '../lib/uiLocales';
import ChoiceButtons, { type ChoiceOption } from '../components/ChoiceButtons.vue';

const props = defineProps<{
  api: FileApi;
  path: string; // adapter://rel of the target item
  isDir?: boolean; // folder → the "Request files" section and the curl's zip; the server decides a grant's kind
  locale?: string;
  /** THIS person's ceiling on a new link's life in days
   *  (capabilities.share_link_max_days: the install's ceiling or their
   *  permission rules, whichever is shorter). undefined/0 = no ceiling. The
   *  expiry choices are derived from it. */
  shareMaxTtlDays?: number;
  /**
   * surucu:d1 — which part of the dialog the caller wants opened. Absent =
   * 'perms', the behaviour every existing caller has.
   *
   * The drive shell's "Request files" needs 'drop': the file-drop link lives
   * in this dialog, and a menu entry that opened it anywhere else would be a
   * menu entry that lied about what it does.
   *
   * ⚠ A hint, not a lock: `load()` still falls back to the link tier when the
   * caller turns out not to be an owner, because the grants section is not
   * theirs to see.
   */
  initialTab?: 'perms' | 'share' | 'drop';
  /**
   * Can outgoing mail be sent right now (`capabilities.mail.ready`)? `false`
   * only when the server SAID so — absent (an older server) keeps the "Send
   * by email" rows exactly as they were.
   */
  mailReady?: boolean;
  /** Could this person set mail up (`capabilities.caller_admin`)? */
  canConfigure?: boolean;
  /**
   * The caller's level on this item, when the host already knows it (the
   * listing row's `perm`). Anything below `owner` cannot read the grant list,
   * so the dialog does not ask: it used to send the request anyway, swallow
   * the 403 and quietly draw no people section — a question the host had
   * already answered, asked again on every open. Absent = ask.
   */
  perm?: string;
  /**
   * Which kinds of sharing the account may use on this item
   * (lib/sharingHeld): a public link (`share.links`), a file request
   * (`share.upload_links`) and access for people (`share.users`). A section
   * the account may not use is not drawn — the link switch and its options,
   * the "Request files" section, the people section — so no button here makes
   * something the server refuses. Absent = all three: the server decides.
   */
  sharing?: SharingHeld;
  /**
   * "Get short link" (filex 0.60, `capabilities.short_links.available`): an
   * app holding the link-shortener role runs and this person may use it.
   * `true` only when the server SAID so; absent = not offered.
   */
  shortLinks?: boolean;
  /**
   * #630 - the end-to-end encrypted folder the item is (in), by name. Taking
   * somebody's access away stops the server from handing them its files, not
   * the password they know from opening a copy: the dialog then offers to
   * replace the folder's key too (`change-key`). Absent: nothing is offered.
   */
  encryptedFolder?: string;
}>();
const emit = defineEmits<{ (e: 'close'): void; (e: 'change-key'): void }>();

/* #117 — the dialog on a storage's ROOT is the whole storage given to people
   and groups: no link, no file request (lib/storageRoot). Decided from the
   path, so every host that opens it there gets the same dialog. */
const atStorageRoot = computed(() => isStorageRootPath(props.path));
const mayShare = computed<SharingHeld>(() => sharingAtTarget(props.path, props.sharing ?? ALL_SHARING));

/**
 * "Send by email", when mail cannot be sent — the owner's rule for a missing
 * service (2026-09-21, lib/serviceGate): an administrator sees the row greyed
 * with where to set mail up; everybody else is not offered it. It used to be
 * offered to everyone and answer only after the click.
 */
const mailMissing = computed(() => props.mailReady === false);
const mailRowShown = computed(() => !mailMissing.value || props.canConfigure === true);

const localeCode = computed(() => resolveLocale(props.locale));
const { t } = useLocale(() => localeCode.value);

// Split adapter://rel for a friendlier path chip.
const pathParts = computed(() => {
  const m = /^([^:]+):\/\/(.*)$/.exec(props.path);
  const adapter = m ? m[1] : '';
  const rel = m ? m[2] : props.path;
  const segs = rel.split('/').filter(Boolean);
  return { adapter, name: segs.length ? segs[segs.length - 1] : adapter, rel };
});
// The type tile beside the title — the same badge the listing draws, so the
// dialog is visibly about the row the user right-clicked.
const titleTile = computed(() => {
  // A storage root is drawn as the storage it is, the tile its row has.
  if (atStorageRoot.value) return fileIconTile({ type: 'dir', mime_type: 'inode/storage' });
  const name = pathParts.value.name;
  const dot = name.lastIndexOf('.');
  return fileIconTile({
    type: props.isDir ? 'dir' : 'file',
    extension: !props.isDir && dot > 0 ? name.slice(dot + 1) : '',
  });
});
const dialogTitle = computed(() =>
  atStorageRoot.value
    ? t('access.title_storage', { name: pathParts.value.name })
    : t('access.title', { name: pathParts.value.name }),
);

type Section = 'link' | 'people' | 'drop';
const open = ref<Record<Section, boolean>>({ link: false, people: false, drop: false });
function toggleSection(s: Section) {
  open.value = { ...open.value, [s]: !open.value[s] };
}
const canManage = ref(false); // owner/admin → can see the grants section

// ── permissions state ──
const loading = ref(true);
const err = ref('');
const direct = ref<Grant[]>([]);
const inherited = ref<Grant[]>([]);
const storageRbac = ref(true);
const email = ref('');
const level = ref<'viewer' | 'editor' | 'owner'>('viewer');
const busy = ref(false);
const notice = ref('');
/** Whose access was taken away from an encrypted folder just now. */
const keyOfferFor = ref('');
const noAccount = ref(false);
/* #191 (the maintainers' rule, 2026-10-08): the language a mail to somebody
 * with NO account here is written in - and the language an account opened by
 * an invitation starts in - is the one picked here, else the server's own
 * (FILEX_DEFAULT_LOCALE). The sender's screen language is not a choice for the
 * recipient, so nothing is sent unless somebody picked. An address that IS an
 * account always reads its owner's language, whatever this says. */
const recipientLang = ref('');
const recipientLangChoices = computed<SelectOption[]>(() => [
  { value: '', label: t('access.ui.recipient_lang_server') },
  ...availableLocales().map((o) => ({ value: o.code, label: o.label || o.code })),
]);
function pickRecipientLang(v: unknown) {
  recipientLang.value = typeof v === 'string' ? v : '';
}
const createRole = ref<'user' | 'viewer'>('user');
const inviteResult = ref<{ tempPassword?: string } | null>(null);
const suggestions = ref<UserSuggestion[]>([]);
// Groups (backend internal/group) matching what was typed: sharing with a
// group shares with every member. Offered beside people in the same list.
const groupSuggestions = ref<GroupSuggestion[]>([]);
const showSuggest = ref(false);
let searchTimer: ReturnType<typeof setTimeout> | undefined;

// ⚠ computed, not a plain array: labels built once at setup kept the language
// the dialog was opened in.
const levels = computed<Array<{ v: 'viewer' | 'editor' | 'owner'; l: string; d: string }>>(() => [
  { v: 'viewer', l: t('access.ui.level_viewer'), d: t('access.ui.level_viewer_desc') },
  { v: 'editor', l: t('access.ui.level_editor'), d: t('access.ui.level_editor_desc') },
  { v: 'owner', l: t('access.ui.level_owner'), d: t('access.ui.level_owner_desc') },
]);
function levelLabel(v: string): string {
  return levels.value.find((o) => o.v === v)?.l ?? v;
}
/* The access level: three answers side by side, each saying what it means
   when the pointer rests on it or the keyboard reaches it (the owner,
   2026-10-06: "yan yana düğmeler, üzerine gelince açıklaması yazar"); on a
   touch screen the chosen one's meaning is a line under the strip
   (ChoiceButtons `segmented`, #160). */
const levelChoices = computed<ChoiceOption[]>(() => levels.value.map((o) => ({ value: o.v, label: o.l, help: o.d })));
/* "Create the account as…": two answers beside one button, so a strip. */
const createRoleChoices = computed<ChoiceOption[]>(() => [
  { value: 'user', label: t('access.ui.user') },
  { value: 'viewer', label: t('access.ui.viewer') },
]);

/**
 * Per-item access with RBAC OFF on the storage.
 *
 * ⚠ The add-people form used to work there while a box above it said grants
 * do not apply (QA, 2026-09-21): a form that succeeds at something that has no
 * effect. It is the same case as a missing service (lib/serviceGate): an
 * administrator — who can switch RBAC on — sees the section with the form
 * greyed and where to switch it on; anybody else is not offered the section.
 * Grants that already exist stay listed, so they can still be removed.
 */
const rbacGate = computed(() =>
  storageRbac.value ? {} : gateOnService(false, props.canConfigure === true, t('access.ui.rbac_off_here')),
);
const peopleShown = computed(() => mayShare.value.users && canManage.value && rbacGate.value.hidden !== true);
const addBlocked = computed(() => rbacGate.value.disabled === true);

// ── share state ──
const shares = ref<ShareInfo[]>([]);
const shareBusy = ref(false);
const sharePwd = ref(false);
const shareExpiry = ref(defaultExpiryDays(props.shareMaxTtlDays)); // days; 0 = never
/** A link this dialog just made. `token` names it to the server (share mail,
 *  share sheet); nothing else about it is sent back. `command` is the server's
 *  one-line download commands (share_command.go). */
type MadeLink = {
  token: string;
  url: string;
  pin?: string | null;
  expiresAt?: string | null;
  clamped?: boolean;
  command?: ShareDownloadCommand | null;
};
const shareResult = ref<MadeLink | null>(null);
const shareErr = ref('');
const copied = ref('');
// prefilled recipient when the owner chose "share link" for a no-account email
const shareMailTo = ref('');
const shareMailBusy = ref(false);
const shareMailNotice = ref('');

/**
 * ⚠ `listShares` returns BOTH kinds of link — a download link (`/s/…`) and a
 * file-drop link (`/d/…`) are the same row with a different `kind`. They used
 * to be listed together under "Existing links", which meant an upload link
 * appeared in the download tab and the "link sharing" state could not be read
 * off the list at all. Split at the source: each section owns its own kind.
 *
 * `kind` is absent from the `ShareInfo` type but present on the wire (see
 * backend/internal/api/handlers/share.go), so it is read through a narrow cast
 * rather than by widening a shared type this dialog does not own.
 */
function shareKind(s: ShareInfo): string {
  return (s as ShareInfo & { kind?: string }).kind ?? 'download';
}
const downloadShares = computed(() => shares.value.filter((s) => shareKind(s) !== 'drop'));
const dropShares = computed(() => shares.value.filter((s) => shareKind(s) === 'drop'));

// ⚠ Derived from the server's ceiling, never a fixed list: offering "30 days"
// on a server that keeps links for 7 would show a choice that is not one.
// The same helper drives every surface (see lib/shareTtl.ts).
function expiryLabel(days: number): string {
  return days === 0 ? t('access.ui.never') : t('access.ui.days', { days });
}
const expiryOptions = computed(() => clampExpiryOptions(STOCK_EXPIRY_DAYS, props.shareMaxTtlDays, expiryLabel));
const expiryChoices = computed<SelectOption[]>(() => expiryOptions.value.map((o) => ({ value: o.v, label: o.l })));
const ttlHint = computed(() => ttlCeilingHint(props.shareMaxTtlDays, localeCode.value));
watch(
  () => props.shareMaxTtlDays,
  () => {
    // The ceiling can arrive after mount (capabilities load async): snap a
    // selection the server would not honour back to what it will.
    const allowed = expiryOptions.value.map((o) => o.v);
    if (!allowed.includes(shareExpiry.value)) shareExpiry.value = defaultExpiryDays(props.shareMaxTtlDays);
    if (!allowed.includes(dropExpiry.value)) dropExpiry.value = defaultExpiryDays(props.shareMaxTtlDays);
  },
);

// ⚠ The download cap lived in the old standalone ShareModal and was left
// behind when this panel took over link creation — the server has honoured
// `max_downloads` the whole time, there was simply no way to set it. A select
// rather than a number box: "let this be opened three times" is the whole use
// case, and typing a number to say it is friction.
const shareMaxDl = ref(0); // 0 = unlimited
const maxDlOptions = computed(() => [
  { v: 0, l: t('access.ui.unlimited') },
  ...[1, 3, 5, 10, 25].map((count) => ({ v: count, l: t('access.ui.downloads', { count }) })),
]);
// One notification when the link is first downloaded; off unless asked for.
const shareNotify = ref(false);
const maxDlChoices = computed<SelectOption[]>(() => maxDlOptions.value.map((o) => ({ value: o.v, label: o.l })));

// ⚠ The one-line download command. A share link is regularly made FOR a
// server ("pull this onto the box"), and that reader has no browser. The
// SERVER writes it (`download_command`, handlers/share_command.go): it knows
// a folder's archive is behind `?zip=wait`, that the PIN rides as `?pin=` and
// that an S3-backed install answers with a redirect - this dialog used to
// know all three itself (lib/shareCli), and an agent making the same link
// over MCP got no command at all.
const shareCli = computed(() => shareResult.value?.command?.curl ?? '');
const sharePs = computed(() => shareResult.value?.command?.powershell ?? '');

// ── file-drop (public upload link) state ──
const dropPwd = ref(false);
const dropExpiry = ref(defaultExpiryDays(props.shareMaxTtlDays)); // days; 0 = never
const dropShowAdv = ref(false);
const dropMaxFiles = ref<string>('');
const dropMaxSizeMB = ref<string>('');
const dropAllowedExt = ref<string>('');
const dropAskName = ref(true);
const dropBusy = ref(false);
const dropErr = ref('');
const dropResult = ref<MadeLink | null>(null);
const dropMailTo = ref('');
const dropMailBusy = ref(false);
const dropMailNotice = ref('');

// splitEmails turns a free-text recipient field into a deduped address list —
// comma / semicolon / whitespace separated, so one input handles many people.
// ⚠ lib/listInput: an Arabic keyboard's "،" and "؛" separate addresses too.
function splitEmails(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of splitList(raw, { spaces: true, semicolons: true })) {
    const e = part.trim().toLowerCase();
    if (e && e.includes('@') && !seen.has(e)) {
      seen.add(e);
      out.push(e);
    }
  }
  return out;
}

async function reload() {
  loading.value = true;
  err.value = '';
  // Not an owner, or not allowed to give people access here: the grant list
  // is not this person's to read, so it is not asked for.
  if ((props.perm && props.perm !== 'owner') || !mayShare.value.users) {
    canManage.value = false;
    open.value = { ...open.value, people: false };
    loading.value = false;
    return;
  }
  try {
    const r = await props.api.listPermissions(props.path);
    direct.value = r.direct ?? [];
    inherited.value = r.inherited ?? [];
    storageRbac.value = r.storage_rbac;
    canManage.value = true;
  } catch (e) {
    // 403 = caller is editor (not owner): no grants section, link only.
    const st = (e as { status?: number }).status;
    if (st === 403) {
      canManage.value = false;
      // Editor (not owner): the grants section is not theirs — close it and
      // leave the link tier, which is the whole dialog for them.
      // ⚠ Unless the caller asked for the drop link, which an editor may
      // perfectly well mint.
      open.value = { ...open.value, people: false };
    } else {
      err.value = e instanceof Error ? e.message : String(e);
    }
  } finally {
    loading.value = false;
  }
}
async function reloadShares() {
  try {
    const r = await props.api.listShares(props.path);
    shares.value = r.shares ?? [];
  } catch {
    shares.value = [];
  }
}
function onKey(e: KeyboardEvent) {
  if (e.key === 'Escape') emit('close');
}
onMounted(async () => {
  // surucu:d1 — the caller's entry point decides which section opens with the
  // dialog.
  //
  // ⚠ The DEFAULT (no `initialTab`, i.e. the plain "Share / Permissions"
  // action) now opens NOTHING. It used to land on the permissions tab, which
  // meant the common case — turn the link on, copy it — arrived buried under a
  // grant editor. The link tier is the answer to the default question; the
  // grants are one click away with their own state ("2 people") readable from
  // the closed heading. A caller that explicitly wants the grants still says
  // so, and "Request files" still lands on the drop link.
  // #117 — on a storage root the people section is the whole dialog, so it
  // opens with it; there are no links there to list.
  if (props.initialTab === 'drop') open.value = { ...open.value, drop: true };
  else if (props.initialTab === 'perms' || atStorageRoot.value) open.value = { ...open.value, people: true };
  document.addEventListener('keydown', onKey);
  await reload();
  if (!atStorageRoot.value) await reloadShares();
});
onBeforeUnmount(() => {
  if (searchTimer) clearTimeout(searchTimer);
  document.removeEventListener('keydown', onKey);
});

function onEmailInput() {
  noAccount.value = false;
  inviteResult.value = null;
  notice.value = '';
  const q = email.value.trim();
  if (searchTimer) clearTimeout(searchTimer);
  if (q.length < 1) {
    suggestions.value = [];
    groupSuggestions.value = [];
    showSuggest.value = false;
    return;
  }
  searchTimer = setTimeout(async () => {
    try {
      // A host API without groups (an older embed) simply offers none.
      const [r, gr] = await Promise.all([
        props.api.searchUsers(q),
        props.api.searchGroups ? props.api.searchGroups(q) : Promise.resolve({ groups: [] }),
      ]);
      suggestions.value = r.users ?? [];
      groupSuggestions.value = gr.groups ?? [];
      showSuggest.value = suggestions.value.length > 0 || groupSuggestions.value.length > 0;
    } catch {
      showSuggest.value = false;
    }
  }, 180);
}
/** Shares with a whole group. A viewer account in it still reaches the item
 *  as a viewer — the server caps each member — so any level is offered. */
async function pickGroup(g: GroupSuggestion) {
  if (addBlocked.value) return;
  showSuggest.value = false;
  // Owner lets every member manage this item's sharing - say so first, in
  // the dialog (groupOwnerAsk): the browser's confirm() never shows in an
  // embed's sandboxed iframe, where it answers "no" at once.
  if (level.value === 'owner') {
    groupOwnerAsk.value = { kind: 'add', group: g };
    return;
  }
  await grantGroup(g, level.value);
}
async function grantGroup(g: GroupSuggestion, lvl: string) {
  busy.value = true;
  notice.value = '';
  try {
    await props.api.addPermission({ path: props.path, group_id: g.id, level: lvl });
    email.value = '';
    suggestions.value = [];
    groupSuggestions.value = [];
    await reload();
    notice.value = t('access.ui.access_granted');
  } catch (e) {
    notice.value = e instanceof Error ? e.message : String(e);
  } finally {
    busy.value = false;
  }
}
async function pickUser(u: UserSuggestion) {
  if (addBlocked.value) return;
  showSuggest.value = false;
  email.value = u.email;
  let lvl = level.value;
  if (u.role === 'viewer' && lvl !== 'viewer') lvl = 'viewer';
  busy.value = true;
  notice.value = '';
  try {
    await props.api.addPermission({ path: props.path, user_id: u.id, level: lvl });
    email.value = '';
    suggestions.value = [];
    await reload();
    notice.value = t('access.ui.access_granted');
  } catch (e) {
    notice.value = e instanceof Error ? e.message : String(e);
  } finally {
    busy.value = false;
  }
}
async function submitEmail() {
  if (addBlocked.value) return;
  const addr = email.value.trim().toLowerCase();
  if (!addr || !addr.includes('@')) {
    notice.value = t('access.ui.enter_a_valid_email');
    return;
  }
  showSuggest.value = false;
  busy.value = true;
  notice.value = '';
  inviteResult.value = null;
  try {
    const res = await props.api.resolveEmail(addr);
    if (res.found && res.user) {
      let lvl = level.value;
      if (res.user.role === 'viewer' && lvl !== 'viewer') lvl = 'viewer';
      await props.api.addPermission({ path: props.path, user_id: res.user.id, level: lvl });
      email.value = '';
      await reload();
      notice.value = t('access.ui.access_granted');
    } else {
      noAccount.value = true;
    }
  } catch (e) {
    notice.value = e instanceof Error ? e.message : String(e);
  } finally {
    busy.value = false;
  }
}
async function inviteCreateUser() {
  busy.value = true;
  notice.value = '';
  try {
    const r = await props.api.invitePermission({
      path: props.path, email: email.value.trim().toLowerCase(),
      level: level.value, create_user: true, role: createRole.value,
      ...(recipientLang.value ? { locale: recipientLang.value } : {}),
    });
    inviteResult.value = { tempPassword: r.temp_password };
    notice.value = r.emailed
      ? t('access.ui.user_created_invite_emailed')
      : t('access.ui.user_created_share_the_temp_password');
    noAccount.value = false; email.value = '';
    await reload();
  } catch (e) {
    notice.value = e instanceof Error ? e.message : String(e);
  } finally {
    busy.value = false;
  }
}
// "Just send a share link" → open the link options with the address prefilled
// so the owner creates a link (with their chosen expiry/PIN) and mails it
// from there.
function gotoShareWithMail() {
  shareMailTo.value = email.value.trim().toLowerCase();
  noAccount.value = false;
  notice.value = '';
  open.value = { ...open.value, link: true };
}
// A group's grant has its own id space on the server, so it is changed and
// removed through its own calls.
function isGroup(g: Grant): boolean {
  return g.kind === 'group';
}
/** The question before a group is given Owner - asked in the dialog, never
 *  with the browser's confirm(). "add" is a new grant, "change" raises one. */
const groupOwnerAsk = ref<{ kind: 'add'; group: GroupSuggestion } | { kind: 'change'; grant: Grant } | null>(null);
const groupOwnerAskName = computed(() => {
  const a = groupOwnerAsk.value;
  if (!a) return '';
  return a.kind === 'add' ? a.group.name : (a.grant.group_name ?? '');
});
async function answerGroupOwner(yes: boolean) {
  const a = groupOwnerAsk.value;
  groupOwnerAsk.value = null;
  if (!a) return;
  if (a.kind === 'add') {
    if (yes) await grantGroup(a.group, 'owner');
    return;
  }
  if (yes) await setLevel(a.grant, 'owner');
  else await reload(); // put the select back
}
async function changeLevel(g: Grant, newLevel: string) {
  if (newLevel === g.level) return;
  if (isGroup(g) && newLevel === 'owner') {
    groupOwnerAsk.value = { kind: 'change', grant: g };
    return;
  }
  await setLevel(g, newLevel);
}
async function setLevel(g: Grant, newLevel: string) {
  busy.value = true;
  try {
    if (isGroup(g)) await props.api.updateGroupPermission(g.id, newLevel);
    else await props.api.updatePermission(g.id, newLevel);
    await reload();
  }
  catch (e) { notice.value = e instanceof Error ? e.message : String(e); }
  finally { busy.value = false; }
}
async function removeGrant(g: Grant) {
  busy.value = true;
  try {
    if (isGroup(g)) await props.api.deleteGroupPermission(g.id);
    else await props.api.deletePermission(g.id);
    if (props.encryptedFolder) keyOfferFor.value = glabel(g);
    await reload();
  }
  catch (e) { notice.value = e instanceof Error ? e.message : String(e); }
  finally { busy.value = false; }
}
/* One rule for naming a person (lib/personName): the server's name, the
   display name, the username, the address. A group goes by its name. */
function glabel(g: Grant): string {
  if (isGroup(g)) return g.group_name || `#${g.group_id}`;
  return personName({ name: g.user_name, display_name: g.user_display_name, email: g.user_email }) || `#${g.user_id}`;
}
function ginitial(g: Grant): string {
  if (isGroup(g)) return personInitial({ name: g.group_name }, localeTag(localeCode.value)) || '#';
  return personInitial({ name: g.user_name, display_name: g.user_display_name, email: g.user_email }, localeTag(localeCode.value)) || '?';
}
function gtitle(g: Grant): string | undefined {
  return isGroup(g) ? t('access.ui.group_title', { name: g.group_name ?? '' }) : g.user_email;
}
function gkey(prefix: string, g: Grant): string {
  return prefix + (isGroup(g) ? 'g' : 'u') + g.id;
}

// ── share actions ──
/**
 * The link's life as a LENGTH (`expires_in`, seconds), never as a moment.
 *
 * ⚠ It used to send `expires_at`, worked out on this device's clock: a clock
 * a few hours off made a "7 days" link that lived 6 days and 20 hours (or got
 * cut by the server's ceiling and reported as clamped). The server counts the
 * days from its own now. null = "never" (the server then applies its
 * ceiling, as it always did).
 */
function expiresInSeconds(days: number): number | null {
  return days > 0 ? days * 86400 : null;
}
/**
 * Make THE link with the options as they stand.
 *
 * ⚠⚠ ONE download link per item, whichever control made it. The switch at the
 * top mints one; this button used to mint ANOTHER beside it, so a person who
 * turned the link on and then picked a PIN walked away with two live links —
 * the old one without the PIN (QA, 2026-09-21). When a link is on, the button
 * REPLACES it (its label and the note under it say so): the old address stops
 * working and the new one carries the new options.
 */
async function createLink() {
  if (!mayShare.value.links) return;
  shareBusy.value = true;
  shareErr.value = '';
  shareMailNotice.value = '';
  try {
    for (const s of downloadShares.value) await props.api.revokeShare(s.uuid);
    shareResult.value = null;
    const r = await props.api.createShare({
      path: props.path,
      password: sharePwd.value,
      expires_in: expiresInSeconds(shareExpiry.value),
      // null, not 0 — the server reads 0 as "no cap given" either way, but a
      // null says it explicitly and keeps the payload honest.
      max_downloads: shareMaxDl.value || null,
      notify_download: shareNotify.value,
    });
    shareResult.value = {
      // The create answer's `uuid` IS the token (share.go shareCreateRespInner).
      token: r.share.token ?? r.share.uuid,
      url: r.share.url,
      pin: r.share.password_pin ?? null,
      expiresAt: r.share.expires_at ?? null,
      clamped: !!r.share.expiry_clamped,
      command: r.share.download_command ?? null,
    };
    await reloadShares();
  } catch (e) {
    shareErr.value = e instanceof Error ? e.message : String(e);
  } finally {
    shareBusy.value = false;
  }
}

/**
 * gorunum:v2-share — the switch.
 *
 * ON with nothing minted mints one with whatever the options tier currently
 * says (that is the default: the server's ceiling as the expiry, no PIN, no
 * cap). OFF revokes every DOWNLOAD link on this item, because that is what
 * "link sharing is off" has to mean — a switch that left a live link behind
 * would be the most dangerous control in the dialog.
 *
 * ⚠ Drop links are deliberately untouched: they are an inbound door managed by
 * its own section, and revoking someone's upload invitation because the owner
 * turned off downloads is not what either control says.
 */
async function toggleLink() {
  if (shareBusy.value || !mayShare.value.links) return;
  if (linkOn.value) {
    shareBusy.value = true;
    shareErr.value = '';
    try {
      for (const s of downloadShares.value) await props.api.revokeShare(s.uuid);
      shareResult.value = null;
      await reloadShares();
    } catch (e) {
      shareErr.value = e instanceof Error ? e.message : String(e);
    } finally {
      shareBusy.value = false;
    }
    return;
  }
  await createLink();
}

/**
 * "Send by e-mail" for a link this dialog made.
 *
 * ⚠⚠ The request names the LINK (its token), the addresses and the language
 * — nothing else. The server writes the mail from the link itself: its
 * address, its expiry, the item's name, kind and size, a file request's
 * limits; it never mails a PIN (the mail says one guards the link and the
 * sender gives it another way). This dialog used to send the address, the
 * PIN, the expiry, the kind and the size, and the server mailed them as given
 * (C2, 0.54). What comes back is said by the server too (`message`, in the
 * composer's language), the refusals included.
 *
 * ⚠ One mail per press. The Send button shuts while the mail goes out, but
 * the address box sends on Enter too, and Enter did not ask: a second Enter
 * while the first mail was on its way sent it again, to the same people.
 */
async function sendLinkMail(link: MadeLink | null, to: string, busy: { value: boolean }, notice: { value: string }) {
  if (busy.value) return;
  const list = splitEmails(to);
  if (!list.length) {
    notice.value = t('access.ui.enter_a_valid_email');
    return;
  }
  if (!link?.token) return;
  busy.value = true;
  notice.value = '';
  try {
    const res = await props.api.shareMail({
      share: link.token,
      emails: list,
      ...(recipientLang.value ? { locale: recipientLang.value } : {}),
    });
    notice.value = res?.message ?? '';
  } catch (e) {
    notice.value = serverWords(e, localeCode.value);
  } finally {
    busy.value = false;
  }
}
function sendShareMail() {
  return sendLinkMail(shareResult.value, shareMailTo.value, shareMailBusy, shareMailNotice);
}

// ── file-drop (upload link) actions ──
async function createDropLink() {
  if (!mayShare.value.uploadLinks) return;
  dropBusy.value = true;
  dropErr.value = '';
  dropResult.value = null;
  dropMailNotice.value = '';
  try {
    const drop_settings: Record<string, unknown> = { ask_name: dropAskName.value };
    if (dropMaxFiles.value) drop_settings.max_files = Number(dropMaxFiles.value);
    if (dropMaxSizeMB.value) drop_settings.max_file_size_mb = Number(dropMaxSizeMB.value);
    const exts = splitList(dropAllowedExt.value, { spaces: true }).map((s) => s.replace(/^\./, '')).filter(Boolean);
    if (exts.length) drop_settings.allowed_ext = exts;
    const r = await props.api.createShare({
      path: props.path,
      kind: 'drop',
      password: dropPwd.value,
      expires_in: expiresInSeconds(dropExpiry.value),
      drop_settings,
    });
    dropResult.value = {
      token: r.share.token ?? r.share.uuid,
      url: r.share.url,
      pin: r.share.password_pin ?? null,
      expiresAt: r.share.expires_at ?? null,
      clamped: !!r.share.expiry_clamped,
    };
    await reloadShares();
  } catch (e) {
    dropErr.value = e instanceof Error ? e.message : String(e);
  } finally {
    dropBusy.value = false;
  }
}
// The same send for the upload link: the server knows it is one and writes
// the upload invitation with the link's own limits.
function sendDropMail() {
  return sendLinkMail(dropResult.value, dropMailTo.value, dropMailBusy, dropMailNotice);
}
async function revoke(s: ShareInfo) {
  shareBusy.value = true;
  try {
    await props.api.revokeShare(s.uuid);
    // ⚠ The lead tier reads `shareResult` first. Revoking the link that is
    // showing up there has to clear it too, or the dialog goes on offering a
    // Copy button — and a switch reading ON — for a link the server has just
    // thrown away.
    if (shareResult.value && shareResult.value.url === s.url) shareResult.value = null;
    await reloadShares();
  } catch (e) { shareErr.value = e instanceof Error ? e.message : String(e); }
  finally { shareBusy.value = false; }
}
function copy(text: string, tag = 'url') {
  navigator.clipboard?.writeText(text);
  copied.value = tag;
  setTimeout(() => { if (copied.value === tag) copied.value = ''; }, 1400);
}

// ── native share (Web Share API) ──
// Same OS share sheet the fishapp uses (Windows share / Android share). Only
// shown when the browser supports it (secure context + navigator.share, e.g.
// Chrome/Edge on Windows, Android).
const canShare = computed(() => typeof navigator !== 'undefined' && typeof navigator.share === 'function');

/**
 * What the share sheet is handed: the share mail's own subject and body,
 * written by the SERVER for this link (GET …/permissions/share-message), so a
 * WhatsApp forward reads exactly like the e-mail — and, like it, carries no
 * PIN. ⚠ This dialog used to write the message itself, a copy of the
 * server's mail in its own words (C2, 0.54); the copy is gone.
 *
 * Asked for as soon as a link is made, not on the click: a browser opens the
 * sheet only inside the click's activation, which a round trip can outlast.
 * A link replaced while its words were on the way does not get the old
 * link's words. Without words the button is not drawn; Copy and e-mail stay.
 */
type SheetWords = { title: string; text: string };
const shareSheet = ref<SheetWords | null>(null);
const dropSheet = ref<SheetWords | null>(null);
async function loadSheet(token: string | undefined, current: () => string | undefined, into: { value: SheetWords | null }) {
  into.value = null;
  if (!token || !canShare.value) return;
  try {
    // The share sheet's words go to whoever it is sent to: the language
    // picked for the recipient, else the server's.
    const m = await props.api.shareMessage(token, recipientLang.value || undefined);
    if (current() === token) into.value = { title: m.subject, text: m.body };
  } catch {
    if (current() === token) into.value = null;
  }
}
watch(
  () => [shareResult.value?.token, recipientLang.value] as const,
  ([token]) => void loadSheet(token, () => shareResult.value?.token, shareSheet),
);
watch(
  () => [dropResult.value?.token, recipientLang.value] as const,
  ([token]) => void loadSheet(token, () => dropResult.value?.token, dropSheet),
);

// What the server actually stored — shown under a fresh link so the real
// expiry is visible even when the server shortened the request.
// The explorer this dialog belongs to reads deadlines on its own clock.
const clock = inject(EXPLORER_CLOCK, undefined);

function validUntil(r: { expiresAt?: string | null } | null): string {
  return validUntilLine(r?.expiresAt ?? null, localeCode.value, clock);
}

/* ── the top tier: one switch, one sentence, one link ──────────────────── */

/** The link the header row shows: the one just minted, else the oldest live one. */
const primaryLink = computed(() => shareResult.value?.url ?? downloadShares.value[0]?.url ?? '');
const linkOn = computed(() => !!primaryLink.value);

// ── short addresses (filex 0.60), a code of one's own (0.64.0) ──
// The state and both questions are composables/useShortLinks, the same one
// My shares uses: one answer per link, kept by its TOKEN (the link the
// header shows can be the one just minted or one that was already there).
const shortOffered = computed(() => props.shortLinks === true && mayShare.value.links);
const {
  urls: shortUrls,
  codes: shortCodes,
  busy: shortBusy,
  err: shortErr,
  read: readShortState,
  get: getShortLink,
  offersCode: shortOffersCode,
} = useShortLinks(
  () => ({
    // ⚠ An api object built before 0.64.0 (an embed's own) has no
    // shortLinkState: it is asked for the address alone, and offers no code.
    state: async (token) =>
      typeof props.api.shortLinkState === 'function' ? props.api.shortLinkState(token) : { url: await props.api.shortLinkOf(token), ownCode: false },
    make: (token, code) => props.api.shortenLink(token, code),
  }),
  () => localeCode.value,
);
const primaryToken = computed(() => shareResult.value?.token ?? linkTokenOf(downloadShares.value[0]?.url));
/** The short address of the header's link, "" while it has none. */
const primaryShort = computed(() => shortUrls.value[primaryToken.value] ?? '');
/** What the header row shows and copies: the short address once there is one. */
const primaryShown = computed(() => primaryShort.value || primaryLink.value);
const dropShort = computed(() => (dropResult.value ? shortUrls.value[dropResult.value.token] ?? '' : ''));

/** Read the short address a link already has, and whether its code may be
 *  chosen, once per link. */
function readShort(token: string) {
  if (!shortOffered.value) return;
  void readShortState(token);
}

/** "Get short link": the app's answer becomes the link the row shows. */
function getShort(token: string) {
  void getShortLink(token);
}
watch(primaryToken, (tok) => readShort(tok), { immediate: true });
// A file request made here is asked too: its code may be chosen as well.
watch(() => dropResult.value?.token ?? '', (tok) => readShort(tok));

/**
 * The links the header does NOT already show. ⚠ The header's link used to be
 * listed again right under it, with a second Copy button — one link, two
 * places (QA, 2026-09-21). What is left is an older extra link, kept listed
 * so it can still be copied or revoked.
 */
const otherDownloadShares = computed(() => downloadShares.value.filter((s) => s.url !== primaryLink.value));
const otherDropShares = computed(() => dropShares.value.filter((s) => s.url !== dropResult.value?.url));

/**
 * The plain sentence. It says who can open the item RIGHT NOW, which is the
 * question the dialog exists to answer.
 *
 * ⚠ The PIN claim is only made about a link this dialog minted: `listShares`
 * does not return `password_pin` (by design — the server will not re-serve a
 * PIN), so for a link that was already there we say how many exist rather than
 * guessing at its protection. A confident wrong sentence about who can read a
 * file is worse than a vaguer true one.
 */
const whoLine = computed(() => {
  if (!linkOn.value) return t('access.who.private');
  if (shareResult.value) return shareResult.value.pin ? t('access.who.pin') : t('access.who.link');
  return t('access.who.existing', { n: downloadShares.value.length });
});

/** The muted second line under it: what the server actually stored. */
const linkDetail = computed(() => {
  const bits: string[] = [];
  if (shareResult.value) {
    bits.push(validUntil(shareResult.value));
    if (shareResult.value.clamped) bits.push(t('access.ui.server_limit_applied'));
    if (shareMaxDl.value) bits.push(maxDlOptions.value.find((o) => o.v === shareMaxDl.value)?.l ?? '');
    if (downloadShares.value[0]?.notify_download) bits.push(t('access.ui.notify_download'));
  } else if (downloadShares.value[0]) {
    const s = downloadShares.value[0];
    bits.push(validUntil({ expiresAt: s.expires_at ?? null }));
    if (s.max_downloads) bits.push(maxDlOptions.value.find((o) => o.v === s.max_downloads)?.l ?? String(s.max_downloads));
    if (s.notify_download) bits.push(t('access.ui.notify_download'));
  }
  return shareDetailLine(bits);
});

/* Section summaries — a named section still has to say what is inside it, or
   the reader has to open all three to find the control they came for. */
const linkSummary = computed(() => {
  const bits: string[] = [];
  bits.push(sharePwd.value ? t('access.sum.pin_on') : t('access.sum.pin_off'));
  bits.push(expiryLabel(shareExpiry.value));
  if (shareMaxDl.value) bits.push(maxDlOptions.value.find((o) => o.v === shareMaxDl.value)?.l ?? '');
  return bits.filter(Boolean).join(' · ');
});
// People and groups counted apart: "1 person" over a list that holds one
// group would say something that is not there.
const peopleSummary = computed(() => {
  const all = [...direct.value, ...inherited.value];
  const groups = all.filter(isGroup).length;
  const people = all.length - groups;
  if (!all.length) return t('access.sum.people_none');
  const parts: string[] = [];
  if (people) parts.push(t('access.sum.people', { n: people }));
  if (groups) parts.push(t('access.sum.groups', { n: groups }));
  return parts.join(' · ');
});
const dropSummary = computed(() =>
  dropShares.value.length ? t('access.sum.drop', { n: dropShares.value.length }) : t('access.sum.drop_none'),
);

async function nativeShare(body: SheetWords | null) {
  if (!canShare.value || !body) return;
  try {
    await navigator.share(body);
  } catch {
    // user cancelled (AbortError) or the target rejected — nothing to do.
  }
}
</script>

<template>
  <div class="fx-perm-overlay fe-share__scrim" @click.self="emit('close')">
    <!-- ⚠ `fx-perm-modal` is kept alongside the new class: e2e/shots/capture.mjs
         and the embedders' own harnesses address the dialog by it. -->
    <div class="fx-perm-modal fe-share" role="dialog" aria-modal="true" :aria-label="dialogTitle">
      <header class="fe-share__head">
        <span class="fe-share__tile" aria-hidden="true" v-html="titleTile"></span>
        <div class="fe-share__headtext">
          <h3 class="fe-share__title">{{ dialogTitle }}</h3>
          <span class="fe-share__path" :title="path">
            <template v-if="atStorageRoot">{{ t('access.ui.whole_storage') }}</template>
            <bdi v-else>{{ pathParts.adapter }}</bdi>
          </span>
        </div>
        <button type="button" class="fe-share__close" :aria-label="t('access.close')" :title="t('access.close')" @click="emit('close')">
          <span aria-hidden="true" v-html="actionIconSvg('close')"></span>
        </button>
      </header>

      <div class="fe-share__body">
        <!-- ───────── tier 1: the link, the whole reason people open this ───── -->
        <div v-if="mayShare.links" class="fe-share__lead" data-testid="share-lead">
          <div class="fe-share__switchrow">
            <span class="fe-share__leadicon" aria-hidden="true" v-html="actionIconSvg('access')"></span>
            <span class="fe-share__leadlabel">{{ t('access.link.switch') }}</span>
            <button
              type="button"
              class="fe-share__switch"
              role="switch"
              :aria-checked="linkOn ? 'true' : 'false'"
              :aria-label="t('access.link.switch')"
              data-testid="share-switch"
              :disabled="shareBusy"
              @click="toggleLink"
            ><span class="fe-share__knob"></span></button>
          </div>
          <p class="fe-share__who" data-testid="share-who">{{ whoLine }}</p>
          <p v-if="linkOn" class="fe-share__hint" data-testid="share-switch-hint">{{ t('access.ui.link_switch_hint') }}</p>

          <template v-if="linkOn">
            <div class="fe-share__linkrow">
              <!-- ⚠ Shown decoded (an emoji reads as one), copied as the
                   server spelled it (lib/shortLink). -->
              <a :href="primaryShown" target="_blank" rel="noopener" class="fe-share__url" :title="displayLink(primaryShown)" data-testid="share-link">{{ displayLink(primaryShown) }}</a>
              <button type="button" class="fe-share__copy" data-testid="share-copy" @click="copy(primaryShown, 'new')">
                <span aria-hidden="true" v-html="actionIconSvg('copy')"></span>
                <span>{{ copied === 'new' ? t('access.copied') : t('access.copy') }}</span>
              </button>
              <button
                v-if="shortOffered && !primaryShort && primaryToken"
                type="button"
                class="fe-share__copy"
                data-testid="share-short-get"
                :disabled="shortBusy === primaryToken"
                @click="getShort(primaryToken)"
              >
                <span aria-hidden="true" v-html="actionIconSvg('link')"></span>
                <span>{{ shortBusy === primaryToken ? t('access.ui.short_link_busy') : t('access.ui.short_link_get') }}</span>
              </button>
            </div>
            <!-- A code of one's own, when the app said this person may choose
                 it (0.64.0): what "Get short link" hands the app. -->
            <ShortLinkCode
              v-if="shortOffered && shortOffersCode(primaryToken)"
              :model-value="shortCodes[primaryToken] ?? ''"
              :disabled="shortBusy === primaryToken"
              :locale="localeCode"
              testid="share-short-code"
              @update:model-value="(v) => (shortCodes[primaryToken] = v)"
              @submit="getShort(primaryToken)"
            />
            <!-- The full link stays one copy away once the short one leads. -->
            <div v-if="primaryShort" class="fe-share__pinrow" data-testid="share-full-link">
              <span class="fe-share__pinlabel">{{ t('access.ui.full_link') }}</span>
              <span class="fe-share__url" :title="primaryLink">{{ primaryLink }}</span>
              <button type="button" class="fe-share__copy" data-testid="share-full-copy" @click="copy(primaryLink, 'full')">
                <span aria-hidden="true" v-html="actionIconSvg('copy')"></span>
                <span>{{ copied === 'full' ? t('access.copied') : t('access.copy') }}</span>
              </button>
            </div>
            <div v-if="shortErr && !dropResult" class="fe-share__warn" data-testid="share-short-error">{{ shortErr }}</div>
            <p v-if="linkDetail" class="fe-share__detail" data-testid="share-valid-until">{{ linkDetail }}</p>
            <div v-if="shareResult?.pin" class="fe-share__pinrow">
              <span class="fe-share__pinlabel">PIN</span>
              <code class="fe-share__pin">{{ shareResult?.pin }}</code>
              <button type="button" class="fe-share__copy" @click="copy(shareResult?.pin ?? '', 'sharepin')">
                <span aria-hidden="true" v-html="actionIconSvg('copy')"></span>
                <span>{{ copied === 'sharepin' ? t('access.copied') : t('access.copy') }}</span>
              </button>
            </div>
            <p v-if="shareResult?.pin" class="fe-share__hint" data-testid="share-pin-hint">{{ t('access.ui.pin_once_hint') }}</p>
          </template>
          <div v-if="shareErr" class="fe-share__warn">{{ shareErr }}</div>
        </div>

        <!-- ───────── tier 2: named sections, one click each ───────────────── -->
        <div class="fe-share__sections">
          <!-- Link options: PIN · expiry · download cap · curl · e-mail · links -->
          <section v-if="mayShare.links" class="fe-share__section" data-testid="share-link-section">
            <button
              type="button"
              class="fe-share__sechead"
              :aria-expanded="open.link ? 'true' : 'false'"
              data-testid="share-options-toggle"
              @click="toggleSection('link')"
            >
              <svg class="fe-share__caret" :class="{ 'is-open': open.link }" viewBox="0 0 24 24" fill="none"
                stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"
                aria-hidden="true" focusable="false"><path d="M9 6l6 6-6 6" /></svg>
              <span class="fe-share__seclabel">{{ t('access.section.link') }}</span>
              <span class="fe-share__secmeta">{{ linkSummary }}</span>
            </button>
            <div v-if="open.link" class="fe-share__panel">
              <div class="fe-share__opts">
                <!-- ⚠ ONE on/off control in this dialog: the switch. The PIN
                     used to be a native checkbox under a switch — two shapes
                     for one kind of answer (QA, 2026-09-21). -->
                <label class="fe-share__togglerow">
                  <span class="fe-share__togglelabel">{{ t('access.ui.protect_with_a_pin') }}</span>
                  <button
                    type="button"
                    class="fe-share__switch"
                    role="switch"
                    :aria-checked="sharePwd ? 'true' : 'false'"
                    data-testid="share-pin-switch"
                    @click="sharePwd = !sharePwd"
                  ><span class="fe-share__knob"></span></button>
                </label>
                <label class="fe-share__field">
                  <span class="fe-share__fieldlabel">{{ t('access.ui.expiry') }}</span>
                  <ChoiceSelect
                    class="fe-share__pick"
                    size="lg"
                    :model-value="shareExpiry"
                    :options="expiryChoices"
                    testid="share-expiry"
                    @update:model-value="(v) => (shareExpiry = Number(v))"
                  />
                </label>
                <label class="fe-share__field">
                  <span class="fe-share__fieldlabel">{{ t('access.ui.download_limit') }}</span>
                  <ChoiceSelect
                    class="fe-share__pick"
                    size="lg"
                    :model-value="shareMaxDl"
                    :options="maxDlChoices"
                    testid="share-max-downloads"
                    @update:model-value="(v) => (shareMaxDl = Number(v))"
                  />
                </label>
                <label class="fe-share__togglerow">
                  <span class="fe-share__togglelabel">{{ t('access.ui.notify_download') }}</span>
                  <button
                    type="button"
                    class="fe-share__switch"
                    role="switch"
                    :aria-checked="shareNotify ? 'true' : 'false'"
                    data-testid="share-notify-switch"
                    @click="shareNotify = !shareNotify"
                  ><span class="fe-share__knob"></span></button>
                </label>
              </div>
              <p v-if="ttlHint" class="fe-share__hint" data-testid="share-ttl-hint">{{ ttlHint }}</p>
              <button
                type="button"
                class="fx-perm-create fe-share__btn fe-share__btn--primary fe-share__btn--wide"
                data-testid="share-create"
                :disabled="shareBusy"
                @click="createLink"
              >
                {{ linkOn ? t('access.ui.replace_link') : t('access.ui.create_link') }}
              </button>
              <p v-if="linkOn" class="fe-share__hint" data-testid="share-replace-hint">{{ t('access.ui.replace_link_hint') }}</p>

              <!-- ⚠ One message with the address IN it: the sentence used to
                   be two halves around a <strong>, which put a space before
                   the English full stop and could not be ordered by a
                   language that puts the address elsewhere. -->
              <p v-if="!shareResult && shareMailTo" class="fe-share__hint">
                {{ t('access.ui.create_then_send', { email: shareMailTo }) }}
              </p>

              <template v-if="shareResult">
                <!-- one-line download command, for pulling the file onto a server -->
                <div v-if="shareCli || sharePs" class="fx-perm-cli fe-share__cli" data-testid="share-cli">
                  <span class="fe-share__fieldlabel">{{ t('access.ui.command_line') }}</span>
                  <div v-if="shareCli" class="fe-share__clirow">
                    <code class="fe-share__clicmd" :title="shareCli" data-testid="share-cli-curl">{{ shareCli }}</code>
                    <button type="button" class="fe-share__copy" @click="copy(shareCli, 'sharecli')">
                      <span aria-hidden="true" v-html="actionIconSvg('copy')"></span>
                      <span>{{ copied === 'sharecli' ? t('access.copied') : t('access.copy') }}</span>
                    </button>
                  </div>
                  <div v-if="sharePs" class="fe-share__clirow">
                    <code class="fe-share__clicmd" :title="sharePs" data-testid="share-cli-powershell">{{ sharePs }}</code>
                    <button type="button" class="fe-share__copy" @click="copy(sharePs, 'shareps')">
                      <span aria-hidden="true" v-html="actionIconSvg('copy')"></span>
                      <span>{{ copied === 'shareps' ? t('access.copied') : t('access.copy') }}</span>
                    </button>
                  </div>
                </div>

                <!-- send by email (one or more, comma/space separated) -->
                <div v-if="mailRowShown" class="fe-share__mailrow" data-testid="share-mail-row">
                  <input v-model="shareMailTo" type="text" class="fe-share__input" autocomplete="off"
                    :disabled="mailMissing"
                    :placeholder="t('access.ui.emails_comma_separated')" @keyup.enter="sendShareMail" />
                  <button type="button" class="fe-share__btn" :disabled="shareMailBusy || mailMissing" @click="sendShareMail">
                    {{ t('access.ui.send') }}
                  </button>
                </div>
                <div v-if="mailRowShown && !mailMissing" class="fe-share__mailrow" data-testid="share-mail-lang-row">
                  <span class="fe-share__hint">{{ t('access.ui.recipient_lang') }}</span>
                  <ChoiceSelect
                    :model-value="recipientLang"
                    :options="recipientLangChoices"
                    size="sm"
                    :aria-label="t('access.ui.recipient_lang')"
                    testid="share-mail-lang"
                    @update:model-value="pickRecipientLang"
                  />
                </div>
                <div v-if="mailRowShown && mailMissing" class="fe-share__notice" data-testid="share-mail-unavailable">
                  {{ t('access.ui.mail_not_set_up') }}
                </div>
                <div v-if="shareMailNotice" class="fe-share__notice">{{ shareMailNotice }}</div>

                <!-- native share (OS share sheet) — same as the fishapp Share button -->
                <button v-if="canShare && shareSheet" type="button" class="fe-share__btn fe-share__btn--wide" data-testid="share-sheet" @click="nativeShare(shareSheet)">
                  <span aria-hidden="true" v-html="actionIconSvg('access')"></span>
                  <span>{{ t('access.ui.share') }}</span>
                </button>
              </template>

              <div v-if="otherDownloadShares.length" class="fe-share__list" data-testid="share-other-links">
                <h4 class="fe-share__listhead">{{ t('access.ui.other_links') }}</h4>
                <div v-for="s in otherDownloadShares" :key="s.uuid" class="fe-share__row">
                  <span class="fe-share__url" :title="s.url">{{ s.url }}</span>
                  <button type="button" class="fe-share__copy" @click="copy(s.url, s.uuid)">
                    <span aria-hidden="true" v-html="actionIconSvg('copy')"></span>
                    <span>{{ copied === s.uuid ? t('access.copied') : t('access.copy') }}</span>
                  </button>
                  <button type="button" class="fe-share__del" :disabled="shareBusy" :title="t('access.ui.revoke')"
                    :aria-label="t('access.ui.revoke')" @click="revoke(s)">
                    <span aria-hidden="true" v-html="actionIconSvg('close')"></span>
                  </button>
                </div>
              </div>
            </div>
          </section>

          <!-- People with access: the per-user / inherited grants -->
          <section v-if="peopleShown" class="fe-share__section" data-testid="share-people">
            <button
              type="button"
              class="fe-share__sechead"
              :aria-expanded="open.people ? 'true' : 'false'"
              data-testid="share-people-toggle"
              @click="toggleSection('people')"
            >
              <svg class="fe-share__caret" :class="{ 'is-open': open.people }" viewBox="0 0 24 24" fill="none"
                stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"
                aria-hidden="true" focusable="false"><path d="M9 6l6 6-6 6" /></svg>
              <span class="fe-share__seclabel">{{ t('access.section.people') }}</span>
              <span class="fe-share__secmeta">{{ peopleSummary }}</span>
            </button>
            <div v-if="open.people" class="fe-share__panel">
              <div v-if="addBlocked" class="fe-share__warn" data-testid="share-rbac-off">
                {{ t('access.ui.rbac_off_here') }}
              </div>
              <p v-if="atStorageRoot" class="fe-share__hint" data-testid="share-storage-root-hint">
                {{ t('access.ui.storage_root_hint') }}
              </p>
              <div v-if="err" class="fe-share__warn">{{ err }}</div>
              <p v-if="loading" class="fe-share__hint">{{ t('access.ui.loading') }}</p>
              <template v-else>
                <div class="fe-share__add" data-testid="share-add-person">
                  <div class="fe-share__emailwrap">
                    <input v-model="email" type="email" class="fe-share__input" autocomplete="off"
                      :disabled="addBlocked"
                      :placeholder="t('access.ui.name_or_email')"
                      @input="onEmailInput" @keyup.enter="submitEmail" @focus="onEmailInput" />
                    <ul v-if="showSuggest" class="fe-share__suggest">
                      <li v-for="g in groupSuggestions" :key="'g' + g.id" data-testid="share-suggest-group" @mousedown.prevent="pickGroup(g)">
                        <span class="fe-share__av fe-share__av--sm fe-share__av--group">{{ personInitial({ name: g.name }, localeTag(localeCode)) }}</span>
                        <span class="fe-share__suggesttxt">
                          <span class="fe-share__suggestname">{{ g.name }}</span>
                          <span class="fe-share__suggestmeta">{{ t('access.ui.group') }}<template v-if="g.description"> · {{ g.description }}</template></span>
                        </span>
                      </li>
                      <li v-for="u in suggestions" :key="u.id" @mousedown.prevent="pickUser(u)">
                        <span class="fe-share__av fe-share__av--sm">{{ personInitial(u, localeTag(localeCode)) }}</span>
                        <span class="fe-share__suggesttxt">
                          <span class="fe-share__suggestname">{{ personName(u) }}</span>
                          <span class="fe-share__suggestmeta"><bdi>{{ u.email }}</bdi> · {{ u.role }}</span>
                        </span>
                      </li>
                    </ul>
                  </div>
                  <ChoiceButtons
                    class="fe-share__level"
                    :options="levelChoices"
                    :model-value="level"
                    segmented
                    :disabled="addBlocked"
                    testid="share-add-level"
                    testid-prefix="share-add-level"
                    @update:model-value="(v: string | string[]) => (level = v as 'viewer' | 'editor' | 'owner')"
                  />
                  <button type="button" class="fe-share__btn fe-share__btn--primary" :disabled="busy || addBlocked" @click="submitEmail">
                    {{ t('access.ui.add') }}
                  </button>
                </div>

                <div v-if="groupOwnerAsk" class="fe-share__invite" role="group" aria-live="polite" data-testid="share-group-owner-ask">
                  <p class="fe-share__hint">{{ t('access.ui.group_owner_confirm', { name: groupOwnerAskName }) }}</p>
                  <div class="fe-share__inviterow">
                    <button type="button" class="fe-share__btn" :disabled="busy" data-testid="share-group-owner-no" @click="answerGroupOwner(false)">
                      {{ t('common.cancel') }}
                    </button>
                    <button type="button" class="fe-share__btn fe-share__btn--primary" :disabled="busy" data-testid="share-group-owner-yes" @click="answerGroupOwner(true)">
                      {{ t('access.ui.group_owner_give') }}
                    </button>
                  </div>
                </div>
                <div v-if="noAccount" class="fe-share__invite">
                  <p class="fe-share__hint">{{ t('access.ui.no_account_for_this_email_what_next') }}</p>
                  <div class="fe-share__inviterow">
                    <ChoiceButtons
                      :options="createRoleChoices"
                      :model-value="createRole"
                      segmented
                      :aria-label="t('access.ui.no_account_for_this_email_what_next')"
                      testid="share-create-role"
                      testid-prefix="share-create-role"
                      @update:model-value="(v: string | string[]) => (createRole = v as 'user' | 'viewer')"
                    />
                    <button type="button" class="fe-share__btn fe-share__btn--primary" :disabled="busy" @click="inviteCreateUser">
                      {{ t('access.ui.create_user_grant') }}
                    </button>
                  </div>
                  <div class="fe-share__mailrow" data-testid="share-invite-lang-row">
                    <span class="fe-share__hint">{{ t('access.ui.recipient_lang') }}</span>
                    <ChoiceSelect
                      :model-value="recipientLang"
                      :options="recipientLangChoices"
                      size="sm"
                      :aria-label="t('access.ui.recipient_lang')"
                      testid="share-invite-lang"
                      @update:model-value="pickRecipientLang"
                    />
                  </div>
                  <button v-if="mayShare.links" type="button" class="fe-share__linkbtn" data-testid="share-send-link-instead" :disabled="busy" @click="gotoShareWithMail">
                    {{ t('access.ui.just_send_a_share_link') }}
                  </button>
                </div>
                <div v-if="notice" class="fe-share__notice">{{ notice }}</div>
                <div v-if="keyOfferFor" class="fe-share__invite" role="status" data-testid="share-key-offer">
                  <p class="fe-share__hint">{{ t('access.ui.key_offer', { name: keyOfferFor, folder: encryptedFolder ?? '' }) }}</p>
                  <div class="fe-share__inviterow">
                    <button type="button" class="fe-share__btn" data-testid="share-key-later" @click="keyOfferFor = ''">
                      {{ t('access.ui.key_offer_later') }}
                    </button>
                    <button type="button" class="fe-share__btn fe-share__btn--primary" data-testid="share-key-change" @click="emit('change-key')">
                      {{ t('access.ui.key_offer_change') }}
                    </button>
                  </div>
                </div>
                <div v-if="inviteResult?.tempPassword" class="fe-share__notice">
                  {{ t('access.ui.temp_password') }} <code class="fe-share__pin">{{ inviteResult.tempPassword }}</code>
                </div>

                <div class="fe-share__list">
                  <h4 class="fe-share__listhead">{{ t('access.ui.people_with_access') }}</h4>
                  <p v-if="!direct.length && !inherited.length" class="fe-share__empty">
                    {{ t('access.ui.not_shared_with_anyone_yet') }}
                  </p>
                  <div v-for="g in direct" :key="gkey('d', g)" class="fe-share__row fe-share__row--grant">
                    <span class="fe-share__av" :class="{ 'fe-share__av--group': isGroup(g) }">{{ ginitial(g) }}</span>
                    <span class="fe-share__person" :title="gtitle(g)">{{ glabel(g) }}<span v-if="isGroup(g)" class="fe-share__kind">{{ t('access.ui.group') }}</span></span>
                    <ChoiceButtons
                      class="fe-share__level"
                      :options="levelChoices"
                      :model-value="g.level"
                      segmented
                      :aria-label="glabel(g)"
                      testid="share-row-level"
                      testid-prefix="share-row-level"
                      @update:model-value="(v: string | string[]) => changeLevel(g, String(v))"
                    />
                    <button type="button" class="fe-share__del" :disabled="busy" :title="t('access.ui.remove')"
                      :aria-label="t('access.ui.remove')" @click="removeGrant(g)">
                      <span aria-hidden="true" v-html="actionIconSvg('close')"></span>
                    </button>
                  </div>
                  <div v-for="g in inherited" :key="gkey('i', g)" class="fe-share__row fe-share__row--dim">
                    <span class="fe-share__av fe-share__av--dim" :class="{ 'fe-share__av--group': isGroup(g) }">{{ ginitial(g) }}</span>
                    <span class="fe-share__person" :title="gtitle(g)">{{ glabel(g) }}<span v-if="isGroup(g)" class="fe-share__kind">{{ t('access.ui.group') }}</span></span>
                    <span class="fe-share__badge">{{ levelLabel(g.level) }}</span>
                    <!-- #117 — a grant on the storage root is "the whole storage", not "/" -->
                    <span class="fe-share__from" :title="t('access.ui.inherited_from') + ': ' + (g.path_prefix || t('access.ui.whole_storage'))">
                      {{ g.path_prefix || t('access.ui.whole_storage') }}
                    </span>
                  </div>
                </div>
              </template>
            </div>
          </section>

          <!-- Request files: the inbound drop link (folders only) -->
          <section v-if="isDir && mayShare.uploadLinks" class="fe-share__section" data-testid="share-drop">
            <button
              type="button"
              class="fe-share__sechead"
              :aria-expanded="open.drop ? 'true' : 'false'"
              data-testid="share-drop-toggle"
              @click="toggleSection('drop')"
            >
              <svg class="fe-share__caret" :class="{ 'is-open': open.drop }" viewBox="0 0 24 24" fill="none"
                stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"
                aria-hidden="true" focusable="false"><path d="M9 6l6 6-6 6" /></svg>
              <span class="fe-share__seclabel">{{ t('access.section.drop') }}</span>
              <span class="fe-share__secmeta">{{ dropSummary }}</span>
            </button>
            <div v-if="open.drop" class="fe-share__panel">
              <p class="fe-share__hint">
                {{ t('access.ui.a_public_link_that_lets_anyone_upload_fi') }}
              </p>
              <div class="fe-share__opts">
                <label class="fe-share__togglerow">
                  <span class="fe-share__togglelabel">{{ t('access.ui.protect_with_a_pin') }}</span>
                  <button
                    type="button"
                    class="fe-share__switch"
                    role="switch"
                    :aria-checked="dropPwd ? 'true' : 'false'"
                    data-testid="drop-pin-switch"
                    @click="dropPwd = !dropPwd"
                  ><span class="fe-share__knob"></span></button>
                </label>
                <label class="fe-share__field">
                  <span class="fe-share__fieldlabel">{{ t('access.ui.expiry') }}</span>
                  <ChoiceSelect
                    class="fe-share__pick"
                    size="lg"
                    :model-value="dropExpiry"
                    :options="expiryChoices"
                    testid="drop-expiry"
                    @update:model-value="(v) => (dropExpiry = Number(v))"
                  />
                </label>
              </div>
              <p v-if="ttlHint" class="fe-share__hint">{{ ttlHint }}</p>
              <button type="button" class="fe-share__btn fe-share__btn--primary fe-share__btn--wide" data-testid="drop-create" :disabled="dropBusy" @click="createDropLink">
                {{ t('access.ui.create_link') }}
              </button>

              <button type="button" class="fe-share__linkbtn" :aria-expanded="dropShowAdv ? 'true' : 'false'" @click="dropShowAdv = !dropShowAdv">
                {{ dropShowAdv ? t('access.ui.hide_upload_limits') : t('access.ui.upload_limits') }}
              </button>
              <div v-if="dropShowAdv" class="fe-share__adv">
                <label class="fe-share__advrow">
                  <span class="fe-share__fieldlabel">{{ t('access.ui.max_files') }}</span>
                  <input v-model="dropMaxFiles" type="number" min="1" class="fe-share__input fe-share__input--sm" placeholder="20" />
                </label>
                <label class="fe-share__advrow">
                  <span class="fe-share__fieldlabel">{{ t('access.ui.mb_file') }}</span>
                  <input v-model="dropMaxSizeMB" type="number" min="1" class="fe-share__input fe-share__input--sm" placeholder="500" />
                </label>
                <label class="fe-share__advrow">
                  <span class="fe-share__fieldlabel">{{ t('access.ui.allowed_types') }}</span>
                  <input v-model="dropAllowedExt" type="text" class="fe-share__input fe-share__input--sm" :placeholder="t('access.ui.all_e_g_pdf_jpg')" />
                </label>
                <label class="fe-share__togglerow">
                  <span class="fe-share__togglelabel">{{ t('access.ui.ask_uploader_name') }}</span>
                  <button
                    type="button"
                    class="fe-share__switch"
                    role="switch"
                    :aria-checked="dropAskName ? 'true' : 'false'"
                    data-testid="drop-askname-switch"
                    @click="dropAskName = !dropAskName"
                  ><span class="fe-share__knob"></span></button>
                </label>
              </div>

              <div v-if="dropErr" class="fe-share__warn">{{ dropErr }}</div>

              <template v-if="dropResult">
                <div class="fe-share__linkrow">
                  <a :href="dropShort || dropResult.url" target="_blank" rel="noopener" class="fe-share__url" :title="displayLink(dropShort || dropResult.url)" data-testid="drop-link">{{ displayLink(dropShort || dropResult.url) }}</a>
                  <button type="button" class="fe-share__copy" data-testid="drop-copy" @click="copy(dropShort || dropResult.url, 'drop')">
                    <span aria-hidden="true" v-html="actionIconSvg('copy')"></span>
                    <span>{{ copied === 'drop' ? t('access.copied') : t('access.copy') }}</span>
                  </button>
                  <button
                    v-if="shortOffered && !dropShort"
                    type="button"
                    class="fe-share__copy"
                    data-testid="drop-short-get"
                    :disabled="shortBusy === dropResult.token"
                    @click="getShort(dropResult.token)"
                  >
                    <span aria-hidden="true" v-html="actionIconSvg('link')"></span>
                    <span>{{ shortBusy === dropResult.token ? t('access.ui.short_link_busy') : t('access.ui.short_link_get') }}</span>
                  </button>
                </div>
                <ShortLinkCode
                  v-if="shortOffered && shortOffersCode(dropResult.token)"
                  :model-value="shortCodes[dropResult.token] ?? ''"
                  :disabled="shortBusy === dropResult.token"
                  :locale="localeCode"
                  testid="drop-short-code"
                  @update:model-value="(v) => dropResult && (shortCodes[dropResult.token] = v)"
                  @submit="dropResult && getShort(dropResult.token)"
                />
                <div v-if="dropShort" class="fe-share__pinrow" data-testid="drop-full-link">
                  <span class="fe-share__pinlabel">{{ t('access.ui.full_link') }}</span>
                  <span class="fe-share__url" :title="dropResult.url">{{ dropResult.url }}</span>
                  <button type="button" class="fe-share__copy" data-testid="drop-full-copy" @click="copy(dropResult.url, 'dropfull')">
                    <span aria-hidden="true" v-html="actionIconSvg('copy')"></span>
                    <span>{{ copied === 'dropfull' ? t('access.copied') : t('access.copy') }}</span>
                  </button>
                </div>
                <div v-if="shortErr && dropResult" class="fe-share__warn" data-testid="drop-short-error">{{ shortErr }}</div>
                <p class="fe-share__detail">
                  {{ validUntil(dropResult) }}
                  <span v-if="dropResult.clamped">{{ t('access.ui.server_limit_applied') }}</span>
                </p>
                <div v-if="dropResult.pin" class="fe-share__pinrow">
                  <span class="fe-share__pinlabel">PIN</span>
                  <code class="fe-share__pin">{{ dropResult.pin }}</code>
                  <button type="button" class="fe-share__copy" @click="copy(dropResult.pin, 'droppin')">
                    <span aria-hidden="true" v-html="actionIconSvg('copy')"></span>
                    <span>{{ copied === 'droppin' ? t('access.copied') : t('access.copy') }}</span>
                  </button>
                </div>
                <p v-if="dropResult.pin" class="fe-share__hint" data-testid="drop-pin-hint">{{ t('access.ui.pin_once_hint') }}</p>

                <!-- email the upload link to one or more people -->
                <div v-if="mailRowShown" class="fe-share__mailrow">
                  <input v-model="dropMailTo" type="text" class="fe-share__input" autocomplete="off"
                    :disabled="mailMissing"
                    :placeholder="t('access.ui.emails_comma_separated')" @keyup.enter="sendDropMail" />
                  <button type="button" class="fe-share__btn" :disabled="dropMailBusy || mailMissing" @click="sendDropMail">
                    {{ t('access.ui.send') }}
                  </button>
                </div>
                <div v-if="mailRowShown && !mailMissing" class="fe-share__mailrow" data-testid="drop-mail-lang-row">
                  <span class="fe-share__hint">{{ t('access.ui.recipient_lang') }}</span>
                  <ChoiceSelect
                    :model-value="recipientLang"
                    :options="recipientLangChoices"
                    size="sm"
                    :aria-label="t('access.ui.recipient_lang')"
                    testid="drop-mail-lang"
                    @update:model-value="pickRecipientLang"
                  />
                </div>
                <div v-if="mailRowShown && mailMissing" class="fe-share__notice">
                  {{ t('access.ui.mail_not_set_up') }}
                </div>
                <div v-if="dropMailNotice" class="fe-share__notice">{{ dropMailNotice }}</div>

                <!-- native share (OS share sheet) — same as the fishapp Share button -->
                <button v-if="canShare && dropSheet" type="button" class="fe-share__btn fe-share__btn--wide" data-testid="drop-sheet" @click="nativeShare(dropSheet)">
                  <span aria-hidden="true" v-html="actionIconSvg('access')"></span>
                  <span>{{ t('access.ui.share') }}</span>
                </button>
              </template>

              <div v-if="otherDropShares.length" class="fe-share__list" data-testid="drop-other-links">
                <h4 class="fe-share__listhead">{{ dropResult ? t('access.ui.other_links') : t('access.ui.existing_links') }}</h4>
                <p class="fe-share__hint" data-testid="drop-revoke-hint">{{ t('access.ui.drop_revoke_hint') }}</p>
                <div v-for="s in otherDropShares" :key="s.uuid" class="fe-share__row">
                  <span class="fe-share__url" :title="s.url">{{ s.url }}</span>
                  <button type="button" class="fe-share__copy" @click="copy(s.url, s.uuid)">
                    <span aria-hidden="true" v-html="actionIconSvg('copy')"></span>
                    <span>{{ copied === s.uuid ? t('access.copied') : t('access.copy') }}</span>
                  </button>
                  <button type="button" class="fe-share__del" :disabled="shareBusy" :title="t('access.ui.revoke')"
                    :aria-label="t('access.ui.revoke')" @click="revoke(s)">
                    <span aria-hidden="true" v-html="actionIconSvg('close')"></span>
                  </button>
                </div>
              </div>
            </div>
          </section>
        </div>
      </div>

      <footer class="fe-share__foot">
        <button type="button" class="fe-share__btn fe-share__btn--primary" data-testid="share-done" @click="emit('close')">
          {{ t('access.done') }}
        </button>
      </footer>
    </div>
  </div>
</template>
