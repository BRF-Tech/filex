package config

import (
	"os"
	"testing"
)

func TestDefault(t *testing.T) {
	cfg := Default()
	if cfg.Listen == "" {
		t.Fatal("default listen empty")
	}
	if cfg.DB.Driver == "" {
		t.Fatal("default db.driver empty")
	}
}

func TestEnvOverride(t *testing.T) {
	t.Setenv("FILEX_LISTEN", "127.0.0.1:9999")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:9999" {
		t.Fatalf("env override failed: %s", cfg.Listen)
	}
	_ = os.Setenv // keep env import path
}

// FILEX_CATALOGUE_REPAIR (issue #383) reaches sync.catalogue_repair; it is
// checked where it is applied (storage.SetCatalogueRepairDefault, at start).
func TestCatalogueRepairEnv(t *testing.T) {
	t.Setenv("FILEX_CATALOGUE_REPAIR", " warn ")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Sync.CatalogueRepair != "warn" {
		t.Fatalf("FILEX_CATALOGUE_REPAIR: got %q", cfg.Sync.CatalogueRepair)
	}
	t.Setenv("FILEX_CATALOGUE_REPAIR", "")
	cfg, err = Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Sync.CatalogueRepair != "" {
		t.Fatalf("unset: got %q, want empty (the built-in default)", cfg.Sync.CatalogueRepair)
	}
}

// TestOIDCRedirectDefault — issuer + public URL are enough; the callback URL
// defaults automatically.
func TestOIDCRedirectDefault(t *testing.T) {
	t.Setenv("FILEX_PUBLIC_URL", "https://files.example.com")
	t.Setenv("FILEX_OIDC_ISSUER", "https://id.example.com/realms/main")
	t.Setenv("FILEX_OIDC_CLIENT_ID", "filex")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	want := "https://files.example.com/api/auth/oidc/callback"
	if cfg.Auth.OIDC.RedirectURL != want {
		t.Fatalf("redirect default: got %q want %q", cfg.Auth.OIDC.RedirectURL, want)
	}
}

// TestSSOFirstCookieDomainDefaults — both knobs default to off/empty so an
// existing install's behavior does not change.
func TestSSOFirstCookieDomainDefaults(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Auth.OIDC.AutoRedirect {
		t.Fatal("oidc auto_redirect must default to false")
	}
	if cfg.CookieDomain != "" {
		t.Fatalf("cookie_domain must default to empty, got %q", cfg.CookieDomain)
	}
}

// TestSSOFirstCookieDomainEnv — FILEX_OIDC_AUTO_REDIRECT (both prefixes) +
// FILEX_COOKIE_DOMAIN land on the config.
func TestSSOFirstCookieDomainEnv(t *testing.T) {
	t.Setenv("FILEX_OIDC_AUTO_REDIRECT", "1")
	t.Setenv("FILEX_COOKIE_DOMAIN", ".example.com")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Auth.OIDC.AutoRedirect {
		t.Fatal("FILEX_OIDC_AUTO_REDIRECT=1 not applied")
	}
	if cfg.CookieDomain != ".example.com" {
		t.Fatalf("cookie domain: %q", cfg.CookieDomain)
	}

	t.Setenv("FILEX_OIDC_AUTO_REDIRECT", "")
	t.Setenv("FILEX_AUTH_OIDC_AUTO_REDIRECT", "true")
	cfg, err = Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Auth.OIDC.AutoRedirect {
		t.Fatal("legacy FILEX_AUTH_OIDC_AUTO_REDIRECT=true not applied")
	}

	t.Setenv("FILEX_AUTH_OIDC_AUTO_REDIRECT", "")
	t.Setenv("FILEX_OIDC_AUTO_REDIRECT", "0")
	cfg, err = Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Auth.OIDC.AutoRedirect {
		t.Fatal("FILEX_OIDC_AUTO_REDIRECT=0 must stay off")
	}
}

// TestOIDCLogoutEnv — signing out ends the IdP's session too (RP-initiated
// logout) unless the operator keeps it local; nonsense keeps the default.
func TestOIDCLogoutEnv(t *testing.T) {
	cases := []struct {
		env, legacy string
		local       bool
	}{
		{"", "", false},
		{"local", "", true},
		{"LOCAL", "", true},
		{"idp", "", false},
		{"sometimes", "", false},
		{"", "local", true},
	}
	for _, c := range cases {
		t.Setenv("FILEX_OIDC_LOGOUT", c.env)
		t.Setenv("FILEX_AUTH_OIDC_LOGOUT", c.legacy)
		cfg, err := Load("")
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.Auth.OIDC.LocalLogout(); got != c.local {
			t.Fatalf("FILEX_OIDC_LOGOUT=%q FILEX_AUTH_OIDC_LOGOUT=%q: local logout %v, want %v", c.env, c.legacy, got, c.local)
		}
	}
}

// TestSeedAndAuthEnv — the new seed + LDAP env vars land on the config.
func TestSeedAndAuthEnv(t *testing.T) {
	t.Setenv("FILEX_ADMIN_EMAIL", "boss@example.com")
	t.Setenv("FILEX_SMTP_HOST", "smtp.example.com")
	t.Setenv("FILEX_DEFAULT_STORAGE_DRIVER", "local")
	t.Setenv("FILEX_DEFAULT_STORAGE_PATH", "/srv/files")
	t.Setenv("FILEX_LDAP_URL", "ldaps://ldap.example.com")
	t.Setenv("FILEX_HEADER_EMAIL", "X-Auth-Email")
	t.Setenv("FILEX_HEADER_ID", "X-Auth-Id")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Seed.AdminEmail != "boss@example.com" {
		t.Fatalf("admin email: %q", cfg.Seed.AdminEmail)
	}
	if cfg.Seed.SMTP.Host != "smtp.example.com" {
		t.Fatalf("smtp host: %q", cfg.Seed.SMTP.Host)
	}
	if cfg.Seed.Storage.Driver != "local" || cfg.Seed.Storage.Path != "/srv/files" {
		t.Fatalf("storage seed: %+v", cfg.Seed.Storage)
	}
	if cfg.Auth.LDAP.URL != "ldaps://ldap.example.com" {
		t.Fatalf("ldap url: %q", cfg.Auth.LDAP.URL)
	}
	if cfg.Auth.Header.EmailHeader != "X-Auth-Email" {
		t.Fatalf("header email: %q", cfg.Auth.Header.EmailHeader)
	}
	if cfg.Auth.Header.IDHeader != "X-Auth-Id" {
		t.Fatalf("header id: %q", cfg.Auth.Header.IDHeader)
	}
}

// TestPluginEnv — the two plugin settings that existed in code long before
// anything set them.
//
// ⚠ This is the regression that matters more than the parsing: a repo-wide
// search once found FILEX_PLUGIN_TRUSTED_KEYS only inside the error message
// that told the operator to set it. Signature enforcement was written,
// documented and unreachable, because server.go never passed the field. A
// test that reads the env is the cheap half; the expensive half is that it
// fails loudly if the wiring is removed again.
func TestPluginEnv(t *testing.T) {
	t.Setenv("FILEX_PLUGIN_TRUSTED_KEYS", " aaaa , bbbb ,, cccc ")
	t.Setenv("FILEX_PLUGIN_MAX_INFLIGHT", "3")
	t.Setenv("FILEX_PLUGIN_CONFORMANCE", "WARN")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if got := len(cfg.PluginTrustedKeys); got != 3 {
		t.Fatalf("trusted keys: want 3, got %d (%v)", got, cfg.PluginTrustedKeys)
	}
	if cfg.PluginTrustedKeys[0] != "aaaa" || cfg.PluginTrustedKeys[2] != "cccc" {
		t.Fatalf("keys not trimmed: %v", cfg.PluginTrustedKeys)
	}
	if cfg.PluginMaxInFlight != 3 {
		t.Fatalf("max in flight: want 3, got %d", cfg.PluginMaxInFlight)
	}
	if cfg.PluginConformance != "warn" {
		t.Fatalf("conformance: want warn, got %q", cfg.PluginConformance)
	}
}

// FILEX_PLUGIN_LOOPBACK_SOURCES is off unless it says 1/true: it opens this
// machine to plugin downloads, which only development and tests want.
func TestPluginLoopbackSourcesEnv(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PluginLoopbackSources {
		t.Fatal("off by default")
	}
	for v, want := range map[string]bool{"1": true, "true": true, "TRUE": true, "0": false, "yes": false} {
		t.Setenv("FILEX_PLUGIN_LOOPBACK_SOURCES", v)
		cfg, err := Load("")
		if err != nil {
			t.Fatal(err)
		}
		if cfg.PluginLoopbackSources != want {
			t.Fatalf("%q: got %v, want %v", v, cfg.PluginLoopbackSources, want)
		}
	}
}

// TestPluginEnvRejectsNonsense — a ceiling of zero or garbage keeps the
// default rather than silently allowing no concurrent operation at all.
func TestPluginEnvRejectsNonsense(t *testing.T) {
	for _, v := range []string{"0", "-4", "many"} {
		t.Setenv("FILEX_PLUGIN_MAX_INFLIGHT", v)
		cfg, err := Load("")
		if err != nil {
			t.Fatal(err)
		}
		if cfg.PluginMaxInFlight != 0 {
			t.Fatalf("%q should not set a ceiling, got %d", v, cfg.PluginMaxInFlight)
		}
	}
}

// TestDemoModeTurnsPluginsOff — the default that a live measurement forced.
//
// A demo instance publishes an ADMIN login (that is the point of a demo), and
// the plugin API is admin-only, so on a demo "admin-only" means "anybody".
// Installing a plugin makes filex execute an uploaded program on the host.
// Measured on the public demo 2026-08-19: the published credentials logged in
// as role=admin and GET /api/admin/plugins answered 200.
//
// So demo mode turns the subsystem off — and an operator who genuinely wants
// plugins in a demo has to say so, rather than the safe state depending on
// somebody noticing.
func TestDemoModeTurnsPluginsOff(t *testing.T) {
	t.Setenv("FILEX_DEMO_MODE", "true")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.PluginsDisabled {
		t.Fatal("a demo instance must not offer the plugin API: it is admin-only, and its admin is public")
	}
}

func TestDemoModePluginsCanBeForcedOn(t *testing.T) {
	// Explicit beats implicit — but it has to be explicit.
	t.Setenv("FILEX_DEMO_MODE", "true")
	t.Setenv("FILEX_PLUGINS_DISABLED", "0")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PluginsDisabled {
		t.Fatal("an operator setting FILEX_PLUGINS_DISABLED=0 in a demo means it")
	}
}

func TestPluginsOnByDefaultWithoutDemo(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PluginsDisabled {
		t.Fatal("plugins are on by default on an ordinary instance")
	}
}

// TestSearchAutoRebuildKillSwitch — the index repairs itself on startup
// when it was written by an older document schema, and this is the way to
// stop it. Default on: v0.29.0 shipped the opposite default and its
// improvement never reached a single existing installation.
func TestSearchAutoRebuildKillSwitch(t *testing.T) {
	if !Default().Search.AutoRebuild {
		t.Fatal("search.auto_rebuild must default to on")
	}
	t.Setenv("FILEX_SEARCH_AUTO_REBUILD", "0")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Search.AutoRebuild {
		t.Fatal("FILEX_SEARCH_AUTO_REBUILD=0 must switch the automatic rebuild off")
	}
	t.Setenv("FILEX_SEARCH_AUTO_REBUILD", "true")
	cfg, err = Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Search.AutoRebuild {
		t.Fatal("FILEX_SEARCH_AUTO_REBUILD=true must switch it back on")
	}
}

// FILEX_APP_STORE_URLS given any value is an allow list - also " , ", which
// names no store and so admits none; unset, it is not (store review, second
// round, Y6).
func TestAppStoreURLsSetEvenWhenItNamesNoStore(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AppStoreURLsSet {
		t.Fatal("unset by default")
	}
	for v, n := range map[string]int{" , ": 0, ",": 0, "   ": 0, "https://a.example, https://b.example": 2} {
		t.Setenv("FILEX_APP_STORE_URLS", v)
		cfg, err := Load("")
		if err != nil {
			t.Fatal(err)
		}
		if !cfg.AppStoreURLsSet || len(cfg.AppStoreURLs) != n {
			t.Fatalf("%q: set=%v entries=%v, want set with %d", v, cfg.AppStoreURLsSet, cfg.AppStoreURLs, n)
		}
	}
}

// The vault level (encryption level 3, docs/E2E-VAULT-FORMAT.md) is off until
// it works end to end: FILEX_E2E_VAULT turns it on, and back off.
func TestE2EVaultIsOffUnlessAsked(t *testing.T) {
	if Default().E2EVault {
		t.Fatal("the vault must default to off")
	}
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.E2EVault {
		t.Fatal("no variable: the vault stays off")
	}
	t.Setenv("FILEX_E2E_VAULT", "1")
	cfg, err = Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.E2EVault {
		t.Fatal("FILEX_E2E_VAULT=1 must turn the vault on")
	}
	t.Setenv("FILEX_E2E_VAULT", "false")
	cfg, err = Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.E2EVault {
		t.Fatal("FILEX_E2E_VAULT=false must turn it off again")
	}
}

// TestSeedStorageRBACEnv - task #381: FILEX_DEFAULT_STORAGE_RBAC_ENABLED is the
// seeded storage's per-item access control; unset leaves it to the default of
// every new storage (on).
//
// Break: drop the envBool line from applyEnv - false never reaches the seed.
func TestSeedStorageRBACEnv(t *testing.T) {
	t.Setenv("FILEX_DEFAULT_STORAGE_RBAC_ENABLED", "")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Seed.Storage.RBACEnabled != nil {
		t.Fatalf("unset: want nil (the default of every new storage), got %v", *cfg.Seed.Storage.RBACEnabled)
	}
	for v, want := range map[string]bool{"false": false, "0": false, "off": false, "true": true, "1": true} {
		t.Setenv("FILEX_DEFAULT_STORAGE_RBAC_ENABLED", v)
		cfg, err := Load("")
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Seed.Storage.RBACEnabled == nil || *cfg.Seed.Storage.RBACEnabled != want {
			t.Fatalf("FILEX_DEFAULT_STORAGE_RBAC_ENABLED=%s: got %v, want %v", v, cfg.Seed.Storage.RBACEnabled, want)
		}
	}
}
