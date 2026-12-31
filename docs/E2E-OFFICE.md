# Editing encrypted office documents

> **Status: filex 0.56 carries filex's half.** An app that asks for encrypted
> folders opens and saves a document of an unlocked encrypted folder or a
> vault, and an app that asks for editing together runs its session through
> filex's relay ([E2E-ENCRYPTION.md → Editing in an app](E2E-ENCRYPTION.md#editing-in-an-app)).
> The editor's half is `filex-office-editor`: 0.2.0 brought encrypted
> folders and 0.3.0 editing together, both released for filex 0.56 (install
> 0.3.1 there), and 0.4.0, for filex 0.57, keeps both
> ([OFFICE-EDITOR.md](OFFICE-EDITOR.md)). filex's own viewer still opens such a document
> read-only, and ONLYOFFICE is never offered for it
> ([E2E-ENCRYPTION.md, feature trade-offs](E2E-ENCRYPTION.md#feature-trade-offs)).
> This page is the design of editing it - alone or with other people, in the
> browser, without any server ever reading it - and what of it exists.

The editor's side is **an app**, `filex-office-editor`, in a repository of its
own ([BRF-Tech/filex-office-editor](https://github.com/BRF-Tech/filex-office-editor),
AGPL-3.0-or-later, see [licensing](#licensing)): an administrator
installs it like any other [app](APP-PLUGINS.md), it has its own version and
releases, and it is never built into filex. It needs no Document Server, so
an instance without one can install it to edit office documents in the
browser - in encrypted folders and, if wanted, in ordinary ones. filex keeps
its half of the protocol (the relay, the keys, who saves) and the platform
features the app runs on ([What filex gives the app](#what-filex-gives-the-app)),
all MIT.

| Piece | Where | Status |
|---|---|---|
| The relay: one order for the editors' sealed entries, the changes lease, who is in a session and who only watches, which part of the log a save holds | `backend/internal/coedit` | **filex 0.56**: its routes and socket, its tables (migrations 00107 and 00109: cursors reach every filex process through the database) and blob store, the `files:co-edit` permission ([APP-PLUGINS-API.md → Editing together](APP-PLUGINS-API.md#editing-together-coedit-056)) |
| Session keys, sealed entries, the reader that refuses a log the editors did not write | `packages/core/src/lib/e2eoffice.ts`, `lib/coeditSession.ts`, `lib/coeditOutbox.ts` | **filex 0.56**: the frame an app's interface runs in seals, orders and checks a session's log for it - in an ordinary folder with the server's session key, in an encrypted folder with a key the members' browsers seal with the folder key - and keeps the changes not yet placed in the browser (sealed there in an encrypted folder) until they are |
| Who saves, and when | `packages/core/src/lib/e2eofficeSave.ts` | Prototype: no screen uses it |
| The bridge (a Document Server for one editor, in the browser), the socket.io stand-in, the x2t driver | the `filex-office-editor` app (AGPL-3.0-or-later) | One person: released (0.1.0, 0.1.1). Several people through filex's relay: released in 0.3.0 and 0.3.1 for filex 0.56 and measured there in Chromium, Firefox and WebKit; 0.4.0 for filex 0.57 ([OFFICE-EDITOR.md](OFFICE-EDITOR.md)) |
| The app's page and editor frame, ONLYOFFICE's editor files in its package, the x2t WebAssembly build | the `filex-office-editor` app | Built and measured in Chromium, Firefox and WebKit, one person editing an ordinary (not encrypted) document, with Download as and Print through x2t and a phone layout ([On a phone](#on-a-phone)), and in filex 0.55 itself; released as 0.1.0 and 0.1.1, which carries the app's own x2t, built from ONLYOFFICE core at the editor's tag. A document in an encrypted folder: released in 0.2.0 for filex 0.56 and measured there (two people in one encrypted folder: 0.3.1, in Chromium) |
| The platform features the app needs | filex | 0.55: a frame of its own package, `blob:` reads, printing, the `encrypted` field; 0.56: the plaintext of a document in an unlocked encrypted folder, handed over and taken back by the browser ([What filex gives the app](#what-filex-gives-the-app)) |
| An encrypted folder's editing session - its key sealed with the folder key - and editing together there | filex | **filex 0.56** ([E2E-ENCRYPTION.md → Editing in an app](E2E-ENCRYPTION.md#editing-in-an-app)); not in a vault, not a `.fxe` |

## The idea

ONLYOFFICE's editor is a browser program. A Document Server gives it two
things: its files, and a socket.io connection over which the editor sends
its changes, asks for locks and is told about the other people. The
document itself is converted by the Document Server (x2t) into the editor's
own format before the editor opens it, and back when it is saved.

In an encrypted folder none of that may happen on a server. So the editor
runs in a frame of its own, from ONLYOFFICE's own files, unchanged except one:
the socket.io client is replaced by a stand-in (the app's
`shim.ts`) whose "server" is a **bridge** in the same frame
(`bridge.ts`). The bridge answers every message the way a Document Server
does (Docs 9.4, `DocsCoServer.js`), but whatever has to reach the other
people - a batch of changes, a lock request, a released lock - it hands to
the filex page, which seals it and sends it to filex's **relay**. The relay
puts the sealed entries in one order without reading them, and every
editor's bridge applies the same entries in the same order. The conversion
runs in the browser too: x2t compiled to WebAssembly (`x2t.ts` drives it).

This is the model CryptPad uses for its office documents, measured on a
Document Server 9.4 before it was designed: the editor's unchanged files,
with only the socket.io file replaced, opened a document converted in the
browser, two tabs edited it together and ended with byte-identical
documents, and the result went back to docx with its formatting and its
Turkish characters - while the Document Server served the editor's files and
received no document, no change, no image and no connection.
Two things are deliberately different from CryptPad:

- **Lock and save rules are the Document Server's, not a stand-in's.**
  CryptPad's bridge always answers "nobody is saving" and lets two people
  believe they hold the same paragraph. Here the relay grants a **lease**
  for writing changes only to an editor that has received every change
  already in the log, and lock requests go through the log, so every bridge
  runs the server's lock rules on the same sequence: the first request for a
  block wins everywhere.
- **The file stays a docx, xlsx or pptx.** The session's log is temporary;
  saving writes a normal encrypted file version.

```
filex page (keys, network)            the app's frame (filex-office-editor)
+---------------------------+  Port   +-------------------------------+
| seals and opens entries   |<------->| bridge (the "Document Server")|
| relay connection          |         |   ^ socket.io stand-in        |
| saves the file            |         | ONLYOFFICE editor, unchanged  |
+-------------+-------------+         | x2t (WebAssembly)             |
              | sealed only           +-------------------------------+
              v
+---------------------------+
| filex relay               |   the Document Server sees nothing:
| order, lease, members,    |   no document, no change, no image,
| sealed log, sealed blobs  |   no conversion
+---------------------------+
```

The frame never holds a key and never touches the network; the filex page
never runs the editor's code. They meet over the message channel filex sets
up with every app's interface
([APP-PLUGINS.md → An app's own interface](APP-PLUGINS.md#an-apps-own-interface)),
in the sandboxed frame filex serves the app's package in.

## Keys

A session has its own random 32-byte key. The folder key seals it for the
server to keep, the way a file's own key is sealed in its header: the
folder's key file does not change, and when a session ends its key goes with
it. From the session key, HKDF-SHA-256 (salted with the session id) derives
three keys, one per use: one for the log's entries, one for cursor frames,
one for the base document and its images. None of them can be read back out
of the browser.

Every sealed thing names what it is in its authenticated data (AES-256-GCM),
so nothing sealed for one purpose opens for another:

| Sealed | Authenticated with it |
|---|---|
| The session key | the session and the file |
| A log entry | the session, its place in the log, its writer, the writer's counter, its kind |
| A cursor frame | the session, its writer, its counter |
| The base document, an image | the session and the blob's name |

## One order

A member writes an entry against the last place it has seen; the relay puts
it right after that place or refuses it, and the writer catches up and seals
it again for the new place. Because the place is part of what is sealed, the
order the relay hands out is the order the writers sealed. Each entry also
carries the digest of the sealed entry before it. A reader
(`OfficeLogReader`) takes entries one by one and refuses the first one that
is missing, moved, altered, replayed or of an unknown kind - and everything
after it: editors that read different logs would build different documents,
so the editor stops instead.

The relay writes three kinds of entries itself, in plain: a member joined
(with the editor's per-session user index, which is never given twice), a
member left, a save happened.

## The lease

A Document Server lets one editor save changes at a time, and only one that
has received every change before (its `isSaveLock`). The relay keeps that
promise with a lease: changes are accepted only from the member holding it,
and it is given only to a member whose bridge has applied every change in
the log. Each accepted batch renews it; it ends when the editor's last batch
is in, when its holder leaves, or after 60 seconds without a batch.

## Locks

A lock request is an entry like any other. Every bridge applies the Document
Server's rules (text, spreadsheet, presentation, and the spreadsheet's lock
recalculation after rows or columns are inserted or deleted) to the same
requests in the same order, so all of them reach the same table without a
server that can read which paragraph or cell is locked. The rules are kept as
Docs 9.4 has them, quirks included, because the editor was written against
them.

## Saving

The server has no key, so a browser saves: the bridge's editor gives its
document, x2t turns it back into a docx, xlsx or pptx, the filex page
encrypts it as a new version and writes it only if the file is still the one
the session started from (the same rule as
[a document that changed while it was open](ONLYOFFICE.md#when-the-document-changes-while-it-is-open)),
then records the save in the log. Every browser derives the same answer to
"who saves now" from the same log:

- while there are unsaved changes, **a version every 10 minutes**, counted
  from the first change after the last save, by the person online who may
  write and joined first;
- **Save** (the editor's button, Ctrl+S) saves at once, by whoever pressed it;
- **the last person who may write saves when leaving**;
- unsaved changes nobody saved **stay in the session for 30 days**: whoever
  opens the document next joins the same session, sees them and can save
  them.

## In a vault

In a level 3 vault the editor runs **alone**: no relay, no session on the
server, nothing leaves the browser until the save. A vault promises not to
tell the server which document changes when; a co-editing session would tell
it that somebody is editing one, and how much.

## What the server sees

The relay cannot read an entry, a cursor, the base document or an image -
in an encrypted folder at all (the key is sealed with the folder key); in an
ordinary folder the server keeps the session's key sealed with its own
secret key, and could open them as it can read the file itself. It does see:

- which file has a session, who joined and left it and when, and whether each
  may write;
- how many entries of each kind (changes, lock requests, releases) were
  written, how big they are and when - not which paragraph, cell or slide
  they concern;
- how often cursors move;
- the size of the base document and of each image;
- when a save happened and which part of the log it holds.

A member without the right to write (filex's own rules: an editor role and
`files.modify` on the file) reads along and writes nothing: the relay refuses
its entries, its lease and its saves. That is a server rule, not a
cryptographic one: everyone in a session holds the same key. Who a member is
and whether it may write are the server's answer - the account signed in on
the request and the file's rules, asked by the relay itself when somebody
joins - never something the joining connection says about itself.

## What filex gives the app

An app's interface runs in a sandbox that is closed on purpose
([APP-PLUGINS.md → An app's own interface](APP-PLUGINS.md#an-apps-own-interface)).
The editor needs a few doors in it. Each is a general platform feature -
any app may ask for it, and the administrator sees it in the install review
like every other permission - and each is MIT, in filex:

| The editor needs | Without it | What filex gives |
|---|---|---|
| A frame of its own: ONLYOFFICE's `DocsAPI.DocEditor` opens the editor page in a frame | `frame-src 'none'` | **filex 0.55:** `ui:frame-package` (`ui.frame_package`) - frames from the app's own package only, each page in a sandbox of its own under the same policy ([APP-PLUGINS-API.md → An app's own interface](APP-PLUGINS-API.md#an-apps-own-interface-v4)) |
| To load the document from a `blob:` address | `connect-src 'none'`, or the package | **filex 0.55:** `ui:connect-blob` (`ui.connect_blob`) - `blob:` in `connect-src`; a `blob:` address never leaves the page, and the frame that reads it makes it |
| To print: a sandboxed frame may not open the print dialog | `window.print()` is ignored in the frame | **filex 0.55:** `ui:print` (`ui.print`) - the app hands filex the PDF and filex prints it from its own print page ([APP-PLUGINS-API.md → Printing a PDF](APP-PLUGINS-API.md#printing-a-pdf-uiprint-055)) |
| To know a file is encrypted (one person at a time in a vault) | - | **filex 0.55:** `encrypted: "folder" \| "vault" \| "file"` on the file's `FileInfo`, as the server stamps the file's row; absent for a plain file. On its own, information only: filex refuses an app the bytes of such a file (the plaintext is the next row) |
| The plaintext of a document in an unlocked encrypted folder | an app is never given a file there | **filex 0.56:** `encrypted_folders: {"open": true}` (grant `files:e2e-plaintext`, with a stern sentence in the review: the app sees every document opened with it there) - the explorer offers the app on a file of an unlocked folder, decrypts it in the browser and hands the bytes over (`FileInfo.plaintext`), and encrypts the save, written as a new version only if the file is still the one the editor opened. The server carries only ciphertext; in a folder whose names are encrypted too (the browser picks the app by the decrypted name, which never reaches the server), in a vault too (the browser reads it from the vault and writes the save as the vault's next generation, under its write lock - [In a vault](E2E-ENCRYPTION.md#in-a-vault)); not a `.fxe` ([E2E-ENCRYPTION.md → Editing in an app](E2E-ENCRYPTION.md#editing-in-an-app)) |
| Editing together | - | **filex 0.56:** `files:co-edit` - the bridge's `coedit.*` methods (defined in 0.55) through the relay's routes and socket, its tables and blob store ([APP-PLUGINS-API.md → Editing together](APP-PLUGINS-API.md#editing-together-coedit-056)). In an ordinary folder the session's key is the server's, kept sealed with `FILEX_SECRET_KEY`; in an encrypted folder (through the plaintext door above) the members' browsers make it and give the server only that key sealed with the folder key. A person who may only read the file watches; a change made while the connection is gone is kept in the browser and sent when it is back or the file is opened again |
| A package of about 80-95 MB zipped (1,400 files, the largest 38.8 MB) | within the limits (128 MiB zipped, 20 000 files, 64 MiB a file); its scripts, styles and WebAssembly up to 8 MiB a file are gzipped anew for each request | planned: the package's files compressed ahead and kept by version, so a first opening downloads about 15-20 MB, not 80-90 MB |

Two more things the editor expects - `localStorage`, which an opaque frame
does not have, and inline scripts, which the package's policy refuses - the
app handles itself (an in-memory stand-in, and a build that moves the
scripts into files).

### Printing

The app's manifest asks for `"ui": {"print": true}` (the review lists it as
printing documents it hands to filex, with the app's reason). The editor's
**Print** - and the phone app's - makes the PDF in the browser with x2t,
from the pages as the editor laid them out and with the fonts it drew them
with, and hands it to filex with `ui.print`; filex prints it from its own
print page ([APP-PLUGINS-API.md → Printing a PDF](APP-PLUGINS-API.md#printing-a-pdf-uiprint-055)).
filex asks every time, above the editor, and the print dialog opens on the
person's click on its *Allow*. Without the grant, on a filex without
`ui.print` (0.54 and older answer `unknown_method`), or where filex's print
page may not be shown (`unavailable`: the web component in a site the server
does not list in `FILEX_FRAME_ANCESTORS`), the app hands the PDF over as a
download instead (`ui.download`) and tells the person so. No Document Server is asked for
either.

### On a phone

ONLYOFFICE's editors each have a **phone app** (`web-apps/apps/<editor>/mobile/`),
and the app carries them. But the phone apps in ONLYOFFICE's Document
Server image are the **open-source build, which only reads**: its editing
controller is a stub (`isSupportEditFeature()` returns false in all three
of 9.4.0.129), and in edit mode it says that editing on a phone needs a
commercial licence and stays read-only. Editing in ONLYOFFICE's phone apps
is a commercial ONLYOFFICE feature, not in the open-source code. So on a
phone - a frame narrower than 600 px on a touch screen - the app:

- opens the document in the phone app, **to read**: touch-sized, with its
  own search, navigation, Download and Print (through x2t and filex, like
  the editor's);
- puts an **Edit** button under it (the app's own), which replaces it with
  the desktop editor **folded** - the ribbon's tabs only, no rulers, the
  side panel closed - with the document as it is;
- and a **Reading view** button to go back: the changes are saved first (a
  new version), then the document goes back to the phone app;
- **follows in the reading view** while somebody else edits, on a computer or
  another phone (0.76): what they write shows as it lands, in an encrypted
  folder too. **Edit** joins them.

What it opens with is decided at the opening (a phone turned sideways keeps
it), and the phone app's own "switch to desktop" is off. The details, and
what was measured in the three browsers, are in the app's README
([On a phone](https://github.com/BRF-Tech/filex-office-editor#on-a-phone)).

## Licensing

filex is MIT. The bridge carries the Document Server's lock rules over from
its source and the stand-in runs inside the ONLYOFFICE editor, both AGPL-3.0,
so they live in the `filex-office-editor` app, a repository of its own under
**AGPL-3.0-or-later** (its lock rules, a modified version of ONLYOFFICE
Docs, under AGPL-3.0-only, as ONLYOFFICE licenses them). The filex core, the
server and the filex page talk to it only through messages, and it is
installed as an app, never built into the filex binary or image. The app
carries ONLYOFFICE's editor files as ONLYOFFICE ships them in its official
Document Server image (one release, pinned by the image's digest), with
their source named, the editor's "About" left as it is, and the legal
notice ONLYOFFICE's terms ask for. The app's name says what it is and
ONLYOFFICE only what it is based on: "ONLYOFFICE" is Ascensio System SIA's
trademark. The platform features above are filex's and stay MIT.

## Texts

A text (a note, Markdown, code) is edited together through the same relay,
with the same keys, seals and reader, under `/api/files/coedit`
([BACKEND.md](BACKEND.md)). What is its own is what an entry says. Its kind is
`text`, it needs no lease, and its body is one change, which goes through the
whole text from the start:

```json
[12, "new", -3, 40]
```

keep 12 characters, put in "new", take out 3, keep 40. A character is a Unicode
code point, neither a byte nor a UTF-16 unit, and a line end written as CR LF is
two. A change covers its text exactly; one that does not is refused, and with it
the rest of the log.

The base document is the file's bytes, read as UTF-8 with nothing done to them:
a byte order mark and the line ends are part of the text. A file that is not
UTF-8 is not edited together.

A member whose change was refused its place reads what came in between, moves
its own past it and seals it again. When both put something in at the same
place, the one that is first in the log stands first. That rule is written
twice, for the browser (`packages/core/src/lib/textOt.ts`) and for the command
line (`backend/internal/textot`), and both are held to one file of cases and
ten thousand random changes (`backend/internal/textot/testdata`). The command
line's member ([`filex coedit edit`](CLI.md#filex-coedit---editing-a-file-together))
is `backend/internal/coeditclient`: it opens what a browser
sealed and a browser opens what it sealed. Given a folder key it refuses a
server that answers with a key of its own. So does the browser's member.

On the screen it is filex's own text editor, for one person as for several, in
an ordinary folder and in an unlocked encrypted one (not in a vault):

- The people in the file are in the bar, each with a colour, and their cursors
  and selections are in the text. Who may only read the file watches while
  somebody edits it. Undo takes back your own changes, not another person's.
- The text is saved with **Save** or Ctrl+S, by the session every ten minutes
  while there is something to save, and when the last person who writes leaves.
  In an encrypted folder the page seals the file and the server stores what it
  is given. Until then the editor says so: *Not saved yet* stands out in its
  bar, and a dot stands before the file's name and in the title of a tab of
  its own (`/files/edit`).
- A browser tab with something unsaved asks before it closes. Closed all the
  same, it loses nothing: what had reached the server is in the text for the
  next person who opens it, for 30 days, and what had not is put back when the
  file is opened again in that browser. The file itself has it once somebody
  saves.
- Without a connection the editor stays open: what is typed is kept in the
  browser and put into the text once the connection is back, however long that
  took.
- When the folder gets a new key while the file is open, the text is saved and
  the editor asks for the new password in place, keeping what is being typed
  ([re-keying](E2E-ENCRYPTION.md#re-keying-a-folder-from-before-v031-or-on-purpose)).
- Closing the viewer saves; it asks first when that did not work.
- A byte order mark and the line ends stay as the file has them. A file above
  5 MB, one that is not UTF-8 and a draft open in the editor for one person; in
  an encrypted folder the first two are only shown.

## What is not built yet

In the app (`filex-office-editor`; released: 0.1.0 and 0.1.1 for filex
0.55, one person editing a document that is not encrypted, with ONLYOFFICE's
editor files from the official Document Server image at a pinned release,
checked every week for a newer one, the stand-in in place of socket.io, the
app's page, saving, pictures added while editing, Download as, PDF and Print
through the app's own x2t, and the phone layout; 0.2.0, a document in an
encrypted folder, and 0.3.0 and 0.3.1, editing together, for filex 0.56;
0.4.0 for filex 0.57, with every kind a Document Server opens and the office
engine filex runs on the server - [OFFICE-EDITOR.md](OFFICE-EDITOR.md)):

- Comparing the editor with a Document Server on a larger body of real
  documents than the ones 0.4.0 was measured with (the app's
  `docs/PARITY.md` names the kinds that still need a sample).
- A lighter first download, once filex keeps an app's package compressed
  (the planned row in [What filex gives the app](#what-filex-gives-the-app)).

In filex:

- The platform features still marked planned in
  [What filex gives the app](#what-filex-gives-the-app).
- Editing a text in a vault: it is only shown there.
- The unsaved-session sign on a file, and the measurements of encrypted
  editing (a folder whose names are encrypted and a vault included):
  spreadsheets and presentations, large documents, Firefox and Safari,
  phones (which read there as everywhere: [On a phone](#on-a-phone)).

## See also

- [E2E-ENCRYPTION.md](E2E-ENCRYPTION.md) - encrypted folders, their keys and
  what the server knows about them
- [E2E-ROADMAP.md](E2E-ROADMAP.md) - the vault level
- [ONLYOFFICE.md](ONLYOFFICE.md) - ONLYOFFICE for files that are not encrypted
- [APP-PLUGINS.md](APP-PLUGINS.md) - apps, their interfaces and the sandbox
  they run in
