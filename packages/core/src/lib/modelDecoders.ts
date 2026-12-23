/**
 * modelDecoders — what `<model-viewer>` fetches beside a 3D model, from this
 * package's own files.
 *
 * A Draco-compressed mesh, a Basis Universal (KTX2) texture and a Lottie
 * texture each need a decoder `<model-viewer>` loads when it meets one, and it
 * takes them from www.gstatic.com and cdn.jsdelivr.net unless the page says
 * otherwise. Here they are files beside this package's chunks
 * (scripts/vite-viewer-files.mjs): a browser that reaches nothing but the
 * filex server opens the model, and no other host learns that it did.
 *
 * A host that set one of `<model-viewer>`'s own locations
 * (`self.ModelViewerElement.dracoDecoderLocation`, …) keeps it.
 *
 * ⚠ Nothing falls back to a CDN. A browser without WebAssembly would ask for
 * Draco's plain script, which is not shipped (512 KB): the model then says it
 * could not be opened.
 */
/** `<model-viewer>` takes a FOLDER for Draco and Basis and adds fixed names to
 *  it; a bundler renames each file. So the folder is this made-up scheme, and
 *  the file asked for in it is mapped to where the file is. */
const FOLDER = 'filex-decoder:';

/** Where each file is. */
export interface ModelDecoderFiles {
  'draco_wasm_wrapper.js': string;
  'draco_decoder.wasm': string;
  'basis_transcoder.js': string;
  'basis_transcoder.wasm': string;
  /** three.js's LottieLoader with lottie-web, one script. */
  'lottie_loader.js': string;
}

interface Locations {
  dracoDecoderLocation?: string;
  ktx2TranscoderLocation?: string;
  lottieLoaderLocation?: string;
}

/**
 * Call after `<model-viewer>` is defined and before an element is made: every
 * new element reads its locations from `self.ModelViewerElement` again.
 */
export function useOwnModelDecoders(files: ModelDecoderFiles): void {
  const host = globalThis as unknown as { ModelViewerElement?: Locations };
  const at = (host.ModelViewerElement ??= {});
  at.dracoDecoderLocation ||= FOLDER;
  at.ktx2TranscoderLocation ||= FOLDER;
  at.lottieLoaderLocation ||= files['lottie_loader.js'];
  if (at.dracoDecoderLocation !== FOLDER && at.ktx2TranscoderLocation !== FOLDER) return;
  const element = customElements.get('model-viewer') as
    | { mapURLs?: (map: (url: string) => string) => void }
    | undefined;
  element?.mapURLs?.((url) => (url.startsWith(FOLDER) ? ((files as unknown as Record<string, string>)[url.slice(FOLDER.length)] ?? url) : url));
}
