import { useOwnModelDecoders } from './modelDecoders';

/**
 * Brings `<model-viewer>` in (an optional peer, ~80 KB, only when a model is
 * opened) and names this package's decoders before an element is made: by
 * default it takes them from public CDNs. Throws when it is not installed.
 */
export async function loadModelViewer(): Promise<void> {
  await import(/* @vite-ignore */ '@google/model-viewer');
  useOwnModelDecoders((await import('./modelDecoderFiles')).modelDecoderFiles);
}
