# FAQ

Questions people ask about running filex, each with a short answer and the
guide that has the whole of it.

## Can I put filex behind Cloudflare Access (or another login proxy) and keep share links working?

Yes. Let the links' own addresses through the proxy without its sign-in and
keep everything else behind it:

- **`/s/*` and `/d/*` alone** open every link as the simple page: a file
  downloads, a folder lists its files, a file request shows its upload page.
  Since 0.65.1 the link moves on to that page by itself when the full page
  cannot load its scripts.
- **The full page** (with its gallery, previews and language picker) also
  needs `/api/public/*`, `/admin/assets/*`, `/api/appearance`,
  `/api/branding` and `/api/captcha/*`. `/api/me/custom-css` may stay behind
  the sign-in.
- A link whose PIN or upload is protected by the bot check needs the full page.

The same holds for Authelia, oauth2-proxy and any other proxy that asks for a
sign-in first.

More: [DEPLOYMENT.md → Keeping links open behind an authenticating proxy](DEPLOYMENT.md#keeping-links-open-behind-an-authenticating-proxy)
(what each path is for) · [Sharing](SHARING.md) ·
[Bot protection](BOT-PROTECTION.md) ·
[GitHub discussion #154](https://github.com/BRF-Tech/filex/discussions/154)

## Can File Explorer show my files without downloading them all, like OneDrive?

On Windows, yes, since 0.68. In the desktop app, *App settings → Synced
folders → Files On-Demand in File Explorer → Show in File Explorer…* puts a
storage in your filex folder: every file and folder on the server is listed
with its size and date, and a file downloads when you open it. Explorer's
*Always keep on this device* and *Free up space* work as they do for OneDrive,
and what you change there goes to the server.

- filex has to be running for a file to open (it starts when you sign in by
  default).
- *Pause* stops uploads and server changes; a file you open still downloads.
- Not in the portable copy, and not on macOS or Linux: there the app keeps the
  folders you choose in step as ordinary files
  ([Keep on this computer](DESKTOP.md#keeping-folders-on-this-computer)).

More: [DESKTOP.md → Files On-Demand in File Explorer](DESKTOP.md#files-on-demand-in-file-explorer-windows)
· [SYNC.md → Files On-Demand](SYNC.md#files-on-demand-windows) (the command
line, and what stays when a folder leaves File Explorer) ·
[GitHub discussion #106](https://github.com/BRF-Tech/filex/discussions/106)
