import { mount } from '@vue/test-utils';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { defineComponent, h, nextTick, ref } from 'vue';
import {
  BROWSER_SEARCHES_KEY,
  BROWSER_SEARCHES_OFFERED_KEY,
  provideSavedSearches,
  savedSearchClient,
  savedSearchFailureKey,
  savedSearchNamer,
  type SavedSearch,
  type SavedSearchOptions,
} from '@brftech/filex-core/src/composables/useSavedSearches';
import type { FileApi } from '@brftech/filex-core/src/composables/useFileApi';
import { EMPTY_FILTERS } from '@brftech/filex-core/src/lib/fileFilters';
import { virtualSegmentLabel } from '@brftech/filex-core/src/lib/listing';

/** What `jsonFetch` throws for an answer that is not 2xx (lib/errorWords). */
const refused = (status: number) => Object.assign(new Error(`HTTP ${status}`), { status });

function fixture() {
  let rows: SavedSearch[] = [];
  const jsonFetch = vi.fn(async (url: string, req: RequestInit) => {
    if (!req.method) return { searches: rows };
    const id = req.method === 'POST' ? String(rows.length + 1) : url.split('/').pop();
    rows = rows.filter(row => row.id !== id);
    if (req.method === 'DELETE') return;
    const row = { ...JSON.parse(String(req.body)), id };
    rows.unshift(row);
    return row;
  });
  const select = vi.fn();
  const api = { endpoints: { manager: '/prefix/api/files/manager' }, jsonFetch } as unknown as FileApi;
  const connect = (opts: SavedSearchOptions = {}) => savedSearchClient(api, () => 'docs://', select, opts);
  return { api, connect, select, jsonFetch };
}

describe('personal smart folders', () => {
  beforeEach(() => {
    localStorage.removeItem(BROWSER_SEARCHES_KEY);
    localStorage.removeItem(BROWSER_SEARCHES_OFFERED_KEY);
  });

  it('honors the current folder policy for both palette and advanced searches', async () => {
    const { connect, jsonFetch } = fixture();
    let allowed = false;
    const client = connect({ maySave: () => allowed });
    await client.refresh();
    await client.saveQuery('local name');
    await client.save('private', 'local name', 'name', EMPTY_FILTERS);
    expect(jsonFetch).toHaveBeenCalledTimes(1);
    allowed = true;
    await client.saveQuery('public name');
    expect(jsonFetch).toHaveBeenCalledTimes(2);
  });

  it('round-trips scope, target and filters across clients and opens afresh each time', async () => {
    const { connect, select, jsonFetch } = fixture();
    const a = connect(); const b = connect();
    await a.refresh();
    await a.save('Documents', 'budget tag:blue', 'content', { ...EMPTY_FILTERS, type: 'document' });
    expect(jsonFetch.mock.calls[1][0]).toEqual('/prefix/api/files/saved-searches');
    await b.refresh();
    const row = b.rows.value[0];
    expect(row).toMatchObject({ name: 'Documents', target: 'docs://', scope: 'content', filters: { type: 'document' } });
    b.open(row); b.open(row);
    expect(select).toHaveBeenCalledTimes(2);
    await a.remove(row.id); await b.refresh();
    expect(b.rows.value).toEqual([]);
  });

  it('offers no rename it has no screen for', () => {
    const { connect } = fixture();
    expect('rename' in connect()).toBe(false);
  });

  it('shares the initial load when a restored folder and mount both request searches', async () => {
    const { connect, jsonFetch } = fixture();
    const client = connect();
    await Promise.all([client.refresh(), client.refresh()]);
    expect(client.ready.value).toBe(true);
    expect(jsonFetch).toHaveBeenCalledTimes(1);
    await client.refresh();
    expect(jsonFetch).toHaveBeenCalledTimes(2);
  });

  // #224 a — a confined embed or an app token: the server keeps no list for
  // the caller (capabilities.saved_searches false) and answers 403. The
  // explorer used to ask anyway, show a permanent alert and lose the
  // browser's own list.
  it('never asks a server that keeps no list for this caller, and shows no failure', async () => {
    const { connect, jsonFetch } = fixture();
    const client = connect({ available: () => false });
    expect(client.home.value).toBe('browser');
    await client.refresh();
    await client.saveQuery('budget');
    await client.save('Budget', 'budget', 'all', EMPTY_FILTERS);
    await client.remove('1');
    expect(await client.importLegacy()).toBe(false);
    expect(jsonFetch).not.toHaveBeenCalled();
    expect(client.failed.value).toBe('');
    expect(client.ready.value).toBe(false);
  });

  it('waits for capabilities before the first read, and reads once it says yes', async () => {
    const { connect, jsonFetch } = fixture();
    const said = ref<boolean | null>(null);
    const client = connect({ available: () => said.value });
    expect(client.home.value).toBe('unknown');
    await client.refresh();
    expect(jsonFetch).not.toHaveBeenCalled();
    said.value = true;
    expect(client.home.value).toBe('account');
    await client.refresh();
    expect(jsonFetch).toHaveBeenCalledTimes(1);
  });

  // #224 b — the limit (409) and a refused search (400) each say their own
  // sentence; only a failure to reach the list says "could not sync".
  it('tells the limit and a refused search apart from a sync failure', async () => {
    const { connect, jsonFetch } = fixture();
    const client = connect();
    await client.refresh();
    jsonFetch.mockRejectedValueOnce(refused(409));
    expect(await client.saveQuery('one too many')).toBe(false);
    expect(client.failed.value).toBe('limit');
    jsonFetch.mockRejectedValueOnce(refused(400));
    expect(await client.saveQuery('bad')).toBe(false);
    expect(client.failed.value).toBe('invalid');
    jsonFetch.mockRejectedValueOnce(new Error('offline'));
    expect(await client.saveQuery('later')).toBe(false);
    expect(client.failed.value).toBe('sync');
    expect(savedSearchFailureKey('limit')).toBe('palette.saved.limit');
    expect(savedSearchFailureKey('invalid')).toBe('palette.saved.invalid');
    expect(savedSearchFailureKey('sync')).toBe('palette.saved.failed');
  });

  // #224 f — the browser's list names no account: it is offered once, to the
  // account named in the offer, and then never again to anybody on this browser.
  it('imports the browser list only on consent, retries partial writes, and offers it once', async () => {
    localStorage.setItem(BROWSER_SEARCHES_KEY, JSON.stringify(['first', 'second', 'first']));
    const { connect, jsonFetch } = fixture();
    const a = connect({ account: () => 'ada@example.com' }); await a.refresh();
    expect(jsonFetch).toHaveBeenCalledTimes(1);
    expect(a.legacy.value).toEqual(['first', 'second']);
    expect(a.account()).toBe('ada@example.com');
    const write = jsonFetch.getMockImplementation()!;
    jsonFetch.mockImplementationOnce(write).mockRejectedValueOnce(new Error('offline'));
    expect(await a.importLegacy()).toBe(false);
    expect(localStorage.getItem(BROWSER_SEARCHES_OFFERED_KEY)).toBeNull();
    expect(await a.importLegacy()).toBe(true);
    expect(a.rows.value.map(s => s.query)).toEqual(['first', 'second']);
    expect(a.legacy.value).toEqual([]);
    expect(JSON.parse(localStorage.getItem(BROWSER_SEARCHES_OFFERED_KEY)!)).toMatchObject({ account: 'ada@example.com', imported: true });
    // The list stays for an explorer that keeps using it (a confined embed).
    expect(localStorage.getItem(BROWSER_SEARCHES_KEY)).not.toBeNull();
    // Another account on this browser is not offered somebody else's queries.
    const b = connect({ account: () => 'bob@example.com' });
    expect(b.legacy.value).toEqual([]);
  });

  it('a declined offer is not made again', () => {
    localStorage.setItem(BROWSER_SEARCHES_KEY, JSON.stringify(['first']));
    const { connect, jsonFetch } = fixture();
    const a = connect({ account: () => 'ada@example.com' });
    expect(a.legacy.value).toEqual(['first']);
    a.declineLegacy();
    expect(a.legacy.value).toEqual([]);
    expect(JSON.parse(localStorage.getItem(BROWSER_SEARCHES_OFFERED_KEY)!)).toMatchObject({ account: 'ada@example.com', imported: false });
    expect(connect().legacy.value).toEqual([]);
    expect(jsonFetch).not.toHaveBeenCalled();
  });

  // #224 e — a saved search's crumb and tab say its own name.
  it('names a saved search by its own name, and the group when it is not known', () => {
    const { connect } = fixture();
    const client = connect();
    const id = '0b5c2a4e-6f1d-4c8a-9e3b-2d7f1a6c9e40';
    const gone = '9f8e7d6c-5b4a-4321-8fed-cba987654321';
    client.rows.value = [{ id, name: 'Q3 invoices', query: 'invoice', scope: 'all', target: '', filters: { ...EMPTY_FILTERS } }];
    const t = (key: string) => (key === 'palette.saved' ? 'Saved searches' : key);
    const named = savedSearchNamer(client);
    expect(virtualSegmentLabel(`.search~${id}`, t, named)).toBe('Q3 invoices');
    expect(virtualSegmentLabel(`.search~${gone}`, t, named)).toBe('Saved searches');
    expect(virtualSegmentLabel(`.search~${id}`, t)).toBe('Saved searches');
  });
});

describe('provideSavedSearches: when the list is read again', () => {
  beforeEach(() => {
    localStorage.removeItem(BROWSER_SEARCHES_KEY);
    localStorage.removeItem(BROWSER_SEARCHES_OFFERED_KEY);
  });

  function host(api: FileApi, opts: SavedSearchOptions) {
    return mount(defineComponent({
      setup() {
        provideSavedSearches(api, () => '', () => {}, opts);
        return () => h('div');
      },
    }), { attachTo: document.body });
  }
  const settle = async () => { for (let i = 0; i < 4; i++) { await nextTick(); await Promise.resolve(); } };

  it('re-reads on window focus after a read that worked', async () => {
    const { api, jsonFetch } = fixture();
    const w = host(api, { available: () => true });
    await settle();
    expect(jsonFetch).toHaveBeenCalledTimes(1);
    window.dispatchEvent(new Event('focus'));
    await settle();
    expect(jsonFetch).toHaveBeenCalledTimes(2);
    w.unmount();
  });

  it('does not ask again on every focus after the read was refused', async () => {
    const { api, jsonFetch } = fixture();
    jsonFetch.mockRejectedValueOnce(refused(403));
    const w = host(api, { available: () => true });
    await settle();
    expect(jsonFetch).toHaveBeenCalledTimes(1);
    window.dispatchEvent(new Event('focus'));
    window.dispatchEvent(new Event('focus'));
    await settle();
    expect(jsonFetch).toHaveBeenCalledTimes(1);
    w.unmount();
  });

  it('never asks, on mount or focus, where the server keeps no list', async () => {
    const { api, jsonFetch } = fixture();
    const w = host(api, { available: () => false });
    await settle();
    window.dispatchEvent(new Event('focus'));
    await settle();
    expect(jsonFetch).not.toHaveBeenCalled();
    w.unmount();
  });
});
