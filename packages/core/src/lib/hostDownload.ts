/**
 * hostDownload — a host that saves a file itself (task #491).
 *
 * The explorer's Download of one file is a navigation to the file's own body
 * (`window.open(api.downloadUrl(path))`): the browser streams it to disk with
 * range requests and its own resume, and the session cookie signs the
 * request. A host that signs in with a key in a header has no cookie, and a
 * new window does not carry the header:
 *
 *   - the filex phone app's WebView hands the link to the system browser,
 *     which downloads it only if that browser happens to hold a session;
 *   - a page that embeds the explorer with a bearer token gets a 401.
 *
 * `config.downloadFile` lets such a host take the download (a native download
 * with the key, a fetch into its own save dialog). It is asked first and
 * answers synchronously: `true` means "mine", anything else lets the explorer
 * open the link as before. Synchronously because the fallback is a
 * `window.open`, which the browser allows only inside the click that asked
 * for it; a promise awaited first would spend that click.
 *
 * ⚠ The desktop app does not need it: its window-open handler turns the same
 * link into an Electron download and its request hook adds the account's key
 * (desktop/src/main.ts), so a bearer host there downloads with no hook.
 */

/** What the explorer is about to download, as the host is told it. */
export interface ExplorerDownload {
  /** The file's path as the API takes it (`<storage>://<rel>`): what
   *  `GET <manager>?action=download&path=` reads. */
  path: string;
  /** The file name a save dialog should suggest. */
  name: string;
  /** Size in bytes, when the listing said it. */
  size?: number;
  /** MIME type, when the listing said it. */
  mime?: string;
  /** The link the explorer would open: the manager's download address. */
  url: string;
  /** "Download encrypted copy": the bytes as the server stores them, not a
   *  decrypted file. A host that decrypts nothing treats it like any other. */
  encrypted?: boolean;
}

/** `config.downloadFile`: return `true` when the host took the download. */
export type DownloadFileHook = (file: ExplorerDownload) => boolean | void;

/**
 * Hand one file's download to the host, or open its link.
 *
 * Returns `'host'` when the hook said `true`, else `'link'` after calling
 * `openLink`: a new window for the listing's Download, nothing for the
 * viewer's, whose click follows its own `<a href>`. A hook that throws is
 * reported through `onHookError` and the link goes ahead anyway: a broken
 * hook must not turn a click into nothing.
 */
export function startFileDownload(
  file: ExplorerDownload,
  hook: DownloadFileHook | undefined,
  openLink: (url: string) => unknown,
  onHookError?: (err: unknown) => void,
): 'host' | 'link' {
  if (typeof hook === 'function') {
    try {
      if (hook({ ...file }) === true) return 'host';
    } catch (err) {
      onHookError?.(err);
    }
  }
  openLink(file.url);
  return 'link';
}
