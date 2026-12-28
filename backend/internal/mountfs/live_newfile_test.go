//go:build linux || windows

package mountfs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A program that asks for a new file, and wants to hear when there is one
// already, gets no empty file in its place.
func TestLive_ANewFileIsNotMadeOverAnother(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", "one")
	dir := r.mounted(nil)
	if err := os.WriteFile(filepath.Join(dir, "made here.txt"), []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"plan.txt", "made here.txt"} {
		h, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o644)
		if err == nil {
			_ = h.Close()
		}
		if !errors.Is(err, os.ErrExist) {
			t.Errorf("%s was made again: %v", name, err)
		}
		if got := mustRead(t, filepath.Join(dir, name)); got != "one" {
			t.Errorf("%s: %q", name, got)
		}
	}
	waitFor(t, "two files on the server", func() bool { return len(r.names()) == 2 })
}
