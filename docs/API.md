# Component API

Three published packages, all built from one Vue 3 source of truth.

| Package                      | Use case                | Tech            |
|------------------------------|-------------------------|-----------------|
| `@brftech/filex-core`        | Vue 3 apps              | SFC + composables |
| `@brftech/filex`             | Any framework / vanilla | Web Component (`<filex-explorer>`) |
| `@brftech/filex-react`       | React apps              | `@lit/react` adapter |

All three take the **same `ExplorerConfig` object**; only the syntax to hand it
over differs. This page is the reference - every attribute, event, slot, export
and type, as the code defines them. [INTEGRATION.md](INTEGRATION.md) is the
guide: what to set, and why.

⚠ **Stylesheets differ by package, and only here.** The Vue package ships
`style.css` and you import it. The web-component and React packages have
**nothing to import** - the sheet travels inside the bundle and is appended to
`<head>` once, the first time an element mounts. (`@brftech/filex` also
publishes `dist/style.css` for a host that would rather serve the sheet
itself.)

⚠ **Keep the packages and the server on one version: `@brftech/filex` `X.Y`
needs a filex `X.Y` server.** Which files are office
documents or text a person edits (`edit_kinds`), the input limits (`limits`)
and the version line's parts (`release`, `commit`, `built`) come from the
server's `/api/files/capabilities`, and whether a file is end-to-end encrypted
comes from its row (`encrypted`); the packages keep no list of their own to
fall back on. Against an older server nothing is offered Edit, nothing opens
as an office document and the version line is not drawn - update the server
with the packages ([BACKEND.md → Rules the server publishes](BACKEND.md#rules-the-server-publishes)).

- [`<filex-explorer>` (Web Component)](#filex-explorer-web-component)
- [`<FileExplorer>` (Vue 3)](#fileexplorer-vue-3)
- [`<FileManager>` (React)](#filemanager-react)
- [Shared TypeScript types](#shared-typescript-types)
- [The HTTP surface the component calls](#the-http-surface-the-component-calls)

---

## `<filex-explorer>` (Web Component)

Tag: `<filex-explorer>` (kebab; the package registers it on import). The
connections surface is a second element, `<filex-connections>`, registered by
the same import.

```html
<script type="module" src="https://cdn.jsdelivr.net/npm/@brftech/filex/dist/filex.js"></script>

<filex-explorer
  api-base="https://files.example.com"
  locale="en"
  theme="auto"
  sidenav
  ui-profile="simple"
></filex-explorer>
```

For anything an attribute cannot carry - auth, `brand`, `storages`, per-route
overrides - set the `config` **property** in JS:

```html
<filex-explorer id="fx"></filex-explorer>
<script type="module">
  const fx = document.getElementById('fx');
  fx.config = {
    apiBase: 'https://files.example.com',
    auth: { kind: 'bearer', token: localStorage.getItem('filex_token') },
    initialPath: 'main://projects',
    locale: 'tr',
  };
  await import('@brftech/filex');   // side effect: registers the element
</script>
```

⚠⚠ **Assign `config` BEFORE the import that registers the element**, as above.
Registering upgrades and mounts the element, and the explorer loads its first
folder on mount; a config assigned afterwards misses that one request, which
then goes out unauthenticated against the default adapter. The element renders
perfectly and the file list says "Could not load this folder", which sends
everybody looking at the backend.

### Attributes (string-only, simple cases)

Only these nine map to config keys. Everything else lives on the `config`
property.

| Attribute      | Type   | Config key | Notes |
|----------------|--------|------------|-------|
| `api-base`     | string | `apiBase`  | base URL of the filex backend; required unless `endpoint` is set |
| `endpoint`     | string | `endpoint` | legacy explicit manager URL, for hosts with their own routes |
| `locale`       | string | `locale`   | `tr`, `en`, or any language an installed **language pack** adds (`GET /api/public/branding` → `ui_locales` lists them). ⚠ With a person signed in, the explorer speaks the **account's** language instead - this is only the fallback and a starting value ([The explorer's language](#the-explorers-language)). Unset ⇒ the browser's language, falling back to `en`. An embed takes its **text direction** from this value, not from the host page - see [RTL](RTL.md). The ONLYOFFICE editor it opens follows it too, unless the administrator fixed the editor's language ([ONLYOFFICE.md → The editor's language](ONLYOFFICE.md#the-editors-language)) |
| `theme`        | string | `theme`    | `light \| dark \| auto` (default `auto`) - the **host's** mode, used while the viewer has not pinned one of their own |
| `fill`         | bool   | `fill`     | the explorer is the page: no border, no rounded corners, no minimum height ([INTEGRATION.md → Size and frame](INTEGRATION.md#size-and-frame)) |
| `trash-visible`| bool   | `trashVisible` | show the Trash entry |
| `sidenav`      | bool   | `sideNav`  | the navigation panel. Absent leaves the core default (on) alone |
| `connections`  | bool   | `connections` | the panel's "Connections" + "API keys" entries |
| `ui-profile`   | string | `uiProfile` | `standard \| simple`. Resolved by the core's own rule, so an unrecognised value becomes `standard` and says so once in the console |

Boolean attributes follow the DOM convention: present (or `="true"`) is true,
`="false"` is false, **absent leaves the core default alone** - writing
`sidenav="false"` is not the same as omitting it.

### Properties

| Property | Type             | Description |
|----------|------------------|-------------|
| `config` | `ExplorerConfig` | the full config object. Merged over the attributes, so the property wins on any key it carries |

### Events (CustomEvent on the element)

| Event              | Payload - `e.detail[0]`                                     | Fires on |
|--------------------|-------------------------------------------------------------|----------|
| `error`            | `{ message, context? }`                                      | Any error the explorer surfaces |
| `file-opened`      | `{ path, basename }`                                         | A file was opened |
| `share-created`    | `{ path, url, pin }`                                         | A share link was minted (`pin` is `null` when there is none) |
| `upload-progress`  | `{ uploadId, percent, done }`                                | Upload progress |
| `selection-change` | `Array<{ path, basename, type }>`                            | Selection changed |
| `navigate`         | `{ path }`                                                   | The folder on screen changed (since 0.70) |
| `theme-change`     | `{ mode, dark }`                                             | Light or dark, as it is on screen: once at the start, then whenever the person, `theme` or the device changes it |

Names are plain, **not** prefixed - Vue dispatches exactly what the wrapper
emits.

⚠⚠ **`e.detail` is an array, and the payload is its first element.** Vue's
`defineCustomElement` dispatches every emit as
`new CustomEvent(name, { detail: args })`, where `args` is the emit's
argument list - so `e.detail.url` is `undefined` and `e.detail[0].url` is the
link. `selection-change` emits an array, so its selection is `e.detail[0]`
(and `e.detail.length` is always `1`). Measured with the bundle in a real
browser: an `error` arrives as `detail: [{ message, context }]`.

```js
fx.addEventListener('error', (e) => console.error(e.detail[0].message));
fx.addEventListener('share-created', (e) => navigator.clipboard.writeText(e.detail[0].url));
fx.addEventListener('selection-change', (e) => console.log(e.detail[0].length, 'selected'));
```

**A refused change is said by the explorer AND emitted.** When the server
refuses a rename, a move or a copy (a drag, a paste, **Move to…**), a
duplicate, a delete, a new folder or a permanent delete, the explorer says so in
a toast in the reader's words - the lock sentence for a `423` - and emits
`error` with `{ message, context: { op } }`. A dialog still open over the
refused change shows the words in the dialog instead of a toast. A host that
shows its own message for `error` sets **`config.refusalToasts: false`**: the
explorer then says nothing itself and the event still fires (the dialog's own
words stay). The flag behaves the same in the web component, the Vue and React
wrappers and the desktop app.

⚠ The SFC's `refresh` emit is not forwarded through the custom element. A host
that needs it mounts the Vue SFC. `navigate` is forwarded since 0.70.

**Methods on the element.** Drive the explorer by reassigning `config` (it is
watched deeply, so a new `initialPath` re-navigates). A few things a host does
are not settings, and the element has a method for each: `reload()`,
`revealNotification(dest)`, `openAppTarget(target)`, `askServer()` (ask a
server that did not answer again; true when it does), and since 0.70 a host's
Back: `canGoUp()`, `goUp()`, `closeTopLayer()`
([Download, Share and Back for a host](#download-share-and-back-for-a-host)). A method
called before the explorer is mounted waits for it, except the three for Back,
which answer `false` at once.

⚠⚠ **A host cannot fill a `<slot>` in `<filex-explorer>`**, and no version of
this package will change that. Vue projects light DOM into a custom element
only through a native `<slot>` inside a shadow root, and this element
deliberately has none - its whole look is one global stylesheet, so a shadow
root would leave every embed unstyled. Measured, 2026-09-13, with Vue's own
`defineCustomElement`: a `<span slot="brand">` inside the element leaves
`Object.keys(slots)` **empty** in the element's `setup`, with slot forwarding
and without it. Use `config.brand` (`{ name, markUrl }`) for the product mark.
Our own desktop app is in this position too - it mounts the web component.

### `<filex-connections>`

The "how to connect" surface as an element, so a host with no bundler mounts
the same component the admin SPA imports as an SFC.

| Property / attribute | Notes |
|---|---|
| `config` | same `ExplorerConfig`; **configure through this**, not the attributes |
| `closable` | render the close affordance |

Events: `close`, `error`.

⚠ `initial-tab` and the `changed` event were **removed in v0.43.0** with the
Storages tab they belonged to. The element no longer creates, edits or deletes
a storage, so there is no second half to open on and nothing that could make a
host's own storage list stale. Storages are managed in the admin panel
(Storages), and the storages a caller may browse are listed by the explorer's
navigation panel.

⚠ Set `el.config = { ...el.config, locale: 'tr' }`. Setting `el.locale = 'tr'`
changes a property nothing renders from - the merge is `{...attributes,
...config}` and the config object wins, so an attribute is only ever a fallback
for a key the config does not carry. That exact mistake shipped in v0.19.0: the
shell went Turkish while the file list stayed English, and the element reported
`locale === 'tr'` the whole time.

### The explorer's language

**The account's** (0.54, #191). The server says every notification - the
bell, a push to the person's phone, an email - in the language of the
person's account, so an explorer whose chrome spoke its host page's language
showed one person two languages. With a person's credential (the capabilities'
`caller_kind` is `user`), the explorer asks `GET /api/auth/me` and draws the
account's `locale`; the host's `locale` is:

- what it draws until the account answers;
- what it keeps when nobody is signed in (a public link) or the credential is
  an app's token (`caller_kind: app` - nobody's account);
- the **starting value of an account that has no language**: the explorer
  writes it to the account (`PATCH /api/auth/profile {"locale": ...}`), so the
  account's notifications and every other surface agree with what it shows;
- followed when the host changes it while the explorer is mounted (the filex
  web panel and desktop app write the account first, so the two agree).

A host that wants a different language for its own page draws its own page
in it; the explorer inside follows the person.

---

## `<FileExplorer>` (Vue 3)

```vue
<script setup lang="ts">
import { FileExplorer } from '@brftech/filex-core';
import '@brftech/filex-core/style.css';
import type { ExplorerConfig, FileNode } from '@brftech/filex-core';

const config: ExplorerConfig = {
  apiBase: 'https://files.example.com',
  auth: { kind: 'bearer', token: 'eyJ...' },
  initialPath: 'main://storage1',
  locale: 'tr',
  theme: 'auto',
  brand: { name: 'Acme Files', markUrl: '/logo.svg' },
};

function onError(e: { message: string; context?: unknown }) {
  console.error('filex error', e);
}
</script>

<template>
  <FileExplorer :config="config" @error="onError" @file-opened="onOpen">
    <template #brand><AcmeLogo /></template>
  </FileExplorer>
</template>
```

### Props

| Prop     | Type              | Notes |
|----------|-------------------|-------|
| `config` | `ExplorerConfig`  | **the only prop.** Everything the explorer can be told is a key on it |

### Emits

| Event              | Payload                                                        |
|--------------------|----------------------------------------------------------------|
| `error`            | `{ message: string; context?: unknown }`                       |
| `file-opened`      | `{ path: string; basename: string }`                           |
| `share-created`    | `{ path: string; url: string; pin: string \| null }`           |
| `upload-progress`  | `{ uploadId: string; percent: number; done: boolean }`         |
| `selection-change` | `Array<{ path: string; basename: string; type: 'file' \| 'dir' }>` |
| `navigate`         | `{ path: string }` - the viewed folder changed. Forwarded by `<filex-explorer>` (`navigate`) and `<FileManager>` (`onNavigate`) since 0.70 |
| `refresh`          | *(none)* - the viewer asked for a refresh |
| `open-my-shares`   | *(none)* - the navigation panel's **My shares** row was pressed. The row is drawn only with `config.mySharesVisible: true` (default off); the page it leads to is the host's, so set the flag only if you handle this. Not forwarded by `<filex-explorer>` or `<FileManager>` |
| `open-app-store`   | *(none)* - the navigation panel's **App store** row was pressed (0.53, the store screen). `config.appStorePage: true` (default off) says the host has the page - the SPA's `app-store` route, the desktop app's store window; the explorer then draws the row only for a person whom the server shows the screen (`GET /api/app-store` → `visible`), the one rule for every host. Forwarded by `<filex-explorer>` (`open-app-store`) and `<FileManager>` (`onOpenAppStore`) |

`refresh` is a **notification, not a request**: the explorer reloads the listing
itself and does not wait for the host. It exists for the half it cannot know
about - `config.storages` is the host's answer to "which drives may I show
you", computed before mount, so a drive added elsewhere stayed invisible until
the whole page was reloaded. An embedder with a fixed storage list ignores it,
and so does one that passes no list: that explorer asks the server for the
storages again itself (since 0.70).

### Slots

| Slot             | Use |
|------------------|-----|
| `brand`          | the product mark at the far left of the top bar. Wins over `config.brand` when filled |
| `header-actions` | extra controls in the header cluster |

⚠ These are reachable **only** when you mount the SFC. See the web-component
section above for why, and use `config.brand` everywhere else.

### Pictures, PDFs, sound and film in the viewer

Since 0.69.2. The viewer shows these in `<img>`, `<audio>`, a video player and
an `<object>`, and an element's request carries cookies, never a header. Under
a sign-in in a header (`auth.kind: 'bearer'` or `'basic'`) the viewer
therefore fetches the file itself, with the same headers as every API call,
and shows it from an object URL it releases when the file leaves the viewer:

- a picture and a PDF, whatever their size; a sound or a film up to 200 MB of
  a known size. A bigger film is left to the player, which says it could not
  load the file and offers the Download and the apps that open it;
- not a PDF where the browser says it has no PDF viewer
  (`navigator.pdfViewerEnabled` false: a phone's WebView). filex's own viewer
  fetches it there, with the same headers, and draws it with pdf.js;
- not a file the page already holds (an encrypted folder's decrypted copy).

If the fetch fails (a `401`, a proxy's sign-in page instead of the file), the
viewer says so and offers the Download rather than a broken picture.

A host whose elements' requests are signed anyway sets
`mediaRequestsSigned: true`, and the elements get the preview address as
before, so a film streams. The desktop app does (its main process adds the
account's key to every request to the account's server), and so does the web
app, whose sign-in keeps a session cookie beside its bearer. With
`auth.kind: 'csrf'` or `'none'` nothing changes either way.

### Download, Share and Back for a host

Since 0.70. Three things a shell around the explorer needs that a browser tab
does not: a download that carries its own sign-in, the system's share sheet,
and a Back button. The filex phone app is the first such host.

**Downloading one file.** The explorer's Download of a file (also "Download
encrypted copy", a search hit's Download and the viewer's Download) opens the
file's download link. A link carries the session cookie and nothing else, so
a host that signs in with a key in a header (`auth.kind: 'bearer'` or
`'basic'`) gets a `401`, and a phone's WebView hands the link to the system
browser. `config.downloadFile` lets the host take it:

```ts
const config: ExplorerConfig = {
  apiBase: 'https://files.example.com',
  auth: { kind: 'bearer', token },
  downloadFile: (file) => {
    // file: { path, name, size?, mime?, url, encrypted? }
    void nativeDownload(file.path, file.name);   // your download, with your key
    return true;                                  // "mine": the explorer opens nothing
  },
};
```

Return `true` when the host took the download; anything else (or a hook that
throws, which is also emitted as `error` with `context: { op: 'download' }`)
lets the explorer open the link as it does without the hook. ⚠ The hook is
synchronous: the fallback is a `window.open`, which the browser allows only
inside the click, so start your work and return `true` at once. `path` is what
`GET <manager>?action=download&path=` reads, `url` the link itself. Several
files or a folder still download as one archive, and a file in an encrypted
folder or a vault is still decrypted in the page. The web and desktop apps
leave it unset: the desktop app turns the same link into a download with the
account's key itself.

**Sharing one file.** The explorer's Share opens filex's own dialog: a public
link, the people with access. On a phone "Share" means the system's share
sheet (Android `ACTION_SEND`), which sends the file itself. `config.shareFile`
lets the host take it:

```ts
const config: ExplorerConfig = {
  // ...
  shareFile: (file) => {
    // file: { path, name, size?, mime?, url }
    void nativeShare(file.path, file.name, file.mime); // fetch with your key, open the sheet
    return true;                                         // "mine": no dialog
  },
};
```

With the hook set, Share on one file (the row's menu, the selection bar, the
Share shortcut, the viewer's button) asks the host first, and filex's dialog
stays one tap away as its own row, **Share by link…**, and as a link button in
the viewer. Return `true` when the host took it; anything else (or a hook that
throws, emitted as `error` with `context: { op: 'share' }`) opens the dialog,
as without the hook. Synchronous, like `downloadFile`: return `true` at once
and do the work after.

- **One file.** A folder, a selection of several rows (Share stays grey with
  "Sharing works on one item at a time", as without the hook), and a file in
  an encrypted folder or a vault (the host would get the ciphertext) keep the
  explorer's own Share. The fallback is the dialog, and a link addresses one
  node, so an array would have nowhere to go when the host declines; if hosts
  ask for several, that is a second hook, and `shareFile`'s argument never
  changes shape.
- **Who sees it.** A Share the host takes sends the file, so it is offered on
  the Download rule (`files.download`), to a reader too. **Share by link…**
  keeps the dialog's own rules: it needs write access and one of the sharing
  permissions, as Share does without the hook.
- **Unset** (the web and desktop apps): the menu, its words and the viewer are
  what they were, and no new row appears. The desktop app leaves it unset:
  Electron has a share sheet on macOS only (`ShareMenu`, which wants a file on
  disk), none on Windows or Linux, so the dialog stays the one Share on every
  desktop.

**Uploading.** Since 0.75. The explorer uploads inside its page. A phone
app's page stops when the app is closed, and a large file stops with it, while
the app itself can go on in the background. `config.startUpload` lets the host
take the upload:

```ts
const config: ExplorerConfig = {
  // ...
  startUpload: (upload, report) => {
    // upload: { path, files: Array<{ file, folder }> | null, folders }
    if (upload.files) return false;             // files in the page: the explorer's
    void pickAndUpload(upload.path, report);    // your picker, your upload
    return true;                                 // "mine": no browser picker
  },
};
```

It is asked before every upload a person starts in the explorer: Upload in any
menu, the `U` shortcut, the phone's round button, a drop of files or folders.
Return `true` when the host took it; anything else (or a hook that throws,
emitted as `error` with `context: { op: 'upload' }`) lets the explorer upload,
as without the hook. Synchronous, like `downloadFile`: return `true` at once
and do the work after. An `async` hook returns a promise, which is not `true`:
the explorer uploads and emits the same `error`. There are two moments, told apart by `files`:

| `upload.files` | When | If the host declines |
|---|---|---|
| `null` | The person pressed Upload and has picked nothing yet. Open a picker of your own. This is the moment for a phone app: the system's picker gives it files it can still read with the app closed, a `File` of the page does not outlive the page | The browser's picker opens, and the hook is asked again with the files |
| an array | The files are here: picked in the browser's picker, or dropped. `folder` is the folder of each below `path` (`''` for `path` itself, or `Album/2024`), `folders` every folder of a dropped tree, parents first, empty ones included. Making them is the host's work | The explorer uploads them |

`path` is the folder that was open, as the API takes it (`docs://reports`): the
`path` of `POST /api/files/upload/begin`.

The second argument, `report`, is how the host tells the explorer what becomes
of the upload:

| Call | Does |
|---|---|
| `report.file({ id, name, size?, sent?, status?, error?, cancel? })` | Draws one file in the operations center, and moves it when called again with the same `id`. `status` is `'waiting'`, `'uploading'` (the default), `'done'`, `'error'` or `'cancelled'`; `sent` and `size` are bytes, and without a `size` the row shows a moving indicator; `error` is shown as it is, so say it in the person's language; with `cancel` the row has a Stop button that calls it. A file that is `'done'` has the folder read again, once for a burst |
| `report.done()` | The upload is over, or the person closed the picker without picking. The folder is read again, rows still on their way are taken off, failed ones stay until the person closes them. Later calls do nothing |

Call `done()` for every upload you took, in a `finally`: a host that took one
and has reported nothing for a minute gets a console warning. A report belongs to the page it was
given in: after the page was closed and opened again, an upload that is still
running has none, and the host calls `reload()` on the element when it ends.

- **Encrypted folders and vaults** never ask: the explorer encrypts those files
  as it sends them, and the host would send plaintext. That goes for every
  folder of a dropped tree: one that lands in an encrypted folder or a vault
  makes the whole drop the explorer's. Before it offers you files, the explorer
  asks the server about the folders they go into, and keeps the upload when the
  server cannot say. A folder can still be encrypted while you upload.
- **Over search results** the hook is not asked with `files: null`: they do not
  say what kind of folder is open. It is asked with the files once they are
  picked or dropped.
- **`uploadFiles(files, path?)`** does not ask either: a host that calls it has
  chosen the explorer's upload.
- **The rules stay the server's.** The explorer asks only where the person may
  upload, but the host's own request can still be refused (quota, a name, a
  read-only storage). Say that with `status: 'error'`.
- **Unset** (the web and desktop apps): nothing changes.

**Back.** Three methods, on the SFC and on the element:

| Method | Returns | Does |
|---|---|---|
| `closeTopLayer()` | `boolean` | Closes what the explorer has open in front: a dialog, a menu, the tour (each gets the Escape a keyboard would press, so a busy dialog stays and a draft asks first), then the Connections overlay, the navigation drawer, the narrow-screen details panel. One per call. `false` when nothing was open |
| `canGoUp()` | `boolean` | Whether "up" goes anywhere: the Up button's own rule (the parent folder; out of Trash or a view such as Recent, back to where it was opened from; never above `rootPath` or the drives root) |
| `goUp()` | `Promise<boolean>` | Goes up, as the Up button and Alt+↑ do. Resolves `true` once the parent is on screen, `false` when there was nowhere to go |

```js
async function onBack() {
  if (fx.closeTopLayer()) return;          // a dialog or menu closed
  if (fx.canGoUp()) return void fx.goUp(); // up one folder
  leaveTheApp();                           // at the top: the host's own Back
}
fx.addEventListener('navigate', (e) => showPlace(e.detail[0].path));
```

`closeTopLayer()` knows the explorer's own layers by where they are (inside
the explorer) or by its class prefixes (`fe-`, `fx-`), since its dialogs and
menus are drawn at the end of `<body>`. A dialog of the host page is never
closed by it; give your own dialogs other class names.

### Exposed

```ts
const fx = ref<InstanceType<typeof FileExplorer>>();
fx.value?.reload();   // re-fetch the current listing
// Upload files the host was handed (a share target, "Send to filex"); since 0.70.
const sent = await fx.value?.uploadFiles(files, 'docs://inbox');   // path optional
```

`uploadFiles(files, path?)` goes through the explorer's own upload, the one a
picked or dropped file takes: chunked and resumable above the chunk size,
progress in the operations center, the server's quota and name answers said
on screen. `path` is the folder, qualified (`docs://inbox`) or as the explorer
writes it (`docs/inbox`); left out, the folder on screen. A folder that is not
on screen is opened first, so the person sees where the files go and that
folder's rules apply (write permission, read-only storage, an encrypted folder
encrypts them or refuses them while locked). The files go to `path` even if the
person opens another folder meanwhile. It resolves `true` once every
file has had its turn, `false` when nothing was sent (no files, a folder that
could not be opened or cannot take files, such as the drives root, a view or
Trash). The web component has the same method on the element
(`el.uploadFiles(files, path)`), and waits for the explorer if it is not
mounted yet.

`sendFiles(send)` is for a host that has files but no folder for them (the
desktop app's "Send to filex"): the explorer asks where with its own folder
chooser, opens that folder and uploads there, folders included.

```ts
const outcome = await fx.value?.sendFiles({
  names: ['Report.pdf', 'Photos'],          // named in the question
  load: async () => ({                      // called once a folder is chosen
    dirs: ['Photos'],                       // folders to make, parents first
    files: [{ file: pdf, dir: '' }, { file: jpg, dir: 'Photos' }],
    unreadable: [],                         // what is not sent, named on screen
  }),
  accounts, account, onAccount,             // optional: a choice of accounts
  signal,                                   // optional: abort closes the question
  current,                                  // optional: see below
});
```

It answers `'sent'`, `'cancelled'`, `'replaced'` (another `sendFiles` came
before this one was answered) or `'refused'` (`load` failed; said on screen). A
folder that cannot take the files does not end it: the question says why and
stays open. With more
than one entry in `accounts` (`SearchAccount[]`), the chooser offers them;
choosing another than `account` calls `onAccount(id)`, and the host mounts that
account and calls `sendFiles` there. A call made while another send is being read
waits for it, then asks `current()` for the names that are still to be sent;
`null` ends it with `'replaced'`. Types: `HostSend`, `HostSendOutcome`.

### Composables (advanced)

Real signatures - each takes what it needs rather than reaching for a global:

```ts
import {
  useFileApi,
  useUploadChunked,
  useSelection,
  useKeyboardShortcuts,
  useLocale,
} from '@brftech/filex-core';

// The backend wrapper. `index` lists, `newFolder` creates, `deleteItems`
// removes - the names follow the manager verbs, not the POSIX ones.
const api = useFileApi(config);
await api.index('main://projects');
await api.newFile('main://projects', 'Q3 report', 'docx');   // → Q3 report.docx
// `exactName`: the name is the whole file name (#56). Text types take it as
// is; a type with `ext_required` (office, diagrams) still gains its extension.
await api.newFile('main://projects', 'LICENSE', 'txt', { exactName: true });

// Uploads need the api instance: the staged protocol is several calls.
const { uploadFile, shouldChunk, threshold } = useUploadChunked(config, api);

// Selection is computed against the rows on screen, so it takes a getter.
// It holds each row's `rowKeyOf(row)`: the path, unless the row carries a
// `row_key` because its path is on more than one row (the explorer's Trash:
// one file deleted twice is two entries). `nodes` gives the rows back.
const { selected, click, clear, selectAll, nodes } = useSelection(() => rows.value);

// Locale takes a Ref or a getter, never a bare string - it has to stay
// reactive when the host changes language.
const { t, formatSize } = useLocale(() => resolveLocale(config.locale));

// Shortcuts are bound to a root element so they stay inside the explorer, and
// the handler keys are `on…` names, not the combos (which are remappable).
useKeyboardShortcuts(rootEl, {
  onDelete: () => api.deleteItems(cwd.value, nodes.value.map((n) => n.path)),
});
```

`FileApi` is `ReturnType<typeof useFileApi>`; read `composables/useFileApi.ts`
for the full verb list (shares, versions, comments, permissions, archives, the
E2E escrow calls).

**Drafts** (#71, [BACKEND.md → Drafts](BACKEND.md#drafts)) are `api.drafts`:
`create`, `list`, `count`, `get`, `save(key, as?)` and `discard`, bound to the
same endpoints and transport as every other verb. That is the way in; the
`draftsClient` factory behind it is not exported. `save` answers a
`DraftSaveOutcome` (a taken name comes back with a suggested free one, never a
replace), and `isDraftLimit` / `draftLimitOf` read the refusal of a caller at
their draft limit:

```ts
try {
  const { draft } = await api.drafts.create('main://projects', 'Q3 report', 'docx');
  const out = await api.drafts.save(draft.key);
} catch (e) {
  if (isDraftLimit(e)) console.warn(`at most ${draftLimitOf(e)} drafts`);
}
```

#### Naming a key on screen

Shortcuts are remappable (the user edits them in the shortcut settings; the
overrides live in `filex.shortcuts` in `localStorage`), so a hint that spells a
key out by hand is true only until somebody changes that key. Read the binding
instead:

```ts
import { shortcutHint, eventMatchesShortcut } from '@brftech/filex-core';

shortcutHint('palette');             // 'Ctrl+K' - or '⌘+K' on a Mac, or the
                                     // user's own combo, or '' when unbound
eventMatchesShortcut(ev, 'palette'); // true when THIS event fires that action
```

`shortcutHint` returns an empty string for an unbound action, so a caller can
drop the whole segment rather than draw an empty key cap. Action ids come from
`SHORTCUT_ACTIONS`.

### Components and helpers the package exports

A host that draws its own chrome should mount **these** rather than grow a
private copy - that is what keeps the admin app, the desktop app and every
embed one product.

| Export | What it is |
|---|---|
| `FileExplorer`, `PreviewModal`, `QuickLook` | the explorer, the viewer dispatch, the space-bar preview |
| `CameraModal` | the camera dialog an app's interface asks for (`ui.camera`); the explorer mounts it by itself |
| `FilePane`, `TabBar` | one pane of the split view, and the tab strip |
| `NewDocumentModal` | the "+ New → document" picker. Exported because the entry belongs on every surface, not just the admin app |
| `DestinationPickerModal` + `destinationTree` helpers | the **one** folder chooser, spanning every storage. "Move to" and "Copy to" both mount it; its rules (`destinationRows`, `blockedReason`, `permAllowsWrite`, `isAtOrInside`, …) are pure functions so a host can reuse the decisions without the dialog |
| `downloadArchive`, `requestArchive`, `triggerFileNavigation`, `absoluteTicketUrl`, `archiveTicketUrl` | "download the selection as one archive" - the real two-step flow, for a host that draws its own selection bar |
| `ConnectionsPanel`, `StorageFields`, `TokensPanel`, `S3KeysPanel`, `SSHKeysPanel`, `NFSExportsPanel` | the connection surfaces, and the guide builders behind them |
| `DevicesPanel`, `connectedApps` + `DevicePairing*` types | the Devices tab of the user settings dialog: the filex apps signed in to the account (`UserSettingsApi.devices`, `disconnectDevice`) and, for a host that holds the person's session, [connecting a phone with a QR code](BACKEND.md#connecting-a-phone-with-a-qr-code) (`startDevice`, `deviceState`, `allowDevice`, `cancelDevice`) |
| `UploadersPanel` + `Uploader*` types | the person's [uploaders](UPLOADERS.md), the Uploaders tab of the user settings dialog; it talks through the dialog's host (`UserSettingsApi.uploaders` and the four writes beside it) |
| `ThemeGallery`, `ThemePalette`, `THEMES`, `setTheme`, `setThemeMode`, `setCustomThemes` | the palette gallery and the light/dark mode, for hosts whose appearance settings live in their own pane; `setCustomThemes` adds an operator's own themes (the `themes` of `GET /api/appearance`) beside the built-in ones |
| `viewPrefs` (`attachViewPrefsStore`, `folderMemoryEnabled`, `setFolderMemoryEnabled`, `COLUMNS`, `tableLayout`, …) | per-folder view memory and the table configuration. The host owns the settings control and the transport; the rest is the explorer's |
| `dateGroups` (`groupByDate`, `dateBucketFor`, `groupingActive`) | the Today / Yesterday / This week ladder every listing view draws its headings from |
| `timezone` (`activeTimeZone`, `setTimeZone`, `supportedTimeZones`, …) | the viewer's clock, so dates outside the explorer are formatted against the same value |
| `uiProfile` (`UI_PROFILES`, `DEFAULT_UI_PROFILE`, `resolveUiProfile`) | the two profiles and the rule for everything that is not one of them |
| `actionIconSvg`, `actionIconKeys` | the action glyph vocabulary, so a host row drawn beside ours does not arrive in a different icon set |
| `useOperations`, `OperationsCenter`, `usePendingOps` | the operations centre |
| `createRateTracker`, `createRateBook`, `combineEstimates`, `sayDuration`, `durationWordsOf`, `createTicker`, `opTransferBytes` | the one speed and time-left rule ([#144](https://github.com/BRF-Tech/filex/issues/144)): a sliding window over byte readings, smoothed, *calculating* for the first seconds and *stalled* when the bytes stop, never an endless time. The operations centre and the admin panel's tray both measure with it; `opTransferBytes` says which operation rows carry bytes a speed can be read from. `durationWordsOf` builds the words a time is said in from a surface's own catalogue keys, and `createTicker` is the clock that runs only while a row is measured. A host that draws its own transfer rows reuses it rather than writing a second one |
| E2E encryption (`createEncryptedFolder`, `unlockWithPassword`, `EncryptedFolderModal`, …) | see [E2E-ENCRYPTION.md](E2E-ENCRYPTION.md) |
| E2E building blocks: encrypted names (`encryptName`, `decryptStoredName`, `unlockNameKey`), the STREAM format for files over 200 MB (`encryptFolderFileStream`, `createStreamEncryptor`), converting a folder (`runConversion`), the names pass (`runNamePass`), a `.fxe`'s password (`changeFxePassword`) | what the explorer runs, for an integrator that writes into an encrypted folder without it: [E2E-ENCRYPTION.md → Using the building blocks](E2E-ENCRYPTION.md#using-the-building-blocks) |
| `isDraftLimit`, `isDraftFolderGone`, `draftLimitOf`, `DRAFT_*`, `DraftDto`, `DraftList`, `DraftSaveOutcome` | reading the answers of `api.drafts` (below) |

---

## `<FileManager>` (React)

A `@lit/react` wrapper around the Web Component, so behaviour is identical to
`<filex-explorer>` with idiomatic React props.

```bash
pnpm add @brftech/filex-react
```

```tsx
import { FileManager } from '@brftech/filex-react';
import type { ExplorerConfig } from '@brftech/filex-react';

export function MyFiles() {
  const config: ExplorerConfig = {
    apiBase: 'https://files.example.com',
    auth: { kind: 'bearer', token },
    locale: 'en',
  };

  return (
    <FileManager
      config={config}
      onError={(e) => console.error(e.detail[0].message)}
      onSelectionChange={(e) => console.log('selection:', e.detail[0])}
      onShareCreated={(e) => navigator.clipboard.writeText(e.detail[0].url)}
    />
  );
}
```

### Props

| Prop                | Type                              | Notes |
|---------------------|-----------------------------------|-------|
| `config`            | `ExplorerConfig`                  | the whole configuration |
| `apiBase` / `endpoint` | `string`                       | the attribute shortcuts, as props |
| `locale` / `theme`  | `string`                          | as above |
| `trashVisible` / `sidenav` / `connections` | `boolean \| string` | as above |
| `uiProfile`         | `'standard' \| 'simple'`          | as above |
| `fill`              | `boolean \| string`               | as above |
| `className` / `style` | React's own                     | applied to the host element |
| `onError`           | `(e: CustomEvent) => void`        | `e.detail[0]` is `FilexErrorDetail` |
| `onFileOpened`      | `(e: CustomEvent) => void`        | `e.detail[0]` is `FilexFileOpenedDetail` |
| `onShareCreated`    | `(e: CustomEvent) => void`        | `e.detail[0]` is `FilexShareCreatedDetail` |
| `onUploadProgress`  | `(e: CustomEvent) => void`        | `e.detail[0]` is `FilexUploadProgressDetail` |
| `onSelectionChange` | `(e: CustomEvent) => void`        | `e.detail[0]` is `FilexSelectionChangeDetail` |
| `onNavigate`        | `(e: CustomEvent) => void`        | `e.detail[0]` is `FilexNavigateDetail` (since 0.70) |
| `onThemeChange`     | `(e: CustomEvent) => void`        | `e.detail[0]` is `FilexThemeChangeDetail` |

Handlers receive the **event**, not the payload. The payload is
**`e.detail[0]`** - the same array-wrapped `detail` the element dispatches
([Events](#events-customevent-on-the-element)). The detail interfaces exported
from the package describe that first element, not `e.detail` itself.

⚠ The prop list is read from the registered element's own definition
(`elementClass.def.props`) at import time, so adding a prop to
`@brftech/filex` cannot leave this package one behind. That indirection is not
decoration: handing `createComponent` the registered class instead produced
`config="[object Object]"` on the element and a blank page, because Vue's
`defineCustomElement` defines props on each *instance*, leaving nothing but
`constructor` on the class prototype `@lit/react` inspects.

`ref` reaches the underlying custom element, so its methods are the element's
([Methods on the element](#events-customevent-on-the-element)):
`ref.current.closeTopLayer()`, `ref.current.goUp()`. `onNavigate` hears the
folder change (`e.detail[0]` is `FilexNavigateDetail`).

⚠ There is no React wrapper for the connections panel. Render
`<filex-connections>` in JSX and set `config` on the ref, the way you would any
non-React element.

---

## Shared TypeScript types

Exported from every package (`@brftech/filex-core`, `@brftech/filex`,
`@brftech/filex-react`). `types/ExplorerConfig.ts` and `types/FileNode.ts` are
the source of truth; what follows is the shape a host most often touches.

```ts
export type AuthConfig =
  | { kind: 'bearer'; token: string | (() => string | Promise<string>) }
  | { kind: 'csrf'; csrf: string }        // X-CSRF-TOKEN + credentials: include
  | { kind: 'basic'; user: string; pass: string }
  | { kind: 'none' };                     // development / public sandbox

export type ThemeMode = 'light' | 'dark' | 'auto';
export type LocaleCode = 'tr' | 'en' | (string & {});  // + any language a pack adds
export type UiProfile  = 'standard' | 'simple';
export type ViewMode   = 'list' | 'grid' | 'gallery';

export interface ExplorerConfig {
  /** Backend origin: `${apiBase}/api/files/manager`, and so on. */
  apiBase?: string;
  /** Legacy explicit manager URL, for hosts with their own routes. Any
   *  explicit endpoint field overrides the URL derived from apiBase. */
  endpoint?: string;

  auth?: AuthConfig;
  locale?: LocaleCode;
  theme?: ThemeMode;
  /** The explorer is the page: no border, no rounded corners, no minimum
   *  height. Default false: a framed box at least 420 px tall, or as tall as
   *  the window where that is less. */
  fill?: boolean;

  /** Initial path, storage-qualified (`main://projects`). A VIEW is
   *  addressable here too, by its sentinel: `'.home'` opens the overview,
   *  `'.recent'` / `'.starred'` / `'.shared'` / `'.trash'` open theirs. */
  initialPath?: string;

  /** Confine the explorer to one folder (`main://projects/acme`): it opens
   *  here, hides the drives root and blocks navigation above it.
   *  ⚠ SECURITY IS NOT THIS - enforce it server-side with a root-scoped token
   *  or the X-Filex-Root header. This is the clean-embed UX. */
  rootPath?: string;

  /** The product mark at the far left of the top bar. Both halves optional
   *  and independent. ⚠ An `<img src>`, never markup - there is no `v-html`
   *  on the path. Use this instead of the `#brand` slot in a web component,
   *  which cannot be filled at all. */
  brand?: { name?: string; markUrl?: string };

  /** How much of the explorer to put on screen. A REDUCTION, and only that:
   *  'simple' turns off the tab strip, the split pane and the gallery view
   *  mode, and defaults the Connections entries off. It removes nothing from
   *  the build and it does NOT decide the look - the "+ New" menu, the header
   *  search, the filter row, the Folders/Files sections, the Details/Activity
   *  tabs and the storage line are what every embed draws with no string
   *  passed. Two values; anything else resolves to 'standard' and logs one
   *  console line naming it. */
  uiProfile?: UiProfile;

  /** The navigation panel. Default on everywhere - except alongside
   *  `rootPath`, where a confined embed has no storage list to show. */
  sideNav?: boolean;

  /** The panel's "Connections" + "API keys" entries. Default on, except
   *  under `uiProfile: 'simple'`. Never gated on role. On a multi-tenant
   *  server the guides read the top-level `realm` of `GET /api/auth/me`: a
   *  host that proxies that route must pass it through, or a tenant account's
   *  logins are printed without their `realm/` (docs/PROTOCOLS.md). */
  connections?: boolean;

  /** Is a PERSON behind this explorer, or an integration? 'app' suppresses the
   *  surfaces that belong to ONE identity - API keys, Recent, Starred, Shared
   *  with me - and keeps Upload, the storages, Trash and "Connections".
   *  Omit it and the explorer asks the server (GET /api/files/capabilities →
   *  `caller_kind`), which is authoritative because only the server knows a
   *  token's kind; set it when the host already knows, to spare the flash of a
   *  Starred row that then disappears. See docs/MCP.md → Token kinds. */
  callerKind?: 'user' | 'app';

  /** What the signed-in account may do (filex `internal/perm` -
   *  "files.delete", "share.links", …). Omit it and the explorer reads
   *  `GET /api/auth/me` itself (the `me` endpoint, derived from apiBase) and
   *  hides the actions the server would refuse with `403 permission_denied` -
   *  so the desktop app and every embed hide what the web app hides. An
   *  administrator is not narrowed; an answer without permissions changes
   *  nothing. Account-wide: `permissionsByFolder` names the permissions whose
   *  answer differs by folder, which the explorer asks the server about for
   *  the selected paths (`POST …/manager?action=allowed`). */
  permissions?: string[];
  permissionsByFolder?: string[];
  /** Override for the endpoint above (`/api/auth/me`). */
  me?: string;

  /** How a mouse opens an item. `'double'` (default) - a single click selects
   *  and a double click opens (Enter opens the selection); `'single'` - the
   *  first click opens. Touch is unaffected: a tap always opens, the checkbox
   *  always selects. A per-viewer preference (the web and desktop apps expose it
   *  as User settings → Preferences → This device → Open files with). Left
   *  out, the server's default applies (`default_open_trigger` in the
   *  capabilities), else `'double'`. */
  openTrigger?: 'single' | 'double';

  /** Hand the OPEN of a file to the host: opening a file emits `file-opened`
   *  and the explorer skips its in-page preview. Directories still navigate
   *  inline; Space quick-look and the E2E decrypted preview stay in-page,
   *  and emit nothing. "Open" of a file of an encrypted folder that an app
   *  edits does: the server's `/files/edit` asks for the folder's password.
   *  Default false; the desktop app uses it to open each document in its own
   *  window. */
  openInHost?: boolean;

  /** The viewer's `<img>`, `<audio>`, `<video>` and PDF `<object>` requests
   *  are signed without the header: the host adds the key (the desktop app)
   *  or the browser holds a session cookie (the web app). Unset, with
   *  `auth.kind` 'bearer' or 'basic', the viewer fetches those files and shows
   *  them from memory (since 0.69.2). See "Pictures, PDFs, sound and film in
   *  the viewer". */
  mediaRequestsSigned?: boolean;

  /** A host that downloads one file itself (since 0.70): return `true` when
   *  it took the download, else the explorer opens the link. Synchronous.
   *  See "Download, Share and Back for a host". */
  downloadFile?: (file: {
    path: string; name: string; size?: number; mime?: string; url: string; encrypted?: boolean;
  }) => boolean | void;

  /** A host that shares one file itself, e.g. a phone's share sheet (since
   *  0.70): return `true` when it took the Share, else the explorer opens its
   *  share dialog. With it set, the dialog is also "Share by link…".
   *  Synchronous. See "Download, Share and Back for a host". */
  shareFile?: (file: {
    path: string; name: string; size?: number; mime?: string; url: string;
  }) => boolean | void;

  /** A host that uploads files itself, e.g. in the background of a phone app:
   *  return `true` when it took the upload, else the explorer uploads.
   *  `files` is null when nothing is picked yet. Synchronous. See "Download,
   *  Share and Back for a host". */
  startUpload?: (
    upload: { path: string; files: Array<{ file: File; folder: string }> | null; folders: string[] },
    report: {
      file(state: {
        id: string | number; name: string; size?: number; sent?: number;
        status?: 'waiting' | 'uploading' | 'done' | 'error' | 'cancelled';
        error?: string; cancel?: () => void;
      }): void;
      done(): void;
    },
  ) => boolean | void;

  /** Remember how each folder was last viewed (view mode + sort), Windows
   *  Explorer style. Default on - the opt-out is for an embed with one shape
   *  it wants. The state lives in a per-user document on the server, not in
   *  localStorage, so it follows the person between browsers and never leaks
   *  between accounts on a shared machine. Column widths are NOT covered: they
   *  are a global preference about the reader's screen. */
  rememberFolderView?: boolean;

  /** Default view mode. */
  viewMode?: 'list' | 'grid';

  /** When the tab strip is on screen. Default `'always'` - the SAME on every
   *  surface on purpose. `'auto'` is a deliberate opt-out for an embed too
   *  short to spend a row on. */
  tabStrip?: 'auto' | 'always';

  /** Show the virtual `.trash/` entry in the root listing. */
  trashVisible?: boolean;

  /** Say a refused change (rename, move, copy, paste, duplicate, delete, new
   *  folder, delete permanently) as a toast inside the explorer. Default
   *  `true`. It is emitted as `error` either way; `false` for a host that
   *  shows its own message for that event. See Events below. */
  refusalToasts?: boolean;

  /** Multi-storage root: the explorer's "/" lists every entry in `storages`
   *  as a clickable directory (with one storage it opens that storage).
   *  Left out: on when nothing names a storage (no `defaultAdapter`, no
   *  `rootPath`), off otherwise. Since 0.70; before, off, and an explorer
   *  with nothing naming a storage opened one called `brf`. */
  multiStorageRoot?: boolean;
  /** The storages. Left out (with no `defaultAdapter` and no `rootPath`),
   *  the explorer asks the server before its first listing
   *  (`GET /api/files/manager?action=index&path=`: the storages this caller
   *  may see, with `storage_info`'s read-only flag, order and root level)
   *  and again on Refresh. Since 0.70; before, the explorer mirrored the
   *  list it was handed and nothing else. An empty array is kept as "no
   *  storage". Pass a list when it carries more (`usedBytes`, `uid`,
   *  labels). */
  storages?: Array<{
    name: string;
    /** The storage's immutable uid. A NAME is editable, so it is not a stable
     *  address; anything keyed on a storage for the long term should prefer
     *  this (per-folder view memory does). */
    uid?: string;
    label?: string;
    driver?: string;
    readOnly?: boolean;
    /** Bytes of this storage the caller can open, drawn as the caption on
     *  the Home storage card, and summed into the storage line under the
     *  navigation for a person without a quota (a storage left without it is
     *  measured by the explorer itself, `GET /api/files/quota/storages`).
     *  ⚠ The drive's total only for a caller who can open its root; for
     *  anybody else, the folders they were granted (GitHub #149). Never
     *  the per-user quota. */
    usedBytes?: number;
    /** `usedBytes` counts only part of the storage (the server's `coverage`
     *  beside the figure is not complete). Drawn as a lower bound: "at least
     *  1.2 GB used", on the card and in the storage line. */
    usedPartial?: boolean;
    /** The administrator's position (the server's `sort_order`, 1 = first;
     *  null/absent = not placed). The navigation panel and Home draw the
     *  storages in the person's own order when they have one, else in this
     *  one, else in the order of this array - see STORAGE.md → Ordering
     *  storages. A host that sends no positions keeps its own order. */
    sortOrder?: number | null;
  }>;

  /** Where to persist the current path across reloads. In the hash modes,
   *  opening a folder also creates a browser history entry, so Back/Forward
   *  walk the folder trail inside the explorer; the root is written as `#/`. */
  pathPersist?: 'hash' | 'localStorage' | 'hash+localStorage' | 'none';
}
```

⚠ `maxFileSizeMb`, `acceptTypes`, `shareBase` and `parallelChunks` are declared
and **never read**. They are kept so existing embeds keep compiling; setting
them restricts and changes nothing.

```ts
export interface FileNode {
  /** DB node id - needed by the node meta routes (starred, recent, and the
   *  personal + team tags - SEARCH.md#tags---personal-and-team).
   *  Only client-synthesized rows (virtual storage folders) lack one. */
  id?: number;
  /** Adapter-qualified path: `local://receipts/2024/invoice.pdf` */
  path: string;
  /** Basename: `invoice.pdf` */
  basename: string;
  relativePath?: string;
  type: 'file' | 'dir';
  /** Lowercased, no dot. */
  extension?: string;
  size?: number;
  /** Unix ms. */
  last_modified?: number;
  mime_type?: string;
  /** Stamped thumbnail URL, root-relative; `v=<render time>` changes with
   *  every new render (0.50), so key a cache on it. */
  thumb_url?: string | null;
  /** Why a file has no thumbnail, when the reason is the file's own
   *  (0.50): `corrupt`, `encrypted` (a password, or end-to-end) or
   *  `too_large`. Absent when it has one, while it is drawn, and for a reason
   *  that may pass. docs/thumbnails.md → Why a file has no thumbnail. */
  thumb_note?: 'corrupt' | 'encrypted' | 'too_large';
  /** A folder's newest files (0.50): up to three of the files directly in
   *  it, newest first by the later of when each came in and when it last
   *  changed; `thumb_url` when its thumbnail is ready (else draw its type
   *  icon). Absent for a folder with no files of its own, and on every folder
   *  while folder previews are off (capabilities `folder_previews: false`).
   *  docs/thumbnails.md → Folder previews. */
  preview?: { name: string; thumb_url?: string }[] | null;
  /** How the folder is drawn (0.66, GitHub #157): the colour (`#rrggbb`) and
   *  icon an app set, the reader's own over the team's (`mine`). `icon_url`
   *  is filex's own picture (`/api/folder-looks/...`, signed-in callers,
   *  `image/svg+xml`), drawn as a mask. Folder rows only; absent when none.
   *  docs/thumbnails.md → Design notes (0.66): folder appearance. */
  look?: { color?: string; icon?: string; icon_url?: string; mine?: boolean } | null;
  visibility?: 'private' | 'public';
  /** File count, for directories. */
  count?: number;
  starred?: boolean;
  color?: string | null;
  trashed?: boolean;
  /** RBAC level for the current user on this entry, when the storage has RBAC
   *  on. Empty/absent = not enforced. */
  perm?: 'none' | 'viewer' | 'editor' | 'owner';
  /** Directory rows: the folder is E2E-encrypted. */
  e2e?: boolean;
  /** File rows: the file lies in an encrypted folder and is NOT encrypted (it
   *  was written over WebDAV, SFTP, FTP, NFS or S3). `true` or absent; absent
   *  also while the server has not looked at the file yet.
   *  docs/E2E-ENCRYPTION.md → Ways plaintext still reaches the server. */
  plaintext?: boolean;
  /** A symlink the server will NOT follow - it cannot be opened. A link inside
   *  a `local` storage's folder is followed and arrives as its target, so this
   *  never means merely "is a link". `type` stays `'file' | 'dir'`. */
  symlink?: boolean;
  /** Why: `outside_root` | `broken` | `unresolved`, as the driver says it
   *  now or as the last sync recorded it (0.54+). Absent when no reason is
   *  known (read it through `linkStateOf`). See docs/STORAGE.md → Symlinks. */
  link_state?: string;
  /** An entry the storage could not answer for (0.50, issue #104): listed,
   *  and every operation on it or inside it answers 409 ENTRY_UNAVAILABLE.
   *  See docs/PLUGINS.md → An entry your Stat cannot answer for. */
  unavailable?: boolean;
  /** What the storage answered (its own words). */
  unavailable_reason?: string;
  /** A file whose bytes are not on the storage: `staged` while an upload is
   *  being written there, `failed` when that did not work. Absent once stored.
   *  See docs/UPLOADS.md → transfer_state. */
  transfer_state?: 'staged' | 'failed';
  [k: string]: unknown;
}

export interface ShareInfo {
  uuid: string;
  url: string;
  password_pin?: string | null;
  expires_at?: string | null;
  /** The server shortened the expiry to honour its max-TTL setting, so the UI
   *  shows the real date rather than the one that was asked for. */
  expiry_clamped?: boolean;
  max_downloads?: number | null;
  /** The creator is told of the link's first download. */
  notify_download?: boolean;
  downloads?: number;
  created_at?: string;
}

/** One document type the SERVER can create, from `capabilities.newdoc_types`. */
export interface NewDocType {
  /** Extension without the dot. The key the create call sends, unless `key`
   *  names another. */
  ext: string;
  /** An app's row (`new_documents`): what the create call sends as `type`
   *  (`app:<plugin>:<ext>`). Absent for the built-in kinds. */
  key?: string;
  group: 'document' | 'text' | 'diagram' | 'app';
  mime: string;
  /** External service the EDITOR needs; absent = a built-in editor; `app` =
   *  the app's interface, listed only while the app runs. The client crosses
   *  this against `external` so it never offers a .docx nobody on this
   *  deployment can then open. */
  requires?: 'onlyoffice' | 'drawio' | 'app';
  /** An app's row: the app, its `viewer` view that opens the new file, and
   *  the app's own label for the row. */
  app?: { plugin: string; view: string; label: Record<string, string> };
  /** Must the file carry this extension? `true` for office documents and
   *  diagrams (their editors find them by it), `false` for text, which may be
   *  named anything (#56). Absent on a server from before #56, which appends
   *  the extension to every type - treat that as `true`. */
  ext_required?: boolean;
}

export type ExternalServiceState = 'ok' | 'error' | 'disabled' | 'unknown';
export interface ExternalServiceStatus {
  enabled: boolean;
  state: ExternalServiceState;
  url?: string;
  last_check?: string;
  detail?: string;
}

export interface Capabilities {
  /** Document types this build can create. Absent on a server older than the
   *  "New document" feature - treat that as "offer nothing". */
  newdoc_types?: NewDocType[];
  /** What New document says when a whole family of those types is held back
   *  (#217): `{onlyoffice, drawio}` - one sentence per service, in the
   *  reader's language - and `admin` (where to set it up) for a caller who
   *  can. The client decides which family is missing; the words are these. */
  newdoc_withheld?: Record<string, string>;
  /** 0.54: the release, the commit and the build time apart (`version`
   *  keeps the one-line `v0.54.0 (<commit>, <built>)`). */
  release?: string;
  commit?: string;
  built?: string;
  /** 0.54: how each kind of file is edited - the server's rule
   *  (docs/BACKEND.md → Rules the server publishes). */
  edit_kinds?: {
    office: string[];
    text: string[];
    text_names: string[];
    text_mime_prefixes: string[];
    text_mimes: string[];
  };
  /** 0.54: the numbers an input is held to, in characters or bytes. */
  limits?: {
    tag_max_runes: number;
    comment_max_runes: number;
    e2e_request_reason_max_runes: number;
    app_state_max_bytes: number;
    app_ui_save_chunk_bytes: number;
  };
  /** 0.54, signed-in callers: the notification events that cannot happen
   *  here - why, whether this caller could change it, and the sentence. */
  event_off?: Record<string, { reason: string; fixable: boolean; text: string }>;
  ffmpeg?: boolean;
  ghostscript?: boolean;
  /* No `libreoffice` since 0.50: filex runs no LibreOffice; office
     thumbnails and conversions are the office engine's - the one the
     Office editor app brings, or a connected ONLYOFFICE Document Server
     (`thumbs.office` is true while either runs; `external.onlyoffice`). */
  /** Folder previews are on (0.50; setting `thumbs.folder_previews`, on by
   *  default): folder rows carry `preview` and the explorer shows what a
   *  folder holds on a resting pointer. Absent (an older server): on. */
  folder_previews?: boolean;
  onlyoffice_url?: string | null;
  drawio_url?: string | null;
  max_chunk_mb?: number;
  upload_limit_mb?: number;
  /** Longest life a new share link may be given on this install, in days (0 = no ceiling). */
  share_max_ttl_days?: number;
  /** Longest life a new link made by THIS caller may be given, in days (0 =
   *  no ceiling): the install's ceiling or their permission rules', whichever
   *  is shorter. The share dialog's expiry choices come from this one. */
  share_link_max_days?: number;
  /** Present when New document makes DRAFTS for this caller (#71): a signed-in
   *  person, not an app token or a caller confined to a root. `limit` is how
   *  many one person may keep. Absent → New document creates the file. */
  drafts?: { limit: number };
  /** 'user' for a session or a person's own token, 'app' for an integration. */
  caller_kind?: 'user' | 'app';
  /** Signed in (true) or through an API key, a paired app's included (false).
   *  Absent when nobody is signed in. What only a person in a session may do,
   *  such as confirming an address, is offered by it. */
  caller_session?: boolean;
  external?: {
    onlyoffice?: ExternalServiceStatus;
    drawio?: ExternalServiceStatus;
    mermaid?: ExternalServiceStatus;
  };
  /** Whether this installation holds an escrow key for E2E folders, and the
   *  public half. Published on purpose: escrow means the operator can open the
   *  folders you create here, and you are entitled to know before you create
   *  one. */
  e2e_escrow?: { enabled: boolean; kid?: string; alg?: string; public_key?: string };
  /** Who may START encrypting here - the caller's own tenant's row:
   *  `available` is the platform operator's switch, `policy` the tenant's
   *  choice (`off` | `admins` | `permitted` | `approval`). A signed-in caller's
   *  only, and absent on a server older than the policy (read as "offer
   *  encryption as before"). What the explorer offers where is asked per path:
   *  `POST /api/files/e2e/allowed` ([BACKEND.md](BACKEND.md#encryption-policy)). */
  e2e_policy?: { available: boolean; policy: string };
  /** Whether this server serves the vault, encryption level 3
   *  (`/api/files/e2e/vault`, [BACKEND.md](BACKEND.md#vault-encryption-level-3),
   *  [E2E-VAULT-FORMAT.md](E2E-VAULT-FORMAT.md)): always present, `true` only
   *  where `FILEX_E2E_VAULT` is on (off by default). Only then does the explorer
   *  offer level 3, and only for a new folder. */
  e2e_vault?: boolean;
}
```

`isExternalUsable(s)` is the single answer to "is that service ready?" - both
`enabled` and `state === 'ok'`. `enabled` with `state: 'error'` means an
operator turned it on and a probe just failed, and an entry hidden beats a
button that 500s on click.

⚠ An **anonymous** `GET /api/files/capabilities` is answered without the `url`
fields: a caller with no credential is told *whether* a capability is on, never
*where* it lives. Every consumer that needs a host is behind a login already.

### Auth examples

```ts
// 1. Cross-origin SPA with a JWT or an API token
{ apiBase: 'https://files.example.com', auth: { kind: 'bearer', token } }

// 2. A token that refreshes - pass a function, sync or async
{ apiBase: 'https://files.example.com', auth: { kind: 'bearer', token: () => getFreshToken() } }

// 3. Same-origin cookie session (Laravel / Filament and friends)
{ apiBase: '/files', auth: { kind: 'csrf', csrf: window.csrfToken } }

// 4. Open / development backend
{ apiBase: 'http://localhost:5212', auth: { kind: 'none' } }
```

---

## The HTTP surface the component calls

The same routes, with their parameters and bodies, as OpenAPI 3.1:
[`backend/internal/api/openapi.json`](../backend/internal/api/openapi.json)
([BACKEND.md](BACKEND.md) says what it covers).

[BACKEND.md](BACKEND.md) is the route reference; sharing grants, groups and
tenants are covered in full in [RBAC.md](RBAC.md), [GROUPS.md](GROUPS.md) and
[MULTI-TENANCY.md](MULTI-TENANCY.md). What follows is the
handful a *host* has to know about - because they have to survive a proxy
allow-list, and because two of them are not shaped like the rest.

Every route below is under the server's [base path](CONFIGURATION.md#base-path)
when it has one (`/filex/api/files/manager` for a filex at
`https://example.com/filex/`) - which is why the component takes the server
root, path included, as `apiBase`.

| Route | Why it is here |
|---|---|
| `GET \| PUT /api/files/manager/view-prefs` | one opaque JSON document per user: view mode, sort, column widths/order/visibility. On the user row rather than in the browser, because `localStorage` is per-BROWSER and a shared machine would hand the next account the previous one's arrangements. Capped at 128 KB, server-side |
| `GET /api/files/manager?action=index&path=` → `storage_info[].sort_order` | the administrator's position of each drive the caller can open (absent = not placed), beside `read_only`; the `storages` names come in that order. The right source for `config.storages[].sortOrder` in an embed. A person's own order is on their account (`/api/me/prefs`, `storageOrder`), and the explorer applies it itself - [STORAGE.md → Ordering storages](STORAGE.md#ordering-storages) |
| `GET /api/files/quota/storages` | per-storage usage, RBAC-filtered - "how full is this drive" for somebody who is not an administrator: how much of each drive the caller can open (the drive's total when they can open its root, the folders and files they were granted otherwise, [GitHub #149](https://github.com/BRF-Tech/filex/issues/149)). `{ storages: [{ name, used_bytes, file_count, coverage? }] }`. It is the right source for `config.storages[].usedBytes` in an embed; `/api/admin/storages` is the operator's |
| `POST /api/files/manager?action=newfile` | create a document: `{ path, name, type, exact_name? }`, where `type` is an `ext` from `newdoc_types` - or, for an app's row, its `key` (`app:<plugin>:<ext>`, made of the app's template, `400 UNSUPPORTED_TYPE` while the app is not running or its grant lacks the kind). Without `exact_name` the type's extension is appended when the name lacks it; with `exact_name: true` the name is the whole file name - a text type is created under exactly it (`LICENSE`, `test.conf`), and only a type with `ext_required` still gains its extension (#56). A text type named with an `ext_required` type's extension (`x.docx` as `txt`) is `400 EXT_NEEDS_TYPE`. Answers `{ path, name, ext, size, mime }`, where `ext` is the **type** the bytes were made from, not the name's extension - deliberately **not** the re-rendered listing, because a create is followed by "open the thing I just made" and the one fact the client cannot reconstruct is the final path (the name may have gained an extension). `409 { code: "NAME_TAKEN", name, suggested }` on a collision - creation is the one verb where replacing is never the intent - where `suggested` is the first free `name (n).ext` beside it (the numbering a draft saved beside a file of its name gets). With `dry_run: true` nothing is written: every refusal is the same, and a name that passes them answers `200 { dry_run: true, path, name, taken, code?, suggested? }` - `taken` is the create's own existence check (byte for byte on a case-sensitive store), and `suggested` the free name when taken. The New document dialog asks it while a name is typed (0.54) |
| `GET /api/files/manager?action=changes&path=<storage>://<folder>&since=<cursor>` | `{ cursor, changed }`: has anything under this folder changed since the cursor this caller got last time? No `since` (or a cursor from before a server restart) is always `changed`. One request instead of re-listing a tree; the sync client and the desktop app ask it every round. Same visibility rules as `index`, and a change counts only if the caller can see what it touched. Servers before it answer `501` - walk instead |
| `POST /api/files/manager?action=rename` | rename one item in place: `{ path, item, name }`, with an optional `expect` (`<size>:<mtime ms>`: `412` when the file is no longer that version). `409 { code: "NAME_TAKEN", name }` when anything already has the name - a rename never replaces it, and is not given a `-copy` name either, because the client's undo assumes the item landed exactly where it was asked to. `503 { code: "EXISTS_CHECK_FAILED" }` when the backend cannot tell. A case-only rename is allowed. With `queued=1` the rename that passes those checks is a job of the operations queue instead: `202 { op }` (kind `rename`); the explorer asks for that for a folder, from a server that lists `rename` under `capabilities.queued` |
| `POST /api/files/manager?action=rename-preview`, `rename-batch`, `rename-undo` | many items given new names as one job, its preview and its undo: [Bulk rename](#bulk-rename) |
| `/api/files/upload/resumable` and `GET /api/files/capabilities` → `resumable_upload` | a file in one request that goes on after a dropped connection, in the protocol a phone's system uploader speaks (draft-ietf-httpbis-resumable-upload). `resumable_upload` is the draft's interop version; absent where the server does not take these. Full reference: [UPLOADS.md → Resumable uploads](UPLOADS.md#resumable-uploads-an-operating-system-speaks) |
| `GET /api/files/capabilities` → `push_kinds` | the kinds of device `POST /api/notifications/push/subscriptions` takes here: `webpush` (a browser), `unifiedpush` (the Android app) and, where the server has a relay to Apple, `apns` (the iPhone app). Absent on an older server, which takes browsers only. Reference: [NOTIFICATIONS.md → Web Push](NOTIFICATIONS.md#web-push) |
| `GET /api/files/capabilities` → `queued` | the changes this server runs as jobs of its operations queue when asked with `queued=1`: `rename` (above), `restore` (`POST /api/files/manager/restore?queued=1` with `{ node_ids }`) and `purge` (`DELETE /api/admin/trash/{id}?queued=1`), see [TRASH-VERSIONING.md](TRASH-VERSIONING.md#trash-endpoints); and `rename-batch`, the [bulk rename](#bulk-rename), which is always one. Absent on an older server, which changes inside the request: ask it the old way |
| `/api/files/e2e/vault/*` and `GET /api/files/capabilities` → `e2e_vault` | the vault, encryption level 3 ([E2E-VAULT-FORMAT.md](E2E-VAULT-FORMAT.md)): `create`, `state`, `list`, `lock` (`renew`, `release`, `break`), `PUT pack`, `PUT index`, `delete` and `prefs`, with the write lock's token in `X-Filex-Vault-Lock`. A pack is up to 16 MiB and an index file up to 64 MiB of request body - a proxy that caps bodies must let those two through. `e2e_vault` is always present and `true` only where the API answers (`FILEX_E2E_VAULT`); while it is `false` every route answers `404 VAULT_DISABLED`. Full reference: [BACKEND.md → Vault](BACKEND.md#vault-encryption-level-3) |
| `/api/files/drafts` | a new document is a **draft** until its first save (#71): `POST` makes one (the `newfile` body), `GET` lists the caller's own (`{ drafts, count, limit }`), `GET …/count` is the panel's badge, `POST …/{key}/save` puts it in its folder - `409 TARGET_TAKEN` with a `suggested` free `name (2).ext` when the name is taken, never a replace - and `DELETE …/{key}` discards it into the trash. A person's own, only: an app token or a caller confined to a root gets `403 DRAFTS_UNAVAILABLE` and keeps using `newfile`, and `capabilities.drafts` says which a caller is. Full reference: [BACKEND.md → Drafts](BACKEND.md#drafts); what a person sees: [ONLYOFFICE.md → Drafts](ONLYOFFICE.md#drafts-nothing-is-in-the-folder-until-you-save) |
| `/api/files/saved-searches` and `GET /api/files/capabilities` → `saved_searches` | saved searches (0.69): `GET` the list, `POST` one, `PUT …/{id}`, `DELETE …/{id}`. A person's own, like drafts: an app token or a caller confined to a root gets `403`, and `capabilities.saved_searches` (`false` for them) says so before anything is asked; the explorer then keeps the browser's own list. Full reference: [BACKEND.md → Saved searches](BACKEND.md#saved-searches) |
| `POST /api/files/ops/{id}/pause`, `…/resume`, `…/retry` | the operations center's controls for a copy or a move between two storages (0.69), and `resume` for a job of any kind the server put on hold (`error_code: job_on_hold`); each op row's `can_pause`, `can_resume` and `can_retry` say which this caller may press. Full reference: [BACKEND.md → Transfer controls](BACKEND.md#transfer-controls) |
| `POST /api/files/archive/download` with `mode: "drag-zip"` and `GET /api/files/capabilities` → `drag_zip` | a folder or several rows dragged out of a browser as one ZIP (0.69): the link is a `/z/<ticket>` under the API base, like an archive's ([Dragging a folder or selection](#dragging-a-folder-or-selection)) |
| `/api/files/plugins/ui/{plugin}/{view}/coedit/*` and `GET /api/coedit/ws` | editing together (0.56, an app with `files:co-edit`): the frame's join, appends, lease, blobs and leave, and the member's own socket (a WebSocket upgrade, opened with the ticket the join answered - like `/api/ws`, a proxy must pass the upgrade). An appended entry is up to about 3 MiB of JSON and a blob up to the session's budget (256 MiB by default) - a proxy that caps bodies must let those through. Without them an app edits alone. Full reference: [APP-PLUGINS-API.md → Editing together](APP-PLUGINS-API.md#editing-together-coedit-056) |
| `/api/files/coedit/*` | editing a **text** together, without an app: the same relay and the same socket. Full reference: [BACKEND.md → Editing a text together](BACKEND.md#editing-a-text-together) |
| `GET /api/files/capabilities` → `newdoc_types` | the document types **this build** can create, from a template registry compiled into the binary. Each row is `{ ext, group, mime, requires, ext_required }` - `ext_required` is `true` where the editor finds the file by its extension (office, diagrams) and `false` for text, which may be named anything (#56). Published to anonymous callers too: it is a static property of the build and names no host. A **signed-in person** is also told the rows running apps add (`new_documents`): `{ ext, key, group: "app", requires: "app", ext_required: true, app: { plugin, view, label } }` - never an anonymous caller or an app token |
| `GET /api/files/capabilities` → `newdoc_withheld` | the line New document shows when a whole family of `newdoc_types` cannot be offered (#217): `{ onlyoffice, drawio }`, one sentence per service, in the reader's language (the account's, then `Accept-Language`), plus `admin` - where to set it up - for a caller who can (`caller_admin`). The client decides which family is missing: one whose service it cannot reach **and** none of whose kinds an app's row makes; the words are the server's |
| `GET /api/files/capabilities` → `home_folder` | the signed-in person's own folder, as `<storage>://<path>` (the New accounts setting's *folder of its own*, [RBAC.md → A folder of its own](RBAC.md#a-folder-of-its-own)); absent when there is none. The folder is stored under the account's uid; an explorer shows the row and the path segment that are this folder by a name people read ("My folder"), and keeps the stored path for every request |
| `GET /api/files/capabilities` → `home_folders` | the other people's own folders the caller can see (an administrator, someone a folder or something inside it is shared with), as `{ "<storage>://<path>": "<owner's name>" }`; absent when there are none. Nobody else is told a name, or that such a folder exists. An explorer shows these folders by their owners' names wherever it would print the uid (rows, path segments, Location, search hits) ([RBAC.md → A folder of its own](RBAC.md#a-folder-of-its-own)) |
| `GET /api/branding` → `sso_label` | the operator's text for the sign-in page's SSO button (settings key `branding.sso_label`, tenant-overlaid like the rest of branding). Empty means the translated default |
| `GET /api/me/custom-css` | the operator stylesheet (settings key `ui.custom_css`), **behind authentication** and `no-store`: `{ css, enabled }`, already sanitised and already wrapped in its `@scope` guard. ⚠ It used to ride `GET /api/branding`, which is public - so it reached anonymous visitors and the sign-in form. The `custom_css` field is **removed** from that payload rather than emptied, so a client still reading it fails loudly instead of quietly rendering nothing. Off by default (`ui.custom_css_enabled`); see [INTEGRATION.md](INTEGRATION.md#operator-custom-css) |

#### Bulk rename

Many items of one storage, given new names by a rule. The server makes the
names, for the preview and for the rename alike; a client never works one out.

`POST /api/files/manager?action=rename-preview` renames nothing. A key that
may only read can ask it.

```json
{
  "items": [{ "path": "docs://Photos/IMG_1.jpg" }, { "path": "docs://Photos/IMG_2.jpg" }],
  "rule": { "mode": "number", "name": "Holiday", "start": 1 },
  "tz": "Europe/Istanbul"
}
```

`items` are numbered in the order they are sent. The `rule`:

| `mode` | Fields |
|---|---|
| `number` | `name` (empty: only numbers), `start` (0 or more; 0 when absent), `digits` (at least this many; 0 or absent: three, or more when the last number needs it) |
| `replace` | `find` (required), `replace`, `match_case`, and `extension` to let it change a file's extension too |
| `date` | `date`: `modified` or `today`; `position`: `before` or `after` the name; `format`: `iso` (2026-12-31), `compact` (20261231) or `dmy` (31.12.2026). `tz` is the zone the date is written in |

The answer has a row for every item, and `plan`, which names this preview:

```json
{
  "items": [
    { "path": "docs://Photos/IMG_1.jpg", "name": "IMG_1.jpg", "new_name": "Holiday 001.jpg", "changed": true },
    { "path": "docs://Photos/IMG_2.jpg", "name": "IMG_2.jpg", "new_name": "Holiday 002.jpg", "changed": true,
      "problem": "taken", "problem_text": "…" }
  ],
  "changed": 2, "problems": 1, "plan": "…"
}
```

`changed: false` is an item the rule leaves as it is. `problem` says why an
item cannot have its new name, and `problem_text` says it in the reader's
language: `taken` (something else has the name and keeps it), `duplicate` (two
items would get it), `missing`, `nested` (it is inside another item of the
list), `blank` (no name would be left), `encrypted` and `encrypts` (names in an encrypted folder are made by
the browser; a new name may not make a file an encrypted one), `no_date`,
`forbidden`, `unchecked` (the storage did not answer), and the codes a rename
of one item is refused with, such as `name_not_allowed`, `name_too_long`,
`reserved_name` and `permission_denied`. An undo adds `replaced`: another item
is at the name now. A name another item of the list is giving up is free.

`POST /api/files/manager?action=rename-batch` takes the same body with the
preview's `plan`, and answers `202 { op }`: one job (kind `rename-batch`) of
the operations queue. `409 rename_plan_changed` means the names would now be
others than the ones previewed, `409 rename_conflicts` that an item has a
problem; both carry the new `preview`, and nothing was renamed. At most 1,000
items (`413 rename_too_many`). Should a name be taken between the preview and
the job, that item keeps its old name, the job ends as `partial` and says
which. Items that take each other's names (a swap, or a ring of more) are
renamed together or not at all: when one of them cannot go on, the others get
their old names back. If an old name is somebody else's by then, the item gets
a free one beside it (`a (2).txt`) and the job says so
(`error_code: rename_left_name`).

The job **cannot be cancelled once it runs**; while it is queued it can. It
holds its place in the line the server renames, restores and deletes for good
in: one such job runs at a time, so another person's queued folder rename waits
until this one is done.

`name`, `find` and `replace` hold at most 255 characters each
(`400 rename_rule`), and the body at most 4 MB.

`POST /api/files/manager?action=rename-undo` with `{ "op": <id> }` puts the
names of a finished job back, as another job. Only for the account that made
the rename, and only after it went through as a whole (`404` or `409
rename_undo_gone` otherwise). Everything is asked again: when an old name has
been taken since, another item is at the new one, or the right to rename is
gone, it is `409
rename_undo_blocked` with the `preview` that says so.

### Going back to an earlier moment

`/api/admin/rewinds` takes a storage or a folder back to how it was at a
moment, in two steps: a preview, then a run over the files selected in it
([BACKEND.md](BACKEND.md#going-back-to-an-earlier-moment),
[TRASH-VERSIONING.md](TRASH-VERSIONING.md#going-back-to-an-earlier-moment)). It is
an administrator's, and no component calls it. A host that shows the
operations queue meets its jobs there as `rewind-preview` and `rewind`: they
have no destination, and each says in its own words where it stands.

### File locks

Who has a document open for editing. A client that is about to edit a file takes a lock on
it, renews it while the file is open and lets go of it at the end; whoever comes next is
told who has it, and opens the file for reading. WebDAV clients take the same locks
([WEBDAV.md](WEBDAV.md)).

| Endpoint | |
|---|---|
| `POST /api/files/locks` | `{ path, client: "mount", label, device }` → `{ token, lease_seconds, renew_seconds, release_seconds, expires_at }`. `release_seconds` is how long to keep the lock after the last program closed the file. Asks what changing the file asks (`files.modify`, or `files.create` where there is no file yet). `label` is the computer's name and `device` (optional, up to 64 characters) a random id it keeps, which tells two computers of one name apart; both are shown to the holder alone. |
| `POST /api/files/locks/renew` | `{ tokens }` → `{ locks }`, one entry per token: `{ token, expires_at }`, or `{ token, lost, by?, message }` with `lost` one of `expired`, `broken` (somebody ended it), `taken` (it ran out, and somebody else has the file) and `denied` (you may no longer change the file). |
| `POST /api/files/locks/release` | `{ tokens }` → `204`. |
| `GET /api/files/locks?path=` | `{ lock, inside }`: the lock on a file, `null` when there is none, and for a folder the locks on what is in it. Only of files the caller may open. |
| `POST /api/files/locks/break` | `{ path }` → `{ broken, refused }`: ends somebody's lock. For the holder, the owner of the file or of the folder, and an administrator; written to the audit log as `file.lock_break`. |

- `423 file_locked` carries `holder` (`{ name, mine, since }`), `since` and a `message` in the
  reader's language. The same person at a second computer gets it as well, with `mine: true`
  and where the file is open: the two would overwrite each other like anybody else.
- While somebody who may change a file is in its [editing session](BACKEND.md#editing-a-text-together),
  the session holds this lock, in the name of one of them, and lets go of it with the last one.
  A mounted drive then opens the file for reading and says who has it.
- A lock taken here lasts 3 minutes and is renewed every minute, so it ends by itself when a
  computer is switched off.
- ⚠ A lock **warns**. Uploading, renaming or deleting a locked file through the API is not
  refused; the file's versions keep what was there.
- `501 file_locks_off`: the server has them switched off (**Admin → General**;
  `capabilities.file_locks` says so beforehand). `404`: an older server. `503
  file_locks_unavailable`: the locks cannot be read right now. In all three a client opens the
  file without a lock.
- In a folder listing, in search and in the starred, recent and tag views a file somebody is
  editing has `editing: { name, since, mine }`.
- `inside` is filled for a folder only.

**What renewing costs.** Send all your tokens in one `renew` request each minute, as
`filex mount` does. The server gathers the renewals of 0.2 seconds and writes them in one
transaction for each storage, one storage after the other, on a single database connection.
For 2,500 people with three documents open each, worked out and not measured:

| | |
|---|---|
| locks held | 7,500 |
| `renew` requests | about 42 a second |
| lock rows updated | about 125 a second |
| transactions, all in one storage | at most 5 a second |
| transactions, spread over 350 storages | at most 42 a second (one for each request) |
| the same with a transaction for each lock | 125 a second |

Each request also reads the account, its token, its access to the storages and its locks,
and notes when the token was last used, like every API request. SQLite writes one
transaction at a time for the whole server: use PostgreSQL or MySQL at that size.

### Conflict copies

`POST /api/files/conflict-copy` `{ path, copy, theirs }` → `204`. For a client that saves
files itself, as `filex mount`, folder sync and Files On-Demand do: it met somebody else's
newer save of `path` and kept both, the second one in the same folder as `copy`
(`plan (conflict 2026-12-20 15.04).docx`, or `plan (server copy 2026-12-20 15-04).docx`
from a folder sync). The server tells the person who saved first, in
their own language, which of the two is theirs: `theirs` is `name` when theirs kept the
document's name and `copy` when it is the copy.

- Call it right after the copy is made, and with `copy` before your own version takes the
  name: who saved first is the server's own record of the last save under that name. The
  answer is `204` whether somebody was told or not. Nobody is when it was you, when it is
  not known who it was, or when they may no longer read the files.
- `copy` has to be a file you made in the last 10 minutes, else `404`, and be named like
  that exactly, else `400`. Each copy is told about once, and one person hears of one
  document once a minute at the most, and of five documents a minute; the rest is not said. An older server answers `404`.

### Downloading a selection is two requests

One streamed archive, minted and then fetched - and it is split in two for a
reason that is not going away. A download has to be a **navigation**: fetching
an archive and handing the browser a Blob buffers the whole thing in the tab,
which a multi-gigabyte selection cannot survive. But a navigation is a `GET`,
a `GET` cannot carry 300 paths in its URL, and it cannot carry an
`Authorization` header either - which is how a proxied embed authenticates.

```
POST /api/files/archive/download   { "paths": ["main://a", "main://b/"], "name": "Invoices" }
  → { url: "/z/<ticket>", ticket, name, files, bytes, signature, withheld, expires_at }
GET  /z/<ticket>                   ← a navigation; streams the ZIP
```

- **The mint holds all the authority.** Every path is resolved, checked against
  the caller's tenancy and their ≥ viewer grant, and every selected folder is
  walked *server-side* with that same grant applied to each descendant. What
  the ticket carries is the finished member list; the client's list is an
  opening request, never the answer.
- **The redeem is public and credential-free by design** - the same reasoning
  as `/u/{ticket}` uploads. The ticket is not a credential for filex: it is
  unguessable, it authorizes exactly one archive, it expires in minutes and it
  is consumed on use. Nothing is written into storage and nothing is buffered
  in the tab; a 700 MB archive costs the server under a megabyte of memory.
- Refusals at the mint: `403` a named path is not readable by this caller, or
  lies outside a `root:`-confined token's folder · `404` the storage is not
  this tenant's · `409` the selection resolved to no readable file at all ·
  `413` more members than the cap. The `409` matters - an empty ZIP arriving as
  a "successful" download is the kind of thing people file bugs about six
  months later.
- `"empty_folders": true` puts a folder that holds nothing into the archive as
  an entry of its own. A selection of empty folders is then an archive, not a
  `409`. `files` counts files only.
- `signature` names what the archive holds: the first 16 hex digits of the MD5
  of one line per entry, sorted by the bytes of its name - name, size and
  modification time in Unix seconds, with a zero byte between them and a line
  feed after (an empty folder is its name with `/`, 0 and 0). A client that has
  a copy of the folder compares instead of downloading it again.
- `withheld` counts the files the caller sees and may not download, which the
  archive leaves out; it is absent when there are none.
- The answer says what was minted: `mode: "zip"`, and `ttl_seconds` - the
  ticket's life from now, so a client never compares its clock with the
  server's.
- ⚠ `url` is **relative to the server root** - the address `/api/…` hangs
  off - not to the host. Join it onto your API base without dropping its
  path: `https://example.com/filex` + `/z/<ticket>` for a filex served under
  `/filex` ([base path](CONFIGURATION.md#base-path)), `/your/files` +
  `/z/<ticket>` behind a host proxy. `new URL(url, apiBase)` gets this wrong -
  a root-relative path replaces the base's whole path. The same holds for a
  listing's `thumb_url`.

#### Dragging a folder or selection

Send `POST /api/files/archive/download` with `mode` set to `drag-zip` and
`paths` set to the selected files or folders. The response includes a
single-use URL, the ZIP name and a 60-second lifetime. The explorer asks for
it when the mouse button goes down on the rows (the press that may start a
drag), never on a hover or a selection change, and only for at most
`capabilities.drag_zip.max_paths` rows (above it the answer is `413`);
`drag_zip` is absent for an anonymous caller and on an older server. When the
browser fetches the URL at drop time, the server checks access again, walks
the selection and streams one ZIP. An embedded client must forward the
returned URL under its base path.

#### A single file: the drag-out link

```
POST /api/files/archive/download   { "paths": ["main://docs/a.pdf"], "mode": "file" }
  → { url: "/z/<ticket>", ticket, name: "a.pdf", files: 1, bytes, expires_at,
      mode: "file", ttl_seconds: 60 }
GET  /z/<ticket>                   ← the file's own bytes; attachment, no-store
```

The same mint, store and redeem, for the one thing a plain download URL cannot
do: a page that signs with a **bearer** handing a `DownloadURL` to the browser's
drag-out, whose download stack sends no `Authorization` header. What differs
from an archive ticket:

- **Exactly one path, and a file.** A folder is `409 {"code":"IS_FOLDER"}`:
  use `drag-zip` for a folder or a selection of multiple items.
- **A minute, once.** `ttl_seconds` is at most 60; `expires_in_seconds` may
  shorten it, never lengthen it. A lapsed link is `410`, a used one `404`.
- **Re-judged at the redeem, as its owner.** An archive ticket carries the
  member list its mint authorized; a file link asks again at the drop: the
  account can still sign in (enabled, its tenant not suspended), the token it
  was minted with is not revoked, the request arrives on the tenant host it was
  minted on (`403`), the storage is still the owner's tenant's (`404`) and the
  owner still has ≥ viewer on the file (`403`). A refusal consumes the link; a
  server-side failure (`5xx`) does not, so the same drop can be retried.
- **Audited at the redeem**: `file.download_link` when the download starts,
  `file.download_link_refused` with a `reason` (`account` · `token` · `host` ·
  `storage` · `acl`) when it is refused. The link itself never goes into the
  row. Minting is not audited - it happens on hover.
- ⚠ **Check `mode` in the answer.** A server that predates it ignores the field
  and mints a ZIP of the one file; `requestFileLink(api, path)` (core
  `lib/downloadSelection`) answers `null` for that rather than hand the desktop
  a zip named like the file.

Why the explorer mints on hover: `dragstart` must fill the dataTransfer
synchronously - it is writable during that event and never after - so a link
asked for when the drag starts is always too late. `createDragLinks` (core
`lib/dragOut`) asks when the pointer rests on a file row or a ⌘K result and
again on the press, keeps one mint in flight (a sweep across forty rows is two
requests), hands each link out once, and drops one in its last seconds. A drag
that beats the mint carries no `DownloadURL` - never a URL that would 401.

`downloadArchive(api, paths, { name })` does both halves, and navigates through
a hidden iframe rather than `window.open` (a popup by then - blocked) or
`location.href` (which walks the user off the page if the server ever answers
with an error body instead of an attachment).
