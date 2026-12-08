package s3api_test

// Chroot confinement: a key minted with chroot=true is rooted at its prefix
// mount-style — the client speaks in keys relative to the root and never
// learns the prefix exists. This is what lets an application that treats its
// bucket as its whole namespace live one-prefix-per-tenant inside a shared
// bucket, unchanged.

import (
	"context"
	"encoding/xml"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
)

func chrootedKey(t *testing.T, hz *harness, u *model.User, bucket, prefix string) *protocolauth.IssuedKey {
	t.Helper()
	return hz.key(t, u, protocolauth.IssueRequest{Label: "app", Bucket: bucket, Prefix: prefix, Chroot: true})
}

// The round trip, end to end: write relative, read relative, and on the disk
// the bytes sit under the root the key is confined to.
func TestChrootedKeyWritesAndReadsRelativeToItsRoot(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	key := chrootedKey(t, hz, u, "main", "apps/rating")

	body := []byte("tenant bytes")
	rec := hz.put(t, key, "https://s3.filex.test/main/docs/report.txt", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d: %s", rec.Code, rec.Body.String())
	}
	// On the storage the object carries the prefix the client never saw.
	if _, err := os.Stat(filepath.Join(hz.rootOf(t, st), "apps", "rating", "docs", "report.txt")); err != nil {
		t.Fatalf("object is not at the rooted path: %v", err)
	}
	got := hz.do(t, key, http.MethodGet, "https://s3.filex.test/main/docs/report.txt")
	if got.Code != http.StatusOK || got.Body.String() != string(body) {
		t.Fatalf("GET = %d %q", got.Code, got.Body.String())
	}
	del := hz.do(t, key, http.MethodDelete, "https://s3.filex.test/main/docs/report.txt")
	if del.Code != http.StatusNoContent && del.Code != http.StatusOK {
		t.Fatalf("DELETE = %d: %s", del.Code, del.Body.String())
	}
}

// The listing is the root, not the bucket: keys come back stripped, folders
// too, and nothing outside the root appears at all.
func TestChrootedListingIsTheRoot(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	root := hz.rootOf(t, st)
	for rel, content := range map[string]string{
		"apps/rating/a/1.txt": "1",
		"apps/rating/b/2.txt": "2",
		"apps/rating/top.txt": "t",
		"apps/lms/other.txt":  "o",
		"elsewhere.txt":       "e",
	} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	key := chrootedKey(t, hz, u, "main", "apps/rating")

	rec := hz.do(t, key, http.MethodGet, "https://s3.filex.test/main?list-type=2&prefix=&delimiter=/")
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Contents []struct {
			Key string `xml:"Key"`
		} `xml:"Contents"`
		CommonPrefixes []struct {
			Prefix string `xml:"Prefix"`
		} `xml:"CommonPrefixes"`
	}
	if err := xml.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	for _, c := range out.Contents {
		keys[c.Key] = true
	}
	if !keys["top.txt"] {
		t.Errorf("top.txt missing from %v", keys)
	}
	for _, c := range out.Contents {
		if c.Key == "apps/rating/top.txt" || c.Key == "elsewhere.txt" || c.Key == "apps/lms/other.txt" {
			t.Errorf("unstripped or foreign key in listing: %q", c.Key)
		}
	}
	prefixes := map[string]bool{}
	for _, cp := range out.CommonPrefixes {
		prefixes[cp.Prefix] = true
	}
	if !prefixes["a/"] || !prefixes["b/"] {
		t.Errorf("common prefixes = %v, want a/ and b/ stripped of the root", prefixes)
	}
}

// A nested prefix query is relative to the root too.
func TestChrootedListingHonoursARelativePrefix(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	root := hz.rootOf(t, st)
	for _, rel := range []string{"apps/rating/a/1.txt", "apps/rating/b/2.txt"} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	key := chrootedKey(t, hz, u, "main", "apps/rating")

	rec := hz.do(t, key, http.MethodGet, "https://s3.filex.test/main?list-type=2&prefix=a/")
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "<Key>a/1.txt</Key>") {
		t.Errorf("want stripped <Key>a/1.txt</Key> in %s", body)
	}
	if strings.Contains(body, "b/2.txt") || strings.Contains(body, "apps/rating") {
		t.Errorf("foreign or unstripped key in %s", body)
	}
}

// Escape is not a spelling the client can produce: every key is joined under
// the root, so even a determined writer lands inside it — and the ordinary
// confinement filter agrees with every key the join can produce.
func TestChrootedKeyCannotReachOutsideItsRoot(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	key := chrootedKey(t, hz, u, "main", "apps/rating")

	rec := hz.put(t, key, "https://s3.filex.test/main/../../escape.txt", []byte("x"))
	if rec.Code == http.StatusOK {
		if _, err := os.Stat(filepath.Join(hz.rootOf(t, st), "escape.txt")); err == nil {
			t.Fatal("escape.txt exists at the storage root — the root was escaped")
		}
	}
	// A path with .. segments is refused outright (one spelling per path),
	// which is the expected answer here.
	if rec.Code != http.StatusBadRequest {
		t.Logf("PUT with traversal = %d (not a successful escape, acceptable)", rec.Code)
	}
}

// A copy inside the root addresses both ends relative to it.
func TestChrootedCopyStaysInsideTheRoot(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	key := chrootedKey(t, hz, u, "main", "apps/rating")

	if rec := hz.put(t, key, "https://s3.filex.test/main/src.txt", []byte("copy me")); rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d: %s", rec.Code, rec.Body.String())
	}
	r := signed(t, key, http.MethodPut, "https://s3.filex.test/main/dst.txt", hz.at)
	r.Header.Set("x-amz-copy-source", "/main/src.txt")
	rec := recorderFor(hz, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("CopyObject = %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(hz.rootOf(t, st), "apps", "rating", "dst.txt")); err != nil {
		t.Fatalf("copy is not at the rooted path: %v", err)
	}
}

func TestChrootedListingPaginationSpeaksClientKeys(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	for _, rel := range []string{"apps/rating/1.txt", "apps/rating/2.txt", "apps/rating/3.txt"} {
		hz.writeFile(t, st, rel, []byte("x"))
	}
	key := chrootedKey(t, hz, u, "main", "apps/rating")
	type listPage struct {
		Contents []struct {
			Key string `xml:"Key"`
		} `xml:"Contents"`
		IsTruncated           bool   `xml:"IsTruncated"`
		NextMarker            string `xml:"NextMarker"`
		NextContinuationToken string `xml:"NextContinuationToken"`
	}
	keysOf := func(page listPage) []string {
		keys := make([]string, 0, len(page.Contents))
		for _, c := range page.Contents {
			keys = append(keys, c.Key)
		}
		return keys
	}

	rec := hz.do(t, key, http.MethodGet, "https://s3.filex.test/main?max-keys=2")
	if rec.Code != http.StatusOK {
		t.Fatalf("v1 first page = %d: %s", rec.Code, rec.Body.String())
	}
	var v1 listPage
	if err := xml.Unmarshal(rec.Body.Bytes(), &v1); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(keysOf(v1), ","); got != "1.txt,2.txt" {
		t.Fatalf("v1 first keys = %q", got)
	}
	if !v1.IsTruncated || v1.NextMarker != "2.txt" {
		t.Fatalf("v1 pagination = truncated:%v marker:%q, want a client-relative marker", v1.IsTruncated, v1.NextMarker)
	}
	rec = hz.do(t, key, http.MethodGet, "https://s3.filex.test/main?max-keys=2&marker="+url.QueryEscape(v1.NextMarker))
	if rec.Code != http.StatusOK {
		t.Fatalf("v1 second page = %d: %s", rec.Code, rec.Body.String())
	}
	var v1next listPage
	if err := xml.Unmarshal(rec.Body.Bytes(), &v1next); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(keysOf(v1next), ","); got != "3.txt" || v1next.IsTruncated {
		t.Fatalf("v1 second keys = %q truncated:%v", got, v1next.IsTruncated)
	}

	rec = hz.do(t, key, http.MethodGet, "https://s3.filex.test/main?list-type=2&max-keys=2")
	if rec.Code != http.StatusOK {
		t.Fatalf("v2 first page = %d: %s", rec.Code, rec.Body.String())
	}
	var v2 listPage
	if err := xml.Unmarshal(rec.Body.Bytes(), &v2); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(keysOf(v2), ","); got != "1.txt,2.txt" {
		t.Fatalf("v2 first keys = %q", got)
	}
	if !v2.IsTruncated || v2.NextContinuationToken == "" {
		t.Fatalf("v2 pagination = truncated:%v token:%q", v2.IsTruncated, v2.NextContinuationToken)
	}
	rec = hz.do(t, key, http.MethodGet, "https://s3.filex.test/main?list-type=2&max-keys=2&continuation-token="+url.QueryEscape(v2.NextContinuationToken))
	if rec.Code != http.StatusOK {
		t.Fatalf("v2 second page = %d: %s", rec.Code, rec.Body.String())
	}
	var v2next listPage
	if err := xml.Unmarshal(rec.Body.Bytes(), &v2next); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(keysOf(v2next), ","); got != "3.txt" || v2next.IsTruncated {
		t.Fatalf("v2 second keys = %q truncated:%v", got, v2next.IsTruncated)
	}
}

func TestChrootedBulkDeleteNamesClientKeys(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	hz.writeFile(t, st, "apps/rating/a.txt", []byte("a"))
	hz.writeFile(t, st, "apps/rating/b.txt", []byte("b"))
	key := chrootedKey(t, hz, u, "main", "apps/rating")

	body := []byte(`<Delete><Object><Key>a.txt</Key></Object><Object><Key>b.txt</Key></Object></Delete>`)
	rec := recorderFor(hz, signedBody(t, key, http.MethodPost, "https://s3.filex.test/main?delete", body, hz.at))
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk delete = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "<Key>a.txt</Key>") || strings.Contains(rec.Body.String(), "apps/rating") {
		t.Fatalf("bulk delete answer does not speak client keys: %s", rec.Body.String())
	}
	for _, rel := range []string{"a.txt", "b.txt"} {
		if _, err := os.Stat(filepath.Join(hz.rootOf(t, st), "apps", "rating", rel)); err == nil {
			t.Errorf("%s was not deleted inside the root", rel)
		}
	}
}

// The multipart handshake speaks in client keys: initiate and complete echo
// the key the client wrote, not the storage's path.
func TestChrootedMultipartEchoesTheClientKey(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	key := chrootedKey(t, hz, u, "main", "apps/rating")

	rec := hz.do(t, key, http.MethodPost, "https://s3.filex.test/main/big.bin?uploads")
	if rec.Code != http.StatusOK {
		t.Fatalf("initiate = %d: %s", rec.Code, rec.Body.String())
	}
	var init struct {
		Key      string `xml:"Key"`
		UploadID string `xml:"UploadId"`
	}
	if err := xml.Unmarshal(rec.Body.Bytes(), &init); err != nil {
		t.Fatal(err)
	}
	if init.Key != "big.bin" {
		t.Errorf("initiate Key = %q, want big.bin (client-relative)", init.Key)
	}
	if init.UploadID == "" {
		t.Fatal("no upload id")
	}
	_ = st
}

// Chroot without a prefix is the whole bucket in disguise — refused at issue.
func TestChrootNeedsAPrefix(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	hz.storage(t, "main")
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("issue panicked: %v", r)
		}
	}()
	// hz.key fails the test on error, so issue directly here.
	_, err := hz.res.Issue(context.Background(), protocolauth.IssueRequest{User: u, Bucket: "main", Chroot: true})
	if err == nil {
		t.Fatal("chroot without a prefix was issued — it is the whole bucket in disguise")
	}
}

// The filter semantics every existing key carries are unchanged: full paths
// required, everything outside refused.
func TestNonChrootConfinedKeyStillFilters(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "app", Bucket: "main", Prefix: "apps/rating"})

	// A relative-looking write is just a key outside the root for a filtered
	// key: refused.
	rec := hz.put(t, key, "https://s3.filex.test/main/docs/report.txt", []byte("x"))
	if rec.Code == http.StatusOK {
		t.Error("filtered key wrote outside its root")
	}
	// The full path writes, as documented.
	rec = hz.put(t, key, "https://s3.filex.test/main/apps/rating/docs/report.txt", []byte("x"))
	if rec.Code != http.StatusOK {
		t.Errorf("filtered key could not write its full path: %d: %s", rec.Code, rec.Body.String())
	}
	_ = st
}
