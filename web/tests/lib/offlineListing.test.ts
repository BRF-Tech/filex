// A folder drawn from this computer while the server is away (lib/offlineListing).
import { describe, expect, it } from 'vitest';
import { SeenFolders, offlineResponse, serverIsAway, type OfflineItem } from '@brftech/filex-core/src/lib/offlineListing';
import { networkFailure, requestFailure } from '@brftech/filex-core/src/lib/errorWords';
import type { FileNode } from '@brftech/filex-core/src/types/FileNode';

const item = (name: string, over: Partial<OfflineItem> = {}): OfflineItem => ({
  path: `docs://k/${name}`, basename: name, type: 'file', size: 3, modified: 1000, here: true, ...over,
});

describe('serverIsAway', () => {
  it('is no answer, or a proxy with nobody behind it', () => {
    expect(serverIsAway(networkFailure('en', new TypeError('Failed to fetch')))).toBe(true);
    for (const s of [502, 503, 504, 521, 530]) expect(serverIsAway(requestFailure(s, '<html>', 'en')), String(s)).toBe(true);
  });
  it('is never an answer of the server', () => {
    for (const s of [401, 403, 404, 409, 500]) expect(serverIsAway(requestFailure(s, '{}', 'en')), String(s)).toBe(false);
    expect(serverIsAway(requestFailure(503, '{"message":"The storage is offline"}', 'en'))).toBe(false);
    expect(serverIsAway(new Error('a bug'))).toBe(false);
    expect(serverIsAway(null)).toBe(false);
  });
});

describe('offlineResponse', () => {
  it('is read only, and marks what is not on this computer', () => {
    const seen = [{ path: 'docs://k/a.PDF', basename: 'a.PDF', type: 'file' }, { path: 'docs://k/z.txt', basename: 'z.txt', type: 'file', thumb_url: '/t/1' }] as FileNode[];
    const r = offlineResponse('docs://k', [item('a.PDF'), item('cloud.txt', { here: false }), item('gizli', { type: 'dir', encrypted: true })], seen);
    expect([r.adapter, r.dirname, r.perm, r.read_only]).toEqual(['docs', 'docs://k', 'viewer', true]);
    expect(r.files.map((f) => [f.basename, f.online_only === true])).toEqual([['a.PDF', false], ['cloud.txt', true], ['gizli', false], ['z.txt', true]]);
    expect(r.files[0]!.extension).toBe('pdf');
    expect(r.files[2]!.e2e).toBe(true);
    expect(r.files[3]!.thumb_url, 'a picture only the server has').toBeNull();
  });
});

describe('SeenFolders', () => {
  it('forgets the oldest', () => {
    const s = new SeenFolders(2);
    const rows = (n: string) => [{ path: n, basename: n, type: 'file' }] as FileNode[];
    s.keep('a', rows('1'));
    s.keep('b', rows('2'));
    s.keep('a', rows('3'));
    s.keep('c', rows('4'));
    expect(s.rows('b')).toEqual([]);
    expect(s.rows('a')[0]!.basename).toBe('3');
  });
  it('forgets a refused folder and what is below it', () => {
    const s = new SeenFolders();
    for (const d of ['docs://a', 'docs://a/b', 'docs://ab']) s.keep(d, [{ path: d, basename: d, type: 'dir' }] as FileNode[]);
    s.forget('docs://a');
    expect(['docs://a', 'docs://a/b', 'docs://ab'].map((d) => s.rows(d).length)).toEqual([0, 0, 1]);
  });
});
