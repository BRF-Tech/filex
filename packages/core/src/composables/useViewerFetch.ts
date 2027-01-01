/**
 * useViewerFetch — tiny wrapper around `fetch` for the rich viewers.
 *
 * The PreviewModal already builds and pushes `authHeaders` + the
 * configured `credentials` mode into every viewer. The viewers need
 * binary access (ArrayBuffer for utif/ag-psd/pdfjs, Blob for EPUB,
 * text for CSV/Mermaid/ipynb), and they all want to honour the same
 * auth strategy.
 *
 * Each helper uses the URL the modal hands down (`previewUrl(path)`)
 * and merges in the same headers + credentials so a CSRF/Bearer host
 * doesn't reject the request when the viewer fetches the file body
 * directly (instead of letting the browser do it via `<img src>` etc).
 */
import { requestFailure } from '../lib/errorWords';
import { TEXT_DIALECT_HEADER, decodeIn, textDialectOf } from '../lib/textDialect';

export interface ViewerFetchOptions {
  url: string;
  headers?: Record<string, string>;
  credentials?: RequestCredentials;
  signal?: AbortSignal;
}

async function fetchOk(opts: ViewerFetchOptions): Promise<Response> {
  const res = await fetch(opts.url, {
    headers: opts.headers ?? {},
    credentials: opts.credentials ?? 'same-origin',
    signal: opts.signal,
  });
  if (!res.ok) {
    // Said, not printed (lib/errorWords): the viewers used to show
    // "404 Not Found — {…}" in the pane. The viewer re-says it in its own
    // language through `sayFailure(err, …, { t })`.
    const text = await res.text().catch(() => '');
    throw requestFailure(res.status, text, undefined);
  }
  return res;
}

export async function fetchViewerArrayBuffer(
  opts: ViewerFetchOptions,
): Promise<ArrayBuffer> {
  const res = await fetchOk(opts);
  return res.arrayBuffer();
}

export async function fetchViewerBlob(
  opts: ViewerFetchOptions,
): Promise<{ blob: Blob; objectUrl: string; mime: string }> {
  const res = await fetchOk(opts);
  const blob = await res.blob();
  const mime = blob.type || res.headers.get('content-type') || '';
  return { blob, objectUrl: URL.createObjectURL(blob), mime };
}

export async function fetchViewerText(
  opts: ViewerFetchOptions,
): Promise<string> {
  const res = await fetchOk(opts);
  return res.text();
}

/** A CSV's text in the encoding the server read from its bytes; UTF-8 when it
 *  named none (an older server, a copy decrypted here). */
export async function fetchViewerCsv(
  opts: ViewerFetchOptions,
): Promise<string> {
  const res = await fetchOk(opts);
  const dialect = textDialectOf(res.headers.get(TEXT_DIALECT_HEADER));
  return decodeIn(await res.arrayBuffer(), dialect?.encoding ?? 'utf-8');
}
