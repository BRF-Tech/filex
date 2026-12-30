# Protocols - reaching filex without a browser

filex speaks a protocol in **two directions**. Whatever it can connect *to*, it can also
be reached *as*:

| Protocol | filex connects to it (storage driver) | filex is reachable as it (server) |
|---|---|---|
| Local disk | ✅ | - (it *is* the disk) |
| S3 | ✅ | ✅ **on by default** (`FILEX_S3=0` to switch off) |
| SFTP | ✅ | ✅ `FILEX_SFTP=1` - off by default |
| FTP / FTPS | ✅ | ✅ `FILEX_FTPS=1` - off by default, explicit TLS unless the server allows plain FTP |
| WebDAV | ✅ | ✅ `/dav`, **on by default** |
| NFSv3 | - (mount it on the host and use the local driver) | ✅ `FILEX_NFS=1` - off by default |
| SMB / CIFS | ✅ | ❌ - see [Why no SMB server](#why-there-is-no-smb-server) |
| HTTPS (`filex mount`) | - | ✅ always, no server-side switch |

## Quick start

1. **Switch on what you need.** S3 and WebDAV are on already; SFTP, FTPS and NFS
   each take one variable ([Turning them on](#turning-them-on)). Set
   `FILEX_SECRET_KEY` before anybody mints an S3 access key.
2. **Open Connections** - the entry in the file explorer's navigation panel, on
   every surface that draws it (the web app, the desktop app, any embed); admins
   also reach it from *Connections* in the admin menu (*Apps and connections*). It
   builds every command from *this* deployment - its host, its port, your login -
   and mints the credential the protocol takes ([below](#the-one-thing-to-understand-first-credentials)).
3. **Paste the command into your client.** This page is the map; that panel is the
   thing you copy from.

---

## The one thing to understand first: credentials

Each protocol has a credential you can revoke **on its own**, without touching your
password and without disturbing the others.

| Protocol | What you present | Where it is minted |
|---|---|---|
| S3 | access key id + secret (SigV4) | Connections → S3 |
| SFTP | your login + an **API token** as the password, or a registered **SSH public key** | Connections → SFTP |
| FTPS | your login + an **API token** as the password | Connections → FTPS |
| NFSv3 | **the export path itself** - it carries 32 bytes of entropy | Connections → NFS |
| WebDAV | your login + an **API token** as the password | any token |
| `filex mount` | `FILEX_URL` + an **API token** | any token |

Wrong **passwords** over SFTP, FTPS and WebDAV count against the same
[sign-in attempt limit](CONFIGURATION.md#sign-in-attempt-limits) as the web form:
past it the account (or the address) is locked, WebDAV answers `429` with
`Retry-After`, and FTPS / SFTP simply refuse. When many logins of one account or
address arrive together, some wait their turn for up to ten seconds; one whose
turn does not come gets `503` over WebDAV and a closed connection over FTPS /
SFTP, and is not counted. An API token is not a password
attempt and is never counted. ⚠ But while that name or that address is locked,
a token given as the password is refused too: somebody else's wrong guesses can
pause a token mount for as long as the lock lasts (up to 15 minutes with the
default settings). A registered SSH key is not affected. The counters are the
web form's own - one set, decided in the server's memory and written through to
the database. The address
counted is the socket's peer on FTPS and SFTP; on WebDAV, which arrives through
the web server, it is read through the [trusted
proxies](CONFIGURATION.md#trusted-proxies) (by default `auto`: this machine
and, in a container, the other containers on its network).

Every credential in that table is a **person's** - mint them while signed in as
yourself, or from a `user` API token. An *app* token (a host app's proxy, a bot)
is refused by all four self-service credential surfaces (API tokens, S3 access
keys, SSH keys, NFS exports); its explorer does not show the **API keys** entry,
and "Connections" keeps the guides but replaces the mint forms with a line
saying this session cannot create credentials. See
[MCP.md → Token kinds](MCP.md#token-kinds---user-vs-app).

Your login is your **username** if you have set one, otherwise your email. Both work
everywhere; an `@` in an SSH or FTP login has to be quoted in most clients' config files,
which is what usernames are for.

Your **account password** is accepted too, wherever the table says "API token" - a token
is simply the credential you can revoke without changing your password. On an install with
[LDAP/AD](LDAP.md) that includes the **directory** password, and with a Windows or Linux
(PAM) provider ([OS-LOGIN.md](OS-LOGIN.md)) the **operating-system** password: every such
provider that is running is asked in turn when the local users table cannot judge the
password, and a successful check is cached for five minutes because these protocols present
the credential on every request. Operators switch that off per provider with its
`protocol_login` setting (Admin → Sign-in methods; `auth.ldap.protocol_login: false` for
LDAP configured from the config file). S3 and NFS never take a password - they use access
keys and exports.

> ⚠ **An account with 2FA enabled cannot use its password on any of these.** None of
> these protocols has a channel for a second factor, so accepting the password would make
> each of them a documented 2FA bypass. Mint a token (or a key, or an access key) -
> that is the app-specific-password pattern, and each one is individually revocable.

> ⚠ **Revoking reaches sessions that are already open.** Deleting a token, disabling a
> key or revoking an export cuts the SFTP/FTPS connection it opened and stops the NFS
> mount within about half a minute - not only the *next* login. A new account password
> does the same to the connections the old one opened, and the old one is refused from
> then on. Which sign-in ends when: [BACKEND.md](BACKEND.md#what-ends-a-sign-in).

### Multi-tenant installs: the realm

Skip this on a single-tenant install: there a user name is only a user name, and
`acme/alex` is a name nobody has.

On a [multi-tenant](MULTI-TENANCY.md#realms-which-tenant-a-sign-in-is-for)
install two tenants may each have an `alex`, so a password sign-in has to say
**which tenant** it is for before an account is looked up. A protocol says it the
way the web page does - by the **address** the client reached - when it carries
one; when it carries none, the user name says it as **`realm/name`**:

| Protocol | The tenant comes from | Example |
|---|---|---|
| WebDAV | the `Host` the client connected to (the web page's own resolver) | map `https://files.acme.example/dav/` as `alex` |
| WebDAV on the platform's address, or for a tenant with no address of its own | the user name | `acme/alex@acme.example` |
| FTPS | the name the client sent in the TLS handshake (SNI) | connect to `files.acme.example` as `alex` |
| FTPS, a client that sends no SNI (or connects by IP) | the user name | `acme/alex` |
| SFTP | the user name - always | `acme/alex`, `acme/alex@acme.example` |

- **Where no address names a tenant** (SFTP always, FTPS without SNI, the
  platform's own address), a bare name is the platform's own tenant. `/alex`
  says the same outright.
- **An address and a realm that disagree are refused**: `beta/alex` on acme's
  address is not beta's alex, it is nobody. So is a realm nobody has. Both are
  answered - and counted - exactly as a wrong password.
- The lookup never leaves the tenant: in realm `acme`, a bare `alex` is looked
  up as the address a directory would have given it (`alex@acme.local`), then
  as a username; a name typed as an e-mail address is looked up as typed and
  nothing else. Only acme's accounts can match.
- **Why SFTP needs the realm in the name.** SSH has no equivalent of HTTP's
  `Host` or TLS's SNI: the client never tells the server which name it dialled,
  so `sftp alex@files.acme.example` and `sftp alex@files.beta.example` arrive
  identically. Only the user name can carry the tenant. (FTPS can read SNI
  because its control channel is TLS; a plain FTP client sends no name and writes
  the realm like SFTP does - see [FTPS](#ftps).)
- **A token or a registered SSH key needs no realm.** The credential belongs to
  one account, and the tenant is that account's: `alex` with acme's token or
  key signs in as acme's alex. A realm that *is* written must be the
  credential's own - acme's key as `beta/alex` is refused.
- FTPS on a tenant's own address needs a certificate valid for that name if the
  client verifies it (one certificate can carry every tenant's name).
- **The CLI** - `filex client login`, whose session `filex sync` and
  `filex mount` use too - takes the realm as `--realm acme` on the platform's
  address and follows the web page's handoff to a tenant's own address
  ([CLI.md](CLI.md#multi-tenant-servers-the-realm)); with an API token
  (`FILEX_TOKEN`) it needs none.
- The [sign-in attempt limit](CONFIGURATION.md#sign-in-attempt-limits) counts
  `<realm>/<name>`: `acme/alex`, `alex` on acme's address and the web form's
  `alex` in realm acme are one counter; beta's `alex` is another.

*Connections* prints your login already written this way: a tenant account's
SFTP / FTPS login is `realm/username`, and its WebDAV user `realm/e-mail`.

A **token carries its verbs** onto every protocol: signed in with a token as the
password (WebDAV, SFTP, FTPS), or through an S3 access key or an NFS export
minted from a token, `read` lists and downloads, `write` creates, changes,
renames and moves, `delete` removes - so a `read` token is a read-only mount.
A key or export minted from a browser session carries every verb.

A token **carries its folder** too. A token limited to one folder (**Limit to
one folder**, a `root:` scope) is held to it over WebDAV, SFTP and FTPS since
0.65, as an S3 access key limited to a folder and an NFS export are: the
client sees only that storage, above the folder only the folders on the way to
it (each listing nothing but the next step), and nothing outside the folder is
read or written; the folder itself is not deleted or renamed. Before 0.65
WebDAV, SFTP and FTPS refused such a token at sign-in. Setting one up for one
client: [WEBDAV.md → One client, one folder](WEBDAV.md#one-client-one-folder).

An **S3 access key confined to a folder** can go one step further. Without
**Show folder as root** the confinement is an IAM-style filter: the client
sends the object key it already knows (`backups/host/a.tar`), and filex only
refuses keys outside the folder. With it the folder becomes the client's root:
the client writes `host/a.tar`, filex stores it below the configured folder,
and listings, their continuation tokens and markers, and multipart answers
never show the folder prefix. Copy sources and destinations are addressed
relative to the root the same way, and the root holds whether the client
names the bucket by its name or by the storage's uid. Escape is still refused
rather than rewritten away: a key with an empty, `.` or `..` part is
`400 InvalidArgument`, and the key reaches no other bucket. This is for
applications that treat a bucket as their whole namespace: several such
applications can share one bucket, one confined root each, without changing
their object keys.

The option appears under **Connections → S3** once a bucket and a folder are
chosen, and the key list marks such a key *rooted*. It needs a bucket and a
folder written as a plain path (`apps/rating`, not `apps//rating`); a root
mount of a whole bucket would be indistinguishable from no confinement at
all. A key minted from a token limited to a folder is rooted at that folder.
The API field is `chroot` ([BACKEND.md](BACKEND.md#getpost-apiauths3-keys-)).

![Connections, S3, Access keys: a new key's bucket and folder chosen with Show folder as root ticked and what it does said under it, and a rooted key in the list](https://filex.sh/shots/s3keys/s3-key-root-1440.b4d117632096.png)

A key can also answer to a **bucket name of its own** (a *virtual bucket*,
0.67, GitHub #161). An application that expects a bucket of its own, `agp`,
can then be handed one folder of a shared bucket without knowing it: the
client addresses `/agp/<key>` path-style or `agp.<host>/<key>` virtual-hosted,
and filex translates the name back to the key's bucket right after the
signature is verified, before the folder confinement and root mounting
above apply. While the name is set it is the only one the key answers to: the
backing bucket's own name, its storage uid and every other bucket are
**NoSuchBucket**, and ListBuckets lists the virtual name alone, so nothing
the client is told names the shared storage. Listings, multipart answers and
copy sources speak the virtual name throughout. Without **Show folder as
root** the name is a pure rename: the client still sends full object keys
(`agp/a.json` under the folder `agp`), only the bucket changes.

The name is chosen beside the bucket under **Connections → S3** and the key
list shows it with the bucket it stands for (`agp → apps/agp`); the
connection guide then writes it into every command it gives for that key.
It follows S3's rule for a bucket name, so every client can address it in
both styles: 3 to 63 lowercase letters, digits and hyphens, a letter or digit
at each end, no dot (`app-logs`, not `App.Logs`). It needs a bucket, is never
that bucket's own name and is never shaped like a storage uid; anything else
is refused with `s3_key_virtual_bucket_invalid`
([API-ERRORS.md](API-ERRORS.md)). The API field is `virtual_bucket`
([BACKEND.md](BACKEND.md#getpost-apiauths3-keys-)).

![Connections, S3, Access keys: a key that answers to the virtual bucket ratings listed with the bucket and folder it stands for and its rooted pill, and a new key's virtual bucket name typed beside its bucket with the rule said under the form](https://filex.sh/shots/s3keys/s3-key-virtual-1440.8558b0935739.png)

On top of
that the **account's permissions** apply: `access.webdav`, `access.sftp`,
`access.ftp`, `access.s3` and `access.nfs` decide who may use each protocol at
all, and the file permissions each operation
([PERMISSIONS.md → Where each permission is enforced](PERMISSIONS.md#where-each-permission-is-enforced)).

---

## What every protocol shares

A backend in **neither** column of the table at the top can still be mounted: a
[storage plugin](PLUGINS.md) is a separate program that teaches filex a backend
it does not ship, and a storage on one is served over every protocol in the
right-hand column exactly like a built-in - WebDAV, SFTP, FTPS, NFS and the S3
endpoint each have a test against a live plugin. ⚠ When such a plugin is down,
those surfaces answer an **error**, never an empty listing: a mirroring client
that saw an empty success would delete the user's local copy.

Everything lands in the **same tree**, with the same RBAC grants, the same trash,
the same quota, the same search index and the same file events as the web UI (the
notification history and the webhooks, with the protocol in `meta.origin`; a file's
upload, change, move or deletion is not written to the Audit log from any of them)
and the same **file activity log** (0.72): every file created, changed, deleted,
renamed, moved or copied, every folder made and every download over WebDAV, S3,
SFTP, FTPS and NFS is a row on *Admin → File activity*, with the protocol, the
account, the credential (`token:<label>`, `s3:<access key>`, `ssh-key:<name>`,
`nfs-export:<label>`) and the client's address. A download is one row per file
read from its first byte, however many pieces the client asks for; over NFS,
which has no open and close the server sees, one per file per ten minutes,
with the address the export was first mounted from
([ADMIN-PANEL.md → File activity](ADMIN-PANEL.md#file-activity)). Those
grants are filex's own (per person, group and folder): filex talks to each storage as a
single service account and does not map the disk's POSIX bits or ACLs to filex users.
A file uploaded over FTPS is thumbnailed, indexed and counted exactly like one dropped
in the browser, because every protocol writes through the same funnel, and it
**announces itself** on the realtime socket, so a browser with that folder open
sees it appear rather than finding out on its next navigation
([REALTIME.md](REALTIME.md)). ⚠ A write over any of these protocols that **replaces**
an existing file emits `file.updated`, not `file.uploaded` - worth knowing if you have
a webhook watching protocol traffic ([NOTIFICATIONS.md](NOTIFICATIONS.md)).

A rename (or MOVE) and a delete over any of them keep out of the storage scan's way
the way the web UI's do: the bytes and the rows that follow them go under the
storage's row gate, so a scan running beside the client never sees a folder at its
new name with its rows at the old one, and never drops a trashed file's row - and the
trash entry it could be restored from - before the rename or delete has written it.
A client that gives up while the verb waits for the gate changes nothing, and a MOVE
or rename that waited refuses a file that landed on its name meanwhile instead of
replacing it ([ARCHITECTURE.md → The row gate](ARCHITECTURE.md#the-row-gate)).

A program that **saves by replacing the document** - it writes a new copy and renames
it over the document (an editor over sshfs, rclone), or moves the document aside, puts
the new copy on its name and deletes the old one (Excel and Word through a WebDAV
mount) - keeps the document over WebDAV, SFTP, FTPS and NFS: its row, versions, shares
and comments stay, what it held becomes its newest version (over SFTP, FTPS and NFS the
rename takes a snapshot whether or not a write over the file there does), and the temporary
copies do not stay behind in the trash. The S3 gateway is not included: S3 has no rename
([TRASH-VERSIONING.md](TRASH-VERSIONING.md#programs-that-save-by-replacing-the-file)).

A **new name** follows the same rule on every protocol as in the web UI: an
empty name, a `/` or `\`, a NUL or other control character and a name of only
dots are refused, everything else is kept byte for byte, and a name too long
for the storage is answered "name too long" in the protocol's own words
([File names](FILE-NAMES.md)). A file that already carries such a name is still
read, overwritten and removed. **Removing a folder** (`RMDIR`, `RMD`, an S3
`DELETE` of `folder/`) removes only an empty one: a folder that still holds
files answers "directory not empty" (S3: `204`, and the folder stays, as on
S3), and a file-removal command (SFTP `REMOVE`, FTP `DELE`) never removes a
folder ("is a directory"). NFS says both in fewer words than the others
([known limits](FILE-NAMES.md#known-limits)).

**A write over the owner's quota** is refused before its bytes reach the storage,
in each protocol's own words: WebDAV `507 Insufficient Storage`, the S3 gateway
`413 EntityTooLarge`, FTPS `552` ("exceeded storage allocation"), NFS
`NFS3ERR_DQUOT` ("Disk quota exceeded"), and SFTP `SSH_FX_FAILURE` with the
message *quota exceeded*, because SFTP v3 has no quota status. Before 0.67 FTPS
answered `550` and NFS `NFS3ERR_IO`, a failing disk that a client retries
([Quotas](QUOTAS.md#a-quota-and-the-storage-limit)). **A failure of the server's
own** (an object store or a share refusing for its own reasons) is answered as
one and never in the storage's words, which name buckets, keys and paths on the
server: FTPS says `internal error (request id <id>)` and logs the storage's
error under that id, SFTP a bare `SSH_FX_FAILURE`, NFS `NFS3ERR_IO`.

⚠⚠ **One thing is not shared: version history.** WebDAV and the S3 gateway take a
pre-write snapshot; **SFTP, FTPS and NFS do so only on a storage that asks for it**
(**Keep versions of files overwritten over SFTP, FTPS and NFS** on its page,
`"protocol_versions": true` in its `config`; off by default, because each version is a
whole copy and uses additional disk space). While it is off, an overwrite over those
three destroys the previous bytes silently. See
[TRASH-VERSIONING.md](TRASH-VERSIONING.md#what-triggers-a-snapshot).

⚠ **Nor the catalogue's "unavailable" mark.** An entry the
storage could not answer for is listed in the explorer with a warning and
refused on every filex surface - the explorer, the REST and AI/MCP APIs - with
`409 ENTRY_UNAVAILABLE` ([PLUGINS.md](PLUGINS.md#an-entry-your-stat-cannot-answer-for)).
WebDAV, SFTP, FTPS, NFS and the S3 gateway serve the storage driver directly and
never read that mark: a client of theirs meets whatever the storage itself
answers for the path.

**A file read over WebDAV or the S3 gateway** (`GET`, `HEAD`) carries the headers
every file filex serves from its own address carries: the type it is answered
with (over S3 the one recorded for the object, over WebDAV the one its name
implies), `X-Content-Type-Options: nosniff`, and for a kind a browser would run
as a page (HTML, SVG, XML, a type with several values, anything unknown)
`Content-Security-Policy: sandbox; default-src 'none'…`. A `/dav` address or a
signed S3 address opened in a browser therefore shows such a file as an inert
document, never as a page of filex; clients of the protocols read the bytes and
the type and ignore the policy. This holds on `/s3` and on a dedicated
`FILEX_S3_DOMAIN` alike. ⚠ The one exception is opt-in, per storage, and off by
default: a [public read-only bucket](#public-read-only-bucket) whose
administrator turned on
[its pages on the S3 address](#pages-that-run-on-the-s3-address) is answered on
the dedicated S3 host with its recorded `Content-Type` and `nosniff` but
without the inert policy. It never reaches `/s3` on the app's host, nor a
storage that is not public.

Every one of them addresses a storage the same way - the first path segment, or the
bucket over S3 - and every one accepts either the storage's **name** or its immutable
**uid**. Give a machine the uid and the mount survives a rename; the rule is one function
(`internal/storageref`) rather than five, so there is no protocol where only one of the
two works. See [STORAGE.md](STORAGE.md#editing-a-storage-afterwards).

**A storage you may not see answers as one that does not exist**, on every one of them.
When the database does not answer the question about a storage, that is a **failure** and
never "not there", which a sync client reads as deleted: `503` on WebDAV,
`SSH_FX_FAILURE` on SFTP, `550` with *internal error* and a request id on FTPS,
`NFS3ERR_IO` on NFS (a listing answers `NFS3ERR_ACCES`, because the NFS library filex
uses can say no other failure there), `500 InternalError` on S3. The list of storages
fails too, instead of leaving one out.
A **sign-in** it does not answer is a failure as well, never "wrong password": `503` on
WebDAV, `500 InternalError` on S3, `MNT3ERR_SERVERFAULT` on an NFS mount, and SFTP and FTPS
end the connection. It does not count towards the sign-in limit or the SFTP address ban.
An entry the disk names and cannot describe (a dead mount, a disk error) is listed with a
size of 0 bytes over SFTP, FTPS and NFS, and opening it is an error.
⚠ On NFS one window is left: when the database stops answering between the two lookups
of one `LOOKUP`, the client is told "no such file" once.

### Encrypted folders

Into an [end-to-end encrypted folder](E2E-ENCRYPTION.md) every protocol takes
what is encrypted already, and refuses the rest before anything there changes.
⚠ Earlier versions stored such a file as it came, readable on the server; a
script that sends plain files into an encrypted folder now fails.

- Judged: the whole file, when it is written, or brought in by a rename or a copy
  (every file of a folder that is); and, where the folder's names are encrypted,
  each new name, a folder's included.
- **An encrypted file is replaced, never changed in part.** Text added to its end,
  written into the middle of it, or a file cut short is refused on every
  protocol, and the encrypted file stays as it was: an SFTP append or a write at
  an offset, FTPS `APPE` and `REST`, an S3 object or its parts, `echo >>` on an
  NFS mount. filex knows such a file by its length, by readable text in it, and by
  its having the header of the file that is there with other content.
  ⚠ [What that cannot tell](E2E-ENCRYPTION.md#what-the-server-can-tell-without-the-key).
- What goes in: encrypted content, a `.fxe`, the key file (`.filex-e2e.json`), the
  file of a long name (`.fxl.name`), and so a copy of a whole encrypted folder or
  vault, also through a client that uploads under a temporary name and renames
  (`rclone`, WinSCP, `rsync`). Renames within the folder, deletes and reads are
  as they were.
- A file that is there is not replaced by an empty one.
- ⚠ **Some clients delete the old file first, by a request of their own**: `rclone`
  with `--inplace` over SFTP and FTPS, and `mv` from another disk onto a file on
  an NFS mount. filex cannot know what will follow. When the new content is then
  refused, nothing is at the name, and **the old file is in the trash**: restore it
  there. A client that uploads under a temporary name and renames does not
  do this.

| | The answer | The reason |
|---|---|---|
| WebDAV | `403` ([more](WEBDAV.md#encrypted-folders)) | in the body |
| SFTP | `SSH_FX_PERMISSION_DENIED` | the status message |
| FTPS | `550`, once the transfer is over | the reply line |
| S3 | `403 AccessDenied`; a multipart upload at part 1, and again at completion | `<Message>` |
| NFS | `NFS3ERR_ACCES`; a write `NFS3ERR_IO` ("Input/output error") | NFS carries no text: a notification to the export's account, and the server's log |

The reason is in the account's language, and says what to do: unlock the folder
on the web page or in the app and upload there, or encrypt a folder with
[`filex encrypt`](CLI.md#filex-encrypt---make-a-folder-an-encrypted-folder) and
send that. When the server cannot tell whether the folder is encrypted, nothing
is written and the answer is a failure to try again (S3 `503`, WebDAV `503`,
SFTP `SSH_FX_FAILURE`, FTPS `550`, NFS `NFS3ERR_IO`).

⚠ **NFS** makes a file empty and sends its content after. A new file whose
content is refused is therefore empty for some seconds, then it is removed. The
parts of a file can come in any order: what comes before the first bytes is held
back on the server until they are there, and when they do not come within two
minutes (a copy that was cut off) it is dropped, and the empty file with it. NFS
does not say when a copy is finished either: for one minute after its last part a
new encrypted file takes more parts, readable ones excepted; after that it is not
changed any more, and a copy that stopped for longer has to be started again.
A program is told that a write was refused when it closes the file, and a shell
does not look: `echo >>` onto an encrypted file ends without an error, and the
file is as it was. And a
file with content is not emptied, so `cp` over an encrypted file is refused even
when the new content is encrypted: use `cp --remove-destination`, or write
beside it and rename (`rsync` does).

### Free space

Every surface that can be asked how much room there is gives the same answer: SFTP's
`statvfs` (`df`, WinSCP, Mountain Duck), FTPS's `AVBL`, NFS's `FSSTAT`, WebDAV's quota
properties (the free space of a mapped Windows drive) and `filex mount`.

- **Inside a storage** it is what that storage is on: the disk of a local storage (or
  another disk mounted on a folder inside it), an SMB share's volume, the disk of an SFTP
  server that answers `statvfs`, the quota a WebDAV server reports. *Used* is the disk's
  own, other programs' files included, because they take the same room.
- **At the root**, the folder that lists the storages, it is those storages added up,
  with a disk two of them share counted once. A client that maps the whole server as a
  drive asks about the root.
- **Your quota**, when you have one, caps both: you can write the smaller of what your
  quota has left and what the disk has free.
- A storage nothing can measure (an S3 bucket, a server that does not say) is left out of
  the sum. When nothing at all can be measured and you have no quota, the answer is a
  large empty disk, never zero: clients read zero as full and refuse to copy.

The figures are kept for 30 seconds, so a client that asks on every folder it opens does
not reach a remote share each time.

---

## S3

`FILEX_S3=1`. A bucket **is** a storage: `main`, `photos`, `archive` are what
`ListBuckets` returns, filtered to the ones you can see.

- SigV4 verified against the SDK's own signer, so the clients that matter agree byte for
  byte. Tested against **aws-cli, rclone, restic, mc and s3fs**.
- `ListObjectsV2` **and V1**, delimiters and `CommonPrefixes`, real `Range` requests,
  composite ETags, `x-amz-meta-mtime`, multipart uploads on filex's own staging area,
  the modern `x-amz-checksum-*` contract (header *and* trailer), and directory markers so
  `mkdir` works over `s3fs`.
- `aws-chunked` bodies (`STREAMING-…` payloads) are decoded, their chunk signatures
  verified, and held to the `x-amz-decoded-content-length` they declare: that number is
  what the quota and the per-file limit are asked with, so a body (or a part) that is
  longer or shorter is refused with `400 IncompleteBody` and nothing is kept. The
  catalogue records the size that landed on the storage.
- Path-style and virtual-hosted addressing both work.
- A failure of the server's own is answered as AWS S3 answers one: `500
  InternalError`, *We encountered an internal error. Please try again.*, and a
  request id - in the `x-amz-request-id` header and the body's `RequestId`: the
  client's own `X-Amz-Request-Id` when it sent one, a fresh one otherwise. The
  error's text, which can name the storage's place on the server's disk and,
  for a key confined to a folder, the folder the key hides, is never in the
  answer: it is in filex's log under the same `request_id`. A version snapshot
  that failed before an overwrite is `503 ServiceUnavailable` the same way.

> ⚠ **Give the endpoint its own hostname** (`FILEX_S3_DOMAIN=s3.example.com`) if you can.
> Without one it lives under `/s3`, and a client pointed at the application root gets the
> web app's HTML - rclone reports *"XML syntax error on line 10"*, which says nothing
> about what is wrong. Never point `FILEX_S3_DOMAIN` at the host the app itself serves.

**Under a base path** ([filex served under a sub-path](DEPLOYMENT.md#serving-filex-under-a-sub-path),
`FILEX_BASE_PATH=/filex`) the path-style endpoint is `https://example.com/filex/s3`
and works as it does at the root: the client signs `/filex/s3/<bucket>/<key>`, and
filex verifies the signature against exactly that path - the one the client sent -
though the prefix is taken off before the request is routed. Tested with the AWS
SDK's own signer, header- and query-signed (presigned URLs). The reverse proxy
must pass the path unchanged: a proxy that strips or rewrites it changes what was
signed and every request answers *SignatureDoesNotMatch*. A dedicated host
(`FILEX_S3_DOMAIN`) is served at its own root, never under the app's base, and
is not affected by it.

**A key for one application.** An access key can be limited to one bucket and
a folder in it. With **Show folder as root** that folder is the whole bucket as
the client sees it: `aws s3 ls s3://main/` lists the folder's contents, and
nothing names the folder (see
[credentials](#the-one-thing-to-understand-first-credentials)).

### Public read-only bucket

A storage can be made public: **Public (read-only over S3)** on its storage
page, or `"public_access": "read"` in `PATCH /api/admin/storages/{id}`
(`""` makes it private again; nothing else is accepted). Then anybody, with no
access key, may `GET` or `HEAD` an object in it by path-style or
virtual-hosted address, with the same `Range`, `ETag`, `Last-Modified`,
`Content-Type` and inert-content headers a signed read carries. **The storage's access rules
([RBAC](RBAC.md)) no longer protect reading there**: an unsigned read asks no
grant, and a person refused a file by RBAC can read it by leaving the
signature off. Keep only files meant for everybody in a public storage.

Nothing else is opened: bucket listing and `HeadBucket`, sub-resources,
multipart, uploads, copies and deletes all answer `AccessDenied` to an unsigned
request. filex's own bookkeeping trees (below) stay unreadable. A request that
carries signing material but fails verification is never treated as
anonymous. Signed access keys keep their normal permissions, so an
application can still write into a public storage with its own key, and a
signed read is still judged by the key's account. The setting is off by
default and applies to a whole storage: use a dedicated storage for a public
bucket.

Who may change it - the server decides, the switch only shows its answer
(`can_set_public_access` on `GET /api/admin/storages/{id}`):

- the install's administrators (account role **admin**); an account with
  delegated admin permissions (`admin.users`, `admin.grants`, ...) may not;
- on a [multi-tenant](MULTI-TENANCY.md) install, an administrator of the
  platform's own tenant on every storage, and a tenant's administrator only on
  the tenant's own storage - one linked to that tenant and to no other. A
  storage shared with another tenant answers `403 public_access_shared`, one
  being created or not linked yet `403 public_access_unlinked`.

Each change is on the Audit page, on the storage's `storage.create` /
`storage.update` row: who, which storage, and `public_access` before and
after (`private` / `public`). An unsigned request resolves the bucket by the
storage's name or uid, both unique across the install, so it works the same on
a multi-tenant install.

#### Pages that run on the S3 address

A public storage can also let its pages run: **Run its pages and scripts on the
S3 address**, under the public switch on its storage page, or
`"public_active_content": true` in the storage's `config`
(`PATCH /api/admin/storages/{id}`; `false` or leaving it out turns it off, and
any other value answers `400`). It is for a storage that is a site's asset
origin - lesson HTML, scripts, SCORM packages another site embeds. It is
**off by default**: without it, a public storage's HTML, SVG and scripts are
answered inert like every other file filex serves.

With it on, an object read on the dedicated `FILEX_S3_DOMAIN` host (path-style
or virtual-hosted, signed or not) carries its recorded `Content-Type` and
`X-Content-Type-Options: nosniff` but no `Content-Security-Policy`, so the
browser runs it. Nothing else changes: the same object under `/s3` on the app's
own host keeps the inert policy (there it would run as a page of filex), and a
storage that is not public never has the switch - turning the storage private
drops it, and making it public again starts inert. Without `FILEX_S3_DOMAIN`
the switch changes nothing.

An answer that lets a page or script run is never kept: it carries
`Cache-Control: no-store`, and a conditional `GET` (`If-None-Match`,
`If-Modified-Since`) gets the whole object, never `304`. The policy is not
part of the object's `ETag`, so a copy a browser or a proxy kept while the
switch was on would otherwise go on running after it is turned off. Turning
it off therefore takes effect at the next load. Images, audio, video, PDF and
plain text, which the inert policy never stops, are cached as before. A copy
of a page kept while the switch was off may stay inert in a browser for a
few minutes after it is turned on, until that browser asks again.

⚠⚠ **This takes away a protection, the way skipping TLS verification does.**
It is the one deliberate exception to the inert policy added in 0.68.0
([GHSA-rm9h-v4h6-g46q](https://github.com/BRF-Tech/filex/security/advisories/GHSA-rm9h-v4h6-g46q)).
Whoever may upload to the storage, by any protocol, publishes pages that run on
the S3 address. If that address is on the **same site** as filex
(`s3.example.com` beside `files.example.com`), such a page can set cookies for
the shared parent domain that filex then receives, and its requests to filex
are same-site, so the browser sends filex's `SameSite=Lax` session cookie with
them. Before turning it on:

- give the S3 gateway a registrable domain of its own (`example-s3.com`, not a
  sibling of filex's host), the way
  [apps' own interfaces](APP-PLUGINS.md#an-origin-of-their-own) get with
  `FILEX_APP_UI_ORIGIN`;
- never add the S3 address to `FILEX_CORS_ALLOWED_ORIGINS`: filex refuses a
  state-changing same-site request from an origin it does not trust
  ([requests from other origins](CONFIGURATION.md#requests-from-other-origins)),
  and that list is what would let one through;
- keep uploads to the storage to the people who publish the site.

Who may turn it on is narrower than who may make a storage public: the S3
address is the install's, shared by every tenant, so only the install's
administrators - on a multi-tenant install the platform's own tenant - may
(`can_set_public_active_content` on `GET /api/admin/storages/{id}`; anyone else
gets `403 supertenant_only`). Turning it off, or making the storage private, is
never refused. The storage page shows the warning above under the switch at
all times. Each change is on the Audit page, on the storage's `storage.create`
/ `storage.update` row, as `public_active_content` before and after
(`off` / `on`). Turning it on or off does not restart the storage's scan.

> ⚠ A bucket you cannot reach answers **NoSuchBucket**, never AccessDenied - the same
> thing S3 does cross-account, because the alternative is an existence oracle. A *write*
> you are not allowed answers **AccessDenied**, because a client told "no such key" would
> retry forever against a permission problem.
>
> An unsigned request is the exception: every bucket that is not public answers it
> **AccessDenied** - an unknown name, a disabled storage and a private one alike - so it
> is no existence oracle either.

filex's own bookkeeping trees - `.versions/`, `.thumbs/`, `.filex-trash/`,
the desktop app's open-with working area `.filex-open/` and the people's
[drafts](ONLYOFFICE.md#drafts-nothing-is-in-the-folder-until-you-save)
`.filex-drafts/` - are **not** exposed here, at any depth, on any verb: not
listed, not readable by known key, and not writable. A draft is not shown even
to its owner over a protocol: it is not a file yet. Every protocol judges this by
the same list (`backend/internal/syspath`). It matters most here
because [version history](TRASH-VERSIONING.md#what-triggers-a-snapshot) holds a
copy of every file this gateway has replaced - the `.versions/` tree is real
data, not scratch space.

### Large objects and long completions

A multipart upload lands part by part in filex's staging area, and
`CompleteMultipartUpload` then writes the assembled object to the storage.

- **Past 5 GiB on an S3 storage.** The S3 protocol takes at most 5 GiB in one
  `PutObject`, so an object larger than that goes to the backing store as a
  multipart upload of its own, whether it arrived through this gateway, the web
  UI or any other door. A bigger object was once sent as one `PutObject` and
  refused by the backing store at completion, after every part had been
  accepted ([#159](https://github.com/BRF-Tech/filex/issues/159)).
- **A completion that takes long keeps its connection alive.** Writing the
  object moves its bytes once more, which for a large object takes minutes, and
  a proxy with an idle timeout cuts a connection that stays silent that long.
  So, as AWS S3 and MinIO do: once the write has run 10 seconds, filex answers
  `200` with the XML declaration and then sends a space every 10 seconds until
  the write is done. The body then ends with the
  `CompleteMultipartUploadResult`, or with an `<Error>` carrying the code the
  status would have carried. S3 defines this "error inside a 200" for this
  operation, and S3 clients - the AWS SDKs among them - read the body for it. A completion
  that finishes within 10 seconds is answered exactly as before, with its own
  status code. The spaces only help if they reach the client: a reverse proxy
  that buffers responses holds them back, so turn response buffering off for
  the S3 host (nginx: `proxy_buffering off;`; Traefik: no `buffering`
  middleware on the S3 router, which holds the whole response back -
  [Deployment](DEPLOYMENT.md#reverse-proxy)).
- **The file's own time.** `x-amz-meta-mtime` is taken from
  `CreateMultipartUpload`, as it is from `PutObject`, and applied once the object is
  written, on storages that can hold a time. `CopyObject` keeps the source's time
  unless the caller replaces the metadata. `HEAD` and `GET` answer the time in the
  same header, with its fraction. Before 0.76 an object that arrived in parts got the
  time of its completion, and rclone sent it again on every run.
- **An upload goes on after a restart.** What it is for is kept beside its parts, so
  the client sends the parts that are missing and completes it. Before 0.76 it was
  `404 NoSuchUpload`.
- **One completion of an upload at a time.** A second
  `CompleteMultipartUpload` for an upload whose completion is still running is
  refused with `409 OperationAborted`, what S3 answers an operation that
  conflicts with one in progress; nothing it sent is used. Once the first has
  finished, the upload is gone and a completion answers `404 NoSuchUpload`, as
  before. Two used to run together, writing the object over each other.
  `AbortMultipartUpload` and `UploadPart` for an upload whose completion is
  running are refused the same way: the abort would remove the parts the
  completion is still reading, and a part sent then would not be in the
  object. The completion finishes; an abort after it answers `204`, as before.
- **A client that hangs up during a completion** stops the write: nothing is
  published under the key, the staged parts stay, and the client can complete
  the upload again or abort it.
- **An object larger than the storage takes** - the backing store's own
  `EntityTooLarge`, a WebDAV server's `413`, an FTP server's `552`, an SMB
  share's or a FAT32 disk's file-size limit - is answered `400 EntityTooLarge`,
  never `500 InternalError`, so a client does not send the object again and
  again. Each door says the same refusal in its own protocol: the web UI, the
  agent API and MCP `413` with `code: STORAGE_TOO_LARGE`, WebDAV `413`, SFTP
  `SSH_FX_FAILURE` with the message *the file is larger than this storage
  takes*, FTPS `552`, NFS `NFS3ERR_FBIG`. ⚠ The quota is a different refusal
  with the same S3 code: over the owner's quota is `413 EntityTooLarge`. The
  `400` is AWS S3's own answer for an object over its size limit; AWS has no
  per-user quota to copy an answer from, so the quota's is HTTP's "more than
  this server takes from you". A client tells them apart by the status
  ([Quotas](QUOTAS.md#a-quota-and-the-storage-limit)).

## SFTP

`FILEX_SFTP=1`. Its own TCP listener (default `:2022` - sftpgo and `rclone serve sftp`
both use it, while 2222 means "SSH in a container"), not a route.

- Password (an API token) **or** a registered public key. `ssh-copy-id` cannot work
  against filex - it appends to `~/.ssh/authorized_keys` over a shell and filex has no
  shell - so keys are pasted at *Connections → SFTP*.
- `exit-status` is sent on the subsystem channel, so **`scp` reports success correctly**
  (OpenSSH 9+ speaks SFTP for `scp`).
- posix-rename, `statvfs` (what `df` shows: [free space](#free-space)), permission bits synthesised
  from your filex ACL level, resumable reads and writes.
- Tested with **OpenSSH, sshfs, WinSCP, FileZilla, rclone**.
- A file larger than the storage takes (an object store's own limit, a FAT32
  disk's 4 GiB) is `SSH_FX_FAILURE` with the message *the file is larger than
  this storage takes*: SFTP v3, the version every client speaks, has no status
  for it, and the message is what WinSCP, FileZilla and rclone show.

> ⚠ Only the `sftp` subsystem is served. `exec` and `shell` are refused: filex has no
> shell, and answering an exec request is how a file server grows a command-execution
> surface.

## FTPS

`FILEX_FTPS=1`. For the equipment that only ever learned FTP - scanners,
multifunction printers, older cameras, industrial controllers.

- **Explicit TLS is mandatory**, on the control channel *and* the data channel, unless the
  server [allows plain FTP](#plain-ftp): a client that does not ask for TLS is refused
  before it can send a password.
- **Passive mode only.** Active mode has the server dial the client, which does not
  survive NAT and turns the endpoint into something that makes outbound connections to an
  address the client chose.
- ASCII conversion is **disabled**. FTP's ASCII mode rewrites line endings, and on a file
  a client guessed wrong about that is silent corruption of somebody's data.
- `REST`/`APPE` resume, and a transfer that fails mid-flight does not leave a truncated
  file under the real name.

> ⚠ **The passive port range matters as much as the port.** A firewall that blocks it
> makes every transfer *hang* with no error on either side - the classic FTP failure,
> impossible to guess at from the client end. Set `FILEX_FTPS_PASV_MIN`/`_MAX` and open
> both.

**Certificates.** Without `FILEX_FTPS_CERT`/`_KEY` filex generates a self-signed
pair and the connection guide says so. With them, the files are **re-read
whenever they change** - every handshake checks their mtime and size - so a real,
auto-renewing certificate can be bound: mount your reverse proxy's certificate
directory read-only, point the two variables at the `.crt`/`.key`, and the
renewal Caddy or certbot writes every couple of months is what the next FTPS
client sees, with no restart. A renewal that lands half-written, or a key that
does not match its certificate, keeps the previous pair serving and logs a
warning once; a good pair written afterwards is picked up.

### Plain FTP

Scan-to-FTP firmware that cannot do TLS exists, so the
server can permit it: **Admin → Sign-in limits → Connections without encryption → Allow
plain FTP on the FTPS endpoint** (`ftps.allow_plain`, first value from
`FILEX_FTPS_ALLOW_PLAIN`), off by default, applied at the next start. A client that asks for
TLS stays on it on both channels either way, and the connection guide says what the server
does.

> ⚠ **Not safe, and not recommended.** A client without TLS sends its password and its files
> in the clear: anybody on the network between it and this server can read and change them,
> and sign in with that password. Apply it only if you know what you are doing: give such a
> device an API key of its own, never a person's password, and keep it on a network you trust.

FTPS is the one endpoint with a switch like this, because it is the one that holds TLS of its
own to give up. The web app, WebDAV and S3 take their encryption from the reverse proxy in
front (or `FILEX_TLS_MODE=acme`, where `FILEX_LISTEN` stays plain as it always was), SFTP is
SSH and always encrypts, and NFS has none.

## NFSv3

`FILEX_NFS=1`, **off by default and meant for a LAN or a VPN**.

NFSv3 cannot authenticate a request in a way filex can use: real identity means
RPCSEC_GSS, which means Kerberos, and AUTH_SYS - what every NAS actually ships - is the
client asserting *"I am uid 1000"* with nothing to check it against.

So **the identity is bound to the export, not to the request**. Each export gets a path
with 32 bytes of entropy in it, and *the path is the credential*. The mount is pinned to
one account for its whole lifetime; the uid and gid on each request are discarded rather
than trusted, and the permissions you see are synthesised from your filex ACL.

> ⚠⚠ NFSv3 is **unencrypted**. Anyone who can read the traffic sees your files, and
> anyone who learns the path can mount them. LAN or VPN only - for anything off-LAN the
> answer is `filex mount`.

> ⚠ There is **no portmapper** on port 111, so every client must be told the port
> explicitly: `-o port=2049,mountport=2049,nfsvers=3,nolock`. Windows' "Client for NFS"
> has no way to say that at all, so it only works when filex is on the standard 2049.

A file larger than the storage takes (an object store's own limit, a FAT32 disk's 4 GiB)
is `NFS3ERR_FBIG`, NFSv3's "file too large", not the `NFS3ERR_IO` of a failing disk.

⚠ NFSv3 has **no "close"**, so the server opens, writes and closes the handle on every
write RPC and filex commits on each close: one `cp -p` of a 5 MB file is a `CREATE` plus
five 1 MiB writes. Open browsers get those coalesced into two change frames
([REALTIME.md](REALTIME.md)); nothing is dropped - the last frame of a burst always
reflects the final state.

## WebDAV

`/dav`, on by default. The oldest surface, and the one Windows Explorer and macOS Finder
map natively.

- Class-2 locking, which those clients require before they will write. **The locks are
  durable**: they are in filex's database, so a restart or a deploy does not silently
  drop a lock a client still believes it holds, and several filex processes on one
  database know each other's. A lock lasts an hour at most without a renewal, whatever
  the client asks for. A lock ends with the file or folder it is on: deleting or
  moving that over WebDAV ends it ([WEBDAV.md](WEBDAV.md)).
- Quota enforced with a proper **507 Insufficient Storage** before the upload starts,
  and at the end of a `PUT` that declared no `Content-Length`.
- A file larger than the storage takes (an object store's own limit, a FAT32 disk's
  4 GiB) is **413 Request Entity Too Large**, a `PUT` and a `COPY` alike - not the `405`
  x/net/webdav gives a failed write, which a client reads as "uploads are not allowed
  here".
- A `PUT` whose version snapshot could not be taken is **503**, and nothing is
  replaced. The answer gives a request id - a proxy's `X-Request-Id` when it sent one -
  and not the snapshot's error, which names the storage's place on the server's disk:
  that is in filex's log under the same `request_id`.
- RFC 4331 quota properties, which Windows shows as a mapped drive's free space
  ([free space](#free-space)). They are answered when a client asks for them by name,
  never in an `allprop` listing.

### Locks

Requests that make the same folder at the same moment, as a client that copies files
side by side sends them, wait for each other for up to 30 seconds: one gets `201`, the
others `405`, which says that the folder is there. Before 0.76 the others got `423`.

WebDAV and the [file lock API](API.md#file-locks) share one table: a document somebody has
open through one is taken for the other, and the explorer shows who is editing it.

> ⚠ A lock **warns**, it does not guard. The web page, the API's file operations, SFTP, FTPS,
> NFS and S3 write a locked file as ever. What keeps two people's saves apart is the file's
> [version history](TRASH-VERSIONING.md).

## `filex mount`

No server-side switch - it is the same binary as the CLI, talking to the REST API over
ordinary HTTPS.

```bash
export FILEX_URL=https://filex.example.com
export FILEX_TOKEN=<token>
mkdir -p ~/filex && filex mount ~/filex
fusermount3 -u ~/filex       # or Ctrl-C; what a kill interrupts waits for `filex mount recover`
```

It is the only option here that works from anywhere: no LAN, no extra port, no
third-party client, and it reaches the server through whatever proxy or tunnel the
browser goes through.

The drive's size and free space (`df`, Explorer's bar) are the server's
[free space](#free-space) for the mounted path. A server that does not answer that question
yet shows a large empty drive.

**It is not a sync.** Nothing is copied to the machine except a bounded read cache, so it
opens one file out of a hundred thousand without downloading the rest. If you want the
files when you are offline, use folder sync ([SYNC.md](SYNC.md)) instead.

It is also the only one of these that opens an
[end-to-end encrypted folder](E2E-ENCRYPTION.md): `--unlock docs://Accounts` asks for the
folder's password, and files are decrypted on your computer
([CLI.md](CLI.md#encrypted-folders-on-the-drive)).

Other people can work on the same files: opening a file always opens the server's
current version, and a save that meets a version you had not opened keeps both, from
Word, Excel and PowerPoint too. What it does not see is listed in
[CLI.md → Files other people work on](CLI.md#files-other-people-work-on).

⚠ To back an [encrypted folder](E2E-ENCRYPTION.md) up encrypted from the drive, mount with
[`--encrypted-raw`](CLI.md#encrypted-folders-on-the-drive): its key file, without
which no copy can be opened, is on the drive only then.

On **Windows** the mountpoint is usually a drive letter:

```powershell
$env:FILEX_URL   = "https://filex.example.com"
$env:FILEX_TOKEN = "<token>"
filex mount               # the last free letter
filex mount Z:            # ⚠ Z: must be FREE - it is created, not reused
```

Stop it with Ctrl-C in that window.

Nothing has to be installed on any system. Linux uses FUSE; Windows uses WinFsp
([winfsp.dev](https://winfsp.dev), free) if it is there. Otherwise, and on macOS, the
command serves the drive to this computer alone, and the system connects to it: over SMB
on Windows 11 24H2 or later and on macOS, over WebDAV elsewhere. Windows opens no file over
50 MB on a WebDAV drive unless an administrator raises that limit; the other differences are in
[CLI.md → How the drive is attached](CLI.md#how-the-drive-is-attached).

---

## Connecting *to* an SMB / NAS share

SMB is the one asymmetric row: filex can use a NAS as a storage, but does not serve SMB.

Add a storage (Admin → Storages) with driver **SMB / CIFS**, give it the host, the share name alone
(`media`, not `\\nas\media`), an account and a sub-folder of the share as the base path.
The share's own root is never mounted as one storage, as a bucket's is not; to have
every folder of the share, list them with
[Mounting several folders at once](STORAGE.md#mounting-several-folders-at-once).
Everything else - RBAC, trash, versions, quota, search, thumbnails - behaves as it
does on any other storage.

> ⚠ A NAS is usually the slowest storage in an install. Pair it with the download cache
> and the staged-upload path ([STORAGE.md](STORAGE.md)).

### Why there is no SMB server

Not a licence problem and not a protocol problem - a size problem:

- There is **no MIT/Apache-licensed, mature Go SMB *server***. The one that genuinely
  works (`macos-fuse-t/go-smb2`) is AGPL-3.0, which would relicense filex; the MIT one
  (`gentlemanautomaton/smb`) says *"not yet suitable for use"* in its own README.
- Writing one is the single largest item on filex's board
  ([what it would take](CONTRIBUTING.md#what-an-smb-server-for-filex-would-take)).
- And the thing people actually want from it - a drive letter - is already answered by
  `filex mount` off-LAN and by NFSv3 on-LAN, at a fraction of the cost.

---

## Turning them on

```bash
# S3 and WebDAV are ON already; these switch them OFF.
FILEX_S3=0
FILEX_DAV=0

FILEX_S3_DOMAIN=s3.example.com  # ⚠ never the app's own host

FILEX_SFTP=1
FILEX_SFTP_ADDR=:2022           # the default

FILEX_FTPS=1
FILEX_FTPS_ADDR=:2121           # the default; 21 needs root
FILEX_FTPS_PASV_MIN=30000
FILEX_FTPS_PASV_MAX=30100       # ⚠ open this range on the firewall too

FILEX_NFS=1                     # ⚠ LAN / VPN only
FILEX_NFS_ADDR=:2049            # the default; Windows can only use 2049

FILEX_SECRET_KEY=<32+ random bytes>   # ⚠ required once S3 keys exist
```

> S3 and `/dav` are on because neither opens a port of its own and both refuse every
> unsigned or unauthenticated request; a credential still has to be minted before
> anything can reach them. The three that open a **listener** are off until asked for - a
> port nobody requested is not something to open for them.

> ⚠⚠ **`FILEX_SECRET_KEY` is a deploy requirement, not an option.** S3 secrets cannot be
> hashed the way tokens are - SigV4 verifies a request by recomputing an HMAC chain from
> the secret, so the server must be able to recover it. It is sealed with AES-GCM under
> this key. Without the key configured, minting an access key **fails** rather than
> storing plaintext; **change or lose the key and every existing access key stops
> verifying.** Back it up with your database.

Full variable reference: [CONFIGURATION.md](CONFIGURATION.md).
