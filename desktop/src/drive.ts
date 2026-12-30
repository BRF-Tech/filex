// "Mount as a drive": a filex server attached as a drive of the operating
// system, from one button.
//
// ⚠⚠ This attaches nothing itself. The bundled `filex mount` does, on all
// three systems, and picks the way (a driver, SMB, WebDAV) that works there
// (backend/internal/mountvia). The app used to hand the server's own WebDAV
// address to the system's mounter: end-to-end encrypted folders were
// ciphertext on that drive, Windows opened no file over 50 MB, Linux and macOS
// had never been measured, and two people editing one document overwrote each
// other. One drive, whoever starts it.
//
// This file keeps the processes: one per account and storage, watched over its
// control channel (drive-control.ts) and gone with the app.
//
// ⚠⚠ The token travels in the process's environment, as it does for the sync
// engine; a folder's password only over the control channel. Neither is ever an
// argument (a process list is readable) or in the log.
//
// ⚠ No `electron` import: starting a process and connecting are injected.

import {
  DriveControl,
  DriveControlError,
  type ControlEvents,
  type DriveFolder,
  type DriveLeft,
  type DriveNotice,
  type DriveSecret,
  type DriveTransfer,
  type DriveUpload,
  type RecoverAction,
} from './drive-control.ts';
import { localPathForm } from './openwith.ts';
import { LineReader } from './syncstatus.ts';

/** A drive the app was asked for: kept, so it comes back with the app. */
export interface WantedDrive {
  accountId: string;
  /** One storage, or everything the account sees when absent. */
  storage?: string;
  /** Windows: the letter it had, asked for again. */
  letter?: string;
}

export type DriveProblem =
  | 'no-engine' // this build carries no filex command
  | 'no-letter' // Windows: every letter is taken
  | 'no-fuse' // Linux: the system's mount helper is not installed
  | 'auth' // the server refused the token
  | 'tls' // the server's certificate is not trusted
  | 'unreachable' // no answer from the server
  | 'stopped' // it was up, and its process ended on its own
  | 'failed'; // anything else: `detail` says it

const PROBLEMS: Readonly<Record<string, DriveProblem>> = {
  no_letter: 'no-letter',
  no_fuse: 'no-fuse',
  auth: 'auth',
  tls: 'tls',
  unreachable: 'unreachable',
};

/** Why a copy of the app cannot attach a drive at all; '' when it can. */
export type DriveRefusal = '' | 'snap' | 'flatpak' | 'mas';

/**
 * A snap may attach nothing outside its own folders (its `fuse-support` plug
 * reaches no other, and is not connected by itself), and neither may the App
 * Store copy or a Flatpak. The button is there and says so: a card that is
 * missing looks like a filex without drives.
 */
export function driveRefusal(channel: string | null): DriveRefusal {
  return channel === 'snap' || channel === 'flatpak' || channel === 'mas' ? channel : '';
}

export type DrivePhase = 'attaching' | 'attached' | 'detaching' | 'failed';

/** A drive as the window draws it. */
export interface DriveView {
  id: string;
  accountId: string;
  storage?: string;
  phase: DrivePhase;
  /** The folder programs open files in (`Z:\`), '' where there is none. */
  path: string;
  /** The place, as it is named to the person. */
  where: string;
  /** How it is attached: fuse, smb or dav. */
  via: string;
  leavesCopies: boolean;
  folders: DriveFolder[];
  /** Files that are saved once their folder is unlocked. */
  waiting: string[];
  /** Files on their way to the server (the first 50), and how many there are. */
  uploads: DriveUpload[];
  uploadCount: number;
  /** Files that are on this computer and that no drive brings to the server by
   *  itself: the person decides about each. */
  left: DriveLeft[];
  /** The latest uploads that are over, newest first. */
  transfers: DriveTransfer[];
  /** It went down and is tried again by itself. */
  retrying?: boolean;
  /** The latest things it said, newest first: seen here also where the
   *  system shows no notifications. */
  notices: (DriveNotice & { id: number })[];
  problem?: DriveProblem;
  detail?: string;
}

export interface ChildProcess {
  stdout: { on(event: 'data', cb: (chunk: Uint8Array) => void): unknown } | null;
  stderr: { on(event: 'data', cb: (chunk: Uint8Array) => void): unknown } | null;
  stdin: { end(): unknown; on(event: 'error', cb: () => void): unknown } | null;
  on(event: 'close', cb: (code: number | null) => void): unknown;
  on(event: 'error', cb: (err: Error) => void): unknown;
  kill(): unknown;
}

export interface DrivesDeps {
  /** Starts the bundled `filex` with the account's connection in its
   *  environment; null when there is none. */
  start: (accountId: string, args: string[]) => ChildProcess | null;
  connect?: (address: string, on: ControlEvents) => DriveControl;
  platform?: NodeJS.Platform;
  /** The drives that should come back after a restart changed. */
  onWanted: (wanted: WantedDrive[]) => void;
  onChange: () => void;
  onNotice: (drive: DriveView, notice: DriveNotice) => void;
  /** Its process ended while it was up, and it does not come back by itself. */
  onStopped: (drive: DriveView) => void;
  /** Whether the account has a sign-in to attach with. A drive of one that has
   *  none stays wanted, and comes back with it (signedIn). */
  signedIn?: (accountId: string) => boolean;
  /** The server refused the account's sign-in. */
  onSignedOut: (accountId: string) => void;
  log?: (step: string, detail?: unknown) => void;
  /** ms before the n-th try of a drive that came back before the server did. */
  retryDelay?: (n: number) => number;
  /** ms between two questions nobody waits for (ASK_EVERY). */
  askEvery?: number;
}

/** A drive that keeps ending is brought back this many times in a row, and one
 *  that stayed up for STEADY_MS starts at none again. */
export const RESTARTS = 5;
const STEADY_MS = 5 * 60_000;

/** The drive letters that are nobody's, for the person to choose from. `taken`
 *  answers whether there is something at a letter's root. */
export function freeLetters(taken: (root: string) => boolean): string[] {
  return [...'DEFGHIJKLMNOPQRSTUVWXYZ'].map((l) => `${l}:`).filter((l) => !taken(`${l}\\`));
}

/** What the drives are doing, for the tray. */
export interface DrivesSummary {
  /** Files on their way to the server. */
  uploading: number;
  /** Files that will not get there by themselves. */
  stuck: number;
}

/** How many of its sentences a drive keeps. */
export const KEPT_NOTICES = 5;

export function driveId(accountId: string, storage?: string): string {
  return `${accountId}\u0000${storage ?? ''}`;
}

/** `filex mount`'s arguments. Nothing secret is among them. */
export function mountArgs(d: WantedDrive): string[] {
  const args = ['mount', '--control', '--json'];
  if (d.storage) args.push('--remote', `${d.storage}://`);
  if (d.letter) args.push(d.letter);
  return args;
}

/** The letter in a drive's path, '' for a folder. */
export function letterOf(where: string): string {
  return /^([A-Za-z]:)\\?$/.exec(where)?.[1]?.toUpperCase() ?? '';
}

interface Drive {
  view: DriveView;
  wanted: WantedDrive;
  proc: ChildProcess;
  control: DriveControl | null;
  /** Its process is gone. */
  ended: Promise<void>;
  leaving: boolean;
  /** The person took it off, and the app may quit before its process is gone. */
  unwanted: boolean;
  /** The question being asked, the one that follows it, and when the last was
   *  answered. */
  asking: Promise<void> | null;
  next: Promise<void> | null;
  asked: number;
}

/** ⚠ The window asks at every change, and an answer can be a change: this many
 *  milliseconds lie between two questions nobody waits for. Each looks at every
 *  file that did not arrive, here and on the server. */
const ASK_EVERY = 1000;

export class Drives {
  private readonly deps: DrivesDeps;
  private readonly drives = new Map<string, Drive>();
  /** Drives that did not come up: what the card says about them. */
  private readonly failed = new Map<string, DriveView>();
  private readonly wanted = new Map<string, WantedDrive>();
  private readonly retries = new Map<string, ReturnType<typeof setTimeout>>();
  /** When a drive came up, and how often it was brought back since it last
   *  stayed. */
  private readonly restarts = new Map<string, { up: number; n: number }>();
  /** Drives that go down to come up again. */
  private readonly anew = new Set<string>();
  private noticeIds = 0;
  private closing = false;

  constructor(deps: DrivesDeps) {
    this.deps = deps;
  }

  private log(step: string, detail?: unknown): void {
    this.deps.log?.(step, detail);
  }

  list(): DriveView[] {
    return [...[...this.drives.values()].map((d) => d.view), ...this.failed.values()];
  }

  get(id: string): DriveView | null {
    return this.drives.get(id)?.view ?? this.failed.get(id) ?? null;
  }

  /** The drives of the last run, attached again. ⚠ Their encrypted folders
   *  are locked: no password is kept anywhere. */
  restore(wanted: readonly WantedDrive[]): void {
    for (const w of wanted) {
      const id = driveId(w.accountId, w.storage);
      this.wanted.set(id, w);
      void this.bringBack(id, 1);
    }
  }

  private async bringBack(id: string, n: number): Promise<void> {
    const w = this.wanted.get(id);
    if (!w || this.closing || this.drives.has(id) || this.deps.signedIn?.(w.accountId) === false) return;
    const v = await this.attach(w.accountId, w.storage);
    // At sign-in, and after a sleep, the network may come after the app.
    if (v.phase === 'failed' && v.problem === 'unreachable' && this.wanted.has(id)) this.retry(id, n);
  }

  /** Tries the drive again after a while. */
  private retry(id: string, n: number): void {
    if (this.closing) return;
    this.cancelRetry(id);
    const delay = (this.deps.retryDelay ?? ((k) => Math.min(15_000 * 2 ** (k - 1), 10 * 60_000)))(n);
    const timer = setTimeout(() => {
      this.retries.delete(id);
      void this.bringBack(id, n + 1);
    }, delay);
    timer.unref?.();
    this.retries.set(id, timer);
    const down = this.failed.get(id);
    if (down) down.retrying = true;
    this.deps.onChange();
  }

  /**
   * The computer woke up, or its network is back: what is down for want of it
   * is tried now, and not when its turn comes. ⚠ A drive that is up stays: its
   * process connects again by itself, and programs have files open on it.
   */
  wake(): void {
    for (const id of [...this.retries.keys()]) {
      this.cancelRetry(id);
      void this.bringBack(id, 1);
    }
    for (const id of this.drives.keys()) void this.refresh(id);
  }

  /**
   * The account has signed in again: its drives come back. One that is up still
   * has the refused token, and is attached anew - unless a document is open for
   * writing on it, which is tried again until it is not.
   */
  async signedIn(accountId: string): Promise<void> {
    for (const [id, w] of [...this.wanted]) {
      if (w.accountId !== accountId || this.closing) continue;
      this.cancelRetry(id);
      if (this.drives.has(id)) {
        try {
          await this.takeOff(id);
        } catch (err) {
          this.log('keeps its old sign-in', String((err as Error)?.message ?? err));
          const timer = setTimeout(() => {
            this.retries.delete(id);
            void this.signedIn(accountId);
          }, (this.deps.retryDelay ?? (() => 60_000))(1));
          timer.unref?.();
          this.retries.set(id, timer);
          continue;
        }
      }
      this.wanted.set(id, w);
      void this.bringBack(id, 1);
    }
  }

  /** detach, of a drive that stays wanted. */
  private async takeOff(id: string): Promise<void> {
    this.anew.add(id);
    try {
      await this.detach(id);
    } finally {
      this.anew.delete(id);
    }
  }

  summary(): DrivesSummary {
    const all = [...this.drives.values()].map((d) => d.view);
    const count = (v: DriveView, ...states: DriveUpload['state'][]) => v.uploads.filter((u) => states.includes(u.state)).length;
    return {
      // Not what a program has open and will write again.
      uploading: all.reduce((n, v) => n + v.uploadCount - count(v, 'open', 'failed', 'locked'), 0),
      // ⚠ What is left is this computer's, and every drive names the same files.
      stuck: all.reduce((n, v) => n + count(v, 'failed', 'locked'), 0) + new Set(all.flatMap((v) => v.left.map((l) => l.id))).size,
    };
  }

  private want(id: string, w: WantedDrive | null): void {
    const before = JSON.stringify(this.wanted.get(id) ?? null);
    if (w) this.wanted.set(id, w);
    else this.wanted.delete(id);
    if (JSON.stringify(w) !== before) this.deps.onWanted([...this.wanted.values()]);
  }

  private cancelRetry(id: string): void {
    const t = this.retries.get(id);
    if (t) clearTimeout(t);
    this.retries.delete(id);
  }

  /** Attaches it; the answer is the drive as it stands then, up or failed.
   *  `letter` (Windows) is the one the person chose: that one or none. Without
   *  it the drive takes the one it had, or the last that is free. */
  async attach(accountId: string, storage?: string, letter?: string): Promise<DriveView> {
    const id = driveId(accountId, storage);
    const there = this.drives.get(id);
    if (there) return there.view;
    this.cancelRetry(id);
    this.failed.delete(id);
    const wanted: WantedDrive = { ...this.wanted.get(id), accountId, ...(storage ? { storage } : {}), ...(letter ? { letter } : {}) };
    let view = await this.run(id, wanted);
    // The letter it had belongs to something else now: any other will do.
    if (view.phase === 'failed' && wanted.letter && !letter && view.problem === 'failed' && !this.closing) {
      this.log('not on its letter', { letter: wanted.letter });
      this.failed.delete(id);
      const { letter: _taken, ...rest } = wanted;
      view = await this.run(id, rest);
    }
    this.deps.onChange();
    return view;
  }

  private run(id: string, wanted: WantedDrive): Promise<DriveView> {
    const { accountId, storage } = wanted;
    const view: DriveView = {
      id, accountId, storage, phase: 'attaching', path: '', where: '', via: '', leavesCopies: false, folders: [], waiting: [], notices: [],
      uploads: [], uploadCount: 0, left: [], transfers: [],
    };
    const fail = (problem: DriveProblem, detail = ''): DriveView => {
      Object.assign(view, { phase: 'failed', problem, detail, folders: [], waiting: [], uploads: [], uploadCount: 0, left: [] });
      this.failed.set(id, view);
      this.log('failed', { problem, detail });
      if (problem === 'auth') this.deps.onSignedOut(accountId);
      return view;
    };
    const proc = this.deps.start(accountId, mountArgs(wanted));
    if (!proc) return Promise.resolve(fail('no-engine'));

    return new Promise((resolve) => {
      let ended: () => void = () => {};
      const drive: Drive = { view, wanted, proc, control: null, ended: new Promise((r) => (ended = r)), leaving: false, unwanted: false, asking: null, next: null, asked: 0 };
      this.drives.set(id, drive);
      this.deps.onChange();
      this.log('attaching', { account: accountId, storage: storage ?? '' });

      let refused: { code: string; message: string } | null = null;
      let lastError = '';
      const out = new LineReader((line) => {
        let ev: Record<string, unknown>;
        try {
          ev = JSON.parse(line) as Record<string, unknown>;
        } catch {
          return;
        }
        if (ev?.event === 'failed') refused = { code: String(ev.code ?? ''), message: String(ev.message ?? '') };
        if (ev?.event !== 'mounted' || view.phase !== 'attaching') return;
        const text = (k: string) => (typeof ev[k] === 'string' ? (ev[k] as string) : '');
        view.path = text('path');
        view.where = text('where') || view.path;
        view.via = text('via');
        view.leavesCopies = ev.leaves_copies === true;
        // Without a channel it is a drive all the same: its folders stay locked.
        const address = text('control');
        const connect = this.deps.connect ?? ((at, on) => new DriveControl(at, on));
        if (address) {
          drive.control = connect(address, { notice: (n) => this.notice(drive, n), changed: () => void this.refresh(id), uploads: (u, count) => this.uploads(drive, u, count) });
          void drive.control.watch().catch((err: unknown) => this.log('its notices do not arrive', String((err as Error)?.message ?? err)));
        }
        view.phase = 'attached';
        this.restarts.set(id, { up: Date.now(), n: this.restarts.get(id)?.n ?? 0 });
        const letter = letterOf(view.path);
        this.want(id, { accountId, ...(storage ? { storage } : {}), ...(letter ? { letter } : {}) });
        this.log('attached', { where: view.where, via: view.via });
        void this.refresh(id);
        this.deps.onChange();
        resolve(view);
      });
      const err = new LineReader((line) => {
        if (line.trim()) lastError = line.trim();
      });
      proc.stdout?.on('data', (c) => out.push(c));
      proc.stderr?.on('data', (c) => err.push(c));
      // Written to nowhere, held open: the drive takes itself off when it
      // closes, also when this app is killed.
      proc.stdin?.on('error', () => {});

      let over = false;
      const end = (code: number | null, why = '') => {
        if (over) return;
        over = true;
        out.flush();
        err.flush();
        drive.control?.close();
        if (this.drives.get(id) === drive) this.drives.delete(id);
        ended();
        if (view.phase === 'attaching') {
          resolve(fail(PROBLEMS[refused?.code ?? ''] ?? 'failed', refused?.message || why || lastError || `exit ${code ?? '?'}`));
        } else if (drive.leaving || code === 0) {
          // Taken off, here or in the file manager.
          this.log('detached', { where: view.where });
          if ((drive.unwanted || !this.closing) && !this.anew.has(id)) this.want(id, null);
        } else {
          fail('stopped', why || lastError);
          if (!this.closing) {
            const was = this.restarts.get(id);
            const n = (was && Date.now() - was.up < STEADY_MS ? was.n : 0) + 1;
            this.restarts.set(id, { up: Date.now(), n });
            if (n <= RESTARTS) this.retry(id, n);
            else this.deps.onStopped(view);
          }
        }
        this.deps.onChange();
      };
      proc.on('error', (e) => end(null, e.message));
      proc.on('close', (code) => end(code));
    });
  }

  private notice(drive: Drive, n: DriveNotice): void {
    if (!n.text) return;
    drive.view.notices = [{ ...n, id: ++this.noticeIds }, ...drive.view.notices].slice(0, KEPT_NOTICES);
    this.log('notice', { kind: n.kind });
    this.deps.onNotice(drive.view, n);
    this.deps.onChange();
  }

  private uploads(drive: Drive, u: DriveUpload[], count: number): void {
    const fewer = count < drive.view.uploadCount;
    drive.view.uploads = u;
    drive.view.uploadCount = count;
    this.deps.onChange();
    if (fewer) void this.refresh(drive.view.id);
  }

  /** Asks the drive for its encrypted folders and its uploads: now, for a person
   *  who has done something, or else a moment after the last time. */
  refresh(id: string, now = false): Promise<void> {
    const drive = this.drives.get(id);
    if (!drive?.control) return Promise.resolve();
    const every = this.deps.askEvery ?? ASK_EVERY;
    const ask = (): Promise<void> => {
      drive.asking = this.ask(drive).finally(() => {
        drive.asking = null;
        drive.asked = Date.now();
      });
      return drive.asking;
    };
    if (!drive.asking && (now || Date.now() >= drive.asked + every)) return ask();
    // ⚠ The one that is under way may have looked before what is asked about.
    if (now) return drive.asking!.then(() => this.refresh(id, true));
    drive.next ??= (drive.asking ?? Promise.resolve())
      .then(() => new Promise<void>((r) => setTimeout(r, Math.max(0, drive.asked + every - Date.now()))))
      .then(() => {
        drive.next = null;
        if (this.drives.get(id) === drive) return this.refresh(id);
      });
    // What is known is no older than that, and what is new is told by onChange.
    return drive.asking ?? Promise.resolve();
  }

  private async ask(drive: Drive): Promise<void> {
    if (!drive.control) return;
    try {
      const st = await drive.control.status();
      const v = drive.view;
      const now = () => JSON.stringify([v.folders, v.waiting, v.uploads, v.left, v.transfers, v.notices.length]);
      const before = now();
      v.folders = st.folders;
      v.waiting = st.waiting;
      v.uploads = st.uploads;
      v.uploadCount = st.uploads.length;
      v.leavesCopies ||= st.leavesCopies;
      v.left = st.left ? await drive.control.left() : [];
      // Somebody has decided about every file, here or in a terminal.
      if (!st.left) v.notices = v.notices.filter((n) => !n.actions.includes('recover'));
      v.transfers = await drive.control.transfers();
      if (now() !== before) this.deps.onChange();
    } catch (err) {
      this.log('no status', String((err as Error)?.message ?? err));
    }
  }

  private control(id: string): DriveControl {
    const c = this.drives.get(id)?.control;
    if (!c) throw new DriveControlError('gone', 'the drive is not running any more');
    return c;
  }

  async unlock(id: string, folder: string, secret: DriveSecret): Promise<{ root: string; unsaved: string }> {
    const r = await this.control(id).unlock(folder, secret);
    const drive = this.drives.get(id);
    // What it said about this folder being locked is over.
    if (drive) drive.view.notices = drive.view.notices.filter((n) => n.folder !== r.root || !n.actions.includes('unlock'));
    this.log('unlocked');
    await this.refresh(id, true);
    this.deps.onChange();
    return r;
  }

  async lock(id: string, folder: string): Promise<void> {
    await this.control(id).lock(folder);
    this.log('locked');
    await this.refresh(id, true);
  }

  /** Does what the person chose for a file that is not on the server. */
  async recover(id: string, item: string, action: RecoverAction, to: { file: string; readable: boolean } | null = null): Promise<void> {
    try {
      await this.control(id).recover(item, action, to);
      this.log('recovered', { action });
    } finally {
      await this.refresh(id, true);
    }
  }

  /** The file `item` that is not on the server, asked for again when it is not
   *  among those known here. */
  async leftFile(id: string, item: string): Promise<DriveLeft | null> {
    const known = () => this.drives.get(id)?.view.left.find((l) => l.id === item) ?? null;
    if (!known()) await this.refresh(id, true);
    return known();
  }

  /**
   * The drive a file on this computer is on, with the file's path on the
   * server. null: it is on none. ⚠ Rejects when it is on one that cannot say:
   * an ordinary file is what it is NOT, and its working copy would go to the
   * server unencrypted.
   */
  async resolve(localPath: string): Promise<{ accountId: string; remote: string; encrypted: boolean } | null> {
    const platform = this.deps.platform ?? process.platform;
    const file = localPathForm(localPath, platform);
    if (!file) return null;
    for (const { view, control } of this.drives.values()) {
      const root = view.path ? localPathForm(view.path, platform) : null;
      if (!root || !root.keyParts.every((part, i) => part === file.keyParts[i])) continue;
      if (!control) throw new DriveControlError('gone', 'the drive has no control channel');
      const at = await control.resolve(localPath);
      if (at) return { accountId: view.accountId, remote: at.stored, encrypted: at.encrypted };
    }
    return null;
  }

  /** Takes it off. Rejects with `busy` while a document is open for writing. */
  async detach(id: string, opts: { force?: boolean } = {}): Promise<void> {
    this.cancelRetry(id);
    this.failed.delete(id);
    const drive = this.drives.get(id);
    if (!drive) {
      this.want(id, null);
      this.deps.onChange();
      return;
    }
    drive.leaving = true;
    if (!this.closing && !this.anew.has(id)) drive.unwanted = true;
    const before = drive.view.phase;
    drive.view.phase = 'detaching';
    this.deps.onChange();
    try {
      if (drive.control) await drive.control.unmount(opts.force === true);
      // Not up yet: its input ends, and it goes.
      else drive.proc.stdin?.end();
      await drive.ended;
    } catch (err) {
      // It ended while it was answering.
      if (err instanceof DriveControlError && err.code === 'gone') {
        await drive.ended;
        return;
      }
      drive.leaving = false;
      drive.unwanted = false;
      drive.view.phase = before;
      this.deps.onChange();
      throw err;
    }
  }

  /** An account that is gone from the app takes its drives along. */
  async forget(accountId: string): Promise<void> {
    const ids = new Set([...this.wanted.values()].filter((w) => w.accountId === accountId).map((w) => driveId(w.accountId, w.storage)));
    for (const d of this.drives.values()) if (d.view.accountId === accountId) ids.add(d.view.id);
    for (const id of ids) await this.detach(id, { force: true }).catch((err: unknown) => this.log('not detached', String((err as Error)?.message ?? err)));
  }

  /** Whether a restart of the app would cost the person something: a folder
   *  whose password they would have to type again, or a save that waits or is
   *  on its way. */
  inUse(): boolean {
    return [...this.drives.values()].some((d) => d.view.phase !== 'attached' || d.view.waiting.length > 0 || d.view.uploadCount > 0 || d.view.folders.some((f) => f.state !== 'locked'));
  }

  /**
   * Every drive off, for the app to end; they come back with it. The paths of
   * the documents that are open for writing when there are any, and nothing is
   * forced off then.
   */
  async closeAll(opts: { force?: boolean } = {}): Promise<string[]> {
    this.closing = true;
    for (const id of [...this.retries.keys()]) this.cancelRetry(id);
    const busy: string[] = [];
    await Promise.all(
      [...this.drives.keys()].map((id) =>
        this.detach(id, opts).catch((err: unknown) => {
          if (err instanceof DriveControlError && err.code === 'busy') busy.push(...err.paths);
          else this.log('not detached', String((err as Error)?.message ?? err));
        }),
      ),
    );
    if (busy.length) {
      // The app stays, and so do its drives.
      this.closing = false;
      for (const id of this.wanted.keys()) void this.bringBack(id, 1);
    }
    return busy;
  }

  up(): boolean {
    return this.drives.size > 0;
  }
}
