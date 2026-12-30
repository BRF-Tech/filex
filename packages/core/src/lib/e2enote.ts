/**
 * e2enote - sealing and opening the notes the computers of one encrypted
 * folder send each other over the realtime socket (#630): who is editing
 * what, what was saved, renamed, deleted. The Go half, which a mount runs, is
 * backend/internal/e2enote; both are held to its testdata/note-vectors.json,
 * written by a third implementation. The format and what a reader refuses are
 * in docs/E2E-ENCRYPTION.md ("Live notes"); how the server passes a note on is
 * in docs/REALTIME.md.
 *
 *   key    = HKDF-SHA-256(folder key, no salt, "filex-e2e-live-v1" ‖ sn), AES-256
 *   nonce  = 4 zero bytes ‖ ctr (8 bytes, big-endian)
 *   data   = "filex-e2e-live-v1" ‖ sn ‖ ctr (8 bytes, big-endian)
 *   ct     = AES-GCM(key, nonce, JSON padded with spaces to n x 256, data)
 *   key id = HKDF-SHA-256(folder key, no salt, "filex-e2e-keyid-v1"), 8 bytes
 *
 * sn is 16 random bytes a sender draws for each connection, so every key
 * seals one connection's notes and the counter is a nonce that never repeats.
 *
 * ⚠ A note is news, never the truth: whoever acts on one asks the server for
 * the file's version. The seal says "somebody who knows the folder key wrote
 * this"; WHO is the server's stamp beside it.
 *
 * The folder key comes as an HKDF key (e2ecrypto `folderHkdfKey`): the key
 * that opens files is imported for AES-GCM only and derives nothing.
 */
import { b64urlDecode, b64urlEncode } from './e2enames';

const LIVE_LABEL = 'filex-e2e-live-v1';
const KEY_ID_LABEL = 'filex-e2e-keyid-v1';
const KEY_ID_BYTES = 8;
const SN_BYTES = 16;
const TAG_BYTES = 16;
/** A note's length is rounded up to this before it is sealed. */
const PAD_TO = 256;
/** The most the server passes on, sealed. */
const MAX_SEALED = 4096;
/** How old a note may be, in milliseconds. */
export const E2E_NOTE_MAX_AGE_MS = 2 * 60 * 1000;

const ACTIONS = ['editing', 'saved', 'renamed', 'deleted', 'closed', 'rekeyed', 'invite', 'invited'] as const;
export type E2eNoteAction = (typeof ACTIONS)[number];

/**
 * What a sealed note says. Paths are inside the encrypted folder, with the
 * REAL names (also where names are encrypted), "/" between them and none in
 * front; the last part is the file's name. ⚠ Never a file's content, never a
 * key.
 */
export interface E2eNote {
  action: E2eNoteAction;
  path?: string;
  /** `renamed`: what `path` is called now. */
  new_path?: string;
  /** The server's version of the file, as the server spells it. */
  version?: string;
  /** The sender's computer. */
  host?: string;
  /** When it was sealed, in the server's time (Unix milliseconds). */
  at: number;
}

/** A note as it travels, beside its folder's path. */
export interface SealedE2eNote {
  key: string;
  sn: string;
  ctr: number;
  ct: string;
}

/** Why a note was not taken. On `other-key` the folder's key file is to be
 *  read again; every other one is to be ignored. */
export type E2eNoteProblem = 'other-key' | 'forged' | 'replay' | 'stale' | 'action' | 'closed';

export type E2eNoteResult = (
  | { ok: true; note: E2eNote }
  | { ok: false; problem: E2eNoteProblem }
) & {
  /** Notes of this sender did not arrive in between: ask the server what
   *  changed in the folder. */
  missed: boolean;
};

export class E2eNoteError extends Error {
  constructor(readonly reason: 'closed' | 'too-long' | 'action') {
    super(`e2enote: ${reason}`);
    this.name = 'E2eNoteError';
  }
}

const enc = new TextEncoder();
const dec = new TextDecoder('utf-8', { fatal: true });

function join(...parts: Uint8Array[]): Uint8Array<ArrayBuffer> {
  const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0));
  let at = 0;
  for (const p of parts) {
    out.set(p, at);
    at += p.length;
  }
  return out;
}

function be64(n: number): Uint8Array {
  const b = new Uint8Array(8);
  new DataView(b.buffer).setBigUint64(0, BigInt(n));
  return b;
}

const nonce = (ctr: number) => join(new Uint8Array(4), be64(ctr));
const additional = (sn: Uint8Array, ctr: number) => join(enc.encode(LIVE_LABEL), sn, be64(ctr));

function hkdf(info: Uint8Array<ArrayBuffer>): HkdfParams {
  return { name: 'HKDF', hash: 'SHA-256', salt: new Uint8Array(0), info };
}

function noteKey(folder: CryptoKey, sn: Uint8Array): Promise<CryptoKey> {
  return crypto.subtle.deriveKey(hkdf(join(enc.encode(LIVE_LABEL), sn)), folder, { name: 'AES-GCM', length: 256 }, false, [
    'encrypt',
    'decrypt',
  ]);
}

/**
 * Names a folder key without giving it away: 8 bytes derived from it, in
 * base64url. Two computers with the same id have the same key.
 */
export async function e2eKeyId(folder: CryptoKey): Promise<string> {
  const bits = await crypto.subtle.deriveBits(hkdf(join(enc.encode(KEY_ID_LABEL))), folder, KEY_ID_BYTES * 8);
  return b64urlEncode(new Uint8Array(bits));
}

interface Sender {
  conn: number;
  ctr: number;
  /** The newest time read from it. */
  at: number;
}

interface Connection {
  sn: Uint8Array;
  key: Promise<CryptoKey>;
  ctr: number;
}

/**
 * The notes of one encrypted folder in one page. It outlives reconnects: call
 * `joined` for every `e2e.joined`.
 */
export class E2eNoteChannel {
  private readonly seen = new Map<string, Sender>();
  private folder: CryptoKey | null;
  private mine: Connection;
  private offset = 0;
  // One at a time, in the order asked for: a note sealed after another must
  // leave after it, and one read after another must be judged after it.
  private sealing: Promise<unknown> = Promise.resolve();
  private opening: Promise<unknown> = Promise.resolve();

  private constructor(
    folder: CryptoKey,
    /** The id of the key this channel seals with. */
    readonly keyId: string,
    private readonly now: () => number,
  ) {
    this.folder = folder;
    this.mine = this.newConnection(folder);
  }

  static async open(folder: CryptoKey, now: () => number = Date.now): Promise<E2eNoteChannel> {
    return new E2eNoteChannel(folder, await e2eKeyId(folder), now);
  }

  /**
   * A new connection: what is sealed from here on has its own random bytes and
   * counts from 1, and times are the server's, whatever this computer's clock
   * says. What was read before stays remembered.
   */
  joined(serverNow: number): void {
    if (!this.folder) return;
    this.offset = serverNow - this.now();
    this.mine = this.newConnection(this.folder);
  }

  /** The folder was locked: the key is dropped. */
  close(): void {
    this.folder = null;
    this.seen.clear();
  }

  /** Seal a note, stamped with the time now. Throws E2eNoteError. */
  seal(note: Omit<E2eNote, 'at'>): Promise<SealedE2eNote> {
    const p = this.sealing.then(() => this.sealNow(note));
    this.sealing = p.catch(() => undefined);
    return p;
  }

  /** Read a note; `conn` is the connection the server stamped on it. */
  read(conn: number, sealed: SealedE2eNote): Promise<E2eNoteResult> {
    const p = this.opening.then(() => this.readNow(conn, sealed));
    this.opening = p.catch(() => undefined);
    return p;
  }

  private newConnection(folder: CryptoKey): Connection {
    const sn = crypto.getRandomValues(new Uint8Array(SN_BYTES));
    const key = noteKey(folder, sn);
    key.catch(() => undefined); // told to whoever seals
    return { sn, key, ctr: 0 };
  }

  private serverNow(): number {
    return Math.round(this.now() + this.offset);
  }

  private async sealNow(note: Omit<E2eNote, 'at'>): Promise<SealedE2eNote> {
    if (!this.folder) throw new E2eNoteError('closed');
    if (!ACTIONS.includes(note.action)) throw new E2eNoteError('action');
    // Named one by one: nothing a caller's object carries besides is sent.
    const plain = enc.encode(
      JSON.stringify({
        action: note.action,
        path: note.path || undefined,
        new_path: note.new_path || undefined,
        version: note.version || undefined,
        host: note.host || undefined,
        at: this.serverNow(),
      }),
    );
    const size = Math.ceil(plain.length / PAD_TO) * PAD_TO;
    if (size + TAG_BYTES > MAX_SEALED) throw new E2eNoteError('too-long');
    const padded = new Uint8Array(size).fill(0x20);
    padded.set(plain);
    const mine = this.mine;
    const ctr = ++mine.ctr;
    const ct = await crypto.subtle.encrypt(
      { name: 'AES-GCM', iv: nonce(ctr), additionalData: additional(mine.sn, ctr) },
      await mine.key,
      padded,
    );
    return { key: this.keyId, sn: b64urlEncode(mine.sn), ctr, ct: b64urlEncode(new Uint8Array(ct)) };
  }

  private async readNow(conn: number, s: SealedE2eNote): Promise<E2eNoteResult> {
    const refuse = (problem: E2eNoteProblem, missed = false): E2eNoteResult => ({ ok: false, problem, missed });
    const folder = this.folder;
    if (!folder) return refuse('closed');
    if (s.key !== this.keyId) return refuse('other-key');
    // b64urlDecode reads one spelling only: a second one of the same sn would
    // be a second counter for it.
    const sn = typeof s.sn === 'string' ? b64urlDecode(s.sn) : null;
    const ct = typeof s.ct === 'string' ? b64urlDecode(s.ct) : null;
    if (sn?.length !== SN_BYTES || !ct || ct.length <= TAG_BYTES || ct.length > MAX_SEALED || !Number.isSafeInteger(s.ctr) || s.ctr < 1) {
      return refuse('forged');
    }
    let from = this.seen.get(s.sn);
    // An sn belongs to the connection it was first read from: somebody else
    // who knows the key could otherwise run its counter up and silence it.
    if (from && (from.conn !== conn || s.ctr <= from.ctr)) return refuse('replay');
    let plain: Uint8Array;
    try {
      plain = new Uint8Array(
        await crypto.subtle.decrypt(
          { name: 'AES-GCM', iv: nonce(s.ctr), additionalData: additional(sn, s.ctr) },
          await noteKey(folder, sn),
          new Uint8Array(ct),
        ),
      );
    } catch {
      return refuse('forged');
    }
    if (!this.folder) return refuse('closed'); // locked meanwhile
    // Sealed by a member. Its counter counts from here on, whatever it says.
    this.forgetOld();
    let missed = false;
    if (from) {
      missed = s.ctr !== from.ctr + 1;
      from.ctr = s.ctr;
    } else {
      from = { conn, ctr: s.ctr, at: 0 };
      this.seen.set(s.sn, from);
    }
    const note = parseNote(plain);
    if (!note) {
      from.at = Math.max(from.at, this.serverNow());
      return refuse('forged', missed);
    }
    from.at = Math.max(from.at, note.at);
    if (Math.abs(this.serverNow() - note.at) > E2E_NOTE_MAX_AGE_MS) return refuse('stale', missed);
    // A newer filex says something this one does not know.
    if (!ACTIONS.includes(note.action)) return refuse('action', missed);
    return { ok: true, note, missed };
  }

  /** Drop senders silent for so long that every note they sent is refused by
   *  its age: every reconnect of every member is a new sn. */
  private forgetOld(): void {
    const old = this.serverNow() - 2 * E2E_NOTE_MAX_AGE_MS;
    for (const [sn, s] of this.seen) if (s.at < old) this.seen.delete(sn);
  }
}

function parseNote(plain: Uint8Array): E2eNote | null {
  if (plain.length % PAD_TO !== 0) return null;
  let v: unknown;
  try {
    v = JSON.parse(dec.decode(plain));
  } catch {
    return null;
  }
  if (!v || typeof v !== 'object' || Array.isArray(v)) return null;
  const o = v as Record<string, unknown>;
  if (typeof o.action !== 'string' || !Number.isSafeInteger(o.at)) return null;
  const note: E2eNote = { action: o.action as E2eNoteAction, at: o.at as number };
  for (const k of ['path', 'new_path', 'version', 'host'] as const) {
    const s = o[k];
    if (s === undefined) continue;
    if (typeof s !== 'string') return null;
    note[k] = s;
  }
  return note;
}
