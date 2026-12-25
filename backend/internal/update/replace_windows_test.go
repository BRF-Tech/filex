package update

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHelperRunningBinary is not a test: it is the program the test below
// replaces while it runs. It says so and waits for its input to close.
func TestHelperRunningBinary(t *testing.T) {
	if os.Getenv("FILEX_TEST_RUNNING_BINARY") != "1" {
		t.Skip("only runs as the child of TestReplaceBinaryOverARunningProgram")
	}
	fmt.Println("running")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// The other tests move plain files, which Windows never refused. This one has
// a program running from the path, as `filex self-update` does (issue #204).
// The folder's name holds characters a file pattern would read as a pattern.
func TestReplaceBinaryOverARunningProgram(t *testing.T) {
	self, err := os.Executable()
	require.NoError(t, err)
	dir := filepath.Join(t.TempDir(), "tools [x]")
	require.NoError(t, os.Mkdir(dir, 0o755))
	exe := filepath.Join(dir, "filex.exe")
	require.NoError(t, copyFile(self, exe))

	cmd := exec.Command(exe, "-test.run=^TestHelperRunningBinary$")
	cmd.Env = append(os.Environ(), "FILEX_TEST_RUNNING_BINARY=1")
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			_ = stdin.Close()
			_ = cmd.Wait()
		}
	}
	defer stop()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err)
	require.Contains(t, line, "running")

	staged := filepath.Join(dir, "staged")
	require.NoError(t, os.WriteFile(staged, []byte("new"), 0o755))
	require.Error(t, os.Rename(staged, exe), "Windows is expected to refuse this; without that the test proves nothing")

	require.NoError(t, replaceBinary(staged, exe, "1", runtime.GOOS))
	got, err := os.ReadFile(exe)
	require.NoError(t, err)
	assert.Equal(t, "new", string(got))
	assert.FileExists(t, exe+".old-1")

	// The next update, with the program gone, clears what this one left.
	stop()
	require.NoError(t, os.WriteFile(staged, []byte("newer"), 0o755))
	require.NoError(t, replaceBinary(staged, exe, "2", runtime.GOOS))
	assert.NoFileExists(t, exe+".old-1")
}
