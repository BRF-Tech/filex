package localdav

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"github.com/brf-tech/filex/backend/internal/davlogin"
)

func portOf(t *testing.T, s *httptest.Server) int {
	t.Helper()
	u, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	p, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAServerSaysWhatItIs(t *testing.T) {
	login, err := davlogin.New()
	if err != nil {
		t.Fatal(err)
	}
	asked := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { Enter(w, r, "secret", 0) })
	port := 0
	other := func(h http.HandlerFunc) http.Handler { return h }
	for name, c := range map[string]struct {
		h    http.Handler
		want bool
	}{
		"with a sign-in": {Named(func() int { return port }, login.Require(asked)), true},
		"without one":    {Named(func() int { return port }, asked), true},
		"an older filex": {asked, true}, // 0.75.0: the answer to Windows alone
		"a WebDAV server": {other(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("DAV", "1, 2")
			w.Header().Set("MS-Author-Via", "DAV")
			w.Header().Set("Allow", "OPTIONS, GET, PROPFIND")
		}), false},
		"one with a sign-in": {other(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }), false},
	} {
		s := httptest.NewServer(c.h)
		port = portOf(t, s)
		if got := Is(context.Background(), s.Listener.Addr().String()); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
		s.Close()
	}
	if Is(context.Background(), "127.0.0.1:1") || Is(context.Background(), "nothing") {
		t.Error("nobody is there")
	}
}

func TestTheMarkIsNotForAnotherHostName(t *testing.T) {
	h := Named(func() int { return 4711 }, http.NotFoundHandler())
	for host, want := range map[string]string{"localhost:4711": "1", "127.0.0.1:4711": "1", "rebound.example.com:4711": "", "localhost:80": ""} {
		r := httptest.NewRequest(http.MethodOptions, "/", nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if got := w.Header().Get(Mark); got != want {
			t.Errorf("%s: %q", host, got)
		}
	}
}
