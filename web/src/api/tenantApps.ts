import type { PluginField, PluginSurface, PluginText } from '@brftech/filex-core';

import { api } from './client';

/**
 * An app in one tenant (backend handlers/tenant_apps.go, docs/MULTI-TENANCY.md
 * → Apps in a tenant). The tenant's doors name the tenant only for the
 * platform operator (`tenantId`); an administrator acts on their own.
 */

export interface TenantAppSetup {
  view: string;
  done_at?: string | null;
}

export interface TenantApp {
  name: string;
  version: string;
  label: PluginText;
  description?: PluginText;
  /** The tenant's own switch. */
  enabled: boolean;
  /** The operator's word, which the tenant reads and cannot change. */
  blocked: boolean;
  /** How many settings the tenant may have its own value of. */
  settings: number;
  setup?: TenantAppSetup;
}

export interface TenantAppField {
  field: PluginField;
  /** The tenant's own value (`***` for a secret), when `own`. */
  value: string;
  own: boolean;
  /** What holds without one: never a secret's value (`inherited_set`). */
  inherited: string;
  inherited_set: boolean;
  /** The operator keeps this one for everybody. */
  locked: boolean;
}

export interface TenantAppDetail extends TenantApp {
  fields: TenantAppField[];
}

/** What a setup door answers, the operator's or a tenant's. */
export interface SetupViewEvent {
  event: string;
  action_id?: string;
  state?: Record<string, unknown>;
  data?: Record<string, unknown>;
}

export interface AppTenantRow extends Record<string, unknown> {
  id: number;
  name: string;
  allowed: boolean;
  enabled: boolean;
  /** The keys the tenant has its own value of; never a value. */
  own: string[];
  setup_done_at?: string | null;
}

export interface AppTenants {
  multi_tenant: boolean;
  /** `withheld`: a locked secret that a tenant with an address of its own is not given. */
  settings: { key: string; field: PluginField; locked: boolean; withheld?: boolean }[];
  setup: boolean;
  tenants: AppTenantRow[];
}

const q = (tenantId?: number) => (tenantId ? { params: { tenant: tenantId } } : {});
const at = (app: string) => `/admin/tenant/apps/${encodeURIComponent(app)}`;

const detailOf = (d: TenantAppDetail): TenantAppDetail => ({ ...d, fields: d.fields ?? [] });
const tenantsOf = (d: Partial<AppTenants>): AppTenants => ({
  multi_tenant: d.multi_tenant === true,
  settings: d.settings ?? [],
  setup: d.setup === true,
  tenants: (d.tenants ?? []).map((r) => ({ ...r, own: r.own ?? [] })),
});

export const TenantAppsApi = {
  async list(tenantId?: number): Promise<TenantApp[]> {
    const { data } = await api.get<{ apps?: TenantApp[] }>('/admin/tenant/apps', q(tenantId));
    return data.apps ?? [];
  },
  async get(tenantId: number | undefined, app: string): Promise<TenantAppDetail> {
    const { data } = await api.get<TenantAppDetail>(at(app), q(tenantId));
    return detailOf(data);
  },
  /** `null` drops the tenant's own value: the platform's holds again. */
  async putSettings(tenantId: number | undefined, app: string, values: Record<string, string | null>): Promise<TenantAppDetail> {
    const { data } = await api.put<TenantAppDetail>(`${at(app)}/settings`, { values }, q(tenantId));
    return detailOf(data);
  },
  async setEnabled(tenantId: number | undefined, app: string, enabled: boolean): Promise<TenantAppDetail> {
    const { data } = await api.put<TenantAppDetail>(`${at(app)}/enabled`, { enabled }, q(tenantId));
    return detailOf(data);
  },
  async setupView(tenantId: number | undefined, app: string, body?: SetupViewEvent): Promise<{ surface: PluginSurface | null; app_done: boolean }> {
    const { data } = body
      ? await api.post<{ surface?: PluginSurface }>(`${at(app)}/setup/view`, body, q(tenantId))
      : await api.get<{ surface?: PluginSurface }>(`${at(app)}/setup/view`, q(tenantId));
    return { surface: data.surface ?? null, app_done: data.surface?.done === true };
  },

  /* The platform operator's. */
  async tenants(id: number): Promise<AppTenants> {
    const { data } = await api.get<Partial<AppTenants>>(`/admin/app-plugins/${id}/tenants`);
    return tenantsOf(data);
  },
  async allow(id: number, tenant: number, allowed: boolean): Promise<AppTenants> {
    const { data } = await api.put<Partial<AppTenants>>(`/admin/app-plugins/${id}/tenants/${tenant}`, { allowed });
    return tenantsOf(data);
  },
  async lock(id: number, keys: string[]): Promise<AppTenants> {
    const { data } = await api.put<Partial<AppTenants>>(`/admin/app-plugins/${id}/setting-locks`, { keys });
    return tenantsOf(data);
  },
};
