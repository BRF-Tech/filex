import { api } from './client';
import type { PendingOp } from './ops';

export interface TrashEntry {
  id: number;
  storage_id: number;
  storage_name?: string;
  path: string;
  name: string;
  size: number;
  mime?: string;
  deleted_at: string;
  /** Days remaining before automatic purge. */
  ttl_days?: number;
  /** Who put it in the trash; every key absent when nobody is named (the
   *  scanner found it gone, or it was trashed before filex kept this). */
  deleted_by_id?: number;
  deleted_by_name?: string;
  deleted_by_self?: boolean;
}

export interface TrashList {
  entries: TrashEntry[];
  /** Every entry this admin may see, not the page's. */
  total: number;
  /** The bytes of every entry, not the page's. */
  total_bytes?: number;
  /** How much the trash holds, said by the server. */
  summary?: string;
  limit: number;
  offset: number;
}

/** "Empty trash" asked as a dry run: what it would delete, counted the way
 *  the purge counts, and the dialog's sentence for it. */
export interface TrashEmptyPreview {
  dry_run: true;
  count: number;
  bytes: number;
  /** What stays: the protection period still holds it. */
  protected?: number;
  /** This administrator may delete that too, with a reason. */
  can_override?: boolean;
  summary: string;
}

/**
 * One "empty the trash" run, as `POST` and `GET /admin/trash/empty` report it.
 * `running: false` is the end — `purged` can finish below `total`, because a
 * folder takes the rows inside it along. `GET` answers `{ running: false }`
 * alone when this tenant has not started a run since the server did.
 */
export interface TrashEmptyStatus {
  ok?: boolean;
  /** The ops row behind the run: it is in the tray, and cancelEmpty stops it. */
  op_id?: number;
  running: boolean;
  /** Waiting its turn behind another purge; `running` is true meanwhile. */
  queued?: boolean;
  /** Somebody stopped it; what it had not reached is still in the trash. */
  cancelled?: boolean;
  storage_id?: number;
  older_than_days?: number;
  /** Rows in the run's scope when it started, and the bytes their files hold. */
  total?: number;
  total_bytes?: number;
  scanned?: number;
  purged?: number;
  failed?: number;
  bytes?: number;
  error?: string;
  started_at?: string;
  finished_at?: string;
  /** Where the run stands, said by the server in the admin's language
   *  ("Emptying the trash… 120 of 61,844", "Trash emptied: …"). */
  summary?: string;
}

/**
 * A deleted folder the purge keeps because rows that are not deleted are still
 * under it (`GET /admin/trash/held`, issue #383). An older version deleted the
 * folder's row alone; its items stayed, and the explorer does not show them in
 * the folder. Not a trash entry: the list above never shows it.
 */
export interface HeldFolder {
  id: number;
  storage_id: number;
  storage_name?: string;
  /** Where the folder was. */
  path: string;
  deleted_at: string;
  /** How many items that are not deleted are still under it. */
  live_rows: number;
  /** Its own bytes are in the trash; false: deleted where it stood. */
  in_trash: boolean;
  /** The live folder at the same path now (the scan found it again). */
  replaced_by?: number;
  /** What that folder holds itself: "Move to trash" takes it too. */
  replaced_rows?: number;
}

/** What "Put back" did (`POST /admin/trash/held/{id}/reattach`). */
export interface HeldReattach {
  ok: boolean;
  folder_id: number;
  moved: number;
  skipped: number;
  revived: boolean;
  /** The folder that came back was in the trash (the ordinary restore). */
  from_trash?: boolean;
}

/**
 * A file in a storage's trash that no entry stands for (`GET
 * /admin/trash/strays`): a delete that was cut short left it. Nobody knows
 * whose it was or where it lay.
 */
export interface TrashStray {
  /** How the server names it: its place under the trash. */
  key: string;
  /** Its name, with the way to it from the folder that was deleted. */
  path: string;
  name: string;
  size: number;
  deleted_at?: string;
}

export interface TrashStrayList {
  entries: TrashStray[];
  /** Where to go on; absent when the whole trash was looked at. */
  next?: string;
  /** A folder in `entries` has more files than are shown. */
  partial?: boolean;
  /** Deletes left out because they may still be at work. */
  recent?: number;
  /** Links left out, and folders the storage cannot tell from a link. */
  links?: number;
}

/** What a restore or a delete of such files did, file by file. */
export interface TrashStrayResult {
  done: number;
  failed: number;
  /** `message` is the server's sentence in the reader's language. */
  failures: Array<{ key: string; error: string; message: string }>;
  /** Some are `protected`, and this administrator may delete them with a reason. */
  can_override?: boolean;
}

function overriding(reason?: string) {
  return reason ? { params: { override_reason: reason } } : undefined;
}

export const trashApi = {
  /** One look at a storage's trash. The server answers within 40 s with what
   *  it found until then and where to go on. */
  async strays(storageId: number, after?: string): Promise<TrashStrayList> {
    const res = await api.get<TrashStrayList>('/admin/trash/strays', {
      params: { storage_id: storageId, ...(after ? { after } : {}) },
      timeout: 60_000,
    });
    return { ...res.data, entries: res.data?.entries ?? [] };
  },

  /** Put such files into `dest` (`storage://folder`), at most 200 a call. */
  async restoreStrays(storageId: number, keys: string[], dest: string): Promise<TrashStrayResult> {
    const res = await api.post<TrashStrayResult>(
      '/admin/trash/strays/restore',
      { storage_id: storageId, keys, dest },
      { timeout: 120_000 },
    );
    return res.data;
  },

  /** Delete such files for good, at most 200 a call. */
  async deleteStrays(storageId: number, keys: string[], reason?: string): Promise<TrashStrayResult> {
    const res = await api.post<TrashStrayResult>(
      '/admin/trash/strays/delete',
      { storage_id: storageId, keys, ...(reason ? { override_reason: reason } : {}) },
      { timeout: 120_000 },
    );
    return res.data;
  },

  /** Deleted folders the purge keeps (issue #383); [] on a server without
   *  the endpoint, which has none to show. */
  async held(): Promise<HeldFolder[]> {
    try {
      const res = await api.get<{ folders?: HeldFolder[] }>('/admin/trash/held');
      return res.data?.folders ?? [];
    } catch (err: any) {
      if (err?.response?.status === 404) return [];
      throw err;
    }
  },

  /** Put a held folder's items back where the storage has them. */
  async reattachHeld(id: number): Promise<HeldReattach> {
    const res = await api.post<HeldReattach>(`/admin/trash/held/${id}/reattach`);
    return res.data;
  },

  /** Move a held folder and its items to the trash, the ordinary way: a job of
   *  the queue (`op`), restorable for the retention period. */
  async discardHeld(id: number): Promise<{ op: PendingOp | null }> {
    const res = await api.post<{ op?: PendingOp }>(`/admin/trash/held/${id}/discard`);
    return { op: res.data?.op ?? null };
  },

  /** List soft-deleted nodes across storages. */
  /** `id`: that one entry, the way the list would show it (the link from a
   *  grant on something in the trash). */
  async list(params: { storage_id?: number; limit?: number; offset?: number; id?: number } = {}) {
    const res = await api.get<TrashList>('/files/manager/trash', { params });
    return res.data;
  },

  /** Restore a node (clears `deleted_at`). */
  async restore(nodeId: number) {
    const res = await api.post('/files/manager/restore', { node_id: nodeId });
    return res.data;
  },

  /** Permanently delete a single node (admin or owner). `reason`: why it goes
   *  while the protection period still holds it (lib/protectedDelete). */
  async purge(nodeId: number, reason?: string) {
    const res = await api.delete(`/admin/trash/${nodeId}`, overriding(reason));
    return res.data;
  },

  /**
   * Restore as jobs of the operations queue, on a server whose capabilities
   * list `restore` under `queued`: answered at once, one job per storage. A
   * folder comes back one object at a time, longer than this client waits.
   */
  async restoreQueued(nodeIds: number[]): Promise<{ ops: PendingOp[] }> {
    const res = await api.post<{ ops?: PendingOp[] }>('/files/manager/restore?queued=1', { node_ids: nodeIds });
    return { ops: res.data?.ops ?? [] };
  },

  /** Permanently delete as a job of the queue (capabilities `queued`: `purge`). */
  async purgeQueued(nodeId: number, reason?: string): Promise<{ op: PendingOp | null }> {
    const res = await api.delete<{ op?: PendingOp }>(`/admin/trash/${nodeId}?queued=1`, overriding(reason));
    return { op: res.data?.op ?? null };
  },

  /**
   * Start emptying the trash (admin). `storage_id` / `older_than_days`
   * optional. The answer is the final count when the purge finished within a
   * few seconds (`running: false`), otherwise its progress so far (`running:
   * true`) while it goes on in the background — follow it with emptyStatus().
   * 409 `BUSY` while another purge holds the trash.
   */
  async empty(
    opts: { storage_id?: number; older_than_days?: number; override_reason?: string } = {},
  ): Promise<TrashEmptyStatus> {
    const res = await api.post<TrashEmptyStatus>('/admin/trash/empty', opts);
    return res.data;
  },

  /**
   * What `empty` would delete with the same `storage_id` / `older_than_days`,
   * nothing deleted: the server's count over everything the purge reaches,
   * and the confirmation's sentence for it.
   */
  async emptyPreview(
    opts: { storage_id?: number; older_than_days?: number; include_protected?: 1 } = {},
  ): Promise<TrashEmptyPreview> {
    const res = await api.get<TrashEmptyPreview>('/admin/trash/empty/preview', { params: opts });
    return res.data;
  },

  /** The latest empty this tenant started: still running, or how it ended. */
  async emptyStatus(): Promise<TrashEmptyStatus> {
    const res = await api.get<TrashEmptyStatus>('/admin/trash/empty');
    return res.data;
  },

  /** Stop a running empty: the queue's own cancel, by its ops row. What it
   *  purged is gone; the rest stays in the trash. */
  async cancelEmpty(opId: number): Promise<void> {
    await api.post(`/files/ops/${opId}/cancel`);
  },
};
