// The server a drag out of the window asks and fetches from (drag-cache.ts
// DragRemote), over Electron's network stack.

import { net } from 'electron';

import { log } from './log.js';
import { serverUrl } from './server-url.js';
import { CANCELLED, WHOLE_FILE_RANGE, wholeFileVerdict } from './download-guard.js';
import { DragError, finerVersion, refusalOf, type ServerSays } from './drag-policy.js';
import type { DragItem, DragRemote } from './drag-cache.js';

interface Server {
  serverUrl: string;
  token: string;
}

/** A question about one file is answered in a moment or not at all. A folder's
 *  takes a walk of the folder on the server. */
const FILE_ANSWER_MS = 15_000;
const FOLDER_ANSWER_MS = 5 * 60_000;

/**
 * One request, through Electron's `net.request` rather than `net.fetch`.
 *
 * ⚠⚠ This is not a style preference. `net.fetch` builds a WHATWG `Headers`
 * object from the response, and that validates every value as a ByteString —
 * so a server that puts a raw non-ASCII byte in a header (a
 * `Content-Disposition` naming `Türkçe adlı dosya.txt`, say) makes it throw:
 *
 *   TypeError: Cannot convert argument to a ByteString because the character
 *   at index 32 has a value of 305 which is greater than 255
 *
 * The throw happens inside the response event, where the caller's try/catch
 * cannot reach it: it lands as an UNCAUGHT EXCEPTION in the main process, which
 * Electron shows as a raw JavaScript error box, and the await it was serving
 * never settles — a folder being dragged out stops filling in, forever.
 * Measured 2026-08-29 against filex's own server, which is being fixed to send
 * RFC 6266 headers; this side is fixed too, because the app also talks to
 * servers it did not ship.
 *
 * `net.request` hands back headers as a plain object and never validates them.
 *
 * `signal` aborts the request — before the answer or in the middle of its
 * body — so the drop's Stop ends the file in flight, not only the ones after
 * it. The listener goes with the response: one signal serves a whole folder
 * of requests.
 */
function get(
  server: Server,
  url: string,
  range?: string,
  signal?: AbortSignal,
  json?: unknown,
): Promise<Electron.IncomingMessage> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(new Error(CANCELLED));
      return;
    }
    const req = net.request({ method: json === undefined ? 'GET' : 'POST', url });
    req.setHeader('Authorization', `Bearer ${server.token}`);
    if (range) req.setHeader('Range', range);
    if (json !== undefined) req.setHeader('Content-Type', 'application/json');
    const onAbort = () => {
      req.abort();
      reject(new Error(CANCELLED));
    };
    signal?.addEventListener('abort', onAbort, { once: true });
    const settled = () => signal?.removeEventListener('abort', onAbort);
    req.on('response', (res) => {
      res.once('end', settled);
      res.once('error', settled);
      res.once('aborted', settled);
      resolve(res);
    });
    req.on('error', (e) => {
      settled();
      reject(e);
    });
    if (json !== undefined) req.write(JSON.stringify(json));
    req.end();
  });
}

/** Reads a whole response into a string — used for the JSON listings.
 *  ⚠ An aborted request ends its response with 'aborted', not with 'end' or
 *  'error' (Electron's IncomingMessage): without it a stopped listing never
 *  settles. */
function readAll(res: Electron.IncomingMessage): Promise<string> {
  return new Promise((resolve, reject) => {
    const chunks: Buffer[] = [];
    res.on('data', (c: Buffer) => chunks.push(c));
    res.on('end', () => resolve(Buffer.concat(chunks).toString('utf8')));
    res.on('error', (e: Error) => reject(e));
    res.on('aborted', () => reject(new Error(CANCELLED)));
  });
}

/** The answer to one question, or null: the server could not be reached. */
async function answerOf(
  server: Server,
  url: string,
  ms: number,
  signal: AbortSignal | undefined,
  opts: { range?: string; json?: unknown; body?: boolean },
): Promise<{ status: number; headers: Record<string, string | string[]>; body: string } | null> {
  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(), ms);
  const stop = signal ? AbortSignal.any([signal, ctrl.signal]) : ctrl.signal;
  try {
    const res = await get(server, url, opts.range, stop, opts.json);
    const body = opts.body ? await readAll(res) : '';
    // The body of a file is not wanted: the head has said it.
    if (!opts.body) {
      res.on('error', () => undefined);
      ctrl.abort();
    }
    return { status: res.statusCode, headers: res.headers, body };
  } catch (e) {
    if (signal?.aborted) throw new Error(CANCELLED);
    log('xfer', 'no answer', { url: new URL(url).pathname, why: String((e as Error)?.message ?? e) });
    return null;
  } finally {
    clearTimeout(timer);
  }
}

function first(v: string | string[] | undefined): string {
  return (Array.isArray(v) ? v[0] : v) ?? '';
}

async function askFile(server: Server, item: DragItem, signal?: AbortSignal): Promise<ServerSays> {
  // One byte of the download itself, so that it is the download's own rule
  // that answers: a listing shows files the person may not have.
  const a = await answerOf(server, fileUrl(server, item.path), FILE_ANSWER_MS, signal, { range: 'bytes=0-0' });
  if (!a) return { kind: 'away' };
  // An empty file has no first byte.
  const refused = a.status === 416 ? null : refusalOf(a.status);
  if (refused) return refused === 'away' ? { kind: 'away' } : { kind: 'refused', error: refused };
  const size = a.status === 200 ? first(a.headers['content-length']) : first(a.headers['content-range']).split('/')[1];
  const modified = Date.parse(first(a.headers['last-modified'])) / 1000;
  return {
    kind: 'there',
    version: {
      size: /^\d+$/.test(size ?? '') ? Number(size) : undefined,
      modified: Number.isFinite(modified) ? modified : undefined,
      ...finerVersion(first(a.headers['x-filex-version']), first(a.headers['x-filex-content'])),
    },
  };
}

async function askFolder(server: Server, item: DragItem, signal?: AbortSignal): Promise<ServerSays> {
  const a = await answerOf(server, serverUrl(server.serverUrl, '/api/files/archive/download').toString(), FOLDER_ANSWER_MS, signal, {
    json: { paths: [item.path], empty_folders: true },
    body: true,
  });
  if (!a) return { kind: 'away' };
  // 409 is "no file in it to pack": one from before `empty_folders`, or all of
  // it withheld. Only the folder's own listing tells an empty one from that.
  if (a.status === 409) return (await holdsNothing(server, item.path, signal)) ? { kind: 'there', version: {}, empty: true } : { kind: 'refused', error: 'no_access' };
  const refused = refusalOf(a.status);
  if (refused) return refused === 'away' ? { kind: 'away' } : { kind: 'refused', error: refused };
  const said = JSON.parse(a.body) as { url?: string; bytes?: number; signature?: string; withheld?: number };
  if (!said.url?.startsWith('/')) return { kind: 'refused', error: 'failed' };
  return { kind: 'there', version: { size: said.bytes, signature: said.signature }, url: said.url, withheld: said.withheld };
}

async function holdsNothing(server: Server, folder: string, signal?: AbortSignal): Promise<boolean> {
  const url = serverUrl(server.serverUrl, '/api/files/manager');
  url.searchParams.set('action', 'index');
  url.searchParams.set('path', folder);
  const a = await answerOf(server, url.toString(), FILE_ANSWER_MS, signal, { body: true });
  if (a?.status !== 200) return false;
  return ((JSON.parse(a.body) as { files?: unknown[] }).files ?? []).length === 0;
}

function fileUrl(server: Server, remote: string): string {
  const url = serverUrl(server.serverUrl, '/api/files/manager');
  url.searchParams.set('action', 'download');
  url.searchParams.set('path', remote);
  return url.toString();
}

/** The account's server, for a drag. */
export function dragRemote(server: Server): DragRemote {
  return {
    ask: (item, signal) => (item.type === 'dir' ? askFolder(server, item, signal) : askFile(server, item, signal)),
    async open(item, says, signal) {
      const archive = says.kind === 'there' ? says.url : undefined;
      const res = archive
        ? await get(server, serverUrl(server.serverUrl, archive).toString(), undefined, signal)
        : await get(server, fileUrl(server, item.path), WHOLE_FILE_RANGE, signal);
      const verdict = archive ? { ok: res.statusCode === 200 } : wholeFileVerdict(res.statusCode, res.headers['content-range']);
      if (!verdict.ok) {
        const refused = refusalOf(res.statusCode);
        throw new DragError(refused === 'away' ? 'unreachable' : (refused ?? 'failed'), `${item.path}: ${res.statusCode}`);
      }
      return res as unknown as NodeJS.ReadableStream;
    },
  };
}
