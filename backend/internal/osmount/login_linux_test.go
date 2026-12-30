//go:build linux

package osmount

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/davlogin"
)

// The program that mounts is given the login on its standard input, and nothing
// of it in its arguments or its environment, which another account may read.
func TestTheLoginIsOnlyOnStdin(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\ntr '\\0' '\\n' < /proc/$$/cmdline > " + bin + "/args\nenv > " + bin + "/env\ncat > " + bin + "/stdin\n"
	for _, name := range []string{"gio", "mount", "mount.davfs"} {
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755))
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	login, err := davlogin.New()
	require.NoError(t, err)
	in, err := io.ReadAll(login.Input())
	require.NoError(t, err)

	const addr = "http://127.0.0.1:4242/geheim/"
	for _, at := range []string{"", t.TempDir()} {
		osm, err := MountDAV(context.Background(), DAV{URL: addr, Login: login, Mountpoint: at, Label: "Kasa"})
		require.NoError(t, err)
		read := func(name string) string {
			b, err := os.ReadFile(filepath.Join(bin, name))
			require.NoError(t, err)
			return string(b)
		}
		require.Equal(t, string(in), read("stdin"))
		require.Contains(t, read("args"), "geheim")
		for _, part := range strings.Fields(string(in)) {
			require.NotContains(t, read("args"), part)
			require.NotContains(t, read("env"), part)
			require.NotContains(t, osm.Where, part)
		}
	}
}
