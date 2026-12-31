# Uploads

filex has two write paths, and the difference between them is who waits.

| Path | When | What happens |
|---|---|---|
| **Direct** - `POST /api/files/manager?action=upload` | small files, every existing integration | one multipart request; the client waits for the storage backend to finish writing |
| **Staged** - `/api/files/upload/*` | large files, slow or distant backends, anything that must survive a dropped connection | the bytes land in filex's own staging area first, are acknowledged, and are transferred to the backend afterwards by a background job |

The direct path is fine for a 20 KB text file and is not going anywhere. The
staged path exists because on a slow backend the progress bar shows the
*backend's* speed, and a 4 GB upload over a flaky link starts from zero.

There used to be a third path - `POST /api/files/upload/init`, `/finalize` and
`/abort` - which handed the browser presigned S3 URLs. No filex client spoke it
any more, and it was **removed in 0.54.0**. The staged path replaces it
everywhere and works on **every** driver, including `local`, `sftp`, `ftp`,
`webdav` and an OS-mounted NAS.

---

## Which client does what

| Client | Small files | Large files | Resumes across… |
|---|---|---|---|
| Web explorer / desktop explorer / embeds (`@brftech/filex-core`) | `?action=upload` | staged, chunked | a dropped connection, **and a page reload** (see *Resuming in a browser*) |
| CLI (`filex client upload`, `filex client upload -r`) | `?action=upload` | staged, chunked | a dropped connection **and a process restart** |
| `filex sync` / the desktop app's folder sync | same code as the CLI - `cliclient.uploadFile` | | |
| Public drop links (`/d/{token}`) | one request, synchronous write | staged, chunked, bound to the link (*A file request drop in parts*) | a dropped connection (the page; not a reload) |
| Uploaders (`POST /api/uploads`, [UPLOADERS.md](UPLOADERS.md); the deprecated `/api/sharex/upload` the same) | synchronous write | staged ingest | - |
| AI / REST (`/api/ai/upload`, MCP `file_write`) | synchronous write | staged ingest | - |
| Upload tickets (`/u/{ticket}`, MCP `file_upload_ticket`) | synchronous write | staged ingest | - (one request, single-use ticket) |

"Large" means **above the chunk size** - `FILEX_UPLOAD_CHUNK_SIZE`, 8 MiB by
default - on every one of them, so the word means the same thing everywhere.

A **folder dropped onto the explorer** (from Finder, Explorer or a file
manager) is made again where it lands: its folders first, empty ones
included, then each folder's files through the same upload as above. The
explorer reads the drop's entries, not its file list, because a browser puts
a dropped folder in that list as one file - Safari the folder zipped, Firefox
an empty file, Chromium a placeholder that cannot be read ([GitHub #94](https://github.com/BRF-Tech/filex/issues/94)).
Inside an encrypted folder the files are encrypted as they are when picked;
into a vault the whole folder is one change.

### Folders that open under a drag

Files dragged in from the computer and held over a folder - a row, a card, a
crumb of the path - open that folder after a moment, as a row dragged inside
filex does ([GitHub Discussion #104](https://github.com/BRF-Tech/filex/discussions/104)).
Let go and they are uploaded into the folder that opened. A drop from the
computer always goes into the folder on screen, never onto the row under the
pointer: that folder is the one whose encryption the upload follows, so the
way to put files into a folder is to let it open. Only the main view opens
folders for such a drag; the split pane is a second view, and a folder opened
there would not be where the files went. How long the wait is, or whether
folders open at all, is **User settings → Preferences → Open folders while
dragging** (*Quickly* 0.5 s, *After a moment* 0.8 s, *Slowly* 1.5 s, *Off*),
kept on the account.

### Upload tickets: the agent's way past its own context

An AI agent is the one client that cannot simply POST a local file: everything it
sends goes inside a tool call, and on MCP that means through the model's context,
where a 130 MB file (~173 MB base64) does not fit at all. A **ticket** splits the
operation - the agent's authorized call pins the destination, and the URL it gets
back accepts exactly one upload **with no credentials**, so an agent holding no
filex token can still run `curl -T`. On the wire the redeem is just another
whole-body upload, so everything below (staging, the disk guard, quota) applies
to it unchanged. See [MCP.md](MCP.md) for the endpoint contract.

The whole-body surfaces cannot chunk: each is one request carrying the
whole file. They still get the second half of the contract through one shared
helper (`StagedUpload.IngestStream`): the bytes land in staging, the node is
created and listed at once, and the driver write happens afterwards in the ops
worker. On an instance with no staging directory configured they fall back to
the synchronous write, unchanged. ⚠ A whole-body request is as large as the
file, so a proxy that caps a request body (Cloudflare's 100 MB) refuses a
larger one with `413` before filex sees it. The file request page is the one
whole-body surface a person uses from a browser, so since 0.73.1 it sends a
drop larger than one part in parts (below); the others are for scripts and
agents, which can send a ticket or a signed-in staged upload instead.

### A file request drop in parts

A drop larger than one part (`FILEX_UPLOAD_CHUNK_SIZE`) goes up from the file
request page in parts, through the same staging and the same part rules as a
signed-in upload, bound to the link ([GitHub #196](https://github.com/BRF-Tech/filex/issues/196)).
The link's state (`GET /api/public/d/{token}`) names the part size in
`limits.chunk_size`; a server that does not name one gets every drop whole, as
before. One drop is still one submission:

| Request | What it does |
|---|---|
| `POST /api/public/d/{token}/upload/begin` | JSON `{files:[{name,size}], uploader_name, note, pin}`. Every rule of the link is checked here, before a byte: the link's state, its PIN, the bot check's pass (spent here, once per drop), each file's size, type and name, how many files the link still takes (open drops count), the owner's quota with the drop's bytes, end-to-end encryption, a read-only storage, the address's rate limit and the staging disk. Answers `{batch, files:[{id, size, chunk_size}], expires_at}`. |
| `PUT /api/public/d/{token}/upload/{id}` | one part, `Content-Range: bytes a-b/total`, exactly as a signed-in part; answers `{id, offset, received, total_size, expires_at}`. |
| `GET /api/public/d/{token}/upload/{id}` | where a file stands, to resume after a dropped part. |
| `POST /api/public/d/{token}/upload/{batch}/finish` | the rules again with the real bytes, then ONE submission folder, the note, the owner's notification and the activity rows, as a whole drop makes them. A file that is not all there answers `409 {error: "incomplete", id}` and the drop stays open to finish. |
| `DELETE /api/public/d/{token}/upload/{batch}` | gives the drop up: its parts are removed at once. |

The answers say no path, storage or owner, and refusals carry the codes a
whole drop's carry. An upload id is a random UUID that answers only on the
link that began it: on another link, or on the signed-in `/api/files/upload/*`,
it is `404`. An open drop holds no catalogue row until it finishes, and is
bounded: four per address, 32 per link, 512 in all; one idle for an hour (or
`FILEX_UPLOAD_STAGING_TTL`, if shorter) is removed with its parts. A restart
forgets open drops; their parts are swept as any abandoned staging is.

### Resuming in a browser

The server holds the bytes, so a dropped connection costs one chunk. What a
browser cannot survive on its own is *itself* - a reloaded tab, a crashed
renderer - because nothing in memory outlives it and the platform will not hand
a `File` back without a fresh user gesture.

So `packages/core` writes a bookmark to `localStorage` (`filex:uploads:v1`)
holding the upload id, the destination and the file's identity (name, size,
`lastModified`). Picking the same file again continues the same staged session:
`GET /api/files/upload/{id}` gives the offset, and the UI says *"Resuming X from
62 %"* rather than silently starting over. A file whose size or mtime changed
does **not** inherit the session - splicing a new tail onto an old head is the
one way a resumable upload corrupts data. A bookmark lives exactly as long as
the server keeps the staging it names: every answer - `begin`, each chunk's
`PUT`, `GET /api/files/upload/{id}` - carries `expires_at`, the moment the
sweeper takes it if nothing more arrives (the last write +
`FILEX_UPLOAD_STAGING_TTL`), and the bookmark is dropped then. So a note never
outlives the bytes it describes, and is never dropped while they are still
there - whatever TTL the operator set (the browser used to assume 24 h).

The offset in the bookmark is a *hint*, used for display and for deciding a
session is worth asking about. The byte to continue from is always the server's.

### Resuming in the CLI (and therefore in `filex sync`)

Same shape, on disk: `~/.filex/uploads/<key>.json` (override with
`FILEX_UPLOAD_STATE`), written **before the first chunk** and updated after each
one. The key is a digest of (server URL, remote path, local path); the record
carries the local file's size and mtime and is discarded if either changed.

The CLI also declares a `sha256:` at `begin`, so the **server** verifies the
whole assembled object at commit. That is the check a resume actually needs:
parts written by two different processes, possibly days apart, are only provably
one file if something compares the whole of it against a value fixed before the
first chunk went out.

`filex sync run --watch` and the desktop app's sync panel run this same binary,
so pausing a laptop mid-transfer costs the current chunk and nothing else.

---

## Conditional uploads (`expect`)

An upload that REPLACES a file can say what it expects to replace, and the
server refuses it (`412`, `{"code":"PRECONDITION_FAILED"}`, nothing written)
when the file is no longer that:

| `expect` | The write goes ahead only if |
|---|---|
| *(absent)* | always - every client that does not send it behaves exactly as before |
| `none` | nothing exists at the target yet |
| `<size>:<last_modified>` | the target is a file whose listing shows exactly this size and `last_modified` (Unix ms) |

It is a form field on the multipart upload (`action=upload`, one file per
request) and a query parameter on a staged commit. A malformed value fails
closed: a client that asked for a check does not get an unchecked write because
it spelled the check wrong. The comparison is against the same catalogue row the
listing is built from, so a signature a client read from a listing always
matches while the file is untouched.

`filex sync` sends it on every upload - the server version its plan was made
from - so a save in the browser that lands between the engine's listing and its
upload is refused instead of silently replaced, and the next pass keeps both
versions ([Folder sync](SYNC.md#when-both-sides-change-the-same-file-at-once)).
An older server ignores the field and writes unconditionally.

### Encrypted folders (`e2e_key`)

An upload into an [end-to-end encrypted folder](E2E-ENCRYPTION.md#uploads-say-which-key)
can say which folder key its file was encrypted with, in the same two places:
`e2e_key` is the `key_id.id` of the key file. When the folder has another key by
then, the answer is `409`, `{"code":"E2E_KEY_CHANGED"}`, and nothing is written.
If the key file cannot be read it is `503`, `{"code":"E2E_UNKNOWN"}`.
Without the field, and for a key file without `key_id`, nothing is compared. For a
staged upload it is checked at the commit. `filex mount` sends it.

---

## The protocol

```
POST   /api/files/upload/begin        {path, name, size, mime?, hash?, chunk_size?}
                                      → 200 {id, chunk_size, offset, total_size, expires_at}
PUT    /api/files/upload/{id}         Content-Range: bytes A-B/total   + the chunk body
                                      → 200 {offset, received, total_size, state, expires_at}
GET    /api/files/upload/{id}         → 200 {offset, received, state, parts, complete, expires_at, error?, error_code?, error_params?}
POST   /api/files/upload/{id}/commit  → 202 {op_id, node_id, transfer_state:"staged"}
DELETE /api/files/upload/{id}         → 200 {ok:true}   (abort + delete staging)
```

All of it is under the authenticated `/api/files` group, so the session/API-token
rules, the tenant scope and root confinement apply exactly as everywhere else.
An upload id is not a capability: every call after `begin` asks again whether
it is the caller's upload, whether the caller's tenant still has the storage
(an upload whose storage was moved to another tenant answers
`404 upload not found`, as one that does not exist), the destination's level
and locks, and the token's root.

Responses carry both `chunk_size` and `chunkSize` (and `op_id`/`opId`,
`node_id`/`nodeId`). The repo's JSON is snake_case; the camelCase duplicates are
there so a client written against the protocol sketch in the handover works
without a translation layer.

### begin

| Field | Meaning |
|---|---|
| `path` | destination **directory**, `adapter://sub/dir` - sanitised by the same guard every other mutation uses |
| `name` | file name (basename only; `..`, `/`, `\` are refused) |
| `size` | exact byte length. It is verified before anything reaches the driver |
| `mime` | optional. Advisory only - the mime actually stored is sniffed from the bytes, as on the direct path |
| `hash` | optional `sha256:<hex>` or `md5:<hex>` of the whole file, verified at commit ([Checksums](#checksums)) |
| `chunk_size` | optional. The server's answer is binding - use the `chunk_size` it returns |

Refusals worth knowing:

* `403` - no write permission on the destination, or the storage is read-only.
* `409` - a folder already exists with that name.
* `413 QUOTA_EXCEEDED` - quota is **reserved at begin**, see below.
* `507 NO_DISK_SPACE` - the staging filesystem has less than `size × 1.2` free.
* `501` - the driver cannot write at all, or staging is not configured.

### PUT - one chunk

`Content-Range: bytes A-B/total` (B inclusive, RFC 9110). `A` must land on the
grid `begin` handed out - `A % chunk_size == 0` - and the body must be exactly
as long as the range claims. That makes the part number derivable
(`A / chunk_size + 1`), which is what lets chunks arrive **out of order** and a
retried chunk simply overwrite itself.

A body shorter than the announced range - the shape a dropped connection takes -
is refused with `400 SHORT_CHUNK` and **the offset does not move**. Accepting a
partial chunk is how a resumable upload silently corrupts a file.

`?hash=sha256:<hex>` declares the chunk's own bytes. A chunk that arrived
damaged is refused with `400 CHECKSUM_MISMATCH` and the offset does not move:
send the same chunk again. The web app, the desktop app and the CLI declare
every chunk.

A chunk's body is read with no lock held on the upload. A client that gives up
on a slow chunk and sends it again, or commits, is answered at once; the
abandoned request's bytes are dropped when they finally arrive (`409`: the
upload is no longer taking chunks).

### GET - the resume oracle

`offset` is the resume point and it is authoritative. A client that lost its
state (tab closed, process restarted, app reinstalled) asks here and continues
from that byte. See *the offset contract* below for what it is not.

### commit

The file's SHA-256 is recorded ([Checksums](#checksums)), and the commit does
not read the file again to compute it. Chunks that arrive in
order (the web app sends them one after another) are hashed as they land, so
the checksum is on the file the moment the commit is accepted.
When chunks arrive out of order or in parallel, the checksum is computed from
the bytes the transfer sends to the storage after the commit, and
appears when the file is stored: a short delay, never a wrong value. A
declared `sha256:` hash is checked at the commit against the running checksum;
an `md5:` hash, or a declared hash for chunks that came out of order, makes the
commit read the staged bytes once to check it, as before. Bytes that are not
the declared ones answer `422 CHECKSUM_MISMATCH`, and nothing is replaced.

Verifies the size (and the hash, when one was declared), then:

1. creates or updates the node **immediately** with `transfer_state = "staged"`,
   so the file is listed the moment the commit is accepted;
2. submits an `upload-commit` op and answers `202` with `op_id` and `node_id`.

Poll `GET /api/files/ops/{op_id}` - the same tray endpoint copy/move/delete use -
for the transfer. `ok` means the bytes are on the driver and the node is
`stored`; `failed` means the staging directory has been kept and `commit` can be
called again to retry, without re-uploading a byte.

While the transfer runs, the row carries `bytes_total` (the file's size) and
`bytes_done` (what has been written into the storage so far), as a transfer
between two storages does (GitHub #144). A storage that reads each part twice
(S3 signs it, then sends it) is not counted twice. The counters are live: they
are gone once the op ends, and an older server never sends them. The browser
client reads them into its `transferring` phase (`UploadJob.transferBytes` /
`transferTotal`), and the operations center says "Saving · 40% · 120 MB/s ·
~2 min left" instead of a bare "Saving".

The same op is also in the ops listing (`GET /api/files/ops`), with
`target_path` naming where the file is being written. The explorer shows it
once: an op its own upload row follows is that row's, and the listing does
not draw it again; an op no row on the page follows (another tab's upload, the
desktop app's) is drawn as an upload being saved, under its `target_path`.
The admin panel's tray follows the same rule and says "Saving to the storage",
not "Copying" (`packages/core/src/lib/uploadOps.ts`, task #384).

⚠ **`ok` is only answered once the node says `stored`.** After the driver write
two catalogue writes remain - the backend's metadata and the `stored` flip -
and they used to be fire-and-forget, with the staging and the session deleted
right after whatever had happened. One failed write (a database busy under a
large scan) left a file that was listed, entirely on the storage, and
unreadable for good: `staged`, nothing staged, `503 STAGING_GONE` on every
read, while the op had said `ok`. Both writes are now retried through a
transient failure, on a context a shutdown cannot cancel, and the staging and
the session are released only after the flip. If it still cannot be written the
transfer is reported `failed`, the staging is kept, the file stays readable from
it, and `commit` retries as above.

A file whose upload did not reach the storage and whose staged copy is gone as well (the staging was
swept, or removed by hand) is still listed, and there is nothing left to serve. Every read answers
`503` with `error: staging_gone` (`code: STAGING_GONE`) and a sentence that says to upload it
again; a share link's visitor is told to let whoever sent the link know.

⚠ **The `202` is not success.** It says filex holds every byte, not that the
storage does - the transfer happens afterwards, and it can fail. So the browser
client (`useUploadChunked`) waits for that op by default, showing a
`transferring` phase, and reports a failed transfer as a failed upload. A caller
that genuinely wants the old behaviour passes `waitForTransfer: false`. On the
server a failed transfer moves the node to `transfer_state = "failed"` and emits
a `file.upload_failed` notification, carrying the reason, to whoever uploaded.
Before v0.32.1 none of that happened: the only trace was one `WARN` line in the
server log while the user was looking at a finished upload (GitHub #16).

**The reason is said, never the storage's own words** (since 0.67, task #429).
A storage's error names its place - a bucket and a key, a share's path, the
server's disk - and before 0.67 it reached the person word for word: the
session's `error`, the op's error and the notification. The failure is now kept
as a code: `storage_too_large`, `name_too_long` (a local disk's 255 bytes in one
name, an S3 store's `KeyTooLongError`), `storage_unavailable` or `read_only` when the
person can act on it, otherwise `upload_store_failed`, whose sentence ("The
file was received, but it could not be saved to the storage…") carries a
`request_id`. The server logs the storage's error under the same id
(`staged upload: transfer failed`, `request_id=…`), so the id a person reports
finds the line. Each place says it in its reader's language: the resume oracle
answers `error` (the sentence), `error_code` and `error_params`, the op its
`error_text`, and the notification its body. A webhook's payload keeps the
English sentence as `meta.reason`, beside `meta.reason_code` and
`meta.reason_params`.

A commit may carry the same overwrite precondition as the multipart upload -
`POST /api/files/upload/{id}/commit?expect=…`, see
[conditional uploads](#conditional-uploads-expect). It is checked at the commit
because that is the moment the file is replaced, which for a large upload can
be minutes after the client last looked; a refused commit leaves the staged
bytes in place, so retrying costs a request, not the file.

`e2e_convert=1` on the commit marks it as an end-to-end
[conversion write](E2E-ENCRYPTION.md#encrypting-a-folder-you-already-have):
ciphertext replacing the plaintext it was made from, inside a folder whose key
file says a conversion is under way, by the folder's owner or an administrator
(who may delete its versions anyway). Only then is no version kept of what it
replaces; anything else is an ordinary overwrite. The browser's in-place
encryption of a file over 200 MB sends both (`?e2e_convert=1&expect=…`), and
so does [`filex encrypt`](CLI.md#filex-encrypt---make-a-folder-an-encrypted-folder)
for every file it sends staged (on the multipart path the same two travel as
form fields).

### DELETE - abort

Deletes the staging directory and the session row. Refused with `409` while a
transfer is running; wait for the op or let it fail.

### An administrator cancels an upload

**Admin → Storage space → Open uploads** (since 0.76) lists the uploads of
every account the administrator manages - a tenant's administrator their own
tenant's, the platform operator all of them - with the bytes each reserves, the
bytes that have arrived in one piece, its last activity and when an idle one is
due to be removed ([GC](#quota-the-disk-guard-and-gc)).

**Cancel upload** takes one that is still arriving, after a confirmation. What
has arrived is deleted, the reservation is free at once, and the upload
**cannot be resumed**: its next request is answered `404` `upload not found`,
as after its own abort, and the client has to begin again. It is recorded in
the audit log as `upload.cancel` with the owner, the path and the sizes.

An upload that is being checked or stored is refused with `409`
`upload_being_stored`, and one that is already listed as a file (its transfer
failed, or is about to start) with `409` `upload_already_file`. The commit and
the cancel are settled by the upload's row in the database, so exactly one of
them wins, also when two filex instances on one database take one request
each: either the file appears whole, or the commit answers `404` and nothing is
written.

What a visitor sends through a [file request](SHARING.md) link reserves
nothing while it arrives, belongs to no account, and is not in this list.

---

## Checksums

filex records the SHA-256 of every file it writes, on every surface: the web
app, the API and MCP, the sync and the CLI, WebDAV, SFTP, FTPS, NFS, S3, an
app, the office editor, a copy, an import. It is computed from the bytes while
they go to the storage, so no file is read a second time for it.

**Where to read it.** The details panel shows it with a copy button. `sha256` is
on every row of the explorer's listing, on an upload's answer and in
`file_info` (`GET /api/ai/info`). A file without one says why in
`sha256_state`:

| `sha256_state` | Meaning |
|---|---|
| `none` | None was ever recorded: a file from before this version, or one that was put on the storage without filex |
| `outdated` | There was one, and the file changed outside filex since. The old value is not shown |

Updating filex reads nothing. An older file gets its checksum when it is
written again, or when the [damaged file check](PROTECTION.md#damaged-file-check)
reads it, if you turn that on.

A checksum belongs to one state of the file: its ETag where the storage has
one, else its size and time. filex keeps the checksum through a rename, a move,
a copy and a change of the file's date that it makes itself. Two cases lose it
until the file is read or written again: files inside a folder that was
**copied within one storage** say `none`, and on an object store files that
were uploaded in parts and whose **folder** was renamed can say `outdated`,
because the store gives the copy another ETag.

**Declaring one.** An upload that says what its bytes are is refused when others
arrive, before anything is replaced:

| Door | How to declare |
|---|---|
| `POST /api/files/upload/begin` | `hash` in the body: the whole file, checked at the commit |
| `PUT /api/files/upload/{id}` (a chunk), also of a file request | `?hash=` or `Content-Digest`: this chunk |
| `POST /api/files/upload/resumable` | `?hash=`: the whole file |
| `POST /api/files/manager?action=upload`, a file request's form | `hash[]`, one per `file[]` in the same order, empty for none. A batch with one damaged file is refused whole |
| `POST /api/ai/upload` | `hash` in the JSON body or the form |
| `PUT /u/{ticket}`, `POST /api/uploads` | `?hash=`, `Content-Digest`, or a form field `hash` |
| The [S3 API](PROTOCOLS.md) | `Content-MD5` and `x-amz-checksum-*`, as S3 clients send them |

The value is `sha256:<hex>`, `md5:<hex>` or a bare SHA-256 in hex;
`Content-Digest` is RFC 9530's `sha-256=:<base64>:`. The answer to a mismatch is
`422` with `error: checksum_mismatch`, `code: CHECKSUM_MISMATCH`, `declared` and
`received` (`400` for a chunk, which is sent again), and `400` with
`checksum_invalid` for a value that is not a checksum.

A browser hashes only on `https://` (or localhost); on a plain `http://` address
the web app uploads without declaring, and filex still records the checksum of
what arrived.

**Encrypted folders.** The checksum is of the encrypted bytes, which are what
the storage holds. The checksum of the readable content is never sent to the
server.

## Resumable uploads an operating system speaks

The protocol above needs a program that runs for as long as the upload does. A
phone does not give an app that: its system uploader takes one request for the
whole file, sends it while the app is not running, and goes on by itself after
a dropped connection when the server speaks **Resumable Uploads for HTTP**
([draft-ietf-httpbis-resumable-upload](https://datatracker.ietf.org/doc/draft-ietf-httpbis-resumable-upload/)).
Apple's `URLSession` and PhotoKit's background upload do. filex speaks it in
front of the same staging, so everything on this page about quota, the disk
guard, the sweeper and the transfer holds for it too.

```
OPTIONS /api/files/upload/resumable       → 200, Upload-Limit: max-size=...
POST    /api/files/upload/resumable?path=<storage://folder>&name=<name>&hash=sha256:<hex>&expect=none
        Upload-Complete: ?1  (the body is the file)
                                          → 104, Location    (from here the client may resume)
                                          → 201 {id, op_id, node_id, path, transfer_state:"staged"}
HEAD    <Location>                        → 204, Upload-Offset, Upload-Complete, Upload-Length
PATCH   <Location>   Upload-Offset: N     → 201 as above, once the file is whole
DELETE  <Location>                        → 204
```

`hash` and `expect` are optional and mean what they mean above. `expect=none`
is asked twice: before the first byte, and when the file is whole.

- **The last byte commits.** There is no commit call. `201` with
  `Upload-Complete: ?1` says the file is listed and readable; it reaches the
  storage by the same background transfer (`op_id`).
- **A dropped connection loses nothing that arrived.** `Upload-Offset` is the
  next byte, wherever in the file that is. A request with another offset is
  `409` with the right one. A new request ends an older one that still hangs
  on a dead connection, and a request that brings no byte for two minutes is
  let go.
- **What cannot be mended keeps nothing.** `422` (the bytes are not the
  declared hash) and `412` (`expect=none` and the name is taken) end the
  upload. A client whose `201` was lost finds its own file there: `HEAD`
  answers `404`, and sending it again `412`.
- **The size must be known** when the upload begins, from `Content-Length` or
  `Upload-Length`; `411` without it.
- **Versions.** The draft changed on its way. `Upload-Draft-Interop-Version`
  3 to 11 is answered in the caller's own version (3 says `Upload-Incomplete`
  where later ones say `Upload-Complete`), and so is a client that names none
  but sends `Upload-Complete`. `resumable_upload` in
  `GET /api/files/capabilities` is `"6"`, which Apple's systems speak since
  iOS 18.1 and macOS 15.1; the key is absent on a server without this. Any
  other request is an ordinary upload: stored, not resumable.
- **It is the person's or their key's** with the `write` permission, a key
  confined to a folder within that folder, every request checked again, as
  with the protocol above. One request may send for hours, so it is checked
  again while it does (about once a minute) and before the file is stored: a
  key deleted, run out, held to less, or an account or tenant switched off
  meanwhile stores nothing (`401` or `403`).
- **A full disk** is `507 NO_DISK_SPACE`, here and for a chunk of the protocol
  above; a connection that broke is `503`, and worth going on after.

⚠ The client learns that it may resume from the `104` interim answer. A
reverse proxy that drops interim answers (nginx does) leaves a plain upload
that starts over when the connection drops, and one that limits a request's
body (Cloudflare's free plan: 100 MB) refuses a larger file whole: this
protocol sends the file in ONE request. Caddy passes both.

---

## Staging layout

```
<data_dir>/uploads/<id>/manifest.json
<data_dir>/uploads/<id>/000001.part
<data_dir>/uploads/<id>/000002.part
```

```jsonc
{
  "version": 1,
  "id": "…",
  "total_size": 4294967296,
  "chunk_size": 8388608,
  "hash": "sha256:…",          // optional, as declared at begin
  "parts": [                    // sorted by n
    { "n": 1, "size": 8388608, "md5": "", "sha256": "…" }, // its client declared a SHA-256
    { "n": 2, "size": 8388608, "md5": "…" }                 // and here it did not
  ],
  "created_at": "…",
  "updated_at": "…"             // the mtime the sweeper ages by
}
```

**Numbered parts, not one append-only file.** A single `<id>.part` plus a byte
offset would serve a sequential resumable client and nothing else. The
[S3-compatible endpoint](PROTOCOLS.md)'s `UploadPart` is built directly on this
layer - its upload id *is* the staging id - and it receives parts out of order,
numbered, each needing its own ETag. The numbered store
serves both: the sequential protocol is the special case where parts arrive in
order, and the per-part md5 makes the S3 composite ETag
(`md5(concat(part md5s))-N`) computable from the manifest alone, without
re-reading the data.

Both the parts and the manifest are written to a temporary file, fsynced, and
renamed into place, so a reader never sees a half-written file and an interrupted
chunk leaves no debris.

### The offset contract

`offset` is the total size of the **contiguous run of parts from part 1**. It is
not "how many bytes are staged": a part written past a hole is kept and reported
in `received`, but it does not move `offset` until the hole is filled. That is
what a sequential client needs - resuming from anything else would upload a file
with a gap in it.

### Staging boundaries vs backend boundaries

**Staging part sizes belong to the client; backend part sizes belong to the
driver.** On commit, a driver that implements `storage.PartUploader` - S3, and
any [storage plugin](PLUGINS.md) that declares `multipart` - gets a real
multipart upload with the parts **re-chunked** to at least 5 MiB - S3 rejects
any smaller non-final part, and it does so at `CompleteMultipartUpload`, i.e.
after every byte has already been sent. A client that sent 1 MiB chunks must not
be able to break the backend. Every other driver gets one `Writer.Write` over
the assembled staging file.

> ⚠ filex pushes those parts itself here (`PUT …/multipart/part` on a plugin):
> the staged file is on filex's disk, so there is nothing to hand a browser. A
> plugin that returns no `part_urls` from `multipart/init` is doing the normal
> thing.

⚠⚠ **A part body must be REWINDABLE**, and a driver may not assume otherwise.
SigV4 signs the SHA256 of the payload, so the S3 SDK reads a part once to hash
it and then rewinds to send it. Cutting parts with `io.LimitReader` drops the
`Seek` the staging reader has, and the request then dies inside the client
before a byte is sent, with `failed to compute payload hash: failed to seek body
to start, request stream is not seekable` - an error that names the SDK rather
than the call, and reads like a broken object store (GitHub #16).

It is the **scheme** that decides whether this bites, not the provider: over
`https://` the SDK sends `x-amz-content-sha256: UNSIGNED-PAYLOAD` and never
hashes the body, so a plain reader has always worked; over `http://` the payload
hash binds the body to the signature and the body must be read twice. Every S3
endpoint filex had been pointed at was HTTPS, which is why this survived to a
release. Parts are therefore cut with a rewindable window over the staging
reader, and the S3 driver makes any body rewindable - in memory when it is
small, through a temp file when it is not - before handing it to the SDK.

---

## Quota, the disk guard, and GC

**Quota is reserved at `begin`**, not settled at commit. The reservation is
derived from the open rows themselves - the sum of `total_size` over the user's
`staging` and `committing` uploads - so it is released the moment a row leaves
that set (commit, abort or sweep) and it can never drift from the rows it
describes. Without it a staged upload would be invisible to the ceiling until it
committed, and a user could stage far past their limit.

**The disk guard** refuses at `begin` when the staging filesystem has less than
`size × 1.2` free. The whole object passes through staging, so accepting an
upload that cannot fit only moves the failure to the worst possible moment - and
takes the rest of the instance's disk with it. A probe that cannot measure (an
unsupported platform, a permission problem) does **not** refuse: a guard that
blocks every upload because it cannot read a number is worse than no guard.

**GC.** A staging directory idle for longer than `FILEX_UPLOAD_STAGING_TTL`
(default 24 h) is swept, together with its row, and every removal is logged with
its id, path and staged size. `committing` rows are never swept - their bytes are
being read right now. `failed` rows are, once they too have been idle for a full
TTL, so a permanently failing upload does not keep its bytes forever. The sweeper
runs at the start and then every `sweep_interval` (an hour by default), so an
idle upload goes at the first pass after its TTL, not on the minute. Directories
with no row at all (a crash between `mkdir` and the `INSERT`) age out by their
own mtime.

**Purging a file releases its staging immediately.** A node whose transfer failed
keeps its only copy of the bytes in staging - deliberately, so a retry costs
nothing - but once the file is deleted **permanently** (trash emptied, retention
expiry, "delete permanently") those bytes have no referent at all, and waiting
out a 24-hour idle TTL for a file the user has already destroyed is just disk
nobody gets back. The row is looked up **by node id**, so only the staging that
belonged to that exact node is touched, and a row in state `committing` is still
left alone: its bytes are being read by a transfer right now.

⚠ Trashing does **not** release it. A trashed node is restorable, and for a
failed transfer the staging area holds the only copy of its contents.

---

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `FILEX_UPLOAD_STAGING_DIR` | `<data_dir>/uploads` | where in-flight parts live |
| `FILEX_UPLOAD_CHUNK_SIZE` | `8388608` (8 MiB) | default part size when the client does not ask |
| `FILEX_UPLOAD_STAGING_TTL` | `24h` | idle time before the sweeper removes a staging directory. Since 0.57 a [seed](CONFIGURATION.md#variables-that-seed-a-stored-setting) of `upload.staging_ttl_hours` (**Admin → General**): the first start writes it, the stored value wins after that |

Client-side (the CLI and anything embedding it):

| Variable | Default | Meaning |
|---|---|---|
| `FILEX_UPLOAD_STATE` | `~/.filex/uploads` | where the CLI keeps its resume bookmarks |

In `config.yaml`:

```yaml
upload:
  staging_dir: /var/lib/filex/uploads
  chunk_size: 8388608
  staging_ttl: 24h
  sweep_interval: 1h
```

⚠ Put the staging directory on a filesystem with room for the largest upload you
expect - the whole object passes through it.

---

## Example

```bash
# 1. begin
curl -sX POST https://filex.example/api/files/upload/begin \
  -H 'Content-Type: application/json' -b cookies.txt \
  -d '{"path":"main://reports","name":"2026.tar","size":104857600,"chunk_size":8388608}'
# → {"id":"…","chunk_size":8388608,"offset":0,…}

# 2. one chunk (repeat; any order, resumable)
curl -sX PUT https://filex.example/api/files/upload/$ID -b cookies.txt \
  -H "Content-Range: bytes 0-8388607/104857600" \
  --data-binary @chunk-0

# 3. where should I resume?
curl -s https://filex.example/api/files/upload/$ID -b cookies.txt
# → {"offset":8388608,"state":"staging","complete":false,…}

# 4. commit, then watch the transfer
curl -sX POST https://filex.example/api/files/upload/$ID/commit -b cookies.txt
# → {"op_id":42,"node_id":915,"transfer_state":"staged"}
curl -s https://filex.example/api/files/ops/42 -b cookies.txt
# → {"id":42,"kind":"upload-commit","status":"running","bytes_total":734003200,"bytes_done":293601280,…}
```

---

## What still runs on a staged commit

Everything the direct path runs, in the same order and through the same helpers:
the kind-conflict guard, mime sniffing (including the ZIP-based office-format
refinement), the node upsert, the search index, the thumbnail job, the
`writehook` gate - which is what fans out to the antivirus scan, the write
webhook and notifications - and the realtime folder-change event.
The event's `meta.origin` is `manager`, same as a direct upload, with
`meta.staged = true` added so a consumer can tell which path it came from.

The event is `file.uploaded` when the upload created the file and
`file.updated` when it replaced one that was already there. ⚠ On this path the
question is put to the **storage driver**, one statement before the overwrite,
rather than to the node row: the row is published at commit time, before the
bytes move, so by the time the event fires the catalogue has a row either way
and has forgotten which. An inconclusive `Stat` reports `file.uploaded`.

## `transfer_state`

`nodes.transfer_state` is `stored` for everything written before this feature and
for everything whose bytes are on the driver; it is `staged` between a commit
being accepted and its transfer finishing; and it is `failed` when the transfer
did not succeed. `staged_uploads.node_id` is the reverse index from a node back
to the staging directory holding its bytes.

⚠ The `failed` state is not cosmetic. A node left at `staged` for ever is
indistinguishable from one still in flight, which is how a dead upload passed
for a healthy one. It is also what the storage sync reads: a node that is not
`stored` has never been confirmed on the backend, so the sync will not treat its
absence from a listing as a deletion and will not move it to trash. The bytes
stay in staging and `commit` can be called again.

**A listing says it.** A file that is not `stored` carries `transfer_state`
(`"staged"` or `"failed"`) in its folder listing and in search; a stored one has
no such key in a folder listing, and may say `"stored"` in a search hit. The explorer marks a `failed` one **Not saved** in every view
and in the details panel: while its staging is kept (`FILEX_UPLOAD_STAGING_TTL`) it opens
like any other, so nothing else would show that the storage, and a backup taken
of the storage, does not have it. Whoever has the folder open sees the mark at
once. A file saved over it any other way (a small upload, the editor, WebDAV, a
restored version) is `stored` again: the bytes on the storage are the file.

**When the session is gone, the storage decides.** A node can still end up
`staged` or `failed` with no session behind it - the process died between the
driver write and the flip, or an older version released the staging without
flipping. Two passes settle it, on the same evidence:

- the **storage sync**, for every row it walks;
- a **boot pass**, once per start, after the first staging sweep - for storages
  nobody scans (`ondemand`).

A row is marked `stored` only when **no staging session references it** (while
one does, the session owns the bytes - in flight, or failed and retryable) **and
the object at its key has the committed size and is not older than the commit**
(`backend_mtime` for an overwrite, the row's creation for a new file, with two
seconds of clock skew allowed). A settled file is re-indexed, gets its thumbnail
and is queued for the antivirus scan that never ran. Anything short of that
evidence is left exactly as it was and logged. Until it settles, the sync also
leaves an unstored row's committed size and time alone: the object at the key
may be the version the upload is replacing, and writing its metadata over the
row would show the wrong file and erase the very evidence above.

## Reading a file while it is still transferring

A `staged` node is readable. Every read surface resolves its byte source through
one helper (`internal/filebody`), which answers "staging" while
`transfer_state` is `"staged"` or `"failed"`, and "the driver" otherwise:

| Surface | Route |
|---|---|
| App download / preview, including `Range` | `GET /api/files/manager?action=download` · `?action=preview` |
| Raw node read | `GET /api/files/read?id=…` |
| Public share link | `GET /s/{token}` |
| Folder-share browse | `GET /s/{token}/f/*` |
| WebDAV `GET` / `PROPFIND`, including `Range` | `GET /dav/{storage}/…` |
| Thumbnails | the `thumb` pipeline |
| OnlyOffice fetch, archive zip/unzip, AI/MCP read + zip/unzip, versioning snapshots, antivirus, content indexing | - |

Three rules decide what a reader sees:

* **Metadata is the committed metadata.** `Stat` answers with the size that was
  committed and an ETag computed from the staged parts
  (`md5(concat(part md5s))-N`), not with the backend's absence. On an overwrite
  the previous ETag is deliberately replaced at commit time - keeping it would
  let a client holding the old file revalidate, get a `304` and keep the version
  it was just told had been replaced.
* **A failed transfer keeps serving.** The staging directory is kept on failure
  so the transfer can be retried without re-sending a byte. The node moves to
  `failed`, and a `failed` node reads from staging exactly like a `staged` one -
  those bytes are the only copy, and the driver has nothing.
* **Staged with no staging is an error, never a body.** A `failed` session that
  the sweeper removes after a full idle TTL leaves a `failed` node with no bytes
  behind it. Reads then answer `503` with `code: STAGING_GONE` and a
  message naming the file. There is no fallback to the driver: on an overwrite
  it holds the previous version at that exact path, and serving that would be a
  silent wrong answer rather than a visible failure. When the bytes DID land,
  the answer is to settle the node (see *When the session is gone* above), not
  to guess on the read path.

Ranged reads work out of staging too - the assembled staging reader seeks across
part boundaries, so a video is scrubbable and a download resumable before its
bytes have reached the backend. Public share links keep their existing
whole-body behaviour (one request is one download against the link's cap).

Two things are deliberately NOT staging-aware, because their problem is the
listing rather than the read:

* the **cached folder-share ZIP** (`?zip=…`, `internal/sharezip`) - its file list
  and its cache key both come from `drv.List`, so a staged file is invisible to
  it and an overwritten one signs with pre-overwrite metadata. Making only its
  reads staging-aware would produce a *cached* archive keyed by stale metadata,
  which is worse: it would then be served to everyone until the signature moved.
  The uncached streaming fallback does resolve each member through the helper,
  so an in-flight overwrite is archived with the committed bytes.
* the **public folder-share browse listing**, for the same reason: a staged file
  that has never existed on the backend is not in `drv.List`, so it is not shown
  on the page - though it downloads correctly once addressed at
  `/s/{token}/f/<name>`. The app's own listing is DB-backed and shows it.
