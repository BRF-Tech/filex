// The panel pages a notification can lead to. Three lists have to say the same
// thing: the server's (backend/internal/notify/place.go), the resolver's
// (ADMIN_PAGES) and the router's.
import { describe, expect, it, vi } from 'vitest';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { createMemoryHistory, createRouter } from 'vue-router';

import router from '@/router';
import { openNotificationTarget } from '@/lib/notificationNav';
import {
  ADMIN_PAGES,
  notificationHref,
  notificationRoute,
  resolveNotificationTarget,
  rowOpens,
  type AdminPage,
  type NotificationTarget,
} from '@brftech/filex-core/src/lib/notificationTarget';

const admin = vi.hoisted(() => ({ is: true }));
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ get isAdmin() { return admin.is; } }) }));

const here = path.dirname(fileURLToPath(import.meta.url));
const PLACE_GO = fs.readFileSync(path.resolve(here, '../../../backend/internal/notify/place.go'), 'utf8');

const go = [...PLACE_GO.matchAll(/^\tpage[A-Z]\w*\s*= "([a-z-]+)"/gm)].map((m) => m[1]).sort();
const pages = Object.keys(ADMIN_PAGES) as AdminPage[];

const target = (id: string, record?: string): NotificationTarget => ({ kind: 'admin', id, record });

describe('the panel pages a notification can lead to', () => {
  it('are the ones the server names', () => {
    expect(go.length).toBeGreaterThan(15);
    expect([...pages].sort()).toEqual(go);
  });

  it.each(pages)('%s: the route and the address are one place', (page) => {
    for (const record of [undefined, 'a1']) {
      const dest = resolveNotificationTarget(target(page, record));
      expect(dest).toEqual({ kind: 'admin', page, ...(record ? { record } : {}) });
      const route = notificationRoute(dest)!;
      const href = router.resolve({ name: route.name, params: route.params, query: route.query }).fullPath;
      expect(notificationHref(dest, '/')).toBe(href);
      expect(router.resolve(href).matched.some((m) => m.meta.requiresAdmin)).toBe(true);
    }
  });

  it('keeps the base the panel is served under', () => {
    const dest = resolveNotificationTarget(target('app', 'sign'));
    expect(notificationHref(dest, '/filex/admin/', '/filex')).toBe('/filex/admin/plugins/apps/sign');
    expect(notificationHref(resolveNotificationTarget(target('plugin-requests', '12')), '/admin/')).toBe(
      '/admin/plugins?request=12',
    );
  });

  it('opens nothing for a page it does not know, and never an address from the row', () => {
    for (const id of ['', 'settings/../users', 'https://evil.example', 'constructor', '__proto__', 'a-page-of-tomorrow']) {
      expect(resolveNotificationTarget(target(id)), id).toEqual({ kind: 'none' });
      expect(rowOpens({ target: target(id) })).toBe(false);
    }
    for (const record of ['../users', 'a/b', 'a?x=1', '//evil.example', '.', '']) {
      expect(resolveNotificationTarget(target('app', record)), record).toEqual({ kind: 'admin', page: 'app' });
    }
  });
});

describe('a click arrives', () => {
  // The panel's own names and paths, with nothing drawn behind them.
  const Blank = { template: '<div />' };
  const panel = async () => {
    const r = createRouter({
      history: createMemoryHistory('/admin/'),
      routes: router.getRoutes().filter((x) => x.name).map((x) => ({ path: x.path, name: x.name!, component: Blank, meta: { requiresAdmin: true } })),
    });
    await r.push('/users');
    return r;
  };

  // A page whose address carries the record (plugins/apps/:name) is only
  // resolved with it: asked for by name alone, vue-router throws and the click
  // does nothing.
  it.each(pages)('%s, with a record and without', async (page) => {
    for (const record of [undefined, 'a1']) {
      const r = await panel();
      await openNotificationTarget(r, target(page, record));
      const route = notificationRoute(resolveNotificationTarget(target(page, record)))!;
      expect(r.currentRoute.value.name).toBe(route.name);
      expect(r.currentRoute.value.fullPath).toBe(r.resolve({ name: route.name, params: route.params, query: route.query }).fullPath);
    }
  });

  it('not for somebody who is no administrator', async () => {
    admin.is = false;
    try {
      const r = await panel();
      await openNotificationTarget(r, target('app', 'sign'));
      expect(r.currentRoute.value.path).toBe('/users');
    } finally {
      admin.is = true;
    }
  });
});
