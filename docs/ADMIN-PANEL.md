# Admin panel

The admin panel is where an administrator runs a filex instance: storages,
people, sign-in, plugins, settings and upkeep. It is served at `/admin/`
(the people who use the files have their own door, `/drive/`).

This page is the map: where every page of the panel lives in its menu, who
is offered which page, how the menu works with a keyboard, a screen reader
and on a phone, and how the panel's [search](#search) finds a page, a
setting or a record by its name. What each page does is in the page's own
guide, linked from the table below.

## The menu

The panel's navigation is a **mega menu** in the top bar. The **Dashboard**
is a plain link at its start; every other page sits in one of four panels,
each opened by its button and laid out in columns, with a short line under
every page saying what it is for. Three panels hold what the instance HAS -
its files, its people, its records - and one, **Settings**, holds every page
that changes how it behaves. The bar reads Dashboard, Files & storage,
People, Settings, Maintenance & records:

| Panel | Section | Pages |
|---|---|---|
| **Files & storage** | Files | Files (the file manager), File history, Shares, Trash, Tagged files, Duplicates (its cards are the whole report's totals, `total_groups` / `total_copies` / `total_waste` from `GET /api/admin/duplicates`, beside the 100 largest groups), [Rules](RULES.md#for-administrators) (everybody's, and the ones waiting for approval), Search index (its stats and rebuild; it links to the search settings on General) - see [Sharing](SHARING.md), [Trash & versioning](TRASH-VERSIONING.md), [Search](SEARCH.md) |
| | Apps | One row per installed app that has a screen of its own - see [Apps](APP-PLUGINS.md). The section is not shown when no app has one. |
| | Storage | Storages, Storage space, Connections, Sync runs, Replica, Usage & cost - see [Storage](STORAGE.md), [Quotas](QUOTAS.md#what-fills-a-quota-and-the-open-uploads), [Protocols](PROTOCOLS.md), [Replication](REPLICATION.md), [Usage & cost](USAGE.md) |
| **People** | People & access | Users, Groups, Roles, Folder access, Tenants - see [Roles & permissions](PERMISSIONS.md), [Groups](GROUPS.md), [RBAC & folder access](RBAC.md), [Multi-tenancy](MULTI-TENANCY.md) |
| **Settings** | General | General (the [public address](#the-public-address), the server's defaults - default language, sync interval, unfinished uploads, file cache, thumbnail cache upkeep, the locks on documents being edited - the thumbnail settings, the search settings, New accounts (sign-up on the sign-in page and what every new account starts with: a role, groups, access, a folder of its own and a storage quota, for every new account and per role, [RBAC.md](RBAC.md#what-a-new-account-starts-with), [QUOTAS.md](QUOTAS.md#the-quota-a-new-account-starts-with)) and the mail server), Branding, Templates (every mail and public page), Appearance (themes, the default folder view, the stylesheet), Multi-tenant mode, My tenant - see [Configuration](CONFIGURATION.md), [Templates](TEMPLATES.md), [Thumbnails](thumbnails.md), [Multi-tenancy](MULTI-TENANCY.md), [Tenant self-service](TENANT-ADMIN.md) |
| | Security & data | Identity providers, Sign-in security, Bot protection, Encryption, Protection - see [SSO](SSO.md), [LDAP](LDAP.md), [Bot protection](BOT-PROTECTION.md), [End-to-end encryption](E2E-ENCRYPTION.md), [Protection](PROTECTION.md) |
| | File processing & integrations | Archives, Plugins (with Install requests, the trusted stores and who sees [the store screen](APP-PLUGINS.md#the-store-screen)), External services, Webhooks, Notifications (the history and the [notification digest](NOTIFICATIONS.md#the-digest)'s defaults), API / MCP, AI assistant, AI search - see [Archives](ARCHIVES.md), [Storage plugins](PLUGINS.md), [Apps](APP-PLUGINS.md), [OnlyOffice](ONLYOFFICE.md), [Notifications & webhooks](NOTIFICATIONS.md), [MCP](MCP.md), [AI assistant](AI-ASSISTANT.md), [AI search](AI-SEARCH.md) |
| **Maintenance & records** | Maintenance & records | Queue, Tools, Audit log, [File activity](#file-activity), [Rewind](#rewind), [Diagnostics](CLI.md#filex-doctor---check-a-local-installation) (platform operators), Updates, About - see [Updates](UPDATES.md) |

![The Settings panel open over Admin → Settings → General: three columns, a line under every page](https://filex.sh/shots/megamenu/settings-panel-1440.e2ff1c07905c.png)

![The Settings panel in Turkish, in the dark theme](https://filex.sh/shots/megamenu/settings-dark-tr-1440.d5403b579a88.png)

Every page is two clicks away: the panel's button, then the page. The
page's own sub-pages (a storage's settings, a person's page, a file's
versions) are reached from the page, as before.

**Addresses did not change.** The menu groups the pages; it did not move
them. `/admin/users`, `/admin/login-security`, `/admin/plugins?tab=defaults`
and every other link or bookmark from an earlier release opens the same page
(the General page is `/admin/settings`). The other guides name a page as
*Admin → Page* (for example *Admin → Sign-in security*, *Admin → Plugins*),
or, for a page of the Settings panel, with the panel in front of it
(*Admin → Settings → External services*); the page that was called Settings
before 0.57 is always *Admin → Settings → General*. The table above has where
each one sits.

Under the top bar, the trail names the section a page lives in, between the
dashboard and the page: *Dashboard › People & access › Users*. The section is
words, not a link - it is a heading in the menu, not a page. A step that says
what the previous one says is said once: the General page's trail is
*Dashboard › General*.

## Who sees which page

The menu offers a person exactly the pages the panel would open for them -
the same rule the server applies to each page's API:

- An **administrator** of a single-tenant install, and the platform's own
  administrator on a multi-tenant one, sees every page.
- A **delegated administrator** - an account given an `admin.*` permission
  without the administrator role ([Roles & permissions](PERMISSIONS.md)) - sees
  the pages that permission opens, and the file manager:

  | Permission | Pages |
  |---|---|
  | `admin.monitor` | Dashboard, Sync runs, Usage & cost, Queue |
  | `admin.users` | Users, Groups |
  | `admin.grants` | Folder access |
  | `admin.shares` | Shares |
  | `admin.audit` | Audit log, File activity |

- On a **multi-tenant** install, *Tenants* is the platform operator's and *My
  tenant* is a tenant administrator's; a single-tenant install shows neither,
  and their addresses lead to the dashboard ([Multi-tenancy](MULTI-TENANCY.md)).
  The operator's *Users* and *Groups* pages also name each account's and each
  group's tenant (a Tenant column and filter), *Add user* and *New group* ask
  which tenant, and an account's page moves it to another; a tenant's
  administrator sees none of it, and every account and group they add is their
  own tenant's ([A tenant's people](TENANT-ADMIN.md#a-tenants-people)). The
  operator can also limit the email domains a tenant's administrators add
  people at ([Allowed email domains](TENANT-ADMIN.md#allowed-email-domains)).
- A **tenant's administrator** is not offered the pages about the instance,
  whose every call the server refuses them (`403 supertenant_only`) - on
  read and on write:

  | Panel | Pages a tenant's administrator is not offered |
  |---|---|
  | Files & storage | Search index, Replica, Usage & cost |
  | Settings | General, Appearance, Multi-tenant mode, Identity providers, Sign-in security, Bot protection, Protection, Archives, Plugins, External services, Webhooks, AI assistant |
  | Maintenance & records | Queue, Diagnostics, Updates |

  What they are offered works on their tenant: Files, File history, Shares,
  Trash, Tagged files, Duplicates, Rules, Storages, Storage space, Connections, Sync runs; Users,
  Groups, Roles, Folder access; under Settings, Branding, Templates (their
  tenant's own), My tenant (their
  own sign-in, apps and domains), Encryption, API / MCP and Notifications - where
  they see their tenant's [summary defaults](NOTIFICATIONS.md#the-digest),
  not the instance's history; and Tools, Audit log, File activity (their
  tenant's rows), Rewind (their tenant's own storages), About. On *Storages* they change the settings of their
  tenant's storages, but not where a storage points, and *New storage* is not
  offered: both are the platform operator's
  ([Multi-tenancy](MULTI-TENANCY.md#where-a-storage-points)). The capability behind it is `caller_platform` (true on a
  single-tenant install and for the supertenant's people).
- *Multi-tenant mode* is the administrator's who may configure the instance:
  every administrator of a single-tenant install, the platform operator of a
  multi-tenant one, never a tenant's administrator. It is the one page about
  tenants a single-tenant install shows, because it is where the mode is
  turned on.
- An app's screen (the *Apps* section) is an administrator's.
- The **App store** page (`/drive/app-store`, 0.53) is not the panel's: it
  is filex's own page, beside *My shares*, for the people the store screen's
  settings choose (*Plugins → Apps → Store screen*: everyone, some roles or
  some groups, per tenant). It lists a trusted store's catalog and leaves
  requests on *Plugins → Install requests*; approving one opens the store
  review here, in the panel ([Apps → The store screen](APP-PLUGINS.md#the-store-screen)).
  The desktop app opens the same page, under the same rule, in a window of
  its own ([DESKTOP.md](DESKTOP.md#the-app-store)).

A section with nothing left in it is not drawn, and neither is a panel with
no section left: a delegated administrator holding only `admin.users` sees no
Dashboard link, *Files & storage* with Files alone, *People* with Users and
Groups, and neither *Settings* nor *Maintenance & records*.

## The public address

The address every link filex hands out is built on - share and file-request
links, short links, every link in an email, the sign-in callback - is the
first card of *Admin → Settings → General* (`/admin/settings#public-address`;
the panel's search finds it as *Public address*, and by *domain*, *base URL*
or `FILEX_PUBLIC_URL`).

- **While it is not set**, every page of the panel shows a banner saying so,
  to administrators; its *Set it now* link opens the
  card. The card offers the address you opened the page at: *Use this
  address* saves it, nothing saves it by itself, and you can type another
  one instead. Until then, links shown to you in the same answer use the
  address you are signed in at, but every emailed link still says
  `http://localhost:5212`.
- **Saved**, it applies at once - the next share link, email and banner use
  it, no restart - and the change is in the audit log
  (`public_address.update`, with the address before and after). *Clear*
  takes it away again.
- **Set by the deployment** (`FILEX_PUBLIC_URL`, or `public_url` in
  `config.yaml`), the card shows it read-only and names which of the two
  sets it; change it there.

It is the instance's setting: on a multi-tenant install a tenant's own links
are built on the tenant's host, and a tenant's administrator is not offered
the card. Which value wins, and what is checked before one is saved:
[CONFIGURATION.md → Public URL](CONFIGURATION.md#public-url).

## File activity

*Maintenance & records → File activity* (0.72, GitHub #191) is what happened
to files, beside the Audit log's administrative trail: one row per operation,
newest first.

![Admin → File activity: eight operations by two people, from the explorer, an API key and WebDAV](https://filex.sh/shots/fileactivity/file-activity-1440.4f616063df39.png)

A row opens its details, with the raw record:

![One row opened: a file Deniz Kaya wrote over WebDAV with the API key "laptop"](https://filex.sh/shots/fileactivity/file-activity-detail-1440.46b05ef08eec.png)

| Column | What it says |
|---|---|
| Time | when |
| User | the account, and the credential it came through: `token:<label>` (an API key, with the identity it acts as), `s3:<access key>`, `ssh-key:<name>`, `share:<link id>`, `nfs-export:<label>` |
| Action | created, changed, deleted, moved to trash, renamed, moved, copied, folder created, downloaded, access granted, access removed, version restored |
| Storage, Path | the storage and the path in it; for a move, rename or copy, `from → to` |
| Size | the size after, or `before → after` for a change |
| Protocol | Web (the explorer and the apps, the desktop app), API key, MCP, WebDAV, S3, SFTP, FTPS, NFS, Share link, Office editor, App, System |
| Program | Browser, Desktop app, Mobile app, Mounted drive (`filex mount`), Folder sync or Command line: what the program said about itself. Empty for other programs and for older rows |
| IP | the client's address, as [the trusted-proxy rule](CONFIGURATION.md#trusted-proxies) reads it |
| Result | OK, or Failed: a download that stopped before the last byte |

One row is one **operation**, not one I/O call:

- **A download** is a file read from its first byte to its end, however many
  pieces the client asked for (an SFTP client's thousands of reads, a WebDAV
  `GET`, an S3 multipart download). A read that starts further in - a resumed
  transfer, a player seeking - is not a second download; one that stops
  short is a *Failed* download with the bytes sent. A file opened in the
  browser's viewer (a preview, a thumbnail) is not a download; *Download* and
  a link's download button are. NFS has no open and close the server sees, so
  a file read from its start over NFS is one download per ten minutes, and
  its address is the one the export was first mounted from.
- **A folder** moved, deleted, put in the trash or copied within its storage
  is one row for the folder; a copy to another storage travels file by file
  and is a row per file it wrote.
- **An operation from the queue** (a large copy or move, a move between
  storages) is written when the queue runs it, with the address and the
  credential of the request that asked for it.

The filters are the period, part of an account's address, the storage, part
of a path (the destination counts), the action, the protocol, the program and the result.
**Export CSV** downloads every row of the filter (up to a million: export a
longer log a period at a time), written by the server as it reads; a cell a
spreadsheet would run as a formula starts with an apostrophe.

It is read under the Audit log's permission, `admin.audit`; nothing on the
page or in the API changes or deletes a row. On a multi-tenant install a
tenant's administrator reads their tenant's rows and the platform operator
reads every row, with a Tenant filter
([Multi-tenancy → Admin scoping](MULTI-TENANCY.md#9-admin-scoping-change-biggest-behaviour-delta)).

Rows are written off the request path, in batches: a file operation never
waits for its row. A server that falls behind (a database far slower than
its traffic) drops rows rather than slow transfers down, counts them, and the
page says how many were lost since the server started
(`filex_file_activity_dropped_total`, [METRICS.md](METRICS.md#file-activity-log)).
The log grows with the traffic and filex does not prune it.

The same rows: `GET /api/admin/file-activity` and
`GET /api/admin/file-activity.csv` ([BACKEND.md](BACKEND.md#file-activity)),
and the MCP tool `admin_file_activity_list` ([MCP.md](MCP.md)).

## Rewind

*Admin → Maintenance & records → Rewind* puts a storage, or one folder of it,
back to how it was at an earlier moment. It is for the day when many files
went wrong at once: an account that was taken over, a sync client that
overwrote a folder, ransomware on somebody's computer. For one file, its
[version history](TRASH-VERSIONING.md) is quicker.

The page has three steps, and no file changes before the last one.

**1. Choose.**

- The storage, and a folder in it if not the whole storage.
- The moment: a date, a time and a time zone, with the same moment in UTC
  under them. The chart shows how many files were changed, deleted, made and
  moved in each hour (each six hours or each day over a longer period).
  Pressing a bar chooses its start, just before those changes. The chart says
  when the record of changes began and hatches every stretch it does not
  cover.
- Whose changes: *Everyone's changes*, or *Only these accounts* with a list of
  the accounts that changed something since then and how much.
- What happens to files made after that moment: to the trash (the default), to
  a separate folder, or left where they are.

![The first step of Rewind: the folder, the moment, and a chart of how much was changed when](https://filex.sh/shots/rewind/rewind-choose-1440.5987f6a84b4d.png)

**2. Check the preview.** The server works out what would happen to every
file, and the table lists them all:

| | What it means | Selected at first |
|---|---|---|
| Earlier content | The content from that moment comes back | Yes |
| Back from the trash | Deleted since, comes back from the trash | Yes |
| New since then | Did not exist then, goes where step 1 says | Yes |
| Conflict | Somebody who was not chosen changed it as well | No |
| Not certain | What it held then cannot be told for certain | No |
| Cannot be brought back | No copy from that moment exists | Never |
| Nothing to do | Already as it was, or only moved | Never |

Pressing a number above the table shows only those files. A conflict or a file
that is not certain can be selected by hand; the reason stands beside it. One
new file can be sent somewhere else than the rest from its *Actions* menu.
*Download CSV* saves the whole list.

![The preview of a rewind: every file with what would happen to it](https://filex.sh/shots/rewind/rewind-preview-1440.dd812eab56c8.png)

The number of files that cannot be brought back stands beside **Start the
rewind**, along with the space it needs. With too little free space the button
is off and the page says how much is missing. A preview can be started for one
day; after that, *Preview again*.

**3. Rewind.** Before it starts, the page sums up what will happen and reminds
you to stop the cause first: disable the account you suspect and delete its
API keys. While it runs, the page shows how far it is, and
*Stop* and *Resume* work at any time. You can leave the page: the work goes on
on the server and is in the operations tray.

Afterwards the table says how each file ended. A file that changed while the
rewind ran is skipped, not overwritten; *Preview again* shows what is left.
The content that was replaced stays in each file's version history, so a
rewind can itself be undone. Moves and renames are listed and not undone.

*Earlier rewinds*, at the foot of the page, lists the rewinds of the last
months with their results. A preview nobody started can be deleted there, and
goes by itself after a week.

An administrator can rewind any storage; on a multi-tenant install a tenant's
administrator, the storages that belong to their tenant alone.

## Settings that turn a protection off

Every setting that takes a protection away says so under its control, in the same
words: it is not safe, it is not recommended, apply it only if you know what you
are doing, and then what this one exposes. Most stand there at all times, because
they have to be read before the switch is turned on. The ones marked *while off*
are the protection itself, and warn while it is off.

| Setting | Where |
|---|---|
| Skip certificate verification (S3, WebDAV, FTPS) | A storage's or a replication target's advanced settings |
| Skip host-key verification (SFTP) | A storage's or a replication target's advanced settings |
| Follow symlinks that leave this folder (local) | A storage's advanced settings |
| FTPS (explicit AUTH TLS), *while off* | An FTP storage or replication target |
| Allow plain FTP on the FTPS endpoint | Login security → Connections without encryption |
| Limit wrong sign-in attempts, *while off* | Login security |
| SMTP encryption *None (plain text)*, *while chosen* | Settings → General |
| An administrator approves each sign-up, *while off* (and sign-up on) | Settings → General → New accounts |
| Trust this provider's email addresses | Identity providers (OIDC), and a tenant's page |
| Say why a sign-in with the right password is refused | Identity providers (LDAP, PAM, Windows) |
| Allow insecure and internal-network providers | A tenant's sign-in settings |

The CLI's `--insecure-skip-tls-verify` and the desktop app's switch on an account
say the same.

## Keyboard and screen readers

The menu is a navigation landmark named *Admin menu*. Each panel button says
whether its panel is open (`aria-expanded`) and which panel it opens; each
section's list is labelled by its heading; the page being looked at is
marked as the current page. The pages are ordinary links, so a middle click
or *Open in new tab* works on every one of them.

| Key | On a panel button | Inside a panel |
|---|---|---|
| Enter / Space | opens or closes the panel | opens the page |
| ↓ | opens the panel and moves to its first page | the next page |
| ↑ | opens the panel and moves to its last page | the previous page; from the first page, back to the button |
| ← / → | the previous / next button (mirrored in right-to-left languages) | - |
| Home / End | the first / last button | the first / last page |
| Esc | closes the panel | closes the panel and returns to its button |

A panel opens on a click (or a key), never when the pointer passes over it.
It closes when a page is chosen, on a click anywhere outside it, and when
focus moves out of the menu.

## On a phone

Below 1024 pixels wide the top bar has a **Menu** button instead, and a
search button that opens the [search](#search) over the whole window. The
Menu button opens a drawer with the same pages as a list - a heading per panel, a smaller heading
per section, and every section open - so a page is two taps away: *Menu*,
then the page. The drawer opens scrolled to the page you are on, and closes
when you choose one, tap outside it or press its close button.

![The admin menu's drawer on a 390-pixel phone](https://filex.sh/shots/megamenu/drawer-390.2b60d767059b.png)

## Search

Beside the menu, the top bar has a search for the whole panel. Press it, or
**Ctrl+K** (**⌘K** on a Mac - the explorer's palette key, so a key you
remapped in the shortcut settings is the one that opens it), and type. The
results come in groups:

| Group | What is found |
|---|---|
| **Pages** | every page of the menu, with the short line it has there, and the tabs that have an address of their own: *Plugins → Apps*, *Identity providers → LDAP / Active Directory*, *Tools → Thumbnail repair* |
| **Settings** | single settings by the name their page gives them - *Trash retention*, *Require two-factor authentication*, *Trusted proxies*, *Email (SMTP)*, *Trusted stores* - each opening its page |
| **Apps** | the installed apps and what each does from the file menu, and the screens apps add to the menu |
| **Users**, **Groups** | people by name, email address or username; groups by name |
| **API keys** | keys by their name and the identities they act under. A key's value is never shown - filex keeps only its hash |
| **Storages**, **Shares** | storages by name; links by the file or folder they share, never by the link itself |
| **Files** | only on demand: without a prefix, the first three files whose name matches and a *Search files* row that searches every file |

A name is found in the interface's language **and** in English, and by its
synonyms: *LDAP* finds *Identity providers*, *2FA* the two-factor setting,
*SMTP* the email settings. Turkish letters and capitals do not matter:
`kullanici` finds *Kullanıcılar*, `guvenlik` finds *Güvenlik*. A group that
holds a row NAMED what you typed comes first; otherwise pages and settings
come before the records.

A **prefix** keeps one kind. The prefixes are listed under the results, and
pressing one puts it in the field:

| Prefix | Finds |
|---|---|
| `file:` | files and folders, everything the file search lets you open (`file:rapor`) |
| `user:` | people |
| `app:` | installed apps and their actions |
| `key:` | API keys |
| `group:` | groups |
| `storage:` | storages |
| `setting:` | single settings |

**You find only what you may open.** The pages and settings are the menu's
own: a page the menu does not offer you is not found, and neither are its
tabs or settings. People, groups, keys, apps, storages and shares come from
the very lists their pages read, through the same permission: a delegated
administrator holding `admin.users` finds people and groups and nothing else,
and a tenant's administrator finds their own tenant's. The server's side is
`GET /api/admin/panel-search` ([BACKEND.md](BACKEND.md#admin-routes-described-on-their-own-page)).

**Recent searches.** With the field empty, the search lists the last things
you searched for - kept on the server for your account, so they are there in
another browser and on your phone. The newest 20 are kept; the same words
searched again move to the top. Remove one with its **×** (or **Delete**
while it is selected), or all of them with *Clear recent searches*. They are
yours alone: not in the audit log, and gone with the account.

| Key | In the search |
|---|---|
| Ctrl+K / ⌘K | opens it from anywhere in the panel - but not while you are typing in a field, where the key is the field's (as in the file manager) |
| ↓ / ↑ | the next / previous row (from the last back to the first) |
| Enter | opens the row - the first one when none is picked |
| Esc | closes the search and returns to the box |
| Delete | removes the selected recent search |

For a screen reader the field is a combobox: the rows are options in groups
named by their headings, the selected row is announced as you move, and a
polite status says how many rows there are.

On a wide screen the box shows the word *Search* and its key from 1536 pixels
wide; narrower, beside the menu, the magnifier alone. On a phone it is a
search button next to the Menu button, and it opens the search over the
whole window, with a close button at the start of the field.
