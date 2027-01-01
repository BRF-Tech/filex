# filex client - command-line access to a remote filex server

The `filex` binary doubles as a remote client: the `filex client` subcommand
family talks to any running filex server over its public REST API. Nothing is
installed server-side - the CLI only uses endpoints the web UI already uses.

```
filex client login | logout | ls | upload | download | mkdir | rm | mv | cp | search | share
filex client trash | versions | tag | actions | run | archive | plugins
```

The same binary also carries commands that are not part of `client`:
[`filex sync`](SYNC.md), which keeps a local folder in step with the server,
[`filex mount`](#filex-mount---the-server-as-a-folder), which attaches the server
as a folder (or a drive letter on Windows) without copying anything,
[`filex coedit`](#filex-coedit---editing-a-file-together), which edits a file
together with the people who have it open in the browser,
[`filex decrypt`](#filex-decrypt---an-encrypted-folder-offline), which turns a
downloaded end-to-end encrypted folder - or a single encrypted `.fxe` file, or
a vault straight from the server - back into plain files,
[`filex encrypt`](#filex-encrypt---make-a-folder-an-encrypted-folder), and
[`filex vault`](#filex-vault---a-vault-on-a-server), which opens a vault (the
third encryption level) as a drive on this machine. One is for an app store,
not for a filex server or its users:
[`filex plugin-validator`](#filex-plugin-validator---an-app-stores-conformance-runner)
(0.55), the conformance run a store puts a storage plugin build through
before it lists it.

The commands that run on the server machine against its own database
(`filex serve`, `filex migrate`, `filex admin`, `filex storage`) are not
remote: `filex storage add` - its driver, config and sync mode, the lazy
catalogue's settings and per-item access control (`--rbac`, on unless
`--rbac=false`) included - is in [STORAGE.md → CLI](STORAGE.md#cli).

## Installation

Grab the release binary for your platform (the same binary that runs the
server) and put it on your `PATH`:

```bash
curl -fL -o filex https://github.com/BRF-Tech/filex/releases/latest/download/filex-linux-amd64
# arm64 (a Raspberry Pi 4/5, an Ampere or Graviton server): filex-linux-arm64
chmod +x filex && sudo mv filex /usr/local/bin/
```

Every platform has an arm64 build beside the x64 one:

| Platform | x64 | arm64 |
|---|---|---|
| Linux | [`filex-linux-amd64`](https://github.com/BRF-Tech/filex/releases/latest/download/filex-linux-amd64) | [`filex-linux-arm64`](https://github.com/BRF-Tech/filex/releases/latest/download/filex-linux-arm64) |
| macOS | [`filex-darwin-amd64`](https://github.com/BRF-Tech/filex/releases/latest/download/filex-darwin-amd64) (Intel) | [`filex-darwin-arm64`](https://github.com/BRF-Tech/filex/releases/latest/download/filex-darwin-arm64) (Apple Silicon) |
| Windows | [`filex-windows-amd64.exe`](https://github.com/BRF-Tech/filex/releases/latest/download/filex-windows-amd64.exe) | [`filex-windows-arm64.exe`](https://github.com/BRF-Tech/filex/releases/latest/download/filex-windows-arm64.exe) |

`uname -m` says which one a Linux or macOS machine is (`x86_64` is x64,
`aarch64` and `arm64` are arm64); on Windows, Settings → System → About →
*System type*. Each release starts the arm64 builds on arm64 machines -
server, login, upload, download - before it publishes them.

Or build from source: `cd backend && go build ./cmd/filex`.

Or with a package manager - the CLI is plain **`filex`** in each (the desktop
app is `filex-app`):

```bash
brew install brf-tech/filex/filex     # macOS and Linux - Homebrew tap BRF-Tech/homebrew-filex
winget install BRFTech.filex          # Windows 10/11 - x64 and arm64
```

On macOS the binary is not signed with an Apple Developer ID, so macOS may
refuse its first run: allow it once in System Settings → Privacy & Security
(*Open Anyway*).

On Windows `winget install BRFTech.filex` installs the release's own binary,
x64 or arm64 as the machine is (winget picks it), and puts `filex` on the PATH -
open a new terminal after it. It has been on winget since 0.53.0. Every release
submits its version to `microsoft/winget-pkgs`, and
`winget upgrade BRFTech.filex` finds it once that pull request is merged, so
winget can trail the GitHub Release for a while; the release binaries above are
there at once.

A binary installed this way upgrades itself with `filex self-update`
([UPDATES.md](./UPDATES.md)). A filex that came from a package manager
(Homebrew, winget, Snap) is upgraded by that package manager instead:
`filex self-update` refuses there and prints the command to run - see
[Package-manager installs](./UPDATES.md#package-manager-installs).

## Connecting

Connection settings resolve in this order (first non-empty wins, per field):

1. `--url` / `--token` flags
2. `FILEX_URL` / `FILEX_TOKEN` environment variables
3. `~/.filex/cli.yaml` (written by `filex client login`)

⚠ **The saved session goes only to the address it was saved with.**
`~/.filex/cli.yaml` holds one server's session: a `--url` or `FILEX_URL` that
names another address gets neither its token nor its realm, and the command
stops before it sends anything, with
`no saved session for https://other.example.com - … run filex client login --url https://other.example.com or set FILEX_TOKEN`.

- *The same address* is the same scheme, host (any case, a final dot aside),
  port (`443` / `80` written or not) and base path, a trailing slash aside -
  `https://fm.example.com/filex/` is `https://FM.example.com:443/filex`.
- Another name for the same machine - its IP, a short name - is another
  address: nothing on this side can prove it is the same server. So is `http`
  against `https` (sign in over `https`), another port and another base path.
- After a [handoff](#multi-tenant-servers-the-realm) the saved address is the
  tenant's own, so the platform's address needs a login of its own.
- A token you give on purpose - `--token` or `FILEX_TOKEN` - goes to whatever
  address you give with it.
- `filex sync` and `filex mount` resolve their connection the same way.

Before 0.50 the saved token went to any `--url` or `FILEX_URL`: a mistyped or
borrowed address received your session.

### A server with a self-signed certificate

The CLI checks the server's certificate, against the system's trusted roots. The
way that keeps the check on is to trust that certificate on this computer. Where
that is not an option, `--insecure-skip-tls-verify` reaches the server anyway:

```bash
filex client login --url https://nas.lan:8443 --insecure-skip-tls-verify
```

Given to `login`, it is saved in `cli.yaml` with the address, like the session,
for `filex client`, `filex sync`, `filex mount` and the vault commands, and it
goes to no other address: a `--url` that names another server checks that
server's certificate. A login with `--insecure-skip-tls-verify=false` checks the
certificate again, and saves the switch off once that passes.
Any other command takes the flag for that run, and
`FILEX_INSECURE_SKIP_TLS_VERIFY` says the same for a process, on or off, without
a file: flag, then variable, then `cli.yaml`.

> ⚠ **Not safe, and not recommended.** Anybody who can get between you and the
> server can pose as it: read and change what crosses, and take your session.
> Apply it only if you know what you are doing.

The token may be a **session token** (minted by `login`) or a durable
**API token** - an API key from the admin panel's API keys and MCP page or the explorer's
**API keys** entry - the
server accepts both as `Authorization: Bearer`.

⚠ An API token does only what its verbs name, on every command: `ls`,
`download` and `search` need `read`; `upload`, `mkdir`, `mv` and `share` need
`write`; `rm` needs `delete`. A command the token cannot run fails with
`HTTP 403: token missing scope: <verb>` - mint a token with the verbs the
script uses ([RBAC.md → API tokens](RBAC.md#api-tokens-verbs-on-every-surface)).
The account behind it is held to its own permissions too
([PERMISSIONS.md](PERMISSIONS.md)): `share` also needs `share.links`.

Two variables move where the CLI keeps its own files, for a checkout or a run
that must not touch your real state - both ignored when empty:

| Variable | Default | What it moves |
|---|---|---|
| `FILEX_CLI_CONFIG` | `~/.filex/cli.yaml` | The saved URL + token (and the [realm](#multi-tenant-servers-the-realm) it was signed in to, and [the certificate switch](#a-server-with-a-self-signed-certificate)) |
| `FILEX_SYNC_DIR` | `~/.filex/sync` | The [sync](SYNC.md) pairs and per-pair baselines |

The [portable desktop app](DESKTOP.md#portable-windows) sets `FILEX_SYNC_DIR`
for exactly this reason: its whole promise is that everything it keeps sits in
one folder beside the `.exe`, and the pairs name another person's folders and
files.

### Interactive login

A filex [served under a sub-path](DEPLOYMENT.md#serving-filex-under-a-sub-path)
is logged in to with its path: `--url https://example.com/filex`.

```bash
filex client login --url https://fm.example.com
Email: you@example.com
Password: ********
Logged in as you@example.com on https://fm.example.com
Token saved to /home/you/.filex/cli.yaml (0600)
```

- The password prompt never echoes. Piped stdin also works
  (`printf 'pass\n' | filex client login --url … --email you@example.com`),
  which is handy for provisioning scripts.
- Accounts with TOTP enabled pass the second factor via `--totp 123456`; a
  recovery code works there too, once.
- The config file is written with owner-only permissions (`0600`) because it
  carries your token. A re-login also tightens a pre-existing looser mode.
- `--email` takes a user name too, as the web sign-in form does.
- Multi-tenant servers: `--realm` names your tenant - see the next section.
- A server whose sign-in is behind a [bot check](BOT-PROTECTION.md#what-a-visitor-sees)
  refuses a password sign-in from the CLI, and the CLI says so: create an API
  key in the browser (**Connections → API keys**) and use it with
  `FILEX_TOKEN` ([CI / scripts](#ci--scripts-no-config-file)).
- ⚠ With `FILEX_TOKEN` set, every command uses that key and not the session the
  login just saved; the login warns about it. Unset it to use the sign-in.

**How long it lasts.** The saved session lasts 12 hours. It ends sooner when
the person's password is changed in another browser, or an administrator resets
their password or two-factor: the next command, and an open `filex mount` that
uses it, get `401`. An API key does not end with a password: it works until its
end date, until it is deleted under **Connections → API keys**, or until somebody
ends all access of the account
([what ends a sign-in](BACKEND.md#what-ends-a-sign-in)). That is why a key suits a
script, and why a computer that is lost needs its key deleted.

### Signing out

```bash
filex client logout
Signed out of https://fm.example.com
The session was ended on the server and removed from /home/you/.filex/cli.yaml
```

`filex client logout` ends the session `login` saved. The server is told first,
and asked afterwards whether it still accepts the token, so a copy of `cli.yaml`
in a backup is worth nothing from then on. Then the token is removed from
`cli.yaml`. The address, the realm and the certificate switch stay for the next
login; sync pairs and the files on this computer are not touched.

- **When the server cannot be reached**, or does not end the session, the token
  is removed from this computer all the same. The command says that the session
  is still open on the server and ends with exit code 1. It runs out there by
  itself, 12 hours after the login; changing your password ends it at once.
- **An API key is not a session.** One given with `--token` or `FILEX_TOKEN` is
  neither used nor ended, and the command says so: with `FILEX_TOKEN` still set,
  the other commands in that shell go on using the key. Unset it there, and
  delete the key in the browser under **Connections → API keys**.
- **While a drive uses the session, nothing is signed out.** When a `filex mount`
  of yours on this computer runs on the session, the command names the drive,
  says how to detach it, and changes nothing: what was written on the drive and
  is still being uploaded would have nowhere to go. Detach it, then sign out.
  `--force` signs out anyway; the drive then answers every program with an error,
  and what it has not uploaded yet stays on this computer: detach the drive, sign
  in again, and [`filex mount recover`](#is-everything-on-the-server) uploads it. A
  drive that runs on an API key,
  and the desktop app's own drive, are not affected. A drive of a `filex` older
  than this command cannot say what it runs on, and counts when it is of the same
  server.
- **A running `filex sync`** that uses the session stops with
  `run filex client login`. The files stay where they are, and the next run after
  a login goes on from there.
- **Another address:** a `--url` or `FILEX_URL` that is not the saved one is
  refused with the address the session is for.
- With no saved session it says so and ends with 0. `--json` prints `ok`,
  `session` (one was saved), `revoked` (the server does not accept it any more),
  `removed` (it is no longer in `cli.yaml`), `api_key` (where a key was given that
  was left alone, never the key) and `error`.

### Multi-tenant servers: the realm

On a [multi-tenant](MULTI-TENANCY.md#realms-which-tenant-a-sign-in-is-for)
filex two tenants may each have an `alex`, so a password sign-in says which
tenant it is for, the way the web sign-in form does:

- **At a tenant's own address** the address says it:
  `filex client login --url https://files.acme.example` needs nothing more.
- **At the platform's address** name the tenant with `--realm` (no `--realm`
  there is the platform's own accounts):

```bash
filex client login --url https://files.example.com --realm acme --email alex
Password: ********
Logged in as alex (realm acme) on https://files.acme.example
Signed in at https://files.example.com and handed over to the tenant's own address; later commands use it.
Token saved to /home/you/.filex/cli.yaml (0600)
```

- **A tenant with an address of its own** does not get its session at the
  platform's address: the server answers with a one-use **handoff** code for
  the tenant's address, and the CLI redeems it there
  (`POST /api/auth/handoff`), as the web page does. It saves *that* address, so
  `ls`, `upload`, `filex sync` and `filex mount` talk to the tenant's own
  address from then on. The code works once, on that address only, for 60
  seconds; when the tenant's address does not accept it (it is not reachable
  from where you are, say) the error names the address to sign in at
  directly. The CLI never sends the code to anything but an `http(s)` address,
  and never from an `https` address to an `http` one.
- A tenant with **no** address of its own is signed in to right at the
  platform's address.
- **The realm is saved** in `cli.yaml` with the address (`realm: acme`) and
  used again by the next `filex client login` at that address: pass `--realm`
  again only to change it, and `--realm ""` for the platform's own accounts
  (which also forgets the saved one). A `--url` or `FILEX_URL` that names
  another server never gets it.
- **A wrong realm is a wrong password.** A realm nobody has, or one that is not
  the address's tenant, is answered - and counted against the
  [sign-in limit](CONFIGURATION.md#sign-in-attempt-limits) - exactly like a
  wrong password, so the error cannot say which of the three was wrong; it
  names the realm among them. Nothing is saved.
- A **single-tenant** filex ignores `--realm`.
- An **API token** needs no realm: it names its account (`FILEX_TOKEN`). That
  is also why there is no `FILEX_REALM`: the realm belongs to a password
  sign-in, like the e-mail and the `--totp` code, and a script uses a token.

### CI / scripts (no config file)

```bash
export FILEX_URL=https://fm.example.com
export FILEX_TOKEN=fxt_…        # durable API token from the panel
filex client upload build/report.pdf docs://ci-artifacts/
```

## Remote paths

Every remote argument uses the `adapter://relative/path` form, where the
adapter is the storage name shown in the panel (e.g. `docs`, `s3-test`).
`filex client ls` with no argument lists the adapters you can access. An
encrypted folder's key file is not in the list; `ls` says so on stderr, with the
command that fetches it
([why a copy needs it](E2E-ENCRYPTION.md#a-copy-that-opens-needs-the-key-file)).
`..` segments are rejected client-side.

## Commands

### ls

```bash
filex client ls                      # storage (adapter) overview
filex client ls docs://              # storage root
filex client ls docs://reports/2026
```

```
TYPE  SIZE      MODIFIED          NAME
dir   -         2026-07-01 10:00  taslaklar
file  120.6 KB  2026-07-12 09:31  rapor.pdf
```

### upload

```bash
filex client upload ./rapor.pdf docs://reports/          # keep the local name
filex client upload ./rapor.pdf docs://reports/final.pdf # rename while uploading
```

An encrypted folder reads as plain text on a filex drive and in an open vault. A file named
from there is uploaded as it reads, unencrypted, and the command says so in one line on
stderr. The exit code stays the same. Into an encrypted folder, or for a file the drive knows
to be an ordinary one, nothing is said.

An existing remote **folder** target keeps the local basename; otherwise the
last path segment becomes the uploaded filename. Nothing is ever buffered in
memory.

**Large files are resumable.** Anything from 8 MiB up goes over the staged
protocol (`docs/UPLOADS.md`): the file is sent in chunks, the server holds them,
and a dropped connection costs the current chunk rather than the file. The
resume point survives the process - a bookmark under `~/.filex/uploads` records
the upload id, and the next run asks the server where to continue:

```bash
filex client upload ./4gb.tar docs://backups/    # link dies at 62%
filex client upload ./4gb.tar docs://backups/    # continues at 62%
```

A `sha256` is declared before the first chunk and verified by the server over
the whole assembled file at commit, so a resume cannot quietly splice two
different files together. If the local file changed in between (different size
or mtime) the bookmark is discarded and the upload starts fresh.

| Variable | Default | Meaning |
|---|---|---|
| `FILEX_UPLOAD_STATE` | `~/.filex/uploads` | where resume bookmarks live |

Servers older than the staged path (or with no staging directory configured)
answer `404`/`501` at `begin`; the client then falls back to the single
multipart POST automatically.

#### Recursive upload (`-r` / `--recursive`)

```bash
filex client upload -r ./proje docs://reports/       # -> docs://reports/proje/…
filex client upload -r ./proje docs://reports/arsiv  # rename form: tree lands AT arsiv/
```

```
Uploaded proje/a.txt -> docs://reports/proje/a.txt
Uploaded proje/sub/b.txt -> docs://reports/proje/sub/b.txt
Done: 2 file(s), 3 folder(s), 0 error(s)
```

- Destination semantics mirror the single-file form: an existing remote
  folder (or trailing `/`) receives the local folder **by name**; a
  non-existing target becomes the new remote folder name.
- Remote folders are created as needed - **empty local folders included**.
  The destination's *parent* must already exist (same as `mkdir`).
- **Symlinks are skipped** with a warning on stderr; they are never
  followed, so link cycles can't loop the walk. **Named pipes, sockets and
  devices** are skipped with a warning too - opening a pipe nobody writes to
  would never return.
- A failed folder creation skips that subtree; a failed file is recorded
  and the walk continues. The summary lists every failure and the command
  exits **non-zero** when anything failed - safe for scripts.
- With `--json` the command prints one summary object instead:
  `{"local":…,"remote":…,"files":2,"dirs":3,"skipped_symlinks":[…],"skipped_special":[…],"errors":[…]}`.

### download

```bash
filex client download docs://reports/rapor.pdf            # ./rapor.pdf
filex client download docs://reports/rapor.pdf /tmp/      # into a directory
filex client download docs://reports/rapor.pdf -          # to stdout (pipe it)
```

An existing local file at the target is overwritten; a failed transfer never
leaves a partial file behind.

### mkdir / rm / mv / cp

```bash
filex client mkdir docs://reports/2027
filex client rm docs://reports/eski.pdf docs://tmp        # multiple args OK
filex client mv docs://inbox/a.pdf docs://reports/        # move into folder
filex client mv docs://inbox/a.pdf docs://inbox/b.pdf     # rename
filex client mv docs://inbox/a.pdf docs://reports/b.pdf   # move + rename, one step
filex client mv depo://docs/b.txt rbac://docs             # into another storage
filex client cp docs://reports/q3.xlsx archive://2026/    # copy, across storages too
filex client cp docs://a.txt docs://b.txt docs://shared/  # several sources: into a folder
```

```
Moved depo://docs/b.txt into rbac://docs
Copied docs://reports/q3.xlsx into archive://2026
```

- `rm` is a **soft delete** - items land in the server-side trash;
  [`trash restore`](#trash--versions) brings them back.
- `mv` and `cp` follow Unix semantics: the storage root, an existing folder or
  a target ending in `/` receives the item under its own name; otherwise the
  target is the item's full new path. With several sources the target must be
  an existing folder. Folders are moved and copied whole.
- **Source and target may be on different storages.** The server streams the
  bytes across (a move removes the source once they have arrived).
- Everything except a rename in place is a job of the server's operations
  queue (`POST /api/files/move` / `copy`), the same one the web explorer's
  paste uses. The command **waits** for the job and exits non-zero when it
  failed or only partly succeeded, with the server's reason. A move to another
  folder under another name is **one** step on the server (`name`), so it
  cannot stop half-way between a move and a rename. Ctrl-C stops the waiting,
  not the job. Since 0.69 a transfer between storages can be paused from the
  web explorer's operations center; the command then keeps waiting until it
  is resumed and has ended. A copy whose size is known and does not fit your
  quota or your tenant's is refused when it is sent (`413 QUOTA_EXCEEDED` or
  `TENANT_QUOTA_EXCEEDED`).
- ⚠ **Nothing is ever replaced.**
  - A rename in place (`mv` within one folder of one storage) onto a taken
    name fails with `409 NAME_TAKEN` and nothing moves; a case-only rename
    still works.
  - A full target path that is taken is refused before anything is sent:
    `the target already exists: docs://reports/b.pdf - nothing was moved`.
  - An item moved or copied **into a folder** that already holds its name is
    put beside it under a free name (`a-copy.pdf`), as in the web explorer.
  - Unix `mv` and `cp` would overwrite; a script that relied on that must delete
    the target first, or pick a free name. (An **agent's** move, over MCP or
    `/api/ai/move`, also takes a free name beside a taken one.)
- With `--json` each source prints the operation's final row (one line per
  source); a rename prints the server's listing answer.

### trash / versions

```bash
filex client trash ls                       # newest first; --storage-id, --limit, --offset
filex client trash restore 41 42            # ids from `trash ls`
filex client versions ls docs://reports/q3.xlsx
filex client versions restore docs://reports/q3.xlsx 5   # a version id from `versions ls`
```

```
ID  DELETED           SIZE  BY   LOCATION
41  2026-09-30 13:00  5 B   you  docs://inbox/eski.txt

VERSION  ID  SIZE     RECORDED
2        5   10.2 KB  2026-09-30 13:00
```

- The trash lists the entries you may see: your own deletes, and on storages
  you can edit, other people's. `trash restore` puts an entry back where it
  was deleted from; a place that is taken again is refused (`409 name_taken`,
  the server's sentence printed as it came) and the entry stays in the trash.
- A file's versions are addressed by the server's id for the file, which the
  CLI reads off its folder's listing - name the file. A file that is on the
  storage but not catalogued yet has no versions; `--id` takes the id when you
  have it. `versions restore` keeps the current content as a version first, so
  a restore can be undone the same way.

### tag

```bash
filex client tag ls                                   # every tag you can see
filex client tag ls docs://reports/q3.xlsx            # one file's tags
filex client tag add docs://reports/q3.xlsx acil      # a personal tag
filex client tag add docs://reports/q3.xlsx 2026 --team
filex client tag rm docs://reports/q3.xlsx acil       # either kind; --team / --personal narrows
filex client tag files 2026                           # the files carrying a tag
```

A **personal** tag is yours alone, like a star; a **team** tag is seen by
everyone in your organisation who can see the file, and adding or removing one
needs edit permission on it ([SEARCH.md](SEARCH.md)). `add` and `rm` change only
the names you give: the other tags on the file - and other people's personal
tags, which you never see - stay. Names compare without regard to case.
`search "report tag:2026"` filters a search by a tag.

### actions / run

```bash
filex client actions                                    # what the installed apps offer you
filex client run convert convert docs://data/table.csv --param target=xlsx
filex client run sign request docs://contracts/nda.pdf --param-json signers='["ada@example.com"]'
```

```
convert/convert: converted to Excel (.xlsx)
Wrote docs://data/table.xlsx
```

`run <app> <action> <files...>` runs an action an installed app offers in the
explorer's file menu ([APP-PLUGINS.md](APP-PLUGINS.md)) - Convert, signing, an
app of your own - on files of one storage, and waits for the job. `--param
key=value` passes a text value, `--param-json key=<json>` a number, a list or
an object. An action that asks for its input in a form in the explorer needs
its fields as parameters; run without any, it says so instead of running. The
command prints the files the job wrote and exits non-zero when it failed.

### archive

```bash
filex client archive create docs://out/2026.7z docs://reports/2026 --password-stdin < pw.txt
filex client archive create docs://out/logs.tar.gz docs://logs
filex client archive extract docs://in/paket.tar.gz                      # into its own folder
filex client archive extract docs://in/gizli.zip docs://acilan --password-stdin
```

The server packs and unpacks - nothing is downloaded. ZIP, 7z and the TAR
family, and passwords for ZIP and 7z, as far as the administrator allows them
(Admin -> Archives, [ARCHIVES.md](ARCHIVES.md)). The format comes from the
archive's name unless `--format` says otherwise; `--encrypt-names` encrypts a
7z's file names too, `--compression 1-9` sets the level, `--member` extracts
one entry (repeatable). An archive is extracted on its own storage.

The **password is read from standard input** (`--password-stdin`; without echo
when it is a terminal), never from the command line, where the shell's history
and the process list would keep it. An archive that needs one, or got a wrong
one, is refused with nothing extracted. A target archive that exists is
refused: nothing is overwritten.

### search

```bash
filex client search invoice                     # names + indexed content
filex client search "meeting notes" --scope content
filex client search report --scope name --limit 20 --storage-id 2
filex client search "invoice 2026"              # finds invoice_2026.pdf
filex client search "report tag:accounting"     # narrow to a tag
filex client search report --type file --min-size 104857600 --modified-after 2026-10-01
filex client search plan --under docs://Projects --owner me --hidden false
```

```
PATH                 MATCHED  SNIPPET
/inbox/report.pdf    name
/notes/july.md       content  …figures in the attached «report» are…
```

`--scope` is `name`, `content` or `all` (default). Content hits require the
server's search index (see `docs/SEARCH.md`).

The query itself is the same one the web UI uses: separators (`.`, `-`, `_`,
space) are interchangeable, every word has to match - in any order, and a word
may be answered by a folder when the server has its search index (`main code`
finds `Code/main.go`; without the index every word has to be in the file's own
name) - a single typo is forgiven, and `tag:` / `-tag:` filter by tag. Results
arrive in rank order, exact filename matches first - quote a query that contains
spaces.

The narrowing flags are the server's (`docs/SEARCH.md` → Narrowing a search),
applied before `--limit` counts a result: `--type` (`file`, `dir`, `document`,
`spreadsheet`, `presentation`, `pdf`, `image`, `video`, `audio`, `archive`,
`code`, `text`, `other`), `--mime`, `--modified-after` / `--modified-before`
(`YYYY-MM-DD`, RFC 3339 or Unix milliseconds), `--min-size` / `--max-size`
(bytes), `--under` / `--not-under` (`adapter://dir`), `--owner` (`me`, `system`
or an account id) and `--hidden false`. A value the server cannot read is
refused (`400 bad_filter`), never ignored. When more matched than `--limit`
showed, the table ends with a line saying so (`--json` carries `truncated` and
`total`).

### share

```bash
filex client share docs://reports/rapor.pdf --pin --expires-days 7
filex client share ls                     # the links you created; --active, --limit, --offset
filex client share rm 12                  # revoke by id (from `share ls`)
```

```
URL:     https://fm.example.com/s/6a1b2c…
PIN:     96539559
Expires: 2026-07-24 13:44
```

Folders can be shared too - the public link serves them as a ZIP. The PIN is
generated server-side and shown **once**; `--expires-days 0` (default) means
no expiry.

`share ls` lists the links you created - public links and file requests
(`drop`), with their downloads and expiry - and `share rm` revokes them: the URL
stops working at once. A token confined to one folder lists only the links
inside it.

### Plugin requests

An API key cannot install a plugin: it **asks**, and an administrator signed
in to the admin panel approves or rejects the request
([APP-PLUGINS.md → Install requests](APP-PLUGINS.md#install-requests)). With
an admin-scoped key:

```bash
filex client plugins request --kind app --github-repo BRF-Tech/filex-sign --ref v0.1.1 \
  --reason "The legal team signs contracts in filex"
filex client plugins request --kind storage --name myfs --source acme/filex-myfs --reason "Archive storage"
filex client plugins request --kind app --upgrade --name sign --reason "Security fix"
filex client plugins requests                 # waiting ones; --status all for every state
```

```
Request #7: install app sign 0.1.1 - pending
Permissions: files:read, files:write, …
sha256:      4dddf289c4b0…
The request is waiting for an administrator's approval in the admin panel (Apps and plugins → Install requests). …
```

`--reason` is required. Asking again for the same source answers the waiting
request (`Already requested #7`). There is no command to approve or reject.

## `filex doctor` - check a local installation

Run as the service user with the server's configuration and environment, after
initial setup. This is not a `filex client` command.

```sh
filex doctor --config /etc/filex/config.yaml
filex doctor --json --offline --fail-on=warning --lang=en
```

Checks the staging disk (warning below 100 MiB), pending migrations, settings
that override configuration, app errors, enabled storages and the update feed.
It never migrates or applies an update. Pending migrations are an error; checks
that depend on that schema are skipped. With SQLite, a database file that is
not there is an error (`doctor.database_missing`), and none is created.

Each writable storage receives a tiny random object in its trash folder
(`.filex-trash/`, hidden from every listing), read back and deleted. A storage
that had no trash folder yet has it removed again once empty, so a run leaves
nothing behind. On an S3 bucket with versioning on, the delete leaves a delete
marker and the probe's version, as any delete there does; the bucket's
lifecycle rules remove them. Remote requests may cost money. Read-only
storages are skipped; plugin drivers require the running server.

The checks have two minutes. A storage still unchecked when they run out is
reported as `doctor.storage_skipped` (a warning), never left out. The update
feed is asked after them, with a short wait of its own. `--offline` skips
**only the release feed**, not remote disks or the DB. A disabled updater stays
disabled.

Platform administrators can run the same report on demand from **Admin →
Diagnostics** (*Run checks*; *Skip update check* is
`--offline`; the Status column sorts by severity), or with
`POST /api/admin/doctor?offline=true&lang=en` (no body). It is a POST because
it writes to every writable storage. One run at a time: a second request while
one is going gets `429`, and the page says that another tab or administrator
is already running it. A run started there is written to the Audit log as
*Diagnostics: run* (`doctor.run`); `filex doctor` on the server's command line
is not.

`--json` writes one object to stdout: `version` (running version), `level`
(highest `ok`, `warning` or `error`) and `checks` (array). Each check has a
stable `code`, `level`, localized `message` (`--lang` or `FILEX_LANG`) and an
optional string `subject`: storage ID, app/plugin ID, setting key, migration
count, free bytes or latest release. A storage's check also has `name`, the
storage's name. Match codes, not translated messages.
Example check: `{"code":"doctor.migrations_pending","level":"error","subject":"1","message":"Database migrations are pending"}`.

Exit status: 0 for healthy or warnings by default (`--fail-on=error`), 1 for
warnings with `--fail-on=warning`, 2 for errors with either threshold.

## `filex plugin-validator` - an app store's conformance runner

For an **app store** that lists storage plugins (0.55), not for a filex
server: the store leaves a build in a spool directory, and this command runs
filex's own handshake, describe and conformance probes on it and writes the
result beside it. It belongs in a container with no network.

```bash
filex plugin-validator --spool /spool --work-dir /work --store-uid 65532 --plugin-uid 65534 --plugin-gid 65534
```

`--spool` (required) is the directory it shares with the store;
`--plugin-uid`/`--plugin-gid` (required on Linux) the unprivileged user a
plugin under test runs as - never 0, never the validator's own user or the
store's, and used by nothing else, since every process of it is killed
between two runs; `--work-dir` (required on Linux) a directory of the
validator's own for the runs, never a shared one such as `/tmp`;
`--store-uid` the store's user, who gets `in/` and whose job files are the
only ones run; `--job-timeout` (3 minutes) and `--max-binary-mb` (512) cap a
run; `--once` runs the jobs waiting and exits. Outside Linux it starts only
with `--insecure-dev` (developing a plugin; the plugin then runs as your own
user). The files, what it refuses and the container's hardening:
[PLUGINS.md → The store's plugin validator](PLUGINS.md#the-stores-plugin-validator).

## `filex mount` - the server as a folder

The same binary attaches a remote filex to this machine, over the same HTTPS the
browser uses. It is a sibling of `filex client` / `filex sync` rather than part
of them, so it takes the same `FILEX_URL` / `FILEX_TOKEN` and the same
`~/.filex/cli.yaml`.

```bash
export FILEX_URL=https://filex.example.com
export FILEX_TOKEN=<token>

mkdir -p ~/filex && filex mount ~/filex        # every storage you can see
filex mount --remote docs:// ~/docs            # one storage
filex mount --remote 'docs://projects/acme' --read-only ~/acme
```

Without a folder it picks one: `~/filex-drives/<storage>` on Linux and macOS,
which is removed again when the mount stops, and the last free drive letter on
**Windows**, where the mountpoint is usually a letter:

```powershell
filex mount         # the last free letter
filex mount Z:      # ⚠ Z: must be FREE - the letter is created, not reused
```

Nothing has to be installed. How the drive is attached is chosen for you
([below](#how-the-drive-is-attached)), and the command prints which way it took.

Stop it by unmounting (`fusermount3 -u ~/filex` on Linux) or with Ctrl-C. If the
command crashes or is killed, a second small process it started
(`filex mount-guard`) detaches the drive, so that no folder is left that answers
every program with an error. What was not uploaded yet stays on this computer:
[`filex mount recover`](#is-everything-on-the-server) has it.

A mount made with an API key goes on for as long as the key does, whatever happens
to the person's password. On somebody's own computer, sign in with
`filex client login` and leave `FILEX_TOKEN` unset: the mount then ends with
that sign-in.

> ⚠⚠ **It is not a sync.** Nothing is copied to this machine except a bounded
> read cache, so a mount opens one file out of a hundred thousand without
> downloading the rest - and nothing is available when you are offline. For
> that, use [`filex sync`](SYNC.md).

### How the drive is attached

`--via auto` takes the first way that works on this computer, tries it out with
a small file, and prints why it passed over the others:

| `--via` | What it is | Where |
|---|---|---|
| `fuse` | a file system driver | Linux (`fusermount3`, the `fuse3` package, which most desktops have); Windows if [WinFsp](https://winfsp.dev) (free) is installed |
| `smb` | the system's own network drive, connected over SMB 3.1.1 to a server inside this command | Windows 11 24H2, Windows Server 2025 and later; macOS |
| `dav` | the same over WebDAV | Windows, macOS, and Linux with GNOME (`gio`) |

Everything below - saving, locks, conflicts - is the same on all three. What is
different on an `smb` drive:

- **A file that takes longer than a minute to upload is reported as saved before
  it is.** The systems give up on an answer after that. The upload goes on; stop
  the mount with Ctrl-C and it waits for it. If it fails, what was written is kept
  in `~/.filex/unsaved` and the window says so.
  `filex mount status --wait` returns when it has arrived.
- **On a Mac you can save such a document again before the first save has
  arrived**, also from a program that writes a new file and gives it the
  document's name, as Word does. The drive shows your new version at once. The
  server has the earlier one under that name until the new one is there, and the
  window says that it is still being uploaded. If somebody else saves meanwhile,
  both versions are kept. If the upload fails, the earlier version stays and the
  window says where yours is. A program that writes into
  the document itself can get an error when it saves again during the upload; save
  once more when it has ended. Windows and Linux wait for the upload.
- **Thousands of small files are slow on macOS**: reading 5,000 of them took over
  three minutes, because the system waits 40 ms after each. Use `filex client` or
  `filex sync` for a git repository or a `node_modules`.
- **On Windows one `filex mount` at a time** can use it; the next one takes `dav`.
- **On a Mac, a file that a program holds open while somebody else saves it** does
  not open in a second program until the first one closes it ("Input/output
  error"). Neither program is shown a mixture of both versions.
- Finder tags and what else macOS and Windows store beside a file's content are
  forgotten when the file is closed.

It accepts nothing but signed SMB 3.1.1 connections from this computer, with a
random account that is made for each run. A Windows that forbids NTLM or other
ports than 445 by policy refuses it, and `dav` is taken instead.

What is different on a `dav` drive:

- **Windows opens no file over 50 MB on it.** The file is listed; when you open
  it, Windows shows an error and the window `filex mount` runs in says why. An
  administrator can raise the limit to 4 GB, the most Windows allows:
  `FileSizeLimitInBytes` in
  `HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters`, then restart the
  WebClient service. WinFsp and `smb` have no limit.
- **Windows and macOS keep readable copies of what you open** on this
  computer's disk for some time, also after you have closed it. The command says
  so when it connects the drive.
- **A document you open only to read shows nobody as editing it**, and it does
  not tell you that somebody else is: the system asks for a lock when a program
  opens a file to change it, and not before.
- **A save the server refuses is not an error in the program** once the file is
  open for editing. It is kept in `~/.filex/unsaved`, and the window says so, as
  everywhere. A file that cannot be written is refused when it is opened.
  On a Mac `cp` and the Finder say it is done: read what the window says.
- **For up to a minute after somebody else saved, Windows and macOS can still
  show the older file**, if you had opened it before: they read their own copy
  and do not ask (58 and 59 seconds, measured on Windows 11 with `filex vault mount`). If you edit that
  one, your save and theirs are both kept, so people who take turns within the
  minute get a second copy. On Windows a program that lets others write to the
  file it edits is not told either that somebody else is editing it. A drive
  attached with `smb` or WinFsp does neither: there, the next time the file is
  opened it is the new one.

Its server listens on this computer's loopback addresses only, and refuses a
request for any other host name. Who may connect is as for
[`filex vault mount`](#filex-vault-mount): on macOS and Linux it asks for a user
name and a password made for this one mount, which the command gives to the
system itself.

**On Windows a file can look deleted and still be there**, on every kind of drive:
Windows deletes it as it is closed and passes no error on. When the server
refused the deletion or could not be reached, the window says so.

On every drive, whichever way it is attached, `.DS_Store`, `._*`, `Thumbs.db` and
`desktop.ini` that the system writes for itself stay in memory: they never reach
the server, and are gone with the drive. Ones that are on the server already are
files like any other. A file saved under such a name and then renamed is uploaded
under its new name; a file of yours cannot be given one of these names on the
drive.

On **Linux** without `fusermount3` the command says how to install it for your
distribution, and takes GNOME's `gio` meanwhile: the drive is then under Other
Locations in the file manager, not at the folder you named, and a program that
changes a file in place instead of writing it anew is refused there ("Operation
not supported"): that is GNOME's own limit. Where neither works,
`filex mount --no-os-mount` prints the address for a WebDAV client (KDE's Dolphin
opens it as `webdav://`), and the file that holds its user
name and password. In a container FUSE needs `--device /dev/fuse --cap-add
SYS_ADMIN`.

> ⚠ The macOS drive is new. It was tried on macOS 15 and 26 (Apple silicon) with
> LibreOffice, and with saves made in the steps Word takes; not with Microsoft
> Office itself, nor across sleep. macFUSE is not used: its licence forbids a
> commercial program from installing it.
>
> **Known limit on macOS:** a program that saves through a new file may be told
> "permission denied" when another person has just saved the same document through
> a new file of the same name, about a tenth of a second before. The document is
> not damaged and keeps the other person's version; save again. Most programs give
> each new file a name of its own and never meet this.

| Flag | What it does |
|---|---|
| `--remote` | what to mount: empty for every storage, `docs://` for one, `docs://sub/dir` for a subtree |
| `--read-only` | refuse every write through this mount |
| `--block-size` | read granularity (default 4 MiB) - one HTTPS request per block |
| `--cache-blocks` | how many blocks to keep in memory (default 64) |
| `--attr-ttl` | how long a folder's listing is trusted when nothing was announced about it (default 5s). Opening a file never relies on it |
| `--spool-dir` | where files lie until the server has them (default: in `~/.filex/unsaved`). Not a folder that is emptied at a restart, or nothing can be recovered |
| `--warn-shutdown` | hold up a shutdown of this computer while files are being uploaded, where the system lets a program do that (default on; `--warn-shutdown=false`). See [below](#is-everything-on-the-server) |
| `--locks` | which files others see as being edited while a program here has them open for writing: `documents` (default), `all` or `off`. See [Who is editing a document](#who-is-editing-a-document) |
| `--via` | how to attach it: `auto` (default), `fuse`, `smb` or `dav`. See [How the drive is attached](#how-the-drive-is-attached) |
| `--unlock` | open this [end-to-end encrypted folder](#encrypted-folders-on-the-drive) (`docs://Accounts`; repeatable). Its password is asked for |
| `--recovery-key` | unlock with the recovery key instead of the password |
| `--password-stdin` | read the password (or recovery key) from standard input, one line for each `--unlock`, in that order |
| `--encrypted-raw` | show encrypted folders that are not unlocked as the server holds them, to [back them up encrypted](#encrypted-folders-on-the-drive) |
| `--no-os-mount` | do not attach it: serve it over WebDAV on this machine and print the address |
| `--json` | print events on standard output, one JSON object per line, instead of text. See [For programs](#for-programs-that-start-a-mount) |
| `--control` | `--json`, and detach the drive when standard input is closed |
| `--debug` | log every filesystem call |

A file written through the mount is uploaded when the program closes it, not
while it is being written - the REST API takes a whole object, and a partial
upload committed under the real name would replace a good file with a torn one.
Editing a very large file in place is therefore slower here than on a local
disk; copying it in and out is not.

Office saves a document by replacing it: it writes the new copy under a
temporary name, renames the document aside, renames the copy onto its name and
deletes the old copy. filex takes those steps for one save, so the document
keeps its version history, shares and comments, and what it held becomes its
newest version instead of a file in the trash
([TRASH-VERSIONING.md](TRASH-VERSIONING.md#programs-that-save-by-replacing-the-file)).
How long the new copy takes to upload does not matter. When more than two minutes
pass between the steps apart from that, the server records a new document
instead: the old one is then in the trash, with its history, shares and comments.
Nothing is lost.
A program that saves with one rename over the document, or calls Windows'
`ReplaceFile`, is the same to the document: the mount takes those steps for it.
For a moment in between the document has no name, as in an Office save.

### Is everything on the server?

```bash
filex mount status                            # what is being uploaded, and what is stuck
filex mount status --wait --timeout 10m       # wait for it, ten minutes at the most
filex mount status --wait && sudo systemctl suspend
```

`status` lists every file that was written on a drive and is not on the server
yet, with how much of it has been sent. The exit code is the answer for a script:

| Exit code | |
|---|---|
| 0 | everything that was written is on the server |
| 8 | something is still being written or uploaded; with `--wait`, the timeout was reached |
| 9 | something will not get there by itself: an upload failed, a folder has to be unlocked, or an earlier mount left files |

`--json` has the same as data: `uploads` (`path`, `state`, `size`, `sent`,
`error`), `pending` (bytes still to go), `left` and `settled`.

**Whether closing a file waits for the server** depends on the drive:

| Drive | A program's close returns |
|---|---|
| `fuse` on Linux | when the server has the file, or with an error |
| `smb` | the same, for a minute at the most; then the upload goes on by itself |
| `dav` | as the system decides: it may close first and send later |
| `fuse` on Windows (WinFsp) | possibly before the upload has ended; Windows passes no error on |

`filex mount status --wait` is the same on all of them. Use it before you
unplug, suspend or shut down.

**When filex or the computer stops in the middle**, what was written is still on
this computer, together with where it was meant to go: the server, the account
and the path. The next `filex mount` says so. Nothing is uploaded by itself; you
decide about each file:

```bash
filex mount recover                           # what there is, and what stands in the way
filex mount recover 3f2a91c0 --upload         # to where it was written for
filex mount recover 3f2a91c0 --copy           # beside it, under a name of its own
filex mount recover 3f2a91c0 --save-to ~/Desktop
filex mount recover 3f2a91c0 --discard
```

It works with and without a drive attached. What could not be uploaded while the
mount was running is in the same list.

- **A newer version is never replaced.** `--upload` puts the file over the version
  it was made from and over no other. If somebody saved it since, or is editing it
  right now, it is refused, and `--copy` keeps both.
- **It goes to the account that wrote it.** Signed in as somebody else, or to
  another server, you can save the file on this computer or delete it.
- **A file a program had not finished writing** may be half of it: it is offered
  as a copy, not as an upload.
- **A file of an encrypted folder lies here encrypted.** Its password is asked
  for. `--save-to` writes it readable, and wants `--readable` to say that this is
  meant. If the program was still writing it when the mount stopped, it cannot be
  read again: its key was in memory only.

**Shutting down during an upload.** While files are on their way, `filex mount`
asks the system to wait:

| | |
|---|---|
| Windows | the shutdown screen says that files are being uploaded, and *Shut down anyway* goes on |
| Linux with systemd | desktops ask before they shut down or suspend; `sudo systemctl poweroff` may not |
| macOS | a command cannot hold up a shutdown there: use `status --wait` |

A computer that is switched off, or runs out of battery, waits for nobody. That is
what `recover` is for.

### Encrypted folders on the drive

An [end-to-end encrypted folder](E2E-ENCRYPTION.md) opens on the drive with its
password, on Linux, macOS and Windows and on all three ways to attach it:

```bash
filex mount --unlock docs://Accounts ~/filex
# Password of docs://Accounts: (not shown)
filex mount --unlock docs://Accounts --unlock docs://HR ~/filex   # asks twice
filex mount --unlock docs://Accounts --recovery-key ~/filex
```

Programs then see ordinary files. They are decrypted and encrypted in the
`filex mount` process on this computer; what goes to the server is what the
browser would send, names included when the folder encrypts its names. The folder
stays open until you lock it or the mount stops. A wrong password ends the
command with exit code 5, as it does `filex decrypt`, and nothing is mounted.

A folder is opened and closed on a drive that is up already, too, from any
terminal of the same user:

```bash
filex mount status                          # the drives, and what is unlocked
filex mount unlock docs://Accounts          # asks for the password
filex mount unlock ~/filex/docs/Accounts    # the same, as it is called there
filex mount lock docs://Accounts            # saves what was written, then closes
```

With more than one drive that shows the folder, name the drive first:
`filex mount unlock Z: docs://Accounts`. `unlock` takes `--recovery-key` and
`--password-stdin` as above, and a wrong password is exit code 5. `lock` closes
nothing while a program has a file of the folder open for writing, and names the
file. `status --json` prints the drives for a script.

- **A folder nobody unlocked is listed and does not open.** Every attempt to
  read, save, create, rename or delete in it is "permission denied" at once, and
  the window `filex mount` runs in says that the folder needs its password. With
  encrypted names the list shows them encrypted. The key file is shown with
  `--encrypted-raw` only.
- **The password is nowhere but in what you type.** It is not an option, an
  environment variable or part of a log line, and nothing remembers it. The key
  is in the memory of this process and gone when the folder is locked or the
  mount stops. Copies this
  computer needs while a file is open are encrypted with a key of that run.
- **Somebody changes the password while the drive is up.** For a folder that
  only got a new password nothing happens here. When the folder also got a new
  key, saving stops: the program gets "permission denied", nothing is sent under
  the old key, and the file waits. An encrypted copy of it goes to
  `~/.filex/unsaved`, with the key file it opens with, in case the mount ends
  first; `filex decrypt` opens that folder with the password from before. With a
  live connection to the server you are told of the new key at once, and asked for
  the password, not only when something is saved.
- **Somebody asks to edit a file with you** that a program here has open. The
  window says who and which file: close it in that program and open it in filex.
  The person who asked sees that you were told. Nothing is closed for you.
- **The others hear what you do in an unlocked folder**: that a file was saved,
  renamed or deleted here, in [sealed notes](E2E-ENCRYPTION.md#live-notes) the
  server cannot read. What they do shows here the same way.
- **What could not be saved is kept encrypted** in `~/.filex/unsaved`, in the
  same way. When the folder encrypts its names, the copy's path does not say them.
- **Two people can have the same file open**, both with the folder unlocked: the
  second save is kept beside the first, as everywhere on the drive. When the
  folder encrypts its names, the other person gets no notification about it from
  the server, which cannot read which file is the second one.
- A file or folder cannot be moved into or out of an encrypted folder, or between
  two; the window says so. Copy it there instead, and then delete the first one.
- A **vault** (encryption level 3) is not opened here: see
  [`filex vault mount`](#filex-vault-mount). Neither is the escrow key accepted.

⚠ **Readable copies outside filex's reach.** The program you open a file with,
and on a `dav` drive the system itself ([above](#how-the-drive-is-attached)),
writes copies to this computer's disk. Whoever uses this computer under your
account can read the drive while it is up.

⚠ **On Linux, previews and file search are such programs**, and what they keep
stays after the folder is locked:

- **Previews.** GNOME Files and Dolphin store a small picture of every image,
  PDF and document they show in `~/.cache/thumbnails`. For that they read the
  whole files, over the network. Switch previews off in the file manager if that
  is too much.
- **KDE's file search** (Baloo) reads everything in your home folder, and keeps
  the words of documents in `~/.local/share/baloo`. Keep the drive out of it with
  `balooctl config add excludeFolders ~/filex` (`balooctl6` on Plasma 6), or
  mount outside your home folder. GNOME's search (Tracker) did not go into a drive
  mounted under *Documents* when we tried it.

> ⚠ **`--encrypted-raw`, and backups made from a mount.** Up to 0.75.1 an
> encrypted folder on the drive was its ciphertext, and its key file was missing
> from the list. A backup job that reads the drive needs `--encrypted-raw` now:
> without it a locked folder's files are refused, and an unlocked one is backed
> up **decrypted**. With it the key file is listed too, so `filex decrypt` opens
> the copy with the folder's password. A copy made before has to get the key file
> by its name, `.filex-e2e.json`; without that file nobody can open it. The
> folders are only for reading this way.

### Files other people work on

- **Opening a file always opens the server's current version.** Every open asks
  the server which version it holds - one small request - and the bytes in the
  read cache belong to the version they were read from, so a file somebody
  changed on another computer is never served from them.
- **Folders show what others do as it happens.** The server announces changes to
  the mount, which lists the folder again and tells the operating system what is
  new, changed, renamed or gone. (A `dav` drive has no way to tell it: an open
  file manager window there shows the change when it looks again.) A change that arrives while the connection is
  down is found when it is back: the server is asked what changed since, and only
  those folders are listed. A server older than 0.43, or a file written to the
  storage without filex, announces nothing; a listing can then be up to
  `--attr-ttl` old.
- **An open file stays one version.** What a program has open does not change
  under it. If somebody saves a new version while it is still reading, it can go
  on with what the mount already has; a part it has not read yet fails
  (`Stale file handle` or an input/output error on Linux, a device error on
  Windows) instead of mixing the two. Opening the file again gives the new version.
- **You are told when an open file has a newer version.** The window `filex mount`
  runs in says so within a few seconds, once for each version, and whether what you
  have changed will be saved as a separate copy. Files that stay open are also
  asked about every 30 seconds, whether or not anything was announced.
- **An open file follows its name.** When somebody renames or moves the file, or a
  folder it is in, what you save goes to the file under its new name. When the
  *mounted* folder itself (`--remote docs://projects/acme`) was renamed, moved or
  deleted, the window says so; nothing is saved into a folder that is no longer
  there, and what you save is kept on this computer (below) until you mount the
  folder again from its new place.
- **Nobody's save is overwritten.** A file is saved over the version it was
  opened as, and over no other. If the server has a newer one by then, both are
  kept: the server's file keeps the name, and yours is saved beside it as
  `plan (conflict 2026-12-20 15.04).txt`, the name Files On-Demand uses too. On
  Linux closing the file reports an error; Windows gives programs no answer to a
  close, so the window `filex mount` runs in says which file was kept twice. A
  newer date with the same bytes is not a conflict (they are compared up to
  64 MiB), and a file that was deleted on the server while you were editing it is
  saved again.
- **Neither is it when a program saves by replacing the file**, as Word,
  PowerPoint and Excel do. The mount remembers which version of a document each
  program read or saved last, also after the program has closed it. If the
  document that is replaced is a newer one, somebody else saved it: that version
  is kept beside yours, as `report (conflict 2026-12-20 15.04).docx`, and the
  window `filex mount` runs in says so. Here the version just saved has the name,
  and the *other* one the second name: the program goes on with the file it has
  just put there. The other version is kept before anything is replaced; if it
  cannot be, the save fails and the document stays as it is on the server. A
  second file is made once for each version of the other person, not at every
  save. The person who saved first gets a notification from the server
  that says which of the two files is theirs, in both cases; the same person at a
  second computer gets none.
- **What cannot be uploaded is not thrown away.** If the server cannot be reached
  or refuses the file when the last program closes it, it is kept in
  `~/.filex/unsaved`, and the window `filex mount` runs in says where, in the
  language of your account (`FILEX_LANG` overrides it).
  [`filex mount recover`](#is-everything-on-the-server) uploads it later.
- **A folder that is made an encrypted one while you write in it** takes the
  file no more: the server refuses one that is not encrypted. What was written is
  then in `~/.filex/unsaved` like any other, and it is **not encrypted** there;
  the window says so. Save it into the folder once that is
  [unlocked](#encrypted-folders-on-the-drive), and delete that copy.

⚠ What this does not see:

- A program that watches a folder on **Linux** (inotify) hears nothing of what
  others do: Linux tells it only of changes made on this computer. A file manager
  there shows them when it reads the folder again. On Windows, Explorer is told.
- A program that opens files by name, as Office does at every save, goes on with
  the old name after somebody else's rename: its next save is a new file under it.
- An open file that somebody moved to another folder while the connection was
  down is saved again under its old name.
- A program that reads a file, closes it, and later writes into *the same file*
  replaces what is there by then, on this drive as on any network drive: the
  comparison is with the version it opened to write.
- A program that deletes the document and then puts a new file under its name.
  The version it deleted is in the trash.
- A document saved by a program that has not read it on this mount since the
  mount started, or that reads it with one program and saves it with another.
- A new version the same program has read before it saves, also in passing: the
  preview in its Open window counts. It is taken to know that version, though you
  may not have seen it.
- What was read long ago, after a program has gone through thousands of files: the
  mount remembers the last 4096 readings, and those of a program that reads very
  many files go first. A document that is still open is never forgotten.
- Files over 64 MiB are compared by size and date, not by their bytes. One that
  only got a new date counts as changed. With a server older than this CLI, or a
  program that moves the old version to another folder, a storage that dates a
  file anew at every rename (S3) can therefore get a second file at each save of
  such a document.

Where the storage's version history is on, it has the version that was replaced
in the first case, however long the upload took. On S3 a renamed file gets a new
date; the mount compares the digest S3 keeps of the bytes then, and downloads the
old version (up to 64 MiB) only when that does not settle it: the server is older
than this CLI, the two were sent in parts of another size, or the bytes do differ
([TRASH-VERSIONING.md](TRASH-VERSIONING.md#programs-that-save-by-replacing-the-file)).

### Who is editing a document

While a program has a document open for writing, the mount holds a lock on it at
the server. The next person is told, wherever they come from:

- **On another `filex mount`** the program cannot open the document for writing.
  Most programs offer to open it for reading then, and the window `filex mount`
  runs in says who has it and since when. The document cannot be renamed,
  replaced or deleted there either.
- **Over WebDAV** it cannot be written, moved or deleted (`423 Locked`), and a
  document locked by a WebDAV program is refused by the mount in the same way
  ([WEBDAV.md](WEBDAV.md)).
- **In the explorer** it is marked, and the details panel says who has it. The
  explorer, SFTP, FTPS and S3 can still write it: the lock tells people, it does
  not stop them.

`--locks documents` covers Office, OpenDocument, RTF, Visio and Hangul files.
`--locks all` covers every file; think twice where two computers write one log or
one database, because the second one is refused. `--locks off` takes no locks and
asks about none.

A lock is taken when a program opens the document for writing, not at its first
save, and a new file gets one once it has been open for two seconds. It is given
back 30 seconds after the last program closed the document, and at once when the
mount stops. An administrator can set 5 to 600 seconds in **Admin → Settings →
General**; Office closes and opens a document while it saves, so a very short time
leaves a gap in which somebody else can take the lock. It is renewed every minute; if the computer is switched off or
loses its connection, it ends by itself after three minutes. The document's
owner and an administrator can remove it in the explorer.

⚠ A lock is not what protects a save. If it is lost, the window says so and the
document stays open for writing; if two people save after all, both versions are
kept as described above. If the server cannot be asked, or is too old to have
locks, documents open without one, and the window says that once. A document that
is open without a lock is asked for again every minute without a word, and a
server without locks every 12 minutes. A lock somebody removed on purpose is not
taken again until the document is closed and opened.

One person at two computers is told apart by the computer's name and a random id
in `~/.filex/computer-id`, made at the first mount and shown to nobody else.
If you cloned a computer or its home folder, delete that file on the clone.

What to know about it:

- **Copying over many documents that are already there** takes a lock on each and
  holds it for about 30 seconds, or what the administrator set. One account can hold 500 locks
  (`FILEX_FILE_LOCKS_PER_USER`); once they are used up, the document you really
  open is open without a lock, and the window says so.
- **Word, Excel, PowerPoint and LibreOffice do not write together on the drive**:
  one person writes, the others read. To write a document together, open it in
  filex.
- **[Files On-Demand](SYNC.md#files-on-demand-windows) takes no lock** and asks
  about none: a document opened from there is not marked, and one that somebody
  has open can be written there. Both versions are kept.
- **Moving or renaming a folder does not ask** whether somebody is editing a
  document in it. (WebDAV refuses that with `423`.)
- **A document renamed while it is open** gets a lock on its new name after about
  two minutes: until then the rename may be one step of a save.

On Windows a program that deletes a file is not told that the server refused:
the file is back at the next look at the folder, and the window `filex mount` runs
in says why.

The drive's size and free space (`df`, Explorer) are the server's figures for the
mounted path: the storage's disk, or your storages added up when the whole list is
mounted, capped by your quota
([PROTOCOLS.md → Free space](PROTOCOLS.md#free-space)). They are asked at most
every 30 seconds. A server that does not answer the question yet shows a large
empty drive.

Full protocol picture: [PROTOCOLS.md](PROTOCOLS.md).

### As a service

A drive that comes up with the computer is a systemd service on Linux. The
password of an encrypted folder goes to it as a
[credential](https://systemd.io/CREDENTIALS/): it is then not in the unit, not in
`systemctl show`, not in the environment and not in the journal.

```bash
systemd-ask-password -n "Password of docs://Accounts" |
  sudo systemd-creds encrypt --name=accounts - /etc/filex-accounts.cred
```

`/etc/systemd/system/filex-drive.service`:

```ini
[Unit]
Description=filex drive
Wants=network-online.target
After=network-online.target
StartLimitIntervalSec=0

[Service]
User=alice
LoadCredentialEncrypted=accounts:/etc/filex-accounts.cred
ExecStart=/bin/sh -c 'exec /usr/local/bin/filex mount --unlock docs://Accounts --password-stdin /home/alice/filex < %d/accounts'
Restart=on-failure
RestartSec=10
RestartPreventExitStatus=5

[Install]
WantedBy=multi-user.target
```

The connection is the one `alice` signed in to with `filex client login`. Exit
code 5 is a wrong password: trying it again would not help. A server that does not
answer yet is asked again every 10 seconds: without `RestartSec` and
`StartLimitIntervalSec`, systemd gives up within a second. `%d`
needs systemd 250 or later. The drive is visible to `alice` alone, as every drive
on Linux is.

On macOS and Windows the desktop app starts drives with the computer.

### For programs that start a mount

`filex mount --json` prints one JSON object per line on standard output; what
people read goes to standard error as before. With `--control` the drive is also
detached when standard input is closed, so that it does not outlive the program
that started it.

| `event` | With |
|---|---|
| `mounted` | `path` and `where` (the drive), `via`, `remote`, `server`, `session` (tells one sign-in or API key from another, and is no use to sign in with), `read_only`, `leaves_copies`, `pid`, `control` (the address of the channel below), `skipped` (`via`, `why`) |
| `unmounted` | the end of a drive that was mounted |
| `failed` | `code` and `message`; nothing is mounted. `auth`, `tls`, `unreachable`, `in_use`, `no_letter`, `no_fuse`, `wrong_password`, `wrong_recovery_key`, `not_encrypted`, `vault`, `failed` |

`control` is a named pipe on Windows and a Unix socket elsewhere that lets only
the same user in. It takes one JSON object per line and answers with one:

```
> {"id":1,"op":"unlock","folder":"docs://Accounts","password":"..."}
< {"id":1,"ok":true,"result":{"root":"docs://Accounts"}}
> {"id":2,"op":"lock","folder":"docs://Accounts"}
< {"id":2,"ok":false,"code":"busy","message":"...","paths":["docs://Accounts/a.xlsx"]}
```

| `op` | Takes | Answers |
|---|---|---|
| `status` | | the drive as in `mounted`, `folders` (`root`, `state`: `locked`, `unlocked`, `key_changed`), `waiting` (files that are saved once their folder is unlocked), `uploads` (`path`, `state`: `open`, `queued`, `uploading`, `failed`, `locked`; `size`, `sent`, `error`), `pending` (bytes), `left` (how many files `left` would list), `settled` (everything is on the server) |
| `unlock` | `folder`, `password` or `recovery_key` | `root`; `unsaved` when something that waited could not be saved |
| `lock` | `folder` | `root`; or `busy` with `paths` |
| `resolve` | `path`, of a file as programs open it | `remote` and `stored` (its path on the server as you see it, and as the server stores it), `dir`, `encrypted`, `root`, `state`, `writing` |
| `unmount` | `force` | once the drive is gone; or `busy` with `paths` |
| `left` | `check`: ask the server about each | `left`: files that were written and are not on the server, with `id`, `remote`, `path`, `server`, `account`, `folder`, `since`, `size`, `file`, `reason`, `unfinished`, `problem` and the `actions` that are possible |
| `recover` | `item` (the id), `action`: `upload`, `copy`, `save` or `discard`; `to` and `readable` with `save`; `password` or `recovery_key` | `remote` or `file`, and `already` when the server had it. Refused with `changed`, `editing`, `account`, `locked` (with `folder`), `unfinished`, `unreadable`, `exists`, `readable`, `busy`, `none` |
| `watch` | | and from then on `notice` events (`kind`, `path`, `file`, `folder`, `person`, `actions`, `text`), those of before included, `uploads` (`uploads`, at most 50 of them, `count`, `pending`) at most once a second while something is on its way and once when nothing is, and `changed` when `status` would answer something else |

A notice of `kind` `invite` is somebody (`person`) who asks to edit `file`
together, with the action `edit_together`. They are told that it was seen as soon
as a program watches, so `watch` only when you show the notices.

Fields and events are added over time: pass over what you do not know, and act on
`code`, `kind` and `actions`, not on the sentences.

## `filex coedit` - editing a file together

A text, an Office document or a drawing that several people have open in the
browser is [edited together](APP-PLUGINS-API.md#editing-together-coedit-056). `filex coedit` is a terminal's part
in it. It takes the connection `filex client` uses.

```bash
filex coedit status docs://notes/plan.md    # who is editing it
filex coedit open   docs://notes/plan.md    # open it in the browser
filex coedit watch  docs://notes/plan.md    # follow what they change
filex coedit edit   docs://notes/plan.md    # edit it in an editor here
```

| | Text | Office document, drawing |
|---|---|---|
| `status` | who is in it, when it was saved and by whom | the same |
| `open` | in the browser's text editor | in the app that edits it there |
| `watch` | its text, then every change: who, where, the lines before and after | who comes, who goes, who saves |
| `edit` | in an editor on this computer | no: use `open` |

**`edit`** puts the text into a file and starts `--editor`, else `$VISUAL`, else
`$EDITOR`, else `vi` (Notepad on Windows). What you save in the editor is sent to
the others at once and saved on the server, and what they change is written into
the file. Your unsaved work is never replaced: while the file holds something of
yours that was not sent yet, nothing is written into it. Two changes at different places
are both kept, also when your editor still shows the text from before theirs.

- Most editors show what others wrote only when they read the file again: `:e`
  in vi, Alt-R in micro; many with a window ask, or do it themselves.
- An editor that opens a window and returns at once needs its option to wait:
  `--editor 'code --wait'`, `--editor 'subl -w'`. Without it the command asks you
  to press Enter when you are done.
- ⚠ **While you edit, the text is a readable file on this computer**, also
  when it comes from an encrypted folder: in `~/.filex/edit`, in a folder only your
  account can open. It is deleted when the command ends, and the next
  `filex coedit edit` deletes what a killed one left. If that had text in it that was
  not sent, the text goes to `~/.filex/unsaved`; one from an encrypted folder is
  encrypted there and `filex decrypt` opens it, so it stays where it is until you
  give that folder's password again, and the command says so. What your editor
  keeps for itself (swap files elsewhere, an undo history) is its own.
- When the server refuses or cannot be reached at the end, your text goes to
  `~/.filex/unsaved` (encrypted, when it comes from an encrypted folder), the
  command says where, and exits with 1.
- A file that another program holds, on a [drive](#who-is-editing-a-document) or
  over WebDAV, is refused with that person's name. A text can be 5 MB at most.

**`watch`** starts no session and keeps nobody out: until somebody edits the
file it waits. `--json` prints an object per line: `event` (`waiting`, `text`,
`change`, `join`, `leave`, `saved`, `app`, `end`), `at`, and `by`, `text`, `line`,
`old`, `new`, `app` or `why`. Stop it with Ctrl-C.

**`open`** prints the address and opens the browser, which asks you to sign in.
Without a desktop (over SSH) it only prints it, as does `--print`.

The password of an [encrypted folder](E2E-ENCRYPTION.md) is asked for by `edit` and
`watch`, and by `status` and `open` when the folder encrypts its names.
`--password-stdin` and `--recovery-key` work as for `filex decrypt`, and a wrong
password is exit code 5. An address never holds a password, nor the name of such
a file.

## `filex decrypt` - an encrypted folder, offline

An [end-to-end encrypted folder](E2E-ENCRYPTION.md) is decrypted on your own
device while you use it: in the browser, in the desktop app or on a [mounted
drive](#encrypted-folders-on-the-drive). `filex decrypt` is the way out of filex: it takes the folder
as you downloaded it and writes a plain folder with the real file and folder
names - with **no server, no config and no network**. It is the tool to reach
for when you want your files back in the clear, when the server is gone, or to
check that a backup of an encrypted folder really opens.

```bash
filex decrypt ~/Downloads/Kasa.zip                  # → ~/Downloads/Kasa-decrypted/
filex decrypt ./Kasa -o ./Kasa-plain                # a folder copied off the storage
filex decrypt ./Kasa --recovery-key                 # lost the password
filex decrypt ~/Downloads/one-file --marker ./Kasa/.filex-e2e.json
pass show kasa | filex decrypt ./Kasa --password-stdin
filex decrypt ~/Downloads/Rapor.pdf.fxe             # → ~/Downloads/Rapor.pdf
filex decrypt ./encrypted-3fa2c1d0.fxe -o ./x.pdf   # a hidden-name file, to a name you pick
filex decrypt docs://Kasa -o ./Kasa-plain           # a vault, straight from the server
filex decrypt ./Kasa --generation 41 -o ./Kasa-41   # a vault's older state, still kept
```

**What it takes.** The encrypted folder itself, a `.zip` of it (download the
folder from its parent in the web UI - the archive carries the folder's key
file, `.filex-e2e.json`), or a single encrypted file. A subfolder or a single
file downloaded on its own has no key file of its own: pass the encrypted
folder's with `--marker`. A copy of the whole folder that has none was made by
something that left it out: get it from the server
(`filex client download "docs://Kasa/.filex-e2e.json" ./Kasa/`,
[which copies have it](E2E-ENCRYPTION.md#a-copy-that-opens-needs-the-key-file)).

**The password is never an argument.** It is asked for on the terminal without
echo; with `--password-stdin` (or when stdin is a pipe) it is read as one line.
There is no flag and no environment variable for it on purpose - both end up in
shell history, `ps` output and CI logs. `--recovery-key` asks for the recovery
key shown when the folder was created instead; case, spaces and dashes do not
matter.

**All or nothing.** The output is assembled in `<out>.partial-*` next to the
target and renamed into place only when every name and every file decrypted. A
wrong password, a wrong recovery key or one damaged file leaves **no output at
all** - a half-decrypted folder cannot be mistaken for a whole one. An existing
output directory is refused rather than merged into.

**What it reads.** Every folder format filex has written: folders from before
v0.31 (password only), folders with a recovery key, and folders whose file and
folder names are encrypted, including one that is half-way through being
switched to encrypted names. Large files (over 200 MB, the STREAM format,
header version `0x02`) are decrypted as a stream - memory stays flat whatever
their size - and a truncated, reordered or extended one is damage like any
other. A folder that needs a feature this build does not know is refused with
the feature named and exit status `7` - update filex.

### A vault

A [vault](E2E-VAULT-FORMAT.md) (the third encryption level) keeps its files in
encrypted packs and its tree in an encrypted index, so it is decrypted **whole**
- the vault folder, or a `.zip` of it, never a part of it.

- **A copy** (`filex decrypt ./Kasa`): offline, like any encrypted folder. The
  packs are checked against their names and size as they are read.
- **On the server** (`filex decrypt docs://Kasa`): nothing to download first.
  The command asks the server which generation is the latest, fetches its
  index, and then only the byte ranges of the packs the files need, over the
  same connection `filex client` uses (`--url` / `--token`, `FILEX_URL` /
  `FILEX_TOKEN`, or the session `filex client login` saved). It takes **no
  lock**: somebody may be writing in the vault meanwhile, and nothing is
  written on the server. Without `-o` the output is `<vault name>-decrypted`
  in the current folder.
- **Which state.** The latest generation that verifies. When the newest one is
  damaged (a commit that broke half way on a storage without an atomic rename,
  or worse), the command waits two seconds, tries once more, then decrypts the
  newest one that verifies and says so in a warning. `--generation N` takes an
  older generation the vault still keeps (the three newest are always kept,
  older ones for 15 minutes after they were replaced).
- **All or nothing**, exactly as for a folder: one damaged pack and nothing is
  written (exit `6`). A vault written by a newer filex is refused (exit `7`).

Every file gets its original modification time back.

### A single encrypted file (`.fxe`)

A file encrypted on its own from the web UI (*Encrypt with E2EE…*) carries its
own password slot and recovery key, so it needs no key file:

- **Output**: the file's ORIGINAL name, sealed inside it, next to the input -
  `Rapor.pdf.fxe` and `encrypted-3fa2c1d0.fxe` both come out as `Rapor.pdf`.
  With `-o` it goes to the path you name instead. Either must not exist yet:
  an existing file is never overwritten.
- **All or nothing**, as for a folder: the plaintext is written into a hidden
  `.<name>.partial-*` file next to the target and renamed into place only when
  its last chunk verified. A wrong password (exit `5`), a damaged, truncated or
  extended file (exit `6`) leave nothing behind.
- **One at a time.** Every `.fxe` has its own password, so a folder that
  merely holds `.fxe` files is not something one password opens; the command
  says so instead of looking for a key file. Loop over them in the shell:
  `for f in *.fxe; do filex decrypt "$f"; done`.
- A `.fxe` found **inside** an encrypted folder is copied into the output as
  it is, with a warning: its password is its own.

**What it tells you.** A summary line (files, folders, warnings) on stdout, and
one warning on stderr for everything that was not what an encrypted folder
should contain but is not damage either: a file that was never encrypted
(written into the folder over WebDAV, say) is copied as it is; a name that was
never encrypted is kept; a name that is not valid on this computer (`a:b.txt`
on Windows) or that clashes with another ignoring case is written under a safe
variant. `--quiet` drops the warnings, not the summary.

| Flag | What it does |
|---|---|
| `-o`, `--output` | output directory (default `<input>-decrypted`, `.zip` dropped); for a `.fxe`, the file to write (default: its original name next to it); must not exist |
| `--marker` | the encrypted folder's `.filex-e2e.json`, for an input that does not carry it |
| `--recovery-key` | unlock with the recovery key instead of the password |
| `--password-stdin` | read the password (or recovery key) as one line from stdin |
| `-q`, `--quiet` | print only the summary |
| `--generation` | a vault only: decrypt this older generation instead of the latest |
| `--url`, `--token` | a vault on a server only: as for `filex client` |

> ⚠ **The operator's escrow key is not accepted.** Escrow use in the web UI
> notifies the folder's owner before it opens anything; an offline tool cannot,
> so filex does not ship one. What escrow can and cannot promise is spelled out
> in [E2E-ENCRYPTION.md](E2E-ENCRYPTION.md#what-escrow-can-and-cannot-do).

> ⚠ The decrypted files are plaintext on your disk. They are written readable
> by you only (`0600`, folders `0700`), and nothing else about them is
> protected any more.

## `filex encrypt` - make a folder an encrypted folder

The command-line twin of *Encrypt with E2EE…*
([encrypting a folder you already have](E2E-ENCRYPTION.md#encrypting-a-folder-you-already-have)):
the same key file, the same file formats, a recovery key shown once. Everything
is encrypted **on this machine**; the server only ever receives ciphertext and
the key file. A folder it encrypts opens in the web app with the password, and
`filex decrypt` opens it offline.

```bash
filex encrypt ./Kasa                                 # → ./Kasa-encrypted/, to upload
filex encrypt ./Kasa --level 2 -o ./Kasa-up          # names encrypted too
filex encrypt docs://Kasa                            # on the server, where it is
filex encrypt docs://Kasa --level 2 --keep-versions
pass show kasa | filex encrypt docs://Kasa --password-stdin --recovery-key-file ./kasa.key
```

**A folder on this machine** is read and left as it is. The encrypted folder is
written next to it, `<folder>-encrypted` (or `-o`), with its key file
`.filex-e2e.json` at the root. Upload it - the web app, or
`filex client upload -r ./Kasa-encrypted docs://` - and it is an encrypted
folder there. It is written readable by you only (`0600`, folders `0700`): at
level 1 the names in it are the plaintext ones. Symbolic links are not followed (they are skipped, with a
warning); a folder that is already encrypted, or holds one, is refused, as in
the browser. Without a server there is no escrow key to seal to; pass the
installation's with `--escrow-public-key` (base64, or `@file`) for the same
folder the browser would make, or let the folder's owner add the slot later
([offering a slot](E2E-ENCRYPTION.md#offering-an-existing-folder-an-escrow-slot)).

**A folder on a server** (`adapter://path`) is encrypted where it is, in the
order the browser follows: no encrypted folder inside it, then the server's
[encryption policy](E2E-ENCRYPTION.md#who-may-encrypt) (where it does not let
this account encrypt the folder, or wants an administrator's approval first,
the command says so and stops before any password is asked), then - when the
server has [key escrow](E2E-ENCRYPTION.md#key-escrow-optional-operator-recovery) -
a notice that its operator holds a second key, then the password, then the key
file (with the conversion under way, `req: ["conv"]`), then the recovery key,
then every file. Each file is downloaded, encrypted as it arrives (the
plaintext never touches this disk; the ciphertext waits in a temporary file),
and sent back over itself as a conversion write: only if it is still the file
that was listed (`expect`), and with no plaintext version kept
(`e2e_convert`; for the folder's owner or an administrator - anyone else's
write keeps a version, as for any overwrite). At `--level 2` the names are encrypted after the contents. At
the end the key file drops `conv` and the server removes what it held from
before - thumbnails and search text always, older versions and trash entries
unless `--keep-versions` / `--keep-trash` (only the folder's owner or an
administrator can; anyone else gets a warning, and the folder is encrypted all
the same). The connection is the one `filex client` uses: `--url` / `--token`,
`FILEX_URL` / `FILEX_TOKEN`, or the session `filex client login` saved.

**Files over 200 MB** are written in the streamed format (STREAM, header
`0x02`), exactly as the browser writes them; memory never holds more than one
file up to 200 MB.

**Stopped half-way, it continues.** Ctrl-C, a dropped connection, a file that
changed meanwhile: run the same command again. It asks for the folder password
(or, with `--recovery-key`, the recovery key) and does only what is left - a
file already encrypted is left alone, on the server as in the browser. A local
run keeps what it wrote in `<out>.partial` (its key file first, so the same
password continues it) and renames it into place when it is whole. A server
folder whose conversion the **browser** started is continued the same way, and
one already encrypted is "nothing to do".

**The password is never an argument.** A new folder's password is asked twice
without echo (at least 8 characters, the web dialog's rule); `--password-stdin`
reads it as one line. Before the password comes the web dialog's warning: lose
both the password and the recovery key, and the files are gone. The **recovery
key** is shown once, as soon as the key file exists, and the command waits for
`yes` before it goes on (on a terminal); `--recovery-key-file` writes it to a
new file (`0600`, never overwritten) instead.

| Flag | What it does |
|---|---|
| `--level` | `1` contents only (the default; opens in filex 0.31 and later), `2` contents and names (0.48 and later) |
| `-o`, `--output` | local folder only: where to write (default `<folder>-encrypted`); must not exist |
| `--password-stdin` | read the password (or, continuing, the recovery key) as one line from stdin |
| `--recovery-key` | continuing a stopped run: unlock it with the recovery key |
| `--recovery-key-file` | write the new recovery key to this file instead of showing it |
| `--escrow-public-key` | local folder only: an escrow public key to seal the folder key to |
| `--keep-versions`, `--keep-trash` | server folder only: keep the older versions / trash entries |
| `--url`, `--token` | server folder only: as for `filex client` |
| `-q`, `--quiet` | print only warnings and the summary |

> ⚠ The folder name itself is never encrypted, at either level: an encrypted
> folder's own name is public, in the browser too.

## `filex vault` - a vault on a server

A **vault** is the third level of [end-to-end encryption](E2E-ENCRYPTION.md): a
folder whose files and subfolders the server never sees - only packs of one
size and an encrypted index ([format](E2E-VAULT-FORMAT.md)). It is made in the
web app or the desktop app. From the terminal:

```bash
filex vault mount docs://Kasa                   # Windows: the first free drive letter
filex vault mount docs://Kasa Z:
filex vault mount docs://Kasa ~/Kasa            # macOS; Linux with davfs2
filex vault mount docs://Kasa --no-os-mount     # only print the address
filex vault prune docs://Kasa                   # delete what it no longer needs
pass show kasa | filex vault mount docs://Kasa --password-stdin
```

Both unlock the vault with its password (asked on the terminal without echo,
or one line with `--password-stdin`) or `--recovery-key`, and use the
connection `filex client` uses. Everything is decrypted and encrypted on this
machine.

### `filex vault mount`

The vault is served from a **WebDAV server on this machine** - `127.0.0.1`, a
random port and a random 128-bit address; the server refuses a request for any
other host name - and the command asks the system to
mount it: `net use` on Windows, `mount_webdav` on macOS (at the folder you
name, or `~/filex-vaults/<vault>`), GNOME's `gio mount` on Linux, or davfs2 at
the folder you name (davfs2 needs root, or a `user` line for the address in
`/etc/fstab`). When none of that works it prints the address for a WebDAV
client. No FUSE, nothing to install.

- **On macOS and Linux the server also asks for a user name and a password**,
  random and made for this one mount: the other accounts of the computer can see
  the address of a mounted drive, and the address alone opens nothing. The
  command gives them to the system itself; you never type them. When you connect
  a WebDAV client yourself (`--no-os-mount`, or a system that could not mount),
  the command names a file that holds them, a line each; only your account can
  read it, and it is deleted when the command ends. On Windows the address stays
  the only key: Windows' WebDAV client does not send a password to a server
  without https unless an administrator changes a setting.
- **"Open with filex" does not open a document from the mount.** The desktop app
  would put a working copy of it on the server, unencrypted. It says so and
  sends nothing; open the document in a program on this computer, or open the
  vault in the filex window. Files you upload yourself are not held back.
- **Reading takes no lock.** Files are read in byte ranges and kept as
  decrypted 1 MiB chunks in a small cache (`--cache-chunks`). While the mount
  does not write, it follows what others commit (it asks the server every 30
  seconds).
- **The first change takes the vault's write lock** - not the mount: mounting
  to look never stops anybody else from writing. When somebody else holds the
  lock, the change fails with "access denied" and the command says who; a
  program that opens a file for writing is refused at once. The
  lock goes back after your idle time (the setting in the web app, 3 minutes
  unless you changed it); the next change takes it again if it is free.
- ⚠ **Saved is not committed here.** The system writes file by file and waits
  for each, so the mount answers once a file's bytes are in its spool and
  commits them to the vault within 5 seconds of the last write (changes made
  within 2 seconds of each other share a commit). A crash in that window loses
  those writes, as a disk's write cache would. The spool is a temporary folder
  (`--spool-dir`); each file in it is encrypted with a key that only the
  running command holds.
- **15 minutes with nothing done through the mount**: it commits what is
  pending, gives the lock back, unmounts, drops the keys and exits. Ctrl-C does
  the same at once.
- **Lost lock.** When the server ends the lock (your idle time, the owner broke
  it, the connection was gone for 45 seconds), what was not committed yet is
  listed on the terminal and kept on this computer (below); the mount shows the
  last committed state.
- **When the server refuses what was saved** (no room, no permission, a storage
  made read-only), a notification on your desktop says so, the terminal says why,
  and every further change is refused with that reason, so the next save fails in
  the program. GNOME's `gio` mount is the exception: a program there is told that
  every save went well, so go by the notification. On Linux it needs `notify-send`
  (libnotify); without it only the terminal says it. The mount tries
  again every 30 seconds and takes changes again once it is stored. When the
  server says beforehand that there is not enough room, nothing is uploaded;
  what a refused save did upload is deleted again.
- **What never reaches the vault is kept**, encrypted, in
  `~/.filex/unsaved/<time> <vault> …`. It is a small vault of its own with the
  same password: `filex decrypt "<that folder>"` opens it. A file still being
  written when the mount stopped is only named. The command then ends with an
  error instead of "Saved, locked and unmounted."
- `.DS_Store`, `._*`, `Thumbs.db` and `desktop.ini` are kept in the mount's
  memory and never written to the vault.
- A damaged newest state, or a vault written by a newer filex, is mounted
  read-only, and the command says why.

> ⚠ **Windows.** The mount needs Windows' own WebDAV client, the WebClient
> service; the command warns when it is disabled (`sc config WebClient start=
> demand`, then `net start WebClient`, as administrator; on Windows Server,
> install the WebDAV Redirector feature). By default that client refuses to
> open files over 50 MB (`FileSizeLimitInBytes`); the command warns and prints
> the `reg add` that raises it to 4 GB, the most Windows allows. Larger files
> cannot be opened through a Windows WebDAV drive at all - use `filex decrypt`
> for them.

| Flag | What it does |
|---|---|
| `--read-only` | never write: the write lock is never taken |
| `--cache-chunks` | how many decrypted 1 MiB chunks to keep in memory (default 32) |
| `--spool-dir` | where written files wait for their commit (default: the system temp folder) |
| `--no-os-mount` | do not ask the system to mount it: print the address, and on macOS and Linux the file with the login |
| `--debug` | log every WebDAV request |
| `--recovery-key`, `--password-stdin`, `--url`, `--token` | as for `filex decrypt` |

### `filex vault prune`

Takes the write lock and runs a full
[collection](E2E-VAULT-FORMAT.md#garbage-collection): the index files of
generations nobody needs any more, the packs only those generations used, and
packs no generation ever used (an interrupted upload, a lost lock). The three
newest generations, and every generation replaced less than 15 minutes ago, are
kept for readers still working on them. Then, when more than half of the
vault's packs is dead space and the live bytes of the emptiest packs fit in
fewer packs, it copies them into new packs - nothing is encrypted again - and
commits a generation that points there; the old packs go at a later prune.
Writers already do a smaller pass after every commit; `prune` is the full one.
Deletions are for good: no trash, no version. When somebody else holds the
lock, it says who and stops.

## JSON output

Every command accepts `--json` and then prints the server's raw JSON response
(or a small result object for local operations like `download`) - ideal for
`jq` pipelines:

```bash
filex client ls docs://reports --json | jq -r '.files[].basename'
filex client share docs://x.pdf --json | jq -r '.share.url'
```

`filex mount --json` and `filex coedit watch --json` print an object per line as
things happen; `filex mount status --json` and `filex coedit status --json` print
one answer.

## Errors & exit codes

Errors go to **stderr** and the process exits **1**. A `401` appends a hint:

```
filex: HTTP 401: unauthorized - token missing/expired; run `filex client login`
```

What follows the status is the server's sentence (`message`, since 0.54), in
the account's language, else the `Accept-Language` it was sent with -
`HTTP 403: This storage is read-only.` rather than the code it used to print
(`HTTP 403: permission_denied`). A failed operation prints the operation's
`error_text` the same way. The codes and the rules:
[API-ERRORS.md](API-ERRORS.md).

A single `filex sync run` exits **1** when a pair, or a file of one, could not
be synced; the other pairs ran. (Up to 0.76.3 it exited 0, and only its output
said so.) `filex sync run` has two statuses of its own, for a supervisor that acts on
*why* it stopped ([Folder sync](SYNC.md#troubleshooting)):

| Status | Meaning |
|---|---|
| `3` | The server refused the token (HTTP 401): sign in again rather than retry. |
| `4` | At least one pair was skipped because another filex on this computer is syncing it; the other pairs ran. `--watch` never exits with it - it waits and takes the pair over. |

With `--json` it writes [an event per line](SYNC.md#the-event-stream---json)
instead of its plain lines, and the error it stops with is the last of them (a
`fatal` event, its `params.exit` the status above) rather than a line on
stderr. `--lang` / `$FILEX_LANG` sets the language of the events' messages.

`filex decrypt` (and `filex vault`, and for a wrong password `filex mount` and
`filex coedit`) has three, so a script can tell a typo from
a broken folder ([above](#filex-decrypt---an-encrypted-folder-offline)):

| Status | Meaning |
|---|---|
| `5` | Wrong password or recovery key. Nothing was written. |
| `6` | A damaged file or name (or a key file that is not one). Nothing was written. |
| `7` | The folder or `.fxe` needs a newer filex (an unknown required feature, or a format version this build does not know). |

`filex encrypt` uses the same numbers where they mean the same
([above](#filex-encrypt---make-a-folder-an-encrypted-folder)):

| Status | Meaning |
|---|---|
| `5` | Continuing a stopped run: wrong password or recovery key. Nothing was written. |
| `6` | Some files (or names) are not encrypted yet - changed meanwhile, not writable, or the run was stopped. What is done stays done; run the same command again. |
| `7` | The folder needs a newer filex. |
