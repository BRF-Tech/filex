package s3api_test

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/internal/e2edecrypt/enccopy"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
)

// A copy taken by listing (aws s3 sync, rclone, restic) opens (#641).
func TestEncryptedFolderCopiedOverS3Opens(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "p@example.com", "user")
	st := hz.storage(t, "main")
	enccopy.Seed(t, filepath.Join(hz.rootOf(t, st), "Kasa"))
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	rec := hz.do(t, key, http.MethodGet, s3Base+"?list-type=2&prefix=Kasa%2F")
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	to := filepath.Join(t.TempDir(), "Kasa")
	for _, k := range parseListing(t, rec.Body.Bytes()).keys() {
		if strings.HasSuffix(k, "/") {
			continue
		}
		got := hz.do(t, key, http.MethodGet, s3Base+k)
		if got.Code != http.StatusOK {
			t.Fatalf("get %s: %d", k, got.Code)
		}
		enccopy.Put(t, to, strings.TrimPrefix(k, "Kasa/"), got.Body.Bytes())
	}
	enccopy.Opens(t, to)
}
