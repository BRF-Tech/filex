# filex - RBAC & per-file/folder permissions (API + MCP reference)

Added in v0.1.41+ (backend `internal/acl`). This documents the access model and
every endpoint / MCP tool the feature exposes. Per-item access control is a
switch on each storage. Since 0.63 a **new** storage is born with it **on**
unless whoever makes it says otherwise; a storage saved before keeps what it was
saved with, so an upgrade changes nobody's access
([New storages start with it on](#new-storages-start-with-it-on)).

> **What an account may *do*** - delete, share, download, use SFTP, manage users -
> is the roles and per-user permission layer on top of this, in
> [PERMISSIONS.md](PERMISSIONS.md). A file action needs both: the grant level
> described here, and the permission. The explorer's
> [AI assistant](AI-ASSISTANT.md) (permission `ai.assistant`) is held to both
> as well: each tool it calls runs as the person who asked.
>
> In the admin panel the grants are **Admin → Folder access** (*Klasör
> erişimi*) - every per-file and per-folder grant, who has what, where - and
> the roles are **Admin → Roles**. (Before 0.49 the grants page was called
> *Permissions*.)

![Admin → Folder access: every per-folder grant - who, which storage, which path, which level](https://filex.sh/shots/roles/folder-access-1440.f3c2ad99244b.png)

> A grant can also be given to a **group** - every member holds it, the
> highest covering level still wins and the account ceiling still caps it.
> See [GROUPS.md](GROUPS.md#folder-access). In the panel routes below, `POST`
> takes a `group_id` in place of `user_id`; a group's grant is numbered apart
> from people's and is changed and revoked at
> `/api/files/permissions/groups/{id}`.

## Model

Two layers combine, then a ceiling is applied:

1. **Account role** (`users.role`): `admin` (full panel, exempt from all ACL),
   `user` (explorer only; read+write; can hold owner grants), `viewer`
   (explorer only; read-only - view/download, no edit/convert/mutate). For an
   account with no custom role of its own, `user` or `viewer` follows the role
   its groups give it ([GROUPS.md → The role](GROUPS.md#the-role)).

   "Explorer only" is a URL as well as a permission: give a `user` or `viewer`
   account the address `…/drive` and they land on their Home page - their
   storages, what they opened last, what they starred - one click from the file
   manager itself (uploads, sharing, search and the editor), with no admin
   chrome and nothing extra to deploy. `…/admin` is the same application served
   under the operator's prefix; a non-admin who follows an old `/admin/...` link
   is handed on to `/drive/` (and the backend re-checks the role on every
   `/api/admin/*` call regardless of which URL asked).
2. **Per-storage RBAC toggle** (`storages.rbac_enabled`; a new storage starts
   with it on since 0.63, see below):
   - OFF → storage visible to every authenticated user; capability = account
     role (user→editor, viewer→viewer, admin→owner). No grants needed.
   - ON → storage hidden; a non-admin sees only paths granted to them (directly
     or inherited from a parent folder). The size Home's storage card and the
     storage line print for them is the size of those paths, not of the
     storage, unless they hold its root
     ([GitHub #149](https://github.com/BRF-Tech/filex/issues/149);
     [Backend → Admin: quota](BACKEND.md#admin-quota)).
   - The folders on the way to a grant are listed so the person can walk to
     it, and nothing else inside them is. Such a folder's row (in the
     explorer, its search, the search page, Starred, Recent, tagged lists and
     the AI name search) carries the size of what the person holds below it
     and the newest date among those parts, not the folder's total and its
     newest change, which would tell them how much is in the folders they
     were never shown and when it last changed. A part with nothing
     catalogued yet gives no date, and the row then shows none. A row whose
     part could not be counted carries no size and no date at all (the
     fields are left out; the explorer draws `-`), and is listed as before.
     Lists sorted by size or date order by these
     figures (Starred and Recent in the server, from the newest 10,000
     entries), and a search's date bounds read them too, so neither a row's
     place nor whether it came back tells what the row does not print. A
     folder they can open keeps its own size and date.
   - Starred and Recent follow the access the person has **now**. Starring an
     item, or recording that it was opened, needs `viewer` on it; an item they
     may not open answers the same `404` as one that does not exist. A file
     they starred or opened and may no longer open leaves the lists, and comes
     back to them with the access: a row would tell its name and path, and a
     star does not say the file was ever theirs to see. Taking a star off
     needs no access.
3. **Item grant level** (`file_grants`): `viewer` < `editor` < `owner`.
   - Inheritance: a folder grant cascades to descendants. Effective level =
     highest covering grant (direct or inherited), then **capped by the account
     role** (a viewer account stays viewer even if granted higher).
   - Only an `owner` of an item (or an admin) may see/manage its permissions.

⚠ One surface was missing until the release this note ships in:
`/api/files/versions` had no ACL check
at all, so a `viewer` account could restore an old version over any file's live
bytes. Restore and snapshot now require **editor**; listing the timeline stays at
**viewer**. See [TRASH-VERSIONING.md](TRASH-VERSIONING.md#versioning-endpoints).

Enforcement is server-side at every `/api/files/*` chokepoint AND the `/api/ai`
(REST + MCP) surface, keyed off the authenticated user - so cookie sessions are
filtered too, not just tokens. `internal/confine` (the token `root:` scope hard
ceiling) still composes on top.

### New storages start with it on

Since 0.63 (task #381) a new storage is born with per-item access control
**on**: only administrators see it until it, or a folder in it, is given to
someone. Before, a new storage started with it off, so every account that signed
in opened it with the access of its role - and with a sign-in provider that
opens an account for anybody at a first sign-in, that was everybody the identity
provider knows ([SSO.md → First sign-in and storages with access control
off](SSO.md#first-sign-in-and-storages-with-access-control-off)).

One default, `model.RBACEnabledFor`, on every way a storage is made:

| Way in | Not said | Said off |
|---|---|---|
| **Admin → Storages → Add** | the switch starts on | turn the switch off; the form says what that means before the storage is made |
| `POST /api/admin/storages`, and the `admin_storages_create` MCP tool | `rbac_enabled` left out of the body: on | `"rbac_enabled": false` |
| `filex storage add` ([CLI.md](CLI.md)) | on | `--rbac=false` |
| The storage seeded on a fresh install ([CONFIGURATION.md](CONFIGURATION.md#zero-touch-seeding)) | on | `FILEX_DEFAULT_STORAGE_RBAC_ENABLED=false` |

The form learns the default from the driver list (`default_rbac_enabled` on each
entry of `GET /api/admin/storage-drivers`), so it cannot disagree with the API.

**Existing storages are not changed.** No migration touches a saved storage: one
an older release made with access control off stays off after the upgrade, and
nobody loses access by upgrading. The database column's own default is not
changed either; every engine's insert names the value, so the default lives in
the application, in one place for every engine.

**Open to every new account.** A storage with access control off is warned
about when a sign-in provider opens an account for anybody at a first sign-in
(`auto_create` on and `allowed_groups` empty): on the storage list, on the
storage's page and on **Admin → Identity providers**, with one click to the
storage's **Access** section, where access control is turned on after choosing
who keeps access. The warning goes when access control is on, or when the
provider opens accounts only for members of some groups (or not at all). The
data rides on answers the panel already reads: `open_first_sign_in` on a row of
`GET /api/admin/storages` and `GET /api/admin/storages/{id}` (the providers that
open it; absent when nothing does), and `open_storages` on `GET
/api/admin/auth-providers`. On a multi-tenant install a storage is listed only
with the providers whose newcomers would really reach it (a provider bound to a
tenant, a storage linked to that tenant, every storage for the platform's own
tenant), and a tenant's administrator, who manages no provider, is not told.

### What a new account starts with

A storage with access control on is reached only through a grant: a newcomer
who has none sees an empty page. **Admin → Settings → General → New accounts** says
what every account filex opens **by itself** starts with, so nobody has to wait
for an administrator to find them (GitHub discussion #148):

- **a role**: the built-in Standard user (the default), Viewer, or a custom
  role ([PERMISSIONS.md](PERMISSIONS.md#custom-roles));
- **groups** to join ([GROUPS.md](GROUPS.md)): the account holds what each
  group holds, its folders and its role. Not a group that makes its members
  administrators, and not one a directory sync brought in, whose members the
  directory decides ([GROUPS.md → Groups from directory
  sync](GROUPS.md#groups-from-directory-sync)); the page does not offer either
  and the API refuses both;
- **direct access**: a storage, or a folder in one, at a level (viewer,
  editor, owner), written as the account's own grant;
- **a folder of its own** (off by default): a folder made for each new
  account in a folder you choose, held as owner. See
  [A folder of its own](#a-folder-of-its-own);
- **a storage quota** (unlimited by default): one for every new account, and a
  value of its own for any role, which wins. See
  [QUOTAS.md → The quota a new account starts with](QUOTAS.md#the-quota-a-new-account-starts-with).

Any of them, together or none. One setting for the whole install, with no
per-provider override.

![Admin → Settings → General → New accounts: a group, a folder to reach and a starting storage quota chosen and saved, and what a new account starts with, in one sentence](https://filex.sh/shots/newaccounts/new-accounts-1440.3ffa26296c5b.png)

**Which accounts.** Every account filex opens by itself, through one function
(`auth.StartNewAccount`):

| Opened by | Starts with the setting |
|---|---|
| A first sign-in through OIDC, LDAP, PAM, Windows or the header proxy ([SSO.md](SSO.md#which-account-an-sso-sign-in-opens)) | yes |
| A sign-up on the sign-in page ([open registration](#open-registration)) | yes |
| **Admin → Users → Add**, `POST /api/admin/users` | no: the administrator chooses its role, groups and access right there. Only the storage quota: the form fills it in for the role picked and the administrator can change it; the API gives it when the request names no `quota_bytes` |
| An invitation ([SHARING.md](SHARING.md)) | no: it comes with the folder it was invited to. Only the storage quota of the role it is made with |

**The role, in this order:**

1. An account a provider makes an administrator (the OIDC admin group, the
   header proxy's admin role) stays an Administrator and gets no role.
2. A role the person's SSO groups name (a role's *Starting role for SSO
   groups*, [PERMISSIONS.md](PERMISSIONS.md#starting-role-for-sso-groups))
   wins over the setting's role.
3. Otherwise the setting's role.

Then the groups are joined, then the access is written, then the own folder
is made, then the storage quota of the role it ended up with is written (an
administrator's, its custom role's, else its built-in role's; a role a filex
group or a later SSO sync gives it does not pick the quota).
Accounts that exist already are never changed by the setting. A membership the setting makes is a hand one (`source: manual`): a
directory's sync never takes it away. A viewer account holds viewer grants
only, so a level above viewer is written as viewer on a Viewer account, as the
Grants API allows.

**What is left out.** Nothing here refuses an account; what can no longer be
given is skipped and logged, and the account opens with the rest:

- a group that no longer exists, that makes its members administrators (a
  sign-up must never open an administrator), or that came from a directory
  (the page offers neither and the API refuses both; this covers a row edited
  by hand or a group that changed since it was chosen);
- a storage that no longer exists, or whose access control is off (every
  account reaches it already);
- on a multi-tenant install, a group or a storage of another tenant: a
  tenant's account joins only its tenant's groups (an install-wide group takes
  a tenant's people only by hand, as for [SSO links](GROUPS.md#members-and-sso-links))
  and is given only the storages linked to its tenant;
- a custom role that no longer exists, is switched off or belongs to another
  tenant: the account keeps the built-in role.

**The warning.** When no group, no storage and no own folder is chosen and at
least one storage has access control on, the New accounts card and **Admin →
Identity providers** say that a new account starts with no storage, with one
link to the setting. Otherwise both say, in one line, what a new account
starts with, the own folder included. A person with no storage at all sees
why on their empty page: the account has no storage yet, and an administrator
gives it one.

![The New accounts card with nothing chosen while a storage keeps per-item access control on: a new account is given no access](https://filex.sh/shots/newaccounts/new-accounts-warn-1440.ff70cc0e6756.png)

![A newcomer approved before anything was chosen: the empty page says the account has no storage yet](https://filex.sh/shots/newaccounts/no-storage-1440.59a530b5f8c6.png)

#### A folder of its own

Switched on in the same card, with a storage and the folder to make them in
(**Made in**, empty for the storage's root). Every account filex opens by
itself then gets `<storage>/<made in>/<uid>`, given to it as **owner**
(viewer on a Viewer account, the same ceiling as above).

- **Named after the account's uid, never its username or address.** The uid
  (`users.uid`, a v4 UUID) is given the first time it is needed and never
  changes. A username or an address can change, a username given up can be
  taken by another account, and an account deleted and opened again with the
  same address is a new account: none of them can be pointed at someone
  else's folder.
- **Linked by the folder, not by its name.** The account's link to its
  folder is the folder's node id (`user_node_meta`, key `home_folder`, its
  value the id of the grant made for it). A rename or a move through filex
  keeps the node id, and the account's next sign-in moves the grant to the
  folder's new path; the old path's grant is removed. A grant an
  administrator removed stays removed. A rename made outside filex (on the
  disk, then synced) is a new folder to the catalogue: the link is lost, the
  grant stays on the old path, and filex makes no second folder.
- **Made once.** The account is marked as owed a folder when it is opened
  (`users.home_folder_due`); the mark goes once the folder is made, so a
  second sign-in makes no second one. A folder already at the path (an
  earlier attempt that got that far) is used as it is.
- **Made for an account that can sign in.** A sign-up kept switched off
  (waiting for approval, or for its address to be confirmed) gets its folder
  at its first sign-in, so a sign-up nobody approves leaves nothing on the
  storage.
- **A storage that cannot make it never fails the sign-in.** The folder is
  made on the storage first and then in the catalogue; when either cannot be
  done (the storage unreachable or read-only, a file at the path), the account
  opens without it, the log and the audit (`auth.home_folder_failed`) say why,
  and a later sign-in tries again (at most once every five minutes). A made
  folder is audited `auth.home_folder`.
- **Switched off, or a storage gone.** An account still owed a folder when
  the setting is switched off, or when the storage's access control is off
  or the storage is not one its tenant reaches, is no longer owed one; nothing
  already made is touched.
- **Deleting the account does not delete the folder.** Its files are the
  organisation's: they stay where they are, with the account's grant gone, and
  an administrator decides what happens to them. The link goes with the
  account, so from then on the folder is shown by its stored name, the uid:
  filex does not guess an owner from a name, and the uid is what tells it
  apart from the folders of accounts opened later.

**How the folder is shown.** Nobody reads a uid:

- **Its owner** sees it as **My folder** (*Klasörüm* in Turkish).
- **Anyone else it appears to** sees it by the owner's name (display name,
  then username, then address, the rule every screen names a person by): an
  administrator browsing the storage, someone the folder is shared with, and
  someone given something inside it, to whom the folder appears on the way
  there.
- **Everybody else** is told nothing: not the owner's name, not that the
  folder exists.
- **On a computer that syncs it** (the desktop app, `filex sync`, Files
  On-Demand) the copy carries the owner's name too: `Ali Veli/` on the disk,
  the uid on the server. The name is given once, when the folder first comes
  to that computer, and kept ([SYNC.md](SYNC.md#accounts-own-folders)).

It is the same in every view of the explorer: the row, the breadcrumb, a tab,
the details panel and its path, the **Location** column (search results,
Recent, Starred, a tag), the grid's and the gallery's parent line, and the
search hits of the command palette. Only the name shown changes: the stored
name stays the uid, and every request uses it. `GET /api/files/capabilities`
tells the explorer which folders they are: `home_folder` is the caller's own
(`<storage>://<path>`), and `home_folders` the other people's the caller can
see (`<storage>://<path>` -> the owner's name). Both are found by the link,
never by a name; an owner renamed is read by the new name at the next load.

The storage must have per-item access control on: on any other storage every
account reaches every folder, so no folder there would be anyone's own, and
the API refuses it (`rbac_off`).

#### Open registration

People can create their own local account on the sign-in page. **Off by
default**; switched on in the same card, with two steps that are both **on**
by default:

- **An administrator approves each new account.** The account is opened
  switched off (`disabled_reason: pending_approval`) and listed *Waiting for
  approval* on **Admin → Users**; switching it on approves it. Its sign-in is
  answered `account_pending` until then.
- **Confirm the email address.** The sign-up mails a link
  (`mail.account_verify`, in the language the sign-in page was in; the account
  starts in that language too). The link is built on the
  [public address](CONFIGURATION.md#public-url), never on the address the
  sign-up came from: set it before you open registration. The account is
  opened switched off
  (`disabled_reason: email_unconfirmed`, *Email not confirmed* on Admin →
  Users) and its sign-in is answered `email_unconfirmed`. The link works for 7
  days and once; the page it opens asks for the password chosen at the sign-up,
  so that somebody whose address a stranger signed up with does not confirm the
  stranger's account by opening the mail. That confirms the address, and the
  account then waits for approval when that is on, or opens. An administrator who switches the
  account on lets it in without the confirmation; the address then stays
  unconfirmed, so nobody's first SSO or directory sign-in is given the account
  by it ([SSO.md](SSO.md#an-address-nobody-confirmed)). **Only when email works**:
  without verified SMTP (**Admin → Settings → General**, the email form and its
  test; [CONFIGURATION.md](CONFIGURATION.md#zero-touch-seeding) for the
  variables) no link could reach anybody, so the step is skipped and the card says so.
  When the link cannot be sent, the account waits for an administrator
  instead.

With both off, the account opens at once. The sign-up then starts with the
[New accounts setting](#what-a-new-account-starts-with) like every other new
account.

![The sign-in page's Create an account form](https://filex.sh/shots/newaccounts/register-1440.dbe7a74f167e.png)

![The answer to a sign-up while an administrator approves each one](https://filex.sh/shots/newaccounts/register-pending-1440.ea02fbf62b7d.png)

When registration is closed, the sign-in page shows no link and
`POST /api/auth/register` answers **403** `registration_closed`. It is also
closed while filex's own password sign-in (`local`) is not running, and always
on a multi-tenant install: a stranger's account would land in the platform's
own tenant, which reaches every storage, or in a tenant whose administrator
never chose to take strangers.

**Abuse.** The sign-up is counted per network (an IPv4 address, an IPv6 /64):
five, then one every ten minutes, answered **429** with `Retry-After`. A
malformed address or a short password is answered before anything is counted.
The [bot check](BOT-PROTECTION.md) protects it as the `register` form. A
sign-up for an address that already has an account is answered `email_taken`
(**409**), as on the Users page.

**API.**

| Method | Path | Notes |
|---|---|---|
| GET | `/api/capabilities` | `registration: {open}`: whether the sign-in page offers sign-up at this address. |
| POST | `/api/auth/register` | `{email, password, display_name?, locale?, captcha…}` → `{status, email}`, `status` one of `verify_email`, `pending_approval`, `active`. **400**/**409** `{error, message, field}` for the address or the password, **403** `registration_closed`, **429**. |
| POST | `/api/auth/register/verify` | `{token, password}` (the link's `#verify=` fragment and the password chosen at the sign-up) → `{status}`: `pending_approval` or `active`. **400** `verify_invalid` for a malformed, forged, expired or spent link, `password_required`. **403** `password_wrong`. **429** `rate_limited`. |
| GET | `/api/admin/new-accounts` | `{registration: {enabled, approval, verify_email}, mail_ready, password_login, multi_tenant, role, groups, access, folder, quota_bytes, role_quotas, summary}`. `role` is `""` (Standard user), `viewer` or `custom:<id>`; `access` rows are `{storage_id, path, level}` (`path` `""` is the whole storage); `folder` is the own folder, `{storage_id, parent}`, or `null` when it is off; `quota_bytes` is the storage quota every new account starts with (`0` unlimited) and `role_quotas` the roles with their own, `[{role, quota_bytes}]`, `role` one of `admin`, `user`, `viewer`, `custom:<id>`; `summary` is what a new account starts with now (its `folder` with the storage's name, its `quota` as `{bytes, roles: [{role, bytes}]}` with the roles by name) and `warn`. The platform's administrators only. |
| PUT | `/api/admin/new-accounts` | The same fields; a part left out keeps what is stored, `"folder": null` switches the own folder off and `"role_quotas": []` takes the roles' own quotas away. **400** `{error, field, index?, code, message}`, `field` one of `role`, `groups`, `access`, `folder`, `quota`, `role_quotas` (`index` for `groups`, `access` and `role_quotas`), `code` one of `unknown_role`, `unknown_group`, `admin_group`, `directory_group`, `unknown_storage`, `rbac_off`, `bad_level`, `bad_path`, `bad_quota` (a negative size), `duplicate_role` (a role listed twice). |
| GET | `/api/admin/users/starting-quota?role=` | `{role, quota_bytes}`: the quota the setting gives an account that starts with `role` (`admin`, `user`, `viewer`, `custom:<id>`; empty is `user`), what the **Add user** form fills in. **400** for a role of another shape. Needs `admin.users`. |
| GET | `/api/files/capabilities` | `home_folder`: the signed-in person's own folder as `<storage>://<path>`; absent when there is none. `home_folders`: the other people's own folders the caller can see, `<storage>://<path>` -> the owner's name; absent when there are none. |
| GET | `/api/admin/auth-providers` | carries the same `summary` as `new_accounts`. |

The switches, the role and the storage quota for every new account are also
seeded from the environment and `config.yaml` on the first start
([CONFIGURATION.md](CONFIGURATION.md#new-accounts-and-open-registration)); the
groups, the access and a role's own quota name rows the panel makes, so they
are set on the page or the API only. The audit has `auth.signup`, `auth.signup_confirmed`,
`auth.home_folder` and `auth.home_folder_failed`.

### API tokens: verbs on every surface

A request authenticated by an API token is limited by the token's **verbs** as
well as by the account's grants, on every surface a token can use:
`/api/files`, `/api/shares`, `/api/notifications`, `/api/me`, `/api/ai` (REST
and MCP), WebDAV, SFTP, FTPS, and the S3 access keys and NFS exports minted
from a token (they inherit its verbs).

| Verb | Needed for |
|------|------------|
| `read` | every request on these surfaces - listing, downloading, searching |
| `write` | creating, changing, moving and renaming; public links and item permissions; uploads, archives, versions, restoring from the trash; team tags; app actions that need edit rights; **changing the account itself** - `PATCH /api/auth/profile`, `POST /api/auth/password` and `POST /api/auth/totp/enroll`, `…/verify`, `…/disable`. Without it the document editor opens read-only. |
| `delete` | deleting (to the trash), discarding a draft, dropping versions or trash entries |

Without `write` a token keeps what a **viewer** keeps: its preferences, stars,
recently opened, personal tags and notifications. Comments are a permission of
their own, with a level ([below](#permissions-with-a-level-comments)). It can read its own
account (`GET /api/auth/me`) but not change its profile, its password or its
two-factor setup - a token that may only read must not be able to take the
account over. A refused request answers
`403 {"error":"token missing scope: <verb>"}`. A browser session is judged by
the account alone, as before. A token's list is exactly what it grants - an
empty list grants nothing; tokens from before v0.43.0 carry the explicit full
list. The desktop app's token carries `write` for every account - a **viewer's**
too (`read,write`, never `delete`) - so its account dialog saves the profile,
the password and two-factor as the web app does. `write` opens no file change
for a viewer: the viewer role still refuses every write, link and grant, with
the role's answer rather than the token's. A viewer's own API keys stay `read`.

On each surface:

| Surface | How the verbs apply |
|---|---|
| `/api/files`, `/api/shares`, `/api/notifications`, `/api/me` (the explorer, `filex client`, an embed's proxy) | every route asks `read`; the routes that change files add `write`, those that remove files add `delete`. Two routes decide by the request: the manager's `?action=` (`delete` asks `delete`, `allowed` - the question the explorer asks before it offers an action - asks `read`, every other action `write`) and the operations queue's job kind |
| `/api/ai` REST and MCP | each route and each `file_*` tool asks the verb of its REST twin; `tools/list` leaves out the tools the token cannot use ([MCP.md](MCP.md#mcp-endpoint-apiaimcp)) |
| `/api/files/assistant` (the explorer's AI assistant, a person's own key only) | its routes ask `read` - a conversation is the person's own, like their preferences, and a key limited to a folder has only those used inside it - and the assistant is offered only the tools the key's verbs allow, each asking the verb of its REST twin as an agent's call does: a read-only key's assistant reads and changes nothing ([AI-ASSISTANT.md](AI-ASSISTANT.md#what-the-assistant-can-do)) |
| WebDAV, SFTP, FTPS (a token as the password) | `read` to list and download, `write` to create, change, rename and move, `delete` to remove |
| S3 access keys and NFS exports **minted from a token** | carry that token's verbs the same way; one minted from a browser session carries every verb, as before |

### Permissions with a level: comments

Beside its verbs, a token holds some permissions at a **level**. The first is
**`comments`**:

| Level | In the token's list | Allows |
|---|---|---|
| `read` | nothing (the default) | reading a file's or a folder's comments |
| `rw` (read and write) | `comments:rw` | also adding a comment and deleting one (one's own; an administrator any on the tenant's files) |

The same rule on every door: `POST` / `DELETE /api/files/comments`,
`POST /api/ai/comments` and `POST /api/ai/comments/{id}/delete`, and the MCP
tools `file_comment_add` / `file_comment_delete` ask `comments:rw`; reading
(`GET /api/files/comments`, `GET /api/ai/comments`, `file_comments`) asks
`read`. One handler asks it for all of them (`handlers/comments.go`, through
`auth.CommentsWrite`), and `tools/list` does not offer the two tools to a token
without it. A token without it gets
`403 {"error":"token missing scope: comments:write"}`.

⚠ **`write` does not include it** (since 0.53). Until then
`/api/files/comments` let any token add and delete (it asked `read`), while
`/api/ai` and MCP asked `write`: one token could comment through one door and
not through its twin. Now a token that should comment says so, whatever its
verbs - a `read,comments:rw` token comments and changes no file, a
`read,write,delete` token changes files and does not comment.

**Every token reads comments unless it says otherwise.** A token whose list
does not name `comments` holds it at `read`: every API key and agent token
minted before 0.53 - no migration rewrites their lists, the default is what an
unnamed permission holds - and every new one minted without choosing.

**The one exception is the desktop app's own token** (the maintainer's
decision): the desktop is the person's own app, like their browser, so a
pairing is minted with `comments:rw`, for every role, and migration `00091`
gave the pairings made before 0.53 the same level (`source = 'desktop'`
tokens; a list that already names a level is left as it is). The account's own
`comments.write` still decides, as in the browser. To let any other token
comment:

- **mint it with it** - `comments:rw` in `scopes`
  (`POST /api/tokens`, `POST /api/admin/ai-tokens`), or **Comments → Read and
  write** on the API keys screens (Admin → API / MCP, and the API keys panel of
  the explorer and the desktop app);
- **an app connected with Allow asks for it** - `comments` in the `scope` it
  sends ([INTEGRATION.md](INTEGRATION.md#4h-connecting-an-app-with-allow));
  nothing else hands an app's key more than `read`;
- **or raise an existing one** - `PATCH /api/tokens/{id}` or
  `PATCH /api/admin/ai-tokens/{id}` with `{"permissions": {"comments": "rw"}}`
  (`"read"` takes it back), **Edit** on Admin → API / MCP, or the token's
  **Actions → Comments: allow writing** on the API keys panel. Only the levels
  change; the verbs and the `root:` stay as they were.

`comments:write` is read as `comments:rw` when a token is minted; the stored
form is `rw`, and a level that is the default is not written at all. Every
token list answers each token's levels in `permissions`
(`{"comments": "read"}`). A token caller cannot give a token a level above its
own - minting one or raising one, its own included (`403`,
`reason: "token_ceiling"`).

The **account** still decides too: adding a comment needs the account's
`comments.write` permission ([PERMISSIONS.md](PERMISSIONS.md)), whatever the
token holds. That role permission is the roles' side of the same thing - a role
without it reads comments, a role with it reads and writes - and it is not
changed: the built-in User and Viewer roles keep allowing it, as they did. A
browser session is judged by the account alone.

⚠ **Integrations that comment through a token** - an embed's proxy token, an
agent - need `comments:rw` after the upgrade to 0.53, or their people's
comments answer `403`.

#### Every permission added from now on (the rule)

A permission with a level is declared in `backend/internal/tokenperm`, and its
declaration says what every token that does not name it holds - its
**`DefaultLevel`**:

- **`read`** - every permission. Existing tokens get it the moment the version
  that adds it starts, with no migration, and so does a new token whose minter
  did not choose.
- **none** - only a **super-administrator kind** of permission (administering
  the server, tenants, system settings), marked `Superadmin`. It is never
  handed to a token that did not ask for it.

A shipped default never changes: a token that never named the permission would
change with it, without a word. `tokenperm_test.go` fails for a permission
added without a `DefaultLevel`, for a default that breaks the rule, and for a
shipped default that changed; [CONTRIBUTING.md → Adding a
permission](CONTRIBUTING.md#adding-a-permission) says what to do.

A kind of token that should hold more than the default is given it where it
is minted, with the reason written there - never by changing the default. The
desktop pairing's `comments:rw` is the one such case today
(`handlers.desktopScopes`, and migration `00091` for the pairings made
before).

Role permissions ([PERMISSIONS.md](PERMISSIONS.md)) are single actions -
allowed or not, no level - and a new one follows the role catalogue's own
upgrade rule there: it is handed to a saved role only when it is carved out of
one the role already allows, and the administration permissions (`admin.*`)
never.

### Public links need edit rights on every surface

A public link - a download link or a file-drop link - hands the item to people
who have no account, so it needs **editor** on the item, and the account's
`share.links` permission (`share.upload_links` for a file drop), whichever door
makes it: the explorer (`POST /api/files/share`), `POST /api/ai/share`, or the
MCP `file_share` tool - and a token making it needs `write`. A download link
also needs `files.download` on the item: a link cannot hand out what its
creator may not download. filex's own folders (the trash, open-with copies)
are never linked, and neither is a whole storage
([below](#a-whole-storage-for-people-and-groups)).

The link keeps needing them: it answers only while its creator still holds
that permission at the editor level on the item, and answers `404` from the
moment they do not - revoking a person's grant on a folder closes the links
they made in it, and giving it back opens them again. Links an app opened, and
links whose creator's account was deleted, are not affected
([PERMISSIONS.md → Public links follow their creator](PERMISSIONS.md#public-links-follow-their-creator)).

### Every file in a folder answers the download rule

`files.download` is asked of each file on its own path, not only of the
folder that was picked. A rule that refuses it on one file or one subfolder
(a custom role's part for some folders, [PERMISSIONS.md](PERMISSIONS.md#custom-roles))
applies to archives and folder downloads as well:

- a folder archive - the selection download (`POST /api/files/archive/download`
  and its `/z/` link), Compress (`archive/create`), `archive/add`, the agent
  zip (`POST /api/ai/zip`, MCP `file_zip`) and a folder link's ZIP - leaves
  that file out and packs the rest. A `/z/` link asks again, as the account
  that made it, when it is opened;
- a folder link serves, lists and packs only the files its creator may
  download;
- a link an app opens hands over only what the person its job runs for may
  download, and an app page's copies are withheld once its creator may no
  longer download the page's document (the page itself stays).

The rule is about the file's bytes, not one spelling of its path: a copy, a
move, a rename, an extraction or an app's result that would put a file the
account may not download where it could download it is refused, on every
door (the explorer, the agent API, WebDAV, SFTP, FTPS, NFS and S3). The same
operation inside the refused area, or by an account whose `files.download`
is the same everywhere, works as before. The document editor opens such a
file without its own Download as.

### Administration and plugins need a session

Some acts are a signed-in administrator's only. An API token - even an
administrator's own admin-scoped one - gets `403 {"error":"session_required",
"message": …}` on every door that reaches them (`/api/admin`, `/api/ai/admin`
and the `admin_*` MCP tools alike):

- creating an administrator, promoting an account to administrator, changing
  an administrator's role, setting or resetting an administrator's password,
  and switching an administrator's account on or off (the token's own account
  included);
- suspending or resuming a tenant, and deleting one together with its accounts
  ([MULTI-TENANCY.md → Tenant lifecycle](MULTI-TENANCY.md#11-tenant-lifecycle));
- allowing an admin-area permission (`admin.*`) - as a person's exception, in
  a custom role, or in a built-in role
  ([PERMISSIONS.md](PERMISSIONS.md#handing-out-administration-takes-a-session));
- installing, upgrading, going back, switching, removing and re-permissioning
  an app or a storage plugin, and approving or rejecting an install request -
  the refusal names `request_endpoint`, where a token leaves a request
  instead ([APP-PLUGINS.md → Install requests](APP-PLUGINS.md#install-requests)).
- changing who may encrypt - a tenant's policy, the operator's ceiling for a
  tenant, answering an encryption request, and the `e2e.policy` setting by
  whichever door reaches it
  ([E2E-ENCRYPTION.md → Who may encrypt](E2E-ENCRYPTION.md#who-may-encrypt)).

An administrator signed in to the admin panel does all of them as before.
Managing accounts that are not administrators, taking a permission away, and
reading plugins stay open to an admin-scoped token.

### Grants follow a rename, a move and a delete

A grant names a path. When filex renames an item or moves it inside its
storage, the grants on the item and on everything below it, a person's and a
group's alike, are rewritten to the new path in the same step, whichever door
did it: the explorer, the operations queue, WebDAV, SFTP, FTPS, NFS or the
AI/MCP tools (since 0.64). So:

- the people and groups a folder was given to keep it under its new name and
  in its new place, at the same level;
- a new folder made under the old name starts with none of the grants of the
  folder that left (before 0.64 it took them over; see the CHANGELOG's
  Security entry);
- what a grant on a folder gives to the things inside it stays with that
  folder: an item moved out of it leaves that access behind, and an item moved
  into it gains it;
- where a person or a group already had a grant on the path the item lands
  on, the grant the item brings replaces it, and the replaced one is written to
  the audit log (`grants.delete` or `group_grant.delete`, reason
  `replaced_by_moved_grant`).

Public links, stars, tags, comments and versions follow a rename or a move as
they always have: they belong to the item itself, not to its path.

**An item moved to another storage takes no access with it.** Such a move is a
copy followed by deleting the source, and the grants on the source and below
it are deleted with it, each written to the audit log with where the item went
(reason `moved_to_another_storage`). On the destination the item has only what
that storage gives; grant it again there. Whoever moved it need not be allowed
to give access on that storage, so filex does not do it for them. The source's
public links, comments, stars and versions do not travel either.

**Deleted into the trash, an item takes its grants into the trash** (since
0.64). Its grants, and those on everything in it, a person's and a group's, go
with it to its place in the trash, whichever door deleted it (the explorer,
the operations queue, WebDAV, SFTP, FTPS, NFS, the S3 gateway, the AI/MCP
tools, the virus scan's quarantine). From that moment nobody reaches anything
at the old path through them: a new item made under the same name starts with
none of them. In the trash they still count for the item itself, at the path
they were given on: a person who was given the folder sees it, and what was in
it, in their trash, and may restore it if they could edit it. A grant given at
the old path after the delete is about what stands there now and does not
reach the trash entry.

- **A restore brings them back** to where the item lands. filex restores an
  item to the path it came from and refuses a restore when something stands
  there; were it to land elsewhere, the grants would go there.
- **An item restored on its own out of a folder still in the trash** (the
  trash lists what was in a deleted folder as entries of their own) comes back
  reaching who it reached: each person or group the folder was given to is
  given the item itself, at the folder's level. The folder keeps its grants
  for its own restore. Nothing else made at the folder's old path gets them.
- **A purge takes them**: purging the entry, **Empty trash** and the retention
  run remove them, each written to the audit log (`grants.delete` or
  `group_grant.delete`, reason `purged`, with the path it was given on).
- **They are shown where the item came from.** **Admin → Folder access**, a
  group's page and the agent tool `admin_grants_list` list a grant on
  something in the trash at the path the item came from, marked **In the
  trash**, with **Open in the trash**: the admin's **Trash** page showing that
  one entry (**Show all** goes back to the whole trash). The API says so with
  `in_trash: true` and `trash_entry_id` (absent when the trash lists no entry
  for it any more). The item's place in the trash
  (`.filex-trash/<time>-<random>__<name>…`) is filex's own and is shown
  nowhere: not on these pages, not in the audit log (a purged grant's row has
  `path` = where the item came from, with `in_trash` and `trash_entry_id`),
  and not in **Shared with me**, where a person given only something in the
  trash finds nothing (it is in their trash). One rule shows it everywhere
  (`trash.GrantPlaces`, since 0.64; before, Folder access listed the trash
  path).
- **Such a grant can only be revoked.** Revoking it removes it for good: a
  restore does not bring it back (the confirmation says so). Giving access on
  something in the trash, or changing the level of a grant there, is refused
  with `409` `{"code": "in_trash"}`, on every door (the access panel's API,
  the admin's and a group's level change, the agent tools): restore the item,
  then change its access.

⚠ **Upgrading from 0.63 or older.** Those versions left a trashed item's
grants on the path it came from. The first start of 0.64 carries them into the
trash once: each entry, oldest first, takes the grants at its path and below
that were given before it was deleted, so a later restore or purge treats it
like any other. A grant given at that path after the delete belongs to what was
made there since, and stays. ⚠ A folder made at the path of an item that was
in the trash at the upgrade was reached through the old item's grants until
then; from the upgrade on it is not. If people relied on that, give them the
new folder on **Admin → Folder access**. Why a one-time move and not a reading
that tells old entries from new ones at every restore and purge: the old shape
is the very hole this closes (the grants reach whatever is made at the path),
and it would stay open for every old entry until the retention run purged it;
the creation time of the grant and of the delete says whose a grant is, once,
and after that there is only one shape to get right.

**Deleted for good, an item takes its grants with it** (since 0.64). A delete
that does not go through the trash (on a storage that keeps none, a protocol
client's delete for good, an agent's, or a delete of an item filex finds
already gone) removes the grants on the item's path and below it, each written
to the audit log (`grants.delete` or `group_grant.delete`, reason `purged`). A
new item made there afterwards starts with none of them. What is in the trash
from under that path keeps its own, in the trash.

**Changes made outside filex** are not a rename, a move or a delete to filex.
An item renamed or deleted on the disk or by another program is, at the next
scan, one item gone and perhaps another one new, and the grants stay on the
old path. ⚠ **A new item later made at an item's old path, after it was renamed
or deleted outside filex, gets the old grants.** After changing a storage
outside filex, review its grants on **Admin → Folder access**: grant the new
names, and remove the grants on paths that are no longer there. filex does not
remove them itself: a storage that could not be reached for a while, or a disk
that was not mounted, looks the same to a scan, and removing the grants then
would take everyone's access away for good.

#### Known limits

- **An item filex has no catalogue row for.** A delete into the trash takes
  the grants along with the item's row. An item filex has never listed (on a
  storage it has not scanned since the item was made outside it) has no row
  to move: it goes into the trash with no trash entry, and its grants stay on
  its path, as after a change made outside filex. A new item made there gets
  them: review the grants on **Admin → Folder access** after such a delete.
- **Going back to 0.63 or older after 0.64.** Those versions do not know
  grants in the trash. Their **Admin → Folder access** lists them by their
  trash path; their restore leaves them in the trash, so a restored item comes
  back without the access it had (give it again); their purge leaves them
  behind, reaching nothing (0.64 lists such a grant as **In the trash** with
  no entry to open: revoke it); and only an administrator sees the entry in
  their trash. An item they delete into the trash leaves its grants on its
  path, the hole 0.64 closes, and upgrading again does not carry those: the
  upgrade's carry runs once. Do not go back; if you did, review the grants
  after upgrading again.

## A whole storage for people and groups

To give a person or a group an entire storage, open **Admin → Storages →**
the storage → **Access**, pick them and a level, and they are in: every file
and folder of the storage, however deep, with no folder grant of its own. The
explorer offers the same on a storage row of its top level to whoever may
manage it - an administrator, or a person given the storage as **owner**:
right-click the storage → **Access…** opens the access dialog on the storage
itself. The storage list says each caller's level at every root
(`storage_info[].perm` on the manager's listings), which is how the explorer
knows.

![Admin → Storages → a storage → Access: two people and a group given the whole storage, each level changed in its row, and Revoke all access](https://filex.sh/shots/storageaccess/storage-access-1440.c3a292fe253f.png)

![The explorer's storage list: Access… on a storage row's menu](https://filex.sh/shots/storageaccess/storage-row-access-1440.4443aa1cce29.png)

Under the hood it is an ordinary grant on the storage's **root** - the path
`<storage>://`, stored with an empty path prefix - so nothing else knows it is
special:

- **Every surface agrees.** The web interface, the desktop app, WebDAV, SFTP,
  FTPS, NFS, the S3-compatible API and an AI agent all ask the same resolver
  (`internal/acl`), and a grant on the root covers every path in the storage.
  The storage appears in the person's storage list, on a mounted drive and at
  `/` of an SFTP session.
- **The higher level counts.** Where a storage-wide grant and a folder grant
  both cover a path, the higher of the two applies. A folder grant can raise
  access inside a storage-wide one; nothing narrows it - there is no deny. To
  give someone less than the whole storage, give them folders instead.
- **The account's role is still the ceiling.** A viewer account given a
  storage as editor reads it and changes nothing; the panel offers a viewer
  account the viewer level only, and the server refuses more (`400`).
- **Revoking leaves folder grants alone.** Revoking a storage-wide
  assignment deletes that one row. **Revoke all access** deletes every
  storage-wide assignment of the storage, one row at a time; a folder grant of
  the same person is another row, and it stays and still answers. Folder grants
  are listed under **Folder access**, where the storage-wide ones read
  **Whole storage**.
- **Per-item access control must be on.** With it off everyone opens the
  storage by their role, so a grant would change nothing and the server
  refuses one (`409`). The Access section says so and offers **Turn on
  per-item access** in place. Turning it on hides the storage from every
  non-administrator who holds no grant in it, so the dialog first asks who
  keeps access, then turns it on and gives them the storage in the same press.
  Assignments made before it was turned off apply again.

![Turn on per-item access: what turning it on does, and the person chosen to keep access before anything changes](https://filex.sh/shots/storageaccess/storage-access-turn-on-1440.ce2ac42b892b.png)

**No public link to a whole storage.** A link would hand everything in the
storage to whoever holds the address, so the access dialog on a storage offers
people and groups only - no link switch, no file request - and every door that
makes a link refuses the storage root: the share door (`POST
/api/files/share`, `404`, a storage root is not a file or folder it can name),
the invitation's link for an address with no account (`POST
/api/files/permissions/invite`, `400 root_link`), and the agent's (`POST
/api/ai/share` answers `400`, the MCP `file_share` tool the same refusal). A
folder inside the storage is shared as any folder is.

![The access dialog on a storage: the people and groups given it, no link switch and no file request](https://filex.sh/shots/storageaccess/storage-root-dialog-1440.82451b79ed68.png)

From the API, an assignment is a grant at the root:

```bash
# give a person the whole storage "team" (a group: "group_id" instead)
curl -X POST "$FILEX/api/files/permissions" -H "Authorization: Bearer $TOKEN" \
  -d '{"path": "team://", "user_id": 12, "level": "editor"}'
# the storage-wide assignments are the root's own ("direct") grants
curl "$FILEX/api/files/permissions?path=team://" -H "Authorization: Bearer $TOKEN"
```

![Admin → Folder access: a grant on a whole storage reads Whole storage, beside a folder grant](https://filex.sh/shots/storageaccess/folder-access-whole-1440.3b8978f2607f.png)

## Endpoints - permissions panel (`/api/files/permissions`)

Mounted in the authenticated group. Every write requires the caller to be admin
**or** hold `owner` on the target path.

| Method | Path | Body / query | Notes |
|--------|------|--------------|-------|
| GET | `/api/files/permissions?path=<adapter>://<rel>` | - | `{direct[], inherited[], storage_rbac, effective}`; each grant carries `kind`: `user` or `group`. Owner/admin only. |
| POST | `/api/files/permissions` | `{path, user_id \| group_id, level}` | Upsert a grant, to a person or to a group; `path: "<storage>://"` gives the whole storage ([above](#a-whole-storage-for-people-and-groups)). 409 if storage RBAC off; 400 if granting a viewer account >viewer (a group takes any level; each member's account still caps it). Whether the grant is a folder's (`is_dir`) is read from the item in the catalogue - a path it has not seen counts as a folder; an `is_dir` in the body is not read (since 0.54). |
| PATCH | `/api/files/permissions/{id}` | `{level}` | Change a person's grant's level. |
| DELETE | `/api/files/permissions/{id}` | - | Revoke a person's grant. |
| PATCH | `/api/files/permissions/groups/{id}` | `{level}` | Change a group's grant's level (a `kind: "group"` row; its own id space). |
| DELETE | `/api/files/permissions/groups/{id}` | - | Revoke a group's grant. |
| GET | `/api/files/permissions/resolve?email=` | - | `{found, user?}` - existing account or not. |
| GET | `/api/files/permissions/users?q=` | - | `{users[]}` autocomplete of existing accounts. |
| GET | `/api/files/permissions/groups?q=` | - | `{groups[]}` - up to 10 groups, matched by name, that the caller could grant to. |
| POST | `/api/files/permissions/invite` | `{path, email, level, create_user?, role?}` | Existing user → grant; admin+`create_user` → new account+grant (temp password); else public share link - asked like every link (edit rights, `share.links`, never an encrypted folder), and never for a storage root (`400 root_link`). `{mode, url?, temp_password?, emailed}`. Mail sent only when SMTP is verified, else the link/password is returned for on-screen display. |
| POST | `/api/files/permissions/share-mail` | `{share \| share_id, email \| emails[], locale?}` | E-mail a public link the caller manages; the server writes the message from the link and never mails its PIN. At most 20 addresses per send, 100 an hour per account. [SHARING.md → Emailing a link](SHARING.md#emailing-a-link). |
| GET | `/api/files/permissions/share-message?share=<token>&lang=` | - | The same message, `{subject, body, pin_withheld}`, without sending it (the OS share sheet). |

## Endpoint - "shared with me" (`/api/files/manager/shared-with-me`)

The permissions panel answers "who can see *this* folder". The reverse question -
"what has been shared with *me*" - has its own endpoint, and it is what the
explorer's navigation panel lists under **Shared with me**.

| Method | Path | Query | Notes |
|--------|------|-------|-------|
| GET | `/api/files/manager/shared-with-me` | `limit` (100, max 500), `offset` | `{files[], storages[], total, limit, offset}`. Any authenticated caller; no admin or owner requirement - you are asking about your own grants. |

Three rules decide what is in it:

- **Grants only.** A storage with RBAC **off** is reached by every authenticated
  account through their role, so a grant row there is inert and its files are
  the caller's own, not "shared with them". Only RBAC-enabled storages are
  consulted.
- **The item, not its contents.** A grant on a folder lists the folder.
- **A whole-storage grant is a drive, not an item.** It has no name to render,
  so it is reported in `storages[]` - the shared drives the UI marks in its
  storage list - instead of as a file row.

Tenant scope is applied explicitly here, not inherited: `tenantstore` wraps only
the storage/user *listing* methods, so a per-grant read like this one has to gate
itself or it hands one tenant the paths of another's shared folders.

So is a folder confinement (a `root:` token, `X-Filex-Root`): the rows are the
grants inside the root, and `storages[]` names only the root's own storage, and
only when one of the caller's grants there lies inside the root or covers it (a
whole-storage grant, or one on a folder above the root).

## Endpoints - self-service tokens (`/api/tokens`)

Any authenticated user (incl. non-admin) mints tokens **bound to themselves**,
capped server-side:

| Method | Path | Notes |
|--------|------|-------|
| GET | `/api/tokens` | The caller's own tokens (no secrets). |
| POST | `/api/tokens` | `{label, scopes, expires_in_days?, for_device?}`. Always minted as `kind: "user"`. Verb-scope ceiling: viewer→`read`/`mcp` only; user→`read,write,delete,mcp`; **never `admin`**. At least one verb is required - an empty list is refused with `400 scopes_required` (the rule every token door shares; an empty list grants nothing). A `root:<adapter>://<rel>` scope must be ⊆ the caller's own grants. `comments:rw` lets the token comment ([above](#permissions-with-a-level-comments)). `for_device: true`, from a phone's or computer's own key, says the app makes this key for itself (a folder it keeps in step): signing the devices out with a password change ends it too ([BACKEND.md](BACKEND.md#patch-apiauthprofile-)). From any other caller it is ignored. Plaintext returned once. |
| PATCH | `/api/tokens/{id}` | Ownership-checked; label / usernames, and the levels of the token's permissions - `{"permissions": {"comments": "rw"}}` ([above](#permissions-with-a-level-comments)); the verbs and the `root:` never change. `kind` is admin-only. |
| DELETE | `/api/tokens/{id}` | Ownership-checked. The key of a phone or a computer (**Devices → Disconnect**) takes the keys that app made with `for_device` with it. |

⚠⚠ **Since v0.43.0 the calling credential is a second ceiling.** When the
caller is a token, whatever it mints here - a token, an S3 access key, an SSH
key or an NFS export - must hold a subset of that token's verbs, no permission
at a level above its own (since 0.53, `comments`), a confinement
root inside its `root:`, and an expiry no later than its own; a narrow caller
cannot borrow a wider parent token either. An [uploader](UPLOADERS.md)'s key is
held to the same rule: a token that expires makes none, and a confined token
reaches only the uploaders inside its root. Otherwise: **`403`,
`reason: "token_ceiling"`**, naming what was too wide. Browser sessions are
unaffected, and credentials that already exist are untouched.

⚠ **This surface - and the other self-service credential surfaces,
`/api/auth/s3-keys`, `/api/auth/ssh-keys`, `/api/auth/nfs-exports`, and reading
a share link's PIN back (`GET /api/shares/{id}/pin`) - answer 403 to an `app`
token** (`reason: "app_token"`, from one shared middleware,
`handlers.RequirePersonalCaller`). A token acts AS its owner, so a shared
integration token - the one a host app's proxy injects in front of many
visitors - would otherwise let any of them list and revoke the credential that
embed runs on, or mint a new S3 key bound to its owner. Cookie/OIDC sessions
and `user` tokens are unaffected. See [MCP.md → Token kinds](MCP.md#token-kinds---user-vs-app);
the escape hatch for a personal token that migration `00030` defaulted to `app`
is `PATCH /api/admin/ai-tokens/{id}` `{"kind":"user"}`.

⚠ Kind is a **different axis from role and from confinement**. It does not widen
or narrow what a caller may do - every check on this page still applies - it only
decides whether the surfaces that belong to one identity are drawn at all.

## Endpoints - admin (`/api/admin`)

| Method | Path | Notes |
|--------|------|-------|
| GET | `/api/admin/grants` | Global overview - the **Folder access** page: every grant enriched with `storage_name`, `user_email` and `user_name` (the person as every screen names them). Admin, or a delegated administrator holding `admin.grants`. |
| DELETE | `/api/admin/grants/{id}` | Admin override revoke (admin or `admin.grants`). |
| DELETE | `/api/admin/grants/groups/{id}` | The same for a group's grant ([GROUPS.md](GROUPS.md#folder-access)). A group's grants are numbered apart from people's, so the rows of `GET /api/admin/grants` carry `kind: "user" \| "group"` and each kind is revoked by its own route. |
| POST | `/api/admin/settings/smtp-test` | Admin only. `{to?}` → `{ok, error?, sent?}`. Verifies the SMTP config (auth handshake) and, with `to`, sends a real test mail. A new `smtp.host`, or `smtp.tls` changed from `tls`/`starttls` to `none` or to empty, saved without `smtp.password` (or with `***`) is refused with **400** `SECRET_NEEDED`, so the test never sends the saved password to a new host or over a connection less protected than the one it was saved for. SMTP config lives in the `smtp.*` settings keys (`host/port/tls/from/username/password`). |

`storages.rbac_enabled` is set via the normal storage create/update payloads
(`POST/PATCH /api/admin/storages`, field `rbac_enabled`).

## MCP admin tools

Exposed on `/api/ai/mcp` for an API token carrying the `admin` scope (alongside
the other `admin_*` tools - [MCP.md → Tool set](MCP.md#tool-set)):

| Tool | Input | Effect |
|------|-------|--------|
| `admin_grants_list` | - | List every grant (who/where/level), each row with `kind`: `user` or `group`. A row with `in_trash: true` is on something in the trash: its path is where the item came from, `trash_entry_id` the trash entry; it can only be revoked ([Grants follow a rename, a move and a delete](#grants-follow-a-rename-a-move-and-a-delete)). |
| `admin_grant_set` | `{body:{path, user_id \| group_id, level}}` | Grant/upsert, to a person or to a group. Storage must have RBAC on; viewer accounts capped to viewer. |
| `admin_grant_revoke` | `{id}` | Revoke a person's grant (a `kind: "user"` row) by id. |
| `admin_group_grant_revoke` | `{id}` | Revoke a group's grant (a `kind: "group"` row) by id. The two kinds are numbered apart: the same id can name a person's grant and a group's. |

The AI file surface (`file_*` tools + `/api/ai/files|read|upload|...`) is already
gated by the bound user's grants + role ceiling via `aiOps` - a confined,
non-admin token only sees/mutates what its user was granted.

An item's **owner** manages its grants from the AI surface too (since 0.50):
`file_permissions`, `file_permission_users`, `file_permission_set` and
`file_permission_revoke`, with their REST twins under `/api/ai/permissions`.
They run the handlers of `/api/files/permissions` above, so the rules are these
ones - owner level on the item, the account's `share.users`, a viewer account
capped to viewer ([MCP.md](MCP.md#the-bell-stars-comments-permissions)).

## Tests

`backend/internal/acl/acl_test.go` (resolution: Effective/CanSee/ceiling/prefix),
`backend/internal/api/handlers/tokens_self_test.go` (scope-ceiling / escalation),
`backend/internal/api/handlers/token_comments_test.go` (the `comments`
permission on every door, the default, the key screens' level),
`backend/internal/tokenperm/tokenperm_test.go` (every permission states its
default; the guard),
`backend/internal/api/handlers/grants_test.go` (end-to-end: owner grant, viewer
ceiling, owner-only panel, self-token limits, admin overview, non-admin 403),
`backend/internal/acl/acl_storage_root_test.go` and
`backend/internal/api/handlers/grants_storage_root_test.go` (a whole storage:
the root grant's row, its reach, revoke keeps folder grants, RBAC off, the
ceiling, the tenant, a `root:` key, no public link),
`backend/internal/dav/dav_storage_root_test.go` and
`backend/internal/sftpsrv/storage_root_grant_test.go` (the same grant over
WebDAV and SFTP), and the browser run `e2e/tests/247-storage-level-access.spec.ts`.
