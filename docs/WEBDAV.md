# WebDAV server

filex serves every configured storage over **WebDAV** at:

```
https://<your-filex>/dav/<storage-name>/<path>
```

The first segment also accepts the storage's **uid** - assigned once, never
changed - which is what a permanent mount should be given, because renaming the
storage re-addresses the name and every mount written against it answers 404.
See [STORAGE.md](STORAGE.md#editing-a-storage-afterwards).

Mount your filex drives in Windows Explorer, macOS Finder, or any WebDAV
client (rclone, Cyberduck, WinSCP, davfs2, Kodi, Documents by Readdle, …) -
uploads, downloads, rename/move, delete and folder creation all work, and
every change is mirrored into the filex index (listings, search, thumbnails)
just like an upload through the web UI.

- [Enable / disable](#enable--disable)
- [Authentication](#authentication)
- [Connecting](#connecting)
  - [Windows (map network drive)](#windows-map-network-drive)
  - [macOS (Finder)](#macos-finder)
  - [rclone](#rclone)
  - [Linux (davfs2 / GNOME / KDE)](#linux-davfs2--gnome--kde)
- [Permissions](#permissions)
  - [One client, one folder](#one-client-one-folder)
- [Limits & behavior notes](#limits--behavior-notes)

---

## Enable / disable

The WebDAV surface is **on by default**. To turn it off entirely set:

```
FILEX_DAV=0
```

(or `dav.enabled: false` in `config.yaml`). The whole `/dav` subtree then
answers 404. Class-2 locking (`LOCK`/`UNLOCK`) is always on when the server is
enabled - Windows refuses to mount a read-write drive without it - and the
locks are **durable**: they are in filex's database, so a deploy does not
silently forget the locks clients are holding.

## Authentication

Every request needs **HTTP Basic** credentials:

| Field | Value |
|-------|-------|
| Username | your filex **username** or account **email** |
| Password | your **account password**, *or* a filex **API token** |

Both secrets are accepted in the same password field - filex first tries the
account password, then falls back to interpreting the value as an API token
(mint one under **API keys and MCP** in the admin UI, or - for any account - from the
file explorer's navigation panel under **Connections → API keys**). With LDAP,
Windows or Linux (PAM) sign-in switched on, the directory or operating-system
password is accepted too, unless that provider's `protocol_login` is off
([PROTOCOLS.md](PROTOCOLS.md#the-one-thing-to-understand-first-credentials)).
Failures return `401` with `WWW-Authenticate: Basic realm="filex"` - the HTTP
authentication realm, a fixed label, not a tenant realm.

Wrong passwords count against the [sign-in attempt
limit](CONFIGURATION.md#sign-in-attempt-limits); while a lock lasts the answer
is `429` with `Retry-After`, and a token presented for that name is refused too.

On a multi-tenant install the address you mapped names the tenant. On the
platform's address write `realm/name` (`acme/alex@acme.example`); a realm that
is not the address's tenant is refused like a wrong password
([PROTOCOLS.md](PROTOCOLS.md#multi-tenant-installs-the-realm)).

⚠ The **API keys** entry is missing when the explorer is an embed proxied with
one shared *app* token - those credentials belong to a person, and an app token
is not one ([MCP.md](MCP.md#token-kinds---user-vs-app)). Sign in to filex
directly, or ask an admin to mint the token at `POST /api/admin/ai-tokens`.

Notes:

- **Use HTTPS.** Basic auth sends the secret with every request; only expose
  `/dav` behind TLS (Windows additionally refuses Basic over plain HTTP by
  default).
- **Accounts with TOTP/2FA enabled cannot use their password here** (Basic
  auth has no second-factor slot). Mint an API token and use that instead -
  this is also the recommended setup for any always-on mount.
- API tokens are honored with their **verb scopes**: `read` covers browsing
  and downloads, `write` covers uploads/mkdir/move/copy/locks, `delete`
  covers deletes. A token grants only the scopes it names (an empty list,
  which no door issues any more, grants nothing).
- A token **limited to one folder** (a `root:` scope: **Limit to one folder**
  when the key is made) is honored since 0.65 and held to that folder: `/dav/`
  lists only its storage, the folders on the way list nothing but the next
  step, any other path answers `404` to a read and `403` to a write, and the
  folder itself cannot be deleted, moved or replaced
  ([One client, one folder](#one-client-one-folder)). Before 0.65 such a token
  was refused here with `401`.

## Connecting

> 💡 **filex generates this page filled in.** Everything below is also
> available inside the app with your real host, your storage name and your
> own username already substituted, plus a copy button per command:
>
> - the file explorer's navigation panel → **Connections** - the same entry
>   on every surface that draws the panel, for every signed-in user;
> - admins also reach it from **Connections** in the admin menu (*Apps and connections*).
>
> Both routes render the same component from `@brftech/filex-core`, so they
> cannot drift apart from each other - but they *can* drift from this file.
> A correction here belongs in `packages/core/src/lib/connectionGuides.ts`
> too, and the other way round.

**Under a base path** ([filex served under a sub-path](DEPLOYMENT.md#serving-filex-under-a-sub-path),
`FILEX_BASE_PATH=/filex`) the endpoint is `https://example.com/filex/dav/` -
every example below takes the base in front of `/dav/`, and the in-app page
prints it that way. Answers are consistent with it: every `href` in a
`PROPFIND` is under `/filex/dav/`, and a `MOVE`/`COPY` names its
`Destination` there too (one outside the base is refused like one outside
`/dav`). The reverse proxy passes the full path.

### Windows (map network drive)

1. Open **File Explorer** → right-click **This PC** → **Map network drive…**
2. Pick a drive letter, and as the folder enter:
   `https://fm.example.com/dav/` (or a single storage:
   `https://fm.example.com/dav/depo/`)
3. Check **Connect using different credentials**, then sign in with your
   email + password/token as above.

Command-line equivalent:

```bat
net use Z: "https://fm.example.com/dav/" /user:you@example.com <password-or-token> /persistent:yes
```

Tips - and Windows has three built-in limits that will look like filex bugs if
you do not know about them. All three live under
`HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters`, and the
**WebClient service must be restarted** after any change
(`net stop webclient && net start webclient`).

- **Transfers stop at ~47.7 MB.** `FileSizeLimitInBytes` defaults to
  **50,000,000 bytes**, not 4 GB - 4 GB (`0xFFFFFFFF`) is the largest value you
  may set, not the default. Raise it with:

  ```bat
  reg add "HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters" /v FileSizeLimitInBytes /t REG_DWORD /d 4294967295 /f
  ```

- **Folders with roughly a thousand files fail to open**, often reported as
  *"Disk is not formatted"* or error 31. `FileAttributesLimitInBytes` defaults
  to 1,000,000 bytes, which is the total size of the properties returned for one
  collection - about 1,000 entries. See
  [Microsoft KB 912152](https://learn.microsoft.com/en-us/troubleshoot/windows-client/networking/cannot-access-webdav-web-folder).

  ```bat
  reg add "HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters" /v FileAttributesLimitInBytes /t REG_DWORD /d 20000000 /f
  ```

- **HTTPS is mandatory.** `BasicAuthLevel` defaults to `1`, meaning "Basic
  authentication over SSL only" - over plain `http://` Windows silently refuses
  to send your credentials and the mount fails with no useful message. Do not
  set it to `2`; use TLS.

- **The mapped drive will not survive a sign-out.** Since Windows 7, Basic
  authentication credentials cannot be persisted by Credential Manager - this is
  by design ([KB 2673544](https://learn.microsoft.com/en-us/troubleshoot/windows-client/networking/cannot-automatically-reconnect-dav-share)),
  and `/persistent:yes` does not change it. Re-run `net use` from a logon script
  if you need the drive back automatically.

- **A file you have opened before can be up to a minute old.** Windows reads its
  own copy and does not ask the server: what somebody else saved was visible
  after 58 and 59 seconds, measured on Windows 11 with `filex vault mount`, and
  a `filex mount --via dav` drive showed the older text too: it is Windows' own
  WebDAV client in both. [`filex mount`](CLI.md#how-the-drive-is-attached) over SMB or WinFsp
  does not do this: the next time a file is opened it is the new one.

- If mounting fails at all, make sure the **WebClient** service is running
  (`sc config WebClient start= auto && net start WebClient`). On Windows Server
  it ships only with the *WebDAV Redirector* feature installed.

- A slow first connection is usually proxy auto-detection: untick **Automatically
  detect settings** in Internet Options → Connections → LAN settings.

- **The drive's size and free space** are the disk behind the storage (for
  `/dav/` itself, your storages added up), capped by your quota - the same
  figures SFTP and NFS give ([PROTOCOLS.md → Free space](PROTOCOLS.md#free-space)).

### macOS (Finder)

1. Finder → **Go → Connect to Server…** (⌘K)
2. Enter `https://fm.example.com/dav/` and connect.
3. Authenticate with your email + password/token.

The drive appears under **Locations**; each storage is a top-level folder.

### rclone

```ini
# ~/.config/rclone/rclone.conf
[filex]
type = webdav
url = https://fm.example.com/dav
vendor = other
user = you@example.com
pass = <output of: rclone obscure "your-password-or-token">
```

```bash
rclone lsd filex:                # list storages
rclone lsl filex:depo            # list one storage
rclone copy ./local filex:depo/backup   # upload a tree
rclone mount filex: /mnt/filex   # FUSE mount (Linux/macOS)
```

### Linux (davfs2 / GNOME / KDE)

```bash
sudo mount -t davfs https://fm.example.com/dav/ /mnt/filex
# or in GNOME Files: davs://fm.example.com/dav/
# or in Dolphin:     webdavs://fm.example.com/dav/
```

> Up to 0.75.2 Dolphin could not save a file larger than 256 KB ("Connection to
> host is broken"). On Plasma 5 (KDE Frameworks 5.115), `kioclient` copying a new file
> over WebDAV waited for good in our test, whatever the file's size. That wait is in
> KDE; Plasma 6 did not show it.

## Permissions

WebDAV enforces exactly the same authorization model as the web UI:

- The `/dav/` root lists **only the storages you may see**. On an
  RBAC-enabled storage that means: at least one grant.
- On RBAC storages, per-folder/file **grants** apply: `viewer` can browse and
  download, `editor`/`owner` can also write. Paths outside your grants
  answer **404** (not 403), so the tree never leaks what exists. A storage you
  have no grant on answers **404** to a write as well.
- When the database does not answer the question about a storage, the request
  is a **503**, whether that storage exists or not: try again later. When it
  does not answer while you sign in, the answer is a **503** too, never the
  **401** of a wrong password, and the attempt does not count towards the
  sign-in limit.
- **Read-only storages** and grant levels below editor make every mutation
  (`PUT`, `DELETE`, `MKCOL`, `MOVE`, `COPY`, `LOCK`) return **403**.
- Admin accounts see and write everything (subject only to the storage
  read-only flag).

### One client, one folder

A client that should reach one folder and nothing else - a game emulator's
save sync, a camera's uploads, a backup tool - gets a key limited to that
folder (since 0.65), or an account of its own given that folder.

**A key limited to the folder** (since 0.65):

1. Under **Connections → API keys**, make a key with `read`, `write` and
   `delete`, and write the folder under **Limit to one folder** as
   `<storage>://<path>`: `depo://games/saves`.
2. Point the client at the folder itself:
   `https://fm.example.com/dav/depo/games/saves/`, your login, the key as the
   password.

The key reaches that folder and nothing else, whatever the account behind it
reaches: `/dav/` lists only that storage; above the folder, only the folders
on the way to it, each showing nothing but the next step; any other path
answers `404` to a read and `403` to a write. Inside the folder it can do what
its verbs allow, but the folder itself cannot be deleted, moved or replaced. It
never reaches more than the account: on a storage with per-item access
control, only what the account was given inside the folder. The limit names
the storage by its name, so a renamed storage leaves the key reaching nothing
until a new one is made. The same key is held to the same folder over SFTP and
FTPS
([PROTOCOLS.md](PROTOCOLS.md#the-one-thing-to-understand-first-credentials)).

⚠ The limit is a path. A symbolic link the host put inside the folder is
followed like any other entry when it stays inside the storage (the local
driver refuses one that leaves it, unless the storage follows links), so a
link to another folder of the same storage reaches that folder too. A client
cannot make one over WebDAV, SFTP or FTPS.

**An account of its own** (any version):

1. **Admin → Users → Add user**: an account with the `user` role (say
   `retroarch`), not an administrator - an administrator sees everything.
2. On the storage that holds the folder, with per-item access control on,
   give that account the folder at **Editor** (the folder's **Share** dialog
   → **People with access**), or **Viewer** for a client that only reads. A
   storage is born with access control on since 0.63; one made earlier may
   have it off ([RBAC.md](RBAC.md#a-whole-storage-for-people-and-groups) says
   how to turn it on without locking anybody out).
3. Sign in as that account once and make it a key under **Connections → API
   keys**, with `read`, `write` and `delete`. It needs no folder limit, as the
   grant already is one; before 0.65 a key with a folder limit was refused
   here.
4. Point the client at the folder itself, by the storage's uid so a rename
   does not break it: `https://fm.example.com/dav/<storage-uid>/games/saves/`,
   the account's login, the key as the password.

That account's `/dav/` lists only that storage; inside it only the folders on
the way to the one it was given, each showing nothing but the next step; any
other path answers `404`, and nothing above the folder can be written.

⚠ A storage with per-item access control **off** is open to every account by
its role, this one included. Turn it on there too, or the client can reach
those storages as well.

S3 and NFS have a credential of their own that can name one folder: an S3
access key can be limited to a bucket and a folder in it (**Connections →
S3**; with **Show folder as root** the client sees that folder as its whole
bucket, and a *virtual bucket* gives that bucket a name of the key's own,
[PROTOCOLS.md → credentials](PROTOCOLS.md#the-one-thing-to-understand-first-credentials)),
and an NFS export to a storage and a folder in it (**Connections →
NFS**, [PROTOCOLS.md → NFSv3](PROTOCOLS.md#nfsv3)).

### Encrypted folders

Inside an [end-to-end encrypted folder](E2E-ENCRYPTION.md) WebDAV takes only
files that are encrypted already. A file that is not is refused with **403**
("This folder is end-to-end encrypted, and the file was not encrypted…"), before
anything there changes; until 0.75 it was stored as it came, readable on the
server.

- It applies to a `PUT`, by all of the content (an encrypted file that something was
  added to or written into is refused, and the one that is there stays), and to a
  `MOVE` or a `COPY` that brings a readable file in from outside, alone or inside a folder,
  another encrypted folder included.
- Where the folder's names are encrypted too, a new readable name is refused, a
  `MKCOL`'s included. What is there already keeps its name.
- The `LOCK` and the empty `PUT` a program on Windows opens a file with are
  refused too, because of these answers alone the program hears
  ([below](#limits--behavior-notes)). A `LOCK` on a folder that is there is not:
  it writes nothing.
- What still goes in: encrypted content under any name, a `.fxe`, the key file
  (`.filex-e2e.json`), the file of a long name (`.fxl.name`), and with them a
  copy of a whole encrypted folder or vault. Renames within the folder, deletes
  and reads are as they were.
- An operating system's own files (`.DS_Store`, `._*`, a program's `~$` lock
  file) are not encrypted and are refused like any other.
- ⚠ Through a **mapped Windows drive** a *new* encrypted file with an ordinary
  name (from an encrypted folder whose names are not encrypted) is refused as
  well: the drive makes it empty first, and an empty file does not say what it
  will hold. Copy such a folder with a client that sends the content at once
  (`rclone copy`, `curl -T`).
- When the server cannot tell whether the folder is encrypted, the answer is
  **503** and nothing is written.

The other protocols follow the same rule
([PROTOCOLS.md → Encrypted folders](PROTOCOLS.md#encrypted-folders)).
To work in an encrypted folder use the web app; a vault opens as a drive with
[`filex vault mount`](CLI.md#filex-vault-mount).

## Limits & behavior notes

- **A save that is refused.** Windows answers a program before it sends a new
  file's content, so the program does not hear that the content was refused
  (no room, too large, a full storage) and goes on. Whichever step of a save is
  refused, the document's name ends up with the old document or the new one:
  - A file that stayed empty because its content was refused is not moved or
    copied onto a document, nor onto the name a document has just left. That is
    the step the program is told about.
  - A document the program had already moved aside, deleted or emptied for the
    new one is put back at its name when the new one is refused there. When the
    program then puts it back itself, it is told that this is done.
  - A copy that failed does not delete the document it was made onto, and the
    empty `PUT` Windows sends after some refusals does not empty it.
  - Somebody else's save that came in between stays. The old document is then
    left where the program had put it.

  Other files in the folder are not concerned, and the next save that fits goes
  through. The empty temporary file may stay. For ten seconds after a document
  was put back, a `DELETE` of it by the same person is refused (`409`, or the
  refusal's own status): the program takes it for the file it was writing. ⚠ A
  document that a program *empties* before it sends the new content comes back
  from its [version history](TRASH-VERSIONING.md): where filex keeps no
  versions, or could not keep this one, there is nothing to put back.
- **An upload that breaks off** (the connection is lost, the program is closed)
  is not stored: the file keeps the content it had, and a new one is not made.
  A `COPY` whose source cannot be read to its end is not stored either. Until
  0.75 the part that had arrived became the file, and the whole one was only in
  its versions.
- **No room, and too large.** An account with no room at all is refused (`507`)
  when it makes the file, before any content. A file over the
  [upload limit](PERMISSIONS.md) of an account is `413`; it was `507` until 0.75.
- **Blocked file types** of a [permission rule](PERMISSIONS.md) are refused with
  `403` and the type's name at the `LOCK`, the `PUT`, and a `MOVE` or a `COPY`
  onto such a name.
- **`Last-Modified` of a file saved a moment ago** is sent one second earlier.
  The header counts whole seconds, and Windows compares nothing else: without
  this, whoever read a file between two saves of one second kept the older
  content.

- **DELETE goes to the trash**, exactly like the web UI. A `DELETE` - of a file
  or of a whole collection - renames the object into the hidden
  `.filex-trash/` bucket and flags the node row; the item then appears in the
  trash listing and can be restored, and it is only destroyed for good when its
  retention ends or somebody empties the trash, and not before the
  [protection period](TRASH-VERSIONING.md#the-protection-period) is over. See
  [TRASH-VERSIONING.md](TRASH-VERSIONING.md).
  - A **collection** goes in as **one restorable unit**: restoring the folder
    brings its whole subtree back with it.
  - Trashed bytes **still count against the owner's quota** until they are
    purged - the same rule the web UI follows. Deleting over WebDAV does not
    free space; emptying the trash does.
  - The only way a WebDAV delete destroys data outright is a storage backend
    that supports neither move nor copy, since there is then no way to preserve
    the bytes. None of the shipped drivers (local, S3, SFTP, FTP, SMB, WebDAV)
    are in that category. When it does happen the item is *not* placed in the trash, so
    nothing offers a restore that could not work, and the emitted event is
    `file.deleted` rather than `file.trashed`.
- **This changed in the release that added `trash.Put`.** Earlier
  documentation described WebDAV `DELETE` as permanent. Treat a sync client's
  delete as recoverable, but note the flip side: a large
  `rclone sync --delete` run fills the trash rather than freeing space.
- **A folder's `DELETE` or `MOVE` runs to its end** once it has passed its
  checks, whether or not the client is still waiting. On an object store a
  folder is changed one object at a time; up to v0.46.0 a client that gave up
  (its own timeout, a proxy's) stopped it between two objects and left the
  folder half in the trash, or half at its new name. List the folder again to
  see the result.
- **A listing is whole or it fails.** A file deleted while its folder is being
  listed is left out; when the storage or the database does not answer, the
  `PROPFIND` fails instead of answering with fewer files, because a one-way
  sync client deletes its copy of what is missing. A listing that breaks off in
  the middle is a `207` whose XML is not valid: take it for the failure it is.
  A folder that holds a dead mount (a crashed rclone or sshfs) fails so too;
  the explorer lists it, with a warning on the mount.
  A folder the server's own system account may not read (`EACCES`) answers a
  `PROPFIND` for its contents with a `403`.
  ⚠ **One exception:** inside the folder asked for, a folder that account may
  not read is listed like any other, and a `Depth: infinity` listing shows it
  without its contents. filex cannot tell a client about it there, so check
  the permissions on the disk before you mirror such a folder with a client
  that deletes.
- **A `MOVE` or a `COPY` onto a file that is being written** waits for that
  write. After two minutes it answers `503`, and both files are as they were.
- **Cross-storage MOVE is not supported** (drivers can't rename across
  backends) - the server answers `502`; do COPY + DELETE instead. COPY
  across storages works (it streams through the server).
- Uploads are **spooled server-side** and written to the backing driver as a
  whole object on close - very large files need matching temp-dir space on
  the filex host.
- Locks are kept in filex's **database**: they survive a restart, and filex
  processes that share a database share them. The storage's name and its uid
  lead to the same lock. They are the same locks the
  [file lock API](API.md#file-locks) gives out. filex does not arbitrate
  concurrent edits beyond them: the web page, S3 and SFTP do not ask a lock.
- A lock lasts **one hour at most** without a renewal. A client that asks for
  more, or for a lock without an end (`Timeout: Infinite`, or no `Timeout`),
  gets one hour and is told so in the answer; RFC 4918 leaves the time to the
  server, and a client renews its lock before that. Until v0.74.3 a lock
  without an end stayed until `UNLOCK`, for good when its program crashed.
- A folder **with somebody else's lock in it** cannot be deleted, moved or
  replaced over WebDAV: `423`, and nothing is changed. Your own locks in it do
  not stop you. The folder's owner and an administrator can end the lock:
  `POST /api/files/locks/break` ([API.md](API.md#file-locks)).
- When the database cannot say who holds a lock, a save **without** a lock token
  goes on; a `LOCK`, an `UNLOCK` and a request that presents a token are `503`,
  and so is a `DELETE` or a `MOVE`. The client tries again.
- One account holds **500 locks** at most at a time
  ([`FILEX_FILE_LOCKS_PER_USER`](CONFIGURATION.md)); the next `LOCK` is `423`.
- **Upgrading from v0.74.3 or older:** locks used to be in
  `<data>/dav/dav-locks.json`. The first start carries the live ones over with
  their tokens, so a document that is open during the upgrade can still be
  saved. The file is left where it is, with `dav-locks.json.imported` beside
  it. **Going back to an older version:** that version reads the file as it was
  on the day of the upgrade and knows nothing of the locks taken since: an open
  document may then answer its next save with `412`, and has to be opened
  again. Delete the file before starting the older version if old locks turn up
  on files nobody has open.
- A lock **ends with what it is on**: a `DELETE` ends the locks on what it
  deleted and on everything below it, a `MOVE` those on what it moved (a lock
  never travels to the new name). A lock on a folder above stays, a delete
  that stopped half-way ends only the locks of what is gone, and a file put in
  the place of a locked one is under that lock. Up to v0.72.0 the lock stayed
  on the empty name until it ran out, so a program's *Save as* onto a mapped
  Windows drive failed with `423`.
- Whoever holds a file's lock may rename the file to a name **nobody has
  locked**, presenting that one token; up to v0.72.0 this was `412`, which is
  what Windows' `ReplaceFile` ran into.
- ⚠ A file deleted or moved **outside WebDAV** (the web page, S3, SFTP, MCP)
  keeps its lock until `UNLOCK` or its timeout: the program that has it open
  can still save it back. Until then others get `423` at that name over
  WebDAV; the other protocols do not ask WebDAV locks.
- The filex-internal buckets (`.filex-trash`, `.versions`, `.thumbs` and the
  desktop app's open-with working area `.filex-open`) are hidden and
  unreachable over WebDAV.
- Changes made over WebDAV are indexed **best-effort right away** (node
  cache, search, thumbnails); if anything hiccups, the storage's scheduled
  sync run reconciles later.
- A `PUT` also **announces itself** on the realtime socket, so a browser with
  that folder open sees the file appear (measured at 21 ms from the write).
  ⚠ Before v0.34.0 the whole `/dav` surface was silent: the row and the index
  were correct, nothing was broadcast, and an open explorer - which does not
  poll while its socket is healthy - never showed the file at all
  ([REALTIME.md](REALTIME.md)).
- ⚠ A `PUT` over an **existing** path emits `file.updated`; a `PUT` that
  creates a file emits `file.uploaded`. Until v0.34.0 both were
  `file.uploaded`, so a webhook that wanted only new arrivals could not have
  one ([NOTIFICATIONS.md](NOTIFICATIONS.md)).
- ⚠ A `PUT` that replaces a file over WebDAV **does** take a version snapshot
  first; the same operation over SFTP, FTPS or NFS does not. See
  [TRASH-VERSIONING.md](TRASH-VERSIONING.md#what-triggers-a-snapshot).
- A program that **saves by replacing the document** (Excel and Word through
  rclone, an editor that writes a new copy and `MOVE`s it over the document
  with `Overwrite: T` or without the header, as macOS does, Windows'
  `ReplaceFile`) keeps the document: its row,
  versions, shares and comments stay, what it held becomes its newest version,
  and the temporary copies do not stay behind in the trash. What counts as such
  a save:
  [TRASH-VERSIONING.md](TRASH-VERSIONING.md#programs-that-save-by-replacing-the-file).
- Multi-tenant installs: `/dav` is **tenant-scoped**. The scope comes from the
  authenticated user's provider - not the request Host - so it matches what
  the JSON API and the web UI apply. A caller sees only their own provider's
  storages in the root, and any path under another provider's storage answers
  `404` (a foreign storage is indistinguishable from one that isn't there).
  Admins of the **supertenant** provider stay confine-exempt and see
  everything; `role: admin` on a regular tenant means admin *of that tenant*.
  Suspended-tenant users are refused at login. The Host does decide which
  tenant a sign-in is for: on acme's address `alex` is acme's alex, and
  `beta/alex` there is refused.

  Before this, `/dav` resolved storages globally by name, so any tenant admin
  could list, read, write and permanently delete every other tenant's files.
