// The local control channel of a drive: a named pipe on Windows, a socket
// elsewhere, that the `filex mount` process opens for this user alone
// (backend/internal/mountctl). The terminal's `filex mount unlock` and `lock`
// speak it too.
//
// One JSON object a line. A request has an `id`, its answer the same one; a
// line with `event` answers nothing.
//
// ⚠⚠ A password goes over this and nowhere else: never an argument, never the
// environment, never the log. What an error carries is the drive's own code
// and sentence, never the request.
//
// ⚠ No `electron` import, so node:test can drive it.

import net from 'node:net';

import { LineReader } from './syncstatus.ts';

export type FolderState = 'locked' | 'unlocked' | 'key_changed';

/** An encrypted folder the drive has met. */
export interface DriveFolder {
  /** Its path on the server: `docs://Accounts`. */
  root: string;
  state: FolderState;
}

/** Something the person should know that no program will say (mountfs.Notice). */
export interface DriveNotice {
  kind: string;
  /** The file, as programs on this computer open it; '' when it is about none. */
  file: string;
  /** The encrypted folder it is about, by its path on the server. */
  folder: string;
  person: string;
  actions: string[];
  /** All of it in a sentence, in the account's language. */
  text: string;
}

/** A file that was written on the drive and is not on the server yet. */
export interface DriveUpload {
  path: string;
  /** open: a program is still writing it; failed: it is tried again when the
   *  program saves or closes it. */
  state: 'open' | 'queued' | 'uploading' | 'failed' | 'locked';
  size: number;
  sent: number;
  error: string;
}

/** A file that is on this computer and that no drive will bring to the server
 *  by itself: `filex mount recover`'s list. */
export interface DriveLeft {
  id: string;
  /** Its path on the drive or the server, '' for one of an encrypted folder. */
  name: string;
  folder: string;
  since: string;
  /** What stands in the way of an upload (mountfs.LeftProblem), '' for nothing. */
  problem: string;
  actions: RecoverAction[];
}
export const RECOVER_ACTIONS = ['upload', 'copy', 'save', 'discard'] as const;
export type RecoverAction = (typeof RECOVER_ACTIONS)[number];

/** One upload that is over. */
export interface DriveTransfer {
  path: string;
  /** uploaded; conflict: both versions were kept; failed: it is among what is left. */
  state: 'uploaded' | 'conflict' | 'failed';
  at: string;
  size: number;
}

/** What of the drive's answers this app reads. */
export interface DriveStatus {
  folders: DriveFolder[];
  /** The system keeps readable copies of opened files on this disk for a while. */
  leavesCopies: boolean;
  /** Files that are saved once their folder is unlocked. */
  waiting: string[];
  uploads: DriveUpload[];
  /** How many files earlier drives left on this computer. */
  left: number;
}

/** What a file of the drive is on the server. */
export interface DrivePlace {
  /** The path an address of the server takes: a folder that encrypts its names
   *  has another one there than the person sees. */
  stored: string;
  dir: boolean;
  /** In an encrypted folder: what reads as plain text here is not that there. */
  encrypted: boolean;
}

export type DriveSecret = { password: string } | { recoveryKey: string };

/** The codes a request is refused with; any other is `failed`. */
export const CONTROL_CODES = [
  'wrong_password', 'wrong_recovery_key', 'not_encrypted', 'vault', 'busy', 'not_found', 'outside', 'auth', 'unknown', 'failed',
  // recover: what stands in the way of it.
  'account', 'locked', 'changed', 'editing', 'unreadable', 'unfinished', 'exists', 'readable', 'none', 'cannot',
  'gone', // this side's own: the drive's process has ended
] as const;
export type ControlCode = (typeof CONTROL_CODES)[number];

export class DriveControlError extends Error {
  readonly code: ControlCode;
  /** `busy`: the documents that are open for writing. */
  readonly paths: string[];
  constructor(code: ControlCode, message: string, paths: string[] = []) {
    super(message);
    this.name = 'DriveControlError';
    this.code = code;
    this.paths = paths;
  }
}

const str = (v: unknown): string => (typeof v === 'string' ? v : '');
const strs = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : []);

export function foldersOf(v: unknown): DriveFolder[] {
  if (!Array.isArray(v)) return [];
  return v.flatMap((f: unknown) => {
    const { root, state } = (f ?? {}) as Record<string, unknown>;
    if (typeof root !== 'string' || !root) return [];
    // A state this app does not know is one it cannot call open.
    return [{ root, state: state === 'unlocked' || state === 'key_changed' ? state : 'locked' } satisfies DriveFolder];
  });
}

const num = (v: unknown): number => (typeof v === 'number' && v > 0 ? v : 0);
const rows = (v: unknown): Record<string, unknown>[] => (Array.isArray(v) ? v.filter((x): x is Record<string, unknown> => !!x && typeof x === 'object') : []);

export function uploadsOf(v: unknown): DriveUpload[] {
  return rows(v).map((u) => ({
    path: str(u.path),
    state: u.state === 'open' || u.state === 'uploading' || u.state === 'failed' || u.state === 'locked' ? u.state : 'queued',
    size: num(u.size),
    sent: num(u.sent),
    error: str(u.error),
  }));
}

export function leftOf(v: unknown): DriveLeft[] {
  return rows(v).filter((l) => str(l.id) !== '').map((l) => ({
    id: str(l.id),
    name: str(l.path) || str(l.remote),
    folder: str(l.folder),
    since: str(l.since),
    problem: str(l.problem),
    actions: RECOVER_ACTIONS.filter((a) => strs(l.actions).includes(a)),
  }));
}

export function transfersOf(v: unknown): DriveTransfer[] {
  return rows(v).flatMap((t) =>
    t.state === 'uploaded' || t.state === 'conflict' || t.state === 'failed' ? [{ path: str(t.path), state: t.state, at: str(t.at), size: num(t.size) }] : [],
  );
}

export function noticeOf(v: Record<string, unknown>): DriveNotice {
  return {
    kind: str(v.kind),
    file: str(v.file),
    folder: str(v.folder),
    person: str(v.person),
    actions: strs(v.actions),
    text: str(v.text),
  };
}

/** The part of net.Socket this needs. */
export interface ControlStream {
  write(data: string): unknown;
  destroy(): unknown;
  on(event: 'data', cb: (chunk: Uint8Array) => void): unknown;
  on(event: 'close', cb: () => void): unknown;
  on(event: 'error', cb: (err: Error) => void): unknown;
}

const ANSWER_MS = 30_000;

export interface ControlEvents {
  notice: (n: DriveNotice) => void;
  /** The status is not what it was. */
  changed: () => void;
  /** What is on its way: at most 50 of them, `count` is how many there are. */
  uploads: (u: DriveUpload[], count: number) => void;
}

export class DriveControl {
  private readonly stream: ControlStream;
  private readonly on: ControlEvents;
  private readonly waiting = new Map<number, { resolve: (v: Record<string, unknown>) => void; reject: (e: Error) => void; timer: ReturnType<typeof setTimeout> }>();
  private next = 1;
  private closed = false;

  constructor(address: string, on: ControlEvents, connect: (address: string) => ControlStream = (a) => net.connect(a)) {
    this.on = on;
    this.stream = connect(address);
    const lines = new LineReader((line) => this.line(line));
    this.stream.on('data', (chunk) => lines.push(chunk));
    this.stream.on('error', () => this.end());
    this.stream.on('close', () => this.end());
  }

  private line(line: string): void {
    let msg: Record<string, unknown>;
    try {
      msg = JSON.parse(line) as Record<string, unknown>;
    } catch {
      return;
    }
    if (!msg || typeof msg !== 'object') return;
    if (msg.event === 'notice') {
      this.on.notice(noticeOf(msg));
      return;
    }
    if (msg.event === 'changed') {
      this.on.changed();
      return;
    }
    if (msg.event === 'uploads') {
      const u = uploadsOf(msg.uploads);
      this.on.uploads(u, Math.max(u.length, num(msg.count)));
      return;
    }
    const one = typeof msg.id === 'number' ? this.waiting.get(msg.id) : undefined;
    if (!one) return;
    this.waiting.delete(msg.id as number);
    clearTimeout(one.timer);
    if (msg.ok === true) {
      one.resolve((msg.result ?? {}) as Record<string, unknown>);
      return;
    }
    const code = CONTROL_CODES.find((c) => c === msg.code) ?? 'failed';
    one.reject(new DriveControlError(code, str(msg.message), strs(msg.paths)));
  }

  private end(): void {
    if (this.closed) return;
    this.closed = true;
    for (const one of this.waiting.values()) {
      clearTimeout(one.timer);
      one.reject(new DriveControlError('gone', 'the drive is not running any more'));
    }
    this.waiting.clear();
  }

  private ask(op: string, fields: Record<string, unknown> = {}, ms = ANSWER_MS): Promise<Record<string, unknown>> {
    if (this.closed) return Promise.reject(new DriveControlError('gone', 'the drive is not running any more'));
    const id = this.next++;
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        this.waiting.delete(id);
        reject(new DriveControlError('failed', `the drive did not answer (${op})`));
      }, ms);
      timer.unref?.();
      this.waiting.set(id, { resolve, reject, timer });
      this.stream.write(`${JSON.stringify({ id, op, ...fields })}\n`);
    });
  }

  /** From here on the drive's notices arrive at onNotice. */
  async watch(): Promise<void> {
    await this.ask('watch');
  }

  async status(): Promise<DriveStatus> {
    const r = await this.ask('status', {}, 5_000);
    return { folders: foldersOf(r.folders), leavesCopies: r.leaves_copies === true, waiting: strs(r.waiting), uploads: uploadsOf(r.uploads), left: num(r.left) };
  }

  /** Opens an encrypted folder on the drive. `unsaved`: it is open, and what
   *  had waited for it could not all be saved - the sentence says which. */
  async unlock(folder: string, secret: DriveSecret): Promise<{ root: string; unsaved: string }> {
    // Reading a large folder's key file over a slow line, and the password
    // derivation itself, take their time.
    const r = await this.ask('unlock', { folder, ...('password' in secret ? { password: secret.password } : { recovery_key: secret.recoveryKey }) }, 120_000);
    return { root: str(r.root) || folder, unsaved: str(r.unsaved) };
  }

  /** Uploads what was written first; refused with `busy` while a document in
   *  it is open for writing. */
  async lock(folder: string): Promise<void> {
    await this.ask('lock', { folder }, 10 * 60_000);
  }

  /** What a file of this computer is on the server, null when it is not on
   *  this drive. */
  async resolve(file: string): Promise<DrivePlace | null> {
    try {
      const r = await this.ask('resolve', { path: file });
      const stored = str(r.stored) || str(r.remote);
      return stored ? { stored, dir: r.dir === true, encrypted: r.encrypted !== false } : null;
    } catch (err) {
      if (err instanceof DriveControlError && err.code === 'outside') return null;
      throw err;
    }
  }

  /** What is on this computer and not on the server; the server is asked what
   *  stands in the way of each. */
  async left(): Promise<DriveLeft[]> {
    return leftOf(await this.ask('left', { check: true }, 120_000));
  }

  /** Does what the person chose for one of them. ⚠ An upload replaces only the
   *  version the file was made from; the drive refuses it with `changed` when
   *  there is a newer one, and nothing here asks again on its own. */
  async recover(id: string, action: RecoverAction, to: { file: string; readable: boolean } | null = null): Promise<void> {
    await this.ask('recover', { item: id, action, ...(to ? { to: to.file, readable: to.readable } : {}) }, 60 * 60_000);
  }

  /** The latest uploads that are over, newest first. */
  async transfers(): Promise<DriveTransfer[]> {
    return transfersOf(await this.ask('transfers'));
  }

  /** Takes the drive off: uploads what was written, then detaches. Refused
   *  with `busy` while a document is open for writing, unless `force`. */
  async unmount(force = false): Promise<void> {
    await this.ask('unmount', { force }, 10 * 60_000);
  }

  close(): void {
    this.end();
    this.stream.destroy();
  }
}
