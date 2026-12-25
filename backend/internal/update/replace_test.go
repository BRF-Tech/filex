package update

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReplaceBinary(t *testing.T) {
	for _, goos := range []string{"linux", "windows"} {
		t.Run(goos, func(t *testing.T) {
			dir := t.TempDir()
			exe := filepath.Join(dir, "filex")
			staged := filepath.Join(dir, ".filex-update-v2")
			require.NoError(t, os.WriteFile(exe, []byte("old"), 0o755))
			require.NoError(t, os.WriteFile(staged, []byte("new"), 0o755))

			require.NoError(t, replaceBinary(staged, exe, "1", goos))

			got, err := os.ReadFile(exe)
			require.NoError(t, err)
			assert.Equal(t, "new", string(got))
			if goos == "windows" {
				aside, err := os.ReadFile(exe + ".old-1")
				require.NoError(t, err)
				assert.Equal(t, "old", string(aside))
			}
		})
	}
}

func TestReplaceBinaryOnWindowsPutsTheOldOneBack(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "filex.exe")
	require.NoError(t, os.WriteFile(exe, []byte("old"), 0o755))

	require.Error(t, replaceBinary(filepath.Join(dir, "missing"), exe, "1", "windows"))

	got, err := os.ReadFile(exe)
	require.NoError(t, err)
	assert.Equal(t, "old", string(got))
}

func TestReplaceBinaryOnWindowsRemovesEarlierLeftovers(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "filex.exe")
	staged := filepath.Join(dir, "staged")
	require.NoError(t, os.WriteFile(exe, []byte("old"), 0o755))
	require.NoError(t, os.WriteFile(staged, []byte("new"), 0o755))
	require.NoError(t, os.WriteFile(exe+".old-0", []byte("older"), 0o755))

	require.NoError(t, replaceBinary(staged, exe, "1", "windows"))

	assert.NoFileExists(t, exe+".old-0")
}
