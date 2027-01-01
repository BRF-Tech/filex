<div align="center">

<img src="docs/logo.png" alt="filex logo" width="96">

# filex

**Self-hosted file manager & sharing with a web UI, in one Go binary - open-source alternative to Nextcloud, Dropbox and Google Drive.**<br>
Web-based file browser for local, S3, SFTP, WebDAV, FTP and SMB storage: private cloud served as S3, SFTP, NFS, WebDAV.<br>
SSO/LDAP, multi-tenant, encrypted folders, embeddable web component, desktop app, MCP server.

[![Try the live demo](https://img.shields.io/badge/Try_the_live_demo-f59e0b?style=for-the-badge)](https://demo.filex.sh)
[![Quick start](https://img.shields.io/badge/Quick_start-2f6ceb?style=for-the-badge)](#quick-start)
[![Documentation](https://img.shields.io/badge/Documentation-374151?style=for-the-badge)](https://docs.filex.sh)

[![Release](https://img.shields.io/github/v/release/BRF-Tech/filex?color=2f6ceb)](https://github.com/BRF-Tech/filex/releases)
[![License: MIT](https://img.shields.io/github/license/BRF-Tech/filex?color=22c55e)](LICENSE)
[![BRF-Tech/filex MCP server](https://glama.ai/mcp/servers/BRF-Tech/filex/badges/score.svg)](https://glama.ai/mcp/servers/BRF-Tech/filex)

**English** · [Türkçe](README.tr.md) · [Deutsch](README.de.md) · [Español](README.es.md) · [Français](README.fr.md) · [简体中文](README.zh-CN.md)

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://filex.sh/shots/explorer-grid-dark.8dddcb062978.png">
  <img src="https://filex.sh/shots/explorer-grid-light.098656cbc122.png" alt="filex explorer - thumbnail grid" width="900">
</picture>

</div>

<table>
<tr>
<td width="50%" valign="top">

**🗂️ Every storage, one tree**

Mount what you already have side by side, and copy or cut in one storage and paste in another. Point `rclone`, `restic`, WinSCP or FileZilla at the same tree.

[Storage and protocols →](#storage-and-protocols)

</td>
<td width="50%" valign="top">

**🔗 Share and protect**

Links with a PIN, an expiry and a download limit. Trash, version history, a way back to an earlier moment, and end-to-end encrypted folders that open anywhere.

[Sharing and protection →](#sharing-and-protection)

</td>
</tr>
<tr>
<td width="50%" valign="top">

**🔑 Your accounts, your roles**

OIDC, LDAP / Active Directory or the Windows and Linux accounts of the server. Roles, groups, multi-tenant.

[People and access →](#people-and-access)

</td>
<td width="50%" valign="top">

**💻 A desktop app with live folder sync**

Windows, Linux and macOS (Apple Silicon): an edit on either side arrives in about a second, and you can go on working while the server is away. On Windows, a storage can show in File Explorer with every file listed and downloaded when you open it.

[Desktop app & CLI →](#desktop-app--cli)

</td>
</tr>
<tr>
<td width="50%" valign="top">

**🧩 Embeds in your product**

The same UI as a Vue 3 component, a React component and a `<filex-explorer>` web component.

[Embed in your app →](#embed-in-your-app)

</td>
<td width="50%" valign="top">

**🤖 Apps and AI agents**

Sandboxed apps - e-Signature, Convert, a video player, draw.io - a built-in MCP server an agent can drive, and an AI assistant in the explorer that can run fully local.

[Apps →](#apps) · [AI agents / MCP →](#ai-agents--mcp)

</td>
</tr>
</table>

<p align="center"><a href="#why-filex">Why filex</a> · <a href="#coming-from-nextcloud-dropbox-or-google-drive">Coming from another tool</a> · <a href="#self-host-with-compose-or-helm">Self-host</a> · <a href="#features">Features</a></p>

<br>

# Quick start

> [!TIP]
> **Look before you install:** [demo.filex.sh](https://demo.filex.sh) - sign in with
> `demo@demo.com` / `demo` (admin role, sandbox resets nightly).

Run your own, from the folder you want to serve:

```bash
docker run -p 5212:5212 \
  -e FILEX_DEFAULT_STORAGE_DRIVER=local -e FILEX_DEFAULT_STORAGE_PATH=/srv/files \
  -v filex-data:/data -v "$PWD:/srv/files" \
  ghcr.io/brf-tech/filex:latest
```

Open http://localhost:5212/admin - the first run prints admin credentials and embed
instructions to the console. That URL is the operator's; the people you give accounts to
get **http://localhost:5212/drive**, the same file manager without the panel around it.
For Word, Excel and PowerPoint, install the [office editor app](#apps) from
*Admin → Apps and plugins → Apps*: it edits them in the browser and needs no other container.

<details>
<summary><b>What that command mounts, and which user it runs as</b></summary>

That serves **the folder you ran it in** - open the UI and your files are already
there. `/data` is filex's own directory (SQLite database, search index, thumbnail cache),
which is why it is a named volume and not the folder you drop files into; the two are
separate on purpose. Point `$PWD` somewhere else, or add more storages from the admin
panel later - a bucket with several top-level folders can be mounted as one storage
per folder in one go (*Storages → Add storage → Mount several folders at once*).

The container runs as **root** by default, so what it writes into `/data` is root-owned;
set `PUID`/`PGID` to run it as yourself
([docs/DOCKER.md](docs/DOCKER.md#which-user-the-container-runs-as)).

</details>

<details>
<summary><b>No Docker? Run the binary</b></summary>

Download the archive for your platform from the
[latest release](https://github.com/BRF-Tech/filex/releases/latest), extract it and run the
binary ([docs/INSTALLATION.md](docs/INSTALLATION.md#binary)):

```bash
# Download from https://github.com/BRF-Tech/filex/releases
./filex serve
```

```
═══════════════════════════════════════════════════════════════
  filex · self-hosted file manager
═══════════════════════════════════════════════════════════════
  Listening on:   http://0.0.0.0:5212
  Admin UI:       http://0.0.0.0:5212/admin
  Files UI:       http://0.0.0.0:5212/drive
  Embed JS:       http://0.0.0.0:5212/embed.js

  First run detected. Initial admin user created:
    Email:    admin@local
    Password: <printed once>
  Saved to:  ~/.filex/.first-run.txt (mode 0600, shown ONCE)
  Change at: /admin/dashboard?settings=1
═══════════════════════════════════════════════════════════════
```

</details>

For a real deployment there are Compose stacks and a Helm chart:
[Self-host with Compose or Helm](#self-host-with-compose-or-helm). The image is on
[GitHub Packages](https://github.com/BRF-Tech/filex/pkgs/container/filex).

<br>

# Why filex

Most self-hosted file managers are either **too small** (a directory listing with uploads)
or **too big** (a groupware suite you deploy for the file tab). filex aims at the gap. The
tour below has eight parts, each with its screenshots folded under it. Every feature in
full, with its limits and the guide that documents it, is in [docs/FEATURES.md](docs/FEATURES.md).

<br>

## The explorer

**A file manager people already know how to use.**

- A navigation panel with **Home · My files · Shared with me · My shares · Recent · Starred ·
  Drafts · Trash**; list, grid and gallery views; tabs, tags, folder colors and icons, and a
  ⌘K palette. Recent can be turned off in your settings.
  Hold a dragged item over a folder and it opens, so one drag goes several
  folders deep; in a Chromium browser (Chrome, Edge), drag a folder or a selection to your
  desktop and it arrives as one ZIP.
- Search names and the text inside files - scanned PDFs too, with optional OCR - and
  [save a search](docs/SEARCH.md#saved-searches) to your account: it waits in the navigation
  panel on every device and shows what matches when you open it.
- Presence avatars and file changes arrive live, over WebSocket, and several people can
  [write one text at once](docs/E2E-OFFICE.md#texts) in the built-in editor.
- An app the administrator adds or updates is in the menus of every open page within seconds, and a page
  that was open while filex was updated [says so](docs/UPDATES.md#pages-that-are-open-during-an-update)
  and offers a reload; nothing reloads by itself.
- [Rules](docs/RULES.md) do the tidying: when a file arrives, or on a schedule, tag it, copy it,
  move it, put it in the trash or tell you.
- An upload, or a copy between two storages, says how fast it goes and how long is left, and
  a copy or move between storages can be paused, resumed or retried from the operations
  center. A video the browser cannot play says so and offers the app that plays it.
- Compose a theme in your own colors and make it the default: the sign-in page and every
  public link use it too, and a phone installs the web app under your instance's name and logo.
- English and Turkish are built in, other languages install as packs, and the interface turns
  right to left for the languages that read that way.

Every explorer feature in full: [docs/FEATURES.md → The explorer](docs/FEATURES.md#the-explorer).

<p align="center"><img src="https://filex.sh/shots/driveshell/driveshell-hero-1440.ad7477ce5a5e.png" alt="The filex shell" width="860"></p>

<details>
<summary><b>Screenshots of the explorer</b> - the shell, search, navigation, tags, folder colors, the trash, the bell, themes, symlinks, CSV in ONLYOFFICE</summary>

<table>
<tr>
<td width="50%" valign="top">

![The filex shell](https://filex.sh/shots/driveshell/driveshell-hero-1440.ad7477ce5a5e.png)

<sub>The shell - what everybody lands on</sub>

</td>
<td width="50%" valign="top">

![Searching a folder](https://filex.sh/shots/driveshell/driveshell-search-1440.8ff931d424d8.png)

<sub>Searching this folder; `⌘K` / `Ctrl K` hands the query to the palette</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Navigation panel](https://filex.sh/shots/sidenav/sidenav-expanded-1440.bb13987c6fab.png)

<sub>Navigation panel - Home, Shared with me, My shares, Recent, Starred, Trash, and the storages you can reach</sub>

</td>
<td width="50%" valign="top">

![Collapsed to a rail](https://filex.sh/shots/sidenav/sidenav-rail-1440.9269e026d29a.png)

<sub>Collapsed to the icon rail</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Personal and team tags](https://filex.sh/shots/tags/tags-kinds-1440.60808c86b8b0.png)

<sub>Tags - your own, or your team's; a tag opens every file carrying it, from every folder they live in</sub>

</td>
<td width="50%" valign="top">

![The trash view](https://filex.sh/shots/sidenav/view-trash-1440.85502b44ac24.png)

<sub>Trash - what was deleted, where it came from, and how long is left before it goes</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Folders in their own colors and emblems](https://filex.sh/shots/folderlooks/looks-grid-1440.0a842037fa0b.png)

<sub>Folder colors and emblems - yours alone or the team's, kept by filex and drawn the same in every view ([Folder appearance](docs/thumbnails.md#for-the-person))</sub>

</td>
<td width="50%" valign="top">

![Choosing a folder's color and emblem](https://filex.sh/shots/folderlooks/look-dialog-1440.126e64eb27c7.png)

<sub>…set from the folder's right-click menu, through an app holding `folders:look`</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![The bell with its unread badge, open](https://filex.sh/shots/signing/bell-badge-1440.930526e7a58d.png)

<sub>The bell - the unread count on it, every row going where it says</sub>

</td>
<td width="50%" valign="top">

![The full notification list over the explorer](https://filex.sh/shots/signing/notifications-list-1440.08b49b0974cb.png)

<sub>All of your notifications, inside the explorer - for everybody, not only administrators</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![The theme editor](https://filex.sh/shots/appearance/theme-editor-1440.17a6141efb1e.png)

<sub>Appearance - compose a theme in your own colors, previewed as you type</sub>

</td>
<td width="50%" valign="top">

![The explorer wearing the operator's theme](https://filex.sh/shots/appearance/themed-explorer-1440.e393c1ca900b.png)

<sub>Made the default, it is what everybody's explorer wears…</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![The sign-in page wearing the operator's theme](https://filex.sh/shots/appearance/themed-signin-1440.7f72dd2c2bf3.png)

<sub>…and the sign-in page, before anybody has signed in</sub>

</td>
<td width="50%" valign="top">

![A symlink that leaves the storage, badged](https://filex.sh/shots/symlinks/symlink-badge-1440.0a5d59ef0b6a.png)

<sub>A symlink filex will not follow says so - in the listing, and in words in its details</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![A semicolon CSV open in ONLYOFFICE's spreadsheet](https://filex.sh/shots/csvoffice/csv-view-1440.83237ba55d3d.png)

<sub>A `.csv` opens in ONLYOFFICE's spreadsheet when one is connected - a look first, and no delimiter dialog: the file's own separator is passed along ([CSV files](docs/ONLYOFFICE.md#csv-files))</sub>

</td>
<td width="50%" valign="top">

![The CSV in ONLYOFFICE's editor, with the note on what a save keeps](https://filex.sh/shots/csvoffice/csv-edit-1440.4efc379a293d.png)

<sub>…and its editor, which says what a save as CSV keeps; the file goes back as the same kind of CSV, and the cells nobody changed keep their text - `007` stays `007` ([cells nobody changed](docs/ONLYOFFICE.md#cells-nobody-changed-keep-their-text))</sub>

</td>
</tr>
</table>

</details>

<br>

## Storage and protocols

**Every storage in one tree, and that tree reachable from anything.**

- Mount local disks, S3, FTP, SFTP, WebDAV and SMB/NAS shares side by side, and copy or cut
  in one and paste in another; for a storage filex does not ship, install a plugin from the
  admin panel or from an app store's link.
- A file written behind filex's back shows up: a local folder is watched live, so what the
  NAS's share or another app writes there is listed when its folder is opened, not at the next
  scan, and when the disk is on another machine, [filex-watch](docs/FILEX-WATCH.md) runs there
  and reports the folders that change in seconds.
- Reach the same tree as **S3**, **SFTP**, **FTPS**, **NFSv3** and **WebDAV**: point `rclone`,
  `restic`, `aws s3`, WinSCP or FileZilla at it. The same filex permissions (per person, group
  and folder), trash, version history and quota apply as in the web UI, and a document Excel or
  Word saves there by replacing it keeps its history; the POSIX bits and ACLs on the disk are
  not mapped to filex users. An API key limited to one folder keeps a client - a backup tool,
  an emulator's save sync - in that folder on every one of them, and an S3 key can show that
  folder as its whole bucket under a bucket name of its own, for an application that expects a
  bucket of its own.
- `filex mount` attaches a remote server over ordinary HTTPS: a folder on Linux and
  macOS, a drive letter on Windows, with [nothing to install](docs/CLI.md#how-the-drive-is-attached). Opening a file always opens the server's
  current version, a document somebody has open there says
  [who is editing it](docs/CLI.md#who-is-editing-a-document), and a save that meets somebody
  else's newer one [keeps both](docs/CLI.md#files-other-people-work-on), from Word and Excel too.
  An end-to-end encrypted folder [opens there with its password](docs/CLI.md#encrypted-folders-on-the-drive)
  and is decrypted on your computer only. You can always see
  [what has not reached the server yet](docs/CLI.md#is-everything-on-the-server), and what a crash
  interrupted can be brought back.

Every storage and protocol feature in full: [docs/FEATURES.md → Storage and protocols](docs/FEATURES.md#storage-and-protocols).

<p align="center"><img src="https://filex.sh/shots/sidenav/connect-1440.8f57047b82c6.png" alt="Connections: the guides" width="860"></p>

<details>
<summary><b>Screenshots of storage and protocols</b> - the connection guides, API keys, a storage plugin and filex-watch</summary>

<table>
<tr>
<td width="50%" valign="top">

![Connections: the guides](https://filex.sh/shots/sidenav/connect-1440.8f57047b82c6.png)

<sub>Connections - the guides, built from *your* deployment</sub>

</td>
<td width="50%" valign="top">

![API keys](https://filex.sh/shots/sidenav/apikeys-minted-1440.fbc7e5d2cb3d.png)

<sub>API keys - mint your own, in the explorer or in an embed (a person's session or token; an embed proxied with one shared *app* token does not get this entry)</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Connection guide](https://filex.sh/shots/connections-guide.d71cdf7bf5a3.png)

<sub>Reaching filex from anything - S3, SFTP, FTPS, NFS, WebDAV. Every command is built from *your* deployment</sub>

</td>
<td width="50%" valign="top">

![Plugins](https://filex.sh/shots/admin-plugins.af62d02c5c93.png)

<sub>A storage filex does not ship - installed as a plugin on **Apps and plugins → Storage plugins**, describing its own config form</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![The filex-watch card on a storage's page: a key shown once and the commands that install the agent](https://filex.sh/shots/filexwatch/filex-watch-key-1440.7fd8502b6fb0.png)

<sub>filex-watch - a key for the machine that owns a storage's disk, shown once, with the commands that install the agent on Linux, Docker, Windows or macOS</sub>

</td>
<td width="50%" valign="top">

![The filex-watch card with the agent heard: its version, host, folder and last report](https://filex.sh/shots/filexwatch/filex-watch-1440.f9ca423e395c.png)

<sub>The same card once the agent reports: what each machine's agent last said, and when</sub>

</td>
</tr>
</table>

</details>

<br>

## Sharing and protection

**Share with a link you can limit and revoke. Take back a wrong delete or a wrong overwrite.**

- Public links with a PIN, an expiry, a download limit and, if you ask for it, a notification at
  the first download, file requests for what should come in, and **uploaders**: a key for
  ShareX, curl or a script that drops files into one folder and answers each with a link.
  **My shares** lists every link you created, to copy or revoke.
- Share a folder with a person or a group and it appears under their **Shared with me**, or
  give them a whole storage from its **Access** section, on every protocol at once; the
  access follows the folder when it is renamed, moved or deleted. This needs **Per-item
  access control (RBAC)** on that storage: a new storage starts with it on,
  and one made by an earlier version keeps what it had.
- Deletes are reversible and writes keep snapshots, both inside the storage you already
  mounted. For [30 days](docs/TRASH-VERSIONING.md#the-protection-period) nothing deleted or
  overwritten goes for good, whoever empties the trash, and an administrator can put a folder or
  a whole storage [back to an earlier moment](docs/ADMIN-PANEL.md#rewind).
- Every file has a [SHA-256](docs/UPLOADS.md#checksums), recorded as it is written, and an upload
  that arrives damaged is refused before it replaces anything.
- End-to-end encrypted folders: encrypted on your own device, and the server never receives a
  key. They open in the browser, in the desktop app and as a drive on Windows, macOS and Linux,
  and several people can write one text there together.
  An app you allow edits such a file in your browser, which decrypts it for the app and
  encrypts what it saves. Optional ClamAV scanning of every file written, and an optional
  [check for files damaged on the disk](docs/PROTECTION.md#damaged-file-check).

Every sharing and protection feature in full: [docs/FEATURES.md → Sharing and protection](docs/FEATURES.md#sharing-and-protection).

<p align="center"><img src="https://filex.sh/shots/public-share.10cfbdafd520.png" alt="A public share link, as its recipient sees it" width="860"></p>

<details>
<summary><b>Screenshots of sharing and protection</b> - the Share dialog, what the recipient sees, My shares, who may encrypt, uploaders, mail and page templates, the file activity log</summary>

<table>
<tr>
<td width="50%" valign="top">

![Share modal](https://filex.sh/shots/share-modal.349e1a30a245.png)

<sub>Sharing - PIN, expiry, download limit, one-line `curl`</sub>

</td>
<td width="50%" valign="top">

![Markdown viewer](https://filex.sh/shots/viewer-markdown.1789ecdcfbc5.png)

<sub>Markdown viewer</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![A public share link, as its recipient sees it](https://filex.sh/shots/public-share.10cfbdafd520.png)

<sub>…and what the person at the other end opens. filex has ONE outward-facing screen - a shared file, a folder, a file request, an app's signing page and the PIN in front of any of them are all this page, in your instance's name</sub>

</td>
<td width="50%" valign="top">

![My shares with a row's Actions menu open](https://filex.sh/shots/signing/my-shares-1440.6f8676cbb555.png)

<sub>My shares - the links you created, and their PINs when you need to pass one on</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Admin → Shares, a row's Actions menu open](https://filex.sh/shots/signing/admin-table-actions-1440.cec1aac285aa.png)

<sub>Every admin table - one pinned **Actions** menu per row, the same menu the explorer's ⋮ opens</sub>

</td>
<td width="50%" valign="top">

![Admin → Encryption: the approval policy and three requests waiting](https://filex.sh/shots/encryption/admin-encryption-1440.a43c1d87cf87.png)

<sub>Who may encrypt - off, administrators only, everyone whose role allows it, or after an administrator's approval; the requests waiting, with who asked and why ([who may encrypt](docs/E2E-ENCRYPTION.md#who-may-encrypt))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![The request for an encrypted folder, with its reason](https://filex.sh/shots/encryption/request-new-folder.e74894fba30f.png)

<sub>…and the person's side: the request the New folder dialog opens - one new encrypted folder, asked of an administrator with a reason</sub>

</td>
<td width="50%" valign="top">

![An uploader's key, shown once, with Download ShareX settings and the curl line](https://filex.sh/shots/uploaders/uploaders-key-dark-1440.7fa96222d424.png)

<sub>Uploaders - a key for ShareX, curl or a script, shown once: ShareX's settings file is made for you, and every upload answers with a public or a private link and a deletion link ([docs/UPLOADERS.md](docs/UPLOADERS.md))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Admin, Settings, Templates: the share mail's source in the code editor and the preview the server rendered](https://filex.sh/shots/templates/templates-editor-dark-1440.a99401e09de2.png)

<sub>Templates - every mail filex sends and every page a link opens is HTML and CSS you can rewrite, with a live preview and a test mail; a tenant's administrator rewrites their own tenant's, and an edited template runs in a sandbox and carries no script ([docs/TEMPLATES.md](docs/TEMPLATES.md))</sub>

</td>
<td width="50%" valign="top">

![Admin → File activity: a folder made, files created, renamed, downloaded through an API key, written over WebDAV and moved to the trash](https://filex.sh/shots/fileactivity/file-activity-1440.33abbcf7589c.png)

<sub>File activity - one row for every file created, changed, moved, deleted or downloaded and every access given or taken away, on every protocol, with who, the key or link it came through and from where; filtered, exported as CSV, and a tenant's administrator reads their tenant's rows ([docs/ADMIN-PANEL.md](docs/ADMIN-PANEL.md#file-activity))</sub>

</td>
</tr>
</table>

</details>

<br>

## People and access

**The accounts people already have, and one role each.**

- Sign in with a local password, OIDC, LDAP / Active Directory, an authenticating proxy, or
  the Windows or Linux account of the machine filex runs on. A new account starts with the
  role, groups, storage and quota you choose, or a folder of its own; sign-up on the sign-in page
  stays off until you open it, and then waits for your approval and an email confirmation.
- Everyone has one role - Administrator, User, Viewer or one of your own - built from named
  permissions. Groups carry folder access - up to a whole storage - and a role, can follow
  your directory's groups, and per-person exceptions beat the role.
- Guessing a password is slow: wrong passwords are counted per account and per address, on
  the web form, WebDAV, FTPS and SFTP alike; a bot check (Cloudflare Turnstile or reCAPTCHA)
  can guard the sign-in, a link's PIN and a file request's upload. You are told when a phone,
  a computer or an app connects to your account, and a new email address counts only once
  [its owner has confirmed it](docs/SSO.md#changing-an-email-address).
- Multi-tenant by design, behind one switch: each tenant has its own sign-in providers, its
  own domain and certificate and a [storage quota](docs/QUOTAS.md) for all its accounts
  together, gets its first administrator from its page on the panel, and runs itself -
  adding people only at the [email domains you allow](docs/TENANT-ADMIN.md#allowed-email-domains),
  if you list any, and giving the apps you install
  [settings of its own](docs/MULTI-TENANCY.md#apps-in-a-tenant), or switching one off.
  Switched off, no screen shows a tenant.

Every feature for people and access in full: [docs/FEATURES.md → People and access](docs/FEATURES.md#people-and-access).

<p align="center"><img src="https://filex.sh/shots/roles/roles-list-1440.fe63142e3a06.png" alt="Admin → Roles: the built-in roles and two custom ones" width="860"></p>

<details>
<summary><b>Screenshots of people and access</b> - roles, groups, sign-in security, a locked account, bot protection, the admin panel and its menu</summary>

<table>
<tr>
<td width="50%" valign="top">

![Admin → Roles: the built-in roles and two custom ones](https://filex.sh/shots/roles/roles-list-1440.fe63142e3a06.png)

<sub>Roles - Administrator, User, Viewer and roles of your own: who holds each, what it allows, where it differs by folder, its limits ([docs/PERMISSIONS.md](docs/PERMISSIONS.md))</sub>

</td>
<td width="50%" valign="top">

![Admin → Groups](https://filex.sh/shots/groups/groups-list-1440.c04ca9df0dbf.png)

<sub>Groups - named sets of people with folder access and a role; members by hand or kept in step with the groups a sign-in carries ([docs/GROUPS.md](docs/GROUPS.md))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Sharing a folder with a group](https://filex.sh/shots/groups/share-group-1440.31c2a81e1eeb.png)

<sub>Sharing a folder with a group, beside people - Owner is asked for in the dialog, not granted by a click</sub>

</td>
<td width="50%" valign="top">

![Admin → Sign-in limits](https://filex.sh/shots/loginsecurity/login-security-1440.8e9d41e73c2d.png)

<sub>Sign-in limits - the attempt limit and the addresses it never counts; trusted proxies, the locks and the sign-in trail follow on the same page ([sign-in attempt limits](docs/CONFIGURATION.md#sign-in-attempt-limits))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![The sign-in form on a locked account](https://filex.sh/shots/loginsecurity/login-locked-1440.ad22a15dc9ad.png)

<sub>…and what a locked account's sign-in form says, counting the lock down on its button</sub>

</td>
<td width="50%" valign="top">

![Admin dashboard](https://filex.sh/shots/admin-dashboard.6caabe593b68.png)

<sub>Admin panel</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Admin → Bot protection, in the dark theme](https://filex.sh/shots/botprotection/bot-protection-dark-1440.5db1e6c22926.png)

<sub>Bot protection - Cloudflare Turnstile or Google reCAPTCHA, its keys and the forms it guards; when the provider cannot be reached, the browser does a short proof of work instead ([docs/BOT-PROTECTION.md](docs/BOT-PROTECTION.md))</sub>

</td>
<td width="50%" valign="top">

![The sign-in form with the bot check above its button](https://filex.sh/shots/botprotection/login-captcha-dark-1440.96975b6129b8.png)

<sub>…and the sign-in form, the bot check above its button</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Demo landing](https://filex.sh/shots/demo-landing.f89a323f6452.png)

<sub>Demo landing</sub>

</td>
<td width="50%" valign="top">

![Admin → Users with the admin menu beside it: eight groups, People open](https://filex.sh/shots/adminmenu/people-1440.57a34d0a1f25.png)

<sub>The admin menu - every page in eight groups down the side, **Files**, **Storage**, **People**, **Security**, **Apps and connections**, **Look and messages**, **System** and **Activity and health**, with a search at its head; a phone gets the same menu in a drawer ([docs/ADMIN-PANEL.md](docs/ADMIN-PANEL.md))</sub>

</td>
</tr>
</table>

</details>

<br>

## Desktop app & CLI

**Folders on your computer stay in step with the server, live.**

- A Windows, Linux and macOS (Apple Silicon) app: the same explorer in a window, with several
  accounts or tenants side by side.
- Right-click a folder → **Keep on this computer** and it stays in step with the server in
  both directions, in about a second; **Sync this folder…** does the same into a folder you
  pick, and **Sync this file…** syncs a single file, such as a settings file, where it
  belongs. Everything else stays online-only in the window. When the server is away, the
  window [opens what this computer keeps](docs/DESKTOP.md#without-the-server), where you can
  add, rename, move and delete; it is sent when the server is back.
- On Windows, **Files On-Demand**: a storage shows in File Explorer with every file listed and
  none downloaded until you open it; *Always keep on this device* and *Free up space* work as
  they do for OneDrive ([how](docs/DESKTOP.md#files-on-demand-in-file-explorer-windows)). On all
  three systems the app can attach the server [as a drive](docs/DESKTOP.md#mounting-the-server-as-a-drive),
  and it shows what is still being uploaded.
- It signs in through your browser, so SSO and MFA behave as they do on the web, and it opens
  Office documents from your own disk in the editor your server runs - and any kind of file an
  app on one of your servers opens.
- **Send to filex** in your file manager's right-click menu uploads files and folders to the
  folder you choose ([where it is](docs/DESKTOP.md#send-to-filex-from-your-file-manager)).
- Headless machines get the same engine: `filex sync` and `filex client`.

**Install it** from the Microsoft Store (Windows 10/11) or the Snap Store (Ubuntu and
other Linux with snapd):

<p>
<a href="https://apps.microsoft.com/detail/9PKXDJLVZWXW"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/badges/ms-store-light.svg"><img src="docs/badges/ms-store-dark.svg" alt="Download from the Microsoft Store" height="52"></picture></a>&nbsp;&nbsp;&nbsp;
<a href="https://snapcraft.io/filex-app"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/badges/snap-store-white.svg"><img src="docs/badges/snap-store-black.svg" alt="Get it from the Snap Store" height="52"></picture></a>
</p>

or with a package manager:

```bash
brew install brf-tech/filex/filex-app       # macOS 13+ (Apple Silicon), Homebrew tap BRF-Tech/homebrew-filex
sudo snap install filex-app                 # the same snap as the badge above
winget install BRFTech.filex-app            # Windows 10/11, x64 and arm64: the installer from the release
```

**Android** - [filex for Android](https://github.com/BRF-Tech/filex-mobile) (beta): your server on your phone, with a fingerprint lock, offline files and Share to filex. Install with Obtainium or the APK. Versions after 0.2.0-beta.2 can sign in by scanning a code your filex shows (*User settings → Devices*).

<details>
<summary><b>More about installing it, and the CLI</b> - the Store build, winget, the release downloads, Linux, arm64, the client commands</summary>

The Store build (*filex File Manager*) is the one Windows copy that is code-signed -
Microsoft signs it - and the Store keeps it up to date. `winget install BRFTech.filex-app`
installs the Windows installer from the release instead, which then updates itself.
Installer, portable `.exe`, AppImage, `.deb`, `.rpm` and `.dmg` are attached to the
[latest release](https://github.com/BRF-Tech/filex/releases/latest) - not code-signed yet,
so expect a SmartScreen prompt from the Windows installer. Details:
[docs/DESKTOP.md](docs/DESKTOP.md). The CLI alone: `brew install brf-tech/filex/filex`,
or `winget install BRFTech.filex` on Windows ([docs/CLI.md](docs/CLI.md)).

On Linux the `.deb` and `.rpm` need nothing; on Ubuntu 23.10 and later an AppImage needs a
one-time AppArmor profile ([AppImage on recent Ubuntu](docs/DESKTOP.md#appimage-on-recent-ubuntu)),
and the Snap runs inside the snap's strict confinement
([The snap and the sandbox](docs/DESKTOP.md#the-snap-and-the-sandbox)). Every release builds
for arm64 too: the server, the images, and the desktop app on Linux, Windows on Arm and Apple
Silicon ([docs/INSTALLATION.md → ARM (arm64)](docs/INSTALLATION.md#arm-arm64)). Everything the
app does: [docs/FEATURES.md → Desktop app, phone and CLI](docs/FEATURES.md#desktop-app-phone-and-cli).

The same binary is also a client for servers, scripts and headless machines:

```bash
filex client login --url https://files.example.com
filex client upload build/report.pdf docs://ci-artifacts/
filex client mv docs://ci-artifacts/report.pdf archive://2026/   # across storages, waits for the job
filex client run convert convert docs://data/table.csv --param target=xlsx
filex client logout                                              # ends the session on the server too

filex sync add ~/Documents/work docs://work   # the engine the desktop app uses
filex sync run --watch 30s
```

See [docs/CLI.md](docs/CLI.md) and [docs/SYNC.md](docs/SYNC.md). For a server with a
self-signed certificate, `filex client login --insecure-skip-tls-verify` keeps the switch
with that one address, and the desktop app has it under **Advanced** at sign-in: not safe,
so trusting the certificate is the better way
([A server with a self-signed certificate](docs/CLI.md#a-server-with-a-self-signed-certificate)).
A server with no HTTPS at all is accepted, besides `localhost`, only at a private IPv4
address you type yourself (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, or the shared
`100.64.0.0/10` Tailscale uses), and only once you have read the warning and said yes:
plain HTTP encrypts neither your files nor your sign-in ([docs/DESKTOP.md → Signing in](docs/DESKTOP.md#signing-in)).

</details>

<br>

## Embed in your app

**A real file manager inside your own product.**

The same UI ships as a Vue 3 component, a React component and a framework-agnostic
`<filex-explorer>` web component, backed by your own filex server. A confined token locks it
to a per-tenant folder, and the backend enforces that, not the widget. The web component
takes two lines:

```html
<script type="module" src="https://cdn.jsdelivr.net/npm/@brftech/filex/dist/filex.js"></script>
<filex-explorer api-base="http://localhost:5212" sidenav connections ui-profile="simple"></filex-explorer>
```

<p align="center"><img src="https://filex.sh/shots/sidenav/embed-webcomponent-1440.b802d5b6ab56.png" alt="Embedded web component" width="860"></p>

<details>
<summary><b>Vue 3 and React</b> - the other two wrappers, and where the details are</summary>

### Vue 3
```bash
pnpm add @brftech/filex-core
```
```vue
<script setup>
import { FileExplorer } from '@brftech/filex-core';
import '@brftech/filex-core/style.css';
</script>
<template>
  <FileExplorer :config="{ apiBase: 'http://localhost:5212', auth: { kind: 'bearer', token: '…' } }" />
</template>
```

### React
```bash
pnpm add @brftech/filex-react
```
```jsx
import { FileManager } from '@brftech/filex-react';
<FileManager config={{ apiBase: 'http://localhost:5212' }} onError={(e) => console.error(e)} />
```

Styles, bundlers, the `sidenav` / `connections` / `ui-profile` attributes, an explorer that
[fills its page](docs/INTEGRATION.md#size-and-frame) and tells it light or dark, the language an
embed speaks (its visitor's, with a Language setting of its own), confined tokens
for multi-tenant hosts, a session cookie from another origin, printing from an app,
single sign-on inside your page's frame, an app of yours connecting a person's own
key with **Allow**, and a shell's own downloads, share sheet, uploads and Back button
([the hooks the Android app uses](docs/INTEGRATION.md#4i-a-shell-around-the-explorer-download-share-and-back)):
[docs/INTEGRATION.md](docs/INTEGRATION.md), summed up in
[docs/FEATURES.md → Embedding](docs/FEATURES.md#embedding). ⚠ Keep the packages and the
server on one version ([docs/API.md](docs/API.md)).

<table>
<tr>
<td width="50%" valign="top">

![Shared with me](https://filex.sh/shots/sidenav/view-shared-1440.701985f25b9e.png)

<sub>Shared with me - folders other people granted you, no mount instructions</sub>

</td>
<td width="50%" valign="top">

![Embedded web component](https://filex.sh/shots/sidenav/embed-webcomponent-1440.b802d5b6ab56.png)

<sub>Embedded in another product's page</sub>

</td>
</tr>
</table>

</details>

<br>

## Apps

**New things to do with files, with exactly the permissions you approved.**

An app is a WebAssembly module that runs inside filex in a sandbox, an interface of its own
in a sandboxed frame, or both. You install it from a store link or its GitHub address, read
every permission it asks for, and nothing updates itself. The people of your filex can browse a
trusted store on its **App store** screen and ask you for an app or a storage plugin. The reference store,
[filex Apps](https://apps.filex.sh), is open source as well ([BRF-Tech/filex-apps](https://github.com/BRF-Tech/filex-apps)):
anyone can run a store of their own. Seven apps ship as public repositories:

| App | What it adds |
|---|---|
| [e-Signature](https://github.com/BRF-Tech/filex-sign) | Sign a PDF, or ask others to: people on this filex sign inside it, anybody else by a private link, behind a PIN by default |
| [Convert](https://github.com/BRF-Tech/filex-convert) | **Convert…** on any file or selection: images, video, audio, documents, e-books, archives, data, subtitles and fonts |
| [Office editor](https://github.com/BRF-Tech/filex-office-editor) | Word, Excel and PowerPoint documents in ONLYOFFICE's editor, running in the browser with no Document Server; its 0.2.0 and 0.3.0, made for filex 0.56, add encrypted folders and several people at once, and its 0.4.0, made for filex 0.57, every kind a Document Server opens (`.doc`, `.xls`, `.ppt`, `.csv`...) and an office engine filex runs on the server for office thumbnails and conversions ([docs/OFFICE-EDITOR.md](docs/OFFICE-EDITOR.md), [docs/ONLYOFFICE.md](docs/ONLYOFFICE.md#the-office-engine-without-a-document-server)) |
| [filextext](https://github.com/BRF-Tech/filextext-app) | An end-to-end encrypted text workspace in a single `.fxtxt` file |
| [draw.io](https://github.com/BRF-Tech/filex-drawio) | The draw.io diagram editor, on `.drawio` and `.dio` files |
| [Video player](https://github.com/BRF-Tech/filex-video) | Plays videos, the ones the browser cannot included (a camera's 4:2:2 10-bit HEVC, ProRes, MXF, AVCHD, AVI, WMV): as they are, or converted by the server's ffmpeg while you watch, on the graphics card when there is one ([GPU installation](docs/INSTALLATION.md#gpu-installation-for-videos)) |
| [Folder colors](https://github.com/BRF-Tech/filex-folder-colors) | **Folder color…** on one folder or several: a color and an icon (one of filex's or an SVG of your own), just for you or for everyone who sees the folder, kept by filex and drawn the same in every view |

An app you allow can edit a file **together** with other people - filex's relay puts their
changes in one order without reading them, and someone who may only read watches live - and
can open a file of an **encrypted folder**, which your browser decrypts for it and encrypts
again before it is saved.

An app can **stream** a video it was opened with, as it is or converted by the server's
ffmpeg while it plays, and where you allow it, its viewer opens a shared file right on the
**share link's page**, for whoever holds the link, with every rule of the link still in force
([docs/APP-PLUGINS.md → A viewer on share links](docs/APP-PLUGINS.md#a-viewer-on-share-links-063),
[for app authors](docs/APP-PLUGINS-API.md#streaming-media-mediastream-063)).

An app can also ask to be set up once before it runs - its own questions, the addresses it
answers on, who may use it - keep a small store of data of its own beside filex's database,
and answer public addresses of its own. An app holding the **link-shortener** role makes
links short: **Get short link** in the share dialog, on file requests, in My shares and on
every upload of an uploader, with a code of your own when the app allows one
([docs/APP-PLUGINS.md → Short links](docs/APP-PLUGINS.md#short-links),
[for app authors](docs/APP-PLUGINS-API.md#public-routes-060)).

A language pack is an app too: Spanish, German and French ship as examples.

Install one in a few minutes: [docs/APP-PLUGINS.md → Install one](docs/APP-PLUGINS.md#install-one). Every app feature in full: [docs/FEATURES.md → Apps](docs/FEATURES.md#apps).

<p align="center"><img src="https://filex.sh/shots/signing/sign-place-1440.696a10b65be8.png" alt="Placing the boxes on the document" width="860"></p>

<details>
<summary><b>Screenshots of apps</b> - a signature request from start to finish, installing an app, the converter, an app with its own interface, editing together, an encrypted folder's file in an app, a language pack, Default apps, installing from a store, setting an app up, short links</summary>

Dana asks a colleague on the same filex and a partner outside it to sign an
agreement. The app is [e-Signature](https://github.com/BRF-Tech/filex-sign); every
screen is drawn by filex, and the link the partner gets is an ordinary share.

<table>
<tr>
<td width="50%" valign="top">

![Defining the boxes of a signature request](https://filex.sh/shots/signing/sign-define-1440.63ea72b13724.png)

<sub>Define the boxes - name each one and say whose it is; the document comes next</sub>

</td>
<td width="50%" valign="top">

![Placing the boxes on the document](https://filex.sh/shots/signing/sign-place-1440.696a10b65be8.png)

<sub>Place them - choose a box, tap the page where it goes</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![The outside signer's PIN gate](https://filex.sh/shots/signing/sign-outside-pin-1440.79823cf0f827.png)

<sub>The partner's link - filex's one public screen, in your instance's name, behind a PIN</sub>

</td>
<td width="50%" valign="top">

![The outside signer filling in their boxes](https://filex.sh/shots/signing/sign-outside-fill-1440.ab00273c647a.png)

<sub>…and what it opens: only their own boxes - here a name typed in the face the requester chose (drawn and uploaded are the other two)</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![The document locked, its Signatures panel open](https://filex.sh/shots/signing/sign-status-1440.d9730ca390a2.png)

<sub>While it is out - the document frozen for everybody, who has signed in its details</sub>

</td>
<td width="50%" valign="top">

![The install wizard's permission review](https://filex.sh/shots/apps/apps-install-review-1440.155cab72f272.png)

<sub>Installing an app - every permission it asks for, in plain words, before anything runs</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![An installed app's detail](https://filex.sh/shots/apps/apps-detail-1440.ed4181329b8f.png)

<sub>An installed app - where it came from, its fingerprint, and every permission it holds in plain words (its settings and its actions follow, further down the page)</sub>

</td>
<td width="50%" valign="top">

![The converter's wizard](https://filex.sh/shots/apps/convert-wizard-1440.231ada006fd6.png)

<sub>The converter, another app - every target under its category, three steps</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![The install review of an app with its own interface](https://filex.sh/shots/apps/app-interface-review-1440.43aa7939f4f9.png)

<sub>An app that brings its own interface - the review shows the package's fingerprint, every address outside it (a live one is a permission, in yellow) and what a browser cannot promise</sub>

</td>
<td width="50%" valign="top">

![An app's own interface open as a file's viewer](https://filex.sh/shots/apps/app-interface-viewer-1440.519b23618156.png)

<sub>…and that interface open on its own file type, where filex's preview would be. It reads and saves the file through filex, in a sandboxed frame (a small example app, written for these pictures)</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Two people in one document: one editing, the other watching](https://filex.sh/shots/officeapp/coedit-watcher-1280.904b31e20f36.png)

<sub>Editing together - Dana types, and Sam, who may only read, watches every change and her cursor arrive through filex's relay ([Editing together](docs/APP-PLUGINS-API.md#editing-together-coedit-056); an example app written for these pictures)</sub>

</td>
<td width="50%" valign="top">

![A file of an encrypted folder open in an app, decrypted by the browser](https://filex.sh/shots/e2eapp/app-encrypted-folder-1280.68d1b5691059.png)

<sub>A file of an end-to-end encrypted folder in an app you allowed - your browser decrypts it for the app and encrypts the save, and the server still holds only ciphertext (the same example app; [Editing in an app](docs/E2E-ENCRYPTION.md#editing-in-an-app))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![The Apps list, a language pack among the apps](https://filex.sh/shots/langpack/apps-list-1440.e18ad699f54e.png)

<sub>Every app on the instance, and a **language pack** among them - a manifest with nothing that runs, which says how much of this filex it translates and leaves with it</sub>

</td>
<td width="50%" valign="top">

![Apps and plugins → Default apps](https://filex.sh/shots/defaultapps/default-apps-1440.5d7786efdb42.png)

<sub>Default apps - every kind of file something besides filex handles: who opens it and who draws its thumbnail, in the order you set ([Default apps](docs/APP-PLUGINS.md#default-apps-which-app-opens-a-file-and-which-draws-its-thumbnail))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Folders drawn with their newest files](https://filex.sh/shots/thumbnails/folders-grid-1440.72da5981bb84.png)

<sub>Folder previews - each folder drawn with the three files that came into it last; the SVGs are drawn by filex's built-in engine ([docs/thumbnails.md](docs/thumbnails.md#folder-previews))</sub>

</td>
<td width="50%" valign="top">

![The install review opened from a store's link](https://filex.sh/shots/store/store-review-1440.b66c7b1b239e.png)

<sub>Installing from a store - the same review, marked **From store**, the paid app's license key shown by its first characters ([Installing from a store](docs/APP-PLUGINS.md#installing-from-a-store))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![The first link from a store: trust it?](https://filex.sh/shots/store/store-trust-1440.abafa28aa1a9.png)

<sub>The first link from a store - its address and the fingerprints of its keys, to compare before you trust it ([Trusted stores](docs/APP-PLUGINS.md#trusted-stores))</sub>

</td>
<td width="50%" valign="top">

![A paid app held, the band on an admin page](https://filex.sh/shots/store/store-license-held-1440.0f83314ff8a9.png)

<sub>A license the store revoked - the app held, *Unlicensed*, nothing removed, and a band on every admin page ([Paid apps](docs/APP-PLUGINS.md#paid-apps))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Setting an app up: the addresses it answers on, one under this filex's own address and a host of its own](https://filex.sh/shots/shortlinks/setup-addresses-1440.39c565a62d2a.png)

<sub>Setting an app up - an app that answers addresses of its own runs nothing until its wizard is finished: its own questions, where it answers, who may use it ([Setting an app up](docs/APP-PLUGINS.md#setting-an-app-up))</sub>

</td>
<td width="50%" valign="top">

![The share dialog after Get short link: the short address leads, the full link one copy away](https://filex.sh/shots/shortlinks/share-short-dark-1440.716412516852.png)

<sub>Short links - an app holding the link-shortener role puts **Get short link** in the share dialog, file requests, My shares and uploaders ([Short links](docs/APP-PLUGINS.md#short-links))</sub>

</td>
</tr>
</table>

</details>

<br>

## AI agents / MCP

**An agent works in the folder you gave it, and nowhere else.**

- A native **MCP server** at `/api/ai/mcp`, and a REST surface at `/api/ai` described in an
  OpenAPI 3.1 file. A client that takes only a URL connects with **OAuth**: the person signs
  in to filex in the browser - whatever identity provider is behind it - and approves what it
  may do; on a multi-tenant install every tenant's address is an issuer of its own.
- An API key carries permissions by verb and can be confined to a single folder, and nothing
  it hands out can be wider than the key itself.
- A large file goes through an **upload ticket**: a short-lived, single-use URL, so its bytes
  never travel through the model's context.
- An **AI assistant in the explorer**, off until an administrator sets it up: Anthropic,
  OpenAI or any OpenAI-compatible server, or a local Ollama so nothing leaves your network.
  It works through the same MCP tools as the person who asks; a change carries **Undo**, a
  public link or an access change waits on an **approval card**, encrypted folders never
  reach a model and every file content it sends is in the audit log
  ([docs/AI-ASSISTANT.md](docs/AI-ASSISTANT.md)).
- **Search by meaning and suggested tags**, off until an administrator turns each on:
  "what do I owe" finds the invoice, and a file's tags are proposed, never written on their
  own. Over a local Ollama, OpenAI or any OpenAI-compatible server; the settings page says
  what is sent to which address, people find only what they may open, and encrypted folders
  are never sent ([docs/AI-SEARCH.md](docs/AI-SEARCH.md)).

```bash
# OAuth: the client opens a browser for the sign-in
claude mcp add filex --transport http https://files.example.com/api/ai/mcp

# an API key
claude mcp add filex --transport http https://files.example.com/api/ai/mcp \
  --header "Authorization: Bearer <api-token>"
```

What an agent can do, what a key can never hand out, encrypted folders and upload tickets:
[docs/FEATURES.md → AI agents and MCP](docs/FEATURES.md#ai-agents-and-mcp); the reference is
[docs/MCP.md](docs/MCP.md) ([Connecting with OAuth](docs/MCP.md#connecting-with-oauth-browser-sign-in)),
and the assistant's is [docs/AI-ASSISTANT.md](docs/AI-ASSISTANT.md).

<br>

# Coming from Nextcloud, Dropbox or Google Drive

filex is a file manager, not a groupware suite. What that means next to four things you may
be coming from (File Browser among them):

| Coming from | With filex |
|---|---|
| **Nextcloud**<br>A collaboration platform you host yourself or get from a provider: files, and around them calendar, contacts, mail, chat, video calls and an online office. A PHP application behind a web server, with a database. | The files part on its own.<br>One Go binary with SQLite inside (PostgreSQL or MySQL when you want them).<br>A desktop app with live folder sync, share links, SSO and LDAP.<br>Office documents, alone or together, in the office editor app or the ONLYOFFICE you connect.<br>Each person brings their own files over from the New menu ([Move from Nextcloud](docs/IMPORT-NEXTCLOUD.md)).<br>No calendar, contacts, mail, chat or video calls. |
| **Dropbox**, **Google Drive**<br>Hosted services: your files live on the provider's servers, under its quota and its terms. | Your own server and the storage you already have: a disk, a NAS share, an S3 bucket.<br>The everyday things in place: a web UI, share links with a PIN and an expiry, file requests, trash and version history.<br>A desktop app that keeps the folders you choose in step, also while you are offline.<br>Step-by-step guides for bringing your files over ([Move to filex](docs/MIGRATE.md)). |
| **File Browser**<br>One binary that puts a web UI over one directory you point it at, with user accounts (each with its own scope and permission switches), allow and deny rules per path, and share links with a password and an expiry. Its repository is archived, and its [README](https://github.com/filebrowser/filebrowser) says there will be no further releases, bug fixes or security fixes. | The same one-command start.<br>Several storages side by side.<br>Roles and groups on top of per-folder access; OIDC single sign-on and LDAP built in.<br>Trash and versions, full-text search.<br>The same tree reachable as S3, SFTP, FTPS, NFSv3 and WebDAV. |

**What filex does not have**, whichever of these you come from:

- **An iOS app.** On an iPhone or an iPad filex is the web app, which offers itself to be
  installed like one ([On a phone or a tablet](docs/DESKTOP.md#on-a-phone-or-a-tablet-the-web-app))
  but needs a connection to show files; with it closed, notifications arrive as Web Push once you turn them on for the device. Android has an app of its own, in beta: [filex for Android](https://github.com/BRF-Tech/filex-mobile).
- **Placeholder files in Finder.** On macOS (and Linux) the desktop app copies the folders you
  keep on the computer, and everything else stays online in its own window
  ([docs/DESKTOP.md](docs/DESKTOP.md#keeping-folders-on-this-computer)); File Explorer on
  Windows has them ([Files On-Demand](docs/DESKTOP.md#files-on-demand-in-file-explorer-windows)).
- **An office editor built into the binary.** Office documents are edited - alone or
  together - by the office editor app you install
  ([`filex-office-editor`](https://github.com/BRF-Tech/filex-office-editor), ONLYOFFICE's
  editor in the browser, no Document Server), or in an ONLYOFFICE Document Server you
  connect; with neither they open in a read-only preview ([docs/ONLYOFFICE.md](docs/ONLYOFFICE.md)).

<details>
<summary><b>Moving in</b> - what comes with you, and what does not</summary>

- Where the files already sit somewhere filex can mount - a folder on a disk or a NAS share,
  a prefix in an S3 bucket, an SFTP, FTP or WebDAV server - moving in is a mount, not a
  migration. filex does not store files itself: point a storage at that folder and they are
  there, as they are.
- Files in a Nextcloud account are copied over by the person they belong to, from the New menu
  ([Move from Nextcloud](docs/IMPORT-NEXTCLOUD.md)).
- Files in Google Drive, Dropbox, OneDrive or SharePoint are copied with rclone or the
  service's own download: filex does not connect to those accounts itself. The guides go step
  by step, with a check at the end ([Move to filex](docs/MIGRATE.md),
  [Google Drive](docs/IMPORT-GOOGLE-DRIVE.md), [Dropbox](docs/IMPORT-DROPBOX.md),
  [OneDrive](docs/IMPORT-ONEDRIVE.md)).
- Only the files move: the links, permissions and version history the old system kept are not
  imported.
- What filex adds - the trash, version history, drafts - sits in hidden folders at the
  storage's root, and a folder you encrypt end to end holds ciphertext from then on
  ([docs/STORAGE.md](docs/STORAGE.md), [docs/TRASH-VERSIONING.md](docs/TRASH-VERSIONING.md)).

</details>

<br>

# Self-host with Compose or Helm

The `docker run` above is enough to try filex out. For a real deployment,
ready-made stacks live in [`deploy/`](deploy/):

- **[`deploy/compose/`](deploy/compose/)** - Docker Compose:
  - **minimal** - filex + SQLite + local disk (one service, zero dependencies).
  - **full** - filex + PostgreSQL + Redis + Caddy (auto-HTTPS), plus toggleable
    add-ons: **Drawio**, an **S3 server** (Versity S3 Gateway) and an optional
    **ONLYOFFICE Document Server**, pinned to the version filex is tested against.
    Turn each on/off with a Compose profile in `.env`. Office documents need none
    of them (the [office editor app](#apps) edits them in the browser, and its engine
    draws their thumbnails and converts them on the server), and
    conversion is the [Convert app](#apps), not a side-car.
- **[`deploy/helm/filex/`](deploy/helm/filex/)** - a Helm chart for Kubernetes
  (Deployment + PVC + optional Ingress), published with every release:
  `helm repo add brf-tech https://helm.brf.sh`, then `helm install filex brf-tech/filex`
  (or `oci://ghcr.io/brf-tech/charts/filex`). Every add-on above is an `enabled`
  toggle in `values.yaml` - bundle PostgreSQL / Redis / an S3 server, or wire an
  external ONLYOFFICE Document Server / Drawio - every OIDC, LDAP and header-proxy
  setting has a key of its own
  ([sign-in settings in the chart](docs/INSTALLATION.md#sign-in-settings-in-the-chart)),
  and a `gpu` block hands the node's graphics card to the video apps' conversions
  ([docs/INSTALLATION.md → GPU with Kubernetes](docs/INSTALLATION.md#gpu-with-kubernetes-helm)).

Step-by-step instructions for each tier are in
[docs/INSTALLATION.md](docs/INSTALLATION.md). To try what the next release brings,
there is a nightly build of every change that passed the full test matrix on GitHub -
`ghcr.io/brf-tech/filex:nightly`, the desktop app on [filex.sh/nightly](https://filex.sh/nightly/) and the Snap Store's `edge` channel -
not supported, and not for the data you keep
([docs/INSTALLATION.md → Nightly builds](docs/INSTALLATION.md#nightly-builds)).

filex runs at the root of a host of its own or under a path of one it shares
(`https://example.com/filex/`): one setting, `FILEX_BASE_PATH`, and a proxy
that passes the full path - Caddy, nginx and Helm examples in
[docs/DEPLOYMENT.md → Serving filex under a sub-path](docs/DEPLOYMENT.md#serving-filex-under-a-sub-path).

Once it runs, **Admin → Diagnostics**, or
[`filex doctor`](docs/CLI.md#filex-doctor---check-a-local-installation) on the server, checks
the staging disk, pending migrations, settings that override the configuration, app errors,
the update feed and every writable storage (a tiny object written, read back and removed, so
a run leaves nothing behind).

<br>

# Documentation

The guides are published as a site at [docs.filex.sh](https://docs.filex.sh), and the
[full documentation index](docs/README.md) lists every page.

Start with [Installation](docs/INSTALLATION.md), [Configuration](docs/CONFIGURATION.md), the
[desktop app](docs/DESKTOP.md), [protocols](docs/PROTOCOLS.md), [apps](docs/APP-PLUGINS.md)
and [ONLYOFFICE](docs/ONLYOFFICE.md); a graphics card for the video apps' conversions is
[GPU installation (for videos)](docs/INSTALLATION.md#gpu-installation-for-videos).
[Features](docs/FEATURES.md) gives every feature an entry with its limits and its guide, and the
[FAQ](docs/FAQ.md) answers the questions people ask, such as keeping share links open behind
Cloudflare Access. If your files are somewhere else now, begin with
[Move to filex](docs/MIGRATE.md).

<br>

# Features

| Area | What you get |
|---|---|
| **The explorer** | One layout in the admin app, the desktop app and every embed: a navigation panel, list, grid and gallery views, tabs, personal and team tags, folder colors and icons an app sets (yours or the team's), folders that open while a dragged item is held over them, a ⌘K command palette, remappable keyboard shortcuts, many items renamed with one rule and taken back with one Undo, new documents from the **+ New** menu, uploads that say how fast they go and how long is left, copies and moves between storages you can pause, resume or retry, a folder or a selection dragged out as one ZIP, and themes an operator composes ([Integration](docs/INTEGRATION.md), [Themes](docs/INTEGRATION.md#themes), [Folder colors](docs/thumbnails.md#design-notes-066-folder-appearance), [Uploads](docs/UPLOADS.md), [Folders that open under a drag](docs/UPLOADS.md#folders-that-open-under-a-drag), [Transfer controls](docs/BACKEND.md#transfer-controls)) |
| **Storage** | Local disks, S3, FTP, SFTP, WebDAV and SMB/NAS mounted side by side, copy and move across them, and a plugin for anything else, from the admin panel or an app store; a small agent, filex-watch, on the machine that owns a disk filex reaches over the network, so changes made there show at once; an import with which each person brings their own Nextcloud files over, and guides for Google Drive, Dropbox, OneDrive and other places ([Storage](docs/STORAGE.md), [Storage plugins](docs/PLUGINS.md), [filex-watch](docs/FILEX-WATCH.md), [Move from Nextcloud](docs/IMPORT-NEXTCLOUD.md), [Move to filex](docs/MIGRATE.md)) |
| **Rules** | When a file arrives in a folder, or on a schedule: tag it, copy it, move it, put it in the trash or tell you, with a preview before saving; a rule acts with its owner's permission, one that deletes waits for an administrator's approval, and administrators see and can switch off everybody's ([Rules](docs/RULES.md)) |
| **Without a browser** | The same tree served as S3, SFTP, FTPS, NFSv3 and WebDAV - a move or delete there is as safe beside a storage scan as one in the web UI - plus `filex mount` over HTTPS, a drive on Windows, macOS and Linux with nothing to install, which opens encrypted folders and says what is not on the server yet ([Protocols](docs/PROTOCOLS.md), [The drive](docs/CLI.md#filex-mount---the-server-as-a-folder)) |
| **Sign-in** | OIDC, LDAP / Active Directory, Windows and Linux accounts, sign-in attempt limits, and a bot check on the sign-in and the public forms - Turnstile or reCAPTCHA, with a local proof of work when the provider is down; an email address that counts only once its owner has confirmed it, and a notice to the person when a device or an app connects to their account ([SSO](docs/SSO.md), [LDAP](docs/LDAP.md), [OS accounts](docs/OS-LOGIN.md), [Bot protection](docs/BOT-PROTECTION.md), [Changing an email address](docs/SSO.md#changing-an-email-address)) |
| **People and access** | Roles and per-person permissions, groups, per-folder access, what a new account starts with - its role, access and storage quota, for everyone or per role - open sign-up and native multi-tenancy, with a storage quota per tenant, a page that shows what fills it and which uploads are still open, its people added and moved on the panel, and an app's settings and switch per tenant ([Permissions](docs/PERMISSIONS.md), [Groups](docs/GROUPS.md), [New accounts](docs/RBAC.md#what-a-new-account-starts-with), [Quotas](docs/QUOTAS.md#the-quota-a-new-account-starts-with), [What fills a quota](docs/QUOTAS.md#what-fills-a-quota-and-the-open-uploads), [Multi-tenancy](docs/MULTI-TENANCY.md), [A tenant's people](docs/TENANT-ADMIN.md#a-tenants-people), [Apps in a tenant](docs/MULTI-TENANCY.md#apps-in-a-tenant)) |
| **Sharing** | Public links with a PIN, an expiry and a download limit, file requests and share invites by email ([Sharing](docs/SHARING.md)); screenshot tools and scripts that upload and get a link back ([Uploaders](docs/UPLOADERS.md)); short links through an app ([Short links](docs/APP-PLUGINS.md#short-links)); every mail and public page an editable template ([Templates](docs/TEMPLATES.md)) |
| **Protection** | Trash and version history, a protection period of 30 days in which nothing goes for good, a folder or a storage put back to an earlier moment, a SHA-256 for every file and uploads refused when they arrive damaged, optional ClamAV scanning, an optional background check for files damaged on the disk, end-to-end encrypted folders, replication to a second storage (with an initial copy of what is already there), an audit log and a file activity log - every file operation and download on every protocol, with who and from where, filtered and exported as CSV ([Trash & versioning](docs/TRASH-VERSIONING.md), [Protection period](docs/TRASH-VERSIONING.md#the-protection-period), [Rewind](docs/ADMIN-PANEL.md#rewind), [Checksums](docs/UPLOADS.md#checksums), [Protection](docs/PROTECTION.md), [Damaged file check](docs/PROTECTION.md#damaged-file-check), [E2E encryption](docs/E2E-ENCRYPTION.md), [Replication](docs/REPLICATION.md), [Audit log](docs/BACKEND.md#admin-audit-log), [File activity](docs/ADMIN-PANEL.md#file-activity)) |
| **Viewers and editors** | Images, video, audio, PDF, Markdown, code (Monaco), Office documents in the office editor app or through ONLYOFFICE, draw.io diagrams, Mermaid diagrams drawn and edited as text, 3D models, and archives in ZIP, 7z and TAR; a video the browser cannot play says so and opens in the video player app, which converts it on the server; nothing a viewer needs comes from a CDN ([ONLYOFFICE](docs/ONLYOFFICE.md), [Archives](docs/ARCHIVES.md), [GPU installation](docs/INSTALLATION.md#gpu-installation-for-videos)) |
| **Search and thumbnails** | Permission-aware full-text search, searches saved to your account, optional OCR for scanned PDFs, and thumbnails for images, video, PDF, folders and Office documents - drawn on the server by the office editor app's engine or a connected ONLYOFFICE ([Search](docs/SEARCH.md), [Saved searches](docs/SEARCH.md#saved-searches), [OCR](docs/SEARCH.md#scanned-pdf-indexing), [Thumbnails](docs/thumbnails.md)) |
| **Real-time** | Presence, live file updates, notifications and app menus over WebSocket, a mark on a document somebody has open through WebDAV or `filex mount`, with who it is, and editing together: a text in the built-in editor or from your own with `filex coedit`, encrypted folders included, and any file an app opens, through filex's relay ([Realtime](docs/REALTIME.md), [Who is editing](docs/CLI.md#who-is-editing-a-document), [Texts](docs/E2E-OFFICE.md#texts), [Editing together in an app](docs/APP-PLUGINS-API.md#editing-together-coedit-056)) |
| **Clients** | A desktop app that syncs folders and single files, opens and changes what the computer keeps while the server is away, attaches the server as a drive, takes files from the file manager's **Send to filex** and, on Windows, puts Files On-Demand in File Explorer, a web app a phone installs under your instance's name and logo, with rows that swipe aside to Share, Move and Delete, a CLI, Vue / React / web component embeds, a REST API and an MCP server ([Desktop](docs/DESKTOP.md), [Without the server](docs/DESKTOP.md#without-the-server), [Sync](docs/SYNC.md), [Files On-Demand](docs/DESKTOP.md#files-on-demand-in-file-explorer-windows), [CLI](docs/CLI.md), [Integration](docs/INTEGRATION.md), [MCP](docs/MCP.md)) |
| **AI search** | Search by meaning and suggested tags, off by default, over a local Ollama, OpenAI or an OpenAI-compatible server; the index is in filex's own database, with no vector extension to install ([AI search](docs/AI-SEARCH.md)) |
| **AI assistant** | An assistant in the explorer, off until you set it up, against Anthropic, OpenAI or an OpenAI-compatible server, or a local Ollama; it works as the person who asks, with Undo for changes, approval cards for what cannot be undone, and never sends an encrypted folder to a model ([AI assistant](docs/AI-ASSISTANT.md)) |
| **Apps and languages** | Sandboxed apps (e-Signature, Convert, the office editor, filextext, draw.io, the video player, folder colors) that print through filex, edit a file together through its relay and open a file of an encrypted folder only when you allow it, decrypted in your browser; stream a video converted on the server while it plays, and open a shared file on its link page where you allow it, and take pictures with your camera, which filex opens for them; an app set up once in a wizard, with data and public addresses of its own; language packs for the web, the desktop app and the phone app, and a right-to-left layout ([Apps](docs/APP-PLUGINS.md), [Setting an app up](docs/APP-PLUGINS.md#setting-an-app-up), [A viewer on share links](docs/APP-PLUGINS.md#a-viewer-on-share-links-063), [Editing in an app](docs/E2E-ENCRYPTION.md#editing-in-an-app), [RTL](docs/RTL.md)) |
| **Running it** | One binary or one container; SQLite, PostgreSQL or MySQL; an admin panel with one search for every page, setting and record; webhooks, an in-app bell and Web Push to phones and browsers, with an optional digest; a usage and cost view (Backblaze B2 today); update checks, with patch releases that install themselves once you allow it; a diagnostics report in the admin panel or from `filex doctor` ([Databases](docs/DATABASES.md), [Admin panel](docs/ADMIN-PANEL.md), [Notifications](docs/NOTIFICATIONS.md), [Usage](docs/USAGE.md), [Updates](docs/UPDATES.md), [Diagnostics](docs/CLI.md#filex-doctor---check-a-local-installation)) |

Every feature as its own entry - how it behaves, its limits and the page that documents it:
[docs/FEATURES.md](docs/FEATURES.md).

<br>

# Architecture

See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

<details>
<summary><b>The pieces at a glance</b> - drivers, protocols and packages in one diagram</summary>

```
┌─────────────────────────────────────────────────────────────┐
│  filex (Go binary; image ~62 MB slim / ~241 MB full)        │
├─────────────────────────────────────────────────────────────┤
│  HTTP API (chi)  │  Admin UI (Vue 3, embedded)              │
│  Auth Drivers:   │  local · oidc · ldap · proxy-header      │
│                  │  pam · windows (OS accounts)             │
│  Sign-in guard:  │  attempt limits · IP allow-list · realms │
│  Storage Drivers:│  local · s3 · ftp · sftp · webdav · smb  │
│  Served as:      │  s3 · sftp · ftps · nfs · webdav         │
│  DB Drivers:     │  sqlite (default) · mysql · postgres     │
│  Queue Drivers:  │  follows the DB · redis                  │
│  Realtime:       │  WebSocket presence + live updates       │
│  RBAC:           │  roles + groups + grants + share invites │
│  AI / MCP:       │  /api/ai REST + native MCP server        │
│  Sync Worker:    │  etag / size+mtime diff + tombstone      │
│  Replica Layer:  │  primary→replica + rules + reconcile     │
│  Protection:     │  trash + versions + ClamAV (bin/clamd)   │
│  E2E folders:    │  encrypted on the device (server blind)  │
│  Co-editing:     │  sealed relay for apps · watchers        │
│  Notifications:  │  webhook + in-app bell + read/unread     │
│  Search:         │  Bleve (full-text, embedded)             │
│  Thumbnails:     │  image · svg · video · pdf · office      │
│                  │  heic · text · zip · folders · apps      │
│  Plug & Play:    │  OnlyOffice · Drawio · Mermaid           │
│  Apps (wasm):    │  sandboxed · e-Signature · Convert       │
│  Languages:      │  en · tr + language packs · RTL layout   │
│  Appearance:     │  operator themes · instance default      │
└─────────────────────────────────────────────────────────────┘
                          ▲
                          │ HTTP API
       ┌──────────────────┼──────────────────┐
       │                  │                  │
   @brftech/         @brftech/          @brftech/
   filex-core        filex             filex-react
   (Vue 3 SFC)       (Web Component)   (React adapter)
       │                  │                  │
       ▼                  ▼                  ▼
   Vue 3 apps       Any framework      React apps
                    (vanilla, Angular,
                    Svelte, Solid, …)

   Same API, no server plugins:  desktop app (Electron, Windows/Linux/macOS)
                                 CLI client (filex client · filex sync)
```

</details>

<br>

# How filex is built

filex has one maintainer, who builds it with AI coding agents (Claude Code). The maintainer
decides what filex is and how it works: the architecture, the data and security models, and
how each feature behaves. The agents write most of the code inside that direction, in
languages the maintainer works in. About 85% of the commits in the development repository
carry a `Co-Authored-By: Claude` line, so this is not hidden.

It is AI-assisted, not unreviewed generated code:

- Every change goes through the test chain before it lands: Go tests (also under the race
  detector), about 810 Vitest files, about 200 Playwright specs on Chromium, Firefox and
  WebKit, Cypress, and database tests on SQLite, PostgreSQL and MySQL. Every release is
  tagged only after GitHub's full matrix and a dry run of the release workflow pass on the
  exact commit.
- Changes to sign-in, permissions, sharing and encryption get extra review passes, and a
  red test is fixed, not loosened.
- Security reports are handled in the open: see [SECURITY.md](SECURITY.md) and the
  published advisories. There has been no independent audit yet.
- The German, Spanish, French and Chinese READMEs and the German, Spanish and French
  language packs are machine translations that no native speaker has reviewed yet.

# Contributing

[![CI](https://img.shields.io/github/actions/workflow/status/BRF-Tech/filex/ci.yml?branch=main&label=ci)](https://github.com/BRF-Tech/filex/actions)

Issues and pull requests are welcome; before a sizeable pull request, open an issue that
says what you are about to do. [docs/CONTRIBUTING.md](docs/CONTRIBUTING.md) has the
workflow, the tests a change has to pass and the documentation rules, and the project follows
the [Contributor Covenant](CODE_OF_CONDUCT.md). A security problem is reported privately, as
[SECURITY.md](SECURITY.md) describes. What changed in each release is in
[CHANGELOG.md](CHANGELOG.md). A release is cut every day at 10:00 Istanbul time from what
`main` holds then, when it holds something new; a pull request merged after the cut ships
with the next day's ([Release process](docs/CONTRIBUTING.md#release-process)).

<details>
<summary><b>Development</b> - build from source, and what lives where</summary>

Needs Go 1.26 or newer, Node.js 20+ and pnpm 9+
([Build from source](docs/INSTALLATION.md#build-from-source)).

```bash
git clone https://github.com/BRF-Tech/filex.git
cd filex
pnpm install
pnpm run build:all    # builds packages, web, then Go binary
./bin/filex serve
```

Subdirectories:
- `backend/` - Go HTTP service (cmd/filex, internal/*, db/queries, db/migrations)
- `packages/core` - `@brftech/filex-core` (Vue 3 SFC, source of truth)
- `packages/webcomponent` - `@brftech/filex` (Web Component wrapper)
- `packages/react` - `@brftech/filex-react` (React adapter via @lit/react)
- `web/` - Vue 3 admin UI (embedded into Go binary via `go:embed`)
- `desktop/` - Electron app (bundled main process, tray sync, auto-update)
- `demo/` - Standalone HTML demos for each framework
- `e2e/` - Playwright suites (web, embeds, packaged desktop app) + `shots/`, the
  scripts `pnpm shots` runs to take the screenshots above (published on filex.sh,
  not kept in the repository)
- `docker/` - Dockerfiles + compose
- `deploy/` - ready-made Compose stacks + Helm chart (see [`deploy/`](deploy/))
- `docs/` - Markdown documentation
- `docs-site/` - VitePress site published at [docs.filex.sh](https://docs.filex.sh)

</details>

<br>

# License

MIT - see [LICENSE](LICENSE).

The store badges in [`docs/badges/`](docs/badges/) are the stores' own artwork, used
unmodified and not covered by that licence: Microsoft and the Microsoft Store badge are
trademarks of the Microsoft group of companies; the Snap Store badge is © Canonical Ltd.,
licensed [CC BY-ND 2.0 UK](https://creativecommons.org/licenses/by-nd/2.0/uk/).

Nextcloud, Dropbox, Google Drive, File Browser and ONLYOFFICE are the names of other
parties' products, used here only to describe them. filex is not affiliated with, sponsored
by or endorsed by any of them.
