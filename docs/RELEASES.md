---
title: Releases
description: Every filex release with a plain-English summary of what changed - generated from the GitHub releases at release time.
---

<!-- GENERATED FILE - do not edit by hand. Your edits will be overwritten.
     Source:      GitHub Releases for BRF-Tech/filex
     Generator:   docs-site/scripts/fetch-releases.mjs
     Summaries:   docs-site/data/release-highlights.json (hand-written)
     Regenerate:  cd docs-site && npm run releases -->

# Releases

Every published filex release, newest first. This page is generated from the
[GitHub releases](https://github.com/BRF-Tech/filex/releases) by `npm run releases`, which is
run once when a release is cut - not by the site build, which would rewrite this
file on every contributor who ran it.

Whether filex installs a release by itself depends on which part of the version moved -
see [Updates](./UPDATES.md).

::: tip Latest - v0.69.0, 16 December 2026
Saved searches follow your account, scanned PDFs become searchable, and a copy or move between storages can be paused, resumed and retried. Save search in Advanced search keeps a query and its filters on your account, and the navigation panel lists it on every device; opening it shows what matches now, as you. With content search on, a PDF whose pages have no text layer is read by OCR in a queue job of its own, where Poppler's pdftoppm and Tesseract are installed (the full image ships pdftoppm). In the operations center a transfer between storages pauses at a file boundary, resumes where it stopped and, after a failure or a cancel, carries on without sending again what already arrived; a move of several sources removes the ones that arrived and names the ones that stayed. Very large folders open at once: the list, the grid and the gallery draw only the rows in view, thanks to @KarmaRich (pull request #184, issue #180). An administrator can make a storage public, so its files can be read over the S3 gateway without a key, behind a confirmation and a warning, thanks to @mgarmash (pull request #185). In Chrome or Edge, a folder or a selection dragged out of the web explorer arrives as one ZIP. In multi-tenant mode a tenant can have a storage quota for all its accounts together. Admin → Diagnostics and filex doctor check the staging disk, migrations, storages and the update feed and leave nothing behind. A file uploaded in chunks (above 8 MiB by default) records a SHA-256 checksum the inspector shows. In the desktop app, Keep on this computer names an account's own folder after its owner (issue #163), and a server on a private address can be used over plain HTTP after a warning, as @PrasadRD asked (issue #173). The Helm chart's bundled S3 gateway reads its settings from a ConfigMap and its credentials from a Secret, and the chart can run ClamAV next to filex, gives the bundled PostgreSQL time to start, and keeps Recreate as the default with RollingUpdate as an opt-in for installs that can take it, thanks to @factoryhub (pull requests #175, #177 and #179, issues #174 and #181). Copies between storages now count against the quota, and finished operations are removed after 30 days. The upgrade runs two database migrations.
:::

```bash
docker pull ghcr.io/brf-tech/filex:slim-v0.69.0
docker pull ghcr.io/brf-tech/filex:full-v0.69.0
```

## v0.69.0

<span class="filex-release-date">16 December 2026</span>

Saved searches follow your account, scanned PDFs become searchable, and a copy or move between storages can be paused, resumed and retried. Save search in Advanced search keeps a query and its filters on your account, and the navigation panel lists it on every device; opening it shows what matches now, as you. With content search on, a PDF whose pages have no text layer is read by OCR in a queue job of its own, where Poppler's pdftoppm and Tesseract are installed (the full image ships pdftoppm). In the operations center a transfer between storages pauses at a file boundary, resumes where it stopped and, after a failure or a cancel, carries on without sending again what already arrived; a move of several sources removes the ones that arrived and names the ones that stayed. Very large folders open at once: the list, the grid and the gallery draw only the rows in view, thanks to @KarmaRich (pull request #184, issue #180). An administrator can make a storage public, so its files can be read over the S3 gateway without a key, behind a confirmation and a warning, thanks to @mgarmash (pull request #185). In Chrome or Edge, a folder or a selection dragged out of the web explorer arrives as one ZIP. In multi-tenant mode a tenant can have a storage quota for all its accounts together. Admin → Diagnostics and filex doctor check the staging disk, migrations, storages and the update feed and leave nothing behind. A file uploaded in chunks (above 8 MiB by default) records a SHA-256 checksum the inspector shows. In the desktop app, Keep on this computer names an account's own folder after its owner (issue #163), and a server on a private address can be used over plain HTTP after a warning, as @PrasadRD asked (issue #173). The Helm chart's bundled S3 gateway reads its settings from a ConfigMap and its credentials from a Secret, and the chart can run ClamAV next to filex, gives the bundled PostgreSQL time to start, and keeps Recreate as the default with RollingUpdate as an opt-in for installs that can take it, thanks to @factoryhub (pull requests #175, #177 and #179, issues #174 and #181). Copies between storages now count against the quota, and finished operations are removed after 30 days. The upgrade runs two database migrations.

## What changed

### Added

- Run ClamAV with the Helm release: `clamav.enabled=true` deploys clamd from the official image and seeds filex's antivirus in daemon mode at its Service. The antivirus values stay first-boot seeds, so a change made on the Protection page survives `helm upgrade`; where a mode or an address is already stored, run `filex settings reseed antivirus.mode antivirus.clamd_addr` in the pod and restart it to apply the chart's (thanks @factoryhub, #181).
- **Saved searches follow your account** (task #224). In **Advanced search**,
  **Save search** keeps the query and its filters on your account under a name
  you give it, and the navigation panel lists it under **Saved searches** on
  every device signed in to that account: the web app, the desktop app and the
  embeds. Opening one runs it again as you, so it shows what matches now and
  only what you may still see; its name is on its tab and in the breadcrumb,
  and a search that was deleted says so instead of showing an empty list. An
  account keeps up to 100. The command palette offers once to import the
  searches a browser saved before 0.69, and names the account they would go
  to. An app's API key and a session confined to one folder have no saved
  searches (`saved_searches: false` in `GET /api/files/capabilities`): there
  the explorer asks the server nothing and keeps the browser's own list
  ([SEARCH.md](./SEARCH.md#saved-searches)).
- **Scanned PDFs are searchable** (task #221). With content search on, a PDF
  whose first 30 pages include pages without a text layer is read by OCR:
  Poppler's `pdftoppm` draws those pages and Tesseract reads them, in a queue
  job of its own (`content_ocr`, one PDF at a time per process), so the other
  files keep being indexed while a scan waits. The setting (**Admin →
  Settings → General → Search settings**, `search.pdf_ocr`,
  `FILEX_SEARCH_PDF_OCR`) is on by default and works where both tools are
  installed: the full image ships `pdftoppm`, and Tesseract is installed where
  filex runs. The tools run under the extraction's memory ceiling, with a
  trimmed environment and one thread. The content size limit still bounds
  every text layer; only a PDF with no text layer at all is recognised up to
  50 MiB. To read scans that were indexed before, rebuild the index with
  content re-extraction ([SEARCH.md](./SEARCH.md#scanned-pdf-indexing)).
- **Pause, resume and retry a copy or move between storages** (tasks #234,
  #236). In the operations center a copy or move between two storages pauses
  at a file boundary (*Pausing…* until the files in flight are written),
  resumes where it stopped, and after a failure, a cancel or a partial run,
  **Retry** carries on without sending again what already arrived: each file's
  step is journaled, a file the job began is written again, and a file it
  verified that neither side changed since is kept without being read again.
  Only a destination changed by someone else stops it as "destination
  changed". A move of several sources decides each one alone: the sources
  that arrived are removed, the ones that failed stay where they were and are
  named. Anybody who sees a job may pause it; resuming and retrying are for the
  person who started it, and the buttons follow what the server says each
  person may do. The same controls are
  `POST /api/files/ops/{id}/pause`, `.../resume` and `.../retry`
  ([BACKEND.md](./BACKEND.md#transfer-controls)).
- **Drag a folder or a selection out of the browser as one ZIP** (task #235).
  In a Chromium browser (Chrome, Edge) the web explorer hands a dragged
  folder, or several rows, to the desktop or another app as one ZIP. The link
  is asked for when the mouse button goes down on the rows (never on a hover,
  a selection or a key), works once within a minute, and the server checks the
  person's access again when it is downloaded. A selection larger than the
  server's limit (`drag_zip.max_paths` in the capabilities) is not offered as
  a ZIP. A single file drags out as itself, as before
  ([DESKTOP.md](./DESKTOP.md#dragging-files-out)).
- **A storage quota per tenant** (task #228). In multi-tenant mode the
  platform administrator sets a ceiling for all of a tenant's accounts
  together: **Tenant storage quota** in the tenant editor,
  `PATCH /api/admin/providers/{id}` (`quota_bytes`) or the MCP tool
  `admin_tenants_update`. It counts the bytes the tenant's accounts own, the
  trash included, plus uploads still being staged; a write must fit both the
  person's quota and the tenant's, and the tenant's refusal is
  `TENANT_QUOTA_EXCEEDED`. The quota panel shows the tenant's total under
  your own, and only in multi-tenant mode; a public drop link that runs into a full
  tenant answers like a full account, so the uploader learns nothing about the
  owner's tenant ([QUOTAS.md](./QUOTAS.md)).
- **Diagnostics: `filex doctor` and Admin → Diagnostics** (task #237).
  `filex doctor` on the server, or **Admin → Maintenance & records →
  Diagnostics** for a platform administrator, checks the staging disk, pending
  migrations, settings that override the configuration, app errors, the
  enabled storages and the update feed; the page lists what it found worst
  first.
  Each writable storage gets a tiny object in its trash folder that is read
  back and removed, so a run leaves nothing behind; the checks have two
  minutes, and a storage they did not reach is reported as skipped. It never
  migrates or updates. The page runs it with `POST /api/admin/doctor` (one run
  at a time) and the Audit log records it as *Diagnostics: run*; `--json` and
  `--fail-on` make the command usable from a script or a health check
  ([CLI.md](./CLI.md#filex-doctor---check-a-local-installation)).
- **The desktop app connects to a server on a private address over plain
  HTTP, once you say yes** (requested by @PrasadRD in
  [GitHub #173](https://github.com/BRF-Tech/filex/issues/173)). Typing
  `http://` with a private IPv4 address (`10.0.0.0/8`, `172.16.0.0/12`,
  `192.168.0.0/16`, or the shared `100.64.0.0/10` Tailscale uses) asks first,
  in a dialog over the window, and connects only after you accept that plain
  HTTP encrypts neither your files nor your sign-in. A name, or any other
  address, still has to be `https://`; `localhost` is accepted as before
  ([DESKTOP.md](./DESKTOP.md#signing-in)).
- **A SHA-256 checksum for files uploaded in chunks** (task #283). A file
  that comes in through the staged upload (anything above the chunk size,
  8 MiB by default, from the explorer, the CLI and sync, a drop link or an
  uploader) records its SHA-256 as its chunks arrive, so committing a large
  upload does not read it again; the inspector shows it and copies the full
  value. A version kept on an overwrite carries
  one when its source did not change during the copy. Files stored before are
  not hashed again ([UPLOADS.md](./UPLOADS.md#commit)).
- **A storage can be public: anybody reads its files over S3 without an
  access key** (by @mgarmash in
  [PR #185](https://github.com/BRF-Tech/filex/pull/185); task #487). Turn on
  **Public (read-only over S3)** on the storage page (`public_access: "read"`)
  and unsigned clients may `GET`/`HEAD` its objects by path-style or
  virtual-hosted address, with `Range` and the usual headers; the storage's
  access rules (RBAC) no longer protect reading there. Listing, `HeadBucket`,
  sub-resources, multipart and every write or delete stay refused to them,
  signed keys keep their own permissions, and a request with a bad signature
  never falls back to anonymous access. Only the top administrator may change
  it: an install's administrators, and on a multi-tenant install a tenant's
  administrator only on the tenant's own storage (linked to no other tenant).
  Turning it on asks first, the storage page keeps a large warning while it
  is on, the storage list marks it **Public**, and every change is on the
  Audit page with the value before and after. Off by default; see
  [PROTOCOLS.md](./PROTOCOLS.md#public-read-only-bucket).

### Changed

- The Helm chart's filex Deployment takes `updateStrategy`. `Recreate` stays the default; `RollingUpdate` keeps the old pod serving until the new one is ready, and the chart accepts it only with PostgreSQL or MySQL and a `/data` two pods can use, refusing other combinations when it renders. filex also gets a five-minute startup probe before the liveness probe counts (thanks @factoryhub, #178, PR #179).
- The Helm chart's bundled PostgreSQL gets 15 minutes to start and recover by default, set with `postgresql.startupFailureThreshold` and `postgresql.startupProbeTimeoutSeconds` (thanks @factoryhub, #176, PR #177).
- **The operations center shows only what needs you** (task #236). Its badge
  is lit while a job runs or an error waits to be dismissed, and goes out
  when there is neither; jobs that ended in the last five minutes come back
  after a reload. Desktop sync and a drag out of the app report there too, a
  failed attempt and a failed **Retry** each get a row of their own, and the
  command palette's **Operations** opens the center at any time.
- **A copy between storages counts against the quota** (task #234). A copy
  whose size the catalogue knows is refused when it is queued (`413`,
  `QUOTA_EXCEEDED` or `TENANT_QUOTA_EXCEEDED`) before a byte travels;
  otherwise each file is asked as it is written. Moving your own files adds
  nothing and is not refused, and the per-file upload limit does not apply to
  bytes the server already stores ([QUOTAS.md](./QUOTAS.md#where-it-is-enforced)).
- **Jobs wait for each other across lanes** (task #234). A copy or move does
  not start while a job on overlapping paths of the same storage, one of them
  writing, is running or was queued before it; a paused transfer holds
  nothing back.
- **Finished operations are removed after 30 days** (task #236), at start and
  once a day, with their transfer steps. A failed, partial or cancelled
  transfer keeps its steps for **Retry** while its row is kept.
- **Keep on this computer names an account's own folder after its owner**
  (reported by @factoryhub in
  [GitHub #163](https://github.com/BRF-Tech/filex/issues/163); task #483).
  Since 0.68.2 the sync engine and Files On-Demand gave such a folder its
  owner's name; *Keep on this computer* on the folder itself now does too, by
  the same choice, instead of using the account's uid. *Keep online only*
  and then *Keep* again goes back into the same folder and downloads nothing
  twice, and a Keep overtaken by another change says so. A folder kept before 0.69 keeps its
  path ([SYNC.md](./SYNC.md#accounts-own-folders)).
- **The bundled VersityGW in the Helm chart reads its settings from a
  ConfigMap and its credentials from a Secret** (by @factoryhub in
  [PR #175](https://github.com/BRF-Tech/filex/pull/175); GitHub #174). The
  chart's values stay the same; the gateway's pods roll when either changes,
  through a checksum of what the chart rendered.

### Fixed

- **A folder of thousands of files no longer freezes the tab** (by @KarmaRich in [PR #184](https://github.com/BRF-Tech/filex/pull/184); GitHub #180). Past 300 rows the list, the grid and the gallery draw only the rows near the viewport, and every table in the product (the explorer's list and the admin tables) does the same; a smaller folder keeps exactly the markup it had. The grid and the gallery count the space between their rows, so the viewport stays filled however far a folder is scrolled. Opening a file from a notification or link scrolls to its row even when that row is not drawn yet, and Shift-click ranges and Select all still cover the whole folder.

- **Desktop: the New document dialog and other explorer buttons no longer take the desktop page's button style.** The desktop app's own stylesheet styled every `button`, `h2`, `code` and text input on the page, and the explorer and its dialogs live on that page, so the New document type tiles were squeezed to 32px with the type name cut off and dialog titles turned into small grey capitals. Those rules now apply only to the desktop's own title bar, account rail, start screen, Settings and folder picker. The explorer's own tile and list-row buttons (New document types, folder picker rows, two-line choice buttons) and dialog titles also state the layout they depend on, so an embedding page's bare `button` or `h2` rule cannot take it over either.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0690---2026-12-16)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.69.0) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.69.0`

## v0.68.2

<span class="filex-release-date">12 December 2026</span>

A patch for synced folders, the browser's Back button and SFTP storages, with three requests from @factoryhub (issue #163). In the desktop app, a folder added while When to sync keeps to Evenings & nights or Nights no longer stays empty until the window opens: its first sync runs at once, and the window holds it from its second round on. A folder's right-click offers Sync this folder… beside Keep on this computer, which is App settings → Sync a folder… with the server folder already chosen. And the accounts' own folders, which a synced copy carried onto the disk under their owners' ids, are now named after their owners on the computer, in the desktop app, filex sync and Files On-Demand alike; the server keeps the ids, and a copy made before 0.68.2 keeps the folders it already has. In the web app, and in an embed that keeps its folder in the address, the browser's Back and Forward now move between the folders you opened instead of leaving filex, thanks to @mgarmash (pull request #169, issue #168). Replacing a file on an SFTP storage with overwrite versioning on now works - the copy of the old version went to a folder the SFTP driver did not create, and the server refused the overwrite rather than lose it - also thanks to @mgarmash (pull request #167, issue #166). There is no migration.

## What changed

### Added

- **Right-click a folder → Sync this folder…** in the desktop app (reported by
  @factoryhub in [GitHub #163](https://github.com/BRF-Tech/filex/issues/163);
  task #481). It is *App settings → Sync a folder…* with the server folder
  already chosen: the app asks only where on this computer to sync it.
  Before, that flow was reachable from App settings alone, and the folder's
  own menu offered only *Keep on this computer*, which mirrors under the
  filex folder. It is offered beside *Keep on this computer* on a folder
  nothing synced covers yet; the explorer shows it where the host says it can
  sync (the desktop app), so the web app and the embeds are unchanged.
- **Accounts' own folders are named after their owners on this computer**
  (reported by @factoryhub in
  [GitHub #163](https://github.com/BRF-Tech/filex/issues/163); task #481).
  The server stores each account's own folder under the account's uid, and a
  synced copy carried that uid onto the disk, so an administrator keeping the
  storage saw a row of `1a2b3c4d-…` folders and no way to tell whose they
  were. The desktop app, `filex sync` and Files On-Demand now give such a
  folder its owner's name (the one the explorer shows: display name, then
  username, then address), `Ali (1a2b3c4d)` when two owners share a name or a
  real item has it. Only on the computer: the server keeps the uid, changes
  go both ways through the engine's name pairing, and nothing on the server
  is uploaded, made, renamed or deleted because of it. The name is given once
  and kept, so an owner renamed later renames nothing. A copy made before
  0.68.2 keeps its uid folders (renaming them under a running mirror is not
  safe); folders new to it take the names. *Keep on this computer* on *My
  folder* itself still mirrors it under its uid
  ([docs/SYNC.md](./SYNC.md#accounts-own-folders)). Along with it, a
  change the server announces inside a folder synced under another name (an
  own folder, or a [safe name](./SYNC.md#names-your-computer-cannot-hold))
  is carried by that folder's own pass; it used to wait for the next full
  pass. The name pairing is now written before anything of a pass is carried
  out, so a pass stopped half-way cannot leave files whose pairing is lost.

### Fixed

- **A folder's first sync no longer waits for the sync window** (reported by
  @factoryhub in [GitHub #163](https://github.com/BRF-Tech/filex/issues/163);
  task #481). With *When to sync* set to *Evenings & nights* or *Nights*, a
  folder added during the day stayed empty on the computer until the window
  opened, and nothing said why. A pair that has never finished a round now
  syncs at once, at any hour, and that round is not stopped when the window
  closes; the window holds the pair from its second round on. A watcher also
  reads the pair list while the window is closed, so a folder added then is
  picked up straight away, and `filex sync run --window` outside the window
  runs the first sync of new pairs and leaves the others
  (`sync: outside the sync window …; folders synced before wait for it`).
- **Browser Back/Forward walk the explorer's folder trail instead of leaving
  the app** (by @mgarmash in
  [PR #169](https://github.com/BRF-Tech/filex/pull/169); GitHub #168,
  task #480). In the hash persistence modes a folder the person opens is now a
  browser history entry, so the browser's own Back and Forward commands move
  between folders, virtual views and the storage picker inside the explorer.
  The first restore, a clamped root, dead-link cleanup, a tab switch and the
  load answering Back/Forward replace the entry they stand on rather than
  adding noise; Home is canonicalised as `#.home`, so the view a session
  started from has an address of its own, and the picker itself is `#/`, so it
  remains distinct from a hashless URL on a remount. The SPA router no longer
  mistakes a one-segment folder hash for a settings-card anchor either.
- **Replacing a file on an SFTP storage with overwrite versioning on
  works** (by @mgarmash in
  [PR #167](https://github.com/BRF-Tech/filex/pull/167); GitHub #166,
  task #477). The copy kept before the overwrite goes to
  `.versions/<node>/`, a folder that does not exist before a file's first
  version; the SFTP driver's copy did not create it, as its upload and move
  already did, so the copy failed with `storage: not found` and the server
  refused the overwrite (HTTP 503) rather than lose the old bytes, whether
  the file was replaced from the web, the desktop app or `filex sync`.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0682---2026-12-12)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.68.2) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.68.2`

## v0.68.1

<span class="filex-release-date">11 December 2026</span>

A patch for the share dialog, by @amr8t (pull request #165). The dialog now says what it used to do without a word: the PIN it prints after a link is made is shown there only once, so save it then (My shares → Copy PIN reads it back on a server with a secret key); turning Link sharing off revokes the link at once, and turning it on makes a new one; and under Request files, revoking an upload link stops it but leaves the files already received in the folder. Nothing else changes, and there is no migration.

## What changed

### Fixed

- **The share dialog says the PIN is shown once, and that turning the link
  switch off revokes the link immediately** (by @amr8t in
  [PR #165](https://github.com/BRF-Tech/filex/pull/165); task #475). The PIN is
  minted with the link and the dialog does not show it again (**My shares** →
  **Copy PIN** reads it back on a server with a secret key), and the switch
  revokes the current link at once; neither was stated, so closing the dialog
  looked like the PIN had been lost. The upload-link list also says that
  revoking a link leaves the files already received in the folder.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0681---2026-12-11)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.68.1) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.68.1`

## v0.68.0

<span class="filex-release-date">11 December 2026</span>

Files On-Demand comes to File Explorer on Windows, and this release fixes two reported security holes. In the desktop app, App settings → Synced folders → Show in File Explorer… turns one storage of your account into a folder that File Explorer shows the way it shows OneDrive: every file and folder on the server listed with its size and date, nothing downloaded until something opens it, Always keep on this device and Free up space working, and changes going both ways, on x64 and arm64 Windows (discussion #106). Fixes: a rooted S3 key's pill is no longer cut beside a long scope, and the API keys row under Connections is as wide as it was before 0.67. Security: a file read over WebDAV or the S3 gateway, a signed address included, now opens in a browser as an inert document, like the preview, so a script someone stored does not run with the session of whoever opens it (GHSA-rm9h-v4h6-g46q); ONLYOFFICE's shared secret is no longer kept in the database in the clear - FILEX_ONLYOFFICE_JWT is read from the environment and never stored, and a secret saved on the card is sealed with FILEX_SECRET_KEY (GHSA-rc63-g4f9-wf9g); both were reported by @rostislavYurievich. Sessions are now kept by their token's digest, and with FILEX_SECRET_KEY the two-factor, OIDC, webhook and SMTP secrets are sealed as well. There is no schema migration; the first start turns the open sessions into digests without signing anybody out, and going back to 0.67 afterwards signs everybody out.

## What changed

### Security

- **A file read over WebDAV or the S3 gateway opens as an inert document in a browser** ([GHSA-rm9h-v4h6-g46q](https://github.com/BRF-Tech/filex/security/advisories/GHSA-rm9h-v4h6-g46q)). Exposure: a script in a stored file ran with the session of a signed-in person who opened its WebDAV, S3 or document-server address, an administrator included. Affected: every release through 0.67.0.
- **ONLYOFFICE's secret is no longer kept in the database in the clear** ([GHSA-rc63-g4f9-wf9g](https://github.com/BRF-Tech/filex/security/advisories/GHSA-rc63-g4f9-wf9g)). Exposure: whoever could read the database or one of its backups held the key that signs ONLYOFFICE's download addresses and save callbacks. Affected: every release with ONLYOFFICE through 0.67.0.
- **Secrets filex keeps in its database are no longer kept there in the clear**. Exposure: whoever could read the database or one of its backups could take over any open session, an administrator's included, and read the two-factor secrets and the credentials of mail, webhooks and tenant sign-in. Affected: every release through 0.67.0.

### Added

- **Files On-Demand in File Explorer (Windows)**
  ([GitHub Discussion #106](https://github.com/BRF-Tech/filex/discussions/106);
  tasks #431, #432, #433). One storage of an account becomes a folder of the
  filex folder that File Explorer shows the way it shows OneDrive: every file
  and folder on the server is listed with its size and date, and nothing is
  downloaded until something opens it. Explorer's *Always keep on this device*
  and *Free up space* work, and so does Windows freeing space by itself
  (Storage Sense) for files that are on the server and not kept. A change made
  in the folder goes to the server (a move is a move, a delete goes to the
  trash), a change on the server appears in the listings, and a folder whose
  share is taken away disappears. *Pause* stops uploads and server changes,
  while a file you open still downloads and *Free up space* still frees it.
  The desktop app turns it on under *App settings → Synced folders → Show in
  File Explorer…*. Removing it, or uninstalling the copy that showed it,
  keeps the files you opened as ordinary files. From a terminal it is a
  preview behind `FILEX_ONDEMAND=1`: `filex sync add --on-demand`, hosted by
  `filex sync run`, with `filex sync on-demand status|unregister`. Each call
  filex makes to the Windows Cloud Files API has a time limit, so a request
  Windows never answers ends with an error instead of hanging. Checked on
  x64 and arm64 Windows runners, end to end, from `filex serve` to File
  Explorer.
  [DESKTOP.md](./DESKTOP.md#files-on-demand-in-file-explorer-windows),
  [SYNC.md](./SYNC.md#files-on-demand-windows).

### Fixed

- **A rooted S3 key's pill is no longer cut beside a long scope** (task
  #463). Under **Connections → S3 → Access keys** the scope and its
  **rooted** pill shrank at one rate, so a scope longer than its column cut
  both - "Media/projects/20... roo..." - in any typeface; the v0.67.0 tag's
  screenshot run on GitHub found it with the shipped example
  `ratings → Media/apps/rating`, set in a wider sans-serif than the published
  pictures. The scope's words now give way first and end in "...", the whole
  scope on hover, and the pill keeps its word, as a name beside its lock chip
  does in the file list.
- **The API keys row under Connections is as wide as it was before 0.67**
  (task #444). Its label box and **Create API key** button borrow the S3
  key form's grid, and 0.67's sixth column for the virtual bucket narrowed
  them by a quarter (the box from about 640 to 490 px at 1440 px). The S3
  form's sixth column is its own now.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0680---2026-12-11), with each security fix in full.

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.68.0) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.68.0`

## v0.67.0

<span class="filex-release-date">9 December 2026</span>

Folders open under a drag, a shared file drags straight to the desktop, and an S3 key can answer to a bucket name of its own. Hold a dragged file or folder over a folder - a row, a card, a crumb of the path above the listing - and it opens after a moment, so one drag takes an item several folders down or back up; files dragged in from the computer open folders too, and the wait (Quickly, After a moment, Slowly or Off) is under User settings → Preferences (discussion #104). On a share link's page in Chrome, Edge or another Chromium browser, a file's Download button and a folder's Download all (ZIP) drag onto the desktop as the file itself; every drop counts against the link's download limit, a spent link fails the drop, and a PIN link drags only once it is open, without the PIN ever being in the dragged address (discussion #112). An S3 access key can answer to a virtual bucket - the one bucket name it then knows - so an application that expects a bucket of its own gets one folder of a shared bucket without learning which bucket it is, thanks to @mgarmash (PR #162, issue #161). The folder chooser behind Move to, Copy to and save-as now draws a folder's color and emblem, as the listing does. Fixes: SFTP, FTPS and NFS refuse a write over the quota in their own words (FTPS 552, NFS Disk quota exceeded) instead of a failure a client retries, deleting a storage removes the records apps kept on its files, and directory sync says when the groups it brings in stay empty. Security: an FTPS reply and the failure of a staged upload no longer carry a storage's own error text - a request id points to the log instead. The upgrade runs one database migration.

## What changed

### Security

- **An FTPS reply no longer carries a storage's own error text**.
- **A staged upload that fails in the background no longer shows the storage's error text**.

### Added

- **An S3 access key can answer to a bucket name of its own** (a *virtual
  bucket*; by @mgarmash in [PR #162](https://github.com/BRF-Tech/filex/pull/162),
  for [GitHub #161](https://github.com/BRF-Tech/filex/issues/161); task #430).
  An application that expects a bucket of its own, say `ratings`, can be
  handed one folder of a shared bucket without knowing it: the key's bucket
  and folder, rooted or not, stay as they were, and the client addresses
  `ratings` path-style or virtual-hosted. While the name is set it is the only
  one the key answers to: the bucket's own name, its storage uid and every
  other bucket are NoSuchBucket, and listings, multipart answers and copy
  sources speak the virtual name throughout. Presigned URLs work unchanged,
  as the name is translated after the signature is verified. Without **Show
  folder as root** the name is a pure rename. The name is chosen beside the
  bucket under **Connections → S3**, the key list shows it with the bucket it
  stands for, and the connection guide writes it into that key's commands. It
  follows S3's bucket-name rule (3 to 63 lowercase letters, digits and
  hyphens, a letter or digit at each end, no dot) so both addressing styles
  reach it, and is never the bucket's own name or shaped like a storage uid;
  anything else is refused as `s3_key_virtual_bucket_invalid`, in the
  reader's language.
  [PROTOCOLS.md](./PROTOCOLS.md#the-one-thing-to-understand-first-credentials),
  the `virtual_bucket` field: [BACKEND.md](./BACKEND.md#getpost-apiauths3-keys-).
- **Folders open while a dragged item is held over them**
  ([GitHub Discussion #104](https://github.com/BRF-Tech/filex/discussions/104);
  task #230). A file or folder dragged over a folder - a row of the list, a
  card of the grid or the gallery, a crumb of the path above the listing -
  opens that folder after a moment, so an item goes several folders down, or
  back up through the path, in one drag; let go and it lands in the folder
  that opened. Files dragged in from the computer open folders the same way
  and are uploaded into the folder they were dropped in, with that folder's
  encryption. A line filling along the folder's edge shows the wait; its
  length - *Quickly*, *After a moment* (the default, 0.8 s), *Slowly* - or
  *Off* is **User settings → Preferences → Open folders while dragging**,
  kept on the account. A folder never opens under its own drag, the folder on
  screen's own crumb never springs, and with reduced motion the line is drawn
  full instead of moving; a screen reader hears which folder opened. Every
  surface that shows the explorer has it: the web app, the desktop app and
  the embeds. In the split pane, rows dragged inside filex open folders too;
  files from the computer open folders in the main view only, the one their
  upload goes to. [FEATURES.md](./FEATURES.md),
  [UPLOADS.md](./UPLOADS.md#folders-that-open-under-a-drag).
- **Drag a file from a share link's page to the desktop**
  ([GitHub Discussion #112](https://github.com/BRF-Tech/filex/discussions/112);
  task #240). On the link's page, a document's **Download** button and a
  folder's **Download all (ZIP)** button drag straight onto the desktop or
  into a folder on the computer, and arrive as the file (the archive as
  `<folder>.zip`), in Chromium-based browsers; Firefox and Safari keep
  dropping the link's address. The files inside a folder are still listed on
  the link's plain page, where they drag as links. Each drop goes through the
  address a click downloads from, so it takes one off the link's download
  limit, and a spent link fails the drop instead of handing out the file. A
  PIN link drags only once it is open, on its unlock cookie: the PIN is never
  in the dragged address, and a drop whose unlock has run out fails (`401`)
  instead of saving the PIN form under the file's name (`drag=1`). The archive
  is asked for as `?zip=wait`; a reverse proxy in front of filex needs a read
  timeout longer than a large folder takes to zip. [SHARING.md](./SHARING.md#dragging-a-file-from-the-links-page-to-the-desktop-067).

### Fixed

- **The folder chooser draws a folder's color and emblem** (task #426,
  following [#157](https://github.com/BRF-Tech/filex/issues/157)). 0.66.0
  drew a folder's appearance in the list, the grid, the gallery, the details
  panel and the command palette, but the rows of the chooser behind **Move
  to**, **Copy to**, a new document's folder, an app's file chooser and
  save-as drew every folder as the default one, so a team that sorts its
  folders by color lost the colors exactly where it decides where things go.
  The rows now take the same tile as the listing behind them, in the web
  app, the desktop app and every embed: the color, the emblem once its
  picture is loaded, and for an encrypted folder its padlock in the folder's
  color. [thumbnails.md → Folder appearance](./thumbnails.md#design-notes-066-folder-appearance).
- **SFTP, FTPS and NFS refuse a write over the quota in their own words**
  (task #429). An account over its quota or its per-file upload limit was
  refused in each protocol's generic failure with the quota package's words:
  FTPS `550 Issue during transfer: quota: exceeded`, NFS `NFS3ERR_IO` (a
  failing disk, which a client retries), SFTP `SSH_FX_FAILURE` "quota:
  exceeded". FTPS now answers `552`, FTP's "exceeded storage allocation"; NFS
  `NFS3ERR_DQUOT` ("Disk quota exceeded") for the quota and `NFS3ERR_FBIG`
  for the per-file limit; SFTP, whose version 3 has no quota status,
  `SSH_FX_FAILURE` with *quota exceeded* or *the file is larger than your
  per-file upload limit*. [QUOTAS.md](./QUOTAS.md#a-quota-and-the-storage-limit).
- **Deleting a storage removes the apps' records on its files** (task #429).
  The records an app keeps on a file (`state_set`) have no link to the
  storage's row, so the catalogue and the grants went with a deleted storage
  and the records stayed behind with nothing to point at. They now go in the
  same transaction, the trash's too
  ([APP-PLUGINS-API.md → Per-file state goes with its file](./APP-PLUGINS-API.md#per-file-state-goes-with-its-file)).
- **Directory sync says when the groups it brings in stay empty** (task
  #429). With `group_attr: off` (`FILEX_LDAP_GROUP_ATTR=off`) and no
  `group_filter`, sync brings the directory's groups in but reads nobody's
  groups, so a role or a folder given to one reaches nobody - and the sync
  report said nothing. The last run on the provider's card now says so, in
  the reader's language (`group_members_unread` in the report;
  [LDAP.md → Groups from the directory](./LDAP.md#groups-from-the-directory)).

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0670---2026-12-09), with each security fix in full.

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.67.0) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.67.0`

## v0.66.0

<span class="filex-release-date">8 December 2026</span>

Folders get colours, new accounts get a quota, and the Helm chart gets every sign-in setting. A folder can now wear a colour and an icon - one of filex's sixteen emblems or an SVG of your own - just for you or for everyone who sees it (issue #157): filex keeps it in its own catalogue, never in the folder, keeps it through a rename or a move, and draws it the same in the list, the grid and the gallery, in the web app, the desktop app and every embed. Choosing one is an app's work, through the new folders:look permission and two new field types for an app's screens. New accounts start with a storage quota (issue #152): one for everyone and one per role, under Admin → Settings → General → New accounts, also filled in on Add user; Unlimited is a choice of its own, and existing accounts keep theirs. An S3 access key limited to a folder can show that folder as its whole bucket, thanks to @mgarmash (PR #156, issue #155), and an object past 5 GiB uploaded through the S3 gateway now lands on an S3 storage, also thanks to @mgarmash (PR #158, issue #159). A file too large for the storage is answered in each protocol's own words - 400 EntityTooLarge on S3, 413 on WebDAV and the web - instead of a fault the client retries for ever, and a long multipart completion keeps its connection alive. The chart's bundled PostgreSQL is ready only once it accepts connections and keeps its password in a Secret, thanks to @factoryhub (PR #153, issue #147), any password character works there and in the full Compose stack (FILEX_DB_PASSWORD), and the chart now passes every OIDC, LDAP and header-proxy setting filex reads, reported by @factoryhub (issue #160). Changed: an LDAP set up from the environment, config.yaml or Helm reads people's groups from memberOf when no attribute is named, as the admin page always did, so groups synced from the directory fill and the roles given to them reach their members - set group_attr to off to keep the old behaviour. An app's records on a file now go where the file goes. Security: a fault of the server's own no longer puts its error text, which could name paths on the server, in the answer - a request id points to the log instead - and the chart's protocolLogin: false is no longer dropped. The upgrade runs three database migrations.

## What changed

### Security

- **A failure of the server's own no longer puts the error's text in the answer**.
- **The Helm chart's `auth.ldap.protocolLogin: false` and `auth.ldap.startTLS: false` were ignored**.

### Added

- **An S3 access key can present its folder as the bucket root** (by
  @mgarmash in [PR #156](https://github.com/BRF-Tech/filex/pull/156), for
  [GitHub #155](https://github.com/BRF-Tech/filex/issues/155); task #423). A
  key confined to a folder still cannot reach outside it; with **Show folder
  as root** the client also addresses objects relative to that folder and
  never sees the prefix in listings, their continuation tokens and markers,
  or multipart answers; copies address both ends relative to the root the
  same way, and the root holds whether the client names the bucket or the
  storage's uid. An application that expects a bucket of its own can
  therefore live one-prefix-per-service inside a shared bucket without
  application changes. The option appears under **Connections → S3** once a
  bucket and a folder are chosen, and the key list marks a rooted key. The
  folder must be a plain path; a key asked for without one is refused as
  `s3_key_chroot_needs_folder`, in the reader's language. The ordinary
  confined key is unchanged: full object keys are required and the prefix is
  only a filter. [PROTOCOLS.md](./PROTOCOLS.md#the-one-thing-to-understand-first-credentials),
  the `chroot` field: [BACKEND.md](./BACKEND.md#getpost-apiauths3-keys-).
- **A storage quota new accounts start with, for everyone and per role**
  ([#152](https://github.com/BRF-Tech/filex/issues/152)). Every new account
  used to start unlimited, and only an administrator, account by account,
  could give it a ceiling. **Admin → Settings → General → New accounts** now
  has a *Starting storage quota*: one value for every new account (*Unlimited*
  by default, or a size in GB) and a value of its own for any role -
  Administrator, Standard user, Viewer or a custom role - which wins. A
  sign-up and a first sign-in through SSO, LDAP, PAM, Windows or the header
  proxy get it at once. On **Users → Add user** the quota field is filled in
  for the role picked and can be changed; an account made through the admin
  API or by a folder invitation without a quota of its own gets the role's.
  Accounts that exist keep the quota they have. *Unlimited* is now a choice of
  its own on a person's page too, instead of "type 0". The value for every new
  account can be seeded with `FILEX_NEW_ACCOUNT_QUOTA` (`10GB`, `512MiB`, a
  byte count, or `unlimited`).
  [QUOTAS.md → The quota a new account starts with](./QUOTAS.md#the-quota-a-new-account-starts-with),
  [CONFIGURATION.md](./CONFIGURATION.md#new-accounts-and-open-registration).
- **The database password can be given apart from the connection string**
  (`FILEX_DB_PASSWORD`, `db.password`; task #425). filex writes it into
  `FILEX_DB_DSN` itself, the way the driver reads it back: percent-encoded in
  a PostgreSQL URL, quoted in a PostgreSQL `key=value` DSN, as it is in a
  MySQL DSN. The password may therefore hold any character, and a deploy file
  that cannot escape a value (Compose pastes a variable as it is) no longer
  has to. When the DSN names a password too, `FILEX_DB_PASSWORD` wins and the
  start logs that it did, without either value. A PostgreSQL URL or a MySQL
  DSN must name its user; SQLite has no password, and the start says it is
  not used.
  [CONFIGURATION.md → The password apart from the DSN](./CONFIGURATION.md#the-password-apart-from-the-dsn).
- **Folder colours and icons** ([GitHub #157](https://github.com/BRF-Tech/filex/issues/157);
  task #424). A folder may carry an appearance: a colour and an icon, one of
  filex's sixteen emblems or an SVG a person gives. filex keeps it in its own
  catalogue (migration 00144, `folder_looks` and `folder_look_icons`) and
  nothing is written to the folder or the storage, so a read-only storage
  takes one too. It follows a rename or a move inside the same storage. Like
  tags there are two: **for me only**, which anybody who sees the folder may
  set and only they see, drawn over **for everyone**, which needs edit
  permission on the folder. Every view draws it the same way, from one
  definition (`lib/folderLook`): the list, the grid and the gallery, with
  folder previews on or off, the folder peek, the details panel and the
  command palette, in the web app, the desktop app and every embed, in light
  and dark. An icon is never put in the page as markup: filex serves it as an
  inert `image/svg+xml` (`nosniff`, a sandboxing CSP) to signed-in people of
  its tenant, and the explorer paints it as a one-colour mask. A person's SVG
  passes a strict allowlist (shapes and paths only, 16 KiB) or is refused
  whole with a code; it is never cleaned.
  Choosing one is an app's work: the new permission **`folders:look`**, the
  host functions `folder_look_get` / `folder_look_set` (`pluginkit.FolderLookGet`,
  `FolderLookSet`, `FolderEmblems`, and the same SVG gate as
  `pkg/pluginkit/folderlook.ValidateSVG`), and two field types for an app's
  screens, `color` (swatches and a HEX box) and `emblem`, drawn by filex's
  field renderer and judged by the server. The app that offers the
  right-click **Folder colour…** is published separately (`filex-folder-colors`).
  [APP-PLUGINS-API.md → Folder appearance](./APP-PLUGINS-API.md#folder-appearance-066-permission-folderslook),
  [thumbnails.md → Folder appearance](./thumbnails.md#design-notes-066-folder-appearance).

### Changed

- **An LDAP set up from the environment or `config.yaml` reads people's
  groups from `memberOf` when no group attribute is named**, as one set up
  on **Admin → Identity providers** always has (reported by @factoryhub in
  [GitHub #160](https://github.com/BRF-Tech/filex/issues/160); task #427).
  Without `FILEX_LDAP_GROUP_ATTR` (`auth.ldap.group_attr`, Helm
  `auth.ldap.groupAttr`) it read groups only for
  `FILEX_LDAP_ALLOWED_GROUPS`, so the groups directory sync brought in stayed
  empty. ⚠ **Upgrading** a Compose, Helm or `config.yaml` install with LDAP
  and no group attribute: from each person's first sign-in or the first
  directory sync after the upgrade, they join the filex groups linked to
  their LDAP groups, the synced groups fill, and the roles and folders given
  to those groups reach them - a group that makes its members administrators
  included. A new account also starts with the custom role whose SSO-group
  target names one of its groups. Look at those groups' roles before
  upgrading. To keep the previous behaviour set `FILEX_LDAP_GROUP_ATTR=off`
  (`group_attr: off`, Helm `groupAttr: off`); `off` reads no group attribute,
  on the Identity providers page too, and `allowed_groups` still reads
  `memberOf` for its own check.
  [LDAP.md → Groups](./LDAP.md#groups).

### Fixed

- **An app's records on a file go with the file, and a new file under an old
  name no longer inherits them** (task #425). The records an app keeps on a
  file (`state_set`: "waiting for your signature", a person's to-do, a
  counter) were keyed by the path the file had when they were written, and
  nothing ever moved them. A renamed or moved file lost them: `state_get`
  found nothing, `state_list` named the path it had left, and a menu row an
  app shows on a key (`applies.state`) was gone. A new file or folder made
  under the old name - after a rename, a move, a delete into the trash or a
  delete for good - answered with the old one's records, and counted as a
  file the app keeps state on, which its jobs may name by path (a lock, a
  notice) without being handed it. Now a rename or a move takes the records
  along on every surface, a move to another storage too; a delete into the
  trash takes them there, the restore brings them back and the purge removes
  them; a delete for good removes them. What older versions left is settled
  in the background after the start, storage by storage: records of items in
  the trash go into the trash with them, and for a record where the catalogue
  has no file the storage is asked - a file or folder stands there (one no
  listing has reached yet): kept; nothing: removed. A storage that does not
  answer is not touched and is asked again at the next start; each storage
  logs what was kept, removed and deferred. A new index (migration 00145)
  finds a file's records across apps
  ([APP-PLUGINS-API.md → Per-file state goes with its file](./APP-PLUGINS-API.md#per-file-state-goes-with-its-file),
  [PLUGIN-KIT.md](./PLUGIN-KIT.md)).
- **The Helm chart passes every LDAP, OIDC and header-proxy setting filex
  reads** (reported by @factoryhub in
  [GitHub #160](https://github.com/BRF-Tech/filex/issues/160); task #427). It
  passed 22 of the 41 `FILEX_LDAP_*`, `FILEX_OIDC_*` and `FILEX_HEADER_*`
  variables, and a value written in the values file for the others never
  reached the pod: an Active Directory install could not set its group
  attribute, `autoCreate`, `allowedGroups`, `syncInterval` or
  `syncGroupFilter` there. `auth.ldap`, `auth.oidc` and `auth.headerProxy`
  now have a key for each. A switch (`autoCreate`, `trustEmail`,
  `syncGroups`...) is written as given, `false` included, and not at all when
  not given, and a test holds the chart to the list filex reads.
  [INSTALLATION.md → Sign-in settings in the chart](./INSTALLATION.md#sign-in-settings-in-the-chart).
- **The groups an LDAP from the environment syncs get their members**
  ([GitHub #160](https://github.com/BRF-Tech/filex/issues/160); task #427).
  Directory sync brought the directory's groups in, but none of their
  members, and nothing said so: a role given to such a group reached nobody.
  See *Changed* above for what the upgrade does.
- **A group's page says how to give the group a role when no custom role
  exists yet** ([GitHub #160](https://github.com/BRF-Tech/filex/issues/160);
  task #427). The Role list then holds only *No role* and *Administrator*,
  which read as "an LDAP group cannot have a role". User and Viewer are the
  built-in levels of a person with no role, never a group's role; the page
  now tells an administrator to create a custom role first, with a link to
  **Roles**. [GROUPS.md → The role](./GROUPS.md#the-role).
- **The Helm chart's bundled PostgreSQL is ready only when it accepts
  connections, and keeps its password in a Secret** (by @factoryhub in
  [PR #153](https://github.com/BRF-Tech/filex/pull/153), for
  [GitHub #147](https://github.com/BRF-Tech/filex/issues/147); task #418).
  Its readiness probe asked `pg_isready` over the Unix socket. While the image
  creates its database, a temporary server listens on that socket alone, so
  the pod counted as ready before anything listened on port 5432 and filex
  met `connection refused`. A startup and a liveness probe now run
  `pg_isready -h 127.0.0.1` and the readiness probe a `SELECT 1` through
  `psql`, both over TCP; the liveness probe allows six misses (a minute), so
  a busy disk does not get the database restarted. The password moves out of
  the pod spec into a Secret of its own, which PostgreSQL reads through
  `POSTGRES_PASSWORD_FILE`. PostgreSQL, Redis and versitygw each take a
  `pullPolicy` value (`IfNotPresent` when unset).
- **A bundled PostgreSQL password with a `/`, `?`, `#`, `%`, space or quote
  no longer leaves filex unable to connect** (task #420). The Helm chart put
  `postgresql.password` into filex's connection string (`FILEX_DB_DSN`) as it
  was. In a URL a `/`, `?` or `#` ends the host part and a `%` starts an
  escape, so with a generated password (`openssl rand -base64` gives `/` and
  `+`) PostgreSQL came up with it and filex could not read its own
  connection string; a `"` or a backslash stopped the install with a YAML
  error. The chart now percent-encodes the password there, and any character
  works ([INSTALLATION.md → Kubernetes (Helm)](./INSTALLATION.md#kubernetes-helm)).
- **The full Compose stack connects with any PostgreSQL password** (task
  #425). `deploy/compose/docker-compose.full.yml` pasted `POSTGRES_PASSWORD`
  into `FILEX_DB_DSN`, which broke on the same characters as the chart did,
  and Compose has no way to escape a value. filex now gets the password in
  `FILEX_DB_PASSWORD` (Added, above) and a DSN without one. The root
  `docker-compose.yml` passes `FILEX_DB_PASSWORD` from `.env` through, and
  the `.env` examples show a PostgreSQL DSN without its password. ⚠ The full
  stack's compose file now needs a filex that reads `FILEX_DB_PASSWORD`
  (this release or later): with an older image pinned, take the compose file
  of that release.
- **The full Compose stack starts filex only once its PostgreSQL accepts
  connections** (task #418). `deploy/compose/docker-compose.full.yml` and the
  `postgres` profile of the root `docker-compose.yml` had the same socket
  health check as the Helm chart, so `depends_on: condition: service_healthy`
  let filex start while PostgreSQL was still creating its database, and filex
  waited for it instead. Both health checks now run
  `pg_isready -h 127.0.0.1` and turn healthy when filex can connect.
- **An object past 5 GiB uploaded through the S3 gateway lands on an S3
  storage** (by @mgarmash in
  [PR #158](https://github.com/BRF-Tech/filex/pull/158),
  [#159](https://github.com/BRF-Tech/filex/issues/159)). A multipart upload
  of any size was accepted part by part, but at completion the assembled
  object went to the backing store as one `PutObject`, which the S3 protocol
  caps at 5 GiB: the store refused it with `EntityTooLarge` after the whole
  upload had been transferred. An object past the ceiling now goes to the
  backing store as a multipart upload of its own, whichever door wrote it.
  [PROTOCOLS.md → Large objects and long completions](./PROTOCOLS.md#large-objects-and-long-completions).
- **A storage's size limit is answered as the client's to change, not as a
  server fault** ([#159](https://github.com/BRF-Tech/filex/issues/159)).
  When the storage refused an object for its size (the backing store's
  `EntityTooLarge`, a WebDAV server's `413`, an FTP server's `552`, an SMB
  share's `STATUS_FILE_TOO_LARGE`, a disk's file-size limit), the S3 gateway
  answered `500 InternalError`, which a client takes for a fault that may
  pass: ClickHouse retried the completion without end and sent the whole
  object again each time. The S3 gateway now answers `400 EntityTooLarge`,
  the web UI `413` and FTPS `552`.
- **A long `CompleteMultipartUpload` keeps its connection alive**
  ([#159](https://github.com/BRF-Tech/filex/issues/159)). Completing a large
  upload writes the object to the storage before the gateway answers, which
  takes minutes, and a proxy with an idle timeout cut the silent connection:
  the client completed again and the write started over. As AWS S3 and MinIO
  do, once the write has run 10 seconds the gateway answers `200` and sends a
  space every 10 seconds until it is done, then the result, or an `<Error>`
  with the code the status would have carried. A completion that finishes
  sooner is answered exactly as before, and a client that hangs up stops the
  write and can complete the upload again. Behind a proxy that buffers
  responses, turn buffering off for the S3 host
  ([PROTOCOLS.md → Large objects and long completions](./PROTOCOLS.md#large-objects-and-long-completions)):
  the nginx examples in [DEPLOYMENT.md](./DEPLOYMENT.md#reverse-proxy) now
  carry `proxy_buffering off;`, and the Traefik example in
  [DOCKER.md](./DOCKER.md) says its `buffering` middleware holds the
  spaces back (task #425).
- **Every door says "this file is larger than the storage takes" in its own
  protocol** (task #425, [#159](https://github.com/BRF-Tech/filex/issues/159)).
  WebDAV answered such a `PUT` with `405 Method Not Allowed`, which Windows
  reads as "uploads are not allowed here", and a `COPY` with `500`; SFTP said
  a bare `failure`; NFS answered `NFS3ERR_IO`, a disk fault; an upload ticket
  answered `503 storage_unavailable` and told the agent to retry later - each
  of which has a client send the whole file again for the same answer. WebDAV
  now answers `413`, SFTP `SSH_FX_FAILURE` with the message *the file is
  larger than this storage takes*, NFS `NFS3ERR_FBIG`. The web UI's `413`
  carries the code `storage_too_large` with a sentence in the reader's
  language, the agent API and MCP `code: STORAGE_TOO_LARGE`, and an upload
  ticket `413 storage_too_large`. A WebDAV `PUT` without a `Content-Length`
  over the owner's quota is now `507`, as one with a length was, instead of
  `405`. The quota's own answers are unchanged; how the two refusals differ,
  and why the S3 gateway answers the quota `413` and the storage limit `400`:
  [QUOTAS.md → A quota and the storage limit](./QUOTAS.md#a-quota-and-the-storage-limit),
  the code: [API-ERRORS.md](./API-ERRORS.md#codes).
- **Two `CompleteMultipartUpload` calls for one upload no longer run
  together** (task #425). Both assembled the same staged parts and wrote the
  object over each other, and the first to finish removed the staging the
  other was still reading. A completion that arrives while
  another of the same upload runs is refused with `409 OperationAborted`, as
  S3 refuses an operation that conflicts with one in progress; after the
  first has finished, a completion answers `404 NoSuchUpload` as before.
  An `AbortMultipartUpload` or an `UploadPart` for the upload is refused the
  same way while its completion runs: the abort removed the parts the
  completion was still reading, and a part sent then was left out of the
  object. A client that hangs up during its completion frees the upload for
  the next one.
- **A variable set in the Helm chart's `extraEnv` that a chart key also sets
  is written once, with `extraEnv`'s value** (task #427). The chart wrote
  both, so the Secret named the variable twice: a strict YAML reader refused
  it, and the others kept either value. Only `gpu.renderDevice` stepped aside
  for `extraEnv`; every variable does now. `extraEnv` was how a setting the
  chart had no key for was passed
  ([INSTALLATION.md → Sign-in settings in the chart](./INSTALLATION.md#sign-in-settings-in-the-chart)).

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0660---2026-12-08), with each security fix in full.

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.66.0) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.66.0`

## v0.65.1

<span class="filex-release-date">7 December 2026</span>

A patch for share links and file requests opened by a browser that cannot run their page (discussion #154). With JavaScript turned off, or with filex behind an authenticating proxy - Cloudflare Access, Authelia, oauth2-proxy - that lets the links' addresses through and keeps the web app's scripts behind its sign-in, a link opened an empty page. filex has always kept plain pages for such a browser, served from the link's own address, but nothing sent anybody to them. Now the page does it itself: a refresh when there is no JavaScript, a small script when the app's scripts do not load. A file downloads, a folder lists its files and a file request shows its upload page with only /s/* and /d/* let through the proxy, and the deployment guide lists the paths the full page needs. A page whose app is up is never moved, the signed-in app is not affected, and there is no migration.

## What changed

### Fixed

- **A share link or a file request opens for a browser that cannot run its
  page** ([GitHub discussion #154](https://github.com/BRF-Tech/filex/discussions/154),
  suggested by @czyzniek; task #421). With JavaScript turned off, or behind an
  authenticating proxy (Cloudflare Access, Authelia, oauth2-proxy) that lets
  `/s/*` and `/d/*` through and keeps the web app's scripts behind its
  sign-in, the link opened an empty page. The plain pages filex keeps for such
  a browser (`?nojs=1`) were there, but nothing sent anybody to them. The page
  now does it itself, with a `<noscript>` refresh when there is no
  JavaScript and a small script when the app's own scripts do not load: a
  file downloads, a folder lists its files and a file request shows its
  upload page, from `/s/` and `/d/` alone. A page whose app is up is never
  moved, and the signed-in app is not affected. The paths the full page needs
  behind such a proxy:
  [DEPLOYMENT.md → Keeping links open behind an authenticating proxy](./DEPLOYMENT.md#keeping-links-open-behind-an-authenticating-proxy),
  and in short in the new [FAQ](./FAQ.md).

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0651---2026-12-07)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.65.1) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.65.1`

## v0.65.0

<span class="filex-release-date">6 December 2026</span>

A key limited to one folder now works over WebDAV, SFTP and FTPS, and is held to that folder there (issue #151). Until now those three refused such a key at sign-in, so a client that should reach one folder - an emulator's save sync, a camera's uploads, a backup tool - needed an account of its own. Now a key of yours made with Limit to one folder is enough: its storage is the only one listed, the folders on the way list nothing but the next step, nothing outside the folder is read or written, and the folder itself is not deleted, moved or renamed. The key never reaches more than its account does. The API keys panel says what the limit holds, and the WebDAV guide's "One client, one folder" says how to set a client up. There is no migration.

## What changed

### Added

- **A key limited to one folder works over WebDAV, SFTP and FTPS, and is held
  to that folder** ([#151](https://github.com/BRF-Tech/filex/issues/151)). A
  token made with **Limit to one folder** was refused at sign-in on all three;
  it now signs in, its storage is the only one listed, the folders on the way
  to its folder list nothing but the next step, nothing outside the folder is
  read or written, and the folder itself is not deleted, moved or renamed. An
  emulator's save sync or a backup tool needs no account of its own any more:
  a key of yours limited to the folder is enough. The key never reaches more
  than its account does. The API keys panel says what the limit holds where it
  is set.
  [WEBDAV.md → One client, one folder](./WEBDAV.md#one-client-one-folder),
  [PROTOCOLS.md](./PROTOCOLS.md#the-one-thing-to-understand-first-credentials).

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0650---2026-12-06)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.65.0) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.65.0`

## v0.64.1

<span class="filex-release-date">6 December 2026</span>

A patch for the SMB storage form (issue #150). Its base path was offered as optional, with help that said to leave it empty for the whole share, but filex never mounts the root of a share, as it never mounts the root of a bucket, and the save refused it with "A storage cannot be the whole of its backend". The field is now required, its help says why, and it points at Mount several folders at once, which lists the folders under the share's root and makes one storage of each folder ticked, with the same credentials. A root field is now required wherever a storage driver or a storage plugin declares one. Nothing changes on save, and there is no migration. The WebDAV guide also says how to keep a client - an emulator's save sync, a backup tool - to one folder: an account of its own, given that folder (issue #151).

## What changed

### Fixed

- **The SMB storage form asks for the base path, and says why**
  ([#150](https://github.com/BRF-Tech/filex/issues/150)). The field was
  marked optional and its help said "Leave empty for the whole share", but a
  storage is never the whole of its backend, a share's root included, as it
  is never a bucket's root: every such save answered "A storage cannot be the
  whole of its backend". The field is now required on the form, its help says
  the share root is never mounted, and that every folder of a share is brought
  in with **Mount several folders at once**, which lists the folders under
  the share's root and makes one storage per folder ticked. The behaviour on
  save is unchanged. A root field is now required wherever a driver
  declares one, a storage plugin's included, since the save refuses it empty
  on every driver.
  [STORAGE.md → SMB](./STORAGE.md#smb).
- **The WebDAV page says how to keep a client to one folder**
  ([#151](https://github.com/BRF-Tech/filex/issues/151)). An emulator's save
  sync or a backup tool that should reach one folder and nothing else gets an
  account of its own with that folder given to it, and is pointed at the
  folder's address; a key limited to a folder is still refused on WebDAV.
  [WEBDAV.md → One client, one folder](./WEBDAV.md#one-client-one-folder).

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0641---2026-12-06)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.64.1) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.64.1`

## v0.64.0

<span class="filex-release-date">4 December 2026</span>

New accounts start somewhere. One setting under Admin → Settings → General gives every account filex opens by itself - at a first sign-in through OIDC, LDAP, PAM, Windows or a header proxy, or through the new sign-up - a role, groups and a storage or folder, and can make each a folder of its own, named after the account's uid and shown to its owner as My folder (discussion #148); an OIDC user's first sign-in no longer lands on an empty page. Open registration puts a Create an account link on the sign-in page: off by default, and when opened, each sign-up waits for an administrator's approval and confirms its address by mail. The public address can now be set on the admin panel and applies at once, so an app store install is no longer stuck with localhost links; a link filex sends to somebody else is never built from a request's Host header. Get short link takes a code of your own when the shortener app allows one. Fixes: filex waits for a database that is still starting instead of exiting (FILEX_DB_WAIT, two minutes by default) and says so when FILEX_DEFAULT_STORAGE_* values are ignored because the database already has storages (issue #147); a drive's size, and a folder's size and date, count only what you can open of them (issue #149). Security: a folder's grants now go with it when filex renames, moves, deletes or purges it, and a new folder made under the old name gets none of them - affected storages with access control on, 0.1.41 through 0.63.0. filex is now built with Go 1.26, with extism's go-sdk from upstream and wazero 1.12.

## What changed

### Security

- **A folder's grants go with it when filex renames, moves, deletes or purges it, and a new folder under the old name gets none of them**. Exposure: the people and groups a renamed, moved, trashed or deleted folder (or file) had been given reached whatever was later created under its old path, at the level they had been given. Affected: storages with access control on, 0.1.41 through 0.63.0.
- **filex is built with Go 1.26**. Exposure: a fix the Go project made to its standard library after Go 1.25 left security support was not in filex's builds. Affected: the images and binaries built since then, through 0.63.0.

### Added

- **New accounts start somewhere, and people can sign up**
  ([GitHub discussion #148](https://github.com/BRF-Tech/filex/discussions/148),
  suggested by @wsw70; task #400). An OIDC account's first sign-in showed
  "Nothing has been shared with you yet", because a new storage is closed to
  everybody but the administrators and nothing gave a newcomer a way in.
  **Admin → Settings → General → New accounts** now says what every account
  filex opens by itself starts with: a role (the built-in User, Viewer or a
  custom role), groups to join, and a storage or a folder at a level, in any
  combination. It is one setting for the whole install and one function
  (`auth.StartNewAccount`) for every way in: the first sign-in through OIDC,
  LDAP, PAM, Windows and the header proxy, and the new sign-up. An account an
  administrator makes on **Admin → Users**, or an invitation, does not get it.
  A role the person's SSO groups name (*Starting role for SSO groups*) still
  wins over the setting's role, and an account a provider makes an
  administrator stays one. What can no longer be given (a deleted group, a
  storage whose access control is off, another tenant's group or storage) is
  left out and the account opens with the rest; a group that makes its
  members administrators, or one a directory sync brought in, cannot be
  chosen (`PUT /api/admin/new-accounts` answers `admin_group` or
  `directory_group`). While a new account would start
  with no storage and a storage has access control on, the card and **Admin
  → Identity providers** warn and link to the setting, and the newcomer's
  empty page says the account has no storage yet
  ([RBAC.md → What a new account starts with](./RBAC.md#what-a-new-account-starts-with)).
- **A folder of its own for every new account**, in the same setting, off by
  default: a storage with per-item access control on and the folder to make
  them in. Every account filex opens by itself gets
  `<storage>/<folder>/<uid>`, held as owner (viewer on a Viewer account). The
  folder is named after the account's uid (new `users.uid`, migration 00141),
  never after its username or address, so a rename, a username taken again or
  an account opened again with the same address can never point it at someone
  else's files; the account is linked to it by the folder's node id, and a
  rename or move made in filex keeps the grant on the folder at the next
  sign-in. It is made once, for an account that can sign in (a sign-up waiting
  for approval gets it at its first sign-in), and a storage that cannot make
  it never fails the sign-in: the audit says why (`auth.home_folder_failed`)
  and a later sign-in tries again. Deleting the account leaves the folder in
  place, shown by its uid once the account is gone. Nobody reads a uid while
  the account exists: the explorer shows the folder to its owner as **My
  folder** (*Klasörüm*) and to anyone else it appears to (an administrator,
  someone it or something in it is shared with) by the owner's name, in
  every view: the rows, the breadcrumb and tabs, the details panel, the
  Location column, the grid's and gallery's parent line and the command
  palette's search hits. Everybody else is told nothing about it. The stored
  name stays the uid (`home_folder` and `home_folders` in
  `GET /api/files/capabilities`), and the setting's summary and warning
  count it ([RBAC.md → A folder of its own](./RBAC.md#a-folder-of-its-own)).
- **Open registration**: a *Create an account* link on the sign-in page,
  **off** by default. Two steps are on by default: an administrator approves
  each sign-up (the account waits, switched off, *Waiting for approval* on
  **Admin → Users**, with a new filter for it), and the address is confirmed
  by a mailed link (`mail.account_verify`, in the language the sign-in page
  was in; 7 days, once). The confirmation is skipped while SMTP is not
  verified, and the card says so. A sign-up is limited per network (five,
  then one every ten minutes), guarded by the bot check as the new `register`
  form, and closed on a multi-tenant install and while password sign-in is
  off. `POST /api/auth/register`, `POST /api/auth/register/verify`,
  `GET`/`PUT /api/admin/new-accounts`, `registration.open` in
  `GET /api/capabilities`; seeds `FILEX_REGISTRATION`,
  `FILEX_REGISTRATION_APPROVAL`, `FILEX_REGISTRATION_VERIFY_EMAIL`,
  `FILEX_NEW_ACCOUNT_ROLE` and their `config.yaml` keys
  ([CONFIGURATION.md](./CONFIGURATION.md#new-accounts-and-open-registration)).
  A sign-in refused for an account waiting for approval now says so
  (`account_pending`) on the password form too, as an unconfirmed sign-up
  does (`email_unconfirmed`).
- **Get short link takes a code of your own**
  ([filex-shortlink#1](https://github.com/BRF-Tech/filex-shortlink/issues/1),
  requested by @jjaard). When the app holding the link-shortener role lets a
  person choose the code, the share dialog (a link and a file request) and
  the dialog **My shares** opens draw a field *Your own code (optional)*
  under the link: type `offer` and **Get short link** answers
  `l.example.com/offer`; leave it empty and the app makes its code as
  before. The field and its state are one core piece (`useShortLinks` +
  `ShortLinkCode`) every surface uses. A refusal (a taken code, one against
  the app's rule) is the app's sentence under the field, and what was typed
  stays. The contract: the app answers `own_code` on the `existing` ask
  (`ShortenOutput.OwnCode`), and filex hands what was typed as
  `ShortenInput.Code`, trimmed and at most 128 bytes (`wire.ShortenMaxCode`;
  a longer one is `400 short_code_too_long` at the door). `GET` and `POST /api/files/short-links` answer `{url, own_code}`, `POST` takes `code`. An
  app that never answers `own_code` is offered no field, and a host before
  0.64.0 never sends `code` and ignores `own_code`, so one app build serves
  both. `plugintest.Harness.Shorten` refuses a call filex never makes (a code
  with `existing`, an untrimmed or overlong one)
  ([APP-PLUGINS-API.md → The link-shortener role](./APP-PLUGINS-API.md#the-link-shortener-role-060),
  [SHARING.md → Short links](./SHARING.md#short-links)).
- **The public address can be set on the admin panel, and a store install
  is no longer stuck with `localhost` links** (task #408). A new card,
  *Admin → Settings → General → Public address*, sets the address every
  share link, file-request link, short link, emailed link and sign-in
  callback is built on. It applies at once, no restart; it is checked first
  (`http`/`https` only, no user name, `?query` or `#fragment`, a path only
  when it is the base path) and every change is audited
  (`public_address.update`). `FILEX_PUBLIC_URL` and `public_url` in
  `config.yaml` still win: the card then shows the address read-only and
  says which of the two sets it. While nothing names it, the card offers the
  address you opened it at (one click saves it, nothing saves it by itself),
  and the "public address is not set" banner on every admin page links
  straight to it. In the meantime a link handed back to the signed-in person
  who asked for it, in the same answer - the share dialog, a file request,
  an upload ticket, the realtime connection, the connection guides - uses
  the address that person reached filex at, so a share link copied from the
  dialog works. Every link sent to somebody else - each emailed link, short
  links, anything an anonymous request or a background job makes - stays on
  the configured address and never on the request's `Host` or forwarded
  headers, which are believed only from a trusted proxy
  ([CONFIGURATION.md → Public URL](./CONFIGURATION.md#public-url),
  [SECURITY.md](https://github.com/BRF-Tech/filex/blob/main/docs/SECURITY.md#the-host-header-never-builds-an-emailed-link)).
  `GET`/`PUT /api/admin/public-address`; the generic settings routes refuse
  the `public_url` row.

### Changed

- **The starting role of an SSO account is given when the account is
  opened**, in `auth.StartNewAccount`, no longer while the sign-in's groups
  are recorded. Nothing changes for a person: it is still given once, at the
  first sign-in, before the linked groups are joined.
- **A bot-check forms list saved before this release does not protect the
  sign-up.** With nothing saved, every form is protected, `register`
  included; a list chosen on **Admin → Bot protection** or in `CAPTCHA_FORMS`
  keeps exactly what it names. Tick *Sign-up* before opening registration
  ([BOT-PROTECTION.md](./BOT-PROTECTION.md#the-forms)).
- **extism go-sdk now comes from upstream `main`, and the in-tree patch is
  gone.** extism/go-sdk#106 keeps an app instance's functions between calls,
  as filex's own patch did (a warm call still allocates about 5.6 KB), and
  it also keeps a call back into the export that is running safe, which the
  patch did not (no filex host function makes one today). wazero moves from
  1.9 to 1.12 with it.
- **Apps built with the SDK need Go 1.26 from their next SDK upgrade.** The
  SDK lives in filex's own module, which now declares `go 1.26.0`: updating
  to it raises the app's `go.mod` to 1.26, and an older Go refuses to build.

### Fixed

- **filex waits for a database that is still starting instead of exiting**
  ([GitHub #147](https://github.com/BRF-Tech/filex/issues/147), reported by
  @factoryhub; task #398). A fresh Helm install with the chart's own
  PostgreSQL started filex while PostgreSQL was still starting: the
  migration failed with `connect: connection refused`, the process exited
  and the pod went into a restart loop until PostgreSQL was up. `filex serve`
  now waits up to `FILEX_DB_WAIT` (`db.wait`, default `2m`, `0` = do not
  wait) while the connection is refused or reset, the host name is not in DNS
  yet, nothing answers in time, PostgreSQL says it is starting up (`57P03`)
  or MySQL that it is shutting down (`1053`), with one log line when it
  starts waiting, one every 30 seconds and one when the database answers. A
  wrong password, a database that does not exist or a rejected TLS handshake
  still stops filex at once with the same message as before; when the time
  runs out, filex exits with the last error. It helps every installation
  that starts filex next to its database (Compose, Portainer, Unraid), and
  the chart needs no init container. SQLite and the CLI commands do not
  wait ([CONFIGURATION.md → Waiting for the database](./CONFIGURATION.md#waiting-for-the-database)).
- **A drive's size is what you can open of it**
  ([GitHub #149](https://github.com/BRF-Tech/filex/issues/149), reported by
  @benjaminstary; task #399). Somebody granted a few folders of an RBAC
  storage saw the whole storage's size on Home's storage card and in the
  storage line under the navigation ("Cloud: 54.9 GB used"), a figure about
  folders they were never shown. `GET /api/files/quota/storages` now answers
  the drive's total only to whoever can open its root (RBAC off, an
  administrator, a grant on the root), and to everybody else the size and
  file count of the folders and files they were granted, each counted once
  however many grants (their own, their groups') reach it. Which parts those
  are follows the rules the listing shows them by, so a drive you can measure
  is still exactly a drive you can open, and only your part of it. On a
  lazily catalogued drive the figure says "at least" when your part is not
  catalogued in full, not merely because the rest of the drive is still
  filling.
- **A folder you cannot open whole shows the size and date of what you can
  open in it** (same report, GitHub #149). On an RBAC storage the explorer
  lists the folders on the way to a grant so you can walk to what you hold;
  such a row carried the folder's whole size and its newest-change date, so
  somebody granted `/Projects/Acme` could read how much is in the rest of
  `/Projects`, and when anything in it last changed, off it. That row now
  carries the size of the folders and files you hold below it, the figure the
  drive card adds up for the whole drive, and the newest date among them, on
  every surface that shows the row: the explorer's folder list (and its folder
  chooser), the explorer's search, `/api/files/search`, Starred, Recent and
  tagged lists, the node list by parent (`?storage=&parent=`) and the AI and
  MCP search (by name and by content). A row with nothing of yours below it (a
  file you starred or opened while you could, and can no longer open) is still
  listed, with no size and no date: the fields are left out, and the explorer
  draws `-` rather than `0 B`. A folder you can open keeps its own figures,
  and nothing changes for whoever can open the storage's root. When your part
  cannot be counted the row likewise carries no size and no date (not `0`, nor
  "at least 0"), and a part with nothing catalogued yet dates nothing: never
  the folder's own total or date. The order and the search narrowing follow
  the figures the rows show: a search's `modified_after` / `modified_before`
  judge such a folder by the date it shows (before, by its own date, so
  whether it came back told whether something you were never shown changed in
  that window), on `/api/files/search`, the explorer's search and the AI and
  MCP search alike; the folder list's `sort=size` and `sort=modified`, and
  Starred and Recent sorted by size or date, which the database ordered by the
  folder's own figures, so a row's place gave away what the row no longer
  printed (those two lists, sorted that way, are now ordered in the server
  from the newest 10,000 entries). Tagged lists only hold what you can open,
  and searches are ranked by relevance, so neither had anything to reorder.
  Each granted folder's figures are one aggregate over the path index and one
  row read, reused for 15 seconds by everybody who holds it, and a grant given
  or taken away counts at the next load.
- **"Last sign-in" moved on a sign-in that was refused.** The password,
  directory and SSO drivers stamped it as soon as the password or the
  identity provider said yes, before filex checked the rest: an account
  switched off or waiting for an administrator, a suspended tenant, a missing
  or wrong second factor. With open registration every sign-up waiting for
  approval showed a fresh sign-in for each attempt it was turned away. The
  stamp is now written once a session is really opened (after a realm
  handoff, on the tenant's address), and the header proxy stamps only an
  account the request may act as. Sign-ins over WebDAV, SFTP and FTPS and API
  keys never touched it and still do not.
- **`FILEX_DEFAULT_STORAGE_*` on a database that already has storages are no
  longer ignored without a word**
  ([GitHub #147](https://github.com/BRF-Tech/filex/issues/147), reported by
  @factoryhub; task #402). Like the first administrator, the default storage
  is a first-boot seed: filex creates it only while the database has no
  storages. A Helm install with `storage.type: s3` and the bundled versitygw
  ran on an S3 storage without the endpoint and the keys the chart passed
  (the log said `s3 endpoint AWS S3 (auto) ... no EC2 IMDS role found`): its
  database was kept from an earlier install, and nothing said that the
  values were skipped. At every start where no storage has the driver and the
  name, location and keys the values give (S3: endpoint, bucket, prefix and
  both keys; local: the path; any other driver every field of its JSON),
  filex now logs one warning, without the values and with
  `database_set_up_at` like the administrator's, saying they were ignored and
  that the storage is changed under Admin → Storages. A restart with the
  values the storage holds says nothing, and a value left empty is not
  compared, so a store package that names no storage stays quiet when it is
  renamed. The chart's `values.yaml`, `values-full.yaml` and install notes,
  and the configuration and installation guides, say it is a first-boot
  seed. [CONFIGURATION.md → Zero-touch seeding](./CONFIGURATION.md#zero-touch-seeding).
- **A link to a card of an admin page shows the card's heading.** Opening
  `/admin/settings#thumb-limits` (from the panel's search, Tools →
  Thumbnail repair, or now the public address banner) put the card 16 px
  under the window's top, which is under the panel's sticky top bar: the
  card's title was hidden. The card now lands 16 px under the bar.
- **The macOS, Microsoft Store and snap packages offer "Open with filex"
  for videos.** These packages declare their file types when they are
  built, from the app store's signed catalog. The store's video player
  (`video` 0.1.0) came after 0.63.0 was built and opens 23 video kinds
  (`.mp4`, `.mkv`, `.mov`, `.webm`, `.avi` and the rest), so those packages
  did not offer filex for them. They now declare 85 kinds instead of 62.
  Windows' installer and Linux learn the kinds from your servers while the
  app runs, and already had them.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0640---2026-12-04), with each security fix in full.

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.64.0) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.64.0`

## v0.63.0

<span class="filex-release-date">2 December 2026</span>

Videos the browser cannot play, played. Apps can now stream media (issue #145): an app's player gets a video as it is, with byte ranges, or converted by the server's ffmpeg while it plays, from any second and without a copy, and the first such app, the Video player (BRF-Tech/filex-video 0.1.0), plays a camera's 4:2:2 10-bit HEVC, ProRes, MXF, AVI or WMV as H.264, on a graphics card when filex finds one. A new guide, GPU installation (for videos), covers the driver for each way to run filex, the Helm chart has a gpu block, and PUID/PGID now keep the render node's group. Where an administrator allows it, an app's viewer opens a shared file right on the share link's page, under every rule of the link; a link with a download limit does not stream. Without any app, a video the browser cannot play now says so and offers the app that can, and uploads and copies between storages say how fast they go and how long is left (issue #144). New storages start with per-item access control on, and a storage open to every account a sign-in provider makes is flagged; existing storages are unchanged. Single sign-on can come back to another app and works inside another app's frame, and an app on another server can connect with one Allow, only back to a trusted return address. draw.io and ONLYOFFICE get an internal address on every surface (issue #143). The admin Trash page lists deleted folders the trash could not empty, with Put back, and a scan puts back files an older version filed under the wrong folder. FILEX_ADMIN_EMAIL and FILEX_ADMIN_PASSWORD set after the first start now get a warning instead of silence (issue #147). Security: ImageMagick runs under filex's own policy, every engine an app is granted stays inside its run folder, and ffmpeg reads a user's file only as a media container - fixes reaching back to 0.1.0 for video thumbnails and to 0.43.0 for apps, so upgrade if your apps are granted engines.

## What changed

### Security

- **ffmpeg reads a user's file as a media container and nothing else**. Exposure: another media file's picture or waveform, shown to whoever sees the upload's thumbnail. Affected: video thumbnails 0.1.0 through 0.62.1 and audio waveforms 0.1.7 through 0.62.1, with an ffmpeg that has the DASH reader (built with libxml2, as the Docker image's and the usual distribution builds are).
- **ImageMagick runs under a restrictive policy and sees only the file it was handed**. Exposure: files read and written outside the run directory by an app granted `engines:imagemagick`; a disguised upload's thumbnail drawn by the SVG renderer, which reads pictures under the server's temporary folder, or by Ghostscript. Affected: apps 0.43.0 through 0.62.1, thumbnails 0.50.0 through 0.62.1.
- **`engine_run` keeps every engine inside its run directory**. Exposure: a program run, files read or written and network addresses reached outside the run directory, by an app granted an engine. Affected: 0.43.0 through 0.62.1.
- **An app is not told the server's paths in a host function's error**. Exposure: where the server keeps a storage, the spool or a temporary file (no file content), told to an installed app. Affected: 0.43.0 through 0.62.1.

### Added

- **Streaming media for apps, and a Video player app that plays what the
  browser cannot: as it is, or converted by the server's ffmpeg while it
  plays** ([#145](https://github.com/BRF-Tech/filex/issues/145)).
  A new permission, `media:stream`, lets an app's screen open a stream
  session on a file it was opened with (`media_stream_open`): `direct` serves
  the file as it is with byte ranges, `transcode` runs ffmpeg with the
  output options the app names and hands its fragmented MP4 to the browser
  as it comes, from any second (`?start=`, a seek is a new request, a
  browser that leaves stops ffmpeg's whole process group). Nothing is copied
  first and nothing is written: ffmpeg reads the file from filex over a
  listener on `127.0.0.1` with a random port, through the storage's ranged
  read, so a 40 GB film streams the way a small one does. The address
  `/_appui/_media/<app>/<token>` carries its own unguessable token (bound to
  the person, the app and the file; never a cookie; kept out of the access
  log) and an interface with `"ui": {"media_stream": true}` gets that one
  path in its `media-src`, nothing else; its frame alone may go full screen
  (`allow="fullscreen; autoplay"` on the frame, `fullscreen=(self)` on the
  page, and the page's `ETag` now covers its `Permissions-Policy` too).
  A person's stream is bound to the sign-in session or API token it was
  opened with, the request's root, the tenant and the encrypted-folder
  rule, all asked again while it plays, and to the file as it was: signed
  out, revoked, or the file rewritten or replaced, the stream ends. The
  address answers no `Access-Control-Allow-Origin: *`, so a page that
  learns one cannot read the file with `fetch()`; it is still the
  credential, and a proxy or CDN that logs paths writes it down
  ([CONFIGURATION.md → Streaming media](./CONFIGURATION.md#streaming-media)).
  `media_capabilities` says what the
  server can do: ffmpeg or not (the slim image has none), the encoders, and
  which of VA-API, Intel QSV and NVENC really work - filex finds the render
  node, adds the flags and runs a half-second trial encode of each once.
  `media_probe` answers ffprobe's view of a file as JSON (codecs, profile,
  pixel format, chroma, bit depth, rotation, field order, HDR transfer,
  sound and subtitle tracks), and `file_read_at` reads one range of an
  input without a handle. An app names output options and filters only,
  each from a fixed list (`mediacmd.CheckArgs`): no input, output, path or
  protocol, and no filter off the list; ffmpeg's error output reaches it
  with the source address scrubbed. Limits, safe on a four-core NAS: two
  conversions at once, one per person, eight sessions per person, five
  minutes idle, four hours at most, and a conversion restarted too often
  (8 times in a row, then once every 4 seconds) is answered `429`
  (`FILEX_MEDIA_*`, `media:` in the config
  file, **Admin → Settings → Plugins → Apps**, `0` conversions = off); a
  change there applies at once, with no restart, to the sessions opened
  after it, and an open session keeps the idle time and the end it was told
  at open. Both
  permissions are read out in plain words at the install review, and an
  update that adds one waits for approval. Hardware transcoding needs the
  driver in an image of your own built on ours, and `/dev/dri` mapped in:
  [INSTALLATION.md → GPU installation (for videos)](./INSTALLATION.md#gpu-installation-for-videos).
  The player is an app's: the **Video player**
  ([BRF-Tech/filex-video](https://github.com/BRF-Tech/filex-video) 0.1.0,
  released with this version) plays camera HEVC and H.264 in 4:2:2 10-bit,
  ProRes, MXF, AVCHD, AVI, WMV and MPEG-2 as H.264 and AAC at 1080p, 720p
  or 480p, tone-maps HDR to SDR, uses the graphics card when there is one,
  and needs filex 0.63.0. Writing a player of your own:
  [APP-PLUGINS-API.md → Streaming media](./APP-PLUGINS-API.md#streaming-media-mediastream-063).
- **Uploads and transfers say how fast they go and how long is left**
  ([#144](https://github.com/BRF-Tech/filex/issues/144)). A row that moves
  bytes - an upload, a copy or a move between two storages - reads
  *12.4 GB / 40 GB · 85 MB/s · ~6 min left*, with the average speed and the
  time it has run on hover; the operations badge and the panel's head say the
  time left for everything running, the files of the same pick that have not
  started included (*File 3 of 5*). The speed is measured over a sliding
  window and smoothed, so an upload that goes 8 MB at a time does not saw up
  and down; its first seconds say *calculating time left…*, and a transfer
  that stops says *stalled* - never "0 B/s" or an endless time. The server's
  own write of an upload into its storage, which was a bare *Saving* for
  minutes, now counts its bytes: `GET /api/files/ops/{id}` carries
  `bytes_done` / `bytes_total` on a running `upload-commit` (an S3 part read
  twice to sign it is counted once), and the row says *Saving · 40% ·
  120 MB/s · ~2 min left*, measured apart from the upload's own speed. The
  admin panel's tray measures with the same rule
  (`packages/core/src/lib/transferRate.ts`). App jobs, whose byte fields are
  their own units, get no speed. One upload is one row: the server's commit
  op no longer shows up a second time beside it (as *App* in the operations
  center, as *Copying* in the admin panel's tray); a commit no row on the
  page follows (another tab's upload, the desktop app's) is drawn as an
  upload being saved, named by its destination (the ops listing's new
  `target_path`), in the same words in both trays
  (`packages/core/src/lib/uploadOps.ts`). A dropped folder tree counts as
  one batch: *File 7 of 40* across all its folders, and its time left counts
  the folders still to come.
  [UPLOADS.md → commit](./UPLOADS.md#commit).
- **A video the browser cannot play says so**
  ([#145](https://github.com/BRF-Tech/filex/issues/145)). A phone's HEVC
  `.mov` or a ProRes file opened in the preview as the browser's own player
  with no picture, or a play button that did nothing. The preview now measures
  it by playing: a decode or format error, metadata with no picture, or a play
  that brings no frame within four seconds. Then it says *This browser cannot
  play this video* and why (the codec, never the size), and offers the
  download and *Open with &lt;app&gt;* for each installed app that opens the file -
  the file menu's own Open with list; with no such app, the download alone.
  The standalone viewer tab, the Space peek (Quick Look) and an app surface's
  preview do the same. A file with sound and no video track (an `.mp4` of
  music) is not called unplayable: it plays as sound, read from the file's
  own header (`packages/core/src/lib/mediaTracks.ts`). A video that could not
  be loaded (a 404, a server error, no connection) says *This video could
  not be loaded* with *Try again*, instead of blaming its format.
  Converting the video is an app's job, not the preview's.
  [FEATURES.md → Viewers & editors](./FEATURES.md#the-explorer).
- **A shared file opens in an app's viewer right on its link page, where the
  administrator allows it** (task #385). Each app with a viewer has a **Share
  links** section with one switch, **Run on share links**, off by default
  and out of the manifest's reach (`GET/PUT /api/admin/app-plugins/{id}/share-links`,
  a signed-in administrator, audited `app_plugin.share_links`). With it on,
  `/s/<token>` opens a file that viewer opens - a video in a player - in the
  same app frame the explorer uses, for whoever holds the link; a folder
  link shows **Open** beside each such file, and the Download button stays.
  On a link the app reads the shared file and plays it, nothing else: its
  interface gets `session.get`, `file.read`, `engine.call` and `ui.title`
  (`session.link` is true), its module runs in a share scope that reaches
  reading, its settings and `media_*` only (`CallContext.link`), the file is
  read-only and told by its place in the link. Every rule of the link holds
  and is asked again while it plays: nothing before the PIN, the expiry,
  the creator's own access, a folder link's members, and a revoke or a new
  PIN ends what is playing at once. A link with a download limit opens the
  file, each read spending one download, but does not stream it
  (`link_capped`; the player offers the download instead), since a stream
  serves the file any number of times over; setting a limit ends what is
  playing, and so does replacing or rewriting the shared file. A link's
  stream sessions belong to the link and the page visit, in a pool of
  their own: one conversion and two module calls at once per link, at most
  4 sessions per link and 32 for every link together, and links together
  never more than half the server's conversions (none on a server that
  runs one). The switch approves what the app's viewers open: an update
  whose viewers open more is off on links until an administrator turns it
  on again, removing the app clears the switch first (and removes nothing
  when it cannot), and an app installed again under the same name starts
  off. [APP-PLUGINS.md → A viewer on share links](./APP-PLUGINS.md#a-viewer-on-share-links-063),
  [SHARING.md → A file opened in an app on the link](./SHARING.md#a-file-opened-in-an-app-on-the-link-063).
- **A graphics card for the video apps, on every install path** (task #392).
  One guide, **GPU installation (for videos)**, says what a GPU is for (a
  4K HEVC 10-bit file converts 4.5 times faster than real time on an Intel
  UHD 770, at real time on four of its cores), which driver a GPU needs and
  how to add it to an install that runs and to a new one: the image built on
  ours (`intel-media-driver onevpl-intel-gpu`, `mesa-va-gallium`) with
  `--device /dev/dri`, Compose (`build:` and `devices:` in a file of its
  own), Helm, the Linux binary (Debian, Ubuntu, Fedora and Arch packages,
  the render group or `SupplementaryGroups=render`), the app stores, NVIDIA
  (the binary with an ffmpeg that has NVENC; not the image), Windows (NVENC
  measured on an RTX 4080) and macOS (not yet), and a table of what each
  failure says. The Helm chart has a **`gpu`** block, off by default:
  `gpu.enabled` asks for Intel's device plugin resource
  (`gpu.intel.com/i915: 1`, or `gpu.resources` for another),
  `gpu.devicePath`, the last resort after the device plugins that need no
  privilege and DRA, mounts `/dev/dri` from the node and runs the pod
  privileged - unless your `securityContext` says `privileged: false`,
  which is kept (the install notes then say the node cannot be opened);
  `gpu.renderDevice` sets `FILEX_MEDIA_RENDER_DEVICE`, and it and
  `gpu.devicePath` take only `/dev/dri` or a path under it, without `..`
  (anything else fails at `helm template`); `gpu.supplementalGroups` adds
  the node's render group. The install notes say whether the GPU is on,
  warn when the image is still the official one, and warn when the pod is
  privileged and runs as root: a code execution flaw in a media engine
  would then be root on the node, and Pod Security Admission's `baseline`
  and `restricted` levels refuse the pod. filex now says in its log, once,
  what its hardware test found (`app-plugins: media: hardware for streams`,
  `preferred=vaapi device=/dev/dri/renderD128 vaapi=available ...`), with the reason for each
  kind that is not available (on Windows and macOS: VA-API and Quick Sync
  work on Linux only). The recipe that was in the configuration guide ended
  with `USER filex`, which turns an image that starts as root into one that
  starts as `filex`, so an install whose `/data` belongs to root could no
  longer write it; it is gone.
  [INSTALLATION.md → GPU installation (for videos)](./INSTALLATION.md#gpu-installation-for-videos).
- **ffmpeg's threads are sized by the processors filex may use, and a
  stream's state says when ffmpeg was killed** (task #385). ffmpeg counts
  the machine's cores, not the container's share: given 4 CPUs on a
  20-core machine, a software decode of a 4K HEVC 4:2:2 10-bit file opened
  20 frame threads, reached 1.19 GB and was killed by a 1280 MiB memory
  limit, which the player read as a dropped connection. A stream's
  transcode and an `engine_run` ffmpeg now get `-threads <n>` before every
  input whose options do not say `-threads`, and `-filter_threads <n>` and
  `-filter_complex_threads <n>` unless the app gives them; `<n>` is Go's
  `GOMAXPROCS` (which follows the container's CPU limit), 1 to 16, and an
  operator lowers it with the `GOMAXPROCS` environment variable; an input
  decoded on the graphics card gets at most 4, since each thread is another
  surface in the card's frame pool (4K 4:2:2 HLG on VA-API: 1166 MB with 16,
  535 MB with 4), and not 1, since a file the card cannot decode falls back
  to the processor. Thumbnails too: a video or audio thumbnail's ffmpeg
  decodes with at most 2 threads (a 4K 4:2:2 10-bit HEVC thumbnail took
  535-588 MB with 16 and was killed next to a stream; about 300-450 MB with
  2), and one video thumbnail runs at a time, a render that waits past its
  time being left to draw later rather than marked failed.
  `media_stream_state` gains `exit_reason` (`MediaStreamState.ExitReason`):
  `killed` when a signal filex did not send ended ffmpeg, `out_of_memory`
  when the memory cgroup counted an out-of-memory kill meanwhile, absent
  for an exit of ffmpeg's own and for filex's own stop
  ([APP-PLUGINS-API.md → What a transcode may say](./APP-PLUGINS-API.md#what-a-transcode-may-say)).
- **Single sign-on that comes back to another app** (task #372).
  `GET /api/auth/oidc/start?return_to=<address>[&silent=1]` ends the sign-in at an
  address outside filex once filex's session is open - at once, without the
  identity provider, when the browser is signed in already - so a portal can
  pass its people through filex on the way to an app that shows filex in a
  frame, and the frame opens signed in. Only origins on the new **trusted
  return addresses** are honoured, compared parsed (scheme, host, port):
  `FILEX_AUTH_RETURN_ORIGINS`, `auth.return_origins`, the **Trusted return
  addresses** card on *Admin → Identity providers* (a save applies at once),
  `auth.returnOrigins` in the Helm chart and the compose files. The address is
  kept on the server with the round's `state` (the callback's query cannot
  move it); `silent=1` asks the provider for no form (`prompt=none`); a round
  that opens no session goes back with `filex_sso=failed`, so a chain never
  stops in filex. A refused address is ignored and audited
  (`auth.return_refused`). [SSO.md → Coming back to another app after SSO](./SSO.md#coming-back-to-another-app-after-sso).
- **SSO inside a frame** (task #371). A sign-in page shown in another app's
  frame (a webmail's sidebar app, a dashboard tile) signs in with SSO in a
  window of its own, since the identity provider's page cannot be framed; the
  window ends on filex's "Signed in" page (`/api/auth/oidc/done`), tells the
  frame and closes, and the frame carries on as after a password sign-in. A
  blocked window is offered as a link to a new tab, and a frame on another
  site that still sees no session (third-party cookies) offers filex in a tab
  of its own. [SSO.md → Signing in inside a frame](./SSO.md#signing-in-inside-a-frame).
- **Connecting an app with Allow** (task #370). An app on another server - a
  webmail plugin, a dashboard - sends the person to filex's sign-in page with
  `connect_state`, `connect_challenge` (PKCE, S256), `redirect_uri`, `name` and
  `scope`; after their sign-in the same page asks **Connect &lt;app&gt; to
  filex?**, **Allow** sends a one-time code to the app's address, and the
  app's server exchanges it at `POST /api/auth/connect/exchange` for
  `{token, email}`. The key is the person's (kind `user`, source `connect`,
  the `access.api` permission), with what the app asked trimmed to what the
  person may hold, labelled with the app's name and host, and revoked on the
  API keys page. Secure by default: an app connects only back to a trusted
  return address (*Admin → Identity providers → Trusted return addresses*),
  and while that list is empty no app connects at all - the page says so
  (`connect_not_enabled`) and asks nothing. The desktop app's deep link needs
  no list. [INTEGRATION.md → Connecting an app with Allow](./INTEGRATION.md#4h-connecting-an-app-with-allow).
- **External services: an internal address for every service, on every
  surface** ([#143](https://github.com/BRF-Tech/filex/issues/143)). The
  draw.io and ONLYOFFICE cards have an **Internal address (filex → service)**
  box right under the URL: the address filex's own requests go to when the
  browser's is another - behind a reverse proxy that ends TLS, the
  container's `http://` address. The URL stays the browser's (the frame,
  `api.js`, the CSP, the capabilities); the health check and *Test now*, and
  for ONLYOFFICE conversions, office thumbnails, the Test's route back and
  saved-document downloads, go to the internal one. The card's server line
  names the address it measured, and *Test now* tests the box's value without
  saving it. The same setting is `internal_url` on `PATCH` and `POST …/test`
  of `/api/admin/external/{name}` (with `internal_url` and `server_url` on
  every row of `GET`) and on the admin MCP tools, `external_services.<service>.internal_url`
  in the config file, `onlyoffice.internalUrl` and `drawio.internalUrl` in the
  Helm chart, and the two variables in the compose files.
  [CONFIGURATION.md → External services](./CONFIGURATION.md#external-services).

**This release has more to it than fits on one page.** Not shown here: Changed and Fixed. It is in [CHANGELOG.md](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0630---2026-12-02), with each security fix in full and every earlier release.

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.63.0) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.63.0`

## v0.62.1

<span class="filex-release-date">28 November 2026</span>

A patch for draw.io and ONLYOFFICE behind a reverse proxy that ends TLS (issue #143), and for the Add user dialog. Each external service had one address, read both by the browser and by filex's own requests, so a setup where the browser opens https://draw.example.com and the filex container reaches http://drawio:8080 could not work: the browser refuses an http frame on an https page, and the proxy's redirect sent filex's own check back to the proxy, where it failed on the certificate. FILEX_DRAWIO_INTERNAL_URL and FILEX_ONLYOFFICE_INTERNAL_URL now give the address filex reaches the service at - the health check and Test, and for ONLYOFFICE the conversions, office thumbnails and the download of a saved document go there - while everything the browser loads keeps the service's URL. Unset, nothing changes, and a check that fails after a redirect now says where the redirect went. In the admin panel, Enter in Add user right after the username was filled in from the address makes the account instead of doing nothing, and the profile dialog's Save no longer stays disabled for a corrected address or username while its check is on the way.

## What changed

### Fixed

- **Add user: Enter right after the username is filled in from the address
  makes the account** (task #311). The form asks the server about the
  address and the username while they are typed, and it asked first with
  the username still empty ("Enter a username."). When the address's
  suggestion then filled the username in, that answer stood under the new
  name until the next check came back, and the form, which sends nothing
  while a box says what is wrong, ignored an Enter pressed in that moment:
  the dialog stayed open and nothing was made. An answer now counts only
  while its box still holds the value it was about. The same in the profile
  dialog, where **Save** stayed disabled for a corrected address or username
  until its check returned.
- **draw.io and ONLYOFFICE work behind a reverse proxy that ends TLS**
  ([#143](https://github.com/BRF-Tech/filex/issues/143)). A service had one
  URL, used both by the browser (the draw.io frame, ONLYOFFICE's `api.js`)
  and by filex's own requests, so a setup where the browser opens
  `https://draw.example.com` and the filex container reaches
  `http://drawio:8080` could not be expressed: an `http://` URL is refused by
  the browser on an `https://` page, and the proxy's redirect to `https://`
  sent filex's check to the proxy, where it failed on its certificate or name.
  `FILEX_DRAWIO_INTERNAL_URL` and `FILEX_ONLYOFFICE_INTERNAL_URL` give the
  address filex reaches the service at: the health check and *Test now*, and
  for ONLYOFFICE the conversions, office thumbnails, the Test's route back and
  the download of a saved document go there, while everything the browser
  loads keeps the service's URL. A saved document or a conversion result the
  Document Server names on its browser-facing address is downloaded from the
  internal one; any other address is still refused. Unset, nothing changes. A
  server check that fails after a redirect now says where the redirect went.
  [CONFIGURATION.md → External services](./CONFIGURATION.md#external-services),
  [ONLYOFFICE.md → When filex needs a different address for the Document Server](./ONLYOFFICE.md#when-filex-needs-a-different-address-for-the-document-server).

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0621---2026-11-28)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.62.1) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.62.1`

## v0.62.0

<span class="filex-release-date">27 November 2026</span>

MCP clients can now connect to filex with OAuth, thanks to @benjaminstary (issue #140, PR #141). A client that takes only a server URL - Confer was the one asked for - is given filex's MCP address and nothing else: it finds filex's authorization server, registers itself and opens a browser on filex's own sign-in, a password, LDAP or whatever identity provider is behind it, so nothing is set up at the provider. The person then sees which app asks, at which address, as which account and for what, and allows it or not. The app gets a key of the person's, listed among their API keys as MCP OAuth with the app's name, that opens the MCP endpoint and nothing else and lasts an hour, with a refresh token that rotates; it never gets more than the person may do, never admin, and removing the key ends the connection. It needs FILEX_PUBLIC_URL set to the HTTPS address people use. On a multi-tenant install every address - the platform's and each tenant's own - is an issuer of its own, and what was issued at one is refused at every other. Under a base path the two discovery documents come before the base: the Helm chart's Ingress routes them, and so do the sub-path samples of the deployment guide. API keys work as before. MCP also answers behind a reverse proxy on the same machine now: with filex on 127.0.0.1 behind Caddy or nginx, every MCP request - with an API key or through OAuth - was refused with 403 (invalid Host header). The upgrade runs one database migration.

## What changed

### Added

- **MCP clients connect with OAuth: the MCP address and a browser sign-in,
  no API key to paste** (task #374; thanks @benjaminstary, #140/#141). A
  client that takes only a server URL (Confer was the one asked for) finds
  filex's authorization server from a `401` on `/api/ai/mcp`, registers
  itself, opens the browser on filex's own sign-in (a password, LDAP, or an
  identity provider such as Pocket ID: nothing changes there), and the
  person sees which app asks, at which address, as which account, for what,
  and where the browser goes back to, before **Allow access**. The client
  gets an hour-long key of the person's, labelled **MCP OAuth: \&lt;client\>**
  among their API keys, that opens `/api/ai/mcp` and nothing else, and a
  refresh token that rotates (an old one coming back revokes the
  connection). Authorization Code with S256 PKCE only, the exact registered
  callback (a loopback one on any port), `read mcp` unless the client asks
  for `write`, `delete` or a `root:` folder - never beyond what the person
  may do, never `admin`; a connection lasts 30 days, and removing its key
  ends it. On a **multi-tenant** install every address is its own issuer:
  the platform's and each tenant's own, and a client, a code or a key made
  at one is refused at every other; a sign-in handed to a tenant's address
  takes the waiting connection along. Discovery (RFC 9728, RFC 8414),
  dynamic registration (RFC 7591), revocation (RFC 7009), resource
  indicators (RFC 8707). The API key way is unchanged. Under a base path
  the discovery documents come before the base (`/.well-known/oauth-*/filex`):
  the Helm chart's Ingress routes them when `basePath` is set, and the
  sub-path samples in DEPLOYMENT.md do.
  [MCP.md → Connecting with OAuth](./MCP.md#connecting-with-oauth-browser-sign-in).

### Fixed

- **MCP works behind a reverse proxy on the same machine** (task #374).
  Caddy or nginx in front of filex on `127.0.0.1` sends every request over a
  loopback connection with the public host name, and the MCP SDK's
  DNS-rebinding guard refused each one with `403 Forbidden: invalid Host header` - after filex had accepted the key - so neither an API key nor an
  OAuth client could use `/api/ai/mcp` there. The guard is off for this
  endpoint: it answers nobody without an API key in a header, which a page
  that rebinds a name to `127.0.0.1` cannot send; a request without one is
  still a `401`.
  [MCP.md → MCP endpoint](./MCP.md#mcp-endpoint-apiaimcp).

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0620---2026-11-27)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.62.0) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.62.0`

## v0.61.3

<span class="filex-release-date">20 November 2026</span>

Security patch for every install that uses file requests (GHSA-rcrp-r83c-g8hv, reported by @rockmelodies). A file request is a blind drop: the people it is sent to put files into its folder and are never shown what is already there. The download page took the same link, though, and served the folder as if it had been shared - it listed every file in it and handed the whole folder out as a ZIP to anyone holding the link, and a PIN on the request did not stop it, since its uploaders are given the PIN. Every release with file requests through 0.61.2 is affected. One rule now decides which links each public address takes: a file request answers only at its upload addresses, a download link only at the download ones, and the other kind gets the 404 of an unknown link. A file request's PIN also answers with the request's own state again, so its upload box keeps its limits and its folder's name. No migration and no setting: updating the server is the whole fix.

## What changed

### Added

- **A document window that freezes, crashes or cannot reach the server now
  says so in the desktop app's log** (task #366). The windows a document
  opens in - the viewer, the "Open with filex" editor and the app store -
  left no trace when the page stopped answering or a request never came
  back, so an editor that took no keystrokes for half an hour could not be
  explained afterwards. Each now writes `[docwin]` lines for the page
  hanging and answering again, its process or a frame inside it ending, a
  load that failed and its console errors (at most ten a minute, repeats
  counted), and `[docreq]` lines for its requests to the account's server
  that fail, answer with an error or wait longer than 15 seconds. No line
  carries a password, a token or a header: credential-looking values are
  written as `*`. [DESKTOP.md → Troubleshooting](./DESKTOP.md#troubleshooting).

### Changed

- **The nightly builds are made on GitHub, from a commit anyone can look
  at** (task #361). Every night the tip of the development branch goes to
  this repository's `nightly` branch as one commit on top of `main`, GitHub's
  full test matrix runs on it, and only a green run builds the nightly image
  (`ghcr.io/brf-tech/filex:nightly`), the desktop packages on
  [filex.sh/nightly](https://filex.sh/nightly/) and both snaps on the Snap
  Store's `edge` channel - all from that commit, which the version names
  (`0.62.0-nightly.<night>+<commit>`) and the image's labels link to its test
  run. [INSTALLATION.md → Nightly builds](./INSTALLATION.md#nightly-builds).

### Security

- **A file request's link no longer opens its folder at the download address**
  ([GHSA-rcrp-r83c-g8hv](https://github.com/BRF-Tech/filex/security/advisories/GHSA-rcrp-r83c-g8hv)).
  A file request (`/d/<token>`) is a blind drop: the people it is sent to put
  files into its folder and are never shown what is already there. The
  download page took the same token at `/s/<token>`, though, and served the
  folder as if it had been shared: it listed every file already in it and
  handed the whole folder out as a ZIP (`?zip=`), to anyone holding the link -
  an uploader it was sent to, or anybody it was forwarded to. A PIN on the
  request did not stop it, since its uploaders are given the PIN. Every
  release with file requests through 0.61.2 is affected. One rule now decides
  which links each public address takes: a file request answers only at `/d/`
  and `/api/public/d/`, and at the download page, a file under a shared
  folder, the embed metadata (`/api/files/share/<token>`) and `/api/public/s/`
  it answers `404` like an unknown token, before its PIN is looked at; a
  download link is refused the same way at a file request's addresses, its
  PIN included. A file request's PIN now answers with the request's own
  state, so its upload box keeps its limits and its folder's name after the
  PIN. [SHARING.md](./SHARING.md#file-requests-upload--file-drop) has it.
  Reported by @rockmelodies.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0613---2026-11-20)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.61.3) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.61.3`

## v0.61.2

<span class="filex-release-date">18 November 2026</span>

A patch for installs with an ONLYOFFICE Document Server, thanks to @trivnvdev-41 (PR #138). filex checks the Document Server's health before it offers the editor, and one slow answer used to hide the editor from everybody for two minutes: the check waited three seconds, once. It now waits up to five seconds, takes a second look after a quick failure such as a refused connection, and a failed check is trusted for 30 seconds instead of two minutes. A server that does not answer at all is not asked twice: it holds up the start of filex and the capabilities answer for one five-second wait, not two.

## What changed

### Changed

- **A server patch is published only once the whole test suite passed on
  it, and is offered to automatic updates at once** (task #361). Until now a
  patch that changed the server alone went out as soon as GitHub had built
  it, with the rest of the test suite still running behind it, and installs
  that update themselves took it only once that suite had passed, usually
  within the hour. Now every release, a server patch too, is tagged only
  after GitHub's full test matrix and the release's dry run passed on its
  commit, and the images it publishes are the ones that dry run built, pulled
  by digest and checked again before the tag: they report the release, serve
  the admin interface and the embeddable explorer, and refuse writes in demo
  mode. [UPDATES.md → What "automatic" actually checks](./UPDATES.md#what-automatic-actually-checks).

### Fixed

- **One slow answer from the Document Server no longer hides ONLYOFFICE for
  minutes** (by @trivnvdev-41 in
  [PR #138](https://github.com/BRF-Tech/filex/pull/138)). The health probe
  behind `/api/capabilities` and the admin page's **Test now** waited 3
  seconds once, and a failed verdict was kept for two minutes for every
  client, so one latency spike took the editor away from everybody. A probe
  now waits up to 5 seconds, asks once more after a quick failure (a refused
  connection or an error status) within those 5 seconds, and a failed verdict
  is kept for 30 seconds. A probe that got no answer is not asked again, so a
  silent service holds the capabilities answer and the server's start no
  longer than one timeout. The probe's detail says `(2 attempts)` when it
  asked twice.
  [BACKEND.md → Test an external service](./BACKEND.md#post-apiadminexternalnametest-).

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0612---2026-11-18)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.61.2) · `ghcr.io/brf-tech/filex:slim-v0.61.2`

## v0.61.1

<span class="filex-release-date">16 November 2026</span>

A patch for SQLite installs that were upgraded across many releases at once. Before 0.38 filex made its operations queue at start, outside the database migrations, and from 0.27 on added a column to it the same way; the migration that took the table over in 0.38 assumed every install had that column. An install whose last start was 0.26.1 or older and that was taken straight to 0.38 or later - a v0.10.0 install upgraded to 0.61.0, for one - kept the table without it, and the operations list answered 500 while the server reported itself healthy. Such an install is now repaired at start: the column is added with its default, the queue's rows are kept, and the log says so in one line. PostgreSQL and MySQL installs were never affected, and the upgrade runs no database migration.

## What changed

### Fixed

- **An install upgraded from 0.26.1 or older lists its operations again**
  (task #356). Before 0.38 filex made its operations queue (`pending_ops`) at
  start, outside the migrations, and 0.27 to 0.37 added its `dest_storage_id`
  column the same way; migration 00036 took the table over assuming every
  install had that column. A SQLite install whose last start was 0.26.1 or
  older and that was upgraded straight to 0.38 or later kept the table
  without it, and every `GET /api/files/ops` answered 500 with
  `no such column: dest_storage_id` while `/healthz` was fine. **Upgrade note:
  v0.10.0-era SQLite installs upgraded to 0.38 or later (0.61.0 included) are
  fixed automatically on start**: the column is added with its default, the
  rows are kept, and the log says so in one INFO line (`db: schema repaired`).
  An install that added the column by hand is left as it is. PostgreSQL and
  MySQL were never affected. The repair is not a migration, so this is a
  patch. A test now takes the schema six releases left (0.1.57 to 0.61.0) to
  this one and compares it with a fresh install's, table, column and index.
  [DATABASES.md → Upgrading an old SQLite install](./DATABASES.md#upgrading-an-old-sqlite-install).

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0611---2026-11-15)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.61.1) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.61.1`

## v0.61.0

<span class="filex-release-date">15 November 2026</span>

A file written into a storage's folder without filex now shows up without waiting for a scan. A new local storage is watched live: the folder somebody opens is read from the disk, catalogued and watched, so a file a download client, another container or the NAS's own share wrote there is listed when its folder is opened; on a network filesystem or a FUSE mount (NFS, SMB, Unraid's /mnt/user) nothing is watched and every opened folder is read from the disk. Existing storages keep their mode, and a local one that polls is offered Switch to live watching in one click; on screen the modes are now Live watching (lazy) and Watch the whole storage (fsnotify). When a storage's disk is on another machine - a NAS share, an SFTP server - filex-watch, a small program with a release line of its own (Linux, Windows and macOS, a service or the ghcr.io/brf-tech/filex-watch image), runs there and reports the folders that change, with a key made on the storage's page that opens nothing else, so the change reaches filex in seconds. The storage form says what a scan interval would cost, measured on the storage's last full scan - how busy it keeps the disk, a longer interval when that is too much, a warning near the memory limit - and a full scan records its peak memory. Extracting a selected 7z, RAR or encrypted ZIP member whose name holds a line break no longer does nothing and says nothing: it is named in the result as skipped, as when the whole archive is extracted. The upgrade runs one database migration.

## What changed

### Added

- **The storage form says what a scan interval would cost, measured on the
  storage's last scan** (task #353). Under **Scan every (minutes)** filex says
  how long the last full scan took, for how many files and folders, and the
  share of the time scans at the typed interval keep the storage busy; from a
  quarter of the time it suggests a rounder, longer interval - *every 5 min,
  about 80% of the time; suggested 50 min* - with a button that puts it in the
  field, and a scan that outlasts the interval is said to scan all the time.
  When the last scan took filex to 80% of the memory it was given (the
  container's limit, else the machine's RAM) it warns that the system would
  stop filex. The server judges it while you type
  (`GET /api/admin/storages/{id}/interval-advice`); any interval still saves.
  Saving a storage answers with the same judgement (`interval_advice`), so an
  agent using the `admin_storages_create` / `_update` MCP tools hears it too.
  A full scan records the most memory the process held while it walked
  (`peak_mem_bytes` on the run, migration 00139; **Peak memory** in the
  storage's run table).
  [STORAGE.md → How long a scan takes](./STORAGE.md#how-long-a-scan-takes-and-the-interval-filex-suggests).
- **Switch to live watching, in one click** (task #351). A `local` storage that
  polls - every one made before this release - is marked in the storage list
  and offered the switch on its page; the click saves the mode alone.
  [STORAGE.md → Which mode a new storage gets](./STORAGE.md#which-mode-a-new-storage-gets).
- **filex-watch: changes made on another machine reach filex in seconds**
  (task #352). A watch only sees what its own machine writes, so a storage whose
  disk is elsewhere - a NAS share mounted over the network, the folder an SFTP
  storage points at - learned of a change made there at its next sync.
  filex-watch is a small program for that machine (Linux, Windows and macOS on
  amd64 and arm64, a systemd unit, a launchd daemon, a Windows service, the
  image `ghcr.io/brf-tech/filex-watch`) that watches the folder and reports the
  folders that change to `POST /api/storages/{id}/watch/events`; filex looks at
  those folders alone - a Live watching storage reconciles each one, any other
  mode rescans its subtree - and a start, a lost connection, a full queue or
  a filex that started again since its last answer asks for one resync of the
  storage. The storage's page has a card for it (not for an object store such as S3, whose driver says there is nothing to watch):
  make a key for a machine (shown once), see what each key's agent last said,
  copy the install commands, revoke a key; the admin MCP tools
  `admin_storages_watch`, `admin_storages_watch_key_create` and
  `admin_storages_watch_key_delete` do the same. The key is an API key of its
  own kind: it opens that storage's change reports and nothing else - no file
  API, no protocol, no admin route - and reports as the administrator who made
  it, as they are now. filex-watch has a release line of its own
  (`filex-watch-v0.1.0`), never GitHub's "latest" release, and neither the
  update check nor the Releases page lists it.
  [docs/FILEX-WATCH.md](./FILEX-WATCH.md).

### Changed

- **A new local storage is watched live instead of scanned every 15 minutes**
  (task #351). A file copied into a storage's folder without filex - over the
  NAS's own share, by a download client, by another container - stayed
  invisible until the next scan, and a folder listed from the disk during the
  first scan looked empty again once it ended. A storage nobody chose a mode
  for now gets its driver's default, decided in one place and read by the
  environment seed every store package uses (CasaOS, Umbrel, Unraid, TrueNAS),
  the admin API, `filex storage add` and the storage form: live watching
  (`sync_mode: lazy`) for `local`, so the opened folder is read from the disk
  and watched, and `poll` for every other driver. The scan interval stays as
  the safety net. Existing storages keep their mode.
  [STORAGE.md → Which mode a new storage gets](./STORAGE.md#which-mode-a-new-storage-gets).
- **On a network filesystem nothing is watched** (task #351). A watch only hears
  what passes through this machine, so on NFS, SMB/CIFS, 9P or a FUSE mount
  (Unraid's `/mnt/user` included) a live-watched storage places none and reads
  every opened folder from the disk; the storage page says so and names
  [filex-watch](./FILEX-WATCH.md), which reports changes from the machine
  the disk is attached to.
  A storage set to **Watch the whole storage** (`fsnotify`) on such a
  filesystem is polled at its own interval instead, the way it already was on
  a driver that is not local: the server logs it once at start and the storage
  page says it is scanned at its interval.
  [LAZY-CATALOGUE.md → Network filesystems](./LAZY-CATALOGUE.md#network-filesystems-no-watch-every-open-from-disk).
- **The sync modes have new names on screen** (task #351): `lazy` is **Live
  watching** (it was *Lazy catalog*) and `fsnotify` is **Watch the whole
  storage** (it was *Live watch*, the name the new default now carries). The
  values in the API and the configuration do not change.

### Fixed

- **On MySQL a scan no longer ends before it began.** A sync run's start
  is kept to the microsecond and its end was written to the whole second, so
  a run that started and ended within one second was stored as ending first.
  The end is now as precise as the start.

- **Selecting an archive member whose name holds a line break no longer does
  nothing.** 7-Zip 25.01 and newer (every version filex accepts, the Docker
  image's included) list a line break in a member's name as `_`, so a 7z, RAR
  or encrypted ZIP showed `line_break.txt` for `line` + line break +
  `break.txt`, and extracting that selection wrote nothing and reported
  nothing. filex now finds the member the listed name stands for, and it is
  skipped with `name_not_allowed` and named in the result, as when the whole
  archive is extracted.
  [ARCHIVES.md → Safety model](./ARCHIVES.md#safety-model).

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0610---2026-11-15)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.61.0) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.61.0`

## v0.60.2

<span class="filex-release-date">12 November 2026</span>

A patch for single sign-on set up in the environment. The OIDC provider filex builds from FILEX_OIDC_* asked the identity provider for openid, profile and email and nothing else, so an identity provider that sends a person's groups only for a scope of its own - VoidAuth, Authentik - never sent them, and the admin mapping, the allowed groups and the SSO-linked groups had nothing to read. FILEX_OIDC_EXTRA_SCOPES (or auth.oidc.extra_scopes in the config file), space- or comma-separated, adds scopes to the three; the Helm chart and the compose files take it too. It is read like the Scopes box of a provider added on the Identity providers page, and a scope named twice is now asked for once in both.

## What changed

### Fixed

- **The OIDC provider the environment defines can ask for more scopes**
  ([#137](https://github.com/BRF-Tech/filex/issues/137)). It asked for
  `openid profile email` and nothing else, so with an environment-only setup an
  identity provider that sends a person's groups only for a scope of its own
  (VoidAuth, Authentik) never sent them, and `FILEX_OIDC_ROLE_CLAIM` had
  nothing to read. `FILEX_OIDC_EXTRA_SCOPES` (or `auth.oidc.extra_scopes`),
  space- or comma-separated, adds scopes to the three; it is read like the
  Scopes box of a provider added on the Identity providers page, and a scope
  named twice is now asked for once in both.
  [SSO.md → Groups behind an extra scope](./SSO.md#groups-behind-an-extra-scope).

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0602---2026-11-12)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.60.2) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.60.2`

## v0.60.1

<span class="filex-release-date">12 November 2026</span>

A patch: the pages of an app's public address are templates, and the per-address limits hold under a flood. What a short link's address answers when it leads nowhere, after too many tries or while it is unavailable - and a page the app answers with, such as a short link's + preview - is now a template an administrator rewrites under Settings → Templates, in the address's branding. The limits of file requests, the bot check, upload tickets, deletion links and share mail stay one step per request however many fresh addresses pour in, and count an IPv6 client per /64. In an app's setup wizard the Actions menu inside the dialog takes its clicks and a host of its own no longer gets the route's prefix, and an app waiting for its setup says so in the reader's language only. A ShareX template for any filex server sits beside the Uploaders page, the test kit for app authors reads a view's placement, and every action the release workflows run is pinned to a full commit.

## What changed

### Added

- **A ShareX template for any filex server.**
  [docs/uploaders/filex.sxcu](https://github.com/BRF-Tech/filex/blob/main/docs/uploaders/filex.sxcu) (also on the docs
  site, beside the Uploaders page) is the custom uploader file filex makes for
  an uploader, with `YOUR-FILEX-HOST` and `fxu_YOUR_KEY` in place of the
  address and the key: import it, fill in the two, and ShareX uploads to
  `/api/uploads`. A test holds it to the server's own file.
  [UPLOADERS.md → ShareX](./UPLOADERS.md#sharex).

### Changed

- **The pages of an app's public address are templates.** What a short
  link's address answers when it leads nowhere, after too many tries and when
  it is unavailable is `page.error` (`error.key` `route_miss`, `route_busy`,
  `route_unavailable`), and a page the app answers with - a short link's `+`
  preview - is the new `page.route`: an administrator edits them under
  *Settings → Templates* like the other public pages, and they wear the
  address's branding. They still load nothing from elsewhere (no logo, inline
  styles only, `default-src 'none'`), so they work on a host of the app's own,
  and each is drawn once per language, kind and tenant and served again for a
  minute, compressed for a browser that takes gzip.
  [TEMPLATES.md → An app's public address](./TEMPLATES.md#an-apps-public-address).

### Fixed

- **A flood of fresh addresses no longer slows down the per-address limits.**
  The limits of file request uploads, the bot check, upload tickets, deletion
  links and share mail swept every address they knew on each new one, so a
  flood from many addresses cost the server the square of its size. Each
  request is now one step, a limit holds at most 200,000 addresses at a time,
  and a count runs over the clock's current window and the one before it: at
  most the limit in any stretch one window long, so an hour's turn is no
  fresh start, and a client that reached the limit waits until the next
  window ends (two windows at most). An IPv6 address is counted per /64, as
  the short-link limiter counts it: keyed by the full address, one host with
  a /64 was as many fresh clients as it liked, past every limit and able to
  fill the 200,000.
- **For app authors: the test kit no longer calls an app's home list a dead
  end.** `plugintest.InspectSurfaceFor(manifest, viewID, surface)` and
  `CheckSurfaceFor` read a screen with its view's placement: a `home`, `page`
  or `inspector` screen with no buttons stays where it is drawn and is not
  warned about, while a `modal` step and the `setup` wizard still are, and a
  view the manifest does not declare is an error. `InspectSurface` and
  `CheckSurface` are unchanged.
  [PLUGIN-KIT.md → What the assertions catch](./PLUGIN-KIT.md#what-the-assertions-catch).
- **An app waiting for its setup says so in the reader's language only.** The
  Apps table's State cell read "Needs setup" followed by the server's English
  "waiting to be set up" in every language; the list no longer sends that
  reason as the app's error.
- **A row's Actions menu inside a dialog can be clicked.** In the setup
  wizard's Addresses step the menu opened under the dialog and the "Add
  address" box took its clicks. Menus, a table's column menu and lists opened
  inside an open dialog are now drawn in that dialog, and Escape closes the
  menu without closing the dialog.
- **A host of its own no longer gets the route's prefix.** Switching an
  address to "A host of its own" kept the default prefix of filex's own
  address, so `l.example.com` became `https://l.example.com/l`. Each kind of
  address now keeps its own prefix, and a host of its own starts with none.

### Security

- **The release runs its third-party actions at fixed commits.** Every action
  the GitHub workflows use is pinned to the full commit its version tag named,
  the tag beside it in a comment, so a moved or hijacked tag cannot change what
  a release or a test run executes. The jobs that read a publishing secret (the
  stores, winget, Homebrew, CircleCI) run in a `release` environment that only
  `main` and `v*` tags may deploy to, and every workflow says at the top what
  its token may do. Nothing was found tampered with; this is a second layer.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0601---2026-11-12)

Snap package: published with v0.60.2 (Snap Store outage).

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.60.1) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.60.1`

## v0.60.0

<span class="filex-release-date">12 November 2026</span>

Uploaders, mail and page templates, and short links through an app. An uploader is a key for one program - ShareX, curl, a phone shortcut, a script - that drops files into one folder and answers each with a public or a private link and a deletion link: Account settings → Uploaders makes one and hands you ShareX's settings file with your address and the key already in it, and the old POST /api/sharex/upload keeps working, deprecated. Every mail filex sends and every page a link opens is now a Liquid template the administrator, or a tenant's administrator, rewrites under Settings → Templates, with a live preview in every language and a test mail; an edited template runs in a WebAssembly sandbox and carries no script, and mails go out as HTML with a plain-text part. A link's pages wear the branding of the tenant it was made in, at any address. Apps can now ask to be set up once in a wizard, keep data of their own beside filex's database (FILEX_APP_DATA_DSN when several replicas share it), answer public addresses of their own, and hold the link-shortener role, which puts Get short link in the share dialog, on file requests, in My shares and on an uploader's answers. The upgrade runs three database migrations.

## What changed

### Added

- **Short links, through an app.** An app can hold the link-shortener role:
  the share dialog, file requests and My shares offer **Get short link**, the
  short address is the one to copy, a mailed link carries it, and an
  uploader can answer each upload with it (**Short link**). The app
  keeps its links; filex answers each visit with a redirect, a page it draws,
  or one "not available" page for every miss, holds a guesser back (20 misses
  in 10 minutes, 100 a day) and keeps a flood off the rest of the server.
  [APP-PLUGINS.md → Short links](./APP-PLUGINS.md#short-links).
- **Setting an app up.** An app can ask to be set up once before it runs: it
  installs as *Needs setup*, and its wizard (its own questions, the addresses
  of its routes, who may use it) opens after the install. **Reconfigure**
  erases what the app keeps and opens the wizard again; removing an app that
  keeps data asks for its name typed back, then erases it.
  [APP-PLUGINS.md → Setting an app up](./APP-PLUGINS.md#setting-an-app-up).
- **For app authors:** public routes (`routes`, answered on warm instances),
  an app's own data (`data_*`, never in filex's database; `FILEX_APP_DATA_DSN`
  for a database shared by replicas), the `setup` block and placement, the
  `link_shortener` role and `pkg/pluginkit/shortcode`.
  [APP-PLUGINS-API.md → Public routes](./APP-PLUGINS-API.md#public-routes-060).
- **Uploaders: a key for one program that drops files into one folder and
  answers with a link.** **Account settings → Uploaders** (web app, admin panel,
  desktop app) makes one: a name, a storage and folder, a **public** link (a
  share link that opens in the browser) or a **private** one (the file in filex,
  behind sign-in and the reader's permission), and a link life that the form
  says the server's ceiling for (`share.max_ttl_days`). The key is shown once,
  with **Download ShareX settings (.sxcu)** - one file ShareX lists under
  images, text and files, built by the server with your address and the key -
  and a `curl` line; curl, PowerShell, phone shortcuts and Flameshot use the
  same request. **New key** replaces a lost one, **Delete** ends it
  ([UPLOADERS.md](./UPLOADERS.md)).
- **`POST /api/uploads`, the upload door.** Multipart `file`, the key as
  `Authorization: Bearer`; answers `{url, deletion_url, thumbnail_url}`, or
  `{error, code}` with `error` written for the person a tool shows it to. The
  key is not an API key: no other route looks it up, the request names no
  folder, and an upload is always a new name - a leaked tool config adds files
  to one folder and does nothing else. Each upload is checked as its owner as
  the account is now (`access.api`, `share.links` for a public link, the
  folder's storage by its id and tenant) and written to the audit log
  (`uploader.upload`). Managing uploaders over the API: `/api/auth/uploaders`.
- **A deletion link for every upload, `/x/{token}`.** Opening it never deletes,
  because link previews in chat apps fetch every URL: it shows a one-language
  page with the file's name and a **Delete** button; the button moves that one file
  to its owner's trash and revokes its public link. One use; it names the
  file, not its path; it outlives the uploader that made it
  (`uploader.file_delete` in the audit log).
- **Mail and page templates: every mail filex sends and every page a link
  opens is HTML and CSS you can rewrite.** **Admin → Settings → Templates**
  lists them: the nine mails and the frame they share, the public pages and
  theirs (the PIN gate, "this link is not available", the waits while a ZIP or
  a download is prepared, the pages for a browser without JavaScript, a
  deletion link's two pages), the public link
  page's frame, and short texts on a share's or a file request's page (a
  title, an introduction, a footer line). Each is written in
  [Liquid](https://shopify.github.io/liquid/) in filex's code editor (the
  file preview's Monaco: colours, line numbers, the line the engine refused
  marked), with its variables listed, a live preview in every language the
  server speaks and a test mail to your own address. The install's administrator edits the install's; on a
  multi-tenant install a tenant's administrator edits their own tenant's;
  **Back to the default** removes an edit. Colours, logo, name and footer
  still come from Branding, and every template wears them. An edited template
  runs in a WebAssembly sandbox with ceilings on time, memory and output,
  includes nothing but filex's own pieces, and is sanitized: no script, event
  handler or `javascript:` address reaches a mail or a page, and the public
  pages carry a nonce-based Content-Security-Policy. A template that fails
  when it is used is replaced by filex's own for that mail or page, and the
  editor shows the error ([TEMPLATES.md](./TEMPLATES.md); API
  `/api/admin/templates`).

### Changed

- **Apps answer with far less work per call.** filex's copy of the extism SDK
  (`backend/third_party/extism-go-sdk`, one patch, its `FILEX.md` says what
  and why) keeps the functions an app instance calls instead of building them
  again on every call: a warm call of an app's public route allocates 5.7 KB
  instead of 262 KB. Every app call (actions, screens, thumbnails, routes)
  goes through it.
- **Mails are HTML with a plain-text part.** Every mail - a share, a file
  request, access given, a new account, a notification and the digest, the
  SMTP test, the cloud sign-up code, an app's mail - is sent as
  `multipart/alternative`: its template's HTML, in the branding's colours and
  logo, and a plain-text part made from it (or written by the administrator).
  Until now every mail was plain text. The sentences are the language packs'
  as before.
- **A link's pages wear the templates and branding of the tenant the link was
  made in.** On a multi-tenant install a link's pages - the public link page
  (its title, icon, logo, name and colours, asked from the new
  `GET /api/public/{s,d}/{token}/branding`), and the server-drawn ones: its
  PIN gate, a folder or an upload page without JavaScript, the ZIP wait, a
  deletion link's pages - used the branding of the address they were opened
  at; they now use the link's tenant's, at any address. A page that belongs
  to no link, and every "this link is not available" page, still uses the
  address's, so it says nothing about whose link a token was. A mail uses the
  tenant of the link it carries, else the addressee's, else the sender's
  ([TEMPLATES.md](./TEMPLATES.md#who-edits-which-templates)).
- **Go dependencies.** Added `github.com/osteele/liquid` v1.9.2 (the template
  language) and `github.com/andybalholm/cascadia` v1.3.5 (CSS selectors, to
  move a mail's stylesheet into its elements). Moved with them:
  `github.com/spf13/cobra` 1.8.1 → 1.10.2, `github.com/spf13/pflag` 1.0.5 →
  1.0.10, `github.com/fatih/color` 1.17.0 → 1.18.0 and
  `github.com/mattn/go-colorable` 0.1.13 → 0.1.14 - the CLI's command line
  and colours. Its help and its errors read exactly as before; `filex completion` now prints cobra 1.10's scripts, which complete the same
  commands and flags (bash handles the active help itself, and the PowerShell
  script also works in Constrained Language Mode). Install the completion
  script again after updating if you saved it to a file.
- **For the maintainers: the release train's merge queue checks a merge
  before `main` moves to it.** `pnpm merge-queue` makes each merge in a
  worktree of its own (`.claude/worktrees/merge-queue`), builds there the
  workspace packages its `--check` commands import (`packages/core` and the
  ones it imports, from that merge's own source, or proves their dist is
  built from it), runs every check there, and fast-forwards `main` only to a
  green merge. A red check used to stay on `main` as a merge commit, and a
  web check read whatever `packages/core/dist` the checkout held
  ([CONTRIBUTING.md → The merge queue](./CONTRIBUTING.md#the-merge-queue-pnpm-merge-queue---queue-file)).

### Deprecated

- **`POST /api/sharex/upload` is deprecated and is removed in the next major
  release.** It keeps working exactly as before - an API key with `write`, the
  `folder` field, the `{"url": …}` answer - and now also answers a
  `Deprecation: true` header. Its file events and webhooks keep
  `origin: "sharex"` until it is removed, so a webhook consumer reading the old
  path sees no change; uploads through the new door carry `origin: "uploader"`.
  Moving: make an uploader, import its `.sxcu`, delete the API key you made
  for ShareX ([UPLOADERS.md](./UPLOADERS.md#moving-from-the-sharex-endpoint)).

### Removed

- **The hand-edited ShareX configs in `docs/sharex/`.** They needed the host
  and an API key typed into three files; an uploader's settings file is made
  for you with both in it. `docs/SHAREX.md` points to Uploaders.

[Full changelog entry](https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md#0600---2026-11-11)

- **Documentation** - &lt;https://docs.filex.sh>
- **Report a bug** - &lt;https://github.com/BRF-Tech/filex/issues>
- **Full changelog** - &lt;https://github.com/BRF-Tech/filex/blob/main/CHANGELOG.md>
- **Every release** - &lt;https://github.com/BRF-Tech/filex/releases>

[Downloads and checksums](https://github.com/BRF-Tech/filex/releases/tag/v0.60.0) · desktop packages included · `ghcr.io/brf-tech/filex:slim-v0.60.0`

## Earlier releases

The 153 releases before v0.60.0, in brief. Full notes are on GitHub.

| Version | Date | What changed |
|---|---|---|
| [v0.59.1](https://github.com/BRF-Tech/filex/releases/tag/v0.59.1) | 9 November 2026 | Reviewing an app update no longer waits for the whole app to download. The permission review of an app from a repository or an address - an install, an update, a store link, a plugin request - downloaded the module, the interface… |
| [v0.59.0](https://github.com/BRF-Tech/filex/releases/tag/v0.59.0) | 6 November 2026 | The certificate check is now each connection's own: every S3, WebDAV and FTPS storage and every replication target has its own Skip certificate verification switch in its advanced settings, so a NAS with a self-signed certificate… |
| [v0.58.2](https://github.com/BRF-Tech/filex/releases/tag/v0.58.2) | 6 November 2026 | A file on a mount inside a local storage can now be deleted. The trash lives at the storage root, so a delete from an rclone mount, an NFS share or a second disk under that root was a rename across filesystems, which the… |
| [v0.58.1](https://github.com/BRF-Tech/filex/releases/tag/v0.58.1) | 5 November 2026 | Mail now goes out through servers that take AUTH LOGIN and not AUTH PLAIN. filex logged in with PLAIN whatever the server offered, so such a server answered 504 and no mail left. |
| [v0.58.0](https://github.com/BRF-Tech/filex/releases/tag/v0.58.0) | 3 November 2026 | The forms anybody can post can now ask for a bot check: the sign-in, a demo's one-click sign-in, the PIN of a protected link and the upload into a file request, each on or off by itself on the new Admin, Bot protection page, with… |
| [v0.57.7](https://github.com/BRF-Tech/filex/releases/tag/v0.57.7) | 30 October 2026 | A tall picture can now be read in the image viewer, thanks to @chengjie (PR #131). An image still opens fitted to the window, where a long scan or screenshot is a narrow strip; two new buttons beside the zoom controls change that. |
| [v0.57.6](https://github.com/BRF-Tech/filex/releases/tag/v0.57.6) | 26 October 2026 | Three fixes, two of them by @chengjie. A folder shared with a group shows the group in the details panel's people list, by its name, instead of "#undefined" with a question mark (PR #129, by @chengjie). |
| [v0.57.5](https://github.com/BRF-Tech/filex/releases/tag/v0.57.5) | 21 October 2026 | Two fixes reported by @chengjie. An upload from Safari no longer stops for good after its first chunk: Safari could get the server's whole answer to a chunk sent straight from a file on disk and still never finish the request… |
| [v0.57.4](https://github.com/BRF-Tech/filex/releases/tag/v0.57.4) | 20 October 2026 | The built-in viewer shows a PDF in Chrome again. Since 0.48.0 filex's pages name the frames they may show of filex by path, and Chrome checks a PDF in the viewer against that list, so it showed the "could not show" fallback… |
| [v0.57.3](https://github.com/BRF-Tech/filex/releases/tag/v0.57.3) | 19 October 2026 | A PDF or an office file can no longer take the server down while its text is read for search. |
| [v0.57.2](https://github.com/BRF-Tech/filex/releases/tag/v0.57.2) | 19 October 2026 | Security patch: a file request's total cap now holds when uploads overlap. Uploads sent at the same time all passed the max_uploads check, so a link capped at one file took fifteen (GHSA-4pc6-66f4-q2x4); a submission's files are… |
| [v0.57.1](https://github.com/BRF-Tech/filex/releases/tag/v0.57.1) | 17 October 2026 | A decimal typed into a CSV in ONLYOFFICE keeps the file's comma: in the Turkish or the German editor a number like 4,5 typed into a semicolon file no longer goes back to the file as 4.5 (or 1,1 as 1.1000000000000001), wherever… |
| [v0.57.0](https://github.com/BRF-Tech/filex/releases/tag/v0.57.0) | 17 October 2026 | Office documents no longer need a Document Server: the Office editor app (0.4.0 or later) edits Word, Excel and PowerPoint in the browser and, on the server, converts them and draws their thumbnails with ONLYOFFICE's own… |
| [v0.56.3](https://github.com/BRF-Tech/filex/releases/tag/v0.56.3) | 13 October 2026 | df, Explorer and Mountain Duck show the real disk instead of a made-up 1 PB: every surface that is asked how much room there is - SFTP, FTPS, NFS, WebDAV and filex mount - gives the same answer, the storage's own disk (or the… |
| [v0.56.2](https://github.com/BRF-Tech/filex/releases/tag/v0.56.2) | 12 October 2026 | Video, audio and PDF thumbnails read a file on a local storage in place instead of copying it whole to the temp directory first, so a folder of films no longer fills /tmp, and the copies a killed process left behind are removed… |
| [v0.56.1](https://github.com/BRF-Tech/filex/releases/tag/v0.56.1) | 12 October 2026 | Every table in the product lays each row out under its name when its pane is too narrow to be a table - the details panel, the explorer on a phone or in a narrow pane, an admin page on a phone - instead of cutting the values to… |
| [v0.56.0](https://github.com/BRF-Tech/filex/releases/tag/v0.56.0) | 11 October 2026 | Apps can edit a file of an end-to-end encrypted folder, or of a vault: the browser decrypts it for an app the person allowed, seals what the app keeps while it edits and encrypts what it saves before it leaves the browser, so the… |
| [v0.55.0](https://github.com/BRF-Tech/filex/releases/tag/v0.55.0) | 9 October 2026 | An app store lists storage plugins beside apps: the same link and review, every build pinned and signed by the store, the plugin checked by the store's validator before it is listed, and a paid one held while its license does not… |
| [v0.54.0](https://github.com/BRF-Tech/filex/releases/tag/v0.54.0) | 8 October 2026 | The server does the server's work: the rules, numbers and sentences the web app, the desktop app and the packages used to keep copies of now come from the server, so every surface says the same thing in the reader's language, and… |
| [v0.53.0](https://github.com/BRF-Tech/filex/releases/tag/v0.53.0) | 7 October 2026 | Replication finally copies: a storage linked to a replication target now writes its files there, each storage into a folder of its own, and an existing one gets its first full copy on its own (before 0.53 it never copied… |
| [v0.52.0](https://github.com/BRF-Tech/filex/releases/tag/v0.52.0) | 5 October 2026 | LDAP and Active Directory groups reach filex: a filex group can name directory groups and follows them at every sign-in, a directory sync opens accounts, brings the directory's groups in and can switch off people the directory no… |
| [v0.51.0](https://github.com/BRF-Tech/filex/releases/tag/v0.51.0) | 4 October 2026 | Who may encrypt is now an organisation's decision, contributed by @berkbasarir (#83): the tenant policy (Off, Administrators only, Permitted, or Approval), a new files.encrypt permission and, on multi-tenant installs, a ceiling… |
| [v0.50.0](https://github.com/BRF-Tech/filex/releases/tag/v0.50.0) | 3 October 2026 | Office documents open, convert and get their thumbnails through the connected ONLYOFFICE Document Server: LibreOffice is gone from every image and from filex, and the Test on the ONLYOFFICE card now downloads the way a document… |
| [v0.49.0](https://github.com/BRF-Tech/filex/releases/tag/v0.49.0) | 29 September 2026 | Roles and per-person permissions, contributed by @manjotsc (#75): 28 named permissions, one role per person built from them, per-person exceptions on top, and refusals that name the permission and the role in the reader's… |
| [v0.48.1](https://github.com/BRF-Tech/filex/releases/tag/v0.48.1) | 28 September 2026 | Apps can bring an interface of their own - HTML and JavaScript filex serves from the approved package into a sandboxed frame, opened as the viewer of a file type, as a kind of file in New document, or handing you a file to keep -… |
| [v0.47.0](https://github.com/BRF-Tech/filex/releases/tag/v0.47.0) | 26 September 2026 | filex runs under a sub-path behind a reverse proxy (a FILEX_PUBLIC_URL with a path works across the web app, WebDAV, S3, the desktop app, the CLI and Helm), apps keep themselves up to date within the filex version range they… |
| [v0.46.1](https://github.com/BRF-Tech/filex/releases/tag/v0.46.1) | 26 September 2026 | version as the release followed by the full commit hash and the build time, |
| [v0.46.0](https://github.com/BRF-Tech/filex/releases/tag/v0.46.0) | 26 September 2026 | storage row, or use its menu (right click, a long press, or Shift+F10): |
| [v0.45.1](https://github.com/BRF-Tech/filex/releases/tag/v0.45.1) | 25 September 2026 | 0.45.0 as it was meant to ship. **v0.45.0 was tagged but never published**: |
| [v0.44.2](https://github.com/BRF-Tech/filex/releases/tag/v0.44.2) | 25 September 2026 | The release 0.44.0 was meant to be, and the one to install the desktop app from, including through Homebrew, winget and Snap. |
| [v0.44.1](https://github.com/BRF-Tech/filex/releases/tag/v0.44.1) | 25 September 2026 | Tagged, but it stopped at the same winget step as 0.44.0; its container images, npm packages and CLI binaries were published. |
| [v0.44.0](https://github.com/BRF-Tech/filex/releases/tag/v0.44.0) | 25 September 2026 | Big local storages open at once: the new lazy catalogue lists a folder straight from disk and catalogues it behind the listing, with a throttled pass that fills in the rest (or only the folders people visit). |
| [v0.43.2](https://github.com/BRF-Tech/filex/releases/tag/v0.43.2) | 24 September 2026 | The release that 0.43.1 was meant to be: container images for everything in 0.43.0 (whose images never published), the storage-credential scrub, Berk Başarır's per-tile thumbnail rendering and a desktop sign-in fix for servers… |
| [v0.43.0](https://github.com/BRF-Tech/filex/releases/tag/v0.43.0) | 24 September 2026 | Apps. filex gains a second kind of plugin: a sandboxed WebAssembly app that adds actions to the file menu, screens filex draws for it, and public pages for people without an account - installed from a GitHub repository, a file or… |
| [v0.42.2](https://github.com/BRF-Tech/filex/releases/tag/v0.42.2) | 19 September 2026 | A fix release for the issue 32 follow-up and three things that were wrong on screen. The context menu is now the same on Recent, Starred, Shared with me, tag views, the Home cards and the Recently-opened tray as in a folder -… |
| [v0.42.1](https://github.com/BRF-Tech/filex/releases/tag/v0.42.1) | 19 September 2026 | A fix release for four reports on 0.42.0. A bucket with several top-level folders is one form now, not one per folder: Storages → Add lists the folders under the root you typed and creates one storage per ticked folder with the… |
| [v0.42.0](https://github.com/BRF-Tech/filex/releases/tag/v0.42.0) | 16 September 2026 | gesture is now the classic desktop file-manager one - a single click selects a |
| [v0.41.4](https://github.com/BRF-Tech/filex/releases/tag/v0.41.4) | 15 September 2026 | A fix release that carries 0.41.3, whose release build never finished. Only the checkbox selects now, and any other click or tap on a file or folder opens it - beside the name, on the size and date cells, with a selection, with… |
| [v0.41.2](https://github.com/BRF-Tech/filex/releases/tag/v0.41.2) | 15 September 2026 | A fix release for four reports on 0.41.1. A press on a file or folder name now opens it on every device - a tap on a phone, a click on a desktop - even while something is selected; the checkbox selects, and a right click or a… |
| [v0.41.1](https://github.com/BRF-Tech/filex/releases/tag/v0.41.1) | 14 September 2026 | A fix release for three reports and the rough edges left after 0.41.0. Moving a file larger than 8 MiB onto an S3 storage served over plain http (Garage or MinIO on a container network) works again (#27). |
| [v0.41.0](https://github.com/BRF-Tech/filex/releases/tag/v0.41.0) | 14 September 2026 | The explorer has one face now, on every surface. It is rebuilt around the end-user shell a contributor designed on top of filex (#14): a top bar with one search field and + New, a panel with Home, Shared with me, Recent, Starred… |
| [v0.39.1](https://github.com/BRF-Tech/filex/releases/tag/v0.39.1) | 12 September 2026 | The quick-look key legend is a small pill again. Pressing Space over a file opens the preview with a legend at the bottom edge; in the web UI it was drawn as a giant rounded shape across the whole window, on top of the file being… |
| [v0.39.0](https://github.com/BRF-Tech/filex/releases/tag/v0.39.0) | 12 September 2026 | Two things a storage was missing. First, an address that does not move: a storage's name is the first path segment on WebDAV, SFTP, NFS and the S3-compatible API, so renaming one silently re-addressed it and every mount written… |
| [v0.38.2](https://github.com/BRF-Tech/filex/releases/tag/v0.38.2) | 12 September 2026 | Editing a storage now takes effect on the running process. Creating one started its syncer and deleting one stopped it, but editing one did neither: the row was written and the save reported as successful while the syncer and… |
| [v0.38.1](https://github.com/BRF-Tech/filex/releases/tag/v0.38.1) | 11 September 2026 | Renaming a folder no longer puts its contents in the trash. The rename moved one row and left every file and subfolder pointing at the old path, so the next sync tombstoned them and then collided with itself once per file; a… |
| [v0.38.0](https://github.com/BRF-Tech/filex/releases/tag/v0.38.0) | 11 September 2026 | The release where PostgreSQL and MySQL started actually working. Both were listed as supported and neither had ever been run against a test: `binary` is a reserved word on both engines, one MySQL migration had never been written,… |
| [v0.37.0](https://github.com/BRF-Tech/filex/releases/tag/v0.37.0) | 7 September 2026 | A release about checks that were narrower than they looked. The External Services Test button probed only from the filex server, so a container-internal address answered it happily while the browser that has to load the editor… |
| [v0.36.0](https://github.com/BRF-Tech/filex/releases/tag/v0.36.0) | 7 September 2026 | The release that came out of looking at filex the way a stranger arriving from a link would. |
| [v0.35.0](https://github.com/BRF-Tech/filex/releases/tag/v0.35.0) | 7 September 2026 | A security release. On a multi-tenant install the tenant boundary was enforced on the routes that list rows and assumed on the routes that name one: an administrator of any tenant, pointed at another tenant's ids, reached fifteen… |
| [v0.34.2](https://github.com/BRF-Tech/filex/releases/tag/v0.34.2) | 6 September 2026 | Two things that only ever bit installs nobody had configured by hand. filex guesses http://localhost:5212 as its own address when FILEX_PUBLIC_URL is unset, and the realtime ticket handed that guess to the browser as fact -- so… |
| [v0.34.1](https://github.com/BRF-Tech/filex/releases/tag/v0.34.1) | 6 September 2026 | A patch for two things v0.34.0 shipped over. A user who had chosen Turkish saw an English admin panel on any second device: the language stored on the account was written by Profile and never read, so it only ever worked in the… |
| [v0.34.0](https://github.com/BRF-Tech/filex/releases/tag/v0.34.0) | 6 September 2026 | The release where writes stopped being silent. Half of filex's write surfaces - WebDAV, SFTP, FTPS, NFS, the S3 gateway, the AI/MCP API, the archive extractor, the async copy worker and the built-in editor - put a file on the… |
| [v0.33.0](https://github.com/BRF-Tech/filex/releases/tag/v0.33.0) | 5 September 2026 | A release of things that were quietly wrong. A large upload to an S3 endpoint served over plain HTTP died inside the client and the storage sync then moved the file to the trash - reported from the outside, and worth knowing why… |
| [v0.32.0](https://github.com/BRF-Tech/filex/releases/tag/v0.32.0) | 5 September 2026 | The explorer gained a third shape. `uiProfile: 'drive'` lays it out the way someone arriving from Google Drive expects - one **+ New** menu, a single search field across the header with the command palette behind it, Type /… |
| [v0.31.0](https://github.com/BRF-Tech/filex/releases/tag/v0.31.0) | 5 September 2026 | Forgetting the password on an encrypted folder no longer means losing the files. Creating one now shows a recovery key once - filex never stores it, and it opens the folder without the password. |
| [v0.30.1](https://github.com/BRF-Tech/filex/releases/tag/v0.30.1) | 4 September 2026 | A one-line patch. Opening Recent, Starred, Shared or Trash put the raw internal name of the view in the tab - `.shared` instead of Shared. |
| [v0.30.0](https://github.com/BRF-Tech/filex/releases/tag/v0.30.0) | 4 September 2026 | The explorer grew a collapsible navigation panel: Recent, Starred, Shared with me, tags and Trash on the left, with Upload as the primary action. |
| [v0.29.0](https://github.com/BRF-Tech/filex/releases/tag/v0.29.0) | 4 September 2026 | Open an Office document that lives on your own computer in the editor your filex server already runs: the desktop app registers for the usual extensions, so a machine with no Word or Excel installed can still edit one. |
| [v0.28.0](https://github.com/BRF-Tech/filex/releases/tag/v0.28.0) | 3 September 2026 | If you run filex against LDAP or Active Directory, this is the release where that actually works. |
| [v0.27.6](https://github.com/BRF-Tech/filex/releases/tag/v0.27.6) | 1 September 2026 | them with.** `CONTRIBUTING.md` had said `git tag -s` for months while no |
| [v0.27.5](https://github.com/BRF-Tech/filex/releases/tag/v0.27.5) | 1 September 2026 | budget was widened to six attempts a release ago, and a test proves a 503 is |
| [v0.27.4](https://github.com/BRF-Tech/filex/releases/tag/v0.27.4) | 29 August 2026 | image tag empty, which the chart resolves to `.Chart.appVersion` - so |
| [v0.27.3](https://github.com/BRF-Tech/filex/releases/tag/v0.27.3) | 29 August 2026 | finds where a stand-in landed was started *after* `webContents.startDrag()` - |
| [v0.27.2](https://github.com/BRF-Tech/filex/releases/tag/v0.27.2) | 29 August 2026 | reading it.** `Content-Disposition` carried the filename raw, so a name like |
| [v0.27.1](https://github.com/BRF-Tech/filex/releases/tag/v0.27.1) | 29 August 2026 | stand-in by NAME across the local drives, so any file that happened to appear |
| [v0.27.0](https://github.com/BRF-Tech/filex/releases/tag/v0.27.0) | 28 August 2026 | the next now does what it says: the queue carries a destination storage of its |
| [v0.26.1](https://github.com/BRF-Tech/filex/releases/tag/v0.26.1) | 27 August 2026 | endpoint answered bare codes - `{"error":"ticket_expired"}`, |
| [v0.26.0](https://github.com/BRF-Tech/filex/releases/tag/v0.26.0) | 27 August 2026 | agent-facing write surface carried its bytes inside the call - `/api/ai/upload`'s |
| [v0.25.3](https://github.com/BRF-Tech/filex/releases/tag/v0.25.3) | 25 August 2026 | `/d/{token}` drop link came out with an empty `<title>`, an empty heading, an |
| [v0.25.2](https://github.com/BRF-Tech/filex/releases/tag/v0.25.2) | 23 August 2026 | A patch for whoever reads the error tracker. Events forwarded from filex's log used to arrive as a bare message - "thumb generate failed" eleven times with no file and no error to act on. |
| [v0.25.1](https://github.com/BRF-Tech/filex/releases/tag/v0.25.1) | 23 August 2026 | A same-day fix for FTPS: the public host name is looked up when the listener starts, and a single DNS timeout in the container's first seconds used to leave FTPS off for good while everything else reported healthy. |
| [v0.25.0](https://github.com/BRF-Tech/filex/releases/tag/v0.25.0) | 23 August 2026 | Share links now have a ceiling on how long they live, and the admin holds it: a new Protection setting (default seven days) caps every new link and file request - a link created without an expiry gets one, a longer request is… |
| [v0.24.1](https://github.com/BRF-Tech/filex/releases/tag/v0.24.1) | 22 August 2026 | A follow-up to 0.24.0's resumable first run: it now covers uploads too. The engine writes its sync history while it works - every 50 transfers or 15 seconds - instead of only at the very end, so a run interrupted at file 9,000 of… |
| [v0.24.0](https://github.com/BRF-Tech/filex/releases/tag/v0.24.0) | 22 August 2026 | A night of syncing a real 10,000-file tree, and what it taught the engine. Transfers and server listings now run several at a time, so a tree of small files is no longer priced at one round-trip each - the tree that crawled at… |
| [v0.23.0](https://github.com/BRF-Tech/filex/releases/tag/v0.23.0) | 20 August 2026 | The rest of “keep on this computer”, the same day it shipped. Every row now says where it lives - ✓ on this computer, ◐ holding kept items below, ⟳ syncing right now, ☁ online-only - and a strip along the bottom of the window… |
| [v0.22.0](https://github.com/BRF-Tech/filex/releases/tag/v0.22.0) | 20 August 2026 | Folders you also want on the computer are now one right-click away. “Keep on this computer” mirrors a server folder - or a whole storage - under a single filex folder chosen once per account, while everything else stays… |
| [v0.21.6](https://github.com/BRF-Tech/filex/releases/tag/v0.21.6) | 19 August 2026 | Two decisions about noise and blast radius. A demo instance no longer accepts any new storage backend - 0.21.4 stopped it reaching the server's own filesystem, and now the remote drivers go too, because "attach your own bucket"… |
| [v0.21.5](https://github.com/BRF-Tech/filex/releases/tag/v0.21.5) | 19 August 2026 | Plugins no longer outlive filex on Windows. If filex was stopped without a chance to clean up - a crash, a hard kill, a service restart - every plugin it had launched kept running; and since a running plugin holds its own .exe… |
| [v0.21.4](https://github.com/BRF-Tech/filex/releases/tag/v0.21.4) | 19 August 2026 | The other half of the demo hardening in 0.21.3. A demo instance publishes an admin login, and the `local` storage driver means "a path on this host" - so on a demo it was possible to add a storage rooted at /data, /etc or /proc/1… |
| [v0.21.3](https://github.com/BRF-Tech/filex/releases/tag/v0.21.3) | 19 August 2026 | A security default, found by measuring the project's own public demo. A demo instance publishes an admin login - that is what a demo is for - and the plugin API is admin-only, so on a demo "admin-only" means anybody, and… |
| [v0.21.2](https://github.com/BRF-Tech/filex/releases/tag/v0.21.2) | 19 August 2026 | A plugin now has to PROVE what it claims before filex will use it. Every capability a plugin declares is probed - at install against the plugin's own throwaway area, and again when you save a storage on it - and one that fails… |
| [v0.21.1](https://github.com/BRF-Tech/filex/releases/tag/v0.21.1) | 19 August 2026 | Pasting a file into the top level of a storage failed - on every driver, not just the new plugins: the explorer asks for the storage root, and the operations queue read that as "no destination given". |
| [v0.21.0](https://github.com/BRF-Tech/filex/releases/tag/v0.21.0) | 19 August 2026 | filex can now be taught a storage it has never heard of. A plugin is a separate program - in any language - that filex launches (or connects to) and speaks a small HTTP/JSON protocol to; once it is running, its driver appears in… |
| [v0.20.3](https://github.com/BRF-Tech/filex/releases/tag/v0.20.3) | 18 August 2026 | The desktop app now ships for macOS (Apple Silicon) - unsigned but ad-hoc sealed, so first launch is the ordinary Open Anyway step rather than a refusal; auto-update on the Mac waits for a signed build. |
| [v0.20.2](https://github.com/BRF-Tech/filex/releases/tag/v0.20.2) | 17 August 2026 | Packaging only - the server is identical to 0.20.1. It exists because the |
| [v0.20.1](https://github.com/BRF-Tech/filex/releases/tag/v0.20.1) | 17 August 2026 | setting is documented as "the address to advertise for passive connections", |
| [v0.20.0](https://github.com/BRF-Tech/filex/releases/tag/v0.20.0) | 17 August 2026 | filex is now reachable without a browser. It could already use S3, SFTP, FTP and WebDAV as storages; now those clients can point at filex itself - as an S3 endpoint, an SFTP server, an FTPS server and an NFSv3 export, alongside… |
| [v0.19.0](https://github.com/BRF-Tech/filex/releases/tag/v0.19.0) | 14 August 2026 | The desktop app gets a language setting - System, English or Türkçe - where before it followed the operating system and offered nothing to choose. |
| [v0.18.2](https://github.com/BRF-Tech/filex/releases/tag/v0.18.2) | 14 August 2026 | The Windows app installs per-user now, and that is what makes the quiet update in 0.18.1 real: an app under C:Program Files needs administrator rights to replace its own files, so every background update ended in a UAC prompt -… |
| [v0.18.1](https://github.com/BRF-Tech/filex/releases/tag/v0.18.1) | 14 August 2026 | The desktop app updates itself the way it always should have. Downloading was quiet and quitting installed silently, but the tray entry and the Settings button ran the installer with its wizard - so the one visible path through… |
| [v0.18.0](https://github.com/BRF-Tech/filex/releases/tag/v0.18.0) | 14 August 2026 | Share links keep their word, and you get a face. A link capped at three downloads could hand out four: the cap was checked against a counter that was only bumped after the bytes had left, so any request that started while an… |
| [v0.17.1](https://github.com/BRF-Tech/filex/releases/tag/v0.17.1) | 12 August 2026 | A packaging fix, and the first release whose tag matches what ships. The desktop package could be built without the updater inside it: in a pnpm workspace the dependency is a symlink pointing outside the app directory and… |
| [v0.17.0](https://github.com/BRF-Tech/filex/releases/tag/v0.17.0) | 12 August 2026 | The desktop app keeps itself up to date. It checks a static feed on filex.sh (not GitHub - that mirror is private and the provider would need a token inside the app), downloads quietly, and installs when you quit, because an… |
| [v0.16.3](https://github.com/BRF-Tech/filex/releases/tag/v0.16.3) | 12 August 2026 | The tab strip, fixed properly. It was permanent in the desktop app and came and went on the web, because 0.16.0 gave the two surfaces different defaults - this package exists so they are one product, so the default is now the… |
| [v0.16.2](https://github.com/BRF-Tech/filex/releases/tag/v0.16.2) | 12 August 2026 | Two things a share link got wrong. It changed language when you entered its PIN - the gate was English, the page behind it Turkish, and the screen in between managed both at once. |
| [v0.16.1](https://github.com/BRF-Tech/filex/releases/tag/v0.16.1) | 12 August 2026 | Follow-up to 0.16.0: a shared folder's gallery tiles are now rendered when the link is created rather than when the first visitor arrives, so the first open is fast too - which is the open that matters, since whoever creates a… |
| [v0.16.0](https://github.com/BRF-Tech/filex/releases/tag/v0.16.0) | 12 August 2026 | Two things a shared folder was doing the slow way. Its gallery tiles were the original photos - the page asked for a thumbnail and the server streamed the whole file - so a folder of a few dozen photos shipped tens of megabytes… |
| [v0.15.1](https://github.com/BRF-Tech/filex/releases/tag/v0.15.1) | 12 August 2026 | The desktop app's account rail had its two identities the wrong way round. Each row of that rail is a server - a tenant - so it now carries that server's own Branding logo, which is a better label than initials taken from an… |
| [v0.15.0](https://github.com/BRF-Tech/filex/releases/tag/v0.15.0) | 12 August 2026 | Mostly the desktop app, and one thing that was writing to your operating system. "Start when I sign in" registered whichever executable happened to be running the app - which, for anyone who had ever run it from source, was a… |
| [v0.14.0](https://github.com/BRF-Tech/filex/releases/tag/v0.14.0) | 10 August 2026 | The desktop app can reach its own server again. Opening any office document showed "Config fetch 401", starred files and recently-opened were silently empty, and "Open in new tab" did nothing at all - one cause under the first… |
| [v0.13.4](https://github.com/BRF-Tech/filex/releases/tag/v0.13.4) | 10 August 2026 | A fix for a disk that fills up on its own. Uploads larger than 32 MiB are buffered to a temporary file, and those files were never removed - every request answered normally while the disk quietly drained (29 GB in two hours on a… |
| [v0.13.3](https://github.com/BRF-Tech/filex/releases/tag/v0.13.3) | 7 August 2026 | The share button now appears in the desktop app. The explorer has always had one, but it was gated on the Web Share API, which Electron does not ship - so rather than build a second share UI, the app puts a native handler behind… |
| [v0.13.2](https://github.com/BRF-Tech/filex/releases/tag/v0.13.2) | 7 August 2026 | Sixteen components were rendering as raw, unstyled HTML in every embedded surface - the share dialog, the convert dialog, the presence bar and nine file viewers. |
| [v0.13.1](https://github.com/BRF-Tech/filex/releases/tag/v0.13.1) | 7 August 2026 | The explorer's onboarding tour sat on top of the desktop app's Settings panel. The tour attaches to `<body>`, so hiding the explorer left it exactly where it was. |
| [v0.13.0](https://github.com/BRF-Tech/filex/releases/tag/v0.13.0) | 7 August 2026 | The desktop app is a file manager, not an admin console. Signing in used to land you on the server's dashboard because the shell embedded the whole admin SPA; it now shows the file explorer, an account rail down the left, and a… |
| [v0.12.0](https://github.com/BRF-Tech/filex/releases/tag/v0.12.0) | 7 August 2026 | Selective folder sync. A folder on your computer and a folder on a filex server are kept in step in both directions, in the background. |
| [v0.11.0](https://github.com/BRF-Tech/filex/releases/tag/v0.11.0) | 7 August 2026 | The desktop app, for Windows and Linux. It runs the same web UI this repo already ships, and sign-in happens in your browser - the app opens the server's own login page and waits, so installs behind an identity provider (OIDC,… |
| [v0.10.2](https://github.com/BRF-Tech/filex/releases/tag/v0.10.2) | 6 August 2026 | Completes the guard added in 0.10.1: a sweep found four more places that could still write a file onto a folder - archive extraction and creation, the OnlyOffice save-back, and version restore - plus replication, where a… |
| [v0.10.0](https://github.com/BRF-Tech/filex/releases/tag/v0.10.0) | 6 August 2026 | Two explorer changes reported by a deployment whose users mount WebDAV from macOS. Dot-prefixed files can now be shown or hidden and are hidden by default (a Mac leaves `.DS_Store` and `._name` litter in every folder it opens),… |
| [v0.9.0](https://github.com/BRF-Tech/filex/releases/tag/v0.9.0) | 6 August 2026 | Closes the ten items a multi-tenant deployment filed against v0.8.0. The important one is a security fix: a tenant admin could reach every other tenant's storages over WebDAV, because `/dav` does its own Basic authentication and… |
| [v0.8.0](https://github.com/BRF-Tech/filex/releases/tag/v0.8.0) | 29 July 2026 | filex now knows which releases exist, and can install them. What it does is decided by which part of the version moved: a patch applies itself when the policy allows, a minor is announced and applied with one click, a major is… |
| [v0.7.6](https://github.com/BRF-Tech/filex/releases/tag/v0.7.6) | 29 July 2026 | Denials on the AI/MCP surface answer `403` instead of `500`. A `5xx` reads as "server glitch, retry", so agents and HTTP clients were retrying requests that could never succeed while the real cause - a path outside the token's… |
| [v0.7.5](https://github.com/BRF-Tech/filex/releases/tag/v0.7.5) | 19 July 2026 | An internal refactor with no behaviour change: the storage-scoped path hash had been copy-pasted across nine call sites, so the same file could map to different rows if any copy drifted. |
| [v0.7.4](https://github.com/BRF-Tech/filex/releases/tag/v0.7.4) | 18 July 2026 | Two explorer fixes: the trash bin now appears in the secondary pane of split view (the two panes were offset by a row), and tall listings scroll inside their pane instead of scrolling the whole page. |
| [v0.7.3](https://github.com/BRF-Tech/filex/releases/tag/v0.7.3) | 18 July 2026 | Split view's right-click menu now matches the main panel exactly - it was a shorter, separate list missing rename, delete, share, convert and tags. |
| [v0.7.2](https://github.com/BRF-Tech/filex/releases/tag/v0.7.2) | 18 July 2026 | Split-view polish: the main panel's breadcrumb no longer spans the full width, and right-clicking a row in the secondary pane opens a real menu instead of only selecting the row. |
| [v0.7.1](https://github.com/BRF-Tech/filex/releases/tag/v0.7.1) | 18 July 2026 | A round of layout and accessibility fixes for embedders. The explorer no longer overflows its host by 2px (the outer scrollbar that produced in embeds is gone), the toolbar folds overflowing actions into a `⋯` menu instead of… |
| [v0.7.0](https://github.com/BRF-Tech/filex/releases/tag/v0.7.0) | 17 July 2026 | Three additions. **Branding** - a settings-driven identity (name, logo, accent, footer) for the public share, PIN, file-drop and folder-browse pages plus the admin login, with per-tenant overrides. |
| [v0.6.0](https://github.com/BRF-Tech/filex/releases/tag/v0.6.0) | 17 July 2026 | Tabs and split view. Open several locations as tabs, split the active tab into two panes that navigate independently, and drag files between them to move (same storage) or copy (across storages). |
| [v0.5.0](https://github.com/BRF-Tech/filex/releases/tag/v0.5.0) | 17 July 2026 | A large interface release: eight built-in themes with independent light and dark variants, fully rebindable keyboard shortcuts, Quick Look (peek the selected file with Space), an operations centre that collects uploads and… |
| [v0.4.2](https://github.com/BRF-Tech/filex/releases/tag/v0.4.2) | 17 July 2026 | Cleanup release. Moving a folder to trash no longer wedges storage sync (a trashed folder's leftovers could block sync from ever re-creating those names), `versions.keep_n` above 20 works instead of being silently capped, and… |
| [v0.4.1](https://github.com/BRF-Tech/filex/releases/tag/v0.4.1) | 17 July 2026 | Packaging and documentation. Ready-to-submit app-store manifests for Umbrel, CasaOS, Runtipi, Unraid and Portainer, a refreshed Helm chart, and this documentation site. |
| [v0.4.0](https://github.com/BRF-Tech/filex/releases/tag/v0.4.0) | 17 July 2026 | An inspector panel (press `i`) with metadata, version history, effective permissions and share links for the selected item. |
| [v0.3.0](https://github.com/BRF-Tech/filex/releases/tag/v0.3.0) | 17 July 2026 | Connectivity release. A WebDAV server so you can mount filex as a network drive from Windows, Finder, rclone or davfs2 with full RBAC enforcement; a `filex client` CLI against any remote filex; and multiple webhook targets with… |
| [v0.2.0](https://github.com/BRF-Tech/filex/releases/tag/v0.2.0) | 17 July 2026 | Content search. filex now indexes what is inside your files - text, source code, CSV/JSON/YAML, PDF text layers and Office documents - extracted asynchronously into an embedded index, with highlighted snippets in the results. |
| [v0.1.84](https://github.com/BRF-Tech/filex/releases/tag/v0.1.84) | 17 July 2026 | A design pass over the explorer: a command palette (`Ctrl/Cmd+K`), a shortcuts sheet sourced from one registry so it cannot drift, sortable and date-grouped list columns, a density toggle, an undo snackbar for rename/move/trash,… |
| [v0.1.83](https://github.com/BRF-Tech/filex/releases/tag/v0.1.83) | 16 July 2026 | screens, mobile touch): three compounding layout issues fixed. The |
| [v0.1.82](https://github.com/BRF-Tech/filex/releases/tag/v0.1.82) | 10 July 2026 | read-only and no-preview labels) and the presence-bar toggle tooltip now |
| [v0.1.81](https://github.com/BRF-Tech/filex/releases/tag/v0.1.81) | 9 July 2026 | list of usernames (first = default); the audit log, shares (`created_via`) |
| [v0.1.80](https://github.com/BRF-Tech/filex/releases/tag/v0.1.80) | 9 July 2026 | as API calls (bearer/proxy) and rendered from blob object-URLs, so embedded |
| [v0.1.79](https://github.com/BRF-Tech/filex/releases/tag/v0.1.79) | 9 July 2026 | stamp `X-Filex-Presence-Name` (RFC 2047) + `X-Filex-Presence-Key`, spoofing |
| [v0.1.78](https://github.com/BRF-Tech/filex/releases/tag/v0.1.78) | 8 July 2026 | Ws - Resolve embedded confined subscribes to the absolute room + per-client frame paths. |
| [v0.1.77](https://github.com/BRF-Tech/filex/releases/tag/v0.1.77) | 8 July 2026 | Ws - Authorize ticketed subscribes as the ticket's user (RBAC) |
| [v0.1.76](https://github.com/BRF-Tech/filex/releases/tag/v0.1.76) | 8 July 2026 | Ws - Allow ticket-only (embedded/cross-origin) WebSocket connections. |
| [v0.1.75](https://github.com/BRF-Tech/filex/releases/tag/v0.1.75) | 8 July 2026 | Realtime - Embed WS live-collab in the core (ticket auth + polling fallback) |
| [v0.1.74](https://github.com/BRF-Tech/filex/releases/tag/v0.1.74) | 8 July 2026 | updates in the core component (native UI *and* embedded contexts via |
| [v0.1.73](https://github.com/BRF-Tech/filex/releases/tag/v0.1.73) | 7 July 2026 | Share - Add GET /api/files/share list endpoint so the modal lists existing links. |
| [v0.1.72](https://github.com/BRF-Tech/filex/releases/tag/v0.1.72) | 7 July 2026 | Share - Native "Paylaş" (Web Share API) button under the mail row. |
| [v0.1.71](https://github.com/BRF-Tech/filex/releases/tag/v0.1.71) | 7 July 2026 | Explorer - 'folder not found' for dead deep links - phantom prefixes 404, denied dirs render as not-found. |
| [v0.1.70](https://github.com/BRF-Tech/filex/releases/tag/v0.1.70) | 7 July 2026 | Web - Don't double the explorer hash in the login redirect. |
| [v0.1.69](https://github.com/BRF-Tech/filex/releases/tag/v0.1.69) | 6 July 2026 | pasting a link opens that folder, login preserves the hash. |
| [v0.1.68](https://github.com/BRF-Tech/filex/releases/tag/v0.1.68) | 6 July 2026 | redirects.** Measured live (nginx `$upstream_http_set_cookie` vs the |
| [v0.1.67](https://github.com/BRF-Tech/filex/releases/tag/v0.1.67) | 5 July 2026 | Previously the session cookie never set `Secure`, and the OIDC state cookie |
| [v0.1.66](https://github.com/BRF-Tech/filex/releases/tag/v0.1.66) | 5 July 2026 | successful (or failed) IdP round-trip the callback bounced the user to |
| [v0.1.65](https://github.com/BRF-Tech/filex/releases/tag/v0.1.65) | 5 July 2026 | were already cross-built for arm64 (goreleaser), but the container images |
| [v0.1.64](https://github.com/BRF-Tech/filex/releases/tag/v0.1.64) | 5 July 2026 | `adminIDFiltersIn` type and two files had drifted from gofmt, which kept |
| [v0.1.63](https://github.com/BRF-Tech/filex/releases/tag/v0.1.63) | 5 July 2026 | flag on and `oidc` among the auth drivers, the login page starts the OIDC |
| [v0.1.62](https://github.com/BRF-Tech/filex/releases/tag/v0.1.62) | 5 July 2026 | A real zero renders as `0 B` instead of `-`, and rows without a backend |
| [v0.1.61](https://github.com/BRF-Tech/filex/releases/tag/v0.1.61) | 5 July 2026 | tenants: a *provider* = an auth realm (OIDC or local) bound to a host and |
| [v0.1.60](https://github.com/BRF-Tech/filex/releases/tag/v0.1.60) | 5 July 2026 | "last activity" date added in 0.1.59 is derived from descendant file mtimes; |
| [v0.1.59](https://github.com/BRF-Tech/filex/releases/tag/v0.1.59) | 5 July 2026 | added in 0.1.58, each folder's row reports a "last activity" date - the |
| [v0.1.58](https://github.com/BRF-Tech/filex/releases/tag/v0.1.58) | 4 July 2026 | size (the sum of its descendant files). Sizes are computed once at the end of |
| [v0.1.57](https://github.com/BRF-Tech/filex/releases/tag/v0.1.57) | 4 July 2026 | Storage - Connect any external storage from env (sftp/webdav/ftp/s3) + fix JSON port. |

---

<small>Last refreshed 2026-12-16 from 173 published releases.</small>
