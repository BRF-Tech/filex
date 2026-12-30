package mountfs

// Two computers, one server, no kernel: what an open file reads and what its
// close does, against the server's real handlers (rig). live_test.go asks the
// same of real mounts.

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/mountfs/e2etest"
)

var bg = context.Background()

func open(t *testing.T, f *FS, name string, flags int) *File {
	t.Helper()
	h, err := f.OpenFile(bg, "/"+name, flags)
	if err != nil {
		t.Fatalf("open %s: %v", name, err)
	}
	return h
}

// rest reads an open file from its start to its end.
func rest(h *File) (string, error) {
	var out []byte
	buf := make([]byte, 100<<10)
	for {
		n, err := h.ReadAt(bg, buf, int64(len(out)))
		out = append(out, buf[:n]...)
		if errors.Is(err, io.EOF) {
			return string(out), nil
		}
		if err != nil {
			return string(out), err
		}
	}
}

func read(t *testing.T, f *FS, name string) string {
	t.Helper()
	h := open(t, f, name, os.O_RDONLY)
	s, err := rest(h)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	if err := h.Close(bg); err != nil {
		t.Fatal(err)
	}
	return s
}

func write(t *testing.T, h *File, s string, off int64) {
	t.Helper()
	if _, err := h.WriteAt(bg, []byte(s), off); err != nil {
		t.Fatal(err)
	}
}

// faults is a transport between one client and the server.
type faults func(req *http.Request, next http.RoundTripper) (*http.Response, error)

func (f faults) on(s cliclient.Server) {
	c := e2etest.Conn(s)
	next := http.DefaultTransport
	if c.HTTP != nil && c.HTTP.Transport != nil {
		next = c.HTTP.Transport
	}
	c.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) { return f(r, next) })}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (r roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return r(req) }

func isDownload(r *http.Request) bool { return r.URL.Query().Get("action") == "download" }
func isUpload(r *http.Request) bool   { return r.URL.Query().Get("action") == "upload" }

// The listing is trusted for AttrTTL; an open is not a listing. However long
// that is, the next open reads what was saved.
func TestOpen_ReadsTheSavedVersionWhateverTheListingSays(t *testing.T) {
	r := newRig(t)
	for _, to := range []string{pattern("new", 9758), pattern("new", 300), pattern("new", 9716), ""} {
		first := pattern("old", 9716)
		r.save("plan.txt", first)
		f := r.fs(func(c *Config) { c.AttrTTL = time.Hour })
		same(t, "first", read(t, f, "plan.txt"), first)
		later()
		r.save("plan.txt", to)
		h := open(t, f, "plan.txt", os.O_RDONLY)
		if got := h.Stat().Size; got != int64(len(to)) {
			t.Errorf("size of the open file = %d, want %d", got, len(to))
		}
		got, err := rest(h)
		if err != nil {
			t.Fatal(err)
		}
		same(t, "after the change", got, to)
		_ = h.Close(bg)
		st, err := f.Stat(bg, "/plan.txt")
		if err != nil || st.Size != int64(len(to)) {
			t.Errorf("stat after the open = %+v, %v", st, err)
		}
	}
}

// Two saves inside one tick of the storage's clock: the same size and the same
// date, and other bytes.
func TestOpen_TwoSavesWithOneDateAreTwoVersions(t *testing.T) {
	r := newRig(t)
	// ⚠ Ahead, not now: a date that is three seconds old names its bytes for good
	// (FileVersion.Settled), and a busy machine needs longer than that to get to
	// the first read.
	at := time.Now().Add(time.Minute).Truncate(time.Second)
	r.save("plan.txt", "")
	put := func(s string) {
		p := r.disk("plan.txt")
		if err := os.WriteFile(p, r.e2e.Bytes(t, s), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	old, now := pattern("old", 5000), pattern("new", 5000)
	f := r.fs(nil)
	put(old)
	same(t, "first", read(t, f, "plan.txt"), old)
	put(now)
	same(t, "second", read(t, f, "plan.txt"), now)
}

// What an open costs: one small request each time, and the bytes only once.
func TestOpen_Costs(t *testing.T) {
	r := newRig(t)
	const mib = 1 << 20
	film := pattern("f", 7*mib)
	r.save("film.bin", film)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(r.disk("film.bin"), old, old); err != nil {
		t.Fatal(err)
	}
	f := r.fs(nil)
	if _, err := f.ReadDir(bg, "/"); err != nil {
		t.Fatal(err)
	}
	const ask = "GET /api/files/manager download bytes=-1"
	first := r.asked(func() { same(t, "film", read(t, f, "film.bin"), film) })
	want := []string{
		ask,
		"GET /api/files/manager download bytes=0-4194303",
		"GET /api/files/manager download bytes=4194304-7340031",
	}
	if r.e2e != nil {
		// Its header, and then whole chunks, a few blocks of them at a time.
		want = []string{ask, "GET /api/files/manager download bytes=0-96", "GET /api/files/manager download bytes=0-7340144"}
	}
	if !slices.Equal(first, want) {
		t.Errorf("first read asked\n%s\nwant\n%s", strings.Join(first, "\n"), strings.Join(want, "\n"))
	}
	again := r.asked(func() { same(t, "film again", read(t, f, "film.bin"), film) })
	if !slices.Equal(again, []string{ask}) {
		t.Errorf("a second read asked\n%s", strings.Join(again, "\n"))
	}
	// Readers at once, as the kernel's read-ahead is: one fetch per block.
	g := r.fs(nil)
	h := open(t, g, "film.bin", os.O_RDONLY)
	defer h.Close(bg)
	ahead := r.asked(func() {
		var wg sync.WaitGroup
		for i := range 32 {
			wg.Go(func() {
				buf := make([]byte, 128<<10)
				if _, err := h.ReadAt(bg, buf, int64(i)*int64(len(buf))); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
	})
	if len(ahead) != 1 {
		t.Errorf("4 MiB of read-ahead asked %d times:\n%s", len(ahead), strings.Join(ahead, "\n"))
	}
	// Opening to write and writing nothing is not a save, and neither is it a
	// download.
	idle := r.asked(func() {
		if err := open(t, f, "film.bin", os.O_RDWR).Close(bg); err != nil {
			t.Fatal(err)
		}
	})
	if !slices.Equal(idle, []string{ask}) {
		t.Errorf("an open that wrote nothing asked\n%s", strings.Join(idle, "\n"))
	}
	// Replacing a file does not fetch the one it replaces.
	replace := r.asked(func() {
		h := open(t, f, "film.bin", os.O_WRONLY)
		if err := h.Truncate(bg, 0); err != nil {
			t.Fatal(err)
		}
		write(t, h, "short", 0)
		if err := h.Close(bg); err != nil {
			t.Fatal(err)
		}
	})
	if r.e2e != nil {
		// Beside those the folder's key is asked about, before and after.
		replace = slices.DeleteFunc(replace, func(q string) bool { return q == ask })
		if !slices.Equal(replace, []string{"POST /api/files/manager upload"}) {
			t.Errorf("replacing a file asked\n%s", strings.Join(replace, "\n"))
		}
	} else if !slices.Equal(replace, []string{ask, ask, "POST /api/files/manager upload"}) {
		t.Errorf("replacing a file asked\n%s", strings.Join(replace, "\n"))
	}
	same(t, "replaced", r.onServer("film.bin"), "short")
}

// An open file is one version to its end, or an error - on whichever block the
// other version turns up.
func TestRead_AnOpenFileIsOneVersionOrAnError(t *testing.T) {
	r := newRig(t)
	const block = 64 << 10
	old := pattern("old", 4*block)
	for _, now := range []string{pattern("new", 4*block), pattern("new", 6*block), pattern("new", 3*block), ""} {
		r.save("film.bin", old)
		f := r.fs(func(c *Config) { c.BlockSize = block })
		h := open(t, f, "film.bin", os.O_RDONLY)
		buf := make([]byte, block)
		if _, err := h.ReadAt(bg, buf, 0); err != nil {
			t.Fatal(err)
		}
		later()
		r.save("film.bin", now)
		got, err := rest(h)
		// An encrypted chunk is larger than this file: all of it was read.
		if whole := r.e2e != nil && err == nil && got == old; !whole && Classify(err) != ErrStale {
			t.Errorf("reading on over a change to %d bytes: %v", len(now), err)
		}
		same(t, "what was read before the error", got, old[:len(got)])
		same(t, "a later open", read(t, f, "film.bin"), now)
		// The old open still has what it has read.
		if n, err := h.ReadAt(bg, buf, 0); err != nil || string(buf[:n]) != old[:block] {
			t.Errorf("the first block again: %d, %v", n, err)
		}
		if got := h.Stat().Size; got != int64(len(old)) {
			t.Errorf("the open file's size is now %d", got)
		}
		_ = h.Close(bg)
	}
}

// Between an open and its first read nobody has seen anything yet: the read
// gets the new version instead of an error.
func TestRead_AChangeBeforeTheFirstReadIsNoError(t *testing.T) {
	r := newRig(t)
	r.save("log.txt", "one\n")
	f := r.fs(nil)
	h := open(t, f, "log.txt", os.O_RDONLY)
	defer h.Close(bg)
	was := h.Generation()
	later()
	r.save("log.txt", "one\ntwo\n")
	got, err := rest(h)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "log", got, "one\ntwo\n")
	if h.Generation() == was || h.Stat().Size != 8 {
		t.Errorf("the open file does not say it moved: %+v", h.Stat())
	}
}

// A body that ends early is an error, never a short read: a short read is the
// end of the file to the kernel, and zeros or a torn upload to the person.
func TestRead_ABodyThatEndsEarlyIsAnError(t *testing.T) {
	r := newRig(t)
	body := pattern("x", 9000)
	r.save("plan.txt", body)
	f := r.fs(nil)
	faults(func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
		resp, err := next.RoundTrip(req)
		if err == nil && strings.HasPrefix(req.Header.Get("Range"), "bytes=0-") {
			resp.Body = struct {
				io.Reader
				io.Closer
			}{io.LimitReader(resp.Body, 5000), resp.Body}
		}
		return resp, err
	}).on(f.cfg.Client)
	h := open(t, f, "plan.txt", os.O_RDWR)
	if got, err := rest(h); err == nil || got != "" {
		t.Errorf("read %d bytes, %v", len(got), err)
	}
	if _, err := h.WriteAt(bg, []byte("X"), 0); err == nil {
		t.Error("a write over half a file went through")
	}
	_ = h.Close(bg)
	same(t, "on the server", r.onServer("plan.txt"), body)
}

// beside is the one file of docs:// that is not name.
func beside(t *testing.T, r *rig, name string) string {
	t.Helper()
	var other []string
	for _, n := range r.names() {
		if n != name {
			other = append(other, n)
		}
	}
	if len(other) != 1 {
		t.Fatalf("beside %s: %v", name, other)
	}
	return other[0]
}

func TestSave_KeepsBothWhenTheServerHasAnotherVersion(t *testing.T) {
	for _, c := range []struct {
		name   string
		theirs string
		flags  int
	}{
		{"longer", pattern("new", 9758), os.O_RDWR},
		{"same size", pattern("new", 9716), os.O_RDWR},
		{"a file made anew", pattern("new", 100), os.O_WRONLY | os.O_TRUNC},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			old := pattern("old", 9716)
			r.save("plan.txt", old)
			var said []string
			f := r.fs(func(cfg *Config) { cfg.Notice = func(m Notice) { said = append(said, m.Text) } })
			mine := "MINE" + old[4:]
			if c.flags&os.O_TRUNC != 0 {
				mine = "MINE"
			}
			h := open(t, f, "plan.txt", c.flags)
			write(t, h, "MINE", 0)
			later()
			r.save("plan.txt", c.theirs)
			if err := h.Save(bg); Classify(err) != ErrStale {
				t.Errorf("close answered %v", err)
			}
			copied := beside(t, r, "plan.txt")
			same(t, "theirs", r.onServer("plan.txt"), c.theirs)
			same(t, "mine", r.onServer(copied), mine)
			if len(said) != 1 || !strings.Contains(said[0], copied) {
				t.Errorf("the person was told %q", said)
			}
			// The file that is open goes on as the copy.
			write(t, h, "MORE", 0)
			if err := h.Close(bg); err != nil {
				t.Errorf("close after another write: %v", err)
			}
			same(t, "theirs, later", r.onServer("plan.txt"), c.theirs)
			same(t, "mine, later", r.onServer(beside(t, r, "plan.txt")), "MORE"+mine[4:])
			same(t, "a later open", read(t, f, "plan.txt"), c.theirs)
		})
	}
}

func TestSave_TwoConflictsInOneMinuteAreTwoCopies(t *testing.T) {
	r := newRig(t)
	for i := range 2 {
		r.save("plan.txt", pattern("old", 100+i))
		h := open(t, r.fs(nil), "plan.txt", os.O_RDWR)
		write(t, h, "MINE", 0)
		later()
		r.save("plan.txt", pattern("new", 200+i))
		_ = h.Close(bg)
	}
	if n := r.names(); len(n) != 3 {
		t.Errorf("on the server: %v", n)
	}
}

// An edit outlives a delete, as it does in the sync.
func TestSave_AFileDeletedMeanwhileComesBack(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", "old")
	f := r.fs(nil)
	h := open(t, f, "plan.txt", os.O_RDWR)
	write(t, h, "NEW", 0)
	if _, err := r.program().Remove(bg, "docs://plan.txt"); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(bg); err != nil {
		t.Fatal(err)
	}
	same(t, "on the server", r.onServer("plan.txt"), "NEW")
}

// A new date alone is not another version: the bytes are compared.
func TestSave_AFileDatedAnewIsNotAConflict(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", "old")
	h := open(t, r.fs(nil), "plan.txt", os.O_RDWR)
	write(t, h, "NEW", 0)
	at := time.Now().Add(time.Minute)
	if err := os.Chtimes(r.disk("plan.txt"), at, at); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(bg); err != nil {
		t.Fatal(err)
	}
	same(t, "on the server", r.onServer("plan.txt"), "NEW")
	if n := r.names(); len(n) != 1 {
		t.Errorf("on the server: %v", n)
	}
}

// Another computer's save of the same length in the same second, on a storage
// that dates files in whole seconds.
func TestSave_TheSameSizeAndTheSameSecondIsStillAConflict(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", "")
	p := r.disk("plan.txt")
	at := time.Now().Add(time.Minute).Truncate(time.Second) // ahead: see TestOpen_TwoSavesWithOneDateAreTwoVersions
	put := func(s string) {
		if err := os.WriteFile(p, r.e2e.Bytes(t, s), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	put("old")
	h := open(t, r.fs(nil), "plan.txt", os.O_RDWR)
	write(t, h, "M", 0)
	put("new")
	if err := h.Close(bg); Classify(err) != ErrStale {
		t.Errorf("close answered %v", err)
	}
	same(t, "theirs", r.onServer("plan.txt"), "new")
	same(t, "mine", r.onServer(beside(t, r, "plan.txt")), "Mld")
}

// The upload arrived and its answer did not: the retry finds its own bytes on
// the server, which is not a conflict.
func TestSave_AnUploadWhoseAnswerWasLostIsNotAConflict(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", "old")
	f := r.fs(nil)
	lost := false
	faults(func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
		resp, err := next.RoundTrip(req)
		if err == nil && isUpload(req) && !lost {
			lost = true
			_ = resp.Body.Close()
			return nil, errors.New("connection reset")
		}
		return resp, err
	}).on(f.cfg.Client)
	h := open(t, f, "plan.txt", os.O_RDWR)
	write(t, h, "NEW+", 0)
	if err := h.Save(bg); err == nil {
		t.Error("the first close should have failed")
	}
	if err := h.Close(bg); err != nil {
		t.Errorf("the second try: %v", err)
	}
	if n := r.names(); len(n) != 1 {
		t.Errorf("on the server: %v", n)
	}
	same(t, "on the server", r.onServer("plan.txt"), "NEW+")
}

// What cannot be uploaded at all stays on this computer, and the person is
// told where.
func TestSave_WhatCannotBeUploadedIsKeptHere(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", "old")
	dir := filepath.Join(t.TempDir(), "unsaved")
	var said Notice
	f := r.fs(func(c *Config) { c.UnsavedDir = dir; c.Notice = func(m Notice) { said = m } })
	faults(func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
		if isUpload(req) {
			return nil, errors.New("no route to host")
		}
		return next.RoundTrip(req)
	}).on(f.cfg.Client)
	h := open(t, f, "plan.txt", os.O_RDWR)
	write(t, h, "NEW", 0)
	if err := h.Save(bg); err == nil {
		t.Error("close said it was saved")
	}
	if err := h.Close(bg); err == nil {
		t.Error("release said it was saved")
	}
	kept, err := filepath.Glob(filepath.Join(dir, "2*"))
	if err != nil || len(kept) != 1 {
		t.Fatalf("kept: %v, %v", kept, err)
	}
	same(t, "kept", r.e2e.Kept(t, kept[0], "plan.txt"), "NEW")
	if said.Copy != kept[0] || !strings.Contains(said.Text, "/plan.txt") || !strings.Contains(said.Text, "no route to host") || strings.Contains(said.Text, "`") {
		t.Errorf("the person was told %+v", said)
	}
	same(t, "on the server", r.onServer("plan.txt"), "old")
}

// Programs on one computer share a file the way they do on a disk: each sees
// the other's writes, and two of them saving it are not a conflict.
func TestOpen_ProgramsOnOneMountShareAFile(t *testing.T) {
	r := newRig(t)
	r.save("log.txt", "zero\n")
	f := r.fs(nil)
	before := open(t, f, "log.txt", os.O_RDONLY)
	one, two := open(t, f, "log.txt", os.O_WRONLY|os.O_APPEND), open(t, f, "log.txt", os.O_WRONLY|os.O_APPEND)
	write(t, one, "one\n", 0)
	write(t, two, "two\n", 0)
	after := open(t, f, "log.txt", os.O_RDONLY)
	want := "zero\none\ntwo\n"
	for _, h := range []*File{before, after} {
		got, err := rest(h)
		if err != nil {
			t.Fatal(err)
		}
		same(t, "a reader", got, want)
	}
	if st, err := f.Stat(bg, "/log.txt"); err != nil || st.Size != int64(len(want)) {
		t.Errorf("stat: %+v, %v", st, err)
	}
	if err := one.Close(bg); err != nil {
		t.Fatal(err)
	}
	write(t, two, "three\n", 0)
	for _, h := range []*File{two, before, after} {
		if err := h.Close(bg); err != nil {
			t.Fatal(err)
		}
	}
	same(t, "on the server", r.onServer("log.txt"), want+"three\n")
	if n := r.names(); len(n) != 1 {
		t.Errorf("on the server: %v", n)
	}
	if len(f.open)+len(f.current) != 0 {
		t.Errorf("left behind: %d open, %d current", len(f.open), len(f.current))
	}
}

// Appending never goes by the size the open was told.
func TestSave_AnAppendFollowsAChangeBeforeItsFirstWrite(t *testing.T) {
	r := newRig(t)
	r.save("log.txt", "one\n")
	h := open(t, r.fs(nil), "log.txt", os.O_WRONLY|os.O_APPEND)
	later()
	r.save("log.txt", "one\ntwo\n")
	write(t, h, "three\n", 4)
	if err := h.Close(bg); err != nil {
		t.Fatal(err)
	}
	same(t, "on the server", r.onServer("log.txt"), "one\ntwo\nthree\n")
}

func TestCreate_IsThereBeforeItIsUploaded(t *testing.T) {
	r := newRig(t)
	f := r.fs(nil)
	h, err := f.CreateFile(bg, "/new.txt", os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	write(t, h, "hello", 0)
	if st, err := f.Stat(bg, "/new.txt"); err != nil || st.Size != 5 {
		t.Errorf("stat: %+v, %v", st, err)
	}
	same(t, "read back", read(t, f, "new.txt"), "hello")
	if err := h.Close(bg); err != nil {
		t.Fatal(err)
	}
	same(t, "on the server", r.onServer("new.txt"), "hello")

	// An empty one is a file too.
	h, err = f.CreateFile(bg, "/empty.txt", os.O_WRONLY)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Close(bg); err != nil {
		t.Fatal(err)
	}
	same(t, "empty", r.onServer("empty.txt"), "")

	// Made on another computer meanwhile: two files, not one.
	h, err = f.CreateFile(bg, "/both.txt", os.O_WRONLY)
	if err != nil {
		t.Fatal(err)
	}
	write(t, h, "mine", 0)
	r.save("both.txt", "theirs")
	if err := h.Close(bg); Classify(err) != ErrStale {
		t.Errorf("close answered %v", err)
	}
	same(t, "theirs", r.onServer("both.txt"), "theirs")
}

func TestRemoveAndRename_OfAnOpenFile(t *testing.T) {
	r := newRig(t)
	f := r.fs(nil)
	if err := f.Mkdir(bg, "/dir"); err != nil {
		t.Fatal(err)
	}
	made, err := f.CreateFile(bg, "/dir/a.txt", os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	write(t, made, "a", 0)
	// The folder it is in moves.
	if err := f.Rename(bg, "/dir", "/moved"); err != nil {
		t.Fatal(err)
	}
	write(t, made, "bc", 1)
	if err := made.Close(bg); err != nil {
		t.Fatal(err)
	}
	if n := r.names(); !slices.Equal(n, []string{"moved/a.txt"}) {
		t.Errorf("on the server: %v", n)
	}
	same(t, "moved", r.onServer("moved/a.txt"), "abc")

	// Deleted before it was ever uploaded: nothing is asked of the server, and
	// nothing arrives there.
	gone, err := f.CreateFile(bg, "/tmp.txt", os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	write(t, gone, "x", 0)
	cost := r.asked(func() {
		if err := f.Remove(bg, "/tmp.txt"); err != nil {
			t.Fatal(err)
		}
		write(t, gone, "y", 1) // still a file to the program that has it open
		if err := gone.Close(bg); err != nil {
			t.Fatal(err)
		}
	})
	if len(cost) != 0 {
		t.Errorf("asked %v", cost)
	}
	if _, err := f.Stat(bg, "/tmp.txt"); Classify(err) != ErrNotFound {
		t.Errorf("stat: %v", err)
	}
}

// readsTheBytes is req as a server before 0.76.1 takes it: that one does not
// know the question for a version alone, and answers with bytes.
func readsTheBytes(req *http.Request) *http.Request {
	req = req.Clone(req.Context())
	req.Header.Del("X-Filex-Version-Only")
	return req
}

// A server before 0.72 says the date in whole seconds and not the version. The
// mount reads the new file and keeps both all the same.
func TestOlderServer(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", pattern("old", 500))
	f := r.fs(nil)
	faults(func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
		resp, err := next.RoundTrip(readsTheBytes(req))
		if err == nil {
			resp.Header.Del("X-Filex-Version")
		}
		return resp, err
	}).on(f.cfg.Client)
	_ = read(t, f, "plan.txt")
	now := pattern("new", 500)
	r.save("plan.txt", now)
	same(t, "after the change", read(t, f, "plan.txt"), now)

	h := open(t, f, "plan.txt", os.O_RDWR)
	write(t, h, "1", 0)
	if err := h.Save(bg); err != nil {
		t.Fatal(err)
	}
	write(t, h, "2", 1)
	if err := h.Save(bg); err != nil {
		t.Fatal(err)
	}
	same(t, "two saves", r.onServer("plan.txt"), "12"+now[2:])
	theirs := pattern("xyz", 500)
	r.save("plan.txt", theirs)
	write(t, h, "3", 2)
	if err := h.Close(bg); Classify(err) != ErrStale {
		t.Errorf("close answered %v", err)
	}
	same(t, "theirs", r.onServer("plan.txt"), theirs)
}

// `echo x > file` closes a copy of the file between emptying it and writing
// to it. Nobody else is to be given that empty file.
func TestSave_AnEmptiedFileIsNotSavedBeforeItIsWritten(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", "old")
	h := open(t, r.fs(nil), "plan.txt", os.O_WRONLY|os.O_TRUNC)
	if cost := r.asked(func() {
		if err := h.Save(bg); err != nil {
			t.Fatal(err)
		}
	}); len(cost) != 0 {
		t.Errorf("asked %v", cost)
	}
	same(t, "meanwhile", r.onServer("plan.txt"), "old")
	if err := h.Close(bg); err != nil {
		t.Fatal(err)
	}
	same(t, "a file that stays empty", r.onServer("plan.txt"), "")
}

// A file the account may see and not download: it is there, its reads are
// refused, and it can still be renamed, deleted and replaced.
func TestOpen_AFileThatMayNotBeDownloaded(t *testing.T) {
	e2etest.Skip(t, "its key file cannot be read then either, so nothing is written")
	r := newRig(t)
	r.save("plan.txt", "secret")
	f := r.fs(nil)
	faults(func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
		if isDownload(req) {
			return &http.Response{
				StatusCode: http.StatusForbidden, Header: http.Header{}, Request: req,
				Body: io.NopCloser(strings.NewReader(`{"error":"forbidden"}`)),
			}, nil
		}
		return next.RoundTrip(req)
	}).on(f.cfg.Client)
	h := open(t, f, "plan.txt", os.O_RDWR)
	if h.Stat().Size != 6 {
		t.Errorf("stat: %+v", h.Stat())
	}
	if _, err := rest(h); Classify(err) != ErrDenied {
		t.Errorf("read: %v", err)
	}
	if _, err := h.WriteAt(bg, []byte("x"), 0); Classify(err) != ErrDenied {
		t.Errorf("a write over bytes nobody may read: %v", err)
	}
	if err := h.Truncate(bg, 0); err != nil {
		t.Fatal(err)
	}
	write(t, h, "mine", 0)
	if err := h.Close(bg); err != nil {
		t.Fatal(err)
	}
	same(t, "replaced", r.onServer("plan.txt"), "mine")
}

// An upload on its way to its storage changes the file's date and not a byte of
// it: whoever is reading reads on.
func TestRead_AnUploadThatArrivesIsTheSameVersion(t *testing.T) {
	r := newRig(t)
	const block = 64 << 10
	body := pattern("x", 3*block)
	r.save("film.bin", body)
	f := r.fs(func(c *Config) { c.BlockSize = block })
	arriving := true
	faults(func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
		resp, err := next.RoundTrip(req)
		if err == nil && isDownload(req) && arriving {
			resp.Header.Set("X-Filex-Transfer", "a1b2")
		}
		return resp, err
	}).on(f.cfg.Client)
	h := open(t, f, "film.bin", os.O_RDWR)
	buf := make([]byte, block)
	if _, err := h.ReadAt(bg, buf, 0); err != nil {
		t.Fatal(err)
	}
	arriving = false
	at := time.Now().Add(time.Minute)
	if err := os.Chtimes(r.disk("film.bin"), at, at); err != nil {
		t.Fatal(err)
	}
	got, err := rest(h)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "the film", got, body)
	write(t, h, "X", 0)
	if err := h.Close(bg); err != nil {
		t.Fatal(err)
	}
	same(t, "on the server", r.onServer("film.bin"), "X"+body[1:])
}
