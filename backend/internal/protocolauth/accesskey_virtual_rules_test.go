package protocolauth_test

// A virtual bucket name (PR #162 / GitHub #161, task #430) is held to S3's
// own rule for a bucket name: 3 to 63 lowercase letters, digits and hyphens,
// a letter or digit at each end, no dot. The name is the first label of the
// host in virtual-hosted addressing, and s3api takes exactly one label there
// and compares it as written, so a name outside the rule is one the key
// answers to in one addressing style and not the other.
//
// RED PROOF (PR #162 as submitted): every name below was issued. `AGP`,
// `Agp` and `Kayıt` matched only a client that sent the host in that exact
// case, `my.app` never matched a virtual-hosted request at all, and a
// uid-shaped name was the second spelling of a storage the exclusive name
// exists to hide.

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
)

func TestVirtualBucketIsAnS3BucketName(t *testing.T) {
	store := newStore(t)
	ctx := context.Background()
	u := mkUser(t, store, "vrules@example.com", model.RoleUser)
	r := withSecrets(t, mkResolver(store, false))

	refused := []struct{ name, virtual, bucket string }{
		{"upper case", "AGP", "apps"},
		{"mixed case", "Agp", "apps"},
		{"a dot (two host labels)", "my.app", "apps"},
		{"a leading hyphen", "-agp", "apps"},
		{"a trailing hyphen", "agp-", "apps"},
		{"an underscore", "app_logs", "apps"},
		{"two characters", "ab", "apps"},
		{"64 characters", strings.Repeat("a", 64), "apps"},
		{"a letter outside ASCII", "kayıt", "apps"},
		{"the backing bucket's name in another case", "apps", "Apps"},
		{"shaped like a storage uid", "0f8fad5b-d9cb-469f-a165-70867728950e", "apps"},
	}
	for _, c := range refused {
		_, err := r.Issue(ctx, protocolauth.IssueRequest{User: u, Bucket: c.bucket, VirtualBucket: c.virtual})
		if !errors.Is(err, protocolauth.ErrInvalidVirtualBucket) {
			t.Errorf("%s (%q): Issue = %v, want ErrInvalidVirtualBucket", c.name, c.virtual, err)
		}
	}

	for _, ok := range []string{"agp", "a1b", "app-logs", "9lives", strings.Repeat("z", 63)} {
		if _, err := r.Issue(ctx, protocolauth.IssueRequest{User: u, Bucket: "apps", VirtualBucket: ok}); err != nil {
			t.Errorf("%q: Issue = %v, want accepted", ok, err)
		}
	}

	keys, err := store.ListS3AccessKeys(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 5 {
		t.Errorf("%d keys stored, want the 5 accepted ones: a refused name left a key behind", len(keys))
	}
}
