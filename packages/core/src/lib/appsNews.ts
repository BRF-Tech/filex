/**
 * What the installed apps offer may have changed: one was installed, updated,
 * switched on or off or removed, an administrator changed its actions or which
 * app opens a kind of file (realtime `apps.changed`, backend realtime/apps.go),
 * what this person may do changed, or the live socket came back after a drop
 * and could have missed either. Whoever keeps a list of apps asks for it again:
 * the menu rows (composables/usePluginActions), the capabilities that name the
 * New menu's kinds, the settings' "Open with" choices, the panel's own list.
 *
 * ⚠ An interface that is OPEN is not touched by this. It keeps the version it
 * was opened with and offers to reload (lib/appUpdates, AppFrame).
 *
 * A page coming back on screen asks only when it has no live socket: with one
 * it was told.
 */
import { createLiveNews, hasLiveSocket } from './liveNews';

const news = createLiveNews(() => !hasLiveSocket());

/** Tell everybody on this page who lists apps; `all` when everybody connected was told. */
export const announceAppsNews = news.announce;

/** Hear it. The returned function stops hearing it. */
export const onAppsNews = news.on;

/** An answer asked for in an earlier era is old. */
export const appsEra = news.era;
