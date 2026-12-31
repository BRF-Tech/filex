/**
 * mediaTracks - what a media file holds, read from its own header (GitHub
 * #145, task #384). Two questions the viewer cannot answer from the
 * `<video>` element alone:
 *
 *   - Does the file have a video track at all? (`hasVideoTrack`)
 *     A `.mp4` or `.webm` that holds only sound - a podcast, a voice memo,
 *     music - plays in the browser with no picture: `videoWidth` and
 *     `videoHeight` are 0, exactly as for a phone's HEVC video whose picture
 *     the browser cannot decode (Chromium drops a video stream it has no
 *     decoder for and plays the sound alone). The first is a working audio
 *     file, the second is the #145 report. `HTMLMediaElement.videoTracks`
 *     would tell them apart, but only Safari has it; so the container is
 *     asked: an ISO base media file (MP4, MOV, M4V, 3GP) names each track's
 *     kind in a `hdlr` box (`vide`, `soun`), a Matroska/WebM file in each
 *     TrackEntry's TrackType (1 video, 2 audio).
 *   - Can the file be fetched at all? (`probeSource`)
 *     A failed load and an unknown format raise the same media error
 *     (MEDIA_ERR_SRC_NOT_SUPPORTED): a 404, a 403 or a server error must not
 *     be reported as "this browser does not support its format".
 *
 * Bounded: a few small range requests (`READ_BUDGET`), never the whole file.
 * Every answer that cannot be read honestly is `null` - "not known" - and the
 * caller decides what that means; nothing is guessed from a name or a size.
 */

/** true / false, or null when it could not be told. */
export type TrackAnswer = boolean | null;

export interface MediaFetchOptions {
  /** The fetch to use (tests; a host with its own transport). */
  fetchImpl?: typeof fetch;
  /** Sent the way the viewer's other reads are (PreviewModal `authCredentials`). */
  credentials?: RequestCredentials;
  signal?: AbortSignal;
}

/** Bytes fetched per read. */
const CHUNK = 256 * 1024;
/** At most this many reads, and this many bytes, for one question. */
const READ_BUDGET = { requests: 6, bytes: 4 * 1024 * 1024 };

/** A file read in pieces: `read` answers the bytes at `offset` (fewer at the
 *  end of the file), or null when they cannot be had. */
interface ByteReader {
  size: number | null;
  read(offset: number, length: number): Promise<Uint8Array | null>;
}

function blobReader(blob: Blob): ByteReader {
  return {
    size: blob.size,
    async read(offset, length) {
      if (offset >= blob.size) return null;
      return new Uint8Array(await blob.slice(offset, Math.min(blob.size, offset + length)).arrayBuffer());
    },
  };
}

/** "bytes 0-262143/734003200" → 734003200. */
function totalOfRange(header: string | null): number | null {
  const m = header ? /\/(\d+)\s*$/.exec(header) : null;
  return m ? Number(m[1]) : null;
}

/** The first `limit` bytes of a body, without reading the rest; `whole`
 *  when the body ended within them (its size is then known). */
async function headOfBody(res: Response, limit: number): Promise<{ bytes: Uint8Array; whole: boolean }> {
  const reader = res.body?.getReader();
  if (!reader) {
    const all = new Uint8Array(await res.arrayBuffer());
    return { bytes: all.slice(0, limit), whole: all.length <= limit };
  }
  const parts: Uint8Array[] = [];
  let got = 0;
  let whole = false;
  while (got < limit) {
    const { done, value } = await reader.read();
    if (done || !value) {
      whole = true;
      break;
    }
    parts.push(value);
    got += value.length;
  }
  if (!whole) void reader.cancel().catch(() => {});
  const out = new Uint8Array(Math.min(got, limit));
  let at = 0;
  for (const p of parts) {
    const take = Math.min(p.length, out.length - at);
    out.set(p.subarray(0, take), at);
    at += take;
    if (at >= out.length) break;
  }
  return { bytes: out, whole: whole && got <= limit };
}

/**
 * A file at an address, read by range requests. A server that ignores
 * `Range` answers the whole file: its first bytes are kept and nothing past
 * them can be read.
 */
async function urlReader(src: string, opts: MediaFetchOptions): Promise<ByteReader | null> {
  const doFetch = opts.fetchImpl ?? globalThis.fetch.bind(globalThis);
  const chunks: Array<{ at: number; bytes: Uint8Array }> = [];
  let requests = 0;
  let spent = 0;
  let ranges = true;
  let size: number | null = null;

  async function fetchAt(offset: number, length: number): Promise<boolean> {
    if (!ranges || requests >= READ_BUDGET.requests || spent >= READ_BUDGET.bytes) return false;
    if (size !== null && offset >= size) return false;
    requests++;
    const want = Math.max(length, CHUNK);
    const res = await doFetch(src, {
      headers: { Range: `bytes=${offset}-${offset + want - 1}` },
      credentials: opts.credentials,
      signal: opts.signal,
    });
    if (res.status === 206) {
      size = totalOfRange(res.headers.get('Content-Range')) ?? size;
      const bytes = new Uint8Array(await res.arrayBuffer());
      spent += bytes.length;
      chunks.push({ at: offset, bytes });
      return true;
    }
    if (res.ok && offset === 0) {
      ranges = false;
      const len = Number(res.headers.get('Content-Length'));
      const { bytes, whole } = await headOfBody(res, want);
      size = whole ? bytes.length : Number.isFinite(len) && len > 0 ? len : null;
      spent += bytes.length;
      chunks.push({ at: 0, bytes });
      return true;
    }
    void res.body?.cancel().catch(() => {});
    return false;
  }

  function cached(offset: number, length: number): Uint8Array | null {
    for (const c of chunks) {
      const end = c.at + c.bytes.length;
      if (offset < c.at || offset >= end) continue;
      const wantEnd = offset + length;
      if (wantEnd <= end || (size !== null && end >= size)) return c.bytes.subarray(offset - c.at, Math.min(end, wantEnd) - c.at);
    }
    return null;
  }

  const reader: ByteReader = {
    get size() {
      return size;
    },
    async read(offset, length) {
      const hit = cached(offset, length);
      if (hit) return hit;
      if (!(await fetchAt(offset, length))) return null;
      return cached(offset, length);
    },
  };
  // The first read says whether the address answers at all.
  return (await reader.read(0, 8)) ? reader : null;
}

async function readerFor(src: string, opts: MediaFetchOptions): Promise<ByteReader | null> {
  if (src.startsWith('blob:') || src.startsWith('data:')) {
    const doFetch = opts.fetchImpl ?? globalThis.fetch.bind(globalThis);
    const res = await doFetch(src, { signal: opts.signal });
    return res.ok ? blobReader(await res.blob()) : null;
  }
  return urlReader(src, opts);
}

// ---- ISO base media (MP4, MOV, M4V, 3GP) ----

const ascii = (b: Uint8Array, at: number, n: number) => String.fromCharCode(...b.subarray(at, at + n));
const u32 = (b: Uint8Array, at: number) => ((b[at]! << 24) >>> 0) + (b[at + 1]! << 16) + (b[at + 2]! << 8) + b[at + 3]!;

/** The box types an ISO file can begin with. */
const ISO_FIRST = new Set(['ftyp', 'moov', 'mdat', 'free', 'skip', 'wide', 'pnot', 'uuid']);

interface Box {
  type: string;
  /** Where its content starts and ends (`end` null: to the end of the file). */
  body: number;
  end: number | null;
}

async function boxAt(r: ByteReader, offset: number): Promise<Box | null> {
  const h = await r.read(offset, 16);
  if (!h || h.length < 8) return null;
  const size32 = u32(h, 0);
  const type = ascii(h, 4, 4);
  if (size32 === 1) {
    if (h.length < 16) return null;
    const size = u32(h, 8) * 2 ** 32 + u32(h, 12);
    return size >= 16 ? { type, body: offset + 16, end: offset + size } : null;
  }
  if (size32 === 0) return { type, body: offset + 8, end: r.size };
  return size32 >= 8 ? { type, body: offset + 8, end: offset + size32 } : null;
}

/** The boxes inside [start, end); `false` from `visit` stops the walk. */
async function eachBox(r: ByteReader, start: number, end: number, visit: (b: Box) => Promise<boolean>): Promise<boolean> {
  let offset = start;
  for (let n = 0; offset + 8 <= end && n < 4096; n++) {
    const box = await boxAt(r, offset);
    if (!box || box.end === null || box.end > end) return false;
    if (!(await visit(box))) return true;
    offset = box.end;
  }
  return offset >= end || offset + 8 > end;
}

async function isoHasVideo(r: ByteReader, first: Uint8Array): Promise<TrackAnswer> {
  if (first.length < 8 || !ISO_FIRST.has(ascii(first, 4, 4))) return null;
  // The top level, to the movie box: after the media data in a file a phone
  // wrote (its offset is the data's end), first in one made for the web.
  let offset = 0;
  for (let n = 0; n < 64; n++) {
    if (r.size !== null && offset >= r.size) return null;
    const box = await boxAt(r, offset);
    if (!box) return null;
    if (box.type === 'moov') return moovHasVideo(r, box);
    if (box.end === null) return null;
    offset = box.end;
  }
  return null;
}

async function moovHasVideo(r: ByteReader, moov: Box): Promise<TrackAnswer> {
  if (moov.end === null) return null;
  let video = false;
  let complete = true;
  const inside = async (box: Box, kinds: string[], visit: (b: Box) => Promise<boolean>) => {
    if (box.end === null) {
      complete = false;
      return;
    }
    if (!(await eachBox(r, box.body, box.end, async (b) => (kinds.includes(b.type) ? visit(b) : true)))) complete = false;
  };
  await inside(moov, ['trak'], async (trak) => {
    await inside(trak, ['mdia'], async (mdia) => {
      await inside(mdia, ['hdlr'], async (hdlr) => {
        // version + flags (4), pre_defined (4), handler_type (4)
        const h = await r.read(hdlr.body, 12);
        if (!h || h.length < 12) complete = false;
        else if (ascii(h, 8, 4) === 'vide') video = true;
        return false;
      });
      return false;
    });
    return !video;
  });
  if (video) return true;
  return complete ? false : null;
}

// ---- Matroska / WebM ----

const EBML_MAGIC = [0x1a, 0x45, 0xdf, 0xa3];
const MKV = { segment: 0x18538067, tracks: 0x1654ae6b, cluster: 0x1f43b675, trackEntry: 0xae, trackType: 0x83, codecId: 0x86 };

/** One EBML variable-size integer at `at`: its length in bytes, its value
 *  with the length marker (an element id) and without it (a size; null for
 *  "unknown size"). */
function vint(b: Uint8Array, at: number): { len: number; id: number; value: number | null } | null {
  const first = b[at];
  if (first === undefined || first === 0) return null;
  let len = 1;
  while (len <= 8 && !(first & (0x80 >> (len - 1)))) len++;
  if (len > 8 || at + len > b.length) return null;
  let id = first;
  let value = first & (0xff >> len);
  let allOnes = value === 0xff >> len;
  for (let i = 1; i < len; i++) {
    id = id * 256 + b[at + i]!;
    value = value * 256 + b[at + i]!;
    if (b[at + i] !== 0xff) allOnes = false;
  }
  return { len, id, value: allOnes ? null : value };
}

/** One element at `at`: its id, where its content starts, and its size
 *  (null: "unknown size", running to the end of its parent). */
function element(b: Uint8Array, at: number): { id: number; body: number; size: number | null } | null {
  const id = vint(b, at);
  const size = id ? vint(b, at + id.len) : null;
  if (!id || !size) return null;
  return { id: id.id, body: at + id.len + size.len, size: size.value };
}

function readUint(b: Uint8Array, at: number, len: number): number {
  let v = 0;
  for (let i = 0; i < len; i++) v = v * 256 + (b[at + i] ?? 0);
  return v;
}

/** A TrackEntry's content says video: TrackType 1, or a `V_` codec id. */
function entryIsVideo(b: Uint8Array, start: number, end: number): boolean {
  let at = start;
  while (at < end) {
    const e = element(b, at);
    if (!e || e.size === null) return false;
    if (e.id === MKV.trackType && readUint(b, e.body, e.size) === 1) return true;
    if (e.id === MKV.codecId && ascii(b, e.body, 2) === 'V_') return true;
    at = e.body + e.size;
  }
  return false;
}

/** The Tracks element's entries, within [start, end): true when one is
 *  video, false when every entry was read and none is, else null. */
function tracksHaveVideo(b: Uint8Array, start: number, end: number): TrackAnswer {
  let at = start;
  let complete = true;
  while (at < end) {
    const e = element(b, at);
    if (!e || e.size === null || e.body + e.size > end) {
      complete = false;
      break;
    }
    if (e.id === MKV.trackEntry && entryIsVideo(b, e.body, e.body + e.size)) return true;
    at = e.body + e.size;
  }
  return complete ? false : null;
}

/** A Matroska/WebM file's first bytes: does it have a video track? */
function mkvHasVideo(b: Uint8Array): TrackAnswer {
  if (!EBML_MAGIC.every((x, i) => b[i] === x)) return null;
  // The top level: the EBML header, then the Segment that holds everything.
  let at = 0;
  let segment = -1;
  while (at < b.length) {
    const e = element(b, at);
    if (!e) return null;
    if (e.id === MKV.segment) {
      segment = e.body;
      break;
    }
    if (e.size === null) return null;
    at = e.body + e.size;
  }
  if (segment < 0) return null;
  // The Segment's children, to its Tracks: a writer puts them before the
  // first Cluster of media, and a file that does not cannot be read here.
  at = segment;
  while (at < b.length) {
    const e = element(b, at);
    if (!e || e.id === MKV.cluster || e.size === null) return null;
    const end = e.body + e.size;
    if (e.id === MKV.tracks) {
      if (end <= b.length) return tracksHaveVideo(b, e.body, end);
      // Cut off by the read: only a video entry already seen is an answer.
      return tracksHaveVideo(b, e.body, b.length) === true ? true : null;
    }
    at = end;
  }
  return null;
}

/**
 * Whether the media file at `src` has a video track: true, false, or null
 * when the container is not one this reads, or its header could not be had.
 */
export async function hasVideoTrack(src: string, opts: MediaFetchOptions = {}): Promise<TrackAnswer> {
  try {
    const r = await readerFor(src, opts);
    if (!r) return null;
    const first = await r.read(0, CHUNK);
    if (!first) return null;
    if (EBML_MAGIC.every((x, i) => first[i] === x)) return mkvHasVideo(first);
    return await isoHasVideo(r, first);
  } catch {
    return null;
  }
}

export type SourceProbe =
  /** The address answers with the file: what failed is the browser's decoding. */
  | { kind: 'ok' }
  /** The server answered with an error status; `body` is what it said. */
  | { kind: 'server'; status: number; body?: string }
  /** No connection (the browser says it is offline). */
  | { kind: 'network' }
  /** Not known: the request itself failed, and that can be a refused
   *  cross-origin read as much as a dropped connection. */
  | { kind: 'unknown' };

/**
 * Ask the address for its first byte, the way the `<video>` asked for the
 * file: does it answer? Tells a failed load (404, 403, 5xx, offline) apart
 * from a format the browser does not support - both reach the page as the
 * same media error.
 */
export async function probeSource(src: string, opts: MediaFetchOptions = {}): Promise<SourceProbe> {
  const doFetch = opts.fetchImpl ?? globalThis.fetch.bind(globalThis);
  const local = src.startsWith('blob:') || src.startsWith('data:');
  try {
    const res = await doFetch(src, {
      headers: local ? undefined : { Range: 'bytes=0-0' },
      credentials: local ? undefined : opts.credentials,
      signal: opts.signal,
    });
    if (res.ok) {
      void res.body?.cancel().catch(() => {});
      return { kind: 'ok' };
    }
    const body = await res.text().catch(() => '');
    return { kind: 'server', status: res.status, ...(body ? { body } : {}) };
  } catch {
    if (typeof navigator !== 'undefined' && navigator.onLine === false) return { kind: 'network' };
    return { kind: 'unknown' };
  }
}
