import { api } from './client';
import { langParam } from './screenLang';
import { saveResponse } from '@/lib/saveResponse';

/**
 * The file activity log (GitHub #191): one row per file operation on every
 * protocol, read-only. GET /api/admin/file-activity pages it; the CSV export
 * (/api/admin/file-activity.csv) is written by the server as it reads.
 */
export interface FileActivityRow {
  id: number;
  at: string;
  tenant_id?: number | null;
  storage_id?: number | null;
  user_id?: number | null;
  user?: string;
  credential?: string;
  ip?: string;
  protocol: string;
  action: string;
  path?: string;
  dest_path?: string;
  size_before?: number | null;
  size_after?: number | null;
  version?: string;
  result: string;
  detail?: Record<string, unknown> | null;
  user_name?: string;
  storage_name?: string;
  action_label: string;
  protocol_label: string;
  /** The program it came from (browser, desktop, mobile, mount, sync, cli);
   *  absent when it is none of filex's own, or the row is older than this. */
  client?: string;
  client_label?: string;
  result_label: string;
}

export interface FileActivityOption {
  value: string;
  label: string;
}

export interface FileActivityIdOption {
  id: number;
  name: string;
}

export interface FileActivityPage {
  items: FileActivityRow[];
  total: number;
  page: number;
  page_size: number;
  actions: FileActivityOption[];
  protocols: FileActivityOption[];
  clients?: FileActivityOption[];
  results: FileActivityOption[];
  storages: FileActivityIdOption[];
  /** Only for the platform operator: the tenants the page can narrow to. */
  tenants?: FileActivityIdOption[];
  /** The writer's counters since the server started. */
  stats: { written: number; dropped: number; queued: number };
}

export interface FileActivityFilter {
  from?: string;
  to?: string;
  user?: string;
  storage_id?: number;
  path?: string;
  action?: string;
  protocol?: string;
  client?: string;
  result?: string;
  tenant_id?: number;
}

/** The filter as the server reads it: datetimes in RFC 3339, blanks left out. */
function toServer(f: FileActivityFilter): Record<string, string | number> {
  const out: Record<string, string | number> = {};
  for (const [k, v] of Object.entries(f)) {
    if (v === undefined || v === null || v === '') continue;
    if (k === 'from' || k === 'to') {
      const d = new Date(String(v));
      if (!Number.isNaN(d.getTime())) out[k] = d.toISOString();
      continue;
    }
    out[k] = v as string | number;
  }
  return out;
}

export const FileActivityApi = {
  async list(f: FileActivityFilter, page: number, pageSize: number): Promise<FileActivityPage> {
    const { data } = await api.get<FileActivityPage>('/admin/file-activity', {
      params: { ...toServer(f), page, page_size: pageSize, ...langParam() },
    });
    return data;
  },

  /** Every row of the filter as a CSV file, saved by the browser. */
  async exportCsv(f: FileActivityFilter): Promise<void> {
    const res = await api.get<Blob>('/admin/file-activity.csv', {
      params: toServer(f),
      responseType: 'blob',
    });
    saveResponse(res, 'file-activity.csv');
  },
};
