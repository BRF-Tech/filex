# Move from OneDrive or SharePoint

Two ways: rclone copies straight from OneDrive or a SharePoint library into
filex, or you use the folder the OneDrive app keeps on your computer (or a
download) and upload it.

The Microsoft side of this page follows the documentation of Microsoft and
rclone, linked at each step. The filex side was tried.

- [What moves and what does not](#what-moves-and-what-does-not)
- [Way 1: rclone](#way-1-rclone)
- [Way 2: the folder on your computer, or a download](#way-2-the-folder-on-your-computer-or-a-download)
- [Check, and switch](#check-and-switch)

---

## What moves and what does not

| In OneDrive or SharePoint | In filex |
|---|---|
| Files and folders, Word, Excel and PowerPoint files included | Copied as they are. Nothing is converted |
| OneNote notebooks | **Not moved.** rclone leaves them out by default; export them from OneNote |
| *Shared with me* | Only after you [add a shortcut](#shared-with-me) to it |
| Personal Vault | **Not moved.** Move the files out of it first |
| SharePoint document libraries | Copied one at a time |
| SharePoint pages, lists, columns, workflows | **Not moved.** filex keeps files |
| Files protected by a sensitivity label or rights management | They stay protected, and open only where Microsoft allows it. Remove the protection first |
| Date of the last change | Kept with rclone ([details](MIGRATE.md#s3-sftp-or-webdav)), not with an upload |
| Shares, links, comments kept by OneDrive, older versions, recycle bin | **Not moved** |

---

## Way 1: rclone

### 1. Connect OneDrive or SharePoint

Run `rclone config`, choose **New remote**, name it `onedrive`, and choose
**Microsoft OneDrive**. When it asks for the access, choose the one that only
reads: `Files.Read Files.Read.All Sites.Read.All offline_access`. A browser
opens and you sign in. rclone then asks what to connect:

- **OneDrive Personal or Business** for your own files,
- a **SharePoint site** by its name or address, and then the library.

Make one connection for each library. The
[documentation](https://rclone.org/onedrive/) shows every question, and
[remote setup](https://rclone.org/remote_setup/) helps on a server without a
browser. In a company, an administrator may have to allow the access, or to
make an [app of your own](https://rclone.org/onedrive/#getting-your-own-client-id-and-key).

```bash
rclone lsd onedrive:
```

### 2. Connect filex

Once, as in [Connect rclone to filex](MIGRATE.md#connect-rclone-to-filex).

### 3. Copy

```bash
rclone copy onedrive: filex:main/onedrive --update --create-empty-src-dirs \
  --exclude "/Personal Vault/**" -P --log-file onedrive.log --log-level INFO
```

If it stops, [run it again](MIGRATE.md#continue-after-an-interruption).
Microsoft slows down programs that ask too often; rclone waits and goes on.
Fewer files at a time (`--transfers 2`) help.

### Shared with me

rclone cannot read *Shared* directly. On onedrive.com open **Shared**,
right-click the folder and choose **Add shortcut to My files**. It is then
copied like a folder of your own
([documentation](https://rclone.org/onedrive/#can-not-access-shared-with-me-files)).

### SharePoint reports other sizes

SharePoint changes some Office files when they are stored, and can then report a
size that does not match what it sends. rclone treats that as an error. If the
log shows it for Office files only, copy that library again with
`--ignore-size --ignore-checksum`
([documentation](https://rclone.org/onedrive/#unexpected-file-size-hash-differences-on-sharepoint)),
and open some of the files afterwards.

---

## Way 2: the folder on your computer, or a download

**The OneDrive app is on your computer.** Its folder is an ordinary folder, but
many files in it may be only a name. Right-click the OneDrive folder, choose
**Always keep on this device**, and wait until everything is there. A SharePoint
library appears the same way after **Sync** in the browser. Then copy it:

- **Desktop app:** drag the folder into the window. Do not make the OneDrive folder
  itself a synced folder: two programs would keep it in step, and a file deleted
  in one place would be deleted in all of them.
- **rclone:** keeps the dates, and can be repeated:

  ```bash
  rclone copy ~/OneDrive filex:main/onedrive --update --create-empty-src-dirs -P
  ```

- **`filex` command:** `filex client upload -r ~/OneDrive main://`
  ([CLI.md](CLI.md#upload))

**You do not have the app.** Select folders on onedrive.com and choose
**Download**. A download can hold 10,000 files and 250 GB
([limits](https://support.microsoft.com/office/5c7397b7-19c7-4893-84fe-d02e8fa5df05)),
so go folder by folder. Unpack the ZIP on your computer and upload, or upload
the ZIP and choose **Extract archive…** in filex. The files get the date of the
upload or the extraction.

---

## Check, and switch

[Check that everything arrived](MIGRATE.md#check-that-everything-arrived), then
follow [the day you switch](MIGRATE.md#the-day-you-switch). OneDrive has a
checksum of its own kind, so `rclone check` compares sizes only; add
`--download` for the folders that matter most.

When you are done, remove rclone from the apps your Microsoft account allows and
delete the connection with `rclone config delete onedrive`.
