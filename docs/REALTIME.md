# Realtime updates & presence

An explorer with a live connection does **not** poll. It re-lists a folder when
the server tells it that folder changed, and it draws a presence strip of who
else is looking at it. Both travel over one WebSocket.

This page is the contract: how the socket is authenticated, what comes down it,
and - the part that decides how an integration behaves under load - how a burst
of changes is coalesced.

## The socket

| Step | Endpoint | Notes |
|---|---|---|
| 1. mint a ticket | `POST /api/files/ws-ticket` | Answers `{"ticket":"…","ws_url":"wss://host/api/ws"}`. The ticket is single-use and short-lived (60 s). |
| 2. open the socket | `GET /api/ws?ticket=<t>` | Also accepts the session cookie for a same-origin browser. |

Under a [base path](CONFIGURATION.md#base-path) both live under it
(`/filex/api/files/ws-ticket`, `/filex/api/ws`), and `ws_url` names it:
`wss://host/filex/api/ws`.

When the ticket is answered `401` the client is signed out: stop there, and ask
again once the person has signed in. The explorer asks again when a folder is
opened, `filex client` and the desktop app when they are signed in again. Any
other failure is worth another try, with a growing wait.

The ticket exists so an **embedded** explorer never holds a durable token: the
host application proxies step 1 (injecting its own credential server-side) and
hands the browser only the one-shot ticket, which the browser spends
immediately. A ticket inherits the caller's identity, RBAC and root
confinement, so a confined embed can only ever subscribe inside its own root.
A socket opened with an API token itself (rather than a ticket) is confined
the same way, by the token's `root:` and a trusted proxy's `X-Filex-Root`; up
to v0.50.0 it was not.

A socket lasts only while its account may act. A ticket whose account was
switched off, or whose tenant was suspended, after it was minted is refused
with `403`, and a socket already open is closed within about half a minute
with close code `1008` and the reason `account_disabled` or `tenant_suspended`;
opening it again is refused the same way.

It lasts only while the sign-in it was opened with does, too. When that browser
signs out, a password or two-factor reset ends it, or the API key is deleted, the
socket is closed with `1008` and the reason `signed_out`: at once on the server
where the person signed out or the password or two-factor was changed, within
about half a minute otherwise. A ticket taken with it opens nothing any more
(`401`).

### Client → server

```json
{"type":"subscribe","path":"main://reports/2026"}
{"type":"focus","file":"q3.pdf"}      // null clears it
{"type":"ping"}
```

`subscribe` moves the connection into one folder's room; there is one room per
`(storage, folder)`. Subscribing to a folder you may not read is refused with
an error frame and the socket stays open.

What a socket listens to - its room, and each [recursive watch](#watching-a-whole-tree-sync-clients) -
follows the rights of its account: they are asked about every 15 seconds, and
at once for whoever is sent `access.changed`. A folder that may no longer be
read goes silent, and its viewer leaves the presence strip:

```json
{"type":"error","path":"main://reports/2026","error":"forbidden"}
{"type":"watching","roots":["main://projects"],"errors":[{"path":"main://inbox","error":"forbidden"}]}
```

The first is the room's, the frame a refused `subscribe` gets; the second is
the watches as they stand now. When the folder may be read again it is heard
again without a new `subscribe`: the room gets a `change` (`modify`, no
`name`), each watch a `tree_change` with `overflow`, and `watching` comes once
more. A socket opened with an API token, or with a ticket one minted, also
follows the token: deleted, expired, without `read`, or held to another folder.

### Server → client

```json
{"type":"change","path":"main://reports/2026","action":"upload","name":"q3.pdf"}
{"type":"presence","path":"main://reports/2026","users":[{"id":4,"uid":"4","name":"Ayşe","file":"q3.pdf","avatar":"<data: URI or https URL>"}]}
```

`path` is echoed back exactly as **that** client spelled it on `subscribe`, so
an embed subscribing with a confine-relative path and a native panel using the
absolute one can both match frames against what they asked for.

`action` is one of `create`, `delete`, `rename`, `move` or `upload`; a rename
or move also carries `new_name`. An overwrite announces as `upload`. `modify`
(no `name`) is the folder-size refresh: about two seconds after a change, every
folder from the changed one up to the storage root is told to repaint its size
column - the folder's entries did not change. **It is advisory.** The only thing a client is required to do with a change
frame is re-fetch the listing - `action`/`name` are there for toasts and for
future incremental patching, and the sections below say exactly when they are
not populated.

One frame is about no folder at all and reaches **every open socket**,
subscribed or not:

```json
{"type":"app.updated","app":"drawio","version":"1.3.0"}
```

An administrator approved a version of an installed app - an upgrade, or
going back to the one before ([APP-PLUGINS.md → Updates](APP-PLUGINS.md#updates)).
Every open interface of that app offers to reload (the new interface has a new
address); nothing is replaced under it. Like every frame it is
sent without blocking: a socket that is not reading misses it and gets the new
version the next time it opens the app.

### When access changes

Since 0.54 an open explorer keeps the answers its right-click menu depends on -
which per-folder permissions are held at a path (`POST /api/files/manager
?action=allowed`), may this person start encrypting there (`POST
/api/files/e2e/allowed`) - so a menu opens on them at once
([INTEGRATION.md → Menus that hold still](INTEGRATION.md#menus-that-hold-still)).
The server says when they may have gone stale:

```json
{"type":"access.changed"}
{"type":"access.changed","scope":"all"}
```

| Sent to | When |
|---|---|
| every socket of the person named (`{"type":"access.changed"}`) | a grant to them is made, changed or revoked (`/api/files/permissions`, an invitation of an existing account, an administrator's revoke); their role or their own permission exceptions change; an encryption request of theirs is approved or rejected; an approval of theirs is spent at a create door |
| the members of a group | a grant to the group is made, changed or revoked |
| every socket of **one tenant's** accounts (`"scope":"all"`) | a tenant administrator changes a permission rule, a group or the tenant's encryption policy; the operator switches that tenant's encryption ceiling |
| every open socket (`"scope":"all"`) | the same changes made at the platform level (the platform's own administrators, the platform's policy), and any of them on a single-tenant install |

⚠ A tenant's change never reaches another tenant's sockets, nor the platform's
own accounts: the frame names nothing, but its timing alone would tell them
that something changed there.

The frame names **no path, no person and no reason**: it tells a client to ask
again, with its own credential, and the server answers as it answers any
question - nothing about what changed, or where, reaches anybody. Changes that
arrive within 250 ms of each other are one frame. A client that hears
`"scope":"all"` spreads its questions over up to two seconds, so a role edit
does not make every open explorer ask in the same instant. Like every frame it
is sent without blocking, and only to the process that made the change: a
socket that missed it (it was down, or connected to another filex process on
the same database) asks again when it reconnects, and an answer ages out after
30 seconds in any case.

### When the bell has something new

The bell asks for its unread count every 15 seconds
([NOTIFICATIONS.md → Cost](NOTIFICATIONS.md#cost)). The server says when there is
a reason to ask now:

```json
{"type":"bell.changed"}
{"type":"bell.changed","scope":"all"}
```

| Sent to | When |
|---|---|
| every socket of the person addressed (`{"type":"bell.changed"}`) | a notification to them is written: at once, or once with the digest for the kinds they hold for it |
| every open socket (`"scope":"all"`) | a notification addressed to nobody in particular is written, on an install without tenants |

⚠ With tenants the second one is not sent: its timing alone would tell one
tenant that something happened in another. Those rows arrive with the poll, as
before.

The frame names **no event, no path and no count**. The client asks for its own
bell with its own credential, and what it may see, what it muted and what its
tenant hides are decided there. Notifications within 250 ms of each other are one
frame, and a client that hears `"scope":"all"` asks within two seconds, at a
moment of its own. A socket that missed the frame (it was down, or connected to
another filex process on the same database) asks when it reconnects or at its
next poll.

### When the installed apps change

An open page reads the list of apps once: the rows of the right-click menu, the
*Apps* in the side menu, the sections of the details panel, which app opens a
kind of file, what the *New* menu can make. When that list may have changed it is
told to ask again (0.76.2):

```json
{"type":"apps.changed"}
{"type":"apps.changed","scope":"all"}
```

| Sent to | When |
|---|---|
| every open socket (`"scope":"all"`) | an app is installed, upgraded, put back to the version before, switched on or off, set up or removed; an administrator changes its actions, whether it runs on share links, or which app opens or draws a kind of file; its license stops or starts holding; it fails or recovers |
| every socket of **one tenant's** accounts (`"scope":"all"`) | an app is switched on or off, or allowed or not, for that tenant |

⚠ Apps are installed for the whole instance, so the first is told to every
tenant. The second is not: its timing alone would tell one tenant that something
changed in another.

The frame names **no app, no version and no list**. What a person is offered
depends on their role, their permissions and their tenant, so the client asks
`GET /api/files/plugins/actions` and the capabilities again with its own
credential. Changes within 250 ms of each other are one frame, and a client that
hears `"scope":"all"` asks within two seconds, at a moment of its own.
`access.changed` makes it ask too. A page asks again when its socket comes back
after a drop; one with no socket (the admin panel away from the files, an embed
whose host passes no WebSocket through) asks when it comes back on screen, and
after its own changes.

⚠ What is **open** does not follow the new list. An app's window, a file open in
an app, an open section of the details panel, the selection and unsaved changes
stay as they are, also when the app was switched off or removed; the next opening
uses the new list. A new version of an open interface is offered with *Reload*
(`app.updated`, above).

## Editing together's socket

An app's interface with `files:co-edit` (0.56), and filex's own text editor,
edit a file together through filex's relay, and each member's page has a socket of its own for it:
`GET /api/coedit/ws?ticket=…`, opened with the single-use ticket the join
answered (`…/coedit/{sid}/ticket` mints another after a drop). It is not this
socket: no rooms, no presence, nothing coalesced - every sealed entry of the
session, in order, each once, and the other members' sealed cursors. A
cursor reaches the members of its own filex process at once and those of the
other processes through the database (each member's last cursor is a row,
written at most twice a second, read with the log every 2 s): several
processes on one database need nothing else between them. Its frames and
rules are in
[APP-PLUGINS-API.md → Editing together](APP-PLUGINS-API.md#editing-together-coedit-056).

## Coalescing: what a burst looks like on the wire

A folder can change far more often than a listing is worth re-fetching, and two
shapes make that concrete (both measured on 2026-09-06):

- **One NFS write is not one change.** NFSv3 has no "close", so an NFS client
  sends an independent `WRITE` RPC per `wsize` chunk and the server commits on
  each one. A `cp -p` of a 5 MB file over a real mount produced **6**
  announcements - one `CREATE` plus five 1 MiB `WRITE`s - for one file.
- **Extracting a 5 000-file zip produced 5 000 announcements**, one per member,
  over roughly three minutes.

So each room emits on the **leading edge** and merges the rest:

- The first change in a quiet room goes out **immediately**, with nothing added
  to it. A single ordinary upload's write-to-visible latency is untouched.
- Anything arriving on top of a recent change is merged into **one** trailing
  frame per window. The window starts at **200 ms** and doubles per flush up to
  **1.5 s**, so a short burst settles almost at once and a long job costs a
  bounded trickle instead of thousands of frames.
- The window resets the moment a change arrives into a room that has gone
  quiet.

Merged frames carry a `count`:

```json
{"type":"change","path":"main://","action":"upload","name":"big.iso","count":5}
```

| Field | Meaning |
|---|---|
| `count` absent | one change - every frame a client saw before coalescing existed, so an older reader needs no change |
| `count` > 1, `name` present | that many **identical** changes (the NFS case above: the same upload of the same name, over and over) |
| `count` > 1, `name` absent | that many **different** changes; naming one of five thousand would be worse than naming none |

⚠ **Nothing is dropped, only merged.** A burst always ends with a frame that
reflects its final state - a folder whose last frame was swallowed would show a
stale listing until the person navigated away and back, which is worse than the
noise coalescing exists to remove.

### What this means for an integration

Treat a change frame as *"this folder changed, re-fetch it"*, and debounce the
re-fetch **with a ceiling**. A plain trailing debounce starves: while frames
keep arriving closer together than the debounce window, each one cancels the
pending reload and the folder is never re-listed at all. The bundled explorer
(`@brftech/filex`, and therefore the web app, the desktop app and every embed)
debounces 200 ms with a 2 s ceiling for exactly that reason.

## Watching a whole tree (sync clients)

A room is one folder, and a connection sits in one room at a time - the right
shape for an explorer, which shows one folder. A client that **mirrors** a tree
(the desktop sync engine, `filex sync run --watch`), or keeps up with it (`filex
mount`), needs every change at any
depth, for several trees at once, without appearing in anybody's presence
strip. That is a watch:

```json
{"type":"watch","paths":["main://projects","main://inbox"]}
```

- **Recursive**: a watch on `main://projects` hears every change at or below
  that folder.
- **The set is replaced** by each `watch` message; `[]` clears it. Up to 1 000
  roots per connection.
- **Silent**: a watcher is not a viewer - it is never listed in a presence
  roster and never receives presence frames.
- **Authorised like a subscribe**: the ticket's confinement, then RBAC ≥ viewer
  on the root, then the tenant boundary. Grants in filex are additive (a grant
  on a folder covers everything below it), so whoever may read the root may
  read every folder under it: the root is what is asked about, not each event.

Every `watch` is **acknowledged**, even when every root was refused:

```json
{"type":"watching","roots":["main://projects"],"errors":[{"path":"main://inbox","error":"forbidden"}]}
```

⚠ The acknowledgement is the capability probe. A server older than the watch
ignores the message, and without an answer "nothing has changed" and "nothing
will ever be announced" look the same. The sync engine waits 10 s for it and,
without one, stays on its interval poll (`live: polling`).

Changes arrive as their own frame type, so a browser that only knows `change`
and `presence` never mistakes one for the other:

```json
{"type":"tree_change","root":"main://projects","dirs":["2026/q3"],"action":"upload","name":"plan.md"}
{"type":"tree_change","root":"main://projects","dirs":["","2026/q3","archive"],"action":"upload","count":17}
{"type":"tree_change","root":"main://projects","overflow":true,"count":5000}
```

| Field | Meaning |
|---|---|
| `root` | the watched path, exactly as the client spelled it |
| `dirs` | the changed folders **relative to `root`** (`""` is the root itself) - relative, because a confined client spells its root differently from the storage's absolute path |
| `action`/`name`/`new_name` | only when every merged change was the same one |
| `count` | how many changes the frame stands for, when more than one |
| `overflow` | more than 256 distinct folders changed - they are not named; treat the whole root as changed |

Each watch coalesces like a room (leading frame at once, then one merged frame
per 200 ms → 1.5 s window), with one difference: **a watch never drops a
frame**. A room drops a frame when the client's queue is full, which costs a
viewer one stale listing; for a mirror it would cost a missed edit until it
next asks the change log (or until its `--full-every` walk), so a watch keeps
the merge and retries until it is delivered or the client disconnects.

⚠ The size-column refresh (`modify`, above) is **not** delivered to watches: the
real change already was, and a mirror obeying it would re-list every ancestor
folder after every save - its own uploads included.

## An encrypted folder's channel

The computers that have an [encrypted folder](E2E-ENCRYPTION.md) open can tell
each other what they do there - who is editing which file, what was saved or
renamed - in notes sealed with a key the server does not have. The server
decides who may be there and passes the notes on; it cannot read one.

```json
{"type":"e2e.join","path":"main://Accounts"}
{"type":"e2e.leave","path":"main://Accounts"}
{"type":"e2e.note","path":"main://Accounts","key":"…","sn":"…","ctr":12,"ct":"…"}
```

A join is always answered, with one of the first two; the third is another
member's note:

```json
{"type":"e2e.joined","path":"main://Accounts","conn":71,"now":1798365600000,"members":[{"conn":64,"user":4,"uid":"4","name":"Ayşe"}]}
{"type":"e2e.left","path":"main://Accounts","error":"forbidden"}
{"type":"e2e.note","path":"main://Accounts","from":{"conn":64,"user":4,"uid":"4","name":"Ayşe"},"key":"…","sn":"…","ctr":12,"ct":"…"}
```

- **The folder is the encrypted one itself**, the one that holds the key file.
  It is not a room: a browser that walks into a sub-folder stays a member, a
  member is in nobody's presence strip, and a connection may be in up to 64.
- **Joining is authorised like a subscribe** (the connection's own root, viewer
  or more, the tenant boundary), and the folder must be encrypted.
- **`e2e.left` is a refused join, or a membership that ended**: `forbidden`,
  `not_found`, `not_encrypted`, `unavailable` (it could not be decided; try
  later) or `too_many`. Each membership is asked again every 15 seconds, and at
  once when [access changes](#when-access-changes), against the account, its
  tenant, the token the connection came with and the folder as they are then.
  A member that may no longer be there is taken out; the socket stays open.
- **`from` is the server's stamp**, taken from the connection. Whatever a
  client writes about who it is is ignored. `now` is the server's clock in Unix
  milliseconds.
- **Limits**: `ct` is at most 4096 bytes decoded, and a connection sends at most
  10 notes a second over all its folders. A note that is not passed on is
  answered with an `error` frame: `not_member`, `malformed`, `too_large` or
  `rate_limited`.
- **Nothing is kept.** A note goes to the members connected to the same filex
  process at that moment, without blocking: one that is not reading misses it.
  A note is news, never the truth; whoever acts on one asks the server for the
  file.

What is sealed, how, and what a reader must refuse is in
[E2E-ENCRYPTION.md → Live notes](E2E-ENCRYPTION.md#live-notes). A server older
than the channel answers a join with nothing, and its clients go on with
`tree_change`.

## Presence

`presence` frames carry everyone **else** in the room - seeing yourself is
noise - de-duplicated per identity, so two tabs from one person collapse to one
entry while two end users behind a single shared proxy token stay distinct
(that is what `uid` is for; key your list on it, not on `id`).

A rename or a delete fixes the focus server-side: someone reading `eski.pdf`
when it is renamed is shown against `yeni.pdf` without their client having to
notice. ⚠ That fix-up is applied for **every** change, coalesced or not.

Avatars ride inside every presence frame, which is why the stored picture is
capped small - see [Backend](BACKEND.md).

## A file somebody is editing

A [file lock](API.md#file-locks) that is taken, let go of, removed or runs out
sends a `change` frame (`action: "modify"`) to the folder the file is in, so an
explorer draws or removes the mark on its next listing. The frame carries no
`name`: who may see the mark is decided by the listing, and not everybody in
the folder may. A renewal sends nothing, recursive watchers are not told
(nobody's files changed), and a lock that runs out is noticed within ten
seconds. Like every frame it reaches the clients of the filex process the lock
was taken through.

## When there is no socket

If the ticket or the upgrade is unavailable (an old backend, a proxy that
blocks upgrades, an environment without WebSocket), the client retries with a
capped backoff and then falls back to re-listing the folder every **12 s**,
surfacing a small "no live connection" badge. The page always keeps working.

⚠ A reverse proxy in front of filex must pass WebSocket upgrades through, and
must preserve the `Host` header - the cookie-authenticated (same-origin) upgrade
is origin-checked. See [Deployment](DEPLOYMENT.md).

## What does *not* announce itself

The periodic **storage sync** - the walk that reconciles the catalogue with
what is actually on the storage - repairs rows and the search index but emits
no change frames. A file that appears **only** because the sync found it (it was
written to the backing storage behind filex's back, not through filex) therefore
does not push an open explorer; that folder updates on navigation, or on the
next change made through filex. ⚠ Not on the 12 s poll - that timer only runs
while the socket is degraded (see above), so on a healthy connection there is
nothing polling to pick the file up. Writes that go through filex - the web
app, the API, WebDAV, SFTP, FTPS, S3, NFS - all announce.

**filex's own folders** never announce. A change inside `.filex-trash`,
`.versions`, `.thumbs`, the desktop's `.filex-open` or `.filex-drafts` - a
trash move, a version snapshot, a working copy or a draft being saved - and a
change that names one
(the desktop creating `.filex-open` at the root) are dropped as the first
thing `Hub.EmitChange` does, before any delivery: the one door the HTTP
handlers, the protocol servers and the folder-size refresher all publish
through, so rooms and recursive watches are filtered alike. The list is
`backend/internal/syspath`.

**OnlyOffice save-back** announces, as of v0.34.0: the callback routes through
the same post-write gate as every other write, so a document saved out of the
Office editor pushes a change frame at the folder that holds it and fires
`file.updated`. See [ONLYOFFICE.md](ONLYOFFICE.md#what-a-save-does).
