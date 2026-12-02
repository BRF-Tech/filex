// Tests for src/stores/storageDrivers.ts: one load of the driver list, which
// every caller waits on (0.63.0's gate). StorageDriversApi is mocked
// module-wide.
//
// ⚠ What went wrong: a call while a load was under way returned at once. The
// new storage page's StorageDriverFields child starts the load in its own
// onMounted, which runs before the page's; the page's `await fetch()` came
// back before the list had, the page read its defaults from an empty list,
// and the panel made new storages with access control off and polling.
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { createPinia, setActivePinia } from 'pinia';

vi.mock('@/api/storageDrivers', () => ({
  StorageDriversApi: { list: vi.fn() },
}));

import { StorageDriversApi } from '@/api/storageDrivers';
import type { StorageDriverDescriptor } from '@/api/types';
import { useStorageDriversStore } from '@/stores/storageDrivers';

const LOCAL = { driver: 'local', label: 'Local', fields: [], default_sync_mode: 'lazy', default_rbac_enabled: true } as unknown as StorageDriverDescriptor;
const list = vi.mocked(StorageDriversApi.list);

/** A load that answers when the test says so. */
function deferred() {
  let resolve!: (v: StorageDriverDescriptor[]) => void;
  let reject!: (e: unknown) => void;
  const promise = new Promise<StorageDriverDescriptor[]>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

beforeEach(() => {
  setActivePinia(createPinia());
  list.mockReset();
});

describe('storage drivers store: one load, every caller waits for it', () => {
  // Break: `if (loading.value) return;` in fetch - the second caller's
  // await resolves with the list still empty.
  it('a second call while the first is under way waits for the same load', async () => {
    const d = deferred();
    list.mockReturnValueOnce(d.promise);
    const store = useStorageDriversStore();
    const first = store.fetch();
    // What the second caller sees the moment its await comes back.
    const second = store.fetch().then(() => store.names.slice());
    setTimeout(() => d.resolve([LOCAL]), 10);
    expect(await second, 'the second call comes back with the list').toEqual(['local']);
    await first;
    expect(list).toHaveBeenCalledTimes(1);
    expect(store.loaded).toBe(true);
    expect(store.defaultRbacEnabled('local')).toBe(true);
    expect(store.defaultSyncMode('local')).toBe('lazy');
    // Loaded: no second request.
    await store.fetch();
    expect(list).toHaveBeenCalledTimes(1);
  });

  // Break: leave the failed load as the one in flight (no `finally`) - every
  // later call waits on a load that is over, and the list never comes.
  it('a failed load says so, both callers return, and the next call loads again', async () => {
    const d = deferred();
    list.mockReturnValueOnce(d.promise).mockResolvedValueOnce([LOCAL]);
    const store = useStorageDriversStore();
    const both = Promise.all([store.fetch(), store.fetch()]);
    d.reject(new Error('the catalogue is down'));
    await both;
    expect(store.error).toBe('the catalogue is down');
    expect(store.loaded).toBe(false);
    expect(store.loading).toBe(false);
    expect(store.items).toEqual([]);

    await store.fetch();
    expect(list).toHaveBeenCalledTimes(2);
    expect(store.error).toBeNull();
    expect(store.loaded).toBe(true);
    expect(store.names).toEqual(['local']);
  });

  it('force loads again once the list is there', async () => {
    list.mockResolvedValueOnce([LOCAL]).mockResolvedValueOnce([LOCAL, { ...LOCAL, driver: 's3' } as StorageDriverDescriptor]);
    const store = useStorageDriversStore();
    await store.fetch();
    await store.fetch(true);
    expect(list).toHaveBeenCalledTimes(2);
    expect(store.names).toEqual(['local', 's3']);
  });
});
