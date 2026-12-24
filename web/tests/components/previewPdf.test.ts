// A PDF in the preview where the browser has no PDF viewer (task #558): the
// `<object>` there showed "could not display" and a link to a new tab. Whether
// there is one is asked of the browser, never of the device's name.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils';

const drawn: number[] = [];
const page = (n: number) => ({
  getViewport: ({ scale }: { scale: number }) => ({ width: 612 * scale, height: 792 * scale }),
  render: () => (drawn.push(n), { promise: Promise.resolve() }),
});
const getDocument = vi.fn((_: Record<string, unknown>) => ({
  promise: Promise.resolve({ numPages: 40, getPage: async (n: number) => page(n), destroy: () => {} }),
}));
const loadPdfjs = vi.fn(async (_?: string | null): Promise<unknown> => ({ getDocument }));
vi.mock('@brftech/filex-core/src/lib/pdfjsLoader', () => ({
  loadPdfjs: (u?: string | null) => loadPdfjs(u),
  defaultPdfWorkerUrl: () => '',
  resetPdfjsLoader: () => {},
}));

import PreviewModal from '@brftech/filex-core/src/modals/PreviewModal.vue';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';
import { mockCanvas2d } from '../fixtures/canvas2d';

const file = (name: string) => ({ path: `docs://${name}`, basename: name, type: 'file', extension: 'pdf', size: 9 }) as FileNode;
const mounted: VueWrapper[] = [];
let fetchFn: ReturnType<typeof vi.fn>;
let observed: { root: Element | null; seen: (els: Element[]) => void }[];

function browser(has: boolean | undefined) {
  Object.defineProperty(navigator, 'pdfViewerEnabled', { value: has, configurable: true });
}
beforeEach(() => {
  drawn.length = 0;
  observed = [];
  getDocument.mockClear();
  loadPdfjs.mockClear();
  mockCanvas2d();
  fetchFn = vi.fn(async () => ({ ok: true, status: 200, headers: new Headers(), arrayBuffer: async () => new ArrayBuffer(8), blob: async () => new Blob(['%PDF']), text: async () => '' }));
  vi.stubGlobal('fetch', fetchFn);
  vi.stubGlobal('IntersectionObserver', class {
    constructor(cb: (entries: unknown[]) => void, options: { root: Element | null }) {
      observed.push({ root: options.root, seen: (els) => cb(els.map((target) => ({ target, isIntersecting: true, intersectionRatio: 1 }))) });
    }
    observe() {}
    disconnect() {}
  });
  Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => 338 });
});
afterEach(() => {
  while (mounted.length) mounted.pop()!.unmount();
  delete (navigator as { pdfViewerEnabled?: boolean }).pdfViewerEnabled;
  delete (HTMLElement.prototype as { clientWidth?: number }).clientWidth;
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

function preview(props: Record<string, unknown> = {}) {
  const w = mount(PreviewModal, {
    attachTo: document.body,
    props: {
      open: true, locale: 'en', file: file('nda.pdf'),
      previewUrl: (p: string) => `/preview?path=${p}`,
      downloadUrl: (p: string) => `/download?path=${p}`,
      authHeaders: async () => ({ Authorization: 'Bearer k' }),
      ...props,
    },
  });
  mounted.push(w);
  return w;
}
const pages = () => [...document.querySelectorAll<HTMLElement>('.filex-viewer-pdf__page')];
const native = () => document.querySelector('object[type="application/pdf"]');

describe('a PDF where the browser has no PDF viewer', () => {
  it('is fetched with the sign-in and drawn by filex, once', async () => {
    browser(false);
    preview({ fetchMedia: true });
    await vi.waitFor(() => expect(pages()).toHaveLength(40));
    expect(native(), 'no second viewer beside it').toBeNull();
    expect(getDocument).toHaveBeenCalledTimes(1);
    const calls = fetchFn.mock.calls.filter(([u]) => String(u).startsWith('/preview'));
    expect(calls).toHaveLength(1);
    expect((calls[0]![1] as RequestInit).headers).toMatchObject({ Authorization: 'Bearer k' });
  });

  it('is as wide as a narrow window, and drawn only where it is looked at', async () => {
    browser(false);
    preview();
    await vi.waitFor(() => expect(pages()).toHaveLength(40));
    expect(parseFloat(pages()[0]!.style.width)).toBeCloseTo(306);
    expect(observed).toHaveLength(1);
    expect(observed[0]!.root).toBe(document.querySelector('.filex-viewer-pdf__pane'));
    observed[0]!.seen([pages()[0]!]);
    await vi.waitFor(() => expect(drawn).toEqual([1]));
  });

  it('gives way to the words and the link when pdf.js cannot draw it, and the next file starts afresh', async () => {
    browser(false);
    vi.spyOn(console, 'warn').mockImplementation(() => {});
    getDocument.mockReturnValueOnce({ promise: Promise.reject(new Error('password')) as never });
    const w = preview();
    await vi.waitFor(() => expect(native()).not.toBeNull());
    expect(native()!.querySelector('a[target="_blank"]')!.getAttribute('href')).toBe('/preview?path=docs://nda.pdf');
    expect(document.querySelector('.filex-viewer-pdf')).toBeNull();
    await w.setProps({ file: file('next.pdf') });
    await vi.waitFor(() => expect(pages()).toHaveLength(40));
    expect(native()).toBeNull();
  });
});

describe('a PDF in every other browser', () => {
  it.each([[true], [undefined]])('is shown by the browser (pdfViewerEnabled: %s)', async (has) => {
    browser(has);
    preview();
    await flushPromises();
    expect(native()!.getAttribute('data')).toBe('/preview?path=docs://nda.pdf');
    expect(loadPdfjs).not.toHaveBeenCalled();
    expect(document.querySelector('.filex-viewer-pdf')).toBeNull();
  });
});
