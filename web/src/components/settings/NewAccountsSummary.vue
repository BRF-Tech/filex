<script setup lang="ts">
/**
 * What an account filex opens by itself starts with (task #400, GitHub
 * discussion #148): the role, the groups, the access, the own folder and the
 * storage quota (GitHub #152) of Admin → Settings → New accounts, in one
 * sentence. Drawn on that card and on Admin → Identity
 * providers, where the operator decides who may open an account at all.
 *
 * The SERVER reads the setting and says what it means (`NewAccountsSummary`,
 * names included); this only puts it into words. When the server says `warn`
 * (no group, no access and no own folder, while some storages keep per-item
 * access control on), a new
 * account opens to an empty page: said as a warning, with one click to the
 * setting - the same palette and manner as OpenFirstSignInNotice.
 */
import { computed } from 'vue';
import { RouterLink } from 'vue-router';
import { useI18n } from 'vue-i18n';
import { ShieldAlert, UserPlus } from 'lucide-vue-next';

import type { NewAccountsSummary } from '@/api/newAccounts';
import { formatBytes } from '@/lib/format';
import { grantPlace } from '@/lib/grantPlace';

const props = defineProps<{
  summary: NewAccountsSummary;
  /** Offer the way to the setting (not on the setting's own card). */
  link?: boolean;
}>();

const { t, locale } = useI18n();

const target = { name: 'settings', hash: '#new-accounts' } as const;

const roleName = computed(() => {
  const r = props.summary.role;
  return r.kind === 'custom' ? r.name : t(`users.roles.${r.value}`);
});
const groupNames = computed(() => props.summary.groups.map((g) => g.name).join(', '));
const places = computed(() =>
  props.summary.access
    .map((a) => `${grantPlace({ storage_name: a.storage_name, path_prefix: a.path }, t)} (${t(`groups.level.${a.level}`)})`)
    .join(', '),
);
/* The folder the own folders are made in, in grantPlace's folder form (the
 * storage's root reads `team://`, never "the whole storage"). */
const folderPlace = computed(() => {
  const f = props.summary.folder;
  return f ? `${f.storage_name}://${f.parent.replace(/^\/+/, '')}` : '';
});
/* The storage quota: one for every new account, and the roles with their own
 * (an older server's summary has none: unlimited). */
const quota = computed(() => props.summary.quota ?? { bytes: 0, roles: [] });
const sizeOf = (bytes: number) => (bytes > 0 ? formatBytes(bytes, locale.value) : t('quota.unlimited'));
const quotaRoles = computed(() =>
  quota.value.roles
    .map((q) => `${q.role.kind === 'custom' ? q.role.name : t(`users.roles.${q.role.value}`)} (${sizeOf(q.bytes)})`)
    .join(', '),
);
</script>

<template>
  <div
    v-if="summary.warn"
    class="flex items-start gap-3 rounded-xl border border-[var(--fe-warning)] bg-[color-mix(in_srgb,var(--fe-warning)_10%,var(--fe-bg-elev,transparent))] px-4 py-3.5 text-sm leading-normal text-[var(--fe-text)]"
    role="alert"
    data-testid="new-accounts-warn"
  >
    <ShieldAlert class="mt-0.5 h-5 w-5 flex-none text-[var(--fe-warning)]" aria-hidden="true" />
    <div class="flex min-w-0 flex-col gap-1">
      <p class="font-semibold">{{ t('newAccounts.summary.warnTitle') }}</p>
      <p>{{ t('newAccounts.summary.warnBody', { count: summary.rbac_storages }, summary.rbac_storages) }}</p>
      <RouterLink v-if="link" :to="target" class="font-semibold underline" data-testid="new-accounts-warn-link">
        {{ t('newAccounts.summary.fix') }}
      </RouterLink>
    </div>
  </div>
  <p v-else class="flex flex-wrap items-baseline gap-x-2 gap-y-1 text-sm text-zinc-600 dark:text-zinc-300" data-testid="new-accounts-summary">
    <UserPlus class="h-4 w-4 flex-none self-center text-zinc-400" aria-hidden="true" />
    <span>{{ t('newAccounts.summary.role', { role: roleName }) }}</span>
    <span v-if="summary.groups.length">{{ t('newAccounts.summary.groups', { groups: groupNames }) }}</span>
    <span v-if="summary.access.length">{{ t('newAccounts.summary.access', { places }) }}</span>
    <span v-if="summary.folder" data-testid="new-accounts-summary-folder">{{ t('newAccounts.summary.folder', { place: folderPlace }) }}</span>
    <span v-if="!summary.groups.length && !summary.access.length && !summary.folder">{{ t('newAccounts.summary.nothingElse') }}</span>
    <span data-testid="new-accounts-summary-quota">{{
      quota.bytes > 0 ? t('newAccounts.summary.quota', { size: sizeOf(quota.bytes) }) : t('newAccounts.summary.quotaUnlimited')
    }}</span>
    <span v-if="quota.roles.length" data-testid="new-accounts-summary-quota-roles">{{ t('newAccounts.summary.quotaRoles', { roles: quotaRoles }) }}</span>
    <RouterLink v-if="link" :to="target" class="text-brand-600 hover:underline dark:text-brand-400" data-testid="new-accounts-change">
      {{ t('newAccounts.summary.change') }}
    </RouterLink>
  </p>
</template>
