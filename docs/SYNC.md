# Folder sync

Keep a folder on your computer and a folder on a filex server in step, in both
directions. This is the Dropbox-shaped feature: files live on your disk, work
offline, and catch up when you reconnect.

It is available two ways, and they are the same engine:

- **The desktop app** - Settings ⚙ → *Synced folders*. Runs in the background
  while the app sits in the tray.
- **The CLI** - `filex sync`, for servers, scripts and headless machines.

Both read and write `~/.filex/sync/pairs.json`, so a folder paired in the app is
visible to the CLI and the other way round.

**`FILEX_SYNC_DIR` moves that whole directory** - pairs and the per-pair
baselines - somewhere else. The
[portable Windows app](DESKTOP.md#portable-windows) sets it so its state lands
beside the `.exe` rather than in the home directory of a machine the user is
only borrowing; set it yourself when you want a self-contained checkout or a
test run that cannot disturb your real pairings. An empty value is ignored.

---

## Quick start

```bash
filex client login                        # once, per server
filex sync add ~/Documents/work docs://work
filex sync run                            # one pass
filex sync run --watch 30s                # keep going: changes sync as they happen;
                                          # every 30 s it ASKS what changed, and walks
                                          # every pair once in a while (--full-every)
```

The remote side is always `storage://path`. A bare path is ambiguous as soon as
a server hosts more than one storage, so it is refused rather than guessed.

---

## What it does, and what it refuses to do

Sync deletes files for a living, so the rules below are chosen so that the
failure mode is *too many copies*, never *the file is gone*.

| Situation | What happens |
|---|---|
| First run of a pair | **Nothing is deleted.** Both sides are merged. |
| New on one side | Copied to the other |
| Changed on one side | Copied over |
| Changed in **both** places, to the **same bytes** | Nothing to keep twice: the path is settled, no copy is made |
| Changed in **both** places, differently | **Both are kept, on both sides** - yours keeps its name, the server's version lands beside it as `report (server copy 2026-08-07 14-05).xlsx` here *and* on the server |
| Deleted on one side, untouched on the other | The delete carries across |
| Deleted on one side, **edited** on the other | The edit wins; the file comes back |
| A folder on one side, a file of the same name on the other | Refused, nothing touched - the same collision the server-side guard rejects |

### A conflict compares the bytes first

"Changed in both places" is decided on size and modification time, and most
such changes are the same file: a pair whose history was lost, a reinstalled
client, a scanner that touched a timestamp. So before keeping two copies the
engine downloads the server's version and **compares it byte for byte** with
yours. The same bytes settle the file; only a real difference makes a copy.

When it does, the copy goes to the server too, under the same name, and both
files are recorded at once - a copy you later tidy away on the server is
deleted here as well instead of coming back as a new
file. A copy's name never nests: a conflict on `report (server copy …).xlsx`
makes another `report (server copy …).xlsx`, not `report (server copy …)
(server copy …).xlsx`, and a name already taken gets ` (2)`. (Before this, one
busy spreadsheet on a client that kept losing its history grew 14,724 nested
copies, one every ~30 seconds.)

The person who saved the server's version gets a notification that says their
version is the copy now ([API.md](API.md#conflict-copies)); you get none for
your own save at another computer. Files On-Demand does the same, and there it
is your version that gets the second name. Nobody is told by a pair of a single
file, whose copy stays on this computer, or by a copy that could not be uploaded
at once.

### An edit made while a run is busy is not lost

A run of a large tree takes a while - a first sync can take hours. Only what
the run actually **transferred** is recorded as in step; a file that changed
on either side while the run was busy with others keeps its previous history,
so the next run sees the change and carries it across.

### The first run never deletes

With no record of a previous sync there is no way to tell *"you deleted this"*
from *"you have not downloaded it yet"*. Guessing wrong empties someone's
folder, so the first pass is a union merge. From the second run on, deletes
propagate.

### A first run that would re-upload a stale copy asks first

With no history, a file that is **new here** and a file that was **deleted on
the server** look exactly the same - and the first run copies both up. That is
right for a folder you are pairing for the first time, and exactly wrong for
an old mirror of a folder that has since been tidied on the server: one client
put 9,665 cleaned-up files back that way.

So a first run that would upload **more than 100** files the server does not
have, into a server folder that **already has files**, holds them instead. The
rest of the run goes ahead (downloads, identical files); the held items - and
any file that differs between the two sides - are left exactly as they are,
and the pair shows `holding N item(s)` until you decide:

```bash
filex sync confirm <pair-id>   # they are wanted: the next run uploads them
filex sync discard <pair-id>   # they are stale: deleted from this computer - each one the server still has a copy of
```

`discard` deletes a held file only when **the server still holds an identical
copy of it** - the same bytes (sha256) - that you can reach: in your trash on
the server, or elsewhere in the pair's storage. Deleting it then loses nothing.
Every other held item stays where it is and **stays held** (released, the next
run would upload it again, the very thing the hold stops), and `discard` says
why, file by file:

| Reason (`--json` code) | The file stays because |
|---|---|
| `discard.kept_no_copy` | the server has no identical copy of it - it may be the only copy there is |
| `discard.kept_changed` | it changed after it was held (or while the server was being asked): that is not what you decided about |
| `discard.kept_unchecked` | the server could not be asked (offline, an older server, its search off and the trash without it) |
| `discard.kept_failed` | it had a copy and could not be deleted (`params.error` says why) |
| `discard.kept_synced` | the engine has it in step with the server by now; it is not held any more |

What it deletes is **deleted** - not moved anywhere on this computer. How it
looks for a copy, with the endpoints the server already has plus one:

- **Your trash.** The trash listing (`GET /api/files/manager/trash`, read once)
  gives the entries of the file's size, its own name first; a trashed file has
  no download, so `POST /api/files/manager/trash/same` has the server compare
  the file's sha256 with each entry's bytes and answer "same" or "not" - for
  entries your own trash listing shows, and nothing more
  ([TRASH-VERSIONING.md](TRASH-VERSIONING.md#trash-endpoints)).
- **The pair's storage.** The search (`GET /api/files/search`) by the file's
  name and exact size, under the pair's storage; each hit (at most 4) is
  downloaded and hashed on this computer. A server whose search is off cannot
  look there.

`discard` asks the server, so it needs the pair's account signed in, like
`sync run`. With `--json` it writes one event per line
(`{"event":"discard","code":"discard.deleted","params":{"path","where"}, "message"}`,
then one per file left with its reason, then `discard.done` with `deleted`,
`kept` and `still_held`), the message in the `--lang` language - what the
desktop app shows. A first sync into an **empty** server folder is never held.
`filex sync list --json` carries `hold_new` and `held` for the desktop app,
which offers the same two choices.

### An interrupted first run resumes

A run of a large tree can be cut short - a closed laptop, a killed watcher, a
dropped connection. Two things make the next run pick up where it stopped
instead of starting over:

- **The engine checkpoints its history while it works.** Every 50 settled
  transfers (or 15 seconds), the files that are now in step on both sides are
  written to the pair's history - uploads included, with the server asked for
  what it stored. The next run is then an ordinary incremental one: it finishes
  the transfers that were still pending and touches nothing that settled.
- **Files with no history that match are adopted, not conflicted.** A download
  stamps the server's own modification time on the local copy, and two files
  with no history, the same size and a modification time within **two
  seconds** of each other are taken to be the same file (FAT stores times in
  two-second steps, and some tools land a millisecond off). Outside that window
  the usual rule applies and both copies are kept. Change detection against a
  recorded baseline stays exact - the tolerance exists only for files with no
  history.

A checkpoint records only files that settled on both sides; everything else is
still "never synced" and is copied across, never deleted.

### A mirror that is missing is not a mirror that was emptied

If a pair's local folder is **gone** - its drive unplugged, the folder moved by
hand - while the pair still has history, the run refuses and says so. Creating
the folder empty and carrying on would read as "every file deleted here", and
the next round would carry that to the server. Use `filex sync move` if the
folder moved, plug the drive back in, or `filex sync remove` to stop syncing
it. The same holds for the server side: a folder that could not be **listed**
(a timeout, a proxy error) fails the run instead of reading as deleted - only a
folder the server says does not exist is skipped.

### Where a synced folder can be

Not on a drive of `filex mount`, not in a vault `filex vault mount` opened, and not around
one: an encrypted folder reads as plain text there, and syncing would put that on the
server. `sync add` and `sync move` refuse such a folder. A pair whose folder comes to be in
such a place later is refused at every pass: nothing is read, uploaded, moved or deleted on
either side, its status says why, and it goes on as before once the drive is elsewhere.

filex asks the system what the folder is on, the drives of `filex mount` whether it is
theirs, and a WebDAV server of this computer whether it is filex. What one of them knows to
be filex's is refused, always (`pass.on_drive`, `pass.drive_inside`).

Two places **may** be one, and only you know: a drive that a program of this computer
serves and that does not say it is filex, such as your own Samba or WebDAV share
(`pass.place_served`, `pass.served_inside`), and a place the system does not describe, as in
some sandboxes (`pass.place_unknown`). They are refused until you say that the folder is
neither on a filex drive nor in an open vault:

```bash
filex sync add --not-filex /mnt/share docs://share   # a new pair
filex sync allow pair-1                              # one that is refused
```

In the desktop app you are asked when you choose the folder, and a refused folder has the
button **It is neither, sync it** in App settings. Your word is kept with the pair. It holds
for that folder and for what is attached there now: when the pair moves (`sync move`, which
takes `--not-filex` too) or something else is attached there, you are asked again. It never
lifts the refusal of what is known to be filex's.

`filex sync check-folder <folder> [--json]` says what filex makes of a folder without adding
it.

A program that passes a vault on under its own name, such as `rclone mount`, is not
recognized.

### One engine per folder on this computer

Two engines on the same pair at once - the desktop app and `filex sync run` in
a terminal, or two copies of the desktop app (an installed one and the
Microsoft Store one sign in with the same accounts) - would each plan from the
history the other is about to overwrite: files uploaded twice, conflict copies
out of nothing, a delete carried to the side that did not ask for it. So every
run holds an **operating-system lock** on its pair
(`~/.filex/sync/locks/<pair-id>.lock`; `LockFileEx` on Windows, `flock`
elsewhere) and a pair another process holds is left alone:

- `filex sync run` says `pair-1: lock: busy - another filex on this computer is
  syncing this pair (process 1234, …)`, syncs the other pairs, and exits with
  **status 4** (**1** when a pair it did sync had a failure).
- `filex sync run --watch` holds its pairs' locks for as long as it syncs them.
  A busy pair gets no pass and no watches; the watcher keeps asking (every few
  seconds - no server traffic) and takes the pair over, with a full pass, as
  soon as the other process stops: `pair-1: lock: acquired`. The desktop app
  shows the busy state under that folder instead of an error, and does not
  restart anything.

The lock belongs to the process: when it ends - quit, crashed or killed - the
operating system lets go, so there is never a stale lock to delete. The
`.lock` files themselves stay (they are a few bytes); deleting one does not
free a pair, and is not needed.

### Deletions are restored from the server's trash

A deletion on either side ends up in **the server's trash**, and that is where it
is restored from (the Trash in the file list, `filex trash`): a file you delete
here is deleted on the server, which moves it to its trash; a file deleted on
the server is moved to its trash there and then **deleted here**. A restored
file comes back down on the next run.

Since 0.57 sync keeps **no local trash**. It used to move what it deleted into
a hidden folder in your profile (`~/.filex/sync/trash`, copied and then removed
when the sync folder was on another drive) - a second copy of a file the server
already keeps, and the exact pattern an antivirus's ransomware detection looks
for: Bitdefender stopped `filex.exe` mid-sync and quarantined the files.
A deletion is now a plain delete, and only of what sync has carried: a folder
deleted on the server keeps anything in it that sync never carried (a folder
sync ignores by name, a file it could not read), and the run says so. What an
older version already put in `~/.filex/sync/trash` is still swept after its 30
days.

### Clocks are never compared across the two sides

An upload gives the server its own modification time, so the two sides
legitimately differ the moment after a successful sync. Comparing them would
make every file look permanently conflicted. Each side is compared against what
*it* looked like at the end of the last run instead, which also means clock skew
between your machine and the server changes nothing.

---

## In the desktop app: "Keep on this computer"

Nothing below changes when the desktop app drives the engine - but you rarely
type any of it there. Right-click a folder, a single file, or a whole storage in the window →
**Keep on this computer**, and the app makes the pair for you: one root folder
per account, chosen once (and movable later from Settings), with every kept item
mirrored under it as `<root>/<storage>/<path…>`. **Sync this folder…**, beside it
on a folder's menu, makes the pair with a local folder you pick instead - the
same `filex sync add` as Settings' *Sync a folder…*. **Sync this file…** on a
file's menu does the same for one file (`filex sync add … --file`): you pick the
folder, and the file is kept there under its own name, so a settings file can
live where its program reads it. Every row then carries a badge
saying where it lives - ✓ here, ◐ holding kept items below, ⟳ syncing now,
☁ online-only. Keeping a parent absorbs kept children into a single
pair; **Keep online only** removes the pair and asks whether the local copy
should go to the Trash or stay. See
**[docs/DESKTOP.md](DESKTOP.md#keeping-folders-on-this-computer)**.

The app also has a **Pause sync** switch (tray menu and Settings). Paused, it
runs no watcher at all - for any account, and across restarts - until it is
resumed. A `filex sync run` you start in a terminal is not affected: the pause
is the app's, not the pairs'.

A pair that is holding items for a decision (`hold_new` / `held` in
`filex sync list --json`) gets a notice on its card in Settings with the count
and two buttons - **Upload them** runs `filex sync confirm <pair>`, **Delete
from this computer** runs `filex sync discard <pair> --json` with the pair's
account after asking, and then lists the files it left here, each with the
engine's reason - and the account's watcher is restarted after either.

Settings' **Download limit**, **Upload limit** and **When to sync** presets are
handed to every watcher as `--limit-down` / `--limit-up` (KiB/s) and
`--window HH:MM-HH:MM`; a change restarts the watchers. Nothing is passed while
they are left at *Unlimited* / *Any time*. The window is the engine's to read:
the app asks [`filex sync window --json`](#filex-sync-window) and stores what it
answers.

The app reads the watcher's [event stream](#the-event-stream---json) (`--json`)
and shows each event's sentence as the engine said it, in the language of
the account it syncs: the app passes no `--lang`, and the engine asks the
server (a language a language pack adds included). An account language that
changes restarts that account's watchers.

When the server refuses an account's token (HTTP 401 - revoked or expired), the
engine stops instead of retrying, and the app keeps that account's watcher
stopped - across restarts - until you **Reconnect** it. Reconnecting as the
same person keeps the account's pairs, so the next round is an ordinary
incremental one.

⚠ A pair's remote path may not contain a `..` segment. Nothing legitimate needs
one - the server resolves paths from its own storage root - and a client that
turns a remote path into a local folder name would otherwise be told, by the
server, to write outside the folder the user chose.

---

## Commands

```
filex sync add <local-folder> <storage://path> [--account <label>] [--file] [--not-filex]
filex sync allow <pair-id>
filex sync check-folder <local-folder> [--file] [--json]
filex sync add --on-demand <filex-folder> <storage://> [--account <label>]   # Windows, see below
filex sync list [--json]
filex sync move <pair-id> <new-local-path> [--not-filex]
filex sync remove <pair-id>
filex sync run [--pair <id>] [--account <label>] [--watch <interval>] [--live=false] [--dry-run] [--quiet] [--transfers <n>] [--paused]
               [--limit-down <KiB/s>] [--limit-up <KiB/s>] [--window HH:MM-HH:MM]
               [--watch-max <duration>] [--full-every <duration>] [--json] [--lang <tag>]
filex sync window [HH:MM-HH:MM] [--json] [--lang <tag>]
filex sync do <pair-id> [--json]                            # one change, from standard input
filex sync pending [<pair-id>] [--account <label>] [--json]
filex sync confirm <pair-id>
filex sync discard <pair-id> [--json] [--lang <tag>]
filex sync on-demand status [--json]
filex sync on-demand unregister <pair-id> | --all [--by msstore|nsis|cli] [--dry-run]
filex sync pin <path> | unpin <path>
```

`move` repoints a pair at a folder (or file) that you have **already moved** on
disk, and keeps its sync history - the next run is an ordinary incremental pass,
not a first-run merge. Removing and re-adding the pair instead throws the history
away, and the merge that follows treats every file the machine ever uploaded as
changed in both places. The new path must exist: a pair pointed at nothing would
be created empty on the next run, and an empty mirror under surviving history
reads as "every file deleted here". (The desktop app's *change the filex folder*
uses `move` for exactly this reason.)

`--transfers` caps how many uploads and downloads run at once - **4 by default**,
`1` restores the fully serial engine. A tree of small files is otherwise priced
at one full round-trip per file; measured on a live deployment, 2 GB of ~400 KB
files crawled at 0.24 MB/s with the network idle. Folder creation still goes
first, and deletes and conflict copies still run one at a time in the planner's
deepest-first order. Server folders are listed eight at a time for the same
reason: the inventory of a 3,000-folder tree is minutes rather than a quarter of
an hour.

`--limit-down` / `--limit-up` cap the transfer rate in KiB/s - **all transfers
of the run together**, not each one: `--transfers` only changes how many files
move at once, never how fast. A first sync of 52 GiB once held a server's
~18 Mbit line for nine hours and everyone else using that server felt it. The
limit paces the file bodies, not the connection, so the client's
dead-connection pings are never delayed by it.

`--window 22:00-07:00` only starts rounds between those local times (a window
may wrap midnight). A round still busy when the window closes is stopped the
way Ctrl-C stops it - its checkpoint written - and carries on in the next
window. Outside the window a watcher says `sync: waiting for the sync window …`
once and waits; a one-off `sync run` leaves the pairs synced before and says so
(`sync: outside the sync window …; folders synced before wait for it`).

A pair's **first** sync is not held to the window. A pair that has never
finished a round (it has no baseline yet) syncs at once, outside the window
too, and that round is not stopped when the window closes; the window holds the
pair from its second round on. So a folder added at noon with *Evenings &
nights* chosen is on the computer at once, not at 19:00 (before 0.68.2 it
waited, and nothing on the computer said why). A watcher reads the pair list
while the window is closed as well, so a pair added then gets its first round
straight away. A first round stopped part-way - the app quit, the computer shut
down - has left a checkpoint, and the rest of it waits for the window like any
other round.

The `transfer:` progress line carries bytes and, after the first few seconds,
an estimate: `transfer: 120/11704 (1.2 GiB of 52.6 GiB, about 8h 10m left)`.

`--dry-run` prints exactly what would happen and touches nothing - worth running
the first time you pair a folder that already has files in it.

`--file` pairs **one file** instead of a folder: `filex sync add ~/notes.md
docs://team/notes.md --file`. Same planner, same rules - the snapshots simply
carry one entry. Both sides keep the file's name (a pair that renamed across
would sync the wrong entry, so it is refused). Only the file's folder is
watched, one level deep, so pairing `~/.bashrc` does not watch your whole home
folder. If a file of that name is already on both sides, the first run keeps
an identical copy as it is, and keeps both of two different ones (the server's
beside it under a conflict name). In the desktop app this is **Sync this file…**
on a file's menu, or a file picked in *App settings → Sync a folder…*
([DESKTOP.md](DESKTOP.md#syncing-folders-by-hand)).

`--account` limits a run to the pairs recorded against one signed-in server. One
token authenticates against exactly one server, so the desktop app runs one
watcher per account rather than one for all of them.

`--quiet` drops the per-file lines and keeps the summary - but progress lines
still print: inventory counts while the server tree is listed, `transfer: 12/345`,
settling. A first sync of a large store spends minutes listing before it
transfers anything; silence there reads as a broken app. (The desktop app gets
the same reports as `progress` events of the [event stream](#the-event-stream---json).)

`--json` writes the [event stream](#the-event-stream---json) instead of these
lines; `--lang` is the language of its messages.

A watcher started with `--watch` **re-reads `pairs.json` the moment it
changes** (and on every tick besides), so a folder paired - or unpaired -
while it runs starts syncing (or stops) at once. The desktop app keeps one
watcher per account alive for days and does not restart it for a new pair.

`--live=false` turns the live paths below off and leaves the plain interval
poll - the behaviour before v0.43.

Removing a pair stops the syncing and **leaves every file where it is**, on both
sides. Unpairing is not deleting. (An on-demand pair is the exception, because
most of its files were never here: [below](#files-on-demand-windows).)

`--paused` syncs nothing: no pass starts, nothing is uploaded or downloaded in
the background. It is the desktop app's *Pause*. A watcher started with it still
hosts its [on-demand folders](#files-on-demand-windows), so a file opened in
File Explorer still downloads and *Free up space* still frees one; the changes
made there wait in the folder's queue until a run without `--paused`.

## Files On-Demand (Windows)

On Windows a pair can show a storage in File Explorer **without downloading
it**: every file and folder on the server is listed there with its size and
date, and a file downloads when something opens it - Explorer, an editor, a
script. Explorer's *Always keep on this device* and *Free up space* work as
they do for OneDrive. It needs Windows 10 1709 or later and an NTFS volume.
The desktop app turns it on with one switch
([DESKTOP.md](DESKTOP.md#files-on-demand-in-file-explorer-windows)); from a
terminal it is a preview, behind `FILEX_ONDEMAND=1`:

```
set FILEX_ONDEMAND=1
filex sync add --on-demand %USERPROFILE%\filex\my-server docs://
filex sync run --watch 30s
```

- The folder is the sync root, and the storage is a folder in it,
  `<folder>\<storage>` - the same layout the desktop app's filex folder has, so
  a kept (ordinary) pair of another storage in the same folder keeps syncing
  and the on-demand engine leaves it alone. One registration per folder.
- **Files appear only while a `filex sync run` hosts the folder.** Without one,
  Explorer says the cloud file provider is not running; files already here open
  as usual. *Free up space* asked for meanwhile is done when a run hosts the
  folder again. A program that frees a file itself (`CfDehydratePlaceholder`)
  gets the same "not running" error at once, rather than waiting.
- What `sync run` does for it: answers Explorer's requests (a listing, the bytes
  of a file, a delete, a rename), sends changes made here to the server (new
  files, edits, a rename or a move as a server move, a delete to the server's
  trash), and refreshes what the server changed in the folders Explorer has
  listed. A folder nobody has opened is not listed here, and the engine never
  lists it on its own. An `access.changed` from the server (a share taken
  away) has every listed folder asked again.
- The rules of folder sync hold: an edit made here and on the server keeps both
  ([the naming](#a-conflict-compares-the-bytes-first)); a server delete of a
  file changed here sends your version back; a name this computer cannot hold
  is shown under a [safe name](#names-your-computer-cannot-hold), and an
  account's own folder under its [owner's name](#accounts-own-folders).
- End-to-end encrypted folders are not shown; a read-only folder's files are
  read-only here.
- `filex sync pin <path>` / `unpin <path>` are *Always keep* and *Free up
  space*; the running `sync run` downloads or frees the files.
- `filex sync on-demand status` lists the on-demand folders, whether Explorer
  has them registered and how many changes are waiting for the server; with
  `--json` each also has its registration id (`root_id`, the key under
  `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\SyncRootManager`).

**Taking a folder out of File Explorer.** `filex sync remove <pair-id>` (or
`filex sync on-demand unregister <pair-id>`) refuses while a `sync run` hosts
the folder (stop it first: a run still connected would send the removal of
the placeholders to the server as deletes), then:

- a file that was downloaded becomes an ordinary file and stays;
- a file changed here and not yet on the server stays (it is not synced any
  more: copy it somewhere first, or let a run send it before removing);
- a file that is only on the server - never opened, or its space freed - goes
  from this computer; the server keeps it;
- a folder becomes an ordinary folder, and goes if nothing is left in it;
- anything made here that never became a server item is not touched.

`--dry-run` lists what would happen and changes nothing. `--all` takes every
on-demand folder out; `--by nsis` limits it to the folders one copy of filex
registered (what the desktop app's uninstaller runs).

**Two copies of filex on one computer** (the Store app and the installer, or
the app and a CLI) never host one folder twice: each pair records which copy
registered it (`FILEX_COPY`; `cli` when it is unset), the other copies report
`ondemand.other_copy` once and leave it, and take it over only when that
registration is gone.

## The event stream (`--json`)

`filex sync run --json` writes **one JSON object per line on stdout** instead
of the plain lines - for a program that supervises the engine. The desktop app
starts every watcher this way (`--watch 30s --quiet --json`, no `--lang`: the account's language)
and reads nothing else: until 0.54 it read the plain English lines with regular
expressions, so a reworded sentence silently broke the status under a folder,
and the engine's errors reached a Turkish window in English.

```
{"event":"hello","code":"hello","params":{"protocol":1,"version":"0.54.0","lang":"tr"},"message":"filex eşitleme motoru 0.54.0"}
{"event":"progress","pair":"pair-1","code":"progress.transfer_eta","params":{"phase":"transfer","done":120,"total":11704,"bytes_done":1200000000,"bytes_total":52600000000,"eta_seconds":29400},"message":"dosyalar aktarılıyor - 120/11.704, 1,2 GB / 52,6 GB - yaklaşık 8 sa 10 dk kaldı"}
{"event":"pass","pair":"pair-1","code":"pass.done_failed","params":{"planned":2,"applied":1,"failed":1,"duration_ms":412},"message":"2 değişiklikten 1 tanesi yapıldı, 1 tanesi başarısız oldu"}
{"event":"error","pair":"pair-1","code":"pass.action_failed","params":{"error":"download a.txt: connection reset"},"message":"Bir öğe eşitlenemedi: download a.txt: connection reset"}
```

- `event` - what kind of report it is; `pair` - the pair it is about, when it is
  about one; `code` - the exact report, stable across releases; `params` - its
  figures and facts, typed; `message` - the sentence a person reads.
- **A program shows `message` and acts on `event`, `code` and `params`. It never
  parses `message`.**
- Everything is on stdout, in order: a pass's `pass` event comes first and its
  `error` events right after it, so a reader can clear a folder's error on a
  pass with `failed: 0` and set it on each `error`.
- The run's end is one `fatal` event (`params.exit` is the exit status); nothing
  more is written to stderr. stderr then carries only what the engine could not
  say on the stream - a crash, or a flag an older engine does not know.

| `event` | `code`s | `params` |
|---|---|---|
| `hello` | `hello` | `protocol` (1), `version`, `lang` (the language of the messages) |
| `progress` | `progress.inventory`, `progress.listing`, `progress.listing_here`, `progress.plan`, `progress.transfer`, `progress.transfer_bytes`, `progress.transfer_eta`, `progress.settling` | `phase` (inventory, plan, transfer, settling), `here`, `listed`, `folders`, `done`, `total`, `bytes_done`, `bytes_total`, `eta_seconds` - each when the phase has it |
| `hold` | `hold` | `count` - items held for a decision (see `sync list --json` for the pair's numbers) |
| `pass` | `pass.in_step`, `pass.done`, `pass.done_failed` | `planned`, `applied`, `uploaded`, `downloaded`, `removed_here`, `removed_server`, `conflicts`, `identical`, `held`, `failed`, `duration_ms` |
| `error` | `pass.action_failed`, `pass.failed`, `lock.failed` | `error` - the engine's own words (English) |
| `error` | `pass.on_drive`, `pass.drive_inside`, `pass.place_served`, `pass.served_inside`, `pass.place_unknown` | `path` - the folder that cannot be synced, or the drive inside it; `can_allow` - it is not known to be filex's, and `filex sync allow` lifts the refusal |
| `error` | `pass.name.taken`, `pass.name.server_refuses`, `pass.name.image` | `name`, `reason`, `local` (the name here), `other` (the server item a copy here stands for) - one per item a pass could not sync because of its name, on every pass ([below](#names-your-computer-cannot-hold)) |
| `note` | `pass.raced`, `pass.skipped`, `pass.removed` (0.57; was `pass.trashed`) | `detail`, `count`, `example` |
| `note` | `pass.name.synced_as` | `name` (the server's path), `local` (the path here), `why` (`reserved`, `forbidden`, `trailing`, `too_long`, `twin`) - one per item kept here under a safe name, on every pass |
| `lock` | `lock.busy`, `lock.acquired` | `state`, `detail` - who holds the pair |
| `local` | `local.watched`, `local.too_large`, `local.unavailable` | `state` (watched, too-large, unavailable), `detail`, `interval_seconds` |
| `live` | `live.connected`, `live.polling`, `live.offline`, `live.off` | `state` (connected, polling, offline), `detail`, `interval_seconds` |
| `window` | `window.waiting`, `window.closed`, `window.outside` | `window`, `start`, `end`, `opens_at` (RFC 3339: when it opens next) |
| `fatal` | `signed_out`, `pairs_busy`, `no_pairs`, `pairs_unreadable`, `window.bad`, `window.empty`, `fatal` | `exit`, `error`, and `pairs` / `input` for the codes that have them |
| `ondemand` | `ondemand.connected`, `ondemand.uploaded`, `ondemand.kept`, `ondemand.freed`, `ondemand.removed_here`, `ondemand.kept_edit`, `ondemand.kept_folder`, `ondemand.conflict`, `ondemand.changed_on_server`, `ondemand.name_skipped`, `ondemand.storage_adopted`, `ondemand.beside_storages`, `ondemand.server_done`, `ondemand.other_copy` | `path` (the file or folder here), `error`, and the facts of each code - one per thing an [on-demand folder](#files-on-demand-windows) did |
| `ondemand` | `ondemand.fetching`, `ondemand.fetched` | `path` on `ondemand.fetching` (the first file of the span). A program opened a file and it is downloading; `fetched` comes when the last download running at the same time has ended, failed ones included. One pair per span, however many files overlap. The desktop app installs no update and keeps the computer awake in between |
| `error` | `ondemand.unavailable`, `ondemand.failed`, `ondemand.server_retry`, `ondemand.server_refused` | `path`, `error`; `step` on `ondemand.failed` (the engine step that failed) |
| `discard` | `discard.deleted`, `discard.kept_no_copy`, `discard.kept_changed`, `discard.kept_unchecked`, `discard.kept_failed`, `discard.kept_synced`, `discard.done`, `discard.not_holding` (`filex sync discard --json`, 0.57) | `path`, `where` (a deleted file's copy on the server), `reason`, `error`; on `discard.done` `deleted`, `kept`, `still_held` |

**The language of `message`.** `--lang <tag>` (or `$FILEX_LANG`); without one,
the account's own language on the server; else English. filex speaks English
and Turkish itself; any other language is asked of the server - a
[language pack](PLUGIN-KIT.md) running there that adds it is fetched once when
the run starts, and a sentence the pack does not translate is English. The
sentences are the server catalogue's `server.sync.*` keys, so a pack translates
them like every other sentence the server writes. The `error` parameter (and
the error inside an `error` event's message) is the engine's own description of
what failed, in English.

The protocol only changes when a reader would misread the new stream (`hello`'s
`protocol`). An engine older than 0.54 does not know `--json` and refuses to
start with `unknown flag: --json`; the desktop app always runs the engine it
ships, so it meets one only when `FILEX_CLI` points at an older binary, and its
folders then say that the engine could not start, with that refusal.

### `filex sync window`

```
filex sync window [HH:MM-HH:MM] [--json] [--lang <tag>]
```

Reads a sync window exactly the way `sync run --window` does - an hour may have
one digit and spaces around the parts are allowed (`" 7:00 - 9:00 "` is
`07:00-09:00`) - and says whether it is open now and when it opens or closes
next. With `--json` the answer is one object: `ok`, `window` (the canonical
form to store and to pass to `--window`; `""` is any time), `start`, `end`,
`over_midnight`, `open`, `opens_at` or `closes_at` (RFC 3339), and `code` /
`params` / `message` (in the `--lang` language). A window the engine refuses is
`ok: false` with `code` `window.bad` or `window.empty` - the command still
exits 0 with `--json`, 1 without. The desktop app asks this before it stores a
window, and once at start for the one it has stored: its own parser of the
hours was stricter than the engine's and showed "no window" for a window the
engine ran with.

---

## How fast a change arrives

A watcher (`--watch`) does not wait for its next lap. Three things wake it:

- **The server announces its changes.** The engine opens the same WebSocket
  the web explorer uses and subscribes to every paired server folder with a
  *recursive* watch (see [Realtime](REALTIME.md#watching-a-whole-tree-sync-clients)).
  When a folder changes - a save in the web text editor, an ONLYOFFICE save, an
  upload, a delete, a rename, a write over WebDAV/SFTP/S3/NFS - that folder is
  reconciled on its own: one listing of it on the server and one on disk,
  instead of a walk of the whole tree. A change that adds or removes a folder
  widens that pass to the folder's subtree.
- **The local folders are watched by the file system.** A save on this computer
  reconciles the folder it happened in. The engine's own downloads raise
  file-system events too; a folder whose files still carry exactly what the
  last pass wrote is recognised from the disk alone and costs no request.
- **The interval** - `--watch 30s` - is now a question, not a walk. On each
  tick a pair whose stream is down asks the server's change log what moved
  under its folder (`action=changes`) and reconciles only that; a pair
  nothing points at costs nothing. The walk of a whole pair is the safety
  net underneath, on its own schedule (`--full-every`, 30 minutes by
  default), for changes the log cannot see.

Measured on one Windows machine against a local server, each over six edits
made at random moments:

| | before (poll every 30 s) | now |
|---|---|---|
| web text editor save → file on disk | 6.2-24.8 s, median 15.2 s | 0.19-0.22 s, median 0.20 s |
| ONLYOFFICE save (callback) → file on disk | 0.5-25.9 s, median 2.9 s | 0.19-0.21 s, median 0.20 s |
| save on this computer → on the server | 9.4-29.0 s, median 25.3 s | 0.43-0.61 s, median 0.46 s |

The numbers are mostly deliberate waits. An editor's save is several
file-system events, and a browser autosave or a force-save is a burst of
announcements, so the engine waits for a moment of quiet before it acts -
**150 ms** after a server announcement, **400 ms** after a local event - and
never more than **2 s** after the first change of a burst, so an editor that
saves every second is still synced while it keeps going, at most every two
seconds rather than once per save.

The watcher prints how changes reach it, and the desktop app shows the same
under each synced folder (the `live` event's sentence):

| Line | Meaning |
|---|---|
| `live: connected - watching N folder(s)` | subscribed; server-side changes arrive as they happen |
| `live: polling - …` | this server cannot announce changes (older than 0.43, or its realtime is off) - server-side changes are found by asking its change log on the next tick, or by the `--full-every` walk on a server that has no log; local changes are still sent at once |
| `live: offline - …; retrying in 8s` | the server is unreachable; reconnecting with backoff (1 s doubling to 1 min). Every reconnect asks the change log what happened while the connection was down, because those changes were announced to nobody. |
| `pair-1: local: poll-only - too-large\|unavailable - …` | changes made on this computer in THAT folder cannot be watched and are found by reading the folder on the next tick; the desktop app says so under the folder (`pair-1: local: watched` when it recovers) |

The tick stays at the `--watch` interval while the stream is live, and costs
one local fingerprint per pair: the walk of a whole pair happens on the
`--full-every` schedule whether the stream is up or down, so correctness
never depends on the new path alone.

### Changes made without the server

A synced folder is an ordinary folder: whatever changes in it while the server
is away is carried over when it is back. One thing a folder cannot say is that a
file was **renamed**: a pass sees one file gone and another one there, deletes
the first on the server and uploads the second, and the versions, share links,
tags and comments stay with the deleted one.

`filex sync do` is for a program that knows better, such as the
[desktop app's window](DESKTOP.md#working-without-the-server). It makes one
change in a pair's folder, given as a JSON object on standard input, and never
asks the server:

```
echo '{"op":"move","path":"Reports/a.pdf","to":"Archive/b.pdf"}' | filex sync do pair-1 --json
```

| `op` | | |
|---|---|---|
| `mkdir` | `path` | make a folder |
| `add` | `path`, `local`, `free` | copy a file or folder of this computer in; `free` takes the next free name when `path` is taken |
| `move` | `path`, `to` | rename or move; `to` is the new path, name included |
| `remove` | `path` | checks only, and answers with the file (`local`) to be deleted |
| `dismiss` | `seq` | drop a problem from the list below; without `seq`, all of them |

Paths are relative to the pair, in the server's names. With `--json` the answer
is `{"ok":true,"path":…,"local":…}` or `{"ok":false,"code":…,"error":…}`, with
one of `name_taken`, `name_invalid`, `not_here`, `encrypted`, `read_only`,
`outside_pair`, `sync_running`, `disk_full`, `in_use`, `server_refused` and
`failed`. When it is refused, nothing was changed.

A move is written down before the disk is touched, and the next pass applies it
on the server as a move **before** it compares anything. Before that it asks the
server where the item is, so one that was cut off in the middle, by the network
or by the computer going off, is finished once and not done twice. The item is
recognized by its identity on the server: if somebody else moved it, or put
another one in its place, that is respected and said. Everything else a pass
decides by the table at the top.

`filex sync pending` lists what the server does not have yet, and what ended
otherwise than it was meant, with the reason as a code: `name_taken_there`,
`gone_there`, `refused_there`, `folder_made_again`, `busy_there`, `in_use`,
`both_kept`, `came_back`, `kept_edit`, `delete_refused`, `name_taken_undone`.

`sync do` works beside a running watcher. While files of the pair are being
transferred it is refused with `sync_running`; ask again. A watcher from before
this version does not know of it, so the answer is the same as long as one runs.

What the server last said about the account's rights is kept with the pair:
nothing is changed in a folder that may only be read, and once the pair's own
folder is refused, nothing is sent.

### When both sides change the same file at once

Once changes travel instantly, "edited in the browser and on the desktop in the
same second" stops being a corner case, and the rule is the same as ever: both
versions are kept. Two things make it hold at that speed:

- A pass never replaces or trashes a local file that changed after the pass
  looked at it. A download re-checks the file right before it is put in place;
  if it was saved meanwhile, the download stands down, the watcher prints
  `~ … both versions are kept on the next pass`, and the pass that follows a
  second later keeps both.
- An upload carries the server version it was planned from, and the server
  refuses it if the file was saved in the browser after that (see
  [conditional uploads](UPLOADS.md#conditional-uploads-expect)). Same outcome from
  the other side. An older server ignores the precondition and the upload
  replaces the file as it always did.

Two conflicts on one file inside the same minute get two side copies
(`… (server copy 2026-08-07 14-05) 2.txt`), not one overwriting the other.

⚠ A delete is the one write without a server-side precondition: a browser save
landing between a pass's listing and its delete request is deleted with it -
into the server's trash, where it stays restorable. The window is one request.

### What the engine records after a pass

The baseline - what both sides looked like when they last agreed - is built
from what the pass **did**, not from a second look at both trees afterwards.
That second look used to fold anything that changed during the pass into the
baseline as "agreed", so a browser save that landed while a pass was running
was never downloaded, a local save made during a pass was never uploaded, and
a failed download of a changed file was recorded as done. A pass now records a
download as the file it wrote plus the server version it downloaded, an upload
as the file it sent plus the server's answer, and leaves every other row as it
was; anything that changed meanwhile is still a change for the next pass. It
also means a full check walks the server tree once, not twice.

---

## Encrypted folders

An [end-to-end encrypted folder](E2E-ENCRYPTION.md) syncs as the server holds
it: sealed files, and its key file, `.filex-e2e.json`, without which the copy
[cannot be opened by anyone](E2E-ENCRYPTION.md#a-copy-that-opens-needs-the-key-file).
Before 0.75.1 the key file was left out; the first run of 0.75.1 or later brings
it, also from an older server. Check a copy with `filex decrypt`.

The key file does not follow every rule of the others:

- Deleted here on its own, it **comes back**; the server's is never deleted for
  it. With the whole folder deleted here, it goes with the folder.
- When the key file here and the one on the server differ, with changes on both sides or
  no history to tell by, **both stay as they are** and every run says so. The server's is
  the one that opens the files there: move yours out of the folder, and the
  next run brings the server's.
- When the server cannot say what the key file is, nothing is done about it, and
  a refusal is reported: "not told" is never read as "deleted".

A pair of a folder **inside** the encrypted one has no key file to copy: keep
one yourself and pass it with `filex decrypt --marker`.

## What is not synced

- The engine's own state (`.filex-sync`), or it would sync its bookkeeping,
  which changes, which schedules another sync - forever.
- Its own half-written downloads (`.filex-part-*`). A download lands in a
  temporary file beside its destination and is renamed into place when
  complete; one left behind by a crash is never uploaded as a file nobody
  named.
- Symlinks. A link pointing outside the folder would upload files you never put
  there; one pointing inside makes the walk infinite. ⚠ This is the desktop
  engine walking a folder on **your** machine, and it is deliberately stricter
  than a `local` **storage** on the server, which follows in-root links and can
  be told to follow outward ones - see [Symlinks](STORAGE.md#symlinks). The
  difference is that a storage has a declared root to measure against and a
  cycle guard behind it; a sync folder is whatever you dragged in.
- OS clutter: `.DS_Store`, `Thumbs.db`, `desktop.ini`, recycle bins, in any
  letter case (`THUMBS.DB`).
- A file here whose name the server does not accept (a control character,
  a `\`, `...`; [File names](FILE-NAMES.md#the-names-filex-refuses)): it is
  reported, not uploaded and failed again on every pass.
- Anything unreadable - a locked file is reported, not fatal. One file must not
  stop the other thousand.

---

## Names your computer cannot hold

The server keeps the name a file was given, and your computer may not be able
to hold it. Windows refuses `< > : " | ? * \`, control characters, a name
ending in a dot or a space, and the device names `CON`, `PRN`, `AUX`, `NUL`,
`COM1`-`COM9`, `LPT1`-`LPT9`, `COM¹`-`COM³`, `LPT¹`-`LPT³`, `CONIN$` and
`CONOUT$`, with any extension. A Linux or macOS disk
holds 255 bytes in one name, Windows 255 UTF-16 units. Windows and macOS treat
`Rapor.docx` and `rapor.docx` as one name, and macOS also treats a name
composed and decomposed (`Bütçe.txt` from a keyboard and from a Mac) as one.

**Such a file is synced under a safe name.** A forbidden character and a
trailing dot or space become `_`, a device name gets a `_` in front, a long
name is shortened with its extension kept, and the second of two names that
are one name here gets ` (2)`: `report.` arrives as `report_`, `CON` as
`_CON`, `a:b.txt` as `a_b.txt`, the second `rapor.docx` as `rapor (2).docx`.
The folder lists it as "Synced to this computer as ..." on every pass. The
pairing between the two names is kept with the engine's state
(`names/<pair-id>.json`) and stays the same from pass to pass:

- a change you make here is uploaded to the server's **original** name;
- a change on the server is downloaded to the safe name;
- deleting it on either side follows the usual rules: a delete here goes to
  the server's trash, a delete on the server deletes it here (the server's
  trash holds it).

Nothing on the server is ever renamed or deleted because of a name.

⚠ The pairing lives only in that file. If it is lost (the engine's state
folder deleted, a new computer), a file kept under a safe name looks like a
new file of yours, and the next pass uploads it once under the safe name: a
second copy on the server, nothing lost
([known limits](FILE-NAMES.md#known-limits)).

**When the safe name is taken here** by a file that is not this one, the
server's file is not downloaded and the folder says so ("a file with the same
name already exists here"); rename one of the two and the next pass brings it
down.

**A file here that differs from a server file only in letter case** (or, on
macOS, in how its accents are encoded) is the same file: on a first pairing
the two are compared like any other pair, and kept as two copies only when
their bytes differ. It is never uploaded as a second file.

**A file here whose name the server does not accept** (a control character,
a `\`, `...`) is not uploaded, and the folder says so on every pass until it
is renamed.

A copy an older version wrote under another name (`report` for the server's
`report.`) is taken as that file when it is the same kind; a folder an older
version made out of a name (`back` for the server's `back\slash.txt`) stays
here, unsynced, and is reported (`pass.name.image`).

## Accounts' own folders

With the *own folder* of [New accounts](RBAC.md#a-folder-of-its-own) on, the
server stores each account's folder under the account's uid
(`docs/users/1a2b3c4d-…`): a username can change or be given to someone
else, a uid cannot. On this computer that folder is named after its owner
instead (since 0.68.2):

- **The name is the one the server tells.** Your own folder and the folders
  of others you can see (an administrator keeping the storage's root sees
  everyone's) take the owner's name: display name, then username, then
  address, the same name the explorer shows. The engine asks the server once
  every five minutes (`GET /api/files/capabilities` for which folders are
  whose, `GET /api/auth/me` for your own name).
- **Only on this computer.** On the server the folder keeps its uid: a change
  you make in `Ali Veli/` goes to `users/1a2b3c4d-…/`, and a change there
  comes down to `Ali Veli/`. The pairing is kept with the engine's state
  (`names/<pair-id>.json`), as for a [safe name](#names-your-computer-cannot-hold).
  Nothing on the server is uploaded, made, renamed or deleted because of it.
- **Given once, then kept.** The name is chosen when the folder first comes to
  this computer. An owner who changes their name later, an account deleted, or
  a server that stops telling, renames nothing here: the folder keeps the
  name it was given.
- **Told apart when two would meet.** Two owners of one name in a folder, or a
  real file or folder of that name beside it on the server, give the own
  folder the first eight characters of its uid: `Ali (1a2b3c4d)`. When even
  that is taken, it keeps the uid.
- **A folder of that name already here** that no other server item is (a pair
  added again over its old copy, or a kept folder taken in by its parent) is
  taken as that own folder: compared like any first sync, not copied again.
- **A copy made before 0.68.2 keeps its uid folders.** Renaming a folder on
  the disk under a running mirror is not safe (an open file, or a stop between
  the folder and the engine's record, would read as a delete), so it is not
  done. A folder that comes to that copy later (a new account) takes its
  owner's name. To have the names in an older copy, stop syncing the folder
  and add it again into an empty folder.
- **A server that tells nothing of own folders** (older than 0.64, which
  started telling the explorer) leaves every folder under its uid, as before.
- **Keeping My folder itself** (*Keep on this computer* on the folder, since
  0.69) gives its mirror the owner's name by the same rules, chosen by the
  engine (`<root>/<storage>/users/Ali Veli`). The name is taken when a server
  item beside it has it, a file has it here, or another synced folder holds
  it (or lies inside it); then the marked name, then the uid. A folder of
  that name that nothing holds is taken over: after *Keep online only* left
  the local copy, keeping the folder again pairs it with that same copy,
  compared like any first sync and not downloaded a second time. A mirror
  already under the uid keeps it. To choose your own path, use *Sync this
  folder…*.
- **Keeping the parent of a kept own folder** takes it in, as for any kept
  folder: the kept folder's pair goes, the parent's first pass gives the own
  folder its name again and finds the folder of that name already there
  (above), so nothing is downloaded again. This needs the server's answer
  about whose folders are whose on that first pass: when the engine has none
  (the server unreachable for that question), the copy under the owner's name
  is not recognised, the folder comes down under its uid and the named copy
  goes up beside it as a new folder. Keep the parent while the server answers.
  Only a pair you made by hand at a path of your own is downloaded again into
  the parent.

[Files On-Demand](#files-on-demand-windows) follows the same rules: the
placeholder of an own folder is named after its owner, its identity keeps the
uid, and a placeholder made before 0.68.2 keeps its name.

---

## Limits worth knowing

- **Change detection is size + modification time**, not a content hash. A file
  edited so that its size *and* timestamp are unchanged is not noticed. Hashing
  every file on every pass would make large folders unusable; this is the same
  trade-off rsync makes by default.
- **The live paths are an accelerator; the interval check is the guarantee.** A
  file written to the server's storage *behind filex's back* (not through
  filex) is not announced - see [Realtime](REALTIME.md#what-does-not-announce-itself) -
  and arrives with the next full walk (`--full-every`, below).
- **Asking, not walking.** The `--watch` interval (the desktop app uses 30
  seconds) looks at every pair, but a pair is only **walked** when something
  says so: its local tree changed (one local walk, no request) - normally the
  file-system watcher caught that already; the server's change log says
  something under its folder changed (`action=changes`, one request - asked
  only while the change stream is down, and once on every reconnect for
  whatever happened while it was); a folder whose last pass failed is due a
  retry (that folder only, with a growing gap); or `--full-every` passed
  (default 30 minutes), the safety net for changes the log cannot see - bytes
  written straight into the storage and found by a scan. Before this, one Mac
  with 7,048 synced folders listed its whole tree every round: 100-150
  thousand requests an hour, around the clock. Against a server without the
  change log, a quiet pair's walks back off from the interval to `--watch-max`
  (default 5 minutes) and snap back as soon as something moves.
- **Local events have platform limits.** The file-system watcher adds one watch
  per folder. On Linux that counts against `fs.inotify.max_user_watches`; on
  macOS every *file* costs a descriptor as well, so a pair of more than 4 000
  items is left to the interval check there (`FILEX_SYNC_WATCH_BUDGET=<n>` sets
  such a cap on any platform - useful on a Linux machine short of inotify
  watches). Either way the watcher says so once,
  for that pair (`pair-1: local: poll-only - too-large - …` or
  `… - unavailable - <reason>`, and `pair-1: local: watched` if it recovers),
  the desktop app shows it under that folder, and nothing else changes.
- **A full walk is a walk.** Very large folders take as long as a walk takes -
  the server side is listed eight folders at a time, the local side is one
  directory walk.
- **A dead connection is detected, not waited out.** The client pings an idle
  HTTP/2 connection (30 s) and bounds dialing, TLS and the wait for response
  headers; a transfer's body is deliberately unbounded, so a large file may
  take as long as it takes - a hang may not.
- **Moves are a delete plus an add.** A renamed 2 GB file is re-uploaded, not
  moved server-side.
- **A failed transfer is retried on the next run,** and is deliberately *not*
  recorded as settled - one broken file cannot wedge the folder. Since the move
  to staged uploads that retry is **cheap for large files**: anything from 8 MiB
  up is sent in chunks the server keeps, and the next run continues from the
  offset it reports rather than from byte 0 - across a restarted watcher, a
  closed laptop or a reboot. See *Resuming in the CLI* in `docs/UPLOADS.md`.

---

## Troubleshooting

**"The sync engine is not bundled with this build."** The desktop package could
not find the `filex` binary it ships. Install the CLI and point the app at it
with `FILEX_CLI=/path/to/filex`, or reinstall the app.

**Nothing transfers and the panel shows an error.** The line under each folder
is the engine's own last message **for that folder**. An error belongs to the
folder it happened in and disappears once that folder's next pass is clean, so
an error still on screen is one that is still happening; only a failure that is
not about any one folder (the engine could not start, the token was refused) is
shown under all of them. Every line the engine prints names its pair
(`pair-1: ! download a.txt: …`), so `filex sync run --pair <id>` in a terminal
shows the same thing with more detail. A summary ending in `, N failed` is a
pass that had errors; `note:` lines (a skipped symlink) are worth reading and
not failures.

**A conflict copy appeared and I only edited it in one place.** Something else
wrote to the server copy - another device, a share, or a web-UI save. Both
versions are on disk; keep the one you want and delete the other.

**Server-side edits take a tick to arrive instead of no time at all.** The
watcher is not subscribed to the change stream, so it has to ask on the
`--watch` interval rather than being told: its last `live:` line says why. `polling` means the
server is older than 0.43 or has realtime switched off; `offline` means the
socket cannot be opened - a reverse proxy in front of filex must pass WebSocket
upgrades for `/api/ws` (see [Deployment](DEPLOYMENT.md)).

**"sync folder … is missing but pair … has history; nothing was touched."** The
pair's local folder is not where the pair says it is. If you moved it,
`filex sync move <pair-id> <new-path>` keeps the history; if it lives on a drive
that is not plugged in, plug it in; if you meant to stop syncing it,
`filex sync remove <pair-id>`. The engine will not create the folder empty for
you - see above.

**"list …: HTTP 502" (or a timeout) and nothing happened.** The server folder
could not be listed, so the run stopped rather than treat the folder as gone.
It is retried on the next round.

**"pair-1: lock: busy - another filex on this computer is syncing this pair".**
Another process on this machine is syncing that folder right now - usually the
desktop app, or a second copy of it - and the process it names is the one.
Nothing was touched; see [One engine per folder on this
computer](#one-engine-per-folder-on-this-computer). Let that one do it, or stop
it (in the desktop app: *Pause sync*, or quit it) and run again; a `--watch`
takes over by itself. In the desktop app the folder says *Another filex on
this computer is syncing this folder*.

**The watcher stopped: "signed out: the server no longer accepts this token
(HTTP 401)".** The token was revoked (or has expired), and a watcher that kept
retrying it would only fill the server's log. `filex sync run` stops at the
first 401 with **exit status 3** - a pair skipped as busy exits 4, every
other failure 1 - so a supervisor can tell "sign in again" from "try again".
Sign in again
(`filex client login`, or *Reconnect* in the desktop app) and start it again.
A stop request (Ctrl-C, SIGTERM) cancels the run in flight cleanly: the
checkpoint is written, so the next run resumes where this one stopped.
