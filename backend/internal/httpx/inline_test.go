package httpx

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestInertPolicy_ActiveKindsAreSandboxedPassiveOnesAreNot(t *testing.T) {
	for _, ct := range []string{
		"text/html", "text/html; charset=utf-8", "TEXT/HTML", "image/svg+xml", "image/svg+xml; charset=utf-8",
		"application/xhtml+xml", "application/xml", "text/xml", "application/rss+xml", "text/xsl",
		"application/xslt+xml", "application/javascript", "application/json", "text/markdown",
		"application/octet-stream", "", "not a type",
		// Several values: a browser takes the last one it understands, so a
		// passive first value must not decide.
		"image/png, text/html", "image/png,text/html", "video/mp4, text/html", "audio/mpeg, text/html",
		"image/jpeg; q=\"a\", text/html", "text/plain, text/html", "application/pdf, image/svg+xml",
		// A type mime cannot parse is not trusted to be what it starts with.
		"image/png; =x", "image/png; charset", "image/", "video/mp4 text/html",
	} {
		p := InertPolicy(ct)
		assert.Contains(t, p, "sandbox", "%q", ct)
		assert.Contains(t, p, "default-src 'none'", "%q", ct)
		assert.NotContains(t, p, "allow-scripts", "%q", ct)
		assert.NotContains(t, p, "allow-same-origin", "%q", ct)
	}
	for _, ct := range []string{
		"application/pdf", "image/png", "image/jpeg", "image/webp", "image/gif", "video/mp4", "audio/mpeg",
		"text/plain", "text/plain; charset=utf-8",
	} {
		assert.Empty(t, InertPolicy(ct), "%q is shown as itself", ct)
	}
}

func TestServedType_NeverEmpty(t *testing.T) {
	assert.Equal(t, "image/png", ServedType("image/png", "x.html"), "the recorded type wins")
	assert.Contains(t, ServedType("", "page.html"), "text/html")
	assert.Equal(t, "application/octet-stream", ServedType("", "noext"))
}

func TestProtectServedFile(t *testing.T) {
	h := http.Header{}
	ProtectServedFile(h, "text/html; charset=utf-8")
	assert.Equal(t, "text/html; charset=utf-8", h.Get("Content-Type"))
	assert.Equal(t, "nosniff", h.Get("X-Content-Type-Options"))
	assert.Contains(t, h.Get("Content-Security-Policy"), "sandbox")

	h = http.Header{}
	ProtectServedFile(h, "application/pdf")
	assert.Empty(t, h.Get("Content-Security-Policy"))
}

// A library that picks the Content-Type itself (x/net/webdav serves a GET
// through http.ServeContent) still answers an active kind inert, keeps the
// type it chose, and leaves every answer that is not the file alone.
func TestProtectServedResponse(t *testing.T) {
	serve := func(ct string, code int, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		w := ProtectServedResponse(rec)
		if ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		if code != 0 {
			w.WriteHeader(code)
		}
		if body != "" {
			_, _ = w.Write([]byte(body))
		}
		return rec
	}

	for _, code := range []int{http.StatusOK, http.StatusPartialContent} {
		for _, ct := range []string{"text/html; charset=utf-8", "image/svg+xml", "text/xml; charset=utf-8", "application/octet-stream"} {
			rec := serve(ct, code, "<p>x</p>")
			assert.Equal(t, ct, rec.Header().Get("Content-Type"), "the library's type is kept")
			assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
			assert.Equal(t, InertCSP, rec.Header().Get("Content-Security-Policy"), "%d %s", code, ct)
		}
		for _, ct := range []string{"application/pdf", "image/png", "video/mp4", "text/plain; charset=utf-8"} {
			rec := serve(ct, code, "x")
			assert.Equal(t, ct, rec.Header().Get("Content-Type"))
			assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
			assert.Empty(t, rec.Header().Get("Content-Security-Policy"), "%d %s is shown as itself", code, ct)
		}
	}

	// No WriteHeader: the first Write sends 200, and the policy with it.
	rec := serve("text/html", 0, "<p>x</p>")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, InertCSP, rec.Header().Get("Content-Security-Policy"))

	// No type at all: net/http would guess one from the bytes, so the body is
	// inert whatever it turns out to be.
	rec = serve("", http.StatusOK, "<!doctype html><p>x</p>")
	assert.Equal(t, InertCSP, rec.Header().Get("Content-Security-Policy"))
	assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))

	// Not the file: an error, a redirect, a 304 pass through untouched.
	for _, code := range []int{http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusFound, http.StatusNotModified, http.StatusMultiStatus} {
		rec := serve("text/html; charset=utf-8", code, "")
		assert.Empty(t, rec.Header().Get("Content-Security-Policy"), "%d", code)
		assert.Equal(t, code, rec.Code)
	}

	// An informational answer is not the response; the one after it decides.
	rec = httptest.NewRecorder()
	w := ProtectServedResponse(rec)
	w.Header().Set("Content-Type", "text/html")
	w.WriteHeader(http.StatusEarlyHints)
	w.WriteHeader(http.StatusOK)
	assert.Equal(t, InertCSP, rec.Header().Get("Content-Security-Policy"))

	// http.ResponseController reaches the connection underneath.
	_, ok := ProtectServedResponse(httptest.NewRecorder()).(interface{ Unwrap() http.ResponseWriter })
	assert.True(t, ok)
}
