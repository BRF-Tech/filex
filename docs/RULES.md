# Rules and scheduled jobs

A rule does something with files by itself: when a file **arrives** in a folder, or
at a **time** you choose.

- A PDF that arrives in *Inbox* moves to *Accounting* and gets the team tag
  *invoice*.
- Every night at three, files in *Exports* older than 90 days go to the trash.
- When anything arrives in *From customers*, you get a notification.

Everybody makes their own, for the folders they can reach. Nothing has to be
installed, and no program has to run somewhere.

## Making a rule

**Account settings → Rules → New rule**, or right-click a folder → **Rules for this
folder**.

1. **The folder**, and whether the folders below it count too.
2. **When**: *when a file arrives*, or *at a time*: every hour, day or week, in the
   time zone the rule shows.
3. **Which files**, all optional: a name pattern (`*` stands for anything, `?` for one
   character; upper and lower case are one), extensions, a smallest and a largest
   size, and for a rule at a time, *not changed for this many days*. A file has to
   meet all of them.
4. **What to do**, one to three things in order: add tags, tell me, copy to a folder,
   move to a folder, put in the trash. After a move or the trash only *tell me* can
   follow.
5. **Preview.** You see how many files in the folder fit the rule now, how much they are
   together, and what would happen to each. It changes nothing. Saving is on the next screen.

![The preview of a rule: how many files fit now and what would happen to each](https://filex.sh/shots/rules/rules-preview-1440.b99967de2405.png)

A rule is about what comes **after** it was saved. What is in the folder already is
only touched by a rule at a time, when its time comes.

### What counts as arriving

A file that is new in the folder, whichever way it came: the web and desktop apps, sync,
WebDAV, SFTP, FTPS, NFS, S3, `filex mount`, a file request, the API, or a program that
wrote to the storage itself, which filex notices at its next scan. A file that was moved
into the folder arrives too, and so does everything in a folder that was moved in, when
the rule covers the folders below.

These are not arrivals: a file that is changed or renamed where it is (except when only
its new name fits the rule, as when a program writes `report.pdf.part` and renames it),
the first scan of a storage, and **whatever a rule did**. So two rules cannot send a file
back and forth, and a rule cannot follow another one.

A file is taken once it has stayed the same for half a minute. An upload that is still on
its way is waited for.

![Your own rules in the account settings: what each does, when it ran and whether it waits for approval](https://filex.sh/shots/rules/rules-list-1440.e17b313144b4.png)

## A rule has your permission, and no more

Each time it does something, a rule is judged as if you did it at that moment. If your
right to a folder was taken away an hour ago, the rule does not reach it either. When it
can go on for no file at all, it stops and says why:

| The rule stopped because | |
|---|---|
| your account is switched off or deleted | an administrator sees the rule on their page |
| you have no access to the folder any more | |
| the folder, or the one it copies or moves to, was deleted | a folder that was renamed or moved is still the same one |
| the folder was encrypted | |
| the destination came to lie inside the folder it watches | |
| more than 500 files came in an hour | what it had taken is finished; look at the rule, then switch it on |
| ten files failed one after the other | |

You are told, once. Switching the rule on again starts it from that moment.

Some reasons concern one file and leave the rule running. A file that is locked, or a
storage that does not answer, is tried again after 1, 5 and 30 minutes. A full quota, a
read-only storage or a missing right is not. **What it did** on the rule's page has a line
for every file with the reason, for 30 days.

## What you are told

A rule that has *tell me* among its actions sends you **one** notification for a pass: how
many files it dealt with, and how many it could not. One that has not is silent until
something goes wrong; then you get one notification with the first file and the reason.
Files that arrive one by one are told together when they come within a minute. The usual
notices about a file (*new file*, *moved*, *moved to the trash*) are not sent to you for
what your rule did. [Webhooks](NOTIFICATIONS.md) and the administrator's notification
history still have every one of them, and nobody else's notifications change.

## Rules that delete need an administrator

A rule that puts files in the trash does not run until an administrator approves it.
Until then it is *waiting for approval*.

- Administrators are notified. You are notified of the answer; a no comes with its
  reason.
- They approve exactly that rule. When its folder, time, conditions or actions change,
  it waits again. A new name does not matter.
- It waits however it was made or started: in the app, through the API, by an agent, or
  with **Run now**.
- A rule only ever uses the trash. On a storage that has none it does nothing, and it
  never deletes for good.

## Encrypted folders

An encrypted folder cannot be watched, nor be the place a rule copies or moves to: the
server cannot read what is in it, and would leave readable files there. A rule on a folder
with an encrypted folder somewhere below leaves the files in that one alone and says so.

## For administrators

**Admin → Files & storage → Rules** lists everybody's rules with the same details their
owners see: what they do, how often they ran, on how many files, and every file. The ones
that wait for you are counted at the top.

![Everybody's rules on the admin panel, the ones waiting for approval counted at the top](https://filex.sh/shots/rules/rules-admin-1440.8373ee2f8ce8.png)

You can

- **approve or reject** a rule that deletes. This needs you to be signed in: an API key
  cannot do it. You see how many files it fits now, how much they are together and which
  they are, worked out with its owner's permissions. A file you have no access to
  yourself is counted and not named;
- **switch off** any rule. Its owner is told, and cannot switch it on again: only an
  administrator can;
- **delete** a rule.

You cannot edit somebody else's rule, because it acts with their permission.

On an install with several [tenants](MULTI-TENANCY.md) a tenant's administrators see and
decide the rules of their own tenant. The platform operator sees all of them and can
switch off or delete any, and approves only those of the platform's own accounts.

**Admin → Settings → General → Rules** switches the whole feature off, at
once and for everybody (`rules.enabled`, seeded by
[`FILEX_RULES_ENABLED`](CONFIGURATION.md#rules)). Files that arrive while it is off are not
looked at later. In demo mode no rule runs.

The [audit log](ADMIN-PANEL.md#file-activity) has a line for every rule that is made,
changed, switched on or off, run by hand, approved, rejected or deleted, and for every one
that stopped by itself (`file_rule.*`). What a rule did to a file is in the file activity
under its owner's name, with the name of the rule.

### How it finds files

filex writes down what happens to files for the
[protection period](TRASH-VERSIONING.md), and rules read that record. When the protection
period is off, filex still writes it for a storage on which a rule waits for arrivals, and
only for that one. It is kept for a week. It does not make deleted files restorable.

Several servers on one database share the work: each file and each due time is taken by one
of them, and when a server stops halfway another carries on without doing a step twice.

A time that passed while the server was off comes once, when it is back. A time that the
clocks jump over or pass twice when summer time begins or ends comes once.

## Limits

| | |
|---|---|
| Rules per person | 50 |
| Actions per rule | 3 |
| Tags per action | 20 |
| Files per rule and hour | 500 |
| History | 30 days |

## API

With your session, or with an API key of the *user* kind that is not limited to a folder.
Changing rules needs `write`; a rule that deletes also needs `delete`.

| | |
|---|---|
| `GET /api/files/rules` | your rules: `{rules, allowed, limits}` |
| `POST /api/files/rules` | make one: `201 {rule}` |
| `POST /api/files/rules/preview` | the files a rule fits now: `{matches, total, size, capped}`, `size` being the bytes of all of them |
| `PUT /api/files/rules/{id}` | change one, with the `revision` you read: `{rule}`, or `409 CHANGED_MEANWHILE` |
| `DELETE /api/files/rules/{id}` | `204` |
| `POST /api/files/rules/{id}/enable` · `/pause` · `/run` | `{rule}`; `run` is for a rule at a time |
| `GET /api/files/rules/{id}/runs?before=` | what it did, 50 at a time: `{runs, next}` |

```json
{
  "name": "Old exports",
  "trigger": { "type": "schedule", "folder": "main://Exports", "subfolders": true,
               "every": "day", "at": "03:00", "time_zone": "Europe/Istanbul" },
  "conditions": { "extensions": ["csv", "zip"], "older_than_days": 90 },
  "actions": [{ "type": "trash" }]
}
```

- `trigger.type` is `arrive` or `schedule`; `every` is `hour`, `day` or `week` (with
  `weekday`, 1 for Monday to 7 for Sunday).
- `conditions` takes `name`, `extensions`, `min_size`, `max_size` (bytes) and
  `older_than_days`.
- `actions` are `{"type": "tag", "tags": [{"name", "kind": "personal" | "team"}]}`,
  `{"type": "notify"}`, `{"type": "copy" | "move", "folder": "main://Done"}` and
  `{"type": "trash"}`.
- A rule answers with its `status`: `on`, `off`, `paused` (with `paused.code` and a
  sentence), `awaiting_approval` or `rejected`.

An administrator's, under `/api/admin/rules`: `GET` lists `{rules, enabled, waiting}`;
`GET /{id}/runs`; `GET /{id}/preview`, the files a rule fits now as its owner sees them
(`hidden` of them are counted and not named, because the administrator may not see them);
`POST /{id}/pause`, `/resume`; `DELETE /{id}`; and, signed in only,
`POST /{id}/approve` and `/{id}/reject` with `{"revision", "note"}` (a rejection needs the
note).

For agents the same is under [`/api/ai/rules`](MCP.md#rules) and in six MCP tools. The
errors are in [API-ERRORS.md](API-ERRORS.md).
