# Features

Every feature of filex, one entry each: how it behaves, its limits and the guide
that documents it. The [README](../README.md) is the short tour, with pictures;
[Installation](INSTALLATION.md) gets a server running in a few minutes.

- [The explorer](#the-explorer)
- [Viewers, editors, search and thumbnails](#viewers-editors-search-and-thumbnails)
- [Storage and protocols](#storage-and-protocols)
- [Sharing and protection](#sharing-and-protection)
- [People and access](#people-and-access)
- [Desktop app, phone and CLI](#desktop-app-phone-and-cli)
- [Embedding](#embedding)
- [Apps](#apps)
- [AI agents and MCP](#ai-agents-and-mcp)
- [Running it](#running-it)

## The explorer

- **A browser client for your users, not just for you** - hand someone a `user` or
  `viewer` account and `…/drive` and they get the file manager itself: their storages,
  uploads, sharing, search, the editor. No admin panel to walk through, no separate
  frontend to deploy. `…/admin` is the operator's door to the same app.
- **The shell** - one layout, for the operator and the end user alike, in the admin app, the desktop app and every embed: a top bar spanning the full width with the collapse control and the product mark at its left edge, one **search field** whose ⌘K / Ctrl+K chip hands the query to the command palette (the field searches this folder; the palette is where "everywhere", saved searches and commands live), a primary **+ New** menu (upload files · new folder · **new document** · request files), a **Type · Owner · Modified · Size** filter row under the breadcrumb, **Folders** and **Files** as labelled sections in grid view, an info panel split into **Details** (with "People with access" and a share-link row) and **Activity** (version history and comments), and a **storage line** under the navigation. Theme, palette, language, density, the time zone, the start page, the keyboard shortcuts and the notification switches all live in **user settings**, reached from the avatar, in two parts that say where each is saved: **Account** (the same wherever you sign in - the web app and the desktop app keep your theme, palette, density and language there, not in the browser) and **This device** (the start page, one click or two, the keyboard shortcuts, this device's notifications); *Restart the tour* is in the avatar menu. Nothing is removed from the build - an embed, which has no settings dialog, keeps a "⋯" menu that still holds them ([docs/INTEGRATION.md](INTEGRATION.md)).
- **Home, inside the shell** - the landing view for everybody, admins included: your storages, what you opened last and what you starred, as cards in the content area with the same navigation panel and the same header as the files. Moving between Home and a folder changes the content and nothing else. An operator who would rather land on the admin dashboard chooses it in their profile settings.
- **Navigation panel** - the **+ New** menu as the primary action, the destinations Home / My files / Shared with me / **My shares** / Recent / Starred / **Drafts** / Trash, the storages you can see (one somebody shared with you simply appears there: one click, no mount instructions) - **in your own order** (drag a row, or Move up / Move down / Sort by name from its menu; kept on your account), else in the order the administrator set on the Storages page ([docs/STORAGE.md](STORAGE.md#ordering-storages)) - an **Apps** section when an installed app has a home screen, and **Connections** + **API keys**: the per-protocol guides and the self-service token manager, opened from inside the explorer so an embedded copy's users can mint the credential WebDAV/FTPS/`filex mount` ask for instead of asking an administrator. Collapsible to an icon rail (remembered per browser) from the top bar, a drawer instead of a column under 560px. On by default in the web app, the desktop app and every embed; `uiProfile: 'simple'` additionally turns off the tab strip, the split pane, the gallery view mode and the "Connections" surface without removing any of them from the build ([docs/INTEGRATION.md](INTEGRATION.md)).
- **A listing that behaves like a table** - resize a column, hide one, drag one to a new place; the table scrolls sideways rather than dropping a column when it runs out of room, and the actions column stays pinned to the right. Where there is no room for a table at all - a phone, the details panel - each row puts its other values on a line under its name, each with its column's name and " · " between them, the way a phone's file manager does, and every table in the product does the same. Sort by name, type, date or size, in either direction, and **the grid and the list obey the same sort**. Sorted by date, all three views group the rows under **Today · Yesterday · This week · This month** and then month by month, in **your** time zone rather than the browser's.
- **A folder remembers how you left it** - optional, from user settings: the view mode and the sort of each folder you actually set up, kept **per person on the server** so they follow you to another machine and to the desktop app, and never leak to anyone else looking at the same folder. Off by default, in which case your last choice simply applies everywhere ([docs/INTEGRATION.md](INTEGRATION.md)).
- **Pause, resume and retry a copy or move between storages** (0.69) - from the operations center (the badge at the bottom right, or **Operations** in the ⌘K palette). **Pause** stops a transfer at a file boundary: the files already under way finish, then it waits as *Paused*. **Resume** carries on from the job's own record, keeping every file it had already checked and that neither side changed since, and **Retry** starts a failed, partly done or cancelled transfer again the same way. A move of several items decides each one alone: what was carried is removed from the source, what failed stays there and is named. Anyone who sees a transfer may pause it; only the person who started it resumes or retries it, and the buttons appear only where the server allows them. A copy whose size is known and would not fit your quota or your tenant's is refused when it is submitted; moving your own files never is. The badge shows while work is running or an error waits to be dismissed, and also lists the desktop app's sync and drag-outs; finished jobs are cleared from the server after 30 days ([Transfer controls](BACKEND.md#transfer-controls)).
- **Import from Nextcloud** - from the New menu or your account settings, by anybody who may add files to a folder; no administrator makes a storage first. You sign in at your own Nextcloud, in its own page (two-factor sign-in and single sign-on included), choose a folder there and one here, and what happens when a file is already here: skip, replace or keep both. The copy runs in the background, shows in the operations center, carries on after a server restart, keeps modification times, and at the end names every file it could not bring. Running it again copies only what is new or changed. Nothing is written or deleted in the Nextcloud. The app password it gets is stored sealed and deleted when the import is complete unless you ask to stay connected. Administrators can switch imports off, and addresses on the internal network are refused until they allow them ([IMPORT-NEXTCLOUD.md](IMPORT-NEXTCLOUD.md)).
- **Rules and scheduled jobs** - when a file arrives in a folder, or every hour, day or week: tag it, copy it, move it, put it in the trash or tell you. Everybody makes their own in their account settings or from a folder's menu, for files chosen by name, extension, size and age, and sees in a preview how many files fit before saving. A rule acts with its owner's permission at that moment and stops, saying why, when that is gone. One that puts files in the trash waits for an administrator's approval, and again after every change. Administrators see everybody's rules, what each did to which file, and can switch any off ([RULES.md](RULES.md)).
- **A SHA-256 for every file** - recorded while the bytes are written, on every surface, and shown with a copy button in the details panel, in the API and to agents. An upload that declares its checksum is refused when other bytes arrive, before anything is replaced; the web app, the desktop app and the CLI declare theirs. A file changed outside filex says its checksum is out of date instead of showing a wrong one ([Checksums](UPLOADS.md#checksums)).
- **Damaged file check** - reads the stored files again in the background, at a rate you set, and tells administrators about files that no longer match their recorded SHA-256. Off by default ([Protection](PROTECTION.md#damaged-file-check)).
- **Who owns a file** - every node carries its owner, the listing has an **Owner** column and the filter row an **Owner** entry, and quota counts against the owner rather than whoever last touched the file.
- **Open the way each device expects** - with a **mouse**, a single click selects and a **double click opens** (Enter opens the selection) - the classic file-manager gesture, and a per-viewer preference (`ExplorerConfig.openTrigger`, default `'double'`; the desktop app, like the web app, exposes it as **User settings → Preferences → This device → Open files with**, and `'single'` restores one-click open). An administrator can set the server's default in **Admin → General → Open files with a single click**: it applies when the host or the person chose nothing, and a person's own choice still wins. On a **touchscreen** a tap always opens - there is no hover-to-select. On every device the **checkbox** is the one click or tap that selects (Shift extends the range) and a right click or long press opens the menu; list rows, grid cards and gallery tiles all carry it. On a touchscreen a card's box is always on screen, as a row's is; with a mouse it shows on hover and on every card once something is selected.
- **Swipe a row on a phone** - in the phone list, drawing a row sideways uncovers **Share**, **Move** and **Delete** beside it (what you may do with that item, no more). Swiping alone never runs anything, and Delete still asks. The actions are for that one row: what you have ticked stays ticked. Right-to-left languages swipe the other way, a swipe from the screen's edge stays the phone's own back gesture, and the same actions are in the row's ⋮ menu and on a long press.
- **Folders that open while you drag** - hold a dragged file or folder over a folder - a row, a card, a crumb of the path above the listing - and after a moment it opens, so an item goes three folders down, or back up through the path, in one drag; let go and it lands in the folder that opened. Files dragged in from your computer do the same and are uploaded where they land. A line filling along the folder's edge shows the wait; its length (*Quickly*, *After a moment*, *Slowly*) or *Off* is **User settings → Preferences → Open folders while dragging**, kept on your account. A folder never opens under its own drag, and with reduced motion the line is drawn without moving ([docs/UPLOADS.md](UPLOADS.md#folders-that-open-under-a-drag), [GitHub Discussion #104](https://github.com/BRF-Tech/filex/discussions/104)).
- **Rename many at once** - select several items and choose **Rename all…** in the menu or the selection bar, or press **F2**: number them with a name of your own ("Holiday 001"), replace a piece of text, or put a date (when each was modified, or today) before or after the name. The preview lists every new name in the order on screen, made by the server the same way the rename makes them; a name that is taken, given twice or not allowed is marked with its reason and nothing is renamed until it is resolved. Names that take each other's place work too (1, 2, 3 numbered from 2). It is one job of the operations center, up to 1,000 items of one storage, with **Undo** in the message that says it is done, for the eight seconds that message stays; there is no Undo in the operations center. Once it runs it cannot be cancelled. File extensions stay unless you ask. Not inside an encrypted folder: names there are made by your browser, one at a time.
- **Keyboard, and it says so** - every verb in the right-click menu and the toolbar prints the key that runs it, read from the registry so it follows a remap. Thirty-two actions are remappable from *Shortcut settings* (stored per browser); the handful of combinations a browser takes for itself, like `Ctrl+W`, are refused with a reason instead of stored as a key that would never fire.
- **Tabs, themes & deep links** - several folders open side by side, light/dark/auto theme, and an address bar that tracks the open folder so a pasted link lands there. Eight palettes ship in the theme gallery, each one a map of the `--fe-*` tokens rather than a second stylesheet, so a host page or an embed can pick one - or set its own values - without forking any CSS; an operator can add their own (see *Appearance*).
- **Appearance: your colors, everywhere** - the admin panel's **Appearance** screen composes named themes - twelve colors for light and for dark, a corner radius, a font stack - previewed as you type, and makes one the **instance default**. The text on a colored button is chosen by contrast rather than assumed to be white, the rest of the palette is derived on the server, and the theme reaches the sign-in page and every public link - in its own tones, or in colors you give those two pages of their own - because branding that stops at the login is not branding: a signed-out page wears the instance default, never the palette of whoever last used that browser, and a signed-in person's own pick wins. A signature request from your instance carries your name, not filex's. Themes export and import as one JSON file. A **custom stylesheet** is the dangerous tool beside it, and it is off until you switch it on, never served to anyone who is not signed in, cannot fetch anything, and cannot reach the screen that turns it off ([docs/INTEGRATION.md](INTEGRATION.md#themes)).
- **One table, everywhere** - there is one table left in filex, the explorer's, and every other list is it: the admin panel's menus, **My shares**, an app's own screens. Each freezes its first column on the left and its actions on the right, resizes, reorders and sorts the same way, and ends each row in **one pinned Actions menu** holding everything that row can do - the same menu the explorer's ⋮ opens, so a second table cannot drift away from the first. An installed app with a home screen gets its own row under **Apps** in the panel's navigation. Lists follow the same rule: there is **no native dropdown** left, every choice is filex's own list (or a strip of buttons for two to four answers), drawn in your theme, in dark mode and right to left, with a phone's touch targets and the keyboard you expect ([No native dropdown](CONTRIBUTING.md#no-native-dropdown---one-list-control-in-core)).
- **Take a selection with you** - pick several files and folders and **Download** streams them as one archive, built on the fly: no temporary file is written into your storage, nothing is buffered in the tab, and a 700 MB archive costs the server under a megabyte of memory. **Move to** and **Copy to** open a folder chooser that spans every storage and refuses a destination you cannot write to - server-side, not just in the dialog.
- **Uploads and transfers that say how long** - a large upload goes in chunks and picks up where a dropped connection or a reloaded tab left it ([docs/UPLOADS.md](UPLOADS.md)); since 0.73.1 a large file dropped into a file request goes in parts as well, and a dropped connection costs it one part, so a proxy's body limit no longer stops it ([A file request drop in parts](UPLOADS.md#a-file-request-drop-in-parts)). A phone's own system can send a file in one request that goes on from the byte it stopped at, also while the app that started it is not running: filex speaks Resumable Uploads for HTTP, the draft protocol of Apple's background uploads (0.74, [resumable uploads an operating system speaks](UPLOADS.md#resumable-uploads-an-operating-system-speaks)). Every row that moves bytes says how fast and how long is left (*12.4 GB / 40 GB · 85 MB/s · ~6 min left*, with the average speed and the time it has run on hover), never "0 B/s" or an endless time: a transfer that stops says *stalled*. The server's own write of an upload into its storage says how far it has got (*Saving · 40% · 120 MB/s · ~2 min left*), and the badge says the time left for everything running, files of the same pick still waiting their turn included (*File 3 of 5*). The admin panel's tray measures by the same rule ([Staged uploads](UPLOADS.md#commit)).
- **New document** - create a Word, Excel, PowerPoint or OpenDocument file, or any text or code format, from the **+ New** menu: name it - any name, `LICENSE`, `Makefile` or `test.conf` included - choose where it goes, and it opens in the editor that handles it. The templates are real, minimal, valid documents compiled into the binary, so this works on an install with no office suite at all; a type this deployment could not then open is not offered in the first place, and the dialog says why - in the server's words, naming a family only when nothing here makes any of its kinds, so an office editor app's Word, Excel and PowerPoint rows stand without a word about a document server. A new document is a **draft** until its first save: nothing appears in the folder until you press Save (a name taken in the meantime is asked about - `report (2).txt`? - never replaced), closing it asks *Save to disk / Keep in Drafts / Discard*, and **Drafts** in the navigation panel keeps the ones you are not done with, visible to nobody else - 50 per person by default, set on the admin Protection page ([docs/ONLYOFFICE.md](ONLYOFFICE.md#drafts-nothing-is-in-the-folder-until-you-save)).
- **Archives in every common format** - make, open and extract ZIP, 7z, TAR and its
  gzip/bzip2/xz forms (RAR where the server's 7-Zip has it), with a password for ZIP and
  7z, as a background job with progress. Links and devices inside an archive are refused
  before anything is written, and size and entry limits stop an archive bomb at the
  limit ([docs/ARCHIVES.md](ARCHIVES.md)). Contributed by Alex (@ahjephson).
- **Tags, personal or your team's** - a tag is either **personal** - yours
  alone, never named to anybody else - or a **team** tag shared inside the
  tenant, which takes edit permission on the file to add or remove. A tag opens
  every file carrying it, from every folder they live in, and `tag:` narrows a
  search. Capitals are kept as typed.
- **Folder colors and icons, yours or the team's** - a folder may carry a color and
  an icon: one of filex's sixteen emblems, or an SVG a person gives, drawn on the folder
  rather than instead of it. Like tags there are two: one **just for you**, which anybody
  who sees the folder may set and only they see, drawn over the one **for everyone**,
  which takes edit permission on the folder. filex keeps it in its own catalogue, never in
  the folder or the storage, so a read-only storage takes one too; it follows a rename or
  a move inside the same storage, and it is drawn the same way in the list, the grid and
  the gallery, with folder previews on or off, in the folder peek, the details panel, the
  command palette and the folder chooser (Move to, Copy to, save-as), in the web app, the
  desktop app and every embed, light and dark. A person's SVG passes a strict allowlist (shapes and paths,
  16 KiB) or is refused whole, never cleaned, and is painted as a one-color silhouette.
  Choosing one is an app's work, with the permission `folders:look`: the right-click
  **Folder color…** comes with the [Folder colors](https://github.com/BRF-Tech/filex-folder-colors) app
  ([thumbnails.md → Folder appearance](thumbnails.md#design-notes-066-folder-appearance),
  [for app authors](APP-PLUGINS-API.md#folder-appearance-066-permission-folderslook)).
- **Real-time collaboration** - presence bar with live avatars + focus (a profile picture set once on the account, shown for every client signed in as you), instant file-change updates over WebSocket in the native UI *and* in embedded contexts (short-lived ticket auth), polling fallback. One write is announced the moment it lands; a burst (a zip extraction, a folder upload, an NFS client writing chunk after chunk) is merged into one frame per window so the folder stays live without flooding the page ([docs/REALTIME.md](REALTIME.md)). A file on screen follows its new versions: a picture, a PDF or a text somebody is reading is loaded again where they were, and what is typed is never replaced. Several people can edit one text at once in the built-in editor (0.76): code, Markdown and plain text, in ordinary folders and in unlocked encrypted ones, with everybody's cursor on screen, an undo of your own, and what you typed kept through a lost connection; `filex coedit` joins from a terminal with your own editor ([Texts](E2E-OFFICE.md#texts), [`filex coedit`](CLI.md#filex-coedit---editing-a-file-together)). Editing other kinds together is an app's, through the same relay ([Editing together](#apps)).
- **Who is editing a document** (0.75) - while a program has a document open through WebDAV or
  `filex mount`, the explorer marks the file and its details say who has it and since when;
  the next `filex mount` or WebDAV program is refused the write instead of finding out at the
  save. The explorer, SFTP, FTPS and S3 can still write it: there the mark tells people and
  does not stop them. The file's owner and an administrator can take the lock away
  ([in a mount](CLI.md#who-is-editing-a-document), [over WebDAV](WEBDAV.md),
  [the API](API.md#file-locks)).
- **Notifications** - generic JSON webhooks (Slack/Discord-agnostic): any number of targets, each with its own signing secret and its own per-event subscription, plus an in-app bell with read/unread and a per-user mute matrix. The unread count is a **badge on the bell** - exact to 99, `99+` above, and on the desktop app's dock icon where the system has one - a row is clickable exactly when it has somewhere to go (a signature request opens the signing screen, not a notifications page), and **View all** opens every one of your notifications over the explorer, for everybody rather than only administrators. A write that **creates** a file and a write that **replaces** one are different events (`file.uploaded` / `file.updated`), and the ones an operator most wants on their own - an infected upload quarantined, a failed upload, an encrypted folder opened with its recovery key - are subscribable individually ([docs/NOTIFICATIONS.md](NOTIFICATIONS.md)). An optional **digest** - off out of the box - holds the kinds an administrator or a person turns off for a window of 1-15 minutes and tells them in one notification that says folder by folder what changed (*Reports: 30 files added*), so a busy folder is one badge step instead of thirty; every event still keeps its own row and reaches every webhook at once ([The digest](NOTIFICATIONS.md#the-digest)). **The server says every notification**: the bell, the desktop app's toast, a push and an email show the same sentence, in the reader's account language; a webhook is told in the language set for it and also gets the message untranslated for a receiver that translates for itself ([What a notification says](NOTIFICATIONS.md#what-a-notification-says)). **Web Push** (*Push notifications on this device*, in user settings) brings them to a phone or a browser with filex closed (on an iPhone or iPad, the web app added to the Home Screen, iOS 16.4 or later): the same kinds, mutes and digest as the bell ([Web Push](NOTIFICATIONS.md#web-push)). A phone app gets the same pushes, encrypted for that one phone: on Android through the [UnifiedPush](https://unifiedpush.org) app the person chose, with no Google service needed, and for an iPhone app through a relay to Apple that can read none of them and that `FILEX_APNS_RELAY_URL` switches off (0.74, [Web Push](NOTIFICATIONS.md#web-push), "The phone apps").
- **i18n** - English + Turkish out of the box, **public links included**: a
  share link, a PIN gate, a file-request page or an app's signing screen
  renders in the visitor's language, and the public shell **offers a picker**,
  because a stranger's browser language is a guess and the person reading a
  contract should be able to correct it. The plain no-JS pages resolve
  `?lang=`, then `Accept-Language`, then the server default. **The text the
  server writes comes from the same catalogue** - mail, the notification
  phrases, the no-JavaScript pages and an install's permission review - each
  addressed to the reader it has always had, falling back to English per key,
  and a translation whose placeholders do not match the English is not used at
  run time, so a mail never loses its link or PIN. A signed-in person has one
  language, the account's: the screen and the notifications on every channel
  follow it - a language picked in the web app, the explorer or the desktop
  app changes it everywhere - and so does the ONLYOFFICE editor unless an
  administrator pins one.
- **Language packs** - any other language is an **app with nothing that runs**:
  a manifest of strings, installed from a GitHub repository, an upload or a URL
  like any other app, listed under **Apps and plugins → Apps** with its coverage of the
  running version (*Español - 97% translated · the rest shows in English*). Its
  language joins every picker - the settings dialog, the admin header, public
  share pages - and translates the explorer, the admin panel, the public
  pages, and since 0.75 the desktop app's and the phone app's own screens. Plural forms follow **CLDR categories**, so a pack writes `zero`,
  `one`, `two`, `few`, `many` and `other` where its language has them. Spanish,
  German and French ship as examples, and a template repository plus
  `scripts/i18n-export.mjs` / `i18n-validate.mjs` walk a translator from export
  to install - the validator holds a pack to the rules the built-in languages
  keep, a plain hyphen where a text would reach for a long dash among them
  ([write one](PLUGIN-KIT.md#writing-a-language-pack)).
- **Right-to-left layout** - Arabic, Hebrew, Persian, Urdu and any other
  right-to-left language lay the whole interface out right to left: the
  navigation panel, the tables, the drag-and-drop and column-resize geometry,
  the menus and the direction icons. What must **not** mirror does not - a PDF
  field editor works in document space, and a path, a command or any other
  machine text is isolated so it reads left to right inside a right-to-left
  sentence, including sentences the server wrote. The rule is enforced by a
  guard test: layout is written in logical CSS properties only
  ([docs/RTL.md](RTL.md)).

## Viewers, editors, search and thumbnails

- **Viewers & editors** - image/video/audio (a video the browser cannot play - a phone's HEVC `.mov`, say - says so and why, and offers the download and any installed app that opens it, measured by playing it, in the viewer and in the Space peek alike; a video file that only holds sound plays as sound, and one that could not be loaded says so with *Try again*), PDF, Markdown (split editor + preview), CSV (ONLYOFFICE's spreadsheet when a Document Server is connected, or the office editor app's from its 0.4.0, where a save is written in the file's own delimiter, line ends and encoding and keeps the cells nobody changed as they were written ([docs/ONLYOFFICE.md](ONLYOFFICE.md#cells-nobody-changed-keep-their-text)); a read-only table otherwise), code (Monaco), Office documents in the [office editor app](#apps) - no Document Server needed - or through an optional ONLYOFFICE Document Server, Drawio + Mermaid diagrams (**Edit** on a Mermaid diagram opens its source in the text editor and saves it as text), 3D models. A document ONLYOFFICE can only save in a newer format (a `.doc` edited, saved as DOCX) is kept **beside** the original under the right extension, never written over it, and the people who edited it are told ([docs/ONLYOFFICE.md](ONLYOFFICE.md#a-save-in-another-format)). A document that changes while it is open in the editor - on the server or, in the desktop app, on disk - is never saved over: with nothing unsaved the editor loads the new version, with edits it asks *Keep the outside version* / *Write mine* / *Keep both* ([When the document changes while it is open](ONLYOFFICE.md#when-the-document-changes-while-it-is-open)). The editor's script can run on the Document Server's own origin instead of filex's pages (`FILEX_ONLYOFFICE_FRAME_ORIGIN`), out of reach of the signed-in session ([The editor in a frame of its own](ONLYOFFICE.md#the-editor-in-a-frame-of-its-own)). OnlyOffice's **Test now** fetches through the same door a document uses and warns when the document server does not enforce JWT, and after *Download failed* the editor says which of the two failures behind that message it was ([docs/ONLYOFFICE.md](ONLYOFFICE.md#failure-editor-shows-download-failed)). The editor opens in each person's own language, or in one the administrator picks for everybody on **Office and previews → ONLYOFFICE** (`FILEX_ONLYOFFICE_LANG`) ([The editor's language](ONLYOFFICE.md#the-editors-language)). With more than one app or viewer for a kind of file, **Open with** and **Choose an app…** pick one, and *Always use this app* is kept on your account.
- **A long picture you can read** - an image opens fitted to the window, so a tall scan or screenshot is a sliver of lines. **Fit width**, beside the zoom buttons at the foot of the viewer, makes it as wide as the viewer and lets it scroll down to its last line, which stays clear of the buttons; **Original size** shows it at its own pixels and scrolls either way. Zoom steps from the mode you picked, the percentage takes the picture back to the window, and the next image opens fitted again. The web interface, the desktop app and every embed have it.
- **A picture from another server waits for you** - a file's preview (a Markdown file, a notebook's cells and HTML outputs, a Mermaid diagram - a `.mmd` file or a fence in Markdown - an EPUB book, an app's release notes on the update review) loads nothing from another server by itself, because loading a picture tells the server it is on that the file was opened, and from which IP address. Such a picture is drawn as a placeholder with its alt text and its server's name; clicking it asks in filex's own dialog, which names the server: **Load image** loads that one, **Load all remote images in this file** the others too, until the file is closed. **User settings → Preferences → Load remote images in previews** (off by default, kept on your account) loads them without asking. A loaded picture is fetched with no referrer. A Mermaid diagram is laid out in a frame of its own that fetches nothing, and its image nodes (`@{ img: ... }`) and label pictures are placeholders like a file's. An EPUB chapter is drawn in a frame that loads only the book's own files; the reader says when pictures were held, and **Load all remote images in this file** (one answer for the whole book) or the setting draws the chapter again with its pictures and style sheets from elsewhere, with no referrer (a url() in the chapter's own styles and a font from elsewhere never load). An office document opened in the Office editor app cannot reach another server either: the app's frame loads only the app's own files, and the office engine that draws thumbnails and converts on the server has no network ([ONLYOFFICE.md](ONLYOFFICE.md#how-it-runs)). Nothing else in a file reaches another server either: a `srcset` or `<picture>` source from elsewhere is dropped, and a style `url()`, `background`, `poster`, `<link>`, `<object>` and `<embed>` never survive. **Thumbnails never load them**, whatever the setting says: a Markdown file's thumbnail is its text, and the cards and folder previews draw no file's markup. A public share link draws no file's markup at all. The web interface, the desktop app and every embed behave the same.
- **Saved searches** (0.69) - **Advanced search → Save search** keeps a query and its filters on your account under a name of your own, up to 100 of them, and they appear under **Saved searches** in the navigation panel on every device you sign in to. Each works as a smart folder: opening it runs the query again with your current access, so new matches appear and files taken from you do not. An app's API key and a session confined to one folder keep none on the server (`saved_searches` in the capabilities); there the ⌘K palette keeps the browser's own list, as before 0.69, and searches saved in a browser before 0.69 are offered once for import into the account ([Saved searches](SEARCH.md#saved-searches)).
- **Search by meaning and suggested tags** - off by default, one switch each under **Admin → AI search**. **Advanced search → By meaning** finds files that are about what you write, even in other words, and lists only what you may open; **Suggest tags** beside a file's tags proposes some, and one is added only when you pick it. The model runs on a local Ollama, OpenAI or any OpenAI-compatible server, the page names the address and what goes there before you turn it on, and encrypted folders are never sent. The index is in filex's own database on SQLite, PostgreSQL and MySQL alike, with no extension ([AI search](AI-SEARCH.md)).
- **Scanned PDFs** (0.69) - on by default (**Admin → General → Search settings**, `FILEX_SEARCH_PDF_OCR`) and at work wherever Poppler's `pdftoppm` and Tesseract are installed where filex runs (the full image ships `pdftoppm`, no image ships Tesseract): the pages of a PDF that carry no text are read by OCR in a queue job of their own (`content_ocr`, one PDF at a time per process), under the same memory ceiling as the rest of text extraction, so ordinary indexing never waits for it. Rebuild the index with content re-extraction to include scans already stored ([Scanned PDF indexing](SEARCH.md#scanned-pdf-indexing)).
- **Search** - Bleve embedded, full-text + metadata, permission-aware. VS Code-style filename scoring: folders count and word order does not (`main code` finds `Code/main.go`), separators and typos forgiven (`invoice 2026` finds `invoice_2026.pdf`, `mian.go` finds `main.go`) while numbers are matched literally (`2026` never means `2025`), `tag:` filters, exact matches ranked first. A search is narrowed on the server - by type, MIME type, date, size, folder and owner - before its limit counts, and the answer says how many hits there were ([Narrowing a search](SEARCH.md#narrowing-a-search)). A ⌘K result can be downloaded (a folder as one zip) or dragged out where it stands ([docs/SEARCH.md](SEARCH.md)). The text of PDFs and office files is read in a process of its own with a memory ceiling and a time limit, so one file cannot take the server down ([Content search](SEARCH.md#content-search)).
- **Thumbnails you can read**: a PDF shows its **first page**, top-anchored so the title is in the card; a video its first frame that is not black (a clip shorter than a second included); an Office document its rendered first page; and a text, code or CSV file **fills the card with its own first lines** rather than repeating the extension the row already prints. image, video (ffmpeg), PDF (ghostscript), Office (ONLYOFFICE's converter: the office engine the [office editor app](#apps) brings from its 0.4.0, run on the server, or an ONLYOFFICE Document Server, when one is connected); capability-aware, and a server missing one of those binaries says so in its log at boot. A cached thumbnail is released when the file it belongs to is deleted for good, and a periodic reconciler reclaims the orphans an older install accumulated. A thumbnail **follows its file**: one changed outside filex, or one that never had a picture, is drawn again when a listing or the sync sees it; **SVG** is drawn by a built-in engine on every install (with size and time limits an administrator sets), and **HEIC/AVIF** photos through ImageMagick; transparent pictures sit on a checkerboard; a **folder shows the files that came into it last**, drawn with the folder in the grid, the gallery and the list, and what it holds on hover (an administrator can turn that off); text files show their first lines and archives what is in them (the server draws them in Latin, Greek and Cyrillic: a text in another script keeps its type icon rather than a page of boxes, and the explorer's own cards draw any script); a file whose tool is missing is named, not papered over; and **Admin → Maintenance tools → Thumbnail repair** redraws a file, a folder or a storage on demand ([docs/thumbnails.md](thumbnails.md)).

![A tall scanned page in the image viewer at Fit width, as wide as the viewer and scrolling down](https://filex.sh/shots/viewer/image-fit-width-1280.0cfd1217d7ae.png)

## Storage and protocols

- **Multi-storage** - mount many storages at once (local, S3, FTP, SFTP, WebDAV, SMB/NAS); each appears as a top-level folder. Each also carries an address that never moves: the storage's name is the first path segment on WebDAV, SFTP, NFS and the S3 API, so renaming one would re-address it - a mount written against its **uid** survives every rename. **Copy or cut in one and paste in another**: filex streams the tree between the two drivers, keeps each file's timestamp, and only removes the original once the copy is verified. A store that is down is reported within seconds, and only silence is timed out, never a transfer that keeps moving (S3, WebDAV, FTP, SFTP and SMB: [docs/STORAGE.md](STORAGE.md#when-the-store-is-down)). An entry the storage could not answer for (neither "here" nor "not found") is kept, marked with a **!** and the storage's own answer, and nothing is done with it - in the explorer, the REST and agent APIs, sharing and the editors (the file protocols do not read the mark) - until the storage answers again ([PLUGINS.md](PLUGINS.md#an-entry-your-stat-cannot-answer-for)). A storage's credentials are never shown back, to administrators either: they read as `***`, and a save that sends the mask keeps the saved one only while the address stays the same.
- **Private and self-signed certificates, one connection at a time** - every S3, WebDAV and FTPS storage and every replication target has a certificate check of its own: trust a private CA with one read-only mount and the check stays on, or turn it off for that one connection (**Skip certificate verification**, a warning under it) while the bucket beside it is still checked. A saved password or key is never sent on to a server that is no longer checked, or to a new address: such a change needs it typed again ([docs/STORAGE.md](STORAGE.md#private-and-self-signed-certificates)).
- **Symlinks, at the storage boundary** - a link inside a `local` storage that points inside it is followed and opens as what it points at; one that leaves the storage is **listed with a badge and the reason**, and refused for reading, writing and deleting - unless you switch on *Follow symlinks that leave this folder* for that storage ([docs/STORAGE.md](STORAGE.md#symlinks)).
- **Storage plugins** - a storage filex has never heard of is a **separate program** you install from the admin panel: it describes its own config form, filex speaks a small HTTP/JSON protocol to it, and its driver then behaves like any built-in one. Any language; a Go SDK makes it three methods. filex **probes every capability a plugin claims** - at install, and again against the configuration you type when you save a storage on it - and refuses one that cannot do what it says, because a half-working driver produces failures that look like filex being broken. Upgrades replace the binary in place and roll back if the new one does not come up; every start checks the binary's hash and signature again, and each plugin keeps a **log** of its starts, failures and the entries it could not answer for (*Actions → Log*) ([docs/PLUGINS.md](PLUGINS.md)). A signature names the build - the plugin, its version, its platform and its SHA-256 - so it vouches for nothing else; one over the SHA-256 alone is still taken, with a warning on the plugin's row, at least until filex 0.61 and 2027-10-09, whichever comes later ([What is signed](PLUGINS.md#what-is-signed)). A plugin built for a release keeps working unchanged for at least 6 minor releases or 12 months, whichever is longer, and an old form is refused only after a CHANGELOG has announced it ([Compatibility window](PLUGINS.md#compatibility-window)). An **app store** lists storage plugins too: installed through its link and the same review, held to its pin, signed by it and checked by its plugin validator before it was listed, a paid one **held** - nothing runs, nothing is removed - while its license does not hold ([Installing from a store](PLUGINS.md#installing-from-a-store)).
- **DB-backed file tree** - listings come from the DB cache (1-5 ms), not the storage backend (~100 ms); a periodic sync catches out-of-band changes, by etag where the backend reports one and by size + modification time where it does not. That sync never judges a change filex is making: every rename, move, delete and restore - the explorer's, the queue's, the protocols', an agent's, a draft's, the antivirus quarantine's - holds the storage's **row gate** from its first byte to its last row, a long one holds up nothing but its own storage's scan (a folder moved object by object on an object store fences only its own two paths), the queue runs the other storages' jobs meanwhile, and a change that waited checks again before it acts ([The row gate](ARCHITECTURE.md#the-row-gate), [metrics](METRICS.md#the-row-gate)). A storage's **Paths to exclude from scanning** (`.*`, `downloads/incomplete/**`, `*.tmp`) keeps the parts of an existing tree filex has no use for out of the walk, the catalogue, the search index and the virus scanner - a cost control, not an access control ([docs/STORAGE.md](STORAGE.md#scan-exclusions)). A row an older version filed under the wrong folder is put back under the folder its path is in by the next scan, or, with a storage's **Catalog repair** on *Warn only*, counted and left for the admin **Trash** page's **Put back** / **Move to trash** ([docs/STORAGE.md](STORAGE.md#catalog-repair)).
- **Live watching for local folders, the default for a new local storage** - `sync_mode: lazy` skips the walk up front: the folder you open is listed straight from disk at once, catalogued first and then watched, and the rest is catalogued by a slow background pass that yields to people (or only as folders are opened). A file written into the folder without filex - over the NAS's own share, by a download client, by another container - shows up when its folder is opened, not at the next scan. Opened folders are watched within a budget; on a network filesystem or a FUSE mount (NFS, SMB, Unraid's `/mnt/user`) nothing is watched and every opened folder is read from the disk. A folder nobody visited is never treated as deleted, and search, folder sizes and usage say plainly when they do not cover everything yet ([docs/STORAGE.md](STORAGE.md#lazy-catalogue), [design](LAZY-CATALOGUE.md)). Idea by Alex ([#45](https://github.com/BRF-Tech/filex/issues/45)). A local storage from an older release keeps polling; the storage list offers **Switch to live watching** ([Which mode a new storage gets](STORAGE.md#which-mode-a-new-storage-gets)).
- **A scan interval measured, not guessed** - the storage form says what the interval you type would cost, from the storage's last full scan: how long it took and for how many files, the share of the time scans would keep the disk busy, a rounder and longer interval when that is too much (*every 5 min, about 80% of the time; suggested 50 min*), and a warning when the scan took filex close to the memory its container may use. Any interval still saves ([docs/STORAGE.md](STORAGE.md#how-long-a-scan-takes-and-the-interval-filex-suggests)).
- **Protocol gateway** - the same tree is reachable as **S3** (SigV4; aws-cli, rclone, restic, mc, s3fs), **SFTP** (OpenSSH, WinSCP, FileZilla, sshfs), **FTPS** (explicit TLS, and plain FTP only where the server allows it, for the equipment that only learned FTP; hand it your reverse proxy's auto-renewing certificate - it is re-read on change), **NFSv3** (LAN NAS clients, media players) and **WebDAV** - each with its own credential you can revoke on its own, all of them behind the same filex permissions (per person, group and folder), trash and quota as the UI, and a key limited to one folder holds its client to that folder on every one of them ([One client, one folder](WEBDAV.md#one-client-one-folder)), and an S3 access key can show its folder as the root of the bucket, so an application that expects a bucket of its own works unchanged in a folder of a shared one (**Show folder as root**), and answer to a bucket name of its own, so the application never learns which bucket that is (a *virtual bucket*, [credentials](PROTOCOLS.md#the-one-thing-to-understand-first-credentials)); the POSIX bits and ACLs on the disk are not mapped to filex users ([docs/PROTOCOLS.md](PROTOCOLS.md)). A rename, move or delete made there goes through the same row gate as the explorer's, so a storage scan running beside it never drops the moved row with its shares, versions and comments, or a trashed one with its trash entry ([The row gate](ARCHITECTURE.md#the-row-gate)).
- **Large objects through the S3 gateway** - an object past 5 GiB, the most one `PutObject` takes, goes to an S3 storage as a multipart upload of its own, whichever door wrote it. A completion that takes minutes answers `200` once it has run 10 seconds and keeps the connection alive with a space every 10 seconds, as AWS S3 and MinIO do, so a proxy's idle timeout no longer cuts it and the client does not send the whole object again; behind nginx, turn response buffering off for the S3 host. A second completion of the same upload, or an abort or a part sent while it runs, is refused with `409 OperationAborted` ([PROTOCOLS.md → Large objects and long completions](PROTOCOLS.md#large-objects-and-long-completions)).
- **A public storage, and its pages on the S3 address only if you say so** - **Public (read-only over S3)** on a storage lets anybody read its files over the S3 gateway by their address, signed in or not, while listing, uploads and deletes still need a key; every file it serves is answered inert, so HTML, SVG and scripts render as documents that run nothing. **Run its pages and scripts on the S3 address** (0.70.1; off by default, and only the install's operator may turn it on) lets a site's lesson pages, scripts and SCORM packages run on the dedicated `FILEX_S3_DOMAIN` host, so another site can embed them; it takes a protection away, and the storage page says what that costs under the switch. An answer that runs is never cached, so turning it off takes effect at the next load ([Public storages](STORAGE.md#public-storages), [Pages that run on the S3 address](PROTOCOLS.md#pages-that-run-on-the-s3-address)).
- **"Larger than this storage takes", in each protocol's words** - when the storage refuses a file for its size (a backing S3 store's `EntityTooLarge`, a WebDAV server's `413`, an FTP server's `552`, an SMB share's `STATUS_FILE_TOO_LARGE`, a disk's file-size limit), every door answers it as the client's to change, not as a fault that may pass and is retried with the whole file: S3 `400 EntityTooLarge`, WebDAV `413`, SFTP a failure that says so, NFS `NFS3ERR_FBIG`, FTPS `552`, the web UI, the agent API and MCP `413` with the code `storage_too_large` (`STORAGE_TOO_LARGE`). A quota keeps its own answers ([QUOTAS.md → A quota and the storage limit](QUOTAS.md#a-quota-and-the-storage-limit)).
- **A name is kept exactly, and refused by one rule** - Turkish, Chinese, emoji, a space at the end, `#`, `%`, `?` and quotes are stored byte for byte and handed back the same by every surface; the explorer, the API, file requests, agents, WebDAV, S3, SFTP, FTPS and NFS refuse the same few new names (empty, `/` or `\`, a control character, `.`, `..`) with the protocol's own error; a right-to-left override can no longer hide a file's extension, and folder sync brings down a name your computer cannot hold under a safe one without renaming anything on the server ([docs/FILE-NAMES.md](FILE-NAMES.md)).
- **filex-watch: changes made on another machine** - a watch only sees what its own machine writes, so a storage whose disk is elsewhere (a NAS share mounted over the network, the folder an SFTP storage points at) used to learn of a change at its next sync. filex-watch is a small program for that machine - Linux, Windows and macOS on amd64 and arm64, a systemd unit, a launchd daemon, a Windows service or the `ghcr.io/brf-tech/filex-watch` image - that watches the folder and reports the folders that change; filex looks at those folders alone (a Live watching storage reconciles each one, any other mode rescans its subtree), and a start, a lost connection or a full queue asks for one resync. It reports with a key made on the storage's page, shown once, that opens that storage's change reports and nothing else - no file API, no protocol, no admin route - as the administrator who made it, as they are now. It has a release line of its own (`filex-watch-v*`) ([docs/FILEX-WATCH.md](FILEX-WATCH.md)).
- **`filex mount`** - attach a remote filex server to a folder over ordinary HTTPS: a folder on Linux and macOS, a **drive letter on Windows** (`filex mount Z:`). Nothing has to be installed: where there is no file system driver (FUSE, [WinFsp](https://winfsp.dev)), the system's own network drive is used ([how, and what differs](CLI.md#how-the-drive-is-attached)). Not a sync: nothing is copied but a bounded read cache, so it opens one file out of a hundred thousand without downloading the rest. Opening a file always opens the server's current version, and a save that meets somebody else's newer one keeps both, also when Word, Excel or PowerPoint saves by putting a new file in the document's place ([details and limits](CLI.md#files-other-people-work-on)). `filex mount status` says whether everything has reached the server, and `filex mount recover` brings back what a crash interrupted, never over a newer version ([how](CLI.md#is-everything-on-the-server)).
- **Usage and cost** - filex does not meter your provider's bill; it reads the report the provider already writes, normalises it and prices it with a table you can edit. Backblaze B2's daily CSVs are read over the same S3 API filex already speaks, so no new dependency and no new credential type. Free allowances are their own fields rather than constants in a formula, and the page keeps the provider's account-level row apart from its per-bucket rows - summing them counts the same transactions twice, by exactly the amount nobody notices ([docs/USAGE.md](USAGE.md)).
- **A drive's size is what you can open of it** - on a storage with per-item access control, Home's storage card and the storage line count, for somebody who cannot open the storage's root, only the folders and files they were granted, each once; a folder on the way to a grant shows the size and the newest date of what they hold below it, never the folder's own, and lists sorted by size or date and a search's date bounds follow those figures ([docs/QUOTAS.md](QUOTAS.md), [docs/RBAC.md](RBAC.md)).

## Sharing and protection

- **Sharing** - public links with PIN, expiry and max-downloads, under an admin-set **maximum link life** (default 7 days - the dialog only offers what the server will keep); folder links stream as ZIP (cached, pre-warmed up to a size ceiling, swept after a week); **file-request** upload links for inbound drops; **uploaders** - a key per program (ShareX with a one-file `.sxcu` made for you, or a template for any filex server; curl, a phone shortcut, a script) that puts files into one folder and answers each with a public or private link and a deletion link, and opens nothing else ([docs/UPLOADERS.md](UPLOADERS.md)). **My shares** lists the links you created - for everybody, not only administrators - with *Copy link*, *Copy PIN* and *Revoke*: a link's PIN is kept sealed beside the hash that guards it, so its creator or an administrator can read it back when somebody needs it again, and every read is written to the audit log. Five wrong PINs shut any public link for ten minutes. A download link, a file request and an app's page are **one branded public screen** - your instance's name, logo and colors, one PIN gate, one expiry story and a language picker ([docs/SHARING.md](SHARING.md)). Every listed link says where it stands - active, expired, used up or revoked - and a new link comes with its own `curl` and PowerShell download command. A visitor on Chrome, Edge or another Chromium browser can **drag the shared file, or a shared folder's archive, from the link's page straight onto their desktop**; each drop counts as a download, and a PIN link drags only after its PIN, which is never in the dragged address ([Dragging a file to the desktop](SHARING.md#dragging-a-file-from-the-links-page-to-the-desktop-067)). A link mailed from the Share dialog is written by the server from the link itself, in each recipient's language, and never carries its PIN ([Emailing a link](SHARING.md#emailing-a-link)).
- **Mail and page templates** - every mail filex sends and every page a link opens (the PIN gate, "not available", the download waits, the pages for a browser without JavaScript, a deletion link's pages, the public link page's frame and its short texts, and the pages of an app's public address - where it leads nowhere, is busy or unavailable, and a page the app answers with) is a [Liquid](https://shopify.github.io/liquid/) template an administrator rewrites under **Admin → Page and email templates**, with a live preview in every language and a test mail; a tenant's administrator rewrites their own tenant's. The theme stays the Branding page's. An edited template runs in a WebAssembly sandbox (time, memory and output ceilings) and is sanitized - no script reaches a mail or a page - and one that fails is replaced by filex's own for that render. Mails go out as HTML with a plain-text part ([docs/TEMPLATES.md](TEMPLATES.md)).
- **Trash & version history** - deletes are reversible, writes keep snapshots; both live in the storage you already mounted ([docs/TRASH-VERSIONING.md](TRASH-VERSIONING.md)). The Trash pages through everything it holds, and *Empty trash* first shows the server's count and size of exactly what it will delete. A file deleted many times is that many entries, each a row of its own that sorts, resizes and is ticked on its own (0.73.2). A document Excel, Word or PowerPoint saves by replacing it - through `filex mount`, WebDAV and rclone, SFTP, FTPS or NFS - keeps its row, its shares and comments, and what it held becomes its newest version, instead of a new file and a copy in the trash (0.73.2, [Programs that save by replacing the file](TRASH-VERSIONING.md#programs-that-save-by-replacing-the-file)).
- **Protection period** (0.76) - for 30 days (or 14, or off) nothing deleted or overwritten goes for good, whoever empties the trash or saves over the files again: the trash is kept, and so is the first version of every hour and day. The platform operator can delete earlier with a reason, kept in the audit log. It uses additional disk space ([docs/TRASH-VERSIONING.md](TRASH-VERSIONING.md#the-protection-period)).
- **Rewind** (0.76) - an administrator puts a storage, or one folder of it, back to how it was at an earlier moment: after a taken-over account, a sync client that overwrote a folder, or ransomware on somebody's computer. A chart shows when how much was changed; the changes of everybody or of chosen accounts are undone; and a preview lists every file with what would happen to it before anything is touched. The content that is replaced stays in the version history, so a rewind can be undone too. A tenant's administrator does it for their own storages ([docs/ADMIN-PANEL.md](ADMIN-PANEL.md#rewind)).
- **Write protection** - optional ClamAV scanning of every file written - the built-in editor included, and files the storage sync finds on the backend rather than through filex - reached through a local binary or a clamd container over the network; plus trash/version retention behind one admin surface. The switch, the scanner mode and address, the size ceiling and the editor save-scan window live on **Admin → Data protection**; the `FILEX_CLAMAV*` variables seed them on a first boot and then step aside (the scanner's binary path stays environment-only, deliberately - it is a command this server executes) ([docs/PROTECTION.md](PROTECTION.md)).
- **E2E encrypted folders** - encrypted and decrypted on your own device: in the browser and the desktop app, and on a [`filex mount`](CLI.md#encrypted-folders-on-the-drive) drive on Windows, macOS and Linux (0.76); the server stores ciphertext and never receives a key. A folder has a **level**: contents only (the default - WebDAV, the CLI and desktop sync keep working with its names) or **contents and names** (AES-SIV, so the server keeps no readable name), and it can be raised later, resumably, from its **Encryption settings**, where its password is changed too. A third level, the **vault**, hides the shape of the tree as well - the server stores only packs of one size and an encrypted index, and one person writes at a time under a lock it keeps; it is built and off by default (`FILEX_E2E_VAULT`), and the web and desktop apps, `filex decrypt` and `filex vault mount` open it ([the vault's format](E2E-VAULT-FORMAT.md)). A folder you already have is **encrypted in place**, files over 200 MB included; **any single file can be encrypted on its own** (a self-contained `.fxe` with its own password and recovery key); files of any size are encrypted as a stream; an unlocked folder downloads as a **decrypted zip** made in the browser; `filex decrypt` opens a downloaded folder or `.fxe` on your own machine, and **`filex encrypt`** makes an encrypted folder from one on disk, or encrypts a folder on the server where it is - for folders too large for a tab, resumable, the keys made on your machine ([docs/CLI.md](CLI.md#filex-encrypt---make-a-folder-an-encrypted-folder)). Each folder gets a **recovery key**, shown once, so a forgotten password is not automatically lost data; an operator can optionally enable **key escrow** - at install, or adopted later on a running installation; it never reaches existing folders on its own, but their owners are offered the choice at unlock - and its use notifies the folder's owner ([docs/E2E-ENCRYPTION.md](E2E-ENCRYPTION.md)). Every file row the server answers with says whether the file is encrypted - in a folder, in a vault or as a single `.fxe` - in every view, so the explorer offers such a file no ONLYOFFICE and no app action, and the server decrypts nothing for anybody ([Which rows say `encrypted`](APP-PLUGINS-API.md#which-rows-say-encrypted)). **Editing in an app** is the browser's: an app you installed with the `files:e2e-plaintext` grant is offered a file of a folder you have unlocked, or of a vault you have opened, and edits it in its own frame - your browser decrypts the file for the app and encrypts what it saves, an app picks a level-2 file by the name your browser decrypted, and what the app keeps while it edits is sealed with the folder's key; the server sees ciphertext, and in a vault not even the file's name ([Editing in an app](E2E-ENCRYPTION.md#editing-in-an-app), [In a vault](E2E-ENCRYPTION.md#in-a-vault)). An administrator's switch turns it off for every app. **Who may encrypt** is the organisation's call: a platform operator's switch per tenant, a tenant policy (off, administrators only, everyone whose role allows it, or **after an administrator's approval** - a request with a reason, approved for one person, one folder and one kind of encryption, once), and the `files.encrypt` permission, asked at every door that could make something new encrypted, copies included ([docs/E2E-ENCRYPTION.md](E2E-ENCRYPTION.md#who-may-encrypt)). An upload in the explorer is encrypted by the folder it lands in, whatever is on screen, and what the server writes itself - a new document, a draft, an archive - is refused there.
- **Replica + reconciliation** - a storage linked to a replication target copies every write to it (mirror / append-only / skip per path-glob rule), each storage into a folder of its own there and filex's own folders (trash, versions, thumbnails, drafts) never; the files it already held go over in a resumable **initial copy** whose progress the Replication page shows; read fallback while the primary is down, a scheduled status report, and failures kept per storage and replayed with one-click "Fix all" ([docs/REPLICATION.md](REPLICATION.md)).
- **Audit log** - administrative changes, sign-ins, share links, who may open a file or folder (the explorer's Permissions panel and its API twin), and the file operations made through an API key or MCP, restores from the trash and the version history, and archives made or opened, recorded with actor, integration identity and metadata. On a multi-tenant install every row carries the tenant it was written for, and a tenant's administrator reads their tenant's rows ([Admin scoping](MULTI-TENANCY.md#9-admin-scoping-change-biggest-behaviour-delta)). A file's upload, edit, rename, move or deletion in the explorer and over WebDAV, SFTP, FTPS, S3 and NFS is not in it: that is the file activity log's.
- **File activity** (0.72) - one row per file operation on every protocol (the explorer and the apps, the REST API, MCP, WebDAV, S3, SFTP, FTPS, NFS, public links, the office editor): a file created, changed, deleted, trashed, renamed, moved or copied, a folder made, a download, access given or taken away, a version restored - with who, the program (browser, desktop app, mounted drive, folder sync, command line), the API key, S3 key, SSH key or link it came through, the address, the storage and path, the size before and after and the result. A download is one row however many pieces the client reads; a transfer that stops short is a failed one. **Admin → File activity** filters it by period, account, storage, path, action, protocol, program and result and exports the filter as CSV; a tenant's administrator reads their tenant's rows. Written off the request path, so a transfer never waits for its row; rows a server too busy to keep up drops are counted, on the page and on `/metrics` ([ADMIN-PANEL.md → File activity](ADMIN-PANEL.md#file-activity)).

## People and access

- **A storage quota per tenant** (0.69) - on a multi-tenant install the platform operator can cap the bytes a tenant's accounts own together, trash and unfinished uploads included (**Tenant storage quota** in the tenant editor, or `quota_bytes` through the API and MCP). It stands beside every account's own quota: a write must fit both, and the tenant's refusal is `TENANT_QUOTA_EXCEEDED`. The quota bar shows the tenant's total as well, in multi-tenant mode only, and a public drop link that runs into a full tenant answers like a full account ([Quotas](QUOTAS.md)).
- **What fills a quota, and who is still uploading** (0.76) - **Admin → Storage space** breaks the figure into files, trash and uploads in progress, shows the version history beside it (it does not count), and lists the open uploads with the bytes each reserves, the bytes that have arrived, its last activity and when an idle one is removed. An administrator can cancel one that is still arriving: its space is free at once, and an upload being stored is never touched. A tenant's administrator sees their own tenant, the platform operator the whole server ([QUOTAS.md](QUOTAS.md#what-fills-a-quota-and-the-open-uploads)).
- **Roles and per-user permissions** - 30 named permissions (each file action, each kind of
  sharing, each protocol, API keys, the desktop app, the AI assistant, five admin areas), and everyone has one
  role: Administrator, User, Viewer or a custom role, which can differ in some folders ("no
  delete, except in Scratch") and carry limits (link lifetime and password, blocked file types,
  largest file, required two-factor). The Users page says for each account whether two-factor is on,
  off, or required by its role and not set up, and narrows to one of these. An administrator can
  reset the two-factor of somebody who lost their authenticator. Per-person exceptions beat the role, a delegated
  administrator can manage users without ever holding more than they hand out, and the same
  answer holds on every door - the web app, the agent API, WebDAV, SFTP, FTPS, S3, NFS and API
  keys. An installed app can add permissions of its own ("Request signatures"), handed out
  the same way, and a public link stays open only while its creator may still make it
  ([docs/PERMISSIONS.md](PERMISSIONS.md)). A permission a later version stored survives
  every save, and a role an older version's page may have saved without *Encrypt* is pointed
  out on **Admin → Roles**, with one click to give it back
  ([Things to know](PERMISSIONS.md#things-to-know)).
- **Groups** - named sets of people, per tenant: share a folder with a group as with a
  person, and give a group a role that everyone in it without a role of their own holds
  (a role priority decides between groups). People join by hand, or through the groups
  their sign-in carries - an OIDC claim, LDAP `memberOf`, the operating system's groups or
  a proxy header - and leave when the identity provider says so
  ([docs/GROUPS.md](GROUPS.md)). A group linked to a directory group by its full DN can
  make its members administrators - the directory then decides who runs filex, and the last
  administrator is never removed ([Administrators](GROUPS.md#administrators)). A group's
  role is a custom role or Administrator; while no custom role exists, the group's page
  says to create one first, with a link to **Roles** ([The role](GROUPS.md#the-role)).
- **RBAC + item permissions** - per-file/folder grants with inheritance under **Admin → Folder access**, a whole storage given to people and groups from the storage's **Access** section ([docs/RBAC.md](RBAC.md#a-whole-storage-for-people-and-groups)), share invites by email (SMTP), grant-aware search and listings. **Shared with me** answers the reverse question from the recipient's side - what other people granted you, and which storages you reach only through a grant ([docs/RBAC.md](RBAC.md)). A new storage starts with per-item access control on, so only administrators see it until it, or a folder in it, is given to someone; a storage made by an earlier version keeps what it had, and one with access control off on an install where a sign-in provider opens an account for anybody is flagged on the storage list and on *Sign-in methods* ([New storages start with it on](RBAC.md#new-storages-start-with-it-on)). A grant follows its item: a rename or a move inside the storage rewrites it to the new path, a delete takes it into the trash with the item and a restore brings it back, a purge removes it, so a new folder made under the old name gets none of the old grants ([Grants follow a rename, a move and a delete](RBAC.md#grants-follow-a-rename-a-move-and-a-delete)).
- **New accounts and open registration** - one setting, **Admin → General →
  New accounts**, says what every account filex opens by itself starts with: a role, groups
  to join, and a storage or a folder at a level. It applies to an identity provider's first
  sign-in (OIDC, LDAP, the header proxy, Windows, Linux) and to a sign-up alike, not to an
  account an administrator makes; a role the person's SSO groups name still wins. When a
  new account would start with no storage at all, the card and *Sign-in methods* say so,
  and the newcomer's empty page explains why. People can also sign up on the sign-in page:
  off by default, with an administrator's approval and an email confirmation (when mail
  works) on by default, limited per network and guarded by the bot check
  ([docs/RBAC.md](RBAC.md#what-a-new-account-starts-with)). The same setting can give each
  new account a folder of its own, named after the account's uid and held as its owner,
  which the explorer shows to the owner as **My folder** and a synced copy names after its
  owner ([A folder of its own](RBAC.md#a-folder-of-its-own),
  [on a computer](SYNC.md#accounts-own-folders)), and a storage quota: one for
  every new account (unlimited by default) and a value of its own for any role. The quota
  reaches every new account, the ones an administrator makes on **Users** too, where the
  form fills it in and it can be changed; accounts that exist keep theirs
  ([The quota a new account starts with](QUOTAS.md#the-quota-a-new-account-starts-with)).
- **An email address counts once its owner has confirmed it** (0.75) - somebody who changes
  the address on their profile gives their password, and the account keeps the old address
  until the link mailed to the new one is opened while signed in to that account; without a
  mail server an administrator confirms it. From their first sign-in on, a person from an
  identity provider is known by their permanent id there and not by the address
  ([Changing an email address](SSO.md#changing-an-email-address),
  [How a person is recognised](SSO.md#how-a-person-is-recognised)).
- **Sign-in methods, managed from the panel** - **Admin → Identity
  providers** drives sign-in:
  OIDC, LDAP, the header proxy, the local password form and the operating
  system's own accounts - **Windows** (local or domain, `LogonUserW`, nothing to
  install) and **Linux PAM** - each with a **Test now** that really probes it and
  says which leg it verified. An operating-system provider is switched on only
  by a test that signed a real account in, and that account becomes a super
  administrator; it cannot be switched on from the environment. Every provider
  follows **one first-sign-in rule** - whether it may open an account
  (`auto_create`, off by default for Windows and PAM) and for which groups
  (`allowed_groups`). What is set in the environment or in `config.yaml` **wins,
  visibly**; a client secret or bind password is write-only and sealed at rest
  with `FILEX_SECRET_KEY`, never sent back; and the last way in cannot be
  switched off from the page ([docs/SSO.md](SSO.md),
  [docs/LDAP.md](LDAP.md), [docs/OS-LOGIN.md](OS-LOGIN.md)).
- **OIDC SSO-first** - optional auto-redirect to your IdP with break-glass local login (`?local=1`), and the admin role follows an IdP group at every sign-in; extra scopes for an IdP that sends groups only for a scope of its own (`FILEX_OIDC_EXTRA_SCOPES`, [SSO.md](SSO.md#groups-behind-an-extra-scope)).
- **SSO that goes back where it started** - another app (a portal, a webmail) starts filex's single sign-on with `return_to` and gets the browser back at its own address, signed in, or marked failed with `silent=1` when nobody is signed in at the provider; only the **trusted return addresses** an administrator lists under *Sign-in methods* are honoured, compared parsed, never as a prefix ([SSO.md → Coming back to another app after SSO](SSO.md#coming-back-to-another-app-after-sso)).
- **SSO inside another app's frame** - filex framed by a webmail or a dashboard signs in through a window of its own (a link to a new tab when the window is blocked), and the frame carries on signed in; auto-redirect does not take over a frame ([SSO.md → Signing in inside a frame](SSO.md#signing-in-inside-a-frame)).
- **LDAP / Active Directory** - **directory sync** (*Sync now*, or on a schedule) opens an account for everyone in the directory before their first sign-in, keeps group memberships in step, brings the directory's groups in as filex groups, and disables in filex whoever the directory disables (sessions, API keys and SSH keys with them); people are known by their permanent directory id, so a changed e-mail keeps its account and a reused one does not inherit it; several directories each manage only their own people and groups ([directory sync](LDAP.md#directory-sync), [several directories](LDAP.md#several-directories)). People's groups are read from `memberOf` unless another attribute is named, whether the directory was set up on the panel or from the environment, `config.yaml` or Helm; `off` reads none ([Groups](LDAP.md#groups)). Directory accounts sign in on the same password form as local ones, and with the same password on WebDAV, SFTP and FTPS (S3 and NFS take the keys and exports they mint); private-CA support, and `local` stays first so `admin@local` works while the directory is down. An account's e-mail is always an address: the entry's mail attribute, else a name typed as `name@domain`, else `name@local` (`name@<realm>.local` in a tenant's realm; the one rule the operating-system providers use too); an account an older filex opened under the bare name is **adopted** at its next sign-in, files, shares and role unchanged ([docs/LDAP.md](LDAP.md)).
- **Sign-in limits** - wrong passwords are counted per account identifier
  (whether or not the account exists, so the count gives nothing away) and per
  client address, on the web form, WebDAV, FTPS and SFTP alike: 5 per account
  and 10 per address within 10 minutes shut the door for a minute, doubling up
  to 15, and a lock refuses even the right password. The sign-in form says how
  many tries are left, in the reader's language. An **IP allow-list** is the
  way back in - no account is privileged, the first administrator included
  (only a public demo's shared account is counted per address alone,
  [docs/DEMO.md](DEMO.md)) - and **Admin → Sign-in limits** holds the
  limits, the list, the locks with *Lift the lock*, and the sign-in trail: every wrong
  attempt, lock, release and settings change, once each, whichever door an
  administrator used (the panel, an API key, MCP). The address counted is the
  socket's peer unless that peer is a proxy you trust (`FILEX_TRUSTED_PROXIES`,
  by default `auto`: this machine and, in a container, the other containers on
  its network - never the gateway, never the LAN; the page names a peer that
  sends forwarded addresses without being trusted and offers to add it), so a
  client cannot pick its own address by writing `X-Forwarded-For`
  ([docs/CONFIGURATION.md](CONFIGURATION.md#sign-in-attempt-limits)); since 0.57 the variable
  seeds the page's list at the first start and the saved list wins after that
  ([Trusted proxies](CONFIGURATION.md#trusted-proxies)).
- **Bot protection** (0.58) - Cloudflare Turnstile or Google reCAPTCHA v2 on the
  forms anybody can post: the sign-in, a demo's one-click sign-in, a link's PIN
  and the upload into a file request, each on or off by itself on **Admin → Bot
  protection** (or `CAPTCHA_*`, read live while the page leaves a
  field empty). Off by default. The check runs before the password or the PIN
  is compared, so a refusal spends no attempt. When the provider cannot be
  reached, or its keys cannot work, the browser does a short proof of work
  instead and the administrators are told; a refusal from the provider (a 429
  too) is never taken for an outage. Several instances share the outage and the
  once-only marks through the database ([docs/BOT-PROTECTION.md](BOT-PROTECTION.md)).
- **Changes from another site are refused** - a request that changes something and
  carries only the visitor's session (the cookie, or a trusted proxy's sign-in header)
  must come from filex's own pages, its own address or an origin listed in
  `FILEX_CORS_ALLOWED_ORIGINS`; anything else is answered `403 cross_origin_refused`
  before a route runs. Keys, share and drop links, upload tickets, S3 and scripts are
  unaffected ([docs/CONFIGURATION.md](CONFIGURATION.md#requests-from-other-origins)).
- **An address belongs to whoever confirms it** - somebody who changes their email
  address keeps the old one until the link mailed to the new one is confirmed in
  their own session, and people who sign in through SSO, a directory, Windows,
  Linux or a header proxy are recognised by a permanent identity, not by their
  address ([docs/SSO.md](SSO.md#how-a-person-is-recognised))
- **Native multi-tenancy** - provider/tenant mode with per-tenant isolation on one instance, turned on and off with one switch (**Admin → Multi-tenant mode**, the platform operator's alone; `FILEX_MULTI_TENANT` pins it). Off, no screen shows a tenant or a realm, and turning it off puts the tenants in maintenance mode and deletes none of them ([mode gating](MULTI-TENANCY.md#3-mode-gating-backward-compat-is-non-negotiable)). On, storage-per-tenant with native tenancy mode, RBAC roles + per-item grants, confined API tokens, per-token identities for audit trails, and app-vs-user token kinds so a shared embed credential cannot manage anybody's keys. A token names the permissions it holds - an empty list is refused rather than read as "everything" - and **no credential it issues is ever wider than itself**: an API key, an S3 key, an NFS export or an SSH key minted through a narrow token cannot exceed its verbs, leave its folder or outlive its expiry (`403 token_ceiling`). The tenant boundary is enforced on every route that names a row, not only on the ones that list them, and instance-wide settings are reserved to the supertenant. Each tenant has a **realm** - its sign-in name, given at creation and never changed, so two tenants' `alex` are two people - and a sign-in names its tenant by the tenant's own address (the web page, the WebDAV `Host`, the FTPS certificate name) or by the realm: a **Realm** field on the sign-in form, `realm/name` over SFTP. The account lookup never leaves the tenant, and a realm typed on the platform's page for a tenant with an address of its own is **handed over** there with a one-use, 60-second ticket ([docs/MULTI-TENANCY.md](MULTI-TENANCY.md), [realms](MULTI-TENANCY.md#realms-which-tenant-a-sign-in-is-for)). An installed app can have **settings, setup answers and an on/off switch of its own per tenant**, the operator says in which tenants it may run and which settings no tenant changes, and a tenant that types an address of its own is never sent the operator's passwords (0.74, [apps in a tenant](MULTI-TENANCY.md#apps-in-a-tenant)). Tenants run themselves on **Admin → Tenants** and **My tenant**: the operator binds shared sign-in providers to one tenant or several, a tenant's administrator adds the tenant's own OIDC or LDAP, every tenant gets a platform subdomain, and a tenant's own domain is proven by a CNAME and served with a certificate from your proxy, from filex itself (ACME) or its own ([docs/TENANT-ADMIN.md](TENANT-ADMIN.md)). The operator sees whose each account is on **Users** (a Tenant column and filter), adds a person - a tenant's first administrator included, from the tenant's page - straight into a tenant with the groups and roles that tenant allows, and moves an account to another tenant after a dialog that says what the move does; **Groups** names and narrows to a tenant the same way (0.73). A tenant's administrator then runs their own tenant's people, groups, roles and folder access ([A tenant's people](TENANT-ADMIN.md#a-tenants-people)), adding people only at the [email domains the operator allows](TENANT-ADMIN.md#allowed-email-domains) when the tenant has such a list (0.73).
- **An admin panel you can find your way in** - the administrator's pages sit in a menu down the side of the page: the dashboard, then eight groups named for what they are about (**Files**, **Storage**, **People**, **Security**, **Apps and connections**, **Look and messages**, **System**, **Activity and health**), one open at a time. A tenant's administrator is not offered the pages about the instance, which the server would refuse them. Every page is two clicks away at the address it always had, a delegated administrator is offered only the pages their permissions open, the keyboard and screen readers are covered, and a phone gets the same menu in a drawer. A **search** at its head (Ctrl+K, and a button on a phone) finds a page, a single setting, a person, a group, an API key, an app, a storage or a share by its name in your language or in English, or by the name a page had before, files on demand (`file:`), and only what you may open ([Admin panel](ADMIN-PANEL.md), [Search](ADMIN-PANEL.md#search)).

## Desktop app, phone and CLI

The explorer also ships as a **Windows / Linux / macOS desktop app** - the same component
the web UI and the embeds render, not a separate half-copy. Install it from
[docs/DESKTOP.md](DESKTOP.md#install).

- **Several accounts at once** - a rail of servers/tenants, each showing its own branding.
- **A server on your own network, over plain HTTP** (0.69,
  [GitHub #173](https://github.com/BRF-Tech/filex/issues/173)) - the app assumes HTTPS,
  but an `http://` address that is a private IPv4 address (`10.0.0.0/8`, `172.16.0.0/12`,
  `192.168.0.0/16`) or a shared one (`100.64.0.0/10`) connects once the app has warned
  that the sign-in and the files travel unencrypted and you chose **Allow HTTP**;
  `localhost` needs no question, and any other address on HTTP is refused
  ([docs/DESKTOP.md](DESKTOP.md#signing-in)).
- **A key named for its computer, and ended on Sign out** (0.70) - the key the app
  gets when it signs in is listed on the API keys page as *filex desktop - Windows
  (OFFICE-PC)*, the computer's own name, and **Sign out** ends it on the server before
  the app forgets the account, so a signed-out computer leaves no live key behind
  ([docs/DESKTOP.md](DESKTOP.md#signing-in)).
- **Send to filex** - a right-click entry in the computer's own file manager (File
  Explorer, Finder, GNOME Files, Nemo, Thunar, Dolphin, PCManFM): the window asks for the
  folder, and the account when there are several, then uploads files and whole folders
  there ([docs/DESKTOP.md](DESKTOP.md#send-to-filex-from-your-file-manager)).
- **Connect a phone with a QR code** - **User settings → Devices** lists the filex apps
  signed in to your account, each with **Disconnect** (a lost phone stops, and so do the
  folders it keeps in step), and shows a code the filex phone
  app scans. The phone names the server and the account and shows a number, filex names the
  phone, and the phone is signed in once you pick its number out of three: nothing typed, and
  it works with two-factor and SSO because you are already signed in. The code is a
  one-time ticket for two minutes, never a key. The phone app scans it in versions after
  0.2.0-beta.2 ([docs/BACKEND.md](BACKEND.md#connecting-a-phone-with-a-qr-code)).
- **A changed password signs your phones and computers out** - the form asks, with the box
  ticked, and says how many devices it signed out and how many API and SSH keys still work. A
  password an administrator resets always does it. One more box, for a stolen computer, ends
  every API key, connected app, SSH key, S3 key and NFS export of the account as well
  ([docs/BACKEND.md](BACKEND.md#patch-apiauthprofile-)).
- **Told when a device joins your account** - each phone, computer or app that is connected
  sends you a notification and an email with its name, the time and the address it came
  from; one click opens **Devices** (or **API keys** for an app), where you disconnect it
  ([docs/NOTIFICATIONS.md](NOTIFICATIONS.md#event-types--severities)).
- **Drag files out** - drag a selection onto the desktop or into another app: files arrive as
  files, a folder as one ZIP. Anything already here and anything up to 25 MB drops whole on the
  first drag, into a program too; the rest is filled in where it landed, and a larger file
  goes into a program with a second drag, once the window says that it is ready. What you keep on
  this computer drags out without a connection as well. In a Chromium
  browser a file drags out as a download (in the admin app too, through a one-file link
  that lasts a minute and works once), and since 0.69 a folder or a selection does too,
  as one ZIP behind a single-use link that lasts a minute, asked for only on the press
  that starts the drag (never on a hover or a selection change) and only for a selection
  within the server's limit (`capabilities.drag_zip.max_paths`)
  ([docs/DESKTOP.md](DESKTOP.md#in-a-browser)).
- **Keep on this computer** - right-click any folder, file or whole storage to mirror it
  under one filex folder on the machine (one per account, movable from App settings);
  everything else stays online-only, and every row says which it is (✓ ◐ ⟳ ☁). Without the
  server the window lists what is kept and opens it in this computer's own programs
  ([docs/DESKTOP.md](DESKTOP.md#without-the-server)). "Keep online only" hands the
  local copy back to the Trash, or leaves it
  ([docs/DESKTOP.md](DESKTOP.md#keeping-folders-on-this-computer)). **Sync this folder…**
  on the same menu syncs a folder into one you pick anywhere on the disk, and **Sync
  this file…** one file, under its own name - a settings file where its program reads it
  ([docs/DESKTOP.md](DESKTOP.md#a-single-file)).
- **Files On-Demand in File Explorer (Windows)** - one switch shows a storage in File
  Explorer the way OneDrive does: every file listed with its size and date, downloaded
  when something opens it, *Always keep on this device* and *Free up space* in the
  right-click menu, and what you change there sent to the server. Pause stops the
  background work, not a file you open; taking the folder out keeps what was downloaded
  ([docs/DESKTOP.md](DESKTOP.md#files-on-demand-in-file-explorer-windows),
  [the command line](SYNC.md#files-on-demand-windows)).
- **Folder sync** - pair a local folder with a server folder and they stay in step both
  ways while the app sits in the tray, **live**: a save in the browser is on disk in about
  a second and a local save on the server just as fast (the engine follows the server's
  change stream and the file system, with a full check every 30 s as the safety net),
  both versions kept when both sides change at once, parallel transfers and listings, a
  first run that resumes where it was interrupted, deletions restored from the server's trash, and an engine that
  refuses to turn a missing folder into a mass delete ([docs/SYNC.md](SYNC.md)).
- **Opens Office documents off your own disk** - double-click a `.docx`/`.xlsx`/`.pptx`
  (or any of the ten Office types, or a `.csv`) and it opens in the editor your server runs, on a
  machine with no Office installed - and every other kind an app on one of your servers opens (a
  `.psd` where a server has an app for it), with filex added to the system's "Open with" for those
  kinds as the apps come and go. A document inside a folder you keep on this computer
  opens as itself; anything else is copied up, edited, and written back over the original -
  or beside it, when the editor saves it in another format (an old `.doc` comes back as `.docx`)
  ([docs/DESKTOP.md](DESKTOP.md#opening-documents-from-your-computer)). A document that
  changes on disk while it is open - an agent rewrote it - is never saved over: the editor
  shows the new version, or asks first when you have unsaved edits
  ([When the file changes while it is open](DESKTOP.md#when-the-file-changes-while-it-is-open)).
- **Mount as a drive** - one button in App settings attaches the server as a drive of the
  operating system, the same one `filex mount` makes, and it comes back with the app until
  you detach it. End-to-end encrypted folders open on it with their password, and a
  document on it opened with filex joins whoever is editing it
  ([docs/DESKTOP.md](DESKTOP.md#mounting-the-server-as-a-drive)).
- **⌘K searches every account** on the rail, grouped under one badge per account, each
  searched, downloaded and dragged out with its own sign-in ([docs/SEARCH.md](SEARCH.md)).
- **Your notifications and your account in the window** - the top bar ends as the web
  app's does: the **bell** (unread count, the newest rows, *Mark all read*, the full list)
  and the **avatar** with *User settings* - the web app's own settings dialog, opened
  **inside the window** - and *Admin panel* for an administrator. A click on a
  notification lands in the window, the folder with the file selected. Signing out stays
  in the app's own *App settings → Accounts*
  ([docs/DESKTOP.md](DESKTOP.md#notifications-and-your-account)).
- **Speaks your account's language** - the window, the tray menu, the notifications and
  the sync engine's messages under each folder use the language of the account on
  screen, and *User settings → Preferences → Language* changes the account's, so the web app follows
  ([docs/DESKTOP.md](DESKTOP.md#language)).
- **Signs in through your browser**, so SSO and MFA behave exactly as they do on the web.
- **A server with a self-signed certificate** - an account can accept its server's
  certificate (**Advanced** at sign-in, or the account in App settings), for the window
  and the sync engine alike, with a warning under the switch; the CLI's
  `--insecure-skip-tls-verify` does the same and keeps it with that one address
  ([docs/DESKTOP.md](DESKTOP.md#signing-in), [docs/CLI.md](CLI.md#a-server-with-a-self-signed-certificate)).
- **Updates itself** - downloads quietly, installs on quit; `FILEX_NO_UPDATE=1` opts out.
  The Mac app does not update itself yet: the build is unsigned, so it is updated by
  downloading the new one (or `brew upgrade`) until it is signed.
  Every release is installed over the previous one on real Windows and Ubuntu machines,
  x64 and arm64, before it ships, and must leave one copy of the new version where the
  old one was, with your accounts and settings ([Updates](DESKTOP.md#updates)).
- **Runs without being installed**, if that is what you need: the Windows **portable**
  `.exe`, the Linux AppImage and the macOS `.zip` all run from wherever you put them. The
  portable Windows copy keeps everything it has in one `filex-data` folder beside itself,
  so deleting that folder leaves nothing of yours on a machine that is not yours - the
  trade is that it does not update itself.
- **Windows of its own** - each document opens in **its own window** (titled with the file's name), the windows are **frameless** with the app's own controls (native traffic lights on macOS), and **User settings → Preferences → This device → Open files with** chooses single- or double-click to open ([docs/DESKTOP.md](DESKTOP.md), [docs/SYNC.md](SYNC.md)).
- **Linux, and Chromium's sandbox** - the `.deb`, `.rpm` and AppImage never run without
  Chromium's sandbox. The `.deb` and `.rpm` need nothing; on Ubuntu 23.10 and later an
  AppImage needs a one-time AppArmor profile, and the app says so and shows the step
  ([AppImage on recent Ubuntu](DESKTOP.md#appimage-on-recent-ubuntu)). The Snap runs
  without Chromium's sandbox, inside the snap's strict confinement, and needs nothing
  either ([The snap and the sandbox](DESKTOP.md#the-snap-and-the-sandbox)). It is built on
  `core24` (Ubuntu 24.04) with Snapcraft's GNOME extension, on x64 and arm64: its first
  install also brings the GNOME runtime, the graphics libraries and the GTK themes as
  shared snaps.
- **On a phone, the web app installs like an app** - an icon on the home screen and a window of its own, under your instance's name and logo when it is branded ([The installed app](CONFIGURATION.md#the-installed-app-pwa)). A band at the bottom of the sign-in page and of the file list offers it from the first visit: Android's **Install**, the browser menu's way until the browser offers one, or the iPhone and iPad's **Share → Add to Home Screen**; a phone is never offered the desktop app, and once installed nothing is offered. Notifications reach the phone while filex is open, and with it closed through Web Push once you turn it on for the device ([On a phone or a tablet](DESKTOP.md#on-a-phone-or-a-tablet-the-web-app), [Web Push](NOTIFICATIONS.md#web-push)).
- **An Android app, in beta** - [filex for Android](https://github.com/BRF-Tech/filex-mobile): your server on your phone, with a fingerprint lock, offline files and Share to filex; installed with Obtainium or the APK, against filex 0.54.0 or later. What it sends and to whom is on [its privacy page](MOBILE-PRIVACY.md).
- **CLI client** - the same binary reaches a remote server (`filex client`, `filex sync`) with no server-side plugin: copy and move across storages, the trash, versions, tags, app actions, archives and your links, each server job followed to its end; `filex client login --realm` signs in to a tenant, `filex client logout` ends the session on the server too, `filex encrypt` makes encrypted folders, `filex vault` mounts and tidies a vault, `filex sync run --json` hands a program the engine's events (one JSON event per line, each with a stable code and the engine's sentence in the account's language - the desktop app shows exactly those: [the event stream](SYNC.md#the-event-stream---json)), a refusal prints the server's own sentence, and a saved session is only ever sent to the address it was saved with ([docs/CLI.md](CLI.md)).

## Embedding

- **Embeds anywhere** - the same UI ships as a Vue 3 component, a React component and a
  framework-agnostic `<filex-explorer>` web component. Put a real file manager inside
  *your* product, backed by your own filex server and locked to a per-tenant folder.
  The navigation panel comes with it - `<filex-explorer sidenav ui-profile="simple">`
  is the whole opt-in for a host page that never touches JavaScript.

The React component and the web component have **no stylesheet to import** - the look
travels inside the bundle and is injected on mount (the Vue package's is
`@brftech/filex-core/style.css`). ⚠ A bundler will need the
optional viewer packages externalized (`monaco-editor` and friends), which
[docs/INTEGRATION.md](INTEGRATION.md) shows in one `rollupOptions.external`
line; every one of those imports is guarded, so the viewers degrade rather than break.

`sidenav` turns the navigation panel on (it is on by default; the attribute is
there so a host page can state it either way), `connections` adds its "How to
connect" and "API keys" entries, and `ui-profile="simple"` presets the
power-user chrome off. All three are ordinary `config` keys, so the Vue and
React wrappers set them the same way - see
[docs/INTEGRATION.md](INTEGRATION.md).

An embed speaks its visitor's language: the one they picked in its **⋯ →
Language** (kept in their browser), their account's when the credential is
theirs, then their browser's languages that the server offers, language packs
included. The host's `locale` is the default below those
([Language](INTEGRATION.md#language)).

- **An explorer that is the page** (0.74) - `fill` draws an embed with no border, no
  rounded corners and no minimum height, for a host whose whole window is the explorer,
  and `theme-change` tells the host light or dark, at the start and at every change, so
  its own bars match ([INTEGRATION.md → Size and frame](INTEGRATION.md#size-and-frame)).
- **Viewers that need no CDN** (0.74) - pdf.js's worker and the 3D viewer's decoders come
  with the packages and are taken from beside their other files, so a PDF or a compressed
  3D model opens with only the filex server in reach, and nobody else sees who opened it.

Multi-tenant hosts typically proxy the API server-side, inject a **confined token**
(`root: tenant-folder`) per request, and strip client headers - the sandbox is enforced by
the backend, not the widget. Such a token is `kind: "app"`, so the panel hides the
surfaces that belong to one person - API keys, Recent, Starred, Shared with me -
while Upload, the storages, Trash and "Connections" stay. See
[docs/INTEGRATION.md](INTEGRATION.md) and
[docs/MCP.md](MCP.md#token-kinds---user-vs-app).

- **Connecting an app with Allow** - an app on another server (a webmail plugin, a
  dashboard) gets a person's own filex key without anybody copying one: it sends
  them to filex's sign-in page, they sign in however filex signs people in and
  answer **Allow**, and the app's server exchanges a one-time code (PKCE) for a key
  that is theirs, trimmed to what they may do and revoked on their API keys page.
  Secure by default: an app connects only back to a trusted return address an
  administrator listed ([INTEGRATION.md → Connecting an app with Allow](INTEGRATION.md#4h-connecting-an-app-with-allow)).
- **A shell around the explorer** (0.70) - an app that wraps the explorer, such as the
  filex phone app, gets what a browser tab does not need: the explorer finds the
  storages itself when it is given none, `uploadFiles(files, path?)` sends a share
  target's files through the explorer's own upload, `downloadFile` and `shareFile`
  let the host save a file or open the system's share sheet with its own key (the
  link dialog stays as **Share by link…**), `startUpload` lets it upload in the
  background and draw its progress in the explorer, and `closeTopLayer()`, `canGoUp()` and
  `goUp()` drive a Back button with the explorer's own rules. Without the hooks
  nothing changes ([INTEGRATION.md → A shell around the explorer](INTEGRATION.md#4i-a-shell-around-the-explorer-download-share-and-back)).

⚠ An embed that rides on the visitor's own filex **session cookie** (no token) from a
page on another origin - a sibling subdomain included - can read, but every
change it sends is refused (`403 cross_origin_refused`) until that origin is in
`FILEX_CORS_ALLOWED_ORIGINS`; the default `*` does not grant it. A bearer token, a host
that proxies with a key, the desktop app and the installed web app need nothing
([docs/CONFIGURATION.md](CONFIGURATION.md#requests-from-other-origins)).

⚠ Keep the packages and the server on one version: **`@brftech/filex` `X.Y` needs a
filex `X.Y` server**. Which files open for editing, the input limits and the version line come
from the server's capabilities, whether a file is end-to-end encrypted comes from its
row, and the packages keep no copy to fall back on ([docs/API.md](API.md)).

⚠ An app that prints (`ui.print`, 0.55) prints from a page of filex's own, in a frame.
Where the web component runs on another site, list that site in `FILEX_FRAME_ANCESTORS`,
or the app is told printing is unavailable
([Security headers and framing](CONFIGURATION.md#security-headers-and-framing)).

## Apps

A **storage plugin** teaches filex a backend it has never heard of. An **app**
teaches it a *thing to do with files* - sign them, convert them, send them to
somebody outside - and it is a different kind of plugin on purpose: a
**WebAssembly module that runs inside filex, in a sandbox** that hands it nothing
it was not granted. No filesystem, no network, no environment, no program on your
server: only the host functions its manifest asks for, each shown to the
administrator in plain words before anything is installed, and only the files
the person who ran it actually selected. The heavy engines an app may want
(ffmpeg, ImageMagick, Ghostscript, poppler, rsvg) are the server's own, offered
one permission per engine, each run kept inside a folder of its own, its arguments
held to one rule and ImageMagick under filex's own security policy
([ImageMagick security policy](CONFIGURATION.md#imagemagick-security-policy)); office documents go through the office engine - the
one the office editor app brings, run on the server in a process of its own,
or an ONLYOFFICE Document Server you connect - filex runs no LibreOffice.

An app may also bring - or be nothing but - **an interface of its own**: HTML,
CSS and JavaScript its author wrote, an editor or a viewer for a format. filex
serves it from the package you approved (pinned by its SHA-256) in a **sandboxed
frame**: an opaque origin that cannot read filex's session, cookies or pages, a
content policy filex writes from the app's grant (no connection, no storage, no
forms, no pop-ups), and one checked message channel through which filex hands it
only the files it was opened with and saves over them - a new version, or a
draft. It can add its own kind of file to **New document**, open in the editor
tab, and hand you a file to keep - each time you allow it. Its SDK is
`@brftech/filex-app-ui` ([an app's own interface](APP-PLUGINS.md#an-apps-own-interface)).
⚠ Browsers cannot entirely stop a page from sending data out (WebRTC ignores a content policy;
Chrome lets filex close it, in Firefox filex can only take it out of the page -
a seat belt, not a wall), so the install review says so plainly: **trust an
app with an interface as far as you trust its author with the files you open
in it.**

An editor that runs in the browser may ask for two narrow exceptions, each a
line of the review: frames of **its own package's** pages (`ui:frame-package`)
and reading the `blob:` addresses it made (`ui:connect-blob`) - never another
site, another app or a page of filex. A sandboxed frame cannot open the print
dialog either, so an interface with `ui:print` hands filex a PDF and **filex
prints it** from a page of its own: it asks every time, and the print dialog
opens only on the person's click on *Allow*
([Printing a PDF](APP-PLUGINS-API.md#printing-a-pdf-uiprint-055)). The camera is
filex's too: an interface with `ui:camera` (0.75) asks for pictures, you take
them in filex's own dialog, and the app gets the ones you keep
([Pictures from the camera](APP-PLUGINS-API.md#pictures-from-the-camera-uicamera-075)). An
**end-to-end encrypted file reaches no app on the server's side** - no action,
no ONLYOFFICE, and filex decrypts nothing for an app; it tells an interface
that a file is encrypted rather than pretending otherwise
([Which rows say `encrypted`](APP-PLUGINS-API.md#which-rows-say-encrypted)).
The one way in is the browser's and yours: an interface whose manifest asks
for encrypted folders is granted **`files:e2e-plaintext`** - the review says
in its own words that the app sees every such file opened with it - and is
offered a file of a folder you have unlocked or a vault you have opened, which
your browser decrypts for its frame and encrypts again before it is saved
([A file of an encrypted folder, in the clear](APP-PLUGINS-API.md#a-file-of-an-encrypted-folder-in-the-clear-encrypted_folders-056),
[Editing in an app](E2E-ENCRYPTION.md#editing-in-an-app)). An app granted
**`files:co-edit`** edits a file **together** with other people through
filex's relay - what each one changes reaches the others sealed, in one order,
the app never holds a key, a person who may only read the file watches every
change live, and changes a dropped connection left behind are sent when the
file is opened again ([Editing together](APP-PLUGINS-API.md#editing-together-coedit-056)).
The office editor app, [`filex-office-editor`](https://github.com/BRF-Tech/filex-office-editor)
(ONLYOFFICE's editor in the browser, with no Document Server), is built on
exactly these: it prints through filex, on a phone it opens a document to
read, with **Edit** opening the folded desktop editor
([On a phone](E2E-OFFICE.md#on-a-phone)), its 0.2.0 and 0.3.0, made for
filex 0.56, edit documents in encrypted folders and together, and its 0.4.0,
made for filex 0.57, brings an office engine filex runs on the server for
office thumbnails and the apps' office conversions. So **you do not need a
Document Server** - not to edit office documents, alone or together, and not
for filex's office thumbnails or server-side office conversions: the office
editor app is enough, and a Document Server you have stays supported and
optional ([ONLYOFFICE.md → The office engine without a Document Server](ONLYOFFICE.md#the-office-engine-without-a-document-server);
everything the app does, and moving from a Document Server to it:
[OFFICE-EDITOR.md](OFFICE-EDITOR.md)).

What an app adds lives where everything else does: rows in the file menu, screens
filex draws for it or its own interface, jobs in the same
queue as a copy - with progress, **Cancel** and a result that is versioned,
scanned and indexed like any other write - a section in a file's details, a home
screen under **Apps** in the navigation, and, when it needs somebody without an
account, a link that is an ordinary **share**: in the same list, under the same
PIN lock-out and expiry policy, revocable by you like every other link, and never
worth more than its creator: a job started from it passes the same checks as one
started inside filex (an action you switched off stays off, the creator's access
to the document is read again), and it stops working when the creator's account
is switched off - until it is switched back on. The screens filex draws obey
filex's rules whoever wrote them - every choice visible rather than hidden in a
dropdown, nothing folded behind "advanced", one question per step. An app you
grant `schedule` is also woken once an hour, at the minute it chose, to do its own
scheduled work as an ordinary job in the queue - a signature request that closes
itself at its deadline and sends the reminders you asked for.

An app can also be **set up once before it runs**: it installs as *Needs setup*,
runs nothing until its wizard is finished - its own questions, the addresses it
answers on (under this filex's own address, or a host of its own that answers
that app and nothing else of filex), who may use it - and **Reconfigure** erases
what it keeps and opens the wizard again, after its name is typed back. An app
granted `data` keeps **a small store of its own**, beside filex's database and
never in it (a file per app, or `FILEX_APP_DATA_DSN` for a PostgreSQL database
several replicas share), and an app with routes answers **public addresses**
on warm instances, with a guesser held back and a flood kept off the rest of
the server. An app holding the **link-shortener role** makes links short:
**Get short link** in the share dialog, on file requests and in My shares (since
0.64 with a code of your own, when the app lets you choose one), the
short address in a mailed link and the share sheet, and an uploader's answer
([Setting an app up](APP-PLUGINS.md#setting-an-app-up),
[Short links](APP-PLUGINS.md#short-links),
[Public routes](APP-PLUGINS-API.md#public-routes-060)).

An app granted **`media:stream`** **streams** a video it was opened with: as it
is, with byte ranges, or converted by the server's ffmpeg while it plays, from
any second and without a copy - ffmpeg reads the file from filex over a
loopback address, on the graphics card when filex finds one that works. The app
names output options and filters from fixed lists, never an input or a path;
the stream's address carries a token of its own, bound to the person, their
sign-in, the app and the file; and the server's limits (two conversions at
once, one per person, by default) keep a small NAS usable
([Streaming media](APP-PLUGINS-API.md#streaming-media-mediastream-063),
[CONFIGURATION.md → Streaming media](CONFIGURATION.md#streaming-media),
[GPU installation](INSTALLATION.md#gpu-installation-for-videos)). Where an
administrator turns on **Run on share links** for an app with a viewer, a
shared file opens in that viewer **right on the link's page**, for whoever
holds the link: read-only and nothing kept, every rule of the link asked again
while it plays, a link with a download limit never streamed, and a pool of its
own, so visitors never take what your people need
([A viewer on share links](APP-PLUGINS.md#a-viewer-on-share-links-063),
[SHARING.md](SHARING.md#a-file-opened-in-an-app-on-the-link-063)).

Not every app runs code. A **language pack** is a manifest of strings and nothing
else: it installs from the manifest alone - no module, no Go, no release - never
starts a runtime, and adds its language to the explorer, the admin panel, the
public pages and the text the server writes. **Apps and plugins → Apps** lists it as a
*Language pack* with its coverage of the running version, and anything it lacks
shows in English. Spanish, German and French ship as examples, and
`BRF-Tech/filex-lang-template` walks a translator from export to install.

Seven apps ship alongside filex, as public repositories you can install, read and
fork. The first two are modules, the next three are only an interface, with nothing
that runs on the server, the video player is both, and Folder colors is a module:

- **[e-Signature](https://github.com/BRF-Tech/filex-sign)** - `BRF-Tech/filex-sign`. **Sign…**, **Request signatures…**, **Sign / Fill** and **Verify** on a PDF, and only on a PDF (an office document is turned into one with **Convert** first). People on this filex sign inside it, from a notification that opens the right screen; anybody else, by name or email, gets a **private link**, behind a PIN unless you say otherwise - one filex keeps for you (see *Sharing*). A request is a short wizard: who signs and in what order; the boxes **defined first** - a name, whose it is, required or not, a date's layout - and **placed on the page after**, two questions on two screens; how long it stays open, whether the file is **frozen** meanwhile (for everybody, administrators included), and whether an **audit trail PDF** is written at the end. Reminders and the deadline run on their own, and the requester follows every signer in the file's details and on the app's home screen. The result is a PAdES-signed PDF that is **certified and sealed**: the first signature certifies the document so later ones may only fill in and sign, and when the last one lands **filex itself seals the whole file** with the installation's own seal, locked so that any change after it is reported as not permitted. The **SHA-256 of exactly those sealed bytes**, the seal's fingerprint and how to check them go to the requester and to every signer, inside and outside, and into the audit trail, and every signer gets a receipt. Optionally the signed file stays **locked in filex** until an administrator lifts it. **Verify** reports any signed PDF: every signature, the certification, the seal, and whether this is the file whose hash was sent. **Signing keys never leave the server**: the instance's own certificate authority (or one you import) issues a certificate per signer, and the key that made a signature is destroyed seconds later - the seal's key is the one exception, held by the host and never handed out ([docs/APP-PLUGINS.md](APP-PLUGINS.md#signing-documents-end-to-end)).
- **[Convert](https://github.com/BRF-Tech/filex-convert)** - `BRF-Tech/filex-convert`. **Convert…** on any file or selection: images, video, audio, documents, e-books, archives, data, subtitles and fonts. The target is picked from buttons grouped under their category, then only the settings that matter for it, then a review. Most conversions run in pure Go inside the sandbox; the rest use the server's engines when they are installed, and a target that needs a missing one says so instead of being silently absent ([docs/APP-PLUGINS.md](APP-PLUGINS.md#converting-files)).
- **[Office editor](https://github.com/BRF-Tech/filex-office-editor)** - `BRF-Tech/filex-office-editor`. Word, Excel and PowerPoint documents (and their OpenDocument kin) open in **ONLYOFFICE's editor, running in the browser**, in place of the preview and with **no Document Server**: the editor's files come from the app's package, the document is converted in the browser, and **Save** writes a new version. **New document** gets Word, Excel and PowerPoint rows, *Download as* and **Print** go through filex, and on a phone a document opens to read, with **Edit**. Its 0.2.0 and 0.3.0, made for filex 0.56, add documents in encrypted folders and several people editing one at once ([E2E-OFFICE.md](E2E-OFFICE.md)); its 0.4.0, made for filex 0.57, opens every kind a Document Server edits (`.doc`, `.xls`, `.ppt`, `.rtf`, `.csv` and the rest), saves a legacy document beside it as OOXML and a changed one as a conflict copy, takes dictionaries for more languages, and brings the office engine filex runs on the server for office thumbnails and conversions ([ONLYOFFICE.md](ONLYOFFICE.md#the-office-engine-without-a-document-server)). AGPL-3.0, based on ONLYOFFICE Docs by Ascensio System SIA.
- **[filextext](https://github.com/BRF-Tech/filextext-app)** - `BRF-Tech/filextext-app`. An **end-to-end encrypted text workspace** in a single `.fxtxt` file: pages and folders on the left, tabs on top, AFFiNE's BlockSuite editor in the middle (headings, lists, to-dos, code, tables, images, links between pages, Markdown in and out). It is encrypted **in your browser** with the same keys and recovery key as filex's [encrypted folders](E2E-ENCRYPTION.md); filex stores ciphertext and never sees the password or a word of the text. A `.fxtxt` opens in it in place of the preview, and **New document** gets *Encrypted workspace (.fxtxt)*.
- **[draw.io](https://github.com/BRF-Tech/filex-drawio)** - `BRF-Tech/filex-drawio`. The **draw.io** diagram editor, inside filex: `.drawio` and `.dio` files open in it in place of the preview, **Save** writes a new version, and **New document** gets *draw.io diagram*. draw.io's own files are served from the app's package (pinned by its SHA-256); it reaches nothing outside it.
- **[Video player](https://github.com/BRF-Tech/filex-video)** - `BRF-Tech/filex-video`. Plays videos in the browser, **the ones the browser cannot play included**: a camera's 4:2:2 10-bit HEVC or H.264, ProRes, MXF, AVCHD, AVI, WMV, MPEG-2. A file the browser plays is streamed **as it is**; anything else is **converted on the server while you watch**, by filex's ffmpeg, to H.264 and AAC at 1080p, 720p or 480p (never larger than the video), HDR tone-mapped to SDR, on the graphics card when filex finds one that works (Intel Quick Sync, VA-API, NVIDIA NVENC) and on the processor otherwise. It tries the file as it is first and switches to a conversion by itself when no picture comes; nothing is stored. It needs filex 0.63.0 and, to convert, ffmpeg on the server (the full image has it); Safari plays a file as it is but not a conversion. Where an administrator allows it, it plays a shared video on the share link's page ([GPU installation](INSTALLATION.md#gpu-installation-for-videos), [A viewer on share links](APP-PLUGINS.md#a-viewer-on-share-links-063)).
- **[Folder colors](https://github.com/BRF-Tech/filex-folder-colors)** - `BRF-Tech/filex-folder-colors`. **Folder color…** on one folder or several: a color from a palette of fourteen or any HEX value, one of filex's sixteen icons or an SVG of your own, **just for you** or **for everyone** who sees the folder (that one takes edit permission on it), and **Back to default**. filex keeps the look and draws it in every view ([The explorer](#the-explorer)); the app asks for `folders:look` alone and reads no file. Needs filex 0.66.0.

**Install one from GitHub** - *Admin → Apps and plugins → **Apps** → **Install an app** →
GitHub repository*: type `BRF-Tech/filex-sign` and the release tag. filex reads the
repository's `filex-app.json`, downloads the module (or the interface's
package) it names and refuses it unless its SHA-256 matches, then stops at the
**permission review**. Nothing is
installed until you have read every permission and ticked *I understand*; the
grant is exactly that list, and an upgrade that asks for more stops at the review
again. `FILEX_PLUGIN_TRUSTED_KEYS` makes signed modules mandatory (a GitHub
install carries no signature, so on such an instance upload the module with its
signature instead). Every download - an app, its update check, a storage plugin - goes
to public addresses only, judged after DNS and on every redirect: to install from a
server on your own network, upload the files. Apps are off in demo mode. An API key - an agent, a script,
the CLI - cannot install one: it **leaves a request**, filex freezes the bytes
and permissions it would install, and an administrator approves it under
**Apps and plugins → Install requests**.

**Install one from a store** - an app store such as [filex Apps](https://apps.filex.sh)
sends you to this filex with an **install link**
(`/admin/store-install#store=…&intent=…`). The link only opens the same review: filex
reads the app from its GitHub repository at the commit the store approved, holds it to
the store's pins - the manifest's, the module's and the interface's SHA-256, the name,
the version, the permissions - and installs nothing until you press **Install**. The
first link from a store asks you to **trust** it and shows the fingerprints of the keys
it signs with; compare them with what the store publishes. A link is made for one filex
and works once, and the store is told how it ended. `FILEX_APP_STORE_URLS` /
`FILEX_APP_STORE_KEYS` trust stores by configuration instead, and then no other
([Installing from a store](APP-PLUGINS.md#installing-from-a-store)). A store
lists **storage plugins** too, through the same link and the same review: the
build is held to the store's pin, its signature names the plugin, the version and the
platform ([What is signed](PLUGINS.md#what-is-signed)), and the store's plugin
validator ran its Linux build in a container with no network before it was listed
([Installing a storage plugin from a store](PLUGINS.md#installing-from-a-store)).

**Let people ask for one** - the navigation panel's **Apps → App store** opens filex's own
screen over a trusted store's catalog, in the web app and the desktop app alike: read and
verified on the server from the store's signed index, never a frame of the store. A person
asks for an app - or, on the **Storage plugins** tab, a storage plugin - with a reason and
follows it under **My requests**; the request waits on
**Apps and plugins → Install requests**, and approving it asks the store for a fresh install link and
opens the same review. **Admin → Apps and plugins → Apps → Store screen** turns the screen on, picks
the stores and who sees it, and **Trusted stores → Connect** binds this filex to a store with
a one-time code ([The store screen](APP-PLUGINS.md#the-store-screen)).

**Paid apps.** A store may sell an app, and its license is the store's: filex keeps the
key encrypted and shows only its first characters, asks the store at install and every
day after, and when the store says a license is revoked, expired or out of seats the app
is **held** - installed, with its settings and records, running nothing - until the
license holds again, with a band on every admin page that names it. Nothing is removed by
a license. An app reads its own status with `fx.license.get()`, never the key
([Paid apps](APP-PLUGINS.md#paid-apps)).

**Who may use it.** An app can declare **permissions of its own** - a signing
app puts *Request signatures* behind one, while signing what you were sent
needs none - and you hand them out per role and per person like filex's own;
an action somebody does not hold is not in their menu and is refused if asked
for ([App permissions](APP-PLUGINS.md#app-permissions)).

**Thumbnails and Default apps.** An app can **draw thumbnails** of kinds filex does not
(handed one file's bytes and nothing else), and **Default apps** decides, per kind of
file, which app opens it and which draws its thumbnail, in which order; each person
picks among the openers left on, with *Always use this app* kept on their account - one
choice for the browser, the desktop app and an embed
([Default apps](APP-PLUGINS.md#default-apps-which-app-opens-a-file-and-which-draws-its-thumbnail)).

**Folder colors.** An app granted **`folders:look`** sets how folders look - a color
and an icon, the person's own or the team's - and filex keeps it and draws it in every
listing ([The explorer](#the-explorer)). Its screens get two field types for that,
`color` (swatches and a HEX box) and `emblem`, drawn by filex's field renderer and judged
by the server like every field
([Folder colors](APP-PLUGINS.md#folder-colours-folderslook-066),
[for app authors](APP-PLUGINS-API.md#folder-appearance-066-permission-folderslook)).

**Records that follow the file.** What an app keeps on a file (`state_set`: a signature it
waits for, a person's to-do) goes where the file goes: a rename or a move on any surface,
a move to another storage, the trash and back out of it; a delete for good removes it, and
a new file made under an old name starts with nothing
([Per-file state goes with its file](APP-PLUGINS-API.md#per-file-state-goes-with-its-file)).

**Nothing updates itself.** Once a day (and on **Check for updates**) filex
asks where each app came from - its GitHub releases, a language pack's branch,
or the manifest address it was installed from - for a newer version this filex
can run, and tells you: it waits under *Update available* (or *Needs approval*,
when it asks for more) until an administrator has reviewed what it changes -
permissions, module, interface files, notes - and approved it, and everybody
then uses that version. **Back to *version*** puts the one it replaced back.
Storage plugins can follow a source the same way. An app says which filex
versions it works with (`"filex": ">=0.47.0"` in its manifest), and filex will
not install it outside that range. filex's own promise runs the other way: an
app built for a release keeps working unchanged for at least 6 minor releases
or 12 months, whichever is longer, and an old manifest field, host function or
bridge call is refused only after a CHANGELOG has announced it
([Compatibility window](PLUGIN-KIT.md#compatibility-window)).

**Operator's guide:** [docs/APP-PLUGINS.md](APP-PLUGINS.md) - installing and
controlling apps, the signing round end to end, the converter, scheduled
wake-ups, and what guards an app's public links. **Writing one** (stock Go,
`GOOS=wasip1`, with a test kit): start from the template repository
[BRF-Tech/filex-app-template](https://github.com/BRF-Tech/filex-app-template) and
[docs/PLUGIN-KIT.md](PLUGIN-KIT.md); the
wire contract: [docs/APP-PLUGINS-API.md](APP-PLUGINS-API.md). The other kind
of plugin, a storage backend: [docs/PLUGINS.md](PLUGINS.md).

## AI agents and MCP

filex ships a token-authenticated automation surface at `/api/ai` (list, read, write,
move, copy, delete, search, share, zip) and speaks **Model Context Protocol** at `/api/ai/mcp`.
An agent also runs the explorer's own operations - copy across storages, app actions such
as **convert**, the operations queue, trash and version history, 7z/TAR archives, its
links and file requests, the bell, stars, comments and the permissions on an item it
owns - through the explorer's own handlers, so the rules are the explorer's. An admin
key reaches what the panel does (tenants, identity providers, sign-in security, Default
apps, webhooks, storages) through the panel's own handlers. `/api/ai` and `/api/files`
are described in an [OpenAPI 3.1 file](../backend/internal/api/openapi.json) a test
holds to the router. Hand an agent a token confined to one folder and it works there
with the explorer's own operations, and nothing outside it:

```bash
claude mcp add filex --transport http https://files.example.com/api/ai/mcp \
  --header "Authorization: Bearer <api-token>"
```

**Or no key at all: OAuth.** A client that takes only a URL (a custom connector,
an editor's remote MCP setting) finds filex's authorization server, registers,
and opens the browser on filex's own sign-in - password, LDAP or any identity
provider, nothing to configure there - where the person sees which app asks
for what and allows it. The client gets an hour-long key of the person's that
opens the MCP endpoint and nothing else, with a rotating refresh token; on a
multi-tenant install every tenant's address is an issuer of its own
([MCP.md → Connecting with OAuth](MCP.md#connecting-with-oauth-browser-sign-in)).

**An AI assistant in the explorer** - off until an administrator sets it up on
*Admin → AI assistant* against **Anthropic**, **OpenAI** or any
OpenAI-compatible server, or a local **Ollama** that keeps everything on your
network. It works through these same MCP tools, called inside the server **as
the person who asks** - their folder access, their root, their tenant, nothing
wider - and its panel streams the reply and shows every step a tool took. A
change that can be undone happens at once with an **Undo**; one that cannot (a
public link, an access change) waits on an **approval card**. Encrypted folders
and the vault never reach a model, every file content sent to one is in the
audit log with the provider and the model, conversations are kept per person on
the server for a set number of days, and the `ai.assistant` permission says who
gets the button ([docs/AI-ASSISTANT.md](AI-ASSISTANT.md)).

An API key carries permissions by verb (`read`, `write`, `delete`, plus `mcp` and `admin`)
and **comments** at a level of their own - `read`, or `comments:rw` to add and delete one,
which `write` does not give
([permissions with a level](RBAC.md#permissions-with-a-level-comments)) -
optionally **confined to a single folder**, gated by the same RBAC grants and roles as the UI,
and stamped with per-key identities so audit logs, shares and presence show *who* (which
integration) did what. The verbs hold on **every surface the key reaches** - `/api/ai`, the
MCP tools, the explorer's own routes (and so `filex client` and an embed), WebDAV, SFTP, FTPS,
and the S3 keys and NFS exports minted from it. Some acts are never a key's: installing a
plugin - an agent **leaves an install request** an administrator approves in the panel - and
making someone an administrator. A key must name
at least one permission - an empty list is refused, never read as "all of them" - and
**what it hands out can never be wider than the key itself**: asking through a read-only or
folder-confined key for an API token, an S3 access key, an NFS export or an SSH key with more
verbs, a root outside its own, or a longer life is refused with `403 token_ceiling` naming what
was too wide. An
agent's **move never overwrites**: an item headed for a name that is taken lands
beside it under a free one (`report-copy.txt`), exactly as a move in the UI does,
and the answer names the path it really landed on. And it knows
**encrypted folders**: every row says whether it is encrypted, ciphertext is never
handed out as if it were the file (`409 E2E_ENCRYPTED`), and plaintext written into an
encrypted folder is refused
([docs/MCP.md](MCP.md#encrypted-folders-and-fxe)).

A large file already on the agent's disk never fits through a tool call - its bytes would
have to travel through the model's context. **Upload tickets** fix that: one authorized
call pins the destination and returns a short-lived, single-use URL that needs **no
credentials**, so even an agent with no filex token can finish the transfer with
`curl -T bigfile <url>`. Details: [docs/MCP.md](MCP.md).

When filex says no, it says it the same way on every door: a stable `error` code to branch
on and the server's sentence in `message`, in the reader's language, to pass on as it is -
an app's run, an app store link, a plugin request and an install refusal included
([docs/API-ERRORS.md](API-ERRORS.md)). And a link an agent makes comes back with its
own download command, the `curl` and PowerShell lines written by the server
([docs/SHARING.md](SHARING.md)).

## Running it

- **Boringly deployable** - one binary or one container, on a host of its own or under a
  sub-path of one you share; SQLite by default, Postgres/MySQL
  when you want them; every driver switched by env vars. All three engines are
  migrated, compared against each other and written to by CI on every change
  ([what "supported" is checked to mean](DATABASES.md#what-supported-is-checked-to-mean)).
- **Driver-pluggable everything** - storage / auth / DB / queue drivers opt-in via env (`FILEX_AUTH_DRIVERS=local,oidc`, `FILEX_QUEUE_DRIVER=postgres`, …); the operating-system sign-in (`windows`, `pam`) is the exception, switched on from the admin panel once its test has passed.
- **Persistent op queue** - restart-safe queue in your own database (SQLite / Postgres / MySQL) or in Redis, worker pool with retries + cancel + admin dashboard. A copy, move or delete that an update or a restart cuts off goes on at the next start, where it was ([When the server stops](BACKEND.md#when-the-server-stops)). Every driver orders by priority, so the antivirus scan for a file somebody just uploaded is served ahead of the twenty thousand a first import queued. Unset, the driver follows the database ([Queue](CONFIGURATION.md#queue)).
- **Self-updating** - minor releases are announced for one-click upgrade, and patch releases install themselves once you allow it (`AUTO_UPGRADE=true`; out of the box filex only checks and tells you); an install a package manager owns (Homebrew, winget, Snap, a distribution package) or a container is told about new releases and the command to take them, and the admin page says it will only announce ([docs/UPDATES.md](UPDATES.md)).
- **Diagnostics** (0.69) - `filex doctor` on the server, or **Admin → Diagnostics** for the platform's administrator, checks the staging disk, pending migrations, settings that override the configuration, apps in error, every enabled storage and the update feed, and says what it found per check, each storage by name. A writable storage gets a small test object written, read back and deleted in its trash folder, so a run leaves nothing behind; a check never migrates or updates anything. A run has two minutes, and a storage left unchecked when they are up is reported as skipped; one run at a time, and a run from the admin panel is in the Audit log ([`filex doctor`](CLI.md#filex-doctor---check-a-local-installation)).
- **Nightly builds** - the server image (`ghcr.io/brf-tech/filex:nightly`, and one tag per night) and the desktop app for Windows, macOS and Linux of every night the full test matrix passed on a change on GitHub, on [filex.sh/nightly](https://filex.sh/nightly/) with the night, the commit and the checksums, and as a snap on the Snap Store's `edge` channel (x64 and arm64); not supported and not signed, for a copy of your data ([docs/INSTALLATION.md](INSTALLATION.md#nightly-builds)). Every release goes to all four of the Snap Store's channels, x64 and arm64 alike ([The Snap Store's channels](DESKTOP.md#the-snap-stores-channels)).
- **Settings live on the admin panel** - a variable that gives a setting its value only seeds it: the first start writes it, and the stored value wins from then on - the server's defaults, the search settings, `FILEX_TRUSTED_PROXIES`, the external services alike - and `filex settings reseed <key>` writes a changed variable on purpose; each row names the variable that gave its first value ([docs/CONFIGURATION.md](CONFIGURATION.md#variables-that-seed-a-stored-setting)). `FILEX_MULTI_TENANT` and the update policy stay in the environment. A first-boot seed that is ignored says so at every start: `FILEX_DEFAULT_STORAGE_*` on a database that already has storages logs one warning, as `FILEX_ADMIN_EMAIL` does ([Zero-touch seeding](CONFIGURATION.md#zero-touch-seeding)).
- **The public address, on the admin panel** - *Admin → General → Public address* sets the address every share link, file-request link, short link, emailed link and sign-in callback is built on, checked first, audited and applied at once with no restart; `FILEX_PUBLIC_URL` and `public_url` in `config.yaml` still win, and the card then shows the address read-only. Until it is set, the card offers the address you opened it at, a link handed back to the person who asked for it uses the address they reached filex at, and a link sent to somebody else is never built from a request's `Host` or forwarded headers ([CONFIGURATION.md → Public URL](CONFIGURATION.md#public-url), [ADMIN-PANEL.md → The public address](ADMIN-PANEL.md#the-public-address)).
- **Waits for its database** - started next to a database that is still starting (Compose, Helm with the chart's PostgreSQL, Portainer, Unraid), filex waits up to `FILEX_DB_WAIT` (two minutes by default) instead of exiting into a restart loop, and says in the log that it waits; a wrong password, a database that does not exist or a refused TLS handshake still stops it at once ([Waiting for the database](CONFIGURATION.md#waiting-for-the-database)).
- **The database password apart from its DSN** - `FILEX_DB_PASSWORD` (`db.password`) holds the PostgreSQL or MySQL password on its own, and filex writes it into `FILEX_DB_DSN` the way the driver reads it back, so a generated password with `/`, `?`, `#`, `%` or a space works as it is; the full Compose stack hands it over this way. When the DSN names a password too, `FILEX_DB_PASSWORD` wins and the start logs so ([The password apart from the DSN](CONFIGURATION.md#the-password-apart-from-the-dsn)).
- **Every sign-in setting in the Helm chart** - `auth.oidc`, `auth.ldap` and `auth.headerProxy` have a key for each of the 41 OIDC, LDAP and header-proxy variables filex reads, a test holds the chart to that list, and a switch is written as given - `false` included, nothing when it is not given - so `protocolLogin: false` really keeps directory passwords off WebDAV, SFTP and FTPS. A variable in `extraEnv` wins over the key for it, and the Secret names it once. The chart's bundled PostgreSQL is ready only once it accepts connections over TCP, keeps its password in a Secret, and its password may hold any character ([INSTALLATION.md → Sign-in settings in the chart](INSTALLATION.md#sign-in-settings-in-the-chart), [Kubernetes (Helm)](INSTALLATION.md#kubernetes-helm)).
- **Two addresses for a service behind a proxy** - draw.io and an ONLYOFFICE Document Server can be reached by filex at an address of their own (`http://onlyoffice` inside the stack) while the browser keeps the public one: *Admin → Office and previews* has an **Internal address (filex → service)** box under each URL, also in the API, the admin MCP, `config.yaml`, Helm (`internalUrl`) and the compose files; filex's own requests go there - draw.io's health check, and for ONLYOFFICE also conversions, thumbnails and saved documents ([ONLYOFFICE.md → When filex needs a different address for the Document Server](ONLYOFFICE.md#when-filex-needs-a-different-address-for-the-document-server)).
- **A setting that turns a protection off says so** - one warning, in the same words everywhere, stands under every such switch (a certificate or host-key check skipped, plain FTP allowed, SMTP without encryption, the sign-in attempt limit off, a provider's email addresses trusted) and says what that one exposes ([docs/ADMIN-PANEL.md](ADMIN-PANEL.md#settings-that-turn-a-protection-off)). A saved password, key or client secret goes only to the address it was saved for, over a connection at least as protected: a new SMTP host, identity provider address or storage endpoint, or a weakened connection, needs it typed again, on the save and on every test.
- **Single binary** - goreleaser matrix: linux/macOS/Windows × amd64/arm64. CGO=0, modernc.org/sqlite.
- **The server's words, one shape for every refusal** - a refusal answers a stable
  `error` code and the server's sentence in the reader's language (`message`), and the
  explorer, the admin panel, the desktop app, the CLI and an agent show the same words
  ([docs/API-ERRORS.md](API-ERRORS.md)) - an app's refusals, every app store and
  plugin request refusal, an install's refusal and the install review's filex range
  among them. The status lines are the server's too: what an update of an app or a
  storage plugin needs, an update undone, the version kept to go back to, and the Apps
  tab's own header. The rules a client would otherwise keep copies of -
  which files open for editing, the input limits, the notification events that cannot
  happen on this install - are published by the server, so no screen judges them
  differently ([Rules the server publishes](BACKEND.md#rules-the-server-publishes)).
- **A fault of the server's own answers with an id, not its error text** - when a storage
  driver, the staging area, the database or a version snapshot fails under a request, the
  answer says so in the reader's language with a `request_id` - the client's own
  (`X-Amz-Request-Id` on S3, `X-Request-Id` elsewhere) or a fresh one - and the error goes
  to the log under that id. The error's own words never reach the answer: they can name
  the storage's place on the server's disk and, for a key or an account confined to a
  folder, the folders above it. The S3 gateway, the web and agent API, MCP and WebDAV
  answer this way; a refusal the client can act on keeps its words
  ([API-ERRORS.md → Codes](API-ERRORS.md#codes)).
- **A stored file never runs as a page of filex** - whichever address serves it - the
  preview, a share link, the S3 gateway (a signed address included), WebDAV or the
  document server's download - a file comes back with `nosniff`, and HTML, SVG, XML or
  anything unknown with `Content-Security-Policy: sandbox`, so a script someone stored
  does not run with the session of whoever opens it; S3 and WebDAV clients get the bytes
  and the type as before (0.68, [PROTOCOLS.md](PROTOCOLS.md#what-every-protocol-shares)).
- **Secrets sealed at rest, sessions kept as digests** - what filex has to read back is
  sealed with `FILEX_SECRET_KEY`: S3 access keys, the Web Push key, identity provider and
  app secrets, a share link's PIN, the ONLYOFFICE secret saved on its card and, since
  0.68, two-factor secrets, a tenant's OIDC client secret, webhook signing secrets, the
  SMTP password and the keys of the sign-up links and the thumbnail addresses. Session
  tokens and two-factor recovery codes are kept as digests whatever the key, so a
  database or a backup holds no session anyone can sign in with, and
  `FILEX_ONLYOFFICE_JWT` is read from the environment and never stored
  ([The secret key](CONFIGURATION.md#the-secret-key)).
