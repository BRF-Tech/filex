/**
 * mediaSource — what the viewer's `<img>`, `<audio>`, `<video>` and PDF
 * `<object>` load (task #494).
 *
 * The viewer hands those elements the file's preview address. A browser sends
 * an element's request with the cookies it holds for that address and nothing
 * else: no header the page holds. That is all the web app needs (a session
 * cookie), but a host that signs in with a key in a HEADER (`auth.kind`
 * `'bearer'` or `'basic'`: the filex phone app, the fishapp PWA) gets a `401`
 * for every one of them - a broken picture with its name beside it, a player
 * that never starts - while the text viewer, which fetches, works and hides
 * the cause. Measured on a phone on 2026-12-16: photo.jpg opened to its alt
 * text.
 *
 * So under such a sign-in the viewer fetches the file itself, with the
 * headers every API call carries, and shows it from memory (an object URL,
 * revoked when the file leaves the viewer) - the way the listing's thumbnails
 * have always come (composables/useThumbs). Three limits:
 *
 *   - A host whose elements' requests are signed anyway says so
 *     (`config.mediaRequestsSigned`): the desktop app puts the account's key
 *     on them in its main process, and the web app's sign-in keeps a session
 *     cookie beside its bearer. Their films keep streaming from the address
 *     instead of being pulled whole into the page first.
 *   - A sound or a film is pulled whole only up to `MEDIA_FETCH_MAX_BYTES`,
 *     and only when its size is known. Past that the element gets the address
 *     as before; the video player then says it could not load the file and
 *     offers the Download and the apps that open it.
 *   - A PDF is fetched only where the page can draw one
 *     (`navigator.pdfViewerEnabled`). A phone's WebView has no PDF viewer at
 *     all: there the `<object>` shows its own "cannot show it here" either
 *     way, and the fetch would only spend the bytes.
 *
 * A source that is already in memory (`blob:`, `data:` - an encrypted
 * folder's decrypted copy) is never fetched again.
 */
import { authKindOf } from './dragOut';
import { e2eMimeForExt } from './e2emime';

/** The largest sound or film the viewer pulls into the page whole: 200 MiB. */
export const MEDIA_FETCH_MAX_BYTES = 200 * 1024 * 1024;

/**
 * Does the sign-in travel in a header the page holds, with nobody putting it
 * on an element's request? Then an element's request goes out unsigned.
 * `none`, `csrf` (a cookie session) and no auth at all: the browser signs it.
 */
export function mediaNeedsFetch(auth: unknown, signedByHost?: boolean): boolean {
  if (signedByHost === true) return false;
  const kind = authKindOf(auth);
  return kind === 'bearer' || kind === 'basic';
}

/** Can this page draw a PDF in an `<object>`? Only a browser that says it
 *  cannot (`pdfViewerEnabled === false`, a phone's WebView) is taken at its
 *  word; one that does not say is assumed to, as before. */
export function inlinePdfViewer(nav: { pdfViewerEnabled?: boolean } | undefined = globalThis.navigator): boolean {
  return nav?.pdfViewerEnabled !== false;
}

export interface MediaFetchQuestion {
  /** `mediaNeedsFetch` for this explorer. */
  fetchMedia: boolean;
  /** The viewer's kind for the file: 'image', 'video', 'audio', 'pdf', … */
  kind: string;
  /** The address the element would load. */
  url: string;
  /** The file's size in bytes, when the listing knows it. */
  size?: number | null;
  /** `inlinePdfViewer()`. */
  inlinePdf: boolean;
}

/** Should the viewer fetch this file and show it from memory? */
export function mediaFetchWanted(q: MediaFetchQuestion): boolean {
  if (!q.fetchMedia || !q.url) return false;
  if (/^(blob|data):/i.test(q.url)) return false;
  switch (q.kind) {
    case 'image':
      return true;
    case 'pdf':
      return q.inlinePdf;
    case 'audio':
    case 'video':
      return typeof q.size === 'number' && q.size >= 0 && q.size <= MEDIA_FETCH_MAX_BYTES;
    default:
      return false;
  }
}

/**
 * The type the fetched bytes are shown as. The answer's own type when it
 * names one; else the listing's, else the name's. A proxy in front of filex
 * may answer `application/octet-stream`, and an `<object>` handed a PDF by
 * that name downloads it instead of drawing it (an SVG in `<img>` likewise
 * needs its type).
 */
export function mediaBlobType(answered: string | null | undefined, listed: string | null | undefined, ext: string | null | undefined): string {
  const said = (answered || '').split(';')[0]!.trim().toLowerCase();
  if (said && said !== 'application/octet-stream') return said;
  const known = (listed || '').trim().toLowerCase();
  if (known && known !== 'application/octet-stream') return known;
  return e2eMimeForExt(ext);
}
