// usePluginActions — one fetch per endpoint shared by every explorer on the
// page, nothing at all while the feature is off, and the run body the
// contract names (adapter-qualified paths).
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { effectScope, nextTick, ref } from 'vue';

import {
  __resetPluginActions,
  invalidatePluginActions,
  usePluginActions,
} from '@brftech/filex-core/src/composables/usePluginActions';
import type { FileApi } from '@brftech/filex-core/src/composables/useFileApi';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';

const listing = {
  actions: [
    { plugin: 'sign', id: 'sign', key: 'plugin:sign/sign', label: { en: 'Sign…' }, applies: { kind: 'file', ext: ['pdf'] } },
  ],
  views: [],
};

function fakeApi(url = 'https://x/api/files/plugins/actions') {
  const pluginActions = vi.fn(async () => listing);
  const pluginActionRun = vi.fn(async () => ({ op: { id: 7, kind: 'plugin-action', status: 'queued' } }));
  const api = { endpoints: { pluginActions: url }, pluginActions, pluginActionRun } as unknown as FileApi;
  return { api, pluginActions, pluginActionRun };
}

const pdf = { type: 'file', path: 'docs://nda.pdf', basename: 'nda.pdf', extension: 'pdf' } as FileNode;

describe('usePluginActions', () => {
  beforeEach(() => __resetPluginActions());

  it('makes no request while disabled, and asks once enabled', async () => {
    const { api, pluginActions } = fakeApi();
    const on = ref(false);
    const store = usePluginActions(api, () => on.value);
    await nextTick();
    expect(pluginActions).not.toHaveBeenCalled();
    expect(store.actionsFor([pdf])).toEqual([]);

    on.value = true;
    await nextTick();
    await store.refresh();
    expect(pluginActions).toHaveBeenCalledTimes(1);
    expect(store.actionsFor([pdf]).map((a) => a.id)).toEqual(['sign']);
    expect(store.byKey('plugin:sign/sign')?.plugin).toBe('sign');
  });

  it('shares one answer between instances on the same endpoint', async () => {
    const { api, pluginActions } = fakeApi();
    const a = usePluginActions(api, () => true);
    const b = usePluginActions(api, () => true);
    await a.refresh();
    await b.refresh();
    expect(pluginActions).toHaveBeenCalledTimes(1);
    expect(b.actions.value).toHaveLength(1);
  });

  it('asks again after the cache is invalidated', async () => {
    const { api, pluginActions } = fakeApi();
    const store = usePluginActions(api, () => true);
    await store.refresh();
    invalidatePluginActions();
    const fresh = usePluginActions(api, () => true);
    await fresh.refresh();
    expect(pluginActions).toHaveBeenCalledTimes(2);
  });

  it('runs with the adapter-qualified paths of the targets', async () => {
    const { api, pluginActionRun } = fakeApi();
    const store = usePluginActions(api, () => true);
    await store.refresh();
    const action = store.byKey('plugin:sign/sign')!;
    const res = await store.run(action, [pdf], { quality: 85 });
    expect(pluginActionRun).toHaveBeenCalledWith('sign', 'sign', { paths: ['docs://nda.pdf'], params: { quality: 85 } });
    expect(res.op).toBeTruthy();
  });

  it('keeps a failed fetch quiet and empty', async () => {
    const { api, pluginActions } = fakeApi();
    pluginActions.mockRejectedValueOnce(new Error('boom'));
    const store = usePluginActions(api, () => true);
    await store.refresh();
    expect(store.actions.value).toEqual([]);
    expect(store.error.value).toBe('boom');
  });

  // The apps changed under an open explorer (lib/appsNews). ⚠ It used to keep
  // the list it was mounted with until the page was reloaded.
  describe('when the apps change while it is on screen', () => {
    const row = (id: string) => ({ ...listing.actions[0], id, key: `plugin:sign/${id}` });
    /** Mounted: a composable's own scope, as a component gives it. */
    function mounted(api: FileApi) {
      const scope = effectScope();
      const store = scope.run(() => usePluginActions(api, () => true))!;
      return { store, stop: () => scope.stop() };
    }
    const ids = (s: ReturnType<typeof usePluginActions>) => s.actions.value.map((a) => a.id);

    it('gets the new rows in place, asking once for everybody', async () => {
      const { api, pluginActions } = fakeApi();
      const a = mounted(api);
      const b = mounted(api);
      await a.store.refresh();
      pluginActions.mockResolvedValue({ actions: [row('sign'), row('verify')], views: [] } as never);
      invalidatePluginActions();
      expect(ids(a.store), 'the old rows stay until the new ones are in').toEqual(['sign']);
      await a.store.refresh();
      expect(ids(a.store)).toEqual(['sign', 'verify']);
      expect(ids(b.store)).toEqual(['sign', 'verify']);
      expect(pluginActions).toHaveBeenCalledTimes(2);
      a.stop();
      b.stop();
      invalidatePluginActions();
      expect(pluginActions, 'nobody is listening any more').toHaveBeenCalledTimes(2);
    });

    it('does not take an answer asked for before the change', async () => {
      const { api, pluginActions } = fakeApi();
      const slow: Array<(v: unknown) => void> = [];
      pluginActions.mockImplementation(() => new Promise((r) => slow.push(r)) as never);
      const a = mounted(api);
      invalidatePluginActions();
      expect(slow).toHaveLength(2);
      slow[1]({ actions: [row('new')], views: [] });
      await a.store.refresh();
      slow[0]({ actions: [row('old')], views: [] });
      await nextTick();
      expect(ids(a.store)).toEqual(['new']);
      a.stop();
    });

    it('keeps the list when the question fails, and asks again next time', async () => {
      const { api, pluginActions } = fakeApi();
      const a = mounted(api);
      await a.store.refresh();
      pluginActions.mockRejectedValueOnce(new Error('restarting'));
      invalidatePluginActions();
      await a.store.refresh();
      expect(ids(a.store)).toEqual(['sign']);
      await a.store.refresh();
      expect(pluginActions).toHaveBeenCalledTimes(3);
      a.stop();
    });
  });
});
