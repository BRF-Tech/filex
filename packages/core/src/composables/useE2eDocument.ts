/**
 * useE2eDocument - the page of ONE document (`/files/edit`, a desktop window)
 * opened on a file the server may hold only as ciphertext.
 *
 * It asks the server about the file before anything reads it
 * (`fileRow`): a plain file is `plain` and the page goes on as it always did.
 * A file of an encrypted folder is `locked` until the folder's password is
 * typed; then `node` is its row with the name it has for people, `door` hands
 * it to an app in the clear (lib/appPlaintext) and `openCopy` decrypts it for
 * filex's own viewer. A vault's file and a `.fxe` are opened in their folder.
 *
 * The keys are the explorer's kind of ring, one per page, in memory only:
 * nothing of them is in the address, and `lock` - on unmount, and before the
 * browser puts the page aside for its Back button - drops them.
 *
 * #630 - while the document is open the page is on the folder's live channel
 * (useE2eFolderNews): it hears that somebody saved the file, and that the
 * folder has a new key. Then its password is asked again - by the editor
 * itself where one is open and holds what was typed (`keepOpen`), else by the
 * page.
 */
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue';

import type { FileNode } from '../types/FileNode';
import { createAppPlaintextDoor, type AppPlaintextDoor, type PlaintextKeys } from '../lib/appPlaintext';
import { createKeyRing, markerIsVault } from '../lib/e2ecrypto';
import { decryptedCopyUrl, folderKeyByPassword, folderKeyProblemText, folderKeysOf, readFolderMarker } from '../lib/e2eFolderKey';
import { e2eMimeForExt } from '../lib/e2emime';
import { nameHiddenFromServer } from '../lib/appViewer';
import { E2eLive, type E2eLiveEvents } from '../lib/e2eLive';
import { RealtimeClient, type WsTicket } from '../lib/realtime';
import type { FileLockInfo, ManagerResponse } from './useFileApi';
import { createE2eFolderNews } from './useE2eFolderNews';
import { createE2eNameView, isBelowRoot, wireParentPath } from './useE2eNames';

export type E2eDocumentState =
  /** The server has not said yet what the file is. */
  | 'asking'
  /** Not encrypted, or not there: nothing here applies. */
  | 'plain'
  | 'locked'
  | 'open'
  /** A vault's file or a `.fxe`: opened in its folder. */
  | 'elsewhere';

export interface E2eDocumentApi {
  fileRow(path: string): Promise<ManagerResponse>;
  fetchBlob(path: string, opts?: { fresh?: boolean }): Promise<{ blob: Blob; url: string }>;
  fetchArrayBuffer(path: string, opts?: { fresh?: boolean }): Promise<ArrayBuffer>;
  index?(path: string): Promise<ManagerResponse>;
  fileLock?(path: string): Promise<FileLockInfo | null>;
  wsTicket?(): Promise<WsTicket | null>;
}

export interface E2eDocumentOptions {
  api: E2eDocumentApi;
  /** The document's wire path, from the page's address. */
  path: () => string | null;
  t: (key: string, vars?: Record<string, string | number>) => string;
  /** Something on the page holds what was typed and asks for the new password
   *  itself: the document stays when the folder's key changes. */
  keepOpen?: () => boolean;
  /** Somebody else saved the document (`by`), or it may have changed. */
  onSaved?: (by?: string) => void;
}

export function useE2eDocument(opts: E2eDocumentOptions) {
  const { api, t } = opts;
  const ring = createKeyRing();
  const names = createE2eNameView({
    api,
    ring,
    lockedLabel: () => t('e2e.names.locked_item'),
    unreadableLabel: () => t('e2e.names.unreadable_item'),
  });

  const state = ref<E2eDocumentState>('asking');
  /** The encrypted folder (or the vault) the file is in. */
  const root = ref('');
  /** The file's row: as the server sent it while locked, named once open. */
  const node = shallowRef<FileNode | null>(null);
  const busy = ref(false);
  const error = ref('');
  /** The decrypted copy filex's own viewer shows. */
  const copy = ref<{ path: string; url: string } | null>(null);
  /** The row as the server sent it: what a lock goes back to. */
  let sent: FileNode | null = null;
  /** One number per document and lock: an answer to an older one is dropped. */
  let turn = 0;

  function dropCopy(): void {
    if (copy.value) URL.revokeObjectURL(copy.value.url);
    copy.value = null;
  }

  /* ── the folder's live channel (#630) ─────────────────────────────── */

  /** The keys this page had before the folder got new ones: an editing session
   *  that is open goes on with them until the new password is given. Files are
   *  not sealed with them. */
  let old: PlaintextKeys | null = null;
  let taking = false;
  let socket: RealtimeClient | null = null;
  let live: E2eLive | null = null;
  const news = createE2eFolderNews({
    api: {
      fetchBlob: (path, o) => api.fetchBlob(path, o),
      fileRow: (path) => api.fileRow(path),
      fileLock: async (path) => (api.fileLock ? api.fileLock(path) : null),
      index: async (path) => (api.index ? api.index(path) : ({ files: [] } as unknown as ManagerResponse)),
    },
    live: () => live,
    names,
    open: () => {
      const fmk = root.value ? ring.get(root.value) : undefined;
      return new Map(fmk && state.value === 'open' ? [[root.value, fmk]] : []);
    },
    marker: (at) => names.markerCached(at) ?? null,
    changing: () => taking,
    adopt: (at, marker) => names.setMarker(at, marker),
    keyChanged: (at) => {
      const keys = keysFor(node.value?.path ?? '');
      if (opts.keepOpen?.()) {
        old = keys;
        ring.clear();
        live?.closeAll();
        return;
      }
      lock();
      names.forget(at);
      error.value = t('e2e.unlock.key_changed');
    },
    saved: (at, inner, by) => {
      const path = node.value?.path;
      if (path) void news.innerOf(at, path).then((mine) => mine === inner && opts.onSaved?.(by));
    },
    missed: () => opts.onSaved?.(),
  });
  function listen(): void {
    news.start();
    const fmk = ring.get(root.value);
    if (!api.wsTicket || !fmk) return;
    if (!live) {
      const events: E2eLiveEvents = news.events;
      const client = new RealtimeClient({
        getTicket: async () => api.wsTicket!(),
        handlers: {
          onE2eJoined: (m) => live?.joined(m),
          onE2eLeft: (m) => live?.left(m),
          onE2eNote: (m) => void live?.take(m),
          onStatus: (up) => {
            if (!up) live?.offline();
          },
        },
      });
      socket = client;
      live = new E2eLive(
        {
          joinE2e: (at) => client.joinE2e(at),
          leaveE2e: (at) => client.leaveE2e(at),
          sendE2eNote: (at, note) => client.sendE2eNote(at, note),
        },
        events,
      );
      client.subscribe(wireParentPath(node.value?.path ?? root.value));
    }
    live.sync(new Map([[root.value, fmk]]));
  }
  function hush(): void {
    news.stop();
    live?.closeAll();
    live = null;
    socket?.close();
    socket = null;
  }

  /** Forget the keys, the names and the plaintext of this page. */
  function lock(): void {
    turn++;
    hush();
    old = null;
    ring.clear();
    if (root.value) names.forget(root.value);
    dropCopy();
    node.value = sent;
    busy.value = false;
    if (state.value === 'open') state.value = 'locked';
  }

  watch(
    opts.path,
    async (path) => {
      lock();
      const mine = turn;
      root.value = '';
      node.value = sent = null;
      error.value = '';
      state.value = path ? 'asking' : 'plain';
      if (!path) return;
      let answer: ManagerResponse;
      try {
        answer = await api.fileRow(path);
      } catch {
        // Not answered, or refused: the viewer asks for the file itself and
        // says what it hears, as it always did.
        if (mine === turn) state.value = 'plain';
        return;
      }
      if (mine !== turn) return;
      const row = Array.isArray(answer.files) ? (answer.files[0] ?? null) : null;
      if (answer.e2e_vault_root || row?.encrypted === 'file') {
        root.value = answer.e2e_vault_root || wireParentPath(path);
        state.value = 'elsewhere';
        return;
      }
      if (!row || !answer.e2e_root) {
        state.value = 'plain';
        return;
      }
      root.value = answer.e2e_root;
      node.value = sent = { ...row, e2e_root: answer.e2e_root, read_only: row.read_only ?? answer.read_only };
      state.value = 'locked';
    },
    { immediate: true },
  );

  /** Read the folder's key file and open its keys with the password: null when
   *  they are this page's now, else what to say ('' when the document changed
   *  meanwhile and there is nothing to say). */
  async function takeKeys(at: string, password: string): Promise<string | null> {
    const mine = turn;
    const read = await readFolderMarker(api, at);
    if (mine !== turn) return '';
    if ('problem' in read) return folderKeyProblemText(t, read);
    if (markerIsVault(read.marker)) {
      state.value = 'elsewhere';
      return '';
    }
    const opened = await folderKeyByPassword(read.marker, password);
    if (mine !== turn) return '';
    if ('problem' in opened) return folderKeyProblemText(t, opened);
    const keys = await folderKeysOf(read.marker, opened.fmk);
    if (mine !== turn) return '';
    if (!keys) return folderKeyProblemText(t, { problem: 'names' });
    ring.set(at, keys.fmk, keys.names, keys.previous);
    old = null;
    names.setMarker(at, read.marker);
    return null;
  }

  /** The folder's password was changed while the document is open: take the
   *  new key, leaving the document as it is. null when it opened. */
  async function unlockAgain(password: string): Promise<string | null> {
    if (state.value !== 'open') return t('e2e.decrypt_failed');
    taking = true;
    try {
      const wrong = await takeKeys(root.value, password);
      if (wrong === null) listen();
      return wrong;
    } catch {
      return t('e2e.decrypt_failed');
    } finally {
      taking = false;
    }
  }

  /** Try the folder's password. What went wrong is in `error`. */
  async function unlock(password: string): Promise<void> {
    if (!password || busy.value || state.value !== 'locked' || !sent) return;
    const mine = turn;
    const at = root.value;
    const row = sent;
    busy.value = true;
    error.value = '';
    try {
      const wrong = await takeKeys(at, password);
      if (mine !== turn) return;
      if (wrong !== null) {
        error.value = wrong;
        return;
      }
      const named = (await names.decorate([row], { root: at }))[0];
      if (mine !== turn) return;
      node.value = named ?? row;
      state.value = 'open';
      listen();
    } catch {
      if (mine === turn) error.value = t('e2e.decrypt_failed');
    } finally {
      if (mine === turn) busy.value = false;
    }
  }

  function keysFor(path: string) {
    const fmk = isBelowRoot(path, root.value) ? ring.get(root.value) : undefined;
    return fmk ? { fmk, previous: ring.previous(root.value) ?? null } : null;
  }

  /** The door an app's frame reads and saves the file through. */
  const door: AppPlaintextDoor = createAppPlaintextDoor(keysFor);
  const keysNow = door.folderKeys!;
  door.folderKeys = (path) => keysNow(path) ?? (isBelowRoot(path, root.value) ? old : null);

  /** Decrypt the file for filex's own viewer (`viewUrl`). */
  async function openCopy(): Promise<void> {
    const n = node.value;
    const keys = n ? keysFor(n.path) : null;
    if (!n || !keys || copy.value?.path === n.path) return;
    const mine = turn;
    error.value = '';
    try {
      const url = await decryptedCopyUrl(api, keys, n.path, e2eMimeForExt(n.extension));
      if (mine !== turn) {
        if (url) URL.revokeObjectURL(url);
        return;
      }
      // Not encrypted: what the server holds is the file.
      copy.value = { path: n.path, url: url ?? '' };
    } catch {
      if (mine === turn) error.value = t('e2e.decrypt_failed');
    }
  }

  /** The file has a new version: decrypt it again for filex's own viewer. */
  async function refreshCopy(path: string): Promise<boolean> {
    const n = node.value;
    const keys = n && n.path === path ? keysFor(path) : null;
    if (!n || !keys) return false;
    const mine = turn;
    const url = await decryptedCopyUrl(api, keys, path, e2eMimeForExt(n.extension));
    if (mine !== turn) {
      if (url) URL.revokeObjectURL(url);
      return false;
    }
    const was = copy.value?.url;
    copy.value = { path, url: url ?? '' };
    if (was) setTimeout(() => URL.revokeObjectURL(was), 10_000);
    return true;
  }

  /** The page saved the document: the others in the folder are told. */
  function saved(path: string): void {
    void news.say(root.value, 'saved', path);
  }
  /** Ask whoever has the document open elsewhere to edit it together. */
  function invite(shown: (name: string) => void): Promise<boolean> {
    return node.value ? news.invite(root.value, node.value.path, shown) : Promise.resolve(false);
  }

  /** The page's Back copy (bfcache) would keep the keys: it keeps none. */
  function onPageHide(e: PageTransitionEvent): void {
    if (e.persisted) lock();
  }
  if (typeof window !== 'undefined') window.addEventListener('pagehide', onPageHide);
  onBeforeUnmount(() => {
    if (typeof window !== 'undefined') window.removeEventListener('pagehide', onPageHide);
    lock();
  });

  return {
    state,
    root,
    node,
    busy,
    error,
    /** The folder encrypts names too: the document's name is known to this
     *  page only. */
    nameHidden: computed(() => nameHiddenFromServer(node.value)),
    /** The copy for filex's own viewer is there. */
    copyReady: computed(() => !!copy.value && copy.value.path === node.value?.path),
    unlock,
    unlockAgain,
    lock,
    door,
    openCopy,
    refreshCopy,
    saved,
    invite,
    /** What filex's own viewer reads instead of `raw`, the server's bytes. */
    viewUrl: (path: string, raw: string): string => (copy.value?.path === path && copy.value.url) || raw,
  };
}

export type E2eDocument = ReturnType<typeof useE2eDocument>;
