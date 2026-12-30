//go:build windows

package mountvia

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/brf-tech/filex/backend/internal/mountfs"
)

// The library of WinFsp is looked for beside the program first, and once per
// process: so each kind has a copy of this program with one beside it.
func TestAutoWithoutAWorkingDriver(t *testing.T) {
	const kind = "FILEX_TEST_DRIVER"
	if os.Getenv(kind) != "" {
		if why := nextWay(t); !errors.Is(why, mountfs.ErrNoDriver) {
			t.Errorf("why: %v", why)
		}
		return
	}
	installed := false
	for _, p := range []string{`C:\Program Files (x86)\WinFsp`, `C:\Program Files\WinFsp`} {
		if _, err := os.Stat(p); err == nil {
			installed = true
		}
	}
	for name, lib := range map[string]string{
		"not installed":         "",
		"damaged":               "",
		"without what it needs": filepath.Join(os.Getenv("SystemRoot"), "System32", "version.dll"),
	} {
		t.Run(name, func(t *testing.T) {
			if installed && name != "without what it needs" {
				t.Skip("WinFsp is installed here, and is found then")
			}
			dir := t.TempDir()
			exe := filepath.Join(dir, "auto.test.exe")
			copyTo(t, os.Args[0], exe)
			for _, dll := range []string{"winfsp-x64.dll", "winfsp-a64.dll"} {
				switch name {
				case "damaged":
					if err := os.WriteFile(filepath.Join(dir, dll), []byte("not a library"), 0o644); err != nil {
						t.Fatal(err)
					}
				case "without what it needs":
					copyTo(t, lib, filepath.Join(dir, dll))
				}
			}
			cmd := exec.Command(exe, "-test.run", "^TestAutoWithoutAWorkingDriver$", "-test.v")
			cmd.Dir, cmd.Env = dir, append(os.Environ(), kind+"="+name)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%v\n%s", err, out)
			}
		})
	}
}

func copyTo(t *testing.T, from, to string) {
	t.Helper()
	r, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	w, err := os.Create(to)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.Copy(w, r); err == nil {
		err = w.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
}
