/**
 * Import from another cloud - the wire shapes of `/api/files/imports`
 * (backend handlers/imports.go) and a client over whatever transport the
 * surface has: the explorer's own, or the admin app's axios.
 *
 * ⚠ The credential of the other cloud never comes here: it goes from that
 * cloud to the server, which says only whether it has one (`connected`).
 */
import type { ManagerResponse } from '../composables/useFileApi';
import { listingAddress } from './internalPaths';

/** What happens to a file whose name is taken here. */
export type ImportConflict = 'skip' | 'overwrite' | 'keep_both';

/** A person's connection to another cloud. */
export interface ImportSource {
  id: number;
  provider: string;
  url: string;
  login: string;
  account: string;
  keep: boolean;
  /** The server can still open it. False: sign in again. */
  connected: boolean;
}

export interface ImportCounts {
  found: number;
  found_bytes: number;
  folders: number;
  copied: number;
  unchanged: number;
  skipped: number;
  failed: number;
  here_bytes: number;
}

/** One folder there and where it goes here. */
export interface ImportJob {
  id: number;
  source_id: number;
  /** `''`: everything. */
  source_path: string;
  /** `storage://folder`, `''` when the storage is gone. */
  dest: string;
  conflict: ImportConflict;
  op_id: number;
  /** The run's operation status: pending, running, cancelling, ok, partial,
   *  failed, cancelled. */
  status: string;
  running: boolean;
  error_code?: string;
  /** Why it stopped, in the reader's language. */
  message?: string;
  counts: ImportCounts;
  created_at: string;
  finished_at?: string | null;
}

export interface ImportsState {
  enabled: boolean;
  /** The server can keep a credential (FILEX_SECRET_KEY is set). */
  can_store: boolean;
  sources: ImportSource[];
  imports: ImportJob[];
}

export interface ImportFolders {
  in: string;
  folders: { name: string; path: string }[];
  /** Files directly in the folder, and their size. */
  files: number;
  bytes: number;
}

export interface ImportProblem {
  path: string;
  is_folder: boolean;
  reason: string;
  /** The reason as a sentence. */
  message: string;
}

/** What starting one answers: the import, and its operation's row. */
export interface ImportStarted {
  import: ImportJob;
  op: Record<string, unknown>;
}

export interface ImportRequest {
  source_id: number;
  source_folder: string;
  dest: string;
  conflict: ImportConflict;
  keep: boolean;
}

/** One request: `path` is under `/api/files`. */
export type ImportsCall = <R>(method: string, path: string, body?: unknown) => Promise<R>;

export function importsClient(call: ImportsCall) {
  const one = (id: number) => `/imports/${id}`;
  return {
    state: () => call<ImportsState>('GET', '/imports'),
    /** Begins the sign-in at the person's own server. */
    connect: (url: string) => call<{ sign_in: string; url: string; login_url: string }>('POST', '/imports/connect', { url }),
    /** Whether they have allowed it there yet. */
    poll: (key: string) =>
      call<{ pending: boolean; source?: ImportSource }>('POST', `/imports/connect/${encodeURIComponent(key)}`),
    connectPassword: async (url: string, login: string, password: string) =>
      (await call<{ source: ImportSource }>('POST', '/imports/sources', { url, login, password })).source,
    folders: (source: number, folder: string) =>
      call<ImportFolders>('GET', `/imports/sources/${source}/folders?in=${encodeURIComponent(folder)}`),
    disconnect: async (source: number) =>
      (await call<{ source: ImportSource }>('POST', `/imports/sources/${source}/disconnect`)).source,
    start: (req: ImportRequest) => call<ImportStarted>('POST', '/imports', req),
    again: (id: number) => call<ImportStarted>('POST', `${one(id)}/run`),
    problems: (id: number, state: 'failed' | 'skipped', after = 0) =>
      call<{ problems: ImportProblem[]; next: number }>('GET', `${one(id)}/problems?state=${state}&after=${after}`),
    remove: (id: number) => call<void>('DELETE', one(id)),
    /** An import is an operation, and is cancelled as one. */
    cancel: (op: number) => call<void>('POST', `/ops/${op}/cancel`),
    /** A folder of filex, for the destination picker. */
    index: (path: string) =>
      call<ManagerResponse>('GET', `/manager?action=index&path=${encodeURIComponent(listingAddress(path))}`),
  };
}

export type ImportsClient = ReturnType<typeof importsClient>;

/** The explorer's transport as an ImportsCall. */
export function importsCall(
  json: <R>(url: string, init?: RequestInit) => Promise<R>,
  managerEndpoint: string,
): ImportsCall {
  const root = managerEndpoint.replace(/\/manager(\?.*)?$/, '');
  return (method, path, body) =>
    json(`${root}${path}`, {
      method,
      ...(body === undefined ? {} : { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }),
    });
}

/** The address as a person reads it: no scheme. */
export function importHost(url: string): string {
  return url.replace(/^https?:\/\//, '');
}

/** The folder a chosen source folder is offered as here. */
export function importFolderName(sourceFolder: string): string {
  return sourceFolder.split('/').filter(Boolean).pop() ?? 'Nextcloud';
}

/** `storage://folder` with one more folder in it. */
export function joinDestination(dest: string, name: string): string {
  const clean = name.trim();
  if (!clean) return dest;
  return dest.endsWith('/') ? dest + clean : `${dest}/${clean}`;
}
