package nfssrv_test

import (
	"io"
	"path/filepath"
	"testing"

	"github.com/brf-tech/filex/backend/internal/e2edecrypt/enccopy"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
)

// A copy taken by listing (cp -r off the mount, borg, restic) opens (#641).
func TestEncryptedFolderCopiedOverNFSOpens(t *testing.T) {
	hz := newHarness(t)
	u := hz.user(t, "p@example.com")
	st := hz.storage(t, "main")
	enccopy.Seed(t, filepath.Join(hz.rootOf(t, st), "Kasa"))
	target := hz.mustMount(t, hz.export(t, u, protocolauth.IssueExportRequest{Storage: "main"}))
	to := filepath.Join(t.TempDir(), "Kasa")
	var walk func(rel string)
	walk = func(rel string) {
		entries, err := target.ReadDirPlus("/Kasa" + rel)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.Name() == "." || e.Name() == ".." {
				continue
			}
			at := rel + "/" + e.Name()
			if e.IsDir() {
				walk(at)
				continue
			}
			f, err := target.Open("/Kasa" + at)
			if err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(f)
			_ = f.Close()
			if err != nil {
				t.Fatal(err)
			}
			enccopy.Put(t, to, at, b)
		}
	}
	walk("")
	enccopy.Opens(t, to)
}
