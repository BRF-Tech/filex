//go:build linux

package davlogin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func openTestTerminal() (master, slave *os.File, err error) {
	if master, err = os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_CLOEXEC, 0); err != nil {
		return nil, nil, err
	}
	fd := int(master.Fd())
	if err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		return nil, nil, err
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		return nil, nil, err
	}
	slave, err = os.OpenFile("/dev/pts/"+strconv.Itoa(n), os.O_RDWR|unix.O_NOCTTY, 0)
	return master, slave, err
}

// A program that asks as mount_webdav does: on /dev/tty, the password with the
// echo off, and what was typed before the question thrown away.
const asking = `
printf 'Username: ' >/dev/tty; read u </dev/tty
stty -echo </dev/tty
throw_away() { while read -t 0.2 x </dev/tty; do :; done; }
throw_away 2>/dev/null
printf 'Password: ' >/dev/tty; read p </dev/tty
stty echo </dev/tty
printf '%s\n%s\n' "$u" "$p" > "$1"
tr '\0' ' ' < /proc/$$/cmdline > "$1.args"; env > "$1.env"
echo "mounted for $u"
exit "$2"
`

func TestRunInTerminalTypesTheLogin(t *testing.T) {
	l, err := New()
	require.NoError(t, err)
	got := filepath.Join(t.TempDir(), "got")
	out, err := l.runInTerminal(exec.Command("bash", "-c", asking, "ask", got, "0"), openTestTerminal)
	require.NoError(t, err)
	b, err := os.ReadFile(got)
	require.NoError(t, err)
	require.Equal(t, l.lines(), string(b))
	require.Contains(t, out, "mounted for (hidden)")
	require.NotContains(t, out, l.password)
	for _, f := range []string{got + ".args", got + ".env"} {
		b, err := os.ReadFile(f)
		require.NoError(t, err)
		require.NotEmpty(t, b)
		require.NotContains(t, string(b), l.password)
		require.NotContains(t, string(b), l.user)
	}

	_, err = l.runInTerminal(exec.Command("bash", "-c", asking, "ask", got, "7"), openTestTerminal)
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit)
	require.Equal(t, 7, exit.ExitCode())
}

// mount_smbfs has the name in its address and asks for the password only.
func TestRunInTerminalTypesAPasswordAlone(t *testing.T) {
	const asks = `
stty -echo </dev/tty
printf 'Password for localhost: ' >/dev/tty; read p </dev/tty
stty echo </dev/tty
printf '%s' "$p" > "$1"; echo "no such share: $p"; exit 3
`
	got := filepath.Join(t.TempDir(), "got")
	out, err := Password("s3cret").runInTerminal(exec.Command("bash", "-c", asks, "ask", got), openTestTerminal)
	require.Error(t, err)
	b, err := os.ReadFile(got)
	require.NoError(t, err)
	require.Equal(t, "s3cret", string(b))
	require.Contains(t, out, "no such share: (hidden)")
}

func TestAnswersOneQuestionAtATime(t *testing.T) {
	l, err := New()
	require.NoError(t, err)
	a := &answers{l: l}
	require.Empty(t, a.read([]byte("User")))
	require.Equal(t, l.user+"\n", a.read([]byte("name: ")))
	require.Empty(t, a.read([]byte(l.user+"\r\nPass")))
	require.Equal(t, l.password+"\n", a.read([]byte("word: ")))
	require.Empty(t, a.read([]byte("\r\nUsername: Password: ")), "each is typed once")
}
