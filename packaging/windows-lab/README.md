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

Nothing here talks to a filex server and the workflow uses no secrets. The
code is assembled from filex's own tree; changes are made there, not here.
License: MIT, as filex.
