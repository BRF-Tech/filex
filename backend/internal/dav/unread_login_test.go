package dav

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Dolphin sends the file before it is asked for the login, whole, and then
// again with it: the first answer has to reach it.
func TestPutWithoutTheLoginThenAgainWithItOnOneConnection(t *testing.T) {
	ha := newHarness(t)
	ha.addStorage(t, "main", false, false)
	u, err := url.Parse(ha.srv.URL)
	require.NoError(t, err)
	c, err := net.Dial("tcp", u.Host)
	require.NoError(t, err)
	defer c.Close()
	require.NoError(t, c.SetDeadline(time.Now().Add(60*time.Second)))
	br := bufio.NewReader(c)
	body := make([]byte, 10<<20)
	for _, login := range []bool{false, true} {
		r, err := http.NewRequest(http.MethodPut, ha.srv.URL+"/dav/main/big.bin", bytes.NewReader(body))
		require.NoError(t, err)
		want := http.StatusUnauthorized
		if login {
			r.SetBasicAuth(ha.adminEmail, ha.adminPass)
			want = http.StatusCreated
		}
		require.NoError(t, r.Write(c), "the connection broke before the file was sent")
		res, err := http.ReadResponse(br, r)
		require.NoError(t, err)
		_, _ = io.Copy(io.Discard, res.Body)
		require.Equal(t, want, res.StatusCode)
	}
}
