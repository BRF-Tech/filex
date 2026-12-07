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
