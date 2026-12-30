package mountunlock_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountfs/mounttest"
	"github.com/brf-tech/filex/backend/internal/mountunlock"
)

const (
	sentence = "the known sentence nobody else may read. "
	password = "the password of accounts"
)

var bg = context.Background()

// computer is one with docs:// mounted.
type computer struct {
	t       *testing.T
	fs      *mountfs.FS
	folders *mountunlock.Folders
	unsaved string
	spool   string

	mu   sync.Mutex
	told []mountfs.Notice
}

func (c *computer) kinds() (out []mountfs.NoticeKind) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, n := range c.told {
		out = append(out, n.Kind)
	}
	return out
}

func mounted(r *mounttest.Rig, raw bool, change ...func(*mountfs.Config)) *computer {
	c := &computer{t: r.T}
	c.fs = r.FS(func(cfg *mountfs.Config) {
		for _, set := range change {
			set(cfg)
		}
		c.folders = mountunlock.Of(cfg, raw)
		c.unsaved, c.spool = cfg.UnsavedDir, cfg.SpoolDir
		cfg.Notice = func(n mountfs.Notice) {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.told = append(c.told, n)
		}
	})
	c.folders.Mounted(c.fs)
	r.T.Cleanup(c.folders.Close)
	return c
}

func (c *computer) unlock(pw string) {
	c.t.Helper()
	root, unsaved, err := c.folders.Unlock(bg, "docs://accounts", mountunlock.Secret{Password: pw})
	require.NoError(c.t, err)
	require.NoError(c.t, unsaved)
	require.Equal(c.t, "docs://accounts", root)
}

func (c *computer) writes(name, content string) *mountfs.File {
	c.t.Helper()
	h, err := c.fs.CreateFile(bg, name, os.O_RDWR)
	require.NoError(c.t, err)
	_, err = h.WriteAt(bg, []byte(content), 0)
	require.NoError(c.t, err)
	return h
}

func (c *computer) reads(name string) string {
	c.t.Helper()
	h, err := c.fs.OpenFile(bg, name, os.O_RDONLY)
	require.NoError(c.t, err, name)
	defer h.Close(bg)
	b := make([]byte, h.Stat().Size)
	n, err := h.ReadAt(bg, b, 0)
	if len(b) > 0 {
		require.NoError(c.t, err)
	}
	return string(b[:n])
}

func (c *computer) lists(dir string) (names []string) {
	c.t.Helper()
	all, err := c.fs.ReadDir(bg, dir)
	require.NoError(c.t, err)
	for _, st := range all {
		names = append(names, st.Name)
	}
	return names
}

// kept is every file under what stays on this computer, by its path in there.
func (c *computer) kept() (files []string) {
	for _, dir := range []string{c.unsaved, c.spool} {
		require.NoError(c.t, filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := os.ReadFile(p)
			require.NotContains(c.t, string(b), sentence, p)
			rel, _ := filepath.Rel(dir, p)
			if dir == c.unsaved && !strings.HasPrefix(rel, ".") { // and not what is written down of them
				files = append(files, filepath.ToSlash(rel))
			}
			return err
		}))
	}
	return files
}

func keyFile(t *testing.T, pw string, names bool) *e2edecrypt.Created {
	t.Helper()
	made, err := e2edecrypt.CreateFolder(pw, e2edecrypt.CreateOptions{EncryptNames: names})
	require.NoError(t, err)
	return made
}

func newRig(t *testing.T) *mounttest.Rig {
	t.Setenv("FILEX_MOUNT_TEST_E2E", "") // docs:// itself is no such folder here
	return mounttest.NewRig(t, true)
}

func each(t *testing.T, run func(t *testing.T, names bool)) {
	t.Run("contents", func(t *testing.T) { run(t, false) })
	t.Run("names", func(t *testing.T) { run(t, true) })
}

// A folder nobody gave the password of is there, and says why it does not open.
func TestLockedFolder(t *testing.T) {
	each(t, func(t *testing.T, names bool) {
		r := newRig(t)
		r.Put("accounts/"+e2edecrypt.MarkerName, keyFile(t, password, names).Marker)
		r.Put("plain.txt", []byte("as before"))
		ada := mounted(r, false)
		ada.unlock(password)
		require.NoError(t, ada.writes("/accounts/plan.txt", sentence).Close(bg))

		ben := mounted(r, false)
		require.Equal(t, []string{"accounts", "plain.txt"}, ben.lists("/"))
		in := ben.lists("/accounts")
		require.Len(t, in, 1, "listed, without the key file")
		require.Equal(t, !names, in[0] == "plan.txt")
		require.Empty(t, ben.told, "looking is not a reason to say anything")

		file := path.Join("/accounts", in[0])
		for what, try := range map[string]func() error{
			"read":   func() error { _, err := ben.fs.OpenFile(bg, file, os.O_RDONLY); return err },
			"write":  func() error { _, err := ben.fs.OpenFile(bg, file, os.O_RDWR); return err },
			"new":    func() error { _, err := ben.fs.CreateFile(bg, "/accounts/new.txt", os.O_RDWR); return err },
			"mkdir":  func() error { return ben.fs.Mkdir(bg, "/accounts/sub") },
			"delete": func() error { return ben.fs.Remove(bg, file) },
			"rename": func() error { return ben.fs.Rename(bg, file, "/accounts/other.txt") },
		} {
			require.Equal(t, mountfs.ErrDenied, mountfs.Classify(try()), what)
		}
		require.Equal(t, []mountfs.NoticeKind{mountfs.NoticeLocked}, ben.kinds(), "said once")
		require.Equal(t, "docs://accounts", ben.told[0].Folder)
		require.Equal(t, "/accounts", ben.told[0].Path)
		require.Contains(t, ben.told[0].Actions, mountfs.ActionUnlock)
		require.Equal(t, []mountunlock.Folder{{Root: "docs://accounts", State: mountunlock.Locked}}, ben.folders.List())
		require.Empty(t, ben.kept())
		require.Equal(t, "as before", ben.reads("/plain.txt"))

		_, _, err := ben.folders.Unlock(bg, "docs://accounts", mountunlock.Secret{Password: "not that one"})
		require.ErrorIs(t, err, e2edecrypt.ErrWrongPassword)
		ben.unlock(password)
		require.Equal(t, []string{"plan.txt"}, ben.lists("/accounts"), "at once, whatever was listed before")
		require.Equal(t, sentence, ben.reads("/accounts/plan.txt"))
	})
}

func TestUnlock_RecoveryKeyAndWhatIsNoFolder(t *testing.T) {
	r := newRig(t)
	made := keyFile(t, password, false)
	r.Put("accounts/"+e2edecrypt.MarkerName, made.Marker)
	r.Put("open/a.txt", []byte("a"))
	c := mounted(r, false)
	_, _, err := c.folders.Unlock(bg, "docs://accounts", mountunlock.Secret{RecoveryKey: made.RecoveryKey})
	require.NoError(t, err)
	_, _, err = c.folders.Unlock(bg, "docs://open", mountunlock.Secret{Password: password})
	require.ErrorIs(t, err, mountunlock.ErrNotEncrypted)
}

// Nothing that leaves this computer holds the sentence or, at level 2, a name.
func TestTheServerNeverGetsIt(t *testing.T) {
	each(t, func(t *testing.T, names bool) {
		r := newRig(t)
		r.Put("accounts/"+e2edecrypt.MarkerName, keyFile(t, password, names).Marker)
		var mu sync.Mutex
		var sent bytes.Buffer
		r.Hook(func(_ http.ResponseWriter, q *http.Request) bool {
			b, _ := io.ReadAll(q.Body)
			q.Body = io.NopCloser(bytes.NewReader(b))
			mu.Lock()
			defer mu.Unlock()
			sent.Write(b)
			sent.WriteString(q.URL.String())
			return false
		})
		ada, ben := mounted(r, false), mounted(r, false)
		ada.unlock(password)
		ben.unlock(password)
		require.NoError(t, ada.fs.Mkdir(bg, "/accounts/secret-reports"))
		require.NoError(t, ada.writes("/accounts/secret-reports/secret-plan.txt", strings.Repeat(sentence, 300)).Close(bg))
		// Both have it open; the second save is kept beside the first.
		at := "/accounts/secret-reports/secret-plan.txt"
		a, err := ada.fs.OpenFile(bg, at, os.O_RDWR)
		require.NoError(t, err)
		b, err := ben.fs.OpenFile(bg, at, os.O_RDWR)
		require.NoError(t, err)
		for h, by := range map[*mountfs.File]string{a: "ada: ", b: "ben: "} {
			_, err = h.WriteAt(bg, []byte(by+sentence), 0)
			require.NoError(t, err)
		}
		require.NoError(t, a.Close(bg))
		require.Equal(t, mountfs.ErrStale, mountfs.Classify(b.Close(bg)))
		require.NoError(t, ada.fs.Rename(bg, at, "/accounts/secret-reports/secret-final.txt"))
		mu.Lock()
		all := sent.String()
		mu.Unlock()
		require.NotContains(t, all, strings.TrimSpace(sentence))
		require.Equal(t, !names, strings.Contains(all, "secret-"), "the names of a folder that hides them")

		eve := mounted(r, false)
		eve.unlock(password)
		in := eve.lists("/accounts/secret-reports")
		require.Len(t, in, 2)
		require.True(t, slices.ContainsFunc(in, func(n string) bool { return strings.Contains(n, "(conflict") }), "%v", in)
	})
}

// The folder gets a new key while a file is being written: the program is told
// it is not saved, nothing goes up under the old key, the content waits here
// encrypted, and it is saved when the new password is given.
func TestKeyChangeDuringASave(t *testing.T) {
	r := newRig(t)
	r.Put("accounts/"+e2edecrypt.MarkerName, keyFile(t, password, false).Marker)
	ada := mounted(r, false)
	ada.unlock(password)
	h := ada.writes("/accounts/plan.txt", sentence)

	next := keyFile(t, "another password", false)
	r.Put("accounts/"+e2edecrypt.MarkerName, next.Marker)
	require.Equal(t, mountfs.ErrDenied, mountfs.Classify(h.Save(bg)))
	require.Equal(t, mountfs.ErrDenied, mountfs.Classify(h.Close(bg)))
	_, err := r.Stored("accounts/plan.txt")
	require.Error(t, err, "nothing went up under the old key")
	require.Equal(t, []string{"/accounts/plan.txt"}, ada.fs.Waiting())
	require.Len(t, ada.kept(), 2, "the encrypted file and the key file it opens with")
	require.ElementsMatch(t, []mountfs.NoticeKind{mountfs.NoticeKeyChanged, mountfs.NoticeWaiting}, ada.kinds())
	require.Equal(t, mountunlock.KeyChanged, ada.folders.List()[0].State)
	require.Equal(t, sentence, ada.reads("/accounts/plan.txt"), "it is still that file here")

	_, _, err = ada.folders.Unlock(bg, "docs://accounts", mountunlock.Secret{Password: password})
	require.ErrorIs(t, err, e2edecrypt.ErrWrongPassword)
	ada.unlock("another password")
	stored, err := r.Stored("accounts/plan.txt")
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, e2edecrypt.DecryptFileStream(&out, bytes.NewReader(stored), next.Keys.FMK, nil))
	require.Equal(t, sentence, out.String())
	require.Empty(t, ada.fs.Waiting())
	require.Empty(t, ada.kept(), "and the copy here is not needed any more")
	require.Contains(t, ada.kinds(), mountfs.NoticeSaved)
}

// The mount ends before the new password is given: the copy stays, encrypted,
// and its folder does not carry the name when names are secret.
func TestWaitingAtTheEnd(t *testing.T) {
	each(t, func(t *testing.T, names bool) {
		r := newRig(t)
		r.Put("accounts/"+e2edecrypt.MarkerName, keyFile(t, password, names).Marker)
		ada := mounted(r, false)
		ada.unlock(password)
		h := ada.writes("/accounts/secret-plan.txt", sentence)
		r.Put("accounts/"+e2edecrypt.MarkerName, keyFile(t, "another password", names).Marker)
		require.Error(t, h.Close(bg))
		ada.folders.Close()
		kept := ada.kept()
		require.Len(t, kept, 2)
		require.Equal(t, !names, strings.Contains(strings.Join(kept, "\n"), "secret-plan"), "%v", kept)

		out := filepath.Join(t.TempDir(), "out")
		job, err := e2edecrypt.Open(filepath.Join(ada.unsaved, path.Dir(kept[0])), e2edecrypt.OpenOptions{Out: out})
		require.NoError(t, err)
		require.NoError(t, job.Unlock(password, false))
		_, err = job.Run()
		require.NoError(t, err)
		job.Close()
		b, err := os.ReadFile(filepath.Join(out, "secret-plan.txt"))
		require.NoError(t, err)
		require.Equal(t, sentence, string(b))
	})
}

func TestLock(t *testing.T) {
	r := newRig(t)
	r.Put("accounts/"+e2edecrypt.MarkerName, keyFile(t, password, false).Marker)
	c := mounted(r, false)
	c.unlock(password)
	h := c.writes("/accounts/plan.txt", sentence)
	var busy *mountfs.BusyError
	require.ErrorAs(t, c.folders.Lock(bg, "docs://accounts"), &busy)
	require.Equal(t, []string{"/accounts/plan.txt"}, busy.Paths)
	require.NoError(t, h.Close(bg))

	read, err := c.fs.OpenFile(bg, "/accounts/plan.txt", os.O_RDONLY)
	require.NoError(t, err)
	b := make([]byte, 10)
	_, err = read.ReadAt(bg, b, 0)
	require.NoError(t, err)
	require.NoError(t, c.folders.Lock(bg, "docs://accounts"))
	require.Equal(t, mountunlock.Locked, c.folders.List()[0].State)
	_, err = read.ReadAt(bg, b, 0)
	require.Equal(t, mountfs.ErrDenied, mountfs.Classify(err), "what was read is not in this process's memory either")
	_, err = c.fs.OpenFile(bg, "/accounts/plan.txt", os.O_RDONLY)
	require.Equal(t, mountfs.ErrDenied, mountfs.Classify(err))
	c.unlock(password)
	require.Equal(t, sentence, c.reads("/accounts/plan.txt"))
	require.NoError(t, read.Close(bg))
}

// For somebody who backs the folder up encrypted.
func TestEncryptedRaw(t *testing.T) {
	r := newRig(t)
	marker := keyFile(t, password, false).Marker
	r.Put("accounts/"+e2edecrypt.MarkerName, marker)
	ada := mounted(r, false)
	ada.unlock(password)
	require.NoError(t, ada.writes("/accounts/plan.txt", sentence).Close(bg))

	c := mounted(r, true)
	require.ElementsMatch(t, []string{e2edecrypt.MarkerName, "plan.txt"}, c.lists("/accounts"))
	require.Equal(t, string(marker), c.reads("/accounts/"+e2edecrypt.MarkerName))
	stored, err := r.Stored("accounts/plan.txt")
	require.NoError(t, err)
	require.Equal(t, string(stored), c.reads("/accounts/plan.txt"))
	require.Error(t, c.fs.Remove(bg, "/accounts/"+e2edecrypt.MarkerName))
}

// A move over the folder's edge is refused, and the person is told why.
func TestMoveOverTheEdge(t *testing.T) {
	r := newRig(t)
	r.Put("accounts/"+e2edecrypt.MarkerName, keyFile(t, password, false).Marker)
	r.Put("plain.txt", []byte("p"))
	c := mounted(r, false)
	c.unlock(password)
	c.lists("/")
	err := c.fs.Rename(bg, "/plain.txt", "/accounts/plain.txt")
	require.Error(t, err)
	require.False(t, errors.Is(err, os.ErrExist))
	require.Len(t, c.told, 1)
	require.Contains(t, c.told[0].Text, "/accounts/plain.txt")
}

// The copy could not be written on this computer when the file began to wait:
// the person is told, and the end of the mount tries again.
func TestWaitingWithoutACopy(t *testing.T) {
	r := newRig(t)
	r.Put("accounts/"+e2edecrypt.MarkerName, keyFile(t, password, false).Marker)
	c := mounted(r, false)
	c.unlock(password)
	h := c.writes("/accounts/plan.txt", sentence)
	r.Put("accounts/"+e2edecrypt.MarkerName, keyFile(t, "another password", false).Marker)
	require.NoError(t, os.RemoveAll(c.unsaved))
	require.NoError(t, os.WriteFile(c.unsaved, nil, 0o600)) // no folder can be made there
	require.Error(t, h.Close(bg))
	require.Equal(t, []string{"/accounts/plan.txt"}, c.fs.Waiting())
	last := c.told[len(c.told)-1]
	require.Equal(t, mountfs.NoticeWaiting, last.Kind)
	require.Contains(t, last.Text, "Do not stop this mount")
	require.NoError(t, os.Remove(c.unsaved))
	c.folders.Close()
	require.Len(t, c.kept(), 2)
}
