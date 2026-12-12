// A notification's reveal runs once per arrival, never because the hash moved.
//
// Since PR #169 (task #480) every folder the explorer opens in a hash mode is a
// browser history entry: the explorer sets `location.hash`, the browser fires
// popstate, and vue-router follows it, so `route.hash` changes with every
// folder opened and with every Back/Forward. Explore.vue revealed a
// notification's row (`?select=`) and opened its app screen
// (`?app=...&appAction=...`) whenever `route.hash` changed, so after one such
// link the row was selected again each time the person came back to its
// folder, and the app's action was asked for again with every folder opened
// (found reading the pull request, 2026-12-12; e2e 75 holds it in a browser).
//
// The reveal now follows lib/notificationNav `notificationArrivals`: a
// destination reached while the same page stays on screen. A destination on
// another page is revealed by Explore.vue's mount (App.vue keys the page by
// its path).
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';
import { createMemoryHistory, createRouter } from 'vue-router';

import { notificationArrivals, openNotificationTarget } from '@/lib/notificationNav';

const EXPLORE_SRC = readFileSync(path.resolve(__dirname, '../../src/views/Explore.vue'), 'utf8');

async function routerAt(start: string) {
  const Blank = { template: '<div />' };
  const router = createRouter({
    history: createMemoryHistory('/admin/'),
    routes: [
      { path: '/home', name: 'home', component: Blank },
      { path: '/explore', name: 'explore', component: Blank },
      { path: '/my-shares', name: 'my-shares', component: Blank },
    ],
  });
  await router.push(start);
  await router.isReady();
  return router;
}

const FILE = { kind: 'file', storage: 'docs', path: 'reports/q4.txt' } as const;
const OTHER = { kind: 'file', storage: 'docs', path: 'notes/a.txt' } as const;

describe('a notification destination is an arrival', () => {
  it('on the explorer page already on screen: one arrival, the route says what to reveal', async () => {
    const router = await routerAt('/explore');
    const before = notificationArrivals.value;
    await openNotificationTarget(router, FILE);
    expect(notificationArrivals.value).toBe(before + 1);
    expect(router.currentRoute.value.query.select).toBe('docs://reports/q4.txt');
    expect(router.currentRoute.value.hash).toBe('#docs/reports');

    // Another row of the bell: another arrival.
    await openNotificationTarget(router, OTHER);
    expect(notificationArrivals.value).toBe(before + 2);
    // The same row again while nothing moved goes nowhere new (vue-router's
    // `duplicated`): its reveal, and an app's action, already ran.
    await openNotificationTarget(router, OTHER);
    expect(notificationArrivals.value).toBe(before + 2);
    // Once the person has opened another folder, the row is somewhere to go
    // back to: an arrival again.
    await router.push({ name: 'explore', query: router.currentRoute.value.query, hash: '#docs/elsewhere' });
    await openNotificationTarget(router, OTHER);
    expect(notificationArrivals.value).toBe(before + 3);
  });

  it('from another page: no arrival here - the explorer page is new, and its mount reveals', async () => {
    for (const start of ['/home', '/my-shares']) {
      const router = await routerAt(start);
      const before = notificationArrivals.value;
      await openNotificationTarget(router, FILE);
      expect(router.currentRoute.value.name).toBe('explore');
      expect(notificationArrivals.value, start).toBe(before);
    }
  });

  it('the hash moving is not an arrival: the explorer’s own folder moves do not count', async () => {
    const router = await routerAt('/explore');
    await openNotificationTarget(router, FILE);
    const before = notificationArrivals.value;
    // What vue-router does when the explorer opens a folder or the person
    // presses Back: the route follows the hash, the query stays.
    await router.push({ name: 'explore', query: router.currentRoute.value.query, hash: '#docs/reports/2026' });
    await router.push({ name: 'explore', query: router.currentRoute.value.query, hash: '#docs/reports' });
    expect(notificationArrivals.value).toBe(before);
  });
});

describe('Explore.vue reveals on an arrival and on mount, not on the hash', () => {
  it('watches notificationArrivals, and no watch reads route.hash', () => {
    expect(EXPLORE_SRC).toMatch(/import \{ notificationArrivals \} from '@\/lib\/notificationNav';/);
    expect(EXPLORE_SRC).toMatch(
      /watch\(notificationArrivals, \(\) => \{[\s\S]*?if \(selectFromQuery\.value \|\| appFromQuery\.value\) void revealAndOpen\(\);\s*\}\);/,
    );
    // Every watch source in the page, none of them the hash.
    const sources = [...EXPLORE_SRC.matchAll(/watch\(\s*([^,]+?),/g)].map((m) => m[1]);
    expect(sources.length).toBeGreaterThan(0);
    for (const s of sources) expect(s, s).not.toMatch(/route\.hash/);
    // The mount still reveals a link the page was opened with.
    expect(EXPLORE_SRC).toMatch(/onMounted\(async \(\) => \{[\s\S]*?if \(selectFromQuery\.value \|\| appFromQuery\.value\) void revealAndOpen\(\);\s*\}\);/);
  });
});
