// What an upload declares about its bytes (packages/core lib/partDigest), and
// that a part the server found damaged is sent again.
import { afterEach, describe, expect, it, vi } from 'vitest';

import { declaredDigest, withDigest } from '@brftech/filex-core/src/lib/partDigest';
import { sendParts } from '@brftech/filex-core/src/lib/uploadParts';

const ABC = 'sha256:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad';

afterEach(() => vi.unstubAllGlobals());

describe('the declared digest', () => {
  it('is the SHA-256 of the bytes on the wire', async () => {
    expect(await declaredDigest(new Blob(['abc']))).toBe(ABC);
    expect(withDigest('/u/1', ABC)).toBe(`/u/1?hash=${ABC}`);
    expect(withDigest('/u/1?a=b', ABC)).toBe(`/u/1?a=b&hash=${ABC}`);
  });

  it('is left out where the browser has no Web Crypto (plain http)', async () => {
    vi.stubGlobal('crypto', {});
    expect(await declaredDigest(new Blob(['abc']))).toBe('');
    expect(withDigest('/u/1', '')).toBe('/u/1');
  });

  it('goes with every part, and a part refused as damaged is sent again', async () => {
    const seen: string[] = [];
    let first = true;
    await sendParts({
      total: 3,
      chunkSize: 3,
      acked: 0,
      read: async () => new Blob(['abc']),
      put: async (_blob, _start, end, digest) => {
        seen.push(digest);
        if (first) {
          first = false;
          throw Object.assign(new Error('damaged'), { status: 400 });
        }
        return end;
      },
      status: async () => ({ offset: 0 }),
      cancelled: () => false,
      onOffset: () => undefined,
      stalled: () => new Error('stalled'),
    });
    expect(seen).toEqual([ABC, ABC]);
  });
});

describe('a digest never holds an upload up', () => {
  const run = async (size: number, put: (start: number) => Promise<void>, reads: number[]) => {
    const bytes = new Uint8Array(size).map((_, i) => i % 251);
    const sent: Array<[number, string]> = [];
    await sendParts({
      total: size,
      chunkSize: 4,
      acked: 0,
      read: async (start, end) => {
        reads.push(start);
        return new Blob([bytes.slice(start, end)]);
      },
      put: async (_blob, start, end, digest) => {
        await put(start);
        sent.push([start, digest]);
        return end;
      },
      status: async () => ({ offset: 0 }),
      cancelled: () => false,
      onOffset: () => {},
      stalled: () => new Error('stalled'),
    });
    return sent;
  };

  it('the next part is read while one travels, and no further', async () => {
    const reads: number[] = [];
    const atPut: Record<number, number[]> = {};
    const sent = await run(14, async (start) => {
      await new Promise((r) => setTimeout(r, 5));
      atPut[start] = [...reads];
    }, reads);
    expect(atPut).toEqual({ 0: [0, 4], 4: [0, 4, 8], 8: [0, 4, 8, 12], 12: [0, 4, 8, 12] });
    expect(new Set(sent.map(([, d]) => d)).size).toBe(4);
    expect(sent.every(([, d]) => /^sha256:[0-9a-f]{64}$/.test(d))).toBe(true);
  });

  it('a page opened over plain http has no Web Crypto and uploads all the same', async () => {
    vi.stubGlobal('crypto', { getRandomValues: () => undefined });
    try {
      const reads: number[] = [];
      const sent = await run(10, async (start) => {
        await new Promise((r) => setTimeout(r, 5));
        expect(reads.at(-1), 'nothing to hash, nothing read ahead').toBe(start);
      }, reads);
      expect(sent).toEqual([[0, ''], [4, ''], [8, '']]);
    } finally {
      vi.unstubAllGlobals();
    }
  });
});
