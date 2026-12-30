// #481 (GitHub #163) - "Sync this folder…" on a folder's right-click, beside
// "Keep on this computer": the desktop app's "Sync a folder…" flow (App
// settings → Synced folders) with the server folder already chosen. People
// who never opened App settings did not find it. The rows are lib/keepMenu's;
// the host's capability (`desktopSync.syncTo`) decides whether the row is
// there, never a surface's name, and only the desktop app passes it.
//
// #510 (GitHub #188) - "Sync this file…" on a file's right-click: the same
// flow for one file (a config file synced where its program reads it), where
// the host says its syncTo takes files (`desktopSync.syncToFiles`).
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

import { en } from '@brftech/filex-core/src/locales/en';
import { tr } from '@brftech/filex-core/src/locales/tr';
import { actionIconSvg } from '@brftech/filex-core/src/lib/actionIcons';
import { keepMenuRows, type KeepState } from '@brftech/filex-core/src/lib/keepMenu';

const t = (k: string) => en[k] ?? k;
const shown = (state: KeepState, dir: boolean, syncTo: boolean, syncToFiles = false) =>
  keepMenuRows(t, { state, dir, syncTo, syncToFiles })
    .filter((r) => !r.hidden && !r.divider)
    .map((r) => r.key);

describe('lib/keepMenu', () => {
  it('offers Sync this folder… on a folder nothing synced covers, beside Keep', () => {
    expect(shown('none', true, true)).toEqual(['keep-local', 'sync-to']);
    const row = keepMenuRows(t, { state: 'none', dir: true, syncTo: true }).find((r) => r.key === 'sync-to');
    expect(row?.label).toBe('Sync this folder…');
  });

  it('not without the host’s syncTo: the menu is what it was', () => {
    expect(shown('none', true, false)).toEqual(['keep-local']);
    expect(shown('kept', true, false)).toEqual(['keep-online', 'keep-reveal']);
    expect(shown('inherited', true, false)).toEqual(['keep-inherited', 'keep-reveal']);
    expect(shown('partial', true, false)).toEqual(['keep-local']);
    // syncToFiles alone is no syncTo.
    expect(shown('none', false, false, true)).toEqual(['keep-local']);
  });

  it('not on a folder synced already, inside one or above one', () => {
    expect(shown('kept', true, true)).toEqual(['keep-online', 'keep-reveal']);
    expect(shown('inherited', true, true)).toEqual(['keep-inherited', 'keep-reveal']);
    expect(shown('partial', true, true), 'above a synced folder it would sync that one twice').toEqual(['keep-local']);
  });

  it('offers Sync this file… on a file only where the host’s syncTo takes files', () => {
    // A host written for folders is never handed a file.
    expect(shown('none', false, true)).toEqual(['keep-local']);
    expect(shown('none', false, true, true)).toEqual(['keep-local', 'sync-to']);
    const row = keepMenuRows(t, { state: 'none', dir: false, syncTo: true, syncToFiles: true }).find((r) => r.key === 'sync-to');
    expect(row?.label).toBe('Sync this file…');
    // A synced file, or one inside a synced folder, is synced already.
    expect(shown('kept', false, true, true)).toEqual(['keep-online', 'keep-reveal']);
    expect(shown('inherited', false, true, true)).toEqual(['keep-inherited', 'keep-reveal']);
    // A folder keeps its own label with syncToFiles on.
    const dirRow = keepMenuRows(t, { state: 'none', dir: true, syncTo: true, syncToFiles: true }).find((r) => r.key === 'sync-to');
    expect(dirRow?.label).toBe('Sync this folder…');
  });

  it('says it in both languages, with eşitle (folder sync’s Turkish word), and has a glyph', () => {
    expect(en['ctx.sync_to']).toBe('Sync this folder…');
    expect(tr['ctx.sync_to']).toBe('Bu klasörü eşitle…');
    expect(en['ctx.sync_to_file']).toBe('Sync this file…');
    expect(tr['ctx.sync_to_file']).toBe('Bu dosyayı eşitle…');
    expect(actionIconSvg('sync-to')).toContain('<path');
  });

  it('the explorer builds its rows here and asks the host’s capability, not a surface', () => {
    const src = readFileSync(path.resolve(__dirname, '../../../packages/core/src/FileExplorer.vue'), 'utf8');
    const fn = src.slice(src.indexOf('function keepActionsFor('), src.indexOf('async function startKeeping('));
    expect(fn).toMatch(/keepMenuRows\(t, \{/);
    expect(fn).toMatch(/syncTo: typeof ds\.syncTo === 'function'/);
    expect(fn).toMatch(/syncToFiles: ds\.syncToFiles === true/);
    const action = src.slice(src.indexOf("case 'sync-to': {"), src.indexOf("case 'keep-online': {"));
    expect(action).toMatch(/const kind = node\.type === 'file' \? 'file' : 'dir';/);
    expect(action).toMatch(/startKeeping\(remote, \(\) => syncTo\(remote, kind\)\)/);
  });

  it('the desktop app passes syncTo and syncToFiles, through the same IPC as App settings’ Sync a folder…', () => {
    const app = readFileSync(path.resolve(__dirname, '../../../desktop/ui/app.html'), 'utf8');
    expect(app).toMatch(
      /syncTo: \(remote, kind\) => window\.filexApp\.addSync\(remote, account\.id, kind === 'file' \? 'file' : 'dir'\),\s*syncToFiles: true,/,
    );
    // App settings' picker lists files too, and syncs a chosen one as a file.
    expect(app).toMatch(/window\.filexApp\.addSync\(pkFile, undefined, 'file'\)/);
    const preload = readFileSync(path.resolve(__dirname, '../../../desktop/src/preload-app.cts'), 'utf8');
    expect(preload).toMatch(
      /addSync: \(remotePath: string, accountId\?: string, kind\?: 'dir' \| 'file'\) =>\s*ipcRenderer\.invoke\('sync:add', remotePath, accountId, kind\)/,
    );
  });

  it('the desktop app’s sync:add keeps a file under its own name in the folder picked, and asks the snap first', () => {
    const main = readFileSync(path.resolve(__dirname, '../../../desktop/src/main.ts'), 'utf8');
    const handler = main.slice(main.indexOf("ipcMain.handle('sync:add',"), main.indexOf("ipcMain.handle('sync:remove',"));
    expect(handler).toMatch(/if \(kind === 'file'\) \{/);
    expect(handler).toMatch(/const local = path\.join\(dir, fsSegment\(name\)\);/);
    expect(handler).toMatch(/if \(!\(await snapReaches\(local\)\)\) return publicState\(\);/);
    expect(handler).toMatch(/await addPair\(local, file, acc\.id, true, effectiveLocale\(\), picked\.notFilex\);/);
    // Every sync folder picked goes past the same snap check.
    const pick = main.slice(main.indexOf('async function pickSyncFolder('), main.indexOf('async function explainRemovableMedia('));
    expect(pick).toMatch(/if \(!\(await snapReaches\(dir\)\)\) return null;/);
  });
});
