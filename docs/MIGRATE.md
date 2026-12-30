# Move to filex

Bring your files from Google Drive, Dropbox, OneDrive, SharePoint, a Nextcloud
or any other place. This page helps you choose the way, sets up the filex side
once, and explains how to check that everything arrived.

- [Where are you coming from?](#where-are-you-coming-from)
- [Choose a tool](#choose-a-tool)
- [Connect rclone to filex](#connect-rclone-to-filex)
- [Copy](#copy)
- [Continue after an interruption](#continue-after-an-interruption)
- [Check that everything arrived](#check-that-everything-arrived)
- [The day you switch](#the-day-you-switch)
- [What filex cannot bring](#what-filex-cannot-bring)
- [Troubleshooting](#troubleshooting)

---

## Where are you coming from?

| You have | Go to |
|---|---|
| Nextcloud | [Move from Nextcloud](IMPORT-NEXTCLOUD.md): built into filex, no other program needed |
| Google Drive, a shared drive | [Move from Google Drive](IMPORT-GOOGLE-DRIVE.md) |
| Dropbox | [Move from Dropbox](IMPORT-DROPBOX.md) |
| OneDrive, SharePoint | [Move from OneDrive or SharePoint](IMPORT-ONEDRIVE.md) |
| A WebDAV, S3 or SFTP server, a NAS, a disk | [Move from somewhere else](IMPORT-OTHER.md). It may not need a copy at all |

filex does not connect to a Google, Dropbox or Microsoft account by itself.
You copy with a tool that does, and that tool runs on your computer or your
server: filex never sees the password or the key of the old account.

---

## Choose a tool

| | Good for | Dates of the files | Continues after a break |
|---|---|---|---|
| [rclone](https://rclone.org/) (free, open source) | anything large, a server without a screen, a move in several runs | kept, see [below](#s3-sftp-or-webdav) | yes, run the same command again |
| The old service's own download, then the [desktop app](DESKTOP.md#syncing-folders-by-hand) or [`filex sync`](SYNC.md) | people who do not use a terminal | the date of the upload | yes |
| The same download, then `filex client upload -r` | one run, a few folders | the date of the upload | a cut file continues, but a second run sends every file again |
| The same download, then drag the folder into the browser | a few GB | the date of the upload | a file at a time, when you choose it again |

---

## Connect rclone to filex

Install rclone from [rclone.org/install](https://rclone.org/install/). It can
run on your computer or on a server. Everything passes through the machine it
runs on, so choose one with a good connection.

### S3, SFTP or WebDAV

rclone can write to filex in three ways. Measured with rclone 1.76.1 on a
storage that is a folder on the server's disk:

| | S3 | SFTP | WebDAV |
|---|---|---|---|
| Switched on | yes | [no](PROTOCOLS.md#turning-them-on) | yes |
| Dates of the files | kept | kept | the date of the copy |
| Check by checksum | yes | only by reading the files back (`--download`) | only by reading the files back (`--download`) |
| Many files at once | no problem seen with 32 | no problem seen with 32 | no problem seen with 32 ([before 0.76](#423-locked)) |

**Use S3** unless you have a reason not to. WebDAV works everywhere and is the
last choice, because it keeps no dates.

A file can keep its date only where the storage behind filex can hold one: a
folder on disk, SFTP and SMB can, an S3 bucket, WebDAV and FTP cannot.

### S3

Open **Connections → S3** in filex and make an access key. The page shows the
address of your server too. Then run this, with your own values:

```bash
rclone config create filex s3 provider=Other \
  endpoint=https://files.example.com/s3 region=us-east-1 \
  access_key_id=YOUR_KEY secret_access_key=YOUR_SECRET \
  force_path_style=true directory_markers=true \
  encoding=Slash,BackSlash,Del,Ctl,InvalidUtf8,Dot
```

`directory_markers` brings empty folders too. `encoding` brings names that
filex [does not accept](FILE-NAMES.md#the-names-filex-refuses): a backslash or
a control character in a name is stored as a look-alike character.

A command you type can stay in your shell's history. To avoid that, run
`rclone config` and answer its questions, or edit the file that
`rclone config file` names.

### SFTP

Ask the administrator whether SFTP is on and at which port. The password is an
API key from **Connections → API keys** with the scopes *read* and *write*:

```bash
rclone config create filex sftp host=files.example.com port=2022 \
  user=you@example.com pass=YOUR_API_KEY \
  shell_type=none md5sum_command=none sha1sum_command=none \
  encoding=Slash,BackSlash,Del,Ctl,InvalidUtf8,Dot --obscure
```

### WebDAV

```bash
rclone config create filex webdav url=https://files.example.com/dav \
  vendor=other user=you@example.com pass=YOUR_API_KEY \
  encoding=Slash,BackSlash,Del,Ctl,InvalidUtf8,Dot --obscure
```

### See that it works

```bash
rclone lsd filex:
```

It lists your storages. In the commands below `main` is a storage: put yours
in its place.

---

## Copy

`old:` is the place you come from; the page of each service says how to connect
it. Look first at what would be copied, then copy:

```bash
rclone size old:
rclone copy old: filex:main/from-old --update --create-empty-src-dirs --dry-run
rclone copy old: filex:main/from-old --update --create-empty-src-dirs \
  -P --log-file move.log --log-level INFO
```

- **`copy` never deletes**, not in the old place and not in filex. Do not use
  `rclone sync` or `rclone move` for this: they do.
- **`--update` belongs in every run.** With it a file that somebody already
  changed in filex, and that is newer, stays as it is. Without it the next run
  puts the old content back, and over WebDAV a changed file of the same size is
  missed.
- `-P` shows the progress, and the log file keeps the name of every file.
- Useful for a slow line: `--bwlimit 20M` (20 MiB a second at most) or
  `--bwlimit "08:00,2M 19:00,off"` (slow in working hours).

Start with one small folder, `old:Invoices` instead of `old:`, and look at the
result before you copy everything.

You need room for all of it: your [quota](QUOTAS.md) counts for every file.

A filex before 0.76 gives a file above 200 MiB the date of the copy when it comes
over S3, and every run without `--update` sends that file again. Use SFTP there if
the dates matter.

---

## Continue after an interruption

Run the same command again. rclone compares both sides and copies only what is
missing. We stopped a copy in the middle over S3, SFTP and WebDAV: the second
run brought the rest, and no half file was left under its real name.

A file that was cut starts again from its beginning. rclone does not continue
inside a file. For a few very large files over a bad line, the
[desktop app](DESKTOP.md) or [`filex sync`](SYNC.md) is better: they continue
inside the file.

rclone tries a failed file again by itself (`--retries`, three times by
default). Leave that on.

---

## Check that everything arrived

Do this before you delete anything in the old place.

1. **Count and size.** Both must say the same:

   ```bash
   rclone size old:
   rclone size filex:main/from-old
   ```

2. **Every file.** `rclone check` compares sizes, and checksums where both
   sides have the same kind:

   ```bash
   rclone check old: filex:main/from-old --one-way --combined report.txt
   ```

   In `report.txt` a line with `=` is the same on both sides, `+` is missing in
   filex, `*` is different and `!` could not be read. *hashes could not be
   checked* means that only the size was compared.

3. **The content**, where there is no common checksum (Dropbox, OneDrive, and
   any source over SFTP or WebDAV). This reads every file from both sides again,
   so try it on your most important folder:

   ```bash
   rclone check old:Contracts filex:main/from-old/Contracts --one-way --download
   ```

4. **Your own eyes.** Open some files in filex: an old one, a large one, one
   with special letters in its name, one converted document.

To send a file again that is listed as different, delete it in filex and run
the copy again. `--update` alone does not replace it when the copy is newer.

---

## The day you switch

1. **Before.** Copy everything while people keep working in the old place. This
   takes the longest and disturbs nobody.
2. **Before.** Make the folders' [permissions](PERMISSIONS.md) and users in
   filex, and let a few people try it.
3. **Again, once or twice.** Run the same copy. It brings what is new or
   changed, and takes less time.
4. **The day.** Tell everybody to stop changing files in the old place. Make it
   read-only if the service lets you.
5. Run the copy one last time, then [check](#check-that-everything-arrived).
6. Tell people the new address. Share the links again: the old ones still open
   the old place.
7. **Keep the old place for a month**, read-only. Delete it only after that.

Files deleted or renamed in the old place between two runs are still in filex
under their old name, because `copy` never deletes. This lists files that
exist only in filex, and changes nothing:

```bash
rclone check filex:main/from-old old: --one-way --size-only --missing-on-dst only-in-filex.txt
```

---

## What filex cannot bring

These stay in the old place, whichever way you choose:

- who a file was shared with, and public links;
- comments, stars, tags, activity;
- older versions of a file, and the trash.

What filex offers for each: [sharing](SHARING.md), [permissions](PERMISSIONS.md),
[versions and trash](TRASH-VERSIONING.md). They start on the day the file
arrives.

Do not copy into an [end-to-end encrypted folder](E2E-ENCRYPTION.md): the server
refuses readable files there. Copy into an ordinary folder first and encrypt it
afterwards.

---

## Troubleshooting

### 423 Locked

Somebody has the file open and locked in another program. rclone tries again by
itself; run the copy once more when the file is closed.

A filex before 0.76 also gave this answer over WebDAV when several files went into
the same new folder at the same moment. rclone's retries, which are on by default,
make up for it. With retries switched off, add `--transfers 1` there.

### A name is refused

*a name cannot contain / or \\*: the `encoding` line is missing in the
connection ([above](#connect-rclone-to-filex)). A name of only dots, such as
`...`, is refused in every case: rename that file in the old place.

### XML syntax error

The S3 address is wrong. It ends in `/s3`, or it is the name the administrator
gave to S3 alone ([PROTOCOLS.md](PROTOCOLS.md#s3)).

### 413, or large files fail

The reverse proxy limits the size of a request
([DEPLOYMENT.md](DEPLOYMENT.md)). Raise the limit, or send files above 50 MiB in
parts over S3 with `--s3-upload-cutoff 50M`.
