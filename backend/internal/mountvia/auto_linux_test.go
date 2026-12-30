//go:build linux

package mountvia

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAutoWithoutAWorkingDriver(t *testing.T) {
	for name, helper := range map[string]string{
		"not installed": "",
		"broken":        "#!/bin/sh\necho 'fusermount3: failed' >&2\nexit 1\n",
		"no program":    "not a program",
	} {
		t.Run(name, func(t *testing.T) {
			bin := t.TempDir()
			for _, p := range []string{"/bin/fusermount3", "/bin/fusermount"} {
				if _, err := os.Stat(p); err == nil && helper == "" {
					t.Skip("it is installed here, and is found without PATH")
				}
			}
			if helper != "" {
				for _, n := range []string{"fusermount3", "fusermount"} {
					if err := os.WriteFile(filepath.Join(bin, n), []byte(helper), 0o755); err != nil {
						t.Fatal(err)
					}
				}
			}
			t.Setenv("PATH", bin)
			t.Setenv("HOME", t.TempDir())
			why := nextWay(t)
			if helper == "" && !strings.Contains(why.Error(), "not installed") {
				t.Errorf("why: %v", why)
			}
		})
	}
}
