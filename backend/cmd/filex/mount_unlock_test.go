package main

import (
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/e2eview"
)

func TestMountUnlock_OneLineForEachFolder(t *testing.T) {
	cmd := mountCmd()
	cmd.SetIn(strings.NewReader("first one\nsecond\n"))
	ask := secretOf(cmd, false, true)
	for _, want := range []string{"first one", "second"} {
		s, err := ask("docs://a")
		require.NoError(t, err)
		require.Equal(t, e2eview.Secret{Password: want}, s)
	}
	_, err := ask("docs://c")
	require.Error(t, err, "no line is left for it")

	cmd.SetIn(strings.NewReader("ABCD-EFGH\n"))
	s, err := secretOf(cmd, true, true)("docs://a")
	require.NoError(t, err)
	require.Equal(t, e2eview.Secret{RecoveryKey: "ABCD-EFGH"}, s)
}

func TestMountUnlock_Says(t *testing.T) {
	err := unlockErr("docs://a", e2edecrypt.ErrWrongPassword)
	var exit *exitError
	require.True(t, errors.As(err, &exit))
	require.Equal(t, exitDecryptWrongSecret, exit.code)
	require.Contains(t, unlockErr("docs://a", e2eview.ErrNotEncryptedFolder).Error(), "docs://a")
	require.Equal(t, "filex mount unlock docs://a", unlockCommand("", "docs://a"))
	require.Equal(t, "filex mount unlock Z: docs://a", unlockCommand(`Z:\`, "docs://a"))
	quoted := `'docs://my accounts'`
	if runtime.GOOS == "windows" {
		quoted = `"docs://my accounts"`
	}
	require.Equal(t, "filex mount unlock "+quoted, unlockCommand("", "docs://my accounts"))

	cmd := mountCmd()
	cmd.SetArgs([]string{"--recovery-key", "/nowhere"})
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	require.ErrorContains(t, cmd.Execute(), "--unlock")
	require.Nil(t, cmd.Flags().Lookup("password"), "never on the command line")
}
