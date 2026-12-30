//go:build linux || windows

package mountfs

// What only a file system driver's mount does. What every drive has to do is in
// mounttest, and scenarios_test.go runs it here.

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// liveEnv asks for the tests in this file; "1" makes a missing driver a
// failure instead of a skip.
const liveEnv = "FILEX_MOUNT_TEST"

// mounted attaches one more computer's file system and answers its folder.
func (r *rig) mounted(change func(*Config)) string {
	r.t.Helper()
	must := os.Getenv(liveEnv) == "1"
	if !must && !liveDriver() {
		r.t.Skipf("no file system driver here (%s=1 makes this a failure)", liveEnv)
	}
	at := liveMountpoint(r.t)
	f := r.fs(change)
	srv, err := Mount(f, at, os.Getenv(liveEnv+"_DEBUG") == "1")
	if err != nil {
		if must {
			r.t.Fatalf("mount at %s: %v", at, err)
		}
		r.t.Skipf("mount at %s: %v", at, err)
	}
	locking, unlock := context.WithCancel(context.Background())
	unlocked := make(chan struct{})
	go func() {
		defer close(unlocked)
		f.KeepLocks(locking)
	}()
	unfollow := r.follows(f)
	r.t.Cleanup(func() {
		unfollow()
		unlock()
		<-unlocked
		for range 50 {
			if err = srv.Unmount(); err == nil {
				srv.Wait()
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		r.t.Errorf("unmount %s: %v", at, err)
	})
	return at
}

func mustRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// waitFor polls until ok: Windows hands a close to the file system after
// CloseHandle has returned, so what a close does is there a moment later.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Errorf("timed out: %s", what)
}

// `{ one; two; } > file`: each command's exit closes a copy of the file, and
// only what was written before the first of them reached the server.
func TestLive_WritesAfterAFirstCloseAreSaved(t *testing.T) {
	r := newRig(t)
	a := r.mounted(nil)
	f, err := os.Create(filepath.Join(a, "log.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(f, "one\n"); err != nil {
		t.Fatal(err)
	}
	if err := closeACopy(f); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(f, "two\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "both lines on the server", func() bool {
		b, _ := r.holds("log.txt")
		return b == "one\ntwo\n"
	})
}

// What the programs of a whole computer cost the server: an open asks once, a
// block is fetched once, and a folder's listing is one answer, not one per
// file. (-v prints the figures.)
func TestLive_Costs(t *testing.T) {
	r := newRig(t)
	const files = 100
	for i := range files {
		if err := os.WriteFile(r.disk(fmt.Sprintf("f%03d.txt", i)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	film := pattern("f", 7<<20)
	r.save("film.bin", film)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(r.disk("film.bin"), old, old); err != nil {
		t.Fatal(err)
	}
	a := r.mounted(func(c *Config) { c.AttrTTL = time.Minute })

	cost := func(what string, do func()) (blocks, others int) {
		for _, q := range r.asked(do) {
			if strings.Contains(q, "bytes=") && !strings.HasSuffix(q, "bytes=-1") {
				blocks++
			} else {
				others++
			}
		}
		t.Logf("%-22s %d blocks, %d other requests", what, blocks, others)
		return blocks, others
	}
	if _, n := cost("listing 101 files", func() {
		list, err := os.ReadDir(a)
		if err != nil || len(list) != files+1 {
			t.Fatalf("%d entries, %v", len(list), err)
		}
		for _, e := range list {
			if _, err := e.Info(); err != nil {
				t.Fatal(err)
			}
		}
	}); n > 10 {
		t.Errorf("a listing cost %d requests", n)
	}
	read := func() { same(t, "film", mustRead(t, filepath.Join(a, "film.bin")), film) }
	if b, n := cost("a film of 2 blocks", read); b != 2 || n > 4 {
		t.Errorf("the first read: %d blocks, %d others", b, n)
	}
	if b, n := cost("the film again", read); b != 0 || n > 4 {
		t.Errorf("the second read: %d blocks, %d others", b, n)
	}
}

// The same through the driver: what FUSE and WinFsp make of it.
func TestLive_TheSystemsOwnFilesStayHere(t *testing.T) {
	r := newRig(t)
	r.save("docs/plan.txt", v1)
	dir := filepath.Join(r.mounted(nil), "docs")
	in := func(name string) string { return filepath.Join(dir, name) }
	for _, name := range []string{".DS_Store", "._plan.txt", "Thumbs.db", "desktop.ini"} {
		for _, content := range []string{"first", "second time"} {
			if err := os.WriteFile(in(name), []byte(content), 0o644); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			same(t, name, mustRead(t, in(name)), content)
		}
	}
	h, err := os.OpenFile(in(".DS_Store"), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.WriteString(", and more"); err != nil {
		t.Error(err)
	}
	if runtime.GOOS == "windows" { // No file is renamed there while a program that did not allow it has it
		if err := h.Close(); err != nil {
			t.Error(err)
		}
	}
	if err := os.Rename(in(".DS_Store"), in("._store")); err != nil {
		t.Error(err)
	}
	if st, err := os.Stat(in("._store")); err != nil || st.Size() != int64(len("second time, and more")) {
		t.Errorf("renamed while open: %v %v", st, err)
	}
	if err := h.Close(); err != nil && runtime.GOOS != "windows" {
		t.Error(err)
	}
	same(t, "what was added", mustRead(t, in("._store")), "second time, and more")
	if err := os.Remove(in("Thumbs.db")); err != nil {
		t.Error(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if got := strings.Join(names, " "); got != "._plan.txt ._store desktop.ini plan.txt" {
		t.Errorf("listed: %s", got)
	}
	if got := strings.Join(r.names(), " "); got != "docs/plan.txt" {
		t.Errorf("on the server: %s", got)
	}
}
