<script setup lang="ts">
/**
 * One tenant (the platform operator's; docs/TENANT-ADMIN.md): its name and
 * slug, its realm (read-only, with the reason), its own address, its own OIDC,
 * whether it may sign in, the storages its people reach, and deleting it. The
 * server holds every line (handlers/providers.go) and a refusal comes back on
 * the field it is about.
 *
 * Its people (GitHub #189): how many, who administers it, a way to Users
 * narrowed to this tenant (`?tenant=`) and to Groups the same way, and "Add
 * administrator" - Users' own Add user form, opened with the Administrator
 * role and this tenant chosen (`?add=admin`). There is one form for a new
 * account, and it is that one.
 *
 * The email domains it accepts (GitHub #193): typed here, kept and judged by
 * the server, read by the tenant's administrator on My tenant.
 */
import { computed, nextTick, onMounted, ref } from 'vue';
import { RouterLink, useRoute, useRouter } from 'vue-router';
import { useI18n } from 'vue-i18n';
import { ArrowLeft, Building2, Database, Save, Trash2, Link2, UserPlus, Users as UsersIcon } from 'lucide-vue-next';
import { DataTable, foreignText, personName, refusalField, type ContextAction, type DataColumn } from '@brftech/filex-core';

import { TenantsApi, tenantRefusal, type Tenant, type TenantInput } from '@/api/tenants';
import { StoragesApi } from '@/api/storages';
import type { StorageRef, User } from '@/api/types';
import { UsersApi } from '@/api/users';
import { extractError } from '@/api/client';
import { secretNeededOf } from '@/lib/secretNeeded';
import { useToastStore } from '@/stores/toast';
import Button from '@/components/ui/Button.vue';
import Badge from '@/components/ui/Badge.vue';
import Checkbox from '@/components/ui/Checkbox.vue';
import ChipInput from '@/components/ui/ChipInput.vue';
import QuotaField from '@/components/QuotaField.vue';
import Input from '@/components/ui/Input.vue';
import SecurityOffNote from '@/components/ui/SecurityOffNote.vue';
import Select from '@/components/ui/Select.vue';
import Toggle from '@/components/ui/Toggle.vue';
import Modal from '@/components/ui/Modal.vue';
import Spinner from '@/components/ui/Spinner.vue';
import TenantSelfService from '@/components/TenantSelfService.vue';

const { t, locale } = useI18n();
const route = useRoute();
const router = useRouter();
const toast = useToastStore();

const id = computed(() => Number(route.params.id));
const tenant = ref<Tenant | null>(null);
const storages = ref<StorageRef[]>([]);
const loading = ref(true);
const saving = ref(false);
const errors = ref<Record<string, string>>({});
const formEl = ref<HTMLFormElement | null>(null);

const form = ref({
  name: '',
  slug: '',
  host: '',
  cookie_domain: '',
  oidc_issuer: '',
  oidc_client_id: '',
  oidc_client_secret: '',
  oidc_redirect_url: '',
  role_claim: '',
  admin_group: '',
  oidc_trust_email: false,
  allowed_email_domains: [] as string[],
  quota_bytes: 0,
  enabled: true,
});

/** The tenant's administrators, by name (best effort: none when unread). */
const admins = ref<User[]>([]);
const adminsRead = ref(false);

async function load() {
  loading.value = true;
  try {
    const [p, ss, people] = await Promise.all([
      TenantsApi.get(id.value),
      // Best effort: without it a linked storage shows as its number.
      StoragesApi.list().catch(() => [] as StorageRef[]),
      UsersApi.list().then((r) => r.items).catch(() => null),
    ]);
    storages.value = ss;
    adminsRead.value = people !== null;
    admins.value = (people ?? []).filter((u) => u.provider_id === p.id && u.role === 'admin');
    apply(p);
  } catch (e) {
    toast.error(extractError(e, t('errors.generic')));
    router.replace({ name: 'tenants' });
  } finally {
    loading.value = false;
  }
}
onMounted(load);

function apply(p: Tenant) {
  tenant.value = p;
  form.value = {
    name: p.name,
    slug: p.slug,
    host: p.host ?? '',
    cookie_domain: p.cookie_domain ?? '',
    oidc_issuer: p.oidc_issuer ?? '',
    oidc_client_id: p.oidc_client_id ?? '',
    oidc_client_secret: '',
    oidc_redirect_url: p.oidc_redirect_url ?? '',
    role_claim: p.role_claim ?? '',
    admin_group: p.admin_group ?? '',
    oidc_trust_email: p.oidc_trust_email === true,
    allowed_email_domains: [...(p.allowed_email_domains ?? [])],
    quota_bytes: p.quota_bytes ?? 0,
    enabled: p.enabled,
  };
}

const platform = computed(() => tenant.value?.is_supertenant === true);
const peopleQuery = computed(() => ({ tenant: String(id.value) }));

/** The trust setting's line: the upgrade's note first when it set the value. */
const trustHint = computed(() => {
  const own = t('authProviders.fieldHints.trust_email');
  return tenant.value?.oidc_trust_email_by_upgrade && form.value.oidc_trust_email
    ? `${t('authProviders.upgradeHints.trust_email')} ${own}`
    : own;
});

async function save() {
  if (!tenant.value || form.value.quota_bytes < 0) return;
  saving.value = true;
  errors.value = {};
  const f = form.value;
  const input: TenantInput = {
    quota_bytes: f.quota_bytes,
    name: f.name.trim(),
    slug: f.slug.trim(),
    host: f.host.trim(),
    cookie_domain: f.cookie_domain.trim(),
    oidc_issuer: f.oidc_issuer.trim(),
    oidc_client_id: f.oidc_client_id.trim(),
    oidc_redirect_url: f.oidc_redirect_url.trim(),
    role_claim: f.role_claim.trim(),
    admin_group: f.admin_group.trim(),
    oidc_trust_email: f.oidc_trust_email,
    // "" keeps the stored secret: the page never has it to send back.
    oidc_client_secret: f.oidc_client_secret,
  };
  if (!platform.value) {
    input.enabled = f.enabled;
    input.allowed_email_domains = f.allowed_email_domains;
  }
  try {
    apply(await TenantsApi.update(id.value, input));
    toast.success(t('tenants.savedOk'));
  } catch (e) {
    const r = tenantRefusal(e);
    const needed = secretNeededOf(e, t('errors.generic'));
    // The server's own sentence: it names the entry it could not read.
    const said = refusalField(e);
    if (said?.field === 'allowed_email_domains') errors.value = { [said.field]: foreignText(String(locale.value), said.message) };
    else if (r) errors.value = { [r.field]: t(`tenants.errors.${r.code}`) };
    else if (needed) errors.value = { [needed.field]: needed.message };
    else toast.error(extractError(e, t('errors.generic')));
    if (Object.keys(errors.value).length) void showRefused();
  } finally {
    saving.value = false;
  }
}

/** Save is at the foot of a long form: back to the field a refusal is about. */
async function showRefused() {
  await nextTick();
  const field = formEl.value?.querySelector<HTMLElement>('[aria-invalid="true"]');
  field?.focus({ preventScroll: true });
  field?.scrollIntoView?.({ block: 'center' });
}

// ── storages ──
const linked = computed(() =>
  (tenant.value?.storage_ids ?? []).map(
    (sid) => storages.value.find((s) => s.id === sid) ?? ({ id: sid, name: `#${sid}` } as StorageRef),
  ),
);
const linkable = computed(() => {
  const have = new Set(tenant.value?.storage_ids ?? []);
  return storages.value.filter((s) => !have.has(s.id));
});
const linkChoice = ref<string>('');
const linkOptions = computed(() => [
  { value: '', label: t('tenants.chooseStorage') },
  ...linkable.value.map((s) => ({ value: String(s.id), label: s.name })),
]);
async function link() {
  if (!linkChoice.value) return;
  try {
    apply(await TenantsApi.linkStorage(id.value, Number(linkChoice.value)));
    linkChoice.value = '';
  } catch (e) {
    toast.error(extractError(e, t('errors.generic')));
  }
}
async function unlink(s: StorageRef) {
  if (!confirm(t('tenants.unlinkConfirm', { storage: s.name }))) return;
  try {
    apply(await TenantsApi.unlinkStorage(id.value, s.id));
  } catch (e) {
    toast.error(extractError(e, t('errors.generic')));
  }
}
const storageColumns = computed<DataColumn<StorageRef>[]>(() => [
  { id: 'name', label: t('common.name'), sortable: true, width: 280, sortValue: (s) => s.name.toLocaleLowerCase() },
]);
function storageActions(_s: StorageRef): ContextAction[] {
  return [{ key: 'unlink', label: t('tenants.unlink'), icon: 'delete', danger: true }];
}
function onStorageAction(key: string, s: StorageRef) {
  if (key === 'unlink') void unlink(s);
}

// ── delete ──
const showDelete = ref(false);
const deleting = ref(false);
const alsoAccounts = ref(false);
function openDelete() {
  alsoAccounts.value = false;
  showDelete.value = true;
}
async function confirmDelete() {
  if (!tenant.value) return;
  deleting.value = true;
  try {
    await TenantsApi.remove(id.value, alsoAccounts.value);
    toast.success(t('tenants.deletedOk'));
    router.replace({ name: 'tenants' });
  } catch (e) {
    toast.error(extractError(e, t('errors.generic')));
  } finally {
    deleting.value = false;
    showDelete.value = false;
  }
}
</script>

<template>
  <div v-if="loading" class="card card-body text-center text-zinc-500"><Spinner /></div>
  <div v-else-if="tenant" class="space-y-5 max-w-3xl">
    <div class="flex items-center justify-between gap-4 flex-wrap">
      <div>
        <h1 class="text-xl font-semibold flex items-center gap-2">
          <Building2 class="h-5 w-5" /> {{ tenant.name }}
          <Badge v-if="platform" tone="brand">{{ t('tenants.platform') }}</Badge>
          <Badge v-else-if="!tenant.enabled" tone="amber">{{ t('tenants.state.suspended') }}</Badge>
        </h1>
        <p class="text-sm text-zinc-500">{{ t('tenants.peopleCount', { count: tenant.user_count }, tenant.user_count) }}</p>
      </div>
      <Button variant="ghost" size="sm" @click="router.push({ name: 'tenants' })">
        <ArrowLeft class="h-4 w-4 rtl:rotate-180" /> {{ t('common.back') }}
      </Button>
    </div>

    <!-- Its people: who administers it, all of them on Users, and a first
         (or another) administrator through Users' own Add user form. -->
    <div class="card card-body space-y-3" data-testid="tenant-people">
      <h2 class="flex items-center gap-2 text-base font-semibold"><UsersIcon class="h-4 w-4" /> {{ t('tenants.peopleTitle') }}</h2>
      <p v-if="admins.length" class="text-sm" data-testid="tenant-admins">
        <span class="text-zinc-500 dark:text-zinc-400">{{ t('tenants.adminsLabel') }}</span>
        {{ ' ' }}
        <template v-for="(a, i) in admins" :key="a.id">
          <RouterLink :to="{ name: 'users.edit', params: { id: a.id } }" class="font-medium hover:underline"><bdi>{{ personName(a) }}</bdi></RouterLink><span v-if="i < admins.length - 1">, </span>
        </template>
      </p>
      <p
        v-else-if="adminsRead && !platform"
        class="rounded-lg border border-amber-200 bg-amber-50 p-3 text-sm text-amber-900 dark:border-amber-900/50 dark:bg-amber-950/30 dark:text-amber-200"
        data-testid="tenant-no-admin"
      >{{ t('tenants.noAdmin') }}</p>
      <div class="flex items-center gap-2 flex-wrap">
        <Button
          variant="outline"
          size="sm"
          data-testid="tenant-people-link"
          @click="router.push({ name: 'users', query: peopleQuery })"
        >{{ t('tenants.showPeople') }}</Button>
        <Button
          variant="outline"
          size="sm"
          data-testid="tenant-groups-link"
          @click="router.push({ name: 'groups', query: peopleQuery })"
        >{{ t('tenants.showGroups') }}</Button>
        <Button
          size="sm"
          data-testid="tenant-add-admin"
          @click="router.push({ name: 'users', query: { ...peopleQuery, add: 'admin' } })"
        >
          <UserPlus class="h-4 w-4" /> {{ t('tenants.addAdmin') }}
        </Button>
      </div>
    </div>

    <form ref="formEl" class="space-y-5" data-testid="tenant-form" @submit.prevent="save">
      <div class="card card-body space-y-3">
        <h2 class="text-base font-semibold">{{ t('tenants.generalTitle') }}</h2>
        <Input v-model="form.name" :label="t('tenants.fields.name')" required data-testid="tenant-name" />
        <Input
          v-model="form.slug"
          :label="t('tenants.fields.slug')"
          :hint="t('tenants.fields.slugEditHint')"
          :error="errors.slug || null"
          required
          monospace
          data-testid="tenant-slug"
        />
        <!-- The realm never changes: shown, with the reason, never editable. -->
        <Input
          :model-value="platform ? '' : tenant.realm"
          :label="t('tenants.fields.realm')"
          :placeholder="platform ? t('tenants.platformRealm') : undefined"
          :hint="platform ? t('tenants.platformRealmHint') : t('tenants.realmLockedHint', { realm: tenant.realm })"
          :error="errors.realm || null"
          readonly
          monospace
          data-testid="tenant-realm"
        />
        <QuotaField
          v-model="form.quota_bytes"
          name="tenant-quota"
          :label="t('tenants.fields.quota')"
          :error="errors.quota_bytes || null"
          check
        />
        <!-- Not for the platform's own tenant: no list binds the operators. -->
        <ChipInput
          v-if="!platform"
          v-model="form.allowed_email_domains"
          :label="t('tenants.fields.emailDomains')"
          :hint="t('tenants.fields.emailDomainsHint')"
          :error="errors.allowed_email_domains || null"
          placeholder="acme.com"
          split
          name="tenant-email-domains"
          data-testid="tenant-email-domains"
          @update:model-value="errors.allowed_email_domains = ''"
        />
        <Toggle
          v-model="form.enabled"
          :label="t('tenants.fields.enabled')"
          :description="platform ? t('tenants.platformAlwaysOn') : t('tenants.fields.enabledHint')"
          :disabled="platform"
          data-testid="tenant-enabled"
        />
      </div>

      <div class="card card-body space-y-3">
        <h2 class="text-base font-semibold">{{ t('tenants.addressTitle') }}</h2>
        <Input
          v-model="form.host"
          :label="t('tenants.fields.host')"
          :hint="t('tenants.fields.hostHint')"
          :error="errors.host || null"
          monospace
          data-testid="tenant-host"
        />
        <Input
          v-model="form.cookie_domain"
          :label="t('tenants.fields.cookieDomain')"
          :hint="t('tenants.fields.cookieDomainHint')"
          monospace
          data-testid="tenant-cookie-domain"
        />
      </div>

      <div class="card card-body space-y-3">
        <h2 class="text-base font-semibold">{{ t('tenants.oidcTitle') }}</h2>
        <p class="text-sm text-zinc-500 dark:text-zinc-400">{{ t('tenants.oidcHint') }}</p>
        <Input v-model="form.oidc_issuer" :label="t('tenants.fields.oidcIssuer')" type="url" monospace data-testid="tenant-oidc-issuer" />
        <Input v-model="form.oidc_client_id" :label="t('tenants.fields.oidcClientId')" monospace />
        <Input
          v-model="form.oidc_client_secret"
          :label="t('tenants.fields.oidcClientSecret')"
          type="password"
          autocomplete="new-password"
          :placeholder="tenant.oidc_client_secret_set ? t('tenants.secretSet') : undefined"
          :hint="tenant.oidc_client_secret_set ? t('tenants.secretSetHint') : undefined"
          :error="!form.oidc_client_secret ? errors.oidc_client_secret || null : null"
          data-testid="tenant-oidc-client-secret"
        />
        <Input
          v-model="form.oidc_redirect_url"
          :label="t('tenants.fields.oidcRedirectUrl')"
          :hint="t('tenants.fields.oidcRedirectUrlHint')"
          type="url"
          monospace
        />
        <Input v-model="form.role_claim" :label="t('tenants.fields.roleClaim')" monospace />
        <Input v-model="form.admin_group" :label="t('tenants.fields.adminGroup')" :hint="t('tenants.fields.adminGroupHint')" />
        <!-- The words of every provider's trust_email (ProviderFields): one
             setting, one sentence, wherever it is set. -->
        <Toggle
          v-model="form.oidc_trust_email"
          :label="t('authProviders.fields.trust_email')"
          :description="trustHint"
          name="tenant-oidc-trust-email"
        />
        <SecurityOffNote :risk="t('authProviders.fieldRisks.trust_email')" />
      </div>

      <div class="flex justify-between items-center gap-2">
        <Button v-if="!platform" type="button" variant="danger" data-testid="tenant-delete" @click="openDelete">
          <Trash2 class="h-4 w-4" /> {{ t('common.delete') }}
        </Button>
        <span v-else class="text-sm text-zinc-500">{{ t('tenants.platformNoDelete') }}</span>
        <Button type="submit" :loading="saving" data-testid="tenant-save">
          <Save class="h-4 w-4" /> {{ t('common.save') }}
        </Button>
      </div>
    </form>

    <div class="card card-body space-y-3" data-testid="tenant-storages">
      <h2 class="flex items-center gap-2 text-base font-semibold"><Database class="h-4 w-4" /> {{ t('tenants.storagesTitle') }}</h2>
      <p class="text-sm text-zinc-500 dark:text-zinc-400">{{ platform ? t('tenants.platformStoragesHint') : t('tenants.storagesHint') }}</p>
      <div class="flex items-end gap-2 flex-wrap">
        <Select v-model="linkChoice" :options="linkOptions" :label="t('tenants.linkStorage')" class="min-w-64" data-testid="tenant-link-choice" />
        <Button variant="outline" :disabled="!linkChoice" data-testid="tenant-link" @click="link">
          <Link2 class="h-4 w-4" /> {{ t('tenants.link') }}
        </Button>
      </div>
      <DataTable
        table-id="admin.tenants.storages"
        :columns="storageColumns"
        :rows="linked"
        :empty="t('tenants.noStorages')"
        row-key="id"
        :row-actions="(s: StorageRef) => storageActions(s)"
        :row-actions-test-id="(s: StorageRef) => `tenant-storage-actions-${s.id}`"
        @row-action="(key: string, s: StorageRef) => onStorageAction(key, s)"
      >
        <template #cell-name="{ row }">
          <span class="font-medium"><bdi>{{ (row as StorageRef).name }}</bdi></span>
        </template>
      </DataTable>
    </div>

    <!-- Its own OIDC and LDAP, the providers bound to it, its own domains:
         the same component its administrator sees (TenantSelfService). -->
    <TenantSelfService v-if="!platform" :tenant-id="tenant.id" operator />

    <Modal v-model="showDelete" :title="t('common.delete')" size="sm">
      <div class="space-y-3 text-sm">
        <p>{{ t('tenants.deleteConfirm', { name: tenant.name }) }}</p>
        <Checkbox
          v-if="tenant.user_count > 0"
          v-model="alsoAccounts"
          :label="t('tenants.deleteAccounts', { count: tenant.user_count }, tenant.user_count)"
          data-testid="tenant-delete-accounts"
        />
      </div>
      <template #footer>
        <Button variant="ghost" @click="showDelete = false">{{ t('common.cancel') }}</Button>
        <Button
          variant="danger"
          :loading="deleting"
          :disabled="tenant.user_count > 0 && !alsoAccounts"
          data-testid="tenant-delete-confirm"
          @click="confirmDelete"
        >{{ t('common.yesDelete') }}</Button>
      </template>
    </Modal>
  </div>
</template>
