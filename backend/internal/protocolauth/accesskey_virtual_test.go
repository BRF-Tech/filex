package protocolauth_test

// The virtual bucket is a rename of the backing bucket, minted onto the key
// and resolved back out of storage — never a second confinement. These pin
// what may be issued (one path segment of printable characters, never the
// backing bucket's own name, never without a backing bucket) and that the
// name survives the round trip through the store.

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/internal/auth/drivers/apitoken"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
)

func TestVirtualBucketIsIssuedAndResolvedBack(t *testing.T) {
	store := newStore(t)
	ctx := context.Background()
	u := mkUser(t, store, "virtual@example.com", model.RoleUser)
	r := withSecrets(t, mkResolver(store, false))

	issued, err := r.Issue(ctx, protocolauth.IssueRequest{
		User: u, Label: "agp", Bucket: "apps", Prefix: "agp", Chroot: true, VirtualBucket: "agp",
	})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if issued.Key.VirtualBucket != "agp" {
		t.Fatalf("virtual bucket = %q, want agp", issued.Key.VirtualBucket)
	}

	// Through the store, not only in memory: the column must round-trip, or
	// the key would lose its rename at the first read.
	p, _, err := r.AccessKey(ctx, issued.Key.AccessKeyID)
	if err != nil {
		t.Fatalf("AccessKey: %v", err)
	}
	if p.AccessKey == nil || p.AccessKey.VirtualBucket != "agp" {
		t.Fatalf("resolved virtual bucket = %q, want agp", p.AccessKey.VirtualBucket)
	}
	// The backing is unchanged: bucket, prefix and chroot are what the
	// confinement has always been.
	if p.AccessKey.Bucket != "apps" || p.AccessKey.Prefix != "agp" || !p.AccessKey.Chroot {
		t.Errorf("backing = %q/%q chroot:%v, want apps/agp true",
			p.AccessKey.Bucket, p.AccessKey.Prefix, p.AccessKey.Chroot)
	}
}

func TestVirtualBucketValidation(t *testing.T) {
	store := newStore(t)
	ctx := context.Background()
	u := mkUser(t, store, "vvalid@example.com", model.RoleUser)
	r := withSecrets(t, mkResolver(store, false))

	cases := []struct {
		name    string
		virtual string
		bucket  string
	}{
		{"no backing bucket", "agp", ""},
		{"the backing bucket itself", "apps", "apps"},
		{"a dot", ".", "apps"},
		{"dotdot", "..", "apps"},
		{"a slash", "a/b", "apps"},
		{"a backslash", `a\b`, "apps"},
		{"a question mark", "a?b", "apps"},
		{"a hash", "a#b", "apps"},
		{"whitespace", "a b", "apps"},
		{"a control character", "a\tb", "apps"},
		{"too long", strings.Repeat("a", 191), "apps"},
	}
	for _, c := range cases {
		_, err := r.Issue(ctx, protocolauth.IssueRequest{
			User: u, Bucket: c.bucket, VirtualBucket: c.virtual,
		})
		if !errors.Is(err, protocolauth.ErrInvalidVirtualBucket) {
			t.Errorf("%s: Issue = %v, want ErrInvalidVirtualBucket", c.name, err)
		}
	}

	// …and the boundary cases that must pass: exactly 63 characters (S3's
	// ceiling for a bucket name; task #430 held the name to S3's rule, see
	// accesskey_virtual_rules_test.go, so the 190-byte and the unicode
	// boundary this list first held are refusals now), a hyphen inside, a
	// pure rename without chroot.
	for _, ok := range []struct{ virtual, bucket string }{
		{strings.Repeat("a", 63), "apps"},
		{"app-logs", "apps"},
		{"agp", "apps"},
	} {
		if _, err := r.Issue(ctx, protocolauth.IssueRequest{
			User: u, Bucket: ok.bucket, VirtualBucket: ok.virtual,
		}); err != nil {
			t.Errorf("virtual %q: Issue = %v, want accepted", ok.virtual, err)
		}
	}
}

// A key minted from a token inherits the backing bucket, and the rename rides
// on it — the inheritance is what decides the backing, as for any other key.
func TestVirtualBucketWithInheritedBacking(t *testing.T) {
	store := newStore(t)
	ctx := context.Background()
	u := mkUser(t, store, "vinherit@example.com", model.RoleUser)
	plain := "tok_" + "bbbbccccddddeeeeffff000011112222"
	tok := mkToken(t, store, u.ID, "confined", plain, apitoken.ScopeRootPrefix+"main://projects/acme")
	r := withSecrets(t, mkResolver(store, false))

	issued, err := r.Issue(ctx, protocolauth.IssueRequest{
		User: u, Token: tok, VirtualBucket: "acme",
	})
	if err != nil {
		t.Fatalf("Issue with an inherited backing: %v", err)
	}
	if issued.Key.Bucket != "main" || issued.Key.VirtualBucket != "acme" {
		t.Fatalf("backing = %q virtual = %q, want main/acme", issued.Key.Bucket, issued.Key.VirtualBucket)
	}
	// A token whose confinement names no storage at all has no backing to
	// rename — the virtual bucket needs a bucket, inherited or not.
	plain2 := "tok_" + "ccccddddeeeeffff0000111122223333"
	wide := mkToken(t, store, u.ID, "wide", plain2, "read,write")
	if _, err := r.Issue(ctx, protocolauth.IssueRequest{
		User: u, Token: wide, VirtualBucket: "acme",
	}); !errors.Is(err, protocolauth.ErrInvalidVirtualBucket) {
		t.Fatalf("virtual without any backing = %v, want ErrInvalidVirtualBucket", err)
	}
}
