# Move from Google Drive

Two ways: rclone copies straight from Google Drive into filex, or you download
your files with Google Takeout and upload them.

The Google side of this page follows the documentation of Google and rclone,
linked at each step. The filex side was tried.

- [What moves and what does not](#what-moves-and-what-does-not)
- [Way 1: rclone](#way-1-rclone)
- [Way 2: Google Takeout](#way-2-google-takeout)
- [Google Docs, Sheets and Slides](#google-docs-sheets-and-slides)
- [Check, and switch](#check-and-switch)

---

## What moves and what does not

| In Google Drive | In filex |
|---|---|
| Ordinary files and folders | Copied |
| Google Docs, Sheets, Slides | Converted to Word, Excel, PowerPoint, or [another format](#google-docs-sheets-and-slides) |
| Google Drawings | Converted to a picture (SVG) |
| Google Forms, Sites, Vids, My Maps | **Not moved** by rclone. See what [Takeout](https://support.google.com/accounts/answer/3024190) offers for them |
| *Shared with me* | Only if you ask for it: [below](#shared-with-me-and-shared-drives) |
| Shared drives | Copied one at a time |
| Shortcuts | rclone copies the file they point to, so it can arrive twice. `--drive-skip-shortcuts` leaves them out |
| Two files with the same name in one folder | Only one can have the name in filex. [Look for them first](#files-with-the-same-name) |
| Date of the last change | Kept with rclone ([details](MIGRATE.md#s3-sftp-or-webdav)), not with Takeout and an upload |
| Shares, links, comments, stars, older versions, trash | **Not moved** |

---

## Way 1: rclone

### 1. Make a Google client ID

rclone has one of its own that everybody shares, and
[rclone's documentation](https://rclone.org/drive/#making-your-own-client-id)
says that it stops working during 2026. Follow the steps there to make yours.
It is free. Publish the app as the page says: in *Testing*, Google ends the
access after a week.

### 2. Connect Google Drive

```bash
rclone config create gdrive drive scope=drive.readonly \
  client_id=YOUR_CLIENT_ID client_secret=YOUR_CLIENT_SECRET
```

A browser opens and you allow the access. `drive.readonly` lets rclone read and
nothing else. On a server without a browser, follow
[remote setup](https://rclone.org/remote_setup/).

```bash
rclone lsd gdrive:
```

### 3. Connect filex

Once, as in [Connect rclone to filex](MIGRATE.md#connect-rclone-to-filex).

### 4. Copy

```bash
rclone copy gdrive: filex:main/google-drive --update --create-empty-src-dirs \
  -P --log-file gdrive.log --log-level INFO
```

Google limits how many files a second can be read: rclone's documentation
speaks of about two small files a second. Many small files take long. Let it
run; if it stops, [run it again](MIGRATE.md#continue-after-an-interruption).

### Shared with me and shared drives

```bash
rclone copy gdrive: filex:main/shared-with-me --drive-shared-with-me \
  --update --create-empty-src-dirs -P
```

For a shared drive, run `rclone config`, make another connection and answer
*yes* to *Configure this as a Shared Drive (Team Drive)?*
([documentation](https://rclone.org/drive/#shared-drives-team-drives)). Then
copy it like the first one.

### Files with the same name

Google Drive allows two files with one name in the same folder. This lists
them and changes nothing:

```bash
rclone dedupe --dedupe-mode list gdrive:
```

Rename them in Google Drive before you copy.

---

## Way 2: Google Takeout

1. Open [takeout.google.com](https://takeout.google.com/), choose **Deselect
   all**, then **Drive** only. Google's
   [help page](https://support.google.com/accounts/answer/3024190) explains
   every step. The administrator of a Workspace account can have it switched
   off.
2. Look at the formats Takeout offers for Docs, Sheets and Slides.
3. Choose `.zip` or `.tgz` and a size, 50 GB for example. A larger export comes
   in several files.
4. Download all of them soon: an export expires after about a week, and each
   file can be downloaded five times.

Then bring them into filex. Unpack on your computer and copy the folder:

- **Desktop app:** **App settings → Sync a folder…** ([how](DESKTOP.md#syncing-folders-by-hand)),
  or drag the folder into the window. When it is done, remove the pair before you
  delete the folder on your computer: a pair carries deletions over.
- **rclone:** the unpacked folder is the source. This keeps the dates the files
  have on your disk, and it can be repeated:

  ```bash
  rclone copy ./Takeout/Drive filex:main/google-drive --update \
    --create-empty-src-dirs -P
  ```

- **`filex` command:** `filex client upload -r ./Takeout/Drive main://google-drive`
  ([CLI.md](CLI.md#upload))

Or upload the archives and unpack them in filex, without room on your computer:
**Extract archive…** in the menu of each file, or

```bash
filex client archive extract main://takeout/takeout-001.zip main://google-drive
filex client archive extract main://takeout/takeout-002.zip main://google-drive
```

Extract every part into the **same** folder: they complete each other. The files
get the date of the extraction. The administrator sets the size and number of
files an archive may hold ([ARCHIVES.md](ARCHIVES.md)); choose smaller parts in
Takeout if yours are over it.

---

## Google Docs, Sheets and Slides

These are not files. They exist only at Google, and leave it converted.

| In Google | rclone makes | Others, for example |
|---|---|---|
| Docs | `.docx` | `odt`, `pdf`, `md`, `txt` |
| Sheets | `.xlsx` | `ods`, `pdf`, `csv` (first sheet only) |
| Slides | `.pptx` | `odp`, `pdf` |
| Drawings | `.svg` | `pdf`, `png`, `jpg` |

Choose with `--drive-export-formats`, for example
`--drive-export-formats odt,ods,odp,svg`. The full lists:
[rclone](https://rclone.org/drive/#import-export-of-google-documents),
[Google](https://developers.google.com/workspace/drive/api/guides/ref-export-formats).

- **Google does not convert a document above 10 MB** for programs
  ([limit](https://developers.google.com/workspace/drive/api/reference/rest/v3/files/export)).
  rclone lists it as an error in the log. Open it at Google and use **File →
  Download**.
- Look at documents with scripts, macros or special formulas after the
  conversion.
- Links between documents still lead to Google.
- Google does not say how large a converted file is, so the sizes on the two
  sides cannot be compared. `rclone check` counts these files as *hashes could
  not be checked*. To compare the content add `--download`. Because Google
  converts again each time, a difference there does not have to mean an error:
  open the file.

---

## Check, and switch

[Check that everything arrived](MIGRATE.md#check-that-everything-arrived), then
follow [the day you switch](MIGRATE.md#the-day-you-switch). When you are done,
[remove the access](https://support.google.com/accounts/answer/13533235) you gave
to rclone in your Google account and delete the connection with `rclone config delete gdrive`.
