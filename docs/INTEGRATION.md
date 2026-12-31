# filex - embedding / integration handoff

Simple guide for embedding the filex file manager into a host app (Vue, React,
or plain HTML). The explorer is one component; you point it at a filex backend
and pass an auth token. Everything else (uploads, preview, share, move, delete,
trash, convert) is built in.

## 1. Pick a wrapper

| Host app | Package | Component | Stylesheet |
|----------|---------|-----------|------------|
| Plain HTML / any framework | `@brftech/filex` (web component) | `<filex-explorer>` | none - the bundle injects it |
| React 18/19 | `@brftech/filex-react` | `<FileManager>` | none - same bundle, same injection |
| Vue 3 | `@brftech/filex-core` | `FileExplorer` | `import '@brftech/filex-core/style.css'` |

All three render the **same** explorer - they differ only in how you mount it.

None of them is an `<iframe>`: the explorer runs in your page. Showing filex's
own pages inside a frame instead (a home dashboard's tile) is refused by the
browser unless the dashboard's origin is in `FILEX_FRAME_ANCESTORS` - see
[CONFIGURATION.md → Security headers and framing](CONFIGURATION.md#security-headers-and-framing);
signing in with SSO there opens a window of its own
([SSO.md → Signing in inside a frame](SSO.md#signing-in-inside-a-frame)).

**Apps with an interface of their own open in a frame INSIDE your page.** An
app may bring its own HTML/JS interface ([APP-PLUGINS.md → An app's own
interface](APP-PLUGINS.md#an-apps-own-interface)); the explorer draws it in a
sandboxed `<iframe>` it creates in your page, served from filex's
`/_appui/…` (or from `FILEX_APP_UI_ORIGIN` when interfaces have an origin of
their own). Two things follow for the page that embeds the explorer:

- A `frame-src` in **your** page's Content-Security-Policy must allow that
  origin (filex's, or the interface origin) - otherwise the interface is
  refused. The same holds for the ONLYOFFICE editor: with
  `FILEX_ONLYOFFICE_FRAME_ORIGIN` it opens in a frame on the Document Server's
  own origin, so your `frame-src` must allow that origin (and nothing of the
  Document Server's runs in your page); with only an interface origin, in a
  frame there
  ([ONLYOFFICE.md → The editor in a frame of its own](ONLYOFFICE.md#the-editor-in-a-frame-of-its-own));
  with neither, its `api.js` is a script in your page and its editor a frame
  of the Document Server's, so your policy must allow that server as a
  `script-src` and a `frame-src`.
- ⚠ Give your page a `frame-src` at all. It is what stops an interface from
  navigating its own frame away - to its author's server, or to a document
  of its own making where filex's WebRTC countermeasure never ran (measured:
  without the host page's `frame-src`, Firefox and WebKit followed both).
  filex's own pages send one; on your page it is yours to send. List only
  what your page really frames: filex's origin (or the interface origin),
  never `data:` or `blob:`.
- **An app that prints** (`ui.print`, 0.55) prints from filex's print page
  (`/_print/`, on filex's own origin), which the explorer frames in your
  page above the interface - so your `frame-src` must allow filex's origin
  even when interfaces have an origin of their own. That page says itself
  who may frame it: filex, the desktop app and the origins
  of the server's `FILEX_FRAME_ANCESTORS`. So **list your site there** for
  its apps to print; otherwise the browser refuses the page and the app is
  told printing is `unavailable`
  ([CONFIGURATION.md → Security headers and framing](CONFIGURATION.md#security-headers-and-framing)).
- **An app that takes pictures** (`ui.camera`, 0.75) uses the camera through
  your page, where the explorer is: the page needs https, no
  `Permissions-Policy` that shuts the camera (`camera=()`), and, when it is in
  a frame itself, `allow="camera"` on that frame. Otherwise the app is told the
  camera is `unavailable` and can offer a file instead.
- **The built-in PDF viewer** shows a PDF in an `<object>` from your
  `apiBase` (`…/api/files/pdf/<name>?path=` on a server that says
  `pdf_preview`, 0.57.4; the manager's preview URL before). Chrome checks
  that `<object>` against your page's `frame-src`, so allow the origin your
  `apiBase` is on - your own origin when a proxy carries it - or the viewer
  shows its "open in a new tab" fallback instead of the document.

⚠ The stylesheet column is not a detail: the look is one global sheet plus the
`--fe-*` tokens on it, and only the Vue wrapper imports it by hand. The web
component carries the same bytes *inside its JavaScript* and appends them to
`<head>` on first mount, and the React adapter wraps that web component - so a
React host imports no CSS and is not missing anything. `style.css` is also
published by both `@brftech/filex-core` and `@brftech/filex` for a host that
would rather serve the file itself.

Working end-to-end examples live in [`demo/`](../demo): `index.html` (vanilla),
`vue.html`, `react.html`. They load from CDN (no build step) - open one and
point it at a backend to see the exact wiring.

## 2. The config object (identical for all three)

```ts
const config = {
  // Backend origin. Either apiBase (we derive /api/files/... from it) …
  apiBase: 'https://files.example.com',
  // …or set explicit endpoints if your routes differ (optional).
  // endpoint: 'https://files.example.com/api/files/manager',

  auth: { kind: 'bearer', token: '<JWT or API token>' },
  //   or { kind: 'csrf', csrf: '<token>' }  for cookie-session hosts
  //   or { kind: 'none' }                    for an open/dev backend

  locale: 'tr',            // 'tr' | 'en' | any language a pack adds; in an embed,
                           // a default below the visitor's own (see Language)
  theme: 'auto',           // 'light' | 'dark' | 'auto'
  // The signed-in person's display name, else their username - never their
  // e-mail. An app's interface is told it (`session.user.name`): the office
  // editor writes it as the author of comments and tracked changes. Left
  // out, every edit is signed "filex".
  userName: 'Alice Example',
  // A "drives" root listing every storage. Left out, it is on whenever nothing
  // names a storage (no `defaultAdapter`, no `rootPath`), and with one storage
  // the explorer opens that storage. Leave `storages` out as well and the
  // explorer asks the server which storages this person may see, before its
  // first listing and again on Refresh (since 0.70; before 0.70 it mirrored
  // only the list it was handed, and an empty "/" made no request at all).
  multiStorageRoot: true,
  // ⚠ Fill in `uid` wherever you know it. A storage's NAME is editable - that
  // is what a name is for - so it is not a stable address, which is why every
  // protocol also accepts the uid as a path's first segment. Anything keyed on
  // a storage for the long term prefers it: per-folder view memory does, so a
  // renamed storage keeps its folders' remembered views instead of losing them.
  // Absent = the name is used, and a rename costs the memory once.
  storages: [
    { name: 'docs', uid: '0f0a8d6e-1c3f-4f2a-9a4e-6a1b2c3d4e5f' },
    { name: 'media', label: 'Media', readOnly: true },
  ],
  trashVisible: true,      // show the Trash entry (list + restore)

  // Per-folder view memory (view mode + sort), Windows-Explorer style.
  // Default ON - this flag says the feature is AVAILABLE to the person, who
  // then turns the memory itself on in their own settings (default off there).
  // The opt-out is for embeds: a filex in a two-inch panel has one shape it
  // wants and no room to argue with a gallery view arriving from the person's
  // main window. State lives in a server-side per-user document, not
  // localStorage, so it follows them across browsers and never leaks between
  // two accounts looking at the same folder.
  // ⚠ Column widths are NOT covered by this flag - they are a global
  // preference about the reader's screen, not about the folder.
  rememberFolderView: true,

  // Navigation panel, in the order it draws: the primary "+ New" menu (upload
  // files · new folder · new document · request files), the destinations
  // Home · Shared with me · Recent · Starred · Trash (plus "My files" when the
  // caller reaches at most one storage - with several there is a drives root
  // to go back to instead), the tags in use, the storages this caller can
  // reach (in the person's own order - they drag a row or use its menu, and
  // it is kept on their account - else in `storages[].sortOrder`, the
  // administrator's order, else in the order of `storages`; STORAGE.md →
  // Ordering storages), an "Apps" section when an installed app has a home screen
  // (docs/APP-PLUGINS.md), then "Connections" + "API keys".
  // ON by default on every surface. The viewer collapses it to a 56px
  // icon rail from the control at the FAR LEFT OF THE TOP BAR - above the
  // panel, not inside it, so it is still there when the panel is a rail - and
  // that choice is remembered per browser. Below 560px it is a drawer over the
  // listing rather than a column, and the drawer keeps a dismiss of its own.
  // ⚠ `rootPath` flips the default to off - a confined embed has no storage
  // list, and its views would name files outside the folder you confined it to.
  sideNav: true,

  // The panel's "Connections" (WebDAV · SFTP · FTPS · S3 · NFS · filex
  // mount guides, built from THIS deployment) and "API keys" (mint/revoke the
  // token three of those protocols sign in with). Default on, except under
  // `uiProfile: 'simple'` where it is off.
  // ⚠ Never gated on role: the backend already decides what a caller sees, and
  // /api/tokens caps every scope against the caller's own role and grants - and,
  // since v0.43.0, against the CALLING CREDENTIAL too: a token cannot mint one
  // wider than itself (`403 token_ceiling`). A browser session has no ceiling.
  connections: true,

  // Is a PERSON behind this explorer, or an integration?
  // 'app' drops the surfaces that belong to one identity - API keys, Recent,
  // Starred, Shared with me - and keeps Upload, the storages, Trash and
  // "Connections". Read from GET /api/files/capabilities (`caller_kind`)
  // when you omit it; set it only to answer before that request lands.
  // ⚠ Proxying with one shared token (below) is exactly the 'app' case.
  callerKind: 'app',

  // What the signed-in account may do (filex roles and per-user permissions,
  // docs/PERMISSIONS.md). LEAVE IT OUT: the explorer then reads
  // GET /api/auth/me itself (derived from apiBase like every other endpoint,
  // so it travels through your proxy too) and hides the actions the account's
  // role refuses - Delete, Rename, Share… - exactly as the web app does. Pass
  // it only if the host already holds the answer. An administrator is not
  // narrowed, and an answer without permissions changes nothing: every action
  // stays and the server decides. `permissionsByFolder` names the permissions
  // whose answer differs by folder; the explorer asks the server about the
  // selected paths before offering those. `me` overrides the endpoint.
  // permissions: ['files.download', 'files.create', 'share.links'],
  // permissionsByFolder: ['files.delete'],
  // me: '/api/auth/me',

  // How a MOUSE opens an item. 'double' (default) - a single click selects, a
  // double click opens (Enter opens the selection). 'single' - the first click
  // opens. ⚠ TOUCH is not governed by this: a tap always opens (there is no
  // hover-to-select), and the checkbox always selects, in either mode. A
  // per-viewer preference; the web and desktop apps expose it as User settings →
  // Preferences → This device → Open files with. Leave it out to take the
  // server's default (`default_open_trigger`), else 'double'.
  openTrigger: 'double',

  // Hand the OPEN of a file to the HOST. When true, opening a file emits the
  // `file-opened` event and the explorer does NOT mount its in-page preview -
  // the host decides what to do with it. Directories still navigate inline,
  // Space quick-look still peeks, and an E2E-encrypted file keeps the in-page
  // decrypted preview. Default false. The desktop app sets it to open each
  // document in its own window.
  openInHost: false,

  // The product mark at the far left of the top bar, beside the navigation
  // panel's collapse control. Both halves optional; neither renders nothing.
  //   name    - wordmark text, printed verbatim, never translated
  //   markUrl - the glyph, as an <img src>: a path, a URL, or a data: URI
  // ⚠⚠ Use this rather than the `#brand` slot in a WEB COMPONENT. A slot
  // cannot be filled in `<filex-explorer>` at all - measured: a
  // `<span slot="brand">` inside the element is discarded, and the element's
  // `setup` sees no slots, with or without a shadow root. Vue projects light
  // DOM into a custom element only through a native `<slot>` inside a shadow
  // root, and this element is deliberately light-DOM so the one global
  // stylesheet reaches it. A host mounting the Vue SFC can use either; the
  // slot wins when it is filled.
  brand: { name: 'filex', markUrl: '/logo.svg' },

  // How much of the explorer to put on screen. A REDUCTION, and only that.
  // 'standard' (default) - everything: tab strip, split pane, list/grid/gallery.
  // 'simple'             - one pane, one folder, list/grid, no tab strip, no
  //                        split, Connections off. Nothing is removed from the
  //                        build; this is a preset for people who do not want a
  //                        power tool.
  // Two values, and no third. ⚠ Anything else resolves to 'standard' and logs
  // one console line naming it - the 'drive' profile was REMOVED after v0.40.0,
  // so pass 'simple' if that is what you were asking for.
  // ⚠⚠ It does NOT decide the look. The shell - one "+ New" menu, one search
  // field in the header with its ⌘K/Ctrl+K chip, the Type/Owner/Modified/Size
  // filter row, Folders and Files as sections in grid view (replaced by date
  // headings while the listing is sorted by Modified), Details/Activity in the
  // info panel, the storage line under the navigation, and the Home view - used
  // to be gated behind a profile. It is the default now, in the admin app, the
  // desktop app and every embed, with no string passed.
  uiProfile: 'simple',
};
```

### Size and frame

By default the explorer is a framed box: a border, rounded corners, as tall as
the element you put it in and at least 420 px, or the window's height where
that is less (a phone on its side). Give the element a height.

Where the explorer IS the page - a phone app, a full-window embed - set `fill`:

```html
<filex-explorer api-base="https://files.example.com" fill style="display:block;height:100dvh"></filex-explorer>
```

It then has no border, no rounded corners and no minimum height, and takes
exactly the element's box.

**Bars of your own in the same light.** `theme: 'auto'` follows the device,
also when it changes while the explorer is open, and a person can pick light or
dark in the explorer. `theme-change` says what it came to, so your page does
not work it out a second time:

```js
el.addEventListener('theme-change', (e) => {
  document.documentElement.classList.toggle('dark', e.detail[0].dark);
});
```

### Connections, from inside the explorer

`ConnectionsPanel` and `TokensPanel` have always been in this package, and
`<filex-connections>` has always been a registerable element - but nothing in
the explorer opened either, so an embedder's users had no path to a protocol
guide or to the API token those guides tell them to use. The navigation panel's
last section is that path: **Connections** opens the guides in an overlay
inside the explorer, **API keys** opens the full self-service key manager
(scopes, folder confinement, expiry). Both are `config.connections`.

⚠ **If you proxy with one shared API token, API keys is not shown** and neither
are Recent / Starred / Shared with me. That token is `kind: "app"`
([docs/MCP.md](MCP.md#token-kinds---user-vs-app)), every visitor authenticates as
its owner, and "your keys" would have meant the credential your embed itself
runs on. "Connections" stays - mount instructions belong to nobody in
particular, and your users may still need them - but the credential forms
*inside* it (S3 access keys, SSH keys, NFS exports) are replaced by a line
saying this session cannot mint them, because those are bound to a person too.
Your users read the guide and get their key from you.

`<filex-connections>` still earns its own registration: a host that wants the
connections surface on a page of its own - a settings tab, an onboarding step -
mounts the element (or the `ConnectionsPanel` SFC) without an explorer around
it. What changed is that it is no longer the *only* way in.

### Starring and tags

Starring is an **action**, not a read-out. `Star` / `Unstar` sits beside `Tags…`
in the context menu of every view - list, grid, gallery and the split pane - it
follows a multi-selection, and `S` does the same from the keyboard (remappable
like every other shortcut). Grid and gallery cards additionally carry a star
chip in the corner: it appears on hover or keyboard focus, and stays painted
once the file is starred, so the Starred view's contents are visible without
hovering every tile. All of it is the one `StarButton` component over the one
`POST /api/files/manager/star` call - there is no second starring path to drift.

The panel's **Tags** section lists every tag the person can see (`GET
/api/files/manager/tags/all`) and opens one as a listing of the files carrying
it (`GET /api/files/manager/tagged`). Since v0.43.0 tags are **personal** (the
person's own, like a star) or **team** (everyone in the tenant who can see the
file) - see [Tags - personal and team](SEARCH.md#tags---personal-and-team).
Notes for embedders:

- The section is two groups, **Personal** then **Team**, each under its kind's
  name and glyph (`TagKindIcon`, exported), and every tag chip on a file, every
  pick in the advanced search and the tag view's crumb carry the same glyph and
  the kind in words. A tag on screen always says who can see it.
- `TagPicker` asks who sees a new tag (personal by default) and offers "team"
  only where the server says the person may change team tags
  (`can_edit_team`); for a viewer it stays visible, disabled, with the reason.
  Its `change` event still sends the names first, then the `{name, kind}`
  items; `open` sends the name, then the kind.
- The list is fetched **after** the first folder listing, not during mount, and
  is cached module-wide for a minute with in-flight de-duplication: several
  explorers on one page cost one query, and navigation costs none. Editing a
  node's tags drops the cache immediately.
- The first eight tags are shown with a "Show N more"; on the 56px icon rail the
  section collapses to a single **Tags** button that opens the panel, because a
  rail of identical tag glyphs names nothing.
- A tag view is a virtual listing like Starred: it parks a sentinel in the
  path, so it is deep-linkable, and every surface that renders a path segment -
  tab strip, breadcrumb, details panel - shows `#invoices`. The sentinel names
  the kind: `.mytag~invoices` (personal, crumb `#invoices · Personal`),
  `.teamtag~invoices` (team), and the pre-v0.43 `.tag~invoices`, which keeps
  working and lists **both** kinds. A hash naming a tag that no longer exists
  opens that tag's empty state, never an error.
- ⚠ Reloading on any virtual view's hash (`#.trash`, `#.starred`, `#.recent`,
  `#.shared`, `#.tag~…`) opens the **view**. Those hashes used to be handed to
  the ordinary folder load, which answered "folder not found" for a trash that
  was simply empty.

### Keyboard shortcuts, and the keys the menus print

Every verb the explorer has is one entry in a registry: an id, a default
combination, a label. The right-click menu and the toolbar tooltips print the
current combination beside the verb, so a user learns the key where they are
already looking rather than by opening a cheat sheet on their own initiative.

Nothing needs configuring for that. What an embedder can rely on:

- the user remaps anything from **Shortcut settings** (the "⋯" menu, or the
  `?` sheet's *Customize*). Overrides live in `localStorage` under
  `filex.shortcuts` as `{ "<actionId>": "<combo>" }` - per browser, never sent
  to the server.
- an action can be left **unbound** (`""`), and a verb with no key prints none
  rather than an empty key cap.
- combinations the browser takes before the page sees them - `Ctrl+W`,
  `Ctrl+T`, `Ctrl+Tab`, `F12` and friends - are refused with a reason. The tab
  actions ship on exactly those, so their rows are badged *Desktop app only*:
  they fire in the desktop app and in an installed PWA, not in a browser tab.
- if your own UI names a key, read it rather than typing it:

```ts
import { shortcutHint, eventMatchesShortcut } from '@brftech/filex-core';

shortcutHint('palette');             // 'Ctrl+K', '⌘+K' on a Mac, or the user's own
eventMatchesShortcut(ev, 'palette'); // true when THIS event fires that action
```

`docs/API.md` has the full list; `SHORTCUT_ACTIONS` is the source of truth.

### Menus that hold still

Some rows of a file's or folder's right-click menu depend on an answer from
the server: *Encrypt with E2EE…* asks `POST /api/files/e2e/allowed` for that
path, a role with per-folder permissions asks `POST /api/files/manager
?action=allowed`, and the desktop app asks its keep state. Until 0.53 the menu
opened first and drew those rows when their answer landed, pushing the rows
below them down while the person was aiming (a click pressed on *Tags* could be
released on *Star*).

Since 0.54 the answers are there **before** the menu is opened, so a menu
waits on nothing:

- **Asked when a folder is listed.** Every row's questions go out at once, one
  batched request per question (both endpoints take up to 1 000 paths), for
  the folder itself (New folder, Upload) and its first 500 rows. A menu on a
  row reads the answer it already has.
- **Remembered per person and storage.** The answers are kept in the
  browser's `localStorage` under `filex.menuAnswers.v1|…` - one key per person
  (server, account, tenant and the root the explorer is confined to, hashed)
  and storage, versioned and bounded (1 500 paths per storage, six storages per
  person, about 190 000 characters per key, seven days), dropped least recently
  used first. Where `localStorage` is not available or refuses (a private
  window, blocked site data, a full quota) they live in memory for the page. A
  sign-out forgets every key (`forgetPersonalPrefs`, which the web app calls;
  the desktop app calls `clearMenuAnswers` on its own sign-out; a host with a
  sign-out of its own imports `clearMenuAnswers` from `@brftech/filex` or
  `@brftech/filex-core`).
- **Hot and cold.** Around the folder being viewed - the storage's root and its
  first level, the parent's level, the folder's own level and the level below
  it - the remembered answers are the *hot* tier: asked again whenever they are
  stale. Everything else is *cold*: shown as it was last answered, asked again
  when it becomes hot.
- **Kept fresh by the live socket.** The server sends `access.changed` when a
  grant, a role, a group, a permission rule, the encryption policy or an
  approval changes - to the people it can concern, a tenant's change to that
  tenant's sockets only ([REALTIME.md](REALTIME.md#when-access-changes)); the explorer
  marks every answer stale, lists the folder again and asks the hot tier again.
  A socket that was down asks again when it is back. Without a live socket
  every listing asks again (in the background - the menu still opens on the
  answers it has). An answer also ages out after 30 seconds.
- **Only when nothing is known.** The one menu that still waits is a
  right-click faster than the folder's own questions came back, on a row the
  browser has never heard about: it waits at most **40 ms**, and an answer
  slower than that adds its row at the end of the open menu.

The answers only shape the menu. The server decides every action again, so a
remembered answer that turned out wrong costs a refused click, never an action
the person may not take. Nothing below a vault's folder is asked or kept: a
vault's rows are asked about as the vault folder.

Every menu built on the core `ContextMenu` - the explorer's, the selection
bar's "⋯", the side panel's, a table's row actions (`RowActions`) - also holds
its rows while it is open. A row whose answer comes later is added at the end,
behind a divider. A row that stops being offered keeps its place, greyed, and
cannot be picked. A late row near the bottom of the window makes the menu
scroll inside itself instead of moving, and a bottom sheet keeps the height it
opened with. The next opening draws the menu in its own order again. Nothing
needs configuring: a host that changes `actions` while its menu is open gets
the same behaviour.

### Language

An embed speaks the first of these that gives an answer:

1. the language picked **in this browser** - the explorer's **⋯ → Language**,
   kept in `localStorage` (`filex.embed.locale`) and sent nowhere;
2. the account's language, when a person is behind the credential
   (`callerKind` `user`: a session cookie or the person's own API token);
3. the browser's languages (`navigator.languages`), the first one this server
   offers - English, Turkish or a language pack's;
4. `config.locale`;
5. English.

So `config.locale` is a default for the visitors whose browser asks for nothing
the server offers: set it to `tr` and a reader whose browser asks for English
still reads English. The explorer loads the server's list of languages
(`GET /api/public/branding`) when it mounts, once per page and for at most ten
seconds; a host that already called `loadLocales` from `@brftech/filex` costs no
second request.

In ⋯ → Language the first row clears this browser's pick and names what the
embed falls back to - *Browser language (English)*, or the account's language
in a personal embed whose account has one. In a personal embed (2.) a
language picked there is saved to the account as well, so the person's other
devices and their notifications use it; going back to the first row clears only
this browser's pick. An embed behind an `app` token never reads or writes an
account's language, and no embed writes `config.locale` to an account.

The filex web app and desktop app are not embeds: their language is the
account's, chosen in User settings, and the row is not drawn there. The explorer
tells them apart by what the host wires - `config.accountPrefs` (the desktop
app) or core's `configurePrefs` (the web app); a host that wires neither is an
embed. A host whose `account.settings` carries a `language` row of its own does
not get the ⋯ row either.

### Themes

A theme is a map of `--fe-*` custom properties in a light and a dark variant,
not a second stylesheet - picking one is independent of light/dark mode, which
keeps deciding which variant is active. Eight ship (Default, Night blue,
Forest, Amber, Lilac, High contrast, Soft gray and Terminal green), and a host
that wants its own look sets the same tokens on any scope above the explorer.
Every shipped palette clears WCAG 2.1 contrast in both variants, which is a
check in the test suite rather than a claim.

An operator can add **their own** beside those eight on the admin panel's
**Appearance** screen (`/admin/appearance`): named themes with twelve colours
per variant, a corner radius and a font stack, one of which may be made the
instance default. The filex web app reads them from the public
`GET /api/appearance` at boot, so they reach the sign-in page and anonymous
share visitors too - and a signed-out window wears the instance default, never
the palette of whoever last signed in on that browser. A signed-in person's
pick is kept on their **account** (`GET|PUT /api/me/prefs`), not in the
browser. An embed does neither by itself: it offers the built-in eight unless
the host fetches `/api/appearance` and hands the list to `setCustomThemes`, and
a pick made inside it is remembered in that browser.

The two pages strangers see - a **share page** (`/s/`, `/d/`, an app's public
page, the PIN gate) and the **sign-in page** - follow the theme too, and a
theme may define them itself. Five optional colours in each variant do it:
`--fe-ppage-ground-1` and `--fe-ppage-ground-2` (the share page's background,
top to bottom), `--fe-ppage-card` (its card), `--fe-login-ground` and
`--fe-login-card` (the sign-in page's background and card). A theme that sets
them gets exactly those; one that does not gets the pages in its own tones -
the share page's card is its surface and its background is mixed from its
surface and its text, and the sign-in page uses its raised ground and its
surface. The stock theme's own values are the pages as they have always looked.
On **Appearance** they are the "Colors of their own for the share and sign-in
pages" switch; in an exported theme file they are ordinary keys of `light` and
`dark` (`packages/core` exports the list as `PAGE_TOKENS`). The page a browser
without JavaScript gets uses the same values.

The admin panel's own shell wears the theme as well: its text face is
`--fe-font`, the page background `--fe-bg` and the panel's ground
`--fe-bg-elev`, so a theme with a face or a ground of its own reaches the
pages around the explorer, not only the explorer.

#### Operator custom CSS

An operator who wants a look no shipped theme gives can paste a stylesheet in
the admin panel: **Appearance -> Custom CSS** (`/admin/appearance`), stored as
the setting `ui.custom_css` and capped at 64 KB (the page counts the same UTF-8
bytes the server enforces).

> ⚠ **It is off until you switch it on, and that includes an installation that
> already had a sheet.** A second setting, `ui.custom_css_enabled`, gates it;
> absent, or anything other than a true-ish value, means off. There is
> deliberately no grandfathering - the rules below changed underneath existing
> sheets, so continuing to apply one silently would be applying something the
> operator never approved. **Upgrading with a custom stylesheet in use means
> re-enabling it.** The editor moved with it: it used to live under *Settings*.

It is served from `GET /api/me/custom-css`, **behind authentication**, with
`Cache-Control: no-store`, and injected as the text of a single
`<style data-filex-custom>` element appended last in `<head>`. Last is
deliberate: a token override ties on specificity with the declaration it
overrides, so source order is what decides, and the element moves back to the
end whenever a lazily loaded route injects its own CSS.

> ⚠⚠ **It is not on the public `GET /api/branding` payload, and the field is
> gone rather than blanked.** It used to ride that payload, which is the
> pre-session appearance fetch - so the sheet reached anonymous visitors and
> the sign-in form itself. A client still reading `branding.custom_css` now
> finds no such key, on purpose: an old client should fail loudly rather than
> quietly render an unstyled page while somebody believes the feature works.

Things worth knowing before you write one:

- **The `--fe-*` custom properties are the supported surface.** They are listed
  above and in `packages/core/src/styles/variables.css`, and setting them on any
  scope above the explorer - `.fe`, `:root`, one wrapper div - is the whole API.
  A sheet that only assigns tokens keeps working across releases.
- **Class names are not a stable API.** `.fe-row`, `.fe-grid-card` and friends
  are internal markup that moves between releases with no deprecation and no
  changelog entry. Target them if you must, and re-check your sheet on every
  upgrade. That includes the admin panel's own chrome, which is built from
  utility classes rather than `--fe-*` tokens: a token-only sheet restyles the
  file surfaces and leaves the panel's menu and buttons alone.
- **No anonymous surface wears it.** The sign-in page, share pages, the PIN
  gate and an app's public pages are served to people with no session, and the
  endpoint carrying the sheet refuses them - they cannot download it, let alone
  apply it. Those surfaces follow the instance **theme** instead, which is a
  token set and so cannot hide a control or repaint a sign-in form.
- **It cannot reach the screen that turns it off.** Everything served is
  wrapped in `@scope (:root) to (.fe-css-immune)`, so an operator selector
  cannot match inside a subtree carrying that class - the Appearance panel and
  destructive confirmation dialogs do. On top of that, the Appearance route
  takes the `<style>` element out of the document while it is open, which is
  the guard that survives `:root { display: none }`: scoping decides what a
  rule *matches* and cannot un-apply an inherited or ancestor-level property.
  An engine with no `@scope` support drops the block outright, so the sheet
  simply does nothing - a plain-looking panel rather than an unguarded one.
- **It cannot phone home.** `@import` is stripped outright, and every `url()`
  and `image-set()` that is not a `data:` URI or a same-document `#fragment` is
  rewritten to an inert `url("data:,")`. That closes the CSS exfiltration
  classic - an attribute selector plus a background image reporting which page
  or which filename a viewer is on - because after the pass the sheet has no
  way left to originate a request. Top-level `@font-face` and `@keyframes` are
  hoisted outside the scope wrapper, since both define a *name* rather than
  matching elements; that is safe only because the `url()` pass has already
  run. The Appearance screen names whatever it removed, instead of silently
  serving something other than what you typed.
- **A change reaches other browsers on their next load.** The response is
  `no-store`, so there is no cache window to wait out: this is the setting an
  operator turns off in a hurry, and a sheet still sitting in a shared cache
  after the switch was flipped is the exact failure the switch exists to end.
  The admin who saves sees it immediately - the Appearance page applies its own
  save without waiting for a reload.
- **It applies to everyone signed in to the installation** - it is one
  instance-wide row, not a per-user preference and not a per-tenant one. In
  multi-tenant mode only the supertenant may write it; a tenant admin's write
  is refused, the way every other instance-wide setting is. Clearing the box
  removes the element entirely.

The value is CSS and is only ever assigned as a style element's text, so it
cannot introduce markup; the server additionally refuses a sheet containing
`</style`, which no stylesheet needs. Embedded web-component and React hosts
are NOT styled by this setting - their page is yours, so set the same tokens
there directly.

### The navigation panel and the simple profile

Both are ordinary `config` keys, so all three wrappers set them the same way -
and the web component additionally exposes them as attributes for host pages
that never touch JavaScript:

```vue
<!-- Vue -->
<FileExplorer :config="{ ...config, sideNav: true, connections: true, uiProfile: 'simple' }" />
```

```tsx
// React
<FileManager config={{ ...config, sideNav: true, connections: true, uiProfile: 'simple' }} />
```

```html
<!-- Web component: attributes, or the same keys on the config property -->
<filex-explorer sidenav connections ui-profile="simple"></filex-explorer>
```

Boolean attributes follow the DOM convention: `sidenav` (present) and
`sidenav="true"` are true, `sidenav="false"` is false, and leaving the attribute
off keeps the default rather than forcing `false`. `connections` behaves the
same way - and because its default is derived from `uiProfile`, leaving it off a
`ui-profile="simple"` element means no Connections entries, while adding it is
the whole opt-in.

⚠ The `config` **property wins over an attribute**, key by key. `<filex-explorer
sidenav>` plus `el.config = { sideNav: false }` gives you no panel; the same
element with a `config` that never mentions `sideNav` keeps the attribute's
answer. Do not set the same thing in both places and expect the attribute to
have the last word.

`auth.token` may also be a function returning a fresh token (sync or async) -
use that when the token rotates.

## 3. Embed snippets

### Vanilla / Web Component
```html
<script type="module" src="https://cdn.jsdelivr.net/npm/@brftech/filex/dist/filex.js"></script>
<filex-explorer id="fx" style="display:block;height:100vh"></filex-explorer>
<script type="module">
  const el = document.getElementById('fx');
  el.config = {
    apiBase: 'https://files.example.com',
    auth: { kind: 'bearer', token: TOKEN },
    multiStorageRoot: true, trashVisible: true, locale: 'tr',
    sideNav: true, connections: true, uiProfile: 'simple',
  };
  // ⚠ The payload is e.detail[0]: a custom element's detail is the emit's
  // argument LIST (docs/API.md → Events).
  el.addEventListener('error', (e) => console.error(e.detail[0].message));
  el.addEventListener('file-opened', (e) => console.log(e.detail[0].path));
</script>
```

⚠ **Assign `config` before the module that registers the element loads** - that
is why the `<script src>` above is a plain tag and the assignment happens after
it, and why the npm form below awaits the import *after* setting the property.
Registering the element upgrades and mounts it, and the explorer loads its first
folder on mount. A `config` assigned after that arrives too late for that one
request, which then goes out with no credentials against the default adapter:
the panel and the toolbar render perfectly and the file list says "Could not
load this folder".

```html
<filex-explorer id="fx" api-base="https://files.example.com" sidenav ui-profile="simple">
</filex-explorer>
<script type="module">
  const el = document.getElementById('fx');
  el.config = { auth: { kind: 'bearer', token: TOKEN }, apiBase: 'https://files.example.com' };
  await import('@brftech/filex');   // registers <filex-explorer>
</script>
```
(For npm builds: `import '@brftech/filex';` once registers `<filex-explorer>`.)

### React
```tsx
import { FileManager } from '@brftech/filex-react';

<FileManager
  config={{ apiBase: 'https://files.example.com',
            auth: { kind: 'bearer', token },
            sideNav: true, connections: true, uiProfile: 'simple' }}
  onError={(e) => console.error(e.detail[0].message)}
  onFileOpened={(e) => console.log(e.detail[0].path)}
/>
```
> One import, no separate stylesheet - see the table in section 1. The
> connections panel has no React wrapper: render `<filex-connections>` in JSX
> and set `config` on the ref, the way you would any non-React element.
>
> ⚠ The optional viewer peers (Monaco, Mermaid, epub, xlsx, CodeMirror, …) are
> reached through dynamic imports that are caught, so a build without them
> falls back to the plain viewer - but a bundler still refuses to resolve an
> import it cannot find. If `vite build` stops with `Rollup failed to resolve
> import "monaco-editor"`, either install the ones you want or list them in
> `build.rollupOptions.external`.

### Vue 3
```vue
<script setup>
import { FileExplorer } from '@brftech/filex-core';
import '@brftech/filex-core/style.css';
const config = { apiBase: 'https://files.example.com',
                 auth: { kind: 'bearer', token },
                 sideNav: true, connections: true, uiProfile: 'simple' };
</script>
<template>
  <FileExplorer :config="config" @error="onError" @file-opened="onOpen" />
</template>
```
> Vue note: `@brftech/filex-core` is the source SFC - mount it directly (this IS
> the Vue wrapper). Its rich viewers (Monaco/PDF/3D/…) are **optional peer deps**;
> install only the ones you want, the rest degrade gracefully.

## 4. Events (same names everywhere; React camelCases them)

`error`, `file-opened`, `share-created`, `upload-progress`, `selection-change`,
`navigate` (the folder on screen changed, `{ path }`; forwarded by the element
and React since 0.70).

A change the server refuses (rename, move, copy, paste, duplicate, delete, new
folder, delete permanently) is said by the explorer in a toast **and** emitted
as `error`. If your host answers `error` with its own message, set
`refusalToasts: false` in the config so the reader is not told twice; the event
still fires, and a dialog that is still open keeps showing the words itself
([API → Events](API.md#events-customevent-on-the-element)).

## 4b. Multi-tenant root confinement (lock to a sub-folder)

For multi-tenant hosts (e.g. one explorer per project) you must confine each
caller to its own folder. **Do it server-side - the frontend `rootPath` below is
only cosmetic.** filex enforces confinement on `/api/files` from two sources
(narrowest wins):

1. **Root-scoped API token** (the server-side ceiling). Create a filex API
   token whose `scopes` include `root:<adapter>://<rel>`, e.g.
   `read,write,delete,root:main://projeler/acme`. Proxy `/api/files/*` with it
   as `Authorization: Bearer <token>` (server-side - the browser never sees it).
   Mint it at `POST /api/admin/ai-tokens`, which issues `kind: "app"` by
   default - the right kind here, because this one credential stands in for
   every visitor. ⚠ Confinement and kind are independent: a `root:` scope does
   not make a token an app, and an app token is not confined unless you say so.
   ⚠⚠ Pass a **non-admin** `user_id`. Omitted, the token is bound to the admin
   minting it - and the admin panel's own `/api/admin/*` routes are gated on the
   account's role, so a token is only as limited as the account behind it.
2. **`X-Filex-Root` header** (per-request, narrows within the token root). Your
   proxy sets `X-Filex-Root: main://projeler/acme` per request. A stray client
   header can only narrow, never escape the token root.

Any request touching a path outside the root → `403`, however the path is sent:
in the query, in a body under any `Content-Type`, in a multipart field. A root,
empty or absent path snaps to the confined folder, so listings open there. This
covers manager / move / copy / delete / upload / download / share / archive /
trash, the operations queue and its listing, the text editor's save, item
permissions and invitations, comments, encrypted folders, the live socket
(a ticket's, and one opened with the token itself), **Shared with me** (its
rows and the storages it names: only the root's own, and only when a grant
there reaches into the root or covers it), search (both boxes; their
`truncated` flag says "cut" only when the hits inside the root filled the page
or the window), the administrator's thumbnail repair (a run, the list of
files without a thumbnail and the generator counts; of a run outside the
folder only that one is going) and apps: the files an app
runs on, what its screens and jobs are told about the files it keeps state on
(`state_list`), the files a job may name by path (a lock, a notice, a page
link), a folder chosen for an app's result, an app's home page (only on the
root's own storage), and the visitor's screen and the job a visitor starts on
a link the token's job opened (the link records the root). Such a link's
document is judged where it lies now: moved out of the root after the link
was opened, the visitor's screen is not handed it and the visitor's submit is
refused (`403 no_access`). Outside the root a folder or a storage
answers the same `403` whether or not it exists, and the operations queue
answers it byte for byte as the JSON body is answered, whatever the
`Content-Type`. A path is inside the root
only when it is inside with `\` read as a separator too, the same on every
host (a Windows host's storage reads it as one).

A confined call's body is read as JSON whatever its `Content-Type`, as the
handlers read it: when its first value is an object, every path in it is held
to the root before any handler runs, and a path outside answers that same
`403`. An object that does not parse answers `400 {"error":"bad json"}`, and
one larger than 8 MiB `413 {"error":"request body too large"}` - neither is
passed on, since the keys this layer cannot read it cannot hold. The bytes of
a file pass untouched, at any size and under any label: a staged upload's part
(`PUT /api/files/upload/{id}`), an app interface's save
(`PUT /api/files/plugins/ui/{plugin}/{view}/save`) and a multipart form. (Up to
0.52 only a body labelled JSON was read, cut at 8 MiB and re-encoded - a
`.json` file saved through one of those two routes with a JSON label was stored
re-ordered, or cut.)

⚠ The token's **verbs** bound the embed too: a token with `read` alone gives a
read-only explorer (uploads, renames and moves answer `403 token missing scope:
write`, deletes `…: delete`), and one without `write` opens documents
read-only in the editor. Give the proxy's token the verbs the embed is meant to
have - `read,write,delete` for a full file manager
([RBAC.md → API tokens](RBAC.md#api-tokens-verbs-on-every-surface)) - and
`comments:rw` if its people comment: since 0.53 `write` does not include it,
and a token without it reads comments only
([RBAC.md → Permissions with a level](RBAC.md#permissions-with-a-level-comments)).
An existing token gets it with `PATCH /api/admin/ai-tokens/{id}`
`{"permissions": {"comments": "rw"}}`.

Recommended: one root-scoped token **per tenant/folder** (or a single service
token + a per-request `X-Filex-Root`), injected by your proxy.

**Frontend `rootPath` (clean UX, optional):** set `config.rootPath:
'main://projeler/acme'` so the explorer opens there, hides the drives root, and
can't navigate above it. This is presentation only - keep the backend
confinement above regardless.

## 4c. Recommended production pattern - host-proxied + confined

The robust, secure way to embed filex (any host app - a project workspace, a
customer portal, a per-team drive). The browser only ever talks to YOUR app;
your app proxies to filex and owns auth + confinement, so it can never be
bypassed from the client.

```
Browser ── /your/files/* ──▶  Your app (proxy)  ── /api/files/* ──▶  filex
   (your session, no                │ injects, server-side:
    filex creds at all)             │   Authorization: Bearer <filex token>
                                     │   X-Filex-Root: main://<tenant-root>
                                     │ strips any client-sent Authorization
                                     │   and X-Filex-Root (never trust them)
```

1. **Vendor the web component** (no build): copy `packages/webcomponent/dist/`
   into your app's assets and load `filex.js`. Or `import '@brftech/filex'`.
2. **Add a proxy route** in your backend, `"/your/files/*" → "<filex>/api/files/*"`.
   ⚠ **And one for `/api/ws`**, or the embed has no live updates: the ticket is
   minted under `/api/files/ws-ticket`, which that rule covers, but the socket
   itself is at a *different* prefix. See the note under step 4.
   On every request it MUST:
   - add the filex auth (a Bearer API token - ideally root-scoped per §4b, or a
     filex session) so the browser never holds filex credentials;
   - add `X-Filex-Root: <adapter>://<tenant-root>` for the current tenant;
   - **strip** any incoming `Authorization` / `X-Filex-Root` from the browser.
3. **Mount the component** against the proxy:
   ```js
   el.config = {
     apiBase: '/your/files',          // your proxy, NOT filex directly
     auth: { kind: 'none' },          // auth is injected by the proxy
     rootPath: 'main://projeler/acme',// clean UI floor (cosmetic)
     locale: 'tr', theme: 'auto',
   };
   ```
4. **Verify isolation:** while scoped to tenant A, a request for tenant B's path
   must return `403`. Because the browser can't set the token or the header
   (the proxy controls both), a tenant cannot reach another's files - even by
   crafting requests by hand.

⚠⚠ **Live updates need one more route than this pattern gives them.**
`POST /api/files/ws-ticket` is proxied by the rule above and returns an
**absolute** `ws_url`, derived from filex's own public origin (the tenant's
host in multi-tenant mode). Two things follow:

- the browser is told to open `wss://<filex host>/api/ws`, which in a
  proxy-only deployment it cannot reach - the embed then falls back to
  re-listing every 12 s, silently, and looks merely sluggish rather than
  broken;
- `/api/ws` is not under `/api/files/`, so `"/your/files/*"` never matched it
  in the first place.

Proxy `/api/ws` alongside the files route, pass the WebSocket upgrade and the
`Host` header through, and set filex's `FILEX_PUBLIC_URL` (or the tenant's
host) to the origin the *browser* uses, so the `ws_url` it hands back points at
your proxy. The contract itself - frames, coalescing, the ceiling your own
debounce needs - is in [REALTIME.md](REALTIME.md).

Pick the confinement strength in §4b: the `X-Filex-Root` header alone is enough
when filex is reachable ONLY through your proxy; a root-scoped token adds
defense-in-depth (the token itself can't escape its folder).

The **AI assistant** ([AI-ASSISTANT.md](AI-ASSISTANT.md)) lives under
`/api/files/assistant`, so the files rule already carries it; its replies are
server-sent events, so the proxy must not buffer that route. The explorer draws
its button only when the server says so (`GET /api/capabilities` →
`assistant.button`), and the server never says so for an **app** token: the
assistant works as a person, and an app's shared token has none behind it. A
proxy that injects a person's own `user` token gives that person the
assistant, inside the same root.


## 4d. Dragging files out (host hook)

Dragging a **single file** out of the explorer onto the desktop works in any
Chromium browser with no host involvement: the component puts a `DownloadURL`
on the drag and the browser downloads it where it was dropped. The browser's
download stack sends cookies but no `Authorization` header, so the URL depends
on the credential:

- **`auth: {kind: 'none' | 'csrf'}` or a cookie session** - the plain download
  URL, through `apiBase` like every other call (so a host proxy that covers
  `/api/files/*` covers it too).
- **A bearer token** - a short-lived, single-use link the server mints for that
  one file (`POST …/archive/download {"mode":"file"}` → `/z/<ticket>` under the
  API base, path included - see
  [Serving filex under a sub-path](#serving-filex-under-a-sub-path);
  [API.md](API.md#a-single-file-the-drag-out-link)).
  The component asks for it while the pointer rests on the row, because
  `dragstart` cannot wait for the network; a drag that beats it carries
  nothing rather than a URL that would `401`. Against a server older than this
  mode the drag is not offered, as before.

For a folder or multiple selected files, both kinds of browser session use
a [ZIP link](API.md#dragging-a-folder-or-selection). A host proxy must route
both the archive request and the resulting `/z/<ticket>` download under the
same base path. The browser receives one ZIP.

A host that CAN hand the OS real paths (the desktop app) supplies `dragOut`, and
a selection then drops as real files, whatever the program under the pointer:

```ts
config.dragOut = {
  // Make local copies. Called as a drag begins, and for small selections as
  // soon as they are selected. The ordinary HTML5 drag keeps running in the
  // meantime, so an internal move never waits for a download.
  prepare: (items) => shell.prepare(items),   // → { ready: boolean, error?: string }
  // Begin the OS drag, now or after a short wait for the files. A native drag
  // replaces the HTML5 one and cannot be undone mid-gesture. `items` carry
  // `size` and `modified` when the listing has them. A host that prepares what
  // it could not hand over itself answers with a value; answering nothing makes
  // the explorer call `prepare`.
  start: (items) => shell.start(items),
  // Optional. The button came up while `start` was still at work: do not begin
  // the OS drag any more, whatever `start` is doing by then.
  release: () => shell.release(),
  // Optional. The drag ended inside the explorer (an internal move): stop
  // waiting for a drop somewhere else.
  cancel: () => shell.cancel(),
  // What the shell is doing, before the drag and after a drop it fills in:
  //   { done, total, name?, dropped?, finished?, error?, files?, bytes?, size?, ready?,
  //     incomplete?, locked?, offline? }
  onProgress: (cb) => shell.onProgress(cb),
  // Optional. Stop filling in a drop that has landed; the explorer offers
  // "Stop" only when this is supplied.
  stop: () => shell.stop(),
  // Optional (0.69). Run a drop that failed or was stopped again; the
  // operations center offers "Retry" on its Drag out row only when supplied.
  retry: () => shell.retry(),
};
```

Since 0.69 the explorer's operations center shows this progress as a *Drag
out* row, and the desktop sync reported through `desktopSync.status` as a
*Sync* row; `desktopSync.cancel` and `desktopSync.retry`, when the host
supplies them, are that row's Cancel and Retry. An error the engine already
had when the explorer first looked is not shown again as new.

**Without the server.** A host that keeps folders on the computer can give two
more hooks in `desktopSync`. The explorer asks them only when the server does
not answer (no connection, or a proxy's 502-504 and 520-530 without a message
of filex); a refusal of the server is never replaced.

```js
// What this computer has of a folder:
//   { kind: 'here', whole, items: [{ path, basename, type, size, modified, here, encrypted? }] }
//   { kind: 'encrypted' }   inside an end-to-end encrypted folder
//   { kind: 'not_here' }
// `whole`: all of the folder is kept. `here: false`: only the name is.
offline: (remote) => shell.offlineList(remote),
// Open such a file in the computer's own program. Answers 'opened', 'shown'
// (in its folder: a kind that could run something), 'encrypted', 'not_here' or
// 'failed'.
openOffline: (remote) => shell.offlineOpen(remote),
// Optional. The server answers again. `at` is the folder on screen ('' for the
// list of storages, '.home' for Home). Called when nothing runs and nothing is open in the
// explorer, so a host may mount it anew here. A host that learns by itself that
// the server is back calls `askServer()` on the explorer.
online: (at) => shell.serverIsBack(at),
```

The listing is drawn read only, under a line that says the server is away.

A host that can also change those folders by itself gives two more:

```js
// One change on this computer, sent when the server is back:
//   { op: 'mkdir', path } | { op: 'add', path }   with the File beside it
//   { op: 'move', path, to } | { op: 'remove', path } | { op: 'dismiss', pair, seq? }
// Answers { ok: true } or { ok: false, code }; the explorer has the sentences
// for the codes of `filex sync do` (docs/SYNC.md).
offlineDo: (op, file) => shell.offlineDo(op, file),
// What waits: { items: [{ pair, path, kind, from?, name?, dir, since?, problem?, seq? }], total, paused }.
// `everything` is true while the server is away; else only what the host knows
// without reading the folders. Poke `onChange` when the answer may differ.
offlinePending: (everything) => shell.offlinePending(everything),
```

*New folder*, *Upload*, *Rename*, *Move to…* and *Delete* then stay available in a
folder whose `offline` answer says `whole` and `can_write: true`. Without
`offlineDo` nothing of it is offered.

**Encrypted rows.** `prepare` and `start` are never called for a file of an
end-to-end encrypted folder or a vault, nor for the encrypted folder itself,
wherever the row is listed (its folder, a ⌘K result, Recent, Starred, a tag, a
search): the row says so (`encrypted`, `e2e_root`), the bytes behind it are
ciphertext the OS would save under the file's name, and a vault row's path is
its plaintext name. The single-file `DownloadURL` is withheld the same way. The
drag stays the component's own, so a move onto a folder inside it still works.

**Progress.** `done` / `total` count the dragged items. `dropped` is set once a
drop has landed and the shell is filling it in (a shell that hands the OS
placeholders downloads the real content afterwards), and `files` counts the
files written into it so far, inside folders too - a dragged folder is one
item, so `done` alone says nothing until the whole folder has arrived.
Before a drop, `bytes` and `size` make the held line say a percentage, and
`finished: true` with `ready: true` says the selection can be dragged again, whole.
`finished: true` ends it, with `error` when it did not complete: `'cancelled'`
after a Stop, `'drop_not_found'` when the shell could not find where it was
dropped, one of the codes below, otherwise the shell's own message, shown as it
is. The explorer has words, in the reader's language, for `too_large`,
`too_many_files`, `unreachable`, `no_access`, `gone`, `busy`, `disk_full`,
`not_written`, `failed` and `too_large_to_drag` (`too_large` alone says nothing
before a drop: a shell that fills drops in still takes the file there); the answer of `prepare` takes the same ones. Say
`finished: true` for every preparation that reported progress, also when `start`
got its files in time: the line and the operations center's row stay up until
then. With it, `incomplete` (something of a folder is not in its ZIP), `locked`
(a folder in it is encrypted, and still is) and `offline` (the server gave no
answer and a kept copy went out) are said instead of "finished". While a drop is
being filled in the explorer keeps one line on screen - *Downloading into the
folder you dropped on - 42 files so far…* - and replaces it with the end. Report
at a pace a person can read: the desktop app sends at most four reports a
second, always the first and the last.

**`stop()`** takes no argument. The explorer's line is about the drop it heard
from last, so that is the drop to stop when several are being filled in at
once. Stop should take effect at once - the file in flight too, not only the
ones after it - keep what had fully arrived, and report
`{ finished: true, error: 'cancelled' }` for that drop, once.

⚠ While a native drag is in flight the component's own drop targets no longer
see `application/x-brf-files` - they see an OS file drag. The component keeps the
payload on its side and every drop target reads it through the same helper, so a
row dropped on a folder inside the app is still a server-side move rather than a
re-upload of the temp copy. A host implementing `dragOut` does not have to do
anything about that; a host writing its own drop targets does.

A result in the ⌘K palette's **Everywhere** group drags out through the same
path - `dragOut` when the host supplies it, the single-file `DownloadURL`
(plain URL or minted link, as above) otherwise - and carries a download button
of its own. A result inside an encrypted folder or a vault is not draggable
(see **Encrypted rows** above); the accounts hook's `dragStart` is not called
for one either. A drag
let go on the palette itself is swallowed there (the explorer's root would take
an OS file drop for an upload) and the host's `cancel` is called.

## 4e. ⌘K across several accounts (host hook)

A host that holds several accounts at once - the desktop app's rail - can have
the palette's **Everywhere** group search all of them. The explorer never talks
to another account's server itself and is never handed its credential; every
call that reaches another account goes through `accountSearch`:

```ts
config.accountSearch = {
  // The account THIS explorer is mounted for - heads its own group.
  self: { id: 'acc-1', label: 'files.example.com', detail: 'ada@example.com', color: '#4f7ce8' },
  // Every OTHER account signed in now. Read on each query.
  others: () => host.accounts().filter((a) => a.id !== 'acc-1'),
  // /api/files/search on that account's server, with ITS credential.
  search: (accountId, query, { limit, scope }) => host.search(accountId, query, { limit, scope }),
  // The hit arrives addressed: { path: 'name://rel', basename, type }.
  open: (accountId, item) => host.switchAndReveal(accountId, item),
  download: (accountId, item) => host.download(accountId, item.path),   // optional
  dragStart: (accountId, items) => host.dragOut(accountId, items),      // optional
};
```

Hits come back grouped under one badge per account (`label`, `detail`, a dot in
`color`), this mount's own account first, each account capped on its own. An
account whose search fails or times out loses its own group, never the others'.
Leave `download` or `dragStart` out and those rows simply do not offer the verb.
Without `accountSearch` - the web app, every single-account embed - the palette
is unchanged: this account's hits, no badges.

⚠ Put the credential on the request yourself. A host that attaches tokens by
**origin** (as the desktop app does for `<img>` and download links) picks one
token per server, and two accounts on one server share an origin - a download
of the other person's file would go out as whoever the window is showing. The
desktop app sets the `Authorization` header on that download explicitly
(`desktop/src/main.ts`, `remote:download`), and keys its prepared drag copies by
account as well as by path.

## 4f. The notification bell and the account menu (host hooks)

The filex web app ends its top bar in a **bell** and an **avatar**. A host that
mounts the Vue SFC fills the `header-actions` slot with them; a host that mounts
`<filex-explorer>` cannot fill any slot (see `brand` above), so it asks the
explorer to draw them itself - the same components (`NotificationBell`,
`NotificationsPanel`, `AccountMenu` from `@brftech/filex-core`). The desktop app
does exactly this.

```ts
config.notifications = {
  // Poll /api/notifications every 15 s (default). false for a host that
  // already polls and hands the count over:
  poll: false,
  onUnread: (cb) => { host.onBellCount = cb; },   // host calls cb(count)
  onRead: () => host.refreshBadge(),              // a row was marked read here
  // The administrators' console door on the bell - drawn for an administrator
  // only (the explorer asks the server who that is). Optional.
  manage: { href: 'https://files.example.com/admin/notifications', open: () => host.openAdmin() },
  // A notice about the admin panel (an app update, a request to install) was
  // clicked: open that page. `page` is an id of ADMIN_PAGES, `record` what to
  // open on it; notificationHref({ kind: 'admin', page, record }, '/admin/')
  // is its address. Optional: without it such a row is not clickable.
  openPanel: (page, record) => host.openAdminPage(page, record),
};

config.account = {
  // The person's own settings - the admin app's user settings dialog, opened
  // IN the explorer from a "User settings" row it puts first. It talks to the
  // account's own endpoints with the explorer's credential. With it, the "⋯"
  // rows the dialog carries (theme, compact view, time zone, keyboard
  // shortcuts - SETTINGS_DIALOG_ROWS) leave the menu.
  //   true    the dialog with the rows every host has;
  //   {...}   the same dialog, plus the rows only this host can carry out
  //           (ExplorerAccountSettings) - each one given is drawn:
  settings: {
    // Preferences → Account → Language. The host applies the pick (its own
    // window, menus...); the dialog also writes it to the account.
    language: { pick: (code) => host.setLanguage(code) },
    // Preferences → This device → Open files with. Apply it by handing the
    // explorer a new config with `openTrigger` - do not remount it, the
    // dialog is open inside it. `get` answers undefined when the person chose
    // nothing: the dialog then shows the server's default.
    openTrigger: { get: () => host.openTrigger, set: (v) => host.setOpenTrigger(v) },
    // Notifications → This device → Desktop notifications: the operating
    // system's own, while the host runs.
    deviceNotifications: { enabled: () => host.toasts, setEnabled: (on) => host.setToasts(on) },
  },
  // The host's rows above the explorer's own settings rows (the tour - it
  // folds in from the "⋯", as on the web). A function receives who is signed
  // in (/api/auth/me).
  actions: (person) =>
    person?.role === 'admin' ? [{ key: 'admin', label: 'Admin panel', icon: 'admin' }] : [],
  // Rows below the explorer's - where a host that wants one puts Sign out.
  // The desktop app gives none: signing an account out of the app is an app
  // setting (App settings → Accounts), not an interface one.
  tail: () => [],
  // Explorer rows the host has another door for. The ones the explorer draws
  // itself (view switcher, details toggle, panel toggle - EXPLORER_DRAWN_ROWS)
  // are left out without being named here.
  omit: [],
  select: (key, person) => host.run(key),
  // person: { display_name, email, avatar_url, role } - optional; asked of the
  // server with the explorer's own credential when absent.
};
```

The rows the admin app alone has - the start page, the desktop-app downloads,
the browser's own notifications - are never drawn in an explorer.

**The person's look on their account.** `config.accountPrefs: { surface }`
keeps light / dark, the palette and density in the account's document for
that surface (`GET/PUT /api/me/prefs?surface=…`, read with the explorer's
credential once it mounts, written back when they change), as the web app does
for `web`. The server keeps one document per surface, `web` or `desktop`; the desktop app sets `{ surface: 'desktop' }`. Without it the look
stays in this browser, as before. One explorer per page may set it.

The bell reads the **user-scoped** endpoints only (`GET /api/notifications`,
`…/unread-count`, `POST …/{id}/read`, `POST …/read-all`) with the explorer's
credential, and a click lands **in this explorer**: the folder with the row
selected (and the app screen the notice asked for), the Trash view, an app's
home view, or a share page in a new window. The same landing is available to a
host for a notification it raised itself (an OS toast) - the element exposes it:

```ts
await el.revealNotification(dest);   // dest: resolveNotificationTarget(row.target)
```

**Files the host was handed.** A share target, a "Send to filex" or a file
the host produced itself goes through the explorer's own upload, not a
synthetic drop (since 0.70):

```ts
const sent = await el.uploadFiles(files, 'docs://inbox');   // File[] or a FileList; path optional
```

The folder is opened first when it is not the one on screen, so the person
sees where the files go and its rules apply; left out, the files go into the
folder on screen. They go there even if the person opens another folder while
they upload. `false` means nothing was sent (the drives root, a view,
Trash, a folder that is read-only or could not be opened, a locked encrypted
folder), and the explorer has already said why. A host that does not know the
folder calls `el.sendFiles({ names, load })` instead: the explorer asks where
with its own chooser first.
[API.md → Exposed](API.md#exposed).

⚠ A Vue host that fills `header-actions` with its own bell must not ALSO set
`config.notifications` - it would draw two. Leave both out (every embed today)
and nothing new renders or is fetched.

## 4g. A host title bar above the explorer

Everything the explorer draws over the whole window - every dialog (the user
settings dialog included), the share dialog, the connections overlay, the
full notification list, the column menu's click catcher - starts at the CSS
custom property `--fe-overlay-top`, which is `0px` unless the host sets it. A
host that keeps a strip of its own at the top of the window, and needs it to
keep working while a dialog is open, sets it to that strip's height on any
scope above the explorer:

```css
:root { --fe-overlay-top: 34px; }   /* the height of your bar, border included */
```

The desktop app is that host: its window is frameless, so minimise, maximise,
close and the strip the OS drags the window by are page content, and they
answer the first click with a dialog open. The dialogs' heights leave room for
the strip too. Nothing changes for a host that does not set it.

The full-window viewer (the `/files/edit` page, `chromeless`) also keeps clear
of a strip at the BOTTOM of the window, `--fe-overlay-bottom` (also `0px`
unless set). The desktop's document windows use both: the window's own bar is
`--fe-overlay-top`, and the "editing a copy" note under a document opened from
outside filex is `--fe-overlay-bottom`, so the viewer's own bottom row (a
spreadsheet's sheet tabs) stays above it. Set them on `:root`; no `!important`
override of the viewer's rules is needed.

```css
:root { --fe-overlay-top: 36px; --fe-overlay-bottom: 26px; }
```

No explorer dialog uses the browser's top layer (`<dialog>.showModal()`): that
layer is above every z-index and makes the rest of the page inert, strip
included.

## 4h. Connecting an app with Allow

An app on another server - a webmail plugin, a dashboard, a script with a web
page - can get a person's own filex key without asking them to copy one: it
sends them to filex's sign-in page, they sign in however this filex signs
people in (password, SSO, passkey, two-factor), they answer **Allow**, and the
app's server collects the key. It is the desktop app's sign-in
([DESKTOP.md → Signing in](DESKTOP.md#signing-in)) with a redirect in place of
the desktop's deep link, and OAuth 2.0's authorization code flow with PKCE in
shape (RFC 7636, S256).

**First, the administrator trusts the app's address.** An app connects only
back to an origin on the **trusted return addresses** (*Admin → Identity
providers → Trusted return addresses*; `FILEX_AUTH_RETURN_ORIGINS` gives it its
first value at the first start only, and an address added to the variable
later takes effect only after `filex settings reseed auth.return_origins` and
a restart) - `https://mail.example.com` for a webmail plugin there. A filex
whose list is empty connects no app at all: the page says so
(`connect_not_enabled`, with the host it was asked for) and asks nothing, and
`POST /api/auth/connect/exchange` answers every request with
`403 connect_not_enabled` - an empty one included, so an app can ask before it
sends anybody to filex and say on its own screen what the administrator has to
do.
Since 0.63; before it an empty list let an app connect back to any https
address.

1. **The app** picks a random `verifier` (43-128 characters of
   `A-Z a-z 0-9 - . _ ~`) and a random `state`, and opens the person's browser
   at

   ```
   <filex>/admin/login?connect_state=<state>
       &connect_challenge=<BASE64URL(SHA-256(verifier)), no padding>
       &redirect_uri=<the app's address that receives the code>
       &name=<the app's own name, e.g. Bulwark Mail>
       &scope=read,write
   ```

   `desktop_state` / `desktop_challenge` are the same two parameters by the
   desktop's names. `scope` is what the key may do, out of `read`, `write`,
   `delete` and `comments`; left out, `read`.
2. **The person** signs in (a browser that is signed in already skips this) and
   sees one question on the same page: **Connect &lt;name&gt; to filex?** - the
   app's name, the account, what the key will do, and the host they go back
   to. **Allow** or **Cancel**.
3. **Allow** sends the browser to `redirect_uri?code=<code>&state=<state>`;
   **Cancel** to `redirect_uri?error=access_denied&state=<state>`. Check that
   `state` is the one you sent.
4. **The app's server** exchanges the code, within 5 minutes, once:

   ```
   POST <filex>/api/auth/connect/exchange
   {"state": "<state>", "code": "<code>", "verifier": "<verifier>", "redirect_uri": "<the same redirect_uri>"}
   → 200 {"token": "<the key>", "email": "<the account's address>"}
   ```

   The key is sent as `Authorization: Bearer <token>` from then on. A webmail's
   credential proxy that keeps a secret out of its plugins can capture `token`
   (and `email` as the account's name) from this answer directly.

**The rules on filex's side:**

- `redirect_uri` is https (http only for `localhost` / `127.0.0.1`), with no
  fragment, no user name, no backslash, and its origin is one of the **trusted
  return addresses** (`FILEX_AUTH_RETURN_ORIGINS`, *Admin → Identity
  providers*), compared parsed (scheme, host, port). An address of another
  origin is `connect_redirect_not_listed`; with no list at all, no app
  connects (`403 connect_not_enabled`), secure by default. A refused address is
  said on the page, with what to do, and nothing is asked.
- The question is not optional. A link to this page sent to somebody who is
  signed in would otherwise hand their account to whoever wrote the link; the
  server parks nothing unless the page says the person allowed it.
- The code is 32 random bytes, lives 5 minutes, works once, and only with its
  `state`, the `verifier` its challenge was made from and the same
  `redirect_uri`. Any wrong exchange spends it. The exchange is limited per
  network.
- **The key is made at the exchange**, not before: a code nobody collects
  leaves no key behind.
- The key is the person's (kind `user`, source `connect`,
  [MCP.md → Token kinds](MCP.md#token-kinds---user-vs-app)): it acts as them,
  its use is the `access.api` permission (the one an API key needs; refused
  without it, at the question and again at the exchange), and it holds what
  was asked trimmed to what the person may hold - never `admin`, no folder
  confinement, only `read` for a viewer, `comments:rw` only when asked. Its
  label is the app's name and host, *Bulwark Mail (mail.example.com)*, and the
  person revokes it on their **API keys** page like any other.
- **Signing out ends the key.** When the person signs out of your app, send
  `DELETE <filex>/api/auth/token` with the key
  (`Authorization: Bearer <token>`, no body): `200 {"ok": true, "id": …}` and the key opens nothing
  more; `401` means it had already ended. Forgetting the key on your side
  alone leaves it live and listed on the person's **API keys** page. Since
  0.70; a server that has it says `token_self_revoke: true` in
  `GET /api/files/capabilities`, an older one answers `404`.
- The audit log records **Allow** (`auth.connect_allowed`), the key it gave
  (`auth.connect_token_issued`), a refused exchange
  (`auth.connect_exchange_refused`) and a key an app ended on sign-out
  (`auth.token_revoked_self`).

The endpoints (the browser half is the signed-in page's; an app calls only the
exchange): [BACKEND.md → Connecting an app](BACKEND.md#connecting-an-app).

### Example: Bulwark Mail

The filex plugin for [Bulwark Mail](https://bulwarkmail.org), the webmail for
Stalwart, connects this way. Its source and releases are in
[BRF-Tech/filex-bulwark](https://github.com/BRF-Tech/filex-bulwark) (MIT).
People attach files from filex, save attachments and whole messages to a
folder they choose, and send a large file as a filex link. The key stays on
the Bulwark server: Bulwark's credential proxy captures `token` from the
exchange, and the plugin's code never sees it. On filex's side:

- Bulwark's origin is on the **trusted return addresses**
  (`https://mail.example.com`); without it the plugin's *Connect filex* says
  `connect_not_enabled`.
- A filex under a path ([`FILEX_BASE_PATH`](CONFIGURATION.md#base-path)),
  on Bulwark's own origin or another, is set in the plugin's *filex server*
  with its path (`https://mail.example.com/filex`). Bulwark keeps only the
  origin of a connected account, so a browser the person did not connect in
  takes the path from that setting (plugin 0.2.3 and later).
- To show filex's own interface inside Bulwark too, Bulwark's origin is in
  `FILEX_FRAME_ANCESTORS`
  ([CONFIGURATION.md → Security headers and framing](CONFIGURATION.md#security-headers-and-framing)).
  A framed filex signs in through a window of its own
  ([SSO.md → Signing in inside a frame](SSO.md#signing-in-inside-a-frame)).

How to install it in Bulwark (a ZIP upload in Bulwark's admin panel) and which
Bulwark settings it needs are in the plugin's
[README → Install](https://github.com/BRF-Tech/filex-bulwark#install).

## 4i. A shell around the explorer: Download, Share and Back

Since 0.70. A host that wraps the explorer in an app of its own (the filex
phone app is one) has three needs a browser tab does not.

**A download that carries the host's sign-in.** The explorer's Download of one
file (in the listing, the search, the viewer) opens the file's link, which
carries the session cookie and nothing else. With a key in a header
(`auth.kind: 'bearer'`) that is a `401`, and a WebView hands the link to the
system browser, which has no session. Take the download in
`config.downloadFile`:

```ts
downloadFile: (file) => {        // { path, name, size?, mime?, url, encrypted? }
  void myDownload(file.path, file.name);
  return true;                   // anything else: the explorer opens the link
},
```

Return `true` at once and do the work after (the fallback has to open inside
the click). Several files or a folder still go as one archive, and a file in
an encrypted folder or vault is still decrypted in the page. The desktop app
does not set it: it turns the link into a download with the account's key in
its own window-open handler.

**The system's share sheet.** The explorer's Share opens filex's own dialog
(a link, the people with access). On a phone, Share means the share sheet,
which sends the file itself. Take it in `config.shareFile`:

```ts
shareFile: (file) => {           // { path, name, size?, mime?, url }
  void myShareSheet(file.path, file.name, file.mime);
  return true;                   // anything else: the explorer's dialog
},
```

Set, it changes Share on one file (the row's menu, the selection bar, the
viewer) and adds **Share by link…** beside it for the dialog. A folder,
several rows, and a file in an encrypted folder or a vault keep the
explorer's own Share. Unset, nothing changes. The desktop app does not set it
(see [API.md](API.md#download-share-and-back-for-a-host)).

**An upload that outlives the page.** Since 0.75. The explorer uploads
inside its page, and a phone stops the page when the app is closed. An app that
can upload in the background takes the upload in `config.startUpload`:

```ts
startUpload: (upload, report) => {      // { path, files | null, folders }
  if (upload.files) return false;       // already in the page: the explorer's
  void (async () => {
    try {
      const picked = await myPicker();  // the system's picker
      for (const f of picked) {
        myBackgroundUpload(upload.path, f, {
          moved: (sent) => report.file({ id: f.id, name: f.name, size: f.size, sent }),
          ended: (error) => report.file({ id: f.id, name: f.name, size: f.size, status: error ? 'error' : 'done', error }),
        });
      }
      await myUploadsEnded(picked);
    } finally {
      report.done();                    // whatever happened, also when nothing was picked
    }
  })();
  return true;                          // anything else: the explorer's upload
},
```

It is asked with `files: null` when Upload is pressed, before anything is
picked, and with the files for a drop, or once the browser's picker has them
after the first question was declined. What the host reports is drawn in the
explorer's operations center, and the folder is read again as files arrive. If
the page was closed meanwhile, call `reload()` on the element when the upload
ends. The hook itself must not be `async`: it answers at once. Never asked in an
encrypted folder or a vault, nor for a dropped tree with a folder that lands in
one. The whole contract:
[API.md](API.md#download-share-and-back-for-a-host).

**A word before an upload.** Since 0.76. A host that knows where a file comes from can stop it before it is stored for everybody to
read: `config.confirmUpload: (files) => boolean | Promise<boolean>` is asked before files a
person dropped or picked go into a folder that is not encrypted. `false`, or a rejection, and
nothing is sent. The desktop app asks the person there, when the files come from an encrypted
folder it shows as a drive.

**A Back button.** Ask the explorer, do not read its screen:

```js
async function onBack() {
  if (el.closeTopLayer()) return;           // a dialog, a menu, the drawer closed
  if (el.canGoUp()) return void el.goUp();  // up one folder, out of Trash or a view
  leaveTheApp();
}
el.addEventListener('navigate', (e) => rememberPlace(e.detail[0].path));
```

`closeTopLayer()` gives the dialog in front the Escape a keyboard would, so a
busy dialog stays open and a draft asks before it closes; it never touches a
dialog of the host page (give yours class names without `fe-` / `fx-`).
`canGoUp()` is the Up button's own rule, `rootPath` and the drives root
included. All three answer `false` at once on an element whose explorer is not
mounted yet. [API.md → Download, Share and Back for a host](API.md#download-share-and-back-for-a-host).

## 5. Backend side (what the host must provide)

- A reachable filex backend (the Go binary) with the storages you want exposed.
- An auth token the explorer can send as `Authorization: Bearer …` (or a CSRF
  cookie). Issue it from your app's session - the explorer never logs in itself.
- CORS: if the explorer is served from a different origin than the API, allow it.
  ⚠ With a **cookie session** across origins (filex's own session cookie, not
  a token), the host's origin must be in `FILEX_CORS_ALLOWED_ORIGINS` by name
  (or by a `*` pattern): filex refuses a change a browser sends with the
  session from any other origin, `*` included, with `403 cross_origin_refused`
  ([CONFIGURATION.md → Requests from other origins](CONFIGURATION.md#requests-from-other-origins)).
  A bearer token, a host proxy that adds a key (the
  [recommended pattern](#4c-recommended-production-pattern---host-proxied--confined)),
  and the WebSocket `ticket` are not affected.
- A path to the **WebSocket** at `/api/ws`, with the upgrade and the `Host`
  header passed through (the same-origin, cookie-authenticated upgrade is
  origin-checked). Without it the explorer still works and still shows changes -
  on a 12 s poll instead of instantly.
- A path to `/api/files/thumb/{id}`, if you want thumbnails in the grid and
  gallery views. See the note below.

### Thumbnails and `<img>`

The explorer does **not** put `thumb_url` straight into an `<img src>`. It fetches
each thumbnail with the same `fetch()` machinery as every other API call - auth
headers plus `credentials` - and hands the grid a `blob:` URL
(`useThumbs`). That is what makes thumbnails work in an embed at all: an `<img>`
sends no `Authorization` header, and filex's session cookie is `SameSite=Lax`, so
a cross-site `<img>` sends no cookie either.

If your host renders `thumb_url` itself, it still works: the backend stamps every
`thumb_url` it emits with a short-lived signature (`?exp=…&sig=…`) that the
endpoint accepts with no credentials at all. Two consequences worth knowing:

- ⚠ **Pass the URL through verbatim.** Stripping the query string turns a
  working image into a 401.
- ⚠ **The stamp is a capability.** Anyone who gets that URL can fetch that one
  preview until it expires (`FILEX_THUMBS_URL_TTL`, default 24 h) - treat it like
  a share link, not like a private path.

⚠ If your proxy injects a **root-confined** token (§4b/§4c), thumbnails obey the
confinement too: a node outside the token's subtree answers 404 rather than
rendering.

**The viewer does the same for what it shows** (since 0.69.2). Its `<img>`,
`<audio>`, video player and PDF `<object>` cannot carry a header either, so
with a key in a header (`auth.kind: 'bearer'` or `'basic'`) the viewer fetches
the file itself, with the sign-in, and shows it from memory: a picture, a 3D
model and a PDF always, a sound or a film up to 200 MB. A bigger film goes to the player's
"could not load", with the Download and the apps that open it. A browser
without a PDF viewer (`navigator.pdfViewerEnabled` false: a phone's WebView)
gets filex's own, on pdf.js. If those requests
are signed anyway (your shell adds the key, as the desktop app does, or the
page also holds a session cookie for the API, as the web app does), set
`mediaRequestsSigned: true` and films stream from their address
([API.md](API.md#pictures-pdfs-sound-and-film-in-the-viewer)).

### pdf.js's own files

Where filex draws a PDF itself (an app placing its fields on one, `PdfViewer`,
and the preview in a browser without a PDF viewer)
pdf.js fetches its worker from beside filex's other files. Three config values
name other addresses, for the viewer and for every app's screen in the
explorer:

| Value | What it is |
| --- | --- |
| `pdfWorkerUrl` | the worker script |
| `pdfCMapUrl` | the folder of the character maps (`cmaps/` of `pdfjs-dist`): the letters of older Chinese, Japanese and Korean PDFs |
| `pdfWasmUrl` | the folder of the decoders (`wasm/` of `pdfjs-dist`): JPEG 2000 and JBIG2 pictures, common in scans |

All of them have to be of the pdf.js version filex was built with. The two
folders are not shipped; without them such a PDF opens with those letters or
pictures missing. Drawing `SurfaceConversation` in a frame of your own, outside
an explorer, pass the same three as props.

### Serving filex under a sub-path

When filex is served under a path - `https://example.com/filex/`
(`FILEX_BASE_PATH`, [DEPLOYMENT.md](DEPLOYMENT.md#serving-filex-under-a-sub-path)) -
give the explorer that address as its `apiBase`, path included:

```js
el.config = { apiBase: 'https://example.com/filex', auth: { kind: 'bearer', token } };
```

`apiBase` is always **the server root** - what `/api/…` hangs off - and the
component keeps its path in every address it builds: the API calls, the
thumbnails, a selection's ZIP and the drag-out link (`/z/<ticket>`), the
"open in a new tab" editor route, the connection guides.

The same holds for a host that proxies filex under a path of its **own**
(`apiBase: '/your/files'` in §4c): the addresses the server hands out in its
answers - `thumb_url`, the `/z/<ticket>` of a download - are **relative to the
server root**, and the component joins them onto `apiBase`, so a proxy route
that covers `/your/files/z/*` and `/your/files/api/*` covers all of them.
(Before 0.47.0 the `/z/` link kept only the origin of `apiBase` and missed a
proxy's path.)

A host proxying to a filex that itself runs under `/filex` forwards to that
path: `"/your/files/*" → "https://example.com/filex/*"`.

That's it - drop the component in, give it `apiBase` + a token, and the file
manager is live. See `demo/` for runnable references.
