package protocolauth_test

// The issuing rules of "Show folder as root" (IssueRequest.Chroot, PR #156 /
// GitHub #155): a chroot needs a folder to be the root, says so with its own
// error, and a key minted from a confined token roots at that token's folder.

import (
	"context"
	"errors"
	"testing"

	"github.com/brf-tech/filex/backend/internal/auth/drivers/apitoken"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
)

// RED PROOF (PR #156 as submitted): the refusal was ErrWidensParent wrapped,
// so the issuing surface answered "an access key may narrow its parent's
// scope, never widen it" to a form with no parent.
func TestChrootWithoutAFolderIsItsOwnError(t *testing.T) {
	store := newStore(t)
	ctx := context.Background()
	u := mkUser(t, store, "chroot@example.com", model.RoleUser)
	r := withSecrets(t, mkResolver(store, false))

	for _, bad := range []struct{ bucket, prefix string }{
		{"main", ""},  // a bucket and no folder: the whole bucket in disguise
		{"main", "/"}, // a folder that trims to nothing
		{"", ""},      // nothing at all
	} {
		_, err := r.Issue(ctx, protocolauth.IssueRequest{User: u, Bucket: bad.bucket, Prefix: bad.prefix, Chroot: true})
		if !errors.Is(err, protocolauth.ErrChrootNeedsFolder) {
			t.Errorf("Issue(%q, %q, chroot) = %v, want ErrChrootNeedsFolder", bad.bucket, bad.prefix, err)
		}
		if errors.Is(err, protocolauth.ErrWidensParent) {
			t.Errorf("Issue(%q, %q, chroot) still reads as widening a parent: %v", bad.bucket, bad.prefix, err)
		}
	}

	// The same request without the flag is the key it always was.
	if _, err := r.Issue(ctx, protocolauth.IssueRequest{User: u, Bucket: "main"}); err != nil {
		t.Fatalf("a bucket-wide key without chroot: %v", err)
	}
}

// The root is joined in front of every key the client sends and the listing
// walks from it, so it must be one spelling of one folder - the rule every
// key is held to. A filter key keeps taking what it took before.
//
// RED PROOF (PR #156 as submitted): every one of these was issued; the grant
// bound then refused every request, so the key saw nothing and nobody was
// told why.
func TestChrootRootIsAPlainFolderPath(t *testing.T) {
	store := newStore(t)
	ctx := context.Background()
	u := mkUser(t, store, "chroot-plain@example.com", model.RoleUser)
	r := withSecrets(t, mkResolver(store, false))

	for _, bad := range []string{"apps/../secret", "apps//rating", "./apps", "apps/.", "..", "apps/rating/..", "apps\\..\\secret", "apps/\x00"} {
		_, err := r.Issue(ctx, protocolauth.IssueRequest{User: u, Bucket: "main", Prefix: bad, Chroot: true})
		if !errors.Is(err, protocolauth.ErrChrootNeedsFolder) {
			t.Errorf("Issue(main, %q, chroot) = %v, want ErrChrootNeedsFolder", bad, err)
		}
	}
	for _, good := range []string{"apps/rating", "/apps/rating/", " apps/rating ", "apps/rating v2", "apps/.hidden"} {
		issued, err := r.Issue(ctx, protocolauth.IssueRequest{User: u, Bucket: "main", Prefix: good, Chroot: true})
		if err != nil {
			t.Errorf("Issue(main, %q, chroot) = %v, want a key", good, err)
			continue
		}
		if !issued.Key.Chroot {
			t.Errorf("Issue(main, %q, chroot) stored chroot=false", good)
		}
	}
	if _, err := r.Issue(ctx, protocolauth.IssueRequest{User: u, Bucket: "main", Prefix: "apps//rating"}); err != nil {
		t.Errorf("a filter key's prefix is not judged by the chroot rule: %v", err)
	}
}

// A key minted from a confined token inherits the token's folder before the
// chroot is judged, so it roots there - and the resolved principal carries
// the flag the S3 endpoint reads.
func TestChrootRootsAtTheInheritedFolder(t *testing.T) {
	store := newStore(t)
	ctx := context.Background()
	u := mkUser(t, store, "chroot-inherit@example.com", model.RoleUser)
	plain := "tok_" + "ccccddddeeeeffff0000111122223333"
	tok := mkToken(t, store, u.ID, "confined", plain, apitoken.ScopeRootPrefix+"main://projects/acme")
	r := withSecrets(t, mkResolver(store, false))

	issued, err := r.Issue(ctx, protocolauth.IssueRequest{User: u, Token: tok, Chroot: true})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if issued.Key.Bucket != "main" || issued.Key.Prefix != "projects/acme" || !issued.Key.Chroot {
		t.Fatalf("key = %q/%q chroot=%v, want main/projects/acme rooted", issued.Key.Bucket, issued.Key.Prefix, issued.Key.Chroot)
	}
	p, _, err := r.AccessKey(ctx, issued.Key.AccessKeyID)
	if err != nil {
		t.Fatalf("AccessKey: %v", err)
	}
	if p.Confine == nil || !p.Confine.Chroot || p.Confine.Adapter != "main" || p.Confine.Rel != "projects/acme" {
		t.Fatalf("principal confinement = %+v, want main://projects/acme rooted", p.Confine)
	}

	// Widening is still widening, with or without the flag.
	if _, err := r.Issue(ctx, protocolauth.IssueRequest{User: u, Token: tok, Bucket: "main", Prefix: "projects", Chroot: true}); !errors.Is(err, protocolauth.ErrWidensParent) {
		t.Errorf("a chroot above the token's folder = %v, want ErrWidensParent", err)
	}
}
