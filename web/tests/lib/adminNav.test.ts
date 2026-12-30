// The admin panel's menu, as data (lib/adminNav, GitHub #82, 0.51.0).
//
// The owner's grouping (2026-12-30, GitHub #215, renewing the four panels of
// 2026-10-15): "Open files" and the dashboard as plain links, then eight
// groups. What is pinned here:
//   1. every admin page the router has (bar sub-pages and redirects) is in
//      the menu EXACTLY once - a page added to the router without a place in
//      the menu fails here instead of being unreachable from the panel;
//   2. no page moved: the addresses are the ones 0.50 had;
//   3. the grouping is the owner's, section by section;
//   4. who sees what is the router guard's own rule, per page: an
//      administrator everything, a delegated administrator (admin.* without
//      the role) the pages naming a permission they hold, plus Files;
//      Tenants / My tenant on a multi-tenant install only; the pages about
//      the instance never to a tenant's administrator; the apps' rows;
//   5. what is marked as the page being looked at.
import { describe, expect, it, vi } from 'vitest';
import type { RouteRecordRaw } from 'vue-router';

import { pruneMegaMenu, type MegaMenuEntry } from '@brftech/filex-core/src/lib/megaMenu';
import {
  ADMIN_APP_ROUTE,
  ADMIN_NAV,
  adminNavPages,
  adminNavSectionOf,
  buildAdminNav,
  pageOpenTo,
  type AdminNavContext,
} from '@/lib/adminNav';
import TrashFull from '@/components/icons/TrashFull.vue';
import en from '@/locales/en.json';

async function realRouter() {
  // ⚠ The mount base is read once, at module load (router/index.ts): import it fresh.
  window.history.replaceState({}, '', '/admin/');
  vi.resetModules();
  return (await import('@/router')).default;
}

/** The admin panel's own pages: the children of the AdminLayout record. */
async function adminChildren(): Promise<RouteRecordRaw[]> {
  const router = await realRouter();
  const layout = router.options.routes.find((r) => r.meta?.requiresAdmin === true && Array.isArray(r.children));
  expect(layout, 'the AdminLayout record').toBeTruthy();
  return layout!.children!;
}

describe('every admin page has one place in the menu', () => {
  it('each page of the panel (not a sub-page, not a redirect) is in the menu exactly once', async () => {
    const pages = (await adminChildren())
      .filter((r) => typeof r.name === 'string' && !r.redirect && !r.meta?.parent && r.name !== ADMIN_APP_ROUTE)
      .map((r) => String(r.name));
    // The drive is not a panel page but it is the panel's way back to the files.
    const want = [...pages, 'explore'].sort();
    const have = adminNavPages().map((p) => p.route);
    const twice = have.filter((r, i) => have.indexOf(r) !== i);
    expect(twice, 'a page listed twice').toEqual([]);
    expect([...have].sort()).toEqual(want);
  }, 20_000);

  it('the apps’ screens have their section, and every menu route is a real route', async () => {
    const router = await realRouter();
    for (const p of adminNavPages()) expect(router.hasRoute(p.route), p.route).toBe(true);
    expect(router.hasRoute(ADMIN_APP_ROUTE)).toBe(true);
    expect(adminNavSectionOf(ADMIN_APP_ROUTE)?.section.id).toBe('apps');
  }, 20_000);

  it('no address moved: every page is where 0.50 had it', async () => {
    const router = await realRouter();
    const paths = Object.fromEntries(adminNavPages().map((p) => [p.route, router.resolve({ name: p.route }).path]));
    expect(paths).toEqual({
      dashboard: '/dashboard',
      explore: '/explore',
      'admin-files': '/files',
      shares: '/shares',
      trash: '/trash',
      tagged: '/tagged',
      duplicates: '/duplicates',
      rules: '/rules',
      search: '/search',
      storages: '/storages',
      'storage-space': '/storage-space',
      connections: '/connections',
      sync: '/sync',
      replica: '/replica',
      usage: '/usage',
      users: '/users',
      groups: '/groups',
      roles: '/roles',
      grants: '/grants',
      tenants: '/tenants',
      'tenant-self': '/my-tenant',
      'auth-providers': '/auth-providers',
      'login-security': '/login-security',
      'bot-protection': '/bot-protection',
      encryption: '/encryption',
      protection: '/protection',
      'api-mcp': '/api-mcp',
      'ai-assistant': '/ai-assistant',
      'ai-search': '/ai-search',
      plugins: '/plugins',
      external: '/external',
      webhooks: '/webhooks',
      notifications: '/notifications',
      settings: '/settings',
      tenancy: '/tenancy',
      branding: '/branding',
      templates: '/templates',
      appearance: '/appearance',
      archives: '/archives',
      queue: '/queue',
      tools: '/tools',
      audit: '/audit',
      'file-activity': '/file-activity',
      rewind: '/rewind',
      doctor: '/doctor',
      updates: '/updates',
      about: '/about',
    });
  }, 20_000);
});

describe('the owner’s grouping', () => {
  // Approved on a clickable draft: a group says what it is ABOUT, so nothing
  // about sign-in is outside Security and no group is called Settings.
  it('eight groups, and the pages in each', () => {
    const shape = ADMIN_NAV.map((e) => [e.id, e.sections.map((s) => [s.id, s.pages.map((p) => p.route)])]);
    expect(shape).toEqual([
      ['files', [['files', ['shares', 'trash', 'admin-files', 'rewind', 'tagged', 'duplicates', 'rules']]]],
      ['storage', [['storage', ['storages', 'storage-space', 'sync', 'replica', 'search', 'usage']]]],
      ['people', [['people', ['users', 'groups', 'roles', 'grants', 'tenants']]]],
      ['security', [['security', ['auth-providers', 'login-security', 'bot-protection', 'encryption', 'protection']]]],
      [
        'connections',
        [
          ['connections', ['plugins', 'external', 'ai-assistant', 'ai-search', 'api-mcp', 'webhooks', 'connections']],
          ['apps', []],
        ],
      ],
      ['look', [['look', ['branding', 'appearance', 'templates', 'notifications']]]],
      ['system', [['system', ['settings', 'archives', 'tenancy', 'tenant-self', 'updates', 'about']]]],
      ['activity', [['activity', ['audit', 'file-activity', 'queue', 'doctor', 'tools']]]],
    ]);
  });

  it('the groups read in the order approved, each with a mark of its own', () => {
    const group = (en as unknown as { nav: { group: Record<string, string> } }).nav.group;
    expect(ADMIN_NAV.map((e) => group[e.label.split('.').pop()!])).toEqual([
      'Files',
      'Storage',
      'People',
      'Security',
      'Apps and connections',
      'Look and messages',
      'System',
      'Activity and health',
    ]);
    expect(new Set(ADMIN_NAV.map((e) => e.icon)).size).toBe(ADMIN_NAV.length);
    // A group's own section is named like the group: the menu draws no second heading.
    for (const e of ADMIN_NAV) expect(e.sections[0].label, e.id).toBe(e.label);
    expect(adminNavPages().find((p) => p.route === 'settings')!.label).toBe('nav.general');
  });

  // A renamed page is found by the name a guide or a habit still uses
  // (lib/adminSearch formerNames).
  it('an old name belongs to a page of the menu and is not its present name', () => {
    const nav = (en as unknown as { nav: Record<string, string> & { was: Record<string, string> } }).nav;
    const labels = new Set(adminNavPages().map((p) => p.label));
    expect(Object.keys(nav.was).length).toBeGreaterThan(10);
    for (const [key, old] of Object.entries(nav.was)) {
      expect(labels.has(`nav.${key}`), key).toBe(true);
      expect(nav[key], key).not.toBe(old);
    }
  });

  it('every label, heading and short line is in the catalogue', () => {
    const flat = (o: Record<string, unknown>, pre = ''): string[] =>
      Object.entries(o).flatMap(([k, v]) => (v && typeof v === 'object' ? flat(v as Record<string, unknown>, `${pre}${k}.`) : [`${pre}${k}`]));
    const keys = new Set(flat(en as Record<string, unknown>));
    const used = [
      ...adminNavPages().flatMap((p) => [p.label, p.hint]),
      ...ADMIN_NAV.flatMap((e) => [e.label, ...e.sections.map((s) => s.label)]),
    ];
    expect(used.filter((k) => !keys.has(k))).toEqual([]);
  });

  it('a sub-page is placed by its parent; the dashboard and the public pages by nothing', () => {
    expect(adminNavSectionOf('users')?.section.id).toBe('people');
    expect(adminNavSectionOf('protection')?.section.id).toBe('security');
    expect(adminNavSectionOf('protection')?.entry.id).toBe('security');
    expect(adminNavSectionOf('audit')?.section.id).toBe('activity');
    expect(adminNavSectionOf('tenant-self')?.section.id).toBe('system');
    expect(adminNavSectionOf('api-mcp')?.section.id).toBe('connections');
    expect(adminNavSectionOf('dashboard')).toBeNull();
    expect(adminNavSectionOf('login')).toBeNull();
  });
});

/* ── who sees what ─────────────────────────────────────────────────────── */

const META: Record<string, { requiresAdmin?: boolean; adminPerm?: string }> = {
  dashboard: { requiresAdmin: true, adminPerm: 'admin.monitor' },
  explore: {},
  sync: { requiresAdmin: true, adminPerm: 'admin.monitor' },
  usage: { requiresAdmin: true, adminPerm: 'admin.monitor' },
  queue: { requiresAdmin: true, adminPerm: 'admin.monitor' },
  users: { requiresAdmin: true, adminPerm: 'admin.users' },
  groups: { requiresAdmin: true, adminPerm: 'admin.users' },
  grants: { requiresAdmin: true, adminPerm: 'admin.grants' },
  shares: { requiresAdmin: true, adminPerm: 'admin.shares' },
  audit: { requiresAdmin: true, adminPerm: 'admin.audit' },
  'file-activity': { requiresAdmin: true, adminPerm: 'admin.audit' },
};
const metaOf = (route: string) => META[route] ?? { requiresAdmin: true };

function ctx(over: Partial<AdminNavContext> & { isAdmin?: boolean; perms?: string[] } = {}): AdminNavContext {
  const isAdmin = over.isAdmin ?? true;
  const perms = new Set(over.perms ?? []);
  return {
    t: (k) => k,
    open: (to) => pageOpenTo(metaOf(to.name), { isAdmin, can: (p) => perms.has(p) }),
    href: (to) => `/admin/${to.name}${to.params ? `/${Object.values(to.params).join('/')}` : ''}`,
    current: { name: 'dashboard', params: {} },
    tenants: false,
    tenantSelf: false,
    apps: [],
    ...over,
  };
}

/** What is drawn: entry → its item ids (the core prune applied). */
function drawn(entries: MegaMenuEntry[]): Record<string, string[]> {
  return Object.fromEntries(
    pruneMegaMenu(entries).map((e) => [e.id, e.sections ? e.sections.flatMap((s) => s.items.map((i) => i.id)) : ['(link)']]),
  );
}

/** The pages about the instance (`only: 'platform'`, task #258). */
const PLATFORM_PAGES = [
  'search', 'replica', 'usage', 'queue', 'doctor', 'updates', 'settings', 'appearance', 'tenancy',
  'auth-providers', 'login-security', 'protection', 'archives', 'plugins', 'external', 'webhooks',
  // The AI assistant (task #269): the instance's provider and key.
  'ai-assistant',
  // The AI search: the instance's provider, key and index.
  'ai-search',
  // Bot protection (#294): the instance's captcha provider and keys.
  'bot-protection',
];

describe('who sees what - the router guard’s rule, per page', () => {
  it('an administrator of a single-tenant install: the dashboard and every page but the two tenant pages', () => {
    const d = drawn(buildAdminNav(ctx({ platform: true })));
    expect(Object.keys(d)).toEqual(['explore', 'dashboard', 'files', 'storage', 'people', 'security', 'connections', 'look', 'system', 'activity']);
    const all = Object.values(d).flat();
    expect(all).toContain('encryption');
    expect(all).toContain('tenancy');
    expect(all).not.toContain('tenants');
    expect(all).not.toContain('tenant-self');
    expect(all).toHaveLength(2 + 45 - 2); // the drive's and the dashboard's links + 45 pages (Rules since GitHub #101, Rewind since GitHub #213, Storage space since #664, the AI assistant's since #269, the AI search's since #222, Bot protection since #294, Templates since #314, File activity since #519) - the two tenant pages
  });

  it('Multi-tenant mode to whoever may configure the instance (#167), under System', () => {
    const d = drawn(buildAdminNav(ctx({ platform: true })));
    expect(d.system).toContain('tenancy');
    expect(adminNavSectionOf('tenancy')?.section.id).toBe('system');
    // A delegated administrator is not offered it: the route names no admin.* permission.
    const theirs = Object.values(drawn(buildAdminNav(ctx({ isAdmin: false, perms: ['admin.users'], platform: true })))).flat();
    expect(theirs).not.toContain('tenancy');
  });

  it('a delegated administrator holding admin.users: Files, Users and Groups - nothing else', () => {
    const d = drawn(buildAdminNav(ctx({ isAdmin: false, perms: ['admin.users'] })));
    expect(d).toEqual({ explore: ['(link)'], people: ['users', 'groups'] });
  });

  it('a delegated administrator holding admin.monitor: the dashboard, Sync, Usage and the Queue', () => {
    const d = drawn(buildAdminNav(ctx({ isAdmin: false, perms: ['admin.monitor'], platform: true })));
    expect(d).toEqual({ explore: ['(link)'], dashboard: ['(link)'], storage: ['sync', 'usage'], activity: ['queue'] });
  });

  it('a delegated administrator holding admin.audit: the Audit log and File activity alone under Activity and health', () => {
    const d = drawn(buildAdminNav(ctx({ isAdmin: false, perms: ['admin.audit'], platform: true })));
    expect(d).toEqual({ explore: ['(link)'], activity: ['audit', 'file-activity'] });
  });

  it('Tenants to the platform operator, My tenant to a tenant’s administrator, never both', () => {
    const op = Object.values(drawn(buildAdminNav(ctx({ tenants: true, platform: true })))).flat();
    expect(op).toContain('tenants');
    expect(op).not.toContain('tenant-self');
    const own = Object.values(drawn(buildAdminNav(ctx({ tenantSelf: true, platform: false })))).flat();
    expect(own).toContain('tenant-self');
    expect(own).not.toContain('tenants');
  });

  // Task #258: a tenant's administrator is not offered a page about the
  // instance - each one's API answers them 403 on read and on write
  // (backend handlers/admin_menu_platform_pages_test.go holds the server to
  // the same list). The summary defaults on Notifications are their
  // tenant's, so that page stays.
  it('the pages a tenant’s administrator is not offered', () => {
    expect(adminNavPages().filter((p) => p.only === 'platform').map((p) => p.route).sort()).toEqual([...PLATFORM_PAGES].sort());
    const d = drawn(buildAdminNav(ctx({ tenantSelf: true, platform: false })));
    const theirs = Object.values(d).flat();
    for (const page of PLATFORM_PAGES) expect(theirs, page).not.toContain(page);
    expect(d).toEqual({
      explore: ['(link)'],
      dashboard: ['(link)'],
      files: ['shares', 'trash', 'admin-files', 'rewind', 'tagged', 'duplicates', 'rules'],
      storage: ['storages', 'storage-space', 'sync'],
      people: ['users', 'groups', 'roles', 'grants'],
      security: ['encryption'],
      connections: ['api-mcp', 'connections'],
      look: ['branding', 'templates', 'notifications'],
      system: ['tenant-self', 'about'],
      activity: ['audit', 'file-activity', 'tools'],
    });
  });

  it('the platform’s own administrator of a multi-tenant install is offered them all', () => {
    const theirs = Object.values(drawn(buildAdminNav(ctx({ tenants: true, platform: true })))).flat();
    for (const page of PLATFORM_PAGES) expect(theirs, page).toContain(page);
  });

  it('an installed app’s screen is a row of the Apps section, by its icon NAME, for an administrator', () => {
    const app = { key: 'sign/envelopes', plugin: 'sign', view: 'envelopes', label: 'Signatures', icon: 'sign' };
    const group = buildAdminNav(ctx({ apps: [app] })).find((e) => e.id === 'connections')!;
    const apps = group.sections!.find((s) => s.id === 'apps')!;
    expect(apps.items).toEqual([
      { id: 'app-sign/envelopes', label: 'Signatures', href: '/admin/admin-app/sign/envelopes', active: false, iconName: 'sign' },
    ]);
    // A delegated administrator is not offered it: the route names no admin.* permission.
    const theirs = buildAdminNav(ctx({ isAdmin: false, perms: ['admin.users'], apps: [app] })).find((e) => e.id === 'connections')!;
    expect(theirs.sections!.find((s) => s.id === 'apps')!.items).toEqual([]);
  });
});

describe('the page being looked at', () => {
  const items = (entries: MegaMenuEntry[]) => entries.flatMap((e) => (e.sections ?? []).flatMap((s) => s.items));

  it('marks the page itself, and the parent of a sub-page', () => {
    const on = items(buildAdminNav(ctx({ current: { name: 'users.edit', params: { id: '4' }, parent: 'users' } })));
    expect(on.filter((i) => i.active).map((i) => i.id)).toEqual(['users']);
  });

  it('marks only the app being looked at, though every app row shares one route', () => {
    const apps = [
      { key: 'sign/envelopes', plugin: 'sign', view: 'envelopes', label: 'Signatures', icon: 'sign' },
      { key: 'convert/queue', plugin: 'convert', view: 'queue', label: 'Conversions', icon: 'convert' },
    ];
    const on = items(buildAdminNav(ctx({ apps, current: { name: ADMIN_APP_ROUTE, params: { plugin: 'convert', view: 'queue' } } })));
    expect(on.filter((i) => i.active).map((i) => i.id)).toEqual(['app-convert/queue']);
  });

  it('the dashboard link is marked on the dashboard', () => {
    const dash = buildAdminNav(ctx()).find((e) => e.id === 'dashboard');
    expect(dash).toMatchObject({ id: 'dashboard', href: '/admin/dashboard', active: true });
  });

  it('the trash row wears the full bin when the trash holds something', () => {
    const trash = items(buildAdminNav(ctx({ trashFull: true }))).find((i) => i.id === 'trash')!;
    expect(trash.icon).toBe(TrashFull);
    const empty = items(buildAdminNav(ctx())).find((i) => i.id === 'trash')!;
    expect(empty.icon).not.toBe(TrashFull);
  });
});
