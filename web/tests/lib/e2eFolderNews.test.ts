// #630 - what a page does with the news of an encrypted folder
// (composables/useE2eFolderNews, lib/e2eFolderKey folderKeyChanged): a new
// password is not a new key, a new key is found with and without the channel,
// and an invitation is shown to the holder of the file and nobody else.
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';

import { createE2eFolderNews } from '@brftech/filex-core/src/composables/useE2eFolderNews';
import { folderKeyChanged } from '@brftech/filex-core/src/lib/e2eFolderKey';
import { changePassword, createEncryptedFolder, startRekey, type CreatedFolder, type E2eMarker } from '@brftech/filex-core/src/lib/e2ecrypto';
import type { E2eLive } from '@brftech/filex-core/src/lib/e2eLive';

const PW = 'correct horse battery';
const PW2 = 'another horse battery';
const ROOT = 'docs://Kasa';
const from = { conn: 2, user: 9, uid: '9', name: 'Ayşe' };

let plain: CreatedFolder;
let named: CreatedFolder;
beforeAll(async () => {
  plain = await createEncryptedFolder(PW);
  named = await createEncryptedFolder(PW, { encryptNames: true });
}, 60_000);
afterEach(() => {
  vi.useRealTimers();
});

describe('is it another key', () => {
  it.each([['contents', () => plain], ['names too', () => named]])('%s: not after a new password', async (_n, folder) => {
    const f = folder();
    const next = await changePassword(f.marker, { password: PW }, PW2);
    expect(await folderKeyChanged(f.marker, next, f.fmk)).toBe(false);
  }, 60_000);

  it.each([['contents', () => plain], ['names too', () => named]])('%s: after a new key, for who has the old one only', async (_n, folder) => {
    const f = folder();
    const next = await startRekey(f.marker, { password: PW }, PW2, {});
    expect(await folderKeyChanged(f.marker, next.marker, f.fmk)).toBe(true);
    expect(await folderKeyChanged(f.marker, next.marker, next.fmk)).toBe(false);
  }, 60_000);
});

function setup(now: () => E2eMarker, over: Record<string, unknown> = {}) {
  const calls = { keyChanged: vi.fn(), adopt: vi.fn(), saved: vi.fn(), invited: vi.fn() };
  let lock: { name: string; since: string; mine: boolean } | null = null;
  const live = { isMember: vi.fn(() => true), send: vi.fn(async () => true), tick: vi.fn() };
  const reads: string[] = [];
  let version = 1;
  const news = createE2eFolderNews({
    api: {
      fetchBlob: async (p: string) => {
        reads.push(p);
        return { blob: new Blob([JSON.stringify(now())]), url: 'blob:x' };
      },
      fileRow: async () => ({ files: [{ size: 1, last_modified: version }] }) as never,
      fileLock: async () => lock,
      index: async () => ({ files: [] }) as never,
    },
    live: () => live as unknown as E2eLive,
    names: { namesOn: () => false, decodePath: async () => [], decorate: async (r: never[]) => r } as never,
    open: () => new Map([[ROOT, plain.fmk]]),
    marker: () => plain.marker,
    changing: () => false,
    ...calls,
    ...over,
  });
  return { news, calls, live, reads, lockIs: (l: typeof lock) => (lock = l), written: () => version++ };
}

describe('the key file', () => {
  it('is read on the word that it changed, and the page told only then', async () => {
    const next = await startRekey(plain.marker, { password: PW }, PW2, {});
    let marker = plain.marker;
    const s = setup(() => marker);
    await s.news.lookAtKey(ROOT);
    expect(s.calls.keyChanged).not.toHaveBeenCalled();
    marker = next.marker;
    s.news.events.note(ROOT, { action: 'rekeyed', at: 0 }, from);
    await vi.waitFor(() => expect(s.calls.keyChanged).toHaveBeenCalledWith(ROOT, expect.objectContaining({ salt: next.marker.salt })));
    expect(s.calls.adopt).not.toHaveBeenCalled();
  }, 60_000);

  it('a new password is taken in without a word', async () => {
    const next = await changePassword(plain.marker, { password: PW }, PW2);
    const s = setup(() => next);
    await s.news.lookAtKey(ROOT);
    expect(s.calls.adopt).toHaveBeenCalledTimes(1);
    expect(s.calls.keyChanged).not.toHaveBeenCalled();
  }, 60_000);

  it('is not looked at while this page changes it itself', async () => {
    const s = setup(() => plain.marker, { changing: () => true });
    await s.news.lookAtKey(ROOT);
    expect(s.reads).toEqual([]);
  });

  it('with no channel it is looked at again when it was written', async () => {
    const s = setup(() => plain.marker);
    await s.news.look();
    await s.news.look();
    expect(s.reads).toHaveLength(1);
    s.written();
    await s.news.look();
    expect(s.reads).toHaveLength(2);
  });
});

describe('files', () => {
  it('are named by their path inside the folder', async () => {
    const s = setup(() => plain.marker);
    expect(await s.news.say(ROOT, 'saved', `${ROOT}/a/plan.txt`)).toBe(true);
    expect(s.live.send).toHaveBeenLastCalledWith(ROOT, { action: 'saved', path: 'a/plan.txt', version: undefined });
    await s.news.say(ROOT, 'renamed', `${ROOT}/a/new.txt`, { from: `${ROOT}/a/old.txt` });
    expect(s.live.send).toHaveBeenLastCalledWith(ROOT, { action: 'renamed', path: 'a/old.txt', new_path: 'a/new.txt' });
    expect(await s.news.say(ROOT, 'saved', 'docs://Other/plan.txt')).toBe(false);
  });

  it('an invitation is shown to who holds the file, as the server says it', async () => {
    const s = setup(() => plain.marker);
    const invite = () => s.news.events.note(ROOT, { action: 'invite', path: 'a/plan.docx', at: 0 }, from);
    invite();
    s.lockIs({ name: 'Bora', since: '', mine: false });
    invite();
    await new Promise((r) => setTimeout(r, 0));
    expect(s.calls.invited).not.toHaveBeenCalled();
    expect(s.live.send, 'and nobody says it was shown').not.toHaveBeenCalled();
    s.lockIs({ name: 'Bora', since: '', mine: true });
    invite();
    await vi.waitFor(() => expect(s.calls.invited).toHaveBeenCalledWith(`${ROOT}/a/plan.docx`, 'plan.docx', 'Ayşe'));
    await vi.waitFor(() => expect(s.live.send).toHaveBeenCalledWith(ROOT, { action: 'invited', path: 'a/plan.docx', version: undefined }));
    s.calls.invited.mockClear();
    s.news.events.note(ROOT, { action: 'invite', path: '../secret.docx', at: 0 }, from);
    await new Promise((r) => setTimeout(r, 0));
    expect(s.calls.invited).not.toHaveBeenCalled();
  });

  it('one that comes to a page nobody looks at is shown, and answered, when somebody does', async () => {
    const s = setup(() => plain.marker);
    s.lockIs({ name: 'Bora', since: '', mine: true });
    const see = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden');
    s.news.start();
    s.news.events.note(ROOT, { action: 'invite', path: 'plan.txt', at: 0 }, from);
    await new Promise((r) => setTimeout(r, 0));
    expect(s.calls.invited).not.toHaveBeenCalled();
    expect(s.live.send).not.toHaveBeenCalled();
    see.mockReturnValue('visible');
    document.dispatchEvent(new Event('visibilitychange'));
    await vi.waitFor(() => expect(s.live.send).toHaveBeenCalledWith(ROOT, { action: 'invited', path: 'plan.txt', version: undefined }));
    expect(s.calls.invited).toHaveBeenCalledTimes(1);
    s.news.stop();
    see.mockRestore();
  });

  it('who asked hears who was shown it, for that file only', async () => {
    const s = setup(() => plain.marker);
    const shown = vi.fn();
    expect(await s.news.invite(ROOT, `${ROOT}/a/plan.txt`, shown)).toBe(true);
    expect(s.live.send).toHaveBeenCalledWith(ROOT, { action: 'invite', path: 'a/plan.txt', version: undefined });
    s.news.events.note(ROOT, { action: 'invited', path: 'a/other.txt', at: 0 }, from);
    expect(shown).not.toHaveBeenCalled();
    s.news.events.note(ROOT, { action: 'invited', path: 'a/plan.txt', at: 0 }, from);
    expect(shown).toHaveBeenCalledWith('Ayşe');
  });
});
