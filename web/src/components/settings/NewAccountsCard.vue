<script setup lang="ts">
/**
 * Admin → Settings → New accounts (task #400, GitHub discussion #148).
 *
 * ONE setting for every account filex opens by itself: a sign-up on the
 * sign-in page, and a first sign-in through OIDC, LDAP, PAM, Windows or the
 * header proxy. An account an administrator creates or invites is not touched
 * by it. Two halves:
 *
 *   - sign-up: whether the sign-in page offers "Create an account" (off unless
 *     switched on), whether an administrator approves each one (on) and
 *     whether the address is confirmed first (on; it needs working mail);
 *   - what a new account starts with: a role, groups to join, access to
 *     storages or folders of them (Viewer, Editor, Owner), and a folder of its
 *     own (off unless switched on), any of them, all of them, or none;
 *   - the storage quota it starts with (GitHub #152): one for every new
 *     account, Unlimited by default, and any role's own, which wins. This one
 *     part reaches the accounts an administrator makes too: the Add user form
 *     fills it in (GET /api/admin/users/starting-quota).
 *
 * The server checks and applies it (backend auth.StartNewAccount) and says
 * what it means (`summary`, NewAccountsSummary at the top). A refusal names
 * its field - and its access row - and is said under it. The access rows
 * offer only storages with per-item access control on: every other storage is
 * open to every account already.
 */
import { computed, onMounted, reactive, ref } from 'vue';
import { RouterLink } from 'vue-router';
import { useI18n } from 'vue-i18n';
import { Plus, Save, Trash2, UserPlus } from 'lucide-vue-next';
import { ChoiceButtons, type ChoiceOption } from '@brftech/filex-core';

import {
  NewAccountsApi,
  type NewAccountsAccess,
  type NewAccountsField,
  type NewAccountsLevel,
  type NewAccountsSettings,
} from '@/api/newAccounts';
import { GroupsApi, type Group } from '@/api/groups';
import { RolesApi, type PermissionRule } from '@/api/roles';
import { StoragesApi } from '@/api/storages';
import type { StorageRef } from '@/api/types';
import { extractError } from '@/api/client';
import { roleName } from '@/lib/roleName';
import { useToastStore } from '@/stores/toast';

import Button from '@/components/ui/Button.vue';
import Input from '@/components/ui/Input.vue';
import Select from '@/components/ui/Select.vue';
import Toggle from '@/components/ui/Toggle.vue';
import QuotaField from '@/components/QuotaField.vue';
import SecurityOffNote from '@/components/ui/SecurityOffNote.vue';
import NewAccountsSummary from '@/components/settings/NewAccountsSummary.vue';

const { t, locale } = useI18n();
const toast = useToastStore();

const loaded = ref<NewAccountsSettings | null>(null);
const loadError = ref('');
const saving = ref(false);

const rules = ref<PermissionRule[]>([]);
const groups = ref<Group[]>([]);
const storages = ref<StorageRef[]>([]);

/** What the form holds; the server's copy is `loaded`. */
const draft = reactive({
  enabled: false,
  approval: true,
  verifyEmail: true,
  role: '',
  groups: [] as string[],
  access: [] as NewAccountsAccess[],
  /* The own folder: made under folderParent of folderStorage, named after the
   * account's uid (backend auth.MakeHomeFolder). */
  folderOn: false,
  folderStorage: 0,
  folderParent: '',
  /* The storage quota, in bytes (QuotaField: 0 unlimited, -1 a limit with no
   * size yet), and the roles with their own; `key` only keeps a row's field. */
  quota: 0,
  roleQuotas: [] as { key: number; role: string; bytes: number }[],
});
let rowKey = 0;
/** A save was tried: a limit with no size is said under its box. */
const quotaTried = ref(false);

/** The server's refusal, under the field (and access row) it is about. */
const refusal = ref<{ field: NewAccountsField; index?: number; message: string } | null>(null);
const errorOf = (field: NewAccountsField, index?: number) =>
  refusal.value && refusal.value.field === field && (index === undefined || refusal.value.index === index)
    ? refusal.value.message
    : null;

function take(s: NewAccountsSettings) {
  loaded.value = s;
  draft.enabled = s.registration.enabled;
  draft.approval = s.registration.approval;
  draft.verifyEmail = s.registration.verify_email;
  draft.role = s.role;
  draft.groups = s.groups.map(String);
  draft.access = s.access.map((a) => ({ ...a }));
  draft.folderOn = s.folder !== null;
  draft.folderStorage = s.folder?.storage_id ?? 0;
  draft.folderParent = s.folder?.parent ?? '';
  draft.quota = s.quota_bytes;
  draft.roleQuotas = s.role_quotas.map((q) => ({ key: ++rowKey, role: q.role, bytes: q.quota_bytes }));
  quotaTried.value = false;
}

onMounted(async () => {
  const [settings, roleList, groupList, storageList] = await Promise.all([
    NewAccountsApi.get().catch((e: unknown) => {
      loadError.value = extractError(e, t('errors.generic'));
      return null;
    }),
    RolesApi.listRules().then((r) => r.rules).catch(() => [] as PermissionRule[]),
    GroupsApi.list().catch(() => [] as Group[]),
    StoragesApi.list({ role: 'primary' }).catch(() => [] as StorageRef[]),
  ]);
  rules.value = roleList;
  groups.value = groupList;
  storages.value = storageList;
  if (settings) take(settings);
});

// ⚠ computed: a label built once keeps the language the page opened in.
const roleOptions = computed(() => [
  { value: '', label: t('users.roles.user') },
  { value: 'viewer', label: t('users.roles.viewer') },
  ...rules.value.map((r) => ({ value: `custom:${r.id}`, label: roleName(r, locale.value) })),
]);

/* Groups that make their members administrators are never offered, nor a
 * directory's groups, whose members its sync decides: the server refuses both
 * (auth.startingGroupBar, `admin_group` / `directory_group`), by the same
 * rule. One already chosen stays on the list, so it can be taken off. */
const groupOptions = computed<ChoiceOption[]>(() =>
  groups.value
    .filter((g) => draft.groups.includes(String(g.id)) || (!g.gives_admin && !g.directory_id))
    .map((g) => ({ value: String(g.id), label: g.name })),
);

/** The storages a new account can be given: per-item access control on. */
const rbacStorages = computed(() => storages.value.filter((s) => s.rbac_enabled === true));
/* A row saved before its storage's access control went off keeps its
 * storage on its list, so the row still says where it is. */
const storageOptions = computed(() =>
  storages.value
    .filter((s) => s.rbac_enabled === true || draft.access.some((a) => a.storage_id === s.id))
    .map((s) => ({ value: s.id, label: s.name })),
);

/* The own folder's storage: per-item access control on (on any other storage
 * every account reaches every folder, so none would be anyone's own). The
 * chosen one stays listed if its access control went off since. */
const folderStorageOptions = computed(() =>
  storages.value
    .filter((s) => s.rbac_enabled === true || s.id === draft.folderStorage)
    .map((s) => ({ value: s.id, label: s.name })),
);
function setFolderOn(on: boolean) {
  draft.folderOn = on;
  if (on && !folderStorageOptions.value.some((o) => o.value === draft.folderStorage)) {
    draft.folderStorage = rbacStorages.value[0]?.id ?? 0;
  }
  if (refusal.value?.field === 'folder') refusal.value = null;
}
/** Where a new account's folder lands, as the person setting it up reads it. */
const folderPreview = computed(() => {
  const st = storages.value.find((s) => s.id === draft.folderStorage);
  const parent = draft.folderParent.trim().replace(/^\/+|\/+$/g, '');
  return [st?.name ?? '', parent].filter(Boolean).join('/');
});

/* The roles a quota of its own can be kept for: every built-in role (an
 * administrator's account opens too) and the custom roles. A row's own role
 * stays on its list; the others' are not offered twice (the server refuses
 * `duplicate_role`). A custom role removed since stays, named as gone, so
 * the row can be taken off. */
const quotaRoleChoices = computed(() => [
  { value: 'admin', label: t('users.roles.admin') },
  { value: 'user', label: t('users.roles.user') },
  { value: 'viewer', label: t('users.roles.viewer') },
  ...rules.value.map((r) => ({ value: `custom:${r.id}`, label: roleName(r, locale.value) })),
]);
function quotaRoleOptions(i: number) {
  const mine = draft.roleQuotas[i]?.role;
  const taken = new Set(draft.roleQuotas.filter((_, j) => j !== i).map((q) => q.role));
  const options = quotaRoleChoices.value.filter((o) => !taken.has(o.value));
  if (mine && !options.some((o) => o.value === mine)) options.push({ value: mine, label: t('newAccounts.quota.goneRole') });
  return options;
}
const canAddRoleQuota = computed(() => quotaRoleChoices.value.some((o) => !draft.roleQuotas.some((q) => q.role === o.value)));
function addRoleQuota() {
  const free = quotaRoleChoices.value.find((o) => !draft.roleQuotas.some((q) => q.role === o.value));
  if (!free) return;
  // A new row starts at the quota for every new account: the one it changes.
  draft.roleQuotas.push({ key: ++rowKey, role: free.value, bytes: draft.quota });
}
function removeRoleQuota(i: number) {
  draft.roleQuotas.splice(i, 1);
  if (refusal.value?.field === 'role_quotas') refusal.value = null;
}
function setQuota(v: number) {
  draft.quota = v;
  if (refusal.value?.field === 'quota') refusal.value = null;
}

const levelChoices = computed<ChoiceOption[]>(() =>
  (['viewer', 'editor', 'owner'] as const).map((v) => ({
    value: v,
    label: t(`groups.level.${v}`),
    help: t(`storages.access.levelHelp.${v}`),
  })),
);

function addAccess() {
  const first = rbacStorages.value.find((s) => !draft.access.some((a) => a.storage_id === s.id)) ?? rbacStorages.value[0];
  if (!first) return;
  draft.access.push({ storage_id: first.id, path: '', level: 'viewer' });
}

function removeAccess(i: number) {
  draft.access.splice(i, 1);
  if (refusal.value?.field === 'access') refusal.value = null;
}

/* A multi-tenant install never offers sign-up (the server's decision): the
 * switches stay, and the card says they have no effect there. */
const multiTenant = computed(() => loaded.value?.multi_tenant === true);
const mailNote = computed(() => !multiTenant.value && draft.enabled && draft.verifyEmail && loaded.value?.mail_ready === false);
const passwordNote = computed(() => !multiTenant.value && draft.enabled && loaded.value?.password_login === false);

async function save() {
  if (saving.value) return;
  refusal.value = null;
  // A limit chosen with no size: each such box says so; nothing is sent.
  if (draft.quota < 0 || draft.roleQuotas.some((q) => q.bytes < 0)) {
    quotaTried.value = true;
    return;
  }
  saving.value = true;
  try {
    const next = await NewAccountsApi.put({
      registration: { enabled: draft.enabled, approval: draft.approval, verify_email: draft.verifyEmail },
      role: draft.role,
      groups: draft.groups.map(Number),
      access: draft.access.map((a) => ({ storage_id: a.storage_id, path: a.path.trim(), level: a.level })),
      folder: draft.folderOn && draft.folderStorage ? { storage_id: draft.folderStorage, parent: draft.folderParent.trim() } : null,
      quota_bytes: draft.quota,
      role_quotas: draft.roleQuotas.map((q) => ({ role: q.role, quota_bytes: q.bytes })),
    });
    take(next);
    toast.success(t('newAccounts.saved'));
  } catch (e: unknown) {
    const r = NewAccountsApi.refusalOf(e);
    if (r) refusal.value = { field: r.field, index: r.index, message: r.message || t('errors.generic') };
    else toast.error(extractError(e, t('errors.generic')));
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <section id="new-accounts" class="card card-body space-y-4" data-testid="new-accounts">
    <div>
      <h2 class="flex items-center gap-2 text-base font-semibold">
        <UserPlus class="h-4 w-4" /> {{ t('newAccounts.title') }}
      </h2>
      <p class="text-sm text-zinc-500 dark:text-zinc-400">{{ t('newAccounts.lead') }}</p>
    </div>

    <p v-if="loadError" class="text-sm text-rose-600 dark:text-rose-400">{{ loadError }}</p>

    <template v-else-if="loaded">
      <NewAccountsSummary :summary="loaded.summary" />

      <form class="space-y-4" novalidate @submit.prevent="save">
        <fieldset class="space-y-3 border-t border-zinc-200 pt-3 dark:border-zinc-800">
          <legend class="text-sm font-semibold">{{ t('newAccounts.signup.title') }}</legend>
          <p v-if="multiTenant" class="text-xs text-amber-700 dark:text-amber-400" data-testid="new-accounts-multi-tenant">
            {{ t('newAccounts.signup.multiTenant') }}
          </p>
          <Toggle
            v-model="draft.enabled"
            name="new-accounts-signup"
            :label="t('newAccounts.signup.enabled')"
            :description="t('newAccounts.signup.enabledHint')"
          />
          <p v-if="passwordNote" class="text-xs text-amber-700 dark:text-amber-400" data-testid="new-accounts-password-off">
            {{ t('newAccounts.signup.passwordOff') }}
          </p>
          <Toggle
            v-model="draft.approval"
            name="new-accounts-approval"
            :disabled="!draft.enabled"
            :label="t('newAccounts.signup.approval')"
            :description="t('newAccounts.signup.approvalHint')"
          />
          <SecurityOffNote v-if="draft.enabled && !draft.approval" :risk="t('newAccounts.signup.approvalRisk')" />
          <Toggle
            v-model="draft.verifyEmail"
            name="new-accounts-verify"
            :disabled="!draft.enabled"
            :label="t('newAccounts.signup.verify')"
            :description="t('newAccounts.signup.verifyHint')"
          />
          <p v-if="mailNote" class="text-xs text-amber-700 dark:text-amber-400" data-testid="new-accounts-mail-off">
            {{ t('newAccounts.signup.mailOff') }}
            <RouterLink :to="{ name: 'settings', hash: '#smtp' }" class="font-medium underline" data-testid="new-accounts-mail-fix">{{ t('newAccounts.signup.mailFix') }}</RouterLink>
          </p>
        </fieldset>

        <fieldset class="space-y-3 border-t border-zinc-200 pt-3 dark:border-zinc-800">
          <legend class="text-sm font-semibold">{{ t('newAccounts.start.title') }}</legend>
          <p class="text-xs text-zinc-500 dark:text-zinc-400">{{ t('newAccounts.start.lead') }}</p>

          <Select
            :model-value="draft.role"
            :options="roleOptions"
            @update:model-value="(v) => (draft.role = String(v ?? ''))"
            :label="t('newAccounts.start.role')"
            :hint="t('newAccounts.start.roleHint')"
            :error="errorOf('role')"
            name="new-accounts-role"
            class="max-w-md"
            data-testid="new-accounts-role"
          />

          <div class="space-y-1">
            <p id="new-accounts-groups-label" class="text-sm font-medium text-zinc-800 dark:text-zinc-100">{{ t('newAccounts.start.groups') }}</p>
            <ChoiceButtons
              v-if="groupOptions.length"
              :options="groupOptions"
              :model-value="draft.groups"
              multi
              :invalid="!!errorOf('groups')"
              aria-labelledby="new-accounts-groups-label"
              testid="new-accounts-groups"
              testid-prefix="new-accounts-group"
              @update:model-value="(v: string | string[]) => (draft.groups = Array.isArray(v) ? v : [v])"
            />
            <p v-else class="text-xs text-zinc-500 dark:text-zinc-400">{{ t('newAccounts.start.noGroups') }}</p>
            <p class="text-xs text-zinc-500 dark:text-zinc-400">{{ t('newAccounts.start.groupsHint') }}</p>
            <p v-if="errorOf('groups')" class="text-xs text-rose-600 dark:text-rose-400" data-testid="new-accounts-groups-error">{{ errorOf('groups') }}</p>
          </div>

          <div class="space-y-2">
            <p class="text-sm font-medium text-zinc-800 dark:text-zinc-100">{{ t('newAccounts.start.access') }}</p>
            <p class="text-xs text-zinc-500 dark:text-zinc-400">
              {{ rbacStorages.length ? t('newAccounts.start.accessHint') : t('newAccounts.start.noRbac') }}
            </p>
            <div
              v-for="(a, i) in draft.access"
              :key="i"
              class="space-y-2 rounded-lg border border-zinc-200 p-3 dark:border-zinc-800"
              :data-testid="`new-accounts-access-${i}`"
            >
              <div class="flex flex-wrap items-end gap-2">
                <Select
                  :model-value="a.storage_id"
                  :options="storageOptions"
                  @update:model-value="(v) => (a.storage_id = Number(v))"
                  :label="t('newAccounts.start.storage')"
                  :name="`new-accounts-access-${i}-storage`"
                  size="sm"
                  class="min-w-40 flex-1"
                />
                <Input
                  v-model="a.path"
                  :label="t('newAccounts.start.folder')"
                  :placeholder="t('grants.wholeStorage')"
                  :name="`new-accounts-access-${i}-path`"
                  size="sm"
                  class="min-w-40 flex-1"
                />
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  :aria-label="t('newAccounts.start.remove')"
                  :title="t('newAccounts.start.remove')"
                  :data-testid="`new-accounts-access-${i}-remove`"
                  @click="removeAccess(i)"
                >
                  <Trash2 class="h-4 w-4" />
                </Button>
              </div>
              <ChoiceButtons
                :options="levelChoices"
                :model-value="a.level"
                segmented
                :aria-label="t('newAccounts.start.level')"
                :testid="`new-accounts-access-${i}-level`"
                :testid-prefix="`new-accounts-access-${i}-level`"
                @update:model-value="(v: string | string[]) => (a.level = v as NewAccountsLevel)"
              />
              <p v-if="errorOf('access', i)" class="text-xs text-rose-600 dark:text-rose-400" :data-testid="`new-accounts-access-${i}-error`">
                {{ errorOf('access', i) }}
              </p>
            </div>
            <p
              v-if="errorOf('access') && refusal?.index === undefined"
              class="text-xs text-rose-600 dark:text-rose-400"
              data-testid="new-accounts-access-error"
            >
              {{ errorOf('access') }}
            </p>
            <Button
              v-if="rbacStorages.length"
              type="button"
              variant="outline"
              size="sm"
              data-testid="new-accounts-access-add"
              @click="addAccess"
            >
              <Plus class="h-4 w-4" /> {{ t('newAccounts.start.addAccess') }}
            </Button>
          </div>

          <div class="space-y-2" data-testid="new-accounts-folder">
            <Toggle
              :model-value="draft.folderOn"
              name="new-accounts-folder"
              :disabled="!draft.folderOn && !rbacStorages.length"
              :label="t('newAccounts.start.ownFolder')"
              :description="rbacStorages.length || draft.folderOn ? t('newAccounts.start.ownFolderHint') : t('newAccounts.start.noRbac')"
              @update:model-value="(v: boolean) => setFolderOn(v)"
            />
            <div v-if="draft.folderOn" class="space-y-2 rounded-lg border border-zinc-200 p-3 dark:border-zinc-800">
              <div class="flex flex-wrap items-end gap-2">
                <Select
                  :model-value="draft.folderStorage"
                  :options="folderStorageOptions"
                  @update:model-value="(v) => (draft.folderStorage = Number(v))"
                  :label="t('newAccounts.start.storage')"
                  name="new-accounts-folder-storage"
                  size="sm"
                  class="min-w-40 flex-1"
                  data-testid="new-accounts-folder-storage"
                />
                <Input
                  v-model="draft.folderParent"
                  :label="t('newAccounts.start.ownFolderParent')"
                  :placeholder="t('newAccounts.start.ownFolderRoot')"
                  name="new-accounts-folder-parent"
                  size="sm"
                  class="min-w-40 flex-1"
                  data-testid="new-accounts-folder-parent"
                />
              </div>
              <p class="text-xs text-zinc-500 dark:text-zinc-400" data-testid="new-accounts-folder-preview">
                {{ t('newAccounts.start.ownFolderPreview', { path: folderPreview }) }}
              </p>
            </div>
            <p v-if="errorOf('folder')" class="text-xs text-rose-600 dark:text-rose-400" data-testid="new-accounts-folder-error">{{ errorOf('folder') }}</p>
          </div>
        </fieldset>

        <fieldset class="space-y-3 border-t border-zinc-200 pt-3 dark:border-zinc-800" data-testid="new-accounts-quota">
          <legend class="text-sm font-semibold">{{ t('newAccounts.quota.title') }}</legend>
          <p class="text-xs text-zinc-500 dark:text-zinc-400">{{ t('newAccounts.quota.lead') }}</p>

          <QuotaField
            :model-value="draft.quota"
            name="new-accounts-quota-all"
            :label="t('newAccounts.quota.general')"
            :error="errorOf('quota')"
            :check="quotaTried"
            @update:model-value="setQuota"
          />

          <div class="space-y-2">
            <p class="text-sm font-medium text-zinc-800 dark:text-zinc-100">{{ t('newAccounts.quota.roles') }}</p>
            <p class="text-xs text-zinc-500 dark:text-zinc-400">{{ t('newAccounts.quota.rolesHint') }}</p>
            <div
              v-for="(q, i) in draft.roleQuotas"
              :key="q.key"
              class="space-y-2 rounded-lg border border-zinc-200 p-3 dark:border-zinc-800"
              :data-testid="`new-accounts-role-quota-${i}`"
            >
              <div class="flex flex-wrap items-end gap-2">
                <Select
                  :model-value="q.role"
                  :options="quotaRoleOptions(i)"
                  @update:model-value="(v) => (q.role = String(v ?? ''))"
                  :label="t('newAccounts.quota.role')"
                  :name="`new-accounts-role-quota-${i}-role`"
                  size="sm"
                  class="min-w-40"
                />
                <QuotaField
                  :model-value="q.bytes"
                  :name="`new-accounts-role-quota-${i}-size`"
                  size="sm"
                  :check="quotaTried"
                  @update:model-value="(v: number) => (q.bytes = v)"
                />
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  :aria-label="t('newAccounts.quota.removeRole')"
                  :title="t('newAccounts.quota.removeRole')"
                  :data-testid="`new-accounts-role-quota-${i}-remove`"
                  @click="removeRoleQuota(i)"
                >
                  <Trash2 class="h-4 w-4" />
                </Button>
              </div>
              <p v-if="errorOf('role_quotas', i)" class="text-xs text-rose-600 dark:text-rose-400" :data-testid="`new-accounts-role-quota-${i}-error`">
                {{ errorOf('role_quotas', i) }}
              </p>
            </div>
            <Button
              v-if="canAddRoleQuota"
              type="button"
              variant="outline"
              size="sm"
              data-testid="new-accounts-role-quota-add"
              @click="addRoleQuota"
            >
              <Plus class="h-4 w-4" /> {{ t('newAccounts.quota.addRole') }}
            </Button>
          </div>
        </fieldset>

        <div class="flex justify-end pt-1">
          <Button type="submit" :loading="saving" data-testid="new-accounts-save">
            <Save class="h-4 w-4" />
            {{ t('common.save') }}
          </Button>
        </div>
      </form>
    </template>
  </section>
</template>
