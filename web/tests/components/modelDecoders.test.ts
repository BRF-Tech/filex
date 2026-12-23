// <model-viewer> takes its decoders from public CDNs unless the page names
// others (packages/core/src/lib/modelDecoders.ts).
import { afterEach, describe, expect, it, vi } from 'vitest';
import { useOwnModelDecoders, type ModelDecoderFiles } from '@brftech/filex-core/src/lib/modelDecoders';

const FILES = Object.fromEntries(
  ['draco_wasm_wrapper.js', 'draco_decoder.wasm', 'basis_transcoder.js', 'basis_transcoder.wasm', 'lottie_loader.js'].map((f) => [
    f,
    `https://filex.test/${f}`,
  ]),
) as unknown as ModelDecoderFiles;

type G = { ModelViewerElement?: Record<string, string> };
const g = globalThis as unknown as G;

function run() {
  const mapURLs = vi.fn();
  vi.spyOn(customElements, 'get').mockReturnValue({ mapURLs } as unknown as CustomElementConstructor);
  useOwnModelDecoders(FILES);
  return mapURLs;
}
afterEach(() => {
  delete g.ModelViewerElement;
  vi.restoreAllMocks();
});

describe('the 3D decoders', () => {
  it('come from the package: every file <model-viewer> asks its folders for', () => {
    const mapURLs = run();
    const at = g.ModelViewerElement!;
    const map = mapURLs.mock.calls[0][0] as (u: string) => string;
    expect(map(`${at.dracoDecoderLocation}draco_wasm_wrapper.js`)).toBe('https://filex.test/draco_wasm_wrapper.js');
    expect(map(`${at.dracoDecoderLocation}draco_decoder.wasm`)).toBe('https://filex.test/draco_decoder.wasm');
    expect(map(`${at.ktx2TranscoderLocation}basis_transcoder.js`)).toBe('https://filex.test/basis_transcoder.js');
    expect(map(`${at.ktx2TranscoderLocation}basis_transcoder.wasm`)).toBe('https://filex.test/basis_transcoder.wasm');
    expect(at.lottieLoaderLocation).toBe('https://filex.test/lottie_loader.js');
    expect(map('https://files.example.com/model.glb'), 'the model itself is left alone').toBe('https://files.example.com/model.glb');
    // Not shipped, and no CDN instead: the made-up scheme reaches nothing.
    expect(map(`${at.dracoDecoderLocation}draco_decoder.js`)).not.toMatch(/^https?:/);
  });

  it('a host that named its own keeps them', () => {
    g.ModelViewerElement = {
      dracoDecoderLocation: '/d/',
      ktx2TranscoderLocation: '/k/',
      lottieLoaderLocation: '/l.js',
    };
    const mapURLs = run();
    expect(g.ModelViewerElement).toEqual({ dracoDecoderLocation: '/d/', ktx2TranscoderLocation: '/k/', lottieLoaderLocation: '/l.js' });
    expect(mapURLs).not.toHaveBeenCalled();
  });
});
