/**
 * useOperatorTenants - the tenants, for the screens where the platform
 * operator says which tenant an account belongs to (GitHub #189): Users (the
 * Tenant column, its filter, the Add user form's Tenant field) and a user's
 * own page (Move to another tenant).
 *
 * Asked only of the operator of a multi-tenant install (useTenancy): the list
 * is theirs alone (a tenant's administrator gets 403 supertenant_only), and a
 * tenant's administrator is never asked which tenant - the server makes every
 * account they add in their own (handlers/users.go resolveProvider).
 *
 *   operator  the reader is the platform operator (and the mode is on)
 *   tenants   every tenant, the platform's own first (platformFirst)
 *   platform  the platform's own tenant, the one a new account starts in
 *   tenantOf  the tenant of an id, or null
 *   label     a tenant's name as a picker or a cell says it
 *   options   the tenants as a picker's options, valued by id
 */
import { computed, ref, type ComputedRef, type Ref } from 'vue';
import { useI18n } from 'vue-i18n';

import { TenantsApi, platformFirst, type Tenant } from '@/api/tenants';
import { useTenancy } from '@/composables/useTenancy';

export interface OperatorTenants {
  operator: ComputedRef<boolean>;
  tenants: Ref<Tenant[]>;
  load: () => Promise<void>;
  platform: ComputedRef<Tenant | null>;
  tenantOf: (id: number | null | undefined) => Tenant | null;
  label: (p: Tenant) => string;
  options: ComputedRef<Array<{ value: number; label: string }>>;
}

export function useOperatorTenants(): OperatorTenants {
  const { t } = useI18n();
  const { operator } = useTenancy();
  const tenants = ref<Tenant[]>([]);

  async function load(): Promise<void> {
    if (!operator.value) {
      tenants.value = [];
      return;
    }
    try {
      tenants.value = [...(await TenantsApi.list()).providers].sort(platformFirst);
    } catch {
      // Best effort: without the list the pages draw no tenant at all, and
      // the server still puts a new account in the platform's own tenant.
      tenants.value = [];
    }
  }

  const platform = computed(() => tenants.value.find((p) => p.is_supertenant) ?? null);
  const tenantOf = (id: number | null | undefined): Tenant | null =>
    id === null || id === undefined ? null : (tenants.value.find((p) => p.id === id) ?? null);
  const label = (p: Tenant): string => (p.is_supertenant ? t('users.tenant.platformName', { name: p.name }) : p.name);
  const options = computed(() => tenants.value.map((p) => ({ value: p.id, label: label(p) })));

  return { operator, tenants, load, platform, tenantOf, label, options };
}
