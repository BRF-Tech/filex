package davlogin

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// putWhole sends a PUT as KDE's WebDAV does: all of it, and only then a look at
// the answer.
func putWhole(t *testing.T, c net.Conn, br *bufio.Reader, set func(*http.Request), body []byte) *http.Response {
	t.Helper()
	r, err := http.NewRequest(http.MethodPut, "http://"+c.RemoteAddr().String()+"/a.bin", bytes.NewReader(body))
	require.NoError(t, err)
	if set != nil {
		set(r)
	}
	require.NoError(t, r.Write(c), "the connection broke before the file was sent")
	res, err := http.ReadResponse(br, r)
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, res.Body)
	require.NoError(t, err)
	return res
}

func TestRequire_AFileSentWithoutTheLoginIsReadSoTheProgramCanSendItAgain(t *testing.T) {
	l, err := New()
	require.NoError(t, err)
	var got int64
	srv := httptest.NewServer(l.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusCreated)
	})))
	defer srv.Close()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	require.NoError(t, err)
	defer c.Close()
	require.NoError(t, c.SetDeadline(time.Now().Add(30*time.Second)))
	br := bufio.NewReader(c)
	body := make([]byte, 20<<20)

	res := putWhole(t, c, br, nil, body)
	require.Equal(t, http.StatusUnauthorized, res.StatusCode)
	require.Contains(t, res.Header.Get("WWW-Authenticate"), "Basic ")
	require.False(t, res.Close, "the program sends the file again on this connection")

	res = putWhole(t, c, br, func(r *http.Request) { r.SetBasicAuth(l.user, l.password) }, body)
	require.Equal(t, http.StatusCreated, res.StatusCode)
	require.EqualValues(t, len(body), got)
}

// curl waits for a word before it sends the file, and sends nothing after a
// 401: the answer must not wait for the file either.
func TestRefuse_NothingIsReadAfterExpectContinue(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { Refuse(w, r, "filex", "no") }))
	defer srv.Close()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	require.NoError(t, err)
	defer c.Close()
	require.NoError(t, c.SetDeadline(time.Now().Add(10*time.Second)))
	_, err = io.WriteString(c, "PUT /a HTTP/1.1\r\nHost: x\r\nExpect: 100-continue\r\nContent-Length: "+strconv.Itoa(5<<20)+"\r\n\r\n")
	require.NoError(t, err)
	res, err := http.ReadResponse(bufio.NewReader(c), nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, res.StatusCode)
}

func TestRefuse_ABodyThatStopsIsNotWaitedForLong(t *testing.T) {
	old := unreadIdle
	unreadIdle = 200 * time.Millisecond
	defer func() { unreadIdle = old }()
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		Refuse(w, r, "filex", "no")
	}))
	defer srv.Close()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	require.NoError(t, err)
	defer c.Close()
	_, err = io.WriteString(c, "PUT /a HTTP/1.1\r\nHost: x\r\nContent-Length: 1000000\r\n\r\nabc")
	require.NoError(t, err)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("still waiting for a body that does not come")
	}
}
