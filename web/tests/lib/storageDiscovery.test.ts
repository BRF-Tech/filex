// Task #453: the explorer finds the storages itself when it is given none.
//
// Red before: given no `storages`, `<filex-explorer>` opened an adapter called
// `brf`, which a server without one answers with 404 - an empty folder that
// read as a dead connection (the phone app's proof of concept, measured). The
// web app, the desktop app and the phone app's shell each carried the same
// step to avoid it.
import { describe, expect, it, vi } from 'vitest';
import { readFileSync } from 'node:fs';
import path from 'node:path';

import {
  discoversStorages,
  drivesRoot,
  storageDiscovery,
  storagesFromManagerRoot,
} from '@brftech/filex-core/src/lib/storageDiscovery';

describe('when the explorer looks for the storages itself', () => {
  it('only when nothing names one', () => {
    expect(discoversStorages({})).toBe(true);
    expect(discoversStorages({ storages: null })).toBe(true);
    expect(discoversStorages({ multiStorageRoot: true })).toBe(true);
    // A host's list, even an empty one, is its answer.
    expect(discoversStorages({ storages: [] })).toBe(false);
    expect(discoversStorages({ storages: [{ name: 'docs' }] })).toBe(false);
    // An embed that names the storage or the folder stays as it was.
    expect(discoversStorages({ defaultAdapter: 'main' })).toBe(false);
    expect(discoversStorages({ rootPath: 'main://projects/acme' })).toBe(false);
    expect(discoversStorages({ rootPath: '   ' })).toBe(true);
  });

  it('opens the drives root unless the host says otherwise or names a storage', () => {
    expect(drivesRoot({})).toBe(true);
    expect(drivesRoot({ storages: [{ name: 'a' }, { name: 'b' }] })).toBe(true);
    expect(drivesRoot({ multiStorageRoot: false })).toBe(false);
    expect(drivesRoot({ multiStorageRoot: true, defaultAdapter: 'main' })).toBe(true);
    expect(drivesRoot({ defaultAdapter: 'main' })).toBe(false);
    expect(drivesRoot({ rootPath: 'main://x' })).toBe(false);
  });
});

describe('the manager root, read', () => {
  it('takes the names in the server order, with what storage_info says', () => {
    expect(
      storagesFromManagerRoot({
        adapter: 'team',
        storages: ['team', 'arsiv', 'shared'],
        storage_info: [
          { name: 'team', read_only: false, sort_order: 1, perm: 'owner' },
          { name: 'arsiv', read_only: true, perm: 'viewer', coverage: { complete: false } },
          { name: 'shared', read_only: false, perm: 'root' },
        ],
        files: [{ path: 'team://a.txt' }],
      }),
    ).toEqual([
      { name: 'team', readOnly: false, sortOrder: 1, perm: 'owner' },
      { name: 'arsiv', readOnly: true, perm: 'viewer' },
      { name: 'shared', readOnly: false },
    ]);
  });

  it('an older server, a stranger answer, nothing', () => {
    expect(storagesFromManagerRoot({ storages: ['a'], storage_info: null })).toEqual([{ name: 'a' }]);
    expect(storagesFromManagerRoot({ storages: ['a', 'a', '', 7] })).toEqual([{ name: 'a' }]);
    expect(storagesFromManagerRoot({ storages: [] })).toEqual([]);
    expect(storagesFromManagerRoot(null)).toEqual([]);
    expect(storagesFromManagerRoot('<html>')).toEqual([]);
  });
});

describe('asking', () => {
  it('asks once however many listings wait, and keeps the answer', async () => {
    let release!: (v: unknown) => void;
    const ask = vi.fn(() => new Promise((r) => (release = r)));
    const d = storageDiscovery(ask);
    const a = d.ensure();
    const b = d.ensure();
    release({ storages: ['docs'] });
    expect(await a).toEqual([{ name: 'docs' }]);
    expect(await b).toEqual([{ name: 'docs' }]);
    expect(d.list.value).toEqual([{ name: 'docs' }]);
    await d.ensure();
    expect(ask).toHaveBeenCalledTimes(1);
  });

  it('a failed ask is the listing’s error, and the next listing asks again', async () => {
    const ask = vi
      .fn<() => Promise<unknown>>()
      .mockRejectedValueOnce(Object.assign(new Error('server said 502'), { status: 502 }))
      .mockResolvedValueOnce({ storages: ['docs'] });
    const d = storageDiscovery(ask);
    await expect(d.ensure()).rejects.toThrow('502');
    expect(d.list.value).toBeNull();
    expect(await d.ensure()).toEqual([{ name: 'docs' }]);
  });

  it('Refresh asks again and keeps the old list until the answer', async () => {
    let n = 0;
    const d = storageDiscovery(async () => ({ storages: n++ === 0 ? ['docs'] : ['docs', 'new'] }));
    await d.ensure();
    const again = d.refresh();
    expect(d.list.value).toEqual([{ name: 'docs' }]);
    await again;
    expect(d.list.value?.map((s) => s.name)).toEqual(['docs', 'new']);
  });
});

describe('the explorer reads one list', () => {
  const root = path.resolve(__dirname, '../../..');
  const explorer = readFileSync(path.join(root, 'packages/core/src/FileExplorer.vue'), 'utf8');

  it('every storage read goes through the host’s list or the found one', () => {
    // The one place the host's list is read is the computed that falls back.
    expect(explorer.match(/props\.config\.storages/g)).toHaveLength(1);
    expect(explorer).toMatch(/const configStorages = computed[\s\S]{0,120}props\.config\.storages \?\? \(discoversHere\.value/);
    expect(explorer).toContain('const multiStorageRoot = computed(() => drivesRoot(props.config));');
  });

  it('the first folder waits for the storages, inside the listing’s own error handling', () => {
    const body = explorer.slice(explorer.indexOf('async function loadListing('));
    const tryAt = body.indexOf('  try {\n    notFoundPath.value');
    const ask = body.indexOf('await discovery.ensure();');
    const catchAt = body.indexOf('  } catch (err) {');
    expect(tryAt).toBeGreaterThan(-1);
    expect(ask).toBeGreaterThan(tryAt);
    expect(ask).toBeLessThan(catchAt);
  });

  it('Refresh asks the server again when the explorer found the storages', () => {
    const fn = explorer.slice(explorer.indexOf('function refreshAll()'), explorer.indexOf('function refreshAll()') + 600);
    expect(fn).toContain('discovery.refresh()');
  });

  it('the desktop window leaves the drives root and the opening folder to the explorer', () => {
    const app = readFileSync(path.join(root, 'desktop/ui/app.html'), 'utf8');
    const mount = app.slice(app.indexOf("explorer = document.createElement('filex-explorer')"));
    const config = mount.slice(0, mount.indexOf('openInHost'));
    expect(config).not.toMatch(/multiStorageRoot:/);
    // Home, for a window opened on it (#486), and no other folder.
    expect(config.match(/.*initialPath:.*/g)?.map((l) => l.trim())).toEqual(["...(onHome ? { initialPath: '.home' } : {}),"]);
  });
});
