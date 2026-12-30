# filex

Fast, self-hosted file manager - a single Go binary with a modern web UI.

- **Storage backends**: local folders, S3/MinIO, SFTP, WebDAV, FTP and SMB/NAS shares - mix them in one instance, or teach filex a new one with a storage plugin.
- **Reachable without a browser**: the same tree is served AS S3, SFTP, FTPS, NFS and WebDAV, so rclone, restic, WinSCP or a media player can point straight at it; `filex mount` attaches it as a drive on Windows, macOS and Linux, encrypted folders included.
- **Sharing**: public share links with PIN + expiry, "file drop" public upload links, share by email.
- **Files**: full-text search, and optional search by meaning and suggested tags over a model you choose, thumbnails of the file itself (a PDF's first page, a video's first frame that is not black, a text file's first lines, an SVG, what is inside an archive) and folders drawn with the files that came into them last, trash + file versioning, in-browser previews, file ownership with an Owner column and an Owner filter, and live updates in an open folder over a WebSocket.
- **Making things**: **+ New** creates a folder or a document - Markdown, text, CSV or code straight away, and Word, Excel or PowerPoint once you install the office editor app (OpenDocument too; an ONLYOFFICE Document Server stays optional). The templates are real documents compiled into the binary, so no LibreOffice is installed anywhere. A multi-file selection downloads as one streamed ZIP.
- **Moving in**: everybody can bring their own files over from a Nextcloud, from the **+ New** menu; there are guides for Google Drive, Dropbox, OneDrive and other places.
- **Rules**: tag, copy, move or delete files as they arrive in a folder, or on a schedule.
- **Protection**: 30 days in which nothing deleted or overwritten goes for good, a folder or a storage put back to an earlier moment, and optional virus scanning of every file written - point filex at a ClamAV container and infected files are quarantined into the trash.
- **Access**: role-based access control, per-item permissions, groups that hold folder access and a role for everyone in them, end-to-end encrypted folders with a policy for who may create them (an administrator's approval when you want one), TOTP 2FA, a sign-in attempt limit on the web form, WebDAV, FTPS and SFTP (a lock doubles up to 15 minutes; an IP allow-list is the way back in), optional SSO (OIDC / LDAP / proxy header).
- **Apps**: sandboxed add-ons installed through a review of every permission they ask for - e-Signature, Convert, an office editor that edits Word, Excel and PowerPoint in the browser (with no document server), filextext, draw.io, a video player that plays what the browser cannot, converted on the server, and folder colors ship alongside; an app you allow can edit a file of an encrypted folder, decrypted in your browser.
- **Integrations**: draw.io editing, an optional ONLYOFFICE Document Server, embeddable `<filex-explorer>` web component, AI/MCP API for agents, uploaders for ShareX and other screenshot tools, a desktop app with live two-way folder sync (an edit on either side arrives in about a second), and outbound webhooks.

## First login

Runtipi asks for an admin e-mail + password during install (both optional). If
you leave them empty, filex creates `admin@local` with a random password
printed **once** in the app logs and saved to `/data/.first-run.txt` inside the
container. Sign in at `/admin` and change it under your name → **User settings**.
Accounts you create afterwards with the `user` or `viewer` role use `/drive` -
the same file manager without the admin panel.
