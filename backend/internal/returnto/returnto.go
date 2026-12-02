// Package returnto is the one rule for the addresses outside filex that a
// sign-in may send the browser back to: the trusted return addresses
// (`auth.return_origins`, FILEX_AUTH_RETURN_ORIGINS, Admin > Identity
// providers).
//
// Two doors read it, through the one check (Target):
//
//   - the SSO start, `GET /api/auth/oidc/start?return_to=<URL>`: after the
//     sign-in (or at once, when the browser has a session already) the browser
//     goes back to return_to, but only when its origin is on the list. An
//     empty list means no return at all: the sign-in ends in filex, as it did
//     before the list existed;
//   - the app connection, the redirect delivery of the desktop sign-in flow
//     (`redirect_uri`, handlers/desktop_auth.go): an app may only send people
//     back to an address on the list, and with an empty list no app connects
//     at all (`connect_not_enabled`).
//
// ⚠⚠ Secure by default (0.63, the owner's decision on task #370): until
// 2026-11-29 an empty list let an app connect back to ANY https address,
// with only the consent step naming its host. A link to the consent page
// written by anybody then handed a person's key to anybody's host on one
// click of Allow. Connecting now starts with an administrator trusting the
// app's address; the desktop app's deep link (filex://) is not this door
// and is not affected.
//
// ⚠⚠ The origin is compared PARSED - scheme, host and port - never as a
// prefix of the text: `https://portal.example.com.evil.net` is not
// `https://portal.example.com`. And the text is refused before it is parsed
// whenever a browser and Go's parser could read it differently: a user info
// part, a backslash, a percent sign or an at sign in the authority, a
// fragment, a control character or a space, anything that is not ASCII.
package returnto

import (
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
)

// MaxTarget is the longest return address accepted, in bytes.
const MaxTarget = 2048

// FailedParam is the query parameter added to the return address when the
// sign-in did not open a session (`filex_sso=failed`).
const FailedParam = "filex_sso"

// Refusal reasons: one word each, for the log line and the audit row.
const (
	ReasonEmpty     = "empty"
	ReasonTooLong   = "too_long"
	ReasonCharacter = "character"  // a control character, a space or a non-ASCII byte
	ReasonBackslash = "backslash"  // `\` anywhere: browsers read it as `/`
	ReasonFragment  = "fragment"   // `#…`
	ReasonScheme    = "scheme"     // not https (http only for this machine), or not absolute
	ReasonAuthority = "authority"  // user info, `%`, `@` or no host in the authority
	ReasonHost      = "host"       // a host that is not a name or an address
	ReasonNotListed = "not_listed" // a good address whose origin is not on the list
	ReasonNoList    = "no_list"    // the list is empty: no return address is accepted
	ReasonMalformed = "malformed"  // Go's parser refused it
)

// Refused is why an address was turned away.
type Refused struct {
	Reason string
}

func (e *Refused) Error() string { return "return address refused: " + e.Reason }

func refuse(reason string) *Refused { return &Refused{Reason: reason} }

// ReasonOf is the reason code of a refusal, "" for any other error.
func ReasonOf(err error) string {
	var r *Refused
	if errors.As(err, &r) {
		return r.Reason
	}
	return ""
}

// Address is an accepted absolute address.
type Address struct {
	// Raw is the address exactly as it was given, the one the browser is
	// sent to: a signed continuation keeps its bytes.
	Raw string
	// Origin is `scheme://host[:port]`, lower case, the default port left out.
	Origin string
	// Host is the host name (or address) alone, for a person to read.
	Host string
}

// Parse checks the shape of an absolute address: https (http only for this
// machine), a host, no user info, no fragment, and none of the characters a
// browser and a server read differently. It says nothing about the list.
func Parse(raw string) (Address, error) {
	if raw == "" {
		return Address{}, refuse(ReasonEmpty)
	}
	if len(raw) > MaxTarget {
		return Address{}, refuse(ReasonTooLong)
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case c <= 0x20 || c >= 0x7f:
			return Address{}, refuse(ReasonCharacter)
		case c == '\\':
			return Address{}, refuse(ReasonBackslash)
		case c == '#':
			return Address{}, refuse(ReasonFragment)
		}
	}
	var scheme string
	switch {
	case strings.HasPrefix(raw, "https://"):
		scheme = "https"
	case strings.HasPrefix(raw, "http://"):
		scheme = "http"
	default:
		// A relative address, `//host`, `javascript:`, `HTTPS://` and every
		// other spelling: only the two lower-case forms are accepted.
		return Address{}, refuse(ReasonScheme)
	}
	rest := raw[len(scheme)+3:]
	end := strings.IndexAny(rest, "/?")
	authority := rest
	if end >= 0 {
		authority = rest[:end]
	}
	if authority == "" || strings.ContainsAny(authority, "@%") {
		return Address{}, refuse(ReasonAuthority)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return Address{}, refuse(ReasonMalformed)
	}
	if u.Scheme != scheme || u.Opaque != "" || u.User != nil || u.Fragment != "" || u.RawFragment != "" || u.Host != authority {
		return Address{}, refuse(ReasonMalformed)
	}
	host, port, err := splitHost(authority)
	if err != nil {
		return Address{}, err
	}
	if scheme == "http" && !Loopback(host) {
		return Address{}, refuse(ReasonScheme)
	}
	return Address{Raw: raw, Origin: originOf(scheme, host, port), Host: host}, nil
}

// splitHost reads `host[:port]` (an IPv6 address in brackets) and checks
// both halves: a DNS name of letters, digits, `-` and `.`, or an IP address;
// a port of 1-65535.
func splitHost(authority string) (host, port string, err error) {
	host = authority
	if strings.HasPrefix(authority, "[") {
		end := strings.Index(authority, "]")
		if end < 0 {
			return "", "", refuse(ReasonHost)
		}
		host = authority[1:end]
		after := authority[end+1:]
		if after != "" {
			if !strings.HasPrefix(after, ":") {
				return "", "", refuse(ReasonHost)
			}
			port = after[1:]
		}
		if ip := net.ParseIP(host); ip == nil || ip.To4() != nil {
			return "", "", refuse(ReasonHost)
		}
	} else {
		if i := strings.LastIndex(authority, ":"); i >= 0 {
			host, port = authority[:i], authority[i+1:]
		}
		if !hostName(host) {
			return "", "", refuse(ReasonHost)
		}
	}
	if port != "" || strings.HasSuffix(authority, ":") {
		n, perr := strconv.Atoi(port)
		if perr != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return "", "", refuse(ReasonHost)
		}
	}
	return strings.ToLower(host), port, nil
}

// hostName accepts a DNS name or an IPv4 address: labels of letters, digits
// and `-`, separated by single dots, no label longer than 63.
func hostName(h string) bool {
	if h == "" || len(h) > 253 || strings.HasPrefix(h, ".") || strings.HasSuffix(h, ".") {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// Loopback reports whether host is this machine: `localhost` or a loopback
// address. The one place plain http is accepted.
func Loopback(host string) bool {
	h := strings.ToLower(strings.Trim(host, "[]"))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func originOf(scheme, host, port string) string {
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		return scheme + "://" + host + ":" + port
	}
	return scheme + "://" + host
}

// ParseOrigin reads one entry of the list: `scheme://host[:port]`, a trailing
// `/` allowed, nothing else. It answers the canonical spelling (lower case,
// the default port left out).
func ParseOrigin(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimSuffix(s, "/")
	a, err := Parse(s)
	if err != nil {
		return "", err
	}
	if a.Raw != originRaw(s) {
		// A path, a query: an origin is the address without them.
		return "", refuse(ReasonMalformed)
	}
	return a.Origin, nil
}

// originRaw is s when s ends at its authority.
func originRaw(s string) string {
	i := strings.Index(s, "://")
	if i < 0 || strings.ContainsAny(s[i+3:], "/?") {
		return ""
	}
	return s
}

// Split cuts a list as an operator types it: entries separated by commas,
// spaces or new lines.
func Split(raw string) []string {
	return strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == ';'
	})
}

// ParseList reads a whole list: every entry canonical, duplicates removed, in
// the order given. The first entry that is not an origin refuses the list,
// with the entry named.
func ParseList(entries []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for _, e := range entries {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		o, err := ParseOrigin(e)
		if err != nil {
			return nil, &EntryError{Entry: e, Reason: ReasonOf(err)}
		}
		if !seen[o] {
			seen[o] = true
			out = append(out, o)
		}
	}
	return out, nil
}

// EntryError names the list entry that is not an origin.
type EntryError struct {
	Entry  string
	Reason string
}

func (e *EntryError) Error() string {
	return "not an address such as https://app.example.com: " + e.Entry
}

// Origins is the list in force, shared by every door that reads it and
// replaced at once when the setting changes (instancesettings.SetLive).
type Origins struct {
	v atomic.Pointer[[]string]
}

// NewOrigins builds the holder from a list; entries that are not origins are
// left out (the setting refuses them before they are stored).
func NewOrigins(list []string) *Origins {
	o := &Origins{}
	o.Set(list)
	return o
}

// Set replaces the list.
func (o *Origins) Set(list []string) {
	clean := []string{}
	seen := map[string]bool{}
	for _, e := range list {
		if c, err := ParseOrigin(e); err == nil && !seen[c] {
			seen[c] = true
			clean = append(clean, c)
		}
	}
	o.v.Store(&clean)
}

// List is the list in force (a copy).
func (o *Origins) List() []string {
	if o == nil {
		return nil
	}
	p := o.v.Load()
	if p == nil {
		return nil
	}
	return append([]string(nil), (*p)...)
}

// Has reports whether origin (canonical) is on the list.
func (o *Origins) Has(origin string) bool {
	for _, e := range o.List() {
		if e == origin {
			return true
		}
	}
	return false
}

// Target accepts an address a sign-in may end at (an SSO start's
// `return_to`, an app connection's `redirect_uri`): its shape (Parse) and its
// origin on the list. An empty list accepts nothing (ReasonNoList).
func (o *Origins) Target(raw string) (Address, error) {
	a, err := Parse(raw)
	if err != nil {
		return Address{}, err
	}
	if len(o.List()) == 0 {
		return Address{}, refuse(ReasonNoList)
	}
	if !o.Has(a.Origin) {
		return Address{}, refuse(ReasonNotListed)
	}
	return a, nil
}

// With adds query parameters to an accepted address without touching the
// bytes it already has (a signed continuation keeps its encoding). The
// address has no fragment (Parse refuses one), so appending is the whole job.
func With(raw string, params url.Values) string {
	if len(params) == 0 {
		return raw
	}
	sep := "?"
	if strings.Contains(raw, "?") {
		sep = "&"
		if strings.HasSuffix(raw, "?") || strings.HasSuffix(raw, "&") {
			sep = ""
		}
	}
	return raw + sep + params.Encode()
}

// Failed is the address with `filex_sso=failed`: where a sign-in that opened
// no session sends the browser, so a chain that passes through filex never
// stops in it.
func Failed(raw string) string {
	return With(raw, url.Values{FailedParam: {"failed"}})
}
