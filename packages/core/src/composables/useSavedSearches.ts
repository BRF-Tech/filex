import { computed, inject, onMounted, onUnmounted, provide, ref, watch, type InjectionKey } from 'vue';
import type { FileApi } from './useFileApi';
import { EMPTY_FILTERS, type DriveFilters } from '../lib/fileFilters';
import type { AdvScope } from '../lib/advSearch';

export interface SavedSearch {
  id: string;
  name: string;
  query: string;
  scope: AdvScope;
  target: string;
  filters: DriveFilters;
}

/** The browser's own list of saved queries: what every explorer kept before
 *  the account kept them (#224), and what an explorer whose server keeps no
 *  list for its caller still keeps (the palette's `bul:s3`). */
export const BROWSER_SEARCHES_KEY = 'filex.saved-searches';
/**
 * Written once the browser's list has been offered to an account, taken or
 * declined. The list names no account and no server, so it is offered ONCE
 * per browser: without the mark every account signed in here would be asked
 * again to take somebody else's queries. The list itself stays, for the
 * explorers that keep using it (a confined embed on the same browser).
 */
export const BROWSER_SEARCHES_OFFERED_KEY = 'filex.saved-searches.offered';
/** How many queries the browser's list keeps (the palette's own cap). */
const BROWSER_SEARCHES_MAX = 10;

export function browserSearches(): string[] {
  try {
    const stored: unknown = JSON.parse(localStorage.getItem(BROWSER_SEARCHES_KEY) ?? '[]');
    if (!Array.isArray(stored)) return [];
    return [...new Set(stored.filter((q): q is string => typeof q === 'string' && !!q.trim()).map(q => q.trim()))].slice(0, BROWSER_SEARCHES_MAX);
  } catch { return []; }
}

function offeredAlready(): boolean {
  try { return localStorage.getItem(BROWSER_SEARCHES_OFFERED_KEY) !== null; } catch { return true; }
}

function markOffered(account: string, imported: boolean) {
  try {
    localStorage.setItem(BROWSER_SEARCHES_OFFERED_KEY, JSON.stringify({ account, imported, at: new Date().toISOString() }));
  } catch { /* private mode: the offer comes back next time, nothing is lost */ }
}

/**
 * Where this explorer's saved searches live.
 *   `account` - the server keeps them for this caller (`capabilities.saved_searches`):
 *               the same list on every device.
 *   `browser` - it does not (an app token, a caller confined to a folder, an
 *               older server): the palette keeps the browser's own list, as
 *               it did before 0.69, and the server is never asked.
 *   `unknown` - capabilities has not answered yet: nothing is asked or shown.
 * The rule is the server's capability, never which host embeds the explorer.
 */
export type SavedSearchHome = 'account' | 'browser' | 'unknown';

/** Why the last change did not happen: the list could not be read or written
 *  (`sync`), the account holds as many as the server allows (`limit`, 409),
 *  or the server refused this one (`invalid`, 400). '' = nothing failed. */
export type SavedSearchFailure = '' | 'sync' | 'limit' | 'invalid';

/** The catalogue key that says a failure, for every surface that shows one. */
export function savedSearchFailureKey(why: SavedSearchFailure): string {
  if (why === 'limit') return 'palette.saved.limit';
  if (why === 'invalid') return 'palette.saved.invalid';
  return 'palette.saved.failed';
}

export interface SavedSearchOptions {
  /** May a search be saved from where the person is (not inside an encrypted folder). */
  maySave?: () => boolean;
  /** `capabilities.saved_searches`: true, false, or null while unanswered. */
  available?: () => boolean | null;
  /** The account in words (an email address), for the import offer; '' when not known. */
  account?: () => string;
}

/** Scoped to one explorer, never a module-level list shared by multiple accounts. */
export function savedSearchClient(
  api: Pick<FileApi, 'jsonFetch' | 'endpoints'>,
  target: () => string,
  select: (row: SavedSearch) => void,
  opts: SavedSearchOptions = {},
) {
  const maySave = opts.maySave ?? (() => true);
  const available = opts.available ?? (() => true);
  const account = opts.account ?? (() => '');
  const base = api.endpoints.manager.replace(/\/manager(\?.*)?$/, '/saved-searches');
  const home = computed<SavedSearchHome>(() => {
    const said = available();
    return said === true ? 'account' : said === false ? 'browser' : 'unknown';
  });
  const rows = ref<SavedSearch[]>([]);
  const activeId = ref('');
  const legacy = ref(offeredAlready() ? [] : browserSearches());
  const busy = ref(false);
  const failed = ref<SavedSearchFailure>('');
  const ready = ref(false);
  let revision = 0;
  let initialLoad: Promise<void> | undefined;
  function refresh(): Promise<void> {
    if (home.value !== 'account') return Promise.resolve();
    if (ready.value) return fetchRows();
    return initialLoad ??= fetchRows().finally(() => { initialLoad = undefined; });
  }
  async function fetchRows() {
    if (busy.value || base === api.endpoints.manager) return;
    const seq = ++revision;
    try {
      const data = await api.jsonFetch<{ searches: SavedSearch[] }>(base, { cache: 'no-store' });
      if (seq !== revision) return;
      rows.value = data.searches.map(normalized);
      ready.value = true;
      failed.value = '';
    } catch { if (seq === revision) failed.value = 'sync'; }
  }
  function normalized(row: SavedSearch): SavedSearch {
    return { ...row, filters: { ...EMPTY_FILTERS, ...row.filters } };
  }
  function failureOf(err: unknown): SavedSearchFailure {
    const status = (err as { status?: number } | null)?.status;
    if (status === 409) return 'limit';
    if (status === 400) return 'invalid';
    return 'sync';
  }
  async function change(work: () => Promise<void>) {
    if (busy.value || !ready.value || home.value !== 'account') return false;
    ++revision;
    busy.value = true;
    failed.value = '';
    try { await work(); return true; }
    catch (err) { failed.value = failureOf(err); return false; }
    finally { busy.value = false; }
  }
  async function write(input: Omit<SavedSearch, 'id'>) {
    const row = await api.jsonFetch<SavedSearch>(base, {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(input),
    });
    rows.value = [normalized(row), ...rows.value.filter(s => s.id !== row.id)];
  }
  function plain(query: string): Omit<SavedSearch, 'id'> {
    return { name: Array.from(query).slice(0, 255).join(''), query, scope: 'all', target: '', filters: { ...EMPTY_FILTERS } };
  }
  // The browser's list has neither an account nor a server: never sent
  // without the person's consent, and offered once per browser.
  function importLegacy() {
    return change(async () => {
      for (const q of [...legacy.value].reverse()) {
        if (!rows.value.some(s => s.query === q && s.scope === 'all' && !s.target && s.name === plain(q).name)) await write(plain(q));
      }
      markOffered(account(), true);
      legacy.value = [];
    });
  }
  function declineLegacy() {
    markOffered(account(), false);
    legacy.value = [];
  }
  return {
    home, rows, ready, busy, failed, legacy, activeId, account, refresh, importLegacy, declineLegacy, maySave,
    open(row: SavedSearch) { activeId.value = row.id; select(row); },
    saveQuery: (q: string) => maySave() && change(() => write(plain(q))),
    save: (name: string, query: string, scope: AdvScope, filters: DriveFilters) => maySave() && change(() => write({ name, query, scope, filters, target: target() })),
    remove: (id: string) => change(async () => {
      await api.jsonFetch(`${base}/${encodeURIComponent(id)}`, { method: 'DELETE' });
      rows.value = rows.value.filter(r => r.id !== id);
    }),
  };
}

export type SavedSearchClient = ReturnType<typeof savedSearchClient>;

const key: InjectionKey<SavedSearchClient> = Symbol('savedSearches');
export function provideSavedSearches(
  api: FileApi,
  target: () => string,
  select: (row: SavedSearch) => void,
  opts: SavedSearchOptions = {},
) {
  const client = savedSearchClient(api, target, select, opts);
  provide(key, client);
  // ⚠ A window coming back into focus re-reads the list only while the last
  // read worked: a caller the server refuses, or a server that is down, is
  // not asked again on every focus. Opening the palette asks again. Nor while
  // a refusal is on screen: the re-read would wipe the words before they
  // were read.
  const onFocus = () => {
    if (client.home.value === 'account' && client.ready.value && !client.failed.value) void client.refresh();
  };
  onMounted(() => {
    // Capabilities may answer after the mount: the first read waits for it.
    watch(client.home, (now) => { if (now === 'account') void client.refresh(); }, { immediate: true });
    window.addEventListener('focus', onFocus);
  });
  onUnmounted(() => window.removeEventListener('focus', onFocus));
  return client;
}
export function useSavedSearches() { return inject(key, null); }

/** A saved search's name by id, for the surfaces that name a path segment
 *  (lib/listing `virtualSegmentLabel`: crumbs, tabs, the details panel). */
export function savedSearchNamer(client: SavedSearchClient | null) {
  return (id: string): string | undefined => client?.rows.value.find((row) => row.id === id)?.name;
}
