// #630 - the notes the computers of one encrypted folder send each other,
// sealed (lib/e2enote; Go: backend/internal/e2enote). Both halves are held to
// one vector file, written by a third implementation: what Go sealed opens
// here, and what is sealed here is what Go's own test opens.
import { describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import path from 'node:path';

import { E2eNoteChannel, E2eNoteError, e2eKeyId, type E2eNote, type SealedE2eNote } from '@brftech/filex-core/src/lib/e2enote';
import {
  createEncryptedFolder,
  createMarker,
  createVault,
  folderHkdfKey,
  startRekey,
  unlockPrevious,
  unlockWithPassword,
  unlockWithPasswordDetailed,
  unlockWithRecoveryKey,
  upgradeMarkerV1,
} from '@brftech/filex-core/src/lib/e2ecrypto';
import { b64urlDecode, b64urlEncode } from '@brftech/filex-core/src/lib/e2enames';

interface Written {
  plain: string;
  ct: string;
}
interface Vectors {
  folder_key: string;
  key_id: string;
  other_folder_key: string;
  other_key_id: string;
  sn: string;
  notes: Array<{ name: string; ctr: number; note: E2eNote; browser: Written; go: Written }>;
}
const V = JSON.parse(
  readFileSync(path.resolve(__dirname, '../../../backend/internal/e2enote/testdata/note-vectors.json'), 'utf8'),
) as Vectors;

const hex = (s: string) => new Uint8Array(s.match(/../g)!.map((h) => parseInt(h, 16)));
const folderKey = (raw: Uint8Array) =>
  crypto.subtle.importKey('raw', new Uint8Array(raw), 'HKDF', false, ['deriveKey', 'deriveBits']);

const NOW = 1_800_000_000_000;
const KEY = new Uint8Array(32).fill(7);

/** A channel whose clock the test moves. */
async function channel(at = NOW, raw = KEY) {
  const clock = { now: at };
  return { ch: await E2eNoteChannel.open(await folderKey(raw), () => clock.now), clock };
}
const size = (s: SealedE2eNote) => b64urlDecode(s.ct)!.length;

describe('the shared vectors', () => {
  it('name the folder keys alike', async () => {
    expect(await e2eKeyId(await folderKey(hex(V.folder_key)))).toBe(V.key_id);
    expect(await e2eKeyId(await folderKey(hex(V.other_folder_key)))).toBe(V.other_key_id);
  });

  it('open, sealed by Go and by a browser', async () => {
    for (const by of ['go', 'browser'] as const) {
      const { ch } = await channel(V.notes[0].note.at, hex(V.folder_key));
      for (const n of V.notes) {
        const r = await ch.read(1, { key: V.key_id, sn: V.sn, ctr: n.ctr, ct: n[by].ct });
        expect(r, `${n.name} (${by})`).toMatchObject({ ok: true, note: n.note });
      }
    }
  });

  it('are what this side seals, byte for byte', async () => {
    const real = crypto.getRandomValues.bind(crypto);
    const sn = b64urlDecode(V.sn)!;
    const n = V.notes.slice(0, 4);
    crypto.getRandomValues = ((a: Uint8Array) => {
      a.set(sn);
      return a;
    }) as typeof crypto.getRandomValues;
    try {
      const { ch } = await channel(n[0].note.at, hex(V.folder_key));
      for (const v of n) {
        const { at: _at, ...note } = v.note;
        expect(await ch.seal(note), v.name).toEqual({ key: V.key_id, sn: V.sn, ctr: v.ctr, ct: v.browser.ct });
      }
    } finally {
      crypto.getRandomValues = real;
    }
  });
});

describe('what a reader refuses', () => {
  it('a note again, an earlier one, another connection going on; and says when one is missing', async () => {
    const { ch: a } = await channel();
    const { ch: b } = await channel();
    // Asked for at once: they are numbered, and come, in the order asked for.
    const s = await Promise.all(Array.from({ length: 6 }, () => a.seal({ action: 'editing', path: 'Plan.docx' })));
    expect(s.map((x) => x.ctr)).toEqual([1, 2, 3, 4, 5, 6]);

    expect(await b.read(1, s[1])).toEqual({ ok: true, missed: false, note: { action: 'editing', path: 'Plan.docx', at: NOW } });
    expect(await b.read(1, s[1])).toMatchObject({ ok: false, problem: 'replay' });
    expect(await b.read(1, s[0])).toMatchObject({ ok: false, problem: 'replay' });
    // Read at once: each is judged after the one before it.
    const [three, five, four] = await Promise.all([b.read(1, s[2]), b.read(1, s[4]), b.read(1, s[3])]);
    expect(three).toMatchObject({ ok: true, missed: false });
    expect(five).toMatchObject({ ok: true, missed: true });
    expect(four).toMatchObject({ ok: false, problem: 'replay' });
    expect(await b.read(2, s[5])).toMatchObject({ ok: false, problem: 'replay' });
    expect(await b.read(1, s[5])).toMatchObject({ ok: true, missed: false });
  });

  it('one older than two minutes, or from the future', async () => {
    const { ch: a } = await channel();
    const { ch: b, clock } = await channel();
    const s = [];
    for (let i = 0; i < 4; i++) s.push(await a.seal({ action: 'saved', path: 'x' }));
    clock.now = NOW + 120_000;
    expect(await b.read(1, s[0])).toMatchObject({ ok: true });
    clock.now += 1;
    expect(await b.read(1, s[2])).toEqual({ ok: false, problem: 'stale', missed: true });
    clock.now = NOW - 120_001;
    expect(await b.read(1, s[3])).toMatchObject({ ok: false, problem: 'stale' });
  });

  it('one under another folder key, and a changed one', async () => {
    const { ch: a } = await channel();
    const s = await a.seal({ action: 'rekeyed' });
    const { ch: other } = await channel(NOW, new Uint8Array(32).fill(8));
    expect(await other.read(1, s)).toMatchObject({ ok: false, problem: 'other-key' });
    expect(await other.read(1, { ...s, key: other.keyId })).toMatchObject({ ok: false, problem: 'forged' });

    const { ch: b } = await channel();
    const bad: Record<string, Partial<SealedE2eNote>> = {
      'another counter': { ctr: 2 },
      'another sn': { sn: b64urlEncode(new Uint8Array(16)) },
      'a changed byte': { ct: (s.ct[0] === 'A' ? 'B' : 'A') + s.ct.slice(1) },
      'cut short': { ct: s.ct.slice(0, 40) },
      nothing: { ct: '' },
      'counter 0': { ctr: 0 },
      'a counter that is no whole number': { ctr: 1.5 },
      'the sn spelled otherwise': { sn: `${s.sn}=` },
      'no text at all': { ct: undefined as unknown as string },
    };
    for (const [name, change] of Object.entries(bad)) {
      expect(await b.read(1, { ...s, ...change }), name).toMatchObject({ ok: false, problem: 'forged' });
    }
    expect(await b.read(1, s), 'a forgery does not use up the real one').toMatchObject({ ok: true });
  });
});

describe('sealing', () => {
  it('hides how long the names are, and refuses what the server would', async () => {
    const { ch } = await channel();
    const of = async (p: string) => size(await ch.seal({ action: 'saved', path: p }));
    expect(await of('a')).toBe(272);
    expect(await of('Fazla mesai listesi 2026.xlsx')).toBe(272);
    expect(await of('a'.repeat(250))).toBe(528);
    expect(await of('a'.repeat(3750))).toBe(3856);
    await expect(ch.seal({ action: 'saved', path: 'a'.repeat(3900) })).rejects.toMatchObject({ reason: 'too-long' });
    await expect(ch.seal({ action: 'hello' as never })).rejects.toBeInstanceOf(E2eNoteError);
  });

  it('uses the server’s clock, and new random bytes for each connection', async () => {
    const { ch: a } = await channel(NOW - 3 * 3_600_000);
    const { ch: b } = await channel(NOW + 40 * 60_000);
    a.joined(NOW);
    b.joined(NOW + 50);
    const one = await a.seal({ action: 'saved', path: 'x', version: 'v7' });
    expect(await b.read(1, one)).toMatchObject({ ok: true, note: { at: NOW } });
    a.joined(NOW);
    const two = await a.seal({ action: 'closed', path: 'x' });
    expect(two.sn).not.toBe(one.sn);
    expect(two.ctr).toBe(1);
    expect(await b.read(2, two)).toMatchObject({ ok: true, missed: false });
    b.joined(NOW + 100);
    expect(await b.read(1, one), 'what was read stays read').toMatchObject({ ok: false, problem: 'replay' });
  });

  it('ends when the folder is locked', async () => {
    const { ch } = await channel();
    const s = await ch.seal({ action: 'closed' });
    ch.close();
    await expect(ch.seal({ action: 'closed' })).rejects.toMatchObject({ reason: 'closed' });
    expect(await ch.read(1, s)).toMatchObject({ ok: false, problem: 'closed' });
  });
});

// The key that opens files derives nothing, so its HKDF twin is imported with
// it - on every way into a folder, or two people who came in by different
// doors would not hear each other.
describe('the folder key a channel is opened with', () => {
  const PW = 'correct horse battery';
  const idOf = async (fmk: CryptoKey | null) => {
    const k = folderHkdfKey(fmk!);
    expect(k, 'a folder key with no HKDF twin').not.toBeNull();
    expect(k!.extractable).toBe(false);
    return e2eKeyId(k!);
  };

  it('is one key by the password and by the recovery key', async () => {
    const made = await createEncryptedFolder(PW);
    const id = await idOf(made.fmk);
    expect(await idOf(await unlockWithPassword(made.marker, PW))).toBe(id);
    expect(await idOf(await unlockWithRecoveryKey(made.marker, made.recoveryKey))).toBe(id);
    expect(await idOf((await createEncryptedFolder(PW)).fmk)).not.toBe(id);

    const next = await startRekey(made.marker, { password: PW }, 'another password', {});
    expect(await idOf(next.fmk)).not.toBe(id);
    expect(await idOf(await unlockPrevious(next.marker, next.fmk))).toBe(id);
  }, 60_000);

  it('is one key in a folder whose key is the password’s own (made before 0.31)', async () => {
    const { marker } = await createMarker(PW);
    const id = await idOf(await unlockWithPassword(marker, PW));
    const up = await upgradeMarkerV1(marker, PW);
    expect(await idOf(up.fmk)).toBe(id);
    const byPassword = await unlockWithPasswordDetailed(up.marker, PW);
    expect(await idOf('fmk' in byPassword ? byPassword.fmk : null)).toBe(id);
    expect(await idOf(await unlockWithRecoveryKey(up.marker, up.recoveryKey))).toBe(id);
    expect(await unlockWithPassword(marker, 'wrong password')).toBeNull();
  }, 60_000);

  it('is the vault’s own key for a vault', async () => {
    const v = await createVault(PW);
    expect(folderHkdfKey(v.fmk)).toBe(v.fmk);
    expect(await idOf(await unlockWithPassword(v.marker, PW))).toBe(await idOf(v.fmk));
  }, 60_000);
});
