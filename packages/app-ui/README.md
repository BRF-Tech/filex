# @brftech/filex-app-ui

The SDK an app's own interface bundles to talk to [filex](https://github.com/BRF-Tech/filex).

An app may bring its own HTML/JS/CSS interface. filex serves it from the app's
approved package and runs it in a sandboxed frame whose policy allows no
connection, no storage and no cookie - save the narrow exceptions a manifest
asks for and the install review shows: its own package's files
(`package_fetch`), and from filex 0.55 frames of its own package's pages
(`frame_package`) and `blob:` reads (`connect_blob`). A browser cannot fully
stop a page sending data out - see filex's APP-PLUGINS.md. Everything the interface does
goes through filex over one checked channel, and this package is that channel: a few KB, no dependency.

```bash
npm install @brftech/filex-app-ui
```

```js
import { connect } from '@brftech/filex-app-ui';

const fx = await connect();              // the handshake; rejects outside filex
const file = await fx.open();            // { name, ext, size, mime, readOnly, text(), bytes(), stream(), read(), save() }
editor.value = await file.text();
editor.addEventListener('input', () => fx.dirty(true));
fx.onSave(() => editor.value);           // filex's Save, a draft's "Save to disk", Ctrl+S
```

Without a bundler, ship `dist/filex-app-ui.iife.js` in your bundle and load it
with a `<script src>`: it defines `window.FilexAppUI.connect`.

| Call | What it does |
|---|---|
| `fx.session` | the app and view, the reader's language and direction, filex's colours, the person's display name, the files (each with `encrypted: 'folder' \| 'vault' \| 'file'` when it is end-to-end encrypted, filex 0.55 - on its own information only: the file is `readOnly` and its read is refused; `plaintext: true` beside `encrypted: 'folder'` or `'vault'`, filex 0.56: the app asked for `encrypted_folders` and filex hands the file over in the clear - decrypted in the person's browser for `open()`, encrypted again on `save()`, at most `LIMITS.maxEncryptedBytes`; `saveAs` and the module are not offered while such a file is open), the grants; `link: true` (filex 0.63) when the view runs on a share link for a visitor nobody signed in - there `fx.open`, `fx.call` and `fx.title` answer, the files are `readOnly`, and every other call is `unavailable` ([APP-PLUGINS.md → A viewer on share links](https://github.com/BRF-Tech/filex/blob/main/docs/APP-PLUGINS.md#a-viewer-on-share-links-063)) |
| `fx.open(i)` / `fx.save(data)` / `fx.saveAs(name, data)` | read an opened file; save over it (a new version, or the draft it is); save a new file where the person picks. A `.csv` (filex 0.57): `file.read(as)` answers `text_dialect` - its delimiter, byte order mark, line ends and encoding - and `text()` is decoded in that encoding; `fx.save(data, {csv: {delimiter, encoding, bom, eol}})` says how the saved CSV is written, which filex checks against the bytes before it writes the file in its own way ([APP-PLUGINS-API.md → CSV files](https://github.com/BRF-Tech/filex/blob/main/docs/APP-PLUGINS-API.md#csv-files-how-they-are-written)) |
| `fx.dirty(on)`, `fx.title(t)`, `fx.toast(t, tone)`, `fx.confirm(opts)`, `fx.close()` | tell filex about unsaved changes; ask filex to draw a line, a question, to close (a toast and a question carry your app's name) |
| `fx.copy(text)` | put text on the clipboard - call it from a click or a key press: without one, filex asks the person first |
| `fx.download(name, data, mime?)` | hand the person a file for their own disk (`"ui": { "download": true }` in the manifest) - from a click, or filex asks; 256 MiB at most; Chromium streams it into the file they pick |
| `fx.print(name, pdf)` | print a PDF (filex 0.55; `"ui": { "print": true }` in the manifest): a sandboxed frame may not open the print dialog, so filex prints it from its own page - filex asks every time and prints on the person's Allow, 64 MiB at most (`LIMITS.maxPrintBytes`); filex 0.54 and older answer `unknown_method`, a host whose print page may not be shown `unavailable` |
| `fx.camera({max})` | pictures from the person's camera (filex 0.75; `"ui": { "camera": true }` in the manifest): the frame may not open a camera, so filex opens it in a dialog of its own - from a click, or filex asks first - and hands over the pictures the person took and kept, as `{data, mime, width, height}` JPEGs, 30 at most (`LIMITS.maxPhotos`). `cancelled` when they close it, `unavailable` without a camera; an older filex answers `unknown_method` - offer a file input then |
| `fx.coedit.join()` / `.subscribe(from)` / `.append(kind, body)` / `.lease(op, seen)` / `.cursor(c)` / `.putBlob` / `.getBlob` / `.leave()` | editing together (filex 0.56, the manifest's `"co_edit": {"open": true}`, granted as `files:co-edit`): filex seals the session's log and orders it through its relay, the app never holds a key. `join` answers `created` when this member started the session - it puts the base document (`putBlob('base', …)`) before anybody else may join; `fx.save(data, {through})` tells the session what a save holds. filex 0.55 answers each `unavailable` - edit alone then |
| `fx.call(method, params)` | ask the app's own module (`ui_call`). A player (filex 0.63; `"ui": {"media_stream": true}` in the manifest, `media:stream` granted to the module) asks its module to open a stream with `media_stream_open` and plays the address it answers in a `<video>`: the frame's `media-src` allows that one path, and the frame may go full screen ([APP-PLUGINS-API.md → Streaming media](https://github.com/BRF-Tech/filex/blob/main/docs/APP-PLUGINS-API.md#streaming-media-mediastream-063)) |
| `fx.submit(action, params)` | queue one of the app's actions on the opened files - like `copy`, from a click, or filex asks |
| `fx.state.get(key)` / `fx.state.set(key, value)` | a small store for this app and this person (with a file of an encrypted folder open in the clear: a separate store, sealed in the browser) |
| `fx.license.get()` | the app's license, for a paid app installed from a store (filex 0.52.0): `{status: 'free'}`, or `{status: 'valid', valid_until, updates_until}` - never the key, never the licensee |
| `fx.on('theme' \| 'locale' \| 'file.changed' \| 'close.request' \| 'app.updated', fn)` | listen to filex (editing together adds `coedit.entry`, `coedit.cursor`, `coedit.dropped`) |

`connect()` paints filex's colours (`--fe-*` custom properties), `lang`, `dir`
and `data-theme` onto `<html>` and keeps them current; pass
`{ applyTheme: false }` to do it yourself.

The whole contract - manifest, serving policy, every message - is
`docs/APP-PLUGINS-API.md` → "An app's own interface"; how to build and package
an interface is `docs/PLUGIN-KIT.md` → "Writing an interface". The protocol
itself is `src/protocol.ts` (also exported as `@brftech/filex-app-ui/protocol`),
which filex's own frame imports, so the two sides cannot drift.

MIT © BRF Tech
