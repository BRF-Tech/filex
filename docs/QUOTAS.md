# Quotas - what counts, and when

Since 0.69 the platform operator can set a **tenant storage quota** in the
tenant editor (**Tenant storage quota**), with `PATCH /api/admin/providers/{id}`
or with the MCP tool `admin_tenants_update` (`quota_bytes` in bytes, zero
disables it, a negative value is refused with `400`). It counts
bytes owned by the tenant's accounts, including trash, plus open staged uploads
not already published as files. Ownerless sync files and drives linked to
multiple tenants do not count toward this ceiling. Personal quotas still apply
on those drives. Personal limits may add up to more than the tenant limit;
a write must fit both. The tenant refusal is `TENANT_QUOTA_EXCEEDED`.
In multi-tenant mode, `GET /api/files/quota/me` reports the tenant's
`used_bytes`, `pending_bytes` and `quota_bytes` under `tenant` when limited,
also when unlimited for admins. The figure is up to 30 seconds old; the check
on a write always uses the live one. With multi-tenant mode off there is no
`tenant` block. If the tenant's total cannot be read, the answer still carries
the caller's own figure without the block, and the server log says why. A
public drop link that runs into a full tenant answers like a full account
(`quota_exceeded`): the person uploading learns nothing about the owner's
tenant.

The other ceiling is **per user**. `users.quota_bytes` is the ceiling (`0` = unlimited) and
`users.usage_bytes` is what that account currently stores. The admin surface is
`GET|POST /api/admin/users/{id}/quota` and the caller's own snapshot is
`GET /api/files/quota/me` - see [Backend → Admin: quota](BACKEND.md#admin-quota).

⚠ A per-user total is not "how full is this drive", and the two must not be
printed under the same label. That second question has its own endpoint,
`GET /api/files/quota/storages`: per-**storage** usage, filtered to the storages
the caller may open, so a non-administrator's storage card shows a real figure
instead of a per-user sum wearing a drive's name. It is what the caller can
open of the drive: the drive's total for whoever can open its root, the folders
and files they were granted for everybody else
([GitHub #149](https://github.com/BRF-Tech/filex/issues/149)), and a drive you
cannot open is not reported at all. Also in
[Backend → Admin: quota](BACKEND.md#admin-quota).

The storage line under the explorer's navigation (web and desktop app) and the
storage chip in the admin top bar print one or the other by a single rule
(`packages/core/src/lib/storageLine.ts`): a person **with** a quota, their own
or (since 0.69, in multi-tenant mode) their tenant's, sees usage against
whichever of the two has less space left, because that ceiling is what refuses
their next upload (the tenant's figure counts its open uploads too);
a person **without** one sees how much of the drives they can open, from
`/api/files/quota/storages` (or the sizes the host already passed in
`config.storages`, which the Home cards print), and "at least" while part of
it could not be counted. Without a quota the per-user total is only what that
person uploaded - a file a storage sync discovered has no owner - so on a drive
filled by a sync it is a small fraction of the drive.

This page is mostly about the other half: **how `usage_bytes` gets its
value**, which is the part that has to be exactly right or the ceiling is
decoration. First, where the ceiling comes from.

## The quota a new account starts with

Every account used to start unlimited, and only an administrator, account by
account, could give it a ceiling. Since
[GitHub #152](https://github.com/BRF-Tech/filex/issues/152) **Admin → Settings
→ General → New accounts → Starting storage quota** says what a new account
starts with:

- **one value for every new account** - *Unlimited* (the default) or a size in
  GB (1000³ bytes, the base the panel shows sizes in). It is the stored setting
  `accounts.new_quota`, in bytes, seeded once from `FILEX_NEW_ACCOUNT_QUOTA` /
  `auth.new_account_quota`
  ([CONFIGURATION.md](CONFIGURATION.md#new-accounts-and-open-registration));
- **a value of its own for any role** - Administrator, Standard user, Viewer or
  a custom role. A role's value wins over the one for every new account, and
  *Unlimited* is a value a role can have while the others are limited.

![Admin, Settings, General, New accounts: a group, a folder and a starting storage quota chosen and saved - 10 GB for every new account, 2 GB for a Viewer - and what a new account starts with, in one sentence](https://filex.sh/shots/newaccounts/new-accounts-1440.3ffa26296c5b.png)

**Which role picks it.** The role the account starts with: an administrator's
(a provider's first sign-in that makes one, or an administrator made on the
Users page), else the custom role its SSO groups or the setting give it, else
its built-in role. A role given later - by a filex group that holds a role, or
by an SSO group synced after the first sign-in - does not change the quota
already given.

**Which accounts get it.** Every new one:

| How the account is made | What it starts with |
|---|---|
| A sign-up on the sign-in page, a first sign-in through OIDC, LDAP, PAM, Windows or the header proxy | the setting's quota for its role, given by `auth.StartNewAccount` - the one place an account filex opens by itself gets its starting state |
| **Admin → Users → Add user** (password, invitation or none) | the form fills the field in for the role picked (`GET /api/admin/users/starting-quota?role=`); the administrator can change it or choose *Unlimited*, and it is sent as `quota_bytes` |
| `POST /api/admin/users` without `quota_bytes` (the admin API, `admin_users_create` over MCP) | the setting's quota for the role asked for |
| A folder invitation that makes an account (`create_user`) | the setting's quota for the role it is made with |

![Users, Add user with Viewer picked: the storage quota field filled in with the Viewer's starting quota, which the administrator can change](https://filex.sh/shots/newaccounts/users-add-quota-1440.28fc52f74d3e.png)

**Accounts that exist already keep the quota they have**: saving the setting
writes no account's `quota_bytes`. A person's quota is changed on their page
(**Admin → Users → the person → Storage quota**), which uses the same
*Unlimited* / limit field.

The rule lives in one function, `auth.StartingAccess.QuotaFor` (the role's
value, else the general one); the sign-in, the sign-up, the Users page, the
admin API and the invitation all ask it, and the summary on the New accounts
card and on **Identity providers** says what it answers.

## The rule

One identity holds the whole design together:

```
usage_bytes(u) == SUM(nodes.size) WHERE owner_id = u AND type = 'file'
                  - trashed rows INCLUDED
```

`nodes.owner_id` is stamped when the bytes land, and everything else follows
from that identity:

| Event | What happens to usage | Why |
|---|---|---|
| **Bytes land** (any write path) | owner stamped, size added | the account now stores them |
| **Overwrite** | the **delta** is applied | one file on disk is one file's worth of quota |
| **Overwrite by another user** | the **owner** takes the delta; the owner does **not** change | an overwrite changes the bytes, not whose file it is. Who did the writing is recorded in `last_actor_id` and nowhere else |
| **Overwrite of an unowned (SYSTEM) row** | the writer **adopts** it and its full size is added | "nobody's" is not "somebody else's" - and without adoption a scanner-found file could be filled with gigabytes no quota ever counted |
| **Overwrite by no one** (storage scanner sees the file changed on the backend) | delta applied, owner **unchanged** | nobody uploaded it; the existing owner still holds it |
| **Trash** (soft delete) | **nothing** | the bytes are still on the storage - deleting does not free space, emptying the trash does |
| **Restore** | **nothing** | they never stopped counting |
| **Move / rename** (including between folders) | **nothing** | same row, same owner, same bytes |
| **Move between storages** | **nothing** if the row moves; a copy-then-delete nets to zero | the account stores it once either way |
| **Copy** | counted **again** | a copy really is a second set of bytes on the disk |
| **Purge / permanent delete** | subtracted | the bytes are gone |
| **Storage removed from filex** | subtracted, for every account that had files on it (since 0.76) | filex no longer holds those files |
| **A symlink the storage may not follow** | **not counted** | since v0.43.0 an out-of-root link is typed `symlink` rather than catalogued as a file, so it is not indexed, scanned, versioned or counted; switching *Follow symlinks that leave this folder* on for that storage brings its target's bytes back into the count ([STORAGE.md](STORAGE.md#symlinks)) |

For a file, the purge is the **only** release point. That is what makes "delete does not
free space" true rather than aspirational, and it is why a user cannot get
under their ceiling by filling the trash.

Since 0.76 the release is part of the transaction that deletes the row, with the
owner and the size the row had at that moment. When a purge and a scan delete the
same file at once, only the one whose delete took the row gives the bytes back.

### Who the bytes belong to

Ownership is a fact on the row rather than a by-product of the last write.
Migration `00038` split it in two: `nodes.owner_id` is **who put the thing
here**, `nodes.last_actor_id` is **who touched it last**, and they move
independently - an edit, an overwrite, a move or a restore changes the actor and
leaves the owner alone. The listing's **Owner** column and the filter row's
**Owner** chip read the first one; quota reads it too.

A third column, `nodes.deleted_by` (migration `00061`), records **who put the
thing in the trash**. It changes nothing about whose bytes they are: a trashed
file stays on its owner's quota until it is purged. See
[Trash & Versioning](TRASH-VERSIONING.md#who-deleted-it).

⚠ That changed a quota behaviour, deliberately. An overwrite by another user
used to *move* the bytes to the writer; a file that already has an owner now
keeps it, so user B can grow the total user A is billed for by overwriting A's
file with a bigger one. B needs write access to A's file to do it, and the
alternative - ownership silently changing hands every time somebody edits a
shared document - makes the Owner column unable to answer the only question it
is asked.

The acting identity is resolved in this order:

1. an **explicit identity** on the context - `quotastore.WithOwner` for a
   surface with no logged-in user whose bytes still belong to someone, and
   `WithActor` for work running long after the request that asked for it:
   - the **public file-drop link** bills the link's creator. The uploader is
     anonymous by design, but the files land in the creator's storage, so they
     are the creator's bytes. Without this the drop would be the one write
     surface with no ceiling at all. The row is also marked `external_upload`
     and gets **no actor**: writing "last changed by Ada" onto a file Ada has
     never seen is a lie the UI cannot see through;
   - an **upload ticket** bills its minter. The redeem carries no credential, so
     the write runs as the person who minted the ticket: their grants decide,
     their quota is charged, the file lands owned by them;
   - the **async copy/move worker** acts as the person who asked, carried in
     `pending_ops.actor_id`. A **copy** is a new file, so the copier owns it (a
     queue row written before that column existed names nobody and falls back to
     the source file's owner, rather than leaving a second set of real bytes
     uncounted); a **move** is the same file, so it changes only the actor.
2. the **authenticated account** - every logged-in surface, including WebDAV,
   FTPS, SFTP, NFS and the S3 gateway (the protocol servers stamp the principal
   on the connection context) and every API-token write (a token is bound to an
   account).
3. **nobody** - SYSTEM. A file the storage scanner discovered was not put there
   by anyone, so it stays unowned and uncounted until a user writes it, at which
   point they adopt it. ⚠ That holds however the scan was *started*: the admin
   **Sync now** button hands its own request context to the walk, and until the
   identity was stripped inside the scan, one click stamped every object in the
   bucket as that admin's - and billed the lot to them. Finding a file is not
   putting it there.

### Reconciling

`POST /api/admin/users/{id}/quota/recompute` rebuilds `usage_bytes` from the
node rows using exactly the identity above - **trashed rows included**. Run it
if you have restored a database from an inconsistent backup, or after a bulk
import that bypassed filex, or for accounts that had files on a storage removed
before 0.76: that did not give them their space back.

> ⚠ Before v0.20 the reconciler filtered `deleted_at IS NULL`, so a recompute
> silently forgave every trashed byte and the release at purge then subtracted
> them a second time (clamped at zero, so the drift never showed up as an
> error). Fixed; the two now agree by construction.

## What fills a quota, and the open uploads

**Admin → Storage space** (since 0.76,
[GitHub #212](https://github.com/BRF-Tech/filex/issues/212)) shows what the
figure is made of. A tenant's administrator sees their own tenant; the platform
operator sees the whole server or picks a tenant; on a single-tenant install it
is the whole server.

| Line | Counts toward the quota | What it is |
|---|---|---|
| **Files** (`live_bytes`) | yes | files the accounts own, not in the trash |
| **Trash** (`trash_bytes`) | yes | their files in the trash, until it is emptied or the retention ends, and not before the [protection period](TRASH-VERSIONING.md#the-protection-period) is over |
| **Uploads in progress** (`pending_bytes`) | yes | the full declared size of every upload that is not a file yet, from the moment it starts |
| **Total** (`counted_bytes`) | - | the three together: `used_bytes` + `pending_bytes`, the same two figures `GET /api/files/quota/me` reports for the tenant and a write is held to |
| **Version history** (`version_bytes`) | **no** | the earlier versions kept of those files, trashed ones included, and those of files deleted on the storage itself, which are kept for the protection period (`gone_version_bytes`). They take up space on the storage, but no quota counts them |
| **Files on shared storages** (`shared_storage_bytes`) | not toward the tenant's | the tenant's people's files on a storage linked to several tenants; they count toward their owner's own quota |
| **Files without an owner** (`unowned_bytes`) | no | whole server only: what a sync found, or a deleted account left |

`used_bytes` is always `live_bytes + trash_bytes + unmatched_bytes`. The last
one is `0`, and has no line on the page, unless an account's usage counter
disagrees with the files it owns ([Reconciling](#reconciling)): then it says by
how much, and **Recompute usage** on the user's page corrects it.

The figures are up to 30 seconds old and the version history up to 5 minutes;
a write is always held to the live ones. They are read from the catalogue: no
storage is listed for them.

**Open uploads**, under it, lists every upload that has not finished: its owner
and destination, the bytes it reserves and the bytes that have arrived, its
last activity, and when an idle one is due to be removed. One that is still
arriving can be cancelled there -
[UPLOADS.md](UPLOADS.md#an-administrator-cancels-an-upload).

The same is `GET /api/admin/quota/breakdown` and `/api/admin/quota/uploads`
([BACKEND.md](BACKEND.md#quota-breakdown-and-open-uploads)), and the MCP tools
`admin_quota_breakdown`, `admin_uploads_list` and `admin_upload_cancel`.

## Where it is enforced

The ceiling is asked **before the bytes land**, at every write door, together
with the per-file upload limit of the account's permission rules
([PERMISSIONS.md](PERMISSIONS.md)). The account asked is the one the bytes are
billed to (above: a drop link's creator, an upload ticket's minter, otherwise
the caller).

| Guard | Where | Response |
|---|---|---|
| **Ceiling** | staged upload `begin` | `413` `{"code":"QUOTA_EXCEEDED"}` |
| **Ceiling** | explorer upload (`?action=upload`), *New document* | `413` `{"code":"QUOTA_EXCEEDED"}` (`FILE_TOO_LARGE` for the per-file limit) |
| **Ceiling** | agent API `POST /api/ai/upload`, MCP `file_write`, an uploader's `POST /api/uploads` (and the deprecated `/api/sharex/upload`) | `413` with `code` `QUOTA_EXCEEDED` / `FILE_TOO_LARGE` (since 0.54.0; before, only the per-file limit was asked here) |
| **Ceiling** | upload ticket `PUT`/`POST /u/{ticket}` (billed to the minter) | `507` `{"error":"quota_exceeded"}` · `413` `{"error":"file_too_large"}` (since 0.54.0) |
| **Ceiling** | text editor `POST /api/files/save-text` | `413` `QUOTA_EXCEEDED` / `FILE_TOO_LARGE` (since 0.54.0). An edit adds only what it grows the file by, so an account exactly at its ceiling can still save an edit that does not grow it |
| **Ceiling** | staged ingest - the large-file path of the agent API, uploaders, upload tickets and the drop link | that surface's answer; this user's open staged uploads count, as at `begin` (since 0.54.0) |
| **Ceiling** | public drop link | `507` `quota_exceeded` · `413` `file_too_large` |
| **Ceiling** | WebDAV `PUT` | `507 Insufficient Storage`, a `PUT` with no `Content-Length` too (it was `405`, the status x/net/webdav gives a failed write), and an empty new file or its `LOCK` when there is no room at all; the per-file upload limit is `413` (it was `507` until 0.75) |
| **Ceiling** | S3 gateway `PutObject`, `CompleteMultipartUpload` | `413` `EntityTooLarge`. A chunked body is held to its declared `x-amz-decoded-content-length`, and one that is longer or shorter is `400` `IncompleteBody` (since 0.54.0) |
| **Ceiling** | SFTP, FTPS, NFS writes | Each protocol's own answer (since 0.67): FTPS `552 Issue during transfer: storage limit exceeded: quota exceeded` (552 is FTP's "exceeded storage allocation"; it was `550` with the quota package's words). NFS `NFS3ERR_DQUOT`, a client's "Disk quota exceeded" (it was `NFS3ERR_IO`, "the disk failed", which a client retries). SFTP `SSH_FX_FAILURE` with the message `quota exceeded`: SFTP v3, the version every client speaks, has no quota status (`SSH_FX_QUOTA_EXCEEDED` is version 5's). The per-file limit: FTPS `552 … the file is larger than your per-file upload limit`, NFS `NFS3ERR_FBIG`, SFTP `SSH_FX_FAILURE` with the same words. A failure to read the usage is the server's own: FTPS answers `550 … internal error (request id <id>)` with the error in the log under that id, SFTP a bare `SSH_FX_FAILURE` |
| **Ceiling** | copy or move between two storages (the explorer, `/api/files/ops`; since 0.69) | A copy whose size the catalogue knows is refused when it is queued, `413` `QUOTA_EXCEEDED` / `TENANT_QUOTA_EXCEEDED`, before a byte travels. Otherwise, and for a move, each file is asked as the job writes it, and a refusal fails the job. A move of the person's own files adds nothing and is not refused. The per-file upload limit is not applied: a transfer carries bytes the server already stores |
| **Ceiling** | an agent's move between two storages (MCP `file_move`, `POST /api/ai/move`) | Each file is asked before it is written, as in the row above, and the call answers `413` `QUOTA_EXCEEDED` / `TENANT_QUOTA_EXCEEDED`. The source stays; of a folder, what had been carried by then stays at the destination too |
| **Staging disk headroom** | staged upload `begin`, and a chunk the disk has no room for | `507` `{"code":"NO_DISK_SPACE"}` |

The tenant's ceiling (at the top of this page, since 0.69) is asked at the
same doors, after the account's own. Where a door answers `QUOTA_EXCEEDED` /
`quota_exceeded` for the account, it answers `TENANT_QUOTA_EXCEEDED` /
`tenant_quota_exceeded` with the same status for the tenant; a public drop link
answers `quota_exceeded` for both.

At staged upload `begin` and in the staged ingest the ceiling is checked
against `usage_bytes` **plus the bytes already reserved by this user's open
staged uploads**. Reserving at `begin` rather than settling at commit is
deliberate: an upload that never commits would otherwise be invisible to the
ceiling and a user could stage past it. The reservation is derived from the
open rows themselves, so it is released by the row leaving the open set -
commit, abort, or sweep - and can never drift from what it describes.

Both guards increment `filex_guard_refusals_total{guard="quota"|"disk"}` and
write a log line naming the numbers involved. See [Metrics](METRICS.md).

### A quota and the storage limit

Two refusals look alike and are not the same thing. The **quota** is the
owner's allowance: what this account may still store. The **storage limit**
is the store's own: the largest file the storage can hold at all (an object
store's per-object limit, a FAT32 disk's 4 GiB), whoever writes it and however
much room they have left.

| | Quota | Storage limit |
|---|---|---|
| What it measures | this account's bytes, against its ceiling | one file, against what the storage takes |
| Changes when | the owner frees space or an admin raises the ceiling | never, for this storage: a smaller file, or another storage |
| Explorer, agent API, MCP | `413` `QUOTA_EXCEEDED` / `FILE_TOO_LARGE` | `413` `STORAGE_TOO_LARGE` |
| Upload ticket | `507` `quota_exceeded` · `413` `file_too_large` | `413` `storage_too_large` |
| WebDAV | `507 Insufficient Storage` | `413 Request Entity Too Large` |
| S3 gateway | `413` `EntityTooLarge` | `400` `EntityTooLarge` |
| SFTP | `SSH_FX_FAILURE`, `quota exceeded` | `SSH_FX_FAILURE`, `the file is larger than this storage takes` |
| FTPS | `552`, `quota exceeded` | `552`, `the file is larger than this storage takes` |
| NFS | `NFS3ERR_DQUOT` | `NFS3ERR_FBIG` |

⚠ The S3 gateway answers both with the code `EntityTooLarge`, and the status
tells them apart on purpose. `400 EntityTooLarge` is what AWS S3 itself answers
for an object over its size limit, so an SDK that knows that answer reads the
storage limit as it reads AWS's. The quota's `413` is filex's own: AWS S3 has no
per-user quota, so there is no AWS answer to copy, and `413 Request Entity Too
Large` is the status HTTP keeps for "more than this server takes from you". The
quota's answer is documented and stays as it is; a client that tells the two
apart reads the status, not the code.

## Where it is implemented

All of it lives in **one** place: `internal/quotastore`, a `db.Store` decorator
over `CreateNode`, `UpdateNodeMeta` and `HardDeleteNode` (the three that move
bytes) plus `MoveNode`, `RestoreNode` and `RestoreNodeAt` (which move no bytes
and only record who acted). Every write surface - browser upload, staged upload,
staged ingest, WebDAV `PUT`, the public drop, uploaders, the AI/REST API,
save-text, archive extract, copy - reaches it through the store, so none of them
carries quota code and a write path added next month is counted on the day it is
written.

That is also why the attribution itself lives here: the store is the one thing
every write surface has in common, so `owner_id`, `last_actor_id` and
`external_upload` are written in this package and nowhere else. `CreateNode`
stamps them **onto the model before the INSERT** rather than as a follow-up
`UPDATE` - an archive extract, a desktop sync or a scanner walk creates rows in
bulk, and a second round trip per row is a cost this feature does not need to
have.

> ⚠ **History.** Until v0.20 `quota.AddUsage` and `Store.SetNodeOwner` had **no
> callers anywhere in the tree**. `usage_bytes` was never incremented,
> `GetNodeOwner` always returned `nil`, and so the `SubUsage` at purge - the
> only place it was called - could never run either. Nothing was counted, so
> nothing was ever refused: a user with a 1 MB quota could upload 10 GB. The
> ceiling, the admin page and the "trashed bytes still count" rule were all
> describing behaviour that did not exist.
