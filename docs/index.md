---
layout: home
title: filex - self-hosted file manager
titleTemplate: false

hero:
  name: filex
  text: Self-hosted file manager
  tagline: One Go binary. Connect it to local disks, S3, SFTP, WebDAV, FTP or SMB - and reach it back as S3, SFTP, FTPS, NFS, WebDAV or a mounted drive.
  image:
    src: /logo.png
    alt: filex
  actions:
    - theme: brand
      text: Get Started
      link: /INSTALLATION
    - theme: alt
      text: Live Demo
      link: https://demo.filex.sh
    - theme: alt
      text: What's new
      link: /RELEASES
    - theme: alt
      text: GitHub
      link: https://github.com/BRF-Tech/filex

features:
  - icon: ✍️
    title: Apps - things to do with a file
    details: A second kind of plugin - a sandboxed WebAssembly module, an interface of its own that filex runs in a sandboxed frame, or both - adding actions to the file menu, screens and public pages for people with no account. Installed from a GitHub address or a trusted store's link through a review of every permission it asks for, with exactly that grant, and the people of your filex can browse a store's catalog on filex's own App store screen and ask for an app; the review also says plainly what a browser cannot promise about an interface. An interface prints through filex, on the person's Allow; one you allow edits a file of an end-to-end encrypted folder, which your browser decrypts for it and encrypts again, and one can let several people edit a file together through filex's relay, which never reads their changes. Apps say when their source has a newer version, nothing is installed until an administrator has reviewed what it changes, and the previous version is one click away. An app can ask to be set up once in a wizard, keep data of its own beside filex's database, answer public addresses of its own and hold the link-shortener role, which puts Get short link beside filex's links. Seven ship alongside filex as public repositories - e-Signature, which sends a document round for signature and seals the finished file with the installation's own seal, Convert, the Office editor (Word, Excel and PowerPoint in ONLYOFFICE's editor, in the browser, with no Document Server - and on the server the office thumbnails and conversions a Document Server used to make), filextext (an end-to-end encrypted text workspace), draw.io, the Video player (videos the browser cannot play, converted on the server while you watch, on a graphics card when there is one) and Folder colors (a folder's color and icon, yours or the team's). An app can stream a video, and where an administrator allows it, its viewer opens a shared file right on the share link's page. Write your own in stock Go, against a test kit.
    link: /APP-PLUGINS
    linkText: Apps docs
  - icon: 🌍
    title: Your language, right to left included
    details: English and Turkish are built in; any other language is a language pack - a manifest of strings, no code and no release - which joins every picker and translates the explorer, the admin panel, the public pages, the text the server writes, and the desktop app and the phone app around them, with its coverage of this version shown beside it. Plural forms follow CLDR. Arabic, Hebrew, Persian and Urdu lay the whole interface out right to left, and stop where mirroring would be wrong. A person has one language - the account's - in the web app, the desktop app and every notification, and the ONLYOFFICE editor opens in it too.
    link: /RTL
    linkText: Right-to-left docs
  - icon: 🎨
    title: Wear your own colors
    details: Compose named themes on the admin Appearance screen - twelve colors for light and for dark, a corner radius, a font stack, previewed as you type - and make one the instance default. It reaches the sign-in page and every public link too, because branding that stops at the login is not branding - and the instance's name and logo go onto the web app a phone installs.
    link: /INTEGRATION#themes
    linkText: Themes & appearance
  - icon: ✉️
    title: Your words in every mail and page
    details: Every mail filex sends, every page a link opens and the pages of an app's public address are Liquid templates the administrator rewrites under Settings → Templates, with a live preview in every language and a test mail to yourself; a tenant's administrator rewrites their own tenant's. An edited template runs in a WebAssembly sandbox and is sanitized, so no script reaches a mail or a page, and one that fails gives way to filex's own. Mails go out as HTML with a plain-text part.
    link: /TEMPLATES
    linkText: Mail & page templates
  - icon: 📤
    title: Screenshots straight to a link
    details: An uploader is a key for one program - ShareX, curl, a phone shortcut, a Flameshot hotkey - that drops files into one folder and answers each with a public or a private link and a deletion link. filex makes ShareX's settings file for you, with your address and the key in it - or start from the template for any filex server - and the key opens nothing else.
    link: /UPLOADERS
    linkText: Uploaders
  - icon: 🌐
    title: A browser client for your users
    details: Give someone a user or viewer account and the address …/drive, and they land on their own Home - their storages, what they opened last, what they starred - one click from the file manager itself, with its uploads, sharing, search and editor, and with no admin panel around it and no separate frontend to deploy. …/admin is the operator's door to the same application, and it opens on the same Home. On a phone the same web app installs like an app, under your instance's name and logo, from a band that offers it on the first visit.
    link: /RBAC
    linkText: Roles and access
  - icon: 🖥️
    title: Desktop app
    details: The same explorer in its own window on Windows, Linux and macOS - several accounts at once, right-click a folder or file to keep it on the computer and go on working in it while the server is away (add, rename, move, delete; it is sent when the server is back), the server as a drive that shows what is still being uploaded, Send to filex in your file manager's own menu, sync that keeps running when the window is closed, on Windows a storage in File Explorer with every file listed and downloaded when it is opened, and double-click an Office document on your own disk to edit it without Office installed - or any kind of file an app on one of your servers opens. Not allowed to install software? Every platform also has a copy that runs from wherever you put it, and the Windows portable one keeps all its files in one folder beside the .exe. Get it from the Microsoft Store, the Snap Store or Homebrew.
    link: /DESKTOP
    linkText: Desktop docs
  - icon: 🪄
    title: Drag files out, copy between storages
    details: Drag a selection from the desktop app onto your desktop or into another program - files arrive as files, a folder as one ZIP; a Chromium browser gets a folder or a selection as one ZIP. Copy or cut in one storage and paste in another - filex streams the tree between the two backends, keeps every timestamp, only removes the original once the copy is verified, and lets you pause, resume or retry the transfer.
    link: /DESKTOP#dragging-files-out
    linkText: How dragging out works
  - icon: 🔁
    title: Folder sync
    details: A folder on your PC kept in step with a folder on the server, both ways, live - an edit on either side arrives in about a second instead of on the next 30-second lap - from the desktop menu or the CLI, with a bandwidth limit and a sync window when you want them. A single file, such as a settings file, can be synced where it belongs too. The first sync deletes nothing, holds back a big re-upload and asks first, and a delete never beats an edit.
    link: /SYNC
    linkText: Sync docs
  - icon: 🔍
    title: Search that forgives
    details: Find files by name or by what is inside them, across every mounted storage. "invoice 2026" finds invoice_2026.pdf, "mian.go" finds main.go, and tag:source narrows to what you tagged - with exact matches always ranked first. Save a search and it opens like a folder on every device you sign in to; with OCR turned on, a scanned PDF is found by its words too. Search by meaning and suggested tags, over a model you choose, are off until an administrator turns them on.
    link: /SEARCH
    linkText: Search docs
  - icon: 🔌
    title: Speaks your tools' protocols
    details: Point rclone, restic, aws s3, WinSCP, FileZilla, a scanner that only learned FTP (once you allow plain FTP) or a media player that only learned NFS straight at filex - S3, SFTP, FTPS, NFS and WebDAV, all on the same tree with the same filex permissions and trash as the web UI (the POSIX bits and ACLs on the disk are not mapped to filex users).
    link: /PROTOCOLS
    linkText: Protocol docs
  - icon: 👀
    title: Changes made behind filex's back show up
    details: A new local storage is watched live - a file that a download client, another container or the NAS's own share writes into its folder appears when the folder is opened, not at the next scan, and on a network filesystem every opened folder is read from the disk. When the disk sits on another machine, filex-watch runs there and reports the folders that change, so the change reaches filex in seconds. The storage form says what a scan interval would cost, measured on the last scan.
    link: /FILEX-WATCH
    linkText: filex-watch docs
  - icon: 🧩
    title: Teach it a new storage
    details: A backend filex has never heard of is a separate program you install from the admin panel or from an app store's link - it describes its own config form, and its driver then behaves like any built-in one. Any language; a Go SDK makes it three methods. Every capability it claims is probed before anyone can build a storage on it, and a store lists only a plugin its own validator checked, with every build pinned and signed.
    link: /PLUGINS
    linkText: Plugin docs
  - icon: 📊
    title: What your storage costs
    details: filex does not meter your provider's bill - it reads the report the provider already writes and prices it with a table you can edit. Backblaze B2's daily report is read over the same S3 API filex already speaks, and the free allowances are shown beside the billable lines, because "your downloads were free this month" is usually the thing worth knowing.
    link: /USAGE
    linkText: Usage and cost docs
  - icon: 🖼️
    title: Thumbnails you can read
    details: A PDF shows its first page, top-anchored so the title is in the card; a video its first frame that is not black, because a fade-in used to produce a black square; an Office document its rendered first page; a text file its own first lines and an archive what is in it; an SVG is drawn by a built-in engine on every install, and HEIC and AVIF photos through ImageMagick. A folder shows the three files that came into it last, and can wear a color and an icon - yours alone or the team's - set through an app and drawn the same in every listing. A thumbnail follows its file when it changes, an installed app can draw the kinds filex does not, and a file whose tool is missing is named, not papered over - Admin → Maintenance tools → Thumbnail repair says what to install and redraws a file, a folder or a storage.
    link: /thumbnails
    linkText: Thumbnail docs
  - icon: 💾
    title: Mount it as a drive
    details: filex mount attaches a remote server over ordinary HTTPS - a folder on Linux and macOS, a drive letter on Windows, with nothing to install. Not a sync - it opens one file out of a hundred thousand without downloading the rest. A file opens in the server's current version, a document somebody has open says who is editing it, and a save that meets somebody else's newer one keeps both. End-to-end encrypted folders open on it with their password. It says what has not reached the server yet, and brings back what a crash interrupted.
    link: /PROTOCOLS#filex-mount
    linkText: How to mount
  - icon: 🌐
    title: WebDAV
    details: Mount your drives in Finder, Explorer or davfs2 - every storage served over one WebDAV endpoint.
    link: /WEBDAV
    linkText: WebDAV docs
  - icon: 🚚
    title: Move in from somewhere else
    details: From Nextcloud, everybody brings their own files - sign in at your Nextcloud, choose a folder there and one here, and filex copies in the background. It carries on after a restart, names every file it could not bring, and copies only what is new or changed when you run it again. Nothing is changed or deleted in the Nextcloud. For Google Drive, Dropbox, OneDrive, SharePoint, a NAS or a bucket there are step-by-step guides, with a check at the end that everything arrived.
    link: /MIGRATE
    linkText: How to move
  - icon: ⌨️
    title: CLI
    details: The same binary doubles as a remote client - script uploads, downloads and syncs, copy and move across storages, the trash, versions, tags, archives and an app's actions, each server job followed to its end. filex encrypt turns a folder - one on disk, or one on the server where it is - into an end-to-end encrypted folder, the keys made on your own machine, for folders too large for a browser tab.
    link: /CLI
    linkText: CLI docs
  - icon: 🧭
    title: Navigation people already know
    details: 'A left panel led by one "+ New" menu - upload files, a new folder, a new document, a file request; the destinations Home, My files, Shared with me, Recent, Starred, Drafts (a new document waits there, visible to nobody else, until you save it where it belongs) and Trash; your tags, each one opening the files carrying it; and the storages you can reach - a storage somebody granted you simply appears there, one click, no mount instructions. It is also where "Connections" and your own API keys live, so an embedded copy of the explorer can hand a user the credential WebDAV or FTPS asks for - unless the embed is proxied with one shared app token, in which case the surfaces that belong to a single person are left out. Collapse it to an icon rail from the top bar when you want the width back. Everything around it is one shell, drawn by every embed with no string passed - one search field in the header with its palette shortcut, a Type/Owner/Modified/Size filter row, Folders and Files as sections, and Details/Activity in the info panel - and uiProfile ''simple'' reduces it for people who want a file drive rather than a file manager.'
    link: /INTEGRATION
    linkText: Turning it on
  - icon: 🧩
    title: Embeddable UI
    details: Drop the explorer into any app as a Vue 3 or React component, or a framework-free web component - a panel in your page or the whole page, in your page's light or dark, with every viewer's files in the package and nothing fetched from a CDN.
    link: /INTEGRATION
    linkText: Integration docs
  - icon: 🤖
    title: MCP for AI agents
    details: A token-authenticated automation surface that speaks Model Context Protocol - let agents browse, read, write and copy files, run an app's action such as Convert, work the trash, versions, archives and their own links, and hand them credential-free upload tickets for files too big to pass through a model. Every tool runs the explorer's own handler, so the rules are the explorer's, and an admin key reaches what the panel does. A client that takes only a URL connects with OAuth - a browser sign-in to filex and an approval, every tenant's address an issuer of its own. The REST half is described in an OpenAPI 3.1 file.
    link: /MCP
    linkText: MCP docs
  - icon: ✨
    title: An AI assistant in the explorer
    details: Off until an administrator sets it up - against Anthropic, OpenAI or any OpenAI-compatible server, or a local Ollama that keeps everything on your network. It finds, reads, summarises, tidies up and moves files through filex's own MCP tools, as the person who asks and with their access; a change that can be undone happens with an Undo, one that cannot waits on an approval card, encrypted folders never reach a model, and every file content sent is in the audit log.
    link: /AI-ASSISTANT
    linkText: AI assistant docs
  - icon: 🛡️
    title: Roles and permissions
    details: Everyone has one role - Administrator, User, Viewer or a custom role that is its own list of permissions (30 in all, one of them the Administrator's alone), with limits and folder exceptions - given to the person or through a group they are in, plus per-person exceptions, per-file and per-folder grants with inheritance, and the permissions installed apps declare. Enforced in the backend on every door, from the web app and the agent API to WebDAV, SFTP, FTPS, S3 and NFS; an API key is held to its own verbs on each of them.
    link: /PERMISSIONS
    linkText: Roles & permissions docs
  - icon: 🗂️
    title: An admin panel you can find your way in
    details: Every administrator page sits in one menu of eight groups - Files, Storage, People, Security, Apps and connections, Look and messages, System, Activity and health - two clicks away, and one search at its head (Ctrl+K, a button on a phone) finds a page, a single setting, a person, a group, an API key, an app, a storage or a share by its name in your language or in English, and only what you may open.
    link: /ADMIN-PANEL
    linkText: Admin panel docs
  - icon: 👥
    title: Groups
    details: Named sets of people, per tenant. Share a folder with a group as you would with a person, and give a group a role that everyone in it without a role of their own holds - a role priority decides between groups. People are added by hand, or follow the groups their sign-in carries - an OIDC claim, LDAP memberOf, the operating system's groups or a proxy header - joining and leaving at every sign-in as the identity provider says.
    link: /GROUPS
    linkText: Groups docs
  - icon: 🪪
    title: Sign in with a Windows or Linux account
    details: People sign in with the login they already have on the machine filex runs on - a Windows account, local or of the domain, or a Linux account through PAM. The operating system judges the password and filex never stores it; system and service accounts never get in, and the provider is switched on only after a real account has signed in with it in a test.
    link: /OS-LOGIN
    linkText: Operating-system accounts
  - icon: 🚦
    title: Sign-in attempt limits
    details: Wrong passwords are counted per account and per address, on the web form and on WebDAV, FTPS and SFTP alike. Five for an account or ten from an address within ten minutes shut the door for a minute, doubling up to fifteen; the form says how many tries are left. An IP allow-list is the way back in, the Sign-in limits page lists the locks and the trail, and a forwarded client address is believed only from the proxies you trust.
    link: /CONFIGURATION#sign-in-attempt-limits
    linkText: How the limit works
  - icon: 🔐
    title: End-to-end encrypted folders
    details: "Encrypted and decrypted on your own device - in the browser, in the desktop app, and on a mounted drive on Windows, macOS and Linux: the server stores ciphertext and never receives a key. A folder encrypts its contents, or its contents and its names; a folder you already have, or a single file, is encrypted where it is. Each gets a recovery key, shown once, so a forgotten password is not automatically lost data - and an operator can optionally hold an escrow key, with the limits stated rather than implied. Who may encrypt is the organisation's call: nobody, administrators, everyone whose role allows it, or anyone after an administrator's approval. A third level, the vault, hides the shape of the tree as well - built, and off until the server turns it on. An app you allow edits an encrypted file in your browser, which decrypts it for the app and encrypts what it saves; the server still holds only ciphertext."
    link: /E2E-ENCRYPTION
    linkText: How it works
  - icon: 🏙️
    title: Tenants that run themselves
    details: One instance, many tenants, each isolated, each with its own sign-in name (its realm). A tenant's administrator adds the tenant's own OIDC or LDAP, the operator binds shared sign-in providers to one tenant or several, every tenant gets a platform subdomain, and a tenant's own domain is proven by a CNAME and served with a certificate from your proxy, from filex itself through ACME, or its own. The operator can cap what a tenant's accounts store together, and gives a new tenant its first administrator - and its people - from its page in the panel, where it can also list the email domains the tenant's administrators may add people at. An installed app can have a tenant's own settings, and be switched off for that tenant alone. Multi-tenant mode itself is one switch in the admin panel - off, no screen shows a tenant, and turning it off deletes none.
    link: /TENANT-ADMIN
    linkText: Tenant self-service
  - icon: 🏢
    title: LDAP / Active Directory
    details: Directory accounts sign in on the same password form as local ones - and with the same password on WebDAV, SFTP and FTPS. Directory sync opens accounts for everyone in the directory, keeps groups and memberships in step and disables whoever the directory disables; people are known by their permanent directory id, and a directory group can make its members administrators. Private CA supported; local login stays first, so your break-glass account works while the directory is down. An entry with no e-mail gets an address of the form name@local, and an account an older filex opened under the bare name is adopted, not doubled.
    link: /LDAP
    linkText: LDAP docs
  - icon: ⚡
    title: Live updates and presence
    details: An open explorer is told what changed over a WebSocket instead of polling for it, and shows who else is in the folder and what they are looking at. One write appears the moment it lands; a burst - a zip extraction, a folder upload, an NFS client writing chunk after chunk - is merged into one frame per window, so five thousand files arriving at once cost the page a bounded trickle rather than five thousand redraws. Several people can write one text at once in the built-in editor, in an encrypted folder too, and an app can offer the same for its own files, filex's relay putting their sealed changes in one order.
    link: /REALTIME
    linkText: Realtime docs
  - icon: 🔔
    title: Webhooks
    details: Any number of webhook targets, each with its own signing secret and its own list of events, plus a persistent in-app bell - all filled from the same single call. An optional digest tells a busy folder in one notification - thirty files added is one badge step, not thirty - while every webhook still hears each event at once. A file that arrived and a file somebody replaced are different events, and an infected upload, a failed one or an encrypted folder opened with its recovery key can each be subscribed to on their own. The server says every notification, in each reader's own language, and Web Push brings them to a phone or a browser with filex closed.
    link: /NOTIFICATIONS
    linkText: Notifications docs
  - icon: 🦠
    title: Antivirus
    details: Optional ClamAV scanning on every write, including the built-in editor and files the storage sync discovers - through a local binary or a clamd container over the network - with quarantine, retention windows and infected-file events. An optional background check reads the stored files again and tells administrators about one that is damaged.
    link: /PROTECTION
    linkText: Protection docs
  - icon: ⏪
    title: Back to before it went wrong
    details: For 30 days nothing deleted or overwritten goes for good, whoever empties the trash or saves over the files again. When an account was taken over or a program overwrote a folder, Rewind puts the folder, or the whole storage, back to the moment you choose - the changes of everybody or of chosen accounts, with a preview of every file before anything is touched, and the replaced content kept in the version history.
    link: /ADMIN-PANEL#rewind
    linkText: How Rewind works
  - icon: 📥
    title: Rules that tidy up
    details: When a file arrives in a folder, or every hour, day or week - tag it, copy it, move it, put it in the trash or tell you. Everybody makes their own and sees which files fit before saving. A rule acts with its owner's permission, one that deletes waits for an administrator's approval, and administrators see everybody's.
    link: /RULES
    linkText: Rules docs
  - icon: 🧾
    title: Who did what to which file
    details: The File activity page keeps one row for every file operation - created, changed, renamed, moved, copied, put in the trash, deleted, downloaded, access granted or removed, a version restored - on every door, from the explorer and the API to WebDAV, S3, SFTP, FTPS and NFS, with the account, the API key or link it came through, the address, the storage, the path and the size. Filter it, export it as CSV, or read it through the API and MCP. A tenant's administrator sees their tenant's rows; nobody can change or delete one.
    link: /ADMIN-PANEL#file-activity
    linkText: File activity docs
---

<!-- This file is the docs.filex.sh home page (VitePress `layout: home`).
     The documentation itself lives in the sibling *.md files. -->
