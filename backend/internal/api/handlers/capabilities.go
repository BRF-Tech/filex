package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/aisearch"
	"github.com/brf-tech/filex/backend/internal/archivecli"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/auth/drivers/multioidc"
	"github.com/brf-tech/filex/backend/internal/capability"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/drafts"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/e2epolicy"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/newdoc"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/tenanturl"
	"github.com/brf-tech/filex/backend/internal/thumb"
	"github.com/brf-tech/filex/backend/internal/wasmplugin"
)

// Capabilities exposes /api/capabilities.
type Capabilities struct {
	Service *capability.Service
	// Store + MultiTenant power the per-tenant branding block: in multi-tenant
	// mode the (pre-auth, host-resolved) capabilities answer carries only THIS
	// host's tenant identity — never the existence of other tenants
	// (docs/MULTI-TENANCY.md §12 + isolation checklist).
	Store       db.Store
	MultiTenant bool
	// Mail, when wired, answers whether outgoing mail can be sent right now
	// (configured and verified). Published as `mail.ready`, a boolean with no
	// host in it. Nil = the field is absent and clients keep offering mail.
	Mail interface {
		Ready(ctx context.Context) bool
	}
	/* kimlik:e3 cloud */
	// CloudEnabled mirrors FILEX_CLOUD (set by BuildRouter only when the flag
	// is on). While false — the default — the capabilities payload carries NO
	// cloud field at all, keeping the flag-off wire format byte-identical.
	CloudEnabled bool
	// AppDocs lists the rows the running apps add to the "New" menu
	// (`new_documents`). Told to a signed-in person only: which apps an
	// instance runs is not a property of the build. Nil = none.
	AppDocs func(r *http.Request) []newdoc.Type
	// ShortLinks answers whether this caller is offered "Get short link"
	// (short_links.go): a shortener app runs and the caller holds its
	// permission. Told to a signed-in person only. Nil = never.
	ShortLinks func(r *http.Request) bool
	/* wiring:e2 */
	// E2EEscrow is the installation escrow PUBLIC key, or nil when escrow is
	// off. It is published deliberately: the browser needs it to wrap a new
	// encrypted folder's master key to the operator, and a user about to
	// create such a folder is entitled to know, before they create it, that
	// their operator holds a second key to it.
	E2EEscrow *e2e.EscrowKey
	// E2EPolicy answers `e2e_policy`: whether the caller's tenant may use
	// encryption at all, and its policy (internal/e2epolicy). Nil publishes
	// nothing, which is what a server from before the policy said.
	E2EPolicy *e2epolicy.Service
	// E2EVault is FILEX_E2E_VAULT: published as `e2e_vault`, always, true
	// only on a server that serves the vault API (/api/files/e2e/vault). A
	// client offers encryption level 3 only there
	// (docs/E2E-VAULT-FORMAT.md → Audit and events).
	E2EVault bool
	// FileLocks is FILEX_FILE_LOCKS: published as `file_locks`, always. A
	// mounted drive asks for locks only where it is true.
	FileLocks bool
	// Tenants + PublicURLSet feed `public_url`: the address this deployment is
	// reached at, for the connection guides (see Get). Zero values publish
	// nothing, which is what every test that builds this handler by hand gets.
	Tenants      tenanturl.Resolver
	PublicURLSet bool
	// Archive publishes the non-sensitive creation policy used by the explorer
	// so the create dialog honours the operator's configured default.
	Archive *archivecli.Service
	// SSO lists the sign-in page's SSO buttons for the address asked on (the
	// tenant it names, else the platform's own): `auth_sso` [{id, label}].
	// Nil = the field is absent and the page keeps its one button from
	// `auth_drivers` (docs/TENANT-ADMIN.md).
	SSO func(r *http.Request) []ssoMethod
	// Registration answers whether the sign-in page offers a sign-up on the
	// address asked on (handlers.Registration.Open): `registration` {open}.
	// Nil: closed.
	Registration func(r *http.Request) bool
	// Queued names the changes this server runs as jobs of its operations queue
	// when asked with `queued=1`: "rename" on POST /api/files/manager?action=rename,
	// "restore" on POST /api/files/manager/restore, "purge" on
	// DELETE /api/admin/trash/{id}; and "rename-batch", the bulk rename, which
	// is always one. Published as `queued`;
	// empty publishes nothing, and the explorer changes inside the request as
	// it always did.
	Queued []string
	// ACL resolves the permission rules binding the caller, for
	// `share_link_max_days` (linkCeilingDays). Nil = the install's ceiling
	// alone, which is what every test that builds this handler by hand gets.
	ACL *acl.Resolver
	// PushKinds are the kinds of device push notifications reach here
	// (notify.PushKinds): `push_kinds`. Nil publishes nothing.
	PushKinds []string

	// ResumableUpload is the draft interop version of the resumable upload
	// (upload_resumable.go): `resumable_upload`. "" publishes nothing.
	ResumableUpload string
	// Assistant answers `assistant` (task #269): the AI assistant's state
	// for the caller and whether the explorer draws its button. Nil = the
	// field is absent, and no client draws one.
	Assistant *Assistant
	// Imports answers `imports`: the explorer offers "Import from another
	// cloud" to this caller. Nil = the field is absent.
	Imports *Imports
	// Rules answers `rules`: this caller makes rules (handlers/rules.go).
	// Nil = the field is absent.
	Rules *Rules
	// AISearch answers `ai_search`: whether search by meaning and tag
	// suggestions are on. Nil = absent, and no client offers either.
	AISearch *aisearch.Service
}

// NewCapabilities constructs a Capabilities handler.
func NewCapabilities(svc *capability.Service, store db.Store, multiTenant bool) *Capabilities {
	return &Capabilities{Service: svc, Store: store, MultiTenant: multiTenant}
}

// Get returns the runtime feature snapshot.
//
// We emit BOTH the rich nested shape (filex-core admin SPA) AND a flat
// alias set (legacy embed.js + filex-core SFC fallback expected:
// `ffmpeg / ghostscript / max_chunk_mb / upload_limit_mb / onlyoffice_url /
// drawio_url`). Cheap to ship both - keeps the SFC happy without breaking
// the existing admin UI bindings.
//
// ⚠ 0.50: no `libreoffice` any more. LibreOffice left the images and the
// office engine is the connected OnlyOffice Document Server, so a flag named
// after a program filex never runs could only ever be false - a reader would
// take it for "office documents cannot be previewed or converted here".
func (h *Capabilities) Get(w http.ResponseWriter, r *http.Request) {
	c, err := h.Service.Get(r.Context())
	if err != nil {
		writeInternal(w, r, "Get", err)
		return
	}

	// Build flat aliases.
	const mb = int64(1024 * 1024)
	flat := map[string]any{
		"ffmpeg":       c.Thumbs.Video,
		"imagemagick":  c.Thumbs.ImageMagick,
		"heic":         c.Thumbs.HEIC,
		"ghostscript":  c.Thumbs.PDF,
		"max_chunk_mb": int64(0),
		"upload_limit_mb": func() int64 {
			if c.MaxUploadSize <= 0 {
				return 0
			}
			return c.MaxUploadSize / mb
		}(),
		"onlyoffice_url": "",
		"drawio_url":     "",
	}
	if c.ChunkSize > 0 {
		flat["max_chunk_mb"] = c.ChunkSize / mb
	}
	if oo, ok := c.External["onlyoffice"]; ok && oo.Enabled {
		flat["onlyoffice_url"] = oo.URL
	}
	if dr, ok := c.External["drawio"]; ok && dr.Enabled {
		flat["drawio_url"] = dr.URL
	}

	// Folders show their pictures (the folder card, and the list on a resting
	// pointer) unless an administrator turned it off: read per request, so an
	// explorer loaded after the change follows it (docs/thumbnails.md).
	flat["folder_previews"] = thumb.FolderPreviewsSetting.Resolve(r.Context(), h.Store)

	// Marshal the rich snapshot to a generic map so we can layer the
	// flat aliases on top (no struct tag wrestling).
	raw, _ := json.Marshal(c)
	merged := map[string]any{}
	_ = json.Unmarshal(raw, &merged)
	for k, v := range flat {
		// Don't clobber an existing nested field of the same name.
		if _, exists := merged[k]; !exists {
			merged[k] = v
		}
	}

	// ⚠ An anonymous caller is told WHETHER a capability is on, never WHERE it
	// lives. Measured on the public demo (2026-09-07): an unauthenticated GET
	// /api/files/capabilities answered 200 carrying
	// `"url":"https://docs.example.com"` — the operator's internal OnlyOffice host,
	// handed to anyone who asked. Not a demo bug: every install leaks whatever
	// its operator configured.
	//
	// The endpoint stays public on purpose (docs/INTEGRATION.md: embedders
	// probe it before they log in), and every consumer that needs a HOST is
	// behind a login already — the drawio iframe only opens on a file the
	// caller can already read, and OnlyOffice's real host
	// arrives from the authenticated POST /api/files/onlyoffice/config
	// (`documentServerUrl`), never from here. So the hostnames travel with the
	// credential and the booleans travel without one.
	if anonymousCaller(r) {
		redactExternalHosts(merged)
	}

	// The multi-tenant mode IN FORCE (internal/tenancy): the one answer every
	// screen reads to decide whether anything about tenants or realms is
	// drawn at all (web composables/useTenancy). Always present, true or
	// false, so a client never has to guess from the absence of `realm`. A
	// change saved on Admin → Multi-tenant mode shows here after the restart
	// that puts it in force, never before: the screens follow what the server
	// enforces.
	merged["multi_tenant"] = h.MultiTenant
	// The vault level (encryption level 3): true only where its API answers.
	// Always present, so a client never guesses from an absence.
	merged["e2e_vault"] = h.E2EVault
	merged["file_locks"] = h.FileLocks
	// An app granted files:e2e-plaintext may be offered a file of an unlocked
	// encrypted folder (filex 0.56, app_ui_e2e.go): the administrator's switch
	// for every app, read per request like the doors read it. Always present;
	// the explorer offers no app there while it is false.
	merged["apps_e2e_plaintext"] = wasmplugin.E2EPlaintextSetting.Resolve(r.Context(), h.Store)
	// A PDF's preview has a path of its own, the one API path filex's pages may
	// frame (GET /api/files/pdf/{name}, GitHub #124, manager_pdf.go). Always
	// true here; an explorer talking to an older server finds it absent and
	// keeps the manager's preview URL, which that server still answers.
	merged["pdf_preview"] = true
	// A key ends itself (DELETE /api/auth/token, tokens_self.go RevokeSelf):
	// the desktop and phone apps' "Sign out" takes the key off the server
	// too (task #454). Always true here; an app talking to an older server
	// finds it absent, forgets the key on the device only and says where it
	// is still listed.
	merged["token_self_revoke"] = true
	// A phone connects from a QR code (/api/auth/device/*, device_pair.go).
	// Always true here; the phone app and the settings pane read its absence
	// as an older server, where a phone signs in by typing the address.
	merged["device_qr"] = true

	// The upload an operating system's own client can resume: its version.
	if h.ResumableUpload != "" {
		merged["resumable_upload"] = h.ResumableUpload
	}
	// The kinds of device POST /api/notifications/push/subscriptions takes,
	// and that a person's own API key may register one there: a phone app
	// talking to an older server finds this absent and says that server
	// cannot push to it. Whether push is switched ON is that endpoint's own
	// answer (`available`).
	if h.PushKinds != nil {
		merged["push_kinds"] = h.PushKinds
	}

	// Per-tenant branding: identify only the tenant this host belongs to.
	if h.MultiTenant && h.Store != nil {
		p, _ := h.Store.GetProviderByHost(r.Context(), multioidc.RequestHost(r))
		if p != nil {
			merged["tenant"] = map[string]any{"slug": p.Slug, "name": p.Name}
		}
		// The sign-in form's Realm field (docs/MULTI-TENANCY.md, Realms). Only
		// a multi-tenant install has one — a single-tenant answer carries no
		// `realm` at all. On a tenant's own address it arrives filled with that
		// tenant's realm and locked (the address already says which tenant); on
		// the platform's address it is empty and free.
		realm := map[string]any{"enabled": true, "locked_realm": nil}
		if lr := p.LoginRealm(); lr != "" {
			realm["locked_realm"] = lr
		}
		merged["realm"] = realm
	}
	if h.SSO != nil {
		merged["auth_sso"] = h.SSO(r)
	}
	// Open registration (task #400): the sign-in page shows "Create an
	// account" only when this says so, and the sign-up endpoint refuses on
	// the same answer.
	merged["registration"] = map[string]any{"open": h.Registration != nil && h.Registration(r)}
	/* kimlik:e3 cloud */
	if h.CloudEnabled {
		merged["cloud"] = map[string]any{"enabled": true, "signup_url": "/api/cloud/signup"}
	}
	// The longest life a new share link may be given (0 = no ceiling). The
	// share dialog reads it to offer only expiries the server will honour,
	// instead of letting someone pick "30 days" and get 7.
	if h.Store != nil {
		merged["share_max_ttl_days"] = share.NewService(h.Store).MaxTTLDays(r.Context())
		// The CALLER's ceiling (0 = none): the install's, or the permission
		// rules binding them (ShareLinkMaxDays), whichever is shorter. The
		// share dialog derives its expiry choices from this one, so a person
		// held to 7 days is not offered 30 and then told it was cut.
		merged["share_link_max_days"] = linkCeilingDays(r.Context(), h.Store, h.ACL)
	}
	if h.Archive != nil {
		// ⚠ What this server can MAKE, not only what the policy allows: every
		// format but a plain ZIP needs 7-Zip, and so does a password. Offering
		// 7z on a server without it (the slim image, a desktop install) let
		// the dialog be filled in and then fail with PROVIDER_UNAVAILABLE.
		policy := h.Archive.Policy(r.Context())
		seven := h.Archive.SevenZipAvailable(r.Context())
		formats := make([]string, 0, len(policy.AllowedFormats))
		for _, f := range policy.AllowedFormats {
			if seven || f == "zip" {
				formats = append(formats, f)
			}
		}
		def := policy.DefaultFormat
		if !containsString(formats, def) {
			def = ""
			if len(formats) > 0 {
				def = formats[0]
			}
		}
		merged["archive"] = map[string]any{
			"enabled":         policy.Enabled,
			"default_format":  def,
			"allowed_formats": formats,
			"encryption":      seven,
		}
	}

	// Who is asking — a person, or an integration (migration 00030)?
	//
	// The explorer needs this to decide whether to draw the identity-bearing
	// surfaces (its own API keys, Recent, Starred, Shared with me). It cannot
	// work it out for itself: an API token authenticates AS its owner, so from
	// the browser's side a shared embed token and a person's own token look
	// identical, and in the embeds we run ONE proxy-injected token serves every
	// visitor.
	//
	// The field is caller_KIND, not token_kind, because the answer must cover
	// the cookie/OIDC case too — a session has no token at all, and it is
	// always a person. Same reason the fallback is "user": /api/files/
	// capabilities is a public route, so an anonymous pre-login fetch (the
	// share and drop pages make one) must not read as an app.
	//
	// ⚠ Suppression is per-KIND, never per-role. A viewer is still a person.
	callerKind := model.TokenKindUser
	if auth.TokenFrom(r.Context()).IsApp() {
		callerKind = model.TokenKindApp
	}
	merged["caller_kind"] = callerKind
	// Signed in here, not through a key: what only a person in a session may do
	// (confirming an address) is offered where the server would take it, and
	// elsewhere the settings say to open filex in the browser. Absent for
	// nobody: the admin app asks once, before anybody signs in.
	if auth.UserFrom(r.Context()) != nil {
		merged["caller_session"] = auth.TokenFrom(r.Context()) == nil
	}
	merged["caller_admin"] = h.callerCanConfigure(r)
	merged["caller_platform"] = h.callerInPlatform(r)
	// The AI assistant: `state` (on, off, not_configured), `permitted` (the
	// caller holds ai.assistant) and `button` - on, set up, not hidden by the
	// administrator, and permitted. A signed-in person's only; the explorer
	// draws the button from this and from nothing else.
	if h.Assistant != nil && auth.UserFrom(r.Context()) != nil {
		merged["assistant"] = h.Assistant.Capability(r.Context())
	}
	if h.Imports != nil && h.Imports.Offered(r.Context()) {
		merged["imports"] = true
	}
	if h.Rules != nil && h.Rules.Offered(r.Context()) {
		merged["rules"] = true
	}
	// The AI search: what the explorer offers - the "By meaning" scope of
	// the search and the Suggest button of the tags - and nothing about the
	// provider. A signed-in caller's only.
	if h.AISearch != nil && auth.UserFrom(r.Context()) != nil {
		l := h.AISearch.Config.Load(r.Context())
		merged["ai_search"] = map[string]any{
			"meaning": h.AISearch.CanIndex() && l.SearchOn(),
			"tags":    l.TagsOn(),
		}
	}
	// The person's own folder (the New accounts setting, task #400), as a
	// wire path: the explorer shows it by a name people read ("My folder")
	// while the storage keeps the uid it is named after. Absent: none.
	if home := homeFolderWire(r.Context(), h.Store); home != "" {
		merged["home_folder"] = home
	}
	// Other people's own folders the caller can see, wire path -> the
	// owner's name: the explorer shows the name, not the uid. Only folders
	// that appear to the caller (auth.HomeFoldersSeenBy); a signed-in
	// caller's only.
	if u := auth.UserFrom(r.Context()); u != nil && h.Store != nil && h.ACL != nil {
		if others := auth.HomeFoldersSeenBy(r.Context(), h.Store, h.ACL, u); len(others) > 0 {
			merged["home_folders"] = others
		}
	}
	if len(h.Queued) > 0 {
		merged["queued"] = h.Queued
	}
	// Can "Send by email" work at all? ⚠ A typed nil *mailer.Service inside
	// the interface is not == nil, so Ready is nil-safe itself.
	if h.Mail != nil {
		merged["mail"] = map[string]any{"ready": h.Mail.Ready(r.Context())}
	}

	/* wiring:e2 — say plainly whether this installation holds a second key.
	 * Fixed at install (FILEX_INSTALLATION_E2E_ESCROW_KEY) and immutable
	 * afterwards, so this answer never changes for a running installation. */
	esc := map[string]any{"enabled": false}
	if h.E2EEscrow != nil {
		esc = map[string]any{
			"enabled":    true,
			"kid":        h.E2EEscrow.KID,
			"alg":        e2e.EscrowAlg,
			"public_key": h.E2EEscrow.SPKI,
		}
	}
	merged["e2e_escrow"] = esc

	// Who may encrypt here (internal/e2epolicy): the caller's tenant ceiling
	// (`available`) and its policy. The explorer leaves every encryption door
	// out when `available` is false and asks per folder otherwise
	// (POST /api/files/e2e/allowed); the server decides either way. A
	// signed-in caller's only: a tenant's policy is not a property of the
	// build, and the login screen fetches this answer too.
	if pol, ok := h.e2ePolicy(r); ok {
		merged["e2e_policy"] = pol
	}

	// The document types a "New document" picker may offer, from the template
	// registry compiled into this binary (internal/newdoc).
	//
	// ⚠ It answers "can the SERVER make these bytes", not "can the client open
	// them". Each row carries a `requires` field naming the external service
	// its editor needs ("onlyoffice", "drawio", or empty for the built-in code
	// and markdown editors); the client crosses that against the `external`
	// block above and offers only what is satisfied. Splitting it this way is
	// what keeps a client from carrying its own hardcoded extension list —
	// which is the list that rots the moment the registry grows a type — and
	// what stops an install with no document server from offering a .docx
	// nobody there can then open.
	//
	// Published to anonymous callers too. It is a static property of the
	// build, identical on every install of this version, and names no host.
	types := newdoc.Types()
	if h.AppDocs != nil && auth.UserFrom(r.Context()) != nil && callerKind == model.TokenKindUser {
		types = append(types, h.AppDocs(r)...)
	}
	merged["newdoc_types"] = types
	if h.ShortLinks != nil && auth.UserFrom(r.Context()) != nil {
		merged["short_links"] = map[string]any{"available": h.ShortLinks(r)}
	}
	// What the dialog says when a family of those types is held back (#217),
	// in the reader's language: the CLIENT decides which family is missing
	// (only it knows whether it can reach the document server, and whether an
	// app's row makes the kind anyway), the server says it.
	merged["newdoc_withheld"] = newdocWithheld(langOf(r), merged["caller_admin"] == true)

	// Drafts (issue #71): New document makes a draft rather than the file,
	// for a caller who may keep them (draftsFor — a person acting for
	// themselves: not an app, not confined to a folder). Absent otherwise,
	// and absent on a server from before drafts: the explorer then creates
	// the file directly (action=newfile), as it always did.
	if h.Store != nil && draftsFor(r) {
		merged["drafts"] = map[string]any{"limit": drafts.Limit(r.Context(), h.Store)}
	}

	// Saved searches (#224) are the person's own, kept on their account, and
	// /api/files/saved-searches refuses everybody else by the same rule
	// (draftsFor). Said for every caller, true or false: an explorer told
	// false (an app token, a caller confined to a folder, nobody signed in)
	// never asks that endpoint and keeps the browser's own list, as it did
	// before the account kept one. An older server says nothing, which the
	// explorer reads as false.
	merged["saved_searches"] = h.Store != nil && draftsFor(r)

	// Dragging a folder or several rows out of a browser (#235) takes one
	// short-lived ZIP link (archive_drag.go). `max_paths` is the most rows one
	// link may name; above it the server answers 413, so the explorer does not
	// ask. Absent for nobody signed in (the link is minted for a session) and
	// on a server from before the drag ZIP: the explorer then asks for none.
	if !anonymousCaller(r) {
		merged["drag_zip"] = map[string]any{"max_paths": archiveMaxMembers}
	}

	// The address a client PROGRAM should be pointed at — the WebDAV URL, the
	// `filex mount` / rclone lines in the connection guides.
	//
	// ⚠⚠ The guides used to build it from where the PAGE was loaded (the
	// explorer's apiBase, else window.location.origin). That is right for the
	// admin SPA, which the same binary serves, and wrong for every host that
	// proxies /api to filex under its OWN origin: an embed inside another app
	// printed `https://<that app>/dav/`, an address that reaches the host, not
	// filex. It also disagreed with the same page's S3 endpoint and SFTP host,
	// which have always come from here.
	//
	// ⚠ Published only when it is TRUE: the operator set public_url, or this
	// request arrived on a tenant's own host. The built-in guess
	// (http://localhost:5212) is never announced — a guide that printed it
	// would send every client to the reader's own machine; with nothing here
	// the client falls back to the address it loaded from, as before.
	// It is not a secret (every share link carries it), so an anonymous caller
	// gets it too.
	configured := h.publicURLSet()
	if origin := h.Tenants.FromRequest(r); origin != "" && (configured || origin != h.Tenants.Fallback()) {
		merged["public_url"] = origin
	}
	// Said separately from the address itself, so the admin panel can put up a
	// sign when the operator never chose one: every share link and every mailed
	// link is then built on the built-in guess, and the person who finds out is
	// whoever receives the link (issue #32 — a compose file setting a variable
	// filex has never read, and links to localhost:5212 on a public host).
	//
	// "Configured" counts the address saved on the admin panel (task #408),
	// as much as FILEX_PUBLIC_URL or `public_url`: the sign comes down the
	// moment it is saved there.
	merged["public_url_configured"] = configured

	// The rules the clients used to keep copies of (capabilities_rules.go).
	h.publishRules(r, c, merged)

	writeJSON(w, http.StatusOK, merged)
}

// anonymousCaller reports that nothing on this request identified anybody.
//
// Both halves matter: a browser session arrives as a user (auth.AnnotateUser),
// an integration arrives as an API token (auth.AnnotateToken), and a token
// whose owner the session drivers also resolved shows up as both. Neither
// annotation ever rejects, so "anonymous" here means exactly "no usable
// credential was presented", not "authentication failed".
// callerCanConfigure reports whether this caller could SET UP a missing
// optional service — i.e. reach /admin/external and the admin settings.
//
// ⚠⚠ Why the explorer needs to know, and why it asks here rather than reading
// a role: the owner's rule for a service that is not configured (2026-09-21) is
// "disabled with a reason for administrators, hidden for everybody else". For
// a person who can fix it, a greyed "Open with ONLYOFFICE — set it up under
// External services" is useful; for everybody else it is a button that can
// never work and only invites a click. The explorer is embedded in hosts that
// know nothing about filex roles, so the answer comes from the server that
// enforces the admin routes, with the same three conditions they apply:
//
//   - an administrator account (`CallerMayAdminister`, which also refuses an
//     API token without the admin scope — a shared embed token is not a
//     person who can go and configure anything);
//   - in multi-tenant mode, the SUPERTENANT: the external services and the
//     instance settings are instance-wide and a tenant admin is refused them
//     (`requireSupertenant`, `allowSettingWrite`), so telling a tenant admin
//     to go and set up ONLYOFFICE would send them to a 403.
//
// It names nothing and grants nothing: it only decides which of two honest
// sentences the menu shows.
func (h *Capabilities) callerCanConfigure(r *http.Request) bool {
	return auth.CallerMayAdminister(r.Context()) && h.callerInPlatform(r)
}

// callerInPlatform reports whether this caller stands in the PLATFORM's
// scope: always on a single-tenant install, and on a multi-tenant one only
// for the supertenant's people. It is `requireSupertenant`'s question asked
// ahead of time, without the role - the admin menu offers a page about the
// instance (Protection, Plugins, the Queue...) to whoever passes it and the
// page's own rule, and leaves it out for a tenant's administrator, whom every
// call of that page would answer 403 (task #258).
//
// Like callerCanConfigure it names nothing and grants nothing.
func (h *Capabilities) callerInPlatform(r *http.Request) bool {
	if !h.MultiTenant || h.Store == nil {
		return true
	}
	ctx := r.Context()
	u := auth.UserFrom(ctx)
	if u == nil {
		return false
	}
	s := auth.ScopeForUser(ctx, h.Store, u)
	return s != nil && s.IsSupertenant
}

// e2ePolicy is the `e2e_policy` answer for the caller; ok=false leaves the
// field out (no caller, no service, a policy that could not be read — the
// explorer then offers what it always did and the server decides).
//
// ⚠ This route has no TenantResolver (the login screen fetches it), so the
// tenant is the account's own, as e2epolicy.Service.TenantFor names it with
// no storage: a member's tenant, the supertenant for its operators, none on a
// single-tenant install.
func (h *Capabilities) e2ePolicy(r *http.Request) (map[string]any, bool) {
	u := auth.UserFrom(r.Context())
	if u == nil || h.E2EPolicy == nil {
		return nil, false
	}
	tenant, err := h.E2EPolicy.TenantFor(r.Context(), u, nil)
	if err != nil {
		return nil, false
	}
	pe, err := h.E2EPolicy.PolicyFor(r.Context(), tenant)
	if err != nil {
		return nil, false
	}
	return map[string]any{"available": pe.Allowed, "policy": pe.Policy}, true
}

func anonymousCaller(r *http.Request) bool {
	return auth.UserFrom(r.Context()) == nil && auth.TokenFrom(r.Context()) == nil
}

// redactExternalHosts strips the operator's addresses from a capabilities
// payload, leaving every flag that says whether a feature is available.
//
// It removes the `url` from each entry of the nested `external` map and blanks
// the three flat aliases. `enabled`, `state` and `last_check` stay: a public
// embedder legitimately asks "can this instance preview a .docx", and that is
// answered without naming a host.
func redactExternalHosts(merged map[string]any) {
	for _, alias := range []string{"onlyoffice_url", "drawio_url"} {
		if _, ok := merged[alias]; ok {
			merged[alias] = ""
		}
	}
	ext, ok := merged["external"].(map[string]any)
	if !ok {
		return
	}
	for name, svc := range ext {
		entry, ok := svc.(map[string]any)
		if !ok {
			continue
		}
		delete(entry, "url")
		ext[name] = entry
	}
}

// homeFolderWire is the signed-in person's own folder as `<storage>://<rel>`,
// or "" (no person, no folder, a storage gone).
func homeFolderWire(ctx context.Context, store db.Store) string {
	u := auth.UserFrom(ctx)
	if u == nil || store == nil {
		return ""
	}
	n := auth.HomeFolderOf(ctx, store, u.ID)
	if n == nil {
		return ""
	}
	st, err := store.GetStorage(ctx, n.StorageID)
	if err != nil || st == nil {
		return ""
	}
	return st.Name + "://" + strings.Trim(n.Path, "/")
}

// publicURLSet reports whether somebody named the install's address: the
// shared resolver's address when the router wired one (the environment, the
// file or the panel), else the PublicURLSet a handler built on its own was
// given.
func (h *Capabilities) publicURLSet() bool {
	if h.Tenants.Address != nil {
		return h.Tenants.Address.Declared()
	}
	return h.PublicURLSet
}
