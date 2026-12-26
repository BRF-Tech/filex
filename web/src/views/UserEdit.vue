<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import { RouterLink, useRoute, useRouter } from 'vue-router';
import { useI18n } from 'vue-i18n';
import { ArrowLeft, Save, KeyRound, Trash2, Database, RefreshCcw, ShieldCheck, Unlink, Building2, ArrowRightLeft, ShieldOff } from 'lucide-vue-next';

import { AuthApi } from '@/api/auth';
import { useAuthStore } from '@/stores/auth';
import { UsersApi } from '@/api/users';
import { quotaApi, type QuotaSnapshot } from '@/api/quota';
import { useUsersStore } from '@/stores/users';
import { useToastStore } from '@/stores/toast';
import { extractError } from '@/api/client';
import type { User, UserRole } from '@/api/types';
import { formatBytes, formatPercent } from '@/lib/format';
import { foreignText, personName, type AccountCheckAnswer } from '@brftech/filex-core';

import Button from '@/components/ui/Button.vue';
import Badge from '@/components/ui/Badge.vue';
import SourceBadge from '@/components/SourceBadge.vue';
import Input from '@/components/ui/Input.vue';
import Select from '@/components/ui/Select.vue';
import Modal from '@/components/ui/Modal.vue';
import QuotaField from '@/components/QuotaField.vue';
import ResetPasswordModal from '@/components/ResetPasswordModal.vue';
import ResetTwoFactorModal from '@/components/ResetTwoFactorModal.vue';
import UserRolesCard from '@/components/UserRolesCard.vue';
import UserGroupsCard from '@/components/UserGroupsCard.vue';
import { RolesApi, type GroupRole, type PermissionRule } from '@/api/roles';
import { roleName } from '@/lib/roleName';
import { GroupsApi, type Group, type UserGroup } from '@/api/groups';
import { inTenant } from '@/lib/tenancy';
import { useOperatorTenants } from '@/composables/useOperatorTenants';
import Spinner from '@/components/ui/Spinner.vue';

const { t, locale } = useI18n();
const route = useRoute();
const router = useRouter();
const users = useUsersStore();
const toast = useToastStore();

const id = computed(() => Number(route.params.id));
/** The platform operator's view of tenants (GitHub #189): see "the tenant" below. */
const { operator, tenants, load: loadTenants, tenantOf, label: tenantLabel, options: tenantOptions } = useOperatorTenants();
const user = ref<User | null>(null);
const loading = ref(true);
const saving = ref(false);

const email = ref('');
const displayName = ref('');
// The Role field: a built-in role ("admin" | "user" | "viewer") or a custom
// role as "custom:<id>". One per person.
const role = ref<string>('viewer');
const customRoles = ref<PermissionRule[]>([]);
const heldRoleId = ref<number | null>(null);
const heldRole = computed(() => customRoles.value.find((r) => r.id === heldRoleId.value) ?? null);
/** With no custom role of their own: the one a group gives them. */
const groupRole = ref<GroupRole | null>(null);
const groupRoleRule = computed(() =>
  groupRole.value ? (customRoles.value.find((r) => r.id === groupRole.value?.role_id) ?? null) : null,
);
/** The custom role in force — their own, else their group's — for the card. */
const roleInForce = computed(() => {
  // The role itself (its names in other languages come with it), and the
  // group it comes from when it is not their own.
  if (heldRole.value) return { ...heldRole.value, group: null as string | null };
  if (groupRoleRule.value && groupRole.value) return { ...groupRoleRule.value, group: groupRole.value.group_name };
  return null;
});
const CUSTOM = 'custom:';
/** The choice as saved, to tell whether the Role field changed. */
const savedRole = ref('');
function currentChoice(): string {
  const u = user.value;
  if (!u) return '';
  return heldRoleId.value != null && u.role !== 'admin' ? `${CUSTOM}${heldRoleId.value}` : u.role;
}

const showReset = ref(false);
const showReset2FA = ref(false);
const auth = useAuthStore();

const showDelete = ref(false);
const deleting = ref(false);

// The account's switch and its SSO bind (docs/SSO.md). An account an SSO
// sign-in opened switched off waits for approval: switching it on IS the
// approval. Both answer {ok}, so the account is read again.
// Task #400: a sign-up waits the same way (auth_source `local`), and one whose
// owner has not confirmed the address yet (`email_unconfirmed`) - switching
// it on approves it without the confirmation.
const pending = computed(
  () =>
    user.value?.enabled === false &&
    (user.value?.disabled_reason === 'pending_approval' || user.value?.disabled_reason === 'email_unconfirmed'),
);
/** Why the account is off, in a sentence. */
const offAbout = computed(() => {
  const u = user.value;
  if (!u) return '';
  if (u.disabled_reason === 'email_unconfirmed') return t('users.account.unconfirmedAbout');
  if (u.disabled_reason === 'pending_approval') {
    return u.auth_source === 'local' ? t('users.account.pendingSignUpAbout') : t('users.account.pendingAbout');
  }
  return u.disabled_reason === 'directory' ? t('users.account.directoryAbout') : t('users.account.disabledAbout');
});
const enabling = ref(false);
async function enableAccount() {
  enabling.value = true;
  try {
    await UsersApi.update(id.value, { enabled: true });
    user.value = await UsersApi.get(id.value);
    toast.success(t('users.account.enabledOk'));
  } catch (e: unknown) {
    toast.error(extractError(e, t('errors.generic')));
  } finally {
    enabling.value = false;
  }
}
const showUnlink = ref(false);
const unlinking = ref(false);
async function unlinkSSO() {
  unlinking.value = true;
  try {
    await UsersApi.update(id.value, { sso_unlink: true });
    user.value = await UsersApi.get(id.value);
    toast.success(t('users.sso.unlinkedOk'));
  } catch (e: unknown) {
    toast.error(extractError(e, t('errors.generic')));
  } finally {
    unlinking.value = false;
    showUnlink.value = false;
  }
}

// The address the person wrote themselves (docs/SSO.md, "An address nobody
// confirmed"). The address on the screen is what is confirmed: one changed
// since answers 409, and the account is read again so the new one is seen.
const showConfirmAddress = ref(false);
const confirmingAddress = ref(false);
async function confirmAddress() {
  if (!user.value) return;
  confirmingAddress.value = true;
  try {
    await UsersApi.update(id.value, { confirm_email: user.value.email });
    toast.success(t('users.address.confirmedOk'));
  } catch (e: unknown) {
    toast.error(extractError(e, t('errors.generic')));
  } finally {
    confirmingAddress.value = false;
    showConfirmAddress.value = false;
  }
  user.value = await UsersApi.get(id.value).catch(() => user.value);
}

// The address the person asked to change to (`email_change`): the account keeps
// its own until the link mailed to the new one is opened, or it is decided here.
const wanted = computed(() => {
  const c = user.value?.email_change;
  return c && c.email !== user.value?.email ? c : null;
});
const showAcceptAddress = ref(false);
const decidingAddress = ref(false);
async function decideAddress(accept: boolean) {
  const address = wanted.value?.email;
  if (!address) return;
  decidingAddress.value = true;
  try {
    await UsersApi.update(id.value, accept ? { confirm_email: address } : { decline_email: true });
    toast.success(accept ? t('users.address.confirmedOk') : t('users.newAddress.declinedOk'));
  } catch (e: unknown) {
    toast.error(extractError(e, t('errors.generic')));
  } finally {
    decidingAddress.value = false;
    showAcceptAddress.value = false;
  }
  user.value = await UsersApi.get(id.value).catch(() => user.value);
  if (user.value) email.value = user.value.email;
}

async function load() {
  loading.value = true;
  try {
    const [u, list, held] = await Promise.all([
      UsersApi.get(id.value),
      // Best effort: without the roles list the field offers the built-in
      // roles only.
      RolesApi.listRules().catch(() => ({ rules: [] as PermissionRule[], assignments: {} })),
      RolesApi.userRoleDetail(id.value).catch(() => ({ role_id: null, group_role: null })),
    ]);
    user.value = u;
    email.value = u.email;
    displayName.value = u.display_name;
    customRoles.value = list.rules;
    heldRoleId.value = held.role_id;
    groupRole.value = held.group_role;
    role.value = currentChoice();
    savedRole.value = role.value;
  } catch (e: unknown) {
    toast.error(extractError(e, t('errors.generic')));
    router.replace({ name: 'users' });
  } finally {
    loading.value = false;
  }
}

async function save() {
  saving.value = true;
  try {
    const picked = role.value;
    if (displayName.value.trim() !== user.value?.display_name) {
      await users.update(id.value, { display_name: displayName.value.trim() });
    }
    // The role is one server call (it also guards the last administrator),
    // and only made when the choice changed — no audit entry for a no-op.
    let stillFromGroup: GroupRole | null = null;
    if (picked !== savedRole.value) {
      // ⚠ A built-in role does not replace the role a group gives them (only
      // a custom role of their own does) — say so before, not after.
      const g = groupRole.value;
      if (g && !picked.startsWith(CUSTOM) && picked !== 'admin') {
        const ok = confirm(
          t('users.groupRoleConfirm', { name: personName(user.value!), role: groupRoleRule.value ? roleName(groupRoleRule.value, locale.value) : `#${g.role_id}`, group: g.group_name }),
        );
        if (!ok) return;
      }
      const res = await RolesApi.setUserRole(
        id.value,
        picked.startsWith(CUSTOM) ? Number(picked.slice(CUSTOM.length)) : (picked as UserRole),
      );
      heldRoleId.value = res.role_id;
      stillFromGroup = res.group_role ?? null;
    }
    await refreshRole();
    savedRole.value = currentChoice();
    if (stillFromGroup) {
      const rule = customRoles.value.find((r) => r.id === stillFromGroup?.role_id);
      const name = rule ? roleName(rule, locale.value) : `#${stillFromGroup.role_id}`;
      toast.warn(t('users.groupRoleStill', { role: name, group: stillFromGroup.group_name }));
    } else {
      toast.success(t('users.updatedOk'));
    }
  } catch (e: unknown) {
    toast.error(extractError(e, t('errors.generic')));
  } finally {
    saving.value = false;
  }
}

/** Re-reads the account and the role in force — after its role or its
 *  groups changed, either of which can move the other. */
async function refreshRole() {
  const [u, held] = await Promise.all([
    UsersApi.get(id.value),
    RolesApi.userRoleDetail(id.value).catch(() => ({ role_id: heldRoleId.value, group_role: null })),
  ]);
  user.value = u;
  heldRoleId.value = held.role_id;
  groupRole.value = held.group_role;
  role.value = currentChoice();
  savedRole.value = role.value;
}

async function confirmDelete() {
  deleting.value = true;
  try {
    await users.remove(id.value);
    toast.success(t('users.deletedOk'));
    router.replace({ name: 'users' });
  } catch (e: unknown) {
    toast.error(extractError(e, t('errors.generic')));
  } finally {
    deleting.value = false;
    showDelete.value = false;
  }
}

// ⚠ computed, not a plain array: a label built once at setup keeps the
// language the page was opened in when the language changes.
const roleOptions = computed(() => [
  { value: 'admin', label: t('users.roles.admin') },
  { value: 'user', label: t('users.roles.user') },
  { value: 'viewer', label: t('users.roles.viewer') },
  // The platform operator sees every tenant's roles: only those the account
  // can be given are offered (and the one it holds, to show it).
  ...customRoles.value
    .filter((r) => !operator.value || r.id === heldRoleId.value || inTenant(r, user.value?.provider_id ?? null))
    .map((r) => ({ value: `${CUSTOM}${r.id}`, label: roleName(r, locale.value) })),
]);

// ── koru:k3 — storage quota card ─────────────────────────────────
// The limit is QuotaField's: Unlimited or a size in GB, in bytes here (0
// unlimited, -1 a limit with no size yet).
const quotaSnap = ref<QuotaSnapshot | null>(null);
const quotaBytes = ref<number>(0);
const quotaTried = ref(false);
const quotaErr = ref<string | null>(null);
const quotaSaving = ref(false);
const quotaRecomputing = ref(false);
// False when the backend has no admin quota read endpoint (older builds):
// the card still lets the admin set a new limit; usage shows after save.
const quotaReadable = ref(true);

async function loadQuota() {
  try {
    applySnap(await quotaApi.adminGet(id.value));
    quotaReadable.value = true;
  } catch {
    quotaReadable.value = false;
  }
}

function applySnap(snap: QuotaSnapshot) {
  quotaSnap.value = snap;
  quotaBytes.value = snap.quota_bytes > 0 ? snap.quota_bytes : 0;
  quotaTried.value = false;
}

const quotaBarClass = computed(() => {
  const p = quotaSnap.value?.percent_used ?? 0;
  if (p >= 90) return 'bg-rose-500';
  if (p >= 75) return 'bg-amber-500';
  return 'bg-emerald-500';
});

async function saveQuota() {
  quotaErr.value = null;
  quotaTried.value = true;
  // A limit with no size: QuotaField says so under its box.
  if (quotaBytes.value < 0) return;
  quotaSaving.value = true;
  try {
    applySnap(await quotaApi.adminSet(id.value, quotaBytes.value));
    quotaReadable.value = true;
    toast.success(t('users.quota.savedOk'));
  } catch (e: unknown) {
    quotaErr.value = extractError(e, t('errors.generic'));
  } finally {
    quotaSaving.value = false;
  }
}

async function recomputeQuota() {
  quotaRecomputing.value = true;
  try {
    const used = await quotaApi.adminRecompute(id.value);
    if (quotaSnap.value) {
      const limit = quotaSnap.value.quota_bytes;
      quotaSnap.value = {
        ...quotaSnap.value,
        used_bytes: used,
        percent_used: limit > 0 ? (used / limit) * 100 : 0,
      };
    }
    toast.success(`${t('users.quota.recomputeOk')} - ${formatBytes(used, locale.value)}`);
  } catch (e: unknown) {
    toast.error(extractError(e, t('errors.generic')));
  } finally {
    quotaRecomputing.value = false;
  }
}

// ── the tenant (GitHub #189) ─────────────────────────────────────
// The platform operator moves an account to another tenant
// (PATCH provider_id). What the move does is the server's
// (handlers/users.go Update, db SetUserProvider), and the dialog says it
// before anything is sent, for this account:
//   - it reaches the new tenant's storages only, and signs in through it;
//   - it leaves the groups of other tenants (install-wide ones keep it), and
//     what they gave it goes with them;
//   - a custom role of its own from another tenant stops applying, and it
//     holds no permission until it is given a role there (perm.Resolve: a held
//     role out of the account's tenant is switched off, never "no role");
//   - its SSO bind is removed: its next SSO sign-in is matched by its address;
//   - its open sessions are not ended;
//   - the tenant it leaves is said to have no administrator left, when so;
//   - its address may be at none of the email domains the new tenant accepts
//     (GitHub #193): the server's warning, never a reason not to move it.
const currentTenant = computed(() => tenantOf(user.value?.provider_id));
const moveChoice = ref<string>('');
const moveOptions = computed(() => [
  { value: '', label: t('users.tenant.choose') },
  ...tenantOptions.value
    .filter((o) => o.value !== user.value?.provider_id)
    .map((o) => ({ value: String(o.value), label: o.label })),
]);
const moveTarget = computed(() => tenantOf(Number(moveChoice.value) || null));
const showMove = ref(false);
/** Bumped after a move: the groups and permissions cards read the account again. */
const cardsKey = ref(0);
const moving = ref(false);
const moveFacts = ref<{ leaves: string[]; role: string; lastAdmin: boolean; email: string } | null>(null);
async function openMove() {
  const to = moveTarget.value;
  if (!to || !user.value) return;
  const from = user.value.provider_id ?? null;
  const [mine, all, people, check] = await Promise.all([
    GroupsApi.forUser(id.value).catch((): UserGroup[] => []),
    GroupsApi.list().catch((): Group[] => []),
    user.value.role === 'admin' && from !== null
      ? UsersApi.list()
          .then((p) => p.items)
          .catch((): User[] => [])
      : Promise.resolve<User[]>([]),
    AuthApi.checkAccount({ email: user.value.email, for: 'new', tenant: to.id }).catch((): AccountCheckAnswer => ({})),
  ]);
  const tenantOfGroup = new Map(all.map((g): [number, number | null] => [g.id, g.provider_id ?? null]));
  const own = heldRole.value;
  moveFacts.value = {
    leaves: mine.filter((g) => !inTenant({ provider_id: tenantOfGroup.get(g.id) ?? null }, to.id)).map((g) => g.name),
    role: own && user.value.role !== 'admin' && !inTenant(own, to.id) ? roleName(own, locale.value) : '',
    lastAdmin:
      user.value.role === 'admin' &&
      from !== null &&
      !people.some((p) => p.id !== id.value && p.role === 'admin' && p.provider_id === from),
    // Its refusals are about a NEW account (the address is this one's): not read.
    email: foreignText(String(locale.value), check.warnings?.email?.message ?? ''),
  };
  showMove.value = true;
}
async function confirmMove() {
  const to = moveTarget.value;
  if (!to) return;
  moving.value = true;
  try {
    await UsersApi.update(id.value, { provider_id: to.id });
    showMove.value = false;
    moveChoice.value = '';
    await refreshRole();
    // Its groups and the permissions they gave changed on the server.
    cardsKey.value++;
    toast.success(t('users.tenant.movedOk', { tenant: tenantLabel(to) }));
  } catch (e: unknown) {
    toast.error(extractError(e, t('errors.generic')));
  } finally {
    moving.value = false;
  }
}

onMounted(() => {
  load();
  loadQuota();
  void loadTenants();
});
</script>

<template>
  <div v-if="loading" class="card card-body text-center text-zinc-500"><Spinner /></div>
  <div v-else-if="user" class="space-y-5 max-w-2xl">
    <div class="flex items-center justify-between gap-4 flex-wrap">
      <div>
        <h1 class="text-xl font-semibold flex items-center gap-2">
          {{ personName(user) }}
          <!-- ⚠ The role in words (it printed "user" under the name). -->
          <SourceBadge :source="user.auth_source" data-testid="user-edit-source" />
          <Badge size="xs" data-testid="user-edit-role">{{ roleInForce && user.role !== 'admin' ? roleName(roleInForce, locale) : t(`users.roles.${user.role}`) }}</Badge>
        </h1>
        <p class="text-sm text-zinc-500">{{ user.email }}</p>
      </div>
      <Button variant="ghost" size="sm" @click="router.push({ name: 'users' })">
        <ArrowLeft class="h-4 w-4" />
        {{ t('common.back') }}
      </Button>
    </div>

    <form class="card card-body space-y-3" @submit.prevent="save">
      <!-- The server does not change an account's e-mail (it is the identity an
           SSO sign-in is matched on), so the field is shown, not offered. -->
      <Input v-model="email" type="email" :label="t('common.email')" readonly disabled />
      <Input v-model="displayName" :label="t('users.fields.displayName')" required />
      <Select v-model="role" :options="roleOptions" :label="t('common.role')" :disabled="user.admin_by_group" />
      <p v-if="user.admin_by_group" class="text-xs text-zinc-600 dark:text-zinc-300" data-testid="user-admin-by-group">
        {{ t('users.adminByGroup') }}
      </p>
      <p v-if="user.role !== 'admin' && !heldRole && roleInForce?.group" class="text-xs text-zinc-600 dark:text-zinc-300" data-testid="user-group-role">
        {{ t('groups.userCard.roleFromGroup', { role: roleName(roleInForce, locale), group: roleInForce.group }) }}
      </p>

      <div class="flex justify-between items-center pt-2 gap-2">
        <div class="flex items-center gap-2 flex-wrap">
          <Button type="button" variant="outline" @click="showReset = true">
            <KeyRound class="h-4 w-4" />
            {{ t('users.resetPassword') }}
          </Button>
          <Button
            v-if="user.totp_enabled && user.id !== auth.user?.id"
            type="button"
            variant="outline"
            data-testid="user-reset-2fa"
            @click="showReset2FA = true"
          >
            <ShieldOff class="h-4 w-4" />
            {{ t('users.resetTwoFactor') }}
          </Button>
        </div>
        <div class="flex items-center gap-2">
          <Button type="button" variant="danger" @click="showDelete = true">
            <Trash2 class="h-4 w-4" />
            {{ t('common.delete') }}
          </Button>
          <Button type="submit" :loading="saving">
            <Save class="h-4 w-4" />
            {{ t('common.save') }}
          </Button>
        </div>
      </div>
    </form>

    <!-- The tenant it belongs to, and moving it (the platform operator's;
         GitHub #189). -->
    <div v-if="operator && tenants.length" class="card card-body space-y-3" data-testid="user-tenant">
      <h2 class="flex items-center gap-2 text-base font-semibold">
        <Building2 class="h-4 w-4" /> {{ t('users.fields.tenant') }}
      </h2>
      <p class="text-sm text-zinc-600 dark:text-zinc-300" data-testid="user-tenant-current">
        <i18n-t v-if="currentTenant" keypath="users.tenant.belongsTo" tag="span">
          <template #tenant>
            <RouterLink
              :to="{ name: 'tenants.edit', params: { id: currentTenant.id } }"
              class="font-medium underline"
            ><bdi>{{ tenantLabel(currentTenant) }}</bdi></RouterLink>
          </template>
        </i18n-t>
        <span v-else>{{ t('users.tenant.none') }}</span>
      </p>
      <div class="flex items-end gap-2 flex-wrap">
        <Select
          v-model="moveChoice"
          :options="moveOptions"
          :label="t('users.tenant.moveTo')"
          class="min-w-64"
          name="user-tenant-choice"
          data-testid="user-tenant-choice"
        />
        <Button type="button" variant="outline" :disabled="!moveTarget" data-testid="user-tenant-move" @click="openMove">
          <ArrowRightLeft class="h-4 w-4" />
          {{ t('users.tenant.move') }}
        </Button>
      </div>
    </div>

    <div
      v-if="user.enabled === false"
      class="card card-body space-y-3"
      :class="pending ? 'border-amber-300 dark:border-amber-700' : ''"
      data-testid="user-account-off"
    >
      <p class="text-sm" data-testid="user-account-off-about">{{ offAbout }}</p>
      <div class="flex justify-end">
        <Button type="button" :loading="enabling" data-testid="user-account-enable" @click="enableAccount">
          <ShieldCheck class="h-4 w-4" />
          {{ pending ? t('users.account.approve') : t('users.account.enable') }}
        </Button>
      </div>
    </div>

    <div
      v-if="user.email_unconfirmed"
      class="card card-body space-y-3 border-amber-300 dark:border-amber-700"
      data-testid="user-address"
    >
      <h2 class="text-base font-semibold">{{ t('users.address.title') }}</h2>
      <p class="text-sm text-zinc-600 dark:text-zinc-300">{{ t('users.address.about', { email: user.email }) }}</p>
      <div class="flex justify-end">
        <Button type="button" variant="outline" data-testid="user-address-confirm" @click="showConfirmAddress = true">
          <ShieldCheck class="h-4 w-4" />
          {{ t('users.address.confirm') }}
        </Button>
      </div>
    </div>

    <div
      v-if="wanted"
      class="card card-body space-y-3"
      :class="wanted.mailed ? '' : 'border-amber-300 dark:border-amber-700'"
      data-testid="user-new-address"
    >
      <h2 class="text-base font-semibold">{{ t('users.newAddress.title') }}</h2>
      <p class="text-sm text-zinc-600 dark:text-zinc-300">
        {{ t(wanted.mailed ? 'users.newAddress.aboutMailed' : 'users.newAddress.about', { email: wanted.email }) }}
      </p>
      <div class="flex flex-wrap justify-end gap-2">
        <Button type="button" variant="ghost" :loading="decidingAddress" data-testid="user-new-address-decline" @click="decideAddress(false)">
          {{ t('users.newAddress.decline') }}
        </Button>
        <Button type="button" variant="outline" data-testid="user-new-address-confirm" @click="showAcceptAddress = true">
          <ShieldCheck class="h-4 w-4" />
          {{ t('users.address.confirm') }}
        </Button>
      </div>
    </div>

    <div v-if="user.sso_linked || user.linked_by?.length" class="card card-body space-y-3" data-testid="user-sso">
      <h2 class="text-base font-semibold">{{ t('users.sso.title') }}</h2>
      <p class="text-sm text-zinc-600 dark:text-zinc-300">{{ t('users.sso.linked') }}</p>
      <div class="flex justify-end">
        <Button type="button" variant="outline" data-testid="user-sso-unlink" @click="showUnlink = true">
          <Unlink class="h-4 w-4" />
          {{ t('users.sso.unlink') }}
        </Button>
      </div>
    </div>

    <!-- Per-user permissions (backend internal/perm). Keyed on the SAVED
         role, not the form's: the card describes what the server holds. -->
    <UserRolesCard :key="`roles-${cardsKey}`" :user-id="user.id" :role="user.role" :custom-role="user.role !== 'admin' ? roleInForce : null" />

    <!-- Groups (backend internal/group): folder access and a role for
         everyone in them. Changing them can move the role in force. -->
    <UserGroupsCard
      :key="`groups-${cardsKey}`"
      :user-id="user.id"
      :user-name="personName(user)"
      :tenant-id="operator ? (user.provider_id ?? null) : undefined"
      @changed="refreshRole"
    />

    <!-- koru:k3 — storage quota -->
    <div class="card card-body space-y-3">
      <div class="flex items-center justify-between gap-2">
        <h2 class="flex items-center gap-2 text-base font-semibold">
          <Database class="h-4 w-4" /> {{ t('users.quota.title') }}
        </h2>
        <Badge v-if="quotaSnap?.unlimited" tone="sky">{{ t('quota.unlimited') }}</Badge>
      </div>

      <template v-if="quotaSnap">
        <div
          v-if="!quotaSnap.unlimited"
          class="relative h-2 w-full overflow-hidden rounded-full bg-zinc-200 dark:bg-zinc-700"
          aria-hidden="true"
        >
          <span
            class="absolute inset-y-0 start-0 transition-all duration-300"
            :class="quotaBarClass"
            :style="{ width: `${Math.min(100, quotaSnap.percent_used)}%` }"
          />
        </div>
        <p class="text-sm text-zinc-600 dark:text-zinc-300 tabular-nums">
          <template v-if="quotaSnap.unlimited">
            {{ t('quota.usedIs', { used: formatBytes(quotaSnap.used_bytes, locale) }) }}
          </template>
          <template v-else>
            {{
              t('quota.usedOf', {
                used: formatBytes(quotaSnap.used_bytes, locale),
                quota: formatBytes(quotaSnap.quota_bytes, locale),
                percent: formatPercent(quotaSnap.percent_used, locale),
              })
            }}
          </template>
        </p>
      </template>
      <p v-else-if="!quotaReadable" class="text-xs text-zinc-500 dark:text-zinc-400">
        {{ t('users.quota.noRead') }}
      </p>

      <div class="flex items-end gap-2 flex-wrap">
        <QuotaField
          :model-value="quotaBytes"
          name="user-quota"
          :error="quotaErr"
          :check="quotaTried"
          @update:model-value="(v: number) => ((quotaBytes = v), (quotaErr = null))"
        />
        <Button type="button" :loading="quotaSaving" @click="saveQuota">
          <Save class="h-4 w-4" />
          {{ t('common.save') }}
        </Button>
        <Button type="button" variant="outline" :loading="quotaRecomputing" @click="recomputeQuota">
          <RefreshCcw class="h-4 w-4" />
          {{ t('users.quota.recompute') }}
        </Button>
      </div>
    </div>

    <ResetPasswordModal :user="showReset ? user : null" @close="showReset = false" />
    <ResetTwoFactorModal :user="showReset2FA ? user : null" @close="showReset2FA = false" @done="user.totp_enabled = false" />

    <Modal v-model="showUnlink" :title="t('users.sso.unlink')" size="sm">
      <p class="text-sm">{{ t('users.sso.unlinkConfirm', { email: user.email }) }}</p>
      <template #footer>
        <Button variant="ghost" @click="showUnlink = false">{{ t('common.cancel') }}</Button>
        <Button :loading="unlinking" data-testid="user-sso-unlink-confirm" @click="unlinkSSO">
          {{ t('users.sso.unlink') }}
        </Button>
      </template>
    </Modal>

    <Modal v-model="showConfirmAddress" :title="t('users.address.confirm')" size="sm">
      <p class="text-sm">{{ t('users.address.confirmAsk', { email: user.email }) }}</p>
      <template #footer>
        <Button variant="ghost" @click="showConfirmAddress = false">{{ t('common.cancel') }}</Button>
        <Button :loading="confirmingAddress" data-testid="user-address-confirm-yes" @click="confirmAddress">
          {{ t('users.address.confirm') }}
        </Button>
      </template>
    </Modal>

    <Modal v-model="showAcceptAddress" :title="t('users.address.confirm')" size="sm">
      <p class="text-sm">{{ t('users.address.confirmAsk', { email: wanted?.email ?? '' }) }}</p>
      <template #footer>
        <Button variant="ghost" @click="showAcceptAddress = false">{{ t('common.cancel') }}</Button>
        <Button :loading="decidingAddress" data-testid="user-new-address-confirm-yes" @click="decideAddress(true)">
          {{ t('users.address.confirm') }}
        </Button>
      </template>
    </Modal>

    <Modal v-model="showMove" :title="t('users.tenant.moveTitle', { name: personName(user), tenant: moveTarget ? tenantLabel(moveTarget) : '' })" size="md">
      <div v-if="moveTarget && moveFacts" class="space-y-2 text-sm" data-testid="user-tenant-move-facts">
        <p>{{ t('users.tenant.moveAbout') }}</p>
        <ul class="list-disc ps-5 space-y-1">
          <li data-testid="user-tenant-move-reach">{{ t('users.tenant.moveReach', { tenant: tenantLabel(moveTarget) }) }}</li>
          <li v-if="moveFacts.leaves.length" data-testid="user-tenant-move-groups">
            {{ t('users.tenant.moveGroups', { groups: moveFacts.leaves.join(', ') }) }}
          </li>
          <li v-if="moveFacts.role" data-testid="user-tenant-move-role">
            {{ t('users.tenant.moveRole', { role: moveFacts.role, tenant: tenantLabel(moveTarget) }) }}
          </li>
          <li v-if="user.sso_linked" data-testid="user-tenant-move-sso">{{ t('users.tenant.moveSso') }}</li>
          <li data-testid="user-tenant-move-sessions">{{ t('users.tenant.moveSessions') }}</li>
          <li v-if="moveFacts.lastAdmin && currentTenant" class="text-amber-700 dark:text-amber-300" data-testid="user-tenant-move-last-admin">
            {{ t('users.tenant.moveLastAdmin', { tenant: tenantLabel(currentTenant) }) }}
          </li>
          <li v-if="moveFacts.email" class="text-amber-700 dark:text-amber-300" data-testid="user-tenant-move-email">{{ moveFacts.email }}</li>
        </ul>
      </div>
      <template #footer>
        <Button variant="ghost" @click="showMove = false">{{ t('common.cancel') }}</Button>
        <Button :loading="moving" data-testid="user-tenant-move-confirm" @click="confirmMove">
          {{ t('users.tenant.move') }}
        </Button>
      </template>
    </Modal>

    <Modal v-model="showDelete" :title="t('common.delete')" size="sm">
      <p class="text-sm">{{ t('users.deleteConfirm', { email: user.email }) }}</p>
      <template #footer>
        <Button variant="ghost" @click="showDelete = false">{{ t('common.cancel') }}</Button>
        <Button variant="danger" :loading="deleting" @click="confirmDelete">
          {{ t('common.yesDelete') }}
        </Button>
      </template>
    </Modal>
  </div>
</template>
