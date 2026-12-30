package mountctl

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func home(t *testing.T, _ string) string { return t.TempDir() }

func TestPipe(t *testing.T) {
	ln, addr, err := listen()
	require.NoError(t, err)
	for range 3 { // one after the other, and the next is there meanwhile
		here, err := dial(context.Background(), addr)
		require.NoError(t, err)
		there, err := ln.Accept()
		require.NoError(t, err)

		read := make(chan string, 1)
		go func() { // a read that waits does not hold up a write
			b := make([]byte, 5)
			_, _ = io.ReadFull(here, b)
			read <- string(b)
		}()
		time.Sleep(50 * time.Millisecond)
		_, err = here.Write([]byte("hello"))
		require.NoError(t, err)
		b := make([]byte, 5)
		_, err = io.ReadFull(there, b)
		require.NoError(t, err)
		require.Equal(t, "hello", string(b))
		_, err = there.Write([]byte("world"))
		require.NoError(t, err)
		require.Equal(t, "world", <-read)
		require.NoError(t, there.Close())
		_, err = here.Read(b)
		require.Error(t, err)
		_ = here.Close()
	}

	got, err := addresses()
	require.NoError(t, err)
	require.Contains(t, got, addr)

	ended := make(chan error, 1)
	go func() { _, err := ln.Accept(); ended <- err }()
	time.Sleep(50 * time.Millisecond)
	require.NoError(t, ln.Close())
	require.ErrorIs(t, <-ended, net.ErrClosed)
	_, err = dial(context.Background(), addr)
	require.Error(t, err)
}

func TestAnotherUserGetsNoConnection(t *testing.T) {
	ln, addr, err := listen()
	require.NoError(t, err)
	defer ln.Close()
	was := self
	defer func() { self = was }()
	self = func() (*windows.SID, error) { return windows.StringToSid("S-1-5-18") }
	_, err = dial(context.Background(), addr)
	require.ErrorIs(t, err, errOther)
}
