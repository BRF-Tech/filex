package s3api_test

// Virtual buckets: a key minted with virtual_bucket answers to a bucket name
// of its own and no other. The backing is the ordinary (bucket, prefix,
// chroot) triple — here storage `apps`, prefix `agp`, chroot — so a client
// that writes `/agp/request_logs/x` is translated back to `apps` at the edge
// and the chroot join lands the bytes at `agp/request_logs/x` in the storage,
// while the client never learns the backing storage exists.

import (
	"context"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
)

// virtualKey mints the shape the feature exists for: backing bucket `apps`,
// rooted at prefix `agp`, answering to the bucket name `agp` alone.
func virtualKey(t *testing.T, hz *harness, u *model.User) *protocolauth.IssuedKey {
	t.Helper()
	return hz.key(t, u, protocolauth.IssueRequest{
		Label: "agp", Bucket: "apps", Prefix: "agp", Chroot: true, VirtualBucket: "agp",
	})
}

// The round trip, end to end: the client speaks of a bucket that is not a
// storage at all, and the bytes land under the backing prefix the client
// never saw.
func TestVirtualBucketRoundTrip(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "apps")
	key := virtualKey(t, hz, u)

	body := []byte("tenant bytes")
	rec := hz.put(t, key, "https://s3.filex.test/agp/request_logs/x", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d: %s", rec.Code, rec.Body.String())
	}
	// On the storage the object carries backing bucket AND prefix: apps is
	// the storage, agp/ the chroot root, request_logs/x the client key.
	if _, err := os.Stat(filepath.Join(hz.rootOf(t, st), "agp", "request_logs", "x")); err != nil {
		t.Fatalf("object is not at the backing path: %v", err)
	}
	got := hz.do(t, key, http.MethodGet, "https://s3.filex.test/agp/request_logs/x")
	if got.Code != http.StatusOK || got.Body.String() != string(body) {
		t.Fatalf("GET = %d %q", got.Code, got.Body.String())
	}
	head := hz.do(t, key, http.MethodHead, "https://s3.filex.test/agp")
	if head.Code != http.StatusOK {
		t.Errorf("HeadBucket on the virtual name = %d, want 200", head.Code)
	}
	del := hz.do(t, key, http.MethodDelete, "https://s3.filex.test/agp/request_logs/x")
	if del.Code != http.StatusNoContent && del.Code != http.StatusOK {
		t.Fatalf("DELETE = %d: %s", del.Code, del.Body.String())
	}
}

// Virtual-hosted addressing names the same bucket in the host label, and the
// two styles must agree — a client that can write through one and not read
// through the other is a client broken by the rename.
func TestVirtualBucketVirtualHostedAddressing(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	hz.storage(t, "apps")
	key := virtualKey(t, hz, u)

	if rec := hz.put(t, key, "https://agp.s3.filex.test/request_logs/y", []byte("hosted")); rec.Code != http.StatusOK {
		t.Fatalf("virtual-hosted PUT = %d: %s", rec.Code, rec.Body.String())
	}
	got := hz.do(t, key, http.MethodGet, "https://agp.s3.filex.test/request_logs/y")
	if got.Code != http.StatusOK || got.Body.String() != "hosted" {
		t.Fatalf("virtual-hosted GET = %d %q", got.Code, got.Body.String())
	}
	if rec := hz.do(t, key, http.MethodHead, "https://agp.s3.filex.test/"); rec.Code != http.StatusOK {
		t.Errorf("virtual-hosted HeadBucket = %d, want 200", rec.Code)
	}
	// …and the backing storage's own name must NOT resolve as a host label
	// either: strict means strict in both addressing styles.
	if rec := hz.do(t, key, http.MethodHead, "https://apps.s3.filex.test/"); rec.Code != http.StatusNotFound {
		t.Errorf("virtual-hosted backing bucket = %d, want 404", rec.Code)
	}
}

// The listing is the client-facing namespace: keys stripped of the root, and
// the bucket named as the client calls it — never `apps`.
func TestVirtualBucketListingSpeaksClientNames(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "apps")
	for rel, content := range map[string]string{
		"agp/request_logs/1.txt": "1",
		"agp/request_logs/2.txt": "2",
		"agp/other.txt":          "o",
		"lms/foreign.txt":        "f",
	} {
		hz.writeFile(t, st, rel, []byte(content))
	}
	key := virtualKey(t, hz, u)

	rec := hz.do(t, key, http.MethodGet, "https://s3.filex.test/agp?list-type=2&delimiter=/")
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "<Name>agp</Name>") {
		t.Errorf("listing names the backing bucket, not the virtual one: %s", body)
	}
	if strings.Contains(body, "apps") || strings.Contains(body, "lms") {
		t.Errorf("backing or foreign names leak into the listing: %s", body)
	}
	if !strings.Contains(body, "<Key>other.txt</Key>") {
		t.Errorf("stripped key missing: %s", body)
	}
	if !strings.Contains(body, "<Prefix>request_logs/</Prefix>") {
		t.Errorf("stripped common prefix missing: %s", body)
	}

	// ListBuckets is the virtual name and nothing else — the backing storage
	// is the one bucket this key can see, and the client knows it as `agp`.
	hz.storage(t, "foreign")
	rec = hz.do(t, key, http.MethodGet, "https://s3.filex.test/")
	if rec.Code != http.StatusOK {
		t.Fatalf("ListBuckets = %d: %s", rec.Code, rec.Body.String())
	}
	names := listBuckets(t, rec.Body.Bytes())
	if len(names) != 1 || names[0] != "agp" {
		t.Fatalf("buckets = %v, want exactly [agp]", names)
	}
}

// Strict semantics: the backing bucket's own name, its storage uid and every
// foreign bucket are NoSuchBucket — the virtual name is the whole namespace.
func TestVirtualBucketRefusesEveryOtherName(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "apps")
	hz.storage(t, "foreign")
	key := virtualKey(t, hz, u)

	cases := []struct {
		name   string
		method string
		target string
	}{
		{"backing get", http.MethodGet, "https://s3.filex.test/apps/request_logs/x"},
		{"backing put", http.MethodPut, "https://s3.filex.test/apps/request_logs/x"},
		{"backing delete", http.MethodDelete, "https://s3.filex.test/apps/request_logs/x"},
		{"backing head", http.MethodHead, "https://s3.filex.test/apps"},
		{"backing list", http.MethodGet, "https://s3.filex.test/apps?list-type=2"},
		{"backing create", http.MethodPut, "https://s3.filex.test/apps"},
		{"backing uid", http.MethodGet, "https://s3.filex.test/" + st.UID + "/request_logs/x"},
		{"backing hosted", http.MethodGet, "https://apps.s3.filex.test/request_logs/x"},
		{"foreign get", http.MethodGet, "https://s3.filex.test/foreign/x"},
		{"foreign head", http.MethodHead, "https://s3.filex.test/foreign"},
	}
	for _, c := range cases {
		rec := hz.do(t, key, c.method, c.target)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: %s %s = %d, want 404", c.name, c.method, c.target, rec.Code)
			continue
		}
		if c.method != http.MethodHead {
			if code := errorCode(t, rec.Body.Bytes()); code != "NoSuchBucket" {
				t.Errorf("%s: code = %q, want NoSuchBucket", c.name, code)
			}
		}
	}
}

// A rename is not an escape hatch: traversal is still the ordinary key
// validation's refusal, virtual bucket or not.
func TestVirtualBucketTraversalIsStillRefused(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "apps")
	key := virtualKey(t, hz, u)

	rec := hz.put(t, key, "https://s3.filex.test/agp/../escape.txt", []byte("x"))
	if rec.Code == http.StatusOK {
		if _, err := os.Stat(filepath.Join(hz.rootOf(t, st), "escape.txt")); err == nil {
			t.Fatal("escape.txt exists outside the root — the confinement was escaped")
		}
		t.Fatal("a traversal key was accepted")
	}
}

// A copy inside the virtual bucket addresses both ends in client spelling;
// a source named by the backing bucket's own name is not a source at all.
func TestVirtualBucketCopy(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "apps")
	key := virtualKey(t, hz, u)

	if rec := hz.put(t, key, "https://s3.filex.test/agp/src.txt", []byte("copy me")); rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d: %s", rec.Code, rec.Body.String())
	}

	// Virtual source, virtual destination — the ordinary case.
	r := signed(t, key, http.MethodPut, "https://s3.filex.test/agp/dst.txt", hz.at)
	r.Header.Set("x-amz-copy-source", "/agp/src.txt")
	rec := recorderFor(hz, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("CopyObject virtual→virtual = %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(hz.rootOf(t, st), "agp", "dst.txt")); err != nil {
		t.Fatalf("copy is not at the backing path: %v", err)
	}

	// A source spelled with the backing bucket's name must be refused:
	// answering it would confirm the backing storage exists.
	r = signed(t, key, http.MethodPut, "https://s3.filex.test/agp/dst2.txt", hz.at)
	r.Header.Set("x-amz-copy-source", "/apps/agp/src.txt")
	rec = recorderFor(hz, r)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("CopyObject backing→virtual = %d, want 404: %s", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec.Body.Bytes()); code != "NoSuchBucket" {
		t.Errorf("backing copy source code = %q, want NoSuchBucket", code)
	}
}

// The bulk delete answer echoes the keys the client wrote, in the bucket the
// client named — the client cannot match its own bookkeeping otherwise.
func TestVirtualBucketBulkDeleteEchoesClientKeys(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "apps")
	hz.writeFile(t, st, "agp/a.txt", []byte("a"))
	hz.writeFile(t, st, "agp/b.txt", []byte("b"))
	key := virtualKey(t, hz, u)

	body := []byte(`<Delete><Object><Key>a.txt</Key></Object><Object><Key>b.txt</Key></Object></Delete>`)
	rec := recorderFor(hz, signedBody(t, key, http.MethodPost, "https://s3.filex.test/agp?delete", body, hz.at))
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk delete = %d: %s", rec.Code, rec.Body.String())
	}
	out := rec.Body.String()
	if !strings.Contains(out, "<Key>a.txt</Key>") || !strings.Contains(out, "<Key>b.txt</Key>") {
		t.Fatalf("bulk delete answer does not echo client keys: %s", out)
	}
	if strings.Contains(out, "apps") || strings.Contains(out, "agp/") {
		t.Errorf("backing spelling leaks into the delete answer: %s", out)
	}
	for _, rel := range []string{"a.txt", "b.txt"} {
		if _, err := os.Stat(filepath.Join(hz.rootOf(t, st), "agp", rel)); err == nil {
			t.Errorf("%s was not deleted inside the root", rel)
		}
	}
}

// The multipart handshake speaks the client's namespace throughout: the
// virtual bucket in every Bucket element, the client key, and a Location the
// client can hand to something else without explaining the rename.
func TestVirtualBucketMultipartSpeaksClientNames(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "apps")
	key := virtualKey(t, hz, u)
	const url = "https://s3.filex.test/agp/big.bin"

	rec := recorderFor(hz, signedBody(t, key, http.MethodPost, url+"?uploads", nil, hz.at))
	if rec.Code != http.StatusOK {
		t.Fatalf("initiate = %d: %s", rec.Code, rec.Body.String())
	}
	var init struct {
		Bucket   string `xml:"Bucket"`
		Key      string `xml:"Key"`
		UploadID string `xml:"UploadId"`
	}
	if err := xml.Unmarshal(rec.Body.Bytes(), &init); err != nil {
		t.Fatal(err)
	}
	if init.Bucket != "agp" {
		t.Errorf("initiate Bucket = %q, want agp — the backing name must never surface", init.Bucket)
	}
	if init.Key != "big.bin" {
		t.Errorf("initiate Key = %q, want big.bin (client-relative)", init.Key)
	}

	part := []byte("one small part is a legal complete")
	up := uploadPart(t, hz, key, url, init.UploadID, 1, part)
	if up.Code != http.StatusOK {
		t.Fatalf("upload part = %d: %s", up.Code, up.Body.String())
	}
	etag := up.Header().Get("ETag")

	// ListParts echoes the same names.
	lp := recorderFor(hz, signed(t, key, http.MethodGet, url+"?uploadId="+init.UploadID, hz.at))
	if lp.Code != http.StatusOK {
		t.Fatalf("list parts = %d", lp.Code)
	}
	var parts struct {
		Bucket string `xml:"Bucket"`
		Key    string `xml:"Key"`
	}
	if err := xml.Unmarshal(lp.Body.Bytes(), &parts); err != nil {
		t.Fatal(err)
	}
	if parts.Bucket != "agp" || parts.Key != "big.bin" {
		t.Errorf("list parts = %q/%q, want agp/big.bin", parts.Bucket, parts.Key)
	}

	done := complete(t, hz, key, url, init.UploadID, map[int]string{1: etag})
	if done.Code != http.StatusOK {
		t.Fatalf("complete = %d: %s", done.Code, done.Body.String())
	}
	var fin struct {
		Location string `xml:"Location"`
		Bucket   string `xml:"Bucket"`
		Key      string `xml:"Key"`
	}
	if err := xml.Unmarshal(done.Body.Bytes(), &fin); err != nil {
		t.Fatal(err)
	}
	if fin.Bucket != "agp" || fin.Key != "big.bin" {
		t.Errorf("complete = %q/%q, want agp/big.bin", fin.Bucket, fin.Key)
	}
	if !strings.Contains(fin.Location, "/agp/big.bin") || strings.Contains(fin.Location, "apps") {
		t.Errorf("Location = %q, want the client's own spelling", fin.Location)
	}
	if _, err := os.Stat(filepath.Join(hz.rootOf(t, st), "agp", "big.bin")); err != nil {
		t.Fatalf("completed object is not at the backing path: %v", err)
	}
	if hz.stagingDirs(t) != 0 {
		t.Error("staging debris left behind")
	}
}

// A presigned URL is signed over the client spelling, so it must verify and
// serve in it: the translation happens after authentication, which is exactly
// what keeps the signature bound to what the client wrote.
func TestVirtualBucketPresignedGET(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "apps")
	hz.writeFile(t, st, "agp/request_logs/x", []byte("signed bytes"))
	key := virtualKey(t, hz, u)

	req, _ := http.NewRequest(http.MethodGet, "https://s3.filex.test/agp/request_logs/x?X-Amz-Expires=900", nil)
	s := v4.NewSigner(func(o *v4.SignerOptions) { o.DisableURIPathEscaping = true })
	creds := aws.Credentials{AccessKeyID: key.Key.AccessKeyID, SecretAccessKey: key.Secret}
	signedURL, _, err := s.PresignHTTP(context.Background(), creds, req, "UNSIGNED-PAYLOAD", "s3", "us-east-1", hz.at)
	if err != nil {
		t.Fatal(err)
	}
	pr := httptest.NewRequest(http.MethodGet, signedURL, nil)
	pr.Host = "s3.filex.test"
	rec := recorderFor(hz, pr)
	if rec.Code != http.StatusOK || rec.Body.String() != "signed bytes" {
		t.Fatalf("presigned GET = %d %q", rec.Code, rec.Body.String())
	}

	// The same URL against the backing bucket's name must not even verify
	// into a namespace: the name is refused after authentication, as for any
	// other verb.
	backingURL := strings.Replace(signedURL, "/agp/", "/apps/", 1)
	pr2 := httptest.NewRequest(http.MethodGet, backingURL, nil)
	pr2.Host = "s3.filex.test"
	if rec := recorderFor(hz, pr2); rec.Code == http.StatusOK {
		t.Error("a presigned URL spelling the backing bucket was served")
	}
}

// A virtual bucket without chroot is a pure rename: full object keys as the
// backing storage spells them, under a bucket name of the key's own.
func TestVirtualBucketWithoutChrootIsAPureRename(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "apps")
	hz.writeFile(t, st, "agp/request_logs/x", []byte("unrooted"))
	key := hz.key(t, u, protocolauth.IssueRequest{
		Label: "rename", Bucket: "apps", VirtualBucket: "agp",
	})

	got := hz.do(t, key, http.MethodGet, "https://s3.filex.test/agp/agp/request_logs/x")
	if got.Code != http.StatusOK || got.Body.String() != "unrooted" {
		t.Fatalf("GET the full backing key = %d %q", got.Code, got.Body.String())
	}
	rec := hz.do(t, key, http.MethodGet, "https://s3.filex.test/agp?list-type=2")
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d: %s", rec.Code, rec.Body.String())
	}
	// No chroot: keys come back as the storage spells them — only the bucket
	// is renamed.
	if !strings.Contains(rec.Body.String(), "<Key>agp/request_logs/x</Key>") {
		t.Errorf("renamed-but-unrooted listing = %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "<Name>agp</Name>") {
		t.Errorf("listing Name = %s, want the virtual bucket", rec.Body.String())
	}
	if rec := hz.do(t, key, http.MethodGet, "https://s3.filex.test/apps/agp/request_logs/x"); rec.Code != http.StatusNotFound {
		t.Errorf("backing bucket still resolves = %d, want 404", rec.Code)
	}
}

// CreateBucket is the first call several clients make: it must answer in the
// name the client asked about, or the client goes looking for a bucket that
// — as far as it knows — does not exist.
func TestVirtualBucketCreateBucketAnswersInTheVirtualName(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	hz.storage(t, "apps")
	key := virtualKey(t, hz, u)

	rec := hz.do(t, key, http.MethodPut, "https://s3.filex.test/agp")
	if rec.Code != http.StatusOK {
		t.Fatalf("CreateBucket = %d: %s", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "/agp" {
		t.Errorf("Location = %q, want /agp", loc)
	}
}
