// Folder sync, driven by the `filex` CLI that ships inside the app.
//
// The engine itself lives in the Go binary (backend/internal/filesync). Electron
// does NOT reimplement it, for two reasons:
//
//   - Sync deletes files. That logic is tested against a real server and an
//     in-memory one; a second implementation in TypeScript would be a second
//     set of bugs, in the least forgiving part of the product.
//   - The same binary is the CLI users asked for. One implementation, two
//     front ends: `filex sync run` in a terminal and this app do the same thing
//     to the same state file, so they can never disagree about what is paired.
//
// The app therefore shells out for everything and keeps no pairing state of its
// own — ~/.filex/sync/pairs.json is the single source of truth. (A portable
// build moves that one directory next to its .exe with FILEX_SYNC_DIR; see
// engineEnv below. It is still one store, just not in the home directory of a
// machine the user is only borrowing.)

import { spawn, execFile } from 'node:child_process';
import { existsSync } from 'node:fs';
import path from 'node:path';
import { app } from 'electron';
import type { Account } from './accounts.js';
import { portableMode } from './portable.js';
import { engineTlsEnv } from './tls-trust.js';
import {
  absorbStderr,
  absorbStdout,
  LineReader,
  markExited,
  newStatus,
  refusalApplies,
  retainPairs,
  takeHolds,
  type SyncStatus,
} from './syncstatus.js';
import { engineCopy, restartAgain, restartDelay, watchArgs, watchersWanted, type WatchPrefs } from './sync-policy.js';
import { CURRENT_CHANNEL } from './channel.js';
import { log } from './log.js';
import { processEnded } from './proc-ended.js';

export type { SyncActivity, SyncStatus, LiveState, PairHealth, LocalNote } from './syncstatus.js';

export interface Pair {
  id: string;
  local: string;
  remote: string;
  account?: string;
  paused?: boolean;
  /** Single-file pair: local is a file path, remote names a file. */
  file?: boolean;
  /** The engine is holding items here that the server does not have (or has
   *  differently) until someone decides — see heldItems in sync-policy.ts. */
  hold_new?: boolean;
  /** How many items the pair holds. */
  held?: number;
  /** A Files On-Demand folder (Windows): the account's filex folder shown in
   *  File Explorer, files downloading when opened (backend internal/ondemand). */
  on_demand?: boolean;
  /** Which copy of filex registered it with Explorer (engineCopy). */
  on_demand_by?: string;
}

/**
 * The SAFETY-NET interval. Since 0.43 this is not the speed: the engine syncs
 * a change the moment the server announces it (or the local file system
 * reports it), and at this interval it only CHECKS — the server's change log
 * for what the stream may have missed, the local tree for what the file-system
 * watcher may have missed, a failed folder that is due a retry — and walks a
 * pair only when one of those says so, or its --full-every safety net is due.
 * Measured before the live path: a browser save took 6–25 s to reach the
 * synced file (median 15 s), because it waited for this lap.
 */
const WATCH_INTERVAL = '30s';

/**
 * Locates the bundled CLI.
 *
 * ⚠ Returns null rather than a guessed path when it is missing. The UI shows
 * that plainly — a sync panel that looks armed but silently transfers nothing is
 * worse than one that says the engine is not installed.
 */
export function cliPath(): string | null {
  const exe = process.platform === 'win32' ? 'filex.exe' : 'filex';
  const appPath = app.getAppPath();
  const candidates = [
    process.env.FILEX_CLI, // explicit override
    // Packaged: electron-builder copies build/bin -> resources/bin.
    path.join(process.resourcesPath ?? '', 'bin', exe),
    // ⚠ Unpackaged (`electron .`): getAppPath() is the desktop/ folder itself,
    // so the binary sits at desktop/build/bin — NOT one level up. Without this
    // the app ran from source with "the sync engine is missing", while the
    // tests passed because they set FILEX_CLI and never exercised this
    // resolution at all.
    path.join(appPath, 'build', 'bin', exe),
    path.join(appPath, '..', 'bin', exe),
  ].filter(Boolean) as string[];
  return candidates.find((p) => existsSync(p)) ?? null;
}

/**
 * The environment every engine invocation gets.
 *
 * ⚠ FILEX_SYNC_DIR is what keeps a PORTABLE copy portable. The engine's store
 * — the pairs and the per-pair baselines (and, from an older filex, a local
 * trash holding real copies of deleted files) — defaults to `~/.filex/sync`, which on a borrowed
 * machine is somebody else's home directory. There is one home for this app's
 * files and it is the folder next to the .exe. See src/portable.ts.
 */
/** Mac App Store copy: the bookmarks of the folders the person picked, for an
 *  engine that opens them itself (backend/internal/macfolders). */
let pickedFolders: () => string[] = () => [];
export function engineOpensFolders(list: () => string[]): void {
  pickedFolders = list;
}

function engineEnv(extra: NodeJS.ProcessEnv = {}): NodeJS.ProcessEnv {
  const p = portableMode();
  const copy = engineCopy(process.platform, CURRENT_CHANNEL, p.portable);
  const picked = pickedFolders();
  return {
    ...process.env,
    ...(p.portable && p.dataDir ? { FILEX_SYNC_DIR: p.syncDir } : {}),
    ...(copy ? { FILEX_COPY: copy } : {}),
    ...(picked.length ? { FILEX_FOLDER_BOOKMARKS: picked.join(',') } : {}),
    ...extra,
  };
}

function run(args: string[], env: NodeJS.ProcessEnv = {}, input?: string): Promise<string> {
  const bin = cliPath();
  if (!bin) {
    return Promise.reject(
      new Error('The sync engine is not bundled with this build (filex CLI not found).'),
    );
  }
  return new Promise((resolve, reject) => {
    const child = execFile(
      bin,
      args,
      { env: engineEnv(env), windowsHide: true, maxBuffer: 8 * 1024 * 1024 },
      (err, stdout, stderr) => {
        if (err) {
          reject(new Error((stderr || stdout || err.message).trim().split('\n').slice(-1)[0]));
          return;
        }
        resolve(stdout);
      },
    );
    if (input === undefined) return;
    child.stdin?.on('error', () => undefined); // ended before it read: said by its exit
    child.stdin?.end(input);
  });
}

/** One change in a pair's folder, without the server (`filex sync do`). */
export async function doInPair(id: string, op: Record<string, unknown>): Promise<{ ok: boolean; code?: string; error?: string; path?: string; local?: string }> {
  return JSON.parse(await run(['sync', 'do', id, '--json'], {}, JSON.stringify(op)));
}

/** What of an account waits to be sent (`filex sync pending`), as it answered. */
export function pendingOfAccount(accountId: string): Promise<string> {
  return run(['sync', 'pending', '--json', '--account', accountId]);
}

/** The pair list, or a rejection when it could not be read — no engine, or a
 *  pairs.json it could not read. ⚠ Which is NOT the same as nothing being
 *  paired: it used to be caught here and answered as `[]`, and every watcher
 *  was stopped for it (sync-policy.ts watchersWanted). */
export async function readPairs(): Promise<Pair[]> {
  return JSON.parse(await run(['sync', 'list', '--json'])) as Pair[];
}

function runForAccount(args: string[], acc: Pick<Account, 'serverUrl' | 'token' | 'insecureSkipTLSVerify'>): Promise<string> {
  return run(args, { FILEX_URL: acc.serverUrl, FILEX_TOKEN: acc.token, ...engineTlsEnv(acc) });
}

/**
 * A `filex` process that stays, for one account: the drives' `filex mount`
 * (src/drive.ts). null when this build carries no engine. Its input is a pipe
 * that is held open; closing it, by ending this app too, ends the process.
 */
export function startEngine(acc: Account, args: string[]): ReturnType<typeof spawn> | null {
  const bin = cliPath();
  if (!bin) return null;
  return spawn(bin, args, {
    env: engineEnv({ FILEX_URL: acc.serverUrl, FILEX_TOKEN: acc.token, ...engineTlsEnv(acc) }),
    windowsHide: true,
    stdio: ['pipe', 'pipe', 'pipe'],
  });
}

/** `filex mount status --json`: every drive of this person on this computer,
 *  also those attached in a terminal. */
export function drivesOnThisComputer(): Promise<string> {
  let timer: ReturnType<typeof setTimeout>;
  const late = new Promise<string>((_resolve, reject) => {
    timer = setTimeout(() => reject(new Error('no answer')), 10_000);
  });
  return Promise.race([run(['mount', 'status', '--json']), late]).finally(() => clearTimeout(timer));
}

/** Keep uses the same account and trust settings as its watcher. */
export async function keepMirror(mirror: string, remote: string, acc: Account): Promise<string> {
  const output = await runForAccount(['sync', 'keep-name', '--', mirror, remote], acc);
  const leaf: string = JSON.parse(output);
  if (!leaf) return mirror;
  if (path.basename(leaf) !== leaf || leaf === '.' || leaf === '..') throw new Error('invalid local folder name');
  return path.join(path.dirname(mirror), leaf);
}

export async function addPair(
  local: string,
  remote: string,
  accountId: string,
  isFile = false,
  lang = '',
  notFilex = false,
): Promise<void> {
  const args = ['sync', 'add', local, remote, '--account', accountId];
  if (isFile) args.push('--file');
  if (notFilex) args.push('--not-filex');
  // A folder it does not take is refused in the person's language.
  await run(args, { FILEX_LANG: lang });
}

/**
 * Files On-Demand (Windows): the account's filex folder becomes a cloud
 * folder in File Explorer showing `storage`, files downloading when opened
 * (`filex sync add --on-demand`). FILEX_ONDEMAND=1 is the engine's preview
 * gate for the command line; the app's switch is the way in here.
 */
export async function addOnDemandPair(root: string, storage: string, accountId: string): Promise<void> {
  await run(['sync', 'add', '--on-demand', root, `${storage}://`, '--account', accountId], { FILEX_ONDEMAND: '1' });
}

export async function removePair(id: string): Promise<void> {
  await run(['sync', 'remove', id]);
}

/** Repoints a pair at a folder that physically moved. The engine keeps the
 *  pair's baseline, so the next run is an ordinary incremental pass. */
export async function movePair(id: string, newLocal: string, lang = '', notFilex = false): Promise<void> {
  await run(['sync', 'move', id, newLocal, ...(notFilex ? ['--not-filex'] : [])], { FILEX_LANG: lang });
}

/** Whether a folder may be synced (`filex sync check-folder`): an encrypted
 *  folder reads as plain text on a filex drive and in an open vault. */
export interface FolderCheck {
  ok: boolean;
  /** It is not known to be filex's: a person who knows better can allow it. */
  canAllow: boolean;
  /** The engine's sentence, in the language asked for. */
  message: string;
}

export async function checkFolder(folder: string, lang: string, isFile = false): Promise<FolderCheck> {
  const args = ['sync', 'check-folder', '--json', ...(isFile ? ['--file'] : []), '--', folder];
  const ans = JSON.parse(await run(args, { FILEX_LANG: lang })) as { ok?: unknown; can_allow?: unknown; message?: unknown };
  return { ok: ans.ok === true, canAllow: ans.can_allow === true, message: typeof ans.message === 'string' ? ans.message : '' };
}

/** The person's word that a pair's folder is on no filex drive and in no open
 *  vault. The engine refuses it for one it knows to be filex's. */
export async function allowPair(id: string, lang: string): Promise<string> {
  return (await run(['sync', 'allow', id], { FILEX_LANG: lang })).trim();
}

/** The engine's judgement of a sync window (`filex sync window --json`,
 *  backend/cmd/filex/syncevents.go judgeSyncWindow). */
export interface WindowCheck {
  ok: boolean;
  /** The canonical HH:MM-HH:MM to store and to start watchers with; '' = any
   *  time (or, with ok false, nothing). */
  window: string;
  code: string;
  /** The engine's sentence, in the language asked for. */
  message: string;
}

/**
 * Asks the engine whether it accepts a sync window. ⚠ The ONLY reader of a
 * window: this app kept an HH:MM parser of its own that was stricter than
 * the engine's ("7:00-9:00", spaces), so a window the engine ran with read
 * as "no window" here (B17). Rejects only when the engine could not be run.
 */
export async function checkWindow(spec: string, lang: string): Promise<WindowCheck> {
  const args = ['sync', 'window', '--json'];
  if (lang) args.push('--lang', lang);
  // `--` first: a window is never a flag, whatever it starts with.
  args.push('--', String(spec ?? ''));
  const ans = JSON.parse(await run(args)) as Partial<WindowCheck>;
  return {
    ok: ans.ok === true,
    window: typeof ans.window === 'string' ? ans.window : '',
    code: typeof ans.code === 'string' ? ans.code : '',
    message: typeof ans.message === 'string' ? ans.message : '',
  };
}

/** The items a pair holds go to the server on its next run. Returns the
 *  engine's one-line answer. */
export async function confirmHeld(id: string): Promise<string> {
  return (await run(['sync', 'confirm', id])).trim();
}

/** The held files the server still has an identical copy of (in the person's
 *  trash, or elsewhere in the pair's storage) are DELETED from this computer;
 *  every other held item stays, held, and the answer says why (task #259).
 *  The engine asks the server, so it runs with the pair's account, and speaks
 *  `lang`. Returns its event stream (sync-policy.ts discardOutcome reads it). */
export async function discardHeld(
  id: string,
  acc: { serverUrl: string; token: string; insecureSkipTLSVerify?: boolean },
  lang: string,
): Promise<string> {
  const args = ['sync', 'discard', id, '--json'];
  if (lang) args.push('--lang', lang);
  return runForAccount(args, acc);
}

export interface SupervisorHooks {
  /** Something about sync changed — repaint. */
  onChange: () => void;
  /** The server refused this account's token. The watcher is already
   *  stopped; the caller marks the account so that reconcile() does not start
   *  it again until the user reconnects. */
  onSignedOut?: (accountId: string) => void;
  /** A pair's run held items for a decision: the cue to re-read the pair
   *  list, which carries the count the app shows. */
  onHold?: (accountId: string, pairId: string, count: number) => void;
  /** The bandwidth limits and sync window a watcher is started with (read at
   *  start; a change means stop + reconcile). */
  watchPrefs?: () => WatchPrefs;
  /** Look at the accounts again (the caller's reconcile): how an engine that
   *  stopped on its own is started again, after restartDelay. Awaited: a
   *  restart that brought no engine up is tried again (restartAgain). */
  restart?: () => void | Promise<unknown>;
}

/** A run longer than this was healthy: a crash after it starts the backoff
 *  over rather than counting on (restartDelay). */
const HEALTHY_RUN_MS = 2 * 60_000;
/** How long stop() waits for a killed watcher to be gone. */
const STOP_WAIT_MS = 10_000;

/**
 * Keeps one `filex sync run --watch` process alive per signed-in account.
 *
 * ⚠ One process per account, never one for all of them: a token authenticates
 * against exactly one server, so a single process would try to sync account B's
 * folders with account A's credentials.
 */
export class SyncSupervisor {
  private procs = new Map<string, ReturnType<typeof spawn>>();
  private status = new Map<string, SyncStatus>();
  private stopping = false;
  private readonly onChange: () => void;
  private readonly onSignedOut: (accountId: string) => void;
  private readonly onHold: (accountId: string, pairId: string, count: number) => void;
  private readonly watchPrefs: () => WatchPrefs;
  private readonly restart: () => void | Promise<unknown>;
  /** Per account: crashes in a row, and the pending restart. */
  private crashes = new Map<string, number>();
  private restartTimers = new Map<string, ReturnType<typeof setTimeout>>();

  constructor(hooks: SupervisorHooks) {
    this.onChange = hooks.onChange;
    this.onSignedOut = hooks.onSignedOut ?? (() => {});
    this.onHold = hooks.onHold ?? (() => {});
    this.watchPrefs = hooks.watchPrefs ?? (() => ({}));
    this.restart = hooks.restart ?? (() => {});
  }

  private cancelRestart(accountId: string): void {
    const t = this.restartTimers.get(accountId);
    if (t) clearTimeout(t);
    this.restartTimers.delete(accountId);
  }

  /** Starts the account's engine again after restartDelay(crashesInARow),
   *  and says when (status.restartAt). */
  private scheduleRestart(accountId: string, st: SyncStatus, crashesInARow: number): void {
    this.crashes.set(accountId, crashesInARow);
    const delay = restartDelay(crashesInARow);
    st.restartAt = Date.now() + delay;
    this.cancelRestart(accountId);
    this.restartTimers.set(
      accountId,
      setTimeout(() => {
        this.restartTimers.delete(accountId);
        void this.restartNow(accountId);
      }, delay),
    );
  }

  /**
   * The restart itself, and ⚠ what happens when it brings no engine up: tried
   * again, one step further along the backoff (sync-policy.ts restartAgain).
   * The timer used to be armed only when a process closed, so a restart that
   * started none was the last one.
   */
  private async restartNow(accountId: string): Promise<void> {
    try {
      await this.restart();
    } catch {
      /* the hook says why in its own log line */
    }
    const st = this.status.get(accountId);
    const again = restartAgain({
      stopping: this.stopping,
      running: this.procs.has(accountId),
      pending: this.restartTimers.has(accountId),
      status: st,
    });
    if (!again || !st) return;
    this.scheduleRestart(accountId, st, (this.crashes.get(accountId) ?? 0) + 1);
    this.onChange();
  }

  statuses(): SyncStatus[] {
    return [...this.status.values()];
  }

  /** Starts watchers for accounts that have pairs, stops the rest. Safe to call
   *  whenever pairs or accounts change. */
  async reconcile(accounts: Account[], tokenFor: (id: string) => string | null): Promise<void> {
    if (this.stopping) return;
    // ⚠ A list that could not be read keeps what runs (watchersWanted): it
    // used to read as "nothing paired" and stop every watcher.
    const pairs = await readPairs().catch((e: unknown) => {
      log('sync', 'could not read the pair list', String((e as Error)?.message ?? e));
      return null;
    });
    const wanted = watchersWanted(accounts, pairs, new Set([...this.procs.keys(), ...this.status.keys()]));

    for (const [id, proc] of this.procs) {
      if (!wanted.has(id)) {
        proc.kill();
        this.procs.delete(id);
      }
    }
    // Including a watcher that had already exited on its own: its account
    // has nothing left to sync, so its last words are not news any more.
    for (const id of [...this.status.keys()]) {
      if (!wanted.has(id)) this.status.delete(id);
    }
    // A running watcher is not restarted for an unpaired folder (it re-reads
    // pairs.json between passes), so the folder's last state goes here.
    if (pairs) {
      for (const [id, st] of this.status) {
        retainPairs(st, new Set(pairs.filter((p) => p.account === id).map((p) => p.id)));
      }
    }
    for (const acc of accounts) {
      if (wanted.has(acc.id) && !this.procs.has(acc.id)) {
        this.cancelRestart(acc.id);
        this.start(acc, tokenFor(acc.id));
      }
    }
    for (const id of [...this.restartTimers.keys()]) {
      if (!wanted.has(id)) this.cancelRestart(id);
    }
    this.onChange();
  }

  private start(acc: Account, token: string | null): void {
    const bin = cliPath();
    if (!bin || !token) return;

    const proc = spawn(
      bin,
      // --limit-down / --limit-up / --window only when Settings asks for them.
      watchArgs(acc.id, this.watchPrefs(), WATCH_INTERVAL),
      {
        env: engineEnv({ FILEX_URL: acc.serverUrl, FILEX_TOKEN: token, ...engineTlsEnv(acc) }),
        windowsHide: true,
        stdio: ['ignore', 'pipe', 'pipe'],
      },
    );
    const st: SyncStatus = newStatus(acc.id);
    this.status.set(acc.id, st);
    this.procs.set(acc.id, proc);
    const startedAt = Date.now();

    // The server refused the token: the engine's `signed_out` event, or its
    // exit status 3. Said once per watcher; the process is stopped here.
    let refused = false;
    const signedOut = () => {
      if (refused || !refusalApplies(this.status.get(acc.id), st)) return;
      refused = true;
      if (this.procs.get(acc.id) === proc) {
        proc.kill();
        this.procs.delete(acc.id);
      }
      st.running = false;
      st.active = null;
      this.onSignedOut(acc.id);
    };
    const holds = () => {
      for (const h of takeHolds(st)) this.onHold(acc.id, h.pairId, h.count);
    };

    // The engine's events are folded into typed state HERE (syncstatus.ts);
    // the UI gets data and the engine's own sentences. One reader per pipe,
    // fed the raw bytes: a read can end mid-line — or inside a multi-byte
    // character — and the tail waits for the rest.
    const out = new LineReader((line) => absorbStdout(st, line));
    const err = new LineReader((line) => absorbStderr(st, line));
    proc.stdout?.on('data', (c: Buffer) => {
      out.push(c);
      holds();
      // The engine says `signed_out` on its stream before it exits with 3.
      signedOut();
      this.onChange();
    });
    proc.stderr?.on('data', (c: Buffer) => {
      err.push(c);
      // macfolders.go: said once at its start, while the engine goes on.
      for (const l of c.toString().split('\n')) if (l.includes('is not open to the sync engine')) log('sync', l.trim());
      signedOut();
      this.onChange();
    });

    // ⚠ 'close', not 'exit': 'exit' can fire while the pipes still hold the
    // process's last words — the one line that says WHY it stopped.
    proc.on('close', (code, signal) => {
      // A watcher this supervisor already let go of — stop() during a root
      // move, reconcile() after a sign-out — must not touch the bookkeeping
      // of its successor. Its exit can land AFTER the replacement started,
      // and deleting the new process's entry here would make the next
      // reconcile() start a second watcher for the same account: two
      // engines racing over one baseline.
      if (this.procs.get(acc.id) !== proc) return;
      this.procs.delete(acc.id);
      out.flush();
      err.flush();
      markExited(st, code, this.stopping, signal);
      holds();
      signedOut();
      // ⚠ An engine that stopped on its own is started again, less often the
      // more it keeps stopping (restartDelay). It used to stay stopped until
      // something else — a folder added, a setting changed — made the app
      // look at its accounts again, with one English line to show for it.
      if (!this.stopping && !refused && st.exited) {
        const n = Date.now() - startedAt > HEALTHY_RUN_MS ? 1 : (this.crashes.get(acc.id) ?? 0) + 1;
        this.scheduleRestart(acc.id, st, n);
      } else if (!st.exited) {
        this.crashes.delete(acc.id);
      }
      this.onChange();
    });
  }

  /** Kills ONE account's watcher. Root migration renames mirrors on disk;
   *  a watcher mid-round holds the old paths in memory and would read the
   *  half-moved tree as a mass local delete. reconcile() restarts it.
   *  Settles once the process has ended (its locks go with it), or after
   *  STOP_WAIT_MS. */
  stop(accountId: string): Promise<void> {
    this.cancelRestart(accountId);
    const proc = this.procs.get(accountId);
    let ended: Promise<void> = Promise.resolve();
    if (proc) {
      ended = processEnded(proc, STOP_WAIT_MS);
      proc.kill();
      this.procs.delete(accountId);
    }
    const st = this.status.get(accountId);
    if (st) {
      st.running = false;
      st.active = null;
    }
    this.onChange();
    return ended;
  }

  stopAll(): void {
    this.stopping = true;
    for (const id of [...this.restartTimers.keys()]) this.cancelRestart(id);
    for (const p of this.procs.values()) p.kill();
    this.procs.clear();
  }
}
