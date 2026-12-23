/**
 * Where the 3D decoders this package ships are (lib/modelDecoders). The names
 * are scripts/vite-viewer-files.mjs's: a build of this package turns each into
 * the address of a file next to its chunks.
 */
import dracoScript from 'filex-viewer-file:draco_wasm_wrapper.js';
import dracoWasm from 'filex-viewer-file:draco_decoder.wasm';
import basisScript from 'filex-viewer-file:basis_transcoder.js';
import basisWasm from 'filex-viewer-file:basis_transcoder.wasm';
import lottieLoader from 'filex-viewer-file:lottie_loader.js';
import type { ModelDecoderFiles } from './modelDecoders';

export const modelDecoderFiles: ModelDecoderFiles = {
  'draco_wasm_wrapper.js': dracoScript,
  'draco_decoder.wasm': dracoWasm,
  'basis_transcoder.js': basisScript,
  'basis_transcoder.wasm': basisWasm,
  'lottie_loader.js': lottieLoader,
};
