# filex desktop (Electron)

The filex explorer as a desktop app: a window, a tray icon, and a sync engine
that keeps local folders in step with the server in the background.

What it is **not** is the admin panel in a frame. The window embeds
`<filex-explorer>` - the same web component every other surface embeds - and the
app adds the five things a browser tab cannot do:

1. **Several accounts at once.** A rail down the left switches between servers
   (and tenants); each keeps its own token, branding and sync pairs.
2. **A durable session, kept out of plaintext.** Sign-in happens in your real
   browser (PKCE, `src/browser-auth.ts`), and the resulting token is stored
   through the OS keychain (`safeStorage`). If the keychain is unavailable the
   app **refuses to store the token** rather than writing it to disk - and says
   so on the sign-in window before a sign-in starts, not after the browser
   round trip (`src/keychain.ts`; on Linux Chromium's `basic_text` fallback
   counts as no keychain).
3. **Folder sync in the background, live.** `filex sync run --watch` runs per
   account, supervised by the app and shipped inside it (`build/bin/filex`), so
   the app and a terminal act on one implementation and one pairing file. A
   single file pairs too - *Sync this file…* keeps it in a folder you pick,
   under its own name (0.71). The engine follows the server's change stream and the local file system, so an
   edit on either side arrives in about a second. Since 0.54 the app starts it
   with `--json` (and no `--lang`: the engine asks the server for the
   account's language) and reads its **events**, one JSON object per line
   (`src/syncstatus.ts`, [docs/DESKTOP.md → The engine's event
   stream](../docs/DESKTOP.md#the-engines-event-stream)): it acts on each
   event's code and figures - the *Live / Polling / Offline* word under each
   synced folder among them, each folder's own error kept and cleared on that
   folder's next clean pass - and shows the engine's sentence as it is, never
   parsing it. ⚠ The live path lives in the ENGINE: an installed app
   gets it only with a build that bundles the new CLI.
   Also on this release: **Pause sync** in the tray menu and Settings,
   remembered across restarts, reboots and the hidden start at sign-in; a
   **bandwidth limit** and a **sync window** as Settings presets
   (`--limit-down` / `--limit-up` / `--window`); a first run that **holds back**
   a large re-upload and offers *Upload them* or *Move to local trash* with a
   count; transfer progress in bytes with an estimate on each folder's line;
   and the computer **kept awake while sync moves files** (the screen still
   locks). The unread notification count shows on the dock icon where the
   system has one. On Windows (0.68) the same engine can also show one storage
   in **File Explorer** the way OneDrive does - every file listed, downloaded
   when something opens it, *Always keep on this device* and *Free up space*
   working - through the Windows Cloud Files API from Go, with no native
   module (`src/sync.ts`, [docs/DESKTOP.md → Files On-Demand in File
   Explorer](../docs/DESKTOP.md#files-on-demand-in-file-explorer-windows)).
4. **It keeps itself up to date, quietly.** See *Updates* below.
5. **It can be the app that opens a document.** Double-click a `.docx` on the
   disk and it opens in the server's office editor, with the edits written
   back over the local file (or beside it, when the editor saves another
   format); a `.psd` opens the same way where one of your servers has an app
   that opens it - every kind an app on your servers opens - see *Open with
   filex* below. A browser tab cannot be a file handler at all.

The top bar ends as the web app's does, in the **notification bell** and the
**avatar** - the web app's own components, which the explorer draws itself
because no slot reaches a custom element (`config.notifications`,
`config.account`; see [docs/DESKTOP.md → Notifications and your
account](../docs/DESKTOP.md#notifications-and-your-account)). The main process
reads the bell for the native notifications and the dock badge and hands the
count to the window (`notify:unread`), so the window adds no second poll; a
clicked native notification marks its row read and lands where the bell's row
does (the explorer's `revealNotification`). The avatar carries *User settings*
(the web app's settings dialog, opened in this window - `config.account
.settings`), *Admin panel ↗* for an administrator and the file list's shortcut
and tour rows. It carries no *Sign out*: signing an account out of the app is
an app setting, in App settings → Accounts, beside sync and the other
accounts (the language is a row of *User settings* since 0.57). When the server shows a person the **App store** screen
(0.53), the navigation panel's *Apps → App store* is drawn under the same rule
as in the web app (core `lib/appStoreRow`) and opens the server's page in a
window of its own ([docs/DESKTOP.md → The App
store](../docs/DESKTOP.md#the-app-store)).

Settings also opens a full-screen **Connections** surface, and that too is the
shared component (`<filex-connections>`) rather than an app-specific screen: it
manages the account's storages and mints the credentials for reaching the same
server *without* a browser - S3 access keys, SSH keys for SFTP, NFS exports and
the API tokens FTPS, WebDAV and `filex mount` sign in with; see
[docs/PROTOCOLS.md](../docs/PROTOCOLS.md).

*App settings → Mount as a drive* attaches the server as a drive with the bundled
CLI's `filex mount` (`src/drive.ts`), with nothing to install on Windows and macOS
([docs/DESKTOP.md → Mounting the server as a
drive](../docs/DESKTOP.md#mounting-the-server-as-a-drive)).

## Layout

| Path | Role |
|------|------|
| `src/main.ts` | Electron main: windows, tray, `app://` protocol, IPC, updates, login item |
| `src/accounts.ts` | Accounts + settings, `safeStorage`-encrypted at `<userData>/desktop-state.bin` |
| `src/keychain.ts` | Whether that store may be written at all, and what the sign-in window advises when not. No Electron import |
| `src/mas-folders.ts` | The folders a Mac App Store copy may reach: their bookmarks, opened at start, let go when unused. No Electron import |
| `src/channel.ts` | Who installed this copy (Microsoft Store, Mac App Store, snap, Flatpak, AUR, or a direct download) and everything that follows from it: who updates it, a snap's real home and engine state, the Linux desktop entry. No Electron import |
| `src/browser-auth.ts` | Browser sign-in (PKCE) + deep-link/manual code exchange |
| `src/tls-trust.ts` | An account's *Skip certificate verification* switch, for a server with a self-signed certificate: which hosts Chromium's stack accepts (`setCertificateVerifyProc`), the variable the sync engine gets, and when a switch turned off waits for a restart (Chromium keeps its first answer per host). Per host, not per port. No Electron import |
| `src/sync.ts` | Supervises one `filex sync run --watch` per account; pairs, trash, status |
| `src/openwith.ts` | "Open with filex", the parts that can lose a document: argv classification, local path → synced twin, scratch naming, the atomic write-back, the sweeps. No Electron import - that is what makes it testable |
| `src/openwith-io.ts` | The six server calls that round trip does (list, stat, mkdir, upload, download, delete), and the two reads that say what a server opens (`readServerApps`) |
| `src/send.ts` | "Send to filex": which command line asks to send (never one with a `filex://` link), many starts gathered into one batch, the walk of a picked folder. No Electron import |
| `src/send-menu.ts` | The file managers' entries for it: who writes them on each package, the Linux files, the macOS Quick Action (the installer's are in `build/installer.nsh`). No Electron import |
| `src/drag-policy.ts` | Dragging files out, the rules: how long a drag waits for the whole files, which copy may go out, the codes of what went wrong. No Electron import |
| `src/drag-start.ts` | From the press to the hand-over to the OS: what is waited for, and a drag let go at any moment of it. No Electron import |
| `src/drag-cache.ts` | The copies a drag hands out: fetched, kept, checked, swept; the stand-ins and filling in a drop. No Electron import |
| `src/dragout.ts` | The server's side of it over Electron's network stack: may the person still have it, which version, its bytes |
| `src/zipfile.ts` | A folder kept on this computer as one ZIP, and the names in a ZIP. No Electron import |
| `src/dropwatch.ts` | Where a stand-in was dropped: a watch on Windows and macOS, a walk of the home and the mounted drives on Linux. No Electron import |
| `src/app-kinds.ts` | The kinds of file "Open with filex" takes, gathered over every signed-in server's apps, and which server opens a given file (`candidatesFor`, `pickCandidate`); the record `openwith-apps.json`. No Electron import |
| `src/os-assoc.ts` | Telling the OS those kinds: the Windows `.reg` document, the Linux media types, desktop entry and type package, the route per package. No Electron import |
| `scripts/app-kinds.mjs` + `build/app-kinds.json` | The kinds the app store's apps open, for the packages that declare them at build time (macOS, Store, snap): `refresh` reads the signed catalog, `write` (run by `pnpm run build`) renders it into `electron-builder.yml` and `build/appx-extensions.xml` |
| `src/doc-diag.ts` | What a document window (viewer, "Open with filex" editor, app store) leaves in the log: hangs, a renderer or a frame gone, console errors, failed and stalled requests to its account's server - rate limited, paths and queries redacted, never a header ([DESKTOP.md → A document window froze](../docs/DESKTOP.md#troubleshooting)). No Electron import |
| `src/remote-search.ts` | ⌘K across the rail: the search and download addresses the main process uses for an account the window is NOT showing, with that account's token (`config.accountSearch` in the shared component). No Electron import |
| `src/preload-app.cts` | The window's only bridge: `window.filexApp` (state, settings, sync, updates) |
| `src/preload-shell.cts` | The narrower bridge for the chrome (rail/settings) |
| `src/preload-editor.cts` | One line, for the editor window: it gets no `filexApp` bridge, only the SPA's own "you are inside the desktop app" flag |
| `build/installer.nsh` | Windows file-type registration, written by hand - see *Open with filex* |
| `ui/app.html` | The app's own chrome - rail, settings, boot screens, string table, and the `config.brand` the explorer's top-bar mark comes from (a slot is unreachable in a web component) |
| `scripts/sync-web.mjs` | Copies the built explorer bundle → `app/` for embedding |
| `scripts/fetch-cli.mjs` | Puts the `filex` CLI into `build/bin` (fails the build if missing) |
| `scripts/build-main.mjs` | Bundles the main process with esbuild (see *Packaging traps*) |
| `electron-builder.yml` | Windows / Linux / macOS packaging + the update feed |

## Build & run

```bash
# from the repo root - the explorer bundle has to exist first
pnpm run build:packages
cd desktop
pnpm run build      # sync the web bundle + bundle the main process
pnpm run dev        # build, then run it

# installers (unsigned)
pnpm run dist:win        # installer + PORTABLE single .exe
pnpm run dist:linux      # .deb + .rpm + AppImage (the .rpm needs rpmbuild: `apt install rpm`)
pnpm run dist:mac        # .dmg + .zip - host arch (arm64 on Apple Silicon), ad-hoc sealed
pnpm run dist:store      # Microsoft Store package (.appx) - Windows only; see "Microsoft Store"
pnpm run dist:snap       # Snap Store .snap (strict, core24; Linux with snapcraft 8.x + LXD)

# Windows on Arm, cross-built on an x64 machine (the CLI inside is arm64 too)
pnpm run dist:win:arm64    # filex-desktop-arm64.exe + filex-desktop-portable-arm64.exe
pnpm run dist:store:arm64  # filex-desktop-arm64.appx
```

**Architectures.** electron-builder builds for the host unless told otherwise,
and so does `scripts/fetch-cli.mjs` for the CLI it embeds (the sync engine):
`--arch x64|arm64` picks another one (`GOARCH` works too), and with
`FILEX_CLI_BIN` it only checks the given binary is that architecture. An arm64
installer with an x64 CLI inside installs, opens and fails at the first sync.
Linux arm64 is built **on** arm64 (the release uses GitHub's `ubuntu-24.04-arm`):
the snap is built by real snapcraft (in LXD), which cannot cross-build - since
0.55 (core24) on both architectures, there is no prebuilt template any more -
and the .deb and .rpm use the runner's own fpm (`USE_SYSTEM_FPM=true` + `gem
install fpm`).

⚠ Each `dist:win*` run writes `release/latest.yml` naming only the installer it
built, and electron-updater reads **one** `latest.yml` on Windows whatever the
CPU. The release joins the two with the x64 installer first
(`.github/workflows/scripts/merge-latest-yml.mjs` in the public repository);
never publish the arm64 run's `latest.yml` on its own - every x64 install would
be offered the arm64 installer. Linux has a feed per architecture
(`latest-linux.yml`, `latest-linux-arm64.yml`) and needs no joining.

Linux packages are built on Linux; `electronuserland/builder` in Docker is
enough for all four, the snap included.

`FILEX_CLI_BIN=<path>` points `fetch-cli.mjs` at an already-built CLI instead of
compiling one; give it a binary of the **same version** you are packaging, built
without the embedded server UI (85 MB of admin SPA the app already ships in
`app/`).

The runtime is **Electron 44** (Node 24, Chromium 152), supported until
2027-03-02 - [releases.electronjs.org/schedule](https://releases.electronjs.org/schedule)
lists each major's end of life; only the latest three are patched.

- ⚠ `pnpm install` does **not** download the Electron binary any more (since
  Electron 42 there is no postinstall step). The first thing that needs it -
  `pnpm run dev`, an e2e suite, `require('electron')` - fetches it, and
  `node node_modules/electron/install.js` does it up front. (The package
  declares `engines.node >= 22.12`; the download itself also ran on Node 20.20
  when measured.) Packaging never touches it: electron-builder downloads its
  own copy of the runtime, so `dist:*` builds on the Node the release
  workflow uses - Node 22 since 0.55, which electron-builder 26 needs (up to
  0.54 it was Node 20 and electron-builder 24).
- ⚠ To run the suites against the SOURCE tree on another Electron (an A/B
  against the previous major, say), set `ELECTRON_OVERRIDE_DIST_PATH=<that
  runtime's dist folder>`. Do not hand Playwright an `executablePath` for it:
  that puts `--inspect` / `--remote-debugging-port` in front of the app path,
  argv[1] stops being the app, and the app takes its own folder for a
  document to open and never shows a window.
- Moving to another major: read Electron's
  [breaking changes](https://www.electronjs.org/docs/latest/breaking-changes)
  for **every** major in between, and raise `target` in
  `scripts/build-main.mjs` to the Node that release ships.

## Updates

The app updates itself and nobody is asked about it: it checks a few times a
day, downloads in the background, and installs at a moment that costs nothing -
when you quit, or once the machine has been idle for ten minutes with no window
open - then comes back in the tray. The sync watchers are stopped before the
swap, so an update never lands mid-transfer.

Two things make that possible, and both are easy to undo by accident:

- **Every install call must be silent.** `autoUpdater.quitAndInstall()` defaults
  to `isSilent = false`, which runs the NSIS installer with its full wizard.
  Guarded by `scripts/update-e2e.mjs`.
- **The Windows app installs per-user.** An install under `C:\Program Files`
  needs administrator rights to replace its own files, so every background
  update would stop at a UAC prompt. `electron-builder.yml` therefore pins
  `perMachine: false` + `allowElevation: false`.

The feed is a plain static directory on filex.sh, not the GitHub provider: when
it was chosen this repo's mirror was private, and that provider would need a
token shipped inside the app. `FILEX_NO_UPDATE=1` turns the whole thing off.

**A store copy never touches the feed** (Microsoft Store, Flatpak, snap -
`src/channel.ts`). The store replaces the package itself; electron-updater does
not know it is inside one and would download the NSIS installer (or a `.deb`)
and run it from within the package. Settings says which store updates the copy
and offers its page instead.

**Two builds can never apply an update in place** - the ad-hoc sealed macOS app
(see *Signing*) and the Windows portable `.exe` (see below). They take the same
route, which is worth understanding before adding a third: the updater is never
wired at all, so nothing is downloaded that could not be applied, and the same
cadence reads the static feed directly and reports an honest
`status: 'manual'` with a **Download** button. The failure this replaces is a
Settings card stuck at "Checking…" forever, waiting on an updater nobody wired.

## Channels: who installs it, who updates it

**Names.** On Linux the desktop app is **`filex-app`** - the command
(`/usr/bin/filex-app`), the .deb/.rpm package, the desktop entry, the snap and
the AUR package (`filex-app-bin`). **`filex` is the CLI**, everywhere. The
window, the menu entry and the tray still say "filex", and the download files
keep their `filex-desktop-*` names on every platform. Until 0.43.x the Linux
desktop package was called `filex` and put `/usr/bin/filex` on PATH - the
CLI's command.

| Channel | Built by | Published to | Updated by |
|---|---|---|---|
| Windows installer | `dist:win` | GitHub Release + feed | the app, silently |
| Windows portable `.exe` | `dist:win` | GitHub Release | nobody: Settings offers the download |
| Microsoft Store | `dist:store` | Partner Center → [apps.microsoft.com/detail/9PKXDJLVZWXW](https://apps.microsoft.com/detail/9PKXDJLVZWXW) | the Store |
| winget `BRFTech.filex-app` | the Windows installer (`wingetcreate` in the release job) | a PR to `microsoft/winget-pkgs` | the app, as the installer above |
| AppImage | `dist:linux` | GitHub Release + feed | the app |
| `.deb` / `.rpm` (`filex-app`) | `dist:linux` | GitHub Release + feed | the app, through `pkexec` and dpkg / dnf / zypper (a password prompt) |
| Snap `filex-app` | `dist:snap` | [Snap Store](https://snapcraft.io/filex-app) + GitHub Release | snapd |
| AUR `filex-app-bin` | `packaging/aur` (from the Release `.deb`) | AUR | pacman / the AUR helper |
| Mac App Store | `dist:mas` | not published yet (see *Mac App Store*) | the App Store |
| macOS `.dmg` / `.zip` | `dist:mac` | GitHub Release + feed | nobody until signed (see *Signing*) |
| Homebrew cask `filex-app` | `scripts/pkg-manifests.mjs` (from the Release `.dmg`) | [`BRF-Tech/homebrew-filex`](https://github.com/BRF-Tech/homebrew-filex) | `brew upgrade` |

Where the store channels stand is measured, not assumed - the user-facing
pages ([`README.md`](../README.md), [`docs/DESKTOP.md`](../docs/DESKTOP.md), the
filex.sh install box and the install prompt in `web/`) show a badge or a
command only for a listing that installs today. As of 0.69.2: the Microsoft
Store, the Snap Store (stable) and the Homebrew tap are live, and so are both
winget packages - the CLI's (`BRFTech.filex`, since 0.53.0) and the desktop
app's (`BRFTech.filex-app`, merged on 2026-12-13 after its first review), so
the pages offer `winget install BRFTech.filex` and
`winget install BRFTech.filex-app` as commands; the AUR package is not
published (new AUR accounts were closed), so no page mentions it. Change those
pages when one of these moves -
`gh pr list -R microsoft/winget-pkgs --search "BRFTech in:title"` and
`curl -s "https://aur.archlinux.org/rpc/v5/info?arg[]=filex-app-bin"` say
where they are, and the winget table in
`web/tests/composables/installDownloads.test.ts` holds the pages to it. The
badges themselves are the stores' unmodified artwork in `docs/badges/`; filex.sh carries a mirror of them (`site/assets/badges/`,
checked by `web/tests/deploy/siteAssets.test.ts`).

`src/channel.ts` recognises a copy that something else updates
(`process.windowsStore`, snapd's `SNAP` + `SNAP_NAME`, `FLATPAK_ID`, and the
`aur` the PKGBUILD writes into `resources/package-type`) and never wires the
updater there: Settings names who keeps the copy current and opens its page.

**Upgrading from the package called `filex` (≤ 0.43.x).** The new .deb/.rpm
`Conflicts`/`Replaces` (rpm: `Obsoletes`) the old one - bounded to
`filex (<< 0.44.0)`, so a future CLI package named `filex` is never touched -
and `apt`/`dnf` swap them in one step. At its first start the renamed app
carries over what the user set up under the old name
(`main.ts` → `migrateLegacyLinuxNames`): an autostart entry it wrote
(`~/.config/autostart/filex.desktop` → `filex-app.desktop`; somebody else's
file of that name is left alone), and "make filex the default" choices in
`mimeapps.list` (`filex.desktop` → `filex-app.desktop`, once no
`filex.desktop` is installed anywhere).

**Snap** `filex-app` (strict confinement, `base: core24` since 0.55 -
electron-builder's own core24 build: a snapcraft.yaml with the `gnome`
extension, packed by snapcraft in LXD on both architectures. It takes
electron-builder 26.12 or later, the `snapcraft:` key (a `snap:` key with
`base: core24` still builds the old core20 template on x64) and Node 22 - see
the `snapcraft:` block of `electron-builder.yml`):

- `HOME` inside a snap is `~/snap/filex-app/<revision>`. The default filex
  folder is built from the real home (`SNAP_REAL_HOME`), so it is
  `~/filex/<host>` as everywhere else. The sync engine's state is
  `~/snap/filex-app/common/sync` (`SNAP_USER_COMMON` → `FILEX_SYNC_DIR`): the
  real `~/.filex` is a hidden directory the `home` interface does not reach.
  ⚠ A terminal `filex sync` outside the snap therefore does not see the snap's
  pairings.
- Two plugs do not connect by themselves (the Snap Store declined to
  auto-connect them), and `camera` does not either (`sudo snap connect
  filex-app:camera`; the camera dialog says no camera was found until then):
  `sudo snap connect filex-app:password-manager-service` (the
  keyring) and `sudo snap connect filex-app:removable-media` (folders under
  `/media`, `/run/media`, `/mnt`). The app asks snapd (`snapctl is-connected`,
  `src/snap-plugs.ts`) and, when a plug is not connected, says what connecting
  it allows before the command spelled from the snap's own name: the sign-in
  window does not start a sign-in, and a sync folder chosen under those roots
  is not paired. An answer snapd does not give changes nothing. 0.50 and 0.51
  had a third, `browser-sandbox`; it is gone (below).
- `filex://` and "Open with" come from the desktop entry snapd installs
  (`filex-app_filex-app.desktop`). "Make filex the default" cannot reach the
  desktop from inside the snap, so Settings explains the file manager's *Open
  with* instead of offering the button.
- "Start when I sign in" writes
  `~/snap/filex-app/current/.config/autostart/filex-app.desktop` - exactly the
  file snapd's `autostart:` launches, `--hidden` included.
- Chromium's own sandbox is OFF in the snap, on purpose (since 0.52, as in
  0.49): the app runs with `--no-sandbox` under the snap's strict confinement
  (AppArmor, seccomp, its own mount namespace). Electron-builder ends the
  snap's command with the switch when no plug has `allow-sandbox: true`
  (`appPartStage` leaves chrome-sandbox out of the core24 snap), and the
  launcher adds it in a snap as well. Since 0.55 that command also carries
  `--ozone-platform=x11` (`forceX11`): the core20 template ran the app under
  X11 (XWayland on a Wayland desktop), and the core24 snap keeps it so. 0.50 and
  0.51 asked for that permission (`browser-sandbox`: `browser-support` with
  `allow-sandbox: true`); Snapcraft limits it to trusted publishers, never
  auto-connects it and reviews it by hand, so those revisions sat in "Manual
  review pending" and the stable channel stayed on 0.49. The confinement keeps
  the app from the rest of the system but does not separate its pages from
  the app; the .deb and the .rpm keep Chromium's sandbox
  ([docs/DESKTOP.md](../docs/DESKTOP.md#the-snap-and-the-sandbox)).
- snapd holds a refresh of a running app back for up to 14 days, and filex
  usually runs in the tray: a snap update lands on quit, or when that runs out.

**The Linux launcher** (since 0.50). `filex-app` in every Linux package is
`build/linux/launcher.sh`, and the Electron binary is `filex-app-bin` beside
it: `scripts/linux-launcher.cjs` swaps them in `afterPack` (through
`scripts/after-pack.cjs`), so the .deb's `/usr/bin/filex-app` and menu entry,
the AppImage's AppRun and the snap's command all start the launcher. It
checks that Chromium's sandbox can be built (the setuid `chrome-sandbox` is in
place, or `unshare -Ur true` works) and otherwise shows what to do and exits
78; outside a snap it never adds `--no-sandbox`. In a snap (its own file
under `$SNAP`, not merely `SNAP` in the environment) it starts the app with
`--no-sandbox` first and checks nothing. `process.execPath` is
`filex-app-bin`, so the sign-in entry names the launcher
(`src/login-item.ts`). Tests: `test/linux-launcher.test.ts`; the release opens
the .deb and the AppImage with the sandbox checked (`desktop-look.mjs
--expect-sandbox`, `--expect-refusal`) and the snap with its confinement
checked (`--expect-snap-confinement`; public workflow change:
`packaging/ci/release-snap-confinement.patch`).

**AppImage** installs nothing, so at each start it writes a hidden
`~/.local/share/applications/filex-appimage.desktop` pointing at itself and
makes it the `filex://` handler with `xdg-mime` - the only way the browser can
hand the sign-in back to a bare image. `TryExec` makes desktops ignore the
entry once the image is deleted. (The name did not follow the rename: the image
rewrites that very file at every start, and a new name would leave the old one
behind, still claiming the link.)

**Publishing (maintainer, once):**

- Snap Store: a Snapcraft (Ubuntu One) account with 2FA → `snapcraft register
  filex-app` (names are reviewed by hand, up to two working days) → `snapcraft
  export-login --snaps=filex-app --acls=package_access,package_push,package_update,package_release
  --expires=<date> creds.txt` → the file's content as the secret
  `SNAPCRAFT_STORE_CREDENTIALS` of the `release` environment
  (`gh secret set SNAPCRAFT_STORE_CREDENTIALS --env release < creds.txt`). Auto-connecting the plugs above is a
  separate request on the Snapcraft forum (store-requests, a week's vote).
  ⚠ Do not add `allow-sandbox: true` back: it is for trusted publishers only,
  and every upload carrying it waits for a manual review.
- AUR: an aur.archlinux.org account with its own SSH key → run
  `packaging/aur/update-pkgbuild.sh <version>` (the committed PKGBUILD is a
  template with SKIP checksums until the first `filex-app` release) and push
  `PKGBUILD` + `.SRCINFO` to `ssh://aur@aur.archlinux.org/filex-app-bin.git`
  once → the private key as the secret `AUR_SSH_PRIVATE_KEY`.
- The release job uploads the snap and pushes the PKGBUILD when those secrets
  exist; without them it attaches the files to the Release and says in the
  run summary what it did not publish.

## Portable (Windows)

`pnpm run dist:win` produces two artifacts: the installer, and
`filex-desktop-portable-x64.exe` - one self-extracting file that runs from
wherever it is put. Linux and macOS already had this (the AppImage runs
unextracted, the mac `.zip` is unzip-and-run); Windows was the only platform
with no way to run filex without an installer.

**Its data lives beside the `.exe`, not in `%APPDATA%`.** For an installed app
the roaming profile is right - nobody wants a program scattering folders across
their desktop. A run-and-delete copy is the opposite case: it is carried in on
a stick, run on a machine that is not the user's, and the promise is that
deleting one folder leaves nothing of theirs behind.

How, in `src/portable.ts`:

- The signal is **`PORTABLE_EXECUTABLE_DIR`**, which the portable stub sets
  before launching the app (`templates/nsis/portable.nsi` in app-builder-lib).
  ⚠ It is the *only* signal. `process.execPath` under this target is the
  extraction temp directory, which the stub deletes on exit - guessing from it
  would give an account store that empties itself between launches. No
  variable means not portable, and nothing is overridden.
- One `app.setPath('userData', …)` (plus `sessionData`), made at the **top of
  `main.ts`**, before `requestSingleInstanceLock()` and before anything has
  resolved a path. Everything else in the app already routes through
  `app.getPath('userData')`, so there is deliberately no second notion of
  "where our files go". `log.ts` in particular caches its path on the first
  line written, which is why `portable-e2e.mjs` asserts the log location: it is
  the one thing that catches a `setPath` that ran a moment too late.
- ⚠ The sync engine is the exception that had to be handled separately. It
  keeps its pairs and baselines - and, from a version before 0.57, a **local
  trash of real copies of files it deleted**, swept after 30 days - in
  `~/.filex/sync`, which on a borrowed machine is somebody
  else's home directory. `sync.ts` therefore passes **`FILEX_SYNC_DIR`** (new
  in the Go CLI, mirroring the existing `FILEX_CLI_CONFIG`) so that store lands
  inside `filex-data` too.
- ⚠⚠ **When the `.exe` sits somewhere unwritable** - `C:\Program Files`, a
  read-only stick, a share - the fallback is a **sibling** directory,
  `%APPDATA%\@brftech\filex-desktop-portable`, and Settings shows the path.
  Measured before it was fixed: falling back to the plain default put the
  portable copy straight into the *installed* app's profile - reading and
  writing the accounts of whoever owns the machine, and, because the
  single-instance lock is keyed on that directory, exiting silently and raising
  the installed app's window whenever it was already running.

Honest limits, both documented in `docs/DESKTOP.md`:

- **It does not update itself** (see *Updates* above).
- **Accounts do not travel between machines.** Tokens are sealed with
  `safeStorage`, i.e. Windows DPAPI, so a `filex-data` folder opened on another
  computer or under another Windows account fails to decrypt and the user signs
  in again. That is the right way round for a stick somebody leaves on a train.

⚠ Release step: the portable `.exe` has to be uploaded to
`https://filex.sh/desktop/` alongside the installer, or the **Download** button
in a portable copy's Settings points at a file that is not there. These
packages are uploaded by hand (goreleaser owns the CLI release), so nothing
does it for you.

## Language

The app has no language of its own since 0.54: it speaks the language of the
account on screen (`users.locale`, read from `/api/auth/me` at start, on an
account switch and on focus at most once a minute, cached as
`Account.locale`; `src/account-locale.ts`), and the operating system's with
nobody signed in. *User settings → Preferences → Language* (the app's own
*Settings → Language* up to 0.56) - English / Türkçe, no *System* -
writes the account's language (`PUT /api/me/prefs?surface=desktop`), so the
web app follows; an install from before 0.54 hands its pinned choice to an
account that had none, once. Three surfaces read the answer: this window, the
tray menu (main process) and the explorer inside it (a separate component
with its own catalogue). The sync engine is started without `--lang`, and an
account's language change restarts that account's watchers
([docs/DESKTOP.md → Language](../docs/DESKTOP.md#language)). With nobody
signed in, or an account whose token the server no longer takes, the two
buttons are disabled: there is no account to write to. Covered by
`test/account-locale.test.ts` and `scripts/lang-e2e.mjs`.

## Open with filex

Double-clicking a `.docx` opens it in the server's office editor - the Office
editor app, or ONLYOFFICE's Document Server - and since 0.57 any kind an app
on one of the signed-in servers opens, in that app. The user
story and the OS-by-OS limits are in
[docs/DESKTOP.md](../docs/DESKTOP.md#opening-documents-from-your-computer); what
matters when working on this code:

- **Three entry points, one queue.** Cold start (argv), a running app
  (`second-instance` argv) and macOS (`open-file`, which fires *before* `ready`
  on a cold start and must be queued or the first double-click after an install
  does nothing). `classifyArgv` splits documents from `filex://` sign-in links
  in one place, because two `argv.find(…)` calls drift apart.
- **Documents are released only after `refreshPairs()`.** Whether a file has a
  synced twin is the first question asked, and `knownPairs` is empty until that
  resolves - a cold start would otherwise copy a file that needed no copy.
- **The write-back is the dangerous part** (`writeBackAtomic`): temp file in the
  *same* directory then rename, never a write over the document, never a rename
  across drives (EXDEV), never resurrecting a document the user deleted while it
  was open, and a failure that is shown rather than logged. `keptAt` on the
  error is where the edit went instead.
- **A save in another format goes beside the document, never over it**
  (#151). ONLYOFFICE writes no `.doc`, `.xls` or `.ppt`, so the edit of
  `rapor.doc` comes back as DOCX and lands beside it as `rapor.docx`
  (`rapor (2).docx` when that name is taken), with a notification; every later
  save of the session goes to that same file, and `rapor.doc` is never written
  ([docs/DESKTOP.md → A save in another
  format](../docs/DESKTOP.md#a-save-in-another-format)).
- **The open document is watched, and every save is held to the version it
  read** (#184). The app watches the document's folder (a temp-file-and-rename
  save is seen too) and compares by content: a change made outside the editor
  is handed to the viewer as an `OutsideChange` (core `lib/outsideChange`),
  which reloads or asks, and nothing is written over anything until the person
  answers; a save the file has moved on from goes to a conflict copy beside it
  ([docs/DESKTOP.md → When the file changes while it is
  open](../docs/DESKTOP.md#when-the-file-changes-while-it-is-open)).
- **The grace period after the window closes is not optional.** ONLYOFFICE posts
  its save callback ~10 s *after* the last editor disconnects, so deleting the
  scratch copy on close would discard the last edit of every session.
  `FILEX_OPENWITH_POLL_MS` / `_GRACE_MS` / `_QUIET_MS` shorten it for tests.
- ⚠⚠ **Windows registration is hand-written (`build/installer.nsh`) and must
  stay that way.** electron-builder's `fileAssociations` uses an NSIS macro that
  writes the DEFAULT ProgId of `.docx` - it takes the file type at install time,
  which on a machine with no Office (the exact machine this feature is for) is
  enough to make filex the handler without anyone being asked. The hand-written
  version adds an `OpenWithProgids` entry and a `SupportedTypes` list and
  changes nothing that already exists. macOS uses `mac.fileAssociations` with
  **`rank: Alternate`** for the same reason; Linux uses `linux.mimeTypes` (not
  `fileAssociations`, which would also ship our own `<mime-type>` XML
  redeclaring types shared-mime-info already defines).
- **The kinds the servers' apps open are not a list kept here** (the owner,
  2026-10-16: a server with a PSD editor opens a `.psd` from the desktop).
  `src/app-kinds.ts` asks every signed-in server
  (`GET /api/files/plugins/actions` + capabilities) at start, on an account
  change, on focus, every half hour and before a double-click; a server that
  cannot be asked keeps its last answer. Where the OS lets a running app
  register types (the NSIS install, `.deb`/`.rpm`/AUR, AppImage) `src/os-assoc.ts`
  adds and removes them as the servers change; macOS, the Store and the snap
  declare the app store's kinds at build time (`build/app-kinds.json`, regions
  between `app-kinds` markers - never edit those by hand,
  `test/app-kinds-build.test.ts` fails). A file no server opens is refused
  with a message, before anything is uploaded.
- **The extension list lives in five places** - `OFFICE_EXTENSIONS` in
  `src/openwith.ts`, `mac.fileAssociations` + `linux.mimeTypes` in
  `electron-builder.yml`, `build/installer.nsh` and `build/appx-extensions.xml`
  (Microsoft Store). YAML, NSIS and XML cannot import TypeScript; widening one
  without the others gives an app that offers to open a type it then refuses.
  `test/extension-lists.test.ts` fails when they disagree.

## Microsoft Store

`pnpm run dist:store` builds `release/filex-desktop-x64.appx` for Partner Center.
The Store signs it (no certificate of ours), hosts it and updates it; Store
installs get no SmartScreen warning. The NSIS installer and the portable `.exe`
stay on filex.sh for machines without the Store. Listing text, certification
notes and the IARC answers: `store/microsoft/listing.md`.

**Every release submits itself** (since 0.47.0): the public workflow's Store
job builds the package, checks it (`e2e:store`), keeps it as the
`msix-<tag>` artifact and hands it to `scripts/msstore-submit.ps1`, which
uploads it, sets "What's new" to the GitHub Release and sends the submission
to certification. It signs in as an Entra ID app with the Manager role in
Partner Center (`MSSTORE_*` secrets, `MSSTORE_PRODUCT_ID` variable). While an
earlier submission is still in certification it leaves the Store alone and
says so; upload the artifact by hand once that one is live. A Store problem is
a warning on the run, never a failed release.

From 0.48.1 the job also builds the arm64 package (`dist:store:arm64`) and
submits both in ONE `filex-desktop.msixbundle` (`makeappx bundle`), which is
what Partner Center recommends for more than one architecture; the two
packages must be identical but for `ProcessorArchitecture`. The Store may hold
several packages of the same version as long as their architectures differ,
and hands each device the highest version it can run.

- **Version.** The Store refuses a first number of 0 and keeps the fourth for
  itself, so the package carries a mapping that `scripts/appx-manifest.cjs`
  (the `appxManifestCreated` hook) writes into the manifest only: `0.43.1` →
  `1.0.4301.0`, and from filex `1.1.0` on the two numbers are equal. ⚠ filex
  never ships a `1.0.x` - it would sort below every 0.x already in the Store.
  The app itself keeps reporting its real version.
- **Identity.** `appx.identityName`, `publisher` and `publisherDisplayName`
  in `electron-builder.yml` must be Partner Center's *Product identity* values,
  character for character (`BRFTech.filexapp`, Store ID `9PKXDJLVZWXW`). The
  package's display name is the reserved Store name, "filex File Manager"; the
  Start menu tile says "filex" (`scripts/appx-manifest.cjs`).
- **Nothing is registered at runtime.** Registry writes from inside a package
  land in its private hive, so the `filex://` link, "Open with filex" and the
  login item are declared in `build/appx-extensions.xml`. The login item is a
  startup task, off until the user turns it on in Windows Settings → Apps →
  Startup (Settings sends them there); it passes `--hidden`, like the NSIS
  build's Run entry. ⚠ No `--` inside an XML comment in that file: makeappx
  rejects the whole manifest.
- **AppData is redirected.** New files under AppData go to the package's
  private LocalCache, which Explorer cannot see. The drag-out copies, the log
  folder and rescued edits therefore live under `~/.filex/desktop` on this
  build; everything only the app reads stays in userData.
- **Two copies.** A package reads the real AppData for a file it has no
  private copy of, so a Store copy on a machine that still has the NSIS install
  shares its accounts and folders. Settings says so and points at Windows'
  installed-apps list.
- `pnpm run e2e:store` (Windows, Developer Mode) installs an e2e *variant* -
  own identity, own `filex-e2e://` scheme, own userData name, so it cannot touch
  a real installation - and checks it as a Store copy: manifest, a cold
  protocol launch, the running app's channel, a toast Windows files under the
  package (Action Center), AppData redirection, the startup task. The variant
  is removed afterwards. It puts no window on screen: the app runs with
  `--keep-windows-hidden` (its window is created and driven over DevTools but
  never shown), the protocol launch is frozen the moment it shows up and
  then stopped, and a watch over the variant's windows fails the run if one
  appears (on CI, where nobody's screen is at stake, those two window checks
  only warn); the test toast is the one thing it shows. ⚠ The GitHub runner
  cannot activate a package, so those checks only warn there; the local
  release run on Windows is where they are strict (`scripts/release/plan.mjs`,
  "desktop: the Store package works as a Store copy"), in a release whose
  changes reach the desktop app (one that changed nothing the Store package
  carries skips it, and says so). A release cut elsewhere defers them to a
  Windows machine on a person's `--ack store-deferred`, and keeps them owed
  until `--ack store-checked` (docs/CONTRIBUTING.md, Release process, step 6).

## Mac App Store

`pnpm run dist:mas` builds the App Store package (`mas:` in
`electron-builder.yml`): Electron's own `mas` build, in Apple's App Sandbox,
universal, because the store takes one package per version for Apple silicon and
Intel. The sync engine in it is universal too: `fetch-cli.mjs --arch universal`
builds both and joins them (`scripts/lib/macho.mjs`). It is **not published
yet**: there is no Apple developer account, so nothing here signs or uploads.
Two builds need none:

| Command | Makes |
|---|---|
| `dist:mas:unsigned` | the packed app, unsigned |
| `dist:mas:adhoc` | the same with the real entitlements and an ad-hoc seal, to open on one's own Mac |

Both need a Mac (joining the two halves uses `lipo`). ⚠ How the copy behaves in
the sandbox has **not been measured on a Mac yet**. `bash packaging/mac/check.sh`
is that measurement: it builds, checks the package, and asks for what a person
has to do.

- **What the app may do** is `build/entitlements.mas.plist`, each with its
  reason. The helpers and the engine inherit (`entitlements.mas.inherit.plist`).
- **Folders.** The sandbox opens a folder only when the person picks it, and
  only until the app quits. The bookmark the dialog returns is stored with the
  settings and opened again at the next start, before the engine starts; a
  folder picked later restarts the watchers, since a running engine cannot reach
  it (`src/mas-folders.ts`). A folder nothing syncs any more is let go.
  ⚠ Whether the engine, a child process, reaches what the app has open is what
  `check.sh` measures first (**A**). Where it does not, it builds the engine that
  opens the bookmarks itself (**B**: `fetch-cli.mjs --bookmarks`, cgo, on a Mac
  only; `backend/internal/macfolders`), measures again and says which of the two
  the `dist:mas` scripts have to use. Also open for B: whether a process with
  nothing but `inherit` may resolve the app's scoped bookmark.
- **What this copy leaves out** (`src/channel.ts` → `masSandbox`): updating
  itself, "Mount as a drive", "Open with filex" (`scripts/mas-plist.cjs` takes
  the document types out of `Info.plist`), and the stand-in of a large drag.
- **When the account exists:** the certificates (`CSC_LINK`,
  `CSC_INSTALLER_LINK`), `mas.provisioningProfile`, the app's number in
  `STORE_IDS.mas`, the export compliance answer, then `pnpm run dist:mas` and
  Transporter. The bundle id is `sh.brf.filex.desktop`. The same account can
  sign and notarize the `.dmg`, which then updates itself (see *Signing*).

## Security posture (do not loosen)

`contextIsolation: true`, `nodeIntegration: false`, `sandbox: true`. The window
only ever loads `app://`; external links open in the OS browser; the preloads
expose the narrowest surface that works. Tokens live in the OS keychain. A
server's certificate is checked unless the person turned the check off for that
account, under a warning (`src/tls-trust.ts`); nothing turns it off for them.

## Signing

Releases are **unsigned** by design for now - Windows SmartScreen and macOS
Gatekeeper will warn. A code-signing certificate is a separate, paid decision,
not a defect. The one signed Windows build is the Microsoft Store package, and
Microsoft signs it (see *Microsoft Store*).

Unsigned is not anonymous, though: every Windows `filex.exe` - the sync engine
in `resources\bin` and the CLI in the release's zip - carries a version
resource (CompanyName "BRF Tech", ProductName "filex", a FileDescription, its
OriginalFilename and its version), which Windows shows in its Properties and
security products read (#259). One source makes it for both:
`scripts/lib/winres.mjs` (go-winres, pinned, run with `go run`), called by
`scripts/fetch-cli.mjs` for each Windows CLI it builds - which then reads the
version back off the binary and fails the build when it is not there - and by
`.goreleaser.yml`'s `before` hook. The `.syso` files it writes are build
output (`.gitignore`).

macOS specifics, because the failure mode there is not a warning but a wall:

- A no-certificate electron-builder output is only *linker-signed*, and macOS
  26 treats that half-signature on a downloaded app as tampering: **"malware
  blocked and moved to Trash"**, no override offered. `scripts/adhoc-sign.cjs`
  (an `afterPack` hook) therefore re-seals the bundle with a deep **ad-hoc**
  signature, which downgrades the verdict to the honest "unverified developer"
  dialog.
- First launch of a downloaded copy: macOS blocks once - open **System
  Settings → Privacy & Security → Open Anyway** (or right-click → Open on
  older versions). A locally built copy has no quarantine flag and just opens.
- **Self-update is impossible on macOS until real signing lands**: Squirrel.Mac
  refuses to swap an app without a Developer ID signature, and electron-updater
  finds that out only *after* the download. So the build reads its own
  signature once at startup (`codesign -dv`, `main.ts`) and, when it is the
  ad-hoc one, never wires the auto-updater at all: it reads `latest-mac.yml`
  from the feed on the same cadence and Settings offers the new version's
  `.dmg` as a **Download** button, rather than announcing an install it cannot
  perform. The `zip` target and `latest-mac.yml` ship anyway so the feed is
  already correct the day a Developer ID certificate (and notarization)
  arrives - which is the actual fix for all of the above.

## Packaging traps (each of these shipped once)

- **`files:` must list `node_modules/**/*`.** An explicit list replaces the
  default, and the default is what pulls dependencies in. Without it
  `electron-updater` was simply absent from the asar: the installer built, the
  app launched, and no window ever appeared. The main process is bundled with
  esbuild now so the package carries its own code either way.
- **`fetch-cli.mjs` fails the build when the CLI is missing** rather than
  producing a package that looks armed and syncs nothing.
- **Artifact names carry no version** (`filex-desktop-x64.exe`): the download
  links point at `releases/latest/download/<name>`, which only resolves for a
  fixed filename.
- **nsis and portable both emit `.exe`.** Under the shared `artifactName`
  template they are the same filename written twice, and whichever target ran
  last wins - so `portable.artifactName` is an override, not a nicety. It obeys
  the no-version rule too: `filex-desktop-portable-x64.exe`.
- **The Windows feed does not list the portable build.** Measured:
  electron-builder writes only the installer into `latest.yml`, because that is
  the artifact its updater would apply. So the app builds that filename itself
  (`PORTABLE_ARTIFACT` in `main.ts`) to link a manual download, and
  `portable-e2e.mjs` asserts the two agree - a rename breaks a test rather than
  somebody's browser.
- **The .deb/.rpm package name is not `executableName`.** For a scoped npm
  name electron-builder names the package after productName (`filex`), so
  `deb.packageName`/`rpm.packageName` say `filex-app` explicitly - without them
  the renamed build was still `Package: filex` and `apt` upgraded the old one
  in place.
- **A URL scheme goes in `linux.mimeTypes`, not `linux.protocols`.**
  electron-builder 24 appends a protocol's scheme to the mimeTypes list once
  per target: `x-scheme-handler/filex` came out twice in the .deb, three times
  in the .rpm.
- **The after-install script and the AppImage's AppRun are electron-builder
  24's** (`build/linux/after-install.tpl`, `build/linux/AppRun.sh`, since
  0.55). electron-builder 26's after-install takes the setuid bit off
  `chrome-sandbox` and installs an AppArmor profile for the launcher script,
  not the Electron binary; its AppRun adds `--no-sandbox` by itself where no
  user namespace can be made. The .deb would have lost the sandbox it has
  opened with since 0.50 (and the launcher refuses to start without one), and
  the AppImage would have opened with the sandbox off. Tests:
  `test/linux-desktop-entry.test.ts`, `test/appimage-apprun.test.ts`.
- **The after-remove script is ours** (`build/linux/after-remove.tpl`).
  electron-builder's gives `update-alternatives --remove` the link instead of
  the target and runs on upgrades too: on Fedora `dnf remove` failed the
  scriptlet and left `/usr/bin/filex-app` dangling.

## End-to-end suites

Each drives the real app with Playwright (`scripts/lib/harness.mjs`); most need
a server and credentials (`FILEX_SERVER`, `FILEX_EMAIL`, `FILEX_PASSWORD`), and
`FILEX_APP_BINARY` points them at a packaged build instead of the source tree.

| Script | What it proves |
|---|---|
| `ui-login-e2e.mjs` | Browser sign-in end to end, including the manual-code fallback |
| `signin-retry-e2e.mjs` | A sign-in that fails - a stale link, a refused code, a reload of the window - stays on the waiting screen of the same attempt; *Start again* begins a new one; *Cancel* is the only way back to the server address (issue #36) |
| `chrome-e2e.mjs` | The app's own chrome: rail, tabs, theme, scrollbars |
| `files-e2e.mjs` · `share-e2e.mjs` | Listing, upload, preview; share links |
| `share-limit-e2e.mjs` | A capped link hands out exactly that many downloads |
| `sync-e2e.mjs` | A paired folder actually syncs, both directions |
| `keep-e2e.mjs` | *Keep on this computer* from a folder's and a file's menu: one pair under the account's filex folder, files on disk without a restart, a kept parent absorbing a kept child, a server path that climbs out refused, the filex folder moved, *Keep online only* with both answers; *Sync this folder…* pairing a folder with one picked elsewhere on the disk, offered only where nothing synced covers it; *Sync this file…* keeping one file in a folder picked on the disk under its own name, its neighbour left on the server; and an account's own folder kept by itself, named after its owner, kept again after its local copy was left without a second download (makes its own fixture account: run it as the platform administrator). It holds every release: `ci.yml` runs it on every push and the release gate waits for it, on Linux (`scripts/chain/job/desktop.sh`, which starts its own server and storage), Windows x64 and Windows arm64 (`packaging/windows-lab/keep.ps1`); a pull request runs the Linux part. The build host's full chain runs the Linux script too (the `desktop` job) |
| `update-e2e.mjs` | The updater downloads and stages a newer version - and installs silently |
| `portable-e2e.mjs` | The portable `.exe` is named so it neither overwrites the installer nor carries a version; the real self-extracting `.exe` starts and loads a page; its data lands in one folder beside it; and Settings says this copy does not update itself instead of sitting at “Checking…” |
| `lang-e2e.mjs` | The language setting writes the account on the server and moves the shell and the file list; it survives a restart; a signed-out account cannot choose |
| `settings-layout-e2e.mjs` | Every segmented setting (bandwidth limits, when to sync, language, how a file opens) stays inside its card, in English and Turkish, at the window's narrowest (720 px) and at 1440: no button cut, none past the card's edge, the strip never over its description |
| `shell-e2e.mjs` | The shell windows (settings, pickers) open and answer |
| `dragout-e2e.mjs` | Dragging files OUT: what lands on this computer before an OS drag can start, that a copy goes out only on the server's word, and what still does without a server. `scripts/chain/job/desktop.sh` runs it after `keep-e2e.mjs`, so it holds every release on Linux; Windows and macOS runs of it are by hand |
| `offline-e2e.mjs` | The window without a server, through a relay the script cuts: it opens on what this computer keeps, lists only the way to it above it, opens a file and never a script, a change made meanwhile goes up when the server is back, and the window comes back by itself. `FILEX_SHOTS_DIR` saves screenshots. `scripts/chain/job/desktop.sh` runs it after `dragout-e2e.mjs`, so it holds every release on Linux |
| `offline-lang-e2e.mjs` | The same start in a language pack's language: the app is closed and started again without the server and the file list still speaks German; the kept words follow the server's, a damaged file does not keep the window from opening, and signing out leaves nothing of it. `FILEX_LANGUAGE_PACK` uses a real pack's `filex-app.json`. `scripts/chain/job/desktop.sh` runs it after `offline-e2e.mjs` |
| `search-e2e.mjs` | ⌘K "Everywhere" in the app window: the rows are exactly the server's answer; a hit downloads and drags out from its row; a drop on the palette is not an upload; with two accounts on the rail (one server, two people) one badge per account, the second person sees only what they may, another account's hit downloads and drags as THAT account, and opening it switches the rail. Needs an ADMIN (it creates its own storage, files and second user); `FILEX_SHOTS_DIR` saves two screenshots |
| `docwin-e2e.mjs` | A document window's trail in the log, on the real Electron: a torn-down, a 503, a stalled request, a console burst, a cross-site frame whose renderer is killed, the renderer crashed, the window closed - and no piece of the secrets put in those URLs and messages in the log. Starts its own server (`FILEX_BIN`) behind a proxy of its own; no window comes on screen (`pnpm e2e:docwin`) |
| `send-e2e.mjs` | "Send to filex": eight starts at once are one window with one question, Escape sends nothing, a `filex://` link never sends, a thousand long names are one selection, closing the window is a Cancel, a link in a folder brings nothing from outside it, a selection with a folder tree arrives byte for byte, two accounts are offered and the other one receives, a closed app starts with the question. Needs an ADMIN (it creates its own storage and second user); `FILEX_SHOTS_DIR` saves screenshots |
| `openwith-e2e.mjs` | A document double-clicked from outside every synced folder: second instance → editor window → server-side save → the bytes on the ORIGINAL local path change → the copy is gone after the window closes. Plus the synced-twin route, which makes no copy at all |
| `plumbing-smoke.mjs` | `app://`, preload injection and `safeStorage`, without a server |

And three that MEASURE rather than assert - they answer "is this presentable"
and "does this window offer the same thing twice", which no pass/fail can:

| Script | What it shows |
|---|---|
| `look-chrome.mjs` | Photographs every surface the app draws ITSELF - connect, waiting, rail, settings (English + Türkçe, light + dark + a palette), the folder picker, the sync-trash listing, storage connections. `LOOK_OUT` / `LOOK_TAG` name the files; `LOOK_DEAD_SERVER` adds the "can't reach the server" shot |
| `diag-chrome-metrics.mjs` | Prints the chrome's control heights, type scale and colours beside the `--fe-*` tokens they are supposed to be - the measurement behind `test/chrome-tokens.test.ts` |
| `diag-duplicates.mjs` | Lists the explorer's header cluster, its "⋯" menu, the rail and the settings surface side by side, so "two controls, one job" is read off two lists instead of remembered |


Two more, which need neither a server nor Electron:

| Command | What it proves |
|---|---|
| `pnpm test` | The parts of "Open with filex" that can lose a document, measured directly (`test/openwith.test.ts`, Node's own runner via type stripping); the notification and portable-data decisions; and `test/chrome-tokens.test.ts` - the shell's chrome states no colour of its own, sizes its controls from `--fe-h-*`, and never becomes a SECOND writer of a preference the file list already owns |
| `pnpm test:red` | ⚠ The same cases against a deliberately naive implementation (`test/openwith-naive.ts`), and **fails if any of them passes there**. A case the first draft already satisfies measures nothing while looking like it does - this repo has shipped exactly that kind of test before |

⚠ `openwith-e2e.mjs` performs the editor's save the way ONLYOFFICE's callback
does - by writing new bytes over the scratch copy through the API. The document
server itself is a separate ~2 GB service that has to reach the filex instance
over the network, and a local run has none; everything on this side of that one
POST is the real product code.

⚠ `dragout-e2e.mjs` measures everything around the OS drag - which bytes reach the
disk, a folder's ZIP, the cache making the second drag free, a small file handed
over whole on its first drag, a stand-in filled in where it landed, a drag let go
too early, a permission taken away, a sign-out, and a kept folder with no server. The OS drag loop itself is held back (`FILEX_TEST_NO_OS_DRAG`): it
cannot be driven from a script and would leave a modal drag hanging off the
machine's mouse. Letting go over the desktop is the one step a human has to do.

`dragout-folder-probe.mjs` is a diagnostic, not a suite: it drags a folder the
app has not prepared and then copies the stand-in with **Explorer's own copy
engine** (`Shell.Application.CopyHere`) rather than `fs.copyFileSync`, printing
every `[drag …]` / `[xfer …]` step. That difference is what caught the header
bug in 0.27.2 - the suite's simulated drop could not see it.

`look*.mjs` and `diag-*.mjs` are not suites - they open the app and take a
screenshot of one surface, for looking at a change rather than asserting it.
