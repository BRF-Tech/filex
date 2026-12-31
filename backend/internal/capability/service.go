// Package capability probes runtime feature availability — both binary
// tools (ffmpeg, gs, imagemagick, rsvg) and external HTTP services
// (OnlyOffice, Drawio).
//
// Results are cached so the /api/capabilities endpoint is cheap: 1h after
// a fully-successful probe round, but only 2 minutes when any external
// probe failed — a transient outage must not pin an "unreachable" banner
// in the UI for a whole hour.
package capability

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/antivirus"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/enginebin"
	"github.com/brf-tech/filex/backend/internal/external"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/search/extract"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// Service answers /api/capabilities and persists external_services state.
type Service struct {
	store db.Store

	mu              sync.RWMutex
	cached          *model.Capabilities
	until           time.Time
	storageResolver func(int64) (storage.Driver, error)

	// Asymmetric cache TTLs (fields so tests can shorten them): a snapshot
	// where every enabled external probe succeeded lives okTTL (1h); one
	// with any failed probe lives only failTTL (30s) so the next Get
	// re-probes soon and a transient outage clears itself quickly.
	okTTL   time.Duration
	failTTL time.Duration

	// Static fields filled by the bootstrap that don't need probing.
	authDrivers      []string
	storageDrivers   []string
	dbDriver         string
	searchEnabled    bool
	version          string
	build            string
	demoMode         bool
	demoUser         string
	demoPass         string
	defaultLocale    string
	oidcAutoRedirect bool
	recoveryLogin    bool
	singleClickOpen  bool
	appPlugins       model.AppPluginsCapabilities
	// appPluginEngines answers AppPlugins.Engines at every refresh: the
	// office engine comes and goes with the document server's configuration
	// (0.50), which an administrator changes without a restart.
	appPluginEngines func(context.Context) map[string]bool
	// envSecrets are the services whose secret the environment gives
	// (external.EnvSecrets): configured with no secret stored.
	envSecrets map[string]bool
}

// SetEnvSecrets records the secrets the environment gives, by service name
// (external.EnvSecrets): such a service has its secret though its row stores
// none, since 0.68 never stores the environment's.
func (s *Service) SetEnvSecrets(env map[string]string) {
	m := map[string]bool{}
	for k, v := range env {
		if v != "" {
			m[k] = true
		}
	}
	s.mu.Lock()
	s.envSecrets = m
	s.cached = nil
	s.mu.Unlock()
}

// hasSecret reports whether the service name has a secret: one stored on its
// row, or one the environment gives.
func (s *Service) hasSecret(name, stored string) bool {
	if stored != "" {
		return true
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.envSecrets[name]
}

// New constructs a Service.
func New(store db.Store) *Service {
	return &Service{
		store: store,
		okTTL: time.Hour,
		// A negative verdict is shown to every client for this long. Keep it
		// short: one slow probe must not hide the editor for minutes.
		failTTL: 30 * time.Second,
	}
}

// SetStaticInventory wires the boot-time-known fields into the
// Capabilities response. Safe to call once before the first Get().
func (s *Service) SetStaticInventory(
	authDrivers, storageDrivers []string,
	dbDriver string,
	searchEnabled bool,
	version, build string,
	demoMode bool, demoUser, demoPass string,
	defaultLocale string,
	oidcAutoRedirect bool,
) {
	s.mu.Lock()
	s.authDrivers = append(s.authDrivers[:0], authDrivers...)
	s.storageDrivers = append(s.storageDrivers[:0], storageDrivers...)
	s.dbDriver = dbDriver
	s.searchEnabled = searchEnabled
	s.version = version
	s.build = build
	s.demoMode = demoMode
	s.demoUser = demoUser
	s.demoPass = demoPass
	s.defaultLocale = defaultLocale
	s.oidcAutoRedirect = oidcAutoRedirect
	s.cached = nil
	s.mu.Unlock()
}

// SetAuthDrivers records the sign-in methods the login page offers. The
// Identity providers page changes them without a restart
// (internal/authsetup), so this is set on every swap, not only at boot.
func (s *Service) SetAuthDrivers(names []string) {
	s.mu.Lock()
	s.authDrivers = append(s.authDrivers[:0], names...)
	s.cached = nil
	s.mu.Unlock()
}

// SetRecoveryLogin records whether recovery sign-in is active (see
// model.Capabilities.AuthRecoveryLogin).
func (s *Service) SetRecoveryLogin(on bool) {
	s.mu.Lock()
	s.recoveryLogin = on
	s.cached = nil
	s.mu.Unlock()
}

// SetAppPlugins records the app-plugin runtime state for the snapshot.
func (s *Service) SetAppPlugins(v model.AppPluginsCapabilities) {
	s.mu.Lock()
	s.appPlugins = v
	s.cached = nil
	s.mu.Unlock()
}

// SetAppPluginEngines wires the live engine map of the app-plugin runtime
// (wasmplugin.Registry.Engines): read at every refresh rather than once at
// boot, so connecting OnlyOffice shows the office engine without a restart.
func (s *Service) SetAppPluginEngines(fn func(context.Context) map[string]bool) {
	s.mu.Lock()
	s.appPluginEngines = fn
	s.cached = nil
	s.mu.Unlock()
}

// AttachStorageResolver wires the resolver used for per-storage capability
// probes. Optional — when nil the response omits the per-storage map.
func (s *Service) AttachStorageResolver(resolver func(int64) (storage.Driver, error)) {
	s.mu.Lock()
	s.storageResolver = resolver
	s.cached = nil
	s.mu.Unlock()
}

// Get returns the current Capabilities snapshot, refreshing if the cache
// expired (okTTL after a clean probe round, failTTL when any external
// probe failed).
func (s *Service) Get(ctx context.Context) (*model.Capabilities, error) {
	s.mu.RLock()
	if s.cached != nil && time.Now().Before(s.until) {
		c := *s.cached
		s.mu.RUnlock()
		return &c, nil
	}
	s.mu.RUnlock()
	return s.refresh(ctx)
}

// Invalidate forces the next Get to re-probe.
func (s *Service) Invalidate() {
	s.mu.Lock()
	s.cached = nil
	s.mu.Unlock()
}

// ProbeExternal probes a single named external service immediately and
// returns its fresh state. The capability cache is invalidated as a side
// effect so the next /api/capabilities call sees the updated row.
func (s *Service) ProbeExternal(ctx context.Context, name string) (*model.ExternalServiceState, error) {
	es, err := s.store.GetExternalService(ctx, name)
	if err != nil {
		return nil, err
	}
	st := externalState(name, es.Enabled, es.URL, external.ServerAddress(es.URL, es.OptionsJSON), s.hasSecret(name, es.SecretEnc))
	_ = s.store.UpdateExternalServiceState(ctx, name, *st.LastCheck, st.State)
	s.Invalidate()
	return st, nil
}

// ProbeExternalValues probes a service at values that are NOT the stored
// row's - the admin page's unsaved form (issue #80: "Test now" tested the
// saved address, not the one in the box) - and stores nothing: the row's
// verdict stays about the row, and the configuration in force is untouched.
//
// internal is the form's internal address (GitHub #143): where the probe
// goes when it is set, url otherwise.
func (s *Service) ProbeExternalValues(name string, enabled bool, url, internal, secret string) *model.ExternalServiceState {
	probe := strings.TrimRight(strings.TrimSpace(internal), "/")
	if probe == "" {
		probe = url
	}
	return externalState(name, enabled, url, probe, secret != "")
}

// externalState is the one verdict both probes give. url is the service's
// configured (browser) address, which the state reports; probe is where the
// health check goes - the internal address when one is set (GitHub #143).
func externalState(name string, enabled bool, url, probe string, hasSecret bool) *model.ExternalServiceState {
	now := time.Now()
	st := &model.ExternalServiceState{
		Enabled:   enabled,
		URL:       url,
		LastCheck: &now,
	}
	switch {
	case !enabled:
		st.State = "disabled"
	case url == "":
		st.State = "unconfigured"
	case missingSecret(name, hasSecret):
		// ⚠ Reachable is not the same as configured. A Document Server with no
		// JWT secret on filex's side answers /healthcheck perfectly happily and
		// then refuses every editor session, which is how a green Test button
		// sat next to "OnlyOffice is not configured" in issue #17. Say the true
		// thing here rather than probing and calling it healthy.
		st.State = "unconfigured"
	default:
		if ok, detail := probeHTTPDetail(externalProbeURL(name, probe)); ok {
			st.State = "ok"
		} else {
			st.State = "unreachable"
			st.Detail = externalProbeHint(name, detail)
		}
	}
	return st
}

func (s *Service) refresh(ctx context.Context) (*model.Capabilities, error) {
	// ⚠⚠ A refresh is SHARED work: whatever it finds is what every caller
	// reads until the cache expires (okTTL, an hour). It must not run on the
	// context of the one request that happened to trigger it — a browser that
	// navigated away cancelled that request, ListExternalServices failed with
	// "context canceled", and `external` was cached EMPTY for an hour: no
	// ONLYOFFICE, no draw.io, for everybody (found by the v0.43.0 e2e suite,
	// 2026-09-22). Detached, with a bound of its own.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshBound)
	defer cancel()
	caps := &model.Capabilities{
		Upload:   true,
		Move:     true,
		Copy:     true,
		Delete:   true,
		Mkdir:    true,
		Search:   true,
		Versions: true,
		Presign:  false,
		Thumbs: model.ThumbCapabilities{
			Image: true,
		},
		External:      map[string]model.ExternalServiceState{},
		MaxUploadSize: 5 * 1024 * 1024 * 1024, // 5 GB default
		ChunkSize:     8 * 1024 * 1024,        // 8 MB default
	}
	// Static inventory wired from server bootstrap.
	s.mu.RLock()
	caps.AuthDrivers = append([]string(nil), s.authDrivers...)
	caps.StorageDrivers = append([]string(nil), s.storageDrivers...)
	caps.DBDriver = s.dbDriver
	caps.SearchEnabled = s.searchEnabled
	caps.Version = s.version
	caps.Build = s.build
	caps.DemoMode = s.demoMode
	caps.DemoUser = s.demoUser
	// The demo password rides along ONLY on a demo instance. On a normal
	// install this field stays empty, so a public capabilities response
	// never carries a password that means anything.
	if s.demoMode {
		caps.DemoPass = s.demoPass
	}
	caps.DefaultLocale = s.defaultLocale
	if s.singleClickOpen {
		caps.DefaultOpenTrigger = "single"
	}
	caps.OIDCAutoRedirect = s.oidcAutoRedirect
	caps.AuthRecoveryLogin = s.recoveryLogin
	caps.AppPlugins = s.appPlugins
	enginesFn := s.appPluginEngines
	s.mu.RUnlock()
	if enginesFn != nil && caps.AppPlugins.Enabled {
		caps.AppPlugins.Engines = enginesFn(ctx)
	}
	// ⚠⚠ The engines are enginebin's ONE answer — the same one Apps and the
	// converter read (wasmplugin.probeEngines). This block used to ask
	// `has("magick") || has("convert")` itself, and on Windows `convert` is
	// C:\Windows\System32\convert.exe, the disk converter: the About page
	// said "ImageMagick: OK" while Apps said it was not installed and the
	// converter greyed every ImageMagick format (release-candidate sweep,
	// 2026-09-21). Nothing here may probe a binary of its own again.
	engines := enginebin.Probe()
	caps.Thumbs.ImageMagick = engines.Has(enginebin.ImageMagick)
	// ⚠ HEIC is measured, not inferred from ImageMagick: libheif without its
	// HEVC decoder plugin (Ubuntu 24.04) lists HEIC and decodes none, and
	// 0.50 said "HEIC: yes" while every phone photo failed. enginebin.HEIC
	// draws a sample once (again when the binary changes); this reads that
	// cached answer, the same one the thumbnail pipeline reads.
	caps.Thumbs.HEIC = caps.Thumbs.ImageMagick && enginebin.HEIC().Decodes
	if engines.Has(enginebin.FFmpeg) {
		caps.Thumbs.Video = true
		caps.Thumbs.Audio = true
	}
	caps.Thumbs.PDF = engines.Has(enginebin.Ghostscript) || engines.Has(enginebin.Poppler)
	// SVG thumbnails are drawn by the built-in engine (thumb/svgwasm) on
	// every install; rsvg-convert is only its fallback.
	caps.Thumbs.SVG = true
	// Optional OCR for content search — resolution shared with the
	// extractor (FILEX_TESSERACT_BIN authoritative, else $PATH) so the
	// advertised flag and the actual pipeline can never disagree.
	caps.OCR = extract.TesseractBin() != ""
	// Optional ClamAV upload scanning (v0.4 "Koru") — same shared-resolution
	// pattern via internal/antivirus. ⚠ One call, antivirus.Resolve, answers
	// both "is it on" and "how is it reached", and it is the SAME call the
	// scan pipeline and the admin page make: the advertised flag cannot drift
	// from what actually scans, because there is nothing else to drift from.
	//
	// ⚠ Configured, not probed. In daemon mode this says an address is set
	// and parses; whether clamd answers is a network round-trip, made by
	// GET /api/admin/protection where an admin is waiting, not on every
	// capabilities fetch.
	avRes := antivirus.Resolve(ctx, s.store)
	caps.Antivirus = avRes.Available()
	if caps.Antivirus {
		caps.AntivirusMode = avRes.Mode
	}

	// External services from DB.
	probeFailed := false
	list, listErr := s.store.ListExternalServices(ctx)
	if listErr != nil {
		// A snapshot that could not read the table says nothing about the
		// services; keep it only as long as a failed probe (failTTL).
		probeFailed = true
		slog.Warn("capability: list external services", slog.String("err", listErr.Error()))
	}
	if listErr == nil {
		for _, es := range list {
			st := model.ExternalServiceState{
				Enabled:   es.Enabled,
				URL:       es.URL,
				State:     es.LastState,
				LastCheck: es.LastCheck,
			}
			if es.Enabled && es.URL != "" && missingSecret(es.Name, s.hasSecret(es.Name, es.SecretEnc)) {
				// Configured by halves — see ProbeExternal.
				st.State = "unconfigured"
				_ = s.store.UpdateExternalServiceState(ctx, es.Name, time.Now(), "unconfigured")
			} else if es.Enabled && es.URL != "" {
				if probeHTTP(externalProbeURL(es.Name, external.ServerAddress(es.URL, es.OptionsJSON))) {
					st.State = "ok"
					_ = s.store.UpdateExternalServiceState(ctx, es.Name, time.Now(), "ok")
				} else {
					st.State = "unreachable"
					probeFailed = true
					_ = s.store.UpdateExternalServiceState(ctx, es.Name, time.Now(), "unreachable")
				}
			} else {
				st.State = "disabled"
			}
			caps.External[es.Name] = st
			// Office thumbnails are drawn by the OnlyOffice document server
			// (thumb/office.go): there are office thumbnails exactly when it is
			// configured, the same test the editor and the pipeline make (a
			// URL and a secret). Reachable or not is the card's "state"; a
			// server that is down for a while is retried, not unconfigured.
			if es.Name == "onlyoffice" {
				caps.Thumbs.Office = es.Enabled && es.URL != "" && !missingSecret(es.Name, s.hasSecret(es.Name, es.SecretEnc))
			}
		}
	}

	// Or by the office engine an app brings (filex 0.57, server/
	// office_backends.go): the app runtime's `office` engine is available
	// exactly when one of the two back ends runs.
	if caps.AppPlugins.Engines["office"] {
		caps.Thumbs.Office = true
	}

	// Per-storage capability probe — opt-in via AttachStorageResolver.
	s.mu.RLock()
	resolver := s.storageResolver
	s.mu.RUnlock()
	if resolver != nil {
		caps.Storage = map[string]model.StorageCapabilities{}
		if storages, err := s.store.ListEnabledStorages(ctx); err == nil {
			for _, st := range storages {
				drv, err := resolver(st.ID)
				if err != nil {
					slog.Debug("capability: resolve storage", slog.String("name", st.Name), slog.String("err", err.Error()))
					continue
				}
				caps.Storage[strconv.FormatInt(st.ID, 10)] = probeStorage(drv)
				// If any backend supports presign, mark global presign too.
				if _, ok := drv.(storage.Presigner); ok {
					caps.Presign = true
				}
			}
		}
	}

	// Asymmetric TTL: a snapshot carrying a failed probe expires quickly so
	// a transient outage banners the UI for at most failTTL, not okTTL.
	ttl := s.okTTL
	if probeFailed {
		ttl = s.failTTL
	}
	s.mu.Lock()
	s.cached = caps
	s.until = time.Now().Add(ttl)
	s.mu.Unlock()
	return caps, nil
}

// probeStorage uses ComputeCapabilities (which uses interface assertions)
// plus the additional MultipartUploader / Watcher checks that need the
// driver's actual type.
func probeStorage(drv storage.Driver) model.StorageCapabilities {
	c := storage.ComputeCapabilities(drv)
	out := model.StorageCapabilities{
		Read:    c.Read,
		Range:   c.Range,
		Write:   c.Write,
		Move:    c.Move,
		Copy:    c.Copy,
		Delete:  c.Delete,
		Mkdir:   c.Mkdir,
		Presign: c.Presign,
		Events:  c.Watch,
	}
	if _, ok := drv.(storage.MultipartUploader); ok {
		out.Multipart = true
	}
	return out
}

// has reports whether bin is in $PATH.
func has(bin string) bool {
	_, err := exec.LookPath(bin)
	return err == nil
}

// externalSecretRequired names the services that need more than a URL before
// they can do anything. OnlyOffice signs every editor descriptor and every
// fetch URL with a shared HS256 secret; without it the integration is not
// configured, however reachable the Document Server is.
var externalSecretRequired = map[string]bool{"onlyoffice": true}

func missingSecret(name string, hasSecret bool) bool {
	return externalSecretRequired[name] && !hasSecret
}

// externalHealthPaths maps external service names to their dedicated
// health endpoints. Probing these instead of the app root avoids false
// "unreachable" verdicts from services whose root URL redirects or 4xxes
// while the service itself is healthy. Services without an entry (drawio)
// keep the raw-URL probe.
var externalHealthPaths = map[string]string{
	"onlyoffice": "/healthcheck",
	"convert":    "/healthz",
}

// externalProbeURL returns the URL to probe for the named service — the
// configured base URL joined with the service's health path when one is
// known. Trailing slashes on the base collapse so `http://x/` and
// `http://x` both yield `http://x/healthcheck`.
func externalProbeURL(name, rawURL string) string {
	p, ok := externalHealthPaths[name]
	if !ok {
		return rawURL
	}
	return strings.TrimRight(rawURL, "/") + p
}

// refreshBound is how long one capabilities refresh may take, its probes
// and the database reads and writes after them. What runs past it fails:
// a probe round that outlived it lost the verdicts it stored last and the
// storages' capabilities, and cached that for failTTL.
const refreshBound = 30 * time.Second

// probeTimeout is how long a health probe waits for an answer, its second
// attempt included. 5s leaves a Document Server room for a slow answer and a
// latency spike (3s did not: 2.7s spikes were seen, PR #138). The probes of
// a refresh run one after the other, at start before the server listens and
// whenever the cache expires, so a probe that may take longer multiplies:
// three silent services hold a refresh for 15s, half of refreshBound.
var probeTimeout = 5 * time.Second

// probeAttempts is how many times a probe asks before the service is
// declared unreachable. Only a quick failure is asked again, in the time the
// first attempt left: a refused or reset connection, an error status - a
// blip that a second look clears. An attempt that got no answer is not: it
// spent the whole of probeTimeout, and a second wait would only double how
// long a silent service holds the capabilities answer and the server's start.
const probeAttempts = 2

// probeHTTP returns true if the URL responds with 2xx within probeTimeout.
func probeHTTP(rawURL string) bool {
	ok, _ := probeHTTPDetail(rawURL)
	return ok
}

// probeHTTPDetail is probeHTTP that also says what it saw when the answer was
// not a healthy one: the status code, a timeout, or the connection error,
// and how many attempts it made when it made more than one. A quick failure
// is asked again before it becomes a cached negative verdict: one blip must
// not hide ONLYOFFICE for every client. The whole probe stays inside
// probeTimeout.
func probeHTTPDetail(rawURL string) (bool, string) {
	deadline := time.Now().Add(probeTimeout)
	var detail string
	attempts := 0
	for attempts < probeAttempts {
		left := time.Until(deadline)
		if left <= 0 {
			break
		}
		attempts++
		ok, timedOut, d := probeHTTPOnce(rawURL, left)
		if ok {
			return true, ""
		}
		detail = d
		if timedOut {
			break
		}
	}
	if attempts > 1 {
		detail = fmt.Sprintf("%s (%d attempts)", detail, attempts)
	}
	return false, detail
}

// probeHTTPOnce is one attempt, given what is left of probeTimeout.
//
// It follows redirects, as it always has (a service that answers on its
// canonical address keeps working). When the answer that failed came after
// one, the detail says where the redirect went (GitHub #143): an http address
// that a reverse proxy sends on to https is the shape behind most of them,
// and "GET http://x: x509: ..." alone does not say that the request ever left
// for https://x.
func probeHTTPOnce(rawURL string, timeout time.Duration) (ok, timedOut bool, detail string) {
	var redirectedTo string
	client := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			redirectedTo = req.URL.String()
			return nil
		},
	}
	what := "GET " + rawURL
	resp, err := client.Get(rawURL)
	if redirectedTo != "" {
		what += " (redirected to " + redirectedTo + ")"
	}
	if err != nil {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return false, true, fmt.Sprintf("%s: no answer within %s", what, probeTimeout)
		}
		return false, false, fmt.Sprintf("%s: %s", what, probeErrorText(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 == 2 {
		return true, false, ""
	}
	return false, false, fmt.Sprintf("%s returned HTTP %d", what, resp.StatusCode)
}

// probeErrorText drops the `Get "<url>": ` prefix net/http puts in front of
// every client error — the URL is already in the sentence around it.
func probeErrorText(err error) string {
	var uerr *url.Error
	if errors.As(err, &uerr) && uerr.Err != nil {
		return uerr.Err.Error()
	}
	return err.Error()
}

// externalProbeHint adds the one next step a detail on its own does not
// suggest. ONLYOFFICE Docs serves /healthcheck through its own nginx from the
// docservice process behind it: a 502/503/504 there means nginx answered and
// docservice did not, so the network is fine and the fix is inside that
// container (issue #17: a supervisor change left docservice stopped while the
// static welcome page still loaded).
func externalProbeHint(name, detail string) string {
	if name == "onlyoffice" && gatewayError.MatchString(detail) {
		return detail + " - the document server's web server answered, but its docservice did not: run `supervisorctl status` in that container"
	}
	// A failure after a redirect (GitHub #143): the address the browser uses
	// is not one filex can follow to the service. The internal address is
	// the way to give filex its own.
	if env := internalURLEnv[name]; env != "" && strings.Contains(detail, " (redirected to ") {
		return detail + " - if filex reaches this service at another address than the browser does (a reverse proxy that ends TLS, a container name), put that address in the card's Internal address (or " + env + ")"
	}
	return detail
}

// internalURLEnv names the variable that gives each service the address
// filex reaches it at (config.go), for the probe's hint.
var internalURLEnv = map[string]string{
	"onlyoffice": "FILEX_ONLYOFFICE_INTERNAL_URL",
	"drawio":     "FILEX_DRAWIO_INTERNAL_URL",
}

// gatewayError matches the detail of a probe whose last answer was a
// 502/503/504, with or without the attempts that follow it.
var gatewayError = regexp.MustCompile(` returned HTTP 50[234]( \(\d+ attempts\))?$`)

// MarshalJSONForResponse serializes Capabilities for the public API.
func MarshalJSONForResponse(c *model.Capabilities) ([]byte, error) {
	return json.Marshal(c)
}
