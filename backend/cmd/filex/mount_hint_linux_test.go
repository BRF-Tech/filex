package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/internal/mountvia"
)

// Fedora, Arch and openSUSE have fusermount3 and no fusermount; a system with
// fuse 2 has fusermount alone.
func TestUnmountHintNamesTheToolThatIsHere(t *testing.T) {
	for _, tool := range []string{"fusermount3", "fusermount"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, tool), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		if got := unmountHint(mountvia.FUSE, "/home/a/filex"); !strings.HasSuffix(got, ": "+tool+" -u /home/a/filex") {
			t.Errorf("with %s: %q", tool, got)
		}
	}
}
