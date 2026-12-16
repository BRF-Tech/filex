// #224 — the command palette's saved searches, as an explorer in each place
// sees them. Where the server keeps them for the caller
// (`capabilities.saved_searches`), the account's list; where it does not (an
// app token, an explorer confined to a folder), the browser's own list, as
// before 0.69 - and the server is never asked, and no failure is shown.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { mount, type VueWrapper } from '@vue/test-utils';
import { defineComponent, h, nextTick, ref } from 'vue';

import CommandPalette from '@brftech/filex-core/src/components/CommandPalette.vue';
import {
  BROWSER_SEARCHES_KEY,
  BROWSER_SEARCHES_OFFERED_KEY,
  provideSavedSearches,
  type SavedSearchOptions,
} from '@brftech/filex-core/src/composables/useSavedSearches';
import type { FileApi } from '@brftech/filex-core/src/composables/useFileApi';

const live: VueWrapper[] = [];
afterEach(() => {
  while (live.length) live.pop()!.unmount();
});
beforeEach(() => {
  localStorage.removeItem(BROWSER_SEARCHES_KEY);
  localStorage.removeItem(BROWSER_SEARCHES_OFFERED_KEY);
});

const refused = (status: number) => Object.assign(new Error(`HTTP ${status}`), { status });

function rig(opts: SavedSearchOptions, rows: Array<Record<string, unknown>> = []) {
  const jsonFetch = vi.fn(async (_url: string, req?: RequestInit) => {
    if (!req?.method) return { searches: rows };
    throw refused(409);
  });
  const api = { endpoints: { manager: '/api/files/manager' }, jsonFetch } as unknown as FileApi;
  const open = ref(false);
  const Host = defineComponent({
    setup() {
      provideSavedSearches(api, () => '', () => {}, opts);
      return () => h(CommandPalette, { open: open.value, locale: 'en', files: [], viewMode: 'list' });
    },
  });
  const w = mount(Host, { attachTo: document.body });
  live.push(w);
  const settle = async () => { for (let i = 0; i < 4; i++) { await nextTick(); await Promise.resolve(); } };
  return { w, open, jsonFetch, settle };
}

const savedLabels = (w: VueWrapper) => w.findAll('.fe-cmdp__item--saved .fe-cmdp__label').map((x) => x.text());

describe('palette: saved searches where the server keeps none for this caller', () => {
  it('shows the browser’s own list, asks the server nothing and shows no failure', async () => {
    localStorage.setItem(BROWSER_SEARCHES_KEY, JSON.stringify(['budget', 'invoice']));
    const r = rig({ available: () => false });
    r.open.value = true;
    await r.settle();
    expect(savedLabels(r.w)).toEqual(['budget', 'invoice']);
    expect(r.w.find('[data-testid="saved-failed"]').exists()).toBe(false);
    expect(r.w.find('[role="alert"]').exists()).toBe(false);
    expect(r.w.find('[data-testid="saved-import"]').exists()).toBe(false);
    window.dispatchEvent(new Event('focus'));
    await r.settle();
    expect(r.jsonFetch).not.toHaveBeenCalled();
  });

  it('saves a query into the browser’s list', async () => {
    const r = rig({ available: () => false });
    r.open.value = true;
    await r.settle();
    await r.w.find('.fe-cmdp__input').setValue('forecast');
    await r.settle();
    const save = r.w.findAll('.fe-cmdp__item--saved').find((x) => x.text().includes('forecast'));
    expect(save, 'the "save this query" row').toBeTruthy();
    await save!.trigger('click');
    expect(JSON.parse(localStorage.getItem(BROWSER_SEARCHES_KEY)!)).toEqual(['forecast']);
    expect(r.jsonFetch).not.toHaveBeenCalled();
  });

  it('shows nothing, and asks nothing, before capabilities answers', async () => {
    localStorage.setItem(BROWSER_SEARCHES_KEY, JSON.stringify(['budget']));
    const r = rig({ available: () => null });
    r.open.value = true;
    await r.settle();
    expect(savedLabels(r.w)).toEqual([]);
    expect(r.jsonFetch).not.toHaveBeenCalled();
  });
});

describe('palette: the account’s saved searches', () => {
  it('offers the browser’s list once, naming the account, and can be declined', async () => {
    localStorage.setItem(BROWSER_SEARCHES_KEY, JSON.stringify(['budget']));
    const r = rig({ available: () => true, account: () => 'ada@example.com' });
    r.open.value = true;
    await r.settle();
    const offer = r.w.find('[data-testid="saved-import"]');
    expect(offer.text()).toBe('Import the searches saved in this browser into ada@example.com');
    await r.w.find('[data-testid="saved-import-decline"]').trigger('click');
    await r.settle();
    expect(r.w.find('[data-testid="saved-import"]').exists()).toBe(false);
    expect(localStorage.getItem(BROWSER_SEARCHES_OFFERED_KEY)).not.toBeNull();
  });

  it('says the limit in words of its own, not "could not sync"', async () => {
    const r = rig({ available: () => true });
    r.open.value = true;
    await r.settle();
    await r.w.find('.fe-cmdp__input').setValue('one more');
    await r.settle();
    const save = r.w.findAll('.fe-cmdp__item--saved').find((x) => x.text().includes('one more'));
    await save!.trigger('click');
    await r.settle();
    const said = r.w.get('[data-testid="saved-failed"]').text();
    expect(said).toContain('as many saved searches as it may');
    expect(said).not.toContain('Could not sync');
  });
});
