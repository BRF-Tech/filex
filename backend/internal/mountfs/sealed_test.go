package mountfs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/mountfs/e2etest"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
)

const (
	secretSentence = "the known sentence nobody else may read. "
	folderPassword = "a folder's own password"
)

// unlocked is an encrypted folder (level 1) the test has the key of.
type unlocked struct {
	key    []byte
	file   []byte
	client cliclient.Server
	tmp    string // where the encrypted file is put on its way
}

func (u *unlocked) HidesNames() bool { return false }
func (u *unlocked) Root() string     { return "docs://secret" }

func (u *unlocked) ReadKept(dir string, w io.Writer) error {
	all, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, one := range all {
		b, err := os.ReadFile(filepath.Join(dir, one.Name()))
		if err != nil {
			return err
		}
		if e2edecrypt.HasMagic(b) {
			return e2edecrypt.DecryptFileStream(w, bytes.NewReader(b), u.key, nil)
		}
	}
	return os.ErrNotExist
}

func (u *unlocked) Keep(dir, name string, r io.Reader, size int64) error {
	if err := os.WriteFile(filepath.Join(dir, e2e.MarkerName), u.file, 0o600); err != nil {
		return err
	}
	return writeNew(filepath.Join(dir, name), func(w io.Writer) error { return u.Seal(w, r, size) })
}

func (u *unlocked) Seal(w io.Writer, r io.Reader, size int64) error {
	return e2edecrypt.EncryptFile(w, r, size, u.key, nil)
}
func (u *unlocked) UploadContent(ctx context.Context, r io.Reader, size int64, dir cliclient.RemotePath, name, expect string) ([]byte, error) {
	tmp, err := os.CreateTemp(u.tmp, "")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	if err := errors.Join(u.Seal(tmp, r, size), tmp.Close()); err != nil {
		return nil, err
	}
	return u.client.UploadTo(ctx, tmp.Name(), dir, name, expect)
}

// in answers u for what is in docs://secret.
func (u *unlocked) in(c *Config) {
	u.client, u.tmp = c.Client, c.SpoolDir
	c.Sealed = func(remote string) Sealed {
		if remote == "docs://secret" || strings.HasPrefix(remote, "docs://secret/") {
			return u
		}
		return nil
	}
}

func (u *unlocked) opens(t *testing.T, sealed string) string {
	t.Helper()
	var out bytes.Buffer
	if err := e2edecrypt.DecryptFileStream(&out, strings.NewReader(sealed), u.key, nil); err != nil {
		t.Fatalf("what is stored does not open with the folder's key: %v", err)
	}
	return out.String()
}

var folderOnce = sync.OnceValues(func() (*e2edecrypt.Created, error) {
	return e2edecrypt.CreateFolder(folderPassword, e2edecrypt.CreateOptions{})
})

// encrypted makes docs://secret an encrypted folder.
func (r *rig) encrypted() *unlocked {
	r.t.Helper()
	e2etest.Skip(r.t, "it has one of its own")
	made, err := folderOnce()
	if err != nil {
		r.t.Fatal(err)
	}
	if err := os.MkdirAll(r.disk("secret"), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(r.disk("secret/"+e2e.MarkerName), made.Marker, 0o600); err != nil {
		r.t.Fatal(err)
	}
	return &unlocked{key: made.Keys.FMK, file: made.Marker}
}

func create(t *testing.T, f *FS, name, content string) *File {
	t.Helper()
	h, err := f.CreateFile(bg, "/"+name, os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	write(t, h, content, 0)
	return h
}

// readable is every file under the folders that holds the sentence.
func readable(t *testing.T, dirs ...string) (found []string) {
	t.Helper()
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := os.ReadFile(p)
			if bytes.Contains(b, []byte(secretSentence)) {
				found = append(found, p)
			}
			return err
		})
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	return found
}

// openIn is the content of every file of dir the process has open, the ones
// whose name is gone included: their bytes are on the disk all the same.
func openIn(t *testing.T, pid int, dir string) (all []string) {
	t.Helper()
	fds := filepath.Join("/proc", strconv.Itoa(pid), "fd")
	list, err := os.ReadDir(fds)
	if err != nil {
		t.Fatal(err)
	}
	for _, fd := range list {
		p := filepath.Join(fds, fd.Name())
		if to, err := os.Readlink(p); err != nil || !strings.HasPrefix(to, dir) {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, string(b))
	}
	return all
}

const childEnv = "FILEX_MOUNTFS_SEALED_CHILD"

// The other process of the test below: it saves one file and is killed for it.
func TestSealed_Child(t *testing.T) {
	dir := os.Getenv(childEnv)
	if dir == "" {
		t.Skip("run by TestSealed_KilledWhileSaving")
	}
	keys := os.Getenv(childEnv + "_KEYS")
	made, err := os.ReadFile(filepath.Join(keys, "key"))
	if err != nil {
		t.Fatal(err)
	}
	marker, err := os.ReadFile(filepath.Join(keys, "marker"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		Client: cliclient.New(cliclient.Conn{URL: os.Getenv("FILEX_URL"), Token: os.Getenv("FILEX_TOKEN")}),
		Remote: "docs://", SpoolDir: filepath.Join(dir, "spool"), UnsavedDir: filepath.Join(dir, "unsaved"),
	}
	(&unlocked{key: made, file: marker}).in(&cfg)
	f, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h := create(t, f, "secret/plan.txt", strings.Repeat(secretSentence, 2000))
	_ = h.Close(bg)
	t.Error("nobody killed it")
}

// A process killed in the middle of a save leaves nothing readable on this
// computer: not in the spool, not under another name, not among the unsaved.
func TestSealed_KilledWhileSaving(t *testing.T) {
	r := newRig(t)
	u := r.encrypted()
	dir := t.TempDir()
	for _, d := range []string{"spool", "tmp"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	keys := t.TempDir() // handed over in a folder nobody scans
	for n, b := range map[string][]byte{"key": u.key, "marker": u.file} {
		if err := os.WriteFile(filepath.Join(keys, n), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestSealed_Child$", "-test.v")
	tmp := filepath.Join(dir, "tmp")
	cmd.Env = append(os.Environ(), childEnv+"="+dir, childEnv+"_KEYS="+keys, "FILEX_URL="+r.url, "FILEX_TOKEN="+r.token, "TMPDIR="+tmp, "TMP="+tmp, "TEMP="+tmp)
	var said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &said, &said

	uploading, dead := make(chan struct{}), make(chan struct{})
	var once sync.Once
	r.sees(func(req *http.Request) {
		if isUpload(req) {
			once.Do(func() { close(uploading) })
			<-dead
		}
	})
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	gone := make(chan struct{})
	go func() { _ = cmd.Wait(); close(gone) }()
	select {
	case <-uploading:
	case <-gone:
		close(dead)
		t.Fatalf("it ended before it uploaded:\n%s", said.String())
	case <-time.After(time.Minute):
		close(dead)
		_ = cmd.Process.Kill()
		t.Fatal("it never uploaded")
	}
	if runtime.GOOS == "linux" {
		held := openIn(t, cmd.Process.Pid, dir)
		if len(held) == 0 {
			t.Error("the process has no spool open: the test looks in the wrong place")
		}
		for _, b := range held {
			if strings.Contains(b, secretSentence) {
				t.Error("the disk holds the text readable while it is being saved")
			}
		}
	}
	_ = cmd.Process.Kill()
	<-gone
	close(dead)
	if found := readable(t, dir); len(found) > 0 {
		t.Errorf("readable after the kill: %v", found)
	}
}

// What the server gets is the folder's own encrypted file.
func TestSealed_TheServerGetsTheEncryptedFile(t *testing.T) {
	r := newRig(t)
	u := r.encrypted()
	f := r.fs(u.in)
	first := strings.Repeat(secretSentence, 300)
	h := create(t, f, "secret/plan.txt", first)
	if err := h.Save(bg); err != nil {
		t.Fatal(err)
	}
	stored := r.onServer("secret/plan.txt")
	if strings.Contains(stored, secretSentence) {
		t.Fatal("the server holds the text readable")
	}
	same(t, "on the server", u.opens(t, stored), first)

	if err := h.Close(bg); err != nil {
		t.Fatal(err)
	}
}

// A second version kept beside somebody else's is encrypted too.
func TestSealed_AConflictCopyIsEncrypted(t *testing.T) {
	r := newRig(t)
	u := r.encrypted()
	f := r.fs(u.in)
	h := create(t, f, "secret/plan.txt", secretSentence)
	theirs := sealedtest.File("somebody else's", 40)
	r.save("secret/plan.txt", theirs)
	if err := h.Close(bg); Classify(err) != ErrStale {
		t.Fatalf("close: %v", err)
	}
	same(t, "theirs", r.onServer("secret/plan.txt"), theirs)
	for _, n := range r.names() {
		if strings.Contains(n, "(conflict") {
			same(t, "ours", u.opens(t, r.onServer(n)), secretSentence)
			return
		}
	}
	t.Errorf("no copy of ours: %v", r.names())
}

// What cannot be uploaded stays here encrypted, with what `filex decrypt`
// needs to open it.
func TestSealed_WhatCannotBeUploadedIsKeptEncrypted(t *testing.T) {
	r := newRig(t)
	u := r.encrypted()
	dir, spool := filepath.Join(t.TempDir(), "unsaved"), t.TempDir()
	var said told
	f := r.fs(func(c *Config) { c.UnsavedDir, c.SpoolDir = dir, spool; u.in(c); said.to(c) })
	r.sees(func(req *http.Request) {
		if isUpload(req) {
			panic(http.ErrAbortHandler)
		}
	})
	for range 2 { // the same name twice in one second
		if err := create(t, f, "secret/plan.txt", secretSentence).Close(bg); err == nil {
			t.Fatal("close said it was saved")
		}
	}
	if found := readable(t, dir, spool); len(found) > 0 {
		t.Errorf("readable on this computer: %v", found)
	}
	kept, _ := filepath.Glob(filepath.Join(dir, "2*", "plan.txt"))
	if len(kept) != 2 {
		t.Fatalf("kept: %v", kept)
	}
	marker := filepath.Join(filepath.Dir(kept[0]), e2e.MarkerName)
	for in, opts := range map[string]e2edecrypt.OpenOptions{
		kept[0]:               {MarkerPath: marker}, // filex decrypt plan.txt --marker .filex-e2e.json
		filepath.Dir(kept[1]): {},                   // filex decrypt <the folder>
	} {
		opts.Out = filepath.Join(t.TempDir(), "out")
		job, err := e2edecrypt.Open(in, opts)
		if err != nil {
			t.Fatal(err)
		}
		if err := job.Unlock(folderPassword, false); err != nil {
			t.Fatal(err)
		}
		if _, err := job.Run(); err != nil {
			t.Fatal(err)
		}
		job.Close()
		b, err := os.ReadFile(filepath.Join(opts.Out, "plan.txt"))
		if err != nil {
			t.Fatal(err)
		}
		same(t, "decrypted", string(b), secretSentence)
	}
	if all := said.all(); len(all) != 2 || !strings.Contains(all[0], "encrypted") || strings.Contains(all[0], "`") {
		t.Errorf("the person was told %q", all)
	}
}

// Without the folder's key nothing changes: the server refuses the file and it
// is kept here as it is. But the reason is the reason, in the person's
// language, and they are told the copy is not encrypted (task #631).
func TestSave_IntoAnEncryptedFolderSaysWhy(t *testing.T) {
	for lang, want := range map[string][]string{
		"en": {"end-to-end encrypted", "NOT encrypted"},
		"tr": {"uçtan uca şifreli", "ŞİFRELİ DEĞİL"},
	} {
		t.Run(lang, func(t *testing.T) {
			r := newRig(t)
			r.encrypted()
			who, err := r.store.CreateUser(context.Background(), "ayse@test.local", "x", model.RoleAdmin, lang, "UTC")
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(t.TempDir(), "unsaved")
			var said told
			f := r.fs(func(c *Config) {
				c.Client = cliclient.New(cliclient.Conn{URL: r.url, Token: testutil.NewAPIToken(t, r.store, who.ID, "read,write,delete")})
				c.UnsavedDir, c.Lang = dir, lang
				said.to(c)
			})
			h := create(t, f, "secret/plan.txt", secretSentence)
			if err := h.Save(bg); Classify(err) != ErrEncrypted {
				t.Errorf("the program is told %v (kind %d)", err, Classify(err))
			}
			_ = h.Close(bg)
			kept, _ := filepath.Glob(filepath.Join(dir, "*plan.txt"))
			if len(kept) != 1 {
				t.Fatalf("kept: %v", kept)
			}
			b, _ := os.ReadFile(kept[0])
			same(t, "kept", string(b), secretSentence)
			all := said.all()
			if len(all) != 1 || strings.Contains(strings.ReplaceAll(all[0], kept[0], ""), "409") { // the name of the folder holds any number
				t.Fatalf("the person was told %q", all)
			}
			for _, w := range append(want, kept[0]) {
				if !strings.Contains(all[0], w) {
					t.Errorf("%q does not say %q", all[0], w)
				}
			}
		})
	}
}

// A rename into such a folder, or out of it, is refused for the same reason and
// not because something has the name. `error` stays the sentence it was.
func TestRename_AcrossAnEncryptedFolderSaysWhy(t *testing.T) {
	r := newRig(t)
	u := r.encrypted()
	r.save("open.txt", v1)
	r.save("taken.txt", v1)
	var sealed bytes.Buffer
	if err := u.Seal(&sealed, strings.NewReader(v2), int64(len(v2))); err != nil {
		t.Fatal(err)
	}
	r.save("secret/in.txt", sealed.String())
	r.save("secret/taken.txt", sealed.String())

	var said told
	f := r.fs(func(c *Config) { c.Lang = "tr"; said.to(c) })
	for _, m := range [][2]string{{"/open.txt", "/secret/open.txt"}, {"/secret/in.txt", "/in.txt"}, {"/open.txt", "/secret/taken.txt"}} {
		for _, p := range m {
			_, _ = f.Stat(bg, p)
		}
		if err := f.Rename(bg, m[0], m[1]); Classify(err) != ErrEncrypted {
			t.Errorf("%s to %s: %v (kind %d)", m[0], m[1], err, Classify(err))
		}
	}
	if n := r.names(); !slices.Equal(n, []string{"open.txt", "secret/.filex-e2e.json", "secret/in.txt", "secret/taken.txt", "taken.txt"}) {
		t.Errorf("on the server: %v", n)
	}
	all := said.all()
	if len(all) != 3 || !strings.Contains(all[0], "uçtan uca şifreli") || !strings.Contains(all[0], "/secret/open.txt") {
		t.Errorf("the person was told %q", all)
	}

	_, err := r.client().MoveIf(bg, "docs://open.txt", "docs://secret/open.txt", "")
	var refused *cliclient.APIError
	if !errors.As(err, &refused) || refused.Status != 409 ||
		!strings.HasPrefix(refused.Message, "open.txt: cannot move or copy a file into an encrypted folder") {
		t.Errorf("the server answered %v", err)
	}
}
