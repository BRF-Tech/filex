package api_test

// Every state-changing route of the signed-in product says how per-user
// permissions (internal/perm) apply to it — the safety net under phase 2.
//
// ⚠ This IS a list, which shop_window_route_table_test.go warns against, and
// the warning is why it is built the way it is. A list rots when it can go
// stale silently. This one cannot:
//
//   - COMPLETE: chi.Walk finds every POST/PUT/PATCH/DELETE (and the rest of
//     the non-GET verbs) under the prefixes below; one this table does not
//     classify fails the test, so a new endpoint has to be given a
//     permission — or a written reason it needs none — to merge.
//   - NOT STALE: an entry whose route no longer exists fails too.
//   - PROVEN where it can be: a route gated by handlers.RequirePermission is
//     fired by a user with exactly that permission denied, and must answer
//     the structured permission_denied naming it. The gate runs before the
//     body is read, so the probe needs no valid body.
//
// Handler-checked routes decide the permission from the request (create vs
// modify, a download vs a drop link, the op's kind), so a body-less probe
// cannot reach the check; handlers/perm_enforce_test.go drives each of them
// with a real request instead.
//
// The admin area is not listed: /api/admin is RequireAdmin or, per route,
// RequireAdminPermission, and TestPermRouteTable_AdminAreaClosedToPlainUsers
// proves that behaviourally over all of it.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// permRoutePrefixes are the signed-in product surfaces this table covers.
// Public link pages (/p, /s, /d, /u), the protocol servers (/dav, /s3) and
// /metrics are outside: the first have no account behind the request, the
// protocols are phase 3, and /metrics is RequireAdmin.
var permRoutePrefixes = []string{"/api/files/", "/api/ai/", "/api/auth/", "/api/oauth/", "/api/tokens", "/api/me/", "/api/notifications/", "/api/sharex/", "/api/uploads"}

type permRoute struct {
	// route is a permission checked by handlers.RequirePermission before the
	// handler runs — proven below.
	route perm.Perm
	// handler names what the handler checks itself (documentation; proven
	// in handlers/perm_enforce_test.go).
	handler string
	// exempt is why no permission applies.
	exempt string
}

func gated(p perm.Perm) permRoute      { return permRoute{route: p} }
func inHandler(s string) permRoute     { return permRoute{handler: s} }
func exemptBecause(s string) permRoute { return permRoute{exempt: s} }

const (
	whyOwnState     = "the caller's own bookkeeping (preferences, stars, recents, notification state) — no file and no one else is touched"
	whyWithdraw     = "withdrawing or deleting one's own credential, link, comment or upload only narrows access, and must stay possible after the permission that created it is gone"
	whyAuthorised   = "continues an upload or operation that was authorised when it began"
	whyRead         = "a read sent as POST for its body; the folder grant (≥viewer) governs it"
	whySecurity     = "authentication and two-factor are never withheld by a permission"
	whyDocServer    = "the document server's save callback, authorised by its signed token for an editing session that files.modify opened (onlyoffice/config)"
	whyE2EHandshake = "the E2E key-escrow handshake — proves key possession, writes no file"
)

// permRouteTable classifies every state-changing route under permRoutePrefixes.
// The key is "METHOD pattern" as chi.Walk reports it; "* pattern" covers every
// method of a route mounted with Handle (the MCP endpoint).
var permRouteTable = map[string]permRoute{
	"POST /api/oauth/register":  exemptBecause("public, bounded OAuth dynamic client registration; no account credential is accepted or issued"),
	"POST /api/oauth/authorize": inHandler("a live browser session, one-use CSRF-bound consent, access.api, ai.use and the self-service scope ceiling"),
	"POST /api/oauth/token":     inHandler("a client-bound PKCE code or rotating refresh token; current account, access.api, ai.use and scope ceiling are rechecked"),
	"POST /api/oauth/revoke":    exemptBecause(whyWithdraw),
	// ── the agent API: ai.use for the whole of /api/ai (the group gate) ──
	"* /api/ai/mcp":              gated(perm.AIUse),
	"POST /api/ai/delete":        gated(perm.AIUse),
	"POST /api/ai/mkdir":         gated(perm.AIUse),
	"POST /api/ai/move":          gated(perm.AIUse),
	"POST /api/ai/share":         gated(perm.AIUse),
	"POST /api/ai/tags":          gated(perm.AIUse),
	"POST /api/ai/unshare":       gated(perm.AIUse),
	"POST /api/ai/unzip":         gated(perm.AIUse),
	"POST /api/ai/upload":        gated(perm.AIUse),
	"POST /api/ai/upload/ticket": gated(perm.AIUse),
	"POST /api/ai/zip":           gated(perm.AIUse),
	// The explorer's operations (handlers/ai_doors.go): the group gate here,
	// and inside, the permission the explorer's own route checks - its
	// handler runs (plugins.run before an app's action; files.create /
	// files.modify / share.upload_links in the handlers).
	"POST /api/ai/copy":              gated(perm.AIUse),
	"POST /api/ai/apps/run":          gated(perm.AIUse),
	"POST /api/ai/convert":           gated(perm.AIUse),
	"POST /api/ai/ops/{id}/cancel":   gated(perm.AIUse),
	"POST /api/ai/trash/restore":     gated(perm.AIUse),
	"POST /api/ai/versions/restore":  gated(perm.AIUse),
	"POST /api/ai/versions/snapshot": gated(perm.AIUse),
	"POST /api/ai/archive/create":    gated(perm.AIUse),
	"POST /api/ai/archive/extract":   gated(perm.AIUse),
	"POST /api/ai/share/request":     gated(perm.AIUse),
	// Rules (ai_doors_rules.go): what each action needs is asked inside.
	"POST /api/ai/rules":             gated(perm.AIUse),
	"POST /api/ai/rules/preview":     gated(perm.AIUse),
	"POST /api/ai/rules/{id}/state":  gated(perm.AIUse),
	"POST /api/ai/rules/{id}/delete": gated(perm.AIUse),
	// The bell, a star, comments, item permissions (ai_doors_people.go):
	// comments.write and share.users are asked inside, by the handlers the
	// explorer's routes run.
	"POST /api/ai/notifications/read":      gated(perm.AIUse),
	"POST /api/ai/star":                    gated(perm.AIUse),
	"POST /api/ai/comments":                gated(perm.AIUse),
	"POST /api/ai/comments/{id}/delete":    gated(perm.AIUse),
	"POST /api/ai/permissions":             gated(perm.AIUse),
	"POST /api/ai/permissions/{id}/revoke": gated(perm.AIUse),

	// ── own account and credentials ──
	"POST /api/auth/login":                  exemptBecause(whySecurity),
	"POST /api/auth/handoff":                exemptBecause("the tenant's-address half of a sign-in typed on the platform's address: a one-use ticket bound to one account and this host becomes the session (multi-tenant realms)"),
	"POST /api/auth/register":               exemptBecause("open registration (task #400): there is no account yet to hold a permission; the administrator's switch, the network limit and the bot check decide"),
	"POST /api/auth/register/verify":        exemptBecause("the link a sign-up mails (task #400): a signed one-use token and the password of the sign-up, before the account may sign in"),
	"POST /api/auth/logout":                 exemptBecause(whySecurity),
	"POST /api/auth/totp/enroll":            exemptBecause(whySecurity),
	"POST /api/auth/totp/verify":            exemptBecause(whySecurity),
	"POST /api/auth/totp/disable":           exemptBecause(whySecurity),
	"POST /api/auth/desktop/exchange":       exemptBecause("the desktop app's PKCE exchange, before any session exists; access.desktop is checked at /complete"),
	"POST /api/auth/desktop/complete":       gated(perm.AccessDesktop),
	"POST /api/auth/device/start":           gated(perm.AccessDesktop),
	"POST /api/auth/device/{id}/allow":      gated(perm.AccessDesktop),
	"DELETE /api/auth/device/{id}":          exemptBecause("ends the caller's own QR code; mints nothing"),
	"POST /api/auth/device/claim":           exemptBecause("a phone's first request, before any session exists: a one-time ticket from the QR; mints nothing"),
	"POST /api/auth/device/exchange":        exemptBecause("the phone's PKCE exchange, before any session exists; access.desktop is asked at /start, at /allow and again at /confirm; mints nothing"),
	"POST /api/auth/device/confirm":         exemptBecause("the phone's PKCE proof again: the key it was handed is made; the account, access.desktop and the browser session are looked at before"),
	"POST /api/auth/device/leave":           exemptBecause("the phone's no, proved by its PKCE verifier; mints nothing"),
	"POST /api/auth/connect/exchange":       exemptBecause("an app's PKCE exchange (the desktop exchange by another name), before any session exists; the permission of the grant is asked at /complete and again here before the token is minted"),
	"POST /api/auth/connect/complete":       inHandler("access.api for a grant delivered by redirect, access.desktop for one by deep link (handlers/desktop_auth.go)"),
	"POST /api/auth/connect/check":          inHandler("access.api: the consent step of an app connected by redirect; parks and mints nothing (handlers/desktop_auth.go)"),
	"PATCH /api/auth/profile":               gated(perm.AccountEdit),
	"POST /api/auth/profile/email/verify":   gated(perm.AccountEdit),
	"POST /api/auth/profile/email/confirm":  gated(perm.AccountEdit),
	"DELETE /api/auth/profile/email":        gated(perm.AccountEdit),
	"POST /api/auth/account/check":          exemptBecause("writes nothing: says whether an address or a username would be accepted, in the save's words; whether one is taken is told only where the save would tell it (handlers/account_check.go)"),
	"POST /api/auth/password":               gated(perm.AccountEdit),
	"POST /api/auth/s3-keys":                gated(perm.AccessS3),
	"POST /api/auth/s3-keys/{id}/state":     gated(perm.AccessS3),
	"DELETE /api/auth/s3-keys/{id}":         exemptBecause(whyWithdraw),
	"POST /api/auth/ssh-keys":               gated(perm.AccessSFTP),
	"POST /api/auth/ssh-keys/{id}/state":    gated(perm.AccessSFTP),
	"DELETE /api/auth/ssh-keys/{id}":        exemptBecause(whyWithdraw),
	"POST /api/auth/nfs-exports":            gated(perm.AccessNFS),
	"POST /api/auth/nfs-exports/{id}/state": gated(perm.AccessNFS),
	"DELETE /api/auth/nfs-exports/{id}":     exemptBecause(whyWithdraw),
	"POST /api/tokens":                      gated(perm.AccessAPI),
	"PATCH /api/tokens/{id}":                gated(perm.AccessAPI),
	"DELETE /api/tokens/{id}":               exemptBecause(whyWithdraw),
	"DELETE /api/auth/token":                exemptBecause(whyWithdraw),
	"POST /api/auth/uploaders":              gated(perm.AccessAPI),
	"PATCH /api/auth/uploaders/{id}":        gated(perm.AccessAPI),
	"POST /api/auth/uploaders/{id}/key":     gated(perm.AccessAPI),
	"DELETE /api/auth/uploaders/{id}":       exemptBecause(whyWithdraw),
	"POST /api/uploads":                     inHandler("the uploader's owner: access.api, files.create in the uploader's folder, share.links on a public link - asked before the bytes land (handlers/uploads.go)"),
	"PUT /api/me/prefs/":                    exemptBecause(whyOwnState),
	"PUT /api/me/open-with/{ext}":           exemptBecause(whyOwnState),
	"DELETE /api/me/open-with/{ext}":        exemptBecause(whyOwnState),
	"DELETE /api/me/open-with/":             exemptBecause(whyOwnState),
	"PUT /api/me/recent":                    exemptBecause(whyOwnState),
	"PATCH /api/notifications/settings":     exemptBecause(whyOwnState),
	"POST /api/notifications/read-all":      exemptBecause(whyOwnState),
	"POST /api/notifications/{id}/read":     exemptBecause(whyOwnState),
	"POST /api/sharex/upload":               inHandler("files.create or files.modify on the file, share.links on its link (via the agent file operations)"),

	// Web Push (#191): this browser as one of the caller's own devices.
	"POST /api/notifications/push/subscriptions":        exemptBecause(whyOwnState),
	"DELETE /api/notifications/push/subscriptions/{id}": exemptBecause(whyOwnState),
	"POST /api/notifications/push/forget":               exemptBecause(whyOwnState),
	"POST /api/notifications/push/test":                 exemptBecause(whyOwnState),

	// ── the explorer ──
	"POST /api/files/manager":            inHandler("per action: newfolder/newfile/upload files.create (files.modify to replace), rename files.rename, move files.move, delete files.delete"),
	"PUT /api/files/upload/{id}":         exemptBecause(whyAuthorised),
	"POST /api/files/upload/{id}/commit": exemptBecause(whyAuthorised),
	"DELETE /api/files/upload/{id}":      exemptBecause(whyWithdraw),
	"POST /api/files/upload/begin":       inHandler("files.create, or files.modify when the target exists"),

	// The same staged upload in an operating system's own protocol.
	"POST /api/files/upload/resumable":        inHandler("files.create, or files.modify when the target exists"),
	"PATCH /api/files/upload/resumable/{id}":  exemptBecause(whyAuthorised),
	"DELETE /api/files/upload/resumable/{id}": exemptBecause(whyWithdraw),
	"POST /api/files/save-text":               inHandler("files.modify, or files.create for a new file"),
	"POST /api/files/onlyoffice/config":       inHandler("files.modify for edit mode; without it the document opens read-only"),
	"POST /api/files/onlyoffice/callback":     exemptBecause(whyDocServer),
	"POST /api/files/onlyoffice/session":      inHandler("files.modify for an answer (mine / theirs); asking whether the session is current needs view"),
	"POST /api/files/copy":                    inHandler("files.create at the destination"),
	"POST /api/files/move":                    inHandler("files.move at the source and the destination"),
	"POST /api/files/delete":                  inHandler("files.delete"),
	"POST /api/files/ops":                     inHandler("per kind: move files.move, delete files.delete, copy files.create at the destination"),
	"POST /api/files/ops/{id}/cancel":         exemptBecause(whyWithdraw),
	"POST /api/files/ops/{id}/pause":          exemptBecause("pause a visible transfer without writing files"),
	"POST /api/files/ops/{id}/resume":         inHandler("recheck copy or move permissions before replay"),
	"POST /api/files/ops/{id}/retry":          inHandler("recheck copy or move permissions before replay"),
	"POST /api/files/manager/restore":         inHandler("files.create where the file came from"),
	// #259: whether entries of the caller's own trash listing hold the bytes
	// of a sha256 - a read sent as POST for its body, judged by the listing's
	// own rule (trashListKeep); nothing changes, nothing of an entry returns.
	"POST /api/files/manager/trash/same":    exemptBecause(whyRead),
	"POST /api/files/manager/tags/":         gated(perm.FilesTag),
	"POST /api/files/manager/tags/suggest":  gated(perm.FilesTag),
	"POST /api/files/manager/star/":         exemptBecause(whyOwnState),
	"POST /api/files/manager/recent/":       exemptBecause(whyOwnState),
	"PUT /api/files/manager/view-prefs/":    exemptBecause(whyOwnState),
	"POST /api/files/versions/restore":      inHandler("files.modify"),
	"POST /api/files/versions/snapshot":     inHandler("files.modify"),
	"POST /api/files/archive/list":          exemptBecause(whyRead),
	"POST /api/files/archive/extract":       inHandler("files.create at the destination"),
	"POST /api/files/archive/add":           inHandler("files.modify on an existing archive, files.create on a new one"),
	"POST /api/files/archive/download":      inHandler("files.download on every member"),
	"POST /api/files/archive/create":        inHandler("files.create at the destination, files.download on every selected item"),
	"POST /api/files/drafts/":               inHandler("files.create in the folder the draft is meant for (planNewDoc)"),
	"POST /api/files/drafts/{key}/save":     inHandler("files.create on the name it is saved as"),
	"DELETE /api/files/drafts/{key}":        exemptBecause("discards the caller's own unsaved draft (ownDraft) into their trash — no stored or shared file is touched"),
	"POST /api/files/e2e/cleanup":           inHandler("files.purge when versions or trash entries are removed; dropping caches needs none"),
	"POST /api/files/e2e/purge-original":    inHandler("files.purge on the original; its owner or an administrator, and only once its encrypted copy is stored"),
	"POST /api/files/e2e/password-changed":  exemptBecause("kept for clients older than 0.54: answers and records nothing (the server records a password change itself from the key file it sees rewritten) — writes no file"),
	"POST /api/files/saved-searches":        exemptBecause("save a personal query, not a storage write"),
	"PUT /api/files/saved-searches/{id}":    exemptBecause("edit only the caller's saved query"),
	"DELETE /api/files/saved-searches/{id}": exemptBecause("remove only the caller's saved query"),
	"POST /api/files/search":                exemptBecause(whyRead),
	"POST /api/files/search/match":          exemptBecause("the explorer's \"Filter in this folder\" (#207): which of the names the caller sent answer the words - it reads no storage and returns only their indices"),
	"POST /api/files/ws-ticket":             exemptBecause("a realtime subscription ticket; each folder feed is checked for ≥viewer when joined"),
	"POST /api/files/e2e/escrow/challenge":  exemptBecause(whyE2EHandshake),
	"POST /api/files/e2e/escrow/used":       exemptBecause(whyE2EHandshake),
	"POST /api/files/e2e/allowed":           exemptBecause(whyRead),
	"POST /api/files/e2e/requests":          inHandler("files.encrypt where it is asked: e2epolicy.AnswerFor must answer `request` there (approval policy, the permission held, no approval waiting)"),
	// The vault (handlers/e2e_vault.go, docs/E2E-VAULT-FORMAT.md →
	// Permissions and tenancy): a write session can add, change and remove
	// anything inside, and the server cannot tell which.
	"POST /api/files/e2e/vault/create":       inHandler("files.create at the parent, and the encryption rule there (files.encrypt, an approval under the approval policy)"),
	"POST /api/files/conflict-copy":          inHandler("files.create on the copy, which the caller has just made"),
	"POST /api/files/locks":                  inHandler("files.modify on the file, files.create where there is none yet"),
	"POST /api/files/locks/renew":            inHandler("what taking the lock asked, again; without it the lock ends"),
	"POST /api/files/locks/release":          exemptBecause(whyWithdraw),
	"POST /api/files/locks/break":            inHandler("the lock's holder, the file's or the folder's owner, or an administrator of its tenant"),
	"POST /api/files/e2e/vault/lock":         inHandler("files.create, files.modify and files.delete at the vault folder"),
	"POST /api/files/e2e/vault/lock/renew":   inHandler("files.create, files.modify and files.delete at the vault folder"),
	"POST /api/files/e2e/vault/lock/release": exemptBecause(whyWithdraw),
	"POST /api/files/e2e/vault/lock/break":   inHandler("the vault folder's owner or an administrator of its tenant"),
	"PUT /api/files/e2e/vault/pack":          inHandler("files.create, files.modify and files.delete at the vault folder, and the write lock's token"),
	"PUT /api/files/e2e/vault/index":         inHandler("files.create, files.modify and files.delete at the vault folder, and the write lock's token"),
	"POST /api/files/e2e/vault/delete":       inHandler("files.create, files.modify and files.delete at the vault folder, and the write lock's token"),
	"PUT /api/files/e2e/vault/prefs":         exemptBecause(whyOwnState),

	// ── sharing and collaboration ──
	"POST /api/files/share":                                 inHandler("share.links, or share.upload_links for a drop link"),
	"DELETE /api/files/share/{id}":                          exemptBecause(whyWithdraw),
	"POST /api/files/permissions":                           inHandler("share.users (and owner level on the item)"),
	"PATCH /api/files/permissions/{id}":                     inHandler("share.users"),
	"DELETE /api/files/permissions/{id}":                    inHandler("share.users"),
	"PATCH /api/files/permissions/groups/{id}":              inHandler("share.users"),
	"DELETE /api/files/permissions/groups/{id}":             inHandler("share.users"),
	"POST /api/files/permissions/invite":                    inHandler("share.users"),
	"POST /api/files/permissions/share-mail":                inHandler("share.links"),
	"POST /api/files/short-links":                           inHandler("a link the caller may mail (mailableShare: its creator or an administrator, and share.links on its item today), and the shortener app's own permission (link_shortener.requires)"),
	"POST /api/files/comments":                              gated(perm.CommentsWrite),
	"DELETE /api/files/comments/{id}":                       exemptBecause(whyWithdraw),
	"POST /api/files/plugins/actions/{plugin}/{action}/run": gated(perm.PluginsRun),
	"POST /api/files/plugins/views/{plugin}/{view}/event":   gated(perm.PluginsRun),
	"POST /api/files/plugins/ui/{plugin}/{view}/call":       gated(perm.PluginsRun),
	"PUT /api/files/plugins/ui/{plugin}/{view}/save":        gated(perm.PluginsRun),
	// Editing together (routes.go, handlers/coedit.go): the whole
	// …/coedit group sits behind plugins.run, its writes ask `write` of
	// a token on top.
	"POST /api/files/plugins/ui/{plugin}/{view}/coedit/join":             gated(perm.PluginsRun),
	"POST /api/files/plugins/ui/{plugin}/{view}/coedit/{sid}/append":     gated(perm.PluginsRun),
	"POST /api/files/plugins/ui/{plugin}/{view}/coedit/{sid}/lease":      gated(perm.PluginsRun),
	"POST /api/files/plugins/ui/{plugin}/{view}/coedit/{sid}/key":        gated(perm.PluginsRun),
	"POST /api/files/plugins/ui/{plugin}/{view}/coedit/{sid}/ticket":     gated(perm.PluginsRun),
	"POST /api/files/plugins/ui/{plugin}/{view}/coedit/{sid}/leave":      gated(perm.PluginsRun),
	"PUT /api/files/plugins/ui/{plugin}/{view}/coedit/{sid}/blob/{name}": gated(perm.PluginsRun),

	// Editing a text together (handlers/coedit_text.go): filex's own editor,
	// so no app permission; the file's own is asked.
	"POST /api/files/coedit/join":               inHandler("a member writes with files.modify on the file, asked again every 15 s; without it they read along"),
	"POST /api/files/coedit/{sid}/append":       inHandler("the member's own token; files.modify at the join and every 15 s"),
	"POST /api/files/coedit/{sid}/key":          inHandler("the member's own token; files.modify at the join and every 15 s"),
	"POST /api/files/coedit/{sid}/ticket":       exemptBecause("a new ticket for the member's own socket - the rights were asked at the join and are asked again while it is open"),
	"POST /api/files/coedit/{sid}/leave":        exemptBecause(whyWithdraw),
	"PUT /api/files/coedit/{sid}/save":          inHandler("files.modify on the session's file; files.create for a conflict copy"),
	"PUT /api/files/coedit/{sid}/blob/{name}":   inHandler("the member's own token; files.modify at the join and every 15 s"),
	"POST /api/files/coedit/rekey/ask":          inHandler("files.modify on the encrypted folder"),
	"POST /api/files/coedit/rekey/close":        inHandler("files.modify on the encrypted folder"),
	"POST /api/files/coedit/rekey/end":          inHandler("files.modify on the encrypted folder"),
	"POST /api/files/coedit/rekey/{sid}/reseal": inHandler("files.modify on the session's file"),

	// ── rules (handlers/rules.go) ──
	"POST /api/files/rules":             inHandler("what each action needs in its folder (files.move, files.delete, files.create, files.tag), asked at the save and again for every file"),
	"PUT /api/files/rules/{id}":         inHandler("what each action needs in its folder, asked at the save and again for every file"),
	"POST /api/files/rules/{id}/enable": inHandler("asked again for every file, as the owner is then (rules_do.go)"),
	"POST /api/files/rules/{id}/run":    inHandler("asked again for every file, as the owner is then (rules_do.go)"),
	"POST /api/files/rules/preview":     exemptBecause("answers what a rule would do with files the caller sees; it changes nothing"),
	"POST /api/files/rules/{id}/pause":  exemptBecause(whyWithdraw),
	"DELETE /api/files/rules/{id}":      exemptBecause(whyWithdraw),

	// ── import from another cloud (handlers/imports.go) ──
	"POST /api/files/imports":                         inHandler("files.create at the destination, asked again for every file (files.modify for one it replaces)"),
	"POST /api/files/imports/{id}/run":                inHandler("files.create at the destination, asked again for every file (files.modify for one it replaces)"),
	"POST /api/files/imports/connect":                 exemptBecause("signs the caller in at their own account on another server - no stored file is touched"),
	"POST /api/files/imports/connect/{key}":           exemptBecause("signs the caller in at their own account on another server - no stored file is touched"),
	"POST /api/files/imports/sources":                 exemptBecause("signs the caller in at their own account on another server - no stored file is touched"),
	"POST /api/files/imports/sources/{id}/disconnect": exemptBecause(whyWithdraw),
	"DELETE /api/files/imports/{id}":                  exemptBecause("removes one of the caller's own imports from their list - the files it brought stay"),

	// ── the AI assistant (handlers/assistant.go, task #269) ──
	// ai.assistant is asked inside, after the assistant is found on (off
	// answers 404 first), and every tool it runs asks that tool's own
	// permission as the person.
	"POST /api/files/assistant/chat":                      inHandler("ai.assistant; each tool the model calls asks its own permission, as the person"),
	"POST /api/files/assistant/conversations/{id}/decide": inHandler("ai.assistant; the approved tool asks its own permission, as the person"),
	"POST /api/files/assistant/conversations/{id}/undo":   inHandler("ai.assistant; the tool that puts it back asks its own permission, as the person"),
	"PUT /api/files/assistant/prefs":                      exemptBecause(whyOwnState),
	"DELETE /api/files/assistant/conversations":           exemptBecause("deletes the caller's own assistant conversations - nobody else's - and must stay possible after ai.assistant is taken away"),
	"DELETE /api/files/assistant/conversations/{id}":      exemptBecause("deletes one of the caller's own assistant conversations - nobody else's - and must stay possible after ai.assistant is taken away"),
}

// walkStateChanging returns every non-GET route under the covered prefixes,
// collapsing a route registered for many methods (Handle) to "* pattern".
func walkStateChanging(t *testing.T, routes chi.Routes) []string {
	t.Helper()
	byPattern := map[string][]string{}
	require.NoError(t, chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		switch method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			return nil
		}
		if strings.HasPrefix(route, "/api/ai/admin") {
			return nil
		}
		for _, p := range permRoutePrefixes {
			if strings.HasPrefix(route, p) || route == strings.TrimSuffix(p, "/") {
				byPattern[route] = append(byPattern[route], method)
				return nil
			}
		}
		return nil
	}))
	var out []string
	for route, methods := range byPattern {
		// Handle registers every method chi knows; a route that answers
		// TRACE is a Handle, not a set of hand-picked verbs.
		if len(methods) > 4 {
			out = append(out, "* "+route)
			continue
		}
		for _, m := range methods {
			out = append(out, m+" "+route)
		}
	}
	sort.Strings(out)
	return out
}

func TestPermRouteTable_EveryRouteIsClassified(t *testing.T) {
	srv, _, _ := testutil.NewTestServer(t)
	routes, ok := srv.Config.Handler.(chi.Routes)
	require.True(t, ok, "the router is no longer a chi.Routes, and this test walks it")
	walked := walkStateChanging(t, routes)
	require.Greater(t, len(walked), 60, "chi.Walk found %d routes (85 the day this was written); the walk broke", len(walked))

	seen := map[string]bool{}
	for _, k := range walked {
		seen[k] = true
		entry, ok := permRouteTable[k]
		if !assert.True(t, ok, "%s is not in permRouteTable: give it the permission it checks (or a written reason it needs none)", k) {
			continue
		}
		set := 0
		if entry.route != "" {
			set++
			assert.True(t, perm.Known(entry.route), "%s: unknown permission %q", k, entry.route)
		}
		if entry.handler != "" {
			set++
		}
		if entry.exempt != "" {
			set++
		}
		assert.Equal(t, 1, set, "%s must be exactly one of gated / inHandler / exemptBecause", k)
	}
	for k := range permRouteTable {
		assert.True(t, seen[k], "permRouteTable lists %s, which the router no longer has — remove the entry", k)
	}
}

// TestPermRouteTable_GatedRoutesRefuse proves every gated(...) entry: a user
// with exactly that permission denied gets permission_denied naming it.
func TestPermRouteTable_GatedRoutesRefuse(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	ctx := context.Background()
	const email, pw = "perm-route-probe@test.local", "TestUserPass!1"
	testutil.SeedRegularUser(t, store, email, pw)
	u, err := store.GetUserByEmail(ctx, email)
	require.NoError(t, err)

	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	session := &http.Client{Jar: jar}
	testutil.LoginAs(t, srv, session, email, pw)
	// /api/ai authenticates by token only.
	token := issueProbeToken(t, store, u.ID, "read,write,delete,mcp")

	var keys []string
	for k := range permRouteTable {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	proven := 0
	for _, k := range keys {
		entry := permRouteTable[k]
		if entry.route == "" {
			continue
		}
		method, pattern, _ := strings.Cut(k, " ")
		if method == "*" {
			method = http.MethodPost
		}
		t.Run(k, func(t *testing.T) {
			require.NoError(t, store.SetUserPermissionOverrides(ctx, u.ID, map[string]string{string(entry.route): model.PermDeny}, nil))
			perm.Invalidate()

			req, err := http.NewRequest(method, srv.URL+concretePath(pattern), strings.NewReader("{}"))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			client := session
			if strings.HasPrefix(pattern, "/api/ai/") {
				req.Header.Set("X-Filex-Token", token)
				client = http.DefaultClient
			}
			resp, err := client.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			var body map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&body)
			require.Equal(t, http.StatusForbidden, resp.StatusCode, "%s with %s denied: %v", k, entry.route, body)
			assert.Equal(t, "permission_denied", body["error"], k)
			assert.Equal(t, string(entry.route), body["permission"], k)
		})
		proven++
	}
	require.NoError(t, store.SetUserPermissionOverrides(ctx, u.ID, nil, nil))
	require.Greater(t, proven, 20, "only %d gated routes were proven", proven)
}

// TestPermRouteTable_AdminAreaClosedToPlainUsers: a plain user with no admin
// permission is refused at every state-changing /api/admin route — whichever
// half of the admin area it lives in.
func TestPermRouteTable_AdminAreaClosedToPlainUsers(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	const email, pw = "perm-admin-probe@test.local", "TestUserPass!1"
	testutil.SeedRegularUser(t, store, email, pw)
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	session := &http.Client{Jar: jar}
	testutil.LoginAs(t, srv, session, email, pw)

	routes := srv.Config.Handler.(chi.Routes)
	var probed int
	require.NoError(t, chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.HasPrefix(route, "/api/admin/") {
			return nil
		}
		req, err := http.NewRequest(method, srv.URL+concretePath(route), strings.NewReader("{}"))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		resp, err := session.Do(req)
		require.NoError(t, err)
		resp.Body.Close()
		assert.Equal(t, http.StatusForbidden, resp.StatusCode, "%s %s answered a plain user", method, route)
		probed++
		return nil
	}))
	require.Greater(t, probed, 100, "only %d /api/admin routes walked (125 the day this was written); the walk broke", probed)
}
