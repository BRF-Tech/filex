// Folder appearance (GitHub #157, task #424; docs/thumbnails.md → "Folder
// appearance").
//
// What is pinned here:
//   1. lib/folderLook takes from the listing only what it can trust: a
//      `#rrggbb` colour and a picture path of filex's own; anything else is
//      drawn as the default folder.
//   2. The tile markup is classes only (no style attribute, no URL, no
//      picture): the colour and the emblem reach the tile as custom
//      properties on its host, set from script.
//   3. Every view draws the same folder the same way: the grid, the list, the
//      gallery (classic icons and folder previews), the folder peek; the
//      emblem is the picture as a MASK, only once it is loaded.
//   4. The icons are fetched once per picture, through the API's auth, and
//      an answer that is not an SVG is not drawn.
//   5. A `color` / `emblem` form field is swatches (never a <select>), with
//      a HEX box for the colour.
//   6. The emblem stands in front of the files rising from the folder, in
//      every shape (0.66.0's first gallery drew it behind the fanned prints:
//      the colour showed, the emblem did not).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { nextTick, shallowReactive } from 'vue';
import { readFileSync, readdirSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import GridView from '@brftech/filex-core/src/components/GridView.vue';
import ListView from '@brftech/filex-core/src/components/ListView.vue';
import GalleryView from '@brftech/filex-core/src/components/GalleryView.vue';
import FolderMosaic from '@brftech/filex-core/src/components/FolderMosaic.vue';
import StorageFields from '@brftech/filex-core/src/components/StorageFields.vue';
import DestinationPickerModal from '@brftech/filex-core/src/modals/DestinationPickerModal.vue';
import { useLookIcons } from '@brftech/filex-core/src/composables/useLookIcons';
import {
  FOLDER_LOOK_ICONS,
  deeper,
  inkOn,
  lookColor,
  lookIconUrl,
  lookVars,
} from '@brftech/filex-core/src/lib/folderLook';
import { encryptedFolderTile, fileIconTile } from '@brftech/filex-core/src/lib/fileIcons';
import { storageFieldOf } from '@brftech/filex-core/src/lib/surfaceValues';
import { __resetNearViewport } from '@brftech/filex-core/src/lib/nearViewport';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';
import type { StorageField } from '@brftech/filex-core/src/types/Connections';

const STAR = '/api/folder-looks/emblems/star.svg?v=abc123';

function dir(name: string, look?: FileNode['look'], preview?: FileNode['preview']): FileNode {
  return { id: name.length, path: `foto://${name}`, basename: name, type: 'dir', look, preview };
}

/** A resolver that has every picture already: what the views read. */
const loaded = (url: string) => (url ? `blob:http://filex.test/${encodeURIComponent(url).slice(0, 12)}` : null);

beforeEach(() => {
  __resetNearViewport();
  class FakeIO {
    constructor(private cb: IntersectionObserverCallback) {}
    observe(el: Element) {
      queueMicrotask(() =>
        this.cb([{ target: el, isIntersecting: true, intersectionRatio: 1 } as unknown as IntersectionObserverEntry], this as never),
      );
    }
    unobserve() {}
    disconnect() {}
    takeRecords() {
      return [];
    }
  }
  vi.stubGlobal('IntersectionObserver', FakeIO);
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe('what a look may carry', () => {
  it('a colour is #rrggbb and nothing a style could read as more', () => {
    expect(lookColor({ color: '#3B82F6' })).toBe('#3b82f6');
    for (const bad of ['red', '#abc', '#000;background:url(x)', 'var(--x)', '#12345g', '']) {
      expect(lookColor({ color: bad }), bad).toBe('');
    }
  });

  it('a picture is one of filex\'s own paths, never another place', () => {
    expect(lookIconUrl({ icon_url: STAR })).toBe(STAR);
    expect(lookIconUrl({ icon_url: '/api/folder-looks/icons/3/' + 'ab'.repeat(32) + '.svg' })).not.toBe('');
    for (const bad of [
      'https://evil.example/x.svg',
      '//evil.example/x.svg',
      'javascript:alert(1)',
      '/api/files/download?path=x',
      '/api/folder-looks/emblems/x.svg") ; background: url("https://evil.example',
      '/api/folder-looks/icons/../../files/x',
    ]) {
      expect(lookIconUrl({ icon_url: bad }), bad).toBe('');
    }
  });

  it('the emblem is drawn in an ink that reads on the folder', () => {
    expect(inkOn('#1e3a8a')).toBe('#ffffff');
    expect(inkOn('#fde68a')).not.toBe('#ffffff');
    expect(deeper('#ffffff')).toMatch(/^#[0-9a-f]{6}$/);
    expect(deeper('#ffffff')).not.toBe('#ffffff');
  });

  it('a file, or a folder with nothing to draw, takes no properties', () => {
    expect(lookVars({ type: 'file', look: { color: '#ff0000' } })).toBeUndefined();
    expect(lookVars({ type: 'dir', look: { color: 'red' } })).toBeUndefined();
    expect(lookVars({ type: 'dir' })).toBeUndefined();
  });

  it('the emblem property comes only with a loaded picture, and only a blob', () => {
    const n = { type: 'dir', look: { color: '#3b82f6', icon: 'star', icon_url: STAR } };
    expect(lookVars(n)).toEqual({ '--flook': '#3b82f6', '--flook-back': deeper('#3b82f6') });
    expect(lookVars(n, () => null)?.['--flook-emblem']).toBeUndefined();
    expect(lookVars(n, () => 'https://evil.example/x.svg')?.['--flook-emblem']).toBeUndefined();
    const v = lookVars(n, loaded)!;
    expect(v['--flook-emblem']).toMatch(/^url\("blob:/);
    expect(v['--flook-ink']).toBe(inkOn('#3b82f6'));
  });
});

describe('the tile markup', () => {
  it('is classes only: no style, no address, no picture', () => {
    const html = fileIconTile(dir('A', { color: '#3b82f6', icon: 'star', icon_url: STAR }));
    expect(html).toContain('fe-ftile--look');
    expect(html).toContain('fe-ftile__emblem');
    expect(html).not.toMatch(/style=|url\(|\/api\/|#3b82f6|<image|<use/);
    // A colour alone: no emblem box.
    expect(fileIconTile(dir('B', { color: '#3b82f6' }))).not.toContain('fe-ftile__emblem');
    // Nothing to draw: the folder every folder is.
    expect(fileIconTile(dir('C', { color: 'nope' }))).toBe(fileIconTile(dir('D')));
    // An encrypted folder takes the colour, never an emblem (the padlock is its mark).
    const locked = encryptedFolderTile(dir('E', { color: '#3b82f6', icon_url: STAR }));
    expect(locked).toContain('fe-ftile--look');
    expect(locked).not.toContain('fe-ftile__emblem');
  });
});

const looked = (name: string, extra?: Partial<FileNode>) =>
  ({ ...dir(name, { color: '#3b82f6', icon: 'star', icon_url: STAR, mine: true }), ...extra }) as FileNode;

function styleOf(el: Element | undefined): string {
  return (el as HTMLElement | undefined)?.getAttribute('style') ?? '';
}

describe('every view draws it the same way', () => {
  const provide = { [FOLDER_LOOK_ICONS as symbol]: loaded };

  it('the grid, the list and the gallery (classic icons)', async () => {
    for (const [label, View] of [
      ['grid', GridView],
      ['list', ListView],
      ['gallery', GalleryView],
    ] as const) {
      const w = mount(View as never, {
        props: { files: [looked('Projeler'), dir('Bos')], selected: new Set<string>(), locale: 'en' },
        global: { provide },
      });
      await flushPromises();
      const host = w.find('[data-fe-path="foto://Projeler"] .fe-ftile--look')?.element?.parentElement;
      expect(host, label).toBeTruthy();
      expect(styleOf(host!)).toContain('--flook: #3b82f6');
      expect(styleOf(host!)).toContain('--flook-emblem: url("blob:');
      expect(w.find('[data-fe-path="foto://Projeler"] .fe-ftile__emblem').exists()).toBe(true);
      // The folder with no look is drawn as before, with no properties.
      expect(w.find('[data-fe-path="foto://Bos"] .fe-ftile--look').exists()).toBe(false);
      w.unmount();
    }
  });

  it('folder previews: both halves take the colour and the front the emblem', async () => {
    const preview = [{ name: '0.jpg', thumb_url: '/api/files/thumb/1?v=1' }];
    for (const shape of ['peek', 'fan', 'mini'] as const) {
      const w = mount(FolderMosaic, {
        props: { node: looked('Tatil', { preview }), srcOf: () => null, shape },
        global: { provide },
      });
      await flushPromises();
      expect(styleOf(w.find('.fe-fmosaic').element)).toContain('--flook-back:');
      expect(w.find('.fe-fmosaic__emblem').exists(), shape).toBe(true);
      w.unmount();
    }
  });

  it('with no resolver provided, the colour still shows and no emblem is painted', async () => {
    const w = mount(GridView, { props: { files: [looked('Projeler')], selected: new Set<string>(), locale: 'en' } });
    await flushPromises();
    const host = w.find('[data-fe-path="foto://Projeler"] .fe-ftile--look').element.parentElement!;
    expect(styleOf(host)).toContain('--flook: #3b82f6');
    expect(styleOf(host)).not.toContain('--flook-emblem');
  });
});

// Task #426: the Move / Copy destination picker drew a glyph of its own on
// every folder row, the default folder, so the colors a team sorts its
// folders by were gone exactly where it chooses where things go. Its rows
// now take the tile and the look the listing behind it takes.
//
// Break: draw the picker's folder rows with iconTile('folder') again
// (modals/DestinationPickerModal.vue rowIcon), or drop `look` from
// lib/destinationTree destinationRows.
describe('the move and copy picker draws it on its rows', () => {
  const provide = { [FOLDER_LOOK_ICONS as symbol]: loaded };
  const at = (files: FileNode[]) => ({
    adapter: 'foto',
    storages: ['foto'],
    dirname: 'foto://',
    read_only: false,
    perm: 'owner',
    files,
  });

  async function picker(files: FileNode[], withIcons = true) {
    const index = vi.fn(async () => at(files));
    const w = mount(DestinationPickerModal, {
      props: { open: true, api: { index } as never, locale: 'en', storages: ['foto'], startAt: 'foto://' },
      global: withIcons ? { provide } : {},
    });
    await flushPromises();
    return w;
  }
  const iconOf = (w: ReturnType<typeof mount>, name: string) =>
    w.find(`[data-testid="destpicker-row-${name}"] .fe-destpick__rowicon`);

  it('a folder with an appearance takes its color and its emblem, one without none', async () => {
    const w = await picker([looked('Projeler'), dir('Bos')]);
    const host = iconOf(w, 'Projeler');
    expect(host.find('.fe-ftile--look').exists()).toBe(true);
    expect(styleOf(host.element)).toContain('--flook: #3b82f6');
    expect(styleOf(host.element)).toContain('--flook-emblem: url("blob:');
    expect(host.find('.fe-ftile__emblem').exists()).toBe(true);
    // The same markup the listing draws for the same folder, both parsed (the
    // DOM writes `<path></path>` where the string says `<path/>`).
    const listing = document.createElement('span');
    listing.innerHTML = fileIconTile(looked('Projeler'));
    expect(host.element.innerHTML).toBe(listing.innerHTML);

    const plain = iconOf(w, 'Bos');
    expect(plain.find('.fe-ftile--look').exists()).toBe(false);
    expect(styleOf(plain.element)).toBe('');
    w.unmount();
  });

  it('an encrypted folder keeps its padlock and takes the color, never an emblem', async () => {
    const w = await picker([{ ...looked('Kasa'), e2e: true } as FileNode]);
    const host = iconOf(w, 'Kasa');
    expect(host.find('.fe-ftile--folder-locked').exists()).toBe(true);
    expect(styleOf(host.element)).toContain('--flook: #3b82f6');
    expect(host.find('.fe-ftile__emblem').exists()).toBe(false);
    w.unmount();
  });

  it('with no resolver provided, the color still shows and no emblem is painted', async () => {
    const w = await picker([looked('Projeler')], false);
    const host = iconOf(w, 'Projeler');
    expect(styleOf(host.element)).toContain('--flook: #3b82f6');
    expect(styleOf(host.element)).not.toContain('--flook-emblem');
    w.unmount();
  });
});

// One drawing of a folder (lib/fileIcons + lib/folderLook): a component that
// draws a folder with a glyph of its own is a view the appearance never
// reaches - the picker's rows, until task #426.
describe('no view draws a folder with a glyph of its own', () => {
  it("only lib/fileIcons asks for the folder's bare glyph", () => {
    const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../../packages/core/src');
    const offenders: string[] = [];
    const walk = (dir: string) => {
      for (const e of readdirSync(dir, { withFileTypes: true })) {
        const full = path.join(dir, e.name);
        if (e.isDirectory()) walk(full);
        else if (/\.(vue|ts)$/.test(e.name) && path.relative(root, full).replace(/\\/g, '/') !== 'lib/fileIcons.ts') {
          if (/\b(?:iconTile|iconSvg)\(\s*['"]folder['"]\s*\)/.test(readFileSync(full, 'utf8'))) {
            offenders.push(path.relative(root, full).replace(/\\/g, '/'));
          }
        }
      }
    };
    walk(root);
    expect(offenders).toEqual([]);
  });
});

// happy-dom lays nothing out and reads no stylesheet, so the layering is read
// where it is made: the base.css rules that speak of the mosaic, cascaded onto
// the mounted mosaic's elements by selector, specificity and source order.
const BASE_CSS = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../../packages/core/src/styles/base.css');

type Rule = { sel: string; body: string; order: number };

function mosaicRules(): Rule[] {
  const css = readFileSync(BASE_CSS, 'utf8').replace(/\/\*[\s\S]*?\*\//g, '');
  const out: Rule[] = [];
  let order = 0;
  // An @media block's inner rules match here as plain ones (none of the
  // mosaic's set a z-index or a box).
  for (const m of css.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    order++;
    const sel = m[1].trim();
    if (sel.includes('fe-fmosaic')) out.push({ sel, body: m[2], order });
  }
  return out;
}

/** [ids, classes + attributes + pseudo-classes, elements]; `:not(x)` and
 *  `:is(x)` count as x, `:where()` as nothing. */
function specificity(sel: string): number[] {
  const s = sel.replace(/:where\([^()]*\)/g, ' ').replace(/:(?:not|is)\(([^()]*)\)/g, ' $1');
  const ids = (s.match(/#[\w-]+/g) ?? []).length;
  const classes = (s.match(/\.[\w-]+|\[[^\]]*\]|:[\w-]+/g) ?? []).length;
  const rest = s.replace(/#[\w-]+|\.[\w-]+|\[[^\]]*\]|:[\w-]+/g, ' ');
  const elements = (rest.match(/(?:^|[\s>+~])[a-z][\w-]*/gi) ?? []).length;
  return [ids, classes, elements];
}

const above = (a: number[], b: number[]) => {
  for (let i = 0; i < 3; i++) if (a[i] !== b[i]) return a[i] > b[i];
  return false;
};

/** The value the cascade gives `prop` on `el`, or null when no rule sets it. */
function cascaded(el: Element, prop: string, rules: Rule[]): string | null {
  const decl = new RegExp(`(?:^|;)\\s*${prop}\\s*:\\s*([^;]+)`);
  let best: { spec: number[]; order: number; value: string } | null = null;
  for (const r of rules) {
    const d = decl.exec(r.body);
    if (!d) continue;
    for (const one of r.sel.split(',').map((x) => x.trim())) {
      if (one.includes('::')) continue;
      let hit = false;
      try {
        hit = el.matches(one);
      } catch {
        hit = false;
      }
      if (!hit) continue;
      const spec = specificity(one);
      if (!best || above(spec, best.spec) || (!above(best.spec, spec) && r.order > best.order)) {
        best = { spec, order: r.order, value: d[1].trim() };
      }
    }
  }
  return best?.value ?? null;
}

/** A z-index as a number: `auto` (or none) paints at 0, in source order. */
const zOf = (el: Element, rules: Rule[]) => {
  const v = cascaded(el, 'z-index', rules);
  return v === null || v === 'auto' ? 0 : Number(v);
};

describe('the emblem stands in front of the files rising from the folder', () => {
  const provide = { [FOLDER_LOOK_ICONS as symbol]: loaded };
  const files = (n: number) => Array.from({ length: n }, (_, i) => ({ name: `${i}.jpg`, thumb_url: `/api/files/thumb/${i}?v=1` }));

  async function mosaic(shape: 'peek' | 'fan' | 'mini', n: number) {
    const w = mount(FolderMosaic, {
      props: { node: looked('Tatil', { preview: n ? files(n) : undefined }), srcOf: () => null, shape },
      global: { provide },
    });
    await flushPromises();
    return w;
  }

  it('in the gallery, the grid and the list, with one, two or three files', async () => {
    const rules = mosaicRules();
    expect(rules.length, 'the mosaic rules are read').toBeGreaterThan(20);
    for (const shape of ['fan', 'peek', 'mini'] as const) {
      for (const n of shape === 'mini' ? [1] : [1, 2, 3]) {
        const w = await mosaic(shape, n);
        const label = `${shape} with ${n}`;
        const emblem = w.find('.fe-fmosaic__emblem').element;
        const prints = w.findAll('.fe-fmosaic__print').map((p) => p.element);
        expect(prints.length, label).toBe(n);
        // One stacking context: the emblem and the prints are the stage's
        // children, and the emblem is drawn after them.
        for (const p of prints) {
          expect(p.parentElement, label).toBe(emblem.parentElement);
          expect(p.compareDocumentPosition(emblem) & Node.DOCUMENT_POSITION_FOLLOWING, label).toBeTruthy();
        }
        expect(cascaded(emblem, 'position', rules), label).toBe('absolute');
        const front = w.find('.fe-fmosaic__front').element;
        const z = zOf(emblem, rules);
        for (const p of prints) expect(z, `${label}: the emblem's z-index over a print's`).toBeGreaterThan(zOf(p, rules));
        expect(z, `${label}: the emblem's z-index over the front's`).toBeGreaterThan(zOf(front, rules));
        w.unmount();
      }
    }
  });

  it('in the gallery it is a badge on the front, in the folder\'s own colour, at the inline end', async () => {
    const rules = mosaicRules();
    const w = await mosaic('fan', 3);
    const emblem = w.find('.fe-fmosaic__emblem');
    expect(emblem.classes()).toContain('fe-fmosaic__emblem--badge');
    // A disc in the front's colour, so the ink chosen for that colour reads.
    expect(cascaded(emblem.element, 'background', rules)).toContain('var(--fmosaic-front)');
    // Mirrored for right-to-left by a logical inset, not a physical side.
    expect(cascaded(emblem.element, 'inset-inline', rules)).toMatch(/^auto \d+px$/);
    expect(cascaded(emblem.element, 'transform', rules)).toBe('none');
    const badge = rules.filter((r) => r.sel.includes('fe-fmosaic__emblem--badge'));
    expect(badge.length).toBeGreaterThan(0);
    for (const r of badge) expect(r.body, r.sel).not.toMatch(/(^|[\s;])(left|right|margin-left|margin-right)\s*:/);
    w.unmount();
  });

  it('with no files to show, the gallery keeps the emblem on the front as before', async () => {
    const rules = mosaicRules();
    const w = await mosaic('fan', 0);
    const emblem = w.find('.fe-fmosaic__emblem');
    expect(w.findAll('.fe-fmosaic__print')).toHaveLength(0);
    expect(emblem.classes()).not.toContain('fe-fmosaic__emblem--badge');
    expect(zOf(emblem.element, rules)).toBe(0);
    expect(cascaded(emblem.element, 'width', rules)).toBe('24px');
    expect(cascaded(emblem.element, 'bottom', rules)).toBe('15px');
    w.unmount();
  });

  it('no emblem box before its picture is loaded', async () => {
    const w = mount(FolderMosaic, {
      props: { node: looked('Tatil', { preview: files(2) }), srcOf: () => null, shape: 'fan' },
      global: { provide: { [FOLDER_LOOK_ICONS as symbol]: () => null } },
    });
    await flushPromises();
    expect(w.find('.fe-fmosaic__emblem').exists()).toBe(false);
    expect(styleOf(w.find('.fe-fmosaic').element)).toContain('--flook: #3b82f6');
    w.unmount();
  });
});

describe('useLookIcons', () => {
  const api = { authHeaders: async (x?: Record<string, string>) => ({ ...x, Authorization: 'Bearer t' }), credentialsMode: () => 'include' as RequestCredentials };

  it('fetches a picture once, through the API auth, however many folders name it', async () => {
    const fetchMock = vi.fn(async () => new Response('<svg/>', { status: 200, headers: { 'Content-Type': 'image/svg+xml' } }));
    vi.stubGlobal('fetch', fetchMock);
    vi.spyOn(URL, 'createObjectURL').mockImplementation(() => 'blob:http://filex.test/1');
    const { maskOf } = useLookIcons('https://filex.test', api);
    expect(maskOf(STAR)).toBeNull();
    expect(maskOf(STAR)).toBeNull();
    await flushPromises();
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe('https://filex.test' + STAR);
    expect((init.headers as Record<string, string>).Authorization).toBe('Bearer t');
    expect(maskOf(STAR)).toBe('blob:http://filex.test/1');
  });

  it('an answer that is not an SVG is not drawn, and not asked again', async () => {
    const fetchMock = vi.fn(async () => new Response('<html/>', { status: 200, headers: { 'Content-Type': 'text/html' } }));
    vi.stubGlobal('fetch', fetchMock);
    const { maskOf } = useLookIcons(undefined, api);
    maskOf(STAR);
    await flushPromises();
    expect(maskOf(STAR)).toBeNull();
    await flushPromises();
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });
});

describe('a colour or an emblem field', () => {
  const field = (type: 'color' | 'emblem', options: { value: string; label: string }[] = []): StorageField =>
    storageFieldOf({ key: type, type, label: { en: type }, options } as never, 'en');

  it('the surface mapper keeps the two types', () => {
    expect(field('color').type).toBe('color');
    expect(field('emblem').type).toBe('emblem');
    expect(field('color').choice).toBe(false);
  });

  it('a colour is swatches and a HEX box, never a select', async () => {
    const value = shallowReactive<Record<string, unknown>>({ color: '' });
    const w = mount(StorageFields, {
      props: {
        fields: [field('color')],
        modelValue: value,
        locale: 'en',
        'onUpdate:modelValue': (v: Record<string, unknown>) => Object.assign(value, v),
      },
    });
    expect(w.find('select').exists()).toBe(false);
    const cells = w.findAll('[role="radio"]');
    expect(cells.length).toBeGreaterThan(8);
    expect(cells[0].attributes('aria-label')).toBe('Default');
    await w.find('[data-testid="fe-look-color-3b82f6"]').trigger('click');
    expect(w.emitted('update:modelValue')!.at(-1)![0]).toEqual({ color: '#3b82f6' });
    await w.find('[data-testid="fe-look-color-hex"]').setValue('A1B2C3');
    expect(w.emitted('update:modelValue')!.at(-1)![0]).toEqual({ color: '#a1b2c3' });
    // Half a colour is not sent.
    const before = w.emitted('update:modelValue')!.length;
    await w.find('[data-testid="fe-look-color-hex"]').setValue('#a1b');
    expect(w.emitted('update:modelValue')!.length).toBe(before);
  });

  it('an emblem draws only what it offers, through the same picture path', async () => {
    const w = mount(StorageFields, {
      props: {
        fields: [field('emblem', [{ value: 'star', label: 'Star' }, { value: 'x/../y', label: 'Bad' }])],
        modelValue: { emblem: 'star' },
        locale: 'en',
      },
      global: { provide: { [FOLDER_LOOK_ICONS as symbol]: loaded } },
    });
    await nextTick();
    const cells = w.findAll('[role="radio"]');
    expect(cells.map((c) => c.attributes('aria-label'))).toEqual(['None', 'Star']);
    expect(cells[1].attributes('aria-checked')).toBe('true');
    expect(styleOf(cells[1].element)).toContain('--flook-emblem: url("blob:');
    expect(w.find('select').exists()).toBe(false);
  });
});
