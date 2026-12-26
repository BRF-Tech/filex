/**
 * hostUpload - a host that uploads files itself (task #555).
 *
 * The explorer uploads inside its page. In a phone app that means until the
 * app is closed: Android and iOS stop the page, and a large file stops with
 * it. Such an app has a way of its own that goes on in the background, and
 * `config.startUpload` lets it take the explorer's uploads there.
 *
 * Asked first and answered synchronously, like `config.downloadFile`
 * (lib/hostDownload) and `config.shareFile` (lib/hostShare): `true` means
 * "mine", anything else lets the explorer upload as it does without the hook.
 * Synchronously because the fallback of the Upload button is the browser's
 * file picker, which opens only inside the click that asked for it. A hook
 * that throws is reported and the explorer goes ahead.
 *
 * ⚠ Asked at two moments, told apart by `files`:
 *
 *   - `files: null` - the person pressed Upload and has picked nothing yet.
 *     A host with a picker of its own opens it and uploads what is picked. ⚠
 *     This is the moment a phone app wants: the system's picker hands it
 *     files it can read again with the app closed, while a `File` of the
 *     page dies with the page.
 *   - `files: [...]` - the files are here: dropped, or picked in the
 *     browser's picker after the host declined the first question. `folders`
 *     names the folders of a dropped tree, empty ones included.
 *
 * ⚠ Never asked for a folder inside an encrypted folder or a vault: the
 * explorer encrypts those files as it sends them, and a host would put them
 * there in plaintext. ⚠ EVERY folder the upload would write in is asked about,
 * not the one it was dropped on (`uploadFolders`): a dropped tree merges with
 * what is there, and one of its folders may be a vault already. Never asked either for files the host itself handed the
 * explorer (`uploadFiles` on the element): it asked for the explorer's upload.
 *
 * With the upload comes a `report`: what the host says through it is drawn in
 * the explorer's operations center like an upload of its own, and the folder
 * on screen is read again as files arrive.
 */
import { burstDebounce } from './burstDebounce';
import type { OperationInput, OperationStatus, OperationsStore } from '../composables/useOperations';
import type { DroppedTree } from './dropUpload';

/** One file of an upload the host is asked to take. */
export interface ExplorerUploadFile {
  file: File;
  /** The folder it goes in, below `path`: '' for `path` itself, else one of
   *  `folders` (`Album/2024`). */
  folder: string;
}

/** What the explorer asks the host to upload, as the host is told it. */
export interface ExplorerUpload {
  /** The folder the upload goes into, as the API takes it
   *  (`<storage>://<rel>`): the folder that was open when the person asked. */
  path: string;
  /** The files, or null when the person has picked none yet: the host opens
   *  a picker of its own, or declines and is asked again with the files. */
  files: ExplorerUploadFile[] | null;
  /** Folders to make below `path`, parents before children, empty ones
   *  included. Empty unless a folder was dropped. */
  folders: string[];
}

/** Where one of the host's files stands (`report.file`). */
export interface HostUploadFile {
  /** The host's id for the file, stable across its reports. */
  id: string | number;
  name: string;
  /** Bytes, when known. */
  size?: number;
  /** Bytes sent so far. */
  sent?: number;
  /** `uploading` when left out. */
  status?: 'waiting' | 'uploading' | 'done' | 'error' | 'cancelled';
  /** Why it failed, in the person's language: shown as it is. */
  error?: string;
  /** Stops this file. Set, its row has a Stop button while it is on its way. */
  cancel?: () => void;
}

/** What the host tells the explorer about an upload it took. */
export interface HostUploadReport {
  /** Where one file stands: call it as it moves. The first call for an `id`
   *  adds its row, later ones move it. */
  file(state: HostUploadFile): void;
  /** The upload is over: every file has had its turn, or the person closed
   *  the picker. The folder is read again. Later calls do nothing. */
  done(): void;
}

/** `config.startUpload`: return `true` when the host took the upload. */
export type StartUploadHook = (upload: ExplorerUpload, report: HostUploadReport) => boolean | void;

/** The operations center's group of the host's rows. Not `upload`: that one
 *  is reconciled against the explorer's own list of jobs. */
export const HOST_UPLOAD_GROUP = 'host-upload';

/** A dropped tree as the host is told it. */
export function uploadOfTree(path: string, tree: Pick<DroppedTree, 'files' | 'dirs'>): ExplorerUpload {
  return { path, files: tree.files.map(({ file, dir }) => ({ file, folder: dir })), folders: [...tree.dirs] };
}

/** Every folder an upload writes in, as the API takes it: its own, and those
 *  below it that its files go into or that it makes. */
export function uploadFolders(upload: ExplorerUpload): string[] {
  const base = upload.path.endsWith('/') ? upload.path : `${upload.path}/`;
  const below = new Set([...upload.folders, ...(upload.files ?? []).map((f) => f.folder)]);
  below.delete('');
  return [upload.path, ...[...below].map((dir) => base + dir)];
}

/** A host that took an upload and has said nothing for this long has most
 *  likely forgotten to: its developer is told in the console. */
export const SILENT_HOST_MS = 60_000;

const STATUS: Record<NonNullable<HostUploadFile['status']>, OperationStatus> = {
  waiting: 'running',
  uploading: 'running',
  done: 'done',
  error: 'error',
  cancelled: 'aborted',
};

function rowOf(id: string, f: HostUploadFile): OperationInput {
  const total = typeof f.size === 'number' && f.size > 0 ? f.size : 0;
  const status = STATUS[f.status ?? 'uploading'] ?? 'running';
  const sent = status === 'done' ? total : Math.min(total || Infinity, Math.max(0, f.sent ?? 0));
  return {
    id,
    kind: 'upload',
    name: f.name,
    // Without a size there is no share of it: a moving indicator, not 0%.
    percent: status === 'done' ? 100 : total > 0 ? Math.round((sent / total) * 100) : null,
    status,
    error: status === 'error' ? (f.error ?? '') : null,
    queued: f.status === 'waiting',
    uploadedBytes: sent,
    totalBytes: total || undefined,
    cancellable: status === 'running' && typeof f.cancel === 'function',
  };
}

export interface HostUploadsOptions {
  center: Pick<OperationsStore, 'sync'>;
  /** Read the folder on screen again if an upload into `path` shows there. */
  refresh: (path: string) => void;
  onHookError?: (err: unknown) => void;
}

/** The uploads the host took on this page, and the door that asks it. */
export function createHostUploads(opts: HostUploadsOptions) {
  const rows = new Map<string, { input: OperationInput; actions: { cancel: () => void; dismiss: () => void } }>();
  /** The ids whose row was closed, by the person or by itself some seconds
   *  after it ended, with where the file stood when it was last reported. */
  const closed = new Map<string, OperationStatus>();
  const refreshes = new Set<{ cancel(): void }>();
  const silent = new Set<ReturnType<typeof setTimeout>>();
  let batches = 0;
  let gone = false;

  const publish = () => opts.center.sync(HOST_UPLOAD_GROUP, [...rows.values()]);

  function open(path: string): { report: HostUploadReport; taken(): void; withdraw(): void } {
    const batch = ++batches;
    const mine = `${batch}/`;
    let over = false;
    let spoke = false;
    let quiet: ReturnType<typeof setTimeout> | undefined;
    const heard = () => {
      spoke = true;
      if (quiet === undefined) return;
      clearTimeout(quiet);
      silent.delete(quiet);
      quiet = undefined;
    };
    // Many small files arrive one after another: one read for a burst.
    const arrived = burstDebounce(() => opts.refresh(path), { wait: 400, maxWait: 3000 });
    refreshes.add(arrived);
    const close = () => {
      over = true;
      arrived.cancel();
      refreshes.delete(arrived);
    };
    /** Take this upload's rows off the list; `running` only, or all of them. */
    const drop = (which: 'running' | 'all') => {
      let left = false;
      for (const [key, row] of [...rows]) {
        if (!key.startsWith(mine) || (which === 'running' && row.input.status !== 'running')) continue;
        rows.delete(key);
        left = true;
      }
      if (left) publish();
    };
    // Said to the operations center too: it remembers a row it took off for as
    // long as the row is published, and would not draw the host's second try
    // under the same id.
    const forget = (key: string) => {
      const row = rows.get(key);
      if (!row) return;
      rows.delete(key);
      closed.set(key, row.input.status);
      publish();
    };
    const report: HostUploadReport = {
      file(state) {
        if (over || gone) return;
        heard();
        const key = `${mine}${state.id}`;
        const before = rows.get(key)?.input.status ?? closed.get(key);
        // The host's object may change under us, and its cancel is called
        // later: what is drawn is what was said.
        const said = { ...state };
        const input = rowOf(key, said);
        if (input.status === 'done' && before !== 'done') arrived();
        // A host may say where every file stands again and again. A file whose
        // row was closed is drawn again only when it is on its way again.
        if (closed.has(key) && input.status !== 'running') {
          closed.set(key, input.status);
          return;
        }
        closed.delete(key);
        rows.set(key, {
          input,
          actions: { cancel: () => said.cancel?.(), dismiss: () => forget(key) },
        });
        publish();
      },
      done() {
        if (over || gone) return;
        heard();
        close();
        // A row the host left on its way will not be moved again.
        drop('running');
        opts.refresh(path);
      },
    };
    return {
      report,
      /** The host took it. */
      taken() {
        if (spoke || gone) return;
        quiet = setTimeout(() => {
          if (quiet !== undefined) silent.delete(quiet);
          quiet = undefined;
          console.warn(
            '[filex] config.startUpload returned true, but the upload has not been reported on: call report.file() as it moves and report.done() when it is over, also when nothing was picked.',
          );
        }, SILENT_HOST_MS);
        silent.add(quiet);
      },
      /** The host did not take it: a report it kept anyway says nothing. */
      withdraw() {
        close();
        drop('all');
      },
    };
  }

  return {
    /** Ask the host to take an upload. `true` when it did. `encrypted`:
     *  whether a folder is an encrypted folder or a vault, or lies in one. */
    offer(hook: StartUploadHook | undefined, upload: ExplorerUpload, encrypted: (path: string) => boolean): boolean {
      if (typeof hook !== 'function') return false;
      // In plaintext, that is what a host would send.
      if (uploadFolders(upload).some(encrypted)) return false;
      const { report, taken, withdraw } = open(upload.path);
      try {
        const answer: unknown = hook(upload, report);
        if (answer === true) {
          taken();
          return true;
        }
        if (typeof (answer as PromiseLike<unknown> | null)?.then === 'function') {
          // An `async` hook. Its answer comes too late to be one: the
          // explorer uploads, and the developer is told why both may.
          void Promise.resolve(answer).catch((err: unknown) => opts.onHookError?.(err));
          throw new TypeError('config.startUpload returned a promise: return true at once and upload after it');
        }
      } catch (err) {
        opts.onHookError?.(err);
      }
      withdraw();
      return false;
    },
    /** The explorer is gone: reports that still come do nothing. */
    dispose() {
      gone = true;
      for (const r of refreshes) r.cancel();
      refreshes.clear();
      for (const s of silent) clearTimeout(s);
      silent.clear();
      rows.clear();
      closed.clear();
    },
  };
}
