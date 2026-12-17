package s3api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
)

func (hz *harness) publicStorage(t *testing.T, name, access string) *model.Storage {
	t.Helper()
	st := hz.storage(t, name)
	st.PublicAccess = access
	if err := hz.store.UpdateStorage(context.Background(), st); err != nil {
		t.Fatalf("update storage %s: %v", name, err)
	}
	return st
}

func (hz *harness) unsigned(t *testing.T, method, target string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, target, nil)
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	hz.h.ServeHTTP(rec, r)
	return rec
}

func TestPublicBucketServesObjectAnonymously(t *testing.T) {
	hz := newHarness(t, false)
	st := hz.publicStorage(t, "lms-public", model.PublicAccessRead)
	body := []byte("public lesson bytes")
	hz.writeFile(t, st, "lessons/intro.bin", body)
	hz.writeFile(t, st, ".filex-trash/private.bin", []byte("never"))

	get := hz.unsigned(t, http.MethodGet, "https://s3.filex.test/lms-public/lessons/intro.bin", nil)
	if get.Code != http.StatusOK {
		t.Fatalf("anonymous GET = %d: %s", get.Code, get.Body.String())
	}
	if get.Body.String() != string(body) {
		t.Fatalf("anonymous GET body = %q, want %q", get.Body.String(), body)
	}
	if get.Header().Get("Accept-Ranges") != "bytes" {
		t.Error("anonymous GET has no Accept-Ranges")
	}
	if get.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("anonymous GET is missing the served-file nosniff header")
	}

	hosted := hz.unsigned(t, http.MethodGet, "https://lms-public.s3.filex.test/lessons/intro.bin", nil)
	if hosted.Code != http.StatusOK || hosted.Body.String() != string(body) {
		t.Fatalf("virtual-hosted anonymous GET = %d %q", hosted.Code, hosted.Body.String())
	}

	rng := hz.unsigned(t, http.MethodGet, "https://s3.filex.test/lms-public/lessons/intro.bin", map[string]string{
		"Range": "bytes=0-5",
	})
	if rng.Code != http.StatusPartialContent {
		t.Fatalf("anonymous ranged GET = %d: %s", rng.Code, rng.Body.String())
	}
	if rng.Body.String() != "public" || rng.Header().Get("Content-Range") != "bytes 0-5/19" {
		t.Fatalf("ranged GET = %q, Content-Range %q", rng.Body.String(), rng.Header().Get("Content-Range"))
	}

	head := hz.unsigned(t, http.MethodHead, "https://s3.filex.test/lms-public/lessons/intro.bin", nil)
	if head.Code != http.StatusOK || head.Body.Len() != 0 {
		t.Fatalf("anonymous HEAD = %d, body %d bytes", head.Code, head.Body.Len())
	}
	if got := head.Header().Get("Content-Length"); got != "19" {
		t.Errorf("anonymous HEAD Content-Length = %q, want 19", got)
	}

	internal := hz.unsigned(t, http.MethodGet, "https://s3.filex.test/lms-public/.filex-trash/private.bin", nil)
	if internal.Code != http.StatusNotFound || errorCode(t, internal.Body.Bytes()) != "NoSuchKey" {
		t.Fatalf("internal path anonymous GET = %d %s", internal.Code, internal.Body.String())
	}
}

func TestPublicBucketRefusesListingAndWrites(t *testing.T) {
	hz := newHarness(t, false)
	st := hz.publicStorage(t, "lms-public", model.PublicAccessRead)
	hz.writeFile(t, st, "object.txt", []byte("keep"))
	root := hz.rootOf(t, st)

	for _, tc := range []struct {
		name   string
		method string
		target string
	}{
		{"bucket listing", http.MethodGet, "https://s3.filex.test/lms-public?list-type=2"},
		{"bucket HEAD", http.MethodHead, "https://s3.filex.test/lms-public"},
		{"put", http.MethodPut, "https://s3.filex.test/lms-public/new.txt"},
		{"post delete", http.MethodPost, "https://s3.filex.test/lms-public?delete"},
		{"delete", http.MethodDelete, "https://s3.filex.test/lms-public/object.txt"},
		{"multipart", http.MethodPost, "https://s3.filex.test/lms-public/object.txt?uploads"},
		{"object subresource", http.MethodGet, "https://s3.filex.test/lms-public/object.txt?tagging"},
		{"bucket location subresource", http.MethodGet, "https://s3.filex.test/lms-public?location"},
	} {
		rec := hz.unsigned(t, tc.method, tc.target, nil)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: %s %s = %d, want 403", tc.name, tc.method, tc.target, rec.Code)
			continue
		}
		if code := errorCode(t, rec.Body.Bytes()); code != "AccessDenied" && rec.Body.Len() > 0 {
			t.Errorf("%s: code = %q, want AccessDenied", tc.name, code)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); err == nil {
		t.Fatal("anonymous PUT created a file")
	}
	if _, err := os.Stat(filepath.Join(root, "object.txt")); err != nil {
		t.Fatalf("anonymous DELETE removed the object: %v", err)
	}
}

func TestPrivateAndDisabledBucketsRefuseAnonymous(t *testing.T) {
	hz := newHarness(t, false)
	private := hz.publicStorage(t, "private", model.PublicAccessPrivate)
	hz.writeFile(t, private, "secret.txt", []byte("secret"))
	disabled := hz.publicStorage(t, "disabled", model.PublicAccessRead)
	disabled.Enabled = false
	if err := hz.store.UpdateStorage(context.Background(), disabled); err != nil {
		t.Fatalf("disable storage: %v", err)
	}

	for _, target := range []string{
		"https://s3.filex.test/private/secret.txt",
		"https://s3.filex.test/disabled/secret.txt",
		"https://s3.filex.test/missing/secret.txt",
	} {
		rec := hz.unsigned(t, http.MethodGet, target, nil)
		if rec.Code != http.StatusForbidden {
			t.Errorf("anonymous GET %s = %d, want 403", target, rec.Code)
		}
		if code := errorCode(t, rec.Body.Bytes()); code != "AccessDenied" {
			t.Errorf("anonymous GET %s code = %q, want AccessDenied", target, code)
		}
	}
}

// On a multi-tenant install a tenant's administrator may make the tenant's
// own storage public (handlers/storages_public_access.go), so the unsigned
// read is served there too: the bucket name is unique across the install. A
// private storage of the same install still answers AccessDenied, and the
// public one stays read-only.
//
// Break: refuse every unsigned request when cfg.MultiTenant (the PR's first
// version) - the public GET answers 403.
func TestPublicBucketServedOnMultiTenant(t *testing.T) {
	hz := newHarness(t, true)
	st := hz.publicStorage(t, "lms-public", model.PublicAccessRead)
	hz.writeFile(t, st, "object.txt", []byte("x"))
	private := hz.publicStorage(t, "tenant-private", model.PublicAccessPrivate)
	hz.writeFile(t, private, "object.txt", []byte("secret"))

	rec := hz.unsigned(t, http.MethodGet, "https://s3.filex.test/lms-public/object.txt", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "x" {
		t.Fatalf("multi-tenant anonymous GET of a public storage = %d %q, want 200", rec.Code, rec.Body.String())
	}
	for _, tc := range []struct{ method, target string }{
		{http.MethodGet, "https://s3.filex.test/tenant-private/object.txt"},
		{http.MethodHead, "https://s3.filex.test/tenant-private/object.txt"},
		{http.MethodGet, "https://s3.filex.test/tenant-private?list-type=2"},
		{http.MethodGet, "https://s3.filex.test/lms-public?list-type=2"},
		{http.MethodPut, "https://s3.filex.test/lms-public/new.txt"},
		{http.MethodDelete, "https://s3.filex.test/lms-public/object.txt"},
	} {
		rec := hz.unsigned(t, tc.method, tc.target, nil)
		if rec.Code != http.StatusForbidden {
			t.Errorf("multi-tenant anonymous %s %s = %d, want 403", tc.method, tc.target, rec.Code)
		}
		if tc.method != http.MethodHead {
			if code := errorCode(t, rec.Body.Bytes()); code != "AccessDenied" {
				t.Errorf("multi-tenant anonymous %s %s code = %q, want AccessDenied", tc.method, tc.target, code)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(hz.rootOf(t, st), "new.txt")); err == nil {
		t.Fatal("anonymous PUT created a file")
	}
	if _, err := os.Stat(filepath.Join(hz.rootOf(t, st), "object.txt")); err != nil {
		t.Fatalf("anonymous DELETE removed the object: %v", err)
	}

	// A suspended tenant's public storage goes dark with its people.
	//
	// Break: drop the tenantSuspended check from servePublic - the GET after
	// the suspension answers 200.
	ctx := context.Background()
	acme, err := hz.store.CreateProvider(ctx, &model.Provider{Slug: "acme", Name: "acme", AuthType: "local", Enabled: true})
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	theirs := hz.publicStorage(t, "acme-public", model.PublicAccessRead)
	hz.writeFile(t, theirs, "object.txt", []byte("acme"))
	if err := hz.store.LinkProviderStorage(ctx, acme.ID, theirs.ID); err != nil {
		t.Fatalf("link: %v", err)
	}
	if rec := hz.unsigned(t, http.MethodGet, "https://s3.filex.test/acme-public/object.txt", nil); rec.Code != http.StatusOK {
		t.Fatalf("a running tenant's public storage = %d, want 200", rec.Code)
	}
	acme.Enabled = false
	if err := hz.store.UpdateProvider(ctx, acme); err != nil {
		t.Fatalf("suspend tenant: %v", err)
	}
	rec = hz.unsigned(t, http.MethodGet, "https://s3.filex.test/acme-public/object.txt", nil)
	if rec.Code != http.StatusForbidden || errorCode(t, rec.Body.Bytes()) != "AccessDenied" {
		t.Fatalf("a suspended tenant's public storage = %d %s, want 403 AccessDenied", rec.Code, rec.Body.String())
	}
}

// A private storage answers an unsigned HEAD and an unsigned listing the same
// as an unsigned GET: nothing is read, nothing is listed.
//
// Break: serve a HEAD of a private storage in servePublic (skip the
// public_access check for HEAD) - the HEAD answers 200.
func TestPrivateBucketRefusesAnonymousHeadAndList(t *testing.T) {
	hz := newHarness(t, false)
	private := hz.publicStorage(t, "private", model.PublicAccessPrivate)
	hz.writeFile(t, private, "secret.txt", []byte("secret"))
	for _, tc := range []struct{ method, target string }{
		{http.MethodHead, "https://s3.filex.test/private/secret.txt"},
		{http.MethodGet, "https://s3.filex.test/private?list-type=2"},
		{http.MethodGet, "https://s3.filex.test/private"},
		{http.MethodGet, "https://s3.filex.test/"},
		{http.MethodGet, "https://private.s3.filex.test/secret.txt"},
	} {
		rec := hz.unsigned(t, tc.method, tc.target, nil)
		if rec.Code != http.StatusForbidden {
			t.Errorf("anonymous %s %s = %d, want 403", tc.method, tc.target, rec.Code)
		}
		if rec.Code == http.StatusOK && tc.method == http.MethodGet && rec.Body.String() == "secret" {
			t.Errorf("anonymous %s %s read the private object", tc.method, tc.target)
		}
	}
}

func TestBadSignatureDoesNotFallBackToPublic(t *testing.T) {
	hz := newHarness(t, false)
	st := hz.publicStorage(t, "lms-public", model.PublicAccessRead)
	hz.writeFile(t, st, "object.txt", []byte("public"))
	u := hz.user(t, "s3@example.com", model.RoleUser)
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})

	forged := &protocolauth.IssuedKey{Key: key.Key, Secret: "not-the-real-secret-000000000000000000"}
	rec := hz.do(t, forged, http.MethodGet, "https://s3.filex.test/lms-public/object.txt")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bad signature GET = %d, want 403", rec.Code)
	}
	if code := errorCode(t, rec.Body.Bytes()); code != "SignatureDoesNotMatch" {
		t.Errorf("bad signature code = %q, want SignatureDoesNotMatch", code)
	}

	unsignedWithSignature := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "https://s3.filex.test/lms-public/object.txt?X-Amz-Signature=abc", nil)
	hz.h.ServeHTTP(unsignedWithSignature, req)
	if unsignedWithSignature.Code != http.StatusForbidden {
		t.Errorf("signature-looking query without auth = %d, want 403", unsignedWithSignature.Code)
	}
}

func TestSignedWritesStillWorkOnPublicBucket(t *testing.T) {
	hz := newHarness(t, false)
	hz.publicStorage(t, "lms-public", model.PublicAccessRead)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "backend"})

	put := hz.put(t, key, "https://s3.filex.test/lms-public/upload.bin", []byte("written"))
	if put.Code != http.StatusOK {
		t.Fatalf("signed PUT to public bucket = %d: %s", put.Code, put.Body.String())
	}
	// The public policy does not change the signed path's own permissions.
	got := hz.unsigned(t, http.MethodGet, "https://s3.filex.test/lms-public/upload.bin", nil)
	if got.Code != http.StatusOK || got.Body.String() != "written" {
		t.Fatalf("anonymous GET after signed PUT = %d %q", got.Code, got.Body.String())
	}
	del := hz.do(t, key, http.MethodDelete, "https://s3.filex.test/lms-public/upload.bin")
	if del.Code != http.StatusNoContent && del.Code != http.StatusOK {
		t.Fatalf("signed DELETE on public bucket = %d: %s", del.Code, del.Body.String())
	}
}

// A public bucket on its dedicated S3 host is its own origin, separate from
// the FileX app; active lesson content there must run, while the same object
// under /s3 on the app host must stay inert.
func TestPublicBucketActiveContentDropsInertCSPOnDedicatedHost(t *testing.T) {
	hz := newHarness(t, false)
	st := hz.publicStorage(t, "lms-public", model.PublicAccessRead)
	body := "<!doctype html><script>document.title='lesson'</script>"
	hz.writeFile(t, st, "lessons/index.html", []byte(body))

	for _, u := range []string{
		"https://s3.filex.test/lms-public/lessons/index.html",
		"https://lms-public.s3.filex.test/lessons/index.html",
	} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			rec := hz.unsigned(t, method, u, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s %s = %d: %s", method, u, rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
				t.Errorf("%s %s Content-Type = %q", method, u, got)
			}
			if got := rec.Header().Get("Content-Security-Policy"); got != "" {
				t.Errorf("%s %s Content-Security-Policy = %q, want none on dedicated host", method, u, got)
			}
			if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("%s %s X-Content-Type-Options = %q", method, u, got)
			}
		}
	}

	// On the app host the S3 handler is mounted under /s3 (chi strips the
	// prefix); the same public object must keep the inert app-origin policy.
	app := hz.unsigned(t, http.MethodGet, "https://file.37b.io/lms-public/lessons/index.html", nil)
	if app.Code != http.StatusOK || !strings.Contains(app.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("app-host /s3 public HTML = %d CSP %q, want inert sandbox", app.Code, app.Header().Get("Content-Security-Policy"))
	}
}
