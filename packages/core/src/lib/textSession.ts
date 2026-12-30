/**
 * textSession - a member of a text's editing session, on a page (#630): what
 * filex's own editor and an app's session (lib/coeditSession) have in common
 * is there, and what a text needs besides is here. The command line's member
 * is backend/internal/coeditclient.
 *
 * Three texts are kept apart, and this always holds:
 *
 *   the log's text + sent + waiting  =  the text on screen
 *
 *   - what is typed goes into `waiting`; one change at a time is on its way
 *     (`sent`), and what was typed meanwhile goes as the next one;
 *   - what others wrote moves `sent` and `waiting` past it (lib/textOt), and
 *     goes into the editor as a change, so the cursor stays where it was;
 *   - the membership may end - a long cut, a new folder key, a restarted
 *     server - and the text on screen does not: the page joins again by
 *     itself. In the same session it reads on from where it was, and finds
 *     its own change in the log if that had arrived after all. In another
 *     session it compares the text it had with the one there is now and puts
 *     in what was not placed;
 *   - until everything is placed it is also kept in this browser
 *     (lib/coeditOutbox, sealed in an encrypted folder), for the next opening
 *     of the file;
 *   - a save is the log's text up to an entry, written by the page: in an
 *     encrypted folder the server only ever gets it sealed.
 */
import { openOutboxBody, sealOutboxBody, memoryOutbox, type OutboxRecord, type OutboxStore } from './coeditOutbox';
import {
  CoEditSession,
  refusalOf,
  transient,
  type CoEditEvents,
  type CoEditOptions,
  type CoEditTransport,
} from './coeditSession';
import { BridgeFailure } from './appBridge';
import { changeSize, diffTexts } from './textDiff';
import { applyOp, codePoints, composeOps, isNoop, parseTextOp, transformOps, type TextOp } from './textOt';

/** The largest text edited together: the server's limit (BACKEND.md). */
export const MAX_TOGETHER_BYTES = 5 << 20;

export interface TextTransport extends CoEditTransport {
  /** `bytes` over the session's file: the text of the log up to `through`. */
  save(sid: string, member: { client: string; token: string }, through: number, bytes: Uint8Array, e2e: boolean): Promise<Record<string, unknown>>;
}

/** An encrypted folder's half, in the page that has the folder open. */
export interface TextDoor {
  /** null: the folder is locked now. */
  keys(): { fmk: CryptoKey; previous: CryptoKey | null } | null;
  /** The bytes as a file of the folder; null: locked now. */
  seal(bytes: Uint8Array): Promise<Uint8Array | null>;
}

export interface TextPerson {
  client: string;
  user: string;
  name: string;
  canEdit: boolean;
  me: boolean;
}

export type TextPhase =
  /** Joining for the first time. */
  | 'opening'
  | 'live'
  /** No connection, or the membership is being taken up again: typing goes on. */
  | 'away'
  /** The folder's key was changed and this page has the old one. */
  | 'need_key'
  /** Another program has the file open for editing (`message` says who). */
  | 'locked'
  /** The person was signed out. */
  | 'signed_out'
  /** It cannot go on (`message`); the text stays on screen. */
  | 'stopped';

export interface TextState {
  phase: TextPhase;
  /** The server's sentence, where it said one. */
  message: string;
  people: TextPerson[];
  canEdit: boolean;
  /** Something typed here is not in the session's log yet. */
  pending: boolean;
  /** The file does not hold everything the text does. */
  unsaved: boolean;
  saving: boolean;
  /** The last save failed: the server's sentence, '' where it said none. */
  saveError: string | null;
  /** The name of the file beside the original the saves go to. */
  conflict: string;
  /** Text written at an earlier opening was put in. */
  restored: boolean;
}

export interface TextEvents {
  /** The whole text: the editor starts with it. */
  text(text: string): void;
  /** A change that was not made in this editor, of the text it shows. */
  change(op: TextOp): void;
  state(s: TextState): void;
  /** Where another member's cursor is (`anchor` to `head`, in characters); null: gone. */
  cursor(client: string, at: { anchor: number; head: number } | null): void;
  saved(r: { path: string; size?: number }): void;
}

export interface TextOptions extends Pick<CoEditOptions, 'socket' | 'setTimeout' | 'clearTimeout' | 'retryMs' | 'catchUpMs' | 'cursorGapMs' | 'readyWaitMs'> {
  path: string;
  transport: TextTransport;
  /** The file's bytes now, decrypted in an encrypted folder. */
  original: () => Promise<Uint8Array>;
  /** Given for a file of an encrypted folder. */
  door?: TextDoor | null;
  /** Only look, whatever the person may do. */
  readOnly?: boolean;
  outbox?: OutboxStore;
  /** How often unsaved work is saved by itself. */
  autosaveMs?: number;
  /** How long after a change it is kept in this browser. */
  keepMs?: number;
}

/** Why a text could not be opened together. */
export class TextNotTogether extends Error {
  constructor(
    /** The server's code, or `not_utf8`, `failed`... */
    readonly why: string,
    message = '',
  ) {
    super(message || why);
    this.name = 'TextNotTogether';
  }
}

/** What is typed here and not in the log, with the text it was typed in. */
interface Unplaced {
  base: string;
  sent: TextOp | null;
  waiting: TextOp | null;
}

/** What is kept in this browser. */
interface Kept extends Unplaced {
  v: 1;
  head: number;
  /** The members this page was: an entry of theirs after `head` is its own. */
  ids: string[];
}

/** An entry, as lib/coeditSession hands it over. */
interface LogEntry {
  seq: number;
  kind: string;
  client: string;
  body?: unknown;
  member?: Omit<TextPerson, 'me'>;
  through?: number;
}

/** The most characters one change puts in: under the relay's limit for an entry, however they are escaped. */
const MAX_INSERT = 200_000;
const JOIN_WAITS = [1000, 2000, 4000, 8000, 15000, 30000];
const MAX_UNDO = 300;

/** The change that takes back `op`, made in `text`. */
export function inverseOf(op: TextOp, text: string): TextOp {
  const out: (number | string)[] = [];
  const chars = op.some((p) => typeof p === 'number' && p < 0);
  let i = 0;
  for (const p of op) {
    if (typeof p === 'string') {
      out.push(-codePoints(p));
      continue;
    }
    let to = i;
    if (chars) for (let n = Math.abs(p); n > 0; n--) to += (text.codePointAt(to) ?? 0) > 0xffff ? 2 : 1;
    out.push(p > 0 ? p : text.slice(i, to));
    i = to;
  }
  return parseTextOp(out);
}

/** A change in two, the first putting in at most `most` characters. */
export function splitChange(op: TextOp, most: number): [TextOp, TextOp | null] {
  let room = most;
  let made = 0; // how much of the new text the first makes
  const first: (number | string)[] = [];
  for (let k = 0; k < op.length; k++) {
    const p = op[k];
    if (typeof p === 'number') {
      first.push(p);
      made += Math.max(p, 0);
      continue;
    }
    const chars = Array.from(p.length > room ? p : '');
    if (p.length <= room) {
      room -= p.length;
      first.push(p);
      made += codePoints(p);
      continue;
    }
    const now = chars.slice(0, room).join('');
    const later = chars.slice(room).join('');
    if (now) first.push(now);
    made += codePoints(now);
    const rest = op.slice(k + 1);
    // The first leaves the rest of the text alone; the second goes through it.
    for (const q of rest) if (typeof q === 'number') first.push(Math.abs(q));
    const second = [made, later, ...rest].filter((q) => q !== 0 && q !== '');
    return [parseTextOp(first), parseTextOp(second)];
  }
  return [op, null];
}

function sameOp(a: TextOp, b: TextOp): boolean {
  return a.length === b.length && a.every((p, i) => p === b[i]);
}

function orNull(op: TextOp | null): TextOp | null {
  return op && !isNoop(op) ? op : null;
}

/** A text and the changes since, made in it when somebody asks: a thousand
 *  changes of a large text are not a thousand copies of it. */
class Doc {
  private since: TextOp | null = null;
  constructor(private text: string) {}
  add(op: TextOp): void {
    this.since = this.since ? composeOps(this.since, op) : op;
    if (this.since.length > 2048) this.toString();
  }
  toString(): string {
    if (this.since) {
      this.text = applyOp(this.since, this.text);
      this.since = null;
    }
    return this.text;
  }
}

const utf8 = new TextEncoder();

export class TextSession {
  /** The log's text, up to `head`. */
  private log = new Doc('');
  private head = 0;
  private sent: TextOp | null = null;
  private waiting: TextOp | null = null;
  /** The text on screen. */
  private seen = '';
  private ids = new Set<string>();
  private s: CoEditSession | null = null;
  private sid = '';
  private doc = '';
  private owner = '';
  private readonly people = new Map<string, TextPerson>();
  /** The last entry that changed the text, and how far the file holds it. */
  private textHead = 0;
  private savedThrough = 0;
  private phase: TextPhase = 'opening';
  private message = '';
  private canEdit = false;
  private conflict = '';
  private saveError: string | null = null;
  private restored = false;
  private savesOn = false;
  private closed = false;
  private joining: Promise<void> | null = null;
  private pumping: CoEditSession | null = null;
  /** Changes typed, how many of them `sent` has, and how many are placed. */
  private typed = 0;
  private sentTyped = 0;
  private placed = 0;
  /** The folder key the last session ended under, when it was changed. */
  private staleKey: CryptoKey | null = null;
  private joinedKey: CryptoKey | null = null;
  /** Resolved when something was placed, or the membership changed. */
  private moved: (() => void)[] = [];
  private saving: Promise<boolean> | null = null;
  private wake: (() => void) | null = null;
  private keptId: number | undefined;
  private keeping: Promise<void> = Promise.resolve();
  private keepTimer: unknown = null;
  private saveTimer: unknown = null;
  private readonly timers = new Set<unknown>();
  private readonly undoing: TextOp[] = [];
  private readonly redoing: TextOp[] = [];
  private lastEdit = 0;
  /** This page, among those of the same browser: what it keeps is its own to send. */
  private readonly page = `text:${Array.from(crypto.getRandomValues(new Uint8Array(8)), (b) => b.toString(16).padStart(2, '0')).join('')}`;
  private release: (() => void) | null = null;
  private readonly outbox: OutboxStore;
  private joinError: unknown = null;
  private why = '';

  private constructor(
    private readonly o: TextOptions,
    private readonly ev: TextEvents,
  ) {
    this.outbox = o.outbox ?? memoryOutbox();
  }

  /** Opens the file's session. Throws TextNotTogether when it cannot be edited together here. */
  static async open(o: TextOptions, ev: TextEvents): Promise<TextSession> {
    const t = new TextSession(o, ev);
    t.release = t.outbox.hold(t.page);
    try {
      await t.join(true);
    } catch (e) {
      const raw = t.joinError;
      t.stop();
      if (e instanceof TextNotTogether) throw e;
      const said = (raw as { said?: unknown; message?: unknown } | null) ?? null;
      throw new TextNotTogether(refusalOf(raw)?.code || (e instanceof BridgeFailure ? e.message : 'failed'), said?.said === true && refusalOf(raw) ? String(said.message ?? '') : '');
    }
    return t;
  }

  // -------------------------------------------------------------------------
  // What the editor asks
  // -------------------------------------------------------------------------

  /** The text on screen. */
  text(): string {
    return this.seen;
  }

  /** A change made in the editor, of the text on screen. */
  edit(op: TextOp): void {
    if (isNoop(op) || this.closed) return;
    const now = Date.now();
    const back = inverseOf(op, this.seen);
    const last = this.undoing[this.undoing.length - 1];
    // Typing is taken back by the word, not by the letter.
    if (last && now - this.lastEdit < 700 && changeSize(op) === 1) this.undoing[this.undoing.length - 1] = composeOps(back, last);
    else this.undoing.push(back);
    if (this.undoing.length > MAX_UNDO) this.undoing.shift();
    this.lastEdit = now;
    this.redoing.length = 0;
    this.type(op);
  }

  /** Takes back this person's last change, and nobody else's. */
  undo(): void {
    this.step(this.undoing, this.redoing);
  }

  redo(): void {
    this.step(this.redoing, this.undoing);
  }

  private step(from: TextOp[], to: TextOp[]): void {
    const op = from.pop();
    if (!op || !this.canEdit || this.closed) return;
    this.lastEdit = 0;
    if (isNoop(op)) return this.step(from, to);
    to.push(inverseOf(op, this.seen));
    this.type(op);
    this.ev.change(op);
  }

  private type(op: TextOp): void {
    this.seen = applyOp(op, this.seen);
    this.waiting = orNull(this.waiting ? composeOps(this.waiting, op) : op);
    this.typed++;
    this.keepSoon();
    this.say();
    void this.pump();
  }

  /** Where this person's cursor is, in characters. */
  cursor(anchor: number, head: number): void {
    this.s?.cursor({ anchor, head });
  }

  /**
   * Save now: everything typed until this call. Resolves true once the file
   * holds it; without a connection it is saved when there is one.
   */
  async save(): Promise<boolean> {
    if (!this.canEdit || this.closed) return false;
    this.savesOn = true;
    this.saveError = null;
    this.say();
    // One at a time; the one that waits its turn takes what is there then.
    while (this.saving) await this.saving;
    if (!this.savesOn) return this.saveError === null && !this.unsaved();
    this.saving = this.write().finally(() => {
      this.saving = null;
      this.say();
    });
    this.say();
    return this.saving;
  }

  private async write(): Promise<boolean> {
    for (let quiet = 0; !this.closed; ) {
      // Everything typed until now has to be in the log first. Somebody who
      // types without a pause is saved up to here.
      const upTo = this.typed;
      while ((this.sent || this.waiting) && this.placed < upTo && !this.closed && !this.over()) await this.next();
      if (this.closed || this.over()) return false;
      const s = this.s;
      if (!s || this.phase !== 'live') {
        await this.next();
        continue;
      }
      this.savesOn = false;
      if (!this.unsaved()) return true;
      const through = this.head;
      const member = s.member();
      try {
        let bytes = utf8.encode(this.log.toString());
        if (this.o.door) {
          const sealed = await this.o.door.seal(bytes);
          if (!sealed) throw new BridgeFailure('unavailable', 'locked');
          bytes = sealed as Uint8Array<ArrayBuffer>;
        }
        const r = await this.o.transport.save(this.sid, member, through, bytes, !!this.o.door);
        this.savedThrough = Math.max(this.savedThrough, through);
        this.conflict = typeof r.conflict === 'string' ? r.conflict : '';
        this.saveError = null;
        this.ev.saved({ path: typeof r.path === 'string' ? r.path : this.o.path, ...(typeof r.size === 'number' ? { size: r.size } : {}) });
        return true;
      } catch (e) {
        const ref = refusalOf(e);
        if (ref?.code === 'coedit_save_order') {
          // Somebody saved a later text meanwhile, with this one in it.
          this.savedThrough = Math.max(this.savedThrough, through);
          return true;
        }
        if (this.s !== s || ref?.code === 'coedit_gone') continue;
        if (transient(e)) {
          await this.sleep(JOIN_WAITS[Math.min(quiet++, JOIN_WAITS.length - 1)]);
          continue;
        }
        this.saveError = (e as { said?: unknown }).said === true ? String((e as Error).message) : '';
        return false;
      }
    }
    return false;
  }

  /** Whether closing the page now loses something, or leaves the file without it. */
  asks(): boolean {
    if (!this.canEdit || this.closed) return false;
    return !!(this.sent || this.waiting) || (this.unsaved() && !this.othersWrite());
  }

  /**
   * Leave: the last one who writes saves first. Resolves false when it could
   * not be saved within `waitMs`: the page is still in then. `force` leaves
   * without saving; what was not placed stays kept in this browser.
   */
  async leave(o: { waitMs?: number; force?: boolean } = {}): Promise<boolean> {
    if (this.closed) return true;
    let fine = true;
    if (this.asks() && !o.force) {
      const saved = this.save();
      fine = await Promise.race([saved, this.sleep(o.waitMs ?? 15_000).then(() => false)]);
      if (!fine) return false;
    }
    if (this.sent || this.waiting) await this.keepNow();
    const s = this.s;
    this.stop();
    await s?.leave();
    return fine;
  }

  /** The page is going away now: nothing can be waited for. */
  leaveNow(): void {
    if (this.sent || this.waiting) void this.keepNow();
    const s = this.s;
    this.stop();
    void s?.leave({ keepalive: true });
  }

  /** The folder's key was read again (a password was given): go on. */
  keyChanged(): void {
    if (this.phase === 'need_key') this.wakeUp();
  }

  // -------------------------------------------------------------------------
  // The membership
  // -------------------------------------------------------------------------

  private async join(first: boolean): Promise<void> {
    const early: unknown[] = [];
    let live = false;
    let s: CoEditSession | null = null;
    const mine = () => s !== null && this.s === s && !this.closed;
    const ev: CoEditEvents = {
      entry: (e) => {
        if (!live) early.push(e);
        else if (mine()) this.take(e);
      },
      cursor: (c) => {
        if (mine()) this.ev.cursor(c.client, readCursor(c.cursor));
      },
      ended: (why) => {
        this.why = why;
      },
      dropped: (d) => {
        if (mine()) this.dropped(d.reason === 'broken' ? 'broken' : this.why || 'gone');
        else early.length = 0;
      },
      rekey: () => {
        if (mine() && this.unsaved()) void this.save();
      },
      line: (up) => {
        if (!mine() || (this.phase !== 'live' && this.phase !== 'away')) return;
        this.phase = up ? 'live' : 'away';
        if (up) this.tell();
        this.say();
      },
    };
    this.joinError = null;
    this.why = '';
    // The key was changed: joining with the old one would start a session
    // nobody else can open, and save a file nobody else can read.
    const key = this.o.door?.keys()?.fmk ?? null;
    if (this.staleKey && key === this.staleKey) throw new BridgeFailure('unavailable', 'locked');
    const { door, transport } = this.o;
    const t: CoEditTransport = {
      ...transport,
      join: async (path, extra) => {
        try {
          const ans = await transport.join(path, extra);
          this.doc = String(ans.doc ?? '');
          this.owner = String(ans.owner ?? '');
          return ans;
        } catch (e) {
          this.joinError = e;
          throw e;
        }
      },
    };
    s = await CoEditSession.join(t, this.o.path, ev, {
      text: true,
      outbox: this.outbox,
      ...(door ? { folder: () => door.keys() } : {}),
      socket: this.o.socket,
      setTimeout: this.o.setTimeout,
      clearTimeout: this.o.clearTimeout,
      retryMs: this.o.retryMs,
      catchUpMs: this.o.catchUpMs,
      cursorGapMs: this.o.cursorGapMs,
      readyWaitMs: this.o.readyWaitMs,
    });
    try {
      if (this.closed) throw new TextNotTogether('gone');
      const hello = s.hello();
      const kept = first ? await this.keptBefore() : [];
      const same = kept.find((k) => k.sid === hello.session);
      const before = first ? null : { base: this.log.toString(), sent: this.sent, waiting: this.waiting };
      if (same) {
        // The session this browser was in is still there: on from where it was.
        this.sid = hello.session;
        this.log = new Doc(same.body.base);
        this.head = this.textHead = same.body.head;
        this.sent = orNull(same.body.sent);
        this.waiting = orNull(same.body.waiting);
        this.ids = new Set(same.body.ids);
        this.seen = [this.sent, this.waiting].reduce((x, op) => (op ? applyOp(op, x) : x), same.body.base);
        this.restored = !!(this.sent || this.waiting);
      }
      const goesOn = this.sid === hello.session;
      let fresh = '';
      if (!goesOn || hello.created) fresh = await this.baseOf(s, hello.created);
      s.subscribe(0);
      await s.reached(hello.head);
      if (this.closed) throw new TextNotTogether('gone');

      // Entries up to the head, then live ones: `take` from here on.
      this.people.clear();
      const old = this.seen;
      if (!goesOn) {
        this.sid = hello.session;
        this.log = new Doc(fresh);
        this.head = 0;
        this.textHead = 0;
        this.savedThrough = 0;
        this.sent = this.waiting = null;
        this.ids = new Set();
        this.conflict = '';
      }
      this.s = s;
      this.joinedKey = key;
      this.ids.add(hello.me.client);
      this.canEdit = hello.me.canEdit && !this.o.readOnly;
      if (!goesOn) {
        // The text there is now, whole.
        while (early.length > 0) this.take(early.shift(), true);
        if (this.over()) throw new TextNotTogether('broken');
        this.seen = this.log.toString();
        if (before && (before.sent || before.waiting)) this.putBack(before, false);
      }
      for (const k of kept) if (k !== same) this.restored = this.putBack(k.body, true) || this.restored;
      if (first) this.ev.text(this.seen);
      else if (!goesOn && old !== this.seen) {
        const op = diffTexts(old, this.seen);
        this.moveUndo(op);
        this.ev.change(op);
      }
      live = true;
      this.phase = 'live';
      this.message = '';
      while (early.length > 0) this.take(early.shift());
      for (const k of kept) await this.outbox.remove(k.id).catch(() => undefined);
      this.keepSoon();
      this.tell();
      this.say();
      if (this.s === s) {
        void this.pump();
      }
    } catch (e) {
      if (this.s === s) this.s = null;
      void s.leave();
      throw e;
    }
  }

  /** The text a session starts from: read by the one who starts it, for all. */
  private async baseOf(s: CoEditSession, created: boolean): Promise<string> {
    let bytes: Uint8Array;
    if (created) bytes = await this.o.original();
    else bytes = new Uint8Array(await s.getBlob('base'));
    if (bytes.byteLength > MAX_TOGETHER_BYTES) throw new TextNotTogether('coedit_too_large');
    let text: string;
    try {
      // A byte order mark is part of the text, as the line ends are.
      text = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes);
    } catch {
      throw new TextNotTogether('not_utf8');
    }
    if (created) await s.putBlob('base', bytes.slice().buffer as ArrayBuffer);
    return text;
  }

  /** The membership ended. The text stays, and the page joins again. */
  private dropped(why: string): void {
    this.s = null;
    if (why === 'rekeyed') this.staleKey = this.joinedKey;
    this.tell();
    for (const c of this.people.keys()) this.ev.cursor(c, null);
    this.people.clear();
    if (why === 'broken') {
      this.phase = 'stopped';
      this.say();
      return;
    }
    this.phase = why === 'signed_out' ? 'signed_out' : 'away';
    this.say();
    if (why !== 'signed_out') this.rejoin();
  }

  private rejoin(): void {
    if (this.joining || this.closed) return;
    this.joining = this.joinAgain().finally(() => {
      this.joining = null;
      // Dropped again while it was joining.
      if (!this.s && this.phase === 'away' && !this.closed) this.rejoin();
    });
  }

  private async joinAgain(): Promise<void> {
    for (let i = 0; !this.closed; i++) {
      try {
        await this.join(false);
        return;
      } catch (e) {
        if (this.closed) return;
        const ref = refusalOf(this.joinError);
        const said = this.joinError && (this.joinError as { said?: unknown }).said === true ? String((this.joinError as Error).message) : '';
        const word = e instanceof Error ? e.message : '';
        if (ref?.status === 401) {
          this.phase = 'signed_out';
          this.say();
          return;
        }
        if (!this.joinError && (word === 'forged' || word === 'locked')) {
          this.phase = 'need_key';
        } else if (ref?.code === 'coedit_locked') {
          this.phase = 'locked';
          this.message = said;
        } else if (this.joinError && !transient(this.joinError) && ref?.code !== 'coedit_busy' && ref?.code !== 'coedit_not_ready' && ref?.code !== 'coedit_gone' && ref?.code !== 'coedit_full') {
          this.phase = 'stopped';
          this.message = said;
          this.say();
          return;
        } else if (e instanceof TextNotTogether) {
          this.phase = 'stopped';
          this.say();
          return;
        } else {
          this.phase = 'away';
        }
        this.say();
        await this.sleep(JOIN_WAITS[Math.min(i, JOIN_WAITS.length - 1)]);
      }
    }
  }

  /**
   * What was typed in another session's text, put into this one: the text it
   * was typed in is compared with the one there is now, and the change is
   * moved past the difference. What had been placed - and is in the file for
   * that reason - is told by the smaller difference, and not put in twice.
   */
  private putBack(u: Unplaced, undoable: boolean): boolean {
    let base = u.base;
    const steps = [u.sent, u.waiting].filter((op): op is TextOp => !!op);
    let best: { d: TextOp; left: TextOp[] } | null = null;
    for (let i = 0; i <= steps.length; i++) {
      const d = diffTexts(base, this.seen);
      if (!best || changeSize(d) < changeSize(best.d)) best = { d, left: steps.slice(i) };
      if (i < steps.length) base = applyOp(steps[i], base);
    }
    let any = false;
    let { d } = best!;
    for (const op of best!.left) {
      const [d2, moved] = transformOps(d, op);
      d = d2;
      if (isNoop(moved)) continue;
      if (undoable) this.undoing.push(inverseOf(moved, this.seen));
      this.seen = applyOp(moved, this.seen);
      this.waiting = orNull(this.waiting ? composeOps(this.waiting, moved) : moved);
      any = true;
    }
    return any;
  }

  // -------------------------------------------------------------------------
  // The log
  // -------------------------------------------------------------------------

  /** An entry, in order. ⚠ Never throws: the session's reader waits for it. */
  private take(e: unknown, building = false): void {
    try {
      this.read(e as LogEntry, building);
    } catch {
      // A change that does not fit the text: the texts would not be the same.
      const s = this.s;
      this.s = null;
      this.phase = 'stopped';
      this.tell();
      this.say();
      void s?.leave();
    }
  }

  private read(e: LogEntry, building: boolean): void {
    if (this.phase === 'stopped') return;
    switch (e.kind) {
      case 'join':
        if (e.member) {
          const m = e.member;
          this.people.set(m.client, { client: m.client, user: m.user, name: m.name, canEdit: m.canEdit, me: m.client === this.s?.hello().me.client });
        }
        break;
      case 'leave':
        this.people.delete(e.client);
        if (!building) this.ev.cursor(e.client, null);
        break;
      case 'saved':
        this.savedThrough = Math.max(this.savedThrough, e.through ?? 0);
        break;
      case 'text':
        if (e.seq > this.head) this.change(parseTextOp(e.body), e.client, building);
        if (e.seq > this.textHead) this.textHead = e.seq;
        break;
    }
    this.head = Math.max(this.head, e.seq);
    if (!building) {
      this.autosave();
      this.say();
    }
  }

  private change(op: TextOp, client: string, building: boolean): void {
    if (!building && this.ids.has(client) && (this.sent || this.waiting)) {
      this.landed(op);
      return;
    }
    this.log.add(op);
    if (building) return;
    let theirs = op;
    // What is in the log stands first.
    if (this.sent) {
      const [t, mine] = transformOps(theirs, this.sent);
      theirs = t;
      this.sent = orNull(mine);
    }
    if (this.waiting) {
      const [t, mine] = transformOps(theirs, this.waiting);
      theirs = t;
      this.waiting = orNull(mine);
    }
    if (isNoop(theirs)) return;
    this.seen = applyOp(theirs, this.seen);
    this.moveUndo(theirs);
    this.ev.change(theirs);
    this.keepSoon();
  }

  /** This page's own change is in the log. */
  private landed(op: TextOp): void {
    const was = this.sent ?? this.waiting!;
    if (this.sent) this.sent = null;
    else this.waiting = null;
    this.placed = this.sentTyped;
    if (sameOp(op, was)) {
      this.log.add(op);
    } else {
      // What was kept in this browser is older than what was sent: the log knows better.
      const before = this.log.toString();
      this.log.add(op);
      const now = this.log.toString();
      if (this.waiting) this.waiting = orNull(transformOps(diffTexts(applyOp(was, before), now), this.waiting)[1]);
      const seen = this.waiting ? applyOp(this.waiting, now) : now;
      if (seen !== this.seen) {
        const d = diffTexts(this.seen, seen);
        this.seen = seen;
        this.moveUndo(d);
        this.ev.change(d);
      }
    }
    this.keepSoon();
    this.tell();
  }

  private moveUndo(theirs: TextOp): void {
    for (const stack of [this.undoing, this.redoing]) {
      let op = theirs;
      for (let i = stack.length - 1; i >= 0; i--) {
        const [t, mine] = transformOps(op, stack[i]);
        op = t;
        stack[i] = mine;
      }
    }
  }

  /** Sends what is waiting, one change at a time, while there is a membership. */
  private async pump(): Promise<void> {
    const s = this.s;
    if (!s || this.pumping === s) return;
    this.pumping = s;
    const going = () => this.s === s && !this.closed && this.canEdit;
    try {
      while (going() && (this.sent || this.waiting)) {
        if (!this.sent) {
          const [now, later] = splitChange(this.waiting!, MAX_INSERT);
          this.sent = now;
          this.waiting = orNull(later);
          this.sentTyped = later ? this.placed : this.typed;
        }
        try {
          await s.appendText(() => (going() && this.sent ? this.sent : undefined));
        } catch (e) {
          if (!going()) return; // `dropped` goes on from here
          const word = e instanceof BridgeFailure ? e.message : '';
          if (word === 'busy' || word === 'behind') {
            await this.sleep(1000);
            continue;
          }
          // Refused for what it is: no longer allowed to write, a full log.
          this.phase = 'stopped';
          this.tell();
          return;
        }
        // Placed; it counts once it was read, in its place.
        while (going() && this.sent) await this.next();
      }
    } finally {
      if (this.pumping === s) this.pumping = null;
      this.say();
    }
  }

  /** The next time something is placed, or the membership changes. */
  private next(): Promise<void> {
    return new Promise((resolve) => this.moved.push(resolve));
  }

  private tell(): void {
    for (const f of this.moved.splice(0)) f();
  }

  // -------------------------------------------------------------------------
  // Saving by itself, keeping, state
  // -------------------------------------------------------------------------

  private unsaved(): boolean {
    return !!(this.sent || this.waiting) || this.textHead > this.savedThrough;
  }

  private over(): boolean {
    return this.phase === 'stopped' || this.phase === 'signed_out';
  }

  private writers(): TextPerson[] {
    return [...this.people.values()].filter((p) => p.canEdit);
  }

  private othersWrite(): boolean {
    return this.writers().some((p) => !p.me);
  }

  /** The first member who writes saves, now and then, while there is something to save. */
  private autosave(): void {
    if (this.saveTimer !== null || !this.canEdit || !this.unsaved()) return;
    this.saveTimer = this.later(() => {
      this.saveTimer = null;
      if (this.closed || !this.unsaved()) return;
      if (this.writers()[0]?.me) void this.save();
      else this.autosave();
    }, this.o.autosaveMs ?? 600_000);
  }

  private keepSoon(): void {
    if (this.keepTimer !== null || this.closed) return;
    // At once, so that a tab that goes loses nothing; what is typed while one
    // write is on its way goes with the next. A large text is not written for
    // every word.
    this.keepTimer = this.later(() => {
      void this.keeping.then(() => {
        this.keepTimer = null;
        if (!this.closed) void this.keepNow();
      });
    }, this.o.keepMs ?? (this.seen.length > 500_000 ? 3500 : this.seen.length > 50_000 ? 700 : 0));
  }

  private keepNow(): Promise<void> {
    const now: Kept | null =
      this.sent || this.waiting
        ? { v: 1, base: this.log.toString(), head: this.head, sent: this.sent, waiting: this.waiting, ids: [...this.ids] }
        : null;
    const { doc, owner, sid, head } = this;
    const run = this.keeping.then(() => this.keep(now, { doc, owner, sid, head }));
    this.keeping = run.catch(() => undefined);
    return this.keeping;
  }

  private async keep(now: Kept | null, at: { doc: string; owner: string; sid: string; head: number }): Promise<void> {
    const old = this.keptId;
    if (now && at.doc && at.owner) {
      const keys = this.o.door?.keys();
      // A folder locked meanwhile: what was kept before stays as it is.
      if (this.o.door && !keys) return;
      this.keptId = await this.outbox.add({
        doc: at.doc, owner: at.owner, sid: at.sid, client: this.page, path: this.o.path, changesBase: at.head, at: Date.now(), kind: 'text',
        body: keys ? await sealOutboxBody(keys.fmk, at.doc, now) : JSON.stringify(now), sealed: !!keys,
      });
    } else this.keptId = undefined;
    if (old !== undefined) await this.outbox.remove(old).catch(() => undefined);
  }

  /** What earlier openings of this file left in this browser, of this person. */
  private async keptBefore(): Promise<{ id: number; sid: string; body: Kept }[]> {
    const out: { id: number; sid: string; body: Kept }[] = [];
    if (this.o.readOnly) return out;
    for (const r of await this.outbox.listPath(this.o.path).catch(() => [] as OutboxRecord[])) {
      if (r.kind !== 'text' || r.id === undefined || r.doc !== this.doc || r.owner !== this.owner || !this.owner) continue;
      if (await this.outbox.live(r.client).catch(() => false)) continue;
      const keys = this.o.door?.keys();
      let body: unknown;
      if (r.sealed) body = await openOutboxBody(keys ? [keys.fmk, keys.previous].filter((k): k is CryptoKey => !!k) : [], r.doc, r.body);
      else {
        try {
          body = JSON.parse(r.body);
        } catch {
          body = undefined;
        }
      }
      const k = readKept(body);
      if (k) out.push({ id: r.id, sid: r.sid, body: k });
    }
    return out;
  }

  private said = '';

  private say(): void {
    if (this.closed) return;
    const s: TextState = {
      phase: this.phase,
      message: this.message,
      people: [...this.people.values()],
      canEdit: this.canEdit && this.phase !== 'stopped',
      pending: !!(this.sent || this.waiting),
      unsaved: this.unsaved(),
      saving: !!this.saving,
      saveError: this.saveError,
      conflict: this.conflict,
      restored: this.restored,
    };
    const word = JSON.stringify(s);
    if (word === this.said) return;
    this.said = word;
    this.ev.state(s);
  }

  private later(fn: () => void, ms: number): unknown {
    const h: unknown = (this.o.setTimeout ?? setTimeout)(() => {
      this.timers.delete(h);
      fn();
    }, ms);
    this.timers.add(h);
    return h;
  }

  /** A wait that a connection, a new key or the end cuts short. */
  private sleep(ms: number): Promise<void> {
    return new Promise((resolve) => {
      let done = false;
      const end = () => {
        if (done) return;
        done = true;
        resolve();
      };
      this.later(end, ms);
      const next = this.wake;
      this.wake = () => {
        next?.();
        end();
      };
    });
  }

  private wakeUp(): void {
    const w = this.wake;
    this.wake = null;
    w?.();
  }

  private stop(): void {
    this.closed = true;
    for (const h of this.timers) (this.o.clearTimeout ?? ((x: unknown) => clearTimeout(x as ReturnType<typeof setTimeout>)))(h);
    this.timers.clear();
    this.wakeUp();
    this.tell();
    // Released once the last of it is kept: another page may take it then.
    void this.keeping.then(() => this.release?.());
  }
}

function readKept(v: unknown): Kept | null {
  const k = v as Partial<Kept> | null | undefined;
  if (!k || k.v !== 1 || typeof k.base !== 'string' || typeof k.head !== 'number' || !Array.isArray(k.ids)) return null;
  try {
    const sent = k.sent ? parseTextOp(k.sent) : null;
    const waiting = k.waiting ? parseTextOp(k.waiting) : null;
    let text = k.base;
    for (const op of [sent, waiting]) if (op) text = applyOp(op, text);
    return { v: 1, base: k.base, head: k.head, sent, waiting, ids: k.ids.filter((c): c is string => typeof c === 'string') };
  } catch {
    return null;
  }
}

function readCursor(v: unknown): { anchor: number; head: number } | null {
  const c = v as { anchor?: unknown; head?: unknown } | null;
  const ok = (n: unknown): n is number => typeof n === 'number' && Number.isSafeInteger(n) && n >= 0;
  return c && ok(c.anchor) && ok(c.head) ? { anchor: c.anchor, head: c.head } : null;
}
