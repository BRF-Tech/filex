/**
 * The admin panel's navigation, in ONE place: which pages exist, how they are
 * grouped, and who sees which (GitHub #82, #215).
 *
 * The menu is a panel down the side of the page (GitHub #215, 0.76.1; a bar
 * with four wide panels from 0.51 to 0.76.0). "Open files" and the search
 * stand above it, the dashboard is a plain link, and the rest are eight
 * groups of at most a dozen pages, one open at a time:
 *
 *   Files · Storage · People · Security · Apps and connections ·
 *   Look and messages · System · Activity and health
 *
 * A group answers "what is it about", in the words of somebody who has not
 * read the documentation: no page about sign-in outside Security, nothing
 * called Tools or Integrations. A page renamed for that keeps its old name
 * under `nav.was.*`, and the panel's search finds it by either
 * (lib/adminSearch).
 *
 * The drawing is core's `SideMenu` (the same component beside the page and in
 * a phone's drawer); this module only says WHAT it draws.
 * `components/AdminNav.vue` binds it to the router and the stores, and
 * `components/Breadcrumbs.vue` reads `adminNavSectionOf` for the trail's
 * section step, so the menu and the trail cannot disagree about where a page
 * lives.
 *
 * ⚠ Every admin page that is not a sub-page (`meta.parent`) or a redirect is
 * here exactly once - web/tests/lib/adminNav.test.ts reads the router to hold
 * that, so a page added to the router without a place in the menu fails a
 * test instead of being unreachable from the panel.
 *
 * ⚠ Addresses are not this module's: it names ROUTES, and the menu links to
 * whatever address the router gives them. Grouping pages never moved one.
 */
import type { Component } from 'vue';
import type { RouteMeta } from 'vue-router';
import {
  Activity,
  Archive,
  ArrowUpCircle,
  Stethoscope,
  BarChart3,
  Bell,
  Blocks,
  Bot,
  Brush,
  Building2,
  Cable,
  Copy,
  Database,
  FileClock,
  Fingerprint,
  Folder,
  FolderOpen,
  GitBranch,
  History,
  RotateCcw,
  Info,
  ChartPie,
  KeyRound,
  LayoutDashboard,
  ListChecks,
  Lock,
  Network,
  Palette,
  PlugZap,
  RefreshCcw,
  ScrollText,
  Search,
  Settings,
  Share2,
  Shield,
  ShieldAlert,
  ShieldCheck,
  Sparkles,
  TextSearch,
  Tag,
  Trash2,
  UserCog,
  Users,
  UsersRound,
  Webhook,
  Workflow,
  Wrench,
  FileCode2,
} from 'lucide-vue-next';
import type { MegaMenuEntry, MegaMenuItem, MegaMenuSection } from '@brftech/filex-core';

import TrashFull from '@/components/icons/TrashFull.vue';

/** One page of the menu. */
export interface AdminNavPage {
  /** The route's name: also the item's id and test hook (`nav-<route>`). */
  route: string;
  /** The label's i18n key - the page's own `nav.*` key, as the trail uses. */
  label: string;
  /** The short line's i18n key. */
  hint: string;
  icon: Component;
  /**
   * Shown only on a multi-tenant install, and only to one of its two kinds
   * of administrator: `tenants` to the platform operator, `tenantSelf` to a
   * tenant's own administrator (docs/TENANT-ADMIN.md).
   *
   * `platform`: a page about the INSTANCE, whose API refuses everybody inside
   * a tenant (`requireSupertenant`, `allowSettingWrite`: 403 on read and on
   * write). Offered on every single-tenant install and, on a multi-tenant
   * one, to the readers who stand in the platform's own scope - never to a
   * tenant's administrator, who could neither read it nor change anything on
   * it (task #258, checked page by page against the handlers; the list is in
   * docs/ADMIN-PANEL.md → Who sees which page). The page's own rule still
   * applies on top (`pageOpenTo`): Multi-tenant mode is an administrator's,
   * Usage & cost an admin.monitor holder's too.
   */
  only?: 'tenants' | 'tenantSelf' | 'platform';
}

export interface AdminNavSection {
  id: string;
  /** The heading's i18n key. */
  label: string;
  pages: AdminNavPage[];
  /** The installed apps' screens go here (one row per `home` view). */
  apps?: true;
}

export interface AdminNavEntry {
  id: string;
  label: string;
  icon: Component;
  sections: AdminNavSection[];
}

/** The drive: "Open files", the button above the menu. */
export const ADMIN_NAV_FILES: AdminNavPage = {
  route: 'explore',
  label: 'nav.files',
  hint: 'nav.hint.files',
  icon: FolderOpen,
};

/** The dashboard: a plain link before the groups, one click away. */
export const ADMIN_NAV_HOME: AdminNavPage = {
  route: 'dashboard',
  label: 'nav.dashboard',
  hint: 'nav.hint.dashboard',
  icon: LayoutDashboard,
};

export const ADMIN_NAV: AdminNavEntry[] = [
  {
    id: 'files',
    label: 'nav.group.files',
    icon: Folder,
    sections: [
      {
        id: 'files',
        label: 'nav.group.files',
        pages: [
          { route: 'shares', label: 'nav.shares', hint: 'nav.hint.shares', icon: Share2 },
          { route: 'trash', label: 'nav.trash', hint: 'nav.hint.trash', icon: Trash2 },
          { route: 'admin-files', label: 'nav.adminFiles', hint: 'nav.hint.adminFiles', icon: History },
          { route: 'rewind', label: 'nav.rewind', hint: 'nav.hint.rewind', icon: RotateCcw },
          { route: 'tagged', label: 'nav.tagged', hint: 'nav.hint.tagged', icon: Tag },
          { route: 'duplicates', label: 'nav.duplicates', hint: 'nav.hint.duplicates', icon: Copy },
          { route: 'rules', label: 'nav.rules', hint: 'nav.hint.rules', icon: Workflow },
        ],
      },
    ],
  },
  {
    id: 'storage',
    label: 'nav.group.storage',
    icon: Database,
    sections: [
      {
        id: 'storage',
        label: 'nav.group.storage',
        pages: [
          { route: 'storages', label: 'nav.storages', hint: 'nav.hint.storages', icon: Database },
          { route: 'storage-space', label: 'nav.storageSpace', hint: 'nav.hint.storageSpace', icon: ChartPie },
          { route: 'sync', label: 'nav.sync', hint: 'nav.hint.sync', icon: RefreshCcw },
          { route: 'replica', label: 'nav.replica', hint: 'nav.hint.replica', icon: GitBranch, only: 'platform' },
          { route: 'search', label: 'nav.search', hint: 'nav.hint.search', icon: Search, only: 'platform' },
          { route: 'usage', label: 'nav.usage', hint: 'nav.hint.usage', icon: BarChart3, only: 'platform' },
        ],
      },
    ],
  },
  {
    id: 'people',
    label: 'nav.group.people',
    icon: Users,
    sections: [
      {
        id: 'people',
        label: 'nav.group.people',
        pages: [
          { route: 'users', label: 'nav.users', hint: 'nav.hint.users', icon: Users },
          { route: 'groups', label: 'nav.groups', hint: 'nav.hint.groups', icon: UsersRound },
          { route: 'roles', label: 'nav.roles', hint: 'nav.hint.roles', icon: UserCog },
          { route: 'grants', label: 'nav.grants', hint: 'nav.hint.grants', icon: ShieldCheck },
          { route: 'tenants', label: 'nav.tenants', hint: 'nav.hint.tenants', icon: Building2, only: 'tenants' },
        ],
      },
    ],
  },
  {
    id: 'security',
    label: 'nav.group.security',
    icon: Shield,
    sections: [
      {
        id: 'security',
        label: 'nav.group.security',
        pages: [
          { route: 'auth-providers', label: 'nav.authProviders', hint: 'nav.hint.authProviders', icon: Fingerprint, only: 'platform' },
          { route: 'login-security', label: 'nav.loginSecurity', hint: 'nav.hint.loginSecurity', icon: ShieldAlert, only: 'platform' },
          { route: 'bot-protection', label: 'nav.botProtection', hint: 'nav.hint.botProtection', icon: Bot, only: 'platform' },
          { route: 'encryption', label: 'nav.encryption', hint: 'nav.hint.encryption', icon: Lock },
          { route: 'protection', label: 'nav.protection', hint: 'nav.hint.protection', icon: Shield, only: 'platform' },
        ],
      },
    ],
  },
  {
    id: 'connections',
    label: 'nav.group.connections',
    icon: Blocks,
    sections: [
      {
        id: 'connections',
        label: 'nav.group.connections',
        pages: [
          { route: 'plugins', label: 'nav.plugins', hint: 'nav.hint.plugins', icon: Blocks, only: 'platform' },
          { route: 'external', label: 'nav.external', hint: 'nav.hint.external', icon: PlugZap, only: 'platform' },
          { route: 'ai-assistant', label: 'nav.aiAssistant', hint: 'nav.hint.aiAssistant', icon: Sparkles, only: 'platform' },
          { route: 'ai-search', label: 'nav.aiSearch', hint: 'nav.hint.aiSearch', icon: TextSearch, only: 'platform' },
          { route: 'api-mcp', label: 'nav.apiMcp', hint: 'nav.hint.apiMcp', icon: KeyRound },
          { route: 'webhooks', label: 'nav.webhooks', hint: 'nav.hint.webhooks', icon: Webhook, only: 'platform' },
          { route: 'connections', label: 'nav.connections', hint: 'nav.hint.connections', icon: Cable },
        ],
      },
      // The installed apps that have a screen of their own, a row each.
      { id: 'apps', label: 'nav.apps', pages: [], apps: true },
    ],
  },
  {
    id: 'look',
    label: 'nav.group.look',
    icon: Palette,
    sections: [
      {
        id: 'look',
        label: 'nav.group.look',
        pages: [
          { route: 'branding', label: 'nav.branding', hint: 'nav.hint.branding', icon: Palette },
          { route: 'appearance', label: 'nav.appearance', hint: 'nav.hint.appearance', icon: Brush, only: 'platform' },
          { route: 'templates', label: 'nav.templates', hint: 'nav.hint.templates', icon: FileCode2 },
          { route: 'notifications', label: 'nav.notifications', hint: 'nav.hint.notifications', icon: Bell },
        ],
      },
    ],
  },
  {
    id: 'system',
    label: 'nav.group.system',
    icon: Settings,
    sections: [
      {
        id: 'system',
        label: 'nav.group.system',
        pages: [
          { route: 'settings', label: 'nav.general', hint: 'nav.hint.settings', icon: Settings, only: 'platform' },
          { route: 'archives', label: 'nav.archives', hint: 'nav.hint.archives', icon: Archive, only: 'platform' },
          { route: 'tenancy', label: 'nav.tenancy', hint: 'nav.hint.tenancy', icon: Network, only: 'platform' },
          { route: 'tenant-self', label: 'nav.myTenant', hint: 'nav.hint.myTenant', icon: Building2, only: 'tenantSelf' },
          { route: 'updates', label: 'nav.updates', hint: 'nav.hint.updates', icon: ArrowUpCircle, only: 'platform' },
          { route: 'about', label: 'nav.about', hint: 'nav.hint.about', icon: Info },
        ],
      },
    ],
  },
  {
    id: 'activity',
    label: 'nav.group.activity',
    icon: Activity,
    sections: [
      {
        id: 'activity',
        label: 'nav.group.activity',
        pages: [
          { route: 'audit', label: 'nav.audit', hint: 'nav.hint.audit', icon: ScrollText },
          { route: 'file-activity', label: 'nav.fileActivity', hint: 'nav.hint.fileActivity', icon: FileClock },
          { route: 'queue', label: 'nav.queue', hint: 'nav.hint.queue', icon: ListChecks, only: 'platform' },
          { route: 'doctor', label: 'nav.doctor', hint: 'nav.hint.doctor', icon: Stethoscope, only: 'platform' },
          { route: 'tools', label: 'nav.tools', hint: 'nav.hint.tools', icon: Wrench },
        ],
      },
    ],
  },
];

/** The route every app row opens (`views/AppHome.vue`). */
export const ADMIN_APP_ROUTE = 'admin-app';

/** Every page the menu offers, the drive and the dashboard first. */
export function adminNavPages(): AdminNavPage[] {
  return [ADMIN_NAV_FILES, ADMIN_NAV_HOME, ...ADMIN_NAV.flatMap((e) => e.sections.flatMap((s) => s.pages))];
}

/**
 * Where a page lives in the menu - its entry and its section - or `null`
 * for one the menu does not carry (the dashboard, a public page). An app's
 * screen lives in the Apps section; a sub-page is looked up by its parent.
 */
export function adminNavSectionOf(route: string): { entry: AdminNavEntry; section: AdminNavSection } | null {
  for (const entry of ADMIN_NAV) {
    for (const section of entry.sections) {
      if (route === ADMIN_APP_ROUTE ? section.apps === true : section.pages.some((p) => p.route === route)) {
        return { entry, section };
      }
    }
  }
  return null;
}

/**
 * May this reader open a page with this route meta? The router guard's own
 * question (router/index.ts), asked of the menu so the two cannot disagree:
 * an administrator opens every page; a delegated administrator (an admin.*
 * permission without the role, backend internal/perm) the admin pages that
 * name a permission they hold; anybody the pages outside the admin area.
 */
export function pageOpenTo(meta: RouteMeta, who: { isAdmin: boolean; can: (perm: string) => boolean }): boolean {
  if (who.isAdmin) return true;
  if (!meta.requiresAdmin) return true;
  return typeof meta.adminPerm === 'string' && who.can(meta.adminPerm);
}

/** An installed app's screen, as `composables/usePluginHomeApps` lists them. */
export interface AdminNavApp {
  key: string;
  plugin: string;
  view: string;
  label: string;
  /** A core icon NAME (lib/actionIcons). */
  icon: string;
}

export interface AdminNavContext {
  t: (key: string) => string;
  /**
   * May the reader open this route? (`pageOpenTo` over the route's meta.)
   * Given the whole location, params included: a route with required params
   * (an app's screen) cannot be resolved by its name alone.
   */
  open: (to: { name: string; params?: Record<string, string> }) => boolean;
  /** The address of a route, under whichever prefix the app was opened on. */
  href: (to: { name: string; params?: Record<string, string> }) => string;
  /** The route being looked at. */
  current: { name: string; params: Record<string, unknown>; parent?: string };
  /** A multi-tenant install, read by its platform operator. */
  tenants: boolean;
  /** A multi-tenant install, read by one of its tenants' administrators. */
  tenantSelf: boolean;
  /**
   * The reader stands in the platform's scope (capabilities
   * `caller_platform`): everybody on a single-tenant install, the
   * supertenant's people on a multi-tenant one - never a tenant's. Absent:
   * no `platform` page is offered.
   */
  platform?: boolean;
  apps: AdminNavApp[];
  /** The trash holds something: its row wears the full bin. */
  trashFull?: boolean;
}

function isCurrent(ctx: AdminNavContext, route: string, params?: Record<string, string>): boolean {
  if (ctx.current.name === route) {
    // ⚠ Several app rows share ONE route and differ only in their params;
    // comparing the name alone would light up every app whenever one is open.
    if (!params) return true;
    return Object.entries(params).every(([k, v]) => String(ctx.current.params[k] ?? '') === v);
  }
  return !params && ctx.current.parent === route;
}

function pageItem(ctx: AdminNavContext, p: AdminNavPage): MegaMenuItem {
  return {
    id: p.route,
    label: ctx.t(p.label),
    hint: ctx.t(p.hint),
    href: ctx.href({ name: p.route }),
    active: isCurrent(ctx, p.route),
    icon: p.route === 'trash' && ctx.trashFull ? TrashFull : p.icon,
  };
}

function pageShown(ctx: AdminNavContext, p: AdminNavPage): boolean {
  if (p.only === 'tenants' && !ctx.tenants) return false;
  if (p.only === 'tenantSelf' && !ctx.tenantSelf) return false;
  if (p.only === 'platform' && !ctx.platform) return false;
  return ctx.open({ name: p.route });
}

/**
 * The menu as this reader sees it, for core's `SideMenu`; the drive and the
 * dashboard are its two plain links (AdminNav draws the drive's as a button). Pages the reader
 * may not open are left out here; an emptied section or entry is then left
 * out by the menu itself (core `pruneMegaMenu`).
 */
export function buildAdminNav(ctx: AdminNavContext): MegaMenuEntry[] {
  const out: MegaMenuEntry[] = [];
  for (const page of [ADMIN_NAV_FILES, ADMIN_NAV_HOME]) {
    if (!pageShown(ctx, page)) continue;
    out.push({
      id: page.route,
      label: ctx.t(page.label),
      href: ctx.href({ name: page.route }),
      active: isCurrent(ctx, page.route),
      icon: page.icon,
    });
  }
  for (const entry of ADMIN_NAV) {
    const sections: MegaMenuSection[] = entry.sections.map((s) => ({
      id: s.id,
      label: ctx.t(s.label),
      items: s.apps
        ? ctx.apps
            .map((a) => ({ a, params: { plugin: a.plugin, view: a.view } }))
            .filter(({ params }) => ctx.open({ name: ADMIN_APP_ROUTE, params }))
            .map(({ a, params }) => ({
              id: `app-${a.key}`,
              label: a.label,
              href: ctx.href({ name: ADMIN_APP_ROUTE, params }),
              active: isCurrent(ctx, ADMIN_APP_ROUTE, params),
              iconName: a.icon,
            }))
        : s.pages.filter((p) => pageShown(ctx, p)).map((p) => pageItem(ctx, p)),
    }));
    out.push({ id: entry.id, label: ctx.t(entry.label), icon: entry.icon, sections });
  }
  return out;
}
