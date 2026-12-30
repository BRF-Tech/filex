# Move from Dropbox

Two ways: rclone copies straight from Dropbox into filex, or you download your
files (or use the folder the Dropbox app already keeps on your computer) and
upload them.

The Dropbox side of this page follows the documentation of Dropbox and rclone,
linked at each step. The filex side was tried.

- [What moves and what does not](#what-moves-and-what-does-not)
- [Way 1: rclone](#way-1-rclone)
- [Way 2: the folder on your computer, or a download](#way-2-the-folder-on-your-computer-or-a-download)
- [Paper documents](#paper-documents)
- [Check, and switch](#check-and-switch)

---

## What moves and what does not

| In Dropbox | In filex |
|---|---|
| Files and folders | Copied |
| Paper documents | Converted: [below](#paper-documents) |
| Shared folders you added to your Dropbox | Copied as ordinary folders |
| Shared folders and files you did not add | Only if you ask for them: [below](#shared-and-team-folders) |
| Team folders (Dropbox Business) | Copied: [below](#shared-and-team-folders) |
| Date of the last change | Kept with rclone ([details](MIGRATE.md#s3-sftp-or-webdav)), not with an upload |
| Shares, links, file requests, comments, stars, older versions, deleted files | **Not moved** |

---

## Way 1: rclone

### 1. Connect Dropbox

```bash
rclone config create dropbox dropbox
rclone lsd dropbox:
```

A browser opens and you allow the access. On a server without a browser, follow
[remote setup](https://rclone.org/remote_setup/). For a large Dropbox, make an
app ID of your own first
([how](https://rclone.org/dropbox/#get-your-own-dropbox-app-id)); the one built
into rclone is shared by everybody.

### 2. Connect filex

Once, as in [Connect rclone to filex](MIGRATE.md#connect-rclone-to-filex).

### 3. Copy

```bash
rclone copy dropbox: filex:main/dropbox --update --create-empty-src-dirs \
  -P --log-file dropbox.log --log-level INFO
```

If it stops, [run it again](MIGRATE.md#continue-after-an-interruption). When
Dropbox answers that there are too many requests, rclone waits and tries again by
itself.

### Shared and team folders

- `rclone lsd dropbox: --dropbox-shared-folders` lists the folders shared with
  you. When you copy one, rclone adds it to your Dropbox
  ([documentation](https://rclone.org/dropbox/#dropbox-shared-folders)).
- On a Business account, a path that begins with `/` starts at the team's
  folders: `rclone lsd dropbox:/`
  ([documentation](https://rclone.org/dropbox/#dropbox-for-business)).

---

## Way 2: the folder on your computer, or a download

**The Dropbox app is on your computer.** Its folder is an ordinary folder. Make
sure that every file is really there and not *online-only*: right-click the
folder and choose to make it available offline. Then copy it:

- **Desktop app:** drag the folder into the window. Do not make the Dropbox folder
  itself a synced folder: two programs would keep it in step, and a file deleted
  in one place would be deleted in all of them.
- **rclone:** keeps the dates, and can be repeated:

  ```bash
  rclone copy ~/Dropbox filex:main/dropbox --update --create-empty-src-dirs -P
  ```

- **`filex` command:** `filex client upload -r ~/Dropbox main://`
  ([CLI.md](CLI.md#upload))

**You do not have the app.** On dropbox.com a folder can be
[downloaded as a ZIP](https://help.dropbox.com/sync/download-entire-folders) if
it is smaller than 250 GB and has fewer than 10,000 files. Go folder by folder.
Unpack it on your computer and upload, or upload the ZIP and choose **Extract
archive…** in filex. The files get the date of the upload or the extraction.

---

## Paper documents

Paper documents are not files. rclone converts them, to HTML by default. For
Markdown add `--dropbox-export-formats md`
([documentation](https://rclone.org/dropbox/#exporting-files)). For Word or PDF
use Dropbox's own
[export](https://help.dropbox.com/view-edit/paper-export-docs), which works one
document at a time in the current version.

Open the converted documents and look at tables, pictures and task lists.

---

## Check, and switch

[Check that everything arrived](MIGRATE.md#check-that-everything-arrived), then
follow [the day you switch](MIGRATE.md#the-day-you-switch). Dropbox has a
checksum of its own kind, so `rclone check` compares sizes only; add
`--download` for the folders that matter most.

When you are done, remove rclone from the
[connected apps](https://www.dropbox.com/account/connected_apps) of your account
and delete the connection with `rclone config delete dropbox`.
