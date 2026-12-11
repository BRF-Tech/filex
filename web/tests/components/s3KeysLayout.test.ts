/**
 * The S3 keys panel's layout, where 0.67.0 left two faults (tasks #463, #444).
 *
 * 1. A key's scope beside its "rooted" pill (task #463). The words and the
 *    pill shrank at one rate, so a scope longer than its column cut the pill
 *    too: "roo..." beside "Media/apps/ra...". The v0.67.0 tag's screenshot run
 *    on GitHub (48325583881) set the page in the runner's own sans-serif,
 *    wider than the build host's Liberation Sans, and found the shipped
 *    example ("ratings -> Media/apps/rating") cut in both. Any scope longer
 *    than the column does it in any typeface. Now the words give way first
 *    and end in "...", their title names the whole scope, and the pill keeps
 *    its word: the order of the explorer's Name cell and its lock chip.
 *
 * 2. The API keys short form (TokensPanel, a label and its button) borrows
 *    `.fe-s3keys__form` (task #444). 0.67 (task #430) gave that rule the S3
 *    form's sixth column, and the API keys row in Connections lost a quarter
 *    of its width (label ~640 -> ~490 px, button ~460 -> ~350 px at 1440).
 *    The S3 form's six tracks are its own modifier now, and the base rule is
 *    the five the short form was drawn with through 0.66.
 *
 * RED PROOF (origin/main at v0.67.0): no rule lets the scope's words give
 * way first; the S3 form has no modifier and the base rule holds six tracks.
 * What the painted result looks like is measured in a browser:
 * e2e/shots/s3keys.mjs (the pill whole in any typeface),
 * e2e/tests/25-connections.spec.ts (a long scope, cut with its title, beside
 * a whole pill) and e2e/shots/sidenav.mjs (connect-1440.png).
 */
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import { readFileSync } from 'node:fs';
import path from 'node:path';

import S3KeysPanel from '@brftech/filex-core/src/components/S3KeysPanel.vue';
import TokensPanel from '@brftech/filex-core/src/components/TokensPanel.vue';

const PANEL_FILE = path.resolve(__dirname, '../../../packages/core/src/components/S3KeysPanel.vue');
const BASE_CSS = path.resolve(__dirname, '../../../packages/core/src/styles/base.css');
const CONFIG = { apiBase: '', locale: 'en', endpoint: '/api/files/manager' } as never;

const KEYS = [
  {
    id: 1,
    label: 'Ratings app',
    access_key_id: 'AKIAVIRTUAL1',
    bucket: 'Media',
    prefix: 'apps/rating',
    chroot: true,
    virtual_bucket: 'ratings',
    last_used_at: null,
  },
];

/** The panel's own stylesheet (its `<style>` block), comments dropped. */
function panelCss(): string {
  const src = readFileSync(PANEL_FILE, 'utf8');
  const m = src.match(/<style>([\s\S]*?)<\/style>/);
  if (!m) throw new Error('S3KeysPanel.vue has no <style> block');
  return m[1];
}

/** The declarations of every top-level rule written exactly as `selector`. */
function ruleBody(css: string, selector: string): string {
  const bare = css.replace(/\/\*[\s\S]*?\*\//g, '');
  const esc = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const re = new RegExp(`(?:^|\\})\\s*${esc}\\s*\\{([^}]*)\\}`, 'gm');
  return Array.from(bare.matchAll(re), (m) => m[1]).join('\n');
}

function tracks(body: string): string[] {
  const m = body.match(/grid-template-columns:\s*([^;]+);/);
  return m ? m[1].trim().split(/\s+/) : [];
}

function stubFetch(body: unknown) {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => ({
      ok: true,
      status: 200,
      headers: { get: () => 'application/json' },
      json: async () => body,
      text: async () => JSON.stringify(body),
    })),
  );
}

let w: VueWrapper | null = null;
afterEach(() => {
  w?.unmount();
  w = null;
  vi.unstubAllGlobals();
});

async function mountKeys() {
  stubFetch({ keys: KEYS, endpoint: 'https://s3.example', enabled: true, path_style: false });
  w = mount(S3KeysPanel, { props: { config: CONFIG, storages: ['Media'] }, attachTo: document.body });
  await flushPromises();
  await flushPromises();
  return w;
}

describe('a scope beside its rooted pill (task #463)', () => {
  it('draws the words in a cell-text box of their own, before the pill, titled with the whole scope', async () => {
    const p = await mountKeys();
    const scope = p.get('.fe-s3keys__scope');
    const kids = Array.from(scope.element.children);
    expect(kids.map((k) => k.className)).toEqual(['fe-list__cell-text', expect.stringContaining('tbl-pill')]);
    expect(kids[0].getAttribute('title')).toBe('ratings → Media/apps/rating');
    expect(kids[1].textContent).toBe('rooted');
  });

  it('lets the words give way first, by the factor the explorer gives a name beside its chip', () => {
    const words = ruleBody(panelCss(), '.fe-s3keys__scope > .fe-list__cell-text');
    expect(words, 'no rule lets the scope give way before its pill: both shrink at one rate').not.toBe('');
    const factor = Number(words.match(/flex-shrink:\s*(\d+)/)?.[1] ?? 0);
    const explorer = Number(
      ruleBody(readFileSync(BASE_CSS, 'utf8'), ':where(.fe-list__cell) .fe-list__name-wrap').match(/flex-shrink:\s*(\d+)/)?.[1] ?? 0,
    );
    expect(explorer).toBeGreaterThan(1);
    expect(factor).toBe(explorer);
  });
});

describe('the API keys short form keeps its own width (task #444)', () => {
  it('the S3 form carries its six tracks in a modifier of its own', async () => {
    const p = await mountKeys();
    const form = p.get('[data-testid="s3-key-label"]').element.parentElement!;
    expect(Array.from(form.classList)).toEqual(['fe-s3keys__form', 'fe-s3keys__form--s3']);
    expect(tracks(ruleBody(panelCss(), '.fe-s3keys__form--s3'))).toEqual(['1.4fr', '1fr', '1fr', '1fr', 'auto', 'auto']);
  });

  it('the short form borrows only the base rule, which holds the tracks it was drawn with through 0.66', async () => {
    stubFetch({ tokens: [] });
    w = mount(TokensPanel, { props: { config: CONFIG }, attachTo: document.body });
    await flushPromises();
    await flushPromises();
    const form = w.get('[data-testid="token-label"]').element.parentElement!;
    expect(Array.from(form.classList)).toEqual(['fe-s3keys__form']);
    const base = ruleBody(panelCss(), '.fe-s3keys__form');
    expect(base).toMatch(/display:\s*grid/);
    expect(tracks(base)).toEqual(['1.4fr', '1fr', '1fr', 'auto', 'auto']);
  });

  it('a narrow window stacks both forms in one column', () => {
    const css = panelCss().replace(/\/\*[\s\S]*?\*\//g, '');
    const narrow = css.match(/@media \(max-width: 640px\) \{([\s\S]*?\})\s*\}/)?.[1] ?? '';
    expect(narrow).toMatch(/\.fe-s3keys__form,\s*\.fe-s3keys__form--s3\s*\{\s*grid-template-columns:\s*1fr;/);
  });
});
