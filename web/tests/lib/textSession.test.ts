// #630 - a text edited together, on a page (lib/textSession). The relay here
// is a stand-in with the server's own rules: one order, a base that has to be
// the head, a member dropped after a long cut, a session that ends with its
// last member once everything is saved, a key that is stored sealed.
//
// Two of these were measured in a browser first and lost text:
//   - a cut longer than the relay keeps a member (45 s): what was typed
//     meanwhile, and a change whose answer never came;
//   - the folder's key changed while the file is open.
import { afterEach, describe, expect, it } from 'vitest';
import { memoryOutbox, type OutboxStore } from '../../../packages/core/src/lib/coeditOutbox';
import type { CoEditSocket } from '../../../packages/core/src/lib/coeditSession';
import { TextNotTogether, TextSession, type TextDoor, type TextState, type TextTransport } from '../../../packages/core/src/lib/textSession';
import { bytesToB64 } from '../../../packages/core/src/lib/e2ecrypto';
import { applyOp, codePoints, textChange, type TextOp } from '../../../packages/core/src/lib/textOt';
import { rewrapSessionKey } from '../../../packages/core/src/lib/e2eoffice';

const DOC = 'd0c'.repeat(16);
const enc = new TextEncoder();
const dec = new TextDecoder('utf-8', { ignoreBOM: true });

function refusal(status: number, code: string, extra: Record<string, unknown> = {}) {
  return Object.assign(new Error(`said: ${code}`), { status, code, detail: JSON.stringify({ error: code, ...extra }), said: true });
}
const noAnswer = () => Object.assign(new Error('network'), { said: true, detail: 'Failed to fetch' });
const folderKey = () => crypto.subtle.importKey('raw', crypto.getRandomValues(new Uint8Array(32)), 'AES-GCM', false, ['encrypt', 'decrypt']);

interface Member {
  client: string;
  token: string;
  name: string;
  canEdit: boolean;
  sock: Sock | null;
}

class Sock implements CoEditSocket {
  readyState = 0;
  onopen: ((ev: unknown) => void) | null = null;
  onmessage: ((ev: { data: unknown }) => void) | null = null;
  onclose: ((ev: unknown) => void) | null = null;
  onerror: ((ev: unknown) => void) | null = null;
  sent: string[] = [];
  constructor(private readonly server: Server, private readonly ticket: string) {}
  send(data: string) {
    this.sent.push(data);
    const m = JSON.parse(data);
    if (m.type === 'subscribe') this.server.subscribe(this, this.ticket, m.from);
    if (m.type === 'cursor') this.server.cursor(this.ticket, m);
  }
  close() {
    this.readyState = 3;
  }
  deliver(frame: unknown) {
    if (this.readyState === 1) this.onmessage?.({ data: JSON.stringify(frame) });
  }
  drop() {
    this.readyState = 3;
    this.onclose?.({});
  }
}

/** One file and its session, on a server. */
class Server {
  file: Uint8Array;
  sid = '';
  n = 0;
  log: Record<string, unknown>[] = [];
  members = new Map<string, Member>();
  blobs = new Map<string, Uint8Array>();
  sealedKey = '';
  raw = new Uint8Array(32);
  textHead = 0;
  saved = 0;
  canEdit = true;
  /** Everything a page sent, as text: no plaintext may be in it (encrypted). */
  seen: string[] = [];
  saves: Uint8Array[] = [];
  refuseSave: unknown = null;
  refuseJoin: unknown = null;
  /** Says a server's key for a file of an encrypted folder. */
  lies = false;
  constructor(readonly mode: 'server' | 'folder', file: string | Uint8Array) {
    this.file = typeof file === 'string' ? enc.encode(file) : file;
  }

  push(e: Record<string, unknown>) {
    const entry = { seq: this.log.length + 1, at: 1, ...e };
    this.log.push(entry);
    for (const m of this.members.values()) m.sock?.deliver({ type: 'entry', entry });
    return entry.seq;
  }
  subscribe(s: Sock, client: string, from: number) {
    const m = this.members.get(client);
    if (!m) return;
    m.sock = s;
    for (const entry of this.log.slice(from)) s.deliver({ type: 'entry', entry });
  }
  cursor(client: string, m: { ctr: number; ct: string }) {
    for (const o of this.members.values()) if (o.client !== client) o.sock?.deliver({ type: 'eph', client, ctr: m.ctr, ct: m.ct });
  }
  /** The relay takes a member out (a page away for too long, a new key). */
  drop(client: string, reason = 'away') {
    const m = this.members.get(client);
    if (!m) return;
    this.members.delete(client);
    m.sock?.deliver({ type: 'ended', reason });
    this.push({ kind: 'leave', client });
    this.maybeEnd();
  }
  maybeEnd() {
    if (this.members.size === 0 && this.textHead <= this.saved) this.sid = '';
  }

  page(name: string) {
    return new PageSide(this, name);
  }
}

/** The requests of one page: its own connection to the server. */
class PageSide {
  offline = false;
  /** Requests that reach the server and whose answer is lost. */
  deaf = 0;
  client = '';
  socks: Sock[] = [];
  constructor(readonly server: Server, readonly name: string) {}

  cut() {
    this.offline = true;
    for (const s of this.socks.splice(0)) s.drop();
  }
  back() {
    this.offline = false;
  }

  private async ask<T>(op: string, body: unknown, run: () => T | Promise<T>): Promise<T> {
    await new Promise((r) => setTimeout(r, 0));
    if (this.offline) throw noAnswer();
    this.server.seen.push(op + JSON.stringify(body));
    const out = await run();
    if (this.deaf > 0 && op === 'append') {
      this.deaf--;
      throw noAnswer();
    }
    return out;
  }
  private me(client: unknown): Member {
    const m = this.server.members.get(String(client));
    if (!m) throw refusal(410, 'coedit_gone');
    return m;
  }

  socket = (url: string) => {
    const s = new Sock(this.server, decodeURIComponent(url.split('ticket=')[1]));
    setTimeout(() => {
      if (this.offline) return s.drop();
      s.readyState = 1;
      this.socks.push(s);
      s.onopen?.({});
    }, 0);
    return s;
  };

  transport: TextTransport = {
    join: (path, extra) =>
      this.ask('join', { path, ...extra }, () => {
        const v = this.server;
        if (v.refuseJoin) throw v.refuseJoin;
        const created = !v.sid;
        if (created) {
          v.sid = (++v.n).toString(16).padStart(32, '0');
          v.log = [];
          v.blobs.clear();
          v.sealedKey = '';
          v.raw = crypto.getRandomValues(new Uint8Array(32));
          v.textHead = v.saved = 0;
          v.members.clear();
        } else if (!v.blobs.has('base')) throw refusal(409, 'coedit_not_ready');
        const client = `c${++v.n}`;
        this.client = client;
        v.members.set(client, { client, token: `t-${client}`, name: this.name, canEdit: v.canEdit, sock: null });
        const me = { client, user: this.name, name: this.name, index_user: 1, can_edit: v.canEdit };
        v.push({ kind: 'join', client, member: me });
        const mode = v.lies ? 'server' : v.mode;
        return {
          session: v.sid, doc: DOC, owner: `o-${this.name}`, created, head: v.log.length, changes_head: v.textHead, saved_through: v.saved,
          me, token: `t-${client}`, key_mode: mode, ...(mode === 'server' ? { key: bytesToB64(new Uint8Array(v.raw)) } : { sealed_key: v.sealedKey }),
          socket: { url: 'wss://x/ws', ticket: client },
        };
      }),
    call: (_sid, op, body, opts) =>
      (opts?.keepalive ? <T,>(_o: string, _b: unknown, f: () => T) => Promise.resolve(f()) : this.ask.bind(this))(op, body, () => {
        const v = this.server;
        const m = this.me(body.client);
        if (op === 'key') {
          v.sealedKey = String(body.sealed);
          return {};
        }
        if (op === 'append') {
          if (!m.canEdit) throw refusal(403, 'coedit_read_only');
          if (body.base !== v.log.length) throw refusal(409, 'coedit_conflict', { head: v.log.length });
          v.textHead = v.log.length + 1;
          return { seq: v.push({ kind: 'text', client: m.client, ctr: body.ctr, ct: body.ct }) };
        }
        if (op === 'leave') {
          v.members.delete(m.client);
          v.push({ kind: 'leave', client: m.client });
          v.maybeEnd();
          return {};
        }
        return { url: 'wss://x/ws', ticket: m.client };
      }),
    putBlob: (_sid, name, m, bytes) =>
      this.ask('blob', dec.decode(bytes), () => {
        this.me(m.client);
        this.server.blobs.set(name, bytes.slice());
      }),
    getBlob: (_sid, name) => this.ask('getblob', name, () => this.server.blobs.get(name)!.slice().buffer as ArrayBuffer),
    save: (_sid, m, through, bytes) =>
      this.ask('save', dec.decode(bytes), () => {
        const v = this.server;
        this.me(m.client);
        if (v.refuseSave) throw v.refuseSave;
        if (through < v.saved) throw refusal(409, 'coedit_save_order');
        v.file = bytes.slice();
        v.saves.push(v.file);
        v.saved = through;
        v.push({ kind: 'saved', client: m.client, through });
        return { saved: true, path: 'main://a.txt', size: bytes.length };
      }),
  };
}

/** A door whose seal is easy to open here: the key's number, then the bytes turned over. */
class Door implements TextDoor {
  fmk: CryptoKey | null = null;
  previous: CryptoKey | null = null;
  keys = () => (this.fmk ? { fmk: this.fmk, previous: this.previous } : null);
  seal = async (b: Uint8Array) => (this.fmk ? flip(b) : null);
}
const flip = (b: Uint8Array) => b.map((x) => x ^ 0x5a);

const open: TextSession[] = [];
afterEach(() => {
  for (const s of open.splice(0)) s.leaveNow();
});

/** A page: its editor is `screen`, which only ever changes the way an editor does. */
class Page {
  screen = '';
  s!: TextSession;
  state!: TextState;
  cursors: Record<string, unknown> = {};
  savedAs: unknown[] = [];
  constructor(readonly side: PageSide, readonly door: Door | null, readonly outbox: OutboxStore) {}
  async start(o: { readOnly?: boolean; autosaveMs?: number; catchUpMs?: number; keepMs?: number } = {}) {
    this.s = await TextSession.open(
      {
        path: 'main://a.txt',
        transport: this.side.transport,
        socket: this.side.socket,
        original: async () => (this.door ? flip(this.side.server.file) : this.side.server.file),
        door: this.door,
        outbox: this.outbox,
        retryMs: [5],
        cursorGapMs: 0,
        catchUpMs: 200,
        keepMs: 1,
        // Seconds are milliseconds here.
        setTimeout: (fn, ms) => setTimeout(fn, ms >= 1000 ? ms / 200 : ms),
        ...o,
      },
      {
        text: (t) => (this.screen = t),
        change: (op) => (this.screen = applyOp(op, this.screen)),
        state: (x) => (this.state = x),
        cursor: (c, at) => (this.cursors[c] = at),
        saved: (r) => this.savedAs.push(r),
      },
    );
    open.push(this.s);
    return this;
  }
  /** Types at a place (a number, or where a word is; the end by default). */
  type(ins: string, at: number | string = this.screen.length, del = 0) {
    const i = typeof at === 'number' ? codePoints(this.screen, at) : codePoints(this.screen, this.screen.indexOf(at));
    const op: TextOp = textChange(codePoints(this.screen), i, del, ins);
    this.screen = applyOp(op, this.screen);
    this.s.edit(op);
  }
}

async function until(what: () => boolean, name = String(what)) {
  for (let i = 0; i < 600; i++) {
    if (what()) return;
    await new Promise((r) => setTimeout(r, 5));
  }
  throw new Error(`never: ${name}`);
}
const quiet = (...p: Page[]) => until(() => p.every((x) => !x.state.pending && x.state.phase === 'live' && x.screen === p[0].screen && x.s.text() === x.screen), 'the texts are the same');
/** What a small text's page keeps, at once: sealing it takes a moment on a busy machine, waiting on purpose (700 ms, the next size's) is a fault. */
async function keptIn(box: Pick<OutboxStore, 'listPath'>) {
  const end = Date.now() + 500;
  for (;;) {
    const kept = await box.listPath('main://a.txt');
    if (kept.length || Date.now() > end) return kept;
    await new Promise((r) => setTimeout(r, 5));
  }
}
const count = (s: string, w: string) => s.split(w).length - 1;

/** Ayşe and Bora in the file. */
async function two(mode: 'server' | 'folder', file: string) {
  const v = new Server(mode, mode === 'folder' ? flip(enc.encode(file)) : file);
  const key = mode === 'folder' ? await folderKey() : null;
  const doors = [0, 1].map(() => {
    if (!key) return null;
    const d = new Door();
    d.fmk = key;
    return d;
  });
  const a = await new Page(v.page('Ayşe'), doors[0], memoryOutbox()).start();
  const b = await new Page(v.page('Bora'), doors[1], memoryOutbox()).start();
  return { v, a, b, key };
}
const inFile = (v: Server) => dec.decode(v.mode === 'folder' ? flip(v.file) : v.file);

describe.each(['server', 'folder'] as const)('a text edited together (%s key)', (mode) => {
  it('both type in the same line at once: the texts are equal, and hold all of both', async () => {
    const { a, b } = await two(mode, 'start end');
    for (let i = 0; i < 20; i++) {
      a.type(`A${i}.`, 'end');
      b.type(`B${i}.`, 'end');
      if (i % 5 === 0) await new Promise((r) => setTimeout(r, 1));
    }
    await quiet(a, b);
    for (let i = 0; i < 20; i++) {
      expect(count(a.screen, `A${i}.`)).toBe(1);
      expect(count(a.screen, `B${i}.`)).toBe(1);
    }
  });

  it('a cut the membership does not survive: what was typed meanwhile is there, once', async () => {
    const { v, a, b } = await two(mode, 'one\ntwo\nthree\n');
    b.side.cut();
    b.type('Bora: a whole line\n');
    v.drop(b.side.client); // the relay gave up on Bora's page
    a.type('Ayşe was here\n', 'two');
    b.type('and one more', b.screen.length);
    await new Promise((r) => setTimeout(r, 60));
    expect(b.state.phase).toBe('away');
    expect(b.s.asks()).toBe(true);
    b.side.back();
    await quiet(a, b);
    expect(a.screen).toBe('one\nAyşe was here\ntwo\nthree\nBora: a whole line\nand one more');
    expect(a.state.people.map((p) => p.name)).toEqual(['Ayşe', 'Bora']);
  });

  it('back in the session with nothing set by the host, as the editor opens it', async () => {
    // The waits are the session's own; one handed on as undefined is not "none".
    const { v, a, b } = await two(mode, 'one ');
    await b.s.leave();
    const c = await new Page(v.page('Cem'), b.door, memoryOutbox()).start({ catchUpMs: undefined });
    c.side.cut();
    c.type('kept ', c.screen.length);
    v.drop(c.side.client);
    for (let i = 0; i < 40; i++) a.type(`${i} `, a.screen.length);
    const joins = () => v.seen.filter((x) => x.startsWith('join')).length;
    const were = joins();
    c.side.back();
    await quiet(a, c);
    expect(count(a.screen, 'kept ')).toBe(1);
    expect(joins() - were, 'in on the first try').toBe(1);
  });

  it('a change that arrived although its answer did not is not put in twice', async () => {
    const { v, a, b } = await two(mode, 'x');
    // Answered into the void, on the same membership.
    b.side.deaf = 1;
    b.type('ilk');
    await quiet(a, b);
    expect(a.screen).toBe('xilk');
    // And across a membership that ended meanwhile.
    b.side.deaf = 1;
    b.type('ZEBRA');
    await until(() => a.screen.includes('ZEBRA'));
    b.side.cut();
    b.type('!');
    v.drop(b.side.client);
    await new Promise((r) => setTimeout(r, 30));
    b.side.back();
    await quiet(a, b);
    expect(a.screen).toBe('xilkZEBRA!');
  });

  it('the session ended meanwhile and the file is another one: what was typed goes into it', async () => {
    const { v, a, b } = await two(mode, 'one\ntwo\nthree\n');
    b.type('placed\n');
    await quiet(a, b);
    b.side.cut();
    b.type('typed offline\n');
    v.drop(b.side.client);
    a.type('Ayşe\n', 0);
    await a.s.save();
    await a.s.leave();
    await until(() => v.sid === '');
    expect(inFile(v)).toBe('Ayşe\none\ntwo\nthree\nplaced\n');
    b.side.back();
    await quiet(b);
    expect(b.screen).toBe('Ayşe\none\ntwo\nthree\nplaced\ntyped offline\n');
    await b.s.save();
    expect(inFile(v)).toBe(b.screen);
  });

  it('the page closed before it was placed: the next opening has it', async () => {
    const { v, a, b } = await two(mode, 'one\n');
    b.type('placed. ');
    await quiet(a, b);
    b.side.cut();
    b.type('kept in the browser');
    await new Promise((r) => setTimeout(r, 40));
    b.s.leaveNow(); // the tab is gone, nothing reached the server
    v.drop(b.side.client);
    a.type('A ', 0);
    const again = await new Page(v.page('Bora'), b.door, b.outbox).start();
    await quiet(a, again);
    expect(a.screen).toBe('A one\nplaced. kept in the browser');
    expect(again.state.restored).toBe(true);
    // And only once.
    await until(() => !again.state.pending);
    await new Promise((r) => setTimeout(r, 20));
    expect(await b.outbox.listPath('main://a.txt')).toHaveLength(0);
  });

  it('the tab is killed right after the last word: the next opening has it', async () => {
    const { v, a, b } = await two(mode, 'one\n');
    b.s.leaveNow();
    v.drop(b.side.client);
    // As the editor opens it: nothing said about how long to wait.
    const box = memoryOutbox();
    const c = await new Page(v.page('Bora'), b.door, box).start({ keepMs: undefined });
    c.side.cut();
    c.type('the last word');
    // Nothing of the page runs any more: no leave, no pagehide.
    const kept = await keptIn(box);
    expect(kept).toHaveLength(1);
    const next = memoryOutbox();
    await next.add(kept[0]);
    v.drop(c.side.client);
    const again = await new Page(v.page('Bora'), b.door, next).start();
    await quiet(a, again);
    expect(a.screen).toBe('one\nthe last word');
  });

  it('what is kept of an encrypted text is sealed', async () => {
    const { b } = await two(mode, 'one\n');
    b.side.cut();
    b.type('gizli sözler');
    const kept = await keptIn(b.outbox);
    expect(kept).toHaveLength(1);
    expect(kept[0].body.includes('gizli')).toBe(mode === 'server');
    expect(kept[0].sealed).toBe(mode === 'folder');
  });

  it('a save holds what was typed until then; the last one out saves', async () => {
    const { v, a, b } = await two(mode, 'x\r\ny');
    a.type('1');
    expect(await a.s.save()).toBe(true);
    expect(inFile(v)).toBe('x\r\ny1');
    await until(() => !b.state.unsaved);
    b.type('2');
    await quiet(a, b);
    expect(a.s.asks()).toBe(false); // Bora writes on: nothing is lost
    await a.s.leave();
    expect(v.saves).toHaveLength(1);
    await until(() => b.state.people.length === 1);
    expect(b.s.asks()).toBe(true);
    expect(await b.s.leave()).toBe(true);
    expect(inFile(v)).toBe('x\r\ny12');
    expect(v.sid).toBe('');
  });

  it('unsaved work is saved by itself, by one of them', async () => {
    const v = new Server('server', 'x');
    const a = await new Page(v.page('Ayşe'), null, memoryOutbox()).start({ autosaveMs: 40 });
    const b = await new Page(v.page('Bora'), null, memoryOutbox()).start({ autosaveMs: 40 });
    b.type('1');
    await until(() => v.saves.length === 1);
    await new Promise((r) => setTimeout(r, 100));
    expect(v.saves).toHaveLength(1);
    expect(a.state.unsaved || b.state.unsaved).toBe(false);
    expect(a.savedAs).toHaveLength(1);
  });

  it('undo takes back what this person did, and nobody else’s', async () => {
    const { a, b } = await two(mode, 'base ');
    a.type('mine');
    await quiet(a, b);
    b.type('theirs ', 0);
    b.type(' more');
    await quiet(a, b);
    a.s.undo();
    await quiet(a, b);
    expect(b.screen).toBe('theirs base  more');
    a.s.redo();
    await quiet(a, b);
    expect(b.screen).toBe('theirs base mine more');
  });

  it('a pasted book goes in pieces the relay takes', async () => {
    const { v, a, b } = await two(mode, '');
    const book = 'çok uzun '.repeat(60_000);
    a.type(book);
    await quiet(a, b);
    expect(b.screen).toBe(book);
    expect(v.log.filter((e) => e.kind === 'text').length).toBeGreaterThan(2);
  });
});

describe('who may only read', () => {
  it('follows the text live, and nothing they do is sent', async () => {
    const v = new Server('server', 'x');
    const a = await new Page(v.page('Ayşe'), null, memoryOutbox()).start();
    v.canEdit = false;
    const w = await new Page(v.page('Watcher'), null, memoryOutbox()).start();
    a.type('yz');
    await until(() => w.screen === 'xyz');
    expect(w.state.canEdit).toBe(false);
    expect(await w.s.save()).toBe(false);
    expect(w.s.asks()).toBe(false);
  });

  it('a cursor reaches the others and goes with its member', async () => {
    const { a, b } = await two('folder', 'abc');
    b.s.cursor(1, 3);
    await until(() => !!a.cursors[b.side.client]);
    expect(a.cursors[b.side.client]).toEqual({ anchor: 1, head: 3 });
    await b.s.leave();
    await until(() => a.cursors[b.side.client] === null);
  });
});

describe('an encrypted folder', () => {
  it('no request carries the text', async () => {
    const { v, a, b } = await two('folder', 'başlangıç gizli');
    a.type(' SIR-1');
    b.type(' SIR-2');
    b.s.cursor(2, 2);
    await quiet(a, b);
    await a.s.save();
    const all = v.seen.join('\n');
    for (const w of ['gizli', 'SIR-1', 'SIR-2', 'başlangıç']) expect(all).not.toContain(w);
    expect(inFile(v)).toContain('SIR-1');
  });

  it('refuses a server that answers with a key of its own: nothing is sent', async () => {
    const v = new Server('folder', flip(enc.encode('gizli')));
    v.lies = true;
    const d = new Door();
    d.fmk = await folderKey();
    await expect(new Page(v.page('Ayşe'), d, memoryOutbox()).start()).rejects.toMatchObject({ why: 'not_encrypted' });
    expect(v.blobs.size).toBe(0);
    expect(v.seen.filter((x) => !x.startsWith('join') && !x.startsWith('leave'))).toEqual([]);
  });

  /** What the page that changes the key does: ask, close, seal again. */
  async function rekey(v: Server, was: CryptoKey, now: CryptoKey) {
    for (const m of v.members.values()) m.sock?.deliver({ type: 'rekey', until_ms: Date.now() + 1000 });
    await new Promise((r) => setTimeout(r, 40));
    for (const c of [...v.members.keys()]) v.drop(c, 'rekeyed');
    if (!v.sid) return;
    v.sealedKey = (await rewrapSessionKey(was, now, v.sealedKey, { sid: v.sid, file: DOC }))!;
  }

  it('the folder key changes while two write: it is saved first, the page that has the new key goes on, the other asks for it, nothing is lost', async () => {
    const { v, a, b, key } = await two('folder', 'one ');
    a.type('Ayşe ');
    b.type('Bora ');
    await quiet(a, b);
    const now = await folderKey();
    // Ayşe's page is the one that changed it.
    a.door!.previous = key;
    a.door!.fmk = now;
    await rekey(v, key!, now);
    expect(inFile(v)).toBe(a.screen); // saved when it was asked to be
    await until(() => a.state.phase === 'live' && b.state.phase === 'need_key');
    b.type('typed while it waits ');
    a.type('A2 ');
    await until(() => !a.state.pending);
    expect(v.members.size).toBe(1); // Bora's page started no session of its own
    expect(b.s.asks()).toBe(true);
    // Bora gives the new password.
    b.door!.fmk = now;
    b.s.keyChanged();
    await quiet(a, b);
    expect(count(a.screen, 'typed while it waits ')).toBe(1);
    expect(count(a.screen, 'A2 ')).toBe(1);
    expect(await b.s.save()).toBe(true);
    expect(inFile(v)).toBe(a.screen);
  });

  it('unsaved work of a session closed for a new key is found under it', async () => {
    const { v, a, b, key } = await two('folder', 'one ');
    v.refuseSave = noAnswer();
    a.type('unsaved');
    await quiet(a, b);
    const now = await folderKey();
    a.door!.previous = key;
    a.door!.fmk = now;
    b.door!.previous = key;
    b.door!.fmk = now;
    await rekey(v, key!, now);
    v.refuseSave = null;
    await quiet(a, b);
    expect(a.screen).toBe('one unsaved');
    await until(() => inFile(v) === 'one unsaved');
  });

  it('a file changed outside the session: the save is refused in the server’s words, the text stays', async () => {
    const { v, a } = await two('folder', 'one ');
    v.refuseSave = refusal(412, 'changed');
    a.type('mine');
    expect(await a.s.save()).toBe(false);
    expect(a.state.saveError).toBe('said: changed');
    expect(a.screen).toBe('one mine');
    v.refuseSave = null;
    expect(await a.s.save()).toBe(true);
  });
});

describe('a file that is not edited together', () => {
  it.each([
    ['another program has it', () => refusal(409, 'coedit_locked'), 'coedit_locked'],
    ['the server does not', () => refusal(503, 'coedit_off'), 'coedit_off'],
    ['no answer', noAnswer, 'failed'],
  ])('%s: says why, and holds nothing', async (_n, make, why) => {
    const v = new Server('server', 'x');
    v.refuseJoin = make();
    const e = await new Page(v.page('Ayşe'), null, memoryOutbox()).start().catch((x) => x);
    expect(e).toBeInstanceOf(TextNotTogether);
    expect(e.why).toBe(why);
  });

  it('is not UTF-8: no base is stored, and the page is out again', async () => {
    const v = new Server('server', new Uint8Array([0x63, 0xe7, 0x0a]));
    await expect(new Page(v.page('Ayşe'), null, memoryOutbox()).start()).rejects.toMatchObject({ why: 'not_utf8' });
    expect(v.blobs.size).toBe(0);
    await until(() => v.members.size === 0);
  });

  it('a byte order mark and the line ends are kept', async () => {
    const bom = String.fromCharCode(0xfeff);
    const v = new Server('server', `${bom}a\r\nb\n`);
    const a = await new Page(v.page('Ayşe'), null, memoryOutbox()).start();
    a.type('c');
    await a.s.save();
    expect(inFile(v)).toBe(`${bom}a\r\nb\nc`);
  });
});
