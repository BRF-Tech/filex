package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// An app's stream address carries its credential in the path
// (`<base>/_appui/_media/<app>/<token>`, task #385): whoever reads the access
// log could otherwise play the person's file for as long as the session
// lives. The log keeps the app's name and writes `<token>` instead.
func TestAccessLog_AStreamTokenIsNeverWritten(t *testing.T) {
	rec := captureAccessLog(t)
	const token = "Zk3s9QxU0bq7nX2mY4cV8aL1pR6tW5eH0jD9gF3kS2o"
	h := LoggerAt("/files")(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for _, p := range []string{
		"/files/_appui/_media/video/" + token,
		"/_appui/_media/video/" + token,
	} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, p+"?start=12.5", nil))
	}
	lines := rec.lines()
	if len(lines) != 2 {
		t.Fatalf("want two lines, got %d", len(lines))
	}
	want := []string{"/files/_appui/_media/video/<token>", "/_appui/_media/video/<token>"}
	for i, l := range lines {
		if strings.Contains(l["path"], token) {
			t.Errorf("the token is in the log: %q", l["path"])
		}
		if l["path"] != want[i] {
			t.Errorf("path %q, want %q", l["path"], want[i])
		}
	}
}

func TestRedactMediaPath(t *testing.T) {
	for in, want := range map[string]string{
		"/_appui/_media/video/abc":            "/_appui/_media/video/<token>",
		"/base/_appui/_media/video/abc":       "/base/_appui/_media/video/<token>",
		"/_appui/_media/video/":               "/_appui/_media/video/",
		"/_appui/_media/video":                "/_appui/_media/video",
		"/_appui/video/3f9a0c1e5b2d4f60/a.js": "/_appui/video/3f9a0c1e5b2d4f60/a.js",
		"/api/files/manager":                  "/api/files/manager",
		"/_appui/_media/video/abc/extra":      "/_appui/_media/video/<token>",
	} {
		if got := redactMediaPath(in); got != want {
			t.Errorf("redactMediaPath(%q) = %q, want %q", in, got, want)
		}
	}
}
