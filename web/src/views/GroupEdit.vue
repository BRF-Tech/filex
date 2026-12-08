<script setup lang="ts">
/**
 * One group (admin.users): its name, its role, the SSO and LDAP groups whose
 * people are members too, where it comes from (directory sync), its members, and the folders it can reach. The server holds the
 * lines — a delegated administrator gives only roles whose permissions they
 * hold, never changes their own membership, and never edits the SSO links
 * (an administrator's) — and a refusal comes back as a toast.
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import { RouterLink, useRoute, useRouter } from 'vue-router';
import { useI18n } from 'vue-i18n';
import { ArrowLeft, Save, Trash2, UsersRound, FolderLock, UserPlus, Info, TriangleAlert } from 'lucide-vue-next';

import { GroupsApi, type GroupDetail, type GroupGrant, type GroupMember } from '@/api/groups';
import GrantPlace from '@/components/GrantPlace.vue';
import { RolesApi, type PermissionRule } from '@/api/roles';
import { UsersApi } from '@/api/users';
import type { User } from '@/api/types';
import { extractError } from '@/api/client';
import { useToastStore } from '@/stores/toast';
import { useAuthStore } from '@/stores/auth';
import { DataTable, personName, type ContextAction, type DataColumn } from '@brftech/filex-core';
import Button from '@/components/ui/Button.vue';
import Badge from '@/components/ui/Badge.vue';
import SourceBadge from '@/components/SourceBadge.vue';
import Input from '@/components/ui/Input.vue';
import Select from '@/components/ui/Select.vue';
import Textarea from '@/components/ui/Textarea.vue';
import Modal from '@/components/ui/Modal.vue';
import Spinner from '@/components/ui/Spinner.vue';

const { t } = useI18n();
const route = useRoute();
const router = useRouter();
const toast = useToastStore();
const auth = useAuthStore();

const id = computed(() => Number(route.params.id));
const detail = ref<GroupDetail | null>(null);
const roles = ref<PermissionRule[]>([]);
/** The custom roles were listed (an answer, not the fallback after a refusal). */
const rolesListed = ref(false);
const loading = ref(true);
const saving = ref(false);

const name = ref('');
const description = ref('');
/** "" is no role; otherwise the role's id. */
const roleId = ref<string>('');
const priority = ref<number>(0);
/** One SSO group per line. */
const ssoText = ref('');
/** One LDAP group per line: a DN or a common name. */
const ldapText = ref('');

async function load() {
  loading.value = true;
  try {
    const [d, rs] = await Promise.all([
      GroupsApi.get(id.value),
      RolesApi.listRules().catch(() => null),
    ]);
    roles.value = rs?.rules ?? [];
    rolesListed.value = rs != null;
    apply(d);
  } catch (e) {
    toast.error(extractError(e, t('errors.generic')));
    router.replace({ name: 'groups' });
  } finally {
    loading.value = false;
  }
}
onMounted(load);

function apply(d: GroupDetail) {
  detail.value = d;
  name.value = d.group.name;
  description.value = d.group.description;
  roleId.value = d.group.gives_admin ? ADMIN : d.group.role_id == null ? '' : String(d.group.role_id);
  priority.value = d.group.priority ?? 0;
  ssoText.value = linkText(d, 'sso');
  ldapText.value = linkText(d, 'ldap');
}

function linkText(d: GroupDetail, kind: string): string {
  return d.group.links
    .filter((l) => l.kind === kind)
    .map((l) => l.value)
    .join('\n');
}

function ssoValues(raw: string): string[] {
  // One per line, and nothing else separates: a directory's group name can
  // hold spaces and commas.
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(/\r?\n/)) {
    const v = part.trim();
    if (v && !seen.has(v)) {
      seen.add(v);
      out.push(v);
    }
  }
  return out;
}

// The group makes its members administrators instead of giving a role
// (gives_admin): offered to a full administrator only - the server refuses
// anyone else - and shown to others when the group already does.
const ADMIN = 'admin';
const roleOptions = computed(() => [
  { value: '', label: t('groups.fields.noRole') },
  ...(auth.isAdmin || roleId.value === ADMIN ? [{ value: ADMIN, label: t('groups.fields.adminRole') }] : []),
  ...roles.value.map((r) => ({ value: String(r.id), label: r.enabled ? r.name : `${r.name} (${t('permissions.rules.disabled')})` })),
]);
// A group's role is a custom role (or Administrator): User and Viewer are the
// built-in levels of a person with no role, never in this list. With no custom
// role yet the list is "No role" and "Administrator" only, which reads like a
// fault (GitHub #160), so an administrator - the one who can make a role, on
// Roles - is told so, with the way there (docs/GROUPS.md → The role).
const noCustomRoles = computed(() => auth.isAdmin && rolesListed.value && roles.value.length === 0);

async function save() {
  if (!detail.value) return;
  saving.value = true;
  try {
    // Links of kinds this page does not edit are kept as they are.
    const other = detail.value.group.links.filter((l) => l.kind !== 'sso' && l.kind !== 'ldap');
    apply(
      await GroupsApi.update(id.value, {
        name: name.value.trim(),
        description: description.value.trim(),
        role_id: roleId.value === '' || roleId.value === ADMIN ? null : Number(roleId.value),
        gives_admin: roleId.value === ADMIN,
        priority: Number(priority.value) || 0,
        links: [
          ...other,
          ...ssoValues(ssoText.value).map((value) => ({ kind: 'sso', value })),
          ...ssoValues(ldapText.value).map((value) => ({ kind: 'ldap', value })),
        ],
      }),
    );
    toast.success(t('groups.savedOk'));
  } catch (e) {
    toast.error(extractError(e, t('errors.generic')));
  } finally {
    saving.value = false;
  }
}

// ── delete ──
const showDelete = ref(false);

// ── where it comes from (directory sync) ──
const synced = computed(() => !!detail.value?.group.directory_id && detail.value.group.directory_state !== 'removed');
const removed = computed(() => detail.value?.group.directory_state === 'removed');
const detaching = ref(false);
async function detach() {
  detaching.value = true;
  try {
    apply(await GroupsApi.detach(id.value));
    toast.success(t('groups.directory.kept'));
  } catch (e) {
    toast.error(extractError(e, t('errors.generic')));
  } finally {
    detaching.value = false;
  }
}
const deleting = ref(false);
async function confirmDelete() {
  deleting.value = true;
  try {
    await GroupsApi.remove(id.value);
    toast.success(t('groups.deletedOk'));
    router.replace({ name: 'groups' });
  } catch (e) {
    toast.error(extractError(e, t('errors.generic')));
  } finally {
    deleting.value = false;
    showDelete.value = false;
  }
}

// ── members ──
const memberQuery = ref('');
const suggestions = ref<User[]>([]);
let searchTimer: ReturnType<typeof setTimeout> | undefined;
onBeforeUnmount(() => searchTimer && clearTimeout(searchTimer));
const memberIds = computed(() => new Set((detail.value?.members ?? []).map((m) => m.user_id)));

function onMemberInput() {
  const q = memberQuery.value.trim();
  if (searchTimer) clearTimeout(searchTimer);
  if (!q) {
    suggestions.value = [];
    return;
  }
  searchTimer = setTimeout(async () => {
    try {
      const page = await UsersApi.list({ q });
      // Matched here too, not only by the server: a server that ignores
      // ?q= answers with everyone, and the first eight of those are not
      // the person being looked for.
      const term = q.toLocaleLowerCase();
      suggestions.value = page.items
        .filter((u) => !memberIds.value.has(u.id))
        .filter((u) => [u.email, u.display_name, u.username].some((s) => (s ?? '').toLocaleLowerCase().includes(term)))
        .slice(0, 8);
    } catch {
      suggestions.value = [];
    }
  }, 180);
}

async function addMember(u: User) {
  suggestions.value = [];
  memberQuery.value = '';
  try {
    apply(await GroupsApi.addMembers(id.value, [u.id]));
  } catch (e) {
    toast.error(extractError(e, t('errors.generic')));
  }
}

async function removeMember(m: GroupMember) {
  // One who is in it through SSO is back at their next sign-in while the
  // identity provider still says so — say it before, not after.
  const msg =
    m.source === 'sso'
      ? t('groups.removeSsoConfirm', { name: m.name })
      : m.source === 'ldap'
        ? t('groups.removeLdapConfirm', { name: m.name })
        : t('groups.removeConfirm', { name: m.name });
  if (!confirm(msg)) return;
  try {
    apply(await GroupsApi.removeMember(id.value, m.user_id));
  } catch (e) {
    toast.error(extractError(e, t('errors.generic')));
  }
}

const levelLabel = (l: string) => t(`groups.level.${l}`);

/* Members and folders are THE table too (DataTable, docs/CONTRIBUTING.md →
 * "One table"), each remembered under its own id. */
const memberColumns = computed<DataColumn<GroupMember>[]>(() => [
  { id: 'name', label: t('common.name'), sortable: true, width: 260, sortValue: (m) => m.name.toLocaleLowerCase() },
  { id: 'role', label: t('common.role'), sortable: true, width: 140, sortValue: (m) => m.role },
  { id: 'source', label: t('groups.sourceColumn'), sortable: true, width: 140, sortValue: (m) => m.source },
]);
function memberActions(_m: GroupMember): ContextAction[] {
  return [{ key: 'remove', label: t('groups.remove'), icon: 'delete', danger: true }];
}
function onMemberAction(key: string, m: GroupMember) {
  if (key === 'remove') removeMember(m);
}
const grantColumns = computed<DataColumn<GroupGrant>[]>(() => [
  {
    id: 'path',
    label: t('common.path'),
    sortable: true,
    width: 360,
    sortValue: (g) => `${g.storage_name}://${g.path_prefix || ''}`,
  },
  { id: 'level', label: t('groups.levelColumn'), sortable: true, width: 160, sortValue: (g) => g.level },
]);
</script>

<template>
  <div v-if="loading" class="card card-body text-center text-zinc-500"><Spinner /></div>
  <div v-else-if="detail" class="space-y-5 max-w-2xl">
    <div class="flex items-center justify-between gap-4 flex-wrap">
      <div>
        <h1 class="text-xl font-semibold flex items-center gap-2"><UsersRound class="h-5 w-5" /> {{ detail.group.name }}</h1>
        <p class="text-sm text-zinc-500">{{ t('groups.members', { count: detail.members.length }, detail.members.length) }}</p>
      </div>
      <Button variant="ghost" size="sm" @click="router.push({ name: 'groups' })">
        <ArrowLeft class="h-4 w-4 rtl:rotate-180" /> {{ t('common.back') }}
      </Button>
    </div>

    <div v-if="synced" class="card card-body text-sm flex gap-2" data-testid="group-synced">
      <Info class="h-4 w-4 shrink-0 mt-0.5 text-[var(--fe-brand)]" />
      <p>{{ t('groups.directory.synced', { name: detail.group.directory_name }) }}</p>
    </div>
    <div v-else-if="removed" class="card card-body text-sm space-y-2 border-amber-300 dark:border-amber-700" data-testid="group-directory-removed">
      <p class="flex gap-2"><TriangleAlert class="h-4 w-4 shrink-0 mt-0.5 text-amber-600" /> {{ t('groups.directory.removedBody', { name: detail.group.directory_name }) }}</p>
      <div v-if="auth.isAdmin" class="flex gap-2 flex-wrap">
        <Button size="sm" variant="outline" :loading="detaching" data-testid="group-detach" @click="detach">{{ t('groups.directory.keep') }}</Button>
        <Button size="sm" variant="danger" @click="showDelete = true">{{ t('common.delete') }}</Button>
      </div>
    </div>

    <form class="card card-body space-y-3" data-testid="group-form" @submit.prevent="save">
      <Input v-model="name" :label="t('groups.fields.name')" required />
      <Input v-model="description" :label="t('groups.fields.description')" />
      <Select
        v-model="roleId"
        :options="roleOptions"
        :label="t('groups.fields.role')"
        :hint="roleId === ADMIN ? t('groups.fields.adminHint') : t('groups.fields.roleHint')"
        :disabled="roleId === ADMIN && !auth.isAdmin"
        data-testid="group-role"
      />
      <p v-if="noCustomRoles" class="flex gap-1.5 text-xs text-zinc-500 dark:text-zinc-400" data-testid="group-role-none">
        <Info class="h-3.5 w-3.5 shrink-0 mt-0.5" />
        <span>
          {{ t('groups.fields.noCustomRoles') }}
          <RouterLink :to="{ name: 'roles' }" class="text-brand-600 hover:underline dark:text-brand-400" data-testid="group-role-none-link">{{ t('groups.fields.noCustomRolesLink') }}</RouterLink>
        </span>
      </p>
      <Input
        v-if="roleId !== '' && roleId !== ADMIN"
        v-model="priority"
        type="number"
        :min="-1000"
        :max="1000"
        :step="1"
        :label="t('groups.fields.priority')"
        :hint="auth.isAdmin ? t('groups.fields.priorityHint') : t('groups.fields.priorityAdminOnly')"
        :disabled="!auth.isAdmin"
        data-testid="group-priority"
      />
      <Textarea
        v-model="ssoText"
        :rows="3"
        :label="t('groups.fields.sso')"
        :hint="auth.isAdmin ? t('groups.fields.ssoHint') : t('groups.fields.ssoAdminOnly')"
        :disabled="!auth.isAdmin"
        data-testid="group-sso"
      />
      <Textarea
        v-model="ldapText"
        :rows="3"
        :label="t('groups.fields.ldap')"
        :hint="synced ? t('groups.directory.linkHint') : auth.isAdmin ? t('groups.fields.ldapHint') : t('groups.fields.ldapAdminOnly')"
        :disabled="!auth.isAdmin || synced"
        data-testid="group-ldap"
      />

      <div class="flex justify-between items-center pt-2 gap-2">
        <Button type="button" variant="danger" @click="showDelete = true">
          <Trash2 class="h-4 w-4" /> {{ t('common.delete') }}
        </Button>
        <Button type="submit" :loading="saving" data-testid="group-save">
          <Save class="h-4 w-4" /> {{ t('common.save') }}
        </Button>
      </div>
    </form>

    <!-- members -->
    <div class="card card-body space-y-3" data-testid="group-members">
      <h2 class="flex items-center gap-2 text-base font-semibold"><UserPlus class="h-4 w-4" /> {{ t('groups.membersTitle') }}</h2>
      <div class="relative">
        <Input v-model="memberQuery" type="search" :placeholder="t('groups.addMember')" size="sm" @update:model-value="onMemberInput" />
        <ul
          v-if="suggestions.length"
          class="row-box absolute z-10 mt-1 w-full rounded-lg shadow-lg"
        >
          <li v-for="u in suggestions" :key="u.id">
            <button
              type="button"
              class="w-full text-start px-3 py-2 text-sm hover:bg-[var(--fe-bg-hover)]"
              :data-testid="`group-add-${u.id}`"
              @click="addMember(u)"
            >
              {{ personName(u) }} <span class="text-xs text-zinc-500"><bdi>{{ u.email }}</bdi></span>
            </button>
          </li>
        </ul>
      </div>
      <DataTable
        table-id="admin.groups.members"
        :columns="memberColumns"
        :rows="detail.members"
        :empty="t('groups.noMembers')"
        row-key="user_id"
        :row-actions="(m: GroupMember) => memberActions(m)"
        :row-actions-test-id="(m: GroupMember) => `group-member-actions-${m.user_id}`"
        @row-action="(key: string, m: GroupMember) => onMemberAction(key, m)"
      >
        <!-- ⚠ Each cell is ONE root: a DataTable cell is a flex row. -->
        <template #cell-name="{ row }">
          <div>
            <RouterLink :to="{ name: 'users.edit', params: { id: (row as GroupMember).user_id } }" class="font-medium hover:underline">{{ (row as GroupMember).name }}</RouterLink>
            <span class="tbl-sub flex items-center gap-1.5">
              <bdi class="truncate">{{ (row as GroupMember).email }}</bdi>
              <SourceBadge :source="(row as GroupMember).auth_source" :data-testid="`member-account-${(row as GroupMember).user_id}`" />
            </span>
          </div>
        </template>
        <template #cell-role="{ row }">
          <span>{{ t(`users.roles.${(row as GroupMember).role}`) }}</span>
        </template>
        <template #cell-source="{ row }">
          <div>
            <SourceBadge :source="(row as GroupMember).source" of="member" />
          </div>
        </template>
      </DataTable>
    </div>

    <!-- folder access -->
    <div class="card card-body space-y-3" data-testid="group-grants">
      <h2 class="flex items-center gap-2 text-base font-semibold"><FolderLock class="h-4 w-4" /> {{ t('groups.foldersTitle') }}</h2>
      <p class="text-sm text-zinc-500 dark:text-zinc-400">{{ t('groups.foldersHint') }}</p>
      <DataTable
        table-id="admin.groups.folders"
        :columns="grantColumns"
        :rows="detail.grants"
        :empty="t('groups.noFolders')"
        row-key="id"
      >
        <!-- #117 — a grant on the storage root reads "alpha (whole storage)";
             #403 — one on something in the trash is marked and linked
             (components/GrantPlace.vue) -->
        <template #cell-path="{ row }">
          <GrantPlace :grant="row as GroupGrant" storage />
        </template>
        <template #cell-level="{ row }">
          <div>
            <Badge tone="zinc">{{ levelLabel((row as GroupGrant).level) }}</Badge>
          </div>
        </template>
      </DataTable>
    </div>

    <Modal v-model="showDelete" :title="t('common.delete')" size="sm">
      <p class="text-sm">{{ t('groups.deleteConfirm', { name: detail.group.name }) }}</p>
      <p v-if="synced" class="text-sm text-amber-700 dark:text-amber-400 mt-2" data-testid="group-delete-synced">{{ t('groups.directory.deleteNote') }}</p>
      <template #footer>
        <Button variant="ghost" @click="showDelete = false">{{ t('common.cancel') }}</Button>
        <Button variant="danger" :loading="deleting" @click="confirmDelete">{{ t('common.yesDelete') }}</Button>
      </template>
    </Modal>
  </div>
</template>
