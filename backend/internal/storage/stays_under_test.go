package storage_test

import (
	"errors"
	"testing"

	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/storage"
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/ftp"
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/s3"
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/sftp"
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/smb"
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/webdav"
	"github.com/brf-tech/filex/backend/internal/testutil/winserver"
)

func TestStaysUnder(t *testing.T) {
	for _, p := range []string{`a/..\b`, `a/..\..\b`, `..\b`, `a\..\b`, `a\..`, `a/x\.. \b`, `a\../b`} {
		if err := storage.StaysUnder("a", p); !errors.Is(err, storage.ErrNotFound) || !errors.Is(err, leafname.ErrRefused) {
			t.Errorf("%q: %v", p, err)
		}
	}
	for _, p := range []string{"", "a/b", `a\b.txt`, `a/b\`, `\`, `a\.b`, `a\b..c`, "a/../b", "a/..."} {
		if err := storage.StaysUnder(p); err != nil {
			t.Errorf("%q: %v", p, err)
		}
	}
}

// Every verb of every driver that hands its paths to a server refuses such a
// path before the server is asked: these drivers have no server at all.
func TestRemoteDrivers_EveryVerbStaysUnderItsFolder(t *testing.T) {
	for _, name := range []string{"sftp", "ftp", "webdav", "s3", "smb"} {
		drv, err := storage.Get(name)
		if err != nil {
			t.Fatal(err)
		}
		winserver.EveryVerbRefuses(t, name, drv, `alice/..\bob`)
	}
}
