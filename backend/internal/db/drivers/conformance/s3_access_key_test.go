package conformance_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// An S3 access key's confinement - bucket, folder, Show folder as root
// (migration 00142) and the virtual bucket name (00146, PR #162) - is the
// key's whole meaning to the S3 endpoint, and each column is written and
// read by every driver's own statement: SQLite's (MySQL's store shares it)
// and PostgreSQL's. A column one driver forgets to read is a key that
// answers to its virtual name on one database and to the storage's name on
// another, with nothing failing at the time (task #430: the protocolauth and
// handler tests run on SQLite alone).
func TestS3AccessKey_ConfinementRoundTrips(t *testing.T) {
	each(t, s3KeyConfinementRoundTrips)
}

func s3KeyConfinementRoundTrips(t *testing.T, _ *sql.DB, store db.Store, _ string) {
	ctx := context.Background()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	u, err := store.CreateUser(ctx, "s3key-"+suffix+"@example.com", "x", "user", "en", "UTC")
	require.NoError(t, err)

	virtual, err := store.CreateS3AccessKey(ctx, &model.S3AccessKey{
		AccessKeyID: "FLXV" + suffix[len(suffix)-16:], SecretEnc: "sealed", UserID: u.ID, Label: "agp",
		Bucket: "apps", Prefix: "agp", Chroot: true, VirtualBucket: "agp",
	})
	require.NoError(t, err)
	plain, err := store.CreateS3AccessKey(ctx, &model.S3AccessKey{
		AccessKeyID: "FLXP" + suffix[len(suffix)-16:], SecretEnc: "sealed", UserID: u.ID, Label: "plain",
		Bucket: "apps", Prefix: "lms",
	})
	require.NoError(t, err)

	same := func(how string, got *model.S3AccessKey, want *model.S3AccessKey) {
		t.Helper()
		require.NotNil(t, got, how)
		require.Equal(t, want.Bucket, got.Bucket, how)
		require.Equal(t, want.Prefix, got.Prefix, how)
		require.Equal(t, want.Chroot, got.Chroot, how)
		require.Equal(t, want.VirtualBucket, got.VirtualBucket, how)
	}
	same("CreateS3AccessKey's answer", virtual, &model.S3AccessKey{Bucket: "apps", Prefix: "agp", Chroot: true, VirtualBucket: "agp"})
	same("a key without a virtual bucket", plain, &model.S3AccessKey{Bucket: "apps", Prefix: "lms"})

	got, err := store.GetS3AccessKey(ctx, virtual.AccessKeyID)
	require.NoError(t, err)
	same("GetS3AccessKey (the S3 endpoint's lookup)", got, virtual)
	got, err = store.GetS3AccessKeyByID(ctx, virtual.ID)
	require.NoError(t, err)
	same("GetS3AccessKeyByID", got, virtual)

	listed, err := store.ListS3AccessKeys(ctx, u.ID)
	require.NoError(t, err)
	require.Len(t, listed, 2)
	for _, k := range listed {
		switch k.ID {
		case virtual.ID:
			same("ListS3AccessKeys, the virtual key", k, virtual)
		case plain.ID:
			same("ListS3AccessKeys, the plain key", k, plain)
		default:
			t.Fatalf("an unknown key %d in the list", k.ID)
		}
	}
}
