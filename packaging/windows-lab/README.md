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

The workflows use no secrets: every server, account and password is made up
for the job. The code is assembled from filex's own tree; changes are made
there, not here. License: MIT, as filex.
