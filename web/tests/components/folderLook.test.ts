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
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { nextTick, shallowReactive } from 'vue';

import GridView from '@brftech/filex-core/src/components/GridView.vue';
import ListView from '@brftech/filex-core/src/components/ListView.vue';
import GalleryView from '@brftech/filex-core/src/components/GalleryView.vue';
import FolderMosaic from '@brftech/filex-core/src/components/FolderMosaic.vue';
import StorageFields from '@brftech/filex-core/src/components/StorageFields.vue';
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
