// Where an upload lands (lib/uploadDestination). The whole way, bytes on the server's disk
// included, is e2e/tests/580-upload-destination.spec.ts.
import { describe, expect, it, vi } from 'vitest';

import { bareWire, createSeenEncrypted, destinationIn, destinationOf, treeReachesEncrypted } from '@brftech/filex-core/src/lib/uploadDestination';
import type { ManagerResponse } from '@brftech/filex-core/src/composables/useFileApi';

const listing = (dirs: string[], extra: Partial<ManagerResponse> = {}) =>
  ({
    files: [...dirs.map((d) => ({ basename: d, path: `docs://${d}`, type: 'dir' })), { basename: 'Secret.txt', path: 'docs://Secret.txt', type: 'file' }],
    ...extra,
  }) as unknown as ManagerResponse;

const refused = (status: number) => Object.assign(new Error(String(status)), { status });

describe('a folder', () => {
  it('is what the server says of it', () => {
    expect(destinationOf(listing(['A']))).toMatchObject({ root: null, vault: false });
    expect(destinationOf(listing([], { e2e_root: 'docs://Secret/' }))).toMatchObject({ root: 'docs://Secret', vault: false });
    expect(destinationOf(listing([], { e2e_root: 'docs://V', e2e_vault_root: 'docs://V' }))).toMatchObject({ root: 'docs://V', vault: true });
  });

  it('of a server that says nothing about encryption is plain', () => {
    // An older server, or one whose proxy keeps only the fields it knows.
    expect(destinationOf({ files: [] } as unknown as ManagerResponse)).toMatchObject({ root: null, vault: false });
    expect(destinationOf({} as ManagerResponse)).toMatchObject({ root: null, vault: false });
  });

  it('says when this person may not write in it', () => {
    for (const perm of ['viewer', 'none'] as const) expect(destinationOf(listing([], { perm })).readOnly).toBe(true);
    expect(destinationOf(listing([], { perm: 'owner', read_only: true })).readOnly).toBe(true);
    expect(destinationOf(listing([], { perm: 'viewer', e2e_root: 'docs://S' })).readOnly).toBe(true);
    for (const perm of ['editor', 'owner', undefined] as const) expect(destinationOf(listing([], { perm })).readOnly).toBe(false);
  });

  it('nobody could tell about is not taken for a plain one', () => {
    expect(() => destinationOf(listing([], { e2e_unknown: true }))).toThrow();
  });

  it('keeps the root of a storage whole', () => {
    expect(bareWire('docs://')).toBe('docs://');
    expect(bareWire('docs://a/')).toBe('docs://a');
  });
});

describe('a folder of the tree', () => {
  const plain = destinationOf(listing(['Secret', 'Çizim']));

  it('that this upload makes is plain, and nobody is asked', async () => {
    const ask = vi.fn();
    const made = await destinationIn(plain, 'Album', ask);
    expect(made.root).toBeNull();
    // Nothing can be in it yet.
    expect((await destinationIn(made, 'Secret', ask)).root).toBeNull();
    expect(ask).not.toHaveBeenCalled();
  });

  it.each(['Secret', 'secret', 'Çizim'.normalize('NFD')])('that is there already is asked about: %s', async (name) => {
    const ask = vi.fn(async () => listing([], { e2e_root: 'docs://Secret' }));
    expect((await destinationIn(plain, name, ask)).root).toBe('docs://Secret');
    expect(ask).toHaveBeenCalledTimes(1);
  });

  it('below an encrypted one is encrypted with it', async () => {
    const ask = vi.fn();
    const secret = destinationOf(listing([], { e2e_root: 'docs://Secret' }));
    expect((await destinationIn(secret, 'x', ask)).root).toBe('docs://Secret');
    expect(ask).not.toHaveBeenCalled();
  });

  it('that is not there under this spelling is made', async () => {
    expect((await destinationIn(plain, 'secret', () => Promise.reject(refused(404)))).root).toBeNull();
  });

  it('costs a request only when it was there before: 1,000 folders', async () => {
    const ask = vi.fn(async () => listing([]));
    let at = plain;
    for (let i = 0; i < 500; i++) at = await destinationIn(at, `deep ${i}`, ask);
    for (let i = 0; i < 499; i++) await destinationIn(plain, `wide ${i}`, ask);
    expect(ask).not.toHaveBeenCalled();
    await destinationIn(plain, 'Secret', ask);
    expect(ask).toHaveBeenCalledTimes(1);
  });

  it.each([403, 500, 503])('nobody could answer for stops the upload: %i', async (status) => {
    await expect(destinationIn(plain, 'Secret', () => Promise.reject(refused(status)))).rejects.toThrow(String(status));
  });
});

describe('the encrypted folders a tab was told of', () => {
  it('are remembered themselves, with what lies in them, until a listing says otherwise', () => {
    const seen = createSeenEncrypted();
    expect(seen.holds('docs://Secret')).toBe(false);
    seen.listed('docs://Secret/sub', 'docs://Secret/');
    for (const p of ['docs://Secret', 'docs://Secret/', 'docs://Secret/sub/deep']) expect(seen.holds(p), p).toBe(true);
    for (const p of ['docs://', 'docs://Secrets', 'other://Secret']) expect(seen.holds(p), p).toBe(false);
    seen.listed('docs://', null);
    expect(seen.holds('docs://Secret'), 'a plain folder above it says nothing of it').toBe(true);
    seen.listed('docs://Secret/sub', null);
    expect(seen.holds('docs://Secret')).toBe(false);
  });

  it('a whole storage may be one', () => {
    const seen = createSeenEncrypted();
    seen.listed('docs://', 'docs://');
    expect(seen.holds('docs://a/b')).toBe(true);
    expect(seen.holds('docs2://a')).toBe(false);
  });
});

describe('a tree handed to a host as it is', () => {
  const server: Record<string, ManagerResponse> = {
    'docs://': listing(['Team']),
    'docs://Team': listing(['Deep']),
    'docs://Team/Deep': listing([], { e2e_root: 'docs://Team/Deep' }),
  };
  const index = (wire: string) => (server[wire] ? Promise.resolve(server[wire]) : Promise.reject(refused(500)));

  it('reaches an encrypted folder two down that nobody opened', async () => {
    expect(await treeReachesEncrypted('docs://', ['Team', 'Team/Deep'], index)).toBe(true);
    expect(await treeReachesEncrypted('docs://', ['Team', 'Team/New', 'Other', 'Other/Deep'], index)).toBe(false);
  });

  it('asks about the folder itself when loose files are dropped', async () => {
    const asked: string[] = [];
    const say = (extra: Partial<ManagerResponse>) => async (wire: string) => {
      asked.push(wire);
      return listing([], extra);
    };
    expect(await treeReachesEncrypted('docs://Secret/sub', [], say({ e2e_root: 'docs://Secret' }))).toBe(true);
    expect(await treeReachesEncrypted('docs://Team', [], say({}))).toBe(false);
    expect(await treeReachesEncrypted('docs://Team', [], say({ e2e_unknown: true }))).toBe(true);
    expect(await treeReachesEncrypted('docs://Team', [], say({ read_only: true })), 'the explorer says it is read only').toBe(true);
    expect(asked).toEqual(['docs://Secret/sub', 'docs://Team', 'docs://Team', 'docs://Team']);
  });

  it('counts "not known" as yes', async () => {
    expect(await treeReachesEncrypted('gone://', ['A'], index)).toBe(true);
  });
});
