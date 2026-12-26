package cliclient

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInstallID(t *testing.T) {
	at := func() string {
		dir := filepath.Join(t.TempDir(), "sub")
		t.Setenv("FILEX_CLI_CONFIG", filepath.Join(dir, "cli.yaml"))
		return filepath.Join(dir, "computer-id")
	}
	file := at()
	id := InstallID()
	require.Len(t, id, 32)
	require.Equal(t, id, InstallID(), "it stays")
	left, err := os.ReadDir(filepath.Dir(file))
	require.NoError(t, err)
	require.Len(t, left, 1)

	require.NoError(t, os.WriteFile(file, []byte("half a"), 0o600))
	again := InstallID()
	require.Len(t, again, 32)
	require.Equal(t, again, InstallID(), "a damaged one is made anew, and stays")

	at()
	require.NotEqual(t, again, InstallID(), "another computer")
}
