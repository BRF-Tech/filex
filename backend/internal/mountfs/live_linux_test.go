//go:build linux

package mountfs

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// liveDriver says whether this machine can mount: the kernel's FUSE device,
// and the program that attaches it for somebody who is not root.
func liveDriver() bool {
	f, err := os.OpenFile("/dev/fuse", os.O_RDWR, 0)
	if err != nil {
		return false
	}
	_ = f.Close()
	if _, err := exec.LookPath("fusermount3"); err == nil {
		return true
	}
	_, err = exec.LookPath("fusermount")
	return err == nil
}

func liveMountpoint(t *testing.T) string { return t.TempDir() }

// closeACopy closes a duplicate of f, as a command that inherited it does when
// it exits.
func closeACopy(f *os.File) error {
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		return err
	}
	return syscall.Close(fd)
}

// watch is what inotify says of the folder at dir from now on, as "<event> <name>".
func watch(t *testing.T, dir string) func() []string {
	t.Helper()
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	if _, err := unix.InotifyAddWatch(fd, dir, unix.IN_CREATE|unix.IN_DELETE|unix.IN_MODIFY|unix.IN_ATTRIB|unix.IN_MOVE|unix.IN_CLOSE_WRITE); err != nil {
		t.Fatal(err)
	}
	var said []string
	return func() []string {
		buf := make([]byte, 64<<10)
		for {
			n, err := unix.Read(fd, buf)
			if err != nil || n <= 0 {
				return said
			}
			for off := 0; off+unix.SizeofInotifyEvent <= n; {
				ev := (*unix.InotifyEvent)(unsafe.Pointer(&buf[off]))
				name := strings.TrimRight(string(buf[off+unix.SizeofInotifyEvent:off+unix.SizeofInotifyEvent+int(ev.Len)]), "\x00")
				for bit, word := range map[uint32]string{unix.IN_CREATE: "create", unix.IN_DELETE: "delete", unix.IN_MODIFY: "modify",
					unix.IN_ATTRIB: "attrib", unix.IN_MOVED_FROM: "from", unix.IN_MOVED_TO: "to", unix.IN_CLOSE_WRITE: "written"} {
					if ev.Mask&bit != 0 {
						said = append(said, word+" "+name)
					}
				}
				off += unix.SizeofInotifyEvent + int(ev.Len)
			}
		}
	}
}

// What another computer does is there when a program looks, long before the
// kernel would ask again by itself. What a program that watches the folder
// hears of it is logged.
func TestLive_ChangesElsewhereReachTheKernel(t *testing.T) {
	r := newRig(t)
	for _, n := range []string{"plan.txt", "gone.txt", "old.txt"} {
		r.save(n, v1)
	}
	a := r.mounted(func(c *Config) { c.AttrTTL = time.Minute })
	b := r.mounted(nil)
	heard := watch(t, a)
	in := func(name string) string { return filepath.Join(a, name) }
	for _, n := range []string{"plan.txt", "gone.txt", "old.txt"} {
		_ = mustRead(t, in(n))
	}
	if _, err := os.Stat(in("new.txt")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(a)
	if err != nil || len(entries) != 3 {
		t.Fatalf("%v %v", entries, err)
	}
	within2 := func(what string, ok func() bool) {
		t.Helper()
		start := time.Now()
		for ; time.Since(start) < 2*time.Second; time.Sleep(20 * time.Millisecond) {
			if ok() {
				t.Logf("%s: after %v", what, time.Since(start).Round(10*time.Millisecond))
				return
			}
		}
		t.Errorf("not within 2 s: %s", what)
	}

	if err := os.WriteFile(filepath.Join(b, "plan.txt"), []byte(v1+v2), 0o644); err != nil {
		t.Fatal(err)
	}
	within2("the new size", func() bool { st, err := os.Stat(in("plan.txt")); return err == nil && st.Size() == int64(len(v1+v2)) })
	same(t, "the new bytes", mustRead(t, in("plan.txt")), v1+v2)
	if err := os.WriteFile(filepath.Join(b, "new.txt"), []byte(v2), 0o644); err != nil {
		t.Fatal(err)
	}
	within2("the new file", func() bool { _, err := os.Stat(in("new.txt")); return err == nil })
	if err := os.Remove(filepath.Join(b, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	within2("the deleted file", func() bool { _, err := os.Stat(in("gone.txt")); return os.IsNotExist(err) })
	if err := os.Rename(filepath.Join(b, "old.txt"), filepath.Join(b, "renamed.txt")); err != nil {
		t.Fatal(err)
	}
	within2("the new name", func() bool { _, err := os.Stat(in("renamed.txt")); return err == nil })
	within2("the old name", func() bool { _, err := os.Stat(in("old.txt")); return os.IsNotExist(err) })
	time.Sleep(time.Second)
	// A measurement and no promise: docs/CLI.md says what came of it.
	t.Logf("inotify: %q", heard())
	// A name that was deleted there can be made again there.
	if err := os.WriteFile(filepath.Join(b, "gone.txt"), []byte(v2), 0o644); err != nil {
		t.Fatal(err)
	}
	within2("the file made again", func() bool { b, err := os.ReadFile(in("gone.txt")); return err == nil && string(b) == v2 })
}

// A program that has a file open goes on with it when it is renamed elsewhere,
// and saves it under the new name.
func TestLive_AnOpenFileRenamedElsewhere(t *testing.T) {
	r := newRig(t)
	r.save("sub/plan.txt", v1)
	a := r.mounted(func(c *Config) { c.AttrTTL = time.Minute })
	h, err := os.OpenFile(filepath.Join(a, "sub", "plan.txt"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.WriteString("mine: "); err != nil {
		t.Fatal(err)
	}
	r.renames("sub/plan.txt", "sub/final.txt")
	waitFor(t, "the new name here", func() bool { _, err := os.Stat(filepath.Join(a, "sub", "final.txt")); return err == nil })
	time.Sleep(3 * time.Second)
	if st, err := h.Stat(); err != nil || st.Size() != int64(len(v1)) {
		t.Errorf("the open file: %v, %v", st, err)
	}
	if err := h.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
	if n := r.names(); len(n) != 1 || n[0] != "sub/final.txt" {
		t.Errorf("on the server: %v", n)
	}
	same(t, "on the server", r.onServer("sub/final.txt"), "mine: "+v1[6:])
	same(t, "through the mount", mustRead(t, filepath.Join(a, "sub", "final.txt")), "mine: "+v1[6:])
}

// A name that was shown a moment ago and has gone since, with nobody having said
// so yet: a program that makes a file of that name gets a new one, and one that
// opens it is told that it is not there. Two people whose programs save through
// the same temporary name run into this.
func TestLive_ANameThatHasGoneCanBeMadeAgain(t *testing.T) {
	r := newRig(t)
	for _, n := range []string{"report.new", "other.new"} {
		r.save(n, v1)
	}
	a := r.mounted(func(c *Config) { c.AttrTTL = time.Minute })
	r.Deaf.Store(true)
	defer r.Deaf.Store(false)
	r.cut()
	for _, n := range []string{"report.new", "other.new"} {
		if _, err := os.Stat(filepath.Join(a, n)); err != nil {
			t.Fatal(err)
		}
		if _, err := r.program().Remove(bg, "docs://"+n); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(a, "report.new"), []byte(v2), 0o644); err != nil {
		t.Errorf("a new file of that name: %v", err)
	}
	same(t, "on the server", r.onServer("report.new"), v2)
	if _, err := os.ReadFile(filepath.Join(a, "other.new")); !os.IsNotExist(err) {
		t.Errorf("the one that has gone: %v", err)
	}
}

// A program that saves waits in its close for the upload, and the kernel calls
// the mount busy meanwhile. Ending the mount then waits as well, instead of
// giving up and taking the upload along.
func TestLive_UnmountWaitsForASaveInItsClose(t *testing.T) {
	if os.Getenv(liveEnv) != "1" && !liveDriver() {
		t.Skipf("no file system driver here (%s=1 makes this a failure)", liveEnv)
	}
	r := newRig(t)
	at := liveMountpoint(t)
	f := r.fs(nil)
	srv, err := Mount(f, at, false)
	if err != nil {
		t.Fatal(err)
	}
	const slow = 2 * time.Second
	began := make(chan struct{})
	var once sync.Once
	r.sees(func(req *http.Request) {
		if req.Method == http.MethodPost && req.URL.Query().Get("action") == "upload" {
			once.Do(func() { close(began); time.Sleep(slow) })
		}
	})
	film := pattern("f", 3<<20)
	saved := make(chan error, 1)
	go func() { saved <- os.WriteFile(filepath.Join(at, "film.bin"), []byte(film), 0o644) }()
	select {
	case <-began:
	case <-time.After(20 * time.Second):
		t.Fatal("no upload")
	}
	if err := srv.Unmount(); err != nil {
		_ = exec.Command("fusermount3", "-uz", at).Run()
		t.Fatalf("unmount: %v", err)
	}
	srv.Wait()
	if err := <-saved; err != nil {
		t.Errorf("the program was told %v", err)
	}
	same(t, "the file on the server", r.onServer("film.bin"), film)
}

// A file that is open and not on its way keeps the mount busy, and that is
// said at once.
func TestLive_UnmountOfAnOpenFileIsRefusedAtOnce(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", v1)
	if os.Getenv(liveEnv) != "1" && !liveDriver() {
		t.Skipf("no file system driver here (%s=1 makes this a failure)", liveEnv)
	}
	at := liveMountpoint(t)
	srv, err := Mount(r.fs(nil), at, false)
	if err != nil {
		t.Fatal(err)
	}
	open, err := os.Open(filepath.Join(at, "plan.txt"))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := srv.Unmount(); err == nil {
		t.Error("unmounted under an open file")
	}
	if took := time.Since(start); took > unmountAfterUpload {
		t.Errorf("took %v", took)
	}
	_ = open.Close()
	if err := srv.Unmount(); err != nil {
		t.Fatal(err)
	}
	srv.Wait()
}

// Programs that save with one rename over the file: they were told "File
// exists", and the save was lost.
func TestLive_ProgramsThatSaveWithARename(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", "one\ntwo\n")
	at := r.mounted(nil)
	plan := filepath.Join(at, "plan.txt")
	run := func(t *testing.T, name string, args ...string) string {
		t.Helper()
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("no %s here", name)
		}
		c := exec.Command(name, args...)
		c.Dir = at
		c.Env = append(os.Environ(), "HOME="+t.TempDir(), "TERM=dumb", "GIT_CONFIG_NOSYSTEM=1")
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %q: %v\n%s", name, args, err, out)
		}
		return string(out)
	}
	t.Run("sed -i", func(t *testing.T) {
		run(t, "sed", "-i", "s/one/three/", "plan.txt")
		same(t, "what sed saved", mustRead(t, plan), "three\ntwo\n")
	})
	t.Run("vi", func(t *testing.T) {
		run(t, "vi", "-e", "-s", "-c", "set backupcopy=no", "-c", "%s/two/four/", "-c", "wq", "plan.txt")
		same(t, "what vi saved", mustRead(t, plan), "three\nfour\n")
	})
	t.Run("fsync", func(t *testing.T) {
		name := filepath.Join(at, "synced.txt")
		f, err := os.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(v1); err != nil {
			t.Fatal(err)
		}
		if err := f.Sync(); err != nil {
			t.Fatal(err)
		}
		// Another computer has it while it is still open here.
		same(t, "what fsync saved", mustRead(t, filepath.Join(r.mounted(nil), "synced.txt")), v1)
		dir, err := os.Open(at)
		if err != nil {
			t.Fatal(err)
		}
		defer dir.Close()
		if err := dir.Sync(); err != nil {
			t.Errorf("a folder: %v", err)
		}
		swap, err := os.Create(filepath.Join(at, ".synced.txt.swp"))
		if err != nil {
			t.Fatal(err)
		}
		defer swap.Close()
		if _, err := swap.WriteString(v1); err != nil {
			t.Fatal(err)
		}
		if err := swap.Sync(); err != nil {
			t.Errorf("vi's swap file: %v", err)
		}
	})
	t.Run("git", func(t *testing.T) {
		git := func(args ...string) string {
			return run(t, "git", append([]string{"-c", "safe.directory=*", "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		}
		git("init", "-q", "repo")
		if err := os.WriteFile(filepath.Join(at, "repo", "a.txt"), []byte("a\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		git("-C", "repo", "add", "a.txt")
		git("-C", "repo", "commit", "-q", "-m", "first")
		git("-C", "repo", "config", "core.abbrev", "12")
		if out := git("-C", "repo", "status", "--porcelain"); out != "" {
			t.Errorf("the work tree is not clean: %s", out)
		}
		git("-C", "repo", "fsck", "--strict")
	})
}
