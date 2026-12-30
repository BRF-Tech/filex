package regfile

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// The file is opened again for every block. What the name means by then is
// read only if it is the same file, as it was.
func TestOpenShared_AnotherFileUnderTheNameIsNeverRead(t *testing.T) {
	const size = 3 << 20
	when := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	file := func(t *testing.T, p string, c byte) {
		b := make([]byte, size)
		for i := range b {
			b[i] = c
		}
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, b, 0o644), os.Chtimes(p, when, when)); err != nil {
			t.Fatal(err)
		}
	}
	for name, do := range map[string]func(t *testing.T, dir, p string){
		"another file, of its size and date": func(t *testing.T, dir, p string) {
			file(t, filepath.Join(dir, "other"), 'b')
			if err := os.Rename(filepath.Join(dir, "other"), p); err != nil {
				t.Fatal(err)
			}
		},
		"a link in the place of its folder": func(t *testing.T, dir, p string) {
			file(t, filepath.Join(dir, "elsewhere", "a"), 'b')
			if err := os.Rename(filepath.Dir(p), filepath.Join(dir, "away")); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Dir(p), filepath.Join(dir, "elsewhere")).CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
		},
		"written inside": func(t *testing.T, _, p string) {
			f, err := os.OpenFile(p, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, err = f.WriteAt([]byte("b"), 2<<20)
			if err = errors.Join(err, f.Close()); err != nil {
				t.Fatal(err)
			}
		},
		"a folder": func(t *testing.T, _, p string) {
			if err := errors.Join(os.Remove(p), os.Mkdir(p, 0o755)); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "folder", "a")
			file(t, p, 'a')
			f, err := OpenShared(p)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := Unchanged(f); err != nil {
				t.Fatalf("nothing happened: %v", err)
			}
			if _, err := io.ReadFull(f, make([]byte, 100)); err != nil {
				t.Fatal(err)
			}
			do(t, dir, p)
			b, err := io.ReadAll(f)
			if err == nil {
				t.Errorf("read to the end, %d bytes", len(b))
			}
			for _, c := range b {
				if c != 'a' {
					t.Fatal("the other file was read")
				}
			}
			if err := Unchanged(f); err == nil {
				t.Error("said to be unchanged")
			}
		})
	}
}
