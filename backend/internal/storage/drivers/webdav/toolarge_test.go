package webdav

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// refusingServer answers every request with one status, in process (no
// socket), after reading the body the way a server that refuses it does.
type refusingServer int

func (s refusingServer) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
	}
	return &http.Response{
		StatusCode: int(s),
		Status:     http.StatusText(int(s)),
		Proto:      "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header:  http.Header{},
		Body:    io.NopCloser(strings.NewReader("")),
		Request: r,
	}, nil
}

// Issue #159: a server that refuses a file for its size (413: nginx's
// client_max_body_size in front of Nextcloud, say) is a storage size limit,
// the same answer an object store's EntityTooLarge is - not a fault of its own
// that a client should retry. Any other refusal stays what it was.
func TestWrite_413IsStorageTooLarge(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   bool
	}{
		{http.StatusRequestEntityTooLarge, true},
		{http.StatusForbidden, false},
		{http.StatusInsufficientStorage, false},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			d := &Driver{}
			if err := d.Init(context.Background(), map[string]any{"url": "https://dav.filex.invalid/files/", "user": "u", "password": "p"}); err != nil {
				t.Fatalf("init: %v", err)
			}
			d.client = &http.Client{Transport: refusingServer(tc.status)}

			body := bytes.Repeat([]byte("x"), 1024)
			err := d.Write(context.Background(), "big.iso", bytes.NewReader(body), int64(len(body)))
			if err == nil {
				t.Fatal("a refused write answered success")
			}
			if got := storage.IsTooLarge(err); got != tc.want {
				t.Fatalf("IsTooLarge(%v) = %v, want %v", err, got, tc.want)
			}
		})
	}
}
