# App plugins - wire contract

> The exact HTTP routes, JSON shapes and frontend conventions the explorer,
> the admin panel and the public shell are built against. Operators read
> [APP-PLUGINS.md](APP-PLUGINS.md); plugin authors read
> [PLUGIN-KIT.md](PLUGIN-KIT.md); this page is the reference both link to.
> The Go shapes live in `backend/pkg/pluginkit/wire/wire.go` and are the
> source of truth. A shape an app sends that a newer one replaces stays
> accepted through its
> [compatibility window](PLUGIN-KIT.md#compatibility-window).

## Vocabulary

- **App plugin** (admin UI: "Apps"): a WebAssembly module + `filex-app.json`
  manifest, run inside filex by wazero. Not a storage plugin.
- **Action**: a row the plugin adds to the file menu; running one is an **ops
  job** (`kind: plugin-action`).
- **Wake-up** (`tick`): an app holding the `schedule` permission is called
  once an hour and answers with the work it wants run and WHEN; the host runs
  each answer at its own minute, as an ordinary `plugin-action` job.
- **View**: a declarative screen (`Surface`) the plugin returns and filex draws
  with its own components. Placement `modal` (opened by an action), `page` (a
  full page in a new tab), `inspector` (a section in the details panel), `home`
  (a row under "Apps": the explorer's navigation panel, and the admin menu).
- **Public route** (0.60): an address family an app answers for visitors
  with no account, at the hosts and prefixes the administrator gives it in
  the app's setup ([Public routes](#public-routes-060)).
- **Setup** (0.60): an app with a `setup` block or routes is set up by an
  administrator before it runs ([Setting an app up](#setting-an-app-up-060)).
- **Public page**: a screen an outside participant reaches without an account.
  Since v3 it is a **real share**, at `/s/<token>`: the plugin declares the page
  in its manifest and opens the link with `share_create`, and the token, PIN,
  expiry, visit ceiling and revoke belong to the share machine rather than to
  the plugin. `/p/*` is retired and answers a 301
  ([BACKEND.md](BACKEND.md#retired-p-and-apip)).

## Capabilities flag

`GET /api/files/capabilities` → `"app_plugins": {"enabled": true|false}`.
When false the explorer makes no plugin calls at all.

## User surface (`/api/files/plugins/*`, authenticated, confinement + ACL apply)

### `GET /api/files/plugins/actions`
What applies to the caller. Cached client-side for 5 min.
```json
{
  "actions": [
    {"plugin": "sign", "id": "sign", "key": "plugin:sign/sign",
     "label": {"en": "Sign…", "tr": "İmzala…"}, "icon": "sign",
     "applies": {"kind": "file", "ext": ["pdf"], "mime": [], "multi": false, "min": 0, "max": 0,
                 "state": ["pending"], "no_state": []},
     "view": "sign-wizard", "view_placement": "page", "confirm": null, "min_role": "editor", "danger": false,
     "output_mode": "sibling", "read_only_ok": false}
  ],
  "views": [
    {"plugin": "sign", "id": "sign-status", "placement": "inspector",
     "label": {"en": "Signatures"}, "applies": {"kind": "file", "ext": ["pdf"]}},
    {"plugin": "sign", "id": "envelopes", "placement": "home", "label": {"en": "Signatures"}, "icon": "sign"}
  ]
}
```
`applies` is the manifest rule merged with the admin override. The client
mirrors `Matches` (kind/ext/mime/multi/min/max/state/no_state) to decide
which rows to show; the server re-checks on every run.

**`read_only_ok` (0.54).** Whether the menu offers the action on a file of a
read-only storage: `false` when a click there would be refused (its output
writes beside the file - `sibling`, `version`, or `applies.writable` - and
it does not open a screen that asks where else to put the result), `true`
otherwise. It is the run's own rule (`wasmplugin.OffersOnReadOnly`, applied
by `run` to a menu click), sent on every row so the explorer shows exactly
what a click may do instead of working it out from `output_mode` and
`output_elsewhere`. Before 0.54 the explorer offered every "elsewhere"
action there, including one with no screen, which `run` then refused with
`409 read_only`.

**Open rules (0.50).** `"open_rules": {"drawio": {"order": ["builtin"], "off":
["app:zeta/viewer"]}}`, by kind (a file name's extension, lower-case, no dot):
the administrator's order for the handlers that open the kind
([Default apps](#default-apps-050)). The client applies it to the `viewer`
views that match a file and filex's own viewer (`builtin`), exactly as the
server does: the handlers the rule names first, in its order; the ones it
switches off left out; the rest after, in the default order (the views in
this list's order, then `builtin`). Absent when no kind has a rule.

**App user permissions (0.49.0).** An action or a view whose manifest entry
`requires` one of the app's `user_permissions` carries it as `"requires":
"app.<app>.<id>"`, and is **absent** from this answer for a caller who does
not hold it - decided per caller by `perm.Result.AppAllowed`: an
administrator, else the person's exception, else their custom role
(`settings.apps`), else the built-in role's decision
(`permissions.app_defaults`), else the manifest's `default`
([PERMISSIONS.md → App permissions](PERMISSIONS.md#app-permissions)). The same
question is asked again by `run`, the view `GET` and every `…/event` (so a job
a surface queues), and the interface's `save` and `call`; a refusal is

```json
{"error": "permission_denied", "permission": "app.sign.request",
 "source": {"kind": "rule", "rule_id": 3, "rule_name": "Contractor"},
 "message": "You do not have the “Request signatures” permission of e-Signature."}
```

before the module is called. A manifest names them as
`"user_permissions": [{"id", "label", "description"?, "default": "viewer" |
"user" | "admin"}]` (default `user`) and `"requires": "<id>"` on an action or
a view; an unknown id, a dotted id, a duplicate, another default or a label
missing a declared language is refused at install (`manifest_invalid`). filex
before 0.49.0 refuses both fields as unknown.

The module is told the answer too: `action_run`'s `actor`, and the `context.actor`
of a view event and of a `ui_call`, carry `"permissions": ["request"]` - the
ids (not the keys) of the app's `user_permissions` that person holds, each
decided by the same question the door asks (`handlers.appPermHeld`; an
administrator holds every one). Absent when the person holds none, on a
public page's `page_event` (no actor) and on work nobody started (a
wake-up's job). It is what the app uses to leave out a hint to an action the
reader cannot run; the doors above still decide.

**Engine-gated extensions (v3.1).** A manifest rule may add
`"engine_ext": {"office": ["docx", "odt", …]}` to a non-empty
`ext`/`mime` list: those extensions apply only while that engine is
installed AND granted to the app (the office engine: while it runs - an
app's engine or a connected ONLYOFFICE Document Server; `libreoffice`, its
name before 0.50, is accepted as the same key). The host folds them into `ext` before this
listing and before the run check (`wasmplugin.withEngineExt`), so the rule a
client receives never carries `engine_ext`. An empty `ext`/`mime` list means
"any file" and cannot be added to - the manifest is refused.

**What a missing engine would add (v0.43, administrators only).** The owner's
rule for anything that depends on how the server is set up: *disabled with the
reason for an administrator, not shown to anybody else*. So for an
administrator a row carries `gated: [{"ext": ["heic"], "needs":
{"kind": "engine", "id": "imagemagick", "name": "ImageMagick"}}]` - the
extensions the rule would ALSO take once that engine (granted to the app, not
installed) is there, the admin's override honoured. The explorer draws the
action on such a file as a greyed row whose tooltip says what is missing
("ImageMagick is not installed on this server - install it and restart
filex."); everybody else gets no `gated` and sees no row. `needs.kind` is
`engine` for a program to install and, since 0.50, `office` for the office
engine - since 0.57 the Office editor app to install or a document server to
connect, no restart either way (`{"kind": "office", "id":
"office", "name": "ONLYOFFICE"}`, "Office documents need ONLYOFFICE, which is
not connected to this server - connect it under Office and previews."); a
client shows a generic sentence for a kind it does not know.
The run check never accepts a gated extension.

**A flow that ends in a write (v0.43).** `applies.writable: true` (needs
`files:write`) says the action can only be completed where its file can be
written although its own output is `none` - "Request signatures" writes
nothing now, the signed document at the end. It is not offered on a
read-only storage and `run` answers `409 read_only` there, exactly as for an
action whose output writes; it also needs editor, like a write.

**A result that may go elsewhere (v0.43).** A manifest action may declare
`"output": {"mode": "sibling", "elsewhere": true}`: where the source's
storage is read-only, the action is still offered (the row carries
`output_elsewhere: true`) and its screen asks the person WHERE the result
should go - a `file-chooser` with `kind: "dir"`, starting at
`context.home` - then answers the job with `output: {"mode": "folder",
"dir": "<storage>://<folder>"}`. See *Per-job output* below for the checks.
Only an action that HAS such a screen (`view`) is offered and opened there
(`read_only_ok: true`); one that would write straight beside its file is
not.

**Personal state keys (v0.43).** A key an app writes as `<key>@<user id>`
(`wire.PersonalState(key, id)`) belongs to that one person: their listings
show it as `<plugin>:<key>@me`, nobody else's show it at all, and a rule names
it `"state": ["todo@me"]`. The signing app keeps `todo@<id>` for each signer
with an account who has something to sign now, so "Sign / Fill" is offered to
those people only. The run check reads the keys the same way, so the server
stays the authority; a key written as `…@me` is refused (`state_set`), and a
rule naming one person's number is refused at install.

**State-aware rows (v2).** `applies.state` lists state keys THIS plugin must
have set on the file (`state_set`; any one of them), `applies.no_state` keys
it must not have. Listings carry the keys as `app_state: ["sign:pending"]`
(`<plugin>:<key>`, see below), so the client matches `state` against the
row's keys prefixed with the row's plugin name. A signing app offers
"Sign / Fill" only where `pending` is set and "Request signatures" only
where it is not - both in the same right-click menu, next to the built-in
actions.

**Hidden actions.** An action with `hidden: true` is never listed here and
`run` answers `404` for it; it exists only as the second half of a flow a
surface starts (`{job: {action_id}}`) or a public page queues.

**`view_placement`** says how the action's `view` opens: `modal` (dialog
over the explorer) or `page` (full page in a new tab -
`{base}apps/{plugin}/{view}?path=…`, drawn by the same surface renderer
without the dialog's inner scroll). Views placed `page` are not repeated in
`views[]`.

⚠ `{base}` is the prefix the SPA was served from (`/admin/`, `/drive/`), not
the site root: only those prefixes fall back to index.html (`routes.go` →
`wireStatic`), so a bare `/apps/…` is a 404. See *Frontend needs (v2)* §1.

**Listing fields (v2).** Every file row of `GET /api/files/manager` (index,
search) and of the meta lists (recent/starred/tag) may carry:
- `locked: true` + `lock: {plugin, reason?, reason_text?, until?}` - an app
  holds the file read-only (see *File locks*); the row's `perm` is capped to
  `viewer` for everyone, administrators included. `reason_text` is the reason
  in every language the app wrote it in (a manifest message); show the
  reader's, `reason` is the plain (English) fallback.
- `app_state: ["<plugin>:<key>", …]` - the state keys apps keep on the file
  (≤ 32 per file; values never travel).

### `POST /api/files/plugins/actions/{plugin}/{action}/run`
```json
{"paths": ["docs://reports/nda.pdf"], "params": {"quality": 85}}
```
`paths` are adapter-qualified (`<storage name>://<rel>`, the explorer's own
form) and must all name ONE storage; the older `{"storage_id": 3, "paths":
["reports/nda.pdf"]}` spelling is accepted too. Checks: storage ownership,
ACL ≥ viewer on each path (≥ editor when the action's output mode writes;
`min_role` raises it further), read-only storage refuses writing actions,
E2E-encrypted files refused (in an encrypted folder or a vault, or a single
`.fxe`; 0.55 adds the `.fxe`), `applies` re-checked against the real files
(state keys included). A file locked by THIS plugin passes the ACL check at
the level the caller would have without the lock - the app that froze the
document is the one that must still write the signature into it.
Answers:
- `202 {"op": {…ops row…}, "job_id": "…"}` - queued.
- `200 {"surface": {…}}` - the action declares a `view` and no `params` were
  sent; open the surface first. The surface's `submit` comes back through
  the view event route, which queues when the answer carries `job`.
- `400` bad body / mixed adapters, `403 permission_denied | encrypted`
  (`permission_denied` also when the action `requires` an app user permission
  the caller does not hold - above), `404 not_found`, `409 read_only`,
  `422 not_applicable`.
- `404 not_found` also for a path inside filex's own folders (0.54): the
  trash, the version history, the thumbnail cache and the drafts area (except
  the caller's own draft) are never an app's input, on this route, a view's
  `GET` and events, an interface's `save` and `call` - the answer every
  by-path door gives a sealed path, whatever the caller's ACL.

### `GET /api/files/plugins/views/{plugin}/{view}?path=docs://x.pdf`
Initial surface (event `open`). `POST …/event`:
```json
{"paths": ["docs://x.pdf"], "state": {…echoed state…}, "event": "submit", "action_id": "next", "data": {"values": {…}}}
```
Footer buttons post `event: "submit"` when the button is `primary`, else
`"action"`, with `action_id` = the button id. → `200 {"surface": {…}}` or,
when the surface carries `job`, the handler enqueues it with the same checks
as `run` and answers `202 {"op": …, "job_id"}`. Views may read the named
files but never write; `state_set` is refused outside a job.

**The host judges the answers (0.54).** Before a `submit` or an `action` is
handed to the app, the host redraws the screen the values came from (one
`change` call) and judges them against its own declarations - on this route
and on a public page's events, the anonymous visitor's included:

- a `form` field by its `type`: `int` a whole number inside `min`..`max`,
  `bool` yes or no, `select` one of its `options` (each of them for
  `multi`), every other type text. A plugin's own `default` passes as it
  spelt it (`"5"` for an int, `"true"` for a bool);
- a `pin-input` of exactly its `length` (4..8, 6 when none; the host writes
  the clamped `length` onto the node before the screen leaves, so the box the
  browser draws is the one judged), no spaces;
- a `pdf-fields` node in `fill` mode: a tick is a bool, a date `YYYY-MM-DD`,
  everything else text, and a `text` box obeys its `rule` (the host
  normalises every rule on the way out). Only the signer's own boxes reach
  the app - a box of another signer, or one the screen never drew, is
  dropped like a hidden field's value - and each carries the node's own
  `label` and `rule`, never the ones the browser sent back.

An unanswered value always fits here (`required` / `required_when` decide
that). A value that does not fit refuses the event: `422 {"error":
"invalid", "message": "<the reader's language>", "fields": [keys], "invalid":
{key: "<why, in the reader's language>"}, "reasons": [{key, reason, limit?}]}`
(a `pdf-fields` box is keyed `<node id>.<box id>`); an empty required field
is `422 {"error": "required", "message", "fields"}`. And while a person
edits, the answer to every `change` carries the same verdict on the screen
(`errors[key]`, the reader's language) wherever the app has not said
something there itself.

⚠⚠ A primary button arrives as `submit`, every other one as `action` - the
same in the full page, the dialog and an embedded explorer's popup. A plugin
that listens for one event only has a dead button the day the button changes
weight: the signing app's "Convert to PDF" was primary and listened for
`action`, so a click redrew the same screen (fixed in filex-sign 0.1.1). Ask
for the button id on both events.

**`?lang=` - the language on the screen (0.45.2).** The explorer names the
language it is drawn in on every app call (`…/run`, the view `GET`, every
`…/event`, and the ops list it polls), and the app is told THAT language
(`context.locale`, and the job's `locale`), before the account's and before
Accept-Language. An embedded explorer draws the language its host page chose
(`config.locale`) whatever the account says; an app that picks its plain
strings by `context.locale` answered a Turkish popup in English
("Identity"). Without `?lang=`, or with a language the server does not speak,
nothing changes: the account's language, then Accept-Language. A field whose
label, help or placeholder is a `{lang: …}` map (wire.Field `I18n`, an
option's `LabelI18n`) is drawn in the screen's own language whatever the app
was told.

**`paths` on every event (#64).** A screen opened on a selection
names the WHOLE selection on every event - `change`, `action` and `submit`,
not only the opening `run` - and the event's `context.inputs` are built from
it. The explorer sends `paths` beside the older single-row `path`; when both
come, `paths` wins, and `path` alone (an older client, a deep link) still
means that one file. Each path is judged again for the person asking (viewer
ACL, an encrypted folder's file or a `.fxe` → `403 encrypted` naming the path,
before the plugin is asked);
a submit that queues a job re-checks the action's `applies` on every file
(`422 not_applicable`). At most 500 paths, as for `run` (`400
too_many_paths`; up to 0.54 the code was the phrase `too many paths`). Up to 0.44.2 the explorer echoed only `path`, so from the second
event on a multi-file screen was answered about its first file and its job
ran on that file alone.

**v3.1:** `?section=<id>` on the opening `GET` hands the plugin
`data.section` (a home page's menu - see *Placements*), and every view
event's `context.actor` carries `ip`: the address the person's request
came from, read the way a public page's `data.page.visitor_ip` is (and,
since 0.49.0, `permissions` - see *App user permissions* above). ⚠ It is
personal data. The signing app prints it under a signature only when the
requester chose that line, and only after the signer has seen it on the
step where they approve what will be printed.

**v3.1:** every file reference a view, a job or a page is handed carries
`read_only: true` when its storage takes no writes. The host refuses a job
that WRITES on such a storage (`409 read_only`), but a flow can end in a write
that its first job does not make - a signing request writes nothing until the
last signer answers - so an app whose flow ends in a write reads this and
refuses at its first screen and in its first job, before anything is frozen or
anybody is told.

**Per-job output (v2).** `job` may carry `output: {mode, name}` - the
surface's "same file as a new version / new file beside it / custom name"
choice - which replaces the action's manifest output for that one job.
`mode` is `sibling | version | none | folder` (anything else → `400`); `name` takes
the manifest pattern (`{stem}`, `{ext}`, `{name}`) or a literal.

**v0.43 - `folder`:** `output: {"mode": "folder", "dir": "depo://reports"}`
writes the result as a new file into the folder the person chose - only for
an action whose manifest output says `elsewhere: true` (else `400
folder_not_offered`), and never from a public page. The folder is judged as
any write there: an adapter-qualified folder (`400`), a storage that exists,
is enabled and is the caller's (`404`), that is not read-only (`409
read_only`), a folder that exists (`404`), the caller at least **editor** on
it (`403 permission_denied`), and no lock or filex-own folder in the way
(writegate: `403`/`423`). The source then only has to be readable. The job's
output is reported adapter-qualified on ITS storage (`reports://x-upper.txt`),
and the file is judged by writegate again when it is written; a storage made
read-only in between refuses it. `context.home` on a view is the default
folder: the root of the first storage, in the administrator's order, the
person may write (enabled, not read-only, not a replica, their tenant, editor
at the root), empty when there is none. The ACL
level required is computed from the EFFECTIVE mode, so a surface cannot turn
a read-only action into a write for a viewer. The override rides in the job
params under `__output` and is stripped before the guest sees them; the
guest sees the effective `output` in `ActionRunInput.Output`.

### Ops rows
`GET /api/files/ops` rows for plugin jobs carry `kind: "plugin-action"`
(the queue's own field; there is no separate `op_type`), plus `plugin`,
`action`, `label` (the action label), `message` (the
last `job_progress` message, or the plugin's final message) and, once
committed, `outputs: [{"path": "docs://reports/nda-signed.pdf"}]` -
adapter-qualified so the tray can navigate. Progress rides on the existing
`bytes_done` / `bytes_total` (from `job_progress` done/total). Statuses:
`pending | running | ok | failed | cancelled`. New: `POST /api/files/ops/{id}/cancel`
→ `200 {"op"}`; `409 already finished`; `403` when the op is somebody else's
and the caller is not an administrator.

**Where a finished job sends its person (0.50).** A row whose job has
FINISHED (`ok`) may carry `open: {"path": "docs://reports/nda.pdf", "view":
"request"}` (or `action`, or neither): the job result's `surface.open`,
resolved to one of the job's own outputs, adapter-qualified. Never while the
job runs or after it failed, and never a file the job did not produce. Only
the screen that queued the job follows it - the app's full page goes there in
its own tab (a `page` screen on its address, anything else through the
explorer's deep link), and an explorer opens the screen on the file for a job
its own dialog queued, unless another dialog is open by then. An
administrator's list carries other people's rows, with their `open`; a client
does not follow those. See [PLUGIN-KIT.md](PLUGIN-KIT.md) → "A job that sends
its person on".

**The reader's language (0.45.2).** `label`, `message` and - for a job the app
itself failed (`error_code: "app"`) - `error` are said when the row is READ,
in the reader's language (`?lang=`, then the account's, then
Accept-Language): the job row keeps every language the app wrote (the action
label, the app's final message) instead of flattening them to the
submitter's at creation. A progress line (`job_progress`) is one string and
stays as it was sent. Rows written before 0.45.2 read as they were.

## The scheduled wake-up (`tick`) - v3

The one path on which plugin code runs with **nobody present**. It exists
because an app cannot close its own deadlines: a signing app's `opExpire`
runs only when somebody opens the status screen, so a request that lapses at
03:00 notifies nobody until a human happens to look.

### The shape

Host → guest, export `tick`, once an hour per app:

```json
{ "now": "2026-09-20T03:00:00Z",
  "window_start": "2026-09-20T03:00:00Z",
  "window_end": "2026-09-20T04:00:00Z",
  "max_items": 64, "max_paths": 16,
  "settings": {"…": "…"}, "engines": {"ffmpeg": true} }
```

Guest → host:

```json
{ "items": [
    { "key": "expire:7f3a",
      "due_at": "2026-09-20T03:00:00Z",
      "action_id": "expire",
      "paths": ["docs://reports/nda.pdf"],
      "params": {"reason": "lapsed"} } ],
  "note": {"en": "2 closing tonight"} }
```

`window_end` is the next hourly boundary. `due_at` **after** it is not
scheduled and is not an error (the next wake-up asks again); `due_at` in the
past runs at once. `key` is the app's own idempotency key - 1-64 characters
of `[A-Za-z0-9]` plus `_.:@-` - and the host keeps at most one item per
(app, key), so naming it again MOVES the item rather than adding another.
`paths` are adapter-qualified, exactly as `state_list` answers them, at least
one and all on one storage. `note` goes to the app's log ring.
⚠ Every path must be a file **this app keeps state on** - one a person's job
handed it earlier and the app recorded (the rows `state_list` returns). Any
other path refuses the item (the reason is on the wake-up row), and an item
whose state is gone by its due time is `skipped`, not run. The host's own
parameter names (`__output`, `__root`, `page_token_hash`, `share_id`) are
dropped from an item's `params`.

### Manifest

One permission, `schedule`, in the closed set like every other. It appears in
the install review with a plain-language label in both languages ("Wakes up
once an hour on its own and runs its own work at the minute it chooses, with
nobody present"), and `GET /api/admin/app-plugins` carries
**`"scheduled": true`** on the row so the list can mark it. An app without
the permission is never woken and `tick` is never called; an app WITH it that
exports no `tick` is **refused at install** (state `refused`) rather than
failing silently an hour later.

### What the call may touch

`tick` runs with a **read-only** scope - the same one a view gets, with no
storage, no actor and no inputs. Allowed: `settings_get`, `state_get`,
`state_list`, `users_lookup`, `notify_send`, `mail_send`, `http_request`
(each still gated by its own permission). ⚠ `state_list` is the one a tick
cannot do without - with no inputs there is nothing for `state_get` to key on -
so it answers the app's own rows in full, unnarrowed by anybody's ACL,
because there is nobody to narrow it by (see `state_list` below). Refused: `file_create` /
`file_write`, `state_set`, `file_lock` / `file_unlock`, `share_create`, the
`sign` family. The writing happens in the action the wake-up schedules, which
is a normal job with a writable scope.

### What the host does with the answer

Each accepted item becomes a row in `app_plugin_schedule` (migration 00050).
When it comes due the host mints an `app_plugin_jobs` row and submits a
`plugin-action` op, exactly as `POST …/run` does, with **`actor_id` null**
(SYSTEM). From there it is an ordinary job: the ops tray row, `plugin`,
`action`, `label`, `message`, `outputs`, progress and cancel are unchanged.

Timing: the scheduler sleeps until the next row is actually due (capped at
30 s so a row another process wrote is noticed), so an item due at 03:00:00
runs at 03:00:00 - never before it.

### Bounds

| | |
|---|---|
| Wake-up interval | 1 h, re-armed to the hour boundary (a restart at 03:37 does not move later wake-ups to :37) |
| First wake-up | 30 s after a load, so a restart rebuilds the schedule |
| Call budget | manifest `limits.call_timeout_s`, capped at **30 s** |
| Items per wake-up | 64; extras dropped and counted in the app's log |
| Files per item | 16, one storage, ≥ 1 |
| `params` | ≤ 16 KiB |
| Rows per pass | 100 |
| Retention | finished rows swept after 7 days |

### Failure, and why nothing loops

A `tick` that traps, times out or errors is logged, written onto the wake-up
row and **re-armed for the next hour**. An item that cannot be queued is
`failed` and is **never** retried - the next wake-up is the retry. An item
whose app is stopped, uninstalled, or whose action the administrator switched
off is `skipped` with the reason on the row. Statuses: `due → running →
queued | failed | skipped`.

### Two processes, and a restart

`status` is the lease. Claiming is one conditional UPDATE from `due` to
`running`, so of two filex processes on one database only the one whose
UPDATE matched a row runs it; `claimed_by` names the node. The schedule is
written when the wake-up ANSWERS, not when the work runs, so a process that
is down at 03:00 finds the row still `due` when it comes back and runs it
then - once, late rather than never.

⚠ A scheduled job has **no person behind it**, so no ACL is applied: it runs
with the app's own grants on the files the app named - and it may name only
files it keeps state on, i.e. files people handed it before. Granting
`schedule` is granting unattended execution on those files, not on every file
of the instance.

### Switches

`FILEX_APP_PLUGINS_DISABLED=1` leaves no registry at all, so nothing is armed
and nothing runs. **Demo mode** stops the scheduler from the inside as well:
no wake-up is armed, no pass looks at a row, and `tick` answers `refused`.

## Admin surface (`/api/admin/app-plugins`, supertenant admin, demo-refused)

⚠⚠ Install and upgrade (except `?dry_run=1`), `PATCH`, `POST …/rollback`,
`DELETE` and `PUT …/overrides` need an administrator **signed in to the
panel**: an API key gets `403 {"error": "session_required",
"request_endpoint": "/api/admin/plugin-requests"}`, whatever its scopes. A key
leaves an install request there instead - the shapes are in
[BACKEND.md → Admin: plugin requests](BACKEND.md#admin-plugin-requests), the
model in [APP-PLUGINS.md → Install requests](APP-PLUGINS.md#install-requests).
A request freezes the `wasm_sha256` (or `manifest_sha256`) and the
`permissions` ids of the dry run below, and approval installs with exactly
those as the pin and the grant.

### `GET /api/admin/app-plugins`
```json
{
  "runtime": {"enabled": true, "arch_ok": true, "disabled_reason": "", "requires_signature": false,
              "engines": {"ffmpeg": true, "imagemagick": true, "office": false, "ghostscript": true, "poppler": true, "rsvg": true},
              "filex_version": "0.47.0", "compat_enforced": true,
              "update_check": true, "updates_checked_at": "2026-09-26T03:00:00Z"},
  "plugins": [
    {"id": 1, "name": "sign", "version": "1.0.0", "label": {"en": "e-Signature", "tr": "e-İmza"},
     "enabled": true, "state": "running" | "disabled" | "refused" | "failed" | "setup", "state_error": "",
     "source": "upload" | "url" | "github" | "bundle", "source_url": "", "sha256": "…", "signed": false,
     "permissions": ["files:read", …], "actions": 2, "views": 2, "public_pages": 1,
     "scheduled": true, "kind": "app" | "language-pack", "languages": [],
     "manifest_url": "", "compat": {"requires": ">=0.47.0", "ok": true, "filex": "0.47.0"},
     "update_source": "github" | "url",
     "update": {"checked_at": "…", "status": "current" | "available" | "needs_approval" | "incompatible" | "check_failed",
                "version": "1.3.0", "ref": "v1.3.0", "added": ["mail:send"], "adds_module": false,
                "requires": ">=0.48.0", "refusal": {"error": "…", "…": "…"}, "notes": "…"},
     "previous": {"version": "1.1.0", "replaced_at": "…", "ui": true},
     "engine": true, "ui": {"sha256": "…", "files": 12, "bytes": 81920, "unpacked": 250000, "csp": [], "external": []},
     "created_at": "…", "updated_at": "…"}
  ]
}
```

`filex_version` is the filex app ranges are judged against; `compat_enforced`
is false on a development build (no range is checked). `runtime.said` (0.55)
is the tab's header in the reader's language, on their clock: `state`, and -
only when they apply - `arch`, `signature`, `dev_build` and `update_check`;
the server picks the lines and words them. `update.status:
"incompatible"` names the newest newer `version` this filex cannot run and
what it `requires`: the range it declares, or `">"` this filex when its
manifest carries a field (or a `manifest_version`) this filex does not know -
the check reads such a manifest leniently for its name, version and range
only (0.49.0; before, it answered `check_failed`), and install and upgrade
still refuse it. `compat` is absent
when the manifest declares no range; `ok: false` on an installed app is a
warning - it keeps running. `update_source` is absent for an app installed
from a file (nothing to check). `update` is what the last update check found
(absent before the first): `refusal` is an install refusal's body
(`error`, `message`, `reason`, `where`, …), and its `message` is said in the
reader's language each time the list is read (0.55; the English the check
stored is then `detail`); `notes` are the source's release notes for
`version` (a GitHub release's body as text - Markdown - up to 8 KiB). ⚠⚠ Nothing
updates itself since 0.48: the check only records what it found. A row
filex 0.47 wrote may still carry `status: "failed"` and `auto` (its
automatic update); nothing writes them any more. `previous` is the version
the last approval replaced, kept to go back to (`POST …/{id}/rollback`);
absent when none is kept. `engine` is false for an app without a module;
`ui` describes its own interface (absent without one). The lines the list
shows are the server's, in the reader's language (0.55): `update_said` (a
newer version that needs another filex, what an approval adds, an update
undone, a source that could not be read, or no source to check - absent
where the status word says it all), `compat.message` (an installed app
outside its range) and `previous.message` (on the reader's clock); a client
prints them and builds none of its own. The exact bytes:
`backend/internal/api/handlers/testdata/wire/app-plugin-update-check.json`.

### `POST /api/admin/app-plugins` - install
Three bodies:
1. multipart: `wasm` (file), `manifest` (file, filex-app.json), optional
   `ui` (the interface bundle, a zip - [An app's own interface](#an-apps-own-interface-v4)),
   optional `engine` (the office engine, a zip - [An app's office engine](#an-apps-office-engine-enginesoffice-057)),
   optional `signature` (hex/base64 ed25519 over the wasm's sha256 hex), plus
   a JSON field `grant` = `{"permissions": [...]}`.
2. JSON `{"github_repo": "BRF-Tech/filex-sign", "ref": "v1.0.0", "permissions": [...]}` -
   filex fetches `filex-app.json` from the repo at `ref` (default branch when
   empty), then `wasm.url` (`{tag}` expands to `ref`), verifies `wasm.sha256`.
3. JSON `{"url": "https://…/plugin.wasm", "manifest_url": "https://…/filex-app.json", "sha256": "…", "permissions": [...]}`.

A **language pack** takes each body without its module: no `wasm` part, no
`wasm.url` in the repository's manifest, an empty `url` (see *Language packs
(no module)* below). The manifest part is read up to 16 MiB and a larger one
is refused `413 too_large` rather than truncated.

`?dry_run=1` answers `200 {"manifest": {…}, "permissions": [{"id": "files:read", "label": "…", "reason": {"en": "…"}}], "wasm_sha256": "…", "wasm_bytes": N, "signed": bool, "kind": "app"|"language_pack", "manifest_sha256": "…", "languages": [{"code", "keys", "translated", "unknown", "total", "percent", "rtl"}], "compat": {"requires", "ok", "filex", "message"?}}` without installing - the wizard's permission-review step. `reason` is the manifest's `permission_reasons[id]` (may be absent). `compat` (absent without a range) with `ok: false` means the install will be refused `incompatible`, and its `message` is the review's sentence for it in the reader's language (0.55; the wizard prints it as it came). `engines_missing: [{"id", "name", "kind"?}]` lists the engines the manifest asks for that this server lacks; `kind: "office"` (0.50) marks the office engine, an app to install (the Office editor brings one) or a document server to connect rather than a program to install. `…/{id}/upgrade?dry_run=1` answers the same shape plus `"upgrade"` - the version it leaves, how the grant changes (`added` is what the administrator approves), and what else the version changes:

```json
"upgrade": {"from": "1.1.0", "added": ["public_pages"], "removed": ["mail:send"], "adds_module": false,
            "module_from": "5f1c…", "module_to": "a995…",
            "ui_from": "", "ui_to": "c0ff…",
            "ui_files": {"added": ["index.html", "app.js"], "removed": [], "changed": [],
                         "added_count": 2, "removed_count": 0, "changed_count": 0},
            "filex_from": ">=0.45.0", "filex_to": ">=0.48.0",
            "signed_from": true, "signed_to": false,
            "notes": "Signers can now be reminded."}
```

`module_*` / `ui_*` are the SHA-256 of the module and of the interface bundle
before and after (absent where there is none); `ui_files` compares the two
bundles file by file (by CRC-32 and size), each list cut at 200 names with
the counts whole (an upload's review only: see `from_manifest` below); `filex_*` are the ranges as the review reads them; `notes`
are the source's release notes (the `Review update` path), the release's
Markdown as text: the panel draws it through the explorer preview's Markdown
pipeline and the document sanitizer (`markdownToSafeHtml`), never as markup of
its own; a picture in them from another server waits behind a placeholder until
the administrator loads it. The exact bytes: `testdata/wire/app-plugin-upgrade-review.json`.

⚠ **A review from a source reads the manifest alone** (`github_repo`,
`manifest_url`, `{"from_source": true}`, a store link's review, a plugin
request; not an upload, which carries its files). The answer then has
`"from_manifest": true`: `wasm_sha256`, `ui.sha256` and `upgrade.module_to` /
`ui_to` are the SHA-256 the manifest pins, `wasm_bytes`, `ui.files`,
`ui.bytes`, `ui.unpacked` and a mirrored address's `bytes` are `0`, and there
is no `upgrade.ui_files`: the files are not downloaded for the review. The
install or upgrade that follows downloads them and refuses any that does not
hash to its pin (`sha256_mismatch`). Before, the review downloaded the whole
app, and the Office editor's (a 126 MB `ui.zip` and a 14 MB `engine.zip`)
answered 504 from a proxy.

**File types (0.50).** An install's dry run also answers `file_types` when
the app opens or draws kinds of file: one row per kind and capability,
`{"capability": "open"|"thumbnail", "ext": "jar", "mime": "application/java-archive",
"handler": {"id": "app:pkglist", "app": "pkglist", "version": "0.1.0", "label": {…}},
"current": [{"id": "builtin"}, …], "default": "first"|"last"}` - who handles the
kind now, in order, and where the app lands when nothing is chosen (the
kinds of a media type are the known extensions of that type). The install
takes the choices as `associations` (JSON field; a multipart form field of
that name holding the JSON list): `[{"capability", "ext", "handler", "place":
"first"|"last"|"off"}]`. They are written once the app runs, only for the
new app's own handlers; the answer carries `association_errors` (a list of
sentences, in the reader's language since 0.55: `server.error.place_*`) for
any that could not be. An upgrade's dry run answers
`file_types` for the kinds the new version ADDS and only those (absent when it
adds none), and the upgrade takes `associations` the same way: a choice for a
kind the installed version already handled is refused into
`association_errors` (*not a kind this version adds*) and its order is left
as it is. The wire shape: `testdata/wire/app-plugin-file-types.json`.

**Install requests.** `GET /api/admin/plugin-requests/{id}` answers, for a
pending app request, `request.file_types`: the same rows, worked out when it
is read (an upgrade request: the kinds it adds). `POST …/{id}/approve` takes
`{"associations": [...]}` (optional), places them as an install or an upgrade
does, answers `request.association_errors`, and writes them into the
`plugin_request.approve` audit row (`file_types`).

`permissions` (granted) must equal the manifest's set exactly → else
`400 {"error": "permissions_incomplete", "missing": [...]}`. Success `201` with
the row as in the list. Errors: `400 manifest_invalid`, `400 sha256_mismatch`,
`400 signature_required|signature_invalid`, `409 name_taken`, `409 describe_mismatch`,
`409 load_failed` (the module did not compile, start or answer `describe`),
`503 load_timeout` (it ran out of time doing so: a busy server, try again),
`409 incompatible` (the manifest's `filex` range leaves this filex out:
`{"error": "incompatible", "requires": ">=0.48.0", "filex": "0.47.0"}`).

Nothing an install starts updates itself (0.48): there is no per-app switch.

⚠ The server COMPILES the module before it answers - tens of seconds for a
large one (the 20 MB signing module: 23-33 s measured, 2026-09-21). The admin
page waits up to 180 s for an install or an upgrade (`INSTALL_TIMEOUT_MS`, not
the client's 30 s default), and the server finishes - or undoes - an install
or an upgrade whatever the client does: a closed tab cannot cut the compile
half-way or leave a row behind that no list shows and every later install
calls `name_taken`.

### `GET /api/admin/app-plugins/{id}`

An envelope: the app's own row - the list's shape - one level down, under
`plugin`, and everything about it beside that:

```json
{ "plugin": { "id": 7, "name": "sign", "version": "1.2.0",
              "label": {"en": "e-Signature", "tr": "e-İmza"}, "signed": true, "permissions": ["files:read", "…"] },
  "manifest": { "…": "…" },
  "granted": ["files:read", "…"],
  "permissions": [ {"id": "files:read", "label": "Reads the contents of the files it is opened or run on, and of the files it keeps records about",
                    "reason": {"en": "To read the document you sign or send.", "tr": "İmzaladığınız ya da gönderdiğiniz belgeyi okumak için."}} ],
  "settings": {"tsa_url": "…"}, "setting_fields": [ … ], "overrides": [ … ], "schedule": [ … ] }
```

⚠ `permissions` at the top is NOT the id list: it is the reviewed rows, the
install review's shape - `label` is filex's own words already rendered in the
caller's language, `reason` is the app's words in every language it wrote them
in. The ids are `granted` (and `plugin.permissions`). Every localised field
here - `label`, `description`, `reason` - is an object of languages, never a
string; read it in the viewer's language.

⚠ **Where filex has words of its own for the same thing** - a date box's
`order` / `separator` / `example` captions, a list's empty line, a progress
line - the order is: the app's text **for this reader**, then **filex's own
string**, and only then the app's other languages. An app that ships
en/tr/es/de/fr does not put English in front of a reader whose language filex
itself translates (v0.43.0; `pluginTextOr` in the client package). Where filex
has no words for it, the app's other language is shown, as before.

The exact bytes, written and checked by the server's own test, are in
`backend/internal/api/handlers/testdata/wire/app-plugin-detail.json`.

Also carries **`schedule`** - the app's rows from `app_plugin_schedule`,
soonest first, empty for an app that is not woken:

```json
"schedule": [
  {"plugin_id": 3, "key": "", "due_at": "2026-09-20T04:00:00Z", "status": "due",
   "attempts": 19, "error": "2 scheduled"},
  {"plugin_id": 3, "key": "expire:7f3a", "due_at": "2026-09-20T03:40:00Z",
   "action_id": "expire", "storage_id": 1, "status": "due", "attempts": 0}
]
```

The row with the empty `key` is the **wake-up itself**: `due_at` is when the
next one is, `error` is what the last one decided (the app's own note plus
"N scheduled, N beyond this window, N refused (why)"), `attempts` counts how
many times it has been woken, and `claimed_by` names the node that took it
while it was running. Every other row is one piece of work.
Row + `manifest` + `granted` + `overrides` + `settings` (secret values masked
as `"***"`) + `describe` (last answer).

### `PATCH …/{id}` `{"enabled": bool}` · `DELETE …/{id}` · `POST …/{id}/upgrade` · `POST …/{id}/rollback`
`PATCH` with `auto_update` answers `400 bad_request` ("automatic updates were
removed: every newer version waits for an administrator's approval").
`POST …/{id}/rollback` puts back the version the last approval replaced
(`previous` on the row) under the permissions it ran under - no new approval,
and the version it replaces becomes `previous` in its turn. `404 not_found`
when none is kept; `400 sha256_mismatch` when the kept files changed on disk
since (the running version stays). Audited `app_plugin.rollback`; an upgrade
is audited `app_plugin.upgrade` - both with the administrator, `from`, `to`,
the permissions added and dropped, and the interface's hashes when they
changed. Every approved change is also sent to every open explorer as the
realtime frame `{"type": "app.updated", "app": "…", "version": "…"}` (an
interface open on the old version offers to reload).

`POST …/{id}/upgrade`
(same bodies as install; a manifest that asks for permissions not yet granted
answers `409 {"error": "permissions_changed", "missing": [...]}` until the body
grants them). An upgrade may also take `{"from_source": true, "permissions":
[...]}`: the newer version the app's own source has, found and fetched
exactly as the update check does - `409 up_to_date` when there is nothing
newer, `409 incompatible` when the only newer version needs another filex,
`400 manifest_invalid` for an app installed from a file (no source).

### `POST /api/admin/app-plugins/updates/check`
Asks every app's source for a newer version now and records what it found -
it installs nothing (0.48: every newer version waits for an administrator).
Answers `200 {"report": {"checked_at", "checked": N, "updated": [] (always empty since 0.48),
"available": [names], "needs_approval": [names], "failed": [names]},
"runtime": {…}, "plugins": [...]}` - the list redrawn. One check runs at a
time: a second caller waits for the one in flight and gets its answer. `403
demo_refused` on a demo. The daily check (`FILEX_APP_PLUGIN_UPDATE_CHECK`)
runs the same code; the rules are in [APP-PLUGINS.md → Updates](APP-PLUGINS.md#updates).

### `GET/PUT …/{id}/settings`
`{"values": {"tsa_url": "https://…", "api_key": "***"}}`; a `"***"` value on PUT
leaves the secret unchanged; secret fields are sealed at rest.

Every value a PUT carries is judged against its manifest field first (0.54):
an `int` a whole number inside `min`..`max`, a `bool` `true` or `false`, a
`select` one of its `options` (a `multi` select comma-separated, each one
offered), and a `required` field (with no `show_when` / `required_when`) not
empty. The first value that does not fit refuses the whole save and nothing
is stored: `400 {"error": "setting_invalid", "field": "<key>", "reason":
"int" | "min" | "max" | "bool" | "option" | "required", "message": "<the
administrator's language>"}`. A field the PUT leaves out keeps what it held.

### `GET/PUT …/{id}/overrides`
`{"actions": [{"id": "sign", "enabled": true, "applies": {…} | null, "admin_only": false}]}`
`applies: null` = manifest default.

### `GET …/{id}/logs?after=N` → `{"lines": [{"seq": 12, "ts": "…", "level": "info", "msg": "…"}], "next": 13}`
Ring buffer of the last 500 lines (guest `log` + host warnings).

### `GET/PUT …/{id}/thumbnails` (0.50)
An app with a `thumbnails` block: its thumbnail limits.
`{"values": {"max_input_mb": 32, "timeout_s": 10, "memory_mb": 64, "concurrency": 2},
"stored": {…0 = the default…}, "defaults": {…}, "min": {…}, "max": {…},
"ext": ["jar"], "mime": []}`. PUT takes `{max_input_mb, timeout_s, memory_mb,
concurrency}` (each 0 = the default) and answers the same; a value outside
its range is `400 {"error": "out_of_range", "field": "timeout_s"}`. Ranges:
1 to `FILEX_APP_PLUGIN_MAX_INPUT_MB`, 1 to 60 s, 16 to 256 MB, 1 to 8. PUT
needs a signed-in administrator (`403 session_required` for an API key), is
refused on a demo, and is audited `app_plugin.thumbnail_limits` (before and
after). `404` for an app that draws no thumbnails.

### `GET/PUT …/{id}/share-links` (0.63)

"Run on share links" ([On share links](#on-share-links-063)):
`{"enabled": false, "viewers": ["player"]}` - whether the app's viewer opens
shared files on a share link's page, and the views that would (a `viewer`
with a `ui`, no `requires`). PUT takes `{"enabled": true}` and answers the
same. Off until an administrator turns it on; the manifest has no say. An
app with no such view is `409 {"error": "no_share_viewer"}`. PUT needs a
signed-in administrator (`403 session_required` for an API key), is refused
on a demo, and is audited `app_plugin.share_links` (before and after).
Turning it off ends at once every stream session the app holds on links.
Turning it on approves what the viewers open then (each viewer and the
kinds in its `applies.ext` / `applies.mime`): a later version whose viewers
open more - a new kind, a new viewer - is off on links (`enabled` false,
its link sessions ended) until an administrator turns it on again; one
that opens less stays on. Removing the app removes the setting first, and
a removal that cannot clear it removes nothing (an app installed again
under the name starts off).

### `GET …/{id}/extras`, `PUT` / `DELETE …/{id}/extras/<path>` (0.57)

The files an administrator added to the app (see [Files an administrator adds
to an app](#files-an-administrator-adds-to-an-app-extra)).

`GET` → `{"files": [{"path": "dictionaries/pl_PL/pl_PL.dic.txt", "kind":
"dictionaries", "size": 1234, "modified": "…"}], "bytes": 1234,
"max_file_bytes": 134217728, "max_bytes": 1073741824, "kinds":
["dictionaries"], "read": true}`. `read` is false for an app not granted
`ui:package-fetch`: nothing can be added to it.

`PUT …/extras/<path>`: the body, whole, is the file; `<path>` is under
`extra/` (`dictionaries/pl_PL/pl_PL.aff.txt`). Adds it or replaces it (written
beside its place and renamed into it once whole) and answers the file with its
`sha256`. Refusals: `400 extra_path` (not a path of a kind filex takes; the
answer lists `kinds`), `409 extras_unused` (the app does not read added files),
`413 too_large`, `422 extra_not_text`, `507 extras_full` (the app's ceiling).

`DELETE …/extras/<path>` → `204`; `404 not_found` when it is not there.

`GET …/extras-catalog/{kind}` → `{"kind": "dictionaries", "items": [{"id":
"pl_PL", "label": "Polski", "license": "…", "size": 4483566, "files": 3,
"installed": false, "partial": false}]}` - what the app's release offers
(`installed`: every file of the item is added at the catalog's size;
`partial`: some are). `POST …/extras-catalog/{kind}/{item}` downloads the
item, every file checked, adds it and answers `{"files": [AddedFile…]}`.
Refusals: `409 extras_unused` (the app does not name the kind),
`404 extras_no_catalog` (it offers no catalog, or this install has no address
to read it from), `404 not_found` (no such item), `502 extras_catalog` (the
catalog or a file could not be downloaded, or is not what the manifest or the
catalog pins; nothing added). The `GET …/extras` answer names the kinds the
manifest declares (`kinds`) and those with a catalog (`catalogs`).

Both writes need a signed-in administrator (`403 session_required` for an API
key; the list stays open to an admin-scoped key), are refused on a demo and to
a tenant's administrator (`403 supertenant_only`: apps are the platform's),
and are audited `app_plugin.extra_add` (the path, its size and sha256; an
item from the catalog: `catalog`, every path and sha256) and
`app_plugin.extra_remove` (the path).

### Default apps (0.50)

`GET /api/admin/file-types` → `{"kinds": [{"ext": "drawio", "mime": "…",
"open": {"on": [Handler…], "off": [Handler…], "custom": bool, "rule": {"order",
"off"}?}, "thumbnail": {…}}], "enabled": bool, "editable": bool}` - every kind
an app handles (its extensions, and the known extensions of its media
types), `csv` while OnlyOffice is configured (0.51), and every kind with a
rule. A `Handler` is `{"id", "app"?, "view"?, "version"?, "label"?}`; `id` is
`builtin`, `app:<app>/<view>` (open), `app:<app>` (thumbnail) or `onlyoffice`
(ONLYOFFICE: a thumbnail handler for the office kinds, drawn by whichever
office engine runs, and the document server's open handler for `csv` since
0.51). `editable` is false for an API key and on a
demo.

`PUT /api/admin/file-types/{ext}` `{"open"?: {"order": [...], "off": [...]} | null,
"thumbnail"?: {…} | null}` - a capability left out is unchanged, `null` puts
it back to the default. Every id must be a handler the kind has here (`400
invalid_rule` otherwise, nothing stored). `DELETE /api/admin/file-types/{ext}`
puts both back. Supertenant only (`403 supertenant_only`), a signed-in
administrator (`403 session_required` for an API key), refused on a demo,
audited `file_association.update` / `file_association.reset` with `ext`,
`before` and `after`. Removing an app takes its handlers out of every rule.

**The engine (0.57).** A third capability, `engine`, is not about a kind of
file: it is which back end runs an engine filex offers its apps - today the
office engine. The same `GET` answers it beside the kinds:

```json
"engines": [{"engine": "office",
             "on": [{"id": "app:office-editor", "app": "office-editor", "version": "0.4.0", "label": {…}},
                    {"id": "onlyoffice"}],
             "off": [], "custom": false,
             "states": {"app:office-editor": {"state": "preparing", "since": "2026-10-16T09:12:03Z"},
                        "onlyoffice": {"state": "ready"}}}]
```

`on` are the back ends in the order a job asks them - by default the engines
apps bring (`app:<app>`, by app name), then the Document Server (`onlyoffice`)
while it is configured - and the first one that runs takes the job. `states`
says how each stands: `ready`, `preparing` (an app's engine, compiled once
after an install or an update), `failed` (with `error`), `idle` (an app's
engine that is not the one running: only the first app on the list runs) or
`off` (a Document Server that is not connected) - on the screen *Ready*,
*Being prepared*, *Failed*, *Not running* and *Not connected*. `PUT
/api/admin/file-types/engines/office` `{"order": [...], "off": [...]}` and
`DELETE /api/admin/file-types/engines/office` change it and put it back, with
the same rules and the same audit rows (with `engine` in place of `ext`).
Office thumbnails follow this order too; their handler on the kinds stays
`onlyoffice` whichever back end draws ([An app's office engine](#an-apps-office-engine-enginesoffice-057)).

**The server's own line.** An interface switched off for a kind is refused on
a file of it - its save (`PUT …/ui/{plugin}/{view}/save`, the file's name or
a save-as name) and its module (`POST …/ui/{plugin}/{view}/call`, each path):
`403 {"error": "handler_off", "message": "…", "params": {"ext": "pdf"}}`, the
sentence in the reader's language ([API-ERRORS.md](API-ERRORS.md)).

**A person's own choices** ("always open this kind with this app"), one
record per account for every surface: `GET /api/me/open-with` →
`{"choices": {"drawio": "app:drawio/editor", …}}`; `PUT /api/me/open-with/{ext}`
`{"handler": "builtin" | "app:<app>/<view>"}`, or `"onlyoffice"` for `csv`
(0.51; for any other kind `400 bad_handler`) (`400 bad_kind` / `bad_handler`,
at most 512 kinds) and `DELETE /api/me/open-with/{ext}` answer the new set;
`DELETE /api/me/open-with` forgets them all. `GET /api/me/prefs` carries them
as `openWith` (a JSON string, for every surface) and `PUT /api/me/prefs`
drops that key. A choice is not checked against what is installed: the
explorer uses it only where it is on.

### Errors
`{"error": "<code>", "message": "…", "detail": "…", "missing": [...]}`. `message`
is the server's sentence in the reader's language (`server.install.*`, 0.55),
`detail` the English behind it, for a log; a client prints `message` and keeps
no sentence of its own ([API-ERRORS.md → App install refusals](API-ERRORS.md#app-install-refusals)).
Codes: `manifest_invalid`
(400), `sha256_mismatch` (400), `sha256_required` (400), `signature_required` /
`signature_invalid` (400), `permissions_incomplete` (400, `missing`), `name_taken`
(409), `describe_mismatch` (409), `load_failed` (409), `load_timeout` (503),
`permissions_changed` (409, upgrade, `missing`),
`too_large` (413), `fetch_failed` (502, `reason` one of `bad_repo`,
`manifest_not_found`, `module_not_found`, `unreachable`, `http_status`,
`bad_url`, `missing_url`, `too_large`, `changed`), `incompatible` (409,
`requires`, `filex`), `up_to_date` (409), `demo_refused` (403), `not_found` (404),
`app_plugins_disabled` (503, admin) - the user routes answer 404 when the
runtime is off. `GET /api/admin/app-plugins` answers 200 even then, with
`runtime.enabled=false` and `runtime.disabled_reason`.

`bad_url` (0.50.0) also covers an address filex does not download from: every
app download - an install, an install request, the update check, the module
and interface bundle a manifest names - goes through the one guarded client
the storage plugins use. Public addresses only, judged after DNS and on every
redirect hop (at most five), and never a redirect from `https://` to plain
`http://`. Plain `http://` is accepted for `127.0.0.1`/`localhost`/`::1`
only, and those are reachable only with `FILEX_PLUGIN_LOOPBACK_SOURCES=1`
(development and tests, [CONFIGURATION.md](CONFIGURATION.md#storage-plugins)).

## The store contract (0.52.0)

What filex reads from an **app store** and what it sends back
([APP-PLUGINS.md → Installing from a store](APP-PLUGINS.md#installing-from-a-store)).
A store is named by its origin (`https://host[:port]`, no path; plain `http`
only for this machine with `FILEX_PLUGIN_LOOPBACK_SOURCES`), and every
request below goes through a guarded client: public addresses only, judged
after DNS, **no redirect followed** (a `3xx` is `store_bad_answer`), small
size ceilings (64 KiB for `keys.json`, 256 KiB for an answer), a 30-second
budget.

### The install link

```
<filex origin>/admin/store-install#store=<encodeURIComponent(store origin)>&intent=<token>
```

In the fragment, so the token never reaches filex's server in a request
line. The admin panel takes it off the address bar before the router runs
and hands it to `POST /api/admin/app-plugins/store-intent`. A token is
8-512 characters of `A-Z a-z 0-9 . _ ~ -`; anything else is refused before
the store is asked.

### Signed answers

```json
{"payload": {...}, "key_id": "idx-2026-1", "signature": "<hex>"}
```

`signature` = ed25519 over the **lower-case hex sha256 text** of the payload's
**canonical JSON** - the rule `plugin.VerifyDetached` applies to a module's
detached signature (hex or standard base64 accepted). Canonical JSON:

- object keys sorted (by their UTF-8 bytes; every key of the contract is
  ASCII), at every depth;
- no whitespace;
- strings as `JSON.stringify` writes them: UTF-8 as itself (`<`, `>`, `&`,
  U+2028 included), `"` and `\` escaped, `\b \f \n \r \t` by name, the other
  control characters as `\u00xx` in lower-case hex;
- numbers as the store wrote them (write integers);
- a payload with a duplicated key is refused, not resolved.

The payload may arrive in any key order and indented: filex canonicalises
what it received before it verifies.

**Which key.** The key named by `key_id` must be one filex trusts this store
with, of the use the answer needs, and `active`: an install link is signed
with an `index` key, a license answer with a `license` key. Only that key is
tried - a signature by another trusted key, even of the right use, under a
wrong `key_id` is refused.

### `GET <store>/v1/keys.json`

```json
{"keys": [{"id": "idx-2026-1", "use": "index", "ed25519": "<hex or base64, 32 bytes>", "status": "active"}]}
```

`use`: `index` | `license` | `artifact` (`artifact` keys are not this
contract's; a module's signature is `FILEX_PLUGIN_TRUSTED_KEYS`). filex does
remember a trusted store's `artifact` keys (from `keys.json` when it trusts the
store and whenever it reads it again, kept even after the store is no longer
trusted) for one thing only: a storage plugin build one of them signed is
taken through that store's own link, or any other way only while the store's
verified catalog still lists that version ([PLUGINS.md → A build a store
signed](PLUGINS.md#a-build-a-store-signed)). Learning them needs nobody's
approval because they only narrow what is accepted; which signatures verify at
all is still `FILEX_PLUGIN_TRUSTED_KEYS`'s alone. A store that wants a key of
its own for storage builds publishes it as another `artifact` key. `status`:
`active` (signs), `next` (published before it signs), `retired` (signs
nothing). A key `id` is 1-64 characters of `A-Z a-z 0-9 . _ -` (it is shown
beside the fingerprint on the trust question, so no spaces, markup or
direction marks); an answer's `key_id` is held to the same rule. A list with
a key id twice, an id outside that alphabet, an unknown use or a key that
does not parse is refused whole.

**Trust on first use.** A store that is not trusted answers the link with
`409 store_trust_required` and its `index` and `license` keys that are not
retired - `{id, use, status, fingerprint}`, fingerprint = lower-hex sha256 of
the 32 raw key bytes - and `fingerprints`, the list
`<use>:<id>:<fingerprint>` an approval names back. `POST /stores` trusts
the store with the keys it publishes NOW only when they are exactly those
(`409 store_key_changed` otherwise). From then on, before every link, filex
reads `keys.json` again: a key that is not pinned (a new id, or new material
under a pinned id) answers `409 store_key_changed` with `previous_keys`; a
pinned key the store retired or no longer lists is dropped and a status that
moved (`next` → `active`) is taken, silently. A configured store
(`FILEX_APP_STORE_URLS`) is trusted with the published keys whose material
`FILEX_APP_STORE_KEYS` lists, and nothing else (`403 store_key_not_configured`);
with `FILEX_APP_STORE_URLS` set, no other store is trusted at all (`403
store_not_allowed`).

### `GET <store>/v1/install/{token}` - the intent

`200` and a signed payload (`index` key):

| Field | |
|---|---|
| `store` | the store's origin: must be the origin the link named |
| `token_id` | the store's id of the link; filex refuses it a second time once it has finished |
| `app`, `kind`, `version` | the app's manifest name, `app`, `language_pack` or `storage` (a storage plugin, 0.55 - below), the release |
| `filex_origin` | the filex the link was made for, as an origin (required; another filex refuses the link, `intent_wrong_instance`) |
| `repo`, `ref`, `commit` | `owner/name` on GitHub, the release tag, the commit the store reviewed (required: the full lower-case object id) |
| `manifest_sha256`, `wasm_sha256`, `ui_sha256` | the pins, lower-case hex; `manifest_sha256` required |
| `permissions` | the manifest's declared permissions (the ones filex derives from an interface - `ui…`, `ui-net:`, `ui-viewer:`, `ui-new:`, `thumbnail:` - are ignored on both sides) |
| `filex_range` | informational; the manifest's own range is what filex checks |
| `paid`, `license_key` | a paid app, and the key the store issued for this install (optional) |
| `expires_at` | RFC 3339; refused once passed, and refused when more than seven days away |

`404` = the store does not know the link (`intent_unknown`), `410` = used or
expired there (`intent_gone`).

filex then reads the repository at `commit` as a GitHub install does
(`<FILEX_APP_GITHUB_RAW_BASE>/<repo>/<commit>/filex-app.json`, the module and
the bundle its manifest names; `{tag}` in an address stays `ref`, and
`<repo>/<ref>/filex-app.json` must be the same bytes) and refuses (`409 intent_pin_mismatch`,
`detail.mismatches: [{field, link, source}]`) unless the manifest's sha256,
its name, version and kind, its `wasm.sha256`, its `ui.bundle.sha256` and its
declared permissions are the link's; the module's bytes are held to
`wasm.sha256` by the install itself. An app of the same name installed at
the same or a newer version refuses the link (`409 intent_version_rollback`);
an older one is upgraded - when it came from the same store and repository
(`409 store_source_changed` otherwise).

**A storage plugin's link** (`kind: "storage"`, 0.55, [PLUGINS.md →
Installing from a store](PLUGINS.md#installing-from-a-store)) carries, beside
the fields above (`manifest_sha256` is then the sha256 of the release's
`filex-storage.json`):

| Field | |
|---|---|
| `feed_url` | the release's `filex-storage.json`, an `https://` address (required) |
| `binaries` | `{"<goos>/<goarch>": {url, sha256, size?, sig}}`: every build the store pinned (at least one; each an `https://` address and a lower-case sha256); `sig` is the store's `artifact` key's ed25519 signature over that build's text - `filex-storage-build:v1`, the link's `app`, its `version` (without a leading `v`), the platform and the lower-case sha256, joined by single line feeds with none at the end ([PLUGINS.md → What is signed](PLUGINS.md#what-is-signed)) - what `FILEX_PLUGIN_TRUSTED_KEYS` checks. A signature over the sha256 alone is not taken from a store |
| `conformance` | what the store's plugin validator measured: `{platform, filex, verified, passed, failed, skipped, driver?, capabilities}` (optional; the review says when it is absent) |

filex reads the feed at `feed_url`, holds its bytes to `manifest_sha256`, and
refuses the link unless the feed's `name`, `version` and this server's build
are the link's (`409 intent_pin_mismatch`); no build for this server's
platform is `409 intent_no_build`, a `filex` range that leaves this server out
`409 intent_incompatible`, a signature this server requires and cannot verify
`409 intent_signature_required` (its `message` says when it is another store's
signature that store does not vouch for through this link), storage plugins turned off
`503 plugins_disabled`. Every refusal of a storage link carries the server's
sentence in `message` and `detail.kind: "storage"`. The answer is the review
with `storage_review` in place of `review`; the install
(`POST …/store-intent/install {handle, license_key?}`) answers
`201 {kind: "storage", plugin, license?, request?}`, or
`plugin_install_failed` with the server's sentence.

### `POST <store>/v1/install/{token}/complete`

```json
{"instance_id": "fx-0123456789abcdef0123456789abcdef", "result": "installed"}
```

`result`: `installed` | `cancelled`. Sent once, when the administrator
installs or closes the review. Any `2xx` is taken; a failure is logged and
changes nothing here. `instance_id` is this installation's opaque id: random,
made once, kept in the database - not derived from anything about the server
or its people.

### `POST <store>/v1/licenses/verify`

```json
{"key": "FXL-…", "app": "sign", "instance_id": "fx-…", "filex_version": "0.52.0"}
```

`200` and a signed payload (`license` key):

| Field | |
|---|---|
| `result` | `valid` · `invalid` · `revoked` · `expired` · `seats_exhausted` · `wrong_app` |
| `app` | the app the answer is about (must be the app asked about, except for `wrong_app`) |
| `licensee`, `seats`, `seats_used`, `valid_until`, `updates_until` | what the panel shows (optional); an app reads the two dates only |
| `instance_id` | must be this installation's |
| `checked_at` | the store's time of the answer; an answer older than the last one taken, or more than a day from filex's clock, is refused |
| `next_check_by` | when filex asks again at the latest (and at most a day after the last answer); counted at most 2 days after `checked_at` |
| `grace_until` | how long a `valid` answer holds while the store cannot be asked (not before `checked_at`); counted at most 30 days after it |

Any other status, an unreachable store or an answer that does not verify is
a failed check: the last answers stand, the grace decides, filex tries again
an hour later. When filex asks: at the install, a minute after start, then
when `next_check_by` comes (or a day after the last answer, whichever is
first), and on **Verify now**.

**Status filex reports** (`GET …/{id}/license` `status`; the app reads the
same): `valid`; `grace` (valid, the last check failed or is overdue, before
`grace_until`); the store's own `invalid` / `revoked` / `expired` /
`seats_exhausted` / `wrong_app`; `grace_expired`; `missing` (no key);
`unverified` (a key the store has not confirmed yet); `free` (not a paid
app). Under every status but `valid`, `grace` and `free` the app is held:
state `unlicensed`, nothing of it runs, nothing is removed.

**Time.** `grace_until` and `valid_until` are judged against the later of
the wall clock and the proven time: the latest accepted `checked_at` of the
license's store plus the time filex has run since, on the monotonic clock,
kept in the database at every check and every hourly round and carried on
after a restart (downtime is not counted; a start after an unclean stop adds
an hour to the proven time, i.e. the grace ends an hour sooner, and the
store's next answer takes the hour back). The proven time only moves forward - a store answer older
than it moves nothing - and never takes the wall clock in. A clock turned back
does not stretch a grace; a clock turned forward ends it early for as long as
it is ahead.

### Test vectors

`backend/internal/appstore/testdata/vectors.json`, produced by Node's crypto
with no filex code (`make-vectors.mjs` beside it) and checked by filex's own
`VerifyDetached` in `appstore` tests: an install intent signed with an `index`
key and a license answer signed with a `license` key whose strings carry
`<`, `>`, `&`, U+2028, a tab, a newline, U+0007 and a backslash. A store that
produces the same `canonical`, `sha256_hex` and `signature_hex` from the
same seed and payload is compatible. The intent vector:

| | |
|---|---|
| seed (hex) | `81f4b219ac7ba9cbfc5681eb48f6bac66dccc79763a11d8b685dd15c616ff67b` (sha256 of `filex app store test vector: index key`) |
| public key | `35eaad1b9722f764f09945e6ae3e37b490a5a7e4401f891468ab8c2c2aa4ca3e` |
| fingerprint | `65fe07f1926197fce30fed9c84be691b60d7c30c0b8d6df077364e2a32466b24` |
| `key_id` | `idx-2026-1` |
| canonical | `{"app":"sign","commit":"214e9e8a0c7d4b5e9f1a2b3c4d5e6f708192a3b4","expires_at":"2026-10-04T18:30:00Z","filex_range":">=0.52.0","kind":"app","license_key":"FXL-7Q2M-K9P4-ZZ31","manifest_sha256":"1f0e2d3c4b5a69788796a5b4c3d2e1f00f1e2d3c4b5a69788796a5b4c3d2e1f0","paid":true,"permissions":["files:read","files:write","http:freetsa.org"],"ref":"v0.3.0","repo":"BRF-Tech/filex-sign","store":"https://fapps.brfd.app","token_id":"tok_01HZX3","version":"0.3.0","wasm_sha256":"6a3d2e590000000000000000000000000000000000000000000000000000beef"}` |
| sha256 (hex) | `537a73864cdeccdede19206316fc00ee0629b920f971d522e06f6c53755e0a33` |
| signature (hex) | `85e00077995aba433383ed9649be4d82bebb618b4bc3e137670292d17b46d35ce12fb2cb9a66db23761fc9962ed84bbbcd3a93c3dc798e10168fb1b70f464e09` |

### The embedded store (0.53, #162)

What filex reads and sends for [the store screen](APP-PLUGINS.md#the-store-screen):
a trusted store's catalog, its icons, and - for a store this filex is
**connected** to - a fresh install link when an administrator approves a
person's request. The same guarded client as above (no redirect, public
addresses only), 16 MiB for the index, 5 MiB for an icon.

#### `GET <store>/v1/index.json` + `GET <store>/v1/index.json.sig` - the catalog

The store's signed index, schema 1. filex verifies the bytes **as served**
against the store's trusted `index` keys (ed25519 over the lower-case hex
sha256 of the bytes; the `.sig` body is the hex signature) and refuses an
index that does not verify, whose `expires_at` has passed or whose `schema`
is not 1 (`store_index_invalid`, 502) - nothing of it is shown then. From a
verified index filex keeps, per app that is not revoked: its name, kind,
label and summary, publisher (name, verified, official), categories,
repository, and the newest version that is not yanked with its `filex`
range, permissions and pins. An entry of kind `storage` (0.55) keeps its
version's `binaries` (`{"<goos>/<goarch>": {sha256}}` - an entry with none is
left out) and `conformance`; it is shown only where this server runs storage
plugins. For the build gate filex also keeps, of every `storage` entry, revoked
ones included, which versions the index names and which of them are yanked: a
build the store signed that arrives other than through the store's link is
taken only while its version is listed, not yanked, and the entry not revoked. A catalog is kept 10 minutes; while the store cannot be reached the
last one that verified is served marked `stale`.

#### `GET <store>/v1/media/<sha256>.<png|jpg|jpeg|webp>` - an icon

Fetched only for an icon the verified catalog names, at the store's own
address (an icon whose `url` points elsewhere is not shown); the bytes must
hash to the name and start like a picture of that extension
(`store_media_invalid`, 404 otherwise). Kept an hour.

#### `POST <store>/v1/instances/connect` - the connection

```json
{"code": "fxc_…", "public_key": "<64 lower-hex>", "filex_origin": "https://files.example.com", "filex_instance_id": "fx-…"}
```

The code is the one-time code the store's "My instances" page made for this
filex's address (`fxc_` and 43 characters of base64url; filex refuses another
shape before asking). `public_key` is a fresh ed25519 key filex made for this
store; `filex_origin` is this filex's own address (the origin of the
[public address](CONFIGURATION.md#public-url), or - unset - the origin the
request arrived at, the rule an install link is held to); `filex_instance_id`
is the id it counts license seats by. `200` and a payload signed with an `index` key:

| Field | |
|---|---|
| `store` | the store's origin: must be the store asked |
| `instance_id` | the store's id for this filex (a UUID): what the signed requests name |
| `filex_origin` | must be this filex's address (`intent_wrong_instance` otherwise) |
| `key_fingerprint` | the lower-hex sha256 of the 32-byte key: must be the key filex sent |
| `connected_at` | RFC 3339 |

`404` (an unknown code), `410` (used or expired) and `409` (`wrong_instance`,
`key_in_use`) are `store_connect_code_invalid`. The private key is kept
encrypted with `FILEX_SECRET_KEY` (app_store_state `conn:<store>`); a new
connection replaces it, and **Disconnect** forgets it and tells the store
(`DELETE <store>/v1/instances/{id}/connection`, signed).

#### Signed requests

A connected filex signs every request to `<store>/v1/instances/{id}/…` with
five headers:

| Header | |
|---|---|
| `Fapps-Instance` | the store's `instance_id` |
| `Fapps-Key` | the key's fingerprint |
| `Fapps-Timestamp` | Unix seconds; the store refuses one more than 5 minutes from its clock |
| `Fapps-Nonce` | 16-64 characters of `A-Z a-z 0-9 _ -`, new for every request; the store refuses one it has seen |
| `Fapps-Signature` | lower-hex ed25519 over the lower-hex sha256 of the text below |

The text is eight lines joined by a newline:

```
FAPPS-INSTANCE-REQUEST-1
<METHOD, upper case>
<path as sent, no query>
<instance id>
<key fingerprint>
<timestamp>
<nonce>
<lower-hex sha256 of the body; of no bytes when there is none>
```

`backend/internal/appstore/testdata/instance-request-vector.json` is the
store's own test vector, made with Node's crypto: filex's `RequestText` and
an ed25519 signature over it give the same `text_sha256` and `signature`
from the same seed.

#### `POST <store>/v1/instances/{id}/intents` - a fresh install link

```json
{"app": "sign", "version": "0.3.0", "license_key": "FXL-…"}
```

`version` and `license_key` are optional (the newest version that is not
yanked; a key the administrator gave at the approval). `201`:

```json
{"token": "<43 base64url>", "token_id": "<16 hex>", "expires_at": "…", "app": "sign", "version": "0.3.0"}
```

The token is then read like any install link (`GET <store>/v1/install/{token}`
above: signed, `filex_origin` this filex, held to the same review). filex
remembers which request the link was asked for by its `token_id`
(app_store_state `reqlink:<store>/<token_id>`, never the token), and the
install that ends the review closes that request. `401` is
`store_connection_refused` (connect again), another `4xx` `store_refused`
with the store's own code in `detail.store_error`.

### filex's side: `/api/admin/app-plugins/…`

Every route needs the platform operator's administrator **signed in to the
panel** (`403 session_required` for an API key of any kind - admin-scoped,
`root:`-confined, an app token - on the reads too; `403 supertenant_only`
for a tenant administrator), and every state change passes the cross-site
request guard. A store or license route never writes the generic audit row:
its own rows are `app_store.trust`, `app_store.untrust`, `app_store.install`,
`app_store.cancel`, `app_store.connect`, `app_store.disconnect`,
`app_store.view`, `app_store.intent_request`, `app_plugin.license_set`,
`app_plugin.license_held`, `app_plugin.license_released` (a key appears by
its prefix only).

**Approving a request from the store screen** is `POST
/api/admin/plugin-requests/{id}/approve` (`{license_key?}`), the same route
as every request, session only: for a request whose `source_kind` is
`store` it installs nothing - it asks the connected store for a fresh link
and answers `200 {request, store_intent: {store, token, app, version,
expires_at}}`; the panel keeps the link in the tab and opens the store
review. `409 store_not_connected` when this filex is not connected to that
store.

**A person's store screen** is `/api/app-store` (a browser session, or the desktop app's own pairing - the key `POST /api/auth/desktop/exchange` mints when the app collects its code; any other API key is refused `403 session_required`, and `GET /api/app-store` answers it `{visible: false}`):

| Route | Body → answer |
|---|---|
| `GET /api/app-store` | → `{visible, stores}`: whether this person sees the screen (their tenant's settings, their role and groups) and its stores |
| `GET /api/app-store/catalog?store=<origin>` | → `{store, serial, fetched_at, stale, apps: [{name, kind, label, summary?, publisher, publisher_verified?, publisher_official?, categories, repo, version, published_at?, filex_range, permissions, permission_rows, icon?, installed_version?, state, storage?, platforms?, conformance?}], storage_note?}`; `state` is the server's answer for this person (`installed`, `update`, `pending`, `none`); a storage plugin (0.55) carries `storage: {platform?, for_here, summary, capabilities}` in the reader's words. Of a storage plugin, only the server's administrator (of the platform, in a multi-tenant filex) is told `installed_version`, `state: "update"` and `storage.platform` (this server's `GOOS/GOARCH`); anybody else hears `state: "installed"` when some version is here, no version, no platform, and a `summary` that does not name the platform (sec055), and `storage_note` is what the Storage plugins tab says first (both absent where storage plugins are off); `404 store_screen_hidden` for an account the screen is not shown to, `404 not_found` for a store it does not show |
| `GET /api/app-store/media?store=<origin>&file=<name>` | an icon of that catalog (`Content-Security-Policy: default-src 'none'`) |
| `GET /api/app-store/requests` | → `{requests: [<request>]}`: the requests this person left, without who decided |
| `POST /api/app-store/requests` | `{store, app, reason}` → `201 {request, created: true}`, or `200` with the one already waiting; `reason_required`, `already_installed`, `429 too_many_requests` (10 waiting per person); a storage plugin with no build for this server `409 intent_no_build` |

| Route | Body → answer |
|---|---|
| `GET /stores` | → `{stores: [{origin, source: admin/config, keys: [{id, use, status, fingerprint}], approved_by_name?, approved_at?}]}` |
| `POST /stores` | `{store, fingerprints}` → the trusted store; `409 store_key_changed` when the store's keys are not the ones named; refused for a configured store and on a demo |
| `DELETE /stores?store=<origin>` | → `204`; `404` when it was not trusted |
| `POST /store-intent` | `{store, token}` → `{handle, store, store_trust, intent: {store, token_id, app, kind, version, repo, ref, commit, paid, license_key_prefix?, expires_at}, review: <the install dry run>, upgrade_of?: {id, version, store, repo, source_url}}`; or `409 store_trust_required` / `store_key_changed` with `detail: {store, keys, fingerprints, previous_keys?}` and nothing read from the link |
| `POST /store-intent/install` | `{handle, permissions, associations?, license_key?}` → `201 {plugin, license?, association_errors?}`. The repository is read and the pins checked again; a paid app is held from before the install until the store answers `valid`; `license_key` empty = the link's own |
| `POST /store-intent/cancel` | `{handle}` → `204`; the store is told `cancelled` |
| `GET /stores/connection?store=<origin>` | → `{store, connected, instance_id?, key_fingerprint?, connected_at?, connected_by_name?}` - never the key |
| `POST /stores/connection` | `{store, code}` → the connection; the store must be trusted; refused on a demo |
| `DELETE /stores/connection?store=<origin>` | → `204`; the store is told to forget the key (best effort); `404` when not connected |
| `GET /store-view[?tenant=<id>]` | → `{multi_tenant, tenant, settings: {enabled, stores, audience: everyone/roles/groups, roles, groups, updated_at?, updated_by_name?}, stores: [{origin, source, connected}]}`; a scope never set answers the screen off |
| `PUT /store-view` | `{tenant?, settings}` → the saved settings: the stores must be trusted, the roles built-in (`admin`, `user`, `viewer`), the groups this tenant's or install-wide; in multi-tenant mode `tenant` names the tenant (the caller's own when absent) |
| `GET /licenses` | → `{licenses: [<license>]}`, every paid app |
| `GET /{id}/license` | → `{app, required, status, held, store, key_prefix, licensee?, seats?, seats_used?, valid_until?, updates_until?, checked_at?, next_check_by?, grace_until?, last_attempt_at?, last_error_code?, last_error?, store_trusted}`; a free app: `{required: false, status: "free"}` |
| `PUT /{id}/license` | `{key}` → the license, checked at once (a new key starts from no answer) |
| `POST /{id}/license/verify` | → the license, checked now |

A `handle` is the administrator's who read the link, lives an hour at most
(or until the link expires) and is not the link's token. Codes:
`store_invalid` (400), `store_trust_required` / `store_key_changed` /
`intent_used` / `intent_pin_mismatch` / `intent_version_rollback` /
`store_source_changed` (409), `store_key_not_configured` /
`store_not_allowed` (403), `intent_wrong_instance` (400), `intent_unknown` / `intent_session_unknown`
(404), `intent_gone` / `intent_expired` (410), `store_unreachable` /
`store_bad_answer` / `store_signature_invalid` / `store_index_invalid` (502),
`intent_invalid` / `license_key_invalid` / `store_connect_code_invalid` (400),
`store_not_connected` / `store_connection_refused` / `store_refused` (409),
`store_media_invalid` (404), and the install's own codes (`incompatible`,
`name_taken`, …). Every store refusal carries the server's sentence for its
code in `message`, in the reader's language, with `detail.kind` (`app`,
`language-pack`, `storage`) and the server's English detail in
`detail.reason`: print `message`, branch on `error`
([API-ERRORS.md → App store refusals](API-ERRORS.md#app-store-refusals)).

### The app reads its license

`GET /api/files/plugins/license/{plugin}` (`plugins.run`), and the bridge's
`license.get` (`fx.license.get()` in `@brftech/filex-app-ui`):

```json
{"status": "valid", "valid_until": "2027-10-04T00:00:00Z", "updates_until": "2027-04-04T00:00:00Z"}
```

`{"status": "free"}` for a free app. Never the key, the licensee or the
store: who holds the license is the administrator's to read, on the app's
License section, and the bridge passes these three fields only. A held
app's interface is not served at all, so an interface reads `valid`, `grace`
or `free` in practice; the other statuses are there for completeness. filex
0.51.0 and older answer `unknown_method`.

### What the 0.52.0 security review tightened

The store contract, as filex holds a store to it since the review of the
store install:

- **The intent.** `filex_origin` is required: the filex the link was made
  for, as an origin (`https://files.example.com`, no path). filex lower-cases
  the scheme and the host, drops the default port and compares it with the
  origin of the [public address](CONFIGURATION.md#public-url)
  (`FILEX_PUBLIC_URL`, `public_url` or the admin panel's), or - unset - with
  the origin the request arrived at, its forwarded host and scheme believed
  only from a trusted proxy (`400 intent_wrong_instance`, `detail: {filex_origin,
  this_filex}`; missing or with a path: `400 intent_invalid`). A configured
  `FILEX_PUBLIC_URL` that does not parse as an http(s) origin refuses every
  link (`400 intent_wrong_instance`, `detail: {public_url_invalid: true}`) -
  it never falls back to the request. The check stops a link used on the
  wrong filex by mistake or by luring another filex's administrator; it does
  not hold against the receiving filex's own administrator, who controls
  `Host` and `X-Forwarded-Proto` when no public URL is set. `commit` (the
  full lower-case object id, 40 or 64 hex digits) and `manifest_sha256` are
  required too (`400 intent_invalid`).
- **The repository is read at `commit`**:
  `<FILEX_APP_GITHUB_RAW_BASE>/<repo>/<commit>/filex-app.json` and every file
  the manifest names relative to the repository; `{tag}` in an address still
  stands for `ref`, and the app keeps following `ref`. The tag must still
  serve the same manifest bytes (`<repo>/<ref>/filex-app.json`), else `409
  intent_pin_mismatch` with the field `commit`. filex does not call GitHub's
  API.
- **An installed app keeps its source.** A link for an installed app's name
  from another store, or another repository, is refused: `409
  store_source_changed`, `detail: {installed: {store, repo, version,
  source_url}, link: {store, repo, version}}`. An app installed from its
  repository directly (no store) is upgraded by a free link for the same
  repository; a paid link for it is refused the same way (`installed.store`
  empty): a store does not take an app nobody bought from it under its
  license. `POST /store-intent`'s `upgrade_of` is `{id, version, store,
  repo, source_url}`.
- **One review installs once**: `POST /store-intent/install` takes the review
  (a second install of the same `handle` answers `404 intent_session_unknown`;
  a failed install puts it back), and installs of one app name run one at a
  time.
- **No redirect.** `keys.json`, the intent, `complete` and `licenses/verify`
  are asked without following a redirect: a `3xx` is `store_bad_answer`. The
  app's own files (the manifest, the module, the interface bundle, a release
  asset) are downloaded as before - redirects followed, nothing sent but the
  `GET`.
- **License answers.** `checked_at` must be within 24 hours of filex's wall
  clock (else the answer is not taken: `store_bad_answer`); `grace_until` is
  clipped to `checked_at` + 30 days and `next_check_by` to `checked_at` + 2
  days. The proven time is the store's own: one store's answer moves the time
  of its own licenses only. A start after a run that did not stop cleanly
  moves every store's proven time on by an hour - the grace of every license
  in it ends an hour sooner - (debt the store's next answer
  takes back, down to its `checked_at`); the loop keeps the time on a clean
  shutdown and that start owes nothing.
- **The key.** filex asks whether the store is trusted (and, with
  `FILEX_APP_STORE_URLS` set, listed: `403 store_not_allowed`) before it
  sends a key. A license moved to another store drops the first store's key
  and answers. A key is sealed with the additional data
  `appstore:license:<app>`.
- **What the app reads.** `GET /api/files/plugins/license/{plugin}` and
  `license.get` answer `{status, valid_until?, updates_until?}`: no
  `licensee`.

## The thumbnail call (`thumbnail`) - 0.50

The manifest's `thumbnails` block and what the call may do are in
[PLUGIN-KIT.md → Drawing thumbnails](PLUGIN-KIT.md#drawing-thumbnails); the
pipeline around it in [thumbnails.md → Thumbnails drawn by apps](thumbnails.md#thumbnails-drawn-by-apps-one-chain-per-kind).
The contract:

- **Manifest**: `"thumbnails": {"applies": {"kind": "file", "ext": [...], "mime":
  [...]}}` - nothing else in the rule. Each kind derives a permission,
  `thumbnail:.<ext>` / `thumbnail:<type>` (a line of the review; never in
  `permissions`). A module whose manifest has the block and no `thumbnail`
  export is refused at load (`refused`).
- **Input** (`wire.ThumbnailInput`): `{"file": {"ref": "in:0", "name", "size",
  "mime"}, "ext", "max_width": 320, "max_height": 320, "max_output_bytes":
  4194304, "locale", "settings"}` - no path, no storage, no actor.
- **Output** (`wire.ThumbnailOutput`): `{"image": "<base64 PNG or JPEG>"}`; at
  most 4 MiB and 4096 x 4096 pixels (checked from the header first). An
  error answer, a crash, a timeout, an empty or refused image: the host asks
  the next handler.
- **Host functions in the call**: `file_open` / `file_read` / `file_close` on
  `in:0` (and on assets), `settings_get` (`settings`), `asset_fetch`,
  `engine_available`, `http_request` (`http:<host>`). Every other one answers
  `{"error": {"code": "permission_denied", "message": "a thumbnail call reads the
  file it was given and nothing else"}}`. A call that reached the network
  writes the audit row `app_plugin.thumbnail_sent` (`plugin`, `version`,
  `hosts`, `storage_id`, `path`, `node_id`, `size`).
- **Reasons recorded** on the thumbnail row (`error`, and each entry of
  `attempts`): `app_failed:<app>`, `app_timeout:<app>:<ms>`,
  `app_too_large:<app>:<bytes>`; `no_handler` when every handler of the kind
  is switched off.

## Host functions (guest side: `pkg/pluginkit/host.go`)
`file_open/file_read/file_close` (files:read - except on an `asset:N` ref,
the app's own download, below), `file_create/file_write`
(files:write), `job_progress`, `settings_get` (settings),
`state_get/state_set/state_list` (state; jobs only for set),
`engine_available/engine_run` (`engines:<name>`;
jobs only), `data_get/data_put/data_delete/data_list/data_incr` (data, 0.60:
[An app's own data](#an-apps-own-data-060)), `link_live` (link_shortener,
0.60: [The link-shortener role](#the-link-shortener-role-060)),
`media_capabilities/media_probe/media_stream_open/media_stream_state/media_stream_close`
(media:stream, 0.63: [Streaming media](#streaming-media-mediastream-063)),
`file_read_at` (files:read, 0.63: one range of an input, without a handle).
Every failure is in band: `{"error": {"code", "message"}}` with
codes `permission_denied | not_found | too_large | timeout | unavailable |
invalid | busy | internal` (and `link_capped`, `media_stream_open` on a share
link with a download limit). Engine arguments are bare tokens: anything with a
path separator, `..`, `@list`, a drive (`D:secret.pdf`, or an option's value
`-sOutputICCProfile=D:x.icc`: on Windows, drive D's current directory) or a
`file:`/`http:`-style scheme is refused before the engine is even looked
up, and no argument of any engine may make
an output a program (a leading `|`, `-o|…`, `=|`, `#|`, `:|`, or `%pipe%` in
any case). The test kit calls the same check (`pluginkit/enginecmd`).

- **ffmpeg** (0.63, `mediacmd.CheckCommand`) is read option by option.
  Its inputs (`-i`) and outputs are bare file names in the run directory
  (letters, digits, `.`, `_`, `-`, `%`); `-f` names a format from a list of
  containers, raw streams, images and subtitles (never `tee`, `segment`,
  `hls`, `dash`, `rtp`, `rtsp`, `fifo` and the other formats that write or
  read further files or addresses); a playlist name (`.m3u8`, `.mpd`, …) is
  refused. **The options are a closed list** (`mediacmd/command_options.go`):
  ffmpeg's own options that open nothing (`-c`, `-map`, `-ss`, `-t`, `-r`,
  `-s`, `-pix_fmt`, `-b`, `-q`, `-metadata`, `-disposition`, `-bsf`,
  `-hwaccel`, …), the few whose value is a file - `-attach`,
  `-passlogfile`, libx265's `-x265-stats`, each held to a bare name like an
  input - and the codec, format, scaler and resampler options of ffmpeg
  8.1.3 whose value is a number, a flag set, a size, a rate, a format, a
  channel layout or a duration (`-crf`, `-movflags`, `-row-mt`, `-loop`,
  `-g`, `-threads`, …), plus the text ones that open nothing (`-preset`,
  `-tune`, `-profile`, `-level`, `-x264-params`, `-x265-params`,
  `-svtav1-params`, `-framerate`, …). Any other option is refused as
  `invalid`, and these by name: the ones that open a file or an address of
  their own or loosen what an input may read (`-progress`, `-sdp_file`,
  `-vstats_file`, the `-stats_*` files, `-dump_attachment`,
  `-filter_script` and the other graph files, `-safe`, `-enable_drefs`,
  `-protocol_whitelist`, `-format_whitelist`, …) and the presets
  (`-fpre`, `-vpre`, `-apre`, `-spre`, `-pre`, which apply a file of
  options). No other value may start with a protocol (`async:`, `tls:`, …,
  and `subfile,`, the one name ffmpeg reads as a protocol before a comma:
  `subfile,…:<address>`; a flag list such as `-disposition default,forced`
  is fine). An encoder's own lists (`-x264-params`, `-x265-params`,
  `-x264opts`, `-force_key_frames expr:…`, `-init_hw_device qsv:hw`) may
  start with a word and a colon, and may name a file the encoder writes in
  the run directory (`stats=pass.log`), but no drive (`stats=D:x.log`).
  Filter graphs (`-vf`, `-af`, `-filter`,
  `-filter_complex`, `-lavfi`, and the input right after `-f lavfi`) are
  decoded the way ffmpeg decodes them (quotes, `\` escapes, `@instance`,
  pads, an `sws_flags=…;` prefix) and may not name a filter that opens a
  socket, loads code or a model, reads or writes a file of its own, or
  reads the screen (`zmq`, `ladspa`, `lv2`, `frei0r`, `movie`, `sendcmd`,
  `program_opencl`, `dnn_processing`, `subtitles`, `drawtext`, `lut3d`,
  `metadata`, `psnr`, `vidstabdetect`, `flite`, `nnedi`, and Windows'
  `ddagrab` and `gfxcapture`, `amf_capture`, …). filex reads every input
  through the file protocol and its own closed list of formats
  (`mediacmd.CommandFormatWhitelist`: the containers a user's file is read
  as everywhere else, the picture formats - `image2` for a numbered
  sequence, `png_pipe`, `jpeg_pipe`, `webp_pipe`, `gif`, `apng`, … - the
  subtitle and raw formats, `ffmetadata` and `lavfi`), written before each
  `-i`: a file that names other files or addresses is not followed, and a
  demuxer a newer ffmpeg adds is not used until it is on the list. filex
  also puts `-threads <n>` before every input whose options do not say
  `-threads`, and `-filter_threads <n>` and `-filter_complex_threads <n>`
  first unless the app's line says them (0.63; `<n>` as for a stream: the
  processors filex may use, 1 to 16, lowered with `GOMAXPROCS`; an input
  whose options say `-hwaccel` with a method other than `none` or `auto`
  gets at most 4).
- **Ghostscript** runs with `-dSAFER` first. No argument may take it back
  by any spelling (`-dNOSAFER`, `-dSAFER=false`, `-dSAFER#false`,
  `-dDELAYSAFER`, in any case: Ghostscript reads `#` as `=`), widen what it
  opens (`--permit-file-*`), or move where it looks for its own files:
  `-P` (the run directory first; `-P-`, the default, is allowed), `-I…`,
  and every directory and font-path parameter (`-sGenericResourceDir`,
  `-sFontResourceDir`, `-sICCProfilesDir`, `-sFONTPATH`, `-sFONTMAP`,
  `-sCIDFMAP`, any `-s…Dir` or `-s…Path`). No input, named in the arguments
  or staged in `inputs`, may carry the name of one of Ghostscript's own
  files (`gs_*.ps`, `pdf_*.ps`, `Resource`, `Fontmap`, `cidfmap`, …). Its
  output (`-o`, `-o<name>`, `-sOutputFile=`, `-sOutputFile#`) is a bare
  file name with an optional page number (`page-%03d.png`), not a device
  (`%stdout%`, `%printer%`), `-` or another place.
- **ImageMagick** (0.63): its output - the last argument, and `-write` and
  `+write` - is a bare file name with an optional coder (`png8:out.png`,
  `null:`) and a scene number (`page-%d.png`); a `%[…]` escape in it is
  refused, because ImageMagick expands `%[filename:…]` to a property the
  input file can set (its comment), which made a path; the coder has two
  letters at least (`D:out.png` is a drive on Windows). `-script`
  (arguments read from a file) is refused, and so are the coders that read
  the screen or the clipboard (`screenshot:`, `clipboard:`, `x:`). The
  first argument is an option, an image (a name with its extension or a
  coder: `in.png`, `in.pdf[0]`, `rose:`) or one of `magick`, `convert`,
  `identify`, `compare`, `composite`, `montage`; any other word is refused,
  as `magick` makes its first argument a tool when it names one
  (`conjure`, `import`, `mogrify`, …, and whatever a later version adds)
  and a name ending in `script` is ImageMagick's script mode.

**ImageMagick runs under filex's security policy (0.63).** The argument rule
keeps paths out of the arguments; the policy keeps them out of the files.
`engines:imagemagick` runs with filex's own `policy.xml`, which refuses the
formats that name other files, programs or the network inside them (MVG,
MSL, the internal SVG renderer, TEXT, `@file` text such as `label:@note.txt`,
EPHEMERAL, INLINE, URLs, the screen and the clipboard), every delegate (an
external program ImageMagick would start, `rsvg-convert` and the Ghostscript
commands included), the reading of PostScript, EPS and PDF, and every file
outside the run directory, whatever names it (a path inside a file, a link
that leads outside), and a file with one of Windows' device names (`NUL`,
`CON`, `AUX`, `COM1`, `CONIN$`, `nul.png` …) on every system, so name staged files and
outputs otherwise; writing a PDF from pictures still works, and so do
HEIC, AVIF, PNG, JPEG, GIF, WebP, TIFF, PSD, XCF, DDS and EXR. A refused
format or file is a failed run (`exit` 1, ImageMagick's "not authorized by
the security policy" in `stderr_tail`). Read PDF and PostScript with
`engines:poppler` or `engines:ghostscript`, and SVG with `engines:rsvg`. An
ImageMagick under which the policy does not hold (filex checks at start) is
not offered at all: `engine_available` answers false. The full list and the
resource limits: [CONFIGURATION.md → ImageMagick security
policy](CONFIGURATION.md#imagemagick-security-policy).

**The office engine (0.50).** `engines:office` - and `engines:libreoffice`,
its name before 0.50, which is the same engine and the same grant - is not a
program: it is the office engine an app brings (the Office editor's, 0.57 -
[An app's office engine](#an-apps-office-engine-enginesoffice-057)) or the
connected ONLYOFFICE Document Server, whichever the administrator put first
under Default apps; filex runs no LibreOffice anywhere. `engine_run` reads the
soffice line an app sent LibreOffice (`--convert-to <format>[:<filter>[:<options>]] <file>`,
the desktop-session switches ignored, anything else `invalid`), hands each
file to that back end and writes the result into the run directory as
`<stem>.<format>`. A Document Server downloads the input from filex's own
fetch door (`/api/files/onlyoffice/fetch?o=<token>&exp&p=convert&sig`) for the
length of that one conversion; an app's engine reads it on this machine. A
refusal is a failed run (`exit 1`, the reason in `stderr_tail`), the same for
both back ends; nothing to convert with is `unavailable` and classifies the
job as `office_unconfigured`; an app's engine still being compiled, with no
Document Server to take the job, is `unavailable` with
`engine office is being prepared on this host: ...` and classifies it as
`office_preparing`; the back end's own clock and size limit are `timeout` and
`too_large`. The call's `engines` map carries both names with the same answer,
read live. The kit:
[PLUGIN-KIT → The office engine](PLUGIN-KIT.md#the-office-engine).

**`state_list` (v3, permission `state`).** `{key, limit}` → `{items: [{path,
name, key, value}]}`, `path` adapter-qualified, at most 500 (100 when `limit`
is absent or out of range), an empty `key` meaning every key this plugin
keeps. It answers the one question the per-file store could not: *which files
am I keeping this on?* Without it a home screen was empty until somebody
navigated to a document, because a plugin only ever sees the file it was
opened on. Four properties are the whole of it, and each one is deliberate:

- a **deleted** file is not in the answer - its records went into the trash
  with it or were removed with it ([Per-file state goes with its
  file](#per-file-state-goes-with-its-file)), and a row the catalogue knows as
  deleted is joined out, so a document that was removed stops appearing in the
  list that says it is waiting for something. A **renamed or moved** file is
  in it under the path it has now;
- an **un-indexed** file IS in the answer - the row carries the path itself
  (migration **00048**) rather than only its hash, so a document recorded
  seconds after upload is not missing from the very list it belongs in;
- every row is filtered through the **asking person's** permissions. A listing
  is not a way around the ACL: the same call from two people answers two
  different lists.
  - ⚠⚠ …with one exception, and only one: the hourly **wake-up**
    (`tick`). The host starts it on its own clock, so there is no person to
    narrow it by, and running it through an ACL anyway answers *nobody may see
    anything* - which made a scheduled app look out on an empty world every
    hour while the same rows were on a screen in front of somebody. A `tick`
    is told about the app's OWN rows, which are the app's, and nothing else.
  - ⚠ A **public page** call is equally person-less and is **not** the
    exception: that is a stranger who found a link, and they are told nothing.
    The host keys this on the call the host itself began, never on "there is no
    actor".
- every row lies inside the folder of a **`root:` token** the call was made
  with (0.52.0): a screen's request, an interface's `call`, or the request that
  queued the job - the door records the root on the job (the host parameter
  `__root`), and the job is held to it when it runs. A link such a job opens
  records the root too (`shares.app_root`, migration 00082), and the job a
  visitor's submit queues on it is held to it, as is the visitor's screen
  itself (`page_event`). One account commonly stands
  behind many such tokens, so the person's permissions alone would tell each
  project about the others' files.
  - ⚠ The **inputs** of such a call are held to the root too, and judged on
    every use of their ref, not only at the door: a ref to a file outside the
    root answers `not_found` (a read, state, a lock, a notice, a link) and the
    file is not listed in `context.inputs`. It matters for a link, whose
    document is handed to the page where it lies NOW: moved out of the root
    after the link was opened, it is no longer the page's, and the visitor's
    submit is refused (below). A job held to a root whose input lies outside
    it fails before it runs, with nothing read or written.

`limit` counts the files the caller is TOLD about: the rows are read a page at
a time, in one order, until that many have passed the person's permissions and
the token's root, or the rows run out (at most 5,000 rows read for one call).
Up to 0.51.0 the limit was applied before that narrowing, so a caller whose
files sorted after ones it may not see was told about fewer, often none.

Outbound (M3, shipped): `users_lookup {q}` → `{users: [{user_id, email, name}]}`
(users:lookup; tenant-scoped, ≤ 20) · `notify_send {title: Text, body: Text,
severity: info|warning|error, meta: {…≤8 small facts}, to_user_id?, target?:
{ref | path, action?, view?}}` → `{id}` raises a `plugin.notice` notification
whose meta carries `plugin`, `plugin_label_<lang>`, `title_<lang>`,
`body_<lang>` - one per language the app wrote (`_en`/`_tr` always, at most 16
more) - and `job` (notify:send). A reader sees the notice in their own
language when the app wrote it in that language, else in English.
⚠ **Whose people (multi-tenant).** A call reads the directory of the person it
speaks for: the person who started it, or on a public page the person who sent
the link. The wake-up and the work it schedules speak for nobody, so on a
multi-tenant instance their `users_lookup` answers no one. `to_user_id` must
name somebody whose tenant reaches the storage the call is about (for a call
about no storage: somebody in the tenant of the person it speaks for); anyone
else is `not_found`, the same answer as an id that does not exist. A
single-tenant instance is unaffected.
**v2:** `to_user_id` addresses ONE person (their bell, their push, their mail
if they enabled it; `404` for an unknown id) instead of the instance feed;
`target` makes the row clickable - `ref` (an input) or `path` (adapter-
qualified, on the job's storage) names the file, and `action`/`view` (this
plugin's, validated) say what to open on it. The stored target is
`{kind: "file", storage, path, open: {plugin, action|view}}`; a client that
receives `open` navigates to the file and dispatches
`plugin:<plugin>/<action>` (or opens the view) - a "please sign" lands in
the signing screen, not on the notifications page. Without `target` the row
stays non-clickable. **v3.1:** a target with NO `ref`/`path` and a `view`
this app places `home` (plus an optional `section`) opens that home PAGE -
a notice about a list, not a file: stored as `{kind: "app", open: {plugin,
view, section?}}`, opened by the web at `{base}app/{plugin}/{view}?section=`
(the desktop app, which has no such page, brings its window forward). A
file-less target naming any other view is refused. · `mail_send {to, subject, body, lang?}` (mail:send;
plain text ≤ 64 KiB, 60 per hour per plugin, filex appends "Sent by the `<app>`
app on filex" in `lang` - the language the app wrote the mail in, when the
server speaks it - else in the language the call runs in, and labels the mail
with it; framed like every mail filex sends, by the `mail.app` template; unavailable until SMTP
is configured and verified) ·
`http_request {method, url, headers, body_b64, timeout_s}` → `{status, headers,
body_b64}` (host must match an `http:<host|*.domain>` grant - a host name, an IP
literal, or `*.` and a name of at least two labels; no port, no `*` alone, no
wildcard over a whole top-level domain; loopback/private/link-local/shared
(100.64.0.0/10)/reserved addresses, and NAT64/6to4 spellings of them, are
refused even when a granted name resolves to one;
8 MiB each way, 30 s, 5 redirects that must stay inside the grant; `Cookie`
never sent, `Set-Cookie` never returned; Extism's own HTTP import is closed so
this is the only network path). 

**`asset_fetch {url, sha256, max_bytes}` → `{ref, size, cached}`** - a file
the app needs, downloaded ONCE by the host and read with the ordinary file
ABI (`file_open` on `ref`, which needs no `files:read`: the file is the
app's own download, not a person's). Built for the signing app's fonts: a
name in Japanese or a box filled in Arabic needs a Noto face of 0.1-10 MB,
and bundling every script's would add tens of megabytes to the module and
to the compile every install pays - fetched, they add nothing until used.

- **Guarded like `http_request`.** `https` only; the host must match one of
  the app's `http:<host>` grants (so the connection is on the install
  review, never hidden); private and loopback addresses refused after DNS;
  redirects only to granted `https` hosts. A refused host is never
  contacted (`permission_denied`).
- **Pinned.** `sha256` (64 hex) is required: the bytes are hashed as they
  stream to a temporary file and renamed into place only when the hash
  matches. A mismatch is `integrity` and nothing is kept, not even a
  partial file, and it is logged as a `warn` in the app's log - a font file
  is a parser's attack surface, and a compromised server must not be able to
  hand an app bytes it did not pin.
- **Bounded.** `max_bytes` 1…32 MiB (`too_large` past it or past the app's
  own figure). 32 MiB because the largest file any app pins today is Noto
  Sans SC Regular (10.5 MB), and its variable release - the one a future
  pin may move to - is 17.8 MB; room for that, not for arbitrary files.
  One app's cache is kept under 256 MiB, least recently used first.
- **Cached.** `<plugins dir>/assets/<app>/<sha256>`, kept across upgrades and
  removed with the app. A second call - any call, any screen - is served
  from disk with no network (`cached: true`). `assets` (with `cache`,
  `spool`, `public`) is a reserved app name for that reason.
- **Detached from the call.** A download runs on its own budget (120 s),
  shared by every call that wants the same file. A call waits for it only
  while its own deadline allows (keeping 3 s to answer) and then gets
  `timeout` ("still downloading"); a later call finds the file on disk. A
  screen's 30 s would otherwise cut a slow download, and the next keystroke
  would start it again from zero, forever.
- **Offline is an answer, not a storm.** A failed download is `unavailable`
  (or `integrity`); the same asset is not tried again for a minute - the
  calls in between get the same answer at once - and the outage is logged
  ONCE in the app's log, not once per call, until the file arrives
  (measured 2026-09-21: an app asking at every pause in typing wrote
  fifteen identical lines for three pauses before this). What the app does
  with it is the app's call; the signing app tells the person which
  characters will not print.
- The app log says `asset fetched: <url> (<n> bytes, sha256 verified)` for
  every download - the one moment an installation talks to the network on
  an app's behalf.

Signing (M3, shipped; permission `sign`, needs `FILEX_SECRET_KEY`): the host
runs a CA per tenant - ECDSA P-256, generated on first use, or one the
operator imported (v3, below); sealed at rest either way -
`host_sign_info {}` → `{available, reason?, ca_cert_pem, ca_certs_pem,
algorithm}` ·
`cert_issue {common_name, email?, days?}` (jobs only; default and ceiling
3650 days) →
`{key_ref, cert_pem, chain_pem, not_after}`, a leaf for documents only - its
extendedKeyUsage is id-kp-documentSigning (1.3.6.1.5.5.7.3.36, RFC 9336) and
Adobe's Authentic Documents Trust (1.2.840.113583.1.1.5, which Acrobat accepts),
and nothing else; OU = the plugin's name ·
`cert_issue {purpose: "platform"}` → the same shape for the **platform seal**:
one key per tenant and app, kept by the host (never destroyed - `key_destroy`
answers `invalid`), CN *filex document seal*, O *filex*, OU the app's name,
issued by the live authority and re-issued by the next one after a rotation;
it signs through `host_sign` from jobs only (a screen is refused). It is how an
app closes a document on the installation's behalf - the signing app seals
every completed request with it ·
`host_sign {key_ref, hash: "sha256", digest_b64}` → `{signature_b64}` (DER
ECDSA over the 32-byte digest; keys are the plugin's own and the caller's
tenant's, 20 calls/min) · `key_destroy {key_ref}` (the certificate stays; the
key is gone). The guest SDK wraps this as `pluginkit.HostSigner`
(crypto.Signer) so pdfsign/pkcs7 take it unchanged.

⚠ **`ca_certs_pem`, not `ca_cert_pem`, is what a verifier's root pool is
built from** (v3). It is every authority this tenant has ever signed with,
retired ones included, as one PEM bundle; `ca_cert_pem` is only the live one.
A verify screen that trusts the live authority alone reports every signature
made before the last rotation as untrusted - which is the opposite of what
retiring an authority is for.

⚠ **No `emailProtection` (0.50.0).** Leaves and seals issued before 0.50.0 also
carried emailProtection - with the name and the address the app chose, that
made them S/MIME certificates under the tenant's authority. They no longer do,
and a seal that still does is replaced the next time it is asked for. A
signature made with an older certificate still verifies: the chain is the same,
and a verifier that requires document signing (filex-sign's does) finds it on
both.

⚠ **Leaf lifetime.** Leaves are issued for ten years by default, because a
verifier asks "is this certificate valid *now*": a 30-day leaf meant every
signature started reading "certificate expired" on its 31st day. The private
key is destroyed seconds after the signature either way, so a long leaf
carries no key risk.

Admin routes:

| Route | |
|---|---|
| `GET /api/admin/app-plugins/signing/ca.pem` | the live certificate readers import |
| `GET …/signing/cas` | `{authorities: [{id, subject, issuer, fingerprint, imported, not_before, not_after, created_at, retired_at?, live}]}` - every authority, live and retired |
| `POST …/signing/ca/rotate` | retires the current authority and starts a fresh one |
| `POST …/signing/ca/import` | take over signing with an authority the operator already has |

**Importing an authority (v3).** `POST …/signing/ca/import`, either multipart
with `cert` and `key` or JSON `{cert_pem, key_pem}`. `cert` may be a bundle
(the signing certificate first, its issuers after it); the key is PKCS#8,
PKCS#1 or SEC1 PEM and **not encrypted** - a `.p12`/`.pfx` is converted first
(`openssl pkcs12 -in ca.p12 -nodes -out ca.pem`), because the encrypted
containers in the wild are more varied than any one library reads and a
half-working import is worse than a clear instruction. The key is sealed at
rest with the instance key exactly like a generated one, and an RSA authority
is accepted (the leaves it issues are still ECDSA P-256, because that is what
the host signs with). Answers `200 {imported, subject, authorities,
warnings}`; `400 {"error": "ca_invalid", "message"}` otherwise. Audited as
`app_plugin.signing_ca_import`. `warnings` (0.50.0) is a list of
`{code, message}`, empty when there is nothing to say; it never refuses the
import. `ca_not_limited_to_document_signing`: the authority's certificate has
no extendedKeyUsage, or names purposes beside document signing - so whatever
trusts it for email, websites or code now trusts a key this filex holds, and
filex issues document-signing certificates under it in any name an app with
`sign` asks for. An intermediate made for filex alone (extendedKeyUsage
1.3.6.1.5.5.7.3.36 and 1.2.840.113583.1.1.5, name constraints for your own
domains) is imported without one. The same sentence goes to the log.

⚠ **Authorities are never deleted.** Importing or rotating *retires* the
current one. A signature made two authorities ago must still verify, so the
retired certificates stay - in the listing, and in the `ca_certs_pem` bundle
every guest is handed.

### Per-file state goes with its file

A record an app keeps on a file (`state_set`) is keyed by the file's place -
its storage and its path - and goes wherever filex takes the file. Not by the
catalogue row: a file may have none yet (one uploaded seconds ago, a folder
nobody has opened), and its records must still be there.

- **Renamed or moved** inside a storage, by any surface - the web explorer,
  the desktop app, WebDAV, SFTP, FTP, NFS, the AI and MCP tools, a queued
  move, a new document's draft saved to its place: every record at the file and,
  for a folder, everything in it moves to the new path, every app's at once.
  What stood at the destination before is gone, and its records with it: a
  move replaces them, it never merges.
- **Moved to another storage** (the queue's move, the AI and MCP tools'): the
  records go to where the item landed. The grants do not
  ([RBAC.md](RBAC.md#grants-follow-a-rename-a-move-and-a-delete)); a record is
  the app's note about the document, not access to anything.
- **Deleted into the trash**: the records go into the trash with the item.
  `state_get` at the old path finds nothing, `state_list` does not list them,
  and a new file made under the same name starts with none. A **restore**
  brings them back to where the item lands; a **purge** (one entry, **Empty
  trash**, the retention run) removes them.
- **Deleted for good**: they are removed.
- **The storage is deleted** (Admin → Storages): every record on it goes
  with it, the trash's too, in the same transaction as the storage's row.
  Before 0.67 they stayed behind with nothing to point at (task #429).
- **Copied**: a copy is a new file and starts with none. The S3 API has no
  rename: a client's copy and delete is a new file and a delete, and the
  records go with the delete.
- **Changed outside filex** (renamed or deleted on the disk itself, then found
  by a scan): the records stay on the old path, as the grants do - a storage
  that was away for a while looks the same to a scan.

Up to 0.65.1 none of this happened: a record stayed on the path the file had
when it was written. A renamed file lost its records and a new file made under
the old name answered with them - and, keeping state on it as far as the host
could tell, was a file the app's jobs could name by path. The version that
fixed it settles the records older versions left, in the background after it
starts (it never holds the start up):

- a record on a file the catalogue has stays;
- a record of an item now in the trash, written before the item was deleted,
  goes into the trash with it;
- for any other record the **storage is asked** whether a file or a folder
  stands at its path. If one does - a file no listing or scan has reached yet,
  a signature request still under way on it - the record stays. If nothing
  does, the record is removed, so it can never be the record of the next file
  made there. A record kept from before migration 00048 with no path beside
  it, on a file the catalogue does not have, has nothing to ask about and is
  removed too.
- A storage that does not answer - its driver does not open, the network
  fails, it runs out of time (two minutes of questions per storage per start,
  fifteen seconds for one) - is not touched past what it answered, and is
  asked again at the next start, from where it stopped. One storage that does
  not answer holds up none of the others. A disabled storage waits until it is
  enabled.
- A record written after the pass began is never removed: the server is
  serving meanwhile.

Each storage logs what was kept, removed and left for later, by name and
never with a path. The progress is in `settings`: `app_plugins.state_settled`
once every storage is settled (from then on a start does nothing),
`app_plugins.state_settled.storage.<id>` per storage, and
`app_plugins.state_settled.catalogue` for the trash's half.

### File locks (v2, permission `files:lock`)

**v0.43:** `ttl_days: -1` is a lock **until lifted** (`until: null`) - by the
app, or by an administrator on the app's page (audited). And `file_lock` on
one of the job's **own outputs** (`ref` from `file_create`) is *promised*:
answered at once with `promised: true`, taken when `runJob` commits that output
at its final path, never when the job fails - how an app locks the file it has
just produced (the signing app's *lock the signed file when every signature is
in*).

`file_lock {ref | path, ttl_days (0 = 30, ≤ 365), reason | reason_key + reason_args}` → `{until}` and
`file_unlock {ref | path}` → `{was_locked}`, jobs only, FILES only (a folder
is refused as `invalid`). ⚠ A `path` must name one of the job's inputs or a
file this app keeps state on - the same rule for a notice's `target.path` and
a page link's document - and anything else is `permission_denied` with one
sentence whether or not the file exists or is locked; an app may always lift
its OWN lock by path. For a job queued with a `root:` token, both hold only
inside that token's folder (0.52.0): outside it the answer is the same
`permission_denied`, the app's own lock included; a notice's `target.path`
from a visitor's screen holds only inside the root its link recorded. The person the job runs for must also hold **editor** on
the file (this app's own lock is waived); a job with nobody behind it (the
wake-up's) may lock only its own inputs. A lock freezes one
file for EVERYONE - owner and administrators included - until the plugin
lifts it or `until` passes: every caller's effective level on that path is
capped at viewer (uploads over it, saves, versions restore, sharing edits
all refuse), and rename/move/delete of the file OR of any folder above it
answer `423 {"error": "locked", "plugin", "plugin_label?", "path", "reason?", "until?"}`,
as does an upload (browser or staged) that would overwrite the locked file
(uploads of other names INTO such a folder stay open - the lock is the file,
not the folder). The locking plugin's own jobs still write - and ONLY they: an
output of another plugin landing on the file is refused. It holds at **every** door, not only the explorer's: the document editor's save (a document opened before the freeze and saved after it is refused), WebDAV (423 Locked), SFTP, FTPS and NFS (their permission error - also for a session that was already open when the freeze was taken), the S3 gateway (AccessDenied), the AI/MCP write tools, archive extraction (a member that would land on the file is skipped and counted as `locked`), trash and version restores onto the path, and another app's output. One check does it for all of them (`backend/internal/writegate`), the same one that refuses filex's own folder names. One lock per file; a
second plugin gets `busy`; lifting another plugin's lock is
`permission_denied`. Removing the plugin removes its locks; expired locks
are swept hourly. Listings show `locked` + `lock`. Admin override:
`GET /api/admin/app-plugins/locks[?storage_id=]` → `{locks: [{storage_id,
path, plugin, reason, until, created_by, created_at}]}` and
`DELETE /api/admin/app-plugins/locks {storage_id, path}` (audited as
`app_plugin.unlock`; `404` when nothing is locked there).

**Who the lock names (v0.43).** Both payloads carry `plugin`, the app's
manifest **name** - that is what addresses it - and, beside it,
`plugin_label`, the app's own label in every language its manifest wrote it
in (`{"en": "e-Signature", "tr": "e-İmza"}`). Show the label; fall back to
the name only when `plugin_label` is absent, which is what a server that no
longer has the app installed (or has no app runtime at all) sends. filex's
own details panel used to print the name, so a person reading a frozen file
was told "sign locked this file" while every other screen - the Apps list,
the install review, the app's page - called it "e-Signature".

**Lock reasons in the reader's language (v0.43).** `reason` is one string in
whatever language the job ran in, so a German administrator read the Turkish
requester's words. `reason_key` names one of the manifest's `messages`
(`{"messages": {"lock.collecting": {"en": "signatures are being collected",
"tr": "imzalar toplanıyor", …}}}`, every declared language required, `{name}`
placeholders filled from `reason_args`, ≤ 8); the lock keeps the key, and
every place that shows the reason - the admin lock list, the listing's `lock`,
a refused write's `423` - carries `reason_text` in every language plus the
English `reason`. `pluginkit.FileLockMessage(ref, ttl, key, args)`. A key the
manifest does not declare is refused; key and arguments must fit 190 bytes.

### Folder appearance (0.66, permission `folders:look`)

How a folder is drawn: a colour and an icon, kept by filex (never written to
the folder or the storage) and drawn by every view (GitHub #157;
docs/thumbnails.md → "Design notes (0.66): folder appearance"). Two per
folder, the way tags are personal and team: the **team's** (`scope: "team"`),
seen by everybody who sees the folder in its tenant, and each person's
**own** (`scope: "mine"`), seen by that person only and drawn over the
team's, whole. A person's own appearance is shown to nobody else, but a
picture uploaded for it (`svg`) is not secret: it is kept once per tenant
under its content address (sha256) and served to anybody signed in to that
tenant who asks for that address.

`folder_look_get {ref}` → `{team, mine, can_set_team}`, in a job and in a
screen's events. `team` and `mine` are `{color, icon, icon_url}` or `null`;
`can_set_team` says whether the person holds editor on the folder (offer
"everyone" only then).

`folder_look_set {ref, scope, color, icon, svg}` → `{scope, look}`, **jobs
only** (`permission_denied` from a screen). `scope` is `mine` (the default) or
`team`. All of `color`, `icon` and `svg` empty: that one appearance goes back
to the default (`look: null`).

- `ref` is one of the call's inputs and must be a **folder**
  (`invalid` for a file or the storage itself; `not_found` for a ref the call
  was not given or a folder not catalogued yet). The person must see it, asked
  at the call; a job with nobody behind it is `permission_denied`.
- `scope: "team"` needs **editor** on the folder, asked at the call
  (`permission_denied`); `mine` needs only sight.
- `color`: `#rrggbb` or `''` (`invalid`, message `bad_color: ...`).
- `icon`: one of filex's emblems (`pluginkit.FolderEmblems`: star, heart,
  check, flag, bookmark, bolt, cloud, home, briefcase, person, people,
  calendar, music, photo, film, code), an earlier upload's `svg:<sha256>` of
  this tenant, or `''` (`invalid`, message `bad_icon: ...`).
- `svg`: the markup of the person's own icon, which then IS the icon
  (`icon` is ignored). At most 16 KiB (`too_large`, message
  `svg_too_large: ...`), and judged by a strict allowlist that refuses the
  file whole and never cleans it (`invalid`, the message starting with the
  code): `svg_element`, `svg_attribute`, `svg_reference`, `svg_doctype`,
  `svg_instruction`, `svg_not_svg`, `svg_no_viewbox`, `svg_too_deep`,
  `svg_malformed`, `svg_empty`. Allowed: `svg`, `g`, `path`, `circle`,
  `ellipse`, `rect`, `line`, `polyline`, `polygon`, `title`; geometry,
  `viewBox`, `fill`, `stroke*`, `transform`, `opacity`, `fill-rule`,
  `clip-rule` and inert labels (`id`, `class`, `aria-hidden`, `role`,
  `focusable`, `version`). The same gate is `pkg/pluginkit/folderlook.ValidateSVG`,
  so an app can check a value before it sends it, and the kit's fake host
  (plugintest) judges with it.

A read-only storage is no obstacle (nothing is written to it). Each write is
audited (`app_plugin.folder_look_set`) and makes open explorers reload the
folder's parent. The listing row carries the result as `look: {color, icon,
icon_url, mine}` (omitted when none); `icon_url` is filex's own picture
address (`/api/folder-looks/emblems/<name>.svg?v=…`,
`/api/folder-looks/icons/<tenant>/<sha256>.svg`, signed-in callers only,
served as an inert `image/svg+xml`), which the explorer paints as a CSS mask.

Guest side: `pluginkit.FolderLookGet(ref)`, `pluginkit.FolderLookSet(ref,
pluginkit.FolderLookChange{Scope, Color, Icon, SVG})`,
`pluginkit.LookMine` / `LookTeam`, `pluginkit.FolderEmblems`.

### `GET /api/files/plugins/users?plugin=<name>&q=`
The people-picker's directory search: `{users: [{user_id, email, name}]}`
through
the caller's tenant scope; `403 permission_denied` unless the named plugin is
running and holds `users:lookup`, `404` for an unknown plugin.

## Configuration
`FILEX_APP_PLUGINS_DISABLED=1` turns the runtime off (demo mode flips the
default to off), which also means no app is ever woken (see *The scheduled
wake-up*); demo mode stops the schedule even where the runtime is on. `FILEX_APP_PLUGIN_MAX_INPUT_MB` (256), `_MAX_OUTPUT_MB` (512),
`_MAX_WASM_MB` (64). `FILEX_APP_PLUGIN_UPDATE_CHECK=0` stops the daily update
check (the admin's "Check now" still runs; a demo never checks). Signatures use
the same `FILEX_PLUGIN_TRUSTED_KEYS` as storage plugins. Modules live under `<data-dir>/app-plugins/<name>/`, the
compilation cache and the per-call spool next to them.

## An app's public page IS a share (v3)

A plugin running an ACTION JOB may open a link for an outside participant
(`public_pages` permission; manifest `public_pages[]` declares each page's
`pin` policy `optional|required|none` and TTL ceiling). Until v3 that link was
the plugin's own construction at `/p/<token>`, with its own token, PIN,
expiry, visit ceiling and revoke. It is now a **real share**: `share_create`
opens a row in the same table as every other public link, so the
administrator sees and revokes a signature request in **Shares** like a
download, and the security properties are the ones that surface already has -
one revoke list, one expiry policy, one PIN implementation to get right, one
visit counter, one set of audit rows.

```
share_create {
  ref | path,          // the document the outsider sees; empty = the job's first input
                       // ref may name one of THIS JOB'S OUTPUTS - see below
  page_id,             // the manifest page this share renders
  subject,             // the line the public shell puts in its header
  pin: "auto" | "<4-12>" | "",
  ttl_days, max_visits,
  state: {…},          // the plugin's durable record for this link (≤ 64 KiB)
  files: [{ref, name}],// extra files exposed to the visitor (copies)
  purpose: {label, revoke?, section?}  // what THIS link is, in a list of links (v3.1)
} -> {token, url, pin?, expires_at}
```

A link hands over only what the person the job runs for may download
(`files.download`, as a download link from the Share dialog): a page-less
link asks its document, a link of one of the job's outputs and a page with
`files` copies ask every input of the job, and the answer otherwise is
`permission_denied`. A page with no `files` is the app's own content and is
not asked. At every visit the copies answer the same question about the
page's document, as its creator: when it says no they are neither listed nor
served (the page itself still opens), and a page-less link answers `404`
([RBAC.md](RBAC.md#every-file-in-a-folder-answers-the-download-rule)).

**What a link IS, in a list of links (v3.1).** A `public_pages[]` entry may
declare `"purpose": {"label": {…}, "revoke": {…}, "section": "<home section>"}`,
and `share_create` may carry one for the link it opens - the link's own wins
over its page's, and it is the ONLY way a page-less link (a plain share of a
file, e.g. a finished document handed to everybody) can say what it is. Both
are checked the same way at the door (`wasmplugin.checkPurpose`) and stored on
the row (`shares.purpose_json`, migration 00052).
My shares (`GET /api/shares`) and the admin's Shares then carry, on every
link of that page, `app: {plugin, page, label, revoke, view, section}` - the
app's own name for the link, what revoking it does (said before the revoke),
and the app's `home` view and section that shows it. `label` is required and,
like `revoke`, speaks every language the app declares.

**Visits are not downloads (v3.1, migration 00052).** Opening an app page
counts on the share's `visit_count` - what `max_visits` caps and what the app
reads as `page.visits`. `download_count` counts only an exposed file TAKEN:
`GET …/file/<ref>?download=1` (the page's Download button, the no-JS page's
link), once per download (a `Range` that does not start at 0 is the same
download). The page's own viewer fetches the file without `download=1` and is
not counted.

- `share_revoke {token}` · `share_state {token?, state?}` - read or replace
  the plugin's record for one link; inside a public-page call `token` may be
  empty. Jobs only for `share_create`. A read answers
  `{state, page: {page, subject, visits, expires_at, revoked}}`; the SDK's
  `ShareInfo(token)` returns the `page` half. `revoked` means the link no
  longer opens (it ran out, hit its visit ceiling, or somebody revoked it -
  a revoke sets `expires_at` to that moment), and a link DELETED outright
  answers `not_found` (`pluginkit.IsNotFound`). ⚠ Inside a page call the
  answer is always about the link being visited, whatever `token` says.
- **An app learns that a person ended one of its links by asking.** filex
  sends no event when a link is revoked or deleted from **My shares** or
  **Shares**; it brings the app's hourly wake-up forward to a few seconds
  from now (only for an app holding `schedule`), and the app's `tick` reads
  its links' facts as above. A link that stopped EARLIER than the
  `expires_at` share_create handed back was ended by somebody. The signing
  app closes the request that link belonged to.
- `share_max_ttl_days` on every call input is the installation's share
  ceiling; `share_create` clamps to it (and to the page's `max_ttl_days` and
  365). Offer no longer a life than it allows.
- ⚠ **`public_page_create` / `_revoke` / `_state` are the older spelling of
  exactly these three** and are still bound, so a v2 module keeps working.
  New code uses the `share_*` names; the guest SDK's `PublicPage*` wrappers
  are marked deprecated and call the same imports.
- Files are COPIED out of the call for the visitor (≤ 16 files / 64 MiB each
  / 128 MiB total, under `<data-dir>/app-plugins/public/<share id>/`); the PIN
  is returned to the app once and is never stored in clear - like every share
  PIN it is kept as a bcrypt hash plus a copy sealed under `FILEX_SECRET_KEY`,
  which the link's creator or an administrator can read back from **My
  shares** / **Shares** (`GET /api/shares/{id}/pin`, audited).
- The share row carries `plugin_id`, `page_id`, `subject`, `state_json` and
  `files_json` (migration **00046**); a share without them is an ordinary
  download link and behaves exactly as before. `app_plugin_pages`, the table
  v2 used, is **dropped** - see below.
- The link's document is the job's first input unless `ref`/`path` names
  another, and `state_get`/`state_set` on it work from public-page calls too,
  so a plugin can keep per-document facts beside the per-link record.
- ⚠ A `ref` that is neither an input of this call nor an output of it is
  `not_found`, by name. It does **not** fall back to the first input: a plugin
  that believes in a ref the host does not has a bug, and quietly delivering a
  different file to a stranger is how it stays one.

### Sharing the file the job is still writing

The document an app most wants to share is usually the one it has just made -
the signed PDF at the end of a signature round. That file has no catalogue
node while `action_run` is running: the host commits outputs to the storage
*after* the plugin returns, and a share points at a node.

So `share_create` accepts a `ref` naming one of **this job's own outputs**
(`out:N`, or an engine artefact `eng:N` - anything the call may name in
`ActionRunOutput.Outputs`). Everything about the link is settled at the ask
and returned as usual, so the answer can go straight into the mail being
composed:

```go
out, _ := pluginkit.WriteOutput("contract-signed.pdf", signed)
link, err := pluginkit.ShareCreate(pluginkit.PageCreate{
    Ref: out.Ref, Subject: "contract.pdf", PIN: "auto", TTLDays: 30,
})
// link.URL / link.Token / link.PIN / link.ExpiresAt are final here.
return &wire.ActionRunOutput{OK: true, Outputs: []wire.OutputRef{out}, …}, nil
```

- The **row** is written when that output is committed, pointing at the node
  the bytes landed on. From then it is an ordinary share: in **Shares**, under
  the administrator's revoke, behind the same PIN gate, spending the same
  visit counter, naming the file the recipient actually gets. The audit row
  is written then too, and carries `output` so it is clear why a link exists
  for a file nobody uploaded.
- It holds for **both output modes**: `sibling` (a new file beside the
  original - the share points at the new node, under its final, uniquified
  name) and `version` (a new version of the original - the share points at
  that same node, serving the new bytes).
- ⚠ **A promise the job does not keep leaves nothing behind.** If the job
  fails, or the plugin never names the output in `outputs`, no row is ever
  written and the token answers nothing. That is the reason the row waits
  instead of being written early and bound later: in `version` mode the target
  node already exists, so an early row would be a *live* link handing the
  visitor the original, unsigned document the moment the job fell over.
- ⚠ An action whose output mode is `none` keeps nothing, so a link against
  one of its outputs is refused **at the ask** rather than silently never
  opening.
- A page-less link exposes no copies, so `files: [{ref: <output>}]` - a single
  copy and nothing else - is read as "this is the document" and honoured as
  `ref`. Two copies, or one naming something this call does not know, are
  refused.

⚠ **No v2 page could be carried over, and none can be.** `app_plugin_pages`
stored only `sha256(token)` while a share stores the token itself, so an
existing `/p/<token>` cannot be turned into a `/s/<token>` without the token
nobody kept. The table shipped in no release, so this reaches development
instances only.

### The visitor's routes

They are [the public surface](BACKEND.md#the-public-surface) - the same JSON a
download share and a file request answer, because a stranger meets one shell
whichever kind of link they were sent. In short, and with the shapes in
BACKEND.md:

| Route | |
|---|---|
| `GET /api/public/branding` | who this instance says it is: name, logo, accent, footer, theme, locales. Unauthenticated and **revalidated** - a strong ETag over the body with `public, no-cache`, so a language pack installed a moment ago is offered on the next page load and an unchanged answer costs a `304` - whitelabel means a signature request from a renamed instance does not say "filex" |
| `GET /api/public/s/{token}` | the link's state. `kind: "app"` carries `app: {plugin, page, title, files: [{ref, name, size, mime}]}`; `files` only once unlocked |
| `POST …/s/{token}/pin` | `{"pin"}` → the same object plus the unlock cookie · `401 pin_wrong` · `429 locked` · `503 busy` (too many PINs of this link at once; not looked at, not counted) |
| `POST …/s/{token}/event` | `{state, event, action_id, data}` → `{surface}`, or `202 {accepted, job_id}` when the surface asks for a job. An empty body means `{"event": "open"}` and counts a visit. A job the submit-time gate turns away answers `403`/`409`/`413` (below) |
| `GET …/s/{token}/file/{ref}` | one exposed copy (`pub:N`), Range-capable, `inline`, behind the same gate. Always carries a `Content-Type` (the app's, else the one the name implies, else `application/octet-stream`). Every kind a browser does not simply show - HTML, SVG, XML, anything unknown - also carries `Content-Security-Policy: sandbox; default-src 'none'…`, so it can never run as a page of this filex; a PDF, a picture (not SVG), sound, video and plain text are shown as themselves |

- ⚠ `expired` and `revoked` are different words for different things.
  `expired` is the clock - and an administrator's **Revoke** moves the expiry
  to the moment it happened, so the visitor's screen lands there too: the
  link is stopped by the clock, so the clock is the word a stranger reads.
  (The listings do tell the two apart. A revoke also writes `revoked_at` -
  migration 00053 - which is what **My shares** and **Shares** read to say
  *Revoked*; a link revoked before v0.43.0 has no such record and still reads
  as expired there.)
  `revoked` is dead for a reason that is *not* the clock: the visit ceiling is
  spent, the file is gone, or the app that answers the link was stopped or
  removed. `locked` is neither - the PIN gate shut after five wrong answers
  and lifts by itself in ten minutes.
- The plugin's `page_event` export answers the surface; `data.page` carries
  `{subject, state, visits, visitor_ip}` and `context.inputs` lists the link's
  document (an unreadable anchor) plus the exposed copies `pub:N`. A link
  opened by a `root:` token's job lists its document only while it lies inside
  that root: moved out of it, the page is handed the copies alone, and a ref
  to the document answers `not_found`.
- A surface carrying `job` is queued on that document **as the link's
  creator** (their ACL, their storage), with `params.page_token_hash` added;
  the visitor gets `202 {"accepted": true, "job_id"}` and never sees the ops
  row.
- ⚠⚠ **That submit passes the same gate an authenticated one does.** The
  action is resolved through the *registry*, not through your manifest, so an
  action the administrator **disabled** or reserved to **administrators**, and
  any action of a **stopped** plugin, is refused at the door - a page cannot
  reach past the panel by naming an id. The creator's ACL on the anchor is
  **re-read at submit** (viewer, editor once the job writes, higher if the
  action declares `min_role`), the encrypted-folder refusal applies, a writing
  mode on a read-only storage is refused, and `params` are capped at the same
  **64 KiB** the authenticated door uses (`413`).
- ⭐ `is_admin` for that resolution is the **creator's**, never the visitor's.
  The job spends the creator's rights, so a link an administrator minted into
  an admin-only action keeps working, and a link minted by somebody else does
  not become one by being forwarded to a stranger.
- ⚠ **A link does not outlive its creator's access, or their account.** Two
  ways it ends, both by design, because the job would otherwise run under
  rights its owner no longer has:
  - the person who opened the link **loses their grant** on the document (they
    change teams, the folder's sharing is tidied, the account is demoted) -
    the submit is refused with `403 no_access`, in one sentence and with no
    detail about the instance: the link can no longer be used, ask whoever
    sent it for a new one. (`409 link_unavailable` when the action itself is
    gone; `permission_denied` when it is reserved.) A plugin should treat any
    of these as "this envelope is finished", not as a transient error to retry.
    The same `403 no_access` answers a link a `root:` token's job opened
    whose document has since been **moved out of that root**: the link
    follows its document, the root does not.
    Also `403 no_access`: a job that saves a **new version** of the document
    when the person who opened the link does not hold `files.modify` there.
  - their **account is switched off or deleted** - and this one stops the
    link at the DOOR, not at the submit: `GET …/s/{token}` reports
    `revoked: true` and every `…/event` answers **410**, so the visitor meets
    the ordinary dead-link screen instead of filling in a document that was
    never going to be accepted. ⭐ It also means `page_event` does not run, so
    a dead link cannot record a signature it will never finalise.
    ⚠ Disabling is a **pause, not a demolition**: nothing about the share is
    rewritten, and re-enabling the account makes every outstanding link work
    again.
    ⚠ A link that names **nobody** is not affected: a page your `tick`
    minted runs with no actor, so there is no account to have left. It serves
    its document as before - it simply cannot queue a job, which was already
    true (a job needs an ACL to run under).
- ⚠ A public surface may not carry `open` (below): there is no explorer behind
  a share link to send anybody into.
- The PIN gate is one implementation for every public link now. Five wrong
  answers shut it for ten minutes, counted on the share row so it survives a
  restart and holds across two instances behind one address, and the *right*
  PIN during a lock is refused too - a lock the correct answer lifts is no
  lock at all. Before v3 this existed only on app pages; a PIN on a `/s/` link
  could be walked through at the speed of HTTP.
- Links revoked or expired for more than 7 days are swept hourly (the exposed
  copies with them).

### Retired: `/p/*` and `/api/p/*`

`GET /p/{token}` **301**s to `/s/{token}`, and each `/api/p/…` leaf 301s to
the same leaf under `/api/public/s/{token}` (`/view` to the bare route - the
opening surface is an ordinary `open` event now). A link already printed,
mailed or pasted somewhere keeps working; nothing new should be built against
the old prefix.

### `GET /api/admin/app-plugins/shares`

The links apps opened: `?plugin=<name>`, `?active=true`, `?limit=`,
`?offset=`. Same rows, envelope and tenant filter as `GET /api/admin/shares`,
which carries `plugin_name` and `page_id` on every row so the Shares table can
show a plugin/page column without a lookup per row. An app that is not
installed answers an empty page rather than a 404, so a panel polling one app
keeps working through an uninstall.

## Setting an app up (0.60)

An app whose manifest has a `setup` block, or `routes`, is installed into
the state **`setup`**: loaded, running nothing. No action, screen,
interface call, wake-up, page, thumbnail, route or role of it is reached
until an administrator finishes its wizard. `setup` overlays `running` the
way `unlicensed` does, so every door that asks "is the app running" says no.
In the Apps list the row says `"state": "setup"` with an empty `state_error`
(0.60.1): waiting for the wizard is a state, not an error, and the panel words
it in the reader's language.

```json
"setup": {
  "view": "setup",
  "reset": { "warning": { "en": "Every short link stops working.", "tr": "…" } }
},
"views": [ { "id": "setup", "placement": "setup", "label": { "en": "Set up" } } ]
```

- **`setup.view`** is the app's own step: a view with placement **`setup`**,
  drawn by filex, for an administrator. Its surface answers `done: true`
  when the app's part is finished. The view may keep what it was told in the
  app's own data (`data_put`). A setup view sends nobody anywhere and queues
  no work (`open` and `job` are dropped), declares no `requires`, and no
  action names it. Leave `view` out when filex's steps are all there is.
- **`setup.reset.warning`** is said, in every language the app declares,
  before Reconfigure and removal erase the app's data.
- **The wizard** is the app's step, then filex's own: the addresses of each
  route (below), then who holds each of the app's `user_permissions`
  (the same role and person decisions Admin → Roles writes).
- **The record** is filex's (`app_plugin_setup`, migration 00138): the
  routes' addresses and whether the steps are done, by app name. Nothing of
  the app's data is in it.

| Route (platform operator) | |
|---|---|
| `GET /api/admin/app-plugins/{id}/setup` | `{state, needed, done, app_step: {view, done} \| null, routes: [{id, label, default_prefix, bases: [{id, host, prefix, tenant_id, enabled, default, url}]}], permissions: [{id, key, label, description, default}], data: {uses, driver, node_local}, warning, own_hosts}`; `own_hosts` is the host filex itself answers on, the one a host of the app's own is pointed at in DNS |
| `GET …/setup/view` · `POST …/setup/view` | the app's step: `{event, action_id, state, data}` → `{surface, app_done}` |
| `POST …/setup/routes/{route}/bases` | `{host, prefix, tenant_id, default}` → `201 {base}`, or `400 {error, field, message}` |
| `PATCH …/setup/bases/{base}` | `{enabled?, default?}`: a base is switched off or made the default, never edited |
| `DELETE …/setup/bases/{base}` | while the setup is not finished; after it, `409 setup_done` |
| `POST …/setup/complete` | `409 setup_app_step` until the app's step said done, `409 setup_no_base` until each route has a base that is on |
| `GET …/erase` | `{counts: {data_keys, data_bytes, state_rows, locks, links}, warning, confirm}` |
| `POST …/reconfigure` | `{confirm: "<app name>"}`: erases (below) and puts the app back into `setup`; `400 confirm_mismatch` |
| `DELETE /api/admin/app-plugins/{id}` | an app that keeps anything answers `409 {error: "confirm_required", counts, confirm}` until `{confirm}` (body or `?confirm=`) names it |

**What Reconfigure and removal erase:** the app's own data (all scopes),
its per-file state, its locks, the work it scheduled, and the links it
opened (revoked). The app's optional `reset` export is told first
(`{removing, settings}`), to undo anything it did outside filex; the data
goes whatever it answers. Settings and overrides are the administrator's
and stay. Reconfigure keeps the routes' addresses for the wizard to start
from, unfinished. Both are audited (`app_plugin.reconfigure`,
`app_plugin.remove`, with the counts).

## An app in each tenant

On a multi-tenant installation a tenant may have its own value of some of an
app's settings, its own answers to its setup, and may have the app off
([MULTI-TENANCY.md → Apps in a tenant](MULTI-TENANCY.md#apps-in-a-tenant)). An
app needs no code for the first and the third: it reads its settings as it
always did, and gets the tenant's.

```json
"settings": [
  { "key": "tsa_url", "type": "string", "label": "Time stamp address", "tenant_scoped": true },
  { "key": "tsa_password", "type": "password", "secret": true, "label": "Password", "tenant_scoped": true }
],
"setup": { "view": "setup", "tenant_scoped": true }
```

- **`tenant_scoped` on a setting** lets a tenant have its own value. Mark an
  address and the password that goes with it **together**. Once a tenant has a
  value of its own in a free text setting (`string`, `text`: it may be an
  address), `settings_get` answers **no** secret of the operator's to that
  tenant's calls, marked or not, locked or not: an empty value. A password you
  left unmarked is then missing, and the tenant has nowhere to give one. A
  value of its own of another kind (`bool`, `int`, `select`, `date`, `color`,
  `emblem`) stops only the marked secrets the operator has not locked.
- **`tenant_scoped` on `setup`** (it needs a `view`) offers the setup view to a
  tenant's administrator too. The call carries `context.tenant_setup: true`
  and is the tenant's: keep the answers with `data_put` in the **`tenant`**
  scope, and read the tenant's answer first, then the `app` scope's. A write
  to the `app` scope from such a call is refused (`permission_denied`). Needs
  the `data` permission to be of use.
- **An older filex.** `tenant_scoped` inside `setup` is a key an older filex
  does not know, and it refuses the manifest. Give a manifest that uses either
  key the `filex` minimum of the version that has them.

The tenant's doors, for the tenant's administrator; the platform operator names
the tenant with `?tenant=<id>`. Anybody else's `?tenant=` answers `404`, and a
single-tenant installation `409`.

| Route | |
|---|---|
| `GET /api/admin/tenant/apps` | `{apps: [{name, version, label, description, icon, enabled, blocked, settings, setup?: {view, done_at?}}]}`; `blocked` is the operator's word, `settings` how many settings the tenant may have |
| `GET …/apps/{app}` | the same, with `fields: [{field, value, own, inherited, inherited_set, locked}]`; a secret is `***` as `value` and never in `inherited` |
| `PUT …/apps/{app}/settings` | `{values: {key: "…" \| null}}`: `null` gives the setting back to the platform, `***` leaves a secret as it is, a key left out keeps what it held. `400 setting_invalid`, `403 setting_locked`, `403 not_tenant_setting`; nothing is stored then |
| `PUT …/apps/{app}/enabled` | `{enabled}`; `403 app_off_for_tenant` while the operator does not allow it. A signed-in administrator only |
| `GET …/apps/{app}/setup/view` · `POST` | the app's setup for this tenant: `{event, action_id, state, data}` → `{surface, setup}` |

The platform operator's, for a signed-in administrator:

| Route | |
|---|---|
| `GET /api/admin/app-plugins/{id}/tenants` | `{multi_tenant, settings: [{key, field, locked, withheld?}], setup, tenants: [{id, name, allowed, enabled, own: ["tsa_url"], setup_done_at?}]}`; `withheld`: a locked secret that a tenant with an address of its own is not given |
| `PUT …/{id}/tenants/{tenant}` | `{allowed}` → the same answer; `404 tenant_missing` |
| `PUT …/{id}/setting-locks` | `{keys: ["tsa_url", "tsa_password"]}`: every setting no tenant changes, replacing the list before |

An app that is off for a caller's tenant is, to that caller, an app that is not
installed: `404` on its screens, actions and files. A job that waited when it
was switched off fails with `unsupported`.

## Public routes (0.60)

An app may answer visitors with no account at addresses the administrator
gives it: a link shortener's `l.example.com/<code>`.

```json
"permissions": ["public_routes", "data"],
"routes": [ { "id": "go", "label": { "en": "Short links" }, "default_prefix": "l" } ]
```

- **An address (a base)** is a host and a path prefix, given in the setup
  wizard: **this filex's own address** with a prefix (`files.example.com/l`,
  on every tenant's own address too), or **a host of its own** with an
  optional prefix (`l.example.com`, `go.example.com/x`). A base is never
  edited (a printed address must keep meaning what it meant): it is added,
  switched off, or removed before the setup is finished.
- **What filex refuses:** on its own address a prefix that is empty or whose
  first segment is a path filex itself uses (`s`, `d`, `api`, `admin`,
  `drive`... `short_link_prefix_reserved`); a host filex answers on (its own
  address, a tenant's, the apps' interface origin, the S3 host:
  `route_host_is_filex`); a host another app answers on
  (`route_host_taken`); an address already given (`route_base_taken`). A
  prefix is one to three segments of `a-z 0-9 -`.
- **A host of its own answers its route and `/healthz`, nothing else**:
  no sign-in page, no API, no share. `/api/tls/ask` (and filex's own ACME)
  certify it. On a multi-tenant instance it belongs to one tenant.
- **A visit** is handed to the module's `route` export:

```go
type RouteInput struct {
    Route     string    // the route's id
    Base      RouteBase // {id, url}: the base as the visitor reached it
    Path      string    // what follows the base, still percent-encoded, no leading slash
    Query     string    // at most 1 KiB
    Method    string    // GET or HEAD
    Countable bool      // a person opening it: GET, not a prefetch, not a previewer or a crawler,
                        // not the same client again within a minute
    Locale    string
    Settings  map[string]string
}
type RouteOutput struct { // exactly one of the three
    Redirect string     // absolute http(s), no user name or password, at most 2048 bytes
    Page     *RoutePage // {title, text, link, link_label}: filex draws it, no HTML of the app's
    Miss     bool
}
```

- **What filex holds around every visit**, whichever app answers:
  - a redirect is `302` with `Cache-Control: no-store`, `Referrer-Policy:
    no-referrer`, `X-Robots-Tag: noindex, nofollow` and no cookie; a
    redirect that breaks the rule above is not made (`503`);
  - a page is the `page.route` template with the app's words in it - an
    administrator may edit it ([TEMPLATES.md](TEMPLATES.md#an-apps-public-address)),
    the app gives no HTML (`Content-Security-Policy: default-src 'none'`, no
    script, nothing loaded from elsewhere); a miss, too many tries and
    unavailable are `page.error`;
  - **every miss is one page**, `404`, the same bytes whatever the reason -
    never existed, deleted, ended, switched off, the app not answering the
    route now - so a guesser learns nothing from it;
  - **guessing is slow**: a client (an IPv4 address, an IPv6 /64) that was
    answered 20 misses in 10 minutes is held back for 30 minutes, 100 in a
    day for 24 hours; held back, every address it asks for is `429`, a
    link that exists included, without the app being asked. One client
    reaches a route at most 120 times a minute. Past 2000 misses an hour
    from everybody together the server log says so. The counts are per
    process;
  - a busy app is `503` with `Retry-After`, never a hang (the pool, below).
- **The call** may read and count the app's data (`data_get`, `data_list`,
  `data_incr`), ask `link_live` and read its settings. Every other host
  function answers `permission_denied`. A visit's `data_incr` is added up
  and written about once a second.
- **Warm instances.** `route` and `shorten` run on instances kept started,
  at most `FILEX_APP_ROUTE_POOL` at once (default half the CPUs, 1 to 16):
  about 0.2 ms a call instead of the 10 ms and 15 MB of a fresh instance.
  At most twice that many calls wait, each for 50 ms (a visit) or 2 s (a
  shortener call), then the answer is busy. A call has 1 s (a visit) or
  5 s; one that runs past it, crashes or runs out of memory takes its
  instance with it, and an instance is retired after 10 000 calls. When
  half of the last 20 calls failed the app is left alone for 30 s and every
  call is answered busy at once. ⚠ A warm instance keeps its globals from
  one call to the next: never keep one visit's facts in a global.
- **Screens are told the bases.** A view's `context.routes` is
  `{route id: [{id, url, default}]}` for the person's tenant, so the app's
  own page can make an address of its own.

## An app's own data (0.60)

A key-value store that belongs to the app (permission `data`): filex keeps
it beside itself, never in its own tables, and erases it when the app is
removed or set up again. The app reaches it only through these calls; it
cannot name a table or run a query.

| Host function | |
|---|---|
| `data_get {scope, key}` | `{value, rev, found}` |
| `data_put {scope, key, value, if_absent?, if_rev?}` | `{rev}`; a condition that does not hold is `busy` (claim a code nobody else has with `if_absent`) |
| `data_delete {scope, key, if_rev?}` | `{deleted}` |
| `data_list {scope, prefix, after, limit}` | `{items: [{key, value, rev}], next}`: in byte order, at most 500, `next` "" on the last page |
| `data_incr {scope, key, by}` | `{value}`: a counter key, written by `data_incr` only |

- **Scopes.** `tenant` (the default) is the call's tenant, which filex
  decides, and always the one whose settings the call reads: the person's on
  a call made for a person, the visited address's on a visit (a host of its
  own: its tenant), and for work nobody asked for (a scheduled job, a
  thumbnail) the tenant of the storage it works on - the platform's scope when
  that storage has no tenant or several. `app` is every tenant's (the
  app's configuration). An app cannot read or write another tenant's keys.
  On a single-tenant instance every call is in the platform's scope.
- **Limits.** A key is 1-512 bytes of printable ASCII (no space): every
  store orders it byte for byte, so encode a person's text before it goes
  into a key. A value is UTF-8, at most 64 KiB. An app's whole store is at
  most `FILEX_APP_DATA_MAX_MB` (256): past it a write is `too_large`.
- **Where it lives.** A SQLite file per app under
  `<data dir>/app-plugins/data/` by default: a point read is single-digit
  microseconds, but the file is **this node's** (behind several replicas
  each keeps its own). `FILEX_APP_DATA_DSN` names a PostgreSQL database of
  the apps' own instead, which every replica shares; filex's own database is
  refused there. The setup wizard says `node_local` beside an app that
  keeps data, and the server's start says it when filex runs on PostgreSQL
  or MySQL without the DSN.

## The link-shortener role (0.60)

```json
"permissions": ["link_shortener", "public_routes", "data"],
"link_shortener": { "route": "go", "requires": "use" }
```

filex offers **Get short link** beside its own links - a share, a file
request (the share dialog, My shares), an upload's answer - to a person who
holds the app's `requires` permission (whoever may make the link, without
one). One app holds the role at a time: installing or switching on a second
is refused (`shortener_taken`). The module's `shorten` export answers:

```go
type ShortenInput struct {
    Target   ShortenTarget // {kind: share|file_request|upload, url, link, name}
    Existing bool          // only the address the link already has, or "": make nothing
    Code     string        // 0.64: the person's own code for a NEW address, "" for the app's
    Bases    []RouteBase   // the route's bases for the person's tenant
    Actor    *Actor
    Locale   string
    Settings map[string]string
}
type ShortenOutput struct {
    URL     string // lies on one of Bases
    Error   Text
    OwnCode bool   // 0.64: this person may give a new address a code of their own
}
```

- `link` names a public link across calls (its token), so the app answers
  the same address for it again and asks **`link_live {link}`** → `{live}`
  whether it is still open (not revoked, not run out, its creator's account
  on, in the call's tenant). A short address whose link ended should answer
  a miss.
- **A mailed link carries its short address.** The share mail and the OS
  share sheet ask `shorten` with `existing: true` and use the answer when
  there is one.
- **A code of the person's own (0.64).** The share dialog and My shares ask
  `existing: true` first. Answer `own_code: true` there for a person who may
  choose the code (the app's own setting and permission decide), and the
  dialog draws a field beside **Get short link**; what is typed there arrives
  as `code`, trimmed, at most 128 bytes (`wire.ShortenMaxCode`; a longer one
  is refused at the door with `400 short_code_too_long`). `code` never comes
  with `existing`. Left empty, it is `""` and the app makes its own code. A
  request may carry a code without the field (an API client): the app still
  decides, and refuses a code it does not take, a taken one or one against
  its rule with `error`. An app that never answers `own_code` is offered no
  field, as before 0.64; a host before 0.64 never sends `code` and ignores
  `own_code`, so one build serves both.

| Route (signed in) | |
|---|---|
| `GET /api/files/capabilities` | `short_links: {available}`: a shortener runs and the caller holds its permission |
| `GET /api/files/short-links?share=<token>` | `{url, own_code}`: the address the link has (`""` for none), and whether the person may give a new one a code of their own (0.64) |
| `POST /api/files/short-links {share, code?}` | `{url, own_code}`; `400 short_code_too_long` (over 128 bytes), `403 permission_denied`, `404`, `409 no_shortener`, `503 app_busy`, `422 shorten_refused {message}` (the app's sentence: a taken code, one against its rule) |

The link must be one the caller may mail: its creator or an administrator,
still working, and what making it took on its item today.

## Surface component catalogue (v1)
`text`, `form` (fields = storage.Field), `steps`, `list`, `progress`,
`people-picker`, `pin-input`, `file-chooser`, `pdf-fields`, `signature-pad`,
`preview`, `divider`, `row`. The host validates every surface against this
catalogue before it reaches a browser and drops unknown node types (and caps
500 nodes / depth 8 / 8 footer actions). `pdf-fields` and `signature-pad`
arrive with the sign track (M3); everything else is M2.

### `pdf-fields`: define the boxes, then place them (v3 §3.3)

The node has four modes, and the first two are the author's two **jobs**:

| `mode` | What is on the screen | What comes back |
|---|---|---|
| `define` | the boxes as cards - name, whose it is, required, a text box's rule and face. **No document.** | the whole `fields[]`; a box with no place yet carries `"placed": false` |
| `place` | the document, and the boxes that still need a place. Choose one, tap the page. Nothing to type into. | the same list, with `placed` gone from whatever was put down |
| `edit` | both at once - the one-screen form, for a plugin that wants it | the whole `fields[]` |
| `fill` | the signer's own boxes | `{fields: [{id, value, …}]}` |

⚠⚠ Why they are separate: naming a box and finding a place for it are two
different decisions, and a screen that asks both at once (a palette of types,
a rectangle under the pointer, a strip of properties for whichever box is
selected) is the one the owner sent back twice. A plugin that splits them
gets a step that asks *what is wanted of whom* and a step that asks *where*.

A host that receives `"placed": false` must not draw that box on a page - it
is not anywhere yet - and a plugin must refuse to send a request while any of
them is still waiting.

**v3.1, the owner's second pass (2026-09-21):**

- A `signature`/`initials` box carries `style: "typed"` when it is a name
  typed in `font` rather than a drawing (absent = drawn). The editor asks
  *how it is signed* (Drawn / Typed) and offers a face only for a typed one;
  a drawn signature's face was a control that changed nothing.
- The node may offer `stamp_lines: [{id, label: Text, examples?: {<signer
  id>|"*": Text}, default?: bool}]` - what the plugin can print under a
  signature. Each signature/initials box then carries its own `lines` (ids,
  in catalogue order; absent = the `default` ones, `[]` = nothing), and
  the card previews them in the plugin's own words (`examples`). ⚠ The
  values are the plugin's to fill from its signing record - nothing typed on
  this screen reaches the paper.
- A date / text / checkbox box's owner is labelled **Filled by** (tr
  **Dolduran**), a signature's **Signer**; "Anyone" is shown chosen on a box
  that has no assignee.
- In `place` the hint and the selected box's controls share ONE strip of
  constant height, so choosing a box no longer re-fits (and redraws) the
  document, and a new surface carrying the same `src` no longer reloads it -
  the two causes of the flicker, and of a dragged box jumping to the
  page's edge, that the owner reported.

### A surface may send the person to a file (v3)

```json
{"open": {"path": "docs://reports/nda.pdf", "action": "fill"}}
```

The client goes to that file and starts the named screen on it - `action` or
`view`, never both; naming neither just opens the file. This is what lets a
home screen be a list of *documents* rather than a list of names: a row is
clicked and the person lands where the work is, instead of reading a label
and then hunting for the file themselves.

Two checks, in two places, because they know different things. The **host**
verifies that the screen belongs to the plugin that answered (a surface
naming somebody else's action is a plugin error). The **handler** checks the
path against the ASKING person's permissions, because that is where a
caller's rights are known - a screen must never become a way to look at a
file the person could not have opened themselves. A path that does not pass
drops the link rather than failing the screen: the person still gets their
surface, just without a door they were never allowed through.

⚠ A public page's surface may not carry `open`; an anonymous visitor has no
explorer to be sent into, so the host strips it.

### Node props (M2, fields revised in v3)
Every node may carry `id`; a node with `id` that holds a value contributes
`data.values[id]` to the next event. `Text` = `{en, tr}` map or a plain string.
- `text` - `{text: Text, tone?: "muted"|"danger"|"info", heading?: bool}`.
- `divider` - no props. `row` - `children` only (drawn side by side).
- `form` - `{fields: Field[], values?: {key: any}}`. Field = the storage
  descriptor field (`key, type, label, help, required, secret, default,
  placeholder, options, min, max`, plus the v3 three below; `label`/`help`
  may also be Text). `type` is `string | password | int | bool | select |
  text | date`. Edits post
  `event: "change"` (debounced 300 ms) with `data.values`; `submit` carries
  the current values too. `errors[key]` on the surface marks a field invalid.
- `steps` - `{items: [{id, label: Text, state: "done"|"active"|"todo"}]}`.
- `list` - `{columns: [{key, label: Text, width?, sortable?, align?,
  format?}], rows: [{id, cells: {key: Text}, actions?: [{id, label: Text,
  danger?}], sort?: {key: string|number}}], empty?: Text}`. A row action posts
  `event: "action"`, `action_id`, `data.row_id`. **v0.43:** `format: "date"`
  (cells `YYYY-MM-DD`) or `"datetime"` (RFC 3339) hands the host the machine's
  value; it is printed the way the explorer prints dates (the reader's
  language and clock; a calendar day is never moved by a time zone) and the
  column sorts by the value. Anything else in such a cell (a dash) is shown
  as sent. An older host shows the value itself.
  ⚠ Drawn by filex's ONE table - the explorer's own (v0.43) - so a person can
  resize, sort, hide and move the columns, and the arrangement is remembered on
  their account per app and node (`app.<plugin>.<node id>`; give the node an
  `id` if two lists on different screens should not share one). The fields
  after `label`/`cells` are optional and additive; a plugin written against the
  first contract draws the same rows:
  - `width` - opening width in px, clamped to 60-900 (what a person could drag
    it to).
  - `sortable` - default **true**: the node carries every row, so sorting what
    is on screen is sorting the list. Say `false` for a column whose order is
    meaningful as sent.
  - `align` - `left` (default), `right` (numbers) or `center`.
  - `rows[].sort` - the raw value to sort a column by where the cell is
    formatted for people: `{"size": 1048576}` beside `"1 MB"`, an ISO
    timestamp beside "3 days ago". Without it the cell's text sorts in the
    viewer's collation, digits read as numbers.
  The first column is the lead: never hidden or moved, and frozen on the
  leading edge while the rest scroll under it. Row actions are ONE labelled
  Actions control on the trailing edge, frozen the same way; a row with no
  actions draws none. ⚠ A column is frozen only while it leaves the columns
  sliding beneath it room to be read - in a pane too narrow for that (an
  app's list in the details panel is ~265px) nothing is pinned and the row
  scrolls as one piece, and the lead gives way to its own minimum rather than
  taking the whole pane. Nothing is ever hidden for want of room: a table
  narrower than its columns scrolls, and in a pane that cannot hold the lead
  and the first three columns side by side even at their minimums (the
  details panel, a phone) each row is drawn stacked - the lead and the
  Actions control on one line, the other cells on a line under it that
  wraps when it must, each value with its column's name before it and " · "
  between them (filex 0.56.1). Nothing to declare for it. `plugintest`
  flags an out-of-range width, an unknown `align` and a `sort` key with no
  column.
- `progress` - `{value: 0..100 | null, label?: Text}` (null = indeterminate).
- `people-picker` - `{id, value: [{email, user_id?, name?}], multi?: bool,
  allow_external?: bool}`. Internal users are searched through
  `GET /api/files/plugins/users?plugin=<name>&q=` (answers only when the
  plugin holds `users:lookup`; 403 otherwise → the picker offers free email
  entry only). Value goes into `data.values[id]`.
- `pin-input` - `{id, length?: 4..8}` → `data.values[id]` string.
- `file-chooser` - `{id, kind: "file"|"dir", value?: "adapter://rel"}` → the
  explorer's own destination picker; `data.values[id]` = adapter-qualified path.
- `preview` - `{path: "adapter://rel"}` - the explorer's existing preview of
  a storage file (thumbnail/viewer); call-scoped refs are not previewable.

### Theme tokens, node by node

An app never styles its screen: it describes it, and filex draws every node
with its own components. So whatever paints filex paints the app - the
built-in palettes, an operator's own theme (its colours, corner radius and
face), light and dark, right to left - with nothing for the app to do. An app
cannot opt out and cannot bring colours of its own; a signer's `color` in
`pdf-fields` is the one exception, below.

The table is what the host guarantees. `web/tests/quality/surfaceTokens.test.ts`
fails the build when a node's CSS carries a fixed colour, a fixed corner or a
fixed face, and it finds a NEW node's rules by itself (every CSS block a
plugin component uses that no other screen does).

| Node | Reads | Fixed on purpose |
|---|---|---|
| `text` | `--fe-text` (inherited); `--fe-text-muted`, `--fe-danger`, `--fe-primary` for the three tones | - |
| `divider` | `--fe-border` | - |
| `form` | filex's own field components, the same as the storage and settings forms: `--fe-bg`, `--fe-border-strong`, `--fe-primary` (focus, a chosen button), `--fe-bg-selected`, `--fe-danger`, `--fe-radius` | - |
| `steps` | `--fe-text`, `--fe-text-muted`, `--fe-border-strong`; the current step's disc is `--fe-primary` with `--fe-text-on-primary` on it, a finished step's tick `--fe-primary` | - |
| `list` | the explorer's one table (DataTable), so every token it reads | - |
| `progress` | track `--fe-border`, bar `--fe-primary`, pill corners | - |
| `people-picker` | chips `--fe-bg-elev` + `--fe-border-strong`; the avatar `--fe-primary` with `--fe-text-on-primary` on it | - |
| `pin-input` | the form input's tokens; `--fe-danger` when refused | - |
| `file-chooser` | `--fe-bg`, `--fe-border-strong`, `--fe-radius`, `--fe-text-muted` while empty | - |
| `preview` | `--fe-bg-elev`, `--fe-radius`, `--fe-text-muted` | the file itself |
| `pdf-fields` | the chrome: `--fe-bg`, `--fe-bg-elev`, `--fe-border*`, `--fe-primary` (the selected box), `--fe-radius*`, `--fe-shadow-sm`, `--fe-text*` | **Document space**: the page is white and the ink on it dark in every theme, because it is the PDF. **Signer colours** (`SIGNER_PALETTE`, or the plugin's own `signers[].color`) are identity colours, like a file type's: the same in every theme, so a signer is one colour on the page and on the card. The number on a card takes its ink from that colour (`inkOn`: white or near-black, whichever reads), never from `--fe-text-on-primary`, which is dark in dark mode |
| `signature-pad` | the frame `--fe-border-strong` (`--fe-danger` when invalid), `--fe-radius`; the hint `--fe-text-muted`; "Signed" `--fe-ok`; the mode and face buttons are filex's buttons | **Paper**: the pad is white and the ink `#111111` in every theme - see below |
| sections, footer | tabs `--fe-text`, `--fe-text-muted`, `--fe-primary`; the footer is filex's buttons | - |

**Why the pad stays white in dark mode.** A signature is a picture bound for a
PDF, and the pad exports exactly what it shows. A dark pad would need light
ink on the screen and dark ink in the file - two renderings of one gesture -
and the other two ways in could not follow at all: an uploaded picture of a
signature is usually dark on white, and a typed one is rendered into the same
PNG. Showing the paper keeps what the signer sees identical to what is
stamped, and it sits beside the PDF page, which is white for the same reason.
Nothing on it comes from the theme, so it needs no redrawing when the theme
changes; its frame is CSS and turns with the rest.

**Light and dark while the screen is open.** An app's page in the admin panel,
its full-page view and its public page turn with the window: the panel hands
the page the mode as it is painted (`web/src/lib/theme.ts` → `liveTheme`), and
the public page follows the operating system (`composables/useSystemDark.ts`)
unless its host forced a mode.

**Not themed, for anyone.** Font sizes, spacing and control heights are
metrics, not a palette (`packages/core/src/lib/themes.ts`), so they are the
same on an app's screen as on filex's own. The compact density is a setting
of the file list, so it tightens the explorer's rows only, as it does for
filex's own tables.

### Fields, and what a step may ask (v3)

Three rules the renderer enforces, so no plugin can break them. They come
from a wizard step that showed eight fields, four buttons, a dropdown whose
options nobody could read without clicking, an "advanced" block hiding the
rest - and two defaults that contradicted each other ("signed document goes:
a new version of this file" above a box asking for the new file's name).

1. **No dropdowns anywhere in a surface.** A `select` renders as a row of
   choice buttons - one selectable, or several with `multi: true`. Every
   option is readable without a click, which is the entire reason. A `select`
   with no options cannot render at all. `multi` means nothing on any other
   type; a `select`'s value stays a string (single) or a list of strings
   (multi).
2. **No hidden sections.** `Field.Advanced` is **gone** from the contract and
   ignored where an older manifest still carries it. If a field matters it is
   on the step; if it does not, it is not in the manifest.
3. **One step asks one thing** - at most one primary button, plus Back. The
   `steps` node is the spine of a multi-step surface.

**Texts in every language (v3.1).** A manifest setting's `label`, `help` and
`placeholder`, and an option's `label`, may be a string or a
`{"en": …, "tr": …}` map (`wire.Field.I18n`); the admin panel reads the map
in the reader's language. The wake-up line (`tick`'s `note`) is stored in
every language the app gave, the host's tally beside it in the same one.

```go
type Field struct {
    …
    ShowWhen     *Condition `json:"show_when,omitempty"`
    RequiredWhen *Condition `json:"required_when,omitempty"`
}
type Condition struct {
    Key    string   `json:"key"`     // another field in the same form
    Equals []string `json:"equals"`
}
```

`show_when` hides a field until another field in the same form holds one of
the given values; `required_when` makes it required only then. So "the name
of the new file" appears only when the output is a new file, and is required
once it does. ⚠ Both are checked on the client **and re-checked by the host
at submit**: a value belonging to a hidden field is **dropped before the job
runs**, so it cannot arrive as a surprise, and a `required_when` field left
empty refuses the job. A field that is `show_when`-hidden and unconditionally
`required` cannot be filled - use `required_when`.

- `bool` renders as a two-button Yes / No when it decides something the
  person must read, and stays a plain toggle for an on/off switch. **`style`
  says which**: `"choice"` for the two buttons, `"switch"` for the toggle.
  Left empty the client guesses - `options` or `required` mean a decision,
  anything else a switch - so say it whenever the answer matters ("should
  this installation add time stamps?" is a question, not a tickbox). ⚠ A
  `select` ignores `style`: it is choice buttons either way, because rule 1
  leaves it no dropdown to fall back to.
- `date` is a field **type**. The `date` rule on text fields is gone (below).
- `color` (0.66) is a colour chosen by sight: swatches from `options` (each a
  `#rrggbb` value with a label; filex's palette when there are none) and a
  HEX box. The value is `#rrggbb` or `''`; the host refuses anything else
  (`color`).
- `emblem` (0.66) is one of filex's folder emblems, drawn as the folder will
  draw it: `options` names the ones offered (usually all of
  `pluginkit.FolderEmblems`). The value is a name or `''`; the host refuses a
  name filex does not have (`emblem`).

⚠ These rules hold on **every** screen that draws a plugin's fields - the
surface a plugin opens AND the admin's own settings screen for the installed
app (Apps and plugins → Apps → the app's **Actions** menu → Details → Settings), which maps the manifest's
`settings` through the same one mapper. A `multi` setting is stored
comma-separated, because `GET/PUT …/settings` carries `map[string]string`.

### Placements (M2, `page` added in v2)
- `modal` - opened by an action (`run` answers `{surface}`) or directly.
- `page` - like `modal` on the wire (same view routes, same events) but the
  client opens it as a full page in a NEW TAB (`/apps/{plugin}/{view}?path=`)
  instead of a dialog; for wizards with a document beside them. The action
  row says `view_placement: "page"`. ⚠ In this placement a `pdf-fields` node
  takes the whole viewport minus the step header and footer and fits the page
  to it (the zoom controls stay) - a signature page that needed scrolling in
  two directions is the complaint the placement was added for.
- `inspector` - listed in `GET /api/files/plugins/actions` → `views[]`; the
  details panel shows a collapsible section per matching view (applies rule
  against the selected item) and loads `GET …/views/{p}/{v}?path=`.
- `home` - a row under "Apps" in the side navigation; opens the view with no
  path (`GET …/views/{p}/{v}`), drawn full-size. That is the explorer's side
  bar for everybody the view is offered to, and - for an administrator - also
  an **Apps** heading in the admin panel's menu (*Apps and connections*), one row per
  running app's home view (`/admin/apps/{plugin}/home/{view}`), read from the
  same `views[]` answer; with no such view the section is not drawn at all.
  **v3.1: a page of its own, in the same tab.** The explorer's row opens
  `{base}app/{plugin}/{view}` (the SPA's `app-home` route, laid out like
  **My shares**: a way back to the files, the title, the screen) when its
  host sets `config.appHomePage` and handles `open-app-home`; a host that
  does not keeps the dialog. ⚠ `/app/`, not `/apps/` - that is the new-tab
  `page` view and the admin panel's copy.
- **Sections (v3.1)** - a `home` surface may carry `sections: [{id, label:
  Text, count?}]` and `section` (which one it is). The FRAME draws them as a
  menu (the product's tab strip, a count beside each label) and keeps the
  open one in its address, `?section=<id>`, pushed as history: Back walks the
  sections, a link - a notification's - names one. Opening a view with
  `?section=` hands the plugin `data.section` on the `open` event; a plugin
  answers any unknown section with its default and says which it drew. The
  signing app's Signatures page is the first: *Waiting for my signature · I
  asked for these · I have signed these · Every request* (administrators) ·
  *How it works*, one table each.

## Languages (v3)

A `Text` is `{en, tr, …}`, so a plugin could always answer in any language it
liked - and end up half in one, a pad saying "Çiz / Yaz / Yükle" under an
English heading, because nothing checked. Two manifest keys close that:

- **`languages: ["en", "tr"]`** - what the plugin promises to speak (empty
  means `["en"]`, and `en` must be in the list because `en` is the fallback
  everywhere a `Text` appears). ⚠ **Every string the plugin shows must carry
  every language it declares**, and the host **refuses the install** when the
  `describe` answer has a `Text` missing one. An author should see a
  half-translated screen before a person does; `pluginkit/plugintest` checks
  the surfaces too, at `go test` time.
- **`ui_locales: {"es": {"ctx.download": "Descargar", …}}`** - languages for
  **filex itself**, by filex's own string keys: ONE flat dotted namespace over
  both catalogues (the explorer's `packages/core/src/locales/en.ts` and the
  admin panel's `web/src/locales/en.json`, addressed by dotted path). The host
  lists them in the language list every picker offers (the public shell
  included), marks them with the app, and drops them when the app is removed
  or switched off. A missing or empty key falls back to English; an unknown
  key is ignored. The limits are **bytes** - 1 MiB per language, 4 MiB per
  manifest, 4 KiB per string, 128-byte keys of dotted `[A-Za-z0-9_-]`
  segments (`__proto__`, `constructor`, `prototype` refused), a 16 MiB
  manifest document - sized for a complete translation
  (`backend/pkg/pluginkit/wire/langpack.go`). The format, grammar per
  catalogue and tooling: [PLUGIN-KIT.md → Writing a language pack](PLUGIN-KIT.md#writing-a-language-pack).

### Language packs (no module)

A manifest with `ui_locales` and no `actions`, `views`, `public_pages`,
`settings`, `permissions` or `wasm` is a **language pack**
(`wire.Manifest.IsLanguagePack`):

- **Install** takes the manifest alone: multipart without the `wasm` part; a
  GitHub install fetches `filex-app.json` and nothing else; a URL install
  takes `manifest_url` with `url` empty (a given `sha256` pins the manifest).
  A module sent with a pack is refused (`manifest_invalid`), and a manifest
  that is NOT a pack still needs its module (`no module supplied`).
- **Integrity** moves to the manifest: `sha256` on the row is the manifest's,
  and on an instance with `FILEX_PLUGIN_TRUSTED_KEYS` the detached signature
  is over the manifest's sha256.
- **Runtime**: none. `running` means *serving its languages*; enabling,
  disabling, upgrading (either way across the pack/app line) and a restart
  never compile anything.
- **Status** (`GET /api/admin/app-plugins`, and the `plugin` of the detail)
  carries `kind` (`app` | `language_pack`) and `languages: [{code, keys,
  translated, unknown, total, percent, rtl}]` - coverage of the catalogue the
  running binary embeds (`admin/i18n/filex-catalogue-en.json`); `total: 0`
  means the binary has none and coverage is unknown. `percent` is floored.
- **The dry run** (`?dry_run=1`) adds `kind`, `manifest_sha256` (a pack) and
  the same `languages` rows, so the review can say *language pack* and how
  much it covers.
- **Updates**: installed from GitHub (a branch) or an address, a pack follows
  it and moves to a higher `version` by itself - it asks for no permission,
  so there is nothing to approve. A pack whose new version brings a module
  waits for approval ([APP-PLUGINS.md → Updates](APP-PLUGINS.md#updates)). `rtl: true` marks a right-to-left language - the interface
  is laid out right to left in it ([RTL.md](RTL.md)).

### The two public reads

- `GET /api/public/branding` → `locales` (codes) and `ui_locales`: one row
  per added language, **without strings** -
  `[{"code": "es", "source": "plugin", "plugin": "lang-es", "rtl": false}]`.
  ⚠ It was a map of every string of every language until v0.43.0, while the
  browser read a list - no pack's string ever reached a screen.
- `GET /api/public/ui-locales/{code}` → `{"code": "es", "strings": {…}}`, one
  language merged over every running app that ships it (first app by name
  wins a contested key; empty values are left out). `404` when no running app
  ships it. Both are unauthenticated and revalidated - `Cache-Control:
  public, no-cache` with a strong ETag over the body, so a pack installed,
  upgraded or removed a moment ago reaches the next page load and an
  unchanged answer is a `304` with no body (the strings table is ~300 KB for
  a complete language, so that matters). They were `max-age=60` until
  v0.43.0, which is how an installed language could take a minute to appear.
  The browser fetches the strings of the one language somebody picks, once
  (`packages/core/src/lib/uiLocales.ts`).

## An app's own interface (v4)

An app may bring its **own interface** - HTML, CSS and JavaScript it wrote -
instead of (or beside) filex-drawn surfaces. filex serves it from the app's
package and runs it in a sandboxed frame; the only way out of that frame is
the bridge below, and filex decides every call. Operators read
[APP-PLUGINS.md → An app's own interface](APP-PLUGINS.md#an-apps-own-interface);
authors read [PLUGIN-KIT.md → Writing an interface](PLUGIN-KIT.md#writing-an-interface).
Every rule below was measured in Chrome 153, Firefox 150 and WebKit 26.4
(2026-09-27) before it was written.

There are still exactly **two kinds of plugin**: storage plugins and apps. An
app is a module (the wasm engine), an interface, or both:

| The app has | Its manifest carries | Example |
|---|---|---|
| a module only | `wasm` | the converter, the signing app |
| an interface only | `ui` | draw.io: the editor is JavaScript, there is nothing for a module to do |
| both | `wasm` + `ui` | an interface that asks its module to do the heavy part (`engine.call`) |

### Manifest

```json
{
  "name": "drawio",
  "version": "1.0.0",
  "permissions": ["files:read", "files:write"],
  "ui": {
    "bundle": { "url": "https://github.com/<o>/<r>/releases/download/{tag}/ui.zip", "sha256": "<64 hex>" },
    "csp": ["wasm-unsafe-eval"],
    "external": [
      { "url": "https://fonts.example.net/inter/", "as": "font", "reason": { "en": "The Inter typeface" } },
      { "url": "https://cdn.example.net/katex@0.16.9/katex.min.css", "as": "style", "sha256": "<64 hex>", "reason": { "en": "Maths" } }
    ]
  },
  "views": [
    { "id": "editor", "placement": "viewer", "ui": "index.html",
      "applies": { "ext": ["drawio", "dio"] }, "label": { "en": "draw.io" } }
  ]
}
```

- **`ui.bundle`** - a zip of the interface's files. `url` takes `{tag}` like
  `wasm.url` (a relative address is read from the repository at that ref);
  `sha256` pins the zip and is **required** for a GitHub or URL install. An
  upload sends the zip as the multipart part `ui`.
  - Checked at install, never at serving time: at most
    `FILEX_APP_PLUGIN_MAX_UI_MB` (default 128) MiB zipped, 512 MiB unzipped,
    20 000 files, 64 MiB per file; names are forward-slash relative paths with
    no `..`, no `.` segment, no backslash, no drive or leading slash, no
    duplicate (case-insensitively), no symbolic link; every file has an
    extension on the served list (HTML, scripts, styles, JSON, source maps,
    wasm, images, fonts, audio, video, text, XML) or none at all (`LICENSE`).
  - The zip is kept as it is and served **from its own index**: nothing is
    unpacked, so no request path is ever joined onto a directory.
- **`ui.package_fetch`** - `true` lets the interface **read its own
  package** with `fetch` / `XMLHttpRequest` (draw.io loads its stencils,
  shapes and translations that way). Only THIS version's files: the page's
  `connect-src` and Chrome's `Connection-Allowlist` name the package's own
  path (`<P>`) and nothing else - not another version, not another app, not
  filex's API or pages, not the network. A permission (`ui:package-fetch`),
  on the review as "reads its own package". Without it, `connect-src 'none'`.
- **`ui.download`** - `true` lets the interface hand the person a file to
  keep on their own disk (`ui.download` in the bridge, `fx.download` in the
  SDK): an export, a PNG of the drawing. filex does it - a sandboxed frame
  cannot download - on a gesture in the frame or the person's yes, never
  over 256 MiB. A permission (`ui:download`), on the review as "can save
  files to your computer - each time you allow it".
- **`ui.frame_package`** - `true` lets the interface open **pages of its own
  package in frames of its own** (an editor that puts the document in a
  frame, as ONLYOFFICE's `DocsAPI.DocEditor` does with its editor page). The
  page's `frame-src` and `child-src` name the package's own path (`<P>`) and
  nothing else - never `data:` or `blob:` (a document of the page's own
  making would be a realm the bootstrap never ran in), never another
  version, another app, a page of filex or the network. A framed page is a
  page of the package, so it is served like every other: the policy built
  from the same grant, `sandbox allow-scripts` (an opaque origin of its own,
  not the framing page's), the bootstrap first. The frame filex drew is the
  only one the bridge answers (`event.source`): a framed page talks to it
  with `postMessage`, never to filex. A permission (`ui:frame-package`).
  filex 0.55 and later.
- **`ui.connect_blob`** - `true` puts `blob:` in the page's `connect-src`:
  the interface reads, with `fetch` / `XMLHttpRequest`, a `blob:` address it
  made itself (a document it unpacked in memory, for an editor that only
  loads from an address). Nothing else changes: no network address, not
  `data:`. A `blob:` address is bound to the origin that made it, and every
  framed page is an origin of its own (whether one may read another's
  differs between browsers), so the page that reads one makes it (hand the
  bytes over with `postMessage`; an `ArrayBuffer` transfers). A permission
  (`ui:connect-blob`). filex 0.55 and later.
- **`ui.print`** - `true` lets the interface hand filex a PDF to print
  (`ui.print` in the bridge, `fx.print` in the SDK): a sandboxed frame may
  not open the browser's print dialog, so filex prints the PDF from a page
  of its own ([Printing a PDF](#printing-a-pdf-uiprint-055)). filex asks
  every time and prints on the person's click on its Allow, never over
  64 MiB. Nothing in the interface's policy changes. A permission (`ui:print`), on the review as
  "can print documents it hands to filex - each time you allow it": the
  same kind as `ui:download`, since the print dialog can save the PDF too.
  filex 0.55 and later.
- **`ui.camera`** - `true` lets the interface ask for pictures from the
  person's camera (`ui.camera` in the bridge, `fx.camera` in the SDK). filex
  opens the camera in a dialog of its own; the interface gets the pictures the
  person took and kept, never the camera
  ([Pictures from the camera](#pictures-from-the-camera-uicamera-075)). The
  frame's own policy keeps the camera shut. A permission (`ui:camera`), never
  given by default. filex 0.75 and later; an older filex refuses the manifest
  (`"filex": ">=0.75.0"` says why in its own words).
- **`ui.csp`** - exceptions to the interface's script policy:
  `"unsafe-eval"` (`eval`, `new Function`) and `"wasm-unsafe-eval"`
  (WebAssembly compiled in the page). Each is a permission (below). They open
  no network channel (measured); they make a mistake inside the interface
  easier to exploit.
- **`ui.external`** - addresses outside the package the interface loads.
  - `as` is `style`, `font`, `img` or `media`. **`script` is refused**: a
    script from anywhere but the approved package would make the package's
    sha256 meaningless. **`connect` is refused**: an interface that needs data
    asks its module, which holds an `http:<host>` permission the
    administrator approved, and every such request goes through the server's
    guarded client.
  - `url` is `https://`, a whole host (no wildcard), no query or fragment; a
    full file, or a path prefix ending in `/`. It is written in ONE plain
    form, because it goes as it is into the page's policy and into Chrome's
    `Connection-Allowlist` (a URLPattern): a lower-case public host name (not
    an IP address, not `.local`, `.internal`, `.corp`, `.home.arpa`, `.test`
    and the like), an optional port, and a path of letters, digits,
    `. _ ~ @ - /` and `%HH` escapes (never an escaped `/`, `\`, `.` or NUL).
    Anything else - a quote, a backslash, a non-ASCII letter, `( ) { } + :` -
    is refused at install, and a grant row holding one is not read.
  - **With `sha256`, the file is mirrored**: filex downloads it once at
    install, checks the hash and serves it from the package's own address as
    `ext/<host>/<path>` - the interface refers to
    `ext/cdn.example.net/katex@0.16.9/katex.min.css`, and no browser ever asks
    `cdn.example.net`. Not a permission: nothing leaves the reader's browser.
    Only a full file can be mirrored.
  - **Without `sha256`, the address is live**: the reader's browser fetches
    from it. That is a permission (`ui-net:<as>:<url>`), and the review says
    what it means: the address's owner sees who uses the app and when, and
    the interface can put data from the open file into those requests'
    addresses. ⚠ A policy cannot stop that: measured, `lib.css?leak=<64 KB>`
    reached an address allowed for exactly one file, in all three browsers.
  - `reason` is shown beside the address at review, in every language the app
    declares.
- **`views[].ui`** - the file (in the bundle) a view opens. A view is drawn
  EITHER by the app's surfaces (no `ui`) OR by its interface (`ui`), never
  both. `placement` gains **`viewer`**: the interface opens a file the way
  filex's own viewers do - clicking the file, *Open with* - and takes the
  preview's place. ⚠ A viewer NAMES what it opens: its `applies` has a
  non-empty `ext` or `mime` list (a family like `image/*` is fine, `*/*` is
  not), `kind` is `file`, and each kind is a line of the review
  (`ui-viewer:`, below). A viewer with no rule would have been the default
  viewer of every file the person opened, so it is refused at install.
- **`new_documents`** - rows the app adds to filex's **New document** menu
  (below).
- **No module.** A manifest with `ui` and no `wasm` is an app with an
  interface and no engine. It may declare only views that have a `ui`,
  actions that open such a view, settings, and the permissions the bridge
  uses (`files:read`, `files:write`, `settings`). ⚠ Not `state`: that is the
  module's per-file state (`state_set`); the interface's own small store
  (`state.get` / `state.set`) needs no permission - it is the person's, kept
  in their account preferences, 16 KiB per app. An action that
  would run a module, a public page, a wake-up or a permission only a module
  can use is refused at install, with the reason.

### New documents

```json
"new_documents": [
  { "ext": "drawio", "label": { "en": "draw.io diagram", "tr": "draw.io diyagramı" },
    "view": "editor", "template": "filex/blank.xml" }
]
```

A row of the **New document** dialog, under **Apps**, in the app's own
words: the person names the file and picks the folder as for any new
document, the file is made - a copy of `template` (a file of the interface's
package), or empty - and opens in `view`. Where the server keeps drafts it is
a draft until its first save (issue #71), like any other new document.

- `ext` is the kind, lower-case, no dot; the file always carries it.
- `view` is one of the app's `viewer` views, and it must open that kind.
- `template` is a path inside the bundle, on the bundle's served list (a
  blank diagram as `filex/blank.xml`, not `.drawio`), at most 16 MiB; a
  bundle that does not hold it refuses the install.
- `label` in every language the app declares. At most 8 rows, each kind
  once. The app needs `files:write`: a new document is saved by it.
- Each kind is a permission, `ui-new:.<ext>` (below): an update that adds a
  kind asks again.
- The explorer is told the rows in `capabilities.newdoc_types`
  (`group` / `requires` `"app"`, `key` = `app:<plugin>:<ext>`, `app: {plugin,
  view, label}`), a signed-in person only, and only while the app runs with
  the kind granted; the create call names the row by its `key`
  (`POST /api/files/manager?action=newfile` or `POST /api/files/drafts`,
  `{path, name, type: "app:drawio:drawio", exact_name}`).
- A family an app's row makes is not said to be missing: with no document
  server, an app offering `.docx` rows means the dialog does not say "Office
  documents need an office engine" (`capabilities.newdoc_withheld`, #217).

![New document with an office app installed: its .docx, .xlsx and .pptx rows, and no line asking for a document server](https://filex.sh/shots/officeapp/newdoc-office-app-1280.d93599ae636c.png)

### Permissions an interface adds

Derived from the `ui` block - never written into `permissions` (listing one
there is refused, so the manifest has ONE place that says it) - and part of
the grant exactly like the others: the review lists them, the install must
grant them, an upgrade that adds one answers `permissions_changed`.

| Permission | Meaning at review |
|---|---|
| `ui` | Runs its own interface in your browser, in a sandbox |
| `ui:eval` | Its interface may run code it builds while it runs (`unsafe-eval`) |
| `ui:wasm-eval` | Its interface may compile WebAssembly in the page (`wasm-unsafe-eval`) |
| `ui:package-fetch` | Its interface reads its own package - the files of this version and the ones an administrator adds to it, nothing else (`ui.package_fetch`) |
| `ui:download` | Its interface can save files to your computer - each time you allow it (`ui.download`) |
| `ui:frame-package` | Its interface opens pages of its own package in frames inside it - this version's pages only, each in the same sandbox and under the same rules as the interface (`ui.frame_package`) |
| `ui:connect-blob` | Its interface reads `blob:` addresses it created itself in your browser - such an address reaches no server (`ui.connect_blob`) |
| `ui:print` | Its interface can print documents it hands to filex (a PDF) - each time you allow it; the print dialog can also save the PDF (`ui.print`) |
| `ui:camera` | Its interface can ask for pictures from your camera: filex opens the camera, you take the pictures, and the app gets the ones you keep (`ui.camera`, filex 0.75) |
| `ui:media-stream` | Its interface plays the streams filex makes for it from files you open with it, and may play them full screen (`ui.media_stream`, filex 0.63, [Streaming media](#streaming-media-mediastream-063)) |
| `files:e2e-plaintext` | Opens files in encrypted folders you have unlocked - your browser decrypts each one you open with it and hands this app its contents in the clear, and encrypts what the app saves; the app sees every such file opened with it, the server still holds only encrypted data. Derived from the manifest's `encrypted_folders` block, not from `ui` (filex 0.56, [A file of an encrypted folder](#a-file-of-an-encrypted-folder-in-the-clear-encrypted_folders-056)) |
| `files:co-edit` | Lets several people edit a file it opens together: what each of them changes reaches the others through filex's relay, sealed, and a session's unsaved changes are kept until somebody saves them (up to 30 days). Derived from the manifest's `co_edit` block, not from `ui` (filex 0.56, [Editing together](#editing-together-coedit-056)) |
| `ui-net:<as>:<url>` | Your browser loads `<as>` from `<url>` while you use it (a live address) |
| `ui-new:.<ext>` | Adds a new `.<ext>` file to the New menu; it opens in this app's interface (`new_documents`) |
| `ui-viewer:.<ext>` / `ui-viewer:<type/subtype>` | Opens those files in its own interface, in place of filex's preview - one line per kind a `viewer` view names, so an update that makes the app the viewer of one more kind asks again |

The bridge also answers to the ordinary permissions: `files:read` for
`file.read`, `files:write` for `file.save` / `file.saveAs`, `files:co-edit`
(0.56) for editing together (`coedit.*`, [below](#editing-together-coedit-056)),
`settings` for the administrator's settings in the session.

### Serving: `GET <base>/_appui/<app>/<bundle-sha[:16]>/<path>`

Outside the SPA, unauthenticated and cookieless: it reads no session and sets
no cookie, and a request carrying one is answered exactly like one that does
not. The version is in the address, so a package file is `Cache-Control:
public, max-age=31536000, immutable`; an upgrade opens a new address, and the
previous version stays served for open tabs and a roll-back. ⚠ Except the
**pages** (`.html`): their policy is built from the grant, so they are
`no-cache` with an `ETag` over the page and its policy (`304` when it
matches) and `Vary: Host` - a narrowed grant takes effect at the next
opening. An error is `no-store`.

- The path is decoded once and then checked: `..`, `.`, an empty segment, a
  backslash, an encoded slash, a NUL - `404`. It is then looked up in the
  zip's own index; it is never joined onto a directory.
- `ext/<host>/<path>` is a mirrored external file (above).
- **HTML** answers carry the policy **built from the grant** at the moment of
  serving (`wasmplugin.UIPolicy`, one function), never from anything in the
  package:

  ```
  Content-Security-Policy: default-src 'none'; script-src <P> 'sha256-<bootstrap>' [eval];
    style-src <P> 'unsafe-inline' [live style]; img-src <P> data: blob: [live img];
    font-src <P> [live font]; media-src <P> blob: [<M>] [live media];
    connect-src 'none' | [<P>] [blob:]; worker-src blob:;
    frame-src 'none' | <P>; child-src 'none' | <P>; object-src 'none';
    form-action 'none'; base-uri 'none'; sandbox allow-scripts
  Connection-Allowlist: ("<P>*" ["<M>*"] [live addresses])
  X-DNS-Prefetch-Control: off
  Referrer-Policy: no-referrer
  Permissions-Policy: every feature () [fullscreen=(self) with ui:media-stream]
  ```

  - `<P>` is the explicit origin and version path
    (`https://files.example.com/_appui/drawio/3f9a…/`). ⚠ Never `'self'`:
    WebKit reads `'self'` as the frame's opaque origin and refuses the app's
    own scripts. Never the bare filex origin either: WebKit sends the session
    cookie with a sandboxed frame's requests to its own site.
  - `sandbox allow-scripts` is in the answer, not only on the frame: an
    interface address opened directly in a tab would otherwise run with
    filex's own origin (measured in all three browsers: localStorage and the
    session cookie reachable).
  - `Connection-Allowlist` makes Chrome refuse WebRTC and the frame's own
    navigation away - the only measure that stops WebRTC there. It names the
    package's own path (`<P>*`), not filex's whole origin; live addresses are
    named in it too, or Chrome refuses them as well.
  - `connect-src` is `'none'`; `<P>` with `ui:package-fetch`, `blob:` with
    `ui:connect-blob`, both with both.
  - `<M>` is this app's stream address
    (`https://files.example.com/_appui/_media/drawio/`), in `media-src` and
    in `Connection-Allowlist` with `ui:media-stream` and never otherwise
    (0.63, [Streaming media](#streaming-media-mediastream-063)). The same
    grant turns `fullscreen=()` into `fullscreen=(self)`, so a player may go
    full screen; every other feature stays `()`. The page's `ETag` is taken
    over the CSP, the `Connection-Allowlist`, the `Permissions-Policy` and
    the bytes, so a grant that changes any of them is a new page at the next
    opening.
  - `frame-src` and `child-src` are `'none'`, or `<P>` with
    `ui:frame-package`. `Connection-Allowlist` already names `<P>*`, and
    `blob:` is no network address, so neither grant changes it.
  - **No `frame-ancestors`**, on purpose, and filex's security-headers
    middleware adds none to these pages: any page may frame an interface,
    and a page an interface frames from its own package has an opaque origin
    as its parent, which no source matches - Chromium refuses it even under
    `frame-ancestors *`. The page holds nothing for whoever frames it.
  - `X-DNS-Prefetch-Control: off`: Firefox resolves `<link rel=dns-prefetch>`
    names despite the CSP.
- filex puts its **bootstrap** first in every HTML file, before any of the
  app's own code: a small inline script (allowed by its hash) that removes
  the WebRTC constructors from the page and from every frame the page could
  make. In Firefox it is the one measure against WebRTC, together with the
  explorer page's own `frame-src`. It is a seat belt, not a wall: an embed on
  a page with no CSP of its own does not have that `frame-src`. filex's own
  pages name themselves in it BY PATH (`<host>/_appui/`, `<host>/z/`), never
  `'self'`: an interface cannot navigate its frame to another page of filex
  either.
- **Other files** are served with their type from the extension (never
  sniffed), `X-Content-Type-Options: nosniff` and
  `Content-Security-Policy: default-src 'none'; sandbox` - an SVG or a JSON
  file opened as a document runs nothing and bypasses no bootstrap.
- `Access-Control-Allow-Origin: *` on every answer: a sandboxed frame's
  origin is opaque, so a module script or a font it loads is a cross-origin
  request with `Origin: null`. The files are public; no credentials are
  involved.

### Files an administrator adds to an app (`extra/`)

Some of what an interface can use is too large to ship in every package. The
office editor carries the spell-check and hyphenation dictionaries of filex's
interface languages and reads any other language from its own package
address:

```
<package>/extra/dictionaries/<lang>/<lang>.aff.txt
<package>/extra/dictionaries/<lang>/<lang>.dic.txt
<package>/extra/dictionaries/<lang>/hyph_<lang>.dic.txt
```

`<package>` is the address the interface is served from
(`/_appui/<app>/<sha16>/`). An administrator adds those files on the app's
page (*Dictionaries*): installed with one click from the catalog the app's
release offers (below), or uploaded. filex serves them under that address:

- **Only to an app that names the kind** in its manifest, `ui.extras`
  (0.57), and is granted `ui:package-fetch`. The interface reads them as it
  reads its own files (its policy's `connect-src` is its package path, a
  worker started from a `blob:` address inherits it), so there is no new
  permission. An app that names no kind (draw.io reads its package and takes
  no dictionary) is given no added file, and its page shows no Dictionaries
  section; a file left on disk is not served to it.
- **Only where the package has no file of that path.** A package's own,
  reviewed file is never shadowed by an added one.
- **Only of a kind filex knows**, each a fixed pattern and a fixed type, never
  a page, a script or an image: `dictionaries/<lang>/<file>.(aff|dic).txt`
  (`<lang>` and `<file>` are letters and `_`, 2-16 and 2-32 characters),
  served as `text/plain; charset=utf-8` like the bundle's own copies. Anything
  else under `extra/` is a 404.
- **Served like the package**, with no sign-in, to anybody who has the address
  (`Access-Control-Allow-Origin: *`, `X-Content-Type-Options: nosniff`,
  `Content-Security-Policy: default-src 'none'; sandbox`). Unlike a package
  file an added file can be replaced under the same address, so it is
  `Cache-Control: no-cache` with an `ETag`, never immutable. Add only public
  material (a published dictionary).
- **Kept outside the package**, beside the installed apps
  (`FILEX_DATA_DIR/app-plugins/_extras/<app>/`): an upgrade and a rollback
  keep them, removing the app removes them. Like the app's package they are on
  the node that took the request; a replica serves them when it shares that
  folder.
- **Ceilings:** 128 MiB a file, 1 GiB and 2,000 files an app. A text kind whose
  bytes hold a NUL in the first 8 KiB (a zip picked by mistake) is refused.

An app that wants an administrator to add files of a kind filex does not know
yet (the office engine's fonts, `extra/fonts/`, are the next one) asks for the
kind in filex first: the list is closed, like the permission set.

#### In the manifest (`ui.extras`)

```json
"ui": {
  "bundle": {"url": "…", "sha256": "…"},
  "package_fetch": true,
  "extras": {
    "dictionaries": {
      "catalog": {
        "url": "https://github.com/<owner>/<repo>/releases/download/{tag}/dictionaries.json",
        "sha256": "<64 hex: the catalog file's sha256>"
      }
    }
  }
}
```

- The keys are kinds filex takes (`dictionaries` today); another is refused
  at install, and so is `extras` without `package_fetch`.
- `catalog` is optional. Without it the administrator uploads the files.
  With it, `url` is where the release publishes its catalog: `{tag}` is the
  tag the app was installed from (as in `ui.bundle.url`), a relative address
  is the repository's file at that tag (a URL install: beside its
  manifest). An app uploaded as files has no such address, so its catalog is
  not offered (`404 extras_no_catalog`); the upload still works.
- `sha256` pins the catalog file like the bundle: one byte more and nothing
  is offered (`502 extras_catalog`).
- Naming a kind is no permission and adds none to the review: the
  administrator decides what is added.

#### The catalog file (`filex-extras/1`)

```json
{
  "format": "filex-extras/1",
  "kind": "dictionaries",
  "items": [
    {
      "id": "pl_PL",
      "label": "Polski",
      "license": "LGPL-2.1-or-later",
      "files": [
        {"path": "pl_PL/pl_PL.aff.txt", "url": "dict-pl_PL.aff", "size": 251234, "sha256": "<64 hex>"},
        {"path": "pl_PL/pl_PL.dic.txt", "url": "dict-pl_PL.dic", "size": 4210987, "sha256": "<64 hex>"},
        {"path": "pl_PL/hyph_pl_PL.dic.txt", "url": "dict-hyph_pl_PL.dic", "size": 21345, "sha256": "<64 hex>"}
      ]
    }
  ]
}
```

- `format` is `filex-extras/1`, `kind` the manifest's key; at most 1 MiB,
  500 items. Unknown fields are ignored.
- An item is one thing an administrator installs at once: a dictionary's
  language. `id` is the language folder (letters and `_`, 2-16, each once);
  `label` and `license` are shown beside it (the screen names the language
  in the reader's own words from `id` when `label` is absent).
- An item has 1 to 8 files. `path` is where the file goes under the kind's
  folder and starts with the item's `id`; with the kind in front it is one of
  the kind's places (`dictionaries/pl_PL/pl_PL.dic.txt`), never anything
  else. `url` is https, or relative to the catalog's own address (a release
  asset beside the catalog). `size` (bytes, up to 128 MiB) and `sha256` are
  the file's.
- **Installing** an item downloads every one of its files through the
  guarded client every app download takes (public addresses only, https),
  holds each to its `size` and `sha256`, and stores them only when all of
  them match - a file that does not leaves nothing new behind - then as an
  upload is stored (the same places, ceilings and atomic writes). A
  language's files are replaced when it is installed again.
- The office editor's release publishes one item per language its bundle
  does not carry, the files as the Document Server ships them (Hunspell
  `.aff` and `.dic`, hyphenation `hyph_<lang>.dic`), their licences beside
  them.

### How an interface is opened

`GET /api/files/plugins/actions` → each `views[]` row, and each action row
whose view has one, carries

```json
"ui": { "url": "/_appui/drawio/3f9a0c1e5b2d4f60/index.html", "grants": ["files:read", "files:write", "ui"] }
```

`url` is relative to the server's root (the client joins it with its API
base, like every other relative address filex answers); it is absolute when
the interfaces have an origin of their own (`FILEX_APP_UI_ORIGIN`). A `viewer`
view is offered for the files its `applies` rule matches: the explorer opens
it in the preview's place, and *Open with* lists it. ONE rule decides which
app opens a file (`pickAppViewer`, packages/core `lib/appViewer`): *Open
with*'s choice, else the first view in the list that matches. The standalone
editor tab (`/files/edit`) uses it too, and *Open in new tab* carries the
choice as `app=<plugin>/<view>` (`app=builtin` for filex's own viewer).

The explorer draws the frame with ONE component (`AppFrame`,
packages/core), the same in the web app, the desktop app and every embed:

- `sandbox="allow-scripts"` is set **before** `src`, and before the element
  is in the document - a sandbox added afterwards applies from the next
  navigation, and the first document runs unsandboxed (measured: it read the
  session token);
- `referrerpolicy="no-referrer"`, no `allow` attribute (no camera, no
  microphone, no clipboard, no fullscreen). The one exception (0.63): an app
  granted `ui:media-stream` gets `allow="fullscreen; autoplay"`, set before
  `src` like the sandbox, so its player may go full screen on a click. `ui:camera` (0.75) adds
  nothing here: filex's page opens the camera, not the frame;
- ONE bridge per element: when the frame loads a second time the port is
  closed and no new hello is taken. To reload an interface (a new version was
  approved), the explorer replaces the element.

### The interface bridge

The SDK is **`@brftech/filex-app-ui`** (`packages/app-ui`, a few KB, no
dependency; an ES module and a classic-script build, `window.FilexAppUI`).
The protocol is its `src/protocol.ts`, which filex's own frame imports too.

```js
import { connect } from '@brftech/filex-app-ui';

const fx = await connect();
const file = await fx.open();          // FileInfo + text() / bytes() / stream() / save()
editor.load(await file.text());
editor.on('change', () => fx.dirty(true));
fx.onSave(() => editor.serialize());   // filex's Save, a draft's Save to disk, Ctrl+S
```

**Handshake.** The app posts `{type: "filex:hello", v: 1}` to
`window.parent`. The host takes it only when `event.source` is the frame it
drew - the origin is `"null"` for every sandboxed frame, so it cannot tell two
of them apart (measured: a naive listener took a sibling frame's forged
`save`) - and answers once with `{type: "filex:port", v: 1}` and a transferred
`MessagePort`. The app takes the port only when `event.source` is its parent
(and, where the browser offers `location.ancestorOrigins`, when the origin is
the parent's). The trusted origin is never read from the frame's address.
Everything after that goes through the port.

**Requests** are `{id, method, params}`, answered `{id, result}` or
`{id, error: {code, message}}`. `code` is one of `not_granted`, `not_found`,
`read_only`, `invalid`, `too_large`, `failed`, `cancelled`, `unavailable`,
`unknown_method`. ⚠ When the server refused, `message` is at most its short
code (`quota_exceeded`, `locked`, `encrypted`, `not_applicable`), never its
sentence; anything else that failed is `failed` with the word `failed`. An
interface is told what went wrong, not a path on the server's disk or a
driver's words.

| Method | Params → result | Needs |
|---|---|---|
| `session.get` | → `{v, app: {name, version}, view: {id, placement}, locale, dir, theme: {mode, tokens}, user: {name}, editor_lang?, files: [{index, name, ext, size, mime, readOnly, encrypted?}], grants, settings?}`. `user.name` is the person's display name, else their username, never their e-mail ('' on a page nobody is signed in to); an editor writes it as the author of comments and tracked changes ([Who is looking](#who-is-looking-and-in-which-language)). `editor_lang` (0.57): the language the administrator fixed for document editors, absent while each person's own language decides. `encrypted` (0.55) is `"folder"` for a file in an end-to-end encrypted folder, `"vault"` in a vault and `"file"` for a single encrypted file (`.fxe`), as the server stamps the file's row - in every view the file can be opened from ([Which rows say `encrypted`](#which-rows-say-encrypted)); absent for a file that is not encrypted. ⚠ On its own it is information, not plaintext: such a file's `readOnly` is `true`, `file.read` is refused (`failed`, `encrypted`) and so is a save. `plaintext: true` (0.56) beside `encrypted: "folder"` or `"vault"`: filex hands this file over in the clear - the app's manifest asks for it (`encrypted_folders`) and the folder is unlocked in the person's browser ([A file of an encrypted folder, in the clear](#a-file-of-an-encrypted-folder-in-the-clear-encrypted_folders-056)) | - |
| `file.read` | `{index?, as: stream / bytes / text}` → `{name, size, mime, stream / bytes / text, text_dialect?}`. A stream is transferred (`ReadableStream<Uint8Array>`); text is refused over 32 MiB. `text_dialect` (0.57): how a `.csv` is written - `{delimiter, bom, crlf, encoding}`, read by the server from the file's bytes; text is then decoded in that encoding (UTF-8 otherwise), bytes and a stream come as they are ([CSV files: how they are written](#csv-files-how-they-are-written)). A file handed over in the clear (`plaintext`, 0.56) is decrypted by filex in the page, whole, at most `LIMITS.maxEncryptedBytes` (200 MiB, `too_large` past it); `bytes` is transferred, so the page keeps no copy; `unavailable` when the folder was locked meanwhile, `failed` when it cannot be decrypted. A vault's file is read from the vault in the page, never through the server ([In a vault](#a-file-of-an-encrypted-folder-in-the-clear-encrypted_folders-056)). | `files:read` |
| `file.save` | `{index?, data: ReadableStream / ArrayBuffer / string, mime?, through?, csv?, beside?, conflict?}` → `{saved: true, size, name?, beside?, conflict?}`. Only over a file the interface was opened with - a new version of it, or the draft it is - or, when the app asks (0.57), beside it: `beside: 'docx'` (a format the file cannot hold, written beside it under a name filex chooses) and `conflict: 'copy'` (a file changed since it was read gets the save as a conflict copy instead of a refusal); `name` then says where it went ([Saving beside the file, conflict copies](#saving-beside-the-file-conflict-copies)). `csv` (0.57): how the CSV saved over a `.csv` is written, `{delimiter?, encoding?, bom?, eol?}` - checked against the bytes; the file is written in its own way whatever the app wrote ([CSV files: how they are written](#csv-files-how-they-are-written)); `invalid` when it is not of that shape. `through` (editing together, 0.56): the last log entry the saved document holds - filex records the save in the session's log with the file's signature the server reads after the write; ignored outside a session. A file handed over in the clear (`plaintext`, 0.56): filex encrypts what the app hands over in the page and sends only the ciphertext, over the file as it was opened - `failed` with `changed` when another version was written meanwhile (open it again, or ask for `conflict: 'copy'`); at most `LIMITS.maxEncryptedBytes`. A vault's file (0.56) is written as the vault's next generation, under its write lock: `failed` with `vault_locked` while somebody else writes the vault, `failed` with `vault_lock_lost` when the write lock ended before the commit (nothing was written), `not_found` when the file is no longer in the vault. `size` is what the app handed over. | `files:write` |
| `file.saveAs` | `{name, data, mime?}` → `{saved: true, name, size}`. A NEW file, in a folder the person picks in filex's own folder dialog - the one *Move to…* uses, titled with the app's name and the file's. It opens in the folder of the file the interface was opened with (a draft: the folder it will be saved to; no file: the folder the person is in, else the list of storages), never in one of filex's own folders, and only a folder the person may write into can be chosen. A view-only opening (where `file.save` is `read_only`) may still save as: the new file goes elsewhere, and the server checks that folder. The same in every placement and every host (the web app, the desktop app, an embed). `name` is a file name, no folder (`invalid` otherwise); the answer's `name` is the one it was saved under (a taken name gets a free one beside it). `cancelled` when the person closes the dialog, `unavailable` while the frame's previous save-as dialog is still open. The server holds it to the view's kind of file (`invalid` / `not_applicable`) and keeps it out of an encrypted folder (`failed` / `encrypted`) - the `PUT …/save` section below. `unavailable` while a file of an encrypted folder is open in the clear (0.56): a copy elsewhere would leave the folder decrypted. | `files:write` |
| `ui.dirty` | `{dirty: bool}` | - |
| `ui.title` | `{text}` - the frame's title | - |
| `ui.toast` | `{text, tone?: info / success / warning / error}` - drawn by filex, prefixed with the app's name | - |
| `ui.confirm` | `{text, title?, confirm?, cancel?, danger?}` → `bool` - drawn by filex, its title prefixed with the app's name | - |
| `ui.close` | - filex asks first when there are unsaved changes | - |
| `ui.download` | `{name, data: ReadableStream / ArrayBuffer / string, mime?}` → `{saved: true, size}` - a file for the person's own disk. `name` is a file name (no folder). **The person's call** (below). Chromium: File System Access - the person picks where, and a stream is written as it is read, never whole in the page; elsewhere a Blob the browser downloads. At most `LIMITS.maxDownloadBytes` (256 MiB), streamed or not: past it `too_large` and nothing is kept (a picked file is aborted). `cancelled` when the person says no or closes the picker | `ui:download` |
| `ui.print` | `{name, data: ArrayBuffer / ReadableStream, mime?: "application/pdf"}` → `{printed: true, size}` - filex prints the PDF from its own page ([Printing a PDF](#printing-a-pdf-uiprint-055)). `name` is a file name (no folder); the bytes must start `%PDF-` (`invalid` otherwise - a stream at its first bytes, and the rest is not read). **filex asks every time**, gesture or not, and the print dialog opens on the person's click on its Allow. At most `LIMITS.maxPrintBytes` (64 MiB), streamed or not: past it `too_large`. `cancelled` when the person says no; `unavailable` where the host offers no print page, where its print page may not be shown (a site not in the server's `FILEX_FRAME_ANCESTORS`) or while another print is being asked about; `failed` when the browser could not print it. filex 0.54 and older answer `unknown_method` | `ui:print` |
| `ui.camera` | `{max?}` → `{photos: [{data: ArrayBuffer, mime: "image/jpeg", width, height}]}` - pictures the person takes in filex's own camera dialog ([Pictures from the camera](#pictures-from-the-camera-uicamera-075)), in the order they were taken. `max` from 1 up, at most (and by default) `LIMITS.maxPhotos` (30). **The person's call** (below). `cancelled` when the person says no or closes the dialog; `unavailable` without a usable camera, on a page without https and while the dialog is already open. filex before 0.75 answers `unknown_method` | `ui:camera` |
| `coedit.join` / `coedit.subscribe` / `coedit.append` / `coedit.lease` / `coedit.cursor` / `coedit.blob.put` / `coedit.blob.get` / `coedit.leave` / `coedit.unsent` | editing together, through filex's relay ([below](#editing-together-coedit-056)). filex 0.56 (`coedit.unsent` 0.76); 0.55 answers each `unavailable` (the app edits alone) | `files:co-edit` (+ `files:read`) |
| `clipboard.write` | `{text}` - the host writes it, the same in every browser (Chrome refuses a sandboxed frame; Firefox and WebKit let it). **The person's call:** on a gesture in the frame, or filex asks (`cancelled` on "no") | - |
| `engine.call` | `{method, params}` → the module's answer. `unavailable` while a file of an encrypted folder is open in the clear (0.56): nothing the app took from it reaches the server's side | a module with a `ui_call` export |
| `job.submit` | `{action, params?}` → `{op}` - one of the app's actions on the opened files, through the ordinary submit checks. **The person's call**, like `clipboard.write`. `unavailable` while a file of an encrypted folder is open in the clear (0.56) | a module |
| `state.get` / `state.set` | `{key}` → value / `{key, value}` - this person's small store for this app (JSON, 8 KiB a value, 16 KiB an app), kept in the account's preferences. While the frame holds a file of an encrypted folder in the clear (0.56) it is ANOTHER store, sealed in the browser ([below](#a-file-of-an-encrypted-folder-in-the-clear-encrypted_folders-056)) | - |
| `license.get` | → `{status, valid_until?, updates_until?}` - the app's license ([The app reads its license](#the-app-reads-its-license)); `{status: "free"}` for a free app (0.52.0) | - |

There is no `fetch`, no storage and no cookie in the frame: an interface that
needs to keep something asks `state.set`; one that needs data from elsewhere
asks its module.

`state.set` is written to the account about 400 ms after the last call, and at once
when the page is hidden or closed (`pagehide`, sent with `keepalive`), so a
choice made just before closing the tab is still there at the next open.

**The person's call.** A call marked so above goes ahead only on a
**gesture** - the person clicked or typed in the frame a moment ago, which
the browser tells filex's page too (`navigator.userActivation`, about five
seconds) - and ONE gesture stands for one such call. A click, a key or a
touch on filex's OWN page does not count for five seconds (the page sees
those, never the frame's): not the double-click that opened the app, not a
click on filex's Save. Otherwise filex asks,
above the frame, naming the app ("Sketch wants to copy text to your
clipboard", *Allow* / *Don't allow*); "no" answers `cancelled`. An interface
cannot start a job, fill the clipboard, hand over a download, open the camera
or print on its own.
A print is asked about **every time**, gesture or not
([Printing a PDF](#printing-a-pdf-uiprint-055)): its *Allow* is a button of
filex's print page, and only a click there opens the print dialog.
*Allow* answers only once the question has been on screen a moment (0.6 s; *Don't allow* at once): the app decides when it
asks, so it could ask right under a click it invited. Where the browser
refuses filex's page the clipboard on a gesture in the frame (WebKit), the
person is asked and their click on *Allow* is the gesture.

**Who is speaking.** Everything filex draws for an interface carries the
app's name: the view's label, and the app's installed name too when the label
does not already say it (a label cannot pass itself off as filex).

**How much.** One frame has at most 32 calls unanswered at once and 400
requests in any 10 seconds; past either a request is answered `unavailable`
with the message `busy`.

**Events** (host → app, `{event, data}`): `theme` (`{mode, tokens}` - the
SDK paints `--fe-*` onto `<html>` by itself), `locale` (`{locale, dir}`),
`file.changed`, `close.request`, `app.updated` (an administrator approved a
new version; reload to use it); editing together (0.56) `coedit.entry` (the
next opened log entry), `coedit.cursor` (another member's cursor),
`coedit.dropped` (`{from, reason, why?}` - `gone`: join again; `broken`: stop
editing together), and since 0.76 `coedit.line`, `coedit.rekey` and
`save.closing` ([A lost connection](#a-lost-connection-and-a-new-folder-key-076)).

**The host's own requests** (`{hid, request, params}`, answered
`{hid, result}` or `{hid, error}`): `save` - filex's Save button and a
draft's *Save to disk* ask the app for its document; the SDK calls the
`onSave` handler and saves what it returns. A draft (issue #71) is invisible
to the app: `file.save` writes into the draft, and the host's close question
takes it from there.

**Keys are not forwarded.** Ctrl+S inside the frame is handled by the SDK and
runs the app's own save handler; nothing the frame does can press filex's
shortcuts.

#### Which rows say `encrypted`

`FileInfo.encrypted` is the file row's own `encrypted`, handed over as the
server wrote it - filex's pages never work it out from a name, a badge or the
folder on screen. Since 0.55 every route that answers with file rows stamps
it, by one rule: `"vault"` for a file inside a vault, `"folder"` for a file
inside any other end-to-end encrypted folder, `"file"` for a single
encrypted file (`.fxe`) outside both, nothing for any other file, and never
anything on a folder's row (a folder says `e2e` / `e2e_vault`). Each value
means the same thing: the server holds the file only as ciphertext and has
no key to it.

| Where the file was opened from | Route | Rows |
|---|---|---|
| A folder | `GET /api/files/manager?action=index` | `files[]` |
| The explorer's search box, a bare `tag:` | `GET /api/files/manager?action=search` | `files[]` |
| Search, content search, the advanced search | `GET`/`POST /api/files/search` | `results[]` |
| Recent, Home, the recently-opened tray | `GET /api/files/manager/recent` | `nodes[]` |
| Starred, Home | `GET /api/files/manager/star/list` | `nodes[]` |
| A tag view | `GET /api/files/manager/tagged` | `nodes[]` |
| Shared with me | `GET /api/files/manager/shared-with-me` | `files[]` |
| A file's own stat | `GET /api/files/stat?id=` | the row |
| The id-based listing | `GET /api/files/manager?storage=&parent=` | `nodes[]` |

The rows outside a folder listing say `e2e_root` beside it (the encrypted
folder the file sits in). Not on this list, on purpose: the trash (nothing
in it is opened in an app, and its rows are items to restore), the lists of
links (`/api/shares`, `/api/files/share`, the administrator's Shares - a
link's row is the link, and no link can be made into an encrypted folder),
and the agent API and MCP. ⚠ Their `encrypted` is another field of the same
name: a `true` / `false` on every entry, folders included (an encrypted
folder's own entry is `true`), answering "is this ciphertext filex holds no
key for" for an agent ([MCP.md](MCP.md#encrypted-folders-and-fxe)); the
`"folder"` / `"vault"` / `"file"` here is a file row's and an app's. The two
agree on every file. The files a person sees in an
open vault are rows the explorer builds in the tab from the vault's index
(the server holds only its packs); they say `"vault"` too.

The explorer reads the same rows to offer an encrypted file no app: no *Open
with* an app's interface, no app action and no ONLYOFFICE - only filex's own
viewer, which decrypts it in the tab (a `.fxe` after its password) - in the
folder and in every view above alike (a row's `encrypted`, `e2e` or
`e2e_root`; `lib/encryptedRow` in `@brftech/filex`). The server holds an app
to it as well, at every door, by the same rule: an action's run, a screen's
event, an interface's call and read
([`…/read`](#get-apifilespluginsuipluginviewreadpathqualified)) and a save
over it answer `403 {"error": "encrypted"}`, the reason in the reader's
language (0.55; before it, a `.fxe` was refused at none of them and an
encrypted folder's file at all but the read). The one exception (0.56): an
interface whose app asks for `encrypted_folders` is offered a file of an
encrypted folder the person has unlocked, and handed it in the clear by the
browser, never by the server - the next section.

### A file of an encrypted folder, in the clear (`encrypted_folders`, 0.56)

```json
{
  "filex": ">=0.56.0",
  "permissions": ["files:read", "files:write"],
  "ui": { "bundle": { "url": "…", "sha256": "…" } },
  "encrypted_folders": { "open": true },
  "views": [{ "id": "editor", "placement": "viewer", "ui": "index.html", "applies": { "ext": ["docx"] }, "label": { "en": "Editor" } }]
}
```

`encrypted_folders.open` asks that the app's interface edit the files of an
end-to-end encrypted folder ([E2E-ENCRYPTION.md → Editing in an
app](E2E-ENCRYPTION.md#editing-in-an-app)). It needs an interface, a
`viewer` view (the only place an encrypted file opens in an app) and
`files:read`; it derives the permission `files:e2e-plaintext`, which the
review lists in its own words and which is never written into
`permissions` (refused there). filex before 0.56 refuses the field. A
module app's describe must declare the same block (security review UI-2).

The server never holds the plaintext, here either. The person's browser,
which holds the folder key while the folder is unlocked, does both halves:

- **Offered.** The explorer offers the app on a file of an unlocked encrypted
  folder - beside filex's own viewer, under the administrator's Default apps
  rule for the kind; never ONLYOFFICE, never an app without the grant, never
  for a `.fxe` (a vault's file is offered too, 0.56, its own way - below). **The browser decides the kind**: by the file's
  name as the browser reads it (its extension, and the MIME type that
  implies) against the view's `applies`. In a folder whose names are
  encrypted (level 2) that is the name the browser decrypted - the server
  cannot read it, and neither the name nor its extension is sent to it; "Choose
  an app…" offers no "Always use this app for .ext files" there (that choice
  is kept on the account). A file whose name the tab could not decrypt opens
  in filex's own viewer. `FileInfo` says the decrypted `name` and `ext`,
  `encrypted: "folder"`, `plaintext: true`, and `readOnly` as for any file.
- **`file.read`.** The frame reads the file through
  [`…/read`](#get-apifilespluginsuipluginviewreadpathqualified) with `e2e=1`
  and gets the ciphertext; it decrypts it in the page and transfers the
  plaintext to the interface over the bridge's port. No `blob:` address is
  made of it and the page keeps no copy.
- **`file.save`.** The frame encrypts what the interface hands over (a file of
  an encrypted folder as the explorer's own upload writes it) and sends only
  the ciphertext to [`…/save`](#put-apifilespluginsuipluginviewsave) with
  `e2e=1` and the file's `expect`; the next save names the version the last
  one wrote.
- **Nothing else leaves.** While the frame holds such a file, `file.saveAs`,
  `engine.call` and `job.submit` answer `unavailable`. `ui.download` and
  `ui.print` still hand the person a copy on their click or yes, as the
  explorer's own decrypted download does.
- **Its own small store, sealed.** `state.get` / `state.set` use a store of
  their own while the frame holds such a file: one per account, app and
  encrypted folder, sealed in the browser with a key derived from the folder
  key (HKDF, the signed-in account and the app's name in the context label,
  both also bound as associated data - another member's ledger copied into
  this person's preferences does not open), kept in the person's
  preferences as `appStateE2e`. The server stores it and cannot read it, so
  what the app keeps cannot reach the server in the clear as a "setting". It
  is APART from the app's ordinary store: a value kept while editing an
  encrypted file is not there when the app opens a plain one, nor the other
  way round. The rules are the ordinary ones - 8 KiB a value as JSON, and
  16 KiB an app measured on what is STORED (sealed and base64, about 12 KiB
  of JSON; `too_large` before anything is written). A folder locked while
  the app is open: `state.get` answers an empty store (no error) and
  `state.set` answers `unavailable`. A store that does not open (another
  folder key after a re-key has finished, damage) reads as empty.
- **Lock** closes the app with the folder: its frame and the plaintext in it
  go, unsaved changes too.
- **The administrator's switch** `apps.e2e_plaintext` (on by default; seeded
  once from `FILEX_APPS_E2E_PLAINTEXT`; `capabilities.apps_e2e_plaintext`
  says it): off, no app is offered an encrypted file and both doors refuse
  (`403 encrypted`).
- **Audit:** every handover `app_plugin.e2e_read`, every save
  `app_plugin.e2e_save` - the app, the view, the file; never a byte of it.
- **In a vault** (level 3, 0.56; [E2E-ENCRYPTION.md → In a
  vault](E2E-ENCRYPTION.md#in-a-vault)). `FileInfo` says `encrypted:
  "vault"`, `plaintext: true`. The server's doors are never asked - they
  refuse a vault anyway: the explorer picks the app by the name it read from
  the vault's encrypted index, its vault engine reads the file from the
  vault's packs for `file.read`, and writes a `file.save` as the vault's next
  generation under the vault's write lock, only over the version the app
  read. One writer at a time: `failed` with `vault_locked` while somebody else
  writes the vault, `failed` with `vault_lock_lost` when this session's lock
  ended before the commit (nothing is written; the person is told why in the
  server's words), `failed` with `changed` / `not_found` when the file changed
  or went meanwhile, `unavailable` once the vault is locked - filex then
  closes the app, and says which file lost the changes it had not saved; a
  minute before the vault would lock itself for idleness, while the app says
  it holds unsaved changes (`ui.dirty`), filex warns the person and offers to
  keep it open. `state.get` / `state.set` use the sealed store, its key from
  the vault's own key. No `app_plugin.e2e_*` row: the server never learns
  which file an app opened in a vault.

### Pictures from the camera (`ui.camera`, 0.75)

An interface with the `ui:camera` grant asks for pictures (`fx.camera({max})`)
and filex takes them with the person:

1. On a gesture in the frame filex's camera dialog opens; without one filex
   asks first, above the frame. The dialog's title names the app.
2. **filex's own page** asks the browser for the camera - pictures only, never
   sound. The frame could not: it has no origin a person could allow, and its
   page is served with `camera=()`. The person takes pictures (the shutter
   answers a moment after the picture is on screen, so a click the app invited
   cannot land on it), removes the ones they do not want and picks **Done**.
3. The interface is handed the kept pictures as JPEGs, the longest side at most
   4096 pixels, transferred over the bridge's port. filex writes them nowhere
   and sends them to no server; what the app saves with `file.saveAs` goes
   where the person picks. The camera is off as soon as the dialog closes.

Always offer a file as well (`<input type="file" accept="image/*">` works in
the frame, and a phone offers its camera there too): `ui.camera` answers
`unavailable` where there is no camera, where the browser or the system
refused it, and on a page opened over plain http.

An explorer embedded in another site uses that site's page: it needs https, a
`Permissions-Policy` that does not shut the camera, and, when the page itself
is in a frame, `allow="camera"` on that frame.

### Printing a PDF (`ui.print`, 0.55)

A sandboxed frame without `allow-modals` may not open the browser's print
dialog - measured 2026-10-08 in the office editor app: Chromium ignores
`window.print()` there and says so ("Ignored call to 'print()'. The
document is sandboxed, and the 'allow-modals' keyword is not set"), Firefox
ignores it silently. So an interface with the `ui:print` grant hands filex
the PDF (`fx.print(name, pdf)`) and filex prints it:

1. AppFrame checks the grant, the name, that the bytes are a PDF and their
   size, and holds the PDF **once**, as one `Blob`: a stream is checked at
   its first bytes (`%PDF-`; otherwise `invalid`, and the rest is not read)
   and stops at `LIMITS.maxPrintBytes` (64 MiB; `too_large`). 64 MiB, not
   the download's 256 MiB: a download may stream to the person's disk, a
   print is held whole in the page until the print dialog has read it.
2. It asks, **every time**: "Office wants to print “report.pdf”", over the
   top of the frame, with *Allow* and *Don't allow*. The row lies over the
   interface and does not resize it (#217: pushed down, an editor busy making
   the PDF could not redraw and stayed blank until the print was over). The row's *Allow* is not a button
   of filex's page: it is a frame of the server's **print page**,
   `GET <base>/_print/` (`backend/internal/printframe`), which draws that
   one button itself. AppFrame waits for the page's `filex:print-ready`
   (the `event.source` decides, then the origin) and posts
   `{type: "filex:print", pdf, label, look}` to the page's origin with a
   `MessagePort`: the Blob (it crosses by reference, not copied), the
   button's words and the look of filex's primary button. The page frames
   the PDF as a `blob:` address it made itself - always
   `application/pdf` - and answers with the size of its button; the frame is
   shown at that size in the row. The button is armed a moment later, so a
   click the app invited cannot land on it.
3. On the person's click on it - a trusted click, while the browser reports
   their activation on that page (`navigator.userActivation`) - the page
   calls the PDF frame's `print()`: the browser's print dialog. Nothing else
   calls it: not the PDF loading, not a message, not a script's click. It
   answers `{ok: true}` (the interface is told `{printed: true, size}`), or
   `{ok: false}` when `print()` threw or the PDF never loaded (15 s after
   the click - a browser without a PDF viewer downloads the PDF instead):
   `failed`. *Don't allow* tells the page to drop it all, and the interface
   `cancelled`.

⚠ Why the click must land in the print page: a click on a button of filex's
own page is the person's activation on THAT page, and a browser shares it
with a frame of the same origin only (not in every engine). The explorer is
embedded in other sites (the web component) and the desktop app's page has
an origin of its own: there, an *Allow* of the explorer's would never count
in the print page. A click on the page's own button always does.

⚠ Why a page of its own and not a frame of the explorer's page: filex's
pages never frame a `blob:` or `data:` document (their `frame-src` names
filex's own paths only - it is the wall around an app interface's own
navigation, `internal/secheaders`). The print page holds no app code and its
policy is its own: `default-src 'none'`, its one inline script by hash,
`frame-src` / `child-src` / `object-src blob:`, `connect-src 'none'`, no
form, no base, and its own `frame-ancestors`: filex itself, the desktop
app's page (`app://filex`), the phone apps' (`capacitor://localhost`,
`https://localhost`) and the origins of the server's
`FILEX_FRAME_ANCESTORS`. Never any site: the page frames a PDF it is handed
under filex's address and opens the print dialog, so a page every site could
frame would let any site show a PDF of its own as filex's. Where the web
component runs in another site, list that site there for its apps to print
([CONFIGURATION.md → Security headers and framing](CONFIGURATION.md#security-headers-and-framing));
elsewhere the print page is refused, and the interface is told `unavailable`
soon after. filex's pages list `/_print/` among the paths of filex they may
frame, beside `/_appui/` and `/z/`. The print question, with the print
page's frame in it, stays out of sight until the next print or until the
interface's frame goes away (a browser may still read the PDF after
`print()` returned, and a frame that moves reloads).

An app that runs on an older filex gets `unknown_method`, and hands the PDF
over as a download instead (`ui.download`); so does an app told
`unavailable`.

What the person sees when an app asks to print - **Allow** (the print page's
own button) is armed a moment after the row appears; **Don’t allow**
answers the app `cancelled`:

![An app's interface asks to print a PDF: filex asks over the top of the frame, Allow or Don't allow](https://filex.sh/shots/appprint/print-consent-1280.454c0567b284.png)


### Editing together (`coedit.*`, 0.56)

An app granted `files:co-edit` - the office editor app (task #189) - edits a
file together with other people: every member's editor applies the same log
entries in the same order. filex's page (the frame's host, AppFrame) seals
each entry the app appends with the session's key, filex's **relay**
(`backend/internal/coedit`) puts the sealed entries in one order without
reading them, and every member's page opens them again and checks that the
log is the one the writers wrote. **The app never holds a key and never
touches the network**: it calls the bridge, as for everything else. The
model is CryptPad's, measured on ONLYOFFICE before it was designed
([E2E-OFFICE.md](E2E-OFFICE.md)). filex 0.55 defined these methods and
answers each `unavailable`; an app that gets `unavailable` edits alone.

The manifest says it in a block of its own, and the grant is derived from
it, the way `encrypted_folders` derives `files:e2e-plaintext`:

```json
{
  "filex": ">=0.56.0",
  "permissions": ["files:read", "files:write"],
  "co_edit": { "open": true },
  "ui": { "bundle": { "url": "…", "sha256": "…" } },
  "views": [{ "id": "editor", "placement": "viewer", "ui": "index.html", "applies": { "ext": ["docx"] } }]
}
```

`co_edit.open`: the app's `viewer` views open a file in its editing session -
whoever opens the same file with the app edits it with them. It needs an
interface, a `viewer` view and `files:read`, and it is granted as
**`files:co-edit`**, which the review says in its own words and which is
never written into `permissions` (listing it there is refused); an update
that starts asking is a new grant, an app that is only an interface may hold
it, and a module app's `describe` must say the same. filex 0.55 and older
refuse a manifest with the block.

| Method | Params → result |
|---|---|
| `coedit.join` | `{index?, resume?, lock?, watch?}` → `{session, me: {client, user, name, indexUser, canEdit}, head, changesHead, savedThrough, created}` - join (or start) the session of an opened file. `user` is an opaque id of the person in this session (the same for each of their connections), never an account id; `indexUser` is never given twice in a session; `canEdit` is filex's answer (the person may change the file, the app holds `files:write`, the storage is not read-only); a person who may only read the file joins as a **watcher** (`canEdit: false`): every entry and cursor reaches them live, and whatever they would write the relay refuses (`read_only`). `created`: this member started the session and puts the base document - exactly the bytes it opened - with `coedit.blob.put('base', …)` before anybody else may join; a member that did not start it opens `coedit.blob.get('base')`, never the file (the file may hold a save of the session already, and the log applies to the base). Another member's join waits for that by itself (up to 20 s, then `unavailable` / `not_ready`). `unavailable` with the reason as its message when there is no editing together here: `coedit_off`, `coedit_no_secret_key`, `coedit_build` (the others run another version of the app), `coedit_file_changed`, `coedit_full`, `nothing_to_watch` (a person who may only read the file, and nobody started a session to follow), `encrypted` (a vault's file, a `.fxe`, an encrypted folder's file the app is not handed in the clear), `locked` (the folder was locked meanwhile); `failed` / `forged` when the session's key does not open with the folder key. Changes this browser kept from an earlier opening are sent before the join answers (see *Changes kept in this browser* below), so they are in the log the app reads |
| `coedit.subscribe` | `{from}` - the entries after `from` arrive as `coedit.entry` events, in order, each once, then the new ones as they land. filex reads the whole log itself (it checks the chain from the start) and holds the entries until the app subscribes |
| `coedit.append` | `{kind: changes / lock / release, body}` → `{seq}` - filex seals `body` (JSON) and the relay places it; it comes back as a `coedit.entry` too. A conflict with another member's entry is filex's to retry, and so is a request that got no answer (a lost connection, a server restarting): the call waits until the change is placed, kept in this browser meanwhile. `failed` / `no_lease` for `changes` without the lease, `failed` / `log_full` past the log's size, `read_only` for a member that may not write, `too_large` past an entry's size |
| `coedit.lease` | `{op: acquire / release, changesSeen}` → `{granted}` - the changes lease (60 s, renewed by each `changes` entry): granted only to a writer whose `changesSeen` is the seq of the last `changes` entry, while nobody else holds it - a Document Server's save lock |
| `coedit.cursor` | `{cursor}` - passed to the other members, sealed, not kept (a watcher's are not sent). filex sends a few a second at most (the last one wins); the relay passes at most ten a second, and to members connected to another filex process within about two seconds |
| `coedit.blob.put` / `coedit.blob.get` | `{name, data: ArrayBuffer}` / `{name}` → `{name, bytes}` - the session's sealed blobs (the base document, an image added while editing), each name once (`^[A-Za-z0-9._-]{1,128}$`; `failed` / `exists` when it is taken, `not_found` when there is none yet). The session's blobs together stay under 256 MiB by default |
| `coedit.leave` | - leave the session. Closing the frame leaves it too, and a member whose page went away is dropped after 45 s |
| `coedit.unsent` (0.76) | `{op: flush / drop}` → `{}` - `flush` answers once every change appended so far is kept in this browser; `drop` throws away what the membership a `resume` went on from left there (the app has that work elsewhere, e.g. in a conflict copy) |

A log entry (`coedit.entry`) is `{seq, at, client, kind, ...}`: `changes` /
`lock` / `release` with the member's `body`, `join` with the `member`,
`leave`, and `saved` with `through` (the file now holds the log up to
there). `at` is the relay's clock, the same for every member. A save over
the file with `through` (`file.save`) is recorded as a `saved` entry; who
saves when is the app's rule, the same in every member's page because it
reads the same log (the office editor: a version every 10 minutes by the
writer who joined first, Save by whoever pressed it, the last writer to
leave saves the rest - `packages/core/src/lib/e2eofficeSave.ts` states it).

Two people in one file, through an example app written for these pictures:
the app lists who is in the session from the `join` entries (`member.name`,
`member.canEdit`), and draws the other members' `coedit.cursor`. The second
person may only read the file: filex lets him in as a watcher.

![Editing together: the editor's screen, the app listing who is in the document - a second person as a watcher](https://filex.sh/shots/officeapp/coedit-editor-1280.92d45b067495.png)

![Editing together: the watcher's screen - the other person's sentence and cursor as she types, nothing to change](https://filex.sh/shots/officeapp/coedit-watcher-1280.904b31e20f36.png)

#### A lost connection, and a new folder key (0.76)

A member whose page is unreachable for 45 s is out of the session. Its editor
need not be closed for that; what the person typed meanwhile is in it:

- `coedit.line` `{up}` says that the connection is lost, or there again.
  Between the two the app's calls wait; tell the person that what they type
  is not shared yet.
- `coedit.dropped` `gone` may carry `why`, where the server said it:
  `rekeyed` (the folder has a new key), `revoked` (the person may no longer
  open or change the file: say so, and stop writing), `signed_out`,
  `timeout`.
- `coedit.join` with `resume: true` goes on from the lost membership as a new
  member (another `client`). The changes that were not placed are the app's to
  send again: filex neither sends them nor asks the person. Read the log
  from the last entry you had first. A change that was placed, and only its
  answer was lost, is in it with the old `client`: sending it again doubles
  what was typed.
- `coedit.join` with `lock: true` refuses a writer's join while another
  program has the file open (`failed` / `coedit_locked`); then the app may
  show the file for reading.
- `coedit.join` with `watch: true` only follows, although the person may
  change the file (a reading view): the member is a watcher (`canEdit:
  false`), starts no session (`nothing_to_watch`) and never counts as a
  writer, so nobody leaves a save to it. An older filex passes over it and
  answers a writer's membership: look at `me.canEdit`, and leave.
- `coedit.rekey` `{untilMs}` comes before a folder's key changes: save by
  then. After it the session ends (`why: 'rekeyed'`). The next `coedit.join`
  waits until the person typed the folder's new password in filex's own
  form over the frame; the app never sees it.
- `save.closing` comes right before the `save` request of a document the
  person is closing. Without a connection the save cannot be done: hand
  filex the changes with `coedit.append`, wait for `coedit.unsent`
  `{op: 'flush'}`, and answer; the next opening offers them.

An older filex sends none of these events and answers `coedit.unsent` with
`unknown_method`.

#### What filex does with them

- **Keys.** A session's key is made once, when it starts. In an ordinary
  folder the **server** makes it and keeps it sealed with `FILEX_SECRET_KEY`
  (without one, an ordinary folder is not edited together:
  `coedit_no_secret_key`); each member's filex page is handed it when it
  joins. The server holds such a file in the clear anyway, so this is not
  end-to-end encryption - it is the same path as an encrypted folder's, and
  it keeps the unsaved work in the database and the data directory sealed at
  rest. A file of an **end-to-end encrypted folder** is edited together
  when its app is handed it in the clear (`files:e2e-plaintext`, the
  administrator's switch - [Editing in an app](E2E-ENCRYPTION.md#editing-in-an-app)):
  the member that starts the session makes the key in its page, seals it
  with the folder key (AES-256-GCM, bound to the session and the file) and
  gives the server only that, once (`…/key`); a member that joins is handed
  it as it is (`sealed_key`) and opens it with the folder key it holds - or
  the folder's previous key while the folder is being re-keyed. The server
  can open neither the key nor anything sealed with it, so it never sees
  the document, a change, a cursor or a blob of such a session. A vault's
  file and a `.fxe` are edited alone
  ([E2E-OFFICE.md → In a vault](E2E-OFFICE.md#in-a-vault)).
- **Sealing and checking.** Each entry is AES-256-GCM under a key derived
  from the session's, with its place (seq), writer, counter and kind in the
  authenticated data, and it names the digest of the sealed entry before it.
  The page reads the log one entry at a time (`OfficeLogReader`) and refuses
  the first one that is missing, moved, altered, replayed or of an unknown
  kind - then everything after it, and the app is told `coedit.dropped`
  `broken`: editors that read different logs build different documents.
- **One order.** An entry is written against the head the page read last and
  lands right after it or not at all (`409 coedit_conflict {head}`); the page
  then reads up to that head, seals again at the new place and sends it
  again.
- **Members.** Who joins and whether they may write are the server's answer -
  the account signed in on the request (and the person behind a shared proxy
  token: two people behind one token are two members) and filex's rules for
  the file - never something the joining page says. Each request that names
  a member carries the member's token (handed out once, kept as a hash) and
  must come from the member's account. While a member's socket is open, the
  server reads the person's rights on the file again every 15 s: a person who
  may no longer read it (or change it, when they could) is taken out of the
  session.
- **Watching.** A person who may read the file but not change it (a
  viewer's share or ACL, a read-only storage, an app without
  `files:write`, an API key without the `write` verb) joins as a watcher: they read the base, every entry and
  every cursor as they land, and the relay refuses each entry, lease, blob
  and save they would write (`403 coedit_read_only`). Their page sends no
  cursor and keeps nothing for the relay. A watcher never starts a session -
  its starter chooses the base document every member builds on: while
  nobody who may write has one open, a watcher's join answers
  `409 coedit_nothing_to_watch` and the app shows the file as it is. Audited
  as `app_plugin.coedit_watch` instead of `app_plugin.coedit_join`.
- **Changes kept in this browser.** Every `changes` entry is kept in the
  page's own IndexedDB (`filex-coedit`) from the moment the app appends it
  (0.76: also while it waits behind an entry with no answer yet) until the
  relay placed it - sealed
  with the folder key in an encrypted folder, never in the clear there - and
  a request that got no answer is sent again (1, 2, 4… up to 30 s apart).
  What is still kept when the file is opened again - the page closed, the
  tab crashed, the connection never came back - is sent then: at once when
  it belongs to the same session and nobody wrote a change since; otherwise
  filex asks the person above the frame, in the server's words
  (`unsent_words`), whether to apply it on top of what is there now or to
  discard it. A record belongs to the person who made it (`owner`, an opaque
  id of the person and the file) and to the tab that made it while that tab
  is open (a lock of the member's name, Web Locks): another tab never sends
  it twice. A browser without IndexedDB keeps them in memory - a lost
  connection still loses nothing, a closed tab then does.
- **Saves in a session.** A save that names the session (`coedit`, `client`,
  `token`, `through`) is held to what the session holds instead of the
  page's `expect`: the file must still be the session's base or its last
  save - by whichever member - and anything else written over it meanwhile
  (outside the session) is refused (`412 changed`), in an ordinary folder
  and an encrypted one alike.
- **The file's lock.** While somebody who may change the file is in the
  session, the session holds its [file lock](API.md#file-locks): a mounted
  drive opens it for reading and says who has it. A lock another program took
  first stays that program's; the join goes on as before, unless it says
  `lock: true`, then a writer gets `409 coedit_locked {holder, since, message}`.
- **A renamed file.** The session goes with a file that filex renames or
  moves. A save that names the path the member joined by lands on the file
  where it is now. The join's `doc` stays the one the session began with: the
  sealed key is bound to it.
- **An encrypted folder's new key.** The members' sockets get
  `{"type":"rekey","until_ms"}` (save now), then `ended` with `rekeyed`: join
  again, with the new folder key
  ([BACKEND.md](BACKEND.md#editing-a-text-together)).
- **Lifetime.** A member whose page gives no sign of life for 45 s is dropped
  (a `leave` entry: its lease goes, every bridge drops its locks). A session
  nobody is in is forgotten after an hour when everything in it is saved,
  after 30 days when it holds unsaved changes (the next person to open the
  file joins it and can save them), after 10 minutes when it never got its
  base. A new opening of a file whose session nobody is in and whose log is
  all saved starts a new session (from the file as it is now); one that
  still holds unsaved changes but whose file changed outside it is refused
  (`coedit_file_changed`: the app opens it alone).

#### The server's routes

The page calls these with the person's session (the interface cannot):

| Route | Does |
|---|---|
| `POST /api/files/plugins/ui/{plugin}/{view}/coedit/join` `{path, e2e?, lock?, watch?, unsent?: {count}}` | join (or start) the file's session → `{session, doc, owner, created, me, head, changes_head, saved_through, key_mode, key` or `sealed_key, token, socket: {url, ticket}, limits, unsent_words?}`. Checked here: the app runs, the view is its interface and opens this kind of file, the app holds `files:co-edit` and `files:read`, the person may read the file (confinement, ACL). A file the server holds only as ciphertext needs `e2e: true` (the page holds the folder key) and an app the encrypted folder's door lets in - `files:e2e-plaintext`, the administrator's switch, not a vault, not a `.fxe` (`403 encrypted` otherwise) - and in a folder whose names are encrypted, no kind is asked of a stored name the server cannot read, as at the read and save doors; its answer is `key_mode: "folder"` with the members' `sealed_key` (empty until the starter stored it), never a `key`. `doc` is the file's session key and `owner` an opaque id of the person for it (what this browser's kept changes are filed under); `unsent: {count}` (changes this browser kept) adds `unsent_words` - the question and its two answers in the reader's language. `409 coedit_not_ready` while the session's creator has not stored the base, `409 coedit_nothing_to_watch` for a person who may only read the file while there is no session to follow |
| `POST …/coedit/{sid}/key` `{client, token, sealed}` | an encrypted folder's session: the key its starter sealed with the folder key, stored as it is, once → `{stored: true}` (`400 coedit_invalid` for a session of an ordinary folder or a second time) |
| `POST …/coedit/{sid}/append` `{client, token, kind, base, ctr, ct}` | a sealed entry (`ct`, base64) at `base + 1` → `{seq}`; `409 coedit_conflict {head}`, `409 coedit_no_lease`, `403 coedit_read_only`, `409 coedit_log_full`, `413 coedit_too_large` |
| `POST …/coedit/{sid}/lease` `{client, token, op, changes_seen}` | → `{granted}` |
| `PUT` / `GET …/coedit/{sid}/blob/{name}?client=&token=` | a sealed blob, once per name (`201 {size}`; `409 coedit_blob_exists`) / its bytes (`404 coedit_no_blob`) |
| `POST …/coedit/{sid}/ticket` `{client, token}` | a fresh socket ticket → `{url, ticket}` |
| `POST …/coedit/{sid}/leave` `{client, token}` | leave → `{left: true}` |
| `GET /api/coedit/ws?ticket=` | the member's socket: after `{"type":"subscribe","from":N}` every entry after N in order (`{"type":"entry","entry":…}`), each once, then each new one; the others' cursors (`{"type":"eph","client","ctr","ct"}`); `{"type":"ended","reason"}` when the membership ends (`left`, `timeout`, `revoked`, `rekeyed`, `closed`). It takes the member's cursors (`{"type":"cursor","ctr","ct"}`) and pings. A ticket is single-use and lasts 60 s |
| `PUT …/save?path=…&coedit=<sid>&client=&token=&through=N` | the save over the file, recorded in the session's log as `saved` (`through` and the file's signature after the write); refused (`412 changed`) when the file is no longer what the session holds |

A request naming a member that is not the caller's (another account, a wrong
token), a session that ended or another app's session answers
`410 coedit_gone`. Writes (`append`, `lease`, `blob` PUT) need a token's
`write` verb, like a save; a token without it joins as a watcher. Audited: `app_plugin.coedit_join`,
`app_plugin.coedit_watch` (a watcher's join), `app_plugin.coedit_leave`
(with its reason), `app_plugin.coedit_saved`; a join's row says `e2e` for a
file of an encrypted folder.

The relay's state is in the database (migration 00107: `coedit_sessions`,
`coedit_members`, `coedit_entries`, `coedit_blobs`; 00109:
`coedit_cursors`; 00165: what a renamed file, the last save and a new folder
key need); a session moves by compare-and-set, so several filex
processes on one database serve one session. The sealed blobs are files
under `FILEX_COEDIT_DIR` (`<data_dir>/coedit`), which they must share. A
socket is woken at once by an entry written in its own process and reads
the log from the database otherwise (every 2 s). A cursor reaches the
members of its own process at once and the others' through the database:
each member's last sealed cursor is one row, written at most twice a second
and gone when the member leaves, which every socket reads with the log - no
other service between the processes. Settings: [CONFIGURATION.md → Editing together](CONFIGURATION.md#editing-together).

What the relay sees: which file has a session, who joined and left it and
when, whether each may write, how many entries of each kind and how big, how
often cursors move, the size of the base and of each blob, when a save
happened and which part of the log it holds - never an entry's, a cursor's or
a blob's content (in an ordinary folder the server could open them with the
key it keeps, as it can read the file itself; in an encrypted folder it
holds only the key sealed with the folder key and cannot).

### `PUT /api/files/plugins/ui/{plugin}/{view}/save`

The server half of `file.save` and `file.saveAs`, with the person's session
(the frame calls it; the interface cannot). Every check is made again here:
the app is running, the view is its interface, the app holds `files:write`,
the file is of a type the view `applies` to, and the person may write it -
confinement, ACL editor (or the file is the caller's OWN draft, issue #71),
the write gate (locks, filex's own folders, somebody else's draft refused),
not a read-only storage, not in an encrypted folder and not a single
encrypted file (`.fxe`, 0.55) - `403 encrypted` - and the person's quota
(`507 quota_exceeded`, before a byte is written). A NEW file ("save as") is
held to the same rules: its name must be of a kind the view applies to
(`422 not_applicable` - a diagram editor never saves an `.html`), and never
into an encrypted folder (`403 encrypted`). A failed write answers
`500 save_failed` with a sentence of filex's own; the error itself is in the
server's log.

- `?path=<qualified>` - a new version of that file (versioning keeps the
  previous one) → `200 {saved, path, name, size, modified}`; audit
  `app_plugin.ui_save`. `modified` (0.56) is the version's date as a listing
  says it (Unix ms): with `size`, the `expect` of the next save.
- `&expect=<size>:<ms>` (0.56) - only over the file as it was listed then
  (upload_expect's rule): another version written meanwhile answers
  `412 {"error": "changed"}` and nothing is written - or, with
  `&conflict=copy` (0.57), is answered with a conflict copy.
- `&beside=<ext>` and `&conflict=copy` (0.57) - a save written beside the
  file instead of over it, under a name the server chooses
  ([Saving beside the file, conflict copies](#saving-beside-the-file-conflict-copies)).
- `&e2e=1` (0.56) - a file of an end-to-end encrypted folder, for an app
  granted `files:e2e-plaintext`: the body is ALREADY encrypted in the browser
  with the folder key, and one that does not start like a file of an
  encrypted folder (`filexe2e`, version 1 or 2) is refused
  (`422 {"error": "not_encrypted"}`). Refused also: an app without the grant
  (`403 not_granted`), the administrator's switch off, a vault (`403
  encrypted`), a `.fxe` (`403 encrypted`), a file no longer in an encrypted
  folder (`409 changed`). Audit `app_plugin.e2e_save`. A chunked save names
  `e2e=1` in every chunk (a chunk without it is not that save's: `404`).
  ⚠ In a folder whose names are encrypted (level 2) the file's stored name is
  ciphertext and tells the server no kind, so it does NOT hold such a save to
  the kinds the view applies to: the browser chose the app by the decrypted
  name. What it holds the save to there is the grant, the encrypted folder
  (no vault), the person's write right on the file, the gates, `expect` and
  ciphertext only. A name it can read (level 1, or a name written in the
  clear into a level-2 folder) is held to its kind as always.
- `?dir=<qualified folder>&name=<file name>` - a NEW file there, under a free
  name beside anything that is there → `201`. The folder is the one the
  person chose in the frame's folder dialog; nothing in the request proves
  that, so it is checked like any folder (`files.create` on the new name).
- The body is the content, as it is. Up to `FILEX_APP_PLUGIN_MAX_OUTPUT_MB`.
  A `.csv` (0.57) is written in the file's own way, and
  `&csv_delimiter=&csv_encoding=&csv_bom=&csv_eol=` say how the body is
  written ([CSV files: how they are written](#csv-files-how-they-are-written)).
- **Chunked**, for anything over 8 MiB (the explorer does it by itself): the
  first chunk with `&chunk=start` → `202 {session, received}`; the next ones
  with `&session=<id>&offset=<received>`; the last one adds `&final=1` and is
  answered like a one-shot save. Each chunk is at most 8 MiB, so a reverse
  proxy's body limit never trips; the file is written once, at the end. A
  chunk at the wrong offset answers `409 {received}`; a session is the
  person's, for that app, view and file - any other request naming it is
  `404`; an abandoned one is removed after 30 minutes.

### `GET /api/files/plugins/ui/{plugin}/{view}/read?path=<qualified>`

What an interface's `file.read` reads (0.54). The server checks what it checks
for a save - the app is running, the view is its interface, the person may
run apps (`plugins.run`), the app was granted `files:read`, and the
administrator did not turn the app off for this kind - and then answers the
bytes the explorer's preview would, under the person's own read permission
and confinement (ranges included). Before 0.54 the frame checked the grant
itself and read the preview directly.

A file the server holds only as ciphertext - in an end-to-end encrypted
folder or a vault, or a single encrypted file (`.fxe`): the files whose row
says `encrypted` - is never read here: `403 {"error": "encrypted"}`, its
`message` the server's sentence naming the file (0.55; 0.54 answered the
ciphertext). Asked only of a file the person may read; anything else gets
the preview's own answer.

`&e2e=1` (0.56): the explorer holds the folder's key and will decrypt in the
browser ([A file of an encrypted folder, in the clear](#a-file-of-an-encrypted-folder-in-the-clear-encrypted_folders-056)).
For an app granted `files:e2e-plaintext`, a file of an encrypted folder (not
a vault's, not a `.fxe`) is answered as the ciphertext the storage holds,
and the handover is recorded (`app_plugin.e2e_read`); without the grant
`403 not_granted`, with the administrator's switch off or in a vault
`403 encrypted`. A plain file reads as without it. In a folder whose names
are encrypted (level 2), the administrator's rule for the kind
(`403 handler_off`) is not asked of a stored name the server cannot read:
the browser asked it of the decrypted name.

A `.csv`'s answer (0.57) carries `X-Filex-Text-Dialect`: how the file is
written, as JSON (`{"delimiter": ";", "bom": false, "crlf": true,
"encoding": "windows-1254"}`). It is set only on the file's own answer, never
on a refusal, and never for `&e2e=1`.

Every answer that is the file (0.57) carries `X-Filex-Version: <size>:<ms>`,
the version handed over as a save's `expect` names it: the explorer's frame
sends it back with the app's next save that asks for a conflict copy, so a
change made after the read is noticed. Never on a refusal, never for
`&e2e=1` (the frame knows that file's version from its listing).

An interface's kept state (`state.get` / `state.set`) lives in the person's
preference document; one app may keep up to `limits.app_state_max_bytes`
(16 KiB of JSON) there, which `PUT /api/me/prefs` enforces
(`413 APP_STATE_TOO_LARGE`) and the frame says as `too_large` before it saves.
The sealed store of an encrypted session (`appStateE2e`, 0.56) is a second
share under the same number, measured on the ciphertext the server keeps.

### CSV files: how they are written

A spreadsheet hands a CSV back its own way: the Office editor's engine, like
the ONLYOFFICE Document Server it comes from, writes the whole table with its
own delimiter, line ends and encoding, and every cell as the sheet shows it
(`007` as `7`). filex writes a save over a `.csv` in the FILE's way instead,
the same rules for an app and for the Document Server (`internal/officesave`;
[docs/ONLYOFFICE.md → CSV files](ONLYOFFICE.md#csv-files)):

- **Opening.** `file.read` of a `.csv` answers `text_dialect`
  `{delimiter, bom, crlf, encoding}`, read by the server from the file's first
  64 KiB. `delimiter` is one of `,` `;` `\t` `|`; `encoding` is a name a
  browser's `TextDecoder` takes: `utf-8`, `utf-16le`, `utf-16be`, or a code
  page filex recognises from the file's letters (`windows-1250` Central
  European, `windows-1251` Cyrillic, `windows-1252` Western, `windows-1253`
  Greek, `windows-1254` Turkish, `windows-1257` Baltic). `as: 'text'` is already
  decoded with it; with `bytes` or a stream the app decodes them itself
  (`new TextDecoder(text_dialect.encoding)`). The SDK's `file.read(as)`
  answers the whole result, `text_dialect` included.
- **Saving.** The app saves the CSV as it likes: UTF-8 text, any of the four
  delimiters, either line end. It may say how (`file.save` `csv`, the SDK's
  `fx.save(data, {csv})`):

  | Field | Value |
  |---|---|
  | `delimiter` | `,` `;` `\t` or `\|` |
  | `encoding` | a `TextDecoder` name; `utf-8` for a string the SDK sends |
  | `bom` | the bytes start with a byte order mark |
  | `eol` | `crlf` or `lf` |

  The server reads the same from the bytes - the encoding from a byte order
  mark or UTF-8's own rules (bytes that are not UTF-8 and say nothing are
  read in the file's own code page), the line ends outside quotes, the
  delimiter as the one under which the save reads as the file's table - and
  refuses a save the declaration contradicts: `422 {"error": "csv_dialect",
  "field": "delimiter" | "encoding" | "bom" | "eol"}`, nothing written. A
  field left out is not checked; no `csv` at all is read from the bytes alone,
  so an app written before 0.57 keeps working.
- **What is written.** The save in the file's own delimiter, byte order mark
  (or none), line ends and encoding. Every record nobody changed is written
  byte for byte, every cell nobody changed with its own text (`007`, a date
  as it was spelled). A file in a code page or in UTF-16 stays in it; a
  character its encoding cannot hold refuses the save:
  `422 {"error": "csv_encoding", "encoding": "windows-1254"}`, the message
  naming the character (save a copy in UTF-8 with `file.saveAs`). A
  spreadsheet package (XLSX, ODS, XLS bytes) is `422 {"error": "csv_not_text"}`;
  a declaration that is not of the shape above `400 {"error":
  "csv_declaration"}`. The bridge hands these on as `invalid` with the code as
  its message.
- **Editing together** saves through the same door, so a session's save is
  written the same way. A **new** `.csv` (`file.saveAs`) has no file to be
  written the way of: it is written as the app sent it, once it is what the
  declaration says. A file of an **encrypted folder** never reaches these
  rules (the server holds its ciphertext only): `text_dialect` is absent and
  `csv` is ignored.

### Saving beside the file, conflict copies

Two rules a Document Server's save has always had in filex are an app's too
(0.57), written by the same code (`internal/officesave`, the callback and the
app door alike), so a document behaves the same whichever editor saved it
([docs/ONLYOFFICE.md](ONLYOFFICE.md)).

**A format the file cannot hold** (`file.save` `beside`, the SDK's
`fx.save(data, {beside: 'docx'})`): the office editor opens a `.doc`,
`.xls` or `.ppt` (and the other kinds it reads but cannot write) and saves
OOXML. The app says so, and filex writes the save BESIDE the file, which is
left as it was:

- the name is filex's: the file's own name with that extension
  (`rapor.doc` → `rapor.docx`), or the next free `rapor (2).docx`;
- `beside` is one of `docx`, `xlsx`, `pptx`, `docm`, `xlsm`, `pptm`, `odt`,
  `ods`, `odp`, and the bytes are that package (a zip): `400 bad_request` /
  `422 not_applicable` otherwise, nothing written. The same extension as the
  file's own is an ordinary save over it;
- only for a person who may create files in that folder (`files.create` on
  the new name, as every door that creates a file asks): otherwise `403
  permission_denied`, nothing written - the app keeps the document, the
  person can download it;
- the answer is `{saved, size, name: "rapor.docx", beside: true}`; the person
  is told in the bell too, and the audit has `file.app_saved_beside`;
- later saves of the same opening go to that file: the explorer's frame
  saves over the name it was given, an editing session records it on the
  server (every member's save lands there);
- never for a file of an encrypted folder: there a file is saved in its own
  format only (`unavailable` in the page, `422 encrypted` at the server).

**A file that changed since the app read it** (`file.save` `conflict:
'copy'`): somebody else saved it, a sync client wrote it. Without the option
such a save is what it was in 0.56 (refused with `failed` / `changed` where
filex checks it: a file of an encrypted folder, an editing session); with it,
filex writes the save as a conflict copy beside the file -
`<name>.filex-conflict-<UTC time>.<ext>` (`teklif.filex-conflict-20261016T091500.docx`),
in the save's format (`beside`'s, when given) - keeps the other change in the
file, and answers `{saved, size, name, conflict: "<the copy's name>"}`. The
change is noticed against the version the app read: every read's answer
names it (`X-Filex-Version`) and the frame sends it with the save; in an
editing session the session's own record decides. The same creator rule
holds (`403 permission_denied` when the person may not create files there);
later saves of the opening go to the copy; the audit has
`file.app_saved_conflict`. When the interface reads the file again (or joins
its session), it holds the file and not the copy: the next save is over the
file. A file of an encrypted folder or a vault (0.76) gets its copy too, with
an encrypted name where the folder has those: the page makes and names it, so
the server records an upload and not `file.app_saved_conflict`. Before 0.76
such a save was refused (`failed` / `changed`), and in an editing session it
still is: the session keeps the text.

An app written for 0.56 asks for neither, and nothing changes for it.

### Who is looking, and in which language

`session.user.name` is the person's display name, else their username -
never their e-mail address, never a token - on every page that mounts an
app's interface (the explorer, the standalone editor, the app pages, the
desktop app's windows) and in an embed that sets `userName`
([INTEGRATION.md](INTEGRATION.md)). It is not a permission: the name is what
the people the file is shared with already see, the frame has no network to
send it anywhere, and the app's module is told who asked on every call
anyway (`context.actor`). The office editor writes it as the author of its
comments and tracked changes; '' (nobody signed in) leaves the app's own word.

`session.locale` is the reader's language, for the app's own words.
`session.editor_lang` (0.57) is the language the administrator fixed for
document editors (*Admin → Office and previews → ONLYOFFICE → Editor
language*, `FILEX_ONLYOFFICE_LANG`; a code such as `de`, `pt-PT`, `zh-TW`):
an app that draws a document editor draws it in that language, as the
Document Server does, and keeps its own words in `locale`. Absent while each
person's own language decides (`auto`).

### `POST /api/files/plugins/ui/{plugin}/{view}/call`

`{method, params, paths}` → the module's `ui_call` answer (`200 {result}`).
The paths are the files the interface was opened with; each is checked for
the person asking exactly like a view's (confinement, ACL viewer, not in an
encrypted folder and not a `.fxe`) and handed to the module as
`context.inputs` (file refs,
never paths). A module without `ui_call` answers `404 unsupported`.

## Streaming media (`media:stream`, 0.63)

An app that plays video or sound asks filex for a **stream session** on a
file it was opened on and puts the address it gets in its interface's
`<video>` or `<audio>`. filex either serves the file as it is, with byte
ranges (**direct**), or runs ffmpeg on it and serves a fragmented MP4 while
the person watches (**transcode**). filex itself plays nothing and decides
nothing about formats: the app reads the file (`media_probe`), decides
whether the browser can play it, and if not, which codecs and filters the
transcode uses. filex runs the process, feeds it the file, holds it to the
rules below, and stops it.

A session writes nothing anywhere: no copy of the file, no output, no
cache. ffmpeg reads the file from filex itself, over an address that only
the machine filex runs on can reach, with the storage's own ranged read
(nothing is copied first, and no size limit applies), and writes the MP4 to
filex, which hands it to the browser.

### Manifest

```json
{
  "permissions": ["files:read", "media:stream"],
  "ui": {
    "bundle": { "url": "…", "sha256": "…" },
    "media_stream": true
  },
  "views": [
    { "id": "player", "placement": "viewer", "ui": "index.html",
      "applies": { "mime": ["video/*", "audio/*"] }, "label": { "en": "Player" } }
  ]
}
```

- **`media:stream`** (a permission, named in `permissions`): the host
  functions below. The review says *"Streams videos and sound it opens to
  your browser, and can convert them on the server while you watch, using
  the server's processor or graphics card"*. An app that adds it in an
  update answers `permissions_changed`, like any other.
- **`ui.media_stream: true`** (derived permission `ui:media-stream`): the
  interface may play the sessions. filex adds the stream address of THIS
  app, `<O>/_appui/_media/<app>/`, to the page's `media-src` and to
  Chrome's `Connection-Allowlist`, and nothing else: `connect-src` does not
  change, so the page plays a stream and cannot `fetch` one. The frame gets
  `allow="fullscreen; autoplay"` and the page `fullscreen=(self)`, so the
  player may go full screen when the person asks (a click); no other app's
  frame gets either. The review says *"Its interface plays the streams filex
  makes for it from files you open with it, and may play them full
  screen"*. A manifest that sets it without `media:stream` is refused.
  filex 0.63 and later; an older filex refuses the field.
- `files:read` is needed too: a stream reads the file.

### The host functions

All five answer JSON and fail in band (`{"error": {"code", "message"}}`).

| Function | Permission | Who may call it |
|---|---|---|
| `media_capabilities` | `media:stream` | every call but a thumbnail or a route visit |
| `media_probe` | `media:stream` + `files:read` | a screen or a job that a person started, or a viewer on a share link (not an app's public page, not the wake-up) |
| `media_stream_open` | `media:stream` + `files:read` | a screen: `view_event`, an interface's `call` (on a share link too: [On share links](#on-share-links-063)) |
| `media_stream_state`, `media_stream_close` | `media:stream` | a call of the same person to the same app (on a link: the same link and page visit) |
| `file_read_at` | `files:read` (none on an `asset:N` ref) | every call that may read its inputs, a thumbnail included |

#### `media_capabilities`

`{}` →

```json
{
  "transcode": true,
  "probe": true,
  "hwaccel": {
    "vaapi": { "available": true, "encoders": ["h264_vaapi", "hevc_vaapi", "av1_vaapi"] },
    "qsv":   { "available": true, "encoders": ["h264_qsv", "hevc_qsv", "av1_qsv"] },
    "nvenc": { "available": false, "reason": "this ffmpeg was built without NVENC" }
  },
  "preferred": "qsv",
  "encoders": ["aac", "av1_qsv", "av1_vaapi", "h264_qsv", "h264_vaapi", "hevc_qsv", "hevc_vaapi", "libopus", "libsvtav1", "libx264", "libx265"],
  "limits": { "max_transcodes": 2, "max_transcodes_per_user": 1, "max_sessions_per_user": 8, "idle_timeout_s": 300, "session_ttl_s": 14400 },
  "active": { "transcodes": 1, "mine": 0 }
}
```

- `transcode` is false when ffmpeg is not installed (the slim image) or
  the administrator set the server's transcodes to 0; `reason` says which.
  A direct session works either way.
- `probe` is false when ffprobe was not found (beside ffmpeg, then on
  `PATH`).
- `hwaccel` is filex's own finding, made once per process with a short
  trial encode on the render node: `available` means the trial worked, not
  that the encoder is compiled in. `encoders` lists that kind's encoders
  the ffmpeg was built with.
- `preferred` is what `"auto"` means here: the first of `vaapi`, `qsv`,
  `nvenc` whose trial worked, else `none`.
- `encoders` are the encoders a stream is likely to name, among the ones
  this ffmpeg was built with.
- `active` counts the transcode sessions open now, on the server and the
  asking person's.

#### `media_probe`

`{ref, timeout_s?}` (`timeout_s` default 15, at most 60) →

```json
{
  "duration_s": 5423.4,
  "container": "mov,mp4,m4a,3gp,3g2,mj2",
  "bit_rate": 48210000,
  "size": 32681544213,
  "video": [
    { "index": 0, "codec": "prores", "profile": "HQ", "pix_fmt": "yuv422p10le",
      "chroma": "4:2:2", "bit_depth": 10, "width": 3840, "height": 2160,
      "fps": 23.976, "field_order": "progressive", "color_transfer": "bt709", "color_primaries": "bt709",
      "default": true }
  ],
  "audio": [
    { "index": 1, "codec": "pcm_s24le", "channels": 2, "layout": "stereo", "sample_rate": 48000, "language": "eng", "default": true }
  ],
  "subtitles": []
}
```

ffprobe reads the file the way a transcode does (below): through filex,
from where it is, never a copy. `chroma` (`4:2:0`, `4:2:2`, `4:4:4`,
`4:0:0`, the rare `4:1:1`, `4:4:0` and `4:1:0`, or empty for an RGB
format) and `bit_depth` are read from the pixel format; `rotation` is the
display rotation in degrees; `field_order` is ffprobe's (`progressive`, or
`tt`, `bb`, `tb`, `bt` for interlaced pictures that want a deinterlace
filter such as `yadif`, `bwdif`, `deinterlace_vaapi` or
`deinterlace_qsv`; absent when ffprobe does not say); `color_transfer` is
`smpte2084` for HDR10 and `arib-std-b67` for HLG. The
lists are empty, never absent. A file ffprobe cannot read is `invalid`
with ffprobe's own line; a clock that runs out is `timeout`; ffprobe not
installed is `unavailable`.

#### `media_stream_open`

```json
{ "ref": "in:0", "mode": "transcode", "hwaccel": "auto",
  "args": ["-map", "0:v:0", "-map", "0:a:0?", "-c:v", "h264_qsv", "-global_quality", "25",
           "-vf", "scale_qsv=w=1920:h=-2:format=nv12", "-c:a", "aac", "-b:a", "160k"] }
```

```json
{ "ref": "in:0", "mode": "direct", "content_type": "video/mp4" }
```

→

```json
{
  "session": "ms_6Kq3Zt0h0bPq1yVd",
  "url": "/_appui/_media/filex-video/AbCd…43 characters",
  "mode": "transcode",
  "hwaccel": "qsv",
  "content_type": "video/mp4",
  "expires_at": "2026-12-02T18:04:05Z",
  "idle_timeout_s": 300
}
```

- **`mode`** - `direct` serves the file unchanged, with byte ranges, as
  `content_type` (`audio/*` or `video/*`; default the file's own type, which
  must be one of those). `transcode` serves a fragmented MP4 (`video/mp4`).
- **`hwaccel`** (transcode) - `auto`, `vaapi`, `qsv`, `nvenc` or `none`
  (default). A kind named outright that does not work on this server is
  `unavailable`, never a silent software run; `auto` is `preferred`. The
  answer says what was used.
- **`args`** (transcode) - ffmpeg OUTPUT options, held to
  [What a transcode may say](#what-a-transcode-may-say).
- **`url`** is the session's address, path-absolute: give it to the
  element as it is (`video.src = url`) or resolve it against the page
  (`new URL(url, location.href)`). It is the credential: whoever holds it
  reads the stream until the session ends. Do not send it anywhere else.
- **`session`** names it to `media_stream_state` and `media_stream_close`;
  it opens nothing by itself.

The session belongs to the person whose call opened it, to the app, and to
that one file. It is bound to what the call was made with - the sign-in
session or the API token, and the request's root - and to the file as it
was then (its size, modification time and etag, its node in the
catalogue): signed out, the token revoked, or the file rewritten or
replaced, the session ends at its next check (`access`, `changed`).

#### `media_stream_state`

`{session}` →

```json
{
  "session": "ms_6Kq3Zt0h0bPq1yVd", "mode": "transcode",
  "open": true, "running": false, "runs": 3, "bytes_sent": 81920331,
  "last_exit": -1, "exit_reason": "out_of_memory", "stderr_tail": "",
  "last_activity": "2026-12-02T14:05:01Z", "expires_at": "2026-12-02T18:04:05Z"
}
```

`open` false with `ended`: `closed` (the app), `replaced` (the same person
opened another in this app over the per-person limit), `idle`, `expired`,
`access` (the person may no longer read the file, their account is off,
they signed out or the API token was revoked, the file is outside the
request's or the token's root or in an encrypted folder now, or the app
lost its grant or was stopped), `changed` (the file at that path is no
longer the one the session opened: rewritten, replaced or gone; open a new
session to play what is there now), `stopped` (filex shut down). An
ended session is answered for a minute, then `not_found`. `runs` counts
the transcodes started (each request of the address is one); `last_exit`
is the last one's exit code, `-1` when filex stopped it (the browser left,
a newer request replaced it, the session ended); `exit_reason` (0.63) is
there only when the last one was ended by a signal filex did not send,
with `last_exit` `-1`: `out_of_memory` when the memory cgroup filex runs in
counted an out-of-memory kill meanwhile (cgroup v2 `memory.events`,
`oom_kill`: the container's memory limit is too low for this transcode),
else `killed` (an operator, a crash, a kill filex cannot attribute). A
player opens the stream again after filex's own stop (no `exit_reason`)
and does not after a kill, which would recur; `stderr_tail` is the end
of its ffmpeg error output (4 KiB).

#### `media_stream_close`

`{session}` → `{"closed": true}`. The address stops answering and a running
ffmpeg is stopped. Closing an ended session is not an error; a session that
is not this person's in this app is `not_found`.

#### `file_read_at`

`{ref, offset, max}` (`max` at most 1 MiB) → the same frame as
`file_read`: `0x00` + the bytes, `0x01` when `offset` is at or past the end,
`0x02` + an error envelope. A short read is not an error. It reads one
range of the file from the storage (a ranged read where the storage has
one), without opening a handle: what a container parser needs to read an
index at the end of a file. The kit: `pluginkit.ReadInputAt`.

#### Errors

| Code | When |
|---|---|
| `permission_denied` | the permission is not granted, or the call may not use the function (the table above) |
| `not_found` | the ref is not one of the call's inputs (or lies outside its root); the session is not this person's in this app, or ended more than a minute ago |
| `invalid` | an unknown `mode` or `hwaccel`, an option a transcode may not set, a `content_type` that is not audio or video, a direct session on a file that is not, a file ffprobe cannot read |
| `unavailable` | ffmpeg or ffprobe is not installed, the server's transcodes are 0 (on a share link: fewer than two), the hardware named does not work here, the storage cannot be read |
| `busy` | the server runs its most transcodes already, the person's own limit is held by sessions of other apps, or share links hold their own most (a link's, or every link's together) |
| `link_capped` | `media_stream_open` on a share link with a download limit: such a link does not stream, the visitor downloads the file instead |
| `timeout` | `media_probe`'s clock ran out |

### The stream address: `GET <base>/_appui/_media/<app>/<token>[?start=<seconds>]`

Served on the interface origin (the same host and path prefix as the
interface's package, `FILEX_APP_UI_ORIGIN` when it is set) and nowhere
else. Credential-free and cookieless: the token in the path is the
credential, a cookie or an `Authorization` header is ignored, and filex's
own access log writes the path with the token replaced.

- **Direct**: `200` / `206` with `Accept-Ranges: bytes`, every range the
  browser asks for read from the storage as it is asked (`416` for one
  past the end). `start` is ignored: the browser seeks with ranges.
- **Transcode**: `200`, `Content-Type: video/mp4`, `Accept-Ranges: none`,
  the body as ffmpeg writes it. A `Range` header is ignored (a `200` is a
  valid answer to one). Every `GET` starts an ffmpeg at `start` seconds
  (default 0; at most a week, up to six decimals) and stops the one this
  session was running: **seeking is a new address** (`?start=1830.5`), and
  a session runs one ffmpeg at a time. ⚠ The stream's own clock starts at
  0 at `start`: the player shows `start + video.currentTime`. `HEAD`
  answers the headers and starts nothing.
- Every answer: `Cache-Control: no-store`, `X-Content-Type-Options:
  nosniff`, `Content-Security-Policy: default-src 'none'; sandbox`,
  `Referrer-Policy: no-referrer`, and no `Access-Control-Allow-Origin`: a
  `<video>` or `<audio>` element plays the address as it is (`video.src =
  url`); a page's `fetch()` of it, or an element with `crossorigin`, is
  refused by the browser. (Up to the first 0.63 candidates it answered
  `*`, and any page that learned an address could read the file.)
- `404` for a token that is unknown, ended, or of another app's path (one
  answer for all three); `400` for a `start` that is not seconds; `429`
  with `Retry-After` when a transcode is started again too often (below);
  `503` when the file or ffmpeg cannot be started.
- ⚠ The token is in the path. filex's own access log replaces it, but a
  proxy or CDN in front of filex that logs request paths writes it down:
  [CONFIGURATION.md → Streaming media](CONFIGURATION.md#streaming-media).
- When the browser closes the connection, filex stops the ffmpeg (its
  whole process group) at once.
- ⚠ Safari plays a direct session, not a transcode: it asks for byte
  ranges of a file whose size it knows before it plays one, and a stream
  being made has no size yet.

### What a transcode may say

The app writes ffmpeg **output** options; filex writes everything else.
The command filex runs:

```
ffmpeg -filter_threads <n> -filter_complex_threads <n>
  -nostdin -hide_banner -nostats -loglevel error
  <hardware flags for the kind>
  -protocol_whitelist http,tcp -format_whitelist <containers>
  [-ss <start>] -threads <n> -i http://127.0.0.1:<port>/src/<source token>
  <the app's args>
  -f mp4 -movflags frag_keyframe+empty_moov+default_base_moof pipe:1
```

`<n>` (0.63) is the number of processors filex itself may use, 1 to 16:
Go's `GOMAXPROCS`, which follows the container's CPU limit, so a
container given 4 CPUs on a 20-core machine decodes with 4 threads where
ffmpeg alone would open 20 (and a 4K HEVC decode outgrows a modest memory
limit). A stream on the graphics card (a kind other than `none`) decodes
its input with at most 4 threads, since each one is another surface in the
card's frame pool (4K 4:2:2 HLG on VA-API: 448 MB with 1, 535 MB with 4,
1166 MB with 16, at the same speed), and not 1, since a file the card cannot
decode falls back to the processor (**Hardware** below). An operator who
wants fewer sets the `GOMAXPROCS` environment variable, which filex's own
scheduler follows too. The app's `-threads`
and `-filter_threads` are the output's and the filter graph's: a
`-filter_threads` of the app's takes the place of filex's, `-threads` is
the encoder's and leaves the input's as it is.

- **The option list.** Each argument is an option (`-name` or
  `-name:<stream specifier>`) from this list, followed by its value when it
  takes one: `c`, `codec`, `vcodec`, `acodec`, `b`, `maxrate`, `minrate`,
  `bufsize`, `crf`, `qp`, `q`, `qscale`, `global_quality`, `preset`,
  `tune`, `profile`, `level`, `rc`, `rc_mode`, `cq`, `qmin`, `qmax`,
  `low_power`, `look_ahead`, `look_ahead_depth`, `async_depth`, `bf`,
  `refs`, `g`, `keyint_min`, `sc_threshold`, `forced-idr`, `quality`,
  `compression_level`, `deadline`, `cpu-used`, `row-mt`, `tag`, `bsf`,
  `strict`, `vf`, `af`, `filter`, `pix_fmt`, `s`, `r`, `aspect`,
  `fps_mode`, `vsync`, `ac`, `ar`, `sample_fmt`, `ch_layout`, `map`,
  `map_metadata`, `map_chapters`, `t`, `to`, `threads`, `filter_threads`,
  `max_muxing_queue_size`, `frag_duration`, `min_frag_duration`,
  `avoid_negative_ts`, `muxdelay`, `muxpreload`, and without a value `an`,
  `vn`, `sn`, `dn`, `shortest`. At most 128 arguments.
- Anything else is `invalid`, by name: an input or global option, the
  options filex writes (`-i`, `-f`, `-ss`, `-movflags`, `-y`, the hardware
  flags), one that writes a file (`-report`, `-vstats`, `-passlogfile`,
  `-progress`, `-x264-params` and the like), a bare word (which ffmpeg
  would read as another output file).
- **Values** keep engine_run's shape: no `/`, no `\`, no `..`, no NUL, no
  leading `@`, at most 1024 characters.
- **Filter graphs** (`-vf`, `-af`, `-filter`) are read the way ffmpeg
  reads them (quotes, `\` escapes, `@instance`, pads, an `sws_flags=…;`
  prefix) and may name only what a player needs: `null`, `anull`, `copy`,
  `acopy`, `scale`, `scale_vaapi`, `scale_qsv`, `scale_cuda`, `scale_npp`,
  `vpp_qsv`, `hwupload`, `hwupload_cuda`, `hwdownload`, `hwmap`, `format`,
  `aformat`, `yadif`, `yadif_cuda`, `bwdif`, `bwdif_cuda`, `bwdif_vulkan`,
  `deinterlace_vaapi`, `deinterlace_qsv`, `fps`, `setsar`, `setdar`,
  `setparams`, `setpts`, `asetpts`, `zscale`, `tonemap`, `tonemap_vaapi`,
  `transpose`, `transpose_vaapi`, `hflip`, `vflip`, `crop`, `pad`,
  `aresample`, `pan`, `volume`. Any other filter is `invalid`, by name
  (up to the first 0.63 candidates the rule was a list of refused
  filters).
- **The input** is read only as a container that holds its own media
  (mov/mp4, matroska/webm, avi, mpeg-ts, mpeg-ps, flv, ogg, mxf, asf, the
  raw audio and video streams, ...): never a playlist or a list (hls, dash,
  concat), which would make the server fetch the addresses a file names,
  and only over filex's own loopback address. `media_probe` and filex's
  own video and audio thumbnails read a file under the same rule (0.63).

**Hardware.** The app names the kind; filex adds the device (the render
node it found, or `FILEX_MEDIA_RENDER_DEVICE`) and these flags, and nothing
from the app reaches them:

| Kind | Flags filex writes | Frames arrive as |
|---|---|---|
| `vaapi` | `-init_hw_device vaapi=va:<render node> -filter_hw_device va -hwaccel vaapi -hwaccel_device va -hwaccel_output_format vaapi` | VA surfaces: `scale_vaapi`, `h264_vaapi` / `hevc_vaapi` |
| `qsv` | `-init_hw_device vaapi=va:<render node> -init_hw_device qsv=qs@va -filter_hw_device qs -hwaccel qsv -hwaccel_device qs -hwaccel_output_format qsv` | QSV surfaces: `scale_qsv` / `vpp_qsv`, `h264_qsv` / `hevc_qsv` |
| `nvenc` | `-init_hw_device cuda=cu:0 -filter_hw_device cu -hwaccel cuda -hwaccel_device cu -hwaccel_output_format cuda` | CUDA frames: `scale_cuda`, `h264_nvenc` / `hevc_nvenc` |
| `none` | nothing | system memory: any software filter and encoder |

A file the hardware cannot decode (ProRes anywhere; 4:2:2 or 10-bit H.264
on Intel; what a GPU decodes depends on its generation, `vainfo` lists it) is
decoded by the processor and arrives in system memory; a graph that works
both ways starts with `format=nv12|vaapi,hwupload` (VA-API) or
`format=nv12|qsv,hwupload=extra_hw_frames=16` (QSV). The probe says which
case a file is.

### Limits and the life of a session

Kept in memory: a restart of filex ends every session.

| Setting (Admin → Apps and plugins) | Variable | Default | Meaning |
|---|---|---|---|
| `media.max_transcodes` | `FILEX_MEDIA_MAX_TRANSCODES` | 2 | transcode sessions open at once on the server; 0 switches transcoding off |
| `media.max_transcodes_per_user` | `FILEX_MEDIA_MAX_TRANSCODES_PER_USER` | 1 | of those, one person's |
| `media.max_sessions_per_user` | `FILEX_MEDIA_MAX_SESSIONS_PER_USER` | 8 | sessions of either mode one person holds |
| `media.idle_timeout_seconds` | `FILEX_MEDIA_IDLE_TIMEOUT` | 300 | a session that delivered nothing this long ends |
| `media.session_ttl_minutes` | `FILEX_MEDIA_SESSION_TTL` | 240 | the longest a session lives |

The defaults suit a small server (four Celeron cores, 8 GB): two
transcodes in software is what such a processor keeps up with at 1080p,
and many more with its graphics. A change applies at once, to sessions
opened from then on.

- A transcode session holds its place from `media_stream_open` until it
  ends, whether or not its ffmpeg is running. Close it when the player
  closes (`pagehide`), or it holds the place until it is idle.
- Over the per-person limits, the person's **oldest session in the same
  app** ends (`replaced`) and the new one opens: opening the next video
  in a player that forgot to close the last one just works. Held by other
  apps' sessions, the limit is `busy`. A refused open ends nothing.
- **Idle**: no byte delivered for `idle_timeout_s`, whether no request is
  open or the browser stopped reading (paused). The session ends and its
  ffmpeg is stopped. A paused player that resumes gets an error from the
  address: the interface asks `media_stream_state`, sees `idle`, opens a
  new session and plays it from where it was.
- **Access** is asked again every 30 seconds while the address is read:
  the person's account is on, the sign-in session or API token the call
  was made with still stands (not signed out, revoked or expired), the
  file is inside the request's root and the token's `root:`, the person
  may still read it, it is not in an encrypted folder, and the app is
  installed, running and holds `media:stream`. Any of those gone, the
  session ends (`access`). On a share link the link is asked instead
  ([On share links](#on-share-links-063)). Then the file: rewritten,
  replaced or gone, the session ends (`changed`).
- **Restarts**: a transcode's address starts ffmpeg (a request, a seek)
  8 times in a row and once every 4 seconds after that. Asked more often
  it answers `429` with `Retry-After: 4`, and the ffmpeg it runs goes on.
- What filex runs is ffmpeg in its own process group, with nothing of
  filex's environment but `PATH`, a throwaway home and the hardware
  drivers' variables (`LIBVA_DRIVER_NAME`, `LIBVA_DRIVERS_PATH`,
  `LIBVA_MESSAGING_LEVEL`, `ONEVPL_SEARCH_PATH`, `CUDA_VISIBLE_DEVICES`,
  `NVIDIA_VISIBLE_DEVICES`, `NVIDIA_DRIVER_CAPABILITIES`) when the
  operator set them.

Operators: [CONFIGURATION.md → Streaming media](CONFIGURATION.md#streaming-media)
(the settings) and
[INSTALLATION.md → GPU installation (for videos)](INSTALLATION.md#gpu-installation-for-videos)
(a graphics card for the conversions).

### On share links (0.63)

Where the administrator turned the app's **Run on share links** on
([`…/{id}/share-links`](#getput-idshare-links-063)), filex's share page
(`/s/<token>`) opens a shared file in the app's viewer, for a visitor nobody
signed in. The same interface, the same bundle; what changes is what it may
do there.

**Which views.** A `viewer` with a `ui` and no `requires`. The page picks
it the way the explorer does (the administrator's Default apps order); a
kind switched off for the view is not opened by it, and the server hands a
view only a file of a kind it names (`applies.ext` / `applies.mime`).

**What the interface sees.** `session.link` is `true`, `user.name` is `""`,
every `files[].readOnly` is `true`. The bridge answers `session.get`,
`file.read`, `engine.call` and `ui.title`; `ui.dirty` and `ui.close` are
accepted and ignored; every other method answers `unavailable` (no save, no
save-as, no toast, no question, no clipboard, no download, no print, no
job, no state, no license, no editing together). An app that wants to work
on a link checks `session.link` and leaves out what it cannot do.

**What the module sees.** A `ui_call` on a link runs in the **share scope**:

- `CallContext.link` is `true`; there is no `actor` and no storage name.
- The input is the shared file, read-only, told by its place in the link
  (`path_rel` is `clip.mp4` or `sub/clip.mp4`, never the server's path;
  `path` is empty).
- Only these host functions answer: `file_open`, `file_read`,
  `file_read_at`, `file_close`, `settings_get`, `engine_available`,
  `media_capabilities`, `media_probe`, `media_stream_open`,
  `media_stream_state`, `media_stream_close`. Every other one is
  `permission_denied` ("on a share link an app reads the shared file and
  plays it, and nothing else") - writes, state, data, notifications, mail,
  network, jobs, links, engines that run.
- Two calls at once per link (`busy` past that), beside the app's own
  screen-call slots.

**Stream sessions on a link** belong to the **link and the page visit**,
not to a person: the share page gives each visit a random id, and a
visit's sessions are its own (another visit of the same link, or a person,
gets `not_found` for them).

- **One transcode per link** at a time, every visit together, and at most
  4 sessions per link (or a person's limit, if that is lower). A visit's
  new session replaces only that visit's oldest; another visit holding the
  link's transcode makes the open `busy`, it is never ended to make room.
- **Links have a pool of their own**: every link together runs at most half
  the server's transcodes, rounded down (a server that runs one runs none
  for links: a transcode open there is `unavailable`, play the file
  direct), and holds at most 32 sessions. The people signed in keep the
  rest; the server-wide limits hold over both.
- **A link with a download limit does not stream.** `media_stream_open`
  there answers `link_capped`, direct or transcode alike, before anything
  is counted: a stream serves the file for hours, any number of times
  over, and would turn one download into as many as a visitor likes.
  Offer the download instead. (`file.read` spends one of the link's
  downloads, as the page's own download does; `media_probe` spends
  nothing.) On a link without a limit each open is counted in its
  downloads, the way the page's own preview is.
- **The link is asked again** every 30 seconds while the address is read:
  not past its expiry, its PIN the same as when the session opened, no
  download limit set on it since, its creator still able to hand the file
  out, the file still the link's, the app still allowed on links. Any of those gone, the session ends
  (`access`); a revoke ends it at once. The file rewritten or replaced
  ends it too (`changed`).
- The stream address carries its own token and reads no cookie (the
  frame has none: WebKit's sandbox, #634); the page's PIN cookie is read
  only by the page's own doors.

The page's doors, for reference (filex's page calls them, never the frame):
`GET /api/public/s/{token}/viewers` (`{views, open_rules}`, empty before
the PIN or with no app allowed), `GET /api/public/s/{token}/app/{plugin}/{view}/read?path=`
(the file; `401` before the PIN, `404` for anything the link does not
serve, `410` past its expiry or its downloads) and
`POST /api/public/s/{token}/app/{plugin}/{view}/call`
(`{method, params, path, visit}` → `{result}`; a refusal says its kind,
never the server's detail; the app's own error keeps its words).

### Not covered

- **An app's own public page** (a share an app made, `public_pages`) runs
  no viewer and no stream: `media_stream_open` from a public page's call is
  `permission_denied`.
- **Subtitles** are not carried in a transcode (`-sn` is the safe
  default); `media_probe` lists them so the app can say they are there.
- **A file of an encrypted folder** is stored encrypted: a stream of it
  would carry the encrypted bytes, and the browser plays nothing.

### The kit

`pluginkit.MediaCapabilitiesGet`, `MediaProbeFile`, `MediaStreamOpen`,
`MediaStreamStateGet`, `MediaStreamClose`, `ReadInputAt`; the types and
constants are `pluginkit.Media*`. `plugintest.Host` has the same methods
and judges a request as the host does (the option list is the host's own,
`pkg/pluginkit/mediacmd`): `MediaCaps` plays another server, `MediaProbeFn`
answers a probe, `Streams` records what was opened, `EndStream` ends a
session the way filex would.

## An app's office engine (`engines.office`, 0.57)

An app may bring an engine for filex to run **on the server**: today an
office engine, which does what an ONLYOFFICE Document Server does for filex -
the conversions apps ask for (`engines:office`) and office thumbnails. The
Office editor app brings one. Operators read
[ONLYOFFICE.md → The office engine without a Document Server](ONLYOFFICE.md#the-office-engine-without-a-document-server);
this is the contract.

### The `engines.office` block

```json
"engines": {
  "office": {
    "url": "https://github.com/BRF-Tech/filex-office-editor/releases/download/{tag}/engine.zip",
    "sha256": "9b1e…",
    "editor": "editor"
  }
}
```

- `url` - where `engine.zip` is; `{tag}` expands like `wasm.url`, and a
  relative address is read against the repository (an install from GitHub)
  or the manifest's own address (an install from an address). An upload
  carries the zip itself, as the multipart part `engine`.
- `sha256` - **required**, the zip's SHA-256 (64 hex digits, read lower-case):
  the engine runs code on the server, so it is always pinned. The pin is in
  the manifest, so a signed manifest (an app with no module) or a module whose
  `describe` declares the same block (an app with one; a different pin is
  refused like a different `ui`) covers it.
- `editor` - the directory of the interface bundle that holds the editor's
  `sdkjs/` and `fonts/` (`editor` when left out): the engine reads them from
  the installed bundle rather than carrying a second copy.

The block needs a `ui` block, whose bundle must hold files under
`editor/sdkjs/` and `editor/fonts/` (with the directory `editor` names),
checked at install. It derives the permission **`office-engine`**, which the
review says in its own sentence; naming it in `permissions` is refused. It
needs no module: an app that is only an interface may bring an engine.
`engines` with no `office` in it is refused. filex before 0.57.0 does not know
the field and refuses the manifest - declare `filex: ">=0.57.0"`.

### `engine.zip`

| Entry | What |
|---|---|
| `x2t-server.wasm` | ONLYOFFICE's converter, the server build: a WASI command ([How x2t runs](#how-x2t-runs)) |
| `layout-host.wasm` | QuickJS as a WASI command, which runs `layout/worker.js` |
| `layout/worker.js` | the page layout's worker ([The layout worker](#the-layout-worker)); the scripts it loads that the editor's bundle does not carry go beside it in `layout/` |

Checked at install: files only (no links), clean relative names unique
ignoring case, stored or deflated, every entry read to its end, a `.wasm`
entry must be WebAssembly, at most **256 MiB** zipped, **160 MiB** per entry
and **512 MiB** unpacked; the three entries above must be there. The zip is
written to the app's directory as it came and is **never unpacked**: the
engine process reads it in place, and holds it - and the interface bundle -
to its pin when the app loads and every time a process starts. An upgrade
keeps the replaced version's `engine.zip` with it, so *Back to …* puts the old
engine back too. Refusals: `manifest_invalid` (no engine supplied, or a rule
above), `sha256_mismatch`, `too_large`; an unreadable multipart part answers
`engine_unreadable`'s sentence.

### The engine process

filex runs the engine in a process of its own - `filex office-engine`, a
hidden command of the same binary - and never inside its own: the engine is
the app's code, not filex's. The process gets its configuration as JSON in
the environment variable `FILEX_OFFICE_ENGINE_CONFIG` and nothing of filex's
own environment (no `FILEX_*`, no secrets):

```json
{"engine": "…/app-plugins/office-editor/engine.zip", "engine_sha256": "…",
 "package": "…/app-plugins/office-editor/ui.zip", "package_sha256": "…",
 "editor_dir": "editor", "cache": "…/office-engine", "work": "…/filex-office-1234",
 "max_mb": 2048, "prepare": false}
```

Its **first line** on stdout is a hello: `{"ready": true, "compile_ms": 940}`,
or `{"error": "…"}` and an exit when a package does not hash to its pin or a
module does not compile. A **prepare run** (`"prepare": true`) compiles both
modules into the cache, starts a worker of each kind once (which writes the
layout's bytecode), says `{"prepared": true, "compile_ms": …}` and exits; filex
runs one after an install, an upgrade or a new filex, and calls the engine
*preparing* until it ends. After the hello, filex writes **one request per
line** on stdin and reads **one answer per line** on stdout, in order, one job
at a time; closing stdin ends the process. Nothing else is written to
stdout.

```json
{"id": 7, "op": "convert", "in": "…/run-1/in.docx", "from": "docx", "to": "pdf",
 "out": "…/run-1/in.pdf", "max_bytes": 536870912}
{"id": 8, "op": "thumbnail", "in": "…/document.xlsx", "from": "xlsx", "out": "…/page.png",
 "size": 320, "params": {"spreadsheetLayout": {"fitToWidth": 1, "gridLines": true}}, "max_bytes": 4194304}
```

`to` is the conversion API's output type (an extension, or `pdfa`);
`delimiter` and `code_page` are its CSV knobs when the app named them
(`1` tab, `2` semicolon, `3` colon, `4` comma, `5` space; `65001`); `out` must
not exist - the result is created there. A thumbnail is a PNG of the first
page fitted into `size` x `size`, laid out with `params` (the editor's json
parameters: a sheet's page layout, the one a Document Server is asked for).

```json
{"id": 7, "ok": true, "bytes": 70870, "pages": 3, "ms": {"to_bin": 410, "layout": 2310, "from_bin": 160}}
{"id": 8, "ok": false, "code": -3, "what": "x2t-86", "error": "…"}
```

A failure's `code` is the number a Document Server's conversion API would
have answered, so filex says both back ends' failures with one table; `what`
is its short name (what a thumbnail row records):

| `code` | When |
|---|---|
| `-5` | a password (x2t's 90, 91) or DRM (85) |
| `-7` | a target this engine does not make from that document (x2t's 82, 88; HTML, EPUB and Markdown are made from text documents only) |
| `-9` | x2t could not tell what the input is (89, 95) |
| `-10` | too large: x2t's own limits (93, 94, 96), the memory cap (`memory`), or a result over `max_bytes` (`over: true`, nothing written) |
| `-2` | x2t's own clock (83) |
| `-3` | anything else x2t answers (80, 84, 86 ...), a trap (`x2t-trap`), a function the build lacks (`x2t-missing`), the layout failing (`layout-<stage>`) |
| `-1` | x2t's 81; the process ended without an answer (`crash`, asked again later) |

The job's deadline is filex's: when it passes, filex kills the process (the
job is `timeout`) and the next job starts another. Memory: every module's is
capped by `max_mb` (`FILEX_OFFICE_ENGINE_MAX_MB`) and x2t's is reserved up to
the cap when it starts (address space only: what x2t writes is backed, and
given back when the job ends); filex ends a process holding about twice the
cap (read on Linux and Windows).

**What a conversion runs.** Office to office (docx, odt, rtf, txt, xlsx, ods,
csv, pptx, odp, their templates and macro-enabled kinds): x2t alone. PDF,
PDF/A, PNG, JPEG, HTML, EPUB and Markdown: x2t into the editor's format, the
layout, then x2t into the target (a PNG or JPEG is the first page at its own
size, the Document Server's default for a picture). A CSV is read and written
in UTF-8, with the delimiter asked for - read from its first line when none
is, written with a comma.

### How x2t runs

A new instance of `x2t-server.wasm` per run, on a directory of the job's own
mounted at `/w`, with the arguments `x2t /w/params.xml`, `TMPDIR=/w/tmp`, a
random source of the system's, and the conversion order written the way a
Document Server writes it (`m_sFileFrom`, `m_sFileTo`, `m_sTempDir`,
`m_bIsNoBase64`, `m_sFontDir`, `m_sJsonParams`, `m_oThumbnail`,
`m_nCsvTxtEncoding` and `m_nCsvDelimiter`). `m_nFormatTo` is always the
target's type: by the extension alone x2t writes a plain `.docx` for a
template and refuses a `.doc`, `.xls`, `.ppt` or `.csv` into the editor's
format. The module is compiled without wazero's context watch (2 to 4.6 times
faster; it is stopped by ending its process). What it imports from `env` is
answered the way emscripten's JavaScript answers it: `invoke_<sig>` through
the module's own `fx_dyncall_<sig>` export, with `fx_unwind` and `setThrew`
after a longjmp (`_emscripten_throw_longjmp`); a module without
`fx_dyncall_*` gets wazero's emscripten invokes;
`emscripten_notify_memory_growth` does nothing; any other `env` import is a
function the link left undefined, and reaching it ends the run
(`x2t-missing`).

### The layout worker

`layout-host.wasm` runs with the arguments
`layout-host /e/layout/worker.js /e <kind>` (`word`, `cell` or `slide`) and
`LAYOUT_CACHE=/c`, and sees three directories:

| Path | What |
|---|---|
| `/e` | read only: `engine.zip`'s `layout/` as `/e/layout`, and the bundle's `editor/sdkjs/` and `editor/fonts/` as `/e/sdkjs` and `/e/fonts`, read from the zips in place |
| `/j` | the engine process's work directory: each job's files, in a directory of its own |
| `/c` | the layout's bytecode cache (shared by the engine processes, written by the prepare run) |

Its first line on stdout is `{"ready": true}` (or `{"ready": false, "error":
"…"}`). Then it takes one job per line on stdin -
`{"in": "/j/j3/Editor.bin", "out": "/j/j3/pdf.bin", "fonts": "/j/j3/fonts", "mode": "pdf", "json": null}`,
`mode` being `pdf` (the pages' drawing), `image` (a picture) or `html` (the
document's HTML, at `out`) - and answers one line: `{"ok": true, "pages": 3}`
or `{"ok": false, "stage": "open", "error": "…"}` (`open`, `calculate` or
`save`; an error that says *out of memory* is the cap). The images of the
document are in `media/` beside `in`; the worker writes the fonts the pages
were drawn with into `fonts` as `<id>.ttf`, which x2t reads for the PDF. A
worker stays warm for its kind and is started again after 20 documents or
once its memory passes 1.5 GiB.

**The cache**, in `<data dir>/office-engine/`: `wazero/` (the compiled
modules, keyed by the module, wazero's version and the machine),
`bytecode/` (per engine and bundle) and `prepared/` (a marker per engine,
bundle, filex version and machine that has been prepared).

## Interface preferences

Not an app-plugin route, but the one a surface's theming rides on:
`GET|PUT /api/me/prefs?surface=web|desktop` keeps theme, palette, density and
language **per person per surface** in the database
(migration 00047) rather than in `localStorage`, which is per browser and
never per person. Shapes in [BACKEND.md](BACKEND.md#interface-preferences).

## Frontend needs (M1 - added by the UI side; the backend implements)

Things the explorer and the admin SPA code against that the sections above
did not pin down. Each is what the frontend sends or expects today.

1. **Paths, not storage ids.** The explorer holds adapter-qualified wire
   paths (`docs://reports/nda.pdf`) and no id→name map, so `POST …/run`,
   `GET …/views/{plugin}/{view}` and `POST …/event` are sent with `paths`
   (`?path=` on the opening `GET`; a modal's events carry `path` AND, when
   it was opened on a selection, `paths` - see the view section above) in
   that form - the same form `/api/files/copy` and
   `/api/files/move` already accept. `storage_id` is optional and omitted;
   the server resolves the storage from the path's first segment (name or
   uid, as `storageref` does).
2. **Ops row `outputs[].path` is adapter-qualified too** (`docs://…`), so the
   tray's "Open" can load the folder and select the file without guessing
   a storage.
3. **View events from a footer button:** `event: "submit"` when the button
   is the surface's `primary` one, `event: "action"` otherwise; `action_id`
   is the button's id in both cases; `data` is `{}` in M1 (no `form` node
   yet) and the surface's `state` is echoed unchanged.
4. **`text` node props:** `{"text": Text | string, "tone"?: "muted" | "danger" |
   "info", "heading"?: bool}` (`value` is accepted as an alias of `text`).
   `divider` has no props; `row` only has `children`. Anything else renders
   as "unsupported" in M1.
5. **Upgrade dry run:** `POST …/{id}/upgrade?dry_run=1` answers exactly like
   the install dry run (`{manifest, permissions, wasm_sha256}`) so the same
   review step can precede an upgrade.
6. **Dry-run `permissions[].reason`** is the manifest's text in every language
   (`{"en": …, "tr": …}`) and may be absent. The wizard reads it - or, when it
   is absent, `manifest.permission_reasons[id]` - in the caller's locale, and
   says "no reason given" when neither has one. ⚠ Printed as it arrives, it
   shows as raw JSON (it did, until v0.43.0 was about to ship).
7. **Client cache invalidation:** the explorer asks
   `/api/files/plugins/actions` again, and replaces its rows in place, when the
   server says `apps.changed` or `access.changed` on the live socket
   ([REALTIME.md](REALTIME.md#when-the-installed-apps-change)), after a change made
   in the same tab, and when a page without a socket comes back on screen. An
   interface that is open keeps the version it was opened with.
8. **Ops `cancel` on a finished job** should answer `409` (or `204` as a
   no-op); the tray only offers Cancel on `pending`/`running` rows and polls
   right after.

## Frontend needs (M2 - added by the UI side; the backend implements)

What the surface components and the two placements code against beyond
the sections above.

1. **Users lookup - exact shape.** `GET /api/files/plugins/users?plugin=<name>&q=<text>`
   answers `200 {"users": [{"user_id": 3, "email": "ayse@example.com", "name": "Ayşe Yılmaz"}]}` -
   the same object a `people-picker` value holds, so a picked row goes
   into `data.values[id]` unchanged. `q` is matched against name and email,
   case-insensitive; at most 20 rows; an empty `q` answers `[]`. `403
   permission_denied` when the plugin does not hold `users:lookup` (and a
   404 from an older server) turn the picker into free email entry for the
   life of the node - it never asks again. `name` may be absent.
2. **`form` values are flat.** A `form` node's fields land in `data.values`
   under their FIELD KEYS (`values.quality`, not `values.<form id>.quality`),
   because that is how the plugin declared them; the form node's own `id`
   holds no value. Every other value-holding node (`people-picker`,
   `pin-input`, `file-chooser`) contributes `data.values[<node id>]`.
   `submit`, `action` and `change` all carry the whole map; a `change`
   answer that arrives after a later event was posted is discarded by the
   client, and after a `change` answer the person's current entries win
   over the echoed `values`.
3. **`change` cadence.** Only `form` edits post `event: "change"` (300 ms
   after the last keystroke). Choosing a person, a file or typing a PIN
   does not - those ride on the next `submit`/`action`.
4. **`surface.errors` for form fields** is keyed by field key (`errors.quality`),
   for other nodes by node id. The field is drawn invalid with those words;
   an unknown key is ignored.
5. **`list` row actions** (drawn as the row's **Actions** menu) post `{"event": "action", "action_id": "&lt;action id&gt;",
   "data": {"values": {…}, "row_id": "&lt;row id&gt;"}}` - `values` included, so a
   row action inside a form screen sees the form.
6. **`file-chooser` answers adapter-qualified paths** (`docs://reports/nda.pdf`),
   chosen through the explorer's own picker; `kind: "dir"` requires a folder
   the caller may write into, `kind: "file"` any readable file. An empty
   string means "nothing chosen".
7. **`preview` reads through the manager's preview route** (the same
   authenticated fetch the viewers use), so the path must be one the caller
   may read; a refusal renders as "the preview could not be loaded", not as
   an error of the surface.
8. **`inspector` views load lazily.** The details panel lists the section for
   every `views[]` row whose `applies` accepts the selected single item
   (client mirror of `Matches`; storage rows and trashed rows never match)
   and asks `GET …/views/{p}/{v}?path=` only when the section is opened.
   Footer buttons post through `…/event` exactly as the modal does; `{op}`
   registers the job in the tray, `done` reloads the section.
9. **`home` views open with no `path`** (`GET …/views/{p}/{v}`). A host that
   wires `config.appHomePage` opens one as a **page of its own in the same
   tab** (`{base}app/{plugin}/{view}`, the open section in `?section=`); a
   host that does not keeps the older view dialog at size `xl` regardless of
   `surface.size`. Their `views[]`
   row's `icon` is a name from the explorer's icon set (`sign`, `convert`,
   …) and falls back to the generic plugin glyph.

## Frontend needs (M3 - added by the UI side; the backend implements)

What the public shell (`packages/core/src/components/public/`, over
`usePublicPage.ts`) and the two sign-track components code against beyond the
sections above. ⚠ The addresses below are the v3 ones: the shell is the SPA
served at `/s/` and `/d/`, and it talks to `/api/public/*`. Where a rule says
`/api/public/s/{token}`, v2 said `/api/p/{token}`.

1. **The visitor's language.** The shell reads the browser's language and
   sends it, and the plugin's `page_event` answers in `context.locale`, which
   the server derives from the same header. The shell also **offers a
   picker** - the languages `GET /api/public/branding` lists, including one an
   installed app added through `ui_locales` - because a stranger's browser
   language is a guess and the person reading a contract should be able to
   correct it. ⚠⚠ Choosing one **re-asks** the surface (`POST …/event` with
   `event: "change"`, the state and the values already on screen), it does not
   re-open the link: somebody three steps into signing, title typed and
   signature drawn, must not lose it by pressing the button next to the
   wizard.
2. **Errors carry `error` and may carry `message`.** `401 {"error":
   "pin_wrong"}`, `429 {"error": "locked", "message": "…"}`, `401 {"error":
   "pin_required"}` (event/file before an unlock), `404 not_found`,
   `410 gone`. The shell shows its own words for each code and appends the
   server's `message` for a lock; `message` is never shown on its own. ⚠ A
   `410` carries the **same object shape** as a live link, so the shell
   renders it from what it already parses.
   ⚠⚠ **`expired`, used up and `revoked` are ONE sentence on the page**, and
   that is deliberate rather than an omission. The three are distinguishable
   on the wire because the owner and the audit log need them; the *visitor*
   is told only "this link is not available - ask the person who sent it for
   a new one", because saying which one confirms that the token EXISTED, and
   somebody guessing tokens should not learn that from a page anybody can
   load. A shut PIN gate is a different thing again and says so
   (`pin_locked`, with the server's `message` if it sent one). This paragraph
   used to promise three sentences; the code has said one since v0.43.0
   (`PublicShell.vue` → `public-page-unavailable`), and
   `web/tests/components/publicShell.test.ts` asserts the three are
   indistinguishable - corrected here 2026-09-23 rather than left as a
   contradiction for the next reader. The same reasoning hides the link's
   TITLE until it opens: a locked gate does not name the document behind it.
3. **The unlock cookie is the server's whole session.** The shell keeps
   nothing: no token copy, no PIN, nothing in `localStorage`. An event that
   answers `401 pin_required` (the cookie expires after 12 h) returns the
   visitor to the PIN form, not to an error.
4. **`POST /api/public/s/{token}/event` is the view event without
   `path`/`storage_id`:** `{state, event, action_id, data}`, where `state` is
   the last surface's `state` echoed unchanged and `data.values` is the whole
   value map (M2 rules: form fields flat, other nodes under their id). An
   empty body means `{"event": "open"}`. The visitor's
   footer buttons post `submit` (primary) / `action` exactly as the modal
   does; a `202 {"accepted": true, "job_id"}` ends the conversation on the
   "received, thank you" screen and no further event is posted.
5. **Exposed copies are plain URLs.** `app.files[]` from the state answer are
   offered as links to `GET /api/public/s/{token}/file/{ref}` (`ref`
   URL-encoded, `pub%3A0`), opened in a new tab; the response's `inline`
   disposition and
   `Content-Type` are what the browser draws. A `preview` node may name an
   exposed copy with `{"ref": "pub:0"}` instead of `path`; the shell draws it
   from that same URL (`<img>` for a picture by `files[].mime`, `<embed>`
   otherwise) - no bytes are buffered in the page. The no-JS fallback lists
   the same URLs as plain links, so a signer on a locked-down browser can
   still read the document they were sent.
6. **`signature-pad` node:** `{id, modes?: ["draw","type","upload"],
   width?, height?, label?: Text, required?: bool, font?, fonts?: [key]}`
   (**v3.1**: `label` is drawn as a form field's label and `required` puts
   the same `*` on it - a required signature used to be the one required box
   with no star; `fonts` narrows the faces a typed signature may use, one
   face meaning no picker, and `font` is the one it starts in); value
   `{png_b64, mode, font?}` under `data.values[id]`
   (`font` on a `type` signature only - see *Faces*, below)
   (transparent PNG, at most 600×200 CSS px, drawn at the device pixel
   ratio; an upload is PNG/JPEG ≤ 200 KB fitted into that box). `null`
   when cleared or never signed. The value rides on the next
   `submit`/`action`, never on `change`.
7. **`pdf-fields` node:** `{id, src: {ref}|{path}|{url}, mode:
   "define"|"place"|"edit"|"fill", stamp_lines?,
   fields: [{id, type: signature|initials|date|text|checkbox, label?, page,
   x, y, w, h, assignee?, required?, value?, rule?, font?, style?, lines?,
   format?, placed?}], signers?: [{id,
   label: Text, color?}], signer?, types?}`. Coordinates are FRACTIONS (0..1) of the
   page's rendered viewport, origin top-left, with CropBox and /Rotate
   already applied by pdf.js; `lib/pdfFieldsGeom.fracToPdf` is the
   conversion to PDF user space (points, origin bottom-left of the
   unrotated page) a stamping plugin needs, for /Rotate 0/90/180/270.
   `page` is 1-based.
   - **`label` (v3)** is what the field is CALLED ("Ad soyad", "İmza",
     "Tarih") - shown in the box, in the fill form and in the audit trail.
     The placer names it (a default is offered per type); absent, the type's
     own name stands in, which is what every field placed before v3 has.
     Its reason: a signer used to be shown a whole document and told to find
     their boxes, and three boxes of the same type on one page were
     indistinguishable. A named field can be listed, asked for and reported.
   - **edit** → `data.values[id]` = the whole `fields[]` array, posted as
     `change` (300 ms debounce, like a form) and again on `submit`. Field
     ids are minted `sig-1`, `ini-1`, `date-1`, `text-1`, `chk-1`, never
     reused within the array. A field without `assignee` is anybody's;
     a single-signer surface assigns new fields to that signer.
   - **fill** → `data.values[id]` = `{"fields": [{id, value, font?, rule?}]}`
     for the fields the signer may act on (their own AND the unassigned
     ones) that hold a value; other signers' fields are drawn grey with that
     signer's label and never post. Values: signature/initials `png_b64`
     string, text string, checkbox `true`, date `YYYY-MM-DD` (today when
     tapped). An empty text, an unticked box and a cleared signature are
     absent, not `""`/`false`. The node seeds its values from
     `fields[].value` (and `font`) on arrival, so a re-opened screen keeps
     what was filled. ⚠ `font` and `rule` ride WITH the value because the
     stamping plugin reads this array and never sees the screen - a
     signature typed in Caveat that arrives as a bare string is stamped in
     whatever the plugin happens to default to.
   - `src.ref` resolves through the page's `fileUrl` (rule 5); `src.path`
     through the manager's authenticated preview route (M2 rule 7);
     `src.url` is **dropped by the host** (a screen may not make the viewer's
     browser fetch an address of the app's choosing). A document
     that cannot be loaded renders as "the document could not be loaded"
     inside the surface - never a blank, never a failed surface.
8. **`surface.errors[id]`** on a `signature-pad` / `pdf-fields` node draws
   the node invalid with those words, like any other node.
9. **The public shell boots with no session call at all**: no
   `/api/auth/me`, no `/api/capabilities`, no login redirect. It asks
   `GET /api/public/s|d/{token}/branding` (the link's tenant's identity;
   `/api/public/branding` when the server has no such route),
   `GET /api/public/s|d/{token}` and its `/slots`, and nothing else; a token
   that is not one renders "this link is not available".

## Frontend needs (v2 - added by the UI side; the backend implements)

What the state-aware menu, the lock badge, the `page` placement, the output
chip and the addressed notification code against beyond the sections above.

1. **A `page` view's address is relative to the SPA's MOUNT BASE.** The same
   bundle is served from `/admin/` and `/drive/` and only those
   prefixes fall back to index.html, so the client opens
   `{base}apps/{plugin}/{view}?path=…` with the base it was itself served
   from (`ExplorerConfig.pluginPageBase`; `lib/pluginPage` builds it). A
   host that wires no base keeps the modal - a `page` action still works,
   in a dialog. A shell with no tabs to open (the desktop app) takes the
   address through `ExplorerConfig.openPluginPage` instead. **0.50:** the
   same holds for a `page` screen an app asks for (a notification's deep
   link, a screen's or a finished job's `open`): when its tab does not open -
   no base, or a browser that blocks a tab nobody clicked for - it opens in
   the dialog, as the "new tab was blocked" message says. Up to 0.49 that
   path stopped at the message.

2. **The page is the SAME conversation as the modal.** It asks
   `GET …/views/{p}/{v}?path=` itself (event `open`) and posts to
   `…/event`; the action is NOT run through `…/run` first. So a `page`
   action's job is always born from the surface's own `job`, which is why
   `view_placement: "page"` on an action with no `view` is meaningless.
   **0.50:** the page FOLLOWS the job it queued (the ops list, as the tray
   reads it) and says how it ended - done in the app's own words, failed in
   the person's - and when the job's row carries `open` (above, Ops rows) it
   goes there in the same tab. Up to 0.49 it stopped at "the job is queued"
   and nothing said when it ended: the explorer in the other tab announces
   only the jobs it queued itself.

3. **`applies.state` is matched against the row's OWN plugin's keys.** The
   listing carries `app_state: ["<plugin>:<key>"]`; the client strips
   `"<the asking action's plugin>:"` and compares the remainder against the
   bare keys in `state` / `no_state`. An action can only ever ask about its
   own plugin's keys, and a client that compares without stripping shows no
   state-aware row at all - which reads as "the app is broken".

4. **A locked row arrives with `perm` already capped at `viewer`.** The
   client draws the badge from `locked` + `lock` and otherwise changes
   nothing: the write verbs disappear through the ordinary permission gate.
   A rename / move / delete that the server refuses answers
   `423 {"error": "locked", plugin, path, reason?, until?}` - a body the
   client turns into "«app» locked this file: «reason» - until «date»".
   ⚠ The STATUS is what identifies it; a 423 with an unreadable body still
   reads as a lock, never as "you are not allowed to do this".

5. **The ops row does NOT carry the job's output mode.** The tray's
   "new file" / "new version" chip is resolved client-side from the cached
   actions list (`plugin` + `action` → `output_mode`), so it is absent for a
   hidden action and for a surface that overrode the output for that one job
   (`job.output`, which the browser never sees). A wrong chip is worse than
   none - it is the difference between "your file was replaced" and "a copy
   appeared" - so `outputs[].path` staying adapter-qualified is what "Open"
   actually relies on. ⚠ In `version` mode that path IS the input, which is
   why the chip is worth drawing at all.
   *If the backend later puts `output_mode` on the ops row, the client
   prefers it: the manifest default is a guess, the row is the fact.*

6. **A notification without a target is not clickable.** `target` absent or
   `{"kind": "none"}` renders as plain text - no cursor, no hover, no click.
   It used to navigate to the notifications page, which is admin-gated, so
   for everybody else the click was a guard bounce that threw away the
   folder they were standing in. Events that CAN carry an address should
   carry one (`docs/NOTIFICATIONS.md` → Click target).

7. **`target.open` is a deep link, and the client trusts it.** The server
   validates that `open.action` / `open.view` belongs to `open.plugin`
   before storing it, so a client navigates to the file and dispatches
   `plugin:<plugin>/<action>` (or opens the view - as a page when that
   view's placement is `page`) without re-checking. On the web it travels
   as `?select=…&app=…&appAction=|appView=…` so the link survives being
   pasted, reloaded or opened in a new tab.

### Faces and rules (the sign track's two additions)

- **Five faces, a closed set**: `caveat`, `dancing-script`,
  `homemade-apple` (handwriting), `inter`, `source-serif` (formal). A
  `signature-pad` in `type` mode and a `pdf-fields` `text`/`date`/
  `signature`/`initials` field both offer them, and the KEY travels with
  the value (`font`). ⚠ A key, not a CSS family: the faces are shipped with
  the frontend (`packages/core/src/assets/fonts/`, OFL / Apache 2.0) so
  every signer gets the one they picked rather than whatever the machine
  happens to have - and a plugin re-rendering the name at print resolution
  knows which one that was. An unknown key resolves to `caveat`.
- **`rule` on a `text` field** - `{kind: "any"|"number"|"email", min?, max?}`.
  The browser shapes the keystrokes (digits only, no spaces in an email, the
  length bounds) and says what is wrong under the box; the rule then rides
  back with the value so the stamper formats what it is handed instead of
  parsing an ambiguous string. ⚠ It is a convenience, not a boundary: only
  the browser runs it, so a plugin that cares re-checks - the same
  relationship `applies` has with the server's re-check.
- **`format` on a `date` field** - which layout the date is written in, as
  one of the ids the node's `formats` prop offered (`[{id, label, example}]`;
  the signing app offers `DD.MM.YYYY`, `MM/DD/YYYY`, `YYYY-MM-DD`). The
  editor draws them as buttons carrying each layout's EXAMPLE, and the id
  travels back on the field, so the plugin stamps the layout the author
  chose instead of its own default. A field's `format` has to survive the
  round trip like `rule` does: dropped on the way through, the box comes
  back as "no layout" and a form that asked for `12/31/2000` quietly starts
  printing `31.12.2000`. With no `formats` catalogue there is no control and
  the plugin's default stands.
  ⚠⚠ **There is no `date` rule any more** (v3). `date` is a field type, and
  two ways to ask for the same thing is how you get two answers: a date
  placed as a `date` field arrived as `YYYY-MM-DD` while a date typed into a
  text field under the old rule arrived as `DD/MM/YYYY`, so a stamping plugin
  had to guess which of its own boxes it was looking at. An older manifest's
  `kind: "date"` is read as `any` rather than refused - the box keeps taking
  what the person types, it just stops pretending to be a second date
  control.
