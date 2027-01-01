package ftp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/storage"
)

func fakeWith(t *testing.T, files ...string) *fakeFTP {
	t.Helper()
	s := newFakeFTP(t)
	for _, f := range files {
		s.files[f] = bytes.Repeat([]byte("ab"), 50_000)
	}
	return s
}

// copyThrough reads one file and writes it as another, as a WebDAV COPY does.
func copyThrough(ctx context.Context, d *Driver, src, dst string) error {
	in, err := d.Read(ctx, src)
	if err != nil {
		return err
	}
	return errors.Join(d.Write(ctx, dst, in, -1), in.Close())
}

// Red before lend.go: the read had the lock the write waited for.
func TestLend_AFileIsCopiedThroughTheDriver(t *testing.T) {
	s := fakeWith(t, "/fx/a")
	d := ftpDriver(t, s.addr(), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for range 3 {
		if err := copyThrough(ctx, d, "a", "b"); err != nil {
			t.Fatal(err)
		}
	}
	s.mu.Lock()
	same := bytes.Equal(s.files["/fx/b"], s.files["/fx/a"])
	s.mu.Unlock()
	if !same {
		t.Error("the copy is not the file")
	}
	// One session for the reads, one for the writes at most three times over;
	// a storage nobody reads and writes at once has one.
	if n := s.sessions.Load(); n > 4 {
		t.Errorf("%d sessions for three copies", n)
	}
}

func TestLend_OneSessionWhileNothingOverlaps(t *testing.T) {
	s := fakeWith(t, "/fx/a")
	d := ftpDriver(t, s.addr(), nil)
	for range 3 {
		in, err := d.Read(t.Context(), "a")
		if err != nil {
			t.Fatal(err)
		}
		if b, err := io.ReadAll(in); err != nil || len(b) != 100_000 {
			t.Fatalf("%d bytes, %v", len(b), err)
		}
		if err := errors.Join(in.Close(), in.Close()); err != nil {
			t.Fatal(err)
		}
		if _, err := d.List(t.Context(), ""); err != nil {
			t.Fatal(err)
		}
	}
	if n := s.sessions.Load(); n != 1 {
		t.Errorf("%d sessions, want 1", n)
	}
}

// A server with room for one connection: what waits for its own download
// gets an answer, and what waits for somebody else's goes through.
func TestLend_AServerThatTakesOneConnection(t *testing.T) {
	old := lentWait
	t.Cleanup(func() { lentWait = old })
	s := fakeWith(t, "/fx/a")
	d := ftpDriver(t, s.addr(), map[string]any{"max_attempts": 1, "total_timeout_s": 1})

	lentWait = 200 * time.Millisecond
	in, err := d.Read(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	s.busy.Store(1000)
	if _, err := d.List(t.Context(), ""); err == nil || !strings.Contains(err.Error(), "421") {
		t.Errorf("list beside a download: %v, want the server's 421", err)
	}

	lentWait = time.Minute
	done := make(chan error, 1)
	go func() { _, err := d.List(context.Background(), ""); done <- err }()
	time.Sleep(300 * time.Millisecond)
	s.busy.Store(0)
	if _, err := io.Copy(io.Discard, in); err != nil {
		t.Error(err)
	}
	if err := in.Close(); err != nil {
		t.Error(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("after the download ended: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Error("the download ended, and the listing still waits")
	}
}

func TestLend_DownloadsAreBounded(t *testing.T) {
	s := fakeWith(t, "/fx/a")
	d := ftpDriver(t, s.addr(), nil)
	var open []io.ReadCloser
	for range maxDownloads {
		in, err := d.Read(t.Context(), "a")
		if err != nil {
			t.Fatal(err)
		}
		open = append(open, in)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, err := d.Read(ctx, "a"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("one more: %v", err)
	}
	if _, err := d.List(t.Context(), ""); err != nil {
		t.Errorf("a listing beside them: %v", err)
	}
	for _, in := range open {
		_ = in.Close()
	}
	in, err := d.Read(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	_ = in.Close()
	// A file that is not there gives its place back.
	for range maxDownloads + 1 {
		if _, err := d.Read(t.Context(), "none"); !errors.Is(err, storage.ErrNotFound) {
			t.Fatal(err)
		}
	}
}
