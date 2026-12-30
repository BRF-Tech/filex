/**
 * e2eLive - the live channels of the encrypted folders that are open in one
 * page (#630): joined when a folder is unlocked, left when it is locked. What
 * a note may say and how it is sealed is lib/e2enote; the socket is the page's
 * own (lib/realtime). docs/E2E-ENCRYPTION.md, "Live notes".
 *
 * Nothing here is ever the truth: `missed` and `otherKey` mean "ask the
 * server", and a page whose channel never opens finds everything out by
 * asking.
 */
import type { E2eJoinedMessage, E2eLeftMessage, E2eMember, E2eNoteMessage } from './realtime';
import { E2eNoteChannel, type E2eNote } from './e2enote';
import { folderHkdfKey } from './e2ecrypto';

export interface E2eLiveSocket {
  joinE2e(root: string): void;
  leaveE2e(root: string): void;
  sendE2eNote(root: string, note: Awaited<ReturnType<E2eNoteChannel['seal']>>): boolean;
}

export interface E2eLiveEvents {
  note(root: string, note: E2eNote, from: E2eMember): void;
  /** Something may not have been heard: ask the server. */
  missed(root: string): void;
  /** Somebody seals with another folder key: read the key file again. */
  otherKey(root: string): void;
}

/** One question about the key file for however many notes ask it. Whoever may
 *  read the folder can name any key, and must not make every page ask. */
const OTHER_KEY_EVERY_MS = 10_000;

interface Room {
  fmk: CryptoKey;
  channel: E2eNoteChannel | null;
  member: boolean;
  /** It has been a member before: a new membership may have missed something. */
  before: boolean;
  askedKeyAt: number;
  again: boolean;
}

export class E2eLive {
  private readonly rooms = new Map<string, Room>();
  /** The server's clock minus this page's, from the last `e2e.joined`. */
  private offset = 0;

  constructor(
    private readonly socket: E2eLiveSocket,
    private readonly ev: E2eLiveEvents,
    private readonly now: () => number = Date.now,
  ) {}

  /** The folders open in this page now, with their keys. */
  sync(open: Map<string, CryptoKey>): void {
    for (const root of [...this.rooms.keys()]) if (!open.has(root)) this.close(root);
    for (const [root, fmk] of open) void this.open(root, fmk);
  }

  async open(root: string, fmk: CryptoKey): Promise<void> {
    const was = this.rooms.get(root);
    if (was?.fmk === fmk) return;
    const room: Room = { fmk, channel: null, member: was?.member ?? false, before: was?.before ?? false, askedKeyAt: 0, again: false };
    was?.channel?.close();
    this.rooms.set(root, room);
    const channel = await this.channel(fmk);
    if (!channel) return;
    if (this.rooms.get(root) !== room) {
      channel.close();
      return;
    }
    room.channel = channel;
    if (!was) this.socket.joinE2e(root);
  }

  close(root: string): void {
    const room = this.rooms.get(root);
    if (!room) return;
    this.rooms.delete(root);
    room.channel?.close();
    this.socket.leaveE2e(root);
  }

  closeAll(): void {
    for (const root of [...this.rooms.keys()]) this.close(root);
  }

  /** Others can hear this page now. */
  isMember(root: string): boolean {
    return this.rooms.get(root)?.member === true;
  }

  /** Join again where the server could not decide a moment ago. */
  tick(): void {
    for (const [root, room] of this.rooms) {
      if (!room.again) continue;
      room.again = false;
      this.socket.joinE2e(root);
    }
  }

  /** false: nobody heard it. They find out from the server. */
  async send(root: string, note: Omit<E2eNote, 'at'>): Promise<boolean> {
    const room = this.rooms.get(root);
    if (!room?.channel || !room.member) return false;
    return this.put(root, room.channel, note);
  }

  /** The folder has a new key: said under the one the others still have. */
  async rekeyed(root: string, previous: CryptoKey): Promise<boolean> {
    if (!this.isMember(root)) return false;
    const channel = await this.channel(previous);
    if (!channel) return false;
    try {
      return await this.put(root, channel, { action: 'rekeyed' });
    } finally {
      channel.close();
    }
  }

  joined(m: E2eJoinedMessage): void {
    const room = this.rooms.get(m.path);
    if (!room) return;
    this.offset = m.now - this.now();
    room.channel?.joined(m.now);
    room.member = true;
    if (room.before) this.ev.missed(m.path);
    room.before = true;
  }

  left(m: E2eLeftMessage): void {
    const room = this.rooms.get(m.path);
    if (!room) return;
    room.member = false;
    room.again = m.error === 'unavailable';
  }

  /** The socket went: a member again when `joined` says so. */
  offline(): void {
    for (const room of this.rooms.values()) room.member = false;
  }

  async take(m: E2eNoteMessage): Promise<void> {
    const room = this.rooms.get(m.path);
    if (!room?.channel) return;
    const r = await room.channel.read(m.from.conn, m);
    if (this.rooms.get(m.path) !== room) return;
    if (r.ok) this.ev.note(m.path, r.note, m.from);
    else if (r.problem === 'other-key' && this.now() - room.askedKeyAt >= OTHER_KEY_EVERY_MS) {
      room.askedKeyAt = this.now();
      this.ev.otherKey(m.path);
    }
    if (r.missed) this.ev.missed(m.path);
  }

  private async channel(fmk: CryptoKey): Promise<E2eNoteChannel | null> {
    const twin = folderHkdfKey(fmk);
    if (!twin) return null;
    const channel = await E2eNoteChannel.open(twin, this.now);
    channel.joined(this.now() + this.offset);
    return channel;
  }

  private async put(root: string, channel: E2eNoteChannel, note: Omit<E2eNote, 'at'>): Promise<boolean> {
    try {
      return this.socket.sendE2eNote(root, await channel.seal(note));
    } catch {
      return false; // locked meanwhile, or a path too long for a note
    }
  }
}
