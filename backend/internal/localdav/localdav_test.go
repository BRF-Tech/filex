package localdav

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestEnter(t *testing.T) {
	for name, c := range map[string]struct {
		method, host, path string
		in                 bool
		status             int
	}{
		"by name":                 {"GET", "localhost:81", "/s/a", true, 200},
		"by address":              {"GET", "127.0.0.1:81", "/s", true, 200},
		"by address, v6":          {"GET", "[::1]:81", "/s/", true, 200},
		"a name bound to us":      {"GET", "evil.example:81", "/s/a", false, 403},
		"another port":            {"GET", "localhost:82", "/s/a", false, 403},
		"no port":                 {"GET", "localhost", "/s/a", false, 403},
		"without the secret":      {"PROPFIND", "localhost:81", "/a", false, 404},
		"asking what this is":     {"OPTIONS", "localhost:81", "/", false, 200},
		"the same, from the page": {"OPTIONS", "evil.example:81", "/", false, 403},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(c.method, "http://x"+c.path, http.NoBody)
		r.Host = c.host
		if in := Enter(w, r, "s", 81); in != c.in || w.Code != c.status {
			t.Errorf("%s: %v, %d", name, in, w.Code)
		}
	}
}

func TestListenTakesThePortOnBothAddresses(t *testing.T) {
	lns, port, err := Listen()
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range lns {
		defer l.Close()
	}
	if want := 2; hasV6() && len(lns) != want || port == 0 {
		t.Errorf("%d listeners on %d", len(lns), port)
	}
}
