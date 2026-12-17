/**
 * hostShare — a host that shares a file through its own system (task #493).
 *
 * The explorer's Share opens filex's own dialog: a public link, the people
 * and groups with access, a file request. On a phone that is not what "Share"
 * means: there it is the system's share sheet (Android `ACTION_SEND`, the iOS
 * share sheet), which sends the file itself to a chat, a mail, another app.
 *
 * `config.shareFile` lets such a host take the Share of ONE file. It is asked
 * first and answers synchronously, like `config.downloadFile` (lib/hostDownload):
 * `true` means "mine", anything else opens the explorer's dialog as before. A
 * hook that throws is reported and the dialog opens anyway: a broken hook must
 * not turn a click into nothing.
 *
 * With the hook set, the dialog stays one tap away as its own row, "Share by
 * link…", so a link is never lost to the native sheet. Without it the menu,
 * its words and its behaviour are what they were.
 *
 * ⚠ One file only, on purpose:
 *   - the fallback is the share dialog, and a link addresses one node, so a
 *     hook that declines a selection of five would have nowhere to send it;
 *   - a phone has to download every file before its share sheet opens, and a
 *     host taking an array would have to grow its own progress UI first.
 *   A selection of several rows keeps the grey Share it has today. If hosts
 *   ever want several, that is a second hook (`shareFiles`), so this one's
 *   argument never changes shape under a host that typed it.
 *
 * ⚠ Not for a folder (a share sheet sends files), nor for anything in an
 * encrypted folder or a vault: the host would get the ciphertext the server
 * stores. Those rows keep the explorer's own Share, where it has one.
 */
import { publicLinksOff, type E2eLinkRow } from './e2eLinks';

/** What the explorer asks the host to share, as the host is told it. */
export interface ExplorerShareFile {
  /** The file's path as the API takes it (`<storage>://<rel>`): what
   *  `GET <manager>?action=download&path=` reads. */
  path: string;
  /** The file name the share sheet should show. */
  name: string;
  /** Size in bytes, when the listing said it. */
  size?: number;
  /** MIME type, when the listing said it: what a share intent's type wants. */
  mime?: string;
  /** The file's download address, for a host that fetches the bytes first. */
  url: string;
}

/** `config.shareFile`: return `true` when the host took the Share. */
export type ShareFileHook = (file: ExplorerShareFile) => boolean | void;

/**
 * Hand one file's Share to the host, or open the explorer's dialog.
 *
 * Returns `'host'` when the hook said `true`, else `'dialog'` after calling
 * `openDialog`. A hook that throws is reported through `onHookError` and the
 * dialog opens anyway.
 */
export function startFileShare(
  file: ExplorerShareFile,
  hook: ShareFileHook | undefined,
  openDialog: () => unknown,
  onHookError?: (err: unknown) => void,
): 'host' | 'dialog' {
  if (typeof hook === 'function') {
    try {
      // A copy: a hook that edits what it was handed cannot reach the row.
      if (hook({ ...file }) === true) return 'host';
    } catch (err) {
      onHookError?.(err);
    }
  }
  openDialog();
  return 'dialog';
}

/** What `hostTakesShare` reads of a row: its kind, and what lib/e2eLinks
 *  reads to tell a row in an encrypted folder or a vault. */
export interface ShareRow extends E2eLinkRow {
  type?: string;
}

/**
 * Does the host take this selection's Share (`config.shareFile`)? One file,
 * not in an encrypted folder or a vault (lib/e2eLinks, the rule that keeps
 * links off them too), not a row `skip` names (the explorer's storage rows
 * and vault rows). Without a hook: never, and the menu is what it always was.
 */
export function hostTakesShare<T extends ShareRow>(
  rows: readonly T[],
  hook: unknown,
  opts: { insideEncrypted: boolean; skip?: (row: T) => boolean },
): boolean {
  if (typeof hook !== 'function' || rows.length !== 1) return false;
  const row = rows[0];
  if (!row || row.type !== 'file' || opts.skip?.(row)) return false;
  return !publicLinksOff(rows, opts.insideEncrypted);
}
