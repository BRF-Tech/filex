/**
 * coeditRekey - an encrypted folder gets a new key while files in it are open
 * (#630). The server keeps each editing session's key sealed with the folder
 * key and cannot open it, so the page that changes the folder key moves them:
 *
 *   the members are asked to save, and nobody joins meanwhile; they are taken
 *   out, and join again with the new key; each session has its key opened with
 *   the old folder key and sealed with the new.
 *
 * All of that before the old key goes from the folder's key file. The server's
 * half and the reasons for the order: backend/internal/coedit/rekey.go.
 */
import { refusalOf } from './coeditSession';
import { rewrapSessionKey } from './e2eoffice';

export interface RekeySession {
  session: string;
  doc: string;
  path: string;
  members: number;
  unsaved: boolean;
  sealed_key: string;
}

/** A file's version before and after its header was written again: `<size>:<last_modified>`. */
export interface Rewritten {
  from: string;
  to: string;
}

/**
 * The versions the page found before it wrote headers again, for as long as
 * one key change takes. A session that could not be moved at the first try is
 * told of its file at the second one too: the header has its new key by then,
 * and without this the session would take the file for one changed outside.
 */
export class HeaderLog {
  private readonly was = new Map<string, string>();

  /** The file at `path` was at version `sig` before its header was written. */
  wrote(path: string, sig: string): void {
    if (!this.was.has(path)) this.was.set(path, sig);
  }

  /** What to tell the session of the file at `path`, now at version `to`; null: not written here. */
  of(path: string, to: string): Rewritten | null {
    const from = this.was.get(path);
    return from === undefined ? null : { from, to };
  }
}

export interface RekeyTransport {
  state(path: string): Promise<{ sessions?: RekeySession[] }>;
  folder(op: 'ask' | 'close' | 'end', path: string): Promise<{ sessions?: RekeySession[]; until_ms?: number }>;
  reseal(sid: string, body: { was: string; sealed: string; file?: Rewritten }): Promise<unknown>;
}

export interface RekeyWork {
  /** The encrypted folder. */
  root: string;
  previous: CryptoKey;
  fmk: CryptoKey;
  /** Writes the header of the file at `path` for the new key; null: this page never had to. */
  rewrap(path: string): Promise<Rewritten | null>;
  sleep?: (ms: number) => Promise<void>;
  now?: () => number;
}

/** A server without sessions, or an older one: there is nothing to move. */
function noSessions(e: unknown): boolean {
  const r = refusalOf(e);
  return r?.status === 404 || r?.status === 405 || r?.code === 'coedit_off' || r?.code === 'coedit_no_secret_key';
}

/**
 * Moves the folder's editing sessions to the new key. Answers how many could
 * not be moved: the old key has to stay in the key file while there is one.
 * Run before the files are re-wrapped, and once more after: a page that still
 * had the old key may have started a session meanwhile.
 */
export async function moveSessions(t: RekeyTransport | null, w: RekeyWork): Promise<number> {
  if (!t) return 0;
  const sleep = w.sleep ?? ((ms: number) => new Promise<void>((r) => setTimeout(r, ms)));
  const now = w.now ?? Date.now;
  let all: RekeySession[];
  try {
    all = (await t.state(w.root)).sessions ?? [];
  } catch (e) {
    if (noSessions(e)) return 0;
    throw e;
  }
  const scope = (s: RekeySession) => ({ sid: s.session, file: s.doc });
  let old = false;
  for (const s of all) old = old || (await rewrapSessionKey(w.previous, w.fmk, s.sealed_key, scope(s))) !== null;
  if (!old) return 0;

  const asked = await t.folder('ask', w.root);
  const until = Math.min(asked.until_ms ?? 0, now() + 60_000);
  let open = asked.sessions ?? [];
  while (open.some((s) => s.unsaved && s.members > 0) && now() < until) {
    await sleep(1000);
    open = (await t.state(w.root)).sessions ?? [];
  }
  let failed = 0;
  for (const s of (await t.folder('close', w.root)).sessions ?? []) {
    try {
      const sealed = await rewrapSessionKey(w.previous, w.fmk, s.sealed_key, scope(s));
      if (sealed === null) continue; // under the new key already
      const file = await w.rewrap(s.path);
      await t.reseal(s.session, { was: s.sealed_key, sealed, ...(file ? { file } : {}) });
    } catch {
      failed++;
    }
  }
  // Those that could not be moved stay closed for a while, and open as before then.
  if (failed === 0) await t.folder('end', w.root);
  return failed;
}
