package s3api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

func TestPublicBucketRefusedOnMultiTenant(t *testing.T) {
	hz := newHarness(t, true)
	st := hz.publicStorage(t, "lms-public", model.PublicAccessRead)
	hz.writeFile(t, st, "object.txt", []byte("x"))

	rec := hz.unsigned(t, http.MethodGet, "https://s3.filex.test/lms-public/object.txt", nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("multi-tenant anonymous GET = %d, want 403", rec.Code)
	}
	if code := errorCode(t, rec.Body.Bytes()); code != "AccessDenied" {
		t.Errorf("multi-tenant anonymous code = %q, want AccessDenied", code)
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
