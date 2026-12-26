// Suggested tags (docs/AI-SEARCH.md): the button is there only where the
// server offers it, asking is a person's click, and a suggestion becomes a tag
// by another click - never by itself.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';

import TagPicker from '@brftech/filex-core/src/components/TagPicker.vue';
import { takeAiSearch } from '@brftech/filex-core/src/lib/aiSearch';

type Body = Record<string, unknown>;
const asked: Body[] = [];
const saved: Body[] = [];
let suggest: () => Promise<{ status: number; body: Body }>;

function json(status: number, body: Body): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
}

const two = {
  suggestions: [
    { name: 'Invoice', kind: 'team', source: 'similar', exists: true },
    { name: 'March', kind: 'personal', source: 'model', exists: false },
  ],
};

beforeEach(() => {
  asked.length = 0;
  saved.length = 0;
  suggest = async () => ({ status: 200, body: two });
  takeAiSearch({ ai_search: { tags: true } });
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const body = init?.body ? (JSON.parse(String(init.body)) as Body) : {};
      if (String(url).endsWith('/tags/suggest')) {
        asked.push(body);
        const a = await suggest();
        return json(a.status, a.body);
      }
      if (init?.method === 'POST') {
        saved.push(body);
        return json(200, { ok: true, items: body.items });
      }
      return json(200, { tags: ['Old'], items: [{ name: 'Old', kind: 'personal' }], can_edit_team: true });
    }),
  );
});

let w: VueWrapper;
afterEach(() => {
  w.unmount();
  takeAiSearch(null);
  vi.unstubAllGlobals();
});

async function picker() {
  w = mount(TagPicker, {
    props: { nodeId: 7, locale: 'en', apiBase: '', authHeaders: () => ({}) },
    attachTo: document.body,
  });
  await flushPromises();
  return w;
}

const button = () => w.find('[data-testid="tag-suggest"]');
const chip = (name: string) => w.find(`[data-testid="tag-suggestion-${name}"]`);

describe('TagPicker - suggested tags', () => {
  it('has no button where the server does not offer it', async () => {
    takeAiSearch({ ai_search: { meaning: true, tags: false } });
    await picker();
    expect(button().exists()).toBe(false);
  });

  it('asks nobody until the button is pressed, and says before that what is sent', async () => {
    await picker();
    expect(asked).toEqual([]);
    expect(button().attributes('title')).toContain('AI provider');
    await button().trigger('click');
    await flushPromises();
    expect(asked).toEqual([{ node_id: 7 }]);
  });

  it('writes nothing until one is picked, and then only that one', async () => {
    await picker();
    await button().trigger('click');
    await flushPromises();
    expect(chip('Invoice').attributes('data-tag-kind')).toBe('team');
    expect(chip('March').exists()).toBe(true);
    expect(saved).toEqual([]);

    await chip('March').trigger('click');
    await flushPromises();
    expect(saved).toHaveLength(1);
    const items = saved[0].items as { name: string; kind: string }[];
    expect(items.map((i) => `${i.kind}:${i.name}`).sort()).toEqual(['personal:March', 'personal:Old']);
    expect(chip('March').exists()).toBe(false);
    expect(chip('Invoice').exists()).toBe(true);

    await w.find('[data-testid="tag-suggest-dismiss"]').trigger('click');
    expect(w.find('[data-testid="tag-suggestions"]').exists()).toBe(false);
    expect(saved).toHaveLength(1);
  });

  it('says so when there is nothing to suggest, and why when it failed', async () => {
    suggest = async () => ({ status: 200, body: { suggestions: [{ name: 'Old', kind: 'personal' }] } });
    await picker();
    await button().trigger('click');
    await flushPromises();
    expect(w.find('[data-testid="tag-suggest-note"]').text()).toBe('No new tag to suggest for this file.');

    suggest = async () => ({ status: 409, body: { error: { code: 'aisearch_encrypted', message: 'This file is encrypted.' } } });
    await button().trigger('click');
    await flushPromises();
    expect(w.find('[data-testid="tag-suggest-note"]').text()).not.toBe('');
    expect(w.find('[data-testid="tag-suggestions"]').exists()).toBe(false);
    expect(button().attributes('disabled')).toBeUndefined();
  });

  it('an answer about the file before is not shown on this one', async () => {
    let release: () => void = () => {};
    suggest = () => new Promise((r) => (release = () => r({ status: 200, body: two })));
    await picker();
    await button().trigger('click');
    await w.setProps({ nodeId: 8 });
    release();
    await flushPromises();
    expect(w.find('[data-testid="tag-suggestions"]').exists()).toBe(false);
    expect(button().attributes('disabled')).toBeUndefined();
  });
});
