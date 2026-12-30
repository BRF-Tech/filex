import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router';
import { appBase } from '@brftech/filex-core';
import { useAuthStore } from '@/stores/auth';
import { useCapabilitiesStore } from '@/stores/capabilities';
import { stashHandoffFromQuery } from '@/lib/desktopHandoff';
import { applyDocumentTitle } from '@/lib/documentTitle';
import { holdInView } from '@/lib/anchorHold';
import { startRouteName } from '@/lib/startPage';
import { tenancyOn } from '@/lib/tenancy';
import { captureStoreFragment, captureStoreLink, dropStoreFragment, hasStoreLink, isStoreInstallPath, takeStoreLink } from '@/lib/storeLink';

import AdminLayout from '@/components/AdminLayout.vue';

// The SPA is served from several prefixes (backend/internal/api/routes.go →
// wireStatic). Same bundle; only the address bar differs — and under the
// public ones, the routes too.
//
//   /admin/  the operator's front door — unchanged, every old bookmark works
//   /drive/  the end-user's front door
//   /s/      a SHARE, followed by somebody with no account (v3 §1)
//   /d/      a FILE REQUEST, likewise
//   /p/      an app plugin's page — RETIRED by v3 (an app's public page is a
//            share now) and kept only so links already sent still open
//
// ⚠⚠ The last three are the PUBLIC prefixes and they share one route table
// and one component (`views/public/PublicLink.vue` → the package's
// `PublicLinkPage`). Before v3 `/s/` and `/d/` were HTML that Go wrote by
// hand and `/p/` was a Vue screen, which is exactly why the PIN box of a
// signature request looked nothing like the PIN box of a download.
//
// Reported as GitHub #14: a non-admin who signed in landed on /admin/explore
// with the whole file manager open and no admin chrome, and was still told
// three times before reaching a file that this was an administrator's tool —
// by the URL, by the tab title and by the login form. The product was right;
// the signposting was not.
export const ADMIN_BASE = '/admin/';
export const USER_BASE = '/drive/';
export const SHARE_BASE = '/s/';
export const REQUEST_BASE = '/d/';
/**
 * ⚠⚠ RETIRED by v3 §1. An app's public page is a share now, and the SERVER
 * answers `/p/<token>` with a 301 to `/s/<token>` (routes.go →
 * `RetiredPagePrefix`). The constant stays because callers import it; the SPA
 * has no route table for it, because a browser never gets here.
 */
export const PAGE_BASE = '/p/';

/** Which public link a prefix means, or '' for the application's own bases. */
export type PublicKind = 'share' | 'request';
const PUBLIC_BASES: Array<[string, PublicKind]> = [
  [SHARE_BASE, 'share'],
  [REQUEST_BASE, 'request'],
];

// Which prefix served THIS document. Read once, at module load, because that
// is exactly what vue-router's history base has to be: the base is baked into
// every push, so a router booted on /admin/ can never produce a /drive/ URL.
// The existing /files/edit carve-out proves it — a browser sent to the bare
// /files/edit has its address rewritten to /admin/files/edit the moment the
// router hydrates (measured 2026-09-04, before this change).
//
// ⚠ Under a base path (FILEX_BASE_PATH, https://example.com/filex/) every one
// of these prefixes sits below it — `/filex/admin/`, `/filex/drive/` — so the
// base comes off before the prefix is read, and goes back on for the history
// (below) and for every address the browser follows (`currentMountBase`,
// `userDoor`). The prefixes themselves stay base-less: they name the door, not
// the host.
const mountBase = pickMountBase(typeof window !== 'undefined' ? window.location.pathname : '');

/**
 * Which prefix a document path was served from. `root` is the base path the
 * app is served under (the core's `appBase()`, '' at the root). Exported for
 * the tests.
 */
export function pickMountBase(pathname: string, root: string = appBase()): string {
  const own = root && pathname.startsWith(`${root}/`) ? pathname.slice(root.length) : pathname;
  if (own === '/drive' || own.startsWith(USER_BASE)) return USER_BASE;
  for (const [base] of PUBLIC_BASES) {
    if (own.startsWith(base)) return base;
  }
  return ADMIN_BASE;
}

/** The end-user front door as the browser addresses it: `/drive/`, under the base. */
export function userDoor(): string {
  return appBase() + USER_BASE;
}

/** Which kind of public link this document is, or '' when it is the app. */
export function publicKindOf(base: string): PublicKind | '' {
  return PUBLIC_BASES.find(([b]) => b === base)?.[1] ?? '';
}

/** True when this document was served from the end-user prefix. */
export function onUserBase(): boolean {
  return mountBase === USER_BASE;
}

/**
 * The prefix this document was served from (`/admin/`, `/drive/`, `/p/`), as
 * the browser addresses it — under the base path when there is one
 * (`/filex/drive/`).
 *
 * ⚠ Read by anything that builds an address the BROWSER will follow rather
 * than a route the router will push — an app plugin's page opens in a new
 * tab, so vue-router cannot prepend the base for it, and `/apps/…` without
 * the base is a server 404 (routes.go → wireStatic serves only these three).
 */
export function currentMountBase(): string {
  return appBase() + mountBase;
}

/**
 * True when this document is a PUBLIC link of any kind (`/s/`, `/d/`, `/p/`).
 *
 * ⚠ Everything that reads this is asking one question: "is there a session
 * to hydrate and somewhere to redirect to?" The answer for all three is no —
 * a stranger with a link has a token and nothing else, so a 401 here would
 * only buy a sign-in form they cannot use. It kept its old name because
 * every caller means exactly what it says.
 */
export function onPublicPageBase(): boolean {
  return publicKindOf(mountBase) !== '';
}

/** Which public link this document is (`share` | `request` | `page` | ''). */
export function currentPublicKind(): PublicKind | '' {
  return publicKindOf(mountBase);
}

// The public route table. ⚠ Nothing from the application's: no login, no
// home, no admin layout. A visitor here has a token and nothing else, so
// every path is either a link or "not available" — never a redirect into a
// sign-in form for an account they do not have.
//
// ⚠ ONE table for all three prefixes. `kind` is the only difference and it
// comes from the prefix that served the document, so a fourth public link
// would be a row in PUBLIC_BASES rather than a second table.
function publicRoutes(kind: PublicKind): RouteRecordRaw[] {
  return [
    {
      path: '/:token([A-Za-z0-9_-]+)',
      name: 'public-link',
      component: () => import('@/views/public/PublicLink.vue'),
      props: (route) => ({ kind, token: route.params.token }),
      meta: { public: true, layout: 'blank' },
    },
    {
      // A bare prefix, or anything that is not a token: the same view with
      // no token, which draws the "not available" state.
      path: '/:pathMatch(.*)*',
      name: 'public-link-missing',
      component: () => import('@/views/public/PublicLink.vue'),
      props: () => ({ kind, token: '' }),
      meta: { public: true, layout: 'blank' },
    },
  ];
}

const routes: RouteRecordRaw[] = [
  {
    // ⚠ ONE answer, for both front doors and for everybody: Home.
    //
    // Landing inside a folder answers a question nobody asked on arrival
    // ("what is in this particular directory?"); Home answers the three that
    // are: which drives are mine, what was I just working on, what did I mark
    // to come back to. A storage card is one click from the files — the same
    // click the storage list in the explorer's root would have cost.
    //
    // ⚠ The ADMIN gets it too, and that is a change (owner's decision,
    // 2026-09-12). `/admin/` used to open the dashboard, so the product opened
    // on two different screens depending on which URL somebody had saved. An
    // operator who wants the dashboard on launch chooses it in their profile
    // settings — `lib/startPage`, honoured by the guard below, which is where
    // the question can be answered with a hydrated session. The dashboard
    // itself is unchanged and one click away, from the admin button in the
    // explorer's header cluster.
    path: '/',
    redirect: () => ({ name: 'home' }),
  },
  {
    path: '/login',
    name: 'login',
    component: () => import('@/views/Login.vue'),
    meta: { public: true, layout: 'blank' },
  },
  {
    // Task #400 (GitHub discussion #148): the sign-up, on the sign-in page's
    // own card (views/Login.vue reads the route's name). The confirmation
    // mail links here with `#verify=<token>`. Open or closed is the server's
    // (`registration.open`); closed, the page says so.
    path: '/register',
    name: 'register',
    component: () => import('@/views/Login.vue'),
    meta: { public: true, layout: 'blank' },
  },
  {
    // The link mailed to an address an account asks for (docs/SSO.md,
    // "Changing an email address"), `#confirm=<token>`. ⚠ Public so that
    // the page can say which account must be signed in, and so that the
    // guard's sign-in redirect never carries the token in `?redirect=`.
    path: '/confirm-email',
    name: 'confirm-email',
    component: () => import('@/views/ConfirmEmail.vue'),
    meta: { public: true, layout: 'blank' },
  },
  {
    // The landing page, for both front doors and every role.
    //
    // ⚠⚠ It renders `Explore.vue` — the SAME component `/explore` renders, not
    // a page of its own. Home is a VIEW of the explorer now (the navigation
    // panel's first row, `packages/core` HomeView.vue), so the two routes
    // differ only by where the explorer opens: this one passes the `.home`
    // sentinel as `initialPath`, `/explore` passes none and restores wherever
    // the person was. `web/src/views/Home.vue` — a separate page with a header
    // of its own, a logo, a refresh, an "All files" button, an apps grid,
    // sign-out and a language switch, and no panel at all — is gone with it.
    //
    // ⚠ NOT `public: true`. /explore below is public because the demo flow
    // sends unauthenticated visitors there and the API answers them 401;
    // Home's three blocks are all per-USER (their storages, their recents,
    // their stars), so an anonymous visitor here has nothing to be shown and
    // the guard sends them to the login form instead of to three empty boxes.
    // No `requiresAdmin`: this route is outside the AdminLayout block, so an
    // ordinary account reaches it.
    path: '/home',
    name: 'home',
    component: () => import('@/views/Explore.vue'),
    meta: { layout: 'blank' },
  },
  {
    // The demo's "Filex'i göster" (Show Filex) button lands here. No admin
    // chrome — just the FileExplorer Web Component. `public: true` lets
    // unauthenticated visitors see the page; the explorer itself returns 401
    // from /api endpoints, so the demo flow auto-logs-in first.
    path: '/explore',
    name: 'explore',
    component: () => import('@/views/Explore.vue'),
    meta: { public: true, layout: 'blank' },
  },
  {
    // An app plugin's `page` view — a wizard with the document beside it,
    // opened in a new tab by the file menu (docs/APP-PLUGINS-API.md →
    // Placements). Reads `?path=<adapter>://<rel>` and draws the SAME
    // surface a `modal` view would, without the dialog.
    //
    // ⚠ It lives under the SPA's mount base, not at the site root: only
    // `/admin/*`, `/drive/*` and `/p/*` fall back to index.html
    // (routes.go → wireStatic), so a bare `/apps/…` is a server 404. The
    // explorer builds the address from `pluginPageBase`, which Explore.vue
    // sets to whichever prefix served the document.
    //
    // ⚠ NOT `public: true`: every call this page makes is an authenticated
    // `/api/files/plugins/…` one, so an anonymous visitor would get a blank
    // screen full of 401s instead of the login form. The outside
    // participant's screen is `/p/<token>`, which is a different thing.
    path: '/apps/:plugin/:view',
    name: 'app-page',
    component: () => import('@/views/AppPage.vue'),
    props: true,
    meta: { layout: 'blank' },
  },
  {
    /**
     * "Paylaştıklarım" / "My shares" — the links THIS person handed out.
     *
     * ⚠⚠ OUTSIDE the AdminLayout block below, and that is the whole point.
     * The panel is admin-only (`requiresAdmin` on its parent) and a non-admin
     * who lands on one of its routes is sent to the end-user front door, so a
     * page for everybody could not live in there. Same route table, both
     * bases: /drive/my-shares and /admin/my-shares.
     *
     * ⚠ NOT `public: true`. Every call it makes is an authenticated
     * `/api/shares` one, so an anonymous visitor here would watch a table
     * 401 instead of being offered the sign-in form.
     *
     * ⚠ The admin's own `shares` route (everybody's links) stays exactly what
     * it is. Two audiences, two screens — see views/MyShares.vue.
     */
    path: '/my-shares',
    name: 'my-shares',
    component: () => import('@/views/MyShares.vue'),
    meta: { layout: 'blank', breadcrumb: 'myShares.title' },
  },
  {
    /**
     * #162 - the store screen ("Uygulama mağazası" / "App store"): the
     * catalog of the trusted stores an administrator turned on for this
     * person, drawn by filex itself, and a Request on the Install requests
     * list (views/AppStoreScreen.vue).
     *
     * ⚠⚠ OUTSIDE the AdminLayout block, for the reason My shares is: the
     * panel is admin-only, and this screen is for whoever the administrator
     * chose (the server answers who: GET /api/app-store). ⚠ NOT `public`:
     * every call it makes is an authenticated one.
     */
    path: '/app-store',
    name: 'app-store',
    component: () => import('@/views/AppStoreScreen.vue'),
    meta: { layout: 'blank', breadcrumb: 'storeScreen.title' },
  },
  {
    /**
     * An app plugin's `home` view as a page of ITS OWN, in the same tab —
     * the explorer's "Apps" rows open here (`config.appHomePage` →
     * `open-app-home`). `?section=` is the section of the page on screen
     * (`surface.sections`), so Back walks the sections and a notification
     * can land on one.
     *
     * ⚠⚠ The owner, 2026-09-21: "İmzalar popup açıyor … kendi sayfasını
     * açsın ve her biri ayrı bir menü içinde farklı tablolar göstersin". It
     * is laid out the way My shares is, beside which it sits, and like it
     * it lives OUTSIDE the AdminLayout block: the panel is admin-only, and
     * every person an app offers a home view to must be able to reach it.
     *
     * ⚠ `/app/`, not `/apps/`. `/apps/:plugin/:view` is the new-tab `page`
     * view above and `apps/:plugin/home/:view` the admin panel's own copy
     * inside AdminLayout; two routes on one path do not both work (vue-router
     * scores them alike and the first registered wins).
     *
     * ⚠ NOT `public: true`: every call it makes is an authenticated one.
     */
    path: '/app/:plugin/:view',
    name: 'app-home',
    component: () => import('@/views/AppScreen.vue'),
    meta: { layout: 'blank', breadcrumb: 'nav.apps' },
  },
  {
    /**
     * #191 - where the tap on a push notification lands
     * (web/public/notify-sw.js opens `<worker scope>notify/<id>`). The worker
     * has no page to call back into and cannot resolve where a row goes; this
     * view finds the row in the person's own list, marks it read and goes
     * where the bell would (lib/notificationNav - the one resolver), or to
     * the front door when the row has nowhere to go. ⚠ NOT `public: true`:
     * the list is the person's, and a tap with no session ends at sign-in.
     */
    path: '/notify/:id?',
    name: 'notify-open',
    component: () => import('@/views/NotificationOpen.vue'),
    meta: { layout: 'blank' },
  },
  {
    // Standalone editor — the SFC's "Open" / double-click opens this in
    // a new tab. Reads `?path=<adapter>://<rel>&type=<ext>&mode=edit`
    // from the URL and mounts the right viewer fullscreen with
    // save-on-change. No admin chrome.
    path: '/files/edit',
    name: 'files.edit',
    component: () => import('@/views/Editor.vue'),
    meta: { layout: 'blank' },
  },
  {
    path: '/',
    component: AdminLayout,
    // The whole admin panel is admin-only. Non-admin (user/viewer) accounts
    // are redirected to the chrome-less /explore by the guard below. Enforcement
    // is backend-side (every /api/admin/* route checks the role); this is the
    // cosmetic navigation gate so non-admins never see the panel shell.
    // `shell`: App.vue keeps ONE layout mounted across every page naming it.
    meta: { requiresAdmin: true, shell: 'admin' },
    children: [
      {
        path: 'dashboard',
        name: 'dashboard',
        component: () => import('@/views/Dashboard.vue'),
        meta: { adminPerm: 'admin.monitor', breadcrumb: 'nav.dashboard' },
      },
      {
        // The shared connections surface — the same component the desktop
        // app mounts as <filex-connections>. Storages.vue below stays the
        // operational console (sync runs, drift, RBAC); this is the
        // connect-and-instructions half of the same subject.
        path: 'connections',
        name: 'connections',
        component: () => import('@/views/Connections.vue'),
        meta: { breadcrumb: 'nav.connections' },
      },
      {
        path: 'storages',
        name: 'storages',
        component: () => import('@/views/Storages.vue'),
        meta: { breadcrumb: 'nav.storages' },
      },
      {
        // GitHub #212: what fills the quota, and the open uploads.
        path: 'storage-space',
        name: 'storage-space',
        component: () => import('@/views/StorageSpace.vue'),
        meta: { breadcrumb: 'nav.storageSpace' },
      },
      {
        path: 'usage',
        name: 'usage',
        component: () => import('@/views/Usage.vue'),
        meta: { adminPerm: 'admin.monitor', breadcrumb: 'nav.usage' },
      },
      {
        path: 'storages/new',
        name: 'storages.new',
        component: () => import('@/views/StorageNew.vue'),
        meta: { breadcrumb: 'storages.newTitle', parent: 'storages' },
      },
      {
        path: 'storages/:id',
        name: 'storages.edit',
        component: () => import('@/views/StorageEdit.vue'),
        meta: { breadcrumb: 'storages.editTitle', parent: 'storages' },
      },
      {
        path: 'users',
        name: 'users',
        component: () => import('@/views/Users.vue'),
        meta: { adminPerm: 'admin.users', breadcrumb: 'nav.users' },
      },
      {
        path: 'users/:id',
        name: 'users.edit',
        component: () => import('@/views/UserEdit.vue'),
        meta: { adminPerm: 'admin.users', breadcrumb: 'users.editTitle', parent: 'users' },
      },
      {
        // Groups of people (backend internal/group) — managing people, so
        // admin.users like the Users page.
        path: 'groups',
        name: 'groups',
        component: () => import('@/views/Groups.vue'),
        meta: { adminPerm: 'admin.users', breadcrumb: 'nav.groups' },
      },
      {
        path: 'groups/:id',
        name: 'groups.edit',
        component: () => import('@/views/GroupEdit.vue'),
        meta: { adminPerm: 'admin.users', breadcrumb: 'groups.editTitle', parent: 'groups' },
      },
      {
        /**
         * gorunum:v2 — the profile PAGE is gone; every field it had is in the
         * user-settings dialog. The ADDRESS stays because the server prints it:
         * the startup banner and `<data>/.first-run.txt` both tell a fresh
         * operator to change their password at /admin/profile, and copies of
         * that file are already on disk in the field. A dialog behind an avatar
         * menu has no address to print, so this one forwards to it.
         */
        path: 'profile',
        name: 'profile',
        redirect: { name: 'dashboard', query: { settings: '1' } },
      },
      {
        path: 'settings',
        name: 'settings',
        component: () => import('@/views/Settings.vue'),
        meta: { breadcrumb: 'nav.general' },
      },
      {
        // Multi-tenant mode (task #167): the platform operator's switch. The
        // one page about tenants a single-tenant install shows - it is where
        // the mode is turned on - so it carries no `tenancy` meta.
        path: 'tenancy',
        name: 'tenancy',
        component: () => import('@/views/TenancyMode.vue'),
        meta: { breadcrumb: 'nav.tenancy' },
      },
      {
        // wiring:e1 — settings-driven branding (public pages + login).
        path: 'branding',
        name: 'branding',
        component: () => import('@/views/Branding.vue'),
        meta: { breadcrumb: 'nav.branding' },
      },
      {
        // The mail and public-page templates (internal/templates): each
        // administrator edits their own scope's, the install's or the tenant's.
        path: 'templates',
        name: 'templates',
        component: () => import('@/views/Templates.vue'),
        meta: { breadcrumb: 'nav.templates' },
      },
      {
        // tema:v1 — the instance's own themes plus the raw-CSS escape hatch.
        //
        // ⚠⚠ A route of its own, and not a section of Settings, because this
        // is the screen that has to keep working when an operator has pasted a
        // ruinous stylesheet: it suspends that stylesheet while it is open
        // (views/Appearance.vue), and a URL somebody can type is the last
        // resort when the chrome around it has been styled away.
        path: 'appearance',
        name: 'appearance',
        component: () => import('@/views/Appearance.vue'),
        meta: { breadcrumb: 'nav.appearance' },
      },
      {
        path: 'external',
        name: 'external',
        component: () => import('@/views/External.vue'),
        meta: { breadcrumb: 'nav.external' },
      },
      {
        path: 'auth-providers',
        name: 'auth-providers',
        component: () => import('@/views/AuthProviders.vue'),
        meta: { breadcrumb: 'nav.authProviders' },
      },
      {
        // Tenants (docs/TENANT-ADMIN.md): the platform operator's. The server
        // refuses an administrator of a tenant (supertenant_only); the sidebar
        // shows the page only to the operator of a multi-tenant install.
        path: 'tenants',
        name: 'tenants',
        component: () => import('@/views/Tenants.vue'),
        meta: { breadcrumb: 'nav.tenants', tenancy: true },
      },
      {
        // My tenant: a tenant's administrator runs their own tenant.
        path: 'my-tenant',
        name: 'tenant-self',
        component: () => import('@/views/TenantSelf.vue'),
        meta: { breadcrumb: 'nav.myTenant', tenancy: true },
      },
      {
        path: 'tenants/:id',
        name: 'tenants.edit',
        component: () => import('@/views/TenantEdit.vue'),
        meta: { breadcrumb: 'tenants.editTitle', parent: 'tenants', tenancy: true },
      },
      {
        path: 'auth-providers/:name',
        name: 'auth-providers.edit',
        component: () => import('@/views/AuthProviderEdit.vue'),
        meta: { breadcrumb: 'authProviders.editTitle', parent: 'auth-providers' },
      },
      {
        path: 'api-mcp',
        name: 'api-mcp',
        component: () => import('@/views/ApiMcp.vue'),
        meta: { breadcrumb: 'nav.apiMcp' },
      },
      {
        path: 'doctor',
        name: 'doctor',
        component: () => import('@/views/Doctor.vue'),
        meta: { breadcrumb: 'nav.doctor' },
      },
      {
        path: 'updates',
        name: 'updates',
        component: () => import('@/views/Updates.vue'),
        meta: { breadcrumb: 'nav.updates' },
      },
      {
        // Roles: the built-in roles and the custom ones (backend
        // internal/perm). Administrators only — both reach many accounts.
        path: 'roles',
        name: 'roles',
        component: () => import('@/views/Roles.vue'),
        meta: { breadcrumb: 'nav.roles' },
      },
      // The page's first address; kept so old links and bookmarks land.
      { path: 'permissions', redirect: { name: 'roles' } },
      {
        // Who may encrypt (backend internal/e2epolicy): the tenant's policy,
        // the requests waiting for an approval and — for the platform
        // operator — every tenant's ceiling. No `adminPerm`: a delegated
        // admin.* holder is not the tenant's administrator.
        path: 'encryption',
        name: 'encryption',
        component: () => import('@/views/Encryption.vue'),
        meta: { breadcrumb: 'nav.encryption' },
      },
      {
        path: 'grants',
        name: 'grants',
        component: () => import('@/views/AdminGrants.vue'),
        meta: { adminPerm: 'admin.grants', breadcrumb: 'nav.grants' },
      },
      {
        path: 'audit',
        name: 'audit',
        component: () => import('@/views/Audit.vue'),
        meta: { adminPerm: 'admin.audit', breadcrumb: 'nav.audit' },
      },
      {
        // The file activity log (GitHub #191): read under the audit log's
        // permission.
        path: 'file-activity',
        name: 'file-activity',
        component: () => import('@/views/FileActivity.vue'),
        meta: { adminPerm: 'admin.audit', breadcrumb: 'nav.fileActivity' },
      },
      {
        // Rewind (GitHub #213). No permission of its own: it writes files in
        // bulk, so it is an administrator's, like the trash and protection.
        path: 'rewind',
        name: 'rewind',
        component: () => import('@/views/Rewind.vue'),
        meta: { breadcrumb: 'nav.rewind' },
      },
      {
        path: 'sync',
        name: 'sync',
        component: () => import('@/views/Sync.vue'),
        meta: { adminPerm: 'admin.monitor', breadcrumb: 'nav.sync' },
      },
      {
        path: 'shares',
        name: 'shares',
        component: () => import('@/views/Shares.vue'),
        meta: { adminPerm: 'admin.shares', breadcrumb: 'nav.shares' },
      },
      {
        path: 'trash',
        name: 'trash',
        component: () => import('@/views/Trash.vue'),
        meta: { breadcrumb: 'nav.trash' },
      },
      {
        // koru:k3 — data-protection settings (trash retention, version
        // policy, antivirus status).
        path: 'protection',
        name: 'protection',
        component: () => import('@/views/Protection.vue'),
        meta: { breadcrumb: 'nav.protection' },
      },
      {
        // Sign-in attempt limit: its numbers, the exempt addresses, the trusted
        // proxies, the locks in force and the recent trail (instance-wide).
        path: 'login-security',
        name: 'login-security',
        component: () => import('@/views/LoginSecurity.vue'),
        meta: { breadcrumb: 'nav.loginSecurity' },
      },
      {
        // Bot protection (#294): the captcha on the anonymous forms - its
        // provider, keys, forms and outage fallback (instance-wide).
        path: 'bot-protection',
        name: 'bot-protection',
        component: () => import('@/views/BotProtection.vue'),
        meta: { breadcrumb: 'nav.botProtection' },
      },
      {
        path: 'archives',
        name: 'archives',
        component: () => import('@/views/Archives.vue'),
        meta: { breadcrumb: 'nav.archives' },
      },
      {
        // The AI assistant (task #269): the platform operator's.
        path: 'ai-assistant',
        name: 'ai-assistant',
        component: () => import('@/views/AiAssistant.vue'),
        meta: { breadcrumb: 'nav.aiAssistant' },
      },
      {
        // Search by meaning and tag suggestions: the platform operator's.
        path: 'ai-search',
        name: 'ai-search',
        component: () => import('@/views/AiSearch.vue'),
        meta: { breadcrumb: 'nav.aiSearch' },
      },
      {
        path: 'search',
        name: 'search',
        component: () => import('@/views/SearchTest.vue'),
        meta: { breadcrumb: 'nav.search' },
      },
      {
        // bul:s3 — duplicate-files report (read-only).
        path: 'duplicates',
        name: 'duplicates',
        component: () => import('@/views/Duplicates.vue'),
        meta: { breadcrumb: 'nav.duplicates' },
      },
      {
        // Everybody's rules, and the ones waiting for approval (core RulesPanel).
        path: 'rules',
        name: 'rules',
        component: () => import('@/views/Rules.vue'),
        meta: { breadcrumb: 'nav.rules' },
      },
      {
        path: 'tagged',
        name: 'tagged',
        component: () => import('@/views/TaggedFiles.vue'),
        meta: { breadcrumb: 'nav.tagged' },
      },
      {
        path: 'replica',
        name: 'replica',
        component: () => import('@/views/Replica.vue'),
        meta: { breadcrumb: 'nav.replica' },
      },
      {
        path: 'queue',
        name: 'queue',
        component: () => import('@/views/Queue.vue'),
        meta: { adminPerm: 'admin.monitor', breadcrumb: 'nav.queue' },
      },
      {
        // Admin → Tools: maintenance that is not an action on a file, one tab
        // per tool (components/tools/registry.ts). Administrators only: the
        // server's /api/admin/tools routes sit behind RequireAdmin.
        path: 'tools',
        name: 'tools',
        component: () => import('@/views/Tools.vue'),
        meta: { breadcrumb: 'nav.tools' },
      },
      {
        path: 'notifications',
        name: 'notifications',
        component: () => import('@/views/Notifications.vue'),
        meta: { breadcrumb: 'nav.notifications' },
      },
      {
        // Storage plugins - drivers that live outside the binary. Sits
        // next to the other instance-wide settings; storages ON a plugin
        // are created from Connections like any other driver's.
        path: 'plugins',
        name: 'plugins',
        component: () => import('@/views/Plugins.vue'),
        meta: { breadcrumb: 'nav.plugins' },
      },
      {
        // One installed app, as a PAGE with sections — it was a dialog
        // holding settings, three tables and a live log (views/
        // AppPluginPage.vue says why it moved). Addressed by the app's name.
        //
        // ⚠ Checked against the top-level paths (router lesson): this is
        // `/plugins/apps/:name`, and no top-level route starts with
        // `/plugins`; `/apps/:plugin/:view` (the new-tab page view) and
        // `apps/:plugin/home/:view` below are different paths.
        // A store's install link (lib/storeLink.ts takes its fragment off
        // the address bar before this route is matched): the store's trust
        // question, then the install review filled in from the store.
        path: 'store-install',
        name: 'store-install',
        component: () => import('@/views/StoreInstall.vue'),
        meta: { breadcrumb: 'appStore.breadcrumb', parent: 'plugins' },
      },
      {
        path: 'plugins/apps/:name',
        name: 'plugins.app',
        component: () => import('@/views/AppPluginPage.vue'),
        meta: { breadcrumb: 'appPlugins.page.breadcrumb', parent: 'plugins' },
      },
      {
        // An app plugin's `home` view, drawn INSIDE the panel — the sidebar's
        // "Apps" section opens one of these. Generic: every installed plugin
        // that ships a `home` view gets a row, nothing here knows a plugin's
        // name (views/AppHome.vue, composables/usePluginHomeApps.ts).
        //
        // ⚠⚠ NOT `apps/:plugin/:view`. That address is already taken, by the
        // chrome-less `page` view this SPA opens in a NEW TAB (the top-level
        // route above, and `PLUGIN_PAGE_SEGMENT` in the package). Two routes
        // with the same path do not both work: vue-router scores them alike
        // and the first one registered wins, so the panel's page would simply
        // never render. The extra `home` segment is the placement's own name,
        // which is exactly what distinguishes the two screens.
        path: 'apps/:plugin/home/:view',
        name: 'admin-app',
        component: () => import('@/views/AppHome.vue'),
        meta: { breadcrumb: 'nav.apps' },
      },
      {
        // bag:b3 — webhook v2 target CRUD (multi-destination, signed).
        path: 'webhooks',
        name: 'webhooks',
        component: () => import('@/views/Webhooks.vue'),
        meta: { breadcrumb: 'nav.webhooks' },
      },
      {
        path: 'about',
        name: 'about',
        component: () => import('@/views/About.vue'),
        meta: { breadcrumb: 'nav.about' },
      },
      {
        // Lookup page → routes to per-node version history. See
        // AdminFiles.vue for the rationale (SFC context menu can't be
        // extended from the embedder).
        path: 'files',
        name: 'admin-files',
        component: () => import('@/views/AdminFiles.vue'),
        meta: { breadcrumb: 'nav.adminFiles' },
      },
      {
        path: 'files/:nodeId/versions',
        name: 'files.versions',
        component: () => import('@/views/FileVersions.vue'),
        meta: { breadcrumb: 'versions.title', parent: 'admin-files' },
      },
    ],
  },
  {
    // Catch-all so unknown URLs don't 404 inside the SPA. A URL that means
    // nothing lands on the landing page, same as `/` above — and the same one
    // for both doors, for the same reason.
    path: '/:pathMatch(.*)*',
    redirect: () => ({ name: 'home' }),
  },
];

// A store's install link carries its token in the fragment
// (lib/storeLink.ts): off the address bar BEFORE the history below is made.
// ⚠ Not later, in main.ts: createWebHistory reads the address when it is
// created and the first navigation writes it back with history.replaceState,
// so a fragment removed after this line comes back (measured in Chromium,
// Firefox and WebKit, e2e 202).
captureStoreLink();

/** How far under the window's top - under its sticky top bar, if it has
 *  one - a card a hash names is put. */
const ANCHOR_TOP = 16;
/**
 * ANCHOR_TOP below the page's sticky top bar. ⚠ The admin panel's bar
 * (56 px) stays over the page: a card put 16 px under the window's top had
 * its title under the bar (task #408: the banner's "Set it now" opened
 * Settings with the Public address card's heading hidden, measured in
 * Chromium).
 */
function anchorTop(): number {
  const bar = document.querySelector('header');
  if (!bar) return ANCHOR_TOP;
  const pos = getComputedStyle(bar).position;
  if (pos !== 'sticky' && pos !== 'fixed') return ANCHOR_TOP;
  const r = bar.getBoundingClientRect();
  return r.top <= 0 && r.bottom > 0 ? Math.round(r.bottom) + ANCHOR_TOP : ANCHOR_TOP;
}
/** Ends the hold of the last hash's card (lib/anchorHold). */
let releaseAnchor: (() => void) | undefined;

const router = createRouter({
  // Whichever prefix served this document, under the base path the server
  // published (lib/appBase in the core). Vite's build `base` stays '/admin/' —
  // index.html's asset URLs are absolute (and rewritten by the server under a
  // base), so the same document works from any mount.
  history: createWebHistory(appBase() + mountBase),
  routes: onPublicPageBase() ? publicRoutes(currentPublicKind() as PublicKind) : routes,
  async scrollBehavior(to, _from, saved) {
    releaseAnchor?.();
    releaseAnchor = undefined;
    if (saved) return saved;
    // A card of a page by its id (`/admin/settings#thumb-limits`, the panel's
    // search and Tools → Thumbnail repair link there, task #258). The page
    // draws its cards after its data arrives, so the card is waited for a
    // moment; a hash that never appears leaves the page at its top.
    // ⚠ Found is not settled: the cards above it are still growing and the
    // page being left is still fading out above it, so the card is held in
    // place for a few seconds (lib/anchorHold) - and the scroll is a jump, as
    // a smooth one would be overtaken by the page moving under it (e2e 256).
    //
    // ⚠ Not on the explorer routes: their hash is a folder address, not a
    // card id. A one-segment storage name otherwise satisfies the anchor
    // shape, so opening a storage would wait three seconds for an element
    // that does not exist and then yank a scrolled listing back to the top.
    const explorerOwnsHash = to.name === 'home' || to.name === 'explore';
    if (!explorerOwnsHash && to.hash && /^#[A-Za-z][\w-]*$/.test(to.hash)) {
      for (let i = 0; i < 30; i++) {
        if (document.querySelector(to.hash)) {
          const top = anchorTop();
          releaseAnchor = holdInView(to.hash, top);
          return { el: to.hash, top };
        }
        await new Promise((r) => setTimeout(r, 100));
      }
    }
    return { top: 0 };
  },
});

router.beforeEach(async (to) => {
  // A public link has no session to hydrate and nowhere to redirect to:
  // asking /api/auth/me here would only cost a 401 (and, once a route has
  // matched, the axios interceptor's push to /login — a form the visitor
  // cannot use). See App.vue, which skips its own boot fetches the same way.
  if (onPublicPageBase()) return true;

  // ⚠⚠ A store's install link opened in a tab that is ALREADY on the store
  // page is a same-document fragment navigation: no page load, so the capture
  // above never ran, and vue-router has just written the token back into the
  // address and a new history entry (store fe review #2, all three engines).
  // Take it here, first - before a sign-in redirect could carry it in
  // `?redirect=` - and drop it from the address by replacing that entry; the
  // page reads the link (lib/storeLink storeLinkArrivals).
  if (to.name === 'store-install') {
    const raw = isStoreInstallPath(window.location.pathname) && window.location.hash ? window.location.hash : to.hash;
    if (raw) {
      captureStoreFragment(raw);
      return { name: 'store-install', query: to.query, replace: true };
    }
  }

  const auth = useAuthStore();

  // ⚠ Desktop pairing params (and an application's connect request, its
  // redirect delivery mode) must be stashed HERE, not only in the login
  // view. A browser that already has a session never mounts Login.vue — the
  // dashboard redirect below fires first and destroys the query string, so
  // the desktop app sat on its waiting screen forever and the browser showed
  // a file manager with no code and no error. Measured 2026-08-18: pairing
  // only ever worked from a browser with no session. Stashing before the
  // first await also beats App.vue's post-fetchMe hasPendingHandoff() check.
  if (to.name === 'login') {
    stashHandoffFromQuery(to.query);
  }

  // Hydrate session on cold-load before guarding.
  if (!auth.ready) {
    await auth.fetchMe();
  }

  if (to.meta.public) {
    // Already signed-in users shouldn't see /login.
    if (to.name === 'login' && auth.isAuthenticated) {
      // …and they land wherever they chose to land. This is the OTHER front
      // door: a browser with a live session that hits /login never passes
      // through `/`, so naming `dashboard` here would have made the start-page
      // preference apply to some launches and not others.
      return { name: startRouteName({ isAdmin: auth.isAdmin, userBase: onUserBase() }) };
    }
    // …nor the sign-up (task #400), unless it is the confirmation mail's
    // link: the address is confirmed whoever is signed in at this browser.
    if (to.name === 'register' && auth.isAuthenticated && !to.hash.startsWith('#verify=')) {
      return { name: startRouteName({ isAdmin: auth.isAdmin, userBase: onUserBase() }) };
    }
    return true;
  }

  if (!auth.isAuthenticated) {
    // ⚠ `redirectedFrom` FIRST. A visitor who opened the bare front door has
    // already been through the `/` record's redirect by the time this runs, so
    // `to.fullPath` is the door's DEFAULT destination (`/dashboard`), not the
    // door. Remembering that turns "I opened filex" into "I explicitly asked
    // for the dashboard": the post-login push then goes straight there, the
    // start-page preference below never sees a front-door navigation, and on
    // the /drive/ base a non-admin was being sent back to an admin-only route
    // to be bounced off it. Measured 2026-09-12 — `?redirect=/dashboard`.
    //
    // ⚠ A chain that BEGAN at the sign-in page hands on that page's own
    // `?redirect=`, never the sign-in address itself. A 401 sends the panel to
    // /login while the session it still believes in bounces it off to the
    // start page; the session found over on the way, this branch named
    // `/login?redirect=/store-install` as the place to come back to - a
    // sign-in that came back to the sign-in form (measured in Firefox and
    // WebKit, e2e 202, a store link opened with the session gone).
    const first = to.redirectedFrom;
    if (first?.name === 'login') {
      const asked = typeof first.query.redirect === 'string' ? dropStoreFragment(first.query.redirect) : '';
      return asked ? { name: 'login', query: { redirect: asked } } : { name: 'login' };
    }
    const from = first?.fullPath ?? to.fullPath;
    // Never a store link's token in a sign-in address (lib/storeLink).
    return { name: 'login', query: { redirect: dropStoreFragment(from) } };
  }

  // A store link waiting in this tab is an administrator's alone (the store
  // routes are): anybody else signed in keeps nothing of it - it would come
  // back to life if an administrator signed in later in the same tab (store
  // fe review #3). Dropped here, before any page or door is chosen.
  if (!auth.isAdmin && hasStoreLink()) takeStoreLink();

  // An administrator who signed in with a store link waiting in this tab
  // comes back to it, whichever way the sign-in went (store fe review #5).
  // The password and LDAP form's `?redirect=` names the page already; an SSO
  // sign-in lands on the panel's front door, because the server takes no
  // return address from the browser - so the rule is here, for every kind,
  // not in the sign-in form. ⚠ Above the start page below: the front door's
  // default destination is not where this administrator was going.
  if (auth.isAdmin && to.name !== 'store-install' && hasStoreLink()) {
    return { name: 'store-install', replace: true };
  }

  // ── Start page ──────────────────────────────────────────────────────────
  //
  // The reader for `lib/startPage`. It lives HERE, not on the `/` record's
  // own `redirect`, for one reason: a record redirect is evaluated while the
  // route is being resolved, which is BEFORE `auth.fetchMe()` above has run on
  // a cold load — so `isAdmin` is still false there and an administrator who
  // chose "Admin panel" would be sent to Home on every launch. By this line
  // the session is hydrated and the question can be answered truthfully.
  //
  // ⚠ Above the admin guard below, so a non-admin who chose Files is taken to
  // Files rather than being bounced off `dashboard` first.
  //
  // ⚠ No flash: navigation guards run before any component mounts, so the
  // door's default destination is never painted on the way past.
  //
  // ⚠ `to.redirectedFrom` — only a navigation that actually came through the
  // front door is re-aimed. Typing /admin/dashboard still opens the dashboard;
  // a preference that hijacked explicit URLs would be a trap, not a default.
  // The query string is carried over so deep links through `/` (`?storage=…`)
  // survive the re-aim.
  // ⚠ Not a navigation the store-link rule above re-aimed: it keeps the front
  // door as `redirectedFrom`, and re-aiming it at the start page again would
  // bounce between the two forever (measured: storeLinkRouter.test.ts ran out
  // of memory).
  if (to.redirectedFrom?.path === '/' && to.name !== 'store-install') {
    // ⚠ The door comes first, and only then the room. A non-admin who opened
    // the OPERATOR's prefix belongs on the end-user one — GitHub #14 is about
    // exactly that URL telling an ordinary user they are in an admin tool. The
    // admin guard below does this for admin-only routes; a start page of Files
    // or Home is not admin-only, so without this line a non-admin who saved
    // one would be left sitting on /admin/explore. Measured 2026-09-12.
    if (!auth.isAdmin && !onUserBase()) {
      window.location.replace(userDoor());
      return false;
    }
    const want = startRouteName({ isAdmin: auth.isAdmin, userBase: onUserBase() });
    if (want !== to.name) return { name: want, query: to.query, hash: to.hash };
  }

  // Admin-panel routes are admin-only. Non-admin accounts (user/viewer) get
  // their own front door instead — they never see the panel chrome.
  //
  // ⚠ The door, not a room inside it: `USER_BASE` resolves through the `/`
  // redirect above to Home, so signing in and being handed on both end on the
  // same screen. Naming `explore` here instead would mean the ONLY way to see
  // Home was to type /drive/ by hand — the page would exist and nobody would
  // ever arrive on it.
  // A delegated administrator (an admin.* permission without the role) is
  // let into the admin panel for the pages that name a permission they hold
  // (`meta.adminPerm`); every other admin page stays the role's. The server
  // decides the same thing per route (handlers.RequireAdminPermission).
  if (to.meta.requiresAdmin && !auth.isAdmin && typeof to.meta.adminPerm === 'string' && auth.can(to.meta.adminPerm)) {
    return true;
  }
  // A page about tenants on a server that runs no multi-tenant mode has
  // nothing to show (lib/tenancy): the dashboard instead, before any of it is
  // drawn. ⚠ Only once the server has answered - a capabilities fetch that
  // failed decides nothing, and the server refuses what it must anyway.
  if (to.meta.tenancy === true) {
    const caps = useCapabilitiesStore();
    if (!caps.loaded) await caps.fetch();
    if (caps.loaded && !tenancyOn(caps.data)) return { name: 'dashboard', replace: true };
  }

  if (to.meta.requiresAdmin && !auth.isAdmin) {
    if (!onUserBase()) {
      // ⚠ A real navigation, not a router redirect. vue-router prefixes every
      // push with the base it booted on, so `return { name: 'home' }` from
      // an /admin/ document lands the user on /admin/home — the exact kind of
      // URL GitHub #14 is about. Reloading is safe for the flows that cross
      // this line: a desktop pairing is stashed in sessionStorage a few lines
      // up and sessionStorage survives a same-tab navigation (measured), and
      // the explorer's remembered folder lives in localStorage.
      window.location.replace(userDoor());
      return false;
    }
    return { name: 'home' };
  }

  return true;
});

// The tab used to read "filex Admin" on every route — see lib/documentTitle.
router.afterEach((to) => {
  applyDocumentTitle(to);
});

export default router;
