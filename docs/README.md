# filex documentation

Self-hosted file manager - a Go backend with a Vue 3 / React / Web Component
frontend, and pluggable **storage**, **auth**, **DB** and **queue** drivers.

New here? Start with [Installation](INSTALLATION.md), then add a storage
([Storage](STORAGE.md)) and, if you want, sign-in via [SSO](SSO.md).

## Getting started

- [Installation](INSTALLATION.md) - minimal → full Compose → Helm → binary, and
  [nightly builds](INSTALLATION.md#nightly-builds) (the image and the desktop app
  of every night that passed its tests, on filex.sh/nightly and the Snap Store's
  `edge`; not supported), and
  [GPU installation (for videos)](INSTALLATION.md#gpu-installation-for-videos):
  a graphics card for the video apps' conversions (Intel and AMD through
  VA-API and Quick Sync, NVIDIA through NVENC) on Docker, Compose, Helm (the
  `gpu` block), the binary and the app stores, and what the log line says
  when the GPU is not used; [sign-in settings in the chart](INSTALLATION.md#sign-in-settings-in-the-chart)
  (0.66: a Helm key for every OIDC, LDAP and header-proxy setting, switches
  written as given, `false` included, and `extraEnv` winning over a key)
- [Configuration](CONFIGURATION.md) - every `FILEX_*` variable + `config.yaml`,
  and [which variables only seed a setting](CONFIGURATION.md#variables-that-seed-a-stored-setting)
  that then lives on the admin panel (0.57: the server defaults,
  `FILEX_TRUSTED_PROXIES`, the external services; `filex settings reseed`),
  [streaming media](CONFIGURATION.md#streaming-media) (0.63: how many
  conversions the apps' players may run, and the share links' own pool) and
  [the ImageMagick security policy](CONFIGURATION.md#imagemagick-security-policy)
  (0.63: what filex's own policy refuses, and the check at start),
  [waiting for the database](CONFIGURATION.md#waiting-for-the-database) (0.64:
  `FILEX_DB_WAIT`, how long a start waits for a database that is still
  starting), [the database password apart from the DSN](CONFIGURATION.md#the-password-apart-from-the-dsn)
  (0.66: `FILEX_DB_PASSWORD`, written into the DSN by filex),
  [the secret key](CONFIGURATION.md#the-secret-key) (0.68: what it seals - the
  ONLYOFFICE secret saved on its card, two-factor, OIDC, webhook and SMTP
  secrets - and the session tokens and recovery codes kept as digests
  whatever the key), [new accounts and open registration](CONFIGURATION.md#new-accounts-and-open-registration)
  (0.64) and the [public URL](CONFIGURATION.md#public-url), which since 0.64 can be
  set on the admin panel
- [Features](FEATURES.md) - every feature as its own entry: how it behaves, its
  limits and the guide that documents it
- [Admin panel](ADMIN-PANEL.md) - the administrator's menu: where every page
  lives (eight groups down the side of the page), what each was called before, who is offered which
  page, the keyboard, screen readers and the phone's drawer; and the panel's
  [search](ADMIN-PANEL.md#search) (pages, settings, people, API keys, apps, storages, shares, files,
  the `file:` / `user:` … prefixes, recent searches), the warning under
  [every setting that turns a protection off](ADMIN-PANEL.md#settings-that-turn-a-protection-off) (0.59),
  [the public address](ADMIN-PANEL.md#the-public-address) card (0.64),
  [File activity](ADMIN-PANEL.md#file-activity) (0.72): one row per file operation
  and download on every protocol, with who, from where and through what,
  filtered and exported as CSV, and [Rewind](ADMIN-PANEL.md#rewind) (0.76): a
  storage or a folder back to an earlier moment
- [Databases](DATABASES.md) - SQLite, PostgreSQL, MySQL/MariaDB: which to pick,
  what each needs, and what "supported" is checked to mean
- [Releases](RELEASES.md) - every release with a plain-English summary
  (generated from the GitHub releases when a release is cut, by
  `npm run releases`)
- [Updates](UPDATES.md) - how filex checks for, and installs, a new release
- [Diagnostics](CLI.md#filex-doctor---check-a-local-installation) - `filex doctor` on
  the server, or **Admin → Diagnostics** for a platform
  administrator: the staging disk, pending migrations, settings that override the
  configuration, app errors, the update feed and every writable storage, probed with
  a tiny object that is removed again, so a run leaves nothing behind (0.69)
- [FAQ](FAQ.md) - questions people ask, each with a short answer and the guide
  that has the whole of it (keeping share links open behind Cloudflare Access
  or another login proxy)
- [Demo mode](DEMO.md) - running filex as a public playground: the published
  account (counted per address, never locked for everybody), the read-only
  guard over the whole admin surface - the MCP admin tools included - and what
  a demo does *not* publish (the visitors' and the operator's addresses)

## Storage

- [Storage](STORAGE.md) - how mounts work, adding one, and the adapters:
  local · S3 / S3-compatible · SFTP · WebDAV · FTP · SMB/CIFS - including
  [symlinks inside a local storage](STORAGE.md#symlinks) and the
  *Follow symlinks that leave this folder* option, and
  [catalog repair](STORAGE.md#catalog-repair) (0.63: a scan puts a row filed
  under the wrong folder back, or only counts it)
- [Private and self-signed certificates](STORAGE.md#private-and-self-signed-certificates) -
  trust the CA and keep the check on, or turn it off for one storage or
  replication target (0.59); turning it on for a saved connection needs the
  password typed again
- [Moving files between storages](STORAGE.md#moving-files-between-storages) - what
  copy, cut and drag mean when the two ends are different storages, and
  [transfer controls](BACKEND.md#transfer-controls) (0.69): pause a copy or move
  between storages, resume it where it stopped, retry what failed, in the
  operations center or over the API
- [Ordering storages](STORAGE.md#ordering-storages) - the order the navigation
  panel lists the drives in: each person's own (drag, or the row menu), else the
  one the administrator set on the Storages page, else creation order
- [NAS over NFS / SMB](STORAGE.md#nas-nfs-smb-and-friends) - mount it with the
  OS, serve it with `local`, and the three traps that come with it
- [Slow storage](STORAGE.md#slow-storage) - what is already cached, and what is
  actually worth tuning
- [Lazy catalogue](LAZY-CATALOGUE.md) - `sync_mode: lazy`, **Live watching**,
  the default for a new local storage: list the opened folder from disk at
  once, catalogue it first, fill in the rest in the background or only on open;
  the deletion-safety invariant, the watch budget, network filesystems (no
  watch, every open from disk) and what search, sizes and usage say meanwhile
- [Usage and cost](USAGE.md) - reading the provider's own daily report, pricing it
  with a table you can edit, and the two rows that must never be added together
- [filex-watch](FILEX-WATCH.md) - when a storage's disk is on another machine (a
  NAS share, an SFTP server): the small agent that runs there and reports the
  folders that change, its key, install on Linux, Docker, Windows and macOS,
  settings, the protocol and troubleshooting
- [Storage plugins](PLUGINS.md) - teaching filex a backend it does not ship:
  installing one, upgrading it in place, and writing one (the protocol, the Go
  SDK, presigned URLs and multipart) - plus **conformance**, the probes that
  refuse a plugin which cannot do what it claims, and
  [updates from a source](PLUGINS.md#updates-from-a-source) that wait for your
  review, [installing one from an app store](PLUGINS.md#installing-from-a-store)
  (0.55: pinned, signed and checked by the store's
  [plugin validator](PLUGINS.md#the-stores-plugin-validator), a paid one's
  license), [what a signature covers](PLUGINS.md#what-is-signed) (0.55: the
  plugin, its version, its platform and its SHA-256; the old SHA-256-only
  form taken with a warning during its
  [compatibility window](PLUGINS.md#compatibility-window)), each plugin's [log](PLUGINS.md#plugin-log), and
  [an entry the storage could not answer for](PLUGINS.md#an-entry-your-stat-cannot-answer-for)
  (kept, marked, and left alone until the storage answers)
- [Apps (app plugins)](APP-PLUGINS.md) - sandboxed WebAssembly apps that add
  actions to the file menu, screens filex draws for them, and public links for
  outside participants: the seven that ship (**e-Signature**,
  `BRF-Tech/filex-sign`, **Convert**, `BRF-Tech/filex-convert`, the **Office
  editor**, `BRF-Tech/filex-office-editor`, **filextext**,
  `BRF-Tech/filextext-app`, **draw.io**, `BRF-Tech/filex-drawio`, the
  **Video player**, `BRF-Tech/filex-video`, and **Folder colors**,
  `BRF-Tech/filex-folder-colors`), installing
  one from GitHub through the permission review, or
  [from a store](APP-PLUGINS.md#installing-from-a-store) - its
  [paid apps](APP-PLUGINS.md#paid-apps), and
  [the store screen](APP-PLUGINS.md#the-store-screen) where the people of
  this filex browse a store's catalog and ask for an app (0.53) -
  [install requests](APP-PLUGINS.md#install-requests) (an API key asks, an
  administrator decides), what the administrator controls,
  [app permissions](APP-PLUGINS.md#app-permissions) handed out per role and per
  person, [updates](APP-PLUGINS.md#updates) that each wait for an
  administrator and [going back](APP-PLUGINS.md#going-back) to the previous
  version, [an app's own interface](APP-PLUGINS.md#an-apps-own-interface) (a
  viewer for a file type, in a sandboxed frame; 0.55: frames of its own
  package, `blob:` reads and printing through filex, each asked for and shown
  in the review; 0.56: an app that asks for encrypted folders edits a file of
  an unlocked folder or an open vault, which the browser decrypts for it and
  encrypts again, and one that asks for editing together runs its session
  through filex's relay - the server decrypts nothing for an app), apps that
  wake up on their own,
  [signing documents end to end](APP-PLUGINS.md#signing-documents-end-to-end)
  (inside and outside signers, PINs, deadlines, the audit trail, verifying, your
  own certificate authority), [converting files](APP-PLUGINS.md#converting-files),
  [default apps](APP-PLUGINS.md#default-apps-which-app-opens-a-file-and-which-draws-its-thumbnail)
  (which app opens a kind of file and which draws its thumbnail, Open with and
  "Always use this app"), [setting an app up](APP-PLUGINS.md#setting-an-app-up)
  (0.60: its wizard, the addresses it answers on, Reconfigure,
  [an app's own data](APP-PLUGINS.md#an-apps-own-data)),
  [short links](APP-PLUGINS.md#short-links) through an app holding the
  link-shortener role (0.64: a code of your own, when the app lets you choose),
  [a viewer on share links](APP-PLUGINS.md#a-viewer-on-share-links-063) (0.63:
  **Run on share links**, and what to weigh before turning it on),
  [folder colours](APP-PLUGINS.md#folder-colours-folderslook-066) (0.66: an app
  holding `folders:look` sets a folder's colour and icon, the person's own or the
  team's), what guards an app's public links, limits, troubleshooting
- [Writing an app plugin](PLUGIN-KIT.md) - the manifest (and the
  [user permissions](PLUGIN-KIT.md#user-permissions-what-an-administrator-hands-out)
  an app declares for the administrator to hand out), the
  [compatibility window](PLUGIN-KIT.md#compatibility-window) filex keeps for
  an app built for an earlier release, the exports,
  every host function and its permission, the screen catalogue, **an app's own
  interface** (HTML/JS in a sandboxed frame, the `@brftech/filex-app-ui` SDK,
  with or without a module), the **hourly
  wake-up** that lets an app schedule its own work to the minute, the test kit
  that runs before the wasm build, and a signing walk-through with stock Go
- [App plugin wire contract](APP-PLUGINS-API.md) - the exact routes, JSON
  shapes and frontend conventions the explorer, admin panel and public shell
  are built against; [printing a PDF](APP-PLUGINS-API.md#printing-a-pdf-uiprint-055)
  (`ui.print`: filex's print page, asked every time, printed on the person's
  *Allow*), [pictures from the camera](APP-PLUGINS-API.md#pictures-from-the-camera-uicamera-075)
  (`ui.camera`, 0.75), [which rows say `encrypted`](APP-PLUGINS-API.md#which-rows-say-encrypted)
  [a file of an encrypted folder, in the clear](APP-PLUGINS-API.md#a-file-of-an-encrypted-folder-in-the-clear-encrypted_folders-056)
  (`encrypted_folders`, `files:e2e-plaintext`, 0.56)
  and [editing together](APP-PLUGINS-API.md#editing-together-coedit-056)
  (`coedit.*` through filex's relay, `files:co-edit`, 0.56; defined in 0.55),
  and [streaming media](APP-PLUGINS-API.md#streaming-media-mediastream-063)
  (`media:stream`, `media_stream_open`, `media_probe`, a player's frame, and
  [what a transcode may say](APP-PLUGINS-API.md#what-a-transcode-may-say), 0.63),
  [folder appearance](APP-PLUGINS-API.md#folder-appearance-066-permission-folderslook)
  (0.66: `folder_look_get` / `folder_look_set`, the `color` and `emblem` field
  types, the SVG allowlist) and
  [per-file state goes with its file](APP-PLUGINS-API.md#per-file-state-goes-with-its-file)
  (0.66: an app's records follow a rename, a move and the trash)

## Language & direction

- [Writing a language pack](PLUGIN-KIT.md#writing-a-language-pack) - adding a
  language to filex without waiting for a release: what makes a manifest a
  language pack, the exported catalogue and the per-key context that comes with
  it, the byte limits, CLDR plural categories (`<key>_few` …), the `server.*`
  table that carries the text the server writes - mail, notifications, the
  pages behind a link - and, since 0.75, the desktop app's and the phone app's
  own words, and the validator that refuses a pack this version would not accept. Spanish, German and French ship as examples, and
  `BRF-Tech/filex-lang-template` is the template to start from
- [Right-to-left languages](RTL.md) - how filex turns for Arabic, Hebrew,
  Persian, Urdu: the one list that decides, the `dir` rule for pages and
  embeds, what never mirrors (document space, machine text), mixed-direction
  text, and the logical-properties rule the RTL guard test enforces

## Reaching filex without a browser

- [Protocols](PROTOCOLS.md) - the map: which protocols filex connects *to*, which
  it can be *reached as*, and the credential each one takes; FTPS refuses
  [plain FTP](PROTOCOLS.md#plain-ftp) until an administrator allows it (0.59);
  [large objects and long completions](PROTOCOLS.md#large-objects-and-long-completions)
  (0.66: past 5 GiB to an S3 storage in parts, a long completion kept alive,
  one completion of an upload at a time); an S3 key's
  [virtual bucket](PROTOCOLS.md#the-one-thing-to-understand-first-credentials)
  (0.67: a bucket name of its own, the only one it answers to); a file read
  over WebDAV or the S3 gateway [opens inert in a browser](PROTOCOLS.md#what-every-protocol-shares),
  like the preview (0.68)
- [WebDAV](WEBDAV.md) - mapping a drive from Windows / macOS / Linux, and what
  its locks do (0.73: a lock ends with the file it is on, so a program's *Save
  as* works on a mapped Windows drive; 0.75: they are kept in the database, last
  an hour at most without a renewal, and are the ones
  [the file lock API](API.md#file-locks) gives out)
- [`filex mount`](PROTOCOLS.md#filex-mount) - a remote server over ordinary
  HTTPS: a folder on Linux and macOS, a drive letter on Windows, through FUSE,
  WinFsp or an SMB or WebDAV server of its own ([how](CLI.md#how-the-drive-is-attached));
  ⚠ not a sync. [Files other people work
  on](CLI.md#files-other-people-work-on): an open reads the server's current
  version, a save that meets one you had not opened keeps both (0.73; 0.74.2:
  also from Word, Excel and PowerPoint, which save by replacing the file);
  [who is editing a document](CLI.md#who-is-editing-a-document) (0.75);
  [encrypted folders](CLI.md#encrypted-folders-on-the-drive), decrypted on your
  computer, and [a mount as a service](CLI.md#as-a-service) (0.76)
- [CLI client](CLI.md) - `filex client` and `filex sync` against a remote server:
  [copy and move](CLI.md#mkdir--rm--mv--cp) across storages, [the trash and
  versions](CLI.md#trash--versions), [tags](CLI.md#tag), [app
  actions](CLI.md#actions--run), [archives](CLI.md#archive), [plugin install
  requests](CLI.md#plugin-requests), [signing in to a tenant by its
  realm](CLI.md#multi-tenant-servers-the-realm) and
  [`filex encrypt`](CLI.md#filex-encrypt---make-a-folder-an-encrypted-folder)
  and [`filex vault`](CLI.md#filex-vault---a-vault-on-a-server), and
  [`filex coedit`](CLI.md#filex-coedit---editing-a-file-together), which edits a
  text together with people in the browser,
  from the command line, a refusal printed as the server's own sentence; a saved session goes only to the address it was saved
  with ([connecting](CLI.md#connecting)), and so does
  [the switch for a self-signed certificate](CLI.md#a-server-with-a-self-signed-certificate) (0.59); and
  [`filex plugin-validator`](CLI.md#filex-plugin-validator---an-app-stores-conformance-runner),
  the conformance runner an app store runs storage plugin builds through (0.55)

## Authentication & access

- [SSO (OIDC)](SSO.md) - sign in with Keycloak / Auth0 / Authentik / Okta / …;
  [coming back to another app after SSO](SSO.md#coming-back-to-another-app-after-sso)
  and [signing in inside a frame](SSO.md#signing-in-inside-a-frame) (0.63), and
  [storages with access control off](SSO.md#first-sign-in-and-storages-with-access-control-off)
  where a provider opens an account at a first sign-in,
  [how a person is recognised](SSO.md#how-a-person-is-recognised) and
  [changing an email address](SSO.md#changing-an-email-address), which its owner
  confirms (0.75)
- [LDAP & reverse-proxy auth](LDAP.md) - Active Directory / LDAP, [groups](LDAP.md#groups)
  (0.66: read from `memberOf` unless another attribute is named, set up on the
  panel or from the environment alike) and [directory sync](LDAP.md#directory-sync), several
  directories, header auth
- [Sign in with an operating-system account](OS-LOGIN.md) - Windows (local or domain) and Linux PAM,
  the first-sign-in rule, the e-mail token, and how the provider is tested
- [Bot protection (CAPTCHA)](BOT-PROTECTION.md) - Cloudflare Turnstile or
  Google reCAPTCHA on the sign-in, a link's PIN and a file request's upload,
  with a local proof of work when the provider cannot be reached (0.58)
- [Sign-in attempt limits](CONFIGURATION.md#sign-in-attempt-limits) - wrong
  passwords counted per account and per address on the web form, WebDAV, FTPS
  and SFTP, the lock that doubles up to 15 minutes, the IP allow-list, the
  **Sign-in limits** page and its API, and
  [`FILEX_TRUSTED_PROXIES`](CONFIGURATION.md#server--networking): the proxies
  whose `X-Forwarded-For` filex believes - by default
  [`auto`](CONFIGURATION.md#trusted-proxies), worked out from where filex runs
  (a proxy on the host in front of the container, on another machine, or a
  public hop such as a CDN's edge has to be listed; the page names one that
  is not)
- [Requests from other origins](CONFIGURATION.md#requests-from-other-origins) -
  why a change sent from another site with a visitor's session is refused
  (`403 cross_origin_refused`), what passes with no setting, and
  `FILEX_CORS_ALLOWED_ORIGINS` for a page of yours that needs it
- [Security headers and framing](CONFIGURATION.md#security-headers-and-framing) -
  who may show filex's pages in a frame (`FILEX_FRAME_ANCESTORS`: a home
  dashboard, and since 0.55 the sites the web component runs on when its apps
  print, since filex's print page is framed there)
- [RBAC, folder access & API tokens](RBAC.md) - account roles, per-storage RBAC, per-item grants
  (**Admin → Folder access**), what an API token's verbs allow on every surface,
  [comments, a permission with a level](RBAC.md#permissions-with-a-level-comments)
  (`comments:rw` to add and delete one, since 0.53), the acts that need an
  administrator signed in, and why
  [new storages start with it on](RBAC.md#new-storages-start-with-it-on) (0.63);
  [what a new account starts with](RBAC.md#what-a-new-account-starts-with) (0.64:
  a role, groups and a storage or folder for every account a provider opens,
  [a folder of its own](RBAC.md#a-folder-of-its-own) and
  [open registration](RBAC.md#open-registration)), and how
  [grants follow a rename, a move and a delete](RBAC.md#grants-follow-a-rename-a-move-and-a-delete)
  (0.64)
- [Roles & per-user permissions](PERMISSIONS.md) - what an account may do: 30
  permissions, built-in and custom roles, per-person exceptions, delegated
  admins, the permissions installed apps declare, public links that follow
  their creator's right to share, per-protocol enforcement
- [Groups](GROUPS.md) - named sets of people: folder access and a role for
  everyone in them, members by hand or through the groups a sign-in carries
  (OIDC, LDAP, operating system, header proxy), per tenant;
  [the role](GROUPS.md#the-role) a group gives (a custom role or Administrator)

## Integrations

- [Bulwark Mail](INTEGRATION.md#example-bulwark-mail) - the filex plugin for the
  Bulwark webmail ([BRF-Tech/filex-bulwark](https://github.com/BRF-Tech/filex-bulwark),
  MIT): attach files from filex, save attachments and messages to filex, send
  large files as links; it connects with **Allow**, and the key stays on the
  Bulwark server
- [AI search and suggested tags](AI-SEARCH.md) - search by meaning and tag
  suggestions over a local Ollama, OpenAI or an OpenAI-compatible server: off by
  default, what is sent where, setting it up, the index in filex's own database,
  the limits and the API
- [AI assistant](AI-ASSISTANT.md) - the assistant in the explorer (0.57): Anthropic,
  OpenAI or an OpenAI-compatible server, or a fully local Ollama; it works
  through the MCP tools as the person who asks, a change that can be undone
  carries Undo and one that cannot waits on an approval card, encrypted folders
  and the vault never reach a model, every file content sent is audited, the
  `ai.assistant` permission, conversations kept per person on the server
- [Office editing](ONLYOFFICE.md) - in-browser editing of Office documents:
  [the Office editor app](ONLYOFFICE.md#the-office-editor-app) (no
  Document Server, alone or together; from its 0.4.0 its
  [office engine](ONLYOFFICE.md#the-office-engine-without-a-document-server)
  also draws office thumbnails and runs the apps' office conversions on the
  server), and
  [an ONLYOFFICE Document Server](ONLYOFFICE.md#the-onlyoffice-document-server-optional),
  supported and optional; New
  document, and [drafts](ONLYOFFICE.md#drafts-nothing-is-in-the-folder-until-you-save):
  nothing is in the folder until you save; the three addresses that must work,
  the **Test** that fetches through a document's own door and warns when JWT is
  off, [the shared secret](ONLYOFFICE.md#2-point-filex-at-it) (0.68:
  `FILEX_ONLYOFFICE_JWT` read from the environment and never stored, one saved
  on the card sealed with the secret key), and [what "Download failed" was](ONLYOFFICE.md#failure-editor-shows-download-failed)
  (the editor says which of its two failures it was), and
  [CSV files](ONLYOFFICE.md#csv-files): a `.csv` opens in ONLYOFFICE's
  spreadsheet and is saved back as the same kind of CSV - its delimiter,
  line ends and encoding (0.51);
  [when the document changes while it is open](ONLYOFFICE.md#when-the-document-changes-while-it-is-open)
  (never saved over: reloaded, or a question) and
  [the editor in a frame of its own](ONLYOFFICE.md#the-editor-in-a-frame-of-its-own)
  (`FILEX_ONLYOFFICE_FRAME_ORIGIN`: the editor's script on the Document
  Server's origin, not in filex's pages) (0.53);
  [the editor's language](ONLYOFFICE.md#the-editors-language): each person's
  own filex language, or one for everybody (`FILEX_ONLYOFFICE_LANG`) (0.54)
- [The Office editor app](OFFICE-EDITOR.md) - what the app does from its 0.4.0
  (filex 0.57): 45 kinds in the browser (`.doc`, `.xls`, `.ppt`, `.rtf`, `.csv`
  and the templates included), saves beside the file and conflict copies,
  password-protected documents, dictionaries, macros, editing together and
  encrypted folders; on the server the office engine (`engine.zip`, x2t and
  the editor's layout in WebAssembly) that draws office thumbnails and runs
  the apps' office conversions; installing and updating it, which release for
  which filex, running without a Document Server, moving from one (the
  Office and previews row the environment leaves behind), known limits

## Features

- [Desktop app](DESKTOP.md) - Windows/Linux/macOS app: multiple accounts, background sync,
  [dragging files out onto the desktop](DESKTOP.md#dragging-files-out),
  [Send to filex](DESKTOP.md#send-to-filex-from-your-file-manager) in the file
  manager's menu (0.75), [the window without the server](DESKTOP.md#without-the-server)
  (0.75),
  [opening Office documents off your own disk](DESKTOP.md#opening-documents-from-your-computer)
  ([a save in another format](DESKTOP.md#a-save-in-another-format),
  [when the file changes while it is open](DESKTOP.md#when-the-file-changes-while-it-is-open)),
  [the App store in a window](DESKTOP.md#the-app-store),
  [a portable Windows copy that installs nothing](DESKTOP.md#portable-windows),
  [the notification bell and your account menu in the window](DESKTOP.md#notifications-and-your-account),
  [the account's language, which is the app's](DESKTOP.md#language) (0.54),
  [the sync engine's own sentences under each folder](DESKTOP.md#the-engines-event-stream) (0.54),
  [the web app installed on a phone or a tablet](DESKTOP.md#on-a-phone-or-a-tablet-the-web-app),
  and on Linux [Chromium's sandbox](DESKTOP.md#appimage-on-recent-ubuntu)
  (the one-time AppArmor profile an AppImage needs on recent Ubuntu; the snap
  relies on [its strict confinement instead](DESKTOP.md#the-snap-and-the-sandbox),
  and is built on `core24` since 0.55);
  [updates](DESKTOP.md#updates), each release first installed over the previous
  one on Windows and Ubuntu, x64 and arm64 (0.55);
  [Files On-Demand in File Explorer](DESKTOP.md#files-on-demand-in-file-explorer-windows)
  on Windows: every file listed, downloaded when it is opened (0.68);
  [plain HTTP to a private IPv4 address you typed](DESKTOP.md#signing-in), after a
  warning (0.69), [an account's own folder kept under its owner's
  name](DESKTOP.md#keeping-folders-on-this-computer) (0.69), and
  [a single file synced where it belongs](DESKTOP.md#a-single-file), such as
  a settings file (0.71)
- [Phone app privacy](MOBILE-PRIVACY.md) - what the filex app for Android sends and to
  whom, what stays on the phone, and what each permission is for (English and
  Turkish); the app and its store page open this page
- [Folder sync](SYNC.md) - how a folder on your PC is kept in step with the server;
  [the engine's event stream](SYNC.md#the-event-stream---json) a program (the desktop
  app) reads instead of its lines, [`filex sync window`](SYNC.md#filex-sync-window),
  and [Files On-Demand](SYNC.md#files-on-demand-windows) from the command line
  (Windows: placeholders in File Explorer, what stays when a folder leaves it; 0.68)
- [Uploaders](UPLOADERS.md) - a key for one program - ShareX (a one-file
  `.sxcu` made for you, or a template for any filex server), curl, a phone
  shortcut, a script - that puts files into one folder and answers each with a
  public or private link and a deletion link whose opening never deletes; the
  key opens nothing else (0.60)
- [Move to filex](MIGRATE.md) - where to start when your files are somewhere else:
  which way for which service, rclone connected to filex over S3, SFTP or WebDAV
  with settings that were tried, continuing after a break, checking that
  everything arrived, the order of the day you switch
  - [Move from Google Drive](IMPORT-GOOGLE-DRIVE.md) - rclone or Takeout, and what
    becomes of Docs, Sheets and Slides
  - [Move from Dropbox](IMPORT-DROPBOX.md) - rclone, the app's folder or a
    download, and Paper documents
  - [Move from OneDrive or SharePoint](IMPORT-ONEDRIVE.md) - rclone, the app's
    folder or a download
  - [Move from somewhere else](IMPORT-OTHER.md) - WebDAV, S3, SFTP, a NAS or a
    disk, and when no copy is needed
- [Move from Nextcloud](IMPORT-NEXTCLOUD.md) - a person brings the files of
  their own Nextcloud here from the New menu: what moves and what does not,
  running it again, how the sign-in is kept, the administrator's two switches
- [Rules and scheduled jobs](RULES.md) - what filex does with files by itself when they
  arrive or at a time of day, and the approval of rules that delete.
- [Mail and page templates](TEMPLATES.md) - every mail and every page a link
  opens as a Liquid template the administrator (or a tenant's administrator)
  rewrites, with a live preview and a test mail; the public link page's frame,
  its text slots and the class names its CSS can rely on; the pages of an
  app's public address (0.60.1); the sandbox, the sanitizer and the
  Content-Security-Policy behind them (0.60)
- [Uploads](UPLOADS.md) - the staged, resumable upload path: chunked, works on
  every driver, survives a dropped connection; the server's
  [commit](UPLOADS.md#commit) counts its bytes, so a row says how fast and how
  long is left (0.63); [folders that open under a drag](UPLOADS.md#folders-that-open-under-a-drag)
  (0.67); a staged upload's SHA-256 digest, worked out as its chunks arrive (0.69);
  [a file request drop in parts](UPLOADS.md#a-file-request-drop-in-parts), so a
  proxy that caps a request body (Cloudflare's 100 MB) no longer stops a large
  file sent to a file request (0.73.1);
  [resumable uploads an operating system speaks](UPLOADS.md#resumable-uploads-an-operating-system-speaks),
  the draft protocol of Apple's background uploads (0.74)
- [File names](FILE-NAMES.md) - the names filex refuses (and the one rule every
  door asks), a name too long for its storage, invisible and right-to-left
  override characters, spaces at the ends, composed and decomposed spellings,
  what each surface does with a name it cannot carry, and the one list of
  hostile names every surface is tested with
- [Sharing & file requests](SHARING.md) - public download links + upload/file-drop;
  **My shares** and reading a link's PIN back, the one branded public screen and
  its PIN lock-out, the maximum link life, how the folder-ZIP cache is bounded,
  and [a link that follows its creator](SHARING.md#a-link-follows-its-creator);
  a link's state (active, expired, used up, revoked) and the download command
  the server writes for it, and [emailing a link](SHARING.md#emailing-a-link):
  the mail written by the server from the link, never with its PIN (0.54);
  [a file opened in an app on the link](SHARING.md#a-file-opened-in-an-app-on-the-link-063)
  (0.63: a video played on the link's page, where an administrator allows it);
  [dragging a file from the link's page to the desktop](SHARING.md#dragging-a-file-from-the-links-page-to-the-desktop-067)
  (0.67)
- [Thumbnails](thumbnails.md) - image, SVG (a built-in engine, on every
  install), HEIC/AVIF, video, PDF, Office, text and archive previews;
  [folder previews](thumbnails.md#folder-previews); thumbnails that follow
  their file; [thumbnails drawn by apps](thumbnails.md#thumbnails-drawn-by-apps-one-chain-per-kind);
  [folder appearance](thumbnails.md#design-notes-066-folder-appearance) (0.66:
  a folder's color and icon, the person's own or the team's, kept by filex
  and drawn the same in every listing and, since 0.67, in the folder chooser);
  a text or an archive in a script the server has no font for keeps its
  type icon (0.73.2, `no_glyphs`, [Generators & required tools](thumbnails.md#generators--required-tools));
  and [Admin → Maintenance tools → Thumbnail repair](thumbnails.md#repair-catching-up-existing-files)
- [Search](SEARCH.md) - an embedded full-text index with forgiving filename
  matching (separators, several words in any order, folders, typos), VS
  Code-style subsequence scoring, ranked results, `tag:` filters, an index
  that rebuilds itself after an upgrade without going dark, and
  [narrowing a search on the server](SEARCH.md#narrowing-a-search) by type,
  date, size, folder and owner (0.54); [saved searches](SEARCH.md#saved-searches)
  kept on the account and listed in the navigation panel, and
  [OCR for scanned PDFs](SEARCH.md#scanned-pdf-indexing), a queue job of its own (0.69)
- [Realtime updates & presence](REALTIME.md) - the WebSocket an open explorer
  runs on: the ticket, the change and presence frames, how a burst is
  coalesced (and why a plain trailing debounce starves), the 12 s polling
  fallback, [`bell.changed`](REALTIME.md#when-the-bell-has-something-new), sent when a
  notification arrives, [`apps.changed`](REALTIME.md#when-the-installed-apps-change), sent
  when an installed app changes (0.76.2), and [`access.changed`](REALTIME.md#when-access-changes), sent when a
  grant, a role or an encryption policy changes (0.54), and
  [editing together's socket](REALTIME.md#editing-togethers-socket) (0.56)
- [Notifications](NOTIFICATIONS.md) - webhook + in-app bell: the unread badge,
  the full list inside the explorer for everybody, where a click goes, and the
  optional [digest](NOTIFICATIONS.md#the-digest) (kinds turned off are told once per window, folder by
  folder; out of the box everything is told at once);
  [what a notification says](NOTIFICATIONS.md#what-a-notification-says) - the
  server's sentence on every channel, in
  [each receiver's language](NOTIFICATIONS.md#which-language), a webhook's own
  among them - and [Web Push](NOTIFICATIONS.md#web-push) to a phone or a
  browser with filex closed (0.54), and to filex's phone apps through
  UnifiedPush or the relay to Apple (0.74)
- [Trash & versioning](TRASH-VERSIONING.md) - soft-delete/restore + file history;
  [the trash endpoints](TRASH-VERSIONING.md#trash-endpoints): a paged trash, and
  the server's own count of what *Empty trash* deletes (0.54), and
  [deleted folders the trash cannot empty](TRASH-VERSIONING.md#deleted-folders-the-trash-cannot-empty)
  (0.63: **Put back** or **Move to trash**), and
  [access and the trash](TRASH-VERSIONING.md#access-and-the-trash) (0.64: a
  deleted folder's grants go into the trash with it), and
  [programs that save by replacing the file](TRASH-VERSIONING.md#programs-that-save-by-replacing-the-file)
  (0.73.2: a document Excel, Word or PowerPoint saves through `filex mount`,
  WebDAV, rclone, SFTP, FTPS or NFS keeps its row and its history), and
  [files in the trash without an entry](TRASH-VERSIONING.md#files-in-the-trash-without-an-entry)
  (0.75: found, put back or deleted on the admin Trash page)
- [Replication](REPLICATION.md) - primary→replica mirroring, the initial copy of a linked storage & reconcile
- [Quotas](QUOTAS.md) - per-user ceilings and, in multi-tenant mode, a tenant's
  total across its accounts (0.69); the quota a new account starts
  with (for every new account and per role), what counts, when it is
  released, and how a public drop link is billed; a drive's size, which since
  0.64 is what you can open of it; [a quota and the storage limit](QUOTAS.md#a-quota-and-the-storage-limit)
  (0.66: how each door answers a file larger than the storage takes; 0.67:
  SFTP, FTPS and NFS refuse a write over the quota in their own words)
- [Protection & antivirus](PROTECTION.md) - ClamAV scanning, through a local
  binary or a clamd daemon over TCP or a unix socket, plus the trash and version
  retention windows, the share-link life ceiling and how many drafts a person
  may keep, behind one admin screen; and the
  [damaged file check](PROTECTION.md#damaged-file-check) (0.75), which reads the
  stored files again and reports one that no longer matches its SHA-256
- [Archives](ARCHIVES.md) - ZIP/7z/TAR creation, multi-format extraction and encryption providers
- [End-to-end encryption](E2E-ENCRYPTION.md) - client-side WebCrypto folders
  at a level of the owner's choosing: contents only (the default), or contents
  and names; the server stores ciphertext and never receives a key. Encrypting
  a folder you already have, a single file (`.fxe`), files of any size (the
  streamed format), downloading a decrypted copy, recovery keys, optional
  operator key escrow, `filex decrypt` for taking a folder or a file out,
  `filex encrypt` for making one on the command line, exactly what each
  one can and cannot open, and [who may encrypt](E2E-ENCRYPTION.md#who-may-encrypt):
  a tenant's policy, the files.encrypt permission and an administrator's
  approval, asked for with a reason (0.51); and
  [editing in an app](E2E-ENCRYPTION.md#editing-in-an-app): an app you allow
  edits a file of an unlocked folder or an open vault, your browser
  decrypting it for the app and encrypting the save (0.56);
  [live notes](E2E-ENCRYPTION.md#live-notes) between the computers that have a
  folder open, and [what the server can tell without the
  key](E2E-ENCRYPTION.md#what-the-server-can-tell-without-the-key), and what it
  cannot (0.76)
- [End-to-end encryption roadmap](E2E-ROADMAP.md) - what is built
  (`filex encrypt` and large files in an in-place conversion since 0.50, the
  vault level in 0.54, editing in an app in 0.56, encrypted folders on a drive in
  0.76) and the decisions behind the
  vault level
- [Vault format](E2E-VAULT-FORMAT.md) - level 3, built and off by default
  (`FILEX_E2E_VAULT`): the normative format (packs, the encrypted index, keys
  and the nonce rule), the server's single-writer lock and API, garbage
  collection, and the test vectors - a repack among them - the browser, the
  server and the command line are held to
- [Editing encrypted office documents](E2E-OFFICE.md) - the design of
  editing a document in an encrypted folder with ONLYOFFICE in the browser,
  alone or with others, without a server reading it (the editor's Document
  Server answered in the browser, a relay that orders sealed entries), and
  what of it exists: filex 0.56 carries filex's half (the relay, and the
  document handed over and taken back by the browser), and [texts edited
  together](E2E-OFFICE.md#texts) in filex's own editor since 0.76; the editor's side is
  an AGPL app of its own (`filex-office-editor`: 0.2.0 and 0.3.0/0.3.1 for
  filex 0.56, 0.4.0 for filex 0.57 - [OFFICE-EDITOR.md](OFFICE-EDITOR.md)),
  and filex provides the platform it runs on; how the
  app prints (filex's `ui.print`) and [what it does on a phone](E2E-OFFICE.md#on-a-phone)
  (it reads, **Edit** opens the folded desktop editor)
- [Multi-tenancy](MULTI-TENANCY.md) - provider/tenant mode and its switch on
  Admin → Multi-tenant mode, per-tenant isolation on one instance, and [realms](MULTI-TENANCY.md#realms-which-tenant-a-sign-in-is-for):
  the tenant's sign-in name - the Realm field, `realm/name` over SFTP, the
  tenant's own address on WebDAV and FTPS, and the handoff to a tenant's address;
  [apps in a tenant](MULTI-TENANCY.md#apps-in-a-tenant): an app's settings, setup
  answers and switch per tenant, and whose data its unattended work uses (0.74)
- [Tenant self-service](TENANT-ADMIN.md) - the Tenants screen, sign-in providers
  bound to tenants, a tenant's own OIDC and LDAP, platform subdomains, own
  domains proven by a CNAME and their certificates, and
  [a tenant's people](TENANT-ADMIN.md#a-tenants-people): its first
  administrator and its accounts added, and moved, from the panel (0.71), whose
  each group is, and the [email domains it
  accepts](TENANT-ADMIN.md#allowed-email-domains) (0.73)

## Deployment

- [Deployment](DEPLOYMENT.md) - reverse proxy, HTTPS, serving under a sub-path (`/filex/`),
  [keeping links open behind an authenticating proxy](DEPLOYMENT.md#keeping-links-open-behind-an-authenticating-proxy)
  (Cloudflare Access, Authelia, oauth2-proxy; 0.65.1), scaling, backup
- [Docker](DOCKER.md) - images, compose details, which user the container runs as, and
  [stopping](DOCKER.md#stopping): how long filex takes, and what becomes of a running
  job (0.74.2)
- [Metrics](METRICS.md) - the Prometheus surface, how to scrape it, and
  the handful of alerts worth having; [the row gate's](METRICS.md#the-row-gate)
  changes, fences and deferred scan judgements (0.55); the rows
  [the file activity log](METRICS.md#file-activity-log) dropped (0.72)
- Packaging in the repo: [`deploy/compose/`](../deploy/compose/) (minimal + full)
  and [`deploy/helm/filex/`](../deploy/helm/filex/) (Kubernetes; published as
  `brf-tech/filex` at `https://helm.brf.sh` -
  [INSTALLATION.md → Kubernetes (Helm)](INSTALLATION.md#kubernetes-helm))

## Develop & integrate

- [Architecture](ARCHITECTURE.md) - how the pieces fit, and
  [the row gate](ARCHITECTURE.md#the-row-gate): why a rename, move or delete on
  any surface and the storage scan never cross, and how a long one fences only
  its own paths (0.55: every surface)
- [Backend](BACKEND.md) - internals; the routes under `/api/files` and `/api/ai`
  are also an [OpenAPI 3.1 description](../backend/internal/api/openapi.json),
  held to the router by a test; [connecting a phone with a QR
  code](BACKEND.md#connecting-a-phone-with-a-qr-code) and [what becomes of a job when
  the server stops](BACKEND.md#when-the-server-stops) (0.74.2)
- [HTTP / component API](API.md)
- [API errors](API-ERRORS.md) - the one shape of a refusal (`error` code,
  `message` written by the server in the reader's language), the codes, a
  failed queue operation's `error_text`, app locks and sign-in refusals;
  `storage_too_large`, and a server fault's `request_id` in place of its
  error text (0.66);
  [app store](API-ERRORS.md#app-store-refusals),
  [plugin request](API-ERRORS.md#plugin-request-refusals) and
  [app install](API-ERRORS.md#app-install-refusals) refusals (0.55)
- [Themes & appearance](INTEGRATION.md#themes) - the shipped palettes, an
  operator's own themes and instance default (Admin → **Appearance**), and the
  custom stylesheet that is off until you switch it on; and
  [branding](CONFIGURATION.md#branding-white-label): the instance's name, logo
  and accent, which [the installed app](CONFIGURATION.md#the-installed-app-pwa)
  wears too (0.56)
- [Embedding the explorer](INTEGRATION.md) - Vue / React / Web Component, and the
  two options every wrapper shares: the **navigation panel** (`sideNav`) and how
  much of the explorer to show (`uiProfile`: `standard` · `simple` - two values,
  and the third one, `drive`, was **removed** after v0.40.0; pass `simple`);
  an app that prints from an embed on another site needs that site in
  `FILEX_FRAME_ANCESTORS` (0.55), and
  [connecting an app with Allow](INTEGRATION.md#4h-connecting-an-app-with-allow)
  (0.63: a webmail plugin or a dashboard gets a key of the person's after one
  click, only back to a trusted return address)
- [AI & MCP](MCP.md) - [connecting with OAuth](MCP.md#connecting-with-oauth-browser-sign-in) (a browser sign-in and an approval for a client that takes only a URL, an issuer per address on a multi-tenant install), API tokens (including the `user` / `app` token kinds), the permissions a token names - at least one, and never a blank list meaning all of them, and holding on every surface the token reaches - the ceiling that stops a narrow token issuing a wider credential (`403 token_ceiling`), the MCP endpoint for agents, the [plugin tools](MCP.md#plugin-tools) that read plugins and leave install requests, and credential-free upload tickets for large local files

## Repo only - not published to docs.filex.sh

These live in the repo and are deliberately kept off the published site
(`srcExclude` in `docs-site/.vitepress/config.mts`) - ⚠ a page VitePress builds
is reachable by URL and indexable whether or not anything links to it, so
"leave it out of the sidebar" is not the same as "do not publish it".

⚠ Linked by full URL rather than relatively: a relative link to a page the site
does not build is a **dead link that fails the docs build**, which is how this
list was written the first time.

- [Cloud preparation](https://github.com/BRF-Tech/filex/blob/main/docs/CLOUD.md) -
  scaffolding for a hosted offering that has **not** launched; publishing it
  would announce a service that does not exist
- **This page.** `docs/README.md` is the index GitHub renders when you open
  `docs/`, and it stays in the repository - but the site already has a home
  page and a sidebar, so publishing it put a second, competing table of
  contents at `/README`, one whose last section explains which pages are kept
  off the site. That is a note for contributors, not for readers

⚠ Three more are excluded from the site **and** from this repository, so they
are deliberately listed without links - a deployment runbook carrying one
installation's real host names and paths, and two migration guides written for
downstream applications that were never public (`MIGRATION.md`, off the in-tree
`@brftech/file-explorer`, and `MIGRATION_FISHAPP.md`). They would be dead links
here, which is exactly the failure the note above describes.

> `MIGRATION.md` was the third case and did not look like one: it was stripped
> from the public repository like the other two, but nothing removed the links
> to it, and it was not in `srcExclude` - so the published site carried it
> while the published README pointed at a file that is not there.

Handover notes under `docs/handovers/` are excluded by glob for the same
reason: they are working notes between maintainers, and the next one must be
excluded by default rather than by somebody remembering to add it.

---

Found something wrong or missing? Please open an issue - see
[CONTRIBUTING.md](CONTRIBUTING.md).
