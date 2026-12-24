// pdf.js's files as the host named them reach every place that draws a PDF
// (task #558). An app's screen (SurfaceConversation) took none of them: with
// `pdfWorkerUrl` set, a signing app's placing step still went for the
// package's own worker, and nobody could name the character maps or decoders.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { defineComponent, h } from 'vue';
import { mount } from '@vue/test-utils';

const fakePage = {
  getViewport: ({ scale }: { scale: number }) => ({ width: 612 * scale, height: 792 * scale, rotation: 0 }),
  render: () => ({ promise: Promise.resolve() }),
};
const getDocument = vi.fn((_: Record<string, unknown>) => ({
  promise: Promise.resolve({ numPages: 1, getPage: async () => fakePage, destroy: () => {} }),
}));
const loadPdfjs = vi.fn(async (_?: string | null) => ({ getDocument }));
vi.mock('@brftech/filex-core/src/lib/pdfjsLoader', () => ({
  loadPdfjs: (u?: string | null) => loadPdfjs(u),
  defaultPdfWorkerUrl: () => '',
  resetPdfjsLoader: () => {},
}));

import SurfaceConversation from '@brftech/filex-core/src/components/plugin/SurfaceConversation.vue';
import PdfViewer from '@brftech/filex-core/src/viewers/PdfViewer.vue';
import { passPdfFiles, pdfFolderOptions } from '@brftech/filex-core/src/composables/usePdfFiles';
import { usePluginSurface } from '@brftech/filex-core/src/composables/usePluginSurface';
import type { SurfaceNode } from '@brftech/filex-core/src/types/Plugins';
import { mockCanvas2d } from '../fixtures/canvas2d';

const NAMED = { pdfWorkerUrl: '/own/worker.mjs', pdfCMapUrl: '/own/cmaps', pdfWasmUrl: '/own/wasm/' };
const OPTIONS = {
  cMapUrl: new URL('/own/cmaps/', document.baseURI).href,
  cMapPacked: true,
  wasmUrl: new URL('/own/wasm/', document.baseURI).href,
};

beforeEach(() => {
  getDocument.mockClear();
  loadPdfjs.mockClear();
  vi.stubGlobal('fetch', vi.fn(async () => ({ ok: true, status: 200, arrayBuffer: async () => new ArrayBuffer(8), text: async () => '' })));
  mockCanvas2d();
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

function conversation() {
  const conv = usePluginSurface(
    { api: { pluginViewEvent: async () => ({ surface: { nodes: [] } }) }, plugin: 'sign', view: 'v', locale: () => 'en', errorText: () => 'err' },
    { onOp: () => {}, onDone: () => {}, onToast: () => {} },
  );
  const node = { id: 'doc', type: 'pdf-fields', props: { src: { url: '/nda.pdf' }, mode: 'edit', fields: [] } } as unknown as SurfaceNode;
  conv.setSurface({ nodes: [node] });
  return conv;
}
/** A host that names the files once, above whatever it mounts. */
const under = (child: () => ReturnType<typeof h>) =>
  defineComponent({
    setup() {
      passPdfFiles(() => NAMED);
      return child;
    },
  });

async function asked() {
  await vi.waitFor(() => expect(getDocument).toHaveBeenCalled());
  return { worker: loadPdfjs.mock.calls[0]![0], options: getDocument.mock.calls[0]![0] };
}

describe('the files pdf.js fetches', () => {
  it('an app’s screen uses the ones it is given', async () => {
    mount(SurfaceConversation, { props: { conv: conversation(), locale: 'en', ...NAMED } });
    const got = await asked();
    expect(got.worker).toBe('/own/worker.mjs');
    expect(got.options).toMatchObject(OPTIONS);
  });

  it('an app’s screen inside an explorer uses the explorer’s', async () => {
    const conv = conversation();
    mount(under(() => h(SurfaceConversation, { conv, locale: 'en' })));
    const got = await asked();
    expect(got.worker).toBe('/own/worker.mjs');
    expect(got.options).toMatchObject(OPTIONS);
  });

  it('the PDF viewer too', async () => {
    mount(under(() => h(PdfViewer, { url: '/a.pdf', filePath: 'a.pdf', ext: 'pdf' })));
    const got = await asked();
    expect(got.worker).toBe('/own/worker.mjs');
    expect(got.options).toMatchObject(OPTIONS);
  });

  it('nothing named: pdf.js is told nothing', async () => {
    mount(SurfaceConversation, { props: { conv: conversation(), locale: 'en' } });
    const got = await asked();
    expect(got.worker).toBeFalsy();
    expect(Object.keys(got.options)).toEqual(['data']);
    expect(pdfFolderOptions({})).toEqual({});
  });

  it('a folder gets the last slash pdf.js insists on', () => {
    expect(pdfFolderOptions({ pdfWasmUrl: 'https://files.example.com/pdf/wasm' })).toEqual({ wasmUrl: 'https://files.example.com/pdf/wasm/' });
  });
});
