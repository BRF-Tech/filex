// "Send to filex": files and folders of this computer, picked in the
// operating system's file manager and uploaded to a folder chosen in the
// filex window.
//
// The way through the app:
//
//   1. The menu entry (src/send-menu.ts, build/installer.nsh) starts the app
//      with `--send <path>…`. A running app gets that command line as its
//      second instance; one that was closed starts with it.
//   2. The paths are gathered into ONE batch (SendTray): Explorer starts the
//      app once per selected file, and the person made one choice.
//   3. The window asks where: the explorer's own folder chooser
//      (packages/core FileExplorer `sendFiles`), with the account when there
//      is more than one. Nothing is read and nothing is sent before that.
//   4. The folders are walked (planSend) and the files handed to the page as
//      real File objects (main.ts fillSendInput), so the upload is the
//      explorer's: resumable, encrypted in an encrypted folder, in the
//      operations center.
//
// ⚠⚠ Only a menu on this computer starts it. A web page can open a `filex://`
// link, so a command line that carries one never sends anything, whatever
// else is on it (sendPathsFrom), and no link is read as a request to send.
//
// PURE (node only): measured in desktop/test/send.test.ts.

import fs from 'node:fs';
import nodePath from 'node:path';

import { classifyArgv, localPathForm } from './openwith.ts';

/** The switch the menu entries start the app with. */
export const SEND_FLAG = '--send';

/**
 * The paths a command line asks to send, resolved against the folder it was
 * run in; null when it does not ask to send anything (no SEND_FLAG).
 *
 * ⚠ The switch counts wherever it stands: Chromium moves switches in front of
 * the other arguments when it hands a second instance's command line over.
 * ⚠ A line with a `filex://` link on it sends NOTHING ([]): the browser is the
 * one that starts the app with a link.
 */
export function sendPathsFrom(
  argv: readonly string[],
  opts: { defaultApp?: boolean; cwd?: string; platform?: NodeJS.Platform } = {},
): string[] | null {
  if (!argv.includes(SEND_FLAG)) return null;
  // Any spelling: a scheme's case does not matter to the system that started us.
  if (argv.some((a) => /^["'\s]*filex:/i.test(a))) return [];
  const { files } = classifyArgv(argv);
  // Run from source (`electron .`) the first path is the project's own folder,
  // not always argument 1: a second start has the switches in front of it.
  if (opts.defaultApp) files.shift();
  const p = (opts.platform ?? process.platform) === 'win32' ? nodePath.win32 : nodePath.posix;
  const cwd = opts.cwd || process.cwd();
  return files.map((f) => p.resolve(cwd, f));
}

/** One "Send to filex": what the person picked, waiting for a folder. */
export interface SendBatch {
  id: string;
  paths: string[];
  /** The folder was chosen: what arrives now is the next batch. */
  taken: boolean;
}

/**
 * The batch the menu entries fill. Explorer starts the app once per selected
 * file, seconds apart on a busy computer, so a path that arrives while the
 * window is still asking where joins the batch it is asking about: one
 * selection is one question.
 */
export class SendTray {
  private readonly batches = new Map<string, SendBatch>();
  private open: SendBatch | null = null;
  private last = 0;
  private readonly platform: NodeJS.Platform;

  constructor(platform: NodeJS.Platform = process.platform) {
    this.platform = platform;
  }

  /** Adds paths to the open batch (a new one when there is none); null when there is nothing to add. */
  add(paths: readonly string[]): SendBatch | null {
    if (!paths.length) return null;
    if (!this.open) {
      this.open = { id: 'send-' + ++this.last, paths: [], taken: false };
      this.batches.set(this.open.id, this.open);
    }
    const seen = new Set(this.open.paths.map((p) => localPathForm(p, this.platform)?.key));
    for (const p of paths) {
      const key = localPathForm(p, this.platform)?.key;
      if (!key || seen.has(key)) continue;
      seen.add(key);
      this.open.paths.push(p);
    }
    return this.open;
  }

  /** The batch waiting for a folder. */
  pending(): SendBatch | null {
    return this.open;
  }

  /** The folder was chosen: the batch is closed to what arrives after it. Given
   *  once: a second question about it (asked while it was being taken) gets null. */
  take(id: string): SendBatch | null {
    const b = this.batches.get(id);
    if (!b || b.taken) return null;
    b.taken = true;
    if (this.open === b) this.open = null;
    return b;
  }

  /** Sent, or not wanted: nothing of it is kept. */
  drop(id: string): void {
    if (this.open?.id === id) this.open = null;
    this.batches.delete(id);
  }

  /** The window that asks and uploads is gone: nothing waits any more. */
  clear(): void {
    this.open = null;
    this.batches.clear();
  }
}

/** One picked thing, as the window names it. */
export interface SendItem {
  path: string;
  name: string;
  dir: boolean;
}

/** What is really there of the picked paths: files and folders, and the ones that are neither or gone. */
export async function describeSend(paths: readonly string[]): Promise<{ items: SendItem[]; missing: string[] }> {
  const items: SendItem[] = [];
  const missing: string[] = [];
  for (const p of paths) {
    const st = await fs.promises.stat(p).catch(() => null);
    const name = nodePath.basename(p);
    // A drive or the root of the disk has no name of its own to be sent under.
    if (st && name && (st.isDirectory() || st.isFile())) items.push({ path: p, name, dir: st.isDirectory() });
    else missing.push(p);
  }
  return { items, missing };
}

/** One file to upload. */
export interface SendFile {
  path: string;
  /** What it is called there: a link's own name, not that of the file it names. */
  name: string;
  /** '' for a file picked on its own, else one of `dirs`. */
  dir: string;
  /** The picked folder it was found in, as it really is on the disk. Its bytes
   *  come from inside it or are not sent (stillInside). */
  root?: string;
}

/** What a send uploads: folders (parents first) and files with the folder they go in. */
export interface SendPlan {
  dirs: string[];
  files: SendFile[];
  /** Relative paths of what is not sent: it could not be read, is no file
   *  (a socket, a pipe, a device), or is a link that is not followed. */
  unreadable: string[];
}

const isInside = (root: string, file: string) => {
  const rel = nodePath.relative(root, file);
  return !!rel && rel !== '..' && !rel.startsWith('..' + nodePath.sep) && !nodePath.isAbsolute(rel);
};

/**
 * Walks the picked items: every folder below them, empty ones included.
 *
 * What the person picked is theirs to pick, a link too. What is INSIDE a
 * picked folder they may not have looked at: a link to a file is sent only
 * when the file is in the same picked folder (a folder that came from someone
 * else could name a private key of this computer), and a link to a folder is
 * never followed (it can lead back up into the folder being walked). Both are
 * said.
 */
export async function planSend(items: readonly SendItem[]): Promise<SendPlan> {
  const plan: SendPlan = { dirs: [], files: [], unreadable: [] };
  const known = new Set<string>();
  const walk = async (dir: string, rel: string, root: string): Promise<void> => {
    let entries: fs.Dirent[];
    try {
      entries = await fs.promises.readdir(dir, { withFileTypes: true });
    } catch {
      plan.unreadable.push(rel);
      return;
    }
    // Two picked folders of one name (a search result) are one folder there.
    if (!known.has(rel)) {
      known.add(rel);
      plan.dirs.push(rel);
    }
    entries.sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
    for (const e of entries) {
      const at = nodePath.join(dir, e.name);
      const below = rel + '/' + e.name;
      if (e.isDirectory()) await walk(at, below, root);
      else if (e.isFile()) plan.files.push({ path: at, name: e.name, dir: rel, root });
      else {
        const real = e.isSymbolicLink() ? await fs.promises.realpath(at).catch(() => null) : null;
        const st = real && isInside(root, real) ? await fs.promises.stat(real).catch(() => null) : null;
        if (st?.isFile()) plan.files.push({ path: real!, name: e.name, dir: rel, root });
        else plan.unreadable.push(below);
      }
    }
  };
  for (const item of items) {
    if (!item.dir) {
      plan.files.push({ path: item.path, name: item.name, dir: '' });
      continue;
    }
    // Walked from where it really is, so every path below it is the real one.
    const root = await fs.promises.realpath(item.path).catch(() => null);
    if (root) await walk(root, item.name, root);
    else plan.unreadable.push(item.name);
  }
  return plan;
}

/**
 * Is it still the file that was planned? Asked for each file right before it
 * is handed to the page: a folder others can write to may have changed since
 * it was walked, a file in it replaced by a link that leads out of it.
 *
 * ⚠ It narrows that gap, it does not close it: the browser opens the file by
 * its path, later than this. Someone who can change the folder at the very
 * moment it is sent can still win that race.
 */
export async function stillInside(f: SendFile): Promise<boolean> {
  const real = await fs.promises.realpath(f.path).catch(() => null);
  if (!real || (f.root && !isInside(f.root, real))) return false;
  const st = await fs.promises.stat(real).catch(() => null);
  return !!st?.isFile();
}

/** How many files one hand-over to the page carries (main.ts fillSendInput). */
export const SEND_CHUNK = 500;

/**
 * Windows gives a program at most 32,767 characters of command line, so a
 * "Send to" of a few hundred files is at its limit: what is this long may
 * have lost some, and the person is told. Linux hands the running app the
 * whole line: 15,000 files, 1.7 MB, measured with Electron 44.4.5. macOS is
 * not measured (packaging/mac/check.sh asks it).
 */
export function mayBeCut(argv: readonly string[], platform: NodeJS.Platform = process.platform): boolean {
  return platform === 'win32' && argv.reduce((n, a) => n + a.length + 3, 0) >= 32_000;
}
