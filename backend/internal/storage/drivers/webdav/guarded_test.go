package webdav

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/netguard"
	"github.com/brf-tech/filex/backend/internal/storage"
)

func guardedOn(t *testing.T, h http.HandlerFunc) *Driver {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	d, err := NewGuarded(context.Background(), map[string]any{"url": srv.URL, "root": "/dav", "user": "u", "password": "p"}, netguard.Policy{Loopback: true})
	require.NoError(t, err)
	t.Cleanup(d.CloseIdle)
	return d
}

func davAnswer(hrefs ...string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:">`)
	for _, h := range hrefs {
		fmt.Fprintf(&b, `<d:response><d:href>%s</d:href><d:propstat><d:prop><d:resourcetype/><d:getcontentlength>1</d:getcontentlength></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`, h)
	}
	return b.String() + `</d:multistatus>`
}

// A plus in a name is a plus: read as a query value it came back a space, and
// every read, move and delete of the file then asked for a name that is not
// there. An address in full names the same entry as its path.
func TestList_NamesAsTheServerWritesThem(t *testing.T) {
	d := guardedOn(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, davAnswer("/dav/", "/dav/a+b%20c.txt", "/dav/%2541.txt", "http://elsewhere.test/dav/full.txt", "/dav/..", "/dav/%2e%2e"))
	})
	objs, err := d.List(context.Background(), "")
	require.NoError(t, err)
	var names []string
	for _, o := range objs {
		names = append(names, o.Name)
	}
	assert.ElementsMatch(t, []string{"a+b c.txt", "%41.txt", "full.txt"}, names)
}

func TestGuarded_AListingThatBreaksOffIsAnError(t *testing.T) {
	d := guardedOn(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, davAnswer("/dav/a.txt")[:120])
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	})
	_, err := d.List(context.Background(), "")
	require.Error(t, err, "a part of a folder was taken for the whole of it")
}

func TestGuarded_AnEndlessListingIsRefused(t *testing.T) {
	d := guardedOn(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, davAnswer("/dav/a.txt", "/dav/"+strings.Repeat("x", 4096)))
	})
	d.maxAnswer = 1024
	_, err := d.List(context.Background(), "")
	require.ErrorIs(t, err, ErrAnswerTooLarge)
}

func TestGuarded_TheStatusIsKept(t *testing.T) {
	status := 0
	d := guardedOn(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) })
	for _, status = range []int{401, 403, 404} {
		_, err := d.List(context.Background(), "x")
		require.Error(t, err)
		if status == 404 {
			assert.ErrorIs(t, err, storage.ErrNotFound)
			continue
		}
		var got interface{ HTTPStatusCode() int }
		require.True(t, errors.As(err, &got), "%v", err)
		assert.Equal(t, status, got.HTTPStatusCode())
	}
}

func TestGuarded_ThisMachineIsNotDialled(t *testing.T) {
	asked := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	defer srv.Close()
	for _, u := range []string{srv.URL, strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)} {
		d, err := NewGuarded(context.Background(), map[string]any{"url": u, "user": "u", "password": "p"}, netguard.Policy{Private: true})
		require.NoError(t, err)
		_, err = d.List(context.Background(), "")
		require.ErrorIs(t, err, netguard.ErrPrivateTarget, u)
	}
	assert.False(t, asked)
}
