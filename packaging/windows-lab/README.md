# filex-windows-lab

Windows checks for [filex](https://github.com/BRF-Tech/filex)'s
**Files On-Demand** (files that show in Explorer and download when opened,
the way OneDrive works), run on GitHub's free Windows runners.

What is here:

- `cloudfiles/`: a copy of filex's `backend/internal/cloudfiles` package, the
  Windows Cloud Files layer (sync root registration through WinRT, the
  `cldapi.dll` callbacks, placeholders), and `cloudfiles/cfspike`, a small
  provider that serves a local folder into a sync root.
- `spike.ps1`: the checks, played from other processes the way a user
  would: listing, opening, reading a range, freeing up space, keeping,
  renaming, moving, deleting, editing, cancelling, Explorer's view.
- `.github/workflows/spike.yml`: `windows-latest` (x64) and
  `windows-11-arm`, three ways of handing a folder listing to Windows, and
  one job with the low-level registration for comparison.

And the desktop app on Windows:

- `.github/workflows/keep.yml`: filex's desktop app, the real Electron driven
  by Playwright, keeping folders and files of a real `filex serve` on the
  same runner (`desktop/scripts/keep-e2e.mjs`, every phase of it), on
  `windows-latest` (x64) and `windows-11-arm`, with both answers to the
  unkeep question. It checks filex out from its public repository at the
  ref it is given (`gh workflow run keep.yml -f ref=v1.2.3`), so nothing of
  filex is copied here for it. This is where keep-e2e first ran on Windows;
  filex's own `ci.yml` now runs the same `keep.ps1` on both runners on
  every push, and the release waits for it there, so a run here is for
  trying a ref by hand.
- `keep.ps1`: starts the server, makes its storage (`keep-storage.mjs`),
  runs keep-e2e and writes how many checks passed to the job's summary.

And `filex mount`, the server as a drive letter:

- `.github/workflows/mount.yml`: two mounts of one server on `windows-latest`
  (x64) and `windows-11-arm` with [WinFsp](https://winfsp.dev), and on Linux
  with the kernel's FUSE - filex's own tests of `backend/internal/mountfs`,
  where a missing driver is a failure.
- `mount.ps1`: the program itself, two drive letters, used by PowerShell, cmd,
  robocopy and .NET: what one drive saves is what the other one opens, two
  edits at once keep both, a document saved the way Office saves it keeps its
  history, and two such saves at once, by renames or `ReplaceFile`, keep both.
  Also with the document held open, with temporary and backup names that are
  taken, at the same moment on both drives twenty times, after a program has read
  4200 other files, and with an upload of more than two minutes (the second drive
  goes through a link that is made slow, so this takes five minutes); thirty
  quick saves by one person make no copy. Office itself is not run.

And filex's WebDAV, as Windows' own network drive uses it:

- `.github/workflows/webdav.yml`: a drive mapped with `net use` (the WebClient
  service) on `windows-11-arm`; `windows-latest` is Windows Server, which has no
  WebClient until a feature is installed and the computer restarted. The server
  is `backend/` here, the published release it is given
  (`gh workflow run webdav.yml -f release=v1.2.3`), or built from a commit on
  the main branch of filex's public repository (`-f commit=<sha>`), which is
  how a release is measured before its tag.
- `webdav.ps1`: what programs do to such a drive, with the same Win32 calls - a
  save window that tries the name first, Office's way of saving, renames, folders -
  and, for each, the requests Windows sent and the locks the server still holds
  after it; what the file's version history holds after twenty saves, and
  whether every folder listing stays whole while Office's lock files come and
  go. `savedialog.ps1` is the real save window, `davlog/` the proxy that
  writes the requests down (never the `Authorization` header).

And the desktop app's "Send to filex" in File Explorer:

- `.github/workflows/sendto.yml` with `sendto.ps1` and `senddrop.ps1`: the
  installers built from a commit on filex's public main
  (`gh workflow run sendto.yml -f commit=<sha>`, before a release's tag) or a
  published release's own (`-f release=v1.2.3`); the right-click entry used
  through the shell on a file, a folder and eleven files at once, *Send to ›
  filex* with 40, 200 and 600 files, the installer run again over it and as a
  silent update, and the uninstaller, which has to take both back.

The workflows use no secrets: every server, account and password is made up
for the job. The code is assembled from filex's own tree; changes are made
there, not here. License: MIT, as filex.
