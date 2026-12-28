package sftpsrv_test

import (
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/internal/e2edecrypt/enccopy"
)

// A copy taken by listing (rclone, WinSCP, rsync over SFTP) opens (#641).
func TestEncryptedFolderCopiedOverSFTPOpens(t *testing.T) {
	hz := newHarness(t)
	hz.user(t, "p@example.com")
	st := hz.storage(t, "main")
	enccopy.Seed(t, filepath.Join(hz.rootOf(t, st), "Kasa"))
	cl, err := hz.dial(t, "p@example.com", testPassword)
	if err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(t.TempDir(), "Kasa")
	for w := cl.Walk("/main/Kasa"); w.Step(); {
		if w.Err() != nil {
			t.Fatal(w.Err())
		}
		if w.Stat().IsDir() {
			continue
		}
		f, err := cl.Open(w.Path())
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(f)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		enccopy.Put(t, to, strings.TrimPrefix(w.Path(), "/main/Kasa/"), b)
	}
	enccopy.Opens(t, to)
}
