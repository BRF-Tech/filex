/**
 * useE2eFolderNews - what a page with an encrypted folder open tells the other
 * computers in it, and what it does with what they tell (#630): the folder has
 * a new key, a file was saved, somebody asks to edit one together.
 *
 * One for every page that opens such a folder: the explorer, and the page of a
 * single document (useE2eDocument). The channel is lib/e2eLive.
 *
 * ⚠ With no channel the outcome is the same, later: the key file is looked at
 * every 30 seconds while the page is on screen.
 */
import { E2E_MARKER_NAME, type E2eMarker } from '../lib/e2ecrypto';
import { folderKeyChanged, readFolderMarker, type FolderKeySource } from '../lib/e2eFolderKey';
import type { E2eLive, E2eLiveEvents } from '../lib/e2eLive';
import type { E2eNoteAction } from '../lib/e2enote';
import type { FileNode } from '../types/FileNode';
import type { FileLockInfo, ManagerResponse } from './useFileApi';
import { isBelowRoot, segmentsBelow, wireJoinPath, type E2eNameView } from './useE2eNames';

const LOOK_EVERY_MS = 30_000;

export interface E2eFolderNewsOptions {
  api: FolderKeySource & {
    index(path: string): Promise<ManagerResponse>;
    fileRow?(path: string): Promise<ManagerResponse>;
    fileLock?(path: string): Promise<FileLockInfo | null>;
  };
  live: () => E2eLive | null;
  names: Pick<E2eNameView, 'namesOn' | 'decodePath' | 'decorate'>;
  /** The folders open here now, with their keys (no vaults). */
  open: () => Map<string, CryptoKey>;
  /** The key file this page opened the folder with. */
  marker: (root: string) => E2eMarker | null;
  /** This page is changing the key itself: what it reads meanwhile is its own. */
  changing: (root: string) => boolean;
  /** The key file was written again, for the same key. */
  adopt: (root: string, marker: E2eMarker) => void;
  /** The folder has another key now: this page's opens nothing new. */
  keyChanged: (root: string, marker: E2eMarker) => void;
  /** `by` saved the file at `inner` (its real path inside the folder). */
  saved?: (root: string, inner: string, by: string) => void;
  /** Something may have changed that nobody told. */
  missed?: (root: string) => void;
  /** `by` asks to edit the file this person has open elsewhere: show it to
   *  them, now. Absent: this page cannot, and does not say that it did. */
  invited?: (wire: string, name: string, by: string) => void;
}

export function createE2eFolderNews(o: E2eFolderNewsOptions) {
  const looking = new Set<string>();
  /** The key file's version that was read last, by folder. */
  const read = new Map<string, string>();
  let timer: ReturnType<typeof setInterval> | undefined;
  /** Who waits to hear that their invitation was shown, by folder and file. */
  const asking = new Map<string, (name: string) => void>();
  /** Invitations that came while nobody was looking at this page. */
  const unseen = new Map<string, () => void>();
  const keyOf = (root: string, inner: string) => `${root}\n${inner}`;
  const hidden = () => typeof document !== 'undefined' && document.visibilityState === 'hidden';

  /** The key file is read again, and the page told when its key is an old one. */
  async function lookAtKey(root: string): Promise<void> {
    const fmk = o.open().get(root);
    if (!fmk || looking.has(root) || o.changing(root)) return;
    looking.add(root);
    try {
      const found = await readFolderMarker(o.api, root);
      if ('problem' in found) return;
      const held = o.marker(root);
      if (JSON.stringify(held) === JSON.stringify(found.marker)) return;
      const other = await folderKeyChanged(held, found.marker, fmk);
      if (o.open().get(root) !== fmk || o.changing(root)) return;
      if (other) o.keyChanged(root, found.marker);
      else o.adopt(root, found.marker);
    } finally {
      looking.delete(root);
    }
  }

  /** Whether the key file was written since it was looked at last. */
  async function written(root: string): Promise<boolean> {
    if (!o.api.fileRow) return true;
    try {
      const row = (await o.api.fileRow(wireJoinPath(root, E2E_MARKER_NAME))).files?.[0];
      if (!row) return true;
      const now = `${row.size ?? 0}:${row.last_modified ?? 0}`;
      const same = read.get(root) === now;
      read.set(root, now);
      return !same;
    } catch {
      return false; // no answer: asked again in a while
    }
  }

  async function look(): Promise<void> {
    o.live()?.tick();
    if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return;
    for (const root of o.open().keys()) if (await written(root)) await lookAtKey(root);
  }

  /** The file's real path inside the folder; null where a name is not readable. */
  async function innerOf(root: string, wire: string): Promise<string | null> {
    if (!isBelowRoot(wire, root)) return null;
    if (!o.names.namesOn(root)) return segmentsBelow(wire, root).join('/');
    const names = await o.names.decodePath(root, wire);
    return names.some((n) => n === null) ? null : names.join('/');
  }

  /** Where the file `inner` names is; null when it is not there (any more). */
  async function wireOf(root: string, inner: string): Promise<string | null> {
    const parts = inner.split('/').filter(Boolean);
    if (parts.length === 0 || parts.some((p) => p === '..' || p === '.')) return null;
    if (!o.names.namesOn(root)) return parts.reduce(wireJoinPath, root);
    let at = root;
    for (const part of parts) {
      const rows: FileNode[] = await o.names.decorate((await o.api.index(at)).files ?? [], { root });
      const row = rows.find((r) => r.basename === part);
      if (!row) return null;
      at = row.path;
    }
    return at;
  }

  /** Tell the others. false: nobody heard it. */
  async function say(root: string, action: E2eNoteAction, wire: string, more: { from?: string; version?: string } = {}): Promise<boolean> {
    const live = o.live();
    if (!live?.isMember(root)) return false;
    try {
      const path = await innerOf(root, wire);
      if (path === null) return false;
      if (more.from === undefined) return await live.send(root, { action, path, version: more.version });
      const from = await innerOf(root, more.from);
      return from !== null && (await live.send(root, { action, path: from, new_path: path }));
    } catch {
      return false;
    }
  }

  /** Ask whoever has the file open elsewhere to edit it together. `shown` hears
   *  the name of the person it was shown to, whenever that is. false: it could
   *  not even be sent. */
  async function invite(root: string, wire: string, shown: (name: string) => void): Promise<boolean> {
    const inner = await innerOf(root, wire).catch(() => null);
    if (inner === null) return false;
    // Before it is sent: the answer may be here first.
    asking.set(keyOf(root, inner), shown);
    return say(root, 'invite', wire);
  }

  /** Whose file it is that somebody asks for is the server's to say. Answered
   *  only once it is on a screen somebody looks at. */
  async function invited(root: string, inner: string, by: string): Promise<void> {
    if (!o.invited || !o.api.fileLock) return;
    if (hidden()) {
      unseen.set(keyOf(root, inner), () => void invited(root, inner, by));
      return;
    }
    try {
      const wire = await wireOf(root, inner);
      if (!wire || !(await o.api.fileLock(wire))?.mine) return;
      o.invited(wire, inner.slice(inner.lastIndexOf('/') + 1), by);
      await say(root, 'invited', wire);
    } catch {
      /* the person who asks keeps their view, and can ask again */
    }
  }

  const events: E2eLiveEvents = {
    note(root, note, from) {
      if (note.action === 'rekeyed') void lookAtKey(root);
      else if (note.action === 'invite' && note.path) void invited(root, note.path, from.name);
      else if (note.action === 'invited' && note.path) asking.get(keyOf(root, note.path))?.(from.name);
      else if (note.action === 'saved' && note.path) o.saved?.(root, note.path, from.name);
    },
    missed(root) {
      void lookAtKey(root);
      o.missed?.(root);
    },
    otherKey: (root) => void lookAtKey(root),
  };

  function onVisible(): void {
    if (hidden()) return;
    const now = [...unseen.values()];
    unseen.clear();
    for (const show of now) show();
  }

  function start(): void {
    if (typeof document !== 'undefined') document.addEventListener('visibilitychange', onVisible);
    timer ??= setInterval(() => void look(), LOOK_EVERY_MS);
  }
  function stop(): void {
    if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', onVisible);
    asking.clear();
    unseen.clear();
    clearInterval(timer);
    timer = undefined;
    read.clear();
  }

  return { events, say, invite, innerOf, lookAtKey, look, start, stop };
}

export type E2eFolderNews = ReturnType<typeof createE2eFolderNews>;
