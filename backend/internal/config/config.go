// Package config loads filex configuration from a YAML file with
// environment variable overrides (FILEX_*).
//
// Precedence (highest first):
//  1. Environment variables (FILEX_LISTEN, FILEX_DB_DRIVER, …)
//  2. config.yaml (path passed via --config or default ~/.filex/config.yaml)
//  3. Hard-coded defaults
//
// Some settings live in the DB (settings table) instead of config.yaml —
// e.g. instance branding, default thumbnail policy. Those are read by
// individual services via db.Store.GetSetting and are NOT modeled here.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/brf-tech/filex/backend/internal/basepath"
	"github.com/brf-tech/filex/backend/internal/clientip"
	"github.com/brf-tech/filex/backend/internal/returnto"
	"github.com/brf-tech/filex/backend/internal/secheaders"
)

// DefaultShutdownTimeout and MinShutdownTimeout: see Config.ShutdownTimeout.
const (
	DefaultShutdownTimeout = 8 * time.Second
	MinShutdownTimeout     = 2 * time.Second
)

// Config is the top-level runtime configuration object.
type Config struct {
	Listen string `yaml:"listen"`
	// ShutdownTimeout is how long a stopping server takes at most, the jobs
	// it finishes included (FILEX_SHUTDOWN_TIMEOUT; default 8s, under the 10
	// seconds Docker gives a container before it kills it).
	ShutdownTimeout time.Duration `yaml:"shutdown_timeout"`
	PublicURL       string        `yaml:"public_url"`
	// PublicURLSet reports whether the operator actually chose PublicURL,
	// rather than inheriting DefaultPublicURL.
	//
	// ⚠ It matters because the default is a GUESS and filex hands it out as
	// fact: the realtime ticket derives `ws_url` from it, so an instance on any
	// other port told every browser to connect to :5212, the connection was
	// refused, and the client fell back to 12-second polling with no error
	// raised anywhere. Not serialised -- it describes how the config was
	// loaded, not the deployment.
	PublicURLSet bool `yaml:"-"`
	// PublicURLFrom names who set PublicURL: PublicURLFromEnv
	// (FILEX_PUBLIC_URL), PublicURLFromConfig (`public_url` in config.yaml),
	// or "" when nobody did (PublicURLSet false). The address set this way
	// wins over the one stored on the admin panel (internal/publicaddr), and
	// the panel says which of the two pinned it. Not serialised.
	PublicURLFrom string `yaml:"-"`
	// BasePath is the path prefix filex is served under behind a reverse
	// proxy — "/filex" for https://example.com/filex/ — and "" at the root of
	// its own host, which is the default and behaves exactly as before the
	// setting existed. Set by FILEX_BASE_PATH (`base_path`), or, when that is
	// unset, taken from the path of PublicURL. Load validates it (see
	// internal/basepath.Normalize) and refuses to start on a bad value, and
	// guarantees PublicURL ends with it, so every link built from PublicURL
	// carries the prefix. docs/CONFIGURATION.md, docs/DEPLOYMENT.md.
	//
	// ⚠ The proxy passes the FULL path (`handle`, not `handle_path`): filex
	// takes the prefix off itself and 404s everything outside it.
	BasePath string `yaml:"base_path"`
	// BasePathFrom names where BasePath came from, for the startup log:
	// "FILEX_BASE_PATH", "base_path" (the config file), "FILEX_PUBLIC_URL",
	// or "" at the root. Not serialised, like PublicURLSet.
	BasePathFrom  string `yaml:"-"`
	DataDir       string `yaml:"data_dir"`
	DefaultLocale string `yaml:"default_locale"`
	// CookieDomain sets the Domain attribute on the filex_session cookie
	// (e.g. ".example.com" to share the session across subdomains). Empty =
	// host-only cookie, the historical behavior. Applied on both set and
	// clear so logout removes the same cookie it created.
	CookieDomain string `yaml:"cookie_domain"`
	// MultiTenant turns on native multi-tenancy (host-resolved provider =
	// tenant, per-provider storage confinement, scoped user directory). OFF by
	// default — a single-tenant install behaves exactly as before. See
	// docs/MULTI-TENANCY.md.
	//
	// Since 0.53 it is also a switch on Admin → Multi-tenant mode
	// (internal/tenancy): when neither FILEX_MULTI_TENANT nor the config
	// file's `multi_tenant` names it, the switch's saved setting decides at
	// start (server.New puts that answer here before anything reads it).
	MultiTenant bool `yaml:"multi_tenant"`
	// MultiTenantFrom names what pinned MultiTenant: "FILEX_MULTI_TENANT",
	// "file:<path>" (the config file's `multi_tenant`), or "" when neither
	// did and the panel's switch decides. A pinned value wins over the
	// switch, and the switch says so instead of offering a change. Not
	// serialised, like BasePathFrom.
	MultiTenantFrom string `yaml:"-"`
	// TenantDomain (FILEX_TENANT_DOMAIN) gives every tenant an address of
	// its own: `<realm>.<tenant domain>` (`acme.tenants.files.example`), the
	// name a tenant's own domain points its CNAME at (docs/TENANT-ADMIN.md).
	// It needs a wildcard DNS record of ADDRESS records (A/AAAA, not a CNAME)
	// for `*.<tenant domain>` pointing at the platform. Empty = no platform
	// subdomains, and no own domains.
	TenantDomain string `yaml:"tenant_domain"`
	// TLS is who issues the certificates of the tenants' addresses
	// (docs/TENANT-ADMIN.md, "TLS").
	TLS TLSConfig `yaml:"tls"`
	// PluginsDisabled (FILEX_PLUGINS_DISABLED=1) turns the storage-plugin
	// subsystem off: nothing under <data-dir>/plugins is launched, no remote
	// plugin is contacted, and the admin API answers 503.
	//
	// ⚠ DEMO MODE FLIPS THE DEFAULT: with FILEX_DEMO_MODE on, plugins are off
	// unless this variable explicitly says otherwise, because a demo hands an
	// admin account to strangers and installing a plugin runs a program on the
	// host. Set FILEX_PLUGINS_DISABLED=0 to override that deliberately.
	//
	// Otherwise ON by default,
	// because a plugin is only ever installed by an admin — but an operator
	// hardening a shared instance may not want the admin role to include
	// "run a program on the server". See docs/PLUGINS.md.
	PluginsDisabled bool `yaml:"plugins_disabled"`
	// PluginConformance (FILEX_PLUGIN_CONFORMANCE) is enforce | warn | off.
	//
	// enforce (default): a plugin that fails a probe of a capability IT
	// DECLARED is refused, and a storage cannot be saved on it. The reason a
	// half-working plugin must not be usable is that the user cannot tell
	// whose fault it is: they meet an upload button that fails and read it as
	// filex being broken. warn registers it anyway and keeps the report (for
	// somebody writing a plugin); off skips the probes.
	PluginConformance string `yaml:"plugin_conformance"`
	// PluginTrustedKeys (FILEX_PLUGIN_TRUSTED_KEYS, comma-separated) are
	// ed25519 public keys, hex or base64. Set ANY key and filex refuses a
	// plugin binary that is not signed by one of them.
	//
	// ⚠ The sha256 an install already records proves only that the file has
	// not changed since it arrived — never that it came from somebody you
	// trust. This is the setting that answers the second question, and until
	// it is set nothing is asked.
	PluginTrustedKeys []string `yaml:"plugin_trusted_keys"`
	// PluginMaxInFlight (FILEX_PLUGIN_MAX_INFLIGHT) bounds concurrent
	// operations per plugin. 0 keeps the default; a plugin at its ceiling
	// refuses new work rather than queueing it, which is what stops one slow
	// plugin from becoming one slow filex.
	PluginMaxInFlight int `yaml:"plugin_max_in_flight"`
	// PluginLoopbackSources (FILEX_PLUGIN_LOOPBACK_SOURCES=1) lets plugin
	// and app DOWNLOADS reach this machine (127.0.0.0/8, ::1): a storage
	// plugin from a URL, an app's manifest, module and interface bundle, the
	// update check. Every other private or local address stays refused.
	//
	// ⚠ Development and the end-to-end tests only (they serve plugin sources
	// from a loopback server). Off on a server, always: with it on, a
	// manifest that names a loopback address makes filex send GET requests to
	// its own neighbours on this machine.
	PluginLoopbackSources bool `yaml:"plugin_loopback_sources"`
	// AppStoreURLs (FILEX_APP_STORE_URLS, comma-separated origins) are the
	// app stores trusted by configuration, and AppStoreKeys
	// (FILEX_APP_STORE_KEYS, comma-separated, each `[index:|license:]<ed25519
	// hex or base64>`) the keys they sign install links and license answers
	// with (internal/appstore, docs/APP-PLUGINS.md → Trusted stores). A
	// configured store is never put to an administrator, and a key that is
	// not listed is refused. Set, the list is an allow list: no other store
	// is trusted, not even on first use. Unset, any other store is trusted
	// only by an administrator who compared its key fingerprints.
	AppStoreURLs []string `yaml:"app_store_urls"`
	AppStoreKeys []string `yaml:"app_store_keys"`
	// AppStoreURLsSet: FILEX_APP_STORE_URLS (or app_store_urls) was given
	// any value at all - also one that names no store (" , "): the allow
	// list is then in force and admits nothing it cannot parse.
	AppStoreURLsSet bool `yaml:"-"`
	// AppGitHubRawBase (FILEX_APP_GITHUB_RAW_BASE) is where a GitHub install
	// reads a repository's files: empty = https://raw.githubusercontent.com.
	// A mirror of it, or a test harness's fake GitHub; the download guard
	// applies to it as to every other address.
	AppGitHubRawBase string `yaml:"app_github_raw_base"`
	// AppPluginsDisabled (FILEX_APP_PLUGINS_DISABLED=1) turns the in-process
	// WebAssembly app-plugin runtime off (internal/wasmplugin): nothing under
	// <data-dir>/app-plugins is loaded, the user routes answer 404 and the
	// admin routes 503. Demo mode flips the default to ON for the same
	// reason storage plugins are off there: the demo's admin account is
	// public, and an installed plugin runs code — sandboxed, but still code
	// somebody else chose — for every visitor. Set the variable to 0 to
	// override that deliberately. See docs/APP-PLUGINS.md.
	AppPluginsDisabled bool `yaml:"app_plugins_disabled"`
	// AppPluginMaxInputMB / AppPluginMaxOutputMB / AppPluginMaxWasmMB cap,
	// per file, what a plugin job may read, what it may produce, and how big
	// an installed module may be (FILEX_APP_PLUGIN_MAX_INPUT_MB etc.). Zero
	// takes the defaults 256 / 512 / 64.
	AppPluginMaxInputMB  int `yaml:"app_plugin_max_input_mb"`
	AppPluginMaxOutputMB int `yaml:"app_plugin_max_output_mb"`
	AppPluginMaxWasmMB   int `yaml:"app_plugin_max_wasm_mb"`
	// AppPluginMaxUIMB caps an app's interface bundle, zipped
	// (FILEX_APP_PLUGIN_MAX_UI_MB, default 128) — the HTML/JS/CSS an app
	// brings for its own interface (docs/APP-PLUGINS-API.md → An app's own
	// interface).
	AppPluginMaxUIMB int `yaml:"app_plugin_max_ui_mb"`
	// AppDataDSN is a PostgreSQL database of the apps' OWN for their data
	// (FILEX_APP_DATA_DSN, internal/appdata): every replica of a filex reads
	// the same. Empty keeps each app's data in a file of its own under
	// <data-dir>/app-plugins/data - this node's alone. Never filex's own
	// database: naming it is refused.
	AppDataDSN string `yaml:"app_data_dsn"`
	// AppDataMaxMB caps one app's data (FILEX_APP_DATA_MAX_MB, default 256).
	AppDataMaxMB int `yaml:"app_data_max_mb"`
	// AppRoutePool is how many warm instances of one app answer its public
	// route at once (FILEX_APP_ROUTE_POOL, default half the CPUs, 1 to 16):
	// the most of the machine a flood of visits can take (routes.go).
	AppRoutePool int `yaml:"app_route_pool"`
	// OfficeEngineMaxMB caps the memory of every instance of the office
	// engine an app brings (FILEX_OFFICE_ENGINE_MAX_MB, default 2048, 512 to
	// 4096 - x2t's own maximum); the engine's process may hold about twice
	// that (internal/officeengine). Read when an engine process starts.
	OfficeEngineMaxMB int `yaml:"office_engine_max_mb"`
	// AppPluginUpdateCheck (FILEX_APP_PLUGIN_UPDATE_CHECK, default on) runs
	// the daily check that asks every installed app's source for a newer
	// version and installs the ones that ask for nothing new
	// (wasmplugin/updates.go). Off = no request leaves the server for it —
	// what an air-gapped install wants; an administrator can still press
	// "Check now". A demo never runs it.
	AppPluginUpdateCheck bool `yaml:"app_plugin_update_check"`
	// PluginRequestTTLDays (FILEX_PLUGIN_REQUEST_TTL_DAYS, default 14) is how
	// long a plugin install request an API key left waits for an
	// administrator before it expires (internal/pluginreq, docs/APP-PLUGINS.md
	// → Install requests).
	PluginRequestTTLDays int `yaml:"plugin_request_ttl_days"`
	// CoEdit is the relay apps edit a file together through (internal/coedit,
	// task #189, docs/CONFIGURATION.md → Editing together).
	CoEdit CoEditConfig `yaml:"coedit"`
	// Media is the apps' stream sessions (media:stream, task #385,
	// docs/CONFIGURATION.md → Streaming media).
	Media MediaConfig `yaml:"media"`
	// SecretKey (FILEX_SECRET_KEY) encrypts the secrets filex has to be able to
	// read back rather than merely compare — today the S3 access keys, because
	// SigV4 derives an HMAC chain from the secret and so cannot work off a
	// one-way hash. See internal/secretbox for what this does and does not buy.
	//
	// ⚠ Losing it makes every credential sealed under it unusable; they must be
	// re-issued. It is not a password to rotate casually — treat it like the
	// database, because losing one is as bad as losing the other.
	SecretKey string `yaml:"secret_key"`
	// TrustedProxies (FILEX_TRUSTED_PROXIES) lists the reverse proxies whose
	// X-Forwarded-For / X-Real-IP filex believes: addresses and CIDR networks,
	// comma or space separated, and the words `auto` (worked out from where
	// filex runs), `loopback`, `private` and `link-local` (each a class of
	// address as net/netip defines it); `none` trusts no proxy. Empty = `auto`:
	// loopback, plus - in a container on its own network - that network minus
	// its gateways. The `login.trusted_proxies` setting, when it holds a list,
	// wins over this. Load refuses a bad entry. See internal/clientip and
	// docs/CONFIGURATION.md.
	TrustedProxies   string        `yaml:"trusted_proxies"`
	Log              LogConfig     `yaml:"log"`
	DB               DBConfig      `yaml:"db"`
	Auth             AuthConfig    `yaml:"auth"`
	ExternalServices ExtServices   `yaml:"external_services"`
	Sync             SyncConfig    `yaml:"sync"`
	Thumbs           ThumbsConfig  `yaml:"thumbs"`
	Search           SearchConfig  `yaml:"search"`
	CORS             CORSConfig    `yaml:"cors"`
	Queue            QueueConfig   `yaml:"queue"`
	Ops              OpsConfig     `yaml:"ops"`
	StorageTLS       DriverTLS     `yaml:"storage_tls"`
	Notify           NotifyConfig  `yaml:"notify"`
	Demo             DemoConfig    `yaml:"demo"`
	Sentry           SentryConfig  `yaml:"sentry"`
	Seed             SeedConfig    `yaml:"seed"`
	DAV              DAVConfig     `yaml:"dav"`
	S3               S3Config      `yaml:"s3"`
	SFTP             SFTPConfig    `yaml:"sftp"`
	FTPS             FTPSConfig    `yaml:"ftps"`
	NFS              NFSConfig     `yaml:"nfs"`
	Update           UpdateConfig  `yaml:"update"`
	Upload           UploadConfig  `yaml:"upload"`
	Cache            CacheConfig   `yaml:"cache"`
	Archive          ArchiveConfig `yaml:"archive"`
	// FrameAncestors names the pages, besides filex itself, that may show
	// filex's own pages inside a frame (a home dashboard such as Homarr or
	// Organizr): FILEX_FRAME_ANCESTORS / `frame_ancestors`, origins such as
	// https://home.example.com or https://*.example.com, or * for any page.
	// Empty (the default) means filex only. Load validates it and refuses to
	// start on a value that is not an origin. internal/secheaders,
	// docs/CONFIGURATION.md.
	FrameAncestors []string `yaml:"frame_ancestors"`
	// AppUIOrigin serves apps' own interfaces from an origin of their own
	// (FILEX_APP_UI_ORIGIN / `app_ui_origin`, e.g.
	// https://apps.files-usercontent.example): the reverse proxy sends that
	// host to filex too, filex answers ONLY the interface route there and
	// refuses the interface route on every other host. Empty (the default)
	// serves them from filex's own origin, opaque by sandbox. An origin: a
	// scheme and a host, no path — Load refuses anything else, and the
	// public URL's own origin. docs/APP-PLUGINS.md → An origin of their own.
	AppUIOrigin string `yaml:"app_ui_origin"`
	/* kimlik:e3 cloud */
	Cloud CloudConfig `yaml:"cloud"`
	// Import is "bring my files from another cloud" (docs/IMPORT-NEXTCLOUD.md).
	Import ImportConfig `yaml:"import"`
	// Rules is "what happens to files by itself" (docs/RULES.md).
	Rules RulesConfig `yaml:"rules"`
	// Explorer is the server's defaults for the file list.
	Explorer ExplorerConfig `yaml:"explorer"`
	// VersionsOnOverwrite installs the pre-write versioning guard. Default on.
	// FILEX_VERSIONS_ON_OVERWRITE=0 turns it off -- the escape hatch for a
	// deployment where a broken or full object store would otherwise refuse
	// writes -- and =1 turns it back on, including over a config.yaml that set
	// versions_on_overwrite: false (env wins; see applyEnv).
	// NOTE: versions.keep_n=0 does NOT do this (0 means "unlimited"; the
	// snapshot path falls back to DefaultRetention).
	VersionsOnOverwrite bool `yaml:"versions_on_overwrite"`
	// VersionsFailOpen lets a snapshot failure fall through to the write
	// instead of refusing it. Default false -- Service.Snapshot's own contract
	// is that a caller must NOT proceed past a failed snapshot. It exists
	// because the fail-closed default has a sharp edge: if the object store
	// fills up, snapshots start failing and EVERY overwrite on the instance is
	// refused (desktop sync, WebDAV, OnlyOffice saves, the browser) and the
	// only other lever is an env var plus a restart.
	VersionsFailOpen bool `yaml:"versions_fail_open"`
	// E2EVault (FILEX_E2E_VAULT / `e2e_vault`, default OFF) turns on the
	// third encryption level, the vault (docs/E2E-VAULT-FORMAT.md): the API
	// under /api/files/e2e/vault, `e2e_vault: true` in the capabilities, and
	// writegate's rule that only that API writes inside a vault folder. Off,
	// the routes answer 404 VAULT_DISABLED and no client offers the level.
	// It stays off until the level works end to end in every client.
	E2EVault bool `yaml:"e2e_vault"`
	// FileLocks (FILEX_FILE_LOCKS / `file_locks`, default ON) lets a mounted
	// drive take a lock on a document it opens for editing, and shows in the
	// explorer who has one open (docs/API.md -> File locks). Off, the routes
	// answer 501 and a drive opens files without asking; WebDAV keeps its own
	// locks, which are part of that protocol.
	FileLocks bool `yaml:"file_locks"`
	// FileLocksPerUser (FILEX_FILE_LOCKS_PER_USER / `file_locks_per_user`) is
	// how many files one account may hold locked at a time, WebDAV included.
	FileLocksPerUser int `yaml:"file_locks_per_user"`
	// FileLocksReleaseSeconds (FILEX_FILE_LOCKS_RELEASE_SECONDS /
	// `file_locks_release_seconds`) is how long a mounted drive keeps the lock
	// after the last program closed the document.
	FileLocksReleaseSeconds int `yaml:"file_locks_release_seconds"`
}

// ArchiveConfig contains only operator-owned process settings. User-facing
// policy (enabled formats and resource limits) lives in the settings table so
// the Archives admin page can change it live. Binary paths remain here because
// allowing an HTTP caller to choose a program for filex to execute is remote
// command execution by design.
type ArchiveConfig struct {
	SevenZipBin string `yaml:"sevenzip_bin"`
	WorkDir     string `yaml:"work_dir"`
}

// CacheConfig — the local copy filex prepares for a big file that lives on a
// slow backend (internal/filecache). See docs/CONFIGURATION.md.
type CacheConfig struct {
	// Dir is where prepared copies live. Defaults to <data_dir>/cache.
	Dir string `yaml:"dir"`
	// MinSize is the smallest file worth preparing (FILEX_CACHE_MIN_SIZE,
	// default 64 MiB). Below it the preparation costs more than the transfer
	// it saves.
	MinSize int64 `yaml:"min_size"`
	// MaxBytes is the GLOBAL ceiling on the cache directory
	// (FILEX_CACHE_MAX_BYTES, default 20 GiB), enforced with LRU eviction. It
	// is never unlimited: a per-file cache with no global cap is a disk
	// incident, and this project has had one (29 GB of leaked multipart temp
	// files, v0.13.4).
	MaxBytes int64 `yaml:"max_bytes"`
	// SlowBytesPerSec is the measured throughput below which a storage counts
	// as slow (FILEX_CACHE_SLOW_BPS, default 10 MiB/s).
	SlowBytesPerSec int64 `yaml:"slow_bytes_per_sec"`
	// Disabled turns the whole thing off (FILEX_CACHE=0). With no slow
	// storage configured it never does anything anyway.
	Disabled bool `yaml:"disabled"`

	// ShareZipWarmMaxBytes is the largest folder (sum of file sizes) the
	// folder-share ZIP warmer pre-builds (FILEX_SHAREZIP_WARM_MAX_BYTES,
	// default 2 GiB; 0 = no ceiling). Bigger folders are still zipped — on
	// demand, when a visitor clicks download — they are just not built
	// speculatively. See docs/SHARING.md.
	ShareZipWarmMaxBytes int64 `yaml:"sharezip_warm_max_bytes"`
	// ShareZipMaxAge is how long a cached folder-share ZIP may sit on disk
	// before the sweeper removes it even though its share is still live
	// (FILEX_SHAREZIP_MAX_AGE, default 7d; 0 = keep for the share's life).
	// Accepts Go durations plus a `d` suffix ("7d", "36h").
	ShareZipMaxAge time.Duration `yaml:"sharezip_max_age"`
}

// UploadConfig — staged (resumable, driver-agnostic) uploads. See
// docs/UPLOADS.md.
type UploadConfig struct {
	// StagingDir is where in-flight upload parts live. Defaults to
	// <data_dir>/uploads. Must be on a filesystem with room for the largest
	// upload you expect — the whole object passes through it.
	StagingDir string `yaml:"staging_dir"`
	// ChunkSize is the part size handed to clients that do not ask for one.
	// Clients may request a different size; the server's answer is binding.
	ChunkSize int64 `yaml:"chunk_size"`
	// StagingTTL is how long a staging directory may sit with no activity
	// before the sweeper removes it. FILEX_UPLOAD_STAGING_TTL.
	StagingTTL time.Duration `yaml:"staging_ttl"`
	// SweepInterval is how often the sweeper runs.
	SweepInterval time.Duration `yaml:"sweep_interval"`
}

// UpdateConfig — release awareness and (where the install owns its binary)
// self-upgrade. See docs/UPDATES.md.
//
// The default is "check and tell me, change nothing": Enabled=true with
// Policy="manual". Nothing moves on its own until the operator opts in with
// AUTO_UPGRADE=true (= policy "patch"). Checking can be turned off entirely
// with FILEX_UPDATE_CHECK=0, which stops all outbound requests.
type UpdateConfig struct {
	// Enabled controls the periodic check. False = no outbound request at all.
	Enabled bool `yaml:"enabled"`
	// Policy: off | manual | patch | minor. Which part of x.y.z may be applied
	// without asking. "patch" is what AUTO_UPGRADE=true selects.
	Policy string `yaml:"policy"`
	// Channel selects the manifest flavor ("stable").
	Channel string `yaml:"channel"`
	// ManifestURL overrides the default release index (mirrors, forks,
	// air-gapped installs that publish their own).
	ManifestURL string `yaml:"manifest_url"`
	// Window is a daily maintenance window for automatic upgrades,
	// "03:00-05:00" in the server's local time. Empty = any time.
	Window string `yaml:"window"`
	// Interval between checks. Zero → 24h; anything under an hour is raised to
	// an hour (a self-hosted install has no reason to poll harder).
	Interval time.Duration `yaml:"interval"`
	// KeepBackups is how many copies of the binary a self-upgrade leaves beside
	// it (filex.bak-<version>), the newest first; older ones are deleted after
	// an upgrade that succeeded, and the one it made always stays. 0 = all.
	KeepBackups int `yaml:"keep_backups"`
}

// CloudConfig — self-serve cloud/SaaS PREPARATION (v0.7 "Kimlik" E3, see
// docs/CLOUD.md). Master-gated by Enabled (FILEX_CLOUD): while it is false —
// the default — nothing in the cloud package is constructed, no /api/cloud
// route registers, capabilities carry no cloud field and the migration-00021
// columns stay untouched. This is a skeleton for a FUTURE hosted offering,
// not a live service.
type CloudConfig struct {
	// Enabled is the master flag (FILEX_CLOUD=1). Default false.
	Enabled bool `yaml:"enabled"`
	// PlansJSON is the config-driven plan catalog (FILEX_CLOUD_PLANS), a JSON
	// array of {id,name,price_monthly,stripe_price_id,limits:{storage_bytes,
	// max_users}}. Empty → a single built-in "free" skeleton plan.
	PlansJSON string `yaml:"plans"`
	// StripeSecret is the Stripe API secret key (STRIPE_SECRET /
	// FILEX_STRIPE_SECRET). Empty → billing endpoints answer 503
	// "not configured".
	StripeSecret string `yaml:"stripe_secret"`
	// StripeWebhookSecret is the webhook endpoint's signing secret (whsec_…,
	// STRIPE_WEBHOOK_SECRET / FILEX_STRIPE_WEBHOOK_SECRET). A plan changes only
	// on an event signed with it; empty → the webhook answers 503.
	StripeWebhookSecret string `yaml:"stripe_webhook_secret"`
	// BaseHost, when set (FILEX_CLOUD_BASE_HOST, e.g. "filex.cloud"), derives
	// each signed-up tenant's host as <slug>.<BaseHost>. Empty → the tenant is
	// provisioned without a host (operator assigns one later).
	BaseHost string `yaml:"base_host"`
}

// DAVConfig — the WebDAV server surface at /dav (v0.3 "Bağlan" (Connect)). ON by
// default; FILEX_DAV=0 is the kill switch (the handler then answers 404).
type DAVConfig struct {
	Enabled bool `yaml:"enabled"`
}

// S3Config controls the S3-compatible endpoint (internal/s3api).
type S3Config struct {
	// Enabled — FILEX_S3 kill switch. ON by default like /dav: the endpoint
	// refuses every unsigned request anyway, and an access key has to be
	// minted before anything can reach it.
	Enabled bool `yaml:"enabled"`
	// Domain enables virtual-hosted-style addressing (bucket.s3.example.com).
	// Empty leaves path-style only, which is what restic and the older SDKs
	// use — so an install without a wildcard DNS record still works, it just
	// needs `path_style` in the client config.
	//
	// ⚠ Setting it requires a wildcard A record AND a wildcard certificate for
	// *.<domain>; without both, current SDKs (which default to virtual-hosted)
	// fail at TLS rather than with anything that names the cause.
	Domain string `yaml:"domain"`
}

// SFTPConfig controls the SFTP endpoint (internal/sftpsrv).
type SFTPConfig struct {
	// Enabled — FILEX_SFTP. OFF by default, unlike /dav and S3: this surface
	// opens a TCP port of its own, and a port nobody asked for is not something
	// to switch on for them.
	Enabled bool `yaml:"enabled"`
	// Addr is the listen address. 2022 by convention — sftpgo and
	// `rclone serve sftp` both use it, while 2222 means "SSH in a container".
	Addr string `yaml:"addr"`
	// HostKeyDir holds the server's host keys.
	//
	// ⚠ It must survive a rebuild. Regenerating host keys gives every user
	// REMOTE HOST IDENTIFICATION HAS CHANGED — indistinguishable from an attack,
	// and usually "fixed" by deleting the known_hosts line, which trains people
	// to ignore the one warning that matters. Empty puts them in the data dir.
	HostKeyDir string `yaml:"host_key_dir"`
	// Banner is shown before authentication. Empty sends none.
	Banner string `yaml:"banner"`
	// MaxSpool caps one upload's spool file. 0 uses the package default.
	MaxSpool int64 `yaml:"max_spool"`
}

// FTPSConfig controls the FTPS endpoint (internal/ftpsrv).
//
// ⚠⚠ Plain FTP sends the password in the clear and the file after it. It is off
// unless an operator says otherwise (AllowPlain), which is the owner's call of
// 2026-11-06: the scanner that cannot do TLS is real, the decision is the
// operator's, and the switch says what it costs.
type FTPSConfig struct {
	// Enabled — FILEX_FTPS. OFF by default: this one opens a control port AND
	// a range of data ports.
	Enabled bool `yaml:"enabled"`
	// Addr is the control channel (2121 by convention; 21 needs root).
	Addr string `yaml:"addr"`
	// PublicHost is what passive-mode replies advertise.
	//
	// ⚠⚠ The setting FTP deployments get wrong, and it fails as a HANG rather
	// than an error: the server answers PASV with an address the client cannot
	// route to and the client waits until it times out. Behind NAT or in Docker
	// it must be the address the CLIENT would use.
	PublicHost string `yaml:"public_host"`
	// PassivePortMin/Max bound the data ports. They must be open in the
	// firewall and, under Docker, published one-for-one — a range open on the
	// server and closed at the edge is the same hang.
	PassivePortMin int `yaml:"passive_port_min"`
	PassivePortMax int `yaml:"passive_port_max"`
	// CertFile/KeyFile are the TLS material. Empty generates a self-signed pair
	// into the data dir — encrypted but unverified, and the guide says so.
	CertFile string `yaml:"cert_file"`
	KeyFile  string `yaml:"key_file"`
	// Banner is the greeting line.
	Banner string `yaml:"banner"`
	// IdleTimeout in seconds; 0 uses the package default.
	IdleTimeout int `yaml:"idle_timeout"`
	// AllowPlain lets a client connect without TLS (FILEX_FTPS_ALLOW_PLAIN,
	// default false). A seed: the stored setting ftps.allow_plain is what is in
	// force (internal/instancesettings). A client that does use TLS stays held
	// to it on both channels (ftpsrv.requirement).
	AllowPlain bool `yaml:"allow_plain"`
}

// NFSConfig controls the NFSv3 endpoint (internal/nfssrv).
//
// ⚠⚠ NFSv3 is unencrypted and unauthenticated on the wire. filex binds identity
// to the EXPORT PATH (32 bytes of entropy, see model.NFSExport) rather than
// trusting the uid a client asserts — but the traffic itself is still readable
// by anything on the path. This is the NAS-on-the-LAN protocol; `filex mount`
// (FUSE over HTTPS) is the answer for anything off-LAN.
type NFSConfig struct {
	// Enabled — FILEX_NFS. OFF by default, and more emphatically than the
	// others: switching it on is a decision about the network it sits on.
	Enabled bool `yaml:"enabled"`
	// Addr is the listen address. 2049 is the registered port and what clients
	// assume; anything else needs `-o port=` on every mount.
	Addr string `yaml:"addr"`
}

// SeedConfig holds one-time bootstrap values applied to the DB on first boot,
// only when the target record is ABSENT (operator UI edits are never
// clobbered). It lets a fresh `helm install` / `docker compose up` come up
// fully configured from env alone — admin user, SMTP, branding, trash policy
// and an initial storage — with zero admin-UI clicks. Consumed by
// internal/server/seed.go. (Auth/OIDC is env-authoritative already via
// AuthConfig, so it is not duplicated here.)
type SeedConfig struct {
	AdminEmail    string `yaml:"admin_email"`
	AdminPassword string `yaml:"admin_password"`
	// SiteName seeds the Display name (`branding.name`, FILEX_SITE_NAME):
	// the one name of the instance, on its pages and in its mails.
	SiteName  string `yaml:"site_name"`
	TrashDays string `yaml:"trash_retention_days"`
	// ShareMaxTTLDays seeds the `share.max_ttl_days` setting — the longest
	// life a NEW share link may be given (FILEX_SHARE_MAX_TTL, e.g. "7" or
	// "30d"; "0" = unlimited). Like the other seeds it only applies when the
	// setting has never been written; after that the admin UI owns it.
	ShareMaxTTLDays string      `yaml:"share_max_ttl_days"`
	SMTP            SeedSMTP    `yaml:"smtp"`
	Storage         SeedStorage `yaml:"storage"`
}

// SeedSMTP mirrors the mailer's smtp.* settings keys.
type SeedSMTP struct {
	Host     string `yaml:"host"`
	Port     string `yaml:"port"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	From     string `yaml:"from"`
	TLS      string `yaml:"tls"` // starttls | tls | none
}

// Configured reports whether enough SMTP fields are set to seed a row.
func (s SeedSMTP) Configured() bool { return s.Host != "" && s.Port != "" && s.From != "" }

// SeedStorage describes an initial storage row to create when no storage
// exists yet. Driver "" (default) seeds nothing.
//
// For local + s3 the ergonomic fields below are enough. To seed ANY other
// driver (sftp, webdav, ftp) — i.e. connect an EXISTING external storage — set
// Driver plus Config to the driver's raw config JSON; it is used verbatim.
type SeedStorage struct {
	Driver    string `yaml:"driver"` // local | s3 | sftp | webdav | ftp | "" (none)
	Name      string `yaml:"name"`
	MountPath string `yaml:"mount_path"`
	// Config is a raw JSON object used verbatim as the storage's driver config.
	// Set it for sftp/webdav/ftp (or advanced s3); overrides the fields below.
	Config string `yaml:"config"`
	Path   string `yaml:"path"` // local driver on-disk root
	// s3 driver:
	Bucket    string `yaml:"bucket"`
	Prefix    string `yaml:"prefix"`
	Endpoint  string `yaml:"endpoint"`
	Region    string `yaml:"region"`
	AccessKey string `yaml:"access_key"`
	SecretKey string `yaml:"secret_key"`
	PathStyle bool   `yaml:"path_style"`
	// RBACEnabled is the seeded storage's per-item access control
	// (FILEX_DEFAULT_STORAGE_RBAC_ENABLED). nil = not said: the default of
	// every new storage, model.RBACEnabledFor (on since 0.63, task #381) -
	// administrators see the storage, everybody else what is given to them.
	RBACEnabled *bool `yaml:"rbac_enabled"`
}

// SentryConfig — optional Sentry-wire error reporting (self-hosted GlitchTip at
// errors.example.com). An empty DSN disables it entirely (default build reports
// nothing). Environment tags events (e.g. production / demo) so one project can
// serve multiple deployments.
type SentryConfig struct {
	DSN         string `yaml:"dsn"`
	Environment string `yaml:"environment"`
}

// DemoConfig — public-demo affordances. When Mode=true the login page
// renders an "Open the demo" CTA that auto-submits the supplied
// credentials, plus a feature-tour card above the form.
type DemoConfig struct {
	// Mode flips the UI into the demo presentation. Backend itself
	// stays a normal install — auth still happens against the local
	// driver, the demo creds are just a regular user.
	Mode bool `yaml:"mode"`
	// User + Pass are the credentials the "Open the demo" CTA submits.
	// Defaults: demo@demo.com / demo (operators must keep DB in sync).
	User string `yaml:"user"`
	Pass string `yaml:"pass"`
}

// NotifyConfig — webhook + in-app channel configuration. Both are
// optional; leaving WebhookURL empty disables outbound delivery while
// the in-app bell continues to record events.
type NotifyConfig struct {
	// Enabled toggles the entire subsystem. When false the API returns
	// 503 from /api/notifications/... and Service.Send is a no-op.
	Enabled bool `yaml:"enabled"`
	// WebhookURL receives a generic JSON POST per event.
	WebhookURL string `yaml:"webhook_url"`
	// WebhookToken — optional Authorization: Bearer <token>.
	WebhookToken string `yaml:"webhook_token"`
	// WebhookLang (FILEX_WEBHOOK_LANG) is the language the legacy webhook's
	// title and body are said in; "" is the instance's (FILEX_DEFAULT_LOCALE).
	WebhookLang string `yaml:"webhook_lang"`
	// Push is Web Push (task #191): what a person's bell tells them reaches
	// their phone and browsers while filex is closed (docs/NOTIFICATIONS.md →
	// Web Push).
	Push PushConfig `yaml:"push"`
}

// DefaultAPNsRelay is the relay the published iPhone and iPad app is served
// by: Apple takes a push for an app only from the holder of the app's key.
const DefaultAPNsRelay = "https://push.filex.sh"

// PushConfig - Web Push. ⚠ It needs FILEX_SECRET_KEY: the VAPID private key
// is made at the first start and stored sealed with it, never in the clear;
// without the key push stays off and the settings pane says so.
type PushConfig struct {
	// Enabled (FILEX_PUSH_ENABLED, default true).
	Enabled bool `yaml:"enabled"`
	// Subject (FILEX_PUSH_SUBJECT) is the contact a push service may write to
	// about this server: `mailto:ops@example.com` or an https address. Empty:
	// FILEX_PUBLIC_URL when it is https, else a mailto: at its host.
	Subject string `yaml:"subject"`
	// Hosts (FILEX_PUSH_HOSTS) are push services accepted besides the
	// browsers' own (Chrome, Firefox, Safari, Edge), comma separated; `*`
	// accepts any https host that is a name, not an address.
	Hosts string `yaml:"hosts"`
	// APNsRelay (FILEX_APNS_RELAY_URL) is the relay that hands pushes to
	// Apple for the iPhone and iPad app: it holds the app's APNs key, and
	// sees a device token and ciphertext. Empty: no push to that app.
	APNsRelay string `yaml:"apns_relay"`
}

// QueueConfig — persistent op queue. Driver "sqlite" (default) shares
// the application DB; "postgres" / "redis" can be wired for production
// or HA setups (see internal/queue/drivers/{postgres,redis}).
type QueueConfig struct {
	// Driver selects the queue backend: sqlite | postgres | redis.
	// Empty follows the DATABASE driver (sqlite→sqlite, postgres→postgres);
	// on MySQL there is no shared-database driver, so empty means "no
	// persistent queue" until an operator configures redis.
	Driver string `yaml:"driver"`
	// DSN is the connection string for postgres ("postgres://...") or
	// redis ("redis://..."). For sqlite the application DB handle is
	// shared automatically and DSN is ignored.
	DSN string `yaml:"dsn"`
	// Workers controls Pool size. <=0 → 4.
	Workers int `yaml:"workers"`
	// Enabled lets operators turn the persistent queue off entirely
	// (the legacy ops.Service still handles copy/move/delete in that
	// case). Default: true.
	Enabled bool `yaml:"enabled"`
}

// DriverTLS — what is left of the one certificate switch 0.58.2 had for every
// storage. A connection has its own now (`insecure_skip_tls_verify`,
// internal/storage/tlsverify.go).
type DriverTLS struct {
	// SkipVerify is a one-time seed. FILEX_STORAGE_TLS_SKIP_VERIFY, default
	// false. On the first start of a version with the switch per connection it
	// writes the switch on to every storage and replication target that has
	// one, and it is not read again (server/storage_tls_seed.go). After that
	// start this field says only whether it was this one.
	SkipVerify bool `yaml:"skip_verify"`
}

// OpsConfig — the copy/move/delete queue (internal/ops).
type OpsConfig struct {
	// DeleteWorkers is how many items of ONE delete job are put in the trash
	// at the same time. FILEX_OPS_DELETE_WORKERS, default 4; anything below 1
	// means the default.
	//
	// Jobs still run one after another, in the order they were queued — only
	// the items inside a delete job overlap. On an object store every trashed
	// file is several round trips, so a large delete is almost all waiting,
	// and one item at a time made a delete of tens of thousands of files run
	// for hours while every other queued job waited behind it.
	DeleteWorkers int `yaml:"delete_workers"`
}

// LogConfig — slog level + format.
type LogConfig struct {
	Level  string `yaml:"level"`  // debug, info, warn, error
	Format string `yaml:"format"` // text, json
}

// DBConfig — driver and DSN.
type DBConfig struct {
	Driver string `yaml:"driver"`
	DSN    string `yaml:"dsn"`
	// Password is the database password apart from the DSN
	// (FILEX_DB_PASSWORD, task #425): Load writes it into DSN the way the
	// driver reads it back, so it may hold any character. When the DSN names
	// a password too, this one wins (applyDBPassword).
	Password string `yaml:"password"`
	// Wait is how long `filex serve` waits at start for a Postgres or MySQL
	// server that does not accept connections yet - still starting, not
	// listening yet, its name not in DNS yet (FILEX_DB_WAIT, default
	// DefaultDBWait; 0 = do not wait). A wrong password or a database that
	// does not exist is never waited for (db.WaitReady). SQLite does not wait.
	// In YAML a Go duration with its unit (`45s`): a bare 0 is refused.
	Wait time.Duration `yaml:"wait"`
}

// DefaultDBWait is DBConfig.Wait when nothing sets it: long enough for a
// Postgres or MySQL container's first start (it creates the database, then
// restarts) on a slow disk, short enough that a database that is really not
// coming is reported within a couple of minutes.
const DefaultDBWait = 2 * time.Minute

// AuthConfig — enabled drivers and per-driver options.
type AuthConfig struct {
	Drivers []string `yaml:"drivers"`
	// DriversFrom says where Drivers came from: "FILEX_AUTH_DRIVERS",
	// "file:<path>" or "default". The Identity providers page shows it, in
	// the reader's words (authsetup.FromWords), beside every provider the
	// environment defines, so an operator knows where to change one the page
	// cannot (Load sets it).
	DriversFrom string `yaml:"-"`
	// RecoveryLogin keeps password sign-in open for the bootstrap
	// administrator — and nobody else — when no `local` driver is enabled, so
	// an SSO-only installation whose identity provider is down can still be
	// reached by the person who has to fix it (local.RecoveryLogin). ON by
	// default; FILEX_AUTH_RECOVERY_LOGIN=false turns it off.
	RecoveryLogin bool `yaml:"recovery_login"`
	// LoginEmailToken is what follows the `@` of an account a provider knows only
	// by a login name (`alex` → `alex@local`): FILEX_OS_LOGIN_EMAIL_TOKEN,
	// default "local". ⚠ Chosen at installation and never changed afterwards —
	// it is part of every such account's e-mail address, so a later change makes
	// `alex@evim` a second account beside `alex@local`. Environment only: no
	// page or API edits it (identity.EmailToken).
	LoginEmailToken string `yaml:"login_email_token"`
	// ReturnOrigins are the trusted return addresses (FILEX_AUTH_RETURN_ORIGINS,
	// `auth.return_origins`; internal/returnto): the origins outside filex a
	// sign-in may send the browser back to - an SSO start's `return_to`, and
	// an app connection's `redirect_uri`. Empty: no SSO start returns
	// anywhere but filex, and an app may connect back to any https address.
	// Only the first value: the stored setting (Admin > Identity providers)
	// wins from then on (internal/instancesettings).
	ReturnOrigins []string `yaml:"return_origins"`
	// Registration, NewAccountRole and NewAccountQuota are the first values
	// of Admin → Settings → New accounts (task #400, GitHub #152): open
	// registration on the sign-in page, the role every account filex opens
	// by itself starts with, and the storage quota every new account starts
	// with (bytes, or a size with a unit: 10GB, 512MiB; 0 = unlimited).
	// Seeds, like the variables FILEX_REGISTRATION*, FILEX_NEW_ACCOUNT_ROLE
	// and FILEX_NEW_ACCOUNT_QUOTA: the stored rows win from then on
	// (auth.SeedNewAccountSettings).
	Registration    RegistrationConfig `yaml:"registration"`
	NewAccountRole  string             `yaml:"new_account_role"`
	NewAccountQuota string             `yaml:"new_account_quota"`
	OIDC            OIDCConfig         `yaml:"oidc"`
	LDAP            LDAPConfig         `yaml:"ldap"`
	Header          HeaderProxyConfig  `yaml:"header_proxy"`
}

// RegistrationConfig is `auth.registration` in config.yaml: open
// registration's first values. nil = not said (the default applies).
type RegistrationConfig struct {
	Enabled     *bool `yaml:"enabled"`
	Approval    *bool `yaml:"approval"`
	VerifyEmail *bool `yaml:"verify_email"`
}

// OIDCConfig — Keycloak/Auth0/etc.
type OIDCConfig struct {
	Issuer       string `yaml:"issuer"`
	ClientID     string `yaml:"client_id"`
	ClientSecret string `yaml:"client_secret"`
	RedirectURL  string `yaml:"redirect_url"`
	RoleClaim    string `yaml:"role_claim"`
	AdminGroup   string `yaml:"admin_group"`
	// ExtraScopes are asked for besides openid, profile and email
	// (FILEX_OIDC_EXTRA_SCOPES): space- or comma-separated, read like the
	// Scopes box of a provider added in the panel (authsetup.ExtraScopes).
	// An IdP that puts the groups in the token only for a scope of its own
	// (VoidAuth, Authentik, Keycloak's "groups" client scope) needs it for
	// role_claim / admin_group and allowed_groups to see them (GitHub #137).
	ExtraScopes string `yaml:"extra_scopes"`
	// AutoRedirect makes the login page start the OIDC flow immediately
	// (SSO-first installs). The password form stays reachable via ?local=1
	// for break-glass/admin logins. OFF by default — unchanged behavior.
	AutoRedirect bool `yaml:"auto_redirect"`
	// Logout picks what signing out of an OIDC session ends (FILEX_OIDC_LOGOUT):
	//   "idp" (default) — filex's session AND the IdP's, when the IdP
	//                     advertises an end_session_endpoint (RP-initiated
	//                     logout; the IdP must allow the post-logout redirect,
	//                     docs/SSO.md);
	//   "local"         — filex's session only; the person stays signed in at
	//                     the IdP (the behavior before this option existed).
	// Anything else means the default.
	Logout string `yaml:"logout"`

	// AutoCreate: open an account when somebody signs in through this provider
	// for the first time. nil (unset) means YES — the behaviour before the
	// first-login rule, so an upgrade leaves nobody outside. AllowedGroups is a
	// comma list: when set, only members of one of those groups get an account.
	// Group → role is not configured here: it is the permission rules that
	// target an SSO group (internal/perm).
	AutoCreate    *bool  `yaml:"auto_create"`
	AllowedGroups string `yaml:"allowed_groups"`
	// TrustEmail (FILEX_OIDC_TRUST_EMAIL) takes every address this identity
	// provider sends as verified, `email_verified` or not. Off, an address it
	// does not mark verified signs in to no existing account that is not yet
	// bound to the person's SSO identity, and opens a new account switched
	// off, for an administrator to approve (docs/SSO.md). nil (unset): the
	// answer the upgrade to 0.50 took once (authsetup.EnvTrustEmail) - on
	// when the database had accounts that came through SSO, off on a fresh
	// install.
	TrustEmail *bool `yaml:"trust_email"`
}

// LocalLogout reports whether signing out leaves the IdP's session alone.
func (o OIDCConfig) LocalLogout() bool { return strings.EqualFold(o.Logout, "local") }

// LDAPConfig — directory bind.
type LDAPConfig struct {
	URL          string `yaml:"url"`
	BindDN       string `yaml:"bind_dn"`
	BindPassword string `yaml:"bind_password"`
	BaseDN       string `yaml:"base_dn"`
	UserFilter   string `yaml:"user_filter"`
	EmailAttr    string `yaml:"email_attr"`
	StartTLS     bool   `yaml:"start_tls"`
	// CAFile is a PEM bundle holding the CA that signed the directory's
	// certificate. Empty verifies against the system trust store, which is what
	// the driver always did — and what forced installs with a private/internal
	// CA to rebuild the container's /etc/ssl/certs/ca-certificates.crt just to
	// reach their own AD. Appended to the system pool, not substituted for it.
	CAFile string `yaml:"ca_file"`
	// ProtocolLogin lets directory accounts authenticate over the non-HTTP
	// protocols (WebDAV, SFTP, FTPS, S3, NFS) with their directory password.
	// ON by default: with it off, an account that can sign in to the web UI is
	// answered 401 everywhere else, which is indistinguishable from a wrong
	// password. Turn it off to keep the directory password on the login form
	// only and require an API token everywhere else.
	//
	// ⚠ Accounts with TOTP enabled are refused on those protocols regardless,
	// exactly as local passwords are — none of them has a second-factor
	// channel. See internal/protocolauth.
	ProtocolLogin bool `yaml:"protocol_login"`

	// AutoCreate: open an account when somebody signs in through this provider
	// for the first time. nil (unset) means YES — the behaviour before the
	// first-login rule, so an upgrade leaves nobody outside. AllowedGroups is a
	// comma list: when set, only members of one of those groups get an account.
	// Group → role is not configured here: it is the permission rules that
	// target an SSO group (internal/perm).
	AutoCreate    *bool  `yaml:"auto_create"`
	AllowedGroups string `yaml:"allowed_groups"`
	// GroupAttr is the entry attribute listing a person's groups. "" means
	// memberOf, as on the Identity providers page (authsetup.LDAPGroupAttr);
	// "off" reads none, except memberOf for allowed_groups - what "" did
	// before 0.66 (GitHub #160).
	GroupAttr string `yaml:"group_attr"`
	// ShowRefusalReason tells a person whose directory password was right why
	// the first-login rule refused them (no account opened, not in an allowed
	// group). OFF by default: the sign-in form would then confirm a directory
	// password to anybody guessing (auth.RefusedAfterPassword).
	ShowRefusalReason bool `yaml:"show_refusal_reason"`
	// Provider is the tenant SLUG a just-in-time directory account is homed in
	// when the login carries no Host that maps to one — i.e. the protocol
	// logins (SFTP, FTPS, NFS), which present a password on a socket.
	//
	// ⚠ Multi-tenant installs only, and only for ACCOUNT CREATION. Empty means
	// "refuse to create one", which is the safe default: the alternative
	// fallback is `default`, and `default` is the confine-exempt supertenant.
	// An account that already exists signs in over every protocol either way.
	Provider string `yaml:"provider"`
	// LDAP links (docs/LDAP.md → Groups): where a browser sign-in reads the
	// person's LDAP groups, for filex groups linked to them — GroupAttr above
	// (memberOf when empty, none when "off") — unless GroupFilter is set, which finds their
	// groups by a search instead: %s is their DN, %u the name they signed in
	// with, under GroupBaseDN (base_dn when empty).
	GroupFilter string `yaml:"group_filter"`
	GroupBaseDN string `yaml:"group_base_dn"`
	// Directory sync (docs/LDAP.md → Directory sync): read every person and
	// their groups without waiting for them to sign in. SyncInterval is how
	// often (a duration, at least 5m; empty = only from Sync now),
	// SyncFilter the search listing every person (empty: user_filter with
	// "*"), SyncDisableMissing switches off an account the directory made
	// once it no longer lists it.
	SyncInterval       string `yaml:"sync_interval"`
	SyncFilter         string `yaml:"sync_filter"`
	SyncDisableMissing bool   `yaml:"sync_disable_missing"`
	// SyncGroups brings every directory group in as a filex group (on by
	// default); SyncGroupFilter picks which (empty: every group of the usual
	// kinds). Which groups exist is managed on the directory.
	SyncGroups      bool   `yaml:"sync_groups"`
	SyncGroupFilter string `yaml:"sync_group_filter"`
	// EmailDomains, when set, are the only e-mail domains the directory
	// signs in or makes accounts for — what keeps several directories apart
	// (docs/LDAP.md → Several directories).
	EmailDomains string `yaml:"email_domains"`
}

// HeaderProxyConfig — accept Cloudflare Access / Authelia headers.
type HeaderProxyConfig struct {
	EmailHeader string `yaml:"email_header"`
	// IDHeader names the header that carries the person's permanent identity
	// at the proxy (a user id that never changes and is never given out
	// again). Empty: the user header is the identity.
	IDHeader    string   `yaml:"id_header"`
	GroupHeader string   `yaml:"group_header"`
	TrustedIPs  []string `yaml:"trusted_ips"`
	AdminGroup  string   `yaml:"admin_group"`

	// AutoCreate: open an account when somebody signs in through this provider
	// for the first time. nil (unset) means YES — the behaviour before the
	// first-login rule, so an upgrade leaves nobody outside. AllowedGroups is a
	// comma list: when set, only members of one of those groups get an account.
	// Group → role is not configured here: it is the permission rules that
	// target an SSO group (internal/perm).
	AutoCreate    *bool  `yaml:"auto_create"`
	AllowedGroups string `yaml:"allowed_groups"`
	// Provider is the tenant SLUG a just-in-time account is homed in when the
	// request Host maps to no tenant. See LDAPConfig.Provider — same rule, and
	// on this driver the Host is almost always there, so it is rarely needed.
	Provider string `yaml:"provider"`
}

// ExtServices — plug-and-play.
type ExtServices struct {
	OnlyOffice OnlyOfficeConfig `yaml:"onlyoffice"`
	Drawio     DrawioConfig     `yaml:"drawio"`
}

// OnlyOfficeConfig — Document Server URL + JWT secret.
type OnlyOfficeConfig struct {
	URL       string `yaml:"url"`
	JWTSecret string `yaml:"jwt_secret"`
	// CallbackURL is the address the DOCUMENT SERVER uses to reach filex for
	// the document bytes and the save. Empty means "the public URL", which is
	// right wherever one address serves both the browser and the container.
	//
	// ⚠ It is not always the same address. FILEX_PUBLIC_URL also builds every
	// share link a person receives, so an install whose document server cannot
	// resolve the public hostname had no way to express the difference and its
	// saves were silently lost (issue #17).
	CallbackURL string `yaml:"callback_url"`
	// InternalURL is the address FILEX reaches the document server at, when
	// it is not URL (GitHub #143, FILEX_ONLYOFFICE_INTERNAL_URL): URL is the
	// browser's (api.js loads from it), and filex's own requests - the health
	// check, conversions, thumbnails, the download of a saved document - go
	// here. Empty means URL. Seeded onto the ONLYOFFICE row like CallbackURL
	// (server.seedExternalDefaults); External services → ONLYOFFICE →
	// Internal address is where it is changed after that.
	InternalURL string `yaml:"internal_url"`
	// FrameOrigin is where the editor's frame is served (task #92,
	// FILEX_ONLYOFFICE_FRAME_ORIGIN): normally the document server's own
	// origin, whose reverse proxy sends /filex-frame/* to filex. The editor's
	// api.js then runs on that origin instead of in filex's page - another
	// origin, so out of reach of filex's session storage and pages. Empty: the
	// interface origin (AppUIOrigin) when there is one, else filex's page.
	// Read at start (the router dispatches on its host).
	FrameOrigin string `yaml:"frame_origin"`
	// EditorLang is the editor's language (FILEX_ONLYOFFICE_LANG, GitHub
	// Discussion #93): "auto" - each person's own filex language, the default
	// - or a language ONLYOFFICE offers (de, fr, tr, pt-PT, zh-TW, ...). Like
	// the URL, a value here is written onto the ONLYOFFICE row at every start
	// (server.seedExternalDefaults) and an edit on External services lasts
	// until the next one; empty leaves the setting to the admin page.
	EditorLang string `yaml:"editor_lang"`
}

// DrawioConfig — embed URL.
type DrawioConfig struct {
	// URL is the browser's: the diagram editor's frame loads from it.
	URL string `yaml:"url"`
	// InternalURL is the address filex's health check reaches draw.io at,
	// when it is not URL (GitHub #143, FILEX_DRAWIO_INTERNAL_URL). Empty
	// means URL. Seeded onto the draw.io row, like the URL.
	InternalURL string `yaml:"internal_url"`
}

// envServiceURL is a service address given by the environment: an absolute
// http(s) URL, without its trailing slash. Anything else is said once, here,
// and read as no address - the admin page refuses the same shape, and a
// typo in a variable must not look like "the setting does not work".
func envServiceURL(name, raw string) string {
	v := strings.TrimRight(strings.TrimSpace(raw), "/")
	if u, err := url.Parse(v); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		slog.Warn("config: "+name+" is not an absolute http(s) address and is not used - docs/CONFIGURATION.md#office-and-previews",
			slog.String("value", v))
		return ""
	}
	return v
}

// Mermaid needs no external service — diagrams render client-side in the
// browser via the bundled `mermaid` library, so there is no MermaidConfig.

// SyncConfig — storage sync settings.
//
// ⚠ There is deliberately no `Workers` here any more. FILEX_SYNC_WORKERS was
// parsed into a field that nothing read, while CONFIGURATION.md advertised it
// as "concurrent storage sync workers" — there is no pool to size: the sync
// worker runs one goroutine per enabled storage (internal/sync.Worker.startOne)
// and always has. Inventing a pool to justify the variable would be a
// redesign; documenting a knob that does nothing is worse than either, so the
// knob is gone and the doc says what actually happens.
type SyncConfig struct {
	// DefaultInterval is the poll cadence for storages with no
	// sync_interval_s of their own. FILEX_SYNC_INTERVAL.
	DefaultInterval time.Duration `yaml:"default_interval"`
	// CatalogueRepair is the catalogue repair of a storage that states none
	// of its own (`automatic` or `warn`; empty: `automatic`, issue #383 -
	// internal/storage/catalogue_repair.go). FILEX_CATALOGUE_REPAIR. Checked
	// at start, where a value that is neither is said once and ignored.
	CatalogueRepair string `yaml:"catalogue_repair"`
}

// ThumbsConfig — generation policy.
type ThumbsConfig struct {
	Enabled  bool     `yaml:"enabled"`
	Formats  []string `yaml:"formats"`
	CacheDir string   `yaml:"cache_dir"`
	// SweepInterval is how often the cached JPEGs are reconciled against the
	// node catalogue, so a file whose node no longer exists stops occupying
	// disk (FILEX_THUMBS_SWEEP_INTERVAL, default 6h, 0 = never).
	//
	// ⚠ The sweeper is deliberately independent of Enabled: an operator who
	// turns thumbnails OFF still has whatever the cache accumulated while they
	// were on, and that is exactly when nobody is watching it.
	SweepInterval time.Duration `yaml:"sweep_interval"`
	// URLTTL is how long a stamped `thumb_url` stays valid
	// (FILEX_THUMBS_URL_TTL, default 24h).
	//
	// The stamp is what lets a bare <img src> fetch a preview with no header
	// and no cookie -- see internal/thumb/sign.go. Shortening it narrows the
	// window in which a leaked URL still resolves; it never locks out the SPA,
	// the desktop app or an embedded explorer, all of which fetch thumbnails
	// with credentials and are authorized per request.
	//
	// ⚠ 0 means "use the default", not "never expires": an unbounded stamp
	// would be a permanent bearer capability for that node's preview.
	URLTTL time.Duration `yaml:"url_ttl"`
}

// SearchConfig — bleve index.
//
// ⚠⚠ Since 0.57 (task #261) Content, ContentMaxBytes, AutoRebuild and
// MemoryPercent are only the FIRST value of the settings-table rows the
// Search page edits (internal/search settings.go): their variables and these
// YAML keys seed a row on a boot where none exists yet, and the row wins from
// then on. Nothing reads these fields after search.SeedSettings. Enabled and
// IndexPath stay here: whether the index is opened at all, and where it lives.
type SearchConfig struct {
	Enabled   bool   `yaml:"enabled"`
	IndexPath string `yaml:"index_path"`
	// Content toggles async file-content extraction into the index ("Bul"
	// wave). ON by default; FILEX_SEARCH_CONTENT=0 is the kill-switch.
	Content bool `yaml:"content"`
	// ContentMaxBytes caps the SOURCE file size eligible for extraction
	// (FILEX_SEARCH_CONTENT_MAX). <=0 falls back to 5 MiB. The extracted
	// text itself is always capped at 200 KiB.
	ContentMaxBytes int64 `yaml:"content_max_bytes"`
	// AutoRebuild lets filex repair an index written by an older document
	// schema, in the background, at startup. ON by default;
	// FILEX_SEARCH_AUTO_REBUILD=0 is the kill-switch.
	//
	// It is on by default because the alternative shipped once and did not
	// work: v0.29.0 improved filename matching for everyone EXCEPT the
	// installations that already had an index, told them so in an admin
	// endpoint nobody reads, and the issue reporter upgraded and correctly
	// said nothing had changed.
	AutoRebuild bool `yaml:"auto_rebuild"`
	// MemoryPercent is the share of the memory filex was given (the
	// container's limit, or the machine's RAM) that indexing may take on top
	// of what filex holds when it starts: over it, content extraction and a
	// rebuild wait for the index's merges to give memory back
	// (FILEX_SEARCH_MEMORY_PERCENT). Clamped to [MinMemoryPercent,
	// MaxMemoryPercent]; DefaultMemoryPercent when unset.
	MemoryPercent int `yaml:"memory_percent"`
}

// The bounds and default of SearchConfig.MemoryPercent.
const (
	DefaultMemoryPercent = 25
	MinMemoryPercent     = 1
	MaxMemoryPercent     = 50
)

// CORSConfig — origin allowlist.
type CORSConfig struct {
	AllowedOrigins []string `yaml:"allowed_origins"`
	AllowedMethods []string `yaml:"allowed_methods"`
	AllowedHeaders []string `yaml:"allowed_headers"`
}

// ImportConfig is what people may import from another cloud with.
type ImportConfig struct {
	// Enabled lets people bring their files from another cloud account
	// (FILEX_IMPORT_ENABLED). Default on.
	Enabled bool `yaml:"enabled"`
	// AllowPrivate lets the address they type be on the internal network,
	// and plain http (FILEX_IMPORT_ALLOW_PRIVATE). Default off: the server
	// makes the request, so with it on anybody with an account can have it
	// ask an internal address.
	AllowPrivate bool `yaml:"allow_private"`
}

// ExplorerConfig is how the file list behaves for people who chose nothing.
type ExplorerConfig struct {
	// SingleClickOpen makes one mouse click open a file instead of selecting
	// it (FILEX_SINGLE_CLICK_OPEN). Default off: double click.
	SingleClickOpen bool `yaml:"single_click_open"`
}

// RulesConfig is whether people's rules run.
type RulesConfig struct {
	// Enabled lets people make rules, and runs them (FILEX_RULES_ENABLED).
	// Default on.
	Enabled bool `yaml:"enabled"`
}

// Default returns a Config populated with sensible defaults.
func Default() Config {
	home, _ := os.UserHomeDir()
	return Config{
		FileLocks:        true,
		FileLocksPerUser: 500,

		FileLocksReleaseSeconds: 30,

		ShutdownTimeout: DefaultShutdownTimeout,
		Listen:          "0.0.0.0:5212",
		PublicURL:       DefaultPublicURL,
		DataDir:         filepath.Join(home, ".filex"),
		// Fail-closed by default -- see the field docs on Config.
		VersionsOnOverwrite: true,
		Import:              ImportConfig{Enabled: true},
		Rules:               RulesConfig{Enabled: true},
		VersionsFailOpen:    false,
		Log: LogConfig{
			Level:  "info",
			Format: "text",
		},
		DB: DBConfig{
			Driver: "sqlite",
			DSN:    "", // resolved at boot if empty
			Wait:   DefaultDBWait,
		},
		Auth: AuthConfig{
			Drivers:       []string{"local"},
			RecoveryLogin: true,
			LDAP: LDAPConfig{
				ProtocolLogin: true,
				SyncGroups:    true,
			},
		},
		Sync: SyncConfig{
			DefaultInterval: 15 * time.Minute,
		},
		Thumbs: ThumbsConfig{
			Enabled:       true,
			Formats:       []string{"image", "video", "pdf", "office"},
			SweepInterval: 6 * time.Hour,
			URLTTL:        24 * time.Hour,
		},
		Search: SearchConfig{
			Enabled:         true,
			Content:         true,
			ContentMaxBytes: 5 << 20,
			AutoRebuild:     true,
			MemoryPercent:   DefaultMemoryPercent,
		},
		Queue: QueueConfig{
			// Empty, not "sqlite": the driver follows the database unless an
			// operator names one. See server.queueDriverFor.
			Driver:  "",
			Workers: 4,
			Enabled: true,
		},
		Ops: OpsConfig{
			DeleteWorkers: 4,
		},
		Notify: NotifyConfig{
			Enabled: true,
			Push:    PushConfig{Enabled: true, APNsRelay: DefaultAPNsRelay},
		},
		DAV: DAVConfig{
			Enabled: true,
		},
		S3: S3Config{
			Enabled: true,
		},
		Update: UpdateConfig{
			Enabled:  true,
			Policy:   "manual",
			Channel:  "stable",
			Interval: 24 * time.Hour,
		},
		AppPluginUpdateCheck: true,
		PluginRequestTTLDays: 14,
		CoEdit: CoEditConfig{
			Enabled:     true,
			MaxMembers:  20,
			MaxLogMB:    64,
			MaxBlobMB:   256,
			UnsavedDays: 30,
		},
		Media: MediaConfig{
			MaxTranscodes:        2,
			MaxTranscodesPerUser: 1,
			MaxSessionsPerUser:   8,
			IdleTimeoutSeconds:   300,
			SessionTTLMinutes:    240,
		},
		Upload: UploadConfig{
			ChunkSize:     8 << 20,
			StagingTTL:    24 * time.Hour,
			SweepInterval: time.Hour,
		},
		Cache: CacheConfig{
			ShareZipWarmMaxBytes: 2 << 30,
			ShareZipMaxAge:       7 * 24 * time.Hour,
		},
		Demo: DemoConfig{
			Mode: false,
			User: "demo@demo.com",
			Pass: "demo",
		},
		CORS: CORSConfig{
			AllowedOrigins: []string{"*"},
			AllowedMethods: []string{"GET", "POST", "PUT", "DELETE", "PATCH", "OPTIONS"},
			// Every header the explorer itself sends. ⚠ Content-Range rides on
			// each chunk of an upload past one chunk (8 MiB); without it the
			// preflight fails and only LARGE cross-origin uploads break.
			// X-Filex-Accept-Prepare is how an embedding page opts in to the
			// "preparing" answer for a big file on a slow storage; Range is how
			// a download client makes sure it never gets one.
			AllowedHeaders: []string{"Authorization", "Content-Type", "X-Filex-Pin", "Content-Range", "Range", "X-Filex-Accept-Prepare"},
		},
	}
}

// ParseDurationDays is time.ParseDuration plus a `d` (day) suffix, which Go's
// parser lacks and which is the unit people actually write retention in.
// "7d" = 168h. A bare number is also accepted as days, so FILEX_SHARE_MAX_TTL=7
// and =7d mean the same thing.
func ParseDurationDays(v string) (time.Duration, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, errors.New("empty duration")
	}
	if n, err := strconv.ParseFloat(v, 64); err == nil {
		return time.Duration(n * float64(24*time.Hour)), nil
	}
	if strings.HasSuffix(v, "d") {
		n, err := strconv.ParseFloat(strings.TrimSuffix(v, "d"), 64)
		if err != nil {
			return 0, err
		}
		return time.Duration(n * float64(24*time.Hour)), nil
	}
	return time.ParseDuration(v)
}

// DefaultPublicURL is the address filex assumes when nobody says otherwise.
// ⚠ It is a guess, and anything derived from it must be able to tell that it
// is one -- see Config.PublicURLSet.
const DefaultPublicURL = "http://localhost:5212"

// Where a PublicURL came from (Config.PublicURLFrom).
const (
	// PublicURLFromEnv: the FILEX_PUBLIC_URL variable.
	PublicURLFromEnv = "env"
	// PublicURLFromConfig: `public_url` in config.yaml.
	PublicURLFromConfig = "config"
)

// Load reads a YAML file and applies environment overrides. Pass empty
// path for defaults + env only.
func Load(path string) (Config, error) {
	cfg := Default()
	cfg.Auth.DriversFrom = "default"
	if path != "" {
		expanded := expandHome(path)
		if data, err := os.ReadFile(expanded); err == nil {
			if err := yaml.Unmarshal(data, &cfg); err != nil {
				return Config{}, fmt.Errorf("config: yaml: %w", err)
			}
			var probe struct {
				Auth struct {
					Drivers []string `yaml:"drivers"`
				} `yaml:"auth"`
				// A pointer, so a file that says `multi_tenant: false` is
				// told apart from one that does not mention it.
				MultiTenant *bool `yaml:"multi_tenant"`
			}
			if yaml.Unmarshal(data, &probe) == nil {
				if probe.Auth.Drivers != nil {
					cfg.Auth.DriversFrom = "file:" + expanded
				}
				if probe.MultiTenant != nil {
					cfg.MultiTenantFrom = "file:" + expanded
				}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return Config{}, fmt.Errorf("config: read %s: %w", expanded, err)
		}
	}
	basePathFrom := ""
	if strings.TrimSpace(cfg.BasePath) != "" {
		basePathFrom = "base_path"
	}
	applyEnv(&cfg)
	if os.Getenv("FILEX_AUTH_DRIVERS") != "" {
		cfg.Auth.DriversFrom = "FILEX_AUTH_DRIVERS"
	}
	// The environment pins the mode over the file, and over the panel's switch.
	if strings.TrimSpace(os.Getenv("FILEX_MULTI_TENANT")) != "" {
		cfg.MultiTenantFrom = "FILEX_MULTI_TENANT"
	}
	if strings.TrimSpace(os.Getenv("FILEX_BASE_PATH")) != "" {
		basePathFrom = "FILEX_BASE_PATH"
	}
	// Set by either source -- a YAML `public_url` counts as much as the env
	// var. Comparing against the default rather than tracking each writer
	// keeps this true no matter how many ways there are to set it; an operator
	// who spells out the default gets the default, which is what they asked
	// for.
	cfg.PublicURLSet = cfg.PublicURL != DefaultPublicURL
	cfg.PublicURLFrom = ""
	if cfg.PublicURLSet {
		cfg.PublicURLFrom = PublicURLFromConfig
		if os.Getenv("FILEX_PUBLIC_URL") != "" {
			cfg.PublicURLFrom = PublicURLFromEnv
		}
	}
	// ⚠ After PublicURLSet (putting the base on the DEFAULT address does not
	// make it one the operator chose) and before the OIDC default below (the
	// callback lives under the base too).
	if err := resolveBasePath(&cfg, basePathFrom); err != nil {
		return Config{}, err
	}
	// A trusted-proxy entry that is not an address stops the server here: a
	// list silently ignored would leave the operator believing forwarded
	// addresses are read from the proxy they named.
	if _, err := clientip.ParseList(cfg.TrustedProxies); err != nil {
		return Config{}, fmt.Errorf("config: FILEX_TRUSTED_PROXIES: %w", err)
	}
	// Who may frame filex's pages: a value that is not an origin stops the
	// server here, with what to write instead (internal/secheaders).
	fa, err := secheaders.Normalize(cfg.FrameAncestors)
	if err != nil {
		return Config{}, fmt.Errorf("config: %w", err)
	}
	cfg.FrameAncestors = fa
	// Where apps' interfaces are served from: an origin, never filex's own.
	if cfg.AppUIOrigin, err = normalizeAppUIOrigin(cfg.AppUIOrigin, cfg.PublicURL); err != nil {
		return Config{}, fmt.Errorf("config: %w", err)
	}
	// Where the ONLYOFFICE editor's frame is served (task #92): an origin,
	// never filex's own and never the interface origin.
	if cfg.ExternalServices.OnlyOffice.FrameOrigin, err = normalizeOfficeFrameOrigin(
		cfg.ExternalServices.OnlyOffice.FrameOrigin, cfg.PublicURL, cfg.AppUIOrigin); err != nil {
		return Config{}, fmt.Errorf("config: %w", err)
	}
	// Default the OIDC redirect to <public_url>/api/auth/oidc/callback so an
	// issuer + client id/secret are enough to stand up SSO (no need to also
	// spell out the callback URL).
	if cfg.Auth.OIDC.Issuer != "" && cfg.Auth.OIDC.RedirectURL == "" {
		cfg.Auth.OIDC.RedirectURL = strings.TrimRight(cfg.PublicURL, "/") + "/api/auth/oidc/callback"
	}
	cfg.DataDir = expandHome(cfg.DataDir)
	if cfg.DB.Driver == "sqlite" && cfg.DB.DSN == "" {
		cfg.DB.DSN = filepath.Join(cfg.DataDir, "instance.sqlite")
	}
	// After the environment: FILEX_DB_PASSWORD and FILEX_DB_DSN may each come
	// from either source, and every reader of DB.DSN gets the password in it.
	if err := applyDBPassword(&cfg.DB); err != nil {
		return Config{}, err
	}
	if cfg.Search.IndexPath == "" {
		cfg.Search.IndexPath = filepath.Join(cfg.DataDir, "search.bleve")
	}
	if cfg.Thumbs.CacheDir == "" {
		cfg.Thumbs.CacheDir = filepath.Join(cfg.DataDir, "thumbs")
	}
	if cfg.Upload.StagingDir == "" {
		cfg.Upload.StagingDir = filepath.Join(cfg.DataDir, "uploads")
	}
	if cfg.Cache.Dir == "" {
		cfg.Cache.Dir = filepath.Join(cfg.DataDir, "cache")
	}
	if cfg.Archive.WorkDir == "" {
		cfg.Archive.WorkDir = filepath.Join(cfg.DataDir, "archive-work")
	}
	if cfg.CoEdit.Dir == "" {
		cfg.CoEdit.Dir = filepath.Join(cfg.DataDir, "coedit")
	}
	if cfg.Upload.ChunkSize <= 0 {
		cfg.Upload.ChunkSize = 8 << 20
	}
	// ⚠ Only a NEGATIVE wait falls back to the default: zero is the operator
	// saying "do not wait for the database".
	if cfg.DB.Wait < 0 {
		cfg.DB.Wait = DefaultDBWait
	}
	if cfg.Upload.StagingTTL <= 0 {
		cfg.Upload.StagingTTL = 24 * time.Hour
	}
	if cfg.ShutdownTimeout < MinShutdownTimeout {
		if cfg.ShutdownTimeout != 0 {
			slog.Warn("config: shutdown_timeout is too short; using the shortest",
				slog.String("value", cfg.ShutdownTimeout.String()), slog.String("shortest", MinShutdownTimeout.String()))
			cfg.ShutdownTimeout = MinShutdownTimeout
		} else {
			cfg.ShutdownTimeout = DefaultShutdownTimeout
		}
	}
	if cfg.Upload.SweepInterval <= 0 {
		cfg.Upload.SweepInterval = time.Hour
	}
	// ⚠ Only a NEGATIVE value falls back to the default here. Zero is the
	// operator saying "never sweep the thumbnail cache", and a <= 0 test would
	// silently turn that kill switch back on.
	if cfg.Thumbs.SweepInterval < 0 {
		cfg.Thumbs.SweepInterval = 6 * time.Hour
	}
	// ⚠ <= 0 here, unlike SweepInterval above: there is no "never expire" for a
	// signature, so zero is the default rather than a kill switch.
	if cfg.Thumbs.URLTTL <= 0 {
		cfg.Thumbs.URLTTL = 24 * time.Hour
	}
	return cfg, nil
}

// resolveBasePath settles Config.BasePath, the one base filex is served under.
//
// ONE setting, two ways to say it:
//
//   - FILEX_BASE_PATH / `base_path` (`from` names which), validated. When
//     PublicURL has no path, the base is put on it, so share links, mail links
//     and the OIDC callback — all built from PublicURL — carry the prefix
//     without a second setting to keep in step.
//   - unset: the path of PublicURL. `FILEX_PUBLIC_URL=https://example.com/filex`
//     alone serves filex under /filex.
//
// ⚠ The two must agree. A base of /filex with a public URL ending in /files
// would hand out links to one prefix while serving another; that is refused at
// startup, not discovered by the first person whose link 404s. "/" as the
// explicit setting means the root, and so conflicts with a public URL that has
// a path — the upgrade note for a proxy that strips the prefix is in
// docs/DEPLOYMENT.md.
func resolveBasePath(c *Config, from string) error {
	fromURL, err := basepath.FromURL(c.PublicURL)
	if err != nil {
		return fmt.Errorf("config: FILEX_PUBLIC_URL: %w", err)
	}
	if from == "" {
		c.BasePath = fromURL
		c.BasePathFrom = ""
		if fromURL != "" {
			c.BasePathFrom = "FILEX_PUBLIC_URL"
		}
		return nil
	}
	base, err := basepath.Normalize(c.BasePath)
	if err != nil {
		return fmt.Errorf("config: %s: %w", from, err)
	}
	if fromURL != "" && fromURL != base {
		shown := base
		if shown == "" {
			shown = "/"
		}
		return fmt.Errorf("config: %s is %q but FILEX_PUBLIC_URL (%s) says %q; filex is served under one base, so make the two agree or leave %s unset",
			from, shown, c.PublicURL, fromURL, from)
	}
	c.BasePath = base
	c.BasePathFrom = ""
	if base != "" {
		c.BasePathFrom = from
		if fromURL == "" {
			c.PublicURL = strings.TrimRight(strings.TrimSpace(c.PublicURL), "/") + base
		}
	}
	return nil
}

// getenvFirst returns the value of the first non-empty env var.
// Used by applyEnv to honor both the short FILEX_OIDC_* prefix
// (current convention) and the legacy FILEX_AUTH_OIDC_* prefix.
func getenvFirst(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") || p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// applyEnv overrides the config from FILEX_* environment variables.
func applyEnv(c *Config) {
	if v := strings.TrimSpace(os.Getenv("FILEX_SHUTDOWN_TIMEOUT")); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			c.ShutdownTimeout = d
		} else {
			slog.Warn("config: FILEX_SHUTDOWN_TIMEOUT is not a Go duration; keeping default", slog.String("value", v))
		}
	}
	if v := os.Getenv("FILEX_LISTEN"); v != "" {
		c.Listen = v
	}
	if v := os.Getenv("FILEX_PUBLIC_URL"); v != "" {
		c.PublicURL = v
	}
	if v := os.Getenv("FILEX_BASE_PATH"); strings.TrimSpace(v) != "" {
		c.BasePath = v
	}
	if v := os.Getenv("FILEX_DATA_DIR"); v != "" {
		c.DataDir = v
	}
	if v := os.Getenv("FILEX_DEFAULT_LOCALE"); v != "" {
		c.DefaultLocale = v
	}
	// Given at all, it pins the mode both ways: "1" or "true" (any case) is
	// on, any other value is off (the Booleans rule of docs/CONFIGURATION.md),
	// and the panel's switch shows it locked (Load sets MultiTenantFrom).
	if v := strings.TrimSpace(os.Getenv("FILEX_MULTI_TENANT")); v != "" {
		c.MultiTenant = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_TENANT_DOMAIN"); v != "" {
		c.TenantDomain = strings.Trim(strings.ToLower(strings.TrimSpace(v)), ".")
	}
	if v := os.Getenv("FILEX_TLS_MODE"); v != "" {
		c.TLS.Mode = strings.ToLower(strings.TrimSpace(v))
	}
	if v := os.Getenv("FILEX_TLS_LISTEN"); v != "" {
		c.TLS.Listen = strings.TrimSpace(v)
	}
	if v := os.Getenv("FILEX_TLS_HTTP_LISTEN"); v != "" {
		c.TLS.HTTPListen = strings.TrimSpace(v)
	}
	if v := os.Getenv("FILEX_TLS_ACME_EMAIL"); v != "" {
		c.TLS.ACMEEmail = strings.TrimSpace(v)
	}
	if v := os.Getenv("FILEX_TLS_ACME_DIRECTORY"); v != "" {
		c.TLS.ACMEDirectory = strings.TrimSpace(v)
	}
	pluginsSpoken := false
	if v, ok := os.LookupEnv("FILEX_PLUGINS_DISABLED"); ok && v != "" {
		pluginsSpoken = true
		c.PluginsDisabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_PLUGIN_CONFORMANCE"); v != "" {
		c.PluginConformance = strings.ToLower(strings.TrimSpace(v))
	}
	if v := os.Getenv("FILEX_PLUGIN_TRUSTED_KEYS"); v != "" {
		c.PluginTrustedKeys = nil
		for _, k := range strings.Split(v, ",") {
			if k = strings.TrimSpace(k); k != "" {
				c.PluginTrustedKeys = append(c.PluginTrustedKeys, k)
			}
		}
	}
	if v := os.Getenv("FILEX_PLUGIN_MAX_INFLIGHT"); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			c.PluginMaxInFlight = n
		}
	}
	if v := os.Getenv("FILEX_PLUGIN_LOOPBACK_SOURCES"); v != "" {
		c.PluginLoopbackSources = v == "1" || strings.EqualFold(v, "true")
	}
	for _, kv := range []struct {
		env string
		dst *[]string
	}{
		{"FILEX_APP_STORE_URLS", &c.AppStoreURLs},
		{"FILEX_APP_STORE_KEYS", &c.AppStoreKeys},
	} {
		if v := os.Getenv(kv.env); v != "" {
			*kv.dst = nil
			if kv.env == "FILEX_APP_STORE_URLS" {
				c.AppStoreURLsSet = true
			}
			for _, e := range strings.Split(v, ",") {
				if e = strings.TrimSpace(e); e != "" {
					*kv.dst = append(*kv.dst, e)
				}
			}
		}
	}
	if len(c.AppStoreURLs) > 0 {
		c.AppStoreURLsSet = true
	}
	if v := os.Getenv("FILEX_APP_GITHUB_RAW_BASE"); v != "" {
		c.AppGitHubRawBase = strings.TrimSpace(v)
	}
	appPluginsSpoken := false
	if v, ok := os.LookupEnv("FILEX_APP_PLUGINS_DISABLED"); ok && v != "" {
		appPluginsSpoken = true
		c.AppPluginsDisabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_APP_DATA_DSN"); v != "" {
		c.AppDataDSN = strings.TrimSpace(v)
	}
	if v := os.Getenv("FILEX_APP_PLUGIN_UPDATE_CHECK"); v != "" {
		c.AppPluginUpdateCheck = v == "1" || strings.EqualFold(v, "true")
	}
	for _, kv := range []struct {
		env string
		dst *int
	}{
		{"FILEX_APP_PLUGIN_MAX_INPUT_MB", &c.AppPluginMaxInputMB},
		{"FILEX_APP_PLUGIN_MAX_OUTPUT_MB", &c.AppPluginMaxOutputMB},
		{"FILEX_APP_PLUGIN_MAX_WASM_MB", &c.AppPluginMaxWasmMB},
		{"FILEX_APP_PLUGIN_MAX_UI_MB", &c.AppPluginMaxUIMB},
		{"FILEX_APP_DATA_MAX_MB", &c.AppDataMaxMB},
		{"FILEX_APP_ROUTE_POOL", &c.AppRoutePool},
		{"FILEX_OFFICE_ENGINE_MAX_MB", &c.OfficeEngineMaxMB},
		{"FILEX_PLUGIN_REQUEST_TTL_DAYS", &c.PluginRequestTTLDays},
	} {
		if v := os.Getenv(kv.env); v != "" {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
				*kv.dst = n
			}
		}
	}
	if v := os.Getenv("FILEX_COEDIT"); v != "" {
		c.CoEdit.Enabled = v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "on")
	}
	if v := os.Getenv("FILEX_COEDIT_DIR"); v != "" {
		c.CoEdit.Dir = v
	}
	for _, kv := range []struct {
		env string
		dst *int
	}{
		{"FILEX_COEDIT_MAX_MEMBERS", &c.CoEdit.MaxMembers},
		{"FILEX_COEDIT_MAX_LOG_MB", &c.CoEdit.MaxLogMB},
		{"FILEX_COEDIT_MAX_BLOB_MB", &c.CoEdit.MaxBlobMB},
		{"FILEX_COEDIT_UNSAVED_DAYS", &c.CoEdit.UnsavedDays},
	} {
		if v := os.Getenv(kv.env); v != "" {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
				*kv.dst = n
			}
		}
	}
	// The stream sessions' limits. FILEX_MEDIA_MAX_TRANSCODES alone takes 0
	// (transcoding off).
	for _, kv := range []struct {
		env string
		dst *int
		min int
	}{
		{"FILEX_MEDIA_MAX_TRANSCODES", &c.Media.MaxTranscodes, 0},
		{"FILEX_MEDIA_MAX_TRANSCODES_PER_USER", &c.Media.MaxTranscodesPerUser, 1},
		{"FILEX_MEDIA_MAX_SESSIONS_PER_USER", &c.Media.MaxSessionsPerUser, 1},
		{"FILEX_MEDIA_IDLE_TIMEOUT", &c.Media.IdleTimeoutSeconds, 1},
		{"FILEX_MEDIA_SESSION_TTL", &c.Media.SessionTTLMinutes, 1},
	} {
		if v := os.Getenv(kv.env); v != "" {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= kv.min {
				*kv.dst = n
			}
		}
	}
	if v, ok := os.LookupEnv("FILEX_MEDIA_RENDER_DEVICE"); ok {
		c.Media.RenderDevice = strings.TrimSpace(v)
	}
	if v := os.Getenv("FILEX_COOKIE_DOMAIN"); v != "" {
		c.CookieDomain = v
	}
	if v := os.Getenv("FILEX_UPLOAD_STAGING_DIR"); v != "" {
		c.Upload.StagingDir = v
	}
	if v := os.Getenv("FILEX_ARCHIVE_7Z_BIN"); v != "" {
		c.Archive.SevenZipBin = v
	}
	if v := os.Getenv("FILEX_ARCHIVE_WORK_DIR"); v != "" {
		c.Archive.WorkDir = v
	}
	if v := os.Getenv("FILEX_UPLOAD_CHUNK_SIZE"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			c.Upload.ChunkSize = n
		}
	}
	if v := os.Getenv("FILEX_UPLOAD_STAGING_TTL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			c.Upload.StagingTTL = d
		}
	}
	if v := os.Getenv("FILEX_CACHE"); v != "" {
		c.Cache.Disabled = v == "0" || strings.EqualFold(v, "false")
	}
	if v := os.Getenv("FILEX_CACHE_DIR"); v != "" {
		c.Cache.Dir = v
	}
	if v := os.Getenv("FILEX_CACHE_MIN_SIZE"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			c.Cache.MinSize = n
		}
	}
	if v := os.Getenv("FILEX_CACHE_MAX_BYTES"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			c.Cache.MaxBytes = n
		}
	}
	if v := os.Getenv("FILEX_CACHE_SLOW_BPS"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			c.Cache.SlowBytesPerSec = n
		}
	}
	if v := os.Getenv("FILEX_SHAREZIP_WARM_MAX_BYTES"); v != "" {
		// 0 is a legal value here (no ceiling), unlike the sizes above.
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && n >= 0 {
			c.Cache.ShareZipWarmMaxBytes = n
		}
	}
	if v := os.Getenv("FILEX_SHAREZIP_MAX_AGE"); v != "" {
		if d, err := ParseDurationDays(v); err == nil && d >= 0 {
			c.Cache.ShareZipMaxAge = d
		}
	}
	if v := os.Getenv("FILEX_SHARE_MAX_TTL"); v != "" {
		c.Seed.ShareMaxTTLDays = v
	}
	/* kimlik:e3 cloud */
	if v := os.Getenv("FILEX_CLOUD"); v != "" {
		c.Cloud.Enabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_CLOUD_PLANS"); v != "" {
		c.Cloud.PlansJSON = v
	}
	if v := getenvFirst("STRIPE_SECRET", "FILEX_STRIPE_SECRET"); v != "" {
		c.Cloud.StripeSecret = v
	}
	if v := getenvFirst("STRIPE_WEBHOOK_SECRET", "FILEX_STRIPE_WEBHOOK_SECRET"); v != "" {
		c.Cloud.StripeWebhookSecret = v
	}
	if v := os.Getenv("FILEX_CLOUD_BASE_HOST"); v != "" {
		c.Cloud.BaseHost = v
	}
	if b, ok := envBool("FILEX_IMPORT_ENABLED"); ok {
		c.Import.Enabled = b
	}
	if b, ok := envBool("FILEX_IMPORT_ALLOW_PRIVATE"); ok {
		c.Import.AllowPrivate = b
	}
	if b, ok := envBool("FILEX_RULES_ENABLED"); ok {
		c.Rules.Enabled = b
	}
	if b, ok := envBool("FILEX_SINGLE_CLICK_OPEN"); ok {
		c.Explorer.SingleClickOpen = b
	}
	// Both directions, like every other boolean here: an operator who set
	// `versions_on_overwrite: false` in config.yaml must be able to turn it
	// back on from the environment, not only off. docs/CONFIGURATION.md states
	// that as the rule for the whole file.
	if v := os.Getenv("FILEX_VERSIONS_ON_OVERWRITE"); v != "" {
		c.VersionsOnOverwrite = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_VERSIONS_FAIL_OPEN"); v != "" {
		c.VersionsFailOpen = v == "1" || strings.EqualFold(v, "true")
	}
	// The vault level (encryption level 3): off unless asked for, both
	// directions from the environment like every other boolean here (true
	// only for 1 or true, docs/CONFIGURATION.md → Booleans).
	if v := strings.TrimSpace(os.Getenv("FILEX_FILE_LOCKS")); v != "" {
		c.FileLocks = !(v == "0" || strings.EqualFold(v, "false") || strings.EqualFold(v, "off") || strings.EqualFold(v, "no"))
	}
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("FILEX_FILE_LOCKS_PER_USER"))); err == nil && n > 0 {
		c.FileLocksPerUser = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("FILEX_FILE_LOCKS_RELEASE_SECONDS"))); err == nil && n > 0 {
		c.FileLocksReleaseSeconds = n
	}
	if v := strings.TrimSpace(os.Getenv("FILEX_E2E_VAULT")); v != "" {
		c.E2EVault = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_LOG_LEVEL"); v != "" {
		c.Log.Level = v
	}
	if v := os.Getenv("FILEX_SENTRY_DSN"); v != "" {
		c.Sentry.DSN = v
	}
	if v := os.Getenv("FILEX_SENTRY_ENVIRONMENT"); v != "" {
		c.Sentry.Environment = v
	}
	if v := os.Getenv("FILEX_LOG_FORMAT"); v != "" {
		c.Log.Format = v
	}
	if v := os.Getenv("FILEX_DB_DRIVER"); v != "" {
		c.DB.Driver = v
	}
	if v := os.Getenv("FILEX_DB_DSN"); v != "" {
		c.DB.DSN = v
	}
	// Taken exactly as given, untrimmed: a password may begin or end with a
	// space. Load writes it into the DSN (applyDBPassword).
	if v := os.Getenv("FILEX_DB_PASSWORD"); v != "" {
		c.DB.Password = v
	}
	if v := strings.TrimSpace(os.Getenv("FILEX_DB_WAIT")); v != "" {
		// 0 is legal: do not wait.
		if d, err := time.ParseDuration(v); err == nil && d >= 0 {
			c.DB.Wait = d
		} else {
			slog.Warn("config: FILEX_DB_WAIT is not a Go duration of 0 or more (like 2m or 90s); keeping the default",
				slog.String("value", v), slog.Duration("default", DefaultDBWait))
		}
	}
	// OIDC env mapping accepts both prefixes:
	//   FILEX_OIDC_*       (deploy/.env.example + docs)
	//   FILEX_AUTH_OIDC_*  (legacy from earlier draft of this file)
	// The shorter form wins when both are set, matching the convention
	// used in deploy/demo-fm.example.com.compose.yml + plan files.
	if v := os.Getenv("FILEX_AUTH_DRIVERS"); v != "" {
		parts := strings.Split(v, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p != "" {
				out = append(out, p)
			}
		}
		if len(out) > 0 {
			c.Auth.Drivers = out
		}
	}
	if v := os.Getenv("FILEX_AUTH_RECOVERY_LOGIN"); v != "" {
		c.Auth.RecoveryLogin = !(v == "0" || strings.EqualFold(v, "false") || strings.EqualFold(v, "no") || strings.EqualFold(v, "off"))
	}
	if v := getenvFirst("FILEX_OIDC_ISSUER", "FILEX_AUTH_OIDC_ISSUER"); v != "" {
		c.Auth.OIDC.Issuer = v
	}
	if v := getenvFirst("FILEX_OIDC_CLIENT_ID", "FILEX_AUTH_OIDC_CLIENT_ID"); v != "" {
		c.Auth.OIDC.ClientID = v
	}
	if v := getenvFirst("FILEX_OIDC_CLIENT_SECRET", "FILEX_AUTH_OIDC_CLIENT_SECRET"); v != "" {
		c.Auth.OIDC.ClientSecret = v
	}
	if v := getenvFirst("FILEX_OIDC_REDIRECT_URL", "FILEX_AUTH_OIDC_REDIRECT_URL"); v != "" {
		c.Auth.OIDC.RedirectURL = v
	}
	if v := getenvFirst("FILEX_OIDC_ROLE_CLAIM", "FILEX_AUTH_OIDC_ROLE_CLAIM"); v != "" {
		c.Auth.OIDC.RoleClaim = v
	}
	if v := getenvFirst("FILEX_OIDC_ADMIN_GROUP", "FILEX_AUTH_OIDC_ADMIN_GROUP"); v != "" {
		c.Auth.OIDC.AdminGroup = v
	}
	if v := getenvFirst("FILEX_OIDC_EXTRA_SCOPES", "FILEX_AUTH_OIDC_EXTRA_SCOPES"); v != "" {
		c.Auth.OIDC.ExtraScopes = v
	}
	if v := getenvFirst("FILEX_OIDC_AUTO_REDIRECT", "FILEX_AUTH_OIDC_AUTO_REDIRECT"); v != "" {
		c.Auth.OIDC.AutoRedirect = v == "1" || strings.EqualFold(v, "true")
	}
	if v := getenvFirst("FILEX_OIDC_LOGOUT", "FILEX_AUTH_OIDC_LOGOUT"); v != "" {
		c.Auth.OIDC.Logout = v
	}
	if v := os.Getenv("FILEX_OS_LOGIN_EMAIL_TOKEN"); v != "" {
		c.Auth.LoginEmailToken = v
	}
	if v := os.Getenv("FILEX_AUTH_RETURN_ORIGINS"); strings.TrimSpace(v) != "" {
		c.Auth.ReturnOrigins = returnto.Split(v)
	}
	if b, ok := envBool("FILEX_OIDC_AUTO_CREATE"); ok {
		c.Auth.OIDC.AutoCreate = &b
	}
	if v := os.Getenv("FILEX_OIDC_ALLOWED_GROUPS"); v != "" {
		c.Auth.OIDC.AllowedGroups = v
	}
	if b, ok := envBool("FILEX_OIDC_TRUST_EMAIL"); ok {
		c.Auth.OIDC.TrustEmail = &b
	}
	if b, ok := envBool("FILEX_LDAP_AUTO_CREATE"); ok {
		c.Auth.LDAP.AutoCreate = &b
	}
	if v := os.Getenv("FILEX_LDAP_ALLOWED_GROUPS"); v != "" {
		c.Auth.LDAP.AllowedGroups = v
	}
	if v := os.Getenv("FILEX_LDAP_GROUP_ATTR"); v != "" {
		c.Auth.LDAP.GroupAttr = v
	}
	if b, ok := envBool("FILEX_LDAP_SHOW_REFUSAL_REASON"); ok {
		c.Auth.LDAP.ShowRefusalReason = b
	}
	if b, ok := envBool("FILEX_HEADER_AUTO_CREATE"); ok {
		c.Auth.Header.AutoCreate = &b
	}
	if v := os.Getenv("FILEX_HEADER_ALLOWED_GROUPS"); v != "" {
		c.Auth.Header.AllowedGroups = v
	}
	if v := os.Getenv("FILEX_ONLYOFFICE_URL"); v != "" {
		c.ExternalServices.OnlyOffice.URL = v
	}
	if v := os.Getenv("FILEX_ONLYOFFICE_CALLBACK_URL"); v != "" {
		c.ExternalServices.OnlyOffice.CallbackURL = v
	}
	if v := os.Getenv("FILEX_ONLYOFFICE_INTERNAL_URL"); strings.TrimSpace(v) != "" {
		c.ExternalServices.OnlyOffice.InternalURL = envServiceURL("FILEX_ONLYOFFICE_INTERNAL_URL", v)
	}
	if v := os.Getenv("FILEX_ONLYOFFICE_FRAME_ORIGIN"); strings.TrimSpace(v) != "" {
		c.ExternalServices.OnlyOffice.FrameOrigin = strings.TrimSpace(v)
	}
	if v := os.Getenv("FILEX_ONLYOFFICE_JWT"); v != "" {
		c.ExternalServices.OnlyOffice.JWTSecret = v
	}
	if v := os.Getenv("FILEX_ONLYOFFICE_LANG"); strings.TrimSpace(v) != "" {
		c.ExternalServices.OnlyOffice.EditorLang = strings.TrimSpace(v)
	}
	if v := os.Getenv("FILEX_DRAWIO_URL"); v != "" {
		c.ExternalServices.Drawio.URL = v
	}
	if v := os.Getenv("FILEX_DRAWIO_INTERNAL_URL"); strings.TrimSpace(v) != "" {
		c.ExternalServices.Drawio.InternalURL = envServiceURL("FILEX_DRAWIO_INTERNAL_URL", v)
	}
	if v := os.Getenv("FILEX_SYNC_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			c.Sync.DefaultInterval = d
		} else {
			// Silently keeping the default is how a typo becomes "the setting
			// does not work". Say so once, at boot.
			slog.Warn("config: FILEX_SYNC_INTERVAL is not a Go duration; keeping default",
				slog.String("value", v), slog.String("default", c.Sync.DefaultInterval.String()))
		}
	}
	if v := strings.TrimSpace(os.Getenv("FILEX_CATALOGUE_REPAIR")); v != "" {
		c.Sync.CatalogueRepair = v
	}
	// FILEX_SYNC_WORKERS is intentionally NOT parsed — see SyncConfig.
	if v := os.Getenv("FILEX_THUMBS_SWEEP_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d >= 0 {
			c.Thumbs.SweepInterval = d
		} else {
			slog.Warn("config: FILEX_THUMBS_SWEEP_INTERVAL is not a Go duration; keeping default",
				slog.String("value", v))
		}
	}
	if v := os.Getenv("FILEX_THUMBS_URL_TTL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			c.Thumbs.URLTTL = d
		} else {
			slog.Warn("config: FILEX_THUMBS_URL_TTL is not a positive Go duration; keeping default",
				slog.String("value", v))
		}
	}
	if v := os.Getenv("FILEX_THUMBS_ENABLED"); v != "" {
		c.Thumbs.Enabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_SEARCH_ENABLED"); v != "" {
		c.Search.Enabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_SEARCH_CONTENT"); v != "" {
		c.Search.Content = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_SEARCH_AUTO_REBUILD"); v != "" {
		c.Search.AutoRebuild = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_SEARCH_CONTENT_MAX"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			c.Search.ContentMaxBytes = n
		}
	}
	if v := os.Getenv("FILEX_SEARCH_MEMORY_PERCENT"); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "%"))); err == nil {
			c.Search.MemoryPercent = n
		} else {
			slog.Warn("config: FILEX_SEARCH_MEMORY_PERCENT is not a whole number; keeping the default",
				slog.String("value", v), slog.Int("default", DefaultMemoryPercent))
		}
	}
	if v := os.Getenv("FILEX_CORS_ALLOWED_ORIGINS"); v != "" {
		c.CORS.AllowedOrigins = strings.Split(v, ",")
	}
	if v := os.Getenv("FILEX_FRAME_ANCESTORS"); strings.TrimSpace(v) != "" {
		c.FrameAncestors = secheaders.Split(v)
	}
	if v := os.Getenv("FILEX_APP_UI_ORIGIN"); strings.TrimSpace(v) != "" {
		c.AppUIOrigin = strings.TrimSpace(v)
	}
	if v := os.Getenv("FILEX_QUEUE_DRIVER"); v != "" {
		c.Queue.Driver = v
	}
	if v := os.Getenv("FILEX_QUEUE_DSN"); v != "" {
		c.Queue.DSN = v
	}
	if v := os.Getenv("FILEX_QUEUE_WORKERS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.Queue.Workers = n
		}
	}
	if v := os.Getenv("FILEX_OPS_DELETE_WORKERS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.Ops.DeleteWorkers = n
		}
	}
	if b, ok := envBool("FILEX_STORAGE_TLS_SKIP_VERIFY"); ok {
		c.StorageTLS.SkipVerify = b
	}
	if v := os.Getenv("FILEX_QUEUE_ENABLED"); v != "" {
		c.Queue.Enabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_NOTIFY_ENABLED"); v != "" {
		c.Notify.Enabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_DAV"); v != "" {
		c.DAV.Enabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_SECRET_KEY"); v != "" {
		c.SecretKey = v
	}
	if v := os.Getenv("FILEX_TRUSTED_PROXIES"); v != "" {
		c.TrustedProxies = v
	}
	if v := os.Getenv("FILEX_S3"); v != "" {
		c.S3.Enabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_S3_DOMAIN"); v != "" {
		c.S3.Domain = strings.ToLower(strings.TrimSpace(v))
	}
	if v := os.Getenv("FILEX_SFTP"); v != "" {
		c.SFTP.Enabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_SFTP_ADDR"); v != "" {
		c.SFTP.Addr = strings.TrimSpace(v)
	}
	if v := os.Getenv("FILEX_SFTP_HOST_KEY_DIR"); v != "" {
		c.SFTP.HostKeyDir = strings.TrimSpace(v)
	}
	if v := os.Getenv("FILEX_SFTP_BANNER"); v != "" {
		c.SFTP.Banner = v
	}
	if v := os.Getenv("FILEX_FTPS"); v != "" {
		c.FTPS.Enabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_FTPS_ADDR"); v != "" {
		c.FTPS.Addr = strings.TrimSpace(v)
	}
	if v := os.Getenv("FILEX_FTPS_PUBLIC_HOST"); v != "" {
		c.FTPS.PublicHost = strings.TrimSpace(v)
	}
	if v := os.Getenv("FILEX_FTPS_PASV_MIN"); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			c.FTPS.PassivePortMin = n
		}
	}
	if v := os.Getenv("FILEX_FTPS_PASV_MAX"); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			c.FTPS.PassivePortMax = n
		}
	}
	if v := os.Getenv("FILEX_FTPS_CERT"); v != "" {
		c.FTPS.CertFile = strings.TrimSpace(v)
	}
	if v := os.Getenv("FILEX_FTPS_KEY"); v != "" {
		c.FTPS.KeyFile = strings.TrimSpace(v)
	}
	if b, ok := envBool("FILEX_FTPS_ALLOW_PLAIN"); ok {
		c.FTPS.AllowPlain = b
	}
	if v := os.Getenv("FILEX_FTPS_BANNER"); v != "" {
		c.FTPS.Banner = v
	}
	if v := os.Getenv("FILEX_NFS"); v != "" {
		c.NFS.Enabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_NFS_ADDR"); v != "" {
		c.NFS.Addr = strings.TrimSpace(v)
	}
	// ── updates ──
	// AUTO_UPGRADE is the friendly shorthand people reach for; it selects the
	// patch policy (z moves by itself, y and x are announced). An explicit
	// FILEX_UPDATE_POLICY set afterwards wins, so the precise knob always
	// overrides the shorthand.
	if v := os.Getenv("AUTO_UPGRADE"); v != "" {
		if v == "1" || strings.EqualFold(v, "true") {
			c.Update.Policy = "patch"
		} else {
			c.Update.Policy = "manual"
		}
	}
	if v := os.Getenv("FILEX_UPDATE_CHECK"); v != "" {
		c.Update.Enabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_UPDATE_POLICY"); v != "" {
		c.Update.Policy = v
	}
	if v := os.Getenv("FILEX_UPDATE_CHANNEL"); v != "" {
		c.Update.Channel = v
	}
	if v := os.Getenv("FILEX_UPDATE_MANIFEST_URL"); v != "" {
		c.Update.ManifestURL = v
	}
	if v := os.Getenv("FILEX_UPDATE_WINDOW"); v != "" {
		c.Update.Window = v
	}
	if v := os.Getenv("FILEX_UPDATE_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			c.Update.Interval = d
		}
	}
	if v := strings.TrimSpace(os.Getenv("FILEX_UPDATE_KEEP_BACKUPS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			c.Update.KeepBackups = n
		} else {
			// Read as "keep them all": a typing error must not delete anything.
			c.Update.KeepBackups = 0
			slog.Warn("FILEX_UPDATE_KEEP_BACKUPS is not a number of copies; all of them are kept", "value", v)
		}
	}
	if v := os.Getenv("FILEX_WEBHOOK_URL"); v != "" {
		c.Notify.WebhookURL = v
	}
	if v := os.Getenv("FILEX_WEBHOOK_TOKEN"); v != "" {
		c.Notify.WebhookToken = v
	}
	if v := os.Getenv("FILEX_WEBHOOK_LANG"); v != "" {
		c.Notify.WebhookLang = strings.TrimSpace(v)
	}
	if v := os.Getenv("FILEX_PUSH_ENABLED"); v != "" {
		c.Notify.Push.Enabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_PUSH_SUBJECT"); v != "" {
		c.Notify.Push.Subject = strings.TrimSpace(v)
	}
	if v := os.Getenv("FILEX_PUSH_HOSTS"); v != "" {
		c.Notify.Push.Hosts = v
	}
	// ⚠ LookupEnv: set and empty is how the relay is switched off.
	if v, ok := os.LookupEnv("FILEX_APNS_RELAY_URL"); ok {
		c.Notify.Push.APNsRelay = strings.TrimSpace(v)
	}
	if v := os.Getenv("FILEX_DEMO_MODE"); v != "" {
		c.Demo.Mode = v == "1" || strings.EqualFold(v, "true")
	}
	// ⚠⚠ A demo instance hands an ADMIN account to strangers — that is what it
	// is for. Installing a storage plugin makes filex run an uploaded program
	// on the host, and the plugin API is admin-only, which on a demo means
	// "anybody". So demo mode turns the subsystem OFF unless the operator says
	// otherwise in so many words.
	//
	// Measured on the public demo 2026-08-19: the published credentials logged
	// in as role=admin and GET /api/admin/plugins answered 200. Nothing was
	// installed, but nothing was stopping it either. A default that depends on
	// the operator noticing this is not a default.
	if c.Demo.Mode && !pluginsSpoken {
		c.PluginsDisabled = true
	}
	if c.Demo.Mode && !appPluginsSpoken {
		c.AppPluginsDisabled = true
	}
	if v := os.Getenv("FILEX_DEMO_USER"); v != "" {
		c.Demo.User = v
	}
	if v := os.Getenv("FILEX_DEMO_PASS"); v != "" {
		c.Demo.Pass = v
	}

	// LDAP directory bind (previously YAML-only). Enable with
	// FILEX_AUTH_DRIVERS=local,ldap.
	if v := os.Getenv("FILEX_LDAP_URL"); v != "" {
		c.Auth.LDAP.URL = v
	}
	if v := os.Getenv("FILEX_LDAP_BIND_DN"); v != "" {
		c.Auth.LDAP.BindDN = v
	}
	if v := os.Getenv("FILEX_LDAP_BIND_PASSWORD"); v != "" {
		c.Auth.LDAP.BindPassword = v
	}
	if v := os.Getenv("FILEX_LDAP_BASE_DN"); v != "" {
		c.Auth.LDAP.BaseDN = v
	}
	if v := os.Getenv("FILEX_LDAP_USER_FILTER"); v != "" {
		c.Auth.LDAP.UserFilter = v
	}
	if v := os.Getenv("FILEX_LDAP_EMAIL_ATTR"); v != "" {
		c.Auth.LDAP.EmailAttr = v
	}
	if v := os.Getenv("FILEX_LDAP_START_TLS"); v != "" {
		c.Auth.LDAP.StartTLS = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_LDAP_CA_FILE"); v != "" {
		c.Auth.LDAP.CAFile = v
	}
	if v := os.Getenv("FILEX_LDAP_PROTOCOL_LOGIN"); v != "" {
		c.Auth.LDAP.ProtocolLogin = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_LDAP_PROVIDER"); v != "" {
		c.Auth.LDAP.Provider = v
	}
	if v := os.Getenv("FILEX_LDAP_GROUP_ATTR"); v != "" {
		c.Auth.LDAP.GroupAttr = v
	}
	if v := os.Getenv("FILEX_LDAP_GROUP_FILTER"); v != "" {
		c.Auth.LDAP.GroupFilter = v
	}
	if v := os.Getenv("FILEX_LDAP_GROUP_BASE_DN"); v != "" {
		c.Auth.LDAP.GroupBaseDN = v
	}
	if v := os.Getenv("FILEX_LDAP_SYNC_INTERVAL"); v != "" {
		c.Auth.LDAP.SyncInterval = v
	}
	if v := os.Getenv("FILEX_LDAP_SYNC_FILTER"); v != "" {
		c.Auth.LDAP.SyncFilter = v
	}
	if v := os.Getenv("FILEX_LDAP_SYNC_DISABLE_MISSING"); v != "" {
		c.Auth.LDAP.SyncDisableMissing = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_LDAP_SYNC_GROUPS"); v != "" {
		c.Auth.LDAP.SyncGroups = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FILEX_LDAP_SYNC_GROUP_FILTER"); v != "" {
		c.Auth.LDAP.SyncGroupFilter = v
	}
	if v := os.Getenv("FILEX_LDAP_EMAIL_DOMAINS"); v != "" {
		c.Auth.LDAP.EmailDomains = v
	}

	// Reverse-proxy header auth (previously YAML-only). Enable with
	// FILEX_AUTH_DRIVERS=proxy_header.
	if v := os.Getenv("FILEX_HEADER_EMAIL"); v != "" {
		c.Auth.Header.EmailHeader = v
	}
	if v := os.Getenv("FILEX_HEADER_ID"); v != "" {
		c.Auth.Header.IDHeader = v
	}
	if v := os.Getenv("FILEX_HEADER_GROUP"); v != "" {
		c.Auth.Header.GroupHeader = v
	}
	if v := os.Getenv("FILEX_HEADER_TRUSTED_IPS"); v != "" {
		parts := strings.Split(v, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		c.Auth.Header.TrustedIPs = out
	}
	if v := os.Getenv("FILEX_HEADER_ADMIN_GROUP"); v != "" {
		c.Auth.Header.AdminGroup = v
	}
	if v := os.Getenv("FILEX_HEADER_PROVIDER"); v != "" {
		c.Auth.Header.Provider = v
	}

	// ── Boot seeds (env → DB rows on first boot, only-if-absent) ──────
	if v := os.Getenv("FILEX_ADMIN_EMAIL"); v != "" {
		c.Seed.AdminEmail = v
	}
	if v := os.Getenv("FILEX_ADMIN_PASSWORD"); v != "" {
		c.Seed.AdminPassword = v
	}
	if v := os.Getenv("FILEX_SITE_NAME"); v != "" {
		c.Seed.SiteName = v
	}
	if v := os.Getenv("FILEX_TRASH_RETENTION_DAYS"); v != "" {
		c.Seed.TrashDays = v
	}
	if v := os.Getenv("FILEX_SMTP_HOST"); v != "" {
		c.Seed.SMTP.Host = v
	}
	if v := os.Getenv("FILEX_SMTP_PORT"); v != "" {
		c.Seed.SMTP.Port = v
	}
	if v := os.Getenv("FILEX_SMTP_USERNAME"); v != "" {
		c.Seed.SMTP.Username = v
	}
	if v := os.Getenv("FILEX_SMTP_PASSWORD"); v != "" {
		c.Seed.SMTP.Password = v
	}
	if v := os.Getenv("FILEX_SMTP_FROM"); v != "" {
		c.Seed.SMTP.From = v
	}
	if v := os.Getenv("FILEX_SMTP_TLS"); v != "" {
		c.Seed.SMTP.TLS = v
	}
	if v := os.Getenv("FILEX_DEFAULT_STORAGE_DRIVER"); v != "" {
		c.Seed.Storage.Driver = v
	}
	if v := os.Getenv("FILEX_DEFAULT_STORAGE_NAME"); v != "" {
		c.Seed.Storage.Name = v
	}
	if v := os.Getenv("FILEX_DEFAULT_STORAGE_MOUNT"); v != "" {
		c.Seed.Storage.MountPath = v
	}
	if v := os.Getenv("FILEX_DEFAULT_STORAGE_PATH"); v != "" {
		c.Seed.Storage.Path = v
	}
	if v := os.Getenv("FILEX_DEFAULT_STORAGE_CONFIG"); v != "" {
		c.Seed.Storage.Config = v
	}
	if v := os.Getenv("FILEX_DEFAULT_STORAGE_S3_BUCKET"); v != "" {
		c.Seed.Storage.Bucket = v
	}
	if v := os.Getenv("FILEX_DEFAULT_STORAGE_S3_PREFIX"); v != "" {
		c.Seed.Storage.Prefix = v
	}
	if v := os.Getenv("FILEX_DEFAULT_STORAGE_S3_ENDPOINT"); v != "" {
		c.Seed.Storage.Endpoint = v
	}
	if v := os.Getenv("FILEX_DEFAULT_STORAGE_S3_REGION"); v != "" {
		c.Seed.Storage.Region = v
	}
	if v := os.Getenv("FILEX_DEFAULT_STORAGE_S3_ACCESS_KEY"); v != "" {
		c.Seed.Storage.AccessKey = v
	}
	if v := os.Getenv("FILEX_DEFAULT_STORAGE_S3_SECRET_KEY"); v != "" {
		c.Seed.Storage.SecretKey = v
	}
	if v := os.Getenv("FILEX_DEFAULT_STORAGE_S3_PATH_STYLE"); v != "" {
		c.Seed.Storage.PathStyle = v == "1" || strings.EqualFold(v, "true")
	}
	if b, ok := envBool("FILEX_DEFAULT_STORAGE_RBAC_ENABLED"); ok {
		c.Seed.Storage.RBACEnabled = &b
	}
}

// envBool reads a boolean environment variable: ok is false when it is unset or
// empty, so an unset variable can keep a setting's own default.
func envBool(name string) (val, ok bool) {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return false, false
	}
	switch strings.ToLower(v) {
	case "0", "false", "no", "off":
		return false, true
	}
	return true, true
}

// TLS modes (FILEX_TLS_MODE).
const (
	// TLSModeProxy: a reverse proxy in front terminates TLS and issues the
	// certificates; filex answers its questions (/api/tls/ask,
	// /api/tls/certificate). The default, and what every install did before.
	TLSModeProxy = "proxy"
	// TLSModeACME: filex terminates TLS itself on TLS.Listen and issues
	// certificates from an ACME authority (Let's Encrypt by default).
	TLSModeACME = "acme"
)

// TLSConfig is who issues the certificates of the platform's and the
// tenants' addresses (docs/TENANT-ADMIN.md). A tenant's own certificate
// (brought on its domain) is served first either way.
type TLSConfig struct {
	// Mode is TLSModeProxy (default) or TLSModeACME.
	Mode string `yaml:"mode"`
	// Listen is where filex's own TLS server listens in acme mode (default
	// ":443"); HTTPListen the plain listener the HTTP-01 challenge and the
	// redirect to HTTPS answer on (default ":80", "off" for none).
	Listen     string `yaml:"listen"`
	HTTPListen string `yaml:"http_listen"`
	// ACMEEmail is the contact the ACME account is registered with.
	ACMEEmail string `yaml:"acme_email"`
	// ACMEDirectory is the ACME directory URL; empty = Let's Encrypt.
	ACMEDirectory string `yaml:"acme_directory"`
}

// ACME reports whether filex issues certificates itself.
func (t TLSConfig) ACME() bool { return t.Mode == TLSModeACME }

// MediaConfig is the apps' stream sessions (media:stream, task #385,
// internal/wasmplugin media.go): an app plays a file it was opened on, as it
// is or transcoded by this server's ffmpeg while the person watches. The
// five limits are instance settings (Admin → Settings → Plugins) the
// environment and this file seed; the render node is the operator's alone.
// The defaults are what a small machine (four Celeron cores, 8 GB) keeps up
// with: two transcodes at once, one per person.
type MediaConfig struct {
	// MaxTranscodes (FILEX_MEDIA_MAX_TRANSCODES, default 2) is how many
	// transcode sessions are open at once on the server; 0 switches
	// transcoding off (the file as it is still plays).
	MaxTranscodes int `yaml:"max_transcodes"`
	// MaxTranscodesPerUser (FILEX_MEDIA_MAX_TRANSCODES_PER_USER, default 1).
	MaxTranscodesPerUser int `yaml:"max_transcodes_per_user"`
	// MaxSessionsPerUser (FILEX_MEDIA_MAX_SESSIONS_PER_USER, default 8):
	// sessions of either mode one person holds.
	MaxSessionsPerUser int `yaml:"max_sessions_per_user"`
	// IdleTimeoutSeconds (FILEX_MEDIA_IDLE_TIMEOUT, default 300) ends a
	// session that delivered nothing this long.
	IdleTimeoutSeconds int `yaml:"idle_timeout_seconds"`
	// SessionTTLMinutes (FILEX_MEDIA_SESSION_TTL, default 240) is the
	// longest a session lives.
	SessionTTLMinutes int `yaml:"session_ttl_minutes"`
	// RenderDevice (FILEX_MEDIA_RENDER_DEVICE) is the render node a hardware
	// transcode uses: "" finds the first /dev/dri/renderD*, "off" uses no
	// hardware. Never an admin setting: it is a path filex opens.
	RenderDevice string `yaml:"render_device"`
}

// CoEditConfig is the editing-together relay (internal/coedit, task #189):
// the server half of an app interface's coedit.* bridge methods, for an app
// granted files:co-edit.
type CoEditConfig struct {
	// Enabled (FILEX_COEDIT, default on). Off: every coedit.* call answers
	// `unavailable` and an app edits alone.
	Enabled bool `yaml:"enabled"`
	// Dir (FILEX_COEDIT_DIR, default <data_dir>/coedit) keeps the sessions'
	// sealed blobs (the base document, images added while editing). Several
	// instances on one database must share it, like the upload staging dir.
	Dir string `yaml:"dir"`
	// MaxMembers (FILEX_COEDIT_MAX_MEMBERS, default 20) per session.
	MaxMembers int `yaml:"max_members"`
	// MaxLogMB (FILEX_COEDIT_MAX_LOG_MB, default 64): a session's sealed log.
	// Past it a member has to save, and the next opening starts afresh.
	MaxLogMB int `yaml:"max_log_mb"`
	// MaxBlobMB (FILEX_COEDIT_MAX_BLOB_MB, default 256): a session's blobs.
	MaxBlobMB int `yaml:"max_blob_mb"`
	// UnsavedDays (FILEX_COEDIT_UNSAVED_DAYS, default 30): how long a session
	// nobody is in keeps its unsaved changes for the next person who opens
	// the file.
	UnsavedDays int `yaml:"unsaved_days"`
}
