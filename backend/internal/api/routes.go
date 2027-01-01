// Package api wires the HTTP routes onto a chi router.
//
// All handlers receive a Deps struct so they have access to the same
// shared services (Store, Worker, Search, Capability, Pipeline). New
// handlers should be added here in BuildRouter — never spawned via
// init() or globals.
package api

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/cors"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/aisearch"
	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/appstore"
	"github.com/brf-tech/filex/backend/internal/archivecli"
	"github.com/brf-tech/filex/backend/internal/assoc"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/authsetup"
	"github.com/brf-tech/filex/backend/internal/basepath"
	"github.com/brf-tech/filex/backend/internal/capability"
	"github.com/brf-tech/filex/backend/internal/captcha"
	cloudpkg "github.com/brf-tech/filex/backend/internal/cloud" /* kimlik:e3 cloud */
	"github.com/brf-tech/filex/backend/internal/coedit"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/dav"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/e2e/fxewatch"
	"github.com/brf-tech/filex/backend/internal/e2e/keyfilewatch"
	"github.com/brf-tech/filex/backend/internal/e2epolicy"
	"github.com/brf-tech/filex/backend/internal/external"
	"github.com/brf-tech/filex/backend/internal/filebody"
	"github.com/brf-tech/filex/backend/internal/filecache"
	"github.com/brf-tech/filex/backend/internal/filelock"
	"github.com/brf-tech/filex/backend/internal/identity"
	"github.com/brf-tech/filex/backend/internal/importer"
	"github.com/brf-tech/filex/backend/internal/loginguard"
	"github.com/brf-tech/filex/backend/internal/mailer"
	"github.com/brf-tech/filex/backend/internal/metrics"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/newdoc"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/onlyoffice"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/plainmark"
	"github.com/brf-tech/filex/backend/internal/plugin"
	"github.com/brf-tech/filex/backend/internal/pluginreq"
	"github.com/brf-tech/filex/backend/internal/printframe"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/publicaddr"
	"github.com/brf-tech/filex/backend/internal/queue"
	"github.com/brf-tech/filex/backend/internal/quota"
	"github.com/brf-tech/filex/backend/internal/realtime"
	"github.com/brf-tech/filex/backend/internal/replica"
	"github.com/brf-tech/filex/backend/internal/returnto"
	"github.com/brf-tech/filex/backend/internal/rewind"
	"github.com/brf-tech/filex/backend/internal/rules"
	"github.com/brf-tech/filex/backend/internal/s3api"
	"github.com/brf-tech/filex/backend/internal/search"
	"github.com/brf-tech/filex/backend/internal/secheaders"
	"github.com/brf-tech/filex/backend/internal/secretbox"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/sharezip"
	"github.com/brf-tech/filex/backend/internal/shortlink"
	"github.com/brf-tech/filex/backend/internal/space"
	"github.com/brf-tech/filex/backend/internal/staging"
	"github.com/brf-tech/filex/backend/internal/storage"
	syncpkg "github.com/brf-tech/filex/backend/internal/sync"
	"github.com/brf-tech/filex/backend/internal/templates"
	"github.com/brf-tech/filex/backend/internal/tenant"
	"github.com/brf-tech/filex/backend/internal/tenantdomain"
	"github.com/brf-tech/filex/backend/internal/tenanturl"
	"github.com/brf-tech/filex/backend/internal/thumb"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/update"
	"github.com/brf-tech/filex/backend/internal/usage"
	"github.com/brf-tech/filex/backend/internal/vaultlock"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/wasmplugin"
	"github.com/brf-tech/filex/backend/internal/webpush"
	"github.com/brf-tech/filex/backend/internal/writegate"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// Deps is the bundle of services every handler needs.
type Deps struct {
	Cfg    config.Config
	Store  db.Store
	Worker *syncpkg.Worker
	Index  *search.Index
	Caps   *capability.Service
	// External resolves the live `external_services` rows. It is what makes an
	// admin-UI change to OnlyOffice / drawio / the converter take effect
	// without a restart (issue #17). Constructed in BuildRouter when nil.
	External *external.Resolver
	Thumbs   *thumb.Pipeline
	// ThumbRefresh draws what a listing finds missing or stale. Nil: listings
	// draw nothing (thumbnails off, or a test router).
	ThumbRefresh *thumb.Refresher
	// PlainMarks knows which files of encrypted folders are not encrypted.
	// Nil: no row says so (a test router).
	PlainMarks *plainmark.Checker
	Share      *share.Service
	OnlyOffice *onlyoffice.Service
	Ops        *ops.Service
	// Activity is the file activity log's writer and reader
	// (internal/activity). Nil: the File activity page reads an empty log.
	Activity        *activity.Recorder
	Trash           *trash.Service
	Quota           *quota.Service
	Versions        *versioning.Service
	Queue           queue.Driver
	Notify          notify.Service
	ReplicaService  *replica.Service
	ReplicaCron     *replica.CronScheduler
	ReplicaReloader *replica.RulesReloader
	StorageResolver func(int64) (storage.Driver, error)
	// ForgetStorage drops the process-wide cached driver for a storage id.
	// The resolver above builds a driver once and keeps it for the life of
	// the process, so without this an edited storage keeps being served
	// through the connection built from the configuration it had at boot.
	// Nil is legal: it means nothing is cached (tests, embedders).
	ForgetStorage func(int64)
	// Space answers "how much room is there" for /dav and the manager API's
	// action=space, and the server hands the same one to SFTP, FTP and NFS so
	// they share its cache. Constructed in BuildRouter when nil.
	Space *space.Service
	// ReplicaLinks is told when a storage's replication link or a
	// replication target changes, so the drivers are rebuilt around it and
	// the initial copy starts, restarts or stops (internal/server
	// storage_cache.go). Nil is legal: nothing replicates (tests, embedders).
	ReplicaLinks handlers.ReplicaLinks
	// Plugins manages out-of-process storage drivers (internal/plugin). Nil
	// when FILEX_PLUGINS_DISABLED — the admin routes then answer 503.
	Plugins *plugin.Manager
	// AppPlugins runs in-process WebAssembly app plugins (internal/wasmplugin).
	// Nil when FILEX_APP_PLUGINS_DISABLED or the CPU architecture has no
	// wazero compiler — the user routes then answer 404, the admin ones 503
	// with AppPluginsDisabledReason.
	AppPlugins *wasmplugin.Registry
	// Routes is where the router keeps the addresses of the apps' public
	// routes (internal/shortlink): the server passes shortlink.Live(), which
	// its own TLS also reads; nil gives this router one of its own (tests,
	// where several routers live in one process).
	Routes                   *shortlink.Snapshot
	AppPluginsDisabledReason string
	// AppStore is the app store side (internal/appstore): trusted stores,
	// install links, paid apps' licenses. Nil when the app runtime is off.
	AppStore *appstore.Service
	// Assoc keeps which app opens and draws which kind of file
	// (internal/assoc, Admin → Plugins → Default apps). Nil when app plugins
	// are off: filex alone opens and draws every kind.
	Assoc *assoc.Service
	// OfficeEngineStates and OfficeEnginesChanged are the office engine's
	// back ends on the Default apps screen (server/office_backends.go): how
	// each stands, and "the order changed". Nil: none is said.
	OfficeEngineStates   func(ctx context.Context) map[string]handlers.EngineBackendState
	OfficeEnginesChanged func()
	// PluginRequests keeps the plugin install requests an API key leaves
	// instead of installing (internal/pluginreq). internal/server builds it
	// and runs its hourly expiry; nil here builds one from the fields above
	// (tests, embedders), whose requests still expire when they are read.
	PluginRequests *pluginreq.Service
	// Embed holds the built web app (admin/) and the web component (web/) —
	// the binary's go:embed tree (backend/embed). An fs.FS so a test can hand
	// the router a small fake build; nil or empty means "not bundled".
	Embed     fs.FS
	LocalAuth auth.LoginDriver
	OIDCAuth  auth.OIDCDriver
	// AuthLive is the running set of sign-in providers (internal/authsetup):
	// the Identity providers page changes it, and LocalAuth / OIDCAuth /
	// Directory are its proxies, so a change applies without a restart.
	AuthLive *authsetup.Live
	// ReturnOrigins is the trusted return addresses in force (package
	// returnto; the setting auth.return_origins keeps it up to date): the
	// SSO start's return_to and an app connection's redirect_uri read it.
	// Nil on a harness: the configuration's list, as the router was built.
	ReturnOrigins *returnto.Origins
	// PublicAddress is the install's public address (internal/publicaddr):
	// FILEX_PUBLIC_URL, `public_url`, the admin panel's value, the guess.
	// Every absolute link reads it through the tenanturl.Resolver built
	// below. Nil on a harness: built from Cfg and the store's row here.
	PublicAddress *publicaddr.Address
	// Domains proves tenants' own domains (docs/TENANT-ADMIN.md); nil on a
	// harness that has none, where the domain routes answer 503.
	Domains *tenantdomain.Service
	// Directory is the external password authority the FILE PROTOCOLS consult
	// (the LDAP driver, when configured and not switched off with
	// auth.ldap.protocol_login). Nil = local passwords only.
	//
	// ⚠ It is set on ProtocolAuth below rather than passed to the login
	// handler: the browser path reaches the same driver through LocalAuth's
	// login chain, and a directory login there mints a session, which is
	// precisely what a per-request protocol login must NOT do.
	Directory protocolauth.Directory
	// ACL resolves per-user/per-item grants (RBAC feature). Constructed in
	// BuildRouter from Store when nil.
	ACL *acl.Resolver
	// E2EPolicy is who may encrypt (internal/e2epolicy): the service
	// provider's ceiling, the tenant's policy, files.encrypt and the
	// approvals, asked by every door that can create an encrypted folder's
	// key file or a `.fxe`. ONE service: the handlers and the S3 and WebDAV
	// endpoints get it here, and internal/server hands the SAME one to the
	// SFTP, FTPS and NFS listeners after BuildRouter. Constructed in
	// BuildRouter from Store and ACL when nil.
	E2EPolicy *e2epolicy.Service
	// Captcha is the bot check on the forms anybody can post (internal/captcha).
	// Constructed in BuildRouter when nil.
	Captcha *captcha.Verifier
	// E2ERequests keeps the approval policy's encryption requests
	// (internal/e2epolicy requests.go): the explorer leaves them, the panel
	// decides them. Constructed in BuildRouter from E2EPolicy and Notify when
	// nil; internal/server runs its hourly expiry after BuildRouter.
	E2ERequests *e2epolicy.Requests
	// Assistant is the explorer's AI assistant (task #269). Filled by
	// BuildRouter; internal/server runs its hourly retention sweep after it.
	Assistant *handlers.Assistant
	// AISearch is the AI search (internal/aisearch): its index, jobs and
	// questions. Constructed in BuildRouter when nil.
	AISearch *aisearch.Service
	// CoEdit is the editing-together relay (internal/coedit, task #189):
	// the app interfaces' coedit.* calls (handlers/coedit.go). Nil = off:
	// they answer 503 coedit_off and an app edits alone. internal/server
	// builds it and runs its sweep.
	CoEdit *coedit.Relay
	// ProtocolAuth is the one door every non-HTTP protocol resolves its caller
	// through (WebDAV today; S3, SFTP, FTPS, NFS and FUSE next). ONE instance is
	// shared on purpose: a resolver per protocol would mean a credential cache
	// per protocol, and therefore a different answer to "how long does a revoked
	// password keep working" on each of them. Constructed in BuildRouter when
	// nil.
	ProtocolAuth *protocolauth.Resolver
	// LoginGuard limits wrong sign-in attempts per account identifier and per
	// address, for the web form and every password protocol alike
	// (internal/loginguard). Constructed in BuildRouter from Store when nil.
	LoginGuard *loginguard.Guard
	// TenantLockout: this server started with multi-tenant mode OFF on an
	// install that has tenants (maintenance mode, internal/tenancy). Every
	// authenticated route group then refuses a tenant's account
	// (auth.MaintenanceLockout) where TenantResolver would have scoped it, so
	// a session or API key opened while the mode was on stops working too.
	// internal/server decides it at start; false (a test router) mounts
	// nothing.
	TenantLockout bool
	// ImportSwitches are the two settings about importing from another cloud.
	// Nil: on, and no internal address.
	ImportSwitches *importer.Switches
	// RuleSwitches is the setting about people's rules. Nil: on.
	RuleSwitches *rules.Switches
	// RuleEngine runs them. Built by BuildRouter, started by internal/server.
	RuleEngine *rules.Service
	// FTPSAddr reports the address the FTPS listener actually bound.
	//
	// ⚠⚠ A function, not a string, and read at REQUEST time. Config may say
	// `:0` ("any free port") — and it does in the test harness — so the only
	// place the real port exists is the running listener, which is created
	// after this router. A guide that printed the configured value would tell
	// somebody to connect to port 0. Nil falls back to the configured address.
	FTPSAddr func() string
	// Mailer sends invite/share notices (optional; nil → links shown on-screen).
	Mailer *mailer.Service
	// Templates renders the mails and the public pages (internal/templates);
	// nil = filex's own templates only.
	Templates *templates.Renderer
	// ZipCache caches folder-share ZIPs (shared with the background warmer).
	ZipCache *sharezip.Cache
	// FileCache holds the locally prepared copies of big files that live on
	// slow storages (internal/filecache). Nil = no caching; every read then
	// goes to the driver exactly as it did before the cache existed.
	FileCache *filecache.Cache
	/* koru:k2 av */
	// AVScan enqueues an async ClamAV scan for a freshly written node
	// (v0.4 "Koru"). Wired by the server bootstrap only when a ClamAV
	// binary and the persistent queue are both available; nil disables
	// scanning entirely.
	AVScan func(ctx context.Context, n *model.Node)

	// AVScanAfterSave is the DEBOUNCED twin of AVScan, used only by the text
	// editor's save-over-an-existing-file path: it schedules one scan per
	// file per editing window instead of one per Ctrl+S. nil falls back to
	// AVScan (scan immediately) rather than to no scan.
	AVScanAfterSave func(ctx context.Context, n *model.Node)
	// Updater tracks published releases and (on installs that own their
	// binary) applies them. Nil = the feature is off; the admin endpoints then
	// report a "disabled" status instead of disappearing. See docs/UPDATES.md.
	Updater *update.Service
	Doctor  http.Handler
	// Staging is the on-disk staging area for resumable uploads. Constructed
	// in BuildRouter from Cfg.Upload.StagingDir when nil.
	Staging *staging.Area
	// StagedUploads is filled in BY BuildRouter so the server bootstrap can
	// run the staging sweeper against the same handler the routes use.
	StagedUploads *handlers.StagedUpload
	/* wiring:e2 */
	// E2EEscrow is the installation's E2E key-escrow PUBLIC key, or nil when
	// escrow is off (the default). It is published in /api/capabilities so the
	// browser can wrap new folders' master keys to it, and it seals the
	// proof-of-possession challenge in handlers.E2E. The server never has the
	// private half — see internal/e2e/escrow.go.
	E2EEscrow *e2e.EscrowKey
	// Body resolves where a file's bytes are — the storage driver, or the
	// staging area while a staged upload is still being transferred. Built in
	// BuildRouter from Store+Staging when nil, and filled back in here so the
	// bootstrap can hand the SAME resolver to the surfaces that live outside
	// the router (WebDAV, thumbnails, versioning, the queue workers).
	Body *filebody.Resolver
}

// BuildRouter constructs the chi router with all routes wired up.
func BuildRouter(d *Deps) http.Handler {
	r := chi.NewRouter()

	// The install's public address, ONE value read by every link builder
	// (task #408). A harness hands none: the config's address and the
	// panel's row, as internal/server builds it.
	if d.PublicAddress == nil {
		d.PublicAddress = publicaddr.New(d.Cfg, d.Store)
		if err := d.PublicAddress.Load(context.Background()); err != nil {
			slog.Warn("public address: the panel's value could not be read", slog.String("err", err.Error()))
		}
	}
	// ⚠ Every absolute URL filex hands out (share + file-request links, the
	// wss:// endpoint, upload-ticket URLs, every link inside an e-mail) is
	// built from THIS resolver, so a multi-tenant install names the tenant's
	// host and not the operator's, and an address saved on the panel applies
	// at once. See internal/tenanturl — new absolute-URL builders belong on
	// it too. Signed is what lets ForCaller (and only it) take the request's
	// own address while nobody named one.
	tenants := tenanturl.New(d.Store, d.Cfg.PublicURL, d.Cfg.MultiTenant)
	tenants.Address = d.PublicAddress
	tenants.Signed = func(r *http.Request) bool { return auth.UserFrom(r.Context()) != nil }
	tenants.RequestOrigin = publicaddr.RequestOrigin

	// The tenant step of every authenticated route group, ONE value so the
	// groups cannot disagree: multi-tenant mode on scopes the request to the
	// caller's tenant (auth.TenantResolver); off on an install that has
	// tenants holds a tenant's account off (auth.MaintenanceLockout, maintenance
	// mode); off on a plain install it is the pass-through TenantResolver has
	// always been there.
	tenantScope := auth.TenantResolver(d.Store, d.Cfg.MultiTenant)
	if !d.Cfg.MultiTenant && d.TenantLockout {
		tenantScope = auth.MaintenanceLockout(d.Store)
	}

	// RBAC/ACL resolver — the identity-driven complement to confine. Every
	// file handler consults it to filter listings and gate reads/mutations by
	// the caller's grants + account-role ceiling.
	if d.ACL == nil {
		d.ACL = acl.New(d.Store)
	}
	mcpOAuth := handlers.NewMCPOAuth(d.Store, d.ACL, d.Cfg.PublicURL, d.Cfg.MultiTenant)
	mcpOAuth.AttachTenants(tenants)
	// The bot check (internal/captcha): before the security headers, whose
	// frame-src names the provider's widget while it is on.
	if d.Captcha == nil {
		d.Captcha = newCaptchaVerifier(d)
	}
	captchaH := handlers.NewCaptcha(d.Captcha)
	// The vault (encryption level 3, docs/E2E-VAULT-FORMAT.md → Writes from
	// anywhere else): inside a vault folder only the vault API writes. The
	// resolver's sets are what every write door hands writegate - the
	// explorer, the queue, the agent API and MCP, archives, apps, and the
	// WebDAV, S3, SFTP, FTPS and NFS servers, which share this resolver - so
	// attaching the finder here is the one wire every door needs. Only while
	// vaults are on: the finder reads the catalogue on every write.
	if d.Cfg.E2EVault {
		d.ACL.AttachVaults(vaultlock.NewFinder(d.Store, d.StorageResolver))
	}
	// Who may encrypt: one service behind every door that can create an
	// encrypted folder's key file or a `.fxe` (see Deps.E2EPolicy). Built here
	// when nil, like ACL, so a Deps assembled by hand — tests, embedders — is
	// never left without the rule.
	if d.E2EPolicy == nil {
		d.E2EPolicy = e2epolicy.New(e2epolicy.Options{
			Store: d.Store, ACL: d.ACL, MultiTenant: d.Cfg.MultiTenant,
			// Whether a folder is new and whether a request's path is there
			// are asked of the storage too, not only of the catalogue.
			Drivers: d.StorageResolver,
			// An approval spent at a create door is one audit row,
			// e2e_request.use, naming the approval and the folder it was
			// spent on (e2epolicy requests.go UseRecorder) - and the person's
			// open explorers stop offering it (#196, an access.changed frame).
			OnUse: e2eApprovalSpent(e2epolicy.UseRecorder(d.Store)),
		})
	}
	// Permission-rule settings the session layer enforces (Require 2FA).
	auth.SetPermissionStore(d.Store)

	// Thumbnail URL stamps: ONE signer per router, handed to both halves --
	// the endpoint that verifies (handlers.Thumb) and the listings that mint
	// (handlers.Manager, handlers.Shared).
	//
	// ⚠ Not a package-level variable: a process that builds two routers, which
	// is exactly what a test binary does, would then have one instance's
	// listing minting stamps the other's endpoint cannot verify -- and the
	// failure is invisible, because every in-repo client falls back to its
	// authenticated fetch and only a bare <img> in an embed goes blank.
	var thumbSigner *thumb.Signer
	if d.Store != nil {
		thumbSigner = thumb.NewSigner(d.Store, d.Cfg.Thumbs.URLTTL)
	}
	if d.External == nil {
		// Built the way server.New builds it: the secrets sealed with the
		// instance's key (external/secret.go).
		extSecrets, err := external.NewSecrets(d.Cfg.SecretKey)
		if err != nil {
			slog.Warn("external services: the secret box", slog.String("err", err.Error()))
		}
		d.External = external.New(d.Store).UseSecrets(extSecrets)
	}
	// The secrets the environment gives (FILEX_ONLYOFFICE_JWT): read while
	// filex runs, never stored, by the resolver and the capability probe
	// alike (external/secret.go).
	d.External.UseEnvSecrets(external.EnvSecrets(d.Cfg))
	if d.Caps != nil {
		d.Caps.SetEnvSecrets(external.EnvSecrets(d.Cfg))
	}
	d.Space = space.Ensure(d.Space, d.StorageResolver, d.Quota)
	if d.LoginGuard == nil && d.Store != nil {
		d.LoginGuard = loginguard.New(d.Store)
	}
	// ⚠⚠ A public demo publishes its account's password, so the per-ACCOUNT
	// lock on it is a switch any stranger flips for every visitor: that one
	// account is counted per address only (loginguard/exempt.go). Which
	// account: the one FILEX_DEMO_USER names, looked up as a sign-in does -
	// never a name written here. One guard serves every door (the protocols
	// take it below), so the web form, WebDAV, FTPS and SFTP agree.
	if d.Cfg.Demo.Mode && d.LoginGuard != nil {
		token, _ := identity.EmailToken(d.Cfg.Auth.LoginEmailToken)
		d.LoginGuard.ExemptAccounts(loginguard.DemoAccount(d.Store, d.Cfg.Demo.User, token))
	}
	if d.ProtocolAuth == nil {
		d.ProtocolAuth = protocolauth.New(d.Store, d.ACL, d.Cfg.MultiTenant)
		d.ProtocolAuth.Directory = d.Directory
		// `acme/alex` is looked up as `alex@acme.<token>` (multi-tenant realms).
		d.ProtocolAuth.EmailToken, _ = identity.EmailToken(d.Cfg.Auth.LoginEmailToken)
		// The box is what lets an S3 access key be issued at all: SigV4 needs a
		// recoverable secret, so with no FILEX_SECRET_KEY configured, issuing
		// fails loudly instead of storing one in the clear.
		if box, err := protocolauth.SecretsFrom(d.Cfg.SecretKey); err == nil {
			d.ProtocolAuth.Secrets = box
		} else {
			slog.Error("protocolauth: secret box unavailable; S3 access keys cannot be issued", slog.Any("err", err))
		}
	}

	// One guard, for every door a password can be typed at.
	if d.ProtocolAuth.Guard == nil {
		d.ProtocolAuth.Guard = d.LoginGuard
	}

	// The S3 endpoint, built here because it has to be reachable at the ROOT
	// of a dedicated host: every S3 client talks to `/` (ListBuckets) and
	// `/bucket/key` (objects). Mounted only under /s3, `GET /` reaches the web
	// app and the client parses an HTML redirect as XML.
	//
	// ⚠ chi requires middleware before any route is registered, which is why
	// this sits at the top rather than next to the other mounts.
	s3h := s3api.NewHandler(s3api.Config{
		Enabled:       d.Cfg.S3.Enabled,
		Store:         d.Store,
		Auth:          d.ProtocolAuth,
		ACL:           d.ACL,
		E2EPolicy:     d.E2EPolicy,
		Resolver:      d.StorageResolver,
		Body:          d.Body,
		Quota:         d.Quota,
		Index:         d.Index,
		Thumbs:        d.Thumbs,
		Staging:       d.Staging,
		PublicURL:     d.Cfg.PublicURL,
		PublicURLFunc: d.PublicAddress.URL,
		MultiTenant:   d.Cfg.MultiTenant,
		Domain:        d.Cfg.S3.Domain,
	})
	if d.Cfg.S3.Enabled && d.Cfg.S3.Domain != "" {
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				// ⚠ /healthz stays with the app even on the S3 host. A load
				// balancer or uptime probe pointed at the endpoint would
				// otherwise get a signed-request refusal and call the service
				// down. The cost is that a bucket named "healthz" is
				// unreachable by name, which is a trade worth making once.
				if req.URL.Path != "/healthz" && s3api.HostMatches(d.Cfg.S3.Domain, req.Host) {
					s3h.ServeHTTP(w, req)
					return
				}
				next.ServeHTTP(w, req)
			})
		})
	}

	r.Use(LoggerAt(d.Cfg.BasePath))
	r.Use(Recoverer)
	// The file activity log's "from where" (internal/activity): the client's
	// address as filex believes it (trusted proxies only), on every request,
	// for the rows a handler or the write hook records further down.
	r.Use(activitySource)
	// Task #92: the ONLYOFFICE editor's frame on its own origin
	// (FILEX_ONLYOFFICE_FRAME_ORIGIN, normally the document server's). On that
	// host filex answers /filex-frame/editor and nothing else - never the SPA,
	// the API or a share - at the host's root, whatever the base path; on
	// every other host /filex-frame/ is refused. ⚠ Above the base path and
	// every other layer: nothing of filex's but that page is reachable there.
	// The handler is set below, once ooh exists.
	var officeFrame http.Handler = http.NotFoundHandler()
	r.Use(officeFrameHost(d.Cfg.ExternalServices.OnlyOffice.FrameOrigin, d.Cfg.BasePath, func() http.Handler { return officeFrame }))
	// FILEX_APP_UI_ORIGIN: apps' interfaces on an origin of their own. That
	// host answers the interface route (and /healthz) and nothing else —
	// never the SPA, the API or a share — and every other host refuses the
	// interface route. docs/APP-PLUGINS.md → An origin of their own.
	if d.Cfg.AppUIOrigin != "" {
		r.Use(appUIHostSplit(d.Cfg.AppUIOrigin, d.Cfg.BasePath))
	}
	// An app's public route on a host of its own (a link shortener's
	// l.example.com): that host answers the route's addresses and /healthz and
	// nothing else - never the SPA, the API or a share (internal/shortlink).
	// The bases are the registry's, rebuilt whenever they change
	// (SetRoutesChanged below); the door is built once the tenant resolver is.
	var routeDoor *handlers.RouteDoor
	serveRoute := func(w http.ResponseWriter, req *http.Request, v shortlink.Visit) {
		if routeDoor == nil {
			http.NotFound(w, req)
			return
		}
		routeDoor.Serve(w, req, v)
	}
	routes := d.Routes
	if routes == nil {
		routes = &shortlink.Snapshot{}
	}
	r.Use(shortlink.HostSplit(routes, serveRoute))
	// The browser-facing headers every answer carries, whatever proxy is (or
	// is not) in front: nosniff, the referrer policy, and on filex's own pages
	// who may frame them (FILEX_FRAME_ANCESTORS). Above the base-path
	// middleware, so its own refusals carry them too. See internal/secheaders.
	//
	// frame-src (the same pages): what they may show in a frame — filex, the
	// editors configured under External services (read live, like the
	// explorer reads them) and, later, the app-interface origin. It is the
	// wall around an app interface's own navigation (internal/secheaders).
	r.Use(secheaders.Middleware(d.Cfg.FrameAncestors, secheaders.WithOwnFrames(pageOwnFrames(d)), secheaders.WithFrameSources(pageFrameSources(d))))
	// A sub-path deployment (https://example.com/filex/, FILEX_BASE_PATH):
	// the base comes off here, so every route below, and every middleware
	// that reads the path (APINoStore, the demo guard, confine), sees the paths
	// it always saw, and anything outside the base is a 404 before any auth
	// chain runs. At the root it is not in the chain at all. See
	// internal/basepath for the contract (the proxy passes the full path).
	//
	// ⚠ Below the S3-host dispatch above — a dedicated S3 host is served at
	// ITS root, never under the app's base — and below Logger, so a request
	// refused for arriving outside the base is still in the access log.
	r.Use(mcpOAuth.Discovery)
	r.Use(basepath.Middleware(d.Cfg.BasePath))
	// gzip (compress.go). ⚠ Below the base path, whose stripped paths its
	// exclusions name, and below Recoverer, which answers a panic uncompressed;
	// above CORS, so it sees the headers of every answer written further down.
	r.Use(Compress)
	// The routes' addresses on filex's own address (`/l/<code>`), under the
	// base path like every route; their prefixes never shadow one of filex's
	// own (reservedFirstSegment, checked when an address is given).
	r.Use(shortlink.OwnAddress(routes, serveRoute))
	// One permission resolution per request, however many storages it
	// touches (perm.WithMemo; every acl.LoadSet consults it).
	r.Use(perm.Middleware)
	// Per-user answers stay out of shared caches — see APINoStore. ⚠ Above
	// CORS and the demo guard, so an answer those write themselves (a
	// preflight, a demo refusal) carries the default as well: "every /api
	// answer" has no exceptions but the ones a handler names.
	r.Use(APINoStore)
	// Which web app this server carries, for the pages opened before it was
	// updated (web_build.go).
	r.Use(webBuildHeader(webBuildOf(d.Embed)))
	// The origins where code filex did not write runs (the ONLYOFFICE frame
	// origin, the app-interface origin) never get a CORS answer, whatever
	// the list below says (origin_guard.go untrustedOrigins). Outside it, so
	// its answer is what goes out.
	r.Use(corsNever(untrustedOrigins(d)))
	// Exposed Retry-After: a caller that opted in to the "preparing" answer
	// (X-Filex-Accept-Prepare) has to be able to read how long to wait.
	// X-Filex-Text-Dialect: how a .csv an app reads is written (app_ui_csv.go),
	// read by the explorer embedded on another origin too; X-Filex-Version:
	// the version an app read, its next save's `expect` (app_ui_beside.go), and
	// the version of the text the built-in editor read (manager.go streamBody,
	// save-text's `expect`, GitHub #190). X-Filex-Content: the bytes' own name
	// beside it.
	// WWW-Authenticate and Mcp-Session-Id: an MCP client running in a
	// browser on a listed origin reads the OAuth challenge of a 401 and the
	// session the MCP endpoint opened (docs/MCP.md, OAuth).
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   d.Cfg.CORS.AllowedOrigins,
		AllowedMethods:   d.Cfg.CORS.AllowedMethods,
		AllowedHeaders:   d.Cfg.CORS.AllowedHeaders,
		ExposedHeaders:   []string{"Content-Length", "Content-Disposition", "Content-Range", "Retry-After", "X-Filex-Text-Dialect", "X-Filex-Version", "X-Filex-Content", "WWW-Authenticate", "Mcp-Session-Id"},
		AllowCredentials: true,
		MaxAge:           300,
	}))
	// Cross-site request forgery: a state-changing request a browser sent from
	// another origin with the visitor's session is refused (origin_guard.go).
	r.Use(originGuard(d))

	// ⚠ Before any route is registered, and above every auth chain: a public
	// demo publishes an admin login, so "admin-only" means "public" there and
	// the whole operator surface is a stranger's to change. Reads still pass —
	// see demo_guard.go for what is refused and why. No-op unless Demo.Mode.
	r.Use(DemoGuard(d.Cfg.Demo.Mode))

	// Existing user-facing handlers.
	mh := handlers.NewManager(d.Store, d.StorageResolver)
	mh.AttachACL(d.ACL)
	// Who is editing a file: one table for the drives, WebDAV and the mark in
	// the listings.
	fileLocks := filelock.New(d.Store)
	if d.Cfg.FileLocksPerUser > 0 {
		fileLocks.MaxPerUser = d.Cfg.FileLocksPerUser
	}
	if d.Cfg.FileLocks {
		mh.FileLocks = fileLocks
	}
	mh.E2EPolicy = d.E2EPolicy
	mh.ThumbSigner = thumbSigner
	if d.ThumbRefresh != nil {
		mh.ThumbRefresh = d.ThumbRefresh
	}
	if d.PlainMarks != nil {
		mh.PlainMarks = d.PlainMarks
	}
	// The per-user ceiling on the synchronous write paths (vfUpload, and the
	// IngestFile fallback that drop/ShareX/AI take for small files). The staged
	// path checks at `begin`; before this, everything below the staging
	// threshold had no ceiling at all.
	mh.Quota = d.Quota
	mh.Space = d.Space
	mh.AppDocs = d.AppPlugins
	// The New accounts setting's own folder (auth.MakeHomeFolder) is made by
	// this file manager, on this server's store.
	auth.RegisterHomeFolderMaker(d.Store, mh.EnsureFolder)
	// The lazy catalogue (sync_mode lazy, docs/LAZY-CATALOGUE.md): a listing
	// asks whether the catalogue vouches for the folder, and on a lazy storage
	// tells it the folder was opened.
	if d.Worker != nil {
		mh.AttachLazy(d.Worker)
	}
	if d.Index != nil {
		// Wire Bleve so vfSearch consults the index before falling
		// back to SQL LIKE.
		mh.AttachSearchIndex(d.Index)
	}
	if d.Thumbs != nil {
		// Async thumb generation after vfUpload commits — without
		// this every new upload starts with no preview and a
		// `filex thumb backfill` is required to fill the grid.
		mh.AttachThumbPipeline(d.Thumbs)
		// Folder pictures in listings, while the administrator's switch
		// (thumbs.folder_previews) is on.
		mh.FolderPreviews = d.Thumbs
	}
	// Staged uploads — the driver-agnostic resumable path (docs/UPLOADS.md).
	// It is handed the manager so the committed bytes fire the same post-write
	// hooks (search index, thumbnail, writehook, realtime) as vfUpload rather
	// than a parallel set that can drift.
	if d.Staging == nil {
		stagingDir := d.Cfg.Upload.StagingDir
		if stagingDir == "" && d.Cfg.DataDir != "" {
			// config.Load fills this in; a Deps assembled by hand (tests,
			// embedders) gets the same default rather than a silently
			// disabled feature.
			stagingDir = filepath.Join(d.Cfg.DataDir, "uploads")
		}
		d.Staging = staging.New(stagingDir)
	}
	// One byte-source resolver, shared by EVERY read surface. A staged upload
	// publishes its node the moment the client commits and transfers the bytes
	// afterwards, so "ask the driver" stopped being the whole answer; this is
	// where the other half lives. Deliberately built once and handed to all of
	// them rather than re-derived per handler — a read that is staging-aware on
	// one surface and not another is the same file behaving as two products.
	// The local copy prepared for a big file on a slow storage. Defaulted from
	// Cfg the same way Staging is, so a Deps assembled by hand (tests,
	// embedders) gets the feature rather than a silently disabled one — the
	// server bootstrap passes its own so that both resolvers share ONE cache
	// and therefore one view of the global cap.
	if d.FileCache == nil {
		cacheDir := d.Cfg.Cache.Dir
		if cacheDir == "" && d.Cfg.DataDir != "" {
			cacheDir = filepath.Join(d.Cfg.DataDir, "cache")
		}
		if d.Cfg.Cache.Disabled {
			cacheDir = ""
		}
		d.FileCache = filecache.New(filecache.Config{
			Dir:             cacheDir,
			MinSize:         d.Cfg.Cache.MinSize,
			MaxBytes:        d.Cfg.Cache.MaxBytes,
			SlowBytesPerSec: d.Cfg.Cache.SlowBytesPerSec,
		})
	}
	if d.Body == nil {
		d.Body = filebody.New(d.Store, d.Staging).WithCache(d.FileCache)
	}
	mh.AttachBody(d.Body)
	if d.Thumbs != nil {
		// The bootstrap already wires its own pipeline, but a Deps assembled by
		// hand (tests, embedders) must not end up with a thumbnailer that is
		// the one read surface still blind to staging.
		d.Thumbs.AttachBody(d.Body)
	}
	if d.Versions != nil && d.Versions.Body == nil {
		// The same for the version history: without it, the version of a file
		// whose upload is on its way holds what the upload replaces.
		d.Versions.AttachBody(d.Body)
	}
	suh := handlers.NewStagedUpload(d.Store, mh, d.Staging, d.Ops, d.Quota, d.Cfg.Upload.ChunkSize, d.Cfg.Upload.StagingTTL)
	suh.AttachACL(d.ACL)
	// What stands in front of the upload routes below, in their order, asked
	// again while one request sends a file for hours. perm.Middleware first:
	// it holds what the request has read of the account's permissions.
	suh.AttachReadmit(func(next http.Handler) http.Handler {
		for _, mw := range []func(http.Handler) http.Handler{
			auth.RequireVerb(auth.VerbWrite), confine.Middleware, tenantScope,
			auth.RequireVerb(auth.VerbRead), auth.Readmit(d.Store), perm.Middleware,
		} {
			next = mw(next)
		}
		return next
	})
	d.StagedUploads = suh
	// …and back into the manager, so the whole-body surfaces that write through
	// IngestFile (the public drop link) stage a large file instead of holding
	// the request open for the driver write. The chunked protocol above and
	// this share one staging area, one transfer op and one set of hooks.
	mh.AttachStaged(suh)
	ah := handlers.NewArchive(d.Store, d.StorageResolver)
	archiveEngine := archivecli.New(d.Store, archivecli.Config{
		SevenZipBin: d.Cfg.Archive.SevenZipBin,
		WorkDir:     d.Cfg.Archive.WorkDir,
	})
	ah.AttachArchiveEngine(archiveEngine)
	ah.AttachOps(d.Ops)
	ah.AttachACL(d.ACL)
	ah.E2EPolicy = d.E2EPolicy
	ah.AttachBody(d.Body)
	// ⚠ Without these two, Extract and Add put bytes on the storage and told
	// nobody: no node row, no search document, no realtime frame.
	ah.AttachSearchIndex(d.Index)
	ah.AttachThumbs(d.Thumbs)
	// "Download the selection as one archive" (archive_download.go): an
	// authenticated mint that resolves + authorizes the member list, and a
	// credential-free navigation that streams it. Both halves need this store,
	// so it is built here rather than inside either handler.
	ah.AttachDownloadTickets(handlers.NewArchiveTicketStore())
	// …and its one-file mode, the browser's drag-out link (download_link.go):
	// the same store and the same /z/ redeem, streamed through the manager's
	// own download path as the link's owner.
	ah.AttachFileLinks(mh, d.Cfg.MultiTenant)
	if d.AppPlugins != nil {
		routeDoor = handlers.NewRouteDoor(d.AppPlugins, d.Store, tenants, d.Cfg.MultiTenant)
		routeDoor.Misses.Alarm = routeMissAlarm(d)
		wireRouteHosts(d, r, tenants, routes)
	}

	sh := handlers.NewShare(d.Share, d.Store, d.StorageResolver, d.Cfg.PublicURL, d.ZipCache)
	sh.AttachTenants(tenants)
	sh.AttachACL(d.ACL)
	sh.AttachBody(d.Body)
	// The public folder page draws its gallery tiles from the same thumbnail
	// cache the app uses. Unwired, those tiles fall back to the full-size
	// originals — which is what made a shared photo folder crawl on open.
	sh.AttachThumbs(d.Thumbs)
	sh.AttachIndex(d.Index)
	// Fallback language for the public pages when the visitor's browser asks
	// for neither of the two we ship (see publicLocale).
	sh.AttachLocale(d.Cfg.DefaultLocale)
	// File-drop (public upload link) handler — the inverse of Share. Reuses
	// the manager's ingest path (IngestFile/EnsureDir) so dropped files land
	// exactly like authenticated uploads (mime, node cache, thumbnails).
	dh := handlers.NewDrop(d.Store, mh, d.Share, d.Notify, d.Mailer, d.Cfg.PublicURL)
	dh.AttachTenants(tenants)
	dh.AttachACL(d.ACL)

	// Upload tickets: minted on the token-authenticated AI/MCP surfaces below,
	// redeemed on the credential-free /u/{ticket} route. The store is shared by
	// both halves, so it is built here — before either mounts.
	uploadTickets := handlers.NewUploadTicketStore()
	tuh := handlers.NewTicketUpload(d.Store, d.StorageResolver, uploadTickets)
	// The redeem asks the minter again with their tenant's scope as it is
	// then: a storage moved to another tenant takes no write (upload_ticket.go).
	tuh.AttachMultiTenant(d.Cfg.MultiTenant)
	tuh.AttachACL(d.ACL)
	tuh.AttachE2EPolicy(d.E2EPolicy)
	tuh.AttachThumbs(d.Thumbs)
	tuh.AttachSearchIndex(d.Index)
	tuh.AttachStaged(suh)
	tuh.AttachBody(d.Body)
	// Uploaders (0.60): the upload door - an uploader's key, POST
	// /api/uploads, one new file into the uploader's folder and a link back -
	// and each upload's deletion link (/x/{token}, credential-free: GET is a
	// confirmation page, only its POST deletes). handlers/uploads.go and
	// handlers/upload_delete.go.
	uploadsH := handlers.NewUploads(d.Store, d.StorageResolver, d.Share, d.Cfg.PublicURL)
	uploadsH.AttachTenants(tenants)
	uploadsH.AttachMultiTenant(d.Cfg.MultiTenant)
	uploadsH.AttachACL(d.ACL)
	uploadsH.AttachE2EPolicy(d.E2EPolicy)
	uploadsH.AttachThumbs(d.Thumbs)
	uploadsH.AttachSearchIndex(d.Index)
	uploadsH.AttachStaged(suh)
	uploadsH.AttachBody(d.Body)
	// filex-watch (0.61, #352): the door an agent on the machine that owns a
	// storage's disk reports changed folders to, and the storage page's keys
	// for it (handlers/storage_watch.go, docs/FILEX-WATCH.md).
	watchH := handlers.NewStorageWatch(d.Store, d.Worker)
	watchH.AttachTenants(tenants)
	udh := handlers.NewUploadDelete(d.Store, d.StorageResolver)
	udh.AttachMultiTenant(d.Cfg.MultiTenant)
	udh.AttachACL(d.ACL)
	udh.AttachSearchIndex(d.Index)
	udh.AttachLocale(d.Cfg.DefaultLocale)
	// Same fallback language as the share pages — without this a drop page
	// renders in whatever the two-language table falls back to, independently
	// of the server's own default.
	dh.AttachLocale(d.Cfg.DefaultLocale)
	oh := handlers.NewOps(d.Ops, d.Store)
	oh.AttachACL(d.ACL)
	oh.E2EPolicy = d.E2EPolicy
	oh.StorageResolver = d.StorageResolver
	apH := handlers.NewAppPlugins(d.AppPlugins, d.Store, d.ACL, d.Ops, d.StorageResolver, d.Index, d.Thumbs)
	apH.Assoc = d.Assoc
	apH.Preview = mh.List
	apH.Quota = d.Quota
	apH.E2EPolicy = d.E2EPolicy
	apH.CoEditRelay = d.CoEdit
	apH.Body = d.Body
	// The document editors' fixed language (#214) is an app's editor's too
	// (filex 0.57): the setting lives with ONLYOFFICE's, and stays readable
	// with no Document Server configured.
	if d.OnlyOffice != nil {
		apH.EditorLang = d.OnlyOffice.FixedEditorLang
	}
	// Plugin install requests (internal/pluginreq): ONE service behind the
	// panel's /api/admin/plugin-requests and the admin MCP tools.
	pluginRequests := d.PluginRequests
	if pluginRequests == nil {
		pluginRequests = pluginreq.New(pluginreq.Options{
			Store: d.Store, Apps: d.AppPlugins, Plugins: d.Plugins, Notify: d.Notify,
			TTL: time.Duration(d.Cfg.PluginRequestTTLDays) * 24 * time.Hour,
		})
	}
	// Encryption requests (internal/e2epolicy requests.go): ONE service
	// behind the explorer's /api/files/e2e/requests and the panel's
	// /api/admin/e2e/requests. internal/server runs its hourly expiry.
	if d.E2ERequests == nil {
		d.E2ERequests = e2epolicy.NewRequests(e2epolicy.RequestsOptions{
			Store: d.Store, Policy: d.E2EPolicy, Notify: d.Notify,
		})
	}
	// A plugin job runs on the queue with no browser in scope, so the origin
	// of the link it mints comes from the DATA (the share's storage), not from
	// the process-wide public URL — which in a multi-tenant install is the
	// OPERATOR's hostname (internal/tenanturl).
	if d.AppPlugins != nil {
		d.AppPlugins.SetOrigins(func(ctx context.Context, storageID int64) string {
			return tenants.ForStorage(ctx, storageID)
		})
	}
	// The one public surface: /api/public/* (handlers/public_api.go).
	pubAPI := handlers.NewPublicAPI(d.Store, d.Share)
	pubAPI.AttachApps(apH)
	pubAPI.AttachDrop(dh)
	pubAPI.AttachLocale(d.Cfg.DefaultLocale)
	pubAPI.AttachACL(d.ACL)
	pubAPI.AttachCaptcha(captchaH)
	dh.AttachCaptcha(captchaH)
	sh.AttachCaptcha(captchaH)
	// The SPA shell for /s/ and /d/ when a browser asks for HTML; the Go
	// pages below stay as the no-JS answer, which the shell itself sends a
	// browser that cannot run it to. See handlers/public_shell.go.
	//
	// ⚠ The branding source is made here, before the first thing that serves
	// the app shell: index.html, the manifest and the worker wear the brand
	// (spa_brand.go), and the public shell is the same index.html.
	brandingSrc := handlers.NewBrandingSource(d.Store, d.Cfg.MultiTenant)
	brander := newShellBrander(brandingSrc, d.Cfg.BasePath)
	// The mails and public pages render in this branding (internal/templates):
	// the tenant's own, or the address's for a page that belongs to no link.
	if d.Templates == nil {
		d.Templates = &templates.Renderer{Store: d.Store, MultiTenant: d.Cfg.MultiTenant}
	}
	d.Templates.SetBrand(brandingSrc.TemplateBrand, templateTenantForHost(d.Store))
	// An app's public address answers with templates too (page.error,
	// page.route; handlers/route_door.go).
	if routeDoor != nil {
		routeDoor.Templates = d.Templates
	}
	sh.AttachTemplates(d.Templates)
	mh.Templates = d.Templates
	dh.AttachTemplates(d.Templates)
	pubAPI.AttachTemplates(d.Templates)
	// A Web Push shows the installed app's icon (#219): the PNG the manifest
	// names for the person's tenant branding, read off the manifest the build
	// ships as this branding dresses it (spa_brand.go pushIcon).
	if pi, ok := d.Notify.(notify.PushIcons); ok && brander != nil {
		var builtManifest []byte
		if d.Embed != nil {
			builtManifest, _ = fs.ReadFile(d.Embed, "admin/manifest.webmanifest")
		}
		pi.SetPushIcon(func(ctx context.Context, u *model.User) string {
			var tenantID *int64
			if u != nil {
				tenantID = u.ProviderID
			}
			return brander.pushIcon(builtManifest, brandingSrc.ForProvider(ctx, tenantID))
		})
	}
	publicShell := publicShellHandler(d.Embed, d.Cfg.BasePath, brander, d.Templates)
	sh.AttachShell(publicShell)
	dh.AttachShell(publicShell)
	// …and the no-JS body of an app link: the copies the app exposed, as
	// plain download links (handlers/share_app_page.go).
	sh.AttachApps(apH)
	if d.Ops != nil {
		// The async ops worker must mirror its filesystem moves/deletes/copies
		// into the DB node index (listings read the DB). The manager handler
		// owns that DB logic, so inject it as the worker's DBSync hook —
		// without this, async move/delete/copy don't reflect in the UI.
		d.Ops.SetSync(mh)
		// …and a folder rename asked with `queued=1` runs on it (vfRename).
		mh.AttachOps(d.Ops)
		// …and the staged-upload transfer, for the same reason: the bytes move
		// in the worker, but the node/index/thumb/writehook side of a write
		// lives in the handler layer.
		d.Ops.SetUploadCommitter(suh)
		// …and the app-lock table, so a queued move or delete of a document
		// an app has frozen is refused at submit time — by the queue itself,
		// whichever door queued it (writegate, ops.Targets).
		aclR := d.ACL
		d.Ops.SetLocks(func(ctx context.Context, storageID int64) writegate.Locks {
			return aclR.Locks(ctx, storageID)
		})
		// …and the tenant question every op with an account behind it is
		// asked when it starts: does that account still reach the op's
		// storages (db.AccountReaches)? A storage the platform operator moved
		// to another tenant while the op waited takes nothing from it.
		reachStore := d.Store
		d.Ops.SetTenantGuard(func(ctx context.Context, actorID, storageID int64) bool {
			u, err := reachStore.GetUser(ctx, actorID)
			return err == nil && u != nil && db.AccountReaches(ctx, reachStore, u, storageID)
		})
		// …and the encryption boundary the handler asked before it queued a
		// copy or a move, asked again as each source's turn comes.
		d.Ops.SetTransferGuard(handlers.TransferGuard(reachStore, d.StorageResolver))
		// …and what the account may do to the item and to everything in it.
		if d.ACL != nil {
			d.Ops.SetPermissionGuard(handlers.JobGuard(d.ACL, reachStore, d.StorageResolver))
		}
	}
	ooh := handlers.NewOnlyOffice(d.OnlyOffice, d.Store, d.StorageResolver)
	ooh.AttachACL(d.ACL)
	ooh.AttachBody(d.Body)
	// Task #92: the editor's api.js runs in a frame on another origin
	// (onlyoffice/frame.go), and every editor config names that frame: the
	// frame origin (FILEX_ONLYOFFICE_FRAME_ORIGIN, normally the document
	// server's own) when it is set, else the interface origin. With neither it
	// runs in filex's own page.
	switch {
	case d.Cfg.ExternalServices.OnlyOffice.FrameOrigin != "":
		ooh.FrameURL = d.Cfg.ExternalServices.OnlyOffice.FrameOrigin + onlyoffice.FrameHostPath
	case d.Cfg.AppUIOrigin != "":
		ooh.FrameURL = d.Cfg.AppUIOrigin + strings.TrimRight(d.Cfg.BasePath, "/") + onlyoffice.FramePath
	}
	officeFrame = http.HandlerFunc(ooh.Frame)
	// The save callback fans out through the same post-write gate as every
	// other write surface: row + index + thumbnail + realtime frame +
	// `file.updated` + antivirus. ⚠ Without this wire an office document keeps
	// its pre-edit text in content search and is the one write ClamAV never
	// sees (docs/ONLYOFFICE.md, "What a save does").
	if d.OnlyOffice != nil {
		d.OnlyOffice.AttachSync(protocolsync.New(d.Store, d.Index, d.Thumbs, writehook.OriginOnlyOffice).WithResolver(d.StorageResolver))
		// The callback reads the file a save is about to replace through the
		// resolver the fetch endpoint above serves it from: a saved CSV is
		// compared with the bytes the editor was given (onlyoffice/csv_keep.go).
		d.OnlyOffice.AttachBody(d.Body)
		// ⚠⚠ The save gates ask THIS resolver, the one the vault rule is
		// attached to above (AttachVaults): a fresh acl.New knows no vault, and
		// a save into a vault folder went through (#94).
		d.OnlyOffice.AttachACL(d.ACL)
		// …and the mode in force: a save is written only for an editor whose
		// account may still sign in (onlyoffice mayDo).
		d.OnlyOffice.AttachMultiTenant(d.Cfg.MultiTenant)
	}
	th := handlers.NewThumb(d.Store, d.Thumbs)
	th.AttachACL(d.ACL)
	th.AttachSigner(thumbSigner)
	ch := handlers.NewCapabilities(d.Caps, d.Store, d.Cfg.MultiTenant)
	// The AI assistant (task #269): its settings with the provider's key
	// sealed by FILEX_SECRET_KEY, and the explorer's routes. Its tools are the
	// MCP tools built below (aiMCP), attached once they exist.
	assistantBox, berr := secretbox.New(d.Cfg.SecretKey)
	if berr != nil {
		slog.Warn("assistant: no secret box; an API key cannot be stored", slog.String("err", berr.Error()))
		assistantBox = nil
	}
	assistantCfg := &handlers.AssistantConfig{Store: d.Store, Box: assistantBox}
	assistantH := handlers.NewAssistant(d.Store, assistantCfg, nil, d.ACL)
	d.Assistant = assistantH
	ch.Assistant = assistantH
	// The AI search: search by meaning and tag suggestions. The server wires
	// it with the queue and the text index it works on; a router built
	// without (a test) has its settings and nothing to index with.
	if d.AISearch == nil {
		d.AISearch = aisearch.New(&aisearch.Config{Store: d.Store, Box: assistantBox}, d.Store, nil, nil)
	}
	ch.AISearch = d.AISearch
	if d.AppPlugins != nil {
		reg := d.AppPlugins
		ch.AppDocs = func(r *http.Request) []newdoc.Type {
			return handlers.AppNewDocTypes(r.Context(), reg, auth.UserFrom(r.Context()))
		}
	}
	ch.Archive = archiveEngine
	// "Import from another cloud" (handlers/imports.go): the routes, and the
	// work behind the queue's import rows.
	importsH := handlers.NewImports(d.Store, d.StorageResolver, d.Ops, assistantBox, d.ImportSwitches)
	importsH.AttachACL(d.ACL)
	importsH.AttachE2EPolicy(d.E2EPolicy)
	importsH.AttachThumbs(d.Thumbs)
	importsH.AttachSearchIndex(d.Index)
	importsH.MultiTenant = d.Cfg.MultiTenant
	if d.Ops != nil {
		d.Ops.SetImporter(importsH)
		ch.Imports = importsH
	}
	// People's rules (handlers/rules.go), and the engine that runs them
	// through the same handler, as their owners.
	rulesH := handlers.NewRules(d.Store, d.StorageResolver, d.RuleSwitches)
	rulesH.AttachACL(d.ACL)
	rulesH.AttachOps(oh)
	rulesH.Notify, rulesH.MultiTenant, rulesH.Off = d.Notify, d.Cfg.MultiTenant, d.Cfg.Demo.Mode
	if d.Ops != nil {
		d.RuleEngine = rules.New(rules.Options{
			Store: d.Store, Do: rulesH, Queue: d.Ops, Notify: d.Notify, Switches: d.RuleSwitches, Off: d.Cfg.Demo.Mode,
		})
		rulesH.AttachEngine(d.RuleEngine)
		engine := d.RuleEngine
		writehook.ObserveWrites("rules", func(context.Context, int64, *model.Node, string, bool) { engine.Wake() })
		ch.Rules = rulesH
	}
	// What the explorer and the admin's Trash page may ask to run on the queue
	// (queued=1), and only what is wired: the manager renames on it, the trash
	// handler restores and purges on it.
	if d.Ops != nil {
		ch.Queued = []string{"rename", "rename-batch"}
		if d.Trash != nil {
			ch.Queued = append(ch.Queued, "restore", "purge")
		}
	}
	ch.E2EEscrow = d.E2EEscrow /* wiring:e2 */
	// The caller's own link ceiling (`share_link_max_days`) reads their
	// permission rules.
	ch.ACL = d.ACL
	// Who may encrypt here (`e2e_policy`, a signed-in caller's): the tenant
	// ceiling and the policy, internal/e2epolicy.
	ch.E2EPolicy = d.E2EPolicy
	// The vault level (encryption level 3): `e2e_vault`, FILEX_E2E_VAULT.
	ch.E2EVault = d.Cfg.E2EVault
	ch.FileLocks = d.Cfg.FileLocks
	// Push to browsers and the phone apps: `push_kinds`.
	ch.PushKinds = notify.PushKinds(webpush.UsableRelay(d.Cfg.Notify.Push.APNsRelay))
	if d.Staging.Enabled() {
		ch.ResumableUpload = handlers.ResumableInterop
	}
	// ⚠ Only a non-nil mailer: a nil *mailer.Service stored in the interface
	// would make the field say "not ready" on a build that never had mail
	// wired, which is a different fact from "the operator has not set it up".
	if d.Mailer != nil {
		ch.Mail = d.Mailer
	}
	// The address the connection guides print — see Capabilities.Get.
	ch.Tenants, ch.PublicURLSet = tenants, d.Cfg.PublicURLSet
	stg := handlers.NewStorages(d.Store, d.Worker)
	// The plugin conformance gate on storage save (handlers/plugin_gate.go).
	stg.Plugins = d.Plugins
	stg.StorageResolver = d.StorageResolver
	stg.ForgetStorage = d.ForgetStorage
	stg.ReplicaLinks = d.ReplicaLinks
	stg.DemoMode = d.Cfg.Demo.Mode
	stg.AuthLive = d.AuthLive
	ush := handlers.NewUsers(d.Store)
	ush.Protocols = d.ProtocolAuth
	ush.ACL = d.ACL
	ush.Imports = importsH
	ush.Mailer, ush.Tenants = d.Mailer, tenants
	ush.Templates = d.Templates
	// How an account's address changes: one handler (and one limit) for the
	// profile, the mailed link, an administrator's decision and the link a
	// refused sign-in mails.
	emailH := ush.EmailChanges
	emailH.Mailer, emailH.Templates, emailH.Tenants = d.Mailer, d.Templates, tenants
	auth.SetAddressOwnerNotice(emailH.NotifyOwner)
	if d.AuthLive != nil {
		ush.DirectoryFor = d.AuthLive.DirectoryFor
	}
	permH := handlers.NewPermissionsAdmin(d.Store, d.ACL)
	if d.AppPlugins != nil {
		permH.AppPermissions = d.AppPlugins.UserPermissions
	}
	permH.Notify = d.Notify
	groupsH := handlers.NewGroupsAdmin(d.Store, d.ACL)
	seth := handlers.NewSettings(d.Store)
	seth.AttachMailer(d.Mailer)
	seth.Templates = d.Templates
	seth.LoginGuard = d.LoginGuard
	// A demo's settings page is a public page: the sign-in settings'
	// addresses are masked (handlers/demo_redact.go).
	seth.DemoMode = d.Cfg.Demo.Mode
	returnOrigins := d.ReturnOrigins
	if returnOrigins == nil {
		returnOrigins = returnto.NewOrigins(d.Cfg.Auth.ReturnOrigins)
	}
	authh := handlers.NewAuth(d.Store, d.LocalAuth, d.OIDCAuth, d.Cfg.PublicURL, d.Cfg.MultiTenant, d.Cfg.CookieDomain)
	// The sign-in's redirects and the tenant hand-off are built on the
	// install's public address as it is now (a value saved on the panel
	// included) - never on the request's: nobody is signed in yet.
	authh.Tenants = tenants
	authh.OIDCLocalLogout = d.Cfg.Auth.OIDC.LocalLogout()
	authh.Guard = d.LoginGuard
	// The bot check on the password sign-in; a demo's one-click account is
	// its own form (demo_login).
	authh.Captcha = captchaH
	if d.Cfg.Demo.Mode {
		authh.DemoUser = strings.TrimSpace(d.Cfg.Demo.User)
		if authh.DemoUser == "" {
			authh.DemoUser = "demo@demo.com"
		}
	}
	// What a realm's sign-in may use (GET /api/auth/methods), and the
	// buttons the sign-in page first draws (/api/capabilities `auth_sso`).
	authh.Live = d.AuthLive
	// A sign-in an MCP authorization sent the person to continues wherever
	// the session is opened (handlers.MCPOAuth, the handoff ticket).
	authh.MCPOAuth = mcpOAuth
	// Where an SSO round may end outside filex (handlers/sso_return.go).
	authh.ReturnOrigins = returnOrigins
	ch.SSO = authh.SSOFor
	// Open registration (task #400): the sign-up on the sign-in page.
	regH := handlers.NewRegistration(d.Store)
	regH.Live, regH.LocalAuth, regH.MultiTenant = d.AuthLive, d.LocalAuth, d.Cfg.MultiTenant
	regH.Captcha = captchaH
	regH.Mailer, regH.Templates, regH.Tenants = d.Mailer, d.Templates, tenants
	if d.AuthLive != nil {
		regH.DirectoryFor = d.AuthLive.DirectoryFor
	}
	ch.Registration = regH.Open
	// The realm's derived addresses end in the installation's e-mail token;
	// server.New has already refused a bad one, so an error here is "unset".
	authh.EmailToken, _ = identity.EmailToken(d.Cfg.Auth.LoginEmailToken)
	if d.Cfg.MultiTenant {
		// A sign-in typed on the platform's address for a tenant with an
		// address of its own ends there (handlers.Auth.handOff).
		authh.Handoffs = auth.NewHandoffStore()
	}
	provH := handlers.NewProviders(d.Store, d.Cfg.MultiTenant)
	provH.DemoMode = d.Cfg.Demo.Mode
	provH.Imports = importsH
	sxh := handlers.NewSearch(d.Index, d.Store)
	sxh.AttachACL(d.ACL)
	sxh.AI = d.AISearch
	sxh.PlainMarks = mh.PlainMarks

	// New self-service + admin handlers.
	authSelf := handlers.NewAuthSelf(d.Store)
	authSelf.ACL = d.ACL
	authSelf.Protocols = d.ProtocolAuth
	authSelf.EmailChanges = emailH
	dashH := handlers.NewDashboard(d.Store, d.Caps, d.Queue)
	dashH.DemoMode = d.Cfg.Demo.Mode
	auditH := handlers.NewAudit(d.Store)
	// A demo's audit page is a public page. Hide the addresses of the people
	// reading it — see handlers/demo_redact.go.
	auditH.DemoMode = d.Cfg.Demo.Mode
	activityH := &handlers.FileActivity{Store: d.Store, Rec: d.Activity, DemoMode: d.Cfg.Demo.Mode}
	syncAdmH := handlers.NewSyncAdmin(d.Store)
	sharesAdmH := handlers.NewSharesAdmin(d.Store)
	sharesAdmH.AttachTenants(tenants)
	sharesAdmH.AttachApps(d.AppPlugins)
	// "Paylaştıklarım" / "My shares" — the USER-scoped half of the same
	// surface, plus the one audited door to a link's PIN. Not an admin route:
	// a plain account could not see its own links at all before this.
	sharesMineH := handlers.NewSharesMine(d.Store, d.Share)
	sharesMineH.AttachTenants(tenants)
	sharesMineH.AttachApps(d.AppPlugins)
	// Storage usage + cost (issue #20). The report bucket is an ordinary
	// storage, looked up by name, so the credentials and the encryption are
	// the ones the operator already configured rather than a second copy.
	usageH := &handlers.Usage{Svc: usage.NewService(d.Store,
		func(ctx context.Context, name string) (storage.Driver, error) {
			st, err := d.Store.GetStorageByName(ctx, name)
			if err != nil {
				return nil, err
			}
			return d.StorageResolver(st.ID)
		}, 0)}

	externalH := handlers.NewExternalAdmin(d.Store, d.Caps, d.External, envManagedExternal(d.Cfg))
	externalH.AttachPublicURL(d.Cfg.PublicURL, d.Cfg.PublicURLSet)
	externalH.AttachAddress(d.PublicAddress)
	externalH.AttachAppUIOrigin(d.Cfg.AppUIOrigin)
	externalH.AttachOfficeFrameOrigin(d.Cfg.ExternalServices.OnlyOffice.FrameOrigin)
	// The third leg. Without this the Test button can only say it did not
	// check the document server's route back to filex — which is where the
	// reporter of issue #17 spent two rounds.
	if d.OnlyOffice != nil {
		externalH.ReversePath = d.OnlyOffice.CheckReversePath
	}
	authProvH := handlers.NewAuthProviders(d.Store, d.AuthLive)
	authProvH.DemoMode = d.Cfg.Demo.Mode
	storagesAdmH := handlers.NewStoragesAdmin(d.Store)
	// Test probes a plugin driver properly (handlers/storages_admin.go).
	storagesAdmH.Plugins = d.Plugins
	usersAdmH := handlers.NewUsersAdmin(d.Store)
	usersAdmH.ACL = d.ACL
	usersAdmH.Protocols = d.ProtocolAuth
	usersAdmH.EmailChanges = emailH
	usersAdmH.Notify = d.Notify
	usersAdmH.Origin = tenants.FromRequest
	searchAdmH := handlers.NewSearchAdmin(d.Index, d.Store)
	queueH := handlers.NewQueue(d.Queue)
	queueH.AttachStore(d.Store)
	// The admin panel's search (task #168, handlers/panel_search.go). Each of
	// its sources is added below, next to the route it reads and behind that
	// route's own gate, so who may find what is who may open what.
	panelH := handlers.NewPanelSearch(d.Store, d.ACL)
	notifH := handlers.NewNotifications(d.Notify, d.Store, d.ACL)
	// The digest's background pass judges a person's held rows through the
	// bell this handler gives them (internal/notify digest.go): their tenant
	// on the context, then bellFor and the per-row pass.
	if d.Cfg.MultiTenant {
		notifH.UserScope = func(ctx context.Context, u *model.User) context.Context {
			return tenant.WithScope(ctx, auth.ScopeForUser(ctx, d.Store, u))
		}
	}
	if dg, ok := d.Notify.(notify.Digests); ok {
		dg.SetViewer(notifH.DigestViewer)
	}
	replicaH := handlers.NewReplica(d.Store, d.ReplicaService, d.ReplicaCron, d.ReplicaReloader)
	replicaH.Links = d.ReplicaLinks
	trashH := handlers.NewTrash(d.Trash, d.Store)
	trashH.AttachSearchIndex(d.Index)
	trashH.AttachACL(d.ACL)
	// "Empty the trash now" is an ops job (ops/trash_empty.go): the queue runs
	// the trash service's purge.
	if d.Ops != nil && d.Trash != nil {
		d.Ops.SetTrashEmptier(d.Trash)
		// What a delete at work has put in the trash is not a file without
		// an entry (trash/strays.go).
		d.Trash.DeletesSince = d.Ops.DeletesSince
		trashH.AttachOps(d.Ops)
		// …and so do a restore and a permanent delete asked with `queued=1`
		// (ops.OpRestore, ops.OpPurge).
		d.Ops.SetRestorer(trashH)
		d.Ops.SetPurger(trashH)
	}
	metaH := handlers.NewMeta(d.Store)
	// Starred / recent / tag rows carry the caller's `perm` like a folder
	// listing does — the explorer's context menu is the same in every view.
	metaH.AttachACL(d.ACL)
	metaH.FileLocks = mh.FileLocks
	metaH.AI = d.AISearch
	metaH.AttachThumbSigner(thumbSigner)
	if d.ThumbRefresh != nil {
		metaH.ThumbRefresh = d.ThumbRefresh
	}
	metaH.PlainMarks = mh.PlainMarks
	sharedH := handlers.NewShared(d.Store)
	// The vault rule the rows' `encrypted` asks (#189): the resolver it was
	// attached to above (AttachVaults).
	sharedH.AttachACL(d.ACL)
	sharedH.AttachThumbSigner(thumbSigner)
	if d.ThumbRefresh != nil {
		sharedH.ThumbRefresh = d.ThumbRefresh
	}
	sharedH.PlainMarks = mh.PlainMarks
	quotaH := handlers.NewQuota(d.Quota, d.Store)
	quotaH.AttachACL(d.ACL)
	if d.Worker != nil {
		// Drive usage says when it counts only part of a storage.
		quotaH.AttachLazy(d.Worker)
	}
	quotaH.AttachUploads(suh, d.Cfg.Upload.SweepInterval)
	saveTextH := handlers.NewSaveText(d.Store, d.StorageResolver)
	saveTextH.AttachACL(d.ACL)
	saveTextH.Manager = mh
	saveTextH.E2EPolicy = d.E2EPolicy
	saveTextH.AttachSearchIndex(d.Index)
	if d.Thumbs != nil {
		saveTextH.AttachThumbs(d.Thumbs)
	}
	if d.Versions != nil {
		// Snapshot the pre-edit bytes into version history before
		// every save-text write (Ada, translated from Turkish: "not a
		// damn thing showed up in the version history after a change"
		// — handler never tapped the versioning service).
		saveTextH.AttachVersions(d.Versions)
		// The pre-write gate: every destructive write surface calls
		// writehook.BeforeOverwrite, and it lands here.
		if d.Cfg.VersionsOnOverwrite {
			guard := d.Versions.GuardOverwrite
			if d.Cfg.VersionsFailOpen {
				// A one-shot boot line, because the per-overwrite WARN below
				// only fires when a write actually hits a failed snapshot. An
				// operator who flips this during a full-disk incident and then
				// forgets has no other way to notice the instance is still
				// running fail-open once the incident is over.
				slog.Warn("versions: fail-open is ON at boot -- a snapshot failure will let the overwrite through and log, instead of refusing the write (FILEX_VERSIONS_FAIL_OPEN=1)")
				writehook.ConfigureFailOpenGuard(guard)
			} else {
				writehook.ConfigureOverwriteGuard(guard)
			}
			// Its other half: a program that saves by replacement (Excel,
			// Word, an editor over a mount; GitHub #197) leaves the
			// document's previous content in the trash, and this makes it the
			// document's version instead (protocolsync, replacesave.go).
			writehook.ConfigureKeepAsVersion(d.Versions.KeepAsVersion)
			suh.AttachVersions(d.Versions.CopyAsVersion)
		} else {
			// ⚠ Explicitly nil, not merely "skip wiring". The guard is
			// process-wide state, so leaving whatever a previous BuildRouter
			// installed would let one instance keep snapshotting through
			// another instance's (possibly closed) store -- which is exactly
			// what happens in a test binary, where several routers are built
			// in one process.
			writehook.ConfigureOverwriteGuard(nil)
			writehook.ConfigureKeepAsVersion(nil)
			// The loudest of the two non-default states: the guard is not
			// wired at all, so every overwrite on this instance destroys the
			// prior bytes with no snapshot and no refusal. One line at boot,
			// not per-overwrite -- there is no per-write event to hang a log
			// line on when nothing runs.
			slog.Warn("versions: pre-write overwrite guard is DISABLED at boot -- an overwrite now destroys the prior bytes with no snapshot (FILEX_VERSIONS_ON_OVERWRITE=0)")
		}
	} else {
		// No versioning service at all: same reasoning as the branch above --
		// clear the process-wide guard rather than inheriting a stale one.
		writehook.ConfigureOverwriteGuard(nil)
		writehook.ConfigureKeepAsVersion(nil)
	}
	versionsH := handlers.NewVersions(d.Store, d.Versions)
	versionsH.AttachSearchIndex(d.Index)
	if d.Thumbs != nil {
		versionsH.Thumbs = d.Thumbs
	}
	versionsH.AttachACL(d.ACL)
	// Going back to an earlier moment (internal/rewind): the preview and the
	// run are jobs of the queue, and every byte goes the way the trash's and
	// the versions' own screens send it.
	rewindsH := &handlers.Rewinds{Store: d.Store}
	if d.Ops != nil && d.Trash != nil && d.Versions != nil {
		rewindSvc := &rewind.Service{
			Store: d.Store, Resolve: d.StorageResolver, Versions: d.Versions, Queue: d.Ops,
			ACL: d.ACL, CoEdit: d.CoEdit, Syncer: mh.Syncer, PutBack: trashH.PutBack, Replaced: versionsH.RestoredByRun,
			Refuses: handlers.RewindRefuses(d.Store, d.Cfg.MultiTenant),
		}
		if d.Cfg.FileLocks {
			rewindSvc.Locks = fileLocks
		}
		rewindsH.Service = rewindSvc
		d.Ops.SetRewinder(rewindSvc)
		rewindSvc.Fence(context.Background())
	}
	// wiring:e2 fxe watch — every rewrite of a single encrypted file (`.fxe`)
	// is audited by the server itself (e2e.fxe_header_rewritten), whatever
	// surface wrote it; a changed password or recovery slot deletes the older
	// versions that still open the file with the old secret. Installed every
	// time, nil-or-not: the observer list is process-wide.
	{
		watch := &fxewatch.Watch{Audit: d.Store, Owners: d.Store, Notify: d.Notify}
		if d.Versions != nil {
			watch.Versions = d.Versions
			watch.Resolver = d.Versions.Resolver
		}
		writehook.ObserveWrites("e2e.fxe-header", watch.OnWritten)
	}
	grantsH := handlers.NewGrants(d.Store, d.ACL)
	grantsH.AttachInvite(d.Share, d.Mailer, d.Cfg.PublicURL)
	grantsH.Templates = d.Templates
	grantsH.AttachTenants(tenants)
	grantsH.AttachBranding(brandingSrc)
	// "Get short link" (handlers/short_links.go): the shortener app keeps the
	// address; a mailed link carries it.
	shortH := &handlers.ShortLinks{Grants: grantsH, Apps: apH, Registry: d.AppPlugins}
	grantsH.ShortAddress = shortH.MailAddress
	ch.ShortLinks = shortH.Available
	uploadsH.Shorten = shortH.ForUpload
	selfTokensH := handlers.NewSelfTokens(d.Store, d.ACL, d.ProtocolAuth)
	desktopAuthH := handlers.NewDesktopAuth(d.Store)
	// Which permission each kind of grant needs (access.desktop, access.api),
	// and where an app connected by redirect may send the person back.
	desktopAuthH.ACL = d.ACL
	desktopAuthH.ReturnOrigins = returnOrigins
	desktopAuthH.Notify = d.Notify
	desktopAuthH.Origin = tenants.FromRequest
	// A phone connected from a QR code (handlers/device_pair.go).
	devicePairH := handlers.NewDevicePair(desktopAuthH)
	devicePairH.Origin = tenants.ForCaller
	devicePairH.Realm = tenants.FromRequest
	devicePairH.Branding = brandingSrc

	// ────── public viewer ──────
	r.Get("/api/files/share/{token}", sh.HandleMetadata)

	/* ────── the one public surface (v3) ──────
	   A download share, a file request and an app plugin's page are all
	   answered as JSON under /api/public/*, so the SPA renders the three with
	   one shell, one PIN gate and one expiry story. See
	   handlers/public_api.go. No session, no account.

	   ⚠ /api/p/* and /p/* are RETIRED. An app page is a share now, so its
	   link is /s/<token>; the old prefix answers a 301 so a link already in
	   somebody's inbox lands somewhere that can explain itself. */
	r.Get("/api/public/branding", pubAPI.Branding)
	// One added language's strings, fetched when somebody picks it (the
	// branding answer only LISTS the languages apps add).
	r.Get("/api/public/ui-locales/{code}", pubAPI.UILocale)
	// The public pages' sentences in one language (server.public.*): the
	// JavaScript pages read the same table the no-JavaScript ones render.
	r.Get("/api/public/strings", pubAPI.Strings)
	r.Route("/api/public/s/{token}", func(r chi.Router) {
		r.Get("/", pubAPI.Share)
		r.Post("/pin", pubAPI.SharePIN)
		r.Post("/event", pubAPI.Event)
		r.Get("/file/{ref}", pubAPI.File)
		r.Get("/entries", pubAPI.Entries)
		// An app's viewer on the link, where the administrator lets the app
		// run on links (handlers/public_app.go, wasmplugin/share_view.go).
		r.Get("/viewers", pubAPI.Viewers)
		r.Get("/app/{plugin}/{view}/read", pubAPI.AppRead)
		r.Post("/app/{plugin}/{view}/call", pubAPI.AppCall)
		// The page's text slots, in the visitor's language
		// (handlers/public_slots.go, internal/templates slot.share.*).
		r.Get("/slots", pubAPI.ShareSlots)
		// The page's identity: the link's tenant's (Ç3), the address's for a
		// token that names no live link (handlers.PublicAPI.LinkBranding).
		r.Get("/branding", pubAPI.ShareBranding)
	})
	r.Route("/api/public/d/{token}", func(r chi.Router) {
		r.Get("/", pubAPI.DropState)
		r.Post("/pin", pubAPI.DropPIN)
		// The bot check's pass for the upload below (handlers/captcha.go).
		r.Post("/captcha", captchaH.DropPass)
		r.Post("/upload", pubAPI.DropUpload)
		// The same upload in parts, for a drop larger than one part behind a
		// proxy that caps a request body (handlers/drop_chunked.go).
		r.Post("/upload/begin", pubAPI.DropChunkBegin)
		r.Put("/upload/{id}", pubAPI.DropChunkPut)
		r.Get("/upload/{id}", pubAPI.DropChunkStatus)
		// {id} is a file's id for a part, the upload's (`batch`) to finish
		// or give it up: one parameter name for chi's one tree position.
		r.Post("/upload/{id}/finish", pubAPI.DropChunkFinish)
		r.Delete("/upload/{id}", pubAPI.DropChunkAbort)
		r.Get("/slots", pubAPI.DropSlots)
		r.Get("/branding", pubAPI.DropBranding)
	})

	// ────── the bot check (internal/captcha) ──────
	// What a form draws, and the local fallback when the widget's script did
	// not load. No session, no secret, throttled per address.
	r.Get("/api/captcha/config", captchaH.Config)
	r.Post("/api/captcha/local/challenge", captchaH.LocalChallenge)
	r.Handle("/p/{token}", handlers.RetiredPagePrefix())
	r.Handle("/p/{token}/*", handlers.RetiredPagePrefix())
	r.Handle("/api/p/{token}", handlers.RetiredPageAPI())
	r.Handle("/api/p/{token}/*", handlers.RetiredPageAPI())

	r.Get("/s/{token}", sh.HandleDownload)
	r.Post("/s/{token}", sh.HandleDownload)      // PIN form posts to same URL
	r.Get("/s/{token}/f/*", sh.HandleBrowseFile) /* wiring:d2 — folder-share sub-file (gallery/list page) */

	// ────── public file-drop (upload link) ──────
	// GET renders the upload page (PIN gate first when protected); POST is
	// both the PIN-form submit and the multipart drop. No auth: the target
	// folder is resolved server-side from the token, and existing contents
	// are never listed ("blind drop").
	r.Get("/d/{token}", dh.Page)
	r.Post("/d/{token}", dh.Upload)

	// ────── upload ticket redeem (credential-free, single-use) ──────
	// PUT is what `curl -T` sends; POST accepts the same transfer as multipart
	// `file`. No auth by design: the destination was fixed when an authorized
	// caller minted the ticket, and the URL can do nothing but that one write.
	r.Put("/u/{ticket}", tuh.Upload)
	r.Post("/u/{ticket}", tuh.Upload)

	// ────── uploaders: the upload door and the deletion link ──────
	// No session on either. The door is authenticated by an uploader's key,
	// which no other route looks up (a leaked key adds files to one folder
	// and does nothing else); the deletion link is a credential for one
	// delete, and its GET never deletes - link previews fetch every URL.
	r.Post("/api/uploads", uploadsH.Upload)
	// filex-watch's door: no session, a filex-watch key that no other route
	// can even look up (apitoken.HashWatchKey); a leaked key makes filex look
	// at one storage's folders sooner and does nothing else.
	r.Post("/api/storages/{id}/watch/events", watchH.Events)
	r.Get("/x/{token}", udh.Page)
	r.Post("/x/{token}", udh.Delete)
	// Selection archive, redeem half. Credential-free on purpose and by the
	// same reasoning as /u/ above: the ticket authorizes exactly one archive,
	// was minted under an authenticated caller's own grants, is unguessable,
	// expires in minutes and is consumed on use. A one-file link (the
	// browser's drag-out, `"mode":"file"`) redeems here too, and is re-judged
	// as its owner at the redeem — see handlers/download_link.go.
	r.Get("/z/{ticket}", ah.DownloadArchive)

	// The page filex prints an app's PDF from (`ui.print`, task #189;
	// internal/printframe): the same for everybody, credential-free, reading
	// nothing on the server. Filex's pages frame it by path (pageOwnFrames);
	// it may be framed only by filex, the desktop app and the pages the
	// operator allows to frame filex (FILEX_FRAME_ANCESTORS).
	// ⚠ The path is printframe.Path, spelt out so docs/BACKEND.md's route
	// check reads it.
	printPage := printframe.Handler(d.Cfg.FrameAncestors)
	r.Get("/_print/", printPage)
	r.Head("/_print/", printPage)

	// An app's own interface (internal/wasmplugin uiserve.go): the approved
	// package's files, credential-free and cookieless by design — what makes
	// running them safe is the sandboxing policy every answer carries, built
	// from the app's grant, not who asked. Outside every auth chain and the
	// SPA fallback. docs/APP-PLUGINS-API.md → An app's own interface.
	if d.AppPlugins != nil {
		uiOrigin := appUIOrigin(d.Cfg.BasePath)
		if d.Cfg.AppUIOrigin != "" {
			// An origin of their own: the policy names it, and the rows the
			// explorer reads carry absolute addresses on it.
			fixed := d.Cfg.AppUIOrigin + strings.TrimRight(d.Cfg.BasePath, "/")
			uiOrigin = func(*http.Request) (string, bool) { return fixed, true }
			d.AppPlugins.SetUIOrigin(fixed)
		}
		ui := d.AppPlugins.UIHandler(uiOrigin)
		r.Get("/_appui/*", ui.ServeHTTP)
		r.Head("/_appui/*", ui.ServeHTTP)
		// An app's stream sessions (media:stream, task #385; wasmplugin
		// media_serve.go): on the interface origin like the interfaces, and
		// like them outside every auth chain - the token in the path is the
		// credential, a cookie is never read. The access log writes the path
		// without it (redactMediaPath). ⚠ The path is
		// wasmplugin.MediaPathPrefix, spelt out so docs/BACKEND.md's route
		// check reads it.
		media := d.AppPlugins.MediaHandler()
		r.Get("/_appui/_media/*", media.ServeHTTP)
		r.Head("/_appui/_media/*", media.ServeHTTP)
	}
	// The editor's frame (task #92): ONLYOFFICE's api.js runs here, on the
	// interface origin, instead of in filex's page. Only with that origin -
	// on filex's own host the interface route is refused (appUIHostSplit),
	// and a frame of filex's own origin would isolate nothing. Not an app:
	// served whether or not the app runtime is on. ⚠ The path is
	// onlyoffice.FramePath, spelt out so docs/BACKEND.md's route check reads it.
	if d.Cfg.AppUIOrigin != "" {
		r.Get("/_appui/_onlyoffice/editor", ooh.Frame)
		r.Head("/_appui/_onlyoffice/editor", ooh.Frame)
	}

	// ────── onlyoffice public endpoints (HMAC/JWT signed) ──────
	// The admin Test's reverse-path probe arrives at /fetch too, signed like a
	// document's (OnlyOffice.fetchProbe); it no longer has a door of its own.
	r.Get("/api/files/onlyoffice/fetch", ooh.Fetch)
	r.Post("/api/files/onlyoffice/callback", ooh.Callback)

	// ────── the reverse proxy's certificate questions ──────
	// Answered to the proxy ITSELF only (handlers.TLSHooks): which names it
	// may certify (Caddy on-demand TLS `ask`) and a tenant's own certificate
	// (`get_certificate http`). docs/TENANT-ADMIN.md.
	{
		var tlsBox *secretbox.Box
		if d.AuthLive != nil {
			tlsBox = d.AuthLive.Options().Box
		}
		tlsH := &handlers.TLSHooks{Store: d.Store, Box: tlsBox, PublicURL: d.Cfg.PublicURL, Address: d.PublicAddress, ShortLinks: routes}
		r.Get("/api/tls/ask", tlsH.Ask)
		r.Get("/api/tls/certificate", tlsH.Certificate)
	}

	// ────── auth (always public) ──────
	r.Route("/api/auth", func(r chi.Router) {
		r.Post("/login", authh.Login)
		// Open registration (handlers/registration.go): closed unless an
		// administrator opened it; the link the sign-up mails.
		r.Post("/register", regH.Register)
		r.Post("/register/verify", regH.Verify)
		// The tenant's-address half of a sign-in typed on the platform's
		// address (multi-tenant): a one-use ticket becomes the session here.
		r.Post("/handoff", authh.Handoff)
		r.Post("/logout", authh.Logout)
		// How a sign-in for the tenant the address and ?realm= name may go:
		// the password form, the recovery form, its SSO buttons
		// (docs/TENANT-ADMIN.md).
		r.Get("/methods", authh.Methods)
		r.Get("/oidc/start", authh.OIDCStart)
		r.Get("/oidc/callback", authh.OIDCCallback)
		// Where the sign-in a framed sign-in page opened in a window of its
		// own ends: "signed in, close this window" (handlers/sso_return.go).
		r.Get("/oidc/done", authh.OIDCDone)
		r.Get("/whoami", authh.WhoAmI)
		// Desktop authorization, app half. Unauthenticated on purpose: the
		// desktop has no session yet — holding the PKCE verifier IS the proof.
		r.Post("/desktop/exchange", desktopAuthH.Exchange)
		// The same, by a name that is not the desktop's: an app connected by
		// redirect (task #370). Closed while no trusted return address is
		// listed (0.63, connect_not_enabled); the desktop's door above is not.
		r.Post("/connect/exchange", desktopAuthH.ConnectExchange)
		// The phone's half of a pairing from a QR code: it has no session, the
		// one-time ticket lets it ask and the PKCE verifier collects the key,
		// after the person allowed it in the browser.
		r.Post("/device/claim", devicePairH.Claim)
		r.Post("/device/exchange", devicePairH.Exchange)
		r.Post("/device/confirm", devicePairH.Confirm)
		r.Post("/device/leave", devicePairH.Leave)
	})

	r.Post("/api/oauth/register", mcpOAuth.Register)
	r.Post("/api/oauth/token", mcpOAuth.Token)
	r.Post("/api/oauth/revoke", mcpOAuth.Revoke)
	r.Group(func(r chi.Router) {
		r.Use(auth.MiddlewareWithToken(d.Store, false))
		r.Use(tenantScope)
		r.Get("/api/oauth/authorize", mcpOAuth.Authorize)
		r.Post("/api/oauth/authorize", mcpOAuth.Authorize)
	})

	// ────── thumbs ──────
	// Authorized by EITHER a live URL signature (what a header-less <img> in a
	// third-party embed can carry -- the session cookie is SameSite=Lax, so it
	// is not sent cross-site) OR an authenticated caller who clears the node's
	// tenancy, root confinement and ACL. See handlers.Thumb.
	//
	// ⚠ Optional auth, not required auth: the signed path has to work with no
	// credentials at all, so a required-auth group would 401 a perfectly valid
	// stamped URL before the handler ever saw it. The refusal for "neither
	// proof" is the handler's own 401.
	//
	// ⚠ confine.Middleware runs so a `root:`-scoped token's ceiling is on the
	// context; it rewrites nothing here (no ?path=, no JSON body) but the
	// handler needs confine.RootFrom to filter by node.
	r.Group(func(r chi.Router) {
		r.Use(auth.MiddlewareWithToken(d.Store, false))
		// A token that names no `read` sees no thumbnail (auth/token_verbs.go);
		// a signed URL carries no token and is judged by its signature.
		r.Use(auth.RequireVerb(auth.VerbRead))
		r.Use(tenantScope)
		r.Use(confine.Middleware)
		r.Get("/api/files/thumb/{id}", th.Serve)
	})

	// ────── folder appearance pictures (filex 0.66, GitHub #157) ──────
	// The emblem or uploaded SVG a folder's `look.icon_url` names, which the
	// explorer fetches with its own credentials and paints as a CSS mask
	// (packages/core composables/useLookIcons). Required auth: unlike a
	// thumbnail there is no header-less <img> to serve, and an uploaded icon
	// is bound to its tenant (handlers.FolderLooks.Icon).
	looksH := handlers.NewFolderLooks(d.Store)
	r.Group(func(r chi.Router) {
		r.Use(auth.MiddlewareWithToken(d.Store, true))
		r.Use(auth.RequireVerb(auth.VerbRead))
		r.Use(tenantScope)
		r.Get("/api/folder-looks/emblems/{file}", looksH.Emblem)
		r.Get("/api/folder-looks/icons/{tenant}/{file}", looksH.Icon)
	})

	// ────── public capabilities ──────
	// Embedders + the SPA both call /api/files/capabilities; keep the
	// historical /api/capabilities working for older callers, but make
	// the file-namespaced path the documented one.
	// ⚠ Wrapped in auth.AnnotateToken so the answer can carry `caller_kind`:
	// the explorer asks capabilities whether this caller is a person or an app
	// token (migration 00030), and an unwrapped route sees no token at all and
	// would report every embed as a person.
	//
	// ⚠ AnnotateToken, NOT MiddlewareWithToken(store, false). The latter is
	// "optional auth" but it still REJECTS in three cases (disabled account,
	// unknown X-Filex-Token-User, and it runs the session drivers) — and this
	// route is fetched by the login screen and the public share/drop pages. A
	// disabled user's browser still holds a cookie, so that chain would have
	// made the login page's capabilities probe answer 403. This one cannot
	// reject at all: anything unusable is simply anonymous, which reports as
	// "user".
	//
	// ⚠ auth.AnnotateUser for the same reason, one layer up: the answer also
	// carries the operator's external-service HOSTS, and an anonymous caller
	// gets told only WHETHER a capability is on, never where it lives. Like
	// AnnotateToken it never rejects — an unusable credential is anonymous.
	r.Group(func(r chi.Router) {
		r.Use(auth.AnnotateToken(d.Store))
		r.Use(auth.AnnotateUser())
		r.Get("/api/capabilities", ch.Get)
		r.Get("/api/files/capabilities", ch.Get)
	})

	/* ────── wiring:e1 — branding ──────
	   Settings-driven identity for the public share/drop/PIN pages + the
	   admin SPA login. One shared source: the Settings handler invalidates
	   it on branding.* writes; Share/Drop render through it; GET
	   /api/branding is public (the login page fetches it pre-session). */
	// brandingSrc itself is made above, beside the public shell.
	sh.AttachBranding(brandingSrc)
	dh.AttachBranding(brandingSrc)
	udh.AttachBranding(brandingSrc)
	udh.AttachTemplates(d.Templates)
	seth.AttachBranding(brandingSrc)
	pubAPI.AttachBranding(brandingSrc)
	r.Get("/api/branding", handlers.NewBranding(brandingSrc).Get)
	/* ────── /wiring:e1 ────── */

	/* ────── tema:v1 — operator-defined themes ──────
	   One shared source, the same pattern branding uses: the admin handler
	   invalidates it on every write, the public pages render through it, and
	   GET /api/appearance is public because the login page and every share
	   page need the palette before a session exists.

	   ⚠ The source is attached to brandingSrc as well, because the
	   server-rendered public pages (share / PIN / drop / signing) build their
	   chrome through publicChromeFor and that is where the instance theme has
	   to reach them. Without this line those pages keep the stock palette and
	   the feature is silently half-present — the admin panel themed, the page
	   a customer actually sees not. */
	appearanceSrc := handlers.NewAppearanceSource(d.Store)
	brandingSrc.AttachAppearance(appearanceSrc)
	seth.AttachAppearance(appearanceSrc)
	r.Get("/api/appearance", handlers.NewAppearance(appearanceSrc).Get)
	/* ────── /tema:v1 ────── */

	/* kimlik:e3 cloud */
	// Cloud self-signup PREPARATION (v0.7 "Kimlik", docs/CLOUD.md). Master-
	// gated by FILEX_CLOUD: while the flag is off — the default — this block
	// is skipped entirely, so no /api/cloud route registers, capabilities
	// carry no cloud field and behavior is byte-identical to a build without
	// the feature. Signup reuses the same provider-provisioning primitive as
	// /api/admin/providers (a tenant IS a provider row).
	if d.Cfg.Cloud.Enabled {
		cloudSvc := cloudpkg.New(d.Store, d.Mailer, d.Cfg.Cloud.PlansJSON, d.Cfg.Cloud.BaseHost)
		cloudSvc.AttachTemplates(d.Templates)
		cloudH := handlers.NewCloud(cloudSvc, cloudpkg.NewStripe(d.Cfg.Cloud.StripeSecret), d.Cfg.MultiTenant)
		cloudH.WebhookSecret = d.Cfg.Cloud.StripeWebhookSecret
		cloudH.Origin = tenants.ForProvider
		r.Route("/api/cloud", cloudH.Register)
		ch.CloudEnabled = true
	}

	// Realtime hub for live folder updates + presence over WebSocket.
	// SetChangeEmitter wires the file-mutation handlers to broadcast into it;
	// a nil emitter (unwired) is a safe no-op.
	hub := realtime.NewHub()
	// Issue #27: every change also schedules a recompute of that storage's
	// folder sizes (debounced, with a ceiling), so a move/upload/delete shows
	// the right totals without waiting for the next sync. Wrapped HERE, once,
	// so the HTTP handlers and the protocol servers below share it.
	sizes := syncpkg.NewSizeRefresher(func(ctx context.Context, storageID int64) error {
		return syncpkg.RecomputeFolderSizes(ctx, d.Store, storageID)
	}, hub, 2*time.Second, 15*time.Second)
	// H10: the change log sits in front of the chain, so it records exactly
	// what the hub and the size refresher are told, and a sync client can ask
	// "anything new under my folder?" (action=changes) instead of re-listing
	// its whole tree every round. The refresher's own listing refreshes go
	// straight to the hub and are, correctly, not changes.
	changes := realtime.NewChangeLog(realtime.DefaultChangeLogCapacity)
	mh.AttachChangeLog(changes)
	emitter := changes.Wrap(sizes.Wrap(hub))
	handlers.SetChangeEmitter(emitter)
	// A vault's own frames (vault.generation, vault.lock) go straight to the
	// hub: they are not changes of anybody's folder listing.
	handlers.SetVaultEmitter(hub)
	// #196 - "what you may do may have changed" (realtime/access.go): a grant,
	// an encryption policy or approval (the handlers), and every write that
	// invalidates the cached permissions - a role, a rule, a group, a
	// person's role - through perm's hook: to the accounts it names, else the
	// writer's tenant, else (the platform's change) everybody. The frame names
	// nothing; open explorers ask their menu answers again.
	handlers.SetAccessEmitter(hub)
	perm.SetInvalidateHook(func(ctx context.Context, userIDs []int64) {
		handlers.EmitAccessChangedFor(ctx, userIDs...)
	})
	// A new row in somebody's bell is said on the live socket too, so the bell
	// asks at once instead of at its next poll (realtime/bell.go). ⚠ With
	// tenants a broadcast is left to the poll: the frame's timing alone would
	// tell one tenant that something happened in another.
	if bn, ok := d.Notify.(interface{ SetBellNews(func(*int64)) }); ok {
		multiTenant := d.Cfg.MultiTenant
		bn.SetBellNews(func(userID *int64) {
			switch {
			case userID != nil:
				hub.BellChanged(*userID)
			case !multiTenant:
				hub.BellChangedEverywhere()
			}
		})
	}
	// The lazy catalogue announces what its folder reconciles find through
	// the same chain: a change made outside filex reaches open explorers,
	// the size refresher and the desktop's tree_change watchers.
	if d.Worker != nil {
		d.Worker.AttachEmitter(emitter)
		// …and keeps every folder a desktop sync pair mirrors current, which
		// it learns from the live recursive watches.
		d.Worker.AttachPairRoots(hub.WatchedRoots)
	}
	// The protocol servers (WebDAV, S3, SFTP, FTPS, NFS) reach the catalogue
	// through internal/protocolsync rather than through these handlers, so the
	// same hub has to be wired there too — otherwise a file written over any
	// of them lands in the DB and the index while every open explorer keeps
	// showing the old listing. Package-level on purpose: s3api is constructed
	// at the top of this function and the SFTP/FTPS/NFS servers live in
	// internal/server, so a field would make this depend on wiring order.
	protocolsync.SetChangeEmitter(emitter)
	// A thumbnail drawn in the background (listing or sync asked for it) is
	// announced as a DERIVED change: open explorers reload the folder and get
	// the new picture, and the folder above it reloads for its mosaic. Straight
	// to the hub, like the size refresher's own announcements: a new picture
	// is not a change of anybody's files, so it is neither logged for sync
	// clients nor a reason to recompute folder sizes.
	if d.ThumbRefresh != nil {
		d.ThumbRefresh.OnRendered(func(n *model.Node) {
			dir := path.Dir("/" + strings.TrimPrefix(n.Path, "/"))
			hub.EmitChange(n.StorageID, dir, realtime.ChangeEvent{Action: "modify", Name: n.Name, Derived: true})
			if dir != "/" {
				hub.EmitChange(n.StorageID, path.Dir(dir), realtime.ChangeEvent{Action: "modify", Name: path.Base(dir), Derived: true})
			}
		})
	}
	// A file found unencrypted in an encrypted folder (or encrypted since) is
	// announced the same way: explorers showing the folder draw the mark.
	// Installed nil-or-not: the observer list is process-wide.
	if d.PlainMarks != nil {
		d.PlainMarks.OnChange(func(n *model.Node) {
			dir := path.Dir("/" + strings.TrimPrefix(n.Path, "/"))
			hub.EmitChange(n.StorageID, dir, realtime.ChangeEvent{Action: "modify", Name: n.Name, Derived: true})
		})
	}
	writehook.ObserveWrites("e2e.plain-mark", d.PlainMarks.OnWritten)
	// A folder's appearance an app wrote (GitHub #157) is announced the same
	// way, to the folder's parent: every explorer showing the folder reloads
	// and draws the new colour. Nobody's files changed.
	if d.AppPlugins != nil {
		d.AppPlugins.OnFolderLook(func(storageID int64, rel string) {
			p := "/" + strings.Trim(rel, "/")
			hub.EmitChange(storageID, path.Dir(p), realtime.ChangeEvent{Action: "modify", Name: path.Base(p), Derived: true})
		})
	}

	// Somebody opened a file for editing, closed it, lost the lock or let it
	// run out: explorers showing the folder draw the mark, or take it away.
	// Nobody's files changed, so straight to the hub too. ⚠ The frame names
	// neither the person nor the file: a folder is also open to people who may
	// only pass through it.
	if d.Cfg.FileLocks {
		fileLocks.Announce(func(storageID int64, rel string, infinite bool) {
			hub.EmitChange(storageID, path.Dir("/"+rel), realtime.ChangeEvent{Action: "modify", Derived: true})
			if infinite && rel != "" {
				hub.EmitChange(storageID, "/"+rel, realtime.ChangeEvent{Action: "modify", Derived: true})
			}
		})
	}

	/* bag:b3 event */
	// Wire the notify sink so the mutation handlers can emit canonical
	// file/share events (file.uploaded, file.updated, share.created, …) to webhook v2
	// targets. Nil-safe: an unwired sink disables emission.
	handlers.SetNotifySink(d.Notify)

	/* koru:k2 av */
	// Wire the async antivirus-scan sink the upload surfaces call after a
	// write (upload finalize, manager vfUpload, public drop). Nil-safe:
	// unwired (no ClamAV binary / no queue) disables scanning.
	handlers.SetAntivirusEnqueue(d.AVScan)
	handlers.SetAntivirusEnqueueAfterSave(d.AVScanAfterSave)

	// Writehook — the single post-write side-effect gate (AV enqueue +
	// canonical file event) every write surface routes through with its
	// origin stamp (manager/ai/sharex/dav/ops). Same sinks as above; both
	// nil-safe.
	writehook.Configure(d.AVScan, d.Notify)
	// …and the debounced twin, for the surfaces that save repeatedly during a
	// single editing session (writehook.OnFileSaved). nil falls back to the
	// immediate scan, never to no scan.
	writehook.ConfigureSaveScan(d.AVScanAfterSave)
	// wiring:e2 keyfile — every rewrite of an encrypted folder's key file is
	// audited by the server itself; a changed password or recovery slot tells
	// the folder's owner and, when the writer is its owner or an
	// administrator, deletes the key file's old versions (they wrap the
	// folder key under the old secret; e2e/slotchange). Set explicitly,
	// nil-or-not: process-wide state must not be inherited from another
	// router built in the same process.
	{
		watch := &keyfilewatch.Watch{Audit: d.Store, Owners: d.Store, Notify: d.Notify}
		if d.Versions != nil {
			watch.Versions = d.Versions
			watch.Resolver = d.Versions.Resolver
		}
		writehook.ConfigureAfterWrite(watch.OnWritten)
	}
	wsTickets := realtime.NewTicketStore()
	wsh := handlers.NewWS(d.Store, d.ACL, hub, wsTickets, d.Cfg.PublicURL)
	// An approved app version (an upgrade, a roll-back) reaches every open
	// explorer, so an interface open on the old one offers to reload.
	if d.AppPlugins != nil {
		d.AppPlugins.SetUpgradeListener(hub.AppUpdated)
		// ...and any change of what the apps offer (installed, switched, removed,
		// its actions, a license) reaches every page that lists them.
		d.AppPlugins.SetAppsListener(func(tenant int64) {
			if tenant > 0 {
				hub.AppsChangedInTenant(tenant)
				return
			}
			hub.AppsChanged()
		})
	}
	wsh.PublicURLSet = d.Cfg.PublicURLSet
	// Editing together (handlers/coedit.go): the relay's routes under the
	// app interfaces' own, and its socket beside the realtime one.
	coH := handlers.NewCoEdit(apH, d.CoEdit, wsh)
	// A session follows its file, and while somebody writes in it, it is who
	// has the file for a mounted drive and WebDAV.
	protocolsync.ObserveMoves(coH.FileMoved)
	if d.Cfg.FileLocks && d.CoEdit != nil {
		d.CoEdit.AttachLocks(fileLocks)
	}
	// The shared resolver: its address says whether anybody named one (a value
	// saved on the panel included), and while nobody did, the socket address
	// is the one the browser reached filex at (tenanturl.Resolver.ForCaller).
	wsh.AttachTenants(tenants)
	// A ticketed upgrade authenticates after every middleware has run, so the
	// handler has to attach the tenant scope itself — and only when
	// auth.TenantResolver below would have. See handlers.WS.MultiTenant.
	wsh.AttachMultiTenant(d.Cfg.MultiTenant)
	if d.Worker != nil {
		// A desktop sync pair's recursive watch makes a lazy storage
		// catalogue that subtree in full (its upload precondition reads it).
		wsh.AttachLazy(d.Worker)
	}

	// Live-collaboration WebSocket (folder change events + presence). OPTIONAL
	// auth (required=false): a session cookie / API token sets the user for the
	// native panel, while a ticket-only cross-origin upgrade from the embedded
	// webcomponent passes through so wsh.Handle can authenticate it via ?ticket
	// (a required-auth group would 401 the cookieless embedded connection before
	// the handler ever sees the ticket). Outside /api/files → no confine.
	r.Group(func(r chi.Router) {
		r.Use(auth.MiddlewareWithToken(d.Store, false))
		r.Use(auth.RequireVerb(auth.VerbRead))
		r.Use(tenantScope)
		r.Get("/api/ws", wsh.Handle)
		// A co-editing member's socket (handlers/coedit.go): authenticated
		// by the single-use ticket its join or …/ticket minted.
		r.Get("/api/coedit/ws", coH.Socket)
	})

	// ────── authenticated user routes ──────
	r.Group(func(r chi.Router) {
		// Accept EITHER a cookie/JWT session (native panel) OR a root-confined
		// API token (host apps proxying the embedded explorer). Token absent →
		// falls through to the session chain, so existing auth is unchanged.
		r.Use(handlers.RefusedDocumentPage(d.Templates))
		r.Use(auth.MiddlewareWithToken(d.Store, true))
		// ⚠⚠ A token does what its verbs name, here as on /api/ai
		// (auth/token_verbs.go). Every route in this group needs `read`; the
		// ones that change files add `write` and the ones that remove files
		// add `delete`, route by route below. The personal state a person
		// keeps whatever their role — preferences, stars, recents, personal
		// tags, the bell, their own API/S3/SSH keys and NFS exports (each with
		// its own ceiling) — needs `read` only. Comments need the token's
		// `comments` permission instead (`comments:rw` to add and delete,
		// auth/token_perms.go; asked by the handler). Changing the account
		// itself (profile, password, two-factor) needs `write`, below.
		// A new route that changes files must say `write` or `delete`;
		// handlers/token_verbs_test.go walks this group and goes red if not.
		r.Use(auth.RequireVerb(auth.VerbRead))
		// Resolve the tenant (provider) scope from the user (no-op unless
		// multi-tenant mode is on). See docs/MULTI-TENANCY.md.
		r.Use(tenantScope)
		// Audit curated self-service + file mutations (profile, password,
		// TOTP, shares, file deletes — shouldAudit() filters the rest).
		r.Use(auth.AuditMiddleware(d.Store))

		// Self-service profile/password/TOTP.
		// Avoid `r.Route("/api/auth", …)` here because chi forbids
		// re-mounting an already-mounted path (the public /api/auth Route
		// above owns it). We declare each leaf path inline instead.
		r.Get("/api/auth/me", authSelf.Me)
		// What this account may do (internal/perm), so the file manager can
		// hide what would only answer 403.
		r.Get("/api/auth/me/permissions", permH.MyPermissions)
		// tema:v1 — the operator stylesheet, for signed-in browsers only.
		// ⚠ Deliberately NOT on the public /api/branding payload any more:
		// that is the fetch the LOGIN PAGE makes, and a sheet delivered there
		// is a sheet that can hide the sign-in form. See custom_css.go.
		r.Get("/api/me/custom-css", handlers.NewCustomCSS(d.Store).Get)
		// account.edit: a shared or demo login can be locked out of changing
		// its own profile and password (File Browser's "lock password").
		//
		// Changing the account itself — profile, password, two-factor — is a
		// write: a token that may only read (`read`) must not be able to take
		// the account over by setting a new password or switching two-factor
		// off (the maintainer, 2026-09-28: "write iste"). Every desktop pairing carries
		// `write` — a viewer's too (handlers.desktopScopes), whose role still
		// keeps it from changing files — so the desktop's account dialog does
		// what the web one does, for every role.
		accountWrite := auth.RequireVerb(auth.VerbWrite)
		r.With(accountWrite, handlers.RequirePermission(d.ACL, perm.AccountEdit)).Patch("/api/auth/profile", authSelf.UpdateProfile)
		// The address a person asked for, or the one they have that nobody
		// confirmed (handlers/email_changes.go).
		r.With(accountWrite, handlers.RequirePermission(d.ACL, perm.AccountEdit)).Post("/api/auth/profile/email/verify", emailH.Verify)
		r.With(accountWrite, handlers.RequirePermission(d.ACL, perm.AccountEdit)).Post("/api/auth/profile/email/confirm", emailH.Confirm)
		r.With(accountWrite, handlers.RequirePermission(d.ACL, perm.AccountEdit)).Delete("/api/auth/profile/email", emailH.Cancel)
		r.With(accountWrite, handlers.RequirePermission(d.ACL, perm.AccountEdit)).Post("/api/auth/password", authSelf.ChangePassword)
		r.With(accountWrite).Post("/api/auth/totp/enroll", authSelf.TotpEnroll)
		r.With(accountWrite).Post("/api/auth/totp/verify", authSelf.TotpVerify)
		r.With(accountWrite).Post("/api/auth/totp/disable", authSelf.TotpDisable)
		// "Would this address / username be accepted?" while a form is being
		// typed: the save's own rules and words (handlers/account_check.go,
		// 0.54 audit B15). Writes nothing, so a read token may ask.
		r.Post("/api/auth/account/check", authSelf.CheckAccount)

		// ────── self-service CREDENTIAL surfaces ──────
		// Every route in this group answers the same question — "show me, and
		// let me mint, the credentials of the person calling" — so they share
		// one gate: an APP token has no such person and is refused here (403,
		// handlers.RequirePersonalCaller). Grouping beats four copied checks;
		// a new credential surface joins the rule by being registered inside
		// this block. ⚠ Confinement and role are different axes and are NOT
		// touched: a `root:`-scoped token may be a person's, a viewer is still
		// a person, and each surface keeps its own ceiling.
		r.Group(func(r chi.Router) {
			r.Use(handlers.RequirePersonalCaller)

			// S3 access keys — self-service, because a credential only an admin can
			// mint is one most people never get. The permission ceiling is enforced
			// by protocolauth.Issue (a key can only narrow its owner), not by who
			// is asking.
			s3keys := handlers.NewS3Keys(d.Store, d.ProtocolAuth, d.Cfg.S3, d.Cfg.PublicURL)
			s3keys.Origin = platformOrigin(tenants)
			r.Get("/api/auth/s3-keys", s3keys.List)
			r.With(handlers.RequirePermission(d.ACL, perm.AccessS3)).Post("/api/auth/s3-keys", s3keys.Create)
			r.With(handlers.RequirePermission(d.ACL, perm.AccessS3)).Post("/api/auth/s3-keys/{id}/state", s3keys.SetState)
			r.Delete("/api/auth/s3-keys/{id}", s3keys.Delete)

			// Self-service SSH keys, for the SFTP endpoint.
			//
			// ⚠ Not a follow-up to shipping SFTP: `ssh-copy-id` appends to
			// ~/.ssh/authorized_keys over a shell and filex has none, so without
			// this screen public-key authentication is unreachable and everybody
			// sends their account password to a file server instead.
			sshkeys := handlers.NewSSHKeys(d.Store, d.ProtocolAuth, d.Cfg.SFTP.Enabled,
				sftpHost(d.Cfg.PublicURL), sftpPort(d.Cfg.SFTP.Addr),
				ftpsFacts(d.Cfg, d.FTPSAddr))
			sshkeys.Origin = platformOrigin(tenants)
			r.Get("/api/auth/ssh-keys", sshkeys.List)
			r.With(handlers.RequirePermission(d.ACL, perm.AccessSFTP)).Post("/api/auth/ssh-keys", sshkeys.Create)
			r.With(handlers.RequirePermission(d.ACL, perm.AccessSFTP)).Post("/api/auth/ssh-keys/{id}/state", sshkeys.SetState)
			r.Delete("/api/auth/ssh-keys/{id}", sshkeys.Delete)

			// Self-service NFS exports. ⚠ The path a POST returns IS the
			// credential: NFSv3 cannot authenticate a request, so filex binds the
			// identity to a high-entropy export path instead (see
			// model.NFSExport). It is shown once and stored hashed.
			nfsexports := handlers.NewNFSExports(d.Store, d.ProtocolAuth, d.Cfg.NFS.Enabled,
				sftpHost(d.Cfg.PublicURL), portOf(d.Cfg.NFS.Addr, 2049))
			nfsexports.Origin = platformOrigin(tenants)
			r.Get("/api/auth/nfs-exports", nfsexports.List)
			r.With(handlers.RequirePermission(d.ACL, perm.AccessNFS)).Post("/api/auth/nfs-exports", nfsexports.Create)
			r.With(handlers.RequirePermission(d.ACL, perm.AccessNFS)).Post("/api/auth/nfs-exports/{id}/state", nfsexports.SetState)
			r.Delete("/api/auth/nfs-exports/{id}", nfsexports.Delete)

			// Self-service API tokens — any user (incl. non-admin user/viewer) may
			// mint tokens bound to themselves, capped to their role ceiling + own
			// grants (see handlers.SelfTokens). Admins also have /api/admin/ai-tokens.
			r.Get("/api/tokens", selfTokensH.List)
			r.With(handlers.RequirePermission(d.ACL, perm.AccessAPI)).Post("/api/tokens", selfTokensH.Create)
			r.With(handlers.RequirePermission(d.ACL, perm.AccessAPI)).Patch("/api/tokens/{id}", selfTokensH.Update)
			r.Delete("/api/tokens/{id}", selfTokensH.Delete)
			// The key a request is made with ends itself: "Sign out" in the
			// desktop and phone apps (task #454). Here, in this group, so an
			// app token is refused like on every credential surface; a
			// session gets 400 token_required from the handler.
			r.Delete("/api/auth/token", selfTokensH.RevokeSelf)

			// Self-service uploaders - a screenshot tool's, a shortcut's, a
			// script's own key, folder and link rule (handlers/uploaders.go).
			// access.api, as for an API token: the key is used from outside the
			// web app. Deleting asks nothing.
			uploadersH := handlers.NewUploaders(d.Store, d.StorageResolver, d.Cfg.PublicURL)
			uploadersH.ShortLinks = shortH.Available
			uploadersH.AttachACL(d.ACL)
			uploadersH.AttachTenants(tenants)
			r.Get("/api/auth/uploaders", uploadersH.List)
			r.With(handlers.RequirePermission(d.ACL, perm.AccessAPI)).Post("/api/auth/uploaders", uploadersH.Create)
			r.With(handlers.RequirePermission(d.ACL, perm.AccessAPI)).Patch("/api/auth/uploaders/{id}", uploadersH.Update)
			r.With(handlers.RequirePermission(d.ACL, perm.AccessAPI)).Post("/api/auth/uploaders/{id}/key", uploadersH.RotateKey)
			r.Delete("/api/auth/uploaders/{id}", uploadersH.Delete)
		})

		// Desktop authorization, browser half. Session-authenticated: the SPA
		// calls this AFTER the user signed in however this install does it
		// (local, OIDC, passkey), which is the whole point — a native form in
		// the desktop app could never reach an SSO identity.
		//
		// ⚠ This group lets API tokens in; the handler turns every one of them
		// away (403 `session_required`), because it MINTS a credential and a
		// token must not be able to mint a wider one for its owner.
		r.With(handlers.RequirePermission(d.ACL, perm.AccessDesktop)).Post("/api/auth/desktop/complete", desktopAuthH.Complete)
		// An app connected with "Allow" (task #370): the consent step's
		// question, and the same browser half by a name that is not the
		// desktop's. The handler asks the permission of the kind of grant it
		// makes - access.api for a redirect, access.desktop for a deep link.
		r.Post("/api/auth/connect/check", desktopAuthH.Check)
		r.Post("/api/auth/connect/complete", desktopAuthH.Complete)
		// "Connect a phone": the browser's half of a pairing from a QR code
		// (handlers/device_pair.go). Session only, like the two above, and each
		// answer is about the caller's own code alone.
		r.With(handlers.RequirePermission(d.ACL, perm.AccessDesktop)).Post("/api/auth/device/start", devicePairH.Start)
		r.Get("/api/auth/device/{id}", devicePairH.Status)
		r.With(handlers.RequirePermission(d.ACL, perm.AccessDesktop)).Post("/api/auth/device/{id}/allow", devicePairH.Allow)
		r.Delete("/api/auth/device/{id}", devicePairH.Cancel)

		// gorunum:v3 — what this person chose about the interface itself
		// (theme, palette, density, language), one document per SURFACE
		// (`web` | `desktop`). In the database and not in localStorage,
		// because a theme picked in one browser was not there in the other.
		// See handlers/userprefs.go and migration 00047.
		upH := handlers.NewUserPrefs(d.Store)
		r.Route("/api/me/prefs", func(r chi.Router) {
			r.Get("/", upH.Get)
			r.Put("/", upH.Put)
		})

		// 0.50 - "always open this kind with this app": ONE record per
		// account, the same for the browser, the desktop app and every embed,
		// changed one kind at a time (handlers/openwith.go).
		owH := handlers.NewOpenWith(d.Store)
		r.Route("/api/me/open-with", func(r chi.Router) {
			r.Use(confine.Middleware)
			r.Get("/", owH.Get)
			r.Delete("/", owH.Clear)
			r.Put("/{ext}", owH.Put)
			r.Delete("/{ext}", owH.Forget)
		})

		// "Show recent files" on Home and in the side menu: one answer per account
		// (handlers/recentpref.go).
		r.Put("/api/me/recent", handlers.NewRecentPref(d.Store).Put)

		// ────── the caller's OWN public links ──────
		//
		// "Paylaştıklarım" / "My shares". /api/admin/shares stays what it is
		// (everybody's links, admin only); this is the half an ordinary person
		// has, and it is scoped in the STORE by `created_by = me`.
		//
		// ⚠ `confine.Middleware`, because a listed row carries the share TOKEN:
		// without it a root-confined token would be handed working public links
		// to files outside its folder (the same fault Share.HandleList already
		// fixes for the per-node listing).
		r.Route("/api/shares", func(r chi.Router) {
			r.Use(confine.Middleware)
			r.Get("/", sharesMineH.List)
			// ⚠⚠ RequirePersonalCaller: a share's PIN is a credential, and this
			// is the group's rule ("a new credential surface joins by being
			// registered inside it"). An APP token has no person behind it, so
			// it cannot read its owner's PINs — what it CAN still do is list,
			// above, which carries no secret. The owner's words were about two
			// people, not two machines: *"paylaşımın sahibi ve admin"*.
			r.With(handlers.RequirePersonalCaller).Get("/{id}/pin", sharesMineH.Pin)
		})

		// ────── the embedded store screen (#162) ──────
		//
		// A person who sees it (the administrator's settings, per tenant) reads
		// a trusted store's catalog through filex and leaves a request on the
		// Install requests list (handlers/app_store_view.go). A person's
		// screen: the handlers refuse an API key, and nothing here installs,
		// trusts or asks a store for a link.
		apStoreUser := handlers.NewAppStore(d.AppStore, handlers.NewAppPluginsAdmin(d.AppPlugins, d.AppPluginsDisabledReason), d.Cfg.Demo.Mode)
		apStoreUser.Requests = pluginRequests
		apStoreUser.Groups = d.Store
		// Storage plugins on the screen (#215): shown only where they run.
		apStoreUser.Plugins = d.Plugins
		r.Route("/api/app-store", apStoreUser.MountUser)

		// Per-user notifications (bell + history + read/unread).
		//
		// ⚠ confine.Middleware, as on /api/files and /api/shares: a notice names
		// files, so a token confined to one folder (`root:`, narrowed by
		// X-Filex-Root) reads — and marks read — only the notices about that
		// folder (handlers/notifications.go → bellJudge.inRoot). Without it the
		// same token that cannot list a folder could read its owner's bell
		// about everything in it.
		r.Route("/api/notifications", func(r chi.Router) {
			r.Use(confine.Middleware)
			r.Get("/", notifH.List)
			r.Get("/unread-count", notifH.UnreadCount)
			r.Post("/{id}/read", notifH.MarkRead)
			r.Post("/read-all", notifH.MarkAllRead)
			r.Get("/settings", notifH.GetSettings)
			r.Patch("/settings", notifH.UpdateSettings)
			// Web Push (task #191, handlers/notification_push.go): this
			// browser, or a phone app signed in with the person's own API
			// key, as one of the caller's devices. An app's key and one
			// confined to a folder are refused in the handler.
			r.Get("/push", notifH.PushStatus)
			r.Post("/push/subscriptions", notifH.PushSubscribe)
			r.Delete("/push/subscriptions/{id}", notifH.PushRemove)
			r.Post("/push/forget", notifH.PushForget)
			r.Post("/push/test", notifH.PushTest)
		})

		r.Route("/api/files", func(r chi.Router) {
			// Root confinement: a token's `root:` scope / X-Filex-Root header
			// locks every path-bearing request to one sub-folder (multi-tenant
			// isolation). No-op for unconfined (admin/native) callers.
			r.Use(confine.Middleware)
			// Token verbs on top of the group's `read` (see above).
			write := auth.RequireVerb(auth.VerbWrite)
			del := auth.RequireVerb(auth.VerbDelete)
			// Mint a short-lived WebSocket auth ticket. Lives under /api/files so
			// the embedded webcomponent reaches it through the host's existing
			// proxy (which injects the token); returns {ticket, ws_url} for a
			// direct cross-origin wss:// connection. Confinement is inherited.
			r.Post("/ws-ticket", wsh.Ticket)
			// The AI assistant's panel (handlers/assistant.go). Under
			// /api/files so an embed's proxy reaches it like every other door
			// of the explorer; its tools ask each verb and right themselves.
			// Listed here, not in a sub-router of the handler's, so the
			// OpenAPI and route-table gates see every one of them.
			r.Route("/assistant", func(r chi.Router) {
				r.Get("/", assistantH.Me)
				r.Put("/prefs", assistantH.SetPrefs)
				r.Get("/conversations", assistantH.List)
				r.Delete("/conversations", assistantH.DeleteAll)
				r.Get("/conversations/{id}", assistantH.Get)
				r.Delete("/conversations/{id}", assistantH.Delete)
				r.Post("/chat", assistantH.Chat)
				r.Post("/conversations/{id}/decide", assistantH.Decide)
				r.Post("/conversations/{id}/undo", assistantH.Undo)
			})
			r.Get("/manager", mh.List)
			// A PDF's preview on a path of its own (GitHub #124): the one API
			// path filex's pages may frame (pageOwnFrames), so Chrome shows a
			// PDF in the built-in viewer. Always a preview, only of a PDF.
			r.Get("/pdf/{name}", mh.PDF)
			// The verb follows ?action=: delete asks `delete`, every other
			// action `write` (Manager.Mutate asks it before dispatching).
			r.Post("/manager", mh.Mutate)
			r.Get("/manager/trash", trashH.List)
			// Whether entries of the caller's own trash listing hold exactly the
			// bytes of a file the caller has (sha256): the sync's "Delete from this
			// computer" deletes only what the server still has a copy of (#259).
			// A read: nothing changes, nothing of an entry comes back.
			r.Post("/manager/trash/same", trashH.Same)
			// What OTHER people shared with me. Sits beside the trash listing
			// because it is the same kind of surface: a virtual folder the
			// navigation panel opens, not a path under a storage.
			r.Get("/manager/shared-with-me", sharedH.SharedWithMe)
			r.With(write).Post("/manager/restore", trashH.Restore)
			r.Get("/stat", mh.Stat)
			r.Get("/read", mh.Read)
			// Search — POST is the canonical body-carrying endpoint;
			// GET is provided for the SPA's `?q=` polling form.
			r.Post("/search", sxh.Search)
			r.Get("/search", sxh.Search)
			r.Get("/saved-searches", sxh.SavedSearches)
			r.Post("/saved-searches", sxh.SavedSearches)
			r.Put("/saved-searches/{id}", sxh.SavedSearches)
			r.Delete("/saved-searches/{id}", sxh.SavedSearches)
			// The explorer's "Filter in this folder" box asks the search's own
			// name rule which of the rows it holds answer the typed words
			// (filex 0.54, task #207): one matcher, on the server.
			r.Post("/search/match", sxh.MatchNames)

			// Ops queue. POST submits a new op, GET ?status=running
			// returns the polling tray's list. /ops/{id} is the per-row
			// status check used by `opsApi.get`.
			r.Get("/ops", oh.List)
			// The verb follows the body's kind: delete asks `delete`, copy and
			// move `write` (Ops.Submit asks it once it has read the kind).
			r.Post("/ops", oh.Submit)
			r.Get("/ops/{id}", oh.Status)
			r.With(write).Post("/ops/{id}/cancel", oh.Cancel)
			r.With(write).Post("/ops/{id}/pause", oh.Pause)
			r.With(write).Post("/ops/{id}/resume", oh.Resume)
			r.With(write).Post("/ops/{id}/retry", oh.Retry)

			// "Import from another cloud" (handlers/imports.go): a person's own
			// account elsewhere, so an app token has none to connect. The run
			// is an ops row, cancelled like any other. The verb is asked before
			// the kind of key, as on every other route here.
			person := handlers.RequirePersonalCaller
			r.With(person).Get("/imports", importsH.List)
			r.With(write, person).Post("/imports", importsH.Create)
			r.With(write, person).Post("/imports/connect", importsH.Connect)
			r.With(write, person).Post("/imports/connect/{key}", importsH.Poll)
			r.With(write, person).Post("/imports/sources", importsH.ConnectPassword)
			r.With(person).Get("/imports/sources/{id}/folders", importsH.Folders)
			r.With(write, person).Post("/imports/sources/{id}/disconnect", importsH.Disconnect)
			r.With(person).Get("/imports/{id}", importsH.Get)
			r.With(write, person).Post("/imports/{id}/run", importsH.RunAgain)
			r.With(person).Get("/imports/{id}/problems", importsH.Problems)
			r.With(write, person).Delete("/imports/{id}", importsH.Delete)

			// What happens to files by itself (handlers/rules.go). A rule is a
			// person's and outlives the key that made it, so an app's key makes
			// none; one that deletes asks the key's `delete` in the handler.
			r.With(person).Get("/rules", rulesH.List)
			r.With(write, person).Post("/rules", rulesH.Create)
			r.With(person).Post("/rules/preview", rulesH.Preview)
			r.With(write, person).Put("/rules/{id}", rulesH.Update)
			r.With(write, person).Delete("/rules/{id}", rulesH.Delete)
			r.With(write, person).Post("/rules/{id}/enable", rulesH.Enable)
			r.With(write, person).Post("/rules/{id}/pause", rulesH.Pause)
			r.With(write, person).Post("/rules/{id}/run", rulesH.Run)
			r.With(person).Get("/rules/{id}/runs", rulesH.Runs)

			// "Get short link" (handlers/short_links.go): the shortener app
			// answers; the link must be one the caller may mail.
			r.Get("/short-links", shortH.Get)
			r.With(write).Post("/short-links", shortH.Post)

			// App plugins — the file-menu actions and views installed
			// plugins offer (handlers/app_plugins.go, docs/APP-PLUGINS.md).
			r.Route("/plugins", func(r chi.Router) {
				r.Get("/actions", apH.Actions)
				r.Get("/users", apH.Users)
				// An action a viewer may run needs `read`; one that writes asks
				// `write` itself (AppPlugins.authorise, from the level it needs).
				r.With(handlers.RequirePermission(d.ACL, perm.PluginsRun)).Post("/actions/{plugin}/{action}/run", apH.Run)
				r.Get("/views/{plugin}/{view}", apH.View)
				r.With(handlers.RequirePermission(d.ACL, perm.PluginsRun)).Post("/views/{plugin}/{view}/event", apH.ViewEvent)
				// An app's own interface (handlers/app_ui.go): its saves, and
				// its module. Running an app, like its views' events; saving
				// writes the file, so the token needs `write` too.
				r.With(write, handlers.RequirePermission(d.ACL, perm.PluginsRun)).Put("/ui/{plugin}/{view}/save", apH.UISave)
				r.With(handlers.RequirePermission(d.ACL, perm.PluginsRun)).Post("/ui/{plugin}/{view}/call", apH.UICall)
				// What an interface reads of the file it was opened with:
				// files:read and the kind checked here, then the preview
				// read (handlers/app_ui_read.go).
				r.With(handlers.RequirePermission(d.ACL, perm.PluginsRun)).Get("/ui/{plugin}/{view}/read", apH.UIRead)
				// Editing together (handlers/coedit.go, files:co-edit): a
				// member's writes ask `write` of a token; joining, reading
				// along and leaving are the person running an app.
				r.With(handlers.RequirePermission(d.ACL, perm.PluginsRun)).Route("/ui/{plugin}/{view}/coedit", func(r chi.Router) {
					r.Post("/join", coH.Join)
					r.With(write).Post("/{sid}/append", coH.Append)
					r.With(write).Post("/{sid}/lease", coH.Lease)
					// An encrypted folder's session: the key its starter
					// sealed with the folder key, kept as it is (0.56).
					r.With(write).Post("/{sid}/key", coH.Key)
					r.Post("/{sid}/ticket", coH.Ticket)
					r.Post("/{sid}/leave", coH.Leave)
					r.With(write).Put("/{sid}/blob/{name}", coH.PutBlob)
					r.Get("/{sid}/blob/{name}", coH.GetBlob)
				})
				// What an app reads about its own license, fx.license.get()
				// (handlers/app_store_intent.go).
				r.With(handlers.RequirePermission(d.ACL, perm.PluginsRun)).Get("/license/{plugin}", handlers.NewAppStore(d.AppStore, handlers.NewAppPluginsAdmin(d.AppPlugins, d.AppPluginsDisabledReason), d.Cfg.Demo.Mode).AppLicense)
			})

			// SFC's per-verb async endpoints — translate to ops.Submit.
			r.With(write).Post("/copy", oh.SubmitCopy)
			r.With(write).Post("/move", oh.SubmitMove)
			r.With(del).Post("/delete", oh.SubmitDelete)

			// The presigned S3 multipart upload (/upload/init, /finalize,
			// /abort) was removed in 0.54: no client spoke it any more. Every
			// upload is the staged one below, whose bytes pass through filex.

			// Staged uploads — driver-agnostic and resumable (docs/UPLOADS.md).
			// `begin` is declared before the `{id}` routes so chi cannot route
			// the literal segment into the parameter.
			r.With(write).Post("/upload/begin", suh.Begin)
			// The same upload as an operating system's own client sends it
			// (upload_resumable.go): the file in one request, resumed after a
			// dropped connection from the byte it stopped at.
			r.Options("/upload/resumable", suh.ResumableOptions)
			r.With(write).Post("/upload/resumable", suh.ResumableCreate)
			r.With(write).Head("/upload/resumable/{id}", suh.ResumableOffset)
			r.With(write).Patch("/upload/resumable/{id}", suh.ResumableAppend)
			r.With(write).Delete("/upload/resumable/{id}", suh.ResumableCancel)
			r.With(write).Put("/upload/{id}", suh.Put)
			r.Get("/upload/{id}", suh.Status)
			r.With(write).Post("/upload/{id}/commit", suh.Commit)
			// Abandoning one's own upload removes no file: `write`, as it began.
			r.With(write).Delete("/upload/{id}", suh.Abort)

			r.Post("/archive/list", ah.List)
			r.With(write).Post("/archive/extract", ah.Extract)
			r.With(write).Post("/archive/create", ah.Create)
			r.With(write).Post("/archive/add", ah.Add)
			// Mint only. The bytes come back from the public /z/{ticket}
			// below, because a download has to be a navigation and a
			// navigation carries no Authorization header.
			r.Post("/archive/download", ah.DownloadTicket)

			r.Get("/share", sh.HandleList)
			// A public link and its revocation are `write`, as on /api/ai.
			r.With(write).Post("/share", sh.HandleCreate)
			r.With(write).Delete("/share/{id}", sh.HandleDelete)

			// OnlyOffice editor config. The SFC's PreviewModal posts a
			// JSON body when it has the file context handy; the Editor
			// route falls back to GET with `?path=…`. Accept both so the
			// SFC's preview/"Aç" (Open) handoff doesn't 405. A token without
			// `write` gets the viewer, never the editor (OnlyOffice.Config).
			r.Get("/onlyoffice/config", ooh.Config)
			r.Post("/onlyoffice/config", ooh.Config)
			// After the editor's "Download failed": did the document server
			// ask for this document, and what did filex answer? Read-only,
			// for whoever may open the document (OnlyOffice.Diagnose, #80).
			r.Get("/onlyoffice/diagnose", ooh.Diagnose)
			// #184: the editor's session and a document that changed outside
			// it - is it still current, and the person's answer (mine /
			// theirs). Asking needs view; answering checks files.modify and a
			// token that may write in the handler (OnlyOffice.Session).
			r.Post("/onlyoffice/session", ooh.Session)

			// Plain-text save target for the SFC's code/markdown editor.
			r.With(write).Post("/save-text", saveTextH.Save)

			// Drafts (issue #71): a new document until its first save —
			// handlers/drafts.go, docs/API.md → Drafts. `count` is declared
			// before `{key}` so chi cannot route the literal into the key.
			r.Route("/drafts", func(r chi.Router) {
				r.Get("/", mh.ListDrafts)
				r.With(write).Post("/", mh.CreateDraft)
				r.Get("/count", mh.CountDrafts)
				r.Get("/{key}", mh.GetDraft)
				r.With(write).Post("/{key}/save", mh.SaveDraft)
				r.With(del).Delete("/{key}", mh.DiscardDraft)
			})

			// Per-file/per-folder permissions panel (RBAC). Owner/admin only —
			// enforced inside the handler, not the route.
			r.Get("/permissions", grantsH.List)
			r.With(write).Post("/permissions", grantsH.Create)
			r.With(write).Patch("/permissions/{id}", grantsH.Update)
			r.With(write).Delete("/permissions/{id}", grantsH.Delete)
			r.Get("/permissions/resolve", grantsH.Resolve)
			r.Get("/permissions/users", grantsH.SearchUsers)
			// A group's grants have their own ids (group_file_grants); the
			// fixed "groups" segment keeps them apart from a person's {id}.
			r.Get("/permissions/groups", grantsH.SearchGroups)
			r.With(write).Patch("/permissions/groups/{id}", grantsH.UpdateGroup)
			r.With(write).Delete("/permissions/groups/{id}", grantsH.DeleteGroup)
			r.With(write).Post("/permissions/invite", grantsH.Invite)
			r.With(write).Post("/permissions/share-mail", grantsH.ShareMail)
			// The share mail's words without the mail, for the OS share sheet.
			r.Get("/permissions/share-message", grantsH.ShareMessage)

			// Per-user metadata: starred flag, recently-opened — and tags,
			// which since v0.43.0 are PERSONAL (the caller's own, like a
			// star) or TEAM (the tenant's, edit permission to change); see
			// handlers/tags.go. This comment used to say "Per-user metadata:
			// tags" while every tag was shared by the whole instance — the
			// tester's finding of 2026-09-22.
			r.Route("/manager/tags", func(r chi.Router) {
				r.Get("/", metaH.GetTags)
				// A personal tag needs `read`, like a star; changing a TEAM tag
				// edits the file's shared description and asks `write`
				// (Meta.SetTags caps the level it hands tagOps).
				r.With(handlers.RequirePermission(d.ACL, perm.FilesTag)).Post("/", metaH.SetTags)
				// Tags that would fit a file (docs/AI-SEARCH.md). It writes
				// none: what the person accepts comes back through the POST
				// above. Gated like it - there is nothing to suggest to
				// somebody who may not tag.
				r.With(handlers.RequirePermission(d.ACL, perm.FilesTag)).Post("/suggest", metaH.SuggestTags)
				// Every tag the caller can see, both kinds (Tags panel, Tagged files page).
				r.Get("/all", metaH.ListAllTags)
			})
			// Nodes carrying a given tag (?tag=…&limit=…).
			r.Get("/manager/tagged", metaH.TaggedNodes)
			r.Route("/manager/star", func(r chi.Router) {
				r.Post("/", metaH.SetStar)
				r.Get("/list", metaH.ListStarred)
			})
			r.Route("/manager/recent", func(r chi.Router) {
				r.Get("/", metaH.ListRecent)
				r.Post("/", metaH.SetRecent)
			})

			// tablo:t1 — how this person left each folder (view mode, sort,
			// column widths/order/visibility). One JSON document per user, on
			// the user row rather than in the browser, because localStorage is
			// per BROWSER and a shared machine would hand the next account the
			// previous one's arrangements. See handlers/viewprefs.go.
			vpH := handlers.NewViewPrefs(d.Store)
			r.Route("/manager/view-prefs", func(r chi.Router) {
				r.Get("/", vpH.Get)
				r.Put("/", vpH.Put)
			})

			/* calisma:d3 comments */
			// Node comments — flat chronological threads on files/folders
			// (v0.6 "Çalışma" (Work)). Read+write = anyone who can SEE the node;
			// delete = author-or-admin (both enforced in the handler). A token
			// also needs its `comments` permission - `comments:rw` to add and
			// delete, which `write` does not stand in for (task #157). The
			// handler asks it, so /api/ai and MCP, which run the same handler,
			// ask it too.
			cmtH := handlers.NewComments(d.Store)
			cmtH.AttachACL(d.ACL)
			r.Get("/comments", cmtH.List)
			r.With(handlers.RequirePermission(d.ACL, perm.CommentsWrite)).Post("/comments", cmtH.Create)
			r.Delete("/comments/{id}", cmtH.Delete)

			/* wiring:e2 */
			// E2E escrow: prove you hold the escrow private key, then the
			// folder's owner is told it was used. Registered even when escrow
			// is off, so the answer is an explaining 404 rather than a bare
			// "no such route".
			e2eH := handlers.NewE2E(d.Store, d.E2EEscrow)
			e2eH.AttachACL(d.ACL)
			{
				// Only what is wired: a nil service must not become a non-nil
				// interface holding a nil pointer.
				var (
					cv  handlers.E2ECleanupVersions
					ct  handlers.E2ECleanupTrash
					cth handlers.E2ECleanupThumbs
					ci  handlers.E2ECleanupIndex
				)
				if d.Versions != nil {
					cv = d.Versions
				}
				if d.Trash != nil {
					ct = d.Trash
				}
				if d.Thumbs != nil {
					cth = d.Thumbs
				}
				if d.Index != nil {
					ci = d.Index
				}
				e2eH.AttachCleanup(cv, ct, cth, ci)
				e2eH.AttachStorage(d.StorageResolver)
			}
			r.Post("/e2e/escrow/challenge", e2eH.EscrowChallenge)
			r.Post("/e2e/escrow/used", e2eH.EscrowUsed)
			// A folder password was changed in the browser: audit row + the
			// folder owner's notification (e2e.password_changed).
			r.With(write).Post("/e2e/password-changed", e2eH.PasswordChanged)
			// wiring:e2 convert — after a folder is encrypted in place: drop the
			// plaintext filex still holds (thumbnails, extracted content, and —
			// the owner's choice — versions and trash entries).
			// `write`; dropping versions or trash entries also asks `delete`
			// (E2E.Cleanup).
			r.With(write).Post("/e2e/cleanup", e2eH.Cleanup)
			// "Delete the original for good" when one file is encrypted; also
			// asks `delete` (E2E.PurgeOriginal).
			r.With(write).Post("/e2e/purge-original", e2eH.PurgeOriginal)
			// Who may encrypt (internal/e2epolicy): under the approval policy a
			// person leaves a request, which an administrator of their tenant
			// decides. Leaving one asks `write`: it is the first step of a
			// write, not a question.
			e2ePolH := handlers.NewE2EPolicyFiles(d.Store, d.E2EPolicy, d.E2ERequests)
			r.Get("/e2e/requests", e2ePolH.MyRequests)
			r.With(write).Post("/e2e/requests", e2ePolH.CreateRequest)
			// The explorer's question before it offers "New encrypted folder",
			// "Encrypt…" or a file's encryption: changes nothing, so `read`.
			r.Post("/e2e/allowed", e2ePolH.Allowed)

			// The vault (encryption level 3): handlers/e2e_vault.go,
			// docs/E2E-VAULT-FORMAT.md → API. Registered whatever
			// FILEX_E2E_VAULT says, so the route table is one table; while
			// it is off every route answers 404 VAULT_DISABLED. Reads (state,
			// list) are `read`; a write session's every call is `write`, and
			// the garbage collector's delete - files gone for good - also
			// `delete`. The idle time is the person's own setting (`read`,
			// like the other preference documents).
			vaultH := handlers.NewE2EVault(mh, d.Cfg.E2EVault)
			r.With(write).Post("/e2e/vault/create", vaultH.Create)
			r.Get("/e2e/vault/state", vaultH.State)
			r.Get("/e2e/vault/list", vaultH.List)
			r.With(write).Post("/e2e/vault/lock", vaultH.Lock)
			r.With(write).Post("/e2e/vault/lock/renew", vaultH.Renew)
			r.With(write).Post("/e2e/vault/lock/release", vaultH.Release)
			r.With(write).Post("/e2e/vault/lock/break", vaultH.Break)
			r.With(write).Put("/e2e/vault/pack", vaultH.PutPack)
			r.With(write).Put("/e2e/vault/index", vaultH.PutIndex)
			r.With(write, del).Post("/e2e/vault/delete", vaultH.Delete)
			r.Get("/e2e/vault/prefs", vaultH.GetPrefs)
			r.Put("/e2e/vault/prefs", vaultH.PutPrefs)

			// Who is editing a file (handlers/file_locks.go, docs/API.md → File
			// locks). `write`, as the file it is about; who has a file is `read`.
			locksH := &handlers.FileLocks{M: mh, Locks: fileLocks, Enabled: d.Cfg.FileLocks, ReleaseSeconds: d.Cfg.FileLocksReleaseSeconds}
			r.Get("/locks", locksH.Get)
			r.With(write).Post("/locks", locksH.Take)
			r.With(write).Post("/locks/renew", locksH.Renew)
			r.With(write).Post("/locks/release", locksH.Release)
			r.With(write).Post("/locks/break", locksH.Break)

			// Editing a text together (handlers/coedit_text.go): what an app's
			// interface has under …/coedit, for filex's own editor. No lease:
			// texts merge. ⚠ The fixed names before /{sid}.
			r.Route("/coedit", func(r chi.Router) {
				r.Get("/status", coH.Status)
				r.Get("/rekey", coH.RekeyState)
				r.With(write).Post("/rekey/ask", coH.RekeyAsk)
				r.With(write).Post("/rekey/close", coH.RekeyClose)
				r.With(write).Post("/rekey/end", coH.RekeyEnd)
				r.With(write).Post("/rekey/{sid}/reseal", coH.RekeyReseal)
				r.Post("/join", coH.Join)
				r.With(write).Post("/{sid}/append", coH.Append)
				r.With(write).Post("/{sid}/key", coH.Key)
				r.Post("/{sid}/ticket", coH.Ticket)
				r.Post("/{sid}/leave", coH.Leave)
				r.With(write).Put("/{sid}/save", coH.SaveText)
				r.With(write).Put("/{sid}/blob/{name}", coH.PutBlob)
				r.Get("/{sid}/blob/{name}", coH.GetBlob)
			})
			// A client kept two versions of a document: the one who saved it
			// first is told (handlers/conflict_copy.go).
			conflictH := &handlers.ConflictCopy{M: mh, MultiTenant: d.Cfg.MultiTenant}
			r.With(write).Post("/conflict-copy", conflictH.Tell)

			// Quota — current user's usage + limit.
			r.Get("/quota/me", quotaH.Me)
			// Per-STORAGE usage, RBAC-filtered — "how full is this drive" for
			// somebody who is not an administrator. Beside /quota/me because
			// it is the same question asked of a different subject, and inside
			// /api/files so it inherits the confine middleware (see the header
			// of quota_storages.go).
			r.Get("/quota/storages", quotaH.StorageUsage)

			// Version history — list + restore. Admin-only HardDelete is
			// mounted under /api/admin/versions/{id} below. The GET takes
			// `?node_id=N`; POST /restore accepts {node_id, version_id,
			// snapshot_current}.
			r.Route("/versions", func(r chi.Router) {
				r.Get("/", versionsH.List)
				r.With(write).Post("/restore", versionsH.Restore)
				r.With(write).Post("/snapshot", versionsH.Snapshot)
			})
		})
	})

	// ────── admin-only routes ──────
	r.Group(func(r chi.Router) {
		// ⚠⚠ MiddlewareWithToken, not Middleware: a token must reach RequireAdmin
		// ON THE CONTEXT, so the gate can judge the request by what the token
		// grants. This group used to authenticate tokens through the driver
		// chain, which kept the user and dropped the token — so an
		// administrator's read-only or folder-confined token answered 200 on
		// every route below exactly like the administrator's session. A token
		// also wins over a session cookie sent with it, as on /api/files.
		r.Use(auth.MiddlewareWithToken(d.Store, true))
		// ⚠ NOT r.Use(auth.RequireAdmin) here any more: the delegated admin
		// area below (internal/perm admin.* permissions) admits accounts
		// that are not administrators. Every route in this group is instead
		// in exactly one of the two halves of /api/admin — the RequireAdmin
		// group, which is where anything new lands, or the delegated group,
		// where each route names its permission.
		// Scope admin to its tenant (no-op unless multi-tenant mode is on). A
		// tenant-admin then only sees its own storages/users; the supertenant
		// sees all. See docs/MULTI-TENANCY.md.
		r.Use(tenantScope)
		// Record every successful mutating admin action. The middleware is
		// otherwise defined but never installed anywhere, which left the
		// Audit page empty even after real changes.
		r.Use(auth.AuditMiddleware(d.Store))

		// Prometheus exposition. Inside the admin group on purpose: filex is
		// routinely on the public internet, and an open /metrics hands out
		// storage names, user counts and traffic shape to anyone who asks.
		// The scrape job authenticates as an admin — docs/METRICS.md has the
		// job config. Not under /api/admin because scrapers and dashboards
		// expect the conventional path.
		//
		// ⚠ Supertenant-only in multi-tenant mode. The exposition is one
		// instance-wide series set — storage names, per-storage byte and file
		// counts, user totals, request rates — with no per-tenant form, so a
		// tenant admin scraping it reads every other customer's size and
		// activity. A per-tenant /metrics would be a feature (the series would
		// have to carry and be filtered by a provider label); refusing is the
		// honest interim. Unscoped and single-tenant callers pass, so an
		// ordinary install's scrape job is unaffected.
		r.With(auth.RequireAdmin).Handle("/metrics", metricsSupertenantOnly(metrics.Handler()))

		r.Route("/api/admin", func(r chi.Router) {
			// ── Delegated admin area ────────────────────────────────────────
			// Each route names the admin.* permission that opens it to an
			// account that is not an administrator (handlers.
			// RequireAdminPermission); administrators pass as before. Only
			// routes whose handlers hold the no-escalation line themselves
			// (handlers.refuseAdminTarget) may live here. Paths are flat — no
			// r.Route — so none of them mounts a subtree over the other group.
			// ⚠ A list root is registered with AND without its trailing slash:
			// the r.Route("/users") it replaced answered both, and the admin
			// panel calls /api/admin/users/.
			r.Group(func(r chi.Router) {
				users := handlers.RequireAdminPermission(d.ACL, perm.AdminUsers)
				r.With(users).Get("/users", ush.List)
				r.With(users).Get("/users/", ush.List)
				r.With(users).Post("/users", ush.Create)
				r.With(users).Post("/users/", ush.Create)
				// What the Add user form fills in from an address: the
				// username identity.Suggest gives (an SSO first sign-in's
				// too) and a display name (handlers/users_suggest.go).
				r.With(users).Get("/users/suggest", ush.Suggest)
				// The storage quota the Add user form fills in for the role
				// picked: Settings → New accounts' value (GitHub #152,
				// handlers/users_starting_quota.go).
				r.With(users).Get("/users/starting-quota", ush.StartingQuota)
				r.With(users).Get("/users/{id}", ush.Get)
				r.With(users).Patch("/users/{id}", ush.Update)
				r.With(users).Delete("/users/{id}", ush.Delete)
				r.With(users).Post("/users/{id}/reset-password", usersAdmH.ResetPassword)
				r.With(users).Post("/users/{id}/reset-2fa", usersAdmH.ResetTwoFactor)
				r.With(users).Get("/users/{id}/standing-access", usersAdmH.StandingAccess)
				// Roles (internal/perm) — named apart from /api/files/permissions, the
				// per-file sharing panel. The catalogue the Users page draws, and one
				// account's exceptions beside its effective answer. The handler holds
				// the no-escalation line (PermissionsAdmin.PutUserPermissions).
				r.With(users).Get("/roles/catalogue", permH.Catalogue)
				r.With(users).Get("/roles/exceptions", permH.ListOverrides)
				r.With(users).Get("/users/{id}/exceptions", permH.GetUserPermissions)
				r.With(users).Put("/users/{id}/exceptions", permH.PutUserPermissions)
				// Roles (custom permission rules) held by one account, and the list to
				// pick from — reading and assigning is admin.users; creating and editing
				// a role is an administrator's (below). The handler holds the line: a
				// delegated administrator gives only roles whose allows they hold.
				r.With(users).Get("/users/{id}/roles", permH.GetUserRoles)
				r.With(users).Put("/users/{id}/roles", permH.PutUserRoles)
				r.With(users).Get("/roles", permH.ListRules)
				r.With(users).Get("/roles/", permH.ListRules)
				r.With(users).Get("/roles/builtin", permH.GetDefaults)
				// Groups (internal/group) — managing people, so admin.users. The
				// handler holds the delegated lines: roles given through a group,
				// never one's own membership, and links to an outside directory
				// are an administrator's (handlers/groups_admin.go).
				r.With(users).Get("/groups", groupsH.List)
				r.With(users).Get("/groups/", groupsH.List)
				r.With(users).Post("/groups", groupsH.Create)
				r.With(users).Post("/groups/", groupsH.Create)
				r.With(users).Get("/groups/memberships", groupsH.Memberships)
				r.With(users).Get("/groups/{id}", groupsH.Get)
				r.With(users).Put("/groups/{id}", groupsH.Update)
				r.With(users).Delete("/groups/{id}", groupsH.Delete)
				r.With(users).Post("/groups/{id}/detach", groupsH.Detach)
				r.With(users).Post("/groups/{id}/members", groupsH.AddMembers)
				r.With(users).Delete("/groups/{id}/members/{user_id}", groupsH.RemoveMember)
				r.With(users).Get("/users/{id}/groups", groupsH.UserGroups)
				// The panel's search reads these two lists through the same gate.
				panelH.AddUsers(users(http.HandlerFunc(ush.List)))
				panelH.AddGroups(users(http.HandlerFunc(groupsH.List)))
				// Per-user quota, nested where callers look for it first. The
				// flat /quota/{user_id} predates it and still works;
				// handlers/quota.go has documented the nested shape since before
				// it existed, which sent a multi-tenant deployment hunting for a provider-quota
				// endpoint that was never there (G2).
				r.With(users).Get("/users/{id}/quota", quotaH.AdminGet)
				r.With(users).Post("/users/{id}/quota", quotaH.AdminSet)
				r.With(users).Patch("/users/{id}/quota", quotaH.AdminSet)
				r.With(users).Post("/users/{id}/quota/recompute", quotaH.AdminRecompute)
				r.With(users).Get("/quota/{user_id}", quotaH.AdminGet)
				r.With(users).Post("/quota/{user_id}", quotaH.AdminSet)
				r.With(users).Post("/quota/{user_id}/recompute", quotaH.AdminRecompute)

				// Global RBAC permissions overview — who has what, where.
				grants := handlers.RequireAdminPermission(d.ACL, perm.AdminGrants)
				r.With(grants).Get("/grants", grantsH.AdminList)
				r.With(grants).Delete("/grants/{id}", grantsH.AdminDelete)
				r.With(grants).Delete("/grants/groups/{id}", grantsH.AdminDeleteGroup)

				shares := handlers.RequireAdminPermission(d.ACL, perm.AdminShares)
				r.With(shares).Get("/shares", sharesAdmH.List)
				r.With(shares).Get("/shares/", sharesAdmH.List)
				r.With(shares).Post("/shares/{id}/revoke", sharesAdmH.Revoke)
				r.With(shares).Delete("/shares/{id}", sharesAdmH.Delete)
				panelH.AddShares(shares(http.HandlerFunc(sharesAdmH.List)))

				audit := handlers.RequireAdminPermission(d.ACL, perm.AdminAudit)
				r.With(audit).Get("/audit", auditH.List)
				r.With(audit).Get("/audit/", auditH.List)
				// The file activity log (GitHub #191): read under the same
				// permission as the audit log, never written through here.
				r.With(audit).Get("/file-activity", activityH.List)
				r.With(audit).Get("/file-activity.csv", activityH.CSV)

				// Read-only views of the instance. Instance-wide ones keep
				// their own requireSupertenant inside the handler.
				monitor := handlers.RequireAdminPermission(d.ACL, perm.AdminMonitor)
				r.With(monitor).Get("/dashboard", dashH.Get)
				r.With(monitor).Get("/usage", usageH.Report)
				r.With(monitor).Get("/sync-runs", syncAdmH.List)
				r.With(monitor).Get("/sync-runs/", syncAdmH.List)
				r.With(monitor).Get("/sync-runs/{id}", syncAdmH.Detail)
				r.With(monitor).Get("/queue/stats", queueH.Stats)
				r.With(monitor).Get("/queue", queueH.List)
				r.With(monitor).Get("/queue/", queueH.List)
				r.With(monitor).Get("/queue/{id}", queueH.Get)

				// The panel's search (task #168): open to whoever the panel
				// opens for - an administrator, or a session holding any one
				// of the permissions above. What each reader FINDS is decided
				// per source, by the gate of the list it reads. The recent
				// searches are the caller's own, and never in the audit log
				// (auth.ActionForPath).
				panel := panelH.RequirePanel
				r.With(panel).Get("/panel-search", panelH.Search)
				r.With(panel).Get("/panel-search/recent", panelH.Recent)
				r.With(panel).Post("/panel-search/recent", panelH.Remember)
				r.With(panel).Delete("/panel-search/recent", panelH.Clear)
				r.With(panel).Delete("/panel-search/recent/{id}", panelH.Forget)
			})

			// ── Administrators only ─────────────────────────────────────────
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireAdmin)

				// Built-in and custom roles reach many accounts at once, so editing them
				// is an administrator's alone — a delegated admin.users could otherwise
				// write a role that grants themselves anything
				// (handlers/permissions_admin.go). /roles/builtin is a fixed path, so
				// chi routes it before /roles/{id}.
				r.Put("/roles/builtin", permH.PutDefaults)
				// Roles that allow adding files but not encrypting, as a save on
				// a version without files.encrypt leaves them (perm/gaps.go):
				// listed, given the permission back, or marked as on purpose.
				// Fixed paths, routed before /roles/{id}.
				r.Get("/roles/gaps", permH.ListGaps)
				r.Post("/roles/gaps/restore", permH.RestoreGap)
				r.Post("/roles/gaps/dismiss", permH.DismissGap)
				r.Post("/roles", permH.CreateRule)
				r.Post("/roles/", permH.CreateRule)
				// What a role being edited comes to (its people's built-in role),
				// for the editor's app-permission Defaults: nothing is stored.
				r.Post("/roles/preview", permH.PreviewRole)
				r.Put("/roles/{id}", permH.UpdateRule)
				r.Delete("/roles/{id}", permH.DeleteRule)
				// Duplicate-file report — same (size, etag) grouping (v0.2 "Bul").
				r.Get("/duplicates", handlers.NewDuplicates(d.Store).Report)

				// Driver config contracts — what fields each storage driver
				// needs, straight from the driver registry. Every admin
				// surface that builds a driver config (new storage, edit,
				// replication target) renders from this instead of carrying
				// its own hardcoded field list. See handlers/storage_drivers.go.
				r.Get("/storage-drivers", handlers.NewStorageDrivers().List)

				// Storage plugins — out-of-process drivers the admin installs.
				// Their descriptors show up in /storage-drivers above the moment
				// a plugin is running. See handlers/plugins.go, docs/PLUGINS.md.
				pluginsH := handlers.NewPlugins(d.Plugins, d.Cfg.MultiTenant)
				// Where a plugin came from, and a paid one's license (#215).
				pluginsH.Store = d.AppStore
				r.Route("/plugins", func(r chi.Router) {
					r.Get("/", pluginsH.List)
					r.Post("/", pluginsH.Install)
					r.Post("/updates/check", pluginsH.CheckUpdates)
					r.Get("/{id}", pluginsH.Get)
					r.Get("/{id}/logs", pluginsH.Logs)
					r.Patch("/{id}", pluginsH.Patch)
					r.Post("/{id}/restart", pluginsH.Restart)
					r.Post("/{id}/upgrade", pluginsH.Upgrade)
					r.Delete("/{id}", pluginsH.Delete)
				})

				// Plugin install requests — what an API key leaves instead of
				// installing, for a signed-in administrator to approve or reject
				// (handlers/plugin_requests.go, internal/pluginreq). Approve and
				// reject refuse an API key in the handler (requireSession).
				pluginReqH := handlers.NewPluginRequests(pluginRequests)
				// An app request's File types group, and the approving
				// administrator's choices (0.50, Default apps).
				pluginReqH.Assoc = d.Assoc
				pluginReqH.Apps = d.AppPlugins
				r.Route("/plugin-requests", func(r chi.Router) {
					r.Get("/", pluginReqH.List)
					r.Post("/", pluginReqH.Create)
					r.Get("/{id}", pluginReqH.Get)
					r.Post("/{id}/approve", pluginReqH.Approve)
					r.Post("/{id}/reject", pluginReqH.Reject)
				})

				// App plugins — in-process wasm modules the admin installs
				// (handlers/app_plugins_admin.go, docs/APP-PLUGINS.md).
				apAdm := handlers.NewAppPluginsAdmin(d.AppPlugins, d.AppPluginsDisabledReason)
				apAdm.Assoc = d.Assoc
				apAdm.Audit = func(ctx context.Context, userID *int64, action string, storageID int64, rel, ip string) error {
					return d.Store.InsertAuditEntry(ctx, &model.AuditEntry{
						UserID: userID, Action: action, TargetType: "file", TargetID: rel,
						Metadata: map[string]any{"storage_id": storageID, "path": rel}, IP: ip,
					})
				}
				// Installing from a store and paid apps' licenses
				// (handlers/app_store_intent.go, internal/appstore).
				apStore := handlers.NewAppStore(d.AppStore, apAdm, d.Cfg.Demo.Mode)
				// A link's filex_origin is held to this filex's configured
				// address (the panel's included, read at the moment of
				// asking), or (none) to the origin the request arrived at.
				apStore.Address = d.PublicAddress
				if d.AppStore != nil {
					apAdm.OnRemoved = d.AppStore.Forget
				}
				// The embedded store (#162): a request from the store screen is
				// approved through the store review, and that install closes it.
				apStore.Requests = pluginRequests
				apStore.Groups = d.Store
				// A store link for a storage plugin installs through the
				// plugin manager (#215, handlers/app_store_storage.go).
				apStore.Plugins = d.Plugins
				pluginReqH.Store = apStore
				r.Route("/app-plugins", func(r chi.Router) {
					apStore.MountAdmin(r)
					r.Get("/", apAdm.List)
					r.Post("/", apAdm.Install)
					// Static, so chi matches it before /{id}/upgrade.
					r.Post("/updates/check", apAdm.CheckUpdates)
					r.Get("/{id}", apAdm.Get)
					r.Patch("/{id}", apAdm.Patch)
					r.Post("/{id}/upgrade", apAdm.Upgrade)
					r.Post("/{id}/rollback", apAdm.Rollback)
					r.Delete("/{id}", apAdm.Delete)
					r.Get("/{id}/settings", apAdm.GetSettings)
					r.Put("/{id}/settings", apAdm.PutSettings)
					r.Get("/{id}/overrides", apAdm.GetOverrides)
					r.Put("/{id}/overrides", apAdm.PutOverrides)
					// "Run on share links" (wasmplugin/share_view.go, 0.63).
					r.Get("/{id}/share-links", apAdm.GetShareLinks)
					r.Put("/{id}/share-links", apAdm.PutShareLinks)
					// The app in each tenant (handlers/tenant_apps.go).
					r.Get("/{id}/tenants", apAdm.Tenants)
					r.Put("/{id}/tenants/{tenant}", apAdm.PutTenant)
					r.Put("/{id}/setting-locks", apAdm.PutSettingLocks)
					r.Get("/{id}/logs", apAdm.Logs)
					// Setting an app up, Reconfigure (handlers/app_setup.go).
					r.Get("/{id}/setup", apAdm.Setup)
					r.Get("/{id}/setup/view", apAdm.SetupView)
					r.Post("/{id}/setup/view", apAdm.SetupView)
					r.Post("/{id}/setup/routes/{route}/bases", apAdm.AddRouteBase)
					r.Patch("/{id}/setup/bases/{base}", apAdm.PatchRouteBase)
					r.Delete("/{id}/setup/bases/{base}", apAdm.DeleteRouteBase)
					r.Post("/{id}/setup/complete", apAdm.CompleteSetup)
					r.Get("/{id}/erase", apAdm.Erase)
					r.Post("/{id}/reconfigure", apAdm.Reconfigure)
					// An app's thumbnail limits (wasmplugin/thumbnails.go).
					r.Get("/{id}/thumbnails", apAdm.ThumbLimits)
					r.Put("/{id}/thumbnails", apAdm.PutThumbLimits)
					// The files an administrator adds to an app: the office
					// editor's extra dictionaries (wasmplugin/extras.go).
					r.Get("/{id}/extras", apAdm.Extras)
					r.Put("/{id}/extras/*", apAdm.PutExtra)
					r.Delete("/{id}/extras/*", apAdm.DeleteExtra)
					// What the app's release offers of a kind, installed with
					// one click (wasmplugin/extras_catalog.go, 0.57).
					r.Get("/{id}/extras-catalog/{kind}", apAdm.ExtraCatalog)
					r.Post("/{id}/extras-catalog/{kind}/{item}", apAdm.InstallExtraItem)
					r.Get("/signing/ca.pem", apAdm.SigningCA)
					r.Get("/signing/cas", apAdm.SigningCAs)
					r.Post("/signing/ca/import", apAdm.ImportSigningCA)
					r.Post("/signing/ca/rotate", apAdm.RotateSigningCA)
					r.Get("/locks", apAdm.Locks)
					r.Delete("/locks", apAdm.Unlock)
					// The links apps opened (?plugin=sign&active=true). An app's
					// public page is a share, so these rows are also in
					// /api/admin/shares with a `plugin_name` on them; this is the
					// same rows filtered, for a panel that wants one app's table.
					r.Get("/shares", sharesAdmH.ListAppPluginShares)
				})
				// The panel's search: the installed apps, and - when the reader
				// may list those - what each one does from the file menu.
				panelH.AddApps(auth.RequireAdmin(http.HandlerFunc(apAdm.List)), auth.RequireAdmin(http.HandlerFunc(apH.Actions)))

				// Default apps: which app opens a kind of file, and which draws
				// its thumbnails (handlers/file_types_admin.go, internal/assoc).
				fileTypesH := handlers.NewFileTypesAdmin(d.Assoc, d.Cfg.Demo.Mode)
				// And which back end runs the office engine (filex 0.57): an
				// app's engine or the Document Server, and how each stands.
				fileTypesH.EngineStates = d.OfficeEngineStates
				fileTypesH.EnginesChanged = d.OfficeEnginesChanged
				fileTypesH.RulesChanged = hub.AppsChanged
				r.Route("/file-types", func(r chi.Router) {
					// Like every route group: a `root:` token is held to its
					// root (it names no path here, so nothing is rewritten).
					r.Use(confine.Middleware)
					r.Get("/", fileTypesH.List)
					r.Put("/engines/{engine}", fileTypesH.PutEngine)
					r.Delete("/engines/{engine}", fileTypesH.ResetEngine)
					r.Put("/{ext}", fileTypesH.Put)
					r.Delete("/{ext}", fileTypesH.Reset)
				})

				r.Route("/storages", func(r chi.Router) {
					r.Get("/", stg.List)
					r.Post("/", stg.Create)
					r.Post("/test", storagesAdmH.Test)
					r.Post("/discover", storagesAdmH.Discover)
					// The order storages are listed in (issue #57). Static, so
					// chi matches it before /{id}.
					r.Put("/order", stg.SetOrder)
					// What a scan interval would cost, judged from the last
					// measured scan while the form is typed (#353). Static
					// one for the new-storage form, before /{id}.
					r.Get("/interval-advice", stg.IntervalAdvice)
					r.Get("/{id}/interval-advice", stg.IntervalAdvice)
					r.Get("/{id}", stg.Get)
					r.Patch("/{id}", stg.Update)
					r.Delete("/{id}", stg.Delete)
					r.Post("/{id}/sync", stg.TriggerSync)
					r.Get("/{id}/sync-runs", storagesAdmH.SyncRuns)
					r.Get("/{id}/drift", storagesAdmH.Drift)
					// The storage page's filex-watch card (0.61, #352).
					r.Get("/{id}/watch", watchH.Status)
					r.Post("/{id}/watch/keys", watchH.CreateKey)
					r.Delete("/{id}/watch/keys/{key}", watchH.DeleteKey)
				})
				panelH.AddStorages(auth.RequireAdmin(http.HandlerFunc(stg.List)))

				// Replication targets — separate entity (backup-only sinks).
				// See handlers/replication_targets.go for the rationale.
				repTargetsH := handlers.NewReplicationTargets(d.Store)
				repTargetsH.Links = d.ReplicaLinks
				r.Route("/replication-targets", func(r chi.Router) {
					r.Get("/", repTargetsH.List)
					r.Post("/", repTargetsH.Create)
					r.Get("/{id}", repTargetsH.Get)
					r.Patch("/{id}", repTargetsH.Update)
					r.Delete("/{id}", repTargetsH.Delete)
				})

				r.Route("/settings", func(r chi.Router) {
					r.Get("/", seth.List)
					r.Patch("/", seth.Update)
					r.Post("/smtp-test", seth.SMTPTest)
					r.Put("/{key}", seth.Set)
				})

				// The mail and public-page templates (handlers/templates_admin.go,
				// internal/templates): each administrator edits their own scope's
				// - the install's, or their tenant's - read off the session,
				// never off the request.
				tplH := handlers.NewTemplatesAdmin(d.Store, d.Templates)
				if d.Mailer != nil {
					tplH.Send, tplH.Ready = d.Mailer, d.Mailer.Ready
				}
				r.Route("/templates", func(r chi.Router) {
					r.Get("/", tplH.List)
					r.Get("/{key}", tplH.Get)
					r.Put("/{key}", tplH.Put)
					r.Delete("/{key}", tplH.Delete)
					r.Post("/{key}/preview", tplH.Preview)
					r.Post("/{key}/test", tplH.TestMail)
				})

				/* tema:v1 - operator-defined themes (handlers/themes.go).
				   ⚠ Every method calls requireSupertenant ITSELF rather than
				   sitting behind a middleware here. Today this is the only door
				   (themes have no admin_* MCP tool and no /api/ai/admin route),
				   but a second door that mounted the same handler instances
				   would otherwise inherit no gate at all (the reasoning in
				   handlers/supertenant.go). */
				themesH := handlers.NewThemes(d.Store, appearanceSrc)
				r.Route("/themes", func(r chi.Router) {
					r.Get("/", themesH.List)
					r.Put("/{key}", themesH.Put)
					r.Delete("/{key}", themesH.Delete)
				})

				// Protection settings ("Koru" v0.4): trash retention + version
				// keep count + antivirus status, frozen contract for the admin
				// SPA (see handlers/protection.go).
				protH := handlers.NewProtection(d.Store)
				r.Get("/protection", protH.Get)
				r.Patch("/protection", protH.Patch)

				// The settings that lived in the environment alone until 0.57
				// (task #258, internal/instancesettings): the default language,
				// the sync interval, the apps' limits, the notifications switch...
				// One handler for every card that draws them; supertenant only,
				// asked inside.
				instSetH := handlers.NewInstanceSettings(d.Store)
				r.Get("/instance-settings", instSetH.Get)
				r.Patch("/instance-settings", instSetH.Patch)

				// The install's public address (task #408): the panel's
				// value under FILEX_PUBLIC_URL / public_url, applied at once.
				// Supertenant only, asked inside.
				pubAddrH := handlers.NewPublicAddress(d.PublicAddress)
				r.Get("/public-address", pubAddrH.Get)
				r.Put("/public-address", pubAddrH.Put)

				// Sign-in security: the attempt limits, the IP allow-list, the
				// trusted proxies, the locks in force and the sign-in trail
				// (handlers/login_security.go; internal/loginguard). Supertenant
				// only, asked inside each method.
				loginSecH := handlers.NewLoginSecurity(d.Store, d.LoginGuard, d.Cfg.TrustedProxies)
				// A demo's Sign-in security page is a public page: the visitors'
				// addresses and the operator's are masked (handlers/demo_redact.go).
				loginSecH.DemoMode = d.Cfg.Demo.Mode
				r.Route("/login-security", func(r chi.Router) {
					r.Get("/", loginSecH.Get)
					r.Patch("/", loginSecH.Patch)
					r.Get("/locks", loginSecH.Locks)
					r.Post("/unlock", loginSecH.Unlock)
					r.Get("/attempts", loginSecH.Attempts)
				})

				archiveAdminH := handlers.NewArchiveAdmin(d.Store, archiveEngine)
				r.Get("/archives", archiveAdminH.Get)
				r.Patch("/archives", archiveAdminH.Patch)
				r.Post("/archives/test", archiveAdminH.Test)

				// Admin → Settings → AI assistant (task #269), the platform
				// operator's (asked in each method).
				assistantAdminH := &handlers.AssistantAdmin{Config: assistantCfg}
				r.Get("/assistant", assistantAdminH.Get)
				r.Patch("/assistant", assistantAdminH.Patch)
				r.Post("/assistant/test", assistantAdminH.Test)

				// Admin → Settings → AI search, the platform operator's (asked
				// in each method).
				aiSearchAdminH := &handlers.AISearchAdmin{AI: d.AISearch}
				r.Get("/ai-search", aiSearchAdminH.Get)
				r.Patch("/ai-search", aiSearchAdminH.Patch)
				r.Post("/ai-search/test", aiSearchAdminH.Test)
				r.Post("/ai-search/rebuild", aiSearchAdminH.Rebuild)

				// Admin → Bot protection (internal/captcha), the
				// platform operator's (asked in each method). The secret is
				// written, never read back.
				captchaAdminH := &handlers.CaptchaAdmin{V: d.Captcha}
				r.Get("/captcha", captchaAdminH.Get)
				r.Patch("/captcha", captchaAdminH.Patch)
				r.Post("/captcha/test", captchaAdminH.Test)

				// What fills a quota and the uploads still holding space
				// (handlers/quota_breakdown.go): a tenant's administrator their
				// own tenant's, the platform operator the server's or a named one's.
				r.Get("/quota/breakdown", quotaH.Breakdown)
				r.Get("/quota/uploads", quotaH.UploadsList)
				r.Delete("/quota/uploads/{id}", quotaH.UploadCancel)

				// A tenant runs itself (docs/TENANT-ADMIN.md): its own OIDC and
				// LDAP, its own domains. A tenant's administrator acts on their
				// own tenant; the platform operator names one (?tenant=<id>).
				tenantSelfH := handlers.NewTenantSelf(d.Store, d.AuthLive, d.Domains, d.Cfg.MultiTenant)
				tenantSelfH.DemoMode = d.Cfg.Demo.Mode
				tenantSelfH.TLSMode = d.Cfg.TLS.Mode
				if tenantSelfH.TLSMode == "" {
					tenantSelfH.TLSMode = config.TLSModeProxy
				}
				tenantAppsH := &handlers.TenantApps{Self: tenantSelfH, Registry: d.AppPlugins}
				r.Route("/tenant", func(r chi.Router) {
					r.Get("/", tenantSelfH.Get)
					r.Post("/auth-providers", tenantSelfH.CreateProvider)
					r.Patch("/auth-providers/{name}", tenantSelfH.UpdateProvider)
					r.Delete("/auth-providers/{name}", tenantSelfH.DeleteProvider)
					r.Post("/auth-providers/{name}/test", tenantSelfH.TestProvider)
					r.Post("/domains", tenantSelfH.AddDomain)
					r.Post("/domains/{id}/check", tenantSelfH.CheckDomain)
					r.Put("/domains/{id}/certificate", tenantSelfH.SetCertificate)
					r.Delete("/domains/{id}/certificate", tenantSelfH.DeleteCertificate)
					r.Delete("/domains/{id}", tenantSelfH.DeleteDomain)
					r.Put("/insecure", tenantSelfH.SetInsecure)
					// What the tenant has of its own of the installed apps
					// (handlers/tenant_apps.go).
					r.Get("/apps", tenantAppsH.List)
					r.Get("/apps/{app}", tenantAppsH.Get)
					r.Put("/apps/{app}/settings", tenantAppsH.PutSettings)
					r.Put("/apps/{app}/enabled", tenantAppsH.PutEnabled)
					r.Get("/apps/{app}/setup/view", tenantAppsH.SetupView)
					r.Post("/apps/{app}/setup/view", tenantAppsH.SetupView)
				})

				// Tenant lifecycle (multi-tenancy). In multi-tenant mode only the
				// supertenant's admins pass the handler's internal gate.
				r.Route("/providers", func(r chi.Router) {
					r.Get("/", provH.List)
					r.Post("/", provH.Create)
					// The realm the tenant screen offers for a slug (static, so
					// chi matches it before /{id}).
					r.Get("/realm-suggestion", provH.RealmSuggestion)
					r.Get("/{id}", provH.Get)
					r.Patch("/{id}", provH.Update)
					r.Delete("/{id}", provH.Delete)
					r.Post("/{id}/storages", provH.LinkStorage)
					r.Delete("/{id}/storages/{storageID}", provH.UnlinkStorage)
				})

				// Multi-tenant mode (internal/tenancy, handlers/tenancy_admin.go):
				// the platform operator's switch, saved for the next start. Both
				// gates (supertenant, a person's session) are inside the handler.
				tenancyH := handlers.NewTenancyAdmin(d.Store, d.Cfg)
				r.Get("/tenancy", tenancyH.Get)
				r.Put("/tenancy", tenancyH.Put)

				// Who may encrypt (internal/e2epolicy, handlers/e2e_policy_admin.go):
				// the policy of the tenant the caller administers and — for the
				// supertenant alone — every tenant's ceiling. Writes are a
				// person's; both gates are inside the handler, the reasoning of
				// supertenant.go.
				e2eAdmH := handlers.NewE2EPolicyAdmin(d.Store, d.E2EPolicy, d.Cfg.MultiTenant)
				e2eAdmH.Requests = d.E2ERequests
				r.Route("/e2e", func(r chi.Router) {
					r.Get("/", e2eAdmH.Get)
					r.Patch("/", e2eAdmH.Patch)
					r.Get("/tenants", e2eAdmH.Tenants)
					r.Patch("/tenants/{id}", e2eAdmH.PatchTenant)
					// The approval policy's requests: a tenant administrator's
					// own tenant's (the handler filters), decided by a person.
					r.Get("/requests", e2eAdmH.ListRequests)
					r.Post("/requests/{id}/approve", e2eAdmH.ApproveRequest)
					r.Post("/requests/{id}/reject", e2eAdmH.RejectRequest)
				})

				// Everybody's rules (handlers/rules_admin.go): a tenant
				// administrator's own tenant's (the handler filters). Whether a
				// rule may delete files is a person's answer; the gate is inside
				// the handler.
				r.Route("/rules", func(r chi.Router) {
					r.Get("/", rulesH.AdminList)
					r.Get("/{id}/runs", rulesH.AdminRuns)
					r.Get("/{id}/preview", rulesH.AdminPreview)
					r.Post("/{id}/pause", rulesH.AdminPause)
					r.Post("/{id}/resume", rulesH.AdminResume)
					r.Post("/{id}/approve", rulesH.Approve)
					r.Post("/{id}/reject", rulesH.Reject)
					r.Delete("/{id}", rulesH.AdminDelete)
				})

				// AI / MCP / FilexClient bearer tokens. POST returns the
				// plaintext token ONCE; only its sha256 hash is stored.
				aiTokensH := handlers.NewAITokens(d.Store, d.ProtocolAuth)
				r.Route("/ai-tokens", func(r chi.Router) {
					r.Get("/", aiTokensH.List)
					r.Post("/", aiTokensH.Create)
					r.Patch("/{id}", aiTokensH.Update)
					r.Delete("/{id}", aiTokensH.Delete)
				})
				panelH.AddKeys(auth.RequireAdmin(http.HandlerFunc(aiTokensH.List)))

				// Release awareness / self-upgrade. GET is cached (never touches
				// the network), /check forces a fetch, /apply installs.
				updateH := handlers.NewUpdate(d.Updater)
				r.Get("/update", updateH.Status)
				// POST: a run writes and deletes a probe object on every
				// writable storage, so no prefetch, crawler or cache may
				// start one (#237).
				if d.Doctor != nil {
					r.Post("/doctor", d.Doctor.ServeHTTP)
				}
				r.Post("/update/check", updateH.Check)
				r.Post("/update/apply", updateH.Apply)

				// Tools (Admin → Tools): maintenance that is not an action on
				// a file. The paths they take are qualified storage paths, so
				// a `root:` token is held to its root (confine.Middleware).
				r.Route("/tools", func(r chi.Router) {
					r.Use(confine.Middleware)
					thumbRepairH := handlers.NewThumbRepair(d.Store, d.Ops)
					if d.Thumbs != nil {
						thumbRepairH.Limits = d.Thumbs
					}
					r.Get("/thumbnails/repair", thumbRepairH.Status)
					r.Post("/thumbnails/repair", thumbRepairH.Start)
					r.Get("/thumbnails/problems", thumbRepairH.Problems)
					r.Get("/thumbnails/generators", thumbRepairH.Generators)
					r.Get("/thumbnails/settings", thumbRepairH.Settings)
					r.Patch("/thumbnails/settings", thumbRepairH.UpdateSettings)
				})

				r.Route("/trash", func(r chi.Router) {
					r.Post("/empty", trashH.AdminEmpty)
					// The progress of the empty POST started: a large trash is
					// purged in the background and the page polls this.
					r.Get("/empty", trashH.EmptyStatus)
					// What the empty would delete, counted by the purge's own
					// tally over the caller's reach: the confirmation's number.
					r.Get("/empty/preview", trashH.EmptyPreview)
					// Several entries deleted for good in one request (the
					// explorer's "Delete permanently" of a selection).
					r.Post("/purge", trashH.PurgeBatch)
					r.Delete("/{id}", trashH.Purge)
					// Deleted folders the purge keeps because live rows are
					// still under them (issue #383), and the two ways out:
					// the rows put back where the storage has them, or the
					// folder put in the trash the ordinary way.
					r.Get("/held", trashH.HeldList)
					r.Post("/held/{id}/reattach", trashH.HeldReattach)
					r.Post("/held/{id}/discard", trashH.HeldDiscard)
					// Files in a storage's trash no entry stands for (task
					// #586), and what an administrator does with them.
					r.Get("/strays", trashH.StraysList)
					r.Post("/strays/restore", trashH.StraysRestore)
					r.Post("/strays/delete", trashH.StraysDelete)
				})

				r.Route("/versions", func(r chi.Router) {
					r.Delete("/{id}", versionsH.HardDelete)
				})

				// A storage or a folder taken back to an earlier moment
				// (GitHub #213, handlers/rewind.go).
				r.Route("/rewinds", func(r chi.Router) {
					r.Get("/", rewindsH.List)
					r.Post("/", rewindsH.Create)
					r.Get("/timeline", rewindsH.Timeline)
					r.Get("/accounts", rewindsH.Accounts)
					r.Get("/{id}", rewindsH.Get)
					r.Delete("/{id}", rewindsH.Delete)
					r.Get("/{id}/items", rewindsH.Items)
					r.Patch("/{id}/items", rewindsH.Change)
					r.Get("/{id}/report.csv", rewindsH.Report)
					r.Post("/{id}/start", rewindsH.Start)
					r.Post("/{id}/stop", rewindsH.Stop)
					r.Post("/{id}/resume", rewindsH.Resume)
				})

				r.Route("/external", func(r chi.Router) {
					r.Get("/", externalH.List)
					r.Patch("/{name}", externalH.Update)
					r.Post("/{name}/test", externalH.Test)
				})

				// What a new account starts with, and open registration
				// (task #400, handlers/new_accounts.go).
				newAccH := handlers.NewNewAccounts(d.Store, regH)
				r.Get("/new-accounts", newAccH.Get)
				r.Put("/new-accounts", newAccH.Put)

				r.Route("/auth-providers", func(r chi.Router) {
					r.Get("/", authProvH.List)
					// Another instance of a driver; which tenants sign in
					// through one (docs/TENANT-ADMIN.md).
					r.Post("/", authProvH.Create)
					r.Patch("/{name}", authProvH.Update)
					r.Delete("/{name}", authProvH.Delete)
					r.Put("/{name}/tenants", authProvH.SetTenants)
					r.Post("/{name}/test", authProvH.Test)
					r.Get("/{name}/sync", authProvH.SyncStatus)
					r.Post("/{name}/sync", authProvH.SyncStart)
				})

				r.Route("/search", func(r chi.Router) {
					r.Get("/stats", searchAdmH.Stats)
					r.Post("/rebuild", searchAdmH.Rebuild)
					// The search settings (task #261): content extraction,
					// its size cap, the memory budget, the automatic repair.
					r.Get("/settings", searchAdmH.Settings)
					r.Patch("/settings", searchAdmH.UpdateSettings)
				})

				// Reading the queue is admin.monitor (the delegated group); acting
				// on it stays here.
				r.Post("/queue/{id}/retry", queueH.Retry)
				r.Delete("/queue/{id}", queueH.Cancel)

				r.Route("/notifications", func(r chi.Router) {
					r.Get("/", notifH.AdminList)
					r.Post("/test", notifH.AdminTest)
					r.Get("/webhook-config", notifH.AdminWebhookConfig)
					r.Patch("/webhook-config", notifH.AdminUpdateWebhookConfig)
					// The digest's defaults - the window and which kinds are
					// urgent - for the tenant the caller administers
					// (handlers/notification_digest.go).
					r.Get("/digest", notifH.AdminDigest)
					r.Patch("/digest", notifH.AdminUpdateDigest)
					// The instance's Web Push key: how many devices, and a
					// rotation (handlers/notification_push.go). The
					// platform's administrators only (requireSupertenant).
					r.Get("/push", notifH.AdminPush)
					r.Post("/push/rotate", notifH.AdminPushRotate)
				})

				// Webhook v2 targets — multi-destination, event-filtered,
				// HMAC-signed deliveries (migration 00017). The legacy single
				// global webhook stays on /notifications/webhook-config above.
				webhooksAdmH := handlers.NewWebhooksAdmin(d.Store, d.Notify)
				r.Route("/webhooks", func(r chi.Router) {
					r.Get("/", webhooksAdmH.List)
					r.Post("/", webhooksAdmH.Create)
					r.Patch("/{id}", webhooksAdmH.Update)
					r.Delete("/{id}", webhooksAdmH.Delete)
					r.Post("/{id}/test", webhooksAdmH.Test)
				})

				r.Route("/replica", func(r chi.Router) {
					r.Route("/rules", func(r chi.Router) {
						r.Get("/", replicaH.ListRules)
						r.Post("/", replicaH.CreateRule)
						r.Patch("/{id}", replicaH.UpdateRule)
						r.Delete("/{id}", replicaH.DeleteRule)
					})
					r.Route("/failures", func(r chi.Router) {
						r.Get("/", replicaH.ListFailures)
						r.Get("/count", replicaH.CountFailures)
					})
					r.Post("/fix", replicaH.FixAll)
					r.Post("/fix-one", replicaH.FixOne)
					r.Get("/initial-copies", replicaH.InitialCopies)
					r.Post("/initial-copies/{storage_id}/restart", replicaH.RestartInitialCopy)
					r.Get("/links", replicaH.ListLinks)
					r.Put("/links/{storage_id}", replicaH.SetLinkFolder)
					r.Get("/report", replicaH.GetReport)
					r.Post("/report/run-now", replicaH.RunReportNow)
					r.Get("/settings", replicaH.GetSettings)
					r.Patch("/settings", replicaH.UpdateSettings)
				})
			})
		})
	})

	// ────── AI / MCP (token-authenticated) ──────
	// Token-only namespace consumed by AI agents, the work.example.com
	// FilexClient, and MCP clients. auth.APITokenMiddleware validates
	// X-Filex-Token / Bearer and attaches the bound principal + token;
	// RequireScope gates verbs (read/write/delete/mcp). A token grants only
	// the scopes its list names — an empty list grants nothing (v0.43.0;
	// apitoken.ParseIssued, migration 00054).
	aiH := handlers.NewAI(d.Store, d.StorageResolver, d.Share, d.Cfg.PublicURL)
	aiH.AttachTenants(tenants)
	// An agent-written file must be searchable at once, not when the next
	// storage sync walks the folder. Nil index is a no-op.
	aiH.AttachSearchIndex(d.Index)
	aiH.AttachACL(d.ACL)
	aiH.AttachE2EPolicy(d.E2EPolicy)
	aiH.AttachPlainMarks(mh.PlainMarks)
	aiH.AttachThumbs(d.Thumbs)
	aiH.AttachStaged(suh)
	aiH.AttachBody(d.Body)
	aiH.AttachTickets(uploadTickets)
	// The explorer's own handlers, as built above for /api/files and
	// /api/shares: the AI surface's copy, app, operations, trash, versions,
	// archive and link tools run THEM in process (handlers/ai_doors.go), so a
	// rule the explorer's route keeps is kept on /api/ai and over MCP too.
	// The comments handler holds nothing but the store and the resolver: one
	// built here is the explorer's route's twin.
	aiComments := handlers.NewComments(d.Store)
	aiComments.AttachACL(d.ACL)
	aiDoors := &handlers.AIDoors{
		Ops: oh, Apps: apH, Trash: trashH, Versions: versionsH, Archive: ah,
		SharesMine: sharesMineH, Share: sh,
		Notifications: notifH, Meta: metaH, Comments: aiComments, Grants: grantsH,
		ACL: d.ACL, Rules: rulesH,
	}
	aiH.AttachDoors(aiDoors)
	// The MCP admin's Test measures the third leg the way the page's does.
	var reversePath func(context.Context, *onlyoffice.Target) onlyoffice.ReverseResult
	if d.OnlyOffice != nil {
		reversePath = d.OnlyOffice.CheckReversePath
	}
	aiAdmin := handlers.NewAIAdmin(handlers.AIAdminDeps{
		Store:           d.Store,
		EmailChanges:    emailH,
		Protocols:       d.ProtocolAuth,
		Activity:        d.Activity,
		Caps:            d.Caps,
		Worker:          d.Worker,
		Queue:           d.Queue,
		Notify:          d.Notify,
		Trash:           d.Trash,
		Ops:             d.Ops,
		Index:           d.Index,
		ReplicaService:  d.ReplicaService,
		ReplicaCron:     d.ReplicaCron,
		ReplicaReloader: d.ReplicaReloader,
		ForgetStorage:   d.ForgetStorage,
		ReplicaLinks:    d.ReplicaLinks,

		External:           d.External,
		EnvManagedExternal: envManagedExternal(d.Cfg),
		DemoMode:           d.Cfg.Demo.Mode,
		PublicURL:          d.Cfg.PublicURL,
		PublicURLSet:       d.Cfg.PublicURLSet,
		Address:            d.PublicAddress,
		AppUIOrigin:        d.Cfg.AppUIOrigin,
		OfficeFrameOrigin:  d.Cfg.ExternalServices.OnlyOffice.FrameOrigin,
		ReversePath:        reversePath,
		AuthLive:           d.AuthLive,

		// Plugin tools read and REQUEST; they never install or approve.
		Plugins:                  d.Plugins,
		AppPlugins:               d.AppPlugins,
		AppPluginsDisabledReason: d.AppPluginsDisabledReason,
		Assoc:                    d.Assoc,
		PluginRequests:           pluginRequests,
		LoginGuard:               d.LoginGuard,
		EnvTrustedProxies:        d.Cfg.TrustedProxies,
		MultiTenant:              d.Cfg.MultiTenant,
		// The archive settings tools read and probe the panel's engine.
		ArchiveEngine: archiveEngine,
		// The AI assistant settings tools: the page's settings and key.
		Assistant: assistantCfg,
		// The AI search settings tools: the page's service.
		AISearch: d.AISearch,
		// The storage page's filex-watch card: the SAME handler as the
		// panel's routes, so an agent's status is one record.
		Watch: watchH,
		// The quota breakdown and open uploads tools: the panel's handler, so
		// a cancel here empties the figures the page shows.
		Quota: quotaH,
	})
	aiMCP := handlers.NewAIMCP(d.Store, d.StorageResolver, aiAdmin, d.Share, d.Cfg.PublicURL)
	aiMCP.AttachTenants(tenants)
	aiMCP.AttachACL(d.ACL)
	aiMCP.AttachE2EPolicy(d.E2EPolicy)
	aiMCP.AttachPlainMarks(mh.PlainMarks)
	aiMCP.AttachThumbs(d.Thumbs)
	aiMCP.AttachSearchIndex(d.Index)
	aiMCP.AttachStaged(suh)
	aiMCP.AttachBody(d.Body)
	aiMCP.AttachTickets(uploadTickets)
	aiMCP.AttachDoors(aiDoors)
	// The assistant calls these same tools in process, as its person.
	assistantH.MCP = aiMCP
	r.Route("/api/ai", func(r chi.Router) {
		r.Use(auth.APITokenMiddleware(d.Store, mcpOAuth))
		// The links the tools answer with go back to the token's holder
		// (tenanturl.Resolver.WithCaller), after the token says who that is.
		r.Use(callerAddress(tenants))
		// Agents are tenant-scoped too — resolve the token user's provider
		// (no-op unless multi-tenant mode is on). See docs/MULTI-TENANCY.md.
		r.Use(tenantScope)
		// Attribute every AI write to its token + username in the audit log
		// (reads are GET and never audited). Runs after the token middleware so
		// TokenFrom/TokenUserFrom are on the context.
		r.Use(auth.AuditMiddleware(d.Store))

		// ai.use: the agent REST + MCP surface as a whole. Checked on the
		// token's USER, so a token cannot carry more than its owner may do.
		r.Use(handlers.RequirePermission(d.ACL, perm.AIUse))
		// Discovery: any valid token may learn its confinement root + reachable
		// storages (no verb scope needed) so a confined agent stops guessing.
		r.Get("/root", aiH.Root)

		// Read surface.
		r.With(auth.RequireScope("read")).Get("/files", aiH.List)
		r.With(auth.RequireScope("read")).Get("/info", aiH.Info)
		r.With(auth.RequireScope("read")).Get("/download", aiH.Download)
		r.With(auth.RequireScope("read")).Get("/search", aiH.Search)
		// A file's tags as the token's user sees them — personal + team (v0.43).
		r.With(auth.RequireScope("read")).Get("/tags", aiH.TagsGet)

		// Write surface.
		r.With(auth.RequireScope("write")).Post("/upload", aiH.Upload)
		// Mint a credential-free URL for a file too large to travel inside a
		// call body (the redeem half is the public /u/{ticket} route).
		r.With(auth.RequireScope("write")).Post("/upload/ticket", aiH.UploadTicket)
		r.With(auth.RequireScope("write")).Post("/mkdir", aiH.Mkdir)
		r.With(auth.RequireScope("write")).Post("/move", aiH.Move)
		// Set a file's tags; every item names its kind (ai_tags.go).
		r.With(auth.RequireScope("write"), handlers.RequirePermission(d.ACL, perm.FilesTag)).Post("/tags", aiH.TagsSet)
		r.With(auth.RequireScope("delete")).Post("/delete", aiH.Delete)

		// Share surface — public /s/<token> links (folders zip on download).
		r.With(auth.RequireScope("write")).Post("/share", aiH.Share)
		r.With(auth.RequireScope("write")).Post("/unshare", aiH.Unshare)

		// Archive surface — server-side zip/unzip (result lands in storage; the
		// archive bytes never cross the wire — share `dest` to download it).
		r.With(auth.RequireScope("write")).Post("/zip", aiH.Zip)
		r.With(auth.RequireScope("write")).Post("/unzip", aiH.Unzip)

		// The explorer's operations, run through its own handlers
		// (handlers/ai_doors.go) - each the REST twin of an MCP tool, asking
		// that tool's verb (ai_mcp.go fileToolVerb).
		r.With(auth.RequireScope("write")).Post("/copy", aiH.Copy)
		r.With(auth.RequireScope("read")).Get("/apps/actions", aiH.AppActions)
		r.With(auth.RequireScope("write")).Post("/apps/run", aiH.AppRun)
		r.With(auth.RequireScope("write")).Post("/convert", aiH.Convert)
		r.With(auth.RequireScope("read")).Get("/ops", aiH.OpsList)
		r.With(auth.RequireScope("read")).Get("/ops/{id}", aiH.OpGet)
		r.With(auth.RequireScope("write")).Post("/ops/{id}/cancel", aiH.OpCancel)
		r.With(auth.RequireScope("read")).Get("/trash", aiH.TrashList)
		r.With(auth.RequireScope("write")).Post("/trash/restore", aiH.TrashRestore)
		r.With(auth.RequireScope("read")).Get("/versions", aiH.VersionsList)
		r.With(auth.RequireScope("write")).Post("/versions/restore", aiH.VersionRestore)
		r.With(auth.RequireScope("write")).Post("/versions/snapshot", aiH.VersionSnapshot)
		r.With(auth.RequireScope("write")).Post("/archive/create", aiH.ArchiveCreate)
		r.With(auth.RequireScope("write")).Post("/archive/extract", aiH.ArchiveExtract)
		r.With(auth.RequireScope("read")).Get("/shares", aiH.SharesList)
		r.With(auth.RequireScope("write")).Post("/share/request", aiH.FileRequest)
		// What happens to files by itself (handlers/ai_doors_rules.go).
		r.With(auth.RequireScope("read")).Get("/rules", aiH.RulesList)
		r.With(auth.RequireScope("write")).Post("/rules", aiH.RuleSave)
		r.With(auth.RequireScope("read")).Post("/rules/preview", aiH.RulePreview)
		r.With(auth.RequireScope("read")).Get("/rules/{id}/runs", aiH.RuleRuns)
		r.With(auth.RequireScope("write")).Post("/rules/{id}/state", aiH.RuleState)
		r.With(auth.RequireScope("write")).Post("/rules/{id}/delete", aiH.RuleDelete)
		// The bell (marking read is the caller's bookkeeping, `read` as on
		// /api/notifications), a star, comments, item permissions. Adding and
		// deleting a comment ask `read` here and the token's `comments:rw` in
		// the explorer's handler they run (handlers/comments.go) - the rule of
		// /api/files/comments, not `write` (task #157).
		r.With(auth.RequireScope("read")).Get("/notifications", aiH.NotificationsList)
		r.With(auth.RequireScope("read")).Post("/notifications/read", aiH.NotificationRead)
		r.With(auth.RequireScope("write")).Post("/star", aiH.Star)
		r.With(auth.RequireScope("read")).Get("/comments", aiH.CommentsList)
		r.With(auth.RequireScope("read")).Post("/comments", aiH.CommentAdd)
		r.With(auth.RequireScope("read")).Post("/comments/{id}/delete", aiH.CommentDelete)
		r.With(auth.RequireScope("read")).Get("/permissions", aiH.PermissionsList)
		r.With(auth.RequireScope("read")).Get("/permissions/users", aiH.PermissionUsers)
		r.With(auth.RequireScope("write")).Post("/permissions", aiH.PermissionSet)
		r.With(auth.RequireScope("write")).Post("/permissions/{id}/revoke", aiH.PermissionRevoke)

		// MCP streamable HTTP (JSON-RPC). Both POST (requests) and GET
		// (SSE stream open) are part of the transport contract.
		r.With(auth.RequireScope("mcp")).Handle("/mcp", aiMCP)

		// Admin surface — the full admin panel as token-auth REST endpoints.
		// Gated by the `admin` scope AND by the token not being confined to a
		// folder (auth.RequireAdminToken — a `root:` token is a folder
		// credential, never an operator one); the bound user is then elevated
		// to an admin principal so the reused admin handler logic runs
		// authorized. Every successful mutating /api/ai/admin/* write lands in
		// the audit log ONCE, through the /api/ai group's AuditMiddleware above
		// (action prefixed "ai." - auth.DoorAction): a second one here wrote
		// every such write twice, the second row empty (2026-10-01).
		r.With(auth.RequireAdminToken).Route("/admin", aiAdmin.Register)
	})

	// ────── ShareX uploader (token-authenticated) - DEPRECATED ──────
	// The pre-0.60 ShareX endpoint, kept unadvertised so installed configs
	// keep working; removed in the next major release. Its successor is the
	// upload door above (POST /api/uploads with an uploader's key). It still
	// answers {"url":"<link>?inline=1"} and stamps origin "sharex".
	sxUploadH := handlers.NewShareX(d.Store, d.StorageResolver, d.Share, d.Cfg.PublicURL)
	sxUploadH.AttachTenants(tenants)
	sxUploadH.AttachACL(d.ACL)
	sxUploadH.AttachE2EPolicy(d.E2EPolicy)
	sxUploadH.AttachThumbs(d.Thumbs)
	sxUploadH.AttachSearchIndex(d.Index)
	sxUploadH.AttachStaged(suh)
	sxUploadH.AttachBody(d.Body)
	r.Route("/api/sharex", func(r chi.Router) {
		r.Use(auth.APITokenMiddleware(d.Store))
		r.Use(callerAddress(tenants))
		r.Use(tenantScope)
		r.Use(auth.AuditMiddleware(d.Store))
		r.With(auth.RequireScope("write")).Post("/upload", sxUploadH.Upload)
	})

	// ────── WebDAV (/dav/<storage>/<path>, Basic auth — see internal/dav) ──────
	// The path-prefixed mount, for installs without a dedicated S3 host. A
	// client then needs /s3 in its endpoint URL and cannot use virtual-hosted
	// addressing — which is why the host route above is the real answer.
	r.Mount(s3api.Prefix, s3h)
	r.Mount("/dav", dav.NewHandler(dav.Config{Enabled: d.Cfg.DAV.Enabled, Store: d.Store, Resolver: d.StorageResolver, ACL: d.ACL, E2EPolicy: d.E2EPolicy, Index: d.Index, Thumbs: d.Thumbs, Body: d.Body, Quota: d.Quota, Space: d.Space, MultiTenant: d.Cfg.MultiTenant, Auth: d.ProtocolAuth, Locks: fileLocks, Versions: d.Versions, Untrash: trashH.PutBack, LockDir: filepath.Join(d.Cfg.DataDir, "dav")}))

	// ────── healthz ──────
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	// ────── root → admin SPA ──────
	// Bare `/` would otherwise return chi's stock 404. The admin SPA
	// lives at /admin/, so 302 anyone landing on the apex URL there.
	// Demo deployments render a public landing on /admin/login;
	// non-demo deployments render a sign-in form. Either way the SPA
	// owns the user-facing entry.
	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, basepath.Path(req.Context(), "/admin/"), http.StatusFound)
	})

	// ────── embedded static ──────
	wireStatic(r, d.Embed, d.Cfg.BasePath, brander)

	return r
}

// UserUIPrefix is the neutral, end-user mount point for the same SPA the
// admin panel is served from. See wireStatic and GitHub #14.
const UserUIPrefix = handlers.UserUIPrefix

// wireStatic mounts the embedded /admin SPA and the per-asset Web
// Component bundle at /embed.js (+ neighbouring assets).
//
// Layout inside the embed.FS:
//
//	admin/  ← Vite-built Vue 3 admin SPA (index.html + assets/...)
//	web/    ← @brftech/filex Web Component bundle (filex.iife.js +
//	          style.css + LICENSE)
//
// SPA fallback: any /admin/* request that doesn't map to a real file
// falls back to admin/index.html so vue-router's client routes work.
//
// /embed.js + /embed.css + neighbouring map files are served from the
// `web/` subtree so consumers can <script src="/embed.js"> regardless
// of where the iife was actually filed.
//
// Under a base path (internal/basepath) the two documents that name their own
// address — index.html and the PWA manifest — are served rewritten for it
// (spa_shell.go); every other file is served byte for byte, which is what lets
// one build run at the root and under any prefix. The same documents, and the
// worker that precaches them, wear the operator's brand (spa_brand.go).
func wireStatic(r chi.Router, fsys fs.FS, base string, brand *shellBrander) {
	adminFS, err := stripPrefix(fsys, "admin")
	if err != nil {
		// embed/admin missing entirely (likely local dev where the
		// frontend hasn't been built). Surface the error so the
		// operator knows to run pnpm build:web.
		r.Get("/admin/*", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "admin SPA not bundled - frontend build missing", http.StatusNotFound)
		})
	} else {
		shell := newShellDocs(adminFS, base)
		assets := &gzipAssets{}
		spa := spaHandler{root: adminFS, urlPrefix: "/admin", shell: shell, brand: brand, assets: assets}
		// The translator's catalogue context names THIS binary's version
		// (catalogue_version.go), not the one the web build guessed.
		r.Get("/admin/"+catalogueContextPath, catalogueContext(adminFS.ReadFile))
		r.Handle("/admin", redirectUnderBase("/admin/"))
		r.Handle("/admin/", spa)
		r.Handle("/admin/*", spa)
		// vue-router carves out a few "shareable" URLs outside the
		// /admin/ prefix so the editor lives at /files/edit?path=…
		// (FileExplorer's `openPageBase` config). These need the same
		// SPA fallback so a fresh browser tab loads index.html and
		// vue-router takes over.
		filesSPA := spaHandler{root: adminFS, urlPrefix: "", shell: shell, brand: brand, assets: assets}
		r.Handle("/files/edit", filesSPA)
		r.Handle("/files/edit/*", filesSPA)

		// The end-user front door. Same bundle, neutral URL.
		//
		// Reported as GitHub #14: filex already has a browser-first client
		// for ordinary accounts — a non-admin who signs in gets the file
		// manager, not the panel — but it was reached at /admin/explore, so
		// every user of a deployment was told by the address bar that they
		// were inside an administrator's tool. /admin/ is untouched and every
		// existing bookmark still resolves; vue-router picks its history base
		// from whichever prefix served the document (web/src/router/index.ts).
		//
		// ⚠ /drive, not /files: `files` is already a route INSIDE the SPA
		// (the admin file-lookup page, and /files/edit above), so a top-level
		// /files would collide with both.
		userSPA := spaHandler{root: adminFS, urlPrefix: UserUIPrefix, shell: shell, brand: brand, assets: assets}
		r.Handle(UserUIPrefix, redirectUnderBase(UserUIPrefix+"/"))
		r.Handle(UserUIPrefix+"/", userSPA)
		r.Handle(UserUIPrefix+"/*", userSPA)
	}

	webFS, err := stripPrefix(fsys, "web")
	if err != nil {
		r.Get("/embed.js", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "embed.js not bundled - packages/webcomponent build missing", http.StatusNotFound)
		})
		return
	}

	webAssets := &gzipAssets{}
	serveWeb := func(w http.ResponseWriter, req *http.Request, name, cacheControl string) {
		data, err := webFS.ReadFile(name)
		if err != nil {
			http.NotFound(w, nil)
			return
		}
		if ct := contentTypeForName(name); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.Header().Set("Cache-Control", cacheControl)
		webAssets.serve(w, req, name, data)
	}

	// Web Component bundle. /embed.js + /embed.css are aliases for
	// the entry chunks; everything else (lazy chunks like
	// PdfViewer-*.js, *.map, fonts, …) is served verbatim from
	// /embed/<file>.
	//
	// Vite's lib build emits ES module entry as `filex.js` (not
	// `filex.iife.js`); aliasing keeps consumer pages on the
	// stable /embed.js URL.
	mountWebFile := func(public, internal string) {
		r.Get(public, func(w http.ResponseWriter, req *http.Request) {
			serveWeb(w, req, internal, "public, max-age=300")
		})
	}
	mountWebFile("/embed.js", "filex.js")
	mountWebFile("/embed.css", "style.css")

	// /embed/<file> — direct file lookup for code-split chunks +
	// source maps. Chunked imports inside filex.js use the entry's
	// own URL as the import.meta.url base, so chunks resolve to
	// /embed/<chunk>.js when /embed.js itself lives at the root.
	// To make that work we ALSO expose chunk basenames at /
	// (Vite's default base; consumers can change it via
	// `<script src="/embed/filex.js">` if they prefer namespacing).
	r.Get("/embed/*", func(w http.ResponseWriter, req *http.Request) {
		rel := strings.TrimPrefix(req.URL.Path, "/embed/")
		if rel == "" || strings.Contains(rel, "..") {
			http.NotFound(w, nil)
			return
		}
		serveWeb(w, req, rel, "public, max-age=86400")
	})

	// Chunk basenames at the root (e.g. /PdfViewer-B96aE3Uu.js).
	// Vite's default `base: '/'` lib build emits chunk URLs as
	// "/<chunk>.js" relative to the document; without these the
	// browser fetches them from the host page's root and 404s.
	// We only honor the hashed-filename convention so we don't
	// shadow real routes. `.wasm`: the 3D decoders the package ships
	// (scripts/vite-viewer-files.mjs).
	r.Get("/{chunk:[A-Za-z0-9_]+-[A-Za-z0-9_-]+\\.(js|css|wasm)}", func(w http.ResponseWriter, req *http.Request) {
		serveWeb(w, req, chi.URLParam(req, "chunk"), "public, max-age=86400")
	})
}

// publicShellHandler serves the SPA document at a public link (/s/, /d/) when
// a browser asks for HTML. It always answers index.html: the address is a
// TOKEN, not a file, and vue-router reads the path. A browser with no
// JavaScript asks the same way and gets the same document, which sends it on
// to the Go pages (`?nojs=1`), as it does a browser whose page cannot load its
// scripts (handlers.PublicShellFallback).
//
// nil when the frontend is not bundled — a development build, or a binary
// built without `pnpm build:web`. The Go pages below then answer every
// visitor, which is exactly the no-JS fallback, so nothing is unreachable.
func publicShellHandler(fsys fs.FS, base string, brand *shellBrander, rend *templates.Renderer) http.Handler {
	adminFS, err := stripPrefix(fsys, "admin")
	if err != nil {
		return nil
	}
	shell := newShellDocs(adminFS, base)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := adminFS.ReadFile("index.html")
		if err != nil {
			http.Error(w, "admin SPA missing index.html", http.StatusInternalServerError)
			return
		}
		if shell != nil && shell.index != nil {
			data = shell.index
		}
		data = brand.index(data, r)
		// The way to the Go pages for a browser that cannot run this
		// document (handlers.PublicShellFallback). Before the frame below,
		// so its script carries the frame's nonce like the app's own.
		data = handlers.PublicShellFallback(data, r)
		// The administrator's frame around the application (page.shell;
		// public_shell_template.go), with its nonce'd scripts.
		if framed, ok := templatedShell(rend, data, r); ok {
			data = framed
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// ⚠ no-store, not no-cache: this document is served at a public link,
		// and a shared or intermediate cache holding it would hand the next
		// visitor a page that has already been through somebody's PIN gate.
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		_, _ = w.Write(data)
	})
}

// spaHandler serves files under root with an index.html fallback.
type spaHandler struct {
	root      *embedSubFS
	urlPrefix string
	// shell is the index.html and manifest rewritten for a base path; nil at
	// the root, where every file is served as built.
	shell *shellDocs
	// brand dresses index.html, the manifest and the worker in the
	// request's branding, and serves the icons rendered from its logo
	// (spa_brand.go). Nil, or nothing branded: served as above.
	brand *shellBrander
	// assets keeps the hashed files under assets/ compressed.
	assets *gzipAssets
}

func (h spaHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Strip the URL prefix to get a path inside admin/.
	rel := strings.TrimPrefix(r.URL.Path, h.urlPrefix)
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" {
		rel = "index.html"
	}

	// The icons drawn from the operator's logo exist in no build.
	if h.brand != nil && strings.HasPrefix(rel, brandIconDir+"/") {
		h.brand.serveIcon(w, r, strings.TrimPrefix(rel, brandIconDir+"/"))
		return
	}

	// Try the requested file; fall through to index.html for SPA routes.
	data, err := h.root.ReadFile(rel)
	if err != nil {
		// .map / .json missing → 404 (don't return index.html for these
		// or the browser tries to parse HTML as JS).
		if hasAssetExt(rel) {
			http.NotFound(w, r)
			return
		}
		data, err = h.root.ReadFile("index.html")
		if err != nil {
			http.Error(w, "admin SPA missing index.html", http.StatusInternalServerError)
			return
		}
		rel = "index.html"
	}
	if h.shell != nil {
		switch {
		case rel == "index.html" && h.shell.index != nil:
			data = h.shell.index
		case rel == "manifest.webmanifest" && h.shell.manifest != nil:
			data = h.shell.manifest
		}
	}
	switch rel {
	case "index.html":
		data = h.brand.index(data, r)
	case "manifest.webmanifest":
		data = h.brand.manifest(data, r)
	case "sw.js":
		data = h.brand.serviceWorker(data, r)
	}

	ct := contentTypeForName(rel)
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	// Hashed Vite assets get long cache; everything else (index.html,
	// favicon) stays short-lived so a redeploy is picked up promptly.
	if strings.HasPrefix(rel, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		h.assets.serve(w, r, rel, data)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}

// embedSubFS is a thin wrapper around the embedded tree that prepends a
// directory prefix to every ReadFile call — the path-strip behavior the SPA
// handler needs, in six lines.
type embedSubFS struct {
	root   fs.FS
	prefix string
}

func stripPrefix(fsys fs.FS, prefix string) (*embedSubFS, error) {
	if fsys == nil {
		return nil, &emptyEmbedErr{prefix: prefix}
	}
	// Probe: does the prefix exist + contain at least one entry?
	entries, err := fs.ReadDir(fsys, prefix)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, &emptyEmbedErr{prefix: prefix}
	}
	return &embedSubFS{root: fsys, prefix: prefix}, nil
}

func (e *embedSubFS) ReadFile(name string) ([]byte, error) {
	return fs.ReadFile(e.root, e.prefix+"/"+name)
}

type emptyEmbedErr struct{ prefix string }

func (e *emptyEmbedErr) Error() string {
	return "embed/" + e.prefix + " is empty (frontend build missing)"
}

// contentTypeForName picks a sensible Content-Type. We deliberately
// avoid net/http's DetectContentType for .js + .css because it returns
// text/plain for those, which breaks ESM in modern browsers.
func contentTypeForName(name string) string {
	ext := name[strings.LastIndex(name, ".")+1:]
	switch strings.ToLower(ext) {
	case "html":
		return "text/html; charset=utf-8"
	case "css":
		return "text/css; charset=utf-8"
	case "js", "mjs":
		return "application/javascript; charset=utf-8"
	case "wasm":
		return "application/wasm"
	case "json":
		return "application/json"
	case "webmanifest":
		// ⚠ Named explicitly rather than left to the sniffer. With no
		// Content-Type set, net/http falls back to http.DetectContentType,
		// which sees JSON text and answers `text/plain; charset=utf-8` —
		// measured on the built binary. Chrome installs the PWA anyway, but
		// the header is wrong, a strict client is entitled to refuse it, and
		// 90-pwa-install.cy.ts had to weaken its assertion to a "not HTML"
		// check because the answer looked host-dependent. It is not, now: it
		// is this line.
		return "application/manifest+json"
	case "svg":
		return "image/svg+xml"
	case "woff":
		return "font/woff"
	case "woff2":
		return "font/woff2"
	case "ttf":
		return "font/ttf"
	case "ico":
		return "image/x-icon"
	case "png":
		return "image/png"
	case "jpg", "jpeg":
		return "image/jpeg"
	case "webp":
		return "image/webp"
	case "map":
		return "application/json"
	}
	return ""
}

// hasAssetExt reports whether the path looks like a static asset
// reference (so the SPA handler does NOT fall through to index.html
// for missing ones).
func hasAssetExt(name string) bool {
	// ⚠ `.webmanifest` belongs here for the same reason as `.json`: without it
	// a missing manifest falls through to index.html and the browser is handed
	// HTML with a 200, which reads as a corrupt manifest rather than a missing
	// file. That is the break 90-pwa-install.cy.ts guards against.
	for _, ext := range []string{".js", ".css", ".map", ".json", ".webmanifest", ".png", ".jpg", ".jpeg", ".svg", ".webp", ".ico", ".woff", ".woff2", ".ttf", ".wasm"} {
		if strings.HasSuffix(strings.ToLower(name), ext) {
			return true
		}
	}
	return false
}

// sftpHost is the hostname a client should be pointed at: the deployment's own,
// taken from the public URL rather than invented.
func sftpHost(publicURL string) string {
	u, err := url.Parse(strings.TrimSpace(publicURL))
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Hostname()
}

// sftpPort is the TCP port the endpoint listens on.
//
// ⚠ It is NOT the web port. SFTP is raw TCP on a port of its own (2022 by
// convention), and a guide that printed 443 would send every client to a
// reverse proxy that speaks only HTTP.
func sftpPort(addr string) int { return portOf(addr, 2022) }

// portOf reads the port out of a listen address, falling back to a protocol's
// conventional one. ⚠ Port 0 is not a port — it means "pick one" — so it falls
// back rather than being printed in an instruction.
func portOf(addr string, fallback int) int {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return fallback
	}
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		if n, err := strconv.Atoi(addr[i+1:]); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

// ftpsFacts describes the FTPS endpoint to the connection guide.
//
// ⚠ Computed here rather than in the page: the passive port range and whether
// the certificate is self-signed are server facts, and a UI that guessed at
// either would produce instructions that fail as a hang (blocked passive
// ports) or as an unexplained client warning (an unverified certificate).
func ftpsFacts(cfg config.Config, live func() string) handlers.FTPSFacts {
	addr := strings.TrimSpace(cfg.FTPS.Addr)
	// The listener's own address wins: with `:0` the configured value names no
	// port at all, and even with a fixed one the running server is the only
	// thing that knows what actually bound.
	if live != nil {
		if a := strings.TrimSpace(live()); a != "" {
			addr = a
		}
	}
	f := handlers.FTPSFacts{
		Enabled:    cfg.FTPS.Enabled,
		Host:       sftpHost(cfg.PublicURL),
		Port:       portOf(addr, 2121),
		PasvMin:    cfg.FTPS.PassivePortMin,
		PasvMax:    cfg.FTPS.PassivePortMax,
		SelfSigned: cfg.FTPS.CertFile == "" || cfg.FTPS.KeyFile == "",
		AllowPlain: cfg.FTPS.AllowPlain,
	}
	if cfg.FTPS.PublicHost != "" {
		f.Host = cfg.FTPS.PublicHost
	}
	if f.PasvMin == 0 || f.PasvMax == 0 {
		f.PasvMin, f.PasvMax = 30000, 30100
	}
	return f
}

// envManagedExternal reports which external services env/YAML NAMES.
//
// Since 0.57 (task #258) a named service is SEEDED (server.seedExternalDefaults):
// the environment writes a service nothing was configured in, and the admin
// page's edits stand across restarts - `filex settings reseed --external`
// writes the environment's value again on request. The admin API says which
// services the environment named, so the page can say where the first value
// came from and how to take it again (issue #17: a UI must not leave the
// operator to discover what is in force).
//
// ONLYOFFICE's editor language has a variable of its own
// (FILEX_ONLYOFFICE_LANG, seeded the same way), so it is a key of its own:
// external.EnvPinEditorLang.
func envManagedExternal(cfg config.Config) map[string]bool {
	return map[string]bool{
		external.OnlyOffice:       cfg.ExternalServices.OnlyOffice.URL != "",
		external.Drawio:           cfg.ExternalServices.Drawio.URL != "",
		external.EnvPinEditorLang: strings.TrimSpace(cfg.ExternalServices.OnlyOffice.EditorLang) != "",
	}
}

// metricsSupertenantOnly wraps the Prometheus handler with the same tenancy
// question handlers.requireSupertenant asks, expressed here because /metrics is
// a plain http.Handler rather than one of our handler methods.
//
// ⚠ It answers 404 rather than 403 so a scraper pointed at the wrong account
// sees "no such endpoint" instead of a hint that a richer one exists.
func metricsSupertenantOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if scope, ok := tenant.FromContext(r.Context()); ok && scope != nil && !scope.IsSupertenant {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// pageFrameSources is what filex's own pages may frame besides filex itself:
// the external editors that are switched on (draw.io, ONLYOFFICE, the
// converter). A relative address is filex itself, already 'self'.
func pageFrameSources(d *Deps) func(*http.Request) []string {
	return func(r *http.Request) []string {
		var out []string
		for _, name := range []string{external.Drawio, external.OnlyOffice} {
			// Get, not URL: URL answers a switched-off row's address too.
			if s := d.External.Get(r.Context(), name); s.Enabled {
				out = append(out, s.URL)
			}
		}
		// Interfaces on an origin of their own are framed from there.
		if d.Cfg.AppUIOrigin != "" {
			out = append(out, d.Cfg.AppUIOrigin)
		}
		// The ONLYOFFICE editor's frame (task #92), when its origin is not
		// already the document server's above.
		if fo := d.Cfg.ExternalServices.OnlyOffice.FrameOrigin; fo != "" {
			out = append(out, fo)
		}
		// The bot check's widget (Turnstile / reCAPTCHA), while it is on.
		if fo := captchaFrameSource(d.Captcha, r); fo != "" {
			out = append(out, fo)
		}
		return out
	}
}

// officeFrameHost serves the ONLYOFFICE editor's frame on its own origin
// (FILEX_ONLYOFFICE_FRAME_ORIGIN, task #92): on that host the one path
// onlyoffice.FrameHostPath answers, through frame(), and every other path is a
// 404 - the document server's proxy sends filex nothing else, and filex must
// not answer anything else there if it ever did. On every other host the
// /filex-frame/ prefix is a 404 too, so a proxy rule pointed at the wrong
// filex, or a frame origin left unset, never serves filex's pages under it.
// Installed with an empty origin as well (that refusal still holds), and under
// filex's base path too.
func officeFrameHost(origin, basePath string, frame func() http.Handler) func(http.Handler) http.Handler {
	host := ""
	if u, err := url.Parse(origin); err == nil && origin != "" {
		host = strings.ToLower(u.Host)
	}
	prefix := onlyoffice.FrameHostPrefix
	basePrefix := strings.TrimRight(basePath, "/") + prefix
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			onFrameHost := host != "" && strings.EqualFold(r.Host, host)
			switch {
			case onFrameHost && r.URL.Path == onlyoffice.FrameHostPath:
				frame().ServeHTTP(w, r)
			case onFrameHost, strings.HasPrefix(r.URL.Path, prefix), strings.HasPrefix(r.URL.Path, basePrefix):
				http.NotFound(w, r)
			default:
				next.ServeHTTP(w, r)
			}
		})
	}
}

// pageOwnFrames is what a filex page may show of filex ITSELF in a frame, by
// path (security review UI-11): the app interfaces (`/_appui/`, unless they
// have an origin of their own), the download frame an archive starts in
// (`/z/`), the page an app's PDF is printed from (`/_print/`,
// internal/printframe) and a PDF's preview (`/api/files/pdf/`,
// handlers.PDFPreviewPath: Chrome checks the built-in viewer's <object>
// against frame-src, GitHub #124). Named for the host the page was asked on and, when the operator
// set one, the public URL's host too — behind a proxy that does not pass the
// Host on, that is the one the browser used.
func pageOwnFrames(d *Deps) func(*http.Request) []string {
	base := strings.TrimRight(d.Cfg.BasePath, "/")
	return func(r *http.Request) []string {
		// The public address as somebody named it, read at the moment of
		// asking (the admin panel's included).
		public := ""
		if pu := namedAddress(d); pu != "" {
			if u, err := url.Parse(pu); err == nil && plainHostPort(strings.ToLower(u.Host)) {
				public = strings.ToLower(u.Host)
			}
		}
		var out []string
		for _, host := range []string{strings.ToLower(r.Host), public} {
			if host == "" || !plainHostPort(host) {
				continue
			}
			if d.Cfg.AppUIOrigin == "" {
				out = append(out, host+base+"/_appui/")
			}
			out = append(out, host+base+"/z/")
			out = append(out, host+base+printframe.Path)
			out = append(out, host+base+handlers.PDFPreviewPath)
		}
		return out
	}
}

// appUIOrigin is the origin (with the base path) a browser reached the
// interface route at — what an interface's policy names as its own package
// (`<P>`, never 'self': WebKit reads 'self' as the sandboxed frame's opaque
// origin). The Host is the one filex answers on (tenants are told apart by it
// too); a Host that is not a plain host[:port] is not served.
func appUIOrigin(basePath string) func(*http.Request) (string, bool) {
	return func(r *http.Request) (string, bool) {
		host := strings.ToLower(r.Host)
		if !plainHostPort(host) {
			return "", false
		}
		scheme := "http"
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "https"
		}
		return scheme + "://" + host + strings.TrimRight(basePath, "/"), true
	}
}

// appUIHostSplit keeps the interface origin (FILEX_APP_UI_ORIGIN) and
// filex's own apart: on the interface host only the interface route (and
// /healthz, for a probe) answers; on any other host the interface route is
// a 404. The origin was validated by config.Load.
func appUIHostSplit(origin, basePath string) func(http.Handler) http.Handler {
	host := ""
	if u, err := url.Parse(origin); err == nil {
		host = strings.ToLower(u.Host)
	}
	base := strings.TrimRight(basePath, "/")
	prefix := base + "/_appui/"
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			onUIHost := host != "" && strings.EqualFold(r.Host, host)
			isUI := strings.HasPrefix(r.URL.Path, prefix)
			probe := r.URL.Path == "/healthz" || r.URL.Path == base+"/healthz"
			if onUIHost != isUI && !(onUIHost && probe) {
				http.NotFound(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// plainHostPort accepts a DNS name or an IP (IPv6 in brackets), with an
// optional port — nothing that could end a policy directive.
func plainHostPort(h string) bool {
	if h == "" || len(h) > 255 {
		return false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '.', c == '-', c == ':', c == '[', c == ']':
		default:
			return false
		}
	}
	return true
}

// e2eApprovalSpent is OnUse for the encryption rule: record the approval as
// spent (record, e2epolicy.UseRecorder) and tell the person's open explorers,
// whose menus offered it, to ask again (#196). The frame goes through the
// handlers' access emitter, which BuildRouter wires to the hub further down;
// until then it is a no-op.
func e2eApprovalSpent(record func(ctx context.Context, r *model.E2ERequest, u *model.User, dir string)) func(ctx context.Context, r *model.E2ERequest, u *model.User, dir string) {
	return func(ctx context.Context, r *model.E2ERequest, u *model.User, dir string) {
		if record != nil {
			record(ctx, r, u, dir)
		}
		if u != nil {
			handlers.EmitAccessChanged(u.ID)
		}
	}
}

// callerAddress marks a token-authenticated request's context with the
// address its sender reached filex at, for the links the answer hands back
// (tenanturl.Resolver.WithCaller → ForStorageCaller): only while nobody named
// the install's address, and only once the token said who is asking.
func callerAddress(tenants tenanturl.Resolver) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, tenants.WithCaller(r))
		})
	}
}

// platformOrigin is the address the connection guides name for a protocol
// filex serves itself (SFTP, FTPS, NFS, the S3 endpoint): the install's public
// address as somebody named it, read at the moment of asking; while nobody
// did, the address the signed-in caller reached filex at - the guide goes back
// to them (tenanturl.Resolver.ForCaller), and it is the one address on which
// filex is known to answer them.
func platformOrigin(tenants tenanturl.Resolver) func(*http.Request) string {
	return func(r *http.Request) string {
		if tenants.Configured() {
			return tenants.Fallback()
		}
		return tenants.ForCaller(r)
	}
}
