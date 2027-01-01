# API errors

How filex answers when it says no, and how a client should show it.

## The envelope

A refusal is JSON with three fields:

```json
{ "error": "read_only", "message": "This storage is read-only.", "params": { "storage": "archive" } }
```

| Field | What it is | What to do with it |
|-------|------------|--------------------|
| `error` | A **code**: lower-case ASCII (`[a-z0-9_]`), stable across releases. | Branch on it. Never show it to a person. |
| `message` | The **sentence**, written by the server in the reader's language. | Show it as it is. Do not translate it or rebuild it from the code. |
| `params` | The values the sentence was filled with (a name, a limit), when it has any. | Optional; for a program that wants them. |

Some refusals carry more fields beside these (a lock's `plugin` and `until`, a
draft's `limit`, the queue's upper-case `code`): they stay for the clients that
read them.

**The sentence is the server's.** The file manager, the admin panel, the
desktop app, the command line (`filex client …` prints `message`) and an MCP
agent all show the same words for the same refusal. No client keeps a table of
codes or of the server's English to say it in its own words - those copies
drifted from the server and are gone since 0.54. A client uses its own words
only for a failure that never reached the server (the network) and for an
answer with no `message` (it says the status: "Not found", "Too many
requests").

### A browser gets a page

The addresses a browser navigates to for a file (`GET /api/files/manager` with
`action=download` or `action=preview`, and `GET /api/files/read`) answer a refusal with an
HTML page that carries the sentence, under the same status, when the request asks for
`text/html` and neither asks for `application/json` nor sends `X-Requested-With`. Every
other client gets the envelope.

### Which language

`message` is written in the first of:

1. the language of the account making the request (User settings → Preferences → Language);
2. the request's `Accept-Language`;
3. the instance default (`FILEX_DEFAULT_LOCALE`);
4. English.

A running language pack's language counts: its `server.*` keys translate the
sentences, and a key it lacks falls back to English, never to a raw code. A
right-to-left reader's client isolates the machine runs inside the sentence (a
path, a name) for the paragraph's direction; the words are not changed.

### Codes

The codes the server says with a catalogue sentence (`server.error.<code>` in
`backend/internal/srvtext/locales`):

| Code | When |
|------|------|
| `read_only` | A write to a storage marked read-only. (The manager's verbs answer 403, the app and public doors 409, as before.) |
| `quota_exceeded` | A write over the owner's quota (413 with `code: QUOTA_EXCEEDED`, 507 on the app doors). |
| `tenant_quota_exceeded` | A write that fits the owner's own quota but not their tenant's (the [tenant storage quota](QUOTAS.md), since 0.69): 413 with `code: TENANT_QUOTA_EXCEEDED`, 507 on the app doors and an upload ticket. A public drop link answers `quota_exceeded` instead, so the person uploading learns nothing about the owner's tenant. |
| `name_taken` | Something already has the name (a rename, a restore). |
| `rename_conflicts`, `rename_plan_changed`, `rename_nothing`, `rename_rule`, `rename_storages`, `rename_too_many`, `rename_undo_gone`, `rename_undo_blocked`, `rename_batch_off` | Why a [bulk rename](API.md#bulk-rename), or its undo, was not queued. Nothing was renamed. |
| `rename_other_item`, `rename_left_name`, `rename_left_names`, `rename_copy_left`, `rename_half_left`, `rename_half_left_names` | On a bulk rename's job: another item was at the path by then and was left alone; an item could not have its old name back and is called `{new}` now (several of them: `{names}` lists each old and new name; the code ends in `_more` when `{more}` others are not listed); an object store copied an item and could not delete the old one, so it is at both names; an object store stopped in the middle of a folder and the rest could not go back, so part of it is at `{new}` and the rest at `{name}`. |
| `name_not_allowed` | A new name no door accepts: empty or only spaces, holding `/`, `\`, NUL or another control character, or only dots and spaces with at least one dot (`.`, `..`, `. .`) ([File names](FILE-NAMES.md#the-names-filex-refuses)); 400, `code: NAME_NOT_ALLOWED`, `reason` (`empty`, `separator`, `nul`, `control`, `dots`; `host`: a Windows disk or an SMB share cannot hold it as given). |
| `name_too_long` | The storage cannot hold a name that long (a local disk: 255 bytes of UTF-8 in one name); 400, `code: NAME_TOO_LONG`. |
| `storage_too_large` | The storage itself will not take a file this large (an object store's own limit, a FAT32 disk's 4 GiB); 413, `code: STORAGE_TOO_LARGE`, on the explorer's writes, the agent API and MCP (`code: STORAGE_TOO_LARGE`) and an upload ticket (`error: storage_too_large`, with a `hint`). Sending the file again gets the same answer: upload a smaller file, or to another storage. Not the owner's quota, which is `quota_exceeded` or `file_too_large` ([Quotas](QUOTAS.md#a-quota-and-the-storage-limit)). |
| `checksum_mismatch`, `checksum_invalid` | An upload whose bytes are not the ones its [declared checksum](UPLOADS.md#checksums) names (422, or 400 for one chunk; `code: CHECKSUM_MISMATCH`, `declared`, `received`), and a declared value that is not a checksum (400, `code: CHECKSUM_INVALID`). Nothing was replaced. |
| `locked` | An app holds the file ([423](#app-locks)). |
| `reserved_name` | A name filex keeps for itself (`.filex-trash`, `.versions` …); `code: RESERVED_NAME`, `name`. |
| `plaintext_into_encrypted` | A new document, a draft or an archive the server would write unencrypted into an end-to-end encrypted folder; 409, `code: E2E_PLAINTEXT_REFUSED`. |
| `not_cancellable`, `finished` | A queued operation that cannot be stopped once it runs / is already over (`code: NOT_CANCELLABLE`, `FINISHED`). |
| `bad_kind` | The queue does not take that kind of job on that door (`code: BAD_KIND`). |
| `not_applicable` | An app's action does not fit the selected files (422; its `applies` rule names other kinds). |
| `too_many` | A restore of more entries than one request may name (`code: TOO_MANY`, `max`). |
| `trash_same_items` | `POST /api/files/manager/trash/same` with no entries, more than `params.max` (`max`), or a value that is not a sha256 in 64 lower-case hex digits. |
| `drafts_unavailable`, `draft_limit`, `draft_folder_gone` | Drafts ([BACKEND.md → Drafts](BACKEND.md#drafts)); `code` as before. |
| `entry_unavailable` | The storage could not say whether the entry still exists (`code: ENTRY_UNAVAILABLE`, `path`, `reason`). |
| `staging_gone` | An upload did not reach the storage and the copy filex kept of it is gone too, so there is nothing to serve (503, `code: STAGING_GONE`): the preview, the download, the document editor, the agent API and MCP. Upload the file again. |
| `no_secret_key` | The server has no encryption key, so it cannot issue an access key (`admin_hint` for an administrator). |
| `s3_key_chroot_needs_folder` | `POST /api/auth/s3-keys` asked for `chroot` (*Show folder as root*) without a bucket and a folder inside it, or with a folder that is not a plain path (an empty, `.` or `..` part, a backslash); 400 ([PROTOCOLS.md](PROTOCOLS.md#the-one-thing-to-understand-first-credentials)). |
| `s3_key_virtual_bucket_invalid` | `POST /api/auth/s3-keys` asked for a `virtual_bucket` without a bucket to stand for, or with a name that is not 3 to 63 lowercase letters, digits and hyphens with a letter or digit at each end, that is the bucket's own name, or that is shaped like a storage uid; 400 ([PROTOCOLS.md](PROTOCOLS.md#the-one-thing-to-understand-first-credentials)). |
| `captcha_required`, `captcha_failed`, `captcha_expired`, `captcha_fallback_inactive` | The [bot check](BOT-PROTECTION.md#how-a-form-is-checked) refused a form (422): no answer, a refused one, a used or expired one, a local solution while the provider is reachable. `captcha` is the reason (`missing_token`, `invalid_token`, `token_expired`, `bad_token`, `provider_rejected`, `replayed`, `fallback_inactive`, `missing_pass`, `bad_pass`, or the [local fallback's](BOT-PROTECTION.md#the-local-proof-of-work) own). Reset the widget and ask again. |
| `captcha_fallback` | The bot check's provider cannot be reached (409): `challenge` is the [local proof of work](BOT-PROTECTION.md#when-the-provider-is-down); solve it and send the same request with `captcha_local`. |
| `captcha_unavailable` | The provider cannot be reached and the fallback is off (503; tests only). |
| `captcha_bad_value`, `captcha_out_of_bounds`, `captcha_no_secret_key` | Admin → Bot protection refused a value (`params.field`; the bounds as `min`/`max`), or there is no `FILEX_SECRET_KEY` to store the secret with (409). |
| `external_no_secret_key` | Admin → Office and previews: there is no `FILEX_SECRET_KEY` to seal a service's secret (ONLYOFFICE's JWT secret) with, so a new one is not stored (409; [The secret key](CONFIGURATION.md#the-secret-key)). |
| `external_secret_env_managed` | Admin → Office and previews: the service's secret comes from the environment (`params.env`, `FILEX_ONLYOFFICE_JWT`), which filex reads and never stores; it is changed there, not on the card (409). |
| `upload_not_encrypted` | An upload, or a text save, into an end-to-end encrypted folder of a file that was not encrypted before it was sent; 409, `code: E2E_PLAINTEXT_REFUSED`. Of several files in one request none is written. |
| `encryption_key_changed` | An upload whose `e2e_key` names another folder key than the encrypted folder has now: its password was changed, with a new key, after the file was encrypted; 409, `code: E2E_KEY_CHANGED` ([UPLOADS.md](UPLOADS.md#encrypted-folders-e2e_key)). Nothing was written; encrypt the file with the new key. |
| `before_key_change` | Restoring a version, or an entry of the trash, from before the key of its end-to-end encrypted folder was replaced; 409, `code: E2E_KEY_REPLACED`. No password opens it there any more. Nothing was changed ([E2E-ENCRYPTION.md](E2E-ENCRYPTION.md#what-a-password-change-does-not-undo)). A queued restore's row keeps the code; a batch answers `reason_code: key_replaced`. |
| `version_not_encrypted` | Restoring a version saved before its folder was end-to-end encrypted; 409, `code: E2E_PLAINTEXT_REFUSED`. The version stays, the file is not changed. |
| `encryption_unknown` | An upload, a write the server makes itself, a copy, a move or a new public link, when the database or the storage could not say whether the folder is end-to-end encrypted (503). Nothing was written; try again. |
| `e2e_policy_undecided` | The encryption policy could not be checked (500). |
| `kind_mismatch`, `not_requestable`, `path_missing`, `too_many_pending` | An encryption request that no longer fits the folder ([BACKEND.md → Encryption policy](BACKEND.md#encryption-policy)). `not_requestable` with a `reason` says the rule's own sentence. |
| `folder_held` | A permanent delete of a deleted folder that items which are not deleted are still under (409, `code: HELD`; a queued purge's row keeps it too). Nothing was deleted; Admin → Trash lists the folder with the way out ([TRASH-VERSIONING.md](TRASH-VERSIONING.md#deleted-folders-the-trash-cannot-empty)). |
| `protected` | Deleting for good something the protection period still holds: an entry of the trash, a version, a file in the trash without an entry (409, `code: PROTECTED`; `until`, and `can_override` when the caller may do it with a reason). Nothing was deleted ([TRASH-VERSIONING.md](TRASH-VERSIONING.md#deleting-something-earlier)). |
| `folder_not_held`, `held_folder_not_there` | A held folder's *Put back* or *Move to trash*: nothing live is under it any more (404, `code: NOT_HELD`) / no folder stands at its path and the storage no longer has one, or its parent is not catalogued (409, `code: NOT_THERE`, `params.path`). Nothing changed. |
| `stray_gone`, `stray_folder_missing`, `stray_batch`, `stray_shared`, `stray_key_file` | [A file in the trash without an entry](TRASH-VERSIONING.md#files-in-the-trash-without-an-entry): it is not there any more, or has an entry by now (in `failures`, per file) / the folder to put it into is not there (404) / no files named, or more than one request takes (400) / the trash folder is another storage's too, or a link (409, `code: SHARED_TRASH`) / the key file of an encrypted folder and a folder that holds readable files, or is inside an encrypted one (in `failures`). |
| `not_in_trash`, `restarted` | A queued job's failure: the entry left the trash meanwhile / the server restarted before an archive job finished, or before an app's job had written every result (`error_text` then names the ones that are there). |
| `archive_skipped_role` | An extraction finished (`partial`) and left members out because the account may not write them where they would land (`params.count`, `params.names`, at most five) ([ARCHIVES.md](ARCHIVES.md)). |
| `app_output_denied` | An app's job made its result, and the person may not add that file where it would land, or change the one that is there (`params.name`). Nothing was written. |
| `job_item_denied` | A queued copy, move, delete, rename or restore reached an item the account may not do that to, or that holds something it may not (`params.name`): the rights are asked again as each item's turn comes. That item was left as it is. |
| `timeout`, `out_of_memory`, `crashed`, `app_removed`, `action_removed`, `engine_missing`, `office_unconfigured`, `office_preparing` | Why an app's job failed. An administrator reads the form that says what to fix. |
| `storage_unavailable` | The storage cannot be reached right now (503): an app's doors, and on the agent API (`/api/ai`, upload tickets) with a `hint` instead of `message` - the storage did not answer in time, refused the connection or failed after its retries; send the same call again later. |
| `handler_off` | An administrator turned the app off for that file type (403; `params.ext`). |
| `not_granted` | The app was not given the right the call needs when it was installed (403; `params.permission`, e.g. `files:write`). |
| `folder_not_offered`, `bad_folder` | A job's result was sent to a chosen folder by an action that writes beside its file / a folder not named as `storage://path` (400). |
| `save_failed` | An app's interface could not save the file (500; the reason goes to the log, never to the app). |
| `store_screen_hidden` | The store screen is not shown to this account (404). |
| `internal_error` | A fault on the server (500; 502 where a storage broke off while an archive or a download link was being made). The answer carries `request_id`, and the error's own words are in the server's log under it, never in the answer: they can name the storage's place on the server's disk. The id is the request's `X-Request-Id` when it sent one. On the agent API and MCP the words an agent reads say the server failed and give the id. Some administrator routes (storage plugins, app installs, the assistant's settings) still put the error's words in `detail`. |
| `upload_store_failed` | A resumable upload's bytes were all received, but the storage refused them while they were being saved (after the `202` of its commit), for a reason the person cannot act on (`params.request_id`). It is the op's code (`error_code`, its sentence in `error_text`), the upload session's (`GET /api/files/upload/{id}`: `error`, `error_code`, `error_params`) and the `file.upload_failed` notification's (`meta.reason_code`). The storage's own words are in the server's log under the request id, never in the answer (since 0.67; [UPLOADS.md](UPLOADS.md#commit)). `commit` again retries without re-uploading a byte. |
| `snapshot_failed` | The version copy of a file a write would replace could not be taken, so nothing was written (503, `code: SNAPSHOT_FAILED`, `request_id`): an upload, a staged upload's commit, a text save, a version restore, adding to an archive. Send it again; if it keeps failing, the server's log says why under the `request_id` ([Trash and versions](TRASH-VERSIONING.md)). |
| `exists_check_failed` | The storage could not say whether a name is free, so nothing was created or renamed (503, `code: EXISTS_CHECK_FAILED`, `request_id`). Send it again. |
| `bad_json`, `bad_body`, `bad_multipart`, `bad_id`, `bad_path`, `bad_name` | A request filex could not read: a body that is not JSON (a `field` names the part, when one does), a form that is not multipart, an id that is not a number, a path or a name an app's save does not take. |
| `paths_required`, `too_many_paths`, `root_not_input`, `bad_output_mode` | An app's run or screen with no file, more files than one job takes (`params.max`, `max`), a whole storage as an input, a result kind filex does not know (`params.mode`). |
| `root_link` | A public link asked for a whole storage - the invitation's link for an address with no account, on a storage root (400). A storage goes to people and groups by a grant on its root ([RBAC.md → A whole storage](RBAC.md#a-whole-storage-for-people-and-groups)). |
| `storage_required`, `unknown_storage`, `mixed_storages` | An app's files named without a storage, with one that is not there (`params.name`), or across storages. |
| `params_too_large`, `too_large`, `offset` | What one job may carry (`params.max`); a save larger than the app may write (`params.max`); a chunked save that continues from another byte (`received`). |
| `queue_unavailable`, `spool_unavailable`, `app_plugins_disabled`, `app_store_disabled`, `signing_unavailable` | Something this server is not running (503, or 500 for the save spool); `detail` may say why. |
| `unauthenticated`, `unauthorized` | No signed-in person (401). |
| `lock_place_required`, `ca_pair_required`, `ca_invalid` | An administrator's unlock that names no file; a signing CA import without its certificate and key, or one that cannot be used (`detail`). |
| `invalid_rule` | A Default apps rule refused: the reason is `server.error.rule_*` (`rule_capability`, `rule_kind`, `rule_not_handler`, `rule_cannot`, `rule_unknown`, `rule_placement`, `rule_place`), filled with `params`; the English is `detail`. |
| `out_of_range` | An app's thumbnail limit outside what it takes (`field`, `params.range`). |
| `supertenant_only` | A tenant's administrator at a door the platform operator keeps (403); what was refused is `detail`. |
| `plugins_disabled`, `file_required`, `plugin_source_missing`, `from_source_required`, `plugin_patch_shape`, `request_too_large` | The storage plugins' admin routes: plugins off, an upload with no file, an install that names no source, an upgrade that sends neither a file nor `from_source`, a change that names neither `enabled` nor `source`, a body over the limit (`params.max`). |
| `install_failed`, `upgrade_failed`, `change_failed` | A storage plugin that could not be installed, upgraded (the version that ran before stays; `plugin` is what runs now) or changed: the sentence carries the plugin layer's own English (`params.detail`, also `detail`). |
| `import_disabled`, `import_no_secret_key`, `import_signed_out`, `import_running` | An import from another cloud ([IMPORT-NEXTCLOUD.md](IMPORT-NEXTCLOUD.md)): switched off (403), the server has no secret key to seal the sign-in with (409), the sign-in is gone (409), one of the caller's is still running (409). |
| `import_address_invalid`, `import_address_plain_http`, `import_address_private` | The other cloud's address is not one, is plain http, or is on an internal network the administrator has not allowed (400). |
| `import_source_unreachable`, `import_source_redirects`, `import_not_nextcloud`, `import_login_refused`, `import_folder_gone`, `import_folder_unreadable` | The other cloud did not answer, redirects elsewhere, is not a Nextcloud, refused the sign-in, or could not list the folder (422). |
| `import_sign_in_expired` | The sign-in was not finished in time (410). |
| `import_too_many` | The folder there holds more than one import takes, or more than filex lists in one folder (422, or the import's `error_code`). |
| `file_rule_awaiting_approval`, `file_rule_admin_off`, `file_rule_rules_off`, `file_rule_not_decidable` | A [rule](RULES.md) that deletes and is not approved is asked to run (409); an administrator switched the rule off (403); rules are switched off (403); a tenant's rule the platform operator does not decide (403). |
| `file_rule_changed_meanwhile`, `file_rule_not_waiting`, `file_rule_not_admin_off`, `file_rule_busy`, `file_rule_too_many_rules` | The rule changed since it was read; it is not waiting for an answer; it was not an administrator who stopped it; its last run is not over; the person has 50 (409). |
| `file_rule_no_folder`, `file_rule_no_access`, `file_rule_read_only`, `file_rule_encrypted`, `file_rule_dest_inside_source`, `file_rule_no_trash` | A folder a rule names: none given, not there or not reachable, read-only, encrypted, inside the folder the rule watches, or on a storage without a trash (400). |
| `file_rule_bad_name`, `file_rule_bad_trigger`, `file_rule_bad_schedule`, `file_rule_bad_conditions`, `file_rule_bad_actions`, `file_rule_action_after_move`, `file_rule_bad_tags`, `file_rule_bad_note`, `file_rule_schedule_only`, `file_rule_bad_request` | A part of a rule, or of the answer to one, that cannot be read (400). `code` is the key in upper case without `file_rule_`. |
| `file_rule_not_found`, `file_rule_no_person` | No such rule, or somebody else's (404); the request came with an app's key, and a rule is a person's (403). |
| `import_rate_limited` | The caller had filex ask the other cloud too often (429, with `Retry-After`). |
| `import_source_not_found`, `import_not_found` | No such connection or import of the caller's (404). |
| `import_conflict_invalid`, `import_destination_required`, `import_destination_forbidden`, `import_destination_encrypted`, `import_destination_gone`, `import_destination_unreachable`, `import_destination_refused` | What was asked cannot start, or why a run stopped (the import's `error_code`): no such conflict rule, no destination, no right to add files there, an encrypted folder, a storage that is gone, not answering, or refusing the folder. |
| `assistant_off`, `assistant_not_configured`, `assistant_not_found`, `assistant_busy`, `assistant_conflict` | The AI assistant ([AI-ASSISTANT.md](AI-ASSISTANT.md)): off or its button hidden (404), not set up (404), a conversation that is not the caller's (404), more requests than a person may send in a minute (429), the conversation is answering another request (409). |
| `assistant_empty`, `assistant_message_long`, `assistant_too_many_paths`, `assistant_encrypted`, `assistant_out_of_root` | A message the assistant does not take: empty (400), longer than it takes (413, `params.max`), more selected items than go with one (400, `params.max`), an encrypted folder or file or the vault selected - encrypted content never reaches a model - or an item outside the caller's root (403). |
| `assistant_nothing_waiting`, `assistant_no_undo`, `assistant_undo_failed` | An approval with no step waiting, an Undo of a step that cannot be undone, an Undo that could not put it back (409; `params.detail`). |
| `assistant_provider`, `assistant_provider_key`, `assistant_no_tools`, `assistant_timeout`, `assistant_too_long` | The model's provider failed (its own words in `params.detail`), refused the key, has a model that cannot call tools or did not answer in time - said in the stream's `error` event and by the connection test - or the conversation grew longer than it keeps (413). |
| `assistant_no_secret_key`, `assistant_out_of_bounds`, `assistant_bad_value` | The AI assistant page: no `FILEX_SECRET_KEY` to seal the API key with, a limit outside its bounds (`params.field`, `params.min`, `params.max`), a value it does not take (`params.field`). |
| `aisearch_off`, `aisearch_tags_off`, `aisearch_encrypted`, `aisearch_no_text` | The AI search ([AI-SEARCH.md](AI-SEARCH.md)): search by meaning or tag suggestions off or not set up, a file that is encrypted, or one filex has no text of to suggest tags from (409). |
| `aisearch_question_long`, `aisearch_busy`, `aisearch_timeout`, `aisearch_provider` | A question longer than it takes (400, `params.max`), more than a person may ask in a minute (429, `Retry-After`), no answer in time (504), the provider failed (502; its own words are on the settings page only). `aisearch_plain_http` (409, `params.address`): a new address on that page is unencrypted and not on the administrator's own network; send `confirm_plain_http: true` to take it. The settings page answers with the `assistant_no_secret_key`, `assistant_out_of_bounds` and `assistant_bad_value` above. |

### One code, the sentence that says why

Some codes have always been answered for several reasons, and a program
branches on the code alone. The code stays; `message` is the sentence of the
reason, from the same catalogue (`server.error.<reason>`):

| Code | Reasons said (`server.error.*`) |
|------|---------------------------------|
| `permission_denied` | `outside_root` (a key limited to one folder, on every door), `app_input_denied` (the person's access to a selected file, `params.name`), `app_folder_denied` (the folder chosen for a result), `app_save_denied` (an app's save), `app_no_lookup`, `action_admin_only`, `permission_denied` (no more to say). |
| `encrypted` | `app_encrypted_read` (`params.name`), `app_encrypted_write`: the server has no key to an encrypted folder, so an app neither reads nor writes there. `app_encrypted_file_read` / `app_encrypted_file_write` (`params.name`, 0.55): the same for a single encrypted file (`.fxe`) - an app neither reads it nor saves over it. |
| `not_found` | `action_unavailable` (the app was removed, stopped or turned off, or the action is gone; Go's words in `detail`), `action_from_app`, `path_missing` (`path` beside it), `app_screen_missing`, `save_gone`, `store_unknown` / `store_app_unknown` (the store screen), `lock_none` (an administrator's unlock), `app_missing` (an app that is not installed), `store_nothing_to_remove`, `storage_plugin_missing`. |
| `demo` | `demo_store`: a public demo connects to no app store and trusts none. |
| `session_required` | `plugin_session_required` (installing, upgrading or changing a plugin with an API key; `request_endpoint` and `params.endpoint` name where to leave a request), `admin_session_required` (the app store's administrator routes), `store_screen_person` (the store screen with an API key). What was refused is `detail`. |
| `bad_request` | `fingerprints_required`, `bad_tenant`, `bad_group` (`params.id`), `enabled_required`, `auto_update_removed`, `open_or_thumbnail`. |
| `bad_json` | `rule_shape`: a Default apps rule that is not `{order, off}` (`params.capability`). |
| `bad_kind`, `demo_refused`, `app_plugins_disabled` | On the Default apps page: `bad_file_kind`, `default_apps_demo`, `default_apps_off`. |
| `too_large` | `chunk_too_large`: one part of a chunked save (`params.max`). |
| `busy`, `timeout`, `plugin_oom`, `plugin_trap`, `unsupported`, `refused` | The host's own refusals in an app call: `app_busy`, `timeout`, `out_of_memory`, `crashed`, `app_unavailable`, `app_refused` (which carries the host's reason, `params.detail`); the host's English is `detail`. A `plugin_error` is the app's own words and passes as the app wrote them. |
| `unsupported` | `app_not_running`. |
| `not_applicable` | `app_kind_unsaved`: an app's interface saves only the kinds of file it opens. |

Refusals that always had a code and a sentence keep them:
`permission_denied` ([PERMISSIONS.md](PERMISSIONS.md)), `blocked_file_type`,
`e2e_not_allowed` with its `reason`, the vault's `VAULT_*` codes, the account
fields' codes (below), the sign-in refusals.

⚠ Not every refusal is in the envelope yet: some older ones still put an
English sentence in `error` and send no `message`. Branch on a code where the
route documents one; print `message` when there is one, and fall back to the
status otherwise.

## A failed queue operation

A row of `GET /api/files/ops` (and MCP `op_get` / `ops_list`) that failed
carries:

| Field | What it is |
|-------|------------|
| `error_code` | The code, from the table above. |
| `error_params` | The values its sentence takes. |
| `error_text` | The sentence, in the language of the person **reading** the row - made when the row is read, so a Turkish and an English reader of the same failure each read their own. |
| `error` | The English detail, for an administrator's second line and the log. |

A row a server before 0.54 wrote has only `error`.

## App locks

A rename, move, delete or overwrite of a file an app holds (the signing app,
while signatures are collected) answers `423`:

```json
{ "error": "locked",
  "message": "e-Signature locked this file until 2026-10-03 14:00: signatures are being collected",
  "plugin": "sign", "plugin_label": { "en": "e-Signature" }, "path": "contracts/nda.pdf",
  "reason": "signatures are being collected", "until": "2026-10-03T14:00:00Z" }
```

The sentence names the app by its label in the reader's language, gives the
app's own reason in that language when it wrote one, and the end of the lock on
the reader's clock (the account's time zone; `UTC` when it has none).

## Sign-in refusals

A wrong password answers `401` with `message` (the tries left) and a lock
answers `429` with `message` and `countdown` - the same sentence with `{wait}`
left open for a form that counts the lock down ([BACKEND.md →
`POST /api/auth/login`](BACKEND.md#post-apiauthlogin-)). `503` with
`"error": "busy"`, `message` and `Retry-After` is a sign-in nobody looked at,
because too many of the same account or address were being checked: send it again
after that time. A link's PIN is answered the same way.

## Account fields

`POST /api/auth/account/check` says, while a form is typed, whether an e-mail
address or a username would be accepted, with the save's codes
(`email_required`, `email_invalid`, `email_domain_not_allowed`, `email_taken`,
`username_invalid`, `username_taken`) and sentences ([BACKEND.md →
`POST /api/auth/account/check`](BACKEND.md#post-apiauthaccountcheck-)).
`email_domain_not_allowed` (400) is an address at none of the email domains the
caller's tenant accepts; the sentence names the accepted ones
([TENANT-ADMIN.md](TENANT-ADMIN.md#allowed-email-domains)).
`email_domains_unread` (503) says that list could not be read, and nothing was
saved.

## App store refusals

The app store routes (`/api/admin/app-plugins/stores`, `store-intent`,
`store-intent/install`, the store screen, the licenses) answer a refusal with
a `detail` object beside the code:

```json
{ "error": "intent_version_rollback",
  "message": "1.1.0 is installed; the link is for 1.0.0, which is not newer. A store link installs or upgrades, never goes back.",
  "detail": { "kind": "app", "installed": "1.1.0", "link": "1.0.0",
              "reason": "lang-eo 1.1.0 is installed; the link is for 1.0.0, which is not newer. ..." } }
```

`message` is the server's sentence for the code (`server.store.<code>`) in the
reader's language, filled from `detail` (both sources of a
`store_source_changed`, the pins of an `intent_pin_mismatch`, both filex
addresses of an `intent_wrong_instance`). `detail.kind` says what the link was
for (`app`, `language-pack`, `storage`), and `detail.reason` keeps the
server's English detail for a log. Every client prints `message`; since 0.55
the admin panel keeps no sentence of its own for a store code.

## Plugin request refusals

`POST /api/admin/plugin-requests`, the store screen's request
(`POST /api/app-store/requests`) and a request's approve / reject answer a
refusal with its code in `error` (`reason_required`, `already_installed`,
`incompatible`, `not_found`, `not_pending`, `busy`, `store_request`,
`too_many_requests`, `sha256_mismatch`, `superseded`, `plugins_disabled`,
`app_plugins_disabled`), the server's sentence in `message`
(`server.plugin_request.*`, filled from `params` - a name, a version), and
the English detail in `detail`. A `bad_request` (a body that names its fields
wrongly) says which field it wants (`server.plugin_request.bad_op`,
`app_source_missing`, `bad_status` …); a storage plugin the server refused
(`refused`) or an install that did not finish (`failed`) is said too, with the
plugin layer's English as `detail`.

## App install refusals

An app's install, upgrade or "upgrade from its source" refused, and the
reason an update check could not read an app's source, carry the install
refusal's shape (`wasmplugin.InstallRefusal`):

```json
{ "error": "fetch_failed", "reason": "manifest_not_found", "where": "BRF-Tech/x",
  "refs": ["main", "master"], "status": 404,
  "message": "No filex-app.json was found in BRF-Tech/x (tried: main, master). Check that ...",
  "detail": "filex-app.json not found in BRF-Tech/x: http 404 from raw.githubusercontent.com" }
```

`message` is `server.install.<code>` (a failed download's
`server.install.fetch.<reason>`) in the reader's language, filled from the
fields; `detail` is the server's English. An update check stores the refusal
with its English and the list (`GET /api/admin/app-plugins`, "Check now", an
app's detail) says it again for whoever reads it (`update.refusal.message`).
The fields (`missing`, `reason`, `where`, `refs`, `status`, `requires`,
`filex`) stay for a program. Since 0.55 the install wizard and the Apps list
print `message` and keep no sentence of their own. An install's
`association_errors` (the File types choices it could not write) are
sentences in the reader's language too (`server.error.place_not_own`,
`place_not_new`, a refused rule's `rule_*`, `place_failed`).
