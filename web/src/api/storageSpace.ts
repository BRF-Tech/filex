import { api } from './client';

/**
 * What fills a storage quota, and the uploads still holding space
 * (backend handlers/quota_breakdown.go, docs/QUOTAS.md). A tenant's
 * administrator is answered for their own tenant; the platform operator for
 * the whole server, or for the tenant they name.
 */

export interface QuotaBreakdown {
  scope: 'server' | 'tenant';
  tenant?: { id: number; name: string };
  /** What a quota is held to: used_bytes + pending_bytes. */
  counted_bytes: number;
  used_bytes: number;
  pending_bytes: number;
  /** used_bytes = live_bytes + trash_bytes + unmatched_bytes. */
  live_bytes: number;
  trash_bytes: number;
  unmatched_bytes: number;
  /** The version history: beside the quota, never in it. */
  version_bytes: number;
  version_count: number;
  /** The part of it kept of files that were deleted on the storage itself. */
  gone_version_bytes: number;
  gone_version_count: number;
  /** A tenant's: its ceiling (0: none), and its files on shared storages. */
  quota_bytes?: number;
  shared_storage_bytes?: number;
  /** The server's: files no account owns. */
  unowned_bytes?: number;
  measured_at: string;
}

export type OpenUploadState = 'staging' | 'committing' | 'failed';

export interface OpenUpload {
  id: string;
  storage_id: number;
  /** '' with an empty path: the storage is not this administrator's any more. */
  storage_name: string;
  path: string;
  owner_id: number;
  owner_name: string;
  total_bytes: number;
  received_bytes: number;
  reserved_bytes: number;
  state: OpenUploadState;
  started_at: string;
  last_activity_at: string;
  /** null: it is being stored, and is not cleaned up. */
  cleanup_at: string | null;
  cancellable: boolean;
}

export interface OpenUploadsPage {
  uploads: OpenUpload[];
  total: number;
  idle_ttl_seconds?: number;
  sweep_interval_seconds?: number;
}

export type OpenUploadSort = 'last_activity' | 'received_bytes' | 'total_bytes';

export const storageSpaceApi = {
  async breakdown(tenant?: number): Promise<QuotaBreakdown> {
    const res = await api.get<QuotaBreakdown>('/admin/quota/breakdown', { params: { tenant } });
    return res.data;
  },

  async uploads(q: { tenant?: number; limit: number; offset: number; sort: string; dir: 'asc' | 'desc' }): Promise<OpenUploadsPage> {
    const res = await api.get<OpenUploadsPage>('/admin/quota/uploads', { params: q });
    return { ...res.data, uploads: res.data.uploads ?? [] };
  },

  async cancelUpload(id: string): Promise<void> {
    await api.delete(`/admin/quota/uploads/${encodeURIComponent(id)}`);
  },
};
