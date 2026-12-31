// lib/mediaTracks and the verdict rules of lib/videoPlayability (task #384).
//
// ⚠ Two answers the <video> element cannot give on its own:
//   - a file with sound and NO video track (an .mp4 of music) has a picture
//     size of 0 x 0 exactly like a phone's HEVC video whose picture Chromium
//     dropped. The first is an audio file that works; the second is #145.
//     The container's own header says which (`hasVideoTrack`).
//   - a 404 and an unknown format raise the same MEDIA_ERR_SRC_NOT_SUPPORTED:
//     the address is asked (`probeSource`) before the format is blamed.
import { afterEach, describe, expect, it, vi } from 'vitest';

import { hasVideoTrack, probeSource } from '@brftech/filex-core/src/lib/mediaTracks';
import { errorVerdict, pictureVerdict, readMediaError } from '@brftech/filex-core/src/lib/videoPlayability';

const enc = (s: string) => new TextEncoder().encode(s);

function concat(...parts: Uint8Array[]): Uint8Array {
  const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0));
  let at = 0;
  for (const p of parts) {
    out.set(p, at);
    at += p.length;
  }
  return out;
}

function box(type: string, ...parts: Uint8Array[]): Uint8Array {
  const body = concat(...parts);
  const out = new Uint8Array(8 + body.length);
  new DataView(out.buffer).setUint32(0, out.length);
  out.set(enc(type), 4);
  out.set(body, 8);
  return out;
}

const trak = (kind: string, sampleTable = 0) =>
  box(
    'trak',
    box('tkhd', new Uint8Array(84)),
    box('mdia', box('mdhd', new Uint8Array(24)), box('hdlr', new Uint8Array(8), enc(kind), new Uint8Array(13)), box('minf', new Uint8Array(sampleTable))),
  );
const ftyp = box('ftyp', enc('qt  '), new Uint8Array(4), enc('qt  '));
const moov = (...traks: Uint8Array[]) => box('moov', box('mvhd', new Uint8Array(100)), ...traks);

/** A web-made file: the movie box first. */
const fastStart = (...kinds: string[]) => concat(ftyp, moov(...kinds.map((k) => trak(k))), box('mdat', new Uint8Array(1024)));
/** A file as a phone writes it: 3 MB of media, the movie box after it. */
const phoneMade = (...kinds: string[]) => concat(ftyp, box('mdat', new Uint8Array(3 * 1024 * 1024)), moov(...kinds.map((k) => trak(k))));

/** A server answering byte ranges of `bytes`, counting what it was asked. */
function rangeServer(bytes: Uint8Array) {
  const asked: string[] = [];
  const fetchImpl = vi.fn(async (_url: unknown, init?: RequestInit) => {
    const range = new Headers(init?.headers).get('Range');
    asked.push(range ?? 'all');
    const m = range ? /bytes=(\d+)-(\d+)/.exec(range) : null;
    if (!m) return new Response(bytes, { status: 200 });
    const from = Number(m[1]);
    const to = Math.min(Number(m[2]), bytes.length - 1);
    return new Response(bytes.slice(from, to + 1), { status: 206, headers: { 'Content-Range': `bytes ${from}-${to}/${bytes.length}` } });
  });
  return { fetchImpl: fetchImpl as unknown as typeof fetch, asked };
}

/** A server that ignores Range and sends the whole file. */
function wholeServer(bytes: Uint8Array) {
  return vi.fn(async () => new Response(bytes, { status: 200, headers: { 'Content-Length': String(bytes.length) } })) as unknown as typeof fetch;
}

// ---- Matroska / WebM ----
function vintSize(n: number): Uint8Array {
  return n < 0x7f ? Uint8Array.of(0x80 | n) : Uint8Array.of(0x40 | (n >> 8), n & 0xff);
}
function el(id: number[], ...parts: Uint8Array[]): Uint8Array {
  const body = concat(...parts);
  return concat(Uint8Array.from(id), vintSize(body.length), body);
}
const ebmlHeader = el([0x1a, 0x45, 0xdf, 0xa3], el([0x42, 0x82], enc('webm')));
const trackEntry = (type: number, codec: string) => el([0xae], el([0xd7], Uint8Array.of(1)), el([0x83], Uint8Array.of(type)), el([0x86], enc(codec)));
/** A WebM file: its Segment of unknown size (as a recorder writes it), the
 *  tracks, then a cluster of media. */
const webm = (...entries: Uint8Array[]) =>
  concat(
    ebmlHeader,
    Uint8Array.of(0x18, 0x53, 0x80, 0x67, 0x01, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff),
    el([0x15, 0x49, 0xa9, 0x66], el([0x2a, 0xd7, 0xb1], Uint8Array.of(0x0f, 0x42, 0x40))),
    el([0x16, 0x54, 0xae, 0x6b], ...entries),
    el([0x1f, 0x43, 0xb6, 0x75], new Uint8Array(32)),
  );

describe('hasVideoTrack: an MP4 or a MOV', () => {
  it('a file made for the web, its movie box first', async () => {
    expect(await hasVideoTrack('/f', rangeServer(fastStart('soun')))).toBe(false);
    expect(await hasVideoTrack('/f', rangeServer(fastStart('vide', 'soun')))).toBe(true);
    expect(await hasVideoTrack('/f', rangeServer(fastStart('soun', 'vide'))), 'the video track second').toBe(true);
  });

  it('a file a phone wrote: the movie box after the media, read by range at its offset', async () => {
    const audio = rangeServer(phoneMade('soun'));
    expect(await hasVideoTrack('/f', audio)).toBe(false);
    const film = rangeServer(phoneMade('vide', 'soun'));
    expect(await hasVideoTrack('/f', film)).toBe(true);
    const moovAt = ftyp.length + 8 + 3 * 1024 * 1024;
    expect(film.asked.some((r) => r.startsWith(`bytes=${moovAt}-`)), `asked: ${film.asked.join(', ')}`).toBe(true);
    expect(film.asked.length, 'a few small reads, never the file').toBeLessThanOrEqual(6);
  });

  it('a server that ignores Range: what its first bytes say, and nothing guessed past them', async () => {
    expect(await hasVideoTrack('/f', { fetchImpl: wholeServer(fastStart('soun')) })).toBe(false);
    expect(await hasVideoTrack('/f', { fetchImpl: wholeServer(phoneMade('soun')) })).toBeNull();
  });

  it('a blob: address is read from the blob', async () => {
    const fetchImpl = vi.fn(async () => new Response(phoneMade('soun'))) as unknown as typeof fetch;
    expect(await hasVideoTrack('blob:local/film', { fetchImpl })).toBe(false);
  });

  it('not a container this reads, or no answer: null', async () => {
    expect(await hasVideoTrack('/f', rangeServer(enc('{"error":"nope"}')))).toBeNull();
    const failing = vi.fn(async () => new Response('gone', { status: 404 })) as unknown as typeof fetch;
    expect(await hasVideoTrack('/f', { fetchImpl: failing })).toBeNull();
    const down = vi.fn(async () => Promise.reject(new TypeError('Failed to fetch'))) as unknown as typeof fetch;
    expect(await hasVideoTrack('/f', { fetchImpl: down })).toBeNull();
  });
});

describe('hasVideoTrack: a WebM or an MKV', () => {
  it('reads the track types', async () => {
    expect(await hasVideoTrack('/f', rangeServer(webm(trackEntry(2, 'A_OPUS'))))).toBe(false);
    expect(await hasVideoTrack('/f', rangeServer(webm(trackEntry(1, 'V_VP9'), trackEntry(2, 'A_OPUS'))))).toBe(true);
  });

  it('a cut-off track list answers only what it has seen', async () => {
    const file = webm(trackEntry(2, 'A_OPUS'), trackEntry(2, 'A_VORBIS'));
    const cut = file.slice(0, file.length - 40);
    expect(await hasVideoTrack('/f', { fetchImpl: wholeServer(cut) })).toBeNull();
  });
});

describe('probeSource', () => {
  const answer = (res: Response | Error) =>
    vi.fn(async () => (res instanceof Error ? Promise.reject(res) : res)) as unknown as typeof fetch;

  afterEach(() => {
    delete (navigator as unknown as { onLine?: unknown }).onLine;
  });

  it('asks for one byte, and tells a server error from a working address', async () => {
    const ok = rangeServer(fastStart('vide'));
    expect(await probeSource('/f', ok)).toEqual({ kind: 'ok' });
    expect(ok.asked).toEqual(['bytes=0-0']);
    expect(await probeSource('/f', { fetchImpl: answer(new Response('', { status: 404 })) })).toEqual({ kind: 'server', status: 404 });
    expect(await probeSource('/f', { fetchImpl: answer(new Response('', { status: 500 })) })).toEqual({ kind: 'server', status: 500 });
    // What the server said comes along: the viewer shows its sentence.
    const refused = await probeSource('/f', { fetchImpl: answer(new Response('{"message":"m"}', { status: 503 })) });
    expect(refused).toEqual({ kind: 'server', status: 503, body: '{"message":"m"}' });
    expect(errorVerdict(refused)).toEqual({ load: { reason: 'server', status: 503, body: '{"message":"m"}' } });
  });

  it('a failed request is the connection only when the browser is offline', async () => {
    expect(await probeSource('/f', { fetchImpl: answer(new TypeError('Failed to fetch')) })).toEqual({ kind: 'unknown' });
    Object.defineProperty(navigator, 'onLine', { configurable: true, get: () => false });
    expect(await probeSource('/f', { fetchImpl: answer(new TypeError('Failed to fetch')) })).toEqual({ kind: 'network' });
  });
});

describe('the verdicts', () => {
  it('reads a media error', () => {
    expect(readMediaError(1)).toBeNull();
    expect(readMediaError(2)).toEqual({ load: { reason: 'network' } });
    expect(readMediaError(3)).toEqual({ verdict: 'codec' });
    expect(readMediaError(4)).toEqual({ probe: true });
  });

  it('an unknown format only once the address answered', () => {
    expect(errorVerdict({ kind: 'ok' })).toEqual({ verdict: 'format' });
    expect(errorVerdict({ kind: 'unknown' })).toEqual({ verdict: 'format' });
    expect(errorVerdict({ kind: 'server', status: 403 })).toEqual({ load: { reason: 'server', status: 403 } });
    expect(errorVerdict({ kind: 'network' })).toEqual({ load: { reason: 'network' } });
  });

  it('no picture: sound, the codec, or not known', () => {
    expect(pictureVerdict(0, null)).toBe('audio');
    expect(pictureVerdict(1, null)).toBe('no-picture');
    expect(pictureVerdict(null, false)).toBe('audio');
    expect(pictureVerdict(null, true)).toBe('no-picture');
    expect(pictureVerdict(null, null)).toBe('sound-only');
    expect(pictureVerdict(0, true), 'the browser’s own list comes first').toBe('audio');
  });
});
