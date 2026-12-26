// What a page in this app may ask the computer for.
//
// Electron grants every request when nobody answers it. The camera is answered
// here: filex's own page may have it (the picture dialog of an app allowed
// `ui:camera`, packages/core CameraModal), and a frame inside it may not,
// whatever that frame shows. An app's interface is such a frame: it is handed
// the pictures the person kept, never the camera.
//
// Every other permission stays as Electron leaves it.
//
// ⚠ No `electron` import, so node:test can drive it.

export interface CameraAsk {
  /** The page's address, or its origin when that is all there is. */
  url: string | undefined;
  mainFrame: boolean;
  /** What is asked for: `video`, `audio`, or `unknown`. */
  media: readonly string[];
}

/** `scheme://host[:port]`; `URL.origin` says "null" for the app's own scheme. */
function pageOrigin(url: string | undefined): string | null {
  try {
    const u = new URL(url ?? '');
    return u.host ? `${u.protocol}//${u.host}` : null;
  } catch {
    return null;
  }
}

/**
 * Whether the camera is given: a picture, never sound, to the window's own
 * document, and only while that is filex: the app's page, or a page of a
 * server the person is signed in to (a document window).
 */
export function mayUseCamera(ask: CameraAsk, own: string, servers: readonly string[]): boolean {
  if (!ask.mainFrame || ask.media.length === 0 || ask.media.some((m) => m !== 'video')) return false;
  const origin = pageOrigin(ask.url);
  return origin !== null && [own, ...servers].some((s) => pageOrigin(s) === origin);
}
