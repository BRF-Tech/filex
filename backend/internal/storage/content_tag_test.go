package storage_test

import (
	"testing"

	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil/gatetest"
)

// Only an object store's digest names bytes: a web server's ETag is made of
// the size and the date, and a client would take two saves for one.
func TestContentTag(t *testing.T) {
	const digest = "9e107d9d372bb6826bd81d3542a419d6"
	disk := &local.Driver{}
	objects := gatetest.AsObjectStore(disk)
	for _, c := range []struct {
		name string
		d    storage.Driver
		etag string
		want string
	}{
		{"an object", objects, digest, digest},
		{"an object sent in parts", objects, digest + "-12", digest + "-12"},
		{"a weak one", objects, `W/"` + digest + `"`, ""},
		{"a web server's, from a replica", objects, "5f3c1a2b-1388", ""},
		{"none", objects, "", ""},
		{"a disk", disk, digest, ""},
		{"no driver", nil, digest, ""},
	} {
		if got := storage.ContentTag(c.d, storage.Object{Etag: c.etag}); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
