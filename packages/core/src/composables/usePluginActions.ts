/**
 * usePluginActions — the file-menu rows app plugins add, and how to run one.
 *
 * `GET /api/files/plugins/actions` is fetched once per endpoint URL and
 * shared by every explorer instance on the page (the admin explorer, a split
 * pane, an embedded web component all ask the same server), and re-asked
 * after five minutes — the contract's client cache — and as soon as the
 * server says the apps changed (lib/appsNews): whoever is on screen gets the
 * new rows in place, without a reload. Nothing is requested
 * until `enabled()` says so: with `capabilities.app_plugins.enabled` false the
 * explorer makes zero plugin calls.
 *
 * The composable holds no menu logic of its own: which rows a selection gets
 * is `lib/pluginMenu`, the rule is `lib/pluginApplies`, both pure.
 */
import { computed, getCurrentScope, onScopeDispose, ref, watch, type Ref } from 'vue';
import type { FileApi } from './useFileApi';
import type { FileNode } from '../types/FileNode';
import type { OpenRule, PluginActionRow, PluginActionsResponse, PluginRunResult, PluginViewRow } from '../types/Plugins';
import { pluginActionsFor, pluginActionKey } from '../lib/pluginMenu';
import { announceAppsNews, appsEra, onAppsNews } from '../lib/appsNews';

export const PLUGIN_ACTIONS_TTL_MS = 5 * 60 * 1000;

interface CacheEntry {
  at: number;
  /** The news (`appsEra`) the last question was asked after: an answer from
   *  before the latest news is old, whatever its age. */
  era: number;
  data: Ref<PluginActionsResponse>;
  inflight: Promise<PluginActionsResponse> | null;
}

/** One entry per actions URL, shared across every instance on the page. */
const cache = new Map<string, CacheEntry>();

/**
 * The apps changed under this page (a host that just installed one): every
 * list of them on it is asked for again. ⚠ The answer on screen stays until
 * the new one is in; an explorer that is open keeps the entry it was mounted
 * with, so dropping entries would leave it with the old list for good.
 */
export function invalidatePluginActions(): void {
  announceAppsNews();
}

/** Tests only: forget every answer. */
export function __resetPluginActions(): void {
  cache.clear();
}

function entryFor(url: string): CacheEntry {
  let e = cache.get(url);
  if (!e) {
    e = { at: 0, era: 0, data: ref<PluginActionsResponse>({ actions: [], views: [] }), inflight: null };
    cache.set(url, e);
  }
  return e;
}

export function usePluginActions(api: FileApi, enabled: () => boolean) {
  const url = api.endpoints.pluginActions ?? '';
  const entry = entryFor(url || '(none)');
  const loaded = ref(false);
  const error = ref<string | null>(null);

  const isEnabled = computed(() => enabled() && url !== '');

  const actions = computed<PluginActionRow[]>(() => (isEnabled.value ? entry.data.value.actions : []));
  const views = computed<PluginViewRow[]>(() => (isEnabled.value ? entry.data.value.views : []));
  /** 0.50 - the administrator's open rules, by kind (lib/appViewer applies them). */
  const openRules = computed<Record<string, OpenRule>>(() => (isEnabled.value ? (entry.data.value.open_rules ?? {}) : {}));

  /** Fetch (or reuse the shared answer) — a no-op while the feature is off. */
  async function refresh(force = false): Promise<PluginActionsResponse> {
    if (!isEnabled.value) return { actions: [], views: [] };
    const era = appsEra();
    // One question for everybody - unless the apps changed since it was asked.
    if (entry.inflight && entry.era === era) return entry.inflight;
    const fresh = entry.at > 0 && entry.era === era && Date.now() - entry.at < PLUGIN_ACTIONS_TTL_MS;
    if (fresh && !force) {
      loaded.value = true;
      return entry.data.value;
    }
    entry.era = era;
    const asked: Promise<PluginActionsResponse> = api
      .pluginActions()
      .then((res) => {
        if (entry.inflight !== asked) return entry.data.value;
        entry.data.value = { actions: res.actions ?? [], views: res.views ?? [], open_rules: res.open_rules ?? {} };
        entry.at = Date.now();
        error.value = null;
        return entry.data.value;
      })
      .catch((e: unknown) => {
        error.value = String((e as Error)?.message ?? e);
        // Unanswered: what is here is from before the news, so ask next time.
        if (entry.inflight === asked) entry.at = 0;
        return entry.data.value;
      })
      .finally(() => {
        if (entry.inflight === asked) entry.inflight = null;
        loaded.value = true;
      });
    entry.inflight = asked;
    return asked;
  }

  // The first time the feature turns on (capabilities answered), ask once.
  watch(
    isEnabled,
    (on) => {
      if (on) void refresh();
    },
    { immediate: true },
  );

  // The apps changed: the same list, in place.
  if (getCurrentScope()) onScopeDispose(onAppsNews(() => void refresh()));

  /** Action rows whose rule accepts this selection. */
  function actionsFor(selection: FileNode[]): PluginActionRow[] {
    return pluginActionsFor(actions.value, selection);
  }

  /** The action row behind a menu key, if any. */
  function byKey(key: string): PluginActionRow | undefined {
    return actions.value.find((a) => pluginActionKey(a) === key);
  }

  /**
   * Run an action on wire paths. `{op}` when the server queued a job, or
   * `{surface}` when the action opens a view first.
   */
  function run(
    action: PluginActionRow,
    targets: FileNode[],
    params?: Record<string, unknown>,
  ): Promise<PluginRunResult> {
    return api.pluginActionRun(action.plugin, action.id, {
      paths: targets.map((n) => n.path),
      params,
    });
  }

  return { enabled: isEnabled, actions, views, openRules, loaded, error, refresh, actionsFor, byKey, run };
}

export type PluginActionsStore = ReturnType<typeof usePluginActions>;
