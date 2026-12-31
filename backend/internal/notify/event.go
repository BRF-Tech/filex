// Package notify is filex' notification subsystem.
//
// Two delivery channels:
//   - Webhook: a single configurable POST endpoint that always receives
//     a generic JSON body. Retry 3× exponential backoff.
//   - In-app:  per-user bell + history + read/unread, surfaced via the
//     /api/notifications/... endpoints. Persisted in the notifications
//     table so they survive a server restart.
//
// Both channels fan out from one Service.Send call. The webhook URL +
// optional bearer token come from FILEX_WEBHOOK_URL / FILEX_WEBHOOK_TOKEN
// (.env bootstrap) or DB-stored override (notification_settings tabular
// override is per-user; the webhook URL itself is global, stored in the
// settings table). v0.1 reads them from config; the admin panel exposes
// PATCH /admin/api/notifications/webhook-config to change them at runtime.
package notify

import (
	"context"
	"path"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
)

// Severity classifies an event's urgency. Used by the UI for color
// coding and webhook receivers for filtering.
type Severity string

// Severity values. Free-form strings are accepted by the store but the
// UI only knows these four.
const (
	SeverityInfo     Severity = "info"
	SeverityWarning  Severity = "warning"
	SeverityError    Severity = "error"
	SeverityCritical Severity = "critical"
)

// EventType is a stable string id for a kind of event. Kept as a typed
// alias rather than an enum so consumers can introduce new types without
// touching this package.
type EventType string

// Canonical events fired by filex itself. Subsystems may emit other
// types; the webhook payload echoes whatever is given.
//
// ⚠ DECLARED IS NOT EMITTED. Seven of the operational alerts below have no
// producer anywhere in the tree: replica_fail_spike, quota_near_full,
// quota_full, queue_stuck, auth_fail_spike, disk_full, update_applied. A
// webhook target may still name one — MatchesEvent accepts it — so the
// subscription saves and then waits forever, which reads exactly like a
// subsystem with no problems. They are kept (rather than deleted) because the
// alarms are wanted; docs/NOTIFICATIONS.md carries an "Emitted" column so an
// operator is not misled meanwhile. Wire the producer before removing a name
// from that list.
const (
	EventReplicaFail          EventType = "replica_fail"
	EventReplicaFailSpike     EventType = "replica_fail_spike"
	EventReplicaReconcileDone EventType = "replica_reconcile_done"
	EventReplicaStatusReport  EventType = "replica_status_report"
	EventPrimaryReadFail      EventType = "primary_read_fail"
	EventQuotaNearFull        EventType = "quota_near_full"
	EventQuotaFull            EventType = "quota_full"
	EventQueueStuck           EventType = "queue_stuck"
	EventAuthFailSpike        EventType = "auth_fail_spike"
	// EventAuthProviderDown fires when an operating-system sign-in provider the
	// administrator switched on cannot start (the machine changed, the API is
	// gone). The provider is left out of the running set; every other way in
	// keeps working. Once per distinct reason.
	EventAuthProviderDown EventType = "auth_provider_down"
	// EventCaptchaFallback fires when more than one form in ten minutes could
	// not reach the bot check's provider and was checked with the local proof
	// of work instead (internal/captcha). Once per window. Meta `count`,
	// `minutes`, `cause`, `form`, and the sentence per language.
	EventCaptchaFallback EventType = "captcha_fallback"
	// EventCaptchaMisconfigured fires when a bot check provider is chosen and
	// its keys cannot work (no site key, no secret, a secret that does not
	// open or that the provider refuses): the forms stay protected by the
	// local fallback until somebody fixes them. Once an hour per reason. Meta
	// `reason`, `form`, and the sentence per language.
	EventCaptchaMisconfigured EventType = "captcha_misconfigured"
	// EventLDAPLegacyAccountElsewhere fires ONCE per older directory account
	// (keyed by a bare login name before the e-mail rule) that a sign-in by the
	// same name found in ANOTHER tenant. The account is left alone — the tenant
	// boundary is not crossed — and the person gets the first sign-in rule in
	// their own tenant; the platform operator decides what, if anything, to do
	// (auth.AdoptAccount, LegacyAccountElsewhere). Meta `provider`, `account`,
	// `account_tenant`, `login_tenant`, and the sentence per language
	// (`title_<lang>`, `body_<lang>`, from srvtext).
	EventLDAPLegacyAccountElsewhere EventType = "ldap_legacy_account_elsewhere"
	// EventTenantDomainSuspended / EventTenantDomainRestored tell a tenant's
	// administrators (one notification each, UserID set) that the CNAME of
	// the tenant's own domain stopped pointing at its platform subdomain, so
	// the domain stopped routing, or that it points there again
	// (tenantdomain.Service.Check, docs/TENANT-ADMIN.md). Meta `domain`,
	// `reason`, and the sentence per language (`title_<lang>`, `body_<lang>`).
	EventTenantDomainSuspended EventType = "tenant_domain_suspended"
	EventTenantDomainRestored  EventType = "tenant_domain_restored"
	// EventPermissionGaps tells administrators that some saved roles allow a
	// permission but not the one carved out of it - adding files but not
	// encrypting - as a save on a version without the newer permission
	// leaves them (perm/gaps.go, internal/permgap). Admin -> Roles lists them
	// with one click to give the permission back. Once per new gap: a
	// broadcast to the administrators nobody confines, and one notification
	// each to a tenant's administrators about the tenant's own roles. Meta
	// `count`, and the sentence per language (`title_<lang>`, `body_<lang>`).
	EventPermissionGaps EventType = "permission_gaps"
	EventDiskFull       EventType = "disk_full"
	// EventFileDamaged: the file check (internal/filecheck) read stored files
	// whose bytes no longer match their recorded SHA-256. Meta `count`: how
	// many since the last notice; Admin → Protection lists them.
	EventFileDamaged EventType = "file_damaged"
	// EventUpdateAvailable fires ONCE per newly published release — the
	// "already announced" mark is persisted, so a restart loop cannot turn it
	// into a stream.
	EventUpdateAvailable EventType = "update_available"
	// EventUpdateApplied fires after a self-upgrade replaced the binary. The
	// version moving is exactly the kind of change an operator must find in
	// the log even if nobody was watching when it happened.
	EventUpdateApplied EventType = "update_applied"

	// An installed app following the source it came from
	// (wasmplugin/updates.go). Operator alarms like the two above: an app is
	// the platform operator's to manage, so nobody else is told. Meta carries
	// `plugin` (its name), `plugin_label_<lang>` (its label in every language
	// it has), `version` (the version found or reached) and, per event,
	// `from`, `added`, `error`.
	//
	// EventAppUpdated: an administrator's approved change of an app's
	// version — an upgrade, or going back (meta `rollback`). Since 0.48
	// nothing updates itself (wasmplugin/versions.go afterUpgrade).
	EventAppUpdated EventType = "app_updated"
	// EventAppUpdateAvailable: a newer version waits for the administrator.
	// Once per version.
	EventAppUpdateAvailable EventType = "app_update_available"
	// EventAppUpdateNeedsApproval: a newer version asks for permissions the
	// app was not granted (meta `added`), or a language pack now brings a
	// module (meta `adds_module`). Nothing moves until an administrator
	// reviews it. Once per version.
	EventAppUpdateNeedsApproval EventType = "app_update_needs_approval"
	// EventAppUpdateFailed: an automatic update was tried and undone — the
	// app runs the version it had (meta `error`). Written only by filex 0.47,
	// which updated apps by itself; kept so its rows still read.
	EventAppUpdateFailed EventType = "app_update_failed"
	// EventPluginUpdateAvailable: a binary STORAGE plugin's source has a
	// newer version for this platform (plugin/updates.go). Meta `plugin`,
	// `version`. Once per version; nothing is installed until an
	// administrator reviews it.
	EventPluginUpdateAvailable EventType = "plugin_update_available"
	// EventPluginRequested: somebody who may not install plugins — an API key:
	// an agent, a script, the CLI — left a request to install or upgrade one,
	// and it waits for an administrator on the Plugins page
	// (internal/pluginreq). Meta `plugin`, `plugin_label_<lang>` (an app's
	// label in every language it has; a storage plugin's name), `version`,
	// `kind` (app | storage), `op` (install | upgrade), `requester`,
	// `request_id`, `reason`. Once per request: asking again for the same
	// source answers the pending request and tells nobody.
	EventPluginRequested EventType = "plugin_requested"

	// EventDeviceConnected tells a person that a phone, a computer or an app
	// was let into their account (handlers.DesktopAuth.issue, the one place
	// such a key is made). Addressed to them and to nobody else, by email too:
	// it is how somebody learns of a sign-in that was not theirs. So no list
	// of theirs mutes it (unmutable), no digest holds it (digest.go), and a
	// webhook gets it only by its name (namedOnly): it says where a person
	// signs in from. Meta `source` ("desktop", or "connect" for an app allowed
	// by redirect), `device`, `when`, `ip`, `token_id`.
	EventDeviceConnected EventType = "device_connected"

	// EventTwoFactorReset tells a person that an administrator switched their
	// two-step sign-in off (handlers.UsersAdmin.ResetTwoFactor). Theirs alone,
	// unmutable and named-only for the reasons above. Meta `when`.
	EventTwoFactorReset EventType = "two_factor_reset"
)

// unmutable are the kinds neither a person's mute list nor a bell switched off
// (in_app_enabled) reaches: a notice about their account's safety, which
// whoever got in could otherwise switch off.
var unmutable = []EventType{EventDeviceConnected, EventTwoFactorReset}

// mutable is a person's mute list without the kinds it does not reach.
func mutable(list []string) []string {
	out := make([]string, 0, len(list))
	for _, e := range list {
		if !hasEvent(unmutable, e) {
			out = append(out, e)
		}
	}
	return out
}

// namedOnly reports whether an event goes only to a webhook target that names
// it: a digest (its rows went on their own already) and what happened to a
// person's own sign-in. The legacy webhook and a target that takes everything are skipped.
func namedOnly(e EventType) bool {
	return e == EventNotificationDigest || e == EventDeviceConnected || e == EventTwoFactorReset
}

// operatorEvents are the alarms above: things only an administrator can act on
// (upgrade the server, fix a replica, free a disk). They are recorded as
// broadcasts — one row, no user — and the bell used to hand every broadcast to
// every signed-in person, so a plain user read "filex v0.42.2 yayınlandı — Bu
// sunucu 0.1.0-dev sürümünde çalışıyor" about a server they cannot touch
// (release-candidate sweep, 2026-09-21). The read path keeps them out of a
// non-administrator's bell and badge (Bell.never, applied by Service.List /
// UnreadCount); the row, the admin audit list and the webhook are unchanged.
//
// ⚠ The rule is by EVENT, not by address: a row of one of these kinds that is
// addressed to a plain user is kept out of their bell too. No emitter does
// that today (all of them broadcast); one that wants to tell a person about
// their own quota must use a person-facing event, not borrow an alarm.
//
// ⚠ A broadcast is NOT operator-only by itself: `admin_test` from the
// notifications page and an app's instance-wide `plugin.notice` are meant for
// everybody, and e2e 109 reads the former from a non-admin's bell. Who reads
// which broadcast is decided in ONE place — bell.go.
var operatorEvents = []EventType{
	EventReplicaFail, EventReplicaFailSpike, EventReplicaReconcileDone, EventReplicaStatusReport,
	EventPrimaryReadFail, EventQuotaNearFull, EventQuotaFull, EventQueueStuck, EventAuthFailSpike, EventAuthProviderDown,
	EventCaptchaFallback, EventCaptchaMisconfigured,
	EventLDAPLegacyAccountElsewhere, EventPermissionGaps,
	EventDiskFull, EventFileDamaged, EventUpdateAvailable, EventUpdateApplied,
	EventAppUpdated, EventAppUpdateAvailable, EventAppUpdateNeedsApproval, EventAppUpdateFailed,
	EventPluginUpdateAvailable, EventPluginRequested,
}

// Canonical file/share events (webhook v2 — "Bağlan" (Connect) wave). Emitted
// asynchronously from the API mutation handlers; webhook targets filter
// on these names via their per-target events allow-list.
//
// ⚠ Every event of this file has its place in place.go: where a click on it
// goes. place_test.go fails until a new one is decided.
//
// ⚠ This const block is the SINGLE SOURCE OF TRUTH for the subscribable
// event catalogue. The rule is mechanical: an EventType whose value contains
// a dot is a webhook-v2 event an operator can tick in the admin UI, and the
// admin UI's list must match this block exactly. Two tests hold that:
//
//   - catalog_test.go here refuses an inline notify.EventType("x.y")
//     anywhere in the backend, so a new event cannot be born outside this
//     block (that is how "e2e.escrow_used" existed for a release without
//     ever reaching the UI);
//   - web/tests/webhooks/eventCatalog.test.ts parses this file and fails
//     when packages/core/src/lib/webhookEvents.ts drifts from it, or when an event is
//     missing an operator-readable label in en.json or tr.json.
//
// The older underscore-named alerts above (replica_fail, disk_full, …) are
// operational alarms from the pre-v2 global webhook; MatchesEvent will still
// filter on them if a target names one, but they are not part of the catalogue
// the UI offers.
const (
	EventFileUploaded EventType = "file.uploaded"
	// EventFileUpdated fires when a write REPLACED the bytes of a file that
	// already existed, where file.uploaded means the write created it. Both
	// come from the same post-write gate (internal/writehook), so every write
	// surface — editor save, browser re-upload, WebDAV PUT, S3 PutObject,
	// SFTP/FTPS/NFS, the AI/MCP surface — splits them the same way.
	//
	// ⚠ Adding it NARROWS file.uploaded: a subscriber that watched
	// file.uploaded to see edits stops hearing them and has to subscribe to
	// file.updated as well. That is deliberate — an event called "uploaded"
	// that also fires for an in-place edit cannot be filtered by anyone.
	EventFileUpdated EventType = "file.updated"
	// EventFileUploadFailed fires when bytes filex already acknowledged could
	// not be written to the storage driver — the staged upload path answers the
	// client before it transfers, so a failure after that point is invisible
	// unless it is announced (issue #16).
	EventFileUploadFailed EventType = "file.upload_failed"
	EventFileDeleted      EventType = "file.deleted"
	EventFileMoved        EventType = "file.moved"
	EventFileTrashed      EventType = "file.trashed"
	EventShareCreated     EventType = "share.created"
	// EventShareDownloaded fires once for a link whose creator asked to be
	// told: at its first download, addressed to them.
	EventShareDownloaded EventType = "share.downloaded"
	EventDropReceived    EventType = "drop.received"
	/* koru:k2 av */
	// EventFileInfected fires when the async ClamAV scan flags an
	// uploaded file; the payload carries the node plus a `signature`
	// meta field, and the file is quarantined into trash.
	EventFileInfected EventType = "file.infected"
	/* calisma:d3 comments */
	// EventCommentAdded fires when a user comments on a file/folder
	// node (v0.6 "Çalışma" (Work)). The payload carries the node (path/name),
	// the actor, and meta {comment_id, body (first 200 chars)}.
	EventCommentAdded EventType = "comment.added"
	// Archive events describe the completed user operation rather than each
	// low-level file write it performed. Extraction can create hundreds of
	// files; one completion event is useful, hundreds of "new file" alerts are
	// not.
	EventArchiveCreated   EventType = "archive.created"
	EventArchiveExtracted EventType = "archive.extracted"
	// EventE2EEscrowUsed fires when an encrypted folder was opened with the
	// operator's ESCROW key rather than its owner's passphrase. Not the
	// recovery key — that one the owner holds; escrow means somebody else's
	// key was used on their folder, which is why the owner is told. The payload
	// carries the node plus meta {escrow_kid, storage, folder} and, when the
	// caller was authenticated, actor_email.
	//
	// It was written as an inline notify.EventType("e2e.escrow_used") in the
	// handler, which is why it never appeared in the admin UI's list: an
	// event that is not a constant here is invisible to everything that reads
	// this block. catalog_test.go now refuses that shape.
	EventE2EEscrowUsed EventType = "e2e.escrow_used"
	// EventE2EPasswordChanged fires when the password or the recovery slot
	// of an encrypted folder's key file (or of a single encrypted file's
	// header) changed. The SERVER sends it, from the rewrite it saw
	// (e2e/slotchange via e2e/keyfilewatch and e2e/fxewatch), never from a
	// client's announcement - the change happens in the browser, the server
	// sees no password. It goes to the folder's OWNER, who may not be the
	// person who changed it (a warning then): a change you did not make is how
	// you learn somebody else holds your password or recovery key. Meta
	// carries {storage, folder | file + kind, changes, rekey, origin,
	// versions_deleted | versions_kept} and, when the writer is known,
	// actor_email.
	EventE2EPasswordChanged EventType = "e2e.password_changed"
	// EventE2ERequestCreated fires when somebody asks to encrypt in a folder
	// under their tenant's `approval` policy (internal/e2epolicy
	// requests.go) and the request waits for an administrator. ONE broadcast
	// placed on the folder (its NodeRef — for a single file, the folder it is
	// in): the bell hands it to the administrators of the tenant that storage
	// belongs to — and to the platform operator — and to nobody else (bell.go
	// fileBroadcastEvents), and a webhook gets one delivery. Meta carries
	// {request_id, target_kind: "folder"|"file", storage, requester, reason}.
	// ⚠ target_kind, not kind: meta.kind picks another event's file wording.
	EventE2ERequestCreated EventType = "e2e.request_created"
	// EventE2ERequestDecided fires when an administrator approved or rejected
	// an encryption request. Addressed to the person who asked, and to nobody
	// else; the node is the request's folder. Meta carries {request_id,
	// target_kind, storage, decision: "approved"|"rejected", note, decider}.
	EventE2ERequestDecided EventType = "e2e.request_decided"
	// The rules (internal/rules, docs/RULES.md). EventRuleNotice is the notice
	// a rule was asked to send, ONE for all the files of a pass, to its owner;
	// one that was not asked is sent when files could not be dealt with. Meta
	// carries {rule, rule_id, count} and then {failed_count, reason,
	// reason_code}; the node is the first file, of those that failed if any.
	EventRuleNotice EventType = "rule.notice"
	// EventRulePaused tells the owner that filex or an administrator stopped
	// the rule. Meta carries {rule, rule_id, reason, reason_code}.
	EventRulePaused EventType = "rule.paused"
	// EventRuleApprovalRequested tells the administrators of the owner's
	// tenant that a rule which puts files in the trash waits for them. On a
	// single-tenant install it is one broadcast, which only an
	// administrator's bell takes (AdminBell); a tenant's administrators are
	// addressed one by one. Meta carries {rule, rule_id, requester, storage}.
	EventRuleApprovalRequested EventType = "rule.approval_requested"
	// EventRuleApprovalDecided is the answer, to the rule's owner. Meta
	// carries {rule, rule_id, decision: "approved"|"rejected", note, decider}.
	EventRuleApprovalDecided EventType = "rule.approval_decided"
	// EventPluginNotice is an app plugin (internal/wasmplugin) speaking to
	// people through the notify_send host function: a signature request, a
	// finished conversion, anything the plugin's author phrased. The row's
	// Title/Body are the plugin's English text; meta carries `plugin` (its
	// name), `title_en`/`title_tr`/`body_en`/`body_tr` for the reader's
	// language, and `job` when sent from a queued action.
	EventPluginNotice EventType = "plugin.notice"
	// EventAdminTest is the admin notifications page's "Send test
	// notification": one broadcast through the bell and every webhook, so an
	// operator can see the plumbing work. It names nothing and is meant for
	// every bell (bell.go → everyoneEvents); e2e 109 seeds a non-admin's bell
	// with it.
	EventAdminTest EventType = "admin_test"
	// EventNotificationDigest is one person's digest (digest.go): the
	// notifications of the kinds they did not mark urgent, held for the
	// window an administrator set and told in this one row, folder by folder.
	// Addressed to that person. Meta carries `count`, `groups` (per folder:
	// `storage`, `path`, `name`, `counts` by event, `encrypted`), `other` (the
	// counts of rows that name no folder), `from`/`to` (the window) and, for a
	// digest of one, `item` (that row's event and meta).
	//
	// ⚠ Delivered only to a webhook target that names it in its allow-list:
	// every row it sums up was delivered to the webhooks on its own, so a
	// target with an empty list (everything) and the legacy global webhook do
	// not receive it twice over.
	EventNotificationDigest EventType = "notification.digest"
)

// Target is the typed "where does a click on this notification go" —
// re-exported from model so subsystems only ever import notify.
//
// ⚠ There is exactly ONE of these per notification and exactly one resolver
// per surface reading it. `node`/`share` above stay what they always were:
// descriptive context for a webhook receiver. The target is the ADDRESS, and
// it is a separate field because the two are not the same thing — a
// `file.trashed` event describes the file at its original path and has to open
// the copy in the trash, and `share.created` carries both a node and a share
// while only one of them is the thing to open.
type Target = model.NotificationTarget

// TargetKind re-exports model.NotificationTargetKind.
type TargetKind = model.NotificationTargetKind

// The target kinds, re-exported so an emitter never imports model just
// to name one.
const (
	TargetNone     = model.TargetNone
	TargetFile     = model.TargetFile
	TargetDir      = model.TargetDir
	TargetShare    = model.TargetShare
	TargetTrash    = model.TargetTrash
	TargetApp      = model.TargetApp
	TargetSettings = model.TargetSettings
	TargetAdmin    = model.TargetAdmin
)

// SettingsTarget addresses a pane of the reader's own settings dialog
// ("devices"), or their API keys ("api-keys").
func SettingsTarget(pane string) *Target { return &Target{Kind: TargetSettings, ID: pane} }

// TrashTarget addresses the Trash view with the item that was deleted FROM
// origPath selected — the target of a soft delete and of an antivirus
// quarantine. origPath is where the file lived, never its `.filex-trash/…`
// key: the Trash view lists items by where they came from, and the key is a
// path no surface serves (syspath.Sealed).
func TrashTarget(origPath string) *Target {
	return &Target{Kind: TargetTrash, Path: cleanTargetPath(origPath)}
}

// AppTarget addresses one of an app plugin's home pages, optionally at a
// section of it. The plugin and view are checked by the caller (the host's
// notify_send answers only for the app's own `home` views).
func AppTarget(plugin, view, section string) *Target {
	return &Target{Kind: TargetApp, Open: &model.NotificationOpen{Plugin: plugin, View: view, Section: section}}
}

// FileTarget addresses one file by its path inside its storage. The click
// opens the file's FOLDER with the file selected — the folder is derived by
// the client, never stored, so a rename of the parent cannot leave a target
// pointing at a folder and a file that disagree.
func FileTarget(p string) *Target { return &Target{Kind: TargetFile, Path: cleanTargetPath(p)} }

// DirTarget addresses one folder by its path inside its storage.
func DirTarget(p string) *Target { return &Target{Kind: TargetDir, Path: cleanTargetPath(p)} }

// ShareTarget addresses a public share link by its token.
func ShareTarget(token string) *Target {
	token = strings.TrimSpace(token)
	if token == "" {
		return &Target{Kind: TargetNone}
	}
	return &Target{Kind: TargetShare, ID: token}
}

// ParentDirTarget addresses the FOLDER a path sits in — the honest target for
// an event about something that is no longer there (a permanent delete).
func ParentDirTarget(p string) *Target {
	p = cleanTargetPath(p)
	if p == "" {
		return &Target{Kind: TargetDir}
	}
	d := path.Dir(p)
	if d == "." || d == "/" {
		d = ""
	}
	return &Target{Kind: TargetDir, Path: d}
}

// cleanTargetPath normalises a storage-relative path: backslashes to slashes,
// no leading slash, no `<storage>://` prefix.
//
// ⚠ The prefix strip is not cosmetic. Emitters hand over `node.Path`, which is
// storage-relative, but a caller that passes a qualified path would otherwise
// produce `<storage>://<storage>://…` at the client — a target that resolves
// to a folder that does not exist, which looks exactly like a deleted file.
func cleanTargetPath(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	if i := strings.Index(p, "://"); i >= 0 {
		p = p[i+3:]
	}
	return strings.TrimPrefix(p, "/")
}

// NodeRef identifies the file/folder an event is about (webhook v2
// payload `node` object).
type NodeRef struct {
	StorageID int64  `json:"storage_id"`
	Path      string `json:"path"`
	Name      string `json:"name"`
	Size      int64  `json:"size,omitempty"`
}

// ShareRef identifies the share link an event is about (webhook v2
// payload `share` object).
type ShareRef struct {
	Token string `json:"token"`
	Path  string `json:"path,omitempty"`
}

// ActorRef identifies who triggered the event, best-effort (webhook v2
// payload `actor` object). Anonymous surfaces (public drop) omit it.
type ActorRef struct {
	ID    int64  `json:"id,omitempty"`
	Email string `json:"email,omitempty"`
}

// Event is the in-memory shape that subsystems hand to Service.Send.
//
// On the wire (webhook payload) and in the DB it is encoded as JSON
// — the field tags below match the documented public contract.
type Event struct {
	Event    EventType      `json:"event"`
	Severity Severity       `json:"severity"`
	Title    string         `json:"title"`
	Body     string         `json:"body"`
	Meta     map[string]any `json:"meta,omitempty"`
	TS       time.Time      `json:"ts"`

	// At mirrors TS under the webhook-v2 documented field name; Send
	// fills it from TS so the wire payload always carries `at`.
	At time.Time `json:"at"`

	// Structured webhook-v2 payload objects (all optional). Node points
	// at the file/folder the event concerns, Share at the public link,
	// Actor at the triggering user. Send also folds them into the
	// persisted meta_json so the in-app history keeps the context.
	Node  *NodeRef  `json:"node,omitempty"`
	Share *ShareRef `json:"share,omitempty"`
	Actor *ActorRef `json:"actor,omitempty"`

	// Target is where a click on this notification goes. Emitters set it
	// with FileTarget/DirTarget/ShareTarget/ParentDirTarget; Send fills in
	// the storage NAME from Node.StorageID and, failing that, downgrades the
	// target to TargetNone rather than shipping half an address. It is
	// always non-nil on the wire, so a receiver can switch on `target.kind`
	// without a nil check.
	Target *Target `json:"target,omitempty"`

	// UserID, when non-nil, scopes the in-app notification to a single
	// user. Otherwise the row is broadcast, and who reads it is bell.go's
	// rule: by kind, then — for a member — only when the file it names is one
	// the member can see (handlers/notifications.go). The webhook delivery is
	// unaffected.
	UserID *int64 `json:"-"`

	// NoWebhook keeps the event out of every webhook: the row is stored and
	// read like any other, and its webhook status reads "skipped". For an
	// event addressed to several people one row at a time, where the webhook
	// is told once, with the first row (e2epolicy announce).
	NoWebhook bool `json:"-"`

	// I18n is the event untranslated - the catalogue keys its title and body
	// are said with and their values (say.go Message) - set on a webhook body
	// only, beside the sentence said in the receiver's language.
	I18n *Message `json:"i18n,omitempty"`

	// Mail asks for the addressee (UserID) to be told by email as well. When
	// they hold this kind for their digest (digest.go) the email waits too
	// and comes as the digest's, once for the window; otherwise the words
	// their bell says (say.go) go at once, in their language, the Link under
	// them. Kept in the row's meta (`mail`)
	// so a server that restarts mid-window still knows; never in the webhook
	// body.
	Mail *Mail `json:"-"`
}

// Mail is how an event asks for an email to its addressee (Event.Mail).
type Mail struct {
	// Lang is the addressee's language as the emitter knew it. ⚠ Not what
	// the mail is said in: that is decided at the last stop, from the
	// addressee's account (PersonLang) - an emitter's guess never outranks
	// the person's own setting (#191).
	Lang string `json:"lang,omitempty"`
	// Link is put under the text: where the person acts on it.
	Link string `json:"link,omitempty"`
}

// MailFunc sends one email (Config.Mail) about c, in lang: the server's
// mailer, through the mail.notification / mail.digest templates
// (internal/templates). What the mail says is the bell's words (say.go); the
// template is its frame.
type MailFunc func(ctx context.Context, lang, to string, c MailContent) error

// MailContent is what an email about a notification carries.
type MailContent struct {
	// Digest: the email of a digest window (mail.digest), else of one
	// notification (mail.notification).
	Digest bool
	// Event is the notification's kind (EventDropReceived…); "" for a digest.
	Event string
	// Title is the bell's title, the mail's subject.
	Title string
	// Lines are the bell's lines.
	Lines []string
	// Link is where the person acts on it ("" for none).
	Link string
	// Minutes is a digest's window.
	Minutes int
	// TenantID is the addressee's tenant (their account's), whose templates
	// and branding the mail uses; 0 = the install.
	TenantID int64
}

// WebhookStatus enumerates the lifecycle of a single webhook attempt
// chain. Persisted to notifications.webhook_status and surfaced in the
// admin UI.
type WebhookStatus string

const (
	// WebhookStatusPending — the webhook attempt has not yet been made.
	WebhookStatusPending WebhookStatus = "pending"
	// WebhookStatusSent — the upstream returned 2xx within the budget.
	WebhookStatusSent WebhookStatus = "sent"
	// WebhookStatusFailed — exhausted retries; the operator should
	// investigate.
	WebhookStatusFailed WebhookStatus = "failed"
	// WebhookStatusSkipped — not delivered, and webhook_error says why as a
	// code (webhook_reason.go: no_destination, digest_unnamed, sibling,
	// stopped). The in-app row still exists.
	WebhookStatusSkipped WebhookStatus = "skipped"
)

// (A second, unused `notify.Settings` struct declaring the same three fields
// as model.NotificationSettings lived here. Nothing constructed it and nothing
// converted to it — the store, the API and the bell filter all use
// model.NotificationSettings — so it was a decoy for anyone grepping for where
// muting is decided. Deleted rather than kept in sync.)
