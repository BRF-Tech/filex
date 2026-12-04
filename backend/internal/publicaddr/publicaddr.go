// Package publicaddr answers "at which address do people open this filex?"
// for every absolute link the server hands out: share and file-request links,
// short links, upload tickets, the realtime socket, every link inside an
// e-mail, the OIDC callback, the connection guides (task #408).
//
// # One resolution order
//
//	FILEX_PUBLIC_URL  →  `public_url` in config.yaml  →  the address stored
//	on the admin panel (Admin → Settings → General)  →  nobody said: the
//	built-in guess (http://localhost:5212, under the base path)
//
// The environment and the file win over the panel, unlike the instance
// settings (internal/instancesettings) where a stored row wins: an operator
// who pinned the address in the deployment meant it, and the panel then shows
// the value read-only with the name of what pinned it.
//
// # Nobody said
//
// While no source names an address, Address.URL is still the guess, so a link
// that LEAVES the request - a mail, a notification, a page an anonymous
// visitor asked for - is built on it exactly as before 0.64, and the panel
// keeps its "public address not set" banner. Only a link handed back, in the
// same response, to the signed-in person who asked for it may take the
// address that person reached filex at (RequestOrigin; see
// tenanturl.Resolver.ForCaller). ⚠ Never the other way round: a Host header is
// written by whoever sends the request, and a link built on it and mailed to
// somebody else is the Host header injection every password-reset bug is made
// of.
package publicaddr

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/brf-tech/filex/backend/internal/basepath"
	"github.com/brf-tech/filex/backend/internal/clientip"
	"github.com/brf-tech/filex/backend/internal/config"
)

// Source names where the address in force came from.
type Source string

const (
	// SourceNone: nobody named one; URL is the built-in guess.
	SourceNone Source = ""
	// SourceEnv: FILEX_PUBLIC_URL.
	SourceEnv Source = config.PublicURLFromEnv
	// SourceConfig: `public_url` in config.yaml.
	SourceConfig Source = config.PublicURLFromConfig
	// SourcePanel: the settings row the admin panel writes (SettingKey).
	SourcePanel Source = "panel"
)

// SettingKey is the settings-table row the panel's value lives in.
const SettingKey = "public_url"

// Store is the slice of db.Store the panel's value needs.
type Store interface {
	GetSetting(ctx context.Context, key string) (string, error)
	UpsertSetting(ctx context.Context, key, value string) error
}

// Address is the install's public address. Build it once per process with
// New and hand the same pointer to everything that builds a link; it is safe
// for concurrent use, and a value saved on the panel applies at once.
type Address struct {
	// fixed is the environment's or the file's address (fixedFrom says
	// which), "" when neither named one.
	fixed     string
	fixedFrom Source
	// declared: the configuration said the fixed address was set
	// (config.Config.PublicURLSet), not merely carried a non-default one.
	declared bool
	// guess is what an install nobody configured falls back to: the default
	// address under the base path.
	guess string
	// base is the path filex is served under ("" at the root). The router
	// takes it off at start, so a stored address must carry exactly it.
	base string
	// taken are origins filex's own address must never be: the apps'
	// interface origin and the office editor's frame origin (config.Load
	// refuses the same for FILEX_PUBLIC_URL).
	taken []string

	store Store
	panel atomic.Pointer[string]

	mu       sync.Mutex // serialises Save and the hooks list
	onChange []func(string)
}

// New builds the address from the loaded configuration. Load reads the
// panel's row afterwards.
//
// ⚠ config.Load sets PublicURLSet exactly when the address differs from the
// default. A Config assembled by hand (tests, an embedder) that names another
// address without saying so is taken at its word as the file's: it never
// turns into "nobody said", which would let request addresses into links.
func New(cfg config.Config, store Store) *Address {
	a := &Address{base: strings.TrimRight(cfg.BasePath, "/"), store: store}
	u := trim(cfg.PublicURL)
	bare := strings.TrimSuffix(u, a.base)
	switch {
	case cfg.PublicURLSet || (u != "" && bare != config.DefaultPublicURL):
		a.fixed = u
		a.declared = cfg.PublicURLSet
		a.fixedFrom = Source(cfg.PublicURLFrom)
		if a.fixedFrom == SourceNone {
			a.fixedFrom = SourceConfig
		}
	default:
		a.guess = u
		if a.guess == "" {
			a.guess = config.DefaultPublicURL + a.base
		}
	}
	for _, o := range []string{cfg.AppUIOrigin, cfg.ExternalServices.OnlyOffice.FrameOrigin} {
		if c := originOf(o); c != "" {
			a.taken = append(a.taken, c)
		}
	}
	return a
}

// Static is an address with no panel: url as the configured one when set,
// else as the guess. For a handler built on its own (tests, tools).
func Static(u string, set bool) *Address {
	a := &Address{}
	if set {
		a.fixed, a.fixedFrom, a.declared = trim(u), SourceConfig, true
	} else {
		a.guess = trim(u)
	}
	return a
}

// Load reads the panel's row. A row that no longer passes the checks (the
// base path changed since it was saved) is ignored with a warning: the
// install is then "not set" again and says so, rather than handing out links
// that 404.
func (a *Address) Load(ctx context.Context) error {
	if a == nil || a.store == nil {
		return nil
	}
	raw, err := a.store.GetSetting(ctx, SettingKey)
	if errors.Is(err, sql.ErrNoRows) {
		raw, err = "", nil
	}
	if err != nil {
		return fmt.Errorf("public address: %w", err)
	}
	v := ""
	if strings.TrimSpace(raw) != "" {
		if v, err = a.Check(raw); err != nil {
			slog.Warn("public address: the address saved on the admin panel no longer fits this install and is not used; set it again under Admin → Settings → General",
				slog.String("stored", raw), slog.String("reason", err.Error()))
			v = ""
		}
	}
	a.panel.Store(&v)
	return nil
}

// URL is the address links are built on: the configured one, else the
// guess. Never "" for an Address made by New.
func (a *Address) URL() string {
	if a == nil {
		return ""
	}
	if u, _ := a.Configured(); u != "" {
		return u
	}
	return a.guess
}

// Configured is the address somebody named and who: "" and SourceNone while
// nobody did.
func (a *Address) Configured() (string, Source) {
	if a == nil {
		return "", SourceNone
	}
	if a.fixed != "" {
		return a.fixed, a.fixedFrom
	}
	if p := a.Stored(); p != "" {
		return p, SourcePanel
	}
	return "", SourceNone
}

// Set reports whether somebody named the address.
func (a *Address) Set() bool {
	_, src := a.Configured()
	return src != SourceNone
}

// Declared reports whether somebody SAID the address: FILEX_PUBLIC_URL or
// public_url (config.Config.PublicURLSet), or the panel. For what only an
// address somebody chose may do - lift the "not set" banner, enter a list of
// trusted origins. Set is wider: a hand-built Config's non-default address
// counts there too, so links never fall back to request addresses.
func (a *Address) Declared() bool {
	if a == nil {
		return false
	}
	_, src := a.Configured()
	return src == SourcePanel || (a.fixed != "" && a.declared)
}

// Pinned reports whether the environment or the file named it, so the
// panel's value cannot apply.
func (a *Address) Pinned() bool { return a != nil && a.fixed != "" }

// Stored is the panel's value ("" when none), also while a pinned address
// overrides it.
func (a *Address) Stored() string {
	if a == nil {
		return ""
	}
	if p := a.panel.Load(); p != nil {
		return *p
	}
	return ""
}

// Guess is the built-in address an install nobody configured uses.
func (a *Address) Guess() string {
	if a == nil {
		return ""
	}
	return a.guess
}

// BasePath is the path the install is served under ("" at the root).
func (a *Address) BasePath() string {
	if a == nil {
		return ""
	}
	return a.base
}

// ErrPinned refuses a panel write while the environment or the file names
// the address.
var ErrPinned = errors.New("the public address is set by the deployment and cannot be changed on the panel")

// Save checks raw, stores it as the panel's value and applies it at once:
// "" clears it (the install is "not set" again). It answers the value stored.
func (a *Address) Save(ctx context.Context, raw string) (string, error) {
	if a == nil || a.store == nil {
		return "", errors.New("public address: no store")
	}
	if a.Pinned() {
		return "", ErrPinned
	}
	v := ""
	if strings.TrimSpace(raw) != "" {
		var err error
		if v, err = a.Check(raw); err != nil {
			return "", err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.store.UpsertSetting(ctx, SettingKey, v); err != nil {
		return "", fmt.Errorf("public address: %w", err)
	}
	a.panel.Store(&v)
	for _, f := range a.onChange {
		f(a.URL())
	}
	return v, nil
}

// OnChange registers f, called with the address in force after every save
// on the panel - for what was built from the address at start (the sign-in
// providers' callback).
func (a *Address) OnChange(f func(string)) {
	if a == nil || f == nil {
		return
	}
	a.mu.Lock()
	a.onChange = append(a.onChange, f)
	a.mu.Unlock()
}

// CheckError is a refusal of an address, Code saying which rule. Entry is
// the part refused (the address, its host); Path and Base the path it named
// and the one filex is served under, for CodePath.
type CheckError struct {
	Code  string
	Msg   string
	Entry string
	Path  string
	Base  string
}

func (e *CheckError) Error() string { return e.Msg }

// The rules an address is checked against (CheckError.Code).
const (
	CodeNotURL   = "not_url"  // not an absolute http(s) address
	CodeScheme   = "scheme"   // not http or https
	CodeUserinfo = "userinfo" // a user name or password in it
	CodeQuery    = "query"    // a ?query
	CodeFragment = "fragment" // a #fragment
	CodeHost     = "host"     // no host, or not a host name
	CodePath     = "path"     // a path other than the base path
	CodeTaken    = "taken"    // the apps' interface or the office frame origin
)

func refuse(code, format string, args ...any) *CheckError {
	return &CheckError{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// Check validates raw as this install's public address and answers it
// normalised: scheme and host lower case, default port dropped, no trailing
// slash, the base path appended when raw names no path.
//
// A path is allowed only when it is the base path: the router serves filex
// under one prefix fixed at start (FILEX_BASE_PATH, or the path of
// FILEX_PUBLIC_URL), and a link to another one would 404.
func (a *Address) Check(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if strings.ContainsAny(s, " \t\r\n\\") {
		e := refuse(CodeNotURL, "%q is not an address", raw)
		e.Entry = s
		return "", e
	}
	if strings.Contains(s, "#") {
		return "", refuse(CodeFragment, "an address has no #fragment")
	}
	if strings.Contains(s, "?") {
		return "", refuse(CodeQuery, "an address has no ?query")
	}
	u, err := url.Parse(s)
	if err != nil || u.Opaque != "" || !strings.Contains(s, "://") {
		e := refuse(CodeNotURL, "%q is not an address such as https://files.example.com", raw)
		e.Entry = s
		return "", e
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", refuse(CodeScheme, "an address starts with http:// or https://")
	}
	if u.User != nil {
		return "", refuse(CodeUserinfo, "an address carries no user name or password")
	}
	host, ok := cleanHost(u.Host, scheme)
	if !ok {
		e := refuse(CodeHost, "%q is not a host name", u.Host)
		e.Entry = u.Host
		return "", e
	}
	p, err := basepath.FromURL(scheme + "://" + host + u.EscapedPath())
	if err != nil {
		e := refuse(CodePath, "%s", err.Error())
		e.Entry = u.Path
		return "", e
	}
	base := ""
	if a != nil {
		base = a.base
	}
	switch {
	case p == "":
		p = base
	case p != base && base == "":
		e := refuse(CodePath, "filex is served at the root of its address, so the address has no path; to serve it under %s, set FILEX_BASE_PATH=%s and restart", p, p)
		e.Path = p
		return "", e
	case p != base:
		e := refuse(CodePath, "filex is served under %s, so the address ends with %s, not %s", base, base, p)
		e.Path, e.Base = p, base
		return "", e
	}
	out := scheme + "://" + host + p
	if a != nil {
		o := originOf(out)
		for _, t := range a.taken {
			if t == o {
				e := refuse(CodeTaken, "%s is where the apps' interfaces or the office editor are served, never filex's own address", o)
				e.Entry = o
				return "", e
			}
		}
	}
	return out, nil
}

// RequestOrigin is the origin (scheme://host[:port], under the base path the
// request arrived on) the client sent r to, "" when it cannot be told.
//
// The peer's own word is r.Host and whether the connection is TLS. The
// forwarded headers - X-Forwarded-Host, X-Forwarded-Proto and RFC 7239
// Forwarded - are believed only from a trusted proxy (internal/clientip, the
// `login.trusted_proxies` setting): from anybody else they are what the
// client wrote about itself.
//
// ⚠ Still the sender's word, even through a trusted proxy, which passes on
// the Host the client asked for. Use it only for an answer that goes back to
// that same sender (tenanturl.Resolver.ForCaller), never in a link anybody
// else receives.
func RequestOrigin(r *http.Request) string {
	if r == nil {
		return ""
	}
	host := r.Host
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if clientip.PeerTrusted(r) {
		fHost, fProto := forwarded(r.Header.Get("Forwarded"))
		if v := firstValue(r.Header.Get("X-Forwarded-Host")); v != "" {
			host = v
		} else if fHost != "" {
			host = fHost
		}
		proto := strings.ToLower(firstValue(r.Header.Get("X-Forwarded-Proto")))
		if proto == "" {
			proto = strings.ToLower(fProto)
		}
		if proto == "http" || proto == "https" {
			scheme = proto
		}
	}
	h, ok := cleanHost(host, scheme)
	if !ok {
		return ""
	}
	return scheme + "://" + h + basepath.From(r.Context())
}

// forwarded reads host= and proto= from the first element of an RFC 7239
// Forwarded header (the one the proxy nearest the client wrote).
func forwarded(v string) (host, proto string) {
	if v == "" {
		return "", ""
	}
	first := strings.SplitN(v, ",", 2)[0]
	for _, pair := range strings.Split(first, ";") {
		k, val, ok := strings.Cut(strings.TrimSpace(pair), "=")
		if !ok {
			continue
		}
		val = strings.Trim(strings.TrimSpace(val), `"`)
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "host":
			host = val
		case "proto":
			proto = val
		}
	}
	return host, proto
}

func firstValue(v string) string {
	return strings.TrimSpace(strings.SplitN(v, ",", 2)[0])
}

// cleanHost answers host (a name, an IPv4 address or a bracketed IPv6 one,
// with an optional port) lower case and without the scheme's default port;
// ok is false for anything else - a slash, an @, spaces, an empty name.
func cleanHost(host, scheme string) (string, bool) {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return "", false
	}
	name, port := host, ""
	if h, p, err := net.SplitHostPort(host); err == nil {
		name, port = h, p
		if port == "" {
			return "", false
		}
		for _, c := range port {
			if c < '0' || c > '9' {
				return "", false
			}
		}
	} else if strings.Count(host, ":") > 0 && !strings.HasPrefix(host, "[") {
		return "", false
	}
	if strings.HasPrefix(name, "[") && strings.HasSuffix(name, "]") {
		name = name[1 : len(name)-1]
	}
	if ip := net.ParseIP(name); ip != nil {
		if strings.Contains(name, ":") {
			name = "[" + name + "]"
		}
	} else if !hostName(name) {
		return "", false
	}
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		return name + ":" + port, true
	}
	return name, true
}

// hostName reports whether s is a DNS name: labels of letters, digits,
// hyphens and underscores, separated by dots.
func hostName(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(strings.TrimSuffix(s, "."), ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for _, c := range label {
			switch {
			case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
			default:
				return false
			}
		}
	}
	return true
}

func trim(s string) string { return strings.TrimRight(strings.TrimSpace(s), "/") }

// originOf answers scheme://host[:port] of an absolute address, "" for none.
func originOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	h, ok := cleanHost(u.Host, scheme)
	if !ok {
		return ""
	}
	return scheme + "://" + h
}
