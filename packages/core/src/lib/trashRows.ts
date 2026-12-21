/**
 * trashRows - Trash entries as explorer rows (FileExplorer's Trash view).
 *
 * Pure, so a test reads the rows the Trash draws without mounting the
 * explorer (web/tests/composables/useSelectionRowKey.test.ts).
 */
import type { FileNode, TrashEntry } from '../types/FileNode';

/** Trash entries as explorer rows. Each row keeps its node `id` so restore
 *  and purge can target it. `purging` holds the entries a permanent delete
 *  is on its way for. */
export function trashRowsOf(entries: TrashEntry[], purging: ReadonlySet<number>): FileNode[] {
  return entries.map(
    (e) =>
      ({
        type: 'file',
        id: e.id,
        /* GitHub #198 - WHICH ROW it is (lib/rowKey). The path below is where
           it was deleted from, and one path is in the Trash as often as it
           was deleted: twenty saves of an Office temporary file are twenty
           rows on one path. The entry's id is one row's alone. */
        row_key: `trash:${e.id}`,
        /* Which storage's trash it is in: a permanent delete is one job per
           storage, and each job's rows are the ones it deletes. */
        storage_id: e.storage_id,
        /* ⚠ The ORIGINAL path, which the server sends with its leading
           slash: `depo:///x.txt` put an empty segment in the Location
           column ("depo/"), so it is dropped here. */
        path: e.storage_name ? `${e.storage_name}://${e.path.replace(/^\/+/, '')}` : e.path,
        basename: e.name,
        extension: e.name.includes('.') ? e.name.split('.').pop() || '' : '',
        storage: e.storage_name || '',
        visibility: 'private',
        /* tablo:t1 - ⚠ BOTH. Every view reads `size` (the Size column, the
           info panel); only the upload code reads `file_size`. Setting one of
           the two left every trashed row with a blank Size cell. */
        size: e.size,
        file_size: e.size,
        mime_type: e.mime || '',
        /* The date the Trash's date column prints and sorts by - WHEN it was
           deleted. A trashed row has no modification date to show, and the
           column read "-" for every row. */
        last_modified: Date.parse(e.deleted_at) || undefined,
        extra_metadata: {
          deleted_at: e.deleted_at,
          ttl_days: e.ttl_days ?? null,
          /* A permanent delete is on its way for it (purgeSelection). */
          purging: purging.has(e.id),
          /* #71 - a discarded draft of the asker's: its Location reads
             "Drafts" (ListView), which is where Restore puts it back. */
          ...(e.draft ? { draft: true } : {}),
        },
        /* Who put it here - the Trash draws it where a folder draws the
           owner. Keys absent when nobody is named, as the listing sends. */
        ...(e.deleted_by_id !== undefined ? { deleted_by_id: e.deleted_by_id } : {}),
        ...(e.deleted_by_name ? { deleted_by_name: e.deleted_by_name } : {}),
        ...(e.deleted_by_self ? { deleted_by_self: true } : {}),
        /* wiring:e2 names - the encrypted folder it was deleted from. */
        ...((e as { e2e_root?: string }).e2e_root ? { e2e_root: (e as { e2e_root?: string }).e2e_root } : {}),
      }) as unknown as FileNode,
  );
}
