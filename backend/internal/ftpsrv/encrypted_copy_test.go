package ftpsrv_test

import (
	"io"
	"path/filepath"
	"testing"

	goftp "github.com/jlaffaye/ftp"

	"github.com/brf-tech/filex/backend/internal/e2edecrypt/enccopy"
)

// A copy taken by listing (lftp mirror, FileZilla) opens (#641).
func TestEncryptedFolderCopiedOverFTPSOpens(t *testing.T) {
	hz := newHarness(t)
	hz.user(t, "p@example.com")
	st := hz.storage(t, "main")
	enccopy.Seed(t, filepath.Join(hz.rootOf(t, st), "Kasa"))
	conn := hz.mustLogin(t, "p@example.com", testPassword)
	to := filepath.Join(t.TempDir(), "Kasa")
	var walk func(rel string)
	walk = func(rel string) {
		entries, err := conn.List("/main/Kasa" + rel)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.Name == "." || e.Name == ".." {
				continue
			}
			at := rel + "/" + e.Name
			if e.Type == goftp.EntryTypeFolder {
				walk(at)
				continue
			}
			r, err := conn.Retr("/main/Kasa" + at)
			if err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(r)
			_ = r.Close()
			if err != nil {
				t.Fatal(err)
			}
			enccopy.Put(t, to, at, b)
		}
	}
	walk("")
	enccopy.Opens(t, to)
}
