# Trash & version history

filex protects against two everyday mistakes - deleting the wrong file and
overwriting good content. **Trash** turns a delete into a reversible soft-delete
with a retention window. **Versioning** keeps historical snapshots of a file's
contents so an earlier revision can be restored.

Both features live entirely **inside the storage backend** you already mounted
(see [STORAGE.md](STORAGE.md)) - filex adds a hidden `.filex-trash/` and a
hidden `.versions/` prefix on the same disk/bucket. There is no separate trash
server or version store to provision.

- [The protection period](#the-protection-period) - [what it holds](#what-it-holds) · [deleting earlier](#deleting-something-earlier) · [encrypting](#encrypting-is-not-held-back) · [disk space](#what-it-costs-on-disk) · [the record of changes](#the-record-of-changes)
- [Going back to an earlier moment](#going-back-to-an-earlier-moment) - [who may](#who-may)
- [Trash](#trash) - [how it works](#how-trash-works) · [what it holds](#what-the-trash-holds) · [retention & purge](#retention--purge) · [endpoints](#trash-endpoints) · [failure modes](#trash---failure-modes--troubleshooting)
- [Versioning](#versioning) - [how it works](#how-versioning-works) · [retention](#version-retention) · [what triggers a snapshot](#what-triggers-a-snapshot) · [endpoints](#versioning-endpoints) · [restoring is a write](#restoring-is-a-write) · [failure modes](#versioning---failure-modes--troubleshooting)
- [See also](#see-also)

---

## The protection period

Until the protection period is over, **nothing deleted or replaced goes for
good**, whoever asks for it. It is there for the day a mistake, a broken script
or a stolen account deletes and overwrites files in bulk: emptying the trash
afterwards, or saving over the files again and again, no longer takes away what
could undo it.

It is **30 days** and **on** by default. **Admin → Data protection →
Protection period** sets it to 30 days, 14 days or off (`recovery_days` on
[`PATCH /api/admin/protection`](PROTECTION.md#protection-settings-api),
`recovery.days` in the `settings` table). It counts from the moment something
was deleted or replaced, not from the moment the setting was changed.

### What it holds

| What | While the period is on |
|---|---|
| Entries of the trash | Stay for the trash's own retention or the protection period, **whichever is longer**. The nightly purge and **Empty trash** pass over what is younger, and `ttl_days` counts to the later of the two |
| Files in the trash without an entry | Cannot be deleted before the period is over either |
| Versions of a file | The newest ones are kept as before ([Version retention](#version-retention)); on top of those, the **first version of every hour** of the last 48 hours and the **first of every day** until the period is over |
| Versions of a file deleted or renamed **on the storage itself** | Stay for the period and become the file's versions again when a file comes back to the same path ([below](#a-file-deleted-or-renamed-outside-filex)) |

⚠ It is the first version of an hour, not the last. A version is dated by when
its content was replaced, so the first one of an hour holds the file as it was
when that hour began. A program that damages a file a hundred times in one
night cannot push the good content out of its history.

Hours and days are UTC.

The period holds what filex keeps. It is not a backup: it does not protect
against a storage that is lost, or against somebody who deletes
`.filex-trash/` and `.versions/` on the storage itself.

### Deleting something earlier

Every permanent delete of something the period still holds is refused with
**409**:

```json
{
  "error": "protected",
  "code": "PROTECTED",
  "message": "The protection period keeps this until 2027-01-28. ...",
  "until": "2027-01-28T09:12:00Z",
  "can_override": true
}
```

`can_override` says whether the caller may do it all the same: only the
**platform's operator** (an administrator who sees the whole install, not a
tenant's administrator), **signed in** (never with an API key, whoever's it
is), and only with a **reason**. The reason goes to the audit log, on the row of
the request, as `protection_override`. The admin panel asks for it in a dialog.

| Request | The reason |
|---|---|
| `DELETE /api/admin/trash/{id}` | `?override_reason=…` |
| `DELETE /api/admin/versions/{id}` | `?override_reason=…` |
| `POST /api/admin/trash/purge` | `"override_reason"` in the body |
| `POST /api/admin/trash/empty` | `"override_reason"` in the body; without it the run deletes what is old enough and leaves the rest (`protected` in the answer) |
| `POST /api/admin/trash/strays/delete` | `"override_reason"` in the body |

An API key that sends a reason gets **403** `session_required`, a tenant's
administrator **403** `supertenant_only`.

### Encrypting is not held back

Encrypting is meant to leave no readable copy on the server, so what the person
**ticks** while encrypting goes at once, whatever the protection period says:

| Encrypting | The box | What goes |
|---|---|---|
| one file | *Delete the original for good* | the original, its trash entry, its versions, and the versions kept of its owner's earlier files at the same path |
| a folder that has files | *older versions*, *trash entries* | the versions of its files, and what was deleted from it |

Not ticked, the period keeps them like anything else. The file's or folder's
**owner** or an administrator (a tenant's included) can do it, with the right to
delete for good (`files.purge`). The audit log has a row of each,
`e2e.original_purged` and `e2e.folder_cleanup`, with who, where and how much.

It is no general way around the period. For one file
(`POST /api/files/e2e/purge-original`) the server first looks at the encrypted
copy on the storage: a `.fxe` in the same folder, stored whole within the last
24 hours by the person who then put the original in the trash, for exactly as
many bytes as the original has, with a body that looks like ciphertext.
Otherwise it answers **409** `E2E_COPY_NOT_VERIFIED`, deletes nothing, and the
original stays in the trash. In a folder, the versions of a file that is still
readable stay (`versions_held`).

⚠ **What this leaves open.** The server has no key, so it cannot tell whether
the encrypted copy *opens*, nor judge a body of a few bytes. Somebody who has taken over an account can encrypt
that account's files with a password only they know, or store a made-up file
that looks encrypted, and delete the originals and their history this way
without waiting. The same goes for the older versions and trash entries of a
folder the account owns. An API key with the `delete` scope can do it too. The
period does not protect against this; a backup the account cannot reach does,
and the audit log says what went.

### What it costs on disk

⚠ **The protection period uses additional disk space.** When filex is updated to
0.76 it is on, on every install:

- **The trash.** With a trash retention shorter than the period, deleted files
  stay longer than before. With the default retention of 30 days nothing
  changes.
- **Versions.** Up to 48 hourly and 30 daily versions per file on top of the
  newest 20 (or `versions.keep_n`), each a whole copy. Only files saved more
  than 20 times within the period have any: a 100 MB file somebody works on
  every day can take several GB more.
- **Files deleted on the storage itself.** Their versions used to go with the
  next scan, and now stay for the period.

Versions already trimmed before the update do not come back.

If the space is needed, set the period to 14 days or turn it off. Turned off,
what only the period held is deleted by the next hourly clean-up (the versions
of files gone from the storage) and by the next trim of each file.

### A file deleted or renamed outside filex

A file deleted, moved or renamed in a shell, by another program or in the
bucket is gone from the catalogue at the next scan, and its versions used to go
with it. While the period is on they are kept, without a file:

- A file that comes back to the **same path** gets them back as its versions,
  before the ones it has since. This covers a drive that was not mounted during
  a scan, a restore from a backup and a rename that was undone.
- Otherwise they are deleted, contents and all, when the period is over.

Until the file is back they are not listed anywhere. They do not count toward
anybody's quota. A rename on the storage is not recognised as one: the file
under its new name starts a history of its own.

### The record of changes

While the period is on, filex writes one line for each change of a file or
folder (`file_changes`, migration 00170): created, content replaced, moved, put
in the trash, taken out of it, gone. It covers every way in, the storage scan
included, and a folder that is moved or deleted is one line, not one for each
file in it. What the first scan of a storage finds is not written: those files
were there before filex looked.

It is what [going back to an earlier moment](#going-back-to-an-earlier-moment)
is worked out from. Lines are deleted a week after the
protection period, in small steps, once an hour. When a line cannot be written
the file operation goes through all the same, and a `gap` line marks the place.

A million lines take 130 MB (SQLite), 190 MB (MySQL) or 255 MB (PostgreSQL) in
the database, and a change takes well under a millisecond longer than without
the record. Both were measured on a catalogue of a million files.

---

## Going back to an earlier moment

An administrator can take a whole storage, or one folder of it, back to how it
was at a moment: after a script, a wrong bulk change or a stolen account. It can
be about **what chosen accounts did** and leave everybody else's work alone.

It is always two steps. A **preview** is worked out in the background and lists
every file with what would be done to it; it changes nothing. The **run** then
does the files that are selected in it, also in the background: it can be
stopped and resumed, and a server that restarts carries on.

| Status | What it is | Selected |
|---|---|---|
| `restore` | The content was replaced after the moment | yes |
| `from_trash` | It is in the trash and goes back to its place | yes |
| `created` | Made after the moment: to the trash, to a folder of its own, or left where it is | yes |
| `uncertain` | Something about it is not certain, and the reason says what: the moment is before the record of changes, a line of it was lost, nobody knows which account it was, only an older version was kept | no |
| `conflict` | With accounts chosen: another account changed the file after the moment too | no |
| `impossible` | What it held then was not kept, or it was deleted for good | cannot be |
| `skipped` | Left alone: open in an editor, locked, still uploading, the key file of an encrypted folder, below a folder that was encrypted since, or only moved | cannot be |

**Nothing is lost by going back.** What a run replaces becomes a version first,
and that version stays for the protection period, 30 days at least, whatever the
[version retention](#version-retention) says; a file whose content cannot be kept
is not written. New files go to the trash. The way back is a second preview, to
the moment before the run.

**Work done since the preview is safe.** A file that is not exactly what the
preview saw, by its name, its content or the record of changes, is left alone
with the result `changed_since`. A preview can be started for 24 hours; one
nobody started is deleted after 7 days, the report of a run after 180.

**While it runs** the storage stays open to everybody. On SQLite the run and
everybody else share one connection, and opening a folder can take longer until
it is over. Thumbnails of the files that came back are drawn when somebody opens
their folder, in the app or behind a public link. Folder sizes follow after a
few seconds, in a storage with very many files after a minute or two.

**With accounts chosen**, a file goes back to what it held before the first
change of one of those accounts. A file only other people changed is not listed.
What the storage scan found has no account and is `uncertain`.

What it does not do:

- **A move or a new name is not undone.** The file is listed, and its content
  still goes back where it is now.
- **Folders** are not listed for themselves: an empty one that was deleted does
  not come back, and one that was made stays. A deleted folder whose files all
  come back returns as it was, with its shares and permissions.
- **What was changed on the storage itself**, not through filex, was never kept.
- Saves in quick succession: the period keeps the first version of each hour
  ([what it holds](#what-it-holds)), so a moment between two saves may have only
  an older one, and the file is `uncertain`.

⚠ Before you start one because an account was taken over, disable the account and
its API keys. The run does not hold back anybody's writes.

A run works on four files at a time and is one for each storage. It is refused
when the storage says it has less free space than the versions need; where a
storage cannot say, there is no such check. Ten files in a row that the storage
fails end the run with an error, and **resume** goes on with those too.

### Who may

An administrator of the install on every storage. A tenant's administrator only
on a storage of that tenant and of no other
([MULTI-TENANCY.md](MULTI-TENANCY.md#ownership-not-supertenancy)). It is asked
at every request, and again of the account behind the job every time the job
goes on. An API key with the `admin` scope can make and read previews, but not
select, start, stop, resume or delete: that takes a signed-in person. A
credential confined to a folder (`root:`) gets **403**. Asking for a preview,
changing the selection, starting, stopping and resuming are in the audit log,
and so is the end of a run with its numbers (`rewind.finish`).

The requests are in [BACKEND.md](BACKEND.md#going-back-to-an-earlier-moment).

---

## Trash

### How trash works

Deleting a file or folder from the explorer is a **soft delete**, not an erase:

1. filex **renames** the underlying object on its storage backend to
   `.filex-trash/<unix>-<rand>__<basename>` (a collision-proof key under the
   hidden trash prefix). Nothing is removed from disk/bucket yet.
2. The DB row's `deleted_at` timestamp is set, and the **original path is
   preserved** in the row's `storage_key` column. The row's live `path` /
   `path_hash` are rewritten to the trash location, so a fresh upload at the
   original path still works.
3. The item drops out of normal listings (the `.filex-trash/` prefix is filtered
   out) but stays in the database, ready to restore.

**Restore** reverses step 1: the object is renamed back from `.filex-trash/…` to
its original path, and the parent directory is **re-resolved** so the row
re-attaches in the right place in the tree. If the original parent no longer
exists, filex falls back to a **root restore** rather than leaving the row
orphaned in trash.

The entry leaves the trash only when the object did: a restore that cannot move
it (the storage is away, the disk does not take the name) fails, and the entry
stays to be tried again. The one exception is an object that is no longer in
the trash at all: the entry comes back without it, and the server log names the
key. An item whose name the disk had changed (a dot at the end, on Windows)
comes back under the name the disk gives it.

⚠ **Restoring enqueues a virus scan** of every file it brings back (a folder
restore scans its whole subtree). The trash is also where the antivirus job
puts an infected file - quarantine and a user deletion produce the identical
row - so a restore can release something ClamAV condemned, and the bytes may
have been sitting there since before the current signature database. The scan
is asynchronous, exactly like an upload's; see
[PROTECTION.md](PROTECTION.md#restoring-is-a-write).

⚠⚠ **The storage sync worker does not touch the trash**, and it never
un-deletes a row. It used to: it walked into `.filex-trash/`, found an object
with no live row, found the soft-deleted one, and cleared `deleted_at` - so a
deleted file came back on its own, and a quarantined one left quarantine, at
the next sync pass. See
[ARCHITECTURE.md](ARCHITECTURE.md#the-walk-and-the-trash) for the rule that
replaced it and for how an install that already took the damage repairs itself.

> **Two edge behaviours worth knowing:**
> - If the storage driver can rename, the trash step is a rename. If it can only
>   **copy**, filex copies into the trash key and deletes the source afterwards,
>   so the bytes still survive. Only a driver that can do **neither** falls back
>   to a real hard delete - and then the item is deliberately **not** listed in
>   the trash, because a Restore there could never work. None of the shipped
>   drivers (local, S3, SFTP, FTP, WebDAV) fall into that case.
> - A file under a **mount inside a `local` storage** (an rclone mount, an NFS
>   share, a second disk) is on another filesystem than the trash at the storage
>   root, so its trash step is a copy and a delete as well: see
>   [A mount inside a local storage](STORAGE.md#a-mount-inside-a-local-storage).
> - Removing one item from the trash for good is an administrator's action,
>   `DELETE /api/admin/trash/{id}`. A path under `.filex-trash/` cannot be
>   deleted (or written, moved or shared) through any person-facing surface -
>   it is refused with **403 `RESERVED_NAME`**. ⚠ Before 0.43 the file
>   manager's `delete` hard-deleted it for any editor, which bypassed exactly
>   that rule.

### What the trash holds

The trash holds what was **deleted in filex**: its bytes wait in
`.filex-trash/`, and a restore puts them back. The previous copy a program
deletes when it saves a document by replacing it (Excel, Word, an editor over
a mount) is the exception: it becomes the document's version, not a trash
entry
([Programs that save by replacing the file](#programs-that-save-by-replacing-the-file)).
A file or folder deleted **outside filex** - in a shell, by another program
on the disk, in the bucket - is not in the trash: there is nothing of it there
to restore. The next scan
that finds it gone removes it from the catalogue instead (see
[STORAGE.md → Sync](STORAGE.md#sync)).

> ⚠ Up to 0.47 the scan put such an item in the trash **where it stood**, and
> the trash listed it with a Restore that could bring nothing back (issue #74).
> From 0.48 those entries are no longer listed, and a restore of one by id
> answers **404** `trash entry not found`; the next full scan of the storage
> removes them from the catalogue, as do the nightly retention purge and
> **Empty trash**. Nothing on the storage is touched.
>
> ⚠ Up to 0.49 the operations queue still wrote rows of that shape itself
> (issue #104): a queued delete of an item that was already gone, a delete on a
> storage that keeps no trash, and the source of a move to another storage
> soft-deleted the item's row where it stood - for a folder, only the folder's
> row, with its contents left live under it. From 0.50 those branches drop the
> rows, every row below a folder with it, exactly as the explorer's delete of
> an item that is already gone does: each file's bytes leave its owner's quota,
> and its [version history](#versioning) goes with it.

### Access and the trash

A deleted item takes its grants into the trash with it (since 0.64): the
grants on it and on everything in it move to its trash key, so from the delete
on nobody reaches anything at the old path through them, and a new item made
under the same name starts with none. In the trash they still say who may see
the entry in their trash and restore it. A restore brings them back to where
the item lands; an item restored on its own out of a deleted folder comes back
with the folder's access given on itself. Purging (one entry, **Empty trash**,
the retention run) removes them, each in the audit log. Entries an older
version made get their grants carried into the trash once, at the first start
of 0.64. An item deleted **outside** filex keeps its grants on its old path.
**Admin → Folder access** lists a grant in the trash at the path the item came
from, marked **In the trash**, with a link to its entry (`?entry=` on the
admin's Trash page, which then shows that one entry); it can only be revoked.
See
[RBAC.md → Grants follow a rename, a move and a delete](RBAC.md#grants-follow-a-rename-a-move-and-a-delete).

The records apps keep on a file (`state_set`: a signature request's state, a
to-do, a counter) go the same way: into the trash with the item, back with
its restore, and removed with its purge, so a new file under the old name
starts with none of them
([APP-PLUGINS-API.md → Per-file state goes with its file](APP-PLUGINS-API.md#per-file-state-goes-with-its-file)).

### Every delete surface uses the same trash

Deletion is not a web-UI-only concept. The web explorer, **WebDAV**, **SFTP**,
**FTPS**, **NFS**, the **S3 gateway**, the **AI/REST** endpoints, the **MCP**
tools, the **CLI/sync client** and the asynchronous batch-ops worker all go
through one shared helper (`trash.Put`), so an item deleted from any of them
lands in the trash the same way and is restored the same way. A protocol added
later inherits the behaviour by calling that helper instead of driving the
storage driver itself.

The helper never destroys data: when a backend cannot preserve the bytes it
reports that instead of deleting them, and the caller decides what to do. That
is also what keeps the emitted events honest - `file.trashed` fires **only**
when the bytes are genuinely restorable, `file.deleted` when they are really
gone.

A **folder** goes to trash as one restorable unit: the folder row is retagged
into the trash and its cached descendants are dragged along with it, so a single
Restore brings the whole subtree back. Note that the descendants are still
individual rows, and the trash listing is flat - a deleted folder therefore
shows its children as separate entries even though restoring the folder is one
action. An end-to-end encrypted folder is the exception: deleted as a whole, it
is one row. Its key file (`.filex-e2e.json`) and its files are worth nothing
one by one, so they have no rows of their own; their bytes still count in the
trash's size. A file deleted from inside the folder earlier keeps its own row.

An object store moves a folder one object at a time. A delete that fails or is
cancelled in the middle of that puts back what had moved, and never over a file
that is there meanwhile. What cannot go back is in the trash list:

- **Nothing is at its old place:** the file's own entry, restored as any other.
- **A file is there:** that file stays where it is, listed as before. What is in
  the trash gets an entry beside it: a copy of that file, kept because a removal
  that timed out can still reach the storage later, or the deleted file when
  somebody saved a new one in its place. Restoring it answers "already exists" until the place is free.
- **The storage did not list a folder of it:** one entry for that folder, with
  everything in it.

A storage that does not answer at all at that moment leaves only a line in the
server's log, with the place in the trash.

⚠ Until this was fixed, a folder whose name (or whose parent's name) is not plain
ASCII - `Müşteri`, `Çıktılar` - went to the trash **without** its contents: the
descendants were matched by a prefix length counted in bytes where the database
counts characters. The files stayed live under a folder that was gone, and the
next storage sync tombstoned them one by one, outside the folder's trash entry.
Restoring such a folder had the same blind spot.

> ⚠ **Sync clients delete in bulk.** A single `rclone sync --delete` run can
> remove hundreds of files, and every one of them now lands in the trash. That
> is the point - the run is recoverable - but it also means a bulk delete
> **does not free space** until the retention window passes, and each file adds
> a row to the flat trash listing. Watch storage headroom after a large sync.
> "Empty trash" leaves what the
> [protection period](#the-protection-period) still holds; the platform's
> operator can include it, with a reason, when the space is needed at once.

### Quota and the trash

**Trashed items keep counting against the owner's quota.** Usage is decremented
when an item is *purged*, not when it is trashed (see `trash.purgeOne`), and
that is deliberate: bytes parked in `.filex-trash/` still occupy the backend.
Deleting does not free space - emptying the trash does. Every surface follows
the same rule; none of them adjust quota at delete time.

> ⚠ Until v0.20 this was **theory**: nothing incremented `usage_bytes` at
> all, so nothing was counted and nothing was ever released either. The
> accounting is real now - see [Quotas](QUOTAS.md) for the full set of
> rules (overwrite, move, restore, copy, purge) and where they live.

### Who deleted it

Every item in the trash records **who put it there** (`nodes.deleted_by`,
migration 00061), and both Trash views show it: the explorer in a "Deleted by"
column ("You" for your own deletes), the admin's Trash page by name.

- **Who is recorded.** It is the person the delete was done for, whichever way
  it arrived: the explorer, the API, WebDAV/SFTP/FTPS/S3 under their
  account, or a delete the operations queue ran later (the queue keeps who
  asked).
- **Folders.** Deleting a folder records the person on the folder and on
  every item inside it, because the trash lists an ordinary folder's contents as
  rows of their own. A folder on a storage that cannot keep deleted bytes is deleted
  outright and is not in the trash at all: it and every row below it leave the
  catalogue.
- **Nobody recorded.** An item shows a dash in two cases, and the hover text
  says so:
  - nobody in filex deleted it: the virus scan quarantined it (up to 0.47,
    also an item the scanner found gone from the storage - see
    [what the trash holds](#what-the-trash-holds));
  - it was deleted before this was kept.

  The two cannot be told apart, so neither is called "System".
- **Restore.** A restore clears the record. If the item goes back into the
  trash, it records whoever deleted it that time.
- **Deleted accounts.** Deleting an account clears the record wherever it
  names that account.

The listing resolves the names in one lookup per page, as the file listing
does for owners. Nothing is backfilled: there is no honest way to know who
deleted an item before the column existed.

### Discarded drafts

A [draft](ONLYOFFICE.md#drafts-nothing-is-in-the-folder-until-you-save) (a new
document not saved yet) that its owner discards - *Discard* when closing it, or
*Delete* in Drafts - goes to the trash like any other file, and the usual
retention deletes it.

- **Only its owner sees it there.** Drafts are private, and so is a discarded
  one: the trash listing leaves it out for everybody else, administrators
  included.
- **"Deleted from" reads Drafts.** The entry carries `draft: true`, and its
  `path` is just its name - never the hidden `.filex-drafts/…` folder it lived in.
- **Restore puts it back in Drafts**, still meant for the folder it was
  created for.

### Retention & purge

Trashed items are kept for a fixed window, then hard-deleted automatically.

| Setting | Where | Default | Meaning |
|---|---|---|---|
| `trash.retention_days` | DB `settings` table | **30** | Days a soft-deleted item survives before automatic purge. Missing, non-numeric, or `≤ 0` values fall back to 30. |

A **daily background loop** scans for nodes whose `deleted_at` is older than the
retention window and, for each one:

1. deletes the backing storage object under `.filex-trash/` (**best-effort** -
   if the driver delete fails, the run logs a warning and still continues).
   A row soft-deleted **where it stood** (a scan up to 0.47 found the file
   gone) has no bytes of its own, so only the row goes: whatever stands at its
   path now arrived later and is left alone. ⚠ The purge used to delete that
   path anyway, which destroyed a file that had come back under the old name -
   and, for a folder row, the whole folder that stood there again;
2. decrements the owner's [quota](STORAGE.md) usage (files only);
3. hard-deletes the DB row;
4. deletes the file's snapshots under `.versions/<id>/` (its
   [version history](#versioning)): their rows go with the file's, so nothing
   could reach them afterwards. ⚠ Up to 0.49 they were left on the storage for
   good, after a purge and whenever else a file left the catalogue for good.

A trashed folder's contents are purged first, deepest first, each row on its
own (a sub-folder purged before what is in it took its contents through the
database cascade, releasing nothing). ⚠ A folder that still has **live** rows
under it is not purged: an earlier version could leave a folder deleted where
it stood with its contents live (see
[what the trash holds](#what-the-trash-holds)), and purging it took those
files with it. Such a folder is counted in `failed` and in `held`, and stays
until nothing live is under it. Since 0.63 the run says so once, at INFO,
naming the folders - never once per folder as a warning, which an error
tracker filed every day - and the admin **Trash** page lists them with the
way out: [Deleted folders the trash cannot empty](#deleted-folders-the-trash-cannot-empty).

The first tick fires **one interval after startup**, not immediately, so a
restart-looping server doesn't hammer the backend. The purge walks the trash in
batches of 500 rows, **by id**, so every row is met once per run - a row it may
not touch (another storage, another tenant) or cannot purge is passed over, not
read again - and reports a summary (`scanned` / `deleted` / `failed` /
`held` / `bytes`). **One purge sweep runs at a time:** the daily loop waits for an admin
"empty trash" that is running, and an "empty trash" asked for while another
sweep runs waits its turn (see below). Two sweeps over the same rows would each release the
owner's quota for them.

A purge narrowed to one storage (`storage_id`) or to a tenant's own storages
reads only those storages' rows. ⚠ It used to read every storage's oldest rows
and skip the foreign ones, and a skipped row never goes away: with 500 older
trashed rows on other storages, emptying one storage's trash re-read the same
500 until the request timed out, and purged nothing. A batch in which not one
row could be purged now ends the run as well (the failures are counted and
logged; the next run tries again).

### Deleted folders the trash cannot empty

A **held folder** is a deleted folder row that rows which are **not** deleted
still name as their parent (issue #383). The purge never takes one (above):
the database would take those rows with it. Older versions left this shape
behind, and nothing undid it:

- up to 0.47 the storage sync took a folder as gone on the listing alone. On
  an object store, a scan whose listing came back short "lost" folders whose
  files still answered a check of their own: each folder's row was deleted
  where it stood, its files stayed live under it, and the next scan
  catalogued the folder again as a **new** row. The files kept naming the
  deleted row as their parent, so the file manager, which lists a folder by
  its rows' parent, showed the folder **empty** while its files were on the
  storage and in search;
- up to 0.49 the operations queue deleted a folder's row alone in its
  "already missing" branches (see [what the trash holds](#what-the-trash-holds)).

A scan puts such items back on its own when a folder stands at their path
again ([STORAGE.md → Sync](STORAGE.md#sync)), and a deleted folder left with
nothing under it is removed; the list below shows what no scan has settled
yet - a storage that is not scanned, one whose scan has not run since, or one
whose [catalog repair](STORAGE.md#catalog-repair) is **Warn only**, where the
scan leaves them for you to settle here.

Such a folder is not a trash entry - it was deleted where it stood, or its
contents are not in the trash - so the trash listing never shows it. The admin
**Trash** page shows them in a notice above the list, one row per folder:
where it was, how many items are still under it, when it was deleted, and
whether a folder stands at that path again. Each row has two ways out, and
neither deletes anything for good:

- **Put back** moves the items under the live folder their own path names -
  the folder found again, usually - and changes nothing else: not their ids,
  not their paths, not their shares, versions, comments or tags. When no
  folder stands at the path and the storage still has it, the held folder's
  own row comes back instead (that row alone: rows under its path whose files
  are gone stay deleted). The held row, with nothing under it any more, goes
  with the next purge; its path holds no bytes of its own, so the files of
  the live folder at that path are not touched. An item whose folder is not
  in the catalogue stays where it was (`skipped`); the next scan files it.
- **Move to trash** does the same, then queues the folder's ordinary delete,
  the explorer's own: the folder and everything in it **now** - including
  what the folder found again holds of its own, which the confirmation names
  - go to the trash, restorable until retention ends.

**Access does not change.** Who may do what is decided by path - a grant is a
path prefix, an app lock and a protocol lock are paths, a share link's folder
is browsed by path - and putting the items back changes no path. What changes
is what the parent chain finds: the folder's listing in the file manager, its
size, and the lookups that walk from a row to its folder.

The same three calls, for a script or an agent:

| Method & path | Answer |
|---|---|
| `GET /api/admin/trash/held` | `{ "folders": [{ "id", "storage_id", "storage_name", "path", "deleted_at", "live_rows", "in_trash", "replaced_by", "replaced_rows" }], "total" }`, the folders of the storages the caller reaches (a tenant's administrator: their own). `replaced_by` is the live folder at `path` now, `replaced_rows` what it holds itself. |
| `POST /api/admin/trash/held/{id}/reattach` | **Put back**: `{ "ok", "folder_id", "moved", "skipped", "revived", "from_trash" }`. **404** `folder_not_held` when nothing live is under it any more; **409** `held_folder_not_there` when no folder stands at the path and the storage no longer has one (or its parent is not catalogued) - nothing changed; **409** `name_taken` when a folder in the trash comes back to a taken place. |
| `POST /api/admin/trash/held/{id}/discard` | **Move to trash**: put back, then **202** `{ "op", "moved", "revived" }`, the queued delete (`GET /api/files/ops/{id}` follows it). **403** `read_only` on a read-only storage, and the refusals above. |

The admin MCP tools `admin_trash_held_list`, `admin_trash_held_reattach` and
`admin_trash_held_discard` are the same handlers ([MCP.md](MCP.md)). The audit
log names a put back `trash.repair` and a move to the trash `file.delete`.

### Files in the trash without an entry

A delete moves the bytes into the trash first and writes the trash entry
after. When it is cut short in between - the server stopped, or the storage
stopped answering - files can stay under `.filex-trash/` with no entry. No
trash listing shows them, retention never removes them, and they take up space
on the storage. Nobody knows whose they were or which folder they lay in; only
their names, the way to them inside the deleted folder, and the time of the
delete are left.

The admin **Trash** page finds them under **Files without an entry**: pick a
storage and press **Look for them**. It reads the storage's whole trash folder,
so nothing looks on its own, and nothing here is ever removed automatically.
Each file, or a selection, has two ways out:

- **Put into a folder** moves it into a folder of the same storage that you
  choose. The way inside the deleted folder is kept (`Acme/sub/a.txt` below
  the chosen folder), and a taken name gets a free numbered one; nothing is
  replaced. To filex it is a **new** file: its owner, shares, versions,
  comments and tags are not known any more. An
  [end-to-end encrypted](E2E-ENCRYPTION.md) folder takes only files that are
  encrypted already, and such a file opens only in the folder whose key it was
  encrypted with. **Put the key file of an encrypted folder
  (`.filex-e2e.json`) back first**, or together with its files: without it they
  cannot be opened. It goes into a folder that is empty or holds nothing but
  encrypted files (up to 1,000 of them), and not inside an encrypted one: it
  would turn any other into an encrypted one with readable files in it.
- **Delete for good** removes it from the storage, after a confirmation.

A file is offered only when no entry stands for it or for any folder above it
in the trash. What was put there within the last 2 hours and 15 minutes (a
delete may go on for two hours after its client has left), or since the oldest
delete that is still queued or running was asked for, is left out and counted
(`recent`): its entry may still be on the way.

A link is never followed, listed or removed here (`links`): the files it leads
to are live files somewhere else. A WebDAV, FTP or SMB storage and a storage
plugin cannot say for certain that a folder is not a link (an FTP server may
list one as a plain folder, and so may Samba), so on those only files that lie
directly in the trash are offered. `links` counts those folders too, and names
with a backslash in them, which some storages read as a path: remove such a
file on the storage itself.

**The trash has to be this storage's alone.** When another storage of the same
server is set to the same place, or the storage's `.filex-trash` is itself a
link, all three calls answer **409** `stray_shared`: a file without an entry
here may have one there. Who signs in is not compared, because two accounts may
see one folder: two SFTP, FTP, SMB or WebDAV storages on one server with the
same path are refused also when each account has a home of its own there. Give
each storage its full path on the server if the server allows it; otherwise
look into those trash folders on the server itself.

On an FTP, SMB or WebDAV storage and on a storage plugin filex may not see that
`.filex-trash` itself is a link, and the 409 may then not come. If you made it
one there, do not use this list on that storage: the files it shows are the
ones in the folder the link leads to.

> **Two filex servers on one bucket or folder.** filex compares the storages of
> its own database only. If a **second filex** (a test copy, an old server, a
> server restored from a backup) keeps its files in the same bucket and prefix,
> or in the same folder, its whole trash looks like files without an entry here,
> and deleting them takes them from that server's trash for good. The same holds
> for one place reached in two ways, such as a bucket behind two addresses or a
> folder that is also shared over SFTP. Do not use this list on such a storage.

Administrators only, on the storages they reach (a tenant's administrator:
their own). A caller confined to a root folder is refused, since nothing says
whether such a file was inside it.

| Method & path | Answer |
|---|---|
| `GET /api/admin/trash/strays?storage_id=…&after=…` | `{ "storage_id", "entries": [{ "key", "path", "name", "size", "deleted_at" }], "next", "partial", "recent", "links" }`. It stops after 500 files or 40 seconds; `next` is then the `after` of the call that goes on. `partial: true`: one deleted folder holds more files than one answer carries, so look again when these are dealt with. |
| `POST /api/admin/trash/strays/restore` | body `{ "storage_id", "keys": […], "dest": "storage://folder" }`, 1-200 keys: `{ "done", "failed", "failures": [{ "key", "error", "message" }] }`, each file judged on its own. **404** `stray_folder_missing` when the folder is not there, **403** `read_only` on a read-only storage, **400** `stray_batch` for no keys or too many, **409** `stray_shared`. A key file for a folder that holds readable files, or is inside an encrypted one, fails with `stray_key_file`. |
| `POST /api/admin/trash/strays/delete` | body `{ "storage_id", "keys": […] }`, the same answer. A file that has an entry by now, or is gone, fails with `stray_gone` and is not touched. One the [protection period](#deleting-something-earlier) holds fails with `protected`. |

The admin MCP tools `admin_trash_strays_list`, `admin_trash_strays_restore` and
`admin_trash_strays_delete` are the same handlers ([MCP.md](MCP.md)). The audit
log names them `file.restore` and `trash.delete`, with the keys that were done
(`done`) and the ones that were not (`not_done`).

### Trash endpoints

**User (authenticated session/token):**

| Method & path | Body / query | Notes |
|---|---|---|
| `POST /api/files/manager/trash/same` | body `{"items":[{"id":<entry id>,"sha256":"<64 lower-case hex>"}]}`, 1-50 items | Whether each trash entry holds exactly the bytes whose sha256 is given: `{"items":[{"id","same","checked"}]}`. For the sync's *Delete from this computer*, which deletes a held file only when the server still has a copy ([SYNC.md](SYNC.md#a-first-run-that-would-re-upload-a-stale-copy-asks-first)); a trashed file has no download, so the server compares. It answers about the entries **the caller's own trash listing shows** (the same rule as `GET`): any other id - another account's deletion, a live file, an id that does not exist - answers `same: false`, exactly like an entry with other bytes, and nothing of an entry comes back, not even its hash. One request reads at most 2 GiB of the trash; an entry past that answers `checked: false` (not known). Refused with `400 trash_same_items` for no items, more than 50, or a value that is not a sha256. |
| `GET /api/files/manager/trash` | `?storage_id=…` or `?storage=<adapter name>`, `&id=…`, `&limit=…&offset=…&lang=…` | Lists soft-deleted items. `id=<entry id>` (since 0.64) lists that one entry, if the caller may see it, and nothing otherwise: the link from a grant in the trash on **Admin → Folder access**. `limit` defaults to 50 (max 500). Each entry shows the **original** `name`/`path` (not the internal trash key), `deleted_at`, `size`, `storage_name`, **`ttl_days`** (days remaining before purge, floored at 0), and who deleted it: **`deleted_by_id`**, **`deleted_by_name`**, and **`deleted_by_self`** (`true` when it was the caller). The three are absent when nobody is recorded (see *Who deleted it* below). Beside the page the answer counts **every** entry the caller may see: **`total`**, **`total_bytes`**, **`newest_deleted_at`**, the same three per storage in **`storages`** (`[{storage_id, storage_name, count, bytes, newest_deleted_at}]` - what a storage's virtual `.trash` row shows) and **`summary`**, the server's sentence for it in the reader's language (`?lang=`, else the account's, else `Accept-Language`). `storage=<name>` narrows it to one storage by its adapter name; a name no storage has lists nothing (up to 0.53 the parameter was not read, so a storage's `.trash` row summed the newest 50 deletions of every storage). **`draft: true`** marks one of the caller's own [discarded drafts](#discarded-drafts), whose `path` is then just its name; nobody else is shown it. `total` counts the entries **the caller may see**, and `offset`/`limit` page through those - up to v0.46.0 a member whose trash was interleaved with entries they may not see was told `total` = the length of the filtered first page, and could not reach the rest. `limit` above 500 is read as 50. |
| `POST /api/files/manager/restore` | `{ "node_id": 123 }` | Moves the file back to its original path and re-attaches the row. Returns **409** `{ "error": "name_taken", "message", "params": { "name" }, "code": "EXISTS", "name", "path" }` when something already holds that path ([API-ERRORS.md](API-ERRORS.md): `message` is the server's sentence in the reader's language); nothing moves and the entry stays in the trash. |
| `POST /api/files/manager/restore` | `{ "node_ids": [123, 124] }` | Since 0.54: a selection in **one** request, inside it (no queue). Every entry is judged and restored on its own; **200** whatever the mix, `{ "done", "failed", "reason_code", "taken", "summary" }` - `reason_code` is why the first entry that did not come back did not (`exists`, `not_found`, `forbidden`, `key_replaced`, `failed`), `taken` names the entries whose place is taken, and `summary` is the server's sentence for all of it in the reader's language (*"2 items restored - 1 item was not restored: something already has the name “b.txt”"*). The explorer's Restore on a server without a queue, and its **Undo** of a delete, send this. At most **1000** entries. |
| `POST /api/files/manager/restore?queued=1` | `{ "node_ids": [123, 124] }` | The same checks for every entry, and one refusal refuses the batch. What they allow is queued, one job per storage: **202** `{ "ops": [{ "kind": "restore", … }], "done", "summary" }` (*"Restoring 3 items…"*), followed with `GET /api/files/ops`, where each job's row carries its own `summary` once it ends. An entry whose place is taken fails on its own, and the job's `error` says so; the others come back. Offered when `capabilities.queued` lists `restore`; the explorer's Restore uses it then. At most **1000** entries per request: more answer **400** `{ "code": "TOO_MANY", "max": 1000 }`. |

An agent has the same two through the AI surface (since 0.50): the MCP tools
`trash_list` and `trash_restore`, and their REST twins `GET /api/ai/trash` and
`POST /api/ai/trash/restore` (`{node_ids}`, always queued) - the same handler,
so the same checks and answers ([MCP.md](MCP.md#copy-apps-operations-trash-versions-archives-links)).

The explorer's **Trash** view draws these entries in its own table with the
facts a deleted item has: **Deleted** (when - the date column, sortable and
grouped by it), **Deleted from** (the storage and folder it will be restored
to) and **Time left** (`ttl_days`: "30 days", "1 day", *Due for deletion* at
0). A trashed row has no owner in this listing, so the Owner column is not
drawn there, and **+ New** is gone - nothing is made inside the Trash. It
reads the trash 200 entries at a time: the banner above the list says the
server's count and size of the whole trash (`summary`), with how many are on
screen, and **Show more** reads the next page. Up to 0.53 it read the first 50
and stopped, so older entries could be neither seen nor restored there. The
admin **Trash** page pages the same listing with its table's pager.

Both are **filtered by access**: a [confined](RBAC.md) (root-locked) caller only
sees / can restore items whose original path is inside its root, and
[RBAC](RBAC.md) requires **≥viewer** to see an item in the list and **≥editor**
on its original path to restore it (restore writes the file back). With
multi-tenancy on, an entry of another tenant's storage answers **404** `trash
entry not found`, as an id that does not exist does - one at a time and in a
queued batch. Up to v0.46.0 the restore never asked whose storage the entry
was in, and a storage without access control let any member restore another
tenant's deleted file by its id.

An entry is judged on the path it was deleted **from**, never on its trash key.
A row old enough to record no original path - its path is still inside
`.filex-trash/` - has nothing to judge, so it is neither listed nor restorable,
for anybody; an admin can still purge it. Judging it on the bin would hand the
answer to whoever holds a grant on `.filex-trash/`.

Since 0.64 the grants the entry took into the trash count at that path, and a
grant given at that path after the delete does not: it is about what was made
there since ([Access and the trash](#access-and-the-trash)).

**Admin only:**

| Method & path | Body / query | Notes |
|---|---|---|
| `POST /api/admin/trash/empty` | `?older_than_days=N&storage_id=…` **or** JSON `{ "older_than_days": N, "storage_id": … }` | Queues a purge of everything deleted more than `N` days before **the moment it is asked for**, in one storage or every storage the caller can reach. **`0` or missing days is everything in the trash at that moment** - a file deleted while the purge runs stays in the trash. Waits up to two seconds: **200** with the final counts when the purge is done by then, otherwise **202** with its progress so far while it carries on as an ops job - see the run fields below. **409** `{ "code": "BUSY", "job": … }` while the caller's tenant already has one queued or running (`job` is that run); another tenant's purge, or the nightly retention, does not refuse it - it waits its turn (`queued: true`). **400** for anything it cannot read - a non-integer or negative day count, a storage id that is not a number, an unknown field - and nothing is purged. Since 0.76 it leaves what the [protection period](#the-protection-period) holds and counts it as `protected`; `override_reason` includes it. |
| `GET /api/admin/trash/empty` | - | The latest purge the caller's tenant asked for: queued, running or finished. `{ "running": false }` alone when it has asked for none. |
| `GET /api/admin/trash/empty/preview` | `?older_than_days=N&storage_id=…&lang=…` | **The dry run** (since 0.54): what `POST …/empty` would delete with the same narrowing, nothing deleted - `{ "dry_run": true, "count", "bytes", "storage_id", "older_than_days", "summary" }`. Counted by the purge's own tally over the caller's own reach (every entry of every storage the caller's tenant reaches, other people's deletes included), so `count` is what the purge deletes; `summary` is the confirmation's sentence (*"This permanently deletes 61,844 items (12.3 GB). It cannot be undone."*). The explorer's and the admin page's **Empty the trash?** dialogs show it and keep their button shut until it has answered, and while `count` is 0. **400** for a narrowing it cannot read, like the empty. ⚠ Up to 0.53 the explorer's confirmation counted the rows it had loaded - the first page of 50 - while the purge took the whole trash. Since 0.76 also `protected`, the entries the [protection period](#the-protection-period) keeps out of `count`, and `can_override`; `include_protected=1` counts them in. |
| `DELETE /api/admin/trash/{id}` | - | Immediately hard-delete one trashed node (storage object + quota + row). The id of a node that is not in the trash answers **404** `trash entry not found` and nothing is touched (up to v0.46.0 it was hard-deleted like a trash entry). **409** `protected` while the [protection period](#deleting-something-earlier) holds it. |
| `POST /api/admin/trash/purge` | `{ "node_ids": [123, 124] }`, `?queued=1`, `?lang=…` | Since 0.54: a selection deleted for good in **one** request. Every entry gets the checks `DELETE …/{id}` asks (its tenant's, and in the trash); what is refused is counted, not fatal. Inside the request: **200** `{ "done", "failed", "reason_code", "summary" }`. With `queued=1` one `purge` job per storage: **202** with `ops` as well, `done` being the entries handed to the jobs and `summary` *"Deleting 3 items permanently…"*; each job's row says how it ended in its own `summary`. The explorer's **Delete permanently** of a selection sends this (it was one `DELETE` per entry). At most **1000** entries. What the [protection period](#deleting-something-earlier) holds is counted in `protected` (`reason_code` `protected`, with `until` and `can_override`). |
| `DELETE /api/admin/trash/{id}?queued=1` | - | The same ownership check, then the purge is a job of the operations queue: **202** `{ "op": { "kind": "purge", … } }`, followed with `GET /api/files/ops`. A folder is purged one object and one row at a time; inside the request the admin page's client gave up after 30 s. Offered when `capabilities.queued` lists `purge`; the admin Trash page uses it then (and restores with `POST /api/files/manager/restore?queued=1`); the explorer queues a selection with `POST /api/admin/trash/purge?queued=1`. The rows say "Deleting permanently…", no second purge is sent for them, and each job's `summary` says what was deleted and what was not, and why, when it ends. Once running it is not cancelled half-way. The job purges what is in the trash **when it runs**: an entry restored while the purge waited in the queue is left alone, and the job ends `failed` with `the item is not in the trash`. |

A run reports `{ ok, op_id, running, queued, cancelled, storage_id,
older_than_days, total, total_bytes, scanned, purged, failed, bytes, started_at,
finished_at, error, summary }`. **`summary`** (since 0.54) is where the run
stands, said by the server in the reader's language: *"Emptying the trash… 120
of 61,844"*, *"Trash emptied: 61,844 items deleted for good, 12.3 GB freed."*,
*"Trash emptied, but 3 items could not be deleted and are still in the
trash."*, *"Emptying the trash was stopped after 4,000 items; …"*. The explorer
and the admin page show it as it is - neither builds its own sentence any more,
and neither sends a person to the server log. A run that could not go on
answers **500** with `error` (its English record, an operator's second line),
`message` and `summary` (what a person is shown); **409 BUSY** carries
`message` too. The operations list's row of a `trash-empty`, `restore` or
`purge` job carries the same `summary`. `total` / `total_bytes` are the rows in its scope when it
was asked for and the bytes their files hold; `running: false` is the end -
`purged` can finish below `total`, because a folder takes the rows inside it
along. `failed` counts rows that could not be purged (they stay in the trash;
the server log names them); `error` is a run that could not go on at all;
`cancelled` is a run somebody stopped. `started_at` is the moment it was asked
for - the cutoff the run purges below.

**The run is an ops job** (kind `trash-empty`, `op_id`): it is in the
explorer's operations centre and the admin tray, `GET /api/files/ops/{op_id}`
reads it and `POST /api/files/ops/{op_id}/cancel` stops it (an administrator
of the tenant that asked; below an administrator nobody sees another person's
ops) - for an agent, `op_get` / `op_cancel` (`GET /api/ai/ops/{id}`,
`POST /api/ai/ops/{id}/cancel`), and `admin_trash_restore` /
`admin_trash_purge` / `admin_trash_purge_batch` with `queued: true` run as jobs
the same way; `admin_trash_empty_preview` is the dry run. A stopped run finishes the row in hand and stops;
what it had not reached stays in the trash. It never takes the queue's worker -
copies, moves, deletes and upload commits keep running beside it - and a
restart does not forget it: the row is requeued at boot and the run carries on
with what is left, still bounded by the moment it was asked for. A run belongs
to the tenant that asked for it: another tenant's admin neither sees it nor its
counts, on this endpoint or in the operations list.

> ⚠ Up to v0.42.2 the purge ran **inside** the request and answered only
> when it was done, so a large trash could not be emptied from the UI at all:
> tens of thousands of files take many minutes, and the first proxy timeout in
> front of filex (nginx: 60 s; the admin page's own client: 30 s) cut the request -
> and the purge with it. A script that reads `purged` from any 2xx should now
> check `running` too: a 202 carries the counts so far, not the final ones.
> (Contributed by Berk Başarır, [#47](https://github.com/BRF-Tech/filex/pull/47).)

### Trash - failure modes & troubleshooting

**A delete failed with `open …: not a directory` about a file that is there.**
Up to v0.58.1 a file on a mount inside a `local` storage could not go to the
trash, and the error named the wrong problem; update
([details](STORAGE.md#a-mount-inside-a-local-storage)).

**"Empty trash" seemed to do nothing, or answered 504.**
Up to v0.42.2 the purge ran inside the request and the first proxy timeout cut
it short; update. A large trash now shows its progress on the admin Trash page,
in the explorer's trash banner and in the operations centre, and carries on if
you leave the page. A purge still running when the server restarts carries on
after the restart. To stop one, press **Stop** on the Trash page or Cancel on
its row in the operations centre: what it purged is gone, the rest is still in
the trash.

**A restored file reappeared at the storage root, not its old folder.**
Its original parent directory was itself deleted in the meantime. filex prefers
a **root restore** over orphaning the row - move the file back manually once the
folder exists again.

**Restore answers 409 `EXISTS`.**
A file or folder now holds the original path (`error: name_taken`, with the
server's sentence in `message`). filex refuses rather than
overwrite it or pour one folder into another. Rename or move what is there,
then restore again.

**A folder restore answered 504, or the page gave up waiting.**
The restore carries on to the end: it no longer depends on anybody waiting for
the answer. List the folder again to see it back. Up to v0.46.0 the proxy's
timeout stopped it between two objects, leaving the folder half in the trash
and half back in place; a second restore then answered 409 `EXISTS`, because
the half that had come back held the name. The rest of such a folder is still
under its `.filex-trash/` key on the backend, to be moved back by hand.

**Restore reports success but the file isn't back on disk.**
The DB flag is cleared **best-effort**: if the driver's move step fails, filex
still un-trashes the row and logs a warning (`trash restore move failed`). Find
the object under `.filex-trash/` on the backend and move it to the original path
by hand.

**An item vanished from trash before its `ttl_days` reached 0.**
Either an admin ran **empty trash** / purged it, or it was **deleted while
already in trash** (which is a permanent hard delete - see the edge behaviours
above).

**`ttl_days` shows 0 but the item is still listed.**
Purge runs on a daily tick - an expired item lingers until the next run. Admins
can force it with `POST /api/admin/trash/empty`.

**Can't delete (or restore) on a particular mount.**
That storage is likely **read-only** - writes (including trashing and restoring)
return **403 `storage is read-only`**. See [read-only mounts](STORAGE.md#read-only-mounts).

**The log or the error tracker says `trash purge one failed … live rows are
still under the folder`, every day.**
Up to 0.62 the purge said so for each [held folder](#deleted-folders-the-trash-cannot-empty)
on every run, as a warning an error tracker files as an event. Since 0.63 it
is one INFO line per run (`trash purge: kept folders that live rows are still
under`), and the admin **Trash** page lists the folders with **Put back** and
**Move to trash**. A folder that the file manager shows empty while its files
are on the storage is usually one of them.

**Leftover `.filex-trash/…` objects on the backend.**
Purge deletes the DB row even when the storage delete fails (permissions, outage).
The object is orphaned but harmless; delete it with your storage's own tooling.

---

## Versioning

### How versioning works

Before filex overwrites a file, it can **snapshot the current bytes** so you can
roll back. Snapshots are copied into the **same storage backend** under
`.versions/<node_id>/<version_n>-<random>`, and each is recorded as a
`node_versions` row (version number, size, etag, and that key). A version is
always found by the key in its row: those an older filex took are
`.versions/<node_id>/<version_n>` and stay as they are. The random part is
there for two servers on one database and one storage: each writes, and when
something fails deletes, a copy of its own. Where the driver supports server-side copy the
snapshot is a fast backend copy; otherwise filex streams the bytes
(read → write).

Only **files** are versioned. Directories are skipped, and so are symlinks a
storage does not follow ([Symlinks](STORAGE.md#symlinks)); a link inside a
`local` storage's folder is catalogued as what it points at, so a linked file
is versioned like any other. A snapshot
is also skipped when there is nothing to capture - a brand-new file with no live
content yet, or a row whose object isn't on the backend.

A snapshot is **not a catalogue entry**. It belongs to its `node_versions` row,
which is keyed by the file it versions, and the storage sync never walks into
`.versions/` (nor `.thumbs/`, nor `.filex-trash/`). Older versions did: a full
scan minted a hidden, system-owned row for every snapshot folder and file, and
those rows could later land in the trash - where purging a folder row deletes
its whole prefix, i.e. the version history. The next full sync after upgrading
drops every such row from the catalogue (never from the backend), and the sync's
delete pass never moves anything inside these trees into the trash.

⚠ That last case is a **silent** skip: if the catalogued path and the object on
the backend ever disagree, the guard finds nothing to snapshot and reports
success. Every shipped driver normalises the key it is handed, so the two agree
in practice - but a storage **plugin** that does not would lose history with no
error anywhere. Plugin authors: normalise, and see [PLUGINS.md](PLUGINS.md).

⚠⚠ **Until v0.34.0 that disagreement was not hypothetical: it happened to
every moved or renamed file.** `Store.MoveNode` did not update `storage_key`,
so the row went on naming the old path, and versioning prefers `storage_key`
over `path` - the snapshot stated `ErrNotFound`, reported "nothing to
snapshot", and the destructive write went ahead with **zero versions written**.
The column now follows the path on a live row, and migration `00033` repairs
the rows that already exist, because nothing else would: the periodic walk
writes `seen_at` and `UpdateNodeMeta` and neither statement touches this
column. (It deliberately does *not* follow the path on a **trashed** row, where
`storage_key` is the only record of where restore puts the file back.)

**Restore** copies a recorded version back over the live file and refreshes the
node's size/etag. Passing `snapshot_current: true` snapshots the current content
**first**, so the restore itself is reversible.

⚠ It also **enqueues a virus scan of the restored file**. Snapshots themselves
are never scanned - every destructive write takes one, so scanning each would
multiply the scan load by the edit rate for bytes nobody can reach - which left
"overwrite the infected file with a clean one, then roll back" as a way to put
an infected file live. The restore is where that is closed; see
[PROTECTION.md](PROTECTION.md#restoring-is-a-write).

### Version retention

| Setting | Where | Default | Meaning |
|---|---|---|---|
| `versions.keep_n` | DB `settings` table, written by **Protection → Version retention** (`PATCH /api/admin/protection`, accepted range 0-1000) | **0** | How many versions of a file to keep. `0` means "not configured": the snapshot path applies its compile-time safety trim of **20** instead. |

This is the number of **newest** versions. While the
[protection period](#the-protection-period) is on (the default), the first
version of every hour of the last 48 hours and the first of every day after
that are kept on top of them until the period is over, and the daily sweep runs
with `keep_n = 0` as well, to let go of those that are. It then touches only
versions taken since the period was switched on, so a history that grew under a
larger `keep_n` is not cut by it.

So a file's history is trimmed to the newest **20** snapshots out of the box,
and to `keep_n` when an operator sets one - the snapshot path honours the
setting inline, so a value **above** 20 really does keep more (it used to claw
every node back to 20 on the next snapshot, which made larger values
meaningless). A `keep_n > 0` additionally runs a **daily sweep** over every node
that has version rows, so lowering the number reaches files nobody is editing;
see [Protection → Version retention](PROTECTION.md#version-retention-versionskeep_n).

Trimming removes both the `node_versions` row and the backing `.versions/…`
object (best-effort per object).

A file that is purged from the trash takes its whole history with it. So does
one removed by the storage sync after a delete outside filex, or deleted when
its bytes were already gone, when the protection period is off; while it is on
their versions
[wait for the file to come back](#a-file-deleted-or-renamed-outside-filex). Its snapshots are deleted
from the storage and its `.versions/<id>/` folder with them (best-effort; a
failure is logged and leaves an orphan). ⚠ Up to 0.49 nothing deleted them:
the `node_versions` rows went with the file's row, and the bytes stayed on the
storage where nothing could reach them. Those orphans are not cleaned up
retroactively; a `.versions/<id>/` folder whose id has no row any more can be
deleted by hand.

### What triggers a snapshot

**Every destructive write on the surfaces below.** Each of them calls the
pre-write guard, which snapshots what is about to be lost:

| Surface | Endpoint / entry point |
|---|---|
| Browser upload (single POST) | `POST /api/files/manager?action=upload` |
| Browser upload (staged / chunked) | `POST /api/files/upload/{id}/commit` |
| Public file-drop link | `POST /d/{token}` |
| Ticketed upload | `PUT`/`POST /u/{ticket}` |
| AI / REST write | `POST /api/ai/upload` |
| MCP `file_write`, `file_zip`, `file_unzip` | `/api/ai/mcp` |
| Uploader ([UPLOADERS.md](UPLOADERS.md)) | `POST /api/uploads` (and the deprecated `POST /api/sharex/upload`) |
| Archive extract / add | `POST /api/files/archive/extract`, `/add`; MCP `archive_extract` and `POST /api/ai/archive/extract` |
| Text / code editor save | `POST /api/files/save-text` |
| OnlyOffice save-back | `POST /api/files/onlyoffice/callback` |
| WebDAV | `PUT` |
| S3 gateway | `PutObject`, `CompleteMultipartUpload`, `CopyObject` |

⚠⚠ **`SFTP`, `FTPS` and `NFS` keep a version only where the storage says so.**
**Keep versions of files overwritten over SFTP, FTPS and NFS** on the storage's
page (`"protocol_versions": true` in its `config`, since 0.76) is **off** by
default, on new storages and on those from before the update: sync tools and
cameras write the same files all day over these protocols, and each version is
a whole copy that uses additional disk space. While it is off, a client that
opens a file over one of the three and writes over it destroys the previous
bytes with **no snapshot taken and no error**. A client that saves by writing a
new file and renaming it over the document (most editors, rclone) is the
exception: that rename takes the snapshot either way
([Programs that save by replacing the file](#programs-that-save-by-replacing-the-file)).

With it on, the three follow the rules below: a snapshot that cannot be taken
refuses the write, in the protocol's own words. NFS has no "save", a client
sends a file in pieces, so there the first write after a minute of quiet keeps
the version. The switch does nothing while *Keep a version before overwriting*
is off.

**The explorer's renames and moves are not in that table because they never
overwrite.** A rename onto a name that is taken is refused (`409 NAME_TAKEN`);
a move lands beside it as `name-copy`. ⚠ Until the rename was guarded it
replaced the file that held the name with no snapshot, and the catalogue then
dropped that file's row - so the versions it already had were lost with it. A
WebDAV `MOVE` sent with `Overwrite: T` replaces the destination at the client's
explicit request, and deletes it into the trash first (the protocol's
delete-before-move), so it stays restorable from there. An SFTP, FTPS or NFS
rename onto a file replaces its bytes. When what replaces a file this way is a
new copy of it, both are a save:
[Programs that save by replacing the file](#programs-that-save-by-replacing-the-file).

A snapshot is taken **only when** there is something to lose: the path already
holds a catalogued **file**. A brand-new file, a directory, and filex's own
internal trees (`.versions/`, `.thumbs/`, `.filex-trash/`, `.filex-drafts/`,
`.keepdir` markers) cost one indexed lookup and nothing else. So a draft,
which the editor saves into every few seconds, collects no version history;
once it is saved into its folder, its later saves are versioned like any
other file's.

**An empty state in the middle of a save is not kept.** Windows' WebDAV client
saves a file as an empty write followed by the content, a fraction of a second
later, and a new file starts out empty the same way. That empty state is left
out of the history when all of this holds:

- filex itself recorded the write that emptied the file, less than 10 seconds
  before the next one, by its own clock (not the storage's);
- the next write comes from the same person, over the same protocol, from the
  same address and with the same credential;
- the storage still holds nothing there: 0 bytes, and a read that ends at once.

In every other case the empty state is a version like any other, so a file
somebody empties and leaves empty is in the history. Content is always kept:
the rule only ever leaves out a version with nothing in it. *Take a version
now* and a restore do not use it. filex keeps these notes in memory, so a
restart in the middle of a save costs one empty version. Up to 0.74.0 every
such save left an empty version beside the real one, and half of the retention
limit went to them (GitHub #201); those already in a history stay until
retention trims them.

> ⚠ **This used to be untrue, and the untrue version was written down.** Until
> the pre-write guard landed, the only wired trigger really was the text-editor
> save, while this page and the `versioning` package doc both described a
> guarantee that covered uploads and archive extraction. The practical effect
> was that re-uploading a file over itself destroyed the old bytes with nothing
> kept, while editing the *same* file in the browser kept a version - so the
> feature looked like it worked right up until the moment you needed it.

**One write of a file at a time.** The snapshot and the write that follows it
are one turn: a second write of the same file, on any of the surfaces above,
waits for the first to land and then keeps what it left, so two saves at the
same moment lose nothing. SFTP, FTPS and NFS wait for the turn as well, also
where they keep no version. A write that has waited two minutes is refused like one
whose snapshot failed (below) and changes nothing. A rename or a move **onto** a
file over WebDAV, SFTP, FTPS or NFS counts as a write of it. Deleting a file, or
moving it somewhere else, does not wait for its turn. The turn is kept in the
server's memory: two filex servers on one database do not wait for each other.

**If the snapshot cannot be taken, the write is refused.** That is the whole
point: losing version history is not a reason to also lose the file. The
surfaces answer **503** with `"code": "SNAPSHOT_FAILED"` and the existing file
is left untouched. The answer says it in the reader's language (`error:
snapshot_failed`, [API errors](API-ERRORS.md#codes)) with a `request_id`; why
the snapshot failed is in the server's log under that id, not in the answer,
because the error names the storage's place on the server's disk. WebDAV
answers `503` with the id in its text.

Two batch surfaces differ, deliberately. Archive extract and the AI/MCP `unzip`
tool **skip just the refused member and keep going**, reporting a `refused`
count alongside `count`/`extracted` - a guard refusal is transient and
system-caused, unlike the permanent, user-caused skips in the same loop (a
zip-slip entry, a file/folder kind clash). If **every** member was refused and
nothing landed, they answer 503 `SNAPSHOT_FAILED` with the count rather than a
misleading `200 {"count":0}`.

Turning it off: *Keep a version before overwriting* on **Admin → Settings →
Protection** (seeded by [`FILEX_VERSIONS_ON_OVERWRITE=0`](CONFIGURATION.md#versioning-on-overwrite);
applies at the next start) makes the guard a no-op - writes then behave exactly as they did before it
existed. `FILEX_VERSIONS_FAIL_OPEN=1` keeps the snapshot attempt but lets a
failed one through instead of refusing the write. Both log a WARN at boot, so a
non-default state is visible without reading the config.

`save-text` has its own guardrails:

- **Body:** `{ "path": "<adapter>://<relative/path>", "content": "…", "expect": "<size>:<mtime ms>" }`.
  `content` is required (a body without it answers **400 `MISSING_CONTENT`**
  and writes nothing; `""` empties the file on purpose); `expect` is optional
  and refuses a save over a file that changed since the editor read it
  (**412 `PRECONDITION_FAILED`**, nothing written, no version taken).
  Saves of one file are serialised, so each one's snapshot is the whole file
  it replaced ([BACKEND.md → save-text](BACKEND.md#post-apifilessave-text-),
  GitHub #190).
- **Extension whitelist:** only text/code types round-trip here - `txt`, `md`,
  `json`, `jsonc`, `yaml`/`yml`, `toml`, `ini`, `env`, `csv`, `xml`, `svg`,
  `html`, CSS/SCSS/LESS, JS/TS/JSX/Vue/Svelte, and common source languages
  (`go`, `py`, `php`, `rb`, `rs`, `java`, `c`/`cpp`/`h`, `sh`, `sql`, …), draw.io
  diagrams (`drawio`, `dio` - their XML, saved by the draw.io viewer), plus
  special filenames like `Dockerfile`, `Makefile`, `.gitignore`,
  `.editorconfig`. Anything else returns **415 `extension not allowed for
  save-text`** - binary/office formats have dedicated edit channels (e.g.
  OnlyOffice).
- **Permission:** requires **≥editor** on the file ([RBAC](RBAC.md)) → **403**
  otherwise.
- **Read-only mount:** returns **403 `storage is read-only`**.

### Programs that save by replacing the file

Excel, Word and PowerPoint, most editors, and rclone's file cache do not write
into the document they have open. They write the new copy under a temporary
name, move the document aside, give the new copy the document's name and delete
the old copy. filex takes those steps for one save of the document, whatever
surface they arrive through (`filex mount`, WebDAV and rclone over it, SFTP,
FTPS, NFS, the REST API):

- the document keeps its place in the catalogue, so its version history,
  shares, permissions, tags, comments and star stay with it;
- what it held before the save becomes its newest version, as an upload over it
  would make it;
- the temporary copies do not stay behind, in the folder or in the trash;
- the file activity log still lists each step as it came, and then one change
  of the document, which webhooks see as `file.updated`.

| How the program saves | What filex receives |
|---|---|
| Office over `filex mount`, or any client that sends the steps as they come | the new copy, a rename of the document aside, a rename of the copy onto its name, a delete of the old copy |
| A program that saves on `filex mount` with one rename over the document, or with Windows' `ReplaceFile` | the same steps: the mount takes them for the program |
| rclone with `--vfs-cache-mode writes` or `full` | a rename of the document aside and its delete, then, a few seconds later, the new copy uploaded to its name |
| An editor over WebDAV, Windows' `ReplaceFile` | the new copy, then a `MOVE` onto the document with `Overwrite: T` |
| An editor or rclone over SFTP, FTPS or NFS | the new copy, then a rename onto the document |

The steps are joined only when every one of these holds. Otherwise each is
recorded as what it is: a new file, a move, a delete into the trash.

- One person took every step.
- Within two minutes, the time the new copy takes to upload left out: the
  document may have been moved aside up to two minutes before the upload
  began, and the next step may follow up to two minutes after it ended.
- On one storage.
- Files only, never folders.
- The copy that takes the name is new: its upload ended within the last two
  minutes, and the same person made it. Moving an existing file onto a document's name is a move, and the
  document goes to the trash.
- The document was renamed away and then deleted, or replaced by a WebDAV
  `MOVE` or `COPY`. Deleting a file and then making a new one with the same
  name keeps the two apart.
- *Keep a version before overwriting* is on. With it off there is nowhere to
  keep the previous content but the trash, and a save leaves it there. A rename
  over the document on SFTP, FTPS or NFS still keeps the document's place.

Two files whose names are swapped with three renames are never joined: nothing
goes to the trash.

Not joined:

- **The S3 gateway.** S3 has no rename: rclone over S3 copies and deletes, and
  the copy is a new object.
- **Steps more than two minutes apart**, the upload itself not counted. A
  program that writes the new copy to a cache first and uploads it more than
  two minutes later is such a case.
- **A restart between the steps.** filex keeps the steps it has seen in memory
  (for a day at most, the last few thousand of each storage).

### Versioning endpoints

**User (authenticated session/token):**

| Method & path | Body / query | Permission | Notes |
|---|---|---|---|
| `GET /api/files/versions` | `?node_id=N` | **≥viewer** | Lists that node's snapshots, **newest first** (version number, size, etag, created), and `restore_saves_current`: whether a restore keeps the current content by itself. |
| `POST /api/files/versions/snapshot` | `{ "node_id": N }` | **≥editor** | Records the current content as a new version on demand - the "take a version now" button in the details panel's **Activity** tab, which is where a file's history and its comments live. Writes an object into the node's storage. |
| `POST /api/files/versions/restore` | `{ "node_id": N, "version_id": V, "snapshot_current": true }` | **≥editor** | Copies version `V` back over the live file. |
| `POST /api/files/save-text` | `{ "path": "adapter://rel", "content": "…" }` | **≥editor** | Saves text and snapshots the previous content first (see above). |

**Admin only:**

| Method & path | Notes |
|---|---|
| `DELETE /api/admin/versions/{id}` | Hard-delete one version row **and** its backing `.versions/…` object. **409** `protected` while the [protection period](#deleting-something-earlier) holds it. |

**Agents** (since 0.50): the MCP tools `file_versions`, `file_version_restore`
and `file_snapshot`, and their REST twins `GET /api/ai/versions?path=`,
`POST /api/ai/versions/restore` and `POST /api/ai/versions/snapshot`, take the
file's **path** and run the routes above with the node it names - the same
permissions. From there an encrypted folder's key file is never rolled back
or snapshotted (`403 RESERVED_NAME`): rolling it back would bring back the key
a password change retired ([MCP.md](MCP.md#copy-apps-operations-trash-versions-archives-links)).

⚠ **The permission column is load-bearing, and it is new.** Before the release
this note ships in, these
routes had no ownership or ACL check of any kind: a `viewer`-role account could
`POST /restore` and overwrite the live bytes of any file whose node id it could
name, on **single-tenant installs too**. Restoring and snapshotting are writes,
so they now need **editor**, exactly like `save-text` beside them; listing stays
at **viewer**, because somebody who can read the file is not being told its
history is a secret.

⚠ Every one of these takes a raw `node_id`, so the node is resolved and
authorized before anything happens: existence (and **not trashed** - a trashed
row's live path is its `storage_key`, so restoring onto one wrote bytes to a
path the catalogue says holds nothing) → tenancy → the token's `root:`
confinement → RBAC. The first three answer **404**, identical to a node that
never existed, so the endpoint cannot be used to discover which ids are real;
only the RBAC refusal is **403 `insufficient permission`**.

⚠ `snapshot_current` is honoured only when the pre-write guard is switched off
(`FILEX_VERSIONS_ON_OVERWRITE=0`) or fails open (`FILEX_VERSIONS_FAIL_OPEN=1`).
With the guard on - the default - a restore
already snapshots the bytes it is about to replace, and doing it twice would
record identical content and spend a retention slot on the duplicate. See
[Restoring is a write](#restoring-is-a-write) below.

### Restoring is a write

A restore replaces the live bytes at an unchanged path, so it is treated as one:

- **It goes through the pre-write guard.** Before the copy, the bytes that are
  about to be destroyed are snapshotted, and a snapshot that cannot be taken
  refuses the restore with **503 `SNAPSHOT_FAILED`** instead of overwriting them
  unrecoverably - the same contract every other write surface has. ⚠ Restore was
  the one write in filex that skipped this until the release this note ships in, so rolling back twice in
  a row destroyed whatever was live in between with nothing recorded.
- **Nothing readable is put back into an end-to-end encrypted folder.** A version
  saved before the folder was encrypted is refused with **409
  `E2E_PLAINTEXT_REFUSED`** (`version_not_encrypted`): the file and the history
  stay as they were ([E2E-ENCRYPTION.md](E2E-ENCRYPTION.md#ways-plaintext-still-reaches-the-server)).
- **Nothing from before a new folder key is put back into an encrypted folder.**
  After a re-key no password opens such a file there, so the restore is refused
  with **409 `E2E_KEY_REPLACED`** (`before_key_change`) and nothing changes. The
  trash follows the same rule. A new password alone keeps the key, and then
  everything still comes back
  ([E2E-ENCRYPTION.md](E2E-ENCRYPTION.md#what-a-password-change-does-not-undo)).
- **The version it restores is not trimmed away.** Keeping the outgoing content
  adds a version, and in a full history that pushes out the oldest one. The one
  being restored is held until it is back, whatever this filex process saves or
  restores meanwhile, and the history is trimmed to its limit afterwards. (⚠
  The hold is that process's own: with several filex servers on one database,
  another one's trim can still take the oldest version at that moment. The
  restore then fails, or answers 404 when nothing was changed yet.) So with
  `versions.keep_n = 1` a restore leaves one version, the content it replaced.
  Two restores of one file run one after the other in one process, and one that
  has begun to write runs to its end when its caller goes away. A `version_id` that does not
  exist, is another file's, or whose content the storage no longer has answers
  **404 `version not found`** and changes nothing.
- **It emits `file.updated`.** Restores used to change a file's bytes and tell no
  webhook subscriber; they now go through the same post-write gate as an upload.
- **It enqueues a virus scan** of the restored file - see above.
- **It needs `≥editor`** on the file, like every other write.

⚠ Because the guard already snapshots the outgoing content, `snapshot_current`
only does work when the guard is switched off
([`FILEX_VERSIONS_ON_OVERWRITE=0`](CONFIGURATION.md#versioning-on-overwrite)).
With the guard on, honouring both would record identical bytes twice and spend a
retention slot on the duplicate. The restore dialogs follow it: with the guard
on they say that the current version is saved automatically, with it off they
offer the checkbox (`restore_saves_current` in the list's answer).

With `FILEX_VERSIONS_FAIL_OPEN=1` the guard cannot promise that the current
content is kept, so the dialogs offer the checkbox there too. Ticked, a version
that cannot be taken refuses the restore (503 `SNAPSHOT_FAILED`); not ticked,
the restore goes through without one, as that setting says.

### Versioning - failure modes & troubleshooting

**Version history is empty even though I've edited the file.**
Check which surface wrote it. **SFTP, FTPS and NFS take no snapshot unless the
storage's `protocol_versions` is on** (see above) - that is the likeliest
answer, and it fails silently. The
other three: the guard is switched off
([`FILEX_VERSIONS_ON_OVERWRITE=0`](CONFIGURATION.md#versioning-on-overwrite),
which logs a WARN at boot); directories and unfollowed symlinks are **never** versioned;
and the **first** save of a new file has no prior content to snapshot.

**A version I wanted is gone / "restore" can't find it.**
Retention keeps only the newest **20** versions per file - or `versions.keep_n`
when an operator has set one - and, while the
[protection period](#the-protection-period) is on, the first of every hour and
day; the others are trimmed after each new save. An admin `DELETE /api/admin/versions/{id}` also removes one permanently.
Once trimmed/deleted, a version is unrecoverable.

**`version belongs to a different node`.**
The `version_id` in a restore request doesn't belong to the `node_id` you sent.
Re-list with `GET /api/files/versions?node_id=N` and use an ID from that node.

**I saved the file, but no new version appeared.**
`save-text` treats snapshotting as **best-effort**: if the pre-write snapshot
fails (storage or DB hiccup) filex logs `save-text: snapshot failed (continuing
with write)` and **still saves your edit** - you keep the new content, but that
one pre-edit state wasn't captured. Check the server log.

**Can't save / snapshot on a particular mount.**
The storage is **read-only** (403 `storage is read-only`) - no writes, so no
snapshots either. Restore also writes the live file and needs a writable driver.

---

## See also

- [STORAGE.md](STORAGE.md) - mounts, adapters, read-only mounts, quota
- [RBAC.md](RBAC.md) - viewer / editor / admin levels and confinement that gate
  the trash list, restore, and save-text
- [CONFIGURATION.md](CONFIGURATION.md) - global config / env reference
- [SSO.md](SSO.md) - sign-in and account roles
