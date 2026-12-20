/**
 * useTenantFilter - narrowing a list to one tenant, for the platform operator
 * (Users: GitHub #189; Groups: GitHub #193). One filter for every such list:
 *
 *   - it lives in the address (`?tenant=<id>`), so a tenant's page links to
 *     its people and its groups, and going back keeps it;
 *   - a tenant's administrator and a single-tenant install have none: their
 *     list is one tenant's already, and `?tenant=` narrows nothing for them.
 *
 * `install` (its option's name) is for a list whose rows may belong to no
 * tenant: those are the whole installation's, and are a choice of their own
 * (`?tenant=install`) right after "All tenants".
 */
import { computed, type ComputedRef, type WritableComputedRef } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { useI18n } from 'vue-i18n';

import type { OperatorTenants } from '@/composables/useOperatorTenants';

/** The filter's value for rows of no tenant. */
export const INSTALL_WIDE = 'install';

export interface TenantFilter {
  /** "" every row, a tenant's id, or INSTALL_WIDE. */
  filter: WritableComputedRef<string>;
  options: ComputedRef<Array<{ value: string; label: string }>>;
  /** Whether the filter keeps a row of this tenant. */
  keeps: (tenantId: number | null | undefined) => boolean;
}

export function useTenantFilter(
  { operator, options: tenantOptions }: Pick<OperatorTenants, 'operator' | 'options'>,
  install?: () => string,
): TenantFilter {
  const { t } = useI18n();
  const route = useRoute();
  const router = useRouter();

  const filter = computed<string>({
    get: () => (operator.value && typeof route.query.tenant === 'string' ? route.query.tenant : ''),
    set: (v) => void router.replace({ query: { ...route.query, tenant: v || undefined } }),
  });
  const options = computed(() => [
    { value: '', label: t('users.tenant.all') },
    ...(install ? [{ value: INSTALL_WIDE, label: install() }] : []),
    ...tenantOptions.value.map((o) => ({ value: String(o.value), label: o.label })),
  ]);
  const keeps = (tenantId: number | null | undefined): boolean => {
    if (filter.value === '') return true;
    if (install && filter.value === INSTALL_WIDE) return tenantId === null || tenantId === undefined;
    return tenantId === Number(filter.value);
  };
  return { filter, options, keeps };
}
