//go:build !windows

package mountctl

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// home gives the test a computer of its own.
func home(t *testing.T, sub string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "fxc") // t.TempDir is too long for a socket
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	was := shortTemp
	shortTemp = filepath.Join(dir, "tmp")
	t.Cleanup(func() { shortTemp = was })
	require.NoError(t, os.Mkdir(shortTemp, 0o777))
	h := filepath.Join(dir, sub)
	require.NoError(t, os.MkdirAll(h, 0o755))
	t.Setenv("HOME", h)
	return h
}

func TestListen_ALongHomeHasItsSocketsInTmp(t *testing.T) {
	h := home(t, strings.Repeat("a-long-user-name/", 6))
	ln, addr, err := listen()
	require.NoError(t, err)
	defer ln.Close()
	require.LessOrEqual(t, len(addr), 103)
	require.False(t, strings.HasPrefix(addr, h))
	got, err := addresses()
	require.NoError(t, err)
	require.Equal(t, []string{addr}, got)
}

func TestListen_OnlyInAPrivateFolder(t *testing.T) {
	h := home(t, "u")
	ln, addr, err := listen()
	require.NoError(t, err)
	_ = ln.Close()
	dir := filepath.Join(h, ".filex", "run")
	require.Equal(t, dir, filepath.Dir(addr))
	st, err := os.Stat(dir)
	require.NoError(t, err)
	require.EqualValues(t, 0o700, st.Mode().Perm())

	// Others can look into it: it is not used, and nobody dials into it.
	require.NoError(t, os.Chmod(dir, 0o755))
	ln, addr, err = listen()
	require.NoError(t, err)
	defer ln.Close()
	require.Equal(t, shortTemp, filepath.Dir(filepath.Dir(addr)))
	_, err = dial(context.Background(), filepath.Join(dir, "mount-x.sock"))
	require.ErrorContains(t, err, "private folder")

	// Somebody has put a link where the folder in /tmp would be.
	_ = ln.Close()
	require.NoError(t, os.RemoveAll(filepath.Dir(addr)))
	require.NoError(t, os.Mkdir(filepath.Join(h, "theirs"), 0o700))
	require.NoError(t, os.Symlink(filepath.Join(h, "theirs"), filepath.Dir(addr)))
	_, _, err = listen()
	require.Error(t, err)
}

func TestAnotherUserGetsNoConnection(t *testing.T) {
	home(t, "u")
	ln, addr, err := listen()
	require.NoError(t, err)
	was, done := self, make(chan struct{})
	self = func() int { return was() + 1 }
	defer func() { _ = ln.Close(); <-done; self = was }()
	got := make(chan net.Conn, 1)
	go func() {
		defer close(done)
		if c, err := ln.Accept(); err == nil {
			got <- c
		}
	}()

	// The one who dials looks who listens.
	_, err = dial(context.Background(), addr)
	require.ErrorIs(t, err, errOther)

	// The one who listens looks who dials.
	c, err := net.Dial("unix", addr)
	require.NoError(t, err)
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, err = c.Read(make([]byte, 1))
	require.Error(t, err)
	require.NotErrorIs(t, err, os.ErrDeadlineExceeded, "it was let in")
	require.Empty(t, got)
}

func TestAddresses_RemovesWhatAKilledMountLeft(t *testing.T) {
	h := home(t, "u")
	dir := filepath.Join(h, ".filex", "run")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	dead := filepath.Join(dir, "mount-dead.sock")
	ln, err := net.Listen("unix", dead)
	require.NoError(t, err)
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	require.NoError(t, ln.Close())

	got, err := addresses()
	require.NoError(t, err)
	require.Empty(t, got)
	require.FileExists(t, dead, "it could be one that is just starting")
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(dead, old, old))
	_, err = addresses()
	require.NoError(t, err)
	require.NoFileExists(t, dead)
}
