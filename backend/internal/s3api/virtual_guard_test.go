package s3api

// backingBucket on a key whose row names a virtual bucket and no bucket
// behind it (task #430). protocolauth.Issue never mints one, but the
// dispatcher reads an empty bucket as ListBuckets, so translating the
// virtual name to "" would answer `PUT /<virtual>/x` with a bucket listing.
//
// RED PROOF (PR #162 as submitted): backingBucket returned ("", true).

import (
	"testing"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
)

func TestBackingBucketNeverTranslatesToNothing(t *testing.T) {
	orphan := &protocolauth.Principal{AccessKey: &model.S3AccessKey{VirtualBucket: "agp"}}
	if got, ok := backingBucket(orphan, "agp"); ok {
		t.Fatalf("backingBucket(orphan, agp) = (%q, true), want refused", got)
	}

	backed := &protocolauth.Principal{AccessKey: &model.S3AccessKey{VirtualBucket: "agp", Bucket: "apps"}}
	if got, ok := backingBucket(backed, "agp"); !ok || got != "apps" {
		t.Errorf("backingBucket(backed, agp) = (%q, %v), want (apps, true)", got, ok)
	}
	if _, ok := backingBucket(backed, "apps"); ok {
		t.Error("the backing name answered a key that has a virtual bucket")
	}

	plain := &protocolauth.Principal{AccessKey: &model.S3AccessKey{Bucket: "apps"}}
	if got, ok := backingBucket(plain, "apps"); !ok || got != "apps" {
		t.Errorf("a key without a virtual bucket: (%q, %v), want (apps, true)", got, ok)
	}
	if got, ok := backingBucket(nil, "any"); !ok || got != "any" {
		t.Errorf("no principal: (%q, %v), want the name unchanged", got, ok)
	}
}
