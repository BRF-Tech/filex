/**
 * Whether this document is inside a frame - another application's sidebar
 * app, a dashboard tile, an `<iframe>` of any kind. A frame we cannot look out
 * of (the parent is on another origin and the browser refuses the question)
 * counts as one.
 *
 * One answer for every page that behaves differently in a frame: the store
 * install page (lib/storeLink) and the sign-in page's single sign-on, which
 * runs in a window of its own there (lib/ssoPopup).
 */
export function isFramed(win: Window = window): boolean {
  try {
    return win.self !== win.top;
  } catch {
    return true;
  }
}
