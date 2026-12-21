// A file request's drop larger than one part goes up IN PARTS (task #538,
// GitHub #196): the page sent every drop as one request, and a proxy in front
// that caps a request body (Cloudflare's 100 MB) refused a larger one with 413
// before filex saw a byte.
//
// Asserted on bytes and requests, against a real implementation of the part
// rules (tests/upload/stagedServer): no request larger than a part, every byte
// of every file arrived once, ONE submission (one begin, one finish), and a
// drop no larger than a part still goes whole, as before.
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { flushPromises } from '@vue/test-utils';

import { usePublicRequest } from '@brftech/filex-core/src/composables/usePublicLink';
import { FakeStagedServer, installXHR } from '../upload/stagedServer';

const CHUNK = 4096;
const BASE = 'https://filex.test';

function pattern(n: number, seed = 7): Uint8Array {
  const b = new Uint8Array(n);
  for (let i = 0; i < n; i++) b[i] = (i * 31 + seed) & 0xff;
  return b;
}

/** The public surface of a file request, over the fake staged server. */
class FakeDropLink {
  calls: string[] = [];
  /** The begin's body, as the page sent it. */
  begun: { files: Array<{ name: string; size: number }>; uploader_name?: string } | null = null;
  beginHeaders: Record<string, string> = {};
  /** Whole drops (POST /upload) the page sent. */
  whole = 0;
  ids: string[] = [];
  chunkSize: number | undefined = CHUNK;
  /** How the next begin / finish answers, when not as a server that takes it. */
  beginAnswer: { status: number; body: unknown } | null = null;
  finishAnswer: { status: number; body: unknown } | 'network' | null = null;

  constructor(public server: FakeStagedServer) {}

  fetch = (async (input: RequestInfo | URL, init: RequestInit = {}) => {
    const url = String(input).replace(BASE, '');
    const method = (init.method ?? 'GET').toUpperCase();
    this.calls.push(`${method} ${url}`);
    const json = (status: number, body: unknown) =>
      new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
    if (url === '/api/public/d/tok' && method === 'GET') {
      return json(200, {
        kind: 'drop',
        unlocked: true,
        folder: 'inbox',
        uploads_left: null,
        limits: { max_files: 20, max_file_size_mb: 500, allowed_ext: [], ask_name: true, name_max: 40, chunk_size: this.chunkSize },
      });
    }
    if (url === '/api/public/d/tok/upload/begin' && method === 'POST') {
      this.begun = JSON.parse(String(init.body));
      this.beginHeaders = { ...(init.headers as Record<string, string>) };
      if (this.beginAnswer) return json(this.beginAnswer.status, this.beginAnswer.body);
      const files = [];
      for (const f of this.begun!.files) {
        const r = (await this.server.json(`${BASE}/api/files/upload/begin`, {
          method: 'POST',
          body: JSON.stringify({ path: 'drop', name: f.name, size: f.size, chunk_size: CHUNK }),
        })) as { id: string; chunk_size: number };
        this.ids.push(r.id);
        files.push({ id: r.id, size: f.size, chunk_size: r.chunk_size });
      }
      return json(200, { batch: 'b-1', files, expires_at: new Date(Date.now() + 3_600_000).toISOString() });
    }
    const finish = url.match(/^\/api\/public\/d\/tok\/upload\/([^/]+)\/finish$/);
    if (finish && method === 'POST') {
      if (this.finishAnswer === 'network') throw new TypeError('Failed to fetch');
      if (this.finishAnswer) return json(this.finishAnswer.status, this.finishAnswer.body);
      for (const id of this.ids) {
        const s = this.server.sessions.get(id)!;
        if (!this.server.complete(s)) return json(409, { error: 'incomplete', id, message: 'not all there' });
      }
      return json(200, { ok: true, count: this.ids.length, folder: '2026-12-21_101010_ada' });
    }
    const one = url.match(/^\/api\/public\/d\/tok\/upload\/([^/]+)$/);
    if (one) {
      try {
        return json(200, await this.server.json(`${BASE}/api/files/upload/${one[1]}`, { method }));
      } catch (e) {
        return json((e as { status?: number }).status ?? 500, { error: 'not_found', message: 'gone' });
      }
    }
    if (url === '/api/public/d/tok/upload' && method === 'POST') {
      this.whole++;
      return json(200, { ok: true, count: 1, folder: 'x' });
    }
    return json(404, { error: 'not_found' });
  }) as typeof fetch;
}

function request(link: FakeDropLink) {
  return usePublicRequest('tok', {
    base: BASE,
    locale: () => 'en',
    errorText: () => 'Could not be sent',
    unansweredText: () => 'UNANSWERED',
    fetchImpl: link.fetch,
  });
}

let server: FakeStagedServer;
let restoreXHR: () => void;
let link: FakeDropLink;
/** Every part body that reached the server, by Content-Range. */
let ranges: string[];

beforeEach(() => {
  server = new FakeStagedServer();
  link = new FakeDropLink(server);
  ranges = [];
  const put = server.putChunk.bind(server);
  server.putChunk = (id, range, body) => {
    ranges.push(`${id} ${range}`);
    return put(id, range, body);
  };
  restoreXHR = installXHR(server);
});

afterEach(() => restoreXHR());

describe('a file request drop larger than one part', () => {
  it('goes up in parts no larger than one, every byte once, as ONE submission', async () => {
    const big = pattern(10 * CHUNK + 123);
    const small = pattern(300, 3);
    const d = request(link);
    await d.load();
    await d.upload([new File([big], 'video.mp4'), new File([small], 'note.txt')], { name: 'Ayşe' });
    await flushPromises();

    expect(d.uploads.value.map((u) => u.state)).toEqual(['done', 'done']);
    expect(link.whole, 'never sent whole').toBe(0);
    expect(link.begun).toEqual({
      files: [
        { name: 'video.mp4', size: big.length },
        { name: 'note.txt', size: small.length },
      ],
      uploader_name: 'Ayşe',
    });
    expect(link.calls.filter((c) => c.endsWith('/upload/begin'))).toHaveLength(1);
    expect(link.calls.filter((c) => c.endsWith('/finish'))).toHaveLength(1);
    expect(Math.max(...server.putBytes)).toBeLessThanOrEqual(CHUNK);
    expect(server.wireBytes, 'every byte once').toBe(big.length + small.length);
    expect(server.assembled(link.ids[0]!)).toEqual(big);
    expect(server.assembled(link.ids[1]!)).toEqual(small);
  });

  it('a part whose body did not arrive whole is sent again from where the server stands', async () => {
    const big = pattern(5 * CHUNK + 77);
    const d = request(link);
    await d.load();
    server.failChunkAt(2 * CHUNK, { kind: 'short', deliver: 100 });
    await d.upload([new File([big], 'movie.mkv')]);
    await flushPromises();

    expect(d.uploads.value[0]!.state).toBe('done');
    expect(server.assembled(link.ids[0]!)).toEqual(big);
    expect(server.statusCalls, 'the offset is read back from the server').toBeGreaterThan(0);
    expect(ranges.filter((r) => r.endsWith(`bytes ${2 * CHUNK}-${3 * CHUNK - 1}/${big.length}`))).toHaveLength(2);
  });

  it('a connection that drops mid-part resumes, nothing sent twice that had landed', async () => {
    const big = pattern(4 * CHUNK);
    const d = request(link);
    await d.load();
    server.failChunkAt(CHUNK, { kind: 'network' });
    await d.upload([new File([big], 'a.bin')]);
    await flushPromises();

    expect(d.uploads.value[0]!.state).toBe('done');
    expect(server.assembled(link.ids[0]!)).toEqual(big);
    expect(server.putBytes.reduce((a, b) => a + b, 0)).toBe(big.length);
  });

  it("a refusal at begin is said on every row in the server's words, and nothing is sent", async () => {
    link.beginAnswer = {
      status: 415,
      body: { error: 'ext_not_allowed', message: 'One of the files is a type this link does not accept.' },
    };
    const d = request(link);
    await d.load();
    await d.upload([new File([pattern(2 * CHUNK)], 'a.exe'), new File([pattern(10)], 'b.exe')]);
    await flushPromises();

    expect(d.uploads.value.map((u) => u.state)).toEqual(['failed', 'failed']);
    expect(d.uploads.value[0]!.error).toBe('One of the files is a type this link does not accept.');
    expect(server.wireBytes).toBe(0);
  });

  it('a part the server refuses ends the drop, and the parts already sent are given up', async () => {
    const d = request(link);
    await d.load();
    server.failChunkAt(CHUNK, { kind: 'status', code: 404 });
    await d.upload([new File([pattern(3 * CHUNK)], 'a.bin')]);
    await flushPromises();

    expect(d.uploads.value[0]!.state).toBe('failed');
    expect(link.calls).toContain('DELETE /api/public/d/tok/upload/b-1');
    expect(link.calls.some((c) => c.endsWith('/finish'))).toBe(false);
  });

  it('a finish whose answer never came is "may be saved", not "could not be sent"', async () => {
    for (const answer of ['network', { status: 524, body: '<html>timeout</html>' }] as const) {
      server = new FakeStagedServer();
      restoreXHR();
      restoreXHR = installXHR(server);
      link = new FakeDropLink(server);
      link.finishAnswer = answer;
      const d = request(link);
      await d.load();
      await d.upload([new File([pattern(2 * CHUNK + 1)], 'a.bin')]);
      await flushPromises();
      expect(d.uploads.value[0]!.state, JSON.stringify(answer)).toBe('unconfirmed');
      expect(d.uploads.value[0]!.error).toBe('UNANSWERED');
    }
  });

  it('a refusal at finish is said in the server words', async () => {
    link.finishAnswer = { status: 507, body: { error: 'quota_exceeded', message: 'The folder behind this link is out of space.' } };
    const d = request(link);
    await d.load();
    await d.upload([new File([pattern(2 * CHUNK + 1)], 'a.bin')]);
    await flushPromises();
    expect(d.uploads.value[0]!.state).toBe('failed');
    expect(d.uploads.value[0]!.error).toBe('The folder behind this link is out of space.');
  });
});

describe('a drop the page still sends whole', () => {
  /** The whole drop's request: one multipart POST, answered at once. */
  let posts: string[];
  beforeEach(() => {
    restoreXHR();
    posts = [];
    class WholeXHR {
      status = 0;
      responseText = '';
      withCredentials = false;
      upload = { onprogress: null, onload: null as (() => void) | null };
      onload: (() => void) | null = null;
      onerror: (() => void) | null = null;
      private target = '';
      open(method: string, url: string) {
        this.target = `${method} ${url.replace(BASE, '')}`;
      }
      setRequestHeader() {}
      send() {
        posts.push(this.target);
        this.upload.onload?.();
        this.status = 200;
        this.responseText = '{"ok":true,"count":1,"folder":"x"}';
        this.onload?.();
      }
    }
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    const original = (globalThis as any).XMLHttpRequest;
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    (globalThis as any).XMLHttpRequest = WholeXHR;
    restoreXHR = () => {
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
      (globalThis as any).XMLHttpRequest = original;
    };
  });

  it('one no larger than a part', async () => {
    const d = request(link);
    await d.load();
    await d.upload([new File([pattern(CHUNK - 10)], 'a.txt'), new File([pattern(10)], 'b.txt')]);
    await flushPromises();
    expect(posts).toEqual(['POST /api/public/d/tok/upload']);
    expect(link.calls.some((c) => c.endsWith('/upload/begin'))).toBe(false);
    expect(d.uploads.value.map((u) => u.state)).toEqual(['done', 'done']);
  });

  it('any drop, when the server names no part size (before 0.73.1)', async () => {
    link.chunkSize = undefined;
    const d = request(link);
    await d.load();
    await d.upload([new File([pattern(10 * CHUNK)], 'a.bin')]);
    await flushPromises();
    expect(posts).toEqual(['POST /api/public/d/tok/upload']);
    expect(link.calls.some((c) => c.endsWith('/upload/begin'))).toBe(false);
  });
});
