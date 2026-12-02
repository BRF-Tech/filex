import { defineStore } from 'pinia';
import { computed, ref } from 'vue';

import { StorageDriversApi } from '@/api/storageDrivers';
import type { StorageDriver, StorageDriverDescriptor, StorageField, SyncMode } from '@/api/types';

/**
 * The one source every admin surface uses to know what a storage driver
 * needs: the "new storage" page, the storage editor and the replication
 * target dialog all render their form from these descriptors.
 *
 * Fetched once per session; `fetch()` is safe to call from every view, and
 * every caller that awaits it has the list when it resolves.
 */
export const useStorageDriversStore = defineStore('storageDrivers', () => {
  const items = ref<StorageDriverDescriptor[]>([]);
  const loading = ref(false);
  const loaded = ref(false);
  const error = ref<string | null>(null);

  const names = computed(() => items.value.map((d) => d.driver));

  /** The request under way, which a second caller waits on. */
  let inflight: Promise<void> | null = null;

  /**
   * Loads the list once. A call while a load is under way waits for that
   * load: until 0.63.0 it returned at once, and the new storage page, whose
   * StorageDriverFields child had started the load in its own onMounted
   * (a child's runs before its parent's), read its defaults from an empty
   * list - the access control switch off, polling, no field defaults - and
   * the panel made new storages open to every account (task #381's
   * end-to-end spec, 318-rbac-default, on 0.63.0's gate).
   */
  function fetch(force = false): Promise<void> {
    if (inflight) return inflight;
    if (loaded.value && !force) return Promise.resolve();
    loading.value = true;
    error.value = null;
    inflight = (async () => {
      try {
        items.value = await StorageDriversApi.list();
        loaded.value = true;
      } catch (e: unknown) {
        // Best effort: a surface that cannot reach the catalogue shows an
        // empty driver list and says so rather than falling back to a
        // hardcoded one — a stale hardcoded list is what broke the form.
        error.value = e instanceof Error ? e.message : String(e);
      } finally {
        loading.value = false;
        inflight = null;
      }
    })();
    return inflight;
  }

  function descriptor(driver: StorageDriver | undefined): StorageDriverDescriptor | undefined {
    if (!driver) return undefined;
    return items.value.find((d) => d.driver === driver);
  }

  function fields(driver: StorageDriver | undefined): StorageField[] {
    return descriptor(driver)?.fields ?? [];
  }

  /** The scan settings a storage on this driver has (`scan_fields`). */
  function scanFields(driver: StorageDriver | undefined): StorageField[] {
    return descriptor(driver)?.scan_fields ?? [];
  }

  /** The lazy catalog's settings (`lazy_fields`) — empty for a driver a
   *  storage cannot be cataloged lazily on, which is how the form knows not
   *  to offer the mode. */
  function lazyFields(driver: StorageDriver | undefined): StorageField[] {
    return descriptor(driver)?.lazy_fields ?? [];
  }

  /**
   * The sync mode a new storage on this driver starts with: the server's
   * default for it (`default_sync_mode`, #351 - live watching for a local
   * storage). A server that does not say (before 0.61) polls, as it did.
   */
  function defaultSyncMode(driver: StorageDriver | undefined): SyncMode {
    return descriptor(driver)?.default_sync_mode ?? 'poll';
  }

  /**
   * Whether a new storage on this driver starts with per-item access control
   * on: the server's default (`default_rbac_enabled`, model.RBACEnabledFor -
   * on since 0.63, task #381), never one of the form's own. A server that
   * does not say (before 0.63) started new storages with it off.
   */
  function defaultRbacEnabled(driver: StorageDriver | undefined): boolean {
    return descriptor(driver)?.default_rbac_enabled ?? false;
  }

  /**
   * Fresh config for a driver: every declared field seeded with its
   * default (or an empty value of the right type). Switching drivers
   * replaces the config wholesale — stale keys from the previous driver
   * are never carried over.
   */
  function defaults(driver: StorageDriver | undefined): Record<string, unknown> {
    const out: Record<string, unknown> = {};
    for (const f of fields(driver)) {
      if (f.default !== undefined && f.default !== null) {
        out[f.key] = f.default;
        continue;
      }
      switch (f.type) {
        case 'bool':
          out[f.key] = false;
          break;
        case 'int':
          out[f.key] = null;
          break;
        default:
          out[f.key] = '';
      }
    }
    return out;
  }

  return {
    items,
    loading,
    loaded,
    error,
    names,
    fetch,
    descriptor,
    fields,
    scanFields,
    lazyFields,
    defaultSyncMode,
    defaultRbacEnabled,
    defaults,
  };
});
