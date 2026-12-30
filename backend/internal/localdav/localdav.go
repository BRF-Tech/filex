// Package localdav is the door of a WebDAV server that only this computer's
// own system may use: `filex vault mount` and the WebDAV drives of `filex
// mount` (internal/mountdav). The server listens on the loopback addresses,
// under a random first folder; the sign-in is internal/davlogin's.
package localdav

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
)

// NewSecret is an address nobody can guess.
func NewSecret() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Enter reports whether r may go on to what is served under /secret/, and
// answers it when it may not. port is the server's own, 0 when it has none.
func Enter(w http.ResponseWriter, r *http.Request, secret string, port int) bool {
	if port != 0 && !hostAllowed(r.Host, port) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	seg, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if subtle.ConstantTimeCompare([]byte(seg), []byte(secret)) == 1 {
		return true
	}
	if r.Method == http.MethodOptions {
		// Windows asks the server root before it maps a folder below it.
		w.Header().Set("DAV", "1, 2")
		w.Header().Set("MS-Author-Via", "DAV")
		w.Header().Set("Allow", "OPTIONS")
		w.WriteHeader(http.StatusOK)
		return false
	}
	http.NotFound(w, r)
	return false
}

// hostAllowed refuses a request whose Host is not this server's own address:
// a web page that rebinds a name to 127.0.0.1 still sends its name.
func hostAllowed(host string, port int) bool {
	h, p, err := net.SplitHostPort(host)
	if err != nil {
		return false
	}
	return (h == "127.0.0.1" || h == "::1" || strings.EqualFold(h, "localhost")) && p == strconv.Itoa(port)
}

// Listen listens on one free port of both loopback addresses, for a server
// whose address says `localhost`.
//
// ⚠ Both, because that name is ::1 first on most systems: a port that is only
// ours on 127.0.0.1 is anybody's on ::1, and another account of this computer
// that took it there would be told the secret address.
func Listen() (lns []net.Listener, port int, err error) {
	for range 20 {
		var v4, v6 net.Listener
		if v4, err = net.Listen("tcp4", "127.0.0.1:0"); err != nil {
			return nil, 0, err
		}
		port = v4.Addr().(*net.TCPAddr).Port
		if v6, err = net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(port))); err == nil {
			return []net.Listener{v4, v6}, port, nil
		}
		if !hasV6() {
			return []net.Listener{v4}, port, nil
		}
		_ = v4.Close()
	}
	return nil, 0, errors.New("no port is free on both 127.0.0.1 and ::1")
}

// hasV6 reports whether this computer has ::1 at all.
func hasV6() bool {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}
