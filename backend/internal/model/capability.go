package model

import "time"

// Capabilities is the runtime feature snapshot returned by /api/capabilities.
// The frontend uses this to enable/disable UI affordances.
type Capabilities struct {
	// Storage write operations.
	Upload  bool `json:"upload"`
	Move    bool `json:"move"`
	Copy    bool `json:"copy"`
	Delete  bool `json:"delete"`
	Mkdir   bool `json:"mkdir"`
	Presign bool `json:"presign"` // browser-direct uploads

	// Search & versioning.
	Search   bool `json:"search"`
	Versions bool `json:"versions"`

	// Thumbnail backends present in the runtime.
	Thumbs ThumbCapabilities `json:"thumbs"`

	// OCR reports whether the optional `tesseract` binary was found
	// (FILEX_TESSERACT_BIN or $PATH) — image text extraction for the
	// content search index (v0.2 "Bul").
	OCR bool `json:"ocr"`

	// Antivirus reports whether async upload scanning (v0.4 "Koru") is both
	// switched on and reachable-in-principle: the `antivirus.enabled`
	// setting is true AND either a scanner binary resolved or a clamd
	// address is configured.
	//
	// ⚠ It does not mean clamd ANSWERED. Reachability costs a network
	// round-trip and is probed where an operator is waiting for the answer
	// (GET /api/admin/protection), not on every capabilities fetch.
	Antivirus bool `json:"antivirus"`

	// AntivirusMode names HOW ClamAV is reached — "binary" (an executable on
	// filex's $PATH) or "daemon" (clamd over TCP / a unix socket); empty when
	// Antivirus is false. Two very different deployments produce the same
	// green light, and the person looking at it has to know which one
	// answered before they can debug it.
	AntivirusMode string `json:"antivirus_mode,omitempty"`

	// Per-storage capability probe — keyed by storage ID (string for JSON).
	Storage map[string]StorageCapabilities `json:"storage,omitempty"`

	// Plug-and-play external services.
	External map[string]ExternalServiceState `json:"external"`

	// Backend-effective limits.
	MaxUploadSize int64 `json:"max_upload_size"`
	ChunkSize     int64 `json:"chunk_size"`

	// Driver inventory (UI uses these to render the right login form,
	// drop-down for storage create wizard, etc.). Frontend has matching
	// defaults in stores/capabilities.ts so a missing field never
	// crashes a caller.
	AuthDrivers    []string `json:"auth_drivers"`
	StorageDrivers []string `json:"storage_drivers"`
	DBDriver       string   `json:"db_driver"`
	SearchEnabled  bool     `json:"search_enabled"`

	// OIDCAutoRedirect tells the login page to start the OIDC flow
	// immediately instead of showing the password form (SSO-first
	// installs, FILEX_OIDC_AUTO_REDIRECT). The form stays reachable via
	// ?local=1.
	OIDCAutoRedirect bool `json:"oidc_auto_redirect"`

	// AuthRecoveryLogin is true when password sign-in is off (no `local`
	// driver) but the bootstrap administrator may still use it, for recovery.
	// The login page then keeps the password form behind a recovery link
	// instead of hiding it altogether.
	AuthRecoveryLogin bool `json:"auth_recovery_login"`

	// Build metadata.
	Version string `json:"version"`
	Build   string `json:"build"`

	// Demo-mode toggles a public landing on Login.vue with an "Open
	// the demo" CTA that auto-submits the supplied creds.
	DemoMode bool   `json:"demo_mode"`
	DemoUser string `json:"demo_user,omitempty"`
	// DemoPass is the password that CTA submits (FILEX_DEMO_PASS). It is
	// emitted ONLY when DemoMode is on, where the credentials are published
	// on the landing page anyway - that is what a demo is. Without it the
	// button hardcodes "demo" and an operator who changes the password
	// breaks the button while believing they secured the instance.
	DemoPass string `json:"demo_pass,omitempty"`

	// DefaultLocale, when set (FILEX_DEFAULT_LOCALE), pins the initial UI
	// language for users who haven't picked one — overriding browser detection.
	DefaultLocale string `json:"default_locale,omitempty"`

	// DefaultOpenTrigger is "single" when the administrator made one click
	// the default for people who chose nothing; absent otherwise.
	DefaultOpenTrigger string `json:"default_open_trigger,omitempty"`

	// AppPlugins says whether in-process WebAssembly app plugins are on
	// (internal/wasmplugin). When Enabled is false the explorer makes no
	// plugin calls at all.
	AppPlugins AppPluginsCapabilities `json:"app_plugins"`
}

// AppPluginsCapabilities is the app-plugin block of the snapshot.
type AppPluginsCapabilities struct {
	Enabled bool `json:"enabled"`
	// Engines lists which heavy engines (ffmpeg, imagemagick, …) a plugin
	// may be handed on this host — informational for the admin panel.
	Engines map[string]bool `json:"engines,omitempty"`
}

// StorageCapabilities describes a single backend's optional features. Used
// by the frontend to decide whether to show the chunked upload UI, the
// browser-direct upload button, or the live event indicator.
type StorageCapabilities struct {
	Read bool `json:"read"`
	// Range reports ranged reads — the download endpoint answers 206 /
	// Content-Range for this storage instead of whole-object only.
	Range     bool `json:"range"`
	Write     bool `json:"write"`
	Move      bool `json:"move"`
	Copy      bool `json:"copy"`
	Delete    bool `json:"delete"`
	Mkdir     bool `json:"mkdir"`
	Presign   bool `json:"presign"`
	Multipart bool `json:"multipart"`
	Events    bool `json:"events"`
}

// ThumbCapabilities indicates which media types can be thumbnailed.
type ThumbCapabilities struct {
	Image       bool `json:"image"`
	ImageMagick bool `json:"imagemagick"` // `magick`/`convert` binary present
	// HEIC: that ImageMagick DECODES a HEIC photo, measured by drawing a
	// sample (enginebin.HEIC), not inferred from ImageMagick being there:
	// libheif can be present without its HEVC decoder plugin (Ubuntu 24.04).
	HEIC   bool `json:"heic"`
	Video  bool `json:"video"`
	Audio  bool `json:"audio"`
	PDF    bool `json:"pdf"`
	Office bool `json:"office"`
	SVG    bool `json:"svg"`
}

// ExternalServiceState describes a plug-and-play integration's runtime status.
type ExternalServiceState struct {
	Enabled   bool       `json:"enabled"`
	URL       string     `json:"url,omitempty"`
	State     string     `json:"state"` // "ok", "unreachable", "unauthorized", "disabled"
	LastCheck *time.Time `json:"last_check,omitempty"`
	// Detail says what the probe saw when it did not get a healthy answer:
	// the HTTP status, a timeout, or the connection error (issue #17).
	// "unreachable" alone sent an operator to the network when the answer was
	// a 502 from the service's own web server.
	Detail string `json:"detail,omitempty"`
}
