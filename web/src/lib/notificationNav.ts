// Turning a resolved destination into an actual navigation, for the web.
//
// The RULE of where a click goes lives in core's `lib/notificationTarget.ts`
// (shared with the explorer and the desktop main process). This file is the web's half of the answer only:
// how that destination is reached inside a Vue SPA.

import { ref } from 'vue';
import type { Router } from 'vue-router';
import {
  API_KEYS_PLACE,
  appBase,
  notificationRoute,
  resolveNotificationTarget,
  shareHref,
  type NotificationTarget,
} from '@brftech/filex-core';
import { useAuthStore } from '@/stores/auth';

/**
 * How many destinations were reached without leaving the page on screen: a
 * bell click (or a search hit) on the explorer that is already showing.
 * Explore.vue reveals the row and opens the app screen when this moves; a
 * destination on another page is revealed by Explore.vue's mount instead
 * (App.vue keys the page by its path, so a new path is a new page).
 *
 * ⚠⚠ Not the route's hash. Since PR #169 every folder the explorer opens is a
 * browser history entry (`location.hash = ...`) and vue-router follows it, so
 * `route.hash` changes with every folder opened and every Back/Forward. A
 * reveal driven by the hash ran again at each of them: after a `?select=`
 * link the row was selected again whenever the person came back to its
 * folder, and after `?app=...&appAction=...` the app's action was asked for
 * once more per folder opened.
 */
export const notificationArrivals = ref(0);

/**
 * Navigate to whatever a notification is about.
 *
 * ⚠ The `hashchange` dispatch is not decoration. The explorer reads the folder
 * to open out of `location.hash` and listens for `hashchange` to follow later
 * edits — but `history.pushState`, which is what every vue-router navigation
 * uses, does NOT fire that event. So a click from a bell that is already on
 * the explorer page changed the address bar and left the listing exactly where
 * it was. Firing the event ourselves after the push is what makes the second
 * click work like the first.
 */
export async function openNotificationTarget(
  router: Router,
  target: NotificationTarget | null | undefined,
): Promise<void> {
  const dest = resolveNotificationTarget(target);

  if (dest.kind === 'share') {
    // A public share page is served by the backend, not by the SPA — a real
    // navigation, not a route.
    window.location.assign(shareHref(dest.token, appBase()));
    return;
  }

  if (dest.kind === 'settings') {
    // The dialog opens over the page on screen (useSettingsDeepLink): the
    // folder the person stands in stays.
    const here = router.currentRoute.value;
    if (dest.pane === API_KEYS_PLACE && here.name !== 'explore') {
      // The keys are a screen of the explorer: from any other page, there.
      await router.push({ name: 'explore', query: { settings: dest.pane } });
      return;
    }
    await router.push({ path: here.path, query: { ...here.query, settings: dest.pane }, hash: here.hash });
    return;
  }

  const route = notificationRoute(dest);
  if (!route) return;

  // ⚠ A row with no target resolves to the notifications PAGE, and that page
  // is the admin panel's instance-wide audit list, behind its route guard.
  // Pushing a non-admin there is not "nowhere" — the guard bounces them to
  // their front door, so clicking a notification in the explorer's bell would
  // throw away the folder they were standing in. For them the bell's own list
  // is the list: marking the row read (the caller does) is the whole click.
  if (router.resolve({ name: route.name, params: route.params }).meta.requiresAdmin && !useAuthStore().isAdmin) return;

  const hashBefore = window.location.hash;
  const pageBefore = router.currentRoute.value.path;
  const failure = await router.push({ name: route.name, params: route.params, query: route.query, hash: route.hash || undefined });

  // The Trash view is reached through the hash too (`#.trash`), so it takes the
  // same nudge, for the same reason.
  if ((dest.kind === 'folder' || dest.kind === 'trash') && window.location.hash !== hashBefore) {
    window.dispatchEvent(new HashChangeEvent('hashchange'));
  }
  // Arrived, on the page that was already on screen: that page reveals it now
  // (notificationArrivals). The very address again (vue-router's `duplicated`,
  // a second click on the row while nothing moved) is no new arrival: the
  // reveal and the app's action already ran for it, as before PR #169.
  if ((dest.kind === 'folder' || dest.kind === 'trash') && !failure && router.currentRoute.value.path === pageBefore) {
    notificationArrivals.value += 1;
  }
}
