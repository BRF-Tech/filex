package regfile

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

// While a file is read for an upload, programs do with it what they like.
func TestOpenShared_TheFileMayGoMeanwhile(t *testing.T) {
	for name, do := range map[string]func(t *testing.T, p string) error{
		"renamed": func(_ *testing.T, p string) error { return os.Rename(p, p+" 2") },
		"deleted": func(_ *testing.T, p string) error { return os.Remove(p) },
		"replaced by a rename": func(t *testing.T, p string) error {
			fresh := filepath.Join(t.TempDir(), "fresh")
			if err := os.WriteFile(fresh, []byte("next"), 0o644); err != nil {
				t.Fatal(err)
			}
			return os.Rename(fresh, p)
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "şarkı İı.txt")
			if err := os.WriteFile(p, []byte("first"), 0o644); err != nil {
				t.Fatal(err)
			}
			f, err := OpenShared(p)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := do(t, p); err != nil {
				t.Errorf("refused while it is read: %v", err)
			}
			// The file that was opened, or none: never what has its name now
			b, err := io.ReadAll(f)
			gone := runtime.GOOS == "windows" && len(b) == 0 && (errors.Is(err, ErrChanged) || errors.Is(err, os.ErrNotExist))
			if !gone && (err != nil || string(b) != "first") {
				t.Errorf("read %q, %v", b, err)
			}
		})
	}
}

func TestOpenShared_RegularFilesOnly(t *testing.T) {
	if _, err := OpenShared(t.TempDir()); !errors.Is(err, ErrNotRegular) {
		t.Errorf("a folder: %v", err)
	}
	if _, err := OpenShared(filepath.Join(t.TempDir(), "none")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("nothing: %v", err)
	}
	f, err := os.OpenFile(filepath.Join(t.TempDir(), "held"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := OpenShared(f.Name())
	if err != nil {
		t.Fatalf("a file that a program has open: %v", err)
	}
	r.Close()
}

// Two places are read in turn, as an upload does that hashes the next part.
func TestOpenShared_ReadsWhatIsThere(t *testing.T) {
	want := make([]byte, 5<<20+123)
	for i := range want {
		want[i] = byte(i * 7 >> 3)
	}
	p := filepath.Join(t.TempDir(), "large")
	if err := os.WriteFile(p, want, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := OpenShared(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for range 2 {
		if got, err := io.ReadAll(f); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("read %d bytes, %v", len(got), err)
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for part := range 3 {
		wg.Go(func() {
			got, err := io.ReadAll(io.NewSectionReader(f, int64(part)<<21, 1<<21))
			if w := want[part<<21 : min((part+1)<<21, len(want))]; err != nil || !bytes.Equal(got, w) {
				t.Errorf("part %d: %d bytes, %v", part, len(got), err)
			}
		})
	}
	wg.Wait()
	if n, err := f.ReadAt(make([]byte, 10), int64(len(want))-4); n != 4 || err != io.EOF {
		t.Errorf("over the end: %d, %v", n, err)
	}
}
