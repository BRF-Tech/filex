// The app's service worker: where it lives, and registering it.
//
// It keeps the app's files so the app opens with no connection, and shows
// notifications (public/notify-sw.js). It never decides which VERSION is on
// screen: a page is asked of the network first (public/nav-sw.js), so one
// ordinary reload after an update is enough whether a new worker is waiting or
// not. That an update happened is said by the server's answers (core
// lib/serverBuild), not by the worker, which /drive/ and a browser without
// service workers do not have.
//
// ⚠⚠ Why this is not `useRegisterSW` from `virtual:pwa-register/vue`. That
// module has the worker's address BAKED IN at build time (`/admin/sw.js`), and
// the build does not know its address: filex can be served under a sub-path
// (FILEX_BASE_PATH, https://example.com/filex/) and the same bundle runs at the
// root and under any base (web/vite.config.ts). Under a base that registration
// asked the host's root for /admin/sw.js, somebody else's server. The address
// is taken at RUNTIME here, from the base the server published to the document.
import { withAppBase } from '@brftech/filex-core';

/**
 * The worker's script and the scope it controls — `/admin/sw.js` and
 * `/admin/` at the root, the same under the base path otherwise.
 *
 * ⚠ The scope stays the panel's (`/admin/`), never the whole base: the worker
 * owns the offline shell for the app and must not claim `/drive/` or the
 * public link pages (vite.config.ts, the `scope` note).
 */
export function swLocation(): { url: string; scope: string } {
  return { url: withAppBase('/admin/sw.js'), scope: withAppBase('/admin/') };
}

/** Register the app's worker. A browser with none, or one that refuses it (a
 *  private window, a certificate it does not trust), runs the app without. */
export async function registerAppServiceWorker(): Promise<void> {
  const container = typeof navigator === 'undefined' ? undefined : navigator.serviceWorker;
  if (!container || typeof container.register !== 'function') return;
  const { url, scope } = swLocation();
  try {
    await container.register(url, { scope });
  } catch (e) {
    console.debug('[pwa] no service worker:', e);
  }
}
