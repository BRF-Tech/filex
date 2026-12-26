//go:build linux || windows

package mountfs

// Two real mounts of one real server, used the way programs use them: os.Open,
// os.WriteFile, close. Nothing is faked but the second computer, which is a
// second mount on this one.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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
	r.t.Cleanup(func() {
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

// Issue #195: a file read once came back with its old bytes after another
// computer had changed it, for as long as the mount lived.
func TestLive_ReadsWhatAnotherComputerSaved(t *testing.T) {
	for _, c := range []struct {
		name string
		to   string
	}{
		{"longer", pattern("new", 9758)},
		{"shorter", pattern("new", 4000)},
		{"same size", pattern("new", 9716)},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			first := pattern("old", 9716)
			r.save("plan.txt", first)
			ttl := 200 * time.Millisecond
			a := r.mounted(func(c *Config) { c.AttrTTL = ttl })
			b := r.mounted(nil)

			same(t, "first read", mustRead(t, filepath.Join(a, "plan.txt")), first)
			later()
			if err := os.WriteFile(filepath.Join(b, "plan.txt"), []byte(c.to), 0o644); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the other computer's save", func() bool { return r.onServer("plan.txt") == c.to })

			time.Sleep(3 * ttl) // past what a listing is trusted for
			same(t, "after the change", mustRead(t, filepath.Join(a, "plan.txt")), c.to)
		})
	}
}

// The other half of #195: an edit made over the old bytes went back to the
// server and took the other computer's change with it.
func TestLive_AnEditKeepsWhatAnotherComputerSaved(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", pattern("old", 9716))
	ttl := 200 * time.Millisecond
	a := r.mounted(func(c *Config) { c.AttrTTL = ttl })
	_ = mustRead(t, filepath.Join(a, "plan.txt"))
	later()
	theirs := pattern("new", 9758)
	r.save("plan.txt", theirs)
	time.Sleep(3 * ttl)

	f, err := os.OpenFile(filepath.Join(a, "plan.txt"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(f, "mine\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	want := theirs + "mine\n"
	waitFor(t, "the edit on the server", func() bool { return strings.HasSuffix(r.onServer("plan.txt"), "mine\n") })
	same(t, "on the server", r.onServer("plan.txt"), want)
}

// Both computers edit at once: nobody's bytes are lost.
func TestLive_TwoEditsAtOnceKeepBoth(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", pattern("old", 9716))
	a := r.mounted(nil)

	f, err := os.OpenFile(filepath.Join(a, "plan.txt"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("MINE"), 0); err != nil {
		t.Fatal(err)
	}
	later()
	theirs := pattern("new", 9758)
	r.save("plan.txt", theirs)
	closed := f.Close()

	mine := "MINE" + pattern("old", 9716)[4:]
	waitFor(t, "a second file beside the first", func() bool { return len(r.names()) == 2 })
	same(t, "the other computer's version", r.onServer("plan.txt"), theirs)
	for _, n := range r.names() {
		if n != "plan.txt" {
			if !strings.HasPrefix(n, "plan (conflict ") || !strings.HasSuffix(n, ").txt") {
				t.Errorf("the second copy is called %q", n)
			}
			same(t, "this computer's version, "+n, r.onServer(n), mine)
		}
	}
	// Windows tells a program nothing about a close.
	if closeSaysSo && closed == nil {
		t.Error("close said the file was saved under its name")
	}
}

// A file open here keeps the version it was opened with; a later open gets the
// new one. Neither sees bytes of both.
func TestLive_AnOpenFileNeverMixesTwoVersions(t *testing.T) {
	r := newRig(t)
	old, now := pattern("old", 300<<10), pattern("new", 400<<10)
	r.save("film.bin", old)
	small := func(c *Config) { c.BlockSize = 64 << 10 }
	a := r.mounted(small)

	f, err := os.Open(filepath.Join(a, "film.bin"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	head := make([]byte, 4096)
	if _, err := io.ReadFull(f, head); err != nil {
		t.Fatal(err)
	}
	later()
	r.save("film.bin", now)
	same(t, "a later open", mustRead(t, filepath.Join(a, "film.bin")), now)

	rest, err := io.ReadAll(f)
	got := string(head) + string(rest)
	if err == nil {
		same(t, "the file that was open", got, old)
	} else {
		same(t, "the file that was open, up to its error", got, old[:len(got)])
		t.Logf("the open file ended in: %v", err)
	}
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
		b, _ := os.ReadFile(r.disk("log.txt"))
		return string(b) == "one\ntwo\n"
	})
}

// The way Explorer, robocopy and every downloader write: the size first, the
// pieces in whatever order they come.
func TestLive_AFileWrittenInPiecesIsThatFile(t *testing.T) {
	r := newRig(t)
	a := r.mounted(nil)
	body := pattern("x", 300<<10)
	f, err := os.Create(filepath.Join(a, "copy.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(int64(len(body))); err != nil {
		t.Fatal(err)
	}
	const piece = 100 << 10
	for _, at := range []int{piece, 2 * piece, 0} {
		if _, err := f.WriteAt([]byte(body[at:at+piece]), int64(at)); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the file on the server", func() bool { return len(r.names()) == 1 })
	time.Sleep(200 * time.Millisecond)
	same(t, "on the server", r.onServer("copy.bin"), body)
	same(t, "in the mount", mustRead(t, filepath.Join(a, "copy.bin")), body)
}

// A program that writes a file and deletes it before closing it meant to
// delete it.
func TestLive_ADeletedOpenFileDoesNotComeBack(t *testing.T) {
	r := newRig(t)
	r.save("scratch.tmp", "x")
	a := r.mounted(nil)
	p := filepath.Join(a, "scratch.tmp")
	f, err := openShared(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("changed"), 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	if n := r.names(); len(n) != 0 {
		t.Errorf("on the server: %v", n)
	}
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("in the mount: %v", err)
	}
}

// A file renamed while it is open is saved under its new name.
func TestLive_ARenamedOpenFileIsSavedUnderItsNewName(t *testing.T) {
	r := newRig(t)
	r.save("draft.txt", "one\n")
	a := r.mounted(nil)
	f, err := openShared(filepath.Join(a, "draft.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(f, "two\n"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(a, "draft.txt"), filepath.Join(a, "final.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(f, "three\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the last line on the server", func() bool { return r.onServer("final.txt") == "one\ntwo\nthree\n" })
	if n := r.names(); len(n) != 1 {
		t.Errorf("on the server: %v", n)
	}
	same(t, "in the mount", mustRead(t, filepath.Join(a, "final.txt")), "one\ntwo\nthree\n")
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
