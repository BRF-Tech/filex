// GitHub #199 (task #543): "the first line also appears to be missing or
// cropped" in a text file's thumbnail on the Home page.
//
// Measured: the server draws a text file's first lines (and an archive's
// names under a strip with its kind and count) on a 320x240 sheet. The
// grid's card is 184x108, so `object-fit: cover` scales the sheet to 184x138
// and, centred, takes 26 of the sheet's pixels off its top - the first line,
// whose baseline is at 25. A page (PDF, office) was already cropped from its
// top for the same reason (its title); a sheet of lines is read from its top
// too. One rule (lib/filePreview drawsOnPaper) for every view that draws a
// thumbnail as a picture: the grid, the gallery and the list.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { nextTick } from 'vue';

import GridView from '@brftech/filex-core/src/components/GridView.vue';
import GalleryView from '@brftech/filex-core/src/components/GalleryView.vue';
import { __resetNearViewport } from '@brftech/filex-core/src/lib/nearViewport';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';
import { teardownDom } from '../helpers/teardown';

let seq = 0;
function file(name: string, size = 2048): FileNode {
  const dot = name.lastIndexOf('.');
  const id = ++seq;
  return {
    id,
    path: `Depo://belgeler/${name}`,
    basename: name,
    type: 'file',
    extension: dot > 0 ? name.slice(dot + 1) : '',
    size,
    last_modified: 1_790_000_000_000,
    thumb_url: `/api/files/thumb/${id}?v=1`,
  };
}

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
afterEach(async () => {
  await teardownDom();
  vi.unstubAllGlobals();
});

// A text file over the browser preview's 4 MB is drawn by the server in every
// view; one under it is too where no API is wired for the preview (the Home
// grids before #199, a host that hands only thumbnails).
const files = [
  file('yedek.zip'),
  file('sunucu.log.txt', 5 * 1024 * 1024),
  file('notlar.txt'),
  file('rapor.pdf'),
  file('tatil.jpg'),
];

async function mounted(view: typeof GridView | typeof GalleryView) {
  const w = mount(view as typeof GridView, {
    props: { files, selected: new Set<string>(), locale: 'en', thumbSrc: (n: FileNode) => `blob:${n.basename}` },
  });
  await flushPromises();
  await nextTick();
  return w;
}

function imgOf(w: Awaited<ReturnType<typeof mounted>>, name: string) {
  return w.get(`[data-fe-path="Depo://belgeler/${name}"] img`);
}

describe.each([
  ['grid', GridView],
  ['gallery', GalleryView],
] as const)('the %s crops a sheet of lines from its top', (_name, view) => {
  it('an archive, a text file and a page are cropped from the top; a photograph from the centre', async () => {
    const w = await mounted(view);
    for (const name of ['yedek.zip', 'sunucu.log.txt', 'notlar.txt', 'rapor.pdf']) {
      expect(imgOf(w, name).classes(), name).toContain('fe-thumb--page');
    }
    expect(imgOf(w, 'tatil.jpg').classes()).not.toContain('fe-thumb--page');
    w.unmount();
  });
});
