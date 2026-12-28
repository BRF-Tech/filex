---
title: Releases
description: Every filex release with a plain-English summary of what changed - generated from the GitHub releases at release time.
---

<!-- GENERATED FILE - do not edit by hand. Your edits will be overwritten.
     Source:      GitHub Releases for BRF-Tech/filex
     Generator:   docs-site/scripts/fetch-releases.mjs
     Summaries:   docs-site/data/release-highlights.json (hand-written)
     Regenerate:  cd docs-site && npm run releases -->

# Releases

Every published filex release, newest first. This page is generated from the
[GitHub releases](https://github.com/BRF-Tech/filex/releases) by `npm run releases`, which is
run once when a release is cut - not by the site build, which would rewrite this
file on every contributor who ran it.

Whether filex installs a release by itself depends on which part of the version moved -
see [Updates](./UPDATES.md).

::: tip Latest - v0.75.0, 27 December 2026
A minor for everyone, with a security fix: please upgrade, and read the notes first if you use single sign-on. filex now tells you who is editing a document: the explorer marks it, a second person is told before they start, and filex mount and WebDAV take part. Rename many items at once with a preview and Undo. Move your files over from your own Nextcloud. Search by meaning and suggested tags are there for administrators who turn them on, over a local Ollama or a service of their choice. The desktop app lists and opens what you keep on the computer without the server, and "Send to filex" is in the file manager's right-click menu. Phones get row swipes, language packs translate the phone and desktop apps, a check finds damaged files, and changing your password can sign out your phones and computers too. Two changes that want one name at the same moment no longer replace one file with the other. Security: an account can no longer be reached through an email address its own user wrote. A new address counts once the link mailed to it is confirmed. Thanks to @nik-kl for the report. Before you upgrade: with SSO, LDAP, Windows, PAM or a header proxy, look through Admin, Users, filter Waiting, right after the first start: a marked account opens through that provider only once its address is confirmed. allow_plaintext is gone from the agent API and the MCP tools, and the server refuses a file that is not encrypted in an encrypted folder. The CHANGELOG has the full notes. The migrations run on the first start.
:::

```bash
docker pull ghcr.io/brf-tech/filex:slim-v0.75.0
docker pull ghcr.io/brf-tech/filex:full-v0.75.0
```

## v0.75.0

<span class="filex-release-date">27 December 2026</span>

A minor for everyone, with a security fix: please upgrade, and read the notes first if you use single sign-on. filex now tells you who is editing a document: the explorer marks it, a second person is told before they start, and filex mount and WebDAV take part. Rename many items at once with a preview and Undo. Move your files over from your own Nextcloud. Search by meaning and suggested tags are there for administrators who turn them on, over a local Ollama or a service of their choice. The desktop app lists and opens what you keep on the computer without the server, and "Send to filex" is in the file manager's right-click menu. Phones get row swipes, language packs translate the phone and desktop apps, a check finds damaged files, and changing your password can sign out your phones and computers too. Two changes that want one name at the same moment no longer replace one file with the other. Security: an account can no longer be reached through an email address its own user wrote. A new address counts once the link mailed to it is confirmed. Thanks to @nik-kl for the report. Before you upgrade: with SSO, LDAP, Windows, PAM or a header proxy, look through Admin, Users, filter Waiting, right after the first start: a marked account opens through that provider only once its address is confirmed. allow_plaintext is gone from the agent API and the MCP tools, and the server refuses a file that is not encrypted in an encrypted folder. The CHANGELOG has the full notes. The migrations run on the first start.

## What changed

⚠ **Before you upgrade, if an agent or a script writes into an encrypted
folder:** `allow_plaintext` is gone from the agent API and the MCP tools, and
the server refuses a file that is not encrypted there, whichever client sends
it (`409 E2E_PLAINTEXT_REFUSED`). Write to a folder that is not encrypted, or
upload through the web UI with the folder unlocked (see *Security*).

⚠ **Before you upgrade, if a script changes the email address of the account it
runs as:** `PATCH /api/auth/profile` with a new `email` no longer writes it. The
answer carries the old `email` and an `email_change` that waits until the link
mailed to the new address is confirmed, and the request needs
`current_password`. An administrator's own address is still written at once, but
no longer through an API key, and it needs `current_password` too.
`POST /api/auth/register/verify` needs the `password` of the sign-up (see
*Security*).

⚠ **Before you upgrade, if people sign in through SSO, LDAP, Windows, PAM or a
header proxy, or soon will:** an account whose address its own user wrote is no
longer opened by that address until it is confirmed. The first start marks the
accounts this may be true of, and their **first** sign-in through such a
provider answers `address_unconfirmed`. Those people can confirm the address
themselves, from their profile page or from the link the refused sign-in mails,
signed in to the account as before; or confirm the ones you know in **Admin →
Users**, filter **Waiting**. An account that has signed in through OIDC, or from
a directory that has a permanent id for it, is bound to its person already and
goes on opening for them. **Windows, PAM, a header proxy and a directory without
a permanent id kept no such bind before 0.75**: there the next sign-in of
everybody counts as the first, and a marked account is closed to its own person
until its address is confirmed. If you use one of these, go through the
**Waiting** filter right after the upgrade. The start also logs, by id, the
accounts without a password whose person has saved their page: they are not
marked, so check that their addresses are theirs. See
[SSO.md](./SSO.md#an-address-nobody-confirmed).

⚠ **Before you upgrade, if people sign in through Windows, PAM or a header
proxy:** their accounts are bound to them at the next sign-in (the SID, the user
number with the login name, the proxy's user name or the new `id_header`). An
account deleted on the machine and made again under the same name, or a person
renamed at a proxy that sends no permanent id, is refused
(`identity_mismatch`) until an administrator removes the bind on the person's
page.

### Security

- **An account is not given to somebody else by an address its own user wrote**.
- **With several tenants, the header proxy no longer opens another tenant's account**.
- **A sign-in with a password over WebDAV, SFTP, FTPS and the other file protocols is refused whenever the database leaves one of the questions it is decided by unanswered**.
- **The server refuses an upload into an encrypted folder that is not encrypted**.
- **`allow_plaintext` is gone**.
- **On a Windows host's local storage and an SMB share a path with a backslash names nothing**.
- **On a local storage and an SMB share a path is the name as the storage holds it**.

### Added

- **A language pack also translates the phone app.** The catalogue has the
  app's own screens, notifications and prompts (`mobile.*`), and a pack that
  translates them is what the app speaks, with a person's language, on Android
  and iPhone, offline too. Nothing changes for a pack without them: the app
  shows those texts in English. See
  [Writing a language pack](./PLUGIN-KIT.md#the-phone-app).
- **And the desktop app's own window.** Its settings, the tray menu, dialogs
  and notifications (`desktop.*` in the catalogue) follow the account's
  language, or the computer's, when a pack of the server translates them; until
  now they were in English or Turkish whatever the file list spoke. A
  right-to-left language turns the window around too. The texts are kept for a
  start without the server. Nothing changes for a pack without them.
- **Be told when a link is first downloaded.** The Share dialog has a new
  option, **Tell me when it is first downloaded**: one notification to the
  person who made the link, at its first download only. Off unless switched on
  for that link. Looking at a preview does not count, and the notification says
  nothing about the visitor. Also `notify_download` on `POST /api/files/share`,
  `POST /api/ai/share` and MCP `file_share`, and a new event for webhooks,
  `share.downloaded`. Migration `00157`.
- **The desktop window works without the server.** Folders and files kept on
  this computer are listed when the server cannot be reached, also when the
  app starts that way, and open in this computer's own programs. What you save
  goes up when the server is back. Everything that is not on this computer is
  marked, and what needs the server is not offered. Encrypted folders still
  need the server. A host of the explorer gives the same with
  `desktopSync.offline` and `openOffline`
  ([DESKTOP.md](./DESKTOP.md#without-the-server)).
- **"Send to filex" in your file manager's right-click menu** (desktop app).
  Pick files and folders on your computer, choose the entry, and filex asks
  which folder - and, with several accounts, which account - they go to before
  anything is sent. They go up as a dropped folder does: whole trees, empty
  folders included, large files in resumable parts, encrypted in an encrypted
  folder, with progress in the operations center. In File Explorer the
  installer adds the entry and *Send to › filex*; on Linux the app adds it for
  GNOME Files, Nemo, Thunar, Dolphin and PCManFM; on a Mac a switch in App
  settings adds a Quick Action. A link inside a folder you send never brings a
  file from outside it. The Windows uninstaller and the `.deb` and `.rpm` take
  the entries back; elsewhere a switch in App settings does. No web
  page or `filex://` link can start it. Not in the Microsoft Store, Snap,
  Flatpak and portable copies
  ([DESKTOP.md](./DESKTOP.md#send-to-filex-from-your-file-manager)).
- **`sendFiles(send)`** on the explorer and the web component: a host hands over
  files without a folder, and the explorer asks where with its own chooser
  ([API.md](./API.md)).
- **An app around the explorer can take its uploads.** `config.startUpload` is
  asked before every upload a person starts (Upload in any menu, a drop of
  files or folders), first of all before anything is picked, so a phone app
  can open the system's picker and go on uploading with the app closed. What
  the app reports is drawn in the explorer's operations center, and the folder
  is read again as files arrive. Without the hook nothing changes, and
  encrypted folders and vaults never ask.
  ([docs/API.md](./API.md#download-share-and-back-for-a-host))
- **Swipe a row on a phone.** In the list on a phone, drawing a row sideways
  uncovers **Share**, **Move** and **Delete**. The swipe itself runs nothing:
  you tap one of them, and Delete asks as it always does. What you may not do
  with an item is not shown, right-to-left languages swipe the other way, and
  everything there is still in the row's menu for a keyboard or a screen
  reader. The list says once that its rows can be swiped.
- **Changing your password can sign your phones and computers out too.** Until
  now only the other browsers were signed out; a filex app connected to the
  account stayed in. The form in User settings → Security has a new box, **Also
  sign out connected phones and computers**, ticked from the start. The apps
  stop at once and ask you to connect again; the browser or device you are on
  stays signed in. API keys and SSH keys you made yourself keep working, and
  filex says how many there are; so does a computer connected before 0.49, which
  is listed as an API key. In the API the choice is `sign_out_devices` on
  `POST /api/auth/password`; without it nothing changes
  ([BACKEND.md](./BACKEND.md#patch-apiauthprofile-)).
- **A check for damaged files.** Admin → Protection can have filex read the
  stored files again in the background and compare each with the SHA-256
  recorded for it. A file its storage has damaged is listed there and
  administrators are told; nothing is changed or deleted. Files that had no
  SHA-256 get one from their first read. It is off by default and reads at
  most 10 MB per second unless you change that
  ([Protection](./PROTECTION.md#damaged-file-check)).
- **Move your files from Nextcloud yourself.** **New → Import from Nextcloud**
  (also in your account settings) signs you in at your own Nextcloud, asks which
  folder to bring and where to put it, and copies the files in the background.
  Files already here are skipped, replaced or kept beside the new one, as you
  choose; a file that cannot be copied is listed at the end with the reason;
  running it again copies only what is new or changed. Modification times are
  kept, quotas and permissions count for every file, and nothing in the
  Nextcloud is changed. Shares, tags, versions and calendars do not move.
  Administrators can switch it off, and decide whether a Nextcloud on the
  internal network may be reached (off by default). The sign-in is stored
  encrypted, so the entry appears only on a server with `FILEX_SECRET_KEY`.
  ([docs/IMPORT-NEXTCLOUD.md](./IMPORT-NEXTCLOUD.md))
- **Desktop: the Mac App Store package can be built** (`pnpm run dist:mas`), for
  Apple silicon and Intel in one package, in Apple's App Sandbox. Synced folders
  are the ones picked in the dialog and stay reachable after a restart. What the
  sandbox does not allow is left out of that copy: updating itself, mounting the
  server as a drive, opening documents from Finder. It is not in the store yet,
  and syncing in the sandbox is not yet measured on a Mac.
- **Dropping a file from the desktop app onto a program works on the first
  drag** for anything up to 25 MB: the drag waits a moment for the whole file
  instead of handing over an empty stand-in. A larger one is fetched while the
  window says how far it is, then *Ready - drag it again*
  ([DESKTOP.md](./DESKTOP.md#dragging-files-out)).
- **What you keep on this computer drags out without a connection**, a folder
  as its ZIP.
- **`POST /api/files/archive/download` says what the ZIP holds**: `signature`,
  so that a client with a copy need not download it again, and `withheld`, the
  files left out because the caller may not download them. `empty_folders: true`
  puts empty folders in ([API.md](./API.md#downloading-a-selection-is-two-requests)).
- **Rename many items at once.** Select several files or folders and choose
  **Rename all…** (or press F2): number them ("Holiday 001", "Holiday 002"),
  replace a piece of text, or add a date. Every new name is shown before
  anything happens, a name that is taken or not allowed is marked with the
  reason and holds the whole rename back, and file extensions stay as they are
  unless you say otherwise. The rename is one job in the operations center. The
  message that says it is done offers **Undo** for eight seconds; undoing leaves
  alone a file that has been put at one of the names since. Items in an
  encrypted folder are still renamed one at a time.
  ([docs/API.md](./API.md#bulk-rename))
- **filex knows who is editing a document.** A client that opens a file for
  editing can take a lock on it (`/api/files/locks`), and a second person is
  told who has it, in their own language, and since when. The locks are shared
  with WebDAV, and folder listings, search and the starred, recent and tag
  views carry `editing` on such a file. Who has a document open is said only to
  those who may open it. Two settings under **Admin → Settings →
  General** switch it off and bound the locks of one account (500); their first
  values come from `FILEX_FILE_LOCKS` and `FILEX_FILE_LOCKS_PER_USER`.
- **The explorer marks a file somebody is editing** in every view, and the
  details panel says who and since when. There the file's owner, an
  administrator and the holder can remove the lock
  (`POST /api/files/locks/break`); it is written to the audit log. The mark
  comes and goes without a reload.
- **`filex mount` takes that lock for the documents you edit.** A document
  somebody has open for editing opens for reading on another computer, and the
  window `filex mount` runs in says who has it. `--locks documents|all|off` says
  which files (Office and OpenDocument files by default); with an older server
  nothing changes ([CLI.md](./CLI.md#who-is-editing-a-document)).
- **When `filex mount`, folder sync or Files On-Demand keeps two versions of a
  document, the person who saved first is told too.** They get a notification that names both files and
  says which is theirs. New endpoint: `POST /api/files/conflict-copy`
  ([API.md](./API.md#conflict-copies)).
- **Search by meaning.** Advanced search has a new scope, **By meaning**: write
  what you are looking for in your own words and filex finds the files that are
  about it, even when they use other words. The results are the ordinary list
  with the ordinary filters, and hold only what you may open. Off until an
  administrator turns it on under **Admin → Settings → AI search**, over a local
  Ollama, OpenAI or any server that speaks OpenAI's API. The page says which text
  goes to which address before anything is turned on; an address on your own
  network needs a tick of its own; encrypted folders, the vault and the trash are
  never sent. The index is in filex's own database (SQLite, PostgreSQL, MySQL)
  with no extension, follows changed and deleted files, is made again when the
  model changes and is removed when the feature is turned off
  ([docs/AI-SEARCH.md](./AI-SEARCH.md)).
- **Suggested tags.** **Suggest tags** beside a file's tags proposes some that
  fit, from the model and from the files most like it that you can see. Nothing is
  written until you pick one, and text inside a file cannot add a tag or reach
  another file. A switch of its own on the same page, off by default. For the
  API: `scope=meaning` on `/api/files/search`, `POST /api/files/manager/tags/suggest`, `ai_search` in the capabilities, and the
  `admin_ai_search_*` MCP tools.
- **You are told when a device is connected to your account.** A phone, a
  computer or an app that is let in sends you a notification, and an email
  where mail is set up: its name, when, and the address it came from. A click
  opens **Devices** in your settings, or **API keys** for an app: where it is
  disconnected. The notice cannot be muted or held for a digest, stays in a
  bell that is switched off, and goes to a webhook only
  when the webhook names it (`device_connected`,
  [NOTIFICATIONS.md](./NOTIFICATIONS.md#event-types--severities)).
- **Apps can ask for pictures from your camera** (`ui.camera`, permission
  `ui:camera`, not given by default and shown when the app is installed). filex
  opens the camera in its own dialog; you take the pictures, and the app gets
  the ones you keep, never the camera itself. In the snap the camera needs
  `sudo snap connect filex-app:camera`. For app authors: `"ui": {"camera": true}` and `fx.camera()`
  ([docs](./APP-PLUGINS-API.md#pictures-from-the-camera-uicamera-075)).
- **Files left in the trash without an entry can be found and dealt with.** A
  delete that was cut short, because the server or the storage stopped in the
  middle, could leave files in a storage's trash that no list showed and
  nothing removed. The admin **Trash** page now looks for them on the storage
  you pick and puts them into a folder or deletes them for good. Nothing is
  removed on its own, and links are left alone. Do not use it on a bucket or a
  folder that a second filex server also uses
  ([docs/TRASH-VERSIONING.md](./TRASH-VERSIONING.md#files-in-the-trash-without-an-entry)).
- **An administrator can reset somebody's two-factor authentication.** For a
  person who lost their authenticator and their recovery codes: **Reset
  two-factor** in **Admin → Users**, on the row and on the person's page. It
  asks for the administrator's own password, deletes the secret and the recovery
  codes without showing them, signs the person out everywhere, tells them (by
  email too where mail is set up) and is written to the audit log. A tenant's
  administrator can do it for the ordinary accounts of that tenant, a platform
  administrator for a tenant's administrators too; an API key cannot. Also
  `POST /api/admin/users/{id}/reset-2fa`, a new event for webhooks that name it,
  `two_factor_reset`, and `filex admin reset-2fa --email <email>` on the server
  for the last administrator (#207).

### Changed

- **One filex mark everywhere.** The sign-in page, the panel, public links,
  the server's own pages, the desktop window, the site and the browser tab
  show the folder with "fx" that the app's icon already was, instead of the
  older folder with a tick. A logo of your own or a tenant's is shown as
  before.
- **A password an administrator sets signs the account out everywhere.**
  **Reset password** ended the browser sessions only, a new `password` sent to
  `PATCH /api/admin/users/{id}` and `filex admin reset-password` /
  `random-password` ended nothing. All of them now sign out every browser and
  every connected phone and computer. API keys made by hand keep working.
- `POST /api/tokens` takes `for_device`: a phone app says so for the key it
  makes to keep a folder in step, and the key ends with the devices. A folder
  key made by an app that does not say it yet counts as an API key.
- **Disconnecting a phone or a computer also stops the folders it keeps.**
  **Disconnect** under Devices, **Sign out** in the app and an administrator
  removing its key ended the app's own key only; a folder a lost phone kept in
  step has a key of its own, which went on working. Both end now.
- **A folder dragged out of the desktop app arrives as one ZIP**, in a folder
  and in a program alike. It used to be rebuilt file by file, which no program
  could take. The window says so when something is missing from the ZIP, and when
  a folder in it is encrypted.
- **A WebDAV lock without an end now lasts one hour.** A client that asks for
  no time limit, or for more than an hour, gets an hour, is told so, and may
  renew it as often as it likes. Until now such a lock stayed until the client
  let go of it, which a program that crashed never did.
- **A folder with somebody else's WebDAV lock in it can no longer be deleted,
  moved or replaced over WebDAV** (`423`): the document disappeared under the
  person editing it. Your own locks do not stop you. The folder's owner and an
  administrator can end the lock.
- **WebDAV locks are in the database** and no longer in
  `<data>/dav/dav-locks.json`. The first start carries over the locks that are
  live, so a document open during the upgrade can still be saved. After going
  back to an older version an open document may have to be opened again
  ([WEBDAV.md](./WEBDAV.md)).
- The office engine's page layout, edited templates and the built-in SVG engine
  use the system's random source, as the office conversion does.

**This release has more to it than fits on one page.** Not shown here: Fixed. It is in [CHANGELOG.md](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0750---2026-12-27), with each security fix in full and every earlier release.

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.75.0) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.75.0`

## v0.74.3

<span class="filex-release-date">25 December 2026</span>

A patch for everyone who runs the plain filex.exe on Windows, as a server or for filex mount and filex sync. Replace filex.exe by hand once more to get this version, with the program stopped: the version you have does the update, and that one still stops with "Access is denied". From 0.74.3 on, filex self-update works on Windows: it moves the running filex.exe aside, puts the new one in its place, and the next update removes the old file. Nothing else changes, there is no migration, and the desktop app, the images, winget and the other packages were not affected. Thanks to @monster1991 for the report (GitHub #204) and to @TuanChill for the fix (pull request #205).

## What changed

A patch for everyone who runs the plain `filex.exe` on Windows, as a server or
for `filex mount`, `filex sync` and the other commands. `filex self-update`
works there from this version on. The version you have does the update, and
that one still stops with "Access is denied": **replace `filex.exe` by hand once
more to get 0.74.3**, with the program stopped. After that `filex self-update`
does it. Nothing else changes; the desktop app, the images, winget and the other
packages were not affected. There is no migration and nothing to configure.

### Fixed

- **`filex self-update` works on Windows.** It stopped with "Access is denied",
  because Windows does not let a program that is running be replaced. The
  running `filex.exe` is now renamed to `filex.exe.old-<version>` first, and
  the next update removes that file. The update is done by the version you
  have, so replace `filex.exe` by hand once more to get this one. Reported by
  @monster1991 (issue #204), fixed by @TuanChill (PR #205).

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0743---2026-12-25)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.74.3) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.74.3`

## v0.74.2

<span class="filex-release-date">25 December 2026</span>

A patch for everyone who opens a filex server as a drive, keeps encrypted folders or runs long copies. With one document open on two computers through filex mount, the second save from Word, PowerPoint or Excel took the first one out of the folder, and nobody was told (GitHub #203). Both are kept now: the version just saved has the name, the other person's is beside it as a conflict copy, and the window filex mount runs in says so. Update the CLI on the computers that mount. A file going into an end-to-end encrypted folder is encrypted, or refused, by the folder it lands in: a dropped folder that merged with an encrypted one, and an upload tried again after its folder had been encrypted, could be stored unencrypted. A server that is updated or restarted puts its running copies, moves and deletes back in the queue and goes on where they were, instead of cancelling them. New in Settings is Devices: the filex apps signed in to your account, and a QR code that connects a phone, for phone app versions after 0.2.0-beta.2. The phone app also has a privacy page. There is no migration and nothing to configure.

## What changed

A patch for everyone who opens a filex server as a drive, keeps encrypted
folders or runs long copies. Saving a document from Word, PowerPoint or Excel on
a `filex mount` no longer takes another person's save out of the folder (GitHub
#203): update the CLI on the computers that mount, the server may follow in
either order. Files going into an end-to-end encrypted folder are encrypted or
refused by the folder they land in. A server that is updated or restarted goes
on with its copies, moves and deletes instead of cancelling them. And a phone
can be connected with a QR code. There is no migration and nothing to configure.
The restart into this version is still the old one's: it cancels what is running
then, so let long copies finish first. Files that are already stored are not
changed by the update.

### Security

- **An upload is encrypted by the folder it lands in, not by what is on screen**.
- **More places where the server writes a file itself check for an encrypted folder first**.

### Added

- **A privacy page for the phone app**, in English and Turkish:
  [docs/MOBILE-PRIVACY.md](./MOBILE-PRIVACY.md), served at
  `docs.filex.sh/MOBILE-PRIVACY`. The app and its store page open it.
- **Connect a phone with a QR code.** Settings has a new tab, **Devices**: the
  filex apps signed in to your account, each with **Disconnect**, and **Connect
  a phone**. The filex app scans the code on the screen, shows which server and
  account it is about to join and a number, and filex names the phone and asks
  which of three numbers it shows; the phone is signed in once you pick the right
  one, and a wrong one ends the code. No address and no password is typed on
  the phone, and it works however you sign in (two-factor, SSO, passkey). The
  code is a one-time ticket good for two minutes, never a key, and stops
  working when you sign out of that browser or change your password; the phone
  gets the same rights as an app that signs in through the browser, needs the
  same permission (`access.desktop`), and can be
  disconnected in the same tab. New routes under `/api/auth/device/`
  ([BACKEND.md](./BACKEND.md#connecting-a-phone-with-a-qr-code)) and
  `device_qr: true` in the capabilities. Scanning needs a phone app newer than
  0.2.0-beta.2; signing in by typing the address stays.

### Fixed

- **`filex mount`: saving from Word, PowerPoint or Excel no longer replaces
  somebody else's save without a word** (GitHub #203). These programs do not
  write into the document, they put a new file in its place, and the mount
  compared versions only for the first kind of save. With one document open on
  two computers, the second save took the name and the first one was no longer in
  the folder. Now both are in the folder: the version just saved has the name,
  the other computer's is beside it as `report (conflict 2026-12-20 15.04).docx`,
  and the window `filex mount` runs in says so. The other version is kept first:
  if it cannot be, the save fails and nothing is replaced. That holds with the
  version history on or off, for editors that keep a backup and for Windows'
  `ReplaceFile`. The document keeps its history, shares and comments, unless the new copy takes longer than two minutes to upload: the server may then record it as a new document, and the old one is in the trash with its history, shares and comments. Nothing is lost.
  Saves one after the other, by one person or in turn, make no second file. What it
  does not see is in [docs/CLI.md](./CLI.md#files-other-people-work-on).
- **Two renames onto one name at the same moment no longer replace one file with
  the other** when they come from the explorer, `filex mount` or the operations
  queue. Both could find the name free, most easily on S3, where a rename is a
  copy and a delete. Now one gets the name and the other is told that it is taken
  (`409 NAME_TAKEN`).
- **A document saved from Office by two people at the same moment no longer
  leaves its name blocked.** The end of one save could give the name a record
  while the other save was moving the file away: the document was gone from the
  folder, and nobody could save under its name until the next storage scan.
- **A server that stops no longer cancels the copy, move or delete it was
  running.** An update or a restart ended the job in hand as "cancelled"
  although nobody had cancelled it, and it was never taken up again: a folder
  on an object store stayed half in its old place and half in the new one, or
  half in the trash with no entry to restore it by. The job now waits in the
  queue and goes on at the next start where it was: items that are done are not
  done again, a copy goes on in the same place instead of beside its own half
  under a `-copy` name, a moved folder arrives whole, and a deleted one is one
  trash entry. A file somebody else put or changed there meanwhile is kept; on
  storage other than an object store, one that is empty or begins exactly as
  the source does cannot be told from the job's own half and is written over.
  The same goes for an upload being stored and for an app's job. An app's job
  that had begun to write its results gets a few seconds to finish them, and
  otherwise ends saying which ones are there, instead of writing them twice. An
  archive job cannot be carried on, since its password is never stored, and
  now says that the server restarted instead of "cancelled". A job you cancel
  yourself stays cancelled, also when you cancel it while the server stops.
- **An upload cancelled while it waited to be stored is over.** Its session went
  on saying that it was being stored: it could not be discarded and its bytes
  stayed on the server. The same for an app's job cancelled in the queue.
  Neither tells you any more that the upload you cancelled could not be stored.
- **A stopping server really finishes stopping.** Its process ended as soon as
  the web server had stopped listening, before the running jobs were put back
  in the queue and the database was closed. It now takes the time it needs, at
  most 8 seconds, so Docker's 10 are enough. `FILEX_SHUTDOWN_TIMEOUT` changes
  that, and the compose examples and the Helm chart now give it 25 seconds of
  the 30 they wait (`terminationGracePeriodSeconds` in the chart's values).
  A second Ctrl-C ends it at once.
- **A Cancel, or a stop, between the bytes and the catalogue no longer loses
  the item.** A file that had just moved into the trash or into another folder
  when the job was cancelled kept its old entry, and in the trash it could not
  be restored.
- **A queued job no longer stays "running" with nobody running it** when the
  database fails at the instant the queue takes the job, puts it back or writes
  how it ended. It stayed so until the next restart of the server. The write is
  now tried until it lands. A job whose row cannot be read at all no longer
  holds up the ones behind it, and is marked as failed after half a minute. A
  rename, restore or permanent delete that a stopping server had taken and not
  begun waits in the queue again.
- A rename through the explorer's API takes an optional `expect`, the version the
  file must still be, as an upload does, and answers with the version it renamed
  (`X-Filex-Version`); the mount uses it. Update the server and the CLI in either
  order: with an older server the mount still keeps both versions, and asks a
  little more to do so.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0742---2026-12-25), with each security fix in full.

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.74.2) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.74.2`

## v0.74.1

<span class="filex-release-date">24 December 2026</span>

A patch for everyone; please upgrade. The version history no longer loses content: restoring the oldest version of a full history works and keeps it, two saves of one file at the same moment both stay, and a save through a Windows network drive leaves one version instead of an empty one beside it (GitHub #201). The restore dialogs say that the current version is saved automatically, and offer the choice only where it decides something (GitHub #202). A WebDAV folder listing is whole or it fails, so a one-way sync client never takes a short list for deleted files, and a dead mount in a folder no longer makes filex forget what is below it. When the database does not answer a question about somebody's rights, a WebDAV download and a search are now refused instead of answered unchecked. PDFs and 3D models open in filex's phone apps. There is no migration and nothing to configure.

## What changed

A patch for everyone: please upgrade. Several of its fixes are about content
the version history could lose: restoring the oldest version of a full history,
two saves of one file at the same moment, and a save through a Windows network
drive, which left an empty version beside every real one and, with a short
history, pushed out the only content it had. Windows' and every other WebDAV
client now also get a whole folder listing or an error, never a short list, and
a question about rights that the database does not answer is refused
everywhere. There is nothing to configure and no migration.

### Security

- **A question about rights that the database does not answer is a refusal everywhere**.

### Fixed

- **A file being stored is never read half.** A file sent in parts is listed as
  soon as its last part is in, and read from there until the storage has it. A
  download that asked at that very moment could get the old bytes of an
  overwritten file or a `503`; one still running when the storage had the file
  was cut short; and a folder listed from the disk showed the size written so
  far. All three now give the whole file.
- **A PDF opens where the browser says it has no PDF viewer of its own**, as an
  Android app's WebView does: the preview could only offer it in a new tab.
  filex's own viewer now draws it there, page by page as they come into view.
  Every other browser goes on showing it in its own viewer.
- **A 3D model opens under a sign-in held in a header**, as in filex's phone
  apps. The viewer now fetches the model with the sign-in, as it does pictures
  since 0.69.2.
- **An app's screen uses the pdf.js files the host named.** `pdfWorkerUrl`
  reached the file viewer only. The new `pdfCMapUrl` and `pdfWasmUrl` name the
  folders of pdf.js's character maps and picture decoders, for older East Asian
  PDFs and scans; without them nothing changes.
  ([docs/INTEGRATION.md](./INTEGRATION.md#pdfjss-own-files))
- **A save through a Windows network drive leaves one version, not two**
  (GitHub #201). Windows' WebDAV client empties the file and then writes the
  content, and filex kept the empty state in between as a version of its own:
  half of the retention limit went to versions with nothing in them, and a new
  file's first version was always empty. With one version kept, the empty one
  pushed out the only content the history had. An empty state is no longer kept
  when the same person writes the content over it within 10 seconds; a file
  somebody empties and leaves empty for longer still is, and content is kept in
  every case. The rule is in
  [TRASH-VERSIONING.md](./TRASH-VERSIONING.md#what-triggers-a-snapshot).
- **Restoring the oldest version of a full history no longer loses it.** A
  restore keeps the content it replaces, and with 20 versions kept (or the
  number set under Protection) that pushed out the oldest one, before it was
  read: the restore failed and the version was gone. With one version kept,
  every restore failed so. The version being restored now stays until it is
  back, and the history is at its limit afterwards. A version that does not
  exist, or belongs to another file, is refused with a 404 before anything is
  changed; it was a 500, after a version had been taken and another pushed out.
- **A trim of the version history that the database stops half-way takes no
  content with it.** Versions over the limit are dropped row by row and their
  content after them; when the database refused one of the rows, filex deleted
  the content of all of them, and the versions still listed could not be
  restored any more.
- **Two versions of one file taken at the same moment are both kept.** Two
  saves, or a save and a restore, could take the same version number: the
  second one failed and deleted the first one's content on its way out, so the
  history listed a version with nothing behind it. Versions of a file are now
  taken one after the other, and each one's content is stored under a name of
  its own, so several servers on one database cannot meet there either.
  Versions you already have are read as before.
- **A version is recorded with the size of the content it holds.** A snapshot
  that waited for another one of the same file described the file as it was
  before the wait.
- **Replacing a file while the database does not answer leaves no version
  without content.** When filex cannot tell whether the version was recorded,
  the replaced content stays both in the trash and with the version.
- **A restore runs to its end when the browser that asked for it goes away.**
  It could stop with the file already replaced and filex still describing the
  old one.
- **Restoring a version no longer offers a choice that did nothing**
  (GitHub #202). With *Keep a version before overwriting* on, which is the
  default, a restore keeps the current content whatever the checkbox said. The
  restore dialogs now say so, and show the checkbox only when that setting is
  off or `FILEX_VERSIONS_FAIL_OPEN=1` lets a write through without a version.
  `GET /api/files/versions` carries the answer as `restore_saves_current`.
- **A WebDAV folder listing is whole when a file in it is deleted meanwhile**
  (GitHub #201). Office deletes its lock file just as Windows lists the folder
  again; the listing broke off in the middle, ended in "Internal Server Error"
  after the XML, and the log said 500 with "superfluous response.WriteHeader".
  The file that is gone is now left out. When the storage or the database does
  not answer, or a local disk fails (a read error, a network mount gone stale),
  the listing fails, so a sync client never takes a short list for deleted
  files. One exception, as before: inside the folder asked for, a file or a
  folder that filex's own system account may not read is left out. Such a
  folder asked for itself still answers as an empty one.
- **An entry a local disk names and cannot describe stays in its folder**: a
  dead rclone or sshfs mount, a network file gone stale, a disk error. It was
  silently left out, and the storage scan then took it, and everything filex
  knew below it, for deleted. The explorer now lists it with the warning an
  entry gets when its storage gives no answer, the scan goes on with the rest
  and keeps the shares, versions and figures it has, and a replica's first copy
  counts it as failed. Moving or copying its folder to another storage fails
  with the reason and leaves the source as it was. WebDAV fails the listing, and S3 does for a file, rather
  than send a size nobody gave. An entry that is gone, or that filex may not
  read, is still left out.
- **WebDAV answers 503, not 404, when the database does not answer the question
  about a storage**, to reads and writes, to a copy into another storage and on
  `/dav/` itself. A 404 says that the storage and everything in it is gone.
  Signing in while the database does not answer is still refused with a 401.
- **SFTP, FTPS, NFS and S3 answer a failure, not "no such file", when the
  database does not answer the question about a storage**, and the list of
  storages fails instead of leaving one out. A sync client read either as
  deleted. The answer is `SSH_FX_FAILURE`, a 550 "internal error" with a
  request id, `NFS3ERR_IO` and a 500 `InternalError`, the same for a storage
  you may not see and for one that does not exist. NFS cannot say it for a
  listing, so there the answer is "permission denied".
- **Writing to a storage you may not see answers 404 over WebDAV**, as reading
  it does and as a storage that does not exist; it was a 403, which said that
  the storage is there.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0741---2026-12-24), with each security fix in full.

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.74.1) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.74.1`

## v0.74.0

<span class="filex-release-date">23 December 2026</span>

A minor for installs with several tenants, for phones, and for pages that embed the explorer. On a multi-tenant install a tenant's administrator now has an Apps card: they give an installed app the tenant's own settings, answer its setup questions and switch it off for the tenant, while the platform operator says where an app may run and which settings no tenant changes (GitHub Discussion #136). The server pushes notifications to phone apps, encrypted for the one phone - on Android through UnifiedPush, for an iPhone app through a relay to Apple that can read none of them - and takes uploads the phone's own system goes on with after a dropped connection. An embedded explorer can fill its page and tells the page light or dark; its PDF and 3D viewers fetch nothing from a CDN. An app's setup screen now answers administrators only, and Chinese, Japanese and Korean text files have thumbnails on the full image. If yours has tenants, read this before you upgrade: an app's scheduled work now keeps its data with the tenant whose storage it works on, and what it wrote before is not carried over. An install without tenants is not affected. Nothing to configure; the two migrations only add columns and tables.

## What changed

A minor for three groups. If you run several tenants, a tenant's administrator
can now give an installed app settings of the tenant's own, answer its setup
questions and switch it off, while you decide where an app may run and which
settings nobody changes. If you use filex from a phone, the server now pushes
notifications to phone apps, encrypted for the one phone, and takes uploads the
phone's own system carries on with after a dropped connection. If you embed the
explorer, it can fill its page and tells your page light or dark, and its PDF
and 3D viewers fetch nothing from a CDN.

⚠ **Before you upgrade an installation with several tenants:** work an app does
with nobody asking (a scheduled job) now keeps its data with the tenant whose
storage it works on. What such jobs wrote before stays in the platform's scope
and is not read any more, so an app that kept state there starts afresh for
each tenant (see *Changed*). An installation without tenants is not affected.
There is nothing to configure. Migrations 00153 and 00154 only add: two columns
and three tables.

### Security

- **An app's setup screen answers administrators only**.

### Added

- **An app's settings, switch and setup per tenant** (GitHub Discussion #136).
  On a multi-tenant installation a tenant's administrator has an
  **Apps** card under Admin → My tenant: they give the tenant's own value of
  the settings an app lets a tenant have (its manifest marks them
  `tenant_scoped`), switch an app off for the tenant, and answer the app's
  setup questions for it. A setting without a value of the tenant's own keeps
  the platform's, and an app that marks none works as before. On an app's page
  the platform operator says in which tenants it may run and which settings no
  tenant changes. An app that is off for a tenant is offered to nobody there
  and does no work on its storages, through no door. A tenant that typed an
  address (or any other free text) of its own is given none of the platform's
  passwords for that app, locked ones included. A single-tenant
  installation shows and reads none of this. Migration 00154 adds three tables.
  ([docs/MULTI-TENANCY.md](./MULTI-TENANCY.md#apps-in-a-tenant))

- **Push notifications for filex's phone apps.** The Android app
  registers through the UnifiedPush distributor the person chose, the iPhone
  app (not published yet) through a relay to Apple that carries only encrypted
  payloads
  (`FILEX_APNS_RELAY_URL`, empty switches it off). Both are told exactly what a
  browser with Web Push is told. The app registers with the person's own API
  key: it sees and removes only the devices it registered, a key confined to a
  folder and an app's key stay refused, and a revoked key takes its devices
  with it. `GET /api/files/capabilities` lists the kinds a server takes in
  `push_kinds`. Migration 00153 adds two columns.
  ([docs/NOTIFICATIONS.md](./NOTIFICATIONS.md#web-push))

- **Uploads a phone's own system can carry on with.**
  `/api/files/upload/resumable` speaks Resumable Uploads for HTTP, the draft
  protocol of Apple's `URLSession` and PhotoKit background uploads: the whole
  file in one request, which goes on from the byte it stopped at after a
  dropped connection, also while the app is not running. It stands in front of
  the staged upload, so quota, permissions, `expect=none` and the declared
  hash work as they do there. `GET /api/files/capabilities` names it in
  `resumable_upload`. A request that sends for hours is checked again while it
  does and before the file is stored: a key taken back meanwhile stores nothing.
  ([docs/UPLOADS.md](./UPLOADS.md#resumable-uploads-an-operating-system-speaks))
- **An embedded explorer can fill its page**: `fill` (config,
  attribute and React prop) draws it with no border, no rounded corners and no
  minimum height. ([docs/INTEGRATION.md](./INTEGRATION.md#size-and-frame))
- **`theme-change` tells the host light or dark** as the explorer
  shows it: at the start, and whenever the person, the host's `theme` or the
  device changes it. A host no longer has to work the same answer out itself.

### Changed

- **On a multi-tenant installation an app's unattended work keeps its data
  with the tenant it works for.** A job no person asked for (a scheduled one)
  read and wrote the app's `tenant` data in the platform's own scope, whichever
  tenant's storage it ran on, so the jobs of two tenants shared records. It now
  uses the data of the storage's tenant, the same tenant whose settings it
  reads; on a storage of no tenant or of several it stays the platform's.
  ⚠ What such jobs wrote before this version stays in the platform's scope and
  is **not** read as a fallback, because it cannot be told apart by tenant: an
  app that kept state there starts a tenant's afresh. Single-tenant
  installations are not affected.

### Fixed

- **A framed explorer fits a phone on its side.** Its minimum
  height of 420 px ran past the end of a lower window; it is now the window's
  height there.
- **The first-use tour waits for the account's language** instead
  of opening in the browser's and changing while it is being read.
- **A signing app shows its PDF without the internet.** Where filex draws a
  PDF itself (an app placing its fields on one, `PdfViewer` in a host of your
  own) pdf.js fetched its worker from cdn.jsdelivr.net unless the host named
  one (`pdfWorkerUrl`): with only the filex server in reach there was no
  document, and the CDN saw who opened one. The worker now comes with the
  packages (`pdfWorker-<version>.js`) and is taken from beside their other
  files; `pdfWorkerUrl` works as before. A copy of `dist` has to include it.
- **A compressed 3D model opens without the internet.** The 3D
  viewer took its Draco and Basis Universal decoders from www.gstatic.com and
  its Lottie loader from cdn.jsdelivr.net. They now come with the packages, as
  pdf.js's worker does (about 1.3 MB, fetched only for a model that needs
  one), and nothing falls back to a CDN. `viewer-licenses.txt` beside them
  holds their licences.
- **Chinese, Japanese and Korean text has a thumbnail on the full image.**
  Text files and archive names in these scripts kept their type icon
  since 0.73.2, because filex's built-in font does not have them. The server
  now takes such letters from Noto Sans CJK where it is installed, as it is in
  the full container image; files already skipped are drawn when their folder
  is next listed. `:slim` and a server without the font keep the icon.
- **Printing from an app works in filex's phone apps.** The print
  page let only filex, the desktop app and the listed sites frame it. No other
  page of filex can be framed from there.
- **A full staging disk is told apart from a broken connection.** A chunk the
  server could not write was answered as one that did not arrive whole, so the
  client sent it again, to the same full disk. It is now `507 NO_DISK_SPACE`.
- **An account that is switched off gets no more pushes.** Its devices stayed
  registered and were still told what its bell received.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0740---2026-12-23), with each security fix in full.

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.74.0) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.74.0`

## v0.73.3

<span class="filex-release-date">23 December 2026</span>

A security patch for installs that run several tenants. The archive routes - listing, extracting and adding to an archive - now check that the storage a request names belongs to the caller's tenant, and answer 404 when it does not, as every other route does. The check sits in the one place where all archive routes look their storage up. A queued archive job also leaves out a source whose storage has moved to another tenant since, and creating an API key limited to a folder no longer tells another tenant's storage name from one that does not exist. An install without tenants, which is the default, is not affected. If yours has tenants, please upgrade: updating the server is the whole fix, with nothing to configure and no migration.

## What changed

A security patch for installs that run several tenants (`FILEX_MULTI_TENANT`).
If yours does, please upgrade: updating the server is the whole fix, with no
migration and nothing to configure. An install without tenants, which is the
default, is not affected.

### Security

- **The archive routes check which tenant a storage belongs to**.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0733---2026-12-23), with each security fix in full.

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.73.3) · `ghcr.io/brf-tech/filex:slim-v0.73.3`

## v0.73.2

<span class="filex-release-date">21 December 2026</span>

A patch for three reports (GitHub #197, #198 and #199). A document Excel, Word or PowerPoint saves through filex mount, WebDAV, rclone, SFTP, FTPS or NFS keeps its version history: these programs save by replacing the file, and each save left the document a new file with no history, its shares, comments and star behind on the old copy in the trash. filex now takes those steps as one save when one person takes them within two minutes, and what the document held becomes its newest version. A Trash holding one file deleted many times sorts, resizes and selects right, and a tick picks that one entry. On the Home page, Recent and Starred draw a text file's first lines in the browser, in any script (a contribution, PR #200); the server's picture of a text file or an archive no longer loses its first line in the grid, and one in a script its font lacks, such as Korean, Chinese or Japanese, keeps its type icon instead of a page of boxes. Nothing to configure, and there is no migration.

## What changed

### Fixed

- **A document Excel, Word or PowerPoint saves through a mount keeps its
  version history** (GitHub #197; task #541). These programs save by
  replacement: they write the new copy under a temporary name, rename the
  document aside, rename the copy onto its name and delete the old copy. Over
  `filex mount` and rclone each save gave the document a new row, so it had no
  versions, its shares, comments, tags and star stayed on the old row, and its
  previous content went to the trash under the temporary name. filex now takes
  those steps for one save on every surface that renames (the explorer's API
  that `filex mount` uses, WebDAV, SFTP, FTPS, NFS): the document keeps its
  row, what it held becomes its newest version, and nothing of it stays in the
  trash. The same holds for rclone's file cache, which uploads the new copy
  after the delete, for a WebDAV `MOVE` of a new copy over the document with
  `Overwrite: T`, and for a rename of a new copy over the document over SFTP,
  FTPS or NFS, which now takes the document's snapshot first instead of
  destroying what it held. Steps are joined only when one person took them
  within two minutes, on one storage, for files, the copy that takes the name
  is new, and versions are kept on overwrite; the S3 gateway, which has no
  rename, is not included.
  ([docs/TRASH-VERSIONING.md](./TRASH-VERSIONING.md#programs-that-save-by-replacing-the-file))
- **An SFTP, FTPS or NFS rename of a file over another no longer leaves the
  replaced file's versions on the storage.** The replaced file's row was
  dropped and its version rows with it, while their bytes stayed under
  `.versions/` where nothing could reach them; they now go with the row, as
  they do for every other row dropped for good (issue #104).
- **The Trash with one file deleted many times sorts, resizes and selects
  right** (GitHub #198; task #542). An Office temporary file saved and
  deleted twenty times is twenty Trash entries on one path, and the explorer
  knew a row by its path. In such a Trash the table kept stale rows after a
  sort, so from then on the rows no longer followed the header, and a resized
  or moved column changed the header only; a tick on one of those entries
  picked all of them, and Restore or Delete permanently acted on all of them.
  A Trash row is now known by its entry, every table and card view keeps rows
  that share a key apart, and a tick picks the one entry it is on. The list,
  grid and gallery views and every table built on the explorer's table get
  the same fix.
- **Home's Recent and Starred draw a text file's first lines in the browser,
  in any script** (by @senarais in
  [PR #200](https://github.com/BRF-Tech/filex/pull/200); GitHub #199; task #543).
  Home's grids showed the server's picture of a text file, drawn in a font that
  has Latin, Greek and Cyrillic only, where a folder's grid draws the file's
  first lines in the browser. They now draw them the same way, for a text file
  under 4 MB.
  ([docs/thumbnails.md](./thumbnails.md#generators--required-tools))
- **A text file's or an archive's thumbnail no longer loses its first line in
  the grid** (GitHub #199; task #543). The server draws them on a 320×240
  sheet, and the grid's 184×108 card cut it from the middle, taking a text
  file's whole first line and an archive's kind and count off the top. They
  are now cropped from the top, like a PDF's page.
  ([docs/thumbnails.md](./thumbnails.md#generators--required-tools))
- **A text file in Korean, Chinese, Japanese or another script the thumbnail
  font does not have keeps its type icon instead of a page of boxes**
  (GitHub #199; task #543). The server draws a text file's first lines and an
  archive's names in the embedded Go Mono, which has Latin, Greek and Cyrillic
  only, and every other letter came out as an empty box: on a folder's prints,
  on an archive's card, for a text file over the browser preview's 4 MB and on
  the Home page. Such a file is now `skipped` as `no_glyphs`, with no marker
  on it (nothing is wrong with the file), and **Admin → Tools → Thumbnail
  repair** says why. A symbol the font lacks, such as an emoji, is drawn as
  before, so one symbol does not cost a file its thumbnail. A byte order mark
  at the start of a file no longer draws a box, and a name written with a
  Mac's combining accents is drawn composed. A thumbnail drawn with boxes by
  an earlier version stays until its file changes or an administrator
  rebuilds thumbnails.
  ([docs/thumbnails.md](./thumbnails.md#generators--required-tools))

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0732---2026-12-21)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.73.2) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.73.2`

## v0.73.1

<span class="filex-release-date">21 December 2026</span>

A patch for a report about file requests behind Cloudflare (GitHub #196). The file request page sent each drop as one request carrying all of its bytes, so behind a proxy that caps a request body - Cloudflare refuses one over 100 MB - a large file never arrived, while a signed-in upload through the same proxy went through. A drop larger than one part (8 MiB by default) now goes up in parts, as a signed-in upload does: every rule of the link - its PIN, the bot check, the size, type and number of files, the owner's quota - is checked before the first part, a part whose connection drops is sent again, and the drop still lands as one submission with one notification to the link's owner. The page without JavaScript and older clients send a drop whole, as before. Nothing to configure, and there is no migration.

## What changed

### Fixed

- **A file request takes a file larger than the proxy in front lets through**
  (GitHub #196; task #538). The file request page sent every drop as one
  request carrying every byte of it, so behind a proxy that caps a request
  body, such as Cloudflare at 100 MB, a larger drop was refused with `413`
  before filex saw it, while a signed-in upload through the same proxy went
  through. A drop larger than one part (`FILEX_UPLOAD_CHUNK_SIZE`, 8 MiB by
  default) now goes up in parts, through the same staging and part rules as a
  signed-in upload, bound to the link: a part whose connection drops is sent
  again, and no request is larger than a part. Every rule of the link is
  checked before the first part (its PIN, the bot check, the size, type and
  number of files, the owner's quota, end-to-end encryption, the address's rate
  limit), and the drop lands as one whole drop does: one submission folder,
  one notification to the owner. Open drops are bounded per address and per
  link, and one left idle for an hour is removed with its parts. The page
  without JavaScript and older clients keep sending a drop whole, unchanged.
  ([docs/UPLOADS.md](./UPLOADS.md#a-file-request-drop-in-parts))

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0731---2026-12-21)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.73.1) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.73.1`

## v0.73.0

<span class="filex-release-date">21 December 2026</span>

A minor for three reports, two of them about files that came back wrong on a mounted drive. With filex mount, a file that had been opened once kept its old content after somebody changed it on another computer, and an edit made over that old content replaced theirs: now every open asks the server which version it holds, an open file is one version until it is closed, and a save that meets a newer version keeps both, yours beside theirs under a name that says conflict. Writes the mount used to lose - after a program's first close, after a rename, when the server could not be reached - are saved, or kept on your computer with a message. On a drive mapped over WebDAV in Windows, saving a new file works: the lock Windows takes to test the name no longer outlives the file it was on, and a program that replaces a file through a temporary one can. On a multi-tenant install the platform operator can list the email domains a tenant accepts, so a tenant's administrator does not open an account at the wrong address by accident; the operator is warned, not stopped, and people who arrive through SSO or a directory are not affected. Groups now says whose each group is and narrows to one tenant, as Users has since 0.71. The upgrade runs one migration, which adds an empty column: nothing changes for a tenant until somebody fills the list in.

## What changed

### Added

- **The email domains a tenant accepts** (GitHub #193; task #530). On a
  multi-tenant install the platform operator can list them on the tenant's
  page (**Allowed email domains**), such as `acme.com` and `acme.co.uk`, so a
  tenant's administrator does not open an account at the wrong address by
  accident: they add and invite people, on the panel, with an API key or
  through MCP, at those domains only, and everybody in the tenant changes their
  own address to those only. The refusal names the accepted domains. The
  operator is not bound and is warned instead, in **Add user** and before
  moving an account. People who arrive through SSO, LDAP, directory sync, PAM
  or a header proxy are not affected, and neither are the accounts already
  there. Spelling does not matter (`@Acme.COM` is `acme.com`, `bücher.example`
  is its `xn--` form); a subdomain is another domain and needs its own entry.
  The tenant's administrators read the list on **My tenant** and cannot change
  it; every change is audited with the list before and after. API and MCP:
  `allowed_email_domains` on the tenant. Migration 00152 adds the column,
  empty: nothing changes for anybody until an operator fills it in.
  ([docs/TENANT-ADMIN.md](./TENANT-ADMIN.md#allowed-email-domains))
- **Groups says whose each group is** (GitHub #193; task #530). The platform
  operator's Groups page has the Tenant column and filter Users has had since
  0.71, kept in the address (`/admin/groups?tenant=<id>`), and a tenant's page
  leads there with **Show its groups**. A group of no tenant reads **Whole
  installation** and is a choice of its own in the filter. **New group** asks
  the operator whose the group is; it could only make one for the whole
  installation before. A tenant's administrator and a single-tenant install
  see the page they had.

### Changed

- **A read says when its bytes are still on their way to the storage** (task
  #528). While an upload is being moved to its storage, `GET /api/files/manager?action=download` and `preview` carry `X-Filex-Transfer`
  with a mark of that upload beside `X-Filex-Version`. The file gets the
  storage's date when it arrives; with the mark, a client that keeps parts of a
  file can tell that from a change.

### Fixed

- **New files can be saved onto a mapped Windows drive** (GitHub #194; task
  #529). Windows' save window makes the file, locks it and deletes it again to
  see whether the name can be written, and then the program saves. The deleted
  file's WebDAV lock stayed on the name, so that save was refused with `423`
  for up to an hour. A `DELETE` now ends the locks on what it deleted and on
  everything below it, and a `MOVE` those on what it moved, as RFC 4918 asks
  for. A lock on a folder above or beside it stays, a delete that stopped
  half-way ends only the locks of what is gone, and a file locked by somebody
  else is still not deleted. `filex vault mount` had the same fault and has
  the same fix.
- **A program that replaces a file on a mapped Windows drive can** (task
  #529). Windows' `ReplaceFile` locks the new file and renames it with that
  lock's token. The server asked for a token for the destination too, at a
  name nobody had locked, and answered `412`. Renaming a locked file to a name
  locked by somebody else is refused as before.
- **An upload cut off by a restart no longer locks its path for good** (task
  #529). A request that presents no WebDAV lock holds its path while it runs;
  that hold was written to `dav-locks.json` with the clients' locks, without
  an end and with a token nobody had. It is no longer written down, and one
  left behind by an older version is dropped at the next start.
- **`filex mount` no longer serves a file's old content** (GitHub #195; task
  #528). On a mounted drive, a file that had been read once kept coming back
  with its old bytes after somebody had changed it on another computer, for as
  long as the mount ran: the blocks of a file were kept by its name, whatever
  had happened to the file. The folder's listing did show the new size and
  date, and an edit made over the old bytes was uploaded over the other
  person's change. Now every open asks the server which version it holds, the
  blocks belong to the version they were read from, and an open file is one
  version until it is closed: a part of it that is no longer on the server is
  an error, never bytes of another version. An open costs one small request
  more than before; reading on in a file, listing folders and the size of the
  read cache are as they were.
- **A save through `filex mount` never overwrites a version you had not opened**
  (GitHub #195; task #528). If the file has changed on the server since it was
  opened, both are kept: the server's file under its name, yours beside it as
  `plan (conflict 2026-12-20 15.04).txt`. On Linux the program's close reports
  an error, and the window `filex mount` runs in names the second file.
- **`filex mount` loses no writes** (task #528). Found on the way: what a
  program wrote after a first copy of the open file had been closed
  (`exec 5>log`, `{ one; two; } > file`) never reached the server; a file
  renamed while it was open was saved under its old name, and one deleted while
  it was open came back; a download that broke off half-way was taken for the
  end of the file; a signal to the program (a resized window) could fail an open
  with an input/output error on Linux. A file that cannot be uploaded when its
  last program closes it is kept in `~/.filex/unsaved` and the mount says so;
  before, it was gone.
- **A folder invitation that makes an account checks the address like Add
  user** (task #530). `POST /api/files/permissions/invite` with `create_user`
  opened an account for an address Add user refuses as malformed, and answered
  a raw database error for one another tenant's account holds. It now refuses
  both with the same codes and sentences (`email_invalid`, `email_taken`).
- **A refused save on a tenant's page shows where** (task #530). Save is at the
  foot of a long form and the reason stands under the field, so a taken slug
  or address looked as if nothing had happened. The page now goes back to the
  field and puts the cursor in it.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0730---2026-12-20)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.73.0) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.73.0`

## v0.72.0

<span class="filex-release-date">20 December 2026</span>

A minor for two reports from one person running a multi-tenant install. The text editor no longer saves an empty file: closing it, or moving to the next file, right after the last keystroke used to fire the autosave once the editor was gone, and the file was saved empty. A save now carries the text it was asked with, saves of one file go one at a time, the editor reads the file past the browser cache, and a save over a file somebody changed since it was opened is refused and said on the editor's bar instead of overwriting it. And there is a new page, Admin → Maintenance & records → File activity: one row for every file created, changed, renamed, moved, copied, put in the trash or deleted, every folder made, every download, every access given or taken away and every version restored - on every way in, from the explorer and the API to WebDAV, S3, SFTP, FTPS and NFS - with who, the key or link it came through, the address, the storage, the path and the size, filtered and exported as CSV. A tenant's administrator reads their tenant's rows, and nobody can change or delete one. The Audit log now carries the tenant of every row, so a tenant's administrator gets full pages of it, and it records the explorer's Permissions panel and names the file a version restore rolled back. The upgrade runs three migrations, one of them filling in the tenant of the audit rows already there.

## What changed

### Added

- **File activity** (GitHub #191; task #519). A log of what happened to
  files, beside the Audit log: a file created, changed, deleted or put in the
  trash, renamed, moved or copied, a folder made, a download, access to a
  file or folder given or taken away and a version restored are each one row,
  on every way in - the explorer and the apps, the REST API, MCP, WebDAV, S3,
  SFTP, FTPS, NFS, public links, the office editor and app plugins. A row
  says when, who (the account and the API key, S3 key, SSH key or link it
  came through), from which address, through which protocol, which storage
  and path (and where to, for a move), the size before and after, the
  version and whether it succeeded. A download is one row however many
  pieces the client read it in: a file read from its first byte; a resumed
  transfer or a seek into a video is not a second one, and a transfer that
  stopped short is recorded as failed. **Admin → Maintenance & records →
  File activity** reads it in the explorer's table with filters for the
  period, account, storage, path, action, protocol and result, and exports
  the filter as CSV, written by the server as it reads. It is read under the
  Audit log's permission (`admin.audit`); a tenant's administrator reads
  their tenant's rows and the platform operator every row, narrowed to a
  tenant if they like. Nothing changes or deletes a row. Rows are written in
  batches off the request path: a server that falls behind drops rows rather
  than slow a transfer down, counts them, and the page says how many
  (`filex_file_activity_dropped_total` on `/metrics`). The MCP tool
  `admin_file_activity_list` reads it too. Migration 00151.

### Fixed

- **A version restore's audit row names the file** (GitHub #191; task #519).
  `version.restore` was written with an empty target and null metadata: the
  file and the version are in the request body, which the audit log does not
  read, so the log could not say which file had been rolled back. The row is
  now filed under the file (its id and path, as the Audit page shows it) and
  carries the version and the storage. The AI surface's
  `ai.file.version_restore` and `ai.file.version_snapshot` rows come from the
  same handler and name the file too. Rows written before stay as they were.
- **A tenant administrator's Audit log comes in full pages** (GitHub #191;
  task #519). The Audit page and the dashboard's *Recent activity* read a
  page of the whole log and then kept the tenant's rows, so on a multi-tenant
  install a page could come back short or empty and the total counted the
  page, not the log. Every audit row now carries the tenant it was written
  for (the acting account's tenant at that moment; none for a row nobody
  signed in wrote, which only the platform operator reads), and the tenant is
  a condition of the query. The upgrade fills it in for the rows already
  there, from each account's tenant.
  **Pre-upgrade audit rows of users moved between tenants are visible to the
  platform operator only.**
- **The explorer's Permissions panel is in the Audit log** (GitHub #191; task
  #519). A person or a group given access to a file or folder, a level
  changed and access taken away wrote no audit row from the explorer; only
  the same change through an API key or MCP did (`ai.file.grant_set`), and
  that row did not name the item. Both now write `file.grant_set` /
  `file.grant_revoke` (`ai.file.*` through a key) with the file or folder,
  the storage, who and which level. An invitation from the panel that ends in
  a public link is recorded as the link it made (`share.create`).
- **The Audit page's "What" filter works on MySQL** (GitHub #191; task #519).
  On a MySQL database every choice in it answered an error instead of the
  rows.
- **The text editor no longer saves an empty file.** Closing the editor, or
  moving to the next file, within a second and a half of the last keystroke
  set off the autosave after the editor was gone, and it saved an empty text
  (answered `200`, the file 0 bytes; the version kept the text before it).
  Now a save carries the text taken when it was asked for, and leaving the
  editor saves what it held to its own file. Ctrl+S and the Save button cancel
  the autosave counting down, and saves go one at a time with the newest text,
  so a burst of Ctrl+S is one save. The editor reads the file past the
  browser cache, so a file opened again right after it was saved shows the
  saved text, not the older one. The server refuses a save without `content`
  (`400 MISSING_CONTENT`; `""` still empties a file on purpose), saves of one
  file run one at a time, and a save over a file that changed since the
  editor read it is refused (`412`) and said on the editor's bar; Save again
  replaces it ([BACKEND.md](./BACKEND.md#post-apifilessave-text-))
  (reported by @monster1991 in
  [GitHub #190](https://github.com/BRF-Tech/filex/issues/190); task #518).

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0720---2026-12-20)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.72.0) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.72.0`

## v0.71.0

<span class="filex-release-date">19 December 2026</span>

A minor of two things people asked for. In the desktop app a single file can be synced where it belongs on this computer: right-click a file and choose Sync this file…, or pick a file in Settings, then the folder it goes in, and the file stays there under its own name, in step with the server - a settings file where its program reads it, the same on every computer. It is the single-file pair `filex sync add --file` already made from a terminal, and in the Snap package the app says why it cannot reach the hidden files at the top of the home folder instead of pairing them. On a multi-tenant install the platform operator now runs a tenant's people on the panel: Users names each account's tenant, Add user asks which tenant, a tenant's page shows its administrators with Add administrator, so a new tenant gets its first administrator without the API, and an account moves to another tenant after a dialog that says what the move does. A tenant's administrator sees none of it, and there is no migration.

## What changed

### Added

- **Sync a single file where it belongs on this computer** (requested by
  @LandStander27 in [GitHub #188](https://github.com/BRF-Tech/filex/issues/188);
  task #510). In the desktop app, **right-click a file → Sync this file…**, or
  click a file in *App settings → Sync a folder…* (the picker lists files now)
  and press **Sync this file**: the app asks for a folder and keeps the file in
  it under its own name, so a settings file can stay where its program reads
  it, the same on every computer. It is the single-file pair `filex sync add --file` has made from a terminal: only the file's folder is watched, one
  level deep, and a file of that name already there is kept if it matches and
  kept beside the server's copy if it does not. In the Snap package, hidden
  files and folders at the top of the home folder (`~/.bashrc`, `~/.config/…`)
  are out of a snap's reach: the app says so instead of pairing them, for
  folders too ([DESKTOP.md](./DESKTOP.md#a-single-file)).
- Embedding: `desktopSync.syncToFiles` tells the explorer that the host's
  `syncTo` takes a file too (`syncTo(remote, 'file')`); only then do file menus
  offer *Sync this file…*.
- **The platform operator adds and moves a tenant's people on the panel**
  (GitHub #189; task #511). On a multi-tenant install **Users** has a
  **Tenant** column and a tenant filter kept in the address
  (`/admin/users?tenant=<id>`), and **Add user** asks which tenant the account
  belongs to, starting at the platform's own; it offers only the groups and
  custom roles an account of that tenant can be given. A tenant's page shows
  its **People** - its administrators, or that it has none yet - with **Show
  its people** and **Add administrator**, which opens the same Add user form
  with the Administrator role and the tenant chosen, so a new tenant gets its
  first administrator without the API. An account's page moves it to another
  tenant after a dialog that says what the move does to it: the new tenant's
  storages only, out of other tenants' groups and their roles, a custom role
  of another tenant switched off, its SSO bind removed, its sessions left
  open, and a tenant left without administrator. A tenant's administrator sees
  none of this, and runs their own tenant's people, groups, roles and folder
  access as before ([TENANT-ADMIN.md](./TENANT-ADMIN.md#a-tenants-people)).

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0710---2026-12-19)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.71.0) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.71.0`

## v0.70.1

<span class="filex-release-date">17 December 2026</span>

A patch for files served over S3, with thanks to Max Garmash (PR #187). The type a client declares now reaches a storage that keeps its files in S3 - an upload, a multipart upload, a copy or a transfer used to drop it - and a storage on a disk answers with the type filex recorded instead of guessing from the bytes. A public storage can let its pages, scripts and SCORM lessons run on the dedicated S3 address: one switch on its storage page, off by default and the install's operator's alone, with its same-site risk spelled out beside it, and an answer that runs is never cached, so turning it off takes effect at the next load. The Umbrel package is gone: Umbrel's App Store closed the pull request that proposed filex. There is no migration.

## What changed

### Added

- **A public storage's pages can run on the S3 address, if its operator says
  so** (by @mgarmash in [PR #187](https://github.com/BRF-Tech/filex/pull/187);
  task #506). **Run its pages and scripts on the S3 address**, under the
  public switch on a public storage's page (`public_active_content` in its
  `config`), answers its HTML, scripts and SCORM lessons on the dedicated
  `FILEX_S3_DOMAIN` host with their type and `nosniff` but without filex's
  inert `Content-Security-Policy`, so another site can embed them. ⚠ It is off
  by default, and a storage saved before stays inert: it is the one opt-in
  exception to the inert policy of 0.68.0 (GHSA-rm9h-v4h6-g46q), and it
  carries the warning every setting that takes a protection away does - on an
  S3 address on the same site as filex, a page anybody uploads there can set
  cookies filex receives and send same-site requests that carry filex's
  session cookie, so give the S3 gateway a domain of its own. While it is on,
  those answers carry `Cache-Control: no-store` and are never confirmed with a
  `304`, so turning it off takes effect at the next load, also in a browser
  that opened the page before. `/s3` on filex's
  own host, and every storage that is not public, stay inert; turning the
  storage private drops the switch. Only the install's operator may turn it
  on (the platform's tenant on a multi-tenant install; anyone else
  `403 supertenant_only`), and each change is on the Audit page
  ([PROTOCOLS.md](./PROTOCOLS.md#pages-that-run-on-the-s3-address)).

### Removed

- **The Umbrel package** (`deploy/umbrel/`; task #509). Umbrel's App Store
  takes no new apps for now and closed the pull request that proposed filex
  without a review, so filex was never listed there and no installation is
  affected. On an Umbrel, run filex with
  [Docker Compose](./INSTALLATION.md#full-stack-docker-compose) beside
  it. CasaOS, Runtipi, Unraid, Portainer and TrueNAS are unchanged.

### Fixed

- **A declared `Content-Type` reaches S3-backed storages** (by @mgarmash in
  [PR #187](https://github.com/BRF-Tech/filex/pull/187); task #506). An S3
  `PUT`, multipart upload, streamed copy or cross-storage transfer used to drop
  the type the client declared: the backing S3 object was stored without
  `Content-Type`, so later reads guessed it from the key or returned
  `application/octet-stream`. filex now carries the type through to the
  backing store: S3 `PutObject` and `CreateMultipartUpload` write it, copies,
  replicas and cross-storage transfers keep it, and a WebDAV backing server
  receives it on `PUT`. A storage on a file system (local, SFTP, FTP, SMB),
  which keeps no type of its own, answers with the type filex recorded
  for the file instead of guessing from its first bytes.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0701---2026-12-17)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.70.1) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.70.1`

## v0.70.0

<span class="filex-release-date">17 December 2026</span>

A minor for apps that wrap the explorer, the filex phone app first. An explorer given no storages now asks the server for them, so an embed opens on the drives instead of an empty folder; a host can hand it files to upload (`uploadFiles`), save one file or open the system's share sheet with its own key (`downloadFile`, `shareFile`, with filex's link dialog kept as "Share by link…"), and drive a Back button (`closeTopLayer`, `canGoUp`, `goUp`). An app that pairs is listed on the API keys page under its own name, and Sign out in the desktop app ends its key on the server (`DELETE /api/auth/token`). The desktop app installs with `winget install BRFTech.filex-app`, and a silent sign-in round that finds nobody signed in is no longer logged as a warning. Without the new hooks the web and desktop apps behave as before, and there is no migration.

## What changed

### Added

- **Signing out of an app ends its key on the server** (task #454).
  `DELETE /api/auth/token` ends the key the request is made with, and the
  desktop app's **Sign out** calls it before it forgets the account. Before
  0.70 signing out only forgot the key on the device, and it stayed live and
  listed on the API keys page until somebody deleted it there. A person's key
  may end itself with `read` alone; an app token is refused like on every
  credential surface, and a browser session has no key to end
  (`400 token_required`). The audit log records it as
  `auth.token_revoked_self`, and servers that have it say
  `token_self_revoke: true` in their capabilities.
- **A host can hand the explorer files to upload** (task #455):
  `uploadFiles(files, path?)` on the explorer and on the `<filex-explorer>`
  element, for a share target or a "Send to filex". The files take the
  explorer's own upload, the one a picked or dropped file takes (chunked and
  resumable, progress in the operations center, the server's quota and name
  answers on screen). Given a folder that is not on screen, the explorer opens
  it first, so the person sees where the files go and that folder's rules
  apply: write permission, read-only storage, encryption. It answers `false`
  when nothing was sent, after saying why. Before 0.70 a host had to fake a
  drop onto the explorer.
- **A host can take a file's download, and drive a Back button** (task #491).
  `config.downloadFile` is asked before the explorer opens one file's download
  link (the listing's, the search's or the viewer's Download): a host that
  signs in with a key in a header (the filex phone app) saves the file itself
  and answers `true`, and without the hook nothing changes. A link carries no
  header, so such a host got a `401` or a system browser with no session. For
  a Back button the explorer and the `<filex-explorer>` element have
  `closeTopLayer()` (the dialog, menu or drawer in front, with the Escape a
  keyboard would press), `canGoUp()` and `goUp()` (the Up button's own rule),
  and the element and the React wrapper now forward `navigate`. Before 0.70 a
  host wrapped `window.open` to catch the link and pressed keys at the
  explorer, then read the breadcrumb to see whether it had moved.
- **A host can open its own share sheet for a file** (task #493).
  `config.shareFile` is asked before the explorer opens its share dialog for
  one file (the menu, the selection bar, the Share shortcut, the viewer's
  button): the filex phone app opens Android's share sheet and answers `true`,
  and the explorer's dialog stays on the menu as "Share by link…" and in the
  viewer as a link button. A Share the host takes sends the file, so it is
  offered to anyone who may download it. A folder, several rows and a file in
  an encrypted folder or a vault keep the dialog; without the hook the menu
  and its words do not change. Before 0.70 Share on a phone opened the link
  dialog where a person expected the share sheet.

### Changed

- **The desktop app installs with winget** (task #68). Its package,
  `BRFTech.filex-app`, passed the winget moderators' first review on
  2026-12-13, so `winget install BRFTech.filex-app` installs the same per-user
  installer as the download (x64 or arm64, as the machine is), which then
  updates itself; every release submits its version, as the CLI's
  `BRFTech.filex` does. The README and its translations, the desktop guide and
  filex.sh give it as a working command instead of "in review".
- **The explorer finds the storages itself when it is given none** (task
  #453). An embed that passes no `storages`, no `defaultAdapter` and no
  `rootPath` gets the storages this person may see from the server before
  the first folder, and again on Refresh, with their read-only flags, the
  administrator's order and the person's level at each root. Before 0.70 such
  an explorer opened a storage called `brf`, which most servers answer with
  "not found": an empty folder that looked like a dead connection, so every
  host had to ask the server itself. `multiStorageRoot` left out now means
  the drives root whenever nothing names a storage; with one storage the
  explorer opens it. The desktop app leaves that choice to the explorer, so
  it opens like the web app. A host that passes a list keeps its own.
- **A paired app is listed under its own name** (task #454). The desktop app
  puts its name on the sign-in address (`client`), and the key appears on the
  API keys page as *filex desktop - Windows (OFFICE-PC)* instead of
  *filex desktop - Win32* for every computer alike; the phone app will say
  which phone it is. filex keeps at most 80 characters of it, without control
  characters. An app that sends no name is listed as before.

### Fixed

- **A silent SSO round that finds nobody signed in is no longer logged as a
  warning** (task #502). With `silent=1` (`prompt=none`) the identity provider
  answers `login_required` whenever the person has no session there, and filex
  logged that at WARN as `oidc callback failed`, so an error tracker fed from
  the log (Sentry, GlitchTip) opened an issue for an ordinary visit and real
  sign-in failures were lost among them. That answer and its kin
  (`interaction_required`, `consent_required`, `account_selection_required`)
  are now logged at DEBUG as `oidc callback needs interaction`; the sign-in
  page and a `return_to` chain get the same answer as before, and every other
  refusal is still a WARN.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0700---2026-12-17)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.70.0) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.70.0`

## v0.69.2

<span class="filex-release-date">16 December 2026</span>

A patch for the viewer and for phones. Under a sign-in that sends its key in a header - the filex phone app, or an explorer embedded behind a token - the viewer now fetches pictures, PDFs, sound and films up to 200 MB itself and shows them, where it showed a broken picture before; a host whose own requests are signed anyway says so with `mediaRequestsSigned` and keeps the plain address. On a touch screen every grid and gallery card shows its checkbox, every checkbox is square even under a host page's own button rule, and the grid and Home's drives fill a phone's width, two to a row. Nothing else changes, and there is no migration.

## What changed

### Fixed

- **The viewer shows pictures, PDFs and sound under a key-in-a-header
  sign-in** (task #494). Its `<img>`, `<audio>`, video player and PDF
  `<object>` loaded the preview address, and an element's request carries no
  header: with `auth.kind: 'bearer'` or `'basic'` (the filex phone app, an
  embed behind a token proxy) a photo opened to a broken picture and its
  name, while text files, which the viewer fetches, opened. Under such a
  sign-in the viewer now fetches a picture, a PDF and a sound or film up to
  200 MB itself and shows it from memory; a bigger film is left to the
  player's "could not load", with the Download and the apps that open it. A
  host whose element requests are signed anyway says so with
  `config.mediaRequestsSigned`: the desktop app adds the key itself and the
  web app holds a session cookie beside its bearer, so their films still
  stream. With a cookie-only session nothing changes.
- **On a phone every grid and gallery card shows its checkbox, and every
  checkbox is square** (task #494). The card's box appeared only after a long
  press had selected something, so on a screen that cannot hover it was a
  box nobody saw, and a tap aimed at a photo's corner opened the photo
  instead of ticking it. It now stays on screen, as a list row's does; with a
  mouse it still shows on hover and once something is selected. A host
  page's own `button { min-height }` rule (the filex phone app's 44px touch
  target) also reached the box and drew it as a tall bar in every list row;
  the box now states its size, 20px square in the list, the grid and the
  gallery, and a finger's target is the area around it.
- **The grid and Home's drives fill a phone's width** (task #494). Their
  fixed 186px cards left room for one card on a screen under ~410px, and the
  other half of the screen stayed empty. In a narrow explorer (under 560px)
  the cards now share the width: two to a row on a phone.
- **On a phone the navigation toggle is flat, like the "⋯" beside it** (task
  #494). The narrow header draws its icon buttons without a frame, but the
  toggle sits in the header's corner, where that rule did not reach it, and it
  was the one framed box in the row.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0692---2026-12-16)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.69.2) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.69.2`

## v0.69.1

<span class="filex-release-date">16 December 2026</span>

A patch for very large folders, by @KarmaRich (pull request #186). Opened straight from its address, a folder of more than 300 files no longer mounts every row of the list for a moment before the list draws only the rows in view, and a long drag of the scrollbar in the list, the grid or the gallery stays where it is dropped instead of running on to the bottom: the browser's scroll anchoring is now off on those views. Nothing else changes, and there is no migration.

## What changed

### Fixed

- **A big folder opened from its address no longer draws every row first,
  and a long scrollbar drag stays where it is dropped** (by @KarmaRich in
  [PR #186](https://github.com/BRF-Tech/filex/pull/186)). In 0.69.0 a folder
  of more than 300 files opened straight from its address mounted every row
  of the list view for a moment before the window took over (all 1,200 rows
  of a 1,200-file folder, measured); it now draws the rows near the top until
  the list has its scroller. While the list, the grid or the gallery draws
  only the rows near the viewport, the browser's scroll anchoring is off on
  it: anchored to the rows and spacers that change under the viewport, a long
  drag of the scrollbar could run on to the bottom of the folder. A view with
  no scroller of its own, on a page that scrolls itself, still draws every row.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0691---2026-12-16)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.69.1) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.69.1`

## v0.69.0

<span class="filex-release-date">16 December 2026</span>

Saved searches follow your account, scanned PDFs become searchable, and a copy or move between storages can be paused, resumed and retried. Save search in Advanced search keeps a query and its filters on your account, and the navigation panel lists it on every device; opening it shows what matches now, as you. With content search on, a PDF whose pages have no text layer is read by OCR in a queue job of its own, where Poppler's pdftoppm and Tesseract are installed (the full image ships pdftoppm). In the operations center a transfer between storages pauses at a file boundary, resumes where it stopped and, after a failure or a cancel, carries on without sending again what already arrived; a move of several sources removes the ones that arrived and names the ones that stayed. Very large folders open at once: the list, the grid and the gallery draw only the rows in view, thanks to @KarmaRich (pull request #184, issue #180). An administrator can make a storage public, so its files can be read over the S3 gateway without a key, behind a confirmation and a warning, thanks to @mgarmash (pull request #185). In Chrome or Edge, a folder or a selection dragged out of the web explorer arrives as one ZIP. In multi-tenant mode a tenant can have a storage quota for all its accounts together. Admin → Diagnostics and filex doctor check the staging disk, migrations, storages and the update feed and leave nothing behind. A file uploaded in chunks (above 8 MiB by default) records a SHA-256 checksum the inspector shows. In the desktop app, Keep on this computer names an account's own folder after its owner (issue #163), and a server on a private address can be used over plain HTTP after a warning, as @PrasadRD asked (issue #173). The Helm chart's bundled S3 gateway reads its settings from a ConfigMap and its credentials from a Secret, and the chart can run ClamAV next to filex, gives the bundled PostgreSQL time to start, and keeps Recreate as the default with RollingUpdate as an opt-in for installs that can take it, thanks to @factoryhub (pull requests #175, #177 and #179, issues #174 and #181). Copies between storages now count against the quota, and finished operations are removed after 30 days. The upgrade runs two database migrations.

## What changed

### Added

- Run ClamAV with the Helm release: `clamav.enabled=true` deploys clamd from the official image and seeds filex's antivirus in daemon mode at its Service. The antivirus values stay first-boot seeds, so a change made on the Protection page survives `helm upgrade`; where a mode or an address is already stored, run `filex settings reseed antivirus.mode antivirus.clamd_addr` in the pod and restart it to apply the chart's (thanks @factoryhub, #181).
- **Saved searches follow your account** (task #224). In **Advanced search**,
  **Save search** keeps the query and its filters on your account under a name
  you give it, and the navigation panel lists it under **Saved searches** on
  every device signed in to that account: the web app, the desktop app and the
  embeds. Opening one runs it again as you, so it shows what matches now and
  only what you may still see; its name is on its tab and in the breadcrumb,
  and a search that was deleted says so instead of showing an empty list. An
  account keeps up to 100. The command palette offers once to import the
  searches a browser saved before 0.69, and names the account they would go
  to. An app's API key and a session confined to one folder have no saved
  searches (`saved_searches: false` in `GET /api/files/capabilities`): there
  the explorer asks the server nothing and keeps the browser's own list
  ([SEARCH.md](./SEARCH.md#saved-searches)).
- **Scanned PDFs are searchable** (task #221). With content search on, a PDF
  whose first 30 pages include pages without a text layer is read by OCR:
  Poppler's `pdftoppm` draws those pages and Tesseract reads them, in a queue
  job of its own (`content_ocr`, one PDF at a time per process), so the other
  files keep being indexed while a scan waits. The setting (**Admin →
  Settings → General → Search settings**, `search.pdf_ocr`,
  `FILEX_SEARCH_PDF_OCR`) is on by default and works where both tools are
  installed: the full image ships `pdftoppm`, and Tesseract is installed where
  filex runs. The tools run under the extraction's memory ceiling, with a
  trimmed environment and one thread. The content size limit still bounds
  every text layer; only a PDF with no text layer at all is recognised up to
  50 MiB. To read scans that were indexed before, rebuild the index with
  content re-extraction ([SEARCH.md](./SEARCH.md#scanned-pdf-indexing)).
- **Pause, resume and retry a copy or move between storages** (tasks #234,
  #236). In the operations center a copy or move between two storages pauses
  at a file boundary (*Pausing…* until the files in flight are written),
  resumes where it stopped, and after a failure, a cancel or a partial run,
  **Retry** carries on without sending again what already arrived: each file's
  step is journaled, a file the job began is written again, and a file it
  verified that neither side changed since is kept without being read again.
  Only a destination changed by someone else stops it as "destination
  changed". A move of several sources decides each one alone: the sources
  that arrived are removed, the ones that failed stay where they were and are
  named. Anybody who sees a job may pause it; resuming and retrying are for the
  person who started it, and the buttons follow what the server says each
  person may do. The same controls are
  `POST /api/files/ops/{id}/pause`, `.../resume` and `.../retry`
  ([BACKEND.md](./BACKEND.md#transfer-controls)).
- **Drag a folder or a selection out of the browser as one ZIP** (task #235).
  In a Chromium browser (Chrome, Edge) the web explorer hands a dragged
  folder, or several rows, to the desktop or another app as one ZIP. The link
  is asked for when the mouse button goes down on the rows (never on a hover,
  a selection or a key), works once within a minute, and the server checks the
  person's access again when it is downloaded. A selection larger than the
  server's limit (`drag_zip.max_paths` in the capabilities) is not offered as
  a ZIP. A single file drags out as itself, as before
  ([DESKTOP.md](./DESKTOP.md#dragging-files-out)).
- **A storage quota per tenant** (task #228). In multi-tenant mode the
  platform administrator sets a ceiling for all of a tenant's accounts
  together: **Tenant storage quota** in the tenant editor,
  `PATCH /api/admin/providers/{id}` (`quota_bytes`) or the MCP tool
  `admin_tenants_update`. It counts the bytes the tenant's accounts own, the
  trash included, plus uploads still being staged; a write must fit both the
  person's quota and the tenant's, and the tenant's refusal is
  `TENANT_QUOTA_EXCEEDED`. The quota panel shows the tenant's total under
  your own, and only in multi-tenant mode; a public drop link that runs into a full
  tenant answers like a full account, so the uploader learns nothing about the
  owner's tenant ([QUOTAS.md](./QUOTAS.md)).
- **Diagnostics: `filex doctor` and Admin → Diagnostics** (task #237).
  `filex doctor` on the server, or **Admin → Maintenance & records →
  Diagnostics** for a platform administrator, checks the staging disk, pending
  migrations, settings that override the configuration, app errors, the
  enabled storages and the update feed; the page lists what it found worst
  first.
  Each writable storage gets a tiny object in its trash folder that is read
  back and removed, so a run leaves nothing behind; the checks have two
  minutes, and a storage they did not reach is reported as skipped. It never
  migrates or updates. The page runs it with `POST /api/admin/doctor` (one run
  at a time) and the Audit log records it as *Diagnostics: run*; `--json` and
  `--fail-on` make the command usable from a script or a health check
  ([CLI.md](./CLI.md#filex-doctor---check-a-local-installation)).
- **The desktop app connects to a server on a private address over plain
  HTTP, once you say yes** (requested by @PrasadRD in
  [GitHub #173](https://github.com/BRF-Tech/filex/issues/173)). Typing
  `http://` with a private IPv4 address (`10.0.0.0/8`, `172.16.0.0/12`,
  `192.168.0.0/16`, or the shared `100.64.0.0/10` Tailscale uses) asks first,
  in a dialog over the window, and connects only after you accept that plain
  HTTP encrypts neither your files nor your sign-in. A name, or any other
  address, still has to be `https://`; `localhost` is accepted as before
  ([DESKTOP.md](./DESKTOP.md#signing-in)).
- **A SHA-256 checksum for files uploaded in chunks** (task #283). A file
  that comes in through the staged upload (anything above the chunk size,
  8 MiB by default, from the explorer, the CLI and sync, a drop link or an
  uploader) records its SHA-256 as its chunks arrive, so committing a large
  upload does not read it again; the inspector shows it and copies the full
  value. A version kept on an overwrite carries
  one when its source did not change during the copy. Files stored before are
  not hashed again ([UPLOADS.md](./UPLOADS.md#commit)).
- **A storage can be public: anybody reads its files over S3 without an
  access key** (by @mgarmash in
  [PR #185](https://github.com/BRF-Tech/filex/pull/185); task #487). Turn on
  **Public (read-only over S3)** on the storage page (`public_access: "read"`)
  and unsigned clients may `GET`/`HEAD` its objects by path-style or
  virtual-hosted address, with `Range` and the usual headers; the storage's
  access rules (RBAC) no longer protect reading there. Listing, `HeadBucket`,
  sub-resources, multipart and every write or delete stay refused to them,
  signed keys keep their own permissions, and a request with a bad signature
  never falls back to anonymous access. Only the top administrator may change
  it: an install's administrators, and on a multi-tenant install a tenant's
  administrator only on the tenant's own storage (linked to no other tenant).
  Turning it on asks first, the storage page keeps a large warning while it
  is on, the storage list marks it **Public**, and every change is on the
  Audit page with the value before and after. Off by default; see
  [PROTOCOLS.md](./PROTOCOLS.md#public-read-only-bucket).

### Changed

- The Helm chart's filex Deployment takes `updateStrategy`. `Recreate` stays the default; `RollingUpdate` keeps the old pod serving until the new one is ready, and the chart accepts it only with PostgreSQL or MySQL and a `/data` two pods can use, refusing other combinations when it renders. filex also gets a five-minute startup probe before the liveness probe counts (thanks @factoryhub, #178, PR #179).
- The Helm chart's bundled PostgreSQL gets 15 minutes to start and recover by default, set with `postgresql.startupFailureThreshold` and `postgresql.startupProbeTimeoutSeconds` (thanks @factoryhub, #176, PR #177).
- **The operations center shows only what needs you** (task #236). Its badge
  is lit while a job runs or an error waits to be dismissed, and goes out
  when there is neither; jobs that ended in the last five minutes come back
  after a reload. Desktop sync and a drag out of the app report there too, a
  failed attempt and a failed **Retry** each get a row of their own, and the
  command palette's **Operations** opens the center at any time.
- **A copy between storages counts against the quota** (task #234). A copy
  whose size the catalogue knows is refused when it is queued (`413`,
  `QUOTA_EXCEEDED` or `TENANT_QUOTA_EXCEEDED`) before a byte travels;
  otherwise each file is asked as it is written. Moving your own files adds
  nothing and is not refused, and the per-file upload limit does not apply to
  bytes the server already stores ([QUOTAS.md](./QUOTAS.md#where-it-is-enforced)).
- **Jobs wait for each other across lanes** (task #234). A copy or move does
  not start while a job on overlapping paths of the same storage, one of them
  writing, is running or was queued before it; a paused transfer holds
  nothing back.
- **Finished operations are removed after 30 days** (task #236), at start and
  once a day, with their transfer steps. A failed, partial or cancelled
  transfer keeps its steps for **Retry** while its row is kept.
- **Keep on this computer names an account's own folder after its owner**
  (reported by @factoryhub in
  [GitHub #163](https://github.com/BRF-Tech/filex/issues/163); task #483).
  Since 0.68.2 the sync engine and Files On-Demand gave such a folder its
  owner's name; *Keep on this computer* on the folder itself now does too, by
  the same choice, instead of using the account's uid. *Keep online only*
  and then *Keep* again goes back into the same folder and downloads nothing
  twice, and a Keep overtaken by another change says so. A folder kept before 0.69 keeps its
  path ([SYNC.md](./SYNC.md#accounts-own-folders)).
- **The bundled VersityGW in the Helm chart reads its settings from a
  ConfigMap and its credentials from a Secret** (by @factoryhub in
  [PR #175](https://github.com/BRF-Tech/filex/pull/175); GitHub #174). The
  chart's values stay the same; the gateway's pods roll when either changes,
  through a checksum of what the chart rendered.

### Fixed

- **A folder of thousands of files no longer freezes the tab** (by @KarmaRich in [PR #184](https://github.com/BRF-Tech/filex/pull/184); GitHub #180). Past 300 rows the list, the grid and the gallery draw only the rows near the viewport, and every table in the product (the explorer's list and the admin tables) does the same; a smaller folder keeps exactly the markup it had. The grid and the gallery count the space between their rows, so the viewport stays filled however far a folder is scrolled. Opening a file from a notification or link scrolls to its row even when that row is not drawn yet, and Shift-click ranges and Select all still cover the whole folder.

- **Desktop: the New document dialog and other explorer buttons no longer take the desktop page's button style.** The desktop app's own stylesheet styled every `button`, `h2`, `code` and text input on the page, and the explorer and its dialogs live on that page, so the New document type tiles were squeezed to 32px with the type name cut off and dialog titles turned into small grey capitals. Those rules now apply only to the desktop's own title bar, account rail, start screen, Settings and folder picker. The explorer's own tile and list-row buttons (New document types, folder picker rows, two-line choice buttons) and dialog titles also state the layout they depend on, so an embedding page's bare `button` or `h2` rule cannot take it over either.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0690---2026-12-16)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.69.0) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.69.0`

## v0.68.2

<span class="filex-release-date">12 December 2026</span>

A patch for synced folders, the browser's Back button and SFTP storages, with three requests from @factoryhub (issue #163). In the desktop app, a folder added while When to sync keeps to Evenings & nights or Nights no longer stays empty until the window opens: its first sync runs at once, and the window holds it from its second round on. A folder's right-click offers Sync this folder… beside Keep on this computer, which is App settings → Sync a folder… with the server folder already chosen. And the accounts' own folders, which a synced copy carried onto the disk under their owners' ids, are now named after their owners on the computer, in the desktop app, filex sync and Files On-Demand alike; the server keeps the ids, and a copy made before 0.68.2 keeps the folders it already has. In the web app, and in an embed that keeps its folder in the address, the browser's Back and Forward now move between the folders you opened instead of leaving filex, thanks to @mgarmash (pull request #169, issue #168). Replacing a file on an SFTP storage with overwrite versioning on now works - the copy of the old version went to a folder the SFTP driver did not create, and the server refused the overwrite rather than lose it - also thanks to @mgarmash (pull request #167, issue #166). There is no migration.

## What changed

### Added

- **Right-click a folder → Sync this folder…** in the desktop app (reported by
  @factoryhub in [GitHub #163](https://github.com/BRF-Tech/filex/issues/163);
  task #481). It is *App settings → Sync a folder…* with the server folder
  already chosen: the app asks only where on this computer to sync it.
  Before, that flow was reachable from App settings alone, and the folder's
  own menu offered only *Keep on this computer*, which mirrors under the
  filex folder. It is offered beside *Keep on this computer* on a folder
  nothing synced covers yet; the explorer shows it where the host says it can
  sync (the desktop app), so the web app and the embeds are unchanged.
- **Accounts' own folders are named after their owners on this computer**
  (reported by @factoryhub in
  [GitHub #163](https://github.com/BRF-Tech/filex/issues/163); task #481).
  The server stores each account's own folder under the account's uid, and a
  synced copy carried that uid onto the disk, so an administrator keeping the
  storage saw a row of `1a2b3c4d-…` folders and no way to tell whose they
  were. The desktop app, `filex sync` and Files On-Demand now give such a
  folder its owner's name (the one the explorer shows: display name, then
  username, then address), `Ali (1a2b3c4d)` when two owners share a name or a
  real item has it. Only on the computer: the server keeps the uid, changes
  go both ways through the engine's name pairing, and nothing on the server
  is uploaded, made, renamed or deleted because of it. The name is given once
  and kept, so an owner renamed later renames nothing. A copy made before
  0.68.2 keeps its uid folders (renaming them under a running mirror is not
  safe); folders new to it take the names. *Keep on this computer* on *My
  folder* itself still mirrors it under its uid
  ([docs/SYNC.md](./SYNC.md#accounts-own-folders)). Along with it, a
  change the server announces inside a folder synced under another name (an
  own folder, or a [safe name](./SYNC.md#names-your-computer-cannot-hold))
  is carried by that folder's own pass; it used to wait for the next full
  pass. The name pairing is now written before anything of a pass is carried
  out, so a pass stopped half-way cannot leave files whose pairing is lost.

### Fixed

- **A folder's first sync no longer waits for the sync window** (reported by
  @factoryhub in [GitHub #163](https://github.com/BRF-Tech/filex/issues/163);
  task #481). With *When to sync* set to *Evenings & nights* or *Nights*, a
  folder added during the day stayed empty on the computer until the window
  opened, and nothing said why. A pair that has never finished a round now
  syncs at once, at any hour, and that round is not stopped when the window
  closes; the window holds the pair from its second round on. A watcher also
  reads the pair list while the window is closed, so a folder added then is
  picked up straight away, and `filex sync run --window` outside the window
  runs the first sync of new pairs and leaves the others
  (`sync: outside the sync window …; folders synced before wait for it`).
- **Browser Back/Forward walk the explorer's folder trail instead of leaving
  the app** (by @mgarmash in
  [PR #169](https://github.com/BRF-Tech/filex/pull/169); GitHub #168,
  task #480). In the hash persistence modes a folder the person opens is now a
  browser history entry, so the browser's own Back and Forward commands move
  between folders, virtual views and the storage picker inside the explorer.
  The first restore, a clamped root, dead-link cleanup, a tab switch and the
  load answering Back/Forward replace the entry they stand on rather than
  adding noise; Home is canonicalised as `#.home`, so the view a session
  started from has an address of its own, and the picker itself is `#/`, so it
  remains distinct from a hashless URL on a remount. The SPA router no longer
  mistakes a one-segment folder hash for a settings-card anchor either.
- **Replacing a file on an SFTP storage with overwrite versioning on
  works** (by @mgarmash in
  [PR #167](https://github.com/BRF-Tech/filex/pull/167); GitHub #166,
  task #477). The copy kept before the overwrite goes to
  `.versions/<node>/`, a folder that does not exist before a file's first
  version; the SFTP driver's copy did not create it, as its upload and move
  already did, so the copy failed with `storage: not found` and the server
  refused the overwrite (HTTP 503) rather than lose the old bytes, whether
  the file was replaced from the web, the desktop app or `filex sync`.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0682---2026-12-12)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.68.2) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.68.2`

## v0.68.1

<span class="filex-release-date">11 December 2026</span>

A patch for the share dialog, by @amr8t (pull request #165). The dialog now says what it used to do without a word: the PIN it prints after a link is made is shown there only once, so save it then (My shares → Copy PIN reads it back on a server with a secret key); turning Link sharing off revokes the link at once, and turning it on makes a new one; and under Request files, revoking an upload link stops it but leaves the files already received in the folder. Nothing else changes, and there is no migration.

## What changed

### Fixed

- **The share dialog says the PIN is shown once, and that turning the link
  switch off revokes the link immediately** (by @amr8t in
  [PR #165](https://github.com/BRF-Tech/filex/pull/165); task #475). The PIN is
  minted with the link and the dialog does not show it again (**My shares** →
  **Copy PIN** reads it back on a server with a secret key), and the switch
  revokes the current link at once; neither was stated, so closing the dialog
  looked like the PIN had been lost. The upload-link list also says that
  revoking a link leaves the files already received in the folder.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0681---2026-12-11)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.68.1) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.68.1`

## v0.68.0

<span class="filex-release-date">11 December 2026</span>

Files On-Demand comes to File Explorer on Windows, and this release fixes two reported security holes. In the desktop app, App settings → Synced folders → Show in File Explorer… turns one storage of your account into a folder that File Explorer shows the way it shows OneDrive: every file and folder on the server listed with its size and date, nothing downloaded until something opens it, Always keep on this device and Free up space working, and changes going both ways, on x64 and arm64 Windows (discussion #106). Fixes: a rooted S3 key's pill is no longer cut beside a long scope, and the API keys row under Connections is as wide as it was before 0.67. Security: a file read over WebDAV or the S3 gateway, a signed address included, now opens in a browser as an inert document, like the preview, so a script someone stored does not run with the session of whoever opens it (GHSA-rm9h-v4h6-g46q); ONLYOFFICE's shared secret is no longer kept in the database in the clear - FILEX_ONLYOFFICE_JWT is read from the environment and never stored, and a secret saved on the card is sealed with FILEX_SECRET_KEY (GHSA-rc63-g4f9-wf9g); both were reported by @rostislavYurievich. Sessions are now kept by their token's digest, and with FILEX_SECRET_KEY the two-factor, OIDC, webhook and SMTP secrets are sealed as well. There is no schema migration; the first start turns the open sessions into digests without signing anybody out, and going back to 0.67 afterwards signs everybody out.

## What changed

### Security

- **A file read over WebDAV or the S3 gateway opens as an inert document in a browser** ([GHSA-rm9h-v4h6-g46q](https://github.com/BRF-Tech/filex/security/advisories/GHSA-rm9h-v4h6-g46q)). Exposure: a script in a stored file ran with the session of a signed-in person who opened its WebDAV, S3 or document-server address, an administrator included. Affected: every release through 0.67.0.
- **ONLYOFFICE's secret is no longer kept in the database in the clear** ([GHSA-rc63-g4f9-wf9g](https://github.com/BRF-Tech/filex/security/advisories/GHSA-rc63-g4f9-wf9g)). Exposure: whoever could read the database or one of its backups held the key that signs ONLYOFFICE's download addresses and save callbacks. Affected: every release with ONLYOFFICE through 0.67.0.
- **Secrets filex keeps in its database are no longer kept there in the clear**. Exposure: whoever could read the database or one of its backups could take over any open session, an administrator's included, and read the two-factor secrets and the credentials of mail, webhooks and tenant sign-in. Affected: every release through 0.67.0.

### Added

- **Files On-Demand in File Explorer (Windows)**
  ([GitHub Discussion #106](https://github.com/BRF-Tech/filex/discussions/106);
  tasks #431, #432, #433). One storage of an account becomes a folder of the
  filex folder that File Explorer shows the way it shows OneDrive: every file
  and folder on the server is listed with its size and date, and nothing is
  downloaded until something opens it. Explorer's *Always keep on this device*
  and *Free up space* work, and so does Windows freeing space by itself
  (Storage Sense) for files that are on the server and not kept. A change made
  in the folder goes to the server (a move is a move, a delete goes to the
  trash), a change on the server appears in the listings, and a folder whose
  share is taken away disappears. *Pause* stops uploads and server changes,
  while a file you open still downloads and *Free up space* still frees it.
  The desktop app turns it on under *App settings → Synced folders → Show in
  File Explorer…*. Removing it, or uninstalling the copy that showed it,
  keeps the files you opened as ordinary files. From a terminal it is a
  preview behind `FILEX_ONDEMAND=1`: `filex sync add --on-demand`, hosted by
  `filex sync run`, with `filex sync on-demand status|unregister`. Each call
  filex makes to the Windows Cloud Files API has a time limit, so a request
  Windows never answers ends with an error instead of hanging. Checked on
  x64 and arm64 Windows runners, end to end, from `filex serve` to File
  Explorer.
  [DESKTOP.md](./DESKTOP.md#files-on-demand-in-file-explorer-windows),
  [SYNC.md](./SYNC.md#files-on-demand-windows).

### Fixed

- **A rooted S3 key's pill is no longer cut beside a long scope** (task
  #463). Under **Connections → S3 → Access keys** the scope and its
  **rooted** pill shrank at one rate, so a scope longer than its column cut
  both - "Media/projects/20... roo..." - in any typeface; the v0.67.0 tag's
  screenshot run on GitHub found it with the shipped example
  `ratings → Media/apps/rating`, set in a wider sans-serif than the published
  pictures. The scope's words now give way first and end in "...", the whole
  scope on hover, and the pill keeps its word, as a name beside its lock chip
  does in the file list.
- **The API keys row under Connections is as wide as it was before 0.67**
  (task #444). Its label box and **Create API key** button borrow the S3
  key form's grid, and 0.67's sixth column for the virtual bucket narrowed
  them by a quarter (the box from about 640 to 490 px at 1440 px). The S3
  form's sixth column is its own now.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0680---2026-12-11), with each security fix in full.

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.68.0) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.68.0`

## v0.67.0

<span class="filex-release-date">9 December 2026</span>

Folders open under a drag, a shared file drags straight to the desktop, and an S3 key can answer to a bucket name of its own. Hold a dragged file or folder over a folder - a row, a card, a crumb of the path above the listing - and it opens after a moment, so one drag takes an item several folders down or back up; files dragged in from the computer open folders too, and the wait (Quickly, After a moment, Slowly or Off) is under User settings → Preferences (discussion #104). On a share link's page in Chrome, Edge or another Chromium browser, a file's Download button and a folder's Download all (ZIP) drag onto the desktop as the file itself; every drop counts against the link's download limit, a spent link fails the drop, and a PIN link drags only once it is open, without the PIN ever being in the dragged address (discussion #112). An S3 access key can answer to a virtual bucket - the one bucket name it then knows - so an application that expects a bucket of its own gets one folder of a shared bucket without learning which bucket it is, thanks to @mgarmash (PR #162, issue #161). The folder chooser behind Move to, Copy to and save-as now draws a folder's color and emblem, as the listing does. Fixes: SFTP, FTPS and NFS refuse a write over the quota in their own words (FTPS 552, NFS Disk quota exceeded) instead of a failure a client retries, deleting a storage removes the records apps kept on its files, and directory sync says when the groups it brings in stay empty. Security: an FTPS reply and the failure of a staged upload no longer carry a storage's own error text - a request id points to the log instead. The upgrade runs one database migration.

## What changed

### Security

- **An FTPS reply no longer carries a storage's own error text**.
- **A staged upload that fails in the background no longer shows the storage's error text**.

### Added

- **An S3 access key can answer to a bucket name of its own** (a *virtual
  bucket*; by @mgarmash in [PR #162](https://github.com/BRF-Tech/filex/pull/162),
  for [GitHub #161](https://github.com/BRF-Tech/filex/issues/161); task #430).
  An application that expects a bucket of its own, say `ratings`, can be
  handed one folder of a shared bucket without knowing it: the key's bucket
  and folder, rooted or not, stay as they were, and the client addresses
  `ratings` path-style or virtual-hosted. While the name is set it is the only
  one the key answers to: the bucket's own name, its storage uid and every
  other bucket are NoSuchBucket, and listings, multipart answers and copy
  sources speak the virtual name throughout. Presigned URLs work unchanged,
  as the name is translated after the signature is verified. Without **Show
  folder as root** the name is a pure rename. The name is chosen beside the
  bucket under **Connections → S3**, the key list shows it with the bucket it
  stands for, and the connection guide writes it into that key's commands. It
  follows S3's bucket-name rule (3 to 63 lowercase letters, digits and
  hyphens, a letter or digit at each end, no dot) so both addressing styles
  reach it, and is never the bucket's own name or shaped like a storage uid;
  anything else is refused as `s3_key_virtual_bucket_invalid`, in the
  reader's language.
  [PROTOCOLS.md](./PROTOCOLS.md#the-one-thing-to-understand-first-credentials),
  the `virtual_bucket` field: [BACKEND.md](./BACKEND.md#getpost-apiauths3-keys-).
- **Folders open while a dragged item is held over them**
  ([GitHub Discussion #104](https://github.com/BRF-Tech/filex/discussions/104);
  task #230). A file or folder dragged over a folder - a row of the list, a
  card of the grid or the gallery, a crumb of the path above the listing -
  opens that folder after a moment, so an item goes several folders down, or
  back up through the path, in one drag; let go and it lands in the folder
  that opened. Files dragged in from the computer open folders the same way
  and are uploaded into the folder they were dropped in, with that folder's
  encryption. A line filling along the folder's edge shows the wait; its
  length - *Quickly*, *After a moment* (the default, 0.8 s), *Slowly* - or
  *Off* is **User settings → Preferences → Open folders while dragging**,
  kept on the account. A folder never opens under its own drag, the folder on
  screen's own crumb never springs, and with reduced motion the line is drawn
  full instead of moving; a screen reader hears which folder opened. Every
  surface that shows the explorer has it: the web app, the desktop app and
  the embeds. In the split pane, rows dragged inside filex open folders too;
  files from the computer open folders in the main view only, the one their
  upload goes to. [FEATURES.md](./FEATURES.md),
  [UPLOADS.md](./UPLOADS.md#folders-that-open-under-a-drag).
- **Drag a file from a share link's page to the desktop**
  ([GitHub Discussion #112](https://github.com/BRF-Tech/filex/discussions/112);
  task #240). On the link's page, a document's **Download** button and a
  folder's **Download all (ZIP)** button drag straight onto the desktop or
  into a folder on the computer, and arrive as the file (the archive as
  `<folder>.zip`), in Chromium-based browsers; Firefox and Safari keep
  dropping the link's address. The files inside a folder are still listed on
  the link's plain page, where they drag as links. Each drop goes through the
  address a click downloads from, so it takes one off the link's download
  limit, and a spent link fails the drop instead of handing out the file. A
  PIN link drags only once it is open, on its unlock cookie: the PIN is never
  in the dragged address, and a drop whose unlock has run out fails (`401`)
  instead of saving the PIN form under the file's name (`drag=1`). The archive
  is asked for as `?zip=wait`; a reverse proxy in front of filex needs a read
  timeout longer than a large folder takes to zip. [SHARING.md](./SHARING.md#dragging-a-file-from-the-links-page-to-the-desktop-067).

### Fixed

- **The folder chooser draws a folder's color and emblem** (task #426,
  following [#157](https://github.com/BRF-Tech/filex/issues/157)). 0.66.0
  drew a folder's appearance in the list, the grid, the gallery, the details
  panel and the command palette, but the rows of the chooser behind **Move
  to**, **Copy to**, a new document's folder, an app's file chooser and
  save-as drew every folder as the default one, so a team that sorts its
  folders by color lost the colors exactly where it decides where things go.
  The rows now take the same tile as the listing behind them, in the web
  app, the desktop app and every embed: the color, the emblem once its
  picture is loaded, and for an encrypted folder its padlock in the folder's
  color. [thumbnails.md → Folder appearance](./thumbnails.md#design-notes-066-folder-appearance).
- **SFTP, FTPS and NFS refuse a write over the quota in their own words**
  (task #429). An account over its quota or its per-file upload limit was
  refused in each protocol's generic failure with the quota package's words:
  FTPS `550 Issue during transfer: quota: exceeded`, NFS `NFS3ERR_IO` (a
  failing disk, which a client retries), SFTP `SSH_FX_FAILURE` "quota:
  exceeded". FTPS now answers `552`, FTP's "exceeded storage allocation"; NFS
  `NFS3ERR_DQUOT` ("Disk quota exceeded") for the quota and `NFS3ERR_FBIG`
  for the per-file limit; SFTP, whose version 3 has no quota status,
  `SSH_FX_FAILURE` with *quota exceeded* or *the file is larger than your
  per-file upload limit*. [QUOTAS.md](./QUOTAS.md#a-quota-and-the-storage-limit).
- **Deleting a storage removes the apps' records on its files** (task #429).
  The records an app keeps on a file (`state_set`) have no link to the
  storage's row, so the catalogue and the grants went with a deleted storage
  and the records stayed behind with nothing to point at. They now go in the
  same transaction, the trash's too
  ([APP-PLUGINS-API.md → Per-file state goes with its file](./APP-PLUGINS-API.md#per-file-state-goes-with-its-file)).
- **Directory sync says when the groups it brings in stay empty** (task
  #429). With `group_attr: off` (`FILEX_LDAP_GROUP_ATTR=off`) and no
  `group_filter`, sync brings the directory's groups in but reads nobody's
  groups, so a role or a folder given to one reaches nobody - and the sync
  report said nothing. The last run on the provider's card now says so, in
  the reader's language (`group_members_unread` in the report;
  [LDAP.md → Groups from the directory](./LDAP.md#groups-from-the-directory)).

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0670---2026-12-09), with each security fix in full.

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.67.0) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.67.0`

## Earlier releases

The 168 releases before v0.67.0, in brief. Full notes are on GitHub.

| Version | Date | What changed |
|---|---|---|
| [v0.66.0](https://github.com/BRF-Tech/filex/releases/tag/v0.66.0) | 8 December 2026 | Folders get colours, new accounts get a quota, and the Helm chart gets every sign-in setting. |
| [v0.65.1](https://github.com/BRF-Tech/filex/releases/tag/v0.65.1) | 7 December 2026 | A patch for share links and file requests opened by a browser that cannot run their page (discussion #154). |
| [v0.65.0](https://github.com/BRF-Tech/filex/releases/tag/v0.65.0) | 6 December 2026 | A key limited to one folder now works over WebDAV, SFTP and FTPS, and is held to that folder there (issue #151). |
| [v0.64.1](https://github.com/BRF-Tech/filex/releases/tag/v0.64.1) | 6 December 2026 | A patch for the SMB storage form (issue #150). Its base path was offered as optional, with help that said to leave it empty for the whole share, but filex never mounts the root of a share, as it never mounts the root of a bucket,… |
| [v0.64.0](https://github.com/BRF-Tech/filex/releases/tag/v0.64.0) | 4 December 2026 | New accounts start somewhere. One setting under Admin → Settings → General gives every account filex opens by itself - at a first sign-in through OIDC, LDAP, PAM, Windows or a header proxy, or through the new sign-up - a role,… |
| [v0.63.0](https://github.com/BRF-Tech/filex/releases/tag/v0.63.0) | 2 December 2026 | Videos the browser cannot play, played. Apps can now stream media (issue #145): an app's player gets a video as it is, with byte ranges, or converted by the server's ffmpeg while it plays, from any second and without a copy, and… |
| [v0.62.1](https://github.com/BRF-Tech/filex/releases/tag/v0.62.1) | 28 November 2026 | A patch for draw.io and ONLYOFFICE behind a reverse proxy that ends TLS (issue #143), and for the Add user dialog. |
| [v0.62.0](https://github.com/BRF-Tech/filex/releases/tag/v0.62.0) | 27 November 2026 | MCP clients can now connect to filex with OAuth, thanks to @benjaminstary (issue #140, PR #141). |
| [v0.61.3](https://github.com/BRF-Tech/filex/releases/tag/v0.61.3) | 20 November 2026 | Security patch for every install that uses file requests (GHSA-rcrp-r83c-g8hv, reported by @rockmelodies). |
| [v0.61.2](https://github.com/BRF-Tech/filex/releases/tag/v0.61.2) | 18 November 2026 | A patch for installs with an ONLYOFFICE Document Server, thanks to @trivnvdev-41 (PR #138). |
| [v0.61.1](https://github.com/BRF-Tech/filex/releases/tag/v0.61.1) | 16 November 2026 | A patch for SQLite installs that were upgraded across many releases at once. Before 0.38 filex made its operations queue at start, outside the database migrations, and from 0.27 on added a column to it the same way; the migration… |
| [v0.61.0](https://github.com/BRF-Tech/filex/releases/tag/v0.61.0) | 15 November 2026 | A file written into a storage's folder without filex now shows up without waiting for a scan. |
| [v0.60.2](https://github.com/BRF-Tech/filex/releases/tag/v0.60.2) | 12 November 2026 | A patch for single sign-on set up in the environment. The OIDC provider filex builds from FILEX_OIDC_* asked the identity provider for openid, profile and email and nothing else, so an identity provider that sends a person's… |
| [v0.60.1](https://github.com/BRF-Tech/filex/releases/tag/v0.60.1) | 12 November 2026 | A patch: the pages of an app's public address are templates, and the per-address limits hold under a flood. |
| [v0.60.0](https://github.com/BRF-Tech/filex/releases/tag/v0.60.0) | 12 November 2026 | Uploaders, mail and page templates, and short links through an app. An uploader is a key for one program - ShareX, curl, a phone shortcut, a script - that drops files into one folder and answers each with a public or a private… |
| [v0.59.1](https://github.com/BRF-Tech/filex/releases/tag/v0.59.1) | 9 November 2026 | Reviewing an app update no longer waits for the whole app to download. The permission review of an app from a repository or an address - an install, an update, a store link, a plugin request - downloaded the module, the interface… |
| [v0.59.0](https://github.com/BRF-Tech/filex/releases/tag/v0.59.0) | 6 November 2026 | The certificate check is now each connection's own: every S3, WebDAV and FTPS storage and every replication target has its own Skip certificate verification switch in its advanced settings, so a NAS with a self-signed certificate… |
| [v0.58.2](https://github.com/BRF-Tech/filex/releases/tag/v0.58.2) | 6 November 2026 | A file on a mount inside a local storage can now be deleted. The trash lives at the storage root, so a delete from an rclone mount, an NFS share or a second disk under that root was a rename across filesystems, which the… |
| [v0.58.1](https://github.com/BRF-Tech/filex/releases/tag/v0.58.1) | 5 November 2026 | Mail now goes out through servers that take AUTH LOGIN and not AUTH PLAIN. filex logged in with PLAIN whatever the server offered, so such a server answered 504 and no mail left. |
| [v0.58.0](https://github.com/BRF-Tech/filex/releases/tag/v0.58.0) | 3 November 2026 | The forms anybody can post can now ask for a bot check: the sign-in, a demo's one-click sign-in, the PIN of a protected link and the upload into a file request, each on or off by itself on the new Admin, Bot protection page, with… |
| [v0.57.7](https://github.com/BRF-Tech/filex/releases/tag/v0.57.7) | 30 October 2026 | A tall picture can now be read in the image viewer, thanks to @chengjie (PR #131). An image still opens fitted to the window, where a long scan or screenshot is a narrow strip; two new buttons beside the zoom controls change that. |
| [v0.57.6](https://github.com/BRF-Tech/filex/releases/tag/v0.57.6) | 26 October 2026 | Three fixes, two of them by @chengjie. A folder shared with a group shows the group in the details panel's people list, by its name, instead of "#undefined" with a question mark (PR #129, by @chengjie). |
| [v0.57.5](https://github.com/BRF-Tech/filex/releases/tag/v0.57.5) | 21 October 2026 | Two fixes reported by @chengjie. An upload from Safari no longer stops for good after its first chunk: Safari could get the server's whole answer to a chunk sent straight from a file on disk and still never finish the request… |
| [v0.57.4](https://github.com/BRF-Tech/filex/releases/tag/v0.57.4) | 20 October 2026 | The built-in viewer shows a PDF in Chrome again. Since 0.48.0 filex's pages name the frames they may show of filex by path, and Chrome checks a PDF in the viewer against that list, so it showed the "could not show" fallback… |
| [v0.57.3](https://github.com/BRF-Tech/filex/releases/tag/v0.57.3) | 19 October 2026 | A PDF or an office file can no longer take the server down while its text is read for search. |
| [v0.57.2](https://github.com/BRF-Tech/filex/releases/tag/v0.57.2) | 19 October 2026 | Security patch: a file request's total cap now holds when uploads overlap. Uploads sent at the same time all passed the max_uploads check, so a link capped at one file took fifteen (GHSA-4pc6-66f4-q2x4); a submission's files are… |
| [v0.57.1](https://github.com/BRF-Tech/filex/releases/tag/v0.57.1) | 17 October 2026 | A decimal typed into a CSV in ONLYOFFICE keeps the file's comma: in the Turkish or the German editor a number like 4,5 typed into a semicolon file no longer goes back to the file as 4.5 (or 1,1 as 1.1000000000000001), wherever… |
| [v0.57.0](https://github.com/BRF-Tech/filex/releases/tag/v0.57.0) | 17 October 2026 | Office documents no longer need a Document Server: the Office editor app (0.4.0 or later) edits Word, Excel and PowerPoint in the browser and, on the server, converts them and draws their thumbnails with ONLYOFFICE's own… |
| [v0.56.3](https://github.com/BRF-Tech/filex/releases/tag/v0.56.3) | 13 October 2026 | df, Explorer and Mountain Duck show the real disk instead of a made-up 1 PB: every surface that is asked how much room there is - SFTP, FTPS, NFS, WebDAV and filex mount - gives the same answer, the storage's own disk (or the… |
| [v0.56.2](https://github.com/BRF-Tech/filex/releases/tag/v0.56.2) | 12 October 2026 | Video, audio and PDF thumbnails read a file on a local storage in place instead of copying it whole to the temp directory first, so a folder of films no longer fills /tmp, and the copies a killed process left behind are removed… |
| [v0.56.1](https://github.com/BRF-Tech/filex/releases/tag/v0.56.1) | 12 October 2026 | Every table in the product lays each row out under its name when its pane is too narrow to be a table - the details panel, the explorer on a phone or in a narrow pane, an admin page on a phone - instead of cutting the values to… |
| [v0.56.0](https://github.com/BRF-Tech/filex/releases/tag/v0.56.0) | 11 October 2026 | Apps can edit a file of an end-to-end encrypted folder, or of a vault: the browser decrypts it for an app the person allowed, seals what the app keeps while it edits and encrypts what it saves before it leaves the browser, so the… |
| [v0.55.0](https://github.com/BRF-Tech/filex/releases/tag/v0.55.0) | 9 October 2026 | An app store lists storage plugins beside apps: the same link and review, every build pinned and signed by the store, the plugin checked by the store's validator before it is listed, and a paid one held while its license does not… |
| [v0.54.0](https://github.com/BRF-Tech/filex/releases/tag/v0.54.0) | 8 October 2026 | The server does the server's work: the rules, numbers and sentences the web app, the desktop app and the packages used to keep copies of now come from the server, so every surface says the same thing in the reader's language, and… |
| [v0.53.0](https://github.com/BRF-Tech/filex/releases/tag/v0.53.0) | 7 October 2026 | Replication finally copies: a storage linked to a replication target now writes its files there, each storage into a folder of its own, and an existing one gets its first full copy on its own (before 0.53 it never copied… |
| [v0.52.0](https://github.com/BRF-Tech/filex/releases/tag/v0.52.0) | 5 October 2026 | LDAP and Active Directory groups reach filex: a filex group can name directory groups and follows them at every sign-in, a directory sync opens accounts, brings the directory's groups in and can switch off people the directory no… |
| [v0.51.0](https://github.com/BRF-Tech/filex/releases/tag/v0.51.0) | 4 October 2026 | Who may encrypt is now an organisation's decision, contributed by @berkbasarir (#83): the tenant policy (Off, Administrators only, Permitted, or Approval), a new files.encrypt permission and, on multi-tenant installs, a ceiling… |
| [v0.50.0](https://github.com/BRF-Tech/filex/releases/tag/v0.50.0) | 3 October 2026 | Office documents open, convert and get their thumbnails through the connected ONLYOFFICE Document Server: LibreOffice is gone from every image and from filex, and the Test on the ONLYOFFICE card now downloads the way a document… |
| [v0.49.0](https://github.com/BRF-Tech/filex/releases/tag/v0.49.0) | 29 September 2026 | Roles and per-person permissions, contributed by @manjotsc (#75): 28 named permissions, one role per person built from them, per-person exceptions on top, and refusals that name the permission and the role in the reader's… |
| [v0.48.1](https://github.com/BRF-Tech/filex/releases/tag/v0.48.1) | 28 September 2026 | Apps can bring an interface of their own - HTML and JavaScript filex serves from the approved package into a sandboxed frame, opened as the viewer of a file type, as a kind of file in New document, or handing you a file to keep -… |
| [v0.47.0](https://github.com/BRF-Tech/filex/releases/tag/v0.47.0) | 26 September 2026 | filex runs under a sub-path behind a reverse proxy (a FILEX_PUBLIC_URL with a path works across the web app, WebDAV, S3, the desktop app, the CLI and Helm), apps keep themselves up to date within the filex version range they… |
| [v0.46.1](https://github.com/BRF-Tech/filex/releases/tag/v0.46.1) | 26 September 2026 | version as the release followed by the full commit hash and the build time, |
| [v0.46.0](https://github.com/BRF-Tech/filex/releases/tag/v0.46.0) | 26 September 2026 | storage row, or use its menu (right click, a long press, or Shift+F10): |
| [v0.45.1](https://github.com/BRF-Tech/filex/releases/tag/v0.45.1) | 25 September 2026 | 0.45.0 as it was meant to ship. **v0.45.0 was tagged but never published**: |
| [v0.44.2](https://github.com/BRF-Tech/filex/releases/tag/v0.44.2) | 25 September 2026 | The release 0.44.0 was meant to be, and the one to install the desktop app from, including through Homebrew, winget and Snap. |
| [v0.44.1](https://github.com/BRF-Tech/filex/releases/tag/v0.44.1) | 25 September 2026 | Tagged, but it stopped at the same winget step as 0.44.0; its container images, npm packages and CLI binaries were published. |
| [v0.44.0](https://github.com/BRF-Tech/filex/releases/tag/v0.44.0) | 25 September 2026 | Big local storages open at once: the new lazy catalogue lists a folder straight from disk and catalogues it behind the listing, with a throttled pass that fills in the rest (or only the folders people visit). |
| [v0.43.2](https://github.com/BRF-Tech/filex/releases/tag/v0.43.2) | 24 September 2026 | The release that 0.43.1 was meant to be: container images for everything in 0.43.0 (whose images never published), the storage-credential scrub, Berk Başarır's per-tile thumbnail rendering and a desktop sign-in fix for servers… |
| [v0.43.0](https://github.com/BRF-Tech/filex/releases/tag/v0.43.0) | 24 September 2026 | Apps. filex gains a second kind of plugin: a sandboxed WebAssembly app that adds actions to the file menu, screens filex draws for it, and public pages for people without an account - installed from a GitHub repository, a file or… |
| [v0.42.2](https://github.com/BRF-Tech/filex/releases/tag/v0.42.2) | 19 September 2026 | A fix release for the issue 32 follow-up and three things that were wrong on screen. The context menu is now the same on Recent, Starred, Shared with me, tag views, the Home cards and the Recently-opened tray as in a folder -… |
| [v0.42.1](https://github.com/BRF-Tech/filex/releases/tag/v0.42.1) | 19 September 2026 | A fix release for four reports on 0.42.0. A bucket with several top-level folders is one form now, not one per folder: Storages → Add lists the folders under the root you typed and creates one storage per ticked folder with the… |
| [v0.42.0](https://github.com/BRF-Tech/filex/releases/tag/v0.42.0) | 16 September 2026 | gesture is now the classic desktop file-manager one - a single click selects a |
| [v0.41.4](https://github.com/BRF-Tech/filex/releases/tag/v0.41.4) | 15 September 2026 | A fix release that carries 0.41.3, whose release build never finished. Only the checkbox selects now, and any other click or tap on a file or folder opens it - beside the name, on the size and date cells, with a selection, with… |
| [v0.41.2](https://github.com/BRF-Tech/filex/releases/tag/v0.41.2) | 15 September 2026 | A fix release for four reports on 0.41.1. A press on a file or folder name now opens it on every device - a tap on a phone, a click on a desktop - even while something is selected; the checkbox selects, and a right click or a… |
| [v0.41.1](https://github.com/BRF-Tech/filex/releases/tag/v0.41.1) | 14 September 2026 | A fix release for three reports and the rough edges left after 0.41.0. Moving a file larger than 8 MiB onto an S3 storage served over plain http (Garage or MinIO on a container network) works again (#27). |
| [v0.41.0](https://github.com/BRF-Tech/filex/releases/tag/v0.41.0) | 14 September 2026 | The explorer has one face now, on every surface. It is rebuilt around the end-user shell a contributor designed on top of filex (#14): a top bar with one search field and + New, a panel with Home, Shared with me, Recent, Starred… |
| [v0.39.1](https://github.com/BRF-Tech/filex/releases/tag/v0.39.1) | 12 September 2026 | The quick-look key legend is a small pill again. Pressing Space over a file opens the preview with a legend at the bottom edge; in the web UI it was drawn as a giant rounded shape across the whole window, on top of the file being… |
| [v0.39.0](https://github.com/BRF-Tech/filex/releases/tag/v0.39.0) | 12 September 2026 | Two things a storage was missing. First, an address that does not move: a storage's name is the first path segment on WebDAV, SFTP, NFS and the S3-compatible API, so renaming one silently re-addressed it and every mount written… |
| [v0.38.2](https://github.com/BRF-Tech/filex/releases/tag/v0.38.2) | 12 September 2026 | Editing a storage now takes effect on the running process. Creating one started its syncer and deleting one stopped it, but editing one did neither: the row was written and the save reported as successful while the syncer and… |
| [v0.38.1](https://github.com/BRF-Tech/filex/releases/tag/v0.38.1) | 11 September 2026 | Renaming a folder no longer puts its contents in the trash. The rename moved one row and left every file and subfolder pointing at the old path, so the next sync tombstoned them and then collided with itself once per file; a… |
| [v0.38.0](https://github.com/BRF-Tech/filex/releases/tag/v0.38.0) | 11 September 2026 | The release where PostgreSQL and MySQL started actually working. Both were listed as supported and neither had ever been run against a test: `binary` is a reserved word on both engines, one MySQL migration had never been written,… |
| [v0.37.0](https://github.com/BRF-Tech/filex/releases/tag/v0.37.0) | 7 September 2026 | A release about checks that were narrower than they looked. The External Services Test button probed only from the filex server, so a container-internal address answered it happily while the browser that has to load the editor… |
| [v0.36.0](https://github.com/BRF-Tech/filex/releases/tag/v0.36.0) | 7 September 2026 | The release that came out of looking at filex the way a stranger arriving from a link would. |
| [v0.35.0](https://github.com/BRF-Tech/filex/releases/tag/v0.35.0) | 7 September 2026 | A security release. On a multi-tenant install the tenant boundary was enforced on the routes that list rows and assumed on the routes that name one: an administrator of any tenant, pointed at another tenant's ids, reached fifteen… |
| [v0.34.2](https://github.com/BRF-Tech/filex/releases/tag/v0.34.2) | 6 September 2026 | Two things that only ever bit installs nobody had configured by hand. filex guesses http://localhost:5212 as its own address when FILEX_PUBLIC_URL is unset, and the realtime ticket handed that guess to the browser as fact -- so… |
| [v0.34.1](https://github.com/BRF-Tech/filex/releases/tag/v0.34.1) | 6 September 2026 | A patch for two things v0.34.0 shipped over. A user who had chosen Turkish saw an English admin panel on any second device: the language stored on the account was written by Profile and never read, so it only ever worked in the… |
| [v0.34.0](https://github.com/BRF-Tech/filex/releases/tag/v0.34.0) | 6 September 2026 | The release where writes stopped being silent. Half of filex's write surfaces - WebDAV, SFTP, FTPS, NFS, the S3 gateway, the AI/MCP API, the archive extractor, the async copy worker and the built-in editor - put a file on the… |
| [v0.33.0](https://github.com/BRF-Tech/filex/releases/tag/v0.33.0) | 5 September 2026 | A release of things that were quietly wrong. A large upload to an S3 endpoint served over plain HTTP died inside the client and the storage sync then moved the file to the trash - reported from the outside, and worth knowing why… |
| [v0.32.0](https://github.com/BRF-Tech/filex/releases/tag/v0.32.0) | 5 September 2026 | The explorer gained a third shape. `uiProfile: 'drive'` lays it out the way someone arriving from Google Drive expects - one **+ New** menu, a single search field across the header with the command palette behind it, Type /… |
| [v0.31.0](https://github.com/BRF-Tech/filex/releases/tag/v0.31.0) | 5 September 2026 | Forgetting the password on an encrypted folder no longer means losing the files. Creating one now shows a recovery key once - filex never stores it, and it opens the folder without the password. |
| [v0.30.1](https://github.com/BRF-Tech/filex/releases/tag/v0.30.1) | 4 September 2026 | A one-line patch. Opening Recent, Starred, Shared or Trash put the raw internal name of the view in the tab - `.shared` instead of Shared. |
| [v0.30.0](https://github.com/BRF-Tech/filex/releases/tag/v0.30.0) | 4 September 2026 | The explorer grew a collapsible navigation panel: Recent, Starred, Shared with me, tags and Trash on the left, with Upload as the primary action. |
| [v0.29.0](https://github.com/BRF-Tech/filex/releases/tag/v0.29.0) | 4 September 2026 | Open an Office document that lives on your own computer in the editor your filex server already runs: the desktop app registers for the usual extensions, so a machine with no Word or Excel installed can still edit one. |
| [v0.28.0](https://github.com/BRF-Tech/filex/releases/tag/v0.28.0) | 3 September 2026 | If you run filex against LDAP or Active Directory, this is the release where that actually works. |
| [v0.27.6](https://github.com/BRF-Tech/filex/releases/tag/v0.27.6) | 1 September 2026 | them with.** `CONTRIBUTING.md` had said `git tag -s` for months while no |
| [v0.27.5](https://github.com/BRF-Tech/filex/releases/tag/v0.27.5) | 1 September 2026 | budget was widened to six attempts a release ago, and a test proves a 503 is |
| [v0.27.4](https://github.com/BRF-Tech/filex/releases/tag/v0.27.4) | 29 August 2026 | image tag empty, which the chart resolves to `.Chart.appVersion` - so |
| [v0.27.3](https://github.com/BRF-Tech/filex/releases/tag/v0.27.3) | 29 August 2026 | finds where a stand-in landed was started *after* `webContents.startDrag()` - |
| [v0.27.2](https://github.com/BRF-Tech/filex/releases/tag/v0.27.2) | 29 August 2026 | reading it.** `Content-Disposition` carried the filename raw, so a name like |
| [v0.27.1](https://github.com/BRF-Tech/filex/releases/tag/v0.27.1) | 29 August 2026 | stand-in by NAME across the local drives, so any file that happened to appear |
| [v0.27.0](https://github.com/BRF-Tech/filex/releases/tag/v0.27.0) | 28 August 2026 | the next now does what it says: the queue carries a destination storage of its |
| [v0.26.1](https://github.com/BRF-Tech/filex/releases/tag/v0.26.1) | 27 August 2026 | endpoint answered bare codes - `{"error":"ticket_expired"}`, |
| [v0.26.0](https://github.com/BRF-Tech/filex/releases/tag/v0.26.0) | 27 August 2026 | agent-facing write surface carried its bytes inside the call - `/api/ai/upload`'s |
| [v0.25.3](https://github.com/BRF-Tech/filex/releases/tag/v0.25.3) | 25 August 2026 | `/d/{token}` drop link came out with an empty `<title>`, an empty heading, an |
| [v0.25.2](https://github.com/BRF-Tech/filex/releases/tag/v0.25.2) | 23 August 2026 | A patch for whoever reads the error tracker. Events forwarded from filex's log used to arrive as a bare message - "thumb generate failed" eleven times with no file and no error to act on. |
| [v0.25.1](https://github.com/BRF-Tech/filex/releases/tag/v0.25.1) | 23 August 2026 | A same-day fix for FTPS: the public host name is looked up when the listener starts, and a single DNS timeout in the container's first seconds used to leave FTPS off for good while everything else reported healthy. |
| [v0.25.0](https://github.com/BRF-Tech/filex/releases/tag/v0.25.0) | 23 August 2026 | Share links now have a ceiling on how long they live, and the admin holds it: a new Protection setting (default seven days) caps every new link and file request - a link created without an expiry gets one, a longer request is… |
| [v0.24.1](https://github.com/BRF-Tech/filex/releases/tag/v0.24.1) | 22 August 2026 | A follow-up to 0.24.0's resumable first run: it now covers uploads too. The engine writes its sync history while it works - every 50 transfers or 15 seconds - instead of only at the very end, so a run interrupted at file 9,000 of… |
| [v0.24.0](https://github.com/BRF-Tech/filex/releases/tag/v0.24.0) | 22 August 2026 | A night of syncing a real 10,000-file tree, and what it taught the engine. Transfers and server listings now run several at a time, so a tree of small files is no longer priced at one round-trip each - the tree that crawled at… |
| [v0.23.0](https://github.com/BRF-Tech/filex/releases/tag/v0.23.0) | 20 August 2026 | The rest of “keep on this computer”, the same day it shipped. Every row now says where it lives - ✓ on this computer, ◐ holding kept items below, ⟳ syncing right now, ☁ online-only - and a strip along the bottom of the window… |
| [v0.22.0](https://github.com/BRF-Tech/filex/releases/tag/v0.22.0) | 20 August 2026 | Folders you also want on the computer are now one right-click away. “Keep on this computer” mirrors a server folder - or a whole storage - under a single filex folder chosen once per account, while everything else stays… |
| [v0.21.6](https://github.com/BRF-Tech/filex/releases/tag/v0.21.6) | 19 August 2026 | Two decisions about noise and blast radius. A demo instance no longer accepts any new storage backend - 0.21.4 stopped it reaching the server's own filesystem, and now the remote drivers go too, because "attach your own bucket"… |
| [v0.21.5](https://github.com/BRF-Tech/filex/releases/tag/v0.21.5) | 19 August 2026 | Plugins no longer outlive filex on Windows. If filex was stopped without a chance to clean up - a crash, a hard kill, a service restart - every plugin it had launched kept running; and since a running plugin holds its own .exe… |
| [v0.21.4](https://github.com/BRF-Tech/filex/releases/tag/v0.21.4) | 19 August 2026 | The other half of the demo hardening in 0.21.3. A demo instance publishes an admin login, and the `local` storage driver means "a path on this host" - so on a demo it was possible to add a storage rooted at /data, /etc or /proc/1… |
| [v0.21.3](https://github.com/BRF-Tech/filex/releases/tag/v0.21.3) | 19 August 2026 | A security default, found by measuring the project's own public demo. A demo instance publishes an admin login - that is what a demo is for - and the plugin API is admin-only, so on a demo "admin-only" means anybody, and… |
| [v0.21.2](https://github.com/BRF-Tech/filex/releases/tag/v0.21.2) | 19 August 2026 | A plugin now has to PROVE what it claims before filex will use it. Every capability a plugin declares is probed - at install against the plugin's own throwaway area, and again when you save a storage on it - and one that fails… |
| [v0.21.1](https://github.com/BRF-Tech/filex/releases/tag/v0.21.1) | 19 August 2026 | Pasting a file into the top level of a storage failed - on every driver, not just the new plugins: the explorer asks for the storage root, and the operations queue read that as "no destination given". |
| [v0.21.0](https://github.com/BRF-Tech/filex/releases/tag/v0.21.0) | 19 August 2026 | filex can now be taught a storage it has never heard of. A plugin is a separate program - in any language - that filex launches (or connects to) and speaks a small HTTP/JSON protocol to; once it is running, its driver appears in… |
| [v0.20.3](https://github.com/BRF-Tech/filex/releases/tag/v0.20.3) | 18 August 2026 | The desktop app now ships for macOS (Apple Silicon) - unsigned but ad-hoc sealed, so first launch is the ordinary Open Anyway step rather than a refusal; auto-update on the Mac waits for a signed build. |
| [v0.20.2](https://github.com/BRF-Tech/filex/releases/tag/v0.20.2) | 17 August 2026 | Packaging only - the server is identical to 0.20.1. It exists because the |
| [v0.20.1](https://github.com/BRF-Tech/filex/releases/tag/v0.20.1) | 17 August 2026 | setting is documented as "the address to advertise for passive connections", |
| [v0.20.0](https://github.com/BRF-Tech/filex/releases/tag/v0.20.0) | 17 August 2026 | filex is now reachable without a browser. It could already use S3, SFTP, FTP and WebDAV as storages; now those clients can point at filex itself - as an S3 endpoint, an SFTP server, an FTPS server and an NFSv3 export, alongside… |
| [v0.19.0](https://github.com/BRF-Tech/filex/releases/tag/v0.19.0) | 14 August 2026 | The desktop app gets a language setting - System, English or Türkçe - where before it followed the operating system and offered nothing to choose. |
| [v0.18.2](https://github.com/BRF-Tech/filex/releases/tag/v0.18.2) | 14 August 2026 | The Windows app installs per-user now, and that is what makes the quiet update in 0.18.1 real: an app under C:Program Files needs administrator rights to replace its own files, so every background update ended in a UAC prompt -… |
| [v0.18.1](https://github.com/BRF-Tech/filex/releases/tag/v0.18.1) | 14 August 2026 | The desktop app updates itself the way it always should have. Downloading was quiet and quitting installed silently, but the tray entry and the Settings button ran the installer with its wizard - so the one visible path through… |
| [v0.18.0](https://github.com/BRF-Tech/filex/releases/tag/v0.18.0) | 14 August 2026 | Share links keep their word, and you get a face. A link capped at three downloads could hand out four: the cap was checked against a counter that was only bumped after the bytes had left, so any request that started while an… |
| [v0.17.1](https://github.com/BRF-Tech/filex/releases/tag/v0.17.1) | 12 August 2026 | A packaging fix, and the first release whose tag matches what ships. The desktop package could be built without the updater inside it: in a pnpm workspace the dependency is a symlink pointing outside the app directory and… |
| [v0.17.0](https://github.com/BRF-Tech/filex/releases/tag/v0.17.0) | 12 August 2026 | The desktop app keeps itself up to date. It checks a static feed on filex.sh (not GitHub - that mirror is private and the provider would need a token inside the app), downloads quietly, and installs when you quit, because an… |
| [v0.16.3](https://github.com/BRF-Tech/filex/releases/tag/v0.16.3) | 12 August 2026 | The tab strip, fixed properly. It was permanent in the desktop app and came and went on the web, because 0.16.0 gave the two surfaces different defaults - this package exists so they are one product, so the default is now the… |
| [v0.16.2](https://github.com/BRF-Tech/filex/releases/tag/v0.16.2) | 12 August 2026 | Two things a share link got wrong. It changed language when you entered its PIN - the gate was English, the page behind it Turkish, and the screen in between managed both at once. |
| [v0.16.1](https://github.com/BRF-Tech/filex/releases/tag/v0.16.1) | 12 August 2026 | Follow-up to 0.16.0: a shared folder's gallery tiles are now rendered when the link is created rather than when the first visitor arrives, so the first open is fast too - which is the open that matters, since whoever creates a… |
| [v0.16.0](https://github.com/BRF-Tech/filex/releases/tag/v0.16.0) | 12 August 2026 | Two things a shared folder was doing the slow way. Its gallery tiles were the original photos - the page asked for a thumbnail and the server streamed the whole file - so a folder of a few dozen photos shipped tens of megabytes… |
| [v0.15.1](https://github.com/BRF-Tech/filex/releases/tag/v0.15.1) | 12 August 2026 | The desktop app's account rail had its two identities the wrong way round. Each row of that rail is a server - a tenant - so it now carries that server's own Branding logo, which is a better label than initials taken from an… |
| [v0.15.0](https://github.com/BRF-Tech/filex/releases/tag/v0.15.0) | 12 August 2026 | Mostly the desktop app, and one thing that was writing to your operating system. "Start when I sign in" registered whichever executable happened to be running the app - which, for anyone who had ever run it from source, was a… |
| [v0.14.0](https://github.com/BRF-Tech/filex/releases/tag/v0.14.0) | 10 August 2026 | The desktop app can reach its own server again. Opening any office document showed "Config fetch 401", starred files and recently-opened were silently empty, and "Open in new tab" did nothing at all - one cause under the first… |
| [v0.13.4](https://github.com/BRF-Tech/filex/releases/tag/v0.13.4) | 10 August 2026 | A fix for a disk that fills up on its own. Uploads larger than 32 MiB are buffered to a temporary file, and those files were never removed - every request answered normally while the disk quietly drained (29 GB in two hours on a… |
| [v0.13.3](https://github.com/BRF-Tech/filex/releases/tag/v0.13.3) | 7 August 2026 | The share button now appears in the desktop app. The explorer has always had one, but it was gated on the Web Share API, which Electron does not ship - so rather than build a second share UI, the app puts a native handler behind… |
| [v0.13.2](https://github.com/BRF-Tech/filex/releases/tag/v0.13.2) | 7 August 2026 | Sixteen components were rendering as raw, unstyled HTML in every embedded surface - the share dialog, the convert dialog, the presence bar and nine file viewers. |
| [v0.13.1](https://github.com/BRF-Tech/filex/releases/tag/v0.13.1) | 7 August 2026 | The explorer's onboarding tour sat on top of the desktop app's Settings panel. The tour attaches to `<body>`, so hiding the explorer left it exactly where it was. |
| [v0.13.0](https://github.com/BRF-Tech/filex/releases/tag/v0.13.0) | 7 August 2026 | The desktop app is a file manager, not an admin console. Signing in used to land you on the server's dashboard because the shell embedded the whole admin SPA; it now shows the file explorer, an account rail down the left, and a… |
| [v0.12.0](https://github.com/BRF-Tech/filex/releases/tag/v0.12.0) | 7 August 2026 | Selective folder sync. A folder on your computer and a folder on a filex server are kept in step in both directions, in the background. |
| [v0.11.0](https://github.com/BRF-Tech/filex/releases/tag/v0.11.0) | 7 August 2026 | The desktop app, for Windows and Linux. It runs the same web UI this repo already ships, and sign-in happens in your browser - the app opens the server's own login page and waits, so installs behind an identity provider (OIDC,… |
| [v0.10.2](https://github.com/BRF-Tech/filex/releases/tag/v0.10.2) | 6 August 2026 | Completes the guard added in 0.10.1: a sweep found four more places that could still write a file onto a folder - archive extraction and creation, the OnlyOffice save-back, and version restore - plus replication, where a… |
| [v0.10.0](https://github.com/BRF-Tech/filex/releases/tag/v0.10.0) | 6 August 2026 | Two explorer changes reported by a deployment whose users mount WebDAV from macOS. Dot-prefixed files can now be shown or hidden and are hidden by default (a Mac leaves `.DS_Store` and `._name` litter in every folder it opens),… |
| [v0.9.0](https://github.com/BRF-Tech/filex/releases/tag/v0.9.0) | 6 August 2026 | Closes the ten items a multi-tenant deployment filed against v0.8.0. The important one is a security fix: a tenant admin could reach every other tenant's storages over WebDAV, because `/dav` does its own Basic authentication and… |
| [v0.8.0](https://github.com/BRF-Tech/filex/releases/tag/v0.8.0) | 29 July 2026 | filex now knows which releases exist, and can install them. What it does is decided by which part of the version moved: a patch applies itself when the policy allows, a minor is announced and applied with one click, a major is… |
| [v0.7.6](https://github.com/BRF-Tech/filex/releases/tag/v0.7.6) | 29 July 2026 | Denials on the AI/MCP surface answer `403` instead of `500`. A `5xx` reads as "server glitch, retry", so agents and HTTP clients were retrying requests that could never succeed while the real cause - a path outside the token's… |
| [v0.7.5](https://github.com/BRF-Tech/filex/releases/tag/v0.7.5) | 19 July 2026 | An internal refactor with no behaviour change: the storage-scoped path hash had been copy-pasted across nine call sites, so the same file could map to different rows if any copy drifted. |
| [v0.7.4](https://github.com/BRF-Tech/filex/releases/tag/v0.7.4) | 18 July 2026 | Two explorer fixes: the trash bin now appears in the secondary pane of split view (the two panes were offset by a row), and tall listings scroll inside their pane instead of scrolling the whole page. |
| [v0.7.3](https://github.com/BRF-Tech/filex/releases/tag/v0.7.3) | 18 July 2026 | Split view's right-click menu now matches the main panel exactly - it was a shorter, separate list missing rename, delete, share, convert and tags. |
| [v0.7.2](https://github.com/BRF-Tech/filex/releases/tag/v0.7.2) | 18 July 2026 | Split-view polish: the main panel's breadcrumb no longer spans the full width, and right-clicking a row in the secondary pane opens a real menu instead of only selecting the row. |
| [v0.7.1](https://github.com/BRF-Tech/filex/releases/tag/v0.7.1) | 18 July 2026 | A round of layout and accessibility fixes for embedders. The explorer no longer overflows its host by 2px (the outer scrollbar that produced in embeds is gone), the toolbar folds overflowing actions into a `⋯` menu instead of… |
| [v0.7.0](https://github.com/BRF-Tech/filex/releases/tag/v0.7.0) | 17 July 2026 | Three additions. **Branding** - a settings-driven identity (name, logo, accent, footer) for the public share, PIN, file-drop and folder-browse pages plus the admin login, with per-tenant overrides. |
| [v0.6.0](https://github.com/BRF-Tech/filex/releases/tag/v0.6.0) | 17 July 2026 | Tabs and split view. Open several locations as tabs, split the active tab into two panes that navigate independently, and drag files between them to move (same storage) or copy (across storages). |
| [v0.5.0](https://github.com/BRF-Tech/filex/releases/tag/v0.5.0) | 17 July 2026 | A large interface release: eight built-in themes with independent light and dark variants, fully rebindable keyboard shortcuts, Quick Look (peek the selected file with Space), an operations centre that collects uploads and… |
| [v0.4.2](https://github.com/BRF-Tech/filex/releases/tag/v0.4.2) | 17 July 2026 | Cleanup release. Moving a folder to trash no longer wedges storage sync (a trashed folder's leftovers could block sync from ever re-creating those names), `versions.keep_n` above 20 works instead of being silently capped, and… |
| [v0.4.1](https://github.com/BRF-Tech/filex/releases/tag/v0.4.1) | 17 July 2026 | Packaging and documentation. Ready-to-submit app-store manifests for Umbrel, CasaOS, Runtipi, Unraid and Portainer, a refreshed Helm chart, and this documentation site. |
| [v0.4.0](https://github.com/BRF-Tech/filex/releases/tag/v0.4.0) | 17 July 2026 | An inspector panel (press `i`) with metadata, version history, effective permissions and share links for the selected item. |
| [v0.3.0](https://github.com/BRF-Tech/filex/releases/tag/v0.3.0) | 17 July 2026 | Connectivity release. A WebDAV server so you can mount filex as a network drive from Windows, Finder, rclone or davfs2 with full RBAC enforcement; a `filex client` CLI against any remote filex; and multiple webhook targets with… |
| [v0.2.0](https://github.com/BRF-Tech/filex/releases/tag/v0.2.0) | 17 July 2026 | Content search. filex now indexes what is inside your files - text, source code, CSV/JSON/YAML, PDF text layers and Office documents - extracted asynchronously into an embedded index, with highlighted snippets in the results. |
| [v0.1.84](https://github.com/BRF-Tech/filex/releases/tag/v0.1.84) | 17 July 2026 | A design pass over the explorer: a command palette (`Ctrl/Cmd+K`), a shortcuts sheet sourced from one registry so it cannot drift, sortable and date-grouped list columns, a density toggle, an undo snackbar for rename/move/trash,… |
| [v0.1.83](https://github.com/BRF-Tech/filex/releases/tag/v0.1.83) | 16 July 2026 | screens, mobile touch): three compounding layout issues fixed. The |
| [v0.1.82](https://github.com/BRF-Tech/filex/releases/tag/v0.1.82) | 10 July 2026 | read-only and no-preview labels) and the presence-bar toggle tooltip now |
| [v0.1.81](https://github.com/BRF-Tech/filex/releases/tag/v0.1.81) | 9 July 2026 | list of usernames (first = default); the audit log, shares (`created_via`) |
| [v0.1.80](https://github.com/BRF-Tech/filex/releases/tag/v0.1.80) | 9 July 2026 | as API calls (bearer/proxy) and rendered from blob object-URLs, so embedded |
| [v0.1.79](https://github.com/BRF-Tech/filex/releases/tag/v0.1.79) | 9 July 2026 | stamp `X-Filex-Presence-Name` (RFC 2047) + `X-Filex-Presence-Key`, spoofing |
| [v0.1.78](https://github.com/BRF-Tech/filex/releases/tag/v0.1.78) | 8 July 2026 | Ws - Resolve embedded confined subscribes to the absolute room + per-client frame paths. |
| [v0.1.77](https://github.com/BRF-Tech/filex/releases/tag/v0.1.77) | 8 July 2026 | Ws - Authorize ticketed subscribes as the ticket's user (RBAC) |
| [v0.1.76](https://github.com/BRF-Tech/filex/releases/tag/v0.1.76) | 8 July 2026 | Ws - Allow ticket-only (embedded/cross-origin) WebSocket connections. |
| [v0.1.75](https://github.com/BRF-Tech/filex/releases/tag/v0.1.75) | 8 July 2026 | Realtime - Embed WS live-collab in the core (ticket auth + polling fallback) |
| [v0.1.74](https://github.com/BRF-Tech/filex/releases/tag/v0.1.74) | 8 July 2026 | updates in the core component (native UI *and* embedded contexts via |
| [v0.1.73](https://github.com/BRF-Tech/filex/releases/tag/v0.1.73) | 7 July 2026 | Share - Add GET /api/files/share list endpoint so the modal lists existing links. |
| [v0.1.72](https://github.com/BRF-Tech/filex/releases/tag/v0.1.72) | 7 July 2026 | Share - Native "Paylaş" (Web Share API) button under the mail row. |
| [v0.1.71](https://github.com/BRF-Tech/filex/releases/tag/v0.1.71) | 7 July 2026 | Explorer - 'folder not found' for dead deep links - phantom prefixes 404, denied dirs render as not-found. |
| [v0.1.70](https://github.com/BRF-Tech/filex/releases/tag/v0.1.70) | 7 July 2026 | Web - Don't double the explorer hash in the login redirect. |
| [v0.1.69](https://github.com/BRF-Tech/filex/releases/tag/v0.1.69) | 6 July 2026 | pasting a link opens that folder, login preserves the hash. |
| [v0.1.68](https://github.com/BRF-Tech/filex/releases/tag/v0.1.68) | 6 July 2026 | redirects.** Measured live (nginx `$upstream_http_set_cookie` vs the |
| [v0.1.67](https://github.com/BRF-Tech/filex/releases/tag/v0.1.67) | 5 July 2026 | Previously the session cookie never set `Secure`, and the OIDC state cookie |
| [v0.1.66](https://github.com/BRF-Tech/filex/releases/tag/v0.1.66) | 5 July 2026 | successful (or failed) IdP round-trip the callback bounced the user to |
| [v0.1.65](https://github.com/BRF-Tech/filex/releases/tag/v0.1.65) | 5 July 2026 | were already cross-built for arm64 (goreleaser), but the container images |
| [v0.1.64](https://github.com/BRF-Tech/filex/releases/tag/v0.1.64) | 5 July 2026 | `adminIDFiltersIn` type and two files had drifted from gofmt, which kept |
| [v0.1.63](https://github.com/BRF-Tech/filex/releases/tag/v0.1.63) | 5 July 2026 | flag on and `oidc` among the auth drivers, the login page starts the OIDC |
| [v0.1.62](https://github.com/BRF-Tech/filex/releases/tag/v0.1.62) | 5 July 2026 | A real zero renders as `0 B` instead of `-`, and rows without a backend |
| [v0.1.61](https://github.com/BRF-Tech/filex/releases/tag/v0.1.61) | 5 July 2026 | tenants: a *provider* = an auth realm (OIDC or local) bound to a host and |
| [v0.1.60](https://github.com/BRF-Tech/filex/releases/tag/v0.1.60) | 5 July 2026 | "last activity" date added in 0.1.59 is derived from descendant file mtimes; |
| [v0.1.59](https://github.com/BRF-Tech/filex/releases/tag/v0.1.59) | 5 July 2026 | added in 0.1.58, each folder's row reports a "last activity" date - the |
| [v0.1.58](https://github.com/BRF-Tech/filex/releases/tag/v0.1.58) | 4 July 2026 | size (the sum of its descendant files). Sizes are computed once at the end of |
| [v0.1.57](https://github.com/BRF-Tech/filex/releases/tag/v0.1.57) | 4 July 2026 | Storage - Connect any external storage from env (sftp/webdav/ftp/s3) + fix JSON port. |

---

<small>Last refreshed 2026-12-27 from 188 published releases.</small>
