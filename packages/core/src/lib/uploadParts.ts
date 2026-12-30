/**
 * The part loop of the staged protocol (docs/UPLOADS.md): a file sent as
 * numbered parts, each acknowledged by the server with the offset it now
 * holds.
 *
 * ⚠⚠ ONE loop, two callers: a signed-in upload (composables/useUploadChunked)
 * and a file request's upload in parts (composables/usePublicLink
 * `usePublicRequest`, task #538). The rules that make a part loop survive a
 * real network live here once:
 *
 *  - **The offset comes from the server.** After a failed part the loop asks
 *    where the file stands before it sends again: a part can fail after its
 *    bytes landed (the answer was lost), and re-sending is merely slow while
 *    assuming success is wrong.
 *  - **Retried, but not for ever.** A dropped body (400 SHORT_CHUNK), one that
 *    arrived damaged (400 CHECKSUM_MISMATCH), a
 *    conflict (409) and a server's 5xx are tried again, four times with a
 *    growing pause; a refusal (403, 404, 413) will not become true by being
 *    repeated, and ends the upload.
 *  - **Two parts in memory, never more.** Safari can receive the whole
 *    response yet never finish a PUT whose body is a disk-backed File slice,
 *    so each part is read into memory once per retry group (`read`). The part
 *    after it is read and hashed while it travels, so that a digest never
 *    holds the upload up; where no digest is made, one part at a time.
 */
import { noteRequestFailed, noteRequestSucceeded } from './connection';
import { networkFailure, requestFailure, wordsIn } from './errorWords';
import { canDigest, declaredDigest } from './partDigest';

/** What a part's answer says. */
export interface PartAnswer {
  /** The first byte the server does not hold yet: where the next part starts. */
  offset: number;
  /** When the server sweeps the upload if nothing more arrives (RFC 3339). */
  expires_at?: string | null;
}

export interface PartLoop {
  /** The file's size. */
  total: number;
  /** The part size the server handed out. */
  chunkSize: number;
  /** Where the server's offset stands when the loop starts (a resume: not 0). */
  acked: number;
  /** The bytes [start, end) of the file, as one part's body. */
  read(start: number, end: number): Promise<Blob>;
  /** Sends one part; resolves with the offset the server answered. `digest`
   *  is what to declare about its bytes (lib/partDigest `withDigest`). */
  put(blob: Blob, start: number, end: number, digest: string): Promise<number>;
  /** Where the file stands on the server now. */
  status(): Promise<{ offset?: number }>;
  /** True once the person gave up: the loop stops with an AbortError. */
  cancelled(): boolean;
  /**
   * The server's offset moved: a part was acknowledged (`sent`), or a re-read
   * found it elsewhere than the loop thought (a part that landed with its
   * answer lost, or a grid that moved).
   */
  onOffset(acked: number, sent: boolean): void;
  /** The error for a part the server took without moving its offset. */
  stalled(): Error;
}

const MAX_ATTEMPTS = 4;

function abortIf(cancelled: () => boolean): void {
  if (cancelled()) throw new DOMException('Aborted by user', 'AbortError');
}

function sleep(ms: number): Promise<void> {
  return new Promise((r) => setTimeout(r, ms));
}

/** A part ready to send: its bytes, and what to declare about them. */
interface ReadyPart {
  start: number;
  bytes: Promise<{ blob: Blob; digest: string }>;
}

function getReady(o: PartLoop, start: number): ReadyPart {
  const bytes = o
    .read(start, Math.min(start + o.chunkSize, o.total))
    .then(async (blob) => ({ blob, digest: await declaredDigest(blob) }));
  // Its failure is heard when its turn comes (or never, if the upload ended).
  bytes.catch(() => undefined);
  return { start, bytes };
}

/** Sends every part from `acked` to the end; resolves with the final offset. */
export async function sendParts(o: PartLoop): Promise<number> {
  let acked = o.acked;
  let ahead: ReadyPart | null = null;
  while (acked < o.total) {
    abortIf(o.cancelled);
    const end = Math.min(acked + o.chunkSize, o.total);
    if (ahead && ahead.start !== acked) {
      // The grid moved. A source is read by one call at a time.
      await ahead.bytes.catch(() => undefined);
      ahead = null;
    }
    const { blob, digest } = await (ahead ?? getReady(o, acked)).bytes;
    abortIf(o.cancelled);
    // Without a digest to make there is nothing to do beside the transfer.
    ahead = end < o.total && canDigest() ? getReady(o, end) : null;

    let next = -1;
    let lastErr: Error | null = null;
    for (let attempt = 0; attempt < MAX_ATTEMPTS; attempt++) {
      if (attempt > 0) {
        await sleep(300 * attempt + Math.floor(Math.random() * 150));
        abortIf(o.cancelled);
        // Re-ask before re-sending: the previous attempt may have landed and
        // lost only its answer.
        try {
          const st = await o.status();
          if ((st.offset ?? 0) >= end) {
            next = st.offset ?? end;
            break;
          }
          if ((st.offset ?? 0) !== acked) {
            acked = st.offset ?? acked;
            o.onOffset(acked, false);
            next = -2; // the grid moved: read the part again
            break;
          }
        } catch {
          /* keep retrying the part itself */
        }
      }
      try {
        abortIf(o.cancelled);
        next = await o.put(blob, acked, end, digest);
        break;
      } catch (err) {
        const e = err instanceof Error ? err : new Error(String(err));
        if (o.cancelled() || e.name === 'AbortError') throw e;
        const st = (e as Error & { status?: number }).status;
        // 403/404/413 will not become true by repeating them; a dropped body
        // (400 SHORT_CHUNK) or a transient 5xx will.
        if (st && st !== 400 && st !== 409 && st < 500) throw e;
        lastErr = e;
      }
    }
    if (next === -2) continue;
    if (next < 0) throw lastErr ?? new Error('chunk upload failed');
    // Said, not "upload stalled at byte 8388608": the row is read by a
    // person, and the byte count is only for whoever is debugging.
    if (next <= acked) {
      console.warn('[filex] upload stalled at byte', acked);
      throw o.stalled();
    }
    acked = next;
    o.onOffset(acked, true);
  }
  return acked;
}

export interface PartPut {
  url: string;
  /** Every header of the PUT: Content-Range and Content-Type included. */
  headers: Record<string, string>;
  withCredentials: boolean;
  blob: Blob;
  /** The part's end, the offset assumed when a 2xx cannot be read. */
  end: number;
  /** The language a failure is said in. */
  locale: string;
  /** The part's bytes handed to the network so far. */
  onSent?: (loaded: number) => void;
  /** The request in flight (to abort it), and null once it is over. */
  onRequest?: (xhr: XMLHttpRequest | null) => void;
}

/**
 * One part, over XHR because `fetch` cannot report upload progress. It fails
 * on inactivity, not on duration: a slow part that keeps moving survives, and
 * a stalled success is reconciled by the loop's re-read of the offset.
 */
export function putPart(o: PartPut): Promise<PartAnswer> {
  return new Promise<PartAnswer>((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    const IDLE_MS = 120_000;
    let idleTimer: ReturnType<typeof setTimeout>;
    let sent = 0;
    let received = 0;
    const cleanup = () => {
      clearTimeout(idleTimer);
      o.onRequest?.(null);
      xhr.onload = xhr.onerror = xhr.onabort = xhr.onprogress = null;
      xhr.upload.onprogress = null;
    };
    const touch = () => {
      clearTimeout(idleTimer);
      idleTimer = setTimeout(() => {
        cleanup();
        xhr.abort();
        reject(new Error(wordsIn(o.locale)('err.upload_stalled')));
      }, IDLE_MS);
    };
    o.onRequest?.(xhr);
    xhr.open('PUT', o.url);
    for (const [k, v] of Object.entries(o.headers)) xhr.setRequestHeader(k, v);
    xhr.withCredentials = o.withCredentials;
    xhr.upload.onprogress = (ev) => {
      if (ev.loaded > sent) {
        sent = ev.loaded;
        touch();
      }
      if (ev.lengthComputable) o.onSent?.(ev.loaded);
    };
    xhr.onprogress = (ev) => {
      if (ev.loaded > received) {
        received = ev.loaded;
        touch();
      }
    };
    xhr.onload = () => {
      cleanup();
      noteRequestSucceeded();
      if (xhr.status >= 200 && xhr.status < 300) {
        try {
          const body = JSON.parse(xhr.responseText) as Partial<PartAnswer>;
          resolve({ offset: body.offset ?? o.end, expires_at: body.expires_at });
        } catch {
          // A 2xx we cannot parse still means the bytes landed; the offset is
          // re-read from the server rather than guessed.
          resolve({ offset: o.end });
        }
        return;
      }
      // Said (lib/errorWords): the upload row used to read
      // "chunk 0-8388607 → 500". Status and body still ride along.
      reject(requestFailure(xhr.status, xhr.responseText || '', o.locale));
    };
    xhr.onerror = () => {
      cleanup();
      noteRequestFailed('action');
      reject(networkFailure(o.locale));
    };
    xhr.onabort = () => {
      cleanup();
      reject(new DOMException('Aborted', 'AbortError'));
    };
    touch();
    try {
      xhr.send(o.blob);
    } catch (err) {
      cleanup();
      reject(err);
    }
  });
}
