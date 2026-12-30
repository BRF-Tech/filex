# filex desktop app

The filex explorer in its own window, with folder sync that keeps running in the
background. Windows and Linux (x64 and arm64) and macOS (Apple Silicon) - and
on every one of them there is a copy that runs without being installed.

It is the same explorer the web app and embedders use, not a separate copy. It
adds **several accounts at once**, **folders synced to your disk**, and
**staying in the tray** so that sync runs with the window closed. It is **not**
an admin console: the app opens your server's admin panel in your browser.

## In five minutes

1. **Install** it from the Microsoft Store or the Snap Store, with `snap` or
   `brew`, or download the file for your platform ([Install](#install)). Your
   server needs filex v0.11.0 or newer.
2. **Sign in**: type your server's address, sign in on the page your browser
   opens, and the browser hands the app a one-time code
   ([Signing in](#signing-in)).
3. **Keep a folder**: right-click it → **Keep on this computer**. It syncs both
   ways under one filex folder on your disk; everything else stays online-only
   in the window ([Keeping folders on this computer](#keeping-folders-on-this-computer)).

With the Office editor app (or an ONLYOFFICE Document Server) on your server,
Office documents on your own disk open in it too
([Opening documents from your computer](#opening-documents-from-your-computer)).

---

## Install

### From a store

<div class="store-badges">
<a href="https://apps.microsoft.com/detail/9PKXDJLVZWXW"><picture><source media="(prefers-color-scheme: dark)" srcset="./badges/ms-store-light.svg"><img src="./badges/ms-store-dark.svg" alt="Download from the Microsoft Store" height="52"></picture></a>&nbsp;&nbsp;&nbsp;
<a href="https://snapcraft.io/filex-app"><picture><source media="(prefers-color-scheme: dark)" srcset="./badges/snap-store-white.svg"><img src="./badges/snap-store-black.svg" alt="Get it from the Snap Store" height="52"></picture></a>
</div>

The Microsoft Store lists it as *filex File Manager* (Windows 10/11), the Snap
Store as `filex-app` (Ubuntu's App Center finds it when you search for
*filex*). Both install the same app as the downloads below and keep it up to
date themselves; the app then leaves updating to them.

### With a package manager

The desktop app is **`filex-app`** in every one of them; plain `filex` is the
[CLI](CLI.md).

| Platform | Command | Notes |
|---|---|---|
| Ubuntu and other Linux with snapd | `sudo snap install filex-app` | The Snap Store build, for x64 and arm64 (snapd picks the one for the machine). Two plugs are yours to connect, and the app asks for each only when it is needed, saying first what it allows: `password-manager-service` to keep the sign-in in your keyring, `removable-media` to sync a folder under `/media`, `/run/media` or `/mnt`. See [the plugs you connect](#the-plugs-you-connect), [the snap and the sandbox](#the-snap-and-the-sandbox), and for the nightly build [the Snap Store's channels](#the-snap-stores-channels). |
| macOS 13+ (Apple Silicon) | `brew install brf-tech/filex/filex-app` | Homebrew tap [`BRF-Tech/homebrew-filex`](https://github.com/BRF-Tech/homebrew-filex); `brew upgrade` keeps it current (the Mac app does not update itself). The app is not signed with a Developer ID, so the first launch is blocked once, as below. |
| Windows 10/11 | [Microsoft Store](https://apps.microsoft.com/detail/9PKXDJLVZWXW) - *filex File Manager* | **The one code-signed Windows build** (Microsoft signs it): no SmartScreen prompt, and the Store updates it. Beside the installer below, both read the same accounts and folders (App settings says so). |
| Windows 10/11 | `winget install BRFTech.filex-app` | The same per-user installer as the download below, for x64 and arm64 (winget picks the one for the machine), updating itself the same way. On winget since 2026-12-13; every release submits its version to `microsoft/winget-pkgs`, so `winget upgrade` can trail the GitHub Release until that pull request is merged - the app updating itself does not wait for it. The [CLI](CLI.md)'s package is `BRFTech.filex`. |

### Download

| Platform | File | What it does |
|---|---|---|
| Windows 10/11 (x64) | [`filex-desktop-x64.exe`](https://github.com/BRF-Tech/filex/releases/latest/download/filex-desktop-x64.exe) | Installer, for **your user only** (`%LOCALAPPDATA%\Programs\filex`): no administrator rights, and the app can replace its own files, so it updates itself quietly. Adds a Start-menu entry. |
| Windows 10/11 (x64) | [`filex-desktop-portable-x64.exe`](https://github.com/BRF-Tech/filex/releases/latest/download/filex-desktop-portable-x64.exe) | **Portable** - nothing is installed. Run it from anywhere: a USB stick, `Downloads`, a work machine you may not install software on. It keeps its files in a `filex-data` folder beside itself ([Portable](#portable-windows)). |
| Windows on Arm (arm64) | [`filex-desktop-arm64.exe`](https://github.com/BRF-Tech/filex/releases/latest/download/filex-desktop-arm64.exe) · [`filex-desktop-portable-arm64.exe`](https://github.com/BRF-Tech/filex/releases/latest/download/filex-desktop-portable-arm64.exe) | The same installer and portable copy for arm64: no emulation, and the sync engine inside is arm64 too. An installed copy updates itself to the next arm64 build. |
| Linux (any, x64) | [`filex-desktop-x86_64.AppImage`](https://github.com/BRF-Tech/filex/releases/latest/download/filex-desktop-x86_64.AppImage) | **Portable** - no installation. `chmod +x` and run. On Ubuntu 23.10 and later it needs a one-time step first: [AppImage on recent Ubuntu](#appimage-on-recent-ubuntu). |
| Debian / Ubuntu (x64) | [`filex-desktop-amd64.deb`](https://github.com/BRF-Tech/filex/releases/latest/download/filex-desktop-amd64.deb) | System-wide install (package `filex-app`), appears in your applications menu. |
| Fedora / openSUSE (x64) | [`filex-desktop-x86_64.rpm`](https://github.com/BRF-Tech/filex/releases/latest/download/filex-desktop-x86_64.rpm) | The same, as an RPM (package `filex-app`). |
| Linux (arm64) | [`filex-desktop-arm64.AppImage`](https://github.com/BRF-Tech/filex/releases/latest/download/filex-desktop-arm64.AppImage) · [`filex-desktop-arm64.deb`](https://github.com/BRF-Tech/filex/releases/latest/download/filex-desktop-arm64.deb) · [`filex-desktop-aarch64.rpm`](https://github.com/BRF-Tech/filex/releases/latest/download/filex-desktop-aarch64.rpm) | The same three for arm64, each updating itself from its own arm64 feed. The AppImage needs the same [one-time step on recent Ubuntu](#appimage-on-recent-ubuntu). |
| macOS 13+ (Apple Silicon) | [`filex-desktop-arm64.dmg`](https://github.com/BRF-Tech/filex/releases/latest/download/filex-desktop-arm64.dmg) | Drag to *Applications*. **Unsigned** - see the first-launch note below. Intel Macs: no build; the web app works there. |

Which one is yours: `uname -m` on Linux (`x86_64` is x64, `aarch64` is
arm64), Settings → System → About → *System type* on Windows. The web app's
offer of the desktop app and [filex.sh](https://filex.sh/#downloads) read it
from the browser (Chromium-based browsers name the processor, Firefox on Linux
says `aarch64`); where the browser does not say (Safari, Firefox on Windows),
the x64 file is offered with the arm64 one beside it.

```bash
# Debian / Ubuntu
sudo apt install ./filex-desktop-amd64.deb      # arm64: ./filex-desktop-arm64.deb

# Fedora / openSUSE
sudo dnf install ./filex-desktop-x86_64.rpm     # arm64: ./filex-desktop-aarch64.rpm
                                                # openSUSE: sudo zypper install ./filex-desktop-x86_64.rpm

# Anything else
chmod +x filex-desktop-x86_64.AppImage          # arm64: filex-desktop-arm64.AppImage
./filex-desktop-x86_64.AppImage
```

On Linux the installed app's command is **`filex-app`** - `filex` is the
[CLI](CLI.md).

```powershell
# Windows, nothing installed: put the .exe where you want it and run it.
# The folder it makes beside itself is the whole of what it leaves behind.
.\filex-desktop-portable-x64.exe
```

> ⚠ **The downloads are not code-signed yet** (the Microsoft Store build is:
> Microsoft signs it). Windows SmartScreen will show
> "Windows protected your PC" - *More info* → *Run anyway*. To be certain of
> what you downloaded, check it against `checksums.txt` on the release.
>
> ⚠ **macOS, first launch.** The app is not signed with a Developer ID, only
> *ad-hoc sealed*, so a downloaded copy is blocked once: open **System Settings →
> Privacy & Security → Open Anyway** (older versions: right-click → *Open*).

**Server requirement:** filex **v0.11.0 or newer**. The app signs in through two
endpoints older servers do not have, and says so rather than failing silently.

---

### AppImage on recent Ubuntu

On Ubuntu 23.10 and later (24.04 LTS included, and the distributions built on
them) the AppImage needs two things before it opens. The `.deb` needs neither,
so on Ubuntu it is the simpler choice.

1. **FUSE 2.** An AppImage mounts itself with FUSE 2, which Ubuntu no longer
   installs by default (since 22.04). Without it nothing opens; from a terminal
   it says `dlopen(): error loading libfuse.so.2`.

   ```bash
   sudo apt install libfuse2t64     # Ubuntu 24.04 and later; on 22.04: libfuse2
   ```

2. **Room for Chromium's sandbox.** The app's pages run in Chromium's sandbox,
   built from user namespaces, and since 23.10 Ubuntu lets a program create
   them only if an AppArmor profile allows it
   (`kernel.apparmor_restrict_unprivileged_userns=1`). The `.deb` and the `.rpm`
   carry a setuid helper (`chrome-sandbox`) instead; an AppImage cannot. This
   profile gives that one permission to the AppImage, and only to a file named
   like it in a home folder:

   ```bash
   sudo tee /etc/apparmor.d/filex-appimage > /dev/null <<'EOF'
   abi <abi/4.0>,
   include <tunables/global>

   profile filex-appimage @{HOME}/**/filex-desktop-*.AppImage flags=(unconfined) {
     userns,
     include if exists <local/filex-appimage>
   }
   EOF
   sudo apparmor_parser -r /etc/apparmor.d/filex-appimage
   ```

   It is read again at every boot. The image can live in any folder under your
   home under its release name (`filex-desktop-x86_64.AppImage` or
   `filex-desktop-arm64.AppImage`), which its updates keep. To take the profile
   away again:
   `sudo apparmor_parser -R /etc/apparmor.d/filex-appimage && sudo rm /etc/apparmor.d/filex-appimage`.

**Without the profile the app says so itself.** Every Linux build starts
through a small launcher (`filex-app`; the Electron binary beside it is
`filex-app-bin`) that checks the sandbox can be built (not in the snap:
[the snap and the sandbox](#the-snap-and-the-sandbox)). When it cannot, the
launcher shows these steps - in a window where zenity or kdialog is installed,
and in the terminal in any case - and exits with code 78; the app does not
open. The same holds for an AppImage added to the menu by AppImageLauncher,
Gear Lever or appimaged: neither the menu entry they copy from the image nor
the image's own entry point (`AppRun`, which passes on exactly the arguments it
was given) switches the sandbox off.

> ⚠ Starting the app with `--no-sandbox` yourself also opens it, and is not a
> fix: it switches the sandbox off, so a page that got the better of the viewer
> would run with your account's access to your files and to the tokens the app
> holds. The launcher passes a `--no-sandbox` you typed through and, outside
> the snap, never adds one. Use the profile, or the `.deb`.

### The snap and the sandbox

The snap starts the app with Chromium's own sandbox switched off
(`--no-sandbox`) and relies on snapd's strict confinement instead: an AppArmor
profile, a seccomp filter and a mount namespace of its own around the whole
app. There is nothing to connect for it, and the launcher checks nothing in the
snap.

The confinement keeps the app, all of it, away from the rest of the system,
but does not wall the pages the app shows off from the app itself. A page that
got the better of the viewer would have what the app has inside the snap: the
files in your home folder that the `home` interface reaches, the network, and
the tokens the app holds. In the `.deb`, the `.rpm` and the AppImage each page
also runs in Chromium's sandbox, with none of that. If the difference matters
on your machine, install the `.deb` or the `.rpm`. Why the snap is built this
way:
[CONTRIBUTING.md → Desktop snap without Chromium's sandbox](CONTRIBUTING.md#desktop-snap-without-chromiums-sandbox).

The snap is built on `core24` (Ubuntu 24.04) with Snapcraft's GNOME extension,
for x64 and arm64. Its first install also brings the GNOME 46 runtime
(`gnome-46-2404`), the graphics libraries (`mesa-2404`) and the GTK themes
(`gtk-common-themes`), which other snaps share. The window opens through X11
(XWayland on a Wayland desktop). Every release installs the snap on x64 and
arm64 Ubuntu 24.04 machines and checks this confinement before it publishes.

#### The plugs you connect

Three of the snap's plugs reach more than the app's own files, so connecting
them is your choice and the Snap Store does not connect them for you. For the
first two the app asks snapd whether it is connected (`snapctl is-connected`)
and, when it is not, says what connecting it allows before it shows the command:

| Plug | What connecting it allows | When the app asks |
|---|---|---|
| `password-manager-service` | filex keeps your sign-in tokens encrypted in the system keyring (GNOME Keyring or KWallet). The plug gives the snap access to the secrets stored in your keyring, and other apps that can reach your keyring can also read the secrets filex puts there. | Before the first sign-in. Without a keyring filex keeps no sign-in at all (never on disk in plain text), so the sign-in window explains this and shows the command instead of starting a sign-in. |
| `removable-media` | filex reads and writes every folder under `/media`, `/run/media` and `/mnt`, not only the one you chose. | When you choose a folder there to sync into: a folder in *App settings → Synced folders*, the filex folder that *Keep on this computer* asks for, or a new place for it ([The filex folder on this computer](#the-filex-folder-on-this-computer)). Nothing is paired or moved; the message says what the plug allows and has a button that copies the command. |
| `camera` | An app you allowed to ask for pictures (`ui:camera`) can have you take them in filex's camera dialog. | It does not: until the plug is connected the dialog says that no camera was found. |

```bash
sudo snap connect filex-app:password-manager-service   # then restart filex
sudo snap connect filex-app:removable-media            # then choose the folder again
sudo snap connect filex-app:camera                     # then open the camera again
```

The command the app shows names the snap as snapd runs it, so a parallel
install (`filex-app_beta`) gets its own name. When snapd says the keyring plug
is connected and the keyring still does not answer, the sign-in window says to
start or unlock the keyring instead. When snapd gives no answer, the sign-in
window shows the command and a folder is paired as chosen.

### The Mac App Store copy

In preparation; it is not in the store yet. It runs on Apple silicon and Intel,
and in Apple's App Sandbox, which decides what it can do:

| | The `.dmg` | The App Store copy |
|---|---|---|
| Browsing, search, uploads, previews, notifications | Yes | Yes |
| Synced folders | Any folder | The folders you pick in the dialog, also after a restart |
| Updates | You download them | The App Store installs them |
| Taking pictures for an app you allowed | Yes, macOS asks once | Yes, macOS asks once |
| Opening documents from Finder | Yes | No |
| Mounting the server as a drive | Yes | No |
| Dragging a large file out in one go | Yes | filex fetches it first, then you drag it |
| The `filex` command | Install the [CLI](CLI.md) | Install the [CLI](CLI.md) |

⚠ **Not yet measured on a Mac.** Whether the sync engine reaches the folders you
pick, now and after a restart, is what Apple's documentation leaves open; it is
measured before this copy goes to the store.

Signing out, or choosing another filex folder, gives up the access to folders
nothing else syncs: after signing in again you pick them again.

The two keep separate accounts and settings. Do not sync the same folder with
both.

### The Snap Store's channels

`sudo snap install filex-app` follows `stable`. The other channels are there to
try what comes next:

| Channel | What it serves | What puts it there |
|---|---|---|
| `stable` | The release. | Every release, x64 and arm64. |
| `candidate` | The release - the same revision as `stable`. | Every release, with `stable`. |
| `beta` | The release - the same revision as `stable`. | Every release, with `stable`. |
| `edge` | The newest build: the release on the day it ships, then the **nightly** build of each change that passed the full test matrix, x64 and arm64. | Every release, and every night whose change passed (both on GitHub's runners). |

```bash
sudo snap install filex-app --edge              # a new install, on edge
sudo snap refresh filex-app --channel=edge      # an installed copy, onto edge
sudo snap refresh filex-app --channel=stable    # back to the release
```

> ⚠ A nightly build is **not supported**: it is the tip of the source after its
> tests passed, nothing more. Its version says which commit it is
> (`0.57.0-nightly.20261014+2ca25999`: the next minor, the night, the commit;
> `snap info filex-app` lists it). Your settings and the folders you sync are
> kept when you move between channels, but a nightly may change them in a way
> the release cannot read back: try it on a copy of your data, not the only
> one. The same night's desktop packages for Windows, macOS and Linux are on
> [filex.sh/nightly](https://filex.sh/nightly/), and the server side has
> nightly images too: [Installation → Nightly builds](INSTALLATION.md#nightly-builds).

### On a phone or a tablet: the web app

There is no desktop app for a phone: on Android, an iPhone or an iPad, filex
is the web app (Android also has an app of its own, in beta - below), which installs like an app - an icon on the home screen, a
window of its own with no address bar (the manifest's `standalone` display),
and its notifications. An instance with its own branding installs under its
own name and accent colour, with its logo as the icon when the logo is a
picture (uploaded, or at a public address), so two filex servers on one phone
are two apps you can tell apart ([The installed app](CONFIGURATION.md#the-installed-app-pwa)).
Where a computer is offered the desktop app, a phone
gets a band at the bottom of the sign-in page and the file list (which makes
room for it) offering the web app; a phone is never offered the desktop app.
On a branded instance the band and the settings row say the instance's own
name where the steps below say filex, and the band shows the icon the home
screen will get.

On Android there is also an app of its own, in beta:
[filex for Android](https://github.com/BRF-Tech/filex-mobile) - your server on your phone,
with a fingerprint lock, offline files and Share to filex, installed with Obtainium or
the APK; it needs filex 0.54.0 or later. Versions after 0.2.0-beta.2 can sign in by
scanning a code: **User settings → Devices → Connect a phone**, in the browser
([how it works](BACKEND.md#connecting-a-phone-with-a-qr-code)). What the app sends and to
whom is on [its privacy page](MOBILE-PRIVACY.md). The rest of this section is the web app.

- **Android** (Chrome, Edge, Samsung Internet): **Install filex as a web app
  → Install** opens the browser's own install dialog. A browser offers that
  only once it judges the site worth it (Chrome: a tap and about 30 seconds on
  the site, on any visit); until then the band names the menu item (*Install
  app* or *Add to Home screen*), and it becomes the **Install** button the
  moment the browser offers one. Firefox never offers it to a page, so there
  the menu's way stays.
- **iPhone and iPad** (iOS 16.4 or later, any browser): no browser offers an
  install to a page, so the band says how: **Share** (on iOS 26: **⋯** first)
  → **Add to Home Screen** → **Add**. On iOS 26 leave **Open as Web App** on,
  or the icon opens a Safari tab, which cannot show notifications.
- **×** on the band closes it for good, on every device you sign in on; the
  desktop app's reminder on a computer is a separate one. The offer stays in
  the account menu's **User settings → Preferences → This device → Install as
a web app** while
  the browser can install.
- **Once installed**, nothing is offered on that device, in the installed app
  or a browser tab (the browser stops offering it, and filex remembers the
  install in that browser until the browser offers it again).

**Notifications on a phone.** While filex is open - a tab or the installed
app - a new row in the bell raises a notification once you allow it in
**User settings → Notifications → This device** ([browser notifications](NOTIFICATIONS.md#browser-notifications)).
With filex closed, **Push notifications on this device** in the same pane
carries them on ([Web Push](NOTIFICATIONS.md#web-push)). On an iPhone or iPad
both work only in the app added to the Home Screen (iOS 16.4 or later), never
in a Safari tab, and the permission is asked there, from that button.

## Signing in

You are **not** asked for a password in the app. It opens your server's own
login page in your browser, and your browser hands back a one-time code - so
Keycloak, OIDC, passkeys, MFA and corporate SSO work exactly as they do on the
web, often on a session your browser already has (a login form inside the app
could only take a username and password).

1. Type your server address (e.g. `https://files.example.com`, or
   `https://example.com/filex` for a filex [served under a
   sub-path](DEPLOYMENT.md#serving-filex-under-a-sub-path) - every request the
   app makes keeps the path). An address pasted from the browser's address bar
   works too: the page part (`/admin/login`, `/drive/explore`) is dropped, the
   server's own path is not.
2. Your browser opens; sign in however that server expects.
3. The browser hands the app a one-time code and you are in.

The app assumes HTTPS: an address typed without a scheme gets `https://`.
To connect over HTTP on a trusted network (since 0.69,
[GitHub #173](https://github.com/BRF-Tech/filex/issues/173)), enter the full
address, for example `http://192.168.1.20:8080`, and confirm **Allow HTTP** in
the warning the app shows over its window. This exception accepts only an IPv4
address written as such in `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16` or
`100.64.0.0/10`; `http://localhost` and `http://127.0.0.1` connect without the
question, and any other address on HTTP - a host name, an IPv6 address, a
public IPv4 address - is refused. The answer applies to that connection and its
future syncs. HTTP leaves sign-in traffic and file contents unencrypted.

**If nothing opens, or the browser cannot get back to the app** - a locked-down
machine, a portable browser the OS has no handler for, or you finished signing
in on your phone - the waiting screen shows a copyable address, and the browser
shows a code you can type into the app by hand.

**If a sign-in fails, you stay where you were.** A sign-in link from an earlier
attempt, or a code the server refuses, leaves the app on the waiting screen of
the current attempt - address and code box still there - with what happened
written under them. A refused code cannot be used again (so a code cannot be
guessed by repeating), and **Start again in the browser** begins a new attempt
for the same server. Clicking the tray or Dock icon, or starting the app again
while it waits, keeps that screen too. **Cancel** is the one way back to the
server address.

**A server with a self-signed certificate.** The app checks the server's
certificate against the system's store, so the way that keeps the check on is to
trust that certificate on this computer. Where that is not an option, open
**Advanced** under the address and tick **Skip certificate verification
(insecure)** before you start: your browser asks about the same certificate on its
own. It belongs to that account, and *App settings → Accounts* has the same switch
on every account.

> ⚠ **Not safe, and not recommended.** Anybody who can get between this computer
> and the server can pose as it: read and change what crosses, and take your
> session. Apply it only if you know what you are doing.

- The sync engine follows the switch at once. The window keeps the answer it
  already gave for that server until filex restarts, in both directions, and
  Settings says so and offers **Restart now**. A certificate let through stays
  let through until then.
- If a sign-in was refused for the certificate, ticking the box needs that restart
  too: the app says so before it opens the browser.
- It holds for the host, not the address: a second filex on another port of the
  same machine goes unchecked too.
- A [drive](#mounting-the-server-as-a-drive) follows it from the next time it is
  attached.

Add more accounts with **+** on the left rail; switch between them by clicking.

**Signing in again** to the same server as the same person (with **+**) replaces
that account's credential and keeps everything else - its synced folders, its
filex folder, its place on the rail - and its sync restarts with the new
credential.

**Sign out** (*App settings → Accounts*) forgets the account on this computer and
stops its sync at once; the files stay where they are, on both sides. Since
0.70 it also ends the account's key on the server, so it no longer stays in
your token list; a server from before 0.70, or one the app cannot reach at
that moment, keeps the key listed until you delete it there. Signing
in afterwards makes a new account here, and you keep its folders again from the
explorer. To get a working credential back, use **Reconnect** (below) instead.

### Signed out by the server

When the server stops accepting this computer's credential - an admin revoked
the token, it expired, or the password was changed with **Also sign out connected
phones and computers** ticked - the app stops asking: the account's sync stops (the
engine exits instead of retrying every 30 seconds), its bell is no longer
polled, and it stays that way after a restart. You are told once, with a
notification; the rail shows a red dot on the account, and its file view reads
**Signed out of &lt;server&gt;** with two buttons:

- **Reconnect** opens the same browser sign-in for the same server. Sign in as
  the same person and the account gets its new credential and keeps its synced
  folders and its filex folder; sync picks up where it stopped. The same button
  is on the account in *App settings → Accounts*.
- **Sign out** forgets the account, as above.

⚠ A computer connected with an app from before 0.49 is not signed out by a
changed password: its key looks like any other API key. Delete that key under
*User settings → API keys*, or sign the app out and in once.

A stolen computer: change the password with **Also end all other access** ticked.
It ends the app's sign-in and every key that computer may hold
([what ends a sign-in](BACKEND.md#what-ends-a-sign-in)).

### The token the app is given

Signing in gives the app a **personal** API token (kind `user`, see
[MCP.md → Token kinds](MCP.md#token-kinds---user-vs-app)) that acts as you: its
scopes are `read,write,delete`, or `read,write` for a **viewer** account - never
`admin`. It appears in your token list as *filex desktop - &lt;system&gt;
(&lt;computer name&gt;)*, for example *filex desktop - Windows (OFFICE-PC)*
(since 0.70; before, and on an older server, *filex desktop -
&lt;platform&gt;*); revoking it there signs that copy of the app out.

It also carries **`comments:rw`**, so the app reads, adds and deletes comments
as the browser does (the account's own `comments.write` still decides). Other
API keys and agents' tokens hold comments only at `read` unless given more
([RBAC.md → Permissions with a level](RBAC.md#permissions-with-a-level-comments));
the desktop pairing is the one token minted with it unasked. The token's
**Actions → Comments: read only** on the API keys page in your browser makes
that desktop read comments only.

A viewer's desktop carries `write` because changing the account itself - the
profile, the password, two-factor - needs a token's `write`
([RBAC.md → API tokens](RBAC.md#api-tokens-verbs-on-every-surface)), so its
account menu saves what the web app saves. It changes no file: the viewer role
still refuses every write, link and grant, and the API keys page still mints
only `read` for a viewer.

Only your **signed-in browser session** can finish the pairing.
`POST /api/auth/desktop/complete` answers `403` with `reason:
"session_required"` to any API token of either kind, and parks nothing - so no
token can mint a wider one for its owner, or turn an integration's token into a
person's.

**The token is made when the app collects it**
(`POST /api/auth/desktop/exchange`), not when the browser finishes: a sign-in you
abandon before the app gets its code leaves no token behind. (Before 0.63 the
browser's half made it, and an abandoned pairing left one in the token list.)

Other apps sign in to filex the same way, with a redirect to their own address
instead of the deep link, and one more step on the same page: you are asked
**Connect &lt;app&gt; to filex?** and answer **Allow** or **Cancel**
([INTEGRATION.md → Connecting an app with Allow](INTEGRATION.md#4h-connecting-an-app-with-allow)).
The desktop app is not asked: its code comes back to your own computer.

**Pairings from older versions are not converted on upgrade:**

- **Made before 0.43.0, it holds an `app` token**: the window answers `403`
  (`app_token`) on its API keys, S3 keys, SSH keys and NFS exports panels, and
  the explorer hides **Recent**, **Starred** and **Shared with me**. **Sign in
  again** to the same server as the same person (with **+**; the account keeps
  its synced folders), then revoke the old *filex desktop* entry on the API
  keys page in your browser - the app forgets the old token, but nothing
  revokes it on the server. Or an admin hands the existing token back to its
  person with no new sign-in (the command below).
- **A viewer's pairing made before 0.49.0 holds a `read` token**: its account
  menu answers 403 on a save until the app signs in again - **Reconnect** on
  the account in *App settings → Accounts*.

```bash
curl -X PATCH https://files.example.com/api/admin/ai-tokens/42 \
  -H 'Content-Type: application/json' -b cookies.txt -d '{"kind":"user"}'
```

---

## Opening and previewing files

**Office documents open in the app**, in the editor the web app uses: the
Office editor app, or ONLYOFFICE when your server has a Document Server
([Office editing](ONLYOFFICE.md)).

**Each document opens in its own window**, one per document, titled with the
file's name; the explorer window stays where it is, and the documents are
separate windows in the taskbar.

**Single click or double click.** By default a single click **selects** and a
double click **opens** (Enter opens the selection), as in a desktop file
manager; **User settings → Preferences → This device → Open files with** (the
avatar) switches between *Double-click* and *Single-click* - for this
computer. A touchscreen tap always opens, and the checkbox always
selects.

**Open in new tab** opens the file in your **browser**, on your server's own
editor page (`/files/edit`): the app has no browser tab, so the link is
resolved against your server, not the app's internal `app://filex` origin.

**Images, video, audio and downloads** work as they do on the web. A `<img>`,
`<video>` or download link cannot carry an `Authorization` header, so the app
attaches the account's bearer to the requests it makes to that account's own
server - and to no other origin.

---

## Searching everywhere (⌘K)

**Ctrl+K** (⌘K on a Mac) opens the web explorer's palette, and its
**Everywhere** group searches file names **and contents** across every drive
the account can reach - the server's full-text index
([Search](SEARCH.md#which-explorer-box-asks-what)), not only the folder on
screen. Each result names its drive and folder; a content match shows the line
it was found in. A result is something to act on:

- **Click it** (or Enter) - the app goes to its folder with the row ticked, and a
  file opens in its own window, as a double-click would.
- **The download button** on the row saves it without opening anything; a folder
  arrives as one `.zip`.
- **Drag it** out onto the desktop or into a folder, as from the file list
  ([Dragging files out](#dragging-files-out)), folders included.

**Every account on the rail is searched at once**, each as **that** account:
nobody sees a file they could not open in their own account. The results are
grouped under one badge per account - the server's name (or address), the
email signed in there, the account's rail colour - with the account you are
looking at first, and a result opens, downloads and drags with its own
account's sign-in. Opening one switches the rail to it. A signed-out account is
left out until you reconnect it.

Recent and Starred are in the left panel, as on the web.

---

## Opening documents from your computer

Double-click a file **on your own disk** and it opens in an app one of your
filex servers runs: a Word, Excel or PowerPoint file - or a CSV - in the office
editor, with no Office installed on this computer, and every other kind an app
on your servers opens, in that app. A server with an app that opens Photoshop
files opens a `.psd` from your desktop.

**The kinds filex handles** are not a list the app keeps:

- **Office documents** - `.docx` `.doc` `.xlsx` `.xls` `.pptx` `.ppt` `.odt`
  `.ods` `.odp` `.rtf`, and `.csv` - which every install declares to the
  operating system, and which open where a server has the Office editor app or
  an ONLYOFFICE Document Server. A `.csv` opens in the spreadsheet editor, and
  a save as CSV comes back in the file's own dialect
  ([ONLYOFFICE.md → CSV files](ONLYOFFICE.md#csv-files)).
- **Every kind an app on one of your servers opens** in its own interface
  (its `viewer` views - what an administrator granted as `ui-viewer:.<ext>`,
  [APP-PLUGINS-API.md](APP-PLUGINS-API.md)), unless an administrator switched
  the app off for that kind in Default apps
  ([APP-PLUGINS.md → Default apps](APP-PLUGINS.md#default-apps-which-app-opens-a-file-and-which-draws-its-thumbnail)).
  An app installed on a server adds its kinds; one removed takes them away; an
  account signed out or removed from this computer takes its server's with it
  ([below](#which-kinds-open-with-filex-and-where)).

**Which editor opens an office document** is your server's ([Office editing](ONLYOFFICE.md)):

| The server has… | The window opens |
|---|---|
| an ONLYOFFICE Document Server that answers | what the web app opens for that type: its ONLYOFFICE editor, or the app an administrator put first ([APP-PLUGINS.md → Default apps](APP-PLUGINS.md#default-apps-which-app-opens-a-file-and-which-draws-its-thumbnail)) |
| no Document Server, and the **Office editor app** | the app's editor, for every type in the list above (`/files/edit?…&app=office-editor/editor`) - even where a person or an administrator once picked filex's own viewer, which cannot edit an office document without a Document Server. An app an administrator switched off for a type stays off. |
| neither | nothing: filex says that none of your servers opens that kind ([below](#which-kinds-open-with-filex-and-where)) |

Any other kind opens in the app you chose for it - **Always open with** in the
browser is your account's choice, and this app follows the same one - or,
without a choice, in the first app the server's Default apps list for it
(`/files/edit?…&app=<app>/<view>`). A choice of an app an administrator
switched off for the kind, or of filex's own viewer (which edits nothing), is
kept but not followed here. The round trip below is the same for every kind.

### Which kinds open with filex, and where

The app asks every server it is signed in to which kinds of file its apps open
(`GET /api/files/plugins/actions`, with the capabilities), when it starts,
when an account is added, removed or signed out, when its window comes to the
front (at most every five minutes), every half hour, and right before a
double-click of a kind it has not asked about in the last minute. A server
that does not answer keeps what it said last - "could not ask" is not "opens
nothing".

| Your servers… | A double-click on such a file |
|---|---|
| one of them opens the kind | opens it there |
| the file is inside a folder you keep on this computer | opens its twin, on the server that folder syncs with |
| more than one opens it | asks where - one button per server (*Document Server on files.example.com*, *Design on files.example.com*) - with **Always open .psd files there**. The remembered answer is followed while that server still opens the kind the same way, and asked again once it does not. *App settings → Open documents with filex → Forget my answers* clears them. |
| none opens it | says so: *None of your filex servers opens .psd files*, the kinds they do open, and a server that could not be asked. Nothing is copied anywhere. |

**How the operating system learns the kinds** depends on what it lets a
running app do. filex is only ever **added** to "Open with" - it never takes a
kind from the app that opens it today, and becoming the default stays your
choice ([below](#making-filex-the-app-that-opens-them)). On a desktop where
nothing else opens a kind at all, filex is simply the only app offered for it.

| | While the app runs | What is declared when the package is built |
|---|---|---|
| **Windows** (installer) | The kinds are added under your own registry hive - a ProgId of filex's own (`filex.AppDocument`), the kind's `OpenWithProgids` and `Applications\filex.exe\SupportedTypes` - and taken back when no server opens them; Explorer is told at once (`SHChangeNotify`). The first run after a start writes them again, so an update or a registry cleaner cannot leave them behind. Uninstalling filex removes them all. | The office documents |
| **Windows** (portable `.exe`) | Nothing: the portable copy leaves no trace on the computer. A file dropped on it, or opened with it, still opens on the server that opens its kind. | - |
| **Linux** (`.deb`, `.rpm`, AUR, AppImage) | A hidden entry in your own applications folder (`~/.local/share/applications/filex-app-openwith.desktop`; an AppImage's own `filex-appimage.desktop`) names the kinds' media types. An extension the system has no type for gets one of filex's own (`application/x-filex-<ext>`, in `~/.local/share/mime/packages/`), always at a lower weight than a system type, so no file the system already types changes hands. Removing the `.deb` or `.rpm` removes both files from every home. | The office documents |
| **macOS** | Nothing - a Mac app's document types are fixed in the package. | The office documents, and every kind the app store's apps open, at rank *Alternate* |
| **Microsoft Store** | Nothing - a Store package's registry writes are private to it. | The same |
| **Snap** | Nothing - a strict snap writes nowhere outside its own folders. | The same, by the media types a desktop gives them. A kind the system has no type for (a snap cannot define one) is not in a snap's "Open with". |

Where a Linux desktop gives an extension more than one media type - `.otf` is
both a font and an OpenDocument formula template - filex is listed for the
ones the app says it opens (its own `applies.mime`), so a font app is not
offered for formula templates; an app that names no type gets every one, as
nothing tells them apart. The snap's list follows the same rule.

The kinds a package declares come from the app store's signed catalog
(`apps.filex.sh`), read when the release is built: a kind of an app that is
not in the store - one an administrator installed from its own repository -
reaches "Open with" on Windows and Linux only, though a file of that kind
opened with filex in any other way still opens on the server that has the app.

**Known limits:**

- Removing the `.deb` or `.rpm` cleans the default data folder of every home
  (`~/.local/share`). Someone who moved theirs with `$XDG_DATA_HOME` keeps the
  two files there - `applications/filex-app-openwith.desktop` and
  `mime/packages/filex-app-openwith.xml` under it. The entry is ignored once
  the app is gone (`TryExec`); remove both and run `update-mime-database` on
  that `mime` folder to clear them.
- An AppImage has no uninstaller. Deleting the image leaves its hidden entry
  (`~/.local/share/applications/filex-appimage.desktop`, ignored from then on)
  and, when it defined types of its own,
  `~/.local/share/mime/packages/filex-appimage.xml`, until you remove them.
- That a hidden entry is offered under "Open with" was measured with GLib
  (GNOME Files, `gio mime`). KDE Plasma's dialog has not been measured.

**What App settings shows:** *Open documents with filex* has a line *Kinds filex
opens: N, from the apps on your servers*, the list behind it (*.psd - Design
on files.example.com*), when the servers were last asked, any that did not
answer, and **Refresh**, which asks them again and tells the system at once.

### What happens to the file

Three things can happen, and filex picks the right one per document:

| The document is… | What filex does |
|---|---|
| inside a folder you **keep on this computer** | Opens its twin on the server directly. Nothing is copied. Saving goes to the server, and sync brings it back down to that same file - the one on your disk. |
| in a vault that [`filex vault mount`](CLI.md#filex-vault-mount) has open | Does not open it, and says why: the copy on the server would not be encrypted. Open it in a program on this computer, or open the vault in the filex window. |
| anywhere else | Copies it to a hidden working folder on your account (`<storage>://.filex-open`), opens that, and **writes every save back over your original file** - as long as it is still the version filex last read or wrote ([below](#when-the-file-changes-while-it-is-open)); a save in another format - an old `.doc` saved as DOCX - goes beside it instead ([below](#a-save-in-another-format)). When you close the window the copy is deleted. (The server allows only this round trip's writes in that folder: [BACKEND.md → Names filex keeps for itself](BACKEND.md#names-filex-keeps-for-itself).) |

**A large file** goes the way the explorer sends one: from 8 MiB up in parts,
over the server's staged upload ([UPLOADS.md](UPLOADS.md)), and comes back in
ranged parts. A dropped connection costs one part - the app asks the server
where it got to and goes on from there - and a file saved again while it is
coming back is taken whole, never half old and half new. The largest file is
the server's own upload limit (`max_upload_size`, 5 GB unless an administrator changed it - `upload_limit_mb` in its
capabilities); a bigger one is refused before anything is sent. Neither way
holds the whole file in memory: it goes up read from your document one part
at a time, and a save comes back written straight to a file in the app's own
data folder (`openwith-spool`, emptied at every start - it needs free space
for the file's size), checked against its SHA-256 as it replaces your
document. If you save the document again while it is going up, that upload is
dropped and the document is sent again, so the copy on the server is always
one version of it, never half of each. A file of 8 MiB or less goes in one
request.

When it works on a copy, a strip along the bottom of the editor window names the file
on your disk that saves are landing on, for as long as the window is open.

**The copy is cleaned up** when the editor window closes, after a short wait:
ONLYOFFICE writes its last save about ten seconds *after* the editor
disconnects. The Office editor app saves when you press Save (Ctrl+S, ⌘S on a
Mac) and every ten minutes while there are changes; closing its window with
changes it has not saved yet asks first: **Close without saving** drops them,
**Keep editing** goes back to the document. Deleted copies land in your account's trash like anything else you
delete, and age out under the same retention policy.

**If filex is closed or crashes while a document is open**, the next start
deals with the copy. An edit that never reached your disk is saved *beside*
your document as `report.filex-recovered-<time>.docx`, and you are told - never
over your file, which may have moved on in the meantime.

**If a save cannot be written back** - the document is locked by another
program, or its folder turned read-only - a notification and a dialog say so
and name the file that holds your edit. A save never fails silently.

### A save in another format

Neither ONLYOFFICE nor the Office editor app saves a Word 97, Excel 97 or
PowerPoint 97 file: an edited `rapor.doc` comes back as **DOCX**, an `.xls` as
XLSX, a `.ppt` as PPTX (and a Document Server set to
`assemblyFormatAsOrigin: false` saves an ODF file as OOXML too;
[ONLYOFFICE.md → A save in another format](ONLYOFFICE.md#a-save-in-another-format)).
Your `rapor.doc` is **never written** with them - a DOCX under a `.doc` name is
a file some programs open and some refuse. Instead:

| | |
|---|---|
| **The first save** | goes **beside** the document as `rapor.docx`, in the same folder - or, when that name is taken (an earlier edit of the unchanged `rapor.doc`, a file of your own), the next free name, `rapor (2).docx`; nothing is replaced. A notification says *Your edit was saved as rapor.docx*, and the strip under the editor names the file later saves go to. |
| **Every later save** of that window | goes to **that same** `rapor.docx`, not a new file, while it is still what filex wrote there. Changed in another program meanwhile, it is not written over: the save goes beside it as `rapor.filex-conflict-<time>.docx`, and the saves after it follow. |
| **A `.csv`** | saved as CSV goes over the `.csv` itself, like any save over its document. Saved as a spreadsheet (a server that sends one back), it goes beside it as `Tablo.xlsx`. |

When the window closes, the notification names the file that holds the edit
(`rapor.docx`). The copies on the server - the working copy and the saves
beside it - go with the session; after a crash, a save that never came home is
put beside the document as `rapor.filex-recovered-<time>.docx`.

The server writes such a save beside its working copy
(`.filex-open/<session>-rapor.docx`): a Document Server's every save as a new
file there (`<session>-rapor (2).docx`, …), the Office editor app's later
saves over the one its first save made. The desktop finds either in the
working folder's listing and brings the newest home to the same `rapor.docx`.
A server older than 0.51 writes it over the working copy instead; the app
tells it by its bytes (a zip under a `.doc` name) and puts it in the same
place.

### When the file changes while it is open

Something else may rewrite the document while filex has it open: an agent, a
script, another editor, a sync client. filex watches the file (its folder, so
a program that saves through a temporary file renamed over the document is
seen too; on a drive that sends no change events the check every 2.5 seconds
finds it), and **never writes a save over a version it did not see**:

| In the filex window… | What happens |
|---|---|
| nothing unsaved | The new version is loaded into the editor, and a note says *The file was updated outside filex; the new version is loaded.* |
| changes of your own (or a save filex is holding) | You are asked which version stays: **Keep the outside version** - your changes in filex are dropped and the new version is loaded; **Write mine** - your version replaces it when it is saved; **Keep both** - it stays where it is, and your saves go beside it as `report.filex-conflict-<time>.docx`. |

Until you answer, nothing is written over either version, and a save that
arrives meanwhile waits. Escape puts the question away; a line under the
editor's bar brings it back. Closing the window without answering keeps both:
your version goes beside the document as a conflict copy, and you are told. A
save that arrives after the window closed and finds the document changed goes
beside it too.

What is compared is the **content**: filex's own saves are never taken for a
change from outside, a timestamp that moved over the same bytes (a backup tool,
`touch`) is no change, and a same-size rewrite within the file system's
timestamp precision (FAT keeps two-second times) is still caught.

The new version reaches your account as a new working copy, so a late save of
the editor you were in can never land on it; that late save is kept beside the
document, unless you chose to drop your changes. Working copies go with the
session, and after a crash the next start recovers what is left (beside the
document) and removes it.

> The Office editor app owns the document it has open and does not follow a
> change made outside it, and a server older than this app serves an editor
> page that cannot say whether it holds unsaved changes. In both, the desktop
> app asks the same question in a dialog of its own, every time the file
> changes; **Keep the outside version** loads it into the same editor.

A document inside a folder you keep on this computer is the server's file: the
change reaches the server through sync, and the editor hears it from the server
([ONLYOFFICE.md → When the document changes while it is open](ONLYOFFICE.md#when-the-document-changes-while-it-is-open)).

### Making filex the app that opens them

Installing filex makes it **available** under "Open with". It never takes a file
type over by itself - that is your decision, and *App settings → Open documents with
filex* has the button that gets you to it.

| | What the button does | What it cannot do |
|---|---|---|
| **Windows** | Opens the OS's own **Default apps** page, where you pick filex for the type. | Set the default for you: Windows protects that choice (the `UserChoice` key) so that no application can write it. |
| **Linux** | Runs `xdg-mime default filex-app.desktop …` for these types - which genuinely sets the default. (A snap cannot reach your desktop's settings; App settings explains the file manager's *Open with* instead.) | - |
| **macOS** | Explains where: Finder → **Get Info** → *Open with* → filex → **Change All…** | Set it for you: Electron exposes no binding for the macOS call that does, and filex ships no native code. |

On macOS filex registers with rank *Alternate* on purpose: it appears in the
"Open with" list and never becomes the handler for a document type merely
because nothing else has claimed it.

The button is about the office documents. For a kind an app on your servers
opens - a `.psd`, a `.drawio` - pick filex the same way the OS always lets you:
*Open with → Choose another app → Always* on Windows, *Open With… → Set as
default* in a Linux file manager, *Get Info → Change All…* in Finder.

### Documents that are never copied to the server

An ordinary document of your computer goes to the server as a working copy while it is
open. What lies in an end-to-end encrypted folder is readable on the drive or in the
vault it is open on, so a copy of that would put it on the server unencrypted. filex
therefore looks first at what a document lies on, whoever attached it, and again before
every upload:

| The document is on | What happens |
|---|---|
| A drive of the app, or of `filex mount` in a terminal | The server's own file opens, no copy |
| The server's own WebDAV address, attached by the system or by an older filex | The same, when you are signed in to that server here |
| A drive of a server you are not signed in to here | Not opened, and filex says so |
| A drive of an older `filex mount`, or one that does not answer | Not opened: attach it again with this version |
| A vault that `filex vault mount` opened, or any other drive served by a program of this computer | Not opened: use the filex window, or another program of the computer |
| Something the system does not describe | Not opened: copy it to an ordinary folder if it is not from filex |
| Any other folder, disk or network share | A working copy, as before |

**Send to filex**, the **Upload** button and files you drag into the window ask the same of
what you send. Into an encrypted folder you have
opened, the files are encrypted before they leave the computer; into a locked one nothing
is sent, and filex says so. Into any other folder, a file that comes from an encrypted
folder or a vault, or one filex cannot place, is sent only after you confirm that it will
be readable there. Cancel is the default.

A **synced folder** cannot be on a filex drive or in an open vault, nor have one attached
inside it: syncing goes on by itself, so filex refuses, when the folder is chosen and every
time it syncs. The folder's status says why, nothing is changed on either side, and syncing
continues once the drive is somewhere else. A folder that only may be on one, such as your
own Samba share of this computer, is synced once you have said that it is not: when you
choose it, or with **It is neither, sync it** under the refused folder ([Sync](./SYNC.md#where-a-synced-folder-can-be)).

This is about where a file is, and filex goes by what the system says. It does not
recognize:

- a file you decrypted into an ordinary folder: it is an ordinary file;
- what another program passes on from a vault or a drive under its own name, such as an
  `rclone mount` of the vault's address;
- on Windows, a drive reached through an administrative share of the same computer, such
  as `\\localhost\C$\...`: that is taken for the disk itself.

`filex client upload` in a terminal uploads what you name, and warns in one line when it
comes from such a place.

### Other programs for documents outside filex

The systems choose a program by the kind of a file, never by its folder. With filex as
the default, every `.docx` therefore comes to filex. *App settings → Open documents with
filex* has a switch, **Open documents that are not in filex with another program**: a
document on a filex drive or in a synced folder opens in filex, and every other one goes
to the program you choose, such as Word or LibreOffice. On Linux filex offers the
program that opened them before.

With the switch on, **Open with filex** on a document outside filex goes to that program
too: the systems do not tell a double-click from the menu. The snap and the Flatpak
start no other program and have no switch.

> A run from source (`electron .`) is registered with nothing - only an
> installed copy is. App settings says so, rather than offering a button that would
> point your OS at a copy of Electron.

---

## Send to filex from your file manager

Right-click files or folders on your computer, choose **Send to filex**, and
the filex window asks where they go: its own folder chooser, with your accounts
above the folders when there is more than one. Nothing is read or sent before
you choose; *Cancel* sends nothing. The folder you chose then opens and the
files arrive in it as if you had dropped them there - whole folders with the
empty ones in them, large files in parts that resume, encrypted in an encrypted
folder - with the progress in the operations center. Your copies stay where
they are.

| System | Where the entry is |
|---|---|
| **Windows**, the installer | **Send to filex** in File Explorer's right-click menu, for up to 15 selected items (Windows leaves such an entry out above that), and **Send to › filex** for more: a few hundred, as many as fit a Windows command line (32,767 characters, all the paths together). For more than that, send the folder they are in, or drag them into the window. On Windows 11 both are under *Show more options*. |
| **Linux**: `.deb`, `.rpm`, AUR, AppImage | GNOME Files: *Scripts › Send to filex*. Thunar: *Send To › filex*. Dolphin, Nemo and PCManFM: in the menu itself. The app writes the entry of each file manager it finds when it starts, in your own data folder (`~/.local/share`); a switch in **App settings** takes them away. |
| **macOS**, the `.dmg` | Off until you switch it on in **App settings**: it adds a Quick Action to Finder (`~/Library/Services/Send to filex.workflow`). |
| Microsoft Store, Snap, Flatpak, the portable `.exe` | No entry: such a package cannot add one, or leaves nothing behind by design. Drag the files into the window. |

- filex need not be running: the entry starts it, and the question comes when
  the window is up. Without an account it asks you to sign in first and keeps
  what you picked until then.
- One selection is one question, however many files are in it. Closing the
  filex window on it is a *Cancel*.
- A folder that cannot take the files (read-only, no permission, a locked
  encrypted folder) is said in the question, which stays open with your
  selection for another one. Once you have chosen, the files go there, whatever
  you open in the window meanwhile.
- **Links.** One you pick yourself is sent as what it names. Inside a folder you
  send, a link to a file is sent only when that file is in the same folder: a
  folder that came from somebody else cannot send a file of yours it only
  points to. Links to folders are not followed.
- What was not sent is named in one row of the operations center, which stays
  until you dismiss it: links as above, files that could not be read, sockets,
  pipes and devices.
- Two selected files of the same name (from a search, say) do not land on top of
  each other: filex asks whether the second goes up as `name (2)`.
- **Only the menu on your computer starts it.** A web page can open a
  `filex://` link; filex never reads one as a request to send, and a start that
  carries such a link sends nothing.
- **Taking the entries away.** The Windows uninstaller removes both. Removing the
  `.deb` or `.rpm` removes them from `~/.local/share` of every account; with
  another `XDG_DATA_HOME`, and with the AUR package and the AppImage, which run
  nothing when they are removed, switch them off in **App settings** first. One
  that is left behind does nothing: Thunar, Dolphin, Nemo and PCManFM hide it once
  the app is gone, the GNOME Files script stays in *Scripts* and ends at once.
  The Mac's goes when you switch it off, or the first time it is used after the
  app is gone.

---

## Notifications and your account

The top bar ends the way the web app's does: a **bell** and your **avatar**.
They are the web app's own components, drawn by the file list itself
(`config.notifications` and `config.account` in
[INTEGRATION.md](INTEGRATION.md)), so the two front doors cannot drift apart.

**The bell** carries the number of notifications you have not read (exact to
99, `99+` above), opens onto the newest fifteen with *Mark all read*, and
*View all* opens the whole list over the files: page by page, *Unread only*,
and *Mark read* on each row. Clicking a notification **marks it read and takes
you to what it is about, in this window** - the folder with the file selected
(and the app's screen on it, when an app asked for one), the Trash with the
deleted item selected, or an app's home view. A share opens its public page in
your browser; a notification with nowhere to go takes no click. Administrators
also get *Manage notifications*, which opens the server's console in the
browser. The list is the server's, so a notification read in the web app is
read here too.

**The native notification** (a Windows toast, macOS Notification Center, the
Linux desktop's) still arrives for everything new, also with the window closed
and filex in the tray. Clicking it opens the same place as its row in the bell
does, **and marks it read**. *User settings → Notifications → This device →
Desktop notifications* turns the native ones off; the bell stays. The app reads the bell once every 15 seconds for the
native notifications, the dock / taskbar badge (and the tray tooltip) and the
bell in the window alike - the window adds no requests of its own.

**The avatar** holds your settings as a person on this server - the
interface's. The app's own, **App settings**, are behind ⚙ at the bottom of
the rail.

| Row | What it does |
|-----|--------------|
| **User settings** | Opens the web app's settings dialog **in this window** - the same dialog, not a copy: *Profile* (name, email, username, picture), *Preferences* in two parts - **Account** (language, time zone, light / automatic / dark and the palette, compact file list, how an untouched folder opens, whether previews load remote images, whether folders open while you drag, default apps, your storage) and **This device** (one click or two, the keyboard shortcuts) - *Notifications* in two parts - **My account** (the bell on or off, which events reach you) and **This device** (*Desktop notifications*, this app's own) - *Security* (password, two-factor sign-in) and *Devices* (the filex apps signed in to your account, each with **Disconnect**; a phone is connected from the same tab in the browser). What is the account's is saved on the server, so a browser shows the same choices. |
| **Admin panel ↗** | Administrators only - the server's console, in the browser. |
| *Restart the tour* | The file list's own row that is not in the dialog (a narrow window keeps a "..." for the folder's own verbs only). The view modes and the details panel are not here either: their switches are on screen at the end of the folder bar. |

The server's version sits at the foot, as it does on the web.

**Signing out is not in the avatar**: signing an account out of *this app* is
done in *App settings → Accounts*, beside every other account on the rail.

**App settings** (⚙) keeps only what is this computer's alone: the accounts
signed in on it and signing out (*App settings → Accounts*); storage
connections and mounting as a drive; synced folders, the filex folder, *Pause
sync*, bandwidth and hours (*App settings → Synced folders*); running in the
background, starting at sign-in, a portable copy (*App settings → This app*);
opening documents with filex; updates. The language, single-click opening and
the native notifications are rows of *User settings*: one control each, in the
one dialog every filex front door has. The web dialog's start page and
desktop-app downloads mean nothing in the app and are not drawn.

### The App store

When an administrator shows the **store screen** to you
([APP-PLUGINS.md → The store screen](APP-PLUGINS.md#the-store-screen)), the
navigation panel has **Apps → App store** here exactly as in the web app -
the same row, under the same rule, decided by the file list and the server,
not by this app. It opens the server's own App store page in a window of its
own, the way a document opens: the catalog of the stores chosen for you,
**Ask for this app** and **My requests**. **Back to files** closes that window.

---

## Language

**The app's language is your account's.** The window, the tray menu, the file
list inside the window, the notifications and the sync engine's messages all
speak the language of the account on screen - the same one the web panel, your
phone's push notifications and your emails use.

*User settings → Preferences → Language* (the avatar) - English, Türkçe
or a language pack's - **changes your account's language** on the server, so the web
panel follows too. With nobody signed in - or an account the server has signed
out, until you reconnect it - there is no account to change: the app speaks
your operating system's language (or the account's last known one) and there
is no file list, so no avatar to pick another in. A language changed
somewhere else (the web panel, another computer) reaches the app when you start
it, switch accounts or bring the window forward.

A change moves the whole app at once - this window, the tray menu (built by
another process) and the file list inside it (a separate component with its
own catalogue) - and **keeps the folder you are looking at**; nothing reloads.
The sync engine says its lines under each synced folder itself, in the language
of the account it syncs ([The engine's event stream](#the-engines-event-stream)),
and a changed account language restarts that account's engines.

**Other languages** come from a language pack on your server. One that
translates the app too (its `desktop.*` texts) draws the window, the tray menu
and the dialogs in your account's language, or, for an account without one, in
the first of your computer's languages the server has. The texts are kept on
the computer, so the app starts in that language without the server as well. The
file list's are kept with them, for each account as its server last said them; they
are read again when the server is back, and go when you sign out.
What you agree to (a connection without encryption, a certificate that is not
checked, deleting from the computer) is always in the app's own words, never the
server's: in English, Turkish, German, Spanish or French, and in English for any
other language.
With a pack that has none of them, the file list, the sync lines and the
notifications come in your language, and the window in English or Turkish,
whichever the operating system uses.

---

## How it looks

There is no appearance setting in *App settings*: the theme and the palette are set
where every other filex front door sets them - the **avatar** at the top right,
*User settings → Preferences → Appearance* (and *Compact file list* beside it).
The app's own chrome - the account rail, App settings, the boot and sign-in
screens, the dialogs - follows that choice in light, dark and every palette,
and the window reopens on the colour it last painted, so a dark palette does
not flash white first.

This app keeps that choice **on your account**, as the web app does
([`/api/me/prefs`](BACKEND.md#interface-preferences), in the account's
*desktop* document): the app on another computer opens in the same light or
dark, palette and density. The browser keeps its own (*web*) document, so a
palette picked in a browser is not carried into this app, and one picked here
is not carried into a browser.

**The windows are frameless.** On **Windows and Linux** filex draws its own
minimize / maximize / close - in a slim title bar on the main window, and in a
reserved top strip on each document window, so the controls never sit on the
document's own top row (OnlyOffice's profile/share stays clear). On **macOS**
the native traffic lights are kept (top-left) and no buttons are drawn. The top
strip is the drag handle in every case, and every dialog and screen of the file
list opens below it, so minimise, maximise and close answer the first click and
the window drags whatever is open. (The dialogs keep Escape, a click outside to
dismiss them, and the keyboard focus inside while open.)

The filex mark and wordmark sit at the top left, as in the web app, and follow
the palette with everything else; the account rail carries servers only. The
sign-in window is the one exception to the palette: it appears before there is
an account whose preference it could read, so it follows your operating system
until you are signed in.

---

## Keeping folders on this computer

The window is the online view of everything on the server. A folder you also
want *on the machine* - offline, in Explorer/Finder, open to every other program -
is one right-click away:

**Right-click a folder → 📌 Keep on this computer.**

- The **first** keep asks where filex may put things on this computer. The
  default is `~/filex/<server>`; anywhere else works too, and the answer is
  remembered per account (signing in again does not ask again).
- Every kept folder mirrors under that root as `<root>/<storage>/<path…>`, so
  the disk reads exactly like the server does. One exception: an account's
  own folder (stored under the account's uid) is named after its owner here,
  `Ali Veli` rather than `1a2b3c4d-…`, inside a kept storage or parent
  ([SYNC.md](SYNC.md#accounts-own-folders)). Since 0.69, keeping *My folder*
  itself names its mirror the same way; kept again after *Keep online only*
  left the local copy, it goes back into that copy instead of downloading a
  second one beside it. A mirror already under the uid keeps it. When the
  account, its filex folder or a folder kept inside it changes while the app
  looks the name up, the folder is not kept and the app says so: try again.
- A whole **storage** can be kept - right-click it on the drives screen. That is
  the "sync everything" shape, and it stays one pair.
- Keeping a **parent** absorbs folders already kept inside it: one pair, nothing
  downloaded again (a kept *My folder* under its owner's name included). A
  folder inside a kept parent says *Kept on this computer with its parent*.
- **A single file** can be kept as well - right-click the file. It mirrors to
  the same place its folder would (`<root>/<storage>/<path>`), syncs both ways,
  and *Open local folder* shows it among its neighbours rather than opening it.
- **Somewhere else on the disk?** *Sync this folder…*, next to *Keep on this
  computer*, asks where instead of using the filex folder; on a file it is
  *Sync this file…* ([Syncing folders by hand](#syncing-folders-by-hand)).
- Kept folders offer **📂 Open local folder** and **☁ Keep online only**. Online
  only asks whether the local copy moves to the Trash or stays where it is,
  naming the folder it means; Cancel cancels. When the copy goes to the Trash,
  the empty folders the mirror created go with it; anything holding real
  content stays.

Everything else stays online-only: the window shows it, the disk does not carry
it.

### Without the server

When the server cannot be reached, the window shows what this computer keeps,
also when the app starts that way, and says so above the files.

- A kept folder is listed from the disk; above it you see only the way to it. A
  folder you had open in this window before stays listed, with everything that
  is not on this computer marked ☁. The folder's **first** sync has to have
  ended: before that nobody can say what is still missing.
- Opening a file opens it in **this computer's own program** for it. What you
  save there is a change in a synced folder: it goes to the server when it is
  back, by the rules of any sync ([SYNC.md](SYNC.md)). Programs, scripts, web
  pages and other kinds that could run something are shown in their folder
  instead of started.
- If filex itself is that program ([Opening documents from your
  computer](#opening-documents-from-your-computer)), the file needs the server
  after all: open it with another program from its folder.
- In a kept folder you can **make a folder, add files, rename, move and delete**
  as well ([below](#working-without-the-server)). Sharing, searching, copying
  and everything else need the server, so the window does not offer them.
- A link inside a kept folder that leads out of it is not followed.
- An end-to-end encrypted folder or file does not open: this computer has it
  encrypted, and the window unlocks it only with the server.

*Try again* asks the server at once. The window also comes back by itself, in the
folder you are in and not while something uploads or is open in it.

This is for a server that does not answer. One that answers with a refusal or an
error is shown as that. A folder the server refused you the last time it was
asked is not shown from the disk either, and nothing in it is sent. ⚠ The copies
themselves stay on this computer: taking somebody's access away does not take
back what was synced to it before.

#### Working without the server

What you do in a kept folder is done on this computer at once and sent when the
server is back. The strip above the files says how many changes are waiting; a
click on the number lists them, and a small clock marks them in the folder.

![A kept folder while the server is away: the strip counts the changes that wait](https://filex.sh/shots/offline/offline-folder-1280.fe406ce7c3aa.png)

![The list of what is waiting to be sent](https://filex.sh/shots/offline/offline-waiting-1280.b00ee3f54386.png)

- **Renamed or moved in the window, an item is renamed or moved on the server
  too.** It is not uploaded again, and keeps its versions, share links, tags and
  comments. ⚠ Renamed or moved in File Explorer, Finder or a terminal it is a
  deletion and a new file for the sync, online as well, and those stay with the
  old one in the server's trash.
- A move stays inside one kept folder. Into another one it needs the server.
- Added files are copied. A name that is taken gets a number (`a (2).txt`);
  nothing is written over.
- *Delete* puts the item into this computer's trash, and into the server's when
  it is back.
- Nothing goes into or out of an encrypted folder this way.
- In a folder you may only view, nothing of this is offered.
- Closing filex, or the computer going off, loses none of it and does none of it
  twice. While sync is paused the changes wait until you resume it.

If somebody changed the same things on the server meanwhile, nothing is
overwritten in silence. The strip then says how many items need your attention,
and the list says what happened to each:

| On the server meanwhile | What happens |
|---|---|
| The same file was changed | Both are kept, the server's as `… (server copy …)` |
| The new name is taken | Yours gets the next free name, here and there |
| What you renamed or moved was deleted or moved | Your copy stays and is sent as a new item |
| The folder you moved it into was deleted | The folder is made again |
| You may not move or rename it any more, or something in the folder | It gets its old name and place back |
| You may not delete it, or something in the folder | What you may not delete comes back |
| What you deleted was changed | It comes back |
| What you changed was deleted | Your version is sent again |
| It is locked, or in use there | It waits and is tried again |

With Files On-Demand a new name that is taken on the server is not numbered: the
item gets its old name and place back, and the list says so.

### Reading the badges

Every row says where it lives, in the grammar drive clients already taught:

| | |
|---|---|
| ✓ | on this computer |
| ◐ | holding kept items somewhere below - the answer to "is anything in here on my disk?" without opening the folder |
| ⟳ | being synced right now |
| ☁ | online-only |
| ◷ | changed here and [not on the server yet](#working-without-the-server) |

While the engine is working, a strip along the bottom of the window names the
folder it is on and shows what it is doing - listing, or `12/345` with a
progress bar. It disappears when the run settles.

Under each folder in *App settings* the same line says what is true of it now:

- the phase, with its figures ("listing the server - 48,211 items so far",
  "97 changes to make", "finishing up - 40/97");
- "waiting for its first check" for a folder no pass has finished for since
  the app started (a folder just added waits behind the others);
- "watching for changes" only once a pass has left it in step;
- "moving to the new filex folder…" while the filex folder is moved.

### The engine's event stream

Every line about what the engine is doing - a phase with its figures, a folder
another filex syncs, the sync window, an error, *Live* / *Polling* / *Offline*,
a folder that cannot be watched - is the engine's own sentence. The app starts
each watcher with `filex sync run --json` (no `--lang`: the engine speaks the
account's language), reads its events
([the full list](SYNC.md#the-event-stream---json)), acts on each one's code and
figures, and shows its message as it is. The words the window keeps are its own
states: paused, signed out, waiting for the first check, watching, moving, and
that the engine stopped (with the engine's reason after it).

The app always runs the engine it ships with. An engine older than 0.54 (only
possible with `FILEX_CLI` pointing at another binary) does not know `--json`;
the folder then says the engine could not start and may be older than the app,
followed by the engine's own refusal.

An engine that stops on its own is started again after 5 s, 15 s, a minute,
then every five minutes, and the line says so. The tray icon's tooltip carries
the pause, whether a pass is running or a folder is failing, and the unread
count.

### The filex folder on this computer

*App settings ⚙ → filex folder on this computer* names the root, opens it, and can
**change it**. Kept folders move with it: the account's watcher is stopped, each
mirror is relocated under the new root and its pair is **repointed** there
(`filex sync move`), history and all - so the pass that follows is an ordinary
incremental one, and nothing is downloaded or uploaded again. Pairs you made by
hand somewhere else stay where you put them. A folder inside the current root
(or one that contains it) is refused rather than half-moved, and a move to
another drive is copied across, modification times preserved (the engine reads
change from them). If a move fails halfway, the pair follows whichever side
holds the complete folder; if even that cannot be arranged, the folder is
unpaired rather than left pointing at a partial tree, and the dialog says so.

A move runs once at a time ("Change…" reads "Moving…" until it ends), and
nothing starts the account's watcher again before it ends: a watcher reading
half-moved mirrors would see a mass delete.

### When filex holds items back

A folder's **first** sync sometimes finds far more on this computer than the
server has, in a server folder that already has content - which is what an old
copy of the folder (a restored backup, a machine that was away for months)
looks like. The engine holds those items instead of uploading them
([the rule](SYNC.md#a-first-run-that-would-re-upload-a-stale-copy-asks-first)),
and the folder's card in *App settings → Synced folders* says how many items on
this computer are not on the server or differ from it, with two buttons:

- **Upload them** - they are wanted: they go to the server on the next run.
- **Delete from this computer** - they are not: after one more question, each
  held file the server still has an identical copy of (in your trash there, or
  elsewhere in the folder's storage) is deleted from this computer, so nothing is
  lost. The others stay and keep waiting, and a dialog lists them with the
  reason for each - the server has no copy, the file changed after it was held,
  or the server could not be asked
  ([SYNC.md](SYNC.md#a-first-run-that-would-re-upload-a-stale-copy-asks-first)).
  Nothing on the server changes.

Everything else in the folder keeps syncing while it waits, and after either
answer the folder's sync restarts at once.

### Names this computer cannot hold

A server file this computer cannot name as it is (on Windows `CON`,
`a:b.txt`, `report.`; a name longer than the disk holds; on Windows and macOS
`Rapor.docx` beside `rapor.docx`) is synced under a safe name (`_CON`,
`a_b.txt`, `report_`, `rapor (2).docx`) and listed on the folder's card as
**Named differently on this computer**. A change you make to it goes back to
the server's original name, and nothing on the server is renamed or deleted
because of a name. A file that cannot be synced because of its name - its safe
name is taken here by another file, or the server does not accept a name you
gave a file here - stays listed under the folder until it is renamed. **Open
with filex** on a file kept under a safe name opens the server's file. The
rules: [Names your computer cannot hold](SYNC.md#names-your-computer-cannot-hold).
An account's own folder, stored under the account's uid, is named after its
owner here and is not listed there: it is the name it is meant to have
([Accounts' own folders](SYNC.md#accounts-own-folders)).

### Bandwidth and hours

A first sync of a large store can fill the server's line for hours.
*App settings → Synced folders* has three rows for the engine:

- **Download limit** and **Upload limit** - Unlimited, 10, 5 or 1 MB/s, shared
  by all of one account's transfers (they run four at a time); each signed-in
  account has its own. Folder sync only: opening, previewing or dragging a file
  in the window is not limited.
- **When to sync** - Any time, Evenings & nights (19:00-08:00) or Nights
  (22:00-07:00), in this computer's local time. Outside those hours no new round
  starts and the folder reads *waiting for the sync window*; a round still
  running when they end stops the way Ctrl-C stops it - what it finished is
  recorded - and carries on in the next window. A folder you add is the
  exception: its first sync runs at once, at any hour, and is not stopped when
  the hours end, so its files are on the computer straight away; the hours
  apply from its next round. The hours are read by the
  engine alone ([`filex sync window`](SYNC.md#filex-sync-window)): the app
  stores the engine's answer, and a stored window the engine refuses is cleared
  at start, with the engine's reason under the row.

A change restarts the watchers at once, so it applies to a transfer already
running. The line under each folder in App settings says what the engine is doing
with it right now - listing the server, moving files, finishing up, waiting for
the window - or the error from its last round. While files move it reads, for
example, *moving files - 120/11,704, 1.2 GB of 52.6 GB - about 8 h 10 min
left*: the byte counts appear once there are bytes to move, the estimate after
the first few seconds, from the average rate so far (so a limit or a busy line
shows up in it).

> Storage scans while the app does, so a folder kept a moment ago starts filling at
> once - no restart - unless sync is paused (see
> [Running in the background](#running-in-the-background)). After that, an edit
> on either side is synced as it happens: a save in the browser is on disk
> within about a second, and a save on this computer is on the server just as
> fast (the numbers are in [Folder sync](SYNC.md#how-fast-a-change-arrives)).
> Under each synced folder the app says how changes reach it - *Live*,
> *Polling* (the server cannot announce changes; they arrive with the
> 30-second check) or *Offline*. A folder that another filex on this computer
> already syncs - a second copy of the app, or `filex sync run` in a terminal -
> says *Another filex on this computer is syncing this folder*; this copy
> leaves it alone and takes it over when that one stops
> ([why](SYNC.md#one-engine-per-folder-on-this-computer)). The engine's rules
> below apply unchanged: the first pass deletes nothing.

### Files On-Demand in File Explorer (Windows)

On Windows, *App settings → Synced folders* has one more card, **Files
On-Demand in File Explorer**. **Show in File Explorer…** turns one storage of
the account into a folder of your filex folder (`<filex folder>\<storage>`)
that File Explorer shows the way it shows OneDrive: every file and folder on
the server is listed, with its size and date, and nothing is downloaded until
something opens it.

- **Opening a file downloads it**, with Explorer's progress. After that it is an
  ordinary file on the disk until you free its space.
- Explorer's own right-click commands work: **Always keep on this device**
  downloads a file or a whole folder and keeps it here; **Free up space**
  removes the local copy (the file stays on the server and in the listing).
- Windows may free up space by itself, as it does for OneDrive: when the disk
  runs low, Storage Sense can turn files you have not opened for a while back
  into online-only files. Files marked *Always keep on this device*, and files
  with changes not yet on the server, are never freed.
- **A change made here goes to the server** - a new file, an edit, a rename or a
  move (moved on the server, not uploaded again), a delete (to the server's
  trash). A file changed here and on the server keeps both, under the names
  [folder sync](SYNC.md#a-conflict-compares-the-bytes-first) uses.
- **A change on the server** appears in the folders Explorer has already
  listed; the others are listed afresh when you open them. When what the
  account may see changes - a share taken away - the listings are asked again,
  so a file you no longer have access to disappears instead of failing to
  open.
- With several storages the app asks which one; one storage per account. Kept
  folders of the other storages in the same filex folder keep syncing as
  before, and the on-demand folder leaves them alone.
- **filex has to be running for a file to open.** With the app closed, Explorer
  says the cloud file provider is not running; *Start when I sign in* and *Keep
  running in the background* are on by default for this reason.
- **Pause** stops uploads and server changes; a file you open still downloads,
  and *Free up space* still frees it, because you asked for it now. The
  folder's line then reads *Paused: files you open still download*.
- While a file you opened is downloading, the app does not install an update
  (that would stop the download) and the computer does not fall asleep on its
  own.
- End-to-end encrypted folders are not shown in File Explorer; open them in the
  window.
- **Remove from File Explorer** asks first, then keeps the files you opened or
  kept as ordinary files and removes those that are only on the server (the
  server keeps them). Uninstalling an installer copy of the app does the same
  for the folders that copy showed, and says so first: *Cancel* there stops the
  uninstall, so you can mark files *Always keep on this device* before you
  uninstall again.
- The portable copy does not offer it: it writes nothing to the computer, and
  File Explorer's cloud folders are registered on the computer.
- Two copies of filex on one computer (the Store app and the installer, say)
  never show the same folder twice: the copy that showed it first keeps it, and
  the other says *Another copy of filex on this computer shows this folder in
  File Explorer* until that copy's registration is gone, then takes it over.

From a terminal: [Files On-Demand in SYNC.md](SYNC.md#files-on-demand-windows).

---

## Syncing folders by hand

**App settings ⚙ → Sync a folder…** picks a folder on the server by browsing it, then
asks which folder on this computer to keep it in step with. Use it when the
local folder already exists somewhere else - a photo library, a project checkout -
and should stay there instead of moving under the filex root.

The same flow is on the folder's own menu: **right-click a folder → Sync this
folder…** skips the browsing - the folder you clicked is the server side - and
asks only where on this computer. It is offered on a folder nothing synced
covers yet (not inside a kept or synced folder, not above one), and a folder
synced this way then reads like a kept one: ✓, *Open local folder*, *Keep
online only*.

The engine is the same one `filex sync` uses from a terminal - one
implementation, one list of pairs - so the app and the CLI can never disagree
about what is syncing. Full rules and limits: **[docs/SYNC.md](SYNC.md)**. In
short:

- The **first sync deletes nothing** - both sides are merged.
- A **delete never beats an edit**.
- Changed in both places → **both are kept**.
- Anything sync deletes from this computer was deleted on the server, and is
  restored from the server's **Trash** in the file list (since 0.57 there is no
  local copy: see [SYNC.md](SYNC.md#deletions-are-restored-from-the-servers-trash)).

### A single file

A file can be synced by itself, where it belongs on this computer - a settings
file where its program reads it, say, kept the same on every computer you use.
**Right-click the file → Sync this file…**, or choose the file in *App settings
⚙ → Sync a folder…* (the picker lists files too: click one, then **Sync this
file**). The app then asks for a **folder**, and the file is kept in it under
its own name: a file pair has the same name on both sides. To sync
`docs://settings/.bashrc` as `~/.bashrc`, choose your home folder.

- A file of that name already in the folder is not overwritten: if it is the
  same as the server's it is simply kept, and if it differs both are kept - the
  server's copy beside it under a conflict name, yours sent to the server.
- Only the file's folder is watched, not what is below it.
- ⚠ **Snap:** the filex snap cannot reach hidden files and folders at the top
  of your home folder (`~/.bashrc`, `~/.config/…`) - no snap can, and there is
  nothing to connect for them. The app says so instead of syncing. Hidden names
  further down (`~/projects/.env`) are fine. To sync settings files there, use
  the `.deb`, `.rpm` or AppImage package.
- From a terminal it is `filex sync add <local-file> <storage://path> --file`
  ([SYNC.md](SYNC.md#commands)).

---

## Dragging files out

Select anything and drag it onto your desktop, into an Explorer/Finder window,
or into another program. A selection of files arrives as separate files; a
**folder arrives as one ZIP** (`Reports.zip`), because a program takes files and
not folders.

**There is no size limit** - a 100 GB file leaves the window as readily as a
1 KB one, after a moment's wait at the most. The operating system copies a dragged file the moment you let go,
straight from a path on this computer, so something has to be at that path
already. filex does that in one of two ways, and picks for you:

**1. The whole file, when it is here in time.** What you keep on this computer,
a small selection you ticked a moment ago (up to ten files, 8 MB together, are
fetched quietly as soon as they are selected), and up to 25 MB that you just
drag: filex waits a moment for it (at most a second and a half; half a second
for a folder) before the drag begins. **Keep holding for that moment:** if you
let go before the drag has begun, nothing is dropped, and filex goes on
fetching the file and says when it is ready. This way also works when you drop onto a
*program* - a mail, a chat window, an image editor - because it receives a file
that is really there.

Before a copy that is already here goes out, filex asks the server (for up to a
second) whether you may still have the file and whether it has changed. A file
you no longer have access to is not handed out, and one that was saved again is
fetched again. **Without a connection** only what you
[keep on this computer](#keeping-folders-on-this-computer) drags out, as it was last synced,
and the window says so.

**2. Stand-ins, for everything else.** The drag starts with empty placeholders
carrying the right names, which the shell copies in microseconds. filex then
finds the folder they landed in, removes them, and downloads the real content
there, with progress in the window and **Stop**. Stop takes effect at once, in
the middle of a file too: the file on its way down is dropped (its
`name.filexpart` removed), every file that had fully arrived stays, and nothing
more is fetched. Of two drops filling in at the same time, Stop ends the one the
line is showing. Downloads land on `name.filexpart` and are renamed only once
complete, so nothing ever wears the real name half-written.

⚠ **A large file dropped onto a program takes two drags.** Nothing is written to
disk there, so the program is left holding the empty stand-in of the first one.
Meanwhile filex fetches the file, says how far it is (*Getting it ready to
drag - 42%*, with Stop), and then *Ready - drag it again*: the second drag hands
over the whole file. This works up to 4 GB. Dropping into a folder needs one
drag, whatever the size.

⚠ **A copy is always what leaves.** The app never hands the OS the file that
lives inside your synced folder, even when it is identical: a drop the target
completes as a *move* would take that file out of the mirror, and the next sync
run would then remove it from the server too. So **what a program receives is a
copy: changes you save in it there do not come back to the server.** To edit the
file itself, use *Open with filex* or a folder you keep on this computer.
Prepared copies live in the app's data folder; one that nobody has dragged for a
week is deleted, and signing out of an account deletes all of its copies.

A folder's ZIP holds its empty folders too. When something could not be put in
it, or you may not download it, the window says that the ZIP is not complete. An
**encrypted folder** inside it goes out still encrypted, and the window says that
as well: open it in filex.

⚠ Dragging **into** the app is unchanged, and so is dragging a row onto a folder
inside the window: that still moves the file on the server, with no bytes
travelling to this computer.

Where a stand-in landed is looked for on every drive of a Windows computer; on
macOS and Linux in your home folder and on the drives you mounted. Linux cannot
watch a whole tree, so filex goes through those folders for up to a minute after
the drag instead; hidden folders are left out. A drop anywhere else, `/tmp` say,
says *Could not find where it was dropped* - keep the file on this computer
first, or drag it again once it is ready.

A dragged file arrives under a name the computer can hold: a character Windows
forbids, a control character, a bidi control and a trailing dot or space
become `_`, a Windows device name gets a `_` in front, and two names that are
one name on that computer (`Rapor.docx`, `rapor.docx`) both arrive, the second
as `rapor (2).docx` ([File names](FILE-NAMES.md)).

### In a browser

In a Chromium browser (Chrome, Edge, Brave, Opera), drag a file from the web
explorer and the browser downloads it into wherever you dropped it. Since
0.69 a folder drags out too, and so does a selection: select the rows with
their checkboxes and drag one of them. Either arrives as one ZIP, because a
web page can hand the operating system exactly one download; the desktop app
drops the selected files one by one. Other browsers have no download
from a drag (`DownloadURL`), so there a drag only moves items inside filex.

The browser fetches that download itself, at the drop, sending cookies but
never an `Authorization` header. So what the drag carries depends on how the
page is signed in - the same explorer code decides it the same way on every
surface:

- **A cookie session** (an embed such as a portal's Files tab) hands over the
  plain download URL; the cookie travels with it, through whatever route the
  embed already proxies.
- **A bearer session** - the web app itself after you sign in - hands over a
  **one-file link** that the server mints for you: good for one download, for
  at most a minute, only for that file, and only on the address it was made on.
  At the drop the server asks again whether *you* may still read the file (a
  permission taken away in between refuses it), and the download is written to
  the Audit log (*downloaded by dragging it out*). The link itself never is.

A row and a ⌘K result drag out alike. For a folder or selection, both
session types use a [single-use ZIP link](API.md#dragging-a-folder-or-selection)
that lasts a minute; the server checks your access again and lists the files
when you drop the selection. The explorer asks for that link only on the press
that starts the drag, never on a hover, a selection change or a key, and only
for a selection within the server's limit (`drag_zip.max_paths` in the
capabilities, 20,000 rows); a bigger selection carries no download.

Nothing of an end-to-end encrypted folder or a vault is dragged out - not in
the browser, not in the desktop app, and not from a ⌘K result, Recent,
Starred, a tag or a search either, while a plain folder is open: the bytes
there are ciphertext, and the operating system would save them under the
file's name as if they were the document. **Download** gives such a file
decrypted; inside the window the drag still moves it.

⚠ **The link is asked for before the drag, not during it.** A page has to fill
in the drag the instant it starts and cannot wait for the server there, so the
explorer asks for a file's link while the pointer rests on its row and again
when you press, and for a ZIP link on the press alone. That takes
milliseconds, so the gap only shows over a very slow connection
([measured](CONTRIBUTING.md#desktop-drag-out-link-timing)). A drag that still
beats it carries no download, and dropping it on the desktop does nothing;
drag again. It never drops a file that would turn out to be an error page.

## Sharing

The share dialog is the same one the web app has - **Share** on any file or
folder. Create a link, copy it, email it, or hand it to the system with
**📤 Share**, which opens:

| Platform | Pressing 📤 Share opens |
|---|---|
| macOS | The **real system share sheet** - AirDrop, Messages, whatever you have. |
| Windows / Linux | A **native menu**: copy the link, copy the whole message, send by email, open in a browser. |
| Phone / browser | The OS share sheet, as always - this is where it has worked all along. |

The Windows share sheet needs WinRT, which Electron does not expose. Rather than
draw an imitation of it, the app offers the two things people actually do with a
link.

## Mounting the server as a drive

*App settings → Mount as a drive* attaches the server - every storage you can see -
as a drive of the operating system, and **Detach** takes it off again. It is the
same drive as [`filex mount`](CLI.md) makes: the app runs that command, which picks
the way that works on the computer, and passes it the account's token in its
environment, never on a command line or in the log.

| Platform | Where it appears | What it needs |
|---|---|---|
| Windows | The drive letter you choose, or a free one from Z: down | Nothing. With [WinFsp](https://winfsp.dev) installed it is used, and the system then keeps no copies of what you open. |
| macOS | `~/filex-drives/filex`, a folder of your own | Nothing. macOS asks once whether filex may read a network volume: that is this drive. The drive was tried on macOS 15 and 26 with the `filex` command ([what was tried](CLI.md#how-the-drive-is-attached)). From this app it was tried on macOS 15 as it is installed, and on macOS 26 only as it runs from the source tree. |
| Linux | `~/filex-drives/filex` | `fuse3`, which most desktops have. Where it is missing, App settings shows the command that installs it. |

The drive comes back when filex starts, also after an update, until you detach it.
Quitting filex takes it off, once what you saved on it is on the server. While a
program has a document open for writing, **Detach**, **Quit** and an update from the
tray ask first and name it; an update at an idle moment waits. A drive that an older
filex attached stays as it is until you sign out of the computer or remove it there.

It needs no synced folder. A drive that is down comes back by itself: filex tries
again after a while, and at once when the computer wakes up or its network returns.
One that keeps stopping is tried five times, and then a notification says so. When
the server no longer accepts the account's sign-in, a notification says that; the
drive comes back once you have signed in again. If a document is open for writing on
it then, the drive takes the new sign-in after you close it.

### What has reached the server

*App settings → Mount as a drive* lists what is being uploaded and how far it is, and
under **Latest uploads** what has arrived, what failed, and where both versions were
kept because somebody else had saved the file too. The list starts anew with the
drive. The tray icon's tooltip and menu say how many files are on their way and how
many are not on the server, and the computer does not go to sleep by itself during an
upload.

A file that did not reach the server, because the server refused it or the computer
stopped, is listed under **On this computer, not on the server**. Nothing there is
uploaded by itself. For each file you choose:

- **Upload** puts it where it was written for. It is refused when the server has
  another version by now.
- **Upload as a copy** puts it beside that version.
- **Save here…** writes it to a folder of this computer. A file of an encrypted folder
  is readable there, and filex asks first.
- **Delete…** throws it away.

Not every file offers all of these. A file the program had not finished saving may be
incomplete: it has no **Upload**, but the other three are there. One that belongs to
another account or server can only be saved here or deleted. A file of an encrypted
folder that was still being written when filex stopped cannot be read again: only
**Delete…** is left.

The list needs the drive attached; without it, `filex mount recover` shows the same
files ([CLI.md](CLI.md#is-everything-on-the-server)). On Windows and Linux with systemd
the drive holds up a shutdown while files are being uploaded and says why. On macOS
filex itself does: shutting down quits it, and quitting waits up to 20 seconds for the
uploads.

The app copies from the snap, the Flatpak and the App Store cannot attach a drive:
their sandboxes forbid it. The card is there and says so, with what to install instead.

### Encrypted folders on the drive

An end-to-end encrypted folder is listed on the drive, and its files do not open
until its password is given. A program that tries is refused at once, and filex says
why in a notification:

1. Click the notification, or **Open…** beside the folder in *App settings → Mount
   as a drive*. A window asks for the password; the recovery key works too.
2. Open the file again.

- The folder stays open until you **Lock** it, detach the drive or quit filex. The
  password is kept nowhere: after a restart the folder is locked again.
- A folder open in the filex window is not open on the drive, and the other way
  around. Each is asked for once.
- **Lock** saves what was written first. It is refused while a document in the folder
  is open for writing.
- If the password was changed on another computer, the drive asks for the new one.
  What you saved in the meantime waits, and *App settings* names it.
- A vault (hidden contents and structure) does not open on a drive: only one person at
  a time can write in it. Open it in the filex window.
- With SMB or WebDAV underneath, the system keeps readable copies of opened files on
  the disk for a while. The password window says so when it applies.
- On Linux the file manager's previews and KDE's file search keep readable traces of an
  open folder's files on this computer
  ([CLI.md → Encrypted folders on the drive](CLI.md#encrypted-folders-on-the-drive)).

What the drive has to say - somebody else saved a newer version, a document waits for
its folder, somebody asks to edit a document together - comes as a notification with its buttons. On Linux a
notification has no buttons: a click on it does what the first one would. *App settings* shows the last
five, also when notifications are off.

### Documents on the drive

**Open with filex** on a document on the drive opens the server's own file, not a
working copy: you join whoever is editing it. Programs of your computer, such as Word
or LibreOffice, open it as an ordinary file: one person writes there at a time. When somebody is editing it in filex, the
notification offers **Edit together**.

## Running in the background

Closing the window leaves filex in the tray and **sync keeps running**. Turn
that off in *App settings → Keep running in the background*, and closing the window
quits.

*Start when I sign in* registers filex as a login item. App settings reports what
the OS actually did with that request, not what was asked for, since policies
and sandboxes often refuse it; on Windows an entry still in the registry but
switched off in Task Manager's *Startup apps* reads as off.

That switch is the **only** thing that writes the login item. If you turn filex
off in the OS's own list instead - Task Manager's *Startup apps* or *Settings →
Apps → Startup* on Windows, *Login Items* on macOS, the autostart entry on
Linux - the app takes that as your answer: at its next start the switch turns
itself off to match, and filex never puts itself back. (After a reinstall into
a different folder the switch can read off for the same reason; turn it on
again once.)

While any folder is being synced, filex keeps the computer from **idle-sleeping** -
a first sync of a large store can take all night. The screen still dims and
locks as usual, and a closed lid, the power button or a flat battery still put
the machine to sleep. The hold is released the moment the round settles, and on
quit.

**Pause sync** - in the tray menu, and as a switch at the top of *App settings →
Synced folders* - stops every folder's sync, on every account, until you resume
it, and stays paused across a restart, a reboot and the hidden start at
sign-in. The window keeps working; only the background transfers stop, and the
tray icon's tooltip says *sync paused*. Resume starts the watchers again, and
each folder picks up where it left off.

Quit properly from the tray menu.

---

## Updates

The app updates itself without asking. It checks a few times a day, downloads
in the background, and installs at a moment that costs you nothing: when you
quit, or - since the app normally sits in the tray for days - once the machine
has been idle for ten minutes with no window open. It comes back where it was,
in the tray. No installer window, no restart prompt.

The sync watchers are stopped before the swap and start again on their own
afterwards, so an update never lands in the middle of a transfer. The idle-time
install also **waits for sync** - an idle machine with no window open is exactly
what an overnight first sync looks like - so it installs only once no folder is
being worked on (or when you quit).

*App settings → Updates* shows what it is doing and offers **Install it now**.
`FILEX_NO_UPDATE=1` turns the whole thing off.

Every release is installed over the previous one on real Windows and Ubuntu
machines (x64 and arm64) before it ships - the installer, the `.deb`, the
AppImage and the snap - and fails unless one copy is left, of the new version,
where the old one was, with your accounts and settings as the old one left
them.

> On Windows this only works because the app installs **per-user**. An install
> under `C:\Program Files` needs administrator rights to replace its own files,
> so every update would stop at a UAC prompt - which is why the installer does
> not offer a machine-wide install.
>
> ⚠ **The portable Windows copy does not update itself either**, for a
> different reason: it is one self-extracting `.exe`, with no install directory
> to patch and no installer to hand the running copy over to. As on macOS
> (below), nothing is downloaded that could not be applied: *App settings →
> Updates* says that this copy does not update itself and offers a
> **Download** button. Updating is: fetch the new `.exe`, put it over the old
> one. The `filex-data` folder beside it is untouched, so your accounts and
> settings survive.
>
> ⚠ **On macOS the app does not update itself yet.** The updater refuses to
> swap an unsigned app (Squirrel.Mac checks the signature of what it installs),
> so until the build is signed a new version means downloading the new `.dmg`
> yourself. A build that cannot swap itself downloads nothing, and *App settings →
> Updates* shows the new version with a **Download** button instead.

---

## Where your data lives

| What | Where |
|---|---|
| Account tokens | Your OS keychain (Windows Credential Manager / macOS Keychain / libsecret). The app **refuses to store a token in plaintext** if the keychain is unavailable. |
| Which folders are paired | `~/.filex/sync/pairs.json` - shared with the CLI |
| Sync bookkeeping (and an older version's local trash, swept after 30 days) | `~/.filex/sync/` |
| Window state, account list | The app's own config directory |
| Documents open through "Open with" | One small record per document in `openwith/` under the app's config directory - the note of which local file a working copy has to go home to. It is written before the editor opens, which is what makes a crash recoverable, and removed when the copy is cleaned up. |
| The kinds your servers open | `openwith-apps.json` under the app's config directory: which kinds each server's apps open, the answers you asked filex to remember when more than one does, and what the system was told - so a kind is taken back from "Open with" even when its server is gone before the next start. Kinds and app names only; no token. |
| An edit that could not be written back | `openwith-recovered/` under the app's config directory, when even the document's own folder refused the write. The dialog names the exact path. |

**The portable copy moves every one of those rows into one folder beside the
`.exe`** - including `~/.filex/sync`, which is otherwise shared with the CLI.
See below.

Signing out removes the account and its token, and stops syncing its folders.
**Your files are left exactly where they are** on both sides - unpairing is not
deleting.

---

## Portable (Windows)

`filex-desktop-portable-x64.exe` is one file. Nothing is installed, nothing is
written to the registry, and there is no Start-menu entry. Put it on a USB
stick, in `Downloads`, on a machine where you are not allowed to install
software, and double-click it.

**Everything it keeps goes in a `filex-data` folder next to the `.exe`** - the
account list, your settings, the log, the drag-out cache, the working copies of
documents opened with *Open with filex*, and the sync engine's own bookkeeping.
Delete the folder and nothing of yours is left on a machine that is not yours;
*App settings* shows its exact path with a button that opens it.

```
D:\
├── filex-desktop-portable-x64.exe
└── filex-data\          ← everything. Delete this and you are gone.
```

Move both to another folder - or another disk - and the app carries on with the
same accounts. Copy only the `.exe` and it starts fresh beside its new home.

Two things it does **not** do, on purpose:

- **It does not update itself.** See [Updates](#updates).
- **Your accounts do not travel between machines.** Tokens are encrypted with
  the machine's own keychain (Windows DPAPI), so a `filex-data` folder carried
  to a different computer - or to a different Windows account - cannot be
  decrypted there and you sign in again: a stick left behind on a train does
  not hand anyone your server.

> ⚠ **If the `.exe` sits somewhere it cannot write** - `C:\Program Files`, a
> read-only stick, a share mounted without write access - it still starts, falls
> back to `%APPDATA%\@brftech\filex-desktop-portable` and **says so in App settings,
> with the path**. That directory is deliberately not the installed app's own
> profile: a copy carried in from outside must never read or write the accounts
> of whoever owns the machine.

While it runs, the app unpacks itself into a temporary directory (that is what
a single-file `.exe` is) and removes it again when you quit. Only the `.exe`
and its `filex-data` are left where you put it.

---

## Troubleshooting

**A folder dragged out stayed empty** - update the app: two causes of it were
fixed in 0.27.2 and 0.27.3. If it still happens, the log at
`%APPDATA%\@brftech\filex-desktop\logs\filex-desktop.log` (Windows) says which
step stopped: look for the `[drag]` and `[xfer]` lines of that gesture.

**"Could not find where it was dropped" after dragging out** - the drop went to an
application rather than a folder, so there was nowhere on disk to put the file.
Drop into a folder (or the desktop), or drag it again once the window says that
it is ready.

**"Could not reach &lt;server&gt;"** on the file view - the server did not answer
the file listing: it is down, or this computer is off the network. *Try again*
once it is back. (A server that answers but refuses the credential shows
**Signed out of &lt;server&gt;** instead - see
[Signed out by the server](#signed-out-by-the-server). Use **Reconnect** there;
do not sign out first: signing out forgets which folders the account was
keeping on this computer.)

**Nothing syncs, and App settings says the engine is missing** - the package could
not find the `filex` binary it ships with. Reinstall, or point the app at a CLI
you have with `FILEX_CLI=/path/to/filex`.

**A folder shows "attention"** - the line under it is the engine's own last
message; `filex sync run --pair <id>` in a terminal shows the same thing with
more detail. It is the news from that folder's LAST round, not a verdict: it
clears by itself (and the dot on the rail turns back) as soon as a later round
of the same folder goes through.

**An Office document will not open**, or the editor area stays blank - first
check that your server has an office editor at all: the Office editor app
installed, or an ONLYOFFICE Document Server configured
([Office editing](ONLYOFFICE.md)); the web app in your browser is the quickest
test.
If it works there but not here, update the app: on v0.13.4 and older the
editor's config request was answered `401` because the app's token never
reached it, and **Open in new tab** did nothing. A build older than v0.13.0
opens on an admin panel instead of your files.

**Double-clicking a .docx still opens the old app** - installing filex adds it
to the "Open with" list; it does not become the default. Pick it once: *App settings
→ Open documents with filex* takes you to the right place on your OS. On Windows
that page is the only place the default can be set at all.

**"None of your filex servers opens .psd files"** - no app on a server you are
signed in to opens that kind (the message lists the kinds they do open). An
administrator adds one from the app store; after that, *App settings → Open
documents with filex → Refresh* (or the next double-click) finds it. A server
named as "could not be asked" was not reachable: try again once there is an answer.

**filex is not under "Open with" for a kind its apps open** - on macOS, in the
Microsoft Store copy and in the snap the list is fixed when the package is
built, from the app store's catalog: an app installed from elsewhere is not in
it ([Which kinds open with filex](#which-kinds-open-with-filex-and-where)). The
portable `.exe` registers nothing at all.

**"Sign in to filex first"** - the app has no account yet, so there is no server
to open the document on. Add one and try again.

**The edit did not reach my document** - filex tells you when a write-back
fails, and names where it kept your edit. If you saw no message, look for
`[openwith]` lines in the log
(`%APPDATA%\@brftech\filex-desktop\logs\filex-desktop.log` on Windows): every
upload, write-back and cleanup leaves one.

**A document window froze, or what you type no longer reaches the server** -
close the window and open the document again; if that does not help, quit
filex from the tray and start it again. Then look at the log
(`%APPDATA%\@brftech\filex-desktop\logs\filex-desktop.log` on Windows) for
`[docwin]` and `[docreq]` lines from that time: every document window - the
viewer, the "Open with filex" editor and the app store - writes what went
wrong in it there. Each line names its window (`doc#3`) and the `opened` line
names the file:

```
2026-11-18T15:14:02.118Z [docwin] opened {"win":"doc#3","kind":"editor","name":"Report.doc","uptimeMin":412}
2026-11-18T15:14:31.920Z [docwin] unresponsive {"win":"doc#3","pid":21460}
2026-11-18T15:14:39.004Z [docwin] responsive {"win":"doc#3","ms":7084}
2026-11-18T15:15:10.442Z [docwin] frame gone {"win":"doc#3","frame":"https://office.example.com/web-apps/apps/documenteditor/main/index.html","pid":30112}
2026-11-18T15:15:12.507Z [docwin] console error {"win":"doc#3","msg":"Uncaught TypeError: …","src":"/apps/office/editor.js:1234","repeated":12}
2026-11-18T15:15:20.731Z [docreq] request waiting {"win":"doc#3","method":"POST","path":"/api/files/plugins/ui/office/editor/coedit/*/append","type":"xhr","ms":15004}
2026-11-18T15:15:52.016Z [docreq] request failed {"win":"doc#3","method":"POST","path":"/api/files/plugins/ui/office/editor/coedit/*/append","type":"xhr","error":"net::ERR_CONNECTION_RESET","ms":46289}
2026-11-18T15:28:40.209Z [docwin] closed {"win":"doc#3","ms":878091}
```

| Line | When |
|---|---|
| `[docwin] opened` / `closed` | the window opened (`kind`: `viewer`, `editor` or `store`; `uptimeMin`: how long the app had been running) / closed (`ms` it was open; `unresponsiveMs` if it was stuck when it closed) |
| `[docwin] unresponsive` / `responsive` | the page stopped answering / answers again, with how long it was stuck |
| `[docwin] renderer gone` | the page's process ended (`reason`, `exitCode`) - the window is blank from then on |
| `[docwin] frame gone` | a frame inside the page whose own process ended - an editor served from another address (an ONLYOFFICE Document Server) runs in one: the window around it still answers, typing does not |
| `[docwin] load failed` | the page or a frame in it could not be loaded |
| `[docwin] console error` | an error the page reported: at most 10 a minute per window; `repeated` counts the same error held back, `dropped` the others; `held back` at the close says what was never written |
| `[docreq] request failed` | a request to the account's server ended without an answer (`error`: Chromium's `net::ERR_…`). A request the page itself cancelled is left out unless it had waited 15 seconds with no answer |
| `[docreq] request http` | the server answered with an error status (`404` aside) |
| `[docreq] request waiting` / `request slow` | no answer after 15 seconds / the answer, when it finally came |

None of these lines carries a password, a token or a header: the address of
the account's server is left out, a value that could be a credential (a
`token=`, `key=`, `ticket=` or `password=` parameter, a share or download
link's secret, anything that looks like a key) is written as `*`, and file
names are kept. The lines are for a bug report: attach the log.

**filex recovered an unsaved edit** - the app was closed or crashed while a
document was open, and the working copy on the server was newer than the file on
your disk. The newer version is beside your document as
`<name>.filex-recovered-<time>.<ext>`; compare the two and keep the one you
want. Your original was not overwritten.
