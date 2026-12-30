import { api } from './client';
import { langParam } from './screenLang';
import { saveResponse } from '@/lib/saveResponse';

/**
 * Rewind (GitHub #213): a storage or a folder put back to an earlier moment.
 * A rewind is first a PREVIEW the server prepares in the background, then a
 * job over the files that are ticked in it.
 */
export type RewindState = 'preparing' | 'ready' | 'running' | 'stopped' | 'done' | 'failed';
export type RewindStatus = 'restore' | 'from_trash' | 'created' | 'uncertain' | 'impossible' | 'skipped' | 'conflict';
export type RewindResult = 'pending' | 'started' | 'done' | 'skipped' | 'failed';
/** What happens to a file made after the chosen moment. */
export type RewindNewFiles = 'trash' | 'folder' | 'keep';

export interface RewindPerson {
  id: number;
  name: string;
}

export interface Rewind {
  id: number;
  storage_id: number;
  storage_name: string;
  /** '' is the whole storage. */
  path: string;
  at: string;
  /** Empty: everybody's changes. */
  account_ids: number[] | null;
  new_files: RewindNewFiles;
  new_files_folder?: string | null;
  state: RewindState;
  created_by: RewindPerson | null;
  created_at: string;
  /** When the preview was finished; its day of use counts from here. */
  ready_at?: string | null;
  started_at?: string | null;
  finished_at?: string | null;
  error?: string | null;
  /** The moment the record of changes begins; before it nothing is certain. */
  record_since?: string | null;
  counts: Record<RewindStatus, number>;
  selected_count: number;
  selected_counts: Record<'restore' | 'from_trash' | 'created' | 'uncertain' | 'conflict', number>;
  /** Where the ticked `created` files go. */
  selected_new_files: Record<RewindNewFiles, number>;
  bytes_needed: number;
  /** Null: the storage does not say how much room it has. */
  bytes_free: number | null;
  progress: { done: number; failed: number; skipped: number; total: number };
  op_id?: number | null;
}

export interface RewindItem {
  id: number;
  node_id: number | null;
  path: string;
  /** `folder`: one there is only something to say about. */
  kind: 'file' | 'folder';
  status: RewindStatus;
  reason: string;
  /** The reason as a sentence, in the reader's language. */
  reason_text: string;
  version_at: string | null;
  size_now: number;
  size_then: number | null;
  changed_by: RewindPerson[];
  last_changed_at: string | null;
  moved_from: string | null;
  selected: boolean;
  new_files: RewindNewFiles | null;
  result: RewindResult | null;
  result_text: string | null;
}

export interface RewindPage<T> {
  items: T[];
  next_cursor?: string | null;
}

export interface RewindHour {
  at: string;
  modified: number;
  deleted: number;
  created: number;
  renamed: number;
}

export interface RewindTimeline {
  record_since: string | null;
  gaps: Array<{ from: string; to: string }>;
  hours: RewindHour[];
}

export interface RewindAccount {
  id: number;
  name: string;
  email: string;
  changes: number;
  last_at: string | null;
}

export interface RewindRequest {
  storage_id: number;
  path: string;
  at: string;
  account_ids: number[];
  new_files: RewindNewFiles;
  new_files_folder?: string;
}

/** Which items a page or a bulk change is about. */
export interface RewindItemFilter {
  status?: RewindStatus;
  q?: string;
}

/** The statuses a preview ticks by itself, and those nobody can tick. The
 *  rest (`uncertain`, `conflict`) are left to the person. */
export const SUGGESTED: readonly RewindStatus[] = ['restore', 'from_trash', 'created'];
export const NEVER: readonly RewindStatus[] = ['impossible', 'skipped'];

const root = '/admin/rewinds';

export const RewindApi = {
  async create(body: RewindRequest): Promise<number> {
    return (await api.post<{ id: number }>(root, body, { params: langParam() })).data.id;
  },
  async list(cursor?: string, limit = 20): Promise<RewindPage<Rewind>> {
    return (await api.get<RewindPage<Rewind>>(root, { params: { limit, cursor, ...langParam() } })).data;
  },
  async get(id: number): Promise<Rewind> {
    return (await api.get<Rewind>(`${root}/${id}`, { params: langParam() })).data;
  },
  async items(
    id: number,
    /** `tz` is the zone the times in the reasons are said in. */
    q: RewindItemFilter & { selected?: boolean; result?: RewindResult; cursor?: string; limit?: number; tz?: string },
  ): Promise<RewindPage<RewindItem>> {
    return (await api.get<RewindPage<RewindItem>>(`${root}/${id}/items`, { params: { ...q, ...langParam() } })).data;
  },
  async change(
    id: number,
    what: { ids: number[] } | { filter: RewindItemFilter },
    to: { selected?: boolean; new_files?: RewindNewFiles },
  ): Promise<number> {
    return (await api.patch<{ changed: number }>(`${root}/${id}/items`, { ...what, ...to }, { params: langParam() })).data.changed;
  },
  async act(id: number, verb: 'start' | 'stop' | 'resume'): Promise<Rewind> {
    return (await api.post<Rewind>(`${root}/${id}/${verb}`, null, { params: langParam() })).data;
  },
  async remove(id: number): Promise<void> {
    await api.delete(`${root}/${id}`, { params: langParam() });
  },
  async csv(id: number, tz?: string): Promise<void> {
    saveResponse(await api.get<Blob>(`${root}/${id}/report.csv`, { params: { tz, ...langParam() }, responseType: 'blob' }), `rewind-${id}.csv`);
  },
  async timeline(storageId: number, path: string, from: Date, to: Date): Promise<RewindTimeline> {
    return (
      await api.get<RewindTimeline>(`${root}/timeline`, {
        params: { storage_id: storageId, path, from: from.toISOString(), to: to.toISOString() },
      })
    ).data;
  },
  async accounts(storageId: number, path: string, at: string): Promise<RewindAccount[]> {
    return (await api.get<{ items: RewindAccount[] }>(`${root}/accounts`, { params: { storage_id: storageId, path, at } })).data.items ?? [];
  },
};
