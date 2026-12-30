# Move from somewhere else

For files on a WebDAV, S3, SFTP, FTP or SMB server, a NAS, a disk, or a service
that is not listed in [Move to filex](MIGRATE.md).

- [Perhaps you do not have to copy](#perhaps-you-do-not-have-to-copy)
- [What moves and what does not](#what-moves-and-what-does-not)
- [Way 1: rclone](#way-1-rclone)
- [Way 2: from your computer](#way-2-from-your-computer)
- [Way 3: on the server's own disk](#way-3-on-the-servers-own-disk)
- [Another service](#another-service)
- [Check, and switch](#check-and-switch)

---

## Perhaps you do not have to copy

filex can work on files where they are. An administrator adds the folder, the
bucket or the server as a [storage](STORAGE.md), and the files are there, with
their names and dates. This works for a folder on the server's disk, S3, SFTP,
FTP, WebDAV and SMB.

Copy when you want to leave the old place.

---

## What moves and what does not

| In the old place | In filex |
|---|---|
| Files and folders | Copied |
| Empty folders | Copied with `--create-empty-src-dirs` and, over S3, `directory_markers` |
| Date of the last change | Kept with rclone ([details](MIGRATE.md#s3-sftp-or-webdav)), where the old place reports it |
| Symbolic links on a disk | Left out. `--copy-links` copies the file they point to |
| Owner, group and mode of a file, ACLs | **Not moved.** Set [permissions](PERMISSIONS.md) in filex |
| S3 metadata, tags, storage class, older versions | **Not moved** |
| Shares, links, comments | **Not moved** |

---

## Way 1: rclone

Connect the old place. The addresses and names are examples:

```bash
rclone config create old webdav url=https://dav.example.com/files \
  vendor=other user=you pass=YOUR_PASSWORD --obscure
```

```bash
rclone config create old s3 provider=Other endpoint=https://s3.example.com \
  region=us-east-1 access_key_id=YOUR_KEY secret_access_key=YOUR_SECRET \
  force_path_style=true
```

```bash
rclone config create old sftp host=sftp.example.com user=you \
  pass=YOUR_PASSWORD --obscure
```

Details and other options: [WebDAV](https://rclone.org/webdav/),
[S3](https://rclone.org/s3/), [SFTP](https://rclone.org/sftp/),
[SMB](https://rclone.org/smb/), [FTP](https://rclone.org/ftp/). For S3 the
source of the copy is a bucket: `old:my-bucket`.

[Connect filex](MIGRATE.md#connect-rclone-to-filex), then copy:

```bash
rclone copy old: filex:main/from-old --update --create-empty-src-dirs \
  -P --log-file move.log --log-level INFO
```

A folder on the disk needs no connection:

```bash
rclone copy /srv/shared filex:main/shared --update --create-empty-src-dirs -P
```

---

## Way 2: from your computer

- **Desktop app:** **App settings → Sync a folder…** ([how](DESKTOP.md#syncing-folders-by-hand)),
  or drag the folder into the window. When it is done, remove the pair before you
  delete the folder on your computer: a pair carries deletions over.
- **`filex sync`** copies a folder once or keeps it in step
  ([SYNC.md](SYNC.md)). It continues inside a file that was cut:

  ```bash
  filex client login --url https://files.example.com --email you@example.com
  filex client mkdir main://shared
  filex sync add /srv/shared main://shared
  filex sync run --dry-run
  filex sync run
  filex sync remove pair-1
  ```

  `filex sync list` names your pairs. `remove` ends the pair and touches no
  file. While the pair exists, a file deleted on one side is deleted on the
  other at the next run.
- **`filex client upload -r /srv/shared main://`** sends a folder once. A second
  run sends all of it again ([CLI.md](CLI.md#upload)).
- **Browser:** drag the folder into the window.

The files get the date of the upload in all four.

---

## Way 3: on the server's own disk

For the administrator. When the storage is a folder on the server, copy into
that folder with any tool. filex finds the new files by itself:

```bash
rclone copy old: /srv/filex/main/from-old --update --create-empty-src-dirs -P
```

This is the fastest way and keeps every date. It also passes by filex: quotas and
permissions are not asked, a file of the same name is replaced without a
version, and the names [filex refuses](FILE-NAMES.md#the-names-filex-refuses)
are not held back. Use it for a new, empty folder. The files must belong to the
user filex runs as.

---

## Another service

rclone knows [many more](https://rclone.org/#providers): Box, pCloud, MEGA,
Proton Drive, iCloud Drive, Seafile and others. Connect it as its page says, with
access that only reads if there is a choice, and copy as above. If rclone does
not know it, use the service's own export and go on with
[way 2](#way-2-from-your-computer).

---

## Check, and switch

[Check that everything arrived](MIGRATE.md#check-that-everything-arrived), then
follow [the day you switch](MIGRATE.md#the-day-you-switch).
