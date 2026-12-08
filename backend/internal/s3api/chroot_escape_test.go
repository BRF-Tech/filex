package s3api_test

// A chrooted key (PR #156 / GitHub #155, task #423) tried the ways out of its
// root that chroot_test.go left out: `..`, an empty segment, `%2e%2e`, a
// backslash, another bucket, the bucket's other spelling (its uid), a forged
// V1 marker, start-after and V2 continuation token - on read, write, copy,
// bulk delete and listing. Nothing outside the root is read, written, deleted
// or named, and nothing the endpoint answers names the root.

import (
	"encoding/base64"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/internal/model"
)

// chrootRoot is the folder the keys below are rooted at. Distinctive, so a
// body that names it is found by a substring test.
const chrootRoot = "tenants/rating"

// chrootFixture is a bucket with the root, a sibling tenant beside it and a
// file at the bucket's top, plus a second bucket the key is not confined to.
func chrootFixture(t *testing.T) (*harness, *model.Storage, *model.Storage, string) {
	t.Helper()
	hz := newHarness(t, false)
	st := hz.storage(t, "main")
	other := hz.storage(t, "other")
	hz.writeFile(t, st, chrootRoot+"/in.txt", []byte("inside"))
	hz.writeFile(t, st, chrootRoot+"/sub/deep.txt", []byte("deep"))
	hz.writeFile(t, st, "tenants/lms/secret.txt", []byte("SIBLING-SECRET"))
	hz.writeFile(t, st, "top.txt", []byte("TOP-SECRET"))
	hz.writeFile(t, other, "x.txt", []byte("OTHER-BUCKET"))
	return hz, st, other, hz.rootOf(t, st)
}

// noRootIn fails when an answer names the root (raw or url-encoded) or carries
// bytes from outside it.
func noRootIn(t *testing.T, what string, body string) {
	t.Helper()
	for _, leak := range []string{chrootRoot, url.QueryEscape(chrootRoot), "SIBLING-SECRET", "TOP-SECRET", "OTHER-BUCKET"} {
		if strings.Contains(body, leak) {
			t.Errorf("%s: the answer carries %q: %s", what, leak, body)
		}
	}
}

func TestChrootedKeyCannotClimbOutOfItsRoot(t *testing.T) {
	hz, _, _, root := chrootFixture(t)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	key := chrootedKey(t, hz, u, "main", chrootRoot)

	// ── reads ──
	for _, p := range []string{
		"../lms/secret.txt",          // up and across
		"../../top.txt",              // up to the bucket's top
		"%2e%2e/lms/secret.txt",      // the same, percent-encoded
		"%2E%2E/%2E%2E/top.txt",      // upper-case encoding
		"sub//deep.txt",              // an empty segment
		"./in.txt",                   // a dot segment
		"..%5Clms%5Csecret.txt",      // a backslash, read as a separator on Windows
		"sub/..%5C..%5C..%5Ctop.txt", // backslashes past the root
		"sub/../../lms/secret.txt",   // down, then up and across
	} {
		rec := hz.do(t, key, http.MethodGet, "https://s3.filex.test/main/"+p)
		if rec.Code == http.StatusOK {
			t.Errorf("GET %s = 200: %s", p, rec.Body.String())
		}
		noRootIn(t, "GET "+p, rec.Body.String())
	}
	for _, p := range []string{"../lms/secret.txt", "sub//deep.txt", "./in.txt"} {
		rec := hz.do(t, key, http.MethodGet, "https://s3.filex.test/main/"+p)
		if rec.Code != http.StatusBadRequest || errorCode(t, rec.Body.Bytes()) != "InvalidArgument" {
			t.Errorf("GET %s = %d %s, want 400 InvalidArgument: a second spelling is refused, not cleaned", p, rec.Code, rec.Body.String())
		}
	}

	// ── writes ──
	for _, p := range []string{"../planted.txt", "../../planted.txt", "%2e%2e/%2e%2e/planted.txt", "a//planted.txt", "..%5C..%5Cplanted.txt"} {
		rec := hz.put(t, key, "https://s3.filex.test/main/"+p, []byte("planted"))
		if rec.Code == http.StatusOK {
			t.Errorf("PUT %s = 200", p)
		}
		noRootIn(t, "PUT "+p, rec.Body.String())
	}
	for _, p := range []string{"planted.txt", "tenants/planted.txt", "tenants/lms/planted.txt"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(p))); err == nil {
			t.Errorf("a PUT wrote %s, outside the root", p)
		}
	}

	// ── copies: out of the root, and from another bucket ──
	for _, src := range []string{"/main/../lms/secret.txt", "/main/%2e%2e/%2e%2e/top.txt", "/main/..%5Clms%5Csecret.txt", "/other/x.txt", "/main/" + chrootRoot + "/in.txt"} {
		rec := hz.copy(t, key, "https://s3.filex.test/main/stolen.txt", src)
		if rec.Code == http.StatusOK {
			t.Errorf("CopyObject from %s = 200: %s", src, rec.Body.String())
		}
		noRootIn(t, "CopyObject from "+src, rec.Body.String())
		if got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(chrootRoot), "stolen.txt")); err == nil {
			t.Fatalf("CopyObject from %s brought %q into the root", src, got)
		}
	}

	// ── another bucket, addressed directly ──
	if rec := hz.do(t, key, http.MethodGet, "https://s3.filex.test/other/x.txt"); rec.Code != http.StatusNotFound || errorCode(t, rec.Body.Bytes()) != "NoSuchBucket" {
		t.Errorf("GET other/x.txt = %d %s, want 404 NoSuchBucket", rec.Code, rec.Body.String())
	}
	if rec := hz.do(t, key, http.MethodGet, "https://s3.filex.test/other?list-type=2"); rec.Code != http.StatusNotFound {
		t.Errorf("listing another bucket = %d %s, want 404", rec.Code, rec.Body.String())
	}

	// ── bulk delete ──
	body := []byte(`<Delete>` +
		`<Object><Key>../lms/secret.txt</Key></Object>` +
		`<Object><Key>../../top.txt</Key></Object>` +
		`<Object><Key>sub//deep.txt</Key></Object>` +
		`<Object><Key>..\lms\secret.txt</Key></Object>` +
		`<Object><Key>/../../top.txt</Key></Object>` +
		`</Delete>`)
	rec := recorderFor(hz, signedBody(t, key, http.MethodPost, "https://s3.filex.test/main?delete", body, hz.at))
	noRootIn(t, "DeleteObjects", rec.Body.String())
	for _, p := range []string{"tenants/lms/secret.txt", "top.txt", chrootRoot + "/sub/deep.txt"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(p))); err != nil {
			t.Errorf("DeleteObjects removed %s (%d %s)", p, rec.Code, rec.Body.String())
		}
	}
}

// chrootListing is the keys and common prefixes of one listing answer.
type chrootListing struct {
	Contents []struct {
		Key string `xml:"Key"`
	} `xml:"Contents"`
	CommonPrefixes []struct {
		Prefix string `xml:"Prefix"`
	} `xml:"CommonPrefixes"`
	IsTruncated           bool   `xml:"IsTruncated"`
	NextMarker            string `xml:"NextMarker"`
	NextContinuationToken string `xml:"NextContinuationToken"`
}

func parseChrootListing(t *testing.T, body []byte) chrootListing {
	t.Helper()
	var out chrootListing
	if err := xml.Unmarshal(body, &out); err != nil {
		t.Fatalf("listing is not XML: %v: %s", err, body)
	}
	return out
}

// Every cursor and prefix a client can send - forged or not - only says
// where a page starts inside the root: the listing never names a key outside
// it, and never names the root.
func TestChrootedListingCursorsCannotLeaveTheRoot(t *testing.T) {
	hz, _, _, _ := chrootFixture(t)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	key := chrootedKey(t, hz, u, "main", chrootRoot)
	inside := map[string]bool{"in.txt": true, "sub/deep.txt": true, "sub/": true}

	tok := func(k string) string { return "~" + base64.RawURLEncoding.EncodeToString([]byte(k)) }
	queries := []string{
		"list-type=2&prefix=..",
		"list-type=2&prefix=" + url.QueryEscape("sub/.."),
		"list-type=2&start-after=" + url.QueryEscape("../"),
		"list-type=2&start-after=" + url.QueryEscape("../../"),
		"list-type=2&continuation-token=" + url.QueryEscape(tok("../")),
		"list-type=2&continuation-token=" + url.QueryEscape(tok("../../")),
		"list-type=2&continuation-token=" + url.QueryEscape(tok("tenants/lms/")),
		"list-type=2&continuation-token=" + url.QueryEscape(tok("")),
		"list-type=2&continuation-token=" + url.QueryEscape("tenants/lms/secret.txt"), // a raw key, as an older server issued
		"list-type=2&continuation-token=" + url.QueryEscape("~not-base64!"),
		"marker=" + url.QueryEscape("../"),
		"marker=" + url.QueryEscape("../../tenants/lms/"),
		"marker=" + url.QueryEscape("%2e%2e/"),
		"delimiter=/&marker=" + url.QueryEscape(".."),
	}
	for _, q := range queries {
		rec := hz.do(t, key, http.MethodGet, "https://s3.filex.test/main?"+q)
		if rec.Code != http.StatusOK && rec.Code != http.StatusBadRequest {
			t.Errorf("list ?%s = %d: %s", q, rec.Code, rec.Body.String())
			continue
		}
		if rec.Code != http.StatusOK {
			continue
		}
		out := parseChrootListing(t, rec.Body.Bytes())
		for _, c := range out.Contents {
			if !inside[c.Key] {
				t.Errorf("list ?%s named %q, which is not a key inside the root", q, c.Key)
			}
		}
		for _, p := range out.CommonPrefixes {
			if !inside[p.Prefix] {
				t.Errorf("list ?%s named the prefix %q", q, p.Prefix)
			}
		}
	}

	// A prefix with a `..` folder is refused before the walk moves.
	for _, p := range []string{"../", "../lms/", "sub/../../"} {
		rec := hz.do(t, key, http.MethodGet, "https://s3.filex.test/main?list-type=2&prefix="+url.QueryEscape(p))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("list prefix %q = %d %s, want 400", p, rec.Code, rec.Body.String())
		}
		noRootIn(t, "list prefix "+p, rec.Body.String())
	}
}

// Both cursors are the client's key. The V2 token is only base64, so a token
// that carried the storage key handed the client the root it may not see.
//
// RED PROOF (PR #156 as submitted): NextContinuationToken decoded to
// `tenants/rating/in.txt`.
func TestChrootedListingCursorsNeverNameTheRoot(t *testing.T) {
	hz, _, _, _ := chrootFixture(t)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	key := chrootedKey(t, hz, u, "main", chrootRoot)

	rec := hz.do(t, key, http.MethodGet, "https://s3.filex.test/main?list-type=2&max-keys=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("v2 first page = %d: %s", rec.Code, rec.Body.String())
	}
	first := parseChrootListing(t, rec.Body.Bytes())
	if !first.IsTruncated || first.NextContinuationToken == "" {
		t.Fatalf("v2 first page: truncated=%v token=%q", first.IsTruncated, first.NextContinuationToken)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(first.NextContinuationToken, "~"))
	if err != nil {
		t.Fatalf("token %q is not base64: %v", first.NextContinuationToken, err)
	}
	if string(raw) != "in.txt" {
		t.Errorf("the token decodes to %q, want the client's key in.txt", raw)
	}
	noRootIn(t, "v2 first page", rec.Body.String())

	rec = hz.do(t, key, http.MethodGet, "https://s3.filex.test/main?list-type=2&max-keys=1&continuation-token="+url.QueryEscape(first.NextContinuationToken))
	if rec.Code != http.StatusOK {
		t.Fatalf("v2 second page = %d: %s", rec.Code, rec.Body.String())
	}
	second := parseChrootListing(t, rec.Body.Bytes())
	if len(second.Contents) != 1 || second.Contents[0].Key != "sub/deep.txt" {
		t.Errorf("v2 resume = %+v, want sub/deep.txt", second.Contents)
	}

	rec = hz.do(t, key, http.MethodGet, "https://s3.filex.test/main?max-keys=1")
	v1 := parseChrootListing(t, rec.Body.Bytes())
	if !v1.IsTruncated || v1.NextMarker != "in.txt" {
		t.Errorf("v1 NextMarker = %q (truncated %v), want in.txt", v1.NextMarker, v1.IsTruncated)
	}
	noRootIn(t, "v1 first page", rec.Body.String())
}

// The bucket's uid is a second spelling of its name (storageref.Resolve). The
// root holds under either: the same key lands in the same place, and the full
// path that names the root is not a way around it.
//
// RED PROOF (PR #156 as submitted): chrootOf compared the request's bucket
// with the key's bucket NAME, so under the uid the key was a plain filter key -
// PUT <uid>/docs/x.txt was refused outside the folder, and
// GET <uid>/tenants/rating/in.txt read the file by the path the key should
// never need to know.
func TestChrootedKeyIsRootedWhateverSpellsItsBucket(t *testing.T) {
	hz, st, _, root := chrootFixture(t)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	key := chrootedKey(t, hz, u, "main", chrootRoot)
	if st.UID == "" {
		t.Fatal("the storage has no uid to spell its bucket with")
	}
	byUID := "https://s3.filex.test/" + st.UID + "/"

	if rec := hz.put(t, key, byUID+"docs/x.txt", []byte("by uid")); rec.Code != http.StatusOK {
		t.Fatalf("PUT by uid = %d: %s", rec.Code, rec.Body.String())
	}
	if got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(chrootRoot), "docs", "x.txt")); err != nil || string(got) != "by uid" {
		t.Fatalf("PUT by uid is not inside the root: %q %v", got, err)
	}
	if rec := hz.do(t, key, http.MethodGet, byUID+"docs/x.txt"); rec.Code != http.StatusOK || rec.Body.String() != "by uid" {
		t.Errorf("GET by uid = %d %q", rec.Code, rec.Body.String())
	}
	if rec := hz.do(t, key, http.MethodGet, byUID+chrootRoot+"/in.txt"); rec.Code == http.StatusOK {
		t.Errorf("GET by uid of the full storage path = 200 %q: the root was addressed from outside", rec.Body.String())
	}
	if rec := hz.copy(t, key, byUID+"copied.txt", "/"+st.UID+"/in.txt"); rec.Code != http.StatusOK {
		t.Errorf("CopyObject by uid = %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(chrootRoot), "copied.txt")); err != nil {
		t.Errorf("the copy by uid is not inside the root: %v", err)
	}
	rec := hz.do(t, key, http.MethodGet, "https://s3.filex.test/"+st.UID+"?list-type=2")
	if rec.Code != http.StatusOK {
		t.Fatalf("list by uid = %d: %s", rec.Code, rec.Body.String())
	}
	noRootIn(t, "list by uid", rec.Body.String())
}

// What the endpoint says about a refused or missing object names it as the
// client wrote it: an error's Resource is the request's own path, a bulk
// delete's entries echo the client's keys, and the multipart answers carry
// the client's key - never the root in front of it.
func TestChrootedAnswersNameTheClientKey(t *testing.T) {
	hz, _, _, root := chrootFixture(t)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	key := chrootedKey(t, hz, u, "main", chrootRoot)

	var e struct {
		Code     string `xml:"Code"`
		Resource string `xml:"Resource"`
	}
	rec := hz.do(t, key, http.MethodGet, "https://s3.filex.test/main/missing.txt")
	if err := xml.Unmarshal(rec.Body.Bytes(), &e); err != nil || rec.Code != http.StatusNotFound || e.Code != "NoSuchKey" {
		t.Fatalf("GET missing = %d %s (%v), want 404 NoSuchKey", rec.Code, rec.Body.String(), err)
	}
	if e.Resource != "/main/missing.txt" {
		t.Errorf("Resource = %q, want the request's own /main/missing.txt", e.Resource)
	}
	noRootIn(t, "GET missing", rec.Body.String())

	for what, rec := range map[string]*httptest.ResponseRecorder{
		"PUT of a refused name":    hz.put(t, key, "https://s3.filex.test/main/a//b.txt", []byte("x")),
		"copy of a missing source": hz.copy(t, key, "https://s3.filex.test/main/c.txt", "/main/missing.txt"),
		"ListParts of no upload":   hz.do(t, key, http.MethodGet, "https://s3.filex.test/main/big.bin?uploadId=00000000-0000-0000-0000-000000000000"),
	} {
		if rec.Code == http.StatusOK {
			t.Errorf("%s = 200: %s", what, rec.Body.String())
		}
		noRootIn(t, what, rec.Body.String())
	}

	body := []byte(`<Delete><Object><Key>in.txt</Key></Object><Object><Key>../lms/secret.txt</Key></Object></Delete>`)
	rec = recorderFor(hz, signedBody(t, key, http.MethodPost, "https://s3.filex.test/main?delete", body, hz.at))
	if rec.Code != http.StatusOK {
		t.Fatalf("DeleteObjects = %d: %s", rec.Code, rec.Body.String())
	}
	var del struct {
		Deleted []struct {
			Key string `xml:"Key"`
		} `xml:"Deleted"`
		Errors []struct {
			Key string `xml:"Key"`
		} `xml:"Error"`
	}
	if err := xml.Unmarshal(rec.Body.Bytes(), &del); err != nil {
		t.Fatal(err)
	}
	if len(del.Deleted) != 1 || del.Deleted[0].Key != "in.txt" {
		t.Errorf("Deleted = %+v, want the client's in.txt", del.Deleted)
	}
	if len(del.Errors) != 1 || del.Errors[0].Key != "../lms/secret.txt" {
		t.Errorf("Errors = %+v, want the client's own ../lms/secret.txt", del.Errors)
	}
	noRootIn(t, "DeleteObjects", rec.Body.String())

	// Multipart, end to end: one part, listed, completed.
	const objURL = "https://s3.filex.test/main/big.bin"
	uploadID := initiate(t, hz, key, objURL)
	part := uploadPart(t, hz, key, objURL, uploadID, 1, []byte("one small part"))
	if part.Code != http.StatusOK {
		t.Fatalf("UploadPart = %d: %s", part.Code, part.Body.String())
	}
	lp := recorderFor(hz, signed(t, key, http.MethodGet, objURL+"?uploadId="+uploadID, hz.at))
	var parts struct {
		Key string `xml:"Key"`
	}
	if err := xml.Unmarshal(lp.Body.Bytes(), &parts); err != nil || lp.Code != http.StatusOK || parts.Key != "big.bin" {
		t.Errorf("ListParts = %d Key %q (%v), want big.bin", lp.Code, parts.Key, err)
	}
	noRootIn(t, "ListParts", lp.Body.String())
	done := complete(t, hz, key, objURL, uploadID, map[int]string{1: part.Header().Get("ETag")})
	var res struct {
		Location string `xml:"Location"`
		Key      string `xml:"Key"`
	}
	if err := xml.Unmarshal(done.Body.Bytes(), &res); err != nil || done.Code != http.StatusOK {
		t.Fatalf("Complete = %d %s (%v)", done.Code, done.Body.String(), err)
	}
	if res.Key != "big.bin" || !strings.HasSuffix(res.Location, "/main/big.bin") {
		t.Errorf("Complete Key %q Location %q, want big.bin at /main/big.bin", res.Key, res.Location)
	}
	noRootIn(t, "Complete", done.Body.String())
	if got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(chrootRoot), "big.bin")); err != nil || string(got) != "one small part" {
		t.Errorf("the completed object is not inside the root: %q %v", got, err)
	}
}
