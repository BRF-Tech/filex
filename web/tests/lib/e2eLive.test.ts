// #630 - the live channels of the encrypted folders a page has open
// (lib/e2eLive): when it is in one, who hears what it says, and that nothing
// it hears is more than a reason to ask the server.
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';

import { E2eLive } from '@brftech/filex-core/src/lib/e2eLive';
import { createEncryptedFolder, type CreatedFolder } from '@brftech/filex-core/src/lib/e2ecrypto';
import type { SealedE2eNote } from '@brftech/filex-core/src/lib/e2enote';
import type { E2eMember } from '@brftech/filex-core/src/lib/realtime';

const ROOT = 'docs://Muhasebe';
const NOW = 1_800_000_000_000;
let a: CreatedFolder;
let b: CreatedFolder;
beforeAll(async () => {
  a = await createEncryptedFolder('correct horse battery');
  b = await createEncryptedFolder('another horse battery');
}, 60_000);

let clock = NOW;
beforeEach(() => {
  clock = NOW;
});

function page(conn: number, name: string, ahead = 0) {
  const sent: SealedE2eNote[] = [];
  const calls: string[] = [];
  const on = { note: vi.fn(), missed: vi.fn(), otherKey: vi.fn() };
  const live = new E2eLive(
    {
      joinE2e: (r) => calls.push(`join ${r}`),
      leaveE2e: (r) => calls.push(`leave ${r}`),
      sendE2eNote: (_r, n) => {
        sent.push(n);
        return true;
      },
    },
    on,
    () => clock + ahead,
  );
  const from: E2eMember = { conn, user: conn, uid: String(conn), name };
  return {
    live, on, sent, calls, from,
    joined: () => live.joined({ type: 'e2e.joined', path: ROOT, conn, now: clock, members: [] }),
    hears: (n: SealedE2eNote, who: E2eMember) => live.take({ type: 'e2e.note', path: ROOT, from: who, ...n }),
  };
}

describe('the folders of a page', () => {
  it('are joined when they are open, and left when they are locked', async () => {
    const p = page(1, 'Ayşe');
    await p.live.open(ROOT, a.fmk);
    await p.live.open(ROOT, a.fmk);
    expect(p.calls).toEqual([`join ${ROOT}`]);
    p.live.sync(new Map());
    expect(p.calls).toEqual([`join ${ROOT}`, `leave ${ROOT}`]);
  });

  it('one locked while its channel was still opening is never joined', async () => {
    const p = page(1, 'Ayşe');
    const opening = p.live.open(ROOT, a.fmk);
    p.live.close(ROOT);
    await opening;
    expect(p.calls).toEqual([`leave ${ROOT}`]);
  });

  it('a new key keeps the membership', async () => {
    const p = page(1, 'Ayşe');
    await p.live.open(ROOT, a.fmk);
    p.joined();
    await p.live.open(ROOT, b.fmk);
    expect(p.calls).toEqual([`join ${ROOT}`]);
    expect(p.live.isMember(ROOT)).toBe(true);
  });

  it('is asked for again only where the server could not decide', async () => {
    const p = page(1, 'Ayşe');
    await p.live.open(ROOT, a.fmk);
    p.live.left({ type: 'e2e.left', path: ROOT, error: 'forbidden' });
    p.live.tick();
    expect(p.calls).toHaveLength(1);
    p.live.left({ type: 'e2e.left', path: ROOT, error: 'unavailable' });
    p.live.tick();
    p.live.tick();
    expect(p.calls).toEqual([`join ${ROOT}`, `join ${ROOT}`]);
  });
});

describe('what is said', () => {
  it('reaches the others, and nobody before the page is a member', async () => {
    const p = page(1, 'Ayşe');
    const q = page(2, 'Bora', 90 * 60_000); // a clock an hour and a half ahead
    await p.live.open(ROOT, a.fmk);
    await q.live.open(ROOT, a.fmk);
    expect(await p.live.send(ROOT, { action: 'saved', path: 'plan.txt' })).toBe(false);
    p.joined();
    q.joined();
    expect(await p.live.send(ROOT, { action: 'saved', path: 'plan.txt' })).toBe(true);
    await q.hears(p.sent[0], p.from);
    expect(q.on.note).toHaveBeenCalledWith(ROOT, expect.objectContaining({ action: 'saved', path: 'plan.txt' }), p.from);
    expect(q.on.missed).not.toHaveBeenCalled();
  });

  it('a note that did not arrive, and a membership that broke, mean: ask the server', async () => {
    const p = page(1, 'Ayşe');
    const q = page(2, 'Bora');
    await p.live.open(ROOT, a.fmk);
    await q.live.open(ROOT, a.fmk);
    p.joined();
    q.joined();
    for (const path of ['1.txt', '2.txt', '3.txt']) await p.live.send(ROOT, { action: 'saved', path });
    await q.hears(p.sent[0], p.from);
    await q.hears(p.sent[2], p.from);
    expect(q.on.missed).toHaveBeenCalledTimes(1);
    q.live.offline();
    expect(q.live.isMember(ROOT)).toBe(false);
    q.joined();
    expect(q.on.missed).toHaveBeenCalledTimes(2);
  });

  it('a new key is said under the one the others still have', async () => {
    const p = page(1, 'Ayşe');
    const q = page(2, 'Bora');
    await p.live.open(ROOT, a.fmk);
    await q.live.open(ROOT, a.fmk);
    p.joined();
    q.joined();
    await p.live.open(ROOT, b.fmk);
    expect(await p.live.rekeyed(ROOT, a.fmk)).toBe(true);
    await q.hears(p.sent[0], p.from);
    expect(q.on.note).toHaveBeenCalledWith(ROOT, expect.objectContaining({ action: 'rekeyed' }), p.from);
  });

  it('another key is a reason to look, not one for every note', async () => {
    const p = page(1, 'Ayşe');
    const q = page(2, 'Bora');
    await p.live.open(ROOT, b.fmk);
    await q.live.open(ROOT, a.fmk);
    p.joined();
    q.joined();
    for (const path of ['1.txt', '2.txt']) await p.live.send(ROOT, { action: 'saved', path });
    await q.hears(p.sent[0], p.from);
    await q.hears(p.sent[1], p.from);
    expect(q.on.otherKey).toHaveBeenCalledTimes(1);
    expect(q.on.note).not.toHaveBeenCalled();
    clock += 11_000;
    await q.hears(p.sent[1], p.from);
    expect(q.on.otherKey).toHaveBeenCalledTimes(2);
  });
});
