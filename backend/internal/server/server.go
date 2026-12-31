package server

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/aisearch"
	"github.com/brf-tech/filex/backend/internal/antivirus"
	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/appstore"
	"github.com/brf-tech/filex/backend/internal/assoc"
	"github.com/brf-tech/filex/backend/internal/auth"
	authlocal "github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	authoidc "github.com/brf-tech/filex/backend/internal/auth/drivers/oidc"
	"github.com/brf-tech/filex/backend/internal/authsetup"
	"github.com/brf-tech/filex/backend/internal/capability"
	"github.com/brf-tech/filex/backend/internal/clientip"
	"github.com/brf-tech/filex/backend/internal/coedit"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/dbsetting"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/e2epolicy"
	"github.com/brf-tech/filex/backend/internal/enginebin"
	"github.com/brf-tech/filex/backend/internal/external"
	"github.com/brf-tech/filex/backend/internal/filebody"
	"github.com/brf-tech/filex/backend/internal/filecache"
	"github.com/brf-tech/filex/backend/internal/filecheck"
	"github.com/brf-tech/filex/backend/internal/ftpsrv"
	"github.com/brf-tech/filex/backend/internal/history"
	"github.com/brf-tech/filex/backend/internal/identity"
	"github.com/brf-tech/filex/backend/internal/identitystore"
	"github.com/brf-tech/filex/backend/internal/importer"
	"github.com/brf-tech/filex/backend/internal/instancesettings"
	"github.com/brf-tech/filex/backend/internal/loginguard"
	"github.com/brf-tech/filex/backend/internal/mailer"
	"github.com/brf-tech/filex/backend/internal/metrics"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/netguard"
	"github.com/brf-tech/filex/backend/internal/nfssrv"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/officeengine"
	"github.com/brf-tech/filex/backend/internal/onlyoffice"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/permgap"
	"github.com/brf-tech/filex/backend/internal/plainmark"
	"github.com/brf-tech/filex/backend/internal/plugin"
	"github.com/brf-tech/filex/backend/internal/pluginreq"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/publicaddr"
	"github.com/brf-tech/filex/backend/internal/queue"
	"github.com/brf-tech/filex/backend/internal/quota"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/recovery"
	"github.com/brf-tech/filex/backend/internal/replica"
	"github.com/brf-tech/filex/backend/internal/returnto"
	"github.com/brf-tech/filex/backend/internal/rules"
	"github.com/brf-tech/filex/backend/internal/sealstore"
	"github.com/brf-tech/filex/backend/internal/search"
	"github.com/brf-tech/filex/backend/internal/secretbox"
	"github.com/brf-tech/filex/backend/internal/sftpsrv"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/sharezip"
	"github.com/brf-tech/filex/backend/internal/shortlink"
	"github.com/brf-tech/filex/backend/internal/space"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/staging"
	"github.com/brf-tech/filex/backend/internal/storage"
	syncpkg "github.com/brf-tech/filex/backend/internal/sync"
	"github.com/brf-tech/filex/backend/internal/templates"
	"github.com/brf-tech/filex/backend/internal/tenancy"
	"github.com/brf-tech/filex/backend/internal/tenant"
	"github.com/brf-tech/filex/backend/internal/tenantdomain"
	"github.com/brf-tech/filex/backend/internal/tenantstore"
	"github.com/brf-tech/filex/backend/internal/thumb"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/update"
	"github.com/brf-tech/filex/backend/internal/version"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/wasmplugin"

	// register storage and DB drivers via their init() blocks
	"github.com/brf-tech/filex/backend/internal/acl"
	_ "github.com/brf-tech/filex/backend/internal/db/drivers/mysql"
	_ "github.com/brf-tech/filex/backend/internal/db/drivers/postgres"
	_ "github.com/brf-tech/filex/backend/internal/db/drivers/sqlite"
	_ "github.com/brf-tech/filex/backend/internal/queue/drivers/postgres"
	_ "github.com/brf-tech/filex/backend/internal/queue/drivers/redis"
	_ "github.com/brf-tech/filex/backend/internal/queue/drivers/sqlite"
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/ftp"
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/s3"
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/sftp"
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/smb"
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/webdav"
)

// Server is the high-level wrapper around HTTP + workers.
type Server struct {
	cfg             config.Config
	addr            *publicaddr.Address
	store           db.Store
	sqlDB           *sql.DB
	activity        *activity.Recorder
	worker          *syncpkg.Worker
	ops             *ops.Service
	queue           queue.Driver
	qpool           *queue.Pool
	contentPool     *queue.Pool       // the content_index job alone (queue.ContentIndexWorkers)
	ocrPool         *queue.Pool       // the content_ocr job alone (queue.ContentOCRWorkers)
	aiSearch        *aisearch.Service // runs its own worker, only while it is on
	notify          notify.Service
	fileCheck       *filecheck.Service
	replicaSvc      *replica.Service
	replicaCron     *replica.CronScheduler
	replicaReloader *replica.RulesReloader
	trash           *trash.Service
	versions        *versioning.Service
	quota           *quota.Service
	srv             *http.Server
	idx             *search.Index
	pipeline        *thumb.Pipeline
	// thumbRefresh draws what listings and the sync find missing or stale
	// (thumb.Refresher). Nil when thumbnails are switched off.
	thumbRefresh *thumb.Refresher
	// plainMarks looks at the files of encrypted folders (internal/plainmark).
	plainMarks *plainmark.Checker
	resolver   func(int64) (storage.Driver, error)
	mailer     *mailer.Service
	// templates renders every mail and public page (internal/templates):
	// filex's own templates, or the ones an administrator replaced.
	templates *templates.Renderer
	zipWarmer *sharezip.Warmer
	// sftp is the SFTP endpoint, nil when FILEX_SFTP is off. It owns a TCP
	// listener of its own rather than a route on the HTTP server.
	sftp *sftpsrv.Server
	// ftps is the FTPS endpoint, nil when FILEX_FTPS is off. Like the SFTP
	// one it owns its own listener rather than a route.
	ftps *ftpsrv.Server
	// nfs is the NFSv3 endpoint, nil when FILEX_NFS is off.
	nfs *nfssrv.Server
	// box seals what filex must read back (sign-in secrets, a tenant's own
	// certificate key): FILEX_SECRET_KEY.
	box *secretbox.Box
	// domains proves and keeps proving tenants' own domains
	// (docs/TENANT-ADMIN.md); its periodic check runs from Run.
	domains *tenantdomain.Service
	// plugins supervises out-of-process storage drivers, nil when
	// FILEX_PLUGINS_DISABLED. Held here so shutdown stops the processes it
	// started — an orphaned plugin would keep a socket and the storage
	// credentials it was handed.
	plugins *plugin.Manager
	// appPlugins is the in-process wasm registry; closed at shutdown so the
	// compiled modules and the call spool go with the process.
	appPlugins *wasmplugin.Registry
	// stateSettler settles the apps' per-file records an older version left
	// (task #425), in the background after the start; waited for at shutdown
	// before the drivers and the database close.
	stateSettler *wasmplugin.StateSettler
	// officeRunner runs the office engine an app brings, in processes of its
	// own (internal/officeengine); closed at shutdown so they end with filex.
	// Nil when apps are off.
	officeRunner *officeengine.Runner
	// protocolAuth is the shared credential resolver every non-HTTP protocol
	// authenticates through. Held here for the revalidation sweep, which is what
	// makes revoking a credential reach a session that is already open.
	protocolAuth *protocolauth.Resolver
	// stagedUploads owns the staging sweeper. Filled by api.BuildRouter, which
	// constructs the handler the routes use — running the sweeper against a
	// second instance would sweep a different view of the same directory.
	stagedUploads *handlers.StagedUpload
	// coedit is the editing-together relay (internal/coedit); nil when
	// FILEX_COEDIT is off. Its sweep runs with the other background work.
	coedit *coedit.Relay
	// staging is the upload staging area, held so a purge can release the
	// directory that belonged to the node being destroyed instead of leaving
	// it to age out of the idle sweeper (up to upload.staging_ttl later).
	staging *staging.Area

	// drivers is the storage resolver's cache (storage_cache.go): one live
	// driver per storage, wrapped for replication when the storage is linked
	// to an enabled target.
	drivers *storageCache
}

// New constructs and wires a Server but does not Start it.
// catalogueEmbedPath is the English string catalogue inside the embedded
// admin SPA — every key a language pack may translate (wasmplugin
// SetCatalogue). Served to browsers at /admin/i18n/filex-catalogue-en.json
// too, which is where a translator can take the exact catalogue of the
// version they run.
const catalogueEmbedPath = "admin/i18n/filex-catalogue-en.json"

// emailUpgradeRetry is the first wait before a failed look over the accounts'
// addresses is tried again (authsetup.RetryEmailConfirmed).
const emailUpgradeRetry = 30 * time.Second

func New(ctx context.Context, cfg config.Config, embedFS embed.FS) (*Server, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return nil, fmt.Errorf("server: mkdir datadir: %w", err)
	}

	dbDrv, err := db.Get(cfg.DB.Driver)
	if err != nil {
		return nil, err
	}
	sqlDB, err := dbDrv.Open(ctx, cfg.DB.DSN)
	if err != nil {
		return nil, err
	}
	// A database server started beside filex - a Compose service, the Helm
	// chart's Postgres - can still be starting: wait for it (FILEX_DB_WAIT)
	// instead of exiting into a restart loop (GitHub #147). A wrong password
	// or a missing database still fails here at once, with the message the
	// migration gave before. Only `serve` waits; the CLI commands answer at
	// once (they are run by hand, against a server that is already up).
	if err := db.WaitReady(ctx, dbDrv, sqlDB, cfg.DB.Wait, slog.Default()); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("server: migrate: %w", err)
	}
	if err := db.Migrate(ctx, dbDrv, sqlDB); err != nil {
		return nil, fmt.Errorf("server: migrate: %w", err)
	}
	// The file activity log's writer (GitHub #191): every surface that
	// changes or serves a file hands it a row (activity.Record) and goes on;
	// it writes them in batches behind the request. Started before anything
	// that can touch a file.
	fileActivity := activity.Start(sqlDB, cfg.DB.Driver)
	// Every consumer below — handlers, background workers, the trash purge,
	// the CLI — takes the QUOTA-ACCOUNTING store, not the raw one. That
	// wrapper is where users.usage_bytes is kept true: it owns node creation,
	// overwrite and hard delete, so a write surface added later is counted
	// without a line of its own. See internal/quotastore for the rules (and
	// for why the post-write hooks could not host this).
	//
	// ⚠ Wrap HERE, before anything captures `store`. A consumer handed the raw
	// store writes bytes nobody counts — which is precisely the bug this
	// fixes: quota.AddUsage and SetNodeOwner had no callers in the tree at
	// all, so usage_bytes was never incremented, GetNodeOwner always returned
	// nil, and the SubUsage at trash-purge could never fire either.
	//
	// ⚠⚠ And innermost of all, the store that keeps the secrets filex reads
	// back sealed when there is a key (internal/sealstore), so every reader
	// and writer above it - the handlers, the mailer, the notifier, the
	// thumbnail signer, the tenant OIDC drivers - goes through it. Before it
	// sees a row, the start's pass makes the database hold what it keeps from
	// now on: session tokens and recovery codes as their digests, whatever
	// the key; the rest sealed, with the key (SealAtRest).
	atRestBox, err := secretbox.New(cfg.SecretKey)
	if err != nil {
		return nil, fmt.Errorf("secret key: %w", err)
	}
	if done, err := sealstore.SealAtRest(ctx, sqlDB, dbDrv.Dialect(), atRestBox); err != nil {
		slog.Warn("secrets at rest: the start's pass", slog.String("err", err.Error()))
	} else if len(done) > 0 {
		slog.Info("secrets at rest: kept as digests or sealed", slog.Any("rows", map[string]int(done)))
	}
	// The journal of what happens to the files goes INSIDE the accounting one,
	// which reads the row a change is about and hands it on (internal/history).
	accounting := quotastore.New(history.New(sealstore.New(dbDrv.NewStore(sqlDB), atRestBox)))
	accounting.AttachMetrics(quotaMetrics{})
	// The identity wrapper goes OUTSIDE the accounting one so it sees every
	// CreateUser, including those made by the JIT provisioning in the OIDC,
	// LDAP and proxy-header drivers. It names accounts; see identitystore for
	// why that cannot live in the eight call sites (migration 00025).
	var store db.Store = identitystore.New(accounting)

	// Every tenant's platform subdomain, <realm>.<tenant domain>
	// (FILEX_TENANT_DOMAIN, docs/TENANT-ADMIN.md): one process-wide answer
	// every store wrapper's GetProviderByHost gives (db.ResolveExtraHost).
	db.SetTenantDomain(cfg.TenantDomain)

	// The multi-tenant mode this start runs with (internal/tenancy):
	// FILEX_MULTI_TENANT or the config file pin it, else the switch on
	// Admin → Multi-tenant mode. ⚠ HERE, before the first reader of
	// cfg.MultiTenant (the environment's sign-in drivers below): everything
	// after this line is handed the one answer.
	tenancy.Resolve(ctx, store, &cfg)
	// The settings that lived in the environment alone until 0.57 (task
	// #258, internal/instancesettings): the configuration seeds a row on a
	// start that has none, and the row's value is written into cfg here,
	// before the first consumer below is built from it.
	doctorCfg := cfg
	instancesettings.Boot(ctx, store, &cfg)
	// The trusted return addresses (internal/returnto) in force, replaced at
	// once when the Identity providers page saves the list: the SSO start's
	// return_to and an app connection's redirect_uri read this one holder.
	returnOrigins := returnto.NewOrigins(cfg.Auth.ReturnOrigins)
	instancesettings.SetLive("auth.return_origins", func(_ context.Context, v any) {
		if list, ok := v.([]string); ok {
			returnOrigins.Set(list)
		}
	})
	// Imports from another cloud: whether people may, and whether the address
	// may be an internal one. The run reads this holder too.
	importSwitches := &importer.Switches{}
	importSwitches.SetEnabled(cfg.Import.Enabled)
	importSwitches.SetAllowPrivate(cfg.Import.AllowPrivate)
	instancesettings.SetLive("import.enabled", func(_ context.Context, v any) {
		if on, ok := v.(bool); ok {
			importSwitches.SetEnabled(on)
		}
	})
	instancesettings.SetLive("import.allow_private", func(_ context.Context, v any) {
		if on, ok := v.(bool); ok {
			importSwitches.SetAllowPrivate(on)
		}
	})
	// People's rules: whether they run at all (internal/rules).
	ruleSwitches := &rules.Switches{}
	ruleSwitches.SetEnabled(cfg.Rules.Enabled)
	instancesettings.SetLive("rules.enabled", func(_ context.Context, v any) {
		if on, ok := v.(bool); ok {
			ruleSwitches.SetEnabled(on)
		}
	})
	// Before the first storage opens: a driver reads its certificate switch as
	// it connects. From here on cfg says whether this is the start the 0.58.2
	// variable counted on, which the storage seeded at the end of New asks.
	cfg.StorageTLS.SkipVerify = seedStorageTLS(ctx, store, cfg.StorageTLS.SkipVerify)
	// Off on an install that has tenants is maintenance mode: only the
	// platform's own tenant signs in, and a tenant's open session or API key
	// stops working too (auth.MaintenanceLockout, mounted by the router).
	tenantLockout := false
	if !cfg.MultiTenant {
		if n, err := tenancy.CountTenants(ctx, store); err != nil {
			slog.Warn("tenancy: could not count the tenants; a tenant's open session is not held off by maintenance mode until the next start",
				slog.Any("err", err))
		} else if n > 0 {
			tenantLockout = true
			slog.Warn("tenancy: multi-tenant mode is off and the install has tenants: maintenance mode, only the platform's own tenant signs in; nothing is deleted",
				slog.Int("tenants", n))
		}
	}
	slog.Info("tenancy: multi-tenant mode",
		slog.Bool("on", cfg.MultiTenant),
		slog.String("from", tenancyFrom(cfg)))
	switch cfg.TLS.Mode {
	case "", config.TLSModeProxy, config.TLSModeACME:
	default:
		return nil, fmt.Errorf("FILEX_TLS_MODE: %q is neither %q nor %q", cfg.TLS.Mode, config.TLSModeProxy, config.TLSModeACME)
	}

	// Name the accounts that predate migration 00025. Idempotent and cheap
	// (one query plus one UPDATE per unnamed account), so it runs on every
	// start rather than as a one-shot: an account restored from an older dump,
	// or one whose naming lost a race at creation time, is repaired here
	// instead of quietly lacking an SFTP/FTPS login forever.
	if named, err := identitystore.Backfill(ctx, store); err != nil {
		slog.Warn("identity: username backfill failed; accounts without a username can still sign in by email", slog.Any("err", err))
	} else if named > 0 {
		slog.Info("identity: named existing accounts", slog.Int("count", named))
	}

	// A permission this version added must not go missing from what an
	// administrator saved before it existed: a saved role holds only what it
	// allows, so a key it never saw reads "not allowed". perm.UpgradeCatalogue
	// gives every saved role, and every person's own exceptions, the added
	// keys they held through an older one (files.encrypt through
	// files.create), gives every saved role the keys added for everyone
	// (ai.assistant) — once, and records the catalogue.
	// ⚠ A failure does not stop the start: it changes nothing, and the next
	// start does the whole of it again.
	if rep, err := perm.UpgradeCatalogue(ctx, store); err != nil {
		slog.Error("perm: catalogue upgrade failed; roles and exceptions saved before this version lack the permissions it added until a start succeeds",
			slog.Any("err", err))
	} else if rep.DefaultsChanged || rep.RolesChanged > 0 || rep.ExceptionsChanged > 0 {
		slog.Info("perm: saved roles and exceptions given the permissions this version added",
			slog.Any("added", rep.Added),
			slog.Int("custom_roles", rep.RolesChanged),
			slog.Bool("builtin_roles", rep.DefaultsChanged),
			slog.Int("exceptions", rep.ExceptionsChanged))
	}

	// The trash entries an older version made get their grants, once (task
	// #403): up to 0.63 a delete into the trash left them on the path the item
	// came from, where a new item made under that name reached them. Before
	// anything is served, so no request meets them half carried.
	// ⚠ A failure does not stop the start: what it moved stays moved, and the
	// next start does the rest.
	if res, ran, err := trash.CarryLegacyGrants(ctx, store); err != nil {
		slog.Error("trash: the grants of entries deleted before this version were not all carried into the trash; the next start tries again",
			slog.Any("err", err))
	} else if ran && res.Moved > 0 {
		slog.Info("trash: entries deleted before this version took their grants into the trash",
			slog.Int("entries", res.Entries), slog.Int("grants", res.Moved))
	}

	/* wiring:e2 — install-time settings, pinned for the life of the install.
	 *
	 * E2E key escrow is decided once, here, and never again: an encrypted
	 * folder wraps its master key to the escrow identity WHEN IT IS CREATED,
	 * so a folder made while escrow was off has no escrow-wrapped key and
	 * cannot be given one without the folder password. Letting the operator
	 * flip the switch later would produce a server that claims a capability
	 * it does not have over half its data.
	 *
	 * So: an unparseable key is fatal (running without escrow while the
	 * operator believes they configured it is the worst failure mode), and a
	 * key that disagrees with what this data directory was initialised with
	 * is fatal too. Both errors explain themselves — see e2e.PinInstallation. */
	escrowKey, err := e2e.ResolveEscrow()
	if err != nil {
		return nil, err
	}
	bootedAt := time.Now().UTC().Format(time.RFC3339)
	inst, err := e2e.PinInstallation(ctx, store, cfg.DataDir, escrowKey, bootedAt, e2e.ResolveAdoption())
	if err != nil {
		return nil, err
	}
	if inst.E2EEscrowKID != "" {
		attrs := []any{
			slog.String("kid", inst.E2EEscrowKID),
			slog.String("alg", e2e.EscrowAlg),
		}
		if inst.EscrowAdopted() {
			// Repeated on EVERY boot after an adoption, not just the one
			// that performed it. An operator reading today's log to answer
			// "can I open that folder with the escrow key?" needs the
			// boundary date in front of them, and the boot that printed it
			// once may have scrolled out of the retention window months ago.
			attrs = append(attrs, slog.String("adopted_at", inst.E2EEscrowAdoptedAt))
		}
		slog.Info("e2e: key escrow enabled", attrs...)
	}
	if inst.JustAdopted {
		// The adoption boot itself. WARN, not INFO: this installation just
		// gained a second key holder, and the sentence that follows is the
		// one thing an operator must not discover later by experiment.
		slog.Warn("e2e: key escrow ADOPTED on an existing installation - this is not retroactive: "+
			"folders created before now carry no escrow-wrapped key and can never be opened "+
			"with the escrow key, because adding one needs the folder password and the server "+
			"has never had it. Only folders created from now on are escrow-openable.",
			slog.String("kid", inst.E2EEscrowKID),
			slog.String("adopted_at", inst.E2EEscrowAdoptedAt),
			slog.String("adopted_by", inst.E2EEscrowAdoptedBy),
			slog.String("installed_at", inst.PinnedAt))
	}
	/* /wiring:e2 */

	// The sign-in limit, loaded before anything serves: its settings and its
	// counters come from the table into memory once, here, and every decision
	// after that is the memory's (internal/loginguard). A table that cannot be
	// read leaves the defaults and an empty memory; the counters are read again
	// at the next sweep.
	// FILEX_TRUSTED_PROXIES (or config.yaml trusted_proxies) is a seed since
	// 0.57 (task #258): written into `login.trusted_proxies` on a start where
	// the row holds nothing, the row wins from then on, and a start whose
	// configuration says something else logs it once (loginguard
	// proxyseed.go). Before Load, so the memory starts with the seeded list.
	if _, err := loginguard.SeedTrustedProxies(ctx, store, cfg.TrustedProxies); err != nil {
		slog.Warn("loginguard: could not seed the trusted proxies; the configuration's list applies this start", slog.Any("err", err))
	}
	loginGuard := loginguard.New(store)
	if err := loginGuard.Load(ctx); err != nil {
		slog.Warn("loginguard: started without the table's settings or counters", slog.Any("err", err))
	}
	// The install's public address (task #408, internal/publicaddr):
	// FILEX_PUBLIC_URL, else `public_url`, else the address saved on the
	// admin panel, else the built-in guess. ONE value, handed to everything
	// that builds a link; a value saved on the panel applies at once.
	pubAddr := publicaddr.New(cfg, store)
	if err := pubAddr.Load(ctx); err != nil {
		slog.Warn("public address: the panel's value could not be read; links use the configured address this start", slog.Any("err", err))
	}
	// The OIDC callback config.Load put on the guess follows an address saved
	// on the panel - read at start, so a change there applies to a provider
	// set in the environment at the next start (a provider set on the
	// Identity providers page is rebuilt at once, below).
	if pubAddr.Set() && !pubAddr.Pinned() {
		guessed := strings.TrimRight(cfg.PublicURL, "/") + "/api/auth/oidc/callback"
		if cfg.Auth.OIDC.RedirectURL == guessed {
			cfg.Auth.OIDC.RedirectURL = pubAddr.URL() + "/api/auth/oidc/callback"
			slog.Info("auth: the OIDC callback follows the public address saved on the admin panel",
				slog.String("redirect_url", cfg.Auth.OIDC.RedirectURL))
		}
	}
	// What is built from the address at start (the push contact, the own-
	// domain service's platform host, the banner) reads it as it is now.
	startCfg := cfg
	startCfg.PublicURL, startCfg.PublicURLSet = pubAddr.URL(), pubAddr.Set()
	// Which address a request came from. Forwarded headers are believed only
	// from a trusted proxy: `login.trusted_proxies` (the admin page, held in
	// the limiter's memory; seeded above) wins over the configuration's list,
	// and with neither
	// it is `auto` - loopback, plus the container networks filex is attached
	// to minus their gateways (internal/clientip, auto.go). Set before
	// anything serves, because the sign-in throttle counts by it; `auto` is
	// worked out here, once, so its answer (and a warning, when it could not
	// tell) is in the log at start whichever list is in force.
	clientip.SetSource(loginGuard.TrustedProxySource(cfg.TrustedProxies))
	clientip.RefreshAuto()
	// Its housekeeping, every minute, for as long as the server runs (the same
	// context as the other sweepers): the settings are read again — a change
	// saved on another instance arrives within a minute — locks that ran out
	// are released, owed writes retried, idle counters dropped, and `auto` is
	// worked out again (a container can join a network at run time; the log
	// hears of it only when the answer changes).
	// The same tick sweeps the office editing sessions' records whose session
	// never said it ended (#184, onlyoffice.Service.PruneSessions, at most
	// hourly) - once the document server's service exists, further down.
	var officeSessions atomic.Pointer[onlyoffice.Service]
	loginGuard.OnTick = func(tctx context.Context) {
		clientip.RefreshAuto()
		if svc := officeSessions.Load(); svc != nil {
			svc.PruneSessions(tctx)
		}
	}
	go loginGuard.Run(ctx)

	// Auth drivers.
	//
	// ⚠⚠ Every provider is built through authsetup.Build: the environment's
	// here, the Identity providers page's inside authsetup.Live — ONE
	// construction path. Until v0.43.0 the page's settings were read by
	// nothing; now the page adds its providers AFTER the environment's (never
	// in front of `local`) and changes them without a restart. The environment
	// wins where both name the same provider, and password sign-in plus the
	// recovery sign-in stay the environment's alone, so the page cannot lock
	// the instance out. See internal/authsetup.
	//
	// ⚠ The login chain the handlers hold is a proxy over the running set.
	// Before chaining existed a configured LDAP driver was initialised, printed
	// in the boot banner and never reachable (the login handler held exactly
	// one LoginDriver): `FILEX_AUTH_DRIVERS=local,ldap` answered every
	// directory account 401 in under a millisecond. authsetup's assemble
	// chains every login driver, in order, exactly as this block used to.
	//
	// An operating-system provider (windows, pam) named here is refused with a
	// warning of its own (envAuthEntries): it is switched on from the page only.
	//
	// The installation's e-mail token (FILEX_OS_LOGIN_EMAIL_TOKEN). A bad value
	// stops the boot: it becomes part of every such account's address, and
	// falling back silently would mint accounts under an address the operator
	// never chose.
	loginEmailToken := ""
	if cfg.Auth.LoginEmailToken != "" {
		tok, terr := identity.EmailToken(cfg.Auth.LoginEmailToken)
		if terr != nil {
			return nil, fmt.Errorf("FILEX_OS_LOGIN_EMAIL_TOKEN: %w", terr)
		}
		loginEmailToken = tok
	}
	// Before anybody can sign in: the accounts whose address may be the word
	// of the person using them (authsetup.UpgradeEmailConfirmed, once, on a
	// database that had accounts). A failure does not stop the server: until
	// a later try works, no account is given out by its address alone.
	if store != nil {
		if err := authsetup.UpgradeEmailConfirmed(ctx, store, slog.Default()); err != nil {
			slog.Error("auth: "+authsetup.EmailUpgradeFailed, slog.Any("err", err), slog.Duration("next_try", emailUpgradeRetry))
			go authsetup.RetryEmailConfirmed(ctx, store, slog.Default(), emailUpgradeRetry)
		}
	}
	envAuth, err := envAuthEntries(ctx, cfg, store, loginEmailToken)
	if err != nil {
		return nil, err
	}

	// The same key the app-plugin settings and the S3 access keys are sealed
	// with: one mechanism for every secret filex must read back.
	authBox, err := secretbox.New(cfg.SecretKey)
	if err != nil {
		return nil, fmt.Errorf("secret key: %w", err)
	}
	authLive, err := authsetup.New(ctx, authsetup.Options{
		Store:           store,
		Box:             authBox,
		MultiTenant:     cfg.MultiTenant,
		RecoveryLogin:   cfg.Auth.RecoveryLogin,
		PublicURL:       cfg.PublicURL,
		PublicURLFunc:   pubAddr.URL,
		LoginEmailToken: loginEmailToken,
		RetryBackoff:    []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second, 60 * time.Second},
	}, envAuth)
	if err != nil {
		return nil, fmt.Errorf("auth: %w", err)
	}
	authLive.Start(ctx)
	// A page provider's OIDC callback defaults to the public address: one
	// saved on the panel rebuilds them, so the next sign-in names it.
	pubAddr.OnChange(func(string) {
		if err := authLive.Reload(context.WithoutCancel(ctx)); err != nil {
			slog.Warn("auth: the sign-in providers were not rebuilt for the new public address", slog.Any("err", err))
		}
	})
	// Directory sync on each provider's interval (sync_interval; off unless
	// set) — docs/LDAP.md → Directory sync.
	go authLive.RunDirectorySync(ctx)
	authSet := authLive.Current()
	recoveryLogin := authSet.Recovery()
	if recoveryLogin {
		slog.Info("auth: password sign-in is off; the bootstrap administrator can still use it, for recovery",
			slog.String("disable_with", "FILEX_AUTH_RECOVERY_LOGIN=false"))
	}
	if !authSet.PasswordLogin() {
		slog.Warn("auth: no password login driver is enabled; sign-in is SSO/token only")
	}
	var localDrv auth.LoginDriver = authLive.Login()
	var oidcDrv auth.OIDCDriver = authLive.OIDC()
	var dirDrv protocolauth.Directory = authLive.Dir()
	if authSet.HasDirectory() {
		slog.Info("auth: directory passwords accepted on the file protocols",
			slog.String("driver", "ldap"))
	}
	slog.Info("auth: sign-in", slog.String("methods", strings.Join(authSet.Names(), ",")),
		slog.String("password_chain", authLive.LoginName()))

	// One boot line naming the accounts an earlier build stranded in the
	// confine-exempt supertenant. Reports only -- see auditSupertenantAccounts
	// for why moving them is the operator's call and not a migration's.
	auditSupertenantAccounts(ctx, store, cfg.MultiTenant, cfg.Auth.Drivers)

	// A single-tenant install's encryption policy (the e2e.policy setting)
	// binds the platform's own tenant from the first multi-tenant start on:
	// carried once, never again (e2epolicy.CarryInstancePolicy). Without it an
	// install that had switched encryption off would find it on again.
	if _, err := e2epolicy.CarryInstancePolicy(ctx, store, cfg.MultiTenant); err != nil {
		slog.Warn("e2e policy: the install's policy could not be carried to the platform's tenant; it is tried again at the next start",
			slog.String("err", err.Error()))
	}

	// Search index.
	//
	// The search behaviours an admin edits (content extraction, its size cap,
	// the memory budget, the automatic repair) are settings-table rows since
	// 0.57 (task #261): their variables and config.yaml keys seed them on a
	// boot where no row exists yet, and the rows win from then on
	// (internal/search settings.go). Seeded before anything below reads them.
	search.SeedSettings(ctx, store, cfg.Search)
	// Open registration and what a new account starts with (task #400):
	// the variables and config.yaml seed them once (auth newaccount.go).
	auth.SeedNewAccountSettings(ctx, store, cfg.Auth.Registration.Enabled, cfg.Auth.Registration.Approval,
		cfg.Auth.Registration.VerifyEmail, cfg.Auth.NewAccountRole, cfg.Auth.NewAccountQuota)
	var idx *search.Index
	if cfg.Search.Enabled {
		idx, err = search.Open(cfg.Search.IndexPath)
		if err != nil {
			slog.Warn("search index open failed; falling back to SQL LIKE", slog.String("err", err.Error()))
			idx = nil
		}
	}

	// Capability service.
	caps := capability.New(store)
	caps.SetRecoveryLogin(recoveryLogin)
	wireOpenTrigger(caps, cfg.Explorer.SingleClickOpen)
	caps.SetStaticInventory(
		authSet.Names(),
		storage.Names(),
		cfg.DB.Driver,
		cfg.Search.Enabled,
		version.String(),
		"",
		cfg.Demo.Mode,
		cfg.Demo.User,
		cfg.Demo.Pass,
		cfg.DefaultLocale,
		cfg.Auth.OIDC.AutoRedirect,
	)
	// The login page learns of a provider switched on or off on the Identity
	// providers page at once, not at the next restart.
	authLive.OnSwap(func(set *authsetup.Set) {
		caps.SetAuthDrivers(set.Names())
		caps.SetRecoveryLogin(set.Recovery())
	})

	// Sync worker. Bind the search index so every create/update/delete
	// during a sync run also updates Bleve — without this, the in-toolbar
	// search box only sees rows the admin's "Rebuild" button has touched.
	// FILEX_SYNC_INTERVAL reaches the sync worker HERE. Until now it was
	// parsed into config and read by nobody, while loopPoll used a hardcoded
	// 15m that happened to match the default.
	worker := syncpkg.NewWithInterval(store, cfg.Sync.DefaultInterval)
	if idx != nil {
		worker.AttachIndex(idx)
	}
	// The catalogue repair of a storage that states none (issue #383), set
	// before the first scan. A value that is neither mode is said here, once;
	// the built-in default stays.
	if !storage.SetCatalogueRepairDefault(cfg.Sync.CatalogueRepair) {
		slog.Warn("config: FILEX_CATALOGUE_REPAIR (sync.catalogue_repair) is neither automatic nor warn; keeping the default",
			slog.String("value", cfg.Sync.CatalogueRepair),
			slog.String("default", storage.CatalogueRepairDefault()))
	}

	// Staging area for resumable uploads, plus the byte-source resolver every
	// read surface consults. Both are constructed HERE, before the services
	// that need them, because a staged upload publishes its node the moment the
	// client commits and transfers the bytes afterwards: during that window the
	// driver does not have the object, and a service that asks it directly
	// fails or reads the version being replaced.
	//
	// This one uses the raw (unscoped) store, like every other background
	// service in this function. The router builds its own over the tenant-
	// scoped store — same helper, each bound to the store its layer already
	// uses, so no tenant boundary moves.
	stagingArea := staging.New(cfg.Upload.StagingDir)

	// The local copy filex prepares for a big file on a slow backend. ONE
	// cache for the whole instance, shared by this background resolver and the
	// router's: two caches over the same directory would each enforce the
	// global cap against half the truth, and the cap is the part that must not
	// be wrong.
	fileCacheCfg := filecache.Config{
		Dir:             cfg.Cache.Dir,
		MinSize:         cfg.Cache.MinSize,
		MaxBytes:        cfg.Cache.MaxBytes,
		SlowBytesPerSec: cfg.Cache.SlowBytesPerSec,
	}
	if cfg.Cache.Disabled {
		fileCacheCfg.Dir = ""
	}
	fileCache := filecache.New(fileCacheCfg)
	if fileCache.Enabled() {
		slog.Info("filecache: enabled",
			slog.String("dir", cfg.Cache.Dir),
			slog.Int64("min_size", fileCache.MinSize()),
			slog.Int64("max_bytes", fileCache.MaxBytes()),
			slog.Int64("bytes", fileCache.Bytes()),
			slog.Int("entries", fileCache.Len()))
	} else {
		slog.Info("filecache: disabled (FILEX_CACHE=0)")
	}

	bgBody := filebody.New(store, stagingArea).WithCache(fileCache)

	// Thumbnail pipeline.
	// SVG: the built-in engine (thumb/svgwasm) draws SVGs on every install.
	pipelineCaps := thumb.Capabilities{Image: true, SVG: true}
	cap, _ := caps.Get(ctx)
	if cap != nil {
		pipelineCaps.Video = cap.Thumbs.Video
		pipelineCaps.Audio = cap.Thumbs.Audio
		pipelineCaps.PDF = cap.Thumbs.PDF
		pipelineCaps.SVG = cap.Thumbs.SVG
		pipelineCaps.RSVG = enginebin.Probe().Has(enginebin.RSVG)
		pipelineCaps.HEIF = cap.Thumbs.ImageMagick
	}
	// enginebin.HEIC: the capabilities refresh above already ran the HEIC
	// decode probe, so this is its cached answer.
	logThumbCapabilities(pipelineCaps, enginebin.HEIC())
	pipeline := thumb.New(store, cfg.Thumbs.CacheDir, pipelineCaps)
	// Before the first thumbnail: copies a killed process left behind (#114).
	pipeline.ClearWork()
	pipeline.AttachBody(bgBody)
	pipeline.AttachSettings(store)
	// Listings and the storage sync hand it what is missing or stale; it
	// draws in the background (docs/thumbnails.md, Design notes). Only while
	// thumbnails are on: FILEX_THUMBS_ENABLED=false must not be answered by
	// every listing queueing renders.
	var thumbRefresh *thumb.Refresher
	if cfg.Thumbs.Enabled {
		thumbRefresh = thumb.NewRefresher(pipeline, store, 4096)
	}

	// Share service. It owns the PIN gate for EVERY public link — /s/, /d/
	// and an app plugin's page — so it is also what signs the unlock cookie a
	// visitor gets for answering one. ⚠ Without the instance secret the
	// cookie is signed with a per-process key: correct, but every visitor is
	// asked again after a restart and two instances behind one address never
	// agree.
	shareSvc := share.NewService(store)
	shareSvc.AttachSecret(cfg.SecretKey)

	// Storage plugins — drivers that live outside this binary. Started BEFORE
	// the resolver pre-warms storages below: a storage on `plugin:foo` can
	// only open once that plugin has described itself and registered, and a
	// pre-warm that ran first would log "unknown driver" for every one of
	// them. WaitReady bounds that wait; a plugin that is slower than it still
	// registers, and its storages open on first use.
	if cfg.PluginLoopbackSources {
		slog.Warn("FILEX_PLUGIN_LOOPBACK_SOURCES is on: plugin and app downloads may reach this machine's own addresses - for development and tests only, never on a server")
	}
	var pluginMgr *plugin.Manager
	if !cfg.PluginsDisabled {
		pluginMgr, err = plugin.New(plugin.Options{
			Store:           store,
			Dir:             filepath.Join(cfg.DataDir, "plugins"),
			SecretKey:       cfg.SecretKey,
			Log:             slog.Default(),
			Conformance:     cfg.PluginConformance,
			TrustedKeys:     cfg.PluginTrustedKeys,
			MaxInFlight:     cfg.PluginMaxInFlight,
			LoopbackSources: cfg.PluginLoopbackSources,
		})
		if err != nil {
			return nil, fmt.Errorf("server: plugins: %w", err)
		}
		// Started below, once the app store has put every license hold in
		// place (startStoragePlugins) - still before the pre-warm.
	}

	// App plugins — in-process wasm modules (internal/wasmplugin). Loaded
	// after the storage plugins, before the router: a job reads storages
	// through the resolver (wired below) and never needs the storage
	// plugins to be up first.
	var appPlugins *wasmplugin.Registry
	appPluginsReason := ""
	switch {
	case cfg.AppPluginsDisabled:
		appPluginsReason = "app plugins are disabled on this instance (FILEX_APP_PLUGINS_DISABLED)"
	case !wasmplugin.ArchSupported():
		appPluginsReason = "app plugins need an amd64 or arm64 host (no wasm compiler for " + goruntime.GOARCH + ")"
	default:
		wasmplugin.HostVersion = version.String()
		// The apps' own data (internal/appdata): never filex's database.
		appData, derr := openAppData(ctx, &cfg)
		if derr != nil {
			slog.Warn("app-data: unavailable; apps that keep data answer unavailable", slog.Any("err", derr))
		}
		appPlugins, err = wasmplugin.New(wasmplugin.Options{
			Data:        appData,
			MultiTenant: cfg.MultiTenant,
			RoutePool:   cfg.AppRoutePool,
			// The tenant-scoped wrapper: inert without a scope on the context
			// (plugin rows are instance-wide), and the directory chokepoint
			// once a job or request carries one (users_lookup).
			Store: tenantstore.New(store),
			// An app's public page IS a share (00046), so it is minted by the
			// same service every other link is — same expiry ceiling, same PIN
			// gate, same Shares list the administrator revokes from.
			Share:       shareSvc,
			Dir:         filepath.Join(cfg.DataDir, "app-plugins"),
			SecretKey:   cfg.SecretKey,
			TrustedKeys: cfg.PluginTrustedKeys,
			Demo:        cfg.Demo.Mode,
			Log:         slog.Default(),
			// HTTP is left nil on purpose: the registry's own client is the
			// guarded one (netguard.DownloadClient).
			LoopbackSources: cfg.PluginLoopbackSources,
			GitHubRawBase:   cfg.AppGitHubRawBase,
			MaxInputBytes:   int64(cfg.AppPluginMaxInputMB) << 20,
			MaxOutputBytes:  int64(cfg.AppPluginMaxOutputMB) << 20,
			MaxWasmBytes:    int64(cfg.AppPluginMaxWasmMB) << 20,
			MaxUIBytes:      int64(cfg.AppPluginMaxUIMB) << 20,
			// The stream sessions of media:stream (media.go): their limits
			// as instancesettings.Boot left them in cfg, and the base path
			// their addresses are under.
			BasePath: cfg.BasePath,
			Media:    mediaOptions(cfg.Media),
		})
		if err != nil {
			slog.Warn("app-plugins: runtime unavailable; continuing without them", slog.Any("err", err))
			appPluginsReason = err.Error()
			appPlugins = nil
		} else if err := appPlugins.Load(ctx); err != nil {
			slog.Warn("app-plugins: load failed; continuing", slog.Any("err", err))
		}
		// The interface's string catalogue, so the Apps screens can say how
		// much of it a language pack covers. The web build writes it
		// (web/vite.config.ts → scripts/lib/i18n-catalogue.mjs) next to the
		// SPA it describes, so the numbers are always about THIS binary's
		// interface. A binary built without the web build has none, and the
		// screens say "coverage unknown" rather than inventing a percentage.
		if appPlugins != nil {
			if b, err := embedFS.ReadFile(catalogueEmbedPath); err == nil {
				if keys, err := wasmplugin.ParseCatalogue(b); err == nil {
					appPlugins.SetCatalogue(keys)
				} else {
					slog.Warn("app-plugins: string catalogue unreadable; language coverage unknown", slog.Any("err", err))
				}
			}
		}
	}
	// What the SERVER writes to a person — e-mails, the no-JS public pages,
	// the install review — speaks the language packs' languages too, and
	// falls back to the instance default before English (internal/srvtext).
	// ⚠ Only a live registry: a nil *Registry in the interface would be a
	// non-nil Packs that answers nothing, which reads the same but hides the
	// "plugins off" case from anybody debugging it.
	srvtext.SetDefault(cfg.DefaultLocale)
	if appPlugins != nil {
		srvtext.SetPacks(appPlugins)
	}

	// The app store side (internal/appstore): trusted stores, install links,
	// paid apps' licenses. Only with the app runtime. A paid app's hold is
	// applied here, before the router serves anything.
	var appStore *appstore.Service
	if appPlugins != nil {
		storeBox, berr := secretbox.New(cfg.SecretKey)
		if berr != nil {
			slog.Warn("app-store: secret key unusable; license keys cannot be kept", slog.Any("err", berr))
		}
		appStore = appstore.New(appstore.Options{
			Store:           store,
			Client:          appstore.NewClient(netguard.Policy{Loopback: cfg.PluginLoopbackSources}, "filex/"+version.String()),
			Box:             storeBox,
			Loopback:        cfg.PluginLoopbackSources,
			ConfigStores:    cfg.AppStoreURLs,
			ConfigStoresSet: cfg.AppStoreURLsSet,
			ConfigKeys:      cfg.AppStoreKeys,
			FilexVersion:    version.String(),
			// A license holds an app, or a storage plugin installed from a
			// store (#215: its license row is "storage:<name>").
			Holder: newLicenseHolder(appPlugins, pluginMgr),
			Log:    slog.Default(),
		})
		appStore.Start(ctx)
		go appStore.Run(ctx)
	}
	// The storage plugins start now: after every hold a license puts on one
	// (appStore.Start above, or - the store off - every plugin under a
	// store's license held), never before (plugin_start.go).
	startStoragePlugins(ctx, pluginMgr, store, appStore)

	// Default apps (internal/assoc): which handler opens a kind of file and
	// which draws its thumbnails. Only with app plugins: without them filex
	// alone opens and draws every kind, as before 0.50.
	var assocSvc *assoc.Service
	if appPlugins != nil {
		assocSvc = assoc.New(store)
		assocSvc.SetSource(appPlugins)
		assocSvc.SetBuiltinThumb(thumb.BuiltinDraws)
		pipeline.AttachApps(&appThumbs{assoc: assocSvc, reg: appPlugins})
	}

	srvObj := &Server{
		cfg:          cfg,
		addr:         pubAddr,
		box:          authBox,
		plugins:      pluginMgr,
		appPlugins:   appPlugins,
		store:        store,
		sqlDB:        sqlDB,
		activity:     fileActivity,
		worker:       worker,
		idx:          idx,
		pipeline:     pipeline,
		thumbRefresh: thumbRefresh,
	}

	// External services (OnlyOffice, drawio, converter) resolve from the
	// `external_services` table on every use, so what the admin UI saves is
	// what the running process does.
	// Their secrets are stored sealed with FILEX_SECRET_KEY (external/secret.go).
	extSecrets, err := external.NewSecrets(cfg.SecretKey)
	if err != nil {
		return nil, fmt.Errorf("external services secret box: %w", err)
	}
	extResolver := external.New(store).UseSecrets(extSecrets).UseEnvSecrets(external.EnvSecrets(cfg))

	// OnlyOffice integration.
	//
	// ⚠⚠ Built UNCONDITIONALLY. It used to be constructed only when env/YAML
	// carried a URL and a secret, which meant an operator who configured
	// OnlyOffice from the admin UI — the only option when the document server
	// lives in a separate compose file — got a nil service and a permanent 503
	// "onlyoffice not configured", while the Test button, the admin listing and
	// /api/files/capabilities all read the DB row and reported it healthy
	// (issue #17). The boot values are kept as the fallback for installs that
	// have no row yet; Live is what decides.
	ooSvc := onlyoffice.New(
		store,
		nil, // resolver wired below once it exists
		cfg.ExternalServices.OnlyOffice.URL,
		cfg.ExternalServices.OnlyOffice.JWTSecret,
		cfg.PublicURL,
		0,
	)
	officeSessions.Store(ooSvc)
	ooSvc.LivePublicURL = pubAddr.URL
	ooSvc.Live = func(ctx context.Context) (string, string) {
		st := extResolver.Get(ctx, external.OnlyOffice)
		if !st.Enabled {
			return "", ""
		}
		return st.URL, st.Secret
	}
	// The address the document server comes BACK to. Read live like the rest,
	// so an operator who discovers their container cannot resolve the public
	// hostname fixes it in the admin page rather than in a restart.
	ooSvc.LiveCallbackURL = func(ctx context.Context) string {
		return extResolver.Get(ctx, external.OnlyOffice).CallbackURL
	}
	// The address filex's own requests go to (GitHub #143): conversions,
	// thumbnails, the Test's questions, the download of a saved document.
	ooSvc.LiveInternalURL = func(ctx context.Context) string {
		return extResolver.Get(ctx, external.OnlyOffice).InternalURL
	}
	// The editor's language (onlyoffice/lang.go): the administrator's setting,
	// read live like the URL, and the instance's language for a person who
	// named none.
	ooSvc.LiveEditorLang = func(ctx context.Context) string {
		return extResolver.Get(ctx, external.OnlyOffice).EditorLang
	}
	ooSvc.DefaultLocale = cfg.DefaultLocale

	// The office engine's back ends (office_backends.go): the engine an app
	// brings (the Office editor's, run by internal/officeengine in processes
	// of its own, compiled in the background after an install) and the
	// Document Server, if one is connected. Which one works, when both are
	// there, is the administrator's (Default apps → the engine).
	var officeRunner appEngine
	var officeApps func() []wasmplugin.OfficeEnginePackage
	if appPlugins != nil {
		runner := officeengine.New(officeengine.Options{
			CacheDir:    officeEngineCacheDir(cfg.DataDir),
			MaxMB:       func() int { return cfg.OfficeEngineMaxMB },
			Slots:       func() int { return pipeline.OfficeLimits().Slots },
			IdleTimeout: officeEngineIdle,
			Log:         slog.Default(),
		})
		srvObj.officeRunner = runner
		officeRunner = runner
		officeApps = appPlugins.OfficeEngines
	}
	office := newOfficeBackends(ooSvc, officeRunner, assocSvc, officeApps, version.String())
	// Office thumbnails are drawn by the same back ends (thumb/office.go): the
	// pipeline asks them through the adapter, and the Default apps chain
	// names the drawer ("onlyoffice", whichever back end runs) first for the
	// office kinds while one runs. Both read the configuration in force, so
	// configuring OnlyOffice in the admin page, or an app's engine becoming
	// ready, starts drawing without a restart.
	pipeline.AttachOffice(office)
	if assocSvc != nil {
		assocSvc.SetOnlyOfficeThumb(func(name, mime string) bool {
			return thumb.OnlyOfficeDraws(name, mime) && office.Ready(context.Background())
		})
		// The Document Server as a back end of the office engine.
		assocSvc.SetOnlyOfficeEngine(func() bool { return ooSvc.EnabledCtx(context.Background()) })
		// filex 0.51: a .csv opens in ONLYOFFICE's spreadsheet while it is
		// configured (Default apps: first, filex's table second), read from
		// the same configuration in force as the thumbnails above.
		assocSvc.SetOnlyOfficeOpen(func(name, mime string) bool {
			return ooSvc.EnabledCtx(context.Background())
		})
	}
	logOfficeEditorOrigin(ctx, ooSvc, cfg.ExternalServices.OnlyOffice.FrameOrigin, cfg.AppUIOrigin)

	// The replica rule engine, made before the resolver: every replication
	// wrapper the resolver builds consults it, and the admin endpoints reload
	// this same one (srvObj.replicaReloader below).
	replicaRules, replicaReloader := replica.NewRulesEngine(store)

	// Storage resolver — connects API handlers and pipeline to live drivers.
	// ⚠ A storage linked to an enabled replication target comes back WRAPPED
	// (storage_cache.go): its writes fan out to the target. The notification
	// service is read when a wrapper sends, since it is made further down.
	srvObj.drivers = newStorageCache(ctx, store, replicaRules,
		replica.NewNotifierFunc(func() notify.Service { return srvObj.notify }),
		pipeline.AttachStorage)
	resolver := srvObj.drivers.resolve

	// Pre-warm storages so the pipeline knows about them on first access.
	if storages, err := store.ListEnabledStorages(ctx); err == nil {
		for _, st := range storages {
			_, _ = resolver(st.ID)
		}
	}
	srvObj.resolver = resolver
	srvObj.plainMarks = plainmark.New(store, resolver, 0)

	// forgetStorage drops a cached driver so the next resolve rebuilds it from
	// the row as it now stands - its configuration and its replication link
	// (storageCache.forget, issue #21, #186).
	forgetStorage := srvObj.drivers.forget

	// Now that resolver exists, fill in dependents that need it.
	caps.AttachStorageResolver(resolver)
	ooSvc.StorageResolver = resolver

	// The apps' office engine (`engines:office`, alias `engines:libreoffice`)
	// IS this document server, read live like the rest: connecting OnlyOffice
	// in the admin UI turns office conversions on without a restart, and no
	// LibreOffice is looked for (0.50).
	if appPlugins != nil {
		appPlugins.SetOffice(office)
		// And the apps' engines: the registry tells the back ends what runs
		// now, and lets them go of an app's files before an upgrade moves
		// them (this call reads what is installed, and prepares it).
		appPlugins.SetEngineHost(office)
	}
	logOfficeThumbs(ctx, office)

	// Async ops queue — DB-backed, restart-safe.
	opsSvc := ops.NewForDialect(sqlDB, cfg.DB.Driver, resolver)
	opsSvc.SetDeleteWorkers(cfg.Ops.DeleteWorkers)
	opsSvc.SetFinishGrace(jobsGrace(cfg.ShutdownTimeout))
	if err := opsSvc.Migrate(ctx); err != nil {
		slog.Warn("ops: migrate", slog.String("err", err.Error()))
	}
	srvObj.ops = opsSvc
	// Admin → Tools → Thumbnail repair runs the one thumbnail walk
	// (BackfillThumbs), the CLI's too.
	opsSvc.SetThumbRepairer(thumbRepairer{s: srvObj})
	if appPlugins != nil {
		appPlugins.SetStorageResolver(resolver)
		if cfg.MultiTenant {
			appPlugins.SetUserScope(func(ctx context.Context, u *model.User) context.Context {
				return tenant.WithScope(ctx, auth.ScopeForUser(ctx, store, u))
			})
		}
		// state_list answers with files, so it answers through the ACL: a
		// plugin may keep state on a document this person was never given.
		aclRes := acl.New(store)
		appPlugins.SetVisibility(func(ctx context.Context, u *model.User, storageID int64, rel string) bool {
			if u == nil {
				return false
			}
			st, err := store.GetStorage(ctx, storageID)
			if err != nil || st == nil {
				return false
			}
			set, err := aclRes.LoadSet(ctx, u, st)
			if err != nil || set == nil {
				return false
			}
			return set.CanSee(rel)
		})
		// A stream (media:stream, task #385) asks again while it is read
		// whether its person may still read its file; its limits follow
		// Admin → Settings → Plugins at once; what ffmpeg and the hardware
		// can do is found now, in the background, when an app may stream.
		appPlugins.SetMediaAccess(handlers.MediaAccess(store, aclRes, cfg.MultiTenant))
		wireMediaLimits(appPlugins.SetMediaLimits, cfg.Media)
		go appPlugins.WarmMedia(context.Background())
		opsSvc.SetPluginRunner(appPlugins)
		appPlugins.SetOutputGrace(jobsGrace(cfg.ShutdownTimeout) * 4 / 5)
		opsSvc.SetDecorator(appPlugins.DecorateOps)
		// The other direction: scheduled work (the hourly wake-up an app
		// with the `schedule` permission gets) is handed to this same queue
		// as an ordinary plugin-action op, so unattended work and a person's
		// work run through one executor.
		appPlugins.SetJobQueue(opsSvc)
		caps.SetAppPlugins(model.AppPluginsCapabilities{Enabled: true})
		caps.SetAppPluginEngines(appPlugins.Engines)
	}

	// Driver-based persistent queue. Bound to the same *sql.DB for the
	// sqlite default; postgres/redis open their own connection from
	// cfg.Queue.DSN. The Pool itself starts in Start().
	if cfg.Queue.Enabled {
		qDriverName := queueDriverFor(cfg)
		qd, err := queue.Get(qDriverName)
		if err != nil {
			slog.Warn("queue: unknown driver, falling back to sqlite",
				slog.String("requested", qDriverName), slog.String("err", err.Error()))
			qd, _ = queue.Get("sqlite")
			qDriverName = "sqlite"
		}
		qcfg := map[string]any{}
		switch qDriverName {
		case "sqlite", "mysql":
			// Re-use the application *sql.DB so the queue lives in the
			// same file as the metadata store. Also avoids a second
			// migration pipeline — db.Migrate already created ops_queue
			// via 00006_queue.sql.
			qcfg["db"] = sqlDB
		case "postgres":
			// Same rule as sqlite: with no queue DSN of its own the queue
			// lives in the application database, on the application's
			// connection. ops_queue is already there — db.Migrate created it
			// from 00006_queue.sql.
			if cfg.Queue.DSN != "" {
				qcfg["dsn"] = cfg.Queue.DSN
			} else {
				qcfg["db"] = sqlDB
			}
		case "redis":
			if cfg.Queue.DSN != "" {
				qcfg["url"] = cfg.Queue.DSN
			}
		}
		if err := qd.Init(ctx, qcfg); err != nil {
			slog.Warn("queue: init failed; persistent queue disabled",
				slog.String("driver", qDriverName), slog.String("err", err.Error()))
		} else {
			// On boot, re-queue any rows left in `running` from a crash.
			if n, err := qd.RecoverOrphans(ctx, 5*time.Minute); err != nil {
				slog.Warn("queue: recover orphans", slog.String("err", err.Error()))
			} else if n > 0 {
				slog.Info("queue: recovered orphan running ops",
					slog.Int64("count", n), slog.String("driver", qDriverName))
			}
			workers := cfg.Queue.Workers
			if workers <= 0 {
				workers = 4
			}
			srvObj.queue = qd
			srvObj.qpool = queue.NewPool(qd, workers)
		}
	}

	// The AI search (internal/aisearch): made here because the text jobs below
	// tell it what they wrote. Nothing of it runs until Start finds it on.
	aiBox, aiBoxErr := secretbox.New(cfg.SecretKey)
	if aiBoxErr != nil {
		slog.Warn("ai search: no secret box; an API key cannot be stored", slog.String("err", aiBoxErr.Error()))
		aiBox = nil
	}
	var aiText aisearch.TextSource // stays nil without an index: a typed nil is not
	if idx != nil {
		aiText = idx
	}
	srvObj.aiSearch = aisearch.New(&aisearch.Config{Store: store, Box: aiBox}, store, aiText, srvObj.queue)

	// Content extraction ("Bul"): register the async content_index job and
	// hook the search index so every metadata (re)index of an eligible file
	// enqueues extraction — this covers the upload/write handlers AND the
	// sync worker upserts, since both feed Index.IndexNode. Best-effort by
	// design — the write path never blocks on (or fails because of)
	// extraction.
	//
	// ⚠ Wired whether or not content search is switched on: the switch
	// (search.content, the Search page; FILEX_SEARCH_CONTENT seeds it) and the
	// size cap (search.content_max_mb) are read per file, so turning it on
	// takes effect without a restart. Wiring only when it was on at boot made
	// the switch a restart-only setting.
	if idx != nil && srvObj.qpool != nil {
		contentIdx := queue.NewContentIndexer(store, resolver, idx, queue.DefaultContentMaxBytes)
		contentIdx.AttachBody(bgBody)
		contentIdx.AttachSettings(
			func() int64 { return search.ContentMaxBytes(context.Background(), store) },
			func() bool { return search.ContentSetting.Resolve(context.Background(), store) },
		)
		// Its own pool, so the texts the index writes together can be more
		// than the shared pool's few workers; extraction itself stays at
		// that many at once (queue.ContentIndexWorkers, issue #115).
		contentIdx.LimitExtraction(srvObj.qpool.Workers())
		// PDF and office files are read in a process of their own, stopped
		// at a memory ceiling: search.extract_memory_mb, or the budget
		// shared by the extractions that run at once (GitHub #123).
		idx.SetExtractionWorkers(srvObj.qpool.Workers())
		contentIdx.AttachExtractMemory(func() uint64 {
			ceiling, _ := idx.ExtractMemory(context.Background(), store)
			return ceiling
		})
		srvObj.contentPool = queue.NewPool(srvObj.queue, queue.ContentIndexWorkers,
			queue.WithPollInterval(queue.ContentIndexPoll))
		srvObj.contentPool.Register(queue.TypeContentIndex, contentIdx.Handle)
		// Scanned pages are recognised by a job of its own, in a pool of its
		// own: a recognition that takes minutes never holds a content_index
		// worker (task #221).
		contentIdx.AttachOCR(srvObj.queue)
		srvObj.ocrPool = queue.NewPool(srvObj.queue, queue.ContentOCRWorkers,
			queue.WithPollInterval(queue.ContentIndexPoll))
		srvObj.ocrPool.Register(queue.TypeContentOCR, contentIdx.HandleOCR)
		// The AI search works on the text these jobs write. Off, the hook
		// reads one setting and does nothing.
		contentIdx.AttachTextHook(func(ctx context.Context, n *model.Node) {
			srvObj.aiSearch.TextChanged(context.WithoutCancel(ctx), n)
		})
		qd := srvObj.queue
		idx.SetContentHook(func(ctx context.Context, n *model.Node) {
			// WithoutCancel: a client disconnect right after a write must
			// not drop the enqueue mid-flight.
			contentIdx.Enqueue(context.WithoutCancel(ctx), qd, n)
		})
	}

	// Self-repairing search index. An index written by an older document
	// schema is rebuilt in the background, alongside the live one, and
	// swapped in when it is complete — search never goes dark and the text
	// already extracted is carried across (internal/search/rebuild.go).
	//
	// This runs HERE, after the content hook above, so files whose bytes
	// drifted while the old index was in place are re-enqueued for
	// extraction as part of the rebuild. Wiring it any earlier would
	// silently skip that.
	//
	// The setting search.auto_rebuild (FILEX_SEARCH_AUTO_REBUILD seeds it)
	// turns it off; the index then keeps reporting needs_rebuild and an
	// operator can POST /api/admin/search/rebuild?content=1 when it suits
	// them. Read here, once: it decides what this start does.
	if idx != nil {
		idx.ApplyMemoryPercent(search.MemoryPercentSetting.Resolve(ctx, store))
		idx.AutoRebuildIfStale(store, search.AutoRebuildSetting.Resolve(ctx, store))
	}

	// Notifications subsystem. ⚠ `notify.enabled` is a setting since 0.57
	// (Admin → Settings → Notifications): it decides whether the service is
	// built at all, so it applies at the next start.
	if cfg.Notify.Enabled {
		srvObj.notify = notify.New(store, notify.Config{
			WebhookURL:   cfg.Notify.WebhookURL,
			WebhookToken: cfg.Notify.WebhookToken,
			WebhookLang:  cfg.Notify.WebhookLang,
			// The notification digest (internal/notify digest.go): the kinds a
			// person did not mark urgent are told in one notification per
			// window. A tenant's administrators set its defaults.
			Digest: &notify.DigestConfig{MultiTenant: cfg.MultiTenant},
			// Web Push (internal/notify push.go): what the bell tells a person
			// reaches their phone and browsers while filex is closed. Nil when
			// FILEX_PUSH_ENABLED=false.
			Push: pushConfig(startCfg),
			// The emails an event asks for (a file request's owner) and the
			// digest's. The mailer is made further down; it is read when a mail
			// goes, not now.
			Mail: func(ctx context.Context, lang, to string, c notify.MailContent) error {
				m := srvObj.mailer
				if m == nil {
					return mailer.ErrNotConfigured
				}
				key, data := "mail.notification", map[string]any{
					"notice": map[string]any{"event": c.Event, "title": c.Title, "lines": stringsAny(c.Lines)},
					"link":   map[string]any{"url": c.Link},
				}
				if c.Digest {
					key = "mail.digest"
					data["digest"] = map[string]any{"minutes": c.Minutes}
				}
				return templates.Send(ctx, srvObj.templates, m, to, templates.Target{TenantID: c.TenantID, Lang: lang}, key, data)
			},
		})
		// An operating-system sign-in provider (windows) the administrator
		// switched on that can no longer start is left out of the running set;
		// the administrators are told once per reason. A failure at boot (the
		// providers are built before this exists) is raised by this call.
		// The default webhook's language applies to the next delivery: the
		// one instance setting that is live (internal/instancesettings).
		if wl, ok := srvObj.notify.(interface{ SetWebhookLang(string) }); ok {
			instancesettings.SetLive("notify.webhook_lang", func(_ context.Context, v any) {
				if lang, ok := v.(string); ok {
					wl.SetWebhookLang(lang)
				}
			})
		}
		authLive.SetProviderAlarm(func(name, reason string) {
			// The facts only: the server says the alarm from them, in each
			// reader's language, on the bell, a push and an email alike
			// (internal/notify say.go, server.notify.auth_provider_down).
			_, _ = srvObj.notify.Send(context.Background(), notify.Event{
				Event:    notify.EventAuthProviderDown,
				Severity: notify.SeverityWarning,
				Meta:     map[string]any{"provider": name, "reason": reason},
			})
		})
		// An older directory account (keyed by a bare login name before the
		// e-mail rule) that a sign-in found in ANOTHER tenant is left alone; the
		// platform operator is told, once per account (auth.AdoptAccount). An
		// operator event: no tenant administrator's bell carries it.
		auth.SetLegacyAccountAlarm(func(ctx context.Context, e auth.LegacyAccountElsewhere) {
			_, _ = srvObj.notify.Send(context.WithoutCancel(ctx),
				notify.LegacyAccountElsewhere(e.Driver, e.Account, e.AccountTenant, e.LoginTenant))
		})
		// Saved roles that allow adding files but not encrypting - what a save
		// on 0.50 or older leaves behind, and nothing tells from a choice
		// (perm/gaps.go) - are told to the administrators once, here for the
		// ones an older version left (internal/permgap). Admin -> Roles lists
		// them with one click to give the permission back.
		permgap.Announce(ctx, store, srvObj.notify)
	}

	/* koru:k2 av */
	// Optional ClamAV upload scanning ("Koru" v0.4). Only wired when
	// scanning resolved as available — the antivirus.enabled switch is on
	// AND either a binary resolved or a clamd address is configured — AND
	// the persistent queue is up: the scan is an async job (content_index
	// pattern) and must never sit on the upload path. avEnqueue stays nil
	// otherwise, which disables the handlers' emission sink entirely.
	var avEnqueue func(ctx context.Context, n *model.Node)
	var avEnqueueAfterSave func(ctx context.Context, n *model.Node)
	// Database-backed settings seeded from the environment on first boot only.
	// The env var is inert once a row exists (see package dbsetting).
	// ONE list (reseed.go dbSeeders), the one `filex settings reseed` writes
	// over on request. The antivirus family has one rule more (an address
	// with no mode seeds daemon mode), and search's its config.yaml keys
	// (seeded above, before the index opens): their own SeedSettings run it.
	antivirus.SeedSettings(ctx, store)
	dbsetting.SeedAll(ctx, store, dbSeeders()...)
	// After the seeds, once per start: a variable set to something its
	// stored row overrules is named in the log, with the command that
	// applies it (dbsetting drift.go).
	dbsetting.WarnDrift(ctx, store, dbSeeders()...)
	// ⚠⚠ This resolution is what the process RUNS with until it restarts.
	// enabled / mode / clamd address are read once, here, because the lines
	// below are the wiring itself: registering the queue handler and handing
	// the upload surfaces an enqueue function. An admin flipping the switch on
	// the Protection page changes the row, and the page says plainly that it
	// applies at the next restart — SetBoot is what lets it stop saying so
	// once that restart has happened.
	avRes := antivirus.Resolve(ctx, store)
	antivirus.SetBoot(avRes)
	if srvObj.qpool != nil {
		if avScanner := antivirus.NewWithResolution(avRes); avScanner.Supports() {
			avJob := queue.NewAntivirusScanner(store, resolver, avScanner, srvObj.notify, idx,
				antivirus.MaxScanBytesFrom(ctx, store))
			avJob.AttachBody(bgBody)
			// Live ceiling: read per eligibility check so the Protection page
			// applies to the next file scanned, not the next restart.
			avJob.AttachMaxBytes(func() int64 {
				return antivirus.MaxScanBytesFrom(context.Background(), store)
			})
			srvObj.qpool.Register(queue.TypeAntivirusScan, avJob.Handle)
			qd := srvObj.queue
			avEnqueue = func(ctx context.Context, n *model.Node) {
				avJob.Enqueue(ctx, qd, n)
			}
			// Debounced twin for the text editor's save path. ⚠ The window is
			// resolved HERE, per call, not captured at boot: that is what
			// makes the Protection page's field take effect without a
			// restart. Scans already scheduled keep the not_before they were
			// given — nothing rewrites a pending op.
			avEnqueueAfterSave = func(ctx context.Context, n *model.Node) {
				avJob.EnqueueAfterSave(ctx, qd, n, antivirus.SaveWindow(ctx, store))
			}
			// Files that arrive ON a storage instead of through filex — an
			// `aws s3 cp` into the bucket, another process writing on a
			// mounted disk, everything that was already there when the
			// storage was added — reach the catalogue through the sync
			// walk, and only through it. Same enqueue, same eligibility,
			// same handler; the walk decides WHEN (newly catalogued or
			// content drifted, never merely "seen again").
			worker.AttachAntivirus(func(ctx context.Context, n *model.Node) {
				avJob.EnqueueDiscovered(ctx, qd, n)
			})
			slog.Info("antivirus: enabled",
				slog.String("mode", avScanner.Mode()),
				slog.String("bin", avScanner.Bin()),
				slog.String("clamd", avScanner.Address()),
				slog.Duration("save_scan_window", antivirus.SaveWindow(ctx, store)))
		} else if avRes.Enabled {
			// Switched on but unusable. ⚠ Say so loudly: the alternative is a
			// deployment that looks configured (a clamd container named in
			// compose, a green switch on the admin page) and scans nothing.
			reason := "no clamav binary on $PATH"
			if avRes.Err != nil {
				reason = avRes.Err.Error()
			}
			slog.Warn("antivirus: switched on but unavailable; nothing will be scanned",
				slog.String("mode", avRes.Mode),
				slog.String("reason", reason))
		}
	}

	// Replica orchestration. The wrapper Driver itself is built by the
	// resolver (storage_cache.go) for every storage linked to an enabled
	// replication target. This block wires the reconcile, initial copy and
	// report Service to those same wrappers - Fix all, Fix one and the
	// initial copy find a storage's wrapper through the resolver's cache, so
	// they write to the target the storage is linked to NOW - registers its
	// queue handlers and brings the cron scheduler online.
	//
	// ⚠ The Service was built with a nil wrapper until 0.53 ("v0.1 skips
	// that"): every repair answered "no replica configured" (#186).
	{
		srvObj.replicaReloader = replicaReloader
		srvObj.replicaSvc = replica.New(store, srvObj.drivers, srvObj.queue, srvObj.notify)
		srvObj.replicaCron = replica.NewCronScheduler(srvObj.replicaSvc)

		if srvObj.qpool != nil {
			srvObj.qpool.Register(queue.TypeReplicaRetry, srvObj.replicaSvc.HandleRetry)
			srvObj.qpool.Register(queue.TypeReplicaInitialCopy, srvObj.replicaSvc.HandleInitialCopy)
			srvObj.qpool.Register(queue.TypeReplicaReport, func(ctx context.Context, _ queue.Op) error {
				return srvObj.replicaSvc.GenerateReport(ctx)
			})
			srvObj.qpool.Register(queue.TypeReconcile, func(ctx context.Context, _ queue.Op) error {
				_, err := srvObj.replicaSvc.ReconcileAll(ctx)
				return err
			})
		}
	}

	// Quota service — per-user usage accounting + admin set. Taken FROM the
	// accounting wrapper rather than built again, so the ceiling that is
	// enforced and the counter that is moved are the same object over the
	// same tables.
	quotaSvc := accounting.Quota()
	srvObj.quota = quotaSvc
	opsSvc.SetTransferQuota(quotaSvc.CheckTransferOn)
	// Seed the process gauge from the DB so a restart does not report zero
	// usage until the next upload. One pass over the users table at boot;
	// after this the accounting wrapper moves the gauge by the same deltas it
	// writes, so the two never diverge without the DB also being wrong.
	if users, err := store.ListUsers(ctx); err == nil {
		var total int64
		for _, u := range users {
			total += u.UsageBytes
		}
		metrics.QuotaUsageBytes.Set(float64(total))
	}

	// Trash retention service — handles soft-delete restore + scheduled
	// purge of expired tombstones.
	trashSvc := trash.New(store, resolver, quotaSvc)
	// Per-node cache reclamation at the moment a node is destroyed for good.
	//
	// ⚠ Purge only. A soft delete into the trash is reversible, so dropping a
	// restorable file's thumbnail there would be a regression the user sees as
	// a blank tile after restoring. The staging half is the same argument in
	// reverse: a node whose transfer FAILED has its only copy of the bytes in
	// staging, so those may be released only once the node is unrecoverable.
	trashSvc.Reclaim = func(ctx context.Context, nodeID int64) {
		pipeline.Forget(ctx, nodeID)
		srvObj.releaseStagingFor(ctx, nodeID)
	}
	// A grant the trash's purge or restore removes is written to the audit log
	// (task #403), the way protocolsync.DeleteRows writes the ones it removes.
	trashSvc.GrantsGone = protocolsync.TrashGrantsGone(store)
	// The sync drops the row of an object gone from the storage for good
	// (issue #74): the same per-node caches go, the same way.
	worker.AttachReclaim(trashSvc.Reclaim)
	// An entry the storage could not answer for (issue #104): the storage
	// plugin's log and, when its state changes, the audit trail.
	worker.AttachEntryState(entryStateReporter(store, pluginMgr))
	if thumbRefresh != nil {
		worker.AttachThumbs(thumbRefresh.ConsiderAll)
	}
	srvObj.trash = trashSvc

	// Versioning service — snapshots before destructive writes; the API
	// layer exposes list/restore/hard-delete via /api/files/versions and
	// /api/admin/versions. Its daily retention loop (versions.keep_n)
	// starts in Start().
	versionsSvc := versioning.New(store, versioning.StorageResolver(resolver))
	versionsSvc.AttachBody(bgBody)
	srvObj.versions = versionsSvc
	srvObj.fileCheck = filecheck.New(store, resolver, srvObj.notify)

	// Mailer for invite/share notices — verified periodically in Start().
	srvObj.mailer = mailer.New(store)
	// The mail and public-page templates (internal/templates). The raw store:
	// a template row names its tenant itself, and the renderer only ever reads
	// the rows of the tenant a render is for and the install's. The branding
	// it renders in is wired with the HTTP layer (api routes.go), where the
	// branding source lives.
	srvObj.templates = &templates.Renderer{Store: store, MultiTenant: cfg.MultiTenant}
	if pluginMgr != nil {
		// A binary storage plugin that names a source is checked daily and
		// the administrators hear of a newer version once (plugin/updates.go);
		// nothing is installed without an administrator. The range grammar is
		// the apps' own, so there is one in filex.
		notifier := srvObj.notify
		pluginMgr.SetUpdateHooks(plugin.UpdateHooks{
			Range: wasmplugin.JudgeFilexRange,
			Announce: func(ctx context.Context, name, version, notes string) {
				if notifier == nil {
					return
				}
				if _, err := notifier.Send(ctx, notify.Event{
					Event: notify.EventPluginUpdateAvailable, Severity: notify.SeverityInfo,
					// The facts only (the server says the notice, notify
					// say.go). A storage plugin's name is its only label;
					// the sentence reads {plugin} from plugin_label_<lang>.
					Meta: map[string]any{"plugin": name, "plugin_label_en": name, "version": version, "notes": notes},
				}); err != nil {
					slog.Warn("plugins: update notice not sent", slog.String("plugin", name), slog.Any("err", err))
				}
			},
		})
		pluginMgr.StartUpdater(ctx, cfg.AppPluginUpdateCheck && !cfg.Demo.Mode)
	}
	if appPlugins != nil {
		appPlugins.SetNotify(srvObj.notify)
		appPlugins.SetMailer(appMailer{templates: srvObj.templates, mailer: srvObj.mailer})
		appPlugins.SetPublicURL(pubAddr.URL())
		appPlugins.StartSweeper(ctx)
		// Last, because a due item needs the queue, the notifier and the
		// mailer already wired. Demo mode turns it off from the inside;
		// FILEX_APP_PLUGINS_DISABLED never gets here, because it leaves
		// appPlugins nil.
		appPlugins.StartScheduler(ctx)
		// The daily update check (wasmplugin/updates.go): after the notifier,
		// which tells the administrators what moved. Demo mode turns it off
		// from the inside, FILEX_APP_PLUGIN_UPDATE_CHECK=0 from here.
		appPlugins.StartUpdater(ctx, cfg.AppPluginUpdateCheck)
	}

	// Handlers see the tenant-scoped store: storage listings are confined to the
	// request's tenant (no-op unless multi-tenant mode is on — the wrapper only
	// diverges when the context carries a tenant scope). Background services above
	// keep the raw `store`; their contexts carry no scope, so they are unaffected.
	scopedStore := tenantstore.New(store)

	// Folder-share ZIP cache (shared by the download handler and the background
	// warmer) + the warmer itself, which every DefaultWarmInterval re-checks
	// each active folder share and pre-builds its zip if the folder changed, so
	// downloads almost always hit a warm cache. Uses the raw (unscoped) store
	// like the other background services.
	//
	// ⚠ It lives under the CACHE directory, not beside the data: every byte in
	// here is regenerable from the folder it archives, and one 15 GB archive of
	// an eleven-minute share once rode into the backups, the off-site restore
	// and the DR mirror three times over before anyone noticed. Backups should
	// exclude <data>/cache entirely; see docs/SHARING.md.
	zipDir := filepath.Join(cfg.Cache.Dir, "sharezips")
	migrateShareZipDir(filepath.Join(cfg.DataDir, "sharezips"), zipDir)
	zipCache := sharezip.New(zipDir)
	zipCache.WarmMaxBytes = cfg.Cache.ShareZipWarmMaxBytes
	zipCache.MaxAge = cfg.Cache.ShareZipMaxAge
	// The warmed archive holds what a visitor's download of the link would:
	// each member answers the link's creator's download rule
	// (handlers.LinkMembers), asked through a resolver over the same store.
	linkACL := acl.New(store)
	srvObj.zipWarmer = sharezip.NewWarmer(
		zipCache,
		func(ctx context.Context) ([]sharezip.DirShare, error) {
			// ⚠ Paged to completion on purpose. This list is not only what
			// gets pre-built, it is also what the sweeper keeps and what a
			// running build checks itself against — a share truncated off
			// the end of page one would have its archive deleted and its
			// build abandoned while the link still worked.
			const page, maxShares = 500, 100000
			var out []sharezip.DirShare
			complete := false
			for offset := 0; offset < maxShares; offset += page {
				rows, total, err := store.ListAllShares(ctx, nil, true, page, offset)
				if err != nil {
					return nil, err
				}
				for _, sm := range rows {
					if sm.Share == nil || sm.Share.Kind == model.ShareKindDrop {
						continue
					}
					node, nerr := store.GetNode(ctx, sm.Share.NodeID)
					if nerr != nil && !errors.Is(nerr, sql.ErrNoRows) {
						// A database hiccup must not read as "that share
						// is gone": the sweeper would delete a live
						// archive and a running build would abandon
						// itself. Fail the pass; the previous view stands.
						return nil, nerr
					}
					if node == nil || node.Type != model.NodeTypeDirectory {
						continue
					}
					out = append(out, sharezip.DirShare{
						StorageID: node.StorageID, Path: node.Path, NodeID: node.ID,
						Keep: handlers.LinkMembers(ctx, linkACL, store, sm.Share, node.StorageID),
					})
				}
				if len(rows) < page || int64(offset+len(rows)) >= total {
					complete = true
					break
				}
			}
			if !complete {
				// Better no answer than half an answer, for the same
				// reason: half an answer deletes live archives.
				return nil, fmt.Errorf("sharezip: more than %d active shares; refusing a partial list", maxShares)
			}
			return out, nil
		},
		resolver,
		sharezip.DefaultWarmInterval,
		func(f string, a ...any) { slog.Info(fmt.Sprintf(f, a...)) },
	)

	// Release awareness. Constructed even when checking is disabled so the
	// admin endpoints can report WHY there is no information, instead of the
	// page looking broken. Nothing is applied here — Run() only learns, and
	// only a policy that allows it (plus a binary install) ever calls Apply.
	updater := update.New(update.Config{
		Enabled:        cfg.Update.Enabled,
		Policy:         update.ParsePolicy(cfg.Update.Policy),
		Channel:        cfg.Update.Channel,
		ManifestURL:    cfg.Update.ManifestURL,
		Window:         update.ParseWindow(cfg.Update.Window),
		Interval:       cfg.Update.Interval,
		KeepBackups:    cfg.Update.KeepBackups,
		StateDir:       cfg.DataDir,
		CurrentVersion: version.Version,
	})
	// Announce a newly published release once, through the same notification
	// pipeline as everything else operational.
	if srvObj.notify != nil {
		updater.OnNewRelease = func(d update.Decision) {
			sev := notify.SeverityInfo
			if d.Target.IsSecurity() {
				sev = notify.SeverityWarning
			}
			// The facts only: the server says the notice from them, in each
			// reader's language (internal/notify say.go,
			// server.notify.update_available).
			_, _ = srvObj.notify.Send(context.Background(), notify.Event{
				Event:    notify.EventUpdateAvailable,
				Severity: sev,
				Meta: map[string]any{
					"version": d.Target.Version,
					"current": version.Version,
					"step":    string(d.Step),
					"action":  string(d.Action),
					"notes":   d.Target.NotesURL,
					"reason":  d.Reason,
				},
			})
		}
	}
	// A self-upgrade must never be the reason a database becomes unrecoverable:
	// snapshot before the binary is swapped, and abort the upgrade if that
	// fails. Down migrations do not exist, so the backup IS the rollback.
	updater.SetPreApply(func(ctx context.Context, target update.Release) error {
		return snapshotBeforeUpgrade(ctx, cfg, target.Version)
	})
	if updater.Enabled() {
		go updater.Run(ctx)
		slog.Info("updates: checking enabled",
			slog.String("policy", cfg.Update.Policy),
			slog.String("mode", string(updater.Mode())))
	} else {
		slog.Info("updates: checking disabled")
	}

	// Plugin install requests (internal/pluginreq): what an API key leaves
	// instead of installing a plugin. The raw store — the rows are instance-
	// wide, like the plugins — and the hourly expiry of requests nobody
	// decided.
	pluginRequests := pluginreq.New(pluginreq.Options{
		Store: store, Apps: appPlugins, Plugins: pluginMgr, Notify: srvObj.notify,
		TTL: time.Duration(cfg.PluginRequestTTLDays) * 24 * time.Hour,
	})
	pluginRequests.StartSweeper(ctx)

	srvObj.domains = newDomainService(startCfg, store, srvObj.notify, pubAddr)
	if cfg.TLS.ACME() {
		// What filex's own ACME last did per address, for the tenant screen.
		srvObj.domains.ACME = &tenantdomain.ACMEStatus{}
	}
	deps := &api.Deps{
		// The apps' route addresses, shared with filex's own TLS (ACME's
		// host policy reads shortlink.Live).
		Routes:                   shortlink.Live(),
		Domains:                  srvObj.domains,
		Cfg:                      cfg,
		PublicAddress:            pubAddr,
		Store:                    scopedStore,
		AISearch:                 srvObj.aiSearch,
		PluginRequests:           pluginRequests,
		Updater:                  updater,
		Worker:                   worker,
		Index:                    idx,
		Caps:                     caps,
		External:                 extResolver,
		Thumbs:                   pipeline,
		ThumbRefresh:             thumbRefresh,
		PlainMarks:               srvObj.plainMarks,
		Share:                    shareSvc,
		OnlyOffice:               ooSvc,
		Ops:                      opsSvc,
		Activity:                 fileActivity,
		Doctor:                   newDoctorHandler(doctorCfg, dbDrv, sqlDB, store),
		Trash:                    trashSvc,
		Quota:                    quotaSvc,
		Space:                    space.New(resolver, quotaSvc),
		Versions:                 versionsSvc,
		Queue:                    srvObj.queue,
		Notify:                   srvObj.notify,
		ReplicaService:           srvObj.replicaSvc,
		ReplicaCron:              srvObj.replicaCron,
		ReplicaReloader:          srvObj.replicaReloader,
		StorageResolver:          resolver,
		ForgetStorage:            forgetStorage,
		ReplicaLinks:             replicaLinks{cache: srvObj.drivers, svc: srvObj.replicaSvc},
		Plugins:                  pluginMgr,
		AppPlugins:               appPlugins,
		AppPluginsDisabledReason: appPluginsReason,
		AppStore:                 appStore,
		Assoc:                    assocSvc,
		OfficeEngineStates:       office.States,
		OfficeEnginesChanged:     office.EnginesChanged,
		Embed:                    embedFS,
		LocalAuth:                localDrv,
		OIDCAuth:                 oidcDrv,
		Directory:                dirDrv,
		AuthLive:                 authLive,
		ReturnOrigins:            returnOrigins,
		Mailer:                   srvObj.mailer,
		Templates:                srvObj.templates,
		ZipCache:                 zipCache,
		FileCache:                fileCache,
		AVScan:                   avEnqueue,          /* koru:k2 av */
		AVScanAfterSave:          avEnqueueAfterSave, /* koru:k2 av — debounced editor save */
		E2EEscrow:                escrowKey,          /* wiring:e2 — nil when escrow is off */
		LoginGuard:               loginGuard,
		TenantLockout:            tenantLockout,
		ImportSwitches:           importSwitches,
		RuleSwitches:             ruleSwitches,
	}
	// Editing together (internal/coedit, task #189): the relay an app
	// interface with files:co-edit edits a file through. The raw store: its
	// rows are not a tenant's listing. The session keys of ordinary folders
	// are sealed with the same key as every other secret filex reads back
	// (FILEX_SECRET_KEY); without it only encrypted folders could be edited
	// together, and those wait for files:e2e-plaintext.
	if cfg.CoEdit.Enabled {
		srvObj.coedit = coedit.New(coedit.Options{
			Store:            store,
			BlobDir:          cfg.CoEdit.Dir,
			Keys:             authBox,
			MaxMembers:       cfg.CoEdit.MaxMembers,
			MaxLogBytes:      int64(cfg.CoEdit.MaxLogMB) << 20,
			MaxBlobBytes:     int64(cfg.CoEdit.MaxBlobMB) << 20,
			UnsavedRetention: time.Duration(cfg.CoEdit.UnsavedDays) * 24 * time.Hour,
			OnDeparture:      handlers.CoEditDeparture(store),
		})
		deps.CoEdit = srvObj.coedit
		if !authBox.Enabled() {
			slog.Info("coedit: no FILEX_SECRET_KEY - files in ordinary folders are not edited together (an app edits them alone)")
		}
	} else {
		slog.Info("coedit: editing together is off (FILEX_COEDIT=0)")
	}
	// WebDAV server (/dav/<storage>/<path>, HTTP Basic) — the handler itself
	// is composed inside api.BuildRouter (single Mount line, see
	// internal/dav). FILEX_DAV=0 disables the surface; log the state so the
	// kill switch is visible in boot output.
	if cfg.DAV.Enabled {
		slog.Info("webdav: enabled", slog.String("prefix", cfg.BasePath+"/dav"))
	} else {
		slog.Info("webdav: disabled (FILEX_DAV=0)")
	}
	// Which base the web app, the API and every link are served under — the
	// first thing to check when a proxy in front of filex answers 404 (it has
	// to pass the full path: docs/DEPLOYMENT.md, "Serving filex under a
	// sub-path").
	if cfg.BasePath != "" {
		slog.Info("http: serving under a base path",
			slog.String("base_path", cfg.BasePath),
			slog.String("from", cfg.BasePathFrom),
			slog.String("public_url", pubAddr.URL()))
	} else {
		slog.Info("http: serving at the root of the host (no base path)")
	}
	// Who may show filex's pages in a frame (internal/secheaders): the first
	// thing to check when a dashboard that embeds filex shows a refusal.
	if len(cfg.FrameAncestors) > 0 {
		slog.Info("http: pages may be framed by filex and these origins",
			slog.String("frame_ancestors", strings.Join(cfg.FrameAncestors, " ")))
	} else {
		slog.Info("http: pages may be framed by filex itself only (FILEX_FRAME_ANCESTORS unset)")
	}

	// The staging directory itself is created here (not lazily in the router)
	// so a broken/unwritable staging path is a boot-time complaint rather than
	// a surprise on the first big upload. The Area value was built at the top,
	// because the background services already needed it.
	if err := os.MkdirAll(cfg.Upload.StagingDir, 0o755); err != nil {
		slog.Warn("uploads: staging dir unavailable",
			slog.String("dir", cfg.Upload.StagingDir), slog.String("err", err.Error()))
	} else {
		slog.Info("uploads: staging enabled",
			slog.String("dir", cfg.Upload.StagingDir),
			slog.String("ttl", cfg.Upload.StagingTTL.String()),
			slog.Int64("chunk", cfg.Upload.ChunkSize))
	}
	deps.Staging = stagingArea
	srvObj.staging = stagingArea

	// ⚠ Set BEFORE BuildRouter but READ later: the listener does not exist yet,
	// and with `:0` the configured address names no port at all. The closure
	// resolves at request time, when it does.
	deps.FTPSAddr = func() string {
		if srvObj.ftps == nil {
			return ""
		}
		return srvObj.ftps.Addr()
	}

	router := api.BuildRouter(deps)
	srvObj.stagedUploads = deps.StagedUploads
	// The encryption requests (internal/e2epolicy requests.go), built by
	// BuildRouter: a request nobody decides, and an approval nobody spends,
	// expire after seven days — this labels them hourly (the rule refuses a
	// late approval whatever its row still says).
	deps.E2ERequests.StartSweeper(ctx)
	// What people want done with their files by itself (docs/RULES.md).
	deps.RuleEngine.Start(ctx)
	// The AI assistant's conversations are kept for the retention the
	// administrator set (Admin -> Settings -> AI assistant): swept hourly.
	deps.Assistant.StartRetention(ctx)
	// Filled BY BuildRouter when nil — same reason the protocol listeners below
	// are built after it.
	srvObj.protocolAuth = deps.ProtocolAuth

	// SFTP endpoint (its own TCP listener, not a route). OFF unless asked for:
	// a port nobody requested is not something to open for them.
	//
	// ⚠ Built AFTER BuildRouter, and from `deps`: the credential resolver, the
	// ACL resolver and the read door are singletons with their own caches, and
	// a second set would mean "how long does a revoked password keep working"
	// has two different answers depending on which protocol you ask.
	if cfg.SFTP.Enabled {
		hostKeyDir := cfg.SFTP.HostKeyDir
		if hostKeyDir == "" {
			hostKeyDir = filepath.Join(cfg.DataDir, "ssh")
		}
		sftpSrv, err := sftpsrv.New(sftpsrv.Config{
			Enabled:     true,
			Addr:        cfg.SFTP.Addr,
			HostKeyDir:  hostKeyDir,
			Banner:      cfg.SFTP.Banner,
			MaxSpool:    cfg.SFTP.MaxSpool,
			Store:       deps.Store,
			Auth:        deps.ProtocolAuth,
			ACL:         deps.ACL,
			E2EPolicy:   deps.E2EPolicy,
			Resolver:    deps.StorageResolver,
			Body:        deps.Body,
			Quota:       deps.Quota,
			Space:       deps.Space,
			Index:       deps.Index,
			Thumbs:      deps.Thumbs,
			SpoolDir:    cfg.Upload.StagingDir,
			MultiTenant: cfg.MultiTenant,
		})
		if err != nil {
			// A misconfigured host key directory must not take the whole
			// service down: the web app is what most people are here for.
			slog.Error("sftp: not started", slog.String("err", err.Error()))
		} else {
			srvObj.sftp = sftpSrv
		}
	} else {
		slog.Info("sftp: disabled (FILEX_SFTP=0)")
	}

	// FTPS endpoint, same shape as SFTP: its own listener, off unless asked
	// for, and built from `deps` so the credential resolver and the read door
	// are the SAME singletons every other protocol uses.
	//
	// ⚠⚠ AFTER BuildRouter, like the SFTP block above. `deps.ProtocolAuth`,
	// `deps.ACL` and `deps.Body` are filled in BY BuildRouter when they are
	// nil, so a listener constructed before it gets nil for all three — which
	// is exactly what happened here: "ftps: not started … Auth … required",
	// logged at boot while the web app came up fine (2026-08-16, found by
	// pointing curl at the port).
	if cfg.FTPS.Enabled {
		ftpsSrv, err := ftpsrv.New(ftpsrv.Config{
			AllowPlain:     cfg.FTPS.AllowPlain,
			Enabled:        true,
			Addr:           cfg.FTPS.Addr,
			PublicHost:     cfg.FTPS.PublicHost,
			PassivePortMin: cfg.FTPS.PassivePortMin,
			PassivePortMax: cfg.FTPS.PassivePortMax,
			CertFile:       cfg.FTPS.CertFile,
			KeyFile:        cfg.FTPS.KeyFile,
			CertDir:        filepath.Join(cfg.DataDir, "ftps"),
			Banner:         cfg.FTPS.Banner,
			IdleTimeout:    cfg.FTPS.IdleTimeout,
			Store:          deps.Store,
			Auth:           deps.ProtocolAuth,
			ACL:            deps.ACL,
			E2EPolicy:      deps.E2EPolicy,
			Resolver:       deps.StorageResolver,
			Body:           deps.Body,
			Quota:          deps.Quota,
			Space:          deps.Space,
			Index:          deps.Index,
			Thumbs:         deps.Thumbs,
			SpoolDir:       cfg.Upload.StagingDir,
			MultiTenant:    cfg.MultiTenant,
		})
		if err != nil {
			slog.Error("ftps: not started", slog.String("err", err.Error()))
		} else {
			srvObj.ftps = ftpsSrv
		}
	} else {
		slog.Info("ftps: disabled (FILEX_FTPS=0)")
	}

	// NFSv3 endpoint. Same placement rule as the two above: after BuildRouter,
	// built from `deps`.
	if cfg.NFS.Enabled {
		nfsSrv, err := nfssrv.New(nfssrv.Config{
			Enabled:     true,
			Addr:        cfg.NFS.Addr,
			Store:       deps.Store,
			Auth:        deps.ProtocolAuth,
			ACL:         deps.ACL,
			E2EPolicy:   deps.E2EPolicy,
			Resolver:    deps.StorageResolver,
			Body:        deps.Body,
			Quota:       deps.Quota,
			Space:       deps.Space,
			Index:       deps.Index,
			Thumbs:      deps.Thumbs,
			SpoolDir:    cfg.Upload.StagingDir,
			MultiTenant: cfg.MultiTenant,
		})
		if err != nil {
			slog.Error("nfs: not started", slog.String("err", err.Error()))
		} else {
			srvObj.nfs = nfsSrv
		}
	} else {
		slog.Info("nfs: disabled (FILEX_NFS=0)")
	}

	srvObj.srv = &http.Server{
		Addr:              cfg.Listen,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
	}

	// Reconcile external_services with env/YAML (see the function comment: a
	// service the environment configures is re-asserted, one it says nothing
	// about belongs to the admin UI), then seed settings (SMTP/branding/trash)
	// and an initial storage from env — those remain only-if-absent.
	// No secret left in the clear that need not be (external/secret.go): a
	// stored copy of the environment's secret goes, any other is sealed when
	// the key is there.
	if done, err := external.TidyStoredSecrets(ctx, store, extSecrets, external.EnvSecrets(cfg)); err != nil {
		slog.Warn("external services: tidying the stored secrets", slog.String("err", err.Error()))
	} else if len(done.Sealed) > 0 {
		slog.Info("external services: stored secrets sealed with FILEX_SECRET_KEY", slog.Any("names", done.Sealed))
	}
	seedExternalDefaults(ctx, store, cfg)
	extResolver.Invalidate()
	seedFromEnv(ctx, store, cfg)

	return srvObj, nil
}

// migrateShareZipDir moves a pre-existing folder-share ZIP cache out of the
// data directory and into the cache directory, once, at boot.
//
// The archives are regenerable, so the fallback for anything that does not
// move cleanly is to delete them rather than to leave a second cache nobody
// sweeps: an orphaned <data>/sharezips would keep the exact bug this change
// exists to end (files that outlive their share, in the backup set).
func migrateShareZipDir(legacy, dst string) {
	if legacy == "" || dst == "" || legacy == dst {
		return
	}
	if fi, err := os.Stat(legacy); err != nil || !fi.IsDir() {
		return
	}
	if _, err := os.Stat(dst); os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err == nil {
			if err := os.Rename(legacy, dst); err == nil {
				slog.Info("sharezip: moved cache out of the data directory",
					slog.String("from", legacy), slog.String("to", dst))
				return
			}
		}
	}
	// Destination already there, or the rename failed (a cross-device data
	// dir, say). Drop the old copy; the warmer rebuilds what is still shared.
	if err := os.RemoveAll(legacy); err != nil {
		slog.Warn("sharezip: could not remove the legacy cache directory",
			slog.String("dir", legacy), slog.String("err", err.Error()))
		return
	}
	slog.Info("sharezip: removed the legacy cache directory (archives are regenerable)",
		slog.String("dir", legacy))
}

// seedExternalDefaults writes what the environment / config.yaml says about
// the external services (FILEX_ONLYOFFICE_URL / _JWT / _CALLBACK_URL /
// _INTERNAL_URL / _LANG, FILEX_DRAWIO_URL / _INTERNAL_URL) into the `external_services` table under the ONE rule
// every setting a variable gives a first value to follows since 0.57 (task
// #258, package dbsetting): a SEED, never an override.
//
//   - A service with no address stored yet (no row, or a row nothing was
//     configured in) takes the environment's address, callback address and
//     editor language, switched on when an address is given. Its secret
//     (FILEX_ONLYOFFICE_JWT) is not written at all since 0.68: the running
//     process reads it from the configuration (external/secret.go).
//   - A service with an address stored is the admin page's: the environment
//     is not written over it, and a value that differs is said once in the
//     log, naming the way to write it anyway (`filex settings reseed
//     --external`).
//   - An option the environment pins alone (the callback address, the
//     internal address, the editor's language) is written onto a row that
//     has none of its own, and nothing else on the row is touched.
//
// ⚠ Until 0.57 a service the environment named was RE-ASSERTED at every start
// ("compose is declarative"): an edit on External services lasted until the
// next restart. The owner's decision of 2026-10-15 retired that pattern for
// the seed: what an administrator saves on the page stays saved. The upgrade
// note is in the CHANGELOG (0.57) and docs/CONFIGURATION.md.
func seedExternalDefaults(ctx context.Context, store db.Store, cfg config.Config) {
	applyExternalFromConfig(ctx, store, cfg, false)
}

// applyExternalFromConfig is seedExternalDefaults with force: true writes the
// configuration over a stored row as well - `filex settings reseed
// --external`, the explicit way back to what the environment says (the old
// re-assertion, on request). It answers the services it wrote.
func applyExternalFromConfig(ctx context.Context, store db.Store, cfg config.Config, force bool) []string {
	type defRow struct {
		name     string
		url      string
		secret   string
		callback string
	}
	defaults := []defRow{
		{name: "onlyoffice", url: cfg.ExternalServices.OnlyOffice.URL, secret: cfg.ExternalServices.OnlyOffice.JWTSecret, callback: cfg.ExternalServices.OnlyOffice.CallbackURL},
		{name: "drawio", url: cfg.ExternalServices.Drawio.URL, secret: ""},
	}
	// The iframe converter (p2r3/convert) is gone since 0.48: conversion is
	// the Convert app. Its row went with migration 00068; an environment that
	// still names it is told, once, rather than silently ignored.
	if strings.TrimSpace(os.Getenv("FILEX_CONVERT_URL")) != "" {
		slog.Warn("FILEX_CONVERT_URL is no longer used: the iframe converter was removed; install the Convert app (Admin → Apps and plugins → Apps) - docs/APP-PLUGINS.md")
	}
	// ⚠ The environment's secret (FILEX_ONLYOFFICE_JWT) is never written
	// here: the running process reads it from the configuration
	// (external/secret.go). On request (force) a secret stored on the page is
	// cleared, so the environment's is the one in force again.
	var wrote []string
	for _, d := range defaults {
		cur, _ := store.GetExternalService(ctx, d.name)
		if cur != nil && d.url == "" && d.callback == "" {
			// Nothing in the environment: the row is the operator's.
			continue
		}
		// ⚠ Only the callback address given (FILEX_ONLYOFFICE_CALLBACK_URL
		// without FILEX_ONLYOFFICE_URL): the service is the admin page's, and
		// the environment writes that one option and nothing else - onto a row
		// that has none of its own, or on request (#214: run through the
		// address branch below it switched the service off and wiped its URL).
		if cur != nil && d.url == "" {
			stored := external.CallbackURLFromOptions(cur.OptionsJSON)
			if stored == strings.TrimRight(strings.TrimSpace(d.callback), "/") || (stored != "" && !force) {
				continue
			}
			merged, err := external.WithCallbackURL(cur.OptionsJSON, d.callback)
			if err != nil {
				slog.Warn("external service options are not an object; the callback URL was not applied",
					slog.String("name", d.name), slog.String("err", err.Error()))
				continue
			}
			if err := writeRowOptions(ctx, store, cur, merged); err != nil {
				slog.Warn("seed external_services callback URL", slog.String("name", d.name), slog.String("err", err.Error()))
				continue
			}
			wrote = append(wrote, d.name)
			continue
		}
		matches := cur != nil && cur.Enabled == (d.url != "") && cur.URL == d.url &&
			(d.callback == "" || external.CallbackURLFromOptions(cur.OptionsJSON) == d.callback) &&
			(!force || d.secret == "" || cur.SecretEnc == "")
		if matches {
			continue // already what the environment says; nothing to write or say
		}
		// The seed rule: a service with an address of its own is the admin
		// page's. Said once, so an operator who edited compose finds out why
		// nothing changed.
		if cur != nil && strings.TrimSpace(cur.URL) != "" && !force {
			slog.Info("external service: the environment differs from the stored row; the stored row stands (filex settings reseed --external writes the environment's)",
				slog.String("name", d.name),
				slog.Bool("stored_enabled", cur.Enabled),
				slog.String("stored_url", cur.URL),
				slog.String("env_url", d.url))
			continue
		}
		options := "{}"
		secret := ""
		if cur != nil {
			options = cur.OptionsJSON
			secret = cur.SecretEnc
		}
		if d.secret != "" && force {
			secret = ""
		}
		if d.callback != "" {
			merged, err := external.WithCallbackURL(options, d.callback)
			if err != nil {
				slog.Warn("external service options are not an object; the callback URL was not applied",
					slog.String("name", d.name), slog.String("err", err.Error()))
			} else {
				options = merged
			}
		}
		enabled := d.url != ""
		state := "unconfigured"
		if enabled {
			state = "unknown"
		}
		if err := store.UpsertExternalService(ctx, d.name, enabled, d.url, secret, options, time.Time{}, state); err != nil {
			slog.Warn("seed external_services row", slog.String("name", d.name), slog.String("err", err.Error()))
			continue
		}
		if d.url != "" || d.callback != "" {
			wrote = append(wrote, d.name)
		}
	}
	for _, name := range seedInternalURLs(ctx, store, cfg, force) {
		if !slices.Contains(wrote, name) {
			wrote = append(wrote, name)
		}
	}
	if seedOnlyOfficeEditorLang(ctx, store, cfg.ExternalServices.OnlyOffice.EditorLang, force) {
		wrote = append(wrote, external.EnvPinEditorLang)
	}
	return wrote
}

// seedInternalURLs writes FILEX_ONLYOFFICE_INTERNAL_URL and
// FILEX_DRAWIO_INTERNAL_URL (GitHub #143: the address filex itself reaches
// the service at) onto their rows under the seed rule: onto a row that has no
// internal address of its own, or with force over the one it has. It answers
// the services it wrote.
//
// ⚠ Only that option. The row's switch, address and secret are not the
// variable's to touch (writeRowOptions), so an install that configured the
// service on the admin page and gives only the internal address keeps the
// rest as the page left it - the lesson of #214, where a callback address
// given alone switched ONLYOFFICE off.
//
// From 0.62.1 to the release that put the field on the admin page the
// variable was read at every start and never stored: an install upgrading
// from there has its value written on the first start, so nothing changes for
// it, and the page owns it after that. A value that is not an absolute
// http(s) address is said once and not written (the config package refuses
// one from the environment already; this is the config file's).
func seedInternalURLs(ctx context.Context, store db.Store, cfg config.Config, force bool) []string {
	pins := []struct{ name, value string }{
		{external.OnlyOffice, cfg.ExternalServices.OnlyOffice.InternalURL},
		{external.Drawio, cfg.ExternalServices.Drawio.InternalURL},
	}
	var wrote []string
	for _, p := range pins {
		want := strings.TrimRight(strings.TrimSpace(p.value), "/")
		if want == "" {
			continue
		}
		if u, err := url.Parse(want); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			slog.Warn("external_services."+p.name+".internal_url is not an absolute http(s) address and is not used - docs/CONFIGURATION.md#office-and-previews",
				slog.String("value", want))
			continue
		}
		cur, err := store.GetExternalService(ctx, p.name)
		if err != nil || cur == nil {
			// The loop in applyExternalFromConfig creates the row; without it
			// there is nothing to write on.
			slog.Warn("seed external internal URL: no row", slog.String("name", p.name))
			continue
		}
		stored := external.InternalURLFromOptions(cur.OptionsJSON)
		if stored == want {
			continue
		}
		if stored != "" && !force {
			slog.Info("external service: the environment's internal URL differs from the stored one; the stored one stands (filex settings reseed --external writes the environment's)",
				slog.String("name", p.name), slog.String("stored", stored), slog.String("env", want))
			continue
		}
		options, err := external.WithInternalURL(cur.OptionsJSON, want)
		if err != nil {
			slog.Warn("external service options are not an object; the internal URL was not applied",
				slog.String("name", p.name), slog.String("err", err.Error()))
			continue
		}
		if err := writeRowOptions(ctx, store, cur, options); err != nil {
			slog.Warn("seed external internal URL", slog.String("name", p.name), slog.String("err", err.Error()))
			continue
		}
		wrote = append(wrote, p.name)
	}
	return wrote
}

// seedOnlyOfficeEditorLang writes FILEX_ONLYOFFICE_LANG onto the ONLYOFFICE
// row under the seed rule: onto a row that has no editor language of its own
// (or, with force, over the one it has). No value leaves the setting to the
// admin page. It answers whether it wrote.
//
// ⚠ Only the language. The row's switch, address and secret are not the
// variable's to touch: an install that configures ONLYOFFICE on the admin page
// and gives only the language keeps the rest exactly as the page left it
// (writeRowOptions, as for a callback address given alone).
//
// A value ONLYOFFICE does not offer is said once, at boot, and not written:
// "the setting does not work" is how a typo would otherwise look.
func seedOnlyOfficeEditorLang(ctx context.Context, store db.Store, raw string, force bool) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	want, ok := onlyoffice.NormalizeEditorLang(raw)
	if !ok {
		slog.Warn("FILEX_ONLYOFFICE_LANG is not a language the ONLYOFFICE editor offers; the setting on Office and previews stands - docs/ONLYOFFICE.md#the-editors-language",
			slog.String("value", raw))
		return false
	}
	cur, err := store.GetExternalService(ctx, external.OnlyOffice)
	if err != nil || cur == nil {
		// The loop above creates the row; without it there is nothing to write on.
		slog.Warn("seed onlyoffice editor language: no ONLYOFFICE row", slog.String("value", raw))
		return false
	}
	storedRaw := external.EditorLangFromOptions(cur.OptionsJSON)
	if stored, ok := onlyoffice.NormalizeEditorLang(storedRaw); ok && stored == want {
		return false
	}
	if strings.TrimSpace(storedRaw) != "" && !force {
		// The page chose a language: it stands (the seed rule).
		return false
	}
	options, err := external.WithEditorLang(cur.OptionsJSON, want)
	if err != nil {
		slog.Warn("external service options are not an object; the editor language was not applied",
			slog.String("name", external.OnlyOffice), slog.String("err", err.Error()))
		return false
	}
	if err := writeRowOptions(ctx, store, cur, options); err != nil {
		slog.Warn("seed onlyoffice editor language", slog.String("err", err.Error()))
		return false
	}
	return true
}

// writeRowOptions writes a row's options and nothing else: its switch,
// address, secret and last probe go back as they were. For what the
// environment pins as an option alone (a callback address, the editor's
// language) on a service the admin page configured.
func writeRowOptions(ctx context.Context, store db.Store, cur *db.ExternalService, options string) error {
	lastCheck := time.Time{}
	if cur.LastCheck != nil {
		lastCheck = *cur.LastCheck
	}
	return store.UpsertExternalService(ctx, cur.Name, cur.Enabled, cur.URL, cur.SecretEnc, options, lastCheck, cur.LastState)
}

// releaseStagingFor drops the staging directory (and its row) belonging to a
// node that has just been purged.
//
// Without it those bytes sit in <data>/uploads until the idle sweeper's TTL —
// up to a day by default — for a file the user has already deleted permanently,
// which is what "space is not recovered" looked like in issue #18.
//
// ⚠ Provably scoped: the row is looked up BY NODE ID, so the only bytes it can
// touch are the ones that were staged for exactly this node. A row in state
// `committing` is left alone — its bytes are being read by the transfer right
// now, and removing them under a live reader is how a half-written object
// reaches the backend.
func (s *Server) releaseStagingFor(ctx context.Context, nodeID int64) {
	if s == nil || s.staging == nil || !s.staging.Enabled() || s.store == nil || nodeID <= 0 {
		return
	}
	row, err := s.store.GetStagedUploadByNode(ctx, nodeID)
	if err != nil || row == nil {
		return
	}
	if row.State == model.StagedUploadCommitting {
		slog.Info("staged upload kept: its node was purged while the transfer is still running",
			slog.String("id", row.ID), slog.Int64("node", nodeID))
		return
	}
	if err := s.staging.Remove(row.ID); err != nil {
		slog.Warn("staged upload: could not release staging for a purged node",
			slog.String("id", row.ID), slog.Int64("node", nodeID), slog.String("err", err.Error()))
		return
	}
	if err := s.store.DeleteStagedUpload(ctx, row.ID); err != nil {
		slog.Warn("staged upload: released staging but could not remove the row",
			slog.String("id", row.ID), slog.String("err", err.Error()))
	}
	slog.Info("staged upload released with its purged node",
		slog.String("id", row.ID),
		slog.Int64("node", nodeID),
		slog.String("path", row.StorageKey),
		slog.Int64("staged_bytes", row.ReceivedBytes),
		slog.String("state", row.State))
}

// Start runs first-run, prints the banner, starts the worker, and serves
// HTTP. Blocks until ctx is cancelled.
func (s *Server) Start(ctx context.Context) error {
	fr, err := FirstRun(ctx, s.store, s.cfg.DataDir, s.cfg.Seed.AdminEmail, s.cfg.Seed.AdminPassword)
	if err != nil {
		return fmt.Errorf("server: first run: %w", err)
	}
	warnSeedIgnored(slog.Default(), fr)
	// An installation from before the bootstrap administrator was recorded
	// gets it recorded now, once — recovery sign-in needs to know who it is.
	if admin, err := authlocal.EnsureBootstrapAdmin(ctx, s.store); err != nil {
		slog.Warn("auth: could not record the bootstrap administrator",
			slog.String("err", err.Error()))
	} else if admin == nil {
		slog.Warn("auth: recovery sign-in has nobody to let in: the administrator created at installation is gone, or no administrator holds a local password")
	}
	caps, _ := capability.New(s.store).Get(ctx)
	storages, _ := s.store.ListStorages(ctx)
	var capExt map[string]model.ExternalServiceState
	if caps != nil {
		capExt = caps.External
	}
	// The banner names the address as it is now: one saved on the panel
	// counts as set.
	bannerCfg := s.cfg
	if s.addr != nil {
		bannerCfg.PublicURL, bannerCfg.PublicURLSet = s.addr.URL(), s.addr.Set()
	}
	PrintBanner(os.Stdout, bannerCfg, fr, capExt, storages)

	if err := s.worker.Start(ctx); err != nil {
		slog.Warn("sync worker failed to start", slog.String("err", err.Error()))
	}
	if s.ops != nil {
		go s.ops.Run(ctx)
	}
	// The apps' per-file records an older version left (task #425): up to
	// 0.65.1 a record stayed on the path its file had when it was written,
	// so a renamed, moved, trashed or deleted file left it for the next file
	// made under that name. Settled in the background, storage by storage -
	// each storage is asked whether a file stands where a record says - and
	// never before the server serves: a storage that is slow or away holds
	// nothing up, and is asked again at the next start.
	s.stateSettler = &wasmplugin.StateSettler{Store: s.store, Resolve: s.resolver}
	s.stateSettler.Start(ctx)
	if s.qpool != nil {
		// Replica retry / reconcile / report handlers are registered
		// in New() before this point; the legacy ops.Service still
		// owns copy/move/delete via its own goroutine.
		s.qpool.Start(ctx)
	}
	if s.contentPool != nil {
		s.contentPool.Start(ctx)
	}
	if s.ocrPool != nil {
		s.ocrPool.Start(ctx)
	}
	s.aiSearch.Start(ctx)
	if s.zipWarmer != nil {
		s.zipWarmer.Start(ctx)
	}
	// Share max-TTL report: existing links are never shortened by the ceiling
	// (a customer's link minted under the old rule keeps working), so the
	// operator is told how many outlive it — here at boot and in
	// GET /api/admin/protection — and decides by hand.
	go func() {
		svc := share.NewService(s.store)
		if n, err := svc.CountOverMaxTTL(ctx, time.Now()); err == nil && n > 0 {
			slog.Info("share: existing links outlive the max-TTL ceiling (left untouched; see /api/admin/protection)",
				slog.Int("links", n), slog.Int("max_ttl_days", svc.MaxTTLDays(ctx)))
		}
	}()
	// Staging sweeper — an upload area with no GC is a disk incident waiting.
	// Sweeps once at boot, then on the configured interval; every removal is
	// logged with its id, path and staged size.
	if s.stagedUploads != nil {
		go s.stagedUploads.RunSweeper(ctx, s.cfg.Upload.SweepInterval)
	}
	// Editing together: members whose page went away are dropped, and
	// sessions nobody is in are forgotten on time (internal/coedit sweep.go).
	if s.coedit != nil {
		go s.coedit.Run(ctx)
	}
	// Thumbnail cache reconciler — the same argument as the staging sweeper,
	// for the directory that had no GC at all until issue #18. It repairs
	// installs that have been accumulating orphaned JPEGs since v0.1, not just
	// the ones deleted from here on.
	if s.pipeline != nil {
		go s.pipeline.RunReaper(ctx, s.cfg.Thumbs.SweepInterval)
	}
	if s.thumbRefresh != nil {
		go s.thumbRefresh.Run(ctx, 2)
	}
	go s.plainMarks.Run(ctx, 4)
	if s.replicaCron != nil {
		s.replicaCron.Start()
		_ = s.replicaCron.Reload(ctx)
	}
	// Every storage that replicates gets its initial copy: queued for a link
	// that never had one (the upgrade from a version whose replication never
	// ran copies what those storages hold, once), resumed for one under way.
	if s.replicaSvc != nil && s.qpool != nil {
		go func() {
			if err := s.replicaSvc.ResumeInitialCopies(ctx); err != nil {
				slog.Warn("replica: initial copies not resumed", slog.String("err", err.Error()))
			}
		}()
	}

	// ⚠⚠ Revocation for the protocols that authenticate ONCE and then stay open.
	// SFTP, FTPS and NFS check a credential at login and never again, so
	// deleting a token, disabling an account or suspending a tenant used to do
	// nothing at all to the session that credential had already opened — the
	// operator's action was true for the next login and false for the
	// connection in flight. This sweep re-checks every registered session and
	// cuts the ones that no longer resolve. Started unconditionally: the
	// registry is empty when no protocol listener is enabled, so the tick costs
	// a map read.
	if s.protocolAuth != nil {
		go s.protocolAuth.RunRevalidator(ctx, protocolauth.DefaultRevalidate)
	}

	// Retention crons ("Koru" v0.4). The trash purge loop existed as
	// trash.Service.RunDailyLoop but was never started anywhere — the
	// documented daily purge (docs/TRASH-VERSIONING.md) only ran via the
	// admin "empty" button. Wire it, plus the new version-retention loop
	// (versions.keep_n; 0 = disabled). Both tick daily, first tick one
	// interval after boot.
	if s.trash != nil {
		go s.trash.RunDailyLoop(ctx, 24*time.Hour)
	}
	if s.versions != nil {
		go s.versions.RunRetentionLoop(ctx, 24*time.Hour)
	}
	// The protection period: since when the journal is whole, and every hour
	// what is older than the period goes - lines of the journal, and versions
	// kept of files deleted on the storage itself (issue #666).
	if err := recovery.Begin(ctx, s.store); err != nil {
		slog.Warn("recovery: could not record since when file changes are written down", slog.String("err", err.Error()))
	}
	go history.Run(ctx, s.store, func(ctx context.Context) {
		if s.versions == nil {
			return
		}
		if n, err := s.versions.ExpireKept(ctx); err != nil {
			slog.Warn("versioning: kept versions whose time is over could not be deleted", slog.String("err", err.Error()))
		} else if n > 0 {
			slog.Info("versioning: deleted the kept versions whose time is over", slog.Int("versions", n))
		}
	})
	// The file check: off unless an administrator switched it on, asked about
	// once a minute (internal/filecheck).
	if s.fileCheck != nil {
		go s.fileCheck.Run(ctx)
	}
	// The notification digest's background pass: the windows that ended -
	// a stopped server's included - are told (internal/notify digest.go).
	if dg, ok := s.notify.(notify.Digests); ok {
		dg.StartDigests(ctx)
	}
	// Web Push's pass: the key made at the first start, what was written
	// while no server ran pushed, then each new row as it is told
	// (internal/notify push.go).
	if pp, ok := s.notify.(notify.Pushes); ok {
		pp.StartPush(ctx)
	}

	// SMTP config verification — run once on boot, then every 5 minutes. The
	// invite/share flow only sends mail while the last verification succeeded;
	// otherwise the UI shows the link / temp password on-screen.
	if s.mailer != nil {
		go func() {
			// Optimistically trust the last-known-good state so sends work
			// immediately after a deploy, before the (slower) re-verify below.
			s.mailer.PrimeFromStore(ctx)
			verify := func() {
				vctx, cancel := context.WithTimeout(ctx, 20*time.Second)
				defer cancel()
				if err := s.mailer.Verify(vctx); err != nil {
					slog.Debug("smtp verify", slog.String("result", err.Error()))
				} else {
					slog.Debug("smtp verify: ok")
				}
			}
			verify()
			t := time.NewTicker(5 * time.Minute)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					verify()
				}
			}
		}()
	}

	down := make(chan struct{})
	go func() {
		defer close(down)
		<-ctx.Done()
		s.shutdown()
	}()

	// Optional: thumbnail backfill on boot. Useful for instances that
	// already have nodes in the cache but were running on a binary
	// without the right dependencies — a one-shot run paints the
	// existing rows so the SFC GridView lights up immediately.
	//
	// Setting FILEX_THUMB_BACKFILL_ON_BOOT=once runs the backfill
	// exactly once per process start, in the background, AFTER the
	// HTTP server is listening (so the boot path stays fast). Default
	// off — operators must opt in.
	if mode := strings.ToLower(strings.TrimSpace(os.Getenv("FILEX_THUMB_BACKFILL_ON_BOOT"))); mode == "once" || mode == "true" || mode == "1" {
		go func() {
			defer func() {
				if rec := recover(); rec != nil {
					slog.Warn("thumb backfill (boot): panic recovered", slog.Any("recover", rec))
				}
			}()
			// Brief grace so the listener has registered.
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
			slog.Info("thumb backfill (boot): starting one-shot backfill")
			res, err := s.BackfillThumbs(ctx, BackfillOptions{})
			// ⚠ A refused storage is not an abort: every other storage was
			// processed, and saying "aborted" would hide that. The refusal
			// itself is already logged per storage by BackfillThumbs.
			if err != nil && !errors.Is(err, ErrNotIndexed) {
				slog.Warn("thumb backfill (boot): aborted", slog.String("err", err.Error()))
				return
			}
			slog.Info("thumb backfill (boot): done",
				slog.Int("processed", res.Processed),
				slog.Int("ok", res.OK),
				slog.Int("failed", res.Failed),
				slog.Int("skipped", res.Skipped),
			)
		}()
	}

	// Same rule as above for every protocol listener: the port failing to
	// bind is a complaint, not a reason to stop serving the web app.
	if s.sftp != nil {
		go serveListener(ctx, "sftp", s.sftp.ListenAndServe)
	}
	if s.ftps != nil {
		go serveListener(ctx, "ftps", s.ftps.ListenAndServe)
	}
	if s.nfs != nil {
		go serveListener(ctx, "nfs", s.nfs.ListenAndServe)
	}

	// Tenants' own domains are looked at again every few hours: one whose
	// CNAME stopped pointing at its tenant is suspended, one that points
	// again comes back (docs/TENANT-ADMIN.md).
	if s.cfg.MultiTenant && s.cfg.TenantDomain != "" && s.domains != nil {
		go s.domains.Run(ctx, domainCheckEvery)
	}
	if s.cfg.TLS.ACME() {
		s.serveOwnTLS(ctx)
	}

	slog.Info("filex listening", slog.String("addr", s.cfg.Listen))
	if err := s.srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	// ⚠⚠ ListenAndServe answers as soon as Shutdown is CALLED, and the process
	// ends with this return: without the wait nothing of the shutdown ran, no
	// job was put back in the queue and the database was never closed.
	<-down
	return nil
}

// Store exposes the DB store — used by the CLI subcommands (filex admin
// reset-password, etc.).
func (s *Server) Store() db.Store { return s.store }

// jsonDecode is a tiny wrapper to avoid importing encoding/json everywhere.
func jsonDecode(b []byte, out any) error {
	return json.Unmarshal(b, out)
}

// initWithBackoff retries init() through the given delay slots until it
// succeeds, ctx is cancelled, or every slot has been tried. A 0 first slot
// means "try once immediately, then wait before each retry".
func initWithBackoff(ctx context.Context, driver string, init func(context.Context) error, backoffs []time.Duration) error {
	var err error
	for i, delay := range backoffs {
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if err = init(ctx); err == nil {
			if i > 0 {
				slog.Info("driver init succeeded after retries",
					slog.String("driver", driver),
					slog.Int("attempts", i+1))
			}
			return nil
		}
		// An attempt that still has retries behind it is a warning; the
		// last one is the failure. Both name the driver, the error and the
		// count, because "driver init attempt failed" alone was the whole of
		// what the error tracker showed.
		attrs := []any{
			slog.String("driver", driver),
			slog.Int("attempt", i+1),
			slog.Int("of", len(backoffs)),
			slog.String("err", err.Error()),
		}
		if i+1 < len(backoffs) {
			slog.Warn("driver init attempt failed, will retry", attrs...)
		} else {
			slog.Error("driver init failed after all attempts", attrs...)
		}
	}
	return err
}

// serveListener runs one protocol listener and reports how it ended. A
// listener that returns while the server is shutting down ended because we
// closed it, and that is an INFO line, not an error — before this, every
// deploy logged "ftps: listener stopped" at ERROR and filed an issue with the
// error tracker. Only a listener that stops while the server is still meant
// to be running is a failure.
func serveListener(ctx context.Context, name string, serve func() error) {
	err := serve()
	slog.Log(ctx, listenerStopLevel(ctx, err), name+": listener stopped", listenerStopAttrs(ctx, err)...)
}

// listenerStopLevel decides how loud a listener's exit is: INFO when it
// returned cleanly or the server was shutting down, ERROR otherwise.
func listenerStopLevel(ctx context.Context, err error) slog.Level {
	if err == nil || ctx.Err() != nil {
		return slog.LevelInfo
	}
	return slog.LevelError
}

func listenerStopAttrs(ctx context.Context, err error) []any {
	attrs := []any{slog.String("reason", "shutdown")}
	if ctx.Err() == nil {
		attrs[0] = slog.String("reason", "unexpected")
	}
	if err != nil {
		attrs = append(attrs, slog.String("err", err.Error()))
	}
	return attrs
}

// quotaMetrics bridges the accounting store to the Prometheus exposition.
// It lives here rather than in internal/quotastore so that package keeps its
// dependencies at auth/db/model/quota and stays testable without a registry.
type quotaMetrics struct{}

// QuotaUsageDelta moves the process-wide usage gauge by the same delta the
// accounting store just wrote, and records the absolute movement so a stalled
// accounting path is visible even when adds and releases cancel out.
func (quotaMetrics) QuotaUsageDelta(_ int64, delta int64) {
	metrics.QuotaUsageBytes.Add(float64(delta))
	if delta > 0 {
		metrics.QuotaAccountedBytes.WithLabelValues("added").Add(float64(delta))
	} else {
		metrics.QuotaAccountedBytes.WithLabelValues("released").Add(float64(-delta))
	}
}

// osDriverFromEnv is what the log says when FILEX_AUTH_DRIVERS (or the config
// file's auth.drivers) names an operating-system provider. Those are switched
// on from the Identity providers page only, because that is where their setup
// is checked (a real sign-in with a test account) before they judge anybody's
// password; the environment has no such check, so the entry is refused, the
// boot goes on and every other provider in the list starts as usual.
const osDriverFromEnv = "windows/pam is switched on from Admin → Sign-in methods, where its setup is checked; it cannot be set from the environment"

// envAuthEntries builds the providers FILEX_AUTH_DRIVERS (or the config file)
// names, in order. An operating-system provider (windows, pam) is refused with
// osDriverFromEnv; a name nobody knows is logged and skipped. Only a `local`
// that cannot be built stops the boot.
func envAuthEntries(ctx context.Context, cfg config.Config, store db.Store, loginEmailToken string) ([]authsetup.Entry, error) {
	driversFrom := cfg.Auth.DriversFrom
	var envAuth []authsetup.Entry
	// 0.50: the OIDC providers that existed before keep trusting the
	// addresses they send (authsetup.UpgradeOIDCTrust, once, on a database
	// that had accounts) - before any provider is built from it.
	if store != nil {
		if err := authsetup.UpgradeOIDCTrust(ctx, store, slog.Default()); err != nil {
			slog.Warn("auth: the OIDC trust upgrade could not run; it is tried again at the next start", slog.Any("err", err))
		}
	}
	for _, name := range cfg.Auth.Drivers {
		if n := normalizeDriverName(name); authsetup.IsOS(n) {
			slog.Warn(osDriverFromEnv, slog.String("name", n), slog.String("from", driversFrom))
			continue
		}
		switch normalizeDriverName(name) {
		case "local":
			d, err := authsetup.Build(ctx, store, "local", nil)
			if err != nil {
				return nil, fmt.Errorf("auth init local: %w", err)
			}
			envAuth = append(envAuth, authsetup.NewEnvEntry("local", driversFrom, nil, d, nil, false))
		case "oidc":
			// FILEX_OIDC_TRUST_EMAIL, else the answer the upgrade to 0.50
			// took once (authsetup.EnvTrustEmail).
			trustEmail, trustByUpgrade := authsetup.EnvTrustEmail(ctx, store, cfg.Auth.OIDC.TrustEmail)
			oidcCfg := map[string]any{
				"issuer":        cfg.Auth.OIDC.Issuer,
				"client_id":     cfg.Auth.OIDC.ClientID,
				"client_secret": cfg.Auth.OIDC.ClientSecret,
				"redirect_url":  cfg.Auth.OIDC.RedirectURL,
				"role_claim":    cfg.Auth.OIDC.RoleClaim,
				"admin_group":   cfg.Auth.OIDC.AdminGroup,
				"trust_email":   trustEmail,
			}
			// FILEX_OIDC_EXTRA_SCOPES, read like the panel's Scopes box. Before
			// 0.60.2 the environment's provider could not ask for any scope
			// beyond openid, profile and email (GitHub #137).
			if extra := authsetup.ExtraScopes(cfg.Auth.OIDC.ExtraScopes); len(extra) > 0 {
				oidcCfg["scopes"] = extra
			}
			addFirstLogin(oidcCfg, cfg.Auth.OIDC.AutoCreate, cfg.Auth.OIDC.AllowedGroups)
			// OIDC discovery often fails transiently when filex and the IdP
			// boot together (compose restart, host reboot). One 502 used to
			// leave SSO offline until a manual `docker restart` — this loop
			// gives the IdP ~60s to come up before we give up.
			var d auth.Driver
			oidcErr := initWithBackoff(ctx, "oidc", func(c context.Context) error {
				var err error
				d, err = authsetup.Build(c, store, "oidc", oidcCfg)
				return err
			}, []time.Duration{0, 2 * time.Second, 5 * time.Second, 10 * time.Second, 15 * time.Second, 30 * time.Second})
			if oidcErr != nil {
				// The failure itself was just logged at ERROR by
				// initWithBackoff (driver, error, attempt count); this line
				// states the consequence and deliberately carries no `err`,
				// so the error tracker files one issue, not two.
				slog.Warn("oidc: SSO disabled until restart",
					slog.String("driver", "oidc"),
					slog.String("reason", oidcErr.Error()))
			}
			oe := authsetup.NewEnvEntry("oidc", driversFrom, oidcCfg, d, oidcErr, false)
			if trustByUpgrade {
				oe.SetByUpgrade = []string{authoidc.TrustEmailKey}
			}
			envAuth = append(envAuth, oe)
		case "ldap":
			ldapCfg := map[string]any{
				"url":           cfg.Auth.LDAP.URL,
				"bind_dn":       cfg.Auth.LDAP.BindDN,
				"bind_password": cfg.Auth.LDAP.BindPassword,
				"base_dn":       cfg.Auth.LDAP.BaseDN,
				"user_filter":   cfg.Auth.LDAP.UserFilter,
				"email_attr":    cfg.Auth.LDAP.EmailAttr,
				"start_tls":     cfg.Auth.LDAP.StartTLS,
				"ca_file":       cfg.Auth.LDAP.CAFile,
				// LDAP links, directory sync and the directory's e-mail
				// domains (docs/LDAP.md).
				"group_filter":         cfg.Auth.LDAP.GroupFilter,
				"group_base_dn":        cfg.Auth.LDAP.GroupBaseDN,
				"sync_interval":        cfg.Auth.LDAP.SyncInterval,
				"sync_filter":          cfg.Auth.LDAP.SyncFilter,
				"sync_disable_missing": cfg.Auth.LDAP.SyncDisableMissing,
				"sync_groups":          cfg.Auth.LDAP.SyncGroups,
				"sync_group_filter":    cfg.Auth.LDAP.SyncGroupFilter,
				"email_domains":        cfg.Auth.LDAP.EmailDomains,
				// Tenant homing for just-in-time accounts. Without these the
				// driver falls back to db.CreateUser's hard-coded `default`
				// provider, which is the confine-exempt supertenant.
				"multi_tenant": cfg.MultiTenant,
				"provider":     cfg.Auth.LDAP.Provider,
			}
			addFirstLogin(ldapCfg, cfg.Auth.LDAP.AutoCreate, cfg.Auth.LDAP.AllowedGroups)
			// memberOf when nothing names one, as on the Identity providers
			// page; "off" reads none (GitHub #160).
			ldapCfg["group_attr"] = authsetup.LDAPGroupAttr(cfg.Auth.LDAP.GroupAttr)
			if cfg.Auth.LDAP.ShowRefusalReason {
				ldapCfg["show_refusal_reason"] = true
			}
			if loginEmailToken != "" {
				ldapCfg["email_token"] = loginEmailToken
			}
			d, err := authsetup.Build(ctx, store, "ldap", ldapCfg)
			if err != nil {
				slog.Warn("ldap driver init failed", slog.String("err", err.Error()))
			}
			envAuth = append(envAuth, authsetup.NewEnvEntry("ldap", driversFrom, ldapCfg, d, err, cfg.Auth.LDAP.ProtocolLogin))
		case "proxy-header", "proxyheader", "header-proxy":
			phCfg := map[string]any{
				"header_user":     "X-Auth-User",
				"header_id":       cfg.Auth.Header.IDHeader,
				"header_email":    cfg.Auth.Header.EmailHeader,
				"header_roles":    cfg.Auth.Header.GroupHeader,
				"trusted_proxies": cfg.Auth.Header.TrustedIPs,
				"admin_role":      cfg.Auth.Header.AdminGroup,
				"multi_tenant":    cfg.MultiTenant,
				"provider":        cfg.Auth.Header.Provider,
			}
			addFirstLogin(phCfg, cfg.Auth.Header.AutoCreate, cfg.Auth.Header.AllowedGroups)
			d, err := authsetup.Build(ctx, store, "proxy-header", phCfg)
			if err != nil {
				slog.Warn("proxy-header driver init failed", slog.String("err", err.Error()))
			}
			envAuth = append(envAuth, authsetup.NewEnvEntry("proxy-header", driversFrom, phCfg, d, err, false))
		default:
			slog.Warn("unknown auth driver", slog.String("name", name))
		}
	}
	return envAuth, nil
}

// normalizeDriverName folds one FILEX_AUTH_DRIVERS entry to the spelling the
// loader switches on: lower case, trimmed, and `_` read as `-`.
//
// ⚠ The underscore rule is the whole point. `_` and `-` are the same separator
// to the person typing a driver name, and treating them as different made a
// DOCUMENTED driver impossible to enable: docs/CONFIGURATION.md,
// docs/ARCHITECTURE.md and the Helm chart all say `proxy_header`, while the
// switch only knew `proxy-header`. An install that followed the docs got one
// `slog.Warn("unknown auth driver")` line and no proxy-header driver at all —
// reverse-proxy SSO that reads as configured and silently is not.
func normalizeDriverName(name string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), "_", "-")
}

// tenancyFrom names, for the start log, what decided the multi-tenant mode:
// the variable, the config file, or the switch's setting.
func tenancyFrom(cfg config.Config) string {
	if cfg.MultiTenantFrom != "" {
		return cfg.MultiTenantFrom
	}
	return "setting " + tenancy.SettingKey
}

// queueDriverFor picks the persistent queue backend.
//
// ⚠ An unset driver follows the DATABASE rather than defaulting to "sqlite".
// The sqlite queue driver shares the application connection and sends
// SQLite-flavoured SQL down it, so on a PostgreSQL install the old default
// made every worker log `queue/sqlite: select: syntax error` on every poll
// while no queued job — content extraction, antivirus, replica retries — ever
// ran (issue #19). An explicit driver in the config or the environment always
// wins.
//
// ⚠ On MySQL the dedup index is a column only — MySQL has no partial indexes,
// see db/migrations/mysql/00031_ops_queue_dedup.sql — so coalescing rests on
// the guarded INSERT rather than on the constraint. That is a documented
// difference in the backstop, not in the mechanism.
func queueDriverFor(cfg config.Config) string {
	if cfg.Queue.Driver != "" {
		return cfg.Queue.Driver
	}
	switch cfg.DB.Driver {
	case "postgres":
		return "postgres"
	case "mysql":
		return "mysql"
	default:
		return "sqlite"
	}
}

// logThumbCapabilities says, once at boot, which kinds of file this
// installation can actually draw a preview for.
//
// ⚠ Why this is worth a line of log. Every rich generator shells out to
// another program, and `internal/capability` turns the generator off when the
// program is not on PATH. That is the right behaviour — a missing tool is a
// disabled feature, not a crash — but until now it happened in COMPLETE
// SILENCE, and the visible result is a grid of coloured rectangles with the
// extension printed on them. That looks like a design choice rather than a
// missing package, so nobody goes looking for the package.
//
// It matters because it is not a hypothetical configuration. filex ships
// three ways and two of them arrive with none of these tools:
//
//	docker/Dockerfile       ffmpeg, ghostscript, poppler, imagemagick - all in
//	docker/Dockerfile.slim  none, deliberately, and documented as such
//	the bare binary         whatever the operator's machine happens to have
//
// Every other subsystem that can be switched off by its surroundings already
// says so at boot — see the antivirus line a few screens up, which is the
// shape this follows.
//
// heic is the HEIC decode probe's answer (enginebin.HEIC): ImageMagick on
// PATH is not ImageMagick that decodes a phone photo (Ubuntu 24.04's libheif1
// leaves its HEVC decoder to a plugin apt does not install), and that case
// names the plugin, with ImageMagick's own words.
func logThumbCapabilities(c thumb.Capabilities, heic enginebin.HEICStatus) {
	missing := map[string]string{}
	if !c.Video {
		missing["video"] = "ffmpeg"
	}
	if !c.Audio {
		missing["audio"] = "ffmpeg"
	}
	if !c.PDF {
		missing["pdf"] = "ghostscript or poppler-utils (pdftoppm)"
	}
	if !c.HEIF {
		missing["heic/avif"] = "imagemagick (with libheif)"
	} else if !heic.Decodes {
		missing["heic"] = "libheif's HEVC decoder under imagemagick (libheif-plugin-libde265 on Debian/Ubuntu, " +
			"libheif-libde265 on Alpine), then a restart; the probe said: " + heic.Detail
	}
	// svg is not in this list: the built-in engine (thumb/svgwasm) draws SVGs
	// on every install, and rsvg-convert is only its fallback. Nor is office:
	// the OnlyOffice document server draws office documents, and whether it is
	// configured is said on a line of its own (logOfficeThumbs).
	if len(missing) == 0 {
		slog.Info("thumbs: every preview kind available (image, heic/avif, video, audio, pdf, svg)")
		return
	}
	kinds := make([]string, 0, len(missing))
	for k := range missing {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	needs := make([]string, 0, len(kinds))
	for _, k := range kinds {
		needs = append(needs, k+" needs "+missing[k])
	}
	// WARN, not INFO: the reader is looking at a folder of coloured tiles and
	// this is the sentence that explains it.
	slog.Warn("thumbs: some previews will fall back to a plain type tile; the tool that draws them is not installed",
		slog.String("unavailable", strings.Join(kinds, ",")),
		slog.String("install", strings.Join(needs, "; ")),
		slog.String("note", "the default docker image ships all of these; the slim image deliberately does not"))
}

// logOfficeThumbs names the engine office thumbnails come from: the
// OnlyOffice document server, and whether it is configured. Without it an
// office document shows its type icon, and the Thumbnail repair tab lists it
// as "no office engine" (no_tool:office); this line is where an operator who
// wonders why reads it first. LibreOffice is not asked: it left the image in
// 0.50.
func logOfficeThumbs(ctx context.Context, office *officeBackends) {
	if office.dsReady(ctx) {
		u := office.ds.LiveTarget(ctx).DocumentServerURL
		slog.Info("thumbs: office documents are drawn by OnlyOffice",
			slog.String("engine", "onlyoffice"), slog.String("document_server", u))
	}
	if office.runner != nil {
		if st := office.runner.Status(); st.State != officeengine.StateAbsent {
			slog.Info("thumbs: office documents are drawn by an app's office engine",
				slog.String("app", st.App), slog.String("version", st.Version), slog.String("state", string(st.State)))
			return
		}
	}
	if office.dsReady(ctx) {
		return
	}
	slog.Warn("thumbs: office documents get no thumbnail: no office engine runs here",
		slog.String("engine", "office"),
		slog.String("configure", "install the Office editor app (Apps), or connect ONLYOFFICE under Settings -> Office and previews (FILEX_ONLYOFFICE_URL and FILEX_ONLYOFFICE_JWT)"))
}

// logOfficeEditorOrigin says where the editor's api.js runs (task #92): in a
// frame on the frame origin (FILEX_ONLYOFFICE_FRAME_ORIGIN, normally the
// document server's own), else on the interface origin, else - with neither -
// in filex's own pages, with the signed-in person's session. The last is a
// warning because it is a choice the operator may not know they made; the
// ONLYOFFICE card in the admin panel says it too (editor_same_origin).
// Nothing when no document server is configured at boot.
func logOfficeEditorOrigin(ctx context.Context, oo *onlyoffice.Service, frameOrigin, appUIOrigin string) {
	if !oo.EnabledCtx(ctx) {
		return
	}
	switch {
	case frameOrigin != "":
		slog.Info("onlyoffice: the editor runs in a frame on its own origin; its proxy must send "+onlyoffice.FrameHostPrefix+" to filex",
			slog.String("origin", frameOrigin))
	case appUIOrigin != "":
		slog.Info("onlyoffice: the editor runs in a frame on the interface origin",
			slog.String("origin", appUIOrigin))
	default:
		slog.Warn("onlyoffice: the editor's script (api.js) runs in filex's own pages, with the signed-in person's session",
			slog.String("isolate", "set FILEX_ONLYOFFICE_FRAME_ORIGIN to the document server's origin and send "+onlyoffice.FrameHostPrefix+" there to filex"),
			slog.String("docs", "docs/ONLYOFFICE.md#the-editor-in-a-frame-of-its-own"))
	}
}

// withRecoveryLogin and withSessionAuthenticator live in internal/authsetup
// now, beside the one construction path that uses them; the names stay here
// for the tests that pin their behaviour.
var (
	withRecoveryLogin        = authsetup.WithRecoveryLogin
	withSessionAuthenticator = authsetup.WithSessionAuthenticator
)

// addFirstLogin puts the first-login rule's settings (auth.ProvisionFirstLogin)
// into an environment provider's configuration. An unset auto_create adds
// nothing, so the driver's own default (open an account) applies.
func addFirstLogin(m map[string]any, autoCreate *bool, allowedGroups string) {
	if autoCreate != nil {
		m["auto_create"] = *autoCreate
	}
	if allowedGroups != "" {
		m["allowed_groups"] = allowedGroups
	}
}
