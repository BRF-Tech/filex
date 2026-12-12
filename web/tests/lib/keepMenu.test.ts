// #481 (GitHub #163) - "Sync this folder…" on a folder's right-click, beside
// "Keep on this computer": the desktop app's "Sync a folder…" flow (App
// settings → Synced folders) with the server folder already chosen. People
// who never opened App settings did not find it. The rows are lib/keepMenu's;
// the host's capability (`desktopSync.syncTo`) decides whether the row is
// there, never a surface's name, and only the desktop app passes it.
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

import { en } from '@brftech/filex-core/src/locales/en';
import { tr } from '@brftech/filex-core/src/locales/tr';
import { actionIconSvg } from '@brftech/filex-core/src/lib/actionIcons';
import { keepMenuRows, type KeepState } from '@brftech/filex-core/src/lib/keepMenu';

const t = (k: string) => en[k] ?? k;
const shown = (state: KeepState, dir: boolean, syncTo: boolean) =>
  keepMenuRows(t, { state, dir, syncTo })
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
  });

  it('not on a file, nor on a folder synced already, inside one or above one', () => {
    expect(shown('none', false, true)).toEqual(['keep-local']);
    expect(shown('kept', true, true)).toEqual(['keep-online', 'keep-reveal']);
    expect(shown('inherited', true, true)).toEqual(['keep-inherited', 'keep-reveal']);
    expect(shown('partial', true, true), 'above a synced folder it would sync that one twice').toEqual(['keep-local']);
  });

  it('says it in both languages, with eşitle (folder sync’s Turkish word), and has a glyph', () => {
    expect(en['ctx.sync_to']).toBe('Sync this folder…');
    expect(tr['ctx.sync_to']).toBe('Bu klasörü eşitle…');
    expect(actionIconSvg('sync-to')).toContain('<path');
  });

  it('the explorer builds its rows here and asks the host’s capability, not a surface', () => {
    const src = readFileSync(path.resolve(__dirname, '../../../packages/core/src/FileExplorer.vue'), 'utf8');
    const fn = src.slice(src.indexOf('function keepActionsFor('), src.indexOf('async function startKeeping('));
    expect(fn).toMatch(/keepMenuRows\(t, \{/);
    expect(fn).toMatch(/syncTo: typeof ds\.syncTo === 'function'/);
    expect(src).toMatch(/case 'sync-to': \{[\s\S]*?startKeeping\(remote, \(\) => syncTo\(remote\)\)/);
  });

  it('the desktop app passes syncTo, through the same IPC as App settings’ Sync a folder…', () => {
    const app = readFileSync(path.resolve(__dirname, '../../../desktop/ui/app.html'), 'utf8');
    expect(app).toMatch(/syncTo: \(remote\) => window\.filexApp\.addSync\(remote, account\.id\)/);
    const preload = readFileSync(path.resolve(__dirname, '../../../desktop/src/preload-app.cts'), 'utf8');
    expect(preload).toMatch(/addSync: \(remotePath: string, accountId\?: string\) =>\s*ipcRenderer\.invoke\('sync:add', remotePath, accountId\)/);
  });
});
