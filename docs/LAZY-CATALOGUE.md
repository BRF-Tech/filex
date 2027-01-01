# Lazy catalogue (local storages)

> Issue [#45](https://github.com/BRF-Tech/filex/issues/45) - idea by Alex
> (@ahjephson). Design note for `sync_mode: lazy`; the operator-facing summary
> lives in [STORAGE.md](STORAGE.md#lazy-catalogue) and the settings in
> [CONFIGURATION.md](CONFIGURATION.md#lazy-catalogue-settings).

filex keeps a **catalogue** of every storage: one row per file and folder. The
explorer lists from it, and search, shares, comments, tags, folder sizes, the
drive usage figure, the antivirus and the desktop sync all read it. Every other
sync mode builds it by walking the whole storage before anything else happens,
and keeps it current by walking the whole storage again. On a multi-terabyte
NAS that is hours of disk I/O before the first folder is right, and again on
every pass.

`lazy` turns that around for **local** storages: the folder somebody opens is
listed straight from disk at once and catalogued first, in the background; the
rest of the tree is catalogued afterwards (behaviour A) or only as people visit
it (behaviour B).

The storage form calls the mode **Live watching** (before 0.61: *Lazy catalog*;
`fsnotify`, which used to be *Live watch*, is now **Watch the whole storage**).
Since 0.61 (task #351) it is
the mode a **new** local storage gets when nobody chooses one, behaviour A -
from the environment seed every store package uses, the admin API,
`filex storage add` and the storage form alike (`model.DefaultSyncModeFor`; the
form reads it from the driver descriptor's `default_sync_mode`). A local folder
is one people write to without filex, and polled, a file copied into it stayed
invisible until the next scan; here the folder is read from the disk when it is
opened. Existing storages keep their mode: an administrator is offered the
switch (see "Admin and observability").

## The two behaviours

| | A - click first, fill in the background (default) | B - only on open |
|---|---|---|
| Config | `lazy_fill: background` | `lazy_fill: on_open` |
| Opened folder | listed from disk now, catalogued first | the same |
| Rest of the tree | a throttled filler catalogues it, then keeps refreshing folders nobody watches | never, unless an operator runs a full scan |
| Search, folder sizes, drive usage | complete once the filler converges; say so until then | say plainly that they cover visited folders only |
| Antivirus, tags, thumbnails | follow the catalogue: eventually everything | visited folders only |

Both behaviours share everything below; B simply has no filler.

## Per-folder catalogue state

Migration `00059_catalogue_folders` adds one table (SQLite, PostgreSQL, MySQL):

| column | meaning |
|---|---|
| `storage_id`, `path_hash` | the folder (primary key). `path_hash` is `pathkey.Hash(storage, path)`, the same key `nodes` uses; the storage root is `/`. |
| `path`, `depth` | the folder's canonical path (`/a/b`, `/` for the root) and its depth (root = 0). The filler walks the frontier shallowest first. |
| `state` | `uncatalogued` - discovered in a parent's listing, never listed itself (the filler's frontier). `catalogued` - its listing has been applied. `watched` - catalogued and under an fsnotify watch in this process. |
| `reconciled_at` | when the last complete listing of this folder was applied to the catalogue. |
| `visited_at` | the last time a person opened it (the watch LRU's clock, and the "visited" of behaviour B). |
| `watched_at` | when the current watch was placed; `NULL` = no watch. |
| `reconcile_on_open` | a watch was evicted, expired or lost: the catalogue may have drifted, reconcile before trusting it. |
| `entries`, `held_back` | what the last listing saw, and how many deletions the guard held back (see below). |

No row at all means "not catalogued". A folder a scan exclusion (`scan_exclude`,
issue #44) covers never gets a row: it is not part of the catalogue.

The store methods over this table are written once, in
`internal/db/catalogue_folders_sql.go`, and every driver embeds them with its
dialect (`$N` placeholders and real timestamps on PostgreSQL; MySQL's upsert
rewrite; timestamps bound as text on SQLite and MySQL). They were first
written once per driver, and the duplication gate
(`web/tests/quality/duplication.test.ts`) found four verbatim blocks between the
two copies.

`watched` describes this process. At start every `watched` row is demoted to
`catalogued` with `reconcile_on_open` set - the watches died with the old
process, and changes made while nobody was watching are exactly what a reconcile
is for.

### Transitions

```
            parent listed            folder listed            watch placed
 (no row) ───────────────▶ uncatalogued ─────────▶ catalogued ─────────▶ watched
     │                                    ▲          ▲   │                  │
     └────────── folder listed ───────────┘          │   └─ re-listed ──────┤
                                                     └──── evicted / TTL / restart
                                                           (reconcile_on_open = 1)
```

A folder that disappears from its parent's listing (and is confirmed gone) loses
its row and every row under it.

## Reconciling one folder

`reconcileFolder(dir)` is the one operation everything else is built from:

1. **Refuse** a path the storage's scan rule skips (filex's own trees, `scan_exclude`).
2. **Ensure the folder's own row** and its ancestors' (`protocolsync.EnsureDirChain`,
   quietly - see "Change frames").
3. **List** the folder from disk (`driver.List`, one directory, never recursive).
   A failed listing changes nothing.
4. **Apply** the listing with the scan's own per-entry code (`catalogueEntry`,
   through `applyListing`, which the full scan's `sync.walk` uses too): create
   rows for new entries (size, mime, etag, **mtime** - a row without one
   drifts later and makes the desktop re-download it), update drifted ones,
   settle landed staged uploads, repair a row left behind by a folder move. The
   encrypted-folder marker is applied first. Child folders are **not**
   entered; each gets an `uncatalogued` row.
5. **Record** the folder `catalogued` (or keep it `watched`) with `reconciled_at`.
6. **Delete pass** (see the invariant), which reads that record back.
7. **Hand off**, once 4-6 have committed: the new and changed rows go to the
   search index in one batch (content extraction is queued per file, as
   before), new or changed files to the antivirus.

### One transaction per folder

Steps 4-6 are **one database transaction** (issue #70; `Store.WithTx`, on
SQLite, PostgreSQL and MySQL alike): the folder's rows, the folders it
revealed, its state row and its removals commit together or not at all. A
folder too big for one is written in several, the last of which carries steps 5
and 6: a transaction ends at 500 entries, or after about 50 ms if that comes
first. On SQLite it holds the database's only connection, and every other
request waits until it commits. The 10 ms between two of them are for those
requests: opening a folder is several queries, and each would otherwise wait for
a transaction of its own. Step 7 still runs once for up to 500 entries.

- The transaction travels in the context. Every statement of every driver asks
  `db.Conn(ctx, pool)` for its handle, so the quota wrapper and the quota
  service, which pass the context on, join it with no code of their own
  (`internal/db/tx.go`).
- ⚠ Nothing that reaches the database through **another** handle may run
  inside it. The job queue shares the application's database but not the
  transaction, and on SQLite an enqueue from inside would wait for ever for the
  connection the transaction holds. That is why the search index (whose content
  hook enqueues extraction) and the antivirus are told in step 7, after the
  commit - and so never hear of a row that was rolled back.
- A store method that commits on its own (`LinkNodeTags`, the app-plugin
  writes) refuses to run inside one (`db.ErrNestedTx`) instead of waiting.
- A transaction that fails - an INSERT refused because another writer holds the
  key (on PostgreSQL that ends the transaction), a refused commit - is rolled
  back, and the folder is applied again one statement at a time: the per-entry
  path exactly as it was, where a row another writer won is re-read and carried
  on with.

The full scan applies each directory the same way, and only then walks into its
subfolders. Why it matters is under "Measured".

It never takes the storage-wide run lock (`runMu`) - a full scan and any number
of folder reconciles run side by side. Two reconciles of the SAME folder never
do: a per-folder lock dedupes them, and a request that arrives while one runs
marks it dirty so it runs once more afterwards.

What they do share is the storage's **row gate** (`internal/rowgate`, issue
#192), one folder at a time: a reconcile holds it alone from the folder's
listing to its delete pass's last drop, and the full scan holds it alone for
each directory it lists and applies. A rename, a move, a delete or a restore
filex is making on the storage - from the explorer, the queue, a protocol
server, the AI surface or MCP (since 0.55, issue #201) - holds it shared from
its first byte to its last row, so a folder is never judged while such a change is half way - the bytes
moved, the rows not yet - and two judgements of the same storage take turns
([ARCHITECTURE.md → The row gate](ARCHITECTURE.md#the-row-gate)).
The gate is taken before the folder's transaction opens, never inside it. A
reconcile never keeps a change out while it waits for the gate: a change that
holds it for 30 seconds defers the folder to its next reconcile.

A folder moved or trashed object by object on an object store does not hold
the gate (since 0.55): it fences its path and its destination's
(`rowgate.FenceCtx`). Once a reconcile holds the gate it reads the fence set: a
folder at or below a fenced prefix is deferred like a busy gate (`rowgate.ErrBusy`;
the filler tries it again later), and a fenced child of the folder is left out
of the listing and counted as seen, so the delete pass never removes the
source half way and the destination is not catalogued as a new folder. Every
other entry of the folder is reconciled as usual; once the fence opens, the
next reconcile sees the folder where the change put it, with its own row.

Running beside a full scan is safe because every create in both paths tolerates
losing the race: a unique-key refusal re-reads the row the other one wrote and
carries on with it (`walk`, `EnsureDirChain`). Inside a folder's transaction the
refusal sends the folder back to the per-entry path, which does exactly that
(see "One transaction per folder"). Before this change the walk
skipped the subtree of a folder row it failed to create, and a full scan that
met a folder reconcile at the top of a folder finished with a hole in its
catalogue.

## ⚠⚠ The deletion-safety invariant

> **A row is only ever removed because the folder that directly contains it was
> just listed, completely and successfully, and the row's entry was not in that
> listing and is confirmed gone.** A folder that was never visited or
> reconciled is never treated as deleted, however old its rows are.

Concretely:

- The delete pass is a **per-folder** step of `reconcileFolder`, never a
  storage-wide sweep. Lazy mode never calls `ListStaleNodes`: `seen_at` says
  nothing in a catalogue that is deliberately not walked.
- `deletePass(dir, listing)` refuses to run unless the folder's state row says
  it was reconciled by **this** listing (`reconciled_at` equals the listing's
  timestamp). A caller that reaches it any other way - an event handler, a
  cleanup, a future refactor - removes nothing. It runs inside the folder's
  transaction, after that row was written in it: its removals commit only
  together with the listing that justified them, and a transaction rolled back
  removed nothing (its search-index deletions wait for the commit too).
- Candidates are **direct children** of the listed folder only. A candidate's
  subtree goes with it only when the candidate itself is confirmed gone; rows in
  a child folder that still exists are never candidates, whatever state that
  child is in.
- Each candidate is confirmed with `Stat` (`ErrNotFound` only - any other error
  keeps it), for folders as well as files (the full scan skips the Stat for
  folders; lazy mode does not).
- Never a row the scan rule skips, never an unstored (in-flight) upload.
- **Guard:** the root that lists empty while the catalogue holds children is the
  signature of an unmounted mount point, and removes nothing. Otherwise, when 10
  or more children vanish at once and the listing saw fewer than 70% of them,
  nothing is removed (the full scan's ratio, per folder - a readdir that came
  back short from a network filesystem). The folder records `held_back`, is
  listed from disk until a later reconcile clears it, and the admin page counts
  it. A handful of files deleted outside filex is ordinary life and goes through.
- A removed row is **dropped from the catalogue** through the tombstone pass's
  own `dropRows` - deepest first, a folder only once nothing names it as its
  parent - and never put in the trash, which holds none of its bytes (issue
  #74). The storage is never touched.
- An fsnotify event saying a watched folder itself went away does **not** delete
  it: the watch is dropped and the parent's next reconcile decides.

The tests are built around this (`backend/internal/sync/lazy_safety_test.go`),
and each guard is break-tested: reverting it makes a test show rows wrongly
removed.

## Listing

`manager.go vfIndex` stays cache-first with a driver fallback, and gains one
rule. A folder is listed **from disk with the catalogue overlaid** when the
catalogue cannot vouch for it:

- the storage is `lazy` and the folder is not currently watched, or its last
  reconcile held deletions back;
- **any** storage whose first scan has not finished (`last_sync_at` unset) - a
  partly catalogued folder used to show only what had been catalogued so far;
- **any** storage while a later scan is part-way through that folder: a folder
  copied in from outside whose row is there and whose contents are not, or one
  too big for a single transaction. The scan keeps those folders in memory
  (`sync/scan_listing.go`, `Worker.CatalogueBehind`), so a restart or a
  change to the storage's settings in the middle of a scan forgets them, and so
  does renaming such a folder, until the next scan has listed it.

The overlay keeps what only the catalogue knows - id, owner, thumbnail, tags,
app badges - for every entry that has a row. An entry whose row has drifted
(`sync.ObjectDrift`) shows the disk's size and date. A row that is not on disk
is dropped, unless it is an upload whose bytes are still on their way. A listing
from disk also asks for the folder to be catalogued (see next section). When
the folder is current, it is listed from the catalogue exactly as before.

## Catalogue on open

Every listing of a lazy storage calls `Worker.CatalogueOpened(storage, dir)`:
non-blocking, deduplicated. A watched folder only has its LRU position
refreshed. Anything else is queued for `reconcileFolder` on a small pool that
always runs ahead of the filler; when it finishes the folder gets a watch and
its viewers get a refresh frame, so the next listing comes from the catalogue
with thumbnails and owners.

## Watches and their budget

One `fsnotify` watcher per lazy storage, on **visited** folders only:

- `lazy_max_watches` (default 1024): placing one more evicts the least
  recently opened.
- `lazy_watch_ttl` (minutes, default 60): a folder nobody has opened for that
  long loses its watch.
- An evicted or expired watch sets `reconcile_on_open`; the rows stay. The next
  open reconciles before the folder is trusted again.
- A burst of events for a folder becomes one reconcile of that folder after a 2 s
  quiet period - never a full scan (fsnotify mode walks the whole storage per
  burst).
- A kernel refusal (`ENOSPC`, inotify's own limit) is logged once and treated as
  a full budget.
- On a network filesystem or a FUSE mount there is no watcher at all (next
  section).

## Network filesystems: no watch, every open from disk

A watch (inotify, FSEvents, ReadDirectoryChangesW) reports what passes through
**this** kernel. When the storage's folder is on NFS, SMB/CIFS, 9P (WSL drive
mounts, VM shared folders), a cluster filesystem (CephFS, GlusterFS through
FUSE, Lustre, GPFS...) or any FUSE mount, a file another machine writes - or
another process writes past the FUSE layer - never passes through it. The watch
stays quiet, the folder counts as current, and it is listed from the catalogue
without the new file: exactly task #351's "it appeared once, then the folder
looked empty".

So when the lazy engine starts it asks which filesystem the storage's root is
on (`internal/netfs`: Linux `statfs` `f_type`; macOS `f_fstypename` and
`MNT_LOCAL`; Windows a UNC path or `GetDriveType` = `DRIVE_REMOTE`), and on a
network filesystem it **opens no watcher**. The rule is one function
(`sync.watchUntrusted`) shared with `fsnotify` (Watch the whole storage), which
on such a filesystem falls back to polling at the storage's interval, logging
it once - the way it already fell back for a driver that is not local. No folder is ever current, so every
folder somebody opens is listed from the disk with the catalogue laid over it
and reconciled again - the same path a process without inotify has always
taken. The filler and the refresh by `sync_interval_s` run as everywhere else.
A root whose filesystem cannot be told in 5 seconds (a hung mount) or at all is
treated the same way: a watch filex cannot vouch for is worse than none.

The storage page says so twice: the catalogue block's **Watched folders** reads
*None: network filesystem* (`catalogue.watch_off: "network_fs"`, with
`fs_type`), and a note under the form names the filesystem and points at
**[filex-watch](FILEX-WATCH.md)** on the machine the disk is attached to, which reports changes
the moment they happen. The admin storage answers carry it as `filesystem:
{"type": "NFS", "network": true}` for every local storage (the probe is
remembered for 5 minutes and waited for at most 2 seconds, so a hung mount
cannot hold the storage list).

⚠ **FUSE counts as a network filesystem, Unraid's `/mnt/user` included.**
`/mnt/user` is `shfs`, a FUSE filesystem that merges the array's disks and the
cache pool. inotify on it sees only the changes that go through `/mnt/user` on
the same kernel; a write through `/mnt/diskN` or `/mnt/cache`, the mover, or
another container mapped to a disk path bypasses it, and a watch there would
look trustworthy while missing exactly those files. Reading the opened folder
from the disk costs one directory listing per open (30 ms at the median in the
measurement below) and is right every time, so the decision is: no watch on
FUSE. The same holds for Docker Desktop's file sharing on macOS and Windows
(virtiofs / gRPC FUSE / 9P) and for WSL's `/mnt/c`.

## The background filler (behaviour A)

One goroutine per storage, resumable because its work list is the table:

1. The root, if it was never catalogued.
2. The frontier - `uncatalogued` rows, shallowest first, a batch at a time.
3. Once the frontier is empty the storage is **converged**: its `last_sync_at`
   is stamped and folder sizes are recomputed. From then on the filler refreshes
   catalogued folders that are not watched and whose `reconciled_at` is older
   than the storage's sync interval (`sync_interval_s`, default 15 minutes),
   oldest first.

Throttle: a short pause between folders while nobody is using the storage, a
long one (250 ms) for 15 s after anybody lists, searches or opens anything on
it, and every open request runs first. Scan exclusions apply (a skipped folder
never gets a row). Folder sizes are recomputed every 30 s while filling, not per
folder.

The filler reads its frontier a batch at a time, and an open runs ahead of it,
so the folder somebody just opened is usually still in the batch. Before each
folder the filler checks the state row again and skips one that is already
catalogued (or, when refreshing, listed within the interval or watched): it
used to list every opened folder a second time about two seconds later.

## Desktop sync pairs

A pair needs its whole subtree in the catalogue: the upload precondition the
engine sends (`expect=<size>:<mtime>`) is checked against the catalogue row. So:

- a recursive `watch` (the desktop's change stream) on a lazy storage queues its
  subtree for cataloguing, ahead of the filler - breadth-first, folder by folder,
  skipping folders reconciled within the refresh interval;
- while the desktop stays connected, the subtree is walked the same way again
  every refresh interval (the storage's `sync_interval_s`, at least 30 s). The
  engine asks the realtime hub which roots are watched right now
  (`Hub.WatchedRoots`). A paired folder nobody opens is not fsnotify-watched -
  the watch budget is for folders people visit - so without this, behaviour B
  would never see a change made outside filex inside a pair;
- the precondition falls back to the file on disk when there is no row, or when
  the row has drifted, so an engine that planned from a disk listing is judged
  against what it saw (and `expect=none` is refused when a file is already
  there);
- a reconcile that finds a real change in a folder that was already catalogued
  sends an ordinary change frame, which reaches `tree_change` watchers; the
  first catalogue of a folder sends a *derived* frame (explorers refresh their
  listing; mirrors ignore it, nothing changed on disk).

## Change frames

Cataloguing an entry that was already on disk is not a change: nothing is
announced per row, and `EnsureDirChain` runs without its "create" frames. What
is announced is per folder, after the reconcile:

| the reconcile… | frame |
|---|---|
| catalogued the folder for the first time | derived `modify` - explorers re-list, `tree_change` watchers and the `action=changes` log ignore it |
| found entries added, changed or removed in a folder it had catalogued before | `modify` - a real change, for everyone |
| found nothing | none |

The change log (`action=changes`) now skips derived events altogether: they
describe an aggregate or a catalogue refresh, never a change a sync client has to
fetch.

## Coverage in the UI

The listing, search and drive-usage responses carry a `coverage` object for a
storage whose catalogue is incomplete - a lazy storage that has not converged
(A), any lazy storage in behaviour B, or any storage still on its first scan:

```json
{"complete": false, "reason": "lazy_on_open", "catalogued_folders": 412, "pending_folders": 9001}
```

The shared explorer (`packages/core`, `lib/catalogCoverage.ts`) turns it into
one strip above the listing and the search results
(`data-testid="catalog-coverage"`), one sentence per reason:

| reason | the strip says |
|---|---|
| `first_scan` | the storage's first sync has not finished; search, folder sizes and usage leave part of it out |
| `lazy_filling` | filex is still cataloguing it (N % of the folders found so far) |
| `lazy_on_open` | only the folders people open are catalogued; search, sizes and usage cover those only |

A search typed at a storage's root spans every storage (the server's own rule),
so its strip names each storage that is not fully catalogued. The listing and
search responses carry `coverage` per storage in `storage_info`; the explorer
keeps the last answer, so a content search (which does not carry it) still gets
the strip.

Every folder whose subtree is not fully catalogued carries `size_partial` - its
size is drawn as a lower bound (`≥ 1.2 GB`) or `-` when nothing below it is
known, with a hover that says why. One helper (`useLocale.formatNodeSize`)
formats sizes for the list and the inspector's selection total, so they cannot
disagree. Home's drive card says **at least … used** when its figure is partial
(`/api/files/quota/storages` and `/api/admin/storages` both carry `coverage`
beside the figure). For a person who holds only some folders of the drive,
`/api/files/quota/storages` counts those folders, and carries `coverage` only
when one of them is not catalogued in full (the rule a folder's `size_partial`
follows; a file granted alone, the folder it is in), not because the rest of
the drive is still filling. A folder row such a person cannot open whole (one
on the way to a grant) carries the size (and the newest date) of what they hold
below it, or no size at all when that cannot be counted (never "at least 0"),
and its
`size_partial` still follows the folder's own subtree, so it may say "at
least" where their part is complete: a lower bound where the figure is exact,
never the other way round.

An administrator sees **Catalog everything** on the strip in behaviour B. It
starts the ordinary full sync (`POST /api/admin/storages/{id}/sync`; the id is
looked up at click time, so the listing never carries it) and says so once the
server has answered - "already running" when a scan held the storage before the
press (the server starts no second walk and answers `status: "running"`). It
then follows the scan to its end the way the admin panel's **Sync now** does,
through the same follower (`lib/storageWatch`): the storage list's `running`
flag (`GET /api/admin/storages`) until it drops, then `last_sync_state` for how
it ended - one read of the list per tick for every storage followed. Meanwhile
the strip says that storage is being cataloged and its button reads
"Cataloging…" (other storages' buttons are not held); the end is a notice that
stays up long enough to read - done (and the listing is read again), failed
(why is under the storage's sync runs in the admin panel), stopped, the storage
removed meanwhile, or, when the list could not be read for a minute, where the
admin panel shows how it ends.

## Admin and observability

- The storage form (web admin, new and edit) offers the sync mode for every
  storage - it offered none before - and `lazy` (**Live watching**) only for a
  driver whose descriptor carries `lazy_fields` (the admin descriptor endpoint
  adds them for `model.LazyDrivers`, today `local`). The new-storage form starts
  from the driver's `default_sync_mode`.
- A local storage that polls - one made before 0.61, which is never switched
  for anybody - carries `sync_suggestion: "lazy"` in the admin storage answers
  (`model.SyncModeSuggestion`). The storage list shows **Switch to live
  watching** beside its state, and its page a short explanation with the same
  button; one click sends `PATCH /api/admin/storages/{id}` with
  `{"sync_mode": "lazy"}` and nothing else.
- Under **Scan every (minutes)** the form says what the interval means for the
  chosen mode. For `lazy` it is this engine's refresh age, the safety net under
  the watches, and no load figure is given: the refresh pass is throttled and
  yields to people, and nothing times it as one walk ([STORAGE.md → How long a
  scan takes](STORAGE.md#how-long-a-scan-takes-and-the-interval-filex-suggests)). For `lazy` it draws the behaviour and the
  two watch knobs with the same field renderer as every other storage setting
  (`web/src/components/StorageSyncMode.vue`). The API refuses a value outside
  the bounds the descriptor advertises (`storage.ValidateLazyConfig`, 400).
- The storage page shows the `catalogue` block (`StorageCatalogStatus.vue`):
  progress, the filler's state in words, folders catalogued / waiting, the
  watch budget in use, folders with deletions held back. It refreshes itself
  every 5 s while the catalogue is incomplete, without touching the form. The
  storage list carries one line: *Catalog: N %* or *Catalogued as folders are
  opened*.
- `GET /api/admin/storages` and `/{id}` carry `coverage` (any storage whose
  figures are partial) and, for a lazy storage, a `catalogue` block:
  folders catalogued / pending / watched (and the budget), the filler's state
  (`filling`, `paused` - somebody is active, `converged`, `refreshing`, `off`),
  folders held back, reconciles since start. The storage page shows it.
- Prometheus: `filex_lazy_folders{storage,state}`, `filex_lazy_watches{storage}`,
  `filex_lazy_reconciles_total{storage,reason}`,
  `filex_lazy_held_back_total{storage}`.
- Log lines at INFO for filler start, convergence and each held-back deletion;
  at DEBUG per folder.

## Measured

A generated local tree of **100,020 files in 1,041 folders** (40 × 25 folders
of 100 files, plus 20 at the root), the real binary, Chromium through
Playwright, on a Windows 11 development machine with SQLite (2026-09-25):

| | behaviour A | behaviour B | `poll`, during its first sync |
|---|---|---|---|
| root, from the click to the rows on screen | 1.1 s | 1.6 s | 1.6 s - all 60 entries (it used to be the few the sync had reached) |
| a folder, from the double click to its rows (100 files) | 0.2 - 0.35 s | 0.2 - 0.4 s | - |
| the same while the filler works | 0.25 - 0.35 s | - | - |
| the opened folder catalogued (its rows get ids) | 1.0 s after it was on screen | the same | - |
| strip | "still cataloging (N % …)" | "Only the folders people open …" + **Catalog everything** | "first sync has not finished" |

Server side, 36 listings (from disk, merged, and from the catalogue) took
30 ms at the median and 72 ms at worst. Behaviour A converged on its own after
38.6 min (every file and folder catalogued, the strip gone, no folder size
partial). Behaviour B catalogued exactly the three folders that were opened and
nothing more in the following minute. The per-entry catalogue work is the
full scan's own (`catalogueEntry`): the filler ran at ~43 files/s while the
measurement polled the storage's figures every second (each poll sums every
row, and SQLite has one connection), the full scan at ~82 files/s alone. Issue
#70 made that work cheaper for both; see the next section.

### Catalogue rate: one transaction per folder (issue #70)

The same tree, the binary before #70 (`d6ab747c`) and the one after, run one
after the other on the same Windows 11 machine with SQLite by
`scripts/measure-catalogue-rate.mjs`: behaviour A with the storage's figures
polled every second until it converges, then, on the same server, a `poll`
storage's first sync (2026-09-25). The machine was busier than for the figures
above - the old filler made 34 files/s here, not 43 - so compare within the
table:

| | before | after | |
|---|---|---|---|
| behaviour A, the filler to convergence | 2,923 s - 34 files/s | 1,056 s - 95 files/s | 2.8× |
| full scan (`poll`, first sync), its first 60 s | 59 files/s | 118 files/s | 2× |
| full scan, the whole run | 2,163 s - 46 files/s | 617 s - 162 files/s | 3.5× |

Where the time went: a folder's rows were written one statement at a time - on
SQLite an fsync per commit - and every new row was indexed on its own, one
Bleve write that waits for the disk each: about 10 ms a file on this machine,
most of the cost. The reconcile alone on 1,000 files made 85 files/s before
and 539 with no search index at all.

What bounds the catalogue now is the content extraction it queues for every new
file (as before): four queue workers, each job a Bleve write and commits of its
own on the same database. With `FILEX_SEARCH_CONTENT=0` the new filler
converged in 213 s (470 files/s). With extraction on, the catalogue finishes
first and extraction catches up behind it - 53,680 jobs were still queued at
convergence, and the new binary's full scan above ran while they were being
worked through.

## What is refused

- `lazy` on a driver other than `local` (400 on write; an old row falls back to
  polling with a warning). The watch budget and the per-folder listing are local
  disk features.
- A manual folder rescan (`POST …/sync?path=`) is still the old, locked,
  recursive rescan; a full scan (`POST …/sync`) is still the full scan, and on a
  lazy storage it also records every folder it listed as catalogued.
