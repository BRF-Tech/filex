// Package netguard is the one answer to "may filex dial this address?".
//
// Two callers ask it, for the same reason: a URL an administrator or a plugin
// hands us must not become a probe of the server's own network. An install
// URL of http://169.254.169.254/… or http://10.0.0.5:9200/… is the SSRF
// shape, and so is a plugin's http_request to a public name that resolves to
// a private address. The check therefore runs on the DIALLED address, after
// DNS, and on every redirect hop — never on the string.
//
// It lives in its own package so the plugin downloads (internal/plugin and
// internal/wasmplugin share DownloadClient) and the app-plugin outbound
// transport (internal/wasmplugin) cannot drift apart: one list of refused
// ranges, one guarded dialer, one redirect rule, one error.
package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"syscall"
	"time"
)

// ErrPrivateTarget is what a guarded dial answers for a refused address.
// Callers match it with errors.Is to turn it into their own wording.
var ErrPrivateTarget = errors.New("resolves to a private or local address")

// Refused reports whether a resolved address is one an outbound request may
// never reach: loopback, link-local (v4 169.254/16 and v6 fe80::/10, which is
// where cloud metadata lives), the RFC 1918 / ULA private ranges, multicast
// and the unspecified address.
//
// A nil IP counts as refused: "we could not tell" is not permission.
//
// ⚠⚠ Not only RFC 1918. net.IP.IsPrivate calls the shared address space
// 100.64.0.0/10 public, and that is where overlay meshes live (Cloudflare
// WARP 100.96/12, Tailscale, carrier-grade NAT). The other ranges below
// are not routable destinations either, and the IPv6 spellings that wrap an
// IPv4 address (NAT64, 6to4) are judged by the address they wrap.
func Refused(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if refusedBasic(ip) || inRefusedNets(ip) {
		return true
	}
	if v4 := embeddedIPv4(ip); v4 != nil {
		return refusedBasic(v4) || inRefusedNets(v4)
	}
	return false
}

func refusedBasic(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsPrivate() || ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast()
}

func inRefusedNets(ip net.IP) bool {
	for _, n := range refusedNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// refusedNets are the non-public ranges net.IP's own predicates do not cover.
var refusedNets = func() []*net.IPNet {
	cidrs := []string{
		"0.0.0.0/8",      // "this network"
		"100.64.0.0/10",  // shared address space: CGNAT, WARP, Tailscale
		"192.0.0.0/24",   // IETF protocol assignments
		"192.88.99.0/24", // deprecated 6to4 relay anycast
		"198.18.0.0/15",  // benchmarking
		"240.0.0.0/4",    // reserved, and 255.255.255.255
		"::/96",          // IPv4-compatible (deprecated); :: and ::1 fall in it too
		"100::/64",       // discard-only
		"2001::/32",      // Teredo: tunnels to an IPv4 endpoint nobody can vet
		"2001:db8::/32",  // documentation
		"64:ff9b:1::/48", // local-use NAT64: the site's own translator
	}
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			panic("netguard: " + c + ": " + err.Error())
		}
		out = append(out, n)
	}
	return out
}()

// embeddedIPv4 is the IPv4 address an IPv6 address stands for: the last four
// bytes of a well-known-prefix NAT64 address (64:ff9b::/96, RFC 6052), or the
// 6to4 gateway of a 2002::/16 address (RFC 3056). nil for anything else.
func embeddedIPv4(ip net.IP) net.IP {
	if ip.To4() != nil {
		return nil
	}
	ip16 := ip.To16()
	if ip16 == nil {
		return nil
	}
	if ip16[0] == 0x00 && ip16[1] == 0x64 && ip16[2] == 0xff && ip16[3] == 0x9b && isZero(ip16[4:12]) {
		return net.IPv4(ip16[12], ip16[13], ip16[14], ip16[15])
	}
	if ip16[0] == 0x20 && ip16[1] == 0x02 {
		return net.IPv4(ip16[2], ip16[3], ip16[4], ip16[5])
	}
	return nil
}

func isZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// Private says whether an address is inside the private network — loopback,
// link-local, RFC 1918 or ULA. This is the WEAKER question, asked about a
// destination filex will send credentials to: plain http:// is tolerable
// there and nowhere else. It deliberately does not include multicast or the
// unspecified address, which are not destinations at all.
func Private(ip net.IP) bool {
	return ip != nil && (ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsPrivate())
}

// Policy widens what a guarded dial may reach beyond the public internet.
// The zero value is the guard itself: public addresses only. An app's own
// requests (http_request, asset_fetch) always use the zero value; only the
// plugin DOWNLOADS (DownloadClient) take one from configuration.
type Policy struct {
	// Loopback lets a download reach this machine - 127.0.0.0/8 and ::1,
	// nothing else that is private. Development and the end-to-end tests serve
	// plugin sources from a loopback server (FILEX_PLUGIN_LOOPBACK_SOURCES); a
	// server in service never needs it, and with it on, a manifest that names
	// a loopback address makes filex send GET requests to its own services.
	Loopback bool
	// Private lets a request reach the networks behind this server: RFC 1918,
	// unique local IPv6 and the shared 100.64.0.0/10. The administrator turns
	// it on for an import from a cloud on the internal network
	// (import.allow_private). ⚠ Everything else that is refused stays refused:
	// this machine itself, link-local (a cloud provider's metadata service),
	// the metadata addresses inside those ranges, multicast, and a private
	// address embedded in an IPv6 one.
	Private bool
	// PrivateNetwork lets a request reach this machine and the private
	// network: loopback, RFC 1918, ULA and the shared address space overlay
	// meshes use (100.64.0.0/10). For an address an administrator names AND
	// says is on their own network (the AI search's local model server), never
	// for one that came from anybody else. Everything else Refused names stays
	// refused - link-local above all, where cloud metadata lives - and so do
	// the metadata addresses inside the ranges this opens.
	PrivateNetwork bool
}

// metadataIPs are cloud metadata services that answer inside the ranges
// Private and PrivateNetwork open: AWS's IPv6 address and Alibaba Cloud's.
var metadataIPs = []net.IP{net.ParseIP("fd00:ec2::254"), net.ParseIP("100.100.100.200")}

// sharedSpace is the shared address space (CGNAT, WARP, Tailscale).
var sharedSpace = &net.IPNet{IP: net.IPv4(100, 64, 0, 0).To4(), Mask: net.CIDRMask(10, 32)}

// ownNetwork reports whether ip is an address PrivateNetwork opens.
func ownNetwork(ip net.IP) bool {
	return !metadataIP(ip) && (ip.IsLoopback() || ip.IsPrivate() || sharedSpace.Contains(ip))
}

func metadataIP(ip net.IP) bool {
	for _, m := range metadataIPs {
		if m.Equal(ip) {
			return true
		}
	}
	return false
}

// OnOwnNetwork reports whether every address host has is one PrivateNetwork
// opens. A name that does not resolve is not.
func OnOwnNetwork(ctx context.Context, host string) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return false
	}
	for _, ip := range ips {
		if !ownNetwork(ip.IP) {
			return false
		}
	}
	return true
}

// Refused is the package-level Refused with the policy's exceptions.
func (p Policy) Refused(ip net.IP) bool {
	if p.Loopback && ip != nil && ip.IsLoopback() {
		return false
	}
	if p.Private && ip != nil && !metadataIP(ip) && (ip.IsPrivate() || sharedSpace.Contains(ip)) {
		return false
	}
	if p.PrivateNetwork && ip != nil && ownNetwork(ip) {
		return false
	}
	return Refused(ip)
}

// DialContext is a net.Dialer's DialContext wrapped in the Refused check: the
// name is resolved here, every answer is checked, and the connection is made
// to the address that passed — so nothing can re-resolve to something else
// between the check and the dial.
func DialContext(dialer *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return Policy{}.DialContext(dialer)
}

// DialContext is the guarded dial under this policy.
func (p Policy) DialContext(dialer *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if dialer == nil {
		dialer = &net.Dialer{Timeout: 10 * time.Second}
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			if p.Refused(ip.IP) {
				return nil, fmt.Errorf("%s %w", host, ErrPrivateTarget)
			}
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
	}
}

// Control is a net.Dialer Control function that refuses a connection to an
// address Refused names. It runs on the RESOLVED address, right before the
// socket connects, so a name that resolves to something else between a check
// and the dial (DNS rebinding) is caught too. For clients that take a
// *net.Dialer and no dial function (an LDAP client).
func Control(network, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	if Refused(net.ParseIP(host)) {
		return fmt.Errorf("%s %w", host, ErrPrivateTarget)
	}
	return nil
}

// Transport returns an http.Transport that dials through the guard. Callers
// set their own timeouts on the fields they care about; proxies are off,
// because a proxy would do the resolving and the guard would never see it.
func Transport(responseHeaderTimeout time.Duration) *http.Transport {
	return Policy{}.Transport(responseHeaderTimeout)
}

// Transport is the guarded transport under this policy.
func (p Policy) Transport(responseHeaderTimeout time.Duration) *http.Transport {
	return &http.Transport{
		Proxy:                  nil,
		DialContext:            p.DialContext(&net.Dialer{Timeout: 10 * time.Second}),
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  responseHeaderTimeout,
		MaxResponseHeaderBytes: 64 << 10,
	}
}

// MaxRedirects is how many redirects a download follows.
const MaxRedirects = 5

// ErrDowngrade is a redirect from https:// to plain http://.
var ErrDowngrade = errors.New("a redirect from https to plain http is not followed")

// DownloadClient is the ONE client every plugin download goes through: a
// storage plugin's binary, its source's feed and build, an app's manifest,
// module and interface bundle - for an administrator's install, an install
// request an API key leaves, and the daily update check alike. Each dial is
// guarded (after DNS, so a public name that resolves inward is refused too),
// every redirect hop dials through the same guard, the chain is capped at
// MaxRedirects, and a redirect never leaves https for plain http: a download
// that started encrypted is not finished in the clear, where anything on the
// path may answer instead. timeout bounds the whole download, body included;
// the callers cap the size.
func (p Policy) DownloadClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Transport:     p.Transport(60 * time.Second),
		Timeout:       timeout,
		CheckRedirect: p.checkRedirect,
	}
}

// APIClient is DownloadClient's sibling for an API filex SENDS something to -
// a body, a secret (an app store's license check carries a license key) -
// and reads an answer from: every dial guarded the same way, but a redirect
// is never followed. It is the answer (http.ErrUseLastResponse), so a 307 or
// 308 cannot make the request, body and all, go to whatever host the
// response names (an open redirect at the API, a hijacked route).
func (p Policy) APIClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: p.Transport(60 * time.Second),
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// checkRedirect is DownloadClient's redirect rule. The dial guards every hop
// anyway; the literal check here only words the refusal by the hop.
func (p Policy) checkRedirect(next *http.Request, via []*http.Request) error {
	if len(via) >= MaxRedirects {
		return errors.New("too many redirects")
	}
	switch next.URL.Scheme {
	case "https":
	case "http":
		if len(via) > 0 && via[len(via)-1].URL.Scheme == "https" {
			return fmt.Errorf("redirect to %s: %w", next.URL.Redacted(), ErrDowngrade)
		}
	default:
		return fmt.Errorf("redirect to %s:// is not followed", next.URL.Scheme)
	}
	if ip := net.ParseIP(next.URL.Hostname()); ip != nil && p.Refused(ip) {
		return fmt.Errorf("redirect refused: %s %w", next.URL.Hostname(), ErrPrivateTarget)
	}
	return nil
}
