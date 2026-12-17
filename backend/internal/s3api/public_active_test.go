package s3api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// A public storage's pages on the dedicated S3 host (PR #187; the
// maintainer's decision of 2026-12-17, task #506): they run there only when
// the storage's administrator turned `public_active_content` on. Off - the
// default, and every storage saved before the switch existed - every read
// keeps the inert policy, exactly as before.

const lessonPage = "<!doctype html><script>document.title='lesson'</script>"

// setConfigKey writes one key into st's config, the way a save of the storage
// page does, and stores the row.
func (hz *harness) setConfigKey(t *testing.T, st *model.Storage, key string, v any) {
	t.Helper()
	cfg := map[string]any{}
	if len(st.ConfigJSON) > 0 {
		if err := json.Unmarshal(st.ConfigJSON, &cfg); err != nil {
			t.Fatalf("config of %s: %v", st.Name, err)
		}
	}
	cfg[key] = v
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	st.ConfigJSON = raw
	if err := hz.store.UpdateStorage(context.Background(), st); err != nil {
		t.Fatalf("update storage %s: %v", st.Name, err)
	}
}

// inertOrNot checks one answer: the type, nosniff, the body, and the inert
// policy present (inert) or absent.
func inertOrNot(t *testing.T, what string, rec *httptest.ResponseRecorder, method string, inert bool) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("%s = %d: %s", what, rec.Code, rec.Body.String())
	}
	h := rec.Header()
	if got := h.Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("%s: Content-Type = %q, want text/html; charset=utf-8", what, got)
	}
	if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("%s: X-Content-Type-Options = %q, want nosniff", what, got)
	}
	csp := h.Get("Content-Security-Policy")
	if inert && (!strings.Contains(csp, "sandbox") || !strings.Contains(csp, "default-src 'none'")) {
		t.Errorf("%s: Content-Security-Policy = %q, want the inert policy", what, csp)
	}
	if !inert && csp != "" {
		t.Errorf("%s: Content-Security-Policy = %q, want none (the page runs)", what, csp)
	}
	if method == http.MethodGet && rec.Body.String() != lessonPage {
		t.Errorf("%s: body changed", what)
	}
}

// The dedicated host's two address forms, for an unsigned read.
var dedicatedHost = []string{
	"https://s3.filex.test/lms-public/lessons/index.html",
	"https://lms-public.s3.filex.test/lessons/index.html",
}

// Off, a public storage's page is inert on the dedicated host too.
//
// RED PROOF: PR #187 as submitted dropped the policy for every public storage
// on the dedicated host, with no switch to ask (its
// TestPublicBucketActiveContentDropsInertCSPOnDedicatedHost asserted no CSP
// for a storage nobody had turned anything on for). Remove the
// storage.PublicActiveContentIn condition from publicActiveContent and this
// test answers "want the inert policy" for both address forms.
func TestPublicActiveContent_OffByDefaultStaysInert(t *testing.T) {
	hz := newHarness(t, false)
	st := hz.publicStorage(t, "lms-public", model.PublicAccessRead)
	hz.writeFile(t, st, "lessons/index.html", []byte(lessonPage))

	for _, u := range dedicatedHost {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			inertOrNot(t, method+" "+u, hz.unsigned(t, method, u, nil), method, true)
		}
	}

	// Said in so many words, off is off; a value that is not true is off.
	for _, v := range []any{false, "true", 1} {
		hz.setConfigKey(t, st, storage.PublicActiveContentKey, v)
		for _, u := range dedicatedHost {
			inertOrNot(t, "GET "+u+" with the switch "+jsonOf(v), hz.unsigned(t, http.MethodGet, u, nil), http.MethodGet, true)
		}
	}
}

// On, the page runs on the dedicated host - path-style, virtual-hosted, and
// for a signed read of the same object - and stays inert on /s3 of filex's
// own address, where it would run as a page of filex.
//
// Break: drop the HostMatches condition from publicActiveContent - the /s3
// read answers without the policy.
func TestPublicActiveContent_OnRunsOnlyOnTheS3Host(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	st := hz.publicStorage(t, "lms-public", model.PublicAccessRead)
	hz.writeFile(t, st, "lessons/index.html", []byte(lessonPage))
	hz.setConfigKey(t, st, storage.PublicActiveContentKey, true)

	for _, addr := range dedicatedHost {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			inertOrNot(t, method+" "+addr, hz.unsigned(t, method, addr, nil), method, false)
		}
	}
	inertOrNot(t, "signed GET on the S3 host",
		hz.do(t, key, http.MethodGet, dedicatedHost[0]), http.MethodGet, false)

	under := baseRouter(hz, "")
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		anon := httptest.NewRequest(method, "https://app.filex.test/s3/lms-public/lessons/index.html", nil)
		inertOrNot(t, method+" unsigned on /s3", serveSigned(under, anon), method, true)
		inertOrNot(t, method+" signed on /s3",
			serveSigned(under, signed(t, key, method, "https://app.filex.test/s3/lms-public/lessons/index.html", hz.at)),
			method, true)
	}
}

// The switch means nothing on a storage that is not public: a signed read on
// the dedicated host stays inert even when the config carries it (the storage
// page drops it on save; a row written some other way must not matter).
func TestPublicActiveContent_PrivateStorageStaysInert(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	st := hz.storage(t, "main")
	hz.writeFile(t, st, "lessons/index.html", []byte(lessonPage))
	hz.setConfigKey(t, st, storage.PublicActiveContentKey, true)

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		inertOrNot(t, method+" signed, private storage",
			hz.do(t, key, method, "https://s3.filex.test/main/lessons/index.html"), method, true)
	}
}

func jsonOf(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// A page that runs is never kept and never confirmed with a 304, so turning
// the switch off takes effect at the next load (found by the 0.70.1 trial on
// a real install: a page a browser had opened while the switch was on still
// ran after it was turned off - the browser revalidated, got 304 with no
// policy, and kept the stored answer that had none).
//
// RED PROOF: drop the `runs` exception from serveObject's precondition check
// and the conditional GET with the switch on answers 304; drop the
// Cache-Control line and the 200 carries no "no-store".
func TestPublicActiveContent_RunningPageIsNeverCached(t *testing.T) {
	hz := newHarness(t, false)
	st := hz.publicStorage(t, "lms-public", model.PublicAccessRead)
	hz.writeFile(t, st, "lessons/index.html", []byte(lessonPage))
	hz.writeFile(t, st, "lessons/cover.png", []byte("\x89PNG\r\n\x1a\nnot really"))
	page := dedicatedHost[0]
	cover := "https://s3.filex.test/lms-public/lessons/cover.png"

	first := hz.unsigned(t, http.MethodGet, page, nil)
	etag, lastMod := first.Header().Get("ETag"), first.Header().Get("Last-Modified")
	if etag == "" || lastMod == "" {
		t.Fatalf("no validators on the page: ETag %q, Last-Modified %q", etag, lastMod)
	}
	conditional := []map[string]string{{"If-None-Match": etag}, {"If-Modified-Since": lastMod}}

	// Off: inert, and an inert answer may be cached and confirmed as before.
	for _, hdr := range conditional {
		if rec := hz.unsigned(t, http.MethodGet, page, hdr); rec.Code != http.StatusNotModified {
			t.Errorf("switch off, conditional GET %v = %d, want 304", hdr, rec.Code)
		}
	}
	if cc := first.Header().Get("Cache-Control"); strings.Contains(cc, "no-store") {
		t.Errorf("switch off: Cache-Control = %q, want the page cacheable", cc)
	}

	hz.setConfigKey(t, st, storage.PublicActiveContentKey, true)
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		for _, hdr := range append([]map[string]string{nil}, conditional...) {
			rec := hz.unsigned(t, method, page, hdr)
			inertOrNot(t, method+" switch on "+jsonOf(hdr), rec, method, false)
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Errorf("%s switch on %v: Cache-Control = %q, want no-store", method, hdr, cc)
			}
		}
	}
	// A failed If-Match is still refused: only the 304 is set aside.
	if rec := hz.unsigned(t, http.MethodGet, page, map[string]string{"If-Match": `"other"`}); rec.Code != http.StatusPreconditionFailed {
		t.Errorf("switch on, If-Match other = %d, want 412", rec.Code)
	}
	// An image never runs, so it caches as before, switch or not.
	img := hz.unsigned(t, http.MethodGet, cover, nil)
	if img.Code != http.StatusOK || strings.Contains(img.Header().Get("Cache-Control"), "no-store") {
		t.Errorf("image with the switch on = %d, Cache-Control %q, want 200 and cacheable", img.Code, img.Header().Get("Cache-Control"))
	}
	if rec := hz.unsigned(t, http.MethodGet, cover, map[string]string{"If-None-Match": img.Header().Get("ETag")}); rec.Code != http.StatusNotModified {
		t.Errorf("image conditional GET with the switch on = %d, want 304", rec.Code)
	}
	// The same page on /s3 of filex's own host stays inert and cacheable.
	under := baseRouter(hz, "")
	app := serveSigned(under, httptest.NewRequest(http.MethodGet, "https://app.filex.test/s3/lms-public/lessons/index.html", nil))
	inertOrNot(t, "GET on /s3 with the switch on", app, http.MethodGet, true)
	if cc := app.Header().Get("Cache-Control"); strings.Contains(cc, "no-store") {
		t.Errorf("/s3 with the switch on: Cache-Control = %q, want cacheable", cc)
	}

	// Off again: the next load is inert.
	hz.setConfigKey(t, st, storage.PublicActiveContentKey, false)
	inertOrNot(t, "GET after the switch is turned off", hz.unsigned(t, http.MethodGet, page, nil), http.MethodGet, true)
}
