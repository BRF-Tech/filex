# Move from Nextcloud

Bring the files of your own Nextcloud account into filex: sign in to your
Nextcloud, choose a folder there and a folder here, and filex copies the files
while you do something else. You do not need an administrator, and nothing is
changed or deleted in your Nextcloud.

Coming from Google Drive, Dropbox, OneDrive or another place? See
[Move to filex](MIGRATE.md).

- [What moves and what does not](#what-moves-and-what-does-not)
- [Import your files](#import-your-files)
- [When a file is already there](#when-a-file-is-already-there)
- [Files that could not be copied](#files-that-could-not-be-copied)
- [Run it again](#run-it-again)
- [Your sign-in](#your-sign-in)
- [Moving a whole organization](#moving-a-whole-organization)
- [For administrators](#for-administrators)
- [API](#api)
- [Troubleshooting](#troubleshooting)

---

## What moves and what does not

| In Nextcloud | In filex |
|---|---|
| Files and folders, empty folders included | Copied, with their names |
| When a file was last changed | Kept, where the storage in filex can keep it |
| Folders and files other people shared with you | Copied as ordinary files, because they are part of your account's files. They count towards your quota here |
| External storages mounted in your account | Copied the same way |
| Shares and public links you made | **Not moved.** Share the files again in filex |
| Tags, favorites, comments | **Not moved** |
| Older versions of a file, and the trash | **Not moved.** Only the current content is copied |
| Calendar, contacts, tasks, mail, notes kept in an app, Talk, Deck | **Not moved.** filex keeps files. Export them from Nextcloud to a program that handles them |
| End-to-end encrypted folders | Copied **as Nextcloud stores them: encrypted, with scrambled names, and unreadable in filex.** Decrypt them in the Nextcloud client first, or move their content through your computer |

Nextcloud's own server-side encryption is different: your Nextcloud decrypts
the files when it hands them over, and they arrive readable.

---

## Import your files

1. Open **New → Import from Nextcloud**, or **Account settings → Import**, and
   choose **New import**.
2. Type the address of your Nextcloud as you see it in the browser, for example
   `cloud.example.com` or `example.com/nextcloud`.
3. Open the link filex shows. **You sign in at your Nextcloud, not in filex**,
   and allow the access there. Two-factor sign-in and single sign-on work as
   they always do, because it is your Nextcloud's own page. filex goes on by
   itself as soon as you have allowed it. If the connection breaks off while it
   waits, it says so and keeps asking; the sign-in stands for 20 minutes.
4. Choose the folder to bring, or everything.
5. Choose the folder here. The files go into a new folder in it, named after the
   one you chose; clear the name to put them straight into the folder.
6. Choose what happens to files that are already there, and start.

You can close the window. The import is in the operations center with its
progress, and the import list says how it ended. It carries on by itself after
the server restarts. When other people are waiting, a long import lets them go
first now and then and carries on where it was.

If your Nextcloud does not let filex ask for access, choose **Use an app
password instead**: in Nextcloud open **Settings → Security → Devices &
sessions**, make an app password, and type it with your username.

You need permission to create files in the folder you choose. Your
[quota](QUOTAS.md) counts for every file: when there is no room, the import says
which files did not fit.

---

## When a file is already there

| Choice | What happens |
|---|---|
| **Skip it** (default) | The file here stays as it is, and the one there is listed as skipped |
| **Replace it** | The file here gets the content from Nextcloud. Where [versions](TRASH-VERSIONING.md) are on, the old content stays in the version history |
| **Keep both** | The new file gets a number in its name |

Folders are merged: a folder that is already here is used, and nothing else in
it is touched. The import never deletes anything here either.

---

## Files that could not be copied

One bad file does not stop an import. filex goes on, counts it, and lists it at
the end with the reason: **Actions → Files not copied**. The usual reasons:

- Nextcloud could not give the file, for example because an external storage
  there is offline;
- the name cannot be used here (a few names are filex's own);
- there is no room left, or the file is larger than allowed;
- the file was being changed in Nextcloud: more or less of it came than its
  listed size;
- the folder has more in it than filex lists at once (some thirty thousand
  entries);
- you may not write in that folder, or something else has the name;
- the folder here is end-to-end encrypted: the server that copies has no key to
  write into it. Or filex could not find out whether it is, because the storage did
  not answer.

A file gets its name here only when all of it has arrived; until then it is
beside it as `.filex-import-….part`, which filex does not list. If the storage then refuses the name, the
file is not thrown away: the list says under which name it is.

filex looks through the whole source before it copies, and compares at the end:
an import says that everything is here only when every file it found is
accounted for, with its size.

---

## Run it again

**Actions → Run again** copies what is new or has changed in Nextcloud, and what
failed the last time. A file that is here and unchanged on both sides is not
downloaded again. This is how to switch over without a gap: import once, keep
working in Nextcloud, and run it again on the day you move.

A file you changed **here** after it was imported is treated as one that is
already there, so your choice above decides.

A file deleted in Nextcloud after the import is not deleted here.

⚠ The other way round, **a file you deleted here comes back** when you run the
import again, because it is still in Nextcloud. The same is true of a file you
moved or renamed here: it is copied once more to its first place. Tidy up after
the last run, or import into a folder of its own.

---

## Your sign-in

- filex gets an **app password** made for it, never your own password. You can
  see it in Nextcloud under **Devices & sessions**, and withdraw it there at any
  time.
- It is stored encrypted on the server and never shown again: not in the
  interface, not in the API, not in a log.
- It is deleted when everything has been copied, unless you tick **Stay
  connected** to run the import again later. Then it is kept until you
  disconnect, or until no import has used it for 30 days.
- Signing in again gives filex a new app password and withdraws the one it
  replaces: at once, or when the import that is still reading with it has ended.
- **Actions → Disconnect** deletes it at once and asks your Nextcloud to
  withdraw it. The same happens when your filex account is deleted. If your
  Nextcloud does not answer at that moment, the app password stays valid there:
  delete it yourself under **Devices & sessions**. One you made yourself and
  typed into filex is always yours to delete.
- filex only ever reads: it lists folders and downloads files.

---

## Moving a whole organization

Each person imports their own account. For everybody's files at once, an
administrator can copy Nextcloud's data directory to a filex storage on the
server ([STORAGE.md](STORAGE.md)), or add Nextcloud as a
[WebDAV storage](STORAGE.md) and copy from it. That way does not know who may
see what: set the [permissions](PERMISSIONS.md) in filex yourself.

---

## For administrators

| Setting (**Admin → Settings → General**) | Default | |
|---|---|---|
| **Import from Nextcloud** (`import.enabled`, `FILEX_IMPORT_ENABLED`) | on | Off: the entry is gone, nobody can start an import and one that is running stops, in the middle of a file if need be. What it brought stays, and what is missing comes when it is run again |
| **Allow a Nextcloud on the internal network** (`import.allow_private`, `FILEX_IMPORT_ALLOW_PRIVATE`) | off | On: an import may reach private addresses. ⚠ It also accepts plain http, for **every** address and not only for private ones: a sign-in to a public `http://` address then travels unencrypted. Off again: a running import from an address that is no longer allowed stops too |

- **A secret key is required.** The sign-in is stored sealed with
  [`FILEX_SECRET_KEY`](CONFIGURATION.md#the-secret-key). Without one the entry is
  not offered.
- **The address comes from a person**, so the server is careful with it: it
  resolves the name once, checks the address and connects to exactly that one,
  and does not follow a redirect to somewhere else. Internal addresses are
  refused until you allow them. This machine's own address, link-local addresses
  and cloud metadata addresses are always refused.
- An import runs outside the file queue, so it does not hold up copies and
  deletes: two at a time on a server, one at a time per person, and, on a server
  with several tenants, one at a time per tenant. The others wait their turn. One
  that has run for 30 minutes while somebody waits gives its place on: it
  finishes the file it is at, goes to the end of the queue, and carries on with
  the next file.
- One import takes at most a million files and folders. How often a person may
  sign in to another server and look through its folders is limited too.
- Files are checked as uploads are: permission, quota, names, locks, encryption
  and the size limit.
- Connecting, starting, removing and disconnecting are in the
  [audit log](PROTECTION.md).
- A key confined to a folder (`root:`) and an app's token cannot use imports.

---

## API

All under `/api/files`, for a signed-in person or their own API key (`write` for
everything but the reads). Someone else's import or account is a `404`.

| Request | Answer |
|---|---|
| `GET /imports` | `{enabled, can_store, sources, imports}` |
| `POST /imports/connect` `{url}` | `201 {sign_in, url, login_url}`: open `login_url` in a browser |
| `POST /imports/connect/{sign_in}` | `{pending: true}`, then `{pending: false, source}` |
| `POST /imports/sources` `{url, login, password}` | `201 {source}`, with an app password |
| `GET /imports/sources/{id}/folders?in=` | `{in, folders, files, bytes}` |
| `POST /imports/sources/{id}/disconnect` | `{source}` |
| `POST /imports` `{source_id, source_folder, dest, conflict, keep}` | `201 {import, op}`; `dest` is `storage://folder`, `conflict` is `skip`, `overwrite` or `keep_both` |
| `GET /imports/{id}` | `{import}` |
| `POST /imports/{id}/run` | `{import, op}` |
| `GET /imports/{id}/problems?state=failed&after=` | `{problems, next}`; `state` is `failed` or `skipped` |
| `DELETE /imports/{id}` | `204`; the files stay |

A running import is an operation: watch it with `GET /api/files/ops/{id}` and
stop it with `POST /api/files/ops/{id}/cancel`. The error codes are in
[API-ERRORS.md](API-ERRORS.md).

---

## Troubleshooting

**"… did not answer."** The filex server has to reach your Nextcloud, not your
computer. A Nextcloud that is only reachable at home or in the office needs the
administrator's permission (above) and a network path from the filex server.

**"… answered, but not like a Nextcloud."** Add the folder it is in, as in
`example.com/nextcloud`.

**"… sends visitors on to another address."** Open it in your browser and use the
address you end up at.

**The import stopped and says you are signed out.** The app password was
withdrawn in Nextcloud, or it ran out. Choose **Sign in again**: a later run
copies only what is missing.
