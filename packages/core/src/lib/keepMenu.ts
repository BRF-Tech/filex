/**
 * keepMenu — the desktop app's sync rows of a folder's (or a file's) menu, as
 * pure data. `FileExplorer.keepActionsFor` draws them under the item's own
 * verbs, on a storage row too (a whole storage can be kept or synced).
 *
 * They exist only where the host says it can sync (`config.desktopSync`, the
 * desktop app's bridge): the web app and the embeds pass none and get none of
 * these rows. That is the one platform-specific part - folder sync runs in the
 * desktop app - and the decision is the host's capability, never a surface's
 * name.
 *
 *   - **Keep on this computer** - the folder under the account's filex folder,
 *     `<storage>/<path>` (the host's `keep`).
 *   - **Sync this folder…** (task #481, GitHub #163) - the folder synced with
 *     a folder the person picks on this computer: App settings → Synced
 *     folders → "Sync a folder…", with the server folder already chosen (the
 *     host's `syncTo`). People who never opened App settings did not find
 *     that flow, and asked for it on the right-click. Only where nothing
 *     synced covers it yet: inside a synced folder it is synced already, and
 *     above one it would sync that one twice.
 *   - **Sync this file…** (task #510, GitHub #188) - the same for one file,
 *     where the host says its `syncTo` takes files (`syncToFiles`): the person
 *     picks the folder on this computer, and the file is kept there under its
 *     own name (a file pair keeps its name on both sides). A config file can
 *     then live where its program reads it, not under the filex folder.
 *   - Online only / kept with its parent / open the local folder, by state.
 */

/** How a row relates to what is synced on this computer: exactly a pair,
 *  inside one (inherited), above some (partial), or none of them. */
export type KeepState = 'none' | 'kept' | 'inherited' | 'partial';

/** The `ContextAction` fields these rows fill (the menu's own type owns the rest). */
export interface KeepMenuRow {
  key: string;
  label: string;
  divider?: boolean;
  disabled?: boolean;
  hidden?: boolean;
}

export interface KeepMenuTarget {
  state: KeepState;
  /** A folder (or a storage); false for a file. */
  dir: boolean;
  /** The host can sync a folder with one the person picks (`desktopSync.syncTo`). */
  syncTo: boolean;
  /** Its `syncTo` takes a single file too (`desktopSync.syncToFiles`). */
  syncToFiles?: boolean;
}

export function keepMenuRows(t: (key: string) => string, row: KeepMenuTarget): KeepMenuRow[] {
  const st = row.state;
  const syncable = row.syncTo && (row.dir || row.syncToFiles === true);
  return [
    { divider: true, key: 'sep-keep', label: '' },
    { key: 'keep-local', label: t('ctx.keep_local'), hidden: st === 'kept' || st === 'inherited' },
    {
      key: 'sync-to',
      label: t(row.dir ? 'ctx.sync_to' : 'ctx.sync_to_file'),
      hidden: !syncable || st !== 'none',
    },
    { key: 'keep-online', label: t('ctx.keep_online'), hidden: st !== 'kept' },
    { key: 'keep-inherited', label: t('ctx.keep_inherited'), disabled: true, hidden: st !== 'inherited' },
    { key: 'keep-reveal', label: t('ctx.keep_reveal'), hidden: st !== 'kept' && st !== 'inherited' },
  ];
}
