package localdav

import (
	"context"
	"net"
	"net/http"
	"time"
)

// Mark is the header by which a server of this package says what it is. It
// tells nothing about what is served, or where.
const Mark = "X-Filex-Drive"

// Named puts the Mark on every answer of h, also on one that refuses the
// sign-in: whoever asks has none. ⚠ Not on one to another host name, which a
// web page that rebound it could read.
func Named(port func() int, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hostAllowed(r.Host, port()) {
			w.Header().Set(Mark, "1")
		}
		h.ServeHTTP(w, r)
	})
}

// askWithin bounds the question of Is. The server is on this computer.
const askWithin = 2 * time.Second

// Is reports whether the server at addr (host:port, of this computer) is one
// of this package, of any version of filex: before the Mark there was only the
// answer Enter gives Windows, which no other server words so.
//
// ⚠ False is also the answer of a server that does not answer.
func Is(ctx context.Context, addr string) bool {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, askWithin)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodOptions, "http://"+addr+"/", nil)
	if err != nil {
		return false
	}
	req.Host = net.JoinHostPort("localhost", port)
	// Its own transport: the environment's proxy has no part in this.
	c := http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := c.Do(req)
	if err != nil {
		return false
	}
	_ = res.Body.Close()
	h := res.Header
	return h.Get(Mark) != "" ||
		res.StatusCode == http.StatusOK && h.Get("Allow") == "OPTIONS" && h.Get("DAV") == "1, 2" && h.Get("MS-Author-Via") == "DAV"
}
